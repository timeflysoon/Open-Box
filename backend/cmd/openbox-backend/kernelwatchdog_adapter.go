package main

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelrestart"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatch"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatchdog"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// kernelWatchdogAdapter 把服务管理器、部署状态和回滚器装配成看门狗要的那几件事
// (对齐上游 v0.1.511 的 collector.KernelWatchdog,行为见 internal/kernelwatchdog)。
type kernelWatchdogAdapter struct {
	svc  *system.Services
	name string
	// comm 读当前内核进程名(sing-box / mihomo),读崩溃摘要时按它过滤系统日志。
	comm func() string
	// busy 有部署在跑时不动作。
	busy func() bool
	// deployStageRunning 持久化部署状态是不是 running(530 的 isDeployStageRunning)。
	deployStageRunning func() bool
	// fuse 熔断:停内核 → 还原 DNS → 撤代理侧防火墙 → 关开机自启。
	fuse func(ctx context.Context) error
	// record 把熔断结论写回最近一次部署状态。
	record func(message string)
	// afterRestart 在自动拉起内核成功后调用(让 DNS 翻面开关和选择快照立刻对齐新内核)。
	afterRestart func()
}

func (a kernelWatchdogAdapter) Running(ctx context.Context) (bool, error) {
	info, err := a.svc.Status(ctx, a.name)
	if err != nil {
		return false, err
	}
	return info.Running, nil
}

func (a kernelWatchdogAdapter) Autostart(ctx context.Context) (bool, error) {
	info, err := a.svc.Status(ctx, a.name)
	if err != nil {
		return false, err
	}
	// 读不到自启状态按「没开」处理:宁可不动,也不替用户把内核拉起来。
	return info.Autostart != nil && *info.Autostart, nil
}

func (a kernelWatchdogAdapter) Restart(ctx context.Context) error {
	res, err := a.svc.Do(ctx, a.name, "restart")
	if err != nil {
		return err
	}
	if !res.OK {
		if res.Stderr != "" {
			return errors.New(res.Stderr)
		}
		return errors.New("重启内核失败")
	}
	if a.afterRestart != nil {
		a.afterRestart()
	}
	return nil
}

// CrashSummary 读「此刻还在跑的那个内核进程」留下的最后一条崩溃 / FATAL。
//
// 为什么只认还在跑的进程:511 实测里,看门狗每次熔断 / 拉起时给出的都是
// 「未在系统日志中找到明确崩溃/FATAL 记录」——哪怕系统日志里明明躺着一串 FATAL。
// 那时内核进程已经没了,能对上号的进程一个都没有;所以这里按进程号把日志过滤一遍,
// 对不上就返回那句兜底,和 511 的表现一致。
func (a kernelWatchdogAdapter) CrashSummary(ctx context.Context) string {
	comm := a.comm()
	if comm == "" {
		return kernelwatchdog.NoCrashSummary
	}
	lines := a.svc.KernelLogLines(ctx, comm)
	if len(lines) == 0 {
		return kernelwatchdog.NoCrashSummary
	}
	live := map[string]bool{}
	for _, pid := range system.FindProcs(a.svc.ProcDir, comm) {
		live[strconv.Itoa(pid)] = true
	}
	if len(live) == 0 {
		return kernelwatchdog.NoCrashSummary
	}
	own := make([]string, 0, len(lines))
	for _, l := range lines {
		if p := kernelwatch.PidOf(l); p != "" && live[p] {
			own = append(own, l)
		}
	}
	if len(own) == 0 {
		return kernelwatchdog.NoCrashSummary
	}
	if fatal := kernelwatch.LastFatal(own, kernelwatch.Mark{}, false); fatal != "" {
		return fatal
	}
	return kernelwatchdog.NoCrashSummary
}

func (a kernelWatchdogAdapter) Fuse(ctx context.Context) error { return a.fuse(ctx) }

func (a kernelWatchdogAdapter) Busy() bool { return a.busy != nil && a.busy() }

func (a kernelWatchdogAdapter) DeployStageRunning() bool {
	return a.deployStageRunning != nil && a.deployStageRunning()
}

func (a kernelWatchdogAdapter) PanelRestartedAt() time.Time { return kernelrestart.Last() }

func (a kernelWatchdogAdapter) Record(_ context.Context, message string) { a.record(message) }

var _ kernelwatchdog.Kernel = kernelWatchdogAdapter{}
