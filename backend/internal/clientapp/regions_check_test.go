package clientapp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func anyOf(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("用例 JSON 无效: %v\n%s", err, s)
	}
	return v
}

const okGroup = `{"id":"g1","name":"组一","regions":["JP"],"rules":[],"catchAll":"direct","default":true}`

func TestNormalizeShareRegions(t *testing.T) {
	// 空数组合法(= 恢复默认)
	if out, err := NormalizeShareRegions(anyOf(t, `[]`)); err != nil || out == nil || len(out) != 0 {
		t.Fatalf("空数组应合法: %#v %v", out, err)
	}
	// 默认三组通过校验且原样返回
	in := anyOf(t, mustJSON(DefaultShareRegions()))
	out, err := NormalizeShareRegions(in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("511 只校验不规整: %v", out)
	}
	// 原样保留字段(不补 dns、不裁剪)
	raw := anyOf(t, `[{"id":"g1","name":" 组一 ","regions":["JP"],"rules":[],"catchAll":"direct","default":true,"junk":{"a":1},"dns":"wan"}]`)
	out, err = NormalizeShareRegions(raw)
	if err != nil || !reflect.DeepEqual(out, raw) {
		t.Fatalf("应原样返回: %v %v", out, err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestShareRegionsErrors(t *testing.T) {
	with := func(over string) any {
		g := anyOf(t, okGroup).(map[string]any)
		for k, v := range anyOf(t, over).(map[string]any) {
			if v == nil {
				delete(g, k)
			} else {
				g[k] = v
			}
		}
		return []any{g}
	}
	many := func(n int) []string {
		p := make([]string, n)
		for i := range p {
			p[i] = `{"id":"g` + itoa(i) + `","name":"A","regions":[],"rules":[],"catchAll":"direct","default":` + map[bool]string{true: "true", false: "false"}[i == 0] + `}`
		}
		return p
	}
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"不是数组", anyOf(t, `{}`), "shareRegions must be an array"},
		{"null", nil, "shareRegions must be an array"},
		{"非对象", anyOf(t, `[1]`), "shareRegions entries must be objects"},
		{"id 非法", with(`{"id":"Abc"}`), "shareRegions[].id must match /^[a-z0-9_-]{1,32}$/"},
		{"id 重复", []any{anyOf(t, okGroup), anyOf(t, okGroup)}, "shareRegions[].id duplicated: g1"},
		{"名称必填", with(`{"name":"   "}`), "shareRegions[g1].name is required"},
		{"名称超长", with(`{"name":"` + strings.Repeat("字", 31) + `"}`), "shareRegions[g1].name must be <= 30 chars"},
		{"说明超长", with(`{"description":"` + strings.Repeat("字", 121) + `"}`), "shareRegions[g1].description must be <= 120 chars"},
		{"地区非法", with(`{"regions":["jp"]}`), "shareRegions[g1].regions must be ISO 3166-1 alpha-2 codes"},
		{"outside 空地区", with(`{"regionMatch":"outside","regions":[]}`), "shareRegions[g1] is used outside its regions, so it needs at least one region"},
		{"地区冲突", anyOf(t, `[{"id":"a","name":"a","regions":["CN"],"rules":[],"catchAll":"direct","default":true},{"id":"b","name":"b","regions":["CN"],"rules":[],"catchAll":"direct"}]`), "region CN is in both a and b"},
		{"regionMatch 非法", with(`{"regionMatch":"around"}`), "shareRegions[].regionMatch must be inside or outside"},
		{"default 类型", with(`{"default":"x"}`), "shareRegions[].default must be a boolean"},
		{"catchAll 缺失", with(`{"catchAll":null}`), "shareRegions[g1].catchAll must be one of direct, proxy"},
		{"catchAll 非法", with(`{"catchAll":"block"}`), "shareRegions[g1].catchAll must be one of direct, proxy"},
		{"没有默认组", with(`{"default":false}`), "shareRegions needs exactly one default group"},
		{"两个默认组", anyOf(t, `[`+okGroup+`,{"id":"g2","name":"B","regions":[],"rules":[],"catchAll":"direct","default":true}]`), "shareRegions needs exactly one default group"},
		{"规则类型非法", with(`{"rules":[{"type":"bad","value":"a","action":"direct"}]}`), "shareRegions[g1].rules[].type must be one of geosite, geoip, domain, domainSuffix, domainKeyword, ipcidr, ruleUrl"},
		{"规则走向非法", with(`{"rules":[{"type":"domain","value":"a.com","action":"block"}]}`), "shareRegions[g1].rules[].action must be one of direct, proxy"},
		{"规则值非法", with(`{"rules":[{"type":"domain","value":"bad domain","action":"direct"}]}`), `shareRegions[g1] has an invalid domain rule: "bad domain"`},
		{"规则元素不是对象", with(`{"rules":["x"]}`), "shareRegions[g1].rules entries must be objects"},
		{"规则不是数组", with(`{"rules":{}}`), "shareRegions[g1].rules must be an array (<= 200)"},
		{"规则 201 条", with(`{"rules":[` + strings.Join(func() []string {
			a := make([]string, 201)
			for i := range a {
				a[i] = `{"type":"domain","value":"a.com","action":"direct"}`
			}
			return a
		}(), ",") + `]}`), "shareRegions[g1].rules must be an array (<= 200)"},
		{"DNS 协议非法", with(`{"dns":{"direct":"1.1.1.1","directProtocol":"https"}}`), "shareRegions[g1].dns.direct protocol must be udp, tcp or tls"},
		{"DNS 上游非法", with(`{"dns":{"direct":"dns.example.com"}}`), `shareRegions[g1].dns.direct must be an IP address or the system DNS: "dns.example.com"`},
		{"DNS 端口非法", with(`{"dns":{"direct":"1.1.1.1","directPort":0}}`), "shareRegions[g1].dns.direct port must be 1-65535"},
		{"DNS 备用 4 个", with(`{"dns":{"direct":"1.1.1.1","directExtras":[{"server":"1.1.1.2"},{"server":"1.1.1.3"},{"server":"1.1.1.4"},{"server":"1.1.1.5"}]}}`), "shareRegions[g1].dns.directExtras allows at most 3 backups"},
		{"DNS 重复", with(`{"dns":{"direct":"1.1.1.1","directExtras":[{"server":"1.1.1.1"}]}}`), "shareRegions[g1].dns.direct lists the same upstream twice"},
		{"大陆代理 wan", with(`{"regions":["CN"],"dns":{"proxy":"wan"}}`), "shareRegions[g1]: a group for Mainland China cannot use the system DNS on the proxy side (it is polluted for foreign domains)"},
		{"13 组", anyOf(t, "["+strings.Join(many(13), ",")+"]"), "shareRegions allows at most 12 groups"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := NormalizeShareRegions(c.in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
	// 合法 12 组与 tls / dns 对象字符串等
	for _, in := range []string{
		"[" + strings.Join(many(12), ",") + "]",
		`[{"id":"g1","name":"A","regions":["JP"],"rules":[],"catchAll":"direct","default":true,"dns":{"direct":"1.1.1.1","directProtocol":"tls"}}]`,
		`[{"id":"g1","name":"A","regions":["JP"],"rules":[],"catchAll":"direct","default":true,"dns":"wan"}]`,
		`[{"id":"g1","name":"A","regions":["JP"],"rules":[],"catchAll":"direct","default":true,"dns":{"directResolver":"8.8.8.8"}}]`,
	} {
		if _, err := NormalizeShareRegions(anyOf(t, in)); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestNormalizeServerInfo(t *testing.T) {
	ok := map[string]string{
		"空对象":        `{}`,
		"四字段空":       `{"name":"","icon":"","iconSvg":"","region":""}`,
		"名称":         `{"name":"家里"}`,
		"名称 40 字":    `{"name":"` + strings.Repeat("字", 40) + `"}`,
		"国家图标":       `{"icon":"US"}`,
		"品牌图标":       `{"icon":"brand:openai"}`,
		"svg 前空白":    `{"iconSvg":"  <svg/>"}`,
		"iconSvg 空":  `{"iconSvg":""}`,
		"区域":         `{"region":"JP"}`,
		"区域空":        `{"region":""}`,
		"svg 恰好 64K": `{"iconSvg":"<svg>` + strings.Repeat("a", 65536-5-6) + `</svg>"}`,
	}
	for name, in := range ok {
		if _, err := NormalizeServerInfo(anyOf(t, in)); err != nil {
			t.Errorf("%s 应通过: %v", name, err)
		}
	}
	bad := []struct{ in, want string }{
		{`[]`, "serverInfo must be an object"},
		{`null`, "serverInfo must be an object"},
		{`{"future":1}`, "serverInfo.future is not allowed"},
		{`{"name":5}`, "serverInfo.name must be a string (<= 40 chars)"},
		{`{"name":"` + strings.Repeat("字", 41) + `"}`, "serverInfo.name must be a string (<= 40 chars)"},
		{`{"icon":"bad icon"}`, "serverInfo.icon must be an icon code"},
		{`{"icon":5}`, "serverInfo.icon must be an icon code"},
		{`{"iconSvg":"<SVG/>"}`, "serverInfo.iconSvg must be SVG markup (<= 65536 chars)"},
		{`{"iconSvg":"<svg>` + strings.Repeat("a", 65536) + `"}`, "serverInfo.iconSvg must be SVG markup (<= 65536 chars)"},
		{`{"region":"jp"}`, "serverInfo.region must be a two-letter country code or empty"},
		{`{"region":"CHN"}`, "serverInfo.region must be a two-letter country code or empty"},
		{`{"region":5}`, "serverInfo.region must be a two-letter country code or empty"},
	}
	for _, c := range bad {
		_, err := NormalizeServerInfo(anyOf(t, c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", c.in, c.want, err)
		}
	}
	out, err := NormalizeServerInfo(anyOf(t, `{"name":"  家里 ","icon":"US","iconSvg":"  <svg/>","region":"JP"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "家里", "icon": "US", "iconSvg": "  <svg/>", "region": "JP"}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("规整结果 %v", out)
	}
}

func TestIsIPOrCIDR(t *testing.T) {
	for _, v := range []string{"1.2.3.4", "1.2.3.4/32", "0.0.0.0/0", "::1", "fd00::/8", "2001:db8::/128", "::ffff:1.2.3.4"} {
		if !isIPOrCIDR(v) {
			t.Errorf("%q 应合法", v)
		}
	}
	for _, v := range []string{"", "/8", "1.2.3/24", "1.2.3.4/", "1.2.3.4/33", "::1/129", "1.2.3.4/-1", "1.2.3.4/ 8", "a.b.c.d", "1.2.3.4%eth0", "1.2.3.4/0008"} {
		if isIPOrCIDR(v) {
			t.Errorf("%q 应不合法", v)
		}
	}
}

// 511 ShareRegion DNS:DoT 地址换算、tls 主机名校验、bootstrap 对象校验与报错前缀、CN 代理系统 DNS 限制。
func TestShareRegionDNSDotAndBootstrap(t *testing.T) {
	one := func(dns string) any {
		return anyOf(t, `[{"id":"g1","name":"A","regions":["JP"],"rules":[],"catchAll":"direct","default":true,"dns":`+dns+`}]`)
	}
	// tls:// 规范化
	norm := func(in string) map[string]any {
		out, err := NormalizeShareRegions(one(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		return out[0].(map[string]any)["dns"].(map[string]any)
	}
	d := norm(`{"direct":"tls://DNS.Google","proxy":"1.1.1.1"}`)
	if d["direct"] != "dns.google" || d["directProtocol"] != "tls" || d["directPort"] != float64(853) {
		t.Fatalf("tls:// 默认 853: %#v", d)
	}
	d = norm(`{"direct":"tls://dns.google:8853","directProtocol":"tls","directPort":5353,"proxy":"1.1.1.1"}`)
	if d["direct"] != "dns.google" || d["directPort"] != float64(8853) {
		t.Fatalf("地址内嵌端口优先: %#v", d)
	}
	d = norm(`{"direct":"tls://1.1.1.1","directProtocol":"tls","directPort":5353,"proxy":"1.1.1.1"}`)
	if d["direct"] != "1.1.1.1" || d["directPort"] != float64(5353) {
		t.Fatalf("无内嵌端口沿用显式端口: %#v", d)
	}
	d = norm(`{"direct":"tls://[2001:4860:4860::8888]:853","proxy":"1.1.1.1"}`)
	if d["direct"] != "2001:4860:4860::8888" || d["directPort"] != float64(853) {
		t.Fatalf("IPv6 去括号: %#v", d)
	}
	d = norm(`{"direct":"tls://dns.google","directProtocol":"tls","proxy":"1.1.1.1"}`)
	if d["direct"] != "dns.google" || d["directPort"] != float64(853) {
		t.Fatalf("显式 tls 也换算: %#v", d)
	}
	// 合法 tls / bootstrap / wan / CN 代理 extras wan
	for _, dns := range []string{
		`{"direct":"dns.google","directProtocol":"tls","directPort":853,"proxy":"1.1.1.1"}`,
		`{"direct":"1.1.1.1","directProtocol":"tls","proxy":"1.1.1.1","directBootstrap":{"server":"wan"}}`,
		`{"direct":"dns.google","directProtocol":"tls","proxy":"1.1.1.1","directBootstrap":{"server":"223.5.5.5","protocol":"udp","port":53}}`,
		`{"direct":"wan","directProtocol":"https","proxy":"1.1.1.1"}`,
		`{"direct":"1.1.1.1","directExtras":[{"server":"dns.google","protocol":"tls","port":853,"bootstrap":{"server":"wan"}}],"proxy":"1.1.1.1"}`,
	} {
		if _, err := NormalizeShareRegions(one(dns)); err != nil {
			t.Errorf("应合法 %s: %v", dns, err)
		}
	}
	cn := func(dns string) any {
		return anyOf(t, `[{"id":"g1","name":"A","regions":["CN"],"rules":[],"catchAll":"direct","default":true,"dns":`+dns+`}]`)
	}
	if _, err := NormalizeShareRegions(cn(`{"direct":"1.1.1.1","proxy":"1.1.1.1","proxyExtras":[{"server":"wan"}]}`)); err != nil {
		t.Errorf("CN 仅代理主上游 raw wan 报错: %v", err)
	}
	if _, err := NormalizeShareRegions(cn(`{"direct":"1.1.1.1","proxy":" wan "}`)); err != nil {
		t.Errorf("带空格的 wan 不报错: %v", err)
	}
	bad := []struct{ dns, want string }{
		{`{"direct":"dns_example.com","directProtocol":"tls"}`, `shareRegions[g1].dns.direct must be a valid DoT host, IP, or tls:// address: "dns_example.com"`},
		{`{"direct":"dns.example.com","directProtocol":"https"}`, "shareRegions[g1].dns.direct protocol must be udp, tcp or tls"},
		{`{"direct":"tls://dns.google","directProtocol":"udp"}`, `shareRegions[g1].dns.direct must be an IP address or the system DNS: "tls://dns.google"`},
		{`{"direct":"1.1.1.1","directProtocol":"tls","directBootstrap":{"server":"dns.google"}}`, `shareRegions[g1].dns.directBootstrap: bootstrap.server must be an IP address or "wan"`},
		{`{"direct":"1.1.1.1","directProtocol":"tls","directBootstrap":{"server":"wan","protocol":"tls"}}`, "shareRegions[g1].dns.directBootstrap: bootstrap.protocol must be udp or tcp"},
		{`{"direct":"1.1.1.1","directProtocol":"tls","directBootstrap":{"server":"wan","port":0}}`, "shareRegions[g1].dns.directBootstrap: bootstrap.port must be 1-65535"},
		{`{"direct":"1.1.1.1","directExtras":[{"server":"1.1.1.2","bootstrap":{"server":"x"}}]}`, `shareRegions[g1].dns.directExtras[]: bootstrap.server must be an IP address or "wan"`},
		{`{"direct":"DNS.Google","directProtocol":"tls","directExtras":[{"server":"dns.google","protocol":"tls","port":853}]}`, "shareRegions[g1].dns.direct lists the same upstream twice"},
	}
	for _, c := range bad {
		_, err := NormalizeShareRegions(one(c.dns))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s:\n want %q\n got  %v", c.dns, c.want, err)
		}
	}
	if _, err := NormalizeShareRegions(cn(`{"proxy":"wan"}`)); err == nil || !strings.Contains(err.Error(), "cannot use the system DNS on the proxy side") {
		t.Errorf("CN raw wan: %v", err)
	}
}
