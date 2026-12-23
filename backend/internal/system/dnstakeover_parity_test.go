package system

// 与上游 system/dns-takeover.test.mjs 逐条对跑的用例:基线归属(S2 / R4 / S3)、三种形态的边界、
// 还原的失败语义、查询日志的回退链。每条都对应上游同名场景。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (fx *takeoverFixture) stateText() string {
	return fx.read(filepath.Join(fx.dataDir, dnsTakeoverStateName))
}

func (fx *takeoverFixture) backupText() string {
	return fx.read(filepath.Join(fx.dataDir, dnsTakeoverBackupName))
}

func (fx *takeoverFixture) hasBackup() bool {
	return fx.exists(filepath.Join(fx.dataDir, dnsTakeoverBackupName))
}

// all 已经接管过(备份里是 9.9.9.9),再应用 all:备份里的用户上游不会被此刻只剩内核的列表冲掉。
func TestTakeoverAllKeepsBackupAcrossReapply(t *testing.T) {
	fx := newFixture(t, "9.9.9.9")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	// 此刻 uci 只剩内核
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	if b := fx.backupText(); !strings.Contains(b, "'9.9.9.9'") {
		t.Fatalf("备份被冲掉了:\n%s", b)
	}
}

// 老版本现场:uci 已被全量接管却没有备份 → 不能把 127.0.0.1#7853 和它带来的 noresolv=1 当成用户的设置。
func TestTakeoverLegacyAllWithoutBackup(t *testing.T) {
	fx := newFixture(t) // 没有备份文件
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanNone}}); err != nil {
		t.Fatal(err)
	}
	// 基线 = 空:noresolv 该被删掉,而不是被沿用一个「1」
	if fx.fake.Noresolv != "" {
		t.Fatalf("接管留下的 noresolv=1 被当成用户设置了:%q", fx.fake.Noresolv)
	}
	for _, s := range fx.fake.Servers {
		if s == "127.0.0.1#7853" {
			t.Fatalf("我们的条目被当成用户的上游:%v", fx.fake.Servers)
		}
	}
}

// S2b:all 期间用户新加上游再切 domains —— 基线 = 备份里的原上游 ∪ 新加的,noresolv 用备份的。
func TestTakeoverAllToDomainsKeepsBaseline(t *testing.T) {
	fx := newFixture(t, "9.9.9.9")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	// all 期间用户手动加了一个上游(uci 里此刻是:内核 + 新加的)
	fx.fake.Servers = []string{"127.0.0.1#7853", "223.5.5.5"}
	fx.fake.Noresolv = "1"
	resolv := filepath.Join(t.TempDir(), "resolv.conf.auto")
	_ = os.WriteFile(resolv, []byte("nameserver 223.5.5.5\n"), 0o644)
	fx.fake.ResolvFile = resolv

	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode:    "dnsmasq",
		Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Effective.Mode != PlanDomains {
		t.Fatalf("应当是按域名转发:%+v", res.Effective)
	}
	// uci 回到用户基线:备份里的 9.9.9.9 + 新加的 223.5.5.5;noresolv 用备份的(没设)→ 删掉
	if !containsString(fx.fake.Servers, "9.9.9.9") || !containsString(fx.fake.Servers, "223.5.5.5") {
		t.Fatalf("uci 基线不对:%v", fx.fake.Servers)
	}
	// domains 保留用户基线:备份里没设 noresolv → 这里也不设(与 462/526 对齐)
	if fx.fake.Noresolv != "" {
		t.Fatalf("domains 应保留基线 noresolv(空),现在 %q", fx.fake.Noresolv)
	}
}

// domains 期间用户删掉一个上游,再应用时基线跟着删(domains 下 uci 就是用户的)。
func TestTakeoverDomainsBaselineFollowsUser(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "223.5.5.5")
	resolv := filepath.Join(t.TempDir(), "resolv.conf.auto")
	_ = os.WriteFile(resolv, []byte("nameserver 223.5.5.5\n"), 0o644)
	fx.fake.ResolvFile = resolv
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}},
	}); err != nil {
		t.Fatal(err)
	}
	// 用户自己删掉 223.5.5.5
	fx.fake.Servers = []string{"1.1.1.1"}
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
		Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}},
	}); err != nil {
		t.Fatal(err)
	}
	if b := fx.backupText(); strings.Contains(b, "223.5.5.5") {
		t.Fatalf("用户删掉的上游还留在备份里:\n%s", b)
	}
}

// domains 差一个域名就得写;顺序不同不算变。
func TestTakeoverDomainsChangedOnDomainDiff(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	resolv := filepath.Join(t.TempDir(), "resolv.conf.auto")
	_ = os.WriteFile(resolv, []byte("nameserver 1.1.1.1\n"), 0o644)
	fx.fake.ResolvFile = resolv
	apply := func(domains ...string) bool {
		res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
			Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: domains},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res.Changed
	}
	if !apply("b.com", "a.com") {
		t.Fatal("第一次应当有改动")
	}
	if apply("a.com", "b.com") {
		t.Fatal("只是顺序不同,不该再写")
	}
	if !apply("a.com", "c.com") {
		t.Fatal("差一个域名就得写")
	}
}

// domains:用户原本 noresolv=0 就保留 '0',没设就不设 —— server 和 no-resolv 是两件事。
func TestTakeoverDomainsPreservesUserNoresolv(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"0", "0"},
		{"", ""},
		{"1", "1"},
	} {
		fx := newFixture(t, "1.1.1.1")
		fx.fake.Noresolv = c.in
		if c.in == "1" {
			// noresolv=1 时路由器自己没有解析文件,得靠 uci 里的全局上游
			fx.fake.Servers = []string{"1.1.1.1"}
		} else {
			resolv := filepath.Join(t.TempDir(), "resolv.conf.auto")
			_ = os.WriteFile(resolv, []byte("nameserver 1.1.1.1\n"), 0o644)
			fx.fake.ResolvFile = resolv
		}
		if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{
			Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}},
		}); err != nil {
			t.Fatal(err)
		}
		if fx.fake.Noresolv != c.want {
			t.Fatalf("原本 noresolv=%q,domains 应用后应当是 %q,实际 %q", c.in, c.want, fx.fake.Noresolv)
		}
	}
}

// uci commit 失败(闪存写满)必须抛错,不能报成功。
func TestTakeoverCommitFailureReported(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.failCommit = true
	_, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if err == nil || !strings.Contains(err.Error(), "uci commit dhcp 失败") {
		t.Fatalf("应当报 commit 失败,得到 %v", err)
	}
}

// dnsmasq 重启失败必须抛错。
func TestTakeoverRestartFailureReported(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.failRestart = true
	_, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"})
	if err == nil || !strings.Contains(err.Error(), "dnsmasq 重启 失败") {
		t.Fatalf("应当报重启失败,得到 %v", err)
	}
}

// 还原:commit 失败 → 抛错、revert 暂存区、备份还在(下次还能重来)。
func TestRestoreCommitFailureKeepsBackup(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.failCommit = true
	if err := fx.tk.Revert(context.Background()); err == nil {
		t.Fatal("commit 失败时该报错")
	}
	if !fx.hasBackup() {
		t.Fatal("备份必须留着")
	}
	found := false
	for _, c := range fx.fake.Commands {
		if strings.Join(c, " ") == "uci -q revert dhcp" {
			found = true
		}
	}
	if !found {
		t.Fatal("该 revert 掉暂存的半截改动")
	}
}

// 还原:重启 dnsmasq 失败同样抛错并保留备份。
func TestRestoreRestartFailureKeepsBackup(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.failRestart = true
	if err := fx.tk.Revert(context.Background()); err == nil {
		t.Fatal("重启失败时该报错")
	}
	if !fx.hasBackup() {
		t.Fatal("备份必须留着")
	}
}

// 还原:多上游备份(同一行多个引号值)全部恢复,而不是只恢复第一个。
func TestRestoreRestoresAllBackupServers(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "8.8.8.8", "223.5.5.5")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	fx.fake.Servers = []string{"127.0.0.1#7853"}
	fx.fake.Noresolv = "1"
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1.1.1.1", "8.8.8.8", "223.5.5.5"} {
		if !containsString(fx.fake.Servers, want) {
			t.Fatalf("%s 没恢复:%v", want, fx.fake.Servers)
		}
	}
}

// 还原:一并删掉开机照抄用的状态文件和转发文件。
func TestRestoreLeavesNoStateForBootReplay(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err != nil {
		t.Fatal(err)
	}
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fx.exists(filepath.Join(fx.dataDir, dnsTakeoverStateName)) {
		t.Fatal("状态文件该删掉,否则开机又去接管")
	}
	if fx.exists(filepath.Join(fx.dataDir, dnsForwardFileName)) {
		t.Fatal("转发文件该删掉")
	}
}

// 查询日志:固件的 /etc/dnsmasq.conf、生成的配置、conf-dir 里别的文件已经设了日志 → 不加(reason=user)。
func TestTakeoverQueryLogSeenElsewhere(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.GrepOut = "/etc/dnsmasq.conf:log-facility=/dev/null\n"
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.QueryLog.Active || res.QueryLog.Reason != "user" {
		t.Fatalf("%+v", res.QueryLog)
	}
}

// 查询日志:受管文件里自己那两行不算「用户设了日志」(grep 会把 open-box.conf 也列出来)。
func TestTakeoverQueryLogIgnoresOwnManagedFile(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.GrepOut = filepath.Join(fx.confDir, DNSForwardConfName) + ":log-queries=extra\n"
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.QueryLog.Active {
		t.Fatalf("自己写的日志两行不该被当成用户设置:%+v", res.QueryLog)
	}
}

// 查询日志:用户写到系统日志里(logqueries=1 且没设 log-facility)→ user + syslog。
func TestTakeoverQueryLogSyslogUser(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	fx.fake.LogQueries = "1"
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.QueryLog.Reason != "user" || !res.QueryLog.Syslog {
		t.Fatalf("%+v", res.QueryLog)
	}
}

// 还原时把查询日志文件和受管文件一起拿掉。
func TestRestoreRemovesQueryLog(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", QueryLog: true}); err != nil {
		t.Fatal(err)
	}
	if !fx.exists(fx.logPath) {
		t.Fatal("接管时该把日志文件建出来")
	}
	if err := fx.tk.Revert(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fx.exists(fx.logPath) {
		t.Fatal("还原后日志文件该拿掉")
	}
	if fx.exists(fx.installed()) {
		t.Fatal("还原后受管文件该拿掉")
	}
}

// 形态 none 且从没接管过:uci 已经是用户的样子,一个字不动(不 commit、不重启)。
func TestTakeoverNoneWithoutPriorTakeoverDoesNothing(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	res, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanNone}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("不该有改动:%+v", res)
	}
	if fx.fake.Commits != 0 || fx.fake.Restarts != 0 {
		t.Fatalf("不该 commit / 重启(commit %d, restart %d)", fx.fake.Commits, fx.fake.Restarts)
	}
}
