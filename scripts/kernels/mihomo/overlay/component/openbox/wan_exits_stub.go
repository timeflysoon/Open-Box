//go:build !linux

package openbox

import "syscall"

const WanExitsPlatformSupported = false

// ApplySocketMark is a no-op on non-Linux hosts.
func ApplySocketMark(_ syscall.RawConn, _ uint32) error {
	return nil
}

func isPlatformWanOfflineErrno(_ error) bool {
	return false
}
