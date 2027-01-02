// Package hotapply 把「不需要重启内核的改动」在线换进正在跑的内核。
//
// 对齐上游 v0.1.462 的 api/hot-apply.mjs:档案 / 节点 / 节点组 / 订阅一改,就按此刻的设置重新算一份
// 配置,和内核正在跑的比 —— 只有出站 / endpoint 变了(订阅节点、节点组、故障转移子组、链式代理、
// 站点集 selector),就用内核的在线接口换掉,不重启;别的部分(DNS、分流规则、入站、入口放行、
// dnsmasq)只能重启,由「待重启」提示汇总,不自动重启。
//
// 两个内核各一条:
//   - sing-box:PUT /openbox/outbounds(tcp13 起的内核补丁),换之前把「运行中的配置 + 新出站」整份
//     sing-box check 一遍,换完把 config.json 写成新的(运行中的配置和内核里的始终是同一份);
//   - mihomo:写 mihomo.hot.yaml(工作目录内),PUT /configs?force=true 让它整份重载——511 实测
//     会在线加载变化的 dns / proxies / proxy-groups / rule-providers / rules 等段落,内核不重启。
//
// 失败一律不动 config.json / mihomo.yaml:内核里的还是旧的、盘上也是旧的,「待重启」照常提示
// (nodes 这条原因不会被记成已应用,见 singbox.Applied.RecordNodes)。
package hotapply

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// Result 是一次在线更新的结论。OK 为假时配置文件一个字节都没动。
type Result struct {
	// OK:这次没有出错(包括「什么都没变」和「内核没在跑,跳过」)。
	OK bool
	// Skipped:跳过的原因(not-running / not-deployed / deploying)。空 = 真的跑了一轮。
	Skipped string
	// Reason:失败的原因码(generate / plan / validate / kernel / kernel-old / kernel-error / error)。
	Reason  string
	Message string
	// Changed 是要换的条目数(出站 + endpoint + 删除),0 = 出站没变。
	Changed int
	// NodeDirect 是这次改写过的规则集 tag(订阅和节点站点直连的两份)。
	NodeDirect []string
	// ChainInvalid 表示这次失败是 511 的「链式代理上游无效或存在循环」(仅 mihomo):
	// 上层(档案 / 节点组 PUT 的 applied)据此把待重启原因按 511 报成 system。
	ChainInvalid bool

	Created  []string
	Replaced []string
	Removed  []string

	// RolledBack 为真表示切换失败后已把内核恢复到应用前状态;RollbackFailed 为真表示
	// 恢复也失败了(内核与盘上新旧不一致,存在 Fail-Open 风险,调用方必须按失败处理)。
	RolledBack     bool
	RollbackFailed bool
}

// NodeTracker 把「节点这一组已应用」记下来(*singbox.Applied 满足)。nil = 不记。
type NodeTracker interface {
	RecordNodes(ctx context.Context) error
}

// EntryTracker 是可选能力:入口旁路在线应用后把被覆盖的系统明细(bypass_ports 等)记为已应用。
type EntryTracker interface {
	RecordEntry(ctx context.Context, codes ...string) error
}

// RuntimeRulesTracker 是可选能力:sing-box 经 runtime.routeRules / dnsRules 在线换入规则后,
// 把 route / dns 规则相关的待重启明细记为已应用(不改其它组)。
type RuntimeRulesTracker interface {
	RecordRuntimeRules(ctx context.Context, route, dns bool) error
}

// WholeTracker 是可选能力:内核整份配置被热加载(mihomo 的 PUT /configs 就是整份 reload)之后,
// 把「此刻的全部输入」一次性记为已应用(511 实测:mihomo 下改分流热更新后 pendingRestart 为 false)。
// sing-box 的在线更新只换出站,不用这个,仍走 RecordNodes。
type WholeTracker interface {
	RecordWhole(ctx context.Context) error
}

// Service 按当前内核分派到两条在线更新流程,并负责攒批。
type Service struct {
	// Kernel 返回当前路由器选择的内核(空 = sing-box,与 system.ReadRouterKernel 的默认一致)。
	Kernel func() (string, error)
	// Running 报告内核服务此刻在不在跑(不在跑就没有「在线」可言)。
	Running func(ctx context.Context) (bool, error)
	// Deploying 报告此刻有没有一次部署在进行。有就跳过:那次部署会把所有改动一起应用。
	Deploying func() bool
	// Infra 非 nil 时,在真正热应用之前先问一遍:当前待重启明细里若有 511 的「需要重新部署」类改动
	// (DNS 基础设施 / 入口基础设施),就回 OK=false + Reason + Message,不生成、不写盘、不碰内核。
	// 对应 511 的 applied{ok:false, reason, message}(如「DNS 接管方式变化需要重新部署」),实测 .5。
	Infra func(ctx context.Context) (reason, message string)
	// InfraEarly 非 nil 时在生成配置之前先问:511 只有 DNS 接管方式(dns.mode)变化会压过生成配置,
	// 回 OK=false + Reason + Message 且不生成、不写盘、不碰内核。其余基础设施类走 Infra(在 mihomo 里
	// 排到坏链 generate 检查之后,见 MihomoSwap.Infra)。
	InfraEarly func(ctx context.Context) (reason, message string)

	SignBox *SingBoxSwap
	Mihomo  *MihomoSwap

	Track NodeTracker
	Log   *slog.Logger
	// OnApplied 在一轮在线更新真正应用成功(OK 且不是 Skipped)之后调用;可为 nil。
	OnApplied func(ctx context.Context, r Result)

	// Debounce 是攒批时长,默认 1.5 秒(上游 debounceMs;保存一次订阅会连着写好几处)。
	Debounce time.Duration

	// Store 非 nil 时,Start 会订阅它的写入通知(profile / groups / subscriptions / nodes)。
	Store *store.Store

	timer   *time.Timer
	timerMu sync.Mutex
	stopped atomic.Bool
	busy    atomic.Bool
	again   atomic.Bool
	bgCtx   context.Context
}

func (s *Service) log() *slog.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) debounce() time.Duration {
	if s.Debounce > 0 {
		return s.Debounce
	}
	return 1500 * time.Millisecond
}

// Busy 报告有没有一轮在线更新排着或正在跑(上游 hotApplier.busy())。
func (s *Service) Busy() bool {
	if s == nil {
		return false
	}
	if s.busy.Load() {
		return true
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	return s.timer != nil
}

// Request 排一次在线更新(攒批)。连续调用只跑最后一轮。
func (s *Service) Request() {
	if s == nil || s.stopped.Load() {
		return
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(s.debounce(), func() {
		s.timerMu.Lock()
		s.timer = nil
		bg := s.bgCtx
		s.timerMu.Unlock()
		s.Run(bg)
	})
}

// RunNow 立刻跑一轮并等结果(定时刷新订阅拉完之后用,日志里能写清楚换没换进去)。
func (s *Service) RunNow(ctx context.Context) Result {
	if s == nil {
		return Result{OK: true}
	}
	s.timerMu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerMu.Unlock()
	return s.Run(ctx)
}

// Run 跑一轮(同一时刻只有一轮;跑的时候又来的改动,跑完再补一轮)。
func (s *Service) Run(ctx context.Context) Result {
	if s == nil {
		return Result{OK: true}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.busy.CompareAndSwap(false, true) {
		s.again.Store(true)
		return Result{OK: true, Skipped: "busy"}
	}
	defer s.busy.Store(false)
	var last Result
	for {
		s.again.Store(false)
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		last = s.Apply(rctx)
		cancel()
		if last.OK && last.Skipped == "" {
			parts := make([]string, 0, 4)
			if n := len(last.Created); n > 0 {
				parts = append(parts, "新增 "+strconv.Itoa(n))
			}
			if n := len(last.Replaced); n > 0 {
				parts = append(parts, "替换 "+strconv.Itoa(n))
			}
			if n := len(last.Removed); n > 0 {
				parts = append(parts, "删除 "+strconv.Itoa(n))
			}
			if len(last.NodeDirect) > 0 {
				parts = append(parts, "订阅和节点站点直连的地址")
			}
			if len(parts) > 0 {
				s.log().Info("[hot] 在线更新:" + strings.Join(parts, "、") + ",内核没有重启")
			}
		} else if !last.OK {
			s.log().Warn("[hot] 出站没能在线更新(" + firstNonEmpty(last.Message, last.Reason) + "),要重启内核才生效")
		}
		if !s.again.Load() {
			if last.OK && last.Skipped == "" && s.OnApplied != nil {
				s.OnApplied(ctx, last)
			}
			return last
		}
	}
}

func firstNonEmpty(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

// Start 订阅存储变更并先对一轮账(面板停着时改过的、上次没换进去的),返回停止函数。
//
// 起来先跑一轮是上游的做法(createHotApplier 的 start → request):上一次在线更新失败、或者改动
// 发生在面板没开的时候,重启面板之后第一轮就能补上。
func (s *Service) Start(ctx context.Context) func() {
	if s == nil {
		return func() {}
	}
	s.timerMu.Lock()
	s.bgCtx = ctx
	s.timerMu.Unlock()
	s.stopped.Store(false)
	if s.Store != nil {
		s.Store.OnChange(func(name string) {
			if !touchesConfig(name) {
				return
			}
			s.Request()
		})
	}
	s.Request()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.stopped.Store(true)
			s.timerMu.Lock()
			if s.timer != nil {
				s.timer.Stop()
				s.timer = nil
			}
			s.timerMu.Unlock()
		})
	}
}

// touchesConfig:只有这四份数据会影响配置。别的键(用量、测速历史、面板设置、部署记录……)写得很勤,
// 每写一次都重算一遍配置没必要(上游是整体 onChange,但它的配置比我们便宜)。
func touchesConfig(name string) bool {
	switch name {
	case "profile", "groups", "subscriptions", "nodes":
		return true
	}
	return false
}

// Apply 按当前内核选一条流程,跑一次。
func (s *Service) Apply(ctx context.Context) Result {
	if s == nil || s.Kernel == nil {
		return Result{OK: true, Skipped: "no-kernel"}
	}
	k, err := s.Kernel()
	if err != nil {
		return Result{OK: false, Reason: "error", Message: "读不到当前内核:" + err.Error()}
	}
	running, why := s.running(ctx)
	if !running {
		switch why {
		case "":
			return Result{OK: true, Skipped: "not-running"}
		case "deploying":
			return Result{OK: true, Skipped: "deploying"}
		default:
			// 读不到服务状态:不动手,也不算失败(下一次改动 / 一轮攒批会重试)
			return Result{OK: true, Skipped: "status", Message: why}
		}
	}
	// 511:DNS 接管方式(dns.mode)变化在生成配置之前就拦住(实测 .5:dns.mode 与坏链一起改报
	// dns-infrastructure,压过 generate)。
	if s.InfraEarly != nil {
		if reason, msg := s.InfraEarly(ctx); reason != "" {
			return Result{OK: false, Reason: reason, Message: msg}
		}
	}
	if k == system.KernelMihomo {
		if s.Mihomo == nil {
			return Result{OK: true, Skipped: "not-wired"}
		}
		// mihomo 的 Infra gate 在 MihomoSwap.Apply 里、坏链 generate 检查之后(511 实测 .5)。
		return s.Mihomo.Apply(ctx, s.Track, s.Deploying)
	}
	// 511:基础设施类改动(DNS 接管方式 / DNS 基础设置 / TUN、监听或系统入口)不做在线热更新,
	// 回 ok:false + reason + message,等用户重新部署(见 511 kernel.(*Manager).applyMihomoHotConfig)。
	if s.Infra != nil {
		if reason, msg := s.Infra(ctx); reason != "" {
			return Result{OK: false, Reason: reason, Message: msg}
		}
	}
	if s.SignBox == nil {
		return Result{OK: true, Skipped: "not-wired"}
	}
	return s.SignBox.Apply(ctx, s.Track, s.Deploying)
}

// Running 是给两条流程共用的「内核在不在跑」判断。
func (s *Service) running(ctx context.Context) (bool, string) {
	if s.Running == nil {
		return true, ""
	}
	ok, err := s.Running(ctx)
	if err != nil {
		return false, "读不到内核服务状态,先不换:" + err.Error()
	}
	if !ok {
		return false, ""
	}
	if s.Deploying != nil && s.Deploying() {
		// 正在部署:那次会把所有改动一起应用,这里插进去只会和它抢配置文件
		return false, "deploying"
	}
	return true, ""
}
