package route

import (
	"context"
	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"net"
)

type urlTestFallback interface {
	DialFallbackContext(context.Context) context.Context
	DialContextWithFallback(context.Context, string, M.Socksaddr, adapter.Outbound) (net.Conn, error)
}
type fallbackDialer struct {
	N.Dialer
	group urlTestFallback
	leaf  adapter.Outbound
}

func (d *fallbackDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	return d.group.DialContextWithFallback(ctx, network, destination, d.leaf)
}
func hasURLTestFallback(chain []adapter.Outbound) bool {
	for _, o := range chain {
		if _, ok := o.(urlTestFallback); ok {
			return true
		}
	}
	return false
}
func urlTestFallbackDialer(original N.Dialer, chain []adapter.Outbound) N.Dialer {
	if len(chain) == 0 {
		return original
	}
	var owner urlTestFallback
	for _, o := range chain {
		if group, ok := o.(urlTestFallback); ok {
			if owner == nil {
				owner = group
			}
			// An outer URLTest without business preference must not swallow a
			// selected inner group's policy. One owner still holds the dial budget.
			if business, ok := o.(interface{ BusinessPreferenceEnabled() bool }); ok && business.BusinessPreferenceEnabled() {
				owner = group
				break
			}
		}
	}
	if owner != nil {
		return &fallbackDialer{Dialer: original, group: owner, leaf: chain[len(chain)-1]}
	}
	return original
}

func (d *fallbackDialer) fallbackContext(ctx context.Context) context.Context {
	return d.group.DialFallbackContext(ctx)
}
