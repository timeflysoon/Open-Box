//go:build !linux || android

package openbox

import "syscall"

// WanExitsSupported reports whether the OS supports router multi-WAN SO_MARK routing.
// Disabled on non-Linux targets and Android libbox so mobile/desktop clients incur zero overhead.
func WanExitsSupported() bool {
	return false
}

// ApplyWanExitMark is a no-op on non-Linux targets and Android libbox.
func ApplyWanExitMark(_ syscall.RawConn, _ uint32) error {
	return nil
}

// IsWanOfflineErrno is a no-op on non-Linux targets and Android libbox.
func IsWanOfflineErrno(_ error) bool {
	return false
}

// IsConnRefusedErrno is a no-op on non-Linux targets and Android libbox.
func IsConnRefusedErrno(_ error) bool {
	return false
}
