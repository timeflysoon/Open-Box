package dnsfilter

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestParseLineTable(t *testing.T) {
	type want struct {
		typ, val, act string
		imp, cond     bool
	}
	cases := []struct {
		line string
		ents []want
		ok   bool
	}{
		{"||example.org^", []want{{"domain_suffix", "example.org", "block", false, false}}, true},
		{"||EXAMPLE.org^", []want{{"domain_suffix", "example.org", "block", false, false}}, true},
		{"|example.org^", []want{{"domain", "example.org", "block", false, false}}, true},
		{"@@||example.org^", []want{{"domain_suffix", "example.org", "allow", false, false}}, true},
		{"||example.org^$important", []want{{"domain_suffix", "example.org", "block", true, false}}, true},
		{"@@||example.org^$important", []want{{"domain_suffix", "example.org", "allow", true, false}}, true},
		{"/^ad[0-9]+\\.example\\.com$/", []want{{"domain_regex", "^ad[0-9]+\\.example\\.com$", "block", false, false}}, true},
		{"/^ad[0-9]+\\.example\\.com$/$important", []want{{"domain_regex", "^ad[0-9]+\\.example\\.com$", "block", true, false}}, true},
		{"/ad\\.example$/$dnstype=A|AAAA", []want{{"domain_regex", `ad\.example$`, "block", false, true}}, true},
		{"0.0.0.0 ads.example.com", []want{{"domain", "ads.example.com", "block", false, false}}, true},
		{"127.0.0.1 a.example.com b.example.com # 注释", []want{{"domain", "a.example.com", "block", false, false}, {"domain", "b.example.com", "block", false, false}}, true},
		{":: ip6.example.com", []want{{"domain", "ip6.example.com", "block", false, false}}, true},
		{"ads.example.com", []want{{"domain", "ads.example.com", "block", false, false}}, true},
		{"ADS.Example.com.", []want{{"domain", "ads.example.com", "block", false, false}}, true},
		// 511/462 新支持:无尾 ^、通配符、正则修饰符、dnstype、denyallow、dnsrewrite 无操作值
		{"||example.org", []want{{"domain_suffix", "example.org", "block", false, false}}, true},
		{"||*.example.org^", []want{{"domain_regex", `^(?:.+\.)?.*\.example\.org$`, "block", false, false}}, true},
		{"||ex*.org^", []want{{"domain_regex", `^(?:.+\.)?ex.*\.org$`, "block", false, false}}, true},
		{"||example.org^$dnstype=AAAA|a", []want{{"domain_suffix", "example.org", "block", false, true}}, true},
		{"||example.org^$dnstype=~AAAA", []want{{"domain_suffix", "example.org", "block", false, true}}, true},
		{"||example.org^$important,dnstype=A", []want{{"domain_suffix", "example.org", "block", true, true}}, true},
		{"||example.org^$dnsrewrite=0.0.0.0", []want{{"domain_suffix", "example.org", "block", false, false}}, true},
		{"||example.org^$dnsrewrite=::", []want{{"domain_suffix", "example.org", "block", false, false}}, true},
		{"||example.org^$denyallow=a.com|b.com", []want{{"domain_suffix", "example.org", "block", false, true}}, true},
		{"@@ads.example.com", []want{{"domain", "ads.example.com", "allow", false, false}}, true},
		// 不支持
		{"||example.org^$dnsrewrite=1.2.3.4", nil, false},
		{"||example.org^$client=1.2.3.4", nil, false},
		{"||example.org^$badfilter", nil, false},
		{"||example.org^$dnstype=A|~AAAA", nil, false},
		{"||example.org^$dnstype=NOPE", nil, false},
		{"||example.org^$denyallow=", nil, false},
		{"||example.org^$dnstype=", nil, false},
		{"||example.org/Path^", nil, false},
		{"||example.org/path^", nil, false},
		{"||1.2.3.4^", []want{{"domain_suffix", "1.2.3.4", "block", false, false}}, true},
		{"/[unclosed/", []want{{"domain_regex", "[unclosed", "block", false, false}}, true},
		{"##.ad-banner", nil, false},
		{"[Adblock Plus 2.0]", nil, false},
		{"example.org##.ad", nil, false},
		{"localhost", nil, false},
		{"-bad.example.com", nil, false},
		{"||a*.example.com^", []want{{"domain_regex", "^(?:.+\\.)?a.*\\.example\\.com$", "block", false, false}}, true},
		{"0.0.0.0 -bad.example.com", nil, false},
		{"127.0.0.1 localhost", nil, false},
		{"::1 localhost", nil, false},
	}
	for _, c := range cases {
		ents, ok := parseLine(c.line)
		if ok != c.ok {
			t.Errorf("%q:ok=%v,想要 %v", c.line, ok, c.ok)
			continue
		}
		var got []want
		for _, e := range ents {
			if e.Rule != c.line {
				t.Errorf("%q:rule 应是原行,得到 %q", c.line, e.Rule)
			}
			got = append(got, want{e.Type, e.Value, e.Action, e.Important, e.Conditional})
		}
		if !reflect.DeepEqual(got, c.ents) {
			t.Errorf("%q:\n得到 %v\n想要 %v", c.line, got, c.ents)
		}
	}
}

func TestParseListMixed(t *testing.T) {
	body := "\ufeff[Adblock Plus 2.0]\n! Title: test\n# hosts 注释\n\n" +
		"127.0.0.1 localhost\n::1 localhost ip6-localhost\n0.0.0.0 0.0.0.0\n" +
		"0.0.0.0 ads.example.com\n||tracker.example.net^\n@@||ok.example.net^\n" +
		"||tracker.example.net^\n" + // 重复:entries 保留两条,count 计两行
		"example.org##.banner\n||bad.example.org^$dnsrewrite=NOERROR;A;1.1.1.1\n"
	p, err := ParseList([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 5 {
		t.Fatalf("条目 %d,想要 5:%+v", len(p.Entries), p.Entries)
	}
	if p.Unsupported != 4 || len(p.UnsupportedExamples) != 4 || p.RuleCount() != 5 || p.Count != 5 {
		t.Fatalf("不支持 %d 样例 %v 规则数 %d count %d", p.Unsupported, p.UnsupportedExamples, p.RuleCount(), p.Count)
	}
	if p.UnsupportedExamples[0] != "127.0.0.1 localhost" {
		t.Fatal(p.UnsupportedExamples)
	}
	// 重复行在规则产物里按组去重,预览 entries 与 count 不去重
	if len(p.Rules.Block) != 1 {
		t.Fatalf("应合并成一条普通拦截规则: %+v", p.Rules.Block)
	}
	rule := p.Rules.Block[0]
	vals := rule[TypeDomainSuffix].([]string)
	if len(vals) != 1 || vals[0] != "tracker.example.net" {
		t.Fatalf("规则内后缀应去重: %+v", rule)
	}
}

func TestParseListErrors(t *testing.T) {
	// 511/462 预览对空内容、只有注释、页面规则行都返回 200 的解析结果(0 规则、0 unsupported),
	// 应用时由调用方按 0 条规则报错。
	for name, body := range map[string]string{"空": "", "只有注释": "! a\n# b\n[x]\n", "页面元素行": "##.a\n#@#.b\n"} {
		p, err := ParseList([]byte(body))
		if err != nil || p.RuleCount() != 0 || p.Unsupported != 0 || p.UnsupportedExamples == nil {
			t.Errorf("%s:%v %+v", name, err, p)
		}
	}
	// 只有不支持的行:不报错,让预览能显示「跳过了多少条」
	for name, body := range map[string]string{"只有 localhost": "127.0.0.1 localhost\n", "全是不支持": "||bad\n||bad2\n"} {
		p, err := ParseList([]byte(body))
		if err != nil || p.RuleCount() != 0 || p.Unsupported == 0 {
			t.Errorf("%s:%v %+v", name, err, p)
		}
	}
	// 511/462:二进制正文不整份拒绝,按 Buffer.toString('utf8') 宽松解码后逐行 unsupported。
	bin := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x61, 0x62, 0x63, 0x00, 0x64, 0x65, 0x66}
	p, err := ParseList(bin)
	want := []string{"\ufffdPNG", "\x1a", "\x00\x00\x00\rIHDRabc\x00def"}
	if err != nil || p.RuleCount() != 0 || p.Unsupported != 3 || !reflect.DeepEqual(p.UnsupportedExamples, want) {
		t.Errorf("二进制正文:%v %+v", err, p)
	}
	if decodeUTF8Lossy([]byte{0xe2, 0x82}) != "\ufffd" || decodeUTF8Lossy([]byte{0xff, 0xfe}) != "\ufffd\ufffd" {
		t.Errorf("宽松 UTF-8 解码不符 WHATWG: %q / %q", decodeUTF8Lossy([]byte{0xe2, 0x82}), decodeUTF8Lossy([]byte{0xff, 0xfe}))
	}
	// 511/462:单行 >4096 只是本行 unsupported,不再整份报错
	for _, n := range []int{4097, 10000, 1024 * 100} {
		line := strings.Repeat("a", n)
		p, err := ParseList([]byte(line))
		if err != nil || p.Unsupported != 1 || p.RuleCount() != 0 {
			t.Errorf("超长行 %d:%v %+v", n, err, p)
		}
	}
}

func TestParseListExampleCapAndClip(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20; i++ {
		b.WriteString("||bad" + strings.Repeat("y", 200) + "\n")
	}
	p, err := ParseList([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if p.Unsupported != 20 || len(p.UnsupportedExamples) != MaxUnsupportedExamples {
		t.Fatalf("%d %d", p.Unsupported, len(p.UnsupportedExamples))
	}
	if n := len([]rune(p.UnsupportedExamples[0])); n > maxExampleLen {
		t.Fatalf("样例没截断:%d", n)
	}
}

func TestParseListCountLimit(t *testing.T) {
	// count > 250000 之后的行按 unsupported 计(不整份报错)
	var b strings.Builder
	for i := 0; i <= maxParseCount; i++ {
		b.WriteString("a")
		b.WriteString(itoa(i))
		b.WriteString(".example.com\n")
	}
	b.WriteString("beyond.example.com\n")
	p, err := ParseList([]byte(b.String()))
	if err != nil {
		t.Fatalf("%v", err)
	}
	if p.Count != maxParseCount+1 || p.Unsupported != 1 {
		t.Fatalf("count=%d unsupported=%d", p.Count, p.Unsupported)
	}
}

// 462 engine/dns-filter.test.mjs 的语法/产物向量。
func TestParse511RulesAndSyntax(t *testing.T) {
	body := "! title\n||ads.example.com^\n@@||safe.ads.example.com^\n0.0.0.0 exact.example.com\n" +
		"||*.wild.example.com^$dnstype=A|AAAA\n/^ad[0-9]+\\.example\\.com$/$denyallow=ad1.example.com\n" +
		"||critical.example.com^$important\nexample.com##.banner\n||unknown.example.com^$third-party"
	result, err := ParseList([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 6 || result.Unsupported != 2 {
		t.Fatalf("count=%d unsupported=%d", result.Count, result.Unsupported)
	}
	if !reflect.DeepEqual(result.Rules.Allow, []map[string]any{{TypeDomainSuffix: []string{"safe.ads.example.com"}}}) {
		t.Fatalf("allow rules = %#v", result.Rules.Allow)
	}
	if len(result.Rules.BlockImportant) != 1 {
		t.Fatalf("blockImportant = %#v", result.Rules.BlockImportant)
	}
	blockJSON := jsonOf(result.Rules.Block)
	for _, want := range []string{`"query_type":["A","AAAA"]`, `"invert":true`} {
		if !strings.Contains(blockJSON, want) {
			t.Errorf("普通拦截规则缺少 %s: %s", want, blockJSON)
		}
	}
	if !strings.Contains(jsonOf(result.Rules.Block), `"domain":["exact.example.com"]`) {
		t.Errorf("hosts 精确域名丢了: %s", jsonOf(result.Rules.Block))
	}
	if !strings.Contains(jsonOf(result.Rules.Block), `"domain_regex":["^(?:.+\\.)?.*\\.wild\\.example\\.com$"]`) {
		t.Errorf("通配符正则不对: %s", jsonOf(result.Rules.Block))
	}
	if !strings.Contains(jsonOf(result.Rules.Block), `"domain_suffix":["ad1.example.com"]`) {
		t.Errorf("denyallow 没进附加条件: %s", jsonOf(result.Rules.Block))
	}
	// entries: 每条基础条件一个条目;conditional 标出带附加条件的行
	foundConditional := false
	for _, e := range result.Entries {
		if e.Conditional {
			foundConditional = true
		}
	}
	if !foundConditional || len(result.Entries) != 6 {
		t.Errorf("entries=%+v", result.Entries)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}
