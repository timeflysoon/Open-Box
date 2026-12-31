package clashapi

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sagernet/sing-box/common/trafficcontrol"
)

type streamUpgradeWriter struct {
	http.ResponseWriter
	conn net.Conn
}

func (w streamUpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

type streamFrameFence struct {
	net.Conn
	writes   int
	deadline time.Time
	frame    chan time.Time
	expire   bool
}

func (c *streamFrameFence) SetWriteDeadline(at time.Time) error {
	c.deadline = at
	return c.Conn.SetWriteDeadline(at)
}
func (c *streamFrameFence) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 2 {
		c.frame <- c.deadline
		if c.expire {
			// Exercise an actual net.Pipe timeout without waiting ten seconds.
			_ = c.Conn.SetWriteDeadline(time.Now().Add(5 * time.Millisecond))
		}
	}
	return c.Conn.Write(p)
}

func TestOpenBoxControllerStreamBlockedFrame(t *testing.T) {
	for _, cause := range []string{"server", "request", "deadline"} {
		t.Run(cause, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			c := &streamFrameFence{Conn: a, frame: make(chan time.Time, 1), expire: cause == "deadline"}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			requestCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r := httptest.NewRequestWithContext(requestCtx, http.MethodGet, "http://localhost/connections?interval=1000", nil)
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Sec-WebSocket-Version", "13")
			r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			done := make(chan struct{})
			go func() {
				defer close(done)
				getConnections(ctx, trafficcontrol.NewManager())(streamUpgradeWriter{httptest.NewRecorder(), c}, r)
			}()
			_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
			resp, err := http.ReadResponse(bufio.NewReader(b), r)
			if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
				t.Fatalf("upgrade: %v, %v", resp, err)
			}
			defer resp.Body.Close()
			select {
			case at := <-c.frame:
				if d := time.Until(at); d <= 0 || d > controllerWriteTimeout {
					t.Fatalf("unbounded frame: %v", d)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no frame")
			}
			if cause == "server" {
				stop()
			} else if cause == "request" {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("blocked stream retained its handler")
			}
		})
	}
}

func TestOpenBoxControllerStreamIntervalBeforeUpgrade(t *testing.T) {
	for _, value := range []string{"bad", "-10", "0", "9223372036854775807"} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/connections?interval="+value, nil)
		r.Header.Set("Upgrade", "websocket")
		w := httptest.NewRecorder()
		getConnections(context.Background(), trafficcontrol.NewManager())(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("interval %q: status %d", value, w.Code)
		}
	}
}
