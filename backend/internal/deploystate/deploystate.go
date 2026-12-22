// Package deploystate 包住一次部署(singbox.Deployer.Deploy),把「最近一次部署的结果」存下来,
// 给 GET /api/openbox/deploy/state 用:刷新页面、换浏览器后面板仍能看到上一次部署成没成功、为什么没成功。
// 自己的设计,依据前端 api/openbox.ts 的 OpenboxDeployResult / OpenboxDeployState 的类型和注释
// (「GET /deploy/state 跨刷新保留,'idle' 表示从没部署过」),没有参照上游。
//
// 不管是谁触发的部署(面板上的「部署」按钮、DNS 过滤的应用),都从 Run 走,所以状态是同一份。
package deploystate

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/deploycancel"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	fileName = "deploy-state"
	// StageIdle 是从没部署过。
	StageIdle = "idle"
	maxMsgLen = 2000
)

// State 对应前端的 OpenboxDeployState。At 是毫秒时间戳,idle 时为 0。
type State struct {
	At      int64    `json:"at"`
	BadTags []string `json:"badTags"`
	Message string   `json:"message"`
	Stage   string   `json:"stage"`
}

// Service 跑部署并记结果。
type Service struct {
	Store *store.Store
	// Deploy 做一次完整部署(singbox.Deployer.Deploy 满足)。
	Deploy func(ctx context.Context) singbox.DeployResult
	// DisableAutostart 是后台盯防发现「确认在跑之后又崩了并回滚」时关掉开机自启
	// (上游 api/deploy-runner.mjs 的 disableService)。nil = 不管。
	DisableAutostart func(ctx context.Context) error
	Now              func() time.Time

	// serial 是部署代次:后台盯防回来时若已经有新的部署开始,就不再改状态
	// (上游 deploy-runner 的 serial / isStale)。
	serial atomic.Int64
	// stopGen 是「停止 / 回滚」的代次(上游 deploy-runner 的 stopGeneration):部署在步骤边界上
	// 比对它,一变就当这次部署已被取消,不再往下动系统(见 deploycancel 包)。
	stopGen atomic.Int64
	// inflight 是正在跑的那次部署(0 = 没有),WaitIdle 靠它等部署收手。
	inflight atomic.Int64
	// watchID / watchCancel 是正在跑的那次后台盯防(见 Invalidate)。
	watchMu     sync.Mutex
	watchSeq    int64
	watchID     int64
	watchCancel context.CancelFunc
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func idle() State { return State{Stage: StageIdle, BadTags: []string{}} }

// State 读最近一次部署的结果;没部署过(或文件不存在)是 idle。文件坏了报错,不覆盖。
func (s *Service) State() (State, error) {
	var st State
	ok, err := s.Store.Load(fileName, &st)
	if err != nil {
		return State{}, err
	}
	if !ok || st.Stage == "" {
		return idle(), nil
	}
	if st.BadTags == nil {
		st.BadTags = []string{}
	}
	return st, nil
}

// Run 做一次部署并记下结果。「已有部署在进行」那种什么都没做的结果不记(正在进行的那次结束时会记)。
// 记录失败只写日志,不影响返回的部署结果:系统已经变了,调用方必须拿到真实结果。
//
// 成功之后还有一件后台的事:部署流程会给出 Watch(上游 deploy.mjs 的 lateCrashWatch),确认在跑之后
// 再盯一阵 —— post-start 排在 DNS 解析之后,节点域名走超时时 nft 那步能拖到第 5 秒才崩。崩了就在
// 后台降级或回滚,把结果写回部署状态,失败时再关掉开机自启。
func (s *Service) Run(ctx context.Context) singbox.DeployResult {
	serial := s.serial.Add(1)
	// 进门先记下停止代次:排队 / 校验期间来了「停止」,部署在第一个检查点就退出(上游同一个写法),
	// 不会把用户刚停掉的内核又拉起来。
	stopGen := s.stopGen.Load()
	s.inflight.Add(1)
	defer s.inflight.Add(-1)
	res := s.Deploy(deploycancel.With(ctx, func() bool { return s.stopGen.Load() != stopGen }))
	if res.Busy {
		return res
	}
	// 511 实测:sing-box 降级后部署状态的 message 记 warning 文案;mihomo 降级后 state 的 message 仍是
	// 空串(warning 只在响应的 warning 字段里;mihomo.inputs 仅存输入指纹,不含 warning)。mihomo 结果带 Kernel:"mihomo",据此区分。
	msg := res.Message
	if res.Warning != "" && res.Kernel != "mihomo" {
		msg = res.Warning
	}
	s.save(res.OK, res.Stage, msg, res.BadTags)
	if res.OK && res.Watch != nil {
		watch := res.Watch
		// 请求断开不能把后台盯防一起停掉:它要盯的正是「内核晚崩了」这件事。
		// 但「用户手动停了内核」要能把它停掉 —— 那是 Invalidate 的事。
		bg, cancel := context.WithCancel(context.WithoutCancel(ctx))
		id := s.setWatchCancel(cancel)
		go func() {
			defer func() {
				cancel()
				s.clearWatchCancel(id)
			}()
			out := watch(bg)
			if out == nil || s.serial.Load() != serial {
				return
			}
			s.save(out.OK, out.Stage, out.Message, out.BadTags)
			if !out.OK && s.DisableAutostart != nil {
				if err := s.DisableAutostart(bg); err != nil {
					slog.Warn("后台盯防回滚后关开机自启失败", "error", err)
				}
			}
		}()
	}
	return res
}

// Invalidate 作废正在跑的那次部署与它的后台盯防:用户手动停了内核(或做了别的让「这次部署」
// 不再成立的事,比如手动回滚)。
//
// 两件事都要做,对应上游 stopGeneration 的两个用途:
//   - 代次 +1:正在跑 / 排队的那次部署在下一个检查点发现被取消就收手,不再把内核拉起来、
//     不再打开开机自启(上游 api/deploy-runner.mjs 的 isCancelled);
//   - 取消盯防:不然盯防会把「内核没在跑」当成晚崩,回滚一次并把最近一次部署状态改成失败
//     —— 用户自己停的,却被记成部署失败。
func (s *Service) Invalidate() {
	s.stopGen.Add(1)
	s.serial.Add(1)
	s.watchMu.Lock()
	cancel := s.watchCancel
	s.watchCancel = nil
	s.watchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Busy 报告此刻有没有一次部署在跑(含排队的那一小段)。
//
// 在线换出站(backend/internal/hotapply)据此让路:那次部署会把所有改动一起应用,插进去只会和它
// 抢 config.json(上游把两者排在同一个 runExclusive 队列里,这里用「跳过」达到同样的效果)。
func (s *Service) Busy() bool { return s.inflight.Load() != 0 }

// WaitIdle 等正在跑的那次部署收手,返回是否已经空出来。
//
// 停止内核之前要先等:部署发现被取消后会在检查点上退出,通常几百毫秒;但要等它真的退出,
// 否则它可能正在写配置 / 重启内核,和随后的停止撞在一起(上游把两者排在同一个队列里,
// 我们靠这个等)。等不到就返回 false,调用方照常往下做 —— 用户点的是停止,不能被一次
// 卡住的部署挡住。
func (s *Service) WaitIdle(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if s.inflight.Load() == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (s *Service) setWatchCancel(cancel context.CancelFunc) int64 {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	s.watchSeq++
	s.watchID = s.watchSeq
	s.watchCancel = cancel
	return s.watchID
}

// clearWatchCancel 只清自己那一个,免得把后一次部署的盯防取消函数清掉。
func (s *Service) clearWatchCancel(id int64) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watchID == id {
		s.watchCancel = nil
	}
}

// Record 把一条不是部署流程产生的结论写进最近一次部署状态。
// 现在只有内核看门狗(internal/kernelwatchdog)熔断时用:内核被停掉、恢复直连、关了自启,
// 「最近一次部署」得如实变成失败,不然面板还显示着上次部署成功。
func (s *Service) Record(stage, message string) { s.save(false, stage, message, nil) }

// save 把一次结果写进状态文件(超长消息截断)。
func (s *Service) save(ok bool, stage, msg string, badTags []string) {
	if r := []rune(msg); len(r) > maxMsgLen {
		msg = string(r[:maxMsgLen]) + "…"
	}
	if badTags == nil {
		badTags = []string{}
	}
	st := State{Stage: stage, Message: msg, At: s.now().UnixMilli(), BadTags: badTags}
	if ok {
		st.Stage = singbox.StageRunning
	}
	if err := s.Store.Save(fileName, st); err != nil {
		slog.Warn("记录部署结果失败", "error", err)
	}
}
