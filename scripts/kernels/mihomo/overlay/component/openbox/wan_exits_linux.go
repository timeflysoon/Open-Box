//go:build linux

package openbox

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

const WanExitsPlatformSupported = true

// ApplySocketMark applies SO_MARK directly to a Linux raw socket.
func ApplySocketMark(rawConn syscall.RawConn, mark uint32) error {
	if rawConn == nil || mark == 0 {
		return nil
	}
	var setErr error
	if err := rawConn.Control(func(fd uintptr) {
		setErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, int(mark))
	}); err != nil {
		return err
	}
	return setErr
}

func isPlatformWanOfflineErrno(err error) bool {
	return errors.Is(err, unix.ENETUNREACH) ||
		errors.Is(err, unix.EHOSTUNREACH) ||
		errors.Is(err, unix.ENETDOWN) ||
		errors.Is(err, unix.EADDRNOTAVAIL)
}
