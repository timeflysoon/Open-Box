package hotswap

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func nodeDNSConfig(t *testing.T, servers, dnsRules, routeRules string, outbounds string) map[string]any {
	t.Helper()
	raw := `{"dns":{"servers":` + servers + `,"rules":` + dnsRules + `},"outbounds":` + outbounds + `,"route":{"rules":` + routeRules + `}}`
	return mustJSON(t, raw)
}

func TestNodeDNSRetireCompare(t *testing.T) {
	deployed := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"},{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"},{"type":"udp","tag":"dns-sub-r1-bootstrap","server":"1.1.1.1"}]`,
		`[]`,
		`[]`,
		`[{"tag":"node-1","type":"trojan","server":"node.example","domain_resolver":"dns-sub-r1"},{"tag":"direct","type":"direct"}]`)
	retired := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"}]`,
		`[]`,
		`[]`,
		`[{"tag":"direct","type":"direct"}]`)
	same := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"},{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"},{"type":"udp","tag":"dns-sub-r1-bootstrap","server":"1.1.1.1"}]`,
		`[]`,
		`[]`,
		`[{"tag":"node-1","type":"trojan","server":"node.example","domain_resolver":"dns-sub-r1"},{"tag":"direct","type":"direct"}]`)
	replacement := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"},{"type":"udp","tag":"dns-sub-r2","server":"119.29.29.29"}]`,
		`[]`,
		`[]`,
		`[{"tag":"node-1","type":"trojan","server":"node.example","domain_resolver":"dns-sub-r2"},{"tag":"direct","type":"direct"}]`)
	added := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"},{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"},{"type":"udp","tag":"dns-sub-r2","server":"119.29.29.29"}]`,
		`[]`,
		`[]`,
		`[{"tag":"node-1","type":"trojan","server":"node.example","domain_resolver":"dns-sub-r1"},{"tag":"node-2","type":"trojan","server":"node2.example","domain_resolver":"dns-sub-r2"},{"tag":"direct","type":"direct"}]`)

	if got := MissingDeployedDNSResolvers(deployed, same); len(got) != 0 {
		t.Fatalf("已有解析器不应算缺: %v", got)
	}
	if got := MissingDeployedDNSResolvers(deployed, replacement); !reflect.DeepEqual(got, []string{"dns-sub-r2"}) {
		t.Fatalf("新解析器应报缺失: %v", got)
	}
	if got := MissingDeployedDNSResolvers(deployed, added); !reflect.DeepEqual(got, []string{"dns-sub-r2"}) {
		t.Fatalf("多一个解析器应报新增的那个: %v", got)
	}
	if got := MissingDeployedDNSResolvers(deployed, retired); len(got) != 0 {
		t.Fatalf("纯退役不应缺解析器: %v", got)
	}

	if NodeDNSServersChanged(deployed, retired) {
		t.Fatal("只退役解析器不算节点 DNS 变化")
	}
	if NodeDNSServersChanged(deployed, same) {
		t.Fatal("同一解析器不算变化")
	}
	if !NodeDNSServersChanged(deployed, replacement) {
		t.Fatal("更换解析器应算变化")
	}
	if !NodeDNSServersChanged(deployed, added) {
		t.Fatal("新增解析器应算变化")
	}

	cleaned := WithoutRetiredNodeDNS(deployed, retired)
	servers, _ := cleaned["dns"].(map[string]any)["servers"].([]any)
	if len(servers) != 1 || serverTag(servers[0]) != "dns-direct" {
		t.Fatalf("退役主解析器和 bootstrap 都要从比较副本去掉: %v", servers)
	}
	if orig, _ := deployed["dns"].(map[string]any)["servers"].([]any); len(orig) != 3 {
		t.Fatalf("不应修改传入的 deployed: %v", orig)
	}
	// 清理后与 fresh 的 DNS 段完全一致;ConfigRestartKeys 不因退役报警。
	if keys := ConfigRestartKeys(deployed, retired); len(keys) != 0 {
		t.Fatalf("只退役节点 DNS 不应要求重启: %v", keys)
	}
	// 真正改动 DNS 基础字段仍要报。
	off := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"}]`,
		`[]`, `[]`, `[{"tag":"direct","type":"direct"}]`)
	off["dns"].(map[string]any)["final"] = "dns-direct"
	if keys := ConfigRestartKeys(deployed, off); len(keys) == 0 || strings.Join(keys, ",") != "dns" {
		t.Fatalf("DNS 其它字段变化应报 dns: %v", keys)
	}
}

func TestNodeDNSRetiredRulesStillHotReload(t *testing.T) {
	deployed := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"},{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"}]`,
		`[]`,
		`[{"domain":["old.example"],"outbound":"direct"}]`,
		`[{"tag":"node-1","type":"trojan","server":"node.example","domain_resolver":"dns-sub-r1"},{"tag":"direct","type":"direct"}]`)
	fresh := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"}]`,
		`[{"domain":["dns.example"],"server":"dns-direct"}]`,
		`[{"domain":["new.example"],"outbound":"direct"}]`,
		`[{"tag":"direct","type":"direct"}]`)
	routeChanged, dnsChanged, allowed := RuntimeRuleUpdate(deployed, fresh)
	if !allowed {
		t.Fatalf("退役节点 DNS 不应阻止其余规则热加载")
	}
	if !routeChanged || !dnsChanged {
		t.Fatalf("路线/DNS 规则确有改动: route=%v dns=%v", routeChanged, dnsChanged)
	}
	// 写回仍以 deployed 为基底,原解析器留在配置里供同进程重新启用复用。
	next := WithRuntimeRules(WithOutbounds(deployed, fresh), fresh, routeChanged, dnsChanged)
	raw, _ := json.Marshal(next)
	if !strings.Contains(string(raw), `"dns-sub-r1"`) {
		t.Fatalf("部署态 DNS 服务器应保留: %s", raw)
	}
	if !strings.Contains(string(raw), `"new.example"`) {
		t.Fatalf("新规则应写入: %s", raw)
	}
}

func TestNodeDNSReferencedFreshNotRetired(t *testing.T) {
	// fresh 的 dns.rules 或 route.rules 仍引用某个 deployed 节点解析器时,不把它当退役删掉。
	deployed := nodeDNSConfig(t,
		`[{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"},{"type":"local","tag":"dns-direct"}]`,
		`[{"domain":["keep.example"],"server":"dns-sub-r1"}]`,
		`[]`,
		`[{"tag":"direct","type":"direct"}]`)
	fresh := nodeDNSConfig(t,
		`[{"type":"local","tag":"dns-direct"}]`,
		`[{"domain":["keep.example"],"server":"dns-sub-r1"}]`,
		`[]`,
		`[{"tag":"direct","type":"direct"}]`)
	cleaned := WithoutRetiredNodeDNS(deployed, fresh)
	servers, _ := cleaned["dns"].(map[string]any)["servers"].([]any)
	if len(servers) != 2 {
		t.Fatalf("fresh 仍引用 dns-sub-r1 时不应删掉: %v", servers)
	}
	if !NodeDNSServersChanged(deployed, fresh) {
		// fresh 少了一个服务器定义但规则仍引用:不应被当成纯退役(比较仍不同或缺失);
		// 此路径主要防止误删部署态服务器,真实生成配置不会出现。
		t.Fatal("fresh 仍引用但服务器集合缺失应视为变化")
	}
}

// 停用订阅后 nativeBypass 派生字段(route.rule_set 删减、inbounds 的旁路集合)会变:
// runtime.rules 仍应允许热换代;但 fresh 新引入/改写 rule_set 定义时必须交回重启。
func TestRuntimeRulesAllowRemovedRuleSetAndDerivedInbounds(t *testing.T) {
	deployed := mustJSON(t, `{
		"inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-old"]}],
		"route":{"rules":[{"domain":["old.example"],"outbound":"direct"}],
			"rule_set":[{"type":"local","tag":"old-only","format":"binary","path":"/x/old.srs"},{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"}]},
		"dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
		"outbounds":[{"tag":"direct","type":"direct"}]}`)
	removed := mustJSON(t, `{
		"inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-new","geoip-netflix"]}],
		"route":{"rules":[{"domain":["new.example"],"outbound":"direct"}],
			"rule_set":[{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"}]},
		"dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
		"outbounds":[{"tag":"direct","type":"direct"}]}`)
	routeChanged, dnsChanged, allowed := RuntimeRuleUpdate(deployed, removed)
	if !allowed || !routeChanged || dnsChanged {
		t.Fatalf("删减 rule_set / 旁路集合变化不应阻止规则热换代: allowed=%v route=%v dns=%v", allowed, routeChanged, dnsChanged)
	}
	// fresh 引用了部署态没有的 rule_set(或定义被改写):只能重启。
	newSet := mustJSON(t, `{
		"inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-new"]}],
		"route":{"rules":[{"domain":["new.example"],"outbound":"direct"}],
			"rule_set":[{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"},{"type":"local","tag":"brand-new","format":"binary","path":"/x/new.srs"}]},
		"dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
		"outbounds":[{"tag":"direct","type":"direct"}]}`)
	if _, _, allowed := RuntimeRuleUpdate(deployed, newSet); allowed {
		t.Fatal("新增 rule_set 定义不应允许 runtime 规则热换代")
	}
	changedDef := mustJSON(t, `{
		"inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-new"]}],
		"route":{"rules":[{"domain":["new.example"],"outbound":"direct"}],
			"rule_set":[{"type":"local","tag":"old-only","format":"binary","path":"/x/changed.srs"},{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"}]},
		"dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
		"outbounds":[{"tag":"direct","type":"direct"}]}`)
	if _, _, allowed := RuntimeRuleUpdate(deployed, changedDef); allowed {
		t.Fatal("改写规则集定义不应允许 runtime 规则热换代")
	}
}
