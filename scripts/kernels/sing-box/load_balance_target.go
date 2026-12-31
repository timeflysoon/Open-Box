package group

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

// Only failures allocate entries. Under pressure, retain active faults and
// in-flight confirmations. A new suspicion must not displace a known fault.
const balanceTargetLimit = 256
const balanceTargetIdle = 2 * time.Minute

type balanceTargetKey struct {
	index       int
	destination M.Socksaddr
	endpoint    netip.Addr
	family      uint8
}
type balanceTargetHealth struct {
	dial                        M.Socksaddr
	state                       balanceHealthState
	failed, checked, used, next time.Time
	successes                   int
	downStreak                  int
	unverified                  int
	trialAfter                  time.Time
	trial                       *balanceTargetTrial
	checking                    *balanceTargetCheck
	businessTarget              *businessTarget
}
type balanceTargetTrial struct {
	key balanceTargetKey
}
type balanceTargetCheck struct {
	dial       M.Socksaddr
	key        balanceTargetKey
	entry      *balanceTargetHealth
	started    time.Time
	repeated   bool
	superseded bool
}
type balanceHealthJob struct {
	index  int
	target *balanceTargetCheck
}

func balanceTargetAddress(dst M.Socksaddr) M.Socksaddr {
	dst.Fqdn = strings.ToLower(strings.TrimSuffix(dst.Fqdn, "."))
	return dst
}

func (s *LoadBalance) recordTargetFailure(index int, dst M.Socksaddr, now time.Time, confirmed bool, dial ...M.Socksaddr) {
	s.recordTargetFailureWithBusiness(index, dst, now, confirmed, nil, dial...)
}

func (s *LoadBalance) recordTargetFailureWithBusiness(index int, dst M.Socksaddr, now time.Time, confirmed bool, business *businessTarget, dial ...M.Socksaddr) {
	if !dst.IsValid() {
		return
	}
	s.access.Lock()
	defer s.access.Unlock()
	if s.closed {
		return
	}
	key := balanceTargetKey{index: index, destination: balanceTargetAddress(dst)}
	if dst.IsDomain() && len(dial) > 0 && dial[0].IsIP() {
		key.endpoint = dial[0].Addr.Unmap()
	} else if business != nil {
		key.family = business.family
	}
	t := s.targets[key]
	if t == nil {
		if len(s.targets) >= balanceTargetLimit && !s.evictIdleTargetLocked(now, confirmed) {
			return
		}
		if s.targets == nil {
			s.targets = make(map[balanceTargetKey]*balanceTargetHealth)
		}
		t = &balanceTargetHealth{state: balanceUnknown}
		s.targets[key] = t
	}
	if business != nil {
		key := *business
		t.businessTarget = &key
	}
	// A no-first-response watchdog is only a suspicion. It cannot turn a normal
	// idle/server-first application into a fault without a failed target probe.
	if confirmed || t.state == balanceRecovering {
		t.state, t.successes = balanceDown, 0
	}
	t.successes = 0
	// Neither a late reply nor an inconclusive check before this fault can
	// readmit the member. Preserve the rate limit across failed real dials.
	t.trial, t.unverified = nil, 0
	t.dial = dst
	if len(dial) > 0 {
		t.dial = dial[0]
	}
	if check := t.checking; check != nil {
		// Repeated stream faults can outpace a probe. Keep its negative
		// evidence only for the same continuously suspected endpoint.
		if t.state != balanceUnknown || check.dial != t.dial {
			check.superseded = true
		} else {
			check.repeated = true
		}
	}
	t.failed, t.used = maxTime(t.failed, now), now
	if t.next.IsZero() || t.next.Before(now) {
		t.next = now
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Once inactive, targets stop receiving probes. At capacity prefer retiring
// suspicions, then the least recently used dormant fault. No eviction occurs
// merely due to age or while a check still references an entry.
func (s *LoadBalance) evictIdleTargetLocked(now time.Time, confirmed bool) bool {
	var victim balanceTargetKey
	var oldest *balanceTargetHealth
	for key, entry := range s.targets {
		if entry.checking != nil || now.Sub(entry.used) <= balanceTargetIdle {
			continue
		}
		if entry.state == balanceUnknown {
			delete(s.targets, key)
			return true
		}
		if confirmed && (oldest == nil || entry.used.Before(oldest.used)) {
			victim, oldest = key, entry
		}
	}
	if oldest == nil {
		return false
	}
	delete(s.targets, victim)
	return true
}

// Called with access held, from the same selection/reservation transaction.
func (s *LoadBalance) targetExcludedLocked(index int, dst M.Socksaddr, now time.Time) bool {
	return s.targetExcludedBusinessLocked(index, dst, now, nil)
}

func (s *LoadBalance) targetForSelectionLocked(index int, dst M.Socksaddr, business *balanceBusinessSelection) (balanceTargetKey, *balanceTargetHealth) {
	key := balanceTargetKey{index: index, destination: balanceTargetAddress(dst)}
	if business != nil {
		key.endpoint = business.endpoint
		if business.observe && !key.endpoint.IsValid() {
			key.family = business.target.family
		}
	}
	t := s.targets[key]
	if t == nil && key.family != 0 {
		key.family = 0
		t = s.targets[key]
	}
	return key, t
}

func (s *LoadBalance) targetExcludedBusinessLocked(index int, dst M.Socksaddr, now time.Time, business *balanceBusinessSelection) bool {
	if len(s.targets) == 0 {
		return false
	}
	_, t := s.targetForSelectionLocked(index, dst, business)
	if t == nil {
		return false
	}
	if now.Sub(t.used) > balanceTargetIdle {
		t.next = now
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	t.used = now
	// Only a real first TCP attempt may use this exception. In particular,
	// a trial is never proof of replacement when retiring live connections.
	if business != nil && business.choose && t.unverified > 0 && !now.Before(t.trialAfter) {
		return false
	}
	return t.state == balanceDown || t.state == balanceRecovering
}

// Called under access after the normal or scored picker commits its winner.
// Candidate scans must not consume trial slots, and parallel reservations
// must not both claim the same member and endpoint.
func (s *LoadBalance) claimTargetTrialLocked(index int, business *balanceBusinessSelection, destination []M.Socksaddr) {
	if business == nil || !business.choose || len(destination) == 0 || len(s.targets) == 0 {
		return
	}
	key, t := s.targetForSelectionLocked(index, destination[0], business)
	if t == nil || t.unverified == 0 || t.state == balanceUnknown {
		return
	}
	t.trialAfter = time.Now().Add(max(30*time.Second, s.targetCheckInterval(t)))
	t.trial = &balanceTargetTrial{key: key}
	business.trial = t.trial
}

func (s *LoadBalance) targetTrialResponded(trial *balanceTargetTrial) {
	s.access.Lock()
	defer s.access.Unlock()
	t := s.targets[trial.key]
	if t == nil || t.trial != trial || s.closed {
		return
	}
	// A real reply proves transport reachability only. The client's TLS
	// stack still performs its own certificate and application checks.
	if s.business != nil && t.businessTarget != nil {
		s.business.recovered(*t.businessTarget, s.members[trial.key.index].outbound)
	}
	delete(s.targets, trial.key)
}

func (s *LoadBalance) reserveTargetCheck(now time.Time) (*balanceTargetCheck, time.Duration) {
	s.access.Lock()
	defer s.access.Unlock()
	wait := 24 * time.Hour
	if s.closed {
		return nil, wait
	}
	var key balanceTargetKey
	var chosen *balanceTargetHealth
	for k, t := range s.targets {
		if t.checking != nil || now.Sub(t.used) > balanceTargetIdle {
			continue
		}
		if t.next.After(now) {
			wait = min(wait, t.next.Sub(now))
			continue
		}
		if chosen == nil || t.next.Before(chosen.next) {
			key, chosen = k, t
		}
	}
	if chosen == nil {
		return nil, wait
	}
	chosen.checking = &balanceTargetCheck{key: key, dial: chosen.dial, entry: chosen, started: now}
	return chosen.checking, 0
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Both sorts of checks share four workers and the kernel-wide probe pacer.
// Alternate the queues so a large fault set cannot starve ordinary health.
func (s *LoadBalance) reserveHealthJob(now time.Time) (*balanceHealthJob, time.Duration) {
	s.targetTurn = !s.targetTurn // scheduler goroutine owns this flag
	wait := 24 * time.Hour
	for pass := 0; pass < 2; pass++ {
		if (pass == 0) == s.targetTurn {
			check, delay := s.reserveTargetCheck(now)
			wait = min(wait, delay)
			if check != nil {
				return &balanceHealthJob{target: check}, 0
			}
		} else {
			index, delay := s.reserveCheck(now)
			wait = min(wait, delay)
			if index >= 0 {
				return &balanceHealthJob{index: index}, 0
			}
		}
	}
	return nil, wait
}

func (s *LoadBalance) checkTarget(ctx context.Context, check *balanceTargetCheck) {
	result := urltest.ProbeResult{Err: context.Canceled}
	member := s.members[check.key.index].outbound
	if s.history != nil && ctx.Err() == nil {
		// A distinct pacing owner and no shared history keep this result private.
		key := "openbox-lb-target:" + check.key.destination.String()
		result = s.history.ProbeTransient(ctx, key, func(probeCtx context.Context) (uint16, error) {
			if s.manager != nil {
				if current, ok := s.manager.Outbound(member.Tag()); !ok || current != member {
					return 0, context.Canceled
				}
			}
			probeCtx, cancel := context.WithTimeout(probeCtx, s.probeTimeout())
			defer cancel()
			delay, err := balanceProbeTarget(probeCtx, member, check.key.destination, check.dial)
			if s.manager != nil {
				if current, ok := s.manager.Outbound(member.Tag()); !ok || current != member {
					return 0, context.Canceled
				}
			}
			return delay, err
		})
	}
	if ctx.Err() != nil {
		result = urltest.ProbeResult{Err: context.Canceled}
	}
	s.finishTargetCheck(check, result, time.Now())
}

func balanceApplicationDestination(ctx context.Context, dst M.Socksaddr) M.Socksaddr {
	if log.IsProxyTransport(ctx) || dst.IsFqdn() {
		return dst
	}
	if m := adapter.ContextFrom(ctx); m != nil {
		if m.Destination.IsFqdn() && m.Destination.Port == dst.Port {
			return m.Destination
		}
		if m.Domain != "" {
			return M.Socksaddr{Fqdn: m.Domain, Port: dst.Port}
		}
	}
	return dst
}

type balancePinnedDialer struct {
	adapter.Outbound
	destination M.Socksaddr
}

func (d balancePinnedDialer) DialContext(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
	return d.Outbound.DialContext(ctx, network, d.destination)
}
func (d balancePinnedDialer) Upstream() any { return d.Outbound }

var balanceTargetExpectedStatus, _ = urltest.ParseExpectedStatus("100-501/505-599")

func balanceProbeTarget(ctx context.Context, member adapter.Outbound, dst M.Socksaddr, dial ...M.Socksaddr) (uint16, error) {
	if len(dial) > 0 && dial[0] != dst {
		member = balancePinnedDialer{Outbound: member, destination: dial[0]}
	}
	if dst.Port == 80 || dst.Port == 443 {
		scheme := "http"
		if dst.Port == 443 {
			scheme = "https"
		}
		// HEAD / without cookies/auth, no redirects or response body. Application
		// denials like 403/404 still prove reachability, while 502/503/504 gateway
		// failures from a broken proxy/egress must not clear a fault.
		return urltest.URLTestExpected(ctx, scheme+"://"+dst.String()+"/", balanceTargetExpectedStatus, member)
	}
	// For an opaque TCP service only the proxy/transport handshake is knowable.
	start := time.Now()
	c, err := member.DialContext(ctx, N.NetworkTCP, dst)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if N.NeedHandshakeForWrite(c) {
		_, err = c.Write(nil)
	}
	return uint16(max(1, time.Since(start)/time.Millisecond)), err
}

func (s *LoadBalance) targetCheckInterval(t *balanceTargetHealth) time.Duration {
	base := s.recoveryInterval()
	if t == nil {
		return base
	}
	streak := t.unverified
	if t.state == balanceDown {
		streak = max(streak, t.downStreak)
	}
	if streak < 2 {
		return base
	}
	capInterval := max(s.interval, 60*time.Second)
	if capInterval < base {
		capInterval = base
	}
	shift := min(streak-1, 6)
	backoff := base * (time.Duration(1) << shift)
	return min(capInterval, backoff)
}

func (s *LoadBalance) finishTargetCheck(check *balanceTargetCheck, result urltest.ProbeResult, now time.Time) {
	if check == nil {
		return
	}
	s.access.Lock()
	defer s.access.Unlock()
	t := s.targets[check.key]
	if t == nil || t != check.entry || t.checking != check {
		return
	}
	t.checking = nil
	if s.closed {
		return
	}
	// A pass cannot clear a newer fault. A failure must have completed
	// after the latest fault, even if it waited for the lock afterwards.
	fresh := !check.superseded && (!check.repeated || result.Err != nil) &&
		result.Time.After(check.started) && result.Time.After(t.checked) &&
		result.Time.After(t.failed) && !result.Time.After(now)
	if fresh && !errors.Is(result.Err, context.Canceled) && !urltest.IsLocalResourceError(result.Err) {
		t.checked = result.Time
		var cert *tls.CertificateVerificationError
		if errors.As(result.Err, &cert) {
			// The client may use a private CA or know an SNI unavailable to
			// the checker. This is neither a successful probe nor a TCP fault.
			t.unverified++
			if t.unverified == 1 {
				t.trialAfter = maxTime(t.trialAfter, now.Add(s.recoveryInterval()))
			}
		} else if result.Err == nil && result.Delay > 0 {
			t.unverified, t.trialAfter, t.trial = 0, time.Time{}, nil
			t.downStreak = 0
			t.successes++
			if t.state == balanceUnknown {
				delete(s.targets, check.key)
				return
			}
			if t.successes >= balanceRise {
				if s.business != nil && t.businessTarget != nil {
					s.business.recovered(*t.businessTarget, s.members[check.key.index].outbound)
				}
				delete(s.targets, check.key)
				return
			}
			t.state = balanceRecovering
		} else {
			t.unverified, t.trial = 0, nil
			t.state, t.successes = balanceDown, 0
			t.downStreak++
		}
	}
	t.next = now.Add(s.targetCheckInterval(t))
}

type balanceConn struct {
	net.Conn
	once               sync.Once
	release            func()
	ctx                context.Context
	group              *LoadBalance
	member             adapter.Outbound
	memberIndex        int
	destination        M.Socksaddr
	dialDestination    M.Socksaddr
	businessTarget     *businessTarget
	trial              *balanceTargetTrial
	downloadKey        balanceDownloadKey
	tcp                bool
	closed             atomic.Bool
	fault              sync.Once
	watch              sync.Mutex
	written, responded atomic.Bool
	timer              *time.Timer
}

func (c *balanceConn) Close() error {
	c.closed.Store(true)
	c.watch.Lock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.watch.Unlock()
	c.once.Do(c.release)
	return c.Conn.Close()
}
func (c *balanceConn) Upstream() any           { return c.Conn }
func (c *balanceConn) ReaderReplaceable() bool { return !c.tcp || c.responded.Load() }
func (c *balanceConn) WriterReplaceable() bool { return !c.tcp || c.written.Load() }

// The copy engine refreshes its unwrapped reader/writer after these initial
// observations. Bulk data then uses the original syscall/read-waiter path,
// including any native counters registered for this copy.
func (c *balanceConn) NeedHandshakeForRead() bool {
	return c.tcp && !c.responded.Load() || N.NeedHandshakeForRead(c.Conn)
}
func (c *balanceConn) NeedHandshakeForWrite() bool {
	return c.tcp && !c.written.Load() || N.NeedHandshakeForWrite(c.Conn)
}
func (c *balanceConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.countRead(int64(n))
	if errors.Is(err, io.EOF) {
		c.ReportCopyResult(true, int64(n), err)
	}
	c.ReportOutboundHandshakeFailure(err)
	return n, err
}
func (c *balanceConn) Write(p []byte) (int, error) {
	// Advertising the initial observation must not add a zero-byte write or
	// handshake to transports which did not need one before this wrapper.
	if c.tcp && len(p) == 0 && !N.NeedHandshakeForWrite(c.Conn) {
		return 0, nil
	}
	n, err := c.Conn.Write(p)
	c.countWrite(int64(n))
	c.ReportOutboundHandshakeFailure(err)
	return n, err
}
func (c *balanceConn) countRead(n int64) {
	if n <= 0 || !c.tcp || c.responded.Load() {
		return
	}
	if c.responded.Swap(true) {
		return
	}
	c.watch.Lock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.watch.Unlock()
	if c.trial != nil && !c.closed.Load() && c.ctx.Err() == nil {
		c.group.targetTrialResponded(c.trial)
	}
}

// One observer per eligible downstream copy. The copy goroutine owns the
// counters and reports the result before cleanup. Wrapping the outer source
// preserves other counters and the initial balanceConn handshake observation.
func (c *balanceConn) TrackDownload(source net.Conn) net.Conn {
	if !c.tcp || !c.downloadKey.destination.IsValid() {
		return source
	}
	return &balanceDownloadReader{Conn: source, owner: c}
}

type balanceDownloadReader struct {
	net.Conn
	owner       *balanceConn
	first, last time.Time
	bytes       int64
	ignored     bool
}

func (r *balanceDownloadReader) Upstream() any { return r.Conn }

// The native counter survives handshake unwraps, read-waiters and splice.
func (r *balanceDownloadReader) UnwrapReader() (io.Reader, []N.CountFunc) {
	return r.Conn, []N.CountFunc{r.progress}
}

func (r *balanceDownloadReader) progress(n int64) {
	if r.ignored || n <= 0 {
		return
	}
	const step = 64 << 10
	before := r.bytes
	r.bytes += n
	if before > 0 && before/step == r.bytes/step {
		return
	}
	now := time.Now()
	if before == 0 {
		r.first = now
	} else if now.Sub(r.last) > 2*time.Second || now.Sub(r.first) > 30*time.Second {
		// Separated bursts and long-lived streams have unknown idle time.
		r.ignored = true
		return
	}
	r.last = now
}

func (r *balanceDownloadReader) ReportDownload(n int64) {
	c := r.owner
	if r.ignored || n < 512<<10 || r.bytes != n || c.closed.Load() || c.ctx.Err() != nil {
		return
	}
	r.ignored = true
	// The last observed data, not FIN, ends the sample and starts its TTL.
	// Including any sub-step remainder in n errs toward faster estimates.
	if elapsed := r.last.Sub(r.first); elapsed > 0 && time.Since(r.last) < balanceDownloadTTL {
		c.group.recordDownload(c.downloadKey, c.member, n, elapsed, r.last)
	}
}

func (c *balanceConn) countWrite(n int64) {
	if n <= 0 || !c.tcp || c.written.Load() {
		return
	}
	c.watch.Lock()
	defer c.watch.Unlock()
	if c.written.Load() {
		return
	}
	c.written.Store(true)
	if c.responded.Load() || c.closed.Load() || c.destination.Port != 80 && c.destination.Port != 443 {
		return
	}
	c.timer = time.AfterFunc(c.group.timeout, func() {
		c.watch.Lock()
		suspect := !c.responded.Load() && !c.closed.Load()
		c.watch.Unlock()
		if suspect && c.ctx.Err() == nil {
			c.recordFault(false)
		}
	})
}
func (c *balanceConn) recordFault(confirmed bool) {
	if c.group == nil || !c.tcp || c.closed.Load() || c.ctx.Err() != nil {
		return
	}
	c.fault.Do(func() { c.recordTarget(confirmed) })
}
func (c *balanceConn) recordTarget(confirmed bool) {
	// Membership is immutable after Start. Do not range by value: that would
	// copy active counters concurrently with other reservations/releases.
	i := c.memberIndex
	if i < 0 || i >= len(c.group.members) || c.group.members[i].outbound != c.member {
		return
	}
	target := c.businessTarget
	if c.destination.IsDomain() && c.dialDestination.IsIP() {
		// A pinned endpoint's recovery does not prove that other addresses
		// of this business destination are reachable.
		target = nil
	}
	c.group.recordTargetFailureWithBusiness(i, c.destination, time.Now(), confirmed, target, c.dialDestination)
}

// The router calls this before closing either half. Typed net.OpError identifies
// the failing side, so a client reset does not poison the destination's node.
func (c *balanceConn) ReportCopyResult(download bool, n int64, err error) {
	// A peer closing HTTP(S) without any response after a request is worth a
	// bounded verification. Plain EOF on an idle/finished connection is not.
	if download && n == 0 && (err == nil || errors.Is(err, io.EOF)) && c.written.Load() && !c.responded.Load() {
		c.recordFault(false)
		return
	}
	if !balanceMeaningfulStreamError(err) {
		return
	}
	var op *net.OpError
	if errors.As(err, &op) {
		if download && op.Op == "read" || !download && op.Op == "write" {
			// A peer may reset an idle or completed connection intentionally.
			// Verify this destination before excluding it, rather than guessing
			// the encrypted application's success/failure from a TCP reset.
			c.recordFault(false)
		}
		return
	}
	// Protocol errors may be untyped. Confirm against the target before exclusion.
	c.recordFault(false)
}

func balanceMeaningfulStreamError(err error) bool {
	return err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// Here the failing I/O is known to belong to the outbound: deferred proxy
// handshakes may fail with a read error inside Write, before copying begins.
func (c *balanceConn) ReportOutboundHandshakeFailure(err error) {
	if balanceMeaningfulStreamError(err) {
		c.recordFault(false)
	}
}
