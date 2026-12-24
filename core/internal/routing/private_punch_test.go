package routing

import (
	"reflect"
	"strings"
	"testing"
)

func TestPrivatePolicyPunchCIDRs(t *testing.T) {
	conf := normalizeRouting(obj{
		"policies": []any{
			obj{"id": "p1", "name": "内网", "default": "proxy", "ipCidr": []any{
				"192.168.0.0/16", "8.8.8.0/24", "10.10.0.0/16", "100.64.0.0/10",
			}},
		},
		"targetOverrides": []any{
			obj{"target": "192.168.1.5", "policyId": "p1"},
			obj{"target": "example.com", "policyId": "p1"},
			obj{"target": "10.1.2.3", "policyId": "missing"},
		},
	})
	got := privatePolicyPunchCIDRs(conf, []string{"192.168.2.0/24"})
	want := []string{
		"192.168.1.5/32",
		"192.168.0.0/23", "192.168.3.0/24", "192.168.4.0/22", "192.168.8.0/21",
		"192.168.16.0/20", "192.168.32.0/19", "192.168.64.0/18", "192.168.128.0/17",
		"10.10.0.0/16", "100.64.0.0/10",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("punch CIDRs = %v\nwant %v", got, want)
	}

	// TUN v4/v6、回环、链路本地受保护;公网段不挖。
	conf2 := normalizeRouting(obj{
		"policies": []any{obj{"id": "a", "name": "A", "default": "direct", "ipCidr": []any{
			"172.16.0.0/12", "fc00::/7", "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10", "8.8.8.0/24",
		}}},
	})
	punch := privatePolicyPunchCIDRs(conf2, nil)
	has := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	if has(punch, "172.19.0.0/30") || !has(punch, "172.19.0.4/30") {
		t.Fatalf("172.19.0.0/30 应受保护: %v", punch)
	}
	if has(punch, "fdfe:dcba:9876::/126") || !has(punch, "fc00::/8") {
		t.Fatalf("TUN v6 应受保护且 fc00::/8 保留: %v", punch)
	}
	for _, public := range []string{"8.8.8.0/24", "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10"} {
		if has(punch, public) {
			t.Fatalf("非私网候选不应挖: %s in %v", public, punch)
		}
	}

	// 宽网段也保护本机 LAN、TUN、回环、链路本地与组播。
	broad := privatePolicyPunchCIDRs(normalizeRouting(obj{
		"policies": []any{obj{"id": "all", "name": "All", "default": "proxy", "ipCidr": []any{"0.0.0.0/0", "::/0"}}},
	}), []string{"192.168.2.0/24"})
	for _, protected := range []string{
		"192.168.2.0/24", "172.19.0.0/30", "fdfe:dcba:9876::/126",
		"127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10", "224.0.0.0/4", "ff00::/8",
	} {
		for _, c := range broad {
			if cidrsOverlapForTest(c, protected) {
				t.Fatalf("宽网段不应挖掉受保护段 %s: %s in %v", protected, c, broad)
			}
		}
	}
	if out := privatePolicyPunchCIDRs(normalizeRouting(obj{
		"policies": []any{obj{"id": "a", "name": "A", "default": "direct", "ipCidr": []any{"8.8.8.0/24"}}},
	}), nil); len(out) != 0 {
		t.Fatalf("公网段不该挖: %v", out)
	}
}

func cidrsOverlapForTest(a, b string) bool {
	ap, ok1 := punchPrefix(a)
	bp, ok2 := punchPrefix(b)
	return ok1 && ok2 && ap.Overlaps(bp)
}

func TestBuildRoutePrivatePolicyPunch(t *testing.T) {
	routing := obj{
		"policies":        []any{obj{"id": "p", "name": "Proxy", "default": "proxy", "ipCidr": []any{"10.10.0.0/16", "192.168.1.0/24"}}},
		"targetOverrides": []any{obj{"target": "10.20.0.5", "policyId": "p"}},
	}
	route, _ := BuildRoute(routing, "/rs", RouteOptions{DNSMode: "hijack", DirectTag: "direct", BlockTag: "block"})
	rules, _ := route["rules"].([]any)
	found := ""
	for _, r := range rules {
		s := jstr(r)
		if strings.Contains(s, `"ip_is_private":true`) {
			found = s
		}
	}
	want := `{"mode":"and","outbound":"direct","rules":[{"ip_is_private":true},{"invert":true,"ip_cidr":["10.20.0.5/32","10.10.0.0/16","192.168.1.0/24"]}],"type":"logical"}`
	if found != want {
		t.Fatalf("ip_is_private 规则 = %s\nwant %s", found, want)
	}

	// 没有候选时保持原来的简单规则。
	plain, _ := BuildRoute(obj{}, "/rs", RouteOptions{DNSMode: "hijack", DirectTag: "direct", BlockTag: "block"})
	found = ""
	for _, r := range plain["rules"].([]any) {
		if s := jstr(r); strings.Contains(s, `"ip_is_private":true`) {
			found = s
		}
	}
	if found != `{"ip_is_private":true,"outbound":"direct"}` {
		t.Fatalf("无策略时 ip_is_private = %s", found)
	}

	// 本机 localSubnets 不被挖掉。
	route2, _ := BuildRoute(routing, "/rs", RouteOptions{DNSMode: "hijack", DirectTag: "direct", BlockTag: "block", LocalSubnets: []string{"10.10.0.0/24"}})
	found = ""
	for _, r := range route2["rules"].([]any) {
		if s := jstr(r); strings.Contains(s, `"ip_is_private":true`) {
			found = s
		}
	}
	if strings.Contains(found, `"10.10.0.0/24"`) || !strings.Contains(found, `"10.10.1.0/24"`) {
		t.Fatalf("localSubnets 应受保护: %s", found)
	}
}

func TestMihomoTargetRulesLocalSubnetsAndTargetOverride(t *testing.T) {
	args := mustJSON(t, `{
	  "routing": {
	    "policies": [{"id":"p","name":"Proxy","default":"proxy","ipCidr":["10.10.0.0/16"]}],
	    "targetOverrides": [{"target":"10.20.0.5","policyId":"p"}],
	    "fallbackDefault": "direct"
	  },
	  "providers": {}, "ruleLists": {},
	  "targets": {"direct":"DIRECT","Proxy":"Proxy","其他":"其他"},
	  "localSubnets": ["10.10.0.0/24"]
	}`)
	r, err := MihomoTargetRules(args)
	if err != nil {
		t.Fatal(err)
	}
	lan := ""
	for _, rule := range r.Rules {
		if strings.HasPrefix(rule, "AND,((GEOIP,lan,no-resolve)") {
			lan = rule
		}
	}
	if !strings.Contains(lan, "(NOT,((IP-CIDR,10.20.0.5/32,no-resolve)))") ||
		!strings.Contains(lan, "(NOT,((IP-CIDR,10.10.1.0/24,no-resolve)))") ||
		strings.Contains(lan, "10.10.0.0/24") {
		t.Fatalf("GEOIP,lan 规则不对: %s", lan)
	}
}
