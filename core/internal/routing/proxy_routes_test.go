package routing

import (
	"encoding/json"
	"testing"
)

func TestBuildRouteSubscriptionProxyRoutes(t *testing.T) {
	route, _ := BuildRoute(nil, "/rs", RouteOptions{
		DirectHosts: &DirectHosts{Domains: []string{"direct.example.com"}},
		KnownOutbounds: map[string]bool{
			"direct": true, "block": true, "组A": true,
		},
		SubscriptionProxyRoutes: []SubscriptionProxyRoute{
			{Outbound: "组A", Domains: []string{"sub.example.com"}, Cidrs: []string{"192.0.2.10/32"}},
			{Outbound: "不存在", Domains: []string{"skip.example.com"}},
			{Outbound: "direct", Domains: []string{"skip2.example.com"}},
			{Outbound: "组A", Domains: []string{}, Cidrs: []string{}},
		},
	})
	rules, _ := route["rules"].([]any)
	proxyIdx, directIdx := -1, -1
	var proxyRule map[string]any
	for i, r := range rules {
		m, _ := r.(map[string]any)
		if m == nil {
			continue
		}
		if out, _ := m["outbound"].(string); out == "direct" {
			if ds, _ := m["domain"].([]string); len(ds) == 1 && ds[0] == "direct.example.com" {
				directIdx = i
			}
		}
		if out, _ := m["outbound"].(string); out == "组A" {
			proxyIdx = i
			proxyRule = m
		}
		if out, _ := m["outbound"].(string); out == "不存在" {
			t.Fatalf("未知出口的代理规则不应写进配置: %v", m)
		}
	}
	if proxyIdx < 0 || directIdx < 0 || proxyIdx <= directIdx {
		t.Fatalf("代理出口规则应在直连规则之后: direct=%d proxy=%d rules=%v", directIdx, proxyIdx, rules)
	}
	b, _ := json.Marshal(proxyRule)
	if string(b) != `{"domain":["sub.example.com"],"ip_cidr":["192.0.2.10/32"],"outbound":"组A"}` {
		t.Fatalf("代理规则形状不对: %s", b)
	}
}

func TestMihomoTargetRulesSubscriptionProxyRoutes(t *testing.T) {
	args := map[string]any{
		"routing":   map[string]any{"policies": []any{}, "fallbackDefault": "direct"},
		"providers": map[string]any{},
		"ruleLists": map[string]any{},
		"targets": map[string]any{
			"direct": "DIRECT", "block": "REJECT", "组A": "组A", "其他": "其他",
		},
		"subscriptionProxyRoutes": []any{
			map[string]any{"outbound": "组A", "domains": []string{"sub.example.com"}, "cidrs": []string{"192.0.2.10/32"}},
			map[string]any{"outbound": "不存在", "domains": []string{"skip.example.com"}},
		},
	}
	r, err := MihomoTargetRules(args)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DOMAIN,sub.example.com,组A",
		"AND,((NOT,((DOMAIN-REGEX,^.+$))),(IP-CIDR,192.0.2.10/32,no-resolve)),组A",
	}
	found := map[string]bool{}
	for _, rule := range r.Rules {
		found[rule] = true
	}
	for _, w := range want {
		if !found[w] {
			t.Fatalf("缺少规则 %q: %v", w, r.Rules)
		}
	}
	for _, rule := range r.Rules {
		if rule == "DOMAIN,skip.example.com,不存在" {
			t.Fatalf("未知出口的规则不应生成: %v", r.Rules)
		}
	}
}
