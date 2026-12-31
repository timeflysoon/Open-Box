//go:build linux && !android

package openbox

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// WanExitsSupported reports whether the OS supports router multi-WAN SO_MARK routing.
func WanExitsSupported() bool {
	return true
}

// ApplyWanExitMark applies SO_MARK to conn on Linux routers (excluding Android libbox).
func ApplyWanExitMark(conn syscall.RawConn, mark uint32) error {
	if conn == nil || mark == 0 {
		return nil
	}
	var operr error
	err := conn.Control(func(fd uintptr) {
		operr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, int(mark))
	})
	if err != nil {
		return err
	}
	return operr
}

// IsWanOfflineErrno reports whether err wraps a Linux routing-unreachable errno
// (such as ENETUNREACH returned by ip rule pref 899 unreachable).
func IsWanOfflineErrno(err error) bool {
	return errors.Is(err, unix.ENETUNREACH) ||
		errors.Is(err, unix.EHOSTUNREACH) ||
		errors.Is(err, unix.ENETDOWN) ||
		errors.Is(err, unix.EADDRNOTAVAIL)
}

// IsConnRefusedErrno reports whether err wraps a Linux connection-refused/reset errno.
func IsConnRefusedErrno(err error) bool {
	return errors.Is(err, unix.ECONNREFUSED) ||
		errors.Is(err, unix.ECONNRESET)
}
