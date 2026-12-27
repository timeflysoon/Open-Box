package clashapi

import (
	"runtime"
	"testing"
)

func TestOpenBoxResidentMemory(t *testing.T) {
	// Legacy kernels without RssAnon fall back to VmRSS; virtual reservations and swap must not be counted.
	status := "Name:\tsing-box\nVmSize:\t4194304 kB\nVmRSS:\t372224 kB\nVmSwap:\t114688 kB\n"
	if got := parseResidentMemory(status); got != 372224*1024 {
		t.Fatalf("RSS = %d, want %d", got, 372224*1024)
	}

	// Modern Linux kernels prefer RssAnon + RssShmem and exclude reclaimable RssFile pages.
	modernZeroShmem := "Name:\tsing-box\nVmRSS:\t89600 kB\nRssAnon:\t46284 kB\nRssFile:\t43316 kB\nRssShmem:\t0 kB\n"
	if got := parseResidentMemory(modernZeroShmem); got != 46284*1024 {
		t.Fatalf("modern RSS (zero shmem) = %d, want %d", got, 46284*1024)
	}
	modernWithShmem := "Name:\tsing-box\nVmRSS:\t91648 kB\nRssAnon:\t46284 kB\nRssFile:\t43316 kB\nRssShmem:\t2048 kB\n"
	if got := parseResidentMemory(modernWithShmem); got != (46284+2048)*1024 {
		t.Fatalf("modern RSS (with shmem) = %d, want %d", got, (46284+2048)*1024)
	}

	for _, status := range []string{
		"",
		"VmRSS: nope kB",
		"VmRSS: -1 kB",
		"VmRSS: 12 MB",
		"VmRSS: 18446744073709551615 kB",
		"VmSize: 2000000 kB",
		"VmRSS: 372224 kB\nRssAnon: nope kB\n",
		"VmRSS: 372224 kB\nRssAnon: -1 kB\n",
		"VmRSS: 372224 kB\nRssAnon: 64 MB\n",
		"VmRSS: 372224 kB\nRssAnon: 9007199254740992 kB\n",
		"VmRSS: 372224 kB\nRssAnon: 1024 kB\nRssShmem: bad kB\n",
		"VmRSS: 372224 kB\nRssAnon: 1024 kB\nRssShmem: -1 kB\n",
		"VmRSS: 372224 kB\nRssAnon: 1024 kB\nRssShmem: 12 MB\n",
		"VmRSS: 372224 kB\nRssAnon: 1024 kB\nRssShmem: 9007199254740992 kB\n",
	} {
		if got := parseResidentMemory(status); got != 0 {
			t.Fatalf("invalid status %q: %d", status, got)
		}
	}
	if runtime.GOOS == "linux" && residentMemory() == 0 {
		t.Fatal("Linux process RSS is unavailable")
	}
	if runtime.GOOS != "linux" && residentMemory() != 0 {
		t.Fatal("non-Linux builds must retain the existing memory metric")
	}
}
