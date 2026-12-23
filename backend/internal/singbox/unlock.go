package singbox

import (
	"sort"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// hasUnlockPolicies 判断档案里有没有启用且带 unlockFilter 的目标分流。
func hasUnlockPolicies(profile map[string]any) bool {
	for _, p := range unlockfilter.ParsePolicies(profile) {
		if p.Active() {
			return true
		}
	}
	return false
}

// configNodeTags 列出 sing-box 配置里作为「真实节点」的 outbound tag(按 outbounds 顺序)。
func configNodeTags(cfg map[string]any) []string {
	list, _ := cfg["outbounds"].([]any)
	out := make([]string, 0)
	seen := map[string]bool{}
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		tag, _ := m["tag"].(string)
		typ, _ := m["type"].(string)
		switch typ {
		case "selector", "urltest", "loadbalance", "direct", "block", "dns":
			continue
		}
		if tag == "" || strings.HasPrefix(tag, unlockfilter.DerivedPrefix) || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func outboundTag(raw any) string {
	m, _ := raw.(map[string]any)
	if m == nil {
		return ""
	}
	t, _ := m["tag"].(string)
	return t
}

// rewriteOutboundTargets 递归把规则里的 outbound 从策略名改写为派生组/block tag。
func rewriteOutboundTargets(v any, targets map[string]string) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		if out, ok := x["outbound"].(string); ok {
			if nt, has := targets[out]; has && nt != out {
				x["outbound"] = nt
				changed = true
			}
		}
		for _, child := range x {
			if rewriteOutboundTargets(child, targets) {
				changed = true
			}
		}
	case []any:
		for _, child := range x {
			if rewriteOutboundTargets(child, targets) {
				changed = true
			}
		}
	}
	return changed
}

// singboxUnlockResolver 根据 sing-box 配置里的已解析节点组与用户组元数据解析策略默认出口。
func singboxUnlockResolver(cfg map[string]any, groups []any) unlockfilter.TargetResolver {
	byTag := map[string]map[string]any{}
	if list, ok := cfg["outbounds"].([]any); ok {
		for _, raw := range list {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			if tag, _ := m["tag"].(string); tag != "" {
				byTag[tag] = m
			}
		}
	}
	type meta struct {
		id, name, typ, kind string
		enabled             bool
	}
	metas := make([]meta, 0, len(groups))
	directName, blockName := "直连", "拒绝"
	for _, raw := range groups {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		mm := meta{enabled: true}
		mm.id, _ = m["id"].(string)
		mm.name, _ = m["name"].(string)
		mm.typ, _ = m["type"].(string)
		mm.kind, _ = m["kind"].(string)
		if v, ok := m["enabled"].(bool); ok {
			mm.enabled = v
		}
		if mm.kind == "direct" && mm.name != "" {
			directName = mm.name
		}
		if mm.kind == "block" && mm.name != "" {
			blockName = mm.name
		}
		metas = append(metas, mm)
	}
	// 配置里内置出站 tag 也补一下(没有内置组元数据时)。
	for tag, m := range byTag {
		switch typ, _ := m["type"].(string); typ {
		case "direct":
			if tag == "direct" || tag == "直连" {
				directName = tag
			}
		case "block":
			if tag == "block" || tag == "拒绝" {
				blockName = tag
			}
		}
	}
	var collect func(tag string, seen map[string]bool) []string
	collect = func(tag string, seen map[string]bool) []string {
		if tag == "" || seen[tag] || strings.HasPrefix(tag, unlockfilter.DerivedPrefix) {
			return nil
		}
		seen[tag] = true
		m := byTag[tag]
		if m == nil {
			return nil
		}
		typ, _ := m["type"].(string)
		switch typ {
		case "selector", "urltest", "loadbalance":
			out := []string{}
			if members, ok := m["outbounds"].([]any); ok {
				for _, raw := range members {
					if s, ok := raw.(string); ok {
						out = append(out, collect(s, seen)...)
					}
				}
			}
			return out
		case "direct", "block", "dns":
			return nil
		default:
			return []string{tag}
		}
	}
	resolveMeta := func(mm meta) unlockfilter.TargetInfo {
		info := unlockfilter.TargetInfo{LogicalTarget: mm.name, GroupID: mm.id}
		if !mm.enabled {
			info.Kind = "builtin"
			info.LogicalTarget = directName
			return info
		}
		switch mm.kind {
		case "direct":
			info.Kind = "builtin"
			info.LogicalTarget = directName
			if mm.name != "" {
				info.LogicalTarget = mm.name
			}
			return info
		case "block":
			info.Kind = "builtin"
			info.LogicalTarget = blockName
			if mm.name != "" {
				info.LogicalTarget = mm.name
			}
			return info
		}
		switch mm.typ {
		case "selector":
			info.Kind = "manual"
			return info
		case "urltest", "loadbalance":
			info.Kind = "auto"
			info.Candidates = collect(mm.name, map[string]bool{})
			if info.GroupID == "" {
				info.GroupID = mm.name
			}
			return info
		default:
			info.Kind = "builtin"
			info.LogicalTarget = directName
			return info
		}
	}
	return func(target string) unlockfilter.TargetInfo {
		t := strings.TrimSpace(target)
		lower := strings.ToLower(t)
		if lower == "direct" || t == "直连" || t == "builtin-direct" || t == directName {
			return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: directName}
		}
		if lower == "block" || t == "拒绝" || t == "builtin-block" || t == blockName {
			return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: blockName}
		}
		for _, mm := range metas {
			if mm.name == t || (mm.id != "" && mm.id == t) {
				return resolveMeta(mm)
			}
		}
		if lower == "proxy" {
			for _, mm := range metas {
				if mm.kind != "" || !mm.enabled {
					continue
				}
				return resolveMeta(mm)
			}
		}
		// 内置出站 tag 可能只在配置里出现。
		if m := byTag[t]; m != nil {
			switch typ, _ := m["type"].(string); typ {
			case "direct":
				return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: directName}
			case "block":
				return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: blockName}
			case "selector":
				return unlockfilter.TargetInfo{Kind: "manual", LogicalTarget: t, GroupID: t}
			case "urltest", "loadbalance":
				return unlockfilter.TargetInfo{Kind: "auto", LogicalTarget: t, GroupID: t, Candidates: collect(t, map[string]bool{})}
			}
		}
		// 未知 / 节点 tag:与 core 一致按内置直连兜底(上游 status=inactive_builtin, logicalTarget=直连)。
		return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: directName}
	}
}

// ApplyUnlockRouting 在已生成的 sing-box 配置上应用目标分流解锁派生组与规则改写。
// 语义对齐上游 v0.1.526:
//   - 策略逻辑出口为内置(直连/拒绝)或手动 selector 组时不解锁筛选(inactive_builtin / inactive_manual),规则不变;
//   - 逻辑出口是自动组(urltest/loadbalance)时,派生组 tag = __uf:<组 id>:<hash8>,成员为组内满足能力条件的节点;
//   - 没有匹配节点时规则直接指向 __uf:block(严格拒绝,不放行直连/未过滤出站);
//   - 同目标组 + 同能力指纹的多条策略复用同一派生组;
//   - 清理旧孤儿 __uf: 出站与引用它的规则,派生组按 tag 排序插入。
func ApplyUnlockRouting(cfg map[string]any, profile map[string]any, groups []any, tokens map[string][]string, selections map[string]any) bool {
	if cfg == nil {
		return false
	}
	changed := false
	nodeTags := configNodeTags(cfg)
	selected := map[string]string{}
	for k, v := range selections {
		if s, ok := v.(string); ok {
			selected[k] = s
		}
	}
	plan := unlockfilter.Plan(profile, nodeTags, tokens, selected, singboxUnlockResolver(cfg, groups))
	targets := plan.Targets

	desiredTags := map[string]bool{}
	wantBlock := false
	for _, target := range targets {
		if target == unlockfilter.BlockTag {
			wantBlock = true
		}
	}
	if wantBlock {
		desiredTags[unlockfilter.BlockTag] = true
	}
	for _, g := range plan.Groups {
		desiredTags[g.Tag] = true
	}
	for _, w := range plan.Wrappers {
		desiredTags[w.Tag] = true
	}

	list, _ := cfg["outbounds"].([]any)
	cleaned := make([]any, 0, len(list))
	removedTags := map[string]bool{} // 孤儿 tag:规则 / 成员引用要清掉
	for _, raw := range list {
		tag := outboundTag(raw)
		if strings.HasPrefix(tag, unlockfilter.DerivedPrefix) {
			if !desiredTags[tag] {
				removedTags[tag] = true
			}
			changed = true
			continue
		}
		cleaned = append(cleaned, raw)
	}
	if len(removedTags) > 0 {
		for _, raw := range cleaned {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			members, ok := m["outbounds"].([]any)
			if !ok {
				continue
			}
			filtered := make([]any, 0, len(members))
			for _, mem := range members {
				if s, ok := mem.(string); ok && removedTags[s] {
					changed = true
					continue
				}
				filtered = append(filtered, mem)
			}
			if len(filtered) != len(members) {
				m["outbounds"] = filtered
				if def, ok := m["default"].(string); ok && removedTags[def] && len(filtered) > 0 {
					if s, ok := filtered[0].(string); ok {
						m["default"] = s
					}
				}
			}
		}
	}

	if len(targets) == 0 && len(plan.Groups) == 0 {
		if changed {
			cfg["outbounds"] = cleaned
		}
		return changed
	}

	if route, ok := cfg["route"].(map[string]any); ok {
		if rules, has := route["rules"]; has {
			if len(removedTags) > 0 {
				if rlist, ok := rules.([]any); ok {
					kept := make([]any, 0, len(rlist))
					for _, raw := range rlist {
						if m, ok := raw.(map[string]any); ok {
							if out, ok := m["outbound"].(string); ok && removedTags[out] {
								changed = true
								continue
							}
						}
						kept = append(kept, raw)
					}
					route["rules"] = kept
				}
			}
			if rewriteOutboundTargets(route["rules"], targets) {
				changed = true
			}
		}
		if final, ok := route["final"].(string); ok {
			if removedTags[final] {
				route["final"] = unlockfilter.BlockTag
				changed = true
			} else if nt, has := targets[final]; has && nt != final {
				route["final"] = nt
				changed = true
			}
		}
	}

	baseByTag := map[string]map[string]any{}
	for _, raw := range cleaned {
		if m, ok := raw.(map[string]any); ok {
			if tag, _ := m["tag"].(string); tag != "" {
				baseByTag[tag] = m
			}
		}
	}
	derived := make([]any, 0, len(plan.Groups)+len(plan.Wrappers)+1)
	if wantBlock {
		derived = append(derived, map[string]any{"type": "block", "tag": unlockfilter.BlockTag})
	}
	for _, g := range plan.Groups {
		members := make([]any, 0, len(g.Members))
		for _, m := range g.Members {
			members = append(members, m)
		}
		// 克隆原自动组(urltest/loadbalance)的类型与选项,只把成员换成满足解锁条件的节点。
		clone := map[string]any{}
		if base := baseByTag[g.BaseTag]; base != nil {
			for k, v := range base {
				clone[k] = v
			}
		} else {
			clone["type"] = "selector"
		}
		clone["tag"] = g.Tag
		clone["outbounds"] = members
		if typ, _ := clone["type"].(string); typ == "selector" {
			clone["default"] = g.Default
		} else {
			delete(clone, "default")
		}
		derived = append(derived, clone)
	}
	for _, w := range plan.Wrappers {
		derived = append(derived, map[string]any{
			"type": "selector", "tag": w.Tag, "outbounds": []any{w.FilteredTag},
			"default": w.FilteredTag, "interrupt_exist_connections": true,
		})
	}
	sort.SliceStable(derived, func(i, j int) bool { return outboundTag(derived[i]) < outboundTag(derived[j]) })

	insertAt := -1
	policyNames := map[string]bool{}
	if routing, ok := profile["routing"].(map[string]any); ok {
		if pols, ok := routing["policies"].([]any); ok {
			for _, raw := range pols {
				if m, ok := raw.(map[string]any); ok {
					if n, ok := m["name"].(string); ok && n != "" {
						policyNames[n] = true
					}
				}
			}
		}
		if n, ok := routing["fallbackName"].(string); ok && n != "" {
			policyNames[n] = true
		}
	}
	for i, raw := range cleaned {
		tag := outboundTag(raw)
		if policyNames[tag] {
			insertAt = i + 1
			continue
		}
		if insertAt < 0 {
			if m, ok := raw.(map[string]any); ok {
				if typ, _ := m["type"].(string); typ == "selector" || typ == "urltest" || typ == "loadbalance" {
					insertAt = i + 1
				}
			}
		}
	}
	if insertAt < 0 {
		insertAt = len(cleaned)
	}
	out := make([]any, 0, len(cleaned)+len(derived))
	out = append(out, cleaned[:insertAt]...)
	out = append(out, derived...)
	out = append(out, cleaned[insertAt:]...)
	cfg["outbounds"] = out
	return true
}

// UnlockRuleTargets 收集一份 sing-box 配置 route 规则里指向解锁派生组(__uf:)的目标序列。
func UnlockRuleTargets(cfg map[string]any) []string {
	out := []string{}
	route, _ := cfg["route"].(map[string]any)
	if route == nil {
		return out
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["outbound"].(string); ok && strings.HasPrefix(s, unlockfilter.DerivedPrefix) {
				out = append(out, s)
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(route["rules"])
	if final, ok := route["final"].(string); ok && strings.HasPrefix(final, unlockfilter.DerivedPrefix) {
		out = append(out, "final:"+final)
	}
	return out
}

// UnlockPolicyNames 返回档案里启用了 unlockFilter 的策略名集合。
func UnlockPolicyNames(profile map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, p := range unlockfilter.ParsePolicies(profile) {
		if p.Active() && p.Name != "" {
			out[p.Name] = true
		}
	}
	return out
}

// unlockRuleTargetsForPolicies 收集规则里指向解锁派生组或带 unlockFilter 策略名的目标序列。
func unlockRuleTargetsForPolicies(cfg map[string]any, names map[string]bool) []string {
	out := []string{}
	route, _ := cfg["route"].(map[string]any)
	if route == nil {
		return out
	}
	match := func(s string) bool {
		return strings.HasPrefix(s, unlockfilter.DerivedPrefix) || names[s]
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["outbound"].(string); ok && match(s) {
				out = append(out, s)
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(route["rules"])
	if final, ok := route["final"].(string); ok && match(final) {
		out = append(out, "final:"+final)
	}
	return out
}

// UnlockStructureChanged 判断新配置里解锁策略的规则目标结构相对已部署配置是否变化。
// 热应用(只换 outbounds)无法改 route.rules;只要涉及解锁策略/派生组的规则目标不同就需要重新部署。
func UnlockStructureChanged(deployed, fresh, profile map[string]any) bool {
	if UnlockRulesNeedRestart(deployed, fresh) {
		return true
	}
	names := UnlockPolicyNames(profile)
	if len(names) == 0 {
		return false
	}
	a := unlockRuleTargetsForPolicies(deployed, names)
	b := unlockRuleTargetsForPolicies(fresh, names)
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i] != b[i] {
			return true
		}
	}
	return false
}

// UnlockRulesNeedRestart 判断两份配置的解锁规则目标结构是否不同。
func UnlockRulesNeedRestart(deployed, fresh map[string]any) bool {
	a := UnlockRuleTargets(deployed)
	b := UnlockRuleTargets(fresh)
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i] != b[i] {
			return true
		}
	}
	return false
}
