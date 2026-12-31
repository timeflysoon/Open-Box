package route

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/log"
	R "github.com/sagernet/sing-box/route/rule"
)

type openboxTrackedSniffRule struct {
	adapter.Rule
	closed atomic.Int32
}

func (s *openboxTrackedSniffRule) Match(*adapter.InboundContext) bool { return true }
func (s *openboxTrackedSniffRule) String() string                     { return "sniff" }
func (s *openboxTrackedSniffRule) Action() adapter.RuleAction {
	return &R.RuleActionSniff{Timeout: 10 * time.Second}
}
func (s *openboxTrackedSniffRule) Close() error { s.closed.Add(1); return nil }

type openboxSniffConn struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *openboxSniffConn) Read(p []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Read(p)
}

func TestOpenBoxHotRuntimeReloadDuringSniff(t *testing.T) {
	ctx := context.Background()
	old := new(openboxTrackedSniffRule)
	r := &Router{ctx: ctx, logger: log.NewNOPFactory().NewLogger("test"), rules: []adapter.Rule{old}}
	commit, discard, err := r.OpenboxPrepareRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer discard()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &openboxSniffConn{Conn: a, started: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, _, _, _, err := r.matchRule(ctx, &adapter.InboundContext{Network: "tcp", Domain: "blocked.test"}, c, nil)
		done <- err
	}()
	select {
	case <-c.started:
	case <-time.After(2 * time.Second):
		t.Fatal("sniff did not start")
	}
	published := make(chan struct{})
	go func() { commit(); close(published) }()
	select {
	case <-published:
	case <-time.After(2 * time.Second):
		t.Fatal("rule publication blocked on sniff I/O")
	}
	if len(r.Rules()) != 0 || old.closed.Load() != 0 {
		t.Fatal("new readers must see new rules while the active sniffer still owns the old rules")
	}
	if _, _, _, _, err := r.matchRule(ctx, &adapter.InboundContext{Network: "tcp", Domain: "new.test"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = b.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if old.closed.Load() != 1 {
		t.Fatal("last reader did not retire the old generation exactly once")
	}
	_ = r.openboxCloseRules()
}

func TestOpenBoxHotRuntimeRouteReaders(t *testing.T) {
	old := new(openboxTrackedSniffRule)
	r := &Router{rules: []adapter.Rule{old}}
	_, release := r.OpenboxReadRules()
	defer release()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, done := r.OpenboxReadRules()
				_ = r.Rules()
				done()
			}
		}()
	}
	for i := 0; i < 100; i++ {
		commit, discard, err := r.OpenboxPrepareRules(nil)
		if err != nil {
			t.Fatal(err)
		}
		commit()
		discard()
	}
	wg.Wait()
	if old.closed.Load() != 0 {
		t.Fatal("retired a generation during inspection")
	}
	release()
	release()
	_ = r.openboxCloseRules()
	_ = r.openboxCloseRules()
	if old.closed.Load() != 1 {
		t.Fatal("old generation not closed exactly once")
	}
	rules, done := r.OpenboxReadRules()
	defer done()
	if len(rules) > 0 {
		t.Fatal("rules visible after shutdown")
	}
}
