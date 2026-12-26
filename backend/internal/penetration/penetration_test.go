package penetration

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
	"github.com/timeflysoon/Open-Box/backend/internal/routedecide"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

const cfgJSON = `{
 "route": {"final": "其他", "rules": [
  {"action": "sniff"},
  {"ip_is_private": true, "outbound": "direct"},
  {"network": "udp", "port": [123], "outbound": "direct"},
  {"rule_set": ["obnode-direct"], "outbound": "direct"},
  {"rule_set": ["geosite-openai"], "outbound": "AI"},
  {"domain_suffix": ["ads.example"], "action": "reject"},
  {"rule_set": ["geosite-cn"], "outbound": "国内"}
 ]},
 "outbounds": [{"tag":"direct","type":"direct"},{"tag":"AI","type":"selector"},{"tag":"其他","type":"selector"},{"tag":"国内","type":"selector"},{"tag":"hk-01","type":"shadowsocks"},{"tag":"jp-01","type":"shadowsocks"}]
}`

type sets map[string][]string

func (s sets) Match(_ context.Context, tag, d string) (bool, error) {
	l, ok := s[tag]
	if !ok {
		return false, errors.New("规则集读不到")
	}
	for _, x := range l {
		if dnsdecide.SuffixMatch(x, d) {
			return true, nil
		}
	}
	return false, nil
}
func (s sets) MatchIP(context.Context, string, netip.Addr) (bool, error) { return false, nil }

type dns struct {
	d   *dnsdecide.Decision
	err error
}

func (f dns) PredictPlain(context.Context, string) (*dnsdecide.Decision, error) {
	return f.d, f.err
}

func svc(t *testing.T, ps []singbox.KernelProxy, perr error) *Service {
	t.Helper()
	return &Service{
		Config: func() (map[string]any, error) {
			var m map[string]any
			return m, json.Unmarshal([]byte(cfgJSON), &m)
		},
		Sets: func(map[string]any) routedecide.Sets {
			return sets{"obnode-direct": {"airport.example"}, "geosite-openai": {"openai.com"}, "geosite-cn": {"baidu.com"}}
		},
		DNS:     dns{d: &dnsdecide.Decision{}},
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) { return ps, perr },
	}
}

var proxies = []singbox.KernelProxy{
	{Name: "AI", Now: "hk-01"}, {Name: "其他", Now: "jp-01"}, {Name: "国内", Now: "direct"},
	{Name: "hk-01"}, {Name: "jp-01"},
}

func TestQueryMatchedChainAndOwner(t *testing.T) {
	r, err := svc(t, proxies, nil).Query(context.Background(), "Chat.OpenAI.com.")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Matched.Index != 4 || r.Matched.Outbound != "AI" {
		t.Fatalf("%+v", r.Matched)
	}
	if r.Owner == nil || r.Owner.Kind != "policy" || r.Owner.Name != "AI" {
		t.Fatalf("%+v", r.Owner)
	}
	// finalOutbound 是命中规则指向的出站(上游 v0.1.511 的口径),不是链末尾的节点。
	if strings.Join(r.Chain, ">") != "AI>hk-01" || r.FinalOutbound == nil || *r.FinalOutbound != "AI" {
		t.Fatalf("%v %v", r.Chain, r.FinalOutbound)
	}
	// 手写的 ip_is_private 没有目的地址时按「不命中」算,不记前提(上游 v0.1.511 真机:查不出来的域名前提 0 条);
	// NTP 那条是 network:"udp",推算的是 TCP 连接,整条跳过(上游同样跳过),也不算前提;
	// obnode-direct 对 chat.openai.com 是确定不命中,也不进前提
	if len(r.Assumed) != 0 {
		t.Fatalf("%+v", r.Assumed)
	}
	if r.DNS == nil || r.RoutingStale {
		t.Fatalf("%+v", r)
	}
}

// 每一条前提都要带 leaf / sameOutcome(上游 v0.1.462 的 api/penetration.mjs、v0.1.511 真机同一口径):
// 命中的是普通规则、命中的是拒绝,前提都要标——命中拒绝时前提的 leaf 照样给,sameOutcome 看「前提也是拒绝
// 且这次命中的也是拒绝」才算没影响。
func TestQueryAssumedLeafAndSameOutcome(t *testing.T) {
	// 三条缺端口的规则都排在命中的那两条前面(推算在第一条命中的规则处停下,之后的规则不进前提)
	const js = `{"route":{"final":"其他","rules":[
	  {"port":[443],"outbound":"direct"},
	  {"port":[8443],"outbound":"国内"},
	  {"port":[9443],"action":"reject"},
	  {"rule_set":["geosite-openai"],"outbound":"AI"},
	  {"domain_suffix":["ads.example"],"action":"reject"}]},
	 "outbounds":[{"tag":"direct","type":"direct"},{"tag":"AI","type":"selector"},{"tag":"国内","type":"selector"},{"tag":"其他","type":"selector"}]}`
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(js), &m)
	}

	// 命中 AI(叶子 hk-01):三条缺端口的前提各按自己的出站算叶子,和 hk-01 不同 → sameOutcome=false
	r, err := s.Query(context.Background(), "chat.openai.com")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Matched.Index != 3 || strings.Join(r.Chain, ">") != "AI>hk-01" {
		t.Fatalf("%+v %v", r.Matched, r.Chain)
	}
	if len(r.Assumed) != 3 {
		t.Fatalf("%+v", r.Assumed)
	}
	for _, a := range r.Assumed {
		if a.SameOutcome == nil || *a.SameOutcome {
			t.Errorf("第 %d 条前提和 hk-01 不同结果: %+v", a.Index, a)
		}
		switch a.Index {
		case 0, 1:
			if a.Leaf != "direct" {
				t.Errorf("第 %d 条前提的叶子应是 direct: %+v", a.Index, a)
			}
		case 2:
			if a.Action != "reject" || a.Leaf != "" {
				t.Errorf("前提是拒绝:不给叶子: %+v", a)
			}
		}
	}

	// 命中拒绝(没有线路):前提照样带叶子;前提自己也是拒绝、这次命中的也是拒绝 → sameOutcome=true
	r, err = s.Query(context.Background(), "x.ads.example")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Matched.Action != "reject" || len(r.Chain) != 0 {
		t.Fatalf("%+v", r.Matched)
	}
	if len(r.Assumed) != 3 {
		t.Fatalf("%+v", r.Assumed)
	}
	for _, a := range r.Assumed {
		if a.SameOutcome == nil {
			t.Fatalf("命中拒绝时前提也要标 sameOutcome: %+v", a)
		}
		switch a.Index {
		case 0, 1:
			if a.Leaf != "direct" || *a.SameOutcome {
				t.Errorf("第 %d 条前提:叶子 direct、有影响: %+v", a.Index, a)
			}
		case 2:
			if a.Action != "reject" || !*a.SameOutcome {
				t.Errorf("前提也是拒绝、这次命中的也是拒绝:算没影响: %+v", a)
			}
		}
	}
}

// 内联后的节点直连规则(规则里直接写 domain / ip_cidr、出站是内置直连)仍算「订阅和节点站点直连」
// (上游 engine/rule-owner.mjs 同一口径;2026-12-11 真机:节点服务器域名 → {kind:"builtin", name:"nodes"})。
func TestQueryInlinedNodeDirectOwner(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(`{"route":{"final":"其他","rules":[
		  {"domain":["hk.node.test"],"ip_cidr":["1.2.3.4/32"],"outbound":"direct"}]},
		 "outbounds":[{"tag":"direct","type":"direct"},{"tag":"其他","type":"selector"}]}`), &m)
	}
	// 内联后 domain 和 ip_cidr 是「且」(上游内联出来的规则就是这个形状):域名和解析出的目的地址都命中才算
	s.Resolver = &fakeResolver{addrs: []string{"1.2.3.4"}}
	r, err := s.Query(context.Background(), "hk.node.test")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Owner == nil || r.Owner.Kind != "builtin" || r.Owner.Name != "nodes" {
		t.Fatalf("%+v %+v", r.Matched, r.Owner)
	}
	// 解析不出来的域名:手写的 domain / ip_cidr 条件按不命中算,不再记「缺目标 IP」的前提
	s.Resolver = &fakeResolver{err: "没有解析出地址"}
	if r, _ = s.Query(context.Background(), "gone.example"); r.Matched != nil || len(r.Assumed) != 0 {
		t.Fatalf("%+v %+v", r.Matched, r.Assumed)
	}
}

func TestQueryFallthroughToFinal(t *testing.T) {
	r, err := svc(t, proxies, nil).Query(context.Background(), "unknown.example")
	if err != nil {
		t.Fatal(err)
	}
	// 没有规则命中、走 final:final 是站点集分组,owner 算站点集(上游 v0.1.511 对 example.com 的口径)。
	if r.Matched != nil || r.Owner == nil || r.Owner.Kind != "policy" || r.Owner.Name != "其他" || strings.Join(r.Chain, ">") != "其他>jp-01" {
		t.Fatalf("%+v %v", r, r.Chain)
	}
}

func TestQueryRejectHasNoChain(t *testing.T) {
	r, _ := svc(t, proxies, nil).Query(context.Background(), "x.ads.example")
	if r.Matched == nil || r.Matched.Action != "reject" || len(r.Chain) != 0 || r.FinalOutbound != nil {
		t.Fatalf("%+v", r)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"chain":[]`) || !strings.Contains(string(b), `"finalOutbound":null`) {
		t.Fatalf("chain 恒为数组、finalOutbound 为 null: %s", b)
	}
}

func TestQueryIPTargetAndBuiltinOwners(t *testing.T) {
	r, _ := svc(t, proxies, nil).Query(context.Background(), "192.168.1.9")
	if r.Matched.Index != 1 || r.Owner == nil || r.Owner.Kind != "builtin" || r.Owner.Name != "private" {
		t.Fatalf("%+v %+v", r.Matched, r.Owner)
	}
	if m, _ := r.DNS.(map[string]any); m["skipped"] != true {
		t.Fatalf("IP 目标不做 DNS 判定: %+v", r.DNS)
	}
	r, _ = svc(t, proxies, nil).Query(context.Background(), "x.airport.example")
	if r.Owner == nil || r.Owner.Name != "nodes" {
		t.Fatalf("%+v", r.Owner)
	}
}

func TestQueryRuleSetFailureStopsEverything(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Sets = func(map[string]any) routedecide.Sets { return sets{} }
	r, err := s.Query(context.Background(), "chat.openai.com")
	if err != nil {
		t.Fatal(err)
	}
	if r.MatchError == "" || r.Matched != nil || r.FinalOutbound != nil || len(r.Chain) != 0 || r.Assumed != nil {
		t.Fatalf("没能检查:不给结论、不给线路: %+v", r)
	}
}

func TestQueryProxyErrorKeepsFirstLayer(t *testing.T) {
	r, _ := svc(t, nil, errors.New("内核没在跑")).Query(context.Background(), "chat.openai.com")
	if r.ChainError == "" || strings.Join(r.Chain, ">") != "AI" || r.FinalOutbound != nil || r.Matched == nil {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(r.ChainError, "内核没在跑") {
		t.Fatalf("%q", r.ChainError)
	}
}

func TestQueryDNSErrorAndStale(t *testing.T) {
	s := svc(t, proxies, nil)
	s.DNS = dns{err: errors.New("boom")}
	s.Stale = func(context.Context) bool { return true }
	r, _ := s.Query(context.Background(), "chat.openai.com")
	m, _ := r.DNS.(map[string]any)
	if !strings.Contains(m["error"].(string), "boom") || !r.RoutingStale {
		t.Fatalf("%+v", r)
	}
	s.DNS = nil
	if r, _ = s.Query(context.Background(), "chat.openai.com"); r.DNS.(map[string]any)["error"] == "" {
		t.Fatalf("%+v", r.DNS)
	}
}

func TestQueryConfigErrors(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) { return nil, errors.New("读不到当前配置(还没有部署过?)") }
	if _, err := s.Query(context.Background(), "a.com"); err == nil {
		t.Fatal("读不到配置应返回 error")
	}
	s.Config = func() (map[string]any, error) { return map[string]any{}, nil }
	if _, err := s.Query(context.Background(), "a.com"); err == nil {
		t.Fatal("没有 route 段应返回 error")
	}
}

func TestParseTarget(t *testing.T) {
	ok := map[string]routedecide.Target{
		"Example.COM.":   {Domain: "example.com"},
		"1.2.3.4":        {IP: netip.MustParseAddr("1.2.3.4")},
		"::ffff:1.2.3.4": {IP: netip.MustParseAddr("1.2.3.4")},
		"2001:db8::1":    {IP: netip.MustParseAddr("2001:db8::1")},
		"  a.b-c.com ":   {Domain: "a.b-c.com"},
	}
	for in, want := range ok {
		got, err := ParseTarget(in)
		if err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "  ", "-a.com", "a b.com", "a.com/x", "a_b.com;rm"} {
		_, err := ParseTarget(in)
		var ie *InputError
		if !errors.As(err, &ie) {
			t.Errorf("%q 应是输入错误: %v", in, err)
		}
	}
	// 511/462 只按字符集校验:这些形态都被接受并按域名继续推算。
	for _, in := range []string{"a..b", "host:80", "1.2.3.999", strings.Repeat("a", 300)} {
		if _, err := ParseTarget(in); err != nil {
			t.Errorf("%q 511 应接受: %v", in, err)
		}
	}
}

func TestDrillStopsOnLoops(t *testing.T) {
	now := map[string]string{"a": "b", "b": "a"}
	known := map[string]bool{"a": true, "b": true}
	if got := drill("a", now, known); len(got) != maxChain+1 {
		t.Fatalf("环要在 %d 层停下: %v", maxChain, got)
	}
	// 选中的叶子不在代理列表里:记进去、停下
	if got := drill("g", map[string]string{"g": "direct"}, map[string]bool{"g": true}); strings.Join(got, ">") != "g>direct" {
		t.Fatalf("%v", got)
	}
}

// entrySets 在 sets 之外还能说出具体命中的条目。
type entrySets struct {
	sets
	entries map[string][]dnsdecide.Entry
}

func (e entrySets) Entries(_ context.Context, tag, _ string, _ netip.Addr) ([]dnsdecide.Entry, error) {
	if tag == "broken" {
		return nil, errors.New("读不到")
	}
	return e.entries[tag], nil
}

func TestQueryEntries(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(`{"route":{"final":"其他","rules":[
		  {"domain_suffix":["openai.com"],"rule_set":["geosite-openai","broken","geosite-openai"],"outbound":"AI","invert":false},
		  {"type":"logical","mode":"and","rules":[{"domain_suffix":["skip.com"],"invert":true},{"rule_set":["geosite-cn"]}],"outbound":"国内"}]},
		 "outbounds":[{"tag":"AI","type":"selector"},{"tag":"国内","type":"selector"},{"tag":"其他","type":"selector"}]}`), &m)
	}
	s.Sets = func(map[string]any) routedecide.Sets {
		return entrySets{
			sets: sets{"geosite-openai": {"openai.com"}, "geosite-cn": {"baidu.com"}, "broken": {"openai.com"}},
			entries: map[string][]dnsdecide.Entry{
				"geosite-openai": {{Type: "domain_suffix", Value: "openai.com"}, {Type: "domain_keyword", Value: "openai"}},
				"geosite-cn":     {{Type: "domain_suffix", Value: "baidu.com"}},
			},
		}
	}
	r, err := s.Query(context.Background(), "chat.openai.com")
	if err != nil || r.Matched == nil {
		t.Fatalf("%+v %v", r, err)
	}
	want := []Entry{
		{"domain_suffix", "openai.com", "custom"},
		{"domain_suffix", "openai.com", "geosite-openai"},
		{"domain_keyword", "openai", "geosite-openai"},
	}
	if !reflect.DeepEqual(r.Matched.Entries, want) || r.Matched.EntriesTotal != 3 {
		t.Fatalf("规则自己的条件在前、读不出的规则集跳过、重复的规则集只记一次: %+v", r.Matched)
	}
	// 逻辑规则:取反的子规则不展开,规则集的条目来源写规则集名
	r, _ = s.Query(context.Background(), "www.baidu.com")
	if !reflect.DeepEqual(r.Matched.Entries, []Entry{{"domain_suffix", "baidu.com", "geosite-cn"}}) || r.Matched.EntriesTotal != 1 {
		t.Fatalf("%+v", r.Matched)
	}
	// 没命中规则:没有 entries;Sets 不支持条目:也没有
	if r, _ = s.Query(context.Background(), "unknown.org"); r.Matched != nil {
		t.Fatalf("%+v", r.Matched)
	}
	s.Sets = func(map[string]any) routedecide.Sets { return sets{"geosite-openai": {"openai.com"}} }
	if r, _ = s.Query(context.Background(), "chat.openai.com"); r.Matched.Entries != nil || r.Matched.EntriesTotal != 0 {
		t.Fatalf("%+v", r.Matched)
	}
}

func TestEntriesCappedAtTwenty(t *testing.T) {
	var many []dnsdecide.Entry
	for i := 0; i < 45; i++ {
		many = append(many, dnsdecide.Entry{Type: "domain_keyword", Value: strings.Repeat("k", i+1)})
	}
	es := entrySets{entries: map[string][]dnsdecide.Entry{"big": many}}
	all := collectEntries(context.Background(), es, map[string]any{"rule_set": "big"}, routedecide.Target{Domain: "a.com"})
	if len(all) != 45 {
		t.Fatalf("collectEntries 给全量(截断在 Query 里): %d", len(all))
	}
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		return map[string]any{"route": map[string]any{"final": "其他", "rules": []any{map[string]any{"rule_set": "big", "outbound": "AI"}}},
			"outbounds": []any{map[string]any{"tag": "AI", "type": "selector"}}}, nil
	}
	s.Sets = func(map[string]any) routedecide.Sets {
		return entrySets{sets: sets{"big": {"a.com"}}, entries: es.entries}
	}
	r, err := s.Query(context.Background(), "a.com")
	if err != nil || len(r.Matched.Entries) != maxEntries || r.Matched.EntriesTotal != 45 {
		t.Fatalf("%v %+v", err, r.Matched)
	}
}

// 规则里有多份规则集时,entries 只列「让这条规则命中的那一份」(上游 v0.1.511 的 onlyTags:[命中的 tag]):
// 真机 www.tiktok.com 命中 {rule_set:["geosite-tiktok","geosite-tiktok@!cn"]} 只列 geosite-tiktok。
type tagEntries struct{ sets }

func (s tagEntries) Entries(_ context.Context, tag, domain string, _ netip.Addr) ([]dnsdecide.Entry, error) {
	l, ok := s.sets[tag]
	if !ok {
		return nil, errors.New("规则集读不到")
	}
	var out []dnsdecide.Entry
	for _, x := range l {
		if dnsdecide.SuffixMatch(x, domain) {
			out = append(out, dnsdecide.Entry{Type: "domain_suffix", Value: x})
		}
	}
	return out, nil
}

func TestEntriesOnlyFromHittingSet(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(`{"route":{"final":"其他","rules":[
		  {"outbound":"TikTok","rule_set":["geosite-tiktok","geosite-tiktok@!cn"]}]},
		 "outbounds":[{"tag":"TikTok","type":"selector"},{"tag":"其他","type":"selector"}]}`), &m)
	}
	es := tagEntries{sets{"geosite-tiktok": {"tiktok.com"}, "geosite-tiktok@!cn": {"tiktok.com"}}}
	s.Sets = func(map[string]any) routedecide.Sets { return es }
	s.Resolver = &fakeResolver{addrs: []string{"1.2.3.4"}}
	r, err := s.Query(context.Background(), "www.tiktok.com")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Matched.EntriesTotal != 1 || len(r.Matched.Entries) != 1 || r.Matched.Entries[0].Source != "geosite-tiktok" {
		t.Fatalf("%+v", r.Matched)
	}
}

func TestQueryPolicyOwnerForGuardIPRule(t *testing.T) {
	s := svc(t, proxies, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(`{"route":{"final":"其他","rules":[
			{"type":"logical","mode":"and","rules":[{"ip_cidr":["142.251.215.0/24"]},{"domain_regex":["^[^:]*[a-z][^:]*$"],"invert":true}],"outbound":"AI"}
		]},"outbounds":[{"tag":"AI","type":"selector"},{"tag":"其他","type":"selector"},{"tag":"hk-01","type":"shadowsocks"}]}`), &m)
	}
	r, err := s.Query(context.Background(), "142.251.215.10")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched == nil || r.Matched.Outbound != "AI" || r.Owner == nil || r.Owner.Kind != "policy" || r.Owner.Name != "AI" {
		t.Fatalf("IP 命中站点集规则 owner 应是站点集: %+v %+v", r.Matched, r.Owner)
	}
	if r.Matched.Rule["ip_cidr"] == nil || r.Matched.Rule["type"] != nil || r.Matched.Rule["rules"] != nil {
		t.Fatalf("matched.rule 应按 511 摊平: %#v", r.Matched.Rule)
	}
}

func unlockMetaFixture(blocked bool) map[string]any {
	tag := "__uf:all-auto:6b0d6a9a"
	effective := tag
	status := "active"
	if blocked {
		tag = "__uf:all-auto:701d2b41"
		effective = "__uf:block"
		status = "blocked"
	}
	return map[string]any{
		"unlockDerived": map[string]any{
			tag: map[string]any{
				"sourceGroupTag": "所有-自动", "sourceGroupType": "urltest", "filter": []string{"chatgpt"}, "filterMode": "and",
				"matchedCount": 2, "totalCount": 14, "failClosed": blocked,
			},
		},
		"policyUnlockBindings": map[string]any{
			"AI": map[string]any{
				"policyId": "policy-ai", "execTag": "__uf:p:policy-ai", "logicalTarget": "所有-自动",
				"effectiveOutbound": effective, "derivedTag": tag, "compileStatus": status,
			},
		},
	}
}

func TestQueryUnlockDisplayCleanupActiveAndFailClosed(t *testing.T) {
	const activeCfg = `{
	 "route": {"final": "其他", "rules": [{"domain_suffix": ["openai.com"], "outbound": "__uf:p:policy-ai"}]},
	 "outbounds": [{"tag":"__uf:all-auto:6b0d6a9a","type":"urltest"},{"tag":"__uf:p:policy-ai","type":"selector"},{"tag":"AI","type":"selector"},{"tag":"hk-01","type":"shadowsocks"}]
	}`
	s := svc(t, []singbox.KernelProxy{
		{Name: "__uf:p:policy-ai", Now: "__uf:all-auto:6b0d6a9a"},
		{Name: "__uf:all-auto:6b0d6a9a", Now: "hk-01"},
		{Name: "hk-01"},
	}, nil)
	s.Config = func() (map[string]any, error) {
		var m map[string]any
		return m, json.Unmarshal([]byte(activeCfg), &m)
	}
	s.UnlockMeta = func(context.Context) map[string]any { return unlockMetaFixture(false) }
	r, err := s.Query(context.Background(), "chat.openai.com")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Chain, ">") != "AI>所有-自动>hk-01" {
		t.Fatalf("active chain = %v", r.Chain)
	}
	if r.Owner == nil || r.Owner.Kind != "policy" || r.Owner.Name != "AI" {
		t.Fatalf("owner = %+v", r.Owner)
	}
	if r.FinalOutbound == nil || *r.FinalOutbound != "AI" {
		t.Fatalf("finalOutbound = %v", r.FinalOutbound)
	}
	if r.Matched == nil || r.Matched.Outbound != "__uf:p:policy-ai" {
		t.Fatalf("matched raw outbound should remain wrapper: %+v", r.Matched)
	}
	if r.FailClosed || r.UnlockFailClosed || r.UnlockReason != "" {
		t.Fatalf("active result should not be failClosed: %+v", r)
	}

	// fail-closed:内核选择 wrapper -> __uf:block
	s.Proxies = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "__uf:p:policy-ai", Now: "__uf:block"},
			{Name: "__uf:block"},
		}, nil
	}
	s.UnlockMeta = func(context.Context) map[string]any { return unlockMetaFixture(true) }
	r, err = s.Query(context.Background(), "chat.openai.com")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Chain, ">") != "AI>__uf:block" {
		t.Fatalf("blocked chain = %v", r.Chain)
	}
	if !r.FailClosed || !r.UnlockFailClosed || r.UnlockReason != "目标分流「AI」要求解锁 [chatgpt]，当前组内无匹配节点（已拒绝）" {
		t.Fatalf("blocked flags/reason wrong: failClosed=%v unlock=%v reason=%q", r.FailClosed, r.UnlockFailClosed, r.UnlockReason)
	}
	if r.Owner == nil || r.Owner.Name != "AI" || r.FinalOutbound == nil || *r.FinalOutbound != "AI" {
		t.Fatalf("blocked owner/finalOutbound wrong: %+v %v", r.Owner, r.FinalOutbound)
	}
}
