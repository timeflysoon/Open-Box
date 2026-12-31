package dns

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mDNS "github.com/miekg/dns"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/service"
)

type openboxRuntimeTestRouter struct{ adapter.Router }

type openboxCountDNSClose struct {
	adapter.DNSRule
	closed atomic.Int32
}

func (r *openboxCountDNSClose) Close() error { r.closed.Add(1); return nil }

func openboxRuntimeTestDNS(t *testing.T, rule adapter.DNSRule) *Router {
	r := raceTestRouter(t, &fakeDNSTransport{tag: "final"})
	r.ctx = service.ContextWith[adapter.Router](r.ctx, &openboxRuntimeTestRouter{})
	r.rules = []adapter.DNSRule{rule}
	return r
}

func TestOpenBoxHotRuntimeDNSLifetime(t *testing.T) {
	old := new(openboxCountDNSClose)
	r := openboxRuntimeTestDNS(t, old)
	state, release, err := r.openboxAcquireRules()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		commit, discard, err := r.OpenboxPrepareRules([]option.DNSRule{})
		if err != nil {
			t.Fatal(err)
		}
		if err = commit(); err != nil {
			t.Fatal(err)
		}
		discard()
	}
	if old.closed.Load() != 0 || !state.retired {
		t.Fatal("in-flight DNS generation was destroyed")
	}
	release()
	release()
	if old.closed.Load() != 1 {
		t.Fatalf("retired generation close count: %d", old.closed.Load())
	}
	_ = r.openboxCloseRules()
	_ = r.openboxCloseRules()
	if _, _, err := r.openboxAcquireRules(); err == nil {
		t.Fatal("closed DNS router accepted another query")
	}
}

func TestOpenBoxHotRuntimeDNSConcurrentReaders(t *testing.T) {
	old := new(openboxCountDNSClose)
	r := openboxRuntimeTestDNS(t, old)
	var readers sync.WaitGroup
	for i := 0; i < 8; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for n := 0; n < 100; n++ {
				_, release, err := r.openboxAcquireRules()
				if err != nil {
					t.Error(err)
					return
				}
				release()
			}
		}()
	}
	for i := 0; i < 100; i++ {
		commit, discard, err := r.OpenboxPrepareRules([]option.DNSRule{})
		if err != nil {
			t.Fatal(err)
		}
		if err = commit(); err != nil {
			t.Fatal(err)
		}
		discard()
	}
	readers.Wait()
	_ = r.openboxCloseRules()
	if old.closed.Load() != 1 {
		t.Fatalf("original generation leaked or closed twice: %d", old.closed.Load())
	}
}

type openboxBlockedDNS struct {
	fakeDNSTransport
	started chan struct{}
	finish  chan struct{}
}

func (d *openboxBlockedDNS) Exchange(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
	close(d.started)
	select {
	case <-d.finish:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return d.fakeDNSTransport.Exchange(ctx, message)
}

func (d *openboxBlockedDNS) ExchangeAsync(ctx context.Context, message *mDNS.Msg, callback func(*mDNS.Msg, error)) {
	go func() { callback(d.Exchange(ctx, message)) }()
}

func TestOpenBoxHotRuntimeDNSAsyncCallback(t *testing.T) {
	old := new(openboxCountDNSClose)
	r := openboxRuntimeTestDNS(t, old)
	transport := &openboxBlockedDNS{fakeDNSTransport: fakeDNSTransport{tag: "final"}, started: make(chan struct{}), finish: make(chan struct{})}
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	message := new(mDNS.Msg)
	message.SetQuestion("hot.example.", mDNS.TypeA)
	r.ExchangeAsync(ctx, message, adapter.DNSQueryOptions{Transport: transport}, func(_ *mDNS.Msg, err error) {
		if old.closed.Load() != 0 {
			t.Error("DNS generation was closed before its callback finished")
		}
		done <- err
	})
	select {
	case <-transport.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	commit, discard, err := r.OpenboxPrepareRules([]option.DNSRule{})
	if err != nil {
		t.Fatal(err)
	}
	defer discard()
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	if old.closed.Load() != 0 {
		t.Fatal("in-flight asynchronous DNS rules destroyed during reload")
	}
	close(transport.finish)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for old.closed.Load() == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if old.closed.Load() != 1 {
		t.Fatal("asynchronous DNS generation was not released exactly once")
	}
	_ = r.openboxCloseRules()
}

func TestOpenBoxHotRuntimeDNSAcquireAllowsConcurrentRLock(t *testing.T) {
	old := new(openboxCountDNSClose)
	r := openboxRuntimeTestDNS(t, old)

	// Warm initial generation so openboxRules is published.
	state0, release0, err := r.openboxAcquireRules()
	if err != nil {
		t.Fatal(err)
	}
	release0()

	// Hold rulesAccess.RLock() and verify openboxAcquireRules + release do NOT
	// require an exclusive write lock (would deadlock if Lock() were used).
	r.rulesAccess.RLock()
	done := make(chan error, 1)
	go func() {
		state, release, acquireErr := r.openboxAcquireRules()
		if acquireErr != nil {
			done <- acquireErr
			return
		}
		if state != state0 {
			release()
			done <- context.DeadlineExceeded
			return
		}
		release()
		done <- nil
	}()
	select {
	case err := <-done:
		r.rulesAccess.RUnlock()
		if err != nil {
			t.Fatalf("acquire under RLock failed: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		r.rulesAccess.RUnlock()
		t.Fatal("openboxAcquireRules deadlocked while RLock was held (still taking exclusive Lock?)")
	}

	_ = r.openboxCloseRules()
	if old.closed.Load() != 1 {
		t.Fatalf("generation close count = %d, want 1", old.closed.Load())
	}
}

func TestOpenBoxHotRuntimeUnchangedDNSPreservesGeneration(t *testing.T) {
	r := openboxRuntimeTestDNS(t, new(openboxCountDNSClose))
	r.rawRules = []option.DNSRule{}
	r.rules = nil
	state, release, err := r.openboxAcquireRules()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	defer r.openboxCloseRules()
	commit, discard, err := r.OpenboxPrepareRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer discard()
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	if state != r.openboxRules || state.retired {
		t.Fatal("route-only edit rotated DNS generation")
	}
	if err := commit(); err == nil {
		t.Fatal("duplicate commit accepted")
	}
	commit, discard, err = r.OpenboxPrepareRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	discard()
	if err := commit(); err == nil {
		t.Fatal("discarded update accepted")
	}
}

func TestOpenBoxHotRuntimeAnswerGenerationTracksPolicyFlip(t *testing.T) {
	r := openboxRuntimeTestDNS(t, new(openboxCountDNSClose))
	defer r.openboxCloseRules()
	message := new(mDNS.Msg)
	message.SetQuestion("hot.example.", mDNS.TypeA)
	q, _, err := r.prepareExchange(context.Background(), message)
	if err != nil || q == nil {
		t.Fatalf("prepare DNS: %v", err)
	}
	defer q.release()
	if !r.openboxCurrentAnswerGeneration(q.generation) {
		t.Fatal("fresh answer rejected")
	}
	stale := q.generation
	stale.epoch++
	if r.openboxCurrentAnswerGeneration(stale) {
		t.Fatal("reply crossed direct-answer reset")
	}
	stale = q.generation
	stale.rules = new(openboxDNSRules)
	if r.openboxCurrentAnswerGeneration(stale) {
		t.Fatal("reply from retired DNS rules")
	}
}
