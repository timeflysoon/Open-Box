package sysres

import (
	"context"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const statA = "cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 50 0 50 400 0 0 0 0 0 0\ncpu1 50 0 50 400 0 0 0 0 0 0\nintr 1\n"

// 总量 +950(空闲 +750)→ 21.1%;cpu0 +450(空闲 +250)→ 44.4%;cpu1 +500(空闲 +500)→ 0%
const statB = "cpu  200 0 200 1550 0 0 0 0 0 0\ncpu0 150 0 150 650 0 0 0 0 0 0\ncpu1 50 0 50 900 0 0 0 0 0 0\n"

const meminfo = "MemTotal:        1000 kB\nMemFree:          100 kB\nMemAvailable:     400 kB\nBuffers: 10 kB\nCached: 20 kB\n"

func fixture(t *testing.T) (*Service, string, *time.Time) {
	dir := t.TempDir()
	write(t, dir, "stat", statA)
	write(t, dir, "meminfo", meminfo)
	write(t, dir, "self/status", "Name:\topenbox-backend\nVmRSS:\t   2000 kB\n")
	write(t, dir, "77/comm", "sing-box\n")
	write(t, dir, "77/status", "Name:\tsing-box\nVmRSS:\t   3000 kB\n")
	write(t, dir, "88/comm", "dnsmasq\n")
	write(t, dir, "88/status", "VmRSS:\t 9999 kB\n")
	now := time.UnixMilli(1_700_000_000_000)
	s := &Service{ProcDir: dir, Now: func() time.Time { return now }}
	return s, dir, &now
}

// step 模拟后台循环的下一拍:换一份 /proc/stat,并把时间往前拨 1 秒(tickGap)。
// 第一次 Snapshot 只建基线(usage 为 null),第二次才有数值 —— 和上游第一次 tick 一致。
func step(t *testing.T, dir string, now *time.Time, stat string) {
	t.Helper()
	write(t, dir, "stat", stat)
	*now = now.Add(time.Second)
}

func f64(v float64) *float64 { return &v }

func wantUsage(t *testing.T, got *float64, want float64, what string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s:拿到 null,期望 %.3f", what, want)
	}
	if math.Abs(*got-want) > 0.05 {
		t.Fatalf("%s:%.4f,期望 %.3f", what, *got, want)
	}
}

func TestSnapshotCPUMemory(t *testing.T) {
	s, dir, now := fixture(t)
	first, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 第一次只建基线:总量和每核都没有数值(上游第一次 tick 也是 null)
	if first.CPU.Usage != nil {
		t.Fatalf("第一次采样不该给使用率: %v", *first.CPU.Usage)
	}
	if len(first.CPU.Cores) != 2 || first.CPU.Cores[0].Usage != nil || first.CPU.Cores[1].Usage != nil {
		t.Fatalf("第一次采样的每核也该是 null: %+v", first.CPU.Cores)
	}

	step(t, dir, now, statB)
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 总量 +950(空闲 +750)→ 21.05%;cpu0 +450(空闲 +250)→ 44.44%;cpu1 +500(空闲 +500)→ 0%
	wantUsage(t, snap.CPU.Usage, 21.05, "总使用率")
	if len(snap.CPU.Cores) != 2 || snap.CPU.Cores[0].ID != "cpu0" {
		t.Fatalf("每核: %+v", snap.CPU.Cores)
	}
	wantUsage(t, snap.CPU.Cores[0].Usage, 44.44, "cpu0")
	wantUsage(t, snap.CPU.Cores[1].Usage, 0, "cpu1")
	m := snap.Memory
	if m == nil || m.Total != 1000*1024 || m.Available != 400*1024 || m.Used != 600*1024 {
		t.Fatalf("内存: %+v", m)
	}
	if m.Openbox == nil || *m.Openbox != 5000*1024 { // 后端自己 2000 + sing-box 3000,不含 dnsmasq
		t.Fatalf("Open-Box 常驻内存: %v", m.Openbox)
	}
	if snap.At == nil || *snap.At != now.UnixMilli() || snap.ActiveTerminals != nil {
		t.Fatalf("%+v", snap)
	}
}

// 总量行缺失时用每核平均顶上(上游同一条退路);只有单核时总量就等于那一核。
func TestCPUTotalFallsBackToCoreAverage(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stat", "cpu0 0 0 0 1000 0 0 0 0\ncpu1 0 0 0 1000 0 0 0 0\n")
	write(t, dir, "meminfo", meminfo)
	now := time.UnixMilli(1_700_000_000_000)
	s := &Service{ProcDir: dir, Now: func() time.Time { return now }}
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	step(t, dir, &now, "cpu0 100 0 0 1900 0 0 0 0\ncpu1 0 0 0 1900 0 0 0 0\n")
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// cpu0 10%,cpu1 0% → 平均 5%
	wantUsage(t, snap.CPU.Usage, 5, "总量行缺失时的平均")
}

func TestMemAvailableFallbackAndNoOpenbox(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stat", statA)
	write(t, dir, "meminfo", "MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 10 kB\nCached: 20 kB\n")
	s := &Service{ProcDir: dir}
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := snap.Memory
	if m == nil || m.Available != 130*1024 || m.Used != 870*1024 || m.Openbox != nil {
		t.Fatalf("%+v", m)
	}
}

func TestNoProcStat(t *testing.T) {
	s := &Service{ProcDir: t.TempDir()}
	if _, err := s.Snapshot(context.Background()); err == nil {
		t.Fatal("读不到 /proc/stat 应该报错")
	}
}

func TestActiveTerminals(t *testing.T) {
	s, _, _ := fixture(t)
	s.Sources = func(context.Context) ([]string, error) {
		return []string{
			"192.168.1.10", "fd00::10", // 同一个 MAC → 1 台
			"192.168.1.11", "192.168.1.11", // 重复 → 1 台
			"192.168.1.12", // 没有邻居表项 → 1 台
			"192.168.1.1",  // 本机
			"127.0.0.1", "::1", "0.0.0.0", "", "bad",
			"::ffff:192.168.1.11", // 映射地址和上面的 IPv4 是同一台
			"fe80::2%br-lan",      // 带 zone,没有邻居表项 → 1 台
		}, nil
	}
	s.Neighbors = func(context.Context) map[string]string {
		return map[string]string{
			"192.168.1.10": "aa:aa", "fd00::10": "aa:aa", "192.168.1.11": "bb:bb",
		}
	}
	s.LocalAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.168.1.1")} }
	snap, err := s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals == nil || *snap.ActiveTerminals != 4 {
		t.Fatalf("%+v %v", snap.ActiveTerminals, err)
	}
	// 读不到连接(内核没跑):不给这个字段,其余照常
	s.Sources = func(context.Context) ([]string, error) { return nil, context.DeadlineExceeded }
	snap, err = s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals != nil || snap.Memory == nil {
		t.Fatalf("%+v %v", snap, err)
	}
}

func TestParseARPAndNeigh(t *testing.T) {
	arp := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.1.10     0x1         0x2         AA:BB:CC:DD:EE:01     *        br-lan\n" +
		"192.168.1.11     0x1         0x0         00:00:00:00:00:00     *        br-lan\n"
	got := ParseARP([]byte(arp))
	if len(got) != 1 || got["192.168.1.10"] != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("%v", got)
	}
	neigh := "fe80::1 dev br-lan lladdr AA:BB:CC:DD:EE:01 REACHABLE\n" +
		"fd00::5 dev br-lan  FAILED\n" +
		"fd00::6 dev br-lan lladdr aa:bb:cc:dd:ee:02 STALE\n"
	n := ParseIPNeigh([]byte(neigh))
	if len(n) != 2 || n["fe80::1"] != "aa:bb:cc:dd:ee:01" || n["fd00::6"] != "aa:bb:cc:dd:ee:02" {
		t.Fatalf("%v", n)
	}
	if !strings.Contains(statA, "cpu0") {
		t.Fatal("fixture")
	}
}

// 虚拟终端(路由测试 / 终端测试临时建的那台)不算活跃终端:
// 它会从 LAN 网桥拿一个 DHCP 地址、也会在内核连接表里出现,但那是测试用的假设备。
func TestActiveTerminalsSkipsVirtualIf(t *testing.T) {
	s, _, _ := fixture(t)
	s.Sources = func(context.Context) ([]string, error) {
		return []string{
			"192.168.1.20", // 虚拟终端(测试设备)
			"192.168.1.21", // 真终端
			"192.168.1.22", // 邻居表里没有,当未知 MAC,照常算
		}, nil
	}
	s.Neighbors = func(context.Context) map[string]string {
		return map[string]string{"192.168.1.20": "e2:3d:a6:8e:da:5d", "192.168.1.21": "aa:bb:cc:dd:ee:01"}
	}
	s.LocalAddrs = func() []netip.Addr { return nil }
	s.VirtualIfMACs = func() []string { return []string{"E2:3D:A6:8E:DA:5D"} } // 大小写不敏感
	snap, err := s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals == nil {
		t.Fatalf("%+v %v", snap, err)
	}
	if *snap.ActiveTerminals != 2 {
		t.Fatalf("虚拟终端应被排掉,只剩 2 台,实际 %d", *snap.ActiveTerminals)
	}
}

// 没有虚拟终端(CurrentMAC 读不到)时,行为与以前完全一致。
func TestActiveTerminalsWithoutVirtualIf(t *testing.T) {
	s, _, _ := fixture(t)
	s.Sources = func(context.Context) ([]string, error) { return []string{"192.168.1.20"}, nil }
	s.Neighbors = func(context.Context) map[string]string { return map[string]string{"192.168.1.20": "e2:3d:a6:8e:da:5d"} }
	s.LocalAddrs = func() []netip.Addr { return nil }
	// 不接 VirtualIfMACs
	snap, err := s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals == nil || *snap.ActiveTerminals != 1 {
		t.Fatalf("不接依赖时应照常算 1 台:%+v %v", snap.ActiveTerminals, err)
	}
	// 接了但回空串,也一样
	s.VirtualIfMACs = func() []string { return nil }
	snap, err = s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals == nil || *snap.ActiveTerminals != 1 {
		t.Fatalf("回空时也照常算:%+v %v", snap.ActiveTerminals, err)
	}
}

// 内核是 mihomo 时,Open-Box 常驻内存要把 mihomo 进程算进去(以前只认 sing-box,只剩后端自己)。
func TestOpenboxMemoryFollowsKernel(t *testing.T) {
	s, dir, _ := fixture(t)
	write(t, dir, "99/comm", "mihomo\n")
	write(t, dir, "99/status", "Name:\tmihomo\nVmRSS:\t   7000 kB\n")
	s.Kernel = func() string { return "mihomo" }
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m := snap.Memory; m == nil || m.Openbox == nil || *m.Openbox != 9000*1024 { // 后端自己 2000 + mihomo 7000,不含 sing-box
		t.Fatalf("mihomo 下 Open-Box 常驻内存: %+v", snap.Memory)
	}
	// 切回 sing-box:立刻跟上,不含 mihomo
	s.Kernel = func() string { return "sing-box" }
	s.mu.Lock()
	s.hasPrev = false
	s.mu.Unlock()
	snap, err = s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m := snap.Memory; m == nil || m.Openbox == nil || *m.Openbox != 5000*1024 {
		t.Fatalf("sing-box 下 Open-Box 常驻内存: %+v", snap.Memory)
	}
}

// steal 是虚拟化宿主借走的时间,不算本机负载(上游 CalcCPUUsage 扣的是 idle + iowait + steal)。
// 这一次采样:总量 +1100,idle 900、steal 100 → 只有 100 是真正在干活 → 9.1%(不扣 steal 会算成 18.2%)。
func TestCPUUsageExcludesSteal(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stat", "cpu  0 0 0 1000 0 0 0 0 0 0\ncpu0 0 0 0 1000 0 0 0 0 0 0\n")
	write(t, dir, "meminfo", meminfo)
	now := time.UnixMilli(1_700_000_000_000)
	s := &Service{ProcDir: dir, Now: func() time.Time { return now }}
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	step(t, dir, &now, "cpu  100 0 0 1900 0 0 0 100 0 0\ncpu0 100 0 0 1900 0 0 0 100 0 0\n")
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantUsage(t, snap.CPU.Usage, 9.09, "steal 不算负载的总使用率")
}

// 起了后台采样之后,请求拿的是缓存:10 秒内即使 /proc 变了也照样给上一次的结果(上游 snapshot 的 10 秒判定);
// 过了 10 秒不再现采一次顶上,而是按上游给「空壳」:at / cpu.usage / memory 都是 null,cores 是空数组。
func TestSnapshotServedFromCache(t *testing.T) {
	s, dir, now := fixture(t)
	base, err := s.Snapshot(context.Background()) // 第一次:建基线并写进缓存
	if err != nil {
		t.Fatal(err)
	}
	s.serveCache = true // 等价于 Start 之后的状态(这里不真的起 goroutine)
	step(t, dir, now, statB)
	again, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.At != base.At {
		t.Fatalf("10 秒内应该给缓存:base=%v again=%v", base.At, again.At)
	}
	*now = now.Add(11 * time.Second)
	later, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if later.At != nil {
		t.Fatalf("超过 10 秒应该给 at:null(不现算): %v", *later.At)
	}
	if later.CPU.Usage != nil {
		t.Fatalf("空壳的 cpu.usage 应该是 null: %v", *later.CPU.Usage)
	}
	if later.CPU.Cores == nil || len(later.CPU.Cores) != 0 {
		t.Fatalf("空壳的 cores 应该是空数组: %#v", later.CPU.Cores)
	}
	if later.Memory != nil {
		t.Fatalf("空壳的 memory 应该是 null: %+v", later.Memory)
	}
	if later.ActiveTerminals != nil {
		t.Fatalf("活跃终端也过期了,应该是 null: %v", *later.ActiveTerminals)
	}
	// 后台采样恢复(模拟下一次 tick)之后又是新鲜快照
	if _, err := s.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if fresh.At == nil || *fresh.At != now.UnixMilli() {
		t.Fatalf("重新采样后应该又是新鲜快照: %+v", fresh.At)
	}
}

// 活跃终端和 cpu 快照是两条线(上游 snapshot() 每次都按当前连接来源现算 activeTerminals,
// cpu 则可能已经是空壳)。采集循环卡住、cpu 清空时,只要内核还答得出连接,终端数照给。
func TestSnapshotTerminalsSurviveStaleCPU(t *testing.T) {
	s, _, now := fixture(t)
	s.TerminalSources = func(context.Context) ([]TerminalSource, error) {
		return []TerminalSource{{IP: "192.168.1.9"}}, nil
	}
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.serveCache = true
	*now = now.Add(11 * time.Second)
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.At != nil || snap.CPU.Usage != nil {
		t.Fatalf("cpu 应该已经是空壳: %+v", snap)
	}
	if snap.ActiveTerminals == nil || *snap.ActiveTerminals != 1 {
		t.Fatalf("终端数应该照给: %v", snap.ActiveTerminals)
	}
}

// 后台每秒采样只采 CPU/内存,不去问内核连接;活跃终端只在请求 Snapshot 时现算(上游 snapshot() 口径)。
func TestBackgroundRefreshDoesNotQueryTerminals(t *testing.T) {
	s, _, _ := fixture(t)
	calls := 0
	s.TerminalSources = func(context.Context) ([]TerminalSource, error) {
		calls++
		return []TerminalSource{{IP: "192.168.1.9"}}, nil
	}
	if _, err := s.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("后台采样不该查内核连接,实际调用 %d 次", calls)
	}
	s.serveCache = true
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || snap.ActiveTerminals == nil || *snap.ActiveTerminals != 1 {
		t.Fatalf("请求时应现算一次: calls=%d terminals=%v", calls, snap.ActiveTerminals)
	}
}

// 同名进程里,只有真的在跑本配置的才算进 Open-Box 常驻内存;check / format 这些一次性子命令不算。
func TestOpenboxMemorySkipsOneShotCommands(t *testing.T) {
	s, dir, _ := fixture(t)
	write(t, dir, "91/comm", "sing-box\n")
	write(t, dir, "91/status", "Name:/tsing-box/nVmRSS:/t  40000 kB\n") // 部署时的 check 进程
	write(t, dir, "91/cmdline", "sing-box\x00check\x00-c\x00/etc/openbox/config.json\x00")
	write(t, dir, "77/cmdline", "sing-box\x00run\x00-c\x00/etc/openbox/config.json\x00")
	s.ConfigFile = func() string { return "/etc/openbox/config.json" }
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m := snap.Memory; m == nil || m.Openbox == nil || *m.Openbox != 5000*1024 { // 后端自己 2000 + 正在跑的 3000
		t.Fatalf("不该把 check 进程算进来: %+v", snap.Memory)
	}
	// 配置路径对不上(比如内核跑的是别的配置):同样不算
	s.ConfigFile = func() string { return "/etc/openbox/other.json" }
	s.mu.Lock()
	s.hasRSS, s.hasPrev = false, false
	s.mu.Unlock()
	snap, err = s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m := snap.Memory; m == nil || m.Openbox == nil || *m.Openbox != 2000*1024 {
		t.Fatalf("路径对不上时只剩后端自己: %+v", snap.Memory)
	}
}

// 邻居表 60 秒才重读一次(上游 identityIntervalMs),不必每个采样都去读 ARP / 跑 ip neigh。
func TestNeighborsCached(t *testing.T) {
	s, _, now := fixture(t)
	calls := 0
	s.Sources = func(context.Context) ([]string, error) { return []string{"192.168.1.10"}, nil }
	s.Neighbors = func(context.Context) map[string]string {
		calls++
		return map[string]string{"192.168.1.10": "aa:aa"}
	}
	s.LocalAddrs = func() []netip.Addr { return nil }
	for i := 0; i < 3; i++ {
		if _, err := s.Snapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
	}
	if calls != 1 {
		t.Fatalf("60 秒内应该只读一次邻居表,实际 %d 次", calls)
	}
	*now = now.Add(61 * time.Second)
	if _, err := s.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("过了 60 秒要重读一次,实际 %d 次", calls)
	}
}

// 上游 Ij() 的三条排除/合并规则:面板自己的入站(panel-in)、路由测试的探针入站(openbox-probe*)、
// 探针网卡的固定 MAC 都不算终端;连接自带 sourceMAC 时按它把同一台设备的多个 IP 合并(不必查邻居表)。
func TestActiveTerminalsSkipsPanelProbeAndMergesByConnMAC(t *testing.T) {
	s, _, _ := fixture(t)
	s.TerminalSources = func(context.Context) ([]TerminalSource, error) {
		return []TerminalSource{
			{IP: "192.168.1.30", MAC: "aa:bb:cc:dd:ee:01", InboundName: "panel-in"},    // 你开面板的那条
			{IP: "192.168.1.31", MAC: "aa:bb:cc:dd:ee:02", Inbound: "openbox-probe-1"}, // 探针
			{IP: "192.168.1.32", MAC: "AA:BB:CC:DD:EE:03"},                             // 真终端(大写 MAC)
			{IP: "192.168.1.33", MAC: "aa:bb:cc:dd:ee:03"},                             // 同一台设备
			{IP: "192.168.1.34", MAC: "02:4f:42:00:00:01"},                             // 探针网卡固定 MAC
			{IP: "192.168.1.35", MAC: "01:00:5e:00:00:01"},                             // 组播位 MAC,不可信
			{IP: "224.0.0.1"},       // 组播地址
			{IP: "255.255.255.255"}, // 广播
		}, nil
	}
	s.LocalAddrs = func() []netip.Addr { return nil }
	snap, err := s.Snapshot(context.Background())
	if err != nil || snap.ActiveTerminals == nil {
		t.Fatalf("%+v %v", snap.ActiveTerminals, err)
	}
	// 32/33 按 MAC 合并成 1 台;35 的 MAC 不可信、邻居表也没有 → 按 IP 算 1 台;其余全被排掉
	if *snap.ActiveTerminals != 2 {
		t.Fatalf("应为 2 台,实际 %d", *snap.ActiveTerminals)
	}
}

// v0.1.523: Open-Box 常驻内存拆成面板 / 内核 / 桥接,取 RssAnon+RssShmem(不把可回收文件页算进来);
// openbox 恒等于三项之和;没有 nut-bridge 进程时桥接为 0 且字段仍出现。
func TestOpenboxMemoryBreakdown(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stat", statA)
	write(t, dir, "meminfo", meminfo)
	write(t, dir, "self/status", "Name:\topenbox-backend\nVmRSS:\t 9000 kB\nRssAnon:\t 1000 kB\nRssShmem:\t 200 kB\n")
	write(t, dir, "77/comm", "sing-box\n")
	write(t, dir, "77/status", "Name:\tsing-box\nVmRSS:\t 9000 kB\nRssAnon:\t 3000 kB\nRssShmem:\t 500 kB\n")
	write(t, dir, "66/comm", "nut-bridge\n")
	write(t, dir, "66/status", "Name:\tnut-bridge\nVmRSS:\t 9000 kB\nRssAnon:\t 400 kB\nRssShmem:\t 100 kB\n")
	write(t, dir, "88/comm", "dnsmasq\n")
	write(t, dir, "88/status", "VmRSS:\t 9999 kB\nRssAnon:\t 9999 kB\nRssShmem:\t 9999 kB\n")
	now := time.UnixMilli(1_700_000_000_000)
	s := &Service{ProcDir: dir, Now: func() time.Time { return now }}
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := snap.Memory
	if m == nil || m.Openbox == nil || m.OpenboxPanel == nil || m.OpenboxKernel == nil || m.OpenboxBridge == nil {
		t.Fatalf("breakdown fields missing: %+v", m)
	}
	if *m.OpenboxPanel != 1200*1024 || *m.OpenboxKernel != 3500*1024 || *m.OpenboxBridge != 500*1024 {
		t.Fatalf("panel/kernel/bridge = %d/%d/%d", *m.OpenboxPanel, *m.OpenboxKernel, *m.OpenboxBridge)
	}
	if *m.Openbox != 5200*1024 || *m.Openbox != *m.OpenboxPanel+*m.OpenboxKernel+*m.OpenboxBridge {
		t.Fatalf("openbox total = %d", *m.Openbox)
	}
}

func TestOpenboxMemoryBreakdownNoBridgeAndKernelSwitch(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "stat", statA)
	write(t, dir, "meminfo", meminfo)
	write(t, dir, "self/status", "VmRSS:\t 9000 kB\nRssAnon:\t 1000 kB\nRssShmem:\t 200 kB\n")
	write(t, dir, "77/comm", "sing-box\n")
	write(t, dir, "77/status", "VmRSS:\t 9000 kB\nRssAnon:\t 3000 kB\nRssShmem:\t 500 kB\n")
	write(t, dir, "99/comm", "mihomo\n")
	write(t, dir, "99/status", "VmRSS:\t 9000 kB\nRssAnon:\t 7000 kB\nRssShmem:\t 1000 kB\n")
	now := time.UnixMilli(1_700_000_000_000)
	s := &Service{ProcDir: dir, Now: func() time.Time { return now }, Kernel: func() string { return "sing-box" }}
	snap, err := s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := snap.Memory
	if m == nil || m.OpenboxBridge == nil || *m.OpenboxBridge != 0 || *m.Openbox != 4700*1024 {
		t.Fatalf("sing-box: %+v", m)
	}
	// 立刻切 mihomo:不等 5 秒缓存过期,且旧内核不再计入
	s.Kernel = func() string { return "mihomo" }
	snap, err = s.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m = snap.Memory
	if m == nil || *m.OpenboxKernel != 8000*1024 || *m.Openbox != 9200*1024 {
		t.Fatalf("mihomo: %+v", m)
	}
}
