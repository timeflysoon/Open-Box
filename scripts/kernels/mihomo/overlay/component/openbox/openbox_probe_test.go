package openbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

func TestProbeLocalPressurePreservesHealthAndConfirmation(t *testing.T) {
	Reset(nil)
	defer Reset(nil)
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	ctx := WithProbeOptions(context.Background(), ProbeOptions{Force: true, Priority: "critical"})
	for _, active := range []bool{false, true} {
		SetGroupInspector(func(any, ProbeCondition) (bool, bool) { return true, active })
		defer SetGroupInspector(nil)
		c := Condition(fmt.Sprint(t.Name(), active), "https://test.invalid", "204")
		if _, err := Probe(ctx, c.Tag, c, func(context.Context) (uint16, error) { return 15, nil }); err != nil {
			t.Fatal(err)
		}
		before := Result(c)
		for _, cause := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.ENOBUFS, syscall.EADDRNOTAVAIL} {
			_, err := Probe(ctx, c.Tag, c, func(context.Context) (uint16, error) {
				return 0, fmt.Errorf("local socket: %w", cause)
			})
			if !errors.Is(err, cause) || Result(c) != before || HasConfirmedFailures() || HoldCurrent(c) {
				t.Fatalf("pressure changed health, active=%v cause=%v got=%+v err=%v", active, cause, Result(c), err)
			}
		}
	}

	// A canceled recheck followed by local pressure must not turn one
	// remote failure into a confirmed outage on the final attempt.
	c := Condition(t.Name(), "https://test.invalid", "204")
	failed := time.Now().Add(-time.Second)
	e := &probeEntry{identity: c.Tag, failedAt: failed, result: ProbeResult{Time: failed, Err: syscall.ECONNRESET}}
	state.Lock()
	state.entries[c] = e
	state.Unlock()
	var calls atomic.Int32
	scheduleConfirmRecheck(c.Tag, c, e, failed, 0, time.Second, func(context.Context) (uint16, error) {
		if calls.Add(1) == 1 {
			return 0, context.Canceled
		}
		return 0, syscall.EMFILE
	})
	if calls.Load() != 2 || !HoldCurrent(c) || HasConfirmedFailures() || !errors.Is(Result(c).Err, syscall.ECONNRESET) {
		t.Fatalf("local retry confirmed a remote failure: calls=%d, result=%+v", calls.Load(), Result(c))
	}
	_, _ = Probe(ctx, c.Tag, c, func(context.Context) (uint16, error) { return 16, nil })
	if HoldCurrent(c) || Result(c).Delay != 16 {
		t.Fatal("real recovery did not clear suspicion")
	}
}

func TestProbeCacheKeepsConditionsAndCompletionTime(t *testing.T) {
	var calls atomic.Int32
	c := Condition(t.Name(), "http://example.test", "204")
	ctx := WithProbeOptions(context.Background(), ProbeOptions{Interval: time.Hour, Timeout: time.Second})
	run := func(context.Context) (uint16, error) { calls.Add(1); return 12, nil }
	if _, e := Probe(ctx, "node", c, run); e != nil {
		t.Fatal(e)
	}
	first := Result(c)
	Probe(ctx, "node", c, run)
	if calls.Load() != 1 || !Result(c).Time.Equal(first.Time) {
		t.Fatal("cache created a fresh observation")
	}
	other := Condition(c.Tag, c.URL, "200")
	Probe(ctx, "node", other, func(context.Context) (uint16, error) { calls.Add(1); return 0, errors.New("status") })
	if calls.Load() != 2 || Result(c).Err != nil || Result(other).Err == nil {
		t.Fatal("status conditions shared results")
	}
	Probe(ctx, "replacement", c, run)
	if calls.Load() != 3 {
		t.Fatal("replacement reused prior node health")
	}
}

func TestProbeCacheBoundsIdleAndProtectsInFlight(t *testing.T) {
	Reset(nil)
	defer Reset(nil)
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	run := func(context.Context) (uint16, error) { return 15, nil }
	auto := Condition(t.Name(), "https://auto.invalid", "204")
	if _, err := Probe(context.Background(), "auto", auto, run); err != nil {
		t.Fatal(err)
	}
	ctx := WithProbeOptions(context.Background(), ProbeOptions{Priority: "interactive", Force: true, Timeout: time.Minute})
	held := Condition(t.Name(), "https://held.invalid", "")
	started, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	go func() {
		_, err := Probe(ctx, "held", held, func(ctx context.Context) (uint16, error) {
			close(started)
			select {
			case <-resume:
				return 9, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		done <- err
	}()
	<-started
	manual := func(i int) ProbeCondition {
		return Condition(t.Name(), fmt.Sprintf("https://manual.invalid/%d", i), "")
	}
	for i := 0; i < probeCacheLimit+5; i++ {
		if _, err := Probe(ctx, "manual", manual(i), run); err != nil {
			t.Fatal(err)
		}
	}
	state.Lock()
	size, pending := len(state.entries), state.entries[held]
	queued := state.manual.size + state.automatic.size
	state.Unlock()
	if size != probeCacheLimit+1 || queued != probeCacheLimit || pending == nil ||
		!Result(manual(0)).Time.IsZero() || Result(auto).Delay != 15 || Result(manual(probeCacheLimit)).Delay != 15 {
		t.Fatalf("bad cache under pressure: size=%d idle=%d", size, queued)
	}
	unblock()
	if err := <-done; err != nil || Result(held).Delay != 9 {
		t.Fatalf("active probe evicted: %v", err)
	}
	// A same-condition identity change cannot leave an obsolete link
	// that later evicts the replacement or double-counts it.
	if _, err := Probe(ctx, "new", held, run); err != nil {
		t.Fatal(err)
	}
	state.Lock()
	size, queued = len(state.entries), state.manual.size+state.automatic.size
	state.Unlock()
	if size != probeCacheLimit || size != queued || Result(held).Delay != 15 {
		t.Fatalf("bad replacement: entries=%d queued=%d", size, queued)
	}
	Reset(nil)
	state.Lock()
	defer state.Unlock()
	if len(state.entries) != 0 || state.manual != (probeCache{}) || state.automatic != (probeCache{}) {
		t.Fatal("reset retained cache entries")
	}
}

func TestProbeQueueTimeoutStartsAfterAdmission(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	releases := []func(){}
	for i := 0; i < 3; i++ {
		r, e := acquire(context.Background(), 2)
		if e != nil {
			t.Fatal(e)
		}
		releases = append(releases, r)
	}
	released := false
	defer func() {
		if !released {
			for _, r := range releases {
				r()
			}
		}
	}()
	done := make(chan error, 1)
	c := Condition(t.Name(), "http://example.test", "")
	go func() {
		_, e := Probe(WithProbeOptions(context.Background(), ProbeOptions{Timeout: 30 * time.Millisecond}), "node", c, func(ctx context.Context) (uint16, error) {
			select {
			case <-time.After(10 * time.Millisecond):
				return 10, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		done <- e
	}()
	time.Sleep(60 * time.Millisecond)
	for _, r := range releases {
		r()
	}
	released = true
	if err := <-done; err != nil {
		t.Fatalf("queue time consumed the node timeout: %v", err)
	}
}

func TestProbeCancelledQueueDoesNotPublishFailure(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	releases := []func(){}
	for i := 0; i < 3; i++ {
		r, _ := acquire(context.Background(), 2)
		releases = append(releases, r)
	}
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	c := Condition(t.Name(), "http://example.test", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := Probe(ctx, "node", c, func(context.Context) (uint16, error) { t.Error("cancelled task ran"); return 1, nil })
	if !errors.Is(err, context.DeadlineExceeded) || !Result(c).Time.IsZero() {
		t.Fatal("queue cancellation became node health")
	}
}

func TestProbeCriticalPromotesQueuedSharedFlight(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	releases := []func(){}
	for i := 0; i < 3; i++ {
		r, _ := acquire(context.Background(), 2)
		releases = append(releases, r)
	}
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	c := Condition(t.Name(), "http://example.test", "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := atomic.Int32{}
	run := func(context.Context) (uint16, error) { calls.Add(1); return 8, nil }
	done := make(chan error, 1)
	go func() { _, err := Probe(ctx, "node", c, run); done <- err }()
	for {
		state.Lock()
		e := state.entries[c]
		ready := e != nil && e.flight != nil
		state.Unlock()
		if ready {
			break
		}
		time.Sleep(time.Millisecond)
	}
	failed := time.Now()
	_, err := Probe(WithProbeOptions(ctx, ProbeOptions{Priority: "critical", Force: true, After: failed}), "node", c, run)
	if !Result(c).StartedAt.After(failed) {
		t.Fatal("queued probe used enqueue time instead of actual start")
	}
	if err != nil {
		t.Fatal("critical did not take the reserved slot", err)
	}
	if err = <-done; err != nil || calls.Load() != 1 {
		t.Fatal("shared flight was not reused", err, calls.Load())
	}
}

func TestProbeSpacingThrottlesBurstStarts(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 30 * time.Millisecond
	admission.Lock()
	admission.next = time.Time{}
	admission.Unlock()
	defer func() {
		ProbeSpacing = prevSpacing
		admission.Lock()
		admission.next = time.Time{}
		admission.Unlock()
	}()

	starts := make(chan time.Time, 3)
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		c := Condition(t.Name()+string(rune('A'+i)), "http://example.test", "")
		go func(cond ProbeCondition) {
			_, err := Probe(WithProbeOptions(context.Background(), ProbeOptions{Timeout: time.Second}), cond.Tag, cond, func(context.Context) (uint16, error) {
				starts <- time.Now()
				return 5, nil
			})
			errs <- err
		}(c)
	}
	var minAt, maxAt time.Time
	for i := 0; i < 3; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		at := <-starts
		if minAt.IsZero() || at.Before(minAt) {
			minAt = at
		}
		if maxAt.IsZero() || at.After(maxAt) {
			maxAt = at
		}
	}
	span := maxAt.Sub(minAt)
	if span < 45*time.Millisecond {
		t.Fatalf("expected 3 burst starts to span at least ~60ms with 30ms spacing, got %v", span)
	}
}

func TestProbeDoesNotBumpRevisionOnNormalProbes(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	c := Condition(t.Name(), "http://example.test", "")
	before := Snapshot([]ProbeCondition{c})["revision"].(uint64)
	if _, err := Probe(context.Background(), "node", c, func(context.Context) (uint16, error) { return 25, nil }); err != nil {
		t.Fatal(err)
	}
	after := Snapshot([]ProbeCondition{c})["revision"].(uint64)
	if after != before {
		t.Fatalf("normal probe bumped snapshot revision: %d -> %d", before, after)
	}
}

func TestProbeSharedFlightSurvivesStartedCallerCancel(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	c := Condition(t.Name(), "http://example.test", "")
	started := make(chan struct{})
	release := make(chan struct{})
	run := func(ctx context.Context) (uint16, error) {
		close(started)
		select {
		case <-release:
			return 18, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	firstCtx, firstCancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := Probe(WithProbeOptions(firstCtx, ProbeOptions{Timeout: time.Second}), "node", c, run)
		firstDone <- err
	}()
	<-started
	secondDone := make(chan uint16, 1)
	secondErr := make(chan error, 1)
	go func() {
		d, err := Probe(WithProbeOptions(context.Background(), ProbeOptions{Timeout: time.Second}), "node", c, run)
		secondDone <- d
		secondErr <- err
	}()
	time.Sleep(15 * time.Millisecond)
	firstCancel()
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled caller error, got %v", err)
	}
	close(release)
	if err := <-secondErr; err != nil {
		t.Fatalf("shared flight was aborted by first caller cancel: %v", err)
	}
	if d := <-secondDone; d != 18 {
		t.Fatalf("unexpected shared flight delay: %d", d)
	}
}

func TestProbeIdleMemberFailsImmediatelyAndUnexpectedStatusConfirms(t *testing.T) {
	prevSpacing := ProbeSpacing
	prevDelay := ConfirmDelay
	ProbeSpacing = 0
	ConfirmDelay = 25 * time.Millisecond
	SetGroupInspector(func(identity any, c ProbeCondition) (bool, bool) {
		return true, identity == "active-node"
	})
	defer func() {
		ProbeSpacing = prevSpacing
		ConfirmDelay = prevDelay
		SetGroupInspector(nil)
	}()

	idleCond := Condition(t.Name()+"-idle", "http://example.test", "204")
	_, _ = Probe(context.Background(), "idle-node", idleCond, func(context.Context) (uint16, error) {
		return 0, errors.New("unexpected status 403")
	})
	if HoldCurrent(idleCond) {
		t.Fatal("idle group member entered HoldCurrent confirmation wait")
	}
	state.Lock()
	idleConfirmed := state.entries[idleCond].confirmed
	state.Unlock()
	if !idleConfirmed {
		t.Fatal("idle group member was not immediately marked confirmed failed")
	}

	activeCond := Condition(t.Name()+"-active", "http://example.test", "204")
	_, _ = Probe(context.Background(), "active-node", activeCond, func(context.Context) (uint16, error) {
		return 0, errors.New("unexpected status 403")
	})
	if !HoldCurrent(activeCond) {
		t.Fatal("active member did not enter HoldCurrent grace window")
	}
	deadline := time.Now().Add(2 * time.Second)
	for HoldCurrent(activeCond) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if HoldCurrent(activeCond) {
		t.Fatal("active member stayed stuck in HoldCurrent")
	}
	state.Lock()
	activeConfirmed := state.entries[activeCond].confirmed
	state.Unlock()
	if !activeConfirmed {
		t.Fatal("active member did not confirm after recheck")
	}
}

func TestProbeQualityPenalizesRepeatedPacketLoss(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() { ProbeSpacing = prevSpacing }()
	flakyCond := Condition(t.Name()+"-flaky", "http://loss.test", "")
	steadyCond := Condition(t.Name()+"-steady", "http://loss.test", "")
	for _, delay := range []uint16{50, 0, 260, 0, 60, 0, 280} {
		if delay == 0 {
			_, _ = Probe(context.Background(), "flaky", flakyCond, func(context.Context) (uint16, error) { return 0, errors.New("timeout") })
		} else {
			_, _ = Probe(context.Background(), "flaky", flakyCond, func(context.Context) (uint16, error) { return delay, nil })
		}
	}
	for _, delay := range []uint16{90, 92, 91, 93} {
		_, _ = Probe(context.Background(), "steady", steadyCond, func(context.Context) (uint16, error) { return delay, nil })
	}
	now := time.Now()
	flaky := Quality(flakyCond, now)
	steady := Quality(steadyCond, now)
	if flaky.Availability <= 0 || flaky.Availability >= 85 || !flaky.HasJitter || flaky.Jitter < 100 {
		t.Fatalf("expected packet-loss availability and cross-failure jitter, got %+v", flaky)
	}
	bw := NewBandwidthState()
	bw.Replace(map[string]BandwidthSample{
		"flaky":  {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"steady": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	scores, ok := bw.QualityScores(map[string]ProbeQuality{"flaky": flaky, "steady": steady}, now, nil)
	if !ok || scores["flaky"] >= scores["steady"]-25 {
		t.Fatalf("expected flaky node to score far below steady node: %+v", scores)
	}
}

func TestProbeFixedCadenceDoesNotSkipAlternateIntervalsAndHonorsDefaultTimeout(t *testing.T) {
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	prevTimeout := DefaultProbeTimeout()
	defer func() {
		ProbeSpacing = prevSpacing
		SetDefaultProbeTimeout(prevTimeout)
	}()

	SetDefaultProbeTimeout(12 * time.Second)
	if got := DefaultProbeTimeout(); got != 12*time.Second {
		t.Fatalf("DefaultProbeTimeout = %v, want 12s", got)
	}
	var observedDeadline time.Duration
	cTimeout := Condition(t.Name()+"-timeout", "http://example.test", "")
	_, err := Probe(context.Background(), "node-t", cTimeout, func(ctx context.Context) (uint16, error) {
		if dl, ok := ctx.Deadline(); ok {
			observedDeadline = time.Until(dl)
		}
		return 15, nil
	})
	if err != nil || observedDeadline < 10*time.Second || observedDeadline > 13*time.Second {
		t.Fatalf("probe did not inherit DefaultProbeTimeout: err=%v remaining=%v", err, observedDeadline)
	}

	// Simulate fixed-cadence ticker firing at T0 and T0 + interval where probe takes 30ms.
	interval := 80 * time.Millisecond
	cCadence := Condition(t.Name()+"-cadence", "http://example.test", "")
	var runs atomic.Int32
	probeOnce := func() bool {
		reused := false
		ctx := WithProbeOptions(context.Background(), ProbeOptions{Interval: interval, Reused: &reused})
		_, _ = Probe(ctx, "node-c", cCadence, func(context.Context) (uint16, error) {
			runs.Add(1)
			time.Sleep(30 * time.Millisecond)
			return 30, nil
		})
		return reused
	}
	t0 := time.Now()
	if probeOnce() {
		t.Fatal("initial probe unexpectedly reused cache")
	}
	// Immediate read within the same interval reuses cache.
	if !probeOnce() {
		t.Fatal("same-round read did not reuse fresh probe")
	}
	// Wait until T0 + interval (note: completion was at T0 + 30ms, so time.Since(result.Time) is only ~50ms < 80ms!).
	if wait := time.Until(t0.Add(interval + 2*time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}
	if probeOnce() || runs.Load() != 2 {
		t.Fatalf("fixed-cadence second tick was skipped due to completion timestamp drift: runs=%d", runs.Load())
	}
}

func TestProbeAntiStarvationMultiGroupReuseAndBackgroundPriority(t *testing.T) {
	Reset(nil)
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	defer func() {
		ProbeSpacing = prevSpacing
		Reset(nil)
		Bandwidth.Replace(nil)
		SetGroupInspector(nil)
	}()

	// 1. Execution-start reuse anchor: probe waits 70ms behind 3 occupied background slots,
	// then executes in 5ms. Second group calling Probe(interval=50ms) immediately after
	// MUST reuse the freshly completed probe instead of re-enqueueing a duplicate.
	releases := make([]func(), 0, 3)
	for range 3 {
		r, err := acquire(context.Background(), 2)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, r)
	}
	c := Condition(t.Name()+"-shared", "http://shared.invalid", "")
	var calls atomic.Int32
	done := make(chan bool, 1)
	go func() {
		reused := false
		ctx := WithProbeOptions(context.Background(), ProbeOptions{Interval: 50 * time.Millisecond, Owner: "group-a", Reused: &reused})
		_, _ = Probe(ctx, "shared-id", c, func(context.Context) (uint16, error) {
			calls.Add(1)
			time.Sleep(5 * time.Millisecond)
			return 20, nil
		})
		done <- reused
	}()
	for {
		state.Lock()
		e := state.entries[c]
		ready := e != nil && e.flight != nil
		state.Unlock()
		if ready {
			break
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(70 * time.Millisecond)
	for _, r := range releases {
		r()
	}
	if <-done || calls.Load() != 1 {
		t.Fatalf("unexpected first probe execution: calls=%d", calls.Load())
	}
	reused2 := false
	ctx2 := WithProbeOptions(context.Background(), ProbeOptions{Interval: 50 * time.Millisecond, Owner: "group-b", Reused: &reused2})
	_, err := Probe(ctx2, "shared-id", c, func(context.Context) (uint16, error) {
		calls.Add(1)
		return 25, nil
	})
	if err != nil || !reused2 || calls.Load() != 1 {
		t.Fatalf("second group re-probed freshly completed node after queue wait: err=%v reused=%v calls=%d", err, reused2, calls.Load())
	}

	// 2. Background urgency + anti-starvation burst cap + BackgroundProbeOrder.
	releases2 := make([]func(), 0, 3)
	for range 3 {
		r, err := acquire(context.Background(), 2)
		if err != nil {
			t.Fatal(err)
		}
		releases2 = append(releases2, r)
	}
	orderCh := make(chan string, 8)
	queued := 0
	enqueueBg := func(name, owner string, iv time.Duration, active bool) {
		cond := Condition(t.Name()+"-"+name, "http://prio.invalid", "")
		queued++
		want := queued
		go func() {
			ctx := WithProbeOptions(context.Background(), ProbeOptions{Interval: iv, Owner: owner, ActiveGroup: active})
			_, _ = Probe(ctx, name, cond, func(context.Context) (uint16, error) {
				orderCh <- name
				return 10, nil
			})
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			admission.Lock()
			n := len(admission.queues[2])
			admission.Unlock()
			if n >= want {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %d background probes queued (got %d)", want, n)
			}
			time.Sleep(time.Millisecond)
		}
	}
	enqueueBg("bulk-1", "all-auto", 5*time.Minute, false)
	enqueueBg("bulk-2", "all-auto", 5*time.Minute, false)
	for i := 1; i <= 5; i++ {
		enqueueBg("active-"+string(rune('0'+i)), "hk-lb", time.Minute, true)
	}
	// Release 1 slot at a time so pop order is deterministic under concurrency.
	got := make([]string, 0, 7)
	releases2[0]()
	for range 7 {
		got = append(got, <-orderCh)
	}
	releases2[1]()
	releases2[2]()
	// Verify all 4 initial urgent probes run before bulk-1, then burst cap serves bulk-1 before active-5.
	if got[0] != "active-1" || got[1] != "active-2" || got[2] != "active-3" || got[3] != "active-4" || got[4] != "bulk-1" || got[5] != "active-5" {
		t.Fatalf("unexpected mihomo background priority/anti-starvation order: %v", got)
	}

	// 3. BackgroundProbeOrder ranks active < measured < healthy < untested < download-failed / probe-failed.
	now := time.Now()
	Bandwidth.Replace(map[string]BandwidthSample{
		t.Name() + "-measured": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	Bandwidth.SetFailed(map[string]BandwidthSample{
		t.Name() + "-bw-failed":        {At: now.UnixMilli(), PeriodMs: 7200000},
		t.Name() + "-bw-failed-active": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	Bandwidth.Reserve(t.Name()+"-bw-failed-active", []string{"grp"})
	defer Bandwidth.Release(t.Name()+"-bw-failed-active", []string{"grp"})
	defer Bandwidth.SetFailed(nil)
	SetGroupInspector(func(identity any, c ProbeCondition) (bool, bool) {
		return true, identity == "in-use-id"
	})
	cHealthy := Condition(t.Name()+"-healthy", "http://ord.invalid", "")
	_, _ = Probe(context.Background(), "healthy-id", cHealthy, func(context.Context) (uint16, error) { return 20, nil })
	cFailed := Condition(t.Name()+"-failed", "http://ord.invalid", "")
	_, _ = Probe(context.Background(), "failed-id", cFailed, func(context.Context) (uint16, error) { return 0, errors.New("down") })

	oActive := BackgroundProbeOrder("in-use-id", Condition(t.Name()+"-active", "http://ord.invalid", ""), now)
	oActiveBWFail := BackgroundProbeOrder("act-bwf-id", Condition(t.Name()+"-bw-failed-active", "http://ord.invalid", ""), now)
	oMeasured := BackgroundProbeOrder("meas-id", Condition(t.Name()+"-measured", "http://ord.invalid", ""), now)
	oHealthy := BackgroundProbeOrder("healthy-id", cHealthy, now)
	oUntested := BackgroundProbeOrder("untested-id", Condition(t.Name()+"-untested", "http://ord.invalid", ""), now)
	oBWFailed := BackgroundProbeOrder("bw-failed-id", Condition(t.Name()+"-bw-failed", "http://ord.invalid", ""), now)
	oFailed := BackgroundProbeOrder("failed-id", cFailed, now)
	if !(oActive == 0 && oActiveBWFail == 0 && oMeasured == 1 && oHealthy == 2 && oUntested == 3 && oBWFailed == 4 && oFailed == 4) {
		t.Fatalf("BackgroundProbeOrder mismatch: active=%d activeBWF=%d measured=%d healthy=%d untested=%d bwFailed=%d failed=%d",
			oActive, oActiveBWFail, oMeasured, oHealthy, oUntested, oBWFailed, oFailed)
	}

	// 3b. ReconcileBackgroundQueue promotes queued measured node ahead of queued download-failed node.
	releases3 := make([]func(), 0, 3)
	for range 3 {
		r, err := acquire(context.Background(), 2)
		if err != nil {
			t.Fatal(err)
		}
		releases3 = append(releases3, r)
	}
	recCh := make(chan string, 2)
	recQueued := 0
	var recWG sync.WaitGroup
	enqueueRec := func(name string) {
		cond := Condition(t.Name()+"-rec-"+name, "http://rec.invalid", "")
		recQueued++
		want := recQueued
		recWG.Add(1)
		go func() {
			defer recWG.Done()
			ctx := WithProbeOptions(context.Background(), ProbeOptions{Interval: time.Minute, Owner: "hk-lb"})
			_, _ = Probe(ctx, name, cond, func(context.Context) (uint16, error) {
				recCh <- name
				return 10, nil
			})
		}()
		deadline := time.Now().Add(2 * time.Second)
		for {
			admission.Lock()
			n := len(admission.queues[2])
			admission.Unlock()
			if n >= want {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %d queued reconcile probes (got %d)", want, n)
			}
			time.Sleep(time.Millisecond)
		}
	}
	enqueueRec("nice-failed")
	enqueueRec("hk-fast")
	Bandwidth.Replace(map[string]BandwidthSample{
		t.Name() + "-rec-hk-fast": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	Bandwidth.SetFailed(map[string]BandwidthSample{
		t.Name() + "-rec-nice-failed": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	ReconcileBackgroundQueue(time.Now())
	releases3[0]()
	firstRec := <-recCh
	secondRec := <-recCh
	releases3[1]()
	releases3[2]()
	recWG.Wait()
	if firstRec != "hk-fast" || secondRec != "nice-failed" {
		t.Fatalf("ReconcileBackgroundQueue failed to promote measured node ahead of failed node: got [%s, %s]", firstRec, secondRec)
	}

	// 4. Dynamic freshWindow math matches sing-box identically.
	if w := computeFreshWindow(60*time.Second, 20, 20, 4, 250*time.Millisecond, 5*time.Second, 0); w != 120*time.Second {
		t.Fatalf("small pool freshWindow = %v, want 120s", w)
	}
	if w := computeFreshWindow(60*time.Second, 426, 96, 4, 250*time.Millisecond, 5*time.Second, 0); w < 300*time.Second || w > 10*time.Minute {
		t.Fatalf("426-node freshWindow = %v, want between 300s and 10m", w)
	}
	if w := computeFreshWindow(60*time.Second, 2000, 96, 4, 250*time.Millisecond, 5*time.Second, 0); w != 10*time.Minute {
		t.Fatalf("huge pool freshWindow = %v, want 10m cap", w)
	}
}

func TestEffectiveFreshWindowCacheAndConfirmedFailureVersion(t *testing.T) {
	Reset(nil)
	prevSpacing := ProbeSpacing
	ProbeSpacing = 0
	SetGroupInspector(func(any, ProbeCondition) (bool, bool) { return true, false })
	defer func() {
		SetGroupInspector(nil)
		ProbeSpacing = prevSpacing
		Reset(nil)
	}()

	// 1. EffectiveFreshWindow populates atomic cache and reuses it within TTL.
	w1 := EffectiveFreshWindow(60*time.Second, 10)
	c1 := freshWindowCache.Load()
	if c1 == nil || w1 != 120*time.Second {
		t.Fatalf("unexpected initial freshWindow=%v cache=%v", w1, c1)
	}
	w2 := EffectiveFreshWindow(60*time.Second, 10)
	c2 := freshWindowCache.Load()
	if c2 != c1 || w2 != w1 {
		t.Fatalf("expected atomic cache hit with identical entry pointer: w1=%v w2=%v", w1, w2)
	}
	// Changing ProbeSpacing takes effect immediately even on cached activeCount.
	ProbeSpacing = 250 * time.Millisecond
	if wLarge := EffectiveFreshWindow(60*time.Second, 400); wLarge <= 120*time.Second {
		t.Fatalf("expected dynamic freshWindow for 400 minMembers, got %v", wLarge)
	}
	ProbeSpacing = 0

	// New probe invalidates cache epoch so activeCount updates immediately.
	epochBefore := freshWindowEpoch.Load()
	cFail := Condition(t.Name()+"-fail", "http://ver.invalid", "")
	v0 := ConfirmedFailureVersion()
	if HasConfirmedFailures() {
		t.Fatal("expected no confirmed failures after Reset")
	}
	_, _ = Probe(context.Background(), "node-fail", cFail, func(context.Context) (uint16, error) {
		return 0, errors.New("down")
	})
	if freshWindowEpoch.Load() == epochBefore {
		t.Fatal("new probe entry did not invalidate freshWindowCache epoch")
	}
	v1 := ConfirmedFailureVersion()
	if !HasConfirmedFailures() || v1 <= v0 {
		t.Fatalf("expected confirmed failure version bump: has=%v v0=%d v1=%d", HasConfirmedFailures(), v0, v1)
	}

	// Steady-state repeated failure on already confirmed-failed node must NOT bump version.
	_, _ = Probe(WithProbeOptions(context.Background(), ProbeOptions{Force: true}), "node-fail", cFail, func(context.Context) (uint16, error) {
		return 0, errors.New("still down")
	})
	if v2 := ConfirmedFailureVersion(); v2 != v1 {
		t.Fatalf("steady-state repeated confirmed failure bumped version: %d -> %d", v1, v2)
	}

	// Newly healthy replacement node while confirmed failure exists bumps version once,
	// and subsequent steady-state healthy probes do NOT bump version.
	cGood := Condition(t.Name()+"-good", "http://ver.invalid", "")
	_, err := Probe(context.Background(), "node-good", cGood, func(context.Context) (uint16, error) { return 20, nil })
	if err != nil {
		t.Fatal(err)
	}
	v3 := ConfirmedFailureVersion()
	if v3 <= v1 {
		t.Fatalf("expected newly healthy replacement to bump version while failure exists: v1=%d v3=%d", v1, v3)
	}
	_, err = Probe(WithProbeOptions(context.Background(), ProbeOptions{Force: true}), "node-good", cGood, func(context.Context) (uint16, error) { return 22, nil })
	if err != nil {
		t.Fatal(err)
	}
	if v4 := ConfirmedFailureVersion(); v4 != v3 {
		t.Fatalf("steady-state healthy probe bumped version: %d -> %d", v3, v4)
	}

	// Recovering the failed node clears HasConfirmedFailures().
	_, err = Probe(WithProbeOptions(context.Background(), ProbeOptions{Force: true}), "node-fail", cFail, func(context.Context) (uint16, error) { return 25, nil })
	if err != nil {
		t.Fatal(err)
	}
	if HasConfirmedFailures() {
		t.Fatal("expected HasConfirmedFailures=false after failed node recovered")
	}
}

// Observe when a caller enters its wait without sleeping or changing probe state.
type probeWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *probeWaitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestProbeRecoveryRejectsPreFailureFlightAndCoalesces(t *testing.T) {
	Reset(nil)
	SetGroupInspector(func(any, ProbeCondition) (bool, bool) { return true, false })
	defer func() { Reset(nil); SetGroupInspector(nil) }()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	c := Condition(t.Name(), "http://probe.invalid", "")
	ready, release := make(chan struct{}), make(chan struct{})
	first := make(chan uint16, 1)
	go func() {
		delay, _ := Probe(ctx, "node", c, func(ctx context.Context) (uint16, error) {
			close(ready)
			select {
			case <-release:
				return 21, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		first <- delay
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("probe did not start")
	}
	failed := time.Now()
	opt := ProbeOptions{After: failed, Force: true, Priority: "critical", Interval: time.Hour}
	freshError := errors.New("still failing")
	var calls atomic.Int32
	fresh := func(context.Context) (uint16, error) { calls.Add(1); return 0, freshError }
	const count = 12
	type outcome struct {
		delay  uint16
		err    error
		reused bool
	}
	results := make(chan outcome, count)
	for range count {
		waiter := &probeWaitingContext{Context: WithProbeOptions(ctx, opt), waiting: make(chan struct{})}
		go func() {
			d, err, reused := ProbeDetailed(waiter, "node", c, fresh)
			results <- outcome{d, err, reused}
		}()
		select {
		case <-waiter.waiting:
		case <-ctx.Done():
			t.Fatal("caller did not wait")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("overlapping recheck ran before the old flight finished")
	}
	close(release)
	if d := <-first; d != 21 {
		t.Fatalf("original caller got %d", d)
	}
	owners := 0
	for range count {
		got := <-results
		if got.delay != 0 || !errors.Is(got.err, freshError) {
			t.Fatalf("recheck got stale success %+v", got)
		}
		if !got.reused {
			owners++
		}
	}
	r := Result(c)
	if calls.Load() != 1 || owners != 1 || !r.StartedAt.After(failed) || r.Time.Before(r.StartedAt) {
		t.Fatalf("runs=%d owners=%d observed=%+v", calls.Load(), owners, r)
	}
	if _, err, reused := ProbeDetailed(WithProbeOptions(ctx, opt), "node", c, fresh); !reused || !errors.Is(err, freshError) || calls.Load() != 1 {
		t.Fatal("fresh failure was not shared with a concurrent recovery")
	}
	// A later dial failure must not use the same result again, even in the
	// presence of a long interval and an earlier completion-time threshold.
	opt.After = r.Time
	opt.Force = false
	opt.Since = r.Time.UnixMilli() - 1
	d, err, reused := ProbeDetailed(WithProbeOptions(ctx, opt), "node", c, func(context.Context) (uint16, error) { return 42, nil })
	if err != nil || d != 42 || reused || !Result(c).StartedAt.After(r.Time) {
		t.Fatal("second failure reused older evidence")
	}
}

func TestProbeRecoveryCancelAndReset(t *testing.T) {
	Reset(nil)
	defer Reset(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := Condition(t.Name(), "http://probe.invalid", "")
	ready, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = Probe(ctx, "old", c, func(ctx context.Context) (uint16, error) {
			close(ready)
			select {
			case <-release:
				return 34, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("probe did not start")
	}
	opt := ProbeOptions{After: time.Now(), Priority: "critical", Force: true}
	var unexpected atomic.Int32
	wait := func(parent context.Context) <-chan error {
		w := &probeWaitingContext{Context: WithProbeOptions(parent, opt), waiting: make(chan struct{})}
		done := make(chan error, 1)
		go func() {
			_, err := Probe(w, "old", c, func(context.Context) (uint16, error) { unexpected.Add(1); return 11, nil })
			done <- err
		}()
		select {
		case <-w.waiting:
		case <-ctx.Done():
			t.Fatal("recovery did not wait")
		}
		return done
	}
	short, stop := context.WithCancel(ctx)
	done := wait(short)
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller got %v", err)
	}
	done = wait(ctx)
	Reset(nil)
	if _, err := Probe(ctx, "new", c, func(context.Context) (uint16, error) { return 78, nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-finished
	if err := <-done; !errors.Is(err, context.Canceled) || unexpected.Load() != 0 || Result(c).Delay != 78 {
		t.Fatalf("stale retry overwrote replacement: err=%v runs=%d result=%+v", err, unexpected.Load(), Result(c))
	}
}

func TestProbeRecoveryMonotonicBarrier(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	opt := ProbeOptions{Force: true, After: at.Add(200 * time.Microsecond)}
	r := ProbeResult{Time: at.Add(800 * time.Microsecond), Delay: 10}
	for _, start := range []time.Time{{}, at, opt.After} {
		r.StartedAt = start
		if r.reusable(opt) {
			t.Fatal("accepted missing, earlier or equal start")
		}
	}
	r.StartedAt = at.Add(201 * time.Microsecond)
	if !r.reusable(opt) {
		t.Fatal("same-millisecond recovery was discarded")
	}
}

type identityProbeLeaf struct {
	C.Proxy
	tag string
}

func (p *identityProbeLeaf) Name() string { return p.tag }

func TestProbeSameNameIdentityAndBufferReuse(t *testing.T) {
	Reset(nil)
	defer Reset(nil)
	c := Condition(t.Name(), "http://probe.invalid", "*")
	a, b := &identityProbeLeaf{tag: c.Tag}, &identityProbeLeaf{tag: c.Tag}
	if _, err := Probe(context.Background(), a, c, func(context.Context) (uint16, error) { return 23, nil }); err != nil {
		t.Fatal(err)
	}
	got := SnapshotCandidates([]C.Proxy{a, b, nil}, c.URL, "*")
	if got[0].Result.Delay != 23 || !got[1].Result.Time.IsZero() || !ResultFor(b, c).Time.IsZero() || HoldCurrentFor(b, c) {
		t.Fatalf("identity mixup %+v", got)
	}
	now := time.Now()
	if len(SnapshotProxyQualities([]C.Proxy{b}, c.URL, "*", now, time.Hour)) != 0 {
		t.Fatal("replacement borrowed old quality")
	}
	if q := SnapshotProxyQualities([]C.Proxy{a}, c.URL, "*", now, time.Hour)[c.Tag]; q.Delay != 23 {
		t.Fatalf("wrong current quality %+v", q)
	}
	scratch := map[string]ProbeQuality{"stale": {Delay: 50}}
	qs := SnapshotProxyQualitiesInto(scratch, []C.Proxy{a, nil}, c.URL, "*", now, time.Hour)
	if len(qs) != 1 || scratch[c.Tag].Delay != 23 {
		t.Fatalf("quality map was not cleared and reused: %+v", scratch)
	}
	qs = SnapshotProxyQualitiesInto(scratch, []C.Proxy{b}, c.URL, "*", now, time.Hour)
	if len(qs) > 0 || len(scratch) > 0 {
		t.Fatal("replacement retained old data in scratch map")
	}
	got[2].Result.Err = context.Canceled
	next := SnapshotCandidatesInto(got[:0], []C.Proxy{b}, c.URL, "*")
	if len(next) != 1 || &next[0] != &got[0] {
		t.Fatal("failed to reuse snapshot buffer")
	}
	for _, v := range got {
		if v != (CandidateProbeState{}) {
			t.Fatalf("snapshot retained stale values %+v", v)
		}
	}
}

func TestProbeSummaryWindowAndClockCorrection(t *testing.T) {
	var e probeEntry
	start := time.Unix(1_700_000_000, 0)
	for i, delay := range []uint16{100, 0, 0, 20, 15, 50} {
		r := ProbeResult{Time: start.Add(time.Duration(i) * time.Minute), Delay: delay}
		e.quality.record(e.result, r)
		e.result = r
		e.refreshSummary(r.Time)
	}
	for _, offset := range []time.Duration{6 * time.Minute, 24*time.Hour - time.Millisecond, 24 * time.Hour, 24*time.Hour + time.Minute, 25 * time.Hour, 3 * time.Minute, 4 * time.Minute, 6 * time.Minute} {
		now := start.Add(offset)
		want := e.quality.summarize(now)
		if got := e.qualityAt(now); got != want {
			t.Fatalf("at %v cached=%+v raw=%+v", offset, got, want)
		}
	}
}

func BenchmarkProbeHealthyQualities85(b *testing.B) {
	now := time.Now()
	tags := make([]string, 85)
	proxies := make([]C.Proxy, len(tags))
	state.Lock()
	for i := range tags {
		tags[i] = fmt.Sprintf("node-%d", i)
		proxies[i] = &identityProbeLeaf{tag: tags[i]}
		e := &probeEntry{identity: proxies[i]}
		for j := range 10 {
			r := ProbeResult{Time: now.Add(-time.Duration(10-j) * time.Minute), Delay: uint16(100 + i + j)}
			e.quality.record(e.result, r)
			e.result = r
		}
		e.refreshSummary(now)
		state.entries[Condition(tags[i], "url", "")] = e
	}
	state.Unlock()
	b.Cleanup(func() { Reset(nil) })
	b.Run("allocate", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if len(SnapshotHealthyQualities(tags, "url", "", now, 2*time.Minute)) != len(tags) {
				b.Fatal("missing qualities")
			}
		}
	})
	b.Run("reuse", func(b *testing.B) {
		scratch := make(map[string]ProbeQuality, len(tags))
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if len(SnapshotProxyQualitiesInto(scratch, proxies, "url", "", now, 2*time.Minute)) != len(tags) {
				b.Fatal("missing proxy qualities")
			}
		}
	})
}

func TestProbeRejectsLateOldGroupAfterReset(t *testing.T) {
	Reset(nil)
	defer Reset(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c := Condition(t.Name(), "http://probe.invalid", "")
	old, current := &identityProbeLeaf{tag: c.Tag}, &identityProbeLeaf{tag: c.Tag}
	Reset(map[string]C.Proxy{c.Tag: current})
	if _, err := Probe(ctx, current, c, func(context.Context) (uint16, error) { return 18, nil }); err != nil {
		t.Fatal(err)
	}

	// All background slots are busy. A retired group's critical recovery
	// could otherwise evict the current entry and cancel its queued refresh.
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for range 3 {
		release, err := acquire(ctx, ProbePriorityBackground)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	queued := &probeWaitingContext{Context: WithProbeOptions(ctx, ProbeOptions{Force: true}), waiting: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := Probe(queued, current, c, func(context.Context) (uint16, error) { return 37, nil })
		done <- err
	}()
	select {
	case <-queued.waiting:
	case <-ctx.Done():
		t.Fatal("refresh did not queue")
	}
	var staleCalls atomic.Int32
	retry := WithProbeOptions(ctx, ProbeOptions{Priority: "critical", Force: true, After: time.Now()})
	for _, cond := range []ProbeCondition{c, Condition(c.Tag, "http://other.invalid", "204")} {
		_, err, reused := ProbeDetailed(retry, old, cond, func(context.Context) (uint16, error) { staleCalls.Add(1); return 99, nil })
		if !errors.Is(err, context.Canceled) || reused || staleCalls.Load() != 0 || ResultFor(current, c).Delay != 18 {
			t.Fatalf("retired proxy accepted: err=%v reused=%v calls=%d current=%+v", err, reused, staleCalls.Load(), ResultFor(current, c))
		}
	}
	for _, release := range releases {
		release()
	}
	releases = nil
	if err := <-done; err != nil || ResultFor(current, c).Delay != 37 {
		t.Fatalf("current refresh lost: %v", err)
	}

	// Provider members outside the static config map can still be replaced.
	dynamic := Condition(c.Tag+"-provider", c.URL, "")
	for _, delay := range []uint16{14, 24} {
		proxy := &identityProbeLeaf{tag: dynamic.Tag}
		got, err := Probe(ctx, proxy, dynamic, func(context.Context) (uint16, error) { return delay, nil })
		if err != nil || got != delay {
			t.Fatalf("provider replacement rejected: delay=%d err=%v", got, err)
		}
	}
	Reset(map[string]C.Proxy{c.Tag: old})
	if _, err := Probe(ctx, old, c, func(context.Context) (uint16, error) { return 31, nil }); err != nil || ResultFor(old, c).Delay != 31 {
		t.Fatalf("next config did not supersede the registry: %v", err)
	}
}
