// Package unlockfilter 计算目标分流解锁筛选(__uf:)的派生组与匹配结果。
// 纯函数、不依赖探测/内核包,供 sing-box 与 mihomo 两侧配置生成共用。
package unlockfilter

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

const (
	DerivedPrefix = "__uf:"
	BlockTag      = "__uf:block"
)

// 13 个可选解锁能力项(与上游 v0.1.526 一致:Netflix 拆 full / originals,其余 11 个平台同名)。
var capabilitySet = map[string]bool{
	"tiktok": true, "primevideo": true, "disneyplus": true, "netflix:full": true, "netflix:originals": true,
	"max": true, "4gtv": true, "chatgpt": true, "claude": true, "gemini": true, "copilot": true, "grok": true, "dola": true,
}

// Policy 是带解锁筛选的目标分流。
type Policy struct {
	ID       string
	Name     string
	Enabled  bool
	Required []string
	Mode     string // and / or (缺省 and)
	Default  string
}

// Active 判断策略是否启用了非空的解锁筛选。
func (p Policy) Active() bool { return p.Enabled && len(p.Required) > 0 }

// FailoverLaneInfo 是源故障转移组的一条页签(供派生规划按页签过滤)。
type FailoverLaneInfo struct {
	ID         string
	Name       string
	Icon       string
	Manual     bool
	Valid      []string
	OrigSubTag string
}

// TargetInfo 是策略逻辑出口的解析结果。
type TargetInfo struct {
	// Kind: builtin(直连/拒绝等内置) / manual(手动 selector 组) / auto(自动组) / unknown
	Kind             string
	LogicalTarget    string
	GroupID          string
	GroupType        string
	Candidates       []string
	Lanes            []FailoverLaneInfo
	FailoverSettings map[string]any
}

// TargetResolver 由内核配置生成器提供:把策略默认出口解析成逻辑目标、组 id 与候选节点。
type TargetResolver func(target string) TargetInfo

// FailoverLaneState / FailoverState 是 core 返回的故障转移计划(JSON 形状)。
type FailoverLaneState struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Icon    string   `json:"icon"`
	Index   int      `json:"index"`
	Members []string `json:"members"`
	Valid   []string `json:"valid"`
	Mode    string   `json:"mode"`
	Ref     *string  `json:"ref"`
	SubTag  *string  `json:"subTag"`
}

type FailoverState struct {
	ID        string              `json:"id"`
	Tag       string              `json:"tag"`
	Lanes     []FailoverLaneState `json:"lanes"`
	RejectTag string              `json:"rejectTag"`
	Settings  map[string]any      `json:"settings"`
}

// ParseFailoverStates 把 core 的 failover(任意 JSON 值)解析成状态数组;读不出来返回 nil。
func ParseFailoverStates(raw any) []FailoverState {
	if raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []FailoverState
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

// NormalizeMode 规范化模式(空按 and)。
func NormalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "or") {
		return "or"
	}
	return "and"
}

// NormalizeRequired 规范化能力项列表(小写、去空白、去重、升序);未知项丢弃。
func NormalizeRequired(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		id := strings.ToLower(strings.TrimSpace(raw))
		if !capabilitySet[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Hash8 计算筛选条件指纹(逐字节对齐上游 engine.UnlockFilterHash8):
//   - and 模式:sha256(compact JSON 能力项数组) 前 8 位;
//   - or 模式:sha256(compact JSON {"mode":"or","tokens":[...]}) 前 8 位。
func Hash8(required []string, mode string) string {
	ids := NormalizeRequired(required)
	var b []byte
	if NormalizeMode(mode) == "or" {
		b, _ = json.Marshal(map[string]any{"mode": "or", "tokens": ids})
	} else {
		b, _ = json.Marshal(ids)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:4])
}

// DerivedTag 返回派生组 tag:__uf:<逻辑组 id>:<hash8>。
func DerivedTag(groupID string, required []string, mode string) string {
	base := strings.TrimSpace(groupID)
	if base == "" {
		base = "auto"
	}
	return DerivedPrefix + base + ":" + Hash8(required, mode)
}

// ParsePolicies 从完整档案里解析所有带 unlockFilter 的启用策略。
func ParsePolicies(profile map[string]any) []Policy {
	routing, _ := profile["routing"].(map[string]any)
	if routing == nil {
		return nil
	}
	list, _ := routing["policies"].([]any)
	out := make([]Policy, 0)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		rawFilter, has := m["unlockFilter"]
		if !has {
			continue
		}
		var listVal []string
		switch x := rawFilter.(type) {
		case []any:
			for _, it := range x {
				if s, ok := it.(string); ok {
					listVal = append(listVal, s)
				}
			}
		case []string:
			listVal = append(listVal, x...)
		default:
			continue
		}
		required := NormalizeRequired(listVal)
		if len(required) == 0 {
			continue
		}
		enabled := true
		if v, ok := m["enabled"].(bool); ok {
			enabled = v
		}
		name, _ := m["name"].(string)
		id, _ := m["id"].(string)
		mode, _ := m["unlockFilterMode"].(string)
		def, _ := m["default"].(string)
		out = append(out, Policy{
			ID: strings.TrimSpace(id), Name: strings.TrimSpace(name), Enabled: enabled,
			Required: required, Mode: NormalizeMode(mode), Default: strings.TrimSpace(def),
		})
	}
	return out
}

// TokenSet 把账本 token 列表转成查找表(并补齐 netflix:full -> netflix:originals 蕴含)。
func TokenSet(tokens map[string][]string) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(tokens))
	for tag, list := range tokens {
		m := make(map[string]bool, len(list)+1)
		for _, p := range list {
			id := strings.ToLower(strings.TrimSpace(p))
			if id == "" {
				continue
			}
			m[id] = true
			if id == "netflix:full" {
				m["netflix:originals"] = true
			}
		}
		out[tag] = m
	}
	return out
}

// Match 判断 token 是否满足策略能力要求(yes/originals 已由调用方放进 tokens)。
func Match(token map[string]bool, required []string, mode string) bool {
	if len(required) == 0 {
		return true
	}
	if len(token) == 0 {
		return false
	}
	tok := token
	if token["netflix:full"] && !token["netflix:originals"] {
		tok = make(map[string]bool, len(token)+1)
		for k, v := range token {
			tok[k] = v
		}
		tok["netflix:originals"] = true
	}
	if NormalizeMode(mode) == "or" {
		for _, p := range NormalizeRequired(required) {
			if tok[p] {
				return true
			}
		}
		return false
	}
	for _, p := range NormalizeRequired(required) {
		if !tok[p] {
			return false
		}
	}
	return true
}

// SubGroup 是故障转移派生组的页签子组(自动 urltest 页签多于一个匹配节点时生成)。
type SubGroup struct {
	Tag        string
	Members    []string
	OrigSubTag string
	Settings   map[string]any
}

// FailoverPlan 是故障转移源组派生出的 failover 运行计划。
type FailoverPlan struct {
	ID             string
	Tag            string
	RejectTag      string
	Lanes          []map[string]any
	Settings       map[string]any
	SourceGroupID  string
	SourceGroupTag string
}

// Group 是一个过滤后的基础组克隆(同目标组 + 同能力指纹多策略复用同一个)。
type Group struct {
	Tag         string
	BaseTag     string // 原始自动组 tag(如「所有-自动」),克隆其类型与选项
	Type        string // 源组类型:urltest / loadbalance / failover
	PolicyNames []string
	Policies    []Policy
	Members     []string
	Default     string
	Blocked     bool
	Required    []string
	Mode        string
	Failover    *FailoverPlan
	SubGroups   []SubGroup
}

// Wrapper 是每条策略私有的固定中转 selector(__uf:p:<policyID>)。
type Wrapper struct {
	Tag         string
	PolicyName  string
	FilteredTag string
}

// PolicyPlan 是单条启用策略的解锁路由规划结果。
type PolicyPlan struct {
	Policy              Policy
	Kind                string // active / inactive_builtin / inactive_manual
	LogicalTarget       string
	LogicalGroupType    string
	EffectiveOutbound   string // 派生组 tag、__uf:block 或策略名
	WrapperTag          string // 规则实际指向的包装 selector tag(__uf:p:<id>)
	DerivedTag          string // 目标组+能力指纹算出的派生组 tag(blocked 时也保留给页面/穿透显示)
	Matched             []string
	Candidates          []string
	GroupID             string
	ExcludedManualLanes bool
}

// PlanResult 是整份配置的解锁规划。
type PlanResult struct {
	Groups   []Group
	Wrappers []Wrapper
	Policies []PolicyPlan
	// Targets:策略名 -> 包装 selector tag(__uf:p:<id>)
	// (所有启用且带 unlockFilter 的策略;inactive 指向包装 selector -> 策略自身)
	Targets map[string]string
	// NeedBlock 表示需要生成 __uf:block 内部拒绝出站。
	NeedBlock bool
}

// Plan 计算所有派生组与策略目标。resolve 为 nil 时退回到把所有真实节点当自动组的默认解析。
func Plan(profile map[string]any, nodeTags []string, tokens map[string][]string, selected map[string]string, resolve TargetResolver) *PlanResult {
	res := &PlanResult{Groups: []Group{}, Wrappers: []Wrapper{}, Policies: []PolicyPlan{}, Targets: map[string]string{}}
	policies := ParsePolicies(profile)
	if len(policies) == 0 {
		return res
	}
	ts := TokenSet(tokens)
	validNode := map[string]bool{}
	for _, t := range nodeTags {
		if t != "" && !strings.HasPrefix(t, DerivedPrefix) {
			validNode[t] = true
		}
	}
	byTag := map[string]*Group{}
	order := []string{}

	for _, p := range policies {
		if !p.Active() {
			continue
		}
		var info TargetInfo
		if resolve != nil {
			info = resolve(p.Default)
		} else {
			info = TargetInfo{Kind: "auto", LogicalTarget: p.Default, GroupID: "auto", GroupType: "urltest", Candidates: nodeTags}
		}
		if info.Kind == "" {
			info.Kind = "unknown"
		}
		if info.LogicalTarget == "" {
			info.LogicalTarget = p.Default
		}
		pid := p.ID
		if pid == "" {
			pid = p.Name
		}
		wrapperTag := DerivedPrefix + "p:" + pid
		res.Targets[p.Name] = wrapperTag
		plan := PolicyPlan{
			Policy: p, LogicalTarget: info.LogicalTarget, LogicalGroupType: info.GroupType,
			WrapperTag: wrapperTag, GroupID: info.GroupID,
		}
		switch info.Kind {
		case "builtin":
			plan.Kind = "inactive_builtin"
			if plan.LogicalTarget == "" {
				plan.LogicalTarget = "直连"
			}
			plan.EffectiveOutbound = p.Name
			res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: p.Name})
			res.Policies = append(res.Policies, plan)
			continue
		case "manual":
			plan.Kind = "inactive_manual"
			plan.EffectiveOutbound = p.Name
			res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: p.Name})
			res.Policies = append(res.Policies, plan)
			continue
		}

		plan.Kind = "active"
		tag := DerivedTag(info.GroupID, p.Required, p.Mode)
		plan.DerivedTag = tag

		// 故障转移自动组:按页签过滤(排除手动页签),生成派生页签子组与派生 failover 计划。
		if info.GroupType == "failover" && len(info.Lanes) > 0 {
			excludedManual := false
			candSeen := map[string]bool{}
			matchedSeen := map[string]bool{}
			candidates := make([]string, 0)
			matched := make([]string, 0)
			refs := make([]string, 0)
			subGroups := make([]SubGroup, 0)
			lanes := make([]map[string]any, 0, len(info.Lanes))
			addUnique := func(dst *[]string, seen map[string]bool, tag string) {
				if tag == "" || seen[tag] {
					return
				}
				seen[tag] = true
				*dst = append(*dst, tag)
			}
			for _, ln := range info.Lanes {
				if ln.Manual {
					excludedManual = true
					continue
				}
				valid := make([]string, 0, len(ln.Valid))
				seenValid := map[string]bool{}
				for _, v := range ln.Valid {
					if !validNode[v] || seenValid[v] {
						continue
					}
					seenValid[v] = true
					valid = append(valid, v)
					addUnique(&candidates, candSeen, v)
				}
				laneMatched := make([]string, 0)
				for _, v := range valid {
					if Match(ts[v], p.Required, p.Mode) {
						laneMatched = append(laneMatched, v)
						addUnique(&matched, matchedSeen, v)
					}
				}
				dLane := map[string]any{
					"id": ln.ID, "name": ln.Name, "icon": ln.Icon, "index": len(lanes),
					"members": valid, "valid": laneMatched, "mode": "empty", "ref": nil, "subTag": nil,
				}
				switch len(laneMatched) {
				case 0:
				case 1:
					dLane["mode"] = "single"
					dLane["ref"] = laneMatched[0]
					refs = append(refs, laneMatched[0])
				default:
					subTag := tag + ":" + ln.ID
					dLane["mode"] = "urltest"
					dLane["ref"] = subTag
					dLane["subTag"] = subTag
					refs = append(refs, subTag)
					subGroups = append(subGroups, SubGroup{
						Tag: subTag, Members: laneMatched, OrigSubTag: ln.OrigSubTag, Settings: cloneMap(info.FailoverSettings),
					})
				}
				lanes = append(lanes, dLane)
			}
			refs = uniqueStrings(refs)
			plan.Candidates = candidates
			plan.Matched = matched
			plan.ExcludedManualLanes = excludedManual
			res.NeedBlock = true // 派生 failover 的 rejectTag / failClosed 都依赖 __uf:block
			failClosed := len(refs) == 0
			if failClosed {
				plan.EffectiveOutbound = BlockTag
				res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: BlockTag})
				res.Policies = append(res.Policies, plan)
				continue
			}
			plan.EffectiveOutbound = tag
			res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: tag})
			g := byTag[tag]
			if g == nil {
				refsWithBlock := append(append([]string{}, refs...), BlockTag)
				g = &Group{
					Tag: tag, BaseTag: info.LogicalTarget, Type: "failover",
					Required: append([]string{}, p.Required...), Mode: p.Mode,
					Members: refsWithBlock, Default: refs[0],
					SubGroups: subGroups,
					Failover: &FailoverPlan{
						ID: "uf:" + info.GroupID + ":" + Hash8(p.Required, p.Mode), Tag: tag,
						RejectTag: BlockTag, Lanes: lanes, Settings: cloneMap(info.FailoverSettings),
						SourceGroupID: info.GroupID, SourceGroupTag: info.LogicalTarget,
					},
				}
				byTag[tag] = g
				order = append(order, tag)
			}
			if p.Name != "" && !contains(g.PolicyNames, p.Name) {
				g.PolicyNames = append(g.PolicyNames, p.Name)
			}
			g.Policies = append(g.Policies, p)
			res.Policies = append(res.Policies, plan)
			continue
		}

		// urltest / loadbalance 自动组。
		cands := make([]string, 0, len(info.Candidates))
		seen := map[string]bool{}
		for _, c := range info.Candidates {
			if !validNode[c] || seen[c] || strings.HasPrefix(c, DerivedPrefix) {
				continue
			}
			seen[c] = true
			cands = append(cands, c)
		}
		plan.Candidates = cands
		matched := make([]string, 0)
		for _, node := range cands {
			if Match(ts[node], p.Required, p.Mode) && !contains(matched, node) {
				matched = append(matched, node)
			}
		}
		plan.Matched = matched
		if len(matched) == 0 {
			plan.EffectiveOutbound = BlockTag
			res.NeedBlock = true
			res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: BlockTag})
			res.Policies = append(res.Policies, plan)
			continue
		}
		plan.EffectiveOutbound = tag
		res.Wrappers = append(res.Wrappers, Wrapper{Tag: wrapperTag, PolicyName: p.Name, FilteredTag: tag})
		g := byTag[tag]
		if g == nil {
			gt := info.GroupType
			if gt == "" {
				gt = "urltest"
			}
			g = &Group{
				Tag: tag, BaseTag: info.LogicalTarget, Type: gt,
				Required: append([]string{}, p.Required...), Mode: p.Mode,
			}
			byTag[tag] = g
			order = append(order, tag)
		}
		if p.Name != "" && !contains(g.PolicyNames, p.Name) {
			g.PolicyNames = append(g.PolicyNames, p.Name)
		}
		g.Policies = append(g.Policies, p)
		for _, m := range matched {
			if !contains(g.Members, m) {
				g.Members = append(g.Members, m)
			}
		}
		res.Policies = append(res.Policies, plan)
	}
	for _, tag := range order {
		g := byTag[tag]
		g.Blocked = len(g.Members) == 0
		if g.Failover != nil {
			// failover 派生组 Members 已是 refs + __uf:block,Default 是首个 ref。
		} else if g.Blocked {
			g.Members = []string{BlockTag}
			g.Default = BlockTag
		} else {
			g.Default = g.Members[0]
			for _, p := range g.Policies {
				pick := ""
				if selected != nil {
					pick = selected[p.Name]
				}
				if pick == "" {
					pick = p.Default
				}
				if pick != "" && contains(g.Members, pick) {
					g.Default = pick
					break
				}
			}
		}
		res.Groups = append(res.Groups, *g)
	}
	return res
}

// TargetMap 返回 策略名 -> 包装 selector 的映射(只含启用且带筛选的策略)。
func TargetMap(res *PlanResult) map[string]string {
	if res == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(res.Targets))
	for k, v := range res.Targets {
		out[k] = v
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// jsonText 对齐上游 canonicalCompactJSON 的标量/对象编码(不转义 HTML)。
func jsonText(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func canonicalCompactJSON(v any) string {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, jsonText(k)+":"+canonicalCompactJSON(x[k]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = canonicalCompactJSON(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case []string:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = jsonText(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		return jsonText(x)
	}
}
