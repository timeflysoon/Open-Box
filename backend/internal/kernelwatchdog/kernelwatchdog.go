// Package kernelwatchdog 是面板运行期的内核看门狗,对齐上游 v0.1.511(collector.KernelWatchdog)。
//
// 要解决的问题:procd / systemd 的重启限流放弃之后,内核就那么停着,用户只看到网络断了;
// 或者它一直在「起来 → 崩 → 起来」之间空转。看门狗在面板侧独立观察,按 511 实测的口径处理:
//
//   - 约 60 秒看一次内核在不在跑;
//   - 面板自己刚重启过内核(kernelrestart.Last)之后约 60 秒内不动作 —— 那时「没在跑」多半只是还没起来;
//   - 开机自启关着时不动作 —— 那是用户手动停的,或部署失败回滚时关掉的,面板不该替人把它拉起来;
//   - 有部署正在进行时不动作(不跟部署抢内核);
//   - 第一次发现「内核异常停机」:把内核拉起来。起来了就记一行
//     「[watchdog] 检测到内核异常停机,已自动拉起恢复运行(最近日志:%s)」,继续看;
//   - 拉起来之后内核仍没在跑:熔断,记
//     「[watchdog] 内核异常停机且自动恢复失败(%s),已恢复直连。最近内核日志:%s」;
//   - 10 分钟内再次异常:熔断,记
//     「[watchdog] 内核在 %s 内再次异常熔断停机,已恢复直连。最近内核日志:%s」。
//
// 熔断 = 停内核 + 恢复直连(还原 DNS、撤代理侧防火墙)+ 关开机自启,并把最近一次部署状态写成 verify + 这句提示。
//
// 以上都是 .5(v0.1.511)真机实测出来的行为,不是 462 的设计:462 的 panel/server 里没有这个看门狗。
package kernelwatchdog

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

// 默认值(511 实测:约 60 秒一拍、约 60 秒宽限、10 分钟窗口)。
const (
	DefaultInterval    = 60 * time.Second
	DefaultGrace       = 60 * time.Second
	DefaultWindow      = 10 * time.Minute
	DefaultVerifyAfter = 2 * time.Second
	DefaultVerifyWait  = 4 * time.Second
)

// NoCrashSummary 是「系统日志里找不到明确崩溃 / FATAL」时放进提示里的那句话(511 逐字)。
const NoCrashSummary = "未在系统日志中找到明确崩溃/FATAL 记录"

// Kernel 是看门狗看到的内核与面板(测试里换假的;main.go 里用 svcCtl + deploystate 装配)。
type Kernel interface {
	// Running 内核此刻在不在跑。
	Running(ctx context.Context) (bool, error)
	// Autostart 开机自启是否打开。
	Autostart(ctx context.Context) (bool, error)
	// Restart 把内核拉起来。
	Restart(ctx context.Context) error
	// CrashSummary 最近内核日志里的崩溃摘要;找不到就返回 NoCrashSummary。
	CrashSummary(ctx context.Context) string
	// Fuse 熔断:停内核、恢复直连、关开机自启。
	Fuse(ctx context.Context) error
	// Busy 此刻有没有部署在跑。
	Busy() bool
	// DeployStageRunning 持久化的最近一次部署状态是否是 running(530 的 isDeployStageRunning)。
	DeployStageRunning() bool
	// PanelRestartedAt 面板最近一次重启内核的时刻;零值 = 没有。
	PanelRestartedAt() time.Time
	// Record 把结论写回最近一次部署状态(熔断时用)。
	Record(ctx context.Context, message string)
}

// Options 是看门狗的判定参数,零值用默认值。
type Options struct {
	Interval    time.Duration
	Grace       time.Duration
	Window      time.Duration
	VerifyAfter time.Duration
	VerifyWait  time.Duration
	// Log 可为空;非空时按 511 的 `[watchdog] …` 那一行记日志。
	Log *slog.Logger
	// Now 可注入(测试用)。
	Now func() time.Time
	// Sleep 可注入(测试用真定时器,后台不拖住进程退出)。
	Sleep func(ctx context.Context, d time.Duration) bool
}

func (o *Options) fill() {
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Grace <= 0 {
		o.Grace = DefaultGrace
	}
	if o.Window <= 0 {
		o.Window = DefaultWindow
	}
	if o.VerifyAfter <= 0 {
		o.VerifyAfter = DefaultVerifyAfter
	}
	if o.VerifyWait <= 0 {
		o.VerifyWait = DefaultVerifyWait
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
}

// Watchdog 是看门狗本体。并发安全(check 由 Run 单线程调用,状态仍加锁,方便测试直接调 check)。
type Watchdog struct {
	k    Kernel
	opts Options

	mu           sync.Mutex
	lastAbnormal time.Time
}

// New 创建看门狗。k 为空时 Run 直接返回(不观察)。
func New(k Kernel, opts Options) *Watchdog {
	opts.fill()
	return &Watchdog{k: k, opts: opts}
}

// Run 是后台循环,ctx 取消时退出。
func (w *Watchdog) Run(ctx context.Context) {
	if w == nil || w.k == nil {
		return
	}
	t := time.NewTicker(w.opts.Interval)
	defer t.Stop()
	// 530 的 Start 先在 timer 上等一个间隔再 CheckOnce，不在刚启动时立刻检查：
	// 升级脚本刚拉起新面板后马上会自己跑 deploy，此前的立即检查会抢先把内核拉起、和更新流程抢 dnsmasq。
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		start := time.Now()
		w.Check(ctx)
		taskmetrics.Observe("watchdog.check", time.Since(start), nil)
	}
}

// Check 观察一次。
func (w *Watchdog) Check(ctx context.Context) {
	if w.k == nil {
		return
	}
	if w.k.Busy() {
		return
	}
	if w.k.DeployStageRunning() {
		return
	}
	if at := w.k.PanelRestartedAt(); !at.IsZero() && w.opts.Now().Sub(at) < w.opts.Grace {
		return
	}
	running, err := w.k.Running(ctx)
	if err != nil || running {
		// 读不到状态不算异常(偶发的查询失败不该把内核拉起来或熔断)
		return
	}
	auto, err := w.k.Autostart(ctx)
	if err != nil || !auto {
		return
	}
	w.abnormal(ctx)
}

// abnormal 处理一次「内核异常停机」。
func (w *Watchdog) abnormal(ctx context.Context) {
	now := w.opts.Now()
	summary := w.k.CrashSummary(ctx)

	w.mu.Lock()
	again := !w.lastAbnormal.IsZero() && now.Sub(w.lastAbnormal) <= w.opts.Window
	w.lastAbnormal = now
	w.mu.Unlock()

	if again {
		w.fuse(ctx, "内核在 "+FormatWindow(w.opts.Window)+" 内再次异常熔断停机", summary)
		return
	}
	if err := w.k.Restart(ctx); err != nil {
		w.fuse(ctx, "内核异常停机且自动恢复失败（"+err.Error()+"）", summary)
		return
	}
	if w.waitRunning(ctx) {
		w.logf("[watchdog] 检测到内核异常停机，已自动拉起恢复运行（最近日志：" + summary + "）")
		return
	}
	w.fuse(ctx, "内核异常停机且自动恢复失败（重启后内核仍未运行）", summary)
}

// waitRunning 拉起之后确认内核真的在跑:先等 VerifyAfter 看一眼,没起来再等到 VerifyWait。
// 511 实测:拉起成功的从发现到记日志约 1~6 秒,失败的约 4 秒 —— 不能只信「刚起来还没死」的那一瞬。
func (w *Watchdog) waitRunning(ctx context.Context) bool {
	if !w.opts.Sleep(ctx, w.opts.VerifyAfter) {
		return false
	}
	if ok, err := w.k.Running(ctx); err == nil && ok {
		return true
	}
	if rest := w.opts.VerifyWait - w.opts.VerifyAfter; rest > 0 {
		if !w.opts.Sleep(ctx, rest) {
			return false
		}
	}
	ok, err := w.k.Running(ctx)
	return err == nil && ok
}

// fuse 熔断:停内核 + 恢复直连 + 关自启,记一行日志,再把结论写回最近一次部署状态。
func (w *Watchdog) fuse(ctx context.Context, head, summary string) {
	_ = w.k.Fuse(ctx)
	msg := head + "，已恢复直连。最近内核日志：" + summary
	w.logf("[watchdog] " + msg)
	w.k.Record(ctx, msg)
}

func (w *Watchdog) logf(msg string) {
	if w.opts.Log != nil {
		w.opts.Log.Info(msg)
	}
}

// FormatWindow 把窗口写成人话(511 的「10 分钟」:数字和单位之间有一个空格)。
func FormatWindow(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
