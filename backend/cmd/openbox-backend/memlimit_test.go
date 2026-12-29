package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// memFakeFS 造一个假的 /proc/meminfo 与 cgroup 限额文件。
func memFakeFS(meminfo string, cgroup map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if name == "/proc/meminfo" {
			if meminfo == "" {
				return nil, errors.New("no meminfo")
			}
			return []byte(meminfo), nil
		}
		if v, ok := cgroup[name]; ok {
			return []byte(v), nil
		}
		return nil, os.ErrNotExist
	}
}

func meminfoWith(kb string) string {
	return "MemTotal:       123 kB\nMemFree:        1 kB\n"[:0] + "MemFree: 1 kB\nMemTotal:       " + kb + " kB\nMemAvailable:  1 kB\n"
}

// 526 的表:各档边界 KiB → (GOMEMLIMIT MiB, GOGC)。
func TestAdaptiveMemoryParams526Table(t *testing.T) {
	cases := []struct {
		kb      int64
		wantMiB int64
		wantGC  int
	}{
		{0, 0, 0},
		{-1, 0, 0},
		{1, 48, 65},
		{0x60000 - 1, 48, 65},
		{0x60000, 72, 75},
		{0xc0000 - 1, 72, 75},
		{0xc0000, 104, 75},
		{0x120000 - 1, 104, 75},
		{0x120000, 176, 100},
		{0x180000 - 1, 176, 100},
		{0x180000, 224, 100},
		{4 << 20, 224, 100},
	}
	for _, c := range cases {
		miB, gc := adaptiveMemoryParams(c.kb)
		if miB != c.wantMiB || gc != c.wantGC {
			t.Errorf("kb=%d → (%d,%d),want (%d,%d)", c.kb, miB, gc, c.wantMiB, c.wantGC)
		}
	}
}

func TestAdaptiveMemoryLimitApplies(t *testing.T) {
	var memArg int64
	var gcArg int
	var memCalls, gcCalls int
	applyAdaptiveMemoryLimitWith(
		func(string) string { return "" },
		// 256 MiB 的机器(262144 KiB < 384 MiB)→ 48 MiB / 65
		memFakeFS(meminfoWith("262144"), nil),
		func(v int64) int64 { memCalls++; memArg = v; return 0 },
		func(v int) int { gcCalls++; gcArg = v; return 0 },
	)
	if memCalls != 1 || memArg != 48<<20 {
		t.Fatalf("SetMemoryLimit calls=%d arg=%d", memCalls, memArg)
	}
	if gcCalls != 1 || gcArg != 65 {
		t.Fatalf("SetGCPercent calls=%d arg=%d", gcCalls, gcArg)
	}
}

func TestAdaptiveMemoryLimitEnvWins(t *testing.T) {
	// GOMEMLIMIT 已设:整套都不动(526 直接 return,GOGC 也不设)。
	memCalls, gcCalls := 0, 0
	applyAdaptiveMemoryLimitWith(
		func(k string) string {
			if k == "GOMEMLIMIT" {
				return "100MiB"
			}
			return ""
		},
		memFakeFS(meminfoWith("262144"), nil),
		func(int64) int64 { memCalls++; return 0 },
		func(int) int { gcCalls++; return 0 },
	)
	if memCalls != 0 || gcCalls != 0 {
		t.Fatalf("GOMEMLIMIT 已设不应再设: mem=%d gc=%d", memCalls, gcCalls)
	}
	// 只有 GOGC 已设:仍然设内存上限,GC 百分比不动。
	var memArg int64
	applyAdaptiveMemoryLimitWith(
		func(k string) string {
			if k == "GOGC" {
				return "50"
			}
			return ""
		},
		memFakeFS(meminfoWith("1000000"), nil), // 约 976 MiB → 104 MiB / 75
		func(v int64) int64 { memCalls++; memArg = v; return 0 },
		func(int) int { gcCalls++; return 0 },
	)
	if memCalls != 1 || memArg != 104<<20 || gcCalls != 0 {
		t.Fatalf("GOGC 已设时只设内存上限: memCalls=%d arg=%d gcCalls=%d", memCalls, memArg, gcCalls)
	}
}

func TestAdaptiveMemoryLimitUnknownMemDoesNothing(t *testing.T) {
	memCalls, gcCalls := 0, 0
	applyAdaptiveMemoryLimitWith(
		func(string) string { return "" },
		memFakeFS("", nil),
		func(int64) int64 { memCalls++; return 0 },
		func(int) int { gcCalls++; return 0 },
	)
	if memCalls != 0 || gcCalls != 0 {
		t.Fatalf("读不到内存总量应什么都不设: mem=%d gc=%d", memCalls, gcCalls)
	}
}

// 容器里 /proc/meminfo 是全机的数,cgroup 限额更小 → 取小。
func TestReadEffectiveMemTotalUsesCgroupMin(t *testing.T) {
	fs := memFakeFS(meminfoWith("1048576"), map[string]string{
		"/sys/fs/cgroup/memory.max": "268435456\n", // 256 MiB(字节)
	})
	if got := readEffectiveMemTotalKB(fs); got != 262144 {
		t.Fatalf("got=%d want 262144", got)
	}
	// cgroup v1:memory/memory.limit_in_bytes 也认;不限的大数要忽略。
	fs = memFakeFS(meminfoWith("524288"), map[string]string{
		"/sys/fs/cgroup/memory.max":                   "max\n",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712\n",
		"/sys/fs/cgroup/memory.limit_in_bytes":        "134217728\n", // 128 MiB
	})
	if got := readEffectiveMemTotalKB(fs); got != 131072 {
		t.Fatalf("got=%d want 131072", got)
	}
	// 只有 cgroup(没有 /proc/meminfo)也能用。
	fs = memFakeFS("", map[string]string{"/sys/fs/cgroup/memory.max": "536870912\n"})
	if got := readEffectiveMemTotalKB(fs); got != 524288 {
		t.Fatalf("got=%d want 524288", got)
	}
	// 526 的上界:恰好 1<<50 及以上算不限。
	fs = memFakeFS(meminfoWith("524288"), map[string]string{"/sys/fs/cgroup/memory.max": "1125899906842624\n"})
	if got := readEffectiveMemTotalKB(fs); got != 524288 {
		t.Fatalf("1<<50 应视为不限: got=%d", got)
	}
	fs = memFakeFS("", map[string]string{"/sys/fs/cgroup/memory.max": "1125899906842623\n"})
	if got := readEffectiveMemTotalKB(fs); got != 1099511627775 {
		t.Fatalf("1<<50-1 应被采纳: got=%d", got)
	}
}

func TestReadProcMemTotalKB(t *testing.T) {
	if got := readProcMemTotalKB(memFakeFS(meminfoWith("262144"), nil)); got != 262144 {
		t.Fatalf("got=%d", got)
	}
	if got := readProcMemTotalKB(func(string) ([]byte, error) { return []byte("NoMemTotal: 1 kB\n"), nil }); got != 0 {
		t.Fatalf("缺 MemTotal 行应返回 0,got=%d", got)
	}
	if got := readProcMemTotalKB(func(string) ([]byte, error) { return []byte("MemTotal: abc kB\n"), nil }); got != 0 {
		t.Fatalf("坏数字应返回 0,got=%d", got)
	}
	// 字段之间是多个空格也要认(strings.Fields)。
	if got := readProcMemTotalKB(func(string) ([]byte, error) {
		return []byte(strings.Join([]string{"MemTotal:", "  ", "2048", " ", "kB"}, "")), nil
	}); got != 2048 {
		t.Fatalf("多空格 got=%d", got)
	}
}
