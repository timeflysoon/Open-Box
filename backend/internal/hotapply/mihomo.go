package hotapply

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/hotswap"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// MihomoChainInvalidMessage 是 511 在 mihomo 内核下发现启用中的链式代理上游无效或存在循环时的
// applied.message(511 实测 .5:reason=generate, ok=false, changed=0;sing-box 内核下不拦)。
const MihomoChainInvalidMessage = "有链式代理的上游无效或存在循环，无法切换到 mihomo"

// MihomoSwap 是 mihomo 的在线更新流程。
//
// 511(.5 实测日志)对 mihomo 的在线更新就是整份配置 reload:PUT /configs?force=true,
// 会同时在线加载变化的 dns、proxies、proxy-groups、rule-providers、rules 等段落,不重启内核;
// applied.changed 是变化的顶层段落数(只变指针节点时 = 1,例如 probes 只变 proxies)。
type MihomoSwap struct {
	ConfigFile string // mihomo.yaml
	// HotFile 是给内核读的那份临时配置;必须位于 mihomo 的 -d 工作目录(<DataDir>/mihomo)或其允许路径内,
	// 否则 PUT /configs 会被 mihomo 的路径校验以 400 拒绝(上游 v0.1.511 同样放在它的工作目录里)。
	HotFile string
	// Build 按此刻的设置现算一份配置。
	Build func(ctx context.Context) (*mihomo.BuildResult, error)
	// Parse 把已部署的 mihomo.yaml 读回 map(mihomo.ParseYAML)。
	Parse func(raw []byte) (map[string]any, error)
	// Marshal 把装配结果写成 YAML(mihomo.MarshalYAML)。
	Marshal func(v any) ([]byte, error)
	// WriteConfig 原子写 mihomo.yaml;WriteHot 写临时文件。都是 0600。
	WriteConfig func(data []byte) error
	WriteHot    func(data []byte) error
	// Controller 从 mihomo.yaml 里读控制地址和 secret。
	Controller func() (addr, secret string, err error)
	Do         Doer
	// SyncPlan 非 nil:重载成功之后把新的故障转移计划交给调用方(见 SingBoxSwap.SyncPlan)。
	SyncPlan func(ctx context.Context, plan any)
	// Profile 非 nil 时,生成配置后核对启用的链式代理是否都还在生成的 proxies 里;有被核心丢掉的
	// (上游无效 / 上游是内置直连拒绝 / 上游停用 / 成环)按 511 回 generate 失败,不写盘不热更新。
	Profile func(ctx context.Context) (map[string]any, error)
	// WriteInputs 非 nil 时在热加载成功(或配置无变化)后把当前输入指纹写回 mihomo.inputs;
	// 对齐 511:输入指纹文件随已应用配置更新,写失败不影响本轮在线更新结果。
	WriteInputs func(data []byte) error
	// Infra 非 nil 时,坏链 generate 检查通过之后、真正 reload 之前问一遍基础设施类 gate
	// (DNS 基础设置 / TUN、监听或系统入口)。511 实测(.5):这些和坏链一起改时报 generate 坏链失败。
	Infra func(ctx context.Context) (reason, message string)
	// SnapshotSelections 非 nil 时在生成配置之前读取当前快照(并发提交时用于比对)。
	SnapshotSelections func() (snapshot map[string]any, pending map[string]any, err error)
	// CommitSelections 非 nil 时,在成功热加载之后原子提交生效的选择;失败会回滚内核与配置。
	CommitSelections func(ctx context.Context, base, applied map[string]any) error
	// MigrateSelections 非 nil 时,在配置生效后把选择迁移 / 恢复到内核 selector;
	// 返回最终实际生效的选择(供 CommitSelections 提交),失败会回滚内核与配置。
	MigrateSelections func(ctx context.Context, config map[string]any, base, applied map[string]any) (map[string]any, error)
	// EntryFile / ApplyEntry / DNSForward / SnapshotDNS 与 SingBoxSwap 同义。
	EntryFile   string
	ApplyEntry  func(ctx context.Context, entry string) error
	DNSForward  func(ctx context.Context) error
	SnapshotDNS func(ctx context.Context) (func(context.Context) error, error)
}

// Apply 跑一次。失败时 mihomo.yaml 一个字节都不动。
func (s *MihomoSwap) Apply(ctx context.Context, track NodeTracker, deploying func() bool) Result {
	raw, err := os.ReadFile(s.ConfigFile)
	if err != nil {
		return Result{OK: true, Skipped: "not-deployed"}
	}
	deployed, err := s.Parse(raw)
	if err != nil {
		return Result{OK: true, Skipped: "not-deployed"}
	}
	baseSnapshot := map[string]any{}
	pendingSelections := map[string]any{}
	hasPendingInfo := false
	if s.CommitSelections != nil && s.SnapshotSelections != nil {
		base, pending, serr := s.SnapshotSelections()
		if serr != nil {
			return Result{OK: false, Reason: "error", Message: "读取选中项失败:" + serr.Error()}
		}
		hasPendingInfo = true
		if base != nil {
			baseSnapshot = base
		}
		pendingSelections = pending
	}
	built, err := s.Build(ctx)
	if err != nil {
		return Result{OK: false, Reason: "generate", Message: err.Error()}
	}
	if built == nil || built.Config == nil {
		return Result{OK: false, Reason: "generate", Message: "没有生成出配置"}
	}
	if s.Profile != nil {
		if prof, perr := s.Profile(ctx); perr == nil && invalidMihomoChains(prof, built.Config) {
			return Result{OK: false, Reason: "generate", Message: MihomoChainInvalidMessage, ChainInvalid: true}
		}
	}
	if s.Infra != nil {
		if reason, msg := s.Infra(ctx); reason != "" {
			return Result{OK: false, Reason: reason, Message: msg}
		}
	}
	// OrderedMap → map(两边都用 JSON 的规范形态比,数字、嵌套对象的口径才一致)
	jsonBytes, err := json.Marshal(built.Config)
	if err != nil {
		return Result{OK: false, Reason: "generate", Message: "序列化配置失败:" + err.Error()}
	}
	var fresh map[string]any
	if err := json.Unmarshal(jsonBytes, &fresh); err != nil {
		return Result{OK: false, Reason: "generate", Message: "序列化配置失败:" + err.Error()}
	}
	applied := built.SelectionsAny()

	// 511:整份配置都可以在线 reload;changed 按变化的顶层配置段落数算
	// (与 .5 日志「已在线加载 dns、proxies...」及 applied.changed 对应)。
	var changedKeys []string
	for _, key := range unionKeys(deployed, fresh) {
		if hotswap.Canonical(deployed[key]) != hotswap.Canonical(fresh[key]) {
			changedKeys = append(changedKeys, key)
		}
	}
	if len(changedKeys) == 0 {
		oldEntry := ""
		if s.EntryFile != "" {
			if b, rerr := os.ReadFile(s.EntryFile); rerr == nil {
				oldEntry = strings.TrimSpace(string(b))
			}
		}
		desiredEntry := strings.TrimSpace(built.Entry)
		entryChanged := s.EntryFile != "" && s.ApplyEntry != nil && desiredEntry != oldEntry
		var dnsRestore func(context.Context) error
		if (entryChanged || s.DNSForward != nil) && s.SnapshotDNS != nil {
			if fn, serr := s.SnapshotDNS(ctx); serr == nil {
				dnsRestore = fn
			}
		}
		rollbackEntryDNS := func() {
			if entryChanged && s.ApplyEntry != nil {
				_ = s.ApplyEntry(ctx, oldEntry)
			}
			if dnsRestore != nil {
				_ = dnsRestore(ctx)
			}
		}
		// 配置和已部署的一模一样(比如只改了停用的链式代理):511 实测 applied{changed:0, ok:true,
		// pendingRestart:{pending:false}} —— 此刻输入也算「已应用」,不然只改停用条目会一直挂着待重启。
		if deploying == nil || !deploying() {
			if entryChanged {
				if err := s.ApplyEntry(ctx, desiredEntry); err != nil {
					return Result{OK: false, Reason: "error", RolledBack: true, Message: "更新入口规则失败:" + err.Error()}
				}
			}
			if s.DNSForward != nil {
				if err := s.DNSForward(ctx); err != nil {
					rollbackEntryDNS()
					return Result{OK: false, Reason: "error", RolledBack: entryChanged, Message: "更新 DNS 转发失败:" + err.Error()}
				}
			}
			// 配置完全没变时选择器结构没变,不跑迁移(PUT selector 会在重启 / 重载时把实时选择改回旧快照);
			// 有待生效选择(或旧调用方没有快照信息)时仍提交,消费待生效项并同步快照。
			if !hasPendingInfo || len(pendingSelections) > 0 {
				if s.CommitSelections != nil {
					if err := s.CommitSelections(ctx, baseSnapshot, applied); err != nil {
						rollbackEntryDNS()
						return Result{OK: false, Reason: "error", Message: "保存选中项失败:" + err.Error()}
					}
				}
			}
			s.writeInputFingerprint(built)
		}
		if track != nil && !(deploying != nil && deploying()) {
			if wt, ok := track.(WholeTracker); ok {
				_ = wt.RecordWhole(ctx)
			} else {
				_ = track.RecordNodes(ctx)
			}
		}
		return Result{OK: true}
	}
	changed := len(changedKeys)

	text, err := s.Marshal(built.Config)
	if err != nil {
		return Result{OK: false, Reason: "generate", Message: "生成 mihomo 配置失败:" + err.Error()}
	}
	if err := s.WriteHot(text); err != nil {
		return Result{OK: false, Reason: "error", Message: "写临时配置失败:" + err.Error()}
	}
	defer func() { _ = os.Remove(s.HotFile) }()

	addr, secret, err := s.Controller()
	if err != nil {
		return Result{OK: false, Reason: "kernel", Message: err.Error()}
	}
	do := s.Do
	if do == nil {
		do = DoHTTP(addr, secret)
	}
	body, _ := json.Marshal(map[string]any{"path": s.HotFile})
	// force=true:同一路径的文件内容变了,不让内核按「路径没变」当缓存
	status, resp, err := do(ctx, http.MethodPut, "/configs?force=true", body, secret)
	if err != nil {
		return Result{OK: false, Reason: "kernel", Message: "内核接口不通:" + err.Error()}
	}
	if status < 200 || status >= 300 {
		return Result{OK: false, Reason: "kernel-error", Message: kernelMessage(resp, status)}
	}
	if deploying != nil && deploying() {
		// 部署刚好开始了:盘上那份交给它,这次不写
		return Result{OK: true, Changed: changed}
	}
	// 内核已按新配置跑起来了:盘上那份也换成新的(两者始终一致)
	if err := s.WriteConfig(text); err != nil {
		if rerr := s.rollbackConfig(ctx, do, secret, raw); rerr != nil {
			return Result{OK: false, Reason: "error", RollbackFailed: true,
				Message: "配置文件写不回去:" + err.Error() + ";内核回滚失败:" + rerr.Error()}
		}
		return Result{OK: false, Reason: "error", RolledBack: true, Message: "配置文件写不回去:" + err.Error()}
	}
	oldEntry := ""
	if s.EntryFile != "" {
		if b, rerr := os.ReadFile(s.EntryFile); rerr == nil {
			oldEntry = strings.TrimSpace(string(b))
		}
	}
	desiredEntry := strings.TrimSpace(built.Entry)
	entryChanged := s.EntryFile != "" && s.ApplyEntry != nil && desiredEntry != oldEntry
	var dnsRestore func(context.Context) error
	dnsApplied := false
	if (entryChanged || s.DNSForward != nil) && s.SnapshotDNS != nil {
		if fn, serr := s.SnapshotDNS(ctx); serr == nil {
			dnsRestore = fn
		}
	}
	rollbackAll := func(reason string) Result {
		if entryChanged && s.ApplyEntry != nil {
			_ = s.ApplyEntry(ctx, oldEntry)
		}
		if dnsApplied && dnsRestore != nil {
			if rerr := dnsRestore(ctx); rerr != nil {
				reason += ";DNS 回滚失败:" + rerr.Error()
			}
		}
		if rerr := s.rollbackConfig(ctx, do, secret, raw); rerr != nil {
			return Result{OK: false, Reason: "error", RollbackFailed: true,
				Message: reason + ";内核回滚失败:" + rerr.Error()}
		}
		if werr := s.WriteConfig(raw); werr != nil {
			return Result{OK: false, Reason: "error", RollbackFailed: true,
				Message: reason + ";内核已回滚但旧配置写不回去:" + werr.Error()}
		}
		return Result{OK: false, Reason: "error", RolledBack: true, Message: reason}
	}
	if s.MigrateSelections != nil {
		migrated, merr := s.MigrateSelections(ctx, fresh, baseSnapshot, applied)
		if merr != nil {
			return rollbackAll("恢复节点选择失败:" + merr.Error())
		}
		if migrated != nil {
			applied = migrated
		}
	}
	if entryChanged {
		if err := s.ApplyEntry(ctx, desiredEntry); err != nil {
			return rollbackAll("更新入口规则失败:" + err.Error())
		}
	}
	if s.DNSForward != nil {
		dnsApplied = true
		if err := s.DNSForward(ctx); err != nil {
			return rollbackAll("更新 DNS 转发失败:" + err.Error())
		}
	}
	if s.CommitSelections != nil {
		if cerr := s.CommitSelections(ctx, baseSnapshot, applied); cerr != nil {
			return rollbackAll("保存选中项失败:" + cerr.Error())
		}
	}
	s.writeInputFingerprint(built)
	if track != nil {
		// 记不上只影响右上角提示(会多报一次重启),不影响这次换的结果。
		// mihomo 是整份配置 reload(不是 sing-box 那种只换出站):此刻的输入全都被内核用上了,
		// 整份重记基线(511 实测:改分流热更新后 pendingRestart=false)。
		if wt, ok := track.(WholeTracker); ok {
			_ = wt.RecordWhole(ctx)
		} else {
			_ = track.RecordNodes(ctx)
		}
	}
	if s.SyncPlan != nil {
		s.SyncPlan(ctx, built.Failover)
	}
	if entryChanged {
		changed++
	}
	return Result{OK: true, Changed: changed}
}

// rollbackConfig 把 mihomo 内核恢复成应用前的配置(oldRaw):
// 写回临时文件后再次整份 reload。失败返回错误,调用方标记 RollbackFailed。
func (s *MihomoSwap) rollbackConfig(ctx context.Context, do Doer, secret string, oldRaw []byte) error {
	if do == nil {
		return fmt.Errorf("没有内核控制接口")
	}
	if s.HotFile == "" {
		return fmt.Errorf("没有临时配置文件路径")
	}
	if s.WriteHot != nil {
		if err := s.WriteHot(oldRaw); err != nil {
			return err
		}
	} else if err := os.WriteFile(s.HotFile, oldRaw, 0o600); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"path": s.HotFile})
	status, resp, err := do(ctx, http.MethodPut, "/configs?force=true", body, secret)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("%s", kernelMessage(resp, status))
	}
	return nil
}

func (s *MihomoSwap) writeInputFingerprint(built *mihomo.BuildResult) {
	if s.WriteInputs == nil || built == nil || built.Fingerprint == "" {
		return
	}
	_ = s.WriteInputs([]byte(built.Fingerprint))
}

func unionKeys(a, b map[string]any) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ChainInvalid 报告当前档案在 mihomo 下是否有启用的链式代理会被核心丢掉(上游无效 / 成环)。
// 生成配置失败或没接 Profile 时按「没有坏链」处理。
func (s *MihomoSwap) ChainInvalid(ctx context.Context) bool {
	if s == nil || s.Build == nil || s.Profile == nil {
		return false
	}
	prof, err := s.Profile(ctx)
	if err != nil {
		return false
	}
	built, err := s.Build(ctx)
	if err != nil || built == nil || built.Config == nil {
		return false
	}
	return invalidMihomoChains(prof, built.Config)
}

// enabledChainNames 是档案里启用的、能解析出节点的链式代理名(与 kernelgen.chainNodes 同一口径)。
func enabledChainNames(prof map[string]any) []string {
	list, _ := prof["chainProxies"].([]any)
	var out []string
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok || m == nil {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		link, _ := m["link"].(string)
		link = strings.TrimSpace(link)
		up, _ := m["upstream"].(string)
		up = strings.TrimSpace(up)
		if name == "" || link == "" || up == "" {
			continue
		}
		if n, err := sub.ParseChainNode(link); err != nil || n == nil {
			continue
		}
		out = append(out, name)
	}
	return out
}

// invalidMihomoChains 报告启用中的链式代理有没有被核心从 mihomo 配置里丢掉(上游无效 / 成环)。
// 核心的 resolveChainNodes 对坏链是静默丢弃(不进 proxies),511 的 mihomo 热更新遇到这种情况
// 直接回 generate 失败「有链式代理的上游无效或存在循环，无法切换到 mihomo」。
func invalidMihomoChains(prof map[string]any, cfg *mihomo.OrderedMap) bool {
	names := enabledChainNames(prof)
	if len(names) == 0 || cfg == nil {
		return false
	}
	raw, _ := cfg.Get("proxies")
	have := map[string]bool{}
	add := func(v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		if n, _ := m["name"].(string); n != "" {
			have[n] = true
		}
	}
	switch list := raw.(type) {
	case []any:
		for _, it := range list {
			add(it)
		}
	case []map[string]any:
		for _, it := range list {
			add(it)
		}
	}
	for _, n := range names {
		if !have[n] {
			return true
		}
	}
	return false
}
