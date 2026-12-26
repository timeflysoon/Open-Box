package singbox

import (
	"encoding/json"
	"strings"
	"time"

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

func normalizedGroupType(typ string) string {
	switch typ {
	case "url-test", "urltest":
		return "urltest"
	case "load-balance", "loadbalance":
		return "loadbalance"
	case "select", "selector":
		return "selector"
	case "failover":
		return "failover"
	}
	return typ
}

func rawGroupLanes(raw map[string]any) ([]map[string]any, map[string]bool) {
	out := []map[string]any{}
	manual := map[string]bool{}
	if raw == nil {
		return out, manual
	}
	switch list := raw["lanes"].(type) {
	case []any:
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
				id, _ := m["id"].(string)
				v, _ := m["manual"].(bool)
				manual[id] = v
			}
		}
	case []map[string]any:
		for _, m := range list {
			out = append(out, m)
			id, _ := m["id"].(string)
			v, _ := m["manual"].(bool)
			manual[id] = v
		}
	}
	return out, manual
}

// singboxUnlockResolver 根据 sing-box 配置里的已解析节点组与用户组元数据解析策略默认出口。
func singboxUnlockResolver(cfg map[string]any, groups []any, failovers []unlockfilter.FailoverState) unlockfilter.TargetResolver {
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
	nodeSet := map[string]bool{}
	for _, t := range configNodeTags(cfg) {
		nodeSet[t] = true
	}
	type meta struct {
		id, name, typ, kind string
		enabled             bool
	}
	metas := make([]meta, 0, len(groups))
	rawByName := map[string]map[string]any{}
	rawByID := map[string]map[string]any{}
	manualLanes := map[string]map[string]bool{}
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
		rawByName[mm.name] = m
		if mm.id != "" {
			rawByID[mm.id] = m
		}
		_, manualLanes[mm.name] = rawGroupLanes(m)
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
	failoverByTag := map[string]unlockfilter.FailoverState{}
	for _, st := range failovers {
		if st.Tag != "" {
			failoverByTag[st.Tag] = st
		}
		if st.ID != "" {
			if _, ok := failoverByTag[st.ID]; !ok {
				failoverByTag[st.ID] = st
			}
		}
	}
	directChildren := func(tag string) []string {
		m := byTag[tag]
		if m == nil {
			return nil
		}
		out := []string{}
		seen := map[string]bool{}
		add := func(s string) {
			if nodeSet[s] && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		switch members := m["outbounds"].(type) {
		case []any:
			for _, raw := range members {
				if s, ok := raw.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range members {
				add(s)
			}
		}
		return out
	}
	resolveMeta := func(mm meta) unlockfilter.TargetInfo {
		info := unlockfilter.TargetInfo{LogicalTarget: mm.name, GroupID: mm.id, GroupType: normalizedGroupType(mm.typ)}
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
		case "selector", "select":
			info.Kind = "manual"
			return info
		case "failover":
			raw := rawByName[mm.name]
			if raw == nil {
				raw = rawByID[mm.id]
			}
			rawLanes, manual := rawGroupLanes(raw)
			hasAuto := false
			for _, lr := range rawLanes {
				if !manual[laneIDOf(lr)] {
					hasAuto = true
					break
				}
			}
			if !hasAuto {
				info.Kind = "manual"
				return info
			}
			state, hasState := failoverByTag[mm.name]
			if !hasState && mm.id != "" {
				state, hasState = failoverByTag[mm.id]
			}
			info.Kind = "auto"
			info.GroupType = "failover"
			if hasState {
				if state.ID != "" {
					info.GroupID = state.ID
				}
				info.FailoverSettings = cloneAnyMap(state.Settings)
				for _, ln := range state.Lanes {
					valid := append([]string{}, ln.Valid...)
					origSub := ""
					if ln.SubTag != nil {
						origSub = *ln.SubTag
					}
					info.Lanes = append(info.Lanes, unlockfilter.FailoverLaneInfo{
						ID: ln.ID, Name: ln.Name, Icon: ln.Icon, Manual: manual[ln.ID],
						Valid: valid, OrigSubTag: origSub,
					})
				}
			} else {
				for i, lr := range rawLanes {
					id, name, icon := laneIDOf(lr), strOf(lr["name"]), strOf(lr["icon"])
					valid := []string{}
					seen := map[string]bool{}
					switch members := lr["members"].(type) {
					case []any:
						for _, rawM := range members {
							if s, ok := rawM.(string); ok && nodeSet[s] && !seen[s] {
								seen[s] = true
								valid = append(valid, s)
							}
						}
					case []string:
						for _, s := range members {
							if nodeSet[s] && !seen[s] {
								seen[s] = true
								valid = append(valid, s)
							}
						}
					}
					info.Lanes = append(info.Lanes, unlockfilter.FailoverLaneInfo{
						ID: id, Name: name, Icon: icon, Manual: manual[id], Valid: valid,
					})
					_ = i
				}
			}
			if info.GroupID == "" {
				info.GroupID = mm.name
			}
			return info
		case "urltest", "loadbalance", "url-test", "load-balance":
			info.Kind = "auto"
			info.Candidates = directChildren(mm.name)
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
				return unlockfilter.TargetInfo{Kind: "auto", LogicalTarget: t, GroupID: t, GroupType: typ, Candidates: directChildren(t)}
			}
		}
		// 未知 / 节点 tag:与 core 一致按内置直连兜底(上游 status=inactive_builtin, logicalTarget=直连)。
		return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: directName}
	}
}

func laneIDOf(m map[string]any) string {
	return strOf(m["id"])
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

func cloneAnyMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ApplyUnlockRouting 在已生成的 sing-box 配置上应用目标分流解锁派生组与规则改写。
// 语义对齐上游 v0.1.526:
//   - 所有启用且带 unlockFilter 的策略都有固定包装 selector __uf:p:<policyID>;
//   - 逻辑出口为内置(直连/拒绝)或手动 selector 组时 wrapper 直接回指策略自身(inactive_builtin / inactive_manual);
//   - 逻辑出口是自动组(urltest/loadbalance/failover)时,派生组 tag = __uf:<组 id>:<hash8>,成员为组内满足能力条件的节点;
//   - 没有匹配节点时 wrapper 指向 __uf:block(严格拒绝,不放行直连/未过滤出站);
//   - 同目标组 + 同能力指纹的多条策略复用同一派生组;
//   - 清理旧孤儿 __uf: 出站与引用它的规则。
func ApplyUnlockRouting(cfg map[string]any, profile map[string]any, groups []any, tokens map[string][]string, selections map[string]any) bool {
	changed, _, _, _, _ := ApplyUnlockRoutingWithMeta(cfg, profile, groups, tokens, selections, nil)
	return changed
}

// ApplyUnlockRoutingWithMeta 同 ApplyUnlockRouting,并返回写进 config.meta.json 的解锁派生元数据与合并后的 failover 计划。
func ApplyUnlockRoutingWithMeta(cfg map[string]any, profile map[string]any, groups []any, tokens map[string][]string, selections map[string]any, failovers any) (bool, map[string]any, map[string]any, string, any) {
	if cfg == nil {
		return false, nil, nil, "", failovers
	}
	changed := false
	nodeTags := configNodeTags(cfg)
	selected := map[string]string{}
	for k, v := range selections {
		if s, ok := v.(string); ok {
			selected[k] = s
		}
	}
	states := unlockfilter.ParseFailoverStates(failovers)
	plan := unlockfilter.Plan(profile, nodeTags, tokens, selected, singboxUnlockResolver(cfg, groups, states))
	targets := plan.Targets

	desiredTags := map[string]bool{}
	if plan.NeedBlock {
		desiredTags[unlockfilter.BlockTag] = true
	}
	for _, g := range plan.Groups {
		desiredTags[g.Tag] = true
		for _, sg := range g.SubGroups {
			desiredTags[sg.Tag] = true
		}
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

	if len(targets) == 0 && len(plan.Groups) == 0 && len(plan.Wrappers) == 0 {
		if changed {
			cfg["outbounds"] = cleaned
		}
		return changed, nil, nil, "", failovers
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
	if plan.NeedBlock {
		derived = append(derived, map[string]any{"type": "block", "tag": unlockfilter.BlockTag})
	}
	for _, g := range plan.Groups {
		if g.Failover != nil {
			for _, sg := range g.SubGroups {
				ob := map[string]any{}
				if sg.OrigSubTag != "" {
					if orig := baseByTag[sg.OrigSubTag]; orig != nil {
						for k, v := range orig {
							ob[k] = v
						}
					}
				}
				if len(ob) == 0 {
					fillFailoverSubGroup(ob, sg.Settings)
				}
				ob["type"] = "urltest"
				ob["tag"] = sg.Tag
				ob["outbounds"] = stringSliceAny(sg.Members)
				ob["interrupt_exist_connections"] = true
				derived = append(derived, ob)
			}
			derived = append(derived, map[string]any{
				"type": "selector", "tag": g.Tag, "outbounds": stringSliceAny(g.Members),
				"default": g.Default, "interrupt_exist_connections": true,
			})
			continue
		}
		members := stringSliceAny(g.Members)
		// 克隆原自动组(urltest/loadbalance)的类型与选项,只把成员换成满足解锁条件的节点。
		clone := map[string]any{}
		if base := baseByTag[g.BaseTag]; base != nil {
			for k, v := range base {
				clone[k] = v
			}
		} else {
			typ := g.Type
			if typ == "" {
				typ = "urltest"
			}
			clone["type"] = typ
			clone["url"] = "http://www.gstatic.com/generate_204"
			clone["interval"] = "300s"
			clone["tolerance"] = 100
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
	derivedMeta, bindingsMeta, effectiveHash := unlockfilter.BuildMetadata(plan)
	return true, derivedMeta, bindingsMeta, effectiveHash, mergeUnlockFailovers(failovers, plan)
}

func stringSliceAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}

func fillFailoverSubGroup(ob map[string]any, settings map[string]any) {
	url := strOf(settings["testUrl"])
	if url == "" {
		url = "http://www.gstatic.com/generate_204"
	}
	interval := strOf(settings["interval"])
	if interval == "" {
		interval = "300s"
	}
	tolerance := settings["tolerance"]
	if tolerance == nil {
		tolerance = 100
	}
	ob["url"] = url
	ob["interval"] = interval
	ob["tolerance"] = tolerance
	ob["idle_timeout"] = "12h"
	if dur, err := time.ParseDuration(interval); err == nil && dur > 12*time.Hour {
		ob["idle_timeout"] = interval
	}
	if es := strOf(settings["expectedStatus"]); es != "" {
		ob["expected_status"] = es
	}
}

func mergeUnlockFailovers(raw any, plan *unlockfilter.PlanResult) any {
	var existing []any
	if raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(b, &existing)
		}
	}
	filtered := make([]any, 0, len(existing)+len(plan.Groups))
	for _, item := range existing {
		m, _ := item.(map[string]any)
		if m == nil {
			filtered = append(filtered, item)
			continue
		}
		if tag, _ := m["tag"].(string); strings.HasPrefix(tag, unlockfilter.DerivedPrefix) {
			continue
		}
		filtered = append(filtered, item)
	}
	for _, g := range plan.Groups {
		if g.Failover == nil {
			continue
		}
		filtered = append(filtered, map[string]any{
			"id": g.Failover.ID, "tag": g.Failover.Tag, "derived": true,
			"sourceGroupId": g.Failover.SourceGroupID, "sourceGroupTag": g.Failover.SourceGroupTag,
			"lanes": g.Failover.Lanes, "rejectTag": g.Failover.RejectTag, "settings": g.Failover.Settings,
		})
	}
	if len(filtered) == 0 && raw == nil {
		return nil
	}
	return filtered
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
