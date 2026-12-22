package routedecide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
)

// fakeSets:tag → 内容。domains 是后缀,cidrs 是网段;err 非空时两种查询都返回它;partial 为真表示「读得出来但有判断不了的规则」。
type fakeSet struct {
	domains []string
	cidrs   []string
	err     error
	partial bool
}

type fakeSets struct {
	m     map[string]fakeSet
	calls []string
	// flips 是热切换开关状态(实现 FlipFlags):"" / 没有这个 tag = 不知道。
	flips map[string]bool
}

// FlipFlagOn 实现 FlipFlags:开关 file 内容说开 / 关。flips 为 nil 时回 ok=false(不知道)。
func (f *fakeSets) FlipFlagOn(_ context.Context, tag string) (bool, bool) {
	if f.flips == nil {
		return false, false
	}
	on, ok := f.flips[tag]
	return on, ok
}

func (f *fakeSets) Match(_ context.Context, tag, d string) (bool, error) {
	f.calls = append(f.calls, "d:"+tag)
	s, ok := f.m[tag]
	if !ok {
		return false, fmt.Errorf("%w: 配置里没有规则集 %s", dnsdecide.ErrUnknownSet, tag)
	}
	if s.err != nil {
		return false, s.err
	}
	for _, x := range s.domains {
		if dnsdecide.SuffixMatch(x, d) {
			return true, nil
		}
	}
	if s.partial || len(s.cidrs) > 0 {
		return false, fmt.Errorf("%w: %w: 规则集 %s 里有只看域名判断不了的规则", dnsdecide.ErrUnknownSet, dnsdecide.ErrSetPartial, tag)
	}
	return false, nil
}

func (f *fakeSets) MatchIP(_ context.Context, tag string, ip netip.Addr) (bool, error) {
	f.calls = append(f.calls, "ip:"+tag)
	s, ok := f.m[tag]
	if !ok {
		return false, fmt.Errorf("%w: 配置里没有规则集 %s", dnsdecide.ErrUnknownSet, tag)
	}
	if s.err != nil {
		return false, s.err
	}
	for _, c := range s.cidrs {
		if netip.MustParsePrefix(c).Contains(ip) {
			return true, nil
		}
	}
	if s.partial {
		return false, fmt.Errorf("%w: %w: 规则集 %s 里有只看 IP 判断不了的规则", dnsdecide.ErrUnknownSet, dnsdecide.ErrSetPartial, tag)
	}
	return false, nil
}

// 规则表的顺序和形状取自 core 的 BuildRoute:首包预判 → sniff → DNS 劫持 → 防回环 → 前置自定义 → 私网 → NTP →
// 节点站点直连 → 终端分流 → 站点集(看域名的一份,看 IP 的一份带「连接没有域名」的前提)→ 兜底。
const routeJSON = `{
 "route": {"final": "其他", "rules": [
  {"action": "sniff"},
  {"protocol": "dns", "action": "hijack-dns"},
  {"inbound": ["dns-in"], "action": "hijack-dns"},
  {"ip_cidr": ["198.18.0.0/15"], "action": "reject"},
  {"ip_is_private": true, "outbound": "direct"},
  {"network": "udp", "port": [123], "outbound": "direct"},
  {"rule_set": ["obnode-direct", "obnode-direct-ip"], "outbound": "direct"},
  {"type": "logical", "mode": "and", "rules": [{"source_ip_cidr": ["192.168.1.5/32"]}], "outbound": "hk-01"},
  {"rule_set": ["geosite-openai"], "outbound": "AI"},
  {"type": "logical", "mode": "and", "rules": [
     {"rule_set": ["geoip-cn"]}, {"domain_regex": ["^[^:]*[a-z][^:]*$"], "invert": true}], "outbound": "国内直连"},
  {"rule_set": ["geosite-cn"], "outbound": "国内直连"}
 ]},
 "outbounds": [{"tag":"direct","type":"direct"},{"tag":"AI","type":"selector"},{"tag":"其他","type":"selector"}]
}`

func view(t *testing.T, js string) *View {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal([]byte(js), &cfg); err != nil {
		t.Fatal(err)
	}
	v, err := FromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func defaultSets() *fakeSets {
	return &fakeSets{m: map[string]fakeSet{
		"obnode-direct":    {domains: []string{"airport.example"}},
		"obnode-direct-ip": {cidrs: []string{"203.0.113.0/24"}},
		"geosite-openai":   {domains: []string{"openai.com", "chatgpt.com"}},
		"geoip-cn":         {cidrs: []string{"114.114.114.0/24", "8.8.8.0/24"}},
		"geosite-cn":       {domains: []string{"baidu.com", "qq.com"}},
	}}
}

func domain(d string) Target { return Target{Domain: d} }
func ip(a string) Target     { return Target{IP: netip.MustParseAddr(a)} }

func idx(d *Decision) int {
	if d.Index == nil {
		return -1
	}
	return *d.Index
}

func assumedIdx(d *Decision) []int {
	out := []int{}
	for _, a := range d.Assumed {
		out = append(out, a.Index)
	}
	return out
}

func TestFromConfig(t *testing.T) {
	v := view(t, routeJSON)
	if len(v.Rules) != 11 || v.Final != "其他" || v.Types["direct"] != "direct" || v.Types["AI"] != "selector" {
		t.Fatalf("%+v", v)
	}
	if _, err := FromConfig(map[string]any{"dns": map[string]any{}}); err == nil {
		t.Fatal("没有 route 段应报错")
	}
}

func TestDecideDomainTargets(t *testing.T) {
	v := view(t, routeJSON)
	cases := []struct {
		name         string
		target       string
		wantIdx      int
		wantOutbound string
		wantAssumed  []int
	}{
		// 手写的 IP 条件(防回环 reject、私网直连)没有目的地址时按「不命中」算,不记前提;靠规则集按 IP 判的
		// (节点站点直连)和要来源的(终端分流)才记前提;站点集 openai 命中
		{"站点集命中", "chat.openai.com", 8, "AI", []int{6, 7}},
		// geoip-cn 那份带「没有域名」的前提,域名连接不适用,所以不进前提;geosite-cn 命中
		{"国内站点", "www.baidu.com", 10, "国内直连", []int{6, 7}},
		{"大小写和末尾点", "WWW.Baidu.COM.", 10, "国内直连", []int{6, 7}},
		{"没有命中走兜底", "unknown.example", -1, "其他", []int{6, 7}},
		{"节点站点直连", "x.airport.example", 6, "direct", []int{}},
	}
	for _, c := range cases {
		d := Decide(context.Background(), v, defaultSets(), domain(c.target))
		if d.MatchError != "" || idx(d) != c.wantIdx || d.Outbound != c.wantOutbound || !reflect.DeepEqual(assumedIdx(d), c.wantAssumed) {
			t.Errorf("%s: idx=%d outbound=%q assumed=%v err=%q", c.name, idx(d), d.Outbound, assumedIdx(d), d.MatchError)
		}
	}
}

func TestDecideAssumptionContent(t *testing.T) {
	d := Decide(context.Background(), view(t, routeJSON), defaultSets(), domain("chat.openai.com"))
	want := map[int]struct {
		needs  []string
		action string
		out    string
	}{
		// action 只在规则自己写了 action 时才有(上游 v0.1.511 的前提条目里没有 action 键时不写):
		// 这两条规则都没写 action,所以是空串。
		6: {[]string{NeedDestIP}, "", "direct"},
		7: {[]string{NeedSourceIP}, "", "hk-01"},
	}
	if len(d.Assumed) != len(want) {
		t.Fatalf("前提条数不对: %+v", d.Assumed)
	}
	for _, a := range d.Assumed {
		w := want[a.Index]
		if !reflect.DeepEqual(a.Needs, w.needs) || a.Action != w.action || a.Outbound != w.out || a.Rule == nil {
			t.Errorf("第 %d 条前提不对: %+v", a.Index, a)
		}
	}
	// JSON 形状:needs 是数组,不带 leaf / sameOutcome(调用方才知道)
	b, _ := json.Marshal(d.Assumed[0])
	if strings.Contains(string(b), "leaf") || strings.Contains(string(b), "sameOutcome") || !strings.Contains(string(b), `"needs":["destIp"]`) {
		t.Errorf("%s", b)
	}
}

func TestDecideIPTargets(t *testing.T) {
	v := view(t, routeJSON)
	cases := []struct {
		name         string
		target       string
		wantIdx      int
		wantAction   string
		wantOutbound string
		wantAssumed  []int
	}{
		// action 只在规则自己写了 action 时才给(上游 v0.1.511 的 matched 里没有这个键),这几条规则都没写
		{"私网", "192.168.1.8", 4, "", "direct", nil},
		{"内核 fake-ip 段:防回环拒绝", "198.19.0.5", 3, "reject", "", nil},
		// 端口、来源判断不了;按 IP 判的 geoip-cn(带「没有域名」前提,IP 连接适用)命中
		{"国内 IP", "8.8.8.8", 9, "", "国内直连", []int{7}},
		{"节点服务器的 IP", "203.0.113.9", 6, "", "direct", []int{}},
		{"没有命中走兜底", "1.1.1.1", -1, "", "其他", []int{7}},
		{"IPv4 映射地址按 IPv4 比", "::ffff:192.168.1.8", 4, "", "direct", nil},
	}
	for _, c := range cases {
		d := Decide(context.Background(), v, defaultSets(), ip(c.target))
		if d.MatchError != "" || idx(d) != c.wantIdx || d.Outbound != c.wantOutbound || !sameInts(assumedIdx(d), c.wantAssumed) {
			t.Errorf("%s: idx=%d outbound=%q assumed=%v err=%q", c.name, idx(d), d.Outbound, assumedIdx(d), d.MatchError)
			continue
		}
		if idx(d) >= 0 && d.Action != c.wantAction {
			t.Errorf("%s: action=%q 期望 %q", c.name, d.Action, c.wantAction)
		}
	}
}

func TestDecideDomainOnlySetsNeverMatchIP(t *testing.T) {
	// openai 的域名集合对没有域名的 IP 连接恒不命中,不会误报命中站点集
	d := Decide(context.Background(), view(t, routeJSON), defaultSets(), ip("104.18.2.2"))
	if idx(d) == 8 {
		t.Fatalf("IP 目标不该命中域名站点集: %+v", d)
	}
}

func TestDecideRuleSetProblemsStopThePrediction(t *testing.T) {
	boom := fmt.Errorf("%w: 规则集 geosite-openai 的文件读不到", dnsdecide.ErrUnknownSet)
	s := defaultSets()
	s.m["geosite-openai"] = fakeSet{err: boom}
	d := Decide(context.Background(), view(t, routeJSON), s, domain("chat.openai.com"))
	if d.MatchError == "" || d.Index != nil || d.Outbound != "" || !strings.Contains(d.MatchError, "geosite-openai") {
		t.Fatalf("规则集没能检查:停下来、不给「没命中」的结论: %+v", d)
	}
	for _, c := range s.calls {
		if c == "d:geosite-cn" || c == "d:geoip-cn" {
			t.Fatalf("停下之后不该再往后查: %v", s.calls)
		}
	}
	// 错误里没带规则集名的,补上
	s = defaultSets()
	s.m["geosite-openai"] = fakeSet{err: errors.New("解码失败")}
	d = Decide(context.Background(), view(t, routeJSON), s, domain("chat.openai.com"))
	if d.MatchError != "规则集 geosite-openai:解码失败" {
		t.Fatalf("%q", d.MatchError)
	}
	// 缺的规则集同理;IP 目标读不出来也一样
	s = defaultSets()
	delete(s.m, "geoip-cn")
	if d = Decide(context.Background(), view(t, routeJSON), s, ip("1.1.1.1")); d.MatchError == "" || !strings.Contains(d.MatchError, "geoip-cn") {
		t.Fatalf("%+v", d)
	}
	// IP 目标遇到「有判断不了的规则」不是缺条件,是没能检查
	s = defaultSets()
	s.m["geoip-cn"] = fakeSet{partial: true}
	if d = Decide(context.Background(), view(t, routeJSON), s, ip("1.1.1.1")); d.MatchError == "" {
		t.Fatalf("%+v", d)
	}
}

func TestDecideRuleSetCheckedWhenAddressConditionsMiss(t *testing.T) {
	// 目的条件(domain 组 / ip_cidr / ip_is_private / rule_set)之间是「或」:域名条件没对上时规则集照样要查,
	// 读不出来就是没能检查(上游 v0.1.511:destMatch 没对上才查规则集,查不动就报 rule #N 的错)。
	v := view(t, `{"route":{"final":"F","rules":[
	  {"domain_suffix":["a.com"],"rule_set":["broken"],"outbound":"X"},
	  {"domain_suffix":["b.com"],"outbound":"Y"}]}}`)
	s := &fakeSets{m: map[string]fakeSet{"broken": {err: errors.New("坏了")}}}
	d := Decide(context.Background(), v, s, domain("b.com"))
	if d.MatchError == "" || d.Index != nil {
		t.Fatalf("%+v", d)
	}
	// 规则集读得出来、只是没对上:接着往下走
	s = &fakeSets{m: map[string]fakeSet{"broken": {}}}
	if d = Decide(context.Background(), v, s, domain("b.com")); d.MatchError != "" || d.Outbound != "Y" || idx(d) != 1 {
		t.Fatalf("%+v", d)
	}
}

func TestDecideLogicalInvertAndConditionGroups(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"type":"logical","mode":"or","rules":[{"domain":["exact.com"]},{"domain_keyword":["kw"]}],"outbound":"OR"},
	  {"domain_suffix":["skip.com"],"invert":true,"outbound":"NOT"},
	  {"domain_regex":["^re[0-9]+\\.net$"],"outbound":"RE"}]}}`)
	cases := map[string]struct {
		out string
		idx int
	}{
		"exact.com": {"OR", 0}, "has-kw-in.org": {"OR", 0},
		"skip.com": {"RE", 2}, // invert 命中的取反:skip.com 不走 NOT,继续往下(正则不匹配 → 兜底)
		"other.io": {"NOT", 1},
	}
	// skip.com 不匹配正则 re[0-9]+.net → 落到兜底
	cases["skip.com"] = struct {
		out string
		idx int
	}{"F", -1}
	cases["re12.net"] = struct {
		out string
		idx int
	}{"NOT", 1} // 不在 skip.com 里,invert 规则先命中
	for target, c := range cases {
		d := Decide(context.Background(), v, defaultSets(), domain(target))
		if d.Outbound != c.out || idx(d) != c.idx {
			t.Errorf("%s: idx=%d outbound=%q,期望 %d %q", target, idx(d), d.Outbound, c.idx, c.out)
		}
	}
}

func TestDecideDefiniteNoBeatsUnknown(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"domain_suffix":["a.com"],"port":[80],"outbound":"X"},
	  {"domain_suffix":["b.com"],"port":[80],"outbound":"Y"}]}}`)
	d := Decide(context.Background(), v, &fakeSets{}, domain("b.com"))
	if got := assumedIdx(d); !reflect.DeepEqual(got, []int{1}) || d.Outbound != "F" {
		t.Fatalf("域名条件已确定不满足的规则不进前提: assumed=%v outbound=%q", got, d.Outbound)
	}
}

func TestDecideNeedsAreSortedAndDeduped(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"source_ip_cidr":["10.0.0.1/32"],"source_mac_address":["aa:bb:cc:dd:ee:ff"],"port":[1],"port_range":["10:20"],"network":"tcp","ip_version":6,"outbound":"X"}]}}`)
	d := Decide(context.Background(), v, &fakeSets{}, domain("a.com"))
	want := []string{NeedIPVersion, NeedSourceIP, NeedSourceMAC, NeedPort}
	if len(d.Assumed) != 1 || !reflect.DeepEqual(d.Assumed[0].Needs, want) {
		t.Fatalf("%+v", d.Assumed)
	}
}

// 手写的 ip_cidr / ip_is_private 在没有目的地址时按「不命中」算,不记成「缺目标 IP」的前提:
// 上游 v0.1.462 的 api/penetration.mjs 注释写明「每次解析不到都把它们列成前提只会淹掉真正有用的那条」,
// v0.1.511 真机上查不出来的域名前提是 0 条。
func TestDecideHandwrittenIPConditionsWithoutDestAreNotAssumed(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"ip_cidr":["203.0.113.0/24"],"outbound":"A"},
	  {"ip_is_private":true,"outbound":"B"},
	  {"ip_version":6,"outbound":"C"},
	  {"rule_set":["only-ip"],"outbound":"D"}]}}`)
	s := &fakeSets{m: map[string]fakeSet{"only-ip": {cidrs: []string{"8.8.8.0/24"}}}}
	d := Decide(context.Background(), v, s, domain("a.com"))
	// 前两条整条不命中、不进前提;后两条(靠规则集按 IP 判 / 要地址族)才记前提
	if got := assumedIdx(d); !reflect.DeepEqual(got, []int{2, 3}) {
		t.Fatalf("assumed=%v", got)
	}
	if d.Outbound != "F" || d.Index != nil {
		t.Fatalf("%+v", d)
	}
}

// 只管 UDP 的规则和推算的这条 TCP 连接无关:整条跳过,不记前提(上游 api/penetration.mjs 同样跳过)。
// 以前把它记成「缺端口」前提,是「规则匹配」那一步前提数量比上游多几条的原因之一。
func TestDecideSkipsUDPOnlyRules(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"network":"udp","port":[443],"action":"reject"},
	  {"network":["tcp","udp"],"port":[443],"outbound":"Y"},
	  {"network":"tcp","port":[443],"outbound":"Z"}]}}`)
	d := Decide(context.Background(), v, &fakeSets{}, domain("a.com"))
	// 第 0 条整条跳过;第 1、2 条都管 TCP,只是缺端口
	if got := assumedIdx(d); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("assumed=%v", got)
	}
	// source_port 上游一律当满足(推算的是终端自己随机选的源端口),不记前提
	v = view(t, `{"route":{"final":"F","rules":[
	  {"source_port":[1234],"outbound":"A"},
	  {"source_port_range":["1000:2000"],"outbound":"B"}]}}`)
	d = Decide(context.Background(), v, &fakeSets{}, domain("a.com"))
	if d.Outbound != "A" || idx(d) != 0 {
		t.Fatalf("source_port 该当满足:%+v", d)
	}
}

func TestDecideIPVersion(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"ip_version":6,"action":"reject"},
	  {"ip_version":4,"outbound":"V4"}]}}`)
	if d := Decide(context.Background(), v, &fakeSets{}, ip("2001:db8::1")); d.Action != "reject" || idx(d) != 0 {
		t.Fatalf("%+v", d)
	}
	if d := Decide(context.Background(), v, &fakeSets{}, ip("1.2.3.4")); d.Outbound != "V4" || idx(d) != 1 {
		t.Fatalf("%+v", d)
	}
}

func TestDecideActionsAndSkippedRules(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
	  {"action":"sniff"},
	  {"action":"resolve","strategy":"prefer_ipv4"},
	  {"domain_suffix":["a.com"],"action":"bypass"},
	  {"domain_suffix":["a.com"],"action":"route-options","override_port":1},
	  {"domain_suffix":["a.com"],"action":"some-future-action","outbound":"Z"},
	  {"domain_suffix":["a.com"]},
	  {"inbound":["x"],"outbound":"IN"},
	  {"domain_suffix":["a.com"],"action":"reject"}]}}`)
	d := Decide(context.Background(), v, &fakeSets{}, domain("a.com"))
	if !d.PreResolve {
		t.Error("有 resolve 动作应标 PreResolve")
	}
	if d.Action != "reject" || idx(d) != 7 || d.Outbound != "" || d.Rule == nil {
		t.Fatalf("前面的动作规则、没有出站的规则、带入站条件的规则都要跳过: %+v", d)
	}
	if len(d.Assumed) != 0 {
		t.Fatalf("跳过的规则不进前提: %+v", d.Assumed)
	}
	if d := Decide(context.Background(), view(t, `{"route":{"final":"F","rules":[{"action":"sniff"}]}}`), &fakeSets{}, domain("a.com")); d.PreResolve || d.Outbound != "F" || d.Index != nil {
		t.Fatalf("%+v", d)
	}
}

func TestDecideEmptyRulesAndFinal(t *testing.T) {
	d := Decide(context.Background(), view(t, `{"route":{"final":"F"}}`), &fakeSets{}, domain("a.com"))
	if d.Outbound != "F" || d.Index != nil || d.Rule != nil || d.Action != "" {
		t.Fatalf("%+v", d)
	}
}

func TestNonPublic(t *testing.T) {
	for a, want := range map[string]bool{
		"10.1.1.1": true, "192.168.0.1": true, "172.16.5.5": true, "127.0.0.1": true, "169.254.1.1": true,
		"224.0.0.1": true, "0.0.0.0": true, "fe80::1": true, "fd00::1": true, "::1": true,
		"8.8.8.8": false, "114.114.114.114": false, "2001:db8::1": false, "::ffff:10.0.0.1": true, "::ffff:8.8.8.8": false,
	} {
		if got := nonPublic(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v 期望 %v", a, got, want)
		}
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 热切换开关(engine/flip.mjs):成对规则里的代理支是「站点集 + 开关 [+ 附加条件] → 动作」。
// 开关关着的整条不参与(它此刻不会命中);开着的先展平成普通规则再判,展平后的 network 才会挡住
// 「同条件 + UDP 443 → 拒绝」那条不该管 TCP 连接的规则。
const flipRouteJSON = `{
 "route": {"final": "其他", "rules": [
  {"type": "logical", "mode": "and", "rules": [
     {"rule_set": ["geosite-gg"]}, {"rule_set": ["obflip-abc"]}, {"port": [8443]}], "outbound": "Google"},
  {"type": "logical", "mode": "and", "rules": [
     {"rule_set": ["geosite-gg"]}, {"rule_set": ["obflip-abc"]}, {"network": "udp", "port": [443]}], "action": "reject"},
  {"rule_set": ["geosite-gg"]}
 ]},
 "outbounds": [{"tag":"Google","type":"selector"},{"tag":"其他","type":"selector"}]
}`

func TestDecideFlipRuleFlatten(t *testing.T) {
	sets := defaultSets()
	sets.m["geosite-gg"] = fakeSet{domains: []string{"google.com"}}
	// 开关关:两条带开关的规则都跳过,落到兜底(规则表最后一格就是 fallback)
	sets.flips = map[string]bool{"obflip-abc": false}
	d := Decide(context.Background(), view(t, flipRouteJSON), sets, domain("www.google.com"))
	if idx(d) != -1 || d.Outbound != "" && d.Outbound != "其他" || len(d.Assumed) != 0 {
		t.Fatalf("开关关着时带开关的规则整条跳过: %+v", d)
	}
	// 开关开:第 1 条展平后只剩「站点集 + 端口 8443」→ 缺端口,记前提(不是「命中了」,也不是「规则集判断不了」)
	sets.flips = map[string]bool{"obflip-abc": true}
	d = Decide(context.Background(), view(t, flipRouteJSON), sets, domain("www.google.com"))
	if len(d.Assumed) != 1 || d.Assumed[0].Index != 0 || !reflect.DeepEqual(d.Assumed[0].Needs, []string{NeedPort}) || d.Assumed[0].Outbound != "Google" {
		t.Fatalf("展平后的前提不对: %+v", d.Assumed)
	}
	// 展平:type / mode / rules 和开关自己都去掉,其余条件保持原样
	r := d.Assumed[0].Rule
	if _, has := r["rules"]; has {
		t.Fatalf("展平后不应还带子规则: %v", r)
	}
	if _, has := r["type"]; has {
		t.Fatalf("展平后不应还带 logical 标记: %v", r)
	}
	if tags, _ := r["rule_set"].([]any); len(tags) != 1 || tags[0] != "geosite-gg" {
		t.Fatalf("展平后应只留非开关的规则集: %v", r)
	}
	// 第 2 条(同条件 + UDP 443 → 拒绝)展平后 network=udp,和这条 TCP 连接无关:整条跳过,不记前提
	for _, a := range d.Assumed {
		if a.Index == 1 {
			t.Fatalf("只管 UDP 的规则不该进前提: %+v", a)
		}
	}
	if d.MatchError != "" {
		t.Fatalf("开关集合不该被当成普通规则集去判: %q", d.MatchError)
	}
}

// 开关状态不知道(没有接入 / 文件读不出来)时按关着处理,和上游 readFlipState 读不到时一致。
func TestDecideFlipRuleUnknownStateIsOff(t *testing.T) {
	sets := defaultSets()
	sets.m["geosite-gg"] = fakeSet{domains: []string{"google.com"}}
	d := Decide(context.Background(), view(t, flipRouteJSON), sets, domain("www.google.com"))
	if len(d.Assumed) != 0 || idx(d) != -1 {
		t.Fatalf("%+v", d)
	}
}

// 已知目标端口 / 网络类型时(DNS 上游按目标分流)按实际端口和 tcp/udp 判;
// 不知道端口时(规则路由 / 真实路由)仍记成前提,行为不变。
func TestDecideKnownPortAndNetwork(t *testing.T) {
	v := view(t, `{"route":{"final":"F","rules":[
		{"action":"reject","network":"udp","port":443},
		{"outbound":"A","port":53},
		{"outbound":"B","port_range":"8000:9000"},
		{"outbound":"C","network":"udp","ip_cidr":["1.1.1.0/24"]}
	]}}`)
	ctx := context.Background()
	ip1111 := netip.MustParseAddr("1.1.1.1")
	if d := Decide(ctx, v, defaultSets(), Target{IP: ip1111, Port: 53, Network: "udp"}); d.Outbound != "A" || d.Index == nil || *d.Index != 1 || len(d.Assumed) != 0 {
		t.Fatalf("udp/53 应命中第 2 条 A: %+v", d)
	}
	if d := Decide(ctx, v, defaultSets(), Target{IP: ip1111, Port: 8080, Network: "tcp"}); d.Outbound != "B" || d.Index == nil || *d.Index != 2 {
		t.Fatalf("tcp/8080 应命中 port_range B: %+v", d)
	}
	if d := Decide(ctx, v, defaultSets(), Target{IP: ip1111, Port: 54, Network: "udp"}); d.Outbound != "C" || d.Index == nil || *d.Index != 3 {
		t.Fatalf("udp/54 应落到 udp IP 规则 C: %+v", d)
	}
	if d := Decide(ctx, v, defaultSets(), Target{IP: ip1111, Port: 54, Network: "tcp"}); d.Outbound != "F" || d.Index != nil {
		t.Fatalf("tcp/54 不该命中 udp 规则: %+v", d)
	}
	// 不知道端口:端口条件记成前提,不命中只靠端口的 A/B,继续落到 C(含 C 的 ip/network)
	d := Decide(ctx, v, defaultSets(), Target{IP: ip1111, Network: "udp"})
	if d.Outbound != "C" || d.Index == nil || *d.Index != 3 || len(d.Assumed) != 3 {
		t.Fatalf("未知端口应记前提后落到 C: %+v", d)
	}
	// 未知网络按 TCP:UDP 专用的 C 不参与
	d = Decide(ctx, v, defaultSets(), Target{IP: ip1111, Port: 54})
	if d.Outbound != "F" || d.Index != nil {
		t.Fatalf("默认网络按 TCP: %+v", d)
	}
}

// 扁平化的 noDomain 守卫 + ip_version:6 不能把 IPv4 目标翻成命中(否则 v6 reject 会误伤 1.1.1.1)。
func TestFlattenedNoDomainGuardKeepsIPv4Out(t *testing.T) {
	cfg := map[string]any{
		"outbounds": []any{map[string]any{"tag": "其他", "type": "selector"}},
		"route": map[string]any{
			"final": "其他",
			"rules": []any{map[string]any{
				"action": "reject", "domain_regex": []any{"^[^:]*[a-z][^:]*$"}, "invert": true,
				"ip_cidr": []any{"142.251.215.0/24", "74.125.250.129/24"}, "ip_version": float64(6),
			}},
		},
	}
	v, err := FromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	d := Decide(context.Background(), v, defaultSets(), Target{IP: netip.MustParseAddr("1.1.1.1")})
	if d.Index != nil || d.Action == "reject" {
		t.Fatalf("IPv4 目标不该命中 v6 reject: %+v", d)
	}
}

func TestPublicRuleFlattensNoDomainGuard(t *testing.T) {
	rule := map[string]any{
		"type": "logical", "mode": "and", "outbound": "Speed",
		"rules": []any{
			map[string]any{"ip_cidr": []any{"142.251.215.0/24"}},
			map[string]any{"domain_regex": []any{"^[^:]*[a-z][^:]*$"}, "invert": true},
		},
	}
	got := publicRule(rule)
	if got["outbound"] != "Speed" || got["ip_cidr"] == nil || got["type"] != nil || got["rules"] != nil || got["mode"] != nil {
		t.Fatalf("guard logical 应摊平成普通规则: %#v", got)
	}
	// 真 invert 子规则(非 noDomain 守卫)不摊平
	other := map[string]any{"type": "logical", "mode": "and", "outbound": "X", "rules": []any{
		map[string]any{"port": []any{80}},
		map[string]any{"domain_suffix": []any{"a.com"}, "invert": true},
	}}
	if flat := publicRule(other); flat["type"] != "logical" {
		t.Fatalf("普通 invert 逻辑规则不该摊平: %#v", flat)
	}
}
