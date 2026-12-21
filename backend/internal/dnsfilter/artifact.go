package dnsfilter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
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

// Group 是要编成一个 .srs 的一组条目。
type Group struct {
	Tag      string
	Rule     map[string]any // sing-box 规则集源码里的一条规则:domain / domain_suffix / domain_regex
	N        int            // 条目数
	ListName string         // 所属名单的显示名(mihomo 过滤产物里的 names 用)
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

// Compile 把各份名单的解析结果和设置里的放行域名编成产物。parsed 的键是名单 id,没有数据的名单直接略过。
// 按设置里名单的顺序处理,结果与 map 遍历顺序无关。
func Compile(s Settings, parsed map[string]*Parsed) *Artifact {
	a := &Artifact{Key: SettingsKey(s), ContentKey: contentKey(s, parsed), Groups: []Group{}, Blocks: []Block{}, Allow: []string{}, AllowImportant: []string{}, UserAllow: []string{}}
	seen := map[string]bool{}
	add := func(g Group) bool {
		if g.N == 0 || seen[g.Tag] {
			return false
		}
		seen[g.Tag] = true
		a.Groups = append(a.Groups, g)
		return true
	}
	for _, l := range s.Lists {
		p := parsed[l.ID]
		if !l.Enabled || p == nil {
			continue
		}
		by := map[string]map[string][]string{}
		for _, e := range p.Entries {
			kind := kindBlock
			switch {
			case e.Action == ActionAllow && e.Important:
				kind = kindAllowImportant
			case e.Action == ActionAllow:
				kind = kindAllow
			case e.Important:
				kind = kindBlockImportant
			}
			if e.Type != TypeDomain && e.Type != TypeDomainSuffix && e.Type != TypeDomainRegex {
				continue
			}
			if by[kind] == nil {
				by[kind] = map[string][]string{}
			}
			by[kind][e.Type] = append(by[kind][e.Type], e.Value)
		}
		for _, kind := range []string{kindBlockImportant, kindBlock, kindAllowImportant, kindAllow} {
			g := makeGroup(l.ID, kind, by[kind])
			g.ListName = l.Name
			if !add(g) {
				continue
			}
			switch kind {
			case kindBlockImportant:
				a.Blocks = append(a.Blocks, Block{Tag: g.Tag, Important: true})
			case kindBlock:
				a.Blocks = append(a.Blocks, Block{Tag: g.Tag})
			case kindAllowImportant:
				a.AllowImportant = append(a.AllowImportant, g.Tag)
			case kindAllow:
				a.Allow = append(a.Allow, g.Tag)
			}
		}
	}
	// 用户放行:511 的文案是「*.example.com 只匹配子域名」,所以泛域名不能写成
	// domain_suffix(那会把根域也放行),和 462 的 allowDomainCondition 一样用正则。
	user := map[string][]string{}
	for _, d := range s.AllowDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		switch {
		case d == "":
		case strings.HasPrefix(d, "*."):
			base := strings.TrimPrefix(d, "*.")
			user[TypeDomainRegex] = append(user[TypeDomainRegex], `^.+\.`+strings.ReplaceAll(base, ".", `\.`)+`$`)
		default:
			user[TypeDomain] = append(user[TypeDomain], d)
		}
	}
	if g := makeGroup("user", kindUser, user); add(g) {
		a.UserAllow = append(a.UserAllow, g.Tag)
	}
	chunkArtifact(a)
	return a
}

// ChunkEntries 是单份规则集的条目上限(与上游 DNS_FILTER_SET_ENTRIES 一致),
// 控制内核编译时的峰值内存。只切单字段名单;多字段规则原样保留。
const ChunkEntries = 25000

func chunkArtifact(a *Artifact) {
	renamed := map[string][]string{}
	groups := make([]Group, 0, len(a.Groups))
	for _, g := range a.Groups {
		if g.N <= ChunkEntries {
			groups = append(groups, g)
			renamed[g.Tag] = []string{g.Tag}
			continue
		}
		parts := splitGroup(g)
		groups = append(groups, parts...)
		tags := make([]string, len(parts))
		for i := range parts {
			tags[i] = parts[i].Tag
		}
		renamed[g.Tag] = tags
	}
	a.Groups = groups
	if len(renamed) == 0 {
		return
	}
	expand := func(tag string) []string {
		if v, ok := renamed[tag]; ok {
			return v
		}
		return []string{tag}
	}
	if len(a.Blocks) > 0 {
		blocks := make([]Block, 0, len(a.Blocks))
		for _, b := range a.Blocks {
			for _, tag := range expand(b.Tag) {
				blocks = append(blocks, Block{Tag: tag, Important: b.Important})
			}
		}
		a.Blocks = blocks
	}
	a.Allow = expandList(a.Allow, expand)
	a.AllowImportant = expandList(a.AllowImportant, expand)
	a.UserAllow = expandList(a.UserAllow, expand)
}

// splitGroup 按条目上限切分一条规则:按 domain / domain_suffix / domain_regex 顺序
// 依次填满一份,附加条件不变。旧 Node 的 chunkRules 也是同样的「保留附加条件」。
func splitGroup(g Group) []Group {
	out := []Group{}
	cur := map[string][]string{}
	n := 0
	flush := func() {
		if n == 0 {
			return
		}
		tag := g.Tag
		if len(out) > 0 {
			tag = fmt.Sprintf("%s-%d", g.Tag, len(out)+1)
		}
		rule := map[string]any{}
		for k, v := range cur {
			rule[k] = v
		}
		out = append(out, Group{Tag: tag, Rule: rule, N: n, ListName: g.ListName})
		cur = map[string][]string{}
		n = 0
	}
	for _, f := range []string{TypeDomain, TypeDomainSuffix, TypeDomainRegex} {
		vals, _ := g.Rule[f].([]string)
		for _, v := range vals {
			cur[f] = append(cur[f], v)
			n++
			if n == ChunkEntries {
				flush()
			}
		}
	}
	flush()
	return out
}

func expandList(in []string, expand func(string) []string) []string {
	out := make([]string, 0, len(in))
	for _, tag := range in {
		out = append(out, expand(tag)...)
	}
	return out
}

// makeGroup 把一组条目排序去重后拼成一条规则;511 的 tag:<id>-block / -important / -allow / -allow-important,
// 用户放行是 user-allow(分片由 chunkArtifact/splitGroup 追加 -2、-3…)。
func makeGroup(id, kind string, fields map[string][]string) Group {
	rule := map[string]any{}
	n := 0
	for _, f := range []string{TypeDomain, TypeDomainSuffix, TypeDomainRegex} {
		vals := uniqSorted(fields[f])
		if len(vals) == 0 {
			continue
		}
		rule[f] = vals
		n += len(vals)
	}
	if n == 0 {
		return Group{}
	}
	label := id + "-" + kind
	switch kind {
	case kindBlock:
		label = id + "-block"
	case kindBlockImportant:
		label = id + "-important"
	case kindAllow:
		label = id + "-allow"
	case kindAllowImportant:
		label = id + "-allow-important"
	case kindUser:
		label = "user-allow"
	}
	return Group{Tag: TagPrefix + label, Rule: rule, N: n}
}

func uniqSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	j := 0
	for i, v := range out {
		if i == 0 || v != out[j-1] {
			out[j] = v
			j++
		}
	}
	return out[:j]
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
		sets[g.Tag] = []any{g.Rule}
	}
	return map[string]any{"names": names, "rules": rules, "sets": sets}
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
