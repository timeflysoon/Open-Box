package mihomo

import (
	"reflect"
	"strings"
	"testing"
)

// 「不进 FakeIP 的域名」(档案 dns.fakeIpFilter)的渲染:位置、顺序、安全网、警告。

func fakeIPFilterInput(dnsExtra map[string]any, entries []any, enabled bool) DNSBuildInput {
	dns := map[string]any{
		"split": true, "mode": "hijack", "fakeIpForProxy": true,
		"rewrite": map[string]any{
			"enabled": true,
			"rules":   []any{map[string]any{"source": "a.test", "addresses": []any{"1.2.3.4"}}},
		},
		"fakeIpFilter": map[string]any{"enabled": enabled, "entries": entries},
	}
	for k, v := range dnsExtra {
		dns[k] = v
	}
	return DNSBuildInput{
		Profile: map[string]any{"dns": dns},
		Rules: []string{
			"DOMAIN-SUFFIX,google.com,P2", // 代理类 → 自动条目是 fake-ip
			"DOMAIN-SUFFIX,cn.com,P1",     // 直连类 → 自动条目是 real-ip
		},
		ClassOf: func(name string) string {
			if name == "P1" {
				return "direct"
			}
			return "proxy"
		},
		Kinds:     map[string]string{"geosite-ok": "domain", "geoip-ip": "ipcidr"},
		Upstreams: dnsTestUpstreams(),
		IPv6Mode:  "off",
		Platform:  "linux",
	}
}

func fakeIPFilterOf(t *testing.T, r *DNSBuildResult) []string {
	t.Helper()
	got, ok := dnsConfigMap(t, r)["fake-ip-filter"].([]string)
	if !ok {
		t.Fatal("没有 fake-ip-filter")
	}
	return got
}

// 顺序(511 实测):DNS 重写 → 本地主机名 → 订阅加速域名 → 代理域名 → 用户 → 自动推出 → MATCH。
// 同一域名用户写 real-ip、自动条目是 fake-ip 时,用户的排在前面(先到先得,所以用户的赢)。
func TestUserFakeIPFilterOrderAndPriority(t *testing.T) {
	entries := []any{
		"# 注释不写入",
		"DOMAIN-SUFFIX,google.com,real-ip",
		"",
		`DOMAIN-REGEX,^a{2,3}\.x$,real-ip`,
		"RULE-SET,geosite-ok,real-ip",
		"DOMAIN-KEYWORD,stun,fake-ip",
	}
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(nil, entries, true))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DOMAIN,a.test,real-ip",
		"RULE-SET,ob-local-dns,real-ip",
		"DOMAIN,ghfast.top,real-ip",
		"DOMAIN,gh-proxy.com,real-ip",
		"DOMAIN,gh.llkk.cc,real-ip",
		"DOMAIN-SUFFIX,google.com,real-ip",
		`DOMAIN-REGEX,^a{2,3}\.x$,real-ip`, // 含逗号的正则整体保留
		"RULE-SET,geosite-ok,real-ip",
		"DOMAIN-KEYWORD,stun,fake-ip",
		"DOMAIN-SUFFIX,google.com,fake-ip",
		"DOMAIN-SUFFIX,cn.com,real-ip",
		"MATCH,real-ip",
	}
	got := fakeIPFilterOf(t, r)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fake-ip-filter =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(r.Warnings) != 0 {
		t.Errorf("不该有警告: %v", r.Warnings)
	}
	idx := func(s string) int {
		for i, l := range got {
			if l == s {
				return i
			}
		}
		return -1
	}
	if idx("DOMAIN-SUFFIX,google.com,real-ip") > idx("DOMAIN-SUFFIX,google.com,fake-ip") {
		t.Error("用户的 real-ip 必须排在自动 fake-ip 之前")
	}
	// 用户盖不过前两项(重写条目 + 509 写死的 ghfast 三条)
	if idx("DOMAIN,a.test,real-ip") != 0 || idx("RULE-SET,ob-local-dns,real-ip") != 1 {
		t.Error("DNS 重写、ghfast 与本地主机名必须在最前面")
	}
}

// 安全网:引用了没注册的规则集、ipcidr 规则集的行跳过并给警告(不让内核起不来),其余行照常写入。
func TestUserFakeIPFilterSkipsUnusableRuleSetsWithWarnings(t *testing.T) {
	entries := []any{
		"DOMAIN,keep.com,real-ip",
		"RULE-SET,ghost,real-ip",    // 第 2 行:没注册
		"RULE-SET,geoip-ip,real-ip", // 第 3 行:ipcidr
		"RULE-SET,geosite-ok,real-ip",
	}
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(nil, entries, true))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fakeIPFilterOf(t, r), "\n")
	for _, bad := range []string{"ghost", "geoip-ip"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s 必须被跳过: %s", bad, got)
		}
	}
	for _, good := range []string{"DOMAIN,keep.com,real-ip", "RULE-SET,geosite-ok,real-ip"} {
		if !strings.Contains(got, good) {
			t.Errorf("缺 %s", good)
		}
	}
	if len(r.Warnings) != 2 {
		t.Fatalf("warnings = %v", r.Warnings)
	}
	if !strings.Contains(r.Warnings[0], "第 2 行") || !strings.Contains(r.Warnings[0], "ghost") ||
		!strings.Contains(r.Warnings[1], "第 3 行") || !strings.Contains(r.Warnings[1], "IP 类型") {
		t.Errorf("警告内容 = %v", r.Warnings)
	}
}

// 手改档案写出非法行(保存校验被绕过)时,渲染也不能把它写进去:跳过并警告。
func TestUserFakeIPFilterSkipsInvalidLines(t *testing.T) {
	entries := []any{
		"MATCH,real-ip",
		"DOMAIN-WILDCARD,***,real-ip",
		"DOMAIN,ok.com,real-ip",
		"DOMAIN-REGEX,(bad,real-ip",
	}
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(nil, entries, true))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fakeIPFilterOf(t, r), "\n")
	if strings.Contains(got, "***") || strings.Contains(got, "(bad") || strings.Count(got, "MATCH") != 1 {
		t.Errorf("非法行被写进去了:\n%s", got)
	}
	if !strings.Contains(got, "DOMAIN,ok.com,real-ip") {
		t.Errorf("合法行丢了:\n%s", got)
	}
	if len(r.Warnings) != 3 {
		t.Errorf("warnings = %v", r.Warnings)
	}
}

func TestUserFakeIPFilterDisabledOrFakeIPOff(t *testing.T) {
	entries := []any{"DOMAIN,x.com,real-ip", "RULE-SET,ghost,real-ip"}

	// 总开关关:条目保留在档案里,但不写入、不警告。
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(nil, entries, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(fakeIPFilterOf(t, r), "\n"), "x.com") || len(r.Warnings) != 0 {
		t.Errorf("总开关关着不该写入: %v / %v", fakeIPFilterOf(t, r), r.Warnings)
	}

	// FakeIP 没开:整个 fake-ip-filter 都不写,条目里的问题也不报。
	r, err = BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(map[string]any{"fakeIpForProxy": false}, entries, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, has := dnsConfigMap(t, r)["fake-ip-filter"]; has {
		t.Error("FakeIP 没开不该写 fake-ip-filter")
	}
	if len(r.Warnings) != 0 {
		t.Errorf("FakeIP 没开不该有警告: %v", r.Warnings)
	}
}

// 没有这个键(老档案)与空条目:渲染结果与加这个功能之前完全一样。
func TestUserFakeIPFilterAbsentIsNoOp(t *testing.T) {
	base := fakeIPFilterInput(nil, nil, false)
	delete(base.Profile["dns"].(map[string]any), "fakeIpFilter")
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DOMAIN,a.test,real-ip",
		"RULE-SET,ob-local-dns,real-ip",
		"DOMAIN,ghfast.top,real-ip",
		"DOMAIN,gh-proxy.com,real-ip",
		"DOMAIN,gh.llkk.cc,real-ip",
		"DOMAIN-SUFFIX,google.com,fake-ip",
		"DOMAIN-SUFFIX,cn.com,real-ip",
		"MATCH,real-ip",
	}
	if got := fakeIPFilterOf(t, r); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// 重复条目只保留第一次出现。
func TestUserFakeIPFilterDedup(t *testing.T) {
	entries := []any{"DOMAIN,d.com,real-ip", "DOMAIN,D.com,fake-ip"}
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", fakeIPFilterInput(nil, entries, true))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fakeIPFilterOf(t, r), "\n")
	if strings.Count(got, "d.com") != 1 || !strings.Contains(got, "DOMAIN,d.com,real-ip") {
		t.Errorf("去重后应只留第一次出现:\n%s", got)
	}
}

// 警告要合并到部署响应 warning(joinWarnings),不能因 mihomo.inputs 改为指纹而静默。
func TestWriteArtifactsCarriesBuildWarnings(t *testing.T) {
	if got := joinWarnings("", nil); got != "" {
		t.Errorf("没有警告应为空: %q", got)
	}
	if got := joinWarnings("A", []string{"B", "C"}); got != "A\nB\nC" {
		t.Errorf("joinWarnings = %q", got)
	}
	if got := joinWarnings("", []string{"B"}); got != "B" {
		t.Errorf("joinWarnings = %q", got)
	}
}

// ---- 集合模式(blacklist / whitelist)----
// 维护者指出的关键点:blacklist 是集合语义(与顺序无关),rule 是规则表(先到先得),
// 两者不能互相翻译。所以选了集合模式时,内核必须真的按集合模式跑,名单原样写入。

func TestUserFakeIPFilterBlacklistWritesModeVerbatim(t *testing.T) {
	entries := []any{"+.lan", "*.xboxlive.com", "example.com"}
	in := fakeIPFilterInput(nil, entries, true)
	in.Profile["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)["mode"] = "blacklist"
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", in)
	if err != nil {
		t.Fatal(err)
	}
	cfg := dnsConfigMap(t, r)
	if got := cfg["fake-ip-filter-mode"]; got != "blacklist" {
		t.Errorf("fake-ip-filter-mode = %v, want blacklist", got)
	}
	got := fakeIPFilterOf(t, r)
	want := []string{"+.lan", "*.xboxlive.com", "example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("名单应原样写入,不翻译、不掺自动条目、不加 MATCH:\n got %v\nwant %v", got, want)
	}
}

func TestUserFakeIPFilterWhitelistWritesModeVerbatim(t *testing.T) {
	entries := []any{"qq.com", "+.baidu.com"}
	in := fakeIPFilterInput(nil, entries, true)
	in.Profile["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)["mode"] = "whitelist"
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", in)
	if err != nil {
		t.Fatal(err)
	}
	cfg := dnsConfigMap(t, r)
	if got := cfg["fake-ip-filter-mode"]; got != "whitelist" {
		t.Errorf("fake-ip-filter-mode = %v, want whitelist", got)
	}
	if got := fakeIPFilterOf(t, r); !reflect.DeepEqual(got, []string{"qq.com", "+.baidu.com"}) {
		t.Errorf("名单应原样写入,实际 %v", got)
	}
}

// rule 模式必须还是老样子:用户条目 + 自动条目 + MATCH。
func TestUserFakeIPFilterRuleKeepsAutomation(t *testing.T) {
	entries := []any{"DOMAIN,a.test,real-ip"}
	in := fakeIPFilterInput(nil, entries, true)
	in.Profile["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)["mode"] = "rule"
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", in)
	if err != nil {
		t.Fatal(err)
	}
	if got := dnsConfigMap(t, r)["fake-ip-filter-mode"]; got != "rule" {
		t.Errorf("fake-ip-filter-mode = %v, want rule", got)
	}
	got := fakeIPFilterOf(t, r)
	last := got[len(got)-1]
	if last != "MATCH,real-ip" && last != "MATCH,fake-ip" {
		t.Errorf("rule 模式必须以 MATCH 收尾,实际末尾 %q", last)
	}
	if len(got) < 3 {
		t.Errorf("rule 模式应含自动条目,实际只有 %v", got)
	}
}

// 选了集合模式但一行都没填:退回 rule,别把分流联动的能力整个丢掉。
func TestUserFakeIPFilterEmptySelectionFallsBackToRule(t *testing.T) {
	in := fakeIPFilterInput(nil, nil, true)
	in.Profile["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)["mode"] = "blacklist"
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", in)
	if err != nil {
		t.Fatal(err)
	}
	if got := dnsConfigMap(t, r)["fake-ip-filter-mode"]; got != "rule" {
		t.Errorf("空名单时应退回 rule,实际 %v", got)
	}
}
