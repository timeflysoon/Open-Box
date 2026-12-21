package routing

import (
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/core/internal/clientroutes"
)

// 511 实测的域名指定上游(档案 dns.domainUpstreams):
//   - server tag 从 dns-domain-0 起编号,停用规则不占号;同一台上游(含生效 bootstrap)只建一个 server;
//   - dns.rules 先精确域名(domain)后后缀(domainSuffix),各自保持规则顺序,相邻同 tag 合并 domains 去重;
//   - 后缀域名按长度从长到短稳定排序;
//   - split=true:servers 重写之后 / 代理之前,rules 在 HTTPS 空应答与域名过滤之后、直连主机之前;
//   - split=false:servers 重写之后 / 终端自定义 DNS 与 dns-local 之前,rules 在本地主机名与域名过滤之后。

func duRule(mt string, domains []any, proto, server string, extra obj) obj {
	r := obj{"id": "du-1", "enabled": true, "matchType": mt, "domains": domains, "server": server}
	if proto != "" {
		r["protocol"] = proto
	}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func duProfile(rules []any, enabled bool) obj {
	return skProfile(obj{"domainUpstreams": obj{"enabled": enabled, "rules": rules}}, nil)
}

// duRulesOf:取 dns.rules 里 server 以 dns-domain- 开头的规则。
func duRulesOf(t *testing.T, res DNSResult) []any {
	t.Helper()
	out := []any{}
	rules, _ := res.DNS["rules"].([]any)
	for _, r := range rules {
		if s, ok := r.(obj)["server"].(string); ok && strings.HasPrefix(s, "dns-domain-") {
			out = append(out, r)
		}
	}
	return out
}

// duServersOf:取 dns.servers 里的 dns-domain-* 主条目(不含 -bootstrap)。
func duServersOf(t *testing.T, res DNSResult) []obj {
	t.Helper()
	out := []obj{}
	servers, _ := res.DNS["servers"].([]any)
	for _, s := range servers {
		if m, ok := s.(obj); ok {
			if tag, _ := m["tag"].(string); strings.HasPrefix(tag, "dns-domain-") && !strings.HasSuffix(tag, "-bootstrap") {
				out = append(out, m)
			}
		}
	}
	return out
}

func serverTags(res DNSResult) []string {
	tags := []string{}
	servers, _ := res.DNS["servers"].([]any)
	for _, s := range servers {
		if m, ok := s.(obj); ok {
			if tag, _ := m["tag"].(string); tag != "" {
				tags = append(tags, tag)
			}
		}
	}
	return tags
}

func TestDomainUpstreamsBasics(t *testing.T) {
	// 没有这个键、enabled 为假、rules 不是数组:一条都不写。
	base, _ := BuildDNS(skProfile(obj{}, nil), skOpts())
	for _, p := range []any{
		skProfile(obj{}, nil),
		duProfile([]any{duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil)}, false),
		skProfile(obj{"domainUpstreams": obj{"enabled": true, "rules": "x"}}, nil),
		skProfile(obj{"domainUpstreams": obj{"enabled": true}}, nil),
	} {
		res, err := BuildDNS(p, skOpts())
		if err != nil {
			t.Fatal(err)
		}
		if len(duRulesOf(t, res)) != 0 || len(duServersOf(t, res)) != 0 {
			t.Errorf("不该生成域名指定上游:%+v", res.DNS)
		}
		if !reflect.DeepEqual(res.DNS["rules"], base.DNS["rules"]) {
			t.Errorf("规则应与没有这个功能时一致")
		}
	}

	// 一条规则:server 建在 dns-domain-0;规则排在本地主机名之后、HTTPS 空应答之后。
	p := duProfile([]any{duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil)}, true)
	res, err := BuildDNS(p, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := duServersOf(t, res), []obj{{"type": "udp", "tag": "dns-domain-0", "server": "8.8.8.8"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("server = %+v,想要 %+v", got, want)
	}
	if got, want := duRulesOf(t, res), []any{obj{"domain": []string{"a.example"}, "server": "dns-domain-0"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rules = %+v,想要 %+v", got, want)
	}
	rules := res.DNS["rules"].([]any)
	if !reflect.DeepEqual(rules[2], skHTTPS) {
		t.Errorf("HTTPS 空答应在两条本地主机名规则之后:%+v", rules[2])
	}
	if !reflect.DeepEqual(rules[3], obj{"domain": []string{"a.example"}, "server": "dns-domain-0"}) {
		t.Errorf("域名指定上游应排在 HTTPS 空应答之后:%+v", rules[3])
	}
}

func TestDomainUpstreamsNormalize(t *testing.T) {
	// 域名规整 + 精确规则相邻同 tag 合并 + 后缀按长度/字典序排。
	p := duProfile([]any{
		duRule("domain", []any{"  A.Example.  ", "A.example", "", "  ", "*.wild.example", "bad*name", 5.0}, "", "8.8.8.8", nil),
		duRule("domainSuffix", []any{"*.corp.example.", "plain.example", ".other.example", "*."}, "", "8.8.8.8", nil),
		duRule("weird", []any{"x.example"}, "", "8.8.8.8", nil),
	}, true)
	res, err := BuildDNS(p, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	want := []any{
		obj{"domain": []string{"a.example", "x.example"}, "server": "dns-domain-0"},
		obj{"domain_suffix": []string{"plain.example", "other.example", "corp.example"}, "server": "dns-domain-0"},
	}
	if got := duRulesOf(t, res); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules:\n got %+v\nwant %+v", got, want)
	}
	if got := len(duServersOf(t, res)); got != 1 {
		t.Errorf("同一台上游应只有一个 server,实际 %d 个", got)
	}

	// 单条规则最多 64 个域名(与面板一致)。
	domains := []any{}
	for i := 0; i < 70; i++ {
		domains = append(domains, "d"+string(rune('a'+i%26))+string(rune('0'+i/26))+".example")
	}
	res, _ = BuildDNS(duProfile([]any{duRule("domain", domains, "", "8.8.8.8", nil)}, true), skOpts())
	got := duRulesOf(t, res)[0].(obj)["domain"].([]string)
	if len(got) != MaxDomainUpstreamDomains {
		t.Errorf("单条规则最多 %d 个域名,实际 %d", MaxDomainUpstreamDomains, len(got))
	}
}

func TestDomainUpstreamsTargets(t *testing.T) {
	// 不同上游按首次出现顺序编号 dns-domain-0、1、2;域名 DoT 带 bootstrap;相邻同 tag 精确规则合并。
	p := duProfile([]any{
		duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil),
		duRule("domain", []any{"b.example"}, "tcp", "9.9.9.9", obj{"port": 5353.0}),
		duRule("domain", []any{"c.example"}, "tls", "dns.google", nil),
		duRule("domain", []any{"d.example"}, "tls", "dns.google", nil),
	}, true)
	res, err := BuildDNS(p, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	servers := duServersOf(t, res)
	if len(servers) != 3 {
		t.Fatalf("应有 3 个 server(第三、四条同一台),实际 %+v", servers)
	}
	if !reflect.DeepEqual(servers[0], obj{"type": "udp", "tag": "dns-domain-0", "server": "8.8.8.8"}) {
		t.Errorf("udp = %+v", servers[0])
	}
	if !reflect.DeepEqual(servers[1], obj{"type": "tcp", "tag": "dns-domain-1", "server": "9.9.9.9", "server_port": 5353}) {
		t.Errorf("tcp + 自定义端口 = %+v", servers[1])
	}
	if !reflect.DeepEqual(servers[2], obj{"type": "tls", "tag": "dns-domain-2", "server": "dns.google", "domain_resolver": "dns-domain-2-bootstrap"}) {
		t.Errorf("域名 DoT = %+v", servers[2])
	}
	var boot obj
	for _, s := range res.DNS["servers"].([]any) {
		if m := s.(obj); m["tag"] == "dns-domain-2-bootstrap" {
			boot = m
		}
	}
	if !reflect.DeepEqual(boot, obj{"type": "udp", "tag": "dns-domain-2-bootstrap", "server": "223.5.5.5"}) {
		t.Errorf("bootstrap = %+v", boot)
	}
	if got, want := duRulesOf(t, res), []any{
		obj{"domain": []string{"a.example"}, "server": "dns-domain-0"},
		obj{"domain": []string{"b.example"}, "server": "dns-domain-1"},
		obj{"domain": []string{"c.example", "d.example"}, "server": "dns-domain-2"},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %+v,想要 %+v", got, want)
	}

	// 停用的规则整条跳过(不占号);写坏的上游退回「上游 DNS」。
	p2 := duProfile([]any{
		obj{"id": "x", "enabled": false, "matchType": "domain", "domains": []any{"skip.example"}, "server": "8.8.8.8"},
		duRule("domain", []any{"bad.example"}, "", "不是地址", nil),
		duRule("domain", []any{"noserver.example"}, "", "", nil),
		duRule("domain", []any{}, "", "8.8.8.8", nil),
	}, true)
	res, err = BuildDNS(p2, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	got := duRulesOf(t, res)
	if len(got) != 1 || got[0].(obj)["server"] != "dns-domain-0" {
		t.Fatalf("只应留下写坏地址那条(退回上游 DNS,编号从 0 起):%+v", got)
	}
	if servers := duServersOf(t, res); !reflect.DeepEqual(servers, []obj{{"type": "udp", "tag": "dns-domain-0", "server": "223.5.5.5"}}) {
		t.Errorf("写坏的地址应退回上游 DNS:%+v", servers)
	}
}

func TestDomainUpstreams511OrderMergeDedupe(t *testing.T) {
	// 规则分精确 / 后缀两段;同 tag 的精确规则被后缀隔开也合并;后缀合并后按长度降序+字典序。
	p := skProfile(obj{
		"mode": "dnsmasq",
		"domainUpstreams": obj{"enabled": true, "rules": []any{
			duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil),
			duRule("domainSuffix", []any{"short.example", "longer.example"}, "", "9.9.9.9", nil),
			duRule("domain", []any{"a.example", "b.example"}, "", "8.8.8.8", nil),
			duRule("domainSuffix", []any{"*.longer.example", "x.example"}, "", "9.9.9.9", nil),
		}},
	}, nil)
	res, err := BuildDNS(p, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := serverTags(res), []string{"dns-direct", "dns-domain-0", "dns-domain-1", "dns-proxy"}; !reflect.DeepEqual(got, want) {
		t.Errorf("split=true servers 顺序 = %v,想要 %v", got, want)
	}
	want := []any{
		obj{"domain": []string{"a.example", "b.example"}, "server": "dns-domain-0"},
		obj{"domain_suffix": []string{"longer.example", "short.example", "x.example"}, "server": "dns-domain-1"},
	}
	if got := duRulesOf(t, res); !reflect.DeepEqual(got, want) {
		t.Errorf("rules = %+v,想要 %+v", got, want)
	}
	// HTTPS 空应答在域名规则之前。
	rules := res.DNS["rules"].([]any)
	if !reflect.DeepEqual(rules[0], skHTTPS) || !reflect.DeepEqual(rules[1], want[0]) || !reflect.DeepEqual(rules[2], want[1]) {
		t.Errorf("规则顺序应 HTTPS → 域名规则:%+v", rules[:3])
	}

	// bootstrap 生效值参与同一台判定:显式写成默认(上游 DNS udp 53)与不写合并;不同 bootstrap 另起一台。
	p2 := duProfile([]any{
		duRule("domain", []any{"a.example"}, "tls", "dns.google", nil),
		duRule("domain", []any{"b.example"}, "tls", "dns.google", obj{"bootstrap": obj{"server": "223.5.5.5", "protocol": "udp", "port": 53.0}}),
		duRule("domain", []any{"c.example"}, "tls", "dns.google", obj{"bootstrap": obj{"server": "1.1.1.1"}}),
	}, true)
	res, err = BuildDNS(p2, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	wantRules := []any{
		obj{"domain": []string{"a.example", "b.example"}, "server": "dns-domain-0"},
		obj{"domain": []string{"c.example"}, "server": "dns-domain-1"},
	}
	if got := duRulesOf(t, res); !reflect.DeepEqual(got, wantRules) {
		t.Errorf("bootstrap 判定:%+v,想要 %+v", got, wantRules)
	}
	if servers := duServersOf(t, res); len(servers) != 2 {
		t.Errorf("应有 2 个 server:%+v", servers)
	}

	// IP 上游的 bootstrap 被忽略,不影响同一台判定。
	p3 := duProfile([]any{
		duRule("domain", []any{"a.example"}, "tls", "8.8.8.8", obj{"bootstrap": obj{"server": "1.1.1.1"}}),
		duRule("domain", []any{"b.example"}, "tls", "8.8.8.8", nil),
	}, true)
	res, _ = BuildDNS(p3, skOpts())
	if got := duRulesOf(t, res); len(got) != 1 {
		t.Errorf("IP 上游 bootstrap 应忽略并合并:%+v", got)
	}
	if servers := duServersOf(t, res); len(servers) != 1 || servers[0]["tag"] != "dns-domain-0" {
		t.Errorf("IP 上游只应一台 server:%+v", servers)
	}

	// 协议缺省时按 https:// 地址头推断;DoH 地址内嵌端口优先、没写端口用 443(忽略规则 port 字段),空/根路径 → /dns-query。
	for _, tc := range []struct {
		name string
		rule obj
		want obj
	}{
		{"IP HTTPS 无协议、根路径、忽略 port", obj{"id": "a", "enabled": true, "matchType": "domain", "domains": []any{"a.example"}, "server": "https://8.8.8.8/", "port": 5353.0},
			obj{"type": "https", "tag": "dns-domain-0", "server": "8.8.8.8", "path": "/dns-query"}},
		{"域名 HTTPS 无协议、内嵌端口", obj{"id": "a", "enabled": true, "matchType": "domain", "domains": []any{"a.example"}, "server": "https://dns.google:8443/q"},
			obj{"type": "https", "tag": "dns-domain-0", "server": "dns.google", "server_port": 8443, "path": "/q", "domain_resolver": "dns-domain-0-bootstrap"}},
	} {
		res, err := BuildDNS(duProfile([]any{tc.rule}, true), skOpts())
		if err != nil {
			t.Fatal(err)
		}
		servers := duServersOf(t, res)
		if len(servers) != 1 || !reflect.DeepEqual(servers[0], tc.want) {
			t.Errorf("%s: %+v,想要 %+v", tc.name, servers, tc.want)
		}
	}
}

func TestDomainUpstreamsNoSplit(t *testing.T) {
	// split=false:域名指定上游的 server 紧跟重写、排在终端自定义 DNS 与 dns-local 之前;
	// rules 排在本地主机名、域名过滤之后,终端自定义 DNS 之前。
	p := duProfile([]any{duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil)}, true)
	dns := p["dns"].(obj)
	dns["split"] = false
	dns["mode"] = "dnsmasq"
	res, err := BuildDNS(p, skOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := serverTags(res), []string{"dns-direct", "dns-domain-0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("split=false servers = %v,想要 %v", got, want)
	}
	rules := res.DNS["rules"].([]any)
	if len(rules) != 1 || !reflect.DeepEqual(rules[0], obj{"domain": []string{"a.example"}, "server": "dns-domain-0"}) {
		t.Fatalf("split=false 规则 = %+v", rules)
	}

	// 带自定义 DNS 的终端:server 顺序 direct → rewrite → domain → clientDNS → local;
	// 规则 rewrite → 终端本地 → 域名规则 → 终端自定义。
	p2 := duProfile([]any{duRule("domain", []any{"a.example"}, "", "8.8.8.8", nil)}, true)
	dns2 := p2["dns"].(obj)
	dns2["split"] = false
	dns2["mode"] = "dnsmasq"
	dns2["rewrite"] = obj{"enabled": true, "initialized": 1, "rules": []any{obj{"id": "rw-1", "enabled": true, "source": "s.example", "domain": "t.example", "addresses": []any{}}}}
	o := skOpts()
	o.ClientRoutes = []clientroutes.Route{{ID: "r1", Name: "T", Match: "ip", Sources: []string{"192.168.1.10"}, DNSTag: "dns-terminal-custom-r1.upstream"}}
	o.ClientDNSServers = []map[string]any{{"type": "https", "tag": "dns-terminal-custom-r1.upstream", "server": "223.5.5.5"}}
	res, err = BuildDNS(p2, o)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := serverTags(res), []string{"dns-direct", "dns-rewrite", "dns-domain-0", "dns-terminal-custom-r1.upstream", "dns-local"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("split=false 带终端自定义 servers = %v,想要 %v", got, want)
	}
	rules2 := res.DNS["rules"].([]any)
	if len(rules2) != 5 {
		t.Fatalf("应有 rewrite/终端本地×2/域名规则/终端自定义 5 条:%+v", rules2)
	}
	if rules2[0].(obj)["server"] != "dns-rewrite" || rules2[1].(obj)["server"] != "dns-local" || rules2[2].(obj)["server"] != "dns-local" {
		t.Errorf("前几条应为 rewrite + 终端本地:%+v", rules2[:3])
	}
	if !reflect.DeepEqual(rules2[3], obj{"domain": []string{"a.example"}, "server": "dns-domain-0"}) {
		t.Errorf("域名规则位置:%+v", rules2[3])
	}
	if rules2[4].(obj)["server"] != "dns-terminal-custom-r1.upstream" {
		t.Errorf("终端自定义应在域名规则之后:%+v", rules2[4])
	}
}
