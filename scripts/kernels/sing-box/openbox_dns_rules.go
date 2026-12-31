package dns

import (
	"reflect"
	"sync/atomic"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/openbox"
	"github.com/sagernet/sing-box/option"
	E "github.com/sagernet/sing/common/exceptions"
)

// DNS operations may recurse or finish asynchronously. An atomic refcount,
// rather than a write lock per query or a read lock held over network I/O,
// keeps retired rules alive without deadlocks or write-lock contention.
type openboxDNSRules struct {
	rules    []adapter.DNSRule
	legacy   bool
	refCount atomic.Int64
	retired  bool
}

func newOpenboxDNSRules(rules []adapter.DNSRule, legacy bool) *openboxDNSRules {
	state := &openboxDNSRules{rules: rules, legacy: legacy}
	state.refCount.Store(1)
	return state
}

func openboxReleaseRules(state *openboxDNSRules) func() {
	var released atomic.Bool
	return func() {
		if released.CompareAndSwap(false, true) {
			if state.refCount.Add(-1) == 0 {
				closeRules(state.rules)
			}
		}
	}
}

func (r *Router) openboxAcquireRules() (*openboxDNSRules, func(), error) {
	r.rulesAccess.RLock()
	if r.closing {
		r.rulesAccess.RUnlock()
		return nil, nil, E.New("dns router closed")
	}
	if state := r.openboxRules; state != nil {
		state.refCount.Add(1)
		r.rulesAccess.RUnlock()
		return state, openboxReleaseRules(state), nil
	}
	r.rulesAccess.RUnlock()

	r.rulesAccess.Lock()
	if r.closing {
		r.rulesAccess.Unlock()
		return nil, nil, E.New("dns router closed")
	}
	if r.openboxRules == nil {
		r.openboxRules = newOpenboxDNSRules(r.rules, r.legacyDNSMode)
	}
	state := r.openboxRules
	state.refCount.Add(1)
	r.rulesAccess.Unlock()
	return state, openboxReleaseRules(state), nil
}

func (r *Router) openboxCloseRules() error {
	r.rulesAccess.Lock()
	if r.closing {
		r.rulesAccess.Unlock()
		return nil
	}
	r.closing = true
	state := r.openboxRules
	if state == nil {
		state = newOpenboxDNSRules(r.rules, r.legacyDNSMode)
	}
	state.retired = true
	r.openboxRules = nil
	r.rules = nil
	closeNow := state.refCount.Add(-1) == 0
	r.rulesAccess.Unlock()
	if closeNow {
		closeRules(state.rules)
	}
	return nil
}

// The panel sends the full pair of rule arrays even for a route-only edit.
// Compare parsed options so an unchanged DNS plan does not invalidate active
// DNS requests, cached answers, or direct leases. Empty and nil are equivalent.
func (r *Router) openboxSameDNSRules(raw []option.DNSRule) bool {
	return len(raw) == len(r.rules) && len(raw) == len(r.rawRules) &&
		(len(raw) == 0 || reflect.DeepEqual(raw, r.rawRules))
}

func (r *Router) OpenboxPrepareRules(raw []option.DNSRule) (func() error, func(), error) {
	r.rulesAccess.RLock()
	unchanged := r.openboxSameDNSRules(raw)
	r.rulesAccess.RUnlock()
	if unchanged {
		var consumed atomic.Bool
		return func() error {
			r.rulesAccess.RLock()
			defer r.rulesAccess.RUnlock()
			if r.closing || !consumed.CompareAndSwap(false, true) || !r.openboxSameDNSRules(raw) {
				return E.New("DNS rules changed while preparing a route-only update")
			}
			return nil
		}, func() { consumed.Store(true) }, nil
	}
	// buildRules validates evaluate/fake-IP modes and starts rule-set references.
	candidate := &Router{ctx: r.ctx, logger: r.logger, transport: r.transport, rawRules: raw}
	rules, legacy, _, err := candidate.buildRules(true)
	if err != nil {
		return nil, nil, err
	}
	next := newOpenboxDNSRules(rules, legacy)
	var consumed atomic.Bool
	discard := func() {
		if consumed.CompareAndSwap(false, true) {
			closeRules(rules)
		}
	}
	commit := func() error {
		r.rulesAccess.Lock()
		if r.closing {
			r.rulesAccess.Unlock()
			return E.New("dns router closed")
		}
		if !consumed.CompareAndSwap(false, true) {
			r.rulesAccess.Unlock()
			return E.New("DNS update already consumed")
		}
		// A late answer from the retired DNS generation must never re-add an
		// address which a new rule now sends through the proxy.
		if err := openbox.ResetDirectAnswers(); err != nil {
			r.rulesAccess.Unlock()
			closeRules(rules)
			return E.Cause(err, "clear old direct-answer bypass")
		}
		old := r.openboxRules
		if old == nil {
			old = newOpenboxDNSRules(r.rules, r.legacyDNSMode)
		}
		old.retired = true
		closeNow := old.refCount.Add(-1) == 0
		r.rawRules = append([]option.DNSRule(nil), raw...)
		r.rules, r.legacyDNSMode, r.openboxRules = rules, legacy, next
		r.rulesAccess.Unlock()
		if closeNow {
			closeRules(old.rules)
		}
		// Keep FakeIP and IP-to-domain mappings used by existing clients. Only
		// cached DNS answers are invalidated; no network reset is performed.
		r.client.ClearCache()
		return nil
	}
	return commit, discard, nil
}
