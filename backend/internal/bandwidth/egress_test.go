package bandwidth

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
)

func defaultBandwidthEgress() egresscoord.ResourceSet {
	return egresscoord.NormalizeResources(egresscoord.ResourceSet{})
}

func TestRunOnceBackgroundYieldsAndRequeues(t *testing.T) {
	tr := egresscoord.NewTracker()
	fg, ok := tr.TryAcquire(egresscoord.KindUnlockManual, defaultBandwidthEgress(), nil)
	if !ok {
		t.Fatal("foreground unlock claim")
	}
	var calls atomic.Int32
	svc := &Service{
		Tracker:  tr,
		Measure:  func(context.Context, string, int64) MeasureResult { calls.Add(1); return MeasureResult{Mbps: 10} },
		pending:  map[string]queueItem{"bg": {SubID: "s1", RequestedAt: 100, Manual: false}},
		measures: map[string]Measurement{},
	}
	svc.RunOnce(context.Background())
	if calls.Load() != 0 {
		t.Fatalf("background should yield, calls=%d", calls.Load())
	}
	if q, ok := svc.pending["bg"]; !ok || q.RequestedAt != 100 || q.Manual {
		t.Fatalf("pending item not preserved: %+v", svc.pending)
	}
	if _, ok := svc.measures["bg"]; ok {
		t.Fatalf("yielded measurement must not be recorded: %+v", svc.measures)
	}
	if svc.HasPendingManual() {
		t.Fatal("background item is not a manual pending item")
	}
	fg.Release()
	svc.RunOnce(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("after release calls=%d, want 1", calls.Load())
	}
	if m, ok := svc.measures["bg"]; !ok || m.Mbps != 10 || m.Pending {
		t.Fatalf("measurement not recorded after release: %+v", svc.measures)
	}
	if len(svc.pending) != 0 {
		t.Fatalf("pending should be consumed: %+v", svc.pending)
	}
}

func TestRunOnceBackgroundPreemptedRequeuesWithoutRecord(t *testing.T) {
	tr := egresscoord.NewTracker()
	started := make(chan struct{})
	var mode atomic.Int32 // 0 = block until preempted, 1 = success
	var calls atomic.Int32
	svc := &Service{
		Tracker:  tr,
		pending:  map[string]queueItem{"bg": {SubID: "s1", RequestedAt: 200}},
		measures: map[string]Measurement{},
		Measure: func(ctx context.Context, _ string, _ int64) MeasureResult {
			calls.Add(1)
			if mode.Load() == 0 {
				close(started)
				<-ctx.Done()
				return MeasureResult{Failed: true, Error: ctx.Err().Error(), Reason: "failed"}
			}
			return MeasureResult{Mbps: 20}
		},
	}
	done := make(chan struct{})
	go func() {
		svc.RunOnce(context.Background())
		close(done)
	}()
	<-started
	fg, ok := tr.TryAcquire(egresscoord.KindUnlockManual, defaultBandwidthEgress(), nil)
	if !ok {
		t.Fatal("foreground unlock should preempt background bandwidth")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("preempted RunOnce did not return")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
	if q, ok := svc.pending["bg"]; !ok || q.RequestedAt != 200 || q.Manual {
		t.Fatalf("preempted item should be requeued once: %+v", svc.pending)
	}
	if _, ok := svc.measures["bg"]; ok {
		t.Fatalf("preempted measurement must not be recorded: %+v", svc.measures)
	}
	if svc.CooldownUntil() != 0 {
		t.Fatal("preempted attempt must not start cooldown")
	}
	fg.Release()
	mode.Store(1)
	svc.RunOnce(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("resumed calls=%d, want 2", calls.Load())
	}
	if m, ok := svc.measures["bg"]; !ok || m.Mbps != 20 {
		t.Fatalf("resumed measurement not recorded: %+v", svc.measures)
	}
}

func TestRunOnceManualWaitsThenRequeues(t *testing.T) {
	tr := egresscoord.NewTracker()
	hold, ok := tr.TryAcquire(egresscoord.KindUnlockManual, defaultBandwidthEgress(), nil)
	if !ok {
		t.Fatal("hold foreground unlock")
	}
	var calls atomic.Int32
	svc := &Service{
		Tracker:        tr,
		foregroundWait: 30 * time.Millisecond,
		Measure:        func(context.Context, string, int64) MeasureResult { calls.Add(1); return MeasureResult{Mbps: 30} },
		pending:        map[string]queueItem{"m": {SubID: "s1", RequestedAt: 300, Manual: true}},
		measures:       map[string]Measurement{},
	}
	if !svc.HasPendingManual() {
		t.Fatal("manual item should be reported pending")
	}
	start := time.Now()
	svc.RunOnce(context.Background())
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Fatalf("manual wait returned too early: %v", elapsed)
	}
	if calls.Load() != 0 {
		t.Fatalf("blocked manual should not measure, calls=%d", calls.Load())
	}
	if q, ok := svc.pending["m"]; !ok || !q.Manual || q.RequestedAt != 300 {
		t.Fatalf("manual pending not preserved: %+v", svc.pending)
	}
	if _, ok := svc.measures["m"]; ok {
		t.Fatalf("blocked manual must not record: %+v", svc.measures)
	}
	hold.Release()
	svc.RunOnce(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("manual after release calls=%d", calls.Load())
	}
	if m, ok := svc.measures["m"]; !ok || m.Mbps != 30 {
		t.Fatalf("manual measurement not recorded: %+v", svc.measures)
	}
}

func TestRunOnceManualPreemptsBackgroundUnlock(t *testing.T) {
	tr := egresscoord.NewTracker()
	var canceled atomic.Int32
	bg, ok := tr.TryAcquire(egresscoord.KindUnlockBg, defaultBandwidthEgress(), func() { canceled.Add(1) })
	if !ok {
		t.Fatal("background unlock claim")
	}
	var calls atomic.Int32
	svc := &Service{
		Tracker:  tr,
		Measure:  func(context.Context, string, int64) MeasureResult { calls.Add(1); return MeasureResult{Mbps: 40} },
		pending:  map[string]queueItem{"m": {SubID: "s1", RequestedAt: 400, Manual: true}},
		measures: map[string]Measurement{},
	}
	svc.RunOnce(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("manual should run after preempting unlock background, calls=%d", calls.Load())
	}
	if !bg.HadInterference() || canceled.Load() != 1 {
		t.Fatalf("background unlock interference=%v cancel=%d", bg.HadInterference(), canceled.Load())
	}
	if m, ok := svc.measures["m"]; !ok || m.Mbps != 40 {
		t.Fatalf("manual measurement not recorded: %+v", svc.measures)
	}
	bg.Release()
	if tr.HasActiveClaims() {
		t.Fatal("all claims should be released")
	}
}
