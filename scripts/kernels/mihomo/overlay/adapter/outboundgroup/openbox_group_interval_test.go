//go:build go1.25

package outboundgroup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/adapter/provider"
	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/common/utils"
	OB "github.com/metacubex/mihomo/component/openbox"
	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	"github.com/stretchr/testify/require"
)

type intervalTestProxy struct {
	C.Proxy
	checks chan time.Time
}

func (p intervalTestProxy) URLTest(context.Context, string, utils.IntRanges[uint16]) (uint16, error) {
	p.checks <- time.Now()
	return 1, nil
}

func TestOpenBoxAutomaticGroupPreciseInterval(t *testing.T) {
	// The upstream module's go directive predates synchronous timer channels.
	debug := os.Getenv("GODEBUG")
	t.Setenv("GODEBUG", debug+",asynctimerchan=0")
	synctest.Test(t, func(t *testing.T) {
		checks := make(chan time.Time, 2)
		direct := adapter.NewProxy(outbound.NewDirect())
		proxy := intervalTestProxy{Proxy: direct, checks: checks}
		proxies := map[string]C.Proxy{"DIRECT": proxy}
		providers := map[string]P.ProxyProvider{}
		group, err := ParseProxyGroup(map[string]any{
			"name": "test", "type": "url-test", "url": "http://test.invalid",
			"proxies": []string{"DIRECT"}, "empty-fallback": "DIRECT",
			"openbox": map[string]any{}, "openbox-health-check-interval": "7.5s",
			"lazy": false,
		}, proxies, providers, nil, nil)
		require.NoError(t, err)
		require.Equal(t, 7500*time.Millisecond, group.(*OpenBoxGroup).interval)
		p := providers["test"].(*provider.CompatibleProvider)
		defer p.Close()
		require.NoError(t, p.Initial())
		synctest.Wait()
		require.Len(t, checks, 1)
		start := <-checks

		time.Sleep(7500*time.Millisecond - time.Nanosecond)
		synctest.Wait()
		require.Empty(t, checks)

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		require.Len(t, checks, 1)
		require.Equal(t, 7500*time.Millisecond, (<-checks).Sub(start))
	})
}

type dialStubAdapter struct {
	*outbound.Base
	dial  func(context.Context, *C.Metadata) (C.Conn, error)
	calls atomic.Int32
}

func (a *dialStubAdapter) DialContext(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	a.calls.Add(1)
	if a.dial != nil {
		return a.dial(ctx, m)
	}
	left, right := net.Pipe()
	go func() { _ = right.Close() }()
	return outbound.NewConn(left, a), nil
}

func TestOpenBoxGroupDialFallbackAndBalanceHedging(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	defer func() { OB.ProbeSpacing = prevSpacing }()

	var aBizCalls atomic.Int32
	aAdapter := &dialStubAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "stub-a", Type: C.Vless, UDP: false}),
		dial: func(_ context.Context, m *C.Metadata) (C.Conn, error) {
			if m != nil && m.Host == "example.invalid" {
				aBizCalls.Add(1)
			}
			return nil, errors.New("refused")
		},
	}
	bAdapter := &dialStubAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "stub-b", Type: C.Vless, UDP: true}),
	}
	pa, pb := adapter.NewProxy(aAdapter), adapter.NewProxy(bAdapter)
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}
	group, err := ParseProxyGroup(map[string]any{
		"name": "fallback-urltest", "type": "url-test", "url": "http://probe.invalid",
		"proxies": []string{pa.Name(), pb.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{},
	}, map[string]C.Proxy{pa.Name(): pa, pb.Name(): pb, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	g := group.(*OpenBoxGroup)
	defer providers[g.Name()].(*provider.CompatibleProvider).Close()

	_, _ = OB.Probe(context.Background(), pa, OB.Condition(pa.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 10, nil })
	_, _ = OB.Probe(context.Background(), pb, OB.Condition(pb.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 30, nil })
	// UDP Unwrap must pick UDP-capable pb without hijacking TCP currentTCP.
	require.Equal(t, pb.Name(), g.Unwrap(&C.Metadata{NetWork: C.UDP}, false).Name())
	require.Equal(t, pa.Name(), g.Unwrap(&C.Metadata{NetWork: C.TCP}, false).Name())

	conn, err := g.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "example.invalid", DstPort: 443})
	require.NoError(t, err)
	require.Equal(t, int32(1), aBizCalls.Load())
	require.Equal(t, int32(1), bAdapter.calls.Load())
	_ = conn.Close()
	// Wait for background critical probe triggered by recordDialFailure to complete cleanly.
	probeDeadline := time.Now().Add(time.Second)
	for OB.Result(OB.Condition(pa.Name(), g.testUrl, g.expectedStatus)).Err == nil && time.Now().Before(probeDeadline) {
		time.Sleep(time.Millisecond)
	}
	// Cooldown keeps subsequent immediate TCP selection off failed stub-a.
	require.Equal(t, pb.Name(), g.Unwrap(&C.Metadata{NetWork: C.TCP}, false).Name())

	// Balance hedging: stalled node-0 loses to node-1 after 200ms stagger, and releaseConn preserves Upstream().
	stalled := &dialStubAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "lb-stall", Type: C.Vless, UDP: true}),
		dial: func(ctx context.Context, _ *C.Metadata) (C.Conn, error) { <-ctx.Done(); return nil, ctx.Err() },
	}
	fast := &dialStubAdapter{
		Base: outbound.NewBase(outbound.BaseOption{Name: "lb-fast", Type: C.Vless, UDP: true}),
	}
	ps, pf := adapter.NewProxy(stalled), adapter.NewProxy(fast)
	lbProviders := map[string]P.ProxyProvider{}
	lbGroup, err := ParseProxyGroup(map[string]any{
		"name": "hedge-lb", "type": "load-balance", "url": "http://probe.invalid",
		"proxies": []string{ps.Name(), pf.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{},
	}, map[string]C.Proxy{ps.Name(): ps, pf.Name(): pf, fallback.Name(): fallback}, lbProviders, nil, nil)
	require.NoError(t, err)
	lb := lbGroup.(*OpenBoxGroup)
	defer lbProviders[lb.Name()].(*provider.CompatibleProvider).Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	lbConn, err := lb.DialContext(ctx, &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "hedge.invalid", DstPort: 443})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 700*time.Millisecond)
	// Verify releaseConn implements Upstream() so N.NeedHandshake can traverse wrappers.
	rc := &releaseConn{Conn: lbConn, release: func() {}}
	require.Equal(t, any(lbConn), rc.Upstream())
	_ = N.NeedHandshake(rc)
	_ = lbConn.Close()
}

func TestOpenBoxGroupScoredFallbackEscapeGradientAndSlowTrialOrder(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	defer func() {
		OB.ProbeSpacing = prevSpacing
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
	}()

	makeProxy := func(name string, dial func(context.Context, *C.Metadata) (C.Conn, error)) (C.Proxy, *dialStubAdapter) {
		a := &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
			dial: dial,
		}
		return adapter.NewProxy(a), a
	}

	// 1. All-unmeasured URLTest keeps scoring (steady node beats jittery lower-last-delay node).
	pJittery, _ := makeProxy("allunm-jittery", nil)
	pSteady, _ := makeProxy("allunm-steady", nil)
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}
	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "allunm-urltest", "type": "url-test", "url": "http://allunm.invalid",
		"proxies": []string{pJittery.Name(), pSteady.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, map[string]C.Proxy{pJittery.Name(): pJittery, pSteady.Name(): pSteady, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()
	for _, d := range []uint16{40, 180, 40, 180} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pJittery, OB.Condition(pJittery.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	for _, d := range []uint16{90, 92, 90, 92} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pSteady, OB.Condition(pSteady.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	require.Equal(t, pSteady.Name(), ut.Now())

}

func TestOpenBoxBalanceHedgePreservesFloorAndURLTestRetryTierOrder(t *testing.T) {
	defer func() {
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
		OB.SetGroupInspector(nil)
	}()

	makeProxy := func(name string, dial func(context.Context, *C.Metadata) (C.Conn, error)) (C.Proxy, *dialStubAdapter) {
		a := &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
			dial: dial,
		}
		return adapter.NewProxy(a), a
	}

	pTop, _ := makeProxy("hedge-top", func(ctx context.Context, _ *C.Metadata) (C.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	pPeer, peerStub := makeProxy("hedge-peer", func(ctx context.Context, _ *C.Metadata) (C.Conn, error) {
		select {
		case <-time.After(15 * time.Millisecond):
			left, right := net.Pipe()
			go func() { _ = right.Close() }()
			return outbound.NewConn(left, outbound.NewBase(outbound.BaseOption{Name: "hedge-peer", Type: C.Vless, UDP: true})), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	pLow, lowStub := makeProxy("hedge-low", nil)
	pUnm, unmStub := makeProxy("hedge-unm", nil)
	pFailed, failedStub := makeProxy("hedge-failed", nil)
	fallback := adapter.NewProxy(outbound.NewDirect())

	proxyMap := map[string]C.Proxy{
		pTop.Name():     pTop,
		pPeer.Name():    pPeer,
		pLow.Name():     pLow,
		pUnm.Name():     pUnm,
		pFailed.Name():  pFailed,
		fallback.Name(): fallback,
	}
	names := []string{pTop.Name(), pPeer.Name(), pLow.Name(), pUnm.Name(), pFailed.Name()}
	providers := map[string]P.ProxyProvider{}
	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "hedge-floor-lb", "type": "load-balance", "url": "http://hedge-floor.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	seed := func(p C.Proxy, delays ...uint16) {
		for _, d := range delays {
			delay := d
			_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), lb.testUrl, lb.expectedStatus),
				func(context.Context) (uint16, error) { return delay, nil })
			require.NoError(t, err)
		}
	}
	seed(pTop, 30, 32)         // 100 pts (floor = 75)
	seed(pPeer, 200, 235, 200) // 89 pts (>= 75)
	seed(pLow, 260, 310, 260)  // 70 pts (< 75, must stay blocked during hedge!)
	seed(pUnm, 35, 37)         // 70 pts Tier 1
	seed(pFailed, 15, 16)      // 70 pts Tier 0

	nowMs := time.Now().UnixMilli()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pTop.Name():  {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		pPeer.Name(): {Mbps: 100, At: nowMs, PeriodMs: 7200000},
		pLow.Name():  {Mbps: 10, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		pFailed.Name(): {At: nowMs, PeriodMs: 7200000},
	})
	for range 5 {
		OB.Bandwidth.Reserve(pPeer.Name(), []string{"ext"})
		defer OB.Bandwidth.Release(pPeer.Name(), []string{"ext"})
	}

	conn, err := lb.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "hedge-floor.invalid", DstPort: 443})
	require.NoError(t, err)
	_ = conn.Close()
	require.Equal(t, int32(1), peerStub.calls.Load())
	require.Equal(t, int32(0), lowStub.calls.Load())
	require.Equal(t, int32(0), unmStub.calls.Load())
	require.Equal(t, int32(0), failedStub.calls.Load())

	// Exhausting qualified main pool descends cleanly: low (Tier 2) -> unm (Tier 1) -> failed (Tier 0).
	for _, tc := range []struct {
		tried map[string]bool
		want  string
	}{
		{map[string]bool{pTop.Name(): true}, pPeer.Name()},
		{map[string]bool{pTop.Name(): true, pPeer.Name(): true}, pLow.Name()},
		{map[string]bool{pTop.Name(): true, pPeer.Name(): true, pLow.Name(): true}, pUnm.Name()},
		{map[string]bool{pTop.Name(): true, pPeer.Name(): true, pLow.Name(): true, pUnm.Name(): true}, pFailed.Name()},
	} {
		picked := lb.pick(nil, tc.tried, true)
		OB.Bandwidth.Release(picked.Name(), []string{lb.Name()})
		require.Equal(t, tc.want, picked.Name())
	}

	// URLTest retry: top fails -> peer fails -> low succeeds (ahead of unm/failed),
	// and target-filtered retry must not overwrite global currentTCP.
	rTop, _ := makeProxy("ut-retry-top", func(context.Context, *C.Metadata) (C.Conn, error) { return nil, errors.New("refused") })
	rPeer, _ := makeProxy("ut-retry-peer", func(context.Context, *C.Metadata) (C.Conn, error) { return nil, errors.New("refused") })
	rLow, rLowStub := makeProxy("ut-retry-low", nil)
	rUnm, rUnmStub := makeProxy("ut-retry-unm", nil)
	rFailed, rFailedStub := makeProxy("ut-retry-failed", nil)
	utMap := map[string]C.Proxy{
		rTop.Name(): rTop, rPeer.Name(): rPeer, rLow.Name(): rLow, rUnm.Name(): rUnm, rFailed.Name(): rFailed, fallback.Name(): fallback,
	}
	utNames := []string{rFailed.Name(), rUnm.Name(), rLow.Name(), rPeer.Name(), rTop.Name()}
	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "ut-retry-order", "type": "url-test", "url": "http://ut-retry.invalid",
		"proxies": utNames, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, utMap, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()
	for p, ds := range map[C.Proxy][]uint16{
		rTop: {30, 32}, rPeer: {90, 100, 90}, rLow: {120, 140, 120}, rUnm: {35, 37}, rFailed: {15, 16},
	} {
		for _, d := range ds {
			delay := d
			_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), ut.testUrl, ut.expectedStatus),
				func(context.Context) (uint16, error) { return delay, nil })
			require.NoError(t, err)
		}
	}
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		rTop.Name():  {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		rPeer.Name(): {Mbps: 100, At: nowMs, PeriodMs: 7200000},
		rLow.Name():  {Mbps: 10, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		rFailed.Name(): {At: nowMs, PeriodMs: 7200000},
	})
	ut.Reselect()
	require.Equal(t, rTop.Name(), ut.Now())

	// Dial retry walks past the failing current member to a healthy lower-tier member
	// without changing the global currentTCP selection.
	meta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "ut-retry.invalid", DstPort: 443}
	utConn, err := ut.DialContext(context.Background(), meta)
	require.NoError(t, err)
	_ = utConn.Close()
	require.Equal(t, int32(1), rLowStub.calls.Load())
	require.Equal(t, int32(0), rUnmStub.calls.Load())
	require.Equal(t, int32(0), rFailedStub.calls.Load())
	ut.mu.Lock()
	curTCP := ut.currentTCP
	ut.mu.Unlock()
	require.Equal(t, rTop.Name(), curTCP.Name())
}

func TestOpenBoxGroupLargePoolAntiStarvationFreshWindow(t *testing.T) {
	defer func() {
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
	}()

	fallback := adapter.NewProxy(outbound.NewDirect())
	proxyMap := map[string]C.Proxy{fallback.Name(): fallback}
	names := make([]string, 0, 300)
	for i := 0; i < 300; i++ {
		name := "big-node-" + time.Duration(i).String()
		p := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true})})
		proxyMap[name] = p
		names = append(names, name)
	}
	providers := map[string]P.ProxyProvider{}
	groupRaw, err := ParseProxyGroup(map[string]any{
		"name": "big-60s-lb", "type": "load-balance", "url": "http://big-pool.invalid",
		"proxies": names, "empty-fallback": fallback.Name(), "interval": 60,
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := groupRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	require.Greater(t, lb.freshWindow(), 200*time.Second)
	require.LessOrEqual(t, lb.freshWindow(), 10*time.Minute)
}

func TestOpenBoxGroupColdStart96NodesNeverHijackedByFailedKnownAndFallsBackSafely(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	OB.Reset(nil)
	OB.SetGroupInspector(func(any, OB.ProbeCondition) (bool, bool) { return true, false })
	defer func() {
		OB.SetGroupInspector(nil)
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
		OB.Reset(nil)
		OB.ProbeSpacing = prevSpacing
	}()

	nowMs := time.Now().UnixMilli()
	fallback := adapter.NewProxy(outbound.NewDirect())
	proxyMap := map[string]C.Proxy{fallback.Name(): fallback}
	names := make([]string, 0, 96)
	stubs := make([]*dialStubAdapter, 96)
	proxies := make([]C.Proxy, 96)
	samples := map[string]OB.BandwidthSample{}
	failed := map[string]OB.BandwidthSample{}
	var n40Biz, n41Biz atomic.Int32

	// Replicate exact .1 cold-start incident: 96 nodes in group:
	// - indices 0..2: 3 failed (Tier-0) NICE nodes that completed initial probe first (known)
	// - indices 3..55: 53 HasFreshSample (Tier-2) nodes still unprobed (unknown), with node-40 highest clean (300 Mbps)
	// - indices 56..95: 40 unmeasured (Tier-1) nodes still unprobed (unknown)
	for i := 0; i < 96; i++ {
		idx := i
		name := fmt.Sprintf("cold96-node-%02d", i)
		stub := &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
		}
		if idx == 40 {
			stub.dial = func(_ context.Context, m *C.Metadata) (C.Conn, error) {
				if m != nil && m.Host == "cold-dial.invalid" {
					n40Biz.Add(1)
					return nil, errors.New("cold-dial-refused")
				}
				return nil, errors.New("probe-stub")
			}
		} else if idx == 41 {
			stub.dial = func(_ context.Context, m *C.Metadata) (C.Conn, error) {
				if m != nil && m.Host == "cold-dial.invalid" {
					n41Biz.Add(1)
					left, right := net.Pipe()
					go func() { _ = right.Close() }()
					return outbound.NewConn(left, stub), nil
				}
				return nil, errors.New("probe-stub")
			}
		} else {
			stub.dial = func(_ context.Context, m *C.Metadata) (C.Conn, error) {
				if m != nil && m.Host == "cold-dial.invalid" {
					left, right := net.Pipe()
					go func() { _ = right.Close() }()
					return outbound.NewConn(left, stub), nil
				}
				return nil, errors.New("probe-stub")
			}
		}
		p := adapter.NewProxy(stub)
		stubs[i] = stub
		proxies[i] = p
		proxyMap[name] = p
		names = append(names, name)
		if i < 3 {
			failed[name] = OB.BandwidthSample{At: nowMs, PeriodMs: 7200000}
		} else if i < 56 {
			mbps := 20.0 + float64(i)
			fw := 0.0
			if i == 40 {
				mbps = 300
			} else if i == 41 {
				mbps = 260
			} else if i == 42 {
				mbps = 300
				fw = 2.0 // penalized below node-40 & node-41
			}
			samples[name] = OB.BandwidthSample{Mbps: mbps, At: nowMs, PeriodMs: 7200000, FailWeight: fw}
		}
	}

	providers := map[string]P.ProxyProvider{}
	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "cold96-lb", "type": "load-balance", "url": "http://cold96-lb.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "cold96-ut", "type": "url-test", "url": "http://cold96-ut.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()

	// Seed only the 3 failed NICE nodes as healthy (known) on both LB and UT test URLs.
	for i := 0; i < 3; i++ {
		for _, g := range []*OpenBoxGroup{lb, ut} {
			_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), proxies[i], OB.Condition(proxies[i].Name(), g.testUrl, g.expectedStatus),
				func(context.Context) (uint16, error) { return 20, nil })
			require.NoError(t, err)
		}
	}
	OB.Bandwidth.Replace(samples)
	OB.Bandwidth.SetFailed(failed)

	// 1. Confirmed healthy nodes exist (00..02): neither URLTest nor LoadBalance may allow
	// unprobed/dead Tier-2 unknown node-40 to hijack real traffic! Both must route to healthy
	// nodes while asynchronously triggering critical probe on top unprobed node-40.
	require.Less(t, ut.Now(), "cold96-node-03")
	require.Less(t, lb.Now(), "cold96-node-03")
	pickedLB := lb.pick(nil, nil, true)
	OB.Bandwidth.Release(pickedLB.Name(), []string{lb.Name()})
	require.Less(t, pickedLB.Name(), "cold96-node-03")
	// Cold-start selection with reserve=true must record dialProbeAt and trigger critical probe on node-40.
	lb.mu.Lock()
	probeTriggered := !lb.dialProbeAt["cold96-node-40"].IsZero()
	lb.mu.Unlock()
	require.True(t, probeTriggered, "healthy-first LB pick did not fast-track critical probe for top unprobed node-40")

	// Wait for node-40's background probe triggered above to complete before testing pure cold start.
	probeWaitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(probeWaitDeadline) {
		q := OB.Queue()
		if !OB.Result(OB.Condition("cold96-node-40", lb.testUrl, lb.expectedStatus)).Time.IsZero() &&
			q["running"] == 0 && q["critical"] == 0 && q["interactive"] == 0 && q["background"] == 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Once Tier-2 node-41 passes its probe and becomes confirmed healthy, it immediately takes over!
	for _, g := range []*OpenBoxGroup{lb, ut} {
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), proxies[41], OB.Condition(proxies[41].Name(), g.testUrl, g.expectedStatus),
			func(context.Context) (uint16, error) { return 30, nil })
		require.NoError(t, err)
	}
	ut.Reselect()
	require.Equal(t, "cold96-node-41", ut.Now())
	pickedAfter := lb.pick(nil, nil, true)
	OB.Bandwidth.Release(pickedAfter.Name(), []string{lb.Name()})
	require.Equal(t, "cold96-node-41", pickedAfter.Name())

	// 2. When NO confirmed healthy node remains untried, safely fall back to Tier-2 unknown -> Tier-1 unknown!
	triedKnown := map[string]bool{
		proxies[0].Name(): true, proxies[1].Name(): true, proxies[2].Name(): true,
		proxies[40].Name(): true, proxies[41].Name(): true,
	}
	pickedT2 := lb.pick(nil, triedKnown, true)
	OB.Bandwidth.Release(pickedT2.Name(), []string{lb.Name()})
	require.GreaterOrEqual(t, pickedT2.Name(), "cold96-node-03")
	require.Less(t, pickedT2.Name(), "cold96-node-56")

	triedKnownAndT2 := map[string]bool{proxies[0].Name(): true, proxies[1].Name(): true, proxies[2].Name(): true}
	for i := 3; i < 56; i++ {
		triedKnownAndT2[proxies[i].Name()] = true
	}
	pickedT1 := lb.pick(nil, triedKnownAndT2, true)
	OB.Bandwidth.Release(pickedT1.Name(), []string{lb.Name()})
	require.GreaterOrEqual(t, pickedT1.Name(), "cold96-node-56")
	require.LessOrEqual(t, pickedT1.Name(), "cold96-node-95")

	// 3. Pure cold-start URLTest (0 confirmed healthy nodes): falls back to top Tier-2 unknown
	// without locking the 60s hold timer, and dial fallback skips failed node-40 to node-41.
	coldUTRaw, err := ParseProxyGroup(map[string]any{
		"name": "cold96-ut-pure", "type": "url-test", "url": "http://cold96-ut-pure.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	coldUT := coldUTRaw.(*OpenBoxGroup)
	defer providers[coldUT.Name()].(*provider.CompatibleProvider).Close()
	require.Equal(t, "cold96-node-40", coldUT.Now())
	coldUT.Reselect()
	coldUT.mu.Lock()
	require.True(t, coldUT.sinceTCP.IsZero(), "pure cold-start unprobed URLTest should not start 60s hold")
	coldUT.mu.Unlock()
	conn, err := coldUT.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "cold-dial.invalid", DstPort: 443})
	require.NoError(t, err)
	_ = conn.Close()
	require.Equal(t, int32(1), n40Biz.Load())
	require.Equal(t, int32(1), n41Biz.Load())
	for i := 0; i < 3; i++ {
		require.Equal(t, int32(0), stubs[i].calls.Load(), "failed NICE node %d should not have been dialed", i)
	}

	// Wait for all async cold-start critical probes triggered above to complete before defer restores OB.ProbeSpacing.
	waitProbes := []OB.ProbeCondition{
		OB.Condition(pickedT2.Name(), lb.testUrl, lb.expectedStatus),
		OB.Condition(pickedT1.Name(), lb.testUrl, lb.expectedStatus),
		OB.Condition("cold96-node-40", coldUT.testUrl, coldUT.expectedStatus),
		OB.Condition("cold96-node-41", coldUT.testUrl, coldUT.expectedStatus),
	}
	probeWaitDeadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(probeWaitDeadline) {
		allDone := true
		for _, cond := range waitProbes {
			if OB.Result(cond).Time.IsZero() {
				allDone = false
				break
			}
		}
		q := OB.Queue()
		if allDone && q["running"] == 0 && q["critical"] == 0 && q["interactive"] == 0 && q["background"] == 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// 4. AccelerateBandwidthProbes fast-tracks unprobed HasFreshSample nodes (prioritizing highest bandwidth).
	accelProbed := make(chan string, 4)
	accFast := intervalTestProxy{Proxy: adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "accel-fast", Type: C.Vless, UDP: true})}), checks: make(chan time.Time, 1)}
	accSlow := intervalTestProxy{Proxy: adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "accel-slow", Type: C.Vless, UDP: true})}), checks: make(chan time.Time, 1)}
	accFailed := intervalTestProxy{Proxy: adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "accel-failed", Type: C.Vless, UDP: true})}), checks: make(chan time.Time, 1)}
	accMap := map[string]C.Proxy{accFailed.Name(): accFailed, accSlow.Name(): accSlow, accFast.Name(): accFast, fallback.Name(): fallback}
	accProviders := map[string]P.ProxyProvider{}
	accRaw, err := ParseProxyGroup(map[string]any{
		"name": "accel-ut", "type": "url-test", "url": "http://accel.invalid",
		"proxies": []string{accFailed.Name(), accSlow.Name(), accFast.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, accMap, accProviders, nil, nil)
	require.NoError(t, err)
	accGroup := accRaw.(*OpenBoxGroup)
	defer accProviders[accGroup.Name()].(*provider.CompatibleProvider).Close()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		accFast.Name(): {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		accSlow.Name(): {Mbps: 20, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		accFailed.Name(): {At: nowMs, PeriodMs: 7200000},
	})
	accGroup.AccelerateBandwidthProbes()
	deadline := time.Now().Add(2 * time.Second)
	for len(accelProbed) < 2 && time.Now().Before(deadline) {
		select {
		case <-accFast.checks:
			accelProbed <- accFast.Name()
		case <-accSlow.checks:
			accelProbed <- accSlow.Name()
		case <-accFailed.checks:
			t.Fatal("AccelerateBandwidthProbes unexpectedly probed download-failed node")
		case <-time.After(5 * time.Millisecond):
		}
	}
	require.Equal(t, 2, len(accelProbed), "AccelerateBandwidthProbes did not probe both unprobed HasFreshSample nodes")
	// Wait for accelRunning to finish cleanly before test exits.
	for accGroup.accelRunning.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	require.False(t, accGroup.accelRunning.Load())
}

func TestOpenBoxGroupMarshalJSONAndNowAreStrictlyReadOnly(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	OB.Reset(nil)
	defer func() {
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
		OB.Reset(nil)
		OB.ProbeSpacing = prevSpacing
	}()

	fallback := adapter.NewProxy(outbound.NewDirect())
	pa := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "ro-a", Type: C.Vless, UDP: true})})
	pb := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "ro-b", Type: C.Vless, UDP: true})})
	proxyMap := map[string]C.Proxy{pa.Name(): pa, pb.Name(): pb, fallback.Name(): fallback}
	providers := map[string]P.ProxyProvider{}

	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "ro-ut", "type": "url-test", "url": "http://ro-ut.invalid",
		"proxies": []string{pa.Name(), pb.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()

	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "ro-lb", "type": "load-balance", "url": "http://ro-lb.invalid",
		"proxies": []string{pa.Name(), pb.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	for _, g := range []*OpenBoxGroup{ut, lb} {
		_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pa, OB.Condition(pa.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 30, nil })
		_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pb, OB.Condition(pb.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 40, nil })
	}
	nowMs := time.Now().UnixMilli()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pa.Name(): {Mbps: 250, At: nowMs, PeriodMs: 7200000},
		pb.Name(): {Mbps: 200, At: nowMs, PeriodMs: 7200000},
	})

	// Before any Reselect/DialContext, MarshalJSON and Now must leave currentTCP/sinceTCP nil/zero!
	for range 5 {
		_, err := ut.MarshalJSON()
		require.NoError(t, err)
		require.Equal(t, pa.Name(), ut.Now())
		_, err = lb.MarshalJSON()
		require.NoError(t, err)
		require.Equal(t, pa.Name(), lb.Now())
	}
	ut.mu.Lock()
	require.Nil(t, ut.currentTCP, "read-only MarshalJSON/Now mutated url-test currentTCP")
	require.True(t, ut.sinceTCP.IsZero(), "read-only MarshalJSON/Now mutated url-test sinceTCP")
	ut.mu.Unlock()
	lb.mu.Lock()
	require.Nil(t, lb.currentTCP, "read-only MarshalJSON/Now mutated load-balance currentTCP")
	require.True(t, lb.sinceTCP.IsZero(), "read-only MarshalJSON/Now mutated load-balance sinceTCP")
	require.Equal(t, 0, lb.cursor, "read-only MarshalJSON/Now mutated load-balance cursor")
	lb.mu.Unlock()

	// After committing currentTCP via Reselect, even when pb becomes slightly better (+4 pts < 15-pt hold),
	// MarshalJSON/Now must respect the 60s hold AND never reset sinceTCP or overwrite currentTCP!
	ut.Reselect()
	ut.mu.Lock()
	origCurrent := ut.currentTCP
	origSince := ut.sinceTCP
	ut.mu.Unlock()
	require.Equal(t, pa, origCurrent)
	require.False(t, origSince.IsZero())

	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pa.Name(): {Mbps: 100, At: nowMs, PeriodMs: 7200000},
		pb.Name(): {Mbps: 250, At: nowMs, PeriodMs: 7200000},
	})
	for range 5 {
		raw, err := ut.MarshalJSON()
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		require.Equal(t, pa.Name(), decoded["now"], "MarshalJSON broke 60s hold")
	}
	ut.mu.Lock()
	require.Equal(t, origCurrent, ut.currentTCP, "MarshalJSON overwrote currentTCP")
	require.Equal(t, origSince, ut.sinceTCP, "MarshalJSON disturbed sinceTCP debounce timer")
	ut.mu.Unlock()
}

func TestOpenBoxBalanceRetriesBeyondParallelCapInLargePool(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	OB.Reset(nil)
	defer func() {
		OB.Reset(nil)
		OB.ProbeSpacing = prevSpacing
	}()

	fallback := adapter.NewProxy(outbound.NewDirect())
	proxyMap := map[string]C.Proxy{fallback.Name(): fallback}
	names := make([]string, 0, 15)
	var failedCalls atomic.Int32
	var survivorCalls atomic.Int32
	proxies := make([]C.Proxy, 15)

	// 15-node pool: first 14 nodes immediately fail dial (far exceeding openBoxBalanceParallel=4),
	// only node-14 succeeds. dialBalance must continue trying past 4 until finding node-14!
	for i := 0; i < 15; i++ {
		idx := i
		name := fmt.Sprintf("retry15-node-%02d", i)
		stub := &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
		}
		stub.dial = func(_ context.Context, m *C.Metadata) (C.Conn, error) {
			if m != nil && m.Host == "retry-target.invalid" {
				if idx < 14 {
					failedCalls.Add(1)
					return nil, syscall.ECONNREFUSED
				}
				survivorCalls.Add(1)
			}
			left, right := net.Pipe()
			go func() { _ = right.Close() }()
			return outbound.NewConn(left, stub), nil
		}
		p := adapter.NewProxy(stub)
		proxies[i] = p
		proxyMap[name] = p
		names = append(names, name)
	}
	providers := map[string]P.ProxyProvider{}
	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "retry15-lb", "type": "load-balance", "url": "http://retry15.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	for _, p := range proxies {
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), lb.testUrl, lb.expectedStatus),
			func(context.Context) (uint16, error) { return 30, nil })
		require.NoError(t, err)
	}

	conn, err := lb.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "retry-target.invalid", DstPort: 443})
	require.NoError(t, err, "dialBalance gave up after 4 failed nodes instead of continuing to healthy nodes")
	_ = conn.Close()
	require.Greater(t, failedCalls.Load(), int32(openBoxBalanceParallel))
	require.Equal(t, int32(1), survivorCalls.Load())
}

func TestOpenBoxGroupConnReplaceableAndReleaseSemantics(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	OB.Reset(nil)
	defer func() {
		OB.Reset(nil)
		OB.ProbeSpacing = prevSpacing
	}()

	var lastRawLeft atomic.Pointer[net.Conn]
	makeEchoStub := func(name string) C.Proxy {
		var stub *dialStubAdapter
		stub = &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
			dial: func(_ context.Context, _ *C.Metadata) (C.Conn, error) {
				left, right := net.Pipe()
				go func() {
					defer right.Close()
					buf := make([]byte, 64)
					for {
						n, err := right.Read(buf)
						if n > 0 {
							if _, wErr := right.Write(buf[:n]); wErr != nil {
								return
							}
						}
						if err != nil {
							return
						}
					}
				}()
				var c net.Conn = left
				lastRawLeft.Store(&c)
				return outbound.NewConn(left, stub), nil
			},
		}
		return adapter.NewProxy(stub)
	}

	pUT := makeEchoStub("repl-ut-node")
	pLBPlain := makeEchoStub("repl-lb-plain")
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}

	// 1. URLTest unwraps directly to raw net.Conn.
	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "repl-ut", "type": "url-test", "url": "http://repl-ut.invalid",
		"proxies": []string{pUT.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{},
	}, map[string]C.Proxy{pUT.Name(): pUT, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()

	utConn, err := ut.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "ut-zero.invalid", DstPort: 443})
	require.NoError(t, err)
	rawUT := *lastRawLeft.Load()
	require.Equal(t, any(rawUT), any(N.UnwrapReader(utConn)), "groupConn must unwrap reader to underlying conn")
	require.Equal(t, any(rawUT), any(N.UnwrapWriter(utConn)), "groupConn must unwrap writer to underlying conn")
	require.NoError(t, utConn.Close())

	// 2. LoadBalance unwraps through releaseConn while preserving Close release.
	lbPlainRaw, err := ParseProxyGroup(map[string]any{
		"name": "repl-lb-plain-grp", "type": "load-balance", "url": "http://repl-lb-plain.invalid",
		"proxies": []string{pLBPlain.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{},
	}, map[string]C.Proxy{pLBPlain.Name(): pLBPlain, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	lbPlain := lbPlainRaw.(*OpenBoxGroup)
	defer providers[lbPlain.Name()].(*provider.CompatibleProvider).Close()

	lbPlainConn, err := lbPlain.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "lb-plain.invalid", DstPort: 443})
	require.NoError(t, err)
	rawLBPlain := *lastRawLeft.Load()
	require.Equal(t, 1, OB.Bandwidth.Active(pLBPlain.Name(), lbPlain.Name()))
	require.Equal(t, any(rawLBPlain), any(N.UnwrapReader(lbPlainConn)), "LB groupConn must unwrap reader to underlying conn")
	require.Equal(t, any(rawLBPlain), any(N.UnwrapWriter(lbPlainConn)), "LB groupConn must unwrap writer to underlying conn")

	// Relay through N.Relay (which invokes bufio.Copy unwrap + outer Close) and verify occupancy releases to 0.
	clientA, clientB := net.Pipe()
	relayDone := make(chan struct{})
	go func() {
		N.Relay(clientB, lbPlainConn)
		close(relayDone)
	}()
	_, err = clientA.Write([]byte("ping"))
	require.NoError(t, err)
	echoBuf := make([]byte, 4)
	_, err = io.ReadFull(clientA, echoBuf)
	require.NoError(t, err)
	require.Equal(t, "ping", string(echoBuf))
	require.NoError(t, clientA.Close())
	<-relayDone
	require.Equal(t, 0, OB.Bandwidth.Active(pLBPlain.Name(), lbPlain.Name()), "occupancy count leaked after N.Relay close")

}
