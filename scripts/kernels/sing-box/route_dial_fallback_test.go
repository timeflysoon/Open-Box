package route

import (
	"context"
	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"io"
	"net"
	"testing"
)

type businessFallbackOwner struct {
	adapter.Outbound
	enabled bool
}

func (o *businessFallbackOwner) BusinessPreferenceEnabled() bool                         { return o.enabled }
func (o *businessFallbackOwner) DialFallbackContext(ctx context.Context) context.Context { return ctx }
func (o *businessFallbackOwner) DialContextWithFallback(context.Context, string, M.Socksaddr, adapter.Outbound) (net.Conn, error) {
	return nil, nil
}
func TestOpenBoxBusinessPreferenceNestedOwner(t *testing.T) {
	outer, inner := &businessFallbackOwner{}, &businessFallbackOwner{enabled: true}
	for _, tc := range []struct {
		outer, inner bool
		owner        *businessFallbackOwner
	}{{false, true, inner}, {true, true, outer}, {false, false, outer}} {
		outer.enabled, inner.enabled = tc.outer, tc.inner
		dialer := urlTestFallbackDialer(nil, []adapter.Outbound{outer, inner}).(*fallbackDialer)
		if dialer.group != tc.owner {
			t.Fatal("nested enabled business policy swallowed or multiple budget owners")
		}
	}
}

type fallbackTestExit struct {
	adapter.Outbound
	tag string
}

func (e *fallbackTestExit) Tag() string { return e.tag }

type fallbackTestGroup struct {
	adapter.OutboundGroup
	tcp, udp string
}

func (g *fallbackTestGroup) AttachLeafConnection(_ io.Closer, tag string) func() {
	g.tcp = tag
	return func() { g.tcp = "" }
}

func (g *fallbackTestGroup) AttachPacketConnection(_ io.Closer, tag string) func() {
	g.udp = tag
	return func() { g.udp = "" }
}

type fallbackTestPacket struct{ N.PacketConn }

func TestOpenBoxDialRegistersFrozenExitPerNetwork(t *testing.T) {
	g := new(fallbackTestGroup)
	chain := []adapter.Outbound{g, &fallbackTestExit{tag: "balance"}, &fallbackTestExit{tag: "member"}}
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	detachTCP := registerInterrupt(chain, conn, nil)
	detachUDP := registerInterrupt(chain, &fallbackTestPacket{}, nil)
	if g.tcp != "balance" || g.udp != "balance" {
		t.Fatalf("registered against wrong history: tcp=%q udp=%q", g.tcp, g.udp)
	}
	detachTCP(nil)
	if g.tcp != "" || g.udp != "balance" {
		t.Fatal("TCP detach affected UDP")
	}
	detachUDP(nil)
	if g.udp != "" {
		t.Fatal("UDP detach leaked")
	}
	tracker := newFlowInterrupter(chain, N.NetworkUDP)
	if tracker == nil || !tracker.packet || tracker.leafTag != "balance" {
		t.Fatal("pre-match tracker failed to freeze UDP selection")
	}
}
