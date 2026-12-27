package system

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// 装了、status 说在跑 → 报冲突;装了没跑不算;没装的一条命令都不跑。
func TestFindConflictsOpenWrt(t *testing.T) {
	var ran []string
	installed := map[string]bool{
		"/etc/init.d/openclash": true, "/etc/init.d/passwall": true,
		"/etc/init.d/nikki": true, "/etc/init.d/sing-box": true,
	}
	run := func(_ context.Context, name string, args ...string) (RunResult, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "/etc/init.d/openclash" || name == "/etc/init.d/nikki" {
			return RunResult{Stdout: "running"}, nil
		}
		return RunResult{Code: 1}, nil
	}
	d := &ConflictDetector{
		Svc:    &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool { return installed[p] },
	}
	got, err := d.Find(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Conflict{"openclash", "OpenClash", true}) || got[1].ID != "nikki" {
		t.Fatalf("%+v", got)
	}
	// 只问装了的三个,而且只问 status(不动任何东西);没装的 homeproxy 一条命令都不跑。
	// 未在跑的插件按快照兜底,不再额外起 sh -c 读进程表。
	statusCalls := 0
	for _, r := range ran {
		if strings.HasSuffix(r, " status") {
			statusCalls++
		} else {
			t.Errorf("不该跑的命令: %s", r)
		}
	}
	if statusCalls != 3 {
		t.Fatalf("应只查装了的那三个: %v", ran)
	}
}

// 「active with no instances」(崩溃后 procd 放弃重启)不算在跑。
func TestFindConflictsIgnoresNoInstances(t *testing.T) {
	run := func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if name == "/etc/init.d/openclash" {
			return RunResult{Stdout: "running with no instances"}, nil
		}
		return RunResult{Stdout: "running"}, nil
	}
	d := &ConflictDetector{
		Svc:    &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool { return p == "/etc/init.d/openclash" || p == "/etc/init.d/nikki" },
	}
	got, _ := d.Find(context.Background())
	if len(got) != 1 || got[0].ID != "nikki" {
		t.Fatalf("%+v", got)
	}
}

// status 说没跑,但进程快照里有插件的运行目录 → 照样算冲突(PassWall 自己起进程,init.d 认不出)。
func TestFindConflictsFallsBackToProcesses(t *testing.T) {
	run := func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if strings.HasPrefix(name, "/etc/init.d/") {
			return RunResult{Code: 1}, nil
		}
		t.Fatalf("不该起外部命令读进程表: %s", name)
		return RunResult{Code: 1}, nil
	}
	d := &ConflictDetector{
		Svc:    &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool { return p == "/etc/init.d/passwall" || p == "/etc/init.d/openclash" },
	}
	snap := &ProcSnapshot{Entries: []ProcEntry{
		{PID: 100, Base: "procd", Cmdline: "/sbin/procd"},
		{PID: 101, Base: "sing-box", Cmdline: "/tmp/etc/passwall/bin/sing-box -c /tmp/etc/passwall/config.json"},
	}}
	got, _ := d.FindWithSnapshot(context.Background(), snap)
	if len(got) != 1 || got[0].ID != "passwall" {
		t.Fatalf("%+v", got)
	}
}

// 只匹配运行目录,不认脚本目录:插件关着时它的界面脚本也会从 /usr/share/passwall 跑。
func TestFindConflictsIgnoresScriptDir(t *testing.T) {
	run := func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if strings.HasPrefix(name, "/etc/init.d/") {
			return RunResult{Code: 1}, nil
		}
		t.Fatalf("不该起外部命令: %s", name)
		return RunResult{Code: 1}, nil
	}
	d := &ConflictDetector{
		Svc:    &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool { return p == "/etc/init.d/passwall" },
	}
	snap := &ProcSnapshot{Entries: []ProcEntry{
		{PID: 100, Base: "sh", Cmdline: "/bin/sh /usr/share/passwall/app.sh"},
	}}
	if got, _ := d.FindWithSnapshot(context.Background(), snap); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// 一台插件都没装:一条命令都不跑;快照里没有独立代理时结果为空。
func TestFindConflictsNothingInstalled(t *testing.T) {
	ran := 0
	run := func(_ context.Context, _ string, _ ...string) (RunResult, error) {
		ran++
		return RunResult{}, nil
	}
	d := &ConflictDetector{Svc: &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()}, Exists: func(string) bool { return false }}
	if got, err := d.Find(context.Background()); err != nil || len(got) != 0 || ran != 0 {
		t.Fatalf("%+v %v %d", got, err, ran)
	}
}

// Debian / Docker 没有这些 init 脚本:什么都不报。
func TestFindConflictsNonOpenWrt(t *testing.T) {
	ran := 0
	run := func(_ context.Context, _ string, _ ...string) (RunResult, error) { ran++; return RunResult{}, nil }
	d := &ConflictDetector{Svc: &Services{Kind: InitSystemd, Run: run}, Exists: func(string) bool { return true }}
	if got, _ := d.Find(context.Background()); len(got) != 0 || ran != 0 {
		t.Fatalf("%+v %d", got, ran)
	}
}

func TestFindConflictsNilDetector(t *testing.T) {
	for _, d := range []*ConflictDetector{nil, {}, {Svc: &Services{Kind: InitNone}}} {
		if got, err := d.Find(context.Background()); err != nil || len(got) != 0 {
			t.Fatalf("%+v %v", got, err)
		}
	}
}

// 查询被取消:把取消错误带出去,不吞。
func TestFindConflictsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	run := func(context.Context, string, ...string) (RunResult, error) { cancel(); return RunResult{}, ctx.Err() }
	d := &ConflictDetector{Svc: &Services{Kind: InitOpenWrt, Run: run}, Exists: func(string) bool { return true }}
	if _, err := d.Find(ctx); err == nil {
		t.Fatal("取消时应当返回错误")
	}
}

// ---- 与上游 conflicts.test.mjs 逐条对跑的用例 ----

// 清单就是六个已知插件(顺序即返回顺序),每个都按 init 脚本认。
func TestConflictKnownServicesMatchUpstream(t *testing.T) {
	want := []string{"openclash", "nikki", "passwall", "passwall2", "shadowsocksr", "homeproxy"}
	if len(ConflictKnownServices) != len(want) {
		t.Fatalf("清单条数 %d", len(ConflictKnownServices))
	}
	for i, c := range ConflictKnownServices {
		if c.ID != want[i] {
			t.Fatalf("第 %d 条是 %q,上游是 %q", i, c.ID, want[i])
		}
		if !strings.HasPrefix(c.Initd, "/etc/init.d/") {
			t.Fatalf("%s 的 initd = %q", c.ID, c.Initd)
		}
		if c.Process == nil {
			t.Fatalf("%s 没有进程正则", c.ID)
		}
	}
}

// 运行目录才认:关着时插件界面 / 定时任务临时跑的脚本目录(/usr/share/passwall)不算;
// 旧版的 /var/etc 也算;PassWall2 归 PassWall2;Open-Box 自己的 sing-box 不算。
func TestConflictProcessPatternsMatchUpstream(t *testing.T) {
	find := func(id string) *regexp.Regexp {
		for _, c := range ConflictKnownServices {
			if c.ID == id {
				return c.Process
			}
		}
		t.Fatalf("没有 %s", id)
		return nil
	}
	passwall := find("passwall")
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/tmp/etc/passwall/bin/xray", true},
		{"/var/etc/passwall/haproxy.cfg", true},
		{"/usr/share/passwall/subscribe.lua", false},
		{"/tmp/etc/passwall2/bin/xray", false},
	} {
		if got := passwall.MatchString(c.path); got != c.want {
			t.Errorf("passwall 正则对 %q = %v", c.path, got)
		}
	}
	if !find("passwall2").MatchString("/tmp/etc/passwall2/bin/xray") {
		t.Error("passwall2 该认出自己")
	}
	if !find("homeproxy").MatchString("/var/run/homeproxy/sing-box-c.json") {
		t.Error("homeproxy 该认出自己")
	}
	if !find("shadowsocksr").MatchString("/var/etc/ssrplus/tcp-only-ssr-retcp.json") {
		t.Error("shadowsocksr 该认出 ssrplus")
	}
	for _, c := range ConflictKnownServices {
		if c.Process.MatchString("/opt/open-box/bin/sing-box") {
			t.Errorf("%s 把 Open-Box 自己当成冲突了", c.ID)
		}
	}
}

// 装了但 status 说 Syntax(退出码非 0)→ 不算在跑;进程表用调用方同一份快照,不再起 sh 读第二遍(#426)。
func TestFindConflictsProcessTableReadOnce(t *testing.T) {
	shCalls := 0
	run := func(_ context.Context, name string, args ...string) (RunResult, error) {
		if name == "sh" {
			shCalls++
		}
		return RunResult{Code: 1, Stdout: "Syntax: /etc/init.d/passwall [command]"}, nil
	}
	d := &ConflictDetector{
		Svc: &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool {
			return p == "/etc/init.d/passwall" || p == "/etc/init.d/passwall2" || p == "/etc/init.d/openclash"
		},
	}
	snap := &ProcSnapshot{Entries: []ProcEntry{
		{PID: 10, Base: "procd", Cmdline: "/sbin/procd"},
		{PID: 11, Base: "sing-box", Cmdline: "/tmp/etc/passwall/bin/sing-box -c /tmp/etc/passwall/config.json"},
		// Open-Box 自有内核/候选配置校验不算独立代理。
		{PID: 12, Base: "sing-box", Cmdline: "/opt/open-box/bin/sing-box run -c /opt/open-box/etc/config.candidate.json"},
	}}
	got, err := d.FindWithSnapshot(context.Background(), snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "passwall" {
		t.Fatalf("%+v", got)
	}
	if shCalls != 0 {
		t.Fatalf("不该再起 sh 读进程表,实际 %d 次", shCalls)
	}
}

// 独立代理冲突与 526 DetectStandaloneProxyConflictsWithSnapshot 的名单/过滤/p-box 改写一致。
func TestDetectStandaloneProxyConflictsMatches526(t *testing.T) {
	snap := &ProcSnapshot{Entries: []ProcEntry{
		{PID: 100, Base: "mihomo", Cmdline: "/tmp/mihomo -d /tmp"},
		{PID: 101, Base: "clash", Cmdline: "/tmp/clash"},
		{PID: 102, Base: "clash-meta", Cmdline: "/tmp/clash-meta -d /tmp"},
		{PID: 103, Base: "clash.meta", Cmdline: "/tmp/clash.meta"},
		{PID: 104, Base: "sing-box", Cmdline: "/tmp/sing-box run -c /tmp/a.json"},
		{PID: 105, Base: "sing-box", Cmdline: "/tmp/sing-box version 1.14.4"},
		// sing-box 只要求参数含 run;--help / -t / --version 都不会被过滤掉(.5 实测)。
		{PID: 106, Base: "sing-box", Cmdline: "/tmp/sing-box run --help"},
		{PID: 107, Base: "sing-box", Cmdline: "/tmp/sing-box -t run"},
		{PID: 108, Base: "sing-box", Cmdline: "/opt/open-box/bin/sing-box run -c /opt/open-box/etc/config.json"},
		{PID: 109, Base: "mihomo", Cmdline: "/usr/bin/mihomo -d /etc/mihomo config.hot.json"},
		{PID: 110, Base: "p-box", Cmdline: "/tmp/p-box 600"},
		{PID: 111, Base: "mihomo", Cmdline: "/tmp/mihomo manyargs p-box"},
		{PID: 112, Base: "clash", Cmdline: "/tmp/clash P-BOX second"},
		{PID: 113, Base: "sing-box", Cmdline: "/tmp/sing-box run -c a.json --version"},
		{PID: 114, Base: "sing-box", Cmdline: "/tmp/sing-box run -v 1"},
		// 六插件运行目录命中的进程已按插件报,不再重复报独立代理。
		{PID: 115, Base: "clash-meta", Cmdline: "/tmp/clash-meta /tmp/etc/openclash/foo"},
		{PID: 116, Base: "sing-box", Cmdline: "/tmp/sing-box run -c /tmp/foo --help"},
		{PID: 117, Base: "mihomo", Cmdline: "/tmp/mihomo /tmp/etc/ssrplus/foo"},
		// mihomo/clash 系列的版本/帮助/检查参数会被过滤。
		{PID: 118, Base: "mihomo", Cmdline: "/tmp/mihomo -v"},
		{PID: 119, Base: "clash", Cmdline: "/tmp/clash --version"},
		{PID: 120, Base: "clash-meta", Cmdline: "/tmp/clash-meta -h"},
		{PID: 121, Base: "clash.meta", Cmdline: "/tmp/clash.meta --help"},
		{PID: 122, Base: "mihomo", Cmdline: "/tmp/mihomo -t"},
		{PID: 123, Base: "mihomo", Cmdline: "/tmp/mihomo /tmp/etc/passwall/foo"},
	}}
	got := detectStandaloneProxyConflicts(snap)
	want := []Conflict{
		{ID: "standalone-mihomo-100", Label: "第三方 mihomo (PID 100)", Running: true},
		{ID: "standalone-clash-101", Label: "第三方 clash (PID 101)", Running: true},
		{ID: "standalone-clash-meta-102", Label: "第三方 clash-meta (PID 102)", Running: true},
		{ID: "standalone-clash.meta-103", Label: "第三方 clash.meta (PID 103)", Running: true},
		{ID: "standalone-sing-box-104", Label: "第三方 sing-box (PID 104)", Running: true},
		{ID: "standalone-sing-box-106", Label: "第三方 sing-box (PID 106)", Running: true},
		{ID: "standalone-sing-box-107", Label: "第三方 sing-box (PID 107)", Running: true},
		{ID: "standalone-p-box", Label: "P-Box (mihomo, PID 111)", Running: true},
		{ID: "standalone-sing-box-113", Label: "第三方 sing-box (PID 113)", Running: true},
		{ID: "standalone-sing-box-114", Label: "第三方 sing-box (PID 114)", Running: true},
		{ID: "standalone-sing-box-116", Label: "第三方 sing-box (PID 116)", Running: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got=%+v\nwant=%+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条: got=%+v want=%+v", i, got[i], want[i])
		}
	}
	for _, flag := range []string{"-h", "--help", "-version", "--version", "-v", "-t"} {
		e := ProcEntry{PID: 200, Base: "mihomo", Cmdline: "/tmp/mihomo " + flag}
		if any := detectStandaloneProxyConflicts(&ProcSnapshot{Entries: []ProcEntry{e}}); len(any) != 0 {
			t.Fatalf("%q 应被版本/帮助/检查参数过滤跳过: %+v", e.Cmdline, any)
		}
		e = ProcEntry{PID: 201, Base: "sing-box", Cmdline: "/tmp/sing-box run " + flag}
		if any := detectStandaloneProxyConflicts(&ProcSnapshot{Entries: []ProcEntry{e}}); len(any) != 1 {
			t.Fatalf("sing-box %q 只按 run 判断,应上报: %+v", e.Cmdline, any)
		}
	}
}

func TestFindConflictsPluginBeforeStandalone(t *testing.T) {
	run := func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if name == "/etc/init.d/openclash" {
			return RunResult{Stdout: "running"}, nil
		}
		return RunResult{Code: 1}, nil
	}
	d := &ConflictDetector{
		Svc:    &Services{Kind: InitOpenWrt, Run: run, ProcDir: t.TempDir()},
		Exists: func(p string) bool { return p == "/etc/init.d/openclash" },
	}
	snap := &ProcSnapshot{Entries: []ProcEntry{
		{PID: 200, Base: "mihomo", Cmdline: "/tmp/mihomo -d /tmp"},
	}}
	got, err := d.FindWithSnapshot(context.Background(), snap)
	if err != nil {
		t.Fatal(err)
	}
	want := []Conflict{
		{ID: "openclash", Label: "OpenClash", Running: true},
		{ID: "standalone-mihomo-200", Label: "第三方 mihomo (PID 200)", Running: true},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got=%+v want=%+v", got, want)
	}
}

// Find 自己读一次 ProcDir 快照也能发现独立代理(不依赖 sh)。
func TestFindConflictsStandaloneFromProcDir(t *testing.T) {
	procDir := t.TempDir()
	writeFakeProcEntry(t, procDir, 301, "hold", "/tmp/svcprobe/sing-box", "run", "-c", "/tmp/a.json")
	d := &ConflictDetector{
		Svc: &Services{Kind: InitOpenWrt, Run: func(context.Context, string, ...string) (RunResult, error) {
			t.Fatal("不该起外部命令")
			return RunResult{}, nil
		}, ProcDir: procDir},
		Exists: func(string) bool { return false },
	}
	got, err := d.Find(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "standalone-sing-box-301" || got[0].Label != "第三方 sing-box (PID 301)" {
		t.Fatalf("%+v", got)
	}
}

// 谁占着 53:上游 netstat 那份样例 —— dnsmasq 是自己人,22 端口的不算。
func TestDetectDNSHoldersNetstatUpstreamCase(t *testing.T) {
	netstat := strings.Join([]string{
		"Active Internet connections (only servers)",
		"udp        0      0 0.0.0.0:53              0.0.0.0:*                           2531/AdGuardHome",
		"tcp        0      0 127.0.0.1:53            0.0.0.0:*               LISTEN      1102/dnsmasq",
		"tcp        0      0 0.0.0.0:22              0.0.0.0:*               LISTEN      900/dropbear",
	}, "\n")
	svc := &Services{Kind: InitOpenWrt, Run: func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if name == "ss" {
			return RunResult{Code: 1, Stderr: "not found"}, nil
		}
		return RunResult{Stdout: netstat}, nil
	}}
	got := svc.DetectDNSHolders(context.Background())
	if len(got) != 1 || got[0].Process != "AdGuardHome" {
		t.Fatalf("%+v", got)
	}
}

// ss 的写法:users:(("AdGuardHome",pid=2531,fd=7))。
func TestDetectDNSHoldersSSUpstreamCase(t *testing.T) {
	ssOut := `udp   UNCONN 0  0   0.0.0.0:53   0.0.0.0:*    users:(("AdGuardHome",pid=2531,fd=7))`
	svc := &Services{Kind: InitOpenWrt, Run: func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if name == "ss" {
			return RunResult{Stdout: ssOut}, nil
		}
		return RunResult{Code: 1}, nil
	}}
	if got := svc.DetectDNSHolders(context.Background()); len(got) != 1 || got[0].Process != "AdGuardHome" {
		t.Fatalf("%+v", got)
	}
}

// 两个命令都用不了:返回空,不能炸。
func TestDetectDNSHoldersBothMissing(t *testing.T) {
	svc := &Services{Kind: InitOpenWrt, Run: func(context.Context, string, ...string) (RunResult, error) {
		return RunResult{}, errors.New("no such command")
	}}
	if got := svc.DetectDNSHolders(context.Background()); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
