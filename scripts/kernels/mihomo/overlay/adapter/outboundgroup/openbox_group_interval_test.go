//go:build go1.25

package outboundgroup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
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

func TestOpenBoxBalanceTargetFailureSkipsIdleMember(t *testing.T) {
	failed := &recoveryLeaf{tag: "target-failure-idle"}
	busy := &recoveryLeaf{tag: "target-works-busy"}
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}
	group, err := ParseProxyGroup(map[string]any{
		"name": "target-failure-balance", "type": "load-balance", "url": "http://probe.invalid",
		"proxies": []string{failed.Name(), busy.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"business_preference": map[string]any{}},
	}, map[string]C.Proxy{failed.Name(): failed, busy.Name(): busy, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	g := group.(*OpenBoxGroup)
	defer providers[g.Name()].(*provider.CompatibleProvider).Close()
	for _, p := range []C.Proxy{failed, busy} {
		_, err := OB.Probe(context.Background(), p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus),
			func(context.Context) (uint16, error) { return 1, nil })
		require.NoError(t, err)
	}
	target := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "video.invalid", DstPort: 443}
	key, ok := businessDestination(target)
	require.True(t, ok)
	now := time.Now()
	g.business.record(key, failed, now.Add(-time.Second), 0)
	g.business.record(key, failed, now, 0)
	OB.Bandwidth.Reserve(busy.Name(), []string{g.Name()})
	defer OB.Bandwidth.Release(busy.Name(), []string{g.Name()})
	picked, _, _, _ := g.pick(target, nil, true)
	OB.Bandwidth.Release(picked.Name(), []string{g.Name()})
	require.Equal(t, busy.Name(), picked.Name())

	// General health remains intact, so the idle node can serve other sites.
	other := *target
	other.Host = "other.invalid"
	picked, _, _, _ = g.pick(&other, nil, true)
	OB.Bandwidth.Release(picked.Name(), []string{g.Name()})
	require.Equal(t, failed.Name(), picked.Name())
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

type pressureDialAdapter struct{ *dialStubAdapter }

func (a *pressureDialAdapter) ListenPacketContext(context.Context, *C.Metadata) (C.PacketConn, error) {
	a.calls.Add(1)
	return nil, fmt.Errorf("packet socket: %w", syscall.ENOBUFS)
}

func TestOpenBoxGroupLocalPressureStopsFallback(t *testing.T) {
	for _, kind := range []string{"url-test", "load-balance"} {
		t.Run(kind, func(t *testing.T) {
			fallback := adapter.NewProxy(outbound.NewDirect())
			ps := map[string]C.Proxy{fallback.Name(): fallback}
			var stubs []*pressureDialAdapter
			var names []string
			for i := range 2 {
				a := &pressureDialAdapter{&dialStubAdapter{
					Base: outbound.NewBase(outbound.BaseOption{Name: fmt.Sprintf("%s-%d", t.Name(), i), Type: C.Vless, UDP: true}),
					dial: func(context.Context, *C.Metadata) (C.Conn, error) {
						return nil, fmt.Errorf("socket: %w", syscall.EMFILE)
					},
				}}
				stubs = append(stubs, a)
				names = append(names, a.Name())
				ps[a.Name()] = adapter.NewProxy(a)
			}
			providers := map[string]P.ProxyProvider{}
			group, err := ParseProxyGroup(map[string]any{
				"name": t.Name(), "type": kind, "url": "http://probe.invalid",
				"proxies": names, "empty-fallback": fallback.Name(),
				"openbox": map[string]any{"business_preference": map[string]any{}},
			}, ps, providers, nil, nil)
			require.NoError(t, err)
			g := group.(*OpenBoxGroup)
			defer providers[g.Name()].(*provider.CompatibleProvider).Close()
			for _, name := range names {
				_, err := OB.Probe(context.Background(), ps[name], OB.Condition(name, g.testUrl, g.expectedStatus),
					func(context.Context) (uint16, error) { return 10, nil })
				require.NoError(t, err)
			}
			m := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "test.invalid", DstPort: 443}
			_, err = g.DialContext(context.Background(), m)
			require.ErrorIs(t, err, syscall.EMFILE)
			require.Equal(t, int32(1), stubs[0].calls.Load()+stubs[1].calls.Load())
			m.NetWork = C.UDP
			_, err = g.ListenPacketContext(context.Background(), m)
			require.ErrorIs(t, err, syscall.ENOBUFS)
			require.Equal(t, int32(2), stubs[0].calls.Load()+stubs[1].calls.Load())
			require.Empty(t, g.dialFailedTCP)
			require.Empty(t, g.dialFailedUDP)
			for _, name := range names {
				require.False(t, OB.Bandwidth.HasActive(name))
			}
		})
	}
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

func TestOpenBoxGroupHoldCurrentAllowsBusinessEscapeAndBalanceHedgeSkipsBusiness(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	prevDelay := OB.ConfirmDelay
	OB.ProbeSpacing = 0
	OB.ConfirmDelay = 5 * time.Second
	defer func() {
		OB.ProbeSpacing = prevSpacing
		OB.ConfirmDelay = prevDelay
		OB.SetGroupInspector(nil)
	}()

	aAdapter := &dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "hc-a", Type: C.Vless, UDP: true})}
	bAdapter := &dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "hc-b", Type: C.Vless, UDP: true})}
	pa, pb := adapter.NewProxy(aAdapter), adapter.NewProxy(bAdapter)
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}
	group, err := ParseProxyGroup(map[string]any{
		"name": "hc-urltest", "type": "url-test", "url": "http://probe.invalid",
		"proxies": []string{pa.Name(), pb.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"business_preference": map[string]any{}},
	}, map[string]C.Proxy{pa.Name(): pa, pb.Name(): pb, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	g := group.(*OpenBoxGroup)
	defer providers[g.Name()].(*provider.CompatibleProvider).Close()
	OB.SetGroupInspector(func(identity any, c OB.ProbeCondition) (bool, bool) {
		p, _ := identity.(C.Proxy)
		if p == nil {
			return false, false
		}
		return g.InspectMemberUsage(p, c)
	})

	_, _ = OB.Probe(context.Background(), pa, OB.Condition(pa.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 15, nil })
	_, _ = OB.Probe(context.Background(), pb, OB.Condition(pb.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 40, nil })
	g.Reselect()
	require.Equal(t, pa.Name(), g.Now())

	// Put pa into HoldCurrent (first failed probe on active member).
	_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pa, OB.Condition(pa.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) {
		return 0, errors.New("timeout")
	})
	require.True(t, OB.HoldCurrent(OB.Condition(pa.Name(), g.testUrl, g.expectedStatus)))

	// Record target-specific failure on pa so businessPreference wants pb.
	meta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "escape.invalid", DstPort: 443}
	key, ok := businessDestination(meta)
	require.True(t, ok)
	now := time.Now()
	g.business.record(key, pa, now.Add(-2*time.Second), 0)
	g.business.record(key, pa, now.Add(-time.Second), 0)
	g.business.record(key, pb, now.Add(-time.Second), 50*time.Millisecond)

	// Unrelated target stays on HoldCurrent pa, while failing target escapes to pb!
	otherMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "normal.invalid", DstPort: 443}
	pickedNormal := g.Unwrap(otherMeta, false)
	require.Equal(t, pa.Name(), pickedNormal.Name())
	escaped, choiceKey, choice, lease := g.pick(meta, nil, true)
	g.business.finishAttempt(choiceKey, escaped, lease)
	require.Equal(t, pb.Name(), escaped.Name())
	require.Equal(t, businessReliability, choice)

	// Secondary hedge attempt (len(tried) > 0) must not advance businessPreference starts or overwrite baseline.
	startsBefore := g.business.starts
	_, _, _, hedgeChoice, hedgeLease := g.pickWithOptions(meta, map[string]bool{pa.Name(): true}, true, true)
	require.Equal(t, businessOriginal, hedgeChoice)
	require.Zero(t, hedgeLease)
	require.Equal(t, startsBefore, g.business.starts)

	// Load-balance with node scoring + businessPreference escapes unstable high-score nodes to healthy low-score fallback.
	pc := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "hc-c", Type: C.Vless, UDP: true})})
	lbGroupRaw, err := ParseProxyGroup(map[string]any{
		"name": "hc-lb-scored", "type": "load-balance", "url": "http://probe.invalid",
		"proxies": []string{pa.Name(), pb.Name(), pc.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, map[string]C.Proxy{pa.Name(): pa, pb.Name(): pb, pc.Name(): pc, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	lbGroup := lbGroupRaw.(*OpenBoxGroup)
	defer providers[lbGroup.Name()].(*provider.CompatibleProvider).Close()
	_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pa, OB.Condition(pa.Name(), lbGroup.testUrl, lbGroup.expectedStatus), func(context.Context) (uint16, error) { return 25, nil })
	_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pb, OB.Condition(pb.Name(), lbGroup.testUrl, lbGroup.expectedStatus), func(context.Context) (uint16, error) { return 30, nil })
	_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), pc, OB.Condition(pc.Name(), lbGroup.testUrl, lbGroup.expectedStatus), func(context.Context) (uint16, error) { return 260, nil })
	nowMs := time.Now().UnixMilli()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pa.Name(): {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		pb.Name(): {Mbps: 260, At: nowMs, PeriodMs: 7200000},
		pc.Name(): {Mbps: 2, At: nowMs, PeriodMs: 7200000},
	})
	flapMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "flap.invalid", DstPort: 443}
	flapKey, _ := businessDestination(flapMeta)
	baseNow := time.Now()
	for _, p := range []C.Proxy{pa, pb} {
		lbGroup.business.record(flapKey, p, baseNow.Add(-15*time.Second), 40*time.Millisecond)
		lbGroup.business.record(flapKey, p, baseNow.Add(-12*time.Second), 0)
		lbGroup.business.record(flapKey, p, baseNow.Add(-9*time.Second), 40*time.Millisecond)
		lbGroup.business.record(flapKey, p, baseNow.Add(-6*time.Second), 0)
		lbGroup.business.record(flapKey, p, baseNow.Add(-3*time.Second), 40*time.Millisecond)
	}
	lbGroup.business.record(flapKey, pc, baseNow.Add(-3*time.Second), 60*time.Millisecond)
	lbEscaped, _, lbChoice, lbLease := lbGroup.pick(flapMeta, nil, true)
	lbGroup.business.finishAttempt(flapKey, lbEscaped, lbLease)
	OB.Bandwidth.Release(lbEscaped.Name(), []string{lbGroup.Name()})
	require.Equal(t, pc.Name(), lbEscaped.Name())
	require.Equal(t, businessReliability, lbChoice)
}

func TestOpenBoxGroupUnmeasuredBandwidthPolicyAndFallbacks(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	defer func() {
		OB.ProbeSpacing = prevSpacing
		OB.Bandwidth.Replace(nil)
		OB.Bandwidth.SetFailed(nil)
	}()

	makeProxy := func(name string) C.Proxy {
		return adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true})})
	}
	pFailed := makeProxy("unm-hk-failed")
	pUnmFast := makeProxy("unm-hk-fast")
	pUnmSlow := makeProxy("unm-hk-slow")
	pMeas1 := makeProxy("unm-hk-m1")
	pMeas2 := makeProxy("unm-hk-m2")
	fallback := adapter.NewProxy(outbound.NewDirect())
	proxyMap := map[string]C.Proxy{
		pFailed.Name():  pFailed,
		pUnmFast.Name(): pUnmFast,
		pUnmSlow.Name(): pUnmSlow,
		pMeas1.Name():   pMeas1,
		pMeas2.Name():   pMeas2,
		fallback.Name(): fallback,
	}
	names := []string{pFailed.Name(), pUnmFast.Name(), pUnmSlow.Name(), pMeas1.Name(), pMeas2.Name()}

	providers := map[string]P.ProxyProvider{}
	utRaw, err := ParseProxyGroup(map[string]any{
		"name": "unm-hk-auto", "type": "url-test", "url": "http://unm-probe.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()

	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "unm-hk-lb", "type": "load-balance", "url": "http://unm-probe.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	delays := map[C.Proxy]uint16{
		pFailed:  25,
		pUnmFast: 94,
		pUnmSlow: 374,
		pMeas1:   155,
		pMeas2:   165,
	}
	for p, d := range delays {
		delay := d
		_, err := OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	nowMs := time.Now().UnixMilli()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pMeas1.Name(): {Mbps: 240, At: nowMs, PeriodMs: 7200000},
		pMeas2.Name(): {Mbps: 160, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		pFailed.Name(): {At: nowMs, PeriodMs: 7200000},
	})

	// URLTest & LoadBalance Now() must both pick top measured node, never unmeasured or failed-bw.
	require.Equal(t, pMeas1.Name(), ut.Now())
	require.Equal(t, pMeas1.Name(), lb.Now())

	// BusinessPreference performance promotion must NOT let fast-RTT unmeasured node overthrow measured primary.
	perfMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "perf-unm.invalid", DstPort: 443}
	perfKey, _ := businessDestination(perfMeta)
	baseNow := time.Now()
	for _, ago := range []int{25, 10} {
		at := baseNow.Add(-time.Duration(ago) * time.Second)
		ut.business.record(perfKey, pMeas1, at, 200*time.Millisecond)
		ut.business.record(perfKey, pUnmFast, at, 20*time.Millisecond)
		lb.business.record(perfKey, pMeas1, at, 200*time.Millisecond)
		lb.business.record(perfKey, pMeas2, at, 190*time.Millisecond)
		lb.business.record(perfKey, pUnmFast, at, 20*time.Millisecond)
		lb.business.record(perfKey, pFailed, at, 15*time.Millisecond)
	}
	utPicked, _, utChoice, utLease := ut.pick(perfMeta, nil, true)
	ut.business.finishAttempt(perfKey, utPicked, utLease)
	require.Equal(t, pMeas1.Name(), utPicked.Name())
	require.Equal(t, businessOriginal, utChoice)

	// LoadBalance main pool must exclude unmeasured and failed-bw nodes completely.
	for range 12 {
		p, _, _, lease := lb.pick(perfMeta, nil, true)
		lb.business.finishAttempt(perfKey, p, lease)
		OB.Bandwidth.Release(p.Name(), []string{lb.Name()})
		require.True(t, p == pMeas1 || p == pMeas2, "unmeasured/failed node leaked into mihomo LB pool: %s", p.Name())
	}

	// URLTest & LoadBalance fault escape (businessReliability): when all measured nodes fail/flap on a target,
	// escape rescues via healthy unmeasured node ahead of failed-bw (even though failed-bw is first in proxies).
	escMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "esc-unm.invalid", DstPort: 443}
	escKey, _ := businessDestination(escMeta)
	for _, p := range []C.Proxy{pMeas1, pMeas2} {
		ut.business.record(escKey, p, baseNow.Add(-4*time.Second), 0)
		ut.business.record(escKey, p, baseNow.Add(-2*time.Second), 0)
		lb.business.record(escKey, p, baseNow.Add(-15*time.Second), 40*time.Millisecond)
		lb.business.record(escKey, p, baseNow.Add(-12*time.Second), 0)
		lb.business.record(escKey, p, baseNow.Add(-9*time.Second), 40*time.Millisecond)
		lb.business.record(escKey, p, baseNow.Add(-6*time.Second), 0)
		lb.business.record(escKey, p, baseNow.Add(-3*time.Second), 40*time.Millisecond)
	}
	utEsc, _, utEscChoice, utEscLease := ut.pick(escMeta, nil, true)
	ut.business.finishAttempt(escKey, utEsc, utEscLease)
	require.Equal(t, pUnmFast.Name(), utEsc.Name())
	require.Equal(t, businessReliability, utEscChoice)

	lbEsc, _, lbEscChoice, lbEscLease := lb.pick(escMeta, nil, true)
	lb.business.finishAttempt(escKey, lbEsc, lbEscLease)
	OB.Bandwidth.Release(lbEsc.Name(), []string{lb.Name()})
	require.True(t, lbEsc == pUnmFast || lbEsc == pUnmSlow, "expected LB escape to unmeasured ahead of failed-bw, got %s", lbEsc.Name())
	require.Equal(t, businessReliability, lbEscChoice)

	// Full-group fallback when all measured nodes fail probes (confirmed down):
	// unmeasured takes over ahead of failed-bw, and if unmeasured also fail, failed-bw still serves (never empty fallback).
	OB.SetGroupInspector(func(identity any, c OB.ProbeCondition) (bool, bool) {
		return true, false // mark members idle so failed probes confirm immediately in test
	})
	defer OB.SetGroupInspector(nil)
	for _, p := range []C.Proxy{pMeas1, pMeas2} {
		_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return 0, errors.New("down") })
	}
	require.Equal(t, pUnmFast.Name(), ut.Now())
	for range 4 {
		p, _, _, _ := lb.pick(nil, nil, true)
		OB.Bandwidth.Release(p.Name(), []string{lb.Name()})
		require.True(t, p == pUnmFast || p == pUnmSlow, "expected LB fallback to unmeasured ahead of failed-bw, got %s", p.Name())
	}
	for _, p := range []C.Proxy{pUnmFast, pUnmSlow} {
		_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return 0, errors.New("down") })
	}
	require.Equal(t, pFailed.Name(), ut.Now())
	lastLB, _, _, _ := lb.pick(nil, nil, true)
	OB.Bandwidth.Release(lastLB.Name(), []string{lb.Name()})
	require.Equal(t, pFailed.Name(), lastLB.Name())

	// Cold start (all unmeasured, zero bandwidth samples/failures): serves lowest-latency healthy node cleanly.
	OB.Bandwidth.Replace(nil)
	OB.Bandwidth.SetFailed(nil)
	for p, d := range delays {
		delay := d
		_, err := OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), ut.testUrl, ut.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	ut.mu.Lock()
	ut.currentTCP = nil
	ut.mu.Unlock()
	require.Equal(t, pFailed.Name(), ut.Now())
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

	// 2. Unscored (bandwidth=false) URLTest business trial picks lowest base-delay backup (not config order).
	pBase, _ := makeProxy("unscored-base", nil)
	pSlowCfgFirst, _ := makeProxy("unscored-slow", nil)
	pFastCfgSecond, _ := makeProxy("unscored-fast", nil)
	unscoredRaw, err := ParseProxyGroup(map[string]any{
		"name": "unscored-bp", "type": "url-test", "url": "http://unscored.invalid",
		"proxies": []string{pBase.Name(), pSlowCfgFirst.Name(), pFastCfgSecond.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"business_preference": map[string]any{}},
	}, map[string]C.Proxy{pBase.Name(): pBase, pSlowCfgFirst.Name(): pSlowCfgFirst, pFastCfgSecond.Name(): pFastCfgSecond, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	unscoredUT := unscoredRaw.(*OpenBoxGroup)
	defer providers[unscoredUT.Name()].(*provider.CompatibleProvider).Close()
	for p, d := range map[C.Proxy]uint16{pBase: 20, pSlowCfgFirst: 250, pFastCfgSecond: 40} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), unscoredUT.testUrl, unscoredUT.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	slowMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "delay-order.invalid", DstPort: 443}
	slowKey, _ := businessDestination(slowMeta)
	// Seed >=500ms slow response on base so trial triggers immediately without 16 starts.
	unscoredUT.business.record(slowKey, pBase, time.Now(), 600*time.Millisecond)
	trialProxy, _, trialChoice, trialLease := unscoredUT.pick(slowMeta, nil, true)
	unscoredUT.business.finishAttempt(slowKey, trialProxy, trialLease)
	require.Equal(t, pFastCfgSecond.Name(), trialProxy.Name())
	require.Equal(t, businessTrial, trialChoice)

	// 3. URLTest dial fallback with business-excluded primary A and dial-failing B skips A and picks high-score C.
	var bBizCalls atomic.Int32
	pA, aStub := makeProxy("chain-a", nil)
	pB, _ := makeProxy("chain-b", func(_ context.Context, m *C.Metadata) (C.Conn, error) {
		if m != nil && m.Host == "chain-target.invalid" {
			bBizCalls.Add(1)
		}
		return nil, errors.New("refused")
	})
	pLow, lowStub := makeProxy("chain-low", nil)
	pC, cStub := makeProxy("chain-c", nil)
	chainRaw, err := ParseProxyGroup(map[string]any{
		"name": "chain-urltest", "type": "url-test", "url": "http://chain.invalid",
		"proxies": []string{pA.Name(), pLow.Name(), pC.Name(), pB.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, map[string]C.Proxy{pA.Name(): pA, pB.Name(): pB, pLow.Name(): pLow, pC.Name(): pC, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	chainUT := chainRaw.(*OpenBoxGroup)
	defer providers[chainUT.Name()].(*provider.CompatibleProvider).Close()
	for p, d := range map[C.Proxy]uint16{pA: 20, pB: 40, pC: 80, pLow: 30} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), chainUT.testUrl, chainUT.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	nowMs := time.Now().UnixMilli()
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		pA.Name():   {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		pB.Name():   {Mbps: 220, At: nowMs, PeriodMs: 7200000},
		pC.Name():   {Mbps: 180, At: nowMs, PeriodMs: 7200000},
		pLow.Name(): {Mbps: 5, At: nowMs, PeriodMs: 7200000},
	})
	chainMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "chain-target.invalid", DstPort: 443}
	chainKey, _ := businessDestination(chainMeta)
	chainNow := time.Now()
	chainUT.business.record(chainKey, pA, chainNow.Add(-4*time.Second), 0)
	chainUT.business.record(chainKey, pA, chainNow.Add(-2*time.Second), 0)
	conn, err := chainUT.DialContext(context.Background(), chainMeta)
	require.NoError(t, err)
	_ = conn.Close()
	chainProbeDeadline := time.Now().Add(time.Second)
	for OB.Result(OB.Condition(pB.Name(), chainUT.testUrl, chainUT.expectedStatus)).Err == nil && time.Now().Before(chainProbeDeadline) {
		time.Sleep(time.Millisecond)
	}
	require.Equal(t, int32(0), aStub.calls.Load())
	require.Equal(t, int32(1), bBizCalls.Load())
	require.Equal(t, int32(1), cStub.calls.Load())
	require.Equal(t, int32(0), lowStub.calls.Load())

	// 4. LoadBalance all-qualified-flapping escape uses graded weights (high-score escape node beats low-score under load).
	lb0, _ := makeProxy("grad-m0", nil)
	lb1, _ := makeProxy("grad-m1", nil)
	lbEscHigh, _ := makeProxy("grad-esc-high", nil)
	lbEscLow, _ := makeProxy("grad-esc-low", nil)
	lbFailed, _ := makeProxy("grad-failed", nil)
	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "grad-lb", "type": "load-balance", "url": "http://grad.invalid",
		"proxies": []string{lb0.Name(), lb1.Name(), lbEscLow.Name(), lbEscHigh.Name(), lbFailed.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, map[string]C.Proxy{lb0.Name(): lb0, lb1.Name(): lb1, lbEscHigh.Name(): lbEscHigh, lbEscLow.Name(): lbEscLow, lbFailed.Name(): lbFailed, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	gradLB := lbRaw.(*OpenBoxGroup)
	defer providers[gradLB.Name()].(*provider.CompatibleProvider).Close()
	probeSeq := func(p C.Proxy, delays ...uint16) {
		for _, d := range delays {
			delay := d
			_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), gradLB.testUrl, gradLB.expectedStatus),
				func(context.Context) (uint16, error) { return delay, nil })
			require.NoError(t, err)
		}
	}
	probeSeq(lb0, 30, 32)
	probeSeq(lb1, 35, 37)
	probeSeq(lbEscHigh, 40, 42)
	probeSeq(lbEscLow, 450, 530, 450)
	probeSeq(lbFailed, 15, 16)
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		lb0.Name(): {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		lb1.Name(): {Mbps: 250, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		lbFailed.Name(): {At: nowMs, PeriodMs: 7200000},
	})
	gradMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "grad-esc.invalid", DstPort: 443}
	gradKey, _ := businessDestination(gradMeta)
	for _, p := range []C.Proxy{lb0, lb1} {
		gradLB.business.record(gradKey, p, chainNow.Add(-15*time.Second), 40*time.Millisecond)
		gradLB.business.record(gradKey, p, chainNow.Add(-12*time.Second), 0)
		gradLB.business.record(gradKey, p, chainNow.Add(-9*time.Second), 40*time.Millisecond)
		gradLB.business.record(gradKey, p, chainNow.Add(-6*time.Second), 0)
		gradLB.business.record(gradKey, p, chainNow.Add(-3*time.Second), 40*time.Millisecond)
	}
	for range 6 {
		OB.Bandwidth.Reserve(lb0.Name(), []string{"ext"})
		OB.Bandwidth.Reserve(lb1.Name(), []string{"ext"})
		defer OB.Bandwidth.Release(lb0.Name(), []string{"ext"})
		defer OB.Bandwidth.Release(lb1.Name(), []string{"ext"})
	}
	for range 2 {
		OB.Bandwidth.Reserve(lbEscHigh.Name(), []string{"ext"})
		OB.Bandwidth.Reserve(lbEscLow.Name(), []string{"ext"})
		defer OB.Bandwidth.Release(lbEscHigh.Name(), []string{"ext"})
		defer OB.Bandwidth.Release(lbEscLow.Name(), []string{"ext"})
	}
	escPicked, _, escChoice, escLease := gradLB.pick(gradMeta, nil, true)
	gradLB.business.finishAttempt(gradKey, escPicked, escLease)
	OB.Bandwidth.Release(escPicked.Name(), []string{gradLB.Name()})
	require.Equal(t, lbEscHigh.Name(), escPicked.Name())
	require.Equal(t, businessReliability, escChoice)

	// 5. URLTest HoldCurrent retry must NOT short-circuit back to a business-excluded current proxy.
	prevConfirm := OB.ConfirmDelay
	OB.ConfirmDelay = 5 * time.Second
	defer func() {
		OB.ConfirmDelay = prevConfirm
		OB.SetGroupInspector(nil)
	}()
	var hcBBizCalls atomic.Int32
	hcA, hcAStub := makeProxy("hcret-a", nil)
	hcB, _ := makeProxy("hcret-b", func(_ context.Context, m *C.Metadata) (C.Conn, error) {
		if m != nil && m.Host == "hcret.invalid" {
			hcBBizCalls.Add(1)
		}
		return nil, errors.New("refused")
	})
	hcC, hcCStub := makeProxy("hcret-c", nil)
	hcRetRaw, err := ParseProxyGroup(map[string]any{
		"name": "hcret-urltest", "type": "url-test", "url": "http://hcret-probe.invalid",
		"proxies": []string{hcA.Name(), hcB.Name(), hcC.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, map[string]C.Proxy{hcA.Name(): hcA, hcB.Name(): hcB, hcC.Name(): hcC, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	hcRetUT := hcRetRaw.(*OpenBoxGroup)
	defer providers[hcRetUT.Name()].(*provider.CompatibleProvider).Close()
	OB.SetGroupInspector(func(identity any, c OB.ProbeCondition) (bool, bool) {
		p, _ := identity.(C.Proxy)
		if p == nil {
			return false, false
		}
		return hcRetUT.InspectMemberUsage(p, c)
	})
	for p, d := range map[C.Proxy]uint16{hcA: 20, hcB: 30, hcC: 40} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), hcRetUT.testUrl, hcRetUT.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		hcA.Name(): {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		hcB.Name(): {Mbps: 250, At: nowMs, PeriodMs: 7200000},
		hcC.Name(): {Mbps: 200, At: nowMs, PeriodMs: 7200000},
	})
	hcRetUT.Reselect()
	require.Equal(t, hcA.Name(), hcRetUT.Now())
	// Put hcA into 10s HoldCurrent (first failed probe on active member).
	_, _ = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), hcA, OB.Condition(hcA.Name(), hcRetUT.testUrl, hcRetUT.expectedStatus),
		func(context.Context) (uint16, error) { return 0, errors.New("timeout") })
	require.True(t, OB.HoldCurrent(OB.Condition(hcA.Name(), hcRetUT.testUrl, hcRetUT.expectedStatus)))
	hcMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "hcret.invalid", DstPort: 443}
	hcKey, _ := businessDestination(hcMeta)
	hcRetUT.business.record(hcKey, hcA, chainNow.Add(-4*time.Second), 0)
	hcRetUT.business.record(hcKey, hcA, chainNow.Add(-2*time.Second), 0)
	hcConn, err := hcRetUT.DialContext(context.Background(), hcMeta)
	require.NoError(t, err)
	_ = hcConn.Close()
	hcDeadline := time.Now().Add(time.Second)
	for OB.Result(OB.Condition(hcB.Name(), hcRetUT.testUrl, hcRetUT.expectedStatus)).Err == nil && time.Now().Before(hcDeadline) {
		time.Sleep(time.Millisecond)
	}
	require.Equal(t, int32(0), hcAStub.calls.Load())
	require.Equal(t, int32(1), hcBBizCalls.Load())
	require.Equal(t, int32(1), hcCStub.calls.Load())

	// 6. LoadBalance severe-slow cascade across all Tier 2 nodes descends to healthy Tier 1 unmeasured (excluding Tier 0 failed-bw).
	casc0, _ := makeProxy("casc-m0", nil)
	casc1, _ := makeProxy("casc-m1", nil)
	casc2, _ := makeProxy("casc-m2-low", nil)
	casc3, _ := makeProxy("casc-unm", nil)
	casc4, _ := makeProxy("casc-failed", nil)
	cascRaw, err := ParseProxyGroup(map[string]any{
		"name": "casc-lb", "type": "load-balance", "url": "http://casc.invalid",
		"proxies": []string{casc0.Name(), casc1.Name(), casc2.Name(), casc3.Name(), casc4.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, map[string]C.Proxy{casc0.Name(): casc0, casc1.Name(): casc1, casc2.Name(): casc2, casc3.Name(): casc3, casc4.Name(): casc4, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	cascLB := cascRaw.(*OpenBoxGroup)
	defer providers[cascLB.Name()].(*provider.CompatibleProvider).Close()
	for p, d := range map[C.Proxy]uint16{casc0: 30, casc1: 35, casc2: 260, casc3: 40, casc4: 15} {
		delay := d
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), cascLB.testUrl, cascLB.expectedStatus),
			func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		casc0.Name(): {Mbps: 300, At: nowMs, PeriodMs: 7200000},
		casc1.Name(): {Mbps: 250, At: nowMs, PeriodMs: 7200000},
		casc2.Name(): {Mbps: 10, At: nowMs, PeriodMs: 7200000},
	})
	OB.Bandwidth.SetFailed(map[string]OB.BandwidthSample{
		casc4.Name(): {At: nowMs, PeriodMs: 7200000},
	})
	cascMeta := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "casc-slow.invalid", DstPort: 443}
	cascKey, _ := businessDestination(cascMeta)
	for _, ago := range []int{25, 10} {
		at := chainNow.Add(-time.Duration(ago) * time.Second)
		cascLB.business.record(cascKey, casc0, at, 1900*time.Millisecond)
		cascLB.business.record(cascKey, casc1, at, 1850*time.Millisecond)
		cascLB.business.record(cascKey, casc2, at, 1800*time.Millisecond)
		cascLB.business.record(cascKey, casc3, at, 60*time.Millisecond)
		cascLB.business.record(cascKey, casc4, at, 20*time.Millisecond)
	}
	cascPicked, _, cascChoice, cascLease := cascLB.pick(cascMeta, nil, true)
	cascLB.business.finishAttempt(cascKey, cascPicked, cascLease)
	OB.Bandwidth.Release(cascPicked.Name(), []string{cascLB.Name()})
	require.Equal(t, casc3.Name(), cascPicked.Name())
	require.Equal(t, businessPerformance, cascChoice)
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
		picked, _, _, _ := lb.pick(nil, tc.tried, true)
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
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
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

	// Mark rTop business-excluded on target X only: target X retries rPeer (fails) -> rLow (succeeds),
	// while global currentTCP remains rTop for unrelated targets!
	metaX := &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "site-x.invalid", DstPort: 443}
	keyX, _ := businessDestination(metaX)
	now := time.Now()
	ut.business.record(keyX, rTop, now.Add(-4*time.Second), 0)
	ut.business.record(keyX, rTop, now.Add(-2*time.Second), 0)
	utConn, err := ut.DialContext(context.Background(), metaX)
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
	pickedLB, _, _, _ := lb.pick(nil, nil, true)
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
	pickedAfter, _, _, _ := lb.pick(nil, nil, true)
	OB.Bandwidth.Release(pickedAfter.Name(), []string{lb.Name()})
	require.Equal(t, "cold96-node-41", pickedAfter.Name())

	// 2. When NO confirmed healthy node remains untried, safely fall back to Tier-2 unknown -> Tier-1 unknown!
	triedKnown := map[string]bool{
		proxies[0].Name(): true, proxies[1].Name(): true, proxies[2].Name(): true,
		proxies[40].Name(): true, proxies[41].Name(): true,
	}
	pickedT2, _, _, _ := lb.pick(nil, triedKnown, true)
	OB.Bandwidth.Release(pickedT2.Name(), []string{lb.Name()})
	require.GreaterOrEqual(t, pickedT2.Name(), "cold96-node-03")
	require.Less(t, pickedT2.Name(), "cold96-node-56")

	triedKnownAndT2 := map[string]bool{proxies[0].Name(): true, proxies[1].Name(): true, proxies[2].Name(): true}
	for i := 3; i < 56; i++ {
		triedKnownAndT2[proxies[i].Name()] = true
	}
	pickedT1, _, _, _ := lb.pick(nil, triedKnownAndT2, true)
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
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	ut := utRaw.(*OpenBoxGroup)
	defer providers[ut.Name()].(*provider.CompatibleProvider).Close()

	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "ro-lb", "type": "load-balance", "url": "http://ro-lb.invalid",
		"proxies": []string{pa.Name(), pb.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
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

func TestOpenBoxBalanceColdStart15NodesRealConnectionsAndHasBackup(t *testing.T) {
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
	proxyMap := map[string]C.Proxy{fallback.Name(): fallback}
	names := make([]string, 0, 15)
	proxies := make([]C.Proxy, 15)
	nowMs := time.Now().UnixMilli()
	samples := map[string]OB.BandwidthSample{}

	for i := 0; i < 15; i++ {
		idx := i
		name := fmt.Sprintf("coldbp-node-%02d", i)
		stub := &dialStubAdapter{
			Base: outbound.NewBase(outbound.BaseOption{Name: name, Type: C.Vless, UDP: true}),
		}
		stub.dial = func(_ context.Context, m *C.Metadata) (C.Conn, error) {
			left, right := net.Pipe()
			host := ""
			if m != nil {
				host = m.Host
			}
			go func() {
				defer right.Close()
				var b [1]byte
				if _, err := io.ReadFull(right, b[:]); err != nil {
					return
				}
				delay := 90 * time.Millisecond
				switch host {
				case "aaa.mihomo.invalid":
					if idx == 3 {
						delay = 5 * time.Millisecond
					} else if idx == 7 {
						delay = 35 * time.Millisecond
					}
				case "bbb.mihomo.invalid":
					if idx == 11 {
						delay = 5 * time.Millisecond
					}
				}
				time.Sleep(delay)
				_, _ = right.Write([]byte{byte(idx)})
			}()
			return outbound.NewConn(left, stub), nil
		}
		p := adapter.NewProxy(stub)
		proxies[i] = p
		proxyMap[name] = p
		names = append(names, name)
		samples[name] = OB.BandwidthSample{Mbps: 150, At: nowMs, PeriodMs: 7200000}
	}

	providers := map[string]P.ProxyProvider{}
	lbRaw, err := ParseProxyGroup(map[string]any{
		"name": "coldbp-lb", "type": "load-balance", "url": "http://coldbp.invalid",
		"proxies": names, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"bandwidth": true, "business_preference": map[string]any{}},
	}, proxyMap, providers, nil, nil)
	require.NoError(t, err)
	lb := lbRaw.(*OpenBoxGroup)
	defer providers[lb.Name()].(*provider.CompatibleProvider).Close()

	for _, p := range proxies {
		_, err = OB.Probe(OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Force: true}), p, OB.Condition(p.Name(), lb.testUrl, lb.expectedStatus),
			func(context.Context) (uint16, error) { return 40, nil })
		require.NoError(t, err)
	}

	// Real hasBackup gating: with only 1 measured node, MarshalJSON must report hasBackup=false!
	OB.Bandwidth.Replace(map[string]OB.BandwidthSample{
		names[0]: {Mbps: 250, At: nowMs, PeriodMs: 7200000},
	})
	rawJSON, err := lb.MarshalJSON()
	require.NoError(t, err)
	var statusPayload struct {
		BusinessPreference BusinessPreferenceStatus `json:"businessPreference"`
	}
	require.NoError(t, json.Unmarshal(rawJSON, &statusPayload))
	require.False(t, statusPayload.BusinessPreference.HasBackup, "MarshalJSON lied hasBackup=true with only 1 measured node")

	// Give all 15 nodes equal peer-tier bandwidth -> hasBackup=true!
	OB.Bandwidth.Replace(samples)
	rawJSON, err = lb.MarshalJSON()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(rawJSON, &statusPayload))
	require.True(t, statusPayload.BusinessPreference.HasBackup)

	dialAndExchange := func(host string, hold bool) (C.Conn, int) {
		conn, err := lb.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: host, DstPort: 443})
		require.NoError(t, err)
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, err = conn.Write([]byte{1})
		require.NoError(t, err)
		var reply [1]byte
		_, err = io.ReadFull(conn, reply[:])
		require.NoError(t, err)
		if !hold {
			_ = conn.Close()
		}
		return conn, int(reply[0])
	}

	wave := func(host string) {
		var wg sync.WaitGroup
		conns := make([]C.Conn, 15)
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

	// Zero manual s.business.record(): real cold-start learning across 15 nodes.
	wave("aaa.mihomo.invalid")
	wave("bbb.mihomo.invalid")
	time.Sleep(5100 * time.Millisecond)
	wave("aaa.mihomo.invalid")
	wave("bbb.mihomo.invalid")

	for step := 0; step < 6; step++ {
		_, idxA := dialAndExchange("aaa.mihomo.invalid", false)
		require.Equal(t, 3, idxA, "step %d aaa.mihomo.invalid did not converge to node-03", step)
		_, idxB := dialAndExchange("bbb.mihomo.invalid", false)
		require.Equal(t, 11, idxB, "step %d bbb.mihomo.invalid did not converge to node-11", step)
	}

	rawJSON, err = lb.MarshalJSON()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(rawJSON, &statusPayload))
	require.True(t, statusPayload.BusinessPreference.HasBackup)
	require.True(t, statusPayload.BusinessPreference.Ready)
	require.Greater(t, statusPayload.BusinessPreference.Performance, uint64(0))
	require.NotNil(t, statusPayload.BusinessPreference.Last)
	require.Equal(t, businessPerformance, statusPayload.BusinessPreference.Last.Reason)

	// High-concurrency overflow: hold node-03 active -> 2nd concurrent conn spills to 2nd-fastest node-07!
	held1, idx1 := dialAndExchange("aaa.mihomo.invalid", true)
	require.Equal(t, 3, idx1)
	held2, idx2 := dialAndExchange("aaa.mihomo.invalid", true)
	_ = held1.Close()
	_ = held2.Close()
	require.Equal(t, 7, idx2)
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
	pLBBiz := makeEchoStub("repl-lb-biz")
	fallback := adapter.NewProxy(outbound.NewDirect())
	providers := map[string]P.ProxyProvider{}

	// 1. URLTest without business_preference unwraps directly to raw net.Conn.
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

	// 2. LoadBalance without business_preference unwraps through releaseConn while preserving Close release.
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

	// 3. LoadBalance with business_preference stops at businessConn until first-byte exchange, then unwraps & still releases.
	lbBizRaw, err := ParseProxyGroup(map[string]any{
		"name": "repl-lb-biz-grp", "type": "load-balance", "url": "http://repl-lb-biz.invalid",
		"proxies": []string{pLBBiz.Name()}, "empty-fallback": fallback.Name(),
		"openbox": map[string]any{"business_preference": map[string]any{}},
	}, map[string]C.Proxy{pLBBiz.Name(): pLBBiz, fallback.Name(): fallback}, providers, nil, nil)
	require.NoError(t, err)
	lbBiz := lbBizRaw.(*OpenBoxGroup)
	defer providers[lbBiz.Name()].(*provider.CompatibleProvider).Close()

	lbBizConn, err := lbBiz.DialContext(context.Background(), &C.Metadata{Type: C.TUN, NetWork: C.TCP, Host: "lb-biz.invalid", DstPort: 443})
	require.NoError(t, err)
	rawLBBiz := *lastRawLeft.Load()
	require.Equal(t, 1, OB.Bandwidth.Active(pLBBiz.Name(), lbBiz.Name()))
	_, isBizReader := N.UnwrapReader(lbBizConn).(*businessConn)
	_, isBizWriter := N.UnwrapWriter(lbBizConn).(*businessConn)
	require.True(t, isBizReader, "unwrap must stop at businessConn before first read")
	require.True(t, isBizWriter, "unwrap must stop at businessConn before first write")

	_, err = lbBizConn.Write([]byte("hello"))
	require.NoError(t, err)
	require.Equal(t, any(rawLBBiz), any(N.UnwrapWriter(lbBizConn)), "writer must unwrap after first write")
	_, isBizReader = N.UnwrapReader(lbBizConn).(*businessConn)
	require.True(t, isBizReader, "reader must still stop at businessConn before first read")

	got := make([]byte, 5)
	_, err = io.ReadFull(lbBizConn, got)
	require.NoError(t, err)
	require.Equal(t, "hello", string(got))
	require.Equal(t, any(rawLBBiz), any(N.UnwrapReader(lbBizConn)), "reader must unwrap to underlying conn after first read")
	require.NoError(t, lbBizConn.Close())
	require.Equal(t, 0, OB.Bandwidth.Active(pLBBiz.Name(), lbBiz.Name()), "occupancy count leaked after businessConn close")
}

func selectionTestGroup(t testing.TB, kind string, interval int, opts map[string]any, ps ...C.Proxy) *OpenBoxGroup {
	t.Helper()
	fallback := adapter.NewProxy(outbound.NewDirect())
	outbounds := map[string]C.Proxy{fallback.Name(): fallback}
	providers := map[string]P.ProxyProvider{}
	names := make([]string, len(ps))
	for i, p := range ps {
		outbounds[p.Name()] = p
		names[i] = p.Name()
	}
	group, err := ParseProxyGroup(map[string]any{
		"name": t.Name(), "type": kind, "url": "https://selection.invalid/", "interval": interval,
		"proxies": names, "empty-fallback": fallback.Name(), "openbox": opts,
	}, outbounds, providers, nil, nil)
	require.NoError(t, err)
	g := group.(*OpenBoxGroup)
	t.Cleanup(func() { providers[g.Name()].(*provider.CompatibleProvider).Close() })
	return g
}

func TestOpenBoxFailureRejectsLateSuccessAndReportsCooldown(t *testing.T) {
	a, b := &recoveryLeaf{tag: "late-first"}, &recoveryLeaf{tag: "late-second"}
	g := selectionTestGroup(t, "load-balance", 300, map[string]any{}, a, b)
	probe := func(p C.Proxy, fn func(context.Context) (uint16, error)) error {
		_, err := OB.Probe(context.Background(), p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus), fn)
		return err
	}
	require.NoError(t, probe(b, func(context.Context) (uint16, error) { return 99, nil }))
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- probe(a, func(ctx context.Context) (uint16, error) {
			close(started)
			select {
			case <-finish:
				return 10, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
	}()
	<-started
	g.dialProbeAt[a.Name()] = time.Now() // simulate the 5s follow-up probe rate limit
	g.recordDialFailure(a, false)
	g.recordDialFailure(a, true)
	close(finish)
	require.NoError(t, <-done)
	chosen, _, _, _ := g.pick(&C.Metadata{NetWork: C.TCP}, nil, true)
	OB.Bandwidth.Release(chosen.Name(), []string{g.Name()})
	require.Equal(t, b.Name(), chosen.Name())
	type status struct {
		Name                                                        string
		Healthy, ProbeHealthy                                       bool
		CheckedAt, DialFailedAt, TCPCooldownUntil, UDPCooldownUntil int64
	}
	read := func() status {
		raw, err := g.MarshalJSON()
		require.NoError(t, err)
		var res struct{ LoadBalance []status }
		require.NoError(t, json.Unmarshal(raw, &res))
		require.Len(t, res.LoadBalance, 2)
		require.Equal(t, a.Name(), res.LoadBalance[0].Name)
		return res.LoadBalance[0]
	}
	before := read()
	require.True(t, before.ProbeHealthy)
	require.False(t, before.Healthy)
	require.Positive(t, before.CheckedAt)
	require.Positive(t, before.DialFailedAt)
	require.Positive(t, before.TCPCooldownUntil)
	require.Positive(t, before.UDPCooldownUntil)
	require.NoError(t, probe(a, func(context.Context) (uint16, error) { return 12, nil }))
	after := read()
	require.True(t, after.Healthy)
	require.Zero(t, after.TCPCooldownUntil)
	require.Equal(t, before.UDPCooldownUntil, after.UDPCooldownUntil)
	require.Contains(t, g.dialFailedTCP, a.Name(), "status queries must not mutate the cooldown map")
}

func TestOpenBoxChainedExitAffinityOnlyAfterSuccess(t *testing.T) {
	a := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "exit-one", Type: C.Socks5})})
	b := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "exit-two", Type: C.Socks5})})
	g := selectionTestGroup(t, "url-test", 300, map[string]any{"session_affinity": true}, a, b)
	probe := func(p C.Proxy, delay uint16) {
		_, err := OB.Probe(context.Background(), p, OB.Condition(p.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return delay, nil })
		require.NoError(t, err)
	}
	probe(a, 31)
	probe(b, 90)
	m := &C.Metadata{SrcIP: netip.MustParseAddr("192.0.2.5"), Host: "Site.invalid.", DstPort: 443, Type: C.TUN, NetWork: C.TCP}
	pick := func(m *C.Metadata, tried map[string]bool) C.Proxy { p, _, _, _ := g.pick(m, tried, true); return p }
	require.Same(t, a, pick(m, nil))
	require.Empty(t, g.exits)
	conn, err := g.DialContext(context.Background(), m)
	require.NoError(t, err)
	defer conn.Close()
	k, ok := g.exitKey(m)
	require.True(t, ok)
	require.Same(t, a, g.exits[k].member)
	until := g.exits[k].expires
	probe(b, 5)
	g.tolerance = 0
	m.Host = "site.invalid"
	require.Same(t, a, pick(m, nil))
	g.rememberExit(m, a, time.Now())
	require.Equal(t, until, g.exits[k].expires)
	require.Same(t, b, g.currentTCP)
	member, used := g.InspectMemberUsage(a, OB.Condition(a.Name(), g.testUrl, g.expectedStatus))
	require.True(t, member && used)
	g.rememberExit(m, b, time.Now().Add(-time.Second))
	require.Same(t, a, g.exits[k].member, "a late dial cannot overwrite an active lease")
	other := *m
	other.SrcIP = netip.MustParseAddr("192.0.2.6")
	require.Same(t, b, pick(&other, nil))
	other = *m
	other.Host = "other.invalid"
	require.Same(t, b, pick(&other, nil))
	other = *m
	other.Type = C.INNER
	require.Same(t, b, pick(&other, nil))
	require.Same(t, b, pick(m, map[string]bool{a.Name(): true}))
	g.exits[k] = exitLease{a, time.Now().Add(-time.Second)}
	require.Same(t, b, pick(m, nil))
	g.rememberExit(m, a, time.Now())
	// A changed outbound with the same label is a different eligibility decision.
	g.exits[k] = exitLease{&recoveryLeaf{tag: a.Name()}, time.Now().Add(time.Minute)}
	require.Same(t, b, pick(m, nil))
	g.rememberExit(m, a, time.Now())
	g.dialProbeAt[a.Name()] = time.Now()
	g.recordDialFailure(a, false)
	require.Empty(t, g.exits)
	require.Same(t, b, pick(m, nil))
	for i := range maxExitLeases + 10 {
		m.Host = fmt.Sprintf("%d.invalid", i)
		g.rememberExit(m, b, time.Now())
	}
	require.Len(t, g.exits, maxExitLeases)
}

func TestOpenBoxAgingWinnerBudgetAndAvailability(t *testing.T) {
	a, b := &recoveryLeaf{tag: "aging-a"}, &recoveryLeaf{tag: "aging-b"}
	g := selectionTestGroup(t, "url-test", 3600, map[string]any{}, a, b)
	g.currentTCP, g.tolerance = a, 100
	now := time.Now()
	ps := []C.Proxy{a, b}
	results := map[string]OB.ProbeResult{
		a.Name(): {Time: now.Add(-50 * time.Minute), Delay: 10},
		b.Name(): {Time: now.Add(-2 * time.Minute), Delay: 80},
	}
	pick := func() (C.Proxy, C.Proxy) {
		var s selectionScratch
		choice, _ := g.baselineLocked(&s, ps, ps, nil, false, now, 2*time.Hour, true, false, false, false, results)
		return choice, s.stale
	}
	best, stale := pick()
	require.Same(t, b, best)
	require.Same(t, a, stale)
	require.Nil(t, g.takeRefreshLocked(stale, false, false, nil, now))
	require.Nil(t, g.takeRefreshLocked(stale, true, true, nil, now))
	require.Nil(t, g.takeRefreshLocked(stale, true, false, map[string]bool{"other": true}, now))
	require.True(t, g.lastRefresh.IsZero())
	require.Same(t, a, g.takeRefreshLocked(stale, true, false, nil, now))
	require.Nil(t, g.takeRefreshLocked(b, true, false, nil, now.Add(29*time.Second)))
	require.Same(t, b, g.takeRefreshLocked(b, true, false, nil, now.Add(30*time.Second)))
	results[b.Name()] = OB.ProbeResult{Time: now.Add(-40 * time.Minute), Delay: 80}
	best, stale = pick()
	require.Same(t, a, best)
	require.Same(t, a, stale)
	g.interval = 10 * time.Minute
	best, stale = pick()
	require.Same(t, a, best)
	require.Nil(t, stale)
}

func TestOpenBoxRecoveryRequiresUsableReplacement(t *testing.T) {
	a := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "failed-leaf", Type: C.Socks5, UDP: true})})
	b := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "cooling-leaf", Type: C.Socks5, UDP: true})})
	g := selectionTestGroup(t, "url-test", 300, map[string]any{}, a, b)
	OB.SetGroupInspector(func(any, OB.ProbeCondition) (bool, bool) { return true, false })
	defer OB.SetGroupInspector(nil)
	_, err := OB.Probe(context.Background(), a, OB.Condition(a.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 0, errors.New("unavailable") })
	require.Error(t, err)
	_, err = OB.Probe(context.Background(), b, OB.Condition(b.Name(), g.testUrl, g.expectedStatus), func(context.Context) (uint16, error) { return 10, nil })
	require.NoError(t, err)
	failed, replacement, _, _ := g.FailedConnection(a.Name(), false, time.Now())
	require.Same(t, a, failed)
	require.Same(t, b, replacement)
	g.dialFailedTCP[b.Name()] = time.Now()
	require.False(t, g.ReplacementReady(replacement, false, time.Now()))
	_, other, _, _ := g.FailedConnection(a.Name(), false, time.Now())
	require.Nil(t, other)
	_, other, _, _ = g.FailedConnection(a.Name(), true, time.Now())
	require.Same(t, b, other)
	g.dialFailedUDP[b.Name()] = time.Now()
	_, other, _, _ = g.FailedConnection(a.Name(), true, time.Now())
	require.Nil(t, other)
}

func TestOpenBoxBandwidthMemberOrderAndDuplication(t *testing.T) {
	a := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "member-a", Type: C.Socks5})})
	b := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "member-b", Type: C.Socks5})})
	root := adapter.NewProxy(&dialStubAdapter{Base: outbound.NewBase(outbound.BaseOption{Name: "root", Type: C.Socks5})})
	got := collectMihomoBandwidthMembers([]C.Proxy{b, a, nil, b, root, a}, map[string]bool{"root": true}, nil)
	require.Equal(t, []string{"member-b", "member-a"}, got)
}

type blockingGroupMember struct {
	C.Proxy
	calls *atomic.Int32
}

func (p blockingGroupMember) URLTest(ctx context.Context, _ string, _ utils.IntRanges[uint16]) (uint16, error) {
	p.calls.Add(1)
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestOpenBoxBoundedGroupDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		group := &GroupBase{providerProxies: make([]C.Proxy, 1000)}
		for i := range group.providerProxies {
			group.providerProxies[i] = blockingGroupMember{calls: &calls}
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = group.URLTest(ctx, "http://test.invalid", nil)
		}()
		synctest.Wait()
		initial := calls.Load()
		cancel()
		<-done
		require.Equal(t, int32(10), initial)
		require.Equal(t, initial, calls.Load(), "cancellation must stop dispatch")
	})
}

type delayedGroupMember struct {
	C.Proxy
	calls atomic.Int32
	gate  chan struct{}
	urls  chan string
}

func (p *delayedGroupMember) Name() string { return "member" }
func (p *delayedGroupMember) URLTest(ctx context.Context, url string, _ utils.IntRanges[uint16]) (uint16, error) {
	call := p.calls.Add(1)
	if p.urls != nil {
		p.urls <- url
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-p.gate:
		return uint16(call), nil
	}
}

func TestOpenBoxBoundedGroupDelayJoin(t *testing.T) {
	for _, mode := range []string{"join", "cancel leader", "cancel follower", "different timeout", "forced after reuse"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &delayedGroupMember{gate: make(chan struct{})}
				group := &OpenBoxGroup{balance: true, openBoxURLTest: &URLTest{
					GroupBase: &GroupBase{providerProxies: []C.Proxy{p}}, testUrl: "http://test.invalid",
				}}
				start := func(reuse bool, timeout time.Duration) (<-chan map[string]uint16, context.CancelFunc) {
					// Keep both callers on the same interval when checking
					// forced vs. reusable sweeps and cancellation semantics.
					o := OB.ProbeOptions{Timeout: timeout, Force: !reuse, Interval: time.Minute}
					ctx, cancel := context.WithCancel(OB.WithProbeOptions(context.Background(), o))
					done := make(chan map[string]uint16, 1)
					go func() {
						res, _ := group.URLTest(ctx, "", nil)
						done <- res
					}()
					synctest.Wait()
					return done, cancel
				}
				first, cancelFirst := start(mode == "forced after reuse", time.Second)
				defer cancelFirst()
				timeout := time.Second
				if mode == "different timeout" {
					timeout *= 2
				}
				second, cancelSecond := start(mode != "forced after reuse", timeout)
				defer cancelSecond()
				if mode == "cancel leader" {
					cancelFirst()
				} else if mode == "cancel follower" {
					cancelSecond()
				}
				synctest.Wait()
				close(p.gate)
				a, b := <-first, <-second
				switch mode {
				case "join":
					require.Equal(t, int32(1), p.calls.Load())
					require.Equal(t, a, b)
					a["member"] = 99
					require.Equal(t, uint16(1), b["member"])
				case "cancel follower":
					require.Empty(t, b)
					require.Equal(t, uint16(1), a["member"])
					require.Equal(t, int32(1), p.calls.Load())
				case "cancel leader":
					require.Empty(t, a)
					require.Equal(t, uint16(2), b["member"])
				default:
					require.Equal(t, uint16(1), a["member"])
					require.Equal(t, uint16(2), b["member"])
				}
			})
		})
	}
}

func TestOpenBoxBoundedGroupDelayConditions(t *testing.T) {
	const configured = "https://configured.invalid/generate_204"
	const custom = "https://custom.invalid/test"
	for _, tc := range []struct {
		name, firstURL, secondURL     string
		firstInterval, secondInterval time.Duration
		want                          []string
	}{
		{"explicit override", custom, custom, time.Minute, time.Minute, []string{custom}},
		{"default and matching explicit", "", configured, time.Minute, time.Minute, []string{configured}},
		{"different URLs", "", custom, time.Minute, time.Minute, []string{configured, custom}},
		{"different intervals", "", configured, time.Minute, 30 * time.Second, []string{configured, configured}},
		{"zero and positive intervals", "", "", 0, time.Minute, []string{configured, configured}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &delayedGroupMember{gate: make(chan struct{}), urls: make(chan string, 2)}
				group := &OpenBoxGroup{balance: true, openBoxURLTest: &URLTest{
					GroupBase: &GroupBase{providerProxies: []C.Proxy{p}}, testUrl: configured,
				}}
				start := func(url string, interval time.Duration) <-chan map[string]uint16 {
					ctx := OB.WithProbeOptions(context.Background(), OB.ProbeOptions{Timeout: time.Second, Interval: interval})
					done := make(chan map[string]uint16, 1)
					go func() {
						res, _ := group.URLTest(ctx, url, nil)
						done <- res
					}()
					synctest.Wait()
					return done
				}
				first := start(tc.firstURL, tc.firstInterval)
				second := start(tc.secondURL, tc.secondInterval)
				close(p.gate)
				a, b := <-first, <-second
				close(p.urls)
				var got []string
				for url := range p.urls {
					got = append(got, url)
				}
				require.Equal(t, tc.want, got)
				require.Equal(t, uint16(1), a["member"])
				require.Equal(t, uint16(len(tc.want)), b["member"])
			})
		})
	}
}
