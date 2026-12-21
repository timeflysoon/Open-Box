package dnsfilter

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 名单解析器:对齐上游 v0.1.462/511 的 parseDnsFilter(engine/dns-filter.mjs)。
//
// 语法与产物规则(逐条照 462 明细):
//   - 按行 trim;空行、! / # / [ 开头整行跳过(不计 unsupported);
//   - 单行 >4096(JS UTF-16 长度)或累计识别行数已 >250000 → 本行 unsupported;
//   - @@ 前缀为放行;行内 $ 之后是逗号分隔的修饰符(正则从最后一个 / 之后取,必须以 $ 开头):
//     important / dnstype=A|AAAA(可统一带 ~ 取反)/ denyallow=a.com|b.com / dnsrewrite=0.0.0.0|::;
//     其它修饰符、未知查询类型、混合取反、空值都 unsupported;
//   - /regex/ → domain_regex;0.0.0.0|127.0.0.1|:: + 空白开头为 hosts 行(注释 # 截断,域名逐个校验);
//     其余先去掉开头 || 或 |、去掉一个尾 ^ 或 |:含 * 必须带 || 且只含 [A-Za-z0-9_.*-],生成
//     ^(?:.+\.)?<转义后小写，*→.*>$ 的 domain_regex;否则普通域名按 domain_suffix / domain 归类;
//   - 行按 (kind=block/allow × important, extra 条件数组) 分组;同组 match 各字段按出现顺序追加、末尾去重保序;
//     规则 = and([match, ...extra]):无附加条件就是 match 本身,否则 {type:logical,mode:and,rules}。
//
// unsupported / regexCount 上限与 462 相同:正则与通配符规则累计 >2048 之后的行 unsupported;
// 识别失败每行 unsupported++、样例最多 5 条(每条截 200 字符)。

const (
	// MaxUnsupportedExamples 是「不支持」的样例条数。
	MaxUnsupportedExamples = 5
	maxRuleLine            = 4096
	maxRegexCount          = 2048
	maxParseCount          = 250000
	maxExampleLen          = 200
)

// ErrTooMany 只为兼容旧错误映射保留;511 的解析器不再以条数超限整体报错(每行按 unsupported 计)。
var ErrTooMany = errors.New("名单条目超过上限")

// 条目类型,取值与前端 ruleTypeLabelKey / sing-box 规则字段名一致。
const (
	TypeDomain       = "domain"
	TypeDomainSuffix = "domain_suffix"
	TypeDomainRegex  = "domain_regex"
)

// 动作。
const (
	ActionBlock = "block"
	ActionAllow = "allow"
)

var (
	domainCharRe  = regexp.MustCompile(`^[\p{L}\p{N}_.-]+$`)
	domainLabelRe = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)
	hostsLineRe   = regexp.MustCompile(`^(0\.0\.0\.0|127\.0\.0\.1|::)\s`)
	wildcardRe    = regexp.MustCompile(`^[a-zA-Z0-9_.*-]+$`)
	regexMetaRe   = regexp.MustCompile(`[.+?^${}()|[\]\\]`)
	dnsTypes      = map[string]bool{}
)

func init() {
	for _, t := range strings.Fields("A AAAA CNAME HTTPS SVCB MX TXT PTR NS SOA SRV CAA DNSKEY DS RRSIG NAPTR ANY") {
		dnsTypes[t] = true
	}
}

// Entry 是一条解析出的预览明细,字段与前端 DnsFilterPreviewEntry 一一对应。
type Entry struct {
	Type        string `json:"type"`
	Value       string `json:"value"`
	Rule        string `json:"rule"`
	Action      string `json:"action"`
	Important   bool   `json:"important"`
	Conditional bool   `json:"conditional"`
}

// ParsedRules 是四类规则(逻辑规则由 match + extra 组成),顺序按首次出现分组。
type ParsedRules struct {
	Block          []map[string]any
	Allow          []map[string]any
	BlockImportant []map[string]any
	AllowImportant []map[string]any
}

// Parsed 是一份名单的解析结果。
type Parsed struct {
	Entries             []Entry
	Count               int // 识别成功的行数(511/462 的 count / ruleCount)
	Unsupported         int
	UnsupportedExamples []string
	Rules               ParsedRules
}

// RuleCount 是认出来的可用规则数(511 只统计 supported lines,不含 unsupported)。
func (p *Parsed) RuleCount() int {
	if p.Count != 0 {
		return p.Count
	}
	return len(p.Entries)
}

func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// truncateUTF16 近似 JS String.prototype.slice(0, max)(按 UTF-16 码元数截断)。
func truncateUTF16(s string, max int) string {
	units := 0
	for i, r := range s {
		step := 1
		if r > 0xFFFF {
			step = 2
		}
		if units+step > max {
			return s[:i]
		}
		units += step
	}
	return s
}

// punycodeEncode 按 RFC 3492 把一个标签编码成 punycode(不含 xn-- 前缀)。
// 与 Node domainToASCII 的 label 编码一致(与 internal/system 的同名实现同源)。
func punycodeEncode(s string) (string, bool) {
	const (
		base        = 36
		tmin        = 1
		tmax        = 26
		skew        = 38
		damp        = 700
		initialBias = 72
		initialN    = 128
	)
	runes := []rune(s)
	var out []byte
	basic := 0
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
			basic++
		}
	}
	h := basic
	if basic > 0 {
		out = append(out, '-')
	}
	adapt := func(delta, numPoints int, first bool) int {
		if first {
			delta /= damp
		} else {
			delta /= 2
		}
		delta += delta / numPoints
		k := 0
		for delta > ((base-tmin)*tmax)/2 {
			delta /= base - tmin
			k += base
		}
		return k + (base-tmin+1)*delta/(delta+skew)
	}
	digit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}
	n, delta, bias := initialN, 0, initialBias
	for h < len(runes) {
		m := int(^uint(0) >> 1)
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if m == int(^uint(0)>>1) {
			return "", false
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			if int(r) < n {
				delta++
			}
			if int(r) != n {
				continue
			}
			q := delta
			for k := base; ; k += base {
				t := k - bias
				if t < tmin {
					t = tmin
				} else if t > tmax {
					t = tmax
				}
				if q < t {
					break
				}
				out = append(out, digit(t+(q-t)%(base-t)))
				q = (q - t) / (base - t)
			}
			out = append(out, digit(q))
			bias = adapt(delta, h+1, h == basic)
			delta = 0
			h++
		}
		delta++
		n++
	}
	return string(out), true
}

func domainToASCII(s string) string {
	labels := strings.Split(s, ".")
	for i, label := range labels {
		ascii := true
		for _, r := range label {
			if r >= 0x80 {
				ascii = false
				break
			}
		}
		if ascii {
			continue
		}
		enc, ok := punycodeEncode(label)
		if !ok {
			return ""
		}
		labels[i] = "xn--" + enc
	}
	return strings.Join(labels, ".")
}

// domainName 对齐 462 的 domainName:只收字母/数字/下划线/点/连字符,转小写、去一个末尾点、IDNA 转 ASCII,
// 总长 ≤253、至少一个点、每段 1..63 且只含 [a-z0-9_-]、段首段尾不能是连字符。
func domainName(value string) string {
	if value == "" || !domainCharRe.MatchString(value) {
		return ""
	}
	lower := strings.ToLower(value)
	lower = strings.TrimSuffix(lower, ".")
	name := domainToASCII(lower)
	if len(name) > 253 || !strings.Contains(name, ".") {
		return ""
	}
	for _, label := range strings.Split(name, ".") {
		if !domainLabelRe.MatchString(label) {
			return ""
		}
	}
	return name
}

// allowDomainCondition 对齐 462 的 allowDomainCondition:精确域名用 domain,*.域名用正则匹配其子域(不含根域)。
func allowDomainCondition(raw string) (map[string]any, bool) {
	wildcard := strings.HasPrefix(raw, "*.")
	value := raw
	if wildcard {
		value = raw[2:]
	}
	name := domainName(value)
	if name == "" {
		return nil, false
	}
	if wildcard {
		return map[string]any{TypeDomainRegex: []string{"^.+\\." + strings.ReplaceAll(name, ".", "\\.") + "$"}}, true
	}
	return map[string]any{TypeDomain: []string{name}}, true
}

func escapeRegex(v string) string {
	return regexMetaRe.ReplaceAllStringFunc(v, func(m string) string { return `\` + m })
}

type parsedGroup struct {
	kind  string
	extra []map[string]any
	match map[string][]string
}

type condField struct {
	field  string
	values []string
}

func andRule(parts []any) map[string]any {
	if len(parts) == 1 {
		if m, ok := parts[0].(map[string]any); ok {
			return m
		}
	}
	return map[string]any{"type": "logical", "mode": "and", "rules": parts}
}

type regexCounter struct{ n int }

func (c *regexCounter) next() (int, bool) {
	c.n++
	return c.n, c.n <= maxRegexCount
}

func parseModifiers(modifiers string) (bool, []map[string]any, bool) {
	important := false
	extra := []map[string]any{}
	for _, modifier := range strings.Split(modifiers, ",") {
		if modifier == "" {
			continue
		}
		if modifier == "important" {
			important = true
			continue
		}
		parts := strings.Split(modifier, "=")
		key := parts[0]
		value, hasValue := "", len(parts) > 1
		if hasValue {
			value = parts[1]
		}
		switch {
		case key == "dnstype" && hasValue && value != "":
			types := strings.Split(strings.ToUpper(value), "|")
			negative := strings.HasPrefix(types[0], "~")
			clean := make([]string, 0, len(types))
			for _, t := range types {
				if strings.HasPrefix(t, "~") != negative {
					return false, nil, false
				}
				name := strings.TrimPrefix(t, "~")
				if !dnsTypes[name] {
					return false, nil, false
				}
				clean = append(clean, name)
			}
			cond := map[string]any{"query_type": clean}
			if negative {
				cond["invert"] = true
			}
			extra = append(extra, cond)
		case key == "denyallow" && hasValue && value != "":
			names := strings.Split(value, "|")
			for i := range names {
				names[i] = domainName(names[i])
				if names[i] == "" {
					return false, nil, false
				}
			}
			extra = append(extra, map[string]any{"domain_suffix": names, "invert": true})
		case key == "dnsrewrite" && hasValue && (value == "0.0.0.0" || value == "::"):
			// 511/462 接受这两个无操作值,不生成附加条件
		default:
			return false, nil, false
		}
	}
	return important, extra, true
}

type lineResult struct {
	allow     bool
	important bool
	extra     []map[string]any
	conds     []condField
}

func parseLineWithBudget(original string, budget *regexCounter) (lineResult, bool) {
	line := original
	res := lineResult{}
	if strings.HasPrefix(line, "@@") {
		res.allow = true
		line = line[2:]
	}
	modifiers := ""
	if strings.HasPrefix(line, "/") {
		end := strings.LastIndex(line, "/")
		if end <= 0 || (len(line) > end+1 && line[end+1] != '$') {
			return res, false
		}
		if len(line) > end+2 {
			modifiers = line[end+2:]
		}
		line = line[:end+1]
	} else if i := strings.Index(line, "$"); i >= 0 {
		modifiers = line[i+1:]
		line = line[:i]
	}
	important, extra, ok := parseModifiers(modifiers)
	if !ok {
		return res, false
	}
	res.important = important
	res.extra = extra
	if strings.HasPrefix(line, "/") && strings.HasSuffix(line, "/") {
		if _, ok := budget.next(); !ok {
			return res, false
		}
		res.conds = []condField{{TypeDomainRegex, []string{line[1 : len(line)-1]}}}
		return res, true
	}
	if hostsLineRe.MatchString(line) {
		body := line
		if i := strings.Index(body, "#"); i >= 0 {
			body = body[:i]
		}
		body = jsTrim(body)
		fields := strings.Fields(body)
		if len(fields) <= 1 {
			return res, false
		}
		names := make([]string, 0, len(fields)-1)
		for _, raw := range fields[1:] {
			n := domainName(raw)
			if n == "" {
				return res, false
			}
			names = append(names, n)
		}
		if len(names) == 0 {
			return res, false
		}
		res.conds = []condField{{TypeDomain, names}}
		return res, true
	}
	suffix := strings.HasPrefix(line, "||")
	exact := !suffix && strings.HasPrefix(line, "|")
	if suffix {
		line = line[2:]
	} else if exact {
		line = line[1:]
	}
	if strings.HasSuffix(line, "^") || strings.HasSuffix(line, "|") {
		line = line[:len(line)-1]
	}
	if strings.Contains(line, "*") {
		if !suffix || !wildcardRe.MatchString(line) {
			return res, false
		}
		if _, ok := budget.next(); !ok {
			return res, false
		}
		re := `^(?:.+\.)?` + strings.ReplaceAll(escapeRegex(strings.ToLower(line)), "*", ".*") + `$`
		res.conds = []condField{{TypeDomainRegex, []string{re}}}
		return res, true
	}
	name := domainName(line)
	if name == "" {
		return res, false
	}
	field := TypeDomain
	if suffix && !exact {
		field = TypeDomainSuffix
	}
	res.conds = []condField{{field, []string{name}}}
	return res, true
}

// ParseList 解析名单文本(511/462 parseDnsFilter)。识别失败的行计入 unsupported,不整体报错;
// 511/462 没有"看起来是二进制就整份拒绝":内容按 Buffer.toString('utf8') 的宽松解码后按行解析,
// 二进制字节变成 U+FFFD / 控制字符后通常全是 unsupported(0 条可用规则由调用方在应用时报错)。
func ParseList(body []byte) (*Parsed, error) {
	out := &Parsed{Entries: []Entry{}, UnsupportedExamples: []string{},
		Rules: ParsedRules{Block: []map[string]any{}, Allow: []map[string]any{}, BlockImportant: []map[string]any{}, AllowImportant: []map[string]any{}}}
	budget := &regexCounter{}
	var groups []*parsedGroup
	byKey := map[string]*parsedGroup{}
	trimmed := strings.TrimPrefix(decodeUTF8Lossy(body), "\ufeff")
	for _, raw := range strings.Split(trimmed, "\n") {
		line := jsTrim(raw)
		if line == "" || strings.HasPrefix(line, "!") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		original := line
		if utf16Len(line) > maxRuleLine || out.Count > maxParseCount {
			out.Unsupported++
			if len(out.UnsupportedExamples) < MaxUnsupportedExamples {
				out.UnsupportedExamples = append(out.UnsupportedExamples, truncateUTF16(original, maxExampleLen))
			}
			continue
		}
		lr, ok := parseLineWithBudget(line, budget)
		if !ok {
			out.Unsupported++
			if len(out.UnsupportedExamples) < MaxUnsupportedExamples {
				out.UnsupportedExamples = append(out.UnsupportedExamples, truncateUTF16(original, maxExampleLen))
			}
			continue
		}
		kind := "block"
		if lr.allow {
			kind = "allow"
		}
		if lr.important {
			kind += "Important"
		}
		extra := lr.extra
		if extra == nil {
			extra = []map[string]any{}
		}
		keyBytes, _ := json.Marshal([]any{kind, extra})
		key := string(keyBytes)
		group := byKey[key]
		if group == nil {
			group = &parsedGroup{kind: kind, extra: extra, match: map[string][]string{}}
			byKey[key] = group
			groups = append(groups, group)
		}
		for _, c := range lr.conds {
			group.match[c.field] = append(group.match[c.field], c.values...)
			action := ActionBlock
			if lr.allow {
				action = ActionAllow
			}
			for _, v := range c.values {
				out.Entries = append(out.Entries, Entry{Type: c.field, Value: v, Rule: original, Action: action,
					Important: lr.important, Conditional: len(extra) > 0})
			}
		}
		out.Count++
	}
	appendRule := func(kind string, rule map[string]any) {
		switch kind {
		case "block":
			out.Rules.Block = append(out.Rules.Block, rule)
		case "allow":
			out.Rules.Allow = append(out.Rules.Allow, rule)
		case "blockImportant":
			out.Rules.BlockImportant = append(out.Rules.BlockImportant, rule)
		case "allowImportant":
			out.Rules.AllowImportant = append(out.Rules.AllowImportant, rule)
		}
	}
	for _, g := range groups {
		match := map[string]any{}
		for field, vals := range g.match {
			seen := map[string]bool{}
			uniq := make([]string, 0, len(vals))
			for _, v := range vals {
				if !seen[v] {
					seen[v] = true
					uniq = append(uniq, v)
				}
			}
			match[field] = uniq
		}
		parts := make([]any, 0, len(g.extra)+1)
		parts = append(parts, match)
		for _, e := range g.extra {
			parts = append(parts, e)
		}
		appendRule(g.kind, andRule(parts))
	}
	return out, nil
}

// 旧测试/调用方的单行解析辅助(不参与 ParseList 的正则预算;新逻辑请走 ParseList)。
func parseLine(line string) ([]Entry, bool) {
	lr, ok := parseLineWithBudget(line, &regexCounter{})
	if !ok {
		return nil, false
	}
	action := ActionBlock
	if lr.allow {
		action = ActionAllow
	}
	out := []Entry{}
	for _, c := range lr.conds {
		for _, v := range c.values {
			out = append(out, Entry{Type: c.field, Value: v, Rule: line, Action: action,
				Important: lr.important, Conditional: len(lr.extra) > 0})
		}
	}
	return out, true
}

// decodeUTF8Lossy 按 WHATWG/JS Buffer.toString('utf8') 的规则把字节解成字符串:
// 非法的前导/续字节各产生一个 U+FFFD;被截断的多字节序列在结尾只产生一个 U+FFFD
// (与 Go 的 range 对每个坏字节都产 RuneError 不同,后者是 511/462 的 Buffer 原文口径)。
func decodeUTF8Lossy(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	out.Grow(len(b) + 8)
	var cp rune
	needed, seen := 0, 0
	var lower, upper byte = 0x80, 0xbf
	for i := 0; i < len(b); {
		c := b[i]
		if needed == 0 {
			switch {
			case c <= 0x7f:
				out.WriteByte(c)
				i++
			case c >= 0xc2 && c <= 0xdf:
				needed, cp, seen = 1, rune(c&0x1f), 0
				lower, upper = 0x80, 0xbf
				i++
			case c >= 0xe0 && c <= 0xef:
				needed, cp, seen = 2, rune(c&0x0f), 0
				lower, upper = 0x80, 0xbf
				if c == 0xe0 {
					lower = 0xa0
				} else if c == 0xed {
					upper = 0x9f
				}
				i++
			case c >= 0xf0 && c <= 0xf4:
				needed, cp, seen = 3, rune(c&0x07), 0
				lower, upper = 0x80, 0xbf
				if c == 0xf0 {
					lower = 0x90
				} else if c == 0xf4 {
					upper = 0x8f
				}
				i++
			default:
				out.WriteRune(utf8.RuneError)
				i++
			}
			continue
		}
		if c < lower || c > upper {
			out.WriteRune(utf8.RuneError)
			needed, seen, cp = 0, 0, 0
			lower, upper = 0x80, 0xbf
			continue // reprocess this byte as a new lead
		}
		lower, upper = 0x80, 0xbf
		cp = (cp << 6) | rune(c&0x3f)
		seen++
		i++
		if seen == needed {
			out.WriteRune(cp)
			needed, seen, cp = 0, 0, 0
		}
	}
	if needed != 0 {
		out.WriteRune(utf8.RuneError)
	}
	return out.String()
}
