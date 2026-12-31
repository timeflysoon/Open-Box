package route

import (
	"context"
	"net"

	"github.com/sagernet/sing/common"
)

func loadBalanceCopySource(source net.Conn, download bool) net.Conn {
	if download {
		if observer, ok := common.Cast[interface{ TrackDownload(net.Conn) net.Conn }](source); ok {
			return observer.TrackDownload(source)
		}
	}
	return source
}

// A lifecycle hook retains the optimized copy path. Report before local cleanup
// closes the peer and creates secondary errors in the opposite copy goroutine.
func reportLoadBalanceCopy(ctx context.Context, source, destination net.Conn, download bool, n int64, err error, closing bool) {
	// The upload can finish with CloseWrite before the server sends its
	// response. A completed download still counts after that half-close.
	if download && err == nil && n >= 512<<10 && ctx.Err() == nil {
		if reporter, ok := common.Cast[interface{ ReportDownload(int64) }](source); ok {
			reporter.ReportDownload(n)
		}
		return
	}
	if closing || err == nil && (!download || n != 0) || ctx.Err() != nil {
		return
	}
	remote := destination
	if download {
		remote = source
	}
	if reporter, ok := common.Cast[interface{ ReportCopyResult(bool, int64, error) }](remote); ok {
		reporter.ReportCopyResult(download, n, err)
	}
}

func reportLoadBalanceHandshake(ctx context.Context, outbound net.Conn, err error, closing bool) {
	if closing || err == nil || ctx.Err() != nil {
		return
	}
	if reporter, ok := common.Cast[interface{ ReportOutboundHandshakeFailure(error) }](outbound); ok {
		reporter.ReportOutboundHandshakeFailure(err)
	}
}
