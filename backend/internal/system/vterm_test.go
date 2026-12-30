package system

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeIP 在内存里模拟 ip 命令用到的那几个子命令:命名空间、veth(成对)、网桥从属、命名空间里的进程。
type fakeIP struct {
	mu      sync.Mutex
	netns   map[string]bool
	links   map[string]*fakeLink // 主命名空间的网卡
	nsLinks map[string]map[string]*fakeLink
	pids    map[string][]int
	calls   []string
	// fail 返回非空就让这条命令以这个退出码和错误输出失败
	fail func(args string) (code int, stderr string)
}

type fakeLink struct {
	peer   string
	master string
	up     bool
	ns     string
}

func newFakeIP() *fakeIP {
	return &fakeIP{
		netns:   map[string]bool{},
		links:   map[string]*fakeLink{"br-lan": {}},
		nsLinks: map[string]map[string]*fakeLink{},
		pids:    map[string][]int{},
	}
}

func (f *fakeIP) run(_ context.Context, name string, args ...string) (RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "ip" {
		return RunResult{}, fmt.Errorf("不该运行 %s", name)
	}
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.fail != nil {
		if code, se := f.fail(line); code != 0 {
			return RunResult{Code: code, Stderr: se}, nil
		}
	}
	bad := func(msg string) (RunResult, error) { return RunResult{Code: 1, Stderr: msg}, nil }
	ok := func(out string) (RunResult, error) { return RunResult{Stdout: out}, nil }

	switch {
	case line == "netns list":
		var names []string
		for n := range f.netns {
			names = append(names, n+" (id: 0)")
		}
		sort.Strings(names)
		return ok(strings.Join(names, "\n"))
	case len(args) == 3 && args[0] == "netns" && args[1] == "add":
		if f.netns[args[2]] {
			return bad("RTNETLINK answers: File exists")
		}
		f.netns[args[2]] = true
		f.nsLinks[args[2]] = map[string]*fakeLink{}
		return ok("")
	case len(args) == 3 && args[0] == "netns" && args[1] == "del":
		if !f.netns[args[2]] {
			return bad("Cannot remove namespace file: No such file or directory")
		}
		delete(f.netns, args[2])
		delete(f.nsLinks, args[2])
		return ok("")
	case len(args) == 3 && args[0] == "netns" && args[1] == "pids":
		var out []string
		for _, p := range f.pids[args[2]] {
			out = append(out, strconv.Itoa(p))
		}
		return ok(strings.Join(out, "\n"))
	case len(args) == 4 && args[0] == "link" && args[1] == "show" && args[2] == "dev":
		if _, in := f.links[args[3]]; in {
			return ok(args[3] + ": <BROADCAST,MULTICAST>")
		}
		return bad(`Device "` + args[3] + `" does not exist.`)
	case len(args) == 8 && args[0] == "link" && args[1] == "add" && args[3] == "type" && args[4] == "veth" && args[5] == "peer" && args[6] == "name":
		h, p := args[2], args[7]
		if _, in := f.links[h]; in {
			return bad("RTNETLINK answers: File exists")
		}
		if _, in := f.links[p]; in {
			return bad("RTNETLINK answers: File exists")
		}
		f.links[h] = &fakeLink{peer: p}
		f.links[p] = &fakeLink{peer: h}
		return ok("")
	case len(args) == 5 && args[0] == "link" && args[1] == "set" && args[3] == "netns":
		l, in := f.links[args[2]]
		if !in || !f.netns[args[4]] {
			return bad("Cannot find device")
		}
		delete(f.links, args[2])
		l.ns = args[4]
		f.nsLinks[args[4]][args[2]] = l
		return ok("")
	case len(args) == 5 && args[0] == "link" && args[1] == "set" && args[3] == "master":
		l, in := f.links[args[2]]
		if !in {
			return bad("Cannot find device")
		}
		if _, in := f.links[args[4]]; !in {
			return bad("Cannot find master")
		}
		l.master = args[4]
		return ok("")
	case len(args) == 4 && args[0] == "link" && args[1] == "set" && args[3] == "up":
		l, in := f.links[args[2]]
		if !in {
			return bad("Cannot find device")
		}
		l.up = true
		return ok("")
	case len(args) == 6 && args[0] == "-n" && args[2] == "link" && args[3] == "set" && args[5] == "up":
		l, in := f.nsLinks[args[1]][args[4]]
		if args[4] == "lo" {
			return ok("")
		}
		if !in {
			return bad("Cannot find device")
		}
		l.up = true
		return ok("")
	case len(args) == 7 && args[0] == "-n" && args[2] == "link" && args[3] == "set" && args[5] == "address":
		// 固定 MAC(上游在建的过程中 set address)。fake 不存 MAC,只要设备在就算成功;
		// 读回由下面的 show 固定返回,测试不依赖具体值。
		if _, in := f.nsLinks[args[1]][args[4]]; !in {
			return bad("Cannot find device")
		}
		return ok("")
	case len(args) == 7 && args[0] == "-n" && args[2] == "-o" && args[3] == "link" && args[4] == "show" && args[5] == "dev":
		if _, in := f.nsLinks[args[1]][args[6]]; !in {
			return bad("Cannot find device")
		}
		return ok("5: " + args[6] + "@if4: <BROADCAST,MULTICAST,UP> mtu 1500 qdisc noqueue state UP mode DEFAULT group default qlen 1000\\    link/ether " + VTermMAC + " brd ff:ff:ff:ff:ff:ff link-netnsid 0")
	case len(args) == 5 && args[0] == "-d" && args[1] == "link" && args[2] == "show" && args[3] == "dev":
		l, in := f.links[args[4]]
		if !in {
			return bad(`Device "` + args[4] + `" does not exist.`)
		}
		if l.peer != "" {
			return ok(args[4] + ": <BROADCAST,MULTICAST,UP> mtu 1500\n    link/ether " + VTermMAC + "\n    veth")
		}
		return ok(args[4] + ": <BROADCAST,MULTICAST,UP> mtu 1500\n    link/ether " + VTermMAC + "")
	case len(args) == 4 && args[0] == "link" && args[1] == "del" && args[2] == "dev":
		l, in := f.links[args[3]]
		if !in {
			return bad(`Cannot find device "` + args[3] + `"`)
		}
		delete(f.links, args[3])
		if l.peer != "" {
			delete(f.links, l.peer)
			for _, m := range f.nsLinks {
				delete(m, l.peer)
			}
		}
		return ok("")
	}
	return bad("fakeIP 不认识的命令:" + line)
}

func (f *fakeIP) mutating() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "netns add") || strings.HasPrefix(c, "netns del") || strings.HasPrefix(c, "link add") ||
			strings.HasPrefix(c, "link set") || strings.HasPrefix(c, "link del") || (strings.HasPrefix(c, "-n") && strings.Contains(c, "link set")) {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeIP) clean() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.netns) != 0 {
		return false
	}
	for n := range f.links {
		if n != "br-lan" {
			return false
		}
	}
	return true
}

func newVTerm(t *testing.T) (*VTermNet, *fakeIP) {
	t.Helper()
	f := newFakeIP()
	return &VTermNet{
		Run:       f.run,
		IsBridge:  func(d string) bool { return d == "br-lan" },
		Sleep:     func(time.Duration) {},
		Kill:      func(int, syscall.Signal) error { return nil },
		ScriptDir: t.TempDir(),
	}, f
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestVTermEnsureAndTeardown(t *testing.T) {
	n, f := newVTerm(t)
	ctx := context.Background()
	v, err := n.Ensure(ctx, "br-lan")
	if err != nil {
		t.Fatal(err)
	}
	if v.Namespace != "openbox-probe" || v.HostIf != "obprobe0" || v.PeerIf != "obprobe1" || v.LANDevice != "br-lan" {
		t.Fatalf("名字不对:%+v", v)
	}
	if v.MAC != VTermMAC || v.Reused {
		t.Fatalf("MAC / Reused 不对:%+v", v)
	}
	if !f.netns["openbox-probe"] || f.links["obprobe0"] == nil || f.links["obprobe0"].master != "br-lan" || !f.links["obprobe0"].up {
		t.Fatalf("没建好:netns=%v host=%+v", f.netns, f.links["obprobe0"])
	}
	if l := f.nsLinks["openbox-probe"]["obprobe1"]; l == nil || !l.up {
		t.Fatalf("命名空间里的一头没起来:%+v", l)
	}

	// 再要一次:沿用,不再动系统。
	before := len(f.mutating())
	v2, err := n.Ensure(ctx, "br-lan")
	if err != nil || !v2.Reused || v2.MAC != v.MAC {
		t.Fatalf("应该沿用:%+v %v", v2, err)
	}
	if len(f.mutating()) != before {
		t.Fatalf("沿用时不该改系统:%v", f.mutating()[before:])
	}

	// 取址回调脚本跟着虚拟终端走:拆的时候一起删(没有落盘记账,也不留文件)。
	script := filepath.Join(n.ScriptDir, vtermScriptName)
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.clean() {
		t.Fatalf("没拆干净:netns=%v links=%v", f.netns, f.links)
	}
	if exists(script) {
		t.Fatal("拆掉后取址回调脚本应一起删")
	}
	if err := n.Teardown(ctx); err != nil { // 幂等
		t.Fatalf("重复拆应该没事:%v", err)
	}
}

func TestVTermEnsureRebuildsWhenGone(t *testing.T) {
	n, f := newVTerm(t)
	ctx := context.Background()
	if _, err := n.Ensure(ctx, "br-lan"); err != nil {
		t.Fatal(err)
	}
	// 有人(比如重启了网络)把命名空间弄没了:不能说「沿用」。
	f.mu.Lock()
	delete(f.netns, "openbox-probe")
	f.mu.Unlock()
	v, err := n.Ensure(ctx, "br-lan")
	if err != nil {
		t.Fatal(err)
	}
	if v.Reused {
		t.Fatal("命名空间没了还说沿用")
	}
	if !f.netns["openbox-probe"] {
		t.Fatal("没有重建")
	}
}

func TestVTermLANDeviceChangeRebuilds(t *testing.T) {
	n, f := newVTerm(t)
	f.links["br-guest"] = &fakeLink{}
	n.IsBridge = func(d string) bool { return d == "br-lan" || d == "br-guest" }
	ctx := context.Background()
	if _, err := n.Ensure(ctx, "br-lan"); err != nil {
		t.Fatal(err)
	}
	v, err := n.Ensure(ctx, "br-guest")
	if err != nil || v.Reused || f.links["obprobe0"].master != "br-guest" {
		t.Fatalf("换 LAN 口应该重建:%+v %v", v, err)
	}
}

func TestVTermRefusesNonBridge(t *testing.T) {
	n, f := newVTerm(t)
	f.links["eth1"] = &fakeLink{}
	_, err := n.Ensure(context.Background(), "eth1")
	if err == nil || !strings.Contains(err.Error(), "不是网桥") {
		t.Fatalf("err=%v", err)
	}
	if len(f.mutating()) != 0 {
		t.Fatalf("不该动任何东西:%v", f.mutating())
	}
}

// 先拆后建:名字是本程序专用的固定名字(没有落盘记账,不判断是不是自己建的),
// 上次留下的命名空间 / veth / 取址脚本一律先按名字拆干净再建(上游 526 真机行为)。
func TestVTermReplacesLeftovers(t *testing.T) {
	ctx := context.Background()
	t.Run("上次留下的命名空间和 veth", func(t *testing.T) {
		n, f := newVTerm(t)
		f.netns["openbox-probe"] = true
		f.nsLinks["openbox-probe"] = map[string]*fakeLink{"obprobe1": {peer: "obprobe0", up: true}}
		f.links["obprobe0"] = &fakeLink{peer: "obprobe1", master: "br-lan", up: true}
		script := filepath.Join(n.ScriptDir, vtermScriptName)
		if err := os.WriteFile(script, []byte("old"), 0o700); err != nil {
			t.Fatal(err)
		}

		v, err := n.Ensure(ctx, "br-lan")
		if err != nil {
			t.Fatalf("应先拆掉残留再建:%v", err)
		}
		if v.Reused || v.MAC != VTermMAC || !f.netns["openbox-probe"] || f.links["obprobe0"] == nil {
			t.Fatalf("没重建:%+v netns=%v host=%+v", v, f.netns, f.links["obprobe0"])
		}
		mut := strings.Join(f.mutating(), "\n")
		if !strings.Contains(mut, "link del dev obprobe0") || !strings.Contains(mut, "netns del openbox-probe") {
			t.Fatalf("没有先拆残留:%v", mut)
		}
		if exists(script) {
			t.Fatal("上次留下的取址回调脚本也该删")
		}
	})
	t.Run("只剩 veth", func(t *testing.T) {
		n, f := newVTerm(t)
		f.links["obprobe0"] = &fakeLink{peer: "obprobe1", up: true}
		if _, err := n.Ensure(ctx, "br-lan"); err != nil {
			t.Fatalf("应该拆掉残留再建:%v", err)
		}
		if !f.netns["openbox-probe"] || f.links["obprobe0"] == nil || f.links["obprobe0"].master != "br-lan" {
			t.Fatalf("没重建:%v %+v", f.netns, f.links["obprobe0"])
		}
	})
}

// 每一步失败都要把已建的拆干净,并把原因带回去。
func TestVTermRollbackOnEveryStep(t *testing.T) {
	steps := []string{
		"netns add openbox-probe",
		"link add obprobe0 type veth peer name obprobe1",
		"link set obprobe1 netns openbox-probe",
		"link set obprobe0 master br-lan",
		"link set obprobe0 up",
		"-n openbox-probe link set lo up",
		"-n openbox-probe link set obprobe1 address " + VTermMAC,
		"-n openbox-probe link set obprobe1 up",
	}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			n, f := newVTerm(t)
			f.fail = func(a string) (int, string) {
				if a == step {
					return 2, "boom"
				}
				return 0, ""
			}
			_, err := n.Ensure(context.Background(), "br-lan")
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("应带着原因失败:%v", err)
			}
			if !f.clean() {
				t.Fatalf("回滚后应该干净:netns=%v links=%v", f.netns, f.links)
			}
		})
	}
}

// 回滚自己也拆不干净时,错误里要说明;故障消失后 Sweep(按名字清)能收拾干净。
func TestVTermRollbackFailureIsReported(t *testing.T) {
	n, f := newVTerm(t)
	f.fail = func(a string) (int, string) {
		if a == "link set obprobe0 up" {
			return 2, "boom"
		}
		if a == "link del dev obprobe0" {
			return 3, "busy"
		}
		return 0, ""
	}
	_, err := n.Ensure(context.Background(), "br-lan")
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "没拆干净") {
		t.Fatalf("err=%v", err)
	}
	// 故障消失后,按名字清能拆干净。
	f.fail = nil
	did, err := n.Sweep(context.Background())
	if err != nil || !did || !f.clean() {
		t.Fatalf("did=%v err=%v clean=%v", did, err, f.clean())
	}
}

func TestVTermRollbackSurvivesCancelledContext(t *testing.T) {
	n, f := newVTerm(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.fail = func(a string) (int, string) {
		if a == "link set obprobe0 up" {
			cancel() // 请求被取消了
			return 2, "boom"
		}
		return 0, ""
	}
	// 假 runner 不看 ctx,但回滚必须换一个没被取消的 ctx。
	var seenCancelled bool
	inner := n.Run
	n.Run = func(c context.Context, name string, args ...string) (RunResult, error) {
		if c.Err() != nil && strings.Join(args, " ") != "link set obprobe0 up" {
			seenCancelled = true
		}
		return inner(c, name, args...)
	}
	_, _ = n.Ensure(ctx, "br-lan")
	if seenCancelled {
		t.Fatal("回滚用了已取消的 ctx")
	}
	if !f.clean() {
		t.Fatal("取消后回滚应该照样拆干净")
	}
}

// Sweep:进程启动时按固定名字清掉上一个进程留下的虚拟终端(没有落盘记账,内存里什么都没有)。
func TestVTermSweep(t *testing.T) {
	ctx := context.Background()
	t.Run("没有残留:只查不动", func(t *testing.T) {
		n, f := newVTerm(t)
		did, err := n.Sweep(ctx)
		if err != nil || did || len(f.mutating()) != 0 {
			t.Fatalf("did=%v err=%v mutating=%v", did, err, f.mutating())
		}
	})
	t.Run("上次进程留下的被按名字拆掉", func(t *testing.T) {
		n, f := newVTerm(t)
		if _, err := n.Ensure(ctx, "br-lan"); err != nil {
			t.Fatal(err)
		}
		// 模拟进程重启:新的管理器,内存里什么都没有(旧进程也没在退出时拆)。
		n2 := &VTermNet{Run: f.run, IsBridge: n.IsBridge, Sleep: n.Sleep, Kill: n.Kill, ScriptDir: n.ScriptDir}
		did, err := n2.Sweep(ctx)
		if err != nil || !did || !f.clean() {
			t.Fatalf("did=%v err=%v clean=%v", did, err, f.clean())
		}
		// 再扫一次:没东西了。
		did, err = n2.Sweep(ctx)
		if err != nil || did {
			t.Fatalf("did=%v err=%v", did, err)
		}
	})
	t.Run("只剩 veth 也清", func(t *testing.T) {
		n, f := newVTerm(t)
		f.links["obprobe0"] = &fakeLink{peer: "obprobe1", up: true}
		did, err := n.Sweep(ctx)
		if err != nil || !did || f.links["obprobe0"] != nil {
			t.Fatalf("did=%v err=%v links=%v", did, err, f.links)
		}
	})
}

func TestVTermUnknownLinkErrorIsNotTreatedAsAbsent(t *testing.T) {
	n, f := newVTerm(t)
	if _, err := n.Ensure(context.Background(), "br-lan"); err != nil {
		t.Fatal(err)
	}
	f.fail = func(a string) (int, string) {
		if a == "link show dev obprobe0" {
			return 1, "RTNETLINK answers: Operation not permitted"
		}
		return 0, ""
	}
	if err := n.Teardown(context.Background()); err == nil {
		t.Fatal("查不清网卡在不在,不能当不在")
	}
	if f.links["obprobe0"] == nil {
		t.Fatal("不确定就不动")
	}
}

func TestVTermKillsNamespaceProcesses(t *testing.T) {
	t.Run("TERM 后退出", func(t *testing.T) {
		n, f := newVTerm(t)
		if _, err := n.Ensure(context.Background(), "br-lan"); err != nil {
			t.Fatal(err)
		}
		f.pids["openbox-probe"] = []int{4242}
		var sigs []string
		n.Kill = func(pid int, s syscall.Signal) error {
			sigs = append(sigs, fmt.Sprintf("%d:%d", pid, s))
			f.mu.Lock()
			f.pids["openbox-probe"] = nil
			f.mu.Unlock()
			return nil
		}
		if err := n.Teardown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(sigs) != 1 || sigs[0] != fmt.Sprintf("4242:%d", syscall.SIGTERM) {
			t.Fatalf("sigs=%v", sigs)
		}
	})
	t.Run("不听话就 KILL", func(t *testing.T) {
		n, f := newVTerm(t)
		if _, err := n.Ensure(context.Background(), "br-lan"); err != nil {
			t.Fatal(err)
		}
		f.pids["openbox-probe"] = []int{4242}
		var sigs []syscall.Signal
		n.Kill = func(pid int, s syscall.Signal) error {
			sigs = append(sigs, s)
			if s == syscall.SIGKILL {
				f.mu.Lock()
				f.pids["openbox-probe"] = nil
				f.mu.Unlock()
			}
			return nil
		}
		if err := n.Teardown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(sigs) != 2 || sigs[0] != syscall.SIGTERM || sigs[1] != syscall.SIGKILL {
			t.Fatalf("sigs=%v", sigs)
		}
	})
	t.Run("杀不掉就报错", func(t *testing.T) {
		n, f := newVTerm(t)
		if _, err := n.Ensure(context.Background(), "br-lan"); err != nil {
			t.Fatal(err)
		}
		f.pids["openbox-probe"] = []int{4242}
		err := n.Teardown(context.Background())
		if err == nil || !strings.Contains(err.Error(), "杀不掉") {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("不杀自己", func(t *testing.T) {
		n, f := newVTerm(t)
		if _, err := n.Ensure(context.Background(), "br-lan"); err != nil {
			t.Fatal(err)
		}
		f.pids["openbox-probe"] = []int{os.Getpid()}
		n.Kill = func(pid int, s syscall.Signal) error {
			t.Fatalf("不该给自己发信号:%d", pid)
			return nil
		}
		_ = n.Teardown(context.Background()) // 自己一直在列表里,最终会报杀不掉,这里只关心没杀自己
	})
}

func TestVTermRejectsBadNames(t *testing.T) {
	for _, bad := range []string{"", "-x", "a b", "a/b", "this-name-is-too-long", "a;b"} {
		n, _ := newVTerm(t)
		if _, err := n.Ensure(context.Background(), bad); err == nil {
			t.Fatalf("LAN 口名 %q 应被拒绝", bad)
		}
	}
	n, f := newVTerm(t)
	n.Namespace = "bad name"
	if _, err := n.Ensure(context.Background(), "br-lan"); err == nil || len(f.calls) != 0 {
		t.Fatalf("命名空间名不合法应在运行任何命令之前拒绝:%v %v", err, f.calls)
	}
	n2, f2 := newVTerm(t)
	n2.HostIf, n2.PeerIf = "same", "same"
	if _, err := n2.Ensure(context.Background(), "br-lan"); err == nil || len(f2.calls) != 0 {
		t.Fatalf("两端同名应拒绝:%v", err)
	}
}

func TestVTermNoRunner(t *testing.T) {
	n := &VTermNet{IsBridge: func(string) bool { return true }}
	if _, err := n.Ensure(context.Background(), "br-lan"); err == nil {
		t.Fatal("没有命令运行器应报错")
	}
	if _, err := n.Sweep(context.Background()); err == nil {
		t.Fatal("没有命令运行器 Sweep 也应报错")
	}
}

// ---- 真实命名空间的集成测试:要 root、iproute2、允许建命名空间 / veth / 网桥,缺一样就跳过。

func realIPReady(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("需要 Linux 且 root")
	}
	if _, err := exec.LookPath("ip"); err != nil {
		t.Skip("没有 ip 命令")
	}
	if out, err := exec.Command("ip", "netns", "list").CombinedOutput(); err != nil {
		t.Skipf("ip netns 不可用:%v %s", err, out)
	}
	if out, err := exec.Command("ip", "link", "add", "obtprobe", "type", "bridge").CombinedOutput(); err != nil {
		t.Skipf("不允许建网桥:%v %s", err, out)
	}
	_ = exec.Command("ip", "link", "del", "obtprobe").Run()
}

func TestVTermRealNamespace(t *testing.T) {
	realIPReady(t)
	br := "obtbr-t"
	if out, err := exec.Command("ip", "link", "add", br, "type", "bridge").CombinedOutput(); err != nil {
		t.Skipf("建网桥失败:%v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", br).Run() })
	_ = exec.Command("ip", "link", "set", br, "up").Run()

	newNet := func() *VTermNet {
		return &VTermNet{Run: ExecRunner, Namespace: "obtt-ns", HostIf: "obtt-h", PeerIf: "obtt-p"}
	}
	n := newNet()
	t.Cleanup(func() { _, _ = newNet().Sweep(context.Background()) })
	ctx := context.Background()

	v, err := n.Ensure(ctx, br)
	if err != nil {
		t.Fatal(err)
	}
	if !macRe.MatchString("link/ether " + v.MAC) {
		t.Fatalf("MAC 不对:%q", v.MAC)
	}
	// 外面看:命名空间在、接网桥的一头在且从属于网桥。
	if out, _ := exec.Command("ip", "netns", "list").CombinedOutput(); !strings.Contains(string(out), "obtt-ns") {
		t.Fatalf("命名空间没建出来:%s", out)
	}
	out, err := exec.Command("ip", "-o", "link", "show", "dev", "obtt-h").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "master "+br) {
		t.Fatalf("接网桥的一头不对:%v %s", err, out)
	}
	// 命名空间里:对端在、已起来、MAC 与返回的一致。
	out, err = exec.Command("ip", "-n", "obtt-ns", "-o", "link", "show", "dev", "obtt-p").CombinedOutput()
	if err != nil || !strings.Contains(strings.ToLower(string(out)), v.MAC) {
		t.Fatalf("命名空间里的一头不对:%v %s", err, out)
	}

	// 模拟进程异常退出(没有退出钩子):新管理器 Sweep 按名字能拆干净。
	did, err := newNet().Sweep(ctx)
	if err != nil || !did {
		t.Fatalf("did=%v err=%v", did, err)
	}
	if out, _ := exec.Command("ip", "netns", "list").CombinedOutput(); strings.Contains(string(out), "obtt-ns") {
		t.Fatalf("命名空间还在:%s", out)
	}
	if err := exec.Command("ip", "link", "show", "dev", "obtt-h").Run(); err == nil {
		t.Fatal("接网桥的一头还在")
	}
	if err := exec.Command("ip", "link", "show", "dev", br).Run(); err != nil {
		t.Fatalf("不该动用户的网桥:%v", err)
	}

	// 再建一次、再正常拆一次。
	if _, err := newNet().Ensure(ctx, br); err != nil {
		t.Fatal(err)
	}
	m := newNet()
	if _, err := m.Ensure(ctx, br); err != nil {
		// 新管理器没有「本进程建的」记忆,会先拆遗留再重建。
		t.Fatal(err)
	}
	if err := m.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestVTermRealRefusesNonBridge(t *testing.T) {
	realIPReady(t)
	// 用一对 veth 里的一头当「不是网桥的网卡」。
	if out, err := exec.Command("ip", "link", "add", "obtdum-t", "type", "veth", "peer", "name", "obtdum-u").CombinedOutput(); err != nil {
		t.Skipf("不允许建 veth:%v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", "obtdum-t").Run() })
	n := &VTermNet{Run: ExecRunner, Namespace: "obtt-ns2", HostIf: "obtt-h2", PeerIf: "obtt-p2"}
	_, err := n.Ensure(context.Background(), "obtdum-t")
	if err == nil || !strings.Contains(err.Error(), "不是网桥") {
		t.Fatalf("err=%v", err)
	}
	if out, _ := exec.Command("ip", "netns", "list").CombinedOutput(); strings.Contains(string(out), "obtt-ns2") {
		t.Fatal("拒绝后不该留下命名空间")
	}
}

// CurrentMAC:建好虚拟终端后能读到它的 MAC(小写);没建时回空串。
// sysres 用它把「路由测试 / 终端测试临时建的那台假终端」从活跃终端里排掉。
func TestVTermCurrentMAC(t *testing.T) {
	n, _ := newVTerm(t)
	ctx := context.Background()

	// 还没建:回空串,不报错
	if mac := n.CurrentMAC(ctx); mac != "" {
		t.Fatalf("没有虚拟终端时应回空串,实际 %q", mac)
	}

	v, err := n.Ensure(ctx, "br-lan")
	if err != nil {
		t.Fatal(err)
	}
	got := n.CurrentMAC(ctx)
	if got == "" {
		t.Fatal("建好之后应能读到 MAC")
	}
	if got != strings.ToLower(v.MAC) {
		t.Fatalf("读到的 MAC 应是命名空间里那张网卡的:%q,想要 %q", got, strings.ToLower(v.MAC))
	}

	// 拆掉之后又回空串
	if err := n.Teardown(ctx); err != nil {
		t.Fatal(err)
	}
	if mac := n.CurrentMAC(ctx); mac != "" {
		t.Fatalf("拆掉之后应回空串,实际 %q", mac)
	}
}
