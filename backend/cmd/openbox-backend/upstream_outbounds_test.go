package main

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/dnstest"
)

func TestUpstreamOutboundsChainAndDNS(t *testing.T) {
	cfg := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "国外", "default": "节点B", "outbounds": []any{"节点B", "直连"}},
			map[string]any{"type": "direct", "tag": "直连"},
			map[string]any{"type": "selector", "tag": "链上游组", "default": "节点A", "outbounds": []any{"节点A"}},
			map[string]any{"type": "http", "tag": "节点B", "server": "b.example", "detour": "链上游组",
				"domain_resolver": map[string]any{"server": "dns-sub-1", "strategy": "prefer_ipv4"}},
			map[string]any{"type": "http", "tag": "节点A", "server": "a.example",
				"domain_resolver": "dns-sub-1"},
		},
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
				map[string]any{"type": "udp", "tag": "dns-sub-1", "server": "8.8.8.8"},
			},
		},
	}
	got, err := upstreamOutbounds(cfg, "国外", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Via != "节点B" || len(got.Outbounds) != 2 {
		t.Fatalf("got=%+v", got)
	}
	first := got.Outbounds[0].(map[string]any)
	second := got.Outbounds[1].(map[string]any)
	if first["tag"] != "节点B" || first["detour"] != "节点A" {
		t.Errorf("首跳 detour 应指向下一跳节点 tag: %v", first)
	}
	if second["tag"] != "节点A" {
		t.Errorf("第二跳: %v", second)
	}
	if _, has := second["detour"]; has {
		t.Errorf("末跳不该有 detour: %v", second)
	}
	if len(got.DNSServers) != 1 {
		t.Fatalf("DNS 解析器应只带节点引用的那份: %v", got.DNSServers)
	}
	if srv := got.DNSServers[0].(map[string]any); srv["tag"] != "dns-sub-1" || srv["server"] != "8.8.8.8" {
		t.Errorf("DNS 解析器: %v", srv)
	}
}

func TestUpstreamOutboundsLiveSelections(t *testing.T) {
	cfg := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "国外", "default": "直连", "outbounds": []any{"直连", "节点B"}},
			map[string]any{"type": "direct", "tag": "直连"},
			map[string]any{"type": "http", "tag": "节点B", "server": "b.example"},
		},
	}
	// 内核此刻的选中项覆盖生成配置里的 default(国外默认直连,此刻选了节点B)
	got, err := upstreamOutbounds(cfg, "国外", map[string]string{"国外": "节点B"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Via != "节点B" || len(got.Outbounds) != 1 || got.Outbounds[0].(map[string]any)["tag"] != "节点B" {
		t.Fatalf("got=%+v", got)
	}
}

func TestUpstreamOutboundsErrors(t *testing.T) {
	cfg := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "组", "default": "直连", "outbounds": []any{"直连"}},
			map[string]any{"type": "direct", "tag": "直连"},
		},
	}
	if _, err := upstreamOutbounds(cfg, "组", nil); err == nil || !strings.Contains(err.Error(), "不是可以测的节点") {
		t.Errorf("落到直连应报不是可测节点: %v", err)
	}
	if _, err := upstreamOutbounds(cfg, "不存在", nil); err == nil || !strings.Contains(err.Error(), "上游「不存在」此刻落在「不存在」") {
		t.Errorf("未知 tag: %v", err)
	}
	// 8 层链式代理还没走完 → 嵌套太深
	cfg2 := map[string]any{"outbounds": []any{}}
	list := cfg2["outbounds"].([]any)
	for i := 0; i < 9; i++ {
		tag := "c" + string(rune('0'+i))
		next := "c" + string(rune('0'+i+1))
		ob := map[string]any{"type": "http", "tag": tag}
		if i < 8 {
			ob["detour"] = next
		}
		list = append(list, ob)
	}
	cfg2["outbounds"] = list
	if _, err := upstreamOutbounds(cfg2, "c0", nil); err == nil || err.Error() != "上游的链式代理嵌套太深" {
		t.Errorf("超过 8 层: %v", err)
	}
}

// 确认返回类型不为 nil(编译期约束)
var _ = dnstest.ProxySet{}
