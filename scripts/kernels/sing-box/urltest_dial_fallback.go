package group

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/interrupt"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

// One outer URLTest owns the whole request budget; nested groups cannot multiply it.
type dialFallbackKey struct{}
type dialBudgetKey struct{}
type dialBudget struct {
	access   sync.Mutex
	deadline time.Time
	attempts int
}

func (s *URLTest) DialFallbackContext(ctx context.Context) context.Context {
	if ctx.Value(dialBudgetKey{}) != nil {
		return ctx
	}
	deadline := time.Now().Add(dialFallbackTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return context.WithValue(ctx, dialBudgetKey{}, &dialBudget{deadline: deadline})
}
func (b *dialBudget) take() bool {
	b.access.Lock()
	defer b.access.Unlock()
	if b.attempts >= 2 || !time.Now().Before(b.deadline) {
		return false
	}
	b.attempts++
	return true
}

var fallbackDialSlots = make(chan struct{}, 16)
var dialFallbackTimeout = 15 * time.Second

type frozenDialOutbound struct {
	adapter.Outbound
	groups []adapter.OutboundGroup
}
type frozenDialConn struct {
	net.Conn
	detach   []func()
	once     sync.Once
	closeErr error
}

func (c *frozenDialConn) Close() error {
	c.once.Do(func() {
		for _, remove := range c.detach {
			remove()
		}
		c.closeErr = c.Conn.Close()
	})
	return c.closeErr
}
func (c *frozenDialConn) Upstream() any           { return c.Conn }
func (c *frozenDialConn) ReaderReplaceable() bool { return true }
func (c *frozenDialConn) WriterReplaceable() bool { return true }
func (o *frozenDialOutbound) DialContext(ctx context.Context, n string, d M.Socksaddr) (net.Conn, error) {
	for _, group := range o.groups {
		if child, ok := group.(*URLTest); ok {
			child.group.Touch()
		}
	}
	conn, err := o.Outbound.DialContext(ctx, n, d)
	if err != nil {
		return conn, err
	}
	tracked := &frozenDialConn{Conn: conn}
	leafTag := ""
	if o.Outbound != nil {
		leafTag = o.Outbound.Tag()
	}
	for _, g := range o.groups {
		if leafTag != "" {
			if leafGroup, ok := g.(interface {
				AttachLeafConnection(io.Closer, string) func()
			}); ok {
				tracked.detach = append(tracked.detach, leafGroup.AttachLeafConnection(tracked, leafTag))
				continue
			}
		}
		tracked.detach = append(tracked.detach, g.AttachConnection(tracked))
	}
	return tracked, nil
}
func freezeDial(outbound adapter.Outbound) *frozenDialOutbound {
	f := &frozenDialOutbound{}
	seen := map[string]bool{}
	for {
		if outbound == nil || seen[outbound.Tag()] {
			return nil
		}
		seen[outbound.Tag()] = true
		g, ok := outbound.(adapter.OutboundGroup)
		if !ok {
			f.Outbound = outbound
			return f
		}
		f.groups = append(f.groups, g)
		outbound = g.Selected(N.NetworkTCP)
	}
}
func (s *URLTest) BusinessPreferenceEnabled() bool { return s.business != nil }

func (s *URLTest) ConfirmFailure(leaf adapter.Outbound, network string) {
	s.group.confirmFailure(leaf, network)
}
func (s *URLTest) DialContextWithFallback(ctx context.Context, network string, d M.Socksaddr, leaf adapter.Outbound) (net.Conn, error) {
	return s.dialTCPWithFallback(ctx, network, d, leaf)
}
func (s *URLTest) dialChain(ctx context.Context, chosen *frozenDialOutbound) []adapter.Outbound {
	metadata := adapter.ContextFrom(ctx)
	if metadata == nil {
		return nil
	}
	for i, it := range metadata.OutboundChain {
		if it == s {
			chain := append([]adapter.Outbound(nil), metadata.OutboundChain[:i+1]...)
			for _, g := range chosen.groups {
				chain = append(chain, g)
			}
			return append(chain, chosen.Outbound)
		}
	}
	return nil
}

func (g *URLTestGroup) dialFreshWindow() time.Duration {
	return g.freshWindow()
}

func (g *URLTestGroup) dialBackup(primary adapter.Outbound) adapter.Outbound {
	return g.dialBackupSelecting(nil, RealTag(primary, N.NetworkTCP))
}

func (g *URLTestGroup) dialBackupExcluding(excluded ...string) adapter.Outbound {
	return g.dialBackupSelecting(nil, excluded...)
}

func (g *URLTestGroup) maxKnownTierForBackup(now time.Time, freshWindow time.Duration, excluded ...string) int {
	if g == nil || g.history == nil || !g.bandwidthEnabled || !urltest.DownloadWeightEnabled(g.nodeScoreWeights) {
		return -1
	}
	var excludedSet map[string]bool
	if len(excluded) > 0 {
		excludedSet = make(map[string]bool, len(excluded))
		for _, tag := range excluded {
			if tag != "" {
				excludedSet[tag] = true
			}
		}
	}
	bw := g.history.Bandwidth()
	probeLink := g.ProbeLink()
	maxTier := -1
	for _, candidate := range g.outbounds {
		tag := RealTag(candidate, N.NetworkTCP)
		if tag == "" || excludedSet[tag] {
			continue
		}
		leaf, ok := g.outbound.Outbound(tag)
		if !ok || leaf.Type() == C.TypeDirect || leaf.Type() == C.TypeBlock || !slices.Contains(leaf.Network(), N.NetworkTCP) {
			continue
		}
		h := g.history.LoadProbeHistory(tag, probeLink)
		if h == nil || h.Delay == 0 || now.Before(h.Time) || now.Sub(h.Time) > freshWindow {
			continue
		}
		if tier := bw.BandwidthTier(tag, now, g.nodeScoreWeights); tier > maxTier {
			maxTier = tier
		}
	}
	return maxTier
}

func (g *URLTestGroup) dialBackupSelecting(businessExcluded map[string]bool, tried ...string) adapter.Outbound {
	type backupCandidate struct {
		outbound adapter.Outbound
		tag      string
		delay    uint16
	}
	now := time.Now()
	freshWindow := g.dialFreshWindow()
	eligible := make([]backupCandidate, 0, len(g.outbounds))
	var fullProbes map[string]urltest.ProbeQuality
	useColdBandwidth := g.bandwidthEnabled && g.history != nil && urltest.DownloadWeightEnabled(g.nodeScoreWeights)
	var unknownEligible []backupCandidate
	var unknownFullProbes map[string]urltest.ProbeQuality
	if g.bandwidthEnabled && g.history != nil {
		fullProbes = make(map[string]urltest.ProbeQuality, len(g.outbounds))
	}
	var triedSet map[string]bool
	if len(tried) > 0 {
		triedSet = make(map[string]bool, len(tried))
		for _, tag := range tried {
			if tag != "" {
				triedSet[tag] = true
			}
		}
	}
	probeLink := g.ProbeLink()
	for _, candidate := range g.outbounds {
		tag := RealTag(candidate, N.NetworkTCP)
		if tag == "" || businessExcluded[tag] {
			continue
		}
		leaf, ok := g.outbound.Outbound(tag)
		if !ok {
			continue
		}
		if leaf.Type() == C.TypeDirect || leaf.Type() == C.TypeBlock {
			continue
		}
		supports := false
		for _, network := range leaf.Network() {
			if network == N.NetworkTCP {
				supports = true
				break
			}
		}
		if !supports {
			continue
		}
		h := g.history.LoadProbeHistory(tag, probeLink)
		if h == nil || h.Delay == 0 || now.Before(h.Time) || now.Sub(h.Time) > freshWindow {
			if useColdBandwidth && g.history.IsProbeUnknown(tag, probeLink, now, freshWindow) {
				if unknownFullProbes == nil {
					unknownFullProbes = make(map[string]urltest.ProbeQuality)
				}
				if _, seen := unknownFullProbes[tag]; !seen {
					unknownFullProbes[tag] = g.history.Bandwidth().MergeQuality(tag, g.link, g.expected.String(), urltest.ProbeQuality{}, now)
					if !triedSet[tag] {
						unknownEligible = append(unknownEligible, backupCandidate{outbound: candidate, tag: tag})
					}
				}
			}
			continue
		}
		if fullProbes != nil {
			if _, seen := fullProbes[tag]; !seen {
				probe := g.history.LoadProbeQuality(tag, probeLink, now)
				if probe.Delay == 0 {
					probe.Delay = float64(h.Delay)
				}
				probe = g.history.Bandwidth().MergeQuality(tag, g.link, g.expected.String(), probe, now)
				fullProbes[tag] = probe
			}
		}
		if triedSet[tag] {
			continue
		}
		eligible = append(eligible, backupCandidate{outbound: candidate, tag: tag, delay: h.Delay})
	}
	if len(eligible) == 0 {
		if useColdBandwidth && len(unknownEligible) > 0 {
			bw := g.history.Bandwidth()
			maxUnknownTier := -1
			for _, item := range unknownEligible {
				if tier := bw.BandwidthTier(item.tag, now, g.nodeScoreWeights); tier > maxUnknownTier {
					maxUnknownTier = tier
				}
			}
			coldProbes := make(map[string]urltest.ProbeQuality, len(unknownFullProbes))
			coldEligible := make([]backupCandidate, 0, len(unknownEligible))
			for tag, probe := range unknownFullProbes {
				if bw.BandwidthTier(tag, now, g.nodeScoreWeights) == maxUnknownTier {
					coldProbes[tag] = probe
				}
			}
			for _, item := range unknownEligible {
				if bw.BandwidthTier(item.tag, now, g.nodeScoreWeights) == maxUnknownTier {
					coldEligible = append(coldEligible, item)
				}
			}
			if len(coldEligible) > 0 {
				if scores, ok := bw.QualityScoresForUntried(coldProbes, triedSet, now, g.nodeScoreWeights); ok {
					var best adapter.Outbound
					bestScore := -1.0
					for _, item := range coldEligible {
						score, scored := scores[item.tag]
						if !scored {
							continue
						}
						if best == nil || score > bestScore {
							best = item.outbound
							bestScore = score
						}
					}
					if best != nil {
						return best
					}
				}
				return coldEligible[0].outbound
			}
		}
		return nil
	}
	if fullProbes != nil {
		if scores, ok := g.history.Bandwidth().QualityScoresForUntried(fullProbes, triedSet, now, g.nodeScoreWeights); ok {
			var best adapter.Outbound
			bestScore := -1.0
			var bestDelay uint16
			for _, item := range eligible {
				score, scored := scores[item.tag]
				if !scored {
					continue
				}
				if best == nil || score > bestScore || (score == bestScore && item.delay < bestDelay) {
					best = item.outbound
					bestScore = score
					bestDelay = item.delay
				}
			}
			if best != nil {
				return best
			}
		}
	}
	var best adapter.Outbound
	var delay uint16
	for _, item := range eligible {
		if best == nil || item.delay < delay {
			best = item.outbound
			delay = item.delay
		}
	}
	return best
}

type freshDialBackupCtx struct {
	now              time.Time
	freshWindow      time.Duration
	probeLink        string
	useColdBandwidth bool
	primaryTag       string
	maxKnownTierInit bool
	maxKnownTier     int
}

func (g *URLTestGroup) newFreshDialBackupCtx(now time.Time, freshWindow time.Duration, primaryTag string) *freshDialBackupCtx {
	return &freshDialBackupCtx{
		now:              now,
		freshWindow:      freshWindow,
		probeLink:        g.ProbeLink(),
		useColdBandwidth: g.bandwidthEnabled && g.history != nil && urltest.DownloadWeightEnabled(g.nodeScoreWeights),
		primaryTag:       primaryTag,
		maxKnownTier:     -1,
	}
}

func (g *URLTestGroup) freshDialBackupLeaf(leaf adapter.Outbound, checkCurrent bool, ctx *freshDialBackupCtx) (bool, uint16) {
	if leaf == nil || leaf.Tag() == ctx.primaryTag || leaf.Type() == C.TypeDirect || leaf.Type() == C.TypeBlock || !slices.Contains(leaf.Network(), N.NetworkTCP) {
		return false, 0
	}
	if checkCurrent {
		if current, ok := g.outbound.Outbound(leaf.Tag()); !ok || current != leaf {
			return false, 0
		}
	}
	if g.history == nil {
		return false, 0
	}
	h := g.history.LoadProbeHistory(leaf.Tag(), ctx.probeLink)
	if h != nil && h.Delay > 0 {
		age := ctx.now.Sub(h.Time)
		if age >= 0 && age <= ctx.freshWindow {
			return true, h.Delay
		}
	}
	if ctx.useColdBandwidth && g.history.IsProbeUnknown(leaf.Tag(), ctx.probeLink, ctx.now, ctx.freshWindow) {
		if !ctx.maxKnownTierInit {
			ctx.maxKnownTier = g.maxKnownTierForBackup(ctx.now, ctx.freshWindow, ctx.primaryTag)
			ctx.maxKnownTierInit = true
		}
		return ctx.maxKnownTier < 0, 0
	}
	return false, 0
}

// hasDialBackup checks in amortized O(1) whether at least one healthy (or
// cold-bandwidth unknown) TCP backup candidate exists, avoiding full-group
// quality scoring on every normal dial that succeeds on the primary.
func (g *URLTestGroup) hasDialBackup(primary *frozenDialOutbound, now time.Time, freshWindow time.Duration) bool {
	if g == nil || primary == nil || g.history == nil {
		return false
	}
	primaryTag := primary.Tag()
	probeLink := g.ProbeLink()
	useColdBandwidth := g.bandwidthEnabled && urltest.DownloadWeightEnabled(g.nodeScoreWeights)
	hasUnknown := false
	for _, candidate := range g.outbounds {
		tag := RealTag(candidate, N.NetworkTCP)
		if tag == "" || tag == primaryTag {
			continue
		}
		leaf, ok := g.outbound.Outbound(tag)
		if !ok || leaf.Type() == C.TypeDirect || leaf.Type() == C.TypeBlock || !slices.Contains(leaf.Network(), N.NetworkTCP) {
			continue
		}
		h := g.history.LoadProbeHistory(tag, probeLink)
		if h != nil && h.Delay > 0 && !now.Before(h.Time) && now.Sub(h.Time) <= freshWindow {
			return true
		}
		if useColdBandwidth && !hasUnknown && g.history.IsProbeUnknown(tag, probeLink, now, freshWindow) {
			hasUnknown = true
		}
	}
	return hasUnknown
}

func (g *URLTestGroup) freshDialBackup(candidate, primary *frozenDialOutbound) bool {
	if candidate == nil || primary == nil {
		return false
	}
	now := time.Now()
	ctx := g.newFreshDialBackupCtx(now, g.dialFreshWindow(), primary.Tag())
	ok, _ := g.freshDialBackupLeaf(candidate.Outbound, true, ctx)
	return ok
}

// A successful connection may lazily finish its protocol handshake on first
// write. Retire the dialing timer without cancelling the context it still owns.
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
	net.Conn
	cancel context.CancelFunc
}

func (c *dialAttemptConn) Upstream() any           { return c.Conn }
func (c *dialAttemptConn) ReaderReplaceable() bool { return true }
func (c *dialAttemptConn) WriterReplaceable() bool { return true }
func (c *dialAttemptConn) Close() error            { err := c.Conn.Close(); c.cancel(); return err }

func dialAttempt(parent context.Context, timeout time.Duration, outbound adapter.Outbound, network string, destination M.Socksaddr) (net.Conn, error) {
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
	conn, err := outbound.DialContext(ctx, network, destination)
	ctx.access.Lock()
	ctx.active = false
	expired := ctx.expired
	timer.Stop()
	ctx.access.Unlock()
	if err == nil && !expired && parent.Err() == nil {
		return &dialAttemptConn{Conn: conn, cancel: cancel}, nil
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

// The router hands the group one DNS answer at a time. With only two
// attempts across the entire serial loop, use a second distinct answer on
// fallback instead of exhausting both attempts on the same address. Never
// substitute the application target for a detour's own transport address.
func fallbackDestination(ctx context.Context, dst M.Socksaddr) M.Socksaddr {
	if !dst.IsIP() || log.IsProxyTransport(ctx) {
		return dst
	}
	m := adapter.ContextFrom(ctx)
	if m == nil || m.Destination.Port != dst.Port || len(m.DestinationAddresses) < 2 ||
		m.DestinationAddresses[0].Unmap() != dst.Addr.Unmap() {
		return dst
	}
	for _, ip := range m.DestinationAddresses[1:] {
		if ip.IsValid() && ip.Unmap() != dst.Addr.Unmap() {
			return M.SocksaddrFrom(ip, dst.Port)
		}
	}
	return dst
}

func (s *URLTest) dialTCPWithFallback(ctx context.Context, network string, destination M.Socksaddr, primary adapter.Outbound) (net.Conn, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.group.Touch()
	primaryFrozen := freezeDial(primary)
	if primaryFrozen == nil {
		return nil, errors.New("missing TCP leaf")
	}
	now := time.Now()
	freshWindow := s.group.dialFreshWindow()
	if s.bandwidthEnabled && s.group != nil && s.group.history != nil && urltest.DownloadWeightEnabled(s.nodeScoreWeights) &&
		s.group.history.IsProbeUnknown(primaryFrozen.Tag(), s.group.ProbeLink(), now, freshWindow) {
		s.group.triggerColdStartProbe(primaryFrozen.Outbound)
	}
	baseline := primaryFrozen
	exit, pin := s.group.exitKey(ctx, network, destination)
	if pin {
		if member := s.group.leasedExit(exit, now, freshWindow); member != nil && member != primaryFrozen.Outbound {
			primaryFrozen = freezeDial(member)
		}
	}
	if s.group.exitAffinity != nil && !s.group.liveExit(primaryFrozen.Outbound) {
		return nil, context.Canceled
	}
	var backup adapter.Outbound
	var backupFrozen *frozenDialOutbound
	var leaves []adapter.Outbound
	hasBackup := false
	var target businessTarget
	choice := businessOriginal
	var lease uint64
	observe := false
	if s.business != nil && N.NetworkName(network) == N.NetworkTCP && isBusinessProxy(primaryFrozen.Outbound) {
		target, observe = businessDestination(ctx, destination)
		if observe {
			// Preserve the ordinary baseline, but expose every currently permitted
			// healthy leaf. The model keeps bounded evidence and rotates trials.
			leaves = make([]adapter.Outbound, 1, len(s.group.outbounds)+1)
			leaves[0] = primaryFrozen.Outbound
			paths := map[adapter.Outbound]adapter.Outbound{primaryFrozen.Outbound: primaryFrozen}
			delays := make(map[string]uint16, len(s.group.outbounds))
			backupCtx := s.group.newFreshDialBackupCtx(now, freshWindow, primaryFrozen.Tag())
			for _, candidate := range s.group.outbounds {
				tag := RealTag(candidate, N.NetworkTCP)
				if tag == "" {
					continue
				}
				leaf, ok := s.group.outbound.Outbound(tag)
				if !ok || paths[leaf] != nil {
					continue
				}
				// Freeze only the actually chosen path, not hundreds of wrappers
				// and nested-group maps on every new connection.
				fresh, delay := s.group.freshDialBackupLeaf(leaf, false, backupCtx)
				if !fresh {
					continue
				}
				if delay > 0 {
					delays[tag] = delay
				}
				leaves, paths[leaf] = append(leaves, leaf), candidate
			}
			// Keep the eligible leaves for business exclusions on fallback,
			// but only rank them when the target has live evidence.
			hasBackup = len(leaves) > 1
			if hasBackup && !s.business.startColdDial(target, now) {
				// Pre-sort non-primary healthy candidates by base probe delay ascending so
				// unscored trials try the lowest-latency backup first and scored ties break
				// by lowest base latency.
				slices.SortStableFunc(leaves[1:], func(a, b adapter.Outbound) int {
					da, db := delays[a.Tag()], delays[b.Tag()]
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
				var scoreCtx businessScoreContext
				if s.bandwidthEnabled {
					scoreCtx = s.group.qualityScoreContext(N.NetworkTCP, now)
				}
				chosen, decision, token := s.business.chooseAttemptWithScores(target, primaryFrozen.Outbound, leaves, scoreCtx, now)
				choice, lease = decision, token
				if chosen != baseline.Outbound {
					selected := freezeDial(paths[chosen])
					if selected != nil && selected.Outbound == chosen {
						if ok, _ := s.group.freshDialBackupLeaf(selected.Outbound, true, backupCtx); ok {
							primaryFrozen = selected
						} else {
							s.business.finishAttempt(target, chosen, lease)
							choice, lease = businessOriginal, 0
						}
					} else {
						s.business.finishAttempt(target, chosen, lease)
						choice, lease = businessOriginal, 0
					}
				}
				if primaryFrozen != baseline && len(leaves) == 2 {
					baselineCtx := s.group.newFreshDialBackupCtx(now, freshWindow, primaryFrozen.Tag())
					hasBackup, _ = s.group.freshDialBackupLeaf(baseline.Outbound, true, baselineCtx)
					if !hasBackup {
						hasBackup = s.group.hasDialBackup(primaryFrozen, now, freshWindow)
					}
				}
			}
		}
	}
	if !observe {
		hasBackup = s.group.hasDialBackup(primaryFrozen, now, freshWindow)
	}
	handedOff := false
	defer func() {
		if observe && !handedOff {
			s.business.finishAttempt(target, primaryFrozen.Outbound, lease)
		}
	}()
	updateChainBeforeDial := func(chosen *frozenDialOutbound) {
		if metadata := adapter.ContextFrom(ctx); metadata != nil {
			if chain := s.dialChain(ctx, chosen); len(chain) > 0 {
				metadata.OutboundChain = chain
				urltest.ResolveBandwidthContext(ctx)
			}
		}
	}
	connected := func(conn net.Conn, chosen *frozenDialOutbound, decision businessChoice, started time.Time, token uint64) (net.Conn, error) {
		// A hot replacement may retire this group or its member during dial.
		if s.group.exitAffinity != nil && !s.group.liveExit(chosen.Outbound) {
			_ = conn.Close()
			return nil, context.Canceled
		}
		handedOff = true
		if pin {
			s.group.rememberExit(exit, chosen.Outbound, started, freshWindow)
		}
		if chosen != baseline || log.IsProxyTransport(ctx) {
			if chain := s.dialChain(ctx, chosen); len(chain) > 0 {
				adapter.ContextFrom(ctx).OutboundChain = chain
				urltest.ResolveBandwidthContext(ctx)
			}
		}
		conn = s.group.attachLeafConn(chosen.Tag(), conn, interrupt.IsExternalConnectionFromContext(ctx))
		if observe && isBusinessProxy(chosen.Outbound) {
			conn = s.business.wrapConnWithFailure(ctx, conn, target, chosen.Outbound, decision, baseline.Tag(), started, token, func() {
				s.group.confirmFailure(chosen, network)
			})
		}
		return conn, nil
	}
	ctx = s.DialFallbackContext(ctx)
	budget := ctx.Value(dialBudgetKey{}).(*dialBudget)
	deadline := budget.deadline
	nested := context.WithValue(ctx, dialFallbackKey{}, true)
	firstCtx := nested
	proxyPath := adapter.OpenBoxProxyPathFrom(ctx)
	var firstPath *adapter.OpenBoxProxyPath
	if proxyPath != nil {
		firstCtx, firstPath = adapter.ForkOpenBoxProxyPath(firstCtx)
	}
	if primaryFrozen != baseline {
		updateChainBeforeDial(primaryFrozen)
		firstCtx = adapter.WithLogOutboundChain(firstCtx, s.dialChain(ctx, primaryFrozen))
	}
	nextDestination := fallbackDestination(ctx, destination)
	firstBudget := time.Until(deadline)
	if hasBackup || nextDestination != destination {
		firstBudget /= 2
		capBudget := 4 * time.Second
		if s.group.history != nil && s.group.history.Confirming(primaryFrozen.Tag(), s.group.ProbeLink()) {
			capBudget = 2 * time.Second
		}
		if firstBudget > capBudget {
			firstBudget = capBudget
		}
	}
	if firstBudget <= 0 {
		return nil, context.DeadlineExceeded
	}
	if !budget.take() {
		return nil, errors.New("URLTest dial attempt budget exhausted")
	}
	started := time.Now()
	conn, err := dialAttempt(firstCtx, firstBudget, primaryFrozen, network, destination)
	if err == nil {
		proxyPath.Record(firstPath.Hops())
		return connected(conn, primaryFrozen, choice, started, lease)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if urltest.IsLocalResourceError(err) {
		return nil, err
	}
	if observe && nextDestination == destination && firstBudget >= time.Second && businessDialFailure(err) {
		s.business.record(target, primaryFrozen.Outbound, time.Now(), 0)
	}
	if observe {
		s.business.finishAttempt(target, primaryFrozen.Outbound, lease)
	}
	if pin {
		s.group.exitAffinity.failedExit(exit, primaryFrozen.Outbound)
	}
	if nextDestination == destination {
		s.group.confirmFailure(primaryFrozen, network)
	}
	remaining := time.Until(deadline)
	if !hasBackup || remaining <= 0 {
		return nil, err
	}
	if observe && len(leaves) > 1 {
		fbNow := time.Now()
		fbCtx := s.group.newFreshDialBackupCtx(fbNow, s.group.dialFreshWindow(), primaryFrozen.Tag())
		if primaryFrozen != baseline && !s.business.excluded(target, baseline.Outbound, fbNow) {
			if ok, _ := s.group.freshDialBackupLeaf(baseline.Outbound, true, fbCtx); ok {
				backup, backupFrozen = baseline, baseline
			}
		}
		if backup == nil {
			var businessExcluded map[string]bool
			for _, leaf := range leaves {
				tag := leaf.Tag()
				if tag != "" && tag != primaryFrozen.Tag() && s.business.excluded(target, leaf, fbNow) {
					if businessExcluded == nil {
						businessExcluded = make(map[string]bool)
					}
					businessExcluded[tag] = true
				}
			}
			backup = s.group.dialBackupSelecting(businessExcluded, primaryFrozen.Tag())
			if backup == nil {
				if primaryFrozen != baseline {
					if ok, _ := s.group.freshDialBackupLeaf(baseline.Outbound, true, fbCtx); ok {
						backup, backupFrozen = baseline, baseline
					}
				}
				if backup == nil {
					backup = s.group.dialBackupSelecting(nil, primaryFrozen.Tag())
				}
			}
		}
	} else {
		backup = s.group.dialBackup(primaryFrozen)
	}
	if backup == nil {
		return nil, err
	}
	if backupFrozen == nil {
		backupFrozen = freezeDial(backup)
	}
	if !s.group.freshDialBackup(backupFrozen, primaryFrozen) {
		return nil, err
	}
	select {
	case fallbackDialSlots <- struct{}{}:
		defer func() { <-fallbackDialSlots }()
	default:
		return nil, err
	}
	if !budget.take() {
		return nil, err
	}
	if s.group.exitAffinity != nil && !s.group.liveExit(backupFrozen.Outbound) {
		return nil, context.Canceled
	}
	updateChainBeforeDial(backupFrozen)
	backupCtx := adapter.WithLogOutboundChain(nested, s.dialChain(ctx, backupFrozen))
	var backupPath *adapter.OpenBoxProxyPath
	if proxyPath != nil {
		backupCtx, backupPath = adapter.ForkOpenBoxProxyPath(backupCtx)
	}
	s.logger.DebugContext(backupCtx, "dial fallback: primary failed, trying ", backupFrozen.Tag())
	started = time.Now()
	if observe && nextDestination != destination {
		// The backup address can use a different IP family.
		target, observe = businessDestination(ctx, nextDestination)
	}
	next, nextErr := dialAttempt(backupCtx, remaining, backupFrozen, network, nextDestination)
	if nextErr == nil {
		s.logger.DebugContext(backupCtx, "dial fallback: backup connected")
		proxyPath.Record(backupPath.Hops())
		return connected(next, backupFrozen, businessOriginal, started, 0)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if urltest.IsLocalResourceError(nextErr) {
		return nil, errors.Join(err, nextErr)
	}
	if observe && remaining >= time.Second && businessDialFailure(nextErr) {
		s.business.record(target, backupFrozen.Outbound, time.Now(), 0)
	}
	if pin {
		s.group.exitAffinity.failedExit(exit, backupFrozen.Outbound)
	}
	s.group.confirmFailure(backupFrozen, network)
	s.logger.DebugContext(ctx, "dial fallback: attempts exhausted")
	return nil, errors.Join(err, nextErr)
}

// Affinity belongs to the live group, never a name. Each group is either
// entirely chained SOCKS members or never uses this fast path.
type exitKey struct {
	source                netip.Addr
	inbound, user, policy string
	dst                   M.Socksaddr
}
type exitLease struct {
	member           adapter.Outbound
	started, expires time.Time
}
type exitFailure struct {
	key exitKey
	tag string
}
type exitAffinity struct {
	mu     sync.Mutex
	leases map[exitKey]exitLease
	failed map[exitFailure]time.Time
}

const maxExitLeases = 256
const exitLeaseDuration = 5 * time.Minute

func (g *URLTestGroup) isChainedSOCKSGroup() bool {
	if len(g.outbounds) < 2 || g.bandwidthEnabled || g.business != nil || strings.HasPrefix(g.tag, "__fo:") {
		return false
	}
	for _, o := range g.outbounds {
		if o.Type() != C.TypeSOCKS || len(o.Dependencies()) == 0 {
			return false
		}
	}
	return true
}

func (g *URLTestGroup) exitKey(ctx context.Context, network string, dst M.Socksaddr) (exitKey, bool) {
	if g.exitAffinity == nil || N.NetworkName(network) != N.NetworkTCP ||
		!interrupt.IsExternalConnectionFromContext(ctx) || log.IsProxyTransport(ctx) {
		return exitKey{}, false
	}
	m := adapter.ContextFrom(ctx)
	if m == nil || !m.Source.Addr.IsValid() || m.Source.Addr.IsUnspecified() ||
		len(m.Inbound) > 255 || len(m.User) > 255 || len(m.RouteOutbound) > 255 {
		return exitKey{}, false
	}
	target, ok := businessDestination(ctx, dst)
	if !ok {
		return exitKey{}, false
	}
	return exitKey{m.Source.Addr.Unmap(), m.Inbound, m.User, m.RouteOutbound, target.address}, true
}

func (g *URLTestGroup) liveExit(o adapter.Outbound) bool {
	if (g.ctx != nil && g.ctx.Err() != nil) || !slices.Contains(g.outbounds, o) {
		return false
	}
	current, ok := g.outbound.Outbound(o.Tag())
	return ok && current == o
}

func (g *URLTestGroup) eligibleExit(o adapter.Outbound, now time.Time, window time.Duration) bool {
	if !g.liveExit(o) {
		return false
	}
	h := g.history.LoadProbeHistory(o.Tag(), g.ProbeLink())
	return h != nil && h.Delay > 0 && !now.Before(h.Time) && now.Sub(h.Time) <= window
}

func (g *URLTestGroup) leasedExit(k exitKey, now time.Time, window time.Duration) adapter.Outbound {
	a := g.exitAffinity
	a.mu.Lock()
	lease, ok := a.leases[k]
	a.mu.Unlock()
	if !ok {
		return nil
	}
	// Do not enter the outbound manager or probe storage under a lease lock.
	eligible := now.Before(lease.expires) && g.eligibleExit(lease.member, now, window)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.leases[k] != lease {
		return nil
	}
	if !eligible || !lease.started.After(a.failed[exitFailure{k, lease.member.Tag()}]) {
		delete(a.leases, k)
		return nil
	}
	return lease.member
}

func (a *exitAffinity) failedExit(k exitKey, member adapter.Outbound) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// One destination refusal cannot revoke a different client's lease.
	// Keep a bounded start barrier for late successes on this exact key.
	if a.failed == nil {
		a.failed = make(map[exitFailure]time.Time)
	}
	if len(a.failed) >= maxExitLeases {
		var oldest exitFailure
		var at time.Time
		for failure, stamp := range a.failed {
			if at.IsZero() || stamp.Before(at) {
				oldest, at = failure, stamp
			}
		}
		delete(a.failed, oldest)
	}
	a.failed[exitFailure{k.clone(), member.Tag()}] = time.Now()
	if a.leases[k].member == member {
		delete(a.leases, k)
	}
}

func (g *URLTestGroup) rememberExit(k exitKey, member adapter.Outbound, started time.Time, window time.Duration) {
	now := time.Now()
	if !g.eligibleExit(member, now, window) {
		return
	}
	a := g.exitAffinity
	a.mu.Lock()
	defer a.mu.Unlock()
	if !started.After(a.failed[exitFailure{k, member.Tag()}]) {
		return
	}
	if a.leases == nil {
		a.leases = make(map[exitKey]exitLease)
	}
	// First concurrent success wins. Repeated dials never renew a lease.
	if old, ok := a.leases[k]; ok && now.Before(old.expires) {
		return
	}
	if len(a.leases) >= maxExitLeases {
		var oldest exitKey
		var expiry time.Time
		for key, lease := range a.leases {
			if !now.Before(lease.expires) {
				delete(a.leases, key)
			} else if expiry.IsZero() || lease.expires.Before(expiry) {
				oldest, expiry = key, lease.expires
			}
		}
		if len(a.leases) >= maxExitLeases {
			delete(a.leases, oldest)
		}
	}
	a.leases[k.clone()] = exitLease{member, started, now.Add(exitLeaseDuration)}
}

func (k exitKey) clone() exitKey {
	k.dst.Fqdn = strings.Clone(k.dst.Fqdn)
	k.inbound, k.user, k.policy = strings.Clone(k.inbound), strings.Clone(k.user), strings.Clone(k.policy)
	return k
}
