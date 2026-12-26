package system

// DNS 接管(对齐上游 v0.1.462 system/dns-takeover.mjs)的用例:uci 基线、三个持久化文件、三种形态、
// 查询日志的回退链。全部用假的 uci / initd / pidof,文件都落在 t.TempDir() 里。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDnsmasq 是 uci + dnsmasq init 脚本 + pidof 的假体。
type fakeDnsmasq struct {
	Servers     []string // uci 里的 dhcp.@dnsmasq[0].server
	Noresolv    string   // "" = 没设
	Cachesize   string   // "" = 没设
	MaxCacheTTL string   // "" = 没设
	LogQueries  string
	LogFacility string
	ResolvFile  string
	ConfDir     string
	Up          bool // pidof dnsmasq 是否成功
	GrepOut     string

	Commands    [][]string
	Commits     int
	Restarts    int
	Upstream    string // add_list 写进来的最后一条(便于断言)
	failAdd     bool
	failCommit  bool
	failRestart bool
	// 只让下一次失败一次:用于验证失败后的自动回滚能重新成功。
	failAddOnce     bool
	failCommitOnce  bool
	failRestartOnce bool
}

func (f *fakeDnsmasq) Run(_ context.Context, name string, args ...string) (RunResult, error) {
	f.Commands = append(f.Commands, append([]string{name}, args...))
	switch name {
	case "pidof":
		if f.Up {
			return RunResult{Code: 0}, nil
		}
		return RunResult{Code: 1}, nil
	case dnsmasqInitd:
		f.Restarts++
		if f.failRestart || f.failRestartOnce {
			f.failRestartOnce = false
			return RunResult{Code: 1, Stderr: "dnsmasq: bad option"}, nil
		}
		return RunResult{}, nil
	case "sh":
		return RunResult{Stdout: f.GrepOut}, nil
	case "uci":
		return f.uci(args)
	}
	return RunResult{}, fmt.Errorf("没想到的命令:%s", name)
}

func (f *fakeDnsmasq) uci(args []string) (RunResult, error) {
	var a []string
	for _, x := range args {
		if x == "-q" {
			continue
		}
		a = append(a, x)
	}
	if len(a) == 0 {
		return RunResult{}, errors.New("uci 没有参数")
	}
	switch a[0] {
	case "get":
		if len(a) < 2 {
			return RunResult{Code: 1}, nil
		}
		key := a[1]
		switch {
		case strings.HasSuffix(key, ".confdir"):
			if f.ConfDir == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.ConfDir + "\n"}, nil
		case strings.HasSuffix(key, ".server"):
			if len(f.Servers) == 0 {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: strings.Join(f.Servers, " ") + "\n"}, nil
		case strings.HasSuffix(key, ".noresolv"):
			if f.Noresolv == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.Noresolv + "\n"}, nil
		case strings.HasSuffix(key, ".cachesize"):
			if f.Cachesize == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.Cachesize + "\n"}, nil
		case strings.HasSuffix(key, ".max_cache_ttl"):
			if f.MaxCacheTTL == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.MaxCacheTTL + "\n"}, nil
		case strings.HasSuffix(key, ".logqueries"):
			if f.LogQueries == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.LogQueries + "\n"}, nil
		case strings.HasSuffix(key, ".logfacility"):
			if f.LogFacility == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.LogFacility + "\n"}, nil
		case strings.HasSuffix(key, ".resolvfile"):
			if f.ResolvFile == "" {
				return RunResult{Code: 1}, nil
			}
			return RunResult{Stdout: f.ResolvFile + "\n"}, nil
		}
		return RunResult{Code: 1}, nil
	case "show":
		var b strings.Builder
		b.WriteString("dhcp.dnsmasq=dnsmasq\n")
		if len(f.Servers) > 0 {
			q := make([]string, 0, len(f.Servers))
			for _, s := range f.Servers {
				q = append(q, "'"+s+"'")
			}
			b.WriteString("dhcp.dnsmasq.server=" + strings.Join(q, " ") + "\n")
		}
		if f.Noresolv != "" {
			b.WriteString("dhcp.dnsmasq.noresolv='" + f.Noresolv + "'\n")
		}
		if f.Cachesize != "" {
			b.WriteString("dhcp.dnsmasq.cachesize='" + f.Cachesize + "'\n")
		}
		if f.MaxCacheTTL != "" {
			b.WriteString("dhcp.dnsmasq.max_cache_ttl='" + f.MaxCacheTTL + "'\n")
		}
		return RunResult{Stdout: b.String()}, nil
	case "delete":
		if len(a) >= 2 {
			switch {
			case strings.HasSuffix(a[1], ".server"):
				f.Servers = nil
			case strings.HasSuffix(a[1], ".noresolv"):
				f.Noresolv = ""
			case strings.HasSuffix(a[1], ".cachesize"):
				f.Cachesize = ""
			case strings.HasSuffix(a[1], ".max_cache_ttl"):
				f.MaxCacheTTL = ""
			}
		}
		return RunResult{}, nil
	case "del_list":
		if len(a) >= 2 {
			if i := strings.LastIndex(a[1], "server="); i >= 0 {
				var keep []string
				for _, v := range f.Servers {
					if v != a[1][i+len("server="):] {
						keep = append(keep, v)
					}
				}
				f.Servers = keep
			}
		}
		return RunResult{}, nil
	case "revert":
		return RunResult{}, nil
	case "add_list":
		if f.failAdd || f.failAddOnce {
			f.failAddOnce = false
			return RunResult{Code: 1, Stderr: "I/O error"}, nil
		}
		if i := strings.LastIndex(a[1], "server="); i >= 0 {
			f.Upstream = a[1][i+len("server="):]
			f.Servers = append(f.Servers, f.Upstream)
		}
		return RunResult{}, nil
	case "set":
		if len(a) >= 2 {
			kv := strings.SplitN(a[1], "=", 2)
			if len(kv) == 2 {
				switch {
				case strings.HasSuffix(kv[0], ".noresolv"):
					f.Noresolv = kv[1]
				case strings.HasSuffix(kv[0], ".cachesize"):
					f.Cachesize = kv[1]
				case strings.HasSuffix(kv[0], ".max_cache_ttl"):
					f.MaxCacheTTL = kv[1]
				}
			}
		}
		return RunResult{}, nil
	case "commit":
		f.Commits++
		if f.failCommit || f.failCommitOnce {
			f.failCommitOnce = false
			return RunResult{Code: 1, Stderr: "uci: I/O error"}, nil
		}
		return RunResult{}, nil
	}
	return RunResult{Code: 1}, nil
}

func (f *fakeDnsmasq) calls(prefix string) int {
	n := 0
	for _, c := range f.Commands {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			n++
		}
	}
	return n
}

type takeoverFixture struct {
	t       *testing.T
	fake    *fakeDnsmasq
	tk      *DNSTakeover
	dataDir string
	confDir string
	logPath string
}

func newFixture(t *testing.T, servers ...string) *takeoverFixture {
	t.Helper()
	dataDir, confDir := t.TempDir(), t.TempDir()
	f := &fakeDnsmasq{Servers: servers, ConfDir: confDir, Up: true}
	tk := &DNSTakeover{
		DataDir:  dataDir,
		Exec:     f.Run,
		Kind:     InitOpenWrt,
		Sleep:    func(context.Context, time.Duration) error { return nil },
		Now:      func() time.Time { return time.Unix(1_800_000_000, 0) },
		QueryLog: filepath.Join(t.TempDir(), "open-box-query.log"),
	}
	return &takeoverFixture{t: t, fake: f, tk: tk, dataDir: dataDir, confDir: confDir, logPath: tk.QueryLog}
}

func (fx *takeoverFixture) installed() string {
	return filepath.Join(fx.confDir, DNSForwardConfName)
}

func (fx *takeoverFixture) read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		fx.t.Fatalf("读 %s 失败: %v", p, err)
	}
	return string(b)
}

// confOrEmpty 读受管文件;没有(不需要 rebind 例外、也没开日志时会被拿掉)就当空串。
func (fx *takeoverFixture) confOrEmpty() string {
	b, err := os.ReadFile(fx.installed())
	if err != nil {
		return ""
	}
	return string(b)
}

func (fx *takeoverFixture) exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// 形态 all:uci 只剩内核、noresolv=1;用户原来的上游进备份;状态文件记 plan=all。
func TestTakeoverAllWritesUciAndBackup(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "8.8.8.8")
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if err != nil {
		t.Fatalf("ApplyWith 失败: %v", err)
	}
	if !res.Changed || res.Effective.Mode != PlanAll {
		t.Fatalf("结果不对: %+v", res)
	}
	if got := strings.Join(res.Actions, ","); got != "backup,set-upstream,restart-dnsmasq" {
		t.Fatalf("actions = %q", got)
	}
	if fx.fake.Upstream != "127.0.0.1#7853" {
		t.Fatalf("写进 uci 的上游 = %q", fx.fake.Upstream)
	}
	if fx.fake.Noresolv != "1" {
		t.Fatalf("noresolv = %q", fx.fake.Noresolv)
	}
	if fx.fake.Commits != 1 || fx.fake.Restarts != 1 {
		t.Fatalf("commit %d 次、restart %d 次,都该只有一次", fx.fake.Commits, fx.fake.Restarts)
	}
	backup := fx.read(filepath.Join(fx.dataDir, dnsTakeoverBackupName))
	if !strings.Contains(backup, "'1.1.1.1' '8.8.8.8'") {
		t.Fatalf("备份里没有用户原来的上游:\n%s", backup)
	}
	state := fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
	if !strings.HasPrefix(state, "plan=all\n") || !strings.Contains(state, "server=127.0.0.1#7853") || !strings.Contains(state, "noresolv=1") {
		t.Fatalf("状态文件不对:\n%s", state)
	}
	// 没有 rebind 例外、也没开查询日志:conf-dir 里不该有受管文件
	if fx.exists(fx.installed()) {
		t.Fatalf("不该写 %s", fx.installed())
	}
}

// 同一份计划再来一次:一个字都不动(不 commit、不重启 dnsmasq)。
func TestTakeoverAllIsIdempotent(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatalf("第一次失败: %v", err)
	}
	commits, restarts := fx.fake.Commits, fx.fake.Restarts
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if err != nil {
		t.Fatalf("第二次失败: %v", err)
	}
	if res.Changed || strings.Join(res.Actions, ",") != "unchanged" {
		t.Fatalf("第二次应当 unchanged: %+v", res)
	}
	if fx.fake.Commits != commits || fx.fake.Restarts != restarts {
		t.Fatalf("第二次不该再 commit / restart(commit %d→%d,restart %d→%d)",
			commits, fx.fake.Commits, restarts, fx.fake.Restarts)
	}
}

// 形态 none:按备份把用户的上游还回去、noresolv 删掉、备份消费掉、状态记 none。
func TestTakeoverNoneRestoresBaseline(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatalf("all 失败: %v", err)
	}
	// 模拟 uci 被我们写成了 all 的样子
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"

	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanNone}})
	if err != nil {
		t.Fatalf("none 失败: %v", err)
	}
	if !res.Changed || strings.Join(res.Actions, ",") != "restore:none" {
		t.Fatalf("结果不对: %+v", res)
	}
	if !containsString(fx.fake.Servers, "1.1.1.1") {
		// 备份里的上游是通过 add_list 写回去的,假体只记最后一条
		if fx.fake.Upstream != "1.1.1.1" {
			t.Fatalf("没把用户的上游还回去(saw %q)", fx.fake.Upstream)
		}
	}
	state := fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
	if state != "plan=none\n" {
		t.Fatalf("状态文件应当只剩 plan=none:\n%s", state)
	}
	if fx.exists(filepath.Join(fx.dataDir, dnsTakeoverBackupName)) {
		t.Fatal("还原到位后备份该被消费掉")
	}
}

// 形态 domains:uci 保持用户基线原样,转发条目写进 conf-dir 的 open-box.conf。
func TestTakeoverDomainsKeepsUserUci(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	resolv := filepath.Join(t.TempDir(), "resolv.conf.auto")
	if err := os.WriteFile(resolv, []byte("nameserver 223.5.5.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.fake.ResolvFile = resolv

	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode:           "dnsmasq",
		Forward:        &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com", "*.foo.com"}},
		RewriteSources: []string{"*.nas.lan"},
	})
	if err != nil {
		t.Fatalf("domains 失败: %v", err)
	}
	if res.Effective.Mode != PlanDomains || len(res.Effective.Domains) != 2 {
		t.Fatalf("生效计划不对: %+v", res.Effective)
	}
	if got := strings.Join(res.Actions, ","); got != "backup,set-per-domain,restart-dnsmasq" {
		t.Fatalf("actions = %q", got)
	}
	// 用户的上游还在;用户没设 noresolv 时 domains 不强行写 1(与 462/526 对齐)
	if len(fx.fake.Servers) != 1 || fx.fake.Servers[0] != "1.1.1.1" || fx.fake.Noresolv != "" {
		t.Fatalf("domains uci 不对:servers=%v noresolv=%q", fx.fake.Servers, fx.fake.Noresolv)
	}
	conf := fx.read(fx.installed())
	for _, want := range []string{
		"server=/example.com/127.0.0.1#7853",
		"server=/*.foo.com/127.0.0.1#7853",
		"rebind-domain-ok=/nas.lan",
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("%s 里没有 %q:\n%s", fx.installed(), want, conf)
		}
	}
	state := fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
	if !strings.HasPrefix(state, "plan=domains\n") || !strings.Contains(state, "forward="+fx.installed()) {
		t.Fatalf("状态文件不对:\n%s", state)
	}
}

// 路由器自己一个上游都没有:domains 只能降成 all(否则没进名单的域名全解析不了)。
func TestTakeoverDomainsDegradesWithoutOwnUpstream(t *testing.T) {
	fx := newFixture(t, "/example.org/10.0.0.1")
	fx.fake.Noresolv = "1"
	fx.fake.ResolvFile = filepath.Join(t.TempDir(), "nonexistent")

	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode:    "dnsmasq",
		Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com"}},
	})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.Effective.Mode != PlanAll || !strings.Contains(res.Effective.Reason, "没有可用的 DNS 上游") {
		t.Fatalf("应当降成 all:%+v", res.Effective)
	}
}

// 名单里有个写不进 dnsmasq 的域名:降成 all,原因写明。
func TestTakeoverDomainsDegradesOnBadDomain(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode:    "dnsmasq",
		Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"ok.com", "bad domain"}},
	})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.Effective.Mode != PlanAll || !strings.Contains(res.Effective.Reason, "bad domain") {
		t.Fatalf("应当降成 all:%+v", res.Effective)
	}
}

// 用户自己在 uci 里开了查询日志:不接管他的设置,记 reason=user。
func TestTakeoverQueryLogUserWins(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.LogQueries = "1"
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.QueryLog.Active || res.QueryLog.Reason != "user" {
		t.Fatalf("查询日志状态不对:%+v", res.QueryLog)
	}
	if fx.exists(fx.installed()) {
		t.Fatal("不该写受管文件(没有 rebind、也没加日志)")
	}
}

// 没有用户自己的日志设置:受管文件里带上那两行,日志文件先建好。
func TestTakeoverQueryLogAdded(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if !res.QueryLog.Active {
		t.Fatalf("查询日志应当打开:%+v", res.QueryLog)
	}
	conf := fx.read(fx.installed())
	if !strings.Contains(conf, "log-queries=extra") || !strings.Contains(conf, "log-facility="+fx.logPath) {
		t.Fatalf("受管文件里没有日志那两行:\n%s", conf)
	}
	if !fx.exists(fx.logPath) {
		t.Fatalf("重启前该先把 %s 建出来", fx.logPath)
	}
}

// 加了日志后 dnsmasq 起不来:自动撤掉那两行、再重启一次、记 failed。
func TestTakeoverQueryLogFallsBackWhenDnsmasqDies(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.Up = false // pidof 一直失败 = dnsmasq 没起来
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatalf("带上日志那次失败后应当降级成功,却报错: %v", err)
	}
	if res.QueryLog.Active || res.QueryLog.Reason != "failed" {
		t.Fatalf("查询日志应当记为 failed:%+v", res.QueryLog)
	}
	conf := fx.confOrEmpty()
	if strings.Contains(conf, "log-queries") {
		t.Fatalf("受管文件里不该还留着日志那两行:\n%s", conf)
	}
	if fx.fake.Restarts != 2 {
		t.Fatalf("应当重启两次(带日志一次、去掉后再一次),实际 %d 次", fx.fake.Restarts)
	}
	if !fx.exists(filepath.Join(fx.dataDir, queryLogFailedName)) {
		t.Fatal("该记下失败,之后不再重试")
	}
	if fx.exists(fx.logPath) {
		t.Fatal("日志文件该被拿掉")
	}
}

// 失败过之后不再重试(每次部署都重启一遍 dnsmasq 会断网)。
func TestTakeoverQueryLogNotRetriedAfterFailure(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if err := os.WriteFile(filepath.Join(fx.dataDir, queryLogFailedName), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.QueryLog.Reason != "failed" || res.QueryLog.Active {
		t.Fatalf("应当直接记 failed:%+v", res.QueryLog)
	}
	if strings.Contains(fx.confOrEmpty(), "log-queries") {
		t.Fatal("失败过就不该再加日志那两行")
	}
}

// 还原:有备份就按备份重建;没有备份只精确撤销我们那一条,绝不整段清空用户的上游。
func TestRestoreWithoutBackupKeepsUserServers(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "223.5.5.5")
	fx.fake.Servers = []string{"1.1.1.1", "223.5.5.5", "127.0.0.1#7853"}
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatalf("Revert 失败: %v", err)
	}
	joined := ""
	for _, c := range fx.fake.Commands {
		joined += strings.Join(c, " ") + "\n"
	}
	if strings.Contains(joined, "uci -q delete dhcp.@dnsmasq[0].server") {
		t.Fatalf("没有备份时不该整段 delete:\n%s", joined)
	}
	if !strings.Contains(joined, "del_list dhcp.@dnsmasq[0].server=127.0.0.1#7853") {
		t.Fatalf("该精确撤销我们那一条:\n%s", joined)
	}
}

// 有备份时按备份重建(用户的上游、noresolv 都还原)。
func TestRestoreUsesBackup(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatalf("接管失败: %v", err)
	}
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatalf("Revert 失败: %v", err)
	}
	if fx.fake.Upstream != "1.1.1.1" {
		t.Fatalf("没按备份还回用户的上游(saw %q)", fx.fake.Upstream)
	}
	if fx.fake.Noresolv != "" {
		t.Fatalf("用户的 noresolv 本来是没设,应当删掉,现在是 %q", fx.fake.Noresolv)
	}
	if fx.exists(filepath.Join(fx.dataDir, dnsTakeoverBackupName)) {
		t.Fatal("还原成功后备份该删掉")
	}
}

// 没有备份时只精确摘掉我们写进去的那一条,别的一概不碰——包括 noresolv。
// 与上游 restoreDnsTakeover 的无备份分支同一语义:幂等撤销,不替用户补上游、不改他的 noresolv。
func TestRestoreWithoutBackupOnlyStripsOurEntry(t *testing.T) {
	fx := newFixture(t)
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatalf("Revert 失败: %v", err)
	}
	if len(fx.fake.Servers) != 0 {
		t.Fatalf("我们那一条该摘掉,现在是 %v", fx.fake.Servers)
	}
	if fx.fake.Noresolv != "1" {
		t.Fatalf("没有备份时不该动 noresolv,现在是 %q", fx.fake.Noresolv)
	}
}

// 反过来:用户自己还有别的上游时,noresolv 一个字不碰——那可能是他自己设的,不是我们的残留。
func TestRestoreWithoutBackupKeepsNoresolvWhenUserUpstreamLeft(t *testing.T) {
	fx := newFixture(t)
	fx.fake.Servers = []string{"223.5.5.5", "127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatalf("Revert 失败: %v", err)
	}
	if fx.fake.Noresolv != "1" {
		t.Fatalf("还有用户自己的上游时不该动 noresolv,现在是 %q", fx.fake.Noresolv)
	}
}

// 有备份 = 整表按备份回放,接管期间别人往 uci 里加的东西一并清掉。
// 这是上游 restoreDnsTakeover 的取舍:「停用/卸载之后等于安装前」优先于「保住接管期间的新增」。
// 测试把这个取舍钉住——以后谁再改成并集,这里会红。
func TestRestoreReplaysBackupOnly(t *testing.T) {
	fx := newFixture(t)
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatalf("接管失败: %v", err)
	}
	// 接管之后:外部脚本删掉我们的条目、加了两条公共 DNS,把 resolv.conf 兜底也关了
	fx.fake.Servers = []string{"223.5.5.5", "119.29.29.29"}
	fx.fake.Noresolv = "1"
	fx.fake.ResolvFile = "/dev/null"
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatalf("Revert 失败: %v", err)
	}
	if got := strings.Join(fx.fake.Servers, " "); got != "" {
		t.Fatalf("备份里没有上游,整表回放之后就该是空的,现在是 %q", got)
	}
	if fx.fake.Noresolv != "" {
		t.Fatalf("备份里没有 noresolv,回放之后该删掉,现在是 %q", fx.fake.Noresolv)
	}
}

// 不是 OpenWrt 就没有 dnsmasq 接管这回事。
func TestTakeoverUnsupportedOffOpenWrt(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.tk.Kind = InitSystemd
	_, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if !errors.Is(err, ErrTakeoverUnsupported) {
		t.Fatalf("应当返回 ErrTakeoverUnsupported,得到 %v", err)
	}
}

// 档案不是 dnsmasq:什么都不做。
func TestTakeoverSkippedForOtherModes(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "hijack"})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.Changed || len(fx.fake.Commands) != 0 {
		t.Fatalf("不该动系统:%+v %v", res, fx.fake.Commands)
	}
}

// uci add_list 失败(闪存写满):报错,不 commit。
func TestTakeoverReportsUciWriteFailure(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.failAdd = true
	_, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if err == nil || !strings.Contains(err.Error(), "add_list") {
		t.Fatalf("应当报 add_list 失败,得到 %v", err)
	}
	if fx.fake.Commits != 0 {
		t.Fatalf("没写成功就不该 commit(commit %d 次)", fx.fake.Commits)
	}
}

// 谁占着 53 端口:只记录,不含 dnsmasq / sing-box。
func TestDetectDNSHolders(t *testing.T) {
	out := "State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n" +
		"UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:((\"AdGuardHome\",pid=1234,fd=5))\n" +
		"UNCONN 0 0 127.0.0.1:53 0.0.0.0:* users:((\"dnsmasq\",pid=99,fd=4))\n" +
		"UNCONN 0 0 0.0.0.0:5353 0.0.0.0:* users:((\"avahi\",pid=77,fd=6))\n" +
		"UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:((\"AdGuardHome\",pid=1235,fd=7))\n"
	svc := &Services{Kind: InitOpenWrt, Run: func(_ context.Context, name string, args ...string) (RunResult, error) {
		if name != "ss" {
			return RunResult{Code: 1}, nil
		}
		return RunResult{Stdout: out}, nil
	}}
	got := svc.DetectDNSHolders(context.Background())
	if len(got) != 1 || got[0].Process != "AdGuardHome" {
		t.Fatalf("应当只记 AdGuardHome 一条(去重、排除自己人),得到 %+v", got)
	}
}

// ss 没装、netstat 有输出时用 netstat 的 `pid/name` 写法。
func TestDetectDNSHoldersFallsBackToNetstat(t *testing.T) {
	svc := &Services{Kind: InitOpenWrt, Run: func(_ context.Context, name string, _ ...string) (RunResult, error) {
		if name == "ss" {
			return RunResult{Code: 127}, nil
		}
		return RunResult{Stdout: "tcp 0 0 0.0.0.0:53 0.0.0.0:* LISTEN 4321/smartdns\n"}, nil
	}}
	got := svc.DetectDNSHolders(context.Background())
	if len(got) != 1 || got[0].Process != "smartdns" {
		t.Fatalf("应当认出 smartdns,得到 %+v", got)
	}
}

func TestEffectiveDomainsMaxCacheTTL(t *testing.T) {
	cases := map[string]string{"": "600", "0": "600", "1": "1", "599": "599", "600": "600", "601": "600", "999999": "600", "abc": "600", "-1": "600", " 60 ": "60"}
	for in, want := range cases {
		if got := EffectiveDomainsMaxCacheTTL(in); got != want {
			t.Errorf("EffectiveDomainsMaxCacheTTL(%q)=%q want %q", in, got, want)
		}
	}
}

func TestTakeoverDomainsCapsTTLAndKeepsCachesize(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.Cachesize = "8000"
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com"}}})
	if err != nil || res.Effective.Mode != PlanDomains {
		t.Fatalf("apply: %+v %v", res, err)
	}
	if fx.fake.MaxCacheTTL != "600" || fx.fake.Cachesize != "8000" {
		t.Fatalf("uci cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
	state := fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
	if !strings.Contains(state, "cachesize=8000\n") || !strings.Contains(state, "max_cache_ttl=600\n") {
		t.Fatalf("state:\n%s", state)
	}
	backup := fx.read(filepath.Join(fx.dataDir, dnsTakeoverBackupName))
	if !strings.HasPrefix(backup, "# openbox-backup-fields=server,noresolv,cachesize,max_cache_ttl\n") ||
		!strings.Contains(backup, ".cachesize='8000'") {
		t.Fatalf("backup:\n%s", backup)
	}
	// 已有 1..599 保留,不再被改成 600
	fx.fake.MaxCacheTTL = "599"
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com"}}}); err != nil {
		t.Fatal(err)
	}
	if fx.fake.MaxCacheTTL != "599" || fx.fake.Cachesize != "8000" {
		t.Fatalf("preserve uci cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
	// 超过 600 拉回 600
	fx.fake.MaxCacheTTL = "3600"
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com"}}}); err != nil {
		t.Fatal(err)
	}
	if fx.fake.MaxCacheTTL != "600" {
		t.Fatalf("cap 3600 -> %q", fx.fake.MaxCacheTTL)
	}
}

func TestTakeoverAllDisablesDnsmasqCacheAndRestoreBringsBack(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.Cachesize = "8000"
	fx.fake.MaxCacheTTL = "599"
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	if fx.fake.Cachesize != "0" || fx.fake.MaxCacheTTL != "" {
		t.Fatalf("all uci cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
	state := fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
	if !strings.Contains(state, "cachesize=0\n") || !strings.Contains(state, "max_cache_ttl=\n") {
		t.Fatalf("state:\n%s", state)
	}
	restored, err := fx.tk.Restore(context.Background())
	if err != nil || !restored {
		t.Fatalf("restore %v %v", restored, err)
	}
	if fx.fake.Cachesize != "8000" || fx.fake.MaxCacheTTL != "599" {
		t.Fatalf("restored cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
}

func TestTakeoverDomainsDoesNotFreezeDefaultTTLIntoBackup(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.Cachesize = "8000"
	for i := 0; i < 2; i++ {
		if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"example.com"}}}); err != nil {
			t.Fatal(err)
		}
	}
	backup := fx.read(filepath.Join(fx.dataDir, dnsTakeoverBackupName))
	if strings.Contains(backup, "max_cache_ttl=") || !strings.Contains(backup, ".cachesize='8000'") {
		t.Fatalf("backup 不该固化接管默认 TTL,且要保留用户 cachesize:\n%s", backup)
	}
	if fx.fake.MaxCacheTTL != "600" || fx.fake.Cachesize != "8000" {
		t.Fatalf("takeover uci cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
	if _, err := fx.tk.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fx.fake.Cachesize != "8000" || fx.fake.MaxCacheTTL != "" {
		t.Fatalf("restore 应删掉接管 TTL、保留用户 cachesize: cachesize=%q max_ttl=%q", fx.fake.Cachesize, fx.fake.MaxCacheTTL)
	}
}
