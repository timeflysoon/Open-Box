package urltest

import (
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/option"
)

// Measurements are selection hints, never health results. State belongs to one
// kernel history, not a global registry shared by unrelated cores.
type BandwidthSample struct {
	Mbps       float64 `json:"mbps"`
	At         int64   `json:"at"`
	PeriodMs   int64   `json:"periodMs"`
	FailCount  int     `json:"failCount,omitempty"`
	FailWeight float64 `json:"failWeight,omitempty"`
}

func effectiveFailWeight(v BandwidthSample) float64 {
	if v.FailWeight > 0 && !math.IsNaN(v.FailWeight) && !math.IsInf(v.FailWeight, 0) {
		return v.FailWeight
	}
	if v.FailCount > 0 {
		return float64(v.FailCount)
	}
	return 0
}

type ProbeQualityBaseline struct {
	Delay        float64 `json:"delay,omitempty"`
	Jitter       float64 `json:"jitter,omitempty"`
	HasJitter    bool    `json:"hasJitter,omitempty"`
	Availability float64 `json:"availability,omitempty"`
	Checks       int     `json:"checks,omitempty"`
	Failures     int     `json:"failures,omitempty"`
	At           int64   `json:"at"`
}

type BandwidthState struct {
	enabled          atomic.Bool
	scoreBuffers     sync.Pool // temporary *[]scoreInput slices, scoped to this history
	aliases          map[string]string
	access           sync.Mutex
	samples          map[string]BandwidthSample
	failed           map[string]BandwidthSample
	quality          map[string]ProbeQualityBaseline
	qualityCondition ProbeCondition
	active           map[string]int
	byIdentity       map[string]int // occupancy across aliases, updated under access with active
	groups           map[string]map[string]int
	monitoring       map[string]ProbeCondition
}

func (s *BandwidthState) SetMonitoring(conditions []ProbeCondition) {
	s.access.Lock()
	defer s.access.Unlock()
	s.monitoring = make(map[string]ProbeCondition, len(conditions))
	for _, c := range conditions {
		s.monitoring[c.Tag] = c
	}
}
func (s *BandwidthState) Monitoring(tag string) (ProbeCondition, bool) {
	s.access.Lock()
	defer s.access.Unlock()
	c, ok := s.monitoring[tag]
	return c, ok
}

func (s *HistoryStorage) Bandwidth() *BandwidthState {
	s.bandwidthOnce.Do(func() { s.bandwidth = &BandwidthState{active: map[string]int{}, groups: map[string]map[string]int{}} })
	return s.bandwidth
}
func (s *BandwidthState) SetAliases(aliases map[string]string) bool {
	s.access.Lock()
	defer s.access.Unlock()
	if maps.Equal(s.aliases, aliases) {
		return false
	}
	// A reload may drop a tag while existing sessions still occupy its
	// physical exit. Preserve that accounting without mutating the caller.
	next := make(map[string]string, len(aliases))
	maps.Copy(next, aliases)
	for tag, id := range s.aliases {
		if _, ok := next[tag]; !ok && s.active[tag] > 0 {
			next[tag] = id
		}
	}
	if maps.Equal(s.aliases, next) {
		return false
	}
	s.aliases = next
	s.byIdentity = nil
	if len(next) != 0 {
		s.byIdentity = make(map[string]int, len(s.active))
		for tag, n := range s.active {
			s.byIdentity[s.identityLocked(tag)] += n
		}
	}
	return true
}
func (s *BandwidthState) identityLocked(tag string) string {
	if id := s.aliases[tag]; id != "" {
		return id
	}
	return tag
}
func (s *BandwidthState) Replace(samples map[string]BandwidthSample) bool {
	s.access.Lock()
	defer s.access.Unlock()
	changed := !maps.Equal(s.samples, samples)
	s.samples = samples
	return changed
}
func (s *BandwidthState) SetFailed(failed map[string]BandwidthSample) bool {
	s.access.Lock()
	defer s.access.Unlock()
	changed := !maps.Equal(s.failed, failed)
	s.failed = failed
	return changed
}

func (s *BandwidthState) SetQuality(cond ProbeCondition, quality map[string]ProbeQualityBaseline) bool {
	if cond.Expected == "*" {
		cond.Expected = ""
	}
	s.access.Lock()
	defer s.access.Unlock()
	changed := s.qualityCondition != cond || !maps.Equal(s.quality, quality)
	s.qualityCondition = cond
	s.quality = quality
	return changed
}

const baselineQualityMaxAgeMs = 24 * 3600 * 1000

func (s *BandwidthState) mergeQualityLocked(tag, probeURL, probeExpected string, local ProbeQuality, nowMs int64) ProbeQuality {
	if probeURL == "" {
		probeURL = "http://www.gstatic.com/generate_204"
	}
	if probeExpected == "*" {
		probeExpected = ""
	}
	if s.qualityCondition.URL != "" && (s.qualityCondition.URL != probeURL || s.qualityCondition.Expected != probeExpected) {
		local.BaselineApplied = true
		return local
	}
	b, ok := s.quality[tag]
	if !ok || b.At <= 0 {
		local.BaselineApplied = true
		return local
	}
	age := nowMs - b.At
	if age < -60_000 || age > baselineQualityMaxAgeMs {
		local.BaselineApplied = true
		return local
	}
	merged := local
	if b.Delay > 0 && !math.IsNaN(b.Delay) && !math.IsInf(b.Delay, 0) {
		merged.Delay = b.Delay
	}
	if b.HasJitter && !math.IsNaN(b.Jitter) && !math.IsInf(b.Jitter, 0) && b.Jitter >= 0 {
		merged.Jitter = b.Jitter
		merged.HasJitter = true
	}
	panelDegraded := b.Checks >= 3 && b.Failures >= 2 && !math.IsNaN(b.Availability) && !math.IsInf(b.Availability, 0) && b.Availability >= 0 && b.Availability < 85
	localDegraded := (local.HasAvailability || local.Availability > 0) && !math.IsNaN(local.Availability) && !math.IsInf(local.Availability, 0) && local.Availability < 85
	if panelDegraded && localDegraded {
		merged.Availability = min(b.Availability, local.Availability)
		merged.HasAvailability = true
	} else if panelDegraded {
		merged.Availability = b.Availability
		merged.HasAvailability = true
	} else if localDegraded {
		merged.Availability = local.Availability
		merged.HasAvailability = true
	} else {
		merged.Availability = 0
		merged.HasAvailability = false
	}
	merged.BaselineApplied = true
	return merged
}

func (s *BandwidthState) MergeQuality(tag, probeURL, probeExpected string, local ProbeQuality, now time.Time) ProbeQuality {
	if s == nil {
		local.BaselineApplied = true
		return local
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	defer s.access.Unlock()
	return s.mergeQualityLocked(tag, probeURL, probeExpected, local, nowMs)
}

// MergeQualities applies one coherent baseline to a caller-owned probe map.
func (s *BandwidthState) MergeQualities(probes map[string]ProbeQuality, probeURL, probeExpected string, now time.Time) {
	if len(probes) == 0 {
		return
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	defer s.access.Unlock()
	for tag, p := range probes {
		probes[tag] = s.mergeQualityLocked(tag, probeURL, probeExpected, p, nowMs)
	}
}

func bandwidthMedian(v []float64) float64 {
	slices.Sort(v)
	n := len(v)
	if n == 0 {
		return 0
	}
	if n%2 == 0 {
		return (v[n/2-1] + v[n/2]) / 2
	}
	return v[n/2]
}

func resolveNodeScoreWeights(configured *option.NodeScoreWeights) option.NodeScoreWeights {
	weights := option.NodeScoreWeights{Latency: 40, Download: 30, Jitter: 30}
	if configured != nil && configured.Valid() {
		weights = *configured
	}
	return weights
}

func DownloadWeightEnabled(configured *option.NodeScoreWeights) bool {
	return resolveNodeScoreWeights(configured).Download > 0
}

func (s *BandwidthState) freshBandwidthLocked(tag string, nowMs int64) (float64, float64, bool) {
	v := s.samples[tag]
	age := nowMs - v.At
	if v.Mbps > 0 && !math.IsNaN(v.Mbps) && !math.IsInf(v.Mbps, 0) && v.PeriodMs > 0 && age >= 0 && age/2 < v.PeriodMs {
		fw := effectiveFailWeight(v)
		if IsDownloadPenalizedToFailed(v.Mbps, fw) {
			return 0, 0, false
		}
		return v.Mbps, fw, true
	}
	return 0, 0, false
}

func (s *BandwidthState) freshDownloadFailedLocked(tag string, nowMs int64) bool {
	if v, ok := s.samples[tag]; ok && v.PeriodMs > 0 {
		if age := nowMs - v.At; age >= 0 && age/2 < v.PeriodMs && v.Mbps > 0 && !math.IsNaN(v.Mbps) && !math.IsInf(v.Mbps, 0) && IsDownloadPenalizedToFailed(v.Mbps, effectiveFailWeight(v)) {
			return true
		}
	}
	if f, ok := s.failed[tag]; ok && f.PeriodMs > 0 {
		if fAge := nowMs - f.At; fAge >= 0 && fAge/2 < f.PeriodMs {
			return true
		}
	}
	return false
}

func (s *BandwidthState) IsDownloadFailed(tag string, now time.Time, configured *option.NodeScoreWeights) bool {
	if !DownloadWeightEnabled(configured) {
		return false
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	defer s.access.Unlock()
	if _, _, ok := s.freshBandwidthLocked(tag, nowMs); ok {
		return false
	}
	return s.freshDownloadFailedLocked(tag, nowMs)
}

// HasFreshSample reports whether tag currently has an unexpired valid download
// bandwidth measurement.
func (s *BandwidthState) HasFreshSample(tag string, now time.Time) bool {
	if s == nil {
		return false
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	_, _, ok := s.freshBandwidthLocked(tag, nowMs)
	s.access.Unlock()
	return ok
}

// DownloadScore returns the penalized 0..100 download dimension score for a
// fresh valid sample, or 0 if tag has no fresh valid sample.
func (s *BandwidthState) DownloadScore(tag string, now time.Time) float64 {
	if s == nil {
		return 0
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	mbps, failWeight, ok := s.freshBandwidthLocked(tag, nowMs)
	s.access.Unlock()
	if !ok {
		return 0
	}
	return downloadQualityScore(mbps, failWeight)
}

// HasActive reports whether tag currently has at least one active connection or
// pending dial across any group.
func (s *BandwidthState) HasActive(tag string) bool {
	if s == nil {
		return false
	}
	s.access.Lock()
	active := s.active[tag] > 0
	s.access.Unlock()
	return active
}

// BandwidthTier classifies a healthy candidate into the three-tier hierarchy:
//
//	2 = fresh valid bandwidth measurement (or download weight == 0)
//	1 = unmeasured (neither fresh sample nor fresh probe failure)
//	0 = fresh bandwidth probe failure
func (s *BandwidthState) BandwidthTier(tag string, now time.Time, configured *option.NodeScoreWeights) int {
	if !DownloadWeightEnabled(configured) {
		return 2
	}
	nowMs := now.UnixMilli()
	s.access.Lock()
	defer s.access.Unlock()
	if _, _, ok := s.freshBandwidthLocked(tag, nowMs); ok {
		return 2
	}
	if s.freshDownloadFailedLocked(tag, nowMs) {
		return 0
	}
	return 1
}

// scoreInput is a per-pick snapshot, never a cache of previous rankings. Expiry,
// probe identity, baseline and failure decisions are resolved on every call.
// One slice replaces three temporary maps and lets all score tiers use the same
// observations without holding the reservation lock during scoring.
type scoreInput struct {
	tag              string
	probe            ProbeQuality
	mbps, failWeight float64
	failed           bool
}

const maxRetainedScoreInputs = 1024

func (s *BandwidthState) scoreInputs(probes map[string]ProbeQuality, now time.Time, weights option.NodeScoreWeights) *[]scoreInput {
	var buf *[]scoreInput
	if len(probes) <= maxRetainedScoreInputs {
		buf, _ = s.scoreBuffers.Get().(*[]scoreInput)
	}
	if buf == nil {
		buf = new([]scoreInput)
	}
	if cap(*buf) < len(probes) {
		*buf = make([]scoreInput, 0, len(probes))
	}
	rows := (*buf)[:0]
	nowMs := now.UnixMilli()
	s.access.Lock()
	for tag, p := range probes {
		if !p.BaselineApplied && s.qualityCondition.URL == "" {
			p = s.mergeQualityLocked(tag, "", "", p, nowMs)
		}
		r := scoreInput{tag: tag, probe: p}
		if weights.Download > 0 {
			var ok bool
			r.mbps, r.failWeight, ok = s.freshBandwidthLocked(tag, nowMs)
			if !ok {
				r.failed = s.freshDownloadFailedLocked(tag, nowMs)
			}
		}
		rows = append(rows, r)
	}
	s.access.Unlock()
	*buf = rows
	return buf
}

func (s *BandwidthState) releaseScoreInputs(buf *[]scoreInput) {
	if cap(*buf) > maxRetainedScoreInputs {
		return
	}
	clear(*buf) // release node names when a subscription or tag is removed
	*buf = (*buf)[:0]
	s.scoreBuffers.Put(buf)
}

func (r *scoreInput) tier() int {
	if r.mbps > 0 {
		return 2
	}
	if r.failed {
		return 0
	}
	return 1
}

func (r *scoreInput) score(weights option.NodeScoreWeights) (float64, bool) {
	return qualityScoreWithState(r.probe, r.mbps, r.failWeight, r.failed, weights)
}

func allScores(rows []scoreInput, weights option.NodeScoreWeights, includeFailures bool) (map[string]float64, map[string]bool) {
	scores := make(map[string]float64, len(rows))
	var failed map[string]bool
	for i := range rows {
		r := &rows[i]
		if sc, ok := r.score(weights); ok {
			scores[r.tag] = sc
		}
		if includeFailures && r.failed {
			if failed == nil {
				failed = make(map[string]bool)
			}
			failed[r.tag] = true
		}
	}
	return scores, failed
}

// AllQualityScores computes fixed-denominator quality scores for every healthy
// candidate in probes without tier filtering (using fresh bandwidth when
// available, conservative non-download estimate when unmeasured, or 0 when failed).
// Useful for escape/fallback ranking and gradients.
func (s *BandwidthState) AllQualityScores(probes map[string]ProbeQuality, now time.Time, configured *option.NodeScoreWeights) map[string]float64 {
	if len(probes) == 0 {
		return nil
	}
	config := resolveNodeScoreWeights(configured)
	rows := s.scoreInputs(probes, now, config)
	defer s.releaseScoreInputs(rows)
	scores, _ := allScores(*rows, config, false)
	return scores
}

// Use fresh measurements from the current path. When download bandwidth is
// weighted, enforce a strict three-tier priority:
//  1. Measured healthy nodes (fresh valid bandwidth sample) — unmeasured and
//     bandwidth-failed nodes are omitted from scores so they never hijack Now(),
//     enter the LoadBalance main pool, or pass businessPreference peerQuality.
//  2. Unmeasured healthy nodes (when no healthy measured node exists and some
//     candidates have fresh bandwidth probe failures) — scored with the fixed
//     total-weight denominator (0.85x measured non-download estimate for unmeasured
//     download) so they strictly outrank explicitly failed nodes (with
//     latency/neutral fallback for Download=100%).
//  3. Full-group unmeasured or full-group failed — keep scoring all healthy
//     nodes with the fixed total-weight denominator whenever non-download
//     dimensions or availability decay can differentiate them (unmeasured uses
//     conservative 0.85x estimate; failed download counts as 0); only return false
//     for pure Download=100% with no bandwidth samples and no availability decay.
func (s *BandwidthState) QualityScores(probes map[string]ProbeQuality, now time.Time, configured *option.NodeScoreWeights) (map[string]float64, bool) {
	scores, _, _, _ := s.selectionScores(probes, nil, now, configured, false, false)
	return scores, len(scores) > 0
}

// tierScores chooses a tier before evaluating its scoring signals. Lower tiers
// cannot supply a missing signal. For example, a failed node's latency must
// never let it displace an unmeasured peer in a download-only group.
func tierScores(rows []scoreInput, skip map[string]bool, weights option.NodeScoreWeights, fallback map[string]float64) map[string]float64 {
	top, count := -1, 0
	var hasFailure, signal, degraded bool
	for i := range rows {
		r := &rows[i]
		if skip[r.tag] {
			continue
		}
		tier := r.tier()
		hasFailure = hasFailure || r.failed
		if tier < top {
			continue
		}
		if tier > top {
			top, count = tier, 0
			signal, degraded = false, false
		}
		count++
		p := r.probe
		if tier == 2 || (weights.Latency > 0 && p.Delay > 0 && !math.IsNaN(p.Delay) && !math.IsInf(p.Delay, 0)) ||
			(weights.Jitter > 0 && p.HasJitter && !math.IsNaN(p.Jitter) && !math.IsInf(p.Jitter, 0)) {
			signal = true
		}
		if (p.HasAvailability || p.Availability > 0) && p.Availability < 85 {
			degraded = true
		}
	}
	preferUnmeasured := top == 1 && hasFailure
	if count == 0 || (!signal && !degraded && !preferUnmeasured) {
		return nil
	}
	if signal && count == len(rows) && fallback != nil {
		return fallback
	}
	scores := make(map[string]float64, count)
	for i := range rows {
		r := &rows[i]
		if r.tier() != top || skip[r.tag] {
			continue
		}
		if signal {
			if fallback != nil {
				if sc, ok := fallback[r.tag]; ok {
					scores[r.tag] = sc
				}
			} else if sc, ok := r.score(weights); ok {
				scores[r.tag] = sc
			}
			continue
		}
		p := r.probe
		if preferUnmeasured && p.Delay > 0 && !math.IsNaN(p.Delay) && !math.IsInf(p.Delay, 0) {
			if sc, ok := qualityScore(p, 0, option.NodeScoreWeights{Latency: 100}); ok {
				scores[r.tag] = sc
				continue
			}
		}
		score := 50.0
		if (p.HasAvailability || p.Availability > 0) && p.Availability < 85 {
			score = jsRound(score * p.Availability / 85)
		}
		scores[r.tag] = score
	}
	return scores
}

// SelectionScores returns the same main scores as QualityScoresForUntried
// (or LoadBalanceWeightsForUntried when balance is true) and the full fallback
// from one snapshot. Main and fallback scores are read-only and may share a
// map. The caller owns the weights and can adjust them for the destination.
func (s *BandwidthState) SelectionScores(probes map[string]ProbeQuality, tried map[string]bool, now time.Time, configured *option.NodeScoreWeights, balance bool) (scores, weights, fallback map[string]float64, downloadFail map[string]bool) {
	return s.selectionScores(probes, tried, now, configured, balance, true)
}

func (s *BandwidthState) selectionScores(probes map[string]ProbeQuality, tried map[string]bool, now time.Time, configured *option.NodeScoreWeights, balance, business bool) (scores, weights, fallback map[string]float64, downloadFail map[string]bool) {
	if len(probes) == 0 {
		return
	}
	config := resolveNodeScoreWeights(configured)
	rows := s.scoreInputs(probes, now, config)
	defer s.releaseScoreInputs(rows)
	if business {
		fallback, downloadFail = allScores(*rows, config, true)
	}
	scores = tierScores(*rows, nil, config, fallback)
	if len(scores) == 0 {
		return
	}
	if balance {
		weights = loadBalanceWeightsExcluding(scores, tried)
		if len(weights) > 0 || len(tried) == 0 {
			return
		}
	} else {
		if len(tried) == 0 {
			return
		}
		// The full tier can be the same map as fallback. Keep the business view
		// intact when restricting URL-test retries to untried peers.
		if business && len(scores) == len(fallback) {
			scores = maps.Clone(scores)
		}
		for tag, used := range tried {
			if used {
				delete(scores, tag)
			}
		}
		if len(scores) > 0 {
			return
		}
	}
	// Every qualified node was already tried. Re-evaluate the remaining tier
	// from the same snapshot, keeping the original best-25 floor until this point.
	scores = tierScores(*rows, tried, config, fallback)
	if balance {
		weights = LoadBalanceWeightsFromScores(scores)
	}
	return
}

const (
	loadBalanceScoreTierWindow = 25.0
	loadBalanceMaxExtraWeight  = 4.0
)

func LoadBalanceWeightForScore(score float64) float64 {
	norm := min(1.0, max(0.0, score/100.0))
	return 1.0 + loadBalanceMaxExtraWeight*norm*norm*norm
}

func LoadBalanceWeightsFromScores(scores map[string]float64) map[string]float64 {
	return loadBalanceWeightsExcluding(scores, nil)
}

func loadBalanceWeightsExcluding(scores map[string]float64, tried map[string]bool) map[string]float64 {
	if len(scores) == 0 {
		return nil
	}
	best := -1.0
	for _, score := range scores {
		if score > best {
			best = score
		}
	}
	floor := max(0.0, best-loadBalanceScoreTierWindow)
	weights := make(map[string]float64, len(scores))
	for tag, score := range scores {
		if score+1e-9 < floor || tried[tag] {
			continue
		}
		weights[tag] = LoadBalanceWeightForScore(score)
	}
	return weights
}

// Eliminate poor/slow candidates significantly below the group's best score
// (keeping them only as fallback when top-tier nodes are unavailable), and skew
// weights across the qualified subset so higher-scoring nodes carry more load.
func (s *BandwidthState) LoadBalanceWeights(probes map[string]ProbeQuality, now time.Time, configured *option.NodeScoreWeights) (map[string]float64, bool) {
	scores, ok := s.QualityScores(probes, now, configured)
	if !ok {
		return nil, false
	}
	weights := LoadBalanceWeightsFromScores(scores)
	return weights, len(weights) > 0
}

// LoadBalanceWeightsForUntried computes quality scores and the best-25 floor on
// the complete healthy candidate set (including already-tried in-flight nodes)
// before removing tried nodes from selection. While any qualified main-pool
// node remains untried, hedging/retries strictly stay inside the qualified pool
// instead of collapsing the floor and admitting low-scoring nodes. Only when
// every qualified main-pool node has been tried does it descend into remaining
// untried candidates by strict three-tier priority (measured lower-score >
// unmeasured > download-failed) and score-graded weights.
func (s *BandwidthState) LoadBalanceWeightsForUntried(fullProbes map[string]ProbeQuality, tried map[string]bool, now time.Time, configured *option.NodeScoreWeights) (map[string]float64, map[string]float64, bool) {
	scores, weights, _, _ := s.selectionScores(fullProbes, tried, now, configured, true, false)
	return scores, weights, len(weights) > 0
}

// QualityScoresForUntried evaluates the three-tier hierarchy on the complete
// healthy candidate set first and removes tried candidates afterwards. Only
// when every candidate in the highest available tier has been tried does it
// descend to the next tier among remaining untried healthy candidates.
func (s *BandwidthState) QualityScoresForUntried(fullProbes map[string]ProbeQuality, tried map[string]bool, now time.Time, configured *option.NodeScoreWeights) (map[string]float64, bool) {
	scores, _, _, _ := s.selectionScores(fullProbes, tried, now, configured, false, false)
	return scores, len(scores) > 0
}

func (s *BandwidthState) reserveLocked(tag string, groups []string) {
	s.active[tag]++
	if s.byIdentity != nil {
		s.byIdentity[s.identityLocked(tag)]++
	}
	for _, g := range groups {
		if s.groups[g] == nil {
			s.groups[g] = map[string]int{}
		}
		s.groups[g][tag]++
	}
}
func (s *BandwidthState) Reserve(tag string, groups []string) {
	s.access.Lock()
	defer s.access.Unlock()
	s.reserveLocked(tag, groups)
}
func (s *BandwidthState) Release(tag string, groups []string) {
	s.access.Lock()
	defer s.access.Unlock()
	if s.byIdentity != nil && s.active[tag] > 0 {
		id := s.identityLocked(tag)
		if s.byIdentity[id] <= 1 {
			delete(s.byIdentity, id)
		} else {
			s.byIdentity[id]--
		}
	}
	if s.active[tag] <= 1 {
		delete(s.active, tag)
	} else {
		s.active[tag]--
	}
	for _, g := range groups {
		if s.groups[g][tag] <= 1 {
			delete(s.groups[g], tag)
		} else {
			s.groups[g][tag]--
		}
		if len(s.groups[g]) == 0 {
			delete(s.groups, g)
		}
	}
}
func (s *BandwidthState) External(tag, group string) int {
	s.access.Lock()
	defer s.access.Unlock()
	total := 0
	id := s.identityLocked(tag)
	for t, n := range s.active {
		if s.identityLocked(t) == id {
			total += n - s.groups[group][t]
		}
	}
	return max(0, total)
}

// Pick and pre-reserve atomically across all groups. Pending dials and active
// connections/sessions occupy one slot each, never two.
func (s *BandwidthState) Pick(tags []string, weights map[string]float64, group string) int {
	return s.PickWithPreference(tags, weights, group, nil)
}

// A target preference may change the winner only within the baseline's shared
// occupancy tier. Selection and reservation remain atomic across aliases and
// groups. The callback must not reenter BandwidthState or perform network I/O.
func (s *BandwidthState) PickWithPreference(tags []string, weights map[string]float64, group string, prefer func(int, []int) int) int {
	s.access.Lock()
	defer s.access.Unlock()
	totals := s.byIdentity
	if totals == nil {
		totals = s.active
	}
	best := -1
	cost := math.Inf(1)
	for i, tag := range tags {
		w := weights[tag]
		if w <= 0 {
			continue
		}
		c := float64(totals[s.identityLocked(tag)]+1) / w
		if c < cost-1e-12 {
			cost = c
			best = i
		}
	}
	if best >= 0 {
		if prefer != nil {
			eligible := make([]int, 0, len(tags))
			for i, tag := range tags {
				w := weights[tag]
				if w > 0 && float64(totals[s.identityLocked(tag)])/w < cost-1e-12 {
					eligible = append(eligible, i)
				}
			}
			if !slices.Contains(eligible, best) {
				eligible = append([]int{best}, eligible...)
			}
			if chosen := prefer(best, eligible); slices.Contains(eligible, chosen) {
				best = chosen
			}
		}
		s.reserveLocked(tags[best], []string{group})
	}
	return best
}

func (s *BandwidthState) Forget(tag string) {
	s.access.Lock()
	defer s.access.Unlock()
	delete(s.samples, tag)
	delete(s.failed, tag)
	delete(s.quality, tag)
}

func (s *BandwidthState) Enable()       { s.enabled.Store(true) }
func (s *BandwidthState) Enabled() bool { return s.enabled.Load() }
