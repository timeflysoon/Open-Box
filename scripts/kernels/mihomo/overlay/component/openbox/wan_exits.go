package openbox

import (
	"context"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/metacubex/mihomo/component/dialer"
)

func init() {
	dialer.SetWanExitResolver(func(ctx context.Context, tag string) (uint32, bool, bool) {
		target, ok := ResolveWanExit(ctx, tag)
		return target.Mark, target.IPv4Only, ok
	})
}

const (
	// ManagedWanMarkMin and ManagedWanMarkMax bound the Open-Box managed WAN
	// fwmark slot range (0x02000080 | slot, slot in 1..63).
	ManagedWanMarkMin uint32 = 0x02000081
	ManagedWanMarkMax uint32 = 0x020000BF
)

// WanExitTarget describes the active managed WAN fwmark and IPv4-only
// constraint applied to outbound dials for a specific proxy tag.
type WanExitTarget struct {
	Mark     uint32 `json:"mark"`
	IPv4Only bool   `json:"ipv4Only"`
}

// WanTransportResetter is implemented by proxy adapters that hold persistent
// pooled transports, QUIC sessions, or WireGuard sockets which must be
// evicted/rebound without permanently closing the adapter when a tag's WAN
// exit changes.
type WanTransportResetter interface {
	ResetOpenBoxTransport() bool
}

// ValidateManagedWanMark reports whether mark falls strictly inside the
// Open-Box managed WAN slot bitplane (0x02000081..0x020000BF).
func ValidateManagedWanMark(mark uint32) bool {
	return mark >= ManagedWanMarkMin && mark <= ManagedWanMarkMax
}

var (
	wanExitsMu  sync.Mutex
	wanExitsPtr atomic.Pointer[map[string]WanExitTarget]

	wanProbeOverridesMu  sync.Mutex
	wanProbeOverridesPtr atomic.Pointer[map[string]WanExitTarget]
)

// GetWanExit returns the authoritative runtime WAN exit target for tag.
// Readers are lock-free and entries persist across PUT /configs reloads.
func GetWanExit(tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	m := wanExitsPtr.Load()
	if m == nil {
		return WanExitTarget{}, false
	}
	target, ok := (*m)[tag]
	if !ok || target.Mark == 0 {
		return WanExitTarget{}, false
	}
	return target, true
}

// SnapshotWanExits returns a shallow copy of the current runtime WAN exit map.
func SnapshotWanExits() map[string]WanExitTarget {
	m := wanExitsPtr.Load()
	if m == nil || len(*m) == 0 {
		return map[string]WanExitTarget{}
	}
	out := make(map[string]WanExitTarget, len(*m))
	for k, v := range *m {
		out[k] = v
	}
	return out
}

// SwapWanExits atomically replaces the entire managed WAN exit map (full-replace
// snapshot semantics) and returns the sorted list of tags whose target was
// added, removed, or changed, along with the active entry count. Entries with
// Mark == 0 are treated as cleared overrides and omitted from the active map.
func SwapWanExits(next map[string]WanExitTarget) (changed []string, active int) {
	clean := make(map[string]WanExitTarget, len(next))
	for tag, target := range next {
		if tag == "" || target.Mark == 0 {
			continue
		}
		clean[tag] = target
	}

	wanExitsMu.Lock()
	oldPtr := wanExitsPtr.Load()
	var old map[string]WanExitTarget
	if oldPtr != nil {
		old = *oldPtr
	}

	changedSet := make(map[string]struct{})
	for tag, target := range clean {
		prev, existed := old[tag]
		if !existed || prev != target {
			changedSet[tag] = struct{}{}
		}
	}
	for tag := range old {
		if _, exists := clean[tag]; !exists {
			changedSet[tag] = struct{}{}
		}
	}

	wanExitsPtr.Store(&clean)
	wanExitsMu.Unlock()

	changed = make([]string, 0, len(changedSet))
	for tag := range changedSet {
		changed = append(changed, tag)
	}
	sort.Strings(changed)
	return changed, len(clean)
}

type wanProbeOverrideKey struct{}

type wanProbeOverride struct {
	tag    string
	target WanExitTarget
}

// WithWanProbeOverride attaches a context-scoped temporary WAN exit override
// for a single probe call on tag.
func WithWanProbeOverride(ctx context.Context, tag string, target WanExitTarget) context.Context {
	if target.Mark == 0 {
		return ctx
	}
	return context.WithValue(ctx, wanProbeOverrideKey{}, wanProbeOverride{
		tag:    tag,
		target: target,
	})
}

// GetWanProbeOverride returns the context-scoped probe override matching tag.
func GetWanProbeOverride(ctx context.Context, tag string) (WanExitTarget, bool) {
	if ctx == nil || tag == "" {
		return WanExitTarget{}, false
	}
	ov, ok := ctx.Value(wanProbeOverrideKey{}).(wanProbeOverride)
	if !ok || ov.target.Mark == 0 {
		return WanExitTarget{}, false
	}
	if ov.tag != "" && ov.tag != tag {
		return WanExitTarget{}, false
	}
	return ov.target, true
}

// SetTempWanProbeOverride sets a temporary per-tag probe override stored
// separately from the authoritative WAN exits map so background-context
// transports (e.g. WireGuard, Hysteria2, gRPC) pick up the candidate mark
// during a Step 4 probe without racing or clobbering concurrent PUT updates.
func SetTempWanProbeOverride(tag string, target WanExitTarget) {
	if tag == "" || target.Mark == 0 {
		return
	}
	wanProbeOverridesMu.Lock()
	defer wanProbeOverridesMu.Unlock()
	oldPtr := wanProbeOverridesPtr.Load()
	next := make(map[string]WanExitTarget, 1)
	if oldPtr != nil {
		next = make(map[string]WanExitTarget, len(*oldPtr)+1)
		for k, v := range *oldPtr {
			next[k] = v
		}
	}
	next[tag] = target
	wanProbeOverridesPtr.Store(&next)
}

// ClearTempWanProbeOverride removes the temporary per-tag probe override for tag.
func ClearTempWanProbeOverride(tag string) {
	if tag == "" {
		return
	}
	wanProbeOverridesMu.Lock()
	defer wanProbeOverridesMu.Unlock()
	oldPtr := wanProbeOverridesPtr.Load()
	if oldPtr == nil {
		return
	}
	if _, exists := (*oldPtr)[tag]; !exists {
		return
	}
	next := make(map[string]WanExitTarget, max(0, len(*oldPtr)-1))
	for k, v := range *oldPtr {
		if k != tag {
			next[k] = v
		}
	}
	wanProbeOverridesPtr.Store(&next)
}

// GetTempWanProbeOverride returns the active temporary per-tag probe override.
func GetTempWanProbeOverride(tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	m := wanProbeOverridesPtr.Load()
	if m == nil {
		return WanExitTarget{}, false
	}
	target, ok := (*m)[tag]
	if !ok || target.Mark == 0 {
		return WanExitTarget{}, false
	}
	return target, true
}

// ResolveWanExit resolves the effective WAN exit target for tag with
// precedence: context-scoped probe override -> temporary tag probe override ->
// authoritative runtime exit map.
func ResolveWanExit(ctx context.Context, tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	if target, ok := GetWanProbeOverride(ctx, tag); ok {
		return target, true
	}
	if target, ok := GetTempWanProbeOverride(tag); ok {
		return target, true
	}
	return GetWanExit(tag)
}

type tagProbeGate struct {
	sem  chan struct{}
	refs int
}

var (
	tagProbeGatesMu sync.Mutex
	tagProbeGates   = map[string]*tagProbeGate{}
)

// LockWanProbeTag acquires a per-tag exclusive lock for temporary candidate
// WAN probing, selecting on ctx.Done() while waiting.
func LockWanProbeTag(ctx context.Context, tag string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tagProbeGatesMu.Lock()
	gate := tagProbeGates[tag]
	if gate == nil {
		gate = &tagProbeGate{sem: make(chan struct{}, 1)}
		tagProbeGates[tag] = gate
	}
	gate.refs++
	tagProbeGatesMu.Unlock()

	releaseRef := func() {
		tagProbeGatesMu.Lock()
		gate.refs--
		if gate.refs == 0 && tagProbeGates[tag] == gate {
			delete(tagProbeGates, tag)
		}
		tagProbeGatesMu.Unlock()
	}

	select {
	case gate.sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-gate.sem
				releaseRef()
			})
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

// IsWanOfflineError reports whether err indicates an offline/unreachable WAN
// policy routing condition (such as ENETUNREACH from pref 899 unreachable).
func IsWanOfflineError(err error) bool {
	if err == nil {
		return false
	}
	if isPlatformWanOfflineErrno(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "no route to host") ||
		strings.Contains(msg, "network is down") ||
		strings.Contains(msg, "cannot assign requested address")
}
