package dnsfilter

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustParse(t *testing.T, body string) *Parsed {
	t.Helper()
	p, err := ParseList([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const listBody = `! 测试名单
||ads.example.com^
||ads.example.com^
0.0.0.0 tracker.test
/^ad[0-9]+\.x\.com$/
||imp.test^$important
@@||ok.ads.example.com^
@@||fine.test^$important
`

func settingsWith(lists ...List) Settings {
	s := Default()
	s.Enabled = true
	s.Lists = lists
	return s
}

func TestCompileGroupsAndTags(t *testing.T) {
	s := settingsWith(List{ID: "a", Name: "A", URL: "https://x/a", Enabled: true})
	s.AllowDomains = []string{"*.Safe.com", "exact.org", "exact.org"}
	art := Compile(s, map[string]*Parsed{"a": mustParse(t, listBody)})

	if len(art.Blocks) != 2 || !art.Blocks[0].Important || art.Blocks[1].Important {
		t.Fatalf("应先 important 后普通共两条拦截: %+v", art.Blocks)
	}
	if len(art.Allow) != 1 || len(art.AllowImportant) != 1 || len(art.UserAllow) != 1 {
		t.Fatalf("放行组数不对: %+v", art)
	}
	if art.Blocks[0].Tag != "dns-filter-a-important" || art.Blocks[1].Tag != "dns-filter-a-block" ||
		art.Allow[0] != "dns-filter-a-allow" || art.AllowImportant[0] != "dns-filter-a-allow-important" || art.UserAllow[0] != "dns-filter-user-allow" {
		t.Fatalf("511 的 tag 命名不对: blocks=%v allow=%v allowImportant=%v userAllow=%v", art.Blocks, art.Allow, art.AllowImportant, art.UserAllow)
	}
	byTag := map[string]Group{}
	for _, g := range art.Groups {
		if !strings.HasPrefix(g.Tag, TagPrefix+"a-") && !strings.HasPrefix(g.Tag, TagPrefix+"user-") {
			t.Errorf("tag 前缀不对: %s", g.Tag)
		}
		byTag[g.Tag] = g
	}
	normal := byTag[art.Blocks[1].Tag].Rule
	if got := normal["domain"]; !reflect.DeepEqual(got, []string{"tracker.test"}) {
		t.Errorf("普通拦截的精确域名: %v", got)
	}
	if got := normal["domain_suffix"]; !reflect.DeepEqual(got, []string{"ads.example.com"}) {
		t.Errorf("重复条目应去重: %v", got)
	}
	if _, ok := normal["domain_regex"]; !ok {
		t.Error("正则条目丢了")
	}
	// 511:用户放行是一份规则集里的一条规则(domain 与 domain_regex 合并到同一张 match),不是每条域名一条规则
	userRules := byTag[art.UserAllow[0]].SourceRules()
	if len(userRules) != 1 {
		t.Fatalf("用户放行规则数 = %d: %#v", len(userRules), userRules)
	}
	user := userRules[0]
	if !reflect.DeepEqual(user[TypeDomainRegex], []string{`^.+\.safe\.com$`}) {
		t.Errorf("泛域名放行只匹配子域: %v", user)
	}
	if !reflect.DeepEqual(user[TypeDomain], []string{"exact.org", "exact.org"}) {
		t.Errorf("用户精确放行规则: %v", user)
	}
	if _, ok := user[TypeDomainSuffix]; ok {
		t.Errorf("泛域名放行不能写成 domain_suffix(会连根域一起放行): %v", user)
	}

	// 511:tag 是名单 id + 种类(不随内容变);内容变了靠规则对象/ContentKey 变,落盘时原子覆盖
	again := Compile(s, map[string]*Parsed{"a": mustParse(t, listBody)})
	if !reflect.DeepEqual(art.Blocks, again.Blocks) || !reflect.DeepEqual(art.Allow, again.Allow) || art.ContentKey != again.ContentKey {
		t.Error("相同输入的 tag/内容应当稳定")
	}
	changed := Compile(s, map[string]*Parsed{"a": mustParse(t, listBody+"||more.test^\n")})
	if changed.Blocks[1].Tag != art.Blocks[1].Tag || changed.Blocks[0].Tag != art.Blocks[0].Tag {
		t.Error("tag 只由 id 与种类决定,不该随内容变")
	}
	if changed.ContentKey == art.ContentKey {
		t.Error("内容变了 ContentKey 应当变")
	}
}

func TestCompileSkipsDisabledAndMissing(t *testing.T) {
	s := settingsWith(
		List{ID: "off", URL: "https://x/off", Enabled: false},
		List{ID: "none", URL: "https://x/none", Enabled: true},
		List{ID: "ok", URL: "https://x/ok", Enabled: true},
	)
	art := Compile(s, map[string]*Parsed{
		"off": mustParse(t, "||a.test^\n"),
		"ok":  mustParse(t, "||b.test^\n"),
	})
	if len(art.Blocks) != 1 || art.Blocks[0].Tag != TagPrefix+"ok-block" {
		t.Fatalf("只该有 ok 一份: %+v", art.Blocks)
	}
	if len(art.UserAllow) != 0 {
		t.Error("没有放行域名不该有用户放行集")
	}
}

func TestSettingsKey(t *testing.T) {
	base := settingsWith(List{ID: "a", Name: "A", URL: "https://x/a", Enabled: true})
	base.AllowDomains = []string{"b.com", "a.com"}
	k := SettingsKey(base)

	// 511 的 filterKey 不含 autoUpdate
	same := base
	same.AutoUpdate = AutoUpdate{Enabled: true, Days: 7, Hour: 3}
	if SettingsKey(same) != k {
		t.Error("自动更新计划不该影响 key")
	}
	name := base
	name.Lists = []List{{ID: "a", Name: "改名了", URL: "https://x/a", Enabled: true}}
	url := base
	url.Lists = []List{{ID: "a", Name: "A", URL: "https://x/other", Enabled: true}}
	allow := base
	allow.AllowDomains = []string{"a.com"}
	off := base
	off.Enabled = false
	listOff := base
	listOff.Lists = []List{{ID: "a", Name: "A", URL: "https://x/a", Enabled: false}}
	for name, other := range map[string]Settings{"名字": name, "地址": url, "放行域名": allow, "总开关": off, "名单开关": listOff} {
		if SettingsKey(other) == k {
			t.Errorf("%s 变了 key 应当变", name)
		}
	}
	if len(k) != 16 {
		t.Errorf("key 应为 16 位十六进制: %q", k)
	}
}

func TestForCoreShape(t *testing.T) {
	empty := Compile(settingsWith(), nil).ForCore("/r")
	b, _ := json.Marshal(empty)
	for _, f := range []string{`"sets":[]`, `"blocks":[]`, `"allow":[]`, `"allowImportant":[]`, `"userAllow":[]`} {
		if !strings.Contains(string(b), f) {
			t.Errorf("%s 应是空数组而不是 null: %s", f, b)
		}
	}
	s := settingsWith(List{ID: "a", URL: "https://x/a", Enabled: true})
	art := Compile(s, map[string]*Parsed{"a": mustParse(t, "||a.test^\n")})
	sets := art.ForCore("/r")["sets"].([]any)
	m := sets[0].(map[string]any)
	if m["type"] != "local" || m["format"] != "binary" || m["path"] != filepath.Join("/r", art.Groups[0].Tag+".srs") {
		t.Errorf("规则集条目: %v", m)
	}
}

func TestSettingsKey511Default(t *testing.T) {
	if got := SettingsKey511(Default()); got != "9c84f4ffb8b87c31" {
		t.Fatalf("SettingsKey511 default = %s", got)
	}
}

// 511 的 mihomo 过滤产物 {names, rules, sets}:块 tag→名单名、NXDOMAIN 规则(important 在前)、每组 tag→规则数组。
func TestForMihomoShape(t *testing.T) {
	s := settingsWith(List{ID: "a", Name: "A", URL: "https://x/a", Enabled: true})
	s.AllowDomains = []string{"good.example"}
	art := Compile(s, map[string]*Parsed{"a": mustParse(t, listBody)})
	m := art.ForMihomo()
	names, _ := m["names"].(map[string]any)
	if names["dns-filter-a-important"] != "A" || names["dns-filter-a-block"] != "A" || len(names) != 2 {
		t.Fatalf("names = %#v", names)
	}
	if _, has := names["dns-filter-user-allow"]; has {
		t.Fatalf("names 只放块规则集: %#v", names)
	}
	rules, _ := m["rules"].([]any)
	if len(rules) != 2 {
		t.Fatalf("应有 important/普通两条 NXDOMAIN 规则: %#v", rules)
	}
	first := rules[0].(map[string]any)
	if first["action"] != "predefined" || first["rcode"] != "NXDOMAIN" || first["type"] != "logical" || first["mode"] != "and" {
		t.Fatalf("规则形状: %#v", first)
	}
	parts := first["rules"].([]any)
	if len(parts) != 2 {
		t.Fatalf("应含块 + 反选放行集合两部分: %#v", parts)
	}
	excluded := parts[1].(map[string]any)["rule_set"].([]any)
	if !reflect.DeepEqual(excluded, []any{"dns-filter-user-allow", "dns-filter-a-allow-important"}) {
		t.Fatalf("important 轮只排除 userAllow + allowImportant: %#v", excluded)
	}
	second := rules[1].(map[string]any)["rules"].([]any)[1].(map[string]any)["rule_set"].([]any)
	if len(second) != 3 || second[2] != "dns-filter-a-allow" {
		t.Fatalf("普通轮应再加 allow: %#v", second)
	}
	sets, _ := m["sets"].(map[string]any)
	for _, tag := range []string{"dns-filter-a-important", "dns-filter-a-block", "dns-filter-a-allow", "dns-filter-a-allow-important", "dns-filter-user-allow"} {
		v, ok := sets[tag].([]any)
		if !ok || len(v) != 1 {
			t.Errorf("sets[%s] = %#v", tag, sets[tag])
		}
	}
	if _, ok := sets["dns-filter-a-block"].([]any)[0].(map[string]any)["domain_suffix"]; !ok {
		t.Errorf("sets 内容丢了规则对象: %#v", sets["dns-filter-a-block"])
	}
}

// 511 的 mihomo 过滤产物只对 domain / domain_suffix(含嵌套 logical 条件)排序去重;
// domain_regex 与 query_type 保持解析顺序(与 511 实测 filter JSON 字节级一致)。
func TestForMihomoNormalizesOnlyDomainSuffix(t *testing.T) {
	body := "||z.example.com^\n||a.example.com^\n/zregex/\n/aregex/\n||q.example.com^$dnstype=AAAA|A\n||r.example.com^$denyallow=z.example.com|a.example.com\n"
	s := settingsWith(List{ID: "a", Name: "A", URL: "https://x/a", Enabled: true})
	art := Compile(s, map[string]*Parsed{"a": mustParse(t, body)})
	sets := art.ForMihomo()["sets"].(map[string]any)
	rules := sets["dns-filter-a-block"].([]any)
	if len(rules) != 3 {
		t.Fatalf("rules = %#v", rules)
	}
	m := rules[0].(map[string]any)
	if !reflect.DeepEqual(m["domain_suffix"], []string{"a.example.com", "z.example.com"}) {
		t.Fatalf("domain_suffix 应排序: %#v", m["domain_suffix"])
	}
	if !reflect.DeepEqual(m["domain_regex"], []string{"zregex", "aregex"}) {
		t.Fatalf("domain_regex 应保持原序: %#v", m["domain_regex"])
	}
	qt := rules[1].(map[string]any)["rules"].([]any)[1].(map[string]any)
	if !reflect.DeepEqual(qt["query_type"], []string{"AAAA", "A"}) {
		t.Fatalf("query_type 应保持原序: %#v", qt["query_type"])
	}
	deny := rules[2].(map[string]any)["rules"].([]any)[1].(map[string]any)
	if !reflect.DeepEqual(deny["domain_suffix"], []string{"a.example.com", "z.example.com"}) {
		t.Fatalf("denyallow 的 domain_suffix 应排序: %#v", deny["domain_suffix"])
	}
}
