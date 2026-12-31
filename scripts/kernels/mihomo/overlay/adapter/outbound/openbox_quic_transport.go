package outbound

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/metacubex/mihomo/component/ca"
	"github.com/metacubex/mihomo/transport/tuic/common"
	"github.com/metacubex/quic-go"
	"github.com/metacubex/tls"
)

// openBoxQUICTransport carries each V2Ray session in a separate bidirectional QUIC stream.
type openBoxQUICTransport struct {
	base      *Base
	tlsConfig *tls.Config
	mu        sync.Mutex
	conn      *quic.Conn
	closed    bool
}

func newOpenBoxQUICTransport(base *Base, enabled, skipCertVerify bool, server, serverName string, alpn []string, caOptions ca.Option, rootCAs *x509.CertPool) (*openBoxQUICTransport, error) {
	if !enabled {
		return nil, fmt.Errorf("V2Ray QUIC requires TLS")
	}
	if serverName == "" {
		serverName = server
	}
	if len(alpn) == 0 {
		alpn = []string{"h3"}
	}
	caOptions.TLSConfig = &tls.Config{
		ServerName:         serverName,
		NextProtos:         alpn,
		InsecureSkipVerify: skipCertVerify,
	}
	tlsConfig, err := ca.GetTLSConfig(caOptions)
	if err != nil {
		return nil, err
	}
	if rootCAs != nil {
		tlsConfig.RootCAs = rootCAs
	}
	return &openBoxQUICTransport{base: base, tlsConfig: tlsConfig}, nil
}

func (t *openBoxQUICTransport) dial(ctx context.Context) (net.Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, net.ErrClosed
	}
	if t.conn == nil || t.conn.Context().Err() != nil {
		_, conn, err := common.DialQuic(ctx, t.base.addr, t.base.DialOptions(), t.base.dialer, t.tlsConfig, &quic.Config{}, common.DialQuicOption{})
		if err != nil {
			return nil, err
		}
		t.conn = conn
	}
	stream, err := t.conn.OpenStream()
	if err != nil {
		return nil, err
	}
	return &openBoxQUICStream{Stream: stream, conn: t.conn}, nil
}

func (t *openBoxQUICTransport) reset() {
	t.mu.Lock()
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()
	if conn != nil {
		_ = conn.CloseWithError(0, "")
	}
}

func (t *openBoxQUICTransport) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.conn != nil {
		return t.conn.CloseWithError(0, "")
	}
	return nil
}

type openBoxQUICStream struct {
	*quic.Stream
	conn      *quic.Conn
	closeOnce sync.Once
	closeErr  error
}

func (s *openBoxQUICStream) LocalAddr() net.Addr  { return s.conn.LocalAddr() }
func (s *openBoxQUICStream) RemoteAddr() net.Addr { return s.conn.RemoteAddr() }

func (s *openBoxQUICStream) Close() error {
	s.closeOnce.Do(func() {
		s.CancelRead(0)
		s.closeErr = s.Stream.Close()
		_ = s.SetWriteDeadline(time.Now())
	})
	return s.closeErr
}
