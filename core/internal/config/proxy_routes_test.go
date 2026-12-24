package config

import (
	"testing"
)

func TestBuildDetailedSubscriptionProxyRoutes(t *testing.T) {
	extra := `"subscriptions":[{"id":"s1","proxyOutbound":"A","directSubscription":false,"url":"https://sub.example.com/a"}]`
	res := bhMust(t, bhArgs(extra, sk("A", "1.2.3.4", 1080)))
	route := bhCfg(res)["route"].(map[string]any)
	rules, _ := route["rules"].([]any)
	found := false
	for _, r := range rules {
		m, _ := r.(map[string]any)
		if m == nil || m["outbound"] != "A" {
			continue
		}
		if ds, ok := m["domain"].([]any); ok && len(ds) == 1 && ds[0] == "sub.example.com" {
			found = true
		}
	}
	if !found {
		t.Fatalf("订阅代理出口规则未生成: %v", rules)
	}
}
