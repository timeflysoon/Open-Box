package sysctx

import (
	"errors"
	"strings"
	"testing"
)

func fakeEnv(files map[string]string) Env {
	return Env{CgroupDir: "/cg", ReadFile: func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("not found")
	}}
}

func TestCgroupMemoryV2UsesInactiveFile(t *testing.T) {
	e := fakeEnv(map[string]string{
		"/cg/memory.max":     "1000\n",
		"/cg/memory.current": "900\n",
		"/cg/memory.stat":    "anon 500\ninactive_file 200\n",
	})
	limit, avail, ok := CgroupMemory(e)
	if !ok || limit != 1000 || avail != 300 { // 1000 - (900-200)
		t.Fatalf("got %d %d %v", limit, avail, ok)
	}
}

func TestCgroupMemoryV2UnreadableUsageKeepsLimit(t *testing.T) {
	e := fakeEnv(map[string]string{"/cg/memory.max": "1000"})
	limit, avail, ok := CgroupMemory(e)
	if ok || limit != 1000 || avail != 0 {
		t.Fatalf("got %d %d %v", limit, avail, ok)
	}
	_, _, err := DNSMemoryBudgetMB(e)
	if !errors.Is(err, ErrContainerMemoryUnreadable) || err.Error() != "无法读取容器内存用量，暂缓加载名单，请稍后重试" {
		t.Fatalf("err=%v", err)
	}
}

func TestCgroupMemoryV2UnlimitedFallsBackV1(t *testing.T) {
	e := fakeEnv(map[string]string{
		"/cg/memory.max":                   "max\n",
		"/cg/memory/memory.limit_in_bytes": "2000\n",
		"/cg/memory/memory.usage_in_bytes": "1500\n",
		"/cg/memory/memory.stat":           "inactive_file 100\ntotal_inactive_file 400\n",
	})
	limit, avail, ok := CgroupMemory(e)
	if !ok || limit != 2000 || avail != 900 { // total_inactive_file 优先
		t.Fatalf("got %d %d %v", limit, avail, ok)
	}
}

func TestCgroupMemoryNotContainerAndClamp(t *testing.T) {
	e := fakeEnv(map[string]string{})
	if l, a, ok := CgroupMemory(e); ok || l != 0 || a != 0 {
		t.Fatalf("got %d %d %v", l, a, ok)
	}
	e = fakeEnv(map[string]string{
		"/cg/memory.max":     "100\n",
		"/cg/memory.current": "500\n",
		"/cg/memory.stat":    "inactive_file 0\n",
	})
	if l, a, ok := CgroupMemory(e); !ok || l != 100 || a != 0 {
		t.Fatalf("clamp got %d %d %v", l, a, ok)
	}
}

func TestDNSMemoryBudgetModes(t *testing.T) {
	mem := "MemTotal: 2048000 kB\n"
	// 非容器：MemTotal 换算 MB
	e := fakeEnv(map[string]string{"/proc/meminfo": mem})
	if v, ok, err := DNSMemoryBudgetMB(e); err != nil || !ok || v != 2000 {
		t.Fatalf("meminfo %v %v %v", v, ok, err)
	}
	// 容器：取 meminfo 与 cgroup available 的较小值
	e = fakeEnv(map[string]string{
		"/proc/meminfo":      mem,
		"/cg/memory.max":     "104857600\n", // 100MB
		"/cg/memory.current": "104857600\n", // 满，可用 0
		"/cg/memory.stat":    "inactive_file 0\n",
	})
	if v, ok, err := DNSMemoryBudgetMB(e); err != nil || !ok || v != 0 {
		t.Fatalf("cgroup min %v %v %v", v, ok, err)
	}
	// 容器读取失败：固定错误
	e = fakeEnv(map[string]string{"/cg/memory.max": "104857600"})
	if _, _, err := DNSMemoryBudgetMB(e); !errors.Is(err, ErrContainerMemoryUnreadable) {
		t.Fatalf("want unreadable, got %v", err)
	}
	// 什么都没有：ok=false 走默认
	e = fakeEnv(map[string]string{})
	if v, ok, err := DNSMemoryBudgetMB(e); err != nil || ok || v != 0 {
		t.Fatalf("unknown %v %v %v", v, ok, err)
	}
}

func TestRuleListLimits(t *testing.T) {
	mk := func(memMB int) Env {
		e := fakeEnv(map[string]string{"/proc/meminfo": "MemTotal: " + itoa(memMB) + " kB\n"})
		return e
	}
	maxBytes, budget, ok, err := RuleListMaxBytesForSys(mk(35*1024 - 1))
	if err == nil || maxBytes != 0 || !strings.Contains(err.Error(), "仅 35 MB") {
		t.Fatalf("35MB: %d %v %v %v", maxBytes, budget, ok, err)
	}
	maxBytes, _, ok, err = RuleListMaxBytesForSys(mk(36 * 1024))
	if err != nil || !ok || maxBytes != int64(932067) {
		t.Fatalf("36MB: %d ok=%v err=%v", maxBytes, ok, err)
	}
	// 默认 256MiB / 512MiB 上限
	e := fakeEnv(map[string]string{})
	if m, _, ok, err := RuleListMaxBytesForSys(e); err != nil || ok || m != 256<<20 {
		t.Fatalf("default %d %v %v", m, ok, err)
	}
	maxBytes, _, _, _ = RuleListMaxBytesForSys(mk(3 * 1024 * 1024))
	if maxBytes != 512<<20 {
		t.Fatalf("cap %d", maxBytes)
	}
	if d := RuleListDecompressedMaxForSys(mk(36 * 1024)); d != int64(1864134) {
		t.Fatalf("decompressed %d", d)
	}
	if d := RuleListDecompressedMaxForSys(e); d != 256<<20 {
		t.Fatalf("decompressed default %d", d)
	}
}

func TestFormatting(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{1, "1 KB"},
		{2047, "1 KB"},
		{2048, "2 KB"},
		{1 << 20, "1.0 MB"},
		{10 << 20, "10 MB"},
		{512 << 20, "512 MB"},
	}
	for _, c := range cases {
		if got := FormatMBOrKB(c.n); got != c.want {
			t.Fatalf("%d: %q want %q", c.n, got, c.want)
		}
	}
	got := FormatRuleListLimitError(100<<20, 300, true, 120<<20)
	want := "超出设备内存限制：名单过大（当前设备可用内存约 300 MB，单份名单最多安全读取约 100 MB，已达 120 MB），无法加载"
	if got != want {
		t.Fatalf("got %q", got)
	}
	got = FormatRuleListLimitError(4<<20, 0, false, 0)
	if got != "超出设备内存限制：名单超过单文件读取上限（4.0 MB）" {
		t.Fatalf("got %q", got)
	}
}

func TestCheckDNSFilterMemory(t *testing.T) {
	// 50MB 预算，1MB 名单估算低于预算 → 放行
	e := fakeEnv(map[string]string{"/proc/meminfo": "MemTotal: 3145728 kB\n"})
	if err := CheckDNSFilterMemory(e, "sing-box", 1<<20, 1<<20, 1000, "更新过滤名单", "更新"); err != nil {
		t.Fatal(err)
	}
	// 同一预算，200MB 名单 → 拒绝，文案与动作参数正确
	e = fakeEnv(map[string]string{"/proc/meminfo": "MemTotal: 102400 kB\n"}) // 100MB
	err := CheckDNSFilterMemory(e, "mihomo", 200<<20, 200<<20, 1000, "保存当前过滤配置", "保存")
	if err == nil || !strings.Contains(err.Error(), "保存当前过滤配置预计需要约") || !strings.Contains(err.Error(), "当前设备仅剩 100 MB") || !strings.Contains(err.Error(), "无法保存") {
		t.Fatalf("err=%v", err)
	}
	// <48MB 的保存预算
	e = fakeEnv(map[string]string{"/proc/meminfo": "MemTotal: 40960 kB\n"})
	if err := CheckSaveBudget(e); err == nil || !strings.Contains(err.Error(), "无法保存启用过滤配置") {
		t.Fatalf("err=%v", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestCgroupV1RootFallback(t *testing.T) {
	e := fakeEnv(map[string]string{
		"/cg/memory.limit_in_bytes": "300",
		"/cg/memory.usage_in_bytes": "250",
		"/cg/memory.stat":           "inactive_file 50\n",
	})
	limit, avail, ok := CgroupMemory(e)
	if !ok || limit != 300 || avail != 100 {
		t.Fatalf("got %d %d %v", limit, avail, ok)
	}
}
