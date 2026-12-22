package targetrouting

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

type fakeSrc struct {
	routing  policyentries.Routing
	ruleSets map[string]*policyentries.RuleSetEntries // tag（list-* 用 rawURL）→ 条目；nil 值表示缺失/出错
	missing  map[string]bool
	err      error
	calls    []string
}

func (f *fakeSrc) Routing(context.Context) (policyentries.Routing, error) { return f.routing, f.err }
func (f *fakeSrc) ExpandPolicy(context.Context, policyentries.Policy) ([]policyentries.Entry, []string, error) {
	return nil, nil, nil
}

func (f *fakeSrc) RuleSetEntries(_ context.Context, tag, rawURL string) (*policyentries.RuleSetEntries, error) {
	f.calls = append(f.calls, tag)
	key := tag
	if rawURL != "" {
		key = "url:" + rawURL
	}
	if f.missing[key] || f.ruleSets == nil {
		return nil, errors.New("ruleset not found")
	}
	res, ok := f.ruleSets[key]
	if !ok || res == nil {
		return nil, errors.New("ruleset not found")
	}
	return res, nil
}

func rs(entries ...rulelist.Entry) *policyentries.RuleSetEntries {
	return &policyentries.RuleSetEntries{Entries: entries}
}

func re(typ, v string) rulelist.Entry { return rulelist.Entry{Type: typ, Value: v} }

func newFake() *fakeSrc {
	return &fakeSrc{
		routing: policyentries.Routing{Policies: []policyentries.Policy{
			{
				ID: "a", Name: "流媒体", Default: "美国", Enabled: true,
				Rulesets:      []string{"geosite-netflix"},
				Domain:        []string{"www.netflix.com"},
				DomainSuffix:  []string{"netflix.com"},
				DomainKeyword: []string{"flix"},
				IPCidr:        []string{"8.8.8.0/24"},
			},
			{ID: "off", Name: "停用的", Default: "direct", Enabled: false, DomainSuffix: []string{"netflix.com"}},
			{
				ID: "b", Name: "国内", Default: "direct", Enabled: true,
				Rulesets: []string{"geosite-cn"},
				IPCidr:   []string{"2001:db8::/32"},
			},
		}},
		ruleSets: map[string]*policyentries.RuleSetEntries{
			"geosite-netflix": rs(re("domain_suffix", "netflix.com"), re("domain_suffix", "nflxvideo.net"), re("domain_regex", `^cdn[0-9]+\.netflix\.com$`)),
			"geosite-cn":      rs(re("domain_suffix", "baidu.com")),
		},
	}
}

func TestParseTarget(t *testing.T) {
	cases := []struct {
		text, typ string
		want      Addition
		bad       bool
	}{
		{"WWW.Example.COM.", "domain", Addition{"domain", "www.example.com"}, false},
		{"  a.b  ", "domain_suffix", Addition{"domain_suffix", "a.b"}, false},
		{"*.Example.com", "domain_suffix", Addition{"domain_suffix", "example.com"}, false},
		{".example.com", "domain_suffix", Addition{"domain_suffix", "example.com"}, false},
		{"_dmarc.example.com", "domain", Addition{"domain", "_dmarc.example.com"}, false},
		{"1.2.3.4", "domain", Addition{}, true}, // IP 不是域名
		{"bad host", "domain", Addition{}, true},
		{"-a.com", "domain", Addition{}, true},
		{"a..com", "domain", Addition{}, true},
		{"中文.com", "domain", Addition{}, true},
		{"", "domain", Addition{}, true},
		{"1.2.3.4", "ip", Addition{"ip_cidr", "1.2.3.4/32"}, false},
		{"[2001:db8::1]", "ip", Addition{"ip_cidr", "2001:db8::1/128"}, false},
		{"::ffff:1.2.3.4", "ip", Addition{"ip_cidr", "1.2.3.4/32"}, false},
		{"fe80::1%eth0", "ip", Addition{}, true},
		{"example.com", "ip", Addition{}, true},
		{"192.168.1.77/24", "ip_cidr", Addition{"ip_cidr", "192.168.1.0/24"}, false},
		{"10.0.0.1", "ip_cidr", Addition{}, true}, // ip_cidr 必须带 /
		{"[2001:db8::5]/64", "ip_cidr", Addition{"ip_cidr", "2001:db8::/64"}, false},
		{"1.2.3.4/33", "ip_cidr", Addition{}, true},
		{"x", "bogus", Addition{}, true},
		// 自动判断
		{"example.com", "", Addition{"domain", "example.com"}, false},
		{"1.1.1.1", "", Addition{"ip_cidr", "1.1.1.1/32"}, false},
		{"1.1.1.0/24", "", Addition{"ip_cidr", "1.1.1.0/24"}, false},
	}
	for _, c := range cases {
		got, err := parseTarget(c.text, c.typ)
		if c.bad {
			var in *InputError
			if !errors.As(err, &in) {
				t.Errorf("parseTarget(%q,%q) 应报 InputError,得到 %v / %+v", c.text, c.typ, err, got.add)
			}
			continue
		}
		if err != nil || got.add != c.want {
			t.Errorf("parseTarget(%q,%q) = %+v, %v;想要 %+v", c.text, c.typ, got.add, err, c.want)
		}
	}
}

func TestFindDomainOrderAndSources(t *testing.T) {
	src := newFake()
	s := New(src, nil)
	ctx := context.Background()
	res, err := s.Find(ctx, "www.netflix.com", "domain", false)
	if err != nil {
		t.Fatal(err)
	}
	wantPol := []Policy{{"a", "流媒体"}, {"b", "国内"}} // 停用的不出现
	if !reflect.DeepEqual(res.Policies, wantPol) {
		t.Errorf("policies = %+v", res.Policies)
	}
	want := []Match{
		{Source: SourceRuleset, Name: "流媒体", PolicyID: "a", Type: "geosite", Value: "geosite-netflix", Removable: false},
		{Source: SourcePolicy, Name: "流媒体", PolicyID: "a", Type: "domain", Value: "www.netflix.com", Removable: true},
		{Source: SourcePolicy, Name: "流媒体", PolicyID: "a", Type: "domain_suffix", Value: "netflix.com", Removable: true},
		{Source: SourcePolicy, Name: "流媒体", PolicyID: "a", Type: "domain_keyword", Value: "flix", Removable: true},
	}
	if !reflect.DeepEqual(res.Matches, want) {
		t.Errorf("命中不符:\n得到 %+v\n想要 %+v", res.Matches, want)
	}
	if res.Addition == nil || *res.Addition != (Addition{"domain", "www.netflix.com"}) {
		t.Errorf("addition = %+v", res.Addition)
	}
	if res.Incomplete || res.First != nil {
		t.Errorf("规则集可核对时不该标 incomplete: %+v", res)
	}

	// 无命中:规则集都核对过且没命中 → matches=[], incomplete=false(不再误报兜底)
	res, err = s.Find(ctx, "example.org", "domain", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 0 || res.Incomplete {
		t.Errorf("example.org = %+v", res)
	}
	// 规则集命中:国内 geosite-cn
	res, _ = s.Find(ctx, "www.baidu.com", "domain", false)
	if len(res.Matches) != 1 || res.Matches[0].Name != "国内" || res.Matches[0].Type != "geosite" || res.Matches[0].Value != "geosite-cn" || res.Matches[0].Removable {
		t.Errorf("baidu 命中 = %+v", res.Matches)
	}
	if res.Incomplete {
		t.Errorf("baidu incomplete = true")
	}
}

func TestFindRuleSetRegexAndSuffix(t *testing.T) {
	src := newFake()
	src.routing.Policies = []policyentries.Policy{
		{ID: "a", Name: "流媒体", Enabled: true, Rulesets: []string{"geosite-netflix"}, DomainSuffix: []string{"netflix.com"}, DomainKeyword: []string{"flix"}},
		{ID: "r", Name: "正则", Enabled: true, Rulesets: []string{"geosite-regex"}},
	}
	src.ruleSets["geosite-regex"] = rs(re("domain_regex", `^cdn[0-9]+\.netflix\.com$`))
	s := New(src, nil)
	ctx := context.Background()
	// 后缀匹配只认整段:notnetflix.com 不命中 netflix.com(只有关键字 flix)
	res, _ := s.Find(ctx, "notnetflix.com", "domain", false)
	if len(res.Matches) != 1 || res.Matches[0].Type != "domain_keyword" || res.Incomplete {
		t.Errorf("notnetflix.com 命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// 规则集后缀命中
	res, _ = s.Find(ctx, "nflxvideo.net", "domain", false)
	if len(res.Matches) != 1 || res.Matches[0].Value != "geosite-netflix" || res.Matches[0].Type != "geosite" || res.Incomplete {
		t.Errorf("nflxvideo.net 命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// 规则集正则命中和不命中
	res, _ = s.Find(ctx, "cdn12.netflix.com", "domain", false)
	hasRegex := false
	for _, m := range res.Matches {
		if m.Name == "正则" && m.Value == "geosite-regex" {
			hasRegex = true
		}
	}
	if !hasRegex || res.Incomplete {
		t.Errorf("cdn12.netflix.com 应命中规则集正则: %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	res, _ = s.Find(ctx, "cdnx.netflix.com", "domain", false)
	for _, m := range res.Matches {
		if m.Name == "正则" {
			t.Errorf("cdnx 不该命中正则规则集: %+v", m)
		}
	}
}

func TestFindRuleSetKinds(t *testing.T) {
	src := newFake()
	src.routing.Policies = []policyentries.Policy{
		{ID: "g", Name: "Google", Enabled: true, Rulesets: []string{"geosite-google", "geoip-google"}},
		{ID: "r", Name: "自定义", Enabled: true, Rulesets: []string{"my-set"}},
	}
	src.ruleSets["geosite-google"] = rs(re("domain_suffix", "google.com"))
	src.ruleSets["geoip-google"] = rs(re("ip_cidr", "142.251.215.0/24"))
	src.ruleSets["my-set"] = rs(re("domain", "www.google.com"), re("ip_cidr", "8.8.8.0/24"))
	s := New(src, nil)
	ctx := context.Background()
	res, _ := s.Find(ctx, "www.google.com", "domain", false)
	want := []Match{
		{Source: SourceRuleset, Name: "Google", PolicyID: "g", Type: "geosite", Value: "geosite-google", Removable: false},
		{Source: SourceRuleset, Name: "自定义", PolicyID: "r", Type: "ruleset", Value: "my-set", Removable: false},
	}
	if !reflect.DeepEqual(res.Matches, want) || res.Incomplete {
		t.Errorf("domain 规则集命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	res, _ = s.Find(ctx, "142.251.215.10", "ip", false)
	if len(res.Matches) != 1 || res.Matches[0].Name != "Google" || res.Matches[0].Type != "geoip" || res.Matches[0].Value != "geoip-google" || res.Incomplete {
		t.Errorf("ip 规则集命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
}

func TestFindRuleUrlShapes(t *testing.T) {
	const listURL = "https://lists.example.com/test.list"
	tag := policyentries.ListTagForURL(listURL)
	if tag == "" {
		t.Fatal("ListTagForURL 为空")
	}
	newList := func(entries ...rulelist.Entry) *fakeSrc {
		src := newFake()
		src.routing.Policies = []policyentries.Policy{{
			ID: "p", Name: "列表", Enabled: true, RuleUrls: []string{listURL}, Rulesets: []string{tag},
		}}
		src.ruleSets = map[string]*policyentries.RuleSetEntries{
			"url:" + listURL: rs(entries...),
		}
		return src
	}
	ctx := context.Background()
	// 域名 + IP 两份:域名目标和 IP 目标都命中,类型 ruleUrl、值是原 URL
	src := newList(re("domain_suffix", "example.com"), re("ip_cidr", "203.0.113.0/24"))
	res, err := New(src, nil).Find(ctx, "sub.example.com", "domain", false)
	if err != nil {
		t.Fatal(err)
	}
	want := Match{Source: SourceRuleset, Name: "列表", PolicyID: "p", Type: "ruleUrl", Value: listURL, Removable: false}
	if len(res.Matches) != 1 || res.Matches[0] != want || res.Incomplete {
		t.Errorf("ruleUrl domain = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	res, _ = New(src, nil).Find(ctx, "203.0.113.9", "ip", false)
	if len(res.Matches) != 1 || res.Matches[0] != want || res.Incomplete {
		t.Errorf("ruleUrl ip = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// 只有域名那份:IP 目标不核对也不标 incomplete
	src = newList(re("domain_suffix", "example.com"))
	res, _ = New(src, nil).Find(ctx, "203.0.113.9", "ip", false)
	if len(res.Matches) != 0 || res.Incomplete {
		t.Errorf("domain-only list ip = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	res, _ = New(src, nil).Find(ctx, "sub.example.com", "domain", false)
	if len(res.Matches) != 1 || res.Matches[0].Value != listURL || res.Incomplete {
		t.Errorf("domain-only list domain = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// 只有 IP 那份:域名目标不核对也不标 incomplete
	src = newList(re("ip_cidr", "203.0.113.0/24"))
	res, _ = New(src, nil).Find(ctx, "sub.example.com", "domain", false)
	if len(res.Matches) != 0 || res.Incomplete {
		t.Errorf("ip-only list domain = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	res, _ = New(src, nil).Find(ctx, "203.0.113.9", "ip", false)
	if len(res.Matches) != 1 || res.Matches[0].Value != listURL || res.Incomplete {
		t.Errorf("ip-only list ip = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
}

func TestFindCustomRules(t *testing.T) {
	const listURL = "https://lists.example.com/custom.list"
	tag := policyentries.ListTagForURL(listURL)
	src := newFake()
	src.routing = policyentries.Routing{Policies: []policyentries.Policy{{
		ID: "a", Name: "流媒体", Enabled: true, Domain: []string{"www.netflix.com"},
	}}}
	src.routing.Custom.Enabled = true
	src.routing.Custom.Name = "自定义"
	src.routing.Custom.Rules = []policyentries.CustomRule{
		{Type: "domainSuffix", Value: "netflix.com", Outbound: "direct"},
		{Type: "geosite", Value: "netflix", Outbound: "proxy"},
		{Type: "ruleUrl", Value: listURL, Outbound: "美国"},
	}
	src.ruleSets = map[string]*policyentries.RuleSetEntries{
		"geosite-netflix": rs(re("domain_suffix", "netflix.com")),
		"url:" + listURL:  rs(re("domain", "www.netflix.com")),
	}
	if tag == "" {
		t.Fatal("ListTagForURL 为空")
	}
	s := New(src, nil)
	res, err := s.Find(context.Background(), "www.netflix.com", "domain", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []Match{
		{Source: "custom", Name: "自定义", Type: "domainSuffix", Value: "netflix.com", Outbound: "direct", Removable: true},
		{Source: "custom", Name: "自定义", Type: "geosite", Value: "netflix", Outbound: "proxy", Removable: false},
		{Source: "custom", Name: "自定义", Type: "ruleUrl", Value: listURL, Outbound: "美国", Removable: false},
		{Source: SourcePolicy, Name: "流媒体", PolicyID: "a", Type: "domain", Value: "www.netflix.com", Removable: true},
	}
	if !reflect.DeepEqual(res.Matches, want) || res.Incomplete {
		t.Errorf("custom 命中 = %+v\nincomplete=%v", res.Matches, res.Incomplete)
	}
	// 停用前置自定义分流就不匹配
	src.routing.Custom.Enabled = false
	res, _ = s.Find(context.Background(), "www.netflix.com", "domain", false)
	for _, m := range res.Matches {
		if m.Source == "custom" {
			t.Errorf("停用的 custom 不该命中: %+v", m)
		}
	}
}

func TestFindIncompleteAndFirst(t *testing.T) {
	src := newFake()
	src.routing.Policies = []policyentries.Policy{
		{ID: "a", Name: "缺库", Enabled: true, Rulesets: []string{"geosite-gone"}, Domain: []string{"missing.example"}},
		{ID: "b", Name: "正常", Enabled: true, Rulesets: []string{"geosite-netflix"}},
	}
	src.ruleSets["geosite-netflix"] = rs(re("domain_suffix", "netflix.com"))
	// missing map 不需要:geosite-gone 不在 ruleSets 中 → RuleSetEntries 报错 → incomplete
	s := New(src, nil)
	ctx := context.Background()
	res, _ := s.Find(ctx, "example.org", "domain", false)
	if !res.Incomplete || len(res.Matches) != 0 {
		t.Errorf("规则集缺失应标 incomplete: %+v", res)
	}
	// 缺失规则集后继续核对其它规则集,手写规则命中仍正常返回,同时 incomplete
	res, _ = s.Find(ctx, "missing.example", "domain", false)
	if !res.Incomplete || len(res.Matches) != 1 || res.Matches[0].Name != "缺库" {
		t.Errorf("缺失规则集应继续匹配其它项: %+v", res)
	}
	// 非法规则集名不调用 RuleSetEntries,也标 incomplete
	src2 := newFake()
	src2.routing.Policies = []policyentries.Policy{{ID: "x", Name: "坏名", Enabled: true, Rulesets: []string{"bad..tag"}}}
	res, _ = New(src2, nil).Find(ctx, "nothing.example", "domain", false)
	if !res.Incomplete || len(src2.calls) != 0 {
		t.Errorf("非法规则集名应直接 incomplete 且不读库: %+v calls=%v", res, src2.calls)
	}
	// Unverified 且没命中 → incomplete;命中时不算未核对
	src3 := newFake()
	src3.routing.Policies = []policyentries.Policy{{ID: "u", Name: "逻辑", Enabled: true, Rulesets: []string{"geosite-logic"}}}
	src3.ruleSets = map[string]*policyentries.RuleSetEntries{
		"geosite-logic": {Entries: []rulelist.Entry{re("domain_suffix", "hit.example")}, Unverified: true},
	}
	res, _ = New(src3, nil).Find(ctx, "miss.example", "domain", false)
	if !res.Incomplete {
		t.Errorf("未核对完整的规则集不命中时应 incomplete: %+v", res)
	}
	res, _ = New(src3, nil).Find(ctx, "sub.hit.example", "domain", false)
	if res.Incomplete || len(res.Matches) != 1 {
		t.Errorf("未核对完整但已命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// first=1:回第一个命中(规则集命中排在手写字段之前),忽略 addition,只查到这个命中就停
	src = newFake()
	s = New(src, nil)
	res, err := s.Find(ctx, "www.netflix.com", "domain", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.First == nil || res.First.Source != SourceRuleset || res.First.Name != "流媒体" || res.First.Type != "geosite" ||
		res.First.Value != "geosite-netflix" || res.First.PolicyID != "a" || res.Addition != nil {
		t.Errorf("first = %+v addition=%+v", res.First, res.Addition)
	}
	if len(res.Matches) != 1 {
		t.Errorf("first 模式 matches = %+v", res.Matches)
	}
	if !reflect.DeepEqual(src.calls, []string{"geosite-netflix"}) {
		t.Errorf("first 命中后不该再核对其它规则集: calls=%v", src.calls)
	}
	// 没命中 first 应为 nil,incomplete=false
	res, _ = s.Find(ctx, "nothing.example", "", true)
	if res.First != nil || res.Incomplete {
		t.Errorf("没命中 first = %+v incomplete=%v", res, res.Incomplete)
	}
	// 526:first 仍校验传入的 type(不再忽略 type 自动判断)
	var in *InputError
	if _, err := s.Find(ctx, "www.netflix.com", "ip", true); !errors.As(err, &in) {
		t.Errorf("first + 不匹配 type 应报 InputError,得到 %v", err)
	}
}

func TestFindWithOriginal(t *testing.T) {
	src := newFake()
	src.routing.Policies = []policyentries.Policy{
		{ID: "s", Name: "Speed", Enabled: true, Domain: []string{"speed.cloudflare.com"}},
		{ID: "p", Name: "单IP", Enabled: true, IPCidr: []string{"142.251.215.130/32"}},
	}
	s := New(src, nil)
	ctx := context.Background()
	// 后缀查询 + original 匹配后缀时,用 original 完整域名核对命中;addition 仍是后缀目标
	res, err := s.Find(ctx, "cloudflare.com", "domain_suffix", false)
	if err != nil || len(res.Matches) != 0 || res.Incomplete {
		t.Fatalf("无 original 的 suffix 查询 = %+v err=%v", res, err)
	}
	res, err = s.FindWithOriginal(ctx, "cloudflare.com", "domain_suffix", "speed.cloudflare.com", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 1 || res.Matches[0].Name != "Speed" || res.Matches[0].Type != "domain" || res.Matches[0].Value != "speed.cloudflare.com" {
		t.Errorf("original suffix 命中 = %+v", res.Matches)
	}
	if res.Addition == nil || *res.Addition != (Addition{"domain_suffix", "cloudflare.com"}) {
		t.Errorf("addition 应按 target 计算: %+v", res.Addition)
	}
	if res.ProbeTarget != "speed.cloudflare.com" {
		t.Errorf("original 命中时 probeTarget = %q,想要 speed.cloudflare.com", res.ProbeTarget)
	}
	// original 不匹配后缀 → 仍按 target 核对
	res, _ = s.FindWithOriginal(ctx, "cloudflare.com", "domain_suffix", "example.org", false)
	if len(res.Matches) != 0 {
		t.Errorf("不匹配 suffix 的 original 不该改变结果: %+v", res.Matches)
	}
	// ip_cidr 查询:original 落在 CIDR 内时按 original 地址核对
	res, _ = s.Find(ctx, "142.251.215.128/25", "ip_cidr", false)
	if len(res.Matches) != 0 {
		t.Errorf("按掩码网络地址 .128 不该命中 .130/32: %+v", res.Matches)
	}
	if res.ProbeTarget != "" {
		t.Errorf("非 /32 的 ip_cidr 无 original 时 probeTarget 应为空: %q", res.ProbeTarget)
	}
	res, _ = s.FindWithOriginal(ctx, "142.251.215.128/25", "ip_cidr", "142.251.215.130", false)
	if len(res.Matches) != 1 || res.Matches[0].Name != "单IP" || res.ProbeTarget != "142.251.215.130" {
		t.Errorf("original IP 命中 = %+v probe=%q", res.Matches, res.ProbeTarget)
	}
	// 462/526:方括号 IPv4 的 original 不合法,忽略
	res, _ = s.FindWithOriginal(ctx, "142.251.215.128/25", "ip_cidr", "[142.251.215.130]", false)
	if len(res.Matches) != 0 || res.ProbeTarget != "" {
		t.Errorf("方括号 IPv4 original 应忽略: %+v probe=%q", res.Matches, res.ProbeTarget)
	}
	// original 不在 CIDR 内 → 忽略
	res, _ = s.FindWithOriginal(ctx, "142.251.215.128/25", "ip_cidr", "8.8.8.8", false)
	if len(res.Matches) != 0 {
		t.Errorf("不在 CIDR 内的 original 不该命中: %+v", res.Matches)
	}
}

func TestFindIP(t *testing.T) {
	src := newFake()
	src.routing.Policies = []policyentries.Policy{
		{ID: "a", Name: "流媒体", Enabled: true, Rulesets: []string{"geosite-netflix"}, IPCidr: []string{"8.8.8.0/24"}},
		{ID: "b", Name: "国内", Enabled: true, Rulesets: []string{"geosite-cn"}, IPCidr: []string{"2001:db8::/32"}},
		{ID: "g", Name: "Google", Enabled: true, Rulesets: []string{"geoip-google"}},
	}
	src.ruleSets["geoip-google"] = rs(re("ip_cidr", "142.251.215.0/24"))
	s := New(src, nil)
	ctx := context.Background()
	res, err := s.Find(ctx, "8.8.8.8", "ip", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 1 || res.Matches[0].Value != "8.8.8.0/24" || !res.Matches[0].Removable || res.Incomplete {
		t.Errorf("IP 命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// ip_cidr 取掩码后的网络地址核对
	if res.ProbeTarget != "8.8.8.8" {
		t.Errorf("ip 查询 probeTarget = %q", res.ProbeTarget)
	}
	res, _ = s.Find(ctx, "8.8.8.0/25", "ip_cidr", false)
	if len(res.Matches) != 1 || res.ProbeTarget != "" {
		t.Errorf("/25 网络地址 8.8.8.0 应命中 /24 且 probe 为空: %+v probe=%q", res.Matches, res.ProbeTarget)
	}
	res, _ = s.Find(ctx, "8.8.8.8/32", "ip_cidr", false)
	if res.ProbeTarget != "8.8.8.8" {
		t.Errorf("/32 查询 probeTarget = %q", res.ProbeTarget)
	}
	res, _ = s.Find(ctx, "8.8.0.0/16", "ip_cidr", false)
	if len(res.Matches) != 0 {
		t.Errorf("8.8.0.0/16 网络地址 8.8.0.0 不该命中 8.8.8.0/24: %+v", res.Matches)
	}
	// 142.251.215.1/16 掩码后是 142.251.0.0,不该命中 geoip-google 的 142.251.215.0/24; /24 命中
	res, _ = s.Find(ctx, "142.251.215.1/16", "ip_cidr", false)
	if len(res.Matches) != 0 {
		t.Errorf("/16 应按网络地址 142.251.0.0 核对: %+v", res.Matches)
	}
	res, _ = s.Find(ctx, "142.251.215.1/24", "ip_cidr", false)
	if len(res.Matches) != 1 || res.Matches[0].Type != "geoip" || res.Matches[0].Value != "geoip-google" {
		t.Errorf("/24 应命中 geoip-google: %+v", res.Matches)
	}
	// IPv6
	res, _ = s.Find(ctx, "2001:db8::1", "ip", false)
	if len(res.Matches) != 1 || res.Matches[0].PolicyID != "b" || res.Incomplete {
		t.Errorf("IPv6 命中 = %+v incomplete=%v", res.Matches, res.Incomplete)
	}
	// 域名条目不会被 IP 命中
	res, _ = s.Find(ctx, "1.2.3.4", "ip", false)
	if len(res.Matches) != 0 || res.Addition == nil || res.Addition.Value != "1.2.3.4/32" || res.Incomplete {
		t.Errorf("无命中: %+v %+v incomplete=%v", res.Matches, res.Addition, res.Incomplete)
	}
}

func TestParseOriginal(t *testing.T) {
	cases := []struct {
		in, want string
		isIP, ok bool
	}{
		{"WWW.Example.COM.", "www.example.com", false, true},
		{"*.mail.google.com", "", false, false},
		{".example.com", "", false, false},
		{"mail.google.com..", "", false, false},
		{"142.251.215.130", "142.251.215.130", true, true},
		{"[142.251.215.130]", "", false, false},
		{"[2001:db8::5]", "2001:db8::5", true, true},
		{"2001:db8::5", "2001:db8::5", true, true},
		{"fe80::1%eth0", "", false, false},
		{"a b.com", "", false, false},
	}
	for _, c := range cases {
		got, ip, ok := parseOriginal(c.in)
		if got != c.want || ip != c.isIP || ok != c.ok {
			t.Errorf("parseOriginal(%q) = %q,%v,%v;想要 %q,%v,%v", c.in, got, ip, ok, c.want, c.isIP, c.ok)
		}
	}
}

func TestFindErrors(t *testing.T) {
	src := newFake()
	src.err = ErrCoreUnavailable
	if _, err := New(src, nil).Find(context.Background(), "a.com", "domain", false); !errors.Is(err, ErrCoreUnavailable) {
		t.Errorf("err = %v", err)
	}
	var in *InputError
	if _, err := New(newFake(), nil).Find(context.Background(), "not valid", "domain", false); !errors.As(err, &in) {
		t.Errorf("err = %v", err)
	}
}

// memStore 是内存版站点集存储:change 返回错误就什么都不留(和真实存储一样)。
type memStore struct {
	list      []any
	overrides []any
	writes    int
}

func (m *memStore) UpdatePolicies(_ context.Context, change func([]any) ([]any, error)) ([]any, error) {
	next, err := change(profile.Clone(m.list).([]any))
	if err != nil {
		return nil, err
	}
	m.list = next
	m.writes++
	return next, nil
}

func (m *memStore) UpdateTargetOverrides(_ context.Context, change func([]any) ([]any, error)) ([]any, error) {
	cur := m.overrides
	if cur == nil {
		cur = []any{}
	}
	next, err := change(profile.Clone(cur).([]any))
	if err != nil {
		return nil, err
	}
	m.overrides = next
	m.writes++
	return next, nil
}

func policyList() []any {
	return []any{
		map[string]any{"id": "a", "name": "流媒体", "domainSuffix": []any{"netflix.com"}, "notes": map[string]any{"domainSuffix:netflix.com": "备注", "ruleset:geosite-cn": "别动"}},
		map[string]any{"name": "没写 id", "enabled": true}, // id 按核心的规矩 = policy-1
		map[string]any{"id": "off", "name": "停用的", "enabled": false},
	}
}

func TestAdd(t *testing.T) {
	ms := &memStore{list: policyList()}
	s := New(newFake(), ms)
	ctx := context.Background()

	c, err := s.Add(ctx, "Www.Example.com.", "domain", []string{"a", "policy-1", "a"})
	if err != nil || !c.Changed {
		t.Fatalf("Add = %+v, %v", c, err)
	}
	for _, id := range []string{"a", "policy-1"} {
		m, _ := findPolicy(ms.list, id)
		if got := strList(m["domain"]); !reflect.DeepEqual(got, []string{"www.example.com"}) {
			t.Errorf("%s 的 domain = %v", id, got)
		}
	}
	// 重复添加(规整后相同)→ 没变化、不写盘
	w := ms.writes
	c, err = s.Add(ctx, "WWW.EXAMPLE.COM", "domain", []string{"a"})
	if err != nil || c.Changed || ms.writes != w {
		t.Errorf("重复添加应无变化: %+v %v writes %d→%d", c, err, w, ms.writes)
	}
	// 后缀 / IP / IP 段落到各自的键
	if _, err := s.Add(ctx, "example.org", "domain_suffix", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(ctx, "9.9.9.9", "ip", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(ctx, "10.1.2.3/8", "ip_cidr", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	m, _ := findPolicy(ms.list, "a")
	if got := strList(m["domainSuffix"]); !reflect.DeepEqual(got, []string{"netflix.com", "example.org"}) {
		t.Errorf("domainSuffix = %v", got)
	}
	if got := strList(m["ipCidr"]); !reflect.DeepEqual(got, []string{"9.9.9.9/32", "10.0.0.0/8"}) {
		t.Errorf("ipCidr = %v", got)
	}
	// 已有的 IP 段换种写法再加,也算重复
	m["ipCidr"] = []any{"10.5.5.5/8"}
	if c, _ := s.Add(ctx, "10.0.0.0/8", "ip_cidr", []string{"a"}); c.Changed {
		t.Errorf("10.5.5.5/8 与 10.0.0.0/8 是同一段")
	}
}

func TestAddErrorsWriteNothing(t *testing.T) {
	ms := &memStore{list: policyList()}
	s := New(newFake(), ms)
	ctx := context.Background()
	before := profile.Clone(ms.list)
	cases := []struct {
		name string
		ids  []string
		typ  string
		text string
	}{
		{"没选分流组", nil, "domain", "a.com"},
		{"空白 id", []string{"  "}, "domain", "a.com"},
		{"不存在", []string{"a", "nope"}, "domain", "a.com"}, // 第一个已改,第二个不存在 → 整体不写
		{"已停用", []string{"off"}, "domain", "a.com"},
		{"目标不合法", []string{"a"}, "domain", "not valid"},
		{"缺类型", []string{"a"}, "", "a.com"},
		{"太多", make([]string, 65), "domain", "a.com"},
	}
	for i := range cases[6].ids {
		cases[6].ids[i] = string(rune('a'+i%26)) + string(rune('0'+i/26))
	}
	for _, c := range cases {
		var in *InputError
		if _, err := s.Add(ctx, c.text, c.typ, c.ids); !errors.As(err, &in) {
			t.Errorf("%s: 应报 InputError,得到 %v", c.name, err)
		}
		if !reflect.DeepEqual(ms.list, before) || ms.writes != 0 {
			t.Fatalf("%s: 出错时不该留下改动", c.name)
		}
	}
}

func TestRemove(t *testing.T) {
	ms := &memStore{list: policyList()}
	s := New(newFake(), ms)
	ctx := context.Background()

	c, err := s.Remove(ctx, RemoveRequest{Source: SourcePolicy, PolicyID: "a", Type: "domain_suffix", Value: "NetFlix.com"})
	if err != nil || !c.Changed {
		t.Fatalf("Remove = %+v, %v", c, err)
	}
	m, _ := findPolicy(ms.list, "a")
	if got := strList(m["domainSuffix"]); len(got) != 0 {
		t.Errorf("domainSuffix = %v", got)
	}
	notes := m["notes"].(map[string]any)
	if _, ok := notes["domainSuffix:netflix.com"]; ok {
		t.Errorf("备注应一并删掉: %v", notes)
	}
	if notes["ruleset:geosite-cn"] != "别动" {
		t.Errorf("别的备注不该动: %v", notes)
	}
	// 再删一次:511 返回冲突(错误)
	var ce *ConflictError
	if _, err := s.Remove(ctx, RemoveRequest{Source: SourcePolicy, PolicyID: "a", Type: "domain_suffix", Value: "netflix.com"}); !errors.As(err, &ce) {
		t.Errorf("再删应报 ConflictError,得到 %v", err)
	}
	// camelCase 的类型名也认
	m["ipCidr"] = []any{"1.1.1.0/24"}
	if c, err := s.Remove(ctx, RemoveRequest{Source: SourcePolicy, PolicyID: "a", Type: "ipCidr", Value: "1.1.1.9/24"}); err != nil || !c.Changed {
		t.Errorf("camelCase 类型应能删: %+v %v", c, err)
	}
	// 错误
	bad := []RemoveRequest{
		{Source: SourceRuleset, PolicyID: "a", Type: "domain_suffix", Value: "x.com"},
		{Source: SourcePolicy, PolicyID: "a", Type: "domain_regex", Value: "x"},
		{Source: SourcePolicy, PolicyID: "", Type: "domain", Value: "x.com"},
		{Source: SourcePolicy, PolicyID: "a", Type: "domain", Value: " "},
	}
	for _, r := range bad {
		var in *InputError
		if _, err := s.Remove(ctx, r); !errors.As(err, &in) {
			t.Errorf("%+v 应报 InputError,得到 %v", r, err)
		}
	}
	var conflict *ConflictError
	if _, err := s.Remove(ctx, RemoveRequest{Source: SourcePolicy, PolicyID: "nope", Type: "domain", Value: "x.com"}); !errors.As(err, &conflict) {
		t.Errorf("不存在的站点集应报 ConflictError,得到 %v", err)
	}
}

// 用真实的档案服务和存储跑一遍增删:确认 UpdatePolicies 与 Check 配合,档案里别的东西不动。
func TestAddRemoveOnRealProfile(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	prof := profile.New(st, nil, nil)
	ctx := context.Background()
	if _, err := prof.Patch(ctx, map[string]any{
		"ipv6":    true,
		"routing": map[string]any{"policies": policyList()},
	}); err != nil {
		t.Fatal(err)
	}
	s := New(newFake(), prof)
	if c, err := s.Add(ctx, "api.example.com", "domain", []string{"policy-1"}); err != nil || !c.Changed {
		t.Fatalf("Add = %+v, %v", c, err)
	}
	got, _ := prof.Get(ctx)
	if got["ipv6"] != true {
		t.Errorf("档案别的字段被动了: ipv6 = %v", got["ipv6"])
	}
	pol := got["routing"].(map[string]any)["policies"].([]any)
	if len(pol) != 3 {
		t.Fatalf("站点集个数变了: %d", len(pol))
	}
	if d := strList(pol[1].(map[string]any)["domain"]); !reflect.DeepEqual(d, []string{"api.example.com"}) {
		t.Errorf("domain = %v", d)
	}
	if c, err := s.Remove(ctx, RemoveRequest{Source: SourcePolicy, PolicyID: "policy-1", Type: "domain", Value: "api.example.com"}); err != nil || !c.Changed {
		t.Fatalf("Remove = %+v, %v", c, err)
	}
	got, _ = prof.Get(ctx)
	pol = got["routing"].(map[string]any)["policies"].([]any)
	if d := strList(pol[1].(map[string]any)["domain"]); len(d) != 0 {
		t.Errorf("删完 domain = %v", d)
	}
}
