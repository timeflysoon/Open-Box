package routing

import (
	"reflect"
	"strings"
	"testing"
)

// 511 的目标覆写(routing.targetOverrides):normalize 保留合法项(域名小写去尾点 / IP 规范写法),丢非法项。
func TestNormalizeTargetOverrides(t *testing.T) {
	conf := normalizeRouting(obj{"targetOverrides": []any{
		obj{"target": "EXAMPLE.COM.", "policyId": "p1"},
		obj{"target": "1.2.3.4", "policyId": "p2"},
		obj{"target": "::1", "policyId": "p3"},
		obj{"target": "10.0.0.0/8", "policyId": "p4"},   // CIDR 不算
		obj{"target": "bad_host.com", "policyId": "p5"}, // 下划线不算
		obj{"target": 5, "policyId": "p6"},
		obj{"target": "x.com"}, // 缺 policyId
		"not-object",
	}})
	want := []TargetOverride{{"example.com", "p1"}, {"1.2.3.4", "p2"}, {"::1", "p3"}}
	if !reflect.DeepEqual(conf.TargetOverrides, want) {
		t.Fatalf("TargetOverrides = %#v,想要 %#v", conf.TargetOverrides, want)
	}
}

// BuildRoute:目标覆写按列表顺序排在站点集规则之前;域名出普通 outbound 规则,IP 出带 noDomain 前提的 logical 规则。
func TestBuildRouteTargetOverrides(t *testing.T) {
	routing := obj{
		"policies": []any{obj{"id": "g", "name": "Google", "default": "proxy", "rulesets": []any{"geosite-google"}}},
		"targetOverrides": []any{
			obj{"target": "example.com", "policyId": "g"},
			obj{"target": "1.2.3.4", "policyId": "g"},
			obj{"target": "zzz.com", "policyId": "missing"}, // 站点集不存在 → 不出规则
		},
	}
	route, _ := BuildRoute(routing, "/rs", RouteOptions{DNSMode: "hijack", DirectTag: "direct", BlockTag: "block"})
	rules, _ := route["rules"].([]any)
	idxDomain, idxIP, idxPolicy := -1, -1, -1
	for i, r := range rules {
		s := jstr(r)
		switch {
		case s == `{"domain":["example.com"],"outbound":"Google"}`:
			idxDomain = i
		case strings.Contains(s, `"ip_cidr":["1.2.3.4/32"]`) && strings.Contains(s, `"outbound":"Google"`) && strings.Contains(s, `"type":"logical"`):
			idxIP = i
		case s == `{"outbound":"Google","rule_set":["geosite-google"]}`:
			idxPolicy = i
		case strings.Contains(s, "zzz.com"):
			t.Fatalf("未知站点集的目标覆写不该出规则: %s", s)
		}
	}
	if idxDomain < 0 || idxIP != idxDomain+1 || idxPolicy <= idxIP {
		t.Fatalf("覆写规则顺序不对: domain=%d ip=%d policy=%d", idxDomain, idxIP, idxPolicy)
	}
}

// 非法 ipCidr:511 的文案,在生成配置时冒出来。
func TestValidatePolicyIPCIDR(t *testing.T) {
	good := obj{"policies": []any{obj{"id": "a", "name": "A", "ipCidr": []any{"1.2.3.4/32", "::1/128", "10.0.0.5"}}}}
	if err := ValidatePolicyIPCIDR(good); err != nil {
		t.Fatalf("合法 ipCidr 不该报错: %v", err)
	}
	bad := obj{"policies": []any{obj{"id": "a", "name": "A", "ipCidr": []any{"not-an-ip"}}}}
	if err := ValidatePolicyIPCIDR(bad); err == nil || err.Error() != "无效的目标 IP 网段: not-an-ip" {
		t.Fatalf("err = %v", err)
	}
}
