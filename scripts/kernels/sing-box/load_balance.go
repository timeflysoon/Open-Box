package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/dialer"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
)

const LoadBalanceType = "loadbalance"

var _ dialer.ParallelNetworkDialer = (*LoadBalance)(nil)

func RegisterLoadBalance(registry *outbound.Registry) {
	outbound.Register[option.LoadBalanceOutboundOptions](registry, LoadBalanceType, NewLoadBalance)
}

type balanceHealthState string

const (
	balanceUnknown    balanceHealthState = "unknown"
	balanceHealthy    balanceHealthState = "healthy"
	balanceDown       balanceHealthState = "down"
	balanceRecovering balanceHealthState = "recovering"
	balanceRise                          = 2
	balanceFall                          = 2
)

type balanceMember struct {
	outbound    adapter.Outbound
	active      [2]int
	failed      [2]time.Time
	checked     time.Time
	state       balanceHealthState
	successes   int
	failures    int
	downStreak  int
	stalls      int
	forceCheck  bool
	lastRecheck time.Time
	nextCheck   time.Time
	checking    bool
	delay       uint32 // successful generic probes, EWMA in milliseconds
	quality     urltest.ProbeQuality
	streams     map[io.Closer]struct{}
}

// Deliberately NOT adapter.OutboundGroup: the router flattens that interface to
// a single leaf before DialContext, bypassing balancing, retries and accounting.
// All() is exposed separately by Clash API, and reads never select a member.
type LoadBalance struct {
	bandwidthEnabled bool
	nodeScoreWeights *option.NodeScoreWeights
	business         *businessPreference
	outbound.Adapter
	manager       adapter.OutboundManager
	history       *urltest.HistoryStorage
	tags          []string
	link          string
	expected      urltest.ExpectedStatus
	interval      time.Duration
	timeout       time.Duration
	customTimeout bool
	access        sync.Mutex
	members       []balanceMember
	cursor        int
	closed        bool
	cancel        context.CancelFunc
	wake          chan struct{}
	targets       map[balanceTargetKey]*balanceTargetHealth
	downloads     map[balanceDownloadKey][]balanceDownload
	targetTurn    bool
	lastTraffic   atomic.Int64

	idleCandidates  []int            // reused under access
	deferredStreams map[int]struct{} // down members waiting for a safe replacement, under access
}

func NewLoadBalance(ctx context.Context, _ adapter.Router, _ log.ContextLogger, tag string, options option.LoadBalanceOutboundOptions) (adapter.Outbound, error) {
	seen := make(map[string]struct{}, len(options.Outbounds))
	for _, member := range options.Outbounds {
		_, duplicate := seen[member]
		if member == "" || member == tag || duplicate {
			return nil, errors.New("invalid or duplicate load balance member")
		}
		seen[member] = struct{}{}
	}
	expected, err := urltest.ParseExpectedStatus(options.ExpectedStatus)
	if err != nil {
		return nil, err
	}
	interval := time.Duration(options.Interval)
	if interval == 0 {
		interval = 300 * time.Second
	}
	if interval < 5*time.Second || interval > 24*time.Hour {
		return nil, errors.New("load balance interval must be 5s to 24h")
	}
	link := options.URL
	if link == "" {
		link = "http://www.gstatic.com/generate_204"
	}
	rawTimeout := time.Duration(options.Timeout)
	customTimeout := rawTimeout > 0
	if !customTimeout {
		rawTimeout = urltest.DefaultProbeTimeout()
	}
	return &LoadBalance{
		bandwidthEnabled: options.Bandwidth,
		nodeScoreWeights: options.NodeScoreWeights,
		business:         newBusinessPreference(options.BusinessPreference, 0),
		Adapter:          outbound.NewAdapter(LoadBalanceType, tag, []string{N.NetworkTCP, N.NetworkUDP}, options.Outbounds),
		manager:          service.FromContext[adapter.OutboundManager](ctx), history: service.PtrFromContext[urltest.HistoryStorage](ctx),
		tags: append([]string(nil), options.Outbounds...), link: link, expected: expected, interval: interval, timeout: rawTimeout, customTimeout: customTimeout, wake: make(chan struct{}, 1),
	}, nil
}

func (s *LoadBalance) dialTimeout() time.Duration {
	if s.customTimeout && s.timeout > 0 {
		return s.timeout
	}
	return urltest.BackgroundProbeTimeout
}

func (s *LoadBalance) probeTimeout() time.Duration {
	if s.customTimeout && s.timeout > 0 {
		return s.timeout
	}
	return urltest.DefaultProbeTimeout()
}

func (s *LoadBalance) Start(stage adapter.StartStage, scope *adapter.Scope) error {
	switch stage {
	case adapter.StartStateStart:
		if s.bandwidthEnabled && s.history != nil {
			s.history.Bandwidth().Enable()
		}
		for _, tag := range s.tags {
			member, ok := s.manager.Outbound(tag)
			if !ok {
				return fmt.Errorf("load balance member not found: %s", tag)
			}
			if member.Type() == C.TypeSelector || member.Type() == C.TypeURLTest || member.Type() == LoadBalanceType || member.Type() == C.TypeDirect || member.Type() == C.TypeBlock {
				return fmt.Errorf("load balance requires real proxy nodes: %s", tag)
			}
			s.members = append(s.members, balanceMember{outbound: member, state: balanceUnknown})
		}
	case adapter.StartStateStarted:
		ctx, cancel := context.WithCancel(scope.Context())
		s.cancel = cancel
		scope.Add(s.Close)
		go s.loop(ctx)
	}
	return nil
}

func (s *LoadBalance) Close() error {
	s.access.Lock()
	s.closed = true
	s.targets = nil
	s.downloads = nil
	s.deferredStreams = nil
	cancel := s.cancel
	s.access.Unlock()
	if cancel != nil {
		cancel()
	}
	// Existing connections belong to the caller. Hot replacement must not close them.
	return nil
}

func (s *LoadBalance) All() []string                    { return append([]string{}, s.tags...) }
func (s *LoadBalance) References() ([]string, []string) { return s.All(), nil }

func (s *LoadBalance) BusinessPreferenceStatus(now time.Time) *BusinessPreferenceStatus {
	if s.business == nil {
		return nil
	}
	s.access.Lock()
	defer s.access.Unlock()
	status := s.business.snapshot(now)
	if s.closed {
		return status
	}
	window := s.freshWindow()
	healthyMembers := make([]*balanceMember, 0, len(s.members))
	for i := range s.members {
		member := &s.members[i]
		if member.tcpHealthyAt(now, window) && isBusinessProxy(member.outbound) &&
			slices.Contains(member.outbound.Network(), N.NetworkTCP) {
			healthyMembers = append(healthyMembers, member)
		}
	}
	if len(healthyMembers) < 2 {
		status.HasBackup = false
		return status
	}
	if !s.bandwidthEnabled || s.history == nil {
		status.HasBackup = true
		return status
	}
	bw := s.history.Bandwidth()
	probes := make(map[string]urltest.ProbeQuality, len(healthyMembers))
	for _, member := range healthyMembers {
		probe := member.quality
		if probe.Delay == 0 {
			probe.Delay = float64(member.delay)
		}
		tag := member.outbound.Tag()
		probes[tag] = bw.MergeQuality(tag, s.link, s.expected.String(), probe, now)
	}
	scores, weights, ok := bw.LoadBalanceWeightsForUntried(probes, nil, now, s.nodeScoreWeights)
	if !ok || len(weights) == 0 {
		status.HasBackup = len(healthyMembers) >= 2
		return status
	}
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
	status.HasBackup = eligible >= 2
	return status
}

// The generic probe state is independent of the current TCP cooldown and
// freshness window. Report eligibility using the same decision as bandwidth jobs.
func (m *balanceMember) tcpHealthyAt(now time.Time, window time.Duration) bool {
	return m.state == balanceHealthy && m.failed[0].IsZero() &&
		!m.checked.IsZero() && !m.checked.After(now) && now.Sub(m.checked) <= window
}

type BalanceMemberStatus struct {
	Name         string             `json:"name"`
	Active       int                `json:"active"`
	Healthy      *bool              `json:"healthy"`
	ProbeHealthy *bool              `json:"probeHealthy,omitempty"`
	CheckedAt    int64              `json:"checkedAt"`
	DialFailedAt int64              `json:"dialFailedAt,omitempty"`
	State        balanceHealthState `json:"state"`
	Successes    int                `json:"successes"`
	Failures     int                `json:"failures"`
	NextCheckAt  int64              `json:"nextCheckAt,omitempty"`
}

func (s *LoadBalance) Status() []BalanceMemberStatus {
	s.access.Lock()
	defer s.access.Unlock()
	now := time.Now()
	window := s.freshWindow()
	result := make([]BalanceMemberStatus, 0, len(s.members))
	for i := range s.members {
		member := &s.members[i]
		s.clearExpiredUDPFailureLocked(member, now)
		var healthy, probeHealthy *bool
		var checkedAt, failedAt int64
		if !member.checked.IsZero() {
			eligible, probe := member.tcpHealthyAt(now, window), member.state == balanceHealthy
			healthy, probeHealthy = &eligible, &probe
			checkedAt = member.checked.UnixMilli()
		}
		latestFailure := member.failed[0]
		if member.failed[1].After(latestFailure) {
			latestFailure = member.failed[1]
		}
		if !latestFailure.IsZero() {
			failedAt = latestFailure.UnixMilli()
		}
		state := member.state
		if state == "" {
			state = balanceUnknown
		}
		var nextCheckAt int64
		if !member.nextCheck.IsZero() {
			nextCheckAt = member.nextCheck.UnixMilli()
		}
		result = append(result, BalanceMemberStatus{Name: member.outbound.Tag(), Active: member.active[0] + member.active[1], Healthy: healthy, ProbeHealthy: probeHealthy, CheckedAt: checkedAt, DialFailedAt: failedAt, State: state, Successes: member.successes, Failures: member.failures, NextCheckAt: nextCheckAt})
	}
	return result
}

// Reserve under the same lock as selection: simultaneous connects cannot all
// observe the same idle node. Active includes in-flight dials and UDP sessions.
func (s *LoadBalance) reserve(network string, tried map[int]bool, destination ...M.Socksaddr) (int, adapter.Outbound, int) {
	return s.reserveBusiness(network, tried, nil, destination...)
}

type balanceBusinessSelection struct {
	// Concrete address chosen by the resolver. Failures apply only to this
	// endpoint while TLS and positive performance evidence use the hostname.
	endpoint    netip.Addr
	trial       *balanceTargetTrial
	downloadKey balanceDownloadKey
	target      businessTarget
	observe     bool
	choose      bool
	hedge       bool
	choice      businessChoice
	lease       uint64
	from        string
	started     time.Time
}

// All selection, including a target preference, stays in the reservation
// transaction. A business winner cannot jump out of the permitted load tier.
func (s *LoadBalance) reserveBusiness(network string, tried map[int]bool, business *balanceBusinessSelection, destination ...M.Socksaddr) (int, adapter.Outbound, int) {
	s.access.Lock()
	if s.closed {
		s.access.Unlock()
		return -1, nil, 0
	}
	netIndex := 0
	if N.NetworkName(network) == N.NetworkUDP {
		netIndex = 1
	}
	if s.bandwidthEnabled && s.history != nil {
		if picked, candidates, ok, coldUpgradeTag := s.reserveBandwidthBusinessLocked(network, tried, business, destination...); ok {
			if netIndex == 0 {
				s.claimTargetTrialLocked(picked, business, destination)
			}
			s.members[picked].active[netIndex]++
			if business != nil && business.choice != businessOriginal {
				s.cursor = (s.cursor + 1) % len(s.members)
			} else {
				s.cursor = (picked + 1) % len(s.members)
			}
			member := s.members[picked].outbound
			probeLink := urltest.ProbeLink(s.link, s.expected)
			s.access.Unlock()
			if coldUpgradeTag != "" {
				s.history.UpgradeProbe(coldUpgradeTag, probeLink, urltest.PriorityCritical)
			}
			return picked, member, candidates
		}
	}
	defer s.access.Unlock()
	best := -1
	bestCost := 0
	candidates := 0
	now := time.Now()
	conditions := s.business.balanceConditions(business, now)
	idle := s.idleCandidates[:0]
	// A failed target is not evidence that every proxy is down. Retry recent
	// dial failures only when no other health-eligible node remains. Confirmed
	// down/recovering nodes stay excluded in every pass until fresh probes pass.
	// Prefer confirmed healthy members over untested ones, even when the latter
	// have fewer active connections. A background check can admit them later.
	for pass := 0; pass < 4 && best == -1; pass++ {
		for step := 0; step < len(s.members); step++ {
			i := (s.cursor + step) % len(s.members)
			m := &s.members[i]
			if tried[i] || !slices.Contains(m.outbound.Network(), N.NetworkName(network)) {
				continue
			}
			if netIndex == 0 && len(destination) > 0 && s.targetExcludedBusinessLocked(i, destination[0], now, business) {
				continue
			}
			condition := conditions[m.outbound]
			if condition == balanceExcluded {
				continue
			}
			s.clearExpiredUDPFailureLocked(m, now)
			if (pass < 2) != m.failed[netIndex].IsZero() {
				continue
			}
			if m.state == balanceDown || m.state == balanceRecovering {
				continue
			}
			if (pass%2 == 1) != (m.state == balanceUnknown) {
				continue
			}
			candidates++
			cost := m.active[0] + m.active[1] + 1
			if condition == balanceDegraded {
				cost *= balanceDegradedCost
			}
			if best == -1 || cost < bestCost {
				best, bestCost = i, cost
				idle = idle[:0]
			}
			if cost == bestCost {
				idle = append(idle, i)
			}
		}
	}
	s.idleCandidates = idle
	if best == -1 {
		return -1, nil, 0
	}
	// Load always wins over latency. Within the least-active tier prefer the
	// low-latency window (20 ms or 20%), retaining rotating ties. Stale/unknown
	// latency cannot exclude a node; parallel connections still fill every tier.
	window := s.freshWindow()
	shortest := uint32(0)
	for _, i := range idle {
		m := &s.members[i]
		if m.delay == 0 || now.Sub(m.checked) > window {
			continue
		}
		if shortest == 0 || m.delay < shortest {
			shortest = m.delay
		}
	}
	if shortest > 0 {
		for _, i := range idle {
			m := &s.members[i]
			if m.delay == 0 || now.Sub(m.checked) > window || m.delay <= shortest+max(20, shortest/5) {
				best = i
				break
			}
		}
	}
	best = s.preferBusinessWithScoresLocked(best, idle, business, businessScoreContext{}, now, window)
	if netIndex == 0 {
		s.claimTargetTrialLocked(best, business, destination)
	}
	s.members[best].active[netIndex]++
	if s.history != nil {
		s.history.Bandwidth().Reserve(s.members[best].outbound.Tag(), []string{s.Tag()})
	}
	if business != nil && business.choice != businessOriginal {
		s.cursor = (s.cursor + 1) % len(s.members)
	} else {
		s.cursor = (best + 1) % len(s.members)
	}
	return best, s.members[best].outbound, candidates
}

func (s *LoadBalance) preferBusinessLocked(baseline int, eligible []int, business *balanceBusinessSelection, now time.Time) int {
	return s.preferBusinessWithScoresLocked(baseline, eligible, business, businessScoreContext{}, now, s.freshWindow())
}

func (s *LoadBalance) preferBusinessScoredLocked(baseline int, eligible []int, business *balanceBusinessSelection, scores map[string]float64, now time.Time) int {
	return s.preferBusinessWithScoresLocked(baseline, eligible, business, businessScoreContext{scores: scores}, now, s.freshWindow())
}

func (s *LoadBalance) preferBusinessWithScoresLocked(baseline int, eligible []int, business *balanceBusinessSelection, scoreCtx businessScoreContext, now time.Time, freshWindow time.Duration) int {
	if s.business == nil || business == nil || !business.observe || (!business.choose && !business.hedge) || baseline < 0 {
		return baseline
	}
	business.from = s.members[baseline].outbound.Tag()
	// Unknown generic health never earns a business advantage.
	if s.members[baseline].state != balanceHealthy {
		return baseline
	}
	if freshWindow <= 0 {
		freshWindow = s.freshWindow()
	}
	memberDelay := func(index int) uint32 {
		m := &s.members[index]
		if m.delay > 0 && now.Sub(m.checked) <= freshWindow {
			return m.delay
		}
		return 0
	}
	orderedEligible := make([]int, 0, len(eligible))
	for _, index := range eligible {
		if s.members[index].state == balanceHealthy {
			orderedEligible = append(orderedEligible, index)
		}
	}
	// Pre-sort healthy candidates by base probe delay ascending so unscored trials
	// try lower-latency candidates first and scored ties break by lowest delay.
	slices.SortStableFunc(orderedEligible, func(a, b int) int {
		da, db := memberDelay(a), memberDelay(b)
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
	candidates := make([]adapter.Outbound, 0, len(orderedEligible))
	for _, index := range orderedEligible {
		candidates = append(candidates, s.members[index].outbound)
	}
	selected, reason, lease := s.business.chooseAttemptForBalanceWithScores(business.target, s.members[baseline].outbound, candidates, scoreCtx, now, !business.choose)
	for _, index := range eligible {
		if s.members[index].outbound == selected {
			business.choice = reason
			business.lease = lease
			return index
		}
	}
	return baseline
}

func (s *LoadBalance) release(index int, network string, failed bool) {
	s.access.Lock()
	defer s.access.Unlock()
	n := 0
	if N.NetworkName(network) == N.NetworkUDP {
		n = 1
	}
	m := &s.members[index]
	m.active[n]--
	if s.history != nil {
		s.history.Bandwidth().Release(m.outbound.Tag(), []string{s.Tag()})
	}
	if failed {
		at := time.Now()
		m.failed[n] = at
		// Repeated failures cannot turn every business request into a probe.
		due := at
		if earliest := m.lastRecheck.Add(s.recoveryInterval()); earliest.After(due) {
			due = earliest
		}
		if m.nextCheck.IsZero() || due.Before(m.nextCheck) {
			m.nextCheck = due
		}
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *LoadBalance) record(ctx context.Context, member adapter.Outbound) {
	if metadata := adapter.ContextFrom(ctx); metadata != nil {
		metadata.OutboundChain = append(append([]adapter.Outbound{}, metadata.OutboundChain...), member)
	}
}

// Track the actual connections under access so a failed health probe can
// distinguish streams with a working alternative from those without one.
// Only *balanceConn and *balancePacketConn are registered here.
func (s *LoadBalance) attachMemberConn(index int, closer io.Closer) {
	s.access.Lock()
	defer s.access.Unlock()
	if s.closed {
		return
	}
	m := &s.members[index]
	if m.streams == nil {
		m.streams = make(map[io.Closer]struct{})
	}
	m.streams[closer] = struct{}{}
	if m.state == balanceDown {
		// The dial may have finished after a concurrent health check.
		s.deferStreamsLocked(index)
	}
}

func (s *LoadBalance) detachMemberConn(index int, closer io.Closer) {
	s.access.Lock()
	defer s.access.Unlock()
	m := &s.members[index]
	delete(m.streams, closer)
	if len(m.streams) == 0 {
		m.streams = nil
		delete(s.deferredStreams, index)
	}
}

func (s *LoadBalance) recordHedgeOutcome(winner int, stalled []int) {
	s.access.Lock()
	defer s.access.Unlock()
	if s.closed {
		return
	}
	if winner >= 0 && winner < len(s.members) {
		s.members[winner].stalls = 0
	}
	if len(stalled) == 0 {
		return
	}
	now := time.Now()
	wake := false
	for _, idx := range stalled {
		if idx < 0 || idx >= len(s.members) {
			continue
		}
		m := &s.members[idx]
		m.stalls++
		if m.stalls >= 3 {
			m.stalls = 0
			m.forceCheck = true
			due := now
			if earliest := m.lastRecheck.Add(s.recoveryInterval()); earliest.After(due) {
				due = earliest
			}
			if m.nextCheck.IsZero() || due.Before(m.nextCheck) {
				m.nextCheck = due
			}
			wake = true
		}
	}
	if wake {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *LoadBalance) touchTraffic() {
	s.lastTraffic.Store(time.Now().UnixNano())
}

func (s *LoadBalance) recentlyActive(now time.Time) bool {
	ns := s.lastTraffic.Load()
	if ns <= 0 {
		return false
	}
	age := now.Sub(time.Unix(0, ns))
	return age >= 0 && age <= max(2*s.interval, 5*time.Minute)
}

func (s *LoadBalance) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	return s.dialContext(ctx, network, destination, balanceApplicationDestination(ctx, destination))
}

func (s *LoadBalance) dialContext(ctx context.Context, network string, destination, healthDestination M.Socksaddr) (net.Conn, error) {
	if N.NetworkName(network) != N.NetworkTCP && N.NetworkName(network) != N.NetworkUDP {
		return nil, N.ErrUnknownNetwork
	}
	s.touchTraffic()
	conn, member, memberIndex, release, business, err := balanceConnect(s, ctx, network, func(attemptCtx context.Context, budget time.Duration, member adapter.Outbound) (net.Conn, error) {
		return dialAttempt(attemptCtx, budget, member, network, destination)
	}, healthDestination, destination)
	if err != nil {
		return nil, err
	}
	if budget, ok := ctx.(*balanceBudget); ok {
		ctx = budget.Context
	}
	s.record(ctx, member)
	if business.observe {
		conn = s.business.wrapConn(ctx, conn, business.target, member, business.choice, business.from, business.started, business.lease)
	}
	observed := &balanceConn{
		Conn:            conn,
		ctx:             ctx,
		group:           s,
		destination:     healthDestination,
		dialDestination: destination,
		member:          member,
		memberIndex:     memberIndex,
		downloadKey:     business.downloadKey,
		trial:           business.trial,
		tcp:             N.NetworkName(network) == N.NetworkTCP,
	}
	if business.observe {
		observed.businessTarget = &business.target
	}
	observed.release = func() {
		s.detachMemberConn(memberIndex, observed)
		release()
	}
	s.attachMemberConn(memberIndex, observed)
	return observed, nil
}

// A large pool of immediate rejections must not turn one request into a
// full-pool retry for each DNS answer. Allow three waves of four TCP/UDP
// attempts, enough to exhaust a small pool, and preserve address ordering.
const balanceMaxAttempts = 12

// Passed only between the serial address loop and its synchronous scheduler.
// Unwrap before spawning transport attempts so nested groups, losing attempts
// and live connections never share this request's mutable selection state.
type balanceBudget struct {
	context.Context
	attempts int
	deadline time.Time
	seen     map[int]bool
}

func balanceDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		return d
	}
	return deadline
}

// Implement dialer.ParallelNetworkDialer to share one attempt and time budget
// across resolved endpoints. Interface selection belongs to each leaf and
// addresses are tried in order.
func (s *LoadBalance) DialParallelNetwork(ctx context.Context, network string, dst M.Socksaddr, addresses []netip.Addr, _ *C.NetworkStrategy, _ time.Duration) (net.Conn, error) {
	conn, _, err := balanceSerialAddresses(ctx, dst, addresses, func(ctx context.Context, addr M.Socksaddr) (net.Conn, error) {
		// A resolver may supply the original host without inbound metadata.
		if dst.IsDomain() && !log.IsProxyTransport(ctx) {
			return s.dialContext(ctx, network, addr, dst)
		}
		return s.DialContext(ctx, network, addr)
	})
	return conn, err
}

func (s *LoadBalance) ListenSerialNetworkPacket(ctx context.Context, dst M.Socksaddr, addresses []netip.Addr, _ *C.NetworkStrategy) (net.PacketConn, netip.Addr, error) {
	return balanceSerialAddresses(ctx, dst, addresses, s.ListenPacket)
}

func balanceSerialAddresses[T io.Closer](ctx context.Context, dst M.Socksaddr, addresses []netip.Addr, dial func(context.Context, M.Socksaddr) (T, error)) (T, netip.Addr, error) {
	if len(addresses) == 0 {
		c, err := dial(ctx, dst)
		return c, dst.Addr, err
	}
	var zero T
	var failures []error
	end := balanceDeadline(ctx)
	remaining := balanceMaxAttempts
	count := min(len(addresses), remaining)
	var budget *balanceBudget
	if count > 1 {
		budget = &balanceBudget{Context: ctx, seen: make(map[int]bool)}
	}
	// With a long single-family prefix, reserve the final attempt for
	// the other family if present. Never reorder the caller's DNS cache.
	mixed := false
	for i, ip := range addresses[:count] {
		if ip.Unmap().Is4() != addresses[0].Unmap().Is4() {
			mixed = true
		}
		if i == count-1 && !mixed {
			for _, other := range addresses[count:] {
				if other.Unmap().Is4() != ip.Unmap().Is4() {
					ip = other
					break
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return zero, netip.Addr{}, err
		}
		n := count - i
		now := time.Now()
		if !end.After(now) {
			return zero, netip.Addr{}, context.DeadlineExceeded
		}
		// Reserve a share for every remaining address. Context deadlines here
		// would also kill a successful connection at the end of its dial slice.
		attempts := (remaining + n - 1) / n
		remaining -= attempts
		addressCtx := ctx
		if budget != nil {
			budget.attempts = attempts
			budget.deadline = now.Add(end.Sub(now) / time.Duration(n))
			addressCtx = budget
		}
		c, err := dial(addressCtx, M.SocksaddrFrom(ip, dst.Port))
		if err == nil {
			return c, ip, nil
		}
		failures = append(failures, err)
	}
	return zero, netip.Addr{}, E.Errors(failures...)
}

type balanceConnectResult[T io.Closer] struct {
	conn      T
	member    adapter.Outbound
	index     int
	release   func()
	err       error
	business  balanceBusinessSelection
	proxyPath *adapter.OpenBoxProxyPath
}

// Keep a full handshake allowance for each member while hedging a stalled dial.
// Only transport connections race: application bytes are sent once, after a
// winner is returned. Bound in-flight attempts and close every losing result.
func balanceConnect[T io.Closer](s *LoadBalance, ctx context.Context, network string, attempt func(context.Context, time.Duration, adapter.Outbound) (T, error), destination ...M.Socksaddr) (T, adapter.Outbound, int, func(), balanceBusinessSelection, error) {
	var zero T
	var original balanceBusinessSelection
	if N.NetworkName(network) == N.NetworkTCP && len(destination) > 1 && destination[0].IsDomain() {
		original.endpoint = destination[1].Addr.Unmap()
	}
	if s.bandwidthEnabled && s.history != nil && N.NetworkName(network) == N.NetworkTCP && len(destination) > 0 && urltest.DownloadWeightEnabled(s.nodeScoreWeights) {
		original.downloadKey = downloadDestination(ctx, destination[0], destination[len(destination)-1])
	}
	if s.business != nil && N.NetworkName(network) == N.NetworkTCP && len(destination) > 0 {
		original.target, original.observe = businessDestination(ctx, destination[len(destination)-1])
	}
	deadline := balanceDeadline(ctx)
	attemptLimit := min(balanceMaxAttempts, len(s.members))
	var seen map[int]bool
	if budget, ok := ctx.(*balanceBudget); ok {
		seen, ctx = budget.seen, budget.Context
		attemptLimit = min(attemptLimit, budget.attempts)
		if budget.deadline.Before(deadline) {
			deadline = budget.deadline
		}
	}
	const parallel = 4
	results := make(chan balanceConnectResult[T], parallel)
	pending := make(map[int]context.CancelFunc)
	pendingStart := make(map[int]time.Time)
	tried := make(map[int]bool)
	defer func() {
		for _, cancel := range pending {
			cancel()
		}
		if count := len(pending); count > 0 {
			go func() {
				for range count {
					r := <-results
					if r.err == nil {
						r.conn.Close()
						r.release()
						if r.business.observe {
							s.business.finishAttempt(r.business.target, r.member, r.business.lease)
						}
					}
				}
			}()
		}
	}()
	start := func() bool {
		if len(tried) >= attemptLimit || ctx.Err() != nil || time.Until(deadline) <= 0 {
			return false
		}
		business := original
		business.choose = len(tried) == 0
		business.hedge = len(tried) > 0
		business.started = time.Now()
		// Prefer a different member across DNS answers, even when the
		// same low-latency member would win on each new address. Exhaustion
		// resets only earlier addresses, never this address's in-flight dials.
		var i int
		var member adapter.Outbound
		if len(seen) > len(tried) {
			if len(seen) < len(s.members) {
				i, member, _ = s.reserveBusiness(network, seen, &business, destination...)
			}
			if member == nil {
				clear(seen)
				for idx := range tried {
					seen[idx] = true
				}
			}
		}
		if member == nil {
			i, member, _ = s.reserveBusiness(network, tried, &business, destination...)
		}
		if member == nil {
			return false
		}
		if seen != nil {
			seen[i] = true
		}
		tried[i] = true
		attemptCtx, cancel := context.WithCancel(log.ContextWithRouteLeaf(ctx, member.Tag()))
		var proxyPath *adapter.OpenBoxProxyPath
		if adapter.OpenBoxProxyPathFrom(ctx) != nil {
			attemptCtx, proxyPath = adapter.ForkOpenBoxProxyPath(attemptCtx)
		}
		var released sync.Once
		release := func(failed bool) { released.Do(func() { s.release(i, network, failed) }) }
		pending[i] = func() { cancel(); release(false) }
		pendingStart[i] = business.started
		dialTimeout := s.dialTimeout()
		budget := min(dialTimeout, time.Until(deadline))
		go func() {
			conn, err := attempt(attemptCtx, budget, member)
			if err != nil {
				// A losing/cancelled attempt is not a node failure.
				callerTimeout := budget < dialTimeout && errors.Is(err, context.DeadlineExceeded)
				failed := attemptCtx.Err() == nil && ctx.Err() == nil && !callerTimeout && time.Now().Before(deadline) && !urltest.IsLocalResourceError(err)
				if failed && N.NetworkName(network) == N.NetworkTCP && len(destination) > 0 {
					var target *businessTarget
					// Failure of one resolved IP cannot establish that the
					// host or the node itself is unreachable. Keep trying its
					// other answers, including those in the same family.
					if business.observe && !business.endpoint.IsValid() {
						target = &business.target
						if budget >= time.Second && businessDialFailure(err) {
							s.business.record(business.target, member, time.Now(), 0)
						}
					}
					s.recordTargetFailureWithBusiness(i, destination[0], time.Now(), true, target, destination[1:]...)
				}
				if business.observe {
					s.business.finishAttempt(business.target, member, business.lease)
				}
				release(failed && !business.endpoint.IsValid())
				cancel()
			}
			results <- balanceConnectResult[T]{conn: conn, member: member, index: i, err: err, business: business, proxyPath: proxyPath, release: func() { cancel(); release(false) }}
		}()
		return true
	}
	const hedgeDelay = 200 * time.Millisecond
	var stagger *time.Timer
	defer func() {
		if stagger != nil {
			stagger.Stop()
		}
	}()
	timer := time.NewTimer(max(time.Until(deadline), 0))
	defer timer.Stop()
	launched := start()
	var last error
	for {
		if err := ctx.Err(); err != nil {
			return zero, nil, -1, nil, original, err
		}
		if len(pending) == 0 {
			if last == nil {
				last = errors.New("no available load balance node")
			}
			return zero, nil, -1, nil, original, last
		}
		// Members are immutable once started. Never re-score an exhausted
		// pool, and wait for a result when all parallel slots are occupied.
		// A temporarily ineligible peer can recover during a long dial.
		var hedge <-chan time.Time
		if len(pending) < parallel && len(tried) < attemptLimit {
			delay := hedgeDelay
			if !launched {
				delay = time.Second
			}
			if stagger == nil {
				stagger = time.NewTimer(delay)
			} else {
				stagger.Reset(delay)
			}
			hedge = stagger.C
		}
		select {
		case <-ctx.Done():
			return zero, nil, -1, nil, original, ctx.Err()
		case <-timer.C:
			return zero, nil, -1, nil, original, context.DeadlineExceeded
		case <-hedge:
			launched = start()
		case r := <-results:
			delete(pending, r.index)
			delete(pendingStart, r.index)
			if r.err == nil {
				var stalled []int
				if ctx.Err() == nil && len(pendingStart) > 0 {
					now := time.Now()
					for idx, startedAt := range pendingStart {
						if now.Sub(startedAt) >= hedgeDelay {
							stalled = append(stalled, idx)
						}
					}
				}
				s.recordHedgeOutcome(r.index, stalled)
				parent := adapter.OpenBoxProxyPathFrom(ctx)
				parent.Record(r.proxyPath.Hops())
				return r.conn, r.member, r.index, r.release, r.business, nil
			}
			last = r.err
			launched = start()
		}
	}
}

// A UDP association stays on one node for its lifetime; never stripe packets
// of an existing QUIC/UDP session across different public source addresses.
func (s *LoadBalance) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	s.touchTraffic()
	conn, member, memberIndex, release, _, err := balanceConnect(s, ctx, N.NetworkUDP, func(attemptCtx context.Context, budget time.Duration, member adapter.Outbound) (net.PacketConn, error) {
		return balancePacketAttempt(attemptCtx, budget, member, destination)
	})
	if err != nil {
		return nil, err
	}
	s.record(ctx, member)
	wrapped := &balancePacketConn{PacketConn: conn}
	wrapped.release = func() {
		s.detachMemberConn(memberIndex, wrapped)
		release()
	}
	s.attachMemberConn(memberIndex, wrapped)
	return wrapped, nil
}

// Retire the dialing timer after success, retaining the context until Close:
// cancelling it on return breaks transports with deferred handshakes.
func balancePacketAttempt(parent context.Context, timeout time.Duration, member adapter.Outbound, destination M.Socksaddr) (net.PacketConn, error) {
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
	conn, err := member.ListenPacket(ctx, destination)
	ctx.access.Lock()
	ctx.active = false
	expired := ctx.expired
	timer.Stop()
	ctx.access.Unlock()
	if err == nil && !expired && parent.Err() == nil {
		return &balancePacketConn{PacketConn: conn, release: cancel}, nil
	}
	if conn != nil {
		conn.Close()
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

type balancePacketConn struct {
	net.PacketConn
	once    sync.Once
	release func()
}

func (c *balancePacketConn) Close() error { c.once.Do(c.release); return c.PacketConn.Close() }

// Healthy members keep their configured interval. Fault/recovery confirmation
// has its own five-second cadence and shares the existing global probe budget.
func (s *LoadBalance) recoveryInterval() time.Duration {
	if s.interval <= 0 {
		return 5 * time.Second
	}
	return min(s.interval, 5*time.Second)
}

func (s *LoadBalance) udpFailWindow() time.Duration {
	return max(30*time.Second, s.interval)
}

func (s *LoadBalance) clearExpiredUDPFailureLocked(m *balanceMember, now time.Time) {
	if !m.failed[1].IsZero() && now.Sub(m.failed[1]) >= s.udpFailWindow() {
		m.failed[1] = time.Time{}
	}
}

func (s *LoadBalance) checkInterval(m *balanceMember) time.Duration {
	return s.checkIntervalLocked(m, time.Now())
}

func (s *LoadBalance) checkIntervalLocked(m *balanceMember, now time.Time) time.Duration {
	s.clearExpiredUDPFailureLocked(m, now)
	if m.state == balanceDown && !m.forceCheck && m.downStreak >= 2 {
		base := s.recoveryInterval()
		capInterval := max(base, s.interval)
		shift := min(m.downStreak-1, 4)
		backoff := base * (time.Duration(1) << shift)
		return min(capInterval, backoff)
	}
	// HTTP probes cannot verify UDP, so only trigger one fast verification
	// before m.checked catches up to m.failed[1]; once verified, keep m.failed[1]
	// for UDP cooldown until udpFailWindow expires without hammering 5s probes.
	unverifiedUDPFail := !m.failed[1].IsZero() && m.failed[1].After(m.checked)
	if m.state != balanceHealthy || m.failures > 0 || !m.failed[0].IsZero() || unverifiedUDPFail {
		return s.recoveryInterval()
	}
	return s.interval
}

func (s *LoadBalance) memberCheckOrderLocked(m *balanceMember, now time.Time) int {
	s.clearExpiredUDPFailureLocked(m, now)
	failedAt := m.failed[0]
	if m.failed[1].After(failedAt) {
		failedAt = m.failed[1]
	}
	if m.forceCheck || m.state == balanceRecovering || (m.state != balanceDown && (m.failures > 0 || failedAt.After(m.checked))) {
		return 0
	}
	hasBW := s.history != nil && s.history.Bandwidth().HasFreshSample(m.outbound.Tag(), now)
	if m.active[0]+m.active[1] > 0 {
		return 1
	}
	if s.history != nil && s.bandwidthEnabled && s.history.Bandwidth().IsDownloadFailed(m.outbound.Tag(), now, s.nodeScoreWeights) {
		return 4
	}
	switch m.state {
	case balanceHealthy:
		if hasBW {
			return 1
		}
		return 2
	case balanceUnknown:
		if hasBW {
			return 1
		}
		return 3
	default:
		// Put confirmed-down members last among due checks so 5-second timeouts
		// never stall healthy or measured candidates in the worker slots.
		return 4
	}
}

// reserveCheck returns the highest-priority due member (earliest nextCheck
// within each priority tier, preferring higher download score on cold-start
// ties) and marks it in flight. A slow member cannot hold a whole batch open
// or postpone a survivor's next check.
func (s *LoadBalance) reserveCheck(now time.Time) (int, time.Duration) {
	s.access.Lock()
	defer s.access.Unlock()
	wait := 24 * time.Hour
	if s.closed {
		return -1, wait
	}
	index := -1
	bestOrder := 99
	bestDL := -1.0
	for i := range s.members {
		m := &s.members[i]
		if m.checking {
			continue
		}
		if !m.nextCheck.After(now) {
			order := s.memberCheckOrderLocked(m, now)
			dl := 0.0
			if order == 1 && s.history != nil && s.bandwidthEnabled {
				dl = s.history.Bandwidth().DownloadScore(m.outbound.Tag(), now)
			}
			better := index < 0 || order < bestOrder
			if !better && order == bestOrder {
				if m.nextCheck.Before(s.members[index].nextCheck) {
					better = true
				} else if m.nextCheck.Equal(s.members[index].nextCheck) && dl > bestDL {
					better = true
				}
			}
			if better {
				index = i
				bestOrder = order
				bestDL = dl
			}
		} else {
			wait = min(wait, m.nextCheck.Sub(now))
		}
	}
	if index >= 0 {
		s.members[index].checking = true
		s.members[index].lastRecheck = now
		return index, 0
	}
	return -1, wait
}

func (s *LoadBalance) loop(ctx context.Context) {
	workers := min(4, len(s.members))
	if workers == 0 {
		return
	}
	jobs := make(chan balanceHealthJob, workers)
	done := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-jobs:
					if !ok {
						return
					}
					if job.target != nil {
						s.checkTarget(ctx, job.target)
					} else {
						s.checkMember(ctx, job.index)
					}
					select {
					case done <- struct{}{}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	defer func() { close(jobs); wg.Wait() }()
	timer := time.NewTimer(0)
	defer timer.Stop()
	running := 0
	for {
		if ctx.Err() != nil {
			return
		}
		wait := 24 * time.Hour
		for running < workers {
			job, delay := s.reserveHealthJob(time.Now())
			if job == nil {
				wait = delay
				break
			}
			jobs <- *job
			running++
		}
		// When all workers are occupied, completion wakes the scheduler. Do not
		// spin on an already-due member that currently has no available worker.
		timer.Reset(max(wait, time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
		case <-done:
			running--
		}
	}
}

func (s *LoadBalance) checkMember(ctx context.Context, index int) {
	result := urltest.ProbeResult{Err: context.Canceled}
	if s.history != nil && ctx.Err() == nil {
		now := time.Now()
		s.access.Lock()
		m := &s.members[index]
		s.clearExpiredUDPFailureLocked(m, now)
		member := m.outbound
		tcpFailedAt := m.failed[0]
		failedAt := tcpFailedAt
		if m.failed[1].After(failedAt) {
			failedAt = m.failed[1]
		}
		force := m.forceCheck || m.state == balanceDown || m.state == balanceRecovering || m.failures > 0 || failedAt.After(m.checked)
		urgent := m.forceCheck || m.state == balanceRecovering || (m.state != balanceDown && (m.failures > 0 || failedAt.After(m.checked)))
		since := m.checked
		if failedAt.After(since) {
			since = failedAt
		}
		interval := s.checkIntervalLocked(m, now)
		probeTimeout := s.probeTimeout()
		s.access.Unlock()
		probeCtx := urltest.WithProbeActiveGroup(urltest.WithProbeOwner(ctx, s.Tag()), s.recentlyActive(now))
		if !tcpFailedAt.IsZero() {
			probeCtx = urltest.WithProbeStartedAfter(probeCtx, tcpFailedAt)
		}
		if force {
			prio := urltest.PriorityBackground
			if urgent {
				prio = urltest.PriorityCritical
			}
			probeCtx = urltest.WithPriority(urltest.WithNewerThan(probeCtx, since), prio)
		}
		result = s.history.Probe(probeCtx, member.Tag(), urltest.ProbeLink(s.link, s.expected), interval, force, func(probeCtx context.Context) (uint16, error) {
			if ctx.Err() != nil {
				return 0, context.Canceled
			}
			if current, ok := s.manager.Outbound(member.Tag()); !ok || current != member {
				return 0, context.Canceled
			}
			probeCtx, cancel := context.WithTimeout(probeCtx, probeTimeout)
			defer cancel()
			return urltest.URLTestExpected(probeCtx, s.link, s.expected, member)
		})
	}
	s.finishCheck(index, result, time.Now())
}

// A healthy probe on another node does not guarantee it can reach the same
// destination. Check every stream against its own hostname, address and
// business evidence before forcing a reconnect. Caller holds access.
func (s *LoadBalance) replaceableStreamsLocked(failed *balanceMember, now time.Time) []io.Closer {
	if len(failed.streams) == 0 {
		return nil
	}
	window := s.freshWindow()
	var tcp []int
	udp := false
	for i := range s.members {
		m := &s.members[i]
		if m == failed || m.failures != 0 || !m.tcpHealthyAt(now, window) {
			continue
		}
		networks := m.outbound.Network()
		if failed.active[0] > 0 && slices.Contains(networks, N.NetworkTCP) {
			tcp = append(tcp, i)
		}
		if !udp && failed.active[1] > 0 && slices.Contains(networks, N.NetworkUDP) {
			s.clearExpiredUDPFailureLocked(m, now)
			udp = m.failed[1].IsZero()
		}
	}
	if len(tcp) == 0 && !udp {
		return nil
	}
	var closers []io.Closer
	for stream := range failed.streams {
		c, _ := stream.(*balanceConn)
		if c != nil && c.tcp {
			if !s.hasTCPReplacementLocked(c, tcp, now) {
				continue
			}
		} else if !udp {
			continue
		}
		delete(failed.streams, stream)
		closers = append(closers, stream)
	}
	return closers
}

func (s *LoadBalance) hasTCPReplacementLocked(c *balanceConn, candidates []int, now time.Time) bool {
	var selection balanceBusinessSelection
	if c.destination.IsDomain() {
		selection.endpoint = c.dialDestination.Addr.Unmap()
	}
	if c.businessTarget != nil {
		selection.target, selection.observe = *c.businessTarget, true
	}
	conditions := s.business.balanceConditions(&selection, now)
	for _, i := range candidates {
		if conditions[s.members[i].outbound] != balanceExcluded &&
			!s.targetExcludedBusinessLocked(i, c.destination, now, &selection) {
			return true
		}
	}
	return false
}

func (s *LoadBalance) deferStreamsLocked(index int) {
	if s.deferredStreams == nil {
		s.deferredStreams = make(map[int]struct{})
	}
	s.deferredStreams[index] = struct{}{}
}

// Keep a sparse index of down members carrying streams without a usable
// alternative. A recovered candidate may precede the next backed-off check.
func (s *LoadBalance) revisitStreamsLocked(index int, now time.Time) []io.Closer {
	m := &s.members[index]
	closers := s.replaceableStreamsLocked(m, now)
	if len(m.streams) != 0 {
		s.deferStreamsLocked(index)
	} else {
		delete(s.deferredStreams, index)
	}
	return closers
}

func (s *LoadBalance) finishCheck(index int, result urltest.ProbeResult, now time.Time) {
	var toInterrupt []io.Closer
	s.access.Lock()
	m := &s.members[index]
	m.checking = false
	if s.closed {
		s.access.Unlock()
		return
	}
	if urltest.IsLocalResourceError(result.Err) {
		// Leave the last real sample, state and counters untouched. A short
		// retry avoids both fast spinning and an hour of stale health.
		m.nextCheck = now.Add(s.recoveryInterval())
		s.access.Unlock()
		return
	}
	// Re-reading one cached result must not count as two recovery successes or
	// two failures. A pass older than the last TCP dial failure cannot readmit it.
	ok := result.Err == nil && result.Delay > 0
	fresh := !result.Time.IsZero() && result.Time.After(m.checked)
	if result.StartedAt.IsZero() {
		// Legacy results only identify a millisecond, including cached copies.
		fresh = fresh && result.Time.UnixMilli() > m.checked.UnixMilli() &&
			(!ok || result.Time.UnixMilli() > m.failed[0].UnixMilli())
	} else {
		// In-process probes retain the exact start across cache reads. A pass
		// must have started after the failure, even for sub-millisecond checks.
		fresh = fresh && !result.Time.Before(result.StartedAt) &&
			(!ok || result.StartedAt.After(m.failed[0]))
	}
	if fresh && !errors.Is(result.Err, context.Canceled) {
		var gainedCandidate bool
		if ok && len(s.deferredStreams) != 0 {
			gainedCandidate = m.failures > 0 || !m.tcpHealthyAt(now, s.freshWindow())
		}
		m.checked = result.Time
		m.forceCheck = false
		if ok {
			delete(s.deferredStreams, index)
			if s.bandwidthEnabled && s.history != nil {
				m.quality = s.history.LoadProbeQuality(m.outbound.Tag(), urltest.ProbeLink(s.link, s.expected), now)
			}
			if m.delay == 0 {
				m.delay = uint32(result.Delay)
			} else {
				m.delay = (m.delay*3 + uint32(result.Delay)) / 4
			}
			m.failures = 0
			m.downStreak = 0
			m.stalls = 0
			m.successes = min(m.successes+1, balanceRise)
			switch m.state {
			case balanceDown:
				m.state, m.successes = balanceRecovering, 1
			case balanceRecovering:
				if m.successes >= balanceRise {
					m.state = balanceHealthy
				}
			default:
				m.state = balanceHealthy
			}
			if m.state == balanceHealthy {
				// HTTP probe confirms TCP reachability; preserve recent UDP failure timestamps.
				m.failed[0] = time.Time{}
				if gainedCandidate {
					for pending := range s.deferredStreams {
						toInterrupt = append(toInterrupt, s.revisitStreamsLocked(pending, now)...)
					}
				}
			}
		} else {
			prevState := m.state
			m.successes = 0
			m.failures = min(m.failures+1, balanceFall)
			// An untested or recovering member is never admitted on a failure.
			// A known healthy member gets one fast confirmation against jitter.
			if m.state != balanceHealthy || m.failures >= balanceFall {
				m.state = balanceDown
				if prevState == balanceDown {
					m.downStreak++
				} else {
					m.downStreak = 0
				}
				// Destination-specific exclusions and UDP cooldowns can expire
				// even when no member changes generic health.
				toInterrupt = s.revisitStreamsLocked(index, now)
			}
		}
	}
	interval := s.checkIntervalLocked(m, now)
	m.nextCheck = m.checked.Add(interval)
	if !m.nextCheck.After(now) {
		m.nextCheck = now.Add(interval)
	}
	s.access.Unlock()
	for _, stream := range toInterrupt {
		stream.Close()
	}
}

// Completed transfers are a temporary tie-breaker within one eligible pool.
// They never overwrite an active bandwidth test, affect health, or cross
// inbound boundaries (in particular, panel-in cannot train tun-in).
type balanceDownloadKey struct {
	destination M.Socksaddr
	inbound     string
	family      uint8
}

type balanceDownload struct {
	leaf adapter.Outbound
	at   time.Time
	fast bool
	slow uint8
}

const (
	balanceDownloadTTL   = 90 * time.Second
	balanceDownloadLimit = 64
	balanceDownloadPeers = 8
)

func downloadDestination(ctx context.Context, dst, dial M.Socksaddr) balanceDownloadKey {
	m := adapter.ContextFrom(ctx)
	if m == nil || m.Inbound == "" || strings.HasPrefix(m.Inbound, "openbox-probe") ||
		!dst.IsValid() || (dst.Port != 80 && dst.Port != 443) || len(dst.Fqdn) > 253 {
		return balanceDownloadKey{}
	}
	family := m.IPVersion
	if dial.Addr.Is4() {
		family = 4
	} else if dial.Addr.Is6() {
		family = 6
	}
	return balanceDownloadKey{balanceTargetAddress(dst), m.Inbound, family}
}

func (s *LoadBalance) recordDownload(key balanceDownloadKey, member adapter.Outbound, bytes int64, elapsed time.Duration, now time.Time) {
	// Ignore interactive requests and long-lived streams with unknown idle time.
	if !key.destination.IsValid() || bytes < 512<<10 || elapsed <= 0 || elapsed > 30*time.Second {
		return
	}
	mbps := float64(bytes) * 8 / elapsed.Seconds() / 1e6
	slow := elapsed >= 4*time.Second && mbps <= 2
	// Small, paced responses (e.g. streaming text) cannot establish that
	// the outbound is slow. Keep smaller, conclusive fast samples.
	if slow && bytes < 1<<20 {
		return
	}
	next := balanceDownload{leaf: member, at: now, fast: mbps >= 8}
	if slow {
		next.slow = 1
	}
	s.access.Lock()
	defer s.access.Unlock()
	if s.closed {
		return
	}
	peers := s.downloads[key]
	oldest := 0
	for i, p := range peers {
		if p.leaf == member {
			// A single congested burst must not count as two independent
			// slow transfers. A later healthy completion clears the penalty.
			if now.Before(p.at) || (slow && now.Add(-elapsed).Before(p.at)) {
				return
			}
			if slow && p.slow > 0 && now.Sub(p.at) < balanceDownloadTTL {
				next.slow = 2
			}
			peers[i] = next
			return
		}
		if p.at.Before(peers[oldest].at) {
			oldest = i
		}
	}
	if !slow && !next.fast {
		return
	}
	if len(peers) == balanceDownloadPeers {
		peers[oldest] = next
		return
	}
	if len(peers) == 0 && len(s.downloads) >= balanceDownloadLimit {
		for k, entries := range s.downloads {
			if !slices.ContainsFunc(entries, func(p balanceDownload) bool { return now.Sub(p.at) < balanceDownloadTTL }) {
				delete(s.downloads, k)
			}
		}
		if len(s.downloads) >= balanceDownloadLimit {
			return
		}
	}
	if s.downloads == nil {
		s.downloads = make(map[balanceDownloadKey][]balanceDownload)
	}
	s.downloads[key] = append(peers, next)
}

func (s *LoadBalance) downloadConditionsLocked(key balanceDownloadKey, conditions map[adapter.Outbound]balanceBusinessCondition, weights map[string]float64, now time.Time) map[adapter.Outbound]balanceBusinessCondition {
	peers := s.downloads[key]
	// Require a recent fast alternative in this very reservation. A slow
	// origin, a down peer, or an exhausted main pool cannot penalize everyone.
	if !slices.ContainsFunc(peers, func(p balanceDownload) bool {
		return p.fast && now.Sub(p.at) < balanceDownloadTTL && !p.at.After(now) &&
			conditions[p.leaf] == 0 && weights[p.leaf.Tag()] > 0
	}) {
		return conditions
	}
	for _, p := range peers {
		if p.slow >= 2 && now.Sub(p.at) < balanceDownloadTTL && !p.at.After(now) &&
			conditions[p.leaf] == 0 && weights[p.leaf.Tag()] > 0 {
			if conditions == nil {
				conditions = make(map[adapter.Outbound]balanceBusinessCondition)
			}
			conditions[p.leaf] = balanceDegraded
		}
	}
	return conditions
}
