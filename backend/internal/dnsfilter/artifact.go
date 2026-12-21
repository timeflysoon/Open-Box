package dnsfilter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
)

// 名单「应用」的产物。自己的设计,依据 core 的 dnsFilter 入参约定(core/internal/dnsfilter 的包注释和测试数据里的形状)
// 和 sing-box 官方文档的规则集格式,没有参照上游:
//
//   - 每份启用的名单按「拦截 / 放行 × 是否 $important」分成最多四组,每组编成一个 .srs 规则集(域名精确、域名后缀、域名正则三个字段);
//   - 用户的放行域名(allowDomains)另编一个规则集;
//   - core 拿到 {key, sets, blocks, allow, allowImportant, userAllow},生成「命中拦截集且不在放行集里就回 NXDOMAIN」的 DNS 规则。

// TagPrefix 是过滤规则集 tag 和文件名的共同前缀;清理旧文件时只认这个前缀。
const TagPrefix = "dns-filter-"

// 一组条目的种类(511 的产物 tag 直接由名单 id + 种类名拼成,带 -2/-3 分片后缀)。
const (
	kindBlock          = "b"
	kindBlockImportant = "bi"
	kindAllow          = "a"
	kindAllowImportant = "ai"
	kindUser           = "u"
)

// Group 是要编成一个 .srs 的一组条目(511 的规则集源码是 {version:4, rules:[...]} 的规则数组)。
type Group struct {
	Tag string
	// Rule 保留为第一条规则(旧调用方/测试用);Rules 是完整规则数组。
	Rule     map[string]any
	Rules    []map[string]any
	N        int    // 组内域名条目数(matchEntries 合计)
	ListName string // 所属名单的显示名(mihomo 过滤产物里的 names 用)
}

// SourceRules 返回该规则集的规则数组;旧构造只填 Rule 时按单条规则处理。
func (g Group) SourceRules() []map[string]any {
	if len(g.Rules) > 0 {
		return g.Rules
	}
	if g.Rule != nil {
		return []map[string]any{g.Rule}
	}
	return []map[string]any{}
}

// Source 生成 sing-box rule-set 源码 JSON:{"version":4,"rules":[...]}。
func (g Group) Source() ([]byte, error) {
	type source struct {
		Version int              `json:"version"`
		Rules   []map[string]any `json:"rules"`
	}
	return json.Marshal(source{Version: 4, Rules: g.SourceRules()})
}

// Block 对应 core 的 blocks 项。
type Block struct {
	Tag       string `json:"tag"`
	Important bool   `json:"important"`
}

// Artifact 是一次应用编出来的全部内容。
type Artifact struct {
	Key            string
	ContentKey     string
	Groups         []Group
	Blocks         []Block
	Allow          []string
	AllowImportant []string
	UserAllow      []string
}

// SettingsKey 是设置的指纹:511 的 filterKey(filterSettings 完整设置不含 autoUpdate 的规范化 JSON,
// 与 config.meta.json 的 dnsFilter.key 一致)。core / 面板 / 部署元数据都用它判断「产物是不是按当前设置编的」。
func SettingsKey(s Settings) string { return SettingsKey511(s) }

// ChunkEntries 是单份规则集的条目上限(与上游 DNS_FILTER_SET_ENTRIES 一致)。
const ChunkEntries = 25000

var domainFields = []string{TypeDomain, TypeDomainSuffix, TypeDomainRegex}

func valuesOf(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, v := range x {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// matchEntries 对应 462 的 matchEntries:统计一条 match 的 domain / domain_suffix / domain_regex 条目数。
func matchEntries(match map[string]any) int {
	n := 0
	for _, field := range domainFields {
		n += len(valuesOf(match[field]))
	}
	return n
}

func cloneMatch(match map[string]any) map[string]any {
	out := make(map[string]any, len(match))
	for _, field := range domainFields {
		if vals := valuesOf(match[field]); len(vals) > 0 {
			out[field] = append([]string(nil), vals...)
		}
	}
	for k, v := range match {
		if k == "type" || k == "mode" || k == "rules" || k == "invert" || k == "query_type" {
			continue
		}
		if _, has := out[k]; !has {
			out[k] = v
		}
	}
	return out
}

func ruleShape(rule map[string]any) (match map[string]any, extra []any, logical bool) {
	if rule["type"] == "logical" {
		parts, _ := rule["rules"].([]any)
		if len(parts) > 0 {
			if m, ok := parts[0].(map[string]any); ok {
				return m, parts[1:], true
			}
		}
	}
	return rule, []any{}, false
}

func chunkRule(part map[string]any, extra []any) map[string]any {
	parts := make([]any, 0, len(extra)+1)
	parts = append(parts, part)
	parts = append(parts, extra...)
	return andRule(parts)
}

// chunkRules 逐条照 462 的 chunkRules:按域名条目数把规则切成多份;单条超过上限时按
// domain / domain_suffix / domain_regex 顺序切段并给每段保留同样附加条件,先填满当前份再开新份。
func chunkRules(rules []map[string]any, max int) [][]map[string]any {
	chunks := [][]map[string]any{{}}
	used := 0
	push := func(rule map[string]any, size int) {
		if used+size > max && len(chunks[len(chunks)-1]) > 0 {
			chunks = append(chunks, []map[string]any{})
			used = 0
		}
		chunks[len(chunks)-1] = append(chunks[len(chunks)-1], rule)
		used += size
	}
	for _, rule := range rules {
		match, extra, _ := ruleShape(rule)
		size := matchEntries(match)
		if size <= max {
			push(rule, size)
			continue
		}
		type pair struct {
			field string
			value string
		}
		pairs := []pair{}
		for _, field := range domainFields {
			for _, value := range valuesOf(match[field]) {
				pairs = append(pairs, pair{field, value})
			}
		}
		for i := 0; i < len(pairs); {
			room := max
			if len(chunks[len(chunks)-1]) > 0 {
				room = max - used
			}
			if room <= 0 {
				room = max
			}
			take := len(pairs) - i
			if take > room {
				take = room
			}
			part := map[string]any{}
			for _, p := range pairs[i : i+take] {
				part[p.field] = append(valuesOf(part[p.field]), p.value)
			}
			for _, field := range domainFields {
				if vals, ok := part[field].([]string); ok {
					part[field] = vals
				}
			}
			push(chunkRule(part, extra), take)
			i += take
		}
	}
	out := chunks[:0]
	for _, c := range chunks {
		if len(c) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func chunkEntryCount(chunk []map[string]any) int {
	n := 0
	for _, rule := range chunk {
		match, _, _ := ruleShape(rule)
		n += matchEntries(match)
	}
	return n
}

func parsedRulesOf(p *Parsed, kind string) []map[string]any {
	switch kind {
	case "block":
		return p.Rules.Block
	case "allow":
		return p.Rules.Allow
	case "blockImportant":
		return p.Rules.BlockImportant
	case "allowImportant":
		return p.Rules.AllowImportant
	}
	return nil
}

// Compile 把各份名单的解析结果和设置里的放行域名编成 511 产物:
// 每份名单按 blockImportant(important) / block / allow / allowImportant(allow-important) 顺序,
// 每类按 25000 条切成 tag `dns-filter-<id>-<label>[-N]` 的多份规则集;用户放行单独一份 user-allow。
func Compile(s Settings, parsed map[string]*Parsed) *Artifact {
	a := &Artifact{Key: SettingsKey(s), ContentKey: contentKey(s, parsed), Groups: []Group{}, Blocks: []Block{}, Allow: []string{}, AllowImportant: []string{}, UserAllow: []string{}}
	kinds := []struct {
		kind  string
		label string
	}{
		{"blockImportant", "important"},
		{"block", "block"},
		{"allow", "allow"},
		{"allowImportant", "allow-important"},
	}
	for _, l := range s.Lists {
		p := parsed[l.ID]
		if !l.Enabled || p == nil {
			continue
		}
		for _, k := range kinds {
			chunks := chunkRules(parsedRulesOf(p, k.kind), ChunkEntries)
			for idx, chunk := range chunks {
				tag := TagPrefix + l.ID + "-" + k.label
				if idx > 0 {
					tag += "-" + strconv.Itoa(idx+1)
				}
				first := chunk[0]
				g := Group{Tag: tag, Rules: chunk, Rule: first, N: chunkEntryCount(chunk), ListName: l.Name}
				a.Groups = append(a.Groups, g)
				switch k.kind {
				case "blockImportant":
					a.Blocks = append(a.Blocks, Block{Tag: tag, Important: true})
				case "block":
					a.Blocks = append(a.Blocks, Block{Tag: tag})
				case "allow":
					a.Allow = append(a.Allow, tag)
				case "allowImportant":
					a.AllowImportant = append(a.AllowImportant, tag)
				}
			}
		}
	}
	if len(s.AllowDomains) > 0 {
		// 511 的 user-allow 集合编成一条规则(domain 与 domain_regex 同在一张 match 里),不是每条域名一条规则。
		user := map[string]any{}
		n := 0
		for _, raw := range s.AllowDomains {
			if cond, ok := allowDomainCondition(raw); ok {
				for _, field := range domainFields {
					if vals := valuesOf(cond[field]); len(vals) > 0 {
						user[field] = append(valuesOf(user[field]), vals...)
						n += len(vals)
					}
				}
			}
		}
		if n > 0 {
			g := Group{Tag: TagPrefix + "user-allow", Rules: []map[string]any{user}, Rule: user, N: n}
			a.Groups = append(a.Groups, g)
			a.UserAllow = append(a.UserAllow, g.Tag)
		}
	}
	return a
}

// contentKey 是名单正文的指纹(设置相同时,名单内容变了 key 也会变)。
// 对应旧 Node dns-filter.mjs 的 contentKey:sha256 前 16 位十六进制。
func contentKey(s Settings, parsed map[string]*Parsed) string {
	h := sha256.New()
	h.Write([]byte(SettingsKey(s)))
	for _, l := range s.Lists {
		if !l.Enabled {
			continue
		}
		p := parsed[l.ID]
		if p == nil {
			continue
		}
		for _, e := range p.Entries {
			h.Write([]byte{0})
			h.Write([]byte(e.Type))
			h.Write([]byte{0})
			h.Write([]byte(e.Value))
			h.Write([]byte{0})
			h.Write([]byte(e.Action))
			if e.Important {
				h.Write([]byte{1})
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// contentHash16 是名单内容的 sha256 前 16 位(511 缓存文件名与 hash 字段的口径)。
func contentHash16(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])[:16]
}

// ForCore 拼成 core 的 dnsFilter 入参。dir 是规则集目录:每个规则集是 <dir>/<tag>.srs。
// 所有数组都不为 nil。
func (a *Artifact) ForCore(dir string) map[string]any {
	sets := make([]any, 0, len(a.Groups))
	for _, g := range a.Groups {
		sets = append(sets, map[string]any{"type": "local", "tag": g.Tag, "format": "binary", "path": filepath.Join(dir, g.Tag+".srs")})
	}
	blocks := make([]any, 0, len(a.Blocks))
	for _, b := range a.Blocks {
		blocks = append(blocks, map[string]any{"tag": b.Tag, "important": b.Important})
	}
	strs := func(in []string) []any {
		out := make([]any, 0, len(in))
		for _, s := range in {
			out = append(out, s)
		}
		return out
	}
	return map[string]any{
		"key": a.Key, "contentKey": a.ContentKey, "sets": sets, "blocks": blocks,
		"allow": strs(a.Allow), "allowImportant": strs(a.AllowImportant), "userAllow": strs(a.UserAllow),
	}
}

// ForMihomo 拼成 511 的 mihomo 过滤产物(filter-<key>.json):{names, rules, sets}。
//   - names:块规则集 tag → 名单显示名(511 只给 block / important 块,不含放行集合)
//   - rules:命中块且不在放行集合里的 NXDOMAIN 规则(important 轮在前、普通轮在后)
//   - sets:规则集 tag → 规则对象数组(每个 tag 一个 chunk)
func (a *Artifact) ForMihomo() map[string]any {
	names := map[string]any{}
	for _, b := range a.Blocks {
		for _, g := range a.Groups {
			if g.Tag == b.Tag && g.ListName != "" {
				names[b.Tag] = g.ListName
				break
			}
		}
	}
	ruleSet := func(tags []string) []any {
		out := make([]any, 0, len(tags))
		for _, t := range tags {
			out = append(out, t)
		}
		return out
	}
	rules := []any{}
	for _, important := range []bool{true, false} {
		for _, b := range a.Blocks {
			if b.Important != important {
				continue
			}
			excluded := make([]string, 0, len(a.UserAllow)+len(a.AllowImportant)+len(a.Allow))
			excluded = append(excluded, a.UserAllow...)
			excluded = append(excluded, a.AllowImportant...)
			if !important {
				excluded = append(excluded, a.Allow...)
			}
			parts := []any{map[string]any{"rule_set": []any{b.Tag}}}
			if len(excluded) > 0 {
				parts = append(parts, map[string]any{"rule_set": ruleSet(excluded), "invert": true})
			}
			var rule map[string]any
			if len(parts) == 1 {
				rule = parts[0].(map[string]any)
			} else {
				rule = map[string]any{"type": "logical", "mode": "and", "rules": parts}
			}
			rule["action"] = "predefined"
			rule["rcode"] = "NXDOMAIN"
			rules = append(rules, rule)
		}
	}
	sets := map[string]any{}
	for _, g := range a.Groups {
		if _, exists := sets[g.Tag]; exists {
			continue
		}
		list := make([]any, 0, len(g.SourceRules()))
		for _, r := range g.SourceRules() {
			list = append(list, mihomoNormalizeRule(r))
		}
		sets[g.Tag] = list
	}
	return map[string]any{"names": names, "rules": rules, "sets": sets}
}

// mihomoNormalizeRule 对齐 511 mihomo 过滤产物:sets 里只把 domain 与 domain_suffix
// 数组排序去重(含嵌套 logical 规则里的 denyallow 等条件),domain_regex / query_type 保持原顺序。
func mihomoNormalizeRule(rule map[string]any) map[string]any {
	out := make(map[string]any, len(rule))
	for k, v := range rule {
		switch x := v.(type) {
		case []string:
			if k == "domain" || k == "domain_suffix" {
				vals := append([]string(nil), x...)
				sort.Strings(vals)
				uniq := vals[:0]
				for _, s := range vals {
					if len(uniq) == 0 || uniq[len(uniq)-1] != s {
						uniq = append(uniq, s)
					}
				}
				out[k] = append([]string(nil), uniq...)
			} else {
				out[k] = append([]string(nil), x...)
			}
		case []any:
			if k == "rules" {
				parts := make([]any, 0, len(x))
				for _, part := range x {
					if m, ok := part.(map[string]any); ok {
						parts = append(parts, mihomoNormalizeRule(m))
					} else {
						parts = append(parts, part)
					}
				}
				out[k] = parts
			} else {
				out[k] = x
			}
		case map[string]any:
			out[k] = mihomoNormalizeRule(x)
		default:
			out[k] = v
		}
	}
	return out
}

// SettingsKey511 是 511 config.meta.json 的 dnsFilter.key：完整设置（不含 autoUpdate）的 JSON
// 规范化串做 sha256 取前 16 位（与 462 engine/dns-filter.mjs 的 filterKey 一致）。
func SettingsKey511(s Settings) string {
	type listKey struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		URL     string `json:"url"`
		Enabled bool   `json:"enabled"`
	}
	v := struct {
		Enabled      bool      `json:"enabled"`
		Lists        []listKey `json:"lists"`
		AllowDomains []string  `json:"allowDomains"`
	}{Enabled: s.Enabled, Lists: []listKey{}, AllowDomains: []string{}}
	for _, l := range s.Lists {
		v.Lists = append(v.Lists, listKey{l.ID, l.Name, l.URL, l.Enabled})
	}
	v.AllowDomains = append(v.AllowDomains, s.AllowDomains...)
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
