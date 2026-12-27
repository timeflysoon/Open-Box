// Package sysctx 读取容器（cgroup v2 / v1）内存限额与可用内存，并按设备可用内存
// 计算远程 DNS 名单的安全读取上限。口径对齐上游 v0.1.526 的 sysctx / dnsdiag：
//
//   - cgroup v2：memory.max + memory.current + memory.stat 的 inactive_file；
//   - cgroup v1：memory/memory.limit_in_bytes（或根目录） + memory.usage_in_bytes +
//     memory.stat 的 total_inactive_file / inactive_file；
//   - 可用内存 = 限额 - max(usage - inactive_file, 0)，再夹到非负；
//   - unlimited（max 或超大值）不限制；目录不存在/不在容器时返回 0, 0, false；
//   - 读到了限额、但用量读不到时返回 limit, 0, false：此时显示层不能把内存清零，
//     名单保护层则必须报“无法读取容器内存用量，暂缓加载名单，请稍后重试”。
package sysctx

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ReadFile 读一个路径；测试注入假文件系统，默认 os.ReadFile。
type ReadFile func(string) ([]byte, error)

// Env 是 cgroup 根目录与文件读取方式。零值使用 /sys/fs/cgroup + os.ReadFile。
type Env struct {
	CgroupDir string // 默认 /sys/fs/cgroup
	ReadFile  ReadFile
}

func (e Env) read() ReadFile {
	if e.ReadFile != nil {
		return e.ReadFile
	}
	return os.ReadFile
}

func joinPath(dir, name string) string {
	return strings.TrimRight(dir, "/\\") + "/" + name
}

func (e Env) dir() string {
	if e.CgroupDir != "" {
		return e.CgroupDir
	}
	return "/sys/fs/cgroup"
}

const unlimitedThreshold = int64(1)<<50 - 1

func parseCgroupInt64(read ReadFile, path string) (int64, bool) {
	b, err := read(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// parseCgroupStatField 按行找以 name + 空格开头的字段，返回第一个匹配值。
func parseCgroupStatField(read ReadFile, path, name string) int64 {
	b, err := read(path)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, name+" ") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			return 0
		}
		v, err := strconv.ParseInt(f[1], 10, 64)
		if err == nil && v >= 0 {
			return v
		}
		return 0
	}
	return 0
}

// cgroupHeadroom 计算 limit、可用内存与是否成功读到用量。
func cgroupHeadroom(e Env, limit int64, usagePath, statPath string, keys []string) (int64, int64, bool) {
	read := e.read()
	usage, ok := parseCgroupInt64(read, usagePath)
	if !ok {
		return limit, 0, false
	}
	var inactive int64
	for _, k := range keys {
		if v := parseCgroupStatField(read, statPath, k); v > 0 {
			inactive = v
			break
		}
	}
	delta := usage - inactive
	if delta < 0 {
		delta = 0
	}
	avail := limit - delta
	if avail < 0 {
		avail = 0
	}
	return limit, avail, true
}

// CgroupMemory 返回 (限额, 可用, 是否读到用量)。不在容器或无有效 cgroup 限额时返回 0,0,false。
func CgroupMemory(e Env) (int64, int64, bool) {
	read := e.read()
	dir := e.dir()
	if limit, ok := parseCgroupInt64(read, joinPath(dir, "memory.max")); ok && limit > 0 && limit <= unlimitedThreshold {
		return cgroupHeadroom(e, limit,
			joinPath(dir, "memory.current"), joinPath(dir, "memory.stat"),
			[]string{"inactive_file"})
	}
	// cgroup v1：优先 memory 子目录，其次根目录。
	for _, base := range []string{joinPath(dir, "memory"), dir} {
		limit, ok := parseCgroupInt64(read, joinPath(base, "memory.limit_in_bytes"))
		if !ok || limit <= 0 || limit > unlimitedThreshold {
			continue
		}
		return cgroupHeadroom(e, limit,
			joinPath(base, "memory.usage_in_bytes"), joinPath(base, "memory.stat"),
			[]string{"total_inactive_file", "inactive_file"})
	}
	return 0, 0, false
}

// ErrContainerMemoryUnreadable 是容器里读到了内存限额、但读不到用量时的固定提示。
var ErrContainerMemoryUnreadable = errors.New("无法读取容器内存用量，暂缓加载名单，请稍后重试")

func parseMeminfoKB(read ReadFile) (int64, bool) {
	b, err := read("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	vals := map[string]int64{}
	for _, line := range strings.Split(string(b), "\n") {
		head, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseInt(f[0], 10, 64)
		if err == nil && v >= 0 {
			vals[head] = v
		}
	}
	if v, ok := vals["MemTotal"]; ok && v > 0 {
		return v, true
	}
	var sum int64
	any := false
	for _, k := range []string{"MemFree", "Buffers", "Cached"} {
		if v, ok := vals[k]; ok {
			sum += v
			any = true
		}
	}
	if !any || sum <= 0 {
		return 0, false
	}
	return sum, true
}

// DNSMemoryBudgetMB 返回用于名单保护的内存预算（MB，float64）。
// 容器里读到限额但读不到用量时返回 ErrContainerMemoryUnreadable；
// 容器里读不到限额、也读不到 meminfo 时 ok=false（调用方走“未知预算”默认上限）。
func DNSMemoryBudgetMB(e Env) (float64, bool, error) {
	read := e.read()
	limit, avail, cgOK := CgroupMemory(e)
	if limit > 0 && !cgOK {
		return 0, false, ErrContainerMemoryUnreadable
	}
	var memMB float64
	memOK := false
	if kb, ok := parseMeminfoKB(read); ok {
		memMB = float64(kb) / 1024.0
		memOK = true
	}
	cgMB := float64(avail) / 1048576.0
	switch {
	case memOK && cgOK:
		if cgMB < memMB {
			return cgMB, true, nil
		}
		return memMB, true, nil
	case memOK:
		return memMB, true, nil
	case cgOK:
		return cgMB, true, nil
	default:
		return 0, false, nil
	}
}

const (
	defaultRuleListMaxBytes = int64(256 << 20)
	maxRuleListLimitBytes   = int64(512 << 20)
	minRuleListRemainMB     = 4.0
)

// RuleListMaxBytesForSys 返回单份远程名单（压缩后/下载）的安全上限。
// err 非空表示设备内存不足以加载远程名单，调用方应直接报错，不再发起下载。
func RuleListMaxBytesForSys(e Env) (int64, float64, bool, error) {
	budget, ok, err := DNSMemoryBudgetMB(e)
	if err != nil {
		return 0, 0, false, err
	}
	if !ok {
		return defaultRuleListMaxBytes, 0, false, nil
	}
	remain := budget - 32.0
	if remain < minRuleListRemainMB {
		return 0, budget, true, fmt.Errorf("超出设备内存限制：当前设备可用内存仅 %d MB，无法安全加载远程名单", int(budget+0.5))
	}
	maxBytes := int64(remain / 4.5 * 1024 * 1024)
	if maxBytes > maxRuleListLimitBytes {
		maxBytes = maxRuleListLimitBytes
	}
	return maxBytes, budget, true, nil
}

// RuleListDecompressedMaxForSys 返回解压后正文的安全上限。
func RuleListDecompressedMaxForSys(e Env) int64 {
	maxBytes, budget, ok, err := RuleListMaxBytesForSys(e)
	if err != nil {
		return 4 << 20
	}
	if !ok {
		return defaultRuleListMaxBytes
	}
	x := int64((budget - 32.0) / 2.5 * 1024 * 1024)
	if two := maxBytes * 2; x < two {
		x = two
	}
	if x > maxRuleListLimitBytes {
		x = maxRuleListLimitBytes
	}
	if x < 0 {
		x = 0
	}
	return x
}

// FormatMBOrKB 对齐上游的显示：<1MiB 用 KB（向下取整，至少 1），<10MiB 保留 1 位 MB，其余整数 MB。
func FormatMBOrKB(n int64) string {
	if n < 1<<20 {
		kb := n >> 10
		if kb <= 0 && n > 0 {
			kb = 1
		}
		return fmt.Sprintf("%d KB", kb)
	}
	mb := float64(n) / 1048576.0
	if mb < 10.0 {
		return fmt.Sprintf("%.1f MB", mb)
	}
	return fmt.Sprintf("%.0f MB", mb)
}

// FormatRuleListLimitError 组装“名单过大/超过单文件上限”的提示。
func FormatRuleListLimitError(limitBytes int64, budgetMB float64, ok bool, actualBytes int64) string {
	if !ok {
		return fmt.Sprintf("超出设备内存限制：名单超过单文件读取上限（%s）", FormatMBOrKB(limitBytes))
	}
	extra := ""
	if actualBytes > 0 {
		extra = fmt.Sprintf("，已达 %s", FormatMBOrKB(actualBytes))
	}
	return fmt.Sprintf("超出设备内存限制：名单过大（当前设备可用内存约 %d MB，单份名单最多安全读取约 %s%s），无法加载",
		int(budgetMB+0.5), FormatMBOrKB(limitBytes), extra)
}

// EstimateDNSFilterMemoryMB 估算启用 DNS 过滤名单后需要的可用内存（MB，含系统保留）。
// 常量取自上游 v0.1.526 的 dnsdiag.EstimateDNSFilterMemoryMB：mihomo 的规则内存系数更高，
// 最低 4MB 基础、加 16MB 固定开销、最终再加 48MB 系统保留。
func EstimateDNSFilterMemoryMB(core string, totalBytes, maxItemBytes, ruleCount int64) float64 {
	base := 3.5 * float64(maxItemBytes) / 1e6
	if base < 4.0 {
		base = 4.0
	}
	base += 16.0
	ruleMB := float64(ruleCount) * 300 / 1048576.0
	isMihomo := strings.Contains(strings.ToLower(core), "mihomo")
	if isMihomo {
		base += 140.0 * float64(totalBytes) / 1e6
		extra := 12.0 + 160.0*float64(totalBytes)/1e6 + 12.0*ruleMB
		return 48.0 + maxF(base, 1.25*extra)
	}
	extra := 12.0 + 75.0*float64(totalBytes)/1e6 + 8.0*ruleMB
	return 48.0 + maxF(base, 1.25*extra)
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// CheckDNSFilterMemory 检查当前设备可用内存是否足够。budget 读不到时放行（与上游一致）；
// 容器内读到限额但读不到用量时返回 ErrContainerMemoryUnreadable。
// subject 用于“<subject>预计需要约…”，verb 用于“无法<verb>”。
func CheckDNSFilterMemory(e Env, core string, totalBytes, maxItemBytes, ruleCount int64, subject, verb string) error {
	budget, ok, err := DNSMemoryBudgetMB(e)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	est := EstimateDNSFilterMemoryMB(core, totalBytes, maxItemBytes, ruleCount)
	if est <= budget {
		return nil
	}
	return fmt.Errorf("超出设备内存限制：%s预计需要约 %d MB 可用内存（含系统保留），当前设备仅剩 %d MB，无法%s，请减少或关闭部分过滤名单",
		subject, int(est+0.5), int(budget+0.5), verb)
}

// MinSaveBudgetMB 是保存启用过滤配置前必须满足的系统保留余量。
const MinSaveBudgetMB = 48.0

// CheckSaveBudget 是 PUT /dns-filter 的最低预算检查。
func CheckSaveBudget(e Env) error {
	budget, ok, err := DNSMemoryBudgetMB(e)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if budget < MinSaveBudgetMB {
		return fmt.Errorf("超出设备内存限制：当前设备可用内存仅 %d MB（低于系统保留余量 %.0f MB），无法保存启用过滤配置",
			int(budget+0.5), MinSaveBudgetMB)
	}
	return nil
}
