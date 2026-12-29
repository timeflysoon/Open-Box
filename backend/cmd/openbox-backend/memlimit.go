package main

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// 自适应内存上限:与上游 526 的 main.applyAdaptiveMemoryLimit 同一套表、同一个读法。
//
// 背景:路由器内存大小差别很大(256 MiB / 512 MiB / 1 GiB …),Go 默认 GOGC=100 在小内存机器上
// 会等到堆翻倍才回收,面板在部署内核 / 重生成配置时 RSS 和 GC 抖动都大。526 在 serve 与 deploy
// 入口按本机内存把 GOMEMLIMIT / GOGC 调紧;openwrt/initd/openbox-panel 里的注释也写着面板会
// 「按 /proc/meminfo 设定自适应 GOMEMLIMIT 与 GOGC」,此前后端一直没实现。
//
// 环境变量 GOMEMLIMIT 已设时整套都不动(与 526 一致,直接返回);GOGC 已设时只设内存上限。
const (
	memTotalThreshold384  = 384 * 1024  // 0x60000 KiB
	memTotalThreshold768  = 768 * 1024  // 0xc0000 KiB
	memTotalThreshold1152 = 1152 * 1024 // 0x120000 KiB
	memTotalThreshold1536 = 1536 * 1024 // 0x180000 KiB

	// cgroup 的「不限」写法:字节数 >= 1<<50 一律当作不限(526 用 0x3ffffffffffff 做上界)。
	cgroupUnlimitedBytes = int64(1) << 50
)

// cgroupMemLimitFiles 是 526 依序读的三个内存限额文件: cgroup v2 的 memory.max、
// cgroup v1 的 memory.limit_in_bytes(挂载在 memory 子系统下)以及统一层级的 memory.limit_in_bytes。
var cgroupMemLimitFiles = []string{
	"/sys/fs/cgroup/memory.max",
	"/sys/fs/cgroup/memory/memory.limit_in_bytes",
	"/sys/fs/cgroup/memory.limit_in_bytes",
}

// adaptiveMemoryParams 是 526 的那张表:本机内存总量(KiB)→ (GOMEMLIMIT MiB, GOGC)。
// 总量未知(<=0)时返回 (0, 0):什么都不敢设,与 526 一样直接返回。
func adaptiveMemoryParams(memTotalKB int64) (limitMiB int64, gcPercent int) {
	switch {
	case memTotalKB <= 0:
		return 0, 0
	case memTotalKB < memTotalThreshold384:
		return 48, 65
	case memTotalKB < memTotalThreshold768:
		return 72, 75
	case memTotalKB < memTotalThreshold1152:
		return 104, 75
	case memTotalKB < memTotalThreshold1536:
		return 176, 100
	default:
		return 224, 100
	}
}

// applyAdaptiveMemoryLimit 在 serve 与 deploy 入口调用(与 526 的 runServe / runDeploy 同一位置)。
func applyAdaptiveMemoryLimit() {
	applyAdaptiveMemoryLimitWith(os.Getenv, os.ReadFile, debug.SetMemoryLimit, debug.SetGCPercent)
}

// applyAdaptiveMemoryLimitWith 是带接缝的版本,单测用它注入假环境与假文件。
func applyAdaptiveMemoryLimitWith(getenv func(string) string, readFile func(string) ([]byte, error),
	setMemLimit func(int64) int64, setGCPercent func(int) int) {
	if getenv("GOMEMLIMIT") != "" {
		return
	}
	limitMiB, gcPercent := adaptiveMemoryParams(readEffectiveMemTotalKB(readFile))
	if limitMiB <= 0 {
		return
	}
	setMemLimit(limitMiB << 20)
	if getenv("GOGC") == "" {
		setGCPercent(gcPercent)
	}
}

// readEffectiveMemTotalKB 取本机可用内存总量(KiB):/proc/meminfo 的 MemTotal 与 cgroup 限额取小。
// 容器里 /proc/meminfo 常常是全机的数,只看它会设出远超容器限额的 GOMEMLIMIT。
func readEffectiveMemTotalKB(readFile func(string) ([]byte, error)) int64 {
	total := readProcMemTotalKB(readFile)
	for _, name := range cgroupMemLimitFiles {
		b, err := readFile(name)
		if err != nil {
			continue
		}
		s := strings.TrimSpace(string(b))
		if s == "" || s == "max" {
			continue
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v <= 0 || v >= cgroupUnlimitedBytes {
			continue
		}
		kb := v >> 10
		if kb <= 0 {
			continue
		}
		if total == 0 || kb < total {
			total = kb
		}
	}
	return total
}

// readProcMemTotalKB 读 /proc/meminfo 的 MemTotal 行(KiB);读不到或格式不对返回 0。
func readProcMemTotalKB(readFile func(string) ([]byte, error)) int64 {
	b, err := readFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb < 0 {
			return 0
		}
		return kb
	}
	return 0
}
