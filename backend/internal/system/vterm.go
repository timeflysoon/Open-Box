package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// 虚拟终端的网络部分(terminal-test 的第一步):一个独立的网络命名空间,里面放 veth 的一头,
// 另一头接到 LAN 网桥上,让这个命名空间像一台普通的 LAN 设备。本文件只管「建出来」和「拆干净」,
// 不取 IP(DHCP)、不发探测、不取证,那些在后面的步骤里做。
//
// 与上游 526 面板的行为一致(真机核对过):
//   - 名字固定:命名空间 openbox-probe,veth 两头 obprobe0 / obprobe1,命名空间里那半根固定 MAC;
//   - 状态只在内存里,没有落盘记账:进程重启后内存里什么都没有,所以启动时按固定名字扫一遍,
//     把上次留下的命名空间 / veth / 取址回调脚本拆掉(见 Sweep);
//   - 先拆后建:要建的时候先把同名残留拆干净再建;本进程建好的还在就沿用;
//   - 空闲拆除由调用方(terminaltest 的 IdleAfter,10 分钟)计时后调 Teardown;
//   - 进程退出时不拆(上游没有退出钩子):残留留给下次启动的 Sweep 或下次 Ensure 先拆后建。

// 默认名字,与上游 lan-probe.mjs 的 PROBE_NETNS / PROBE_VETH_HOST / PROBE_VETH_NS 一致:
// 命名空间叫 openbox-probe,veth 两头是 obprobe0 / obprobe1。接口名最长 15 个字符。
const (
	VTermDefaultNamespace = "openbox-probe"
	VTermDefaultHostIf    = "obprobe0"
	VTermDefaultPeerIf    = "obprobe1"
)

// VTermMAC 是 veth 在命名空间里那半根的固定 MAC(上游 PROBE_MAC)。
// 每次重建都用同一个,所以 dnsmasq 每次发的是同一个租约,租约表里只出现一台 openbox-probe。
const VTermMAC = "02:4f:42:00:00:01"

// VTermProbeName 是这台虚拟终端对外报的名字:DHCP 请求里的 hostname、面板上「虚拟终端 …」显示的名字。
// 与上游 PROBE_HOSTNAME 一致(上游 PROBE_HOSTNAME = PROBE_NETNS = "openbox-probe")。
const VTermProbeName = "openbox-probe"

var vtermNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

var macRe = regexp.MustCompile(`link/ether ([0-9a-f]{2}(?::[0-9a-f]{2}){5})`)

// VirtualTerminal 是建好的虚拟终端(对应前端 source 里的 name / mac / lanDevice / reused)。
type VirtualTerminal struct {
	Namespace string
	HostIf    string
	PeerIf    string
	LANDevice string
	MAC       string
	Reused    bool // 这次是沿用本进程之前建好的
}

// VTermNet 管虚拟终端的命名空间和 veth。零值的函数字段用真实实现补上。
type VTermNet struct {
	Run       Runner
	Namespace string // 为空用 VTermDefaultNamespace
	HostIf    string
	PeerIf    string

	// IsBridge 判断一块网卡是不是网桥;默认看 /sys/class/net/<名字>/bridge 在不在。
	IsBridge  func(dev string) bool
	WriteFile func(path string, data []byte, perm os.FileMode) error // 默认 store.WriteFileAtomic
	Remove    func(path string) error
	// Kill 给命名空间里残留的进程发信号;默认 os.Process.Signal。
	Kill  func(pid int, sig syscall.Signal) error
	Sleep func(time.Duration)
	Now   func() time.Time
	// CmdTimeout 是单条命令的超时,默认 10 秒。
	CmdTimeout time.Duration
	// LookPath 找 DHCP 客户端程序,默认 exec.LookPath;ScriptDir 是放取址回调脚本的目录,默认 os.TempDir()
	// (OpenWrt 上是内存盘)。见 vterm_dhcp.go。
	LookPath  func(file string) (string, error)
	ScriptDir string

	mu    sync.Mutex
	cur   *VirtualTerminal // 本进程建好、仍在用的
	lease *DHCPLease       // 本次虚拟终端生命周期里第一次取到的租约;沿用终端不再重新取址(与 462/526 对齐)
}

func (n *VTermNet) names() (ns, host, peer string) {
	ns, host, peer = n.Namespace, n.HostIf, n.PeerIf
	if ns == "" {
		ns = VTermDefaultNamespace
	}
	if host == "" {
		host = VTermDefaultHostIf
	}
	if peer == "" {
		peer = VTermDefaultPeerIf
	}
	return
}

func (n *VTermNet) writeFile(p string, b []byte, perm os.FileMode) error {
	if n.WriteFile != nil {
		return n.WriteFile(p, b, perm)
	}
	return store.WriteFileAtomic(p, b, perm)
}

func (n *VTermNet) remove(p string) error {
	if n.Remove != nil {
		return n.Remove(p)
	}
	return os.Remove(p)
}

func (n *VTermNet) isBridge(dev string) bool {
	if n.IsBridge != nil {
		return n.IsBridge(dev)
	}
	_, err := os.Stat("/sys/class/net/" + dev + "/bridge")
	return err == nil
}

func (n *VTermNet) sleep(d time.Duration) {
	if n.Sleep != nil {
		n.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (n *VTermNet) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *VTermNet) kill(pid int, sig syscall.Signal) error {
	if n.Kill != nil {
		return n.Kill(pid, sig)
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(sig)
}

// run 运行一条命令。命令根本起不来是 error;退出码非 0 由调用方看 RunResult.Code。
func (n *VTermNet) run(ctx context.Context, name string, args ...string) (RunResult, error) {
	if n.Run == nil {
		return RunResult{}, errors.New("没有可用的命令运行器")
	}
	to := n.CmdTimeout
	if to <= 0 {
		to = 10 * time.Second
	}
	return n.runFor(ctx, to, name, args...)
}

// runFor 和 run 一样,只是单条命令的超时由调用方定(DHCP 取址要等服务器应答,比 ip 命令久)。
func (n *VTermNet) runFor(ctx context.Context, to time.Duration, name string, args ...string) (RunResult, error) {
	if n.Run == nil {
		return RunResult{}, errors.New("没有可用的命令运行器")
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	return n.Run(ctx, name, args...)
}

// ip 运行 `ip <args>`,退出码非 0 当作错误,错误里带上命令的标准错误。
func (n *VTermNet) ip(ctx context.Context, args ...string) (RunResult, error) {
	r, err := n.run(ctx, "ip", args...)
	if err != nil {
		return r, fmt.Errorf("运行 ip %s 失败:%w", strings.Join(args, " "), err)
	}
	if r.Code != 0 {
		return r, fmt.Errorf("ip %s 失败(退出码 %d):%s", strings.Join(args, " "), r.Code, strings.TrimSpace(r.Stderr))
	}
	return r, nil
}

func (n *VTermNet) checkNames() error {
	ns, host, peer := n.names()
	for _, s := range []string{ns, host, peer} {
		if !vtermNameRe.MatchString(s) {
			return fmt.Errorf("虚拟终端的名字 %q 不合法(只允许字母、数字、_ . -,最长 15 个字符,不能以符号开头)", s)
		}
	}
	if host == peer {
		return errors.New("虚拟终端两端的接口名不能相同")
	}
	return nil
}

// netnsExists:`ip netns list` 的每行第一个词是命名空间名。命令失败就报错(不猜)。
func (n *VTermNet) netnsExists(ctx context.Context, ns string) (bool, error) {
	r, err := n.ip(ctx, "netns", "list")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(r.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == ns {
			return true, nil
		}
	}
	return false, nil
}

// notFoundOutput:iproute2 说「这块设备不存在」的几种说法。命中就算「没有」,其余失败不猜。
func notFoundOutput(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "does not exist") || strings.Contains(low, "cannot find device") || strings.Contains(low, "can't find device")
}

// linkExists:`ip link show dev <名>` 退出码 0 = 在;非 0 且报错是「找不到这块网卡」= 不在;其它失败报错(不猜)。
func (n *VTermNet) linkExists(ctx context.Context, dev string) (bool, error) {
	r, err := n.run(ctx, "ip", "link", "show", "dev", dev)
	if err != nil {
		return false, fmt.Errorf("运行 ip link show dev %s 失败:%w", dev, err)
	}
	if r.Code == 0 {
		return true, nil
	}
	if notFoundOutput(r.Stderr) {
		return false, nil
	}
	return false, fmt.Errorf("ip link show dev %s 失败(退出码 %d):%s", dev, r.Code, strings.TrimSpace(r.Stderr))
}

// Ensure 保证有一个可用的虚拟终端并返回它:本进程已经建好且还在就沿用(Reused=true);
// 否则先按固定名字拆掉遗留的,再重新建。lanDevice 必须是网桥(veth 要接上去)。
func (n *VTermNet) Ensure(ctx context.Context, lanDevice string) (VirtualTerminal, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.checkNames(); err != nil {
		return VirtualTerminal{}, err
	}
	if !vtermNameRe.MatchString(lanDevice) {
		return VirtualTerminal{}, fmt.Errorf("LAN 口名字 %q 不合法", lanDevice)
	}
	ns, host, peer := n.names()

	// 沿用:本进程建的、LAN 口没变、两端都还在。
	if n.cur != nil && n.cur.LANDevice == lanDevice {
		okNS, e1 := n.netnsExists(ctx, ns)
		okLink, e2 := n.linkExists(ctx, host)
		if e1 == nil && e2 == nil && okNS && okLink {
			t := *n.cur
			t.Reused = true
			return t, nil
		}
	}
	if n.cur != nil {
		n.cur = nil
	}
	n.lease = nil

	// 不确定就不动:LAN 口不是网桥就不拆也不建(veth 接不上去)。
	if !n.isBridge(lanDevice) {
		return VirtualTerminal{}, fmt.Errorf("LAN 口 %s 不是网桥,虚拟终端接不上去", lanDevice)
	}
	// 先拆后建:不管上次留下的是什么(进程崩了、被杀了、空闲没拆成),先按固定名字拆干净。
	// 这几个名字是本程序专用的,不判断「是不是自己建的」(上游 526 同样直接按名字拆)。
	if err := n.teardownNames(ctx, ns, host); err != nil {
		return VirtualTerminal{}, fmt.Errorf("拆除遗留的虚拟终端失败,没有新建:%w", err)
	}

	steps := [][]string{
		{"netns", "add", ns},
		{"link", "add", host, "type", "veth", "peer", "name", peer},
		{"link", "set", peer, "netns", ns},
		{"link", "set", host, "master", lanDevice},
		{"link", "set", host, "up"},
		{"-n", ns, "link", "set", "lo", "up"},
		// 固定 MAC(上游同样在建的过程中 set address):不设就是内核随机生成,
		// 每次重建都换一个,dnsmasq 会当成新设备再发一个租约。
		{"-n", ns, "link", "set", peer, "address", VTermMAC},
		{"-n", ns, "link", "set", peer, "up"},
	}
	for _, s := range steps {
		if _, err := n.ip(ctx, s...); err != nil {
			return VirtualTerminal{}, n.rollbackLocked(ctx, err)
		}
	}
	t := VirtualTerminal{Namespace: ns, HostIf: host, PeerIf: peer, LANDevice: lanDevice, MAC: VTermMAC}
	n.cur = &t
	n.lease = nil
	return t, nil
}

// rollbackLocked:建到一半失败,按固定名字拆掉已建的部分。返回的错误带着原因;拆不干净会一并说明。
func (n *VTermNet) rollbackLocked(ctx context.Context, cause error) error {
	// 外面的 ctx 可能已经被取消,回滚不能因此放弃:另起一个有时限的。
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	ns, host, _ := n.names()
	if err := n.teardownNames(rctx, ns, host); err != nil {
		return fmt.Errorf("%w;回滚也没拆干净:%v", cause, err)
	}
	return cause
}

// Teardown 拆掉虚拟终端(空闲到点、或建之前先拆)。可重复执行;没有遗留什么也不做。
func (n *VTermNet) Teardown(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cur = nil
	n.lease = nil
	if err := n.checkNames(); err != nil {
		return err
	}
	ns, host, _ := n.names()
	return n.teardownNames(ctx, ns, host)
}

// Sweep 给进程启动时用:按固定名字清掉上一个进程留下的虚拟终端(命名空间、veth、取址回调脚本)。
// 没有落盘记账,也不判断是谁建的 —— 这几个名字是本程序专用的(上游 526 同样按名字清)。
// 返回是否真的拆了东西。
func (n *VTermNet) Sweep(ctx context.Context) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.checkNames(); err != nil {
		return false, err
	}
	ns, host, _ := n.names()
	okNS, err := n.netnsExists(ctx, ns)
	if err != nil {
		return false, err
	}
	okLink, err := n.linkExists(ctx, host)
	if err != nil {
		return false, err
	}
	if !okNS && !okLink {
		return false, nil
	}
	n.cur = nil
	n.lease = nil
	if err := n.teardownNames(ctx, ns, host); err != nil {
		return false, err
	}
	return true, nil
}

// teardownNames 按反序拆掉「命名空间 + 接网桥的一头」:先杀命名空间里的进程(后面的步骤会在里面跑
// DHCP 客户端和探测,命名空间删了进程也会留着),再删 veth(里头那头跟着一起没),最后删命名空间,
// 并把取址回调脚本删掉。拆是幂等的:不存在就算已经拆了。
func (n *VTermNet) teardownNames(ctx context.Context, ns, host string) error {
	if ok, err := n.netnsExists(ctx, ns); err != nil {
		return err
	} else if ok {
		if err := n.killNamespaceProcs(ctx, ns); err != nil {
			return err
		}
	}
	if ok, err := n.linkExists(ctx, host); err != nil {
		return err
	} else if ok {
		if _, err := n.ip(ctx, "link", "del", "dev", host); err != nil {
			return err
		}
	}
	if ok, err := n.netnsExists(ctx, ns); err != nil {
		return err
	} else if ok {
		if _, err := n.ip(ctx, "netns", "del", ns); err != nil {
			return err
		}
	}
	n.removeScript()
	return nil
}

// removeScript 删掉取址回调脚本(<ScriptDir>/openbox-probe-dhcp.sh,默认 /tmp 下)。
// 脚本和虚拟终端同生命周期:取址时写,拆虚拟终端时删(上游 526 真机上也是这样)。
func (n *VTermNet) removeScript() {
	dir := n.ScriptDir
	if dir == "" {
		dir = os.TempDir()
	}
	_ = n.remove(path.Join(dir, vtermScriptName))
}

func (n *VTermNet) nsPids(ctx context.Context, ns string) ([]int, error) {
	r, err := n.ip(ctx, "netns", "pids", ns)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, f := range strings.Fields(r.Stdout) {
		p, err := strconv.Atoi(f)
		if err == nil && p > 1 {
			out = append(out, p)
		}
	}
	return out, nil
}

// killNamespaceProcs:先 SIGTERM,最多等 2 秒,还有就 SIGKILL。只动 `ip netns pids <我们的命名空间>` 列出的进程。
func (n *VTermNet) killNamespaceProcs(ctx context.Context, ns string) error {
	pids, err := n.nsPids(ctx, ns)
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return nil
	}
	self := os.Getpid()
	send := func(list []int, sig syscall.Signal) {
		for _, p := range list {
			if p == self {
				continue
			}
			_ = n.kill(p, sig)
		}
	}
	send(pids, syscall.SIGTERM)
	for i := 0; i < 8; i++ {
		n.sleep(250 * time.Millisecond)
		pids, err = n.nsPids(ctx, ns)
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return nil
		}
	}
	send(pids, syscall.SIGKILL)
	n.sleep(250 * time.Millisecond)
	pids, err = n.nsPids(ctx, ns)
	if err != nil {
		return err
	}
	if len(pids) > 0 {
		return fmt.Errorf("命名空间 %s 里还有杀不掉的进程:%v", ns, pids)
	}
	return nil
}

// CurrentMAC 返回当前虚拟终端(命名空间里的对端网卡)的 MAC,小写。
// 没有虚拟终端、ip 不可用、读不到时返回空串 —— 调用方据此决定要不要排除。
// 只读,不建也不拆任何东西:进程刚起、命名空间还没建时它就该回空串。
func (n *VTermNet) CurrentMAC(ctx context.Context) string {
	ns, _, peer := n.names()
	r, err := n.run(ctx, "ip", "-n", ns, "-o", "link", "show", "dev", peer)
	if err != nil || r.Code != 0 {
		return ""
	}
	m := macRe.FindStringSubmatch(strings.ToLower(r.Stdout))
	if m == nil {
		return ""
	}
	return m[1]
}
