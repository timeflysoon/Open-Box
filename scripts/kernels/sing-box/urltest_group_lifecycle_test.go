package group

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/sing-box/common/interrupt"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/pause"
)

// Startup checks run before Touch creates a ticker. Retiring such a group must
// still stop its batch; Close cannot return early just because it was idle.
func TestOpenBoxURLTestClosedIdleStopsBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &URLTestGroup{ctx: ctx, cancel: cancel, close: make(chan struct{})}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.close:
	default:
		t.Fatal("idle group's close notification was not delivered")
	}
	if result, err := g.urlTest(context.Background(), false, 0); !errors.Is(err, context.Canceled) || len(result) != 0 {
		t.Fatal("retired group accepted a new round", result, err)
	}
	// No manager or history is installed: a retired worker must return before
	// looking up a node or submitting another shared probe.
	b := &urlTestBatch{ctx: context.WithValue(context.Background(), probeGroupLifetimeKey{}, ctx)}
	b.probe(nil, "http://test/", g.expected, 0, false)
}

func newTestLifecycleURLTestGroup(history *urltest.HistoryStorage) *URLTestGroup {
	ctx := pause.WithDefaultManager(context.Background())
	ctx, cancel := context.WithCancel(ctx)
	return &URLTestGroup{
		ctx:            ctx,
		cancel:         cancel,
		history:        history,
		pause:          service.FromContext[pause.Manager](ctx),
		interval:       time.Hour,
		idleTimeout:    time.Hour,
		close:          make(chan struct{}),
		interruptGroup: interrupt.NewGroup(),
	}
}

// P2-9: Hot-replacing URLTest groups across 20 cycles must unregister retired
// keepAliveHooks from HistoryStorage so SetRouterKeepAlive(true) never retains
// or wakes retired URLTestGroup object graphs.
func TestOpenBoxURLTestClosedKeepAliveUnregister(t *testing.T) {
	history := urltest.NewHistoryStorage()
	defer history.Close()

	retired := make([]*URLTestGroup, 0, 20)
	var active *URLTestGroup
	for i := 0; i < 20; i++ {
		next := newTestLifecycleURLTestGroup(history)
		next.PostStart()
		if active != nil {
			if err := active.Close(); err != nil {
				t.Fatalf("cycle %d close failed: %v", i, err)
			}
			retired = append(retired, active)
		}
		active = next
		if got := history.KeepAliveHookCount(); got != 1 {
			t.Fatalf("cycle %d: expected 1 active keepAliveHook, got %d", i, got)
		}
	}

	history.SetRouterKeepAlive(true)
	for i, old := range retired {
		old.access.Lock()
		hasTicker := old.ticker != nil
		old.access.Unlock()
		if hasTicker {
			t.Fatalf("retired group %d was woken by SetRouterKeepAlive(true)", i)
		}
	}
	active.access.Lock()
	activeHasTicker := active.ticker != nil
	active.access.Unlock()
	if !activeHasTicker {
		t.Fatal("active group did not start ticker on SetRouterKeepAlive(true)")
	}

	if err := active.Close(); err != nil {
		t.Fatal(err)
	}
	if got := history.KeepAliveHookCount(); got != 0 {
		t.Fatalf("expected 0 keepAliveHooks after final Close, got %d", got)
	}

	// Concurrent PostStart + Close must never leak a late-registered hook.
	history.SetRouterKeepAlive(false)
	for round := 0; round < 20; round++ {
		g := newTestLifecycleURLTestGroup(history)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			g.PostStart()
		}()
		go func() {
			defer wg.Done()
			_ = g.Close()
		}()
		wg.Wait()
		_ = g.Close()
		if got := history.KeepAliveHookCount(); got != 0 {
			t.Fatalf("concurrent round %d leaked %d keepAliveHooks", round, got)
		}
	}
}
