package system

import (
	"context"
	"os"
	"strings"
	"testing"
)

// ApplyFirewall 中途写 uci 失败:要发 uci revert firewall 撤掉暂存改动,并把旧的
// firewall-startup.conf 恢复回来,不能留下半套规则或指向新规则的启动文件。
func TestApplyFirewallFailureRevertsStagingAndStartup(t *testing.T) {
	f := newFakeFirewall()
	startup := t.TempDir() + "/firewall-startup.conf"
	if err := os.WriteFile(startup, []byte("old-startup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, name string, args ...string) (RunResult, error) {
		joined := strings.Join(args, " ")
		if name == "uci" && strings.Contains(joined, "set firewall.openbox_dns.proto=") {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			return RunResult{Code: 1, Stderr: "I/O error"}, nil
		}
		return f.run(ctx, name, args...)
	}
	s := &Services{Kind: InitOpenWrt, Run: run}
	_, err := s.ApplyFirewall(context.Background(), FirewallSpec{PanelPort: 2026, StartupFile: startup})
	if err == nil || !strings.Contains(err.Error(), "I/O error") {
		t.Fatalf("应当返回写入失败: %v calls=%v", err, f.calls)
	}
	reverted := false
	for _, c := range f.calls {
		if strings.Contains(c, "uci -q revert firewall") {
			reverted = true
		}
		if strings.Contains(c, "/etc/init.d/firewall reload") {
			t.Fatalf("写失败时不该 reload: %v", f.calls)
		}
	}
	if !reverted {
		t.Fatalf("应 revert firewall 暂存区: %v", f.calls)
	}
	if b, rerr := os.ReadFile(startup); rerr != nil || string(b) != "old-startup\n" {
		t.Fatalf("旧 startup 文件应恢复: %q err=%v", b, rerr)
	}
}
