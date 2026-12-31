package group

import (
	"context"
	"errors"
	"fmt"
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
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestOpenBoxBandwidthLoadBalanceHealthFirstAndOff(t *testing.T) {
	s, _ := balanceFixture(t, 2)
	s.history = urltest.NewHistoryStorage()
	s.bandwidthEnabled = true
	now := time.Now()
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{"node-0": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}, "node-1": {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000}})
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = 100
	}
	expected := []int{0, 1, 0, 1}
	for _, want := range expected {
		got, _, _ := s.reserve("tcp", map[int]bool{})
		if got != want {
			t.Fatalf("got %d want %d", got, want)
		}
	}
	s.members[0].state = balanceRecovering
	if got, _, _ := s.reserve("tcp", map[int]bool{}); got != 1 {
		t.Fatal("recovering fast node was selected", got)
	}
	s.members[0].state = balanceDown
	if got, _, _ := s.reserve("tcp", map[int]bool{}); got != 1 {
		t.Fatal("down fast node was selected", got)
	}
	s.members[0].state = balanceHealthy
	s.bandwidthEnabled = false
	s.members[0].active[0] = 0
	s.members[1].active[0] = 1
	if got, _, _ := s.reserve("tcp", map[int]bool{}); got != 0 {
		t.Fatal("disabled mode stopped using least active", got)
	}
}

func TestOpenBoxBandwidthURLTestStableSingleAndHealth(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
	s := recoveryGroup(t, a, b)
	g := s.group
	g.bandwidthEnabled = true
	seedRecovery(s, "a", g.ProbeLink())
	seedRecovery(s, "b", g.ProbeLink())
	now := time.Now()
	state := g.history.Bandwidth()
	state.Replace(map[string]urltest.BandwidthSample{"a": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}, "b": {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000}})
	g.selectedOutboundTCP.Store(nil)
	selected, ok := g.Select("tcp")
	if !ok || selected.Tag() != "a" {
		t.Fatal("did not prefer usable bandwidth", selected, ok)
	}
	g.selectedOutboundTCP.Store(a)
	for i := 0; i < 100; i++ {
		state.Reserve("a", []string{"test"})
	}
	selected, _ = g.Select("tcp")
	if selected.Tag() != "a" {
		t.Fatal("own load caused oscillation")
	}
	state.Replace(map[string]urltest.BandwidthSample{"a": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}, "b": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}})
	g.bandwidthSince[0] = now.Add(-2 * time.Minute)
	selected, _ = g.Select("tcp")
	if selected.Tag() != "a" {
		t.Fatal("switched on a score tie")
	}
	state.Replace(map[string]urltest.BandwidthSample{"a": {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000}, "b": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000}})
	g.bandwidthSince[0] = now
	selected, _ = g.Select("tcp")
	if selected.Tag() != "a" {
		t.Fatal("minimum hold ignored")
	}
	g.bandwidthSince[0] = now.Add(-2 * time.Minute)
	selected, _ = g.Select("tcp")
	if selected.Tag() != "b" {
		t.Fatal("did not switch for meaningful advantage")
	}
	// Health history absence must win even with a much larger retained sample.
	g.history.DeleteURLTestHistory("b")
	g.history.Probe(context.Background(), "b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 0, errors.New("down") })
	selected, _ = g.Select("tcp")
	if selected.Tag() != "a" {
		t.Fatal("unhealthy fast node selected")
	}
	g.bandwidthEnabled = false
	selected, _ = g.Select("tcp")
	if selected.Tag() != "a" {
		t.Fatal("disabled mode changed")
	}
}

func TestOpenBoxBandwidthToleranceOnlyWithoutSamples(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
	g := recoveryGroup(t, a, b).group
	g.selectedOutboundTCP.Store(a)
	g.tolerance = 100
	for tag, delay := range map[string]uint16{"a": 150, "b": 100} {
		g.history.Probe(context.Background(), tag, g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) {
			return delay, nil
		})
	}
	now := time.Now()
	state := g.history.Bandwidth()
	state.Replace(map[string]urltest.BandwidthSample{
		"a": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	if got, _ := g.Select("tcp"); got != a {
		t.Fatal("disabled bandwidth must preserve tolerance", got)
	}
	g.bandwidthEnabled = true
	if got, _ := g.Select("tcp"); got != b {
		t.Fatal("available bandwidth must bypass latency tolerance", got)
	}
	state.Replace(nil)
	// Under default weights (40/30/30), missing bandwidth keeps scoring by latency+jitter
	// (fixed denominator) and bypasses latency tolerance once hold expires.
	g.bandwidthSince[0] = now.Add(-2 * time.Minute)
	if got, _ := g.Select("tcp"); got != b {
		t.Fatal("missing bandwidth under default weights dropped node scoring", got)
	}
	// Pure Download=100% with no samples restores latency tolerance.
	g.nodeScoreWeights = &option.NodeScoreWeights{Download: 100}
	if got, _ := g.Select("tcp"); got != a {
		t.Fatal("pure download weight without samples must restore tolerance", got)
	}
}

func TestOpenBoxBandwidthAllUnmeasuredContinuesScoringAndLoadBalance(t *testing.T) {
	// URLTest with zero bandwidth samples still scores by latency+jitter+availability.
	jittery, steady := &recoveryLeaf{tag: "jittery"}, &recoveryLeaf{tag: "steady"}
	s := recoveryGroup(t, jittery, steady)
	s.bandwidthEnabled = true
	g := s.group
	g.bandwidthEnabled = true
	g.history.Bandwidth().Enable()
	// jittery: 40ms / 180ms / 40ms / 180ms -> median 110ms (97), avg jitter 140ms (33) => ~67 pts
	// steady: 90ms / 92ms / 90ms / 92ms -> median 91ms (99), avg jitter 2ms (100) => ~95 pts
	for _, d := range []uint16{40, 180, 40, 180} {
		delay := d
		g.history.Probe(context.Background(), "jittery", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return delay, nil })
	}
	for _, d := range []uint16{90, 92, 90, 92} {
		delay := d
		g.history.Probe(context.Background(), "steady", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return delay, nil })
	}
	g.selectedOutboundTCP.Store(nil)
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "steady" {
		t.Fatalf("expected all-unmeasured URLTest to score steady over jittery, got %v (ok=%v)", got, ok)
	}

	// LoadBalance with zero bandwidth samples still eliminates low-scoring node (>25 pts below best)
	// and weights higher-scoring healthy nodes.
	lb, _ := balanceFixture(t, 3)
	lb.history = urltest.NewHistoryStorage()
	lb.bandwidthEnabled = true
	now := time.Now()
	lb.members[0].state, lb.members[0].checked, lb.members[0].delay = balanceHealthy, now, 40
	lb.members[0].quality = urltest.ProbeQuality{Delay: 40, Jitter: 2, HasJitter: true} // 96 pts
	lb.members[1].state, lb.members[1].checked, lb.members[1].delay = balanceHealthy, now, 250
	lb.members[1].quality = urltest.ProbeQuality{Delay: 250, Jitter: 45, HasJitter: true} // 79 pts
	lb.members[2].state, lb.members[2].checked, lb.members[2].delay = balanceHealthy, now, 450
	lb.members[2].quality = urltest.ProbeQuality{Delay: 450, Jitter: 100, HasJitter: true} // 53 pts (eliminated)
	counts := [3]int{}
	for range 20 {
		idx, _, _ := lb.reserve("tcp", nil)
		counts[idx]++
	}
	if counts[2] != 0 || counts[0] <= counts[1] || counts[1] == 0 {
		t.Fatalf("expected all-unmeasured LB to eliminate poor node and skew weights (0>1>0, 2=0), got %v", counts)
	}
}

func TestOpenBoxBandwidthURLTestSevereDropBypassesHold(t *testing.T) {
	a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
	s := recoveryGroup(t, a, b)
	g := s.group
	g.bandwidthEnabled = true
	seedRecovery(s, "a", g.ProbeLink())
	seedRecovery(s, "b", g.ProbeLink())
	now := time.Now()
	state := g.history.Bandwidth()
	state.Replace(map[string]urltest.BandwidthSample{
		"a": {Mbps: 3, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	g.selectedOutboundTCP.Store(a)
	g.bandwidthSince[0] = now
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "b" {
		t.Fatalf("severe quality gap should bypass 1m hold, got %v ok=%v", got, ok)
	}
}

func TestOpenBoxBandwidthURLTestMinorScoreJitterDoesNotSwitchAndPreservesBusinessConn(t *testing.T) {
	a, b, c := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}, &recoveryLeaf{tag: "c"}
	s := recoveryGroup(t, a, b, c)
	s.bandwidthEnabled = true
	g := s.group
	g.bandwidthEnabled = true
	g.interruptExternalConnections = true
	for _, tag := range []string{"a", "b", "c"} {
		seedRecovery(s, tag, g.ProbeLink())
	}
	now := time.Now()
	state := g.history.Bandwidth()
	// 200 Mbps (score ~97) vs 225 Mbps (score ~98 -> 1 point difference): should NOT churn after 1m hold.
	state.Replace(map[string]urltest.BandwidthSample{
		"a": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 225, At: now.UnixMilli(), PeriodMs: 7200000},
		"c": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	g.selectedOutboundTCP.Store(a)
	g.bandwidthSince[0] = now.Add(-2 * time.Minute)
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "a" {
		t.Fatalf("1-point score jitter caused unnecessary switch to %v", got)
	}

	// Active businessPreference winner on leaf c must survive default switch from a to b.
	s.business = newBusinessPreference(nil, 24)
	g.business = s.business
	key := businessTarget{M.ParseSocksaddr("keepalive.example:443"), 4}
	s.business.record(key, a, now.Add(-20*time.Second), 250*time.Millisecond)
	s.business.record(key, a, now.Add(-10*time.Second), 250*time.Millisecond)
	s.business.record(key, c, now.Add(-20*time.Second), 40*time.Millisecond)
	s.business.record(key, c, now.Add(-10*time.Second), 40*time.Millisecond)
	if winner, _ := s.business.chooseCandidates(key, a, []adapter.Outbound{a, b, c}, now); winner != c {
		t.Fatalf("expected c as business winner, got %v", winner)
	}
	connA1, connA2 := net.Pipe()
	defer connA1.Close()
	defer connA2.Close()
	connC1, connC2 := net.Pipe()
	defer connC1.Close()
	defer connC2.Close()
	wrappedA := g.attachLeafConn("a", connA1, true)
	wrappedC := g.attachLeafConn("c", connC1, true)
	g.selectedOutboundUDP.Store(nil)
	state.Replace(map[string]urltest.BandwidthSample{
		"a": {Mbps: 3, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"c": {Mbps: 60, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	g.performUpdateCheck()
	if s.Selected(N.NetworkTCP) != b {
		t.Fatal("expected b to win before testing the displaced connections")
	}
	assertRankedStreamAlive(t, wrappedA, connA2)
	g.history.DeleteURLTestHistory("a")
	g.performUpdateCheck()
	_ = connA2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := connA2.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected confirmed loss of a to close its stream, got %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := wrappedC.Write([]byte("ok")); done <- err }()
	buf := make([]byte, 2)
	_ = connC2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := io.ReadFull(connC2, buf); err != nil || string(buf) != "ok" {
		t.Fatalf("healthy businessPreference winner c connection was interrupted: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = wrappedA.Close()
	_ = wrappedC.Close()

	// Active keepTCP (such as a nested LoadBalance tag not directly in leaf history) must never self-interrupt.
	lb1, lb2 := net.Pipe()
	defer lb1.Close()
	defer lb2.Close()
	wrappedLB := g.attachLeafConn("nested-lb", lb1, true)
	g.interruptStaleLeaves("nested-lb", "nested-lb")
	doneLB := make(chan error, 1)
	go func() { _, err := wrappedLB.Write([]byte("lb")); doneLB <- err }()
	bufLB := make([]byte, 2)
	_ = lb2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := io.ReadFull(lb2, bufLB); err != nil || string(bufLB) != "lb" {
		t.Fatalf("current keepTCP nested-lb connection was self-interrupted: %v", err)
	}
	if err := <-doneLB; err != nil {
		t.Fatal(err)
	}
	_ = wrappedLB.Close()
}

func TestOpenBoxBandwidthURLTestUnmeasuredNeverHijacksMeasuredAndFallsBackSafely(t *testing.T) {
	measured := &recoveryLeaf{tag: "hk-measured"}
	unmeasured := &recoveryLeaf{tag: "hk-unmeasured"}
	failedBW := &recoveryLeaf{tag: "hk-failed-bw"}
	// Put failedBW and unmeasured before measured in group order to ensure order cannot bypass tiering.
	s := recoveryGroup(t, failedBW, unmeasured, measured)
	s.bandwidthEnabled = true
	g := s.group
	g.bandwidthEnabled = true
	for tag, delay := range map[string]uint16{
		"hk-measured":   160,
		"hk-unmeasured": 94,
		"hk-failed-bw":  25,
	} {
		g.history.Probe(context.Background(), tag, g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) {
			return delay, nil
		})
	}
	now := time.Now()
	state := g.history.Bandwidth()
	state.Replace(map[string]urltest.BandwidthSample{
		"hk-measured": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	state.SetFailed(map[string]urltest.BandwidthSample{
		"hk-failed-bw": {At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Even if current was cold-started on unmeasured within the 60s hold, measured takes over immediately.
	g.selectedOutboundTCP.Store(unmeasured)
	g.bandwidthSince[0] = now
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "hk-measured" {
		t.Fatalf("unmeasured or failed node hijacked measured Now(): got %v ok=%v", got, ok)
	}

	// BusinessPreference on URLTest: unmeasured with fast 20ms RTT cannot win performance over measured,
	// while reliability escape chooses unmeasured ahead of failed-bw even though failed-bw is listed first.
	s.business = newBusinessPreference(nil, 24)
	g.business = s.business
	perfKey := businessTarget{M.ParseSocksaddr("perf-urltest.example:443"), 0}
	for _, age := range []int{25, 10} {
		at := now.Add(-time.Duration(age) * time.Second)
		s.business.record(perfKey, measured, at, 200*time.Millisecond)
		s.business.record(perfKey, unmeasured, at, 20*time.Millisecond)
	}
	var dialTag string
	for _, leaf := range []*recoveryLeaf{measured, unmeasured, failedBW} {
		tag := leaf.tag
		leaf.dial = func(context.Context) (net.Conn, error) {
			dialTag = tag
			left, right := net.Pipe()
			go func() { _ = right.Close() }()
			return left, nil
		}
	}
	meta := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{s, measured}}
	conn, err := s.DialContextWithFallback(adapter.WithContext(context.Background(), &meta), "tcp", perfKey.address, measured)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if dialTag != "hk-measured" {
		t.Fatalf("unmeasured node stole URLTest businessPerformance from measured primary: dialed %s", dialTag)
	}

	escKey := businessTarget{M.ParseSocksaddr("escape-urltest.example:443"), 0}
	s.business.record(escKey, measured, now.Add(-4*time.Second), 0)
	s.business.record(escKey, measured, now.Add(-2*time.Second), 0)
	metaEsc := adapter.InboundContext{Inbound: "tun-in", OutboundChain: []adapter.Outbound{s, measured}}
	connEsc, err := s.DialContextWithFallback(adapter.WithContext(context.Background(), &metaEsc), "tcp", escKey.address, measured)
	if err != nil {
		t.Fatal(err)
	}
	_ = connEsc.Close()
	if dialTag != "hk-unmeasured" {
		t.Fatalf("expected URLTest reliability escape to pick unmeasured ahead of failed-bw, dialed %s", dialTag)
	}

	// When measured goes down, URLTest falls back to unmeasured (ahead of lower-latency failed-bw).
	g.history.DeleteURLTestHistory("hk-measured")
	g.history.Probe(context.Background(), "hk-measured", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) {
		return 0, errors.New("down")
	})
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "hk-unmeasured" {
		t.Fatalf("expected fallback to unmeasured ahead of failed-bw when measured is down, got %v ok=%v", got, ok)
	}

	// When unmeasured also goes down, failed-bw still serves as last-resort fallback (never nil/outage).
	g.history.DeleteURLTestHistory("hk-unmeasured")
	g.history.Probe(context.Background(), "hk-unmeasured", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) {
		return 0, errors.New("down")
	})
	if got, ok := g.Select("tcp"); !ok || got.Tag() != "hk-failed-bw" {
		t.Fatalf("expected last-resort fallback to failed-bw when measured and unmeasured are down, got %v ok=%v", got, ok)
	}
}

func TestOpenBoxBandwidthColdStartDeadUnknownNeverHijacksHealthy(t *testing.T) {
	now := time.Now()
	nowMs := now.UnixMilli()

	// 1. LoadBalance (96 nodes): 3 confirmed healthy nodes (0..2, Tier-0/Tier-1) exist while
	// 53 Tier-2 nodes (including dead high-bandwidth node-40) are still unprobed (balanceUnknown).
	// Real traffic MUST stay on confirmed healthy nodes (never hijacked by unprobed dead node-40),
	// while node-40 gets forceCheck promoted immediately and takes over ONLY once its probe succeeds!
	lb, _ := balanceFixture(t, 96)
	lb.history = urltest.NewHistoryStorage()
	defer lb.history.Close()
	lb.bandwidthEnabled = true
	samples := map[string]urltest.BandwidthSample{}
	failed := map[string]urltest.BandwidthSample{}
	for i := 0; i < 3; i++ {
		lb.members[i].state = balanceHealthy
		lb.members[i].checked = now
		lb.members[i].delay = 20
		failed[lb.members[i].outbound.Tag()] = urltest.BandwidthSample{At: nowMs, PeriodMs: 7200000}
	}
	for i := 3; i < 56; i++ {
		mbps := 20.0 + float64(i)
		fw := 0.0
		if i == 40 {
			mbps = 300
		} else if i == 41 {
			mbps = 300
			fw = 2.0
		}
		samples[lb.members[i].outbound.Tag()] = urltest.BandwidthSample{Mbps: mbps, At: nowMs, PeriodMs: 7200000, FailWeight: fw}
	}
	lb.history.Bandwidth().Replace(samples)
	lb.history.Bandwidth().SetFailed(failed)

	pickedIdx, pickedOut, _ := lb.reserve("tcp", map[int]bool{})
	if pickedIdx < 0 || pickedIdx >= 3 {
		t.Fatalf("unprobed unknown node hijacked confirmed healthy LB traffic: idx=%d tag=%v", pickedIdx, pickedOut)
	}
	if !lb.members[40].forceCheck {
		t.Fatal("LB did not fast-track urgent probe (forceCheck) for top unprobed high-bandwidth node-40")
	}
	lb.release(pickedIdx, "tcp", false)

	// Once node-40 completes its probe and becomes confirmed healthy, it immediately takes over traffic.
	lb.members[40].state = balanceHealthy
	lb.members[40].checked = now
	lb.members[40].delay = 30
	lb.members[40].forceCheck = false
	promotedIdx, _, _ := lb.reserve("tcp", map[int]bool{})
	if promotedIdx != 40 {
		t.Fatalf("verified healthy Tier-2 node-40 did not take over LB traffic, got idx=%d", promotedIdx)
	}
	lb.release(promotedIdx, "tcp", false)

	// Reset node-40 back to unknown and verify check ordering + pure cold-start fallback (0 healthy nodes).
	lb.members[40].state = balanceUnknown
	lb.members[40].checked = time.Time{}
	if gotOrder := lb.memberCheckOrderLocked(&lb.members[0], now); gotOrder != 4 {
		t.Fatalf("expected download-failed LB member order 4, got %d", gotOrder)
	}
	if gotOrder := lb.memberCheckOrderLocked(&lb.members[60], now); gotOrder != 3 {
		t.Fatalf("expected cold unmeasured LB member order 3, got %d", gotOrder)
	}
	if nextIdx, _ := lb.reserveCheck(now); nextIdx != 40 {
		t.Fatalf("expected reserveCheck to probe highest-bandwidth node-40 first, got %d", nextIdx)
	}
	lb.members[40].checking = false

	// When NO confirmed healthy node is untried (all known 0..2 tried or 0 healthy), safely fall back
	// to highest-tier unknown (Tier-2 node-40 -> Tier-1 56..95).
	triedKnown := map[int]bool{0: true, 1: true, 2: true}
	coldIdx, _, _ := lb.reserve("tcp", triedKnown)
	if coldIdx != 40 {
		t.Fatalf("expected fallback to Tier-2 unknown node-40 when no healthy node remains, got idx=%d", coldIdx)
	}
	lb.release(coldIdx, "tcp", false)

	triedKnownAndT2 := map[int]bool{0: true, 1: true, 2: true}
	for i := 3; i < 56; i++ {
		triedKnownAndT2[i] = true
	}
	t1Idx, _, _ := lb.reserve("tcp", triedKnownAndT2)
	if t1Idx < 56 || t1Idx >= 96 {
		t.Fatalf("expected fallback to Tier-1 unknown when all known and Tier-2 unknown tried, got idx=%d", t1Idx)
	}
	lb.release(t1Idx, "tcp", false)

	// 2. URLTest (96 nodes): confirmed healthy nodes exist while dead high-bandwidth ut-node-40 is unknown.
	leaves := make([]*recoveryLeaf, 96)
	utSamples := map[string]urltest.BandwidthSample{}
	utFailed := map[string]urltest.BandwidthSample{}
	for i := 0; i < 96; i++ {
		tag := fmt.Sprintf("ut-node-%02d", i)
		idx := i
		leaves[i] = &recoveryLeaf{tag: tag, dial: func(context.Context) (net.Conn, error) {
			if idx == 40 {
				return nil, errors.New("dead-unknown-node")
			}
			left, right := net.Pipe()
			go func() { _ = right.Close() }()
			return left, nil
		}}
		if i < 3 {
			utFailed[tag] = urltest.BandwidthSample{At: nowMs, PeriodMs: 7200000}
		} else if i < 56 {
			mbps := 20.0 + float64(i)
			fw := 0.0
			if i == 40 {
				mbps = 300
			} else if i == 41 {
				mbps = 260
			} else if i == 42 {
				mbps = 300
				fw = 2.0
			}
			utSamples[tag] = urltest.BandwidthSample{Mbps: mbps, At: nowMs, PeriodMs: 7200000, FailWeight: fw}
		}
	}
	s := recoveryGroup(t, leaves...)
	s.bandwidthEnabled = true
	g := s.group
	g.bandwidthEnabled = true
	g.history.Bandwidth().Enable()
	g.history.Bandwidth().Replace(utSamples)
	g.history.Bandwidth().SetFailed(utFailed)
	for i := 0; i < 3; i++ {
		g.history.Probe(context.Background(), leaves[i].tag, g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 20, nil })
	}

	// Must select confirmed healthy node (00..02), NEVER dead unprobed ut-node-40!
	selected, ok := g.Select("tcp")
	if !ok || !strings.HasPrefix(selected.Tag(), "ut-node-0") {
		t.Fatalf("cold-start URLTest allowed unprobed node to hijack confirmed healthy traffic: got %v (ok=%v)", selected, ok)
	}
	// Dial backup also prefers confirmed healthy nodes over unprobed dead nodes.
	backup := g.dialBackup(selected)
	if backup == nil || !strings.HasPrefix(backup.Tag(), "ut-node-0") {
		t.Fatalf("URLTest dialBackup chose unprobed node ahead of confirmed healthy backup: got %v", backup)
	}
	// Once ut-node-41 passes its health probe, it immediately takes over traffic (bypassing hold).
	g.history.Probe(context.Background(), "ut-node-41", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 30, nil })
	selectedAfter, ok := g.Select("tcp")
	if !ok || selectedAfter.Tag() != "ut-node-41" {
		t.Fatalf("verified healthy Tier-2 ut-node-41 did not take over after probe passed: got %v (ok=%v)", selectedAfter, ok)
	}

	// Pure cold start (0 confirmed healthy nodes): falls back to top Tier-2 unknown without locking hold.
	sCold := recoveryGroup(t, leaves...)
	sCold.bandwidthEnabled = true
	gCold := sCold.group
	gCold.bandwidthEnabled = true
	gCold.history.Bandwidth().Enable()
	gCold.history.Bandwidth().Replace(utSamples)
	gCold.history.Bandwidth().SetFailed(utFailed)
	coldSel, coldOK := gCold.Select("tcp")
	if !coldOK || coldSel.Tag() != "ut-node-40" {
		t.Fatalf("pure cold-start URLTest (0 healthy) picked %v (ok=%v), want ut-node-40", coldSel, coldOK)
	}
	if !gCold.bandwidthSince[0].IsZero() {
		t.Fatal("pure cold-start unprobed URLTest pick should not lock 60s hold timer")
	}
}

type cycleOutboundGroup struct {
	adapter.OutboundGroup
	tag  string
	next adapter.Outbound
}

func (c *cycleOutboundGroup) Tag() string                      { return c.tag }
func (c *cycleOutboundGroup) Selected(string) adapter.Outbound { return c.next }

func tcpOnlyURLTest(t *testing.T, tag string, h *urltest.HistoryStorage, m *isolationManager, leaves ...*recoveryLeaf) *URLTest {
	t.Helper()
	g := &URLTestGroup{
		ctx:                          context.Background(),
		history:                      h,
		outbound:                     m,
		link:                         "http://probe.example/tcp-only",
		interval:                     time.Hour,
		tolerance:                    50,
		interruptGroup:               interrupt.NewGroup(),
		interruptExternalConnections: true,
	}
	g.started.Store(true)
	for _, o := range leaves {
		m.leaves[o.tag] = o
		g.outbounds = append(g.outbounds, o)
	}
	g.selectedOutboundTCP.Store(leaves[0])
	// Pure TCP-only group (like HTTP outbounds): selectedOutboundUDP stays nil.
	g.selectedOutboundUDP.Store(nil)
	s := &URLTest{
		Adapter: O.NewAdapter("urltest", tag, []string{N.NetworkTCP, N.NetworkUDP}, nil),
		group:   g,
		logger:  log.NewNOPFactory().NewLogger(tag),
	}
	m.leaves[tag] = s
	return s
}

func TestOpenBoxBandwidthTCPOnlyURLTestSwitchAndReselect(t *testing.T) {
	h := urltest.NewHistoryStorage()
	t.Cleanup(func() { h.Close() })
	m := &isolationManager{leaves: map[string]adapter.Outbound{}}
	a := &recoveryLeaf{tag: "http-a", dial: downRecovery}
	b := &recoveryLeaf{tag: "http-b", dial: downRecovery}
	s := tcpOnlyURLTest(t, "tcp-only-ut", h, m, a, b)
	g := s.group

	if got, ok := g.Select(N.NetworkUDP); got != nil || ok {
		t.Fatalf("expected pure TCP-only group UDP Select to return nil/false, got %v/%v", got, ok)
	}
	// Attach a TCP leaf connection on http-a so switching a -> b exercises interruptStaleLeaves with selectedOutboundUDP == nil.
	connA1, connA2 := net.Pipe()
	defer connA1.Close()
	defer connA2.Close()
	wrappedA := g.attachLeafConn("http-a", connA1, true)
	defer wrappedA.Close()

	h.Probe(context.Background(), "http-a", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 200, nil })
	h.Probe(context.Background(), "http-b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 20, nil })

	// Issue #1007 main crash path: TCP switches A -> B while selectedOutboundUDP == nil.
	g.performUpdateCheck()
	if g.selectedOutboundTCP.Load() != b || g.selectedOutboundUDP.Load() != nil {
		t.Fatalf("expected switch to http-b with nil UDP, got tcp=%v udp=%v", g.selectedOutboundTCP.Load(), g.selectedOutboundUDP.Load())
	}
	assertRankedStreamAlive(t, wrappedA, connA2)
	h.DeleteURLTestHistory("http-a")
	g.performUpdateCheck()
	_ = connA2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := connA2.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected confirmed loss of http-a to close its stream, got %v", err)
	}
	if tags := g.SelectedTags(); !slices.Equal(tags, []string{"http-b"}) {
		t.Fatalf("unexpected SelectedTags for TCP-only group: %v", tags)
	}

	// Switch back B -> A via Reselect() while selectedOutboundUDP stays nil.
	h.Probe(context.Background(), "http-b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 220, nil })
	h.Probe(context.Background(), "http-a", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 10, nil })
	g.Reselect()
	if g.selectedOutboundTCP.Load() != a || g.selectedOutboundUDP.Load() != nil {
		t.Fatalf("expected Reselect back to http-a with nil UDP, got tcp=%v udp=%v", g.selectedOutboundTCP.Load(), g.selectedOutboundUDP.Load())
	}
	// Calling confirmFailure with nil outbound must safely no-op without panic or empty-tag history mutation.
	g.confirmFailure(nil, N.NetworkUDP)
	if h.Confirming("", g.ProbeLink()) {
		t.Fatal("nil confirmFailure registered an empty-tag confirmation")
	}
}

func TestOpenBoxBandwidthRealTagNilNestedAndCycle(t *testing.T) {
	if got := RealTag(nil, N.NetworkUDP); got != "" {
		t.Fatalf("RealTag(nil, udp) = %q, want empty", got)
	}
	if got := RealTag(nil, N.NetworkTCP); got != "" {
		t.Fatalf("RealTag(nil, tcp) = %q, want empty", got)
	}

	h := urltest.NewHistoryStorage()
	t.Cleanup(func() { h.Close() })
	m := &isolationManager{leaves: map[string]adapter.Outbound{}}
	a := &recoveryLeaf{tag: "http-a", dial: downRecovery}
	b := &recoveryLeaf{tag: "http-b", dial: downRecovery}
	sub := tcpOnlyURLTest(t, "sub-tcp-only", h, m, a, b)

	sel := &Selector{
		Adapter: O.NewAdapter("selector", "policy-sel", nil, []string{"sub-tcp-only"}),
		tags:    []string{"sub-tcp-only"},
	}
	sel.selected.Store(sub)
	m.leaves["policy-sel"] = sel

	if got := RealTag(sel, N.NetworkTCP); got != "http-a" {
		t.Fatalf("RealTag(selector->tcpOnly, tcp) = %q, want http-a", got)
	}
	if got := RealTag(sel, N.NetworkUDP); got != "" {
		t.Fatalf("RealTag(selector->tcpOnly, udp) = %q, want empty", got)
	}

	// Outer URLTestGroup wrapping a Selector -> pure TCP-only URLTest:
	// Selector.Network() delegates to sub.Network() which advertises [tcp, udp],
	// so outer.selectedOutboundUDP can hold sel whose RealTag(..., udp) is "".
	outer := &URLTestGroup{
		ctx:            context.Background(),
		history:        h,
		outbound:       m,
		outbounds:      []adapter.Outbound{sel, b},
		link:           sub.group.link,
		interval:       time.Hour,
		tolerance:      50,
		interruptGroup: interrupt.NewGroup(),
	}
	outer.started.Store(true)
	outer.selectedOutboundTCP.Store(sel)
	outer.selectedOutboundUDP.Store(sel)
	h.Probe(context.Background(), "http-a", outer.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 30, nil })
	h.Probe(context.Background(), "http-b", outer.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 100, nil })
	if tags := outer.SelectedTags(); !slices.Equal(tags, []string{"http-a"}) {
		t.Fatalf("outer SelectedTags leaked empty UDP tag: %v", tags)
	}
	outer.confirmFailure(sel, N.NetworkUDP)
	if h.Confirming("", outer.ProbeLink()) {
		t.Fatal("nested UDP confirmFailure registered empty-tag confirmation")
	}
	outer.Reselect()
	if outer.selectedOutboundTCP.Load() != sel {
		t.Fatalf("unexpected outer TCP selection after Reselect: %v", outer.selectedOutboundTCP.Load())
	}

	// Cyclic outbound group graph must terminate cleanly via depth limit and return "".
	cycA := &cycleOutboundGroup{tag: "cyc-a"}
	cycB := &cycleOutboundGroup{tag: "cyc-b", next: cycA}
	cycA.next = cycB
	if got := RealTag(cycA, N.NetworkTCP); got != "" {
		t.Fatalf("RealTag(cycle, tcp) = %q, want empty", got)
	}
}

func TestOpenBoxBandwidthConfirmReselectAllTCPOnly(t *testing.T) {
	oldDelay := urltest.ConfirmDelay
	urltest.ConfirmDelay = 20 * time.Millisecond
	t.Cleanup(func() { urltest.ConfirmDelay = oldDelay })

	h := urltest.NewHistoryStorage()
	t.Cleanup(func() { h.Close() })
	m := &isolationManager{leaves: map[string]adapter.Outbound{}}
	a := &recoveryLeaf{tag: "http-a", dial: downRecovery}
	b := &recoveryLeaf{tag: "http-b", dial: downRecovery}
	primary := tcpOnlyURLTest(t, "tcp-only-primary", h, m, a, b)
	peer := tcpOnlyURLTest(t, "tcp-only-peer", h, m, a, b)

	// Seed healthy history for both leaves so both pure TCP-only groups start on http-a.
	h.Probe(context.Background(), "http-a", primary.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 40, nil })
	h.Probe(context.Background(), "http-b", primary.group.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 80, nil })

	defer h.RegisterGroup(primary.group)()
	defer h.RegisterGroup(peer.group)()

	// Trigger confirmation failure on http-a; after ConfirmDelay fails, confirm.go calls
	// reselectAll(), which invokes Reselect()->performUpdateCheck() on both pure TCP-only groups.
	primary.ConfirmFailure(a, N.NetworkTCP)
	if !h.Confirming("http-a", primary.group.ProbeLink()) {
		t.Fatal("expected confirmation to be scheduled for http-a")
	}
	deadline := time.Now().Add(3 * time.Second)
	for h.Confirming("http-a", primary.group.ProbeLink()) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.Confirming("http-a", primary.group.ProbeLink()) {
		t.Fatal("confirmation for http-a did not finish in time")
	}
	if primary.Selected(N.NetworkTCP) != b || primary.group.selectedOutboundUDP.Load() != nil {
		t.Fatalf("primary TCP-only group did not safely switch to http-b: tcp=%v udp=%v", primary.Selected(N.NetworkTCP), primary.group.selectedOutboundUDP.Load())
	}
	if peer.Selected(N.NetworkTCP) != b || peer.group.selectedOutboundUDP.Load() != nil {
		t.Fatalf("peer TCP-only group did not safely switch to http-b via reselectAll: tcp=%v udp=%v", peer.Selected(N.NetworkTCP), peer.group.selectedOutboundUDP.Load())
	}
	if a.calls.Load() != 1 {
		t.Fatalf("expected 1 confirmation probe on http-a, got %d", a.calls.Load())
	}
}

func TestOpenBoxBandwidthLoadBalancePreferDoesNotNestProbeLock(t *testing.T) {
	oldSpacing := urltest.ProbeSpacing
	urltest.ProbeSpacing = 0
	t.Cleanup(func() { urltest.ProbeSpacing = oldSpacing })

	s, leaves := balanceFixture(t, 4)
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.bandwidthEnabled = true
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	now := time.Now()
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = uint32(30 + i*10)
		s.members[i].quality = urltest.ProbeQuality{Delay: float64(30 + i*10), Jitter: 2, HasJitter: true}
	}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 260, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 240, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-3": {Mbps: 220, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	key := businessTarget{M.ParseSocksaddr("lock-order.example:443"), 4}
	for _, ago := range []int{20, 8} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s.business.record(key, leaves[0], at, 150*time.Millisecond)
		s.business.record(key, leaves[1], at, 30*time.Millisecond)
	}

	// Run concurrent reserveBusiness (which invokes bw.PickWithPreference -> preferBusinessWithScoresLocked)
	// alongside continuous Probe writes to verify zero lock-order deadlocks or races.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 80; n++ {
				sel := balanceBusinessSelection{target: key, observe: true, choose: true}
				idx, member, _ := s.reserveBusiness(N.NetworkTCP, nil, &sel, key.address)
				if member == nil || idx < 0 {
					t.Error("reserveBusiness returned nil member")
					return
				}
				s.release(idx, N.NetworkTCP, false)
			}
		}()
	}
	for g := 0; g < 2; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 40; n++ {
				tag := fmt.Sprintf("node-%d", (n+g)%4)
				s.history.Probe(context.Background(), tag, s.link, time.Hour, true, func(context.Context) (uint16, error) {
					return 25, nil
				})
			}
		}()
	}
	wg.Wait()
}

func assertRankedStreamAlive(t *testing.T, conn, peer net.Conn) {
	t.Helper()
	done := make(chan error, 1)
	go func() { _, err := conn.Write([]byte("ok")); done <- err }()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var data [2]byte
	if _, err := io.ReadFull(peer, data[:]); err != nil || string(data[:]) != "ok" {
		t.Fatalf("ranking change interrupted healthy flow: %q %v", data, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOpenBoxBandwidthRetainedLeafRequiresConfirmedFailureAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &recoveryLeaf{tag: "a"}, &recoveryLeaf{tag: "b"}
		s := recoveryGroup(t, a, b)
		g := s.group
		g.selectedOutboundUDP.Store(nil)
		g.interruptExternalConnections = true
		h := g.history
		defer h.Close()
		defer h.RegisterGroup(g)()
		open := func(tag string, external bool) (net.Conn, net.Conn) {
			c, peer := net.Pipe()
			wrapped := g.attachLeafConn(tag, c, external)
			t.Cleanup(func() { wrapped.Close(); peer.Close() })
			return wrapped, peer
		}
		old, peer := open("a", true)
		unknown, unknownPeer := open("unknown", true)
		winner, winnerPeer := open("b", true)
		if !h.Failed("unknown", g.ProbeLink(), func(context.Context) (uint16, error) {
			return 0, errors.New("never passed")
		}) {
			t.Fatal("missing confirmation for unmeasured leaf")
		}
		seedRecovery(s, "a", g.ProbeLink())
		h.Probe(context.Background(), "b", g.ProbeLink(), time.Hour, true, func(context.Context) (uint16, error) { return 1, nil })
		g.performUpdateCheck()
		if s.Selected(N.NetworkTCP) != b || len(g.retainedLeaves) != 1 || g.retainedLeaves["a"] == nil {
			t.Fatal("expected only displaced healthy a to be tracked")
		}
		internal, internalPeer := open("a", false)
		g.performUpdateCheck()
		assertRankedStreamAlive(t, old, peer)
		assertRankedStreamAlive(t, unknown, unknownPeer)
		assertRankedStreamAlive(t, internal, internalPeer)
		// Cancel the unrelated confirmation before taking b offline. Its
		// reselect could otherwise restore a while a still has its pass.
		h.DeleteURLTestHistory("unknown")
		if !h.Failed("a", g.ProbeLink(), func(context.Context) (uint16, error) {
			return 0, errors.New("confirmed offline")
		}) {
			t.Fatal("displaced live leaf did not get confirmation")
		}
		g.performUpdateCheck()
		assertRankedStreamAlive(t, old, peer)
		h.DeleteURLTestHistory("b")
		time.Sleep(urltest.ConfirmDelay + time.Second)
		synctest.Wait()
		if h.Confirming("a", g.ProbeLink()) || h.LoadProbeHistory("a", g.ProbeLink()) != nil {
			t.Fatal("failure not confirmed")
		}
		if s.Selected(N.NetworkTCP) != b {
			t.Fatal("winner changed during the no-alternative interval")
		}
		assertRankedStreamAlive(t, old, peer) // no healthy alternative
		seedRecovery(s, "b", g.ProbeLink())
		g.performUpdateCheck()
		if len(g.retainedLeaves) != 0 || s.Selected(N.NetworkTCP) != b {
			t.Fatal("did not retire a with unchanged winner b")
		}
		_ = peer.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("confirmed failed a stayed open: %v", err)
		}
		assertRankedStreamAlive(t, internal, internalPeer)
		assertRankedStreamAlive(t, unknown, unknownPeer)
		assertRankedStreamAlive(t, winner, winnerPeer)
	})
}
