package nodeunlock

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

func defaultEgressResources() egresscoord.ResourceSet {
	return egresscoord.NormalizeResources(egresscoord.ResourceSet{})
}

func TestManualUnlockForegroundConflictAndCancel(t *testing.T) {
	tr := egresscoord.NewTracker()
	svc := &Service{ProbesJobs: fakeUnlockProbes(), Tracker: tr, EgressWait: 30 * time.Millisecond}

	hold, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("hold foreground bandwidth claim")
	}
	if _, err := svc.Query(context.Background(), "n1", true); !errors.Is(err, ErrEgressConflict) {
		t.Fatalf("foreground conflict = %v, want ErrEgressConflict", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := svc.Query(ctx, "n1", true); !errors.Is(err, ErrEgressCanceled) {
		t.Fatalf("ctx cancel during wait = %v, want ErrEgressCanceled", err)
	}
	hold.Release()
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil || res == nil || len(res.AllItems()) != 12 {
		t.Fatalf("after release: res=%v err=%v", res, err)
	}
	if tr.HasActiveClaims() {
		t.Fatal("manual unlock claim must be released after Query")
	}
}

func TestManualUnlockPreemptsBackgroundBandwidth(t *testing.T) {
	tr := egresscoord.NewTracker()
	var canceled atomic.Int32
	bg, ok := tr.TryAcquire(egresscoord.KindBandwidthBg, defaultEgressResources(), func() { canceled.Add(1) })
	if !ok {
		t.Fatal("background bandwidth claim")
	}
	seenForeground := atomic.Bool{}
	svc := &Service{
		Tracker: tr,
		ProbesJobs: func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
			if tr.HasActiveForeground() {
				seenForeground.Store(true)
			}
			return fakeUnlockProbes()(ctx, tag, jobs)
		},
	}
	if _, err := svc.Query(context.Background(), "n1", true); err != nil {
		t.Fatal(err)
	}
	if !bg.HadInterference() || canceled.Load() != 1 {
		t.Fatalf("background interference=%v cancel=%d", bg.HadInterference(), canceled.Load())
	}
	if !seenForeground.Load() {
		t.Fatal("manual unlock probe must run with foreground claim held")
	}
	bg.Release()
	if tr.HasActiveClaims() {
		t.Fatal("all claims should be released")
	}
}

func TestQueryPlatformsBackgroundYieldAndPreemption(t *testing.T) {
	tr := egresscoord.NewTracker()
	var calls atomic.Int32
	svc := &Service{
		Tracker: tr,
		ProbesJobs: func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
			calls.Add(1)
			return fakeUnlockProbes()(ctx, tag, jobs)
		},
	}
	fg, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("foreground claim")
	}
	if _, err := svc.QueryPlatforms(context.Background(), "n1", []string{"netflix"}); !errors.Is(err, ErrEgressBusy) {
		t.Fatalf("blocked background = %v, want ErrEgressBusy", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("blocked background should not probe, calls=%d", calls.Load())
	}
	fg.Release()

	started := make(chan struct{})
	var once sync.Once
	svc.ProbesJobs = func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		calls.Add(1)
		once.Do(func() { close(started) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.QueryPlatforms(context.Background(), "n1", []string{"netflix"})
		done <- err
	}()
	<-started
	fg2, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("foreground bandwidth should preempt unlock background")
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrEgressPreempted) {
			t.Fatalf("preempted background = %v, want ErrEgressPreempted", err)
		}
	case <-time.After(time.Second):
		t.Fatal("preempted QueryPlatforms did not return")
	}
	fg2.Release()
}

func egressSchedulerProfile() map[string]any {
	return map[string]any{
		"unlockSchedule": map[string]any{"intervalDays": float64(3), "startHour": float64(4)},
		"routing": map[string]any{"policies": []any{
			map[string]any{"id": "p1", "name": "流媒体", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}, "unlockFilterMode": "and"},
		}},
	}
}

func newEgressTestScheduler(t *testing.T, tr *egresscoord.Tracker, foregroundPending func() bool, probes ProbesJobs) (*Scheduler, *Ledger) {
	t.Helper()
	ledger := NewLedger(newTestStore(t))
	now := time.Unix(1790000000, 0)
	svc := &Service{ProbesJobs: probes, Now: func() time.Time { return now }, Tracker: tr, Fingerprint: func(string) string { return "fp-A" }}
	profile := egressSchedulerProfile()
	catalog := []CatalogEntry{{Tag: "A", Fingerprint: "fp-A"}}
	sched := NewScheduler(SchedulerOptions{
		Ledger: ledger, Service: svc,
		Catalog: func(context.Context) ([]CatalogEntry, error) { return catalog, nil },
		Profile: func(context.Context) (map[string]any, error) { return profile, nil },
		Groups: func(context.Context) ([]any, error) {
			return []any{
				map[string]any{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
				map[string]any{"id": "all-auto", "name": "所有-自动", "type": "urltest"},
				map[string]any{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
			}, nil
		},
		Now:               func() time.Time { return now },
		InterNodeDelay:    -1,
		ProbeTimeout:      5 * time.Second,
		Tracker:           tr,
		ForegroundPending: foregroundPending,
	})
	return sched, ledger
}

func TestSchedulerYieldsBeforeProbeAndResumes(t *testing.T) {
	tr := egresscoord.NewTracker()
	var calls atomic.Int32
	probes := func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		calls.Add(1)
		return fakeUnlockProbes()(ctx, tag, jobs)
	}
	fg, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("hold foreground")
	}
	sched, ledger := newEgressTestScheduler(t, tr, nil, probes)
	st, err := sched.Run(context.Background(), RunOptions{Force: true, Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || st.LastError != "" {
		t.Fatalf("yield should not probe or error: calls=%d status=%+v", calls.Load(), st)
	}
	if _, has := ledger.NodeItems("A"); has {
		t.Fatal("yielded scheduler must not write failed/empty ledger items")
	}
	fg.Release()
	sched.tick()
	if calls.Load() != 1 {
		t.Fatalf("resume after release should probe once, calls=%d", calls.Load())
	}
	if !ledger.HasPriorPass("A", "netflix:full") {
		t.Fatal("resumed probe should record ledger result")
	}
}

func TestSchedulerPreemptionYieldsAndResumes(t *testing.T) {
	tr := egresscoord.NewTracker()
	var calls atomic.Int32
	var block atomic.Bool
	block.Store(true)
	started := make(chan struct{})
	var once sync.Once
	probes := func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		calls.Add(1)
		if block.Load() {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return fakeUnlockProbes()(ctx, tag, jobs)
	}
	sched, ledger := newEgressTestScheduler(t, tr, nil, probes)
	done := make(chan error, 1)
	go func() {
		_, err := sched.Run(context.Background(), RunOptions{Force: true, Trigger: "manual"})
		done <- err
	}()
	<-started
	fg, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("foreground should preempt running unlock background")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("preempted scheduler Run = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preempted scheduler Run did not return")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want 1", calls.Load())
	}
	if _, has := ledger.NodeItems("A"); has {
		t.Fatal("preempted probe must not write ledger items")
	}
	if st := sched.Status(context.Background()); st.LastError != "" {
		t.Fatalf("preemption should not set lastError: %q", st.LastError)
	}
	block.Store(false)
	fg.Release()
	sched.tick()
	if calls.Load() != 2 || !ledger.HasPriorPass("A", "netflix:full") {
		t.Fatalf("resume calls=%d priorPass=%v", calls.Load(), ledger.HasPriorPass("A", "netflix:full"))
	}
}

func TestUnlockBatchRunnerYieldsToForegroundAndPending(t *testing.T) {
	tr := egresscoord.NewTracker()
	var calls atomic.Int32
	r := NewUnlockBatchRunner(nil, func(ctx context.Context, tag string, plats []string) ([]Item, error) {
		calls.Add(1)
		return []Item{{ID: "netflix", Status: StatusYes, Detail: DetailFull}}, nil
	})
	r.Tracker = tr
	r.InterNodeDelay = -1
	r.Timeout = 5 * time.Second

	fg, ok := tr.TryAcquire(egresscoord.KindBandwidthManual, defaultEgressResources(), nil)
	if !ok {
		t.Fatal("foreground claim")
	}
	res := r.RunBatch(context.Background(), []UnlockBatchTask{{Tag: "A", Fingerprint: "fp", Platforms: []string{"netflix"}}})
	if len(res) != 1 || res[0].Yielded != "foreground_preempt" || calls.Load() != 0 {
		t.Fatalf("foreground yield = %+v calls=%d", res, calls.Load())
	}
	fg.Release()

	r.ForegroundPending = func() bool { return true }
	res = r.RunBatch(context.Background(), []UnlockBatchTask{{Tag: "A", Fingerprint: "fp", Platforms: []string{"netflix"}}})
	if len(res) != 1 || res[0].Yielded != "bandwidth_busy" || calls.Load() != 0 {
		t.Fatalf("pending bandwidth yield = %+v calls=%d", res, calls.Load())
	}
	r.ForegroundPending = nil
	res = r.RunBatch(context.Background(), []UnlockBatchTask{{Tag: "A", Fingerprint: "fp", Platforms: []string{"netflix"}}})
	if len(res) != 1 || res[0].Yielded != "" || calls.Load() != 1 || len(res[0].Items) != 1 {
		t.Fatalf("unblocked batch = %+v calls=%d", res, calls.Load())
	}
}
