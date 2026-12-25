package autorestart

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

type testEnv struct {
	sched             *Scheduler
	path              string
	profile           map[string]any
	loc               *time.Location
	coreCalls         int
	panelCalls        int
	coreResult        string
	coreRan           bool
	coreErr           error
	panelErr          error
	updateRunning     bool
	updateJustStarted bool
	panelState        State
}

func newTestEnv(t *testing.T, enabled bool, hour, days int) *testEnv {
	t.Helper()
	e := &testEnv{
		path: filepath.Join(t.TempDir(), "data", "schedule-state.json"),
		profile: map[string]any{
			"autoRestart": map[string]any{"enabled": enabled, "hour": float64(hour), "days": float64(days)},
		},
		loc:        time.FixedZone("CST", 8*3600),
		coreRan:    true,
		coreResult: "core restarted",
	}
	e.sched = &Scheduler{
		StatePath:         e.path,
		Profile:           func(context.Context) (map[string]any, error) { return e.profile, nil },
		Location:          func(context.Context) *time.Location { return e.loc },
		UpdateRunning:     func(context.Context) bool { return e.updateRunning },
		UpdateJustStarted: func() bool { return e.updateJustStarted },
		RunAutoRestartCore: func(context.Context) (string, bool, error) {
			e.coreCalls++
			return e.coreResult, e.coreRan, e.coreErr
		},
		RestartPanel: func(context.Context) error {
			e.panelCalls++
			e.panelState = LoadState(e.path)
			return e.panelErr
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return e
}

func at(hour int) time.Time {
	return time.Date(2026, 11, 25, hour, 0, 0, 0, time.FixedZone("CST", 8*3600))
}

func TestTickDueRunsCoreAndPanelAndRecordsState(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st := LoadState(e.path)
	if st.AutoRestartDay != "2026-11-25" || st.AutoRestartLastAt != "2026-11-24T20:00:00Z" ||
		st.AutoRestartLastTryAt != "" || st.AutoRestartResult != "core restarted" {
		t.Errorf("状态: %+v", st)
	}
	// 面板重启前就应已落盘成功结果（中途被杀也能留下"已跑过"）
	if e.panelState.AutoRestartResult != "core restarted" || e.panelState.AutoRestartDay != "2026-11-25" {
		t.Errorf("panel 回调看到的状态: %+v", e.panelState)
	}
	// 同一天再 tick 不能再来一次
	e.sched.TickAt(context.Background(), at(4).Add(time.Minute))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Errorf("同一天重复执行: core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
}

func TestTickStoppedCoreStillRestartsPanel(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	e.coreResult = "core stopped, skipped core deploy"
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	if st := LoadState(e.path); st.AutoRestartResult != "core stopped, skipped core deploy" {
		t.Errorf("状态: %+v", st)
	}
}

func TestTickCoreErrorRecordsAndSkipsPanel(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	if err := SaveState(e.path, State{
		AutoRestartDay: "2026-11-01", AutoRestartLastAt: "2026-11-01T00:00:00Z",
		AutoRestartLastTryAt: "2026-11-24T19:00:00Z", AutoRestartResult: "old",
	}); err != nil {
		t.Fatal(err)
	}
	e.coreErr = errors.New("boom")
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 1 || e.panelCalls != 0 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st := LoadState(e.path)
	if st.AutoRestartResult != "error:core:boom" || st.AutoRestartDay != "2026-11-25" ||
		st.AutoRestartLastAt != "" || st.AutoRestartLastTryAt != "" {
		t.Errorf("状态: %+v", st)
	}
}

func TestTickUpdateJustStartedSkips(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	e.updateJustStarted = true
	// 预置其它字段，验证跳过时 subscriptions 保留
	if err := SaveState(e.path, State{Subscriptions: map[string]any{"s": "keep"}}); err != nil {
		t.Fatal(err)
	}
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 0 || e.panelCalls != 0 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st := LoadState(e.path)
	if st.AutoRestartDay != "2026-11-25" || st.AutoRestartLastAt != "2026-11-24T20:00:00Z" ||
		st.AutoRestartLastTryAt != "" || st.AutoRestartResult != "skipped:update-started" {
		t.Errorf("状态: %+v", st)
	}
	if st.Subscriptions["s"] != "keep" {
		t.Errorf("subscriptions 丢了: %+v", st)
	}
}

func TestTickUpdateRunningBusyThrottle(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	e.updateRunning = true
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 0 || e.panelCalls != 0 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st := LoadState(e.path)
	if st.AutoRestartResult != "busy:update-running" || st.AutoRestartLastTryAt != "2026-11-24T20:00:00Z" ||
		st.AutoRestartDay != "" || st.AutoRestartLastAt != "" {
		t.Errorf("状态: %+v", st)
	}
	// 10 分钟内不再试
	e.updateRunning = false
	e.sched.TickAt(context.Background(), at(4).Add(5*time.Minute))
	if e.coreCalls != 0 {
		t.Fatalf("10 分钟内不该试: core=%d", e.coreCalls)
	}
	// 正好 10 分钟可以试
	e.sched.TickAt(context.Background(), at(4).Add(10*time.Minute))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Errorf("10 分钟后该执行: core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st = LoadState(e.path)
	if st.AutoRestartResult != "core restarted" || st.AutoRestartLastTryAt != "" || st.AutoRestartDay != "2026-11-25" {
		t.Errorf("状态: %+v", st)
	}
}

func TestTickClockRollbackThrottles(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	if err := SaveState(e.path, State{AutoRestartLastTryAt: "2026-11-24T20:05:00Z"}); err != nil {
		t.Fatal(err)
	}
	// 时钟回拨 5 分钟：视为仍在 10 分钟冷却内
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 0 || e.panelCalls != 0 {
		t.Fatalf("时钟回拨不该触发: core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
}

func TestTickCoreNotRanDoesNotConsumeDay(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	e.coreRan = false
	e.coreResult = "busy:other"
	e.sched.TickAt(context.Background(), at(4))
	if e.panelCalls != 0 {
		t.Fatal("没实际执行不该重启面板")
	}
	st := LoadState(e.path)
	if st.AutoRestartResult != "busy:other" || st.AutoRestartLastTryAt != "2026-11-24T20:00:00Z" ||
		st.AutoRestartDay != "" || st.AutoRestartLastAt != "" {
		t.Errorf("状态: %+v", st)
	}
	// 空结果按上游回退 busy
	e2 := newTestEnv(t, true, 4, 1)
	e2.coreRan = false
	e2.coreResult = ""
	e2.sched.TickAt(context.Background(), at(4))
	if st := LoadState(e2.path); st.AutoRestartResult != "busy" {
		t.Errorf("空结果应回退 busy: %+v", st)
	}
}

func TestTickDayInterval(t *testing.T) {
	e := newTestEnv(t, true, 4, 3)
	if err := SaveState(e.path, State{
		AutoRestartDay: "2026-11-23", AutoRestartLastAt: "2026-11-22T20:00:00Z", AutoRestartResult: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	// 过了 2 天，不到 3 天
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 0 {
		t.Fatalf("不到间隔不该执行: %d", e.coreCalls)
	}
	// 11-26 04:00：满 3 天
	e.sched.TickAt(context.Background(), time.Date(2026, 11, 26, 4, 0, 0, 0, e.loc))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Errorf("满 3 天该执行: core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
}

func TestTickDisabledOrWrongHourOrWrongLocation(t *testing.T) {
	e := newTestEnv(t, false, 4, 1)
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 0 {
		t.Error("关闭时不该执行")
	}
	e = newTestEnv(t, true, 4, 1)
	e.sched.TickAt(context.Background(), at(3))
	if e.coreCalls != 0 {
		t.Error("不到整点不该执行")
	}
	// 同一时刻在 UTC 是前一天 20:00，按配置时区（+08:00）算还是 25 日 04:00
	e = newTestEnv(t, true, 4, 1)
	e.sched.TickAt(context.Background(), time.Date(2026, 11, 24, 20, 0, 0, 0, time.UTC))
	if e.coreCalls != 1 {
		t.Error("应按 Location 时区判断小时")
	}
	if st := LoadState(e.path); st.AutoRestartDay != "2026-11-25" || st.AutoRestartLastAt != "2026-11-24T20:00:00Z" {
		t.Errorf("应按 Location 时区写日期: %+v", st)
	}
}

func TestTickPanelErrorRecords(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	if err := SaveState(e.path, State{
		AutoRestartLastAt: "2026-11-01T00:00:00Z", AutoRestartLastTryAt: "2026-11-24T19:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	e.panelErr = errors.New("restart failed")
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 1 || e.panelCalls != 1 {
		t.Fatalf("core=%d panel=%d", e.coreCalls, e.panelCalls)
	}
	st := LoadState(e.path)
	if st.AutoRestartResult != "error:panel:restart failed" || st.AutoRestartDay != "2026-11-25" ||
		st.AutoRestartLastAt != "" || st.AutoRestartLastTryAt != "" {
		t.Errorf("状态: %+v", st)
	}
}

func TestTickPlanChangedMidFlightSkipsPanel(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	origCore := e.sched.RunAutoRestartCore
	e.sched.RunAutoRestartCore = func(ctx context.Context) (string, bool, error) {
		e.sched.Reset() // 模拟执行内核重启期间 PUT 改了计划
		return origCore(ctx)
	}
	e.sched.TickAt(context.Background(), at(4))
	if e.coreCalls != 1 {
		t.Fatalf("core=%d", e.coreCalls)
	}
	if e.panelCalls != 0 {
		t.Error("计划中途变了不该再重启面板")
	}
	st := LoadState(e.path)
	if st.AutoRestartDay != "" || st.AutoRestartLastAt != "" || st.AutoRestartLastTryAt != "" || st.AutoRestartResult != "" {
		t.Errorf("计划变更后旧执行结果不该写回状态: %+v", st)
	}
}

func TestResetClearsOnlyAutoRestartState(t *testing.T) {
	e := newTestEnv(t, true, 4, 1)
	if err := SaveState(e.path, State{
		Subscriptions:  map[string]any{"s": "keep"},
		AutoRestartDay: "2026-11-25", AutoRestartLastAt: "a", AutoRestartLastTryAt: "b", AutoRestartResult: "c",
	}); err != nil {
		t.Fatal(err)
	}
	e.sched.Reset()
	st := LoadState(e.path)
	if st.AutoRestartDay != "" || st.AutoRestartLastAt != "" || st.AutoRestartLastTryAt != "" || st.AutoRestartResult != "" {
		t.Errorf("没清干净: %+v", st)
	}
	if st.Subscriptions["s"] != "keep" {
		t.Errorf("subscriptions 不该动: %+v", st)
	}
	if e.sched.gen.Load() == 0 {
		t.Error("Reset 应递增计划代际")
	}
}

func TestTickEmptyStatePathOrNoCallbacks(t *testing.T) {
	(&Scheduler{}).Tick(context.Background())
	e := newTestEnv(t, true, 4, 1)
	e.sched.RunAutoRestartCore = nil
	e.sched.RestartPanel = nil
	e.sched.TickAt(context.Background(), at(4))
	if _, err := filepath.Abs(e.path); err != nil {
		t.Fatal(err)
	}
	if st := LoadState(e.path); st.AutoRestartDay != "" || st.AutoRestartLastTryAt != "" {
		t.Errorf("既没内核也没面板回调时不该写状态: %+v", st)
	}
}
