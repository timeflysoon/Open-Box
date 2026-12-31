//go:build go1.25

package openbox

import (
	"errors"
	"syscall"
)

// IsLocalResourceError identifies local socket pressure, not evidence about
// a remote endpoint. Preserve the original error for diagnostics.
func IsLocalResourceError(err error) bool {
	return err != nil && (errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.ENOBUFS) ||
		errors.Is(err, syscall.ENOMEM))
}

// ProbeTransient uses the same kernel-wide pacing/concurrency budget without
// publishing to URL-test latency/confirmation history. Destination reachability
// is private to its balancer and must not influence other groups or UI delay.

