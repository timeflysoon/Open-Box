package kernelgen

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// fillSingboxFirstLayer 算出这次 sing-box 部署要写进 config.meta.json 的 firstLayer
// (DNS 转发那 7 个键由 DNS 接管流程写,这里算其余 15 个)。
//
// 口径对齐上游 v0.1.511 的 sing-box 部署,2026-12-11 在 .5 / .7 真机上逐键核过:
// 462 与 511 的键集与取值一致,只有「直连 IP 计划为空」时的 directIpPlanKey 不同
// (462 给 "[]"、511 给 "null"),按 511 写。
func (g *Generator) fillSingboxFirstLayer(ctx context.Context, built *singbox.Built) error {
	if built == nil || g.d.Compiler == nil || built.Profile == nil {
		return nil
	}
	profile := built.Profile
	// 与部署时同一份旁路结论(随包规则库解码);部署流程复用 built.Bypass,不重复算。
	if built.Bypass == nil {
		files := singbox.Files{SingBox: g.d.SingBox, GeoDir: g.d.GeoDir}
		bypass, err := files.ResolveBypass(ctx, built.BypassPlan, built.FakeIPPools)
		if err != nil {
			return err
		}
		built.Bypass = bypass
	}
	builtin := mihomo.BuiltinNames{Direct: built.Builtin.Direct, Block: built.Builtin.Block}
	if builtin.Direct == "" {
		builtin.Direct = "direct"
	}
	if builtin.Block == "" {
		builtin.Block = "block"
	}
	dnsMode := mihomo.DNSModeOf(profile)
	autoRedirect := true
	if v, ok := nestedBool(profile, "tun", "autoRedirect"); ok && !v {
		autoRedirect = false
	}
	if dnsMode == "off" {
		autoRedirect = false
	}
	fakeIP := mihomo.FakeIPForProxy(profile)

	// 站点集 / 兜底 selector 的成员:上游取兜底出站此刻的成员表(已生成配置里的 outbounds)。
	routing := profile["routing"]
	rm, err := g.d.Compiler.NormalizeRouting(ctx, routing)
	if err != nil {
		return err
	}
	members := fallbackMembers(built.Config, rm.Fallback.Name)
	built.PolicyMembers = members
	sel := mihomo.RouteSelections(nil, nil, builtin, built.Selections)

	plan, err := g.d.Compiler.RoutePlan(ctx, mihomo.RoutePlanInput{
		Profile: profile, Builtin: builtin, Members: members, Selections: built.Selections,
	})
	if err != nil {
		return err
	}

	// nativeBypass:解析后的那份(checked / cidrs / trimmed)优先;没有就按计划(pending 清空)。
	var nativeBypass map[string]any
	if built.Bypass != nil {
		nativeBypass = entryBypassMap(*built.Bypass, autoRedirect)
	} else {
		nativeBypass = map[string]any{
			"enabled": plan.Plan.Enabled, "sets": strList(plan.Plan.Sets), "pending": []any{},
			"fakeIp": plan.Plan.FakeIP, "reason": plan.Plan.Reason,
		}
		if plan.Plan.Enabled {
			via := "route"
			if autoRedirect {
				via = "nft"
			}
			nativeBypass["via"] = via
		}
	}

	// nativeBypassPlanned / PlanKey:计划本身(规则集还没展开)。key 的算法照上游 jn():
	// 只含 sets / pending / fakeIp,成员排序,不含 enabled / reason。
	pendingPolicies := []any{}
	for _, p := range plan.Plan.Pending {
		pendingPolicies = append(pendingPolicies, p.Policy)
	}
	planned := map[string]any{"sets": strList(plan.Plan.Sets), "pending": pendingPolicies}
	planKey := bypassPlanKey(plan.Plan)

	// 入口默认走法:纯 TUN 没有 nft 重定向,入口名单不能在线换,固定只用黑名单(上游 ia)。
	var entryMode map[string]any
	if !autoRedirect {
		entryMode = map[string]any{
			"mode": "blacklist", "reason": mihomo.NoNftEntryReason,
			"needSets": []any{}, "needCidrs": 0,
		}
	} else {
		entryPlan, err := g.d.Compiler.EntryPlanOf(ctx, routing, mihomo.PlanOptions{
			Members: members, Builtin: builtin, Selections: sel,
			ClientRoutes: mihomo.NormalizeClientRoutes(profile["clientRoutes"], builtin.Direct),
			FakeIP:       fakeIP, DNSMode: dnsMode,
		})
		if err != nil {
			return err
		}
		entryMode = map[string]any{
			"mode": entryPlan.Mode, "reason": entryPlan.Reason, "needSets": strList(entryPlan.NeedSets),
			"needCidrs": len(entryPlan.NeedCidrs),
		}
	}

	classes, err := g.d.Compiler.Classes(ctx, routing, members, builtin, sel)
	if err != nil {
		return err
	}
	policyClasses := map[string]any{}
	for k, v := range classes {
		policyClasses[k] = v
	}

	built.FirstLayer = map[string]any{
		"nativeBypass":        nativeBypass,
		"nativeBypassPlanned": planned,
		"nativeBypassPlanKey": planKey,
		"entryMode":           entryMode,
		"policyClasses":       policyClasses,
		"fakeIp":              fakeIP,
		"ipv6":                mihomo.IPv6Mode(profile),
		"rejectQuic":          boolOf(profile["rejectQuic"]),
		"dnsSourceRules":      dnsSourceRulesOf(profile, builtin, dnsMode, autoRedirect),
		"inputs":              inputsOf(profile),
	}
	return nil
}

// fallbackMembers 取兜底 selector 在已生成配置里的成员(上游 Q = fallback 出站的 outbounds)。
func fallbackMembers(cfg map[string]any, fallback string) []string {
	out := []string{}
	if fallback == "" {
		return out
	}
	list, _ := cfg["outbounds"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m == nil || m["tag"] != fallback {
			continue
		}
		members, _ := m["outbounds"].([]any)
		for _, x := range members {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return out
}

// entryBypassMap 把解析后的旁路结论写成 firstLayer.nativeBypass 的形状
// (enabled / sets / trimmed / pending / fakeIp / checked / cidrs / reason;通过热切换 nft 集合或 tun 路由时带 via)。
// 526 起 nativeBypass 生效时会带 via:"nft"(auto_redirect)/ "route"(纯 tun)。
func entryBypassMap(b entrybypass.EntryBypass, autoRedirect bool) map[string]any {
	raw, err := json.Marshal(b)
	if err != nil {
		return map[string]any{"enabled": false, "sets": []any{}, "pending": []any{}, "reason": ""}
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return map[string]any{"enabled": false, "sets": []any{}, "pending": []any{}, "reason": ""}
	}
	if m["sets"] == nil {
		m["sets"] = []any{}
	}
	if m["pending"] == nil {
		m["pending"] = []any{}
	}
	if enabled, _ := m["enabled"].(bool); enabled {
		if autoRedirect {
			m["via"] = "nft"
		} else {
			m["via"] = "route"
		}
	}
	return m
}

// bypassPlanKey 对应上游 jn():sets / pending / fakeIp 的稳定指纹(成员排序,pending 按名字排,
// against 的 geoip / cidrs / lists 也排序),不含 enabled 与 reason。键序与上游一致:
// sets → pending → fakeIp;pending 项是 policy → sets → against;against 项是 name → geoip → cidrs → lists。
func bypassPlanKey(p entrybypass.BypassPlan) string {
	sortedStrs := func(in []string) []string {
		out := append([]string{}, in...)
		sort.Strings(out)
		return out
	}
	type pendingItem struct {
		policy  string
		ordered *mihomo.OrderedMap
	}
	items := make([]pendingItem, 0, len(p.Pending))
	for _, x := range p.Pending {
		against := make([]any, 0, len(x.Against))
		for _, a := range x.Against {
			am := mihomo.NewOrdered()
			am.Set("name", a.Name)
			am.Set("geoip", sortedStrs(a.Geoip))
			am.Set("cidrs", sortedStrs(a.Cidrs))
			if len(a.Lists) > 0 {
				am.Set("lists", sortedStrs(a.Lists))
			}
			against = append(against, am)
		}
		item := mihomo.NewOrdered()
		item.Set("policy", x.Policy)
		item.Set("sets", sortedStrs(x.Sets))
		item.Set("against", against)
		items = append(items, pendingItem{policy: x.Policy, ordered: item})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].policy < items[j].policy })
	pending := make([]any, 0, len(items))
	for _, it := range items {
		pending = append(pending, it.ordered)
	}
	root := mihomo.NewOrdered()
	root.Set("sets", sortedStrs(p.Sets))
	root.Set("pending", pending)
	root.Set("fakeIp", p.FakeIP)
	raw, err := json.Marshal(root)
	if err != nil {
		return ""
	}
	return string(raw)
}

// inputsOf 对应上游 Pu():部署时档案的指纹对象(上游用它判断「档案改过、要重新生成配置」)。
func inputsOf(profile map[string]any) map[string]any {
	out := map[string]any{}
	dns := map[string]any{}
	if d, ok := profile["dns"].(map[string]any); ok {
		for _, k := range []string{"mode", "split", "fakeIpForProxy"} {
			if v, ok := d[k]; ok && v != nil {
				dns[k] = v
			}
		}
	}
	out["dns"] = dns
	if v, ok := profile["directBypass"]; ok && v != nil {
		out["directBypass"] = v
	}
	routes, _ := profile["clientRoutes"].([]any)
	if routes == nil {
		routes = []any{}
	}
	out["clientRoutes"] = routes
	tun := map[string]any{}
	if t, ok := profile["tun"].(map[string]any); ok {
		if v, ok := t["autoRedirect"]; ok && v != nil {
			tun["autoRedirect"] = v
		}
	}
	out["tun"] = tun
	return out
}

// dnsSourceRulesOf 对应上游 dnsSourceRules:hijack 模式下有终端分流规则就算真,其余模式看
// 终端 DNS 名单里有没有条目(有终端要按来源 / MAC 分流)。
func dnsSourceRulesOf(profile map[string]any, builtin mihomo.BuiltinNames, dnsMode string, autoRedirect bool) bool {
	routes := mihomo.NormalizeClientRoutes(profile["clientRoutes"], builtin.Direct)
	if dnsMode == "hijack" {
		return len(routes) > 0
	}
	split := false
	if d, ok := profile["dns"].(map[string]any); ok {
		split, _ = d["split"].(bool)
	}
	opts := mihomo.RouteOpts{
		DNSMode: dnsMode, AutoRedirect: autoRedirect, PureTun: !autoRedirect,
		SplitDNS: split, DirectTag: builtin.Direct, BlockTag: builtin.Block,
	}
	for _, r := range routes {
		if mihomo.EntryRouteActive(r, opts) {
			return true
		}
	}
	return false
}

func strList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

func nestedBool(m map[string]any, keys ...string) (bool, bool) {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return false, false
		}
		cur = mm[k]
	}
	b, ok := cur.(bool)
	return b, ok
}
