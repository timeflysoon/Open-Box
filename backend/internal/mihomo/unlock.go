package mihomo

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

func parseMihomoFailovers(raw json.RawMessage) []unlockfilter.FailoverState {
	if len(raw) == 0 {
		return nil
	}
	var out []unlockfilter.FailoverState
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func normalizedMihomoGroupType(typ string) string {
	switch typ {
	case "select", "selector":
		return "selector"
	case "url-test", "urltest":
		return "urltest"
	case "load-balance", "loadbalance":
		return "loadbalance"
	case "failover":
		return "failover"
	}
	return typ
}

func rawLanesOf(raw map[string]any) ([]map[string]any, map[string]bool) {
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

// mihomoUnlockResolver 根据已解析的 GroupsModel 与用户组元数据解析策略默认出口。
func mihomoUnlockResolver(m *GroupsModel, metas []map[string]any, nodeNames map[string]bool) unlockfilter.TargetResolver {
	type meta struct {
		id, name, typ, kind string
		enabled             bool
	}
	ms := make([]meta, 0, len(metas))
	rawByName := map[string]map[string]any{}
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
		rawByName[mm.name] = g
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
	directChildren := func(name string) []string {
		g := groupMap[name]
		if g == nil {
			return nil
		}
		out := []string{}
		seen := map[string]bool{}
		add := func(s string) {
			if nodeNames[s] && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		switch list := g["proxies"].(type) {
		case []any:
			for _, raw := range list {
				if s, ok := raw.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range list {
				add(s)
			}
		}
		return out
	}
	failoverByTag := map[string]unlockfilter.FailoverState{}
	for _, st := range parseMihomoFailovers(m.Failover) {
		if st.Tag != "" {
			failoverByTag[st.Tag] = st
		}
		if st.ID != "" {
			if _, ok := failoverByTag[st.ID]; !ok {
				failoverByTag[st.ID] = st
			}
		}
	}
	resolveMeta := func(mm meta) unlockfilter.TargetInfo {
		info := unlockfilter.TargetInfo{LogicalTarget: mm.name, GroupID: mm.id, GroupType: normalizedMihomoGroupType(mm.typ)}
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
		case "failover":
			raw := rawByName[mm.name]
			rawLanes, manual := rawLanesOf(raw)
			hasAuto := false
			for _, lr := range rawLanes {
				id, _ := lr["id"].(string)
				if !manual[id] {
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
				info.FailoverSettings = cloneSettings(state.Settings)
				for _, ln := range state.Lanes {
					origSub := ""
					if ln.SubTag != nil {
						origSub = *ln.SubTag
					}
					info.Lanes = append(info.Lanes, unlockfilter.FailoverLaneInfo{
						ID: ln.ID, Name: ln.Name, Icon: ln.Icon, Manual: manual[ln.ID],
						Valid: append([]string{}, ln.Valid...), OrigSubTag: origSub,
					})
				}
			} else {
				for _, lr := range rawLanes {
					id, _ := lr["id"].(string)
					name, _ := lr["name"].(string)
					icon, _ := lr["icon"].(string)
					valid := []string{}
					seen := map[string]bool{}
					switch members := lr["members"].(type) {
					case []any:
						for _, rawM := range members {
							if s, ok := rawM.(string); ok && nodeNames[s] && !seen[s] {
								seen[s] = true
								valid = append(valid, s)
							}
						}
					case []string:
						for _, s := range members {
							if nodeNames[s] && !seen[s] {
								seen[s] = true
								valid = append(valid, s)
							}
						}
					}
					info.Lanes = append(info.Lanes, unlockfilter.FailoverLaneInfo{
						ID: id, Name: name, Icon: icon, Manual: manual[id], Valid: valid,
					})
				}
			}
			if info.GroupID == "" {
				info.GroupID = mm.name
			}
			return info
		case "urltest", "url-test", "loadbalance", "load-balance":
			info.Kind = "auto"
			info.Candidates = directChildren(mm.name)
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
			case "select", "selector":
				return unlockfilter.TargetInfo{Kind: "manual", LogicalTarget: t, GroupID: t}
			case "url-test", "urltest", "load-balance", "loadbalance":
				nt := normalizedMihomoGroupType(typ)
				return unlockfilter.TargetInfo{Kind: "auto", LogicalTarget: t, GroupID: t, GroupType: nt, Candidates: directChildren(t)}
			}
		}
		return unlockfilter.TargetInfo{Kind: "builtin", LogicalTarget: "直连"}
	}
}

func cloneSettings(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

// applyUnlockRoutingMihomo 把目标分流解锁派生组应用到 mihomo 的 GroupsModel:
//   - 移除旧的孤儿 __uf: 组与 target 映射;
//   - 每条启用策略都有固定包装 selector(__uf:p:<id>),inactive 回指策略自身;
//   - 自动组按解锁能力过滤成员,派生组 tag = __uf:<组 id>:<hash8>(同组同指纹复用);
//   - failover 自动组排除手动页签并生成派生 failover 计划;无匹配时 wrapper 指向 __uf:block;
//   - model.Targets[策略名] 改写为包装 selector,使规则、终端出口与目标覆写统一生效。
func applyUnlockRoutingMihomo(m *GroupsModel, proxies []any, metas []map[string]any, profile map[string]any, tokens map[string][]string, selections map[string]any, blockTag string) bool {
	changed, _, _, _ := applyUnlockRoutingMihomoWithMeta(m, proxies, metas, profile, tokens, selections, blockTag)
	return changed
}

func applyUnlockRoutingMihomoWithMeta(m *GroupsModel, proxies []any, metas []map[string]any, profile map[string]any, tokens map[string][]string, selections map[string]any, blockTag string) (bool, map[string]any, map[string]any, string) {
	if m == nil {
		return false, nil, nil, ""
	}
	nodeNames := make([]string, 0, len(proxies))
	nodeSet := map[string]bool{}
	for _, p := range proxies {
		pm, _ := p.(map[string]any)
		if pm == nil {
			continue
		}
		if name, _ := pm["name"].(string); name != "" {
			nodeNames = append(nodeNames, name)
			nodeSet[name] = true
		}
	}
	selected := map[string]string{}
	for k, v := range selections {
		if s, ok := v.(string); ok {
			selected[k] = s
		}
	}
	plan := unlockfilter.Plan(profile, nodeNames, tokens, selected, mihomoUnlockResolver(m, metas, nodeSet))
	if blockTag == "" {
		blockTag = "REJECT"
	}
	if m.Targets == nil {
		m.Targets = map[string]string{}
	}
	if m.First == nil {
		m.First = map[string]string{}
	}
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

	changed := false
	kept := make([]map[string]any, 0, len(m.Groups)+len(plan.Groups)+2)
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
	if len(plan.Targets) == 0 && len(plan.Groups) == 0 && len(plan.Wrappers) == 0 {
		if changed {
			m.Groups = kept
		}
		return changed, nil, nil, ""
	}

	groupMap := map[string]map[string]any{}
	for _, g := range kept {
		if n, _ := g["name"].(string); n != "" {
			groupMap[n] = g
		}
	}
	derived := make([]map[string]any, 0, len(plan.Groups)+len(plan.Wrappers)+4)
	if plan.NeedBlock {
		derived = append(derived, map[string]any{
			"name": unlockfilter.BlockTag, "type": "select", "hidden": true, "proxies": []any{blockTag},
		})
		m.Targets[unlockfilter.BlockTag] = unlockfilter.BlockTag
		m.First[unlockfilter.BlockTag] = blockTag
	}
	for _, g := range plan.Groups {
		if g.Failover != nil {
			for _, sg := range g.SubGroups {
				var clone map[string]any
				if sg.OrigSubTag != "" {
					if orig := groupMap[sg.OrigSubTag]; orig != nil {
						clone = map[string]any{}
						for k, v := range orig {
							clone[k] = v
						}
					}
				}
				if clone == nil {
					clone = map[string]any{"type": "url-test", "hidden": true}
					fillMihomoSubGroup(clone, sg.Settings, blockTag)
				}
				clone["name"] = sg.Tag
				clone["hidden"] = true
				clone["proxies"] = stringAny(sg.Members)
				delete(clone, "default")
				derived = append(derived, clone)
				m.Targets[sg.Tag] = sg.Tag
				if len(sg.Members) > 0 {
					m.First[sg.Tag] = sg.Members[0]
				}
			}
			selector := map[string]any{
				"name": g.Tag, "type": "select", "hidden": true, "proxies": stringAny(g.Members),
			}
			derived = append(derived, selector)
			m.Targets[g.Tag] = g.Tag
			if len(g.Members) > 0 {
				m.First[g.Tag] = g.Members[0]
			}
			continue
		}
		members := stringAny(g.Members)
		clone := map[string]any{}
		if base := groupMap[g.BaseTag]; base != nil {
			for k, v := range base {
				clone[k] = v
			}
		} else {
			typ := g.Type
			if typ == "urltest" || typ == "" {
				typ = "url-test"
				clone["url"] = "http://www.gstatic.com/generate_204"
				clone["tolerance"] = 100
				clone["interval"] = 300
			}
			clone["type"] = typ
		}
		clone["name"] = g.Tag
		clone["proxies"] = members
		clone["hidden"] = true
		delete(clone, "default")
		derived = append(derived, clone)
		m.Targets[g.Tag] = g.Tag
		if len(g.Members) > 0 {
			m.First[g.Tag] = g.Members[0]
		}
	}
	for _, w := range plan.Wrappers {
		derived = append(derived, map[string]any{
			"name": w.Tag, "type": "select", "hidden": true, "proxies": []any{w.FilteredTag},
		})
		m.Targets[w.Tag] = w.Tag
		m.First[w.Tag] = w.FilteredTag
	}
	if len(plan.Targets) > 0 || len(plan.Groups) > 0 || len(plan.Wrappers) > 0 {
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
	m.Groups = append(kept, derived...)
	m.Failover = mergeMihomoFailovers(m.Failover, plan)
	derivedMeta, bindingsMeta, effectiveHash := unlockfilter.BuildMetadata(plan)
	return true, derivedMeta, bindingsMeta, effectiveHash
}

func stringAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}

func secondsOfInterval(v any) any {
	s := ""
	if str, ok := v.(string); ok {
		s = str
	}
	if s != "" {
		if d, err := time.ParseDuration(s); err == nil && d >= time.Second && d%time.Second == 0 {
			return int(d / time.Second)
		}
	}
	return v
}

func fillMihomoSubGroup(ob map[string]any, settings map[string]any, blockTag string) {
	url := ""
	if s, ok := settings["testUrl"].(string); ok {
		url = s
	}
	if url == "" {
		url = "http://www.gstatic.com/generate_204"
	}
	interval := settings["interval"]
	if interval == nil {
		interval = "300s"
	}
	tol := settings["tolerance"]
	if tol == nil {
		tol = 100
	}
	ob["url"] = url
	ob["interval"] = secondsOfInterval(interval)
	ob["tolerance"] = tol
	ob["lazy"] = false
	ob["empty-fallback"] = blockTag
}

func mergeMihomoFailovers(raw json.RawMessage, plan *unlockfilter.PlanResult) json.RawMessage {
	existing := []any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &existing)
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
	if len(filtered) == 0 {
		return nil
	}
	b, err := json.Marshal(filtered)
	if err != nil {
		return raw
	}
	return b
}
