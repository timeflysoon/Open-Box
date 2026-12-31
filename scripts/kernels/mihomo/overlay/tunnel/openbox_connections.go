package tunnel

import (
	"slices"
	"time"

	OB "github.com/metacubex/mihomo/component/openbox"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

func init() {
	OB.SetGroupInspector(inspectOpenBoxGroupUsage)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var lastVersion uint64
		for range ticker.C {
			lastVersion = pollOpenBoxAutomaticConnections(lastVersion)
		}
	}()
}

func pollOpenBoxAutomaticConnections(lastVersion uint64) uint64 {
	version := OB.ConfirmedFailureVersion()
	if version == lastVersion {
		return lastVersion
	}
	if Status() != Running {
		return lastVersion
	}
	if OB.HasConfirmedFailures() {
		closeOpenBoxAutomaticConnections()
	}
	return version
}

func inspectOpenBoxGroupUsage(identity any, c OB.ProbeCondition) (member bool, inUse bool) {
	proxy, ok := identity.(C.Proxy)
	if !ok || proxy == nil {
		return false, false
	}
	configMux.RLock()
	active := proxies
	configMux.RUnlock()
	for _, p := range active {
		if inspector, ok := p.Adapter().(interface {
			InspectMemberUsage(C.Proxy, OB.ProbeCondition) (bool, bool)
		}); ok {
			isMember, isUsed := inspector.InspectMemberUsage(proxy, c)
			if isMember {
				member = true
				if isUsed {
					return true, true
				}
			}
		}
	}
	return member, false
}

type automaticRecoveryGroup interface {
	FailedConnection(string, bool, time.Time) (C.Proxy, C.Proxy, OB.ProbeCondition, time.Duration)
	ReplacementReady(C.Proxy, bool, time.Time) bool
}

type openBoxRecovery struct {
	group               automaticRecoveryGroup
	udp                 bool
	failed, replacement C.Proxy
	condition           OB.ProbeCondition
	maxAge              time.Duration
}

func (r openBoxRecovery) ready(now time.Time) bool {
	return r.failed != nil && r.replacement != nil &&
		(r.group == nil || r.group.ReplacementReady(r.replacement, r.udp, now)) &&
		!OB.ConfirmedFailure(r.failed, r.condition).IsZero() &&
		OB.ProbeHealthy(r.replacement, OB.Condition(r.replacement.Name(), r.condition.URL, r.condition.Expected), now, r.maxAge)
}

func resolveFailoverLeaf(active map[string]C.Proxy, target C.Proxy) C.Proxy {
	current := target
	for range 16 {
		if current == nil {
			return nil
		}
		nextGroup, nested := current.Adapter().(interface{ Now() string })
		if !nested {
			return current
		}
		nextName := nextGroup.Now()
		if nextName == "" || nextName == current.Name() {
			return current
		}
		current = active[nextName]
	}
	return current
}

func closeOpenBoxAutomaticConnections() {
	// Proxy maps are replaced wholesale; take a synchronized snapshot of the
	// map reference. Old groups cannot prove health against new proxy identities.
	configMux.RLock()
	active := proxies
	configMux.RUnlock()
	if Status() != Running {
		return
	}
	type key struct {
		group, leaf string
		udp         bool
	}
	checked := map[key]openBoxRecovery{}
	closed := 0
	statistic.DefaultManager.Range(func(conn statistic.Tracker) bool {
		info := conn.Info()
		if len(info.Chain) < 2 || info.Metadata == nil {
			return true
		}
		leaf, udp := info.Chain[0], info.Metadata.NetWork == C.UDP
		// Only use a group whose immediate outbound was the failed leaf.
		group := info.Chain[1]
		k := key{group, leaf, udp}
		recovery, ok := checked[k]
		if !ok {
			if p := active[group]; p != nil {
				if g, ok := p.Adapter().(automaticRecoveryGroup); ok {
					recovery.group, recovery.udp = g, udp
					recovery.failed, recovery.replacement, recovery.condition, recovery.maxAge = g.FailedConnection(leaf, udp, time.Now())
				}
			}
			checked[k] = recovery
		}
		if Status() == Running && recovery.ready(time.Now()) {
			_ = conn.Close()
			closed++
		}
		return true
	})
	if closed > 0 {
		log.Infoln("[Open-Box] closed %d connections through confirmed failed automatic group members", closed)
	}
}

// CloseOpenBoxFailoverConnections is used after the panel has read back a
// successful failover. Recheck the current leaf and exact probe evidence here,
// as the selector or either probe can change before the request arrives.
func CloseOpenBoxFailoverConnections(group, previous, selected, url, expected string, maxAge time.Duration, reason string) (closed int, pending bool) {
	configMux.RLock()
	active := proxies
	configMux.RUnlock()
	parent := active[group]
	if parent == nil || active[previous] == nil || previous == selected || Status() != Running {
		return 0, false
	}
	selector, ok := parent.Adapter().(interface {
		Now() string
		Proxies() []C.Proxy
	})
	if !ok || parent.Type() != C.Selector || selector.Now() != selected {
		return 0, false
	}
	members := selector.Proxies()
	if !slices.ContainsFunc(members, func(p C.Proxy) bool { return p.Name() == previous }) {
		return 0, false
	}
	forceDisconnect := reason == "all-failed" || reason == "restore-primary" || reason == "priority-changed"
	statistic.DefaultManager.Range(func(conn statistic.Tracker) bool {
		info := conn.Info()
		i := slices.Index(info.Chain, group)
		if i < 1 || info.Chain[i-1] != previous || info.Metadata == nil {
			return true
		}
		if Status() != Running || selector.Now() != selected {
			return false
		}
		if forceDisconnect {
			_ = conn.Close()
			closed++
			return true
		}
		leaf := info.Chain[0]
		replacement := resolveFailoverLeaf(active, active[selected])
		if replacement == nil {
			return false
		}
		if replacement.Name() == leaf ||
			(info.Metadata.NetWork == C.UDP && !replacement.SupportUDP()) {
			return true
		}
		recovery := openBoxRecovery{
			failed: active[leaf], replacement: replacement, maxAge: maxAge,
			condition: OB.Condition(leaf, url, expected),
		}
		if recovery.ready(time.Now()) {
			_ = conn.Close()
			closed++
		} else if OB.HoldCurrent(recovery.condition) {
			pending = true
		}
		return true
	})
	if closed > 0 {
		log.Infoln("[Open-Box] failover %s closed %d connections through previous lane %s", group, closed, previous)
	}
	return closed, pending
}
