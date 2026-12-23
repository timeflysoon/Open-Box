package apikeys

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	CodeInvalidKey       = "API_KEY_INVALID"
	CodeKeyDisabled      = "API_KEY_DISABLED"
	CodeKeyExpired       = "API_KEY_EXPIRED"
	CodeScopeDenied      = "SCOPE_DENIED"
	CodeRouteHardBlocked = "ROUTE_HARD_BLOCKED"
	CodeSealMissing      = "SEAL_KEY_MISSING"
)

// Service 管理 API Key、权限组、调用计数、审计与拒绝遥测。
type Service struct {
	Store           *store.Store
	DataDir         string
	PasswordEnabled func() bool
	Now             func() time.Time

	mu       sync.Mutex
	sealMu   sync.Mutex
	seal     []byte
	activeMu sync.Mutex
	active   map[string]map[uint64]context.CancelFunc
	seq      uint64

	rejectMu   sync.Mutex
	rejections map[string]*Rejection
}

// New 创建服务。
func New(st *store.Store, dataDir string) *Service {
	return &Service{
		Store:      st,
		DataDir:    dataDir,
		active:     map[string]map[uint64]context.CancelFunc{},
		rejections: map[string]*Rejection{},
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
		return "", "", nil, invalidPermissions("请输入权限组名称")
	}
	if len([]rune(name)) > 80 {
		return "", "", nil, invalidPermissions("权限组名称过长")
	}
	desc = strings.TrimSpace(desc)
	if len([]rune(desc)) > 200 {
		return "", "", nil, invalidPermissions("说明过长")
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
		return GroupItem{}, &Error{Status: 400, Code: "GROUPS_LIMIT", Message: fmt.Sprintf("权限组数量已达上限（%d 个）", MaxGroups)}
	}
	for _, g := range gf.Items {
		if strings.EqualFold(g.Name, name) {
			return GroupItem{}, conflict("GROUP_NAME_EXISTS", "权限组名称已存在")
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
			return GroupItem{}, 0, conflict("GROUP_NAME_EXISTS", "权限组名称已存在")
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
	for _, k := range kf.Items {
		if k.GroupID == id {
			revoked += s.revokeKeyStreams(k.ID)
		}
	}
	return s.groupItem(updated, kf.Items), revoked, nil
}

// DeleteGroup 删除权限组;仍有密钥绑定时拒绝。
func (s *Service) DeleteGroup(id string) (GroupItem, error) {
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
		return GroupItem{}, conflict("GROUP_IN_USE", "仍有 API Key 绑定此权限组，请先换绑或删除相关密钥")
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
		return "", invalidPermissions("有效期天数不合法")
	}
	return now.Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339), nil
}

func validateCustomPermissions(accessMode string, modules map[string][]string) (map[string][]string, string, error) {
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
	if !s.passwordEnabled() {
		return KeyItem{}, "", &Error{Status: 403, Code: "PASSWORD_DISABLED", Message: "面板访问密码未开启，无法管理 API Key"}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return KeyItem{}, "", invalidPermissions("名称不能为空")
	}
	if len([]rune(name)) > 80 {
		return KeyItem{}, "", invalidPermissions("名称过长")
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
		return KeyItem{}, "", &Error{Status: 400, Code: "KEYS_LIMIT", Message: fmt.Sprintf("API Key 数量已达上限（%d 个）", MaxKeys)}
	}
	groups := make(map[string]groupRecord, len(gf.Items))
	for _, g := range gf.Items {
		groups[g.ID] = g
	}
	rec := keyRecord{ID: randomHexID(8, "key_"), Name: name, Enabled: true}
	if groupID != "" {
		if _, ok := groups[groupID]; !ok {
			return KeyItem{}, "", invalidPermissions("权限组不存在")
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
	key, err := s.sealKey(true)
	if err != nil {
		return KeyItem{}, "", internalError(err)
	}
	cipherText, err := sealSecret(key, secret)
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
	rec := kf.Items[idx]
	now := s.now()
	revoke := false
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" {
			return KeyItem{}, 0, invalidPermissions("名称不能为空")
		}
		if len([]rune(name)) > 80 {
			return KeyItem{}, 0, invalidPermissions("名称过长")
		}
		rec.Name = name
	}
	if p.Enabled != nil {
		if rec.Enabled != *p.Enabled {
			revoke = true
		}
		rec.Enabled = *p.Enabled
	}
	groupProvided := p.GroupID != nil
	if groupProvided {
		gid := strings.TrimSpace(*p.GroupID)
		if gid != "" {
			if p.HasModules || (p.AccessMode != nil && strings.TrimSpace(*p.AccessMode) != "") {
				return KeyItem{}, 0, invalidRequest("不能同时指定权限组和自定义模块权限")
			}
			if _, ok := groups[gid]; !ok {
				return KeyItem{}, 0, invalidPermissions("权限组不存在")
			}
			if rec.GroupID != gid {
				revoke = true
			}
			rec.GroupID = gid
			rec.AccessMode, rec.Modules = "", nil
		} else {
			// 解绑权限组:必须同时给自定义权限(或原本就是自定义)
			if !p.HasModules && (p.AccessMode == nil || rec.GroupID == "" && len(rec.Modules) == 0) {
				return KeyItem{}, 0, invalidRequest("请选择权限组或至少勾选一项模块权限")
			}
			if p.HasModules {
				mods, mode, err := validateCustomPermissions(deref(p.AccessMode), p.Modules)
				if err != nil {
					return KeyItem{}, 0, err
				}
				if rec.GroupID != "" {
					revoke = true
				}
				rec.GroupID, rec.AccessMode, rec.Modules = "", mode, mods
			}
		}
	} else if p.HasModules {
		mods, mode, err := validateCustomPermissions(deref(p.AccessMode), p.Modules)
		if err != nil {
			return KeyItem{}, 0, err
		}
		if rec.GroupID != "" {
			revoke = true
		}
		rec.GroupID, rec.AccessMode, rec.Modules = "", mode, mods
	}
	if p.ExpiresInDays != nil {
		exp, err := parseExpiry(*p.ExpiresInDays, now)
		if err != nil {
			return KeyItem{}, 0, err
		}
		rec.ExpiresAt = exp
	}
	rec.UpdatedAt = now.UTC().Format(time.RFC3339)
	kf.Items[idx] = rec
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, 0, internalError(err)
	}
	revoked := 0
	if revoke {
		revoked = s.revokeKeyStreams(rec.ID)
	}
	uf, _ := s.loadUsageLocked()
	item, ok := s.itemFor(rec, groups, uf.Items, now)
	if !ok {
		return KeyItem{}, revoked, invalidPermissions("API Key 权限无效")
	}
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
	if !s.passwordEnabled() {
		return "", &Error{Status: 403, Code: "PASSWORD_DISABLED", Message: "面板访问密码未开启，无法查看明文 API Key"}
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
	key, err := s.sealKey(false)
	if err != nil {
		if errors.Is(err, ErrSealUnavailable) {
			return "", &Error{Status: 409, Code: CodeSealMissing, Message: "本机封存密钥缺失或已变更，无法解密旧密文；请轮换密钥"}
		}
		return "", internalError(err)
	}
	secret, err := openSecret(key, rec.KeyCipher)
	if err != nil {
		return "", &Error{Status: 409, Code: CodeSealMissing, Message: "本机封存密钥缺失或已变更，无法解密旧密文；请轮换密钥"}
	}
	return secret, nil
}

// RotateKey 重新生成密钥明文,旧密钥立即失效。
func (s *Service) RotateKey(id string) (KeyItem, string, int, error) {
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
	key, err := s.sealKey(true)
	if err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	cipherText, err := sealSecret(key, secret)
	if err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	rec := kf.Items[idx]
	rec.KeyPrefix = keyPrefixOf(secret)
	rec.KeyHash = hashSecret(secret)
	rec.KeyCipher = cipherText
	rec.UpdatedAt = s.nowStr()
	kf.Items[idx] = rec
	if err := s.saveKeysLocked(kf); err != nil {
		return KeyItem{}, "", 0, internalError(err)
	}
	revoked := s.revokeKeyStreams(rec.ID)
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
	revoked := s.revokeKeyStreams(rec.ID)
	return item, revoked, nil
}

// DisableAll 停用全部启用的 API Key。
func (s *Service) DisableAll() (disabled int, revoked int, err error) {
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
		revoked += s.revokeKeyStreams(id)
	}
	return disabled, revoked, nil
}

// AuthResult 是通过 API Key 认证后的上下文信息。
type AuthResult struct {
	KeyID     string
	KeyName   string
	GroupID   string
	GroupName string
	Modules   map[string][]string
	Scopes    []string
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
		KeyID: rec.ID, KeyName: rec.Name, GroupID: rec.GroupID, GroupName: groupName,
		Modules: mods, Scopes: scopesOf(mods),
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

// ActiveCount 返回某个 key 当前活跃请求数。
func (s *Service) activeCount(keyID string) int {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	return len(s.active[keyID])
}

// TrackStream 登记一条使用 API Key 的活跃请求,返回注销函数。
func (s *Service) TrackStream(keyID string, cancel context.CancelFunc) func() {
	if keyID == "" {
		return func() {}
	}
	s.activeMu.Lock()
	s.seq++
	id := s.seq
	if s.active[keyID] == nil {
		s.active[keyID] = map[uint64]context.CancelFunc{}
	}
	s.active[keyID][id] = cancel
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
	}
}

func (s *Service) revokeKeyStreams(keyID string) int {
	s.activeMu.Lock()
	m := s.active[keyID]
	n := len(m)
	cancels := make([]context.CancelFunc, 0, n)
	for _, c := range m {
		cancels = append(cancels, c)
	}
	s.activeMu.Unlock()
	for _, c := range cancels {
		c()
	}
	return n
}

// RevokeAllStreams 取消全部 API Key 活跃请求。
func (s *Service) RevokeAllStreams() int {
	s.activeMu.Lock()
	cancels := []context.CancelFunc{}
	for _, m := range s.active {
		for _, c := range m {
			cancels = append(cancels, c)
		}
	}
	s.activeMu.Unlock()
	for _, c := range cancels {
		c()
	}
	return len(cancels)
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
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.PageSize > 200 {
		q.PageSize = 200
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
	needle := strings.ToLower(strings.TrimSpace(q.Q))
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
		if needle != "" {
			hay := strings.ToLower(strings.Join([]string{e.Path, e.KeyName, e.GroupName, e.ClientIP, e.Detail, e.Method, e.Event}, " "))
			if !strings.Contains(hay, needle) {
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
