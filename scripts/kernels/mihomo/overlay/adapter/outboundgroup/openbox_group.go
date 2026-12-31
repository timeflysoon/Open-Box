//go:build go1.25

package outboundgroup

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/common/utils"
	OB "github.com/metacubex/mihomo/component/openbox"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/metacubex/sing/common/buf"
)

const (
	openBoxDialTimeout         = 15 * time.Second
	openBoxDialAttemptTimeout  = 5 * time.Second
	openBoxDialFailCooldown    = 10 * time.Second
	openBoxDialProbeMinSpacing = 5 * time.Second
	openBoxURLTestMaxAttempts  = 3
	openBoxBalanceParallel     = 4
	openBoxBalanceHedgeStagger = 200 * time.Millisecond
	openBoxColdAccelMaxNodes   = 12
	openBoxColdAccelWorkers    = 3
)

type BusinessPreferenceOptions struct {
	ReliabilityHalfLifeMinutes int `json:"reliability_half_life_minutes"`
	PerformanceTTLSeconds      int `json:"performance_ttl_seconds"`
}
type openBoxGroupOptions struct {
	SessionAffinity bool                       `json:"session_affinity,omitempty"`
	Bandwidth       bool                       `json:"bandwidth"`
	Business        *BusinessPreferenceOptions `json:"business_preference"`
	Weights         *OB.NodeScoreWeights       `json:"node_score_weights"`
	ProbeTimeoutMs  int                        `json:"probe_timeout_ms,omitempty"`
}
type openBoxURLTest = URLTest

// The shared business model only needs the target and reservation mode.
// Connection metadata and leases stay in the Mihomo adapter.
type balanceBusinessSelection struct {
	target                 businessTarget
	observe, choose, hedge bool
}

// Scratch belongs to one pick. No data from a previous member set or a previous
// probe is reused. Bound pooled slices and drop references when the pick ends.
type selectionScratch struct {
	snapshots []OB.CandidateProbeState
	results   map[string]OB.ProbeResult
	qualities map[string]OB.ProbeQuality
	known     []C.Proxy
	stale     C.Proxy
}

const maxPooledCandidates = 1024

var selectionPool = sync.Pool{New: func() any { return new(selectionScratch) }}

func (scratch *selectionScratch) release() {
	if cap(scratch.snapshots) > maxPooledCandidates || cap(scratch.known) > maxPooledCandidates || len(scratch.results) > maxPooledCandidates {
		return
	}
	scratch.stale = nil
	clear(scratch.snapshots)
	clear(scratch.known)
	clear(scratch.results)
	clear(scratch.qualities)
	selectionPool.Put(scratch)
}

func untriedMembers(ps []C.Proxy, tried map[string]bool) []C.Proxy {
	if len(tried) == 0 {
		return ps
	}
	for i, p := range ps {
		if !tried[p.Name()] {
			continue
		}
		out := make([]C.Proxy, i, len(ps)-1)
		copy(out, ps[:i])
		for _, other := range ps[i+1:] {
			if !tried[other.Name()] {
				out = append(out, other)
			}
		}
		return out
	}
	return ps
}

// Affinity belongs to this group instance. Replacing an unlock-derived pool
// cannot carry a previous group's exits into the new policy.
type exitKey struct {
	source netip.Addr
	host   string
	ip     netip.Addr
	port   uint16
}

type exitLease struct {
	member  C.Proxy
	expires time.Time
}

const maxExitLeases = 256
const exitLeaseDuration = 5 * time.Minute

func (g *OpenBoxGroup) exitKey(m *C.Metadata) (exitKey, bool) {
	if !g.options.SessionAffinity || g.balance || g.options.Bandwidth || g.business != nil || m == nil || m.Type == C.INNER || m.NetWork != C.TCP || !m.SrcIP.IsValid() || m.SrcIP.IsUnspecified() || m.DstPort == 0 {
		return exitKey{}, false
	}
	key := exitKey{source: m.SrcIP.Unmap(), port: m.DstPort}
	host := strings.TrimSuffix(m.RuleHost(), ".")
	if len(host) > 253 {
		return exitKey{}, false
	}
	if host != "" {
		key.host = strings.ToLower(host)
	} else {
		if !m.DstIP.IsValid() {
			return exitKey{}, false
		}
		key.ip = m.DstIP.Unmap()
	}
	return key, true
}

// Commit only after a successful dial. An existing lease has a fixed expiry
// so sustained traffic cannot keep a slower exit indefinitely.
func (g *OpenBoxGroup) rememberExit(m *C.Metadata, p C.Proxy, started time.Time) {
	k, ok := g.exitKey(m)
	if !ok || p == nil || p == g.EmptyFallback() {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if failed := g.dialFailedTCP[p.Name()]; !failed.IsZero() && !started.After(failed) {
		return
	}
	if g.exits == nil {
		g.exits = make(map[exitKey]exitLease)
	}
	// Concurrent successful dials may finish out of order. The first
	// successful lease stands until expiry or explicit invalidation.
	if prev, ok := g.exits[k]; ok && now.Before(prev.expires) {
		return
	}
	if len(g.exits) >= maxExitLeases {
		var oldest exitKey
		var expiry time.Time
		for key, lease := range g.exits {
			if !now.Before(lease.expires) {
				delete(g.exits, key)
				continue
			}
			if expiry.IsZero() || lease.expires.Before(expiry) {
				oldest, expiry = key, lease.expires
			}
		}
		if len(g.exits) >= maxExitLeases {
			delete(g.exits, oldest)
		}
	}
	k.host = strings.Clone(k.host)
	g.exits[k] = exitLease{p, now.Add(exitLeaseDuration)}
}

func (g *OpenBoxGroup) consistentExitLocked(m *C.Metadata, baseline C.Proxy, ps []C.Proxy, results map[string]OB.ProbeResult, now time.Time, window time.Duration) C.Proxy {
	k, ok := g.exitKey(m)
	if !ok {
		return baseline
	}
	lease, ok := g.exits[k]
	if !ok {
		return baseline
	}
	p := lease.member
	if !now.Before(lease.expires) || g.inDialCooldownWithResultLocked(p.Name(), false, now, false, results[p.Name()]) {
		delete(g.exits, k)
		return baseline
	}
	if !slices.Contains(ps, p) || !probeResultHealthy(results[p.Name()], now, window) {
		// Match the baseline's one-failure grace period, but never revive
		// a removed member or a replacement with the same name.
		if OB.HoldCurrentFor(p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus)) && slices.Contains(g.GetProxies(false), p) {
			return p
		}
		delete(g.exits, k)
		return baseline
	}
	return p
}

type OpenBoxGroup struct {
	exits map[exitKey]exitLease
	*openBoxURLTest
	mu            sync.Mutex
	delayChecks   map[groupDelayKey]*groupDelayCheck
	options       openBoxGroupOptions
	balance       bool
	interval      time.Duration
	probeTimeout  time.Duration
	currentTCP    C.Proxy
	currentUDP    C.Proxy
	sinceTCP      time.Time
	sinceUDP      time.Time
	cursor        int
	business      *businessPreference
	dialFailedTCP map[string]time.Time
	dialFailedUDP map[string]time.Time
	dialProbeAt   map[string]time.Time
	lastRefresh   time.Time
	stalls        map[string]int
	accelRunning  atomic.Bool
}

func NewOpenBoxGroup(option GroupCommonOption, tolerance uint16, interval time.Duration, raw any, fallback C.Proxy, providers []P.ProxyProvider) (ProxyGroup, error) {
	u, err := NewURLTest(option, URLTestOption{Tolerance: tolerance}, fallback, providers)
	if err != nil {
		return nil, err
	}
	g := &OpenBoxGroup{
		openBoxURLTest: u,
		balance:        option.Type == "load-balance",
		interval:       interval,
		probeTimeout:   time.Duration(option.TestTimeout) * time.Millisecond,
		dialFailedTCP:  map[string]time.Time{},
		dialFailedUDP:  map[string]time.Time{},
		dialProbeAt:    map[string]time.Time{},
		stalls:         map[string]int{},
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(body, &g.options); err != nil {
		return nil, err
	}
	if g.options.Weights != nil && !g.options.Weights.Valid() {
		return nil, errors.New("invalid Open-Box score weights")
	}
	if g.options.ProbeTimeoutMs >= 1000 && g.options.ProbeTimeoutMs <= 60000 {
		OB.SetDefaultProbeTimeout(time.Duration(g.options.ProbeTimeoutMs) * time.Millisecond)
	}
	if g.options.Business != nil {
		g.business = newBusinessPreference(g.options.Business, 0)
	}
	return g, nil
}
func (g *OpenBoxGroup) Type() C.AdapterType {
	if g.balance {
		return C.LoadBalance
	}
	return C.URLTest
}

// ProbeInterval is the configured reuse interval, without the adaptive
// freshness extension used to keep a large group's selection stable.
func (g *OpenBoxGroup) ProbeInterval() time.Duration { return g.interval }

func (g *OpenBoxGroup) freshWindow() time.Duration {
	return OB.EffectiveFreshWindow(g.interval, len(g.GetProxies(false)))
}
func probeResultHealthy(r OB.ProbeResult, now time.Time, window time.Duration) bool {
	if r.Time.IsZero() || r.Err != nil || r.Delay == 0 {
		return false
	}
	age := now.Sub(r.Time)
	return age >= 0 && age <= window
}

func (g *OpenBoxGroup) healthyWithWindow(p C.Proxy, now time.Time, window time.Duration) bool {
	return probeResultHealthy(OB.ResultFor(p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus)), now, window)
}
func (g *OpenBoxGroup) healthy(p C.Proxy, now time.Time) bool {
	return g.healthyWithWindow(p, now, g.freshWindow())
}

// InspectMemberUsage lets component/openbox distinguish active members from
// idle standbys so only actively used nodes trigger 10-second critical rechecks.
func (g *OpenBoxGroup) InspectMemberUsage(proxy C.Proxy, c OB.ProbeCondition) (member bool, inUse bool) {
	expected := OB.Condition("", "", g.expectedStatus).Expected
	if c.URL != g.testUrl || c.Expected != expected {
		return false, false
	}
	found := false
	for _, p := range g.GetProxies(false) {
		if p == proxy {
			found = true
			break
		}
	}
	if !found {
		return false, false
	}
	if g.balance {
		used := OB.Bandwidth.Active(proxy.Name(), g.Name()) > 0
		if !used && g.business != nil {
			used = g.business.hasActiveWinner(proxy, time.Now())
		}
		return true, used
	}
	g.mu.Lock()
	used := g.currentTCP == proxy || g.currentUDP == proxy
	if !used && len(g.exits) != 0 {
		now := time.Now()
		for _, lease := range g.exits {
			if lease.member == proxy && now.Before(lease.expires) {
				used = true
				break
			}
		}
	}
	g.mu.Unlock()
	if !used && g.business != nil {
		used = g.business.hasActiveWinner(proxy, time.Now())
	}
	return true, used
}

func (g *OpenBoxGroup) inDialCooldownLocked(p C.Proxy, udp bool, now time.Time, mutate bool) bool {
	name := p.Name()
	var r OB.ProbeResult
	if !udp && !g.dialFailedTCP[name].IsZero() {
		r = OB.ResultFor(p, OB.Condition(name, g.testUrl, g.expectedStatus))
	}
	return g.inDialCooldownWithResultLocked(name, udp, now, mutate, r)
}

func (g *OpenBoxGroup) inDialCooldownWithResultLocked(name string, udp bool, now time.Time, mutate bool, r OB.ProbeResult) bool {
	failedMap := g.dialFailedTCP
	if udp {
		failedMap = g.dialFailedUDP
	}
	failedAt := failedMap[name]
	if failedAt.IsZero() {
		return false
	}
	// A successful test already in progress when this dial failed cannot prove recovery.
	if !udp && r.Err == nil && r.Delay > 0 && r.StartedAt.After(failedAt) {
		if mutate {
			delete(failedMap, name)
		}
		return false
	}
	if now.Sub(failedAt) >= openBoxDialFailCooldown {
		if mutate {
			delete(failedMap, name)
		}
		return false
	}
	return true
}

func (g *OpenBoxGroup) recordDialFailure(p C.Proxy, udp bool) {
	if p == nil || p == g.EmptyFallback() {
		return
	}
	now := time.Now()
	shouldProbe := false
	g.mu.Lock()
	if udp {
		if g.dialFailedUDP == nil {
			g.dialFailedUDP = map[string]time.Time{}
		}
		g.dialFailedUDP[p.Name()] = now
	} else {
		if g.dialFailedTCP == nil {
			g.dialFailedTCP = map[string]time.Time{}
		}
		g.dialFailedTCP[p.Name()] = now
		for key, lease := range g.exits {
			if lease.member == p {
				delete(g.exits, key)
			}
		}
	}
	if g.dialProbeAt == nil {
		g.dialProbeAt = map[string]time.Time{}
	}
	if now.Sub(g.dialProbeAt[p.Name()]) >= openBoxDialProbeMinSpacing {
		g.dialProbeAt[p.Name()] = now
		shouldProbe = true
	}
	g.mu.Unlock()
	if shouldProbe {
		// The health check is TCP. UDP cools independently and can share an existing check.
		var after time.Time
		if !udp {
			after = now
		}
		g.triggerProbe(p, true, after)
	}
}

func (g *OpenBoxGroup) triggerCriticalProbe(p C.Proxy) {
	g.triggerProbe(p, true, time.Time{})
}

func (g *OpenBoxGroup) triggerProbe(p C.Proxy, force bool, after time.Time) {
	if p == nil || p == g.EmptyFallback() || g.testUrl == "" {
		return
	}
	testURL, expected := g.testUrl, g.expectedStatus
	probeTimeout := g.probeTimeout
	interval := g.interval
	owner := g.Name()
	go func() {
		var ranges utils.IntRanges[uint16]
		if expected != "" {
			ranges, _ = utils.NewUnsignedRanges[uint16](expected)
		}
		if probeTimeout <= 0 {
			probeTimeout = OB.DefaultProbeTimeout()
		}
		probeCtx := OB.WithProbeOptions(context.Background(), OB.ProbeOptions{
			Force:    force,
			After:    after,
			Interval: interval,
			Priority: "critical",
			Timeout:  probeTimeout,
			Owner:    owner,
		})
		if delay, err := p.URLTest(probeCtx, testURL, ranges); err == nil && delay > 0 && !force && !g.balance && g.options.Bandwidth {
			g.ReselectBandwidth()
		}
	}()
}

func (g *OpenBoxGroup) recordHedgeOutcome(winner string, stalled []C.Proxy) {
	var toProbe []C.Proxy
	now := time.Now()
	g.mu.Lock()
	if g.stalls == nil {
		g.stalls = map[string]int{}
	}
	if winner != "" {
		delete(g.stalls, winner)
	}
	for _, p := range stalled {
		if p == nil {
			continue
		}
		name := p.Name()
		g.stalls[name]++
		if g.stalls[name] >= 3 {
			g.stalls[name] = 0
			if g.dialProbeAt == nil {
				g.dialProbeAt = map[string]time.Time{}
			}
			if now.Sub(g.dialProbeAt[name]) >= openBoxDialProbeMinSpacing {
				g.dialProbeAt[name] = now
				toProbe = append(toProbe, p)
			}
		}
	}
	g.mu.Unlock()
	for _, p := range toProbe {
		g.triggerCriticalProbe(p)
	}
}

func (g *OpenBoxGroup) candidatesLocked(scratch *selectionScratch, udp bool, tried map[string]bool, touch, mutate bool, now time.Time, window time.Duration, businessExcluded func(C.Proxy) bool) ([]C.Proxy, []C.Proxy, []C.Proxy, bool, C.Proxy, map[string]OB.ProbeResult) {
	proxies := g.GetProxies(touch)
	scratch.snapshots = OB.SnapshotCandidatesInto(scratch.snapshots, proxies, g.testUrl, g.expectedStatus)
	if scratch.results == nil {
		scratch.results = make(map[string]OB.ProbeResult, len(proxies))
	}
	probeResults := scratch.results
	if cap(scratch.known) < len(proxies) {
		scratch.known = make([]C.Proxy, 0, len(proxies))
	}
	knownFull := scratch.known[:0]
	var unknownFull, cooledFull []C.Proxy
	for i, p := range proxies {
		if udp && !p.SupportUDP() {
			continue
		}
		name := p.Name()
		snap := scratch.snapshots[i]
		probeResults[name] = snap.Result
		if snap.ConfirmedFail {
			continue
		}
		if g.inDialCooldownWithResultLocked(name, udp, now, mutate, snap.Result) {
			cooledFull = append(cooledFull, p)
			continue
		}
		r := snap.Result
		if probeResultHealthy(r, now, window) {
			knownFull = append(knownFull, p)
		} else if r.Time.IsZero() || now.Sub(r.Time) > window {
			unknownFull = append(unknownFull, p)
		}
	}
	scratch.known = knownFull
	knownUntried := untriedMembers(knownFull, tried)
	unknownUntried := untriedMembers(unknownFull, tried)
	var coldUpgrade C.Proxy
	if g.options.Bandwidth && OB.DownloadWeightEnabled(g.options.Weights) && len(unknownUntried) > 0 {
		maxKnownTier := -1
		for _, p := range knownUntried {
			if businessExcluded != nil && businessExcluded(p) {
				continue
			}
			if tier := OB.Bandwidth.BandwidthTier(p.Name(), now, g.options.Weights); tier > maxKnownTier {
				maxKnownTier = tier
			}
		}
		unknownFullTiers := make([]int, len(unknownFull))
		maxUnknownTier := -1
		for i, p := range unknownFull {
			if businessExcluded != nil && businessExcluded(p) {
				unknownFullTiers[i] = -1
				continue
			}
			tier := OB.Bandwidth.BandwidthTier(p.Name(), now, g.options.Weights)
			unknownFullTiers[i] = tier
			if !tried[p.Name()] && tier > maxUnknownTier {
				maxUnknownTier = tier
			}
		}
		if maxUnknownTier > maxKnownTier {
			coldFull := make([]C.Proxy, 0, len(unknownFull))
			coldUntried := make([]C.Proxy, 0, len(unknownUntried))
			for i, p := range unknownFull {
				if unknownFullTiers[i] == maxUnknownTier {
					coldFull = append(coldFull, p)
					if !tried[p.Name()] {
						coldUntried = append(coldUntried, p)
					}
				}
			}
			if len(coldUntried) > 0 {
				if len(knownUntried) == 0 {
					return coldFull, coldUntried, nil, true, nil, probeResults
				}
				// Never bypass confirmed healthy nodes with unprobed nodes; fast-track
				// a critical probe on the highest-scoring unprobed node instead.
				coldProbes := make(map[string]OB.ProbeQuality, len(coldUntried))
				expected := OB.Condition("", "", g.expectedStatus).Expected
				for _, p := range coldUntried {
					coldProbes[p.Name()] = OB.Bandwidth.MergeQuality(p.Name(), g.testUrl, expected, OB.ProbeQuality{}, now)
				}
				coldScores, _ := OB.Bandwidth.QualityScores(coldProbes, now, g.options.Weights)
				bestScore := -1.0
				for _, p := range coldUntried {
					sc := coldScores[p.Name()]
					if coldUpgrade == nil || sc > bestScore {
						coldUpgrade = p
						bestScore = sc
					}
				}
			}
		}
	}
	if len(knownUntried) > 0 {
		return knownFull, knownUntried, nil, false, coldUpgrade, probeResults
	}
	if len(unknownUntried) > 0 {
		return unknownFull, unknownUntried, nil, false, nil, probeResults
	}
	if cooledUntried := untriedMembers(cooledFull, tried); len(cooledUntried) > 0 {
		return cooledFull, cooledUntried, nil, false, nil, probeResults
	}
	// Do not fall back to REJECT for a full health-check interval when a non-empty
	// group had a transient all-nodes outage. Retry real members and schedule a fast check.
	emergencyFull := proxies
	if udp {
		emergencyFull = make([]C.Proxy, 0, len(proxies))
		for _, p := range proxies {
			if p.SupportUDP() {
				emergencyFull = append(emergencyFull, p)
			}
		}
	}
	if emergencyUntried := untriedMembers(emergencyFull, tried); len(emergencyUntried) > 0 {
		return emergencyFull, emergencyUntried, emergencyUntried, false, nil, probeResults
	}
	return nil, nil, nil, false, nil, probeResults
}

func (g *OpenBoxGroup) orderBusinessCandidatesLocked(ps []C.Proxy, now time.Time, window time.Duration) []C.Proxy {
	return g.orderBusinessCandidatesWithResultsLocked(ps, nil, now, window)
}

func (g *OpenBoxGroup) orderBusinessCandidatesWithResultsLocked(ps []C.Proxy, probeResults map[string]OB.ProbeResult, now time.Time, window time.Duration) []C.Proxy {
	ordered := append([]C.Proxy(nil), ps...)
	if len(ordered) < 2 {
		return ordered
	}
	delays := make(map[string]uint16, len(ordered))
	for _, p := range ordered {
		name := p.Name()
		var r OB.ProbeResult
		if probeResults != nil {
			var ok bool
			r, ok = probeResults[name]
			if !ok {
				r = OB.ResultFor(p, OB.Condition(name, g.testUrl, g.expectedStatus))
			}
		} else {
			r = OB.ResultFor(p, OB.Condition(name, g.testUrl, g.expectedStatus))
		}
		if probeResultHealthy(r, now, window) {
			delays[name] = r.Delay
		}
	}
	slices.SortStableFunc(ordered, func(a, b C.Proxy) int {
		da, db := delays[a.Name()], delays[b.Name()]
		if da == db {
			return 0
		}
		if da == 0 {
			return 1
		}
		if db == 0 {
			return -1
		}
		if da < db {
			return -1
		}
		return 1
	})
	return ordered
}

func (g *OpenBoxGroup) collectProbesLocked(ps []C.Proxy, now time.Time, window time.Duration) map[string]OB.ProbeQuality {
	expected := OB.Condition("", "", g.expectedStatus).Expected
	probes := OB.SnapshotProxyQualities(ps, g.testUrl, expected, now, window)
	OB.Bandwidth.MergeQualities(probes, g.testUrl, expected, now)
	return probes
}

func (g *OpenBoxGroup) collectSelectionProbesLocked(scratch *selectionScratch, ps []C.Proxy, now time.Time, window time.Duration, coldUnknown bool) map[string]OB.ProbeQuality {
	expected := OB.Condition("", "", g.expectedStatus).Expected
	scratch.qualities = OB.SnapshotProxyQualitiesInto(scratch.qualities, ps, g.testUrl, expected, now, window)
	probes := scratch.qualities
	if len(probes) == 0 && (coldUnknown || (g.options.Bandwidth && OB.DownloadWeightEnabled(g.options.Weights))) {
		for _, p := range ps {
			probes[p.Name()] = OB.ProbeQuality{}
		}
	}
	OB.Bandwidth.MergeQualities(probes, g.testUrl, expected, now)
	return probes
}

// Long-interval pools keep their normal scheduling window. On real traffic,
// recheck at most one aging contender per group, never the entire pool.
const (
	refreshAge     = 10 * time.Minute
	refreshSpacing = 30 * time.Second
)

func (g *OpenBoxGroup) takeRefreshLocked(p C.Proxy, reserve, udp bool, tried map[string]bool, now time.Time) C.Proxy {
	if p == nil || !reserve || udp || len(tried) != 0 || g.balance || g.interval <= refreshAge ||
		now.Sub(g.lastRefresh) < refreshSpacing || now.Sub(g.dialProbeAt[p.Name()]) < openBoxDialProbeMinSpacing {
		return nil
	}
	if g.dialProbeAt == nil {
		g.dialProbeAt = make(map[string]time.Time)
	}
	g.lastRefresh = now
	g.dialProbeAt[p.Name()] = now
	return p
}

func (g *OpenBoxGroup) baselineLocked(scratch *selectionScratch, fullPs, ps []C.Proxy, tried map[string]bool, udp bool, now time.Time, window time.Duration, applyHold, commitCurrent, coldUnknown, chooseBusiness bool, probeResults map[string]OB.ProbeResult) (C.Proxy, businessScoreContext) {
	current := g.currentTCP
	since := g.sinceTCP
	if udp {
		current = g.currentUDP
		since = g.sinceUDP
	}
	resultOf := func(p C.Proxy) OB.ProbeResult {
		if probeResults != nil {
			if r, ok := probeResults[p.Name()]; ok {
				return r
			}
		}
		return OB.ResultFor(p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus))
	}
	best := ps[0]
	bestRawDelay := resultOf(best).Delay
	for _, p := range ps[1:] {
		if d := resultOf(p).Delay; d > 0 && (bestRawDelay == 0 || d < bestRawDelay) {
			best = p
			bestRawDelay = d
		}
	}
	var fullProbes map[string]OB.ProbeQuality
	var scores map[string]float64
	var scored bool
	var scoreCtx businessScoreContext
	if g.options.Bandwidth {
		fullProbes = g.collectSelectionProbesLocked(scratch, fullPs, now, window, coldUnknown)
		if chooseBusiness {
			scoreCtx.scores, _, scoreCtx.fallback, scoreCtx.downloadFail = OB.Bandwidth.SelectionScores(fullProbes, tried, now, g.options.Weights, false)
			scores = scoreCtx.scores
			scored = len(scores) > 0
		} else {
			scores, scored = OB.Bandwidth.QualityScoresForUntried(fullProbes, tried, now, g.options.Weights)
		}
	}
	if scored {
		bestScore := -1.0
		bestDelay := math.Inf(1)
		for _, p := range ps {
			if score, ok := scores[p.Name()]; ok {
				delay := fullProbes[p.Name()].Delay
				if delay <= 0 {
					delay = float64(resultOf(p).Delay)
				}
				if delay <= 0 {
					delay = math.Inf(1)
				}
				if score > bestScore || (score == bestScore && delay < bestDelay) {
					bestScore = score
					bestDelay = delay
					best = p
				}
			}
		}
	}
	if applyHold {
		for _, p := range ps {
			if p == current && probeResultHealthy(resultOf(p), now, window) {
				if scored {
					bestScore := scores[best.Name()]
					minGain := 3.0
					if !since.IsZero() && now.Sub(since) < time.Minute {
						minGain = 15.0
					}
					if score, ok := scores[p.Name()]; ok && (score == bestScore || bestScore-score < minGain) {
						best = p
					}
				} else {
					a := resultOf(p).Delay
					b := resultOf(best).Delay
					if uint32(a) <= uint32(b)+uint32(g.tolerance) {
						best = p
					}
				}
			}
		}
		// Don't let an old latency win (even via tolerance) over a fresh
		// candidate. Keep the original fallback if every sample is old.
		// Scored and business groups retain their ranking and tiers.
		if !udp && !g.balance && g.interval > refreshAge && !coldUnknown &&
			probeResultHealthy(resultOf(best), now, window) && now.Sub(resultOf(best).Time) > refreshAge {
			scratch.stale = best
			if !g.options.Bandwidth && g.business == nil {
				var fresh C.Proxy
				for _, p := range ps {
					r := resultOf(p)
					if probeResultHealthy(r, now, refreshAge) && (fresh == nil || r.Delay < resultOf(fresh).Delay) {
						fresh = p
					}
				}
				if fresh != nil {
					best = fresh
					if current != nil && slices.Contains(ps, current) && probeResultHealthy(resultOf(current), now, refreshAge) &&
						uint32(resultOf(current).Delay) <= uint32(resultOf(fresh).Delay)+uint32(g.tolerance) {
						best = current
					}
				}
			}
		}
		if commitCurrent && (best != current || (scored && since.IsZero())) {
			nextSince := time.Time{}
			if scored && probeResultHealthy(resultOf(best), now, window) {
				nextSince = now
			}
			if udp {
				g.currentUDP, g.sinceUDP = best, nextSince
			} else {
				g.currentTCP, g.sinceTCP = best, nextSince
			}
		}
	}
	return best, scoreCtx
}

func (g *OpenBoxGroup) pick(m *C.Metadata, tried map[string]bool, reserve bool) (C.Proxy, businessTarget, businessChoice, uint64) {
	chosen, _, key, choice, lease := g.pickInternal(m, tried, reserve, reserve, reserve)
	return chosen, key, choice, lease
}

func (g *OpenBoxGroup) pickWithOptions(m *C.Metadata, tried map[string]bool, reserve, touch bool) (C.Proxy, string, businessTarget, businessChoice, uint64) {
	return g.pickInternal(m, tried, reserve, touch, reserve)
}

func (g *OpenBoxGroup) pickInternal(m *C.Metadata, tried map[string]bool, reserve, touch, commit bool) (C.Proxy, string, businessTarget, businessChoice, uint64) {
	var emergencyToProbe C.Proxy
	var coldToProbe C.Proxy
	mutate := reserve || commit
	g.mu.Lock()
	udp := m != nil && m.NetWork == C.UDP
	key, observe := businessDestination(m)
	observe = observe && g.business != nil && !udp
	chooseBusiness := observe && reserve && len(tried) == 0
	hedgeBusiness := observe && reserve && g.balance && len(tried) > 0
	current := g.currentTCP
	if udp {
		current = g.currentUDP
	}
	now := time.Now()
	window := g.freshWindow()
	holdCurrent := !g.balance && current != nil && (!udp || current.SupportUDP()) && !tried[current.Name()] &&
		!g.inDialCooldownLocked(current, udp, now, mutate) &&
		OB.HoldCurrentFor(current, OB.Condition(current.Name(), g.testUrl, g.expectedStatus))
	preferExit := g.options.SessionAffinity && reserve && !udp && len(tried) == 0 && len(g.exits) != 0
	if holdCurrent && !chooseBusiness && !preferExit {
		if !(reserve && observe && len(tried) > 0 && g.business.excluded(key, current, now)) {
			g.mu.Unlock()
			return current, current.Name(), key, businessOriginal, 0
		}
		holdCurrent = false
	}
	var businessExcluded func(C.Proxy) bool
	var conditions map[C.Proxy]balanceBusinessCondition
	if reserve && observe && (g.balance || len(tried) > 0) {
		conditions = g.business.balanceConditions(&balanceBusinessSelection{
			target: key, observe: observe, choose: chooseBusiness, hedge: hedgeBusiness,
		}, now)
		businessExcluded = func(p C.Proxy) bool {
			return conditions[p] == balanceExcluded
		}
	}
	scratch := selectionPool.Get().(*selectionScratch)
	defer scratch.release()
	fullPs, ps, emergency, coldUnknown, coldUpgrade, probeResults := g.candidatesLocked(scratch, udp, tried, touch, mutate, now, window, businessExcluded)
	if len(emergency) > 0 && reserve {
		if g.dialProbeAt == nil {
			g.dialProbeAt = map[string]time.Time{}
		}
		for _, candidate := range emergency {
			if now.Sub(g.dialProbeAt[candidate.Name()]) >= openBoxDialProbeMinSpacing {
				g.dialProbeAt[candidate.Name()] = now
				emergencyToProbe = candidate
				break
			}
		}
	}
	if holdCurrent && !chooseBusiness {
		chosen := g.consistentExitLocked(m, current, ps, probeResults, now, window)
		g.mu.Unlock()
		return chosen, current.Name(), key, businessOriginal, 0
	}
	if holdCurrent {
		if !slices.Contains(ps, current) {
			ps = append([]C.Proxy{current}, ps...)
		}
		var scoreCtx businessScoreContext
		if g.options.Bandwidth {
			scoreCtx.scores, _, scoreCtx.fallback, scoreCtx.downloadFail = OB.Bandwidth.SelectionScores(g.collectProbesLocked(ps, now, window), nil, now, g.options.Weights, false)
		}
		chosen, choice, lease := g.business.chooseAttemptWithScores(key, current, g.orderBusinessCandidatesWithResultsLocked(ps, probeResults, now, window), scoreCtx, now)
		g.mu.Unlock()
		if emergencyToProbe != nil {
			g.triggerCriticalProbe(emergencyToProbe)
		}
		return chosen, current.Name(), key, choice, lease
	}
	if len(ps) == 0 {
		g.mu.Unlock()
		return g.EmptyFallback(), "", businessTarget{}, businessOriginal, 0
	}
	targetFiltered := false
	if len(conditions) > 0 {
		// A target failure is an eligibility decision, before the shared
		// occupancy tier (or URLTest fallback backup) is chosen. Keep
		// recoveryDue candidates eligible so bounded real-flow recovery can
		// rehabilitate previously failed targets.
		eligibleFull := make([]C.Proxy, 0, len(fullPs))
		eligibleUntried := make([]C.Proxy, 0, len(ps))
		for _, p := range fullPs {
			if !businessExcluded(p) {
				eligibleFull = append(eligibleFull, p)
				if !tried[p.Name()] {
					eligibleUntried = append(eligibleUntried, p)
				}
			}
		}
		if len(eligibleUntried) > 0 {
			if len(eligibleFull) < len(fullPs) {
				targetFiltered = true
			}
			fullPs = eligibleFull
			ps = eligibleUntried
		}
	}
	var chosen C.Proxy
	var baselineName string
	choice := businessOriginal
	lease := uint64(0)
	if g.balance && reserve {
		offset := g.cursor % len(ps)
		if offset > 0 {
			rotated := make([]C.Proxy, len(ps))
			copy(rotated, ps[offset:])
			copy(rotated[len(ps)-offset:], ps[:offset])
			ps = rotated
		}
		g.cursor++
		tags := make([]string, len(ps))
		var weights map[string]float64
		freshDelays := make([]uint16, len(ps))
		minDelay := uint16(0)
		allFreshDelay := true
		for idx, p := range ps {
			name := p.Name()
			tags[idx] = name
			if r := probeResults[name]; probeResultHealthy(r, now, window) {
				freshDelays[idx] = r.Delay
				if minDelay == 0 || r.Delay < minDelay {
					minDelay = r.Delay
				}
			} else {
				allFreshDelay = false
			}
		}
		var fullProbes map[string]OB.ProbeQuality
		var scoreCtx businessScoreContext
		if g.options.Bandwidth {
			fullProbes = g.collectSelectionProbesLocked(scratch, fullPs, now, window, coldUnknown)
			if chooseBusiness || hedgeBusiness {
				scoreCtx.scores, weights, scoreCtx.fallback, scoreCtx.downloadFail = OB.Bandwidth.SelectionScores(fullProbes, tried, now, g.options.Weights, true)
			} else {
				_, weights, _ = OB.Bandwidth.LoadBalanceWeightsForUntried(fullProbes, tried, now, g.options.Weights)
			}
		}
		usedBandwidthWeights := len(weights) > 0
		if !usedBandwidthWeights {
			weights = make(map[string]float64, len(ps))
			for _, tag := range tags {
				weights[tag] = 1
			}
			scoreCtx = businessScoreContext{}
		}
		// Match sing-box non-bandwidth load balance: keep load first (weights < 2),
		// while giving a gentle preference to the low-latency window (20ms or 20%).
		if !usedBandwidthWeights && allFreshDelay && minDelay > 0 {
			cutoff := uint32(minDelay) + max(uint32(20), uint32(minDelay)/5)
			for idx, d := range freshDelays {
				if uint32(d) <= cutoff {
					weights[tags[idx]] = 1.2
				}
			}
		}
		var prefer func(int, []int) int
		if chooseBusiness || hedgeBusiness {
			origWeights := weights
			qualifiedBaseline := -1
			allQualifiedNeedEscape := false
			if usedBandwidthWeights {
				allQualifiedNeedEscape = true
				for idx, p := range ps {
					if weights[tags[idx]] > 0 {
						if qualifiedBaseline < 0 || weights[tags[idx]] > weights[tags[qualifiedBaseline]] {
							qualifiedBaseline = idx
						}
						if conditions[p] == 0 {
							allQualifiedNeedEscape = false
						}
					}
				}
				if allQualifiedNeedEscape {
					escapeWeights := make(map[string]float64, len(ps))
					for k, v := range weights {
						escapeWeights[k] = v
					}
					tiers := make([]int, len(ps))
					bestFallbackTier := -1
					for idx, p := range ps {
						if escapeWeights[tags[idx]] > 0 {
							tiers[idx] = -1
							continue
						}
						tier := OB.Bandwidth.BandwidthTier(tags[idx], now, g.options.Weights)
						tiers[idx] = tier
						if conditions[p] == 0 && tier > bestFallbackTier {
							bestFallbackTier = tier
						}
					}
					for idx := range ps {
						if escapeWeights[tags[idx]] > 0 {
							continue
						}
						if bestFallbackTier >= 0 && tiers[idx] < bestFallbackTier {
							continue
						}
						escapeWeights[tags[idx]] = OB.LoadBalanceWeightForScore(scoreCtx.fallback[tags[idx]])
					}
					weights = escapeWeights
				}
			}
			prefer = func(index int, eligible []int) int {
				logicalIdx := index
				logicalBaseline := ps[index]
				if allQualifiedNeedEscape && qualifiedBaseline >= 0 && origWeights[tags[index]] <= 0 {
					logicalIdx = qualifiedBaseline
					logicalBaseline = ps[qualifiedBaseline]
				}
				baselineName = logicalBaseline.Name()
				if freshDelays[logicalIdx] == 0 {
					return index
				}
				candidates := make([]C.Proxy, 0, len(eligible))
				for _, i := range eligible {
					if freshDelays[i] > 0 {
						candidates = append(candidates, ps[i])
					}
				}
				orderedCandidates := g.orderBusinessCandidatesWithResultsLocked(candidates, probeResults, now, window)
				var winner C.Proxy
				winner, choice, lease = g.business.chooseAttemptForBalanceWithScores(key, logicalBaseline, orderedCandidates, scoreCtx, now, hedgeBusiness)
				for _, i := range eligible {
					if ps[i] == winner {
						return i
					}
				}
				if lease != 0 {
					g.business.finishAttempt(key, winner, lease)
					choice, lease = businessOriginal, 0
				}
				return index
			}
		}
		i := OB.Bandwidth.PickWithPreference(tags, weights, g.Name(), prefer)
		if i >= 0 {
			chosen = ps[i]
		} else {
			chosen = ps[0]
		}
		if baselineName == "" {
			baselineName = chosen.Name()
		}
	} else {
		applyHold := !g.balance && len(tried) == 0 && !targetFiltered
		commitCurrent := commit && applyHold
		baseline, scoreCtx := g.baselineLocked(scratch, fullPs, ps, tried, udp, now, window, applyHold, commitCurrent, coldUnknown, chooseBusiness, probeResults)
		baselineName = baseline.Name()
		chosen = baseline
		if preferExit {
			chosen = g.consistentExitLocked(m, baseline, ps, probeResults, now, window)
		}
		if chooseBusiness {
			chosen, choice, lease = g.business.chooseAttemptWithScores(key, baseline, g.orderBusinessCandidatesWithResultsLocked(ps, probeResults, now, window), scoreCtx, now)
		}
	}
	var coldCandidate C.Proxy
	if mutate {
		if coldUpgrade != nil && coldUpgrade != g.EmptyFallback() {
			coldCandidate = coldUpgrade
		} else if coldUnknown && reserve && chosen != nil && chosen != g.EmptyFallback() {
			coldCandidate = chosen
		}
	}
	if coldCandidate != nil {
		if g.dialProbeAt == nil {
			g.dialProbeAt = map[string]time.Time{}
		}
		if now.Sub(g.dialProbeAt[coldCandidate.Name()]) >= openBoxDialProbeMinSpacing {
			g.dialProbeAt[coldCandidate.Name()] = now
			coldToProbe = coldCandidate
		}
	}
	var refresh C.Proxy
	if coldToProbe == nil && emergencyToProbe == nil {
		refresh = g.takeRefreshLocked(scratch.stale, reserve, udp, tried, now)
	}
	g.mu.Unlock()
	if emergencyToProbe != nil {
		g.triggerCriticalProbe(emergencyToProbe)
	}
	if coldToProbe != nil && coldToProbe != emergencyToProbe {
		g.triggerProbe(coldToProbe, false, time.Time{})
	}
	if refresh != nil {
		// A newer shared probe may have finished between pick and launch.
		g.triggerProbe(refresh, true, now.Add(-refreshAge))
	}
	return chosen, baselineName, key, choice, lease
}

// Retire the dialing timer once DialContext returns so long-lived or lazily
// handshaking connections are never cancelled by the per-attempt dial budget.
type dialAttemptContext struct {
	context.Context
	access          sync.Mutex
	deadline        time.Time
	active, expired bool
}

func (c *dialAttemptContext) Deadline() (time.Time, bool) {
	c.access.Lock()
	active := c.active
	deadline := c.deadline
	c.access.Unlock()
	if active {
		return deadline, true
	}
	return c.Context.Deadline()
}

func (c *dialAttemptContext) Err() error {
	c.access.Lock()
	expired := c.expired
	c.access.Unlock()
	if expired {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

type dialAttemptConn struct {
	C.Conn
	once   sync.Once
	cancel context.CancelFunc
}

func (c *dialAttemptConn) Upstream() any           { return c.Conn }
func (c *dialAttemptConn) ReaderReplaceable() bool { return true }
func (c *dialAttemptConn) WriterReplaceable() bool { return true }
func (c *dialAttemptConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.cancel)
	return err
}

func dialAttempt(parent context.Context, timeout time.Duration, proxy C.Proxy, m *C.Metadata) (C.Conn, error) {
	base, cancel := context.WithCancel(parent)
	ctx := &dialAttemptContext{Context: base, deadline: time.Now().Add(timeout), active: true}
	timer := time.AfterFunc(timeout, func() {
		ctx.access.Lock()
		expire := ctx.active
		if expire {
			ctx.active = false
			ctx.expired = true
		}
		ctx.access.Unlock()
		if expire {
			cancel()
		}
	})
	conn, err := proxy.DialContext(ctx, m)
	ctx.access.Lock()
	ctx.active = false
	expired := ctx.expired
	timer.Stop()
	ctx.access.Unlock()
	if err == nil && !expired && parent.Err() == nil {
		return &dialAttemptConn{Conn: conn, cancel: cancel}, nil
	}
	if conn != nil {
		_ = conn.Close()
	}
	cancel()
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if expired {
		return nil, context.DeadlineExceeded
	}
	return nil, err
}

type releaseConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *releaseConn) Close() error            { c.once.Do(c.release); return c.Conn.Close() }
func (c *releaseConn) Upstream() any           { return c.Conn }
func (c *releaseConn) ReaderReplaceable() bool { return true }
func (c *releaseConn) WriterReplaceable() bool { return true }

type groupConn struct {
	C.Conn
	stream N.ExtendedConn
}

// Explicitly select the observing stream over the embedded original stream.
// Unwrapping delegates to c.stream so N.UnwrapReader/N.UnwrapWriter stops at
// businessConn while first-byte observation is pending and otherwise unwraps
// through releaseConn/dialAttemptConn to the underlying syscall.Conn for
// zero-copy/splice. Close always runs on groupConn -> c.stream -> releaseConn,
// preserving occupancy release semantics.
func (c *groupConn) Read(b []byte) (int, error)      { return c.stream.Read(b) }
func (c *groupConn) Write(b []byte) (int, error)     { return c.stream.Write(b) }
func (c *groupConn) Close() error                    { return c.stream.Close() }
func (c *groupConn) ReadBuffer(b *buf.Buffer) error  { return c.stream.ReadBuffer(b) }
func (c *groupConn) WriteBuffer(b *buf.Buffer) error { return c.stream.WriteBuffer(b) }
func (c *groupConn) ReaderReplaceable() bool         { return c.stream != nil }
func (c *groupConn) WriterReplaceable() bool         { return c.stream != nil }
func (c *groupConn) Upstream() any                   { return c.stream }

type groupPacket struct {
	C.PacketConn
	once    sync.Once
	release func()
}

func (c *groupPacket) Close() error { c.once.Do(c.release); return c.PacketConn.Close() }

func (g *OpenBoxGroup) DialContext(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if g.balance {
		return g.dialBalance(ctx, m)
	}
	deadline := time.Now().Add(openBoxDialTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	proxies := g.GetProxies(false)
	maxAttempts := min(len(proxies), openBoxURLTestMaxAttempts)
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	tried := map[string]bool{}
	var last error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if last != nil {
				return nil, last
			}
			return nil, context.DeadlineExceeded
		}
		p, baselineName, key, choice, lease := g.pickWithOptions(m, tried, true, true)
		if p == g.EmptyFallback() {
			break
		}
		tried[p.Name()] = true
		budget := remaining
		if attempt < maxAttempts-1 && len(proxies) > len(tried) {
			budget = remaining / 2
			capBudget := 4 * time.Second
			if OB.HoldCurrentFor(p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus)) {
				capBudget = 2 * time.Second
			}
			if budget > capBudget {
				budget = capBudget
			}
		}
		if budget <= 0 {
			budget = remaining
		}
		started := time.Now()
		conn, err := dialAttempt(ctx, budget, p, m)
		if err != nil {
			last = err
			if ctx.Err() != nil || OB.IsLocalResourceError(err) {
				if _, valid := businessDestination(m); g.business != nil && valid {
					g.business.finishAttempt(key, p, lease)
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, err
			}
			g.recordDialFailure(p, false)
			if _, valid := businessDestination(m); g.business != nil && valid {
				if budget >= time.Second && businessDialFailure(err) {
					g.business.record(key, p, time.Now(), 0)
				}
				g.business.finishAttempt(key, p, lease)
			}
			continue
		}
		if g.options.SessionAffinity {
			g.rememberExit(m, p, started)
		}
		var stream net.Conn = conn
		if g.business != nil {
			if _, ok := businessDestination(m); ok {
				chosenProxy := p
				stream = g.business.wrapConnWithFailure(ctx, stream, key, chosenProxy, choice, baselineName, started, lease, func() {
					g.recordDialFailure(chosenProxy, false)
				})
			}
		}
		conn.AppendToChains(g)
		return &groupConn{Conn: conn, stream: N.NewExtendedConn(stream)}, nil
	}
	if last != nil {
		return nil, last
	}
	return g.EmptyFallback().DialContext(ctx, m)
}

type openBoxBalanceResult struct {
	conn         C.Conn
	proxy        C.Proxy
	baselineName string
	key          businessTarget
	choice       businessChoice
	lease        uint64
	started      time.Time
	observe      bool
	release      func()
	err          error
}

type openBoxPendingAttempt struct {
	proxy   C.Proxy
	cancel  context.CancelFunc
	started time.Time
}

func (g *OpenBoxGroup) dialBalance(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	deadline := time.Now().Add(openBoxDialTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	results := make(chan openBoxBalanceResult, openBoxBalanceParallel)
	pending := make(map[string]openBoxPendingAttempt)
	tried := map[string]bool{}
	defer func() {
		for _, item := range pending {
			item.cancel()
		}
		if count := len(pending); count > 0 {
			go func() {
				for range count {
					r := <-results
					if r.err == nil {
						_ = r.conn.Close()
						r.release()
						if r.observe {
							g.business.finishAttempt(r.key, r.proxy, r.lease)
						}
					}
				}
			}()
		}
	}()

	start := func() bool {
		if ctx.Err() != nil || time.Until(deadline) <= 0 || len(pending) >= openBoxBalanceParallel {
			return false
		}
		p, baselineName, key, choice, lease := g.pickWithOptions(m, tried, true, true)
		if p == g.EmptyFallback() || tried[p.Name()] {
			return false
		}
		tried[p.Name()] = true
		_, validDst := businessDestination(m)
		observe := g.business != nil && validDst && (m == nil || m.NetWork != C.UDP)
		attemptCtx, cancel := context.WithCancel(ctx)
		var releaseOnce sync.Once
		release := func() {
			releaseOnce.Do(func() {
				OB.Bandwidth.Release(p.Name(), []string{g.Name()})
			})
		}
		started := time.Now()
		pending[p.Name()] = openBoxPendingAttempt{proxy: p, cancel: cancel, started: started}
		budget := min(openBoxDialAttemptTimeout, time.Until(deadline))
		go func() {
			conn, err := dialAttempt(attemptCtx, budget, p, m)
			if err != nil {
				callerTimeout := budget < openBoxDialAttemptTimeout && errors.Is(err, context.DeadlineExceeded)
				failed := attemptCtx.Err() == nil && ctx.Err() == nil && !callerTimeout && time.Now().Before(deadline)
				if failed && !OB.IsLocalResourceError(err) {
					g.recordDialFailure(p, false)
					if observe && budget >= time.Second && businessDialFailure(err) {
						g.business.record(key, p, time.Now(), 0)
					}
				}
				if observe {
					g.business.finishAttempt(key, p, lease)
				}
				release()
				cancel()
			}
			results <- openBoxBalanceResult{
				conn:         conn,
				proxy:        p,
				baselineName: baselineName,
				key:          key,
				choice:       choice,
				lease:        lease,
				started:      started,
				observe:      observe,
				release:      func() { cancel(); release() },
				err:          err,
			}
		}()
		return true
	}

	stagger := time.NewTicker(openBoxBalanceHedgeStagger)
	defer stagger.Stop()
	timer := time.NewTimer(max(time.Until(deadline), 0))
	defer timer.Stop()
	var last error
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(pending) == 0 && !start() {
			if last != nil {
				return nil, last
			}
			return g.EmptyFallback().DialContext(ctx, m)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			if last != nil {
				return nil, last
			}
			return nil, context.DeadlineExceeded
		case <-stagger.C:
			if len(pending) < openBoxBalanceParallel {
				start()
			}
		case r := <-results:
			delete(pending, r.proxy.Name())
			if r.err == nil {
				var stalled []C.Proxy
				if ctx.Err() == nil && len(pending) > 0 {
					now := time.Now()
					for _, item := range pending {
						if now.Sub(item.started) >= openBoxBalanceHedgeStagger {
							stalled = append(stalled, item.proxy)
						}
					}
				}
				g.recordHedgeOutcome(r.proxy.Name(), stalled)
				var stream net.Conn = r.conn
				if r.observe {
					chosenProxy := r.proxy
					stream = g.business.wrapConnWithFailure(ctx, stream, r.key, chosenProxy, r.choice, r.baselineName, r.started, r.lease, func() {
						g.recordDialFailure(chosenProxy, false)
					})
				}
				stream = &releaseConn{Conn: stream, release: r.release}
				r.conn.AppendToChains(g)
				return &groupConn{Conn: r.conn, stream: N.NewExtendedConn(stream)}, nil
			}
			last = r.err
			if OB.IsLocalResourceError(r.err) {
				// All members share these local resources. The deferred cleanup
				// cancels outstanding hedges and releases their reservations.
				return nil, r.err
			}
			start()
		}
	}
}

func (g *OpenBoxGroup) ListenPacketContext(ctx context.Context, m *C.Metadata) (C.PacketConn, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	proxies := g.GetProxies(false)
	maxAttempts := min(len(proxies), openBoxURLTestMaxAttempts)
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	tried := map[string]bool{}
	var last error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		p, _, _, _, _ := g.pickWithOptions(m, tried, true, true)
		if p == g.EmptyFallback() {
			break
		}
		tried[p.Name()] = true
		pc, err := p.ListenPacketContext(ctx, m)
		if err != nil {
			last = err
			if g.balance {
				OB.Bandwidth.Release(p.Name(), []string{g.Name()})
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if OB.IsLocalResourceError(err) {
				return nil, err
			}
			g.recordDialFailure(p, true)
			continue
		}
		pc.AppendToChains(g)
		if g.balance {
			return &groupPacket{PacketConn: pc, release: func() { OB.Bandwidth.Release(p.Name(), []string{g.Name()}) }}, nil
		}
		return pc, nil
	}
	if last != nil {
		return nil, last
	}
	return g.EmptyFallback().ListenPacketContext(ctx, m)
}

func (g *OpenBoxGroup) Unwrap(m *C.Metadata, touch bool) C.Proxy {
	p, _, _, _, _ := g.pickInternal(m, nil, false, touch, false)
	return p
}
func (g *OpenBoxGroup) Now() string { return g.Unwrap(nil, false).Name() }

// Reselect commits the current best selection for URLTest groups while
// preserving the 60-second anti-oscillation hold and tolerance.
func (g *OpenBoxGroup) Reselect() {
	if g.balance {
		return
	}
	_, _, _, _, _ = g.pickInternal(nil, nil, false, false, true)
}

// ReselectBandwidth re-evaluates selection while preserving the 60-second
// anti-oscillation hold (matching sing-box URLTestGroup.selectBandwidth).
func (g *OpenBoxGroup) ReselectBandwidth() {
	if !g.options.Bandwidth || g.balance {
		return
	}
	g.Reselect()
}

// AccelerateBandwidthProbes fast-tracks initial health probes for members that
// hold a fresh valid bandwidth sample but have not completed their first probe
// yet, using a small bounded worker pool and active-group priority.
func (g *OpenBoxGroup) AccelerateBandwidthProbes() {
	if !g.options.Bandwidth || g.testUrl == "" || !OB.DownloadWeightEnabled(g.options.Weights) {
		return
	}
	if !g.accelRunning.CompareAndSwap(false, true) {
		return
	}
	now := time.Now()
	type accelItem struct {
		proxy C.Proxy
		score float64
	}
	var targets []accelItem
	for _, p := range g.GetProxies(false) {
		if p == nil {
			continue
		}
		cond := OB.Condition(p.Name(), g.testUrl, g.expectedStatus)
		if !OB.Bandwidth.HasFreshSample(p.Name(), now) || !OB.ConfirmedFailure(p, cond).IsZero() {
			continue
		}
		if r := OB.ResultFor(p, cond); !r.Time.IsZero() {
			continue
		}
		targets = append(targets, accelItem{proxy: p, score: OB.Bandwidth.DownloadScore(p.Name(), now)})
	}
	if len(targets) == 0 {
		g.accelRunning.Store(false)
		return
	}
	slices.SortStableFunc(targets, func(a, b accelItem) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
	if len(targets) > openBoxColdAccelMaxNodes {
		targets = targets[:openBoxColdAccelMaxNodes]
	}
	testURL, expected, interval, owner := g.testUrl, g.expectedStatus, g.interval, g.Name()
	probeTimeout := g.probeTimeout
	if probeTimeout <= 0 {
		probeTimeout = OB.DefaultProbeTimeout()
	}
	go func() {
		defer g.accelRunning.Store(false)
		var ranges utils.IntRanges[uint16]
		if expected != "" {
			ranges, _ = utils.NewUnsignedRanges[uint16](expected)
		}
		work := make(chan C.Proxy, len(targets))
		for _, item := range targets {
			work <- item.proxy
		}
		close(work)
		workers := min(openBoxColdAccelWorkers, len(targets))
		var wg sync.WaitGroup
		var firstReselect sync.Once
		var mu sync.Mutex
		succeeded := false
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for p := range work {
					cond := OB.Condition(p.Name(), testURL, expected)
					if !OB.ResultFor(p, cond).Time.IsZero() {
						continue
					}
					probeCtx := OB.WithProbeOptions(context.Background(), OB.ProbeOptions{
						Interval:    interval,
						Timeout:     probeTimeout,
						Force:       false,
						Priority:    "background",
						Owner:       owner,
						ActiveGroup: true,
					})
					if delay, err := p.URLTest(probeCtx, testURL, ranges); err == nil && delay > 0 {
						mu.Lock()
						succeeded = true
						mu.Unlock()
						firstReselect.Do(g.ReselectBandwidth)
					}
				}
			}()
		}
		wg.Wait()
		mu.Lock()
		ok := succeeded
		mu.Unlock()
		if ok {
			g.ReselectBandwidth()
		}
	}()
}

// ReplacementReady is rechecked before closing each failed connection.
// The group may record a new dial failure while the tracker is being scanned.
func (g *OpenBoxGroup) ReplacementReady(p C.Proxy, udp bool, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.inDialCooldownLocked(p, udp, now, false)
}

// Prove that this group's new connections can avoid the failed leaf.
func (g *OpenBoxGroup) FailedConnection(leaf string, udp bool, now time.Time) (C.Proxy, C.Proxy, OB.ProbeCondition, time.Duration) {
	var failed, replacement C.Proxy
	maxAge := g.freshWindow()
	for _, member := range g.GetProxies(false) {
		if _, nested := member.Adapter().(ProxyGroup); nested {
			// Skip nested groups as replacement proof, but do not abort closing
			// confirmed-failed direct leaf connections in the same group.
			continue
		}
		if member.Name() == leaf {
			condition := OB.Condition(leaf, g.testUrl, g.expectedStatus)
			if !OB.ConfirmedFailure(member, condition).IsZero() {
				failed = member
			}
		} else if replacement == nil && (!udp || member.SupportUDP()) &&
			OB.ProbeHealthy(member, OB.Condition(member.Name(), g.testUrl, g.expectedStatus), now, maxAge) &&
			g.ReplacementReady(member, udp, now) {
			replacement = member
		}
	}
	return failed, replacement, OB.Condition(leaf, g.testUrl, g.expectedStatus), maxAge
}
func (g *OpenBoxGroup) Set(string) error {
	return errors.New("automatic Open-Box group cannot be pinned")
}
func (g *OpenBoxGroup) ForceSet(string) {}
func (g *OpenBoxGroup) SupportUDP() bool {
	if g.disableUDP {
		return false
	}
	for _, p := range g.GetProxies(false) {
		if p.SupportUDP() {
			return true
		}
	}
	return false
}
func (g *OpenBoxGroup) IsL3Protocol(m *C.Metadata) bool { return g.Unwrap(m, false).IsL3Protocol(m) }
func collectMihomoBandwidthMembers(proxies []C.Proxy, visited map[string]bool, out []string) []string {
	for _, p := range proxies {
		if p == nil {
			continue
		}
		name := p.Name()
		if name == "" || visited[name] {
			continue
		}
		visited[name] = true
		out = append(out, name)
		if pg, ok := p.Adapter().(interface{ GetProxies(bool) []C.Proxy }); ok {
			out = collectMihomoBandwidthMembers(pg.GetProxies(false), visited, out)
		}
	}
	return out
}

func (g *OpenBoxGroup) BandwidthMembers() []string {
	if !g.options.Bandwidth {
		return nil
	}
	return collectMihomoBandwidthMembers(g.GetProxies(false), map[string]bool{g.Name(): true}, nil)
}

func (g *OpenBoxGroup) bandwidthHealthyVisited(tag string, visited map[string]bool) bool {
	now := time.Now()
	window := g.freshWindow()
	var walk func(proxies []C.Proxy) bool
	walk = func(proxies []C.Proxy) bool {
		for _, p := range proxies {
			if p == nil {
				continue
			}
			if p.Name() == tag {
				g.mu.Lock()
				ready := g.healthyWithWindow(p, now, window) && !g.inDialCooldownLocked(p, false, now, false)
				g.mu.Unlock()
				return ready
			}
			name := p.Name()
			if name == "" || visited[name] {
				continue
			}
			visited[name] = true
			if subOB, ok := p.Adapter().(*OpenBoxGroup); ok {
				if subOB.bandwidthHealthyVisited(tag, visited) {
					return true
				}
				continue
			}
			if subBW, ok := p.Adapter().(interface{ BandwidthHealthy(string) bool }); ok {
				if subBW.BandwidthHealthy(tag) {
					return true
				}
				continue
			}
			if pg, ok := p.Adapter().(interface{ GetProxies(bool) []C.Proxy }); ok {
				if walk(pg.GetProxies(false)) {
					return true
				}
			}
		}
		return false
	}
	return walk(g.GetProxies(false))
}

func (g *OpenBoxGroup) BandwidthHealthy(tag string) bool {
	return g.bandwidthHealthyVisited(tag, map[string]bool{g.Name(): true})
}

// Healthy describes fresh TCP health after dial cooldown. ProbeHealthy keeps
// the network probe signal separate. UDP failures do not suppress TCP.
type openBoxBalanceMember struct {
	Name             string `json:"name"`
	Tag              string `json:"tag"`
	Active           int    `json:"active"`
	Delay            uint16 `json:"delay"`
	ProbeHealthy     bool   `json:"probeHealthy"`
	Healthy          bool   `json:"healthy"`
	CheckedAt        int64  `json:"checkedAt"`
	DialFailedAt     int64  `json:"dialFailedAt,omitempty"`
	TCPCooldownUntil int64  `json:"tcpCooldownUntil,omitempty"`
	UDPCooldownUntil int64  `json:"udpCooldownUntil,omitempty"`
}

func (g *OpenBoxGroup) MarshalJSON() ([]byte, error) {
	proxies := g.GetProxies(false)
	window := g.freshWindow()
	all := make([]string, 0, len(proxies))
	var healthyProxies []C.Proxy
	var members []openBoxBalanceMember
	if g.business != nil {
		healthyProxies = make([]C.Proxy, 0, len(proxies))
	}
	if g.balance {
		members = make([]openBoxBalanceMember, 0, len(proxies))
	}
	g.mu.Lock()
	scratch := selectionPool.Get().(*selectionScratch)
	scratch.snapshots = OB.SnapshotCandidatesInto(scratch.snapshots, proxies, g.testUrl, g.expectedStatus)
	snapshots := scratch.snapshots
	now := time.Now()
	for i, p := range proxies {
		name := p.Name()
		all = append(all, name)
		r := snapshots[i].Result
		probeOK := probeResultHealthy(r, now, window)
		cooling := g.inDialCooldownWithResultLocked(name, false, now, false, r)
		if g.business != nil && isBusinessProxy(p) && probeOK && !cooling {
			healthyProxies = append(healthyProxies, p)
		}
		if !g.balance {
			continue
		}
		member := openBoxBalanceMember{Name: name, Tag: name, ProbeHealthy: probeOK, Healthy: probeOK && !cooling, Delay: r.Delay}
		if !r.Time.IsZero() {
			member.CheckedAt = r.Time.UnixMilli()
		}
		if cooling {
			failed := g.dialFailedTCP[name]
			member.DialFailedAt = failed.UnixMilli()
			member.TCPCooldownUntil = failed.Add(openBoxDialFailCooldown).UnixMilli()
		}
		if g.inDialCooldownWithResultLocked(name, true, now, false, r) {
			failed := g.dialFailedUDP[name]
			member.DialFailedAt = max(member.DialFailedAt, failed.UnixMilli())
			member.UDPCooldownUntil = failed.Add(openBoxDialFailCooldown).UnixMilli()
		}
		members = append(members, member)
	}
	g.mu.Unlock()
	scratch.release()
	body := map[string]any{"type": g.Type().String(), "now": g.Now(), "all": all, "testUrl": g.testUrl, "expectedStatus": g.expectedStatus}
	if g.balance {
		for i := range members {
			members[i].Active = OB.Bandwidth.Active(members[i].Name, g.Name())
		}
		body["loadBalance"] = members
	}
	if g.business != nil {
		status := g.business.snapshot(now)
		hasBackup := len(healthyProxies) >= 2
		if hasBackup && g.balance && g.options.Bandwidth {
			probes := g.collectProbesLocked(healthyProxies, now, window)
			scores, weights, ok := OB.Bandwidth.LoadBalanceWeightsForUntried(probes, nil, now, g.options.Weights)
			if ok && len(weights) > 0 {
				topScore := -1.0
				for tag, w := range weights {
					if w > 0 {
						if sc, has := scores[tag]; has && sc > topScore {
							topScore = sc
						}
					}
				}
				eligible := 0
				for tag, w := range weights {
					if w > 0 {
						if sc, has := scores[tag]; has && topScore-sc <= businessPeerScoreMargin {
							eligible++
						}
					}
				}
				hasBackup = eligible >= 2
			}
		}
		status.HasBackup = hasBackup
		body["businessPreference"] = status
	}
	return json.Marshal(body)
}

type groupDelayKey struct {
	url, expected, priority string
	timeout, interval       time.Duration
	force                   bool
}

type groupDelayCheck struct {
	done     chan struct{}
	shared   bool
	complete bool
	result   map[string]uint16
	err      error
}

func (g *OpenBoxGroup) URLTest(ctx context.Context, url string, expected utils.IntRanges[uint16]) (map[string]uint16, error) {
	if url == "" {
		url = g.testUrl
	}
	if expected == nil && g.expectedStatus != "" {
		if parsed, err := utils.NewUnsignedRanges[uint16](g.expectedStatus); err == nil {
			expected = parsed
		}
	}
	// A second reader must not assemble a mix of the previous sweep's cached
	// results and those of an in-flight refresh. A forced refresh, conversely,
	// cannot be satisfied by a cache-only sweep.
	o := OB.ProbeOptionsFromContext(ctx)
	key := groupDelayKey{
		url: url, expected: expected.String(), priority: o.Priority,
		timeout: o.Timeout, interval: o.Interval, force: o.Force || o.Interval <= 0,
	}
	if key.priority == "" {
		key.priority = "background"
	}
	var check *groupDelayCheck
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		g.mu.Lock()
		forced := key
		forced.force = true
		running := g.delayChecks[forced]
		if running == nil {
			running = g.delayChecks[key]
		}
		if running == nil {
			if g.delayChecks == nil {
				g.delayChecks = make(map[groupDelayKey]*groupDelayCheck)
			}
			check = &groupDelayCheck{done: make(chan struct{})}
			g.delayChecks[key] = check
			g.mu.Unlock()
			break
		}
		running.shared = true
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-running.done:
			if running.complete {
				return maps.Clone(running.result), running.err
			}
			// A canceled leader may have stopped before dispatching all
			// members. Retry under our own context instead of using partial data.
		}
	}
	res, err := g.GroupBase.URLTest(ctx, url, expected)
	if err == nil && ctx.Err() == nil && !g.balance {
		g.Reselect()
	}
	g.mu.Lock()
	delete(g.delayChecks, key)
	if check.shared && ctx.Err() == nil {
		check.result, check.err, check.complete = maps.Clone(res), err, true
	}
	close(check.done)
	g.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return res, err
}
