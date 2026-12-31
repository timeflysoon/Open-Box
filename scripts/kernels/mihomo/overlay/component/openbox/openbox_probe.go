package openbox

import (
	"context"
	"errors"
	"fmt"
	C "github.com/metacubex/mihomo/constant"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	BackgroundProbeTimeout = 5 * time.Second
	minFreshWindow         = 30 * time.Second
	maxDynamicFreshWindow  = 10 * time.Minute
	bgRankActive           = 0
	bgRankStandard         = 1
	bgRankBulk             = 2
	bgUrgentBurstLimit     = 4
	probeCacheLimit        = 8192
)

var defaultProbeTimeoutNs atomic.Int64

type freshWindowCacheEntry struct {
	epoch        uint64
	lookback     time.Duration
	activeCount  int
	observedWait time.Duration
	expiresAt    int64
}

var (
	freshWindowEpoch        atomic.Uint64
	freshWindowCache        atomic.Pointer[freshWindowCacheEntry]
	confirmedFailureCount   atomic.Int64
	confirmedFailureVersion atomic.Uint64
)

func invalidateFreshWindowCache() {
	freshWindowEpoch.Add(1)
}

func setEntryConfirmedLocked(entry *probeEntry, confirmed bool) {
	if entry == nil || entry.confirmed == confirmed {
		return
	}
	entry.confirmed = confirmed
	if confirmed {
		confirmedFailureCount.Add(1)
		confirmedFailureVersion.Add(1)
	} else {
		confirmedFailureCount.Add(-1)
	}
}

func removeEntryLocked(c ProbeCondition, e *probeEntry) {
	if e != nil {
		e.unlinkCache()
	}
	if e != nil && e.confirmed {
		e.confirmed = false
		confirmedFailureCount.Add(-1)
	}
	delete(state.entries, c)
}

// ConfirmedFailureVersion monotonically increments whenever a member newly
// enters confirmed-failure state or a node newly recovers while confirmed
// failures exist, allowing callers to skip polling scans during steady state.
func ConfirmedFailureVersion() uint64 {
	return confirmedFailureVersion.Load()
}

func init() {
	defaultProbeTimeoutNs.Store(int64(BackgroundProbeTimeout))
}

func DefaultProbeTimeout() time.Duration {
	if ns := defaultProbeTimeoutNs.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return BackgroundProbeTimeout
}

func SetDefaultProbeTimeout(d time.Duration) {
	if d >= time.Second && d <= 60*time.Second {
		defaultProbeTimeoutNs.Store(int64(d))
	}
}

type NodeScoreWeights struct {
	Latency  float64 `json:"latency"`
	Download float64 `json:"download"`
	Jitter   float64 `json:"jitter"`
}

func (w NodeScoreWeights) Valid() bool {
	return w.Latency >= 0 && w.Download >= 0 && w.Jitter >= 0 && math.Abs(w.Latency+w.Download+w.Jitter-100) < 1e-9
}

type ProbeCondition struct {
	Tag      string `json:"tag"`
	URL      string `json:"url"`
	Expected string `json:"expected"`
}
type ProbeResult struct {
	// StartedAt is the actual execution start after admission. Time remains
	// the completion time used for history, freshness and the external API.
	StartedAt time.Time
	Time      time.Time
	Delay     uint16
	Err       error
}
type probeEntry struct {
	condition    ProbeCondition
	queue        *probeCache
	older, newer *probeEntry
	automatic    bool
	identity     any
	result       ProbeResult
	quality      recentProbeQuality
	summary      ProbeQuality
	summaryAt    int64
	summaryUntil int64
	flight       *probeFlight
	lastGood     time.Time
	failedAt     time.Time
	confirmed    bool
}

// Only idle entries participate in eviction. Intrusive links avoid allocating
// another list node on each periodic refresh. All operations hold state.
type probeCache struct {
	oldest, newest *probeEntry
	size           int
}

func (e *probeEntry) unlinkCache() {
	q := e.queue
	if q == nil {
		return
	}
	if e.older == nil {
		q.oldest = e.newer
	} else {
		e.older.newer = e.newer
	}
	if e.newer == nil {
		q.newest = e.older
	} else {
		e.newer.older = e.older
	}
	e.older, e.newer, e.queue = nil, nil, nil
	q.size--
}

func cacheProbeLocked(c ProbeCondition, e *probeEntry, now time.Time) {
	q := &state.manual
	if e.automatic {
		q = &state.automatic
	}
	if q.newest == e {
		return
	}
	e.unlinkCache()
	e.condition, e.older, e.queue = c, q.newest, q
	if q.newest == nil {
		q.oldest = e
	} else {
		q.newest.newer = e
	}
	q.newest = e
	q.size++
	if state.manual.size+state.automatic.size <= probeCacheLimit {
		return
	}
	// Prefer evicting one-off interactive conditions over active automatic
	// groups. An obsolete group must not monopolize capacity forever.
	victim := state.manual.oldest
	if old := state.automatic.oldest; victim == nil || (old != nil && !old.result.Time.IsZero() && now.Sub(old.result.Time) > time.Hour) {
		victim = old
	}
	removeEntryLocked(victim.condition, victim)
	invalidateFreshWindowCache()
}

type probeFlight struct {
	waiter    *slotWaiter
	done      chan struct{}
	result    ProbeResult
	cancel    context.CancelFunc
	waiters   int
	started   bool
	startedAt time.Time
	priority  int
}

// ConfirmDelay controls the grace period before a second critical probe
// confirms that an in-use member has failed (matches sing-box ConfirmDelay).
var ConfirmDelay = 10 * time.Second

var state = struct {
	sync.Mutex
	entries    map[ProbeCondition]*probeEntry
	manual     probeCache
	automatic  probeCache
	configured map[string]C.Proxy
	revision   uint64
	instance   string
	running    int
	waiting    [3]int
	inspector  func(identity any, c ProbeCondition) (member bool, inUse bool)
}{entries: map[ProbeCondition]*probeEntry{}, instance: fmt.Sprint(time.Now().UnixNano())}
var Bandwidth = &BandwidthState{active: map[string]int{}, groups: map[string]map[string]int{}}

// SetGroupInspector installs a read-only callback (from tunnel) that reports
// whether a proxy belongs to any automatic Open-Box group and is actively used.
// Idle members of large automatic groups fail immediately without firing a
// burst of critical 10-second recheck probes.
func SetGroupInspector(fn func(identity any, c ProbeCondition) (member bool, inUse bool)) {
	state.Lock()
	state.inspector = fn
	state.Unlock()
}

func NewBandwidthState() *BandwidthState {
	return &BandwidthState{active: map[string]int{}, groups: map[string]map[string]int{}}
}

type slotWaiter struct {
	ready                      chan struct{}
	startAt                    time.Time
	enqueuedAt                 time.Time
	priority                   int
	bgRank                     int
	owner                      string
	stateless                  bool
	granted, cancelled, queued bool
}

type recentWaitTracker struct {
	bucketStart time.Time
	curMax      time.Duration
	prevMax     time.Duration
}

func (w *recentWaitTracker) record(now time.Time, wait time.Duration) bool {
	if wait <= 0 {
		return false
	}
	const window = 5 * time.Minute
	if w.bucketStart.IsZero() || now.Sub(w.bucketStart) >= 2*window {
		w.bucketStart = now
		w.prevMax = 0
		w.curMax = wait
		return true
	}
	if now.Sub(w.bucketStart) >= window {
		w.bucketStart = now
		w.prevMax = w.curMax
		w.curMax = wait
		return true
	}
	if wait > w.curMax {
		w.curMax = wait
		return true
	}
	return false
}

func (w *recentWaitTracker) max(now time.Time) time.Duration {
	const window = 5 * time.Minute
	if w.bucketStart.IsZero() || now.Sub(w.bucketStart) >= 2*window {
		return 0
	}
	if now.Sub(w.bucketStart) >= window {
		return w.curMax
	}
	return max(w.curMax, w.prevMax)
}

func (w *recentWaitTracker) reset() {
	*w = recentWaitTracker{}
}

// ProbeSpacing mirrors Open-Box sing-box's probe pacer (250ms between new probe starts)
// so large subscription sweeps do not burst connections and inflate latency under NAT limits.
var ProbeSpacing = 250 * time.Millisecond

var admission = struct {
	sync.Mutex
	active, background int
	next               time.Time
	queues             [3][]*slotWaiter
	lastBgOwner        [3]string
	bgUrgentBurst      int
	bgWait             recentWaitTracker
}{}

func popBackgroundLocked() *slotWaiter {
	q := admission.queues[2]
	n := 0
	for _, w := range q {
		if !w.cancelled && w.priority == 2 {
			q[n] = w
			n++
		}
	}
	clear(q[n:])
	q = q[:n]
	admission.queues[2] = q
	if len(q) == 0 {
		return nil
	}
	var hasRank [3]bool
	lowest, highest := 3, -1
	for _, w := range q {
		r := min(max(w.bgRank, bgRankActive), bgRankBulk)
		hasRank[r] = true
		if r < lowest {
			lowest = r
		}
		if r > highest {
			highest = r
		}
	}
	chosenRank := lowest
	if lowest < highest {
		if admission.bgUrgentBurst >= bgUrgentBurstLimit {
			for r := lowest + 1; r <= highest; r++ {
				if hasRank[r] {
					chosenRank = r
					break
				}
			}
			admission.bgUrgentBurst = 0
		} else {
			admission.bgUrgentBurst++
		}
	} else {
		admission.bgUrgentBurst = 0
	}
	owners := make([]string, 0, 4)
	for _, w := range q {
		if min(max(w.bgRank, bgRankActive), bgRankBulk) != chosenRank {
			continue
		}
		if !slices.Contains(owners, w.owner) {
			owners = append(owners, w.owner)
		}
	}
	owner := owners[0]
	lastOwner := admission.lastBgOwner[chosenRank]
	for i, name := range owners {
		if name == lastOwner {
			owner = owners[(i+1)%len(owners)]
			break
		}
	}
	for i, w := range q {
		if min(max(w.bgRank, bgRankActive), bgRankBulk) == chosenRank && w.owner == owner {
			admission.queues[2] = slices.Delete(q, i, i+1)
			admission.lastBgOwner[chosenRank] = owner
			return w
		}
	}
	return nil
}

func pump() {
	for admission.active < 4 {
		var next *slotWaiter
		for priority := 0; priority < 3; priority++ {
			if priority == 2 {
				if admission.background >= 3 {
					continue
				}
				next = popBackgroundLocked()
			} else {
				for len(admission.queues[priority]) > 0 {
					w := admission.queues[priority][0]
					admission.queues[priority][0] = nil
					admission.queues[priority] = admission.queues[priority][1:]
					if !w.cancelled && w.priority == priority {
						next = w
						break
					}
				}
			}
			if next != nil {
				break
			}
		}
		if next == nil {
			return
		}
		now := time.Now()
		startAt := admission.next
		if startAt.Before(now) {
			startAt = now
		}
		if ProbeSpacing > 0 {
			admission.next = startAt.Add(ProbeSpacing)
		} else {
			admission.next = now
		}
		next.startAt = startAt
		next.granted = true
		admission.active++
		if next.priority == 2 {
			admission.background++
		}
		close(next.ready)
	}
}

const (
	ProbePriorityCritical    = 0
	ProbePriorityInteractive = 1
	ProbePriorityBackground  = 2
)

// PaceStateless acquires a global probe admission slot obeying concurrency and
// start-spacing limits, runs fn, and releases the slot. It selects on ctx.Done()
// while waiting and never mutates state.entries, URLTest history, or Bandwidth
// caches.
func PaceStateless(ctx context.Context, priority int, fn func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if priority < ProbePriorityCritical {
		priority = ProbePriorityCritical
	} else if priority > ProbePriorityBackground {
		priority = ProbePriorityBackground
	}
	w := &slotWaiter{
		ready:     make(chan struct{}),
		priority:  priority,
		bgRank:    bgRankStandard,
		owner:     "openbox-wan-probe",
		stateless: true,
	}
	release, err := acquireWaiter(ctx, w)
	if err != nil {
		return err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(ctx)
}

func acquire(ctx context.Context, priority int) (func(), error) {
	return acquireWaiter(ctx, &slotWaiter{ready: make(chan struct{}), priority: priority, bgRank: bgRankStandard})
}
func promote(w *slotWaiter, priority int, owner string, bgRank int) {
	admission.Lock()
	defer admission.Unlock()
	if w.granted || w.cancelled {
		return
	}
	if priority < w.priority {
		w.priority = priority
		if w.queued {
			admission.queues[priority] = append(admission.queues[priority], w)
			pump()
		}
		return
	}
	if w.priority == 2 && priority == 2 && bgRank < w.bgRank {
		w.bgRank = bgRank
		if owner != "" {
			w.owner = owner
		}
	}
}
func acquireWaiter(ctx context.Context, w *slotWaiter) (func(), error) {
	admission.Lock()
	w.queued = true
	w.enqueuedAt = time.Now()
	admission.queues[w.priority] = append(admission.queues[w.priority], w)
	pump()
	admission.Unlock()
	release := func() {
		admission.Lock()
		admission.active--
		if w.priority == 2 {
			admission.background--
		}
		pump()
		admission.Unlock()
	}
	select {
	case <-w.ready:
		if d := time.Until(w.startAt); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				release()
				return nil, ctx.Err()
			}
		}
		if !w.stateless && w.priority == 2 && !w.enqueuedAt.IsZero() {
			now := time.Now()
			admission.Lock()
			changed := admission.bgWait.record(now, now.Sub(w.enqueuedAt))
			admission.Unlock()
			if changed {
				invalidateFreshWindowCache()
			}
		}
		return release, nil
	case <-ctx.Done():
		admission.Lock()
		w.cancelled = true
		granted := w.granted
		admission.Unlock()
		if granted {
			release()
		}
		return nil, ctx.Err()
	}
}

type probeKey struct{}
type ProbeOptions struct {
	Interval time.Duration
	Timeout  time.Duration
	Force    bool
	Since    int64
	// After is a per-failure recovery barrier. Even forced callers may
	// share evidence started strictly after this failure, never before.
	After       time.Time
	Priority    string
	Owner       string
	ActiveGroup bool
	Reused      *bool
}

func WithProbeOptions(ctx context.Context, o ProbeOptions) context.Context {
	return context.WithValue(ctx, probeKey{}, o)
}
func ProbeOptionsFromContext(ctx context.Context) ProbeOptions {
	o, _ := ctx.Value(probeKey{}).(ProbeOptions)
	return o
}
func Condition(tag, url, expected string) ProbeCondition {
	if expected == "*" {
		expected = ""
	}
	return ProbeCondition{tag, url, expected}
}

func Probe(ctx context.Context, identity any, c ProbeCondition, run func(context.Context) (uint16, error)) (uint16, error) {
	delay, err, reused := ProbeDetailed(ctx, identity, c, run)
	if o, ok := ctx.Value(probeKey{}).(ProbeOptions); ok && o.Reused != nil {
		*o.Reused = reused
	}
	return delay, err
}

func backgroundRank(identity any, c ProbeCondition, o ProbeOptions, hasPrevGood bool, inspector func(any, ProbeCondition) (bool, bool)) int {
	if Bandwidth.HasActive(c.Tag) {
		return bgRankActive
	}
	if inspector != nil {
		if _, inUse := inspector(identity, c); inUse {
			return bgRankActive
		}
	}
	now := time.Now()
	if Bandwidth.IsDownloadFailed(c.Tag, now, nil) {
		return bgRankBulk
	}
	hasBW := Bandwidth.HasFreshSample(c.Tag, now)
	shortInterval := o.Interval > 0 && o.Interval <= 2*time.Minute
	if o.ActiveGroup && (shortInterval || hasBW || hasPrevGood) {
		return bgRankActive
	}
	if shortInterval || hasBW || hasPrevGood {
		return bgRankStandard
	}
	return bgRankBulk
}

// BackgroundProbeOrder returns the relative sweep priority (0..4) for ordering
// members inside a background health-check batch so active, bandwidth-measured,
// and previously healthy nodes refresh ahead of cold, download-failed, or
// confirmed-failed nodes.
func BackgroundProbeOrder(identity any, c ProbeCondition, now time.Time) int {
	state.Lock()
	inspector := state.inspector
	e := state.entries[c]
	var prevResult ProbeResult
	var confirmedFail bool
	if e != nil && e.identity == identity {
		prevResult = e.result
		confirmedFail = e.confirmed && e.result.Err != nil && !errors.Is(e.result.Err, context.Canceled)
	}
	state.Unlock()

	if Bandwidth.HasActive(c.Tag) {
		return 0
	}
	if inspector != nil {
		if _, inUse := inspector(identity, c); inUse {
			return 0
		}
	}
	if !confirmedFail && Bandwidth.HasFreshSample(c.Tag, now) {
		return 1
	}
	if Bandwidth.IsDownloadFailed(c.Tag, now, nil) {
		return 4
	}
	if !prevResult.Time.IsZero() && prevResult.Err == nil && prevResult.Delay > 0 {
		return 2
	}
	if prevResult.Time.IsZero() {
		return 3
	}
	return 4
}

// ReconcileBackgroundQueue updates queued background probe ranks after a
// bandwidth snapshot arrives so measured nodes jump ahead of cold or
// download-failed nodes without nesting state and admission locks.
func ReconcileBackgroundQueue(now time.Time) {
	type queuedFlight struct {
		cond     ProbeCondition
		identity any
		waiter   *slotWaiter
	}
	state.Lock()
	inspector := state.inspector
	var items []queuedFlight
	for c, e := range state.entries {
		if e != nil && e.flight != nil && e.flight.waiter != nil && !e.flight.started {
			items = append(items, queuedFlight{cond: c, identity: e.identity, waiter: e.flight.waiter})
		}
	}
	state.Unlock()
	if len(items) == 0 {
		return
	}
	type rankUpdate struct {
		waiter *slotWaiter
		rank   int
	}
	var updates []rankUpdate
	for _, item := range items {
		if Bandwidth.HasActive(item.cond.Tag) {
			updates = append(updates, rankUpdate{waiter: item.waiter, rank: bgRankActive})
			continue
		}
		if inspector != nil {
			if _, inUse := inspector(item.identity, item.cond); inUse {
				updates = append(updates, rankUpdate{waiter: item.waiter, rank: bgRankActive})
				continue
			}
		}
		if Bandwidth.HasFreshSample(item.cond.Tag, now) {
			updates = append(updates, rankUpdate{waiter: item.waiter, rank: bgRankActive})
		} else if Bandwidth.IsDownloadFailed(item.cond.Tag, now, nil) {
			updates = append(updates, rankUpdate{waiter: item.waiter, rank: bgRankBulk})
		}
	}
	if len(updates) == 0 {
		return
	}
	admission.Lock()
	for _, u := range updates {
		if !u.waiter.granted && !u.waiter.cancelled && u.waiter.priority == 2 {
			u.waiter.bgRank = u.rank
		}
	}
	admission.Unlock()
}

func (r ProbeResult) reusable(o ProbeOptions) bool {
	if r.Time.IsZero() {
		return false
	}
	if !o.After.IsZero() {
		return r.StartedAt.After(o.After) && (o.Since <= 0 || r.Time.UnixMilli() > o.Since)
	}
	if o.Since > 0 && r.Time.UnixMilli() > o.Since {
		return true
	}
	if o.Force || o.Interval <= 0 {
		return false
	}
	now := time.Now()
	age, startAge := now.Sub(r.Time), now.Sub(r.StartedAt)
	return age >= 0 && age < o.Interval && (r.StartedAt.IsZero() || (startAge >= 0 && startAge < o.Interval))
}

func ProbeDetailed(ctx context.Context, identity any, c ProbeCondition, run func(context.Context) (uint16, error)) (uint16, error, bool) {
	return probeDetailed(ctx, identity, c, run, nil)
}

func probeDetailed(ctx context.Context, identity any, c ProbeCondition, run func(context.Context) (uint16, error), expected *probeEntry) (uint16, error, bool) {
	o := ProbeOptionsFromContext(ctx)
	priority := ProbePriorityBackground
	if o.Priority == "critical" {
		priority = ProbePriorityCritical
	} else if o.Priority == "interactive" {
		priority = ProbePriorityInteractive
	}
	owner := o.Owner
	if owner == "" {
		owner = c.URL
	}
	if !o.After.IsZero() && !time.Now().After(o.After) {
		timer := time.NewTimer(time.Until(o.After.Add(time.Nanosecond)))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return 0, ctx.Err(), false
		case <-timer.C:
		}
	}
	bgRank, ranked := bgRankStandard, priority != ProbePriorityBackground
	for {
		if err := ctx.Err(); err != nil {
			return 0, err, false
		}
		state.Lock()
		// An old group's delayed dial failure can initiate a brand-new probe
		// after Reset. Reject it before replacing or cancelling any live entry.
		// Dynamic provider members may be absent from the static config.
		if active := state.configured[c.Tag]; active != nil && active != identity {
			state.Unlock()
			return 0, context.Canceled, false
		}
		entry := state.entries[c]
		if expected != nil && entry != expected {
			// Reset or a same-name replacement retired the observed identity
			// while we waited. Never resurrect it with a delayed retry.
			state.Unlock()
			return 0, context.Canceled, false
		}
		if entry == nil || entry.identity != identity {
			if entry != nil && entry.flight != nil && !entry.flight.started {
				entry.flight.cancel()
			}
			if entry != nil {
				removeEntryLocked(c, entry)
			}
			entry = &probeEntry{identity: identity}
			state.entries[c] = entry
			invalidateFreshWindowCache()
		}
		expected = entry
		if priority != ProbePriorityInteractive {
			entry.automatic = true
		}
		if entry.result.reusable(o) {
			result := entry.result
			if entry.flight == nil {
				cacheProbeLocked(c, entry, time.Now())
			}
			state.Unlock()
			return result.Delay, result.Err, true
		}
		flight := entry.flight
		if flight != nil && ((flight.started && !o.After.IsZero() && !flight.startedAt.After(o.After)) ||
			(!flight.started && flight.waiters == 0)) {
			// An old execution may still serve its original callers. Wait for
			// it to retire and coalesce post-failure rechecks under the lock.
			// A queued execution with live waiters is safe to promote instead.
			state.Unlock()
			select {
			case <-ctx.Done():
				return 0, ctx.Err(), false
			case <-flight.done:
				continue
			}
		}
		if !ranked {
			inspector := state.inspector
			hasPrevGood := !entry.result.Time.IsZero() && entry.result.Err == nil && entry.result.Delay > 0
			if flight == nil {
				// The caller can cancel while the inspector runs outside the
				// lock. Keep this idle entry bounded even in that case.
				cacheProbeLocked(c, entry, time.Now())
			}
			state.Unlock()
			// The inspector can enter a group lock. Never call it under state.
			bgRank = backgroundRank(identity, c, o, hasPrevGood, inspector)
			ranked = true
			continue
		}
		shared := flight != nil
		if shared {
			flight.waiters++
			state.Unlock()
			promote(flight.waiter, priority, owner, bgRank)
		} else {
			flightCtx, flightCancel := context.WithCancel(context.Background())
			flight = &probeFlight{
				done:     make(chan struct{}),
				waiter:   &slotWaiter{ready: make(chan struct{}), priority: priority, bgRank: bgRank, owner: owner},
				cancel:   flightCancel,
				waiters:  1,
				priority: priority,
			}
			entry.unlinkCache()
			entry.flight = flight
			if entry.result.Time.IsZero() || time.Since(entry.result.Time) > maxDynamicFreshWindow {
				invalidateFreshWindowCache()
			}
			state.waiting[priority]++
			state.Unlock()
			go runProbeFlight(flightCtx, identity, c, entry, flight, o.Timeout, run)
		}
		select {
		case <-ctx.Done():
			state.Lock()
			flight.waiters--
			if flight.waiters == 0 && !flight.started {
				flight.cancel()
			}
			state.Unlock()
			return 0, ctx.Err(), false
		case <-flight.done:
			return flight.result.Delay, flight.result.Err, shared
		}
	}
}

func runProbeFlight(flightCtx context.Context, identity any, c ProbeCondition, entry *probeEntry, flight *probeFlight, timeout time.Duration, run func(context.Context) (uint16, error)) {
	defer flight.cancel()
	release, err := acquireWaiter(flightCtx, flight.waiter)
	acquired := err == nil
	state.Lock()
	state.waiting[flight.priority]--
	if acquired {
		if flightCtx.Err() != nil || state.entries[c] != entry {
			state.Unlock()
			release()
			acquired = false
			err = context.Canceled
			state.Lock()
		} else {
			flight.started = true
			// Anchor fixed-cadence reuse to actual probe execution start (after queue
			// admission), never enqueue time, so multi-group callers reuse a freshly
			// completed probe instead of re-enqueueing duplicates behind a long queue.
			flight.startedAt = time.Now()
			state.running++
		}
	}
	inspector := state.inspector
	state.Unlock()

	var delay uint16
	probeTimeout := timeout
	if probeTimeout <= 0 {
		probeTimeout = DefaultProbeTimeout()
	}
	if acquired {
		defer release()
		runCtx, cancel := context.WithTimeout(flightCtx, probeTimeout)
		delay, err = run(runCtx)
		cancel()
	}

	// Local socket pressure says nothing about the remote member. Return the
	// original error to callers without replacing its last health or quality.
	publish := acquired && !errors.Is(err, context.Canceled) && !IsLocalResourceError(err)
	var member, inUse bool
	if publish && (err != nil || delay == 0) && inspector != nil {
		member, inUse = inspector(identity, c)
	}

	confirmDelay := ConfirmDelay
	state.Lock()
	now := time.Now()
	current := state.entries[c] == entry
	r := ProbeResult{StartedAt: flight.startedAt, Time: now, Delay: delay, Err: err}
	if publish && current {
		wasGood := !entry.result.Time.IsZero() && entry.result.Err == nil && entry.result.Delay > 0
		wasActiveInWindow := !entry.result.Time.IsZero() && now.Sub(entry.result.Time) <= maxDynamicFreshWindow
		entry.quality.record(entry.result, r)
		entry.result = r
		entry.refreshSummary(now)
		if err == nil && delay > 0 {
			entry.lastGood = r.Time
			entry.failedAt = time.Time{}
			setEntryConfirmedLocked(entry, false)
			if !wasGood && confirmedFailureCount.Load() > 0 {
				confirmedFailureVersion.Add(1)
			}
		} else if member && !inUse {
			// Idle members of automatic groups fail immediately without queuing
			// critical 10-second confirmation bursts.
			if entry.failedAt.IsZero() {
				entry.failedAt = r.Time
			}
			setEntryConfirmedLocked(entry, true)
		} else {
			if entry.failedAt.IsZero() {
				entry.failedAt = r.Time
				go scheduleConfirmRecheck(identity, c, entry, r.Time, confirmDelay, timeout, run)
			} else if r.Time.Sub(entry.failedAt) >= confirmThreshold(confirmDelay) {
				setEntryConfirmedLocked(entry, true)
			}
		}
		if !wasActiveInWindow {
			invalidateFreshWindowCache()
		}
	}
	flight.result = r
	close(flight.done)
	if entry.flight == flight {
		entry.flight = nil
		if current {
			cacheProbeLocked(c, entry, now)
		}
	}
	if acquired {
		state.running--
	}
	state.Unlock()
}

func confirmThreshold(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	if delay >= 2*time.Second {
		return delay - time.Second
	}
	return delay * 9 / 10
}

func scheduleConfirmRecheck(identity any, c ProbeCondition, entry *probeEntry, failed time.Time, delay time.Duration, timeout time.Duration, run func(context.Context) (uint16, error)) {
	if delay > 0 {
		time.Sleep(delay)
	}
	threshold := confirmThreshold(delay)
	for attempt := 0; attempt < 2; attempt++ {
		state.Lock()
		valid := state.entries[c] == entry && entry.failedAt.Equal(failed) && !entry.confirmed
		state.Unlock()
		if !valid {
			return
		}
		recheckTimeout := timeout
		if recheckTimeout <= 0 {
			recheckTimeout = DefaultProbeTimeout()
		}
		since := failed.Add(threshold).UnixMilli()
		retry := WithProbeOptions(context.Background(), ProbeOptions{Force: true, Since: since, Priority: "critical", Timeout: recheckTimeout})
		_, err, _ := probeDetailed(retry, identity, c, run, entry)
		if IsLocalResourceError(err) {
			// Leave this suspicion for the next real sample. Even after a
			// canceled first retry, resource exhaustion cannot confirm it.
			return
		}
		state.Lock()
		stuck := state.entries[c] == entry && entry.failedAt.Equal(failed) && !entry.confirmed
		if stuck && attempt == 1 {
			// Never leave HoldCurrent stuck indefinitely if rechecks keep returning canceled.
			setEntryConfirmedLocked(entry, true)
		}
		state.Unlock()
		if !stuck || !errors.Is(err, context.Canceled) {
			return
		}
		time.Sleep(min(delay, 2*time.Second))
	}
}

// ResultFor scopes a health read to the exact proxy used for dialing.
func ResultFor(proxy C.Proxy, c ProbeCondition) ProbeResult {
	state.Lock()
	defer state.Unlock()
	if e := state.entries[c]; e != nil && e.identity == proxy {
		return e.result
	}
	return ProbeResult{}
}

func Result(c ProbeCondition) ProbeResult {
	state.Lock()
	defer state.Unlock()
	if e := state.entries[c]; e != nil {
		return e.result
	}
	return ProbeResult{}
}
func HoldCurrentFor(proxy C.Proxy, c ProbeCondition) bool {
	state.Lock()
	defer state.Unlock()
	e := state.entries[c]
	return e != nil && e.identity == proxy && !e.failedAt.IsZero() && !e.confirmed
}

func HoldCurrent(c ProbeCondition) bool {
	state.Lock()
	defer state.Unlock()
	e := state.entries[c]
	return e != nil && !e.failedAt.IsZero() && !e.confirmed
}

// A failed test is actionable only after the scheduled confirmation, and only
// for the same proxy instance and probe conditions that produced it.
func ConfirmedFailure(proxy C.Proxy, c ProbeCondition) time.Time {
	state.Lock()
	defer state.Unlock()
	if e := state.entries[c]; e != nil && e.identity == proxy && e.confirmed &&
		e.result.Err != nil && !errors.Is(e.result.Err, context.Canceled) {
		return e.failedAt
	}
	return time.Time{}
}

func ProbeHealthy(proxy C.Proxy, c ProbeCondition, now time.Time, maxAge time.Duration) bool {
	state.Lock()
	defer state.Unlock()
	if e := state.entries[c]; e != nil && e.identity == proxy {
		age := now.Sub(e.result.Time)
		return e.result.Err == nil && e.result.Delay > 0 && age >= 0 && age <= maxAge
	}
	return false
}

// CandidateProbeState holds a single-lock snapshot of a member's probe result
// and confirmed-failure state for group selection.
type CandidateProbeState struct {
	Result        ProbeResult
	ConfirmedFail bool
}

// SnapshotCandidates reads probe results and confirmed-failure flags for all
// candidate proxies under a single state lock acquisition.
func SnapshotCandidates(proxies []C.Proxy, url, expected string) []CandidateProbeState {
	return SnapshotCandidatesInto(nil, proxies, url, expected)
}

// SnapshotCandidatesInto reuses a caller-owned buffer. Every slot, including
// references in the unused tail, must be cleared when membership changes.
func SnapshotCandidatesInto(dst []CandidateProbeState, proxies []C.Proxy, url, expected string) []CandidateProbeState {
	if expected == "*" {
		expected = ""
	}
	if cap(dst) < len(proxies) {
		dst = make([]CandidateProbeState, len(proxies))
	} else {
		clear(dst[:cap(dst)])
		dst = dst[:len(proxies)]
	}
	state.Lock()
	for i, p := range proxies {
		if p == nil {
			continue
		}
		e := state.entries[ProbeCondition{Tag: p.Name(), URL: url, Expected: expected}]
		if e == nil || e.identity != p {
			continue
		}
		dst[i] = CandidateProbeState{
			Result: e.result,
			ConfirmedFail: e.confirmed && !e.failedAt.IsZero() &&
				e.result.Err != nil && !errors.Is(e.result.Err, context.Canceled),
		}
	}
	state.Unlock()
	return dst
}

// Summaries are immutable between observations and sample-window boundaries.
// Track the earliest change across all three series, including future samples
// that re-enter the window after a wall clock correction. Must hold state.
func (e *probeEntry) refreshSummary(now time.Time) {
	e.summary = e.quality.summarize(now)
	e.summaryAt = now.UnixMilli()
	e.summaryUntil = math.MaxInt64
	const window = int64(24 * time.Hour / time.Millisecond)
	for _, series := range []*[qualitySamples]qualitySample{&e.quality.delays, &e.quality.jitters, &e.quality.outcomes} {
		for _, sample := range series {
			if sample.at == 0 {
				continue
			}
			if sample.at > e.summaryAt {
				e.summaryUntil = min(e.summaryUntil, sample.at)
			} else if expires := sample.at + window; expires > e.summaryAt {
				e.summaryUntil = min(e.summaryUntil, expires)
			}
		}
	}
}

func (e *probeEntry) qualityAt(now time.Time) ProbeQuality {
	if ms := now.UnixMilli(); ms < e.summaryAt || ms >= e.summaryUntil {
		e.refreshSummary(now)
	}
	return e.summary
}

// SnapshotHealthyQualities reads precomputed summaries under one lock. Raw
// probe histories stay with the entry instead of being copied for every pick.
func SnapshotHealthyQualities(tags []string, url, expected string, now time.Time, window time.Duration) map[string]ProbeQuality {
	return snapshotQualities(nil, tags, nil, url, expected, now, window)
}

// SnapshotProxyQualities also rejects evidence from a replaced proxy.
func SnapshotProxyQualities(proxies []C.Proxy, url, expected string, now time.Time, window time.Duration) map[string]ProbeQuality {
	return SnapshotProxyQualitiesInto(nil, proxies, url, expected, now, window)
}

// SnapshotProxyQualitiesInto clears and fills a caller-owned scratch map.
// The caller must finish using the previous snapshot before reuse.
func SnapshotProxyQualitiesInto(dst map[string]ProbeQuality, proxies []C.Proxy, url, expected string, now time.Time, window time.Duration) map[string]ProbeQuality {
	return snapshotQualities(dst, nil, proxies, url, expected, now, window)
}

func snapshotQualities(probes map[string]ProbeQuality, tags []string, proxies []C.Proxy, url, expected string, now time.Time, window time.Duration) map[string]ProbeQuality {
	n := max(len(tags), len(proxies))
	if probes == nil {
		probes = make(map[string]ProbeQuality, n)
	} else {
		clear(probes)
	}
	if n == 0 {
		return probes
	}
	if expected == "*" {
		expected = ""
	}
	state.Lock()
	for i := range n {
		var tag string
		if proxies != nil {
			if proxies[i] == nil {
				continue
			}
			tag = proxies[i].Name()
		} else {
			tag = tags[i]
		}
		e := state.entries[ProbeCondition{Tag: tag, URL: url, Expected: expected}]
		if e == nil || (proxies != nil && e.identity != proxies[i]) {
			continue
		}
		r := e.result
		if r.Time.IsZero() || r.Err != nil || r.Delay == 0 {
			continue
		}
		if age := now.Sub(r.Time); age < 0 || age > window {
			continue
		}
		probe := e.qualityAt(now)
		if probe.Delay == 0 {
			probe.Delay = float64(r.Delay)
		}
		probes[tag] = probe
	}
	state.Unlock()
	return probes
}

// EffectiveFreshWindow returns the maximum age of a passing, zero-failure probe
// before a healthy member is treated as stale. It stays at max(2*interval, 30s)
// for normal pools and expands safely (capped at 10m) when the global probe
// queue serves many unique nodes so healthy head nodes are never falsely
// evicted while waiting their turn. Real probe or dial failures are never
// sheltered by this window.
func EffectiveFreshWindow(interval time.Duration, minMembers int) time.Duration {
	base := max(2*interval, minFreshWindow)
	now := time.Now()
	nowNs := now.UnixNano()
	lookback := max(base, maxDynamicFreshWindow)
	epoch := freshWindowEpoch.Load()
	if cached := freshWindowCache.Load(); cached != nil && cached.epoch == epoch && cached.lookback == lookback && nowNs < cached.expiresAt {
		return computeFreshWindow(interval, cached.activeCount, minMembers, 4, ProbeSpacing, DefaultProbeTimeout(), cached.observedWait)
	}
	activeCount := 0
	state.Lock()
	for _, e := range state.entries {
		if e.flight != nil || (!e.result.Time.IsZero() && now.Sub(e.result.Time) <= lookback) {
			activeCount++
		}
	}
	state.Unlock()
	admission.Lock()
	observedWait := admission.bgWait.max(now)
	admission.Unlock()
	if freshWindowEpoch.Load() == epoch {
		freshWindowCache.Store(&freshWindowCacheEntry{
			epoch:        epoch,
			lookback:     lookback,
			activeCount:  activeCount,
			observedWait: observedWait,
			expiresAt:    nowNs + int64(time.Second),
		})
	}
	return computeFreshWindow(interval, activeCount, minMembers, 4, ProbeSpacing, DefaultProbeTimeout(), observedWait)
}

func computeFreshWindow(interval time.Duration, activeCount, minMembers, limit int, spacing, probeTimeout, observedWait time.Duration) time.Duration {
	base := max(2*interval, minFreshWindow)
	count := max(activeCount, minMembers)
	if count <= 0 {
		return base
	}
	bgSlots := max(1, limit-1)
	if probeTimeout <= 0 {
		probeTimeout = BackgroundProbeTimeout
	}
	if spacing < 0 {
		spacing = 0
	}
	perNode := spacing + probeTimeout/time.Duration(4*bgSlots)
	estimatedCycle := time.Duration(count) * perNode
	if observedWait > estimatedCycle {
		estimatedCycle = observedWait
	}
	margin := interval
	if margin <= 0 {
		margin = minFreshWindow / 2
	}
	dynamic := estimatedCycle + margin
	if dynamic <= base {
		return base
	}
	capWindow := max(base, maxDynamicFreshWindow)
	return min(dynamic, capWindow)
}

func HasConfirmedFailures() bool {
	return confirmedFailureCount.Load() > 0
}
func Quality(c ProbeCondition, now time.Time) ProbeQuality {
	state.Lock()
	e := state.entries[c]
	if e == nil {
		state.Unlock()
		return ProbeQuality{}
	}
	q := e.qualityAt(now)
	state.Unlock()
	return q
}
func Snapshot(conditions []ProbeCondition) map[string]any {
	state.Lock()
	defer state.Unlock()
	rows := []map[string]any{}
	for _, c := range conditions {
		c = Condition(c.Tag, c.URL, c.Expected)
		row := map[string]any{"tag": c.Tag, "url": c.URL, "expected": c.Expected, "ok": nil, "at": 0, "pending": false}
		if e := state.entries[c]; e != nil {
			r := e.result
			row["pending"] = e.flight != nil
			if !r.Time.IsZero() {
				row["ok"] = r.Err == nil && r.Delay > 0
				row["at"] = r.Time.UnixMilli()
				row["delay"] = r.Delay
				if r.Err != nil {
					row["error"] = r.Err.Error()
				}
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"schema": 1, "instance": state.instance, "revision": state.revision, "results": rows}
}
func Queue() map[string]any {
	state.Lock()
	defer state.Unlock()
	return map[string]any{"limit": 4, "running": state.running, "critical": state.waiting[0], "interactive": state.waiting[1], "background": state.waiting[2]}
}

func (s *BandwidthState) Active(tag, group string) int {
	s.access.Lock()
	defer s.access.Unlock()
	return s.groups[group][tag]
}

func Reset(proxies map[string]C.Proxy) {
	// Keep only the current generation. The caller owns the input map and
	// may reuse it after installation. Reset(nil) drops all references.
	configured := maps.Clone(proxies)
	state.Lock()
	state.configured = configured
	var forgotten []string
	for c, e := range state.entries {
		if p, ok := configured[c.Tag]; !ok || p != e.identity {
			if e.flight != nil && !e.flight.started {
				e.flight.cancel()
			}
			removeEntryLocked(c, e)
			forgotten = append(forgotten, c.Tag)
		}
	}
	state.instance = fmt.Sprint(time.Now().UnixNano())
	state.revision = 0
	state.Unlock()
	admission.Lock()
	admission.bgWait.reset()
	admission.Unlock()
	invalidateFreshWindowCache()
	for _, tag := range forgotten {
		Bandwidth.Forget(tag)
	}
}
