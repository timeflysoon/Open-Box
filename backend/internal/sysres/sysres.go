// Package sysres 实现 /api/openbox/system/resources 背后的采样:CPU(总 + 每核)、内存(总 / 可用 / 已用 / Open-Box 常驻)、
// 活跃终端数。响应形状取自前端 api/openbox.ts 的 SystemResources 和概览页「硬件负载」、侧边栏卡片的用法
// (阈值着色、每核展开、内存三段进度条、概览的「活跃终端」)。
//
// 口径对齐上游 v0.1.462 的 system/resources 采集器(上游 v0.1.509 的闭源 Go 版保留了同一套结构:后台 Start/Stop 循环、
// sampleOnce、refreshIdentities、readOpenboxMemoryFast 这几个符号在二进制里都在,见下):
//
//   - 后台每秒采一次(Start),快照缓存 10 秒(前端 2 秒轮询就落在这个缓存里)。这一点是数值口径的关键:
//     使用率是「相邻两次 /proc/stat 的差」,窗口就是采样周期。按请求现算时窗口等于轮询间隔(2 秒),
//     尖峰被摊平一倍;上游始终是 1 秒窗口,所以同为瞬时负载,上游的数字更尖。
//   - 第一次采样只建基线,usage 给 null(上游第一次 tick 也是 null);不四舍五入,小数位交给前端 toFixed(1)。
//   - CPU 读 /proc/stat:使用率 = 1 − (idle + iowait + steal) / total。steal 不算「本机在用」,
//     上游的 CalcCPUUsage 就是这么扣的。只有一个核时不列每核。总量行缺失时用每核平均顶上(上游同一条退路)。
//   - 内存读 /proc/meminfo:可用 = MemAvailable(老内核没有就用 MemFree + Buffers + Cached + SReclaimable − Shmem),
//     夹在 [0, 总量] 之间;已用 = 总 − 可用。
//   - Open-Box 常驻内存 = 后端自己 + 正在跑本配置的内核进程的 VmRSS 之和(读不到进程就不给这个字段)。
//     5 秒才重读一次(上游 memoryIntervalMs),中间的采样沿用上一次的值。
//   - 活跃终端:内核当前连接里出现的来源 IP,先排掉面板自己的入站(panel-in)与探针入站(openbox-probe*),
//     再排掉本机地址、回环、未指定、组播/广播;连接自带 sourceMAC 时按 MAC 合并 IPv4 / IPv6,
//     没有就查邻居表,认不出的 IP 各算一个。邻居表 60 秒缓存一次(上游 identityIntervalMs)。
package sysres

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"math"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// Core 是一个 CPU 核的负载。ID 形如 cpu0(前端转成大写显示)。
// Usage 为 nil 表示这一轮没有可比的上一次采样(刚启动后的第一次),上游此时给的是 null 而不是 0。
type Core struct {
	ID    string   `json:"id"`
	Usage *float64 `json:"usage"`
}

// CPU 总负载和每核负载,单位 %。上游不算小数位,由前端 toFixed(1) 显示。
type CPU struct {
	Usage *float64 `json:"usage"`
	Cores []Core   `json:"cores"`
}

// Memory 单位字节。Openbox 读不到时为 nil。
// v0.1.523 起 Openbox 拆成面板 / 内核 / 桥接三项;openbox 是三项之和(RssAnon+RssShmem,缺项回退 VmRSS)。
type Memory struct {
	Total         int64  `json:"total"`
	Used          int64  `json:"used"`
	Available     int64  `json:"available"`
	Openbox       *int64 `json:"openbox,omitempty"`
	OpenboxPanel  *int64 `json:"openboxPanel,omitempty"`
	OpenboxKernel *int64 `json:"openboxKernel,omitempty"`
	OpenboxBridge *int64 `json:"openboxBridge,omitempty"`
}

// Snapshot 是某一刻的系统资源。At 是毫秒时间戳。
// 采集循环卡住超过 10 秒时上游给的是 null(连同 cpu 与 memory 一起清空,cores 给空数组),
// 不是拿请求这一刻的数据顶上,所以 At 可空。
type Snapshot struct {
	At              *int64  `json:"at"`
	CPU             CPU     `json:"cpu"`
	Memory          *Memory `json:"memory"`
	ActiveTerminals *int    `json:"activeTerminals"`
}

// TerminalSource 是一条内核连接里「谁发起的」那部分:来源 IP、连接自带的来源 MAC、入站名。
// 上游 Ij() 就是按这三样算活跃终端的:面板自己的入站(panel-in)和路由测试的探针入站
// (openbox-probe*)不算终端;连接自带 sourceMAC 时优先用它把同一台设备的 IPv4 / IPv6 合并。
type TerminalSource struct {
	IP          string
	MAC         string
	Inbound     string
	InboundName string
}

// Service 采样。零值可用(读真实的 /proc,没有终端统计)。
type Service struct {
	// ProcDir 默认 /proc。
	ProcDir string
	// Now 默认 time.Now。
	Now func() time.Time
	// Sources 返回内核当前连接的来源 IP;nil = 不统计活跃终端。
	// 只给 IP 时按邻居表合并同一台设备;要按连接自带的 MAC 合并、要排掉面板与探针入站,
	// 用 TerminalSources(装配层走那条)。
	Sources func(ctx context.Context) ([]string, error)
	// TerminalSources 是 Sources 的完整版:除 IP 还带入站名与连接自带的来源 MAC。
	// 非 nil 时优先于 Sources(上游 Ij() 就按这几样算)。
	TerminalSources func(ctx context.Context) ([]TerminalSource, error)
	// Neighbors 返回邻居表里 IP → MAC(小写);nil 或出错 = 都当作未知 MAC。
	Neighbors func(ctx context.Context) map[string]string
	// LocalAddrs 返回本机所有接口地址(要从终端里排除);nil = 不排除。
	LocalAddrs func() []netip.Addr
	// VirtualIfMACs 返回虚拟终端网卡的 MAC(小写),这些不是真终端。
	// 路由测试 / 终端测试会临时建一个命名空间接进 LAN,DHCP 会给它一个地址,
	// 内核连接表里也会看到它 —— 但它只是测试用的假设备,不该算进活跃终端。
	// nil = 不排除。
	VirtualIfMACs func() []string
	// KernelComm 内核进程的 comm,默认 sing-box;用来算 Open-Box 常驻内存。
	KernelComm string
	// Kernel 返回当前内核的 comm(sing-box / mihomo),每次采样都问一遍,内核切换后立刻跟上;
	// 非 nil 时优先于 KernelComm,返回空串退回 KernelComm / 默认。
	Kernel func() string
	// Container 覆盖容器检测(测试用);nil 时用 system.InContainer()。
	// 容器里内存总量 / 可用内存按 cgroup 限额裁剪，已用重算；cgroup 用量读不到时保持
	// /proc/meminfo 的读数，不能把内存清零（v0.1.522 的显示修复）。
	Container *bool
	// CgroupDir 覆盖 /sys/fs/cgroup(测试用)。
	CgroupDir string
	// ReadFile 允许测试注入 meminfo / cgroup 文件；nil = os.ReadFile。
	ReadFile func(string) ([]byte, error)
	// ConfigFile 返回正在跑的内核配置路径(按当前内核算:sing-box 是 config.json,mihomo 是 mihomo.yaml)。
	// 设了它才算「正在跑本配置的那个进程」:cmdline 里必须有这个路径,
	// 排除部署时顺手跑的 sing-box check / format 这类短命进程(它们也是同名进程,会把 Open-Box 常驻内存瞬间顶高)。
	ConfigFile func() string

	mu       sync.Mutex
	prev     cpuSample
	hasPrev  bool
	cpu      CPU
	cached   Snapshot
	cachedAt time.Time
	hasCache bool
	// serveCache 只在 Start 之后为真:后台每秒采一次,请求直接拿缓存(和上游一样,快到期的旧值也能用)。
	// 没有 Start 时(测试、一次性采样)仍然按请求现算。
	serveCache bool
	// 活跃终端的邻居表缓存(上游 identityIntervalMs = 60s)
	ident    map[string]string
	identAt  time.Time
	hasIdent bool
	// Open-Box 常驻内存分项的缓存(上游 memoryIntervalMs = 5s);rssComm 记缓存是按哪个内核算的
	rssPanel  int64
	rssKernel int64
	rssBridge int64
	rssOK     bool
	rssAt     time.Time
	hasRSS    bool
	rssComm   string
	// 进程号缓存:内核进程不变时不用每 5 秒把 /proc 里一百多个 comm 全读一遍;
	// 进程退出/换内核会立刻回退到全量扫描,桥接进程最多 60 秒发现一次。
	pidsComm   string
	pidsAt     time.Time
	kernelPids []int
	bridgePids []int
	// LocalAddrs 缓存(60 秒):本机地址变化很慢,没必要每秒做一次 net.InterfaceAddrs。
	localAt time.Time
	locals  []netip.Addr
}

const (
	// tickGap 是后台采样周期。上游 intervalMs = 1s,CPU 使用率的窗口就是它。
	tickGap = time.Second
	// cacheTTL 是快照最长复用时间(上游 snapshot 里 10 秒的判定)。
	cacheTTL = 10 * time.Second
	// rssGap 是 Open-Box 常驻内存的重读间隔(上游 memoryIntervalMs)。
	rssGap = 5 * time.Second
	// identityGap 是邻居表的缓存时长(上游 identityIntervalMs)。
	identityGap = 60 * time.Second
	// probeIfMAC 是上游写死的「探针网卡」MAC(路由测试临时建的那张),按它排掉假终端。
	probeIfMAC = "02:4f:42:00:00:01"
)

func (s *Service) procDir() string {
	if s.ProcDir != "" {
		return s.ProcDir
	}
	return "/proc"
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Start 起后台采样:立刻采一次(只建基线,第一次的 CPU 使用率是 null,和上游一样),
// 之后每秒采一次(tickGap),结果缓存给 Snapshot 用。
// 不调用它就是「按请求现算」的行为(测试和一次性采样用),口径不受影响。
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.serveCache {
		s.mu.Unlock()
		return
	}
	s.serveCache = true
	s.mu.Unlock()
	go func() {
		_, _ = s.refresh(ctx)
		t := time.NewTicker(tickGap)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.refresh(ctx)
			}
		}
	}()
}

// Snapshot 给概览页用的快照。起了后台采样(Start)时只给缓存:超过 10 秒没有新采样,
// 就按上游给「空壳」——at / cpu.usage / memory 都是 null,cores 是空数组——
// 而不是拿请求这一刻的数据现采一次顶上(那会把「采集循环卡住了」显示成一切正常)。
// 活跃终端是另一条线:上游 snapshot() 每次都按当前的连接来源现算,采集循环卡住时它可能还有值,
// 所以空壳这一支也现算一次(内核答不出连接就是 null)。
// 没有 Start 时(测试、一次性采样)仍然按请求现算。
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	serving := s.serveCache
	hasCache, cached, at := s.hasCache, s.cached, s.cachedAt
	s.mu.Unlock()
	if !serving {
		out, err := s.refresh(ctx)
		if err == nil {
			out.ActiveTerminals = s.activeTerminals(ctx)
		}
		return out, err
	}
	if hasCache && s.now().Sub(at) <= cacheTTL {
		out := cached
		// 活跃终端是另一条线:上游 snapshot() 每次请求都按当前连接来源现算,
		// 不跟 CPU/内存缓存走;后台每秒采样也不去问内核连接(没有请求时不该耗这份 CPU)。
		out.ActiveTerminals = s.activeTerminals(ctx)
		return out, nil
	}
	out := Snapshot{CPU: CPU{Cores: []Core{}}}
	out.ActiveTerminals = s.activeTerminals(ctx)
	return out, nil
}

// activeTerminals 现算一次活跃终端数;内核没接或答不出时返回 nil(响应里就不带这个字段)。
func (s *Service) activeTerminals(ctx context.Context) *int {
	if srcs, err := s.terminalSources(ctx); err == nil {
		n := s.countTerminals(ctx, srcs)
		return &n
	}
	return nil
}

// refresh 采一次并写进缓存。后台循环和「没有后台循环时的请求」都走这里。
// 只采 CPU / 内存;活跃终端按请求现算,不放进这份每秒缓存。
func (s *Service) refresh(ctx context.Context) (Snapshot, error) {
	cpu, err := s.sampleCPU(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	now := s.now()
	at := now.UnixMilli()
	out := Snapshot{At: &at, CPU: cpu}
	out.Memory = s.memory()
	s.mu.Lock()
	s.cached, s.cachedAt, s.hasCache = out, now, true
	s.mu.Unlock()
	return out, nil
}

// terminalSources 优先用完整版(TerminalSources),否则把只有 IP 的 Sources 包一层。
// 两个都没接时返回 error,调用方据此不给 activeTerminals 字段。
func (s *Service) terminalSources(ctx context.Context) ([]TerminalSource, error) {
	if s.TerminalSources != nil {
		return s.TerminalSources(ctx)
	}
	if s.Sources == nil {
		return nil, errors.New("没有接终端来源")
	}
	ips, err := s.Sources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TerminalSource, 0, len(ips))
	for _, ip := range ips {
		out = append(out, TerminalSource{IP: ip})
	}
	return out, nil
}

// ---- CPU ----

type cpuTimes struct{ idle, total uint64 }

type cpuSample struct {
	all    cpuTimes
	hasAll bool
	cores  []namedTimes
}

type namedTimes struct {
	id string
	t  cpuTimes
}

func (s *Service) readCPU() (cpuSample, error) {
	b, err := os.ReadFile(s.procDir() + "/stat")
	if err != nil {
		return cpuSample{}, err
	}
	return parseStat(b)
}

func parseStat(b []byte) (cpuSample, error) {
	var out cpuSample
	got := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		var vals []uint64
		for _, x := range f[1:] {
			v, err := strconv.ParseUint(x, 10, 64)
			if err != nil {
				break
			}
			vals = append(vals, v)
		}
		if len(vals) < 4 {
			continue
		}
		// user nice system idle iowait irq softirq steal(guest 已经算在 user 里,不重复加)
		var total uint64
		for i, v := range vals {
			if i >= 8 {
				break
			}
			total += v
		}
		// idle 这一项把 iowait 和 steal 一起算成「没在干活」:上游 CalcCPUUsage 的
		// (n − r[3] − r[4] − r[7]) / n 就是这个意思。steal 是虚拟化宿主借走的时间,不算本机负载。
		idle := vals[3]
		if len(vals) > 4 {
			idle += vals[4]
		}
		if len(vals) > 7 {
			idle += vals[7]
		}
		t := cpuTimes{idle: idle, total: total}
		got = true
		if f[0] == "cpu" {
			out.all = t
			out.hasAll = true
		} else {
			out.cores = append(out.cores, namedTimes{id: f[0], t: t})
		}
	}
	if !got {
		return cpuSample{}, errors.New("/proc/stat 里没有 cpu 行")
	}
	return out, nil
}

// usage 是两次采样的差,和上游 Rj() 同口径:没有上一次、计数回绕、总量没动都给 null(前端显示 0.0%);
// 不四舍五入,小数位由前端 toFixed(1) 决定。
func usage(prev, cur cpuTimes) *float64 {
	if cur.total < prev.total || cur.idle < prev.idle {
		return nil
	}
	dt := float64(cur.total - prev.total)
	if dt == 0 {
		return nil
	}
	di := float64(cur.idle - prev.idle)
	u := (1 - di/dt) * 100
	v := math.Min(100, math.Max(0, u))
	return &v
}

// sampleCPU 采一次。窗口就是两次采样之间(后台循环下是 tickGap = 1s,和上游 intervalMs 一致);
// 第一次只建基线,不给数值(上游第一次 tick 的 usage 也是 null)。
func (s *Service) sampleCPU(ctx context.Context) (CPU, error) {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.readCPU()
	if err != nil {
		return CPU{}, err
	}
	out := CPU{Cores: make([]Core, 0, len(cur.cores))}
	if !s.hasPrev {
		for _, c := range cur.cores {
			out.Cores = append(out.Cores, Core{ID: c.id})
		}
		s.prev, s.hasPrev, s.cpu = cur, true, out
		return out, nil
	}
	prevCores := make(map[string]cpuTimes, len(s.prev.cores))
	for _, c := range s.prev.cores {
		prevCores[c.id] = c.t
	}
	for _, c := range cur.cores {
		var u *float64
		if p, ok := prevCores[c.id]; ok {
			u = usage(p, c.t)
		}
		out.Cores = append(out.Cores, Core{ID: c.id, Usage: u})
	}
	if s.prev.hasAll && cur.hasAll {
		out.Usage = usage(s.prev.all, cur.all)
	}
	if out.Usage == nil {
		// 总量行缺失或不可用:上游用每核平均顶上(全部核都有数值时才算)
		sum, n := 0.0, 0
		for _, c := range out.Cores {
			if c.Usage == nil {
				n = -1
				break
			}
			sum += *c.Usage
			n++
		}
		if n > 0 {
			v := sum / float64(n)
			out.Usage = &v
		}
	}
	s.prev, s.cpu = cur, out
	return out, nil
}

// ---- 内存 ----

func (s *Service) inContainer() bool {
	if s.Container != nil {
		return *s.Container
	}
	return system.InContainer()
}

func (s *Service) readFile(path string) ([]byte, error) {
	if s.ReadFile != nil {
		return s.ReadFile(path)
	}
	return os.ReadFile(path)
}

func (s *Service) memory() *Memory {
	b, err := s.readFile(s.procDir() + "/meminfo")
	if err != nil {
		return nil
	}
	kv := map[string]int64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		kv[name] = v * 1024 // meminfo 单位是 kB
	}
	total := kv["MemTotal"]
	if total <= 0 {
		return nil
	}
	avail, ok := kv["MemAvailable"]
	if !ok {
		// 老内核没有 MemAvailable:上游同一条退路,还要加上可回收的 SReclaimable、扣掉共享内存 Shmem
		avail = kv["MemFree"] + kv["Buffers"] + kv["Cached"] + kv["SReclaimable"] - kv["Shmem"]
	}
	avail = min(max(avail, 0), total)
	if s.inContainer() {
		// 对齐 v0.1.526 sampleOnce：容器里以 cgroup 限额 / 可用内存裁剪，并重算已用；
		// 用量读不到（ok=false）时不改，保留上面的 meminfo 读数。
		if limit, cgAvail, ok := sysctx.CgroupMemory(sysctx.Env{CgroupDir: s.CgroupDir, ReadFile: s.ReadFile}); ok {
			total = min(total, limit)
			avail = min(avail, cgAvail)
		}
	}
	m := &Memory{Total: total, Available: avail, Used: total - avail}
	if bd, ok := s.openboxRSSCached(); ok {
		totalRSS, panel, kernel, bridge := bd.panel+bd.kernel+bd.bridge, bd.panel, bd.kernel, bd.bridge
		m.Openbox = &totalRSS
		m.OpenboxPanel = &panel
		m.OpenboxKernel = &kernel
		m.OpenboxBridge = &bridge
	}
	return m
}

// kernelComm 是当前内核进程名(sing-box / mihomo)。每次采样都问一遍,内核切换后立刻跟上。
func (s *Service) kernelComm() string {
	comm := s.KernelComm
	if s.Kernel != nil {
		if c := s.Kernel(); c != "" {
			comm = c
		}
	}
	if comm == "" {
		comm = "sing-box"
	}
	return comm
}

// residentBreakdown 是一次 Open-Box 常驻内存分项读数(字节)。
type residentBreakdown struct{ panel, kernel, bridge int64 }

// openboxRSSCached 是分项读数的 5 秒缓存(上游 memoryIntervalMs)。读不到时沿用上一次的结果,
// 免得每个采样都去扫一遍 /proc。换了内核(comm 变了)立刻重算,不等缓存过期。
func (s *Service) openboxRSSCached() (residentBreakdown, bool) {
	now := s.now()
	comm := s.kernelComm()
	s.mu.Lock()
	if s.hasRSS && s.rssComm == comm && now.Sub(s.rssAt) < rssGap {
		bd, ok := residentBreakdown{panel: s.rssPanel, kernel: s.rssKernel, bridge: s.rssBridge}, s.rssOK
		s.mu.Unlock()
		return bd, ok
	}
	s.mu.Unlock()
	bd, ok := s.readOpenboxBreakdown(comm)
	s.mu.Lock()
	s.rssPanel, s.rssKernel, s.rssBridge = bd.panel, bd.kernel, bd.bridge
	s.rssOK, s.rssAt, s.hasRSS, s.rssComm = ok, now, true, comm
	s.mu.Unlock()
	return bd, ok
}

// readOpenboxBreakdown 读面板自己 + 当前内核 + 桥接进程的常驻内存(RssAnon+RssShmem,缺项回退 VmRSS)。
func (s *Service) readOpenboxBreakdown(comm string) (residentBreakdown, bool) {
	var bd residentBreakdown
	found := false
	if v, ok := s.residentOf("self"); ok {
		bd.panel, found = v, true
	}
	pids := s.findOpenboxPids(comm)
	for _, pid := range pids[comm] {
		if !s.runsOurConfig(pid) {
			continue
		}
		if v, ok := s.residentOf(strconv.Itoa(pid)); ok {
			bd.kernel += v
			found = true
		}
	}
	// 桥接进程(nut-bridge)由上游客户端内核托管;main 不主动拉起,有进程时照实计入,没有时给 0。
	for _, pid := range pids["nut-bridge"] {
		if v, ok := s.residentOf(strconv.Itoa(pid)); ok {
			bd.bridge += v
			found = true
		}
	}
	return bd, found
}

// findOpenboxPids 复用上一次找到的内核/桥接进程号(每次先核对 comm 还是不是它),
// 进程重启时旧 pid 消失会立刻重扫;桥接进程空闲出现最晚 60 秒被看到。
func (s *Service) findOpenboxPids(comm string) map[string][]int {
	now := s.now()
	dir := s.procDir()
	s.mu.Lock()
	if s.pidsComm == comm && !s.pidsAt.IsZero() && now.Sub(s.pidsAt) < time.Minute && len(s.kernelPids) > 0 {
		kp := append([]int(nil), s.kernelPids...)
		bp := append([]int(nil), s.bridgePids...)
		s.mu.Unlock()
		if pidsHaveComm(dir, kp, comm) && pidsHaveComm(dir, bp, "nut-bridge") {
			return map[string][]int{comm: kp, "nut-bridge": bp}
		}
	} else {
		s.mu.Unlock()
	}
	all := system.FindProcsFor(dir, comm, "nut-bridge")
	kp := append([]int(nil), all[comm]...)
	bp := append([]int(nil), all["nut-bridge"]...)
	s.mu.Lock()
	s.pidsComm, s.pidsAt, s.kernelPids, s.bridgePids = comm, now, kp, bp
	s.mu.Unlock()
	return all
}

func pidsHaveComm(procDir string, pids []int, comm string) bool {
	for _, pid := range pids {
		b, err := os.ReadFile(procDir + "/" + strconv.Itoa(pid) + "/comm")
		if err != nil || strings.TrimSpace(string(b)) != comm {
			return false
		}
	}
	return true
}

// residentOf 是一个进程的常驻内存(字节)。v0.1.523 起优先 RssAnon+RssShmem(不含可回收文件页),
// 两项读不到时才回退 VmRSS(老内核 / 测试夹具)。
func (s *Service) residentOf(pid string) (int64, bool) {
	b, err := os.ReadFile(s.procDir() + "/" + pid + "/status")
	if err != nil {
		return 0, false
	}
	return parseResidentMemory(b)
}

func parseResidentMemory(b []byte) (int64, bool) {
	var vm, anon, shmem int64
	var hasVM, hasAnon, hasShmem bool
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		var dst *int64
		var ok *bool
		var rest string
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			dst, ok, rest = &vm, &hasVM, strings.TrimPrefix(line, "VmRSS:")
		case strings.HasPrefix(line, "RssAnon:"):
			dst, ok, rest = &anon, &hasAnon, strings.TrimPrefix(line, "RssAnon:")
		case strings.HasPrefix(line, "RssShmem:"):
			dst, ok, rest = &shmem, &hasShmem, strings.TrimPrefix(line, "RssShmem:")
		default:
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		if v, err := strconv.ParseInt(f[0], 10, 64); err == nil && v >= 0 {
			*dst = v
			*ok = true
		}
	}
	if hasAnon && hasShmem {
		kb := anon + shmem
		if kb >= 0 && kb <= (int64(^uint64(0)>>1))/1024 {
			return kb * 1024, true
		}
	}
	if hasVM && vm >= 0 && vm <= (int64(^uint64(0)>>1))/1024 {
		return vm * 1024, true
	}
	return 0, false
}

// runsOurConfig 判断这个同名进程是不是真的在跑我们的配置。上游用 pidof + cmdline 校验(参数里有 run 和 -c 配置路径),
// 目的是排除部署时顺手跑的那些短命子命令(sing-box check / format / geoip ...);它们也是同名进程,会把
// 「Open-Box 常驻内存」瞬间顶高几十 MB,正好落在一次采样里就是一个尖峰。
// 这里按内核中立的方式实现:cmdline 里必须有本次配置的路径,且不能是那些一次性子命令。
// ConfigFile 没设(测试、拿不到配置路径)时不校验,行为和以前一样。
func (s *Service) runsOurConfig(pid int) bool {
	if s.ConfigFile == nil {
		return true
	}
	file := s.ConfigFile()
	if file == "" {
		return true
	}
	b, err := os.ReadFile(s.procDir() + "/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	hasConfig := false
	for _, a := range args {
		switch a {
		case "check", "format", "version", "generate", "merge", "convert", "geosite", "geoip", "rule-set", "rule_set":
			return false
		}
		if a == file {
			hasConfig = true
		}
	}
	return hasConfig
}

// ---- 活跃终端 ----

// identities 取邻居表(IP → MAC),60 秒缓存一次。上游 refreshIdentities 就是这个周期:
// ARP 表变化很慢,每个采样去读一遍 /proc/net/arp、再跑一次 `ip -6 neigh` 没必要。
func (s *Service) identities(ctx context.Context) map[string]string {
	if s.Neighbors == nil {
		return nil
	}
	now := s.now()
	s.mu.Lock()
	if s.hasIdent && now.Sub(s.identAt) < identityGap {
		out := s.ident
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()
	ident := s.Neighbors(ctx)
	s.mu.Lock()
	s.ident, s.identAt, s.hasIdent = ident, now, true
	s.mu.Unlock()
	return ident
}

func (s *Service) localAddrs() []netip.Addr {
	now := s.now()
	s.mu.Lock()
	if !s.localAt.IsZero() && now.Sub(s.localAt) < identityGap {
		out := s.locals
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()
	addrs := s.LocalAddrs()
	s.mu.Lock()
	s.locals, s.localAt = addrs, now
	s.mu.Unlock()
	return addrs
}

func (s *Service) countTerminals(ctx context.Context, sources []TerminalSource) int {
	local := map[netip.Addr]bool{}
	if s.LocalAddrs != nil {
		for _, a := range s.localAddrs() {
			local[a.Unmap()] = true
		}
	}
	neigh := s.identities(ctx)
	virtual := map[string]bool{}
	if s.VirtualIfMACs != nil {
		for _, mac := range s.VirtualIfMACs() {
			if mac != "" {
				virtual[strings.ToLower(mac)] = true
			}
		}
	}
	virtual[probeIfMAC] = true
	seen := map[string]bool{}
	for _, src := range sources {
		// 面板自己的入站(panel-in)与路由测试的探针入站(openbox-probe*)不是终端:
		// 前者是你在浏览器里开面板,后者是我们自己发起的测试连接。
		if panelOrProbeInbound(src.Inbound) || panelOrProbeInbound(src.InboundName) {
			continue
		}
		a, ok := parseAddr(src.IP)
		if !ok || !isTerminalAddr(a) || local[a] {
			continue
		}
		key := a.String()
		mac := normalizeMAC(src.MAC)
		if mac == "" {
			mac = neigh[key]
		}
		if mac != "" {
			if virtual[strings.ToLower(mac)] {
				continue
			}
			key = "mac:" + strings.ToLower(mac)
		}
		seen[key] = true
	}
	return len(seen)
}

// panelOrProbeInbound 判这条连接是不是面板自身或探针的入站(上游 Ij() 的排除条件)。
func panelOrProbeInbound(name string) bool {
	return name == "panel-in" || strings.HasPrefix(name, "openbox-probe")
}

// isTerminalAddr 是上游 Id() 的地址过滤:本机回环、未指定、组播/广播都不算终端。
func isTerminalAddr(a netip.Addr) bool {
	if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
		return false
	}
	if a.Is4() {
		b := a.As4()
		return b[0] < 224 // 224.0.0.0 起是组播,255.255.255.255 是广播
	}
	// IPv6: :: 与 ::1 已在上面排掉,ff00::/8 是组播(IsMulticast 已覆盖)
	return true
}

// normalizeMAC 只接受单播、非全零的 MAC(上游 Jv()):组播位或全零说明这条连接没给出可信 MAC。
func normalizeMAC(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 17 {
		return ""
	}
	var b [6]byte
	for i := 0; i < 6; i++ {
		hi, ok1 := hexVal(s[i*3])
		lo, ok2 := hexVal(s[i*3+1])
		if !ok1 || !ok2 || (i < 5 && s[i*3+2] != ':') {
			return ""
		}
		b[i] = hi<<4 | lo
	}
	if b[0]&1 != 0 { // 组播位
		return ""
	}
	if b == [6]byte{} {
		return ""
	}
	return s
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}

func parseAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '%'); i >= 0 { // IPv6 zone
		s = s[:i]
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// ParseARP 解析 /proc/net/arp:IP → MAC(小写),跳过没解析成功的(flags 0x0 或全 0 的 MAC)。
func ParseARP(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Scan() // 表头
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		mac := strings.ToLower(f[3])
		if f[2] == "0x0" || mac == "00:00:00:00:00:00" {
			continue
		}
		if a, ok := parseAddr(f[0]); ok {
			out[a.String()] = mac
		}
	}
	return out
}

// ParseIPNeigh 解析 `ip -6 neigh show` 的输出:形如 `fe80::1 dev br-lan lladdr aa:bb:cc:dd:ee:ff REACHABLE`,
// 没有 lladdr 的(FAILED / INCOMPLETE)跳过。
func ParseIPNeigh(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 1 {
			continue
		}
		mac := ""
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "lladdr" {
				mac = strings.ToLower(f[i+1])
				break
			}
		}
		if mac == "" {
			continue
		}
		if a, ok := parseAddr(f[0]); ok {
			out[a.String()] = mac
		}
	}
	return out
}

// Neighbors 返回读真实邻居表的函数:IPv4 读 /proc/net/arp,IPv6 用 run 跑 `ip -6 neigh show`(run 为 nil 就只有 IPv4)。
func Neighbors(procDir string, run system.Runner) func(ctx context.Context) map[string]string {
	if procDir == "" {
		procDir = "/proc"
	}
	return func(ctx context.Context) map[string]string {
		out := map[string]string{}
		if b, err := os.ReadFile(procDir + "/net/arp"); err == nil {
			for k, v := range ParseARP(b) {
				out[k] = v
			}
		}
		if run != nil {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if res, err := run(cctx, "ip", "-6", "neigh", "show"); err == nil && res.Code == 0 {
				for k, v := range ParseIPNeigh([]byte(res.Stdout)) {
					out[k] = v
				}
			}
		}
		return out
	}
}

// LocalAddrs 返回本机所有接口上的 IP 地址(排除终端统计用)。读不到返回空。
func LocalAddrs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}
