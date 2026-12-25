package update

import (
	"context"
	"testing"
	"time"
)

func TestTickAfterTickCalledBeforeWaitAndSeesJustStarted(t *testing.T) {
	now := time.Date(2026, 11, 25, 4, 0, 0, 0, time.UTC)
	s, _, _, _ := newScheduler(t, now, files())
	calls := 0
	sawStarted := false
	s.AfterTick = func(context.Context) {
		calls++
		sawStarted = s.JustStarted()
	}
	s.Tick(context.Background())
	if calls != 1 || !sawStarted {
		t.Fatalf("AfterTick calls=%d sawStarted=%v", calls, sawStarted)
	}
	// 同一天第二次 tick 不开升级，AfterTick 仍要跑且看到本次没开升级
	sawStarted = true
	s.Tick(context.Background())
	if calls != 2 || sawStarted {
		t.Fatalf("第二次 AfterTick calls=%d sawStarted=%v", calls, sawStarted)
	}
}

func TestTickAfterTickCalledOnEarlyReturn(t *testing.T) {
	s := &Scheduler{}
	called := 0
	s.AfterTick = func(context.Context) { called++ }
	s.Tick(context.Background())
	if called != 1 {
		t.Fatalf("空 Scheduler 也应调用 AfterTick 一次: %d", called)
	}
}
