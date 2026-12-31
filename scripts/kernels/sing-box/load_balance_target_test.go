package group

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
)

func TestOpenBoxLoadBalanceBusinessRecoveryKeepsAddressFamilyScope(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	now := time.Now().Truncate(time.Millisecond)
	dst := M.ParseSocksaddr("recover.example:443")
	v4, v6 := businessTarget{dst, 4}, businessTarget{dst, 6}
	for _, key := range []businessTarget{v4, v6} {
		s.business.record(key, leaves[0], now.Add(-2*time.Second), 0)
		s.business.record(key, leaves[0], now.Add(-time.Second), 0)
	}
	s.recordTargetFailureWithBusiness(0, dst, now, true, &v4, M.ParseSocksaddr("192.0.2.1:443"))
	check, _ := s.reserveTargetCheck(now.Add(time.Second))
	if check == nil {
		t.Fatal("no recovery probe")
	}
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(2 * time.Second), Delay: 20}, now.Add(2*time.Second))
	check, _ = s.reserveTargetCheck(now.Add(8 * time.Second))
	if check == nil {
		t.Fatal("no confirmation probe")
	}
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(9 * time.Second), Delay: 20}, now.Add(9*time.Second))
	if s.business.excluded(v4, leaves[0], now.Add(10*time.Second)) {
		t.Fatal("confirmed recovery remained excluded")
	}
	if !s.business.excluded(v6, leaves[0], now.Add(10*time.Second)) {
		t.Fatal("IPv4 recovery cleared IPv6 evidence")
	}
}

func TestOpenBoxLoadBalanceTargetIsolationAndRecovery(t *testing.T) {
	s, _ := balanceFixture(t, 2)
	dst := M.ParseSocksaddr("cdn.example:443")
	now := time.Now().Truncate(time.Millisecond)
	s.recordTargetFailure(0, dst, now, true)
	// The generic URL probe stays successful, but it cannot readmit this target.
	s.finishCheck(0, urltest.ProbeResult{Time: now.Add(time.Second), Delay: 10}, now.Add(time.Second))
	i, _, _ := s.reserve(N.NetworkTCP, nil, dst)
	if i != 1 {
		t.Fatal("generic success cleared target failure", i)
	}
	s.release(i, N.NetworkTCP, false)
	// Other targets and ports retain the node and ordinary rotation.
	for _, other := range []string{"other.example:443", "cdn.example:80"} {
		s.cursor = 0
		i, _, _ = s.reserve(N.NetworkTCP, nil, M.ParseSocksaddr(other))
		if i != 0 {
			t.Fatal("failure escaped destination scope", other, i)
		}
		s.release(i, N.NetworkTCP, false)
	}
	check, _ := s.reserveTargetCheck(now.Add(time.Second))
	if check == nil {
		t.Fatal("missing target check")
	}
	pass := urltest.ProbeResult{Time: now.Add(2 * time.Second), Delay: 20}
	s.finishTargetCheck(check, pass, now.Add(2*time.Second))
	i, _, _ = s.reserve(N.NetworkTCP, map[int]bool{1: true}, dst)
	if i != -1 {
		t.Fatal("single recovery pass readmitted target")
	}
	// Re-reading the same pass must not count as the second success.
	check, _ = s.reserveTargetCheck(now.Add(8 * time.Second))
	s.finishTargetCheck(check, pass, now.Add(8*time.Second))
	check, _ = s.reserveTargetCheck(now.Add(14 * time.Second))
	if check == nil {
		t.Fatal("recovery not scheduled")
	}
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(15 * time.Second), Delay: 20}, now.Add(15*time.Second))
	s.cursor = 0
	i, _, _ = s.reserve(N.NetworkTCP, nil, dst)
	if i != 0 {
		t.Fatal("confirmed recovery not readmitted")
	}
	s.release(i, N.NetworkTCP, false)
}

func TestOpenBoxLoadBalanceTargetRepeatedStreamFaults(t *testing.T) {
	dst := M.ParseSocksaddr("cdn.example:443")
	a := M.ParseSocksaddr("192.0.2.1:443")
	b := M.ParseSocksaddr("192.0.2.2:443")
	now := time.Now().Truncate(time.Millisecond)
	fault := errors.New("target unreachable")
	for _, tc := range []struct {
		name      string
		dials     []M.Socksaddr
		err       error
		delay     uint16
		completed time.Duration
		wantDown  bool
	}{
		{"same endpoint still fails", []M.Socksaddr{a, a}, fault, 0, 5 * time.Second, true},
		{"same endpoint times out", []M.Socksaddr{a}, context.DeadlineExceeded, 0, 5 * time.Second, true},
		{"stale success", []M.Socksaddr{a}, nil, 10, 5 * time.Second, false},
		{"canceled", []M.Socksaddr{a}, fmt.Errorf("probe: %w", context.Canceled), 0, 5 * time.Second, false},
		{"incomplete result", []M.Socksaddr{a}, nil, 0, 5 * time.Second, false},
		{"different endpoint", []M.Socksaddr{b}, fault, 0, 5 * time.Second, true},
		{"endpoint changed back", []M.Socksaddr{b, a}, fault, 0, 5 * time.Second, true},
		{"finished before latest fault", []M.Socksaddr{a, a}, fault, 0, 2500 * time.Millisecond, false},
		{"finished before reservation", nil, fault, 0, 500 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := balanceFixture(t, 1)
			s.recordTargetFailure(0, dst, now, false, a)
			check, _ := s.reserveTargetCheck(now.Add(time.Second))
			if check == nil {
				t.Fatal("missing target check")
			}
			for i, dial := range tc.dials {
				s.recordTargetFailure(0, dst, now.Add(time.Duration(2+i)*time.Second), false, dial)
			}
			result := urltest.ProbeResult{Time: now.Add(tc.completed), Delay: tc.delay, Err: tc.err}
			s.finishTargetCheck(check, result, now.Add(6*time.Second))
			if s.targets[check.key] != check.entry {
				t.Fatal("a superseded pass removed the newer suspicion")
			}
			if tc.wantDown {
				if check.entry.state != balanceDown || check.entry.downStreak != 1 || !check.entry.checked.Equal(result.Time) {
					t.Fatal("a fresh failed check did not confirm repeated faults", check.entry)
				}
				if i, _, _ := s.reserveBusiness(N.NetworkTCP, nil, &balanceBusinessSelection{endpoint: a.Addr}, dst); i != -1 {
					t.Fatal("confirmed fault remained eligible for new traffic")
				}
				// A's check remains valid for A alone. A newer suspicion on B
				// must not erase that evidence or inherit its result.
				i, _, _ := s.reserveBusiness(N.NetworkTCP, nil, &balanceBusinessSelection{endpoint: b.Addr}, dst)
				if i < 0 {
					t.Fatal("confirmed failure on A excluded B")
				}
				s.release(i, N.NetworkTCP, false)
			} else if check.entry.state != balanceUnknown || check.entry.downStreak != 0 || !check.entry.checked.IsZero() {
				t.Fatal("invalid result altered target health", check.entry)
			}
		})
	}
}

func TestOpenBoxLoadBalanceTargetLateCompletionCannotConsumeNextCheck(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("cdn.example:443")
	now := time.Now()
	s.recordTargetFailure(0, dst, now, false)
	old, _ := s.reserveTargetCheck(now)
	if old == nil {
		t.Fatal("missing first check")
	}
	s.finishTargetCheck(old, urltest.ProbeResult{Err: context.Canceled}, now.Add(time.Second))
	next, _ := s.reserveTargetCheck(now.Add(7 * time.Second))
	if next == nil {
		t.Fatal("missing next check")
	}
	s.finishTargetCheck(old, urltest.ProbeResult{Time: now.Add(8 * time.Second), Err: io.ErrUnexpectedEOF}, now.Add(8*time.Second))
	if next.entry.state != balanceUnknown || !next.entry.checked.IsZero() {
		t.Fatal("late failure changed the next check")
	}
	s.finishTargetCheck(next, urltest.ProbeResult{Time: now.Add(9 * time.Second), Delay: 5}, now.Add(9*time.Second))
	if s.targets[next.key] != nil {
		t.Fatal("late completion consumed the current check")
	}
}

func TestOpenBoxLoadBalanceTargetConfirmedFaultSupersedesStreamCheck(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("cdn.example:443")
	now := time.Now()
	s.recordTargetFailure(0, dst, now, false)
	check, _ := s.reserveTargetCheck(now)
	if check == nil {
		t.Fatal("missing stream check")
	}
	s.recordTargetFailure(0, dst, now.Add(time.Second), true)
	s.recordTargetFailure(0, dst, now.Add(2*time.Second), false)
	finish := now.Add(3 * time.Second)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: finish, Err: io.ErrUnexpectedEOF}, finish)
	if check.entry.state != balanceDown || check.entry.downStreak != 0 || !check.entry.checked.IsZero() {
		t.Fatal("old stream check advanced backoff for a newer confirmed failure")
	}
}

func TestOpenBoxLoadBalanceTargetStaleProbeAndCapacity(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("cdn.example:443")
	now := time.Now().Truncate(time.Millisecond)
	s.recordTargetFailure(0, dst, now, true)
	check, _ := s.reserveTargetCheck(now)
	s.recordTargetFailure(0, dst, now.Add(time.Second), true)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(2 * time.Second), Delay: 5}, now.Add(2*time.Second))
	// A newer business failure invalidates a probe which started before it.
	check, _ = s.reserveTargetCheck(now.Add(3 * time.Second))
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(4 * time.Second), Err: context.Canceled}, now.Add(4*time.Second))
	for j := 0; j < balanceTargetLimit+10; j++ {
		s.recordTargetFailure(0, M.ParseSocksaddr(fmt.Sprintf("cdn-%d.example:443", j)), now, true)
	}
	if len(s.targets) > balanceTargetLimit {
		t.Fatal("unbounded destination state", len(s.targets))
	}
	if i, _, _ := s.reserve(N.NetworkTCP, nil, dst); i != -1 {
		t.Fatal("capacity evicted an unconfirmed failure")
	}
	// Age alone never readmits a fault, even when idle probes are suspended.
	_, wait := s.reserveTargetCheck(now.Add(24 * time.Hour))
	if wait <= 0 {
		t.Fatal("idle target scheduler spins")
	}
}

func TestOpenBoxLoadBalanceTargetCopyErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		download               bool
		err                    error
		closed, canceled, want bool
	}{
		{"remote read reset", true, &net.OpError{Op: "read", Err: syscall.ECONNRESET}, false, false, true},
		{"remote write reset", false, &net.OpError{Op: "write", Err: syscall.EPIPE}, false, false, true},
		{"client write reset", true, &net.OpError{Op: "write", Err: syscall.ECONNRESET}, false, false, false},
		{"client read reset", false, &net.OpError{Op: "read", Err: syscall.ECONNRESET}, false, false, false},
		{"normal EOF", true, io.EOF, false, false, false},
		{"normal close", true, net.ErrClosed, false, false, false},
		{"local close", true, &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true, false, false},
		{"caller canceled", true, &net.OpError{Op: "read", Err: syscall.ECONNRESET}, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := balanceFixture(t, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, _ := balanceDial(t, s)
			b := c.(*balanceConn)
			b.ctx = ctx
			if tc.closed {
				c.Close()
			}
			if tc.canceled {
				cancel()
			}
			b.ReportCopyResult(tc.download, 32, tc.err)
			if (len(s.targets) > 0) != tc.want {
				t.Fatal("wrong fault attribution", len(s.targets))
			}
			c.Close()
		})
	}
}

func TestOpenBoxLoadBalanceTargetAllDownAndNoPoisonOnSuccess(t *testing.T) {
	s, _ := balanceFixture(t, 10)
	dst := M.ParseSocksaddr("same-target.example:443")
	for j := 0; j < 9; j++ {
		s.recordTargetFailure(j, dst, time.Now(), true)
	}
	for j := 0; j < 20; j++ {
		c, tag := balanceDial(t, s)
		if tag != "node-9" {
			t.Fatal(tag)
		}
		c.Close()
	}
	s.recordTargetFailure(9, dst, time.Now(), true)
	if c, err := s.DialContext(context.Background(), N.NetworkTCP, dst); err == nil {
		c.Close()
		t.Fatal("target failure fell back")
	}
	if _, _, err := net.SplitHostPort(dst.String()); err != nil {
		t.Fatal(err)
	}
}

func TestOpenBoxLoadBalanceLatencyPreferenceKeepsLoadFirst(t *testing.T) {
	s, _ := balanceFixture(t, 3)
	now := time.Now()
	for i, d := range []uint16{300, 50, 60} {
		s.finishCheck(i, urltest.ProbeResult{Time: now, Delay: d}, now)
	}
	// The slow idle node is skipped while both low-latency nodes are also idle.
	s.cursor = 0
	a, ta := balanceDial(t, s)
	defer a.Close()
	b, tb := balanceDial(t, s)
	defer b.Close()
	if ta != "node-1" || tb != "node-2" {
		t.Fatal("latency tie window did not rotate", ta, tb)
	}
	// The third simultaneous connection uses the idle slower node, rather than
	// concentrating another connection on a low-latency but already-busy node.
	c, tc := balanceDial(t, s)
	defer c.Close()
	if tc != "node-0" {
		t.Fatal("latency overrode real-time load", tc)
	}
	for i := range s.members {
		s.members[i].checked = now.Add(-time.Hour)
	}
	s.cursor = 0
	d, td := balanceDial(t, s)
	defer d.Close()
	if td != "node-0" {
		t.Fatal("stale latency affected selection", td)
	}
}

func TestOpenBoxLoadBalanceLatencySmoothing(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	now := time.Now()
	s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 100}, now)
	s.finishCheck(0, urltest.ProbeResult{Time: now.Add(time.Second), Delay: 300}, now.Add(time.Second))
	if s.members[0].delay != 150 {
		t.Fatal("single spike replaced smoothed delay", s.members[0].delay)
	}
}

func TestOpenBoxLoadBalanceTargetProbeThroughRealHTTP(t *testing.T) {
	s, leaves := balanceFixture(t, 2)
	s.history = urltest.NewHistoryStorage()
	t.Cleanup(func() { s.history.Close() })
	s.timeout = 80 * time.Millisecond
	var bad atomic.Bool
	bad.Store(true)
	var heads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.URL.Path != "/" && r.URL.Path != "/generate_204" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unsafe probe", r.Method, r.URL)
		}
		heads.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	for i, leaf := range leaves {
		i, leaf := i, leaf
		leaf.dialTarget = func(ctx context.Context, dst M.Socksaddr) (net.Conn, error) {
			if i == 0 && dst.Fqdn == "cdn.example" && bad.Load() {
				a, b := net.Pipe()
				leaf.peers <- b
				go io.Copy(io.Discard, b)
				return a, nil
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
	}
	dst := M.ParseSocksaddr("cdn.example:80")
	// A successful ordinary URL probe must coexist with failure at the CDN.
	delay, err := urltest.URLTestExpected(context.Background(), "http://www.gstatic.com/generate_204", urltest.ExpectedStatus{}, leaves[0])
	if err != nil {
		t.Fatal(err)
	}
	s.finishCheck(0, urltest.ProbeResult{Time: time.Now(), Delay: delay}, time.Now())
	s.recordTargetFailure(0, dst, time.Now(), false)
	check, _ := s.reserveTargetCheck(time.Now())
	s.checkTarget(context.Background(), check)
	if i, _, _ := s.reserve(N.NetworkTCP, map[int]bool{1: true}, dst); i != -1 {
		t.Fatal("target HTTP timeout did not exclude node")
	}
	if s.members[0].state != balanceHealthy {
		t.Fatal("target failure changed generic health")
	}
	if h := s.history.LoadURLTestHistory(leaves[0].Tag()); h != nil {
		t.Fatal("target probe overwrote display latency", h)
	}
	bad.Store(false)
	for pass := 0; pass < 2; pass++ {
		// Make recovery due without putting the reservation in the future
		// relative to the real HTTP probe's completion timestamp.
		s.access.Lock()
		check.entry.next = time.Now()
		s.access.Unlock()
		check, _ = s.reserveTargetCheck(time.Now())
		if check == nil {
			t.Fatal("missing recovery")
		}
		s.checkTarget(context.Background(), check)
		if pass == 0 {
			if i, _, _ := s.reserve(N.NetworkTCP, map[int]bool{1: true}, dst); i != -1 {
				t.Fatal("recovered too soon")
			}
		}
	}
	if heads.Load() != 3 {
		t.Fatal("unexpected probe/replay count", heads.Load())
	}
	if len(s.targets) != 0 {
		t.Fatal("fresh successful recovery not admitted")
	}
}

func TestOpenBoxLoadBalanceDownloadUsesActiveProgress(t *testing.T) {
	// Drive the native copy engine over real pipes. The virtual clock makes
	// forty seconds of idle time deterministic and keeps this test fast.
	synctest.Test(t, func(t *testing.T) {
		s, leaves := balanceFixture(t, 2)
		key := balanceDownloadKey{M.ParseSocksaddr("cdn.example:443"), "tun-in", 4}
		weights := map[string]float64{"node-0": 10, "node-1": 5}
		run := func(index, chunks, size int, gap, tail time.Duration) {
			t.Helper()
			a, b := net.Pipe()
			c := &balanceConn{Conn: a, tcp: true, ctx: context.Background(), group: s, member: leaves[index], downloadKey: key, release: func() {}}
			defer c.Close()
			// An existing outer transfer counter must survive too.
			var counted atomic.Int64
			outer := bufio.NewInt64CounterConn(c, []*atomic.Int64{&counted}, nil)
			reader := c.TrackDownload(outer).(*balanceDownloadReader)
			go func() {
				defer b.Close()
				data := make([]byte, size)
				for i := 0; i < chunks; i++ {
					if i > 0 {
						time.Sleep(gap)
					}
					if _, err := b.Write(data); err != nil {
						return
					}
				}
				time.Sleep(tail)
			}()
			n, err := bufio.Copy(io.Discard, reader)
			if err != nil || n != int64(chunks*size) || n != counted.Load() || !c.ReaderReplaceable() {
				t.Fatalf("copy bytes=%d counted=%d responded=%t err=%v", n, counted.Load(), c.ReaderReplaceable(), err)
			}
			reader.ReportDownload(n)
		}
		run(1, 8, 64<<10, 10*time.Millisecond, 0)
		for range 2 {
			run(0, 10, 60<<10, 4*time.Millisecond, 10*time.Second)
		}
		samples := s.downloads[key]
		if len(samples) != 2 || !samples[0].fast || !samples[1].fast || time.Since(samples[1].at) != 10*time.Second {
			t.Fatal("keep-alive tail changed the observed speed or freshness", samples)
		}
		for range 2 {
			run(0, 16, 64<<10, 750*time.Millisecond, 0)
		}
		if s.downloadConditionsLocked(key, nil, weights, time.Now())[leaves[0]] != balanceDegraded {
			t.Fatal("repeated sustained slow transfers with a fast peer did not count")
		}
		run(0, 16, 64<<10, 5*time.Millisecond, 10*time.Second)
		if s.downloadConditionsLocked(key, nil, weights, time.Now())[leaves[0]] != 0 || !samples[1].fast {
			t.Fatal("fast transfer followed by idle time failed to restore the peer")
		}
		last := samples[1]
		run(0, 60, 10<<10, 250*time.Millisecond, 0) // 600 KiB paced text stream
		run(0, 2, 512<<10, 8*time.Second, 0)        // separate bursts on one TCP connection
		run(0, 16, 64<<10, 5*time.Millisecond, 2*time.Minute)
		if samples[1] != last {
			t.Fatal("paced, intermittent or stale evidence changed the peer", samples)
		}
	})
}

func TestOpenBoxLoadBalanceDownloadIgnoresIncompleteReports(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &balanceConn{tcp: true, ctx: ctx, group: s, member: leaves[0]}
	if c.TrackDownload(c) != c {
		t.Fatal("disabled learning installed a copy counter")
	}
	c.downloadKey.destination = M.ParseSocksaddr("cdn.example:443")
	const size = 1 << 20
	sample := func() *balanceDownloadReader {
		r := c.TrackDownload(c).(*balanceDownloadReader)
		r.last = time.Now()
		r.first = r.last.Add(-8 * time.Second)
		r.bytes = size
		return r
	}
	sample().ReportDownload(size - 1)
	if len(s.downloads) != 0 {
		t.Fatal("partial counter produced a sample")
	}
	r := sample()
	r.ReportDownload(size)
	if !r.ignored || len(s.downloads[c.downloadKey]) != 1 || s.downloads[c.downloadKey][0].slow != 1 {
		t.Fatal("completed download did not consume the sample once")
	}
	reported := s.downloads[c.downloadKey][0]
	r.last = time.Now()
	r.first = r.last.Add(-time.Millisecond)
	r.ReportDownload(size)
	cancel()
	r = sample()
	r.first = r.last.Add(-time.Millisecond)
	r.ReportDownload(size)
	if s.downloads[c.downloadKey][0] != reported {
		t.Fatal("duplicate or canceled report changed the sample")
	}
}

func TestOpenBoxLoadBalanceFirstResponseWatchSurvivesUnwrap(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	s.timeout = 20 * time.Millisecond
	c, _ := balanceDial(t, s)
	defer c.Close()
	peer := <-leaves[0].peers
	defer peer.Close()
	go io.Copy(io.Discard, peer)
	// The first write is observed, then this copy upgrades to the raw transport.
	if _, err := bufio.Copy(c, strings.NewReader("request")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		s.access.Lock()
		n := len(s.targets)
		s.access.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("copy fast path bypassed first-response observation")
		}
		time.Sleep(time.Millisecond)
	}
	// Suspicion alone must not exclude a normally idle application or close it.
	i, _, _ := s.reserve(N.NetworkTCP, nil, M.ParseSocksaddr("same-target.example:443"))
	if i != 0 {
		t.Fatal("watchdog imposed a new application timeout")
	}
	s.release(i, N.NetworkTCP, false)
	if _, err := c.Write([]byte("still open")); err != nil {
		t.Fatal("watchdog closed live transport", err)
	}
	go peer.Write([]byte("response"))
	if _, err := io.ReadFull(c, make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	r, rc := N.UnwrapCountReader(c, nil)
	w, wc := N.UnwrapCountWriter(c, nil)
	if r == c || w == c || len(rc) != 0 || len(wc) != 0 || N.NeedHandshakeForRead(c) || N.NeedHandshakeForWrite(c) {
		t.Fatal("bulk copy retained observation overhead")
	}
}

func BenchmarkOpenBoxLoadBalanceReserve(b *testing.B) {
	s := &LoadBalance{interval: time.Minute}
	for i := 0; i < 64; i++ {
		s.members = append(s.members, balanceMember{outbound: &balanceTestLeaf{tag: fmt.Sprint(i)}, state: balanceHealthy, delay: uint32(50 + i), checked: time.Now()})
	}
	dst := M.ParseSocksaddr("cdn.example:443")
	b.ReportAllocs()
	b.ResetTimer()
	for j := 0; j < b.N; j++ {
		i, _, _ := s.reserve(N.NetworkTCP, nil, dst)
		s.release(i, N.NetworkTCP, false)
	}
}

type balanceTestRoots struct {
	adapter.CertificateStore
	pool *x509.CertPool
}

func (r balanceTestRoots) Pool() *x509.CertPool { return r.pool }
func TestOpenBoxLoadBalanceTargetHTTPSProbeAndHTTPStatus(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer server.Close()
	leaves[0].dialTarget = func(ctx context.Context, _ M.Socksaddr) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	ctx := service.ContextWith[adapter.CertificateStore](context.Background(), balanceTestRoots{pool: pool})
	dst := M.ParseSocksaddr("example.com:443")
	if _, err := balanceProbeTarget(ctx, leaves[0], dst); err != nil {
		t.Fatal("HTTP rejection mistaken for unreachable target", err)
	}
	var cert *tls.CertificateVerificationError
	if _, err := balanceProbeTarget(context.Background(), leaves[0], dst); !errors.As(err, &cert) || errors.Is(err, context.Canceled) {
		t.Fatal("certificate verification was canceled or bypassed", err)
	}
	pinned := M.ParseSocksaddr("203.0.113.8:443")
	leaves[0].dialTarget = func(ctx context.Context, got M.Socksaddr) (net.Conn, error) {
		if got != pinned {
			t.Error("resolved target IP lost during recovery", got)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	if _, err := balanceProbeTarget(ctx, leaves[0], dst, pinned); err != nil {
		t.Fatal("resolved target lost HTTP Host/TLS SNI", err)
	}
	_ = s
}

func TestOpenBoxLoadBalanceTargetUnverifiedBackoff(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("203.0.113.7:443")
	now := time.Now()
	s.recordTargetFailure(0, dst, now, true)
	entry := s.targets[balanceTargetKey{index: 0, destination: dst}]
	for i, want := range []time.Duration{5, 5, 10, 20, 40, 60, 60} {
		entry.used = now
		check, _ := s.reserveTargetCheck(now)
		if check == nil {
			t.Fatalf("missing check %d", i)
		}
		var err error = &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
		if i == 0 {
			err = context.Canceled
		}
		now = now.Add(time.Millisecond)
		s.finishTargetCheck(check, urltest.ProbeResult{Time: now, Err: err}, now)
		if entry.state != balanceDown || entry.successes != 0 || entry.downStreak != 0 || entry.unverified != i ||
			entry.next.Sub(now) != want*time.Second || (i == 0) != entry.trialAfter.IsZero() {
			t.Fatalf("bad certificate/cancellation accounting at step %d: %+v", i, entry)
		}
		now = entry.next
	}
}

func TestOpenBoxLoadBalanceTargetUnverifiedTrial(t *testing.T) {
	for _, scored := range []bool{false, true} {
		t.Run(fmt.Sprint("scored=", scored), func(t *testing.T) {
			s, leaves := balanceFixture(t, 2)
			if scored {
				s.history = urltest.NewHistoryStorage()
				t.Cleanup(func() { s.history.Close() })
				s.bandwidthEnabled = true
			}
			dst := M.ParseSocksaddr("private.example:443")
			ip := M.ParseSocksaddr("203.0.113.2:443")
			now := time.Now().Add(-10 * time.Second)
			if scored {
				s.history.Bandwidth().Replace(map[string]urltest.BandwidthSample{
					"node-0": {Mbps: 200, At: now.UnixMilli(), PeriodMs: 7200000},
					"node-1": {Mbps: 100, At: now.UnixMilli(), PeriodMs: 7200000},
				})
			}
			for i := range leaves {
				s.members[i].state, s.members[i].checked, s.members[i].delay = balanceHealthy, now, 10
				s.recordTargetFailure(i, dst, now, true, ip)
			}
			ctx := context.Background()
			dial := func() (net.Conn, error) { return s.dialContext(ctx, N.NetworkTCP, ip, dst) }
			if c, err := dial(); err == nil {
				c.Close()
				t.Fatal("all down without inconclusive evidence must stay excluded")
			}
			check, _ := s.reserveTargetCheck(now)
			finished := now.Add(time.Second)
			err := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
			s.finishTargetCheck(check, urltest.ProbeResult{Time: finished, Err: err}, finished)
			if !s.targetExcludedBusinessLocked(check.key.index, dst, finished, &balanceBusinessSelection{endpoint: ip.Addr, choose: true}) {
				t.Fatal("trial granted before initial cooldown")
			}
			if !s.targetExcludedBusinessLocked(check.key.index, dst, time.Now(), &balanceBusinessSelection{endpoint: ip.Addr}) {
				t.Fatal("trial incorrectly counted as a proven replacement")
			}
			c, errDial := dial()
			if errDial != nil {
				t.Fatal("all candidates remained isolated after inconclusive probe", errDial)
			}
			defer c.Close()
			if extra, err := dial(); err == nil {
				extra.Close()
				t.Fatal("concurrent second trial admitted")
			}
			if len(s.targets) != 2 || check.entry.trial == nil {
				t.Fatal("transport dial alone cleared a fault")
			}
			peer := <-leaves[check.key.index].peers
			defer peer.Close()
			go func() {
				var b [1]byte
				if _, err := io.ReadFull(peer, b[:]); err == nil {
					_, _ = peer.Write(b[:])
				}
			}()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			if s.targets[check.key] != nil || len(s.targets) != 1 {
				t.Fatal("reply should clear just the leased endpoint")
			}
		})
	}
}

func TestOpenBoxLoadBalanceTargetUnverifiedLateTrial(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("203.0.113.7:443")
	now := time.Now().Add(-time.Minute)
	s.recordTargetFailure(0, dst, now, true)
	check, _ := s.reserveTargetCheck(now)
	now = now.Add(time.Second)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now, Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}, now)
	sel := &balanceBusinessSelection{choose: true}
	i, _, _ := s.reserveBusiness(N.NetworkTCP, nil, sel, dst)
	if i != 0 || sel.trial == nil {
		t.Fatal("expected a real TCP trial")
	}
	s.release(i, N.NetworkTCP, false)
	failed := time.Now()
	s.recordTargetFailure(0, dst, failed, true)
	s.targetTrialResponded(sel.trial)
	if !s.targetExcludedBusinessLocked(i, dst, time.Now(), &balanceBusinessSelection{choose: true}) {
		t.Fatal("old trial reply cleared a newer failure")
	}
	check, _ = s.reserveTargetCheck(failed.Add(time.Second))
	if check == nil {
		t.Fatal("new failure did not trigger a recheck")
	}
	now = failed.Add(2 * time.Second)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now, Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}, now)
	if !s.targetExcludedBusinessLocked(i, dst, failed.Add(15*time.Second), &balanceBusinessSelection{choose: true}) {
		t.Fatal("repeat certificate error bypassed the real trial cooldown")
	}
}

func TestOpenBoxLoadBalanceResolvedDestinationKeepsApplicationHost(t *testing.T) {
	ip := M.ParseSocksaddr("203.0.113.8:443")
	for _, m := range []*adapter.InboundContext{
		{Destination: M.ParseSocksaddr("cdn.example:443")},
		{Destination: ip, Domain: "cdn.example"},
	} {
		if got := balanceApplicationDestination(adapter.WithContext(context.Background(), m), ip); got != M.ParseSocksaddr("cdn.example:443") {
			t.Fatal("lost original host", got)
		}
	}
	if got := balanceApplicationDestination(context.Background(), ip); got != ip {
		t.Fatal("invented host", got)
	}
}

func TestOpenBoxLoadBalanceUDPZeroLengthDatagramPreserved(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	listener, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	leaves[0].dial = func(context.Context) (net.Conn, error) { return net.Dial("udp", listener.LocalAddr().String()) }
	c, err := s.DialContext(context.Background(), N.NetworkUDP, M.ParseSocksaddr(listener.LocalAddr().String()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Write(nil); err != nil {
		t.Fatal(err)
	}
	listener.SetReadDeadline(time.Now().Add(time.Second))
	if n, _, err := listener.ReadFrom(make([]byte, 1)); err != nil || n != 0 {
		t.Fatal("empty UDP datagram dropped", n, err)
	}
}

func TestOpenBoxLoadBalanceRecoveryVotesResetOnNewStreamFailure(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("cdn.example:443")
	now := time.Now()
	s.recordTargetFailure(0, dst, now, true)
	check, _ := s.reserveTargetCheck(now)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(time.Second), Delay: 5}, now.Add(time.Second))
	s.recordTargetFailure(0, dst, now.Add(2*time.Second), false)
	check, _ = s.reserveTargetCheck(now.Add(7 * time.Second))
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(8 * time.Second), Delay: 5}, now.Add(8*time.Second))
	if i, _, _ := s.reserve(N.NetworkTCP, nil, dst); i != -1 {
		t.Fatal("recovery reused a pass from before the latest stream failure")
	}
}

func TestOpenBoxLoadBalanceTargetRejects502AndUnknownKeepsBusiness(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }))
	defer server.Close()
	leaves[0].dialTarget = func(ctx context.Context, _ M.Socksaddr) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	dst := M.ParseSocksaddr("gateway.example:80")
	if _, err := balanceProbeTarget(context.Background(), leaves[0], dst); err == nil {
		t.Fatal("502 Bad Gateway was treated as target reachability")
	}
	now := time.Now().Truncate(time.Millisecond)
	key := businessTarget{dst, 4}
	s.business.record(key, leaves[0], now.Add(-2*time.Second), 0)
	s.business.record(key, leaves[0], now.Add(-time.Second), 0)
	// Unconfirmed suspicion (state == balanceUnknown) passing once must not erase business evidence.
	s.recordTargetFailureWithBusiness(0, dst, now, false, &key)
	check, _ := s.reserveTargetCheck(now.Add(time.Second))
	if check == nil {
		t.Fatal("missing suspicion check")
	}
	s.finishTargetCheck(check, urltest.ProbeResult{Time: now.Add(2 * time.Second), Delay: 10}, now.Add(2*time.Second))
	if !s.business.excluded(key, leaves[0], now.Add(3*time.Second)) {
		t.Fatal("single unconfirmed target check erased business reliability evidence")
	}
}

func TestOpenBoxLoadBalanceTargetFailureExponentialBackoff(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	s.interval = 30 * time.Second // cap = max(30s, 60s) = 60s
	dst := M.ParseSocksaddr("dead-target.example:443")
	now := time.Now().Truncate(time.Millisecond)
	s.recordTargetFailure(0, dst, now, true)

	wantDelays := []time.Duration{
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		40 * time.Second,
		60 * time.Second,
		60 * time.Second,
	}
	cursor := now
	for step, want := range wantDelays {
		// Keep target active so balanceTargetIdle never pauses it during backoff progression.
		s.access.Lock()
		for _, entry := range s.targets {
			entry.used = cursor
		}
		s.access.Unlock()

		check, _ := s.reserveTargetCheck(cursor)
		if check == nil {
			t.Fatalf("step %d: expected due target check at %v", step, cursor)
		}
		finishAt := cursor.Add(time.Second)
		s.finishTargetCheck(check, urltest.ProbeResult{Time: finishAt, Err: errors.New("unreachable")}, finishAt)
		s.access.Lock()
		got := check.entry.next.Sub(finishAt)
		s.access.Unlock()
		if got != want {
			t.Fatalf("step %d: target failure backoff = %v, want %v", step, got, want)
		}
		cursor = finishAt.Add(want)
	}

	// Canceled probe does not advance backoff streak further.
	s.access.Lock()
	prevStreak := s.targets[balanceTargetKey{index: 0, destination: dst}].downStreak
	s.targets[balanceTargetKey{index: 0, destination: dst}].used = cursor
	s.access.Unlock()
	check, _ := s.reserveTargetCheck(cursor)
	if check == nil {
		t.Fatal("expected check before cancellation test")
	}
	s.finishTargetCheck(check, urltest.ProbeResult{Time: cursor.Add(time.Second), Err: context.Canceled}, cursor.Add(time.Second))
	if check.entry.downStreak != prevStreak {
		t.Fatalf("canceled probe changed downStreak: got %d want %d", check.entry.downStreak, prevStreak)
	}

	// A single recovery pass resets downStreak so confirmation runs at 5s recoveryInterval.
	cursor = check.entry.next
	s.access.Lock()
	check.entry.used = cursor
	s.access.Unlock()
	check, _ = s.reserveTargetCheck(cursor)
	if check == nil {
		t.Fatal("expected check for recovery reset")
	}
	passAt := cursor.Add(time.Second)
	s.finishTargetCheck(check, urltest.ProbeResult{Time: passAt, Delay: 15}, passAt)
	if check.entry.downStreak != 0 || check.entry.next.Sub(passAt) != 5*time.Second {
		t.Fatalf("recovery pass did not reset target backoff: streak=%d next=%v", check.entry.downStreak, check.entry.next.Sub(passAt))
	}
}

func TestOpenBoxLoadBalanceResolvedDialFallback(t *testing.T) {
	for _, weighted := range []bool{false, true} {
		for _, business := range []bool{false, true} {
			for _, inbound := range []string{"tun-in", "panel-in"} {
				t.Run(fmt.Sprintf("weighted=%t/business=%t/%s", weighted, business, inbound), func(t *testing.T) {
					s, leaves := balanceFixture(t, 2)
					if weighted {
						s.bandwidthEnabled = true
						s.history = urltest.NewHistoryStorage()
						defer s.history.Close()
					}
					if business {
						s.business = newBusinessPreference(&option.BusinessPreferenceOptions{}, 0)
					}
					dst := M.ParseSocksaddr("cdn.example:443")
					failed4 := netip.MustParseAddr("192.0.2.1")
					failed6 := netip.MustParseAddr("2001:db8::1")
					good := netip.MustParseAddr("192.0.2.2")
					var failures, successes atomic.Int32
					for i, l := range leaves {
						s.members[i].state = balanceHealthy
						s.members[i].checked = time.Now()
						s.members[i].delay = 20
						l.dialTarget = func(_ context.Context, addr M.Socksaddr) (net.Conn, error) {
							if addr.Addr != good {
								failures.Add(1)
								return nil, syscall.ECONNREFUSED
							}
							successes.Add(1)
							c, peer := net.Pipe()
							peer.Close()
							return c, nil
						}
					}
					for _, addresses := range [][]netip.Addr{{failed6, failed4, good}, {failed4, failed6, good}} {
						meta := &adapter.InboundContext{Inbound: inbound, IPVersion: 4, Destination: dst, Domain: dst.Fqdn, DestinationAddresses: addresses}
						c, err := s.DialParallelNetwork(adapter.WithContext(context.Background(), meta), N.NetworkTCP, dst, addresses, nil, 0)
						if err != nil {
							t.Fatal(err)
						}
						c.Close()
						inbound = "tun-in"
					}
					if failures.Load() != 4 || successes.Load() != 2 {
						t.Fatalf("failed endpoints retried or good endpoint missed: failures=%d successes=%d", failures.Load(), successes.Load())
					}
					for _, l := range leaves {
						if !s.BandwidthHealthy(l.Tag()) {
							t.Fatal("address failure disabled a working node")
						}
					}
				})
			}
		}
	}
}

func TestOpenBoxLoadBalanceIdleTargetEviction(t *testing.T) {
	s, _ := balanceFixture(t, 1)
	now := time.Now()
	fresh := M.ParseSocksaddr("new.example:443")
	pending := M.ParseSocksaddr("pending.example:443")
	s.recordTargetFailure(0, pending, now.Add(-480*time.Hour), true)
	check, _ := s.reserveTargetCheck(now.Add(-480 * time.Hour))
	if check == nil {
		t.Fatal("missing pending check")
	}
	for i := 1; i < balanceTargetLimit; i++ {
		addr := M.ParseSocksaddr(fmt.Sprintf("x-%d.example:443", i))
		s.recordTargetFailure(0, addr, now.Add(-time.Duration(balanceTargetLimit-i)*time.Hour), true)
	}
	s.recordTargetFailure(0, fresh, now, false)
	if len(s.targets) != balanceTargetLimit || s.targets[balanceTargetKey{index: 0, destination: fresh}] != nil {
		t.Fatal("unconfirmed suspicion displaced a known fault")
	}
	s.recordTargetFailure(0, fresh, now, true)
	if len(s.targets) != balanceTargetLimit || s.targets[check.key] != check.entry || !s.targetExcludedLocked(0, fresh, now) {
		t.Fatal("idle entries blocked a new failure or evicted an active check")
	}
	if s.targetExcludedLocked(0, M.ParseSocksaddr("x-1.example:443"), now) {
		t.Fatal("oldest dormant entry retained")
	}
}

func TestOpenBoxLoadBalanceBoundedImmediateFailures(t *testing.T) {
	for _, weighted := range []bool{false, true} {
		for _, n := range []int{1, 2, 4, 24} {
			t.Run(fmt.Sprintf("weighted=%t/addresses=%d", weighted, n), func(t *testing.T) {
				s, leaves := balanceFixture(t, 84)
				if weighted {
					s.bandwidthEnabled = true
					s.history = urltest.NewHistoryStorage()
					defer s.history.Close()
				}
				var calls, packets atomic.Int32
				for i, l := range leaves {
					s.members[i].state = balanceHealthy
					s.members[i].checked = time.Now()
					s.members[i].delay = 20
					l.packet = func(context.Context) (net.PacketConn, error) {
						packets.Add(1)
						return nil, syscall.ECONNREFUSED
					}
					l.dialTarget = func(context.Context, M.Socksaddr) (net.Conn, error) {
						calls.Add(1)
						return nil, syscall.ECONNREFUSED
					}
				}
				dst := M.ParseSocksaddr("refused.example:443")
				var addresses []netip.Addr
				for j := range n {
					addresses = append(addresses, netip.AddrFrom4([4]byte{192, 0, 2, byte(j + 1)}))
				}
				ctx := adapter.WithContext(context.Background(), &adapter.InboundContext{Inbound: "tun-in", Destination: dst, DestinationAddresses: addresses})
				if c, err := s.DialParallelNetwork(ctx, N.NetworkTCP, dst, addresses, nil, 0); err == nil {
					c.Close()
					t.Fatal("dial should fail closed")
				}
				if got := calls.Load(); got != balanceMaxAttempts {
					t.Fatalf("got %d attempts, want %d", got, balanceMaxAttempts)
				}
				if c, _, err := s.ListenSerialNetworkPacket(ctx, dst, addresses, nil); err == nil {
					c.Close()
					t.Fatal("listen should fail closed")
				}
				if got := packets.Load(); got != balanceMaxAttempts {
					t.Fatalf("got %d UDP attempts, want %d", got, balanceMaxAttempts)
				}
				for _, m := range s.Status() {
					if m.Active != 0 {
						t.Fatal("leaked reservation", m)
					}
				}
			})
		}
	}
}

func TestOpenBoxLoadBalanceResolvedAddressTimeoutStillTriesNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, leaves := balanceFixture(t, 1)
		s.customTimeout = true
		s.timeout = 20 * time.Second
		dst := M.ParseSocksaddr("timeout.example:443")
		addresses := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}
		leaves[0].dialTarget = func(ctx context.Context, a M.Socksaddr) (net.Conn, error) {
			if a.Addr == addresses[0] {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			c, p := net.Pipe()
			p.Close()
			return c, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		ctx = adapter.WithContext(ctx, &adapter.InboundContext{Destination: dst, DestinationAddresses: addresses})
		start := time.Now()
		c, err := s.DialParallelNetwork(ctx, N.NetworkTCP, dst, addresses, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Fatalf("first address consumed %v", elapsed)
		}
	})
}

func TestOpenBoxLoadBalanceLongAnswerKeepsAlternateFamily(t *testing.T) {
	s, leaves := balanceFixture(t, 1)
	dst := M.ParseSocksaddr("cdn.example:443")
	var addresses []netip.Addr
	for j := range balanceMaxAttempts + 2 {
		addresses = append(addresses, netip.AddrFrom4([4]byte{192, 0, 2, byte(j + 1)}))
	}
	good := netip.MustParseAddr("2001:db8::1")
	addresses = append(addresses, good)
	var calls atomic.Int32
	leaves[0].dialTarget = func(_ context.Context, addr M.Socksaddr) (net.Conn, error) {
		calls.Add(1)
		if addr.Addr != good {
			return nil, syscall.ECONNREFUSED
		}
		c, p := net.Pipe()
		p.Close()
		return c, nil
	}
	c, err := s.DialParallelNetwork(context.Background(), N.NetworkTCP, dst, addresses, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if calls.Load() != balanceMaxAttempts || addresses[balanceMaxAttempts-1].Is6() || !s.members[0].failed[0].IsZero() {
		t.Fatalf("attempts=%d mutated addresses=%v node failure=%v", calls.Load(), addresses, s.members[0].failed[0])
	}
}

func TestOpenBoxLoadBalanceResolvedMemberRotation(t *testing.T) {
	for _, weighted := range []bool{false, true} {
		t.Run(fmt.Sprintf("weighted=%t", weighted), func(t *testing.T) {
			s, leaves := balanceFixture(t, 2)
			if weighted {
				s.bandwidthEnabled = true
				s.history = urltest.NewHistoryStorage()
				defer s.history.Close()
			}
			now := time.Now().Truncate(time.Millisecond)
			s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 20}, now)
			s.finishCheck(1, urltest.ProbeResult{Time: now, Delay: 100}, now)
			var calls atomic.Int32
			leaves[0].dial = func(context.Context) (net.Conn, error) {
				calls.Add(1)
				return nil, syscall.ECONNREFUSED
			}
			var addresses []netip.Addr
			for j := range balanceMaxAttempts {
				addresses = append(addresses, netip.AddrFrom4([4]byte{192, 0, 2, byte(j + 1)}))
			}
			dst := M.ParseSocksaddr("multi.example:443")
			c, err := s.DialParallelNetwork(context.Background(), N.NetworkTCP, dst, addresses, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if calls.Load() > 1 || len(leaves[1].peers) != 1 {
				t.Fatalf("first member retried %d times before trying a working peer", calls.Load())
			}
		})
	}
}

func TestOpenBoxLoadBalanceKeepsOnlyUnreplaceableStreams(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		for _, state := range []balanceHealthState{balanceDown, balanceRecovering} {
			t.Run(fmt.Sprintf("pinned=%t/%s", pinned, state), func(t *testing.T) {
				s, leaves := balanceFixture(t, 2)
				now := time.Now().Truncate(time.Millisecond)
				s.finishCheck(0, urltest.ProbeResult{Time: now, Delay: 20}, now)
				blocked := M.ParseSocksaddr("cdn.example:443")
				other := M.ParseSocksaddr("other.example:443")
				ip1 := netip.MustParseAddr("192.0.2.1")
				ip2 := netip.MustParseAddr("192.0.2.2")
				dial := func(dst M.Socksaddr, ip netip.Addr) (net.Conn, net.Conn) {
					t.Helper()
					var conn net.Conn
					var err error
					if pinned {
						conn, err = s.DialParallelNetwork(context.Background(), N.NetworkTCP, dst, []netip.Addr{ip}, nil, 0)
					} else {
						conn, err = s.DialContext(context.Background(), N.NetworkTCP, dst)
					}
					if err != nil {
						t.Fatal(err)
					}
					if len(leaves[0].peers) != 1 {
						t.Fatal("test stream routed to wrong member")
					}
					return conn, <-leaves[0].peers
				}
				if pinned {
					other = blocked // same domain, different endpoint
				}
				c0, p0 := dial(blocked, ip1)
				defer c0.Close()
				defer p0.Close()
				c1, p1 := dial(other, ip2)
				defer c1.Close()
				defer p1.Close()
				s.finishCheck(1, urltest.ProbeResult{Time: now, Delay: 20}, now)
				if pinned {
					s.recordTargetFailure(1, blocked, now, true, M.SocksaddrFrom(ip1, blocked.Port))
				} else {
					s.recordTargetFailure(1, blocked, now, true)
				}
				for _, fault := range s.targets {
					fault.state = state
				}
				for j := 1; j <= balanceFall; j++ {
					at := now.Add(time.Duration(j) * time.Second)
					s.finishCheck(0, urltest.ProbeResult{Time: at, Err: errors.New("down")}, at)
				}
				_ = p1.SetReadDeadline(time.Now().Add(time.Second))
				if _, err := p1.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
					t.Fatalf("did not interrupt replaceable stream: %v", err)
				}
				go func() { _, _ = p0.Write([]byte("ok")) }()
				_ = c0.SetReadDeadline(time.Now().Add(time.Second))
				var buf [2]byte
				if _, err := io.ReadFull(c0, buf[:]); err != nil || string(buf[:]) != "ok" {
					t.Fatalf("lost only working stream for target: %v", err)
				}
				if len(s.members[0].streams) != 1 || s.members[0].active[0] != 1 {
					t.Fatal("active stream accounting diverged")
				}
				c0.Close()
				if s.members[0].streams != nil || s.members[0].active[0] != 0 {
					t.Fatal("last stream did not detach")
				}
			})
		}
	}
}
