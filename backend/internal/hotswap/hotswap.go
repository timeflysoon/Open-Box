// Package hotswap 比较「内核正在跑的配置」和「按此刻设置该有的配置」:
// 出站 / endpoint 怎么在线换掉(不重启内核),别的哪几段变了(只能重启)。
//
// 逐条对齐上游 v0.1.462 的 engine/hot-swap.mjs(canonical / planOutboundUpdate / withOutbounds /
// configRestartKeys),以及 api/hot-apply.mjs 的 restartReasons 里「哪一段归哪个原因」那张表。
// 纯计算,不碰文件、不碰内核:调用方(backend/internal/hotapply)负责校验、发请求、落盘。
//
// 为什么要按 tag 比而不是比整份配置:节点换了密码只要换那一个出站;但 sing-box 的 selector / urltest
// 组在启动时就把成员的**对象**拿住了(见内核 openbox 补丁),成员换了组也得一起重建,拿着组的站点集
// 同理往上递归。所以差集要算出传递闭包,再按依赖顺序给出。
package hotswap

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 条目种类。同一个 tag 在 endpoint 与普通出站之间变了(比如 wireguard 从 endpoint 挪到 outbounds)
// 内核没法就地替换,只能重启。
const (
	KindOutbound = "outbound"
	KindEndpoint = "endpoint"
)

// 组的类型:这两种持有成员对象,成员换了要重建(与上游 GROUP_TYPES 一致)。
var groupTypes = map[string]bool{"selector": true, "urltest": true}

// Canonical 是键排好序的 JSON 表示:两份配置可能来自不同版本的生成器,字段顺序不一定一样。
// Go 的 encoding/json 对 map 本来就按键名排序,所以直接用即可;序列化不了时退回 %#v,
// 保证同样的值永远得到同样的字符串(不会因为一次失败被判成「不一样」)。
func Canonical(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(b)
}

// Plan 是「运行中的配置 → 新配置」要在线换掉的东西。字段顺序与上游返回一致。
type Plan struct {
	// Endpoints / Outbounds 是完整定义,按内核要的顺序(被依赖的在前)。
	Endpoints []any `json:"endpoints"`
	Outbounds []any `json:"outbounds"`
	// Remove 是建完之后按顺序删的 tag(依赖别人的先删)。
	Remove []string `json:"remove"`
	// Created / Replaced 只给日志和提示看,内核接口不认。
	Created  []string `json:"-"`
	Replaced []string `json:"-"`
}

// Total 是要动的条目数(0 = 出站没变,不用找内核)。
func (p Plan) Total() int { return len(p.Endpoints) + len(p.Outbounds) + len(p.Remove) }

// Body 是 PUT /openbox/outbounds 的请求体(只带内核认的三个键)。
func (p Plan) Body() []byte {
	b, _ := json.Marshal(struct {
		Endpoints []any    `json:"endpoints"`
		Outbounds []any    `json:"outbounds"`
		Remove    []string `json:"remove"`
	}{nonNil(p.Endpoints), nonNil(p.Outbounds), nonNilStrings(p.Remove)})
	return b
}

func nonNil(list []any) []any {
	if list == nil {
		return []any{}
	}
	return list
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

type entry struct {
	kind  string
	value map[string]any
}

func isGroup(o map[string]any) bool {
	if o == nil {
		return false
	}
	t, _ := o["type"].(string)
	if !groupTypes[t] {
		return false
	}
	_, ok := o["outbounds"].([]any)
	return ok
}

// outboundKey 是「这个出站算不算变了」用的表示。selector 的 default 只在缓存文件里没有这个组的
// 选择时才用得上(内核重建组时从缓存恢复),生成时又跟着此刻的选择走(FakeIP 开着时写成当前选择):
// 不能因为它不一样就重建组。
func outboundKey(o map[string]any) string {
	if o == nil {
		return "null"
	}
	if t, _ := o["type"].(string); t == "selector" {
		cp := make(map[string]any, len(o))
		for k, v := range o {
			if k == "default" {
				continue
			}
			cp[k] = v
		}
		return Canonical(cp)
	}
	return Canonical(o)
}

func entriesOf(config map[string]any) map[string]entry {
	out := map[string]entry{}
	list, _ := config["outbounds"].([]any)
	for _, e := range list {
		o, _ := e.(map[string]any)
		if o == nil {
			continue
		}
		tag, _ := o["tag"].(string)
		if tag == "" {
			continue
		}
		out[tag] = entry{kind: KindOutbound, value: o}
	}
	ends, _ := config["endpoints"].([]any)
	for _, e := range ends {
		o, _ := e.(map[string]any)
		if o == nil {
			continue
		}
		tag, _ := o["tag"].(string)
		if tag == "" {
			continue
		}
		out[tag] = entry{kind: KindEndpoint, value: o}
	}
	return out
}

func strList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// dependenciesOf 是这个条目依赖的 tag:组的成员,和 detour 指到的上游。
func dependenciesOf(o map[string]any) []string {
	deps := []string{}
	if isGroup(o) {
		deps = append(deps, strList(o["outbounds"])...)
	}
	if d, ok := o["detour"].(string); ok && d != "" {
		deps = append(deps, d)
	}
	return deps
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// PlanOutboundUpdate 算出运行中的配置 → 新配置,出站 / endpoint 要怎么换。
// 返回 error 表示没法在线换(同名的从 endpoint 变成出站、依赖成环、endpoint 依赖这次要重建的出站),
// 交给重启。返回的 Plan 即使 error 为 nil 也可能是空的(什么都没变)。
func PlanOutboundUpdate(deployed, fresh map[string]any) (Plan, error) {
	before := entriesOf(deployed)
	after := entriesOf(fresh)

	var kindChanged []string
	for _, tag := range sortedKeys(after) {
		if b, ok := before[tag]; ok && b.kind != after[tag].kind {
			kindChanged = append(kindChanged, tag)
		}
	}
	if len(kindChanged) > 0 {
		return Plan{}, fmt.Errorf("出站类型在 endpoint 和普通出站之间变了:%s", strings.Join(kindChanged, "、"))
	}

	changed := map[string]bool{}
	for _, tag := range sortedKeys(after) {
		b, ok := before[tag]
		if !ok || outboundKey(b.value) != outboundKey(after[tag].value) {
			changed[tag] = true
		}
	}
	var removed []string
	for _, tag := range sortedKeys(before) {
		if _, ok := after[tag]; !ok {
			removed = append(removed, tag)
		}
	}

	// 组手里拿着成员对象:成员换了 / 删了,组(以及拿着这个组的组)一起重建。
	touched := map[string]bool{}
	for tag := range changed {
		touched[tag] = true
	}
	for _, tag := range removed {
		touched[tag] = true
	}
	for grew := true; grew; {
		grew = false
		for _, tag := range sortedKeys(after) {
			if touched[tag] || !isGroup(after[tag].value) {
				continue
			}
			for _, m := range strList(after[tag].value["outbounds"]) {
				if touched[m] {
					touched[tag] = true
					changed[tag] = true
					grew = true
					break
				}
			}
		}
	}

	// 建的顺序:依赖(组的成员、detour)在这次也要建的,排在它前面。
	var order []string
	state := map[string]string{} // visiting / done
	var visit func(tag string, path []string) string
	visit = func(tag string, path []string) string {
		switch state[tag] {
		case "done":
			return ""
		case "visiting":
			return strings.Join(append(append([]string{}, path...), tag), " → ")
		}
		state[tag] = "visiting"
		for _, dep := range dependenciesOf(after[tag].value) {
			if !changed[dep] {
				continue
			}
			if cycle := visit(dep, append(append([]string{}, path...), tag)); cycle != "" {
				return cycle
			}
		}
		state[tag] = "done"
		order = append(order, tag)
		return ""
	}
	for _, tag := range sortedKeys(changed) {
		if cycle := visit(tag, nil); cycle != "" {
			return Plan{}, fmt.Errorf("出站依赖成环:%s", cycle)
		}
	}

	// 内核先建全部 endpoint 再建出站:endpoint 依赖这次要建的出站就排不出来。
	for _, tag := range order {
		if after[tag].kind != KindEndpoint {
			continue
		}
		for _, dep := range dependenciesOf(after[tag].value) {
			if changed[dep] && after[dep].kind == KindOutbound {
				return Plan{}, fmt.Errorf("endpoint「%s」依赖这次也要替换的出站「%s」", tag, dep)
			}
		}
	}

	// 删的顺序:删掉的组里还有别的要删的成员,组先删。
	var removeOrder []string
	removedSet := map[string]bool{}
	for _, tag := range removed {
		removedSet[tag] = true
	}
	seen := map[string]bool{}
	var visitRemove func(tag string)
	visitRemove = func(tag string) {
		if seen[tag] {
			return
		}
		seen[tag] = true
		for _, other := range sortedKeys(before) {
			if !removedSet[other] || other == tag {
				continue
			}
			for _, dep := range dependenciesOf(before[other].value) {
				if dep == tag {
					visitRemove(other)
					break
				}
			}
		}
		removeOrder = append(removeOrder, tag)
	}
	for _, tag := range removed {
		visitRemove(tag)
	}

	plan := Plan{
		Endpoints: []any{},
		Outbounds: []any{},
		Remove:    nonNilStrings(removeOrder),
		Created:   []string{},
		Replaced:  []string{},
	}
	for _, tag := range order {
		if after[tag].kind == KindEndpoint {
			plan.Endpoints = append(plan.Endpoints, after[tag].value)
		} else {
			plan.Outbounds = append(plan.Outbounds, after[tag].value)
		}
		if _, ok := before[tag]; ok {
			plan.Replaced = append(plan.Replaced, tag)
		} else {
			plan.Created = append(plan.Created, tag)
		}
	}
	return plan, nil
}

// WithOutbounds 在运行中的配置上只换掉出站 / endpoint,别的原样(键的先后 Go 这边由 json 排序,
// 与 sing-box 的语义无关);新配置没有 endpoint 就一并去掉。
func WithOutbounds(deployed, fresh map[string]any) map[string]any {
	out := make(map[string]any, len(deployed)+1)
	for k, v := range deployed {
		if k == "endpoints" {
			continue
		}
		out[k] = v
	}
	out["outbounds"] = fresh["outbounds"]
	if out["outbounds"] == nil {
		out["outbounds"] = []any{}
	}
	if list, ok := fresh["endpoints"].([]any); ok && len(list) > 0 {
		out["endpoints"] = list
	}
	return out
}

// ConfigRestartKeys 是「除出站 / endpoint 之外,两份配置哪几段不一样」——这些只能重启内核才生效。
// 返回的键按字典序(上游按出现顺序,调用方只当集合用)。
func ConfigRestartKeys(deployed, fresh map[string]any) []string {
	deployed = WithoutRetiredNodeDNS(deployed, fresh)
	keys := map[string]bool{}
	for k := range deployed {
		keys[k] = true
	}
	for k := range fresh {
		keys[k] = true
	}
	var out []string
	for _, k := range sortedKeys(keys) {
		if k == "outbounds" || k == "endpoints" {
			continue
		}
		if Canonical(deployed[k]) != Canonical(fresh[k]) {
			out = append(out, k)
		}
	}
	return out
}

// RestartReason 把「哪一段变了」归到界面的分类(上游 restartReasons 的映射):
// dns(DNS 设置、域名过滤)/ route(分流规则)/ inbounds(tun、共享网络、DNS 入站)/
// system(入口放行、dnsmasq 这些部署时写进系统的设置,和别的)。
func RestartReason(key string) string {
	switch key {
	case "dns":
		return "dns"
	case "route":
		return "route"
	case "inbounds":
		return "inbounds"
	default:
		return "system"
	}
}

// RestartReasons 是 ConfigRestartKeys 的归类版本;reasons 保持固定顺序(nodes 之外的那几个),
// 与前端 RESTART_REASON_KEYS 的顺序一致:dns、route、inbounds、system。
func RestartReasons(deployed, fresh map[string]any) []string {
	seen := map[string]bool{}
	for _, k := range ConfigRestartKeys(deployed, fresh) {
		seen[RestartReason(k)] = true
	}
	out := []string{}
	for _, r := range []string{"dns", "route", "inbounds", "system"} {
		if seen[r] {
			out = append(out, r)
		}
	}
	return out
}

// RuntimeRuleUpdate 判断两份配置是否只有可在线热换代的规则变化（sing-box 内核
// PUT /openbox/outbounds 的 runtime.routeRules / dnsRules，GET /openbox/runtime rules:1）。
// allowed 为假表示 route/dns 里除 rules 之外的字段或别的顶层段也变了，只能重启。
func RuntimeRuleUpdate(deployed, fresh map[string]any) (routeChanged, dnsChanged, allowed bool) {
	deployed = WithoutRetiredNodeDNS(deployed, fresh)
	routeChanged = Canonical(ruleListOf(deployed, "route")) != Canonical(ruleListOf(fresh, "route"))
	dnsChanged = Canonical(ruleListOf(deployed, "dns")) != Canonical(ruleListOf(fresh, "dns"))
	allowed = true
	keys := map[string]bool{}
	for k := range deployed {
		keys[k] = true
	}
	for k := range fresh {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		switch k {
		case "outbounds", "endpoints":
			continue
		case "route":
			if !runtimeRouteCompareEqual(deployed[k], fresh[k]) {
				allowed = false
			}
		case "inbounds":
			if !runtimeInboundsEqual(deployed[k], fresh[k]) {
				allowed = false
			}
		case "dns":
			if Canonical(withoutKey(deployed[k], "rules")) != Canonical(withoutKey(fresh[k], "rules")) {
				allowed = false
			}
		default:
			if Canonical(deployed[k]) != Canonical(fresh[k]) {
				allowed = false
			}
		}
	}
	return routeChanged, dnsChanged, allowed
}

func ruleListOf(cfg map[string]any, section string) any {
	m, _ := cfg[section].(map[string]any)
	if m == nil {
		return []any{}
	}
	r, ok := m["rules"]
	if !ok || r == nil {
		return []any{}
	}
	return r
}

func withoutKey(v any, key string) map[string]any {
	m, _ := v.(map[string]any)
	out := make(map[string]any, len(m))
	for k, x := range m {
		if k == key {
			continue
		}
		out[k] = x
	}
	return out
}

// WithRuntimeRules 在 deployed 基础上换入 fresh 的 route.rules / dns.rules（以及出站计划），
// 其余未允许热更新的段落保持 deployed 原样。
func WithRuntimeRules(deployed, fresh map[string]any, routeRules, dnsRules bool) map[string]any {
	raw, _ := json.Marshal(deployed)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(map[string]any, len(deployed))
		for k, v := range deployed {
			out[k] = v
		}
	}
	if routeRules {
		setRules(out, "route", ruleListOf(fresh, "route"))
	}
	if dnsRules {
		setRules(out, "dns", ruleListOf(fresh, "dns"))
	}
	return out
}

func setRules(cfg map[string]any, section string, rules any) {
	m, _ := cfg[section].(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	raw, _ := json.Marshal(m)
	var cp map[string]any
	if json.Unmarshal(raw, &cp) != nil || cp == nil {
		cp = m
	}
	cp["rules"] = rules
	cfg[section] = cp
}

// BodyWithRuntime 是带 runtime.routeRules / dnsRules 的 PUT /openbox/outbounds 请求体。
func (p Plan) BodyWithRuntime(routeRules, dnsRules any) []byte {
	body := struct {
		Endpoints []any    `json:"endpoints"`
		Outbounds []any    `json:"outbounds"`
		Remove    []string `json:"remove"`
		Runtime   struct {
			RouteRules any `json:"routeRules"`
			DNSRules   any `json:"dnsRules"`
		} `json:"runtime"`
	}{
		Endpoints: nonNil(p.Endpoints), Outbounds: nonNil(p.Outbounds), Remove: nonNilStrings(p.Remove),
	}
	body.Runtime.RouteRules = routeRules
	body.Runtime.DNSRules = dnsRules
	b, _ := json.Marshal(body)
	return b
}
