package adapter

import (
	"context"
	"errors"
	"net"
	stdhttp "net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	OB "github.com/metacubex/mihomo/component/openbox"
	C "github.com/metacubex/mihomo/constant"
)

type pressureAdapter struct{ *outbound.Base }

func (a *pressureAdapter) DialContext(context.Context, *C.Metadata) (C.Conn, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EMFILE}
}

func TestOpenBoxURLTestLocalPressureKeepsAdapterHistory(t *testing.T) {
	proxy := NewProxy(&pressureAdapter{outbound.NewBase(outbound.BaseOption{Name: t.Name(), Type: C.Vless})})
	const url = "https://test.invalid"
	_, err := proxy.URLTest(context.Background(), url, nil)
	if !errors.Is(err, syscall.EMFILE) || !proxy.AliveForTestUrl(url) ||
		len(proxy.DelayHistory()) != 0 || len(proxy.ExtraDelayHistories()) != 0 {
		t.Fatalf("local pressure leaked into adapter health: %v, %+v", err, proxy.DelayHistory())
	}
}

type slowDialAdapter struct {
	*outbound.Base
	dialDelay time.Duration
}

func (a *slowDialAdapter) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	select {
	case <-time.After(a.dialDelay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", metadata.RemoteAddress())
	if err != nil {
		return nil, err
	}
	return outbound.NewConn(conn, a), nil
}

// TestOpenBoxURLTestExcludesProxyDialLatency verifies that proxy URLTest delay
// matches Open-Box sing-box semantics by excluding proxy dial/handshake time,
// while DIRECT keeps full connection latency.
func TestOpenBoxURLTestExcludesProxyDialLatency(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	defer func() { OB.ProbeSpacing = prevSpacing }()

	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		time.Sleep(15 * time.Millisecond)
		w.WriteHeader(stdhttp.StatusNoContent)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	proxy := NewProxy(&slowDialAdapter{
		Base:      outbound.NewBase(outbound.BaseOption{Name: "slow-dial-proxy", Type: C.Vless}),
		dialDelay: 200 * time.Millisecond,
	})
	delay, err := proxy.URLTest(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("proxy URLTest failed: %v", err)
	}
	if delay >= 150 {
		t.Fatalf("proxy URLTest included 200ms dial delay: got %dms", delay)
	}

	direct := NewProxy(&slowDialAdapter{
		Base:      outbound.NewBase(outbound.BaseOption{Name: "slow-dial-direct", Type: C.Direct}),
		dialDelay: 120 * time.Millisecond,
	})
	directDelay, err := direct.URLTest(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("direct URLTest failed: %v", err)
	}
	if directDelay < 120 {
		t.Fatalf("direct URLTest should retain dial delay (>=120ms), got %dms", directDelay)
	}
}

func TestOpenBoxURLTestHeadMethodFallsBackToGet(t *testing.T) {
	prevSpacing := OB.ProbeSpacing
	OB.ProbeSpacing = 0
	defer func() { OB.ProbeSpacing = prevSpacing }()

	methods := make([]string, 0, 2)
	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		methods = append(methods, r.Method)
		if r.Method == stdhttp.MethodHead {
			w.Header().Set("Connection", "close")
			w.WriteHeader(stdhttp.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(stdhttp.StatusNoContent)
	}))
	defer srv.Close()

	proxy := NewProxy(&slowDialAdapter{
		Base:      outbound.NewBase(outbound.BaseOption{Name: "head-fallback-proxy", Type: C.Vless}),
		dialDelay: 5 * time.Millisecond,
	})
	delay, err := proxy.URLTest(context.Background(), srv.URL, nil)
	if err != nil || delay == 0 {
		t.Fatalf("expected HEAD 405 to fall back to GET 204, got delay=%d err=%v", delay, err)
	}
	if len(methods) != 2 || methods[0] != stdhttp.MethodHead || methods[1] != stdhttp.MethodGet {
		t.Fatalf("unexpected probe methods: %v", methods)
	}
}
