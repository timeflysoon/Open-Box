package bandwidth

import (
	"context"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

// 路由器取消带宽检测时不能把取消记成一次失败样本,已有历史要原样保留;恢复后成功再追加。
func TestCancelBandwidthKeepsExistingHistory(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	old := Sample{At: now.UnixMilli() - 1000, Mbps: 12.5, Basis: DefaultSettings().Basis()}
	svc := &Service{
		Now:     func() time.Time { return now },
		pending: map[string]queueItem{"n1": {SubID: "s1", RequestedAt: 200, Manual: true}},
		measures: map[string]Measurement{"n1": {
			Sample: old, CompletedAt: old.At, History: []Sample{old},
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	svc.Measure = func(ctx context.Context, _ string, _ int64) MeasureResult {
		close(started)
		<-ctx.Done()
		return MeasureResult{Failed: true, Error: ctx.Err().Error(), Reason: "failed"}
	}
	done := make(chan struct{})
	go func() { svc.RunOnce(ctx); close(done) }()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled RunOnce did not return")
	}
	if q, ok := svc.pending["n1"]; !ok || !q.Manual || q.RequestedAt != 200 {
		t.Fatalf("cancelled item not requeued: %+v", svc.pending)
	}
	m := svc.measures["n1"]
	if m.Mbps != old.Mbps || m.Failed || len(m.History) != 1 || m.History[0] != old {
		t.Fatalf("cancelled measurement changed history: %+v", m)
	}
	if m.Error != "" || m.Reason != "" || svc.cooldownUntil != 0 {
		t.Fatalf("cancelled measurement recorded error/cooldown: %+v cool=%d", m, svc.cooldownUntil)
	}

	svc.Measure = func(context.Context, string, int64) MeasureResult { return MeasureResult{Mbps: 20} }
	svc.RunOnce(context.Background())
	m = svc.measures["n1"]
	if len(m.History) != 2 || m.History[0] != old || m.History[1].Mbps != 20 || m.Mbps != 20 {
		t.Fatalf("resumed measurement should append one sample: %+v", m)
	}
}

// 限流降档重试期间被取消,同样不能把取消后的原失败结果写进历史。
func TestCancelDuringRateLimitRetryKeepsExistingHistory(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	old := Sample{At: now.UnixMilli() - 1000, Mbps: 9, Basis: DefaultSettings().Basis()}
	svc := &Service{
		Now:     func() time.Time { return now },
		pending: map[string]queueItem{"n1": {SubID: "s1", RequestedAt: 200, Manual: true}},
		measures: map[string]Measurement{"n1": {
			Sample: old, CompletedAt: old.At, History: []Sample{old},
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	started := make(chan struct{})
	svc.Measure = func(ctx context.Context, _ string, _ int64) MeasureResult {
		calls++
		if calls == 1 {
			return MeasureResult{Failed: true, Reason: probe.ReasonRateLimited}
		}
		close(started)
		<-ctx.Done()
		return MeasureResult{Failed: true, Error: ctx.Err().Error(), Reason: "failed"}
	}
	done := make(chan struct{})
	go func() { svc.RunOnce(ctx); close(done) }()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled retry did not return")
	}
	m := svc.measures["n1"]
	if len(m.History) != 1 || m.History[0] != old || m.Mbps != old.Mbps || m.Failed {
		t.Fatalf("cancel during retry changed history: %+v", m)
	}
	if q, ok := svc.pending["n1"]; !ok || !q.Manual {
		t.Fatalf("item not requeued after cancelled retry: %+v", svc.pending)
	}
}
