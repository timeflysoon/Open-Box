package system

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestDNSTransitionRulesOnlyForHijack(t *testing.T) {
	if got := DNSTransitionRules(map[string]any{"dns": map[string]any{"mode": "dnsmasq"}}, []string{"br-lan"}); got != "" {
		t.Fatalf("dnsmasq 模式不该装过渡表: %s", got)
	}
	if got := DNSTransitionRules(map[string]any{"dns": map[string]any{"mode": "off"}}, []string{"br-lan"}); got != "" {
		t.Fatalf("off 模式不该装过渡表: %s", got)
	}
	if got := DNSTransitionRules(map[string]any{"dns": map[string]any{"mode": "hijack"}}, nil); got != "" {
		t.Fatalf("没有 LAN 接口时不装过渡表: %s", got)
	}
	prof := map[string]any{
		"dns": map[string]any{"mode": "hijack"},
		"clientRoutes": []any{
			map[string]any{"enabled": true, "bypass": true, "sources": []any{"192.168.2.50"}},
		},
	}
	got := DNSTransitionRules(prof, []string{"br-lan", "eth0.2"})
	for _, want := range []string{
		"table inet " + DNSTransitionTable,
		"iifname != { \"br-lan\", \"eth0.2\" } return",
		"th dport != 53 return",
		"ip saddr { 192.168.2.50 } meta l4proto { tcp, udp } th dport 53 return",
		"counter drop",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺 %q:\n%s", want, got)
		}
	}
}

type fakeNftRunner struct {
	calls       []string
	checkCode   int
	checkErr    string
	applyCode   int
	applyErr    string
	deleteCode  int
	deleteErr   string
	listCode    int
	continueCtx bool
}

func (f *fakeNftRunner) run(ctx context.Context, name string, args ...string) (RunResult, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if name != "nft" {
		return RunResult{Code: 127}, nil
	}
	joined := strings.Join(args, " ")
	switch {
	case strings.HasPrefix(joined, "-c -f "):
		return RunResult{Code: f.checkCode, Stderr: f.checkErr}, nil
	case strings.HasPrefix(joined, "-f "):
		if ctx.Err() != nil && !f.continueCtx {
			return RunResult{}, ctx.Err()
		}
		return RunResult{Code: f.applyCode, Stderr: f.applyErr}, nil
	case strings.HasPrefix(joined, "delete table "):
		if ctx.Err() != nil && !f.continueCtx {
			return RunResult{}, ctx.Err()
		}
		return RunResult{Code: f.deleteCode, Stderr: f.deleteErr}, nil
	case strings.HasPrefix(joined, "list table "):
		return RunResult{Code: f.listCode}, nil
	}
	return RunResult{Code: 0}, nil
}

func transitionGuardForTest(f *fakeNftRunner, dir string) *DNSTransitionGuard {
	return &DNSTransitionGuard{
		Exec: f.run,
		Profile: func(context.Context) (map[string]any, error) {
			return map[string]any{"dns": map[string]any{"mode": "hijack"}}, nil
		},
		LANIfaces: func() ([]string, error) {
			return []string{"br-lan"}, nil
		},
		Dir:    dir,
		HasNft: func() bool { return true },
	}
}

func TestDNSTransitionGuardCheckError(t *testing.T) {
	f := &fakeNftRunner{checkCode: 1, checkErr: "syntax error"}
	// 任意存在目录:这里只需要写 check 文件;用 t.TempDir 由调用方注入更稳。
	g := transitionGuardForTest(f, t.TempDir())
	err := g.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "内核切换 DNS 防泄露规则未通过校验") {
		t.Fatalf("校验失败应报错: %v", err)
	}
}

func TestDNSTransitionGuardRunAppliesAndCleansUp(t *testing.T) {
	f := &fakeNftRunner{deleteCode: 1, listCode: 1} // delete 返回 1 但 list 也 1 = 表已不在
	g := transitionGuardForTest(f, t.TempDir())
	ran := false
	if err := g.Run(context.Background(), func(ctx context.Context) error {
		ran = true
		return errors.New("inner")
	}); err == nil || !strings.Contains(err.Error(), "inner") {
		t.Fatalf("应保留内部错误: %v", err)
	}
	if !ran {
		t.Fatal("fn 应执行")
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, "nft -c -f ") || !strings.Contains(joined, "nft -f ") ||
		!strings.Contains(joined, "nft delete table inet "+DNSTransitionTable) {
		t.Fatalf("调用序列不对:\n%s", joined)
	}
}

func TestDNSTransitionGuardRunCleanupFailure(t *testing.T) {
	f := &fakeNftRunner{deleteCode: 1, deleteErr: "busy", listCode: 0} // 表还在
	g := transitionGuardForTest(f, t.TempDir())
	err := g.Run(context.Background(), func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "无法清理内核切换 DNS 防泄露规则") {
		t.Fatalf("清理失败应报错: %v", err)
	}
}

func TestDNSTransitionGuardRunCancelledContextStillCleansUp(t *testing.T) {
	f := &fakeNftRunner{deleteCode: 1, listCode: 1, continueCtx: true}
	g := transitionGuardForTest(f, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	err := g.Run(ctx, func(context.Context) error {
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应返回取消错误: %v", err)
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, "nft delete table inet "+DNSTransitionTable) {
		t.Fatalf("取消后仍应清理过渡表:\n%s", joined)
	}
}
