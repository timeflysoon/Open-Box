package clashapi

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Go's retained heap accounting is not resident RAM (nor the process RSS).
// /proc/self/status covers OpenWrt, Linux and containers without PID lookup or
// changing memory limits. Prefer RssAnon + RssShmem so reclaimable binary file
// pages (RssFile) are excluded, falling back to VmRSS on older kernels.
func residentMemory() uint64 {
	if runtime.GOOS != "linux" {
		return 0
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	return parseResidentMemory(string(status))
}

func parseStatusKB(trimmed, wantKey string, bitSize int) (uint64, bool) {
	fields := strings.Fields(trimmed)
	if len(fields) != 3 || fields[0] != wantKey || fields[2] != "kB" {
		return 0, false
	}
	kb, err := strconv.ParseUint(fields[1], 10, bitSize)
	if err != nil {
		return 0, false
	}
	return kb, true
}

func parseResidentMemory(status string) uint64 {
	var (
		hasAnon, anonOK   bool
		anonKB            uint64
		hasShmem, shmemOK bool
		shmemKB           uint64
		hasVmRSS, vmRSSOK bool
		vmRSSKB           uint64
	)
	for _, line := range strings.Split(status, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "RssAnon:"):
			kb, ok := parseStatusKB(trimmed, "RssAnon:", 53)
			if !hasAnon {
				hasAnon = true
				anonOK = ok
				anonKB = kb
			} else if !ok {
				anonOK = false
			} else if anonOK {
				anonKB = kb
			}
		case strings.HasPrefix(trimmed, "RssShmem:"):
			kb, ok := parseStatusKB(trimmed, "RssShmem:", 53)
			if !hasShmem {
				hasShmem = true
				shmemOK = ok
				shmemKB = kb
			} else if !ok {
				shmemOK = false
			} else if shmemOK {
				shmemKB = kb
			}
		case strings.HasPrefix(trimmed, "VmRSS:"):
			kb, ok := parseStatusKB(trimmed, "VmRSS:", 54)
			if !hasVmRSS {
				hasVmRSS = true
				vmRSSOK = ok
				vmRSSKB = kb
			} else if !ok {
				vmRSSOK = false
			} else if vmRSSOK {
				vmRSSKB = kb
			}
		}
	}
	if hasAnon {
		if !anonOK {
			return 0
		}
		if hasShmem {
			if !shmemOK {
				return 0
			}
			return (anonKB + shmemKB) * 1024
		}
		return anonKB * 1024
	}
	if hasVmRSS && vmRSSOK {
		return vmRSSKB * 1024
	}
	return 0
}
