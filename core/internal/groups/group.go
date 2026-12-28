package groups

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// 对应旧 Node 的 engine/user-groups.mjs 里「分组归一化」的部分。

const (
	DefaultInterval  = "300s"
	DefaultTolerance = 100.0
	// 负载均衡:检测间隔缺省 / 非法时的回落值,和最多能放的节点数
	DefaultLoadBalanceInterval = "300s"
	LoadBalanceMaxNodes        = 64
	DefaultIdleTimeout         = "12h"
	DefaultTestURL             = "http://www.gstatic.com/generate_204"
	FailoverPrefix             = "__fo:"
	FailoverRejectTag          = FailoverPrefix + "reject"
	iconScaleLimit             = 20
	failoverMaxLanes           = 3
	builtinDirectID            = "builtin-direct"
	builtinBlockID             = "builtin-block"
)

var (
	groupTypes = []string{"urltest", "selector", "failover", "loadbalance"}
	groupModes = []string{"static", "dynamic"}

	failoverIntervalMs = [2]float64{5000, 24 * 3600000}
	iconPrefixRe       = regexp.MustCompile(`(?i)^(globe|brand|misc):`)
	countryCodeRe      = regexp.MustCompile(`^[A-Za-z]{2}$`)
)

func inList(s string, list []string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Lane 是故障转移的一个页签。
type Lane struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Icon    string   `json:"icon"`
	Members []string `json:"members"`
	// 多节点页签在页签内怎么挑节点:true = 手动选择(内部 selector);不写 / false = 自动优选(内部 urltest)
	Manual bool `json:"manual,omitempty"`
	// 动态页签(对齐上游 526):mode 只存 "dynamic"(静态为缺省,不写);关键词 / 排除词 / 订阅范围
	// 只在非空时输出,keywordMode / excludeKeywordMode 只存 "and"(or 跟随缺省,不写)
	Mode               string   `json:"mode,omitempty"`
	KeywordMode        string   `json:"keywordMode,omitempty"`
	Keywords           []string `json:"keywords,omitempty"`
	ExcludeKeywordMode string   `json:"excludeKeywordMode,omitempty"`
	ExcludeKeywords    []string `json:"excludeKeywords,omitempty"`
	SubscriptionIDs    []string `json:"subscriptionIds,omitempty"`
	SubscriptionID     string   `json:"subscriptionId,omitempty"`
}

// FailoverSettings 是故障转移的检测参数。
type FailoverSettings struct {
	TimeoutMs        int64 `json:"timeoutMs"`
	FailureThreshold int64 `json:"failureThreshold"`
	RestorePrimary   bool  `json:"restorePrimary"`
	RecoveryHoldMs   int64 `json:"recoveryHoldMs"`
}

// Group 是归一化后的节点组。JSON 输出的键顺序和旧实现一致(见 MarshalJSON)。
type Group struct {
	ID          string
	Name        string
	Type        string
	Mode        string
	Enabled     bool
	Icon        string
	IconScale   int
	KeywordMode string // or / and(官方 v0.1.354:只有恰好是 "and" 才是 and)
	Keywords    []string
	// 排除关键词(对齐上游 v0.1.472):只对动态组生效,命中的节点移出组;
	// 非空时才序列化 excludeKeywords / excludeKeywordMode
	ExcludeKeywordMode string // or / and
	ExcludeKeywords    []string
	// 订阅范围(对齐上游 v0.1.476):只对动态组生效,只在这些订阅(或 ChainProxyScope = 链式代理)的节点里按关键词匹配;
	// 空 = 不限范围(链式代理的节点仍不进动态组)。非空时才序列化 subscriptionIds
	SubscriptionIDs []string
	Members         []string
	Kind            string // direct / block / 空

	// 只有对应类型才有的字段;extras 记录它们来自哪种类型(内置出站会改写 Type,但这些字段原样保留)
	extras  string // "" / urltest / failover / loadbalance
	TestURL string
	// 可接受状态码(内核 tcp19):空 = 用档案里的全局设置
	ExpectedStatus string
	// 带宽择优(urltest / loadbalance / failover 才有):true = 自动选择时把实测带宽和延迟一起算;selector 没有这项
	Bandwidth   bool
	Interval    string
	Tolerance   float64
	IdleTimeout string
	Lanes       []Lane
	Failover    *FailoverSettings

	// 内置出站的默认值是一份固定对象:没有 iconScale,键顺序也不同
	pristineBuiltin bool
}

func (g *Group) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	put := func(k string, v any) {
		if !first {
			b.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		var vb bytes.Buffer
		enc := json.NewEncoder(&vb)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(v)
		b.Write(bytes.TrimRight(vb.Bytes(), "\n"))
	}
	if g.pristineBuiltin {
		put("id", g.ID)
		put("kind", g.Kind)
		put("name", g.Name)
		put("type", g.Type)
		put("mode", g.Mode)
		put("icon", g.Icon)
		put("keywords", g.Keywords)
		put("members", g.Members)
		put("enabled", g.Enabled)
		b.WriteByte('}')
		return b.Bytes(), nil
	}
	put("id", g.ID)
	put("name", g.Name)
	put("type", g.Type)
	put("mode", g.Mode)
	put("enabled", g.Enabled)
	put("icon", g.Icon)
	put("iconScale", g.IconScale)
	put("keywordMode", g.KeywordMode)
	put("keywords", g.Keywords)
	if len(g.ExcludeKeywords) > 0 {
		put("excludeKeywords", g.ExcludeKeywords)
		put("excludeKeywordMode", g.ExcludeKeywordMode)
	}
	if len(g.SubscriptionIDs) > 0 {
		put("subscriptionIds", g.SubscriptionIDs)
	}
	put("members", g.Members)
	// 只在开着时才写:关着的组和旧档案的序列化结果保持一致
	putBandwidth := func() {
		if g.Bandwidth {
			put("bandwidth", true)
		}
	}
	switch g.extras {
	case "urltest":
		put("testUrl", g.TestURL)
		put("expectedStatus", g.ExpectedStatus)
		put("interval", g.Interval)
		put("tolerance", g.Tolerance)
		put("idleTimeout", g.IdleTimeout)
		putBandwidth()
	case "loadbalance":
		put("testUrl", g.TestURL)
		put("expectedStatus", g.ExpectedStatus)
		put("interval", g.Interval)
		putBandwidth()
	case "failover":
		put("lanes", g.Lanes)
		put("testUrl", g.TestURL)
		put("expectedStatus", g.ExpectedStatus)
		put("interval", g.Interval)
		put("tolerance", g.Tolerance)
		put("failover", g.Failover)
		putBandwidth()
	}
	if g.Kind != "" {
		put("kind", g.Kind)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func builtinDefault(kind string) *Group {
	g := &Group{Kind: kind, Type: "selector", Mode: "static", Keywords: []string{}, Members: []string{}, Enabled: true, pristineBuiltin: true}
	if kind == "direct" {
		g.ID, g.Name, g.Icon = builtinDirectID, "直连", "misc:dart"
	} else {
		g.ID, g.Name, g.Icon = builtinBlockID, "拒绝", "misc:cross"
	}
	return g
}

func normalizeIcon(raw any) string {
	v, ok := jsx.NonEmpty(raw)
	if !ok {
		return ""
	}
	if iconPrefixRe.MatchString(v) {
		return lower(v)
	}
	if countryCodeRe.MatchString(v) {
		return upper(v)
	}
	return v
}

func normalizeIconScale(v any) int {
	// 官方 v0.1.354:数组不转数字,当缺省;取整是 floor(x+0.5)(0.49999999999999994 得 1)
	if _, isArr := v.([]any); isArr {
		return 0
	}
	n := jsx.ToNumber(v)
	if !jsx.IsFinite(n) {
		return 0
	}
	r := math.Floor(n + 0.5)
	return int(math.Max(-iconScaleLimit, math.Min(iconScaleLimit, r)))
}

// inRange:数字落在 [lo, hi] 内取整,否则回落。
func inRange(v any, lo, hi float64, fallback int64) int64 {
	// 官方 v0.1.354 不做 JS 的数组转数字(Number([5]) === 5、Number([]) === 0):数组一律当缺省。
	if _, isArr := v.([]any); isArr {
		return fallback
	}
	n := jsx.ToNumber(v)
	if jsx.IsFinite(n) && n >= lo && n <= hi {
		return int64(math.Floor(n))
	}
	return fallback
}

func strList(v any) []string {
	out := []string{}
	if a, ok := v.([]any); ok {
		for _, e := range a {
			if s, ok := jsx.NonEmpty(e); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// scopeIDs 读订阅范围:subscriptionIds 数组;老记录只有一个 subscriptionId 字符串,折进来。去空去重,顺序保留。
func scopeIDs(raw any) []string {
	ids := strList(jsx.Get(raw, "subscriptionIds"))
	if len(ids) == 0 {
		if one, ok := jsx.NonEmpty(jsx.Get(raw, "subscriptionId")); ok {
			ids = []string{one}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func normalizeLanes(raw any) []Lane {
	arr, _ := raw.([]any)
	if len(arr) > failoverMaxLanes {
		arr = arr[:failoverMaxLanes]
	}
	seen := map[string]bool{}
	out := make([]Lane, 0, len(arr))
	for i, lane := range arr {
		id, ok := jsx.NonEmpty(jsx.Get(lane, "id"))
		if !ok {
			id = idx("lane-%d", i+1)
		}
		for seen[id] {
			id += "~"
		}
		seen[id] = true
		members := []string{}
		if ms, ok := jsx.Get(lane, "members").([]any); ok {
			for _, m := range ms {
				if s, ok := jsx.NonEmpty(m); ok && !inList(s, members) {
					members = append(members, s)
				}
			}
		}
		name, _ := jsx.NonEmpty(jsx.Get(lane, "name"))
		icon, _ := jsx.NonEmpty(jsx.Get(lane, "icon"))
		l := Lane{ID: id, Name: name, Icon: icon, Members: members, Manual: jsx.Get(lane, "manual") == true}
		if mode, ok := jsx.NonEmpty(jsx.Get(lane, "mode")); ok && mode == "dynamic" {
			l.Mode = "dynamic"
		}
		if km, ok := jsx.NonEmpty(jsx.Get(lane, "keywordMode")); ok && km == "and" {
			l.KeywordMode = "and"
		}
		if kws := strList(jsx.Get(lane, "keywords")); len(kws) > 0 {
			l.Keywords = kws
		}
		if ekm, ok := jsx.NonEmpty(jsx.Get(lane, "excludeKeywordMode")); ok && ekm == "and" {
			l.ExcludeKeywordMode = "and"
		}
		if ekws := strList(jsx.Get(lane, "excludeKeywords")); len(ekws) > 0 {
			l.ExcludeKeywords = ekws
		}
		if lm, ok := lane.(map[string]any); ok {
			if rawIDs, has := lm["subscriptionIds"]; has {
				if _, isArr := rawIDs.([]any); isArr {
					if ids := uniqueStrings(strList(rawIDs)); len(ids) > 0 {
						l.SubscriptionIDs = ids
					}
				}
			} else if sid, ok := jsx.NonEmpty(lm["subscriptionId"]); ok {
				l.SubscriptionID = sid
			}
		}
		out = append(out, l)
	}
	return out
}

// uniqueStrings:按原顺序去重。
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func normalizeGroup(raw any, index int) *Group {
	g := &Group{}
	if t, ok := jsx.Get(raw, "type").(string); ok && inList(t, groupTypes) {
		g.Type = t
	} else {
		g.Type = "selector"
	}
	switch {
	case g.Type == "failover":
		g.Mode = "static"
	case func() bool { m, ok := jsx.Get(raw, "mode").(string); return ok && inList(m, groupModes) }():
		g.Mode = jsx.Get(raw, "mode").(string)
	case jsx.Get(raw, "allNodes") == true:
		g.Mode = "dynamic"
	default:
		g.Mode = "static"
	}
	var ok bool
	if g.ID, ok = jsx.NonEmpty(jsx.Get(raw, "id")); !ok {
		g.ID = idx("group-%d", index)
	}
	if g.Name, ok = jsx.NonEmpty(jsx.Get(raw, "name")); !ok {
		g.Name = idx("分组-%d", index+1)
	}
	en, isBool := jsx.Get(raw, "enabled").(bool)
	g.Enabled = !(isBool && !en)
	g.Icon = normalizeIcon(jsx.Get(raw, "icon"))
	g.IconScale = normalizeIconScale(jsx.Get(raw, "iconScale"))
	g.KeywordMode = "or"
	if km, isStr := jsx.Get(raw, "keywordMode").(string); isStr && km == "and" {
		g.KeywordMode = "and"
	}
	g.Keywords = strList(jsx.Get(raw, "keywords"))
	g.ExcludeKeywords = strList(jsx.Get(raw, "excludeKeywords"))
	g.ExcludeKeywordMode = "or"
	if km, isStr := jsx.Get(raw, "excludeKeywordMode").(string); isStr && km == "and" {
		g.ExcludeKeywordMode = "and"
	}
	g.Members = strList(jsx.Get(raw, "members"))
	if g.Mode == "dynamic" {
		g.SubscriptionIDs = scopeIDs(raw)
	}

	switch g.Type {
	case "urltest":
		g.extras = "urltest"
		g.TestURL, _ = jsx.NonEmpty(jsx.Get(raw, "testUrl"))
		g.ExpectedStatus, _ = NormalizeExpectedStatus(jsx.Get(raw, "expectedStatus"))
		g.Bandwidth = jsx.Get(raw, "bandwidth") == true
		if g.Interval, ok = jsx.NonEmpty(jsx.Get(raw, "interval")); !ok {
			g.Interval = DefaultInterval
		}
		rawTol := jsx.Get(raw, "tolerance")
		_, tolIsArr := rawTol.([]any) // 官方 v0.1.354:数组不转数字,一律当缺省
		tol := jsx.ToNumber(rawTol)
		if !tolIsArr && jsx.IsFinite(tol) && tol >= 0 {
			g.Tolerance = math.Floor(tol)
			if g.Tolerance == 0 {
				g.Tolerance = 0 // 去掉负零
			}
		} else {
			g.Tolerance = DefaultTolerance
		}
		if g.IdleTimeout, ok = jsx.NonEmpty(jsx.Get(raw, "idleTimeout")); !ok {
			g.IdleTimeout = DefaultIdleTimeout
		}
	case "loadbalance":
		// 负载均衡:只有检测地址 / 可接受状态码 / 检测间隔;没有容差和空闲超时。
		// 间隔 5s ~ 24h 以内原样保留(同故障转移),缺省或越界回落到 300s。
		g.extras = "loadbalance"
		g.TestURL, _ = jsx.NonEmpty(jsx.Get(raw, "testUrl"))
		g.ExpectedStatus, _ = NormalizeExpectedStatus(jsx.Get(raw, "expectedStatus"))
		g.Bandwidth = jsx.Get(raw, "bandwidth") == true
		interval, _ := jsx.NonEmpty(jsx.Get(raw, "interval"))
		if ms := parseDuration(interval); ms >= failoverIntervalMs[0] && ms <= failoverIntervalMs[1] {
			g.Interval = interval
		} else {
			g.Interval = DefaultLoadBalanceInterval
		}
	case "failover":
		g.extras = "failover"
		g.Keywords, g.ExcludeKeywords, g.Members = []string{}, []string{}, []string{}
		g.Lanes = normalizeLanes(jsx.Get(raw, "lanes"))
		g.TestURL, _ = jsx.NonEmpty(jsx.Get(raw, "testUrl"))
		g.ExpectedStatus, _ = NormalizeExpectedStatus(jsx.Get(raw, "expectedStatus"))
		g.Bandwidth = jsx.Get(raw, "bandwidth") == true
		interval, _ := jsx.NonEmpty(jsx.Get(raw, "interval"))
		ms := parseDuration(interval)
		if ms >= failoverIntervalMs[0] && ms <= failoverIntervalMs[1] {
			g.Interval = interval
		} else {
			g.Interval = DefaultInterval
		}
		g.Tolerance = float64(inRange(jsx.Get(raw, "tolerance"), 0, 60000, 100))
		fo := jsx.Get(raw, "failover")
		rp, rpIsBool := jsx.Get(fo, "restorePrimary").(bool)
		g.Failover = &FailoverSettings{
			TimeoutMs:        inRange(jsx.Get(fo, "timeoutMs"), 1000, 60000, 5000),
			FailureThreshold: inRange(jsx.Get(fo, "failureThreshold"), 1, 20, 2),
			RestorePrimary:   !(rpIsBool && !rp),
			RecoveryHoldMs:   inRange(jsx.Get(fo, "recoveryHoldMs"), 0, 24*3600000, 60000),
		}
	}
	return g
}

// withKind:kind 只由固定 id 决定。内置出站固定是 selector / static / 无关键词 / 无成员,图标空了补默认。
func withKind(g *Group) *Group {
	kind := ""
	switch g.ID {
	case builtinDirectID:
		kind = "direct"
	case builtinBlockID:
		kind = "block"
	}
	if kind == "" {
		return g
	}
	if g.Icon == "" {
		g.Icon = builtinDefault(kind).Icon
	}
	g.Kind, g.Type, g.Mode = kind, "selector", "static"
	g.Keywords, g.ExcludeKeywords, g.Members = []string{}, []string{}, []string{}
	return g
}

// NormalizeGroups:两个内置出站永远在列表里:没有就补上(直连放最前、拒绝放最后),有就照用户排的位置。
func NormalizeGroups(list any) []*Group {
	arr, _ := list.([]any)
	normalized := make([]*Group, len(arr))
	for i, g := range arr {
		normalized[i] = withKind(normalizeGroup(g, i))
	}
	has := func(id string) bool {
		for _, g := range normalized {
			if g.ID == id {
				return true
			}
		}
		return false
	}
	out := make([]*Group, 0, len(normalized)+2)
	if !has(builtinDirectID) {
		out = append(out, builtinDefault("direct"))
	}
	out = append(out, normalized...)
	if !has(builtinBlockID) {
		out = append(out, builtinDefault("block"))
	}
	return out
}

// Builtin 是两个内置出站现在叫什么、有没有被停用。
type Builtin struct {
	Direct        string `json:"direct"`
	Block         string `json:"block"`
	DirectEnabled bool   `json:"directEnabled"`
	BlockEnabled  bool   `json:"blockEnabled"`
}

func builtinTags(groups []*Group) Builtin {
	var d, b *Group
	for _, g := range groups {
		// 官方 v0.1.354 对重复的内置 id 取最后一个(基线 v0.1.318 取第一个)。
		if g.Kind == "direct" {
			d = g
		}
		if g.Kind == "block" {
			b = g
		}
	}
	return Builtin{d.Name, b.Name, d.Enabled, b.Enabled}
}
