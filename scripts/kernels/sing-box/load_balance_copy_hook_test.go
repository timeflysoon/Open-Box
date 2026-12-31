package route

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/sagernet/sing/common/logger"
)

type balanceCopyTestConn struct {
	net.Conn
	reports   atomic.Int32
	bytes     atomic.Int64
	wasClosed atomic.Bool
	err       error
	download  bool
}

func (c *balanceCopyTestConn) ReportDownload(n int64) { c.bytes.Add(n) }

type balanceCopyTestOuter struct{ net.Conn }

func (c *balanceCopyTestOuter) Upstream() any { return c.Conn }

func (c *balanceCopyTestConn) TrackDownload(source net.Conn) net.Conn {
	return &balanceCopyTestOuter{source}
}

func TestOpenBoxLoadBalanceCopyCounterOnlyWrapsDownload(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	outer := &balanceCopyTestOuter{&balanceCopyTestConn{Conn: a}}
	if loadBalanceCopySource(outer, false) != outer || loadBalanceCopySource(b, true) != b {
		t.Fatal("upload or non-balancing copy acquired a counter")
	}
	if observed, ok := loadBalanceCopySource(outer, true).(*balanceCopyTestOuter); !ok || observed.Conn != outer {
		t.Fatal("download observation bypassed existing outer wrappers")
	}
}

func TestOpenBoxLoadBalanceDownloadHook(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	const size = 512 << 10
	c := &balanceCopyTestConn{Conn: a, err: context.DeadlineExceeded}
	reportLoadBalanceCopy(ctx, b, c, false, size, nil, false)
	reportLoadBalanceCopy(ctx, c, b, true, size-1, nil, false)
	reportLoadBalanceCopy(canceled, c, b, true, size, nil, false)
	reportLoadBalanceCopy(ctx, c, b, true, size, c.err, false)
	reportLoadBalanceCopy(ctx, c, b, true, size, syscall.ECONNRESET, true)
	if c.bytes.Load() != 0 || c.reports.Load() != 1 {
		t.Fatal("ignored transfers produced a speed sample or changed error reporting")
	}
	reportLoadBalanceCopy(ctx, c, b, true, size, nil, false)
	if c.bytes.Load() != size {
		t.Fatal("missing complete download")
	}
	reportLoadBalanceCopy(ctx, c, b, true, size+1, nil, true)
	if c.bytes.Load() != 2*size+1 || c.reports.Load() != 1 {
		t.Fatal("client half-close suppressed a complete download or caused a spurious fault")
	}
}

func (c *balanceCopyTestConn) ReportCopyResult(download bool, _ int64, err error) {
	if c.wasClosed.Load() {
		panic("reported after cleanup")
	}
	if err != c.err {
		panic("wrong error")
	}
	c.download = download
	c.reports.Add(1)
}
func (c *balanceCopyTestConn) ReaderReplaceable() bool  { return false }
func (c *balanceCopyTestConn) Read([]byte) (int, error) { return 0, c.err }
func (c *balanceCopyTestConn) Close() error             { c.wasClosed.Store(true); return c.Conn.Close() }
func TestOpenBoxLoadBalanceCopyHookBeforeCleanup(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	x, y := net.Pipe()
	defer y.Close()
	c := &balanceCopyTestConn{Conn: a, err: &net.OpError{Op: "read", Err: syscall.ECONNRESET}}
	m := &ConnectionManager{logger: logger.NOP()}
	var done atomic.Bool
	m.connectionCopy(context.Background(), c, x, true, &done, nil)
	if c.reports.Load() != 1 || !c.download || !c.wasClosed.Load() {
		t.Fatal("copy lifecycle missed outbound error")
	}
}
func TestOpenBoxLoadBalanceCopyHookIgnoresSecondaryError(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &balanceCopyTestConn{Conn: a, err: errors.New("test")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reportLoadBalanceCopy(ctx, c, b, true, 0, c.err, false)
	reportLoadBalanceCopy(context.Background(), c, b, true, 0, c.err, true)
	if c.reports.Load() != 0 {
		t.Fatal("reported cleanup/cancellation")
	}
}
