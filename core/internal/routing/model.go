package routing

import (
	"fmt"
	"github.com/timeflysoon/Open-Box/core/internal/jsx"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// 对应旧 Node 的 engine/routing-model.mjs 里「归一化 + 老档案迁移」那部分。

const (
	FallbackTag      = "其他"
	FallbackIcon     = "globe:earth-meridians"
	CustomPolicyName = "前置自定义分流"
	CustomPolicyIcon = "misc:pin"
	ruleListPrefix   = "list-"
)

var (
	cnRulesets       = []string{"geosite-cn", "geoip-cn"}
	regionRuleTypes  = []string{"geosite", "geoip", "domain", "domainSuffix", "ipcidr", "ipCidr"}
	regionRuleActs   = []string{"direct", "proxy"}
	customRuleTypes  = []string{"domainSuffix", "domain", "domainKeyword", "ipCidr", "geosite", "geoip", "ruleUrl", "ruleset", "port"}
	regionModeToID   = map[string]string{"CN": "cn", "HKMO": "hkmo", "OTHER": "other"}
	httpURLRe        = regexp.MustCompile(`(?i)^https?://`)
	portTokenRe      = regexp.MustCompile(`^(\d{1,5})(?:-(\d{1,5}))?$`)
	builtinRegionsJS = []any{
		map[string]any{"id": "cn", "name": "中国大陆", "catchAll": "proxy", "rules": []any{
			map[string]any{"type": "geosite", "value": "cn", "action": "direct"},
			map[string]any{"type": "geoip", "value": "cn", "action": "direct"}}},
		map[string]any{"id": "hkmo", "name": "香港澳门", "catchAll": "direct", "rules": []any{}},
		map[string]any{"id": "other", "name": "其他地区", "catchAll": "direct", "rules": []any{
			map[string]any{"type": "geosite", "value": "cn", "action": "proxy"},
			map[string]any{"type": "geoip", "value": "cn", "action": "proxy"}}},
	}
)

// ListTagForUrl 把规则集链接折算成规则集名:FNV-1a(按 UTF-16 码元)取 8 位十六进制。
// Node 端有同样的算法,两边必须一致,否则部署时下回来的规则集对不上号。
func ListTagForUrl(url string) string {
	s := jsTrim(url)
	if s == "" {
		return ""
	}
	h := uint32(0x811c9dc5)
	for _, u := range utf16.Encode([]rune(s)) {
		h ^= uint32(u)
		h *= 0x01000193
	}
	return fmt.Sprintf("%s%08x", ruleListPrefix, h)
}

// ParsePortSpec 解析「51820」「1000-2000」,多个用逗号/空白隔开。有一个写错整体返回 ok=false。
func ParsePortSpec(value string) (ports []int, ranges []string, ok bool) {
	tokens := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || isJSSpace(r) })
	if len(tokens) == 0 {
		return nil, nil, false
	}
	inRange := func(n int) bool { return n >= 1 && n <= 65535 }
	for _, tok := range tokens {
		m := portTokenRe.FindStringSubmatch(tok)
		if m == nil {
			return nil, nil, false
		}
		a, _ := strconv.Atoi(m[1])
		b := a
		if m[2] != "" {
			b, _ = strconv.Atoi(m[2])
		}
		if !inRange(a) || !inRange(b) || a > b {
			return nil, nil, false
		}
		if a == b {
			ports = append(ports, a)
		} else {
			ranges = append(ranges, fmt.Sprintf("%d:%d", a, b))
		}
	}
	return ports, ranges, true
}

// normalizePolicyPorts 整理站点集的端口条件:每一项都必须是合法的端口/端口段
// (格式与自定义分流的 port 行一致,复用 ParsePortSpec)、去重、保持输入顺序。
// 写错的项直接丢掉而不是整份拒绝:一条写错的端口不该让整个站点集失效。
// 全部不合法时返回 nil,JSON 里就不出现 ports 字段——老档案与配置指纹保持不变。
func normalizePolicyPorts(raw any) []string {
	list := strList(raw)
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		v := strings.TrimSpace(item)
		if v == "" || seen[v] {
			continue
		}
		if _, _, ok := ParsePortSpec(v); !ok {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Policy 是归一化后的站点集。字段顺序就是 JSON 输出顺序(指纹依赖它,不要调换)。
type Policy struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Icon          string   `json:"icon"`
	Default       string   `json:"default"`
	Enabled       bool     `json:"enabled"`
	RuleUrls      []string `json:"ruleUrls"`
	Rulesets      []string `json:"rulesets"`
	Domain        []string `json:"domain"`
	DomainSuffix  []string `json:"domainSuffix"`
	DomainKeyword []string `json:"domainKeyword"`
	IPCidr        []string `json:"ipCidr"`
	// Ports 是站点集的目标端口条件(对齐上游 v0.1.500 的 ports):51820 或 1000-2000。
	// 与域名 / IP 是「或」的关系——端口命中就走这个站点集。写错的项整理时丢掉
	// (与 ipCidr 同:原样写进配置会让内核启动失败)。没有端口时不输出该字段,老档案与指纹不变。
	Ports []string `json:"ports,omitempty"`
	// v0.1.514:目标分流解锁筛选(可选)。有值时该站点集的规则由后端改指 __uf: 派生组。
	UnlockFilter     []string `json:"unlockFilter,omitempty"`
	UnlockFilterMode string   `json:"unlockFilterMode,omitempty"`
	// 每条规则的备注(只给界面看,不进内核配置,也不算进指纹)
	Notes map[string]string `json:"notes"`
	// 随包规则库里已经没有、被去掉的规则集;没有就不带这个字段
	MissingRulesets []string `json:"missingRulesets,omitempty"`
}

var unlockPlatforms = map[string]bool{
	"tiktok": true, "primevideo": true, "disneyplus": true, "netflix:full": true, "netflix:originals": true,
	"max": true, "4gtv": true, "chatgpt": true, "claude": true, "gemini": true, "copilot": true, "grok": true, "dola": true,
}

// normalizeUnlockFilter 对应上游 engine.NormalizeUnlockFilter:只保留已知平台 ID、去重保序。
func normalizeUnlockFilter(raw any) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range strList(raw) {
		v = strings.ToLower(strings.TrimSpace(v))
		if !unlockPlatforms[v] || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// normalizeUnlockFilterMode 对应上游 engine.NormalizeUnlockFilterMode:仅 and / or,缺省按 and。
func normalizeUnlockFilterMode(raw any) string {
	if s, ok := raw.(string); ok && strings.EqualFold(strings.TrimSpace(s), "or") {
		return "or"
	}
	return "and"
}

func (p Policy) hasCondition() bool {
	return len(p.Rulesets) > 0 || len(p.Domain) > 0 || len(p.DomainSuffix) > 0 ||
		len(p.DomainKeyword) > 0 || len(p.IPCidr) > 0 || len(p.Ports) > 0
}

func normalizePolicy(raw any, index int) Policy {
	ruleUrls := []string{}
	for _, u := range strList(get(raw, "ruleUrls")) {
		if httpURLRe.MatchString(u) {
			ruleUrls = append(ruleUrls, u)
		}
	}
	rulesets := strList(get(raw, "rulesets"))
	for _, u := range ruleUrls {
		rulesets = append(rulesets, ListTagForUrl(u))
	}
	all := dedupe(rulesets)
	missing := []string{}
	available := []string{}
	for _, t := range all {
		if geoRulesetAvailable(t) {
			available = append(available, t)
		} else {
			missing = append(missing, t)
		}
	}
	if len(missing) == 0 {
		available = all
	}
	p := Policy{
		Enabled:         notFalse(get(raw, "enabled")),
		RuleUrls:        ruleUrls,
		Rulesets:        available,
		Notes:           normalizeNotes(get(raw, "notes")),
		MissingRulesets: nilIfEmpty(missing),
		Domain:          strList(get(raw, "domain")),
		DomainSuffix:    strList(get(raw, "domainSuffix")),
		DomainKeyword:   strList(get(raw, "domainKeyword")),
		IPCidr:          strList(get(raw, "ipCidr")),
		Ports:           normalizePolicyPorts(get(raw, "ports")),
		UnlockFilter:    normalizeUnlockFilter(get(raw, "unlockFilter")),
	}
	if len(p.UnlockFilter) > 0 {
		p.UnlockFilterMode = normalizeUnlockFilterMode(get(raw, "unlockFilterMode"))
	}
	var ok bool
	if p.ID, ok = nonEmpty(get(raw, "id")); !ok {
		p.ID = idx("policy-%d", index)
	}
	if p.Name, ok = nonEmpty(get(raw, "name")); !ok {
		p.Name = idx("策略-%d", index+1)
	}
	p.Icon, _ = nonEmpty(get(raw, "icon"))
	p.Default, _ = nonEmpty(get(raw, "default"))
	return p
}

// CustomRule / CustomPolicy:前置自定义分流(固定置顶的那一条)。
type CustomRule struct {
	Type     string `json:"type"`
	Value    string `json:"value"`
	Outbound string `json:"outbound"`
	Note     string `json:"note,omitempty"` // 备注,只给界面看
}

type CustomPolicy struct {
	Name      string       `json:"name"`
	Icon      string       `json:"icon"`
	IconScale float64      `json:"iconScale"`
	Enabled   bool         `json:"enabled"`
	Rules     []CustomRule `json:"rules"`
	// 引用的 geosite / geoip 已经不在随包规则库里、被去掉的行(原样记下,部署时提示)
	MissingRulesets []string `json:"missingRulesets,omitempty"`
}

func normalizeCustomRule(raw any) (CustomRule, bool) {
	m, ok := asObject(raw)
	if !ok {
		return CustomRule{}, false
	}
	typ, isStr := m["type"].(string)
	if !isStr || !inList(typ, customRuleTypes) {
		return CustomRule{}, false
	}
	value, ok1 := nonEmpty(m["value"])
	outbound, ok2 := nonEmpty(m["outbound"])
	if !ok1 || !ok2 {
		return CustomRule{}, false
	}
	if typ == "ruleUrl" && !httpURLRe.MatchString(value) {
		return CustomRule{}, false
	}
	if typ == "port" {
		if _, _, ok := ParsePortSpec(value); !ok {
			return CustomRule{}, false
		}
	}
	// 网段写错的 ipCidr 行整理时丢掉(与 ruleUrl / port 同):原样写进配置会让 sing-box 启动失败。
	if typ == "ipCidr" && !validIPCidr(value) {
		return CustomRule{}, false
	}
	note := ""
	if n, ok := nonEmpty(m["note"]); ok {
		note = sliceUTF16(n, noteMax)
	}
	return CustomRule{Type: typ, Value: value, Outbound: outbound, Note: note}, true
}

// validIPCidr 与 sing-box 对 ip_cidr 的取法一致:带 "/" 按网段(netip.ParsePrefix),否则按单个地址(netip.ParseAddr)。
// 前导零(01.2.3.4、/024)、地址带区域(%eth0)都不认;入参已去掉首尾空白。
func validIPCidr(v string) bool {
	if strings.Contains(v, "/") {
		_, err := netip.ParsePrefix(v)
		return err == nil
	}
	a, err := netip.ParseAddr(v)
	return err == nil && a.Zone() == ""
}

func normalizeCustomPolicy(raw any) CustomPolicy {
	c := CustomPolicy{Enabled: notFalse(get(raw, "enabled")), Rules: []CustomRule{}}
	var ok bool
	if c.Name, ok = nonEmpty(get(raw, "name")); !ok {
		c.Name = CustomPolicyName
	}
	if c.Icon, ok = nonEmpty(get(raw, "icon")); !ok {
		c.Icon = CustomPolicyIcon
	}
	c.IconScale = customIconScale(get(raw, "iconScale"))
	if rules, ok := asArray(get(raw, "rules")); ok {
		for _, r := range rules {
			if cr, ok := normalizeCustomRule(r); ok {
				c.Rules = append(c.Rules, cr)
			}
		}
	}
	missing := []string{}
	for _, r := range c.Rules {
		if tag := customRuleTag(r); tag != "" && !geoRulesetAvailable(tag) {
			missing = append(missing, tag)
		}
	}
	if len(missing) > 0 {
		kept := []CustomRule{}
		for _, r := range c.Rules {
			if geoRulesetAvailable(customRuleTag(r)) {
				kept = append(kept, r)
			}
		}
		c.Rules, c.MissingRulesets = kept, missing
	}
	return c
}

// ---- 改版前的地区层(只用于迁移) ----

type regionRule struct{ typ, value, action string }
type region struct {
	id, name string
	matchID  string // 原始 id 有效时等于 id,缺失 / 非字符串 / 空为 ""(官方按它匹配 regionId)
	rules    []regionRule
	catchAll string
}

func regionRuleTag(r regionRule) string {
	if r.typ == "geosite" || r.typ == "geoip" {
		return r.typ + "-" + r.value
	}
	return ""
}

func normalizeRegionRule(raw any) (regionRule, bool) {
	m, ok := asObject(raw)
	if !ok {
		return regionRule{}, false
	}
	typ, isStr := m["type"].(string)
	if !isStr || !inList(typ, regionRuleTypes) {
		return regionRule{}, false
	}
	value, ok := nonEmpty(m["value"])
	if !ok {
		return regionRule{}, false
	}
	action := "direct"
	if a, ok := m["action"].(string); ok && inList(a, regionRuleActs) {
		action = a
	}
	return regionRule{typ, value, action}, true
}

func targetOf(v any) (string, bool) {
	s, ok := v.(string)
	if ok && inList(s, regionRuleActs) {
		return s, true
	}
	return "", false
}

func migrateRegionRules(raw any) []regionRule {
	target, ok := targetOf(get(raw, "target"))
	if !ok {
		target = "direct"
	}
	out := []regionRule{}
	for _, tag := range strList(get(raw, "rulesets")) {
		typ := "geosite"
		if strings.HasPrefix(tag, "geoip-") {
			typ = "geoip"
		}
		value := tag
		if strings.HasPrefix(tag, typ+"-") {
			value = tag[len(typ)+1:]
		}
		out = append(out, regionRule{typ, value, target})
	}
	return out
}

func normalizeRegion(raw any, index int) region {
	r := region{}
	var ok bool
	if r.id, ok = nonEmpty(get(raw, "id")); !ok {
		r.id = idx("region-%d", index)
	} else {
		r.matchID = r.id
	}
	if r.name, ok = nonEmpty(get(raw, "name")); !ok {
		r.name = idx("地区-%d", index+1)
	}
	if rules, isArr := asArray(get(raw, "rules")); isArr {
		r.rules = []regionRule{}
		for _, x := range rules {
			if rr, ok := normalizeRegionRule(x); ok {
				r.rules = append(r.rules, rr)
			}
		}
	} else {
		r.rules = migrateRegionRules(raw)
	}
	// 官方 v0.1.354:合法值照用;写了但不合法(JS 真值)按 direct;没写 / 假值才看下一个,都没有就 proxy。
	r.catchAll = "proxy"
	for _, key := range []string{"catchAll", "fallback"} {
		v := get(raw, key)
		if c, ok := targetOf(v); ok {
			r.catchAll = c
			break
		}
		if jsx.Truthy(v) {
			r.catchAll = "direct"
			break
		}
	}
	return r
}

// migrateLegacy:老档案(categories/directRulesets/fallback)→ 站点集。只在没有 policies 时走。
func migrateLegacy(raw map[string]any) []Policy {
	policies := []Policy{}
	if cats, ok := asArray(raw["categories"]); ok {
		for _, cat := range cats {
			rs, ok := nonEmpty(get(cat, "ruleset"))
			if !ok {
				continue
			}
			def := ""
			if t, ok := nonEmpty(get(cat, "target")); ok {
				def = t
			}
			// 官方 v0.1.354 的 id 用 trim 过的值(基线 v0.1.318 用未 trim 的原值)
			policies = append(policies, normalizePolicy(map[string]any{
				"id": "legacy-" + rs, "name": rs, "default": def, "rulesets": []any{rs},
			}, len(policies)))
		}
	}
	extra := []string{}
	for _, t := range strList(raw["directRulesets"]) {
		if !inList(t, cnRulesets) {
			extra = append(extra, t)
		}
	}
	if len(extra) > 0 {
		policies = append(policies, normalizePolicy(map[string]any{
			"id": "legacy-direct", "name": "始终直连", "default": "direct", "rulesets": toAny(extra),
		}, len(policies)))
	}
	return policies
}

// migrateRegion:地区层退役,选中的那条地区拆成一到两个站点集;兜底变成兜底站点集的默认选中项。
func migrateRegion(raw map[string]any) ([]Policy, string) {
	regionsArr, _ := asArray(raw["regions"])
	_, hasID := nonEmpty(raw["regionId"])
	_, hasMode := nonEmpty(raw["regionMode"])
	if len(regionsArr) == 0 && !hasID && !hasMode {
		return []Policy{}, ""
	}
	src := regionsArr
	if len(src) == 0 {
		src = builtinRegionsJS
	}
	regions := make([]region, len(src))
	for i, r := range src {
		regions[i] = normalizeRegion(r, i)
	}
	wanted := ""
	if id, ok := nonEmpty(raw["regionId"]); ok {
		wanted = id
	} else if _, ok := nonEmpty(raw["regionMode"]); ok {
		if mode, isStr := raw["regionMode"].(string); isStr {
			wanted = regionModeToID[mode]
		}
	}
	chosen := regions[0]
	for _, r := range regions {
		if r.matchID == wanted {
			chosen = r
			break
		}
	}
	policies := []Policy{}
	for _, action := range []string{"direct", "proxy"} {
		var rules []regionRule
		for _, r := range chosen.rules {
			if r.action == action {
				rules = append(rules, r)
			}
		}
		if len(rules) == 0 {
			continue
		}
		var tags, domain, suffix, cidr []string
		for _, r := range rules {
			switch r.typ {
			case "geosite", "geoip":
				tags = append(tags, regionRuleTag(r))
			case "domain":
				domain = append(domain, r.value)
			case "domainSuffix":
				suffix = append(suffix, r.value)
			case "ipcidr", "ipCidr":
				cidr = append(cidr, r.value)
			}
		}
		label := "代理"
		if action == "direct" {
			label = "直连"
		}
		policies = append(policies, normalizePolicy(map[string]any{
			"id": "region-" + chosen.id + "-" + action, "name": chosen.name + "·" + label,
			"icon": FallbackIcon, "default": action,
			"rulesets": toAny(tags), "domain": toAny(domain), "domainSuffix": toAny(suffix), "ipCidr": toAny(cidr),
		}, len(policies)))
	}
	fb := "direct"
	if chosen.catchAll == "proxy" {
		fb = "proxy"
	}
	return policies, fb
}

// Routing 是 normalizeRouting 的结果。字段顺序就是 JSON 输出顺序。
type Routing struct {
	Custom         CustomPolicy `json:"custom"`
	Policies       []Policy     `json:"policies"`
	ActivePolicies []Policy     `json:"activePolicies"`
	Fallback       Fallback     `json:"fallback"`
	// TargetOverrides 是 511 的目标覆写(routing.targetOverrides):把某个目标(域名 / IP)钉到某个站点集,
	// 在路由 / DNS 规则里排在所有站点集自己的规则之前。按列表原顺序。
	TargetOverrides []TargetOverride `json:"targetOverrides,omitempty"`
	// 随包规则库里已经没有的规则集,按「谁引用的」列出来(停用的不算);没有就不带这个字段
	MissingRulesets []MissingRuleset `json:"missingRulesets,omitempty"`
}

type MissingRuleset struct {
	Tag   string `json:"tag"`
	Owner string `json:"owner"`
}

type Fallback struct {
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	Default string `json:"default"`
}

// TargetOverride 是 511 的目标覆写(routing.targetOverrides)一项:Target 是域名(小写、去尾点)或 IP(netip 规范写法)。
type TargetOverride struct {
	Target   string `json:"target"`
	PolicyID string `json:"policyId"`
}

// IPAddr 报告 Target 是不是 IP 字面量;是的话返回规范化地址。
func (t TargetOverride) IPAddr() (netip.Addr, bool) {
	a, err := netip.ParseAddr(t.Target)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a, true
}

// normalizeTargetOverrides 整理 routing.targetOverrides:保留合法项(域名 / IP)、按 511 的写法规范化。
// 不是数组、项不是对象、target 不合法、policyId 不是字符串的都丢掉(normalize 不报错;校验在面板侧)。
func normalizeTargetOverrides(raw any) []TargetOverride {
	arr, ok := asArray(raw)
	if !ok {
		return nil
	}
	out := []TargetOverride{}
	for _, it := range arr {
		m, ok := asObject(it)
		if !ok {
			continue
		}
		t, ok := nonEmpty(m["target"])
		if !ok {
			continue
		}
		pid, ok := m["policyId"].(string)
		if !ok {
			continue
		}
		t = strings.TrimSpace(t)
		if a, err := netip.ParseAddr(t); err == nil && a.Zone() == "" {
			t = a.String()
		} else {
			t = strings.TrimSuffix(strings.ToLower(t), ".")
			if t == "" || !domainLikeTarget(t) {
				continue
			}
		}
		out = append(out, TargetOverride{Target: t, PolicyID: pid})
	}
	return out
}

// domainLikeTarget 是域名式目标的粗校验(和面板侧 511 的 targetOverrides 校验同一口径):
// 标签只含字母数字和连字符、不以连字符开头结尾。
func domainLikeTarget(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// activePolicyByID 在已启用的站点集里按 id 找(目标覆写用)。找不到返回 ok=false。
func activePolicyByID(list []Policy, id string) (Policy, int, bool) {
	if id == "" {
		return Policy{}, -1, false
	}
	for i, p := range list {
		if p.ID == id {
			return p, i, true
		}
	}
	return Policy{}, -1, false
}

// ValidatePolicyIPCIDR 校验站点集手写的 ipCidr 每一项(511:无效时报 `无效的目标 IP 网段: <值>`,在生成配置时冒出来)。
func ValidatePolicyIPCIDR(routing any) error {
	conf := normalizeRouting(routing)
	for _, p := range conf.Policies {
		for _, c := range p.IPCidr {
			v := strings.TrimSpace(c)
			if !validIPCidr(v) {
				return fmt.Errorf("无效的目标 IP 网段: %s", c)
			}
		}
	}
	return nil
}

func normalizeRouting(routing any) Routing {
	migrated, _, _ := migrateStoredRoutingObj(routing)
	raw, _ := asObject(migrated) // 数组等读出来都是 undefined,当空对象

	fallbackName, ok := nonEmpty(raw["fallbackName"])
	if !ok {
		fallbackName = FallbackTag
	}
	fallbackIcon, ok := nonEmpty(raw["fallbackIcon"])
	if !ok {
		fallbackIcon = FallbackIcon
	}

	normalized := []Policy{}
	if pols, ok := asArray(raw["policies"]); ok {
		for i, p := range pols {
			normalized = append(normalized, normalizePolicy(p, i))
		}
	}
	policies := []Policy{}
	for _, p := range normalized {
		if p.hasCondition() && p.Name != FallbackTag && p.Name != fallbackName {
			policies = append(policies, p)
		}
	}
	active := []Policy{}
	for _, p := range policies {
		if p.Enabled {
			active = append(active, p)
		}
	}

	// 没写就空着:config 里 effectiveOutbound 会取成员表的第一项
	fbDefault, _ := nonEmpty(raw["fallbackDefault"])

	custom := normalizeCustomPolicy(raw["custom"])
	var missing []MissingRuleset
	if custom.Enabled {
		for _, t := range custom.MissingRulesets {
			missing = append(missing, MissingRuleset{t, custom.Name})
		}
	}
	for _, p := range normalized {
		if p.Enabled {
			for _, t := range p.MissingRulesets {
				missing = append(missing, MissingRuleset{t, p.Name})
			}
		}
	}
	return Routing{
		Custom:          custom,
		Policies:        policies,
		ActivePolicies:  active,
		Fallback:        Fallback{Name: fallbackName, Icon: fallbackIcon, Default: fbDefault},
		TargetOverrides: normalizeTargetOverrides(raw["targetOverrides"]),
		MissingRulesets: missing,
	}
}
