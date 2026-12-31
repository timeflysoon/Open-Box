package device

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sagernet/wireguard-go/conn"
	"github.com/sagernet/wireguard-go/tun"
)

type stubWanTUN struct {
	events chan tun.Event
	closed chan struct{}
	once   sync.Once
}

func newStubWanTUN() *stubWanTUN {
	return &stubWanTUN{
		events: make(chan tun.Event, 4),
		closed: make(chan struct{}),
	}
}

func (t *stubWanTUN) File() *os.File              { return nil }
func (t *stubWanTUN) Name() (string, error)       { return "stub0", nil }
func (t *stubWanTUN) MTU() (int, error)           { return 1420, nil }
func (t *stubWanTUN) Events() <-chan tun.Event    { return t.events }
func (t *stubWanTUN) BatchSize() int              { return 1 }
func (t *stubWanTUN) Read(_ [][]byte, _ []int, _ int) (int, error) {
	<-t.closed
	return 0, os.ErrClosed
}
func (t *stubWanTUN) Write(_ [][]byte, _ int) (int, error) { return 0, nil }
func (t *stubWanTUN) Close() error {
	t.once.Do(func() {
		close(t.closed)
		close(t.events)
	})
	return nil
}

type stubWanEndpoint struct {
	dst           netip.AddrPort
	mu            sync.Mutex
	src           netip.Addr
	clearSrcCount atomic.Int32
}

func (e *stubWanEndpoint) ClearSrc() {
	e.mu.Lock()
	e.src = netip.Addr{}
	e.mu.Unlock()
	e.clearSrcCount.Add(1)
}
func (e *stubWanEndpoint) SrcToString() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.src.IsValid() {
		return ""
	}
	return e.src.String()
}
func (e *stubWanEndpoint) DstToString() string { return e.dst.String() }
func (e *stubWanEndpoint) DstToBytes() []byte {
	b, _ := e.dst.MarshalBinary()
	return b
}
func (e *stubWanEndpoint) DstIP() netip.Addr { return e.dst.Addr() }
func (e *stubWanEndpoint) SrcIP() netip.Addr {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.src
}

type stubWanBind struct {
	mu               sync.Mutex
	openCount        atomic.Int32
	closeCount       atomic.Int32
	sendCount        atomic.Int32
	initMsgCount     atomic.Int32
	closed           chan struct{}
	parsedEndpoint   *stubWanEndpoint
}

func (b *stubWanBind) Open(_ uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	b.closed = make(chan struct{})
	closed := b.closed
	b.mu.Unlock()
	b.openCount.Add(1)
	recv := func(_ [][]byte, _ []int, _ []conn.Endpoint) (int, error) {
		<-closed
		return 0, os.ErrClosed
	}
	return []conn.ReceiveFunc{recv}, 51820, nil
}

func (b *stubWanBind) Close() error {
	b.mu.Lock()
	if b.closed != nil {
		select {
		case <-b.closed:
		default:
			close(b.closed)
		}
	}
	b.mu.Unlock()
	b.closeCount.Add(1)
	return nil
}

func (b *stubWanBind) SetMark(_ uint32) error { return nil }

func (b *stubWanBind) Send(bufs [][]byte, _ conn.Endpoint, offset int) error {
	for _, buf := range bufs {
		if len(buf) >= offset+4 {
			if binary.LittleEndian.Uint32(buf[offset:offset+4]) == MessageInitiationType {
				b.initMsgCount.Add(1)
			}
		}
		b.sendCount.Add(1)
	}
	return nil
}

func (b *stubWanBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return nil, err
	}
	ep := &stubWanEndpoint{
		dst: ap,
		src: netip.MustParseAddr("198.51.100.10"),
	}
	b.mu.Lock()
	b.parsedEndpoint = ep
	b.mu.Unlock()
	return ep, nil
}

func (b *stubWanBind) BatchSize() int                                           { return 1 }
func (b *stubWanBind) SetReservedForEndpoint(_ netip.AddrPort, _ [3]byte)       {}

func TestOpenBoxWireGuardRebindAndImmediateHandshakeWithinRekeyTimeout(t *testing.T) {
	stubTun := newStubWanTUN()
	stubBind := &stubWanBind{}
	dev := NewDevice(context.Background(), stubTun, stubBind, NewLogger(LogLevelSilent, ""), 1)
	defer dev.Close()

	var privKey, peerPrivKey NoisePrivateKey
	for i := range privKey {
		privKey[i] = byte(i + 1)
		peerPrivKey[i] = byte(i + 41)
	}
	peerPubKey := peerPrivKey.publicKey()

	ipc := "private_key=" + hex.EncodeToString(privKey[:]) +
		"\npublic_key=" + hex.EncodeToString(peerPubKey[:]) +
		"\nendpoint=203.0.113.20:51820\nallowed_ip=0.0.0.0/0\n"
	if err := dev.IpcSet(ipc); err != nil {
		t.Fatalf("IpcSet: %v", err)
	}
	if err := dev.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}

	peer, ok := dev.LookupActivePeer(peerPubKey)
	if !ok || peer == nil {
		t.Fatal("expected active peer")
	}

	// Simulate Step 3 failing handshake on old WAN (< 5s ago).
	if err := peer.SendHandshakeInitiation(false); err != nil {
		t.Fatalf("initial SendHandshakeInitiation: %v", err)
	}
	if got := stubBind.initMsgCount.Load(); got != 1 {
		t.Fatalf("initial handshake count = %d, want 1", got)
	}

	// Confirm upstream RekeyTimeout (5s) normally suppresses an immediate second handshake.
	if err := peer.SendHandshakeInitiation(false); err != nil {
		t.Fatalf("suppressed SendHandshakeInitiation: %v", err)
	}
	if got := stubBind.initMsgCount.Load(); got != 1 {
		t.Fatalf("expected RekeyTimeout to suppress immediate duplicate handshake, count = %d", got)
	}

	// Restore sticky source IP on the endpoint to verify OpenBoxRebindAndHandshake clears it immediately.
	stubBind.mu.Lock()
	ep := stubBind.parsedEndpoint
	stubBind.mu.Unlock()
	if ep == nil {
		t.Fatal("expected parsed endpoint")
	}
	ep.mu.Lock()
	ep.src = netip.MustParseAddr("198.51.100.99")
	ep.mu.Unlock()
	beforeOpen := stubBind.openCount.Load()
	beforeClose := stubBind.closeCount.Load()
	beforeClear := ep.clearSrcCount.Load()

	// Step 4 WAN switch immediately (< 5s) calls OpenBoxRebindAndHandshake:
	// must reopen bind, clear sticky Src immediately, and send a fresh handshake initiation immediately.
	if err := dev.OpenBoxRebindAndHandshake(); err != nil {
		t.Fatalf("OpenBoxRebindAndHandshake: %v", err)
	}
	if stubBind.closeCount.Load() <= beforeClose || stubBind.openCount.Load() <= beforeOpen {
		t.Fatalf("expected bind reopen: close %d->%d, open %d->%d", beforeClose, stubBind.closeCount.Load(), beforeOpen, stubBind.openCount.Load())
	}
	if ep.clearSrcCount.Load() <= beforeClear || ep.SrcIP().IsValid() {
		t.Fatalf("expected endpoint.ClearSrc() called and SrcIP cleared: count %d->%d, src=%v", beforeClear, ep.clearSrcCount.Load(), ep.SrcIP())
	}
	if got := stubBind.initMsgCount.Load(); got != 2 {
		t.Fatalf("expected immediate re-handshake within <5s after OpenBoxRebindAndHandshake, initMsgCount = %d, want 2", got)
	}
}
