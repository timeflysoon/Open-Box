package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/timeflysoon/Open-Box/backend/internal/bandwidth"
	"github.com/timeflysoon/Open-Box/backend/internal/clientapp"
	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

const storeName = "profile"

// ErrCoreUnavailable 表示需要 openbox-core 的操作没有可用的核心。
var ErrCoreUnavailable = errors.New("openbox-core 不可用,无法完成该操作")

// ValidationError 是用户输入不合法(HTTP 400)。
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// Core 是档案服务用到的核心能力;测试里用假实现。
type Core interface {
	// MigrateRouting 对应核心的 migrateStoredRouting:把改版前的旧路由翻译成站点集。
	MigrateRouting(ctx context.Context, routing map[string]any) (out map[string]any, changed bool, err error)
	// NormalizeGroups 对应核心的 normalizeGroups:补全节点组字段并带上内置直连 / 拒绝。
	NormalizeGroups(ctx context.Context, groups []any) ([]any, error)
}

// Service 读写档案。
type Service struct {
	st   store.Backend
	core Core // 可为 nil
	log  *slog.Logger

	nameGuard    func(ctx context.Context, next map[string]any) error
	reservedFunc func(ctx context.Context) ([]string, error)
	serverSealer *secretseal.Sealer

	// Get 的只读缓存:档案没变时省掉每次从 SQLite 读整份 + 合成默认值(实测约 2ms CPU)。
	// 任何 profile 写入都会通过 Store 的写入监听清缓存;Get 每次返回深拷贝,调用方照旧可改。
	cache *profileCache
}

// profileCache 单独放堆上:ReplaceTx 会浅拷贝 Service 换 tx,不能把带锁的缓存随结构体拷走。
type profileCache struct {
	mu    sync.Mutex
	gen   uint64
	valid bool
	eff   map[string]any
}

// SetNameGuard 设置保存前的出站名冲突检查。为空时不检查(测试/没有订阅服务的场景)。
func (s *Service) SetNameGuard(fn func(ctx context.Context, next map[string]any) error) {
	s.nameGuard = fn
}

// SetReservedNames 设置站点集不能用的名字来源(节点组与内置出站名,含 dnsmasq)。
func (s *Service) SetReservedNames(fn func(ctx context.Context) ([]string, error)) {
	s.reservedFunc = fn
}

func (s *Service) reservedFor(ctx context.Context) []string {
	if s.reservedFunc == nil {
		return nil
	}
	ns, err := s.reservedFunc(ctx)
	if err != nil {
		return nil
	}
	return ns
}

// ReservedNames 返回当前保留名快照(备份导入开事务前取用,事务内不再回读存储)。
func (s *Service) ReservedNames(ctx context.Context) []string { return s.reservedFor(ctx) }

// New 创建服务。c 可以为 nil(核心不可用时,旧路由迁移被跳过,默认节点组接口返回 ErrCoreUnavailable)。
func New(st *store.Store, c Core, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	svc := &Service{st: st, core: c, log: log}
	if st != nil {
		svc.serverSealer = secretseal.New(filepath.Join(st.Dir(), serverSealFileName))
		svc.cache = &profileCache{}
		st.AddOnChange(func(name string) {
			if name != storeName {
				return
			}
			svc.cache.mu.Lock()
			svc.cache.gen++
			svc.cache.valid = false
			svc.cache.eff = nil
			svc.cache.mu.Unlock()
		})
	}
	return svc
}

// legacyRoutingKeys 是改版前路由里的老字段,出现任何一个就需要走迁移。
var legacyRoutingKeys = []string{"regions", "regionId", "regionMode", "categories", "directRulesets", "fallback"}

func hasLegacyRouting(r map[string]any) bool {
	for _, k := range legacyRoutingKeys {
		if _, ok := r[k]; ok {
			return true
		}
	}
	return false
}

// normalizePolicyDefaults 把策略默认出口的哨兵写法 proxy 规整成具体组 所有-手动(与上游 v0.1.511 一致)。
// 哨兵只在“没有当前选择”时才起作用:main 的 effectiveOutbound 把 proxy 解析成第一个非内置成员
// (所有-自动),511 存的是具体组(所有-手动),选择缺失时落到的组不同。规整后语义与 511 相同。
func normalizePolicyDefaults(eff map[string]any) {
	routing, _ := eff["routing"].(map[string]any)
	if routing == nil {
		return
	}
	list, _ := routing["policies"].([]any)
	for _, item := range list {
		p, _ := item.(map[string]any)
		if p == nil {
			continue
		}
		if def, _ := p["default"].(string); def == "proxy" {
			p["default"] = "所有-手动"
		}
	}
}

// removedProfileKeys 是已经整体下线的档案字段。业务优选整块功能拿掉了,
// 老库里还留着那个对象:留着会让人以为功能还在,将来也可能被某个解析逻辑误用,所以读到就丢掉。
var removedProfileKeys = []string{"businessPreference", "region", "rulesetDir", "restartOnClassFlip", "restartOnFlip", "blockQuic"}

// dropRemovedKeys 从档案(调用方拥有的那份)里删掉下线字段。
func dropRemovedKeys(eff map[string]any) {
	for _, k := range removedProfileKeys {
		delete(eff, k)
	}
}

// hasRemovedKey 报告存下来的档案里还有没有下线字段(有就在下次读时顺手清掉)。
func hasRemovedKey(stored map[string]any) bool {
	for _, k := range removedProfileKeys {
		if _, ok := stored[k]; ok {
			return true
		}
	}
	return false
}

// checkLegacyPatch 校验旧版补丁里仍保留类型约束的退役字段（restartOnFlip / restartOnClassFlip 必须是布尔；
// 462 validateProfilePatch 同口径），随后由 dropRemovedKeys 在落库/返回前清掉。
func checkLegacyPatch(p map[string]any) error {
	for _, k := range []string{"restartOnFlip", "restartOnClassFlip"} {
		if err := wantBool(p, k, k); err != nil {
			return err
		}
	}
	return nil
}

// effective 返回「默认值 + 已保存内容」合成的完整档案。
// 已保存过 routing 时不再叠默认 routing:老档案的旧字段和默认站点集混在一起会得到错误的迁移结果。
func effective(stored map[string]any) map[string]any {
	d := Default()
	if _, has := stored["routing"]; has {
		delete(d, "routing")
	}
	eff := Merge(d, stored)
	normalizePolicyDefaults(eff)
	normalizeUnlockPolicyFields(eff)
	renameCustomURL(eff)
	dropRemovedKeys(eff)
	StripExcludedFields(eff)
	return eff
}

// renameCustomURL 把旧版本写下的 bandwidth.endpointCustomUrl 改成面板用的 customUrl。
// 复制一份再改,不动传进来的 stored。
func renameCustomURL(eff map[string]any) {
	b, ok := eff["bandwidth"].(map[string]any)
	if !ok {
		return
	}
	old, ok := b["endpointCustomUrl"]
	if !ok {
		return
	}
	next := make(map[string]any, len(b))
	for k, v := range b {
		next[k] = v
	}
	delete(next, "endpointCustomUrl")
	if cur, has := next["customUrl"]; !has || cur == "" {
		next["customUrl"] = old
	}
	eff["bandwidth"] = next
}

// migrate 在需要时调用核心迁移旧路由,返回是否改动了 eff。核心不可用或失败时保持原样(只记日志)。
func (s *Service) migrate(ctx context.Context, eff map[string]any) bool {
	r, ok := eff["routing"].(map[string]any)
	if !ok || !hasLegacyRouting(r) || s.core == nil {
		return false
	}
	out, changed, err := s.core.MigrateRouting(ctx, r)
	if err != nil {
		s.log.Warn("迁移旧版分流失败,保持原样", "err", err)
		return false
	}
	if !changed {
		return false
	}
	eff["routing"] = out
	return true
}

// fixLegacyTestURL 把「恰好等于旧版 https 默认值」的测速地址改回上游现用的 HTTP 默认
// (对应上游 engine/test-url.mjs 的 ensureTestUrlDefaults)。返回是否改动了 eff。
//
// 只认两个旧默认值本身:用户自己填的地址(哪怕只是换了端口或路径)一个字都不动。
func (s *Service) fixLegacyTestURL(eff map[string]any) bool {
	changed := false
	if v, ok := eff["testUrl"].(string); ok && v == legacyTestURL {
		eff["testUrl"] = DefaultTestURL
		changed = true
	}
	if v, ok := eff["directTestUrl"].(string); ok {
		for _, old := range legacyDirectTestURLs {
			if v == old {
				eff["directTestUrl"] = DefaultDirectTestURL
				changed = true
				break
			}
		}
	}
	return changed
}

// legacyDefaultsRepairKey 是「把 main 旧版自动写进档案的可选默认值清回 511 形态」的一次性标记。
const legacyDefaultsRepairKey = "openbox/repair/profile-defaults-511-20261221"

// repairLegacyDefaults 清掉旧 main 自动落盘、而 511 未设置时不存在的可选默认值:
// 只处理与旧 main 自动默认完全一致的形态,用户显式设置的非默认值保留。
func (s *Service) repairLegacyDefaults() {
	if _, done, err := s.st.SettingRaw(legacyDefaultsRepairKey); err != nil || done {
		return
	}
	stored := map[string]any{}
	if err := s.loadProfileInto(&stored); err != nil {
		return
	}
	if !repairLegacyProfileDefaults(Clone(stored).(map[string]any)) {
		if err := s.st.PutSettingRaw(legacyDefaultsRepairKey, "1"); err != nil {
			s.log.Warn("写入旧版档案默认值修复标记失败,稍后重试", "err", err)
		}
		return
	}
	if err := s.updateProfileStorage(&stored, func() error {
		repairLegacyProfileDefaults(stored)
		return nil
	}); err != nil {
		s.log.Warn("清理旧版档案默认值失败,稍后重试", "err", err)
		return
	}
	if err := s.st.PutSettingRaw(legacyDefaultsRepairKey, "1"); err != nil {
		s.log.Warn("写入旧版档案默认值修复标记失败,稍后重试", "err", err)
	}
}

// repairLegacyProfileDefaults 是 repairLegacyDefaults 的纯函数部分,返回是否改动。
func repairLegacyProfileDefaults(stored map[string]any) bool {
	changed := false
	if bw, ok := stored["bandwidth"].(map[string]any); ok {
		unit, _ := bw["intervalUnit"].(string)
		if unit == "hours" && numberEquals(bw["startHour"], 4) {
			delete(bw, "intervalUnit")
			delete(bw, "startHour")
			changed = true
		}
	}
	dns, _ := stored["dns"].(map[string]any)
	if dns == nil {
		return changed
	}
	if v, has := dns["fakeIpRange"]; has {
		if s, ok := v.(string); ok && s == "" {
			delete(dns, "fakeIpRange")
			changed = true
		}
	}
	if fif, ok := dns["fakeIpFilter"].(map[string]any); ok {
		if raw, has := fif["entriesByMode"]; has {
			if modes, ok := raw.(map[string]any); ok && emptyEntriesByMode(modes) {
				delete(fif, "entriesByMode")
				changed = true
			}
		}
	}
	if rw, ok := dns["rewrite"].(map[string]any); ok && isLegacyEmptyRewrite(rw) {
		dns["rewrite"] = defaultDNSRewriteValue()
		changed = true
	}
	if updates, ok := stored["updates"].(map[string]any); ok {
		if obj, ok := updates["openbox"].(map[string]any); ok {
			if ch, ok := obj["channel"].(string); ok && ch == "auto" {
				delete(obj, "channel")
				changed = true
			}
			if numberEquals(obj["days"], 1) {
				delete(obj, "days")
				changed = true
			}
		}
	}
	return changed
}

func numberEquals(v any, want float64) bool {
	switch n := v.(type) {
	case float64:
		return n == want
	case float32:
		return float64(n) == want
	case int:
		return float64(n) == want
	case int64:
		return float64(n) == want
	case json.Number:
		f, err := n.Float64()
		return err == nil && f == want
	}
	return false
}

func emptyEntriesByMode(modes map[string]any) bool {
	for _, k := range []string{"blacklist", "whitelist", "rule"} {
		v, has := modes[k]
		if !has || v == nil {
			continue
		}
		list, ok := v.([]any)
		if !ok || len(list) > 0 {
			return false
		}
	}
	// 未知模式也必须有内容才算不空;空 map 也算旧默认形态。
	return true
}

func isLegacyEmptyRewrite(rw map[string]any) bool {
	enabled, hasEnabled := rw["enabled"].(bool)
	if !hasEnabled || enabled {
		return false
	}
	if init, has := rw["initialized"]; has && !numberEquals(init, 0) {
		return false
	}
	if rules, has := rw["rules"]; has {
		list, ok := rules.([]any)
		if !ok || len(list) > 0 {
			return false
		}
	}
	for k := range rw {
		if k != "enabled" && k != "initialized" && k != "rules" {
			return false
		}
	}
	return true
}

// Get 返回完整档案。读到旧版分流 / 旧版测速默认值时迁移并写回。
func (s *Service) Get(ctx context.Context) (map[string]any, error) {
	var gen uint64
	if c := s.cache; c != nil {
		c.mu.Lock()
		if c.valid && c.eff != nil {
			out := Clone(c.eff).(map[string]any)
			c.mu.Unlock()
			return out, nil
		}
		gen = c.gen
		c.mu.Unlock()
	}
	s.repairLegacyDefaults()
	stored := map[string]any{}
	if err := s.loadProfileInto(&stored); err != nil {
		return nil, fmt.Errorf("读取档案失败: %w", err)
	}
	eff := effective(stored)
	migrated := s.migrate(ctx, eff)
	urlFixed := s.fixLegacyTestURL(eff)
	if migrated || urlFixed || hasRemovedKey(stored) || hasExcludedFields(stored) {
		return s.Patch(ctx, map[string]any{}) // 在锁里重新迁移并落盘
	}
	if c := s.cache; c != nil {
		c.mu.Lock()
		if c.gen == gen {
			c.eff = Clone(eff).(map[string]any)
			c.valid = true
		}
		c.mu.Unlock()
	}
	return eff, nil
}

// Patch 把 patch 深度合并进档案并保存,返回合并后的完整档案。
// 校验失败返回 *ValidationError,不改动已保存的内容。
// normalizeUnlockPolicyFields 对齐上游 v0.1.514 的档案规整:
//   - unlockFilter 小写/去空白/去重并按能力项升序保存;
//   - unlockFilterMode 为缺省 and 时删掉该键(or 保留)。
func normalizeUnlockPolicyFields(eff map[string]any) {
	routing, _ := eff["routing"].(map[string]any)
	if routing == nil {
		return
	}
	list, _ := routing["policies"].([]any)
	for _, item := range list {
		p, _ := item.(map[string]any)
		if p == nil {
			continue
		}
		if raw, has := p["unlockFilter"]; has {
			if arr, ok := raw.([]any); ok {
				ids := make([]string, 0, len(arr))
				seen := map[string]bool{}
				valid := true
				for _, x := range arr {
					str, ok := x.(string)
					if !ok {
						valid = false
						break
					}
					id := strings.ToLower(strings.TrimSpace(str))
					if !unlockPlatformIDs[id] {
						valid = false
						break
					}
					if !seen[id] {
						seen[id] = true
						ids = append(ids, id)
					}
				}
				if valid {
					sort.Strings(ids)
					out := make([]any, len(ids))
					for i, id := range ids {
						out[i] = id
					}
					p["unlockFilter"] = out
				}
			}
		}
		if rawMode, has := p["unlockFilterMode"]; has {
			mode, ok := rawMode.(string)
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(mode)) {
			case "and":
				delete(p, "unlockFilterMode")
			case "or":
				p["unlockFilterMode"] = "or"
			}
		}
	}
}

func (s *Service) Patch(ctx context.Context, patch map[string]any) (map[string]any, error) {
	s.repairLegacyDefaults()
	if patch == nil {
		patch = map[string]any{}
	}
	patch = Clone(patch).(map[string]any)
	StripExcludedFields(patch)
	// 530 routing 乐观并发:expectedRevision 只用于比较，不写进档案。
	expectedRevision := ""
	if rm, ok := patch["routing"].(map[string]any); ok {
		if v, ok := rm["expectedRevision"].(string); ok && v != "" {
			expectedRevision = v
			pc := Clone(patch).(map[string]any)
			cleanRouting := Clone(rm).(map[string]any)
			delete(cleanRouting, "expectedRevision")
			pc["routing"] = cleanRouting
			patch = pc
		}
	}
	var result map[string]any
	stored := map[string]any{}
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		if expectedRevision != "" && RoutingRevision(cur["routing"]) != expectedRevision {
			return ErrRoutingConflict
		}
		// 旧版 https 默认值改回上游现用的 HTTP 默认;用户这次显式写了测速地址就不动它。
		_, setTest := patch["testUrl"]
		_, setDirectTest := patch["directTestUrl"]
		if !setTest && !setDirectTest {
			s.fixLegacyTestURL(cur)
		}
		clean := prepare(cur, patch)
		if err := checkLegacyPatch(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		if err := checkDNSRawEnums(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		if err := checkCustomPolicyPatch(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		if err := normalizeClientApp(cur, clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		if err := normalizeBandwidth(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		if err := normalizeNodeScoreWeights(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		resolveServerPlaceholders(cur, clean)
		if err := normalizeServers(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		next := Merge(cur, clean)
		StripExcludedFields(next)
		// 上游不接受 null：Merge 会把 null 删键，这里补回让 Check 与显式字段校验一致。
		if v, ok := patch["clientRoutes"]; ok && v == nil {
			next["clientRoutes"] = nil
		}
		if v, ok := patch["chainProxies"]; ok && v == nil {
			next["chainProxies"] = nil
		}
		if rv, ok := patch["routing"]; ok {
			if rv == nil {
				next["routing"] = nil
			} else if rm, ok := rv.(map[string]any); ok {
				if nr, ok := next["routing"].(map[string]any); ok {
					if c, has := rm["custom"]; has && c == nil {
						nr["custom"] = nil
					}
					if pv, has := rm["policies"]; has && pv == nil {
						nr["policies"] = nil
					}
				}
			}
		}
		// autoRestart 显式传 null（整对象或 enabled/hour/days）上游按类型错误拒绝，不当作删键。
		if v, ok := patch["autoRestart"]; ok {
			if v == nil {
				next["autoRestart"] = nil
			} else if pm, ok := v.(map[string]any); ok {
				if nm, ok := next["autoRestart"].(map[string]any); ok {
					for _, k := range []string{"enabled", "hour", "days"} {
						if pv, has := pm[k]; has && pv == nil {
							nm[k] = nil
						}
					}
				}
			}
		}
		if sm, ok := next["serverInfo"].(map[string]any); ok && patch["serverInfo"] != nil {
			for _, k := range []string{"name", "icon", "iconSvg", "region"} {
				if _, has := sm[k]; !has {
					sm[k] = ""
				}
			}
		}
		dropRemovedKeys(next) // 老面板/旧备份里可能还带着业务优选字段,别让它回到库里
		if _, patched := patch["routing"]; patched {
			s.migrate(ctx, next) // 新写入的 routing 同样可能带旧字段(例如从旧备份导入)
		}
		if err := CheckWithReserved(next, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		normalizeUnlockPolicyFields(next)
		// 出站名冲突检查只跟着链式代理走(511):站点集叫成链式代理的名字 511 允许保存,
		// 站点集撞节点组 / 兜底由上面的 CheckWithReserved 先拦;只在这次改了 chainProxies 时
		// 才拿链式代理名去和节点、节点组、站点集(含兜底)比。
		if s.nameGuard != nil && patch["chainProxies"] != nil {
			if err := s.nameGuard(ctx, next); err != nil {
				return &ValidationError{Msg: err.Error()}
			}
		}
		stored, result = next, next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ErrServerNotFound 表示档案 servers 里没有这个 id。
var ErrServerNotFound = errors.New("档案里没有这台共享服务器")

// UpdateServer 在存储锁里读出 servers 里 id 对应的那一台(深拷贝),交给 change 原地修改,再把整份 servers 按 Patch 的同一套校验写回。
// 读、改、写在同一把锁里,不会和别处对档案的保存互相覆盖。change 返回错误就什么都不写;没有这台服务器回 ErrServerNotFound;
// 改完的值不合格回 *ValidationError、不落盘。返回改完的那一台(规整后)。
func (s *Service) UpdateServer(ctx context.Context, id string, change func(server map[string]any) error) (map[string]any, error) {
	var out map[string]any
	stored := map[string]any{}
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		list, _ := cur["servers"].([]any)
		idx := -1
		for i, e := range list {
			if m, ok := e.(map[string]any); ok {
				if got, _ := m["id"].(string); got == id {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			return ErrServerNotFound
		}
		srv := Clone(list[idx]).(map[string]any)
		if err := change(srv); err != nil {
			return err
		}
		next := make([]any, len(list))
		copy(next, list)
		next[idx] = srv
		clean := prepare(cur, map[string]any{"servers": next})
		if err := normalizeServers(clean); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		merged := Merge(cur, clean)
		if err := CheckWithReserved(merged, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		stored = merged
		out, _ = clean["servers"].([]any)[idx].(map[string]any)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateTargetOverrides 在存储锁里读出 routing.targetOverrides(深拷贝),交给 change 改,把返回的新列表按 Patch 的
// 同一套校验写回(只换 targetOverrides,routing 其它部分不动)。change 返回错误就什么都不写。
func (s *Service) UpdateTargetOverrides(ctx context.Context, change func(list []any) ([]any, error)) ([]any, error) {
	var out []any
	stored := map[string]any{}
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		routing, _ := cur["routing"].(map[string]any)
		raw := routing["targetOverrides"]
		if raw == nil {
			raw = []any{}
		}
		list, _ := raw.([]any)
		if list == nil {
			list = []any{}
		}
		next, err := change(Clone(list).([]any))
		if err != nil {
			return err
		}
		if next == nil {
			next = []any{}
		}
		clean := prepare(cur, map[string]any{"routing": map[string]any{"targetOverrides": next}})
		merged := Merge(cur, clean)
		s.migrate(ctx, merged)
		if err := CheckWithReserved(merged, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		stored = merged
		r, _ := merged["routing"].(map[string]any)
		out, _ = r["targetOverrides"].([]any)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdatePolicies 在存储锁里读出 routing.policies(深拷贝),交给 change 改,把返回的新列表按 Patch 的同一套校验写回
// (只换 policies,routing 其它部分不动)。change 返回错误就什么都不写;写回的内容不合格回 *ValidationError、不落盘。
// 返回写回后的 policies。读、改、写在同一把锁里,不会和别处对档案的保存互相覆盖。
func (s *Service) UpdatePolicies(ctx context.Context, change func(list []any) ([]any, error)) ([]any, error) {
	var out []any
	stored := map[string]any{}
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		routing, _ := cur["routing"].(map[string]any)
		list, _ := routing["policies"].([]any)
		next, err := change(Clone(list).([]any))
		if err != nil {
			return err
		}
		if next == nil {
			next = []any{}
		}
		clean := prepare(cur, map[string]any{"routing": map[string]any{"policies": next}})
		merged := Merge(cur, clean)
		s.migrate(ctx, merged)
		if err := CheckWithReserved(merged, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		stored = merged
		r, _ := merged["routing"].(map[string]any)
		out, _ = r["policies"].([]any)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// normalizeClientApp 校验并规整补丁里的 shareRegions / serverInfo(规则见 clientapp.NormalizeShareRegions /
// NormalizeServerInfo)。只在补丁带了这两个键时做:档案里已有的旧数据不会拦住不相关的保存。
// serverInfo 是整份覆盖(传 {} = 全用默认),所以先把 cur 里的旧值摘掉,免得被深度合并留下旧字段。
// clean 必须是 prepare 返回的副本;cur 必须是 effective 得到的副本(都可以随意改)。
func normalizeClientApp(cur, clean map[string]any) error {
	if v, ok := clean["shareRegions"]; ok {
		norm, err := clientapp.NormalizeShareRegions(v)
		if err != nil {
			return err
		}
		clean["shareRegions"] = norm
	}
	if v, ok := clean["serverInfo"]; ok {
		norm, err := clientapp.NormalizeServerInfo(v)
		if err != nil {
			return err
		}
		clean["serverInfo"] = norm
	}
	return nil
}

// resolveServerPlaceholders 把面板提交的脱敏占位(hasPassword/passwordMask/clearPassword 等)
// 按档案里已有的服务器还原成真实凭据或清空标记,避免脱敏后的档案写回把密码冲掉。
func resolveServerPlaceholders(cur, clean map[string]any) {
	raw, ok := clean["servers"].([]any)
	if !ok {
		return
	}
	oldByID := map[string]map[string]any{}
	if oldList, ok := cur["servers"].([]any); ok {
		for _, e := range oldList {
			if m, ok := e.(map[string]any); ok {
				if id, _ := m["id"].(string); id != "" {
					oldByID[id] = m
				}
			}
		}
	}
	for _, e := range raw {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		old := oldByID[id]
		// 客户端不能自带 sealed 字段,只允许沿用旧档案里的本机封存密文。
		delete(m, "passwordSealed")
		delete(m, "obfsSealed")
		_, hasPlainPw := m["password"]
		if truthyAny(m["clearPassword"]) {
			delete(m, "password")
		} else if !hasPlainPw && truthyAny(m["hasPassword"]) && old != nil {
			if pw, ok := old["password"].(string); ok && pw != "" {
				m["password"] = pw
			} else if sealed, ok := old["passwordSealed"].(string); ok && sealed != "" {
				m["passwordSealed"] = sealed
			}
		}
		if truthyAny(m["clearObfs"]) {
			delete(m, "obfs")
		} else if _, hasPlainObfs := m["obfs"]; !hasPlainObfs && truthyAny(m["hasObfs"]) && old != nil {
			if ob, ok := old["obfs"].(string); ok && ob != "" {
				m["obfs"] = ob
			} else if sealed, ok := old["obfsSealed"].(string); ok && sealed != "" {
				m["obfsSealed"] = sealed
			}
		}
		for _, k := range []string{"hasPassword", "passwordMask", "clearPassword", "hasObfs", "obfsMask", "clearObfs"} {
			delete(m, k)
		}
	}
}

func truthyAny(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

// normalizeServers 校验并规整补丁里的 servers(共享网络的服务器,规则见 shareservers.Normalize)。
// 只在补丁带了 servers 时做:档案里已有的旧数据不会拦住不相关的保存。servers 是整份数组,合并时整体替换。
func normalizeServers(clean map[string]any) error {
	v, ok := clean["servers"]
	if !ok {
		return nil
	}
	norm, err := shareservers.Normalize(v)
	if err != nil {
		return err
	}
	clean["servers"] = norm
	return nil
}

// prepare 清理 patch 里不该由客户端写的内容,返回新的 patch(不改入参)。
//   - rulesetDir 由服务端决定,客户端传的忽略;
//   - chainProxies[].node 是服务端按 link 解析出的只读摘要:link 没变就沿用旧摘要,否则丢弃(等服务端重新解析)。
func prepare(cur, patch map[string]any) map[string]any {
	out := make(map[string]any, len(patch))
	for k, v := range patch {
		if k == "rulesetDir" {
			continue
		}
		out[k] = v
	}
	if list, ok := out["chainProxies"].([]any); ok {
		out["chainProxies"] = keepChainSummaries(cur, list)
	}
	if dns, ok := out["dns"].(map[string]any); ok {
		out["dns"] = normalizeDNSUpstreamPatch(dns)
	}
	if v, has := out["clientFakeIpRange"]; has {
		out["clientFakeIpRange"] = normalizeClientFakeIPRangeValue(v)
	}
	return out
}

func keepChainSummaries(cur map[string]any, list []any) []any {
	old := map[string]map[string]any{}
	if prev, ok := cur["chainProxies"].([]any); ok {
		for _, e := range prev {
			if m, ok := e.(map[string]any); ok {
				if id, _ := m["id"].(string); id != "" {
					old[id] = m
				}
			}
		}
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			out = append(out, e) // 交给 Check / 后续校验处理
			continue
		}
		c := Clone(m).(map[string]any)
		delete(c, "node")
		for _, k := range []string{"id", "name", "link", "upstream"} {
			if v, ok := c[k].(string); ok {
				c[k] = strings.TrimSpace(v)
			}
		}
		if _, has := c["enabled"]; !has {
			c["enabled"] = true
		}
		id, _ := c["id"].(string)
		if prev, found := old[id]; found && id != "" {
			if prev["link"] == c["link"] && prev["node"] != nil {
				c["node"] = prev["node"]
			}
		}
		if c["node"] == nil {
			if sm := chainNodeSummary(c["link"]); sm != nil {
				c["node"] = sm
			} else {
				delete(c, "node")
			}
		}
		out = append(out, c)
	}
	return out
}

// chainNodeSummary 按 link 重算链式代理的只读摘要 {type,server,port}。
// 解析不出(或不是一个节点)时返回 nil,与原 Node 的 normalizeChainProxies 一致。
func chainNodeSummary(raw any) any {
	link, _ := raw.(string)
	link = strings.TrimSpace(link)
	if link == "" {
		return nil
	}
	n, err := sub.ParseChainNode(link)
	if err != nil || n == nil {
		return nil
	}
	return map[string]any{"type": n.Type, "server": n.Server, "port": float64(n.ServerPort)}
}

// DefaultGroups 返回默认节点组(含内置直连 / 拒绝),由核心补全字段。
func (s *Service) DefaultGroups(ctx context.Context) ([]any, error) {
	if s.core == nil {
		return nil, ErrCoreUnavailable
	}
	groups, err := s.core.NormalizeGroups(ctx, DefaultGroupsInput())
	if err != nil {
		return nil, err
	}
	return trimDefaultGroups(groups), nil
}

// /defaults/groups 的 462/511 现场返回的是 defaultGroups() 原始对象：内置直连/拒绝带
// enabled，但「所有-自动」「所有-手动」不带 enabled/iconScale/keywordMode/testUrl/expectedStatus。
// core normalizeGroups 会补全这些通用字段，这里按 511 默认组对象裁掉多出的规整字段。
func trimDefaultGroups(groups []any) []any {
	out := make([]any, 0, len(groups))
	for _, e := range groups {
		m, ok := e.(map[string]any)
		if !ok {
			out = append(out, e)
			continue
		}
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		switch cp["id"] {
		case "all-auto":
			for _, k := range []string{"enabled", "iconScale", "keywordMode", "testUrl", "expectedStatus"} {
				delete(cp, k)
			}
		case "all-manual":
			for _, k := range []string{"enabled", "iconScale", "keywordMode"} {
				delete(cp, k)
			}
		}
		out = append(out, cp)
	}
	return out
}

// CoreAdapter 把 *core.Client 适配成 Core。
type CoreAdapter struct{ C *core.Client }

// MigrateRouting 实现 Core。
func (a CoreAdapter) MigrateRouting(ctx context.Context, routing map[string]any) (map[string]any, bool, error) {
	var res struct {
		Routing map[string]any `json:"routing"`
		Changed bool           `json:"changed"`
	}
	if err := a.C.CallInto(ctx, "migrateStoredRouting", []any{routing}, &res); err != nil {
		return nil, false, err
	}
	return res.Routing, res.Changed, nil
}

// NormalizeGroups 实现 Core。
func (a CoreAdapter) NormalizeGroups(ctx context.Context, groups []any) ([]any, error) {
	var out []any
	if err := a.C.CallInto(ctx, "normalizeGroups", []any{groups}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeNodeScoreWeights(clean map[string]any) error {
	v, ok := clean["nodeScoreWeights"]
	if !ok {
		return nil
	}
	w, err := scoreweights.Normalize(v)
	if err != nil {
		return err
	}
	clean["nodeScoreWeights"] = map[string]any{"latency": w.Latency, "download": w.Download, "jitter": w.Jitter}
	return nil
}

func normalizeBandwidth(clean map[string]any) error {
	v, ok := clean["bandwidth"]
	if !ok {
		return nil
	}
	norm, err := bandwidth.NormalizeSettings(v)
	if err != nil {
		return err
	}
	raw, _ := v.(map[string]any)
	out := map[string]any{
		"intervalHours": float64(norm.IntervalHours),
		"maxDownloadMB": float64(norm.MaxDownloadMB),
	}
	// 511:intervalUnit / startHour 只有补丁里显式写了才落盘(默认值不反向写回);
	// 已有显式值时 merge 会保留。
	if _, has := raw["intervalUnit"]; has {
		out["intervalUnit"] = norm.IntervalUnit
	}
	if _, has := raw["startHour"]; has {
		out["startHour"] = float64(norm.StartHour)
	}
	// 上游 v0.1.493 的测速站点:有才写,没写就不落盘(保持老档案形态,也让「没设过」可区分)
	if norm.Endpoint != "" {
		out["endpoint"] = norm.Endpoint
	}
	// 显式传 customUrl（包括空串）时要落盘：从自定义切回内置站点时面板会带 "" 清空旧地址。
	if _, has := raw["customUrl"]; has {
		out["customUrl"] = norm.CustomURL
	} else if norm.CustomURL != "" {
		out["customUrl"] = norm.CustomURL
	}
	clean["bandwidth"] = out
	return nil
}
