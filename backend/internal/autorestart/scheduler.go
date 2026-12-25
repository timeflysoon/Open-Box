package autorestart

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Scheduler 定时检查档案里的 autoRestart 计划并执行重启。
type Scheduler struct {
	// StatePath 是 <data-dir>/schedule-state.json。
	StatePath string
	// Profile 读当前完整档案。
	Profile func(ctx context.Context) (map[string]any, error)
	// Location 返回当前路由器时区；为空用 time.Local。
	Location func(ctx context.Context) *time.Location
	// UpdateRunning 报告自动更新是否正在运行；上报 true 时本次延迟。
	UpdateRunning func(ctx context.Context) bool
	// UpdateJustStarted 报告本轮 tick 是否刚刚启动了自动更新。
	UpdateJustStarted func() bool
	// RunAutoRestartCore 返回 (结果文案, 是否实际执行, 错误)。
	// 内核已停止时不拉起，返回 "core stopped, skipped core deploy"；更新正在跑返回 "busy:update-running"。
	RunAutoRestartCore func(ctx context.Context) (string, bool, error)
	// RestartPanel 脱离进程组重启面板；为空则只重启内核。
	RestartPanel func(ctx context.Context) error
	// Now 为空用 time.Now。
	Now func() time.Time
	// Interval 是 Run 的检查间隔，默认 1 分钟。
	Interval time.Duration
	Log      *slog.Logger

	mu  sync.Mutex
	gen atomic.Int64
}

func (s *Scheduler) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scheduler) location(ctx context.Context) *time.Location {
	if s.Location != nil {
		if loc := s.Location(ctx); loc != nil {
			return loc
		}
	}
	return time.Local
}

// Reset 是「修改计划后立即生效」：递增计划代际，清掉已记录的自动重启状态。
// 只改 autoRestart* 四个字段，文件里 subscriptions/openbox* 等其它字段原样保留。
func (s *Scheduler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen.Add(1)
	if s.StatePath == "" {
		return
	}
	st := LoadState(s.StatePath)
	if ClearAutoRestart(&st) {
		if err := SaveState(s.StatePath, st); err != nil {
			s.log().Warn("自动重启:清空调度状态失败", "err", err)
		}
	}
}

func (s *Scheduler) snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return LoadState(s.StatePath)
}

// updateState 在锁内按代际保护更新状态；代际已变时放弃并返回 false。
func (s *Scheduler) updateState(gen int64, fn func(*State) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen >= 0 && s.gen.Load() != gen {
		return false
	}
	st := LoadState(s.StatePath)
	if !fn(&st) {
		return true
	}
	if err := SaveState(s.StatePath, st); err != nil {
		s.log().Warn("自动重启:写调度状态失败", "err", err)
	}
	return true
}

// Run 起循环，随 ctx 结束。
func (s *Scheduler) Run(ctx context.Context) {
	if s.Profile == nil || s.StatePath == "" {
		return
	}
	interval := s.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick 用当前时间跑一轮，导出给测试和主循环调用。
func (s *Scheduler) Tick(ctx context.Context) {
	s.TickAt(ctx, s.now())
}

// TickAt 检查计划与状态，必要时完整重启内核并脱离进程组重启面板。
func (s *Scheduler) TickAt(ctx context.Context, at time.Time) {
	if s.Profile == nil || s.StatePath == "" {
		return
	}
	profile, err := s.Profile(ctx)
	if err != nil {
		return
	}
	plan := ParsePlan(profile)
	if !plan.Enabled {
		return
	}
	loc := s.location(ctx)
	now := at
	if loc != nil {
		now = at.In(loc)
	}
	if plan.Hour != now.Hour() {
		return
	}
	st := s.snapshot()
	days := plan.Days
	if days <= 0 {
		days = 1
	}
	lastAt := parseFlexTime(st.AutoRestartLastAt, now.Location())
	if !lastAt.IsZero() && localCalendarDaysSince(lastAt, now, now.Location()) < days {
		return
	}
	lastTry := parseFlexTime(st.AutoRestartLastTryAt, now.Location())
	if !lastTry.IsZero() && now.Sub(lastTry) < 10*time.Minute {
		return
	}
	gen := s.gen.Load()
	if s.UpdateJustStarted != nil && s.UpdateJustStarted() {
		s.updateState(gen, func(st *State) bool {
			st.AutoRestartDay = formatDay(now)
			st.AutoRestartLastAt = formatRFC3339(now)
			st.AutoRestartLastTryAt = ""
			st.AutoRestartResult = "skipped:update-started"
			return true
		})
		s.log().Info("[schedule] auto-restart skipped: open-box update just started")
		return
	}
	if s.UpdateRunning != nil && s.UpdateRunning(ctx) {
		s.updateState(gen, func(st *State) bool {
			st.AutoRestartLastTryAt = formatRFC3339(now)
			st.AutoRestartResult = "busy:update-running"
			return true
		})
		s.log().Info("[schedule] auto-restart deferred: open-box update is running")
		return
	}
	if s.RunAutoRestartCore == nil && s.RestartPanel == nil {
		return
	}
	// 先记「这次试过了」：进程中途被杀也不会每个 tick 反复来。
	s.updateState(gen, func(st *State) bool {
		st.AutoRestartLastTryAt = formatRFC3339(now)
		return true
	})

	result := ""
	ran := true
	if s.RunAutoRestartCore != nil {
		result, ran, err = s.RunAutoRestartCore(ctx)
	}
	if err != nil {
		msg := "error:core:" + err.Error()
		s.updateState(gen, func(st *State) bool {
			st.AutoRestartDay = formatDay(now)
			st.AutoRestartLastAt = formatRFC3339(now)
			st.AutoRestartLastTryAt = ""
			st.AutoRestartResult = msg
			return true
		})
		s.log().Warn(fmt.Sprintf("[schedule] auto-restart core failed: %v", err))
		return
	}
	if !ran {
		if result == "" {
			result = "busy"
		}
		if s.updateState(gen, func(st *State) bool {
			st.AutoRestartLastTryAt = formatRFC3339(now)
			st.AutoRestartResult = result
			return true
		}) {
			s.log().Info("[schedule] auto-restart deferred: " + result)
		}
		return
	}
	if result == "" {
		result = "ok"
	}
	applied := s.updateState(gen, func(st *State) bool {
		st.AutoRestartDay = formatDay(now)
		st.AutoRestartLastAt = formatRFC3339(now)
		st.AutoRestartLastTryAt = ""
		st.AutoRestartResult = result
		return true
	})
	if !applied {
		s.log().Info("[schedule] auto-restart plan changed mid-flight, skipping panel restart")
		return
	}
	if s.RestartPanel == nil {
		s.log().Info("[schedule] auto-restart: " + result)
		return
	}
	s.log().Info("[schedule] auto-restart: " + result + "; restarting panel")
	if err := s.RestartPanel(ctx); err != nil {
		msg := "error:panel:" + err.Error()
		s.updateState(gen, func(st *State) bool {
			st.AutoRestartDay = formatDay(now)
			st.AutoRestartLastAt = formatRFC3339(now)
			st.AutoRestartLastTryAt = ""
			st.AutoRestartResult = msg
			return true
		})
		s.log().Warn(fmt.Sprintf("[schedule] auto-restart panel failed: %v", err))
	}
}
