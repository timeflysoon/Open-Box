package apikeys

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	CodeInvalidKey             = "API_KEY_INVALID"
	CodeKeyDisabled            = "API_KEY_DISABLED"
	CodeKeyExpired             = "API_KEY_EXPIRED"
	CodeScopeDenied            = "SCOPE_DENIED"
	CodeRouteHardBlocked       = "ROUTE_HARD_BLOCKED"
	CodeSealMissing            = "SEAL_KEY_MISSING"
	CodeSealMismatch           = "SEAL_KEY_MISMATCH"
	CodeRateLimited            = "API_KEY_RATE_LIMITED"
	CodeQueryForbidden         = "API_KEY_QUERY_FORBIDDEN"
	CodeAccessPasswordDisabled = "ACCESS_PASSWORD_DISABLED"
	CodePasswordSetupRequired  = "PASSWORD_SETUP_REQUIRED"
)

const (
	keyBucketCapacity  = 30
	keyBucketRate      = 2.0 // token/秒
	heavyWindow        = 10 * time.Second
	heavyCapacity      = 2
	updatesStreamCap   = 4
	updatesStreamRetry = 5
	invalidWindow      = 15 * time.Minute
	invalidThreshold   = 20
)

// Service 管理 API Key、权限组、调用计数、审计与拒绝遥测。
type Service struct {
	Store   *store.Store
	DataDir string
	// PasswordEnabled 对应 passwordAuthEnabled:访问密码保护是否开启。
	PasswordEnabled func() bool
	// PasswordSet 表示管理员是否已设置过访问密码;nil 时按已设置处理。
	PasswordSet func() bool
	Now         func() time.Time

	mu       sync.Mutex
	sealOnce sync.Once
	seal     *secretseal.Sealer
	activeMu sync.Mutex
	active   map[string]map[uint64]*streamEntry
	seq      uint64

	limMu     sync.Mutex
	buckets   map[string]*tokenBucket
	heavy     map[string][]time.Time
	invalidIP map[string][]time.Time

	rejectMu   sync.Mutex
	rejections map[string]*Rejection
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type streamRevocation struct {
	Status  int
	Code    string
	Message string
}

type streamEntry struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	rev    *streamRevocation
}

func (e *streamEntry) revoke(r streamRevocation) {
	e.mu.Lock()
	if e.rev == nil {
		c := r
		e.rev = &c
	}
	e.mu.Unlock()
	e.cancel()
}

func (e *streamEntry) reason() *streamRevocation {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rev == nil {
		return nil
	}
	c := *e.rev
	return &c
}

// New 创建服务。
func New(st *store.Store, dataDir string) *Service {
	return &Service{
		Store:      st,
		DataDir:    dataDir,
		active:     map[string]map[uint64]*streamEntry{},
		rejections: map[string]*Rejection{},
		buckets:    map[string]*tokenBucket{},
		heavy:      map[string][]time.Time{},
		invalidIP:  map[string][]time.Time{},
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) nowStr() string { return s.now().UTC().Format(time.RFC3339) }

func (s *Service) passwordEnabled() bool {
	if s.PasswordEnabled == nil {
		return true
	}
	return s.PasswordEnabled()
}

func (s *Service) passwordSet() bool {
	if s.PasswordSet == nil {
		return true
	}
	return s.PasswordSet()
}

func errAccessPasswordDisabled() error {
	return &Error{Status: 403, Code: CodeAccessPasswordDisabled,
		Message: "面板未开启访问密码保护，请先开启访问密码后再管理 API Key 或查看明文"}
}

func (s *Service) requirePasswordEnabled() error {
	if !s.passwordEnabled() {
		return errAccessPasswordDisabled()
	}
	return nil
}

func (s *Service) loadGroupsLocked() (*groupsFile, error) {
	f := &groupsFile{}
	if _, err := s.Store.Load(groupsStoreName, f); err != nil {
		return nil, err
	}
	if f.Schema == 0 {
		f.Schema = schemaVersion
	}
	if f.Items == nil {
		f.Items = []groupRecord{}
	}
	return f, nil
}

func (s *Service) saveGroupsLocked(f *groupsFile) error {
	f.Schema = schemaVersion
	if f.Items == nil {
		f.Items = []groupRecord{}
	}
	return s.Store.Save(groupsStoreName, f)
}

func (s *Service) loadKeysLocked() (*keysFile, error) {
	f := &keysFile{}
	if _, err := s.Store.Load(keysStoreName, f); err != nil {
		return nil, err
	}
	if f.Schema == 0 {
		f.Schema = schemaVersion
	}
	if f.Items == nil {
		f.Items = []keyRecord{}
	}
	return f, nil
}

func (s *Service) saveKeysLocked(f *keysFile) error {
	f.Schema = schemaVersion
	if f.Items == nil {
		f.Items = []keyRecord{}
	}
	return s.Store.Save(keysStoreName, f)
}

func (s *Service) loadUsageLocked() (*usageFile, error) {
	f := &usageFile{}
	if _, err := s.Store.Load(usageStoreName, f); err != nil {
		return nil, err
	}
	if f.Schema == 0 {
		f.Schema = schemaVersion
	}
	if f.Items == nil {
		f.Items = map[string]usageRecord{}
	}
	return f, nil
}

func (s *Service) saveUsageLocked(f *usageFile) error {
	f.Schema = schemaVersion
	if f.Items == nil {
		f.Items = map[string]usageRecord{}
	}
	return s.Store.Save(usageStoreName, f)
}

func (s *Service) loadAuditLocked() (*auditFile, error) {
	f := &auditFile{}
	if _, err := s.Store.Load(auditStoreName, f); err != nil {
		return nil, err
	}
	if f.Schema == 0 {
		f.Schema = schemaVersion
	}
	if f.Entries == nil {
		f.Entries = []AuditEntry{}
	}
	return f, nil
}

func (s *Service) saveAuditLocked(f *auditFile) error {
	f.Schema = schemaVersion
	if len(f.Entries) > MaxAudit {
		f.Entries = f.Entries[len(f.Entries)-MaxAudit:]
	}
	return s.Store.Save(auditStoreName, f)
}

func cloneModules(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func (s *Service) groupItem(g groupRecord, keys []keyRecord) GroupItem {
	bound := 0
	for _, k := range keys {
		if k.GroupID == g.ID {
			bound++
		}
	}
	return GroupItem{
		ID: g.ID, Name: g.Name, Description: g.Description, AccessMode: g.AccessMode,
		Modules: cloneModules(g.Modules), Scopes: scopesOf(g.Modules), BoundKeyCount: bound,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
	}
}

func (s *Service) keyModules(rec keyRecord, groups map[string]groupRecord) (map[string][]string, string, string, bool) {
	if rec.GroupID != "" {
		g, ok := groups[rec.GroupID]
		if !ok {
			return nil, "", "", false
		}
		return cloneModules(g.Modules), g.AccessMode, g.Name, true
	}
	m := normalizedStored(rec.Modules)
	if len(m) == 0 {
		return nil, "", "", false
	}
	mode := rec.AccessMode
	if mode == "" {
		mode = accessModeOf(m)
	}
	return m, mode, "", true
}

func normalizedStored(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for id, ps := range in {
		hasRead, hasWrite := false, false
		for _, p := range ps {
			switch p {
			case "read":
				hasRead = true
			case "write":
				hasWrite = true
			}
		}
		if !hasRead && !hasWrite {
			continue
		}
		if hasWrite {
			out[id] = []string{"read", "write"}
		} else {
			out[id] = []string{"read"}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Service) itemFor(rec keyRecord, groups map[string]groupRecord, usage map[string]usageRecord, now time.Time) (KeyItem, bool) {
	mods, mode, groupName, ok := s.keyModules(rec, groups)
	if !ok {
		return KeyItem{}, false
	}
	expired := false
	if rec.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, rec.ExpiresAt); err == nil {
			expired = !now.Before(t)
		}
	}
	u := usage[rec.ID]
	return KeyItem{
		ID: rec.ID, Name: rec.Name, GroupID: rec.GroupID, GroupName: groupName,
		AccessMode: mode, Modules: mods, KeyPrefix: rec.KeyPrefix, Enabled: rec.Enabled, Expired: expired,
		ExpiresAt: rec.ExpiresAt, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
		LastUsedAt: u.LastUsedAt, LastUsedIP: u.LastUsedIP, RequestCount: u.RequestCount, DeniedCount: u.DeniedCount,
		ActiveStreams: s.activeCount(rec.ID),
	}, true
}

// ListGroups 返回全部权限组与模块元数据。
func (s *Service) ListGroups() ([]GroupItem, []ModuleDef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return nil, nil, err
	}
	kf, err := s.loadKeysLocked()
	if err != nil {
		return nil, nil, err
	}
	out := make([]GroupItem, 0, len(gf.Items))
	for _, g := range gf.Items {
		out = append(out, s.groupItem(g, kf.Items))
	}
	return out, moduleDefs, nil
}

func validateGroup(name, desc, accessMode string, modules map[string][]string) (string, string, map[string][]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", nil, invalidPermissions("名称不能为空")
	}
	if len([]rune(name)) > 64 {
		return "", "", nil, invalidPermissions("名称长度不能超过 64 个字符")
	}
	if !validAccessMode(accessMode) {
		return "", "", nil, invalidPermissions("无效的访问模式，仅支持 read_only 或 read_write")
	}
	desc = strings.TrimSpace(desc)
	if len([]rune(desc)) > 256 {
		return "", "", nil, invalidPermissions("权限组说明不能超过 256 个字符")
	}
	if len(modules) == 0 {
		return "", "", nil, invalidPermissions("权限组至少需要勾选一项模块权限")
	}
	norm, err := normalizedModules(modules)
	if err != nil {
		return "", "", nil, err
	}
	if accessMode == AccessReadOnly && hasAnyWrite(norm) {
		return "", "", nil, invalidPermissions("仅读权限组不允许包含写权限")
	}
	return name, desc, norm, nil
}

// CreateGroup 新建权限组。
func (s *Service) CreateGroup(name, desc, accessMode string, modules map[string][]string) (GroupItem, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return GroupItem{}, err
	}
	name, desc, norm, err := validateGroup(name, desc, accessMode, modules)
	if err != nil {
		return GroupItem{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return GroupItem{}, err
	}
	if len(gf.Items) >= MaxGroups {
		return GroupItem{}, invalidRequest(fmt.Sprintf("权限组数量已达上限（最多 %d 个）", MaxGroups))
	}
	for _, g := range gf.Items {
		if strings.EqualFold(g.Name, name) {
			return GroupItem{}, conflict("NAME_CONFLICT", "已存在同名权限组："+name)
		}
	}
	now := s.nowStr()
	rec := groupRecord{ID: randomHexID(8, "grp_"), Name: name, Description: desc, AccessMode: accessModeOf(norm),
		Modules: norm, CreatedAt: now, UpdatedAt: now}
	gf.Items = append(gf.Items, rec)
	if err := s.saveGroupsLocked(gf); err != nil {
		return GroupItem{}, internalError(err)
	}
	kf, _ := s.loadKeysLocked()
	return s.groupItem(rec, kf.Items), nil
}

// UpdateGroup 修改权限组;绑定的密钥将随组权限变化生效。
func (s *Service) UpdateGroup(id, name, desc, accessMode string, modules map[string][]string) (GroupItem, int, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return GroupItem{}, 0, err
	}
	name, desc, norm, err := validateGroup(name, desc, accessMode, modules)
	if err != nil {
		return GroupItem{}, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return GroupItem{}, 0, err
	}
	idx := -1
	for i := range gf.Items {
		if gf.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return GroupItem{}, 0, notFound("权限组不存在")
	}
	for i, g := range gf.Items {
		if i != idx && strings.EqualFold(g.Name, name) {
			return GroupItem{}, 0, conflict("NAME_CONFLICT", "已存在同名权限组："+name)
		}
	}
	old := gf.Items[idx]
	mode := accessModeOf(norm)
	updated := old
	updated.Name, updated.Description, updated.AccessMode, updated.Modules = name, desc, mode, norm
	if updated.CreatedAt == "" {
		updated.CreatedAt = s.nowStr()
	}
	updated.UpdatedAt = s.nowStr()
	gf.Items[idx] = updated
	if err := s.saveGroupsLocked(gf); err != nil {
		return GroupItem{}, 0, internalError(err)
	}
	kf, _ := s.loadKeysLocked()
	revoked := 0
	if !modulesEqual(old.Modules, norm) {
		for _, k := range kf.Items {
			if k.GroupID == id {
				revoked += s.revokeKeyStreams(k.ID, streamRevocation{Status: http.StatusForbidden, Code: CodeScopeDenied, Message: "API Key 权限已变更，订阅更新连接已中断"})
			}
		}
	}
	return s.groupItem(updated, kf.Items), revoked, nil
}

// DeleteGroup 删除权限组;仍有密钥绑定时拒绝。
func (s *Service) DeleteGroup(id string) (GroupItem, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return GroupItem{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return GroupItem{}, err
	}
	idx := -1
	for i := range gf.Items {
		if gf.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return GroupItem{}, notFound("权限组不存在")
	}
	kf, err := s.loadKeysLocked()
	if err != nil {
		return GroupItem{}, err
	}
	item := s.groupItem(gf.Items[idx], kf.Items)
	if item.BoundKeyCount > 0 {
		return GroupItem{}, conflict("GROUP_IN_USE", fmt.Sprintf("该权限组仍绑定了 %d 个 API Key，请先解绑或删除后再移除", item.BoundKeyCount))
	}
	gf.Items = append(gf.Items[:idx], gf.Items[idx+1:]...)
	if err := s.saveGroupsLocked(gf); err != nil {
		return GroupItem{}, internalError(err)
	}
	return item, nil
}

// ListKeys 返回全部 API Key(不含明文)。
func (s *Service) ListKeys() ([]KeyItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return nil, err
	}
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return nil, err
	}
	uf, err := s.loadUsageLocked()
	if err != nil {
		return nil, err
	}
	groups := make(map[string]groupRecord, len(gf.Items))
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	now := s.now()
	out := make([]KeyItem, 0, len(kf.Items))
	for _, k := range kf.Items {
		if item, ok := s.itemFor(k, groups, uf.Items, now); ok {
			out = append(out, item)
		}
	}
	return out, nil
}

// KeyInput 是创建密钥的入参。
type KeyInput struct {
	Name          string
	GroupID       string
	AccessMode    string
	Modules       map[string][]string
	ExpiresInDays int
	HasExpiry     bool
}

// KeyPatch 是修改密钥的入参(指针/布尔标记区分未传)。
type KeyPatch struct {
	Name          *string
	Enabled       *bool
	GroupID       *string
	AccessMode    *string
	Modules       map[string][]string
	HasModules    bool
	ExpiresInDays *int
}

func parseExpiry(days int, now time.Time) (string, error) {
	if days == 0 {
		return "", nil
	}
	if days < 0 || days > 3650 {
		return "", invalidRequest("有效期天数必须在 0 到 3650 之间")
	}
	return now.Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339), nil
}

func validateCustomPermissions(accessMode string, modules map[string][]string) (map[string][]string, string, error) {
	if !validAccessMode(accessMode) {
		return nil, "", invalidPermissions("无效的访问模式，仅支持 read_only 或 read_write")
	}
	norm, err := normalizedModules(modules)
	if err != nil {
		return nil, "", err
	}
	if accessMode == AccessReadOnly && hasAnyWrite(norm) {
		return nil, "", invalidPermissions("仅读权限组不允许包含写权限")
	}
	return norm, accessModeOf(norm), nil
}

// CreateKey 创建 API Key,返回一次性明文密钥。
func (s *Service) CreateKey(in KeyInput) (KeyItem, string, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return KeyItem{}, "", err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return KeyItem{}, "", invalidPermissions("名称不能为空")
	}
	if len([]rune(name)) > 64 {
		return KeyItem{}, "", invalidPermissions("名称长度不能超过 64 个字符")
	}
	groupID := strings.TrimSpace(in.GroupID)
	hasCustom := len(in.Modules) > 0 || strings.TrimSpace(in.AccessMode) != ""
	if groupID != "" && hasCustom {
		return KeyItem{}, "", invalidRequest("不能同时指定权限组和自定义模块权限")
	}
	if groupID == "" && len(in.Modules) == 0 {
		return KeyItem{}, "", invalidRequest("请选择权限组或至少勾选一项模块权限")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return KeyItem{}, "", err
	}
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return KeyItem{}, "", err
	}
	if len(kf.Items) >= MaxKeys {
		return KeyItem{}, "", invalidRequest(fmt.Sprintf("API Key 数量已达上限（最多 %d 个）", MaxKeys))
	}
	groups := make(map[string]groupRecord, len(gf.Items))
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	for _, k := range kf.Items {
		if strings.EqualFold(k.Name, name) {
			return KeyItem{}, "", conflict("NAME_CONFLICT", "已存在同名 API Key："+name)
		}
	}
	rec := keyRecord{ID: randomHexID(8, "key_"), Name: name, Enabled: true}
	if groupID != "" {
		if _, ok := groups[groupID]; !ok {
			return KeyItem{}, "", invalidRequest("所选权限组不存在")
		}
		rec.GroupID = groupID
	} else {
		mods, mode, err := validateCustomPermissions(in.AccessMode, in.Modules)
		if err != nil {
			return KeyItem{}, "", err
		}
		rec.AccessMode, rec.Modules = mode, mods
	}
	now := s.now()
	if in.HasExpiry {
		exp, err := parseExpiry(in.ExpiresInDays, now)
		if err != nil {
			return KeyItem{}, "", err
		}
		rec.ExpiresAt = exp
	}
	secret, err := randomSecret()
	if err != nil {
		return KeyItem{}, "", internalError(err)
	}
	cipherText, err := s.sealer().Seal(secret, apiKeySealAAD(rec.ID))
	if err != nil {
		return KeyItem{}, "", internalError(err)
	}
	rec.KeyPrefix = keyPrefixOf(secret)
	rec.KeyHash = hashSecret(secret)
	rec.KeyCipher = cipherText
	rec.CreatedAt, rec.UpdatedAt = now.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)
	kf.Items = append(kf.Items, rec)
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, "", internalError(err)
	}
	uf, _ := s.loadUsageLocked()
	item, _ := s.itemFor(rec, groups, uf.Items, now)
	return item, secret, nil
}

// UpdateKey 修改 API Key(名称/启停/权限/权限组/有效期)。
func (s *Service) UpdateKey(id string, p KeyPatch) (KeyItem, int, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return KeyItem{}, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return KeyItem{}, 0, err
	}
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return KeyItem{}, 0, err
	}
	idx := -1
	for i := range kf.Items {
		if kf.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return KeyItem{}, 0, notFound("API Key 不存在")
	}
	groups := make(map[string]groupRecord, len(gf.Items))
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	oldRec := kf.Items[idx]
	rec := oldRec
	now := s.now()
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" {
			return KeyItem{}, 0, invalidPermissions("名称不能为空")
		}
		if len([]rune(name)) > 64 {
			return KeyItem{}, 0, invalidPermissions("名称长度不能超过 64 个字符")
		}
		rec.Name = name
	}
	if p.Enabled != nil {
		rec.Enabled = *p.Enabled
	}
	groupProvided := p.GroupID != nil
	accessProvided := p.AccessMode != nil && strings.TrimSpace(*p.AccessMode) != ""
	if groupProvided {
		gid := strings.TrimSpace(*p.GroupID)
		if gid != "" {
			if p.HasModules || accessProvided {
				return KeyItem{}, 0, invalidRequest("不能同时指定权限组和自定义模块权限")
			}
			if _, ok := groups[gid]; !ok {
				return KeyItem{}, 0, invalidRequest("所选权限组不存在")
			}
			rec.GroupID = gid
			rec.AccessMode, rec.Modules = "", nil
		} else {
			if p.HasModules {
				mods, mode, err := validateCustomPermissions(deref(p.AccessMode), p.Modules)
				if err != nil {
					return KeyItem{}, 0, err
				}
				rec.GroupID, rec.AccessMode, rec.Modules = "", mode, mods
			} else if rec.GroupID != "" || len(rec.Modules) == 0 {
				return KeyItem{}, 0, invalidRequest("请选择权限组或至少勾选一项模块权限")
			}
		}
	} else if p.HasModules {
		mods, mode, err := validateCustomPermissions(deref(p.AccessMode), p.Modules)
		if err != nil {
			return KeyItem{}, 0, err
		}
		rec.GroupID, rec.AccessMode, rec.Modules = "", mode, mods
	} else if accessProvided && rec.GroupID != "" {
		return KeyItem{}, 0, invalidRequest("已绑定权限组的密钥不支持单独修改访问模式")
	}
	if p.ExpiresInDays != nil {
		exp, err := parseExpiry(*p.ExpiresInDays, now)
		if err != nil {
			return KeyItem{}, 0, err
		}
		rec.ExpiresAt = exp
	}
	oldMods, oldMode, oldGroupName, _ := s.keyModules(oldRec, groups)
	newMods, newMode, newGroupName, ok := s.keyModules(rec, groups)
	if !ok {
		return KeyItem{}, 0, invalidPermissions("API Key 权限无效")
	}
	rec.UpdatedAt = now.UTC().Format(time.RFC3339)
	kf.Items[idx] = rec
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, 0, internalError(err)
	}
	revoked := 0
	if oldRec.Enabled && !rec.Enabled {
		revoked = s.revokeKeyStreams(rec.ID, streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
	} else if oldRec.ExpiresAt != rec.ExpiresAt {
		revoked = s.revokeKeyStreams(rec.ID, streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
	} else if rec.GroupID != oldRec.GroupID || !modulesEqual(oldMods, newMods) || oldMode != newMode || oldGroupName != newGroupName {
		revoked = s.revokeKeyStreams(rec.ID, streamRevocation{Status: http.StatusForbidden, Code: CodeScopeDenied, Message: "API Key 权限已变更，订阅更新连接已中断"})
	}
	uf, _ := s.loadUsageLocked()
	item, _ := s.itemFor(rec, groups, uf.Items, now)
	return item, revoked, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// RevealKey 解密并返回明文密钥。
func (s *Service) RevealKey(id string) (string, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return "", err
	}
	s.mu.Lock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	var rec *keyRecord
	for i := range kf.Items {
		if kf.Items[i].ID == id {
			c := kf.Items[i]
			rec = &c
			break
		}
	}
	s.mu.Unlock()
	if rec == nil {
		return "", notFound("API Key 不存在")
	}
	secret, err := s.sealer().Open(rec.KeyCipher, apiKeySealAAD(rec.ID))
	if err == nil {
		return secret, nil
	}
	if errors.Is(err, secretseal.ErrKeyMissing) {
		return "", &Error{Status: 409, Code: CodeSealMissing, Message: "本机缺少密钥封存文件，无法解密旧明文，请点击「轮换密钥」重新生成"}
	}
	if errors.Is(err, secretseal.ErrKeyMismatch) || errors.Is(err, secretseal.ErrInvalidKeyLength) {
		return "", &Error{Status: 409, Code: CodeSealMismatch, Message: "本机封存密钥已变更，旧密文无法解密，请点击「轮换密钥」重新生成"}
	}
	return "", internalError(err)
}

// RotateKey 重新生成密钥明文,旧密钥立即失效。
func (s *Service) RotateKey(id string) (KeyItem, string, int, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return KeyItem{}, "", 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return KeyItem{}, "", 0, err
	}
	idx := -1
	for i := range kf.Items {
		if kf.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return KeyItem{}, "", 0, notFound("API Key 不存在")
	}
	secret, err := randomSecret()
	if err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	rec := kf.Items[idx]
	cipherText, err := s.sealer().Seal(secret, apiKeySealAAD(rec.ID))
	if err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	rec.KeyPrefix = keyPrefixOf(secret)
	rec.KeyHash = hashSecret(secret)
	rec.KeyCipher = cipherText
	rec.UpdatedAt = s.nowStr()
	kf.Items[idx] = rec
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	revoked := s.revokeKeyStreams(rec.ID, streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
	gf, _ := s.loadGroupsLocked()
	groups := map[string]groupRecord{}
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	uf, _ := s.loadUsageLocked()
	item, _ := s.itemFor(rec, groups, uf.Items, s.now())
	return item, secret, revoked, nil
}

// DeleteKey 永久删除 API Key。
func (s *Service) DeleteKey(id string) (KeyItem, int, error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return KeyItem{}, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return KeyItem{}, 0, err
	}
	idx := -1
	for i := range kf.Items {
		if kf.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return KeyItem{}, 0, notFound("API Key 不存在")
	}
	rec := kf.Items[idx]
	gf, _ := s.loadGroupsLocked()
	groups := map[string]groupRecord{}
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	uf, _ := s.loadUsageLocked()
	item, ok := s.itemFor(rec, groups, uf.Items, s.now())
	if !ok {
		item = KeyItem{ID: rec.ID, Name: rec.Name, GroupID: rec.GroupID}
	}
	kf.Items = append(kf.Items[:idx], kf.Items[idx+1:]...)
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, 0, internalError(err)
	}
	if uf.Items != nil {
		if _, exists := uf.Items[rec.ID]; exists {
			delete(uf.Items, rec.ID)
			_ = s.saveUsageLocked(uf)
		}
	}
	revoked := s.revokeKeyStreams(rec.ID, streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
	s.dropKeyLimiters(rec.ID)
	return item, revoked, nil
}

// DisableAll 停用全部启用的 API Key。
func (s *Service) DisableAll() (disabled int, revoked int, err error) {
	if err := s.requirePasswordEnabled(); err != nil {
		return 0, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kf, err := s.loadKeysLocked()
	if err != nil {
		return 0, 0, err
	}
	now := s.nowStr()
	ids := []string{}
	for i := range kf.Items {
		if kf.Items[i].Enabled {
			kf.Items[i].Enabled = false
			kf.Items[i].UpdatedAt = now
			disabled++
		}
		if kf.Items[i].ID != "" {
			ids = append(ids, kf.Items[i].ID)
		}
	}
	if disabled > 0 {
		if err := s.saveKeysLocked(kf); err != nil {
			return 0, 0, internalError(err)
		}
	}
	for _, id := range ids {
		revoked += s.revokeKeyStreams(id, streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
	}
	return disabled, revoked, nil
}

// AuthResult 是通过 API Key 认证后的上下文信息。
type AuthResult struct {
	KeyID     string
	KeyName   string
	KeyPrefix string
	GroupID   string
	GroupName string
	Modules   map[string][]string
	Scopes    []string
	ExpiresAt string
}

// AuthError 是 API Key 认证失败(含可计数的 key id)。
type AuthError struct {
	Status  int
	Code    string
	Message string
	KeyID   string
}

func (e *AuthError) Error() string { return e.Message }

// AuthenticateToken 校验明文 API Key 并解析当前权限(组权限实时生效)。
func (s *Service) AuthenticateToken(token string) (AuthResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := hashSecret(token)
	kf, err := s.loadKeysLocked()
	if err != nil {
		return AuthResult{}, internalError(err)
	}
	var rec *keyRecord
	for i := range kf.Items {
		if kf.Items[i].KeyHash == hash {
			c := kf.Items[i]
			rec = &c
			break
		}
	}
	if rec == nil {
		return AuthResult{}, &AuthError{Status: 401, Code: CodeInvalidKey, Message: "无效的 API Key"}
	}
	now := s.now()
	if rec.ExpiresAt != "" {
		if t, perr := time.Parse(time.RFC3339, rec.ExpiresAt); perr == nil && !now.Before(t) {
			return AuthResult{}, &AuthError{Status: 401, Code: CodeKeyExpired, Message: "该 API Key 已过期", KeyID: rec.ID}
		}
	}
	if !rec.Enabled {
		return AuthResult{}, &AuthError{Status: 401, Code: CodeKeyDisabled, Message: "该 API Key 已停用或所属权限组失效", KeyID: rec.ID}
	}
	gf, err := s.loadGroupsLocked()
	if err != nil {
		return AuthResult{}, internalError(err)
	}
	groups := map[string]groupRecord{}
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	mods, _, groupName, ok := s.keyModules(*rec, groups)
	if !ok {
		return AuthResult{}, &AuthError{Status: 401, Code: CodeKeyDisabled, Message: "该 API Key 已停用或所属权限组失效", KeyID: rec.ID}
	}
	return AuthResult{
		KeyID: rec.ID, KeyName: rec.Name, KeyPrefix: rec.KeyPrefix, GroupID: rec.GroupID, GroupName: groupName,
		Modules: mods, Scopes: scopesOf(mods), ExpiresAt: rec.ExpiresAt,
	}, nil
}

// TouchUsage 更新 API Key 的最近使用时间与计数。
func (s *Service) TouchUsage(keyID, ip string, allowed bool) error {
	if keyID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	uf, err := s.loadUsageLocked()
	if err != nil {
		return err
	}
	u := uf.Items[keyID]
	if allowed {
		u.RequestCount++
	} else {
		u.DeniedCount++
	}
	u.LastUsedAt = s.nowStr()
	if ip != "" {
		u.LastUsedIP = ip
	}
	uf.Items[keyID] = u
	return s.saveUsageLocked(uf)
}

// activeCount 返回某个 key 当前活跃流数量(仅长轮询/流式连接登记)。
func (s *Service) activeCount(keyID string) int {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	return len(s.active[keyID])
}

// RegisterStream 登记一条使用 API Key 的活跃流,返回注销函数与可撤销句柄。
func (s *Service) RegisterStream(keyID string, cancel context.CancelFunc) (func(), *streamEntry) {
	entry := &streamEntry{cancel: cancel}
	if keyID == "" {
		return func() {}, entry
	}
	s.activeMu.Lock()
	s.seq++
	id := s.seq
	if s.active[keyID] == nil {
		s.active[keyID] = map[uint64]*streamEntry{}
	}
	s.active[keyID][id] = entry
	s.activeMu.Unlock()
	return func() {
		s.activeMu.Lock()
		if m := s.active[keyID]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(s.active, keyID)
			}
		}
		s.activeMu.Unlock()
	}, entry
}

func (s *Service) revokeKeyStreams(keyID string, reason streamRevocation) int {
	s.activeMu.Lock()
	m := s.active[keyID]
	entries := make([]*streamEntry, 0, len(m))
	for _, e := range m {
		entries = append(entries, e)
	}
	s.activeMu.Unlock()
	for _, e := range entries {
		e.revoke(reason)
	}
	return len(entries)
}

// RevokeAllStreams 取消全部 API Key 活跃流。
func (s *Service) RevokeAllStreams() int {
	return s.RevokeAllStreamsWith(streamRevocation{Status: http.StatusUnauthorized, Code: CodeKeyDisabled, Message: "API Key 已被停用或吊销"})
}

// RevokeAllStreamsWith 按指定原因撤销全部活跃流。
func (s *Service) RevokeAllStreamsWith(reason streamRevocation) int {
	s.activeMu.Lock()
	entries := []*streamEntry{}
	for _, m := range s.active {
		for _, e := range m {
			entries = append(entries, e)
		}
	}
	s.activeMu.Unlock()
	for _, e := range entries {
		e.revoke(reason)
	}
	return len(entries)
}

// allowKeyRequest 是每个 API Key 的令牌桶:容量 30,每秒补 2 个。
func (s *Service) allowKeyRequest(keyID string) (bool, int) {
	now := s.now()
	s.limMu.Lock()
	defer s.limMu.Unlock()
	b := s.buckets[keyID]
	if b == nil {
		b = &tokenBucket{tokens: keyBucketCapacity, last: now}
		s.buckets[keyID] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * keyBucketRate
		if b.tokens > keyBucketCapacity {
			b.tokens = keyBucketCapacity
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := (1 - b.tokens) / keyBucketRate
	retry := int(math.Ceil(wait))
	if retry < 1 {
		retry = 1
	}
	return false, retry
}

// allowHeavy 是重型探测滑动窗口:每个 key 10 秒内最多 2 次。
func (s *Service) allowHeavy(keyID string) (bool, int) {
	now := s.now()
	s.limMu.Lock()
	defer s.limMu.Unlock()
	list := s.heavy[keyID]
	kept := list[:0]
	for _, t := range list {
		if now.Sub(t) < heavyWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= heavyCapacity {
		s.heavy[keyID] = kept
		retry := int(math.Ceil((heavyWindow - now.Sub(kept[0])).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	s.heavy[keyID] = append(kept, now)
	return true, 0
}

// invalidAttempt 记录一次无效凭据尝试(15 分钟内 20 次触发锁定)。
func (s *Service) invalidAttempt(ip string) (bool, int) {
	now := s.now()
	s.limMu.Lock()
	defer s.limMu.Unlock()
	list := s.invalidIP[ip]
	kept := make([]time.Time, 0, len(list)+1)
	for _, t := range list {
		if now.Sub(t) < invalidWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= invalidThreshold {
		s.invalidIP[ip] = kept
		retry := int(math.Ceil(kept[0].Add(invalidWindow).Sub(now).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return true, retry
	}
	kept = append(kept, now)
	s.invalidIP[ip] = kept
	if len(kept) >= invalidThreshold {
		retry := int(math.Ceil(kept[0].Add(invalidWindow).Sub(now).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return true, retry
	}
	return false, 0
}

func (s *Service) dropKeyLimiters(keyID string) {
	s.limMu.Lock()
	delete(s.buckets, keyID)
	delete(s.heavy, keyID)
	s.limMu.Unlock()
}

// RecordAudit 追加一条持久化操作审计(最多保留最近 300 条)。
func (s *Service) RecordAudit(e AuditEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendAuditLocked(e)
}

func (s *Service) appendAuditLocked(e AuditEntry) {
	f, err := s.loadAuditLocked()
	if err != nil {
		return
	}
	if e.ID == "" {
		e.ID = randomHexID(8, "aud_")
	}
	if e.At == "" {
		e.At = s.nowStr()
	}
	// api_denied 与已有记录相同(事件/Key/方法/路径/状态/详情)时去重,避免轮询越权刷满审计。
	if e.Event == "api_denied" {
		for i := range f.Entries {
			o := f.Entries[i]
			if o.Event == e.Event && o.KeyID == e.KeyID && o.GroupID == e.GroupID && o.Method == e.Method &&
				o.Path == e.Path && o.Status == e.Status && o.Detail == e.Detail {
				return
			}
		}
	}
	f.Entries = append(f.Entries, e)
	if len(f.Entries) > MaxAudit {
		f.Entries = f.Entries[len(f.Entries)-MaxAudit:]
	}
	_ = s.saveAuditLocked(f)
}

// AuditQuery 是操作审计查询参数。
type AuditQuery struct {
	Source   string
	KeyID    string
	GroupID  string
	Event    string
	Q        string
	Page     int
	PageSize int
}

// AuditResult 是审计/拒绝遥测响应。
type AuditResult struct {
	Source     string
	Page       int
	PageSize   int
	Total      int
	Items      []AuditEntry
	Rejections []Rejection
}

// QueryAudit 查询持久化审计或内存拒绝遥测。
func (s *Service) QueryAudit(q AuditQuery) (AuditResult, error) {
	if q.Source == "" {
		q.Source = "persistent"
	}
	if q.Source != "persistent" && q.Source != "rejections" {
		return AuditResult{}, invalidRequest("无效的审计来源参数，仅支持 persistent 或 rejections")
	}
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.PageSize > 100 {
		q.PageSize = 100
	}
	if q.Source == "rejections" {
		rej := s.listRejections()
		return AuditResult{Source: "rejections", Page: q.Page, PageSize: q.PageSize, Total: len(rej),
			Rejections: pageOf(rej, q.Page, q.PageSize)}, nil
	}
	s.mu.Lock()
	f, err := s.loadAuditLocked()
	s.mu.Unlock()
	if err != nil {
		return AuditResult{}, err
	}
	searchRunes := []rune(strings.TrimSpace(q.Q))
	if len(searchRunes) > 256 {
		searchRunes = searchRunes[:256]
	}
	tokens := strings.Fields(strings.ToLower(string(searchRunes)))
	if len(tokens) > 8 {
		tokens = tokens[:8]
	}
	out := make([]AuditEntry, 0, len(f.Entries))
	for i := len(f.Entries) - 1; i >= 0; i-- {
		e := f.Entries[i]
		if q.KeyID != "" && e.KeyID != q.KeyID {
			continue
		}
		if q.GroupID != "" && e.GroupID != q.GroupID {
			continue
		}
		if q.Event != "" && e.Event != q.Event {
			continue
		}
		if len(tokens) > 0 {
			hay := strings.ToLower(strings.Join([]string{
				e.Event, e.KeyID, e.KeyName, e.GroupID, e.GroupName, e.Method, e.Path,
				strconv.Itoa(e.Status), e.ClientIP, e.Detail, strings.Join(e.Fields, " "),
			}, " "))
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, e)
	}
	return AuditResult{Source: "persistent", Page: q.Page, PageSize: q.PageSize, Total: len(out),
		Items: pageOf(out, q.Page, q.PageSize)}, nil
}

func pageOf[T any](in []T, page, size int) []T {
	start := (page - 1) * size
	if start >= len(in) {
		return []T{}
	}
	end := start + size
	if end > len(in) {
		end = len(in)
	}
	return in[start:end]
}

// RecordRejection 记录一次未认证/无效 API Key 的拒绝(按 /24 网段聚合,仅内存)。
func (s *Service) RecordRejection(code, path, ip string) {
	code = strings.TrimSpace(code)
	if code == "" {
		code = CodeInvalidKey
	}
	now := s.nowStr()
	ip = strings.TrimSpace(ip)
	netKey := rejectionKey(ip)
	key := code + "|" + netKey
	s.rejectMu.Lock()
	defer s.rejectMu.Unlock()
	if r, ok := s.rejections[key]; ok {
		r.Count++
		r.LastAt = now
		if path != "" {
			r.SamplePath = path
		}
		return
	}
	if len(s.rejections) >= 512 {
		// 简单的上限保护:丢掉最早的一条
		var oldestKey string
		var oldestAt string
		for k, r := range s.rejections {
			if oldestKey == "" || r.LastAt < oldestAt {
				oldestKey, oldestAt = k, r.LastAt
			}
		}
		delete(s.rejections, oldestKey)
	}
	s.rejections[key] = &Rejection{ClientIP: ip, Code: code, Count: 1, FirstAt: now, LastAt: now, SamplePath: path}
}

func rejectionKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	return ip
}

func (s *Service) listRejections() []Rejection {
	s.rejectMu.Lock()
	defer s.rejectMu.Unlock()
	out := make([]Rejection, 0, len(s.rejections))
	for _, r := range s.rejections {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastAt != out[j].LastAt {
			return out[i].LastAt > out[j].LastAt
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// EnabledCount 给 diagnostics 等场景用。
func (s *Service) EnabledCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.loadKeysLocked()
	if err != nil {
		return 0
	}
	now := s.now()
	n := 0
	for _, k := range f.Items {
		if !k.Enabled {
			continue
		}
		if k.ExpiresAt != "" {
			if t, err := time.Parse(time.RFC3339, k.ExpiresAt); err == nil && !now.Before(t) {
				continue
			}
		}
		n++
	}
	return n
}

// Stats 返回诊断包里的 API Key 摘要。
func (s *Service) Stats() map[string]any {
	keys, _ := s.ListKeys()
	groups, _, _ := s.ListGroups()
	enabled := 0
	for _, k := range keys {
		if k.Enabled && !k.Expired {
			enabled++
		}
	}
	s.activeMu.Lock()
	streams := 0
	for _, m := range s.active {
		streams += len(m)
	}
	s.activeMu.Unlock()
	return map[string]any{"activeStreams": streams, "enabledCount": enabled, "groupCount": len(groups), "keyCount": len(keys)}
}
