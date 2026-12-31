package openbox

import (
	"context"
	"errors"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// WanExitPassMark matches sing-tun OpenBoxPassMark (bit 25) so managed WAN sockets bypass TUN.
	WanExitPassMark uint32 = 0x02000000
	// WanExitManagedFlag (bit 7) distinguishes Open-Box managed WAN slots from default 0x02000024.
	WanExitManagedFlag uint32 = 0x00000080
	// WanExitMinMark is slot 1 (0x02000081).
	WanExitMinMark uint32 = 0x02000081
	// WanExitMaxMark is slot 63 (0x020000BF).
	WanExitMaxMark uint32 = 0x020000BF
)

// ErrWanOffline is returned when dialing an address family unavailable on the selected WAN exit.
var ErrWanOffline = errors.New("network is unreachable")

// ErrWanProbeUnavailable avoids falling back to a shared live transport.
var ErrWanProbeUnavailable = errors.New("isolated WAN probe unavailable for this outbound")

// WanExitTarget describes the runtime routing mark and address-family constraint for an outbound tag.
type WanExitTarget struct {
	Mark     uint32 `json:"mark"`
	IPv4Only bool   `json:"ipv4Only"`
}

// ValidateManagedWanMark reports whether mark falls strictly within 0x02000081..0x020000BF.
func ValidateManagedWanMark(mark uint32) bool {
	return mark >= WanExitMinMark && mark <= WanExitMaxMark
}

var (
	wanExitsMu      sync.Mutex
	wanExitsTable   atomic.Pointer[map[string]WanExitTarget]
	wanOutboundMu   sync.RWMutex
	wanOutboundMeta = make(map[string]WanOutboundMeta)
)

// GetWanExit performs a lock-free lookup of the runtime WAN exit target for tag.
func GetWanExit(tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	table := wanExitsTable.Load()
	if table == nil {
		return WanExitTarget{}, false
	}
	target, ok := (*table)[tag]
	return target, ok
}

// SwapWanExits atomically replaces the runtime WAN exit map with a snapshot of next
// (entries with Mark == 0 are dropped) and returns the sorted list of tags that were
// added, modified, or removed.
func SwapWanExits(next map[string]WanExitTarget) (changed []string) {
	normalized := make(map[string]WanExitTarget, len(next))
	for tag, target := range next {
		if tag == "" || target.Mark == 0 {
			continue
		}
		normalized[tag] = target
	}

	wanExitsMu.Lock()
	prevPtr := wanExitsTable.Load()
	var prev map[string]WanExitTarget
	if prevPtr != nil {
		prev = *prevPtr
	}
	if len(normalized) == 0 {
		wanExitsTable.Store(nil)
	} else {
		wanExitsTable.Store(&normalized)
	}
	wanExitsMu.Unlock()

	for tag, nextTarget := range normalized {
		prevTarget, existed := prev[tag]
		if !existed || prevTarget != nextTarget {
			changed = append(changed, tag)
		}
	}
	for tag := range prev {
		if _, exists := normalized[tag]; !exists {
			changed = append(changed, tag)
		}
	}
	sort.Strings(changed)
	return changed
}

type wanProbeContextKey struct{}

type wanProbeContextOverride struct {
	tag    string
	target WanExitTarget
}

// WithWanProbeOverride attaches a scoped temporary WAN exit target for tag to ctx.
func WithWanProbeOverride(ctx context.Context, tag string, target WanExitTarget) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, wanProbeContextKey{}, wanProbeContextOverride{
		tag:    tag,
		target: target,
	})
}

// WanProbeOverrideFromContext returns any scoped temporary WAN exit override attached to ctx.
func WanProbeOverrideFromContext(ctx context.Context) (string, WanExitTarget, bool) {
	if ctx == nil {
		return "", WanExitTarget{}, false
	}
	v, ok := ctx.Value(wanProbeContextKey{}).(wanProbeContextOverride)
	if !ok || v.target.Mark == 0 {
		return "", WanExitTarget{}, false
	}
	return v.tag, v.target, true
}

// WanProbeOverrideForTag returns the context-scoped probe override if present and applicable to tag.
func WanProbeOverrideForTag(ctx context.Context, tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	overrideTag, target, ok := WanProbeOverrideFromContext(ctx)
	if !ok {
		return WanExitTarget{}, false
	}
	if overrideTag != "" && overrideTag != tag {
		return WanExitTarget{}, false
	}
	return target, true
}

// ResolveWanExit only consults an explicit request override or the live map.
func ResolveWanExit(ctx context.Context, tag string) (WanExitTarget, bool) {
	if tag == "" {
		return WanExitTarget{}, false
	}
	if target, ok := WanProbeOverrideForTag(ctx, tag); ok {
		return target, true
	}
	return GetWanExit(tag)
}

// WanExitBinding belongs to one dialer. Some multiplexed transports use a
// background context when opening a socket, so capture the candidate at
// construction. Live dialers always follow the latest committed map.
type WanExitBinding struct {
	tag       string
	candidate *atomic.Pointer[WanExitTarget]
}

func NewWanExitBinding(ctx context.Context, tag string) WanExitBinding {
	b := WanExitBinding{tag: tag}
	if candidate, ok := WanProbeOverrideForTag(ctx, tag); ok {
		b.candidate = new(atomic.Pointer[WanExitTarget])
		b.candidate.Store(&candidate)
	} else if ctx != nil {
		if trial, ok := ctx.Value(offlineWanTrialKey{}).(WanExitBinding); ok && trial.tag == tag {
			return trial
		}
	}
	return b
}

func (b WanExitBinding) Resolve() (WanExitTarget, bool) {
	if b.candidate != nil {
		if candidate := b.candidate.Load(); candidate != nil {
			return *candidate, true
		}
	}
	return GetWanExit(b.tag)
}

// OfflineWanTrial is owned by a single WireGuard endpoint. Its key must not
// be cloned. Only that endpoint's UDP bind can try another WAN, and only
// when the panel reports the corresponding physical interface is down.
type OfflineWanTrial struct {
	sync.Mutex
	target atomic.Pointer[WanExitTarget]
}

type offlineWanTrialKey struct{}

func (p *OfflineWanTrial) Context(ctx context.Context, tag string) context.Context {
	return context.WithValue(ctx, offlineWanTrialKey{}, WanExitBinding{tag: tag, candidate: &p.target})
}

func (p *OfflineWanTrial) Reset(rebind func() error) error {
	p.Lock()
	defer p.Unlock()
	p.target.Store(nil)
	return rebind()
}

func (p *OfflineWanTrial) Probe(tag string, offlineMark uint32, target WanExitTarget, rebind, test func() error) (err error) {
	p.Lock()
	active, ok := GetWanExit(tag)
	if !ok || !ValidateManagedWanMark(offlineMark) || active.Mark != offlineMark || offlineMark == target.Mark ||
		!ValidateManagedWanMark(target.Mark) || p.target.Load() != nil {
		p.Unlock()
		return ErrWanProbeUnavailable
	}
	p.target.Store(&target)
	err = rebind()
	p.Unlock()
	// Never hold the bind lock across network I/O. A concurrent PUT wins.
	defer func() {
		p.Lock()
		defer p.Unlock()
		if !p.target.CompareAndSwap(&target, nil) {
			err = context.Canceled
			return
		}
		if resetErr := rebind(); resetErr != nil {
			err = resetErr
		} else if now, ok := GetWanExit(tag); !ok || now != active {
			err = context.Canceled
		}
	}()
	if err != nil {
		return err
	}
	return test()
}

// WanOutboundMeta caches static outbound metadata collected at registration time so
// POST /openbox/wan-probe can classify detour, loopback, and private-IP nodes without
// protocol-specific reflection.
type WanOutboundMeta struct {
	HasDetour   bool
	LocalOrPriv bool
	ServerHosts []string
}

// SetWanOutboundMeta stores static outbound metadata for tag.
func SetWanOutboundMeta(tag string, meta WanOutboundMeta) {
	if tag == "" {
		return
	}
	wanOutboundMu.Lock()
	wanOutboundMeta[tag] = meta
	wanOutboundMu.Unlock()
}

// GetWanOutboundMeta retrieves cached outbound metadata for tag.
func GetWanOutboundMeta(tag string) (WanOutboundMeta, bool) {
	if tag == "" {
		return WanOutboundMeta{}, false
	}
	wanOutboundMu.RLock()
	meta, ok := wanOutboundMeta[tag]
	wanOutboundMu.RUnlock()
	return meta, ok
}

// DeleteWanOutboundMeta removes cached outbound metadata when an outbound/endpoint is removed.
func DeleteWanOutboundMeta(tag string) {
	if tag == "" {
		return
	}
	wanOutboundMu.Lock()
	delete(wanOutboundMeta, tag)
	wanOutboundMu.Unlock()
}

// IsLocalOrPrivateHost reports whether host is localhost or a literal loopback, unspecified,
// link-local, multicast, or private (RFC1918 / IPv6 ULA) IP address.
func IsLocalOrPrivateHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsPrivate()
}
