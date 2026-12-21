package latency

import (
	"fmt"
	"testing"
)

// 511 / 462 api/node-latency.mjs upstreamOutbounds:上游落在链式代理上时顺着 detour 再落一层,
// 最多 8 层;超过报「上游的链式代理嵌套太深」。
func TestResolveProbeUpstream(t *testing.T) {
	cfg := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "所有-自动", "outbounds": []any{"A", "B"}, "default": "A"},
			map[string]any{"type": "selector", "tag": "上组", "outbounds": []any{"B"}, "default": "B"},
			map[string]any{"type": "direct", "tag": "直连"},
			map[string]any{"type": "trojan", "tag": "A", "detour": "上组"},
			map[string]any{"type": "trojan", "tag": "B"},
			map[string]any{"type": "trojan", "tag": "C", "detour": "上组"},
		},
	}
	chains := map[string]string{"A": "上组", "C": "上组"}

	if leaf, msg := resolveProbeUpstream(cfg, chains, "B"); msg != "" || leaf != "B" {
		t.Fatalf("直连节点: %q %q", leaf, msg)
	}
	if leaf, msg := resolveProbeUpstream(cfg, chains, "所有-自动"); msg != "" || leaf != "A" {
		t.Fatalf("组默认落到链式节点: %q %q", leaf, msg)
	}
	if leaf, msg := resolveProbeUpstream(cfg, chains, "A"); msg != "" || leaf != "A" {
		t.Fatalf("上游本身是链式节点: %q %q", leaf, msg)
	}
	if _, msg := resolveProbeUpstream(cfg, chains, "直连"); msg != "上游「直连」此刻落在「直连」,不是可以测的节点" {
		t.Fatalf("内置出口不是可测节点: %q", msg)
	}
	if _, msg := resolveProbeUpstream(cfg, chains, "不存在"); msg != "上游「不存在」此刻落在「不存在」,不是可以测的节点" {
		t.Fatalf("不存在: %q", msg)
	}

	// 成环的链式节点(核心可能把它从配置里剔了,但档案里还有)仍按链往下落,直到 8 层报嵌套太深。
	cyc := map[string]string{"X": "Y", "Y": "X"}
	if _, msg := resolveProbeUpstream(map[string]any{"outbounds": []any{}}, cyc, "X"); msg != "上游的链式代理嵌套太深" {
		t.Fatalf("成环: %q", msg)
	}

	// 循环最多跑 8 轮(每轮落一层,含最后落到的普通节点):7 个链式节点 + 末端节点合法,第 8 个链式节点就报嵌套太深。
	// 链名 c0→c1→…→cN→节点 leaf。
	build := func(n int) map[string]any {
		obs := []any{map[string]any{"type": "trojan", "tag": "leaf"}}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("c%d", i)
			up := "leaf"
			if i+1 < n {
				up = fmt.Sprintf("c%d", i+1)
			}
			obs = append(obs, map[string]any{"type": "trojan", "tag": name, "detour": up})
		}
		return map[string]any{"outbounds": obs}
	}
	if leaf, msg := resolveProbeUpstream2(build(7), "c0"); msg != "" || leaf != "c0" {
		t.Fatalf("7 个链式节点(8 轮)应合法: %q %q", leaf, msg)
	}
	if _, msg := resolveProbeUpstream2(build(8), "c0"); msg != "上游的链式代理嵌套太深" {
		t.Fatalf("8 个链式节点(9 轮)应报太深: %q", msg)
	}
}

func resolveProbeUpstream2(cfg map[string]any, upstream string) (string, string) {
	return resolveProbeUpstream(cfg, chainProxyUpstreams(map[string]any{
		"chainProxies": chainProxiesFromCfg(cfg),
	}), upstream)
}

// chainProxiesFromCfg 把上面 build 出来的链式节点还原成档案里的 chainProxies 形状。
func chainProxiesFromCfg(cfg map[string]any) []any {
	out := []any{}
	list, _ := cfg["outbounds"].([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		tag, _ := m["tag"].(string)
		detour, _ := m["detour"].(string)
		if detour == "" {
			continue
		}
		out = append(out, map[string]any{
			"id": tag, "enabled": true, "name": tag, "link": "trojan://pw@example.com:443", "upstream": detour,
		})
	}
	return out
}

func TestChainProxyUpstreamsSkipsDisabledAndInvalid(t *testing.T) {
	prof := map[string]any{"chainProxies": []any{
		map[string]any{"enabled": false, "name": "停", "upstream": "U", "link": "trojan://pw@example.com:443"},
		map[string]any{"enabled": true, "name": "坏", "upstream": "U", "link": "not a link"},
		map[string]any{"enabled": true, "name": " 好 ", "upstream": " U ", "link": "trojan://pw@example.com:443"},
	}}
	got := chainProxyUpstreams(prof)
	if len(got) != 1 || got["好"] != "U" {
		t.Fatalf("got=%v", got)
	}
}
