package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/interrupt"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
)

const LoadBalanceType = "loadbalance"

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
	interrupts  *interrupt.Group
}

// Deliberately NOT adapter.OutboundGroup: the router flattens that interface to
// a single leaf before DialContext, bypassing balancing, retries and accounting.
// All() is exposed separately by Clash API, and reads never select a member.
type LoadBalance struct {
	bandwidthEnabled bool
	nodeScoreWeights *option.NodeScoreWeights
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
	targetTurn    bool
	lastTraffic   atomic.Int64

	idleCandidates []int // reused under access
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
	cancel := s.cancel
	s.access.Unlock()
	if cancel != nil {
		cancel()
	}
	// Existing connections belong to the caller. Hot replacement must not close them.
	return nil
}

func (s *LoadBalance) All() []string        { return append([]string{}, s.tags...) }
func (s *LoadBalance) References() []string { return s.All() }

type BalanceMemberStatus struct {
	Name         string             `json:"name"`
	Active       int                `json:"active"`
	Healthy      *bool              `json:"healthy"`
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
	result := make([]BalanceMemberStatus, 0, len(s.members))
	for i := range s.members {
		member := &s.members[i]
		s.clearExpiredUDPFailureLocked(member, now)
		var healthy *bool
		var checkedAt, failedAt int64
		if !member.checked.IsZero() {
			value := member.state == balanceHealthy
			healthy = &value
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
		result = append(result, BalanceMemberStatus{Name: member.outbound.Tag(), Active: member.active[0] + member.active[1], Healthy: healthy, CheckedAt: checkedAt, DialFailedAt: failedAt, State: state, Successes: member.successes, Failures: member.failures, NextCheckAt: nextCheckAt})
	}
	return result
}

// Reserve under the same lock as selection: simultaneous connects cannot all
// observe the same idle node. Active includes in-flight dials and UDP sessions.
func (s *LoadBalance) reserve(network string, tried map[int]bool, destination ...M.Socksaddr) (int, adapter.Outbound, int) {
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
		if picked, candidates, ok, coldUpgradeTag := s.reserveBandwidthLocked(network, tried, destination...); ok {
			s.members[picked].active[netIndex]++
			s.cursor = (picked + 1) % len(s.members)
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
	candidates := 0
	now := time.Now()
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
			if netIndex == 0 && len(destination) > 0 && s.targetExcludedLocked(i, destination[0], now) {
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
			if best == -1 || m.active[0]+m.active[1] < s.members[best].active[0]+s.members[best].active[1] {
				best = i
				idle = idle[:0]
			}
			if m.active[0]+m.active[1] == s.members[best].active[0]+s.members[best].active[1] {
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
			shortest = 0
			break
		}
		if shortest == 0 || m.delay < shortest {
			shortest = m.delay
		}
	}
	if shortest > 0 {
		for _, i := range idle {
			if s.members[i].delay <= shortest+max(20, shortest/5) {
				best = i
				break
			}
		}
	}
	s.members[best].active[netIndex]++
	if s.history != nil {
		s.history.Bandwidth().Reserve(s.members[best].outbound.Tag(), []string{s.Tag()})
	}
	s.cursor = (best + 1) % len(s.members)
	return best, s.members[best].outbound, candidates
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
		// Repeated failures cannot turn every request into a probe.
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

func (s *LoadBalance) attachMemberConn(index int, closer io.Closer, isExternal bool) func() {
	s.access.Lock()
	if s.closed || index < 0 || index >= len(s.members) {
		s.access.Unlock()
		return nil
	}
	m := &s.members[index]
	if m.interrupts == nil {
		m.interrupts = interrupt.NewGroup()
	}
	ig := m.interrupts
	s.access.Unlock()
	return ig.Add(closer, isExternal)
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
	if N.NetworkName(network) != N.NetworkTCP && N.NetworkName(network) != N.NetworkUDP {
		return nil, N.ErrUnknownNetwork
	}
	s.touchTraffic()
	healthDestination := balanceApplicationDestination(ctx, destination)
	conn, member, memberIndex, release, err := balanceConnect(s, ctx, network, func(attemptCtx context.Context, budget time.Duration, member adapter.Outbound) (net.Conn, error) {
		return dialAttempt(attemptCtx, budget, member, network, destination)
	}, healthDestination, destination)
	if err != nil {
		return nil, err
	}
	s.record(ctx, member)
	var detachFn func()
	doneAttach := make(chan struct{})
	observed := &balanceConn{
		Conn: conn,
		release: func() {
			<-doneAttach
			if detachFn != nil {
				detachFn()
			}
			release()
		},
		ctx:             ctx,
		group:           s,
		destination:     healthDestination,
		dialDestination: destination,
		member:          member,
		tcp:             N.NetworkName(network) == N.NetworkTCP,
	}
	detachFn = s.attachMemberConn(memberIndex, observed, interrupt.IsExternalConnectionFromContext(ctx))
	close(doneAttach)
	return observed, nil
}

type balanceConnectResult[T io.Closer] struct {
	conn      T
	member    adapter.Outbound
	index     int
	release   func()
	err       error
	proxyPath *adapter.OpenBoxProxyPath
}

// Keep a full handshake allowance for each member while hedging a stalled dial.
// Only transport connections race: application bytes are sent once, after a
// winner is returned. Bound in-flight attempts and close every losing result.
func balanceConnect[T io.Closer](s *LoadBalance, ctx context.Context, network string, attempt func(context.Context, time.Duration, adapter.Outbound) (T, error), destination ...M.Socksaddr) (T, adapter.Outbound, int, func(), error) {
	var zero T
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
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
					}
				}
			}()
		}
	}()
	start := func() bool {
		if ctx.Err() != nil || time.Until(deadline) <= 0 {
			return false
		}
		started := time.Now()
		i, member, _ := s.reserve(network, tried, destination...)
		if member == nil {
			return false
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
		pendingStart[i] = started
		dialTimeout := s.dialTimeout()
		budget := min(dialTimeout, time.Until(deadline))
		go func() {
			conn, err := attempt(attemptCtx, budget, member)
			if err != nil {
				// A losing/cancelled attempt is not a node failure.
				callerTimeout := budget < dialTimeout && errors.Is(err, context.DeadlineExceeded)
				failed := attemptCtx.Err() == nil && ctx.Err() == nil && !callerTimeout && time.Now().Before(deadline)
				if failed && N.NetworkName(network) == N.NetworkTCP && len(destination) > 0 {
					s.recordTargetFailure(i, destination[0], time.Now(), true, destination[1:]...)
				}
				release(failed)
				cancel()
			}
			results <- balanceConnectResult[T]{conn: conn, member: member, index: i, err: err, proxyPath: proxyPath, release: func() { cancel(); release(false) }}
		}()
		return true
	}
	stagger := time.NewTicker(200 * time.Millisecond)
	defer stagger.Stop()
	timer := time.NewTimer(max(time.Until(deadline), 0))
	defer timer.Stop()
	var last error
	for {
		if err := ctx.Err(); err != nil {
			return zero, nil, -1, nil, err
		}
		if len(pending) == 0 && !start() {
			if last == nil {
				last = errors.New("no available load balance node")
			}
			return zero, nil, -1, nil, last
		}
		select {
		case <-ctx.Done():
			return zero, nil, -1, nil, ctx.Err()
		case <-timer.C:
			return zero, nil, -1, nil, context.DeadlineExceeded
		case <-stagger.C:
			if len(pending) < parallel {
				start()
			}
		case r := <-results:
			delete(pending, r.index)
			delete(pendingStart, r.index)
			if r.err == nil {
				var stalled []int
				if ctx.Err() == nil && len(pendingStart) > 0 {
					now := time.Now()
					for idx, startedAt := range pendingStart {
						if now.Sub(startedAt) >= 200*time.Millisecond {
							stalled = append(stalled, idx)
						}
					}
				}
				s.recordHedgeOutcome(r.index, stalled)
				parent := adapter.OpenBoxProxyPathFrom(ctx)
				parent.Record(r.proxyPath.Hops())
				return r.conn, r.member, r.index, r.release, nil
			}
			last = r.err
			start()
		}
	}
}

// A UDP association stays on one node for its lifetime; never stripe packets
// of an existing QUIC/UDP session across different public source addresses.
func (s *LoadBalance) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	s.touchTraffic()
	conn, member, memberIndex, release, err := balanceConnect(s, ctx, N.NetworkUDP, func(attemptCtx context.Context, budget time.Duration, member adapter.Outbound) (net.PacketConn, error) {
		return balancePacketAttempt(attemptCtx, budget, member, destination)
	})
	if err != nil {
		return nil, err
	}
	s.record(ctx, member)
	var detachFn func()
	doneAttach := make(chan struct{})
	wrapped := &balancePacketConn{
		PacketConn: conn,
		release: func() {
			<-doneAttach
			if detachFn != nil {
				detachFn()
			}
			release()
		},
	}
	detachFn = s.attachMemberConn(memberIndex, wrapped, interrupt.IsExternalConnectionFromContext(ctx))
	close(doneAttach)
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

func (s *LoadBalance) finishCheck(index int, result urltest.ProbeResult, now time.Time) {
	var toInterrupt *interrupt.Group
	s.access.Lock()
	m := &s.members[index]
	m.checking = false
	if s.closed {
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
		m.checked = result.Time
		m.forceCheck = false
		if ok {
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
					toInterrupt = m.interrupts
				}
			}
		}
	}
	interval := s.checkIntervalLocked(m, now)
	m.nextCheck = m.checked.Add(interval)
	if !m.nextCheck.After(now) {
		m.nextCheck = now.Add(interval)
	}
	s.access.Unlock()
	if toInterrupt != nil {
		toInterrupt.Interrupt(true)
	}
}
