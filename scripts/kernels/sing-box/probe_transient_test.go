package urltest

import (
	"context"
	"fmt"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestOpenBoxProbeTransientBudgetCancellationAndHistory(t *testing.T) {
	oldLimit, oldSpacing := ProbeConcurrency, ProbeSpacing
	ProbeConcurrency, ProbeSpacing = 1, time.Millisecond
	defer func() { ProbeConcurrency, ProbeSpacing = oldLimit, oldSpacing }()
	s := NewHistoryStorage()
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	done := make(chan ProbeResult, 1)
	go func() {
		done <- s.ProbeTransient(ctx, "target", func(ctx context.Context) (uint16, error) { close(started); <-ctx.Done(); return 0, ctx.Err() })
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	queuedCtx, queuedCancel := context.WithCancel(context.Background())
	queuedDone := make(chan ProbeResult, 1)
	var ran atomic.Bool
	go func() {
		queuedDone <- s.ProbeTransient(queuedCtx, "other", func(context.Context) (uint16, error) { ran.Store(true); return 12, nil })
	}()
	queuedCancel()
	select {
	case <-queuedDone:
	case <-time.After(time.Second):
		t.Fatal("canceled waiter retained slot")
	}
	if ran.Load() {
		t.Fatal("canceled probe performed I/O")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("running probe not canceled")
	}
	if q := s.ProbeQueue(); q.Running != 0 || q.Background != 0 {
		t.Fatal("probe budget leak", q)
	}
	result := s.ProbeTransient(context.Background(), "target", func(context.Context) (uint16, error) { return 12, nil })
	if result.Err != nil || result.Delay != 12 || result.Time.IsZero() {
		t.Fatal(result)
	}
	if len(s.probes) != 0 || len(s.delayHistory) != 0 {
		t.Fatal("reachability polluted normal probe history")
	}
	s.Close()
	s.ProbeTransient(context.Background(), "target", func(context.Context) (uint16, error) { t.Fatal("closed history started a probe"); return 0, nil })
}

func TestOpenBoxProbeLocalPressureKeepsPassAndQuality(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewHistoryStorage()
		defer h.Close()
		h.Bandwidth().Enable()
		const tag, link = "node", "http://test"
		check := func(err error, force bool) ProbeResult {
			return h.Probe(context.Background(), tag, link, time.Hour, force, func(context.Context) (uint16, error) {
				if err != nil {
					return 0, fmt.Errorf("socket: %w", err)
				}
				return 42, nil
			})
		}
		check(nil, true)
		pass := h.LoadProbeHistory(tag, link)
		if pass == nil {
			t.Fatal("missing initial success")
		}
		for _, err := range []error{syscall.EMFILE, syscall.ENFILE, syscall.EADDRNOTAVAIL, syscall.ENOBUFS, syscall.ENOMEM} {
			r := check(err, true)
			if !IsLocalResourceError(r.Err) || r.Reused || h.LoadProbeHistory(tag, link) != pass {
				t.Fatalf("local failure altered health: %+v", r)
			}
		}
		if q := h.LoadProbeQuality(tag, link, time.Now()); q.Delay != 42 || q.HasAvailability {
			t.Fatalf("local failures counted as quality losses: %+v", q)
		}
		time.Sleep(6 * time.Second)
		if r := check(nil, false); r.Err != nil || r.Reused {
			t.Fatalf("resource failure blocked next probe: %+v", r)
		}
		active := &fakeGroup{selected: []string{tag}}
		remove := h.RegisterGroup(active)
		pass = h.LoadProbeHistory(tag, link)
		if !h.Failed(tag, link, func(context.Context) (uint16, error) { return 0, syscall.EMFILE }) {
			t.Fatal("no confirmation")
		}
		time.Sleep(ConfirmDelay + time.Second)
		synctest.Wait()
		if h.LoadProbeHistory(tag, link) != pass || active.reselects.Load() != 0 {
			t.Fatal("local confirmation error retired active pass")
		}
		remove()
		check(syscall.ECONNREFUSED, true)
		if h.LoadProbeHistory(tag, link) != nil {
			t.Fatal("remote refusal ignored")
		}
	})
}
