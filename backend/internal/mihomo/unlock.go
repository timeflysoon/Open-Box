package mihomo

import (
	"sort"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// mihomoUnlockResolver 根据已解析的 GroupsModel 与用户组元数据解析策略默认出口。
func mihomoUnlockResolver(m *GroupsModel, metas []map[string]any) unlockfilter.TargetResolver {
	type meta struct {
		id, name, typ, kind string
		enabled             bool
	}
	ms := make([]meta, 0, len(metas))
	for _, g := range metas {
		mm := meta{enabled: true}
		mm.id, _ = g["id"].(string)
		mm.name, _ = g["name"].(string)
		mm.typ, _ = g["type"].(string)
		mm.kind, _ = g["kind"].(string)
		if v, ok := g["enabled"].(bool); ok {
			mm.enabled = v
		}
		ms = append(ms, mm)
	}
	groupMap := map[string]map[string]any{}
	for _, g := range m.Groups {
		if n, _ := g["name"].(string); n != "" {
			groupMap[n] = g
		}
	}
	directTarget := "DIRECT"
	blockTarget := "REJECT"
	if m.Targets != nil {
		if v := m.Targets["direct"]; v != "" {
			directTarget = v
		}
		if v := m.Targets["block"]; v != "" {
			blockTarget = v
		}
	}
	var collect func(name string, seen map[string]bool) []string
	collect = func(name string, seen map[string]bool) []string {
		if name == "" || seen[name] || strings.HasPrefix(name, unlockfilter.DerivedPrefix) {
			return nil
		}
		seen[name] = true
		g := groupMap[name]
		if g == nil {
			// 真实节点(不是组、不是内置出站别名)。
			if name == directTarget || name == blockTarget || name == "DIRECT" || name == "REJECT" {
				return nil
			}
			return []string{name}
		}
		typ, _ := g["type"].(string)
		switch typ {
		case "select", "url-test", "load-balance", "fallback":
			out := []string{}
			switch list := g["proxies"].(type) {
			case []any:
				for _, raw := range list {
					if s, ok := raw.(string); ok {
						out = append(out, collect(s, seen)...)
					}
				}
			case []string:
				for _, s := range list {
					out = append(out, collect(s, seen)...)
				}
			}
			return out
		default:
			return nil
		}
	}
	resolveMeta := func(mm meta) unlockfilter.TargetInfo {
		info := unlockfilter.TargetInfo{LogicalTarget: mm.name, GroupID: mm.id}
		if !mm.enabled {
			info.Kind = "builtin"
			info.LogicalTarget = "直连"
			return info
		}
		switch mm.kind {
		case "direct":
			info.Kind, info.LogicalTarget = "builtin", "直连"
			if mm.name != "" {
				info.LogicalTarget = mm.name
			}
			return info
		case "block":
			info.Kind, info.LogicalTarget = "builtin", "拒绝"
			if mm.name != "" {
				info.LogicalTarget = mm.name
			}
			return info
		}
		switch mm.typ {
		case "selector", "select":
			info.Kind = "manual"
			return info
		case "urltest", "url-test", "loadbalance", "load-balance":
			info.Kind = "auto"
			info.Candidates = collect(mm.name, map[string]bool{})
			if info.GroupID == "" {
				info.GroupID = mm.name
			}
			return info
		}
		info.Kind = "builtin"
		info.LogicalTarget = "直连"
		return info
	}
	return func(target string) unlockfilter.TargetInfo {
		t := strings.TrimSpace(target)
		lower := strings.ToLower(t)
		if lower == "direct" || t == "直连" || t == directTarget || t == "DIRECT" {
			return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: "直连"}
		}
		if lower == "block" || t == "拒绝" || t == blockTarget || t == "REJECT" {
			return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: "拒绝"}
		}
		for _, mm := range ms {
			if mm.name == t || (mm.id != "" && mm.id == t) {
				return resolveMeta(mm)
			}
		}
		if lower == "proxy" {
			for _, mm := range ms {
				if mm.kind != "" || !mm.enabled {
					continue
				}
				return resolveMeta(mm)
			}
		}
		if g := groupMap[t]; g != nil {
			typ, _ := g["type"].(string)
			switch typ {
			case "select":
				return unlockfilter.TargetInfo{Kind: "manual", LogicalTarget: t, GroupID: t}
			case "url-test", "load-balance":
				return unlockfilter.TargetInfo{Kind: "auto", LogicalTarget: t, GroupID: t, Candidates: collect(t, map[string]bool{})}
			}
		}
		return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: "直连"}
	}
}

// applyUnlockRoutingMihomo 把目标分流解锁派生组应用到 mihomo 的 GroupsModel:
//   - 移除旧的孤儿 __uf: 组与 target 映射;
//   - 逻辑出口为内置/手动 selector 组的策略保持不变(inactive_builtin / inactive_manual);
//   - 自动组按解锁能力过滤成员,派生组 tag = __uf:<组 id>:<hash8>(同组同指纹复用);
//   - 无匹配节点时策略 target 直接改指 __uf:block(内部 select 组,唯一成员 blockTag/REJECT);
//   - model.Targets[策略名] 改写为派生组/block,使规则、终端出口与目标覆写统一生效。
func applyUnlockRoutingMihomo(m *GroupsModel, proxies []any, metas []map[string]any, profile map[string]any, tokens map[string][]string, selections map[string]any, blockTag string) bool {
	if m == nil {
		return false
	}
	nodeNames := make([]string, 0, len(proxies))
	for _, p := range proxies {
		pm, _ := p.(map[string]any)
		if pm == nil {
			continue
		}
		if name, _ := pm["name"].(string); name != "" {
			nodeNames = append(nodeNames, name)
		}
	}
	selected := map[string]string{}
	for k, v := range selections {
		if s, ok := v.(string); ok {
			selected[k] = s
		}
	}
	plan := unlockfilter.Plan(profile, nodeNames, tokens, selected, mihomoUnlockResolver(m, metas))
	if blockTag == "" {
		blockTag = "REJECT"
	}
	if m.Targets == nil {
		m.Targets = map[string]string{}
	}
	desiredTags := map[string]bool{}
	wantBlock := false
	for _, target := range plan.Targets {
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

	changed := false
	kept := make([]map[string]any, 0, len(m.Groups)+len(plan.Groups)+1)
	for _, g := range m.Groups {
		name, _ := g["name"].(string)
		if strings.HasPrefix(name, unlockfilter.DerivedPrefix) {
			changed = true
			continue
		}
		kept = append(kept, g)
	}
	for k := range m.Targets {
		if strings.HasPrefix(k, unlockfilter.DerivedPrefix) {
			delete(m.Targets, k)
			changed = true
		}
	}
	// 旧策略名映射可能指向旧派生组:重置回策略名,下面按新 plan 重新指向。
	resetPrev := func(policyName string) {
		if policyName == "" {
			return
		}
		if v, has := m.Targets[policyName]; has && strings.HasPrefix(v, unlockfilter.DerivedPrefix) {
			m.Targets[policyName] = policyName
			changed = true
		}
	}
	if routing, ok := profile["routing"].(map[string]any); ok {
		if pols, ok := routing["policies"].([]any); ok {
			for _, raw := range pols {
				pm, _ := raw.(map[string]any)
				if pm == nil {
					continue
				}
				if name, _ := pm["name"].(string); name != "" {
					resetPrev(name)
				}
			}
		}
	}

	if len(plan.Targets) == 0 && len(plan.Groups) == 0 {
		if changed {
			m.Groups = kept
		}
		return changed
	}

	groupMap := map[string]map[string]any{}
	for _, g := range kept {
		if n, _ := g["name"].(string); n != "" {
			groupMap[n] = g
		}
	}
	derived := make([]map[string]any, 0, len(plan.Groups)+len(plan.Wrappers)+1)
	if wantBlock {
		derived = append(derived, map[string]any{
			"name": unlockfilter.BlockTag, "type": "select", "proxies": []any{blockTag},
		})
		m.Targets[unlockfilter.BlockTag] = unlockfilter.BlockTag
	}
	for _, g := range plan.Groups {
		members := make([]any, 0, len(g.Members))
		for _, mem := range g.Members {
			members = append(members, mem)
		}
		clone := map[string]any{}
		if base := groupMap[g.BaseTag]; base != nil {
			for k, v := range base {
				clone[k] = v
			}
		} else {
			clone["type"] = "select"
		}
		clone["name"] = g.Tag
		clone["proxies"] = members
		derived = append(derived, clone)
		m.Targets[g.Tag] = g.Tag
	}
	for _, w := range plan.Wrappers {
		derived = append(derived, map[string]any{
			"name": w.Tag, "type": "select", "proxies": []any{w.FilteredTag},
		})
		m.Targets[w.Tag] = w.Tag
	}
	if len(plan.Targets) > 0 || len(plan.Groups) > 0 {
		if len(plan.Groups) == 0 && len(plan.Wrappers) == 0 {
			changed = true
		}
	}
	for pname, target := range plan.Targets {
		if m.Targets[pname] != target {
			m.Targets[pname] = target
			changed = true
		}
	}
	sort.SliceStable(derived, func(i, j int) bool {
		return strOf(derived[i]["name"]) < strOf(derived[j]["name"])
	})
	m.Groups = append(kept, derived...)
	return true
}
