package clashapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/sagernet/ws"
	"github.com/sagernet/ws/wsutil"
)

const controllerWriteTimeout = 10 * time.Second

// Hijacked sockets are not closed by http.Server.Close. Interrupt blocked
// writes on either lifetime and detach the callbacks when a client leaves.
func upgradeControllerStream(ctx context.Context, w http.ResponseWriter, r *http.Request) (net.Conn, func(), error) {
	upgrader := ws.DefaultHTTPUpgrader
	upgrader.Timeout = controllerWriteTimeout
	conn, _, _, err := upgrader.Upgrade(r, w)
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, nil, err
	}
	closeSocket := func() { _ = conn.Close() }
	stopServer := context.AfterFunc(ctx, closeSocket)
	stopRequest := context.AfterFunc(r.Context(), closeSocket)
	return conn, func() {
		stopRequest()
		stopServer()
		closeSocket()
	}, nil
}

// Start a fresh deadline for each frame. A stream may legitimately be idle
// for much longer than this between two events.
func writeControllerFrame(w http.ResponseWriter, conn net.Conn, payload []byte) error {
	deadline := time.Now().Add(controllerWriteTimeout)
	if conn != nil {
		if err := conn.SetWriteDeadline(deadline); err != nil {
			return err
		}
		return wsutil.WriteServerText(conn, payload)
	}
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(deadline); err == nil {
		defer rc.SetWriteDeadline(time.Time{})
	} else if !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}
	return rc.Flush()
}
