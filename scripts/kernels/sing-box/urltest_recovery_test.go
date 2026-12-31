package group

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/sagernet/sing-box/adapter"
	O "github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/interrupt"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type recoveryLeaf struct {
	adapter.Outbound
	tag   string
	calls atomic.Int32
	dial  func(context.Context) (net.Conn, error)
}

func (o *recoveryLeaf) Tag() string       { return o.tag }
func (o *recoveryLeaf) Type() string      { return "shadowsocks" }
func (o *recoveryLeaf) Network() []string { return []string{N.NetworkTCP} }
func (o *recoveryLeaf) DialContext(ctx context.Context, _ string, _ M.Socksaddr) (net.Conn, error) {
	o.calls.Add(1)
	return o.dial(ctx)
}
func recoveryGroup(t testing.TB, leaves ...*recoveryLeaf) *URLTest {
	t.Helper()
	h := urltest.NewHistoryStorage()
	t.Cleanup(func() { h.Close() })
	m := &isolationManager{leaves: map[string]adapter.Outbound{}}
	g := &URLTestGroup{history: h, outbound: m, link: "http://probe.example/test", interval: time.Hour, interruptGroup: interrupt.NewGroup()}
	for _, o := range leaves {
		m.leaves[o.tag] = o
		g.outbounds = append(g.outbounds, o)
	}
	g.selectedOutboundTCP.Store(leaves[0])
	g.selectedOutboundUDP.Store(leaves[0])
	return &URLTest{Adapter: O.NewAdapter("urltest", "test", []string{N.NetworkTCP}, nil), group: g, logger: log.NewNOPFactory().NewLogger("test")}
}
func seedRecovery(g *URLTest, tag string, link string) {
	g.group.history.Probe(context.Background(), tag, link, time.Hour, true, func(context.Context) (uint16, error) { return 30, nil })
}
func downRecovery(context.Context) (net.Conn, error) { return nil, errors.New("connection refused") }

// The group checks candidate.Network() while scoring. Backup eligibility
// checks the actual leaf returned by the manager instead.
type recoveryScoreCounter struct {
	*recoveryLeaf
	checks int
}

func (o *recoveryScoreCounter) Network() []string {
	o.checks++
	return o.recoveryLeaf.Network()
}

func TestOpenBoxDialColdTargetSkipsQualityScoring(t *testing.T) {
	a := &recoveryLeaf{tag: "a", dial: func(context.Context) (net.Conn, error) {
		x, y := net.Pipe()
		go func() {
			defer y.Close()
			var data [1]byte
			if _, err := y.Read(data[:]); err == nil {
				_, _ = y.Write(data[:])
			}
		}()
		return x, nil
	}}
	b := &recoveryLeaf{tag: "b", dial: downRecovery}
	g := recoveryGroup(t, a, b)
	counter := &recoveryScoreCounter{recoveryLeaf: b}
	g.group.outbounds[1] = counter
	g.bandwidthEnabled, g.group.bandwidthEnabled = true, true
	g.group.history.Bandwidth().Enable()
	seedRecovery(g, "a", g.group.ProbeLink())
	seedRecovery(g, "b", g.group.ProbeLink())
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	g.business.starts = 15
	dst := M.ParseSocksaddr("first-visit.example:443")
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, a}}
	ctx := adapter.WithContext(context.Background(), &meta)
	key, _ := businessDestination(ctx, dst)
	dial := func() net.Conn {
		t.Helper()
		c, err := g.DialContextWithFallback(ctx, N.NetworkTCP, dst, a)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	c := dial()
	if counter.checks != 0 || g.business.starts != 16 || g.business.credits != 1 || len(g.business.targets) != 0 {
		t.Fatalf("cold dial checks=%d starts=%d credits=%d targets=%d", counter.checks, g.business.starts, g.business.credits, len(g.business.targets))
	}
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if _, err := c.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if state := g.business.targets[key]; state == nil || state.member(a) == nil {
		t.Fatal("missing first response for the new target")
	}
	dial().Close()
	if counter.checks == 0 || g.business.starts != 17 {
		t.Fatal("dial with live target history skipped scoring or lost attempt accounting")
	}
	counter.checks = 0
	g.business.targets[key].lastEvent = time.Now().Add(-g.business.retention)
	dial().Close()
	if counter.checks != 0 || g.business.starts != 18 {
		t.Fatal("expired target should use the baseline and still count one start")
	}
}

func BenchmarkOpenBoxDialColdTarget84(b *testing.B) {
	leaves := make([]*recoveryLeaf, 84)
	for i := range leaves {
		leaves[i] = &recoveryLeaf{tag: "leaf-" + time.Duration(i).String(), dial: func(context.Context) (net.Conn, error) {
			x, y := net.Pipe()
			y.Close()
			return x, nil
		}}
	}
	g := recoveryGroup(b, leaves...)
	g.bandwidthEnabled, g.group.bandwidthEnabled = true, true
	g.group.history.Bandwidth().Enable()
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	for _, leaf := range leaves {
		seedRecovery(g, leaf.tag, g.group.ProbeLink())
	}
	dst := M.ParseSocksaddr("first-visit.example:443")
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, leaves[0]}}
	ctx := adapter.WithContext(context.Background(), &meta)
	b.ReportAllocs()
	for b.Loop() {
		c, err := g.DialContextWithFallback(ctx, N.NetworkTCP, dst, leaves[0])
		if err != nil {
			b.Fatal(err)
		}
		c.Close()
	}
}

func TestOpenBoxDialFallbackOneRequest(t *testing.T) {
	a := &recoveryLeaf{tag: "a", dial: downRecovery}
	var held context.Context
	peer := make(chan net.Conn, 1)
	b := &recoveryLeaf{tag: "b", dial: func(ctx context.Context) (net.Conn, error) { held = ctx; x, y := net.Pipe(); peer <- y; return x, nil }}
	g := recoveryGroup(t, a, b)
	seedRecovery(g, "b", g.group.ProbeLink())
	metadata := adapter.InboundContext{OutboundChain: []adapter.Outbound{g, a}}
	ctx := adapter.WithContext(context.Background(), &metadata)
	old := dialFallbackTimeout
	dialFallbackTimeout = 60 * time.Millisecond
	t.Cleanup(func() { dialFallbackTimeout = old })
	conn, err := g.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddr("example.org:443"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	remote := <-peer
	defer remote.Close()
	result := make(chan string, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := io.ReadFull(remote, buf)
		if err != nil {
			result <- err.Error()
		} else {
			result <- string(buf)
		}
	}()
	time.Sleep(80 * time.Millisecond)
	if held.Err() != nil {
		t.Fatal("successful lazy connection was cancelled", held.Err())
	}
	if _, err = conn.Write([]byte("once")); err != nil {
		t.Fatal(err)
	}
	if got := <-result; got != "once" {
		t.Fatal(got)
	}
	if a.calls.Load() != 1 || b.calls.Load() != 1 || g.Selected(N.NetworkTCP) != a {
		t.Fatal("unbounded attempts or premature global switch")
	}
	if metadata.OutboundChain[len(metadata.OutboundChain)-1] != b {
		t.Fatal("connection reports the failed primary")
	}
	conn.Close() // twice must not detach nested registrations twice
}
func TestOpenBoxDialFallbackBounds(t *testing.T) {
	old := dialFallbackTimeout
	dialFallbackTimeout = 80 * time.Millisecond
	t.Cleanup(func() { dialFallbackTimeout = old })
	wait := func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
	a, b := &recoveryLeaf{tag: "a", dial: wait}, &recoveryLeaf{tag: "b", dial: wait}
	g := recoveryGroup(t, a, b)
	seedRecovery(g, "b", g.group.ProbeLink())
	start := time.Now()
	ctx := g.DialFallbackContext(context.Background())
	_, err := g.DialContextWithFallback(ctx, N.NetworkTCP, M.ParseSocksaddr("example.org:443"), a)
	if err == nil || time.Since(start) > 300*time.Millisecond || a.calls.Load() != 1 || b.calls.Load() != 1 {
		t.Fatal("attempt/deadline bound failed", err, a.calls.Load(), b.calls.Load())
	}
	_, _ = g.DialContextWithFallback(ctx, N.NetworkTCP, M.ParseSocksaddr("192.0.2.2:443"), a)
	if a.calls.Load() != 1 || b.calls.Load() != 1 {
		t.Fatal("address fallback multiplied retry budget")
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = g.DialContext(cancelCtx, N.NetworkTCP, M.ParseSocksaddr("example.org:443"))
	if a.calls.Load() != 1 {
		t.Fatal("cancelled caller dialled")
	}
}
func TestOpenBoxDialFallbackExactConditionAndSaturation(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a", dial: downRecovery}, &recoveryLeaf{tag: "b", dial: downRecovery}
	g := recoveryGroup(t, a, b)
	seedRecovery(g, "b", "http://other.example/test")
	_, _ = g.DialContext(context.Background(), N.NetworkTCP, M.ParseSocksaddr("example.org:443"))
	if b.calls.Load() != 0 {
		t.Fatal("different test URL proved backup eligibility")
	}
	seedRecovery(g, "b", g.group.ProbeLink())
	for i := 0; i < cap(fallbackDialSlots); i++ {
		fallbackDialSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(fallbackDialSlots); i++ {
			<-fallbackDialSlots
		}
	}()
	_, _ = g.DialContext(context.Background(), N.NetworkTCP, M.ParseSocksaddr("example.org:443"))
	if b.calls.Load() != 0 {
		t.Fatal("fallback exceeded its own concurrency cap")
	}
}
func TestOpenBoxDialMissingHistoryReselect(t *testing.T) {
	old := urltest.ConfirmDelay
	urltest.ConfirmDelay = 25 * time.Millisecond
	t.Cleanup(func() { urltest.ConfirmDelay = old })
	a, b := &recoveryLeaf{tag: "a", dial: downRecovery}, &recoveryLeaf{tag: "b", dial: downRecovery}
	g := recoveryGroup(t, a, b)
	seedRecovery(g, "b", g.group.ProbeLink())
	defer g.group.history.RegisterGroup(g.group)()
	// Exercise a real failure notification, not the /delay API's update defer.
	g.ConfirmFailure(a, N.NetworkTCP)
	if g.Selected(N.NetworkTCP) != a {
		t.Fatal("transient failure switched immediately")
	}
	deadline := time.Now().Add(3 * time.Second)
	for g.group.history.Confirming("a", g.group.ProbeLink()) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if g.Selected(N.NetworkTCP) != b || a.calls.Load() != 1 {
		t.Fatal("missing scoped history did not complete confirmation/reselection", a.calls.Load())
	}
	snap := g.group.history.Snapshot([]urltest.ProbeCondition{{Tag: "a", URL: g.group.link}})
	c := snap.Results[0].Confirmation
	if c == nil || c.Stage != "done" || c.Outcome != "failed" || c.StartedAt == 0 || c.FinishedAt < c.StartedAt {
		t.Fatal("missing confirmation lifecycle", c)
	}
}

func TestOpenBoxDialReplacedLeafCannotConfirm(t *testing.T) {
	old := &recoveryLeaf{tag: "a", dial: downRecovery}
	fresh := &recoveryLeaf{tag: "a", dial: downRecovery}
	g := recoveryGroup(t, old)
	seedRecovery(g, "a", g.group.ProbeLink())
	defer g.group.history.RegisterGroup(g.group)()
	g.group.outbound.(*isolationManager).leaves["a"] = fresh
	g.ConfirmFailure(old, N.NetworkTCP)
	if g.group.history.Confirming("a", g.group.ProbeLink()) {
		t.Fatal("old dial scheduled confirmation for replacement")
	}
}

func TestOpenBoxDialFallbackFreshWindowAndThirdBackup(t *testing.T) {
	a := &recoveryLeaf{tag: "a", dial: downRecovery}
	b := &recoveryLeaf{tag: "b", dial: downRecovery}
	c := &recoveryLeaf{tag: "c", dial: func(context.Context) (net.Conn, error) { x, y := net.Pipe(); y.Close(); return x, nil }}
	g := recoveryGroup(t, a, b, c)
	g.group.interval = 60 * time.Second
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	// Seed histories slightly older than 1*interval (75s ago), still within 2*interval.
	now := time.Now()
	staleButUsable := now.Add(-75 * time.Second)
	for _, leaf := range []*recoveryLeaf{a, b, c} {
		g.group.history.Probe(context.Background(), leaf.tag, g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 30, nil })
		if h := g.group.history.LoadProbeHistory(leaf.tag, g.group.ProbeLink()); h != nil {
			h.Time = staleButUsable
		}
	}
	dst := M.ParseSocksaddr("third-backup.example:443")
	key := businessTarget{dst, 0}
	// Mark primary a down in business preference and b as preferred, then fail b on dial.
	g.business.record(key, a, now.Add(-2*time.Second), 0)
	g.business.record(key, a, now.Add(-time.Second), 0)
	g.business.record(key, b, now.Add(-time.Second), 50*time.Millisecond)
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, a}}
	conn, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta), N.NetworkTCP, dst, a)
	if err != nil {
		t.Fatalf("expected fallback to healthy third backup c, got err=%v", err)
	}
	conn.Close()
	if a.calls.Load() != 0 || b.calls.Load() != 1 || c.calls.Load() != 1 {
		t.Fatalf("expected b then c without retrying excluded a, got a=%d b=%d c=%d", a.calls.Load(), b.calls.Load(), c.calls.Load())
	}
}

func TestOpenBoxDialFallbackPostDialFailureTriggersConfirm(t *testing.T) {
	old := urltest.ConfirmDelay
	urltest.ConfirmDelay = 25 * time.Millisecond
	t.Cleanup(func() { urltest.ConfirmDelay = old })
	a := &recoveryLeaf{tag: "a", dial: func(context.Context) (net.Conn, error) {
		left, right := net.Pipe()
		go func() {
			defer right.Close()
			_, _ = io.ReadFull(right, make([]byte, 1))
		}()
		return left, nil
	}}
	b := &recoveryLeaf{tag: "b", dial: downRecovery}
	g := recoveryGroup(t, a, b)
	seedRecovery(g, "a", g.group.ProbeLink())
	seedRecovery(g, "b", g.group.ProbeLink())
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	defer g.group.history.RegisterGroup(g.group)()
	dst := M.ParseSocksaddr("deferred-eof.example:443")
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, a}}
	conn, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta), N.NetworkTCP, dst, a)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err = conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Read(make([]byte, 1))
	conn.Close()
	if !g.group.history.Confirming("a", g.group.ProbeLink()) {
		t.Fatal("post-dial pre-response EOF did not trigger URLTest confirmation")
	}
}

func TestOpenBoxBusinessPreferenceStatusWaitsForInitialSelection(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a", dial: downRecovery}, &recoveryLeaf{tag: "b", dial: downRecovery}
	g := recoveryGroup(t, a, b)
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	seedRecovery(g, "a", g.group.ProbeLink())
	seedRecovery(g, "b", g.group.ProbeLink())
	g.group.selectedOutboundTCP.Store(nil)
	if status := g.BusinessPreferenceStatus(time.Now()); status.HasBackup {
		t.Fatal("HasBackup reported true before initial selection settled")
	}
	g.group.selectedOutboundTCP.Store(a)
	g.group.history.DeleteURLTestHistory("a")
	if status := g.BusinessPreferenceStatus(time.Now()); !status.HasBackup {
		t.Fatal("HasBackup reported false when selected primary lost history but healthy backup exists")
	}
}

func TestOpenBoxDialFallbackRespectsNodeScoreAndTier(t *testing.T) {
	okDial := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); y.Close(); return x, nil }
	primary := &recoveryLeaf{tag: "primary", dial: downRecovery}
	failedBW := &recoveryLeaf{tag: "failed-bw", dial: okDial}
	unmLow := &recoveryLeaf{tag: "unm-low", dial: okDial}
	unmHigh := &recoveryLeaf{tag: "unm-high", dial: okDial}
	measLow := &recoveryLeaf{tag: "meas-low", dial: okDial}
	measHigh := &recoveryLeaf{tag: "meas-high", dial: okDial}
	// Place lowest-latency failed/unmeasured/low-score nodes first so config order or delay cannot win.
	g := recoveryGroup(t, primary, failedBW, unmLow, unmHigh, measLow, measHigh)
	g.bandwidthEnabled = true
	g.group.bandwidthEnabled = true
	g.group.history.Bandwidth().Enable()
	seedSeries := func(tag string, delays ...uint16) {
		for _, d := range delays {
			delay := d
			g.group.history.Probe(context.Background(), tag, g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return delay, nil })
		}
	}
	seedSeries("primary", 20, 20)
	seedSeries("failed-bw", 10, 10)    // lowest delay, download failed
	seedSeries("unm-low", 25, 115, 25) // 25ms last delay, huge jitter -> lower score
	seedSeries("unm-high", 40, 42, 40) // steady -> score 70
	seedSeries("meas-low", 30, 32)     // 30ms, 5 Mbps -> lower measured score
	seedSeries("meas-high", 150, 152)  // 150ms, 300 Mbps -> higher measured score

	now := time.Now()
	bw := g.group.history.Bandwidth()
	bw.Replace(map[string]urltest.BandwidthSample{
		"primary":   {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"meas-low":  {Mbps: 5, At: now.UnixMilli(), PeriodMs: 7200000},
		"meas-high": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	bw.SetFailed(map[string]urltest.BandwidthSample{
		"failed-bw": {At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Tier 1: dial fallback chooses highest-scoring measured backup (meas-high), not 10ms failed-bw or 30ms meas-low.
	meta := adapter.InboundContext{OutboundChain: []adapter.Outbound{g, primary}}
	conn, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta), N.NetworkTCP, M.ParseSocksaddr("score-backup.example:443"), primary)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if measHigh.calls.Load() != 1 || failedBW.calls.Load() != 0 || measLow.calls.Load() != 0 || unmHigh.calls.Load() != 0 {
		t.Fatalf("expected dial fallback to pick meas-high, calls: measHigh=%d measLow=%d unmHigh=%d failedBW=%d",
			measHigh.calls.Load(), measLow.calls.Load(), unmHigh.calls.Load(), failedBW.calls.Load())
	}

	// Tier 2: excluding measured backups picks highest-scoring unmeasured node (unm-high) ahead of unm-low and failed-bw.
	if backup := g.group.dialBackupExcluding("primary", "meas-high", "meas-low"); backup != unmHigh {
		t.Fatalf("expected Tier 2 dial backup unm-high, got %v", backup)
	}
	// Tier 3: when only failed-bw remains, it still acts as last-resort backup.
	if backup := g.group.dialBackupExcluding("primary", "meas-high", "meas-low", "unm-high", "unm-low"); backup != failedBW {
		t.Fatalf("expected Tier 3 dial backup failed-bw, got %v", backup)
	}
	// Disabled node scoring restores lowest-delay backup (failed-bw, 10ms).
	g.group.bandwidthEnabled = false
	if backup := g.group.dialBackupExcluding("primary"); backup != failedBW {
		t.Fatalf("expected unscored dial backup to choose lowest delay failed-bw, got %v", backup)
	}
}

func TestOpenBoxDialFallbackSkipsBusinessExcludedBackups(t *testing.T) {
	okDial := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); y.Close(); return x, nil }
	a := &recoveryLeaf{tag: "a", dial: downRecovery}
	b := &recoveryLeaf{tag: "b", dial: okDial}
	c := &recoveryLeaf{tag: "c", dial: downRecovery}
	d := &recoveryLeaf{tag: "d", dial: okDial}
	g := recoveryGroup(t, a, b, c, d)
	g.bandwidthEnabled = true
	g.group.bandwidthEnabled = true
	g.group.history.Bandwidth().Enable()
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	for tag, delay := range map[string]uint16{"a": 20, "b": 30, "c": 40, "d": 50} {
		dd := delay
		g.group.history.Probe(context.Background(), tag, g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return dd, nil })
	}
	now := time.Now()
	g.group.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"a": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"c": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"d": {Mbps: 150, At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Case 1: A and B are both business-excluded on target1; business picks C, C fails dial -> fallback skips A and B and picks D.
	dst1 := M.ParseSocksaddr("skip-ab.example:443")
	key1 := businessTarget{dst1, 0}
	g.business.record(key1, a, now.Add(-4*time.Second), 0)
	g.business.record(key1, a, now.Add(-2*time.Second), 0)
	g.business.record(key1, b, now.Add(-4*time.Second), 0)
	g.business.record(key1, b, now.Add(-2*time.Second), 0)
	meta1 := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, a}}
	conn1, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta1), N.NetworkTCP, dst1, a)
	if err != nil {
		t.Fatal(err)
	}
	conn1.Close()
	if a.calls.Load() != 0 || b.calls.Load() != 0 || c.calls.Load() != 1 || d.calls.Load() != 1 {
		t.Fatalf("expected C then D skipping business-excluded A/B, got a=%d b=%d c=%d d=%d",
			a.calls.Load(), b.calls.Load(), c.calls.Load(), d.calls.Load())
	}

	// Case 2: A is baseline (not excluded) and fails dial, while highest-score backup B is business-excluded -> fallback skips B and picks C (okDial).
	c.dial = okDial
	g.group.history.Probe(context.Background(), "c", g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 40, nil })
	c.calls.Store(0)
	d.calls.Store(0)
	dst2 := M.ParseSocksaddr("skip-b.example:443")
	key2 := businessTarget{dst2, 0}
	g.business.record(key2, b, now.Add(-4*time.Second), 0)
	g.business.record(key2, b, now.Add(-2*time.Second), 0)
	meta2 := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, a}}
	conn2, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta2), N.NetworkTCP, dst2, a)
	if err != nil {
		t.Fatal(err)
	}
	conn2.Close()
	if a.calls.Load() != 1 || b.calls.Load() != 0 || c.calls.Load() != 1 || d.calls.Load() != 0 {
		t.Fatalf("expected A fail -> C skipping business-excluded B, got a=%d b=%d c=%d d=%d",
			a.calls.Load(), b.calls.Load(), c.calls.Load(), d.calls.Load())
	}
}

func TestOpenBoxDialFallbackLargeGroupAntiStarvationFreshWindow(t *testing.T) {
	oldSpacing := urltest.ProbeSpacing
	urltest.ProbeSpacing = 250 * time.Millisecond
	t.Cleanup(func() { urltest.ProbeSpacing = oldSpacing })

	okDial := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); y.Close(); return x, nil }
	head := &recoveryLeaf{tag: "hk-head", dial: okDial}
	low := &recoveryLeaf{tag: "hk-low", dial: okDial}
	leaves := make([]*recoveryLeaf, 0, 300)
	leaves = append(leaves, head, low)
	for i := 2; i < 300; i++ {
		leaves = append(leaves, &recoveryLeaf{tag: "pad-" + time.Duration(i).String(), dial: okDial})
	}
	g := recoveryGroup(t, leaves...)
	g.group.interval = 60 * time.Second
	g.bandwidthEnabled = true
	g.group.bandwidthEnabled = true
	g.group.history.Bandwidth().Enable()

	now := time.Now()
	seed := func(tag string, delay uint16, age time.Duration) {
		g.group.history.Probe(context.Background(), tag, g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return delay, nil })
		if h := g.group.history.LoadProbeHistory(tag, g.group.ProbeLink()); h != nil {
			h.Time = now.Add(-age)
		}
	}
	// Head node was probed 150s ago (> 120s static window) while 300-node group cycles;
	// low node was probed 10s ago. Head node MUST remain selected and healthy.
	seed("hk-head", 30, 150*time.Second)
	seed("hk-low", 250, 10*time.Second)
	g.group.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"hk-head": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"hk-low":  {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	g.group.selectedOutboundTCP.Store(nil)
	if got, ok := g.group.Select(N.NetworkTCP); !ok || got.Tag() != "hk-head" {
		t.Fatalf("large-group URLTest falsely evicted 150s-old healthy head node: got=%v ok=%v", got, ok)
	}
	if !g.BandwidthHealthy("hk-head") {
		t.Fatal("URLTest.BandwidthHealthy rejected 150s-old healthy head node in 300-node group")
	}
	if backup := g.group.dialBackupExcluding("hk-low"); backup != head {
		t.Fatalf("URLTest dialBackupExcluding dropped 150s-old healthy head node: got %v", backup)
	}

	// Real probe failure must immediately evict hk-head despite expanded freshWindow.
	g.group.history.Probe(context.Background(), "hk-head", g.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) {
		return 0, errors.New("unreachable")
	})
	if got, ok := g.group.Select(N.NetworkTCP); !ok || got.Tag() != "hk-low" {
		t.Fatalf("confirmed failed head node survived under expanded freshWindow: got=%v ok=%v", got, ok)
	}
}

func TestOpenBoxDialFallbackLazyBackupAndSinglePassScan(t *testing.T) {
	okDial := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); y.Close(); return x, nil }
	primary := &recoveryLeaf{tag: "primary", dial: okDial}
	leaves := make([]*recoveryLeaf, 0, 250)
	leaves = append(leaves, primary)
	for i := 1; i < 250; i++ {
		leaves = append(leaves, &recoveryLeaf{tag: "n-" + time.Duration(i).String(), dial: okDial})
	}
	g := recoveryGroup(t, leaves...)
	g.group.interval = 60 * time.Second
	g.bandwidthEnabled = true
	g.group.bandwidthEnabled = true
	g.group.history.Bandwidth().Enable()
	g.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)

	// Cold-start pool (250 unprobed nodes with download scoring enabled): previously
	// freshDialBackup called EffectiveFreshWindow + maxKnownTierForBackup on every
	// node in the loop (O(M^2)). Verify single-pass scan stays fast and selects cleanly.
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g, primary}}
	start := time.Now()
	conn, err := g.DialContextWithFallback(adapter.WithContext(context.Background(), &meta), N.NetworkTCP, M.ParseSocksaddr("cold-fast.example:443"), primary)
	if err != nil {
		t.Fatalf("cold-start dial failed: %v", err)
	}
	conn.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("250-node cold-start dial took too long (possible O(M^2) regression): %v", elapsed)
	}

	// Verify lazy backup still reserves half the dial budget when primary hangs
	// and falls back cleanly to the highest-scoring healthy backup.
	old := dialFallbackTimeout
	dialFallbackTimeout = 100 * time.Millisecond
	t.Cleanup(func() { dialFallbackTimeout = old })
	hang := &recoveryLeaf{tag: "hang", dial: func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }}
	low := &recoveryLeaf{tag: "low", dial: okDial}
	high := &recoveryLeaf{tag: "high", dial: okDial}
	g2 := recoveryGroup(t, hang, low, high)
	g2.bandwidthEnabled = true
	g2.group.bandwidthEnabled = true
	g2.group.history.Bandwidth().Enable()
	seedRecovery(g2, "low", g2.group.ProbeLink())
	seedRecovery(g2, "high", g2.group.ProbeLink())
	now := time.Now()
	g2.group.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"low":  {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
		"high": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	meta2 := adapter.InboundContext{OutboundChain: []adapter.Outbound{g2, hang}}
	conn2, err := g2.DialContextWithFallback(adapter.WithContext(context.Background(), &meta2), N.NetworkTCP, M.ParseSocksaddr("lazy-fb.example:443"), hang)
	if err != nil {
		t.Fatalf("lazy backup fallback failed when primary hung: %v", err)
	}
	conn2.Close()
	if high.calls.Load() != 1 || low.calls.Load() != 0 {
		t.Fatalf("expected lazy fallback to pick high-score backup, calls: high=%d low=%d", high.calls.Load(), low.calls.Load())
	}

	// Edge case: observe && len(leaves) == 2 && primaryFrozen != baseline where
	// baseline A is stale, B is the only fresh node (and chosen by business), and
	// C is an unprobed cold-bandwidth node (excluded from leaves because B had
	// maxKnownTier >= 0). When B hangs, hasBackup must still detect C via
	// hasDialBackup(B) and split the budget so fallback reaches C.
	staleBase := &recoveryLeaf{tag: "stale-a", dial: okDial}
	freshHang := &recoveryLeaf{tag: "fresh-b", dial: func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }}
	coldC := &recoveryLeaf{tag: "cold-c", dial: okDial}
	g3 := recoveryGroup(t, staleBase, freshHang, coldC)
	g3.group.interval = 60 * time.Second
	g3.bandwidthEnabled = true
	g3.group.bandwidthEnabled = true
	g3.group.history.Bandwidth().Enable()
	g3.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	seedRecovery(g3, "fresh-b", g3.group.ProbeLink())
	// staleBase has expired probe history; coldC has no probe history (IsProbeUnknown == true).
	g3.group.history.Probe(context.Background(), "stale-a", g3.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 20, nil })
	if h := g3.group.history.LoadProbeHistory("stale-a", g3.group.ProbeLink()); h != nil {
		h.Time = now.Add(-time.Hour)
	}
	g3.group.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"fresh-b": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"cold-c":  {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	edgeDst := M.ParseSocksaddr("cold-edge-fb.example:443")
	edgeKey := businessTarget{edgeDst, 0}
	g3.business.record(edgeKey, staleBase, now.Add(-4*time.Second), 0)
	g3.business.record(edgeKey, staleBase, now.Add(-2*time.Second), 0)
	g3.business.record(edgeKey, freshHang, now.Add(-time.Second), 40*time.Millisecond)
	meta3 := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{g3, staleBase}}
	conn3, err := g3.DialContextWithFallback(adapter.WithContext(context.Background(), &meta3), N.NetworkTCP, edgeDst, staleBase)
	if err != nil {
		t.Fatalf("cold-bandwidth backup C was missed when business switched to sole fresh node B: %v", err)
	}
	conn3.Close()
	if freshHang.calls.Load() != 1 || coldC.calls.Load() != 1 || staleBase.calls.Load() != 0 {
		t.Fatalf("expected fresh-b hang -> cold-c fallback, got a=%d b=%d c=%d", staleBase.calls.Load(), freshHang.calls.Load(), coldC.calls.Load())
	}
}

func TestOpenBoxDialSelectionConcurrentReaders(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
	s := recoveryGroup(t, a, b)
	seedRecovery(s, "b", s.group.ProbeLink())
	start := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		<-start
		for range 100 {
			_ = s.Selected(N.NetworkTCP)
			_ = s.Selected(N.NetworkUDP)
			_, _ = s.References()
			_, _ = s.group.Select(N.NetworkTCP)
		}
	}()
	close(start)
	s.group.performUpdateCheck()
	readers.Wait()
	if s.Selected(N.NetworkTCP) != b {
		t.Fatal("failed to publish selected outbound")
	}
}

func TestOpenBoxDialToleranceDefaultAndExplicitZero(t *testing.T) {
	for input, want := range map[string]uint16{
		`{"outbounds":["a"]}`:                 50,
		`{"outbounds":["a"],"tolerance":0}`:   0,
		`{"outbounds":["a"],"tolerance":100}`: 100,
	} {
		var options option.URLTestOutboundOptions
		if err := json.Unmarshal([]byte(input), &options); err != nil {
			t.Fatal(err)
		}
		out, err := NewURLTest(context.Background(), nil, nil, "test", options)
		if err != nil {
			t.Fatal(err)
		}
		if got := out.(*URLTest).tolerance; got != want {
			t.Fatalf("%s tolerance=%d, expected %d", input, got, want)
		}
	}
}

func TestOpenBoxDialURLTestFreshnessAndTolerance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
		s := recoveryGroup(t, a, b)
		g := s.group
		record := func(tag string, delay uint16) {
			g.history.Probe(context.Background(), tag, g.ProbeLink(), g.interval, true, func(context.Context) (uint16, error) { return delay, nil })
		}
		expect := func(tolerance uint16, want adapter.Outbound) {
			t.Helper()
			g.tolerance = tolerance
			if got, ok := g.Select(N.NetworkTCP); !ok || got != want {
				t.Fatalf("tolerance=%d got=%v, want=%v", tolerance, got, want)
			}
		}
		record("a", 200)
		record("b", 100)
		expect(100, a)
		record("a", 201)
		expect(100, b)
		record("a", 101)
		expect(0, b)
		record("a", 100)
		record("b", 5600)
		expect(60000, a)
		record("a", 10)
		time.Sleep(3 * time.Hour)
		record("b", 30)
		expect(100, b)
	})
}

type chainTestLeaf struct {
	*recoveryLeaf
	detour string
}

func (o *chainTestLeaf) Type() string { return "socks" }
func (o *chainTestLeaf) Dependencies() []string {
	if o.detour == "" {
		return nil
	}
	return []string{o.detour}
}

func TestOpenBoxDialChainedSOCKSAffinity(t *testing.T) {
	a, b := &chainTestLeaf{&recoveryLeaf{tag: "a"}, "upstream"}, &chainTestLeaf{&recoveryLeaf{tag: "b"}, "upstream"}
	s := recoveryGroup(t, a.recoveryLeaf, b.recoveryLeaf)
	g := s.group
	g.outbounds = []adapter.Outbound{a, b}
	g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{"a": a, "b": b}}
	g.selectedOutboundTCP.Store(a)
	g.selectedOutboundUDP.Store(nil)
	g.interruptExternalConnections = true
	if !g.isChainedSOCKSGroup() {
		t.Fatal("missing chained exit detection")
	}
	g.tag = "__fo:group:lane"
	if g.isChainedSOCKSGroup() {
		t.Fatal("failover lane must not pin")
	}
	g.tag = "__uf:policy"
	g.bandwidthEnabled = true
	if g.isChainedSOCKSGroup() {
		t.Fatal("weighted group must not pin")
	}
	g.bandwidthEnabled = false
	b.detour = ""
	if g.isChainedSOCKSGroup() {
		t.Fatal("unchained leaf must not pin")
	}
	b.detour = "upstream"
	g.exitAffinity = new(exitAffinity)
	var fail atomic.Bool
	var peers []net.Conn
	defer func() {
		for _, p := range peers {
			p.Close()
		}
	}()
	open := func(context.Context) (net.Conn, error) {
		if fail.Swap(false) {
			return nil, errors.New("connection refused")
		}
		x, y := net.Pipe()
		peers = append(peers, y)
		return x, nil
	}
	a.dial = open
	b.dial = open
	seedRecovery(s, "a", g.ProbeLink())
	seedRecovery(s, "b", g.ProbeLink())
	dst := M.ParseSocksaddr("example.org:443")
	meta := adapter.InboundContext{Inbound: "tun-in", RouteOutbound: "AI", Source: M.ParseSocksaddr("192.0.2.2:45000"), Destination: dst}
	contextFor := func(m *adapter.InboundContext) context.Context {
		return interrupt.ContextWithIsExternalConnection(adapter.WithContext(context.Background(), m), true)
	}
	dial := func(want adapter.Outbound) net.Conn {
		t.Helper()
		meta.OutboundChain = []adapter.Outbound{s, s.Selected(N.NetworkTCP)}
		ctx := contextFor(&meta)
		c, err := s.DialContextWithFallback(ctx, N.NetworkTCP, dst, s.Selected(N.NetworkTCP))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if got := meta.OutboundChain[len(meta.OutboundChain)-1]; got != want {
			t.Fatalf("actual leaf %v, want %v", got, want)
		}
		return c
	}
	first := dial(a)
	key, ok := g.exitKey(contextFor(&meta), N.NetworkTCP, dst)
	if !ok {
		t.Fatal("missing key")
	}
	expires := g.exitAffinity.leases[key].expires
	g.history.Probe(context.Background(), "b", g.ProbeLink(), g.interval, true, func(context.Context) (uint16, error) { return 1, nil })
	g.performUpdateCheck()
	if s.Selected(N.NetworkTCP) != b {
		t.Fatal("ranking did not move to b")
	}
	assertRankedStreamAlive(t, first, peers[0])
	meta.Source.Port++
	dial(a)
	if g.exitAffinity.leases[key].expires != expires {
		t.Fatal("dial renewed fixed lease")
	}
	for _, alter := range []func(*adapter.InboundContext){
		func(m *adapter.InboundContext) { m.RouteOutbound = "Video" },
		func(m *adapter.InboundContext) { m.Inbound = "other" },
		func(m *adapter.InboundContext) { m.Source = M.ParseSocksaddr("192.0.2.3:45000") },
		func(m *adapter.InboundContext) { m.Destination.Port = 80 },
		func(m *adapter.InboundContext) { m.Destination.Fqdn = "other.example" },
	} {
		m := meta
		alter(&m)
		k, valid := g.exitKey(contextFor(&m), N.NetworkTCP, m.Destination)
		if !valid || k == key {
			t.Fatal("lease crossed traffic scope")
		}
	}
	if _, ok := g.exitKey(contextFor(&meta), N.NetworkUDP, dst); ok {
		t.Fatal("UDP borrowed TCP exit")
	}
	if _, ok := g.exitKey(adapter.WithContext(context.Background(), &meta), N.NetworkTCP, dst); ok {
		t.Fatal("internal dial borrowed TCP exit")
	}
	fail.Store(true)
	dial(b)
	if g.exitAffinity.leases[key].member != b {
		t.Fatal("failed exit still pinned after fallback")
	}
	window := g.freshWindow()
	if got := g.leasedExit(key, g.exitAffinity.leases[key].expires, window); got != nil {
		t.Fatal("lease survived fixed expiry")
	}
	for i := 1; i <= maxExitLeases+1; i++ {
		k := key
		k.dst.Port = uint16(i)
		g.rememberExit(k, b, time.Now(), window)
	}
	if n := len(g.exitAffinity.leases); n != maxExitLeases {
		t.Fatalf("unbounded leases: %d", n)
	}
	key.dst.Port = maxExitLeases + 1
	g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{"a": a, "b": &recoveryLeaf{tag: "b"}}}
	if got := g.leasedExit(key, time.Now(), window); got != nil {
		t.Fatal("reused replaced member")
	}
	if c, err := s.DialContextWithFallback(contextFor(&meta), N.NetworkTCP, dst, b); !errors.Is(err, context.Canceled) || c != nil {
		t.Fatal("retired member was dialed via the cached selection")
	}
	g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{"a": a, "b": b}}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	b.dial = func(ctx context.Context) (net.Conn, error) {
		g.cancel()
		return open(ctx)
	}
	if c, err := s.DialContextWithFallback(contextFor(&meta), N.NetworkTCP, dst, b); !errors.Is(err, context.Canceled) || c != nil {
		t.Fatal("in-flight dial escaped group retirement")
	}
}

func TestOpenBoxDialChainedExitFailureIsScoped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &chainTestLeaf{&recoveryLeaf{tag: "a"}, "pre"}, &chainTestLeaf{&recoveryLeaf{tag: "b"}, "pre"}
		s := recoveryGroup(t, a.recoveryLeaf, b.recoveryLeaf)
		g := s.group
		g.outbounds = []adapter.Outbound{a, b}
		g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{"a": a, "b": b}}
		g.selectedOutboundTCP.Store(a)
		g.selectedOutboundUDP.Store(nil)
		g.interruptExternalConnections = true
		if !g.isChainedSOCKSGroup() {
			t.Fatal("not chained")
		}
		g.exitAffinity = new(exitAffinity)
		h := g.history
		defer h.Close()
		defer h.RegisterGroup(g)()
		var peers []net.Conn
		var clientConn net.Conn
		defer func() {
			if clientConn != nil {
				_ = clientConn.Close()
			}
		}()
		defer func() {
			for _, p := range peers {
				p.Close()
			}
		}()
		open := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); peers = append(peers, y); return x, nil }
		a.dial = open
		b.dial = open
		seedRecovery(s, "a", g.ProbeLink())

		dial := func(source, host string) string {
			dst := M.ParseSocksaddr(host + ":443")
			meta := adapter.InboundContext{Inbound: "tun-in", RouteOutbound: "AI", Source: M.ParseSocksaddr(source + ":45000"), Destination: dst, OutboundChain: []adapter.Outbound{s, s.Selected(N.NetworkTCP)}}
			ctx := interrupt.ContextWithIsExternalConnection(adapter.WithContext(context.Background(), &meta), true)
			c, err := s.DialContextWithFallback(ctx, N.NetworkTCP, dst, s.Selected(N.NetworkTCP))
			if err != nil {
				t.Fatal(err)
			}
			if clientConn == nil {
				clientConn = c
			} else {
				c.Close()
			}
			pick := meta.OutboundChain[len(meta.OutboundChain)-1].Tag()
			t.Logf("client=%s host=%s winner=%s pick=%s", source, host, s.Selected(N.NetworkTCP).Tag(), pick)
			time.Sleep(time.Millisecond)
			return pick
		}
		const x = "192.0.2.2"
		const y = "192.0.2.3"
		if dial(x, "alpha.example") != "a" || dial(y, "beta.example") != "a" {
			t.Fatal("initial warming failed")
		}
		h.Probe(context.Background(), "b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 1, nil })
		g.performUpdateCheck()
		if s.Selected(N.NetworkTCP) != b || dial(x, "alpha.example") != "a" {
			t.Fatal("prior affinity missing")
		}
		a.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("one destination refused") }
		if dial(y, "beta.example") != "b" {
			t.Fatal("expected fallback")
		}
		a.dial = open
		assertRankedStreamAlive(t, clientConn, peers[0])
		h.Probe(context.Background(), "a", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 50, nil })
		if !g.eligibleExit(a, time.Now(), g.dialFreshWindow()) {
			t.Fatal("A should be healthy")
		}
		t.Logf("A remains fresh=%v confirming=%v", g.eligibleExit(a, time.Now(), g.dialFreshWindow()), h.Confirming("a", g.ProbeLink()))
		if dial(x, "alpha.example") != "a" {
			t.Error("unrelated failed dial invalidated a different client's healthy lease")
		}
	})
}

// Equivalent to route/openbox_dial_fallback.go:15–22, avoiding the route→group import cycle.
type serialFallbackTestDialer struct {
	N.Dialer
	group *URLTest
	leaf  adapter.Outbound
}

func (d *serialFallbackTestDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	return d.group.DialContextWithFallback(ctx, network, destination, d.leaf)
}
func TestOpenBoxDialFallbackAcrossResolvedAddresses(t *testing.T) {
	_, leaves := balanceFixture(t, 2)
	a, b := leaves[0], leaves[1]
	s := recoveryGroup(t, &recoveryLeaf{tag: a.Tag()}, &recoveryLeaf{tag: b.Tag()})
	g := s.group
	g.outbounds = []adapter.Outbound{a, b}
	g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{a.Tag(): a, b.Tag(): b}}
	g.selectedOutboundTCP.Store(a)
	g.selectedOutboundUDP.Store(a)
	defer g.history.RegisterGroup(g)()
	seedRecovery(s, a.Tag(), g.ProbeLink())
	seedRecovery(s, b.Tag(), g.ProbeLink())
	bad, good := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	dst := M.ParseSocksaddr("cdn.test.example:443")
	var attempts []string
	for _, l := range leaves {
		l.dialTarget = func(_ context.Context, d M.Socksaddr) (net.Conn, error) {
			attempts = append(attempts, l.Tag()+"@"+d.String())
			if d.Addr != good {
				return nil, errors.New("refused at first IP")
			}
			x, y := net.Pipe()
			y.Close()
			return x, nil
		}
	}
	ctrl, err := a.DialContext(context.Background(), N.NetworkTCP, M.SocksaddrFrom(good, dst.Port))
	if err != nil {
		t.Fatal(err)
	}
	ctrl.Close()
	attempts = nil
	meta := adapter.InboundContext{Inbound: "tun-in", Destination: dst, DestinationAddresses: []netip.Addr{bad, good}, OutboundChain: []adapter.Outbound{s, a}}
	ctx := interrupt.ContextWithIsExternalConnection(adapter.WithContext(context.Background(), &meta), true)
	ctx = s.DialFallbackContext(ctx)
	d := &serialFallbackTestDialer{Dialer: a, group: s, leaf: a}
	c, err := N.DialSerial(ctx, d, N.NetworkTCP, dst, meta.DestinationAddresses)
	if c != nil {
		c.Close()
	}
	t.Logf("valid second address, attempts=%v err=%v", attempts, err)
	if err != nil || len(attempts) != 2 || attempts[0] != a.Tag()+"@192.0.2.10:443" || attempts[1] != b.Tag()+"@192.0.2.11:443" {
		t.Fatalf("second healthy address never tried: %v %v", attempts, err)
	}
}

func TestOpenBoxDialLateStickyConfirmedFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &chainTestLeaf{&recoveryLeaf{tag: "a"}, "pre"}, &chainTestLeaf{&recoveryLeaf{tag: "b"}, "pre"}
		s := recoveryGroup(t, a.recoveryLeaf, b.recoveryLeaf)
		g := s.group
		g.outbounds = []adapter.Outbound{a, b}
		g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{"a": a, "b": b}}
		g.selectedOutboundTCP.Store(a)
		g.selectedOutboundUDP.Store(nil)
		g.interruptExternalConnections = true
		if !g.isChainedSOCKSGroup() {
			t.Fatal("not chained")
		}
		g.exitAffinity = new(exitAffinity)
		h := g.history
		defer h.Close()
		defer h.RegisterGroup(g)()
		var peers []net.Conn
		defer func() {
			for _, p := range peers {
				p.Close()
			}
		}()
		open := func(context.Context) (net.Conn, error) { x, y := net.Pipe(); peers = append(peers, y); return x, nil }
		a.dial = open
		b.dial = open
		seedRecovery(s, "a", g.ProbeLink())
		dst := M.ParseSocksaddr("test.example:443")
		dial := func() net.Conn {
			meta := adapter.InboundContext{Inbound: "tun-in", RouteOutbound: "AI", Source: M.ParseSocksaddr("192.0.2.2:45000"), Destination: dst, OutboundChain: []adapter.Outbound{s, s.Selected(N.NetworkTCP)}}
			ctx := interrupt.ContextWithIsExternalConnection(adapter.WithContext(context.Background(), &meta), true)
			c, err := s.DialContextWithFallback(ctx, N.NetworkTCP, dst, s.Selected(N.NetworkTCP))
			if err != nil {
				t.Fatal(err)
			}
			if got := meta.OutboundChain[len(meta.OutboundChain)-1]; got != a {
				t.Fatalf("expected early lease on a, got %s", got.Tag())
			}
			return c
		}
		first := dial()
		first.Close() // A's first stream ended before B wins, lease retained.
		h.Probe(context.Background(), "b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 1, nil })
		g.performUpdateCheck()
		if s.Selected(N.NetworkTCP) != b {
			t.Fatal("b not selected")
		}
		c := dial()
		defer c.Close()
		p := peers[len(peers)-1]
		t.Logf("winner=b, actual=a sticky, live=%t, retained=%d", g.UsesExternalLeaf("a"), len(g.retainedLeaves))
		if !h.Failed("a", g.ProbeLink(), func(context.Context) (uint16, error) { return 0, errors.New("failed") }) {
			t.Fatal("missing second check")
		}
		time.Sleep(urltest.ConfirmDelay + time.Second)
		synctest.Wait()
		if h.Confirming("a", g.ProbeLink()) || !h.ProbePassRetired("a", g.ProbeLink()) {
			t.Fatal("not confirmed")
		}
		for range 3 {
			g.performUpdateCheck()
		}
		if s.Selected(N.NetworkTCP) != b || !g.hasHealthyReplacement("b") {
			t.Fatal("healthy replacement missing")
		}
		p.SetReadDeadline(time.Now().Add(time.Second))
		_, err := p.Read(make([]byte, 1))
		t.Logf("confirmed retired=%t; still live=%t; retained=%d; peer error=%v", h.ProbePassRetired("a", g.ProbeLink()), g.UsesExternalLeaf("a"), len(g.retainedLeaves), err)
		if !errors.Is(err, io.EOF) {
			t.Error("late sticky stream not retired")
		}
	})
}

func TestOpenBoxDialUDPSharedInterrupt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, leaves := balanceFixture(t, 2)
		a, b := leaves[0], leaves[1]
		s := recoveryGroup(t, &recoveryLeaf{tag: a.Tag()}, &recoveryLeaf{tag: b.Tag()})
		g := s.group
		g.outbounds = []adapter.Outbound{a, b}
		g.outbound = &isolationManager{leaves: map[string]adapter.Outbound{a.Tag(): a, b.Tag(): b}}
		g.selectedOutboundTCP.Store(a)
		g.selectedOutboundUDP.Store(a)
		g.interruptExternalConnections = true
		h := g.history
		defer h.Close()
		defer h.RegisterGroup(g)()
		seedRecovery(s, a.Tag(), g.ProbeLink())
		connA, peerA := net.Pipe()
		defer connA.Close()
		defer peerA.Close()
		removeA := s.AttachConnection(connA)
		defer removeA()
		h.Probe(context.Background(), b.Tag(), g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 1, nil })
		g.performUpdateCheck()
		if s.Selected(N.NetworkUDP) != b {
			t.Fatal("expected B to win")
		}
		assertRankedStreamAlive(t, connA, peerA)
		connB, peerB := net.Pipe()
		defer connB.Close()
		defer peerB.Close()
		removeB := s.AttachPacketConnection(connB, b.Tag())
		defer removeB()
		// A packet flow resolved via A finishes attaching after B wins.
		lateA, latePeer := net.Pipe()
		defer lateA.Close()
		defer latePeer.Close()
		defer s.AttachPacketConnection(lateA, a.Tag())()
		if !h.Failed(b.Tag(), g.ProbeLink(), func(context.Context) (uint16, error) { return 0, errors.New("confirmed offline") }) {
			t.Fatal("no confirmation")
		}
		time.Sleep(urltest.ConfirmDelay + time.Second)
		synctest.Wait()
		g.performUpdateCheck()
		if s.Selected(N.NetworkUDP) != a || !h.ProbePassRetired(b.Tag(), g.ProbeLink()) || !g.hasHealthyReplacement(a.Tag()) {
			t.Fatal("expected healthy A and confirmed failure B")
		}
		errOnPeer := func(c net.Conn) error {
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			_, err := c.Read(make([]byte, 1))
			return err
		}
		bErr := errOnPeer(peerB)
		assertRankedStreamAlive(t, lateA, latePeer)
		aErr := errOnPeer(peerA)
		t.Logf("A->B (rank); B->A (failure). B peer=%v, healthy A peer=%v", bErr, aErr)
		if !errors.Is(bErr, io.EOF) {
			t.Fatal("B did not close")
		}
		if errors.Is(aErr, io.EOF) {
			t.Error("healthy A flow was closed due to B failure")
		}
	})
}
