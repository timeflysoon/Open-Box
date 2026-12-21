package dnsfilter

import (
	"context"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 「这个域名是不是被已应用的名单拦下的」。dnsmasq 的查询日志里看不出内核的过滤动了手脚(被拦的域名和真正不存在的域名
// 一样是 NXDOMAIN),所以查询记录要拿域名回头对一遍名单。对法与 core 的 dnsFilter 生成的规则一致:
//
//   - 规则按 462/511 的分组产物来:match(domain / domain_suffix / domain_regex)+ 附加条件(denyallow 的
//     domain_suffix invert、dnstype 的 query_type[+invert]);查询记录没有查询类型时,带 query_type 条件的规则
//     不参与判断(宁可少标也不乱标);
//   - 先看带 $important 的拦截,再看普通拦截;
//   - 带 $important 的拦截只被用户放行和带 $important 的放行排除;普通拦截还要再被普通放行排除;
//   - 放行不分名单,所有启用的名单合在一起算;
//   - 命中的名单取设置里排在前面的那一份。

type matchSet struct {
	exact  map[string]struct{}
	suffix map[string]struct{}
	regex  []*regexp.Regexp
}

func (m *matchSet) empty() bool { return len(m.exact) == 0 && len(m.suffix) == 0 && len(m.regex) == 0 }

func (m *matchSet) add(typ, value string) {
	value = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
	if value == "" {
		return
	}
	switch typ {
	case TypeDomain:
		if m.exact == nil {
			m.exact = map[string]struct{}{}
		}
		m.exact[value] = struct{}{}
	case TypeDomainSuffix:
		if m.suffix == nil {
			m.suffix = map[string]struct{}{}
		}
		m.suffix[value] = struct{}{}
	case TypeDomainRegex:
		// 正则按原样编(不转小写:转了会改变 \D 之类的意思);编不过的跳过,core 那边也编不过
		if re, err := regexp.Compile(strings.TrimSpace(strings.TrimSuffix(value, "."))); err == nil {
			m.regex = append(m.regex, re)
		}
	}
}

func (m *matchSet) addMatch(match map[string]any) {
	for _, field := range domainFields {
		for _, value := range valuesOf(match[field]) {
			m.add(field, value)
		}
	}
}

func suffixMatches(d, suffix string) bool {
	for s := d; s != ""; {
		if s == suffix {
			return true
		}
		i := strings.IndexByte(s, '.')
		if i < 0 {
			break
		}
		s = s[i+1:]
	}
	return false
}

func (m *matchSet) has(d string) bool {
	if _, ok := m.exact[d]; ok {
		return true
	}
	// 后缀:域名本身,以及它的每一级父域
	for s := d; s != ""; {
		if _, ok := m.suffix[s]; ok {
			return true
		}
		i := strings.IndexByte(s, '.')
		if i < 0 {
			break
		}
		s = s[i+1:]
	}
	for _, re := range m.regex {
		if re.MatchString(d) {
			return true
		}
	}
	return false
}

type ruleMatcher struct {
	base        matchSet
	denySuffix  []string
	queryTypes  []string
	queryInvert bool
}

func (rm *ruleMatcher) empty() bool { return rm.base.empty() && len(rm.denySuffix) == 0 }

func compileRule(rule map[string]any) ruleMatcher {
	rm := ruleMatcher{}
	match, extra, _ := ruleShape(rule)
	rm.base.addMatch(match)
	for _, e := range extra {
		cond, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if vals := valuesOf(cond[TypeDomainSuffix]); len(vals) > 0 {
			if inv, _ := cond["invert"].(bool); inv {
				for _, v := range vals {
					v = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v), "."))
					if v != "" {
						rm.denySuffix = append(rm.denySuffix, v)
					}
				}
			}
		}
		if vals := valuesOf(cond["query_type"]); len(vals) > 0 {
			for _, v := range vals {
				if v = strings.ToUpper(strings.TrimSpace(v)); v != "" {
					rm.queryTypes = append(rm.queryTypes, v)
				}
			}
			rm.queryInvert, _ = cond["invert"].(bool)
		}
	}
	return rm
}

func (rm *ruleMatcher) matches(d, qtype string) bool {
	if rm.base.empty() || !rm.base.has(d) {
		return false
	}
	for _, suffix := range rm.denySuffix {
		if suffixMatches(d, suffix) {
			return false
		}
	}
	if len(rm.queryTypes) > 0 {
		if qtype == "" {
			return false
		}
		qtype = strings.ToUpper(qtype)
		hit := false
		for _, t := range rm.queryTypes {
			if t == qtype {
				hit = true
				break
			}
		}
		if rm.queryInvert {
			hit = !hit
		}
		if !hit {
			return false
		}
	}
	return true
}

type listMatch struct {
	name       string
	blockImp   []ruleMatcher
	blockPlain []ruleMatcher
}

// Matcher 判断域名是否被一组名单拦截。创建后只读,可并发使用。
type Matcher struct {
	lists    []listMatch
	userAll  matchSet
	allowImp []ruleMatcher
	allow    []ruleMatcher
}

func compileRules(rules []map[string]any) []ruleMatcher {
	out := make([]ruleMatcher, 0, len(rules))
	for _, r := range rules {
		if m := compileRule(r); !m.empty() {
			out = append(out, m)
		}
	}
	return out
}

func hasRules(r ParsedRules) bool {
	return len(r.Block)+len(r.Allow)+len(r.BlockImportant)+len(r.AllowImportant) > 0
}

func matchAny(list []ruleMatcher, d, qtype string) bool {
	for i := range list {
		if list[i].matches(d, qtype) {
			return true
		}
	}
	return false
}

// NewMatcher 按设置里的名单顺序和各份名单的解析结果建 Matcher。没启用、没有解析结果的名单略过。
func NewMatcher(s Settings, parsed map[string]*Parsed) *Matcher {
	m := &Matcher{}
	for _, l := range s.Lists {
		p := parsed[l.ID]
		if !l.Enabled || p == nil {
			continue
		}
		lm := listMatch{name: l.Name}
		if lm.name == "" {
			lm.name = l.ID
		}
		if hasRules(p.Rules) {
			lm.blockImp = compileRules(p.Rules.BlockImportant)
			lm.blockPlain = compileRules(p.Rules.Block)
			m.allowImp = append(m.allowImp, compileRules(p.Rules.AllowImportant)...)
			m.allow = append(m.allow, compileRules(p.Rules.Allow)...)
		} else {
			// 兼容手工构造、只填 Entries 的旧 Parsed
			for _, e := range p.Entries {
				rm := ruleMatcher{}
				rm.base.add(e.Type, e.Value)
				if rm.empty() {
					continue
				}
				switch {
				case e.Action == ActionAllow && e.Important:
					m.allowImp = append(m.allowImp, rm)
				case e.Action == ActionAllow:
					m.allow = append(m.allow, rm)
				case e.Important:
					lm.blockImp = append(lm.blockImp, rm)
				default:
					lm.blockPlain = append(lm.blockPlain, rm)
				}
			}
		}
		if len(lm.blockImp) > 0 || len(lm.blockPlain) > 0 {
			m.lists = append(m.lists, lm)
		}
	}
	for _, d := range s.AllowDomains {
		if cond, ok := allowDomainCondition(strings.TrimSpace(d)); ok {
			m.userAll.addMatch(cond)
		}
	}
	return m
}

// CheckQuery 判断 domain(已知查询类型 qtype 时)是否被已应用名单拦截,被拦返回命中的名单名。
func (m *Matcher) CheckQuery(domain, qtype string) (bool, string) {
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if d == "" || m == nil {
		return false, ""
	}
	if m.userAll.has(d) || matchAny(m.allowImp, d, qtype) {
		return false, ""
	}
	for i := range m.lists {
		if matchAny(m.lists[i].blockImp, d, qtype) {
			return true, m.lists[i].name
		}
	}
	if matchAny(m.allow, d, qtype) {
		return false, ""
	}
	for i := range m.lists {
		if matchAny(m.lists[i].blockPlain, d, qtype) {
			return true, m.lists[i].name
		}
	}
	return false, ""
}

// Check 判断 domain 是否被拦截(不知道查询类型;带 dnstype 条件的规则不参与),被拦时返回命中的名单名。
func (m *Matcher) Check(domain string) (bool, string) { return m.CheckQuery(domain, "") }

// matcherTTL 是 Classify 多久重新看一次「设置和名单有没有变」。
const matcherTTL = 30 * time.Second

type matcherCache struct {
	mu    sync.Mutex
	key   string
	m     *Matcher
	until time.Time
}

// invalidate 让下一次 Classify 重新看设置和名单。
func (c *matcherCache) invalidate() {
	c.mu.Lock()
	c.until = time.Time{}
	c.mu.Unlock()
}

// matcherKey 是建 Matcher 用到的输入的指纹:设置的指纹加上每份启用名单的更新时间。
func matcherKey(s Settings, st *state) string {
	var b strings.Builder
	b.WriteString(SettingsKey(s))
	ids := make([]string, 0, len(s.Lists))
	for _, l := range s.Lists {
		if l.Enabled {
			ids = append(ids, l.ID+"="+strconv.FormatInt(st.Lists[l.ID].UpdatedAt, 10))
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		b.WriteString("|" + id)
	}
	return b.String()
}

// Classify 给查询记录用:这个域名是不是被已应用的名单拦下的,被拦时给出名单名。
// 过滤没启用、还没应用过、或者读不到设置 / 名单缓存时一律回 false(宁可少标「被拦截」,也不乱标)。
// 名单从缓存文件读(不联网),结果缓存 30 秒;设置或名单更新后下一次会重建。
func (sv *Service) Classify(domain string) (bool, string) {
	return sv.ClassifyQuery(domain, "")
}

// ClassifyQuery 同 Classify,能带上查询类型时一并判断 dnstype 条件。
func (sv *Service) ClassifyQuery(domain, qtype string) (bool, string) {
	m := sv.currentMatcher()
	if m == nil {
		return false, ""
	}
	return m.CheckQuery(domain, qtype)
}

func (sv *Service) currentMatcher() *Matcher {
	c := &sv.mc
	c.mu.Lock()
	defer c.mu.Unlock()
	now := sv.now()
	if now.Before(c.until) {
		return c.m
	}
	c.until = now.Add(matcherTTL)
	if sv.Profiles == nil {
		c.m, c.key = nil, ""
		return nil
	}
	prof, err := sv.Profiles.Get(context.Background())
	if err != nil {
		c.m, c.key = nil, ""
		return nil
	}
	s := FromProfile(prof)
	st, err := sv.load()
	if err != nil || !s.Enabled || st.Applied == nil || !st.Applied.Enabled {
		c.m, c.key = nil, ""
		return nil
	}
	key := matcherKey(s, st)
	if c.m != nil && key == c.key {
		return c.m
	}
	parsed := map[string]*Parsed{}
	for _, l := range s.Lists {
		if !l.Enabled {
			continue
		}
		path := sv.cachePath(l.ID)
		if ls, ok := st.Lists[l.ID]; ok && ls.URL == l.URL && ls.Path != "" {
			path = ls.Path
		}
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if p, err := ParseList(b); err == nil {
			parsed[l.ID] = p
		}
	}
	c.m, c.key = NewMatcher(s, parsed), key
	return c.m
}
