// Package targetrouting 实现连接页「改分流」背后的逻辑(/api/openbox/profile/target-routing):
// 按目标(域名 / IP)查它命中哪些站点集(目标分流)的规则,并在站点集里增删一条手写规则。
//
// 对齐依据(上游闭源,只看前端行为):panel/src/api/openbox.ts 的 OpenboxTargetRouting* 类型与
// ConnectionTargetRoutingDialog.vue ——
//   - 「目标分流」就是档案 routing.policies 里的站点集;停用的站点集不进内核配置,所以既不参与命中、也不能被选;
//   - 命中顺序对齐 462/526:custom → targetOverrides → 各启用站点集(先规则集,再手写字段 domain → domain_suffix →
//     domain_keyword → ip_cidr);站点集手写的条目 source=policy(可删),规则集链接 / 规则库分类里的条目
//     source=ruleset/geosite/geoip/ruleUrl(只读,实际展开规则集核对是否命中);规则集可核对时 incomplete=false,
//     只有缺失 / 解码失败 / 无法完整核对时才标 incomplete=true;
//   - addition 是「按当前输入添加时会写进去的那一条」(域名 / 后缀小写去点,IP 写成 /32 或 /128 的 CIDR,IP 段取网络地址);
//   - probeTarget 是 526 新增的连通性测试目标(original 命中覆盖时用 original;非 /32、/128 的 IP 段为空);
//   - 增删只改档案、不自动重启内核(重启会断开连接),调用方据 pendingRestart 提示「内核尚未应用」。
package targetrouting

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
)

const (
	maxMatches   = 200 // 一次查询最多回多少条命中(路由器内存小,也没人要看更多)
	maxPolicyIDs = 64  // 一次最多往多少个站点集里加
	maxRegexLen  = 512 // 规则集里的正则超过这个长度不拿来匹配
)

// 条目类型(与前端 OpenboxTargetRoutingMatch.type、policyentries 的类型串一致)。
const (
	TypeDomain        = rulelist.TypeDomain
	TypeDomainSuffix  = rulelist.TypeDomainSuffix
	TypeDomainKeyword = rulelist.TypeDomainKeyword
	TypeIPCIDR        = rulelist.TypeIPCIDR
	// 输入框里的「IP」,查询 / 添加时规整成 /32 或 /128 的 ip_cidr。
	typeIP = "ip"
)

// 命中的来源。
const (
	SourcePolicy   = "policy"
	SourceRuleset  = "ruleset"
	SourceOverride = "override" // 511:目标覆写(routing.targetOverrides)命中
)

// ErrCoreUnavailable 表示没有可用的 openbox-core(站点集的规范化在核心里)。
var ErrCoreUnavailable = policyentries.ErrCoreUnavailable

// InputError 是调用方参数有问题(接口回 400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// ConflictError 表示要删的规则已经不在档案里(接口回 409,511 文案 The routing rule has changed)。
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string { return e.Msg }

// Source 提供规范化后的分流(*policyentries.Service 满足它)。
// 规则集实际核对用可选接口 ruleSetSource(RuleSetEntries);未实现时规则集一律记为无法核对(incomplete)。
type Source interface {
	Routing(ctx context.Context) (policyentries.Routing, error)
	ExpandPolicy(ctx context.Context, p policyentries.Policy) ([]policyentries.Entry, []string, error)
}

// Store 在存储锁里读改写站点集列表(*profile.Service 满足它)。
type Store interface {
	UpdatePolicies(ctx context.Context, change func(list []any) ([]any, error)) ([]any, error)
	// UpdateTargetOverrides 改 routing.targetOverrides(511 的目标覆写),change 返回的新列表 entire 替换。
	UpdateTargetOverrides(ctx context.Context, change func(list []any) ([]any, error)) ([]any, error)
}

// Service 是「改分流」服务。
type Service struct {
	src   Source
	store Store
}

// New 创建服务。
func New(src Source, store Store) *Service { return &Service{src: src, store: store} }

// Policy 是可选的目标分流组(前端 OpenboxTargetRoutingPolicy)。
type Policy struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Match 是一条命中的规则(前端 OpenboxTargetRoutingMatch)。
// 字段顺序按 526 响应里的键序(字母序)排列,便于直接逐字节比对。
type Match struct {
	Name      string `json:"name"`
	Outbound  string `json:"outbound,omitempty"`
	PolicyID  string `json:"policyId,omitempty"`
	Removable bool   `json:"removable"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	Value     string `json:"value"`
}

// Addition 是按当前输入「添加」时会写进去的那一条。
type Addition struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Lookup 是查询结果(前端 OpenboxTargetRoutingLookup,不含 first)。
type Lookup struct {
	Policies   []Policy  `json:"policies"`
	Matches    []Match   `json:"matches"`
	Addition   *Addition `json:"addition,omitempty"`
	Incomplete bool      `json:"incomplete"`
	// PolicyID 是 511 响应里的顶层字段（当前查询语义下为 null）。
	PolicyID *string `json:"policyId"`
	// ProbeTarget 是 526 新增:供「改分流」连通性测试探测的目标(域名或单个 IP;IP 段取不出单个地址时为空)。
	ProbeTarget string `json:"probeTarget"`
}

// FirstLookup 是 first=1 的结果:在 Lookup 之上多一个 first(没有命中时是 null,键始终在)。
type FirstLookup struct {
	Lookup
	First *Match `json:"first"`
}

// ---- 目标解析 ----

// target 是规整后的查询目标。
type target struct {
	host   string       // 域名类:小写、去尾点
	prefix netip.Prefix // IP 类:已取网络地址
	isIP   bool
	qtype  string // 解析后的输入类型:domain / domain_suffix / ip / ip_cidr
	add    Addition
}

func invalidTarget() error { return &InputError{Msg: "请输入有效的域名、IP 或 IP 段"} }

func stripBrackets(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '[' && s[len(s)-1] == ']' {
		return s[1 : len(s)-1]
	}
	return s
}

// validHost 判断 s(已小写、去尾点)是不是合法的主机名:只收 ASCII(punycode 形式),
// 每段 1~63 个字符,字母 / 数字 / 连字符 / 下划线,连字符不在首尾,总长 ≤ 253;纯 IP 不算域名。
func validHost(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return false
			}
		}
	}
	return true
}

func parseAddr(s string) (netip.Addr, bool) {
	if strings.Contains(s, "%") {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// parseTarget 按 typ(domain / domain_suffix / ip / ip_cidr)规整 text。typ 为空 = 自动判断(first=1 用)。
func parseTarget(text, typ string) (target, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 300 {
		return target{}, invalidTarget()
	}
	if typ == "" {
		host := stripBrackets(strings.SplitN(text, "/", 2)[0])
		switch _, ok := parseAddr(host); {
		case ok && strings.Contains(text, "/"):
			typ = TypeIPCIDR
		case ok:
			typ = typeIP
		default:
			typ = TypeDomain
		}
	}
	switch typ {
	case TypeDomain, TypeDomainSuffix:
		h := strings.ToLower(text)
		h = strings.TrimSuffix(h, ".")
		if typ == TypeDomainSuffix {
			h = strings.TrimPrefix(h, "*.")
			h = strings.TrimLeft(h, ".")
		}
		if !validHost(h) {
			return target{}, invalidTarget()
		}
		return target{host: h, qtype: typ, add: Addition{Type: typ, Value: h}}, nil
	case typeIP:
		a, ok := parseAddr(stripBrackets(text))
		if !ok {
			return target{}, invalidTarget()
		}
		p := netip.PrefixFrom(a, a.BitLen())
		return target{isIP: true, prefix: p, qtype: typ, add: Addition{Type: TypeIPCIDR, Value: p.String()}}, nil
	case TypeIPCIDR:
		// 462/526 的 ip_cidr 必须显式带 "/"(裸 IP 要用 ip 或自动识别),否则回 400 Invalid destination。
		if !strings.Contains(text, "/") {
			return target{}, invalidTarget()
		}
		p, ok := parseCIDR(stripBrackets(text))
		if !ok {
			return target{}, invalidTarget()
		}
		return target{isIP: true, prefix: p, qtype: typ, add: Addition{Type: TypeIPCIDR, Value: p.String()}}, nil
	}
	return target{}, &InputError{Msg: "type 只能是 domain、domain_suffix、ip 或 ip_cidr"}
}

// parseCIDR 认 "a.b.c.d/n" 和裸 IP(当作整台主机),取网络地址。
func parseCIDR(s string) (netip.Prefix, bool) {
	if i := strings.IndexByte(s, '/'); i >= 0 {
		host := stripBrackets(s[:i])
		if strings.Contains(host, "%") {
			return netip.Prefix{}, false
		}
		p, err := netip.ParsePrefix(host + s[i:])
		if err != nil {
			return netip.Prefix{}, false
		}
		if p.Addr().Is4In6() {
			return netip.Prefix{}, false
		}
		return p.Masked(), true
	}
	a, ok := parseAddr(s)
	if !ok {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}

// ---- 匹配 ----

var ruleSetTagRe = regexp.MustCompile(`^[A-Za-z0-9._!@-]+$`)

func validRuleSetTag(tag string) bool {
	return tag != "" && ruleSetTagRe.MatchString(tag) && !strings.Contains(tag, "..")
}

type matcher struct {
	t     target
	regex map[string]*regexp.Regexp // 编不出来的记 nil
}

func (m *matcher) hitRule(typ, content string) bool {
	if !m.t.isIP {
		h := m.t.host
		switch typ {
		case TypeDomain:
			return strings.EqualFold(strings.TrimSuffix(content, "."), h)
		case TypeDomainSuffix:
			v := strings.ToLower(content)
			if v == "" {
				return false
			}
			// 462/526:带前导点的后缀只算子域(裸域本身不算)。
			if strings.HasPrefix(v, ".") {
				return strings.HasSuffix(h, v)
			}
			return h == v || strings.HasSuffix(h, "."+v)
		case TypeDomainKeyword:
			return content != "" && strings.Contains(h, strings.ToLower(content))
		case rulelist.TypeDomainRegex:
			re, seen := m.regex[content]
			if !seen {
				if len(content) <= maxRegexLen {
					re, _ = regexp.Compile(content)
				}
				m.regex[content] = re
			}
			return re != nil && re.MatchString(h)
		}
		return false
	}
	if typ != TypeIPCIDR {
		return false
	}
	p, ok := parseCIDR(content)
	if !ok {
		return false
	}
	// 462/526 把查询目标规整成单个地址(ip_cidr 取掩码后的网络地址)再核对是否落在条目网段里。
	return p.Contains(m.t.prefix.Addr())
}

// parseOriginal 规整连接原本的目标(462 的 Jf):IP 走 netip 规范写法,域名小写去点;不合法返回 ok=false。
// 与 462 一致:IPv4 不接受方括号,[IPv6] 接受;以 . 或 * 开头或含空白/路径/端口等符号的不算合法 original。
func parseOriginal(raw string) (text string, isIP, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, false
	}
	if len(s) >= 2 && s[0] == '[' && s[len(s)-1] == ']' {
		inner := s[1 : len(s)-1]
		if strings.Contains(inner, ":") && !strings.Contains(inner, "%") {
			if a, err := netip.ParseAddr(inner); err == nil {
				return a.String(), true, true
			}
		}
		return "", false, false
	}
	if !strings.ContainsAny(s, " \t\r\n\v\f/\\[]") && !strings.Contains(s, "%") {
		if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
			return a.Unmap().String(), true, true
		}
	}
	if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "*") || strings.HasSuffix(s, "..") ||
		strings.ContainsAny(s, " \t\r\n\v\f%/:@#?\\[]") {
		return "", false, false
	}
	h := strings.ToLower(s)
	h = strings.TrimSuffix(h, ".")
	if !validHost(h) {
		return "", false, false
	}
	return h, false, true
}

// matchTargetWithOriginal 按 462/526 的 GET 处理:original 与查询目标匹配同一类型/范围时,命中核对用 original;
// 否则用规整后的 target(ip_cidr 用掩码后的网络地址)。addition 始终按 target 计算。
func matchTargetWithOriginal(t target, original string) target {
	orig, origIP, ok := parseOriginal(original)
	if !ok {
		return t
	}
	out := t
	if t.isIP {
		if !origIP {
			return out
		}
		a, err := netip.ParseAddr(orig)
		if err != nil {
			return out
		}
		switch t.qtype {
		case typeIP:
			if t.prefix.Addr() == a {
				out.prefix = netip.PrefixFrom(a, a.BitLen())
			}
		case TypeIPCIDR:
			if t.prefix.Contains(a) {
				out.prefix = netip.PrefixFrom(a, a.BitLen())
			}
		}
		return out
	}
	if origIP {
		return out
	}
	same := false
	switch t.qtype {
	case TypeDomain:
		same = orig == t.host
	case TypeDomainSuffix:
		same = orig == t.host || strings.HasSuffix(orig, "."+t.host)
	}
	if same {
		out.host = orig
	}
	return out
}

// ruleSetSource 是可选能力:按 tag 取规则集条目供实际核对(*policyentries.Service 满足它)。
type ruleSetSource interface {
	RuleSetEntries(ctx context.Context, tag, rawURL string) (*policyentries.RuleSetEntries, error)
}

type ruleSetShape struct{ domain, ip bool }
type shapeEntry struct {
	shape ruleSetShape
	ok    bool
}
type rawRuleSet struct {
	entries    []rulelist.Entry
	unverified bool
	err        error
}
type checkResult struct {
	hit bool
	err bool
}

type finder struct {
	ctx      context.Context
	out      *FirstLookup
	m        *matcher
	first    bool
	rs       ruleSetSource
	urlByTag map[string]string
	raw      map[string]rawRuleSet
	shapes   map[string]shapeEntry
	checked  map[string]checkResult
}

func isIPBucketTag(tag string) bool {
	return strings.HasPrefix(tag, "geoip-") || (strings.HasPrefix(tag, "list-") && strings.HasSuffix(tag, "-ip"))
}

// skipForDomain / skipForIP 对应 462 的 B_ / U_:域名侧跳过 geoip-* 与 *-ip,IP 侧跳过 geosite-*/dns-filter-*/域名那份 list-*。
func skipForDomain(tag string) bool {
	return strings.HasPrefix(tag, "geoip-") || strings.HasSuffix(tag, "-ip")
}

func skipForIP(tag string) bool {
	if strings.HasPrefix(tag, "geosite-") || strings.HasPrefix(tag, "dns-filter-") {
		return true
	}
	return strings.HasPrefix(tag, "list-") && !strings.HasSuffix(tag, "-ip")
}

func (f *finder) lookupURL(tag string) string {
	if u, ok := f.urlByTag[tag]; ok {
		return u
	}
	if strings.HasPrefix(tag, "list-") && strings.HasSuffix(tag, "-ip") {
		return f.urlByTag[strings.TrimSuffix(tag, "-ip")]
	}
	return ""
}

func (f *finder) loadRaw(tag string) rawRuleSet {
	key := "tag:" + tag
	url := ""
	if strings.HasPrefix(tag, "list-") {
		url = f.lookupURL(tag)
		if url == "" {
			return rawRuleSet{err: errors.New("找不到规则集链接")}
		}
		key = "url:" + url
	}
	if r, ok := f.raw[key]; ok {
		return r
	}
	if f.rs == nil {
		r := rawRuleSet{err: errors.New("没有规则集核对能力")}
		f.raw[key] = r
		return r
	}
	res, err := f.rs.RuleSetEntries(f.ctx, tag, url)
	if err != nil {
		r := rawRuleSet{err: err}
		if f.ctx.Err() == nil {
			f.raw[key] = r
		}
		return r
	}
	r := rawRuleSet{entries: res.Entries, unverified: res.Unverified}
	f.raw[key] = r
	return r
}

// shapeOf 判断 list-* 规则集链接编译出哪几份(域名 / IP),对应 462 的 rule-lists.json 元数据。
// 拿不到形状(没有元数据/读取失败)按未知处理,保持 tag 原样。
func (f *finder) shapeOf(tag string) (ruleSetShape, bool) {
	if c, ok := f.shapes[tag]; ok {
		return c.shape, c.ok
	}
	var sh ruleSetShape
	known := false
	if strings.HasPrefix(tag, "list-") {
		if url, has := f.urlByTag[tag]; has && url != "" {
			if r := f.loadRaw(tag); r.err == nil {
				known = true
				for _, e := range r.entries {
					switch e.Type {
					case TypeDomain, TypeDomainSuffix, TypeDomainKeyword, rulelist.TypeDomainRegex:
						sh.domain = true
					case TypeIPCIDR:
						sh.ip = true
					}
				}
			}
		}
	}
	f.shapes[tag] = shapeEntry{shape: sh, ok: known}
	return sh, known
}

func (f *finder) expandRulesetTag(tag string) []string {
	if !strings.HasPrefix(tag, "list-") {
		return []string{tag}
	}
	sh, ok := f.shapeOf(tag)
	if !ok {
		return []string{tag}
	}
	out := make([]string, 0, 2)
	if sh.domain {
		out = append(out, tag)
	}
	if sh.ip {
		out = append(out, tag+"-ip")
	}
	return out
}

func (f *finder) checkRuleSet(tag string, isIP bool) (bool, error) {
	if c, ok := f.checked[tag]; ok {
		if c.err {
			f.out.Incomplete = true
		}
		return c.hit, nil
	}
	fail := func() (bool, error) {
		f.checked[tag] = checkResult{err: true}
		f.out.Incomplete = true
		return false, nil
	}
	if !validRuleSetTag(tag) {
		return fail()
	}
	if isIP {
		if skipForIP(tag) {
			f.checked[tag] = checkResult{}
			return false, nil
		}
	} else if skipForDomain(tag) {
		f.checked[tag] = checkResult{}
		return false, nil
	}
	r := f.loadRaw(tag)
	if r.err != nil {
		if f.ctx.Err() != nil {
			return false, f.ctx.Err()
		}
		return fail()
	}
	hit := false
	for _, e := range r.entries {
		if f.m.hitRule(e.Type, e.Value) {
			hit = true
			break
		}
	}
	if !hit && r.unverified {
		return fail()
	}
	f.checked[tag] = checkResult{hit: hit}
	return hit, nil
}

func customRuleTag(r policyentries.CustomRule) string {
	switch r.Type {
	case "geosite", "geoip":
		return r.Type + "-" + r.Value
	case "ruleset":
		return r.Value
	case "ruleUrl":
		return policyentries.ListTagForURL(r.Value)
	}
	return ""
}

func customHandType(typ string) (string, bool) {
	switch typ {
	case "domain":
		return TypeDomain, true
	case "domainSuffix":
		return TypeDomainSuffix, true
	case "domainKeyword":
		return TypeDomainKeyword, true
	case "ipCidr":
		return TypeIPCIDR, true
	}
	return "", false
}

func findRuleURL(ruleUrls []string, tag string) string {
	for _, u := range ruleUrls {
		t := policyentries.ListTagForURL(u)
		if t == "" {
			continue
		}
		if t == tag || t+"-ip" == tag {
			return u
		}
	}
	return ""
}

// hit 追加一条命中;返回 true 表示本次查询该停下来了(命中 first 或达到条数上限)。
func (f *finder) hit(m Match) bool {
	if len(f.out.Matches) >= maxMatches {
		f.out.Incomplete = true
		return true
	}
	f.out.Matches = append(f.out.Matches, m)
	if f.first {
		f.out.First = &f.out.Matches[0]
		f.out.Matches = f.out.Matches[:1]
		return true
	}
	return false
}

// Find 查目标命中哪些站点集的规则。typ 为空按文本自动判断类型;first=1 只回第一个命中、不给 addition。
func (s *Service) Find(ctx context.Context, text, typ string, first bool) (*FirstLookup, error) {
	return s.FindWithOriginal(ctx, text, typ, "", first)
}

// FindWithOriginal 同 Find,并接收连接原本的目标 original(462/526:与查询目标同类且被其覆盖时用 original 核对命中)。
func (s *Service) FindWithOriginal(ctx context.Context, text, typ, original string, first bool) (*FirstLookup, error) {
	t, err := parseTarget(text, typ)
	if err != nil {
		return nil, err
	}
	rt, err := s.src.Routing(ctx)
	if err != nil {
		return nil, err
	}
	out := &FirstLookup{Lookup: Lookup{Policies: []Policy{}, Matches: []Match{}}}
	matchT := matchTargetWithOriginal(t, original)
	if !first {
		add := t.add
		out.Addition = &add
		// probeTarget 与 DF 的命中核对目标同一个口径:original 命中覆盖时用 original,否则用 target;
		// 非 /32(IPv6 /128)的 ip_cidr 没有单个可探测地址,为空。
		if matchT.isIP {
			if matchT.prefix.Bits() == matchT.prefix.Addr().BitLen() {
				out.ProbeTarget = matchT.prefix.Addr().String()
			}
		} else if matchT.host != "" {
			out.ProbeTarget = matchT.host
		}
	}
	m := &matcher{t: matchT, regex: map[string]*regexp.Regexp{}}
	f := &finder{
		ctx: ctx, out: out, m: m, first: first,
		urlByTag: map[string]string{}, raw: map[string]rawRuleSet{},
		shapes: map[string]shapeEntry{}, checked: map[string]checkResult{},
	}
	if rs, ok := s.src.(ruleSetSource); ok {
		f.rs = rs
	}
	for _, p := range rt.Policies {
		if p.Enabled {
			out.Policies = append(out.Policies, Policy{ID: p.ID, Name: p.Name})
		}
	}
	if rt.Fallback.Name != "" {
		out.Policies = append(out.Policies, Policy{ID: "", Name: rt.Fallback.Name})
	}
	addURL := func(raw string) {
		tag := policyentries.ListTagForURL(raw)
		if tag != "" {
			if _, has := f.urlByTag[tag]; !has {
				f.urlByTag[tag] = raw
			}
		}
	}
	for _, p := range rt.Policies {
		for _, u := range p.RuleUrls {
			addURL(u)
		}
	}
	for _, r := range rt.Custom.Rules {
		if r.Type == "ruleUrl" {
			addURL(r.Value)
		}
	}

	// 前置自定义分流(462/526:排在最前,按规则原顺序核对;规则集类不可删,手写字段可删)。
	if rt.Custom.Enabled && len(rt.Custom.Rules) > 0 {
		for _, r := range rt.Custom.Rules {
			tag := customRuleTag(r)
			matched := false
			if tag != "" {
				for _, tg := range f.expandRulesetTag(tag) {
					ok, err := f.checkRuleSet(tg, t.isIP)
					if err != nil {
						return nil, err
					}
					if ok {
						matched = true
					}
				}
			} else if typ, ok := customHandType(r.Type); ok {
				matched = m.hitRule(typ, r.Value)
			}
			if !matched {
				continue
			}
			if f.hit(Match{Source: "custom", Name: rt.Custom.Name, Type: r.Type, Value: r.Value, Outbound: r.Outbound, Removable: tag == ""}) {
				return out, nil
			}
		}
	}

	// 目标覆写(511 增量):命中的 source=override、可删;排在站点集自己的命中之前。
	if len(rt.TargetOverrides) > 0 {
		active := map[string]policyentries.Policy{}
		for _, p := range rt.Policies {
			if p.Enabled {
				active[p.ID] = p
			}
		}
		for _, ov := range rt.TargetOverrides {
			p, ok := active[ov.PolicyID]
			if !ok {
				continue
			}
			typ, val, ok := overrideHit(ov.Target, t)
			if !ok {
				continue
			}
			if f.hit(Match{Source: SourceOverride, Name: p.Name, PolicyID: p.ID, Type: typ, Value: val, Removable: true}) {
				return out, nil
			}
		}
	}

	// 站点集:先按规则集(按 rulesets 顺序实际核对),再按手写字段 domain → domain_suffix → domain_keyword → ip_cidr。
	for _, p := range rt.Policies {
		if !p.Enabled {
			continue
		}
		for _, tag := range p.Rulesets {
			for _, tg := range f.expandRulesetTag(tag) {
				if t.isIP != isIPBucketTag(tg) {
					continue
				}
				ok, err := f.checkRuleSet(tg, t.isIP)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				rawURL := findRuleURL(p.RuleUrls, tg)
				mtyp, mval := "ruleset", tg
				switch {
				case rawURL != "":
					mtyp, mval = "ruleUrl", rawURL
				case strings.HasPrefix(tg, "geosite-"):
					mtyp = "geosite"
				case strings.HasPrefix(tg, "geoip-"):
					mtyp = "geoip"
				}
				if f.hit(Match{Source: SourceRuleset, Name: p.Name, PolicyID: p.ID, Type: mtyp, Value: mval, Removable: false}) {
					return out, nil
				}
			}
		}
		type field struct {
			typ, key string
			vals     []string
		}
		var fields []field
		if t.isIP {
			fields = []field{{TypeIPCIDR, "ip_cidr", p.IPCidr}}
		} else {
			fields = []field{
				{TypeDomain, "domain", p.Domain},
				{TypeDomainSuffix, "domain_suffix", p.DomainSuffix},
				{TypeDomainKeyword, "domain_keyword", p.DomainKeyword},
			}
		}
		for _, fd := range fields {
			for _, val := range fd.vals {
				if !m.hitRule(fd.typ, val) {
					continue
				}
				if f.hit(Match{Source: SourcePolicy, Name: p.Name, PolicyID: p.ID, Type: fd.key, Value: val, Removable: true}) {
					return out, nil
				}
			}
		}
	}
	return out, nil
}

// overrideHit:目标覆写(精确域名 / 单个 IP)是否命中这次查询(511:域名比小写全等,IP 比单个地址;子域不算)。
func overrideHit(ov string, t target) (typ, value string, ok bool) {
	if a, isIP := parseAddr(stripBrackets(strings.TrimSpace(ov))); isIP {
		if !t.isIP || t.prefix.Bits() != a.BitLen() || t.prefix.Addr() != a {
			return "", "", false
		}
		return typeIP, a.String(), true
	}
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ov), "."))
	if t.isIP || d == "" || t.host != d {
		return "", "", false
	}
	return TypeDomain, d, true
}

// canonOverride 把覆写的 target 规整成可比较的样子:IP 走 parseAddr 规范化,域名小写去尾点。
func canonOverride(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	if a, ok := parseAddr(stripBrackets(s)); ok {
		return a.String()
	}
	return strings.ToLower(strings.TrimSuffix(s, "."))
}

// ---- 增删 ----

// Change 是增删的结果:Changed=false 表示档案里本来就是这个样子(没有写盘)。
type Change struct{ Changed bool }

var errUnchanged = errors.New("unchanged")

// fieldOf 返回站点集档案里存某类规则的键。
func fieldOf(typ string) (string, bool) {
	switch typ {
	case TypeDomain:
		return "domain", true
	case TypeDomainSuffix, "domainSuffix":
		return "domainSuffix", true
	case TypeDomainKeyword, "domainKeyword":
		return "domainKeyword", true
	case TypeIPCIDR, "ipCidr":
		return "ipCidr", true
	}
	return "", false
}

// canon 把一条已存的值规整成可比较的样子(与 parseTarget 的规整一致);认不出的原样比。
func canon(field, v string) string {
	v = strings.TrimSpace(v)
	switch field {
	case "domain":
		return strings.ToLower(strings.TrimSuffix(v, "."))
	case "domainSuffix":
		return strings.ToLower(strings.TrimLeft(strings.TrimPrefix(v, "*."), "."))
	case "domainKeyword":
		return strings.ToLower(v)
	case "ipCidr":
		if p, ok := parseCIDR(v); ok {
			return p.String()
		}
	}
	return v
}

// policyKey 是站点集在档案里的 id:写了 id 用 id,没写的按核心的规矩补成 policy-<序号>。
func policyKey(m map[string]any, index int) string {
	if id, _ := m["id"].(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return fmt.Sprintf("policy-%d", index)
}

func policyLabel(m map[string]any, index int) string {
	if n, _ := m["name"].(string); strings.TrimSpace(n) != "" {
		return strings.TrimSpace(n)
	}
	return fmt.Sprintf("策略-%d", index+1)
}

func findPolicy(list []any, id string) (map[string]any, int) {
	for i, e := range list {
		if m, ok := e.(map[string]any); ok && policyKey(m, i) == id {
			return m, i
		}
	}
	return nil, -1
}

func strList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, x...)
	}
	return out
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (s *Service) write(ctx context.Context, change func(list []any) error) (*Change, error) {
	_, err := s.store.UpdatePolicies(ctx, func(list []any) ([]any, error) {
		if err := change(list); err != nil {
			return nil, err
		}
		return list, nil
	})
	if errors.Is(err, errUnchanged) {
		return &Change{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &Change{Changed: true}, nil
}

// Add 把 text(按 typ 规整)作为手写规则加进 policyIDs 里每一个站点集。已经有了的跳过;全都已有时 Changed=false。
// 站点集不存在或已停用回 *InputError,什么都不写。
func (s *Service) Add(ctx context.Context, text, typ string, policyIDs []string) (*Change, error) {
	if typ == "" {
		return nil, &InputError{Msg: "Invalid destination or routing policy"}
	}
	t, err := parseTarget(text, typ)
	if err != nil {
		return nil, &InputError{Msg: "Invalid destination or routing policy"}
	}
	ids := dedupeIDs(policyIDs)
	if len(ids) == 0 {
		return nil, &InputError{Msg: "Invalid destination or routing policy"}
	}
	if len(ids) > maxPolicyIDs {
		return nil, &InputError{Msg: "Invalid destination or routing policy"}
	}
	field, _ := fieldOf(t.add.Type)
	want := canon(field, t.add.Value)
	return s.write(ctx, func(list []any) error {
		changed := false
		for _, id := range ids {
			m, i := findPolicy(list, id)
			if m == nil {
				return &InputError{Msg: "Routing policy is no longer enabled"}
			}
			if en, ok := m["enabled"].(bool); ok && !en {
				_ = i
				return &InputError{Msg: "Routing policy is no longer enabled"}
			}
			cur := strList(m[field])
			dup := false
			for _, v := range cur {
				if canon(field, v) == want {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			m[field] = toAny(append(cur, t.add.Value))
			changed = true
		}
		if !changed {
			return errUnchanged
		}
		return nil
	})
}

func dedupeIDs(in []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// RemoveRequest 是要删的那条命中(前端把整条 match 原样发来,这里只认这几个字段)。
type RemoveRequest struct {
	Source   string `json:"source"`
	PolicyID string `json:"policyId"`
	Type     string `json:"type"`
	Value    string `json:"value"`
}

// Remove 从站点集里删掉一条手写规则(连同它的备注)。规则集里的条目不能删(*InputError);站点集不存在回 *InputError;
// 站点集里已经没有这条规则时 Changed=false(删除是幂等的)。
func (s *Service) Remove(ctx context.Context, req RemoveRequest) (*Change, error) {
	// 511:value 为空先回 Invalid rule(空体/{}/null 都是这个);其余不可在此删除的情况回固定文案。
	if strings.TrimSpace(req.Value) == "" {
		return nil, &InputError{Msg: "Invalid rule"}
	}
	if req.Source == SourceOverride {
		return s.removeOverride(ctx, req)
	}
	if req.Source != SourcePolicy {
		return nil, &InputError{Msg: "This rule cannot be deleted here"}
	}
	field, ok := fieldOf(req.Type)
	if !ok || strings.TrimSpace(req.PolicyID) == "" {
		return nil, &InputError{Msg: "This rule cannot be deleted here"}
	}
	want := canon(field, req.Value)
	return s.write(ctx, func(list []any) error {
		m, _ := findPolicy(list, strings.TrimSpace(req.PolicyID))
		if m == nil {
			return &ConflictError{Msg: "The routing rule has changed"}
		}
		cur := strList(m[field])
		var keep []string
		var dropped []string
		for _, v := range cur {
			if canon(field, v) == want {
				dropped = append(dropped, v)
				continue
			}
			keep = append(keep, v)
		}
		if len(dropped) == 0 {
			return &ConflictError{Msg: "The routing rule has changed"}
		}
		m[field] = toAny(keep)
		// 备注的键是「类型:值」,一并清掉
		if notes, ok := m["notes"].(map[string]any); ok {
			for _, v := range dropped {
				delete(notes, field+":"+v)
			}
		}
		return nil
	})
}

// removeOverride 删一条目标覆写(511:DELETE 的 source=override;按 value 与 policyId 匹配,
// 找不到回 409 同一句 The routing rule has changed;已删掉时 Changed=false 不写盘)。
func (s *Service) removeOverride(ctx context.Context, req RemoveRequest) (*Change, error) {
	pid := strings.TrimSpace(req.PolicyID)
	want := canonOverride(req.Value)
	if pid == "" || want == "" {
		return nil, &InputError{Msg: "This rule cannot be deleted here"}
	}
	removed := false
	_, err := s.store.UpdateTargetOverrides(ctx, func(list []any) ([]any, error) {
		keep := make([]any, 0, len(list))
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && !removed {
				pidv, _ := m["policyId"].(string)
				tv, _ := m["target"].(string)
				if strings.TrimSpace(pidv) == pid && canonOverride(tv) == want {
					removed = true
					continue
				}
			}
			keep = append(keep, it)
		}
		if !removed {
			return nil, errUnchanged
		}
		return keep, nil
	})
	if errors.Is(err, errUnchanged) {
		return nil, &ConflictError{Msg: "The routing rule has changed"}
	}
	if err != nil {
		return nil, err
	}
	return &Change{Changed: true}, nil
}
