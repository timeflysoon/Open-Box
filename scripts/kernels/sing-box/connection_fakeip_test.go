package clashapi

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/trafficcontrol"
	C "github.com/sagernet/sing-box/constant"
	M "github.com/sagernet/sing/common/metadata"
)

func TestOpenBoxConnectionFakeIP(t *testing.T) {
	for _, tc := range []struct {
		name    string
		address string
		fake    bool
	}{
		{"fake IPv4", "198.19.5.30", true},
		{"fake IPv6", "fc00::30", true},
		{"ordinary original destination", "192.0.2.30", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := trafficcontrol.TrackerMetadata{
				Metadata: adapter.InboundContext{
					Destination:       M.Socksaddr{Fqdn: "example.test", Port: 443},
					OriginDestination: M.ParseSocksaddrHostPort(tc.address, 443),
					FakeIP:            tc.fake,
				},
			}
			data, err := json.Marshal(newConnectionObject(trafficcontrol.ConnectionSample{Metadata: &connection}))
			if err != nil {
				t.Fatal(err)
			}
			var decoded struct {
				Metadata map[string]any `json:"metadata"`
			}
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Metadata["host"] != "example.test" || decoded.Metadata["destinationPort"] != "443" {
				t.Fatalf("unexpected connection destination: %v", decoded.Metadata)
			}
			fakeIP, hasFakeIP := decoded.Metadata["fakeIP"]
			if hasFakeIP != tc.fake || (tc.fake && fakeIP != tc.address) {
				t.Fatalf("unexpected fakeIP: %v (present: %v)", fakeIP, hasFakeIP)
			}
		})
	}
}

func TestOpenBoxConnectionFakeIPSnapshotTotals(t *testing.T) {
	tm := trafficcontrol.NewManager()
	open := func(tag, kind string) net.Conn {
		a, b := net.Pipe()
		t.Cleanup(func() { _ = b.Close() })
		node := &stubWanOutbound{tag: tag, outboundType: kind}
		c := tm.RoutedConnection(context.Background(), a, adapter.InboundContext{
			Inbound: "home", InboundType: "tun", Network: "tcp", Domain: "example.test",
			Source: M.ParseSocksaddr("192.0.2.1:3333"), Destination: M.ParseSocksaddr("192.0.2.2:443"),
			OutboundChain: []adapter.Outbound{node},
		}, nil, node)
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	active := open("old", "socks")
	_ = open("dns", C.TypeDNS)
	closed := open("done", "socks")
	for _, m := range tm.Connections() {
		m.Upload.Add(3)
		m.Download.Add(5)
	}
	_ = closed.Close()
	frame := connectionsSnapshot(tm)
	if frame["uploadTotal"] != int64(9) || frame["downloadTotal"] != int64(15) {
		t.Fatalf("lost DNS or closed traffic: %v", frame)
	}
	// A later dial fallback and counter updates must not change this frame.
	active.(interface{ SetOutboundChain([]adapter.Outbound) }).SetOutboundChain([]adapter.Outbound{&stubWanOutbound{tag: "new", outboundType: "socks"}})
	for _, m := range tm.Connections() {
		m.Upload.Add(1)
	}
	b, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Connections []struct {
			ID          string
			Upload      int64
			Download    int64
			Chains      []string
			Rule        string
			RulePayload *string
			Metadata    map[string]string
		}
	}
	if err = json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Connections) != 1 {
		t.Fatalf("DNS or closed row leaked: %s", b)
	}
	row := got.Connections[0]
	if row.ID == "" || row.Upload != 3 || row.Download != 5 || len(row.Chains) != 1 || row.Chains[0] != "old" || row.Rule != "final" || row.RulePayload == nil || *row.RulePayload != "" ||
		row.Metadata["type"] != "tun/home" || row.Metadata["network"] != "tcp" || row.Metadata["sourceIP"] != "192.0.2.1" || row.Metadata["destinationIP"] != "192.0.2.2" ||
		row.Metadata["sourcePort"] != "3333" || row.Metadata["destinationPort"] != "443" || row.Metadata["host"] != "example.test" || row.Metadata["dnsMode"] != "normal" {
		t.Fatalf("unexpected frame: %s", b)
	}
	_ = active.Close()
	up, down := tm.Total()
	if up != 11 || down != 15 {
		t.Fatalf("wrong totals after close: %d %d", up, down)
	}
	if remaining := connectionsSnapshot(tm)["connections"].([]connectionObject); remaining == nil || len(remaining) != 0 {
		t.Fatalf("empty list must encode as []: %#v", remaining)
	}
}

func TestOpenBoxConnectionFakeIPSnapshotConcurrentChain(t *testing.T) {
	tm := trafficcontrol.NewManager()
	node := &stubWanOutbound{tag: "socks", outboundType: "socks"}
	a, b := net.Pipe()
	defer b.Close()
	c := tm.RoutedConnection(context.Background(), a, adapter.InboundContext{OutboundChain: []adapter.Outbound{node}}, nil, node)
	defer c.Close()
	setter := c.(interface{ SetOutboundChain([]adapter.Outbound) })
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			setter.SetOutboundChain([]adapter.Outbound{node})
		}
	}()
	for i := 0; i < 100; i++ {
		tm.Total()
		if _, err := json.Marshal(connectionsSnapshot(tm)); err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
}
