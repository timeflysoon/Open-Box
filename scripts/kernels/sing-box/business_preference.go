package group

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const (
	businessTargetLimit         = 128
	businessMemberLimit         = 8
	businessMaxMemberLimit      = 32
	businessSampleLimit         = 18
	businessTrialGap            = 5 * time.Second
	businessTargetTrialGap      = 15 * time.Second
	businessTrialLease          = 30 * time.Second
	businessCreditLimit         = 4
	businessPeerScoreMargin     = 15.0
	businessSlowThreshold       = 500 * time.Millisecond
	businessSevereSlowThreshold = 1500 * time.Millisecond
)

type businessScoreContext struct {
	scores       map[string]float64
	fallback     map[string]float64
	downloadFail map[string]bool
}

type businessTarget struct {
	address M.Socksaddr
	family  uint8
}

type businessSample struct {
	at       time.Time
	response time.Duration // zero is a classified dial failure
}

type businessMember struct {
	leaf    adapter.Outbound
	samples []businessSample
}

type businessTargetState struct {
	members           []businessMember
	memberLimit       int
	baseline          adapter.Outbound
	winner            adapter.Outbound
	winnerReason      businessChoice
	winnerRelaxed     bool
	winnerRelaxedFrom adapter.Outbound
	lastEvent         time.Time
	lastTrial         time.Time
	lastRecovery      time.Time
	trialLeaf         adapter.Outbound
	trialUntil        time.Time
	trialLease        uint64
	demandUntil       time.Time
	order             uint64
	training          adapter.Outbound
	trainingAttempts  int
	triedAgainst      adapter.Outbound
	tried             map[adapter.Outbound]time.Time
	cursor            int
}

type businessPreference struct {
	mu                  sync.Mutex
	reliabilityHalfLife time.Duration
	performanceTTL      time.Duration
	comparisonWindow    time.Duration
	retention           time.Duration
	memberLimit         int
	targets             map[businessTarget]*businessTargetState
	nextSweep           time.Time
	lastTrial           time.Time
	starts              uint64
	credits             uint8
	nextLease           uint64
	sequence            uint64
	evidenceUntil       time.Time
	stats               *businessStats
}

type businessChoice string

const (
	businessOriginal    businessChoice = ""
	businessReliability businessChoice = "reliability"
	businessPerformance businessChoice = "performance"
	businessTrial       businessChoice = "trial"
)

func newBusinessPreference(options *option.BusinessPreferenceOptions, legacyHours int) *businessPreference {
	if options == nil && (legacyHours <= 0 || legacyHours > 720) {
		return nil
	}
	halfLife, ttl := time.Hour, time.Minute
	if options != nil {
		if options.ReliabilityHalfLifeMinutes >= 1 && options.ReliabilityHalfLifeMinutes <= 1440 {
			halfLife = time.Duration(options.ReliabilityHalfLifeMinutes) * time.Minute
		}
		if options.PerformanceTTLSeconds >= 1 && options.PerformanceTTLSeconds <= 3600 {
			ttl = time.Duration(options.PerformanceTTLSeconds) * time.Second
		}
	}
	// Collection and freshness are separate: two independent, spaced flows may
	// be collected over this window, while both latest samples must satisfy TTL.
	window := max(2*time.Minute, 2*ttl)
	return &businessPreference{
		reliabilityHalfLife: halfLife,
		performanceTTL:      ttl,
		comparisonWindow:    window,
		retention:           max(8*halfLife, 2*window),
	}
}

func businessDestination(ctx context.Context, dst M.Socksaddr) (businessTarget, bool) {
	metadata := adapter.ContextFrom(ctx)
	if metadata == nil || metadata.Inbound == "panel-in" || strings.HasPrefix(metadata.Inbound, "openbox-probe") {
		return businessTarget{}, false
	}
	address := balanceTargetAddress(balanceApplicationDestination(ctx, dst))
	family := metadata.IPVersion
	if dst.Addr.Is4() {
		family = 4
	} else if dst.Addr.Is6() {
		family = 6
	}
	return businessTarget{address, family}, address.IsValid() && address.Port != 0 && len(address.Fqdn) <= 253
}

func isBusinessProxy(o adapter.Outbound) bool {
	return o != nil && o.Type() != C.TypeDirect && o.Type() != C.TypeBlock && o.Type() != LoadBalanceType
}

func (s *businessTargetState) member(leaf adapter.Outbound) *businessMember {
	for i := range s.members {
		if s.members[i].leaf == leaf {
			return &s.members[i]
		}
	}
	return nil
}

func (p *businessPreference) sweep(now time.Time) {
	if now.Before(p.nextSweep) {
		return
	}
	for key, target := range p.targets {
		if !target.lastEvent.After(now.Add(-p.retention)) || target.lastEvent.After(now) {
			delete(p.targets, key)
		}
	}
	p.nextSweep = now.Add(5 * time.Minute)
}

func (p *businessPreference) effectiveMemberLimitLocked(s *businessTargetState) int {
	limit := businessMemberLimit
	if p.memberLimit > limit {
		limit = p.memberLimit
	}
	if s != nil && s.memberLimit > limit {
		limit = s.memberLimit
	}
	if limit > businessMaxMemberLimit {
		limit = businessMaxMemberLimit
	}
	return limit
}

func (p *businessPreference) record(key businessTarget, leaf adapter.Outbound, now time.Time, response time.Duration) {
	if !isBusinessProxy(leaf) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep(now)
	state := p.targets[key]
	if state == nil {
		if p.targets == nil {
			p.targets = make(map[businessTarget]*businessTargetState)
		}
		if len(p.targets) >= businessTargetLimit {
			var oldest businessTarget
			var first time.Time
			for k, t := range p.targets {
				if first.IsZero() || t.lastEvent.Before(first) {
					oldest, first = k, t.lastEvent
				}
			}
			delete(p.targets, oldest)
		}
		p.sequence++
		state = &businessTargetState{order: p.sequence, memberLimit: p.memberLimit}
		p.targets[key] = state
	}
	member := state.member(leaf)
	if member == nil {
		limit := p.effectiveMemberLimitLocked(state)
		if len(state.members) >= limit {
			replace := -1
			replaceDown := true
			for i, old := range state.members {
				if old.leaf == state.winner || old.leaf == state.baseline {
					continue
				}
				isDown := old.down(now, p.reliabilityHalfLife)
				if replace < 0 || (!isDown && replaceDown) || (isDown == replaceDown && old.samples[len(old.samples)-1].at.Before(state.members[replace].samples[len(state.members[replace].samples)-1].at)) {
					replace = i
					replaceDown = isDown
				}
			}
			if replace < 0 {
				replace = 0
			}
			state.members[replace] = businessMember{leaf: leaf}
			member = &state.members[replace]
		} else {
			state.members = append(state.members, businessMember{leaf: leaf})
			member = &state.members[len(state.members)-1]
		}
	}
	if len(member.samples) > 0 && now.Before(member.samples[len(member.samples)-1].at) {
		return
	}
	if len(member.samples) == businessSampleLimit {
		// Compact dense success samples so busy targets retain both comparison
		// windows. Preserve the two most recent outcomes for fault detection.
		drop := 0
		span := p.comparisonWindow / 6
		for i := 1; i < len(member.samples)-2; i++ {
			a, b := member.samples[i-1], member.samples[i]
			if a.response > 0 && b.response > 0 && a.at.Truncate(span) == b.at.Truncate(span) {
				drop = i - 1
				break
			}
		}
		copy(member.samples[drop:], member.samples[drop+1:])
		member.samples = member.samples[:businessSampleLimit-1]
	}
	member.samples = append(member.samples, businessSample{now, response})
	if response > 0 && state.winner == leaf {
		p.noteEvidence(now.Add(max(5*time.Minute, p.performanceTTL)))
	}
	if response > 0 && leaf == state.baseline && state.winnerReason == businessReliability {
		state.winner, state.winnerReason, state.winnerRelaxed, state.winnerRelaxedFrom = nil, businessOriginal, false, nil
	}
	if now.After(state.lastEvent) {
		state.lastEvent = now
	}
}

func (m *businessMember) latestFailed(now time.Time, window time.Duration) bool {
	if m == nil || len(m.samples) == 0 {
		return false
	}
	last := m.samples[len(m.samples)-1]
	age := now.Sub(last.at)
	return last.response == 0 && age >= 0 && age < window
}

func (m *businessMember) recentMedianResponse(now time.Time, window time.Duration) (time.Duration, bool) {
	if m == nil || len(m.samples) == 0 {
		return 0, false
	}
	var values [businessSampleLimit]time.Duration
	count := 0
	for _, sample := range m.samples {
		age := now.Sub(sample.at)
		if age < 0 || age >= window {
			continue
		}
		if sample.response > 0 {
			values[count] = sample.response
			count++
		}
	}
	if count == 0 {
		return 0, false
	}
	return businessMedian(values[:count]), true
}

func (s *businessTargetState) syncTrialTarget(current adapter.Outbound) {
	if s.triedAgainst != current {
		s.triedAgainst = current
		s.tried = nil
		if s.training == current {
			s.training, s.trainingAttempts = nil, 0
		}
	}
}

func (s *businessTargetState) markTried(leaf, current adapter.Outbound, now time.Time, window time.Duration) {
	if leaf == nil || leaf == current {
		return
	}
	s.syncTrialTarget(current)
	if s.tried == nil {
		s.tried = make(map[adapter.Outbound]time.Time)
	}
	for old, at := range s.tried {
		if at.After(now) || now.Sub(at) >= window {
			delete(s.tried, old)
		}
	}
	s.tried[leaf] = now
}

func (s *businessTargetState) markTriedMultiActive(leaf adapter.Outbound, now time.Time, window time.Duration) {
	if leaf == nil {
		return
	}
	if s.tried == nil {
		s.tried = make(map[adapter.Outbound]time.Time)
	}
	for old, at := range s.tried {
		if at.After(now) || now.Sub(at) >= window {
			delete(s.tried, old)
		}
	}
	s.tried[leaf] = now
}

func (m *businessMember) down(now time.Time, halfLife time.Duration) bool {
	return m.failureWeight(now, halfLife) >= 1.5
}

func (m *businessMember) failureWeight(now time.Time, halfLife time.Duration) float64 {
	if m == nil || len(m.samples) < 2 {
		return 0
	}
	weight := 0.0
	for i := len(m.samples) - 1; i >= 0; i-- {
		sample := m.samples[i]
		age := now.Sub(sample.at)
		if age < 0 {
			continue
		}
		if sample.response != 0 || age >= 8*halfLife {
			break
		}
		weight += math.Exp2(-float64(age) / float64(halfLife))
	}
	return weight
}

func (m *businessMember) usable(now time.Time, age time.Duration) bool {
	if m == nil || len(m.samples) == 0 {
		return false
	}
	last := m.samples[len(m.samples)-1]
	return last.response > 0 && !last.at.After(now) && last.at.After(now.Add(-age))
}

func (m *businessMember) responseUntil(now time.Time, age time.Duration) time.Time {
	if m != nil {
		for i := len(m.samples) - 1; i >= 0; i-- {
			sample := m.samples[i]
			if sample.response > 0 && !sample.at.After(now) && sample.at.After(now.Add(-age)) {
				return sample.at.Add(age)
			}
		}
	}
	return time.Time{}
}

// A flapping member that alternates success and failure inside its recent
// samples must not renew a winner lock indefinitely. A one-shot recovery after
// consecutive failures (e.g. fail, fail, ok) has no failure after its first
// success and is not treated as flapping.
func (m *businessMember) unstable(now time.Time, window time.Duration) bool {
	if m == nil || len(m.samples) < 3 {
		return false
	}
	var recent [5]businessSample
	n := 0
	for i := len(m.samples) - 1; i >= 0 && n < len(recent); i-- {
		sample := m.samples[i]
		age := now.Sub(sample.at)
		if age < 0 || age >= window {
			continue
		}
		recent[n] = sample
		n++
	}
	if n < 3 {
		return false
	}
	failures := 0
	seenSuccess := false
	failedAfterSuccess := false
	// Iterate chronologically (oldest to newest among the recent slice).
	for i := n - 1; i >= 0; i-- {
		if recent[i].response == 0 {
			failures++
			if seenSuccess {
				failedAfterSuccess = true
			}
		} else {
			seenSuccess = true
		}
	}
	return failedAfterSuccess && failures >= 2 && failures*5 >= n*2
}

// A burst is not independent evidence. Keep at least two successful flows
// separated by five seconds; any recent failure prevents performance promotion.
func (m *businessMember) performance(now time.Time, window time.Duration) (values [businessSampleLimit]time.Duration, count int, latest time.Time) {
	if m == nil {
		return
	}
	var first time.Time
	for _, sample := range m.samples {
		age := now.Sub(sample.at)
		if age < 0 || age >= window {
			continue
		}
		if sample.response == 0 {
			return values, 0, time.Time{}
		}
		if first.IsZero() {
			first = sample.at
		}
		values[count], latest = sample.response, sample.at
		count++
	}
	if count < 2 || latest.Sub(first) < 5*time.Second {
		count = 0
	}
	return
}

func businessMedian(values []time.Duration) time.Duration {
	slices.Sort(values)
	i := len(values) / 2
	if len(values)%2 == 0 {
		return values[i-1] + (values[i]-values[i-1])/2
	}
	return values[i]
}

func fasterBusinessResponse(a, b time.Duration) bool {
	return b-a >= 20*time.Millisecond && a <= b-b/10
}

func (m *businessMember) performanceSummary(now time.Time, window, ttl time.Duration) (time.Duration, time.Time, bool) {
	values, count, latest := m.performance(now, window)
	if count < 2 {
		return 0, time.Time{}, false
	}
	until := latest.Add(ttl)
	if !now.Before(until) {
		return 0, time.Time{}, false
	}
	return businessMedian(values[:count]), until, true
}

func (p *businessPreference) comparePerformance(candidate, incumbent *businessMember, now time.Time) (time.Time, bool, bool) {
	a, an, aLatest := candidate.performance(now, p.comparisonWindow)
	b, bn, bLatest := incumbent.performance(now, p.comparisonWindow)
	if min(an, bn) < 2 {
		return time.Time{}, false, false
	}
	if bLatest.Before(aLatest) {
		aLatest = bLatest
	}
	until := aLatest.Add(p.performanceTTL)
	if !now.Before(until) {
		return time.Time{}, false, false
	}
	am, bm := businessMedian(a[:an]), businessMedian(b[:bn])
	return until, fasterBusinessResponse(am, bm), fasterBusinessResponse(bm, am)
}

func (p *businessPreference) severelySlow(member *businessMember, now time.Time) bool {
	values, count, latest := member.performance(now, p.comparisonWindow)
	if count < 2 || !now.Before(latest.Add(p.performanceTTL)) {
		return false
	}
	return businessMedian(values[:count]) >= businessSevereSlowThreshold
}

func (p *businessPreference) triedOrExhausted(s *businessTargetState, candidate, current adapter.Outbound, now time.Time) bool {
	if s.triedAgainst == current && s.tried != nil {
		if at, ok := s.tried[candidate]; ok && !at.After(now) && now.Sub(at) < p.comparisonWindow {
			return true
		}
	}
	if s.triedAgainst == current && s.training == candidate && s.trainingAttempts >= 2 {
		return true
	}
	member := s.member(candidate)
	if member == nil {
		return false
	}
	if member.latestFailed(now, p.comparisonWindow) {
		return true
	}
	until, faster, _ := p.comparePerformance(member, s.member(current), now)
	return !until.IsZero() && !faster
}

func (p *businessPreference) triedOrExhaustedMultiActive(s *businessTargetState, candidate adapter.Outbound, now time.Time) bool {
	if s.tried != nil {
		if at, ok := s.tried[candidate]; ok && !at.After(now) && now.Sub(at) < p.comparisonWindow {
			return true
		}
	}
	if s.training == candidate && s.trainingAttempts >= 2 {
		return true
	}
	member := s.member(candidate)
	if member == nil {
		return false
	}
	if member.latestFailed(now, p.comparisonWindow) {
		return true
	}
	_, _, ok := member.performanceSummary(now, p.comparisonWindow, p.performanceTTL)
	return ok
}

func businessCandidateBucket(tag string, scoreCtx businessScoreContext) int {
	if _, ok := scoreCtx.scores[tag]; ok {
		return 2
	}
	if scoreCtx.downloadFail[tag] {
		return 0
	}
	return 1
}

func businessCandidateScore(tag string, scoreCtx businessScoreContext) (float64, bool) {
	if score, ok := scoreCtx.scores[tag]; ok {
		return score, true
	}
	if score, ok := scoreCtx.fallback[tag]; ok {
		return score, true
	}
	return 0, false
}

func orderBusinessCandidates(candidates []adapter.Outbound, scoreCtx businessScoreContext) []adapter.Outbound {
	ordered := append([]adapter.Outbound(nil), candidates...)
	if len(scoreCtx.scores) == 0 && len(scoreCtx.fallback) == 0 && len(scoreCtx.downloadFail) == 0 {
		return ordered
	}
	slices.SortStableFunc(ordered, func(a, b adapter.Outbound) int {
		ta, tb := a.Tag(), b.Tag()
		ba, bb := businessCandidateBucket(ta, scoreCtx), businessCandidateBucket(tb, scoreCtx)
		if ba != bb {
			if ba > bb {
				return -1
			}
			return 1
		}
		sa, oka := businessCandidateScore(ta, scoreCtx)
		sb, okb := businessCandidateScore(tb, scoreCtx)
		if oka != okb {
			if oka {
				return -1
			}
			return 1
		}
		if oka && sa != sb {
			if sa > sb {
				return -1
			}
			return 1
		}
		return 0
	})
	return ordered
}

// Compatibility helper used by focused two-member tests. Production callers
// supply their whole permitted healthy set to chooseCandidates.
func (p *businessPreference) choose(key businessTarget, primary, backup adapter.Outbound, now time.Time) businessChoice {
	chosen, reason := p.chooseCandidates(key, primary, []adapter.Outbound{primary, backup}, now)
	if chosen == primary {
		return businessOriginal
	}
	return reason
}

// The caller owns eligibility and capacity. In particular LoadBalance passes
// only its least-occupied tier: business evidence cannot override admission.
func (p *businessPreference) chooseCandidates(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, now time.Time) (adapter.Outbound, businessChoice) {
	return p.chooseCandidatesScored(key, baseline, candidates, nil, now)
}

func (p *businessPreference) chooseCandidatesScored(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, scores map[string]float64, now time.Time) (adapter.Outbound, businessChoice) {
	leaf, reason, lease := p.chooseAttemptScored(key, baseline, candidates, scores, now)
	p.finishAttempt(key, leaf, lease)
	return leaf, reason
}

func (p *businessPreference) chooseAttempt(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, now time.Time) (adapter.Outbound, businessChoice, uint64) {
	return p.chooseAttemptScored(key, baseline, candidates, nil, now)
}

func (p *businessPreference) chooseAttemptScored(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, scores map[string]float64, now time.Time) (adapter.Outbound, businessChoice, uint64) {
	return p.chooseAttemptWithScores(key, baseline, candidates, businessScoreContext{scores: scores}, now)
}

func (p *businessPreference) chooseAttemptWithScores(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, scoreCtx businessScoreContext, now time.Time) (adapter.Outbound, businessChoice, uint64) {
	return p.chooseAttemptInternal(key, baseline, candidates, scoreCtx, now, false, false)
}

func (p *businessPreference) liveTargetLocked(key businessTarget, now time.Time) *businessTargetState {
	s := p.targets[key]
	if s == nil || s.lastEvent.After(now) || !s.lastEvent.After(now.Add(-p.retention)) {
		return nil
	}
	return s
}

func (p *businessPreference) countStartLocked() {
	p.starts++
	if p.starts%16 == 0 && p.credits < businessCreditLimit {
		p.credits++
	}
}

// URLTest can only choose its baseline without target evidence. Count the
// attempt atomically with this check, without allocating a target on a dial.
func (p *businessPreference) startColdDial(key businessTarget, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.liveTargetLocked(key, now) != nil {
		return false
	}
	p.sweep(now)
	p.countStartLocked()
	return true
}

// Multi-active mode for LoadBalance: decouples from URLTest's fixed-baseline
// assumption by dynamically sizing member slots up to businessMaxMemberLimit,
// comparing any >=2 measured eligible candidates symmetrically, preserving
// trial state across baseline rotation, and allowing hedge legs to apply
// existing winners/evidence without advancing starts or consuming trial budget.
func (p *businessPreference) chooseAttemptForBalanceWithScores(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, scoreCtx businessScoreContext, now time.Time, hedgeOnly bool) (adapter.Outbound, businessChoice, uint64) {
	return p.chooseAttemptInternal(key, baseline, candidates, scoreCtx, now, true, hedgeOnly)
}

func (p *businessPreference) chooseAttemptInternal(key businessTarget, baseline adapter.Outbound, candidates []adapter.Outbound, scoreCtx businessScoreContext, now time.Time, multiActive, hedgeOnly bool) (adapter.Outbound, businessChoice, uint64) {
	if !isBusinessProxy(baseline) {
		return baseline, businessOriginal, 0
	}
	allowed := func(leaf adapter.Outbound) bool { return isBusinessProxy(leaf) && slices.Contains(candidates, leaf) }
	scores := scoreCtx.scores
	baseScore, hasBaseScore := 0.0, false
	if len(scores) > 0 {
		if multiActive {
			for _, candidate := range candidates {
				if candidate == nil {
					continue
				}
				if sc, ok := scores[candidate.Tag()]; ok && (!hasBaseScore || sc > baseScore) {
					baseScore, hasBaseScore = sc, true
				}
			}
			if sc, ok := scores[baseline.Tag()]; ok && (!hasBaseScore || sc > baseScore) {
				baseScore, hasBaseScore = sc, true
			}
		} else {
			baseScore, hasBaseScore = scores[baseline.Tag()]
		}
	}
	perfTier := func(leaf adapter.Outbound) int {
		if len(scores) == 0 || leaf == nil || (!multiActive && leaf == baseline) {
			return 0
		}
		if candScore, ok := scores[leaf.Tag()]; ok {
			if !hasBaseScore || baseScore-candScore <= businessPeerScoreMargin {
				return 0
			}
			return 1
		}
		if scoreCtx.downloadFail[leaf.Tag()] {
			return 3
		}
		return 2
	}
	peerQuality := func(leaf adapter.Outbound) bool {
		return perfTier(leaf) == 0
	}
	// ordered is a permutation of candidates. Only saved winners and
	// training leaves need membership checks against the current pool.
	ordered := orderBusinessCandidates(candidates, scoreCtx)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep(now)
	if multiActive {
		desired := max(businessMemberLimit, min(len(candidates), businessMaxMemberLimit))
		if desired > p.memberLimit {
			p.memberLimit = desired
		}
	}
	if !hedgeOnly {
		p.countStartLocked()
	}
	s := p.liveTargetLocked(key, now)
	if s == nil {
		return baseline, businessOriginal, 0
	}
	if multiActive {
		desired := max(businessMemberLimit, min(len(candidates), businessMaxMemberLimit))
		if desired > s.memberLimit {
			s.memberLimit = desired
		}
	} else {
		s.baseline = baseline
	}
	current, reason := baseline, businessOriginal
	winnerWindow := max(5*time.Minute, p.performanceTTL)
	allTier0SeverelySlow := func() bool {
		if len(scores) == 0 {
			return false
		}
		hasTier0 := false
		for _, candidate := range ordered {
			if !isBusinessProxy(candidate) || perfTier(candidate) != 0 {
				continue
			}
			member := s.member(candidate)
			if member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
				continue
			}
			hasTier0 = true
			if !p.severelySlow(member, now) {
				return false
			}
		}
		if hasTier0 {
			return true
		}
		return p.severelySlow(s.member(baseline), now)
	}
	winnerEligible := func(leaf adapter.Outbound) bool {
		if s.winnerReason != businessPerformance || peerQuality(leaf) {
			return true
		}
		if multiActive {
			return s.winnerRelaxed && allTier0SeverelySlow()
		}
		return s.winnerRelaxed && (s.winnerRelaxedFrom == baseline || p.severelySlow(s.member(baseline), now))
	}
	preserveWinner := hedgeOnly || (s.winner != nil && !allowed(s.winner) && winnerEligible(s.winner) && !s.member(s.winner).down(now, p.reliabilityHalfLife) && !s.member(s.winner).unstable(now, winnerWindow) && !s.member(s.winner).responseUntil(now, winnerWindow).IsZero())
	// Fresh comparison proof authorizes a change; successful serving refreshes
	// the incumbent independently. A temporarily full LB tier need not erase it.
	if s.winner != nil && allowed(s.winner) {
		member := s.member(s.winner)
		if winnerEligible(s.winner) && !member.down(now, p.reliabilityHalfLife) && !member.unstable(now, winnerWindow) && !member.responseUntil(now, winnerWindow).IsZero() {
			current, reason = s.winner, s.winnerReason
			p.noteEvidence(member.responseUntil(now, winnerWindow))
		} else if !hedgeOnly {
			s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = nil, businessOriginal, false, nil
		}
	}
	currentMember := s.member(current)
	currentDown := currentMember.down(now, p.reliabilityHalfLife)
	if currentDown || currentMember.unstable(now, winnerWindow) {
		var usableBest adapter.Outbound
		for _, candidate := range ordered {
			member := s.member(candidate)
			if candidate != current && isBusinessProxy(candidate) && !member.down(now, p.reliabilityHalfLife) && !member.unstable(now, winnerWindow) && member.usable(now, p.reliabilityHalfLife) {
				usableBest = candidate
				break
			}
		}
		if usableBest != nil {
			if !preserveWinner {
				if multiActive {
					s.baseline = current
				}
				s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = usableBest, businessReliability, false, nil
			}
			p.noteEvidence(s.member(usableBest).responseUntil(now, p.reliabilityHalfLife))
			return usableBest, businessReliability, 0
		}
		// A healthy untried leaf is preferable to a target-confirmed failure.
		// Prefer candidates without a recent unrecovered failure within the same
		// score tier before retrying a single-failure candidate or dropping tiers.
		var untriedBest adapter.Outbound
		var untriedFallback adapter.Outbound
		untriedFallbackBucket := -1
		for _, candidate := range ordered {
			if candidate == current || !isBusinessProxy(candidate) {
				continue
			}
			member := s.member(candidate)
			if member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
				continue
			}
			bucket := businessCandidateBucket(candidate.Tag(), scoreCtx)
			if !member.latestFailed(now, p.comparisonWindow) {
				if untriedFallback == nil || bucket >= untriedFallbackBucket {
					untriedBest = candidate
				}
				break
			}
			if untriedFallback == nil {
				untriedFallback = candidate
				untriedFallbackBucket = bucket
			}
		}
		if untriedBest == nil {
			untriedBest = untriedFallback
		}
		if untriedBest != nil {
			if !preserveWinner {
				if multiActive {
					s.baseline = current
				}
				s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = untriedBest, businessReliability, false, nil
			}
			return untriedBest, businessReliability, 0
		}
		if currentDown {
			if !hedgeOnly {
				for _, candidate := range ordered {
					if isBusinessProxy(candidate) && p.recoveryDueLocked(s, candidate, now) {
						p.nextLease++
						p.lastTrial, s.lastTrial, s.lastRecovery = now, now, now
						s.trialLeaf, s.trialUntil, s.trialLease = candidate, now.Add(businessTrialLease), p.nextLease
						return candidate, businessTrial, s.trialLease
					}
				}
			}
			return baseline, businessOriginal, 0
		}
	}
	if !multiActive {
		s.syncTrialTarget(current)
	}
	isTriedOrExhausted := func(candidate adapter.Outbound) bool {
		if multiActive {
			return p.triedOrExhaustedMultiActive(s, candidate, now)
		}
		return p.triedOrExhausted(s, candidate, current, now)
	}
	hasUntriedInTier := func(tier int) bool {
		for _, candidate := range ordered {
			if (!multiActive && candidate == current) || !isBusinessProxy(candidate) || perfTier(candidate) != tier {
				continue
			}
			member := s.member(candidate)
			if member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
				continue
			}
			if !isTriedOrExhausted(candidate) {
				return true
			}
		}
		return false
	}
	promoted := false
	if multiActive {
		tryPromoteMultiActiveTier := func(tier int) bool {
			if tier == 0 {
				if s.winner != nil && current == s.winner && s.winnerReason == businessPerformance && perfTier(current) == 0 {
					var bestChallenger adapter.Outbound
					var bestMed time.Duration
					curMember := s.member(current)
					for _, candidate := range ordered {
						if candidate == current || !isBusinessProxy(candidate) || perfTier(candidate) != 0 {
							continue
						}
						member := s.member(candidate)
						if member == nil || member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
							continue
						}
						until, faster, _ := p.comparePerformance(member, curMember, now)
						p.noteEvidence(until)
						if faster {
							if med, _, ok := member.performanceSummary(now, p.comparisonWindow, p.performanceTTL); ok && (bestChallenger == nil || med < bestMed) {
								bestChallenger, bestMed = candidate, med
							}
						}
					}
					if bestChallenger != nil {
						current, reason = bestChallenger, businessPerformance
						if !preserveWinner {
							s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = current, reason, false, nil
						}
						return true
					}
					return false
				}
				var fastestLeaf adapter.Outbound
				var fastestMed, slowestMed time.Duration
				var bestUntil, secondUntil time.Time
				measuredCount := 0
				for _, candidate := range ordered {
					if !isBusinessProxy(candidate) || perfTier(candidate) != 0 {
						continue
					}
					member := s.member(candidate)
					if member == nil || member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
						continue
					}
					med, until, ok := member.performanceSummary(now, p.comparisonWindow, p.performanceTTL)
					if !ok {
						continue
					}
					measuredCount++
					if fastestLeaf == nil || med < fastestMed {
						fastestLeaf, fastestMed = candidate, med
					}
					if med > slowestMed {
						slowestMed = med
					}
					if until.After(bestUntil) {
						secondUntil = bestUntil
						bestUntil = until
					} else if until.After(secondUntil) {
						secondUntil = until
					}
				}
				if measuredCount >= 2 {
					p.noteEvidence(secondUntil)
					if fasterBusinessResponse(fastestMed, slowestMed) {
						current, reason = fastestLeaf, businessPerformance
						if !preserveWinner {
							s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = current, businessPerformance, false, nil
						}
						return true
					}
				}
				return false
			}
			// Relaxed severe-slow tier (> 0): compare against the fastest measured
			// higher-tier reference so a relaxed candidate must beat all higher tiers.
			var refMed time.Duration
			var refUntil time.Time
			hasRef := false
			for _, candidate := range ordered {
				if !isBusinessProxy(candidate) || perfTier(candidate) >= tier {
					continue
				}
				member := s.member(candidate)
				if member == nil || member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
					continue
				}
				if med, until, ok := member.performanceSummary(now, p.comparisonWindow, p.performanceTTL); ok {
					if !hasRef || med < refMed {
						refMed, refUntil, hasRef = med, until, true
					}
				}
			}
			if !hasRef {
				if med, until, ok := s.member(current).performanceSummary(now, p.comparisonWindow, p.performanceTTL); ok {
					refMed, refUntil, hasRef = med, until, true
				} else if med, until, ok := s.member(baseline).performanceSummary(now, p.comparisonWindow, p.performanceTTL); ok {
					refMed, refUntil, hasRef = med, until, true
				}
			}
			if !hasRef {
				return false
			}
			var bestCand adapter.Outbound
			var bestMed time.Duration
			for _, candidate := range ordered {
				if candidate == current || !isBusinessProxy(candidate) || perfTier(candidate) != tier {
					continue
				}
				member := s.member(candidate)
				if member == nil || member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
					continue
				}
				med, until, ok := member.performanceSummary(now, p.comparisonWindow, p.performanceTTL)
				if !ok {
					continue
				}
				pairUntil := until
				if refUntil.Before(pairUntil) {
					pairUntil = refUntil
				}
				p.noteEvidence(pairUntil)
				if fasterBusinessResponse(med, refMed) && (bestCand == nil || med < bestMed) {
					bestCand, bestMed = candidate, med
				}
			}
			if bestCand != nil {
				current, reason = bestCand, businessPerformance
				if !preserveWinner {
					s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = current, businessPerformance, true, baseline
				}
				return true
			}
			return false
		}
		promoted = tryPromoteMultiActiveTier(0)
		if (!promoted || p.severelySlow(s.member(current), now)) && len(scores) > 0 && allTier0SeverelySlow() {
			for tier := 1; tier <= 3; tier++ {
				if hasUntriedInTier(tier - 1) {
					break
				}
				if tryPromoteMultiActiveTier(tier) {
					promoted = true
					break
				}
			}
		}
	} else {
		tryPromoteTier := func(tier int) bool {
			tierPromoted := false
			for _, candidate := range ordered {
				if candidate == current || !isBusinessProxy(candidate) || perfTier(candidate) != tier {
					continue
				}
				member := s.member(candidate)
				if member == nil || member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
					continue
				}
				until, faster, _ := p.comparePerformance(member, s.member(current), now)
				p.noteEvidence(until)
				if faster {
					current, reason = candidate, businessPerformance
					tierPromoted = true
					if !preserveWinner {
						s.winner, s.winnerReason = current, reason
						if tier > 0 {
							s.winnerRelaxed, s.winnerRelaxedFrom = true, baseline
						} else {
							s.winnerRelaxed, s.winnerRelaxedFrom = false, nil
						}
					}
				}
			}
			return tierPromoted
		}
		// Check peer-quality candidates first; only relax the 15-point margin when
		// current is stably severely slow (>= 1500ms across spaced independent flows)
		// and all higher-priority tiers have been exhausted without a faster winner.
		promoted = tryPromoteTier(0)
		if !promoted && len(scores) > 0 && p.severelySlow(s.member(current), now) {
			for tier := 1; tier <= 3; tier++ {
				if hasUntriedInTier(tier - 1) {
					break
				}
				if tryPromoteTier(tier) {
					promoted = true
					break
				}
			}
		}
		if promoted {
			s.syncTrialTarget(current)
		}
	}
	if current == baseline {
		reason = businessOriginal
	}
	if hedgeOnly || promoted {
		return current, reason, 0
	}
	currentMember = s.member(current)
	medResp, hasMedResp := currentMember.recentMedianResponse(now, p.performanceTTL)
	currentSlow := hasMedResp && medResp >= businessSlowThreshold
	currentSeverelySlow := len(scores) > 0 && ((!multiActive && p.severelySlow(currentMember, now)) || (multiActive && allTier0SeverelySlow()))
	// In multi-active LoadBalance, if natural rotation just landed on an unsampled
	// baseline, let that flow collect a free sample instead of spending a trial credit.
	ready := len(candidates) >= 2 && now.Sub(s.lastTrial) >= businessTargetTrialGap && !now.Before(s.trialUntil) && currentMember.usable(now, p.performanceTTL)
	if ready {
		s.demandUntil = now.Add(min(30*time.Second, p.performanceTTL))
	} else {
		s.demandUntil = time.Time{}
	}
	if (!currentSlow && p.credits == 0) || now.Sub(p.lastTrial) < businessTrialGap || !ready {
		if current == baseline {
			reason = businessOriginal
		}
		return current, reason, 0
	}
	inflight := 0
	for _, target := range p.targets {
		if now.Before(target.trialUntil) {
			inflight++
		}
		// A token belongs to the next recently active target needing a turn,
		// not necessarily the request which happened to earn the sixteenth unit.
		if !currentSlow && target != s && now.Before(target.demandUntil) && now.Sub(target.lastTrial) >= businessTargetTrialGap && !now.Before(target.trialUntil) &&
			(target.lastTrial.Before(s.lastTrial) || target.lastTrial.Equal(s.lastTrial) && target.order < s.order) {
			return current, reason, 0
		}
	}
	if inflight >= businessCreditLimit {
		return current, reason, 0
	}
	if s.training != nil && (s.training == current || !allowed(s.training) || s.trainingAttempts >= 2 || isTriedOrExhausted(s.training)) {
		if s.training != current && (s.trainingAttempts >= 2 || s.member(s.training).latestFailed(now, p.comparisonWindow)) {
			if multiActive {
				s.markTriedMultiActive(s.training, now, p.comparisonWindow)
			} else {
				s.markTried(s.training, current, now, p.comparisonWindow)
			}
		}
		if !(multiActive && s.training == current && s.trainingAttempts < 2) {
			s.training, s.trainingAttempts = nil, 0
		}
	}
	if multiActive && s.training != nil && s.training == current && s.winner == nil {
		// Natural LoadBalance rotation landed on the training candidate; let this
		// request collect its sample without spending a trial credit.
		return current, reason, 0
	}
	maxTrialTier := 0
	if currentSeverelySlow {
		maxTrialTier = 3
	}
	recoveryTrialEligible := func(leaf adapter.Outbound) bool {
		if leaf == current || !allowed(leaf) {
			return false
		}
		member := s.member(leaf)
		if !member.down(now, p.reliabilityHalfLife) {
			return false
		}
		if (multiActive || s.triedAgainst == current) && s.tried != nil {
			if at, ok := s.tried[leaf]; ok && !at.After(now) && now.Sub(at) < p.comparisonWindow {
				return false
			}
		}
		return now.Sub(member.samples[len(member.samples)-1].at) >= max(time.Minute, p.performanceTTL)
	}
	healthyTrialEligible := func(leaf adapter.Outbound, tier int) bool {
		if leaf == current || !allowed(leaf) || perfTier(leaf) != tier {
			return false
		}
		member := s.member(leaf)
		if member.down(now, p.reliabilityHalfLife) || member.unstable(now, winnerWindow) {
			return false
		}
		if multiActive && member != nil && len(member.samples) > 0 {
			lastAt := member.samples[len(member.samples)-1].at
			if !lastAt.After(now) && now.Sub(lastAt) < 5*time.Second {
				return false
			}
		}
		return !isTriedOrExhausted(leaf)
	}
	var trial adapter.Outbound
	// Give one challenger two opportunities before moving down the priority list,
	// so collecting a spaced pair is not lost to sampling every node once.
	if s.training != nil && s.trainingAttempts < 2 {
		tTier := perfTier(s.training)
		if tTier <= maxTrialTier {
			higherPending := false
			for t := 0; t < tTier; t++ {
				if hasUntriedInTier(t) {
					higherPending = true
					break
				}
			}
			if !higherPending && (healthyTrialEligible(s.training, tTier) || (tTier == 0 && recoveryTrialEligible(s.training))) {
				trial = s.training
			}
		}
	}
	if trial == nil {
		for tier := 0; tier <= maxTrialTier && trial == nil; tier++ {
			for _, candidate := range ordered {
				if healthyTrialEligible(candidate, tier) {
					trial = candidate
					s.training, s.trainingAttempts = candidate, 0
					break
				}
			}
		}
	}
	if trial == nil {
		// Real-flow recovery trials, with a cooldown, can rehabilitate a target
		// without treating a generic probe as evidence about that target.
		for tier := 0; tier <= maxTrialTier && trial == nil; tier++ {
			for _, candidate := range ordered {
				if perfTier(candidate) == tier && recoveryTrialEligible(candidate) {
					trial = candidate
					s.training, s.trainingAttempts = candidate, 0
					break
				}
			}
		}
	}
	if trial != nil {
		if p.credits > 0 {
			p.credits--
		}
		p.lastTrial, s.lastTrial = now, now
		p.nextLease++
		s.trialLeaf, s.trialUntil, s.trialLease = trial, now.Add(businessTrialLease), p.nextLease
		s.demandUntil = time.Time{}
		s.trainingAttempts++
		return trial, businessTrial, s.trialLease
	}
	s.demandUntil = time.Time{}
	if current == baseline {
		reason = businessOriginal
	}
	return current, reason, 0
}

func (p *businessPreference) finishAttempt(key businessTarget, leaf adapter.Outbound, lease uint64) {
	if lease == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.targets[key]; s != nil && s.trialLeaf == leaf && s.trialLease == lease {
		s.trialLeaf, s.trialUntil, s.trialLease = nil, time.Time{}, 0
	}
}

func (p *businessPreference) activeWinnerTags(now time.Time) []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	winnerWindow := max(5*time.Minute, p.performanceTTL)
	var tags []string
	for _, s := range p.targets {
		if s == nil || s.winner == nil {
			continue
		}
		m := s.member(s.winner)
		if !m.down(now, p.reliabilityHalfLife) && !m.unstable(now, winnerWindow) && !m.responseUntil(now, winnerWindow).IsZero() {
			tag := s.winner.Tag()
			if tag != "" && !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
	}
	return tags
}

func (p *businessPreference) hasActiveWinner(leaf adapter.Outbound, now time.Time) bool {
	if p == nil || leaf == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	winnerWindow := max(5*time.Minute, p.performanceTTL)
	for _, s := range p.targets {
		if s == nil || s.winner != leaf {
			continue
		}
		m := s.member(leaf)
		if !m.down(now, p.reliabilityHalfLife) && !m.unstable(now, winnerWindow) && !m.responseUntil(now, winnerWindow).IsZero() {
			return true
		}
	}
	return false
}

func (p *businessPreference) excluded(key businessTarget, leaf adapter.Outbound, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.targets[key]; s != nil {
		return s.member(leaf).down(now, p.reliabilityHalfLife)
	}
	return false
}

func (p *businessPreference) needsEscape(key businessTarget, leaf adapter.Outbound, now time.Time) bool {
	if p == nil || leaf == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.targets[key]
	if s == nil {
		return false
	}
	m := s.member(leaf)
	winnerWindow := max(5*time.Minute, p.performanceTTL)
	return m.down(now, p.reliabilityHalfLife) || m.unstable(now, winnerWindow)
}

type balanceBusinessCondition uint8

const (
	balanceDegraded balanceBusinessCondition = iota + 1
	balanceExcluded
	// Let a healthy peer take a second connection before an idle degraded
	// peer, while preserving spillover and last-resort availability.
	balanceDegradedCost = 3
)

// Read the bounded evidence set once per reservation. A group can contain
// hundreds of leaves but only the target's sampled members need evaluation.
func (p *businessPreference) balanceConditions(selection *balanceBusinessSelection, now time.Time) map[adapter.Outbound]balanceBusinessCondition {
	if p == nil || selection == nil || !selection.observe {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.targets[selection.target]
	if s == nil {
		return nil
	}
	var conditions map[adapter.Outbound]balanceBusinessCondition
	winnerWindow := max(5*time.Minute, p.performanceTTL)
	for i := range s.members {
		m := &s.members[i]
		condition := balanceDegraded
		if m.down(now, p.reliabilityHalfLife) {
			if !selection.choose || !p.recoveryDueLocked(s, m.leaf, now) {
				condition = balanceExcluded
			}
		} else if (!selection.choose && !selection.hedge) || (!m.unstable(now, winnerWindow) && !p.severelySlow(m, now)) {
			continue
		}
		if conditions == nil {
			conditions = make(map[adapter.Outbound]balanceBusinessCondition)
		}
		conditions[m.leaf] = condition
	}
	return conditions
}

// This eligibility check is advisory. chooseAttempt atomically reserves the
// recovery lease before a caller dispatches work. It never revives a node that
// the caller's own generic/target health checks have excluded.
func (p *businessPreference) recoveryDue(key businessTarget, leaf adapter.Outbound, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recoveryDueLocked(p.targets[key], leaf, now)
}
func (p *businessPreference) recoveryDueLocked(s *businessTargetState, leaf adapter.Outbound, now time.Time) bool {
	if s == nil || now.Sub(p.lastTrial) < businessTrialGap || now.Sub(s.lastRecovery) < time.Minute || now.Before(s.trialUntil) {
		return false
	}
	member := s.member(leaf)
	if !member.down(now, p.reliabilityHalfLife) || now.Sub(member.samples[len(member.samples)-1].at) < time.Minute {
		return false
	}
	pending := 0
	for _, target := range p.targets {
		if now.Before(target.trialUntil) {
			pending++
		}
	}
	return pending < businessCreditLimit
}

// A target-specific recovery probe clears obsolete failures without inventing
// a successful business flow or inheriting old performance evidence.
func (p *businessPreference) recovered(key businessTarget, leaf adapter.Outbound) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.targets[key]; s != nil {
		for i := range s.members {
			if s.members[i].leaf == leaf {
				s.members = append(s.members[:i], s.members[i+1:]...)
				break
			}
		}
		if s.winner == leaf {
			s.winner, s.winnerReason, s.winnerRelaxed, s.winnerRelaxedFrom = nil, businessOriginal, false, nil
		}
		if s.training == leaf {
			s.training, s.trainingAttempts = nil, 0
		}
		if s.tried != nil {
			delete(s.tried, leaf)
		}
		if s.trialLeaf == leaf {
			s.trialLeaf, s.trialUntil = nil, time.Time{}
		}
	}
}

func businessDialFailure(err error) bool {
	var netErr net.Error
	return err != nil && !errors.Is(err, context.Canceled) &&
		(errors.As(err, &netErr) && netErr.Timeout() || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
			errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNABORTED) ||
			errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH))
}

type businessConn struct {
	net.Conn
	preference   *businessPreference
	target       businessTarget
	leaf         adapter.Outbound
	choice       businessChoice
	from         string
	ctx          context.Context
	setup        time.Duration
	lease        uint64
	onFailure    func()
	closed       atomic.Bool
	attempted    atomic.Bool
	writeStarted atomic.Pointer[time.Time]
	sent         atomic.Pointer[time.Time]
	received     atomic.Pointer[time.Time]
	recorded     atomic.Bool
}

func (c *businessConn) Upstream() any           { return c.Conn }
func (c *businessConn) ReaderReplaceable() bool { return c.received.Load() != nil }
func (c *businessConn) WriterReplaceable() bool { return c.sent.Load() != nil }
func (c *businessConn) NeedHandshakeForRead() bool {
	return c.received.Load() == nil || N.NeedHandshakeForRead(c.Conn)
}
func (c *businessConn) NeedHandshakeForWrite() bool {
	return c.sent.Load() == nil || N.NeedHandshakeForWrite(c.Conn)
}
func (p *businessPreference) wrapConn(ctx context.Context, conn net.Conn, key businessTarget, leaf adapter.Outbound, choice businessChoice, from string, started time.Time, lease uint64) net.Conn {
	return p.wrapConnWithFailure(ctx, conn, key, leaf, choice, from, started, lease, nil)
}

func (p *businessPreference) wrapConnWithFailure(ctx context.Context, conn net.Conn, key businessTarget, leaf adapter.Outbound, choice businessChoice, from string, started time.Time, lease uint64, onFailure func()) net.Conn {
	setup := time.Duration(0)
	if !started.IsZero() {
		setup = max(0, time.Since(started))
	}
	return &businessConn{Conn: conn, preference: p, target: key, leaf: leaf, choice: choice, from: from, ctx: ctx, setup: setup, lease: lease, onFailure: onFailure}
}

func (c *businessConn) Close() error {
	c.closed.Store(true)
	c.preference.finishAttempt(c.target, c.leaf, c.lease)
	return c.Conn.Close()
}

func (c *businessConn) Write(b []byte) (int, error) {
	if len(b) == 0 && !N.NeedHandshakeForWrite(c.Conn) {
		return 0, nil
	}
	if c.sent.Load() != nil {
		n, err := c.Conn.Write(b)
		if err != nil && c.received.Load() == nil {
			c.failure(err)
		}
		return n, err
	}
	at := time.Now()
	c.attempted.Store(true)
	if c.writeStarted.Load() == nil {
		c.writeStarted.CompareAndSwap(nil, &at)
	}
	n, err := c.Conn.Write(b)
	if n > 0 && c.sent.CompareAndSwap(nil, &at) {
		c.observe()
	}
	if err != nil {
		c.failure(err)
	}
	return n, err
}

func (c *businessConn) Read(b []byte) (int, error) {
	if c.received.Load() != nil {
		return c.Conn.Read(b)
	}
	n, err := c.Conn.Read(b)
	if n > 0 && c.received.Load() == nil {
		at := time.Now()
		if c.received.CompareAndSwap(nil, &at) {
			c.observe()
		}
	}
	if err != nil {
		c.failure(err)
	}
	return n, err
}

func (c *businessConn) failure(err error) {
	if c.closed.Load() || !c.attempted.Load() || c.received.Load() != nil || c.ctx != nil && c.ctx.Err() != nil || !businessDialFailure(err) || errors.Is(err, net.ErrClosed) {
		return
	}
	// Do not turn a caller's very short deadline into destination evidence.
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		started := c.writeStarted.Load()
		if started == nil {
			started = c.sent.Load()
		}
		if started == nil || time.Since(*started) < time.Second {
			return
		}
	}
	if c.recorded.CompareAndSwap(false, true) {
		c.preference.record(c.target, c.leaf, time.Now(), 0)
		c.preference.finishAttempt(c.target, c.leaf, c.lease)
		if c.onFailure != nil {
			c.onFailure()
		}
	}
}

func (c *businessConn) observe() {
	sent, received := c.sent.Load(), c.received.Load()
	if sent != nil && received != nil && !received.Before(*sent) && c.recorded.CompareAndSwap(false, true) {
		// Include proxy setup, but exclude any client idle time before its first
		// write. This remains a transport observation, not HTTP success/goodput.
		c.preference.record(c.target, c.leaf, *received, max(time.Nanosecond, c.setup+received.Sub(*sent)))
		c.preference.finishAttempt(c.target, c.leaf, c.lease)
		if c.from != "" && c.from != c.leaf.Tag() && (c.choice == businessReliability || c.choice == businessPerformance) {
			c.preference.recordHit(*received, c.choice, c.from, c.leaf.Tag())
		}
	}
}
