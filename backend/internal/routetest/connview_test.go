package routetest

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// mihomo 的 rule 只有类型名,内容在 rulePayload 里;界面要看到 `类型(内容)`(上游 v0.1.511 的口径)。
func TestMihomoRuleText(t *testing.T) {
	for _, c := range []struct {
		rule, payload, want string
		noDomain            bool
	}{
		{"RuleSet", "geosite-cn", "RuleSet(geosite-cn)", false},
		{"Domain", "speed.cloudflare.com", "Domain(speed.cloudflare.com)", false},
		{"IPCIDR", "198.19.0.0/16", "IPCIDR(198.19.0.0/16)", false},
		{"Match", "", "Match", false},
		{"GeoIP", "cn", "GeoIP(cn)", false},
		// 逻辑规则:去掉「只管没有域名的连接」那段前提,只留真正的条件
		{
			"AND", "((NOT,(!(DomainRegex,^.+$))) && (RuleSet,geoip-cloudflare))",
			"RuleSet(geoip-cloudflare)", true,
		},
		// 没有整段外层括号的写法(配置里的原始写法)同样能认:前提去掉,留一条条件
		{
			"AND", "(NOT,((DOMAIN-REGEX,^.+$))) && (RULE-SET,geosite-cn)",
			"RULE-SET(geosite-cn)", true,
		},
		// 两条真条件都在:不猜是哪条,只说类型
		{"AND", "((Network,udp) && (DstPort,443))", "AND", false},
		{"OR", "((Domain,a.com) || (Domain,b.com))", "OR", false},
		// 认不出的表达式不编
		{"FOO", "(((", "FOO", false},
	} {
		got, noDomain := mihomoRuleText(c.rule, c.payload)
		if got != c.want || noDomain != c.noDomain {
			t.Errorf("mihomoRuleText(%q,%q) = %q,%v; want %q,%v", c.rule, c.payload, got, noDomain, c.want, c.noDomain)
		}
	}
}

// ViewOf 在 mihomo 下:真实目标 IP 从 remoteDestination 补、内置出站换成配置里的名字。
func TestViewOfMihomoShape(t *testing.T) {
	conn := &singbox.KernelConn{
		ID: "1", Chains: []string{"DIRECT", "国内"}, Rule: "RuleSet", RulePayload: "geosite-cn",
		RemoteDestIP: "223.109.82.212",
	}
	v, ok := ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true, Direct: "直连", Block: "拒绝"})
	if !ok {
		t.Fatal("应该整理出视图")
	}
	if v.Rule != "RuleSet(geosite-cn)" {
		t.Errorf("rule = %q", v.Rule)
	}
	if v.DestinationIP != "223.109.82.212" {
		t.Errorf("destinationIP = %q", v.DestinationIP)
	}
	if len(v.Chains) != 2 || v.Chains[0] != "国内" || v.Chains[1] != "直连" {
		t.Errorf("chains = %v", v.Chains)
	}
	if v.ViaProxy {
		t.Error("出口是 DIRECT,不算走代理")
	}
}

// 拒绝规则:mihomo 记的是 REJECT,界面写成配置里的「拒绝」;sing-box 那边名字本来就在配置里,不动。
func TestViewOfRejectChainName(t *testing.T) {
	conn := &singbox.KernelConn{
		ID: "1", Chains: []string{"REJECT"}, Rule: "IPCIDR", RulePayload: "198.19.0.0/16", DestIP: "198.19.0.1",
	}
	v, _ := ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true, Direct: "直连", Block: "拒绝"})
	if len(v.Chains) != 1 || v.Chains[0] != "拒绝" {
		t.Errorf("chains = %v", v.Chains)
	}
	if v.DestinationIP != "198.19.0.1" {
		t.Errorf("destinationIP = %q", v.DestinationIP)
	}
	// sing-box:链里的名字就是配置里的名字,原样(没有 DIRECT 这种内核内置名)
	conn.Chains = []string{"拒绝"}
	v, _ = ViewOf(conn, []string{"直连"}, ViewConfig{})
	if len(v.Chains) != 1 || v.Chains[0] != "拒绝" {
		t.Errorf("chains = %v", v.Chains)
	}
}

// 「只管没有域名的连接」这条前提只看规则内容本身:内核给的规则里带着那层 AND 才算(上游 v0.1.511
// 就是这个口径 —— 同一个 IP 目标,geoip 规则集那条标 noDomain、开头的 198.19.0.0/16 REJECT 不标)。
func TestViewOfMihomoNoDomain(t *testing.T) {
	conn := &singbox.KernelConn{
		ID:     "1",
		Chains: []string{"国外", "所有-手动", "node"}, Rule: "AND", DestIP: "1.1.1.1",
		RulePayload: "((NOT,(!(DomainRegex,^.+$))) && (RuleSet,geoip-cloudflare))",
	}
	v, _ := ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true, Direct: "直连", Block: "拒绝"})
	if !v.NoDomain || v.Rule != "RuleSet(geoip-cloudflare)" {
		t.Errorf("带无域名前提的规则集应该标 noDomain:%+v", v)
	}
	// 域名规则不算
	conn.Rule, conn.RulePayload, conn.Host = "RuleSet", "geosite-cn", ""
	v, _ = ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true})
	if v.NoDomain {
		t.Errorf("域名规则不该标 noDomain:%+v", v)
	}
	// 没套那层前提的 IP 规则也不算(上游 config 里 198.19.0.0/16 这条就是裸的 no-resolve)
	conn.Rule, conn.RulePayload = "IPCIDR", "198.19.0.0/16"
	v, _ = ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true})
	if v.NoDomain || v.Rule != "IPCIDR(198.19.0.0/16)" {
		t.Errorf("裸的 IP-CIDR 不该标 noDomain:%+v", v)
	}
	// 真带前提的 IP 规则要标
	conn.Rule, conn.RulePayload = "AND", "((NOT,(!(DomainRegex,^.+$))) && (IPCIDR,1.1.1.1/32))"
	v, _ = ViewOf(conn, []string{"DIRECT"}, ViewConfig{Mihomo: true})
	if !v.NoDomain || v.Rule != "IPCIDR(1.1.1.1/32)" {
		t.Errorf("带前提的 IP-CIDR 应该标 noDomain:%+v", v)
	}
}

func TestViewOfUnlockDisplayCleanup(t *testing.T) {
	meta := map[string]any{
		"unlockDerived": map[string]any{
			"__uf:all-auto:6b0d6a9a": map[string]any{"sourceGroupTag": "所有-自动", "filter": []string{"chatgpt"}, "failClosed": false},
		},
		"policyUnlockBindings": map[string]any{
			"AI": map[string]any{"execTag": "__uf:p:policy-ai", "derivedTag": "__uf:all-auto:6b0d6a9a", "logicalTarget": "所有-自动", "effectiveOutbound": "__uf:all-auto:6b0d6a9a"},
		},
	}
	conn := &singbox.KernelConn{Chains: []string{"hk-01", "__uf:all-auto:6b0d6a9a", "__uf:p:policy-ai"}, Rule: "rule_set=geosite-ai"}
	v, ok := ViewOf(conn, nil, ViewConfig{UnlockMeta: meta})
	if !ok || strings.Join(v.Chains, ",") != "AI,所有-自动,hk-01" {
		t.Fatalf("active chains = %v", v.Chains)
	}
	if v.Owner == nil || v.Owner.Kind != "policy" || v.Owner.Name != "AI" || !v.ViaProxy {
		t.Fatalf("active owner/via = %+v %v", v.Owner, v.ViaProxy)
	}

	blocked := &singbox.KernelConn{Chains: []string{"__uf:block", "__uf:p:policy-ai"}, Rule: "rule_set=geosite-ai"}
	v, ok = ViewOf(blocked, nil, ViewConfig{UnlockMeta: meta})
	if !ok || strings.Join(v.Chains, ",") != "AI,__uf:block" {
		t.Fatalf("blocked chains = %v", v.Chains)
	}
	if v.Owner == nil || v.Owner.Name != "AI" || v.ViaProxy {
		t.Fatalf("blocked owner/via = %+v %v", v.Owner, v.ViaProxy)
	}
}
