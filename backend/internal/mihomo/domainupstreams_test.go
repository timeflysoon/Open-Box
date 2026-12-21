package mihomo

import (
	"reflect"
	"strings"
	"testing"
)

func duProfile(enabled bool, rules ...any) map[string]any {
	return map[string]any{"dns": map[string]any{
		"domainUpstreams": map[string]any{"enabled": enabled, "rules": rules},
	}}
}

func duRule(matchType string, domains []any, server, proto string, port float64) map[string]any {
	return map[string]any{"enabled": true, "matchType": matchType, "domains": domains,
		"server": server, "protocol": proto, "port": port}
}

func duURLs(p map[string]any) map[string]string {
	out := map[string]string{}
	for _, e := range collectDomainUpstreams(p, []any{"223.5.5.5"}).Entries {
		out[e.PolicyKey] = e.URL
	}
	return out
}

// 511:精确裸域名、后缀 +.domain;值是 URL 字符串(渲染进 nameserver-policy 时是单元素数组)。
func TestDomainUpstreamsPolicyBasics(t *testing.T) {
	p := duProfile(true,
		duRule("domain", []any{"exact.test"}, "1.1.1.1", "udp", 53),
		duRule("domainSuffix", []any{"suffix.test"}, "8.8.8.8", "tls", 853),
	)
	got := duURLs(p)
	if got["exact.test"] != "udp://1.1.1.1:53" {
		t.Fatalf("精确匹配不对: %v", got)
	}
	if got["+.suffix.test"] != "tls://8.8.8.8:853" {
		t.Fatalf("后缀匹配不对: %v", got)
	}
}

func TestDomainUpstreamsDisabled(t *testing.T) {
	if got := duURLs(duProfile(false, duRule("domain", []any{"a.test"}, "1.1.1.1", "udp", 53))); len(got) != 0 {
		t.Fatalf("总开关关着不该有策略: %v", got)
	}
	r := duRule("domain", []any{"a.test"}, "1.1.1.1", "udp", 53)
	r["enabled"] = false
	if got := duURLs(duProfile(true, r)); len(got) != 0 {
		t.Fatalf("停用的规则不该生效: %v", got)
	}
}

func TestDomainUpstreamsNormalization(t *testing.T) {
	p := duProfile(true, duRule("domainSuffix", []any{"*.Example.Test."}, "2001:db8::1", "udp", 53))
	got := duURLs(p)
	if got["+.example.test"] != "udp://[2001:db8::1]:53" {
		t.Fatalf("规整或 V6 方括号不对: %v", got)
	}
}

// DoT / DoH 主机名带 openbox-bootstrap(默认系统上游 DNS udp 53);显式 bootstrap 照写;IP 上游不带。
func TestDomainUpstreamsMihomoBootstrapURLs(t *testing.T) {
	p := duProfile(true,
		duRule("domain", []any{"tls.test"}, "dns.google", "tls", 853),
		duRule("domain", []any{"tlsboot.test"}, "dns.quad9.net", "tls", 853),
		duRule("domain", []any{"tlsip.test"}, "1.1.1.1", "tls", 853),
	)
	rules := p["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"].([]any)
	rules[1].(map[string]any)["bootstrap"] = map[string]any{"server": "1.1.1.1", "protocol": "tcp", "port": 5353.0}
	rules = append(rules,
		map[string]any{"enabled": true, "matchType": "domain", "domains": []any{"wanboot.test"}, "server": "dns.google", "protocol": "tls", "port": 853.0,
			"bootstrap": map[string]any{"server": "wan"}},
		map[string]any{"enabled": true, "matchType": "domain", "domains": []any{"https.test"}, "server": "https://dns.google/"},
	)
	p["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"] = rules
	got := duURLs(p)
	if want := "tls://dns.google:853#openbox-bootstrap=udp%3A%2F%2F223.5.5.5%3A53"; got["tls.test"] != want {
		t.Errorf("默认 bootstrap: %q,想要 %q", got["tls.test"], want)
	}
	if want := "tls://dns.quad9.net:853#openbox-bootstrap=tcp%3A%2F%2F1.1.1.1%3A5353"; got["tlsboot.test"] != want {
		t.Errorf("自定义 bootstrap: %q,想要 %q", got["tlsboot.test"], want)
	}
	if got["tlsip.test"] != "tls://1.1.1.1:853" {
		t.Errorf("IP DoT 不带 bootstrap: %q", got["tlsip.test"])
	}
	if got["wanboot.test"] != "tls://dns.google:853#openbox-bootstrap=udp%3A%2F%2F223.5.5.5%3A53" {
		t.Errorf("bootstrap wan 用默认: %q", got["wanboot.test"])
	}
	if want := "https://dns.google:443/dns-query#openbox-bootstrap=udp%3A%2F%2F223.5.5.5%3A53&openbox-node-post=true"; got["https.test"] != want {
		t.Errorf("DoH root 路径/bootstrap: %q,想要 %q", got["https.test"], want)
	}
}

// 511 顺序:精确按输入顺序在前;后缀按域名长度从长到短稳定排序在后;重复先到先得。
func TestDomainUpstreamsOrderAndDedupe(t *testing.T) {
	p := duProfile(true,
		map[string]any{"enabled": true, "matchType": "domain", "domains": []any{"long.example", "a.example", "mid.example"}, "server": "8.8.8.8", "protocol": "udp", "port": 53.0},
		map[string]any{"enabled": true, "matchType": "domainSuffix", "domains": []any{"z.example", "longer.example", "b.example"}, "server": "9.9.9.9", "protocol": "udp", "port": 53.0},
		map[string]any{"enabled": true, "matchType": "domain", "domains": []any{"a.example", "dup.example"}, "server": "1.1.1.1", "protocol": "udp", "port": 53.0},
		map[string]any{"enabled": true, "matchType": "domainSuffix", "domains": []any{"z.example", "dup.example"}, "server": "1.1.1.1", "protocol": "udp", "port": 53.0},
	)
	entries := collectDomainUpstreams(p, []any{"223.5.5.5"}).Entries
	gotKeys := []string{}
	for _, e := range entries {
		gotKeys = append(gotKeys, e.PolicyKey+"="+e.URL)
	}
	want := []string{
		"long.example=udp://8.8.8.8:53",
		"a.example=udp://8.8.8.8:53",
		"mid.example=udp://8.8.8.8:53",
		"dup.example=udp://1.1.1.1:53",
		"+.longer.example=udp://9.9.9.9:53",
		"+.dup.example=udp://1.1.1.1:53",
		"+.z.example=udp://9.9.9.9:53",
		"+.b.example=udp://9.9.9.9:53",
	}
	if !reflect.DeepEqual(gotKeys, want) {
		t.Fatalf("顺序/去重:\n got %v\nwant %v", gotKeys, want)
	}
}

// 端到端:nameserver-policy 值为单元素数组,且同时产出 fake-ip-filter / openbox-domain-upstreams / openbox-upstream-dns。
func TestBuildDNSConfigIncludesDomainUpstreams(t *testing.T) {
	profile := duProfile(true,
		duRule("domain", []any{"exact.test"}, "8.8.8.8", "udp", 53),
		duRule("domainSuffix", []any{"upstream.test"}, "9.9.9.9", "udp", 53),
	)
	profile["ipv6"] = false
	d := profile["dns"].(map[string]any)
	d["mode"] = "hijack"
	d["split"] = true
	d["fakeIpForProxy"] = true
	fs := newMemFS()
	res, err := BuildDNSConfig(fs, "/d/mihomo/rules", DNSBuildInput{
		Profile: profile, Upstreams: dnsTestUpstreams(), SystemDNS: []any{"223.5.5.5"}, IPv6Mode: "off", Platform: "linux",
	})
	if err != nil {
		t.Fatalf("生成 DNS 配置失败: %v", err)
	}
	policy, ok := res.Config.Get("nameserver-policy")
	if !ok {
		t.Fatal("没有 nameserver-policy")
	}
	om, ok := policy.(*OrderedMap)
	if !ok {
		t.Fatalf("nameserver-policy 类型不对: %T", policy)
	}
	v, ok := om.Get("+.upstream.test")
	if !ok {
		t.Fatal("domainUpstreams 的条目没进 nameserver-policy")
	}
	if list, ok := v.([]string); !ok || len(list) != 1 || list[0] != "udp://9.9.9.9:53" {
		t.Fatalf("条目值应为单元素数组: %#v", v)
	}
	list, ok := res.Config.Get("openbox-domain-upstreams")
	if !ok || !reflect.DeepEqual(list, []string{"DOMAIN,exact.test", "DOMAIN-SUFFIX,upstream.test"}) {
		t.Fatalf("openbox-domain-upstreams = %#v", list)
	}
	if v, _ := res.Config.Get("openbox-upstream-dns"); v != true {
		t.Fatalf("openbox-upstream-dns 应为 true: %#v", v)
	}
	ff, _ := res.Config.Get("fake-ip-filter")
	lines, _ := ff.([]string)
	joined := strings.Join(lines, "\n")
	idxDomain := strings.Index(joined, "DOMAIN,exact.test,real-ip")
	idxLocal := strings.Index(joined, "RULE-SET,ob-local-dns,real-ip")
	idxGh := strings.Index(joined, "DOMAIN,ghfast.top,real-ip")
	if idxDomain < 0 || idxLocal < 0 || idxGh < 0 || !(idxDomain < idxLocal && idxLocal < idxGh) {
		t.Fatalf("fake-ip-filter 顺序应为 域名指定上游 → 本地主机名 → ghfast:\n%s", joined)
	}
}
