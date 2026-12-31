package urltest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/sing-box/option"
)

func TestOpenBoxProbeQualityUsesRecentScopedSuccesses(t *testing.T) {
	s := NewHistoryStorage()
	s.Bandwidth().Enable()
	ctx := context.Background()
	link := "https://a.test"
	for _, delay := range []uint16{500, 500, 100, 101, 102, 103, 104, 105, 106, 107, 108, 109} {
		s.Probe(ctx, "node", link, 0, true, func(context.Context) (uint16, error) { return delay, nil })
	}
	s.Probe(ctx, "node", link, 0, true, func(context.Context) (uint16, error) { return 0, errors.New("unreachable") })
	s.Probe(ctx, "node", link, 0, true, func(context.Context) (uint16, error) { return 120, nil })
	s.Probe(ctx, "node", link, 0, true, func(context.Context) (uint16, error) { return 121, nil })
	now := time.Now()
	if got := s.LoadProbeQuality("node", link, now); got != (ProbeQuality{Delay: 106.5, Jitter: 1, HasJitter: true}) {
		t.Fatalf("recent quality = %+v", got)
	}
	if got := s.LoadProbeQuality("node", "https://b.test", now); got != (ProbeQuality{}) {
		t.Fatalf("different test condition leaked history: %+v", got)
	}
	if got := s.LoadProbeQuality("node", link, now.Add(24*time.Hour)); got != (ProbeQuality{}) {
		t.Fatalf("expired history survived: %+v", got)
	}
}

func TestOpenBoxProbeQualityPenalizesRepeatedPacketLoss(t *testing.T) {
	s := NewHistoryStorage()
	defer s.Close()
	s.Bandwidth().Enable()
	ctx := context.Background()
	link := "https://loss.test"
	for _, delay := range []uint16{50, 0, 260, 0, 60, 0, 280} {
		if delay == 0 {
			s.Probe(ctx, "flaky", link, 0, true, func(context.Context) (uint16, error) { return 0, errors.New("timeout") })
		} else {
			s.Probe(ctx, "flaky", link, 0, true, func(context.Context) (uint16, error) { return delay, nil })
		}
	}
	for _, delay := range []uint16{90, 92, 91, 93} {
		s.Probe(ctx, "steady", link, 0, true, func(context.Context) (uint16, error) { return delay, nil })
	}
	now := time.Now()
	flaky := s.LoadProbeQuality("flaky", link, now)
	steady := s.LoadProbeQuality("steady", link, now)
	if flaky.Availability <= 0 || flaky.Availability >= 85 || !flaky.HasJitter || flaky.Jitter < 100 {
		t.Fatalf("expected packet-loss availability and cross-failure jitter, got %+v", flaky)
	}
	s.Bandwidth().Replace(map[string]BandwidthSample{
		"flaky":  {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"steady": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	scores, ok := s.Bandwidth().QualityScores(map[string]ProbeQuality{"flaky": flaky, "steady": steady}, now, nil)
	if !ok || scores["flaky"] >= scores["steady"]-25 {
		t.Fatalf("expected flaky node to score far below steady node: %+v", scores)
	}
}

func TestOpenBoxBandwidthQualityScoreAndExpiry(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	s.Replace(map[string]BandwidthSample{
		"a": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"b": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	probes := map[string]ProbeQuality{
		"a":       {Delay: 100, Jitter: 10, HasJitter: true},
		"b":       {Delay: 50, Jitter: 40, HasJitter: true},
		"unknown": {Delay: 100},
	}
	scores, ok := s.QualityScores(probes, now, nil)
	if !ok || scores["a"] != 99 || scores["b"] != 79 {
		t.Fatal(scores, ok)
	}
	if _, scored := scores["unknown"]; scored {
		t.Fatalf("unmeasured candidate borrowed median score while measured candidates exist: %v", scores)
	}
	// After bandwidth samples expire, QualityScores continues scoring all healthy
	// nodes with the fixed total-weight denominator (0.85x estimate for unmeasured
	// download) instead of dropping scoring, while expired bandwidth no longer inflates scores.
	expiredScores, expiredOK := s.QualityScores(probes, now.Add(4*time.Hour), nil)
	if !expiredOK || expiredScores["a"] != 94 || expiredScores["b"] != 89 || expiredScores["unknown"] != 64 {
		t.Fatalf("expired bandwidth fallback scores unexpected: %v (ok=%v)", expiredScores, expiredOK)
	}
	if _, ok := s.QualityScores(probes, now.Add(4*time.Hour), &option.NodeScoreWeights{Download: 100}); ok {
		t.Fatal("expired history still satisfies pure download-only scoring")
	}
	degraded := map[string]ProbeQuality{
		"steady": {Delay: 80, Jitter: 5, HasJitter: true},
		"lossy":  {Delay: 40, Jitter: 80, HasJitter: true, Availability: 55},
	}
	if coldScores, coldOK := s.QualityScores(degraded, now.Add(4*time.Hour), nil); !coldOK || coldScores["steady"] <= coldScores["lossy"]+30 {
		t.Fatalf("cold-start packet-loss fallback did not penalize lossy node: %v %v", coldScores, coldOK)
	}
	scores, ok = s.QualityScores(probes, now.Add(4*time.Hour), &option.NodeScoreWeights{Latency: 100})
	if !ok || scores["a"] != 98 || scores["b"] != 100 {
		t.Fatal("latency-only scoring depends on bandwidth or kept the old ranking", scores, ok)
	}
	jitterProbes := map[string]ProbeQuality{
		"a":       {Delay: 100, Jitter: 10, HasJitter: true},
		"peer":    {Delay: 50, Jitter: 20, HasJitter: true},
		"b":       {Delay: 50, Jitter: 100, HasJitter: true},
		"unknown": {Delay: 100},
	}
	weighted, ok := s.LoadBalanceWeights(jitterProbes, now, &option.NodeScoreWeights{Jitter: 100})
	if !ok || len(weighted) != 2 || weighted["a"] <= weighted["peer"] || weighted["b"] != 0 || weighted["unknown"] != 0 {
		t.Fatal("jitter-only load balancing failed to eliminate poor jitter node or scored an unmeasured node", weighted, ok)
	}
}

func TestOpenBoxBandwidthAtomicSharedReservations(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	tags := []string{}
	weights := map[string]float64{}
	for i := 0; i < 10; i++ {
		tag := fmt.Sprint(i)
		tags = append(tags, tag)
		weights[tag] = 50
	}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.Pick(tags, weights, "group") }()
	}
	wg.Wait()
	for _, tag := range tags {
		if s.active[tag] != 10 {
			t.Fatalf("parallel groups piled onto %s: %v", tag, s.active)
		}
	}
	if s.External("0", "group") != 0 {
		t.Fatal("own connections counted as external load")
	}
	s.Reserve("0", []string{"other"})
	if s.External("0", "group") != 1 {
		t.Fatal("external load missing")
	}
}

func TestOpenBoxBandwidthLoadBalancePreservesEqualCapacityAndEliminatesSlowNodes(t *testing.T) {
	// Equal-score peer nodes preserve full equal capacity.
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	peerDelays := []uint32{1, 1, 3, 4, 4, 4, 4, 4, 17, 3}
	samples := map[string]BandwidthSample{}
	latencies := map[string]ProbeQuality{}
	tags := []string{}
	for i, delay := range peerDelays {
		tag := fmt.Sprint(i)
		tags = append(tags, tag)
		latencies[tag] = ProbeQuality{Delay: float64(delay)}
		samples[tag] = BandwidthSample{Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000}
	}
	s.Replace(samples)
	weights, ok := s.LoadBalanceWeights(latencies, now, nil)
	if !ok {
		t.Fatal("fresh measurements ignored")
	}
	for range tags {
		if s.Pick(tags, weights, "balance") < 0 {
			t.Fatal("no healthy candidate")
		}
	}
	for _, tag := range tags {
		if s.active[tag] != 1 {
			t.Fatalf("RTT skew stranded equal bandwidth: latencies=%v active=%v weights=%v", peerDelays, s.active, weights)
		}
	}

	// Policy 1: significantly lower-scoring slow nodes (>25 pts below best) are
	// eliminated from normal balancing, while remaining available as fallback.
	s2 := NewHistoryStorage().Bandwidth()
	s2.Replace(map[string]BandwidthSample{
		"high":      {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"mid":       {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000},
		"throttled": {Mbps: 2, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	mixedProbes := map[string]ProbeQuality{
		"high":      {Delay: 30, Jitter: 3, HasJitter: true},
		"mid":       {Delay: 80, Jitter: 10, HasJitter: true},
		"throttled": {Delay: 250, Jitter: 45, HasJitter: true},
	}
	mixedWeights, ok := s2.LoadBalanceWeights(mixedProbes, now, nil)
	if !ok || mixedWeights["throttled"] != 0 || mixedWeights["high"] <= mixedWeights["mid"] {
		t.Fatalf("expected throttled node eliminated and high > mid weight, got %v (ok=%v)", mixedWeights, ok)
	}
	for range 20 {
		picked := s2.Pick([]string{"high", "mid", "throttled"}, mixedWeights, "balance")
		if picked == 2 {
			t.Fatal("eliminated slow node received normal load-balance traffic")
		}
	}
	// When top-tier nodes are unavailable/tried, the slow node still serves as fallback.
	fallbackWeights, ok := s2.LoadBalanceWeights(map[string]ProbeQuality{"throttled": mixedProbes["throttled"]}, now, nil)
	if !ok || fallbackWeights["throttled"] <= 0 {
		t.Fatalf("slow node could not act as all-down fallback: %v (ok=%v)", fallbackWeights, ok)
	}
}

func TestOpenBoxBandwidthLoadBalanceFavorsHigherQuality(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	s.Replace(map[string]BandwidthSample{"fast": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}, "slow": {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000}})
	w, _ := s.LoadBalanceWeights(map[string]ProbeQuality{"fast": {Delay: 100}, "slow": {Delay: 100}}, now, nil)
	for range 100 {
		s.Pick([]string{"fast", "slow"}, w, "balance")
	}
	if s.active["fast"] <= s.active["slow"] || s.active["slow"] == 0 {
		t.Fatal(s.active)
	}
	expiredW, expiredOK := s.LoadBalanceWeights(map[string]ProbeQuality{"fast": {Delay: 100}, "slow": {Delay: 100}}, now.Add(4*time.Hour), nil)
	if !expiredOK || expiredW["fast"] != expiredW["slow"] {
		t.Fatalf("expired sample still skewed balancing weights: %v (ok=%v)", expiredW, expiredOK)
	}
	if _, ok := s.LoadBalanceWeights(map[string]ProbeQuality{"fast": {Delay: 100}}, now.Add(4*time.Hour), &option.NodeScoreWeights{Download: 100}); ok {
		t.Fatal("expired sample still satisfies pure download-only balancing")
	}
}

func TestOpenBoxBandwidthAliasesShareLoad(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	s.SetAliases(map[string]string{"a": "same", "alias": "same", "b": "other"})
	s.Reserve("a", []string{"g1"})
	if s.External("alias", "g2") != 1 {
		t.Fatal("alias ignored existing load")
	}
	if s.External("alias", "g1") != 0 {
		t.Fatal("alias counted own traffic")
	}
	if got := s.Pick([]string{"alias", "b"}, map[string]float64{"alias": 50, "b": 50}, "g2"); got != 1 {
		t.Fatal("alias bypassed shared occupancy")
	}
	s.Release("a", []string{"g1"})
	s.Release("b", []string{"g2"})
	if len(s.active) != 0 || len(s.groups) != 0 {
		t.Fatal("released reservations retained")
	}
}

func TestOpenBoxBandwidthBusinessPreferenceSharesAtomicOccupancy(t *testing.T) {
	h := NewHistoryStorage()
	defer h.Close()
	s := h.Bandwidth()
	s.SetAliases(map[string]string{"a": "physical-a", "alias-a": "physical-a", "b": "physical-b", "c": "physical-c"})
	tags := []string{"a", "b", "c"}
	weights := map[string]float64{"a": 1.9, "b": 1.4, "c": 1}
	preferC := func(baseline int, eligible []int) int {
		for _, i := range eligible {
			if tags[i] == "c" {
				return i
			}
		}
		return baseline
	}
	if got := s.PickWithPreference(tags, weights, "one", preferC); got != 2 {
		t.Fatal("idle C not selectable", got)
	}
	if got := s.PickWithPreference(tags, weights, "two", preferC); got == 2 {
		t.Fatal("busy C won over idle candidates")
	}
	s.Release("c", []string{"one"})
	// The callback cannot forge an out-of-tier choice.
	s.Reserve("alias-a", []string{"external"})
	if got := s.PickWithPreference(tags, weights, "three", func(int, []int) int { return 0 }); got == 0 {
		t.Fatal("preference escaped alias occupancy guard")
	}
}

func TestOpenBoxBandwidthBusinessConcurrentReservationsStayBalanced(t *testing.T) {
	h := NewHistoryStorage()
	defer h.Close()
	s := h.Bandwidth()
	tags := []string{"a", "b", "c"}
	weights := map[string]float64{"a": 1, "b": 1, "c": 1}
	var wg sync.WaitGroup
	for i := 0; i < 90; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.PickWithPreference(tags, weights, "group", func(baseline int, eligible []int) int {
				for _, i := range eligible {
					if i == 2 {
						return i
					}
				}
				return baseline
			})
		}()
	}
	wg.Wait()
	s.access.Lock()
	defer s.access.Unlock()
	for _, tag := range tags {
		if s.active[tag] != 30 {
			t.Fatalf("unbalanced atomic preference: %v", s.active)
		}
	}
}

func TestOpenBoxBandwidthFailedProbeCannotBorrowMedianAndWeightedTierPreference(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	s.Replace(map[string]BandwidthSample{
		"good": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.SetFailed(map[string]BandwidthSample{
		"broken-bw": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	probes := map[string]ProbeQuality{
		"good":      {Delay: 100, Jitter: 10, HasJitter: true},
		"broken-bw": {Delay: 25, Jitter: 2, HasJitter: true},
		"unknown":   {Delay: 100, Jitter: 10, HasJitter: true},
	}
	scores, ok := s.QualityScores(probes, now, nil)
	if !ok {
		t.Fatal("expected quality scores")
	}
	if scores["good"] <= 0 {
		t.Fatalf("expected measured node to be scored: %v", scores)
	}
	if _, scored := scores["broken-bw"]; scored {
		t.Fatalf("failed bandwidth node should be excluded while measured candidates exist: %v", scores)
	}
	if _, scored := scores["unknown"]; scored {
		t.Fatalf("unmeasured node should not borrow median score while measured candidates exist: %v", scores)
	}

	// Weighted occupancy tier: when high-weight A has 4 active connections and
	// peer-tier B has 3 active connections (lower weighted load ratio 3/wB < 5/wA),
	// PickWithPreference must expose B in eligible so businessPreference keeps working.
	ws := NewHistoryStorage().Bandwidth()
	tags := []string{"a", "b"}
	weights := LoadBalanceWeightsFromScores(map[string]float64{"a": 95, "b": 82})
	for range 4 {
		ws.Reserve("a", []string{"lb"})
	}
	for range 3 {
		ws.Reserve("b", []string{"lb"})
	}
	picked := ws.PickWithPreference(tags, weights, "lb", func(baseline int, eligible []int) int {
		for _, i := range eligible {
			if tags[i] == "b" {
				return i
			}
		}
		return baseline
	})
	if picked != 1 {
		t.Fatalf("weighted steady-state blocked lower-ratio peer B from businessPreference tier: picked=%d weights=%v", picked, weights)
	}
}

func TestOpenBoxBandwidthThreeTierHierarchyAndFallbacks(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	s.Replace(map[string]BandwidthSample{
		"hk-m1": {Mbps: 240, At: now.UnixMilli(), PeriodMs: 7200000},
		"hk-m2": {Mbps: 160, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.SetFailed(map[string]BandwidthSample{
		"hk-failed": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	probes := map[string]ProbeQuality{
		"hk-m1":       {Delay: 155, Jitter: 5, HasJitter: true},
		"hk-m2":       {Delay: 165, Jitter: 5, HasJitter: true},
		"hk-unm-fast": {Delay: 94, Jitter: 5, HasJitter: true},
		"hk-unm-slow": {Delay: 374, Jitter: 25, HasJitter: true},
		"hk-failed":   {Delay: 25, Jitter: 2, HasJitter: true},
	}

	// Tier 1: while measured healthy nodes exist, neither low-latency nor high-latency
	// unmeasured nodes nor failed-bw nodes enter scores or LoadBalance weights — even
	// when download weight is small (e.g. 10%).
	for _, cfg := range []*option.NodeScoreWeights{nil, {Latency: 70, Download: 10, Jitter: 20}, {Download: 100}} {
		scores, ok := s.QualityScores(probes, now, cfg)
		if !ok || len(scores) != 2 || scores["hk-m1"] <= 0 || scores["hk-m2"] <= 0 {
			t.Fatalf("cfg=%+v expected only measured nodes scored, got %v (ok=%v)", cfg, scores, ok)
		}
		weights, ok := s.LoadBalanceWeights(probes, now, cfg)
		if !ok || weights["hk-unm-fast"] != 0 || weights["hk-unm-slow"] != 0 || weights["hk-failed"] != 0 {
			t.Fatalf("cfg=%+v unmeasured/failed nodes leaked into load-balance pool: %v (ok=%v)", cfg, weights, ok)
		}
	}

	// Tier 2: when all measured nodes are unavailable, unmeasured healthy nodes take
	// priority over explicitly failed-bandwidth nodes (including Download=100%).
	noMeasured := map[string]ProbeQuality{
		"hk-unm-fast": probes["hk-unm-fast"],
		"hk-unm-slow": probes["hk-unm-slow"],
		"hk-failed":   probes["hk-failed"],
	}
	for _, cfg := range []*option.NodeScoreWeights{nil, {Download: 100}, {Latency: 0, Download: 50, Jitter: 50}} {
		scores, ok := s.QualityScores(noMeasured, now, cfg)
		if !ok || scores["hk-unm-fast"] <= 0 || scores["hk-unm-slow"] <= 0 {
			t.Fatalf("cfg=%+v expected unmeasured fallback scored, got %v (ok=%v)", cfg, scores, ok)
		}
		if _, failedScored := scores["hk-failed"]; failedScored {
			t.Fatalf("cfg=%+v failed-bw node was not excluded below unmeasured fallback: %v", cfg, scores)
		}
		if scores["hk-unm-fast"] <= scores["hk-unm-slow"] {
			t.Fatalf("cfg=%+v faster unmeasured node did not outrank slower unmeasured node: %v", cfg, scores)
		}
	}

	// Tier 3a: when all healthy nodes are unmeasured (cold start / all measured down & no failed),
	// keep scoring via fixed total-weight denominator when non-download weights exist;
	// only pure Download=100% (without availability decay) returns ok=false.
	onlyUnmeasured := map[string]ProbeQuality{
		"hk-unm-fast": probes["hk-unm-fast"],
		"hk-unm-slow": probes["hk-unm-slow"],
	}
	if scores, ok := s.QualityScores(onlyUnmeasured, now, nil); !ok || scores["hk-unm-fast"] != 94 || scores["hk-unm-slow"] != 75 {
		t.Fatalf("expected calibrated v5 scoring when all nodes are unmeasured, got %v (ok=%v)", scores, ok)
	}
	if scores, ok := s.QualityScores(onlyUnmeasured, now, &option.NodeScoreWeights{Download: 100}); ok || len(scores) != 0 {
		t.Fatalf("expected Download=100%% without samples to degrade cleanly, got %v (ok=%v)", scores, ok)
	}

	// Tier 3b: when only bandwidth-failed healthy nodes remain, keep scoring via fixed
	// denominator with failed download strictly 0 when non-download weights exist, and degrade only for pure Download=100%.
	onlyFailed := map[string]ProbeQuality{"hk-failed": probes["hk-failed"]}
	if scores, ok := s.QualityScores(onlyFailed, now, nil); !ok || scores["hk-failed"] != 70 {
		t.Fatalf("expected fixed-denominator scoring when only failed-bw nodes remain, got %v (ok=%v)", scores, ok)
	}
	if scores, ok := s.QualityScores(onlyFailed, now, &option.NodeScoreWeights{Download: 100}); ok || len(scores) != 0 {
		t.Fatalf("expected Download=100%% with only failed-bw nodes to degrade cleanly, got %v (ok=%v)", scores, ok)
	}

	// Download weight = 0 disables bandwidth gating and failed-bw classification.
	if s.IsDownloadFailed("hk-failed", now, &option.NodeScoreWeights{Latency: 100}) {
		t.Fatal("IsDownloadFailed returned true when download weight is 0")
	}
	if !s.IsDownloadFailed("hk-failed", now, nil) || s.IsDownloadFailed("hk-unm-fast", now, nil) || s.IsDownloadFailed("hk-m1", now, nil) {
		t.Fatal("unexpected IsDownloadFailed classification")
	}
	if scores, ok := s.QualityScores(probes, now, &option.NodeScoreWeights{Latency: 100}); !ok || len(scores) != len(probes) {
		t.Fatalf("latency-only weights unexpectedly dropped nodes: %v (ok=%v)", scores, ok)
	}

	// Forget clears both measured samples and failed records.
	s.Forget("hk-failed")
	if s.IsDownloadFailed("hk-failed", now, nil) {
		t.Fatal("Forget did not clear failed bandwidth record")
	}
}

func TestOpenBoxQualityScoreFixedDenominatorMatchesPanel(t *testing.T) {
	defaultW := option.NodeScoreWeights{Latency: 40, Download: 30, Jitter: 30}

	// Matches panel ComputeNodeQuality: 144ms (93), 12ms jitter (100), unmeasured download (0.85x) => 92; failed download (0) => 67.
	if score, ok := qualityScore(ProbeQuality{Delay: 144, Jitter: 12, HasJitter: true}, 0, defaultW); !ok || score != 92 {
		t.Fatalf("144ms/12ms/unmeasured = %v (%v), want 92", score, ok)
	}
	if score, ok := qualityScoreWithState(ProbeQuality{Delay: 144, Jitter: 12, HasJitter: true}, 0, 0, true, defaultW); !ok || score != 67 {
		t.Fatalf("144ms/12ms/failed-bw = %v (%v), want 67", score, ok)
	}
	// Perfect latency/jitter: unmeasured=96 vs failed=70.
	if score, ok := qualityScore(ProbeQuality{Delay: 20, Jitter: 1, HasJitter: true}, 0, defaultW); !ok || score != 96 {
		t.Fatalf("20ms/1ms/unmeasured = %v (%v), want 96", score, ok)
	}
	if score, ok := qualityScoreWithState(ProbeQuality{Delay: 20, Jitter: 1, HasJitter: true}, 0, 0, true, defaultW); !ok || score != 70 {
		t.Fatalf("20ms/1ms/failed-bw = %v (%v), want 70", score, ok)
	}
	// Missing jitter counts as 0 and must never outscore measured jitter.
	noJitter, ok1 := qualityScore(ProbeQuality{Delay: 50}, 300, defaultW)
	withJitter, ok2 := qualityScore(ProbeQuality{Delay: 50, Jitter: 40, HasJitter: true}, 300, defaultW)
	if !ok1 || !ok2 || noJitter != 70 || withJitter != 96 || noJitter >= withJitter {
		t.Fatalf("missing jitter outscored measured jitter: noJitter=%v withJitter=%v", noJitter, withJitter)
	}
	// Missing delay counts as 0 and must never outscore measured delay.
	noDelay, ok1 := qualityScore(ProbeQuality{Jitter: 5, HasJitter: true}, 300, defaultW)
	withDelay, ok2 := qualityScore(ProbeQuality{Delay: 200, Jitter: 5, HasJitter: true}, 300, defaultW)
	if !ok1 || !ok2 || noDelay != 60 || withDelay != 95 || noDelay >= withDelay {
		t.Fatalf("missing delay outscored measured delay: noDelay=%v withDelay=%v", noDelay, withDelay)
	}
	// Monotonic increase as metrics arrive: 100ms only (unmeasured) -> 64, +10ms jitter -> 94, +300Mbps -> 99.
	s1, _ := qualityScore(ProbeQuality{Delay: 100}, 0, defaultW)
	s2, _ := qualityScore(ProbeQuality{Delay: 100, Jitter: 10, HasJitter: true}, 0, defaultW)
	s3, _ := qualityScore(ProbeQuality{Delay: 100, Jitter: 10, HasJitter: true}, 300, defaultW)
	if s1 != 64 || s2 != 94 || s3 != 99 {
		t.Fatalf("monotonic progression mismatch: %v -> %v -> %v", s1, s2, s3)
	}
	// High-loss availability decay applies on rounded score (matches panel: round(92*50/85)=54).
	if score, ok := qualityScore(ProbeQuality{Delay: 144, Jitter: 12, HasJitter: true, Availability: 50}, 0, defaultW); !ok || score != 54 {
		t.Fatalf("availability decay mismatch: %v (%v), want 54", score, ok)
	}
	// Download=0% does not penalize missing bandwidth.
	if score, ok := qualityScore(ProbeQuality{Delay: 20, Jitter: 1, HasJitter: true}, 0, option.NodeScoreWeights{Latency: 60, Jitter: 40}); !ok || score != 100 {
		t.Fatalf("download=0%% score = %v (%v), want 100", score, ok)
	}
	// Pure Download=100% without bandwidth scores 0 in qualityScore, and QualityScores still penalizes lossy nodes if availability < 85.
	if score, ok := qualityScore(ProbeQuality{Delay: 20, Jitter: 1, HasJitter: true}, 0, option.NodeScoreWeights{Download: 100}); !ok || score != 0 {
		t.Fatalf("pure download without bw = %v (%v), want 0", score, ok)
	}
	bw := NewHistoryStorage().Bandwidth()
	now := time.Now()
	dlLossScores, dlLossOK := bw.QualityScores(map[string]ProbeQuality{
		"steady": {Delay: 50},
		"lossy":  {Delay: 20, Availability: 55},
	}, now, &option.NodeScoreWeights{Download: 100})
	if !dlLossOK || dlLossScores["steady"] != 50 || dlLossScores["lossy"] != 32 {
		t.Fatalf("pure download availability decay unexpected: %v (ok=%v)", dlLossScores, dlLossOK)
	}
	// Pure Jitter=100% with no jitter samples and no availability decay must return ok=false (not all-zero scores).
	if sNoJit, okNoJit := bw.QualityScores(map[string]ProbeQuality{
		"a": {Delay: 30},
		"b": {Delay: 120},
	}, now, &option.NodeScoreWeights{Jitter: 100}); okNoJit || len(sNoJit) != 0 {
		t.Fatalf("jitter-only without jitter samples should degrade cleanly, got %v (ok=%v)", sNoJit, okNoJit)
	}
	// Latency=0, Download=50, Jitter=50 with no bandwidth and no jitter:
	// degrades when no availability decay, and scores steady 50 vs lossy 32 when availability < 85 exists.
	noLatWeights := &option.NodeScoreWeights{Download: 50, Jitter: 50}
	if sNoSig, okNoSig := bw.QualityScores(map[string]ProbeQuality{
		"a": {Delay: 30},
		"b": {Delay: 120},
	}, now, noLatWeights); okNoSig || len(sNoSig) != 0 {
		t.Fatalf("download+jitter without either sample should degrade cleanly, got %v (ok=%v)", sNoSig, okNoSig)
	}
	if sLoss, okLoss := bw.QualityScores(map[string]ProbeQuality{
		"steady": {Delay: 50},
		"lossy":  {Delay: 20, Availability: 55},
	}, now, noLatWeights); !okLoss || sLoss["steady"] != 50 || sLoss["lossy"] != 32 {
		t.Fatalf("download+jitter without samples failed to separate availability decay: %v (ok=%v)", sLoss, okLoss)
	}

	// AllQualityScores, BandwidthTier, and LoadBalanceWeightForScore stay consistent across tiers.
	bw.Replace(map[string]BandwidthSample{"m": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000}})
	bw.SetFailed(map[string]BandwidthSample{"f": {At: now.UnixMilli(), PeriodMs: 7200000}})
	all := bw.AllQualityScores(map[string]ProbeQuality{
		"m": {Delay: 100, Jitter: 10, HasJitter: true},
		"u": {Delay: 40, Jitter: 2, HasJitter: true},
		"f": {Delay: 20, Jitter: 2, HasJitter: true},
	}, now, nil)
	if all["m"] != 99 || all["u"] != 96 || all["f"] != 70 {
		t.Fatalf("AllQualityScores = %v, want m=99 u=96 f=70", all)
	}
	if bw.BandwidthTier("m", now, nil) != 2 || bw.BandwidthTier("u", now, nil) != 1 || bw.BandwidthTier("f", now, nil) != 0 {
		t.Fatal("BandwidthTier classification mismatch")
	}
	if LoadBalanceWeightForScore(70) <= LoadBalanceWeightForScore(40) || LoadBalanceWeightForScore(40) <= LoadBalanceWeightForScore(0) {
		t.Fatal("LoadBalanceWeightForScore not strictly increasing")
	}
}

func TestOpenBoxBandwidthLoadBalanceWeightsForUntriedPreservesFloorAndTieredFallback(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	s.Replace(map[string]BandwidthSample{
		"top":  {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"peer": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
		"low1": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
		"low2": {Mbps: 2, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.SetFailed(map[string]BandwidthSample{
		"failed-bw": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	probes := map[string]ProbeQuality{
		"top":       {Delay: 30, Jitter: 2, HasJitter: true},   // 100 pts (floor = 75)
		"peer":      {Delay: 200, Jitter: 35, HasJitter: true}, // 89 pts (>= 75, qualified)
		"low1":      {Delay: 260, Jitter: 50, HasJitter: true}, // 70 pts (< 75, blocked from main pool!)
		"low2":      {Delay: 450, Jitter: 80, HasJitter: true}, // 43 pts
		"unm-high":  {Delay: 35, Jitter: 2, HasJitter: true},   // 96 pts (Tier 1, floor = 71)
		"unm-low":   {Delay: 450, Jitter: 80, HasJitter: true}, // 58 pts (< 71, Tier 1)
		"failed-bw": {Delay: 15, Jitter: 1, HasJitter: true},   // 70 pts (Tier 0)
	}

	// 1. With top in tried (e.g. 200ms hedge), floor MUST remain 100-25=75 (not 89-25=64),
	// so low1 (67) stays blocked and ONLY peer receives weight.
	_, w1, ok := s.LoadBalanceWeightsForUntried(probes, map[string]bool{"top": true}, now, nil)
	if !ok || w1["peer"] <= 0 || w1["top"] != 0 || w1["low1"] != 0 || w1["low2"] != 0 || w1["unm-high"] != 0 || w1["failed-bw"] != 0 {
		t.Fatalf("floor collapsed when top entered tried: %v (ok=%v)", w1, ok)
	}

	// 2. When ALL qualified main-pool nodes (top + peer) are in tried, descend to remaining
	// Tier 2 measured nodes first: low1 (67) wins and blocks low2 (31 < 42), unmeasured, and failed-bw.
	_, w2, ok := s.LoadBalanceWeightsForUntried(probes, map[string]bool{"top": true, "peer": true}, now, nil)
	if !ok || w2["low1"] <= 0 || w2["low2"] != 0 || w2["unm-high"] != 0 || w2["failed-bw"] != 0 {
		t.Fatalf("all-qualified-tried fallback violated tier/score order: %v (ok=%v)", w2, ok)
	}

	// 3. When low1 is also tried, remaining Tier 2 low2 still precedes Tier 1 unmeasured.
	_, w3, ok := s.LoadBalanceWeightsForUntried(probes, map[string]bool{"top": true, "peer": true, "low1": true}, now, nil)
	if !ok || w3["low2"] <= 0 || w3["unm-high"] != 0 || w3["failed-bw"] != 0 {
		t.Fatalf("expected remaining measured low2 ahead of unmeasured: %v (ok=%v)", w3, ok)
	}

	// 4. When all Tier 2 measured nodes are tried, descend to Tier 1 unmeasured (unm-high > unm-low, excluding failed-bw).
	_, w4, ok := s.LoadBalanceWeightsForUntried(probes, map[string]bool{"top": true, "peer": true, "low1": true, "low2": true}, now, nil)
	if !ok || w4["unm-high"] <= 0 || w4["unm-low"] != 0 || w4["failed-bw"] != 0 {
		t.Fatalf("expected Tier 1 unm-high fallback ahead of unm-low/failed-bw: %v (ok=%v)", w4, ok)
	}

	// 5. When all Tier 2 and Tier 1 nodes are tried, failed-bw still acts as last-resort fallback.
	_, w5, ok := s.LoadBalanceWeightsForUntried(probes, map[string]bool{"top": true, "peer": true, "low1": true, "low2": true, "unm-high": true, "unm-low": true}, now, nil)
	if !ok || w5["failed-bw"] <= 0 {
		t.Fatalf("expected last-resort Tier 0 fallback: %v (ok=%v)", w5, ok)
	}

	// 6. QualityScoresForUntried follows the exact same strict three-tier descending progression for URLTest/Failover.
	q1, ok := s.QualityScoresForUntried(probes, map[string]bool{"top": true}, now, nil)
	if !ok || q1["peer"] <= q1["low1"] || q1["top"] != 0 || q1["unm-high"] != 0 || q1["failed-bw"] != 0 {
		t.Fatalf("QualityScoresForUntried with top tried: %v (ok=%v)", q1, ok)
	}
	q2, ok := s.QualityScoresForUntried(probes, map[string]bool{"top": true, "peer": true, "low1": true, "low2": true}, now, nil)
	if !ok || q2["unm-high"] <= q2["unm-low"] || q2["failed-bw"] != 0 {
		t.Fatalf("QualityScoresForUntried Tier 1 fallback: %v (ok=%v)", q2, ok)
	}
	q3, ok := s.QualityScoresForUntried(probes, map[string]bool{"top": true, "peer": true, "low1": true, "low2": true, "unm-high": true, "unm-low": true}, now, nil)
	if !ok || q3["failed-bw"] <= 0 {
		t.Fatalf("QualityScoresForUntried Tier 0 last resort: %v (ok=%v)", q3, ok)
	}
}

func TestOpenBoxBandwidthGeometricFailurePenaltyAndFailedClassification(t *testing.T) {
	// 1. Exact 2x geometric penalty on 0..100 download dimension, capped at 100 (supports float FailWeight).
	wantPenalties := map[float64]float64{
		0: 0,
		1: 20,
		2: 60,
		3: 100,
		4: 100,
		5: 100,
	}
	for fails, want := range wantPenalties {
		if got := downloadFailurePenalty100(fails); math.Abs(got-want) > 1e-9 {
			t.Fatalf("downloadFailurePenalty100(%v) = %v, want %v", fails, got, want)
		}
	}
	// Time-decayed float FailWeight examples:
	// - 0.21 (old failures): 20*(2.0^0.21 - 1) ≈ 3.134
	// - 2.6 (exceeds log2(6)≈2.585 cap): 100.0 -> penalized to failed
	if got := downloadFailurePenalty100(0.21); math.Abs(got-20.0*(math.Pow(2.0, 0.21)-1.0)) > 1e-9 || got >= 3.5 || got <= 2.5 {
		t.Fatalf("unexpected decayed penalty for 0.21: %v", got)
	}
	if got := downloadFailurePenalty100(2.6); got != 100.0 {
		t.Fatalf("downloadFailurePenalty100(2.6) = %v, want 100.0", got)
	}
	if !IsDownloadPenalizedToFailed(0, 0) || IsDownloadPenalizedToFailed(2, 0) || !IsDownloadPenalizedToFailed(3, 1) || !IsDownloadPenalizedToFailed(300, 2.6) || IsDownloadPenalizedToFailed(300, 2.5) {
		t.Fatal("IsDownloadPenalizedToFailed edge-case mismatch")
	}

	// 2. Scores scale proportionally with download weight and never deduct latency/jitter.
	perfect := ProbeQuality{Delay: 30, Jitter: 2, HasJitter: true}
	defaultW := option.NodeScoreWeights{Latency: 40, Download: 30, Jitter: 30}
	wantDefault := map[float64]float64{0: 100, 1: 94, 2: 82, 2.5: 72, 3: 70}
	for fails, want := range wantDefault {
		got, ok := qualityScoreWithFailures(perfect, 300, fails, defaultW)
		if !ok || got != want {
			t.Fatalf("defaultW failWeight=%v score=%v (ok=%v), want %v", fails, got, ok, want)
		}
	}
	heavyDL := option.NodeScoreWeights{Latency: 20, Download: 60, Jitter: 20}
	wantHeavy := map[float64]float64{0: 100, 1: 88, 2: 64, 2.5: 44, 3: 40}
	for fails, want := range wantHeavy {
		got, ok := qualityScoreWithFailures(perfect, 300, fails, heavyDL)
		if !ok || got != want {
			t.Fatalf("heavyDL failWeight=%v score=%v (ok=%v), want %v", fails, got, ok, want)
		}
	}

	// 3. Tier classification & eviction rules in BandwidthState (both FailWeight and legacy FailCount):
	// - FailWeight > 0 takes precedence over FailCount (e.g. FailCount=8, FailWeight=0.21 stays Tier 2!).
	// - Legacy samples without FailWeight fall back to float64(FailCount).
	// - penalty >= 100 OR (dlScore <= 0 && failWeight > 0) moves to Tier 0 (failedSet).
	// - slow node with failWeight == 0 (2 Mbps -> dlScore 0) remains Tier 2 (NOT failed).
	s := NewHistoryStorage().Bandwidth()
	now := time.Now()
	nowMs := now.UnixMilli()
	s.Replace(map[string]BandwidthSample{
		"clean":       {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailCount: 0},
		"decayed-old": {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailCount: 8, FailWeight: 0.21},
		"penalized2":  {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailCount: 2},
		"penalized25": {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailWeight: 2.5},
		"slow-clean":  {Mbps: 2, At: nowMs, PeriodMs: 7200000, FailCount: 0},
		"fail-legacy": {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailCount: 3},
		"fail-weight": {Mbps: 300, At: nowMs, PeriodMs: 7200000, FailCount: 2, FailWeight: 2.6},
		"slow-fail1":  {Mbps: 3, At: nowMs, PeriodMs: 7200000, FailCount: 1},  // metricQuality(3)=6 - 20 <= 0 -> failed
		"mid-fail2":   {Mbps: 15, At: nowMs, PeriodMs: 7200000, FailCount: 2}, // metricQuality(15)=53 - 60 <= 0 -> failed
	})

	for _, tag := range []string{"clean", "decayed-old", "penalized2", "penalized25", "slow-clean"} {
		if !s.HasFreshSample(tag, now) || s.IsDownloadFailed(tag, now, nil) || s.BandwidthTier(tag, now, nil) != 2 {
			t.Fatalf("expected %s in Tier 2 measured (fresh=%v failed=%v tier=%d)",
				tag, s.HasFreshSample(tag, now), s.IsDownloadFailed(tag, now, nil), s.BandwidthTier(tag, now, nil))
		}
	}
	for _, tag := range []string{"fail-legacy", "fail-weight", "slow-fail1", "mid-fail2"} {
		if s.HasFreshSample(tag, now) || !s.IsDownloadFailed(tag, now, nil) || s.BandwidthTier(tag, now, nil) != 0 {
			t.Fatalf("expected %s evicted to Tier 0 failed (fresh=%v failed=%v tier=%d)",
				tag, s.HasFreshSample(tag, now), s.IsDownloadFailed(tag, now, nil), s.BandwidthTier(tag, now, nil))
		}
	}

	probes := map[string]ProbeQuality{
		"clean":       perfect,
		"decayed-old": perfect,
		"penalized2":  perfect,
		"penalized25": perfect,
		"slow-clean":  perfect,
		"fail-legacy": perfect,
		"fail-weight": perfect,
		"slow-fail1":  perfect,
		"mid-fail2":   perfect,
		"unmeasured":  perfect,
	}
	scores, ok := s.QualityScores(probes, now, nil)
	if !ok || scores["clean"] != 100 || scores["decayed-old"] != 99 || scores["penalized2"] != 82 || scores["penalized25"] != 72 || scores["slow-clean"] != 70 {
		t.Fatalf("unexpected Tier 2 penalized scores: %v (ok=%v)", scores, ok)
	}
	for _, excluded := range []string{"fail-legacy", "fail-weight", "slow-fail1", "mid-fail2", "unmeasured"} {
		if _, present := scores[excluded]; present {
			t.Fatalf("node %s should not be in Tier 2 scores: %v", excluded, scores)
		}
	}

	// Cold-start unknown nodes (ProbeQuality{}) still rank monotonically by (mbps, failWeight).
	coldScores, coldOK := s.QualityScores(map[string]ProbeQuality{
		"clean":       {},
		"decayed-old": {},
		"penalized2":  {},
		"penalized25": {},
		"slow-clean":  {},
	}, now, nil)
	if !coldOK || !(coldScores["clean"] >= coldScores["decayed-old"] && coldScores["decayed-old"] > coldScores["penalized2"] && coldScores["penalized2"] > coldScores["penalized25"] && coldScores["penalized25"] > coldScores["slow-clean"]) {
		t.Fatalf("unexpected cold-start unknown scores: %v (ok=%v)", coldScores, coldOK)
	}
	if s.DownloadScore("clean", now) <= s.DownloadScore("decayed-old", now) || s.DownloadScore("decayed-old", now) <= s.DownloadScore("penalized2", now) || s.DownloadScore("fail-weight", now) != 0 {
		t.Fatalf("unexpected DownloadScore ordering")
	}

	// When no Tier 2 nodes exist, unmeasured (Tier 1) strictly outranks penalized-to-failed nodes (Tier 0).
	noMeasured := map[string]ProbeQuality{
		"fail-legacy": perfect,
		"fail-weight": perfect,
		"slow-fail1":  perfect,
		"mid-fail2":   perfect,
		"unmeasured":  perfect,
	}
	t1Scores, ok := s.QualityScores(noMeasured, now, nil)
	if !ok || len(t1Scores) != 1 || t1Scores["unmeasured"] != 96 {
		t.Fatalf("expected Tier 1 unmeasured to outrank penalized-to-failed nodes: %v (ok=%v)", t1Scores, ok)
	}

	// AllQualityScores applies penalty without deducting latency/jitter (unmeasured=96, failed=70).
	allScores := s.AllQualityScores(probes, now, nil)
	if allScores["clean"] != 100 || allScores["decayed-old"] != 99 || allScores["penalized2"] != 82 || allScores["penalized25"] != 72 || allScores["fail-legacy"] != 70 || allScores["fail-weight"] != 70 || allScores["unmeasured"] != 96 {
		t.Fatalf("unexpected AllQualityScores: %v", allScores)
	}

	// Download=0% ignores FailCount/FailWeight completely.
	latOnly := &option.NodeScoreWeights{Latency: 100}
	if s.IsDownloadFailed("fail-legacy", now, latOnly) || s.IsDownloadFailed("fail-weight", now, latOnly) || s.BandwidthTier("fail-weight", now, latOnly) != 2 {
		t.Fatal("download=0% should not mark node download-failed")
	}
}

func TestOpenBoxQualityBaselineMatchesPanelScore(t *testing.T) {
	now := time.Now()
	nowMs := now.UnixMilli()
	h := NewHistoryStorage()
	defer h.Close()
	s := h.Bandwidth()
	s.Replace(map[string]BandwidthSample{
		"hk-flappy": {Mbps: 204.16691931142435, At: nowMs, PeriodMs: 2 * 24 * 3600_000},
		"hk-steady": {Mbps: 104.08229968730784, At: nowMs, PeriodMs: 2 * 24 * 3600_000},
	})
	defaultURL := "http://www.gstatic.com/generate_204"
	s.SetQuality(ProbeCondition{URL: defaultURL}, map[string]ProbeQualityBaseline{
		"hk-flappy": {
			Delay:        44.5,
			Jitter:       11.6,
			HasJitter:    true,
			Availability: 64.71354166666667,
			Checks:       768,
			Failures:     271,
			At:           nowMs - 5000,
		},
		"hk-steady": {
			Delay:        94,
			Jitter:       6.9,
			HasJitter:    true,
			Availability: 98.69186046511628,
			Checks:       688,
			Failures:     9,
			At:           nowMs - 5000,
		},
	})

	// Local kernel sees recent 10 passing probes (100% availability), but merged with 24h baseline matches panel (75 vs 97).
	flappyLocal := ProbeQuality{Delay: 35, Jitter: 2, HasJitter: true}
	steadyLocal := ProbeQuality{Delay: 94, Jitter: 7, HasJitter: true}
	probes := map[string]ProbeQuality{
		"hk-flappy": s.MergeQuality("hk-flappy", defaultURL, "", flappyLocal, now),
		"hk-steady": s.MergeQuality("hk-steady", defaultURL, "", steadyLocal, now),
	}
	scores, ok := s.QualityScores(probes, now, nil)
	if !ok || scores["hk-flappy"] != 75 || scores["hk-steady"] != 97 {
		t.Fatalf("expected hk-flappy=75 hk-steady=97, got %v (ok=%v)", scores, ok)
	}

	// Custom test URL must NOT consume default-condition 24h baseline.
	customProbe := s.MergeQuality("hk-flappy", "https://custom.example/generate_204", "", flappyLocal, now)
	if customProbe.HasAvailability || customProbe.Delay != 35 {
		t.Fatalf("custom probe URL should keep local quality, got %+v", customProbe)
	}

	// Local acute drop (<85% and lower than panel 24h availability) takes min availability.
	acuteLocal := ProbeQuality{Delay: 35, Jitter: 2, HasJitter: true, Availability: 40, HasAvailability: true}
	acuteMerged := s.MergeQuality("hk-flappy", defaultURL, "", acuteLocal, now)
	if acuteMerged.Availability != 40 || !acuteMerged.HasAvailability {
		t.Fatalf("expected acute local availability 40, got %+v", acuteMerged)
	}

	// Zero availability with HasAvailability must decay score to 0.
	s.SetQuality(ProbeCondition{URL: defaultURL}, map[string]ProbeQualityBaseline{
		"hk-zero": {Delay: 30, Jitter: 2, HasJitter: true, Availability: 0, Checks: 5, Failures: 5, At: nowMs - 1000},
	})
	zeroMerged := s.MergeQuality("hk-zero", defaultURL, "", flappyLocal, now)
	zeroScores, ok := s.QualityScores(map[string]ProbeQuality{"hk-zero": zeroMerged}, now, nil)
	if !ok || zeroScores["hk-zero"] != 0 {
		t.Fatalf("expected hk-zero=0, got %v (ok=%v)", zeroScores, ok)
	}
}

func BenchmarkOpenBoxBandwidthScoring(b *testing.B) {
	const n = 85
	now := time.Now()
	probes := make(map[string]ProbeQuality, n)
	measured := make(map[string]BandwidthSample, n)
	failures := make(map[string]BandwidthSample)
	for i := 0; i < n; i++ {
		tag := fmt.Sprintf("node-%d", i)
		probes[tag] = ProbeQuality{Delay: float64(70 + i), Jitter: float64(i % 22), HasJitter: true, BaselineApplied: true}
		if i%4 == 1 {
			failures[tag] = BandwidthSample{At: now.UnixMilli(), PeriodMs: 300000}
		} else if i%4 != 0 {
			measured[tag] = BandwidthSample{At: now.UnixMilli(), PeriodMs: 300000, Mbps: float64(1 + i)}
		}
	}
	for _, tc := range []struct {
		name  string
		mixed bool
		tried map[string]bool
	}{
		{"Cold", false, nil},
		{"Mixed", true, nil},
		{"Hedge", true, map[string]bool{"node-82": true, "node-83": true}},
	} {
		s := NewHistoryStorage().Bandwidth()
		if tc.mixed {
			s.Replace(measured)
			s.SetFailed(failures)
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _, ok := s.LoadBalanceWeightsForUntried(probes, tc.tried, now, nil)
				if !ok {
					b.Fatal("missing weights")
				}
			}
		})
		b.Run(tc.name+"Business", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, weights, all, _ := s.SelectionScores(probes, tc.tried, now, nil, true)
				if len(weights) == 0 || len(all) != n {
					b.Fatal("missing weights or fallback")
				}
			}
		})
	}
}

func TestOpenBoxBandwidthSelectionSnapshotTiersAndExpiry(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Unix(1_700_000_000, 0)
	s.Replace(map[string]BandwidthSample{"measured": {At: now.UnixMilli(), PeriodMs: 1000, Mbps: 250}})
	s.SetFailed(map[string]BandwidthSample{
		"failed":   {At: now.UnixMilli(), PeriodMs: 1000},
		"measured": {At: now.UnixMilli(), PeriodMs: 1000}, // valid measurement wins
	})
	probes := map[string]ProbeQuality{"measured": {Delay: 20}, "new": {Delay: 30}, "failed": {Delay: 40}}
	dl := &option.NodeScoreWeights{Download: 100}
	tried := map[string]bool{"measured": true, "new": false}
	scores, weights, all, failed := s.SelectionScores(probes, tried, now, dl, true)
	if len(scores) != 1 || scores["new"] != 100 || len(weights) != 1 || weights["new"] <= 0 ||
		len(all) != 3 || all["new"] != 0 || all["measured"] != 100 || len(failed) != 1 || !failed["failed"] {
		t.Fatalf("mixed fallback: %v %v %v %v", scores, weights, all, failed)
	}
	// The same call after expiry must not retain measurements or failure state.
	scores, weights, all, failed = s.SelectionScores(probes, tried, now.Add(2*time.Second), dl, true)
	if len(scores)+len(weights)+len(failed) != 0 || len(all) != 3 || all["measured"] != 0 {
		t.Fatalf("expired hints: %v %v %v %v", scores, weights, all, failed)
	}
	// Retry filters must leave the complete fallback intact even when the
	// unfiltered main tier could reuse the same table.
	scores, weights, all, failed = s.SelectionScores(probes, tried, now, &option.NodeScoreWeights{Latency: 100}, false)
	if len(scores) != 2 || scores["measured"] != 0 || all["measured"] != 100 || len(weights) != 0 || len(failed) != 0 {
		t.Fatalf("tried filter mutated fallback: %v %v %v %v", scores, weights, all, failed)
	}
	s.Forget("measured")
	scores, weights, _, failed = s.SelectionScores(probes, nil, now, nil, true)
	if len(scores) != 2 || len(weights) != 2 || !failed["failed"] {
		t.Fatalf("forgotten measurement kept ranking: %v %v %v", scores, weights, failed)
	}
}

func TestOpenBoxBandwidthBatchBaselineIsolation(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Unix(1_700_000_000, 0)
	cond := ProbeCondition{URL: "https://probe.invalid", Expected: "*"}
	s.SetQuality(cond, map[string]ProbeQualityBaseline{
		"a": {At: now.UnixMilli(), Delay: 280},
		"b": {At: now.Add(-25 * time.Hour).UnixMilli(), Delay: 780},
	})
	for _, expected := range []string{"", "*", "200"} {
		probes := map[string]ProbeQuality{"a": {Delay: 80}, "b": {Delay: 70}}
		s.MergeQualities(probes, cond.URL, expected, now)
		want := 280.0
		if expected == "200" {
			want = 80
		}
		if probes["a"].Delay != want || probes["b"].Delay != 70 || !probes["a"].BaselineApplied || !probes["b"].BaselineApplied {
			t.Fatalf("unexpected paired baseline %s: %+v", expected, probes)
		}
	}
}

func TestOpenBoxBandwidthSelectionSnapshotConcurrent(t *testing.T) {
	s := NewHistoryStorage().Bandwidth()
	now := time.Unix(1_700_000_000, 0)
	probes := map[string]ProbeQuality{"a": {Delay: 20}, "b": {Delay: 20}}
	sample := BandwidthSample{At: now.UnixMilli(), PeriodMs: 1000, Mbps: 250}
	s.Replace(map[string]BandwidthSample{"a": sample})
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				scores, weights, all, _ := s.SelectionScores(probes, nil, now, &option.NodeScoreWeights{Download: 100}, true)
				if len(scores) != 1 || len(weights) != 1 || len(all) != 2 {
					t.Errorf("incoherent tier: %v %v %v", scores, weights, all)
					return
				}
				for tag := range scores {
					if all[tag] != 100 || weights[tag] != 5 || all["a"]+all["b"] != 100 {
						t.Errorf("stale paired scores: %v %v %v", scores, weights, all)
						return
					}
					weights[tag] = 0
				}
			}
		}()
	}
	for i := 0; i < 100; i++ {
		tag := "a"
		if i%2 != 0 {
			tag = "b"
		}
		s.Replace(map[string]BandwidthSample{tag: sample})
	}
	wg.Wait()
}

func TestOpenBoxBandwidthOccupancyTracksAliasReload(t *testing.T) {
	h := NewHistoryStorage()
	defer h.Close()
	s := h.Bandwidth()
	g := []string{"active"}
	s.Reserve("old", g)
	s.Reserve("stable", g)
	aliases := map[string]string{"old": "one", "stable": "one", "new": "one"}
	if !s.SetAliases(aliases) || s.byIdentity["one"] != 2 {
		t.Fatal("existing reservations lost on alias install", s.byIdentity)
	}
	aliases["stable"] = "two"
	delete(aliases, "old")
	if !s.SetAliases(aliases) || len(aliases) != 2 || s.byIdentity["one"] != 1 || s.byIdentity["two"] != 1 {
		t.Fatal("failed to remap active reservations", s.byIdentity, aliases)
	}
	s.Release("absent", g)
	pick := func(want int) {
		t.Helper()
		tags := []string{"new", "unused"}
		i := s.Pick(tags, map[string]float64{"new": 1, "unused": 1}, "pick")
		if i != want {
			t.Fatalf("got %d want %d, loads %v", i, want, s.byIdentity)
		}
		s.Release(tags[i], []string{"pick"})
	}
	pick(1)
	s.SetAliases(nil)
	if s.byIdentity["one"] != 1 || s.byIdentity["two"] != 1 {
		t.Fatal("reset lost running sessions")
	}
	s.SetAliases(map[string]string{"new": "one"})
	pick(1)
	s.Release("old", g)
	pick(0)
	s.Release("stable", g)
	s.SetAliases(nil)
	if len(s.active) > 0 || len(s.byIdentity) > 0 || len(s.groups) > 0 || len(s.aliases) > 0 {
		t.Fatal("stale occupancy or alias")
	}
}
