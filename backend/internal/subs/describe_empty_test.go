package subs

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestDescribeEmptyGroupsReasons(t *testing.T) {
	got := describeEmpty(&sub.Result{Format: "clash", Skipped: []sub.Skipped{
		{Type: "vless", Reason: "unsupported-transport", Detail: "unsupported transport: xhttp"},
		{Type: "vless", Reason: "unsupported-transport", Detail: "unsupported transport: xhttp"},
		{Type: "ss", Reason: "unsupported-plugin", Detail: "shadow-tls"},
		{Type: "trojan", Reason: "invalid"},
	}})
	for _, want := range []string{"2 个 vless（XHTTP 传输", "1 个 ss（shadow-tls 插件不支持）", "1 个 trojan（链接或字段写法不对）"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q: %s", want, got)
		}
	}
}

func TestDescribeEmptyUnknownUsesUnrecognizedMessage(t *testing.T) {
	for _, format := range []string{"", "unknown"} {
		got := describeEmpty(&sub.Result{Format: format})
		if got != sub.ErrUnrecognized.Error() {
			t.Fatalf("format=%q got=%q", format, got)
		}
		if !strings.Contains(got, "网页订阅认证") || !strings.Contains(got, "同一出口 IP") {
			t.Fatalf("缺少 526 认证提示: %s", got)
		}
	}
}
