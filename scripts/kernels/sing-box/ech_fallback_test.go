package tls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/service"

	mDNS "github.com/miekg/dns"
	"golang.org/x/crypto/cryptobyte"
)

type openBoxFakeDNSRouter struct {
	adapter.DNSRouter
	calls    atomic.Int32
	exchange func(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error)
}

func (r *openBoxFakeDNSRouter) Exchange(ctx context.Context, message *mDNS.Msg, options adapter.DNSQueryOptions) (*mDNS.Msg, error) {
	r.calls.Add(1)
	if r.exchange != nil {
		return r.exchange(ctx, message)
	}
	return nil, errors.New("dns exchange unconfigured")
}

type openBoxECHTestDialer struct {
	t        *testing.T
	dials    atomic.Int32
	server   *tls.Config
	failOnce atomic.Bool
	addr     string
	once     sync.Once
}

func (d *openBoxECHTestDialer) ensureListener() string {
	d.once.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			d.t.Fatal(err)
		}
		d.addr = ln.Addr().String()
		d.t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					if d.failOnce.Swap(false) {
						return
					}
					_ = c.SetDeadline(time.Now().Add(3 * time.Second))
					tlsConn := tls.Server(c, d.server.Clone())
					if err := tlsConn.HandshakeContext(context.Background()); err != nil {
						return
					}
					_ = c.SetDeadline(time.Time{})
					_, _ = io.Copy(io.Discard, tlsConn)
				}(conn)
			}
		}()
	})
	return d.addr
}

func (d *openBoxECHTestDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	d.dials.Add(1)
	addr := d.ensureListener()
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
}

func (d *openBoxECHTestDialer) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	return nil, errors.New("unsupported")
}

func openBoxTestCertAndConfig(t *testing.T, serverName string) (*tls.Config, []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: serverName},
		DNSNames:     []string{serverName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	serverCfg := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
	}
	return serverCfg, openBoxDummyECHConfigList(t, "public.example.com")
}

func openBoxDummyECHConfigList(t *testing.T, publicName string) []byte {
	t.Helper()
	var cfg cryptobyte.Builder
	cfg.AddUint16(0xfe0d)
	cfg.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
		b.AddUint8(1)
		b.AddUint16(0x0020)
		b.AddUint16LengthPrefixed(func(pk *cryptobyte.Builder) {
			pk.AddBytes(bytes.Repeat([]byte{0x42}, 32))
		})
		b.AddUint16LengthPrefixed(func(cs *cryptobyte.Builder) {
			cs.AddUint16(0x0001)
			cs.AddUint16(0x0001)
		})
		b.AddUint8(64)
		b.AddUint8LengthPrefixed(func(pn *cryptobyte.Builder) {
			pn.AddBytes([]byte(publicName))
		})
		b.AddUint16LengthPrefixed(func(ext *cryptobyte.Builder) {})
	})
	var list cryptobyte.Builder
	list.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
		b.AddBytes(cfg.BytesOrPanic())
	})
	return list.BytesOrPanic()
}

func openBoxECHHTTPSReply(list []byte) *mDNS.Msg {
	return &mDNS.Msg{
		MsgHdr: mDNS.MsgHdr{Rcode: mDNS.RcodeSuccess},
		Answer: []mDNS.RR{
			&mDNS.HTTPS{
				SVCB: mDNS.SVCB{
					Hdr:      mDNS.RR_Header{Name: "cloudflare-ech.com.", Rrtype: mDNS.TypeHTTPS, Class: mDNS.ClassINET, Ttl: 60},
					Priority: 1,
					Target:   ".",
					Value: []mDNS.SVCBKeyValue{
						&mDNS.SVCBECHConfig{ECH: list},
					},
				},
			},
		},
	}
}

func TestOpenBoxECHFallbackDNSFailureZeroRedial(t *testing.T) {
	oldCooldown := openBoxECHDNSFailCooldown
	openBoxECHDNSFailCooldown = 5 * time.Second
	defer func() { openBoxECHDNSFailCooldown = oldCooldown }()

	serverCfg, _ := openBoxTestCertAndConfig(t, "ech.example.test")
	dialer := &openBoxECHTestDialer{t: t, server: serverCfg}
	dnsRouter := &openBoxFakeDNSRouter{
		exchange: func(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
			return nil, errors.New("dns blocked")
		},
	}
	ctx := service.ContextWith[adapter.DNSRouter](context.Background(), dnsRouter)

	tlsDialer, err := NewDialerFromOptions(dialer, ClientOptions{
		Context:       ctx,
		Logger:        logger.NOP(),
		ServerAddress: "ech.example.test",
		Options: option.OutboundTLSOptions{
			Enabled:    true,
			ServerName: "ech.example.test",
			Insecure:   true,
			ECH: &option.OutboundECHOptions{
				Enabled:         true,
				QueryServerName: "cloudflare-ech.com",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := tlsDialer.(Dialer).DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("expected zero-redial plain TLS fallback on DNS failure, got %v", err)
	}
	_ = conn.Close()
	if got := dialer.dials.Load(); got != 1 {
		t.Fatalf("expected 1 TCP dial (zero redial), got %d", got)
	}
	if got := dnsRouter.calls.Load(); got != 1 {
		t.Fatalf("expected 1 DNS query, got %d", got)
	}

	conn2, err := tlsDialer.(Dialer).DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("second dial during cooldown failed: %v", err)
	}
	_ = conn2.Close()
	if got := dnsRouter.calls.Load(); got != 1 {
		t.Fatalf("expected cooldown to suppress extra DNS queries, got %d", got)
	}
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected total 2 dials, got %d", got)
	}
}

func TestOpenBoxECHFallbackHandshakeRejectRedialsPlainTLS(t *testing.T) {
	serverCfg, echList := openBoxTestCertAndConfig(t, "ech.example.test")
	dialer := &openBoxECHTestDialer{t: t, server: serverCfg}
	dnsRouter := &openBoxFakeDNSRouter{
		exchange: func(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
			return openBoxECHHTTPSReply(echList), nil
		},
	}
	ctx := service.ContextWith[adapter.DNSRouter](context.Background(), dnsRouter)
	tlsDialer, err := NewDialerFromOptions(dialer, ClientOptions{
		Context:       ctx,
		Logger:        logger.NOP(),
		ServerAddress: "ech.example.test",
		Options: option.OutboundTLSOptions{
			Enabled:    true,
			ServerName: "ech.example.test",
			Insecure:   true,
			ECH: &option.OutboundECHOptions{
				Enabled:         true,
				QueryServerName: "cloudflare-ech.com",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := tlsDialer.(Dialer).DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("expected immediate plain TLS redial fallback, got %v", err)
	}
	_ = conn.Close()
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected 2 dials (1st rejected ECH, 2nd plain TLS), got %d", got)
	}

	conn2, err := tlsDialer.(Dialer).DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("expected persistent ECH bypass on next dial, got %v", err)
	}
	_ = conn2.Close()
	if got := dialer.dials.Load(); got != 3 {
		t.Fatalf("expected 1 additional dial with bypass enabled (total 3), got %d", got)
	}
}

func TestOpenBoxECHFallbackStaticConfigRejectRedialsPlainTLS(t *testing.T) {
	serverCfg, echList := openBoxTestCertAndConfig(t, "static.example.test")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "ECH CONFIGS", Bytes: echList})
	dialer := &openBoxECHTestDialer{t: t, server: serverCfg}
	tlsDialer, err := NewDialerFromOptions(dialer, ClientOptions{
		Context:       context.Background(),
		Logger:        logger.NOP(),
		ServerAddress: "static.example.test",
		Options: option.OutboundTLSOptions{
			Enabled:    true,
			ServerName: "static.example.test",
			Insecure:   true,
			ECH: &option.OutboundECHOptions{
				Enabled: true,
				Config:  []string{string(pemBytes)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := tlsDialer.(Dialer).DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("static ECH fallback failed: %v", err)
	}
	_ = conn.Close()
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected 2 dials for static ECH rejection fallback, got %d", got)
	}
}

func TestOpenBoxECHFallbackBypassSelfHealing(t *testing.T) {
	serverCfg, _ := openBoxTestCertAndConfig(t, "heal.example.test")
	dialer := &openBoxECHTestDialer{t: t, server: serverCfg}
	dnsRouter := &openBoxFakeDNSRouter{
		exchange: func(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
			return &mDNS.Msg{MsgHdr: mDNS.MsgHdr{Rcode: mDNS.RcodeSuccess}}, nil
		},
	}
	ctx := service.ContextWith[adapter.DNSRouter](context.Background(), dnsRouter)
	cfg, err := NewClient(ctx, logger.NOP(), "heal.example.test", option.OutboundTLSOptions{
		Enabled:    true,
		ServerName: "heal.example.test",
		Insecure:   true,
		ECH: &option.OutboundECHOptions{
			Enabled:         true,
			QueryServerName: "cloudflare-ech.com",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	echCfg, ok := cfg.(*ECHClientConfig)
	if !ok {
		t.Fatalf("expected *ECHClientConfig, got %T", cfg)
	}
	echCfg.EnableECHBypass()

	// When a bypassed plain TLS attempt fails transiently, ClientHandshake resets bypass
	// and retries via the DNS/ECH path, clearing bypass once recovery completes.
	dialer.failOnce.Store(true)
	tlsDialer := NewDialer(dialer, cfg)
	conn, err := tlsDialer.DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
	if err != nil {
		t.Fatalf("expected self-healing retry to succeed, got %v", err)
	}
	_ = conn.Close()
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected 2 dials (failed bypassed plain TLS -> self-heal retry), got %d", got)
	}
	if echCfg.isBypassed() {
		t.Fatal("expected bypassECH to remain cleared after self-healing retry")
	}
	if got := dnsRouter.calls.Load(); got != 1 {
		t.Fatalf("expected self-heal retry to re-query DNS once, got %d", got)
	}
}

func TestOpenBoxECHFallbackConcurrentRace(t *testing.T) {
	serverCfg, echList := openBoxTestCertAndConfig(t, "race.example.test")
	dialer := &openBoxECHTestDialer{t: t, server: serverCfg}
	dnsRouter := &openBoxFakeDNSRouter{
		exchange: func(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
			return openBoxECHHTTPSReply(echList), nil
		},
	}
	ctx := service.ContextWith[adapter.DNSRouter](context.Background(), dnsRouter)
	cfg, err := NewClient(ctx, logger.NOP(), "race.example.test", option.OutboundTLSOptions{
		Enabled:    true,
		ServerName: "race.example.test",
		Insecure:   true,
		ECH: &option.OutboundECHOptions{
			Enabled:         true,
			QueryServerName: "cloudflare-ech.com",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cloned := cfg.Clone()
			d := NewDialer(dialer, cloned)
			c, err := d.DialTLSContext(context.Background(), M.ParseSocksaddrHostPort("127.0.0.1", 443))
			if err != nil {
				t.Errorf("concurrent dial failed: %v", err)
				return
			}
			_ = c.Close()
		}()
	}
	wg.Wait()
}
