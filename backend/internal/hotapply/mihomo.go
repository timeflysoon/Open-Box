package hotapply

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"

	"github.com/timeflysoon/Open-Box/backend/internal/hotswap"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
)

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
	built, err := s.Build(ctx)
	if err != nil {
		return Result{OK: false, Reason: "generate", Message: err.Error()}
	}
	if built == nil || built.Config == nil {
		return Result{OK: false, Reason: "generate", Message: "没有生成出配置"}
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

	// 511:整份配置都可以在线 reload;changed 按变化的顶层配置段落数算
	// (与 .5 日志「已在线加载 dns、proxies...」及 applied.changed 对应)。
	var changedKeys []string
	for _, key := range unionKeys(deployed, fresh) {
		if hotswap.Canonical(deployed[key]) != hotswap.Canonical(fresh[key]) {
			changedKeys = append(changedKeys, key)
		}
	}
	if len(changedKeys) == 0 {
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
		return Result{OK: false, Reason: "error", Message: "配置文件写不回去:" + err.Error()}
	}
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
	return Result{OK: true, Changed: changed}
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
