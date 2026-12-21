package profile

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func patchErr(t *testing.T, body string) string {
	t.Helper()
	svc, _ := newSvc(t, nil)
	_, err := svc.Patch(context.Background(), j(t, body))
	if err == nil {
		return ""
	}
	return err.Error()
}

func patchOK(t *testing.T, body string) map[string]any {
	t.Helper()
	svc, _ := newSvc(t, nil)
	got, err := svc.Patch(context.Background(), j(t, body))
	if err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return got
}

// 511 对枚举字段的非字符串值也报 must be one of ...;split 不做类型校验,原样保存。
func TestDNS511ValidationMessages(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"dns":{"mode":5}}`, "dns.mode must be one of off, hijack, dnsmasq"},
		{`{"dns":{"mode":null}}`, "dns.mode must be one of off, hijack, dnsmasq"},
		{`{"dns":{"region":5}}`, "dns.region must be one of cn, intl"},
		{`{"dns":{"directProtocol":5}}`, "dns.directProtocol must be one of udp, tcp, tls, https"},
		{`{"dns":{"proxy":"wan"}}`, "路由器在中国大陆时,代理 DNS 不能用上游 DNS:中国大陆的 DNS 对境外域名有污染"},
		{`{"dns":{"proxyExtras":[{"server":"wan"}]}}`, "路由器在中国大陆时,代理 DNS 不能用上游 DNS:中国大陆的 DNS 对境外域名有污染"},
	}
	for _, c := range cases {
		if got := patchErr(t, c.body); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.body, got, c.want)
		}
	}
	got := patchOK(t, `{"dns":{"split":"yes"}}`)
	if dns := got["dns"].(map[string]any); dns["split"] != "yes" {
		t.Fatalf("split 应原样保存: %v", dns["split"])
	}
	// region=intl 时代理可以用 wan
	got = patchOK(t, `{"dns":{"region":"intl","proxy":"wan"}}`)
	if got["dns"].(map[string]any)["proxy"] != "wan" {
		t.Fatalf("intl 代理 wan 应允许: %v", got["dns"])
	}
}

// tls://host[:port] 在协议缺省/空/null/tls 时换算成 server+protocol=tls+port;
// 地址内嵌端口优先,其次补丁显式端口,再否则 853;显式其它协议不换算并报地址错误。
func TestDNS511TLSURLNormalization(t *testing.T) {
	got := patchOK(t, `{"dns":{"direct":"tls://DNS.Google"}}`)
	d := got["dns"].(map[string]any)
	if d["direct"] != "dns.google" || d["directProtocol"] != "tls" || d["directPort"] != float64(853) {
		t.Fatalf("tls:// 无端口: %#v", d)
	}
	got = patchOK(t, `{"dns":{"direct":"tls://dns.google","directPort":5353}}`)
	d = got["dns"].(map[string]any)
	if d["direct"] != "dns.google" || d["directProtocol"] != "tls" || d["directPort"] != float64(5353) {
		t.Fatalf("补丁显式端口: %#v", d)
	}
	got = patchOK(t, `{"dns":{"direct":"tls://dns.google:8853","directPort":5353,"directProtocol":"tls"}}`)
	d = got["dns"].(map[string]any)
	if d["direct"] != "dns.google" || d["directPort"] != float64(8853) {
		t.Fatalf("地址内嵌端口优先: %#v", d)
	}
	got = patchOK(t, `{"dns":{"proxy":"tls://dns.google"}}`)
	d = got["dns"].(map[string]any)
	if d["proxy"] != "dns.google" || d["proxyProtocol"] != "tls" || d["proxyPort"] != float64(853) {
		t.Fatalf("proxy tls://: %#v", d)
	}
	got = patchOK(t, `{"dns":{"directExtras":[{"server":"tls://dns.google"}]}}`)
	ex := got["dns"].(map[string]any)["directExtras"].([]any)[0].(map[string]any)
	if ex["server"] != "dns.google" || ex["protocol"] != "tls" || ex["port"] != float64(853) {
		t.Fatalf("extras tls://: %#v", ex)
	}
	got = patchOK(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"du-1","matchType":"domain","domains":["a.com"],"server":"tls://dns.google"}]}}}`)
	rule := got["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"].([]any)[0].(map[string]any)
	if rule["server"] != "dns.google" || rule["protocol"] != "tls" || rule["port"] != float64(853) {
		t.Fatalf("domainUpstreams tls://: %#v", rule)
	}
	if msg := patchErr(t, `{"dns":{"direct":"tls://dns.google","directProtocol":"udp"}}`); !strings.Contains(msg, "dns.direct must match the DNS protocol") {
		t.Fatalf("显式 udp 应报协议不匹配: %v", msg)
	}
}

// domainUpstreams 511 校验:协议非法文案、bootstrap 无前缀、域名格式、数量上限与字段类型。
func TestDomainUpstreams511Validation(t *testing.T) {
	rule := func(over string) string {
		base := `{"id":"du-1","matchType":"domain","domains":["a.com"],"server":"8.8.8.8"}`
		m := j(t, base)
		for k, v := range j(t, over) {
			if v == nil {
				delete(m, k)
			} else {
				m[k] = v
			}
		}
		b := mustJSONMap(m)
		return `{"dns":{"domainUpstreams":{"enabled":true,"rules":[` + b + `]}}}`
	}
	cases := []struct{ body, want string }{
		{rule(`{"protocol":"bad"}`), `dns.domainUpstreams.rules[0].protocol 不支持 "bad"`},
		{rule(`{"protocol":5}`), "dns.domainUpstreams.rules[0].protocol 必须为字符串"},
		{rule(`{"note":5}`), "dns.domainUpstreams.rules[0].note 必须为字符串"},
		{rule(`{"bootstrap":{"server":"x"}}`), `bootstrap.server must be an IP address or "wan"`},
		{rule(`{"bootstrap":{"server":"1.1.1.1","protocol":"x"}}`), "bootstrap.protocol must be udp or tcp"},
		{rule(`{"bootstrap":{"server":"1.1.1.1","port":0}}`), "bootstrap.port must be 1-65535"},
		{rule(`{"bootstrap":"x"}`), "bootstrap must be an object"},
		{rule(`{"domains":["bad domain"]}`), "dns.domainUpstreams.rules[0].domains[0] 域名格式无效"},
		{rule(`{"domains":["*.a.com"]}`), "dns.domainUpstreams.rules[0].domains[0] 域名格式无效"},
		{rule(`{"domains":["-a.com"]}`), "dns.domainUpstreams.rules[0].domains[0] 域名格式无效"},
		{rule(`{"domains":["a-.com"]}`), "dns.domainUpstreams.rules[0].domains[0] 域名格式无效"},
		{rule(`{"domains":["a..com"]}`), "dns.domainUpstreams.rules[0].domains[0] 域名格式无效"},
		{rule(`{"domains":[` + strings.Repeat(`"d.example.com",`, 64) + `"x.example.com"]}`), "dns.domainUpstreams.rules[0].domains 数量不能超过 64 个"},
	}
	for _, c := range cases {
		if got := patchErr(t, c.body); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.body, got, c.want)
		}
	}
	// 合法的边界形态
	for _, over := range []string{
		`{"domains":["*.a.com"],"matchType":"domainSuffix"}`,
		`{"domains":[".a.com"],"matchType":"domainSuffix"}`,
		`{"domains":["_srv.a.com","a_b.com","A.COM.","localhost","1.2.3.4",5]}`,
		`{"protocol":"tls","server":"dns.google"}`,
	} {
		if msg := patchErr(t, rule(over)); msg != "" {
			t.Errorf("%s 应合法: %v", over, msg)
		}
	}
	// 201 条规则
	var sb strings.Builder
	sb.WriteString(`{"dns":{"domainUpstreams":{"enabled":true,"rules":[`)
	for i := 0; i < 201; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"matchType":"domain","domains":["a.com"],"server":"8.8.8.8"}`)
	}
	sb.WriteString(`]}}}`)
	if got := patchErr(t, sb.String()); got != "dns.domainUpstreams 规则数量不能超过 200 条" {
		t.Fatalf("201 rules: %v", got)
	}
}

func mustJSONMap(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// 511 实测:domainUpstreams 规则协议缺省 / 空 / null 时按地址协议头推断(https:// → https),
// 存储值不改写(https URL 原样保留、不补 protocol/port);DoH 地址带查询串被拒。
func TestDNS511HttpsRuleAndProtocolNull(t *testing.T) {
	got := patchOK(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"a","matchType":"domain","domains":["a.com"],"server":"https://1.1.1.1:8443/foo/"}]}}}`)
	r := got["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"].([]any)[0].(map[string]any)
	if r["server"] != "https://1.1.1.1:8443/foo/" {
		t.Fatalf("https URL 应原样保存: %#v", r)
	}
	if _, has := r["protocol"]; has {
		t.Fatalf("协议缺省时不该补写 protocol: %#v", r)
	}

	got = patchOK(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"a","matchType":"domain","domains":["a.com"],"server":"https://1.1.1.1/dns-query","protocol":null,"port":5353}]}}}`)
	r = got["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"].([]any)[0].(map[string]any)
	if v, has := r["protocol"]; !has || v != nil {
		t.Fatalf("protocol null 应原样保存: %#v", r)
	}

	got = patchOK(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"a","matchType":"domain","domains":["a.com"],"server":"8.8.8.8","protocol":""}]}}}`)
	r = got["dns"].(map[string]any)["domainUpstreams"].(map[string]any)["rules"].([]any)[0].(map[string]any)
	if r["protocol"] != "" {
		t.Fatalf("protocol 空串应原样保存: %#v", r)
	}

	if msg := patchErr(t, `{"dns":{"direct":"https://1.1.1.1/dns-query?x=1","directProtocol":"https"}}`); !strings.Contains(msg, `dns.direct must match the DNS protocol`) {
		t.Errorf("DoH 直连带查询串应被拒: %q", msg)
	}
	if msg := patchErr(t, `{"dns":{"proxy":"https://1.1.1.1/dns-query?x=1","proxyProtocol":"https"}}`); !strings.Contains(msg, `dns.proxy must match the DNS protocol`) {
		t.Errorf("DoH 代理带查询串应被拒: %q", msg)
	}
	if msg := patchErr(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"a","matchType":"domain","domains":["a.com"],"server":"https://1.1.1.1/dns-query?x=1"}]}}}`); msg != "dns.domainUpstreams.rules[0].server 上游 DNS 地址无效" {
		t.Errorf("规则 DoH 地址带查询串应被拒: %q", msg)
	}
	if msg := patchErr(t, `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"a","matchType":"domain","domains":["a.com"],"server":"https://1.1.1.1/dns-query","protocol":"tls"}]}}}`); msg != "dns.domainUpstreams.rules[0].server 上游 DNS 地址无效" {
		t.Errorf("https URL 与显式 tls 不匹配应被拒: %q", msg)
	}
}
