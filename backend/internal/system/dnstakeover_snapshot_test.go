package system

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func snapshotFiles(fx *takeoverFixture) map[string]string {
	out := map[string]string{}
	for _, p := range []string{
		filepath.Join(fx.dataDir, dnsTakeoverBackupName),
		filepath.Join(fx.dataDir, dnsTakeoverStateName),
		filepath.Join(fx.dataDir, dnsForwardFileName),
		fx.installed(),
	} {
		if b, err := os.ReadFile(p); err == nil {
			out[p] = string(b)
		}
	}
	return out
}

func sameFileMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Apply 中途 commit 失败:uci、备份、状态、受管文件必须完整回到应用前,不留半截接管。
func TestApplyCommitFailureRollsBackState(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "8.8.8.8")
	beforeFiles := snapshotFiles(fx)
	fx.fake.failCommitOnce = true
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err == nil {
		t.Fatal("commit 失败时该报错")
	}
	if strings.Join(fx.fake.Servers, " ") != "1.1.1.1 8.8.8.8" || fx.fake.Noresolv != "" {
		t.Fatalf("uci 没回滚: servers=%v noresolv=%q", fx.fake.Servers, fx.fake.Noresolv)
	}
	if after := snapshotFiles(fx); !sameFileMap(beforeFiles, after) {
		t.Fatalf("文件没回滚:\nbefore=%v\nafter=%v", beforeFiles, after)
	}
}

// Apply 写完 uci 后 dnsmasq 重启失败:同样整份回滚,且不留下接管状态文件。
func TestApplyRestartFailureRollsBackState(t *testing.T) {
	fx := newFixture(t, "1.1.1.1")
	beforeFiles := snapshotFiles(fx)
	fx.fake.failRestartOnce = true
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err == nil {
		t.Fatal("restart 失败时该报错")
	}
	if strings.Join(fx.fake.Servers, " ") != "1.1.1.1" || fx.fake.Noresolv != "" {
		t.Fatalf("uci 没回滚: servers=%v noresolv=%q", fx.fake.Servers, fx.fake.Noresolv)
	}
	if after := snapshotFiles(fx); !sameFileMap(beforeFiles, after) {
		t.Fatalf("文件没回滚:\nbefore=%v\nafter=%v", beforeFiles, after)
	}
}

// add_list 写一半失败:已删掉的原上游必须按快照补回,备份也不该留下。
func TestApplyAddFailureRollsBackState(t *testing.T) {
	fx := newFixture(t, "1.1.1.1", "8.8.8.8")
	beforeFiles := snapshotFiles(fx)
	fx.fake.failAddOnce = true
	if _, err := fx.tk.ApplyWith(context.Background(), TakeoverInput{Mode: "dnsmasq"}); err == nil {
		t.Fatal("add_list 失败时该报错")
	}
	if strings.Join(fx.fake.Servers, " ") != "1.1.1.1 8.8.8.8" {
		t.Fatalf("原上游没恢复: %v", fx.fake.Servers)
	}
	if after := snapshotFiles(fx); !sameFileMap(beforeFiles, after) {
		t.Fatalf("文件没回滚:\nbefore=%v\nafter=%v", beforeFiles, after)
	}
}

// Snapshot 闭包把接管形态(domains 的受管文件、状态、备份与 uci)原样恢复。
func TestTakeoverSnapshotRestoresFilesAndUCI(t *testing.T) {
	fx := newFixture(t, "9.9.9.9")
	ctx := context.Background()
	if _, err := fx.tk.ApplyWith(ctx, TakeoverInput{
		Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}},
		RewriteSources: []string{"*.example.test"},
	}); err != nil {
		t.Fatal(err)
	}
	beforeServers := append([]string{}, fx.fake.Servers...)
	beforeNoresolv := fx.fake.Noresolv
	beforeFiles := snapshotFiles(fx)
	restore, err := fx.tk.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.tk.ApplyWith(ctx, TakeoverInput{
		Mode: "dnsmasq", Forward: &TakeoverPlan{Mode: PlanDomains, Domains: []string{"b.com"}},
	}); err != nil {
		t.Fatal(err)
	}
	if read := fx.confOrEmpty(); !strings.Contains(read, "b.com") {
		t.Fatalf("新计划应已生效: %s", read)
	}
	if err := restore(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fx.fake.Servers, " ") != strings.Join(beforeServers, " ") || fx.fake.Noresolv != beforeNoresolv {
		t.Fatalf("uci 未恢复: servers=%v noresolv=%q (want %v %q)", fx.fake.Servers, fx.fake.Noresolv, beforeServers, beforeNoresolv)
	}
	if after := snapshotFiles(fx); !sameFileMap(beforeFiles, after) {
		t.Fatalf("文件未恢复:\nbefore=%v\nafter=%v", beforeFiles, after)
	}
}
