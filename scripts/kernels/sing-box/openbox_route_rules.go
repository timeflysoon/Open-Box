package route

import (
	"sync"
	"sync/atomic"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/option"
	R "github.com/sagernet/sing-box/route/rule"
	E "github.com/sagernet/sing/common/exceptions"
)

// The router owns one reference to the published rule slice. Sniff, resolve
// and inspection readers pin that generation, without holding a lock over I/O.
// Only shutdown waits for all generations before closing shared rule sets.
type openboxRouteRules struct {
	rules   []adapter.Rule
	refs    atomic.Int64
	drained *sync.WaitGroup
}

func (r *Router) openboxNewRulesLocked(rules []adapter.Rule) *openboxRouteRules {
	g := &openboxRouteRules{rules: rules, drained: &r.openboxRulesDrained}
	g.drained.Add(1)
	g.refs.Store(1)
	return g
}

func (g *openboxRouteRules) release() {
	if g == nil || g.refs.Add(-1) != 0 {
		return
	}
	for _, rule := range g.rules {
		_ = rule.Close()
	}
	g.drained.Done()
}

// Initial rules come from Initialize. Wrap them lazily, after construction.
func (r *Router) openboxCurrentRulesLocked() *openboxRouteRules {
	if r.openboxRules == nil {
		r.openboxRules = r.openboxNewRulesLocked(r.rules)
	}
	return r.openboxRules
}

func (r *Router) openboxAcquireRules() ([]adapter.Rule, *openboxRouteRules) {
	r.openboxRulesAccess.RLock()
	if g := r.openboxRules; g != nil {
		g.refs.Add(1)
		r.openboxRulesAccess.RUnlock()
		return g.rules, g
	}
	r.openboxRulesAccess.RUnlock()

	r.openboxRulesAccess.Lock()
	defer r.openboxRulesAccess.Unlock()
	if r.openboxRulesClosed {
		return nil, nil
	}
	g := r.openboxCurrentRulesLocked()
	g.refs.Add(1)
	return g.rules, g
}

// Callers which inspect rules must hold the snapshot until rendering is complete.
func (r *Router) OpenboxReadRules() ([]adapter.Rule, func()) {
	rules, g := r.openboxAcquireRules()
	var once sync.Once
	return rules, func() { once.Do(g.release) }
}

func (r *Router) openboxCloseRules() error {
	r.openboxRulesAccess.Lock()
	if !r.openboxRulesClosed {
		r.openboxRulesClosed = true
		old := r.openboxCurrentRulesLocked()
		r.rules, r.openboxRules = nil, nil
		r.openboxRulesAccess.Unlock()
		old.release()
	} else {
		r.openboxRulesAccess.Unlock()
	}
	r.openboxRulesDrained.Wait()
	return nil
}

// Resources which require network/device initialization are deliberately excluded.
// Only fully constructed rules are published; failure leaves the old rules intact.
func (r *Router) OpenboxPrepareRules(raw []option.Rule) (func(), func(), error) {
	if hasRule(raw, isProcessRule) && !r.needFindProcess {
		return nil, nil, E.New("new process matching requires core restart")
	}
	if hasRule(raw, isNeighborRule) && !r.needFindNeighbor {
		return nil, nil, E.New("new neighbor matching requires core restart")
	}
	next := make([]adapter.Rule, 0, len(raw))
	closeNext := func() {
		for _, rule := range next {
			_ = rule.Close()
		}
	}
	for i, options := range raw {
		if err := R.ValidateNoNestedRuleActions(options); err != nil {
			closeNext()
			return nil, nil, E.Cause(err, "route rule[", i, "]")
		}
		rule, err := R.NewRule(r.ctx, r.logger, options, false)
		if err != nil {
			closeNext()
			return nil, nil, E.Cause(err, "route rule[", i, "]")
		}
		next = append(next, rule)
		if err = rule.Start(); err != nil {
			closeNext()
			return nil, nil, E.Cause(err, "start route rule[", i, "]")
		}
	}
	var consumed atomic.Bool
	discard := func() {
		if consumed.CompareAndSwap(false, true) {
			closeNext()
		}
	}
	commit := func() {
		if !consumed.CompareAndSwap(false, true) {
			return
		}
		r.openboxRulesAccess.Lock()
		if r.openboxRulesClosed {
			r.openboxRulesAccess.Unlock()
			closeNext()
			return
		}
		old := r.openboxCurrentRulesLocked()
		r.rules, r.openboxRules = next, r.openboxNewRulesLocked(next)
		r.openboxRulesAccess.Unlock()
		// Readers finish matching before their rule-set references are released.
		old.release()
	}
	return commit, discard, nil
}

func (r *Router) OpenboxValidateDNSRules(raw []option.DNSRule) error {
	if hasDNSRule(raw, isProcessDNSRule) && !r.needFindProcess {
		return E.New("new DNS process matching requires core restart")
	}
	if hasDNSRule(raw, isNeighborDNSRule) && !r.needFindNeighbor {
		return E.New("new DNS neighbor matching requires core restart")
	}
	return nil
}
