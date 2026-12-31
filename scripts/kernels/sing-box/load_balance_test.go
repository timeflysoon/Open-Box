package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sagernet/sing-box/adapter"
	O "github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func businessBalanceFixture(t *testing.T, scoring bool) (*LoadBalance, []*balanceTestLeaf, businessTarget) {
	t.Helper()
	s, leaves := balanceFixture(t, 3)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.bandwidthEnabled = scoring
	now := time.Now()
	for i := range s.members {
		delay := uint32(20 + 10*i)
		s.members[i].state, s.members[i].checked, s.members[i].delay = balanceHealthy, now, delay
		s.members[i].quality = urltest.ProbeQuality{Delay: float64(delay), Jitter: 3, HasJitter: true}
	}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 50, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	key := businessTarget{M.ParseSocksaddr("business.example:443"), 4}
	for _, ago := range []int{45, 30, 15, 5} {
		at := now.Add(-time.Duration(ago) * time.Second)
		for i, latency := range []time.Duration{220, 200, 60} {
			s.business.record(key, leaves[i], at, latency*time.Millisecond)
		}
	}
	return s, leaves, key
}

func TestOpenBoxLoadBalanceBusinessPrefersThirdNodeWithinCapacity(t *testing.T) {
	for _, scoring := range []bool{false, true} {
		t.Run(fmt.Sprintf("scoring=%t", scoring), func(t *testing.T) {
			s, leaves, key := businessBalanceFixture(t, scoring)
			selection := balanceBusinessSelection{target: key, observe: true, choose: true}
			i, member, _ := s.reserveBusiness(N.NetworkTCP, nil, &selection, key.address)
			if member != leaves[2] || selection.choice != businessPerformance || selection.from != leaves[0].Tag() {
				t.Fatalf("third member not chosen: %v %+v", member.Tag(), selection)
			}
			// Keep that connection active. The next one must use an idle member,
			// despite the retained target winner and its stronger performance.
			next := balanceBusinessSelection{target: key, observe: true, choose: true}
			j, other, _ := s.reserveBusiness(N.NetworkTCP, nil, &next, key.address)
			if other == leaves[2] {
				t.Fatal("business preference bypassed occupancy")
			}
			s.release(i, N.NetworkTCP, false)
			s.release(j, N.NetworkTCP, false)
			// An unrelated host has no target evidence and keeps the baseline.
			s.cursor = 0
			unseen := balanceBusinessSelection{target: businessTarget{M.ParseSocksaddr("other.example:443"), 4}, observe: true, choose: true}
			k, first, _ := s.reserveBusiness(N.NetworkTCP, nil, &unseen, unseen.target.address)
			if first != leaves[0] || unseen.choice != businessOriginal {
				t.Fatal("target evidence escaped host scope", first.Tag())
			}
			s.release(k, N.NetworkTCP, false)
		})
	}
}

func TestOpenBoxLoadBalanceUnknownDelayPreservesFreshLatencyWindow(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(fmt.Sprintf("stale=%t", stale), func(t *testing.T) {
			s, _ := balanceFixture(t, 3)
			now := time.Now()
			for i, delay := range []uint32{3000, 20, 0} {
				s.members[i].state, s.members[i].checked, s.members[i].delay = balanceHealthy, now, delay
			}
			if stale {
				s.members[2].checked, s.members[2].delay = now.Add(-time.Hour), 4000
			}
			// The unmeasured peer still rotates, but it cannot make a known
			// three-second peer competitive with a fresh 20 ms peer.
			for _, want := range []int{1, 2, 1, 2} {
				i, _, _ := s.reserveBusiness(N.NetworkTCP, nil, nil)
				if i != want {
					t.Fatalf("rotation selected node-%d, want node-%d", i, want)
				}
				s.release(i, N.NetworkTCP, false)
			}
		})
	}
}

func TestOpenBoxLoadBalanceDemotesDegradedTargetBeforeOccupancy(t *testing.T) {
	for _, scoring := range []bool{false, true} {
		for _, flapping := range []bool{false, true} {
			t.Run(fmt.Sprintf("scoring=%t/flapping=%t", scoring, flapping), func(t *testing.T) {
				s, leaves := balanceFixture(t, 2)
				s.history = urltest.NewHistoryStorage()
				t.Cleanup(func() { s.history.Close() })
				s.bandwidthEnabled = scoring
				s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
				now := time.Now()
				for i := range s.members {
					s.members[i].state, s.members[i].checked, s.members[i].delay = balanceHealthy, now, 20
					s.members[i].quality = urltest.ProbeQuality{Delay: 20, Jitter: 2, HasJitter: true}
				}
				s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
					"node-0": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
					"node-1": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
				})
				key := businessTarget{M.ParseSocksaddr("degraded.example:443"), 4}
				record := func(key businessTarget, i int, at time.Time) {
					samples := []time.Duration{1800, 1800}
					if flapping {
						samples = []time.Duration{50, 0, 50, 0, 50}
					}
					for j, ms := range samples {
						s.business.record(key, leaves[i], at.Add(-time.Duration(len(samples)-j)*6*time.Second), ms*time.Millisecond)
					}
				}
				record(key, 0, now)
				reserve := func(target businessTarget, tried map[int]bool) int {
					selection := balanceBusinessSelection{target: target, observe: true, choose: len(tried) == 0, hedge: len(tried) != 0}
					i, _, _ := s.reserveBusiness(N.NetworkTCP, tried, &selection, target.address)
					if i < 0 {
						t.Fatal("no usable member")
					}
					return i
				}
				for range 2 {
					if i := reserve(key, nil); i != 1 {
						t.Fatalf("idle degraded member displaced healthy member: node-%d", i)
					}
					defer s.release(1, N.NetworkTCP, false)
				}
				// The penalty must not force unlimited traffic through one member.
				for attempt := 0; ; attempt++ {
					i := reserve(key, nil)
					defer s.release(i, N.NetworkTCP, false)
					if i == 0 {
						break
					}
					if attempt >= 3 {
						t.Fatal("degraded member never admitted under sustained load")
					}
				}
				if i := reserve(key, map[int]bool{1: true}); i != 0 {
					t.Fatal("hedge lost its only eligible fallback")
				}
				s.release(0, N.NetworkTCP, false)
				for _, name := range []string{"unrelated", "all-degraded", "expired"} {
					other := businessTarget{M.ParseSocksaddr(name + ".example:443"), 4}
					switch name {
					case "all-degraded":
						record(other, 0, now)
						record(other, 1, now)
					case "expired":
						record(other, 0, now.Add(-6*time.Minute))
					}
					s.cursor = 0
					if i := reserve(other, nil); i != 0 {
						t.Fatalf("%s lost least-loaded member", name)
					}
					s.release(0, N.NetworkTCP, false)
				}
			})
		}
	}
}

func TestOpenBoxLoadBalanceBusinessObservesResponseAndKeepsSession(t *testing.T) {
	s, leaves, key := businessBalanceFixture(t, true)
	leaves[2].dial = func(context.Context) (net.Conn, error) {
		left, right := net.Pipe()
		go func() {
			defer right.Close()
			for {
				var b [1]byte
				if _, err := io.ReadFull(right, b[:]); err != nil {
					return
				}
				if _, err := right.Write(b[:]); err != nil {
					return
				}
			}
		}()
		return left, nil
	}
	metadata := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4, OutboundChain: []adapter.Outbound{s}}
	conn, err := s.DialContext(adapter.WithContext(context.Background(), metadata), N.NetworkTCP, key.address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if got := metadata.OutboundChain[len(metadata.OutboundChain)-1]; got != leaves[2] {
		t.Fatal(got.Tag())
	}
	if got := s.BusinessPreferenceStatus(time.Now()); got.Performance != 0 || !got.HasBackup {
		t.Fatalf("premature hit: %+v", got)
	}
	for _, value := range []byte{1, 2} {
		if _, err = conn.Write([]byte{value}); err != nil {
			t.Fatal(err)
		}
		var reply [1]byte
		if _, err = io.ReadFull(conn, reply[:]); err != nil || reply[0] != value {
			t.Fatal(err, reply)
		}
		// Hot group closure must not interrupt an established business session.
		s.Close()
	}
	if got := s.business.snapshot(time.Now()); got.Performance != 1 || got.Last == nil || got.Last.From != leaves[0].Tag() || got.Last.To != leaves[2].Tag() {
		t.Fatalf("incorrect observed hit: %+v", got)
	}
}

func TestOpenBoxLoadBalanceBusinessFirstResponseFailureAndCancellation(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			s, leaves := balanceFixture(t, 1)
			s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
			key := businessTarget{M.ParseSocksaddr("eof.example:443"), 4}
			leaves[0].dial = func(context.Context) (net.Conn, error) {
				left, right := net.Pipe()
				go func() { defer right.Close(); _, _ = io.ReadFull(right, make([]byte, 1)) }()
				return left, nil
			}
			for attempt := 0; attempt < 2; attempt++ {
				ctx, cancel := context.WithCancel(context.Background())
				meta := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4}
				conn, err := s.DialContext(adapter.WithContext(ctx, meta), N.NetworkTCP, key.address)
				if err != nil {
					cancel()
					t.Fatal(err)
				}
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				if canceled {
					cancel()
				}
				if _, err = conn.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
				if _, err = conn.Read(make([]byte, 1)); err != io.EOF {
					t.Fatal(err)
				}
				conn.Close()
				cancel()
			}
			if got := s.business.excluded(key, leaves[0], time.Now()); got == canceled {
				t.Fatal("wrong cancellation/failure attribution", got)
			}
		})
	}
}

func TestOpenBoxLoadBalanceBusinessDialFailureDoesNotCountHedgeCancellation(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	key := businessTarget{M.ParseSocksaddr("dial.example:443"), 4}
	leaves[0].dial = func(context.Context) (net.Conn, error) { return nil, syscall.ECONNREFUSED }
	meta := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4}
	conn, err := s.DialContext(adapter.WithContext(context.Background(), meta), N.NetworkTCP, key.address)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	state := s.business.targets[key]
	if state == nil || state.member(leaves[0]) == nil || len(state.member(leaves[0]).samples) != 1 || state.member(leaves[0]).samples[0].response != 0 {
		t.Fatal("classified dial failure missing")
	}
	// A stalled first dial loses to a staggered success. Its cancellation is
	// cleanup of a successful request, not a second destination failure.
	s2, other := balanceFixture(t, 2)
	s2.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	finished := make(chan struct{})
	other[0].dial = func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); close(finished); return nil, ctx.Err() }
	meta2 := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4}
	conn, err = s2.DialContext(adapter.WithContext(context.Background(), meta2), N.NetworkTCP, key.address)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("losing dial not canceled")
	}
	if s2.business.excluded(key, other[0], time.Now()) {
		t.Fatal("hedge cancellation counted as failure")
	}
}

func TestOpenBoxLoadBalanceBusinessOptionAndUDPRemainSeparate(t *testing.T) {
	o, err := NewLoadBalance(context.Background(), nil, nil, "business", option.LoadBalanceOutboundOptions{Outbounds: []string{"a", "b"}, BusinessPreference: &option.BusinessPreferenceOptions{}})
	if err != nil || o.(*LoadBalance).business == nil {
		t.Fatal("business option not active", err)
	}
	s, _, key := businessBalanceFixture(t, false)
	meta := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4}
	conn, err := s.DialContext(adapter.WithContext(context.Background(), meta), N.NetworkUDP, key.address)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if s.business.starts != 0 || s.business.snapshot(time.Now()).Performance != 0 {
		t.Fatal("UDP used TCP business evidence")
	}
	s.business = nil
	s.cursor = 0
	i, leaf, _ := s.reserve(N.NetworkTCP, nil, key.address)
	if leaf.Tag() != "node-0" {
		t.Fatal("off switch changed baseline", leaf.Tag())
	}
	s.release(i, N.NetworkTCP, false)
}

type balanceTestLeaf struct {
	adapter.Outbound
	tag        string
	down       atomic.Bool
	peers      chan net.Conn
	dial       func(context.Context) (net.Conn, error)
	dialTarget func(context.Context, M.Socksaddr) (net.Conn, error)
	packet     func(context.Context) (net.PacketConn, error)
}

func (o *balanceTestLeaf) Tag() string       { return o.tag }
func (o *balanceTestLeaf) Type() string      { return "shadowsocks" }
func (o *balanceTestLeaf) Network() []string { return []string{N.NetworkTCP, N.NetworkUDP} }
func (o *balanceTestLeaf) DialContext(ctx context.Context, _ string, dst M.Socksaddr) (net.Conn, error) {
	if o.down.Load() {
		return nil, errors.New("refused")
	}
	if o.dial != nil {
		return o.dial(ctx)
	}
	if o.dialTarget != nil {
		return o.dialTarget(ctx, dst)
	}
	x, y := net.Pipe()
	o.peers <- y
	return x, nil
}
func (o *balanceTestLeaf) ListenPacket(ctx context.Context, _ M.Socksaddr) (net.PacketConn, error) {
	if o.down.Load() {
		return nil, errors.New("refused")
	}
	if o.packet != nil {
		return o.packet(ctx)
	}
	return net.ListenPacket("udp", "127.0.0.1:0")
}
func balanceFixture(t *testing.T, n int) (*LoadBalance, []*balanceTestLeaf) {
	t.Helper()
	s := &LoadBalance{Adapter: O.NewAdapter(LoadBalanceType, "balance", []string{N.NetworkTCP, N.NetworkUDP}, nil), interval: time.Minute, timeout: time.Second}
	leaves := make([]*balanceTestLeaf, n)
	for i := range leaves {
		leaves[i] = &balanceTestLeaf{tag: fmt.Sprintf("node-%d", i), peers: make(chan net.Conn, 256)}
		s.tags = append(s.tags, leaves[i].tag)
		s.members = append(s.members, balanceMember{outbound: leaves[i], state: balanceUnknown})
	}
	t.Cleanup(func() {
		s.Close()
		for _, leaf := range leaves {
			close(leaf.peers)
			for conn := range leaf.peers {
				conn.Close()
			}
		}
	})
	return s, leaves
}
func balanceDial(t *testing.T, s *LoadBalance) (net.Conn, string) {
	t.Helper()
	metadata := &adapter.InboundContext{OutboundChain: []adapter.Outbound{s}}
	c, err := s.DialContext(adapter.WithContext(context.Background(), metadata), N.NetworkTCP, M.ParseSocksaddr("same-target.example:443"))
	if err != nil {
		t.Fatal(err)
	}
	return c, metadata.OutboundChain[len(metadata.OutboundChain)-1].Tag()
}

func TestOpenBoxLoadBalanceLargePoolSelectsFastestBeyond64(t *testing.T) {
	fixture, leaves := balanceFixture(t, 256)
	outbound, err := NewLoadBalance(context.Background(), nil, nil, "balance", option.LoadBalanceOutboundOptions{Outbounds: fixture.tags})
	if err != nil {
		t.Fatal(err)
	}
	balance := outbound.(*LoadBalance)
	balance.members = fixture.members
	now := time.Now()
	for i := range balance.members {
		balance.members[i].state = balanceHealthy
		balance.members[i].checked = now
		balance.members[i].delay = 200
	}
	last := len(leaves) - 1
	balance.members[last].delay = 10
	conn, tag := balanceDial(t, balance)
	defer conn.Close()
	if tag != leaves[last].tag {
		t.Fatalf("selected %q, want %q", tag, leaves[last].tag)
	}
}
func TestOpenBoxLoadBalanceSameTargetRotatesAndReserves(t *testing.T) {
	s, _ := balanceFixture(t, 10)
	counts := map[string]int{}
	var lock sync.Mutex
	var wg sync.WaitGroup
	connections := make(chan net.Conn, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, tag := balanceDial(t, s)
			connections <- c
			lock.Lock()
			counts[tag]++
			lock.Unlock()
		}()
	}
	wg.Wait()
	for _, tag := range s.tags {
		if counts[tag] != 10 {
			t.Fatalf("unbalanced concurrent selection: %v", counts)
		}
	}
	// Read-only status / membership queries must not consume the rotation.
	before := s.cursor
	for i := 0; i < 100; i++ {
		s.Status()
		s.All()
	}
	if before != s.cursor {
		t.Fatal("status read selected a node")
	}
	close(connections)
	for c := range connections {
		c.Close()
		c.Close()
	}
	for _, status := range s.Status() {
		if status.Active != 0 {
			t.Fatalf("leaked reservation: %+v", status)
		}
	}
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		c, tag := balanceDial(t, s)
		seen[tag] = true
		c.Close()
	}
	if len(seen) != 10 {
		t.Fatalf("same target was pinned: %v", seen)
	}
}
func TestOpenBoxLoadBalancePrefersIdle(t *testing.T) {
	s, _ := balanceFixture(t, 3)
	a, ta := balanceDial(t, s)
	defer a.Close()
	b, tb := balanceDial(t, s)
	b.Close()
	c, tc := balanceDial(t, s)
	defer c.Close()
	if ta == tb || ta == tc || tb == tc {
		t.Fatal("first rotation repeated a node")
	}
	d, td := balanceDial(t, s)
	defer d.Close()
	if td != tb {
		t.Fatalf("chose busy node %s instead of idle %s", td, tb)
	}
}
func TestOpenBoxLoadBalanceNineDownEverySurvivorAndNoDirect(t *testing.T) {
	for survivor := 0; survivor < 10; survivor++ {
		t.Run(fmt.Sprint(survivor), func(t *testing.T) {
			s, leaves := balanceFixture(t, 10)
			for i, l := range leaves {
				l.down.Store(i != survivor)
			}
			for request := 0; request < 20; request++ {
				c, tag := balanceDial(t, s)
				if tag != leaves[survivor].tag {
					t.Fatal(tag)
				}
				c.Close()
			}
			leaves[survivor].down.Store(true)
			if c, err := s.DialContext(context.Background(), N.NetworkTCP, M.ParseSocksaddr("same-target.example:443")); err == nil {
				c.Close()
				t.Fatal("all down must fail closed")
			}
		})
	}
}
func TestOpenBoxLoadBalanceClosePreservesExistingAndCancellation(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	c, tag := balanceDial(t, s)
	defer c.Close()
	var peer net.Conn
	for _, leaf := range leaves {
		if leaf.tag == tag {
			peer = <-leaf.peers
		}
	}
	defer peer.Close()
	s.Close()
	done := make(chan error, 1)
	go func() { _, err := c.Write([]byte("alive")); done <- err }()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(peer, buf); err != nil || string(buf) != "alive" {
		t.Fatal(err, string(buf))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.DialContext(context.Background(), N.NetworkTCP, M.ParseSocksaddr("example.org:443")); err == nil {
		t.Fatal("closed group dialled")
	}
	s2, _ := balanceFixture(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s2.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddr("example.org:443")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, m := range s2.Status() {
		if m.Active != 0 || m.Healthy != nil {
			t.Fatal("cancel changed health", m)
		}
	}
}
func TestOpenBoxLoadBalanceBoundsAndRecovery(t *testing.T) {
	s, leaves := balanceFixture(t, 10)
	for _, leaf := range leaves {
		leaf.dial = func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := s.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddr("example.org:443")); err == nil {
		t.Fatal("black holes passed")
	}
	if time.Since(start) > time.Second {
		t.Fatal("unbounded dial")
	}
	for _, m := range s.Status() {
		if m.Active != 0 {
			t.Fatal("failed dial retained a reservation")
		}
	}
	// A new successful health result admits a recovered node without rebuilding.
	leaves[0].dial = nil
	s.access.Lock()
	s.members[0].failed[0] = time.Time{}
	s.members[0].checked = time.Now()
	s.members[0].state = balanceHealthy
	s.access.Unlock()
	c, tag := balanceDial(t, s)
	defer c.Close()
	if tag != leaves[0].tag {
		t.Fatal(tag)
	}
}

func TestOpenBoxLoadBalanceHealthySurvivorGetsRemainingBudget(t *testing.T) {
	s, leaves := balanceFixture(t, 64)
	for i := 1; i < len(s.members); i++ {
		s.members[i].checked = time.Now()
		s.members[i].state = balanceDown
	}
	leaves[0].dial = func(ctx context.Context) (net.Conn, error) {
		select {
		case <-time.After(20 * time.Millisecond):
			a, b := net.Pipe()
			leaves[0].peers <- b
			return a, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c, err := s.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddr("same-target.example:443"))
	if err != nil {
		t.Fatalf("excluded nodes consumed survivor dial budget: %v", err)
	}
	c.Close()
}

// Adding healthy nodes must not shorten each transport's handshake allowance.
// With 64 candidates the old division gave each only 7ms of a 500ms deadline,
// rejecting every healthy 80ms handshake and marking the whole pool as failed.
func TestOpenBoxLoadBalanceLargePoolKeepsHandshakeBudget(t *testing.T) {
	for _, count := range []int{2, 10, 58, 64} {
		for _, network := range []string{N.NetworkTCP, N.NetworkUDP} {
			t.Run(fmt.Sprintf("%s/%d", network, count), func(t *testing.T) {
				s, leaves := balanceFixture(t, count)
				for _, leaf := range leaves {
					leaf := leaf
					leaf.dial = func(ctx context.Context) (net.Conn, error) {
						select {
						case <-time.After(80 * time.Millisecond):
							a, b := net.Pipe()
							leaf.peers <- b
							return a, nil
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					leaf.packet = func(ctx context.Context) (net.PacketConn, error) {
						select {
						case <-time.After(80 * time.Millisecond):
							return net.ListenPacket("udp", "127.0.0.1:0")
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				defer cancel()
				var conn io.Closer
				var err error
				if network == N.NetworkTCP {
					conn, err = s.DialContext(ctx, network, M.ParseSocksaddr("same-target.example:443"))
				} else {
					conn, err = s.ListenPacket(ctx, M.ParseSocksaddr("same-target.example:443"))
				}
				if err != nil {
					t.Fatalf("%d healthy members lost their handshake budget: %v", count, err)
				}
				conn.Close()
				for _, status := range s.Status() {
					if status.DialFailedAt != 0 || status.Active != 0 {
						t.Fatalf("healthy handshake polluted pool state: %+v", status)
					}
				}
			})
		}
	}
}

func TestOpenBoxLoadBalancePrefersConfirmedHealthyOverUnknown(t *testing.T) {
	s, _ := balanceFixture(t, 10)
	s.members[9].state = balanceHealthy
	s.members[9].active[0] = 3
	i, _, _ := s.reserve(N.NetworkTCP, nil)
	if i != 9 {
		t.Fatalf("untested idle node displaced a known healthy node: %d", i)
	}
	s.release(i, N.NetworkTCP, false)
}

func TestOpenBoxLoadBalanceHedgesStalledTransport(t *testing.T) {
	for _, network := range []string{N.NetworkTCP, N.NetworkUDP} {
		t.Run(network, func(t *testing.T) {
			s, leaves := balanceFixture(t, 2)
			cancelled := make(chan struct{})
			leaves[0].dial = func(ctx context.Context) (net.Conn, error) {
				<-ctx.Done()
				close(cancelled)
				return nil, ctx.Err()
			}
			leaves[0].packet = func(ctx context.Context) (net.PacketConn, error) {
				<-ctx.Done()
				close(cancelled)
				return nil, ctx.Err()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
			defer cancel()
			start := time.Now()
			var conn io.Closer
			var err error
			if network == N.NetworkTCP {
				conn, err = s.DialContext(ctx, network, M.ParseSocksaddr("same-target.example:443"))
			} else {
				conn, err = s.ListenPacket(ctx, M.ParseSocksaddr("same-target.example:443"))
			}
			if err != nil {
				t.Fatalf("stalled first member blocked healthy second: %v", err)
			}
			conn.Close()
			if time.Since(start) > 650*time.Millisecond {
				t.Fatal("waited for the stalled member's full deadline")
			}
			select {
			case <-cancelled:
			case <-time.After(time.Second):
				t.Fatal("losing attempt was not cancelled")
			}
			for _, status := range s.Status() {
				if status.Active != 0 || status.DialFailedAt != 0 {
					t.Fatalf("hedging leaked or penalized cancellation: %+v", status)
				}
			}
		})
	}
}

func TestOpenBoxLoadBalanceBoundsSpeculativeConcurrency(t *testing.T) {
	s, leaves := balanceFixture(t, 64)
	var running, peak atomic.Int32
	var done sync.WaitGroup
	for _, leaf := range leaves {
		leaf.dial = func(ctx context.Context) (net.Conn, error) {
			done.Add(1)
			defer done.Done()
			active := running.Add(1)
			defer running.Add(-1)
			for previous := peak.Load(); active > previous && !peak.CompareAndSwap(previous, active); previous = peak.Load() {
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	if conn, err := s.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddr("same-target.example:443")); err == nil {
		conn.Close()
		t.Fatal("blackhole succeeded")
	}
	done.Wait()
	if peak.Load() < 2 || peak.Load() > 4 || running.Load() != 0 {
		t.Fatalf("unexpected speculative concurrency: peak=%d running=%d", peak.Load(), running.Load())
	}
	for _, status := range s.Status() {
		if status.Active != 0 || status.DialFailedAt != 0 {
			t.Fatalf("cancelled speculative dial changed member state: %+v", status)
		}
	}
}

func TestOpenBoxLoadBalanceClosesSuccessfulLosingAttempt(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	ready := make(chan struct{})
	for i, leaf := range leaves {
		i, leaf := i, leaf
		leaf.dial = func(context.Context) (net.Conn, error) {
			if i == 0 {
				<-ready
			} else {
				close(ready)
			}
			a, b := net.Pipe()
			leaf.peers <- b
			return a, nil
		}
	}
	c, _ := balanceDial(t, s)
	c.Close()
	for _, leaf := range leaves {
		select {
		case peer := <-leaf.peers:
			peer.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("successful losing transport was not closed: %v", err)
			}
			peer.Close()
		case <-time.After(time.Second):
			t.Fatal("expected both overlapping handshakes")
		}
	}
	for _, status := range s.Status() {
		if status.Active != 0 || status.DialFailedAt != 0 {
			t.Fatalf("successful losing attempt leaked state: %+v", status)
		}
	}
}
func TestOpenBoxLoadBalanceUDPAssociationAndClose(t *testing.T) {
	s, _ := balanceFixture(t, 10)
	var connections []net.PacketConn
	for i := 0; i < 10; i++ {
		c, err := s.ListenPacket(context.Background(), M.ParseSocksaddr("example.org:443"))
		if err != nil {
			t.Fatal(err)
		}
		connections = append(connections, c)
	}
	for _, m := range s.Status() {
		if m.Active != 1 {
			t.Fatal("UDP sessions concentrated", m)
		}
	}
	for _, c := range connections {
		c.Close()
		c.Close()
	}
	for _, m := range s.Status() {
		if m.Active != 0 {
			t.Fatal("UDP reservation leak", m)
		}
	}
}

func TestOpenBoxLoadBalanceUDPExcludesKnownDownMembers(t *testing.T) {
	s, _ := balanceFixture(t, 10)
	for i := range s.members {
		s.members[i].checked = time.Now()
		s.members[i].state = balanceDown
		if i == 9 {
			s.members[i].state = balanceHealthy
		}
	}
	c, err := s.ListenPacket(context.Background(), M.ParseSocksaddr("example.org:443"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i, status := range s.Status() {
		if (i == 9 && status.Active != 1) || (i != 9 && status.Active != 0) {
			t.Fatal("UDP selected an unhealthy node", status)
		}
	}
}

// Compile-time check that packet routing never flattens balancing into one node.
func TestOpenBoxLoadBalanceNotFlattened(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	if _, ok := any(s).(adapter.OutboundGroup); ok {
		t.Fatal("router will bypass the balancing dialer")
	}
}

func TestOpenBoxLoadBalanceTargetFailureDoesNotDisablePool(t *testing.T) {
	s, leaves := balanceFixture(t, 3)
	for _, leaf := range leaves {
		leaf.down.Store(true)
	}
	_, _ = s.DialContext(context.Background(), N.NetworkTCP, M.ParseSocksaddr("broken-target.example:443"))
	// The next target can be reached even during the temporary dial cooldown.
	for _, leaf := range leaves {
		leaf.down.Store(false)
	}
	c, _ := balanceDial(t, s)
	defer c.Close()
}

func TestOpenBoxLoadBalanceHealthStateAndFreshRecovery(t *testing.T) {
	s, _ := balanceFixture(t, 2)
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	sample := func(offset int, ok bool) urltest.ProbeResult {
		r := urltest.ProbeResult{Time: base.Add(time.Duration(offset) * time.Second), Delay: 12}
		if !ok {
			r.Err = errors.New("unavailable")
			r.Delay = 0
		}
		return r
	}
	s.finishCheck(0, sample(0, true), base)
	if s.members[0].state != balanceHealthy || s.members[0].nextCheck.Sub(base) != time.Minute {
		t.Fatal(s.Status())
	}
	s.finishCheck(0, sample(1, false), base.Add(time.Second))
	if s.members[0].state != balanceHealthy || s.members[0].failures != 1 || s.members[0].nextCheck.Sub(base.Add(time.Second)) != 5*time.Second {
		t.Fatal(s.Status())
	}
	s.finishCheck(0, sample(2, false), base.Add(2*time.Second))
	if s.members[0].state != balanceDown {
		t.Fatal(s.Status())
	}
	// Even after the old interval has elapsed, a confirmed failure is excluded.
	s.members[0].checked = base.Add(-24 * time.Hour)
	i, _, _ := s.reserve(N.NetworkTCP, nil)
	if i != 1 {
		t.Fatal("old failure expired into the pool", s.Status())
	}
	s.release(i, N.NetworkTCP, false)
	s.finishCheck(0, sample(3, true), base.Add(3*time.Second))
	if s.members[0].state != balanceRecovering || s.members[0].successes != 1 || *s.Status()[0].Healthy {
		t.Fatal(s.Status())
	}
	cached := sample(3, true)
	cached.Reused = true
	s.finishCheck(0, cached, base.Add(9*time.Second))
	if s.members[0].state != balanceRecovering || s.members[0].successes != 1 {
		t.Fatal("cached success counted twice", s.Status())
	}
	s.finishCheck(0, sample(4, false), base.Add(10*time.Second))
	if s.members[0].state != balanceDown || s.members[0].successes != 0 {
		t.Fatal("flapping member admitted", s.Status())
	}
	s.finishCheck(0, sample(5, true), base.Add(11*time.Second))
	s.finishCheck(0, sample(6, true), base.Add(12*time.Second))
	if s.members[0].state != balanceHealthy || !*s.Status()[0].ProbeHealthy || *s.Status()[0].Healthy {
		t.Fatal(s.Status())
	}
}

func TestOpenBoxLoadBalanceDownNeverFallsBackUntilRecovery(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	s.members[0].state = balanceDown
	s.members[0].checked = time.Now().Add(-48 * time.Hour)
	s.members[0].failed[0] = time.Now().Add(-48 * time.Hour)
	for _, network := range []string{N.NetworkTCP, N.NetworkUDP} {
		if _, member, _ := s.reserve(network, nil); member != nil {
			t.Fatal("confirmed down member selected", s.Status())
		}
	}
	s.members[0].state = balanceRecovering
	if _, member, _ := s.reserve(N.NetworkTCP, nil); member != nil {
		t.Fatal("unconfirmed recovery selected")
	}
}

func TestOpenBoxLoadBalanceStalePassAndCancellationDoNotConfirmRecovery(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	base := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	s.members[0].state = balanceDown
	s.members[0].failed[0] = base.Add(2 * time.Second)
	s.finishCheck(0, urltest.ProbeResult{Time: base.Add(time.Second), Delay: 5}, base.Add(3*time.Second))
	if s.members[0].state != balanceDown || !s.members[0].checked.IsZero() {
		t.Fatal("pre-failure pass readmitted member", s.Status())
	}
	s.finishCheck(0, urltest.ProbeResult{Time: base.Add(4 * time.Second), Err: context.Canceled}, base.Add(4*time.Second))
	if s.members[0].failures != 0 || s.members[0].successes != 0 || !s.members[0].checked.IsZero() {
		t.Fatal("cancellation changed health", s.Status())
	}
	s.finishCheck(0, urltest.ProbeResult{Time: base.Add(5 * time.Second), Delay: 5}, base.Add(5*time.Second))
	if s.members[0].state != balanceRecovering || s.members[0].failed[0].IsZero() {
		t.Fatal("cleared dial failure before confirmed recovery", s.Status())
	}
	s.finishCheck(0, urltest.ProbeResult{Time: base.Add(6 * time.Second), Delay: 5}, base.Add(6*time.Second))
	if s.members[0].state != balanceHealthy || !s.members[0].failed[0].IsZero() {
		t.Fatal(s.Status())
	}
}

func TestOpenBoxLoadBalanceRecoveryWithinFailureMillisecond(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	m := &s.members[0]
	base := time.Now().Truncate(time.Millisecond)
	m.state, m.checked, m.failed[0] = balanceDown, base, base.Add(100*time.Microsecond)
	pass := urltest.ProbeResult{Time: base.Add(500 * time.Microsecond), Delay: 1}
	for _, started := range []time.Time{time.Time{}, base, m.failed[0], pass.Time.Add(time.Microsecond)} {
		pass.StartedAt = started
		s.finishCheck(0, pass, pass.Time)
		if m.state != balanceDown || !m.checked.Equal(base) {
			t.Fatal("accepted an ambiguous, stale or invalid start", started)
		}
	}
	pass.StartedAt = base.Add(300 * time.Microsecond)
	s.finishCheck(0, pass, pass.Time)
	pass.Reused = true
	s.finishCheck(0, pass, pass.Time)
	if m.state != balanceRecovering || !m.checked.Equal(pass.Time) || m.successes != 1 {
		t.Fatal("same-millisecond pass must count exactly once", s.Status())
	}
	pass.StartedAt, pass.Time = base.Add(600*time.Microsecond), base.Add(900*time.Microsecond)
	s.finishCheck(0, pass, pass.Time)
	if m.state != balanceHealthy || !m.failed[0].IsZero() {
		t.Fatal("distinct confirmed pass failed to restore member", s.Status())
	}
}

func TestOpenBoxLoadBalanceSharedProbeCannotClearLaterTCPFailure(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	history := urltest.NewHistoryStorage()
	defer history.Close()
	const link = "http://test"
	var failedAt time.Time
	ctx := context.Background()
	owner := history.Probe(ctx, leaves[0].Tag(), link, time.Minute, false, func(context.Context) (uint16, error) {
		failedAt = time.Now()
		time.Sleep(2 * time.Millisecond) // Completion falls in a newer millisecond.
		return 20, nil
	})
	cached := history.Probe(urltest.WithNewerThan(ctx, failedAt), leaves[0].Tag(), link, time.Minute, true, func(context.Context) (uint16, error) {
		t.Fatal("ordinary completion-based reuse was lost")
		return 0, nil
	})
	if owner.Reused || !cached.Reused || owner.Time.UnixMilli() <= failedAt.UnixMilli() ||
		owner.StartedAt.IsZero() || owner.StartedAt.After(failedAt) || owner.StartedAt != cached.StartedAt {
		t.Fatal("expected a shared probe spanning the dial failure", owner, cached)
	}
	m := &s.members[0]
	m.state, m.failed[0], m.delay = balanceHealthy, failedAt, 100
	for _, result := range []urltest.ProbeResult{owner, cached} {
		s.finishCheck(0, result, time.Now())
		if m.failed[0] != failedAt || !m.checked.IsZero() || m.successes != 0 || m.delay != 100 {
			t.Fatalf("reused=%v: stale pass overwrote newer TCP failure", result.Reused)
		}
	}
	// A forced recheck must not keep returning that same pass indefinitely.
	recheck := urltest.WithProbeStartedAfter(urltest.WithNewerThan(ctx, failedAt), failedAt)
	fresh := history.Probe(recheck, leaves[0].Tag(), link, time.Minute, true, func(context.Context) (uint16, error) {
		return 15, nil
	})
	if fresh.Reused || !fresh.StartedAt.After(failedAt) {
		t.Fatal("recheck reused the pre-failure pass", fresh)
	}
	shared := history.Probe(recheck, leaves[0].Tag(), link, time.Minute, true, func(context.Context) (uint16, error) {
		t.Fatal("post-failure pass should remain reusable")
		return 0, nil
	})
	s.finishCheck(0, shared, time.Now())
	if !shared.Reused || !m.failed[0].IsZero() || !m.checked.Equal(fresh.Time) || m.successes != 1 {
		t.Fatal("fresh shared pass did not restore TCP health", shared)
	}
}

func TestOpenBoxLoadBalanceIndependentCheckSchedule(t *testing.T) {
	s, _ := balanceFixture(t, 3)
	now := time.Now().Truncate(time.Millisecond)
	s.members[0].checking = true // A slow in-flight probe never reserves another slot.
	s.members[1].nextCheck = now.Add(30 * time.Second)
	s.members[2].state = balanceDown
	s.members[2].nextCheck = now.Add(-time.Second)
	i, _ := s.reserveCheck(now)
	if i != 2 || !s.members[2].checking {
		t.Fatal("due recovery blocked by another member", i)
	}
	i, wait := s.reserveCheck(now)
	if i != -1 || wait != 30*time.Second {
		t.Fatal("duplicate probe or busy timer", i, wait)
	}
	// A repeated cached failure has no extra fall vote.
	r := urltest.ProbeResult{Time: now, Err: errors.New("down")}
	s.finishCheck(2, r, now)
	s.finishCheck(2, r, now.Add(time.Second))
	if s.members[2].failures != 1 || s.members[2].nextCheck.Sub(now) != 5*time.Second {
		t.Fatal(s.Status())
	}
	if s.checkInterval(&balanceMember{state: balanceHealthy}) != time.Minute || s.checkInterval(&balanceMember{state: balanceRecovering}) != 5*time.Second {
		t.Fatal("normal and recovery intervals were mixed")
	}
}

func TestOpenBoxLoadBalanceBusinessAllDownHasBoundedRecovery(t *testing.T) {
	for _, scoring := range []bool{false, true} {
		t.Run(fmt.Sprintf("scoring=%t", scoring), func(t *testing.T) {
			s, leaves, key := businessBalanceFixture(t, scoring)
			s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
			now := time.Now()
			for _, leaf := range leaves {
				s.business.record(key, leaf, now.Add(-70*time.Second), 0)
				s.business.record(key, leaf, now.Add(-65*time.Second), 0)
			}
			selection := balanceBusinessSelection{target: key, observe: true, choose: true}
			i, member, _ := s.reserveBusiness(N.NetworkTCP, nil, &selection, key.address)
			if member == nil || selection.choice != businessTrial || selection.lease == 0 {
				t.Fatal("no bounded recovery path for all business-down nodes", selection)
			}
			s.business.finishAttempt(key, member, selection.lease)
			s.release(i, N.NetworkTCP, false)
			next := balanceBusinessSelection{target: key, observe: true, choose: true}
			if _, again, _ := s.reserveBusiness(N.NetworkTCP, nil, &next, key.address); again != nil {
				t.Fatal("recovery retried without target cooldown")
			}
			s.business.record(key, member, time.Now(), 60*time.Millisecond)
			restored := balanceBusinessSelection{target: key, observe: true, choose: true}
			j, recovered, _ := s.reserveBusiness(N.NetworkTCP, nil, &restored, key.address)
			if recovered != member {
				t.Fatal("successful business recovery not admitted")
			}
			s.release(j, N.NetworkTCP, false)
			for k := range s.members {
				s.members[k].state = balanceDown
			}
			if _, bad, _ := s.reserveBusiness(N.NetworkTCP, nil, &restored, key.address); bad != nil {
				t.Fatal("business recovery bypassed confirmed generic failure")
			}
		})
	}
}

func TestOpenBoxLoadBalanceRepeatedHedgeStallSchedulesCheck(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	s.members[0].state, s.members[0].checked = balanceHealthy, time.Now()
	s.members[1].state, s.members[1].checked = balanceHealthy, time.Now()
	leaves[0].dial = func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
	for attempt := 0; attempt < 3; attempt++ {
		s.cursor = 0
		c, tag := balanceDial(t, s)
		if tag != "node-1" {
			t.Fatalf("expected healthy node-1 to win hedge on attempt %d, got %s", attempt, tag)
		}
		c.Close()
		if attempt < 2 && s.members[0].forceCheck {
			t.Fatalf("single/double stall should not force check early on attempt %d", attempt)
		}
	}
	s.access.Lock()
	forced := s.members[0].forceCheck
	s.access.Unlock()
	if !forced {
		t.Fatal("3 consecutive hedge stalls did not schedule forced recheck")
	}
}

func TestOpenBoxLoadBalanceDownInterruptsExistingConnections(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	now := time.Now().Truncate(time.Millisecond)
	s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 20}, now)
	s.finishCheck(1, urltest.ProbeResult{Time: now, Delay: 20}, now)
	s.cursor = 0
	c0, tag0 := balanceDial(t, s)
	defer c0.Close()
	c1, tag1 := balanceDial(t, s)
	defer c1.Close()
	if tag0 != "node-0" || tag1 != "node-1" {
		t.Fatalf("unexpected tags %s %s", tag0, tag1)
	}
	p0 := <-leaves[0].peers
	defer p0.Close()
	p1 := <-leaves[1].peers
	defer p1.Close()
	// Confirm node-0 down with 2 consecutive failures.
	s.finishCheck(0, urltest.ProbeResult{Time: now.Add(time.Second), Err: errors.New("down")}, now.Add(time.Second))
	s.finishCheck(0, urltest.ProbeResult{Time: now.Add(2 * time.Second), Err: errors.New("down")}, now.Add(2*time.Second))
	_ = p0.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := p0.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("down member connection was not interrupted: %v", err)
	}
	// Healthy node-1 connection remains open.
	done := make(chan error, 1)
	go func() { _, err := c1.Write([]byte("ok")); done <- err }()
	buf := make([]byte, 2)
	_ = p1.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadFull(p1, buf); err != nil || string(buf) != "ok" {
		t.Fatalf("healthy member connection was affected: %v %q", err, string(buf))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOpenBoxLoadBalanceTCPProbePreservesUDPFailure(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	now := time.Now().Truncate(time.Millisecond)
	s.members[0].state = balanceHealthy
	s.members[0].failed[0] = now
	s.members[0].failed[1] = now.Add(5 * time.Second)
	s.finishCheck(0, urltest.ProbeResult{Time: now.Add(2 * time.Second), Delay: 20}, now.Add(2*time.Second))
	if !s.members[0].failed[0].IsZero() {
		t.Fatal("fresh TCP probe did not clear TCP failure")
	}
	if s.members[0].failed[1].IsZero() {
		t.Fatal("HTTP TCP probe cleared newer UDP failure")
	}
}

func TestOpenBoxLoadBalanceDownBackoffAndScoredBusinessGate(t *testing.T) {
	s, leaves, key := businessBalanceFixture(t, true)
	now := time.Now()
	// Make node-2 a throttled 2 Mbps low-score node with fast 20ms first-byte response.
	s.members[2].delay = 250
	s.members[2].quality = urltest.ProbeQuality{Delay: 250, Jitter: 45, HasJitter: true}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 2, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	for _, ago := range []int{20, 8} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s.business.record(key, leaves[0], at, 200*time.Millisecond)
		s.business.record(key, leaves[1], at, 190*time.Millisecond)
		s.business.record(key, leaves[2], at, 20*time.Millisecond)
	}
	for range 6 {
		sel := balanceBusinessSelection{target: key, observe: true, choose: true}
		idx, member, _ := s.reserveBusiness(N.NetworkTCP, nil, &sel, key.address)
		if member == leaves[2] {
			t.Fatal("eliminated throttled node was chosen during normal load balancing")
		}
		defer s.release(idx, N.NetworkTCP, false)
	}
	// When node-0 and node-1 are in tried, node-2 still acts as fallback.
	fallbackSel := balanceBusinessSelection{target: key, observe: true, choose: true}
	idx, fbMember, _ := s.reserveBusiness(N.NetworkTCP, map[int]bool{0: true, 1: true}, &fallbackSel, key.address)
	if fbMember != leaves[2] {
		t.Fatalf("expected throttled node-2 as all-tried fallback, got %v", fbMember)
	}
	s.release(idx, N.NetworkTCP, false)

	// Policy 1 x Policy 3: if all qualified top-tier nodes flap (unstable, not yet down)
	// on a specific target, businessReliability can escape across tiers to healthy node-2.
	unstableKey := businessTarget{M.ParseSocksaddr("flapping-top-tier.example:443"), 4}
	for _, m := range []adapter.Outbound{leaves[0], leaves[1]} {
		s.business.record(unstableKey, m, now.Add(-15*time.Second), 50*time.Millisecond)
		s.business.record(unstableKey, m, now.Add(-12*time.Second), 0)
		s.business.record(unstableKey, m, now.Add(-9*time.Second), 50*time.Millisecond)
		s.business.record(unstableKey, m, now.Add(-6*time.Second), 0)
		s.business.record(unstableKey, m, now.Add(-3*time.Second), 50*time.Millisecond)
	}
	s.business.record(unstableKey, leaves[2], now.Add(-3*time.Second), 60*time.Millisecond)
	escapeSel := balanceBusinessSelection{target: unstableKey, observe: true, choose: true}
	escIdx, escMember, _ := s.reserveBusiness(N.NetworkTCP, nil, &escapeSel, unstableKey.address)
	if escMember != leaves[2] || escapeSel.choice != businessReliability {
		t.Fatalf("expected unstable top-tier nodes to escape to healthy fallback node-2, got %v (%v)", escMember, escapeSel.choice)
	}
	s.release(escIdx, N.NetworkTCP, false)

	// Confirmed down members back off exponentially after repeated down failures and reset on recovery.
	base := now.Truncate(time.Millisecond)
	s.members[2].state = balanceDown
	s.members[2].downStreak = 0
	s.finishCheck(2, urltest.ProbeResult{Time: base.Add(time.Second), Err: errors.New("down")}, base.Add(time.Second))
	if got := s.checkInterval(&s.members[2]); got != 5*time.Second {
		t.Fatalf("first down check interval = %v, want 5s", got)
	}
	s.finishCheck(2, urltest.ProbeResult{Time: base.Add(6 * time.Second), Err: errors.New("down")}, base.Add(6*time.Second))
	if got := s.checkInterval(&s.members[2]); got != 10*time.Second {
		t.Fatalf("second down check interval = %v, want 10s", got)
	}
	s.finishCheck(2, urltest.ProbeResult{Time: base.Add(16 * time.Second), Delay: 30}, base.Add(16*time.Second))
	if s.members[2].downStreak != 0 || s.checkInterval(&s.members[2]) != 5*time.Second {
		t.Fatalf("recovering member did not reset downStreak: %+v", s.members[2])
	}
}

func TestOpenBoxLoadBalanceExcludesUnmeasuredFromMainPoolAndAllowsEscape(t *testing.T) {
	s, leaves := balanceFixture(t, 5)
	s.history = urltest.NewHistoryStorage()
	s.bandwidthEnabled = true
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	now := time.Now()
	delays := []uint32{155, 165, 94, 374, 25}
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = delays[i]
		s.members[i].quality = urltest.ProbeQuality{Delay: float64(delays[i]), Jitter: 5, HasJitter: true}
	}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 240, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 160, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.history.Bandwidth().SetFailed(map[string]urltest.BandwidthSample{
		"node-4": {At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Seed fast first-byte responses on unmeasured node-2 and failed-bw node-4.
	perfKey := businessTarget{M.ParseSocksaddr("lb-unmeasured.example:443"), 4}
	for _, ago := range []int{20, 8} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s.business.record(perfKey, leaves[0], at, 200*time.Millisecond)
		s.business.record(perfKey, leaves[1], at, 190*time.Millisecond)
		s.business.record(perfKey, leaves[2], at, 20*time.Millisecond)
		s.business.record(perfKey, leaves[4], at, 15*time.Millisecond)
	}
	for range 12 {
		sel := balanceBusinessSelection{target: perfKey, observe: true, choose: true}
		idx, member, _ := s.reserveBusiness(N.NetworkTCP, nil, &sel, perfKey.address)
		if member != leaves[0] && member != leaves[1] {
			t.Fatalf("unmeasured or failed-bw node leaked into main LoadBalance pool: %v (%v)", member, sel.choice)
		}
		s.release(idx, N.NetworkTCP, false)
	}

	// If both measured nodes flap (unstable) on a target, reliability escape must rescue
	// via unmeasured node-2/node-3 ahead of failed-bw node-4 (even with cursor pointing at node-4).
	flapKey := businessTarget{M.ParseSocksaddr("lb-flap-escape.example:443"), 4}
	for _, m := range []adapter.Outbound{leaves[0], leaves[1]} {
		s.business.record(flapKey, m, now.Add(-15*time.Second), 50*time.Millisecond)
		s.business.record(flapKey, m, now.Add(-12*time.Second), 0)
		s.business.record(flapKey, m, now.Add(-9*time.Second), 50*time.Millisecond)
		s.business.record(flapKey, m, now.Add(-6*time.Second), 0)
		s.business.record(flapKey, m, now.Add(-3*time.Second), 50*time.Millisecond)
	}
	s.cursor = 4
	escSel := balanceBusinessSelection{target: flapKey, observe: true, choose: true}
	escIdx, escMember, _ := s.reserveBusiness(N.NetworkTCP, nil, &escSel, flapKey.address)
	if (escMember != leaves[2] && escMember != leaves[3]) || escSel.choice != businessReliability {
		t.Fatalf("expected unstable measured nodes to escape to unmeasured ahead of failed-bw, got %v (%v)", escMember, escSel.choice)
	}
	s.release(escIdx, N.NetworkTCP, false)

	// When all measured nodes go down, unmeasured nodes take over (skipping failed-bw node-4).
	s.members[0].state = balanceDown
	s.members[1].state = balanceDown
	for range 4 {
		idx, member, _ := s.reserve(N.NetworkTCP, nil)
		if member == leaves[4] || member == nil {
			t.Fatalf("expected unmeasured fallback ahead of failed-bw when measured nodes are down, got %v", member)
		}
		s.release(idx, N.NetworkTCP, false)
	}

	// When unmeasured nodes also go down, failed-bw node-4 still acts as last-resort fallback.
	s.members[2].state = balanceDown
	s.members[3].state = balanceDown
	idx, lastMember, _ := s.reserve(N.NetworkTCP, nil)
	if lastMember != leaves[4] {
		t.Fatalf("expected failed-bw node-4 as last-resort fallback, got %v", lastMember)
	}
	s.release(idx, N.NetworkTCP, false)
}

func TestOpenBoxLoadBalanceEscapeUsesScoreWeightGradientAndSevereSlowEscape(t *testing.T) {
	s, leaves := balanceFixture(t, 5)
	s.history = urltest.NewHistoryStorage()
	s.bandwidthEnabled = true
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	now := time.Now()
	// node-0, node-1: qualified top-tier measured nodes (score ~99, ~98)
	// node-2: unmeasured high-score node (40ms / 2ms -> 96 pts, w=4.54, 2/4.54=0.44 < 1.40)
	// node-3: unmeasured low-score node (650ms / 120ms -> 36 pts, w=1.19, 2/1.19=1.68 >= 1.40)
	// node-4: failed-bw node (15ms / 2ms -> excluded while non-failed escape exists)
	qualities := []urltest.ProbeQuality{
		{Delay: 30, Jitter: 2, HasJitter: true},
		{Delay: 40, Jitter: 3, HasJitter: true},
		{Delay: 40, Jitter: 2, HasJitter: true},
		{Delay: 650, Jitter: 120, HasJitter: true},
		{Delay: 15, Jitter: 2, HasJitter: true},
	}
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = uint32(qualities[i].Delay)
		s.members[i].quality = qualities[i]
	}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 220, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.history.Bandwidth().SetFailed(map[string]urltest.BandwidthSample{
		"node-4": {At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Make both qualified nodes flap on flapKey, and give them external background load
	// so escape candidates compete by graded weights (not flat 1.0).
	flapKey := businessTarget{M.ParseSocksaddr("lb-escape-gradient.example:443"), 4}
	for _, m := range []adapter.Outbound{leaves[0], leaves[1]} {
		s.business.record(flapKey, m, now.Add(-15*time.Second), 50*time.Millisecond)
		s.business.record(flapKey, m, now.Add(-12*time.Second), 0)
		s.business.record(flapKey, m, now.Add(-9*time.Second), 50*time.Millisecond)
		s.business.record(flapKey, m, now.Add(-6*time.Second), 0)
		s.business.record(flapKey, m, now.Add(-3*time.Second), 50*time.Millisecond)
	}
	// Reserve 2 active conns on both escape candidates and 6 on qualified nodes:
	// node-0 cost = 7/5.0 = 1.40. node-2 (score 70, w=2.37) has ratio 2/2.37 = 0.84 < 1.40 (eligible!),
	// while node-3 (score 34, w=1.16) has ratio 2/1.16 = 1.73 >= 1.40 (filtered out by gradient!).
	for range 6 {
		s.history.Bandwidth().Reserve("node-0", []string{"ext"})
		s.history.Bandwidth().Reserve("node-1", []string{"ext"})
	}
	for range 2 {
		s.history.Bandwidth().Reserve("node-2", []string{"ext"})
		s.history.Bandwidth().Reserve("node-3", []string{"ext"})
	}
	s.cursor = 3 // point cursor at low-score node-3 to verify score gradient wins
	escSel := balanceBusinessSelection{target: flapKey, observe: true, choose: true}
	escIdx, escMember, _ := s.reserveBusiness(N.NetworkTCP, nil, &escSel, flapKey.address)
	if escMember != leaves[2] || escSel.choice != businessReliability {
		t.Fatalf("expected graded escape weight to prefer high-score node-2 over low-score node-3/failed node-4, got %v (%v)", escMember, escSel.choice)
	}
	s.release(escIdx, N.NetworkTCP, false)

	// Severe-slow escape on LoadBalance: when all qualified nodes are stably >= 1500ms slow
	// on slowKey, LB opens the escape tier and promotes fast lower-score measured node-2.
	s2, leaves2 := balanceFixture(t, 3)
	s2.history = urltest.NewHistoryStorage()
	s2.bandwidthEnabled = true
	s2.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	for i := range s2.members {
		s2.members[i].state = balanceHealthy
		s2.members[i].checked = now
		s2.members[i].delay = 50
		s2.members[i].quality = urltest.ProbeQuality{Delay: 50, Jitter: 5, HasJitter: true}
	}
	s2.members[2].delay = 250
	s2.members[2].quality = urltest.ProbeQuality{Delay: 250, Jitter: 45, HasJitter: true}
	s2.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000}, // eliminated from normal pool (gap > 25)
	})
	slowKey := businessTarget{M.ParseSocksaddr("lb-severe-slow.example:443"), 4}
	for _, ago := range []int{25, 10} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s2.business.record(slowKey, leaves2[0], at, 1800*time.Millisecond)
		s2.business.record(slowKey, leaves2[1], at, 1750*time.Millisecond)
		s2.business.record(slowKey, leaves2[2], at, 70*time.Millisecond)
	}
	slowSel := balanceBusinessSelection{target: slowKey, observe: true, choose: true}
	slowIdx, slowMember, _ := s2.reserveBusiness(N.NetworkTCP, nil, &slowSel, slowKey.address)
	if slowMember != leaves2[2] || slowSel.choice != businessPerformance {
		t.Fatalf("expected severe-slow LoadBalance top tier to promote fast node-2, got %v (%v)", slowMember, slowSel.choice)
	}
	s2.release(slowIdx, N.NetworkTCP, false)
	// Unrelated targets must still exclude low-score node-2 from the normal pool.
	normalKey := businessTarget{M.ParseSocksaddr("lb-normal.example:443"), 4}
	for range 6 {
		nSel := balanceBusinessSelection{target: normalKey, observe: true, choose: true}
		nIdx, nMember, _ := s2.reserveBusiness(N.NetworkTCP, nil, &nSel, normalKey.address)
		if nMember == leaves2[2] {
			t.Fatal("low-score node-2 leaked into unrelated normal LB traffic")
		}
		s2.release(nIdx, N.NetworkTCP, false)
	}

	// Severe-slow cascade across tiers: when qualified Tier 2 nodes AND low-score
	// measured Tier 2 node are ALL stably >= 1500ms slow, escape must descend to
	// healthy Tier 1 (unmeasured) while still excluding Tier 0 (download-failed).
	s3, leaves3 := balanceFixture(t, 5)
	s3.history = urltest.NewHistoryStorage()
	s3.bandwidthEnabled = true
	s3.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	for i := range s3.members {
		s3.members[i].state = balanceHealthy
		s3.members[i].checked = now
		s3.members[i].delay = 50
		s3.members[i].quality = urltest.ProbeQuality{Delay: 50, Jitter: 5, HasJitter: true}
	}
	s3.members[2].delay = 250
	s3.members[2].quality = urltest.ProbeQuality{Delay: 250, Jitter: 45, HasJitter: true}
	s3.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s3.history.Bandwidth().SetFailed(map[string]urltest.BandwidthSample{
		"node-4": {At: now.UnixMilli(), PeriodMs: 7200000},
	})
	cascadeKey := businessTarget{M.ParseSocksaddr("lb-severe-cascade.example:443"), 4}
	for _, ago := range []int{25, 10} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s3.business.record(cascadeKey, leaves3[0], at, 1900*time.Millisecond)
		s3.business.record(cascadeKey, leaves3[1], at, 1850*time.Millisecond)
		s3.business.record(cascadeKey, leaves3[2], at, 1800*time.Millisecond)
		s3.business.record(cascadeKey, leaves3[3], at, 60*time.Millisecond)
		s3.business.record(cascadeKey, leaves3[4], at, 20*time.Millisecond)
	}
	cascSel := balanceBusinessSelection{target: cascadeKey, observe: true, choose: true}
	cascIdx, cascMember, _ := s3.reserveBusiness(N.NetworkTCP, nil, &cascSel, cascadeKey.address)
	if cascMember != leaves3[3] || cascSel.choice != businessPerformance {
		t.Fatalf("expected severe-slow cascade across all Tier 2 nodes to admit unmeasured node-3 (skipping failed-bw node-4), got %v (%v)", cascMember, cascSel.choice)
	}
	s3.release(cascIdx, N.NetworkTCP, false)
}

func TestOpenBoxLoadBalanceHedgePreservesBest25FloorAndFallsBackCleanly(t *testing.T) {
	s, leaves := balanceFixture(t, 5)
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.bandwidthEnabled = true
	now := time.Now()
	// node-0: 100 pts (qualified, floor = 75)
	// node-1: 89 pts (qualified >= 75)
	// node-2: 70 pts (below floor 75, would wrongly pass if floor collapsed to 89-25=64!)
	// node-3: 96 pts unmeasured (Tier 1)
	// node-4: 70 pts download-failed (Tier 0)
	qualities := []urltest.ProbeQuality{
		{Delay: 30, Jitter: 2, HasJitter: true},
		{Delay: 200, Jitter: 35, HasJitter: true},
		{Delay: 260, Jitter: 50, HasJitter: true},
		{Delay: 35, Jitter: 2, HasJitter: true},
		{Delay: 15, Jitter: 1, HasJitter: true},
	}
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = uint32(qualities[i].Delay)
		s.members[i].quality = qualities[i]
	}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-2": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	s.history.Bandwidth().SetFailed(map[string]urltest.BandwidthSample{
		"node-4": {At: now.UnixMilli(), PeriodMs: 7200000},
	})

	// Give qualified peer node-1 heavy existing load while low-score node-2 is completely idle;
	// if the best-25 floor collapsed when node-0 entered tried, idle node-2 would steal attempt 2.
	for range 5 {
		s.history.Bandwidth().Reserve("node-1", []string{"ext"})
	}
	defer func() {
		for range 5 {
			s.history.Bandwidth().Release("node-1", []string{"ext"})
		}
	}()

	// Attempt 1 (node-0) stalls past 200ms hedge stagger; Attempt 2 MUST pick node-1 (89), never node-2 (67)/node-3/node-4.
	leaves[0].dial = func(ctx context.Context) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	leaves[1].dial = func(ctx context.Context) (net.Conn, error) {
		select {
		case <-time.After(15 * time.Millisecond):
			a, b := net.Pipe()
			leaves[1].peers <- b
			return a, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s.cursor = 0
	conn, tag := balanceDial(t, s)
	conn.Close()
	if tag != "node-1" {
		t.Fatalf("hedge attempt collapsed best-25 floor and picked %s instead of qualified peer node-1", tag)
	}

	// Direct reserve progression once all qualified nodes are tried:
	// tried={0,1} -> node-2 (lower-score Tier 2) -> tried={0,1,2} -> node-3 (Tier 1) -> tried={0,1,2,3} -> node-4 (Tier 0).
	for _, tc := range []struct {
		tried map[int]bool
		want  int
	}{
		{map[int]bool{0: true}, 1},
		{map[int]bool{0: true, 1: true}, 2},
		{map[int]bool{0: true, 1: true, 2: true}, 3},
		{map[int]bool{0: true, 1: true, 2: true, 3: true}, 4},
	} {
		s.cursor = 2
		idx, member, _ := s.reserve(N.NetworkTCP, tc.tried)
		if idx != tc.want || member == nil {
			t.Fatalf("tried=%v picked idx=%d (%v), want %d", tc.tried, idx, member, tc.want)
		}
		s.release(idx, N.NetworkTCP, false)
	}
}

func TestOpenBoxLoadBalanceLargeGroupAntiStarvationFreshWindow(t *testing.T) {
	s, _ := balanceFixture(t, 300)
	s.interval = 60 * time.Second
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.bandwidthEnabled = true
	now := time.Now()
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now.Add(-10 * time.Second)
		s.members[i].delay = 260
		s.members[i].quality = urltest.ProbeQuality{Delay: 260, Jitter: 50, HasJitter: true}
	}
	// Head node-0 was probed 150s ago (> 2*60s = 120s) while waiting in a 300-node sweep,
	// with zero probe/dial failures. Dynamic freshWindow must keep its 98-pt quality active.
	s.members[0].checked = now.Add(-150 * time.Second)
	s.members[0].delay = 30
	s.members[0].quality = urltest.ProbeQuality{Delay: 30, Jitter: 2, HasJitter: true}
	samples := map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 300, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 10, At: now.UnixMilli(), PeriodMs: 7200000},
	}
	s.history.Bandwidth().Replace(samples)

	if !s.BandwidthHealthy("node-0") {
		t.Fatal("large-group dynamic freshWindow falsely marked healthy 150s-old head node unhealthy")
	}
	for range 8 {
		idx, _, _ := s.reserve(N.NetworkTCP, nil)
		if idx != 0 {
			t.Fatalf("large-group starvation dropped head node-0 and picked idx=%d", idx)
		}
		s.release(idx, N.NetworkTCP, false)
	}

	// Real dial failure immediately excludes node-0 (never sheltered by expanded freshWindow).
	s.members[0].failed[0] = now
	if s.BandwidthHealthy("node-0") {
		t.Fatal("dial-failed head node stayed healthy under expanded freshWindow")
	}
	idx, _, _ := s.reserve(N.NetworkTCP, nil)
	if idx != 1 {
		t.Fatalf("expected dial-failed node-0 to be skipped for node-1, got idx=%d", idx)
	}
	s.release(idx, N.NetworkTCP, false)

	// Real probe failure (balanceDown) immediately excludes node-0 as well.
	s.members[0].failed[0] = time.Time{}
	s.members[0].state = balanceDown
	if s.BandwidthHealthy("node-0") {
		t.Fatal("confirmed down head node stayed healthy under expanded freshWindow")
	}
}

func TestOpenBoxLoadBalanceColdStart15NodesRealConnectionsMultiSiteConvergence(t *testing.T) {
	// Real cold-start test: ZERO manual s.business.record() calls.
	// Run unscored and scored 15-node pools concurrently so they share one 5.1s spacing wait.
	runMode := func(t *testing.T, scoring bool) {
		t.Helper()
		s, leaves := balanceFixture(t, 15)
		s.business = newBusinessPreference(&option.BusinessPreferenceOptions{
			ReliabilityHalfLifeMinutes: 60,
			PerformanceTTLSeconds:      60,
		}, 0)
		s.history = urltest.NewHistoryStorage()
		t.Cleanup(func() { s.history.Close() })
		s.bandwidthEnabled = scoring
		now := time.Now()
		samples := make(map[string]urltest.BandwidthSample, len(leaves))
		for i, leaf := range leaves {
			idx := i
			s.members[i].state = balanceHealthy
			s.members[i].checked = now
			s.members[i].delay = 40
			s.members[i].quality = urltest.ProbeQuality{Delay: 40, Jitter: 2, HasJitter: true}
			// Give all 15 nodes peer-tier bandwidth scores within 15 pts.
			samples[leaf.tag] = urltest.BandwidthSample{Mbps: 150, At: now.UnixMilli(), PeriodMs: 7200000}
			leaf.dialTarget = func(_ context.Context, dst M.Socksaddr) (net.Conn, error) {
				left, right := net.Pipe()
				go func() {
					defer right.Close()
					var b [1]byte
					if _, err := io.ReadFull(right, b[:]); err != nil {
						return
					}
					delay := 90 * time.Millisecond
					switch dst.Fqdn {
					case "aaa.cold.example":
						if idx == 3 {
							delay = 5 * time.Millisecond
						} else if idx == 7 {
							delay = 35 * time.Millisecond
						}
					case "bbb.cold.example":
						if idx == 11 {
							delay = 5 * time.Millisecond
						}
					}
					time.Sleep(delay)
					_, _ = right.Write([]byte{byte(idx)})
				}()
				return left, nil
			}
		}
		if scoring {
			s.history.Bandwidth().Replace(samples)
		}

		dialAndExchange := func(host string, hold bool) (net.Conn, string) {
			meta := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4, OutboundChain: []adapter.Outbound{s}}
			conn, err := s.DialContext(adapter.WithContext(context.Background(), meta), N.NetworkTCP, M.ParseSocksaddr(host+":443"))
			if err != nil {
				t.Fatalf("scoring=%t dial %s failed: %v", scoring, host, err)
			}
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := conn.Write([]byte{1}); err != nil {
				conn.Close()
				t.Fatalf("scoring=%t write %s failed: %v", scoring, host, err)
			}
			var reply [1]byte
			if _, err := io.ReadFull(conn, reply[:]); err != nil {
				conn.Close()
				t.Fatalf("scoring=%t read %s failed: %v", scoring, host, err)
			}
			tag := meta.OutboundChain[len(meta.OutboundChain)-1].Tag()
			if !hold {
				_ = conn.Close()
			}
			return conn, tag
		}

		// Round 1: cold concurrent wave across all 15 nodes for both sites (no synthetic record()).
		wave := func(host string) {
			var wg sync.WaitGroup
			conns := make([]net.Conn, 15)
			for i := 0; i < 15; i++ {
				i := i
				wg.Add(1)
				go func() {
					defer wg.Done()
					c, _ := dialAndExchange(host, true)
					conns[i] = c
				}()
			}
			wg.Wait()
			for _, c := range conns {
				if c != nil {
					_ = c.Close()
				}
			}
		}
		wave("aaa.cold.example")
		wave("bbb.cold.example")

		// Wait past the 5-second independent-flow spacing window.
		time.Sleep(5100 * time.Millisecond)

		// Round 2: collect 2nd spaced real observation across the 15-node pool.
		wave("aaa.cold.example")
		wave("bbb.cold.example")

		// Sequential traffic must now converge: aaa -> node-3, bbb -> node-11.
		for step := 0; step < 6; step++ {
			_, tagA := dialAndExchange("aaa.cold.example", false)
			if tagA != "node-3" {
				t.Fatalf("scoring=%t step=%d aaa.cold.example routed to %s, want node-3", scoring, step, tagA)
			}
			_, tagB := dialAndExchange("bbb.cold.example", false)
			if tagB != "node-11" {
				t.Fatalf("scoring=%t step=%d bbb.cold.example routed to %s, want node-11", scoring, step, tagB)
			}
		}

		status := s.BusinessPreferenceStatus(time.Now())
		if !status.HasBackup || !status.Ready || status.Performance == 0 || status.Last == nil || status.Last.Reason != businessPerformance {
			t.Fatalf("scoring=%t unexpected cold-start BP status: %+v", scoring, status)
		}

		// High-concurrency overflow: hold node-3 active on aaa.cold.example -> next concurrent
		// connection must spill over to 2nd-fastest healthy node-7 without losing winner node-3.
		held1, tag1 := dialAndExchange("aaa.cold.example", true)
		if tag1 != "node-3" {
			held1.Close()
			t.Fatalf("scoring=%t first held aaa conn routed to %s, want node-3", scoring, tag1)
		}
		held2, tag2 := dialAndExchange("aaa.cold.example", true)
		held1.Close()
		held2.Close()
		if tag2 != "node-7" {
			t.Fatalf("scoring=%t concurrent overflow aaa conn routed to %s, want 2nd-fastest node-7", scoring, tag2)
		}
		_, tagBack := dialAndExchange("aaa.cold.example", false)
		if tagBack != "node-3" {
			t.Fatalf("scoring=%t after overflow release, aaa conn routed to %s, want node-3", scoring, tagBack)
		}
	}

	var wg sync.WaitGroup
	for _, scoring := range []bool{false, true} {
		scoring := scoring
		wg.Add(1)
		go func() {
			defer wg.Done()
			runMode(t, scoring)
		}()
	}
	wg.Wait()
}

func TestOpenBoxLoadBalanceBusinessHasBackupRespectsScoreGating(t *testing.T) {
	s, _ := balanceFixture(t, 4)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.bandwidthEnabled = true
	now := time.Now()
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = 40
		s.members[i].quality = urltest.ProbeQuality{Delay: 40, Jitter: 2, HasJitter: true}
	}
	// Only 1 node has a bandwidth sample -> QualityScores collapses eligible set to 1 -> HasBackup must be false.
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	if st := s.BusinessPreferenceStatus(now); st.HasBackup {
		t.Fatalf("HasBackup lied true with only 1 measured node: %+v", st)
	}
	// Second node is within 25-pt LB main pool (e.g. gap 18 > 15-pt peer margin) -> still only 1 peer-tier candidate.
	s.members[1].delay = 320
	s.members[1].quality = urltest.ProbeQuality{Delay: 320, Jitter: 30, HasJitter: true}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 25, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	if st := s.BusinessPreferenceStatus(now); st.HasBackup {
		t.Fatalf("HasBackup lied true when #2 trailed by >15 pts: %+v", st)
	}
	// Bring node-1 within 15 pts of node-0 -> now >=2 real BP competitors exist.
	s.members[1].delay = 60
	s.members[1].quality = urltest.ProbeQuality{Delay: 60, Jitter: 5, HasJitter: true}
	s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
		"node-0": {Mbps: 250, At: now.UnixMilli(), PeriodMs: 7200000},
		"node-1": {Mbps: 150, At: now.UnixMilli(), PeriodMs: 7200000},
	})
	if st := s.BusinessPreferenceStatus(now); !st.HasBackup {
		t.Fatalf("HasBackup stayed false with 2 peer-tier measured nodes: %+v", st)
	}
}

func TestOpenBoxLoadBalanceHedgeWinnerObservesAndAttributesBusiness(t *testing.T) {
	s, leaves := balanceFixture(t, 3)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	now := time.Now()
	for i := range s.members {
		s.members[i].state = balanceHealthy
		s.members[i].checked = now
		s.members[i].delay = 30
	}
	key := businessTarget{M.ParseSocksaddr("hedge-attr.example:443"), 4}
	// Seed node-0 (stalls during dial, 40ms winner), node-1 (70ms 2nd fastest), node-2 (220ms slow).
	for _, ago := range []int{25, 10} {
		at := now.Add(-time.Duration(ago) * time.Second)
		s.business.record(key, leaves[0], at, 40*time.Millisecond)
		s.business.record(key, leaves[1], at, 70*time.Millisecond)
		s.business.record(key, leaves[2], at, 220*time.Millisecond)
	}
	// Attempt 1 selects node-0 (winner), which stalls > 200ms.
	// Attempt 2 (200ms hedge) rotates baseline to node-2, but hedge BP lookup redirects to node-1 (70ms < 220ms).
	leaves[0].dial = func(ctx context.Context) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for _, idx := range []int{1, 2} {
		idx := idx
		leaves[idx].dial = func(context.Context) (net.Conn, error) {
			left, right := net.Pipe()
			go func() {
				defer right.Close()
				var b [1]byte
				if _, err := io.ReadFull(right, b[:]); err == nil {
					_, _ = right.Write([]byte{byte(idx)})
				}
			}()
			return left, nil
		}
	}
	// Point cursor at 1 so Attempt 1 (baseline=node-1, winner=node-0) advances cursor to 2;
	// Attempt 2 baseline is node-2, hedge BP redirects node-2 -> node-1!
	s.cursor = 1
	meta := &adapter.InboundContext{Inbound: "tun-in", IPVersion: 4, OutboundChain: []adapter.Outbound{s}}
	conn, err := s.DialContext(adapter.WithContext(context.Background(), meta), N.NetworkTCP, key.address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		t.Fatal(err)
	}
	if got := meta.OutboundChain[len(meta.OutboundChain)-1]; got != leaves[1] {
		t.Fatalf("expected 200ms hedge to choose 2nd-fastest node-1 over slow baseline node-2, got %v", got.Tag())
	}
	if got := len(s.business.targets[key].member(leaves[1]).samples); got != 3 {
		t.Fatalf("winning hedge leg did not observe sample: got %d samples, want 3", got)
	}
	if st := s.business.snapshot(time.Now()); st.Performance != 1 || st.Last == nil || st.Last.From != "node-2" || st.Last.To != "node-1" {
		t.Fatalf("winning hedge leg lost BP attribution: %+v", st)
	}
}

func TestOpenBoxLoadBalanceUDPFailureCooldownExpiresWithoutProbeStorm(t *testing.T) {
	s, _ := balanceFixture(t, 2)
	s.interval = 60 * time.Second
	base := time.Now().Add(-2 * time.Minute).Truncate(time.Millisecond)
	s.members[0].state = balanceHealthy
	s.members[0].checked = base
	s.members[1].state = balanceHealthy
	s.members[1].checked = base

	// Simulate a UDP dial failure on node-0 at T0.
	failAt := base.Add(10 * time.Second)
	s.members[0].failed[1] = failAt

	// Before an HTTP probe verifies node-0 after the UDP failure, one fast 5s check is due.
	if got := s.checkIntervalLocked(&s.members[0], failAt.Add(time.Second)); got != 5*time.Second {
		t.Fatalf("unverified UDP failure checkInterval = %v, want 5s", got)
	}

	// HTTP probe passes at T0+2s: node-0 stays in UDP cooldown (m.failed[1] preserved),
	// so UDP traffic still avoids node-0, BUT HTTP probe cadence immediately returns
	// to s.interval (60s) instead of hammering 5s HTTP probes forever.
	verifyAt := failAt.Add(2 * time.Second)
	s.finishCheck(0, urltest.ProbeResult{Time: verifyAt, Delay: 20}, verifyAt)
	if s.members[0].failed[1].IsZero() {
		t.Fatal("fresh UDP failure was cleared too early before cooldown window")
	}
	if got := s.members[0].nextCheck.Sub(verifyAt); got != 60*time.Second {
		t.Fatalf("verified pure UDP failure kept 5s probe storm: nextCheck delta = %v, want 60s", got)
	}
	if got := s.checkIntervalLocked(&s.members[0], verifyAt.Add(10*time.Second)); got != 60*time.Second {
		t.Fatalf("checkInterval during verified UDP cooldown = %v, want 60s", got)
	}
	// During the active cooldown window, UDP selection still prefers node-1.
	s.members[0].failed[1] = time.Now().Add(-5 * time.Second)
	s.cursor = 0
	picked, _, _ := s.reserve(N.NetworkUDP, nil)
	if picked != 1 {
		t.Fatalf("UDP selection did not avoid node-0 during cooldown: picked=%d", picked)
	}
	s.release(picked, N.NetworkUDP, false)

	// Once udpFailWindow (max(30s, interval) = 60s) expires, m.failed[1] clears automatically
	// and node-0 rejoins normal UDP rotation.
	s.members[0].failed[1] = time.Now().Add(-65 * time.Second)
	s.cursor = 0
	picked, _, _ = s.reserve(N.NetworkUDP, nil)
	if picked != 0 {
		t.Fatalf("expired UDP failure did not clear for UDP selection: picked=%d", picked)
	}
	s.release(picked, N.NetworkUDP, false)
	if !s.members[0].failed[1].IsZero() {
		t.Fatal("expired m.failed[1] was not zeroed")
	}

	// Verify checkIntervalLocked also zeroes expired m.failed[1] on its own.
	s.members[0].failed[1] = failAt
	if got := s.checkIntervalLocked(&s.members[0], failAt.Add(s.udpFailWindow())); got != 60*time.Second {
		t.Fatalf("expired UDP failure checkInterval = %v, want 60s", got)
	}
	if !s.members[0].failed[1].IsZero() {
		t.Fatal("checkIntervalLocked did not clear expired m.failed[1]")
	}
}

type balanceCountingLeaf struct {
	*balanceTestLeaf
	scans int
}

func (o *balanceCountingLeaf) Network() []string {
	o.scans++
	return o.balanceTestLeaf.Network()
}

func TestOpenBoxLoadBalanceStalledDialAvoidsRepeatedEmptyScans(t *testing.T) {
	for _, count := range []int{1, 84} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, leaves := balanceFixture(t, count)
				s.bandwidthEnabled = true
				s.history = urltest.NewHistoryStorage()
				defer s.history.Close()
				watch := &balanceCountingLeaf{balanceTestLeaf: leaves[count-1]}
				s.members[count-1].outbound = watch
				for i := 1; i < count; i++ {
					s.members[i].state = balanceDown
				}
				ctx, cancel := context.WithTimeout(context.Background(), 1900*time.Millisecond)
				defer cancel()
				_, _, _, _, _, err := balanceConnect(s, ctx, N.NetworkTCP, func(ctx context.Context, _ time.Duration, _ adapter.Outbound) (net.Conn, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				// Initial selection visits the last member once. A temporarily
				// unhealthy pool may be rechecked, but never every 200ms.
				limit := 1
				if count > 1 {
					limit = 13 // two unsuccessful passes, each with 2+4 tiers
				}
				t.Logf("last member network checks: %d", watch.scans)
				if watch.scans > limit {
					t.Fatalf("rescanned exhausted pool %d times (limit %d)", watch.scans, limit)
				}
			})
		})
	}
}

func TestOpenBoxLoadBalanceStalledDialRechecksRecoveringPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, leaves := balanceFixture(t, 2)
		s.members[1].state = balanceDown
		time.AfterFunc(400*time.Millisecond, func() {
			s.access.Lock()
			s.members[1].state = balanceHealthy
			s.access.Unlock()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		conn, _, index, release, _, err := balanceConnect(s, ctx, N.NetworkTCP, func(ctx context.Context, _ time.Duration, out adapter.Outbound) (net.Conn, error) {
			if out == leaves[0] {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return out.DialContext(ctx, N.NetworkTCP, M.Socksaddr{})
		})
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		release()
		if index != 1 {
			t.Fatal("did not use recovered peer")
		}
	})
}

func TestOpenBoxLoadBalanceCompletedDownloadsPreferFastEligiblePeer(t *testing.T) {
	s, peers, target := businessBalanceFixture(t, true)
	s.business = nil // Bandwidth scoring can run without first-response learning.
	now := time.Now()
	key := balanceDownloadKey{target.address, "tun-in", 4}
	slow := peers[0]
	fast := peers[1]
	pick := func(k balanceDownloadKey, tried map[int]bool) int {
		t.Helper()
		selection := balanceBusinessSelection{downloadKey: k, choose: true}
		i, _, _ := s.reserveBusiness(N.NetworkTCP, tried, &selection, k.destination)
		if i < 0 {
			t.Fatal("no usable peer")
		}
		s.release(i, N.NetworkTCP, false)
		s.cursor = 0
		return i
	}
	s.recordDownload(key, fast, 1<<20, time.Second, now.Add(-40*time.Second))
	s.recordDownload(key, slow, 1<<20, 12*time.Second, now.Add(-30*time.Second))
	s.recordDownload(key, slow, 1<<20, 12*time.Second, now.Add(-29*time.Second))
	if pick(key, nil) != 0 {
		t.Fatal("overlapping downloads counted as independent evidence")
	}
	s.recordDownload(key, slow, 1<<20, 12*time.Second, now.Add(-5*time.Second))
	if pick(key, nil) != 1 {
		t.Fatal("historical bandwidth still masked two slow downloads")
	}
	for _, other := range []balanceDownloadKey{
		{target.address, "panel-in", 4},
		{target.address, "tun-in", 6},
		{M.ParseSocksaddr("different.example:443"), "tun-in", 4},
	} {
		if pick(other, nil) != 0 {
			t.Fatal("download evidence escaped its target", other)
		}
	}
	if pick(key, map[int]bool{1: true, 2: true}) != 0 {
		t.Fatal("slow member unavailable as last resort")
	}
	weights := map[string]float64{"node-0": 3, "node-1": 2}
	if s.downloadConditionsLocked(key, nil, weights, now.Add(balanceDownloadTTL)) != nil {
		t.Fatal("expired evidence still affected selection")
	}
	if s.downloadConditionsLocked(key, nil, map[string]float64{"node-0": 1}, now) != nil {
		t.Fatal("no available fast alternative")
	}
	s.recordDownload(key, slow, 1<<20, time.Second, now)
	if pick(key, nil) != 0 {
		t.Fatal("a completed fast transfer did not restore the node")
	}
}

func TestOpenBoxLoadBalanceBoundedDownloadHistory(t *testing.T) {
	s, leaves := balanceFixture(t, balanceDownloadPeers+2)
	now := time.Now()
	for i := 0; i < balanceDownloadLimit+5; i++ {
		k := balanceDownloadKey{M.ParseSocksaddr(fmt.Sprintf("site%d.example:443", i)), "tun-in", 4}
		for _, leaf := range leaves {
			s.recordDownload(k, leaf, 1<<20, time.Second, now)
		}
		if len(s.downloads[k]) > balanceDownloadPeers {
			t.Fatal("too many saved peers for a target")
		}
	}
	if len(s.downloads) != balanceDownloadLimit {
		t.Fatal("unexpected target count", len(s.downloads))
	}
	k := balanceDownloadKey{M.ParseSocksaddr("later.example:443"), "tun-in", 4}
	s.recordDownload(k, leaves[0], 1<<20, time.Second, now.Add(balanceDownloadTTL))
	if len(s.downloads) != 1 || len(s.downloads[k]) != 1 {
		t.Fatal("expired targets not reclaimed")
	}
	ctx := adapter.WithContext(context.Background(), &adapter.InboundContext{Inbound: "openbox-probe-1"})
	if downloadDestination(ctx, k.destination, k.destination).destination.IsValid() {
		t.Fatal("synthetic probe entered traffic history")
	}
	s.Close()
	s.recordDownload(k, leaves[0], 1<<20, time.Second, now)
	if s.downloads != nil {
		t.Fatal("closed group retained traffic history")
	}
}

func TestOpenBoxLoadBalanceDialHealthSeparateFromProbe(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	now := time.Now().Truncate(time.Millisecond)
	s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 10}, now)
	i, m, _ := s.reserve(N.NetworkTCP, nil)
	s.release(i, N.NetworkTCP, true)
	status := s.Status()[i]
	if !*status.ProbeHealthy || *status.Healthy || s.BandwidthHealthy(m.Tag()) || status.DialFailedAt == 0 {
		t.Fatalf("probe and effective TCP health not distinguished: %+v", status)
	}
}

func TestOpenBoxLoadBalanceKeepsStreamsWithoutFreshBackup(t *testing.T) {
	for _, backup := range []string{"none", "unknown", "stale", "failed", "suspect"} {
		t.Run(backup, func(t *testing.T) {
			count := 2
			if backup == "none" {
				count = 1
			}
			s, leaves := balanceFixture(t, count)
			now := time.Now().Truncate(time.Millisecond)
			s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 20}, now)
			c, _ := balanceDial(t, s)
			defer c.Close()
			p := <-leaves[0].peers
			defer p.Close()
			if count == 2 {
				m := &s.members[1]
				m.state, m.checked = balanceHealthy, now
				switch backup {
				case "unknown":
					m.state = balanceUnknown
				case "stale":
					m.checked = now.Add(-time.Hour)
				case "failed":
					m.failed[0] = now
				case "suspect":
					m.failures = 1
				}
			}
			for i := 1; i <= 2; i++ {
				at := now.Add(time.Duration(i) * time.Second)
				s.finishCheck(0, urltest.ProbeResult{Time: at, Err: errors.New("probe failed")}, at)
			}
			if s.members[0].state != balanceDown {
				t.Fatal("failed probe did not quarantine new dials")
			}
			done := make(chan error, 1)
			go func() { _, err := c.Write([]byte("ok")); done <- err }()
			_ = p.SetReadDeadline(time.Now().Add(time.Second))
			b := make([]byte, 2)
			if _, err := io.ReadFull(p, b); err != nil || string(b) != "ok" {
				t.Fatalf("lost working stream without replacement: %v", err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenBoxLoadBalanceConcurrentTargetAttribution(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	dst := M.ParseSocksaddr("cdn.example:443")
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for range 100 {
			c := &balanceConn{group: s, member: leaves[1], memberIndex: 1, tcp: true, destination: dst, dialDestination: dst, ctx: context.Background()}
			c.ReportCopyResult(true, 0, errors.New("protocol reset"))
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 100 {
			i, _, _ := s.reserve(N.NetworkTCP, nil)
			s.release(i, N.NetworkTCP, false)
		}
	}()
	close(start)
	wg.Wait()
	if len(s.targets) != 1 || s.targets[balanceTargetKey{index: 1, destination: dst}] == nil {
		t.Fatal("incorrect target attribution")
	}
}

func TestOpenBoxLoadBalanceRevisitsDeferredStreams(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	now := time.Now().Truncate(time.Millisecond)
	s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 12}, now)
	c, _ := balanceDial(t, s)
	defer c.Close()
	p := <-leaves[0].peers
	defer p.Close()
	for i := 1; i <= 2; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		s.finishCheck(0, urltest.ProbeResult{Time: at, Err: errors.New("failed")}, at)
	}
	if s.members[0].state != balanceDown || len(s.members[0].streams) != 1 {
		t.Fatal("a stream without a usable alternative must survive")
	}
	at := now.Add(3 * time.Second)
	s.finishCheck(1, urltest.ProbeResult{Time: at, Delay: 15}, at)
	_ = p.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := p.Read(make([]byte, 1)); !errors.Is(err, io.EOF) || len(s.deferredStreams) != 0 {
		t.Fatalf("stream not retired when backup recovered, peer error=%v deferred=%d", err, len(s.deferredStreams))
	}
}

func TestOpenBoxLoadBalanceLocalResourceError(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	now := time.Now().Truncate(time.Millisecond)
	s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 12}, now)
	s.finishCheck(1, urltest.ProbeResult{Time: now, Delay: 14}, now)
	conn, tag := balanceDial(t, s)
	defer conn.Close()
	if tag != "node-0" {
		t.Fatal(tag)
	}
	peer := <-leaves[0].peers
	defer peer.Close()
	for i := 1; i <= 2; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		s.members[0].checking = true
		s.finishCheck(0, urltest.ProbeResult{Time: at, Err: fmt.Errorf("socket: %w", syscall.EMFILE)}, at)
		m := s.members[0]
		if m.failures != 0 || m.checked != now || m.state != balanceHealthy || m.checking || m.nextCheck != at.Add(s.recoveryInterval()) {
			t.Fatalf("local error changed member health or stalled scheduler: %+v", m)
		}
	}
	assertRankedStreamAlive(t, conn, peer)
}
