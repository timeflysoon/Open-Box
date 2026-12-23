// Package dnssync 把「DNS 接管」(system.DNSTakeover)接进内核的生命周期。
// 自己的设计,依据 STATUS.md「DNS 接管接进部署与启动流程」和 DESIGN 第四节「变更安全」,没有参照上游。
//
// 规则只有三条,都是为了不让局域网失去 DNS:
//   - 内核停止 / 重启 / 被新配置替换之前,先撤销接管(内核停了而 dnsmasq 还指着它,整个局域网就没有 DNS);
//   - 内核(重新)起来之后,按档案 dns.mode 对齐系统:dnsmasq 转发就接管,off / hijack 就保持撤销。
//     内核刚起来时 DNS 入站可能还没应答,这时一个字都没改,等一会儿再试,等不到就放弃并如实说明;
//   - 进程启动时先清上次异常退出遗留的接管(Recover)。
//
// 本包不碰系统:所有系统改动都在 system.DNSTakeover 里(带撤销、带探测),这里只决定「什么时候调它」。
package dnssync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// Taker 是用到的接管操作(*system.DNSTakeover 满足),测试里换假的。
type Taker interface {
	Sync(ctx context.Context, mode string) (changed bool, err error)
	// SyncBeforeRestart 与 Sync 同义,区别只在 dnsmasq 模式:部署在重启内核**之前**接管,
	// 这时内核的 DNS 入站可能还没应答,不该因此拒绝接管(上游 deploy.mjs 第 5 步的顺序)。
	SyncBeforeRestart(ctx context.Context, mode string) (changed bool, err error)
	Revert(ctx context.Context) error
	Recover(ctx context.Context) error
}

// PlanTaker 是能按转发计划接管的 Taker(*system.DNSTakeover 满足):上游的 applyDnsTakeover 收的是
// 「计划 + 重写源 + 查询日志」,不是只有一个 mode。没有计划来源时协调器仍走 Taker.Sync(全量转发)。
type PlanTaker interface {
	ApplyWith(ctx context.Context, in system.TakeoverInput) (system.TakeoverResult, error)
}

// Coordinator 决定什么时候调 Taker。Taker 和 Mode 必填。
type Coordinator struct {
	Taker Taker
	// Mode 读档案的 dns.mode(off / hijack / dnsmasq)。读不到就返回 error:不确定就不动。
	Mode func(ctx context.Context) (string, error)
	Log  *slog.Logger
	// Prepare 在撤销接管之后、动内核之前按 dns.mode 调整服务脚本读的状态(system.InitdDNSState);可为空。
	Prepare func(ctx context.Context, mode string) error

	// Plan 给出 dnsmasq 模式下这次对齐要用的接管请求(上游 applyDnsForwardNow 算出来的
	// 「计划 → 展开」结果 + DNS 重写的源域名);Mode 由协调器按档案填。为空 = 没有计划来源,
	// 仍按老口径全量转发。
	//
	// 出错时协调器退回全量转发并记一条警告,不让这次部署失败:计划算不出来只是「少转发一份名单」,
	// 而全量转发是今天一直在跑的行为,不会让局域网失去 DNS。
	Plan func(ctx context.Context) (PlanResult, error)

	// Record 把这次对齐**实际执行**的转发计划写进部署元数据(上游 dnsForwardMeta → config.meta.json 的
	// firstLayer);可为空。写不成只记一条警告,不让部署失败:元数据是「这次部署怎么定的」的记录,
	// 写不进去只是少一条线索,不改系统状态。
	Record func(ctx context.Context, mode string, planned, applied system.TakeoverPlan) error

	// Recorded 读部署元数据里记下的**计划阶段**形态(firstLayer.dnsForwardPlanned);可为空。
	// 只给 Reflow 用:翻面之后要不要重算转发名单,只能算到计划阶段(规则集要到部署时才展开),
	// 所以和元数据里计划阶段的那一份比,不能和展开 / 应用后的实际形态比(上游
	// api/deploy-runner.mjs 的 firstLayerChanged 第 159~164 行)。
	Recorded func() (string, bool)

	// Wait 是内核起来后等它的 DNS 入站应答的上限(默认 20 秒),Poll 是重试间隔(默认 1 秒)。
	Wait time.Duration
	Poll time.Duration
	// Ready 在 dnsmasq 接管/还原落盘并重启之后调用,用来等本机 DNS 真正开始监听应答。
	// nil 时不等待(单测/没有本地 dnsmasq 的场景);主程序接 system.WaitLocalDNSReady。
	Ready func(ctx context.Context) error
}

func (c *Coordinator) wait() time.Duration {
	if c.Wait > 0 {
		return c.Wait
	}
	return 20 * time.Second
}

func (c *Coordinator) poll() time.Duration {
	if c.Poll > 0 {
		return c.Poll
	}
	return time.Second
}

func (c *Coordinator) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// BeforeKernelStop 在停止 / 重启内核、或用新配置替换内核之前调用:撤销接管。
// 返回 error 表示没撤销成功(dnsmasq 可能还指着内核),调用方必须不再动内核。没接管过时什么都不做。
func (c *Coordinator) BeforeKernelStop(ctx context.Context) error {
	if err := c.Taker.Revert(ctx); err != nil {
		return fmt.Errorf("撤销 DNS 接管失败: %w", err)
	}
	if c.Prepare == nil {
		return nil
	}
	mode, err := c.Mode(ctx)
	if err != nil {
		return nil // 读不到模式:不确定就不动
	}
	if err := c.Prepare(ctx, mode); err != nil {
		return fmt.Errorf("准备服务脚本的 DNS 状态失败: %w", err)
	}
	return nil
}

// Revert 撤销接管:回滚到直连时用(内核停了,dnsmasq 不能还指着它)。没接管过时什么都不做。
func (c *Coordinator) Revert(ctx context.Context) error {
	if err := c.Taker.Revert(ctx); err != nil {
		return fmt.Errorf("撤销 DNS 接管失败: %w", err)
	}
	return nil
}

// Result 是 AfterKernelStart 的结果。
type Result struct {
	// Mode 是对齐时用的 dns.mode(读不到时为空)。
	Mode string
	// Changed 为真表示这次真的改了系统(接管或撤销了)。
	Changed bool
}

// PlanResult 是 Coordinator.Plan 的返回。
type PlanResult struct {
	// Input 交给接管(Forward 是展开之后的那份)。
	Input system.TakeoverInput
	// Planned 是展开**之前**的那份计划(上游 dnsPlanned):元数据要分开记「计划阶段」与「实际执行」
	// 两种形态——规则集要到部署时才展开,只看实际形态就说不清「本来打算只转发这几个域名」。
	Planned system.TakeoverPlan
}

// apply 按 dns.mode 对齐系统。dnsmasq 模式且有计划来源时走 ApplyWith(上游 applyDnsTakeover 的 opts),
// 否则走 Taker.Sync / SyncBeforeRestart(全量转发)。
func (c *Coordinator) apply(ctx context.Context, mode string, beforeRestart bool) (bool, error) {
	if mode == "dnsmasq" && c.Plan != nil {
		if pt, ok := c.Taker.(PlanTaker); ok {
			pr, err := c.Plan(ctx)
			if err != nil {
				c.log().Warn("算不出 DNS 转发计划,退回全量转发", "error", err)
				return c.applyFull(ctx, mode, beforeRestart, "算不出转发计划,只能全量转发")
			}
			pr.Input.Mode = mode
			res, aerr := pt.ApplyWith(ctx, pr.Input)
			if aerr != nil {
				return res.Changed, aerr
			}
			c.record(ctx, mode, pr.Planned, effectivePlan(pr.Input.Forward, res))
			return res.Changed, nil
		}
	}
	return c.applyFull(ctx, mode, beforeRestart, "没有转发计划来源,全量转发")
}

// applyFull 是没有计划可用时的老口径:全部查询交给内核(上游 applyDnsTakeover 不带 forward 时的样子)。
func (c *Coordinator) applyFull(ctx context.Context, mode string, beforeRestart bool, why string) (bool, error) {
	var changed bool
	var err error
	if beforeRestart {
		changed, err = c.Taker.SyncBeforeRestart(ctx, mode)
	} else {
		changed, err = c.Taker.Sync(ctx, mode)
	}
	if err != nil {
		return changed, err
	}
	applied := system.TakeoverPlan{}
	if mode == "dnsmasq" {
		applied = system.TakeoverPlan{Mode: system.PlanAll, Reason: why}
	}
	c.record(ctx, mode, applied, applied)
	return changed, nil
}

// effectivePlan 取实际执行的那份计划:接管应用时可能把它降级(名单写不进 dnsmasq、路由器自己没有可用
// 上游),这时以接管给的有效形态为准,并清掉展开记录(上游 `{ ...dnsForward, ...applied.effective,
// expanded: [], superset: [] }`)。
func effectivePlan(requested *system.TakeoverPlan, res system.TakeoverResult) system.TakeoverPlan {
	applied := system.TakeoverPlan{}
	if requested != nil {
		applied = *requested
	}
	if res.Effective.Mode != "" && res.Effective.Mode != applied.Mode {
		applied = res.Effective
		applied.Expanded = nil
		applied.Superset = nil
	}
	if applied.Mode == "" {
		applied.Mode = system.PlanAll
	}
	return applied
}

// record 写部署元数据;失败只记日志。
func (c *Coordinator) record(ctx context.Context, mode string, planned, applied system.TakeoverPlan) {
	if c.Record == nil {
		return
	}
	if err := c.Record(ctx, mode, planned, applied); err != nil {
		c.log().Warn("写 DNS 转发元数据失败", "error", err)
	}
}

// BeforeRestart 在配置落盘之后、重启内核之前调用 —— 上游 v0.1.462 system/deploy.mjs 第 5 步
// 就是这个位置:先按 dns.mode 接管(或还原)dnsmasq,再把服务脚本开机要读的状态写下来,
// 然后才重启内核。顺序与「内核起来之后再接管」不同:接管失败会让这次部署直接回滚到直连,
// 而不是「内核跑着、DNS 没接管」这种半截状态。
func (c *Coordinator) BeforeRestart(ctx context.Context) (Result, error) {
	mode, err := c.Mode(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("读不到 DNS 模式,没有改 DNS: %w", err)
	}
	res := Result{Mode: mode}
	// 顺序与上游一致:第 4 步「落盘」里配置和 config.meta.json 一起写,第 5 步才接管 DNS。
	// 反过来的话,DNS 接管失败回滚后 meta 还停在旧值,而服务脚本开机时正是按 meta 决定要不要接管。
	if c.Prepare != nil {
		if perr := c.Prepare(ctx, mode); perr != nil {
			return res, fmt.Errorf("准备服务脚本的 DNS 状态失败: %w", perr)
		}
	}
	changed, serr := c.apply(ctx, mode, true)
	res.Changed = changed
	if serr != nil {
		return res, serr
	}
	return res, nil
}

// AfterKernelStart 在内核(重新)起来、确认在运行之后调用:按 dns.mode 对齐。
// 出错时系统保持(或已自动恢复到)接管之前的状态,错误文字可以直接给用户看。
func (c *Coordinator) AfterKernelStart(ctx context.Context) (Result, error) {
	mode, err := c.Mode(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("读不到 DNS 模式,没有改 DNS: %w", err)
	}
	res := Result{Mode: mode}
	deadline := time.Now().Add(c.wait())
	for {
		changed, err := c.apply(ctx, mode, false)
		if err == nil {
			res.Changed = changed
			if mode == "dnsmasq" && c.Ready != nil {
				if rerr := c.Ready(ctx); rerr != nil {
					return res, fmt.Errorf("dnsmasq 尚未就绪: %w", rerr)
				}
			}
			return res, nil
		}
		// 只有「内核的 DNS 入站还没应答」值得等:别的失败(不支持、写文件失败、探测失败已回滚……)重试也没用
		if !errors.Is(err, system.ErrKernelDNSDown) || time.Now().After(deadline) {
			return res, err
		}
		t := time.NewTimer(c.poll())
		select {
		case <-ctx.Done():
			t.Stop()
			return res, ctx.Err()
		case <-t.C:
		}
	}
}

// Snapshotter 是能保存/恢复接管现场的 Taker(*system.DNSTakeover 满足)。测试里的假实现可不实现。
type Snapshotter interface {
	Snapshot(ctx context.Context) (func(context.Context) error, error)
}

// Snapshot 捕获此刻 DNS 接管的完整现场,返回恢复闭包;没有快照能力时返回空操作。
func (c *Coordinator) Snapshot(ctx context.Context) (func(context.Context) error, error) {
	if s, ok := c.Taker.(Snapshotter); ok && s != nil {
		return s.Snapshot(ctx)
	}
	return func(context.Context) error { return nil }, nil
}

// Reflow 在热切换翻面之后按此刻的节点选择重算 dnsmasq 的转发名单(上游 api/deploy-runner.mjs 的
// applyHotFlip 里 applyDnsForwardNow 那一步)。返回是否真的改了系统。
//
// 只和部署元数据里**计划阶段**的形态比(firstLayer.dnsForwardPlanned):规则集要到部署时才展开,
// 翻面这条路上只能算到计划阶段,拿展开后的名单去比既贵又不对口径。有变化才应用,无变化什么都不动
// (不重启 dnsmasq)。
//
// 与部署路径上的 apply 有三处不同,都是「翻面不该把系统改成别的样子」:
//   - 计划算不出来时如实返回 error,**不退回全量转发**(部署路径会退回,那是「总比没有强」;
//     翻面时退回等于把名单从「只转发这几个」换成「全部转发」,方向是错的);
//   - 没有计划来源 / 读不到元数据 / 读不到 dns.mode:什么都不动,也不报错(没有可比的基准就不猜);
//   - 非 dnsmasq 模式:什么都不动。
func (c *Coordinator) Reflow(ctx context.Context) (bool, error) {
	mode, err := c.Mode(ctx)
	if err != nil || mode != "dnsmasq" {
		return false, nil
	}
	pt, ok := c.Taker.(PlanTaker)
	if !ok || c.Plan == nil || c.Recorded == nil {
		return false, nil
	}
	pr, err := c.Plan(ctx)
	if err != nil {
		return false, fmt.Errorf("算不出 DNS 转发计划,没有改 dnsmasq: %w", err)
	}
	recorded, ok := c.Recorded()
	if !ok || recorded == pr.Planned.Mode {
		return false, nil
	}
	pr.Input.Mode = mode
	res, aerr := pt.ApplyWith(ctx, pr.Input)
	if aerr != nil {
		return res.Changed, aerr
	}
	c.record(ctx, mode, pr.Planned, effectivePlan(pr.Input.Forward, res))
	return res.Changed, nil
}

// ModeFromProfile 把「读完整档案」(*profile.Service.Get)变成 Coordinator.Mode:取档案里的 dns.mode。
// 档案读不到、或里面没有 dns.mode 都返回 error(档案默认值保证正常情况下一定有;没有就是出了问题,不确定就不动)。
func ModeFromProfile(get func(ctx context.Context) (map[string]any, error)) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		p, err := get(ctx)
		if err != nil {
			return "", err
		}
		d, _ := p["dns"].(map[string]any)
		m, _ := d["mode"].(string)
		if m == "" {
			return "", errors.New("档案里没有 dns.mode")
		}
		return m, nil
	}
}

// Recover 给进程启动时用:清掉上次异常退出遗留的接管。失败只记日志,不挡启动。
func (c *Coordinator) Recover(ctx context.Context) {
	if err := c.Taker.Recover(ctx); err != nil {
		c.log().Warn("启动时清理 DNS 接管遗留失败", "error", err)
	}
}

// Note 把一次对齐的结果写成给用户看的一句话(附在部署 / 服务操作的结果后面)。
// 成功且没改系统、或模式是 off / hijack 且本来就没接管:返回空串,不打扰。
func Note(res Result, err error) string {
	switch {
	case err != nil:
		return "注意:DNS 接管没有成功,DNS 保持原样,局域网设备的查询暂时不会经过内核(" + err.Error() + ")"
	case res.Changed && res.Mode == "dnsmasq":
		return "dnsmasq 已改为把查询转发给内核"
	case res.Changed:
		return "已撤销 dnsmasq 对内核的转发"
	}
	return ""
}
