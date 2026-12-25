package hotswap

// runtimeRouteCompareEqual 比较 route 除 rules / rule_set 之外是否一致,并要求 fresh 引用的每个
// rule_set 定义在 deployed 里都存在且未被改写。
//
// 为什么允许 rule_set 列表变化:停用订阅会改变 nativeBypass / 策略选择,使 core 重新生成的
// obflip-byp-* 规则集减少(只删不加);runtime.routeRules 热换代只换 rules、保留部署态
// rule_set,所以 fresh 的 rules 只要引用的定义在部署态都有,就是安全的。真正新增或改写了
// rule_set 定义时仍返回 false,交给重启。
func runtimeRouteCompareEqual(deployed, fresh any) bool {
	dm, dok := deployed.(map[string]any)
	fm, fok := fresh.(map[string]any)
	if !dok || !fok {
		return Canonical(deployed) == Canonical(fresh)
	}
	if Canonical(withoutKeys(dm, "rules", "rule_set")) != Canonical(withoutKeys(fm, "rules", "rule_set")) {
		return false
	}
	return freshRuleSetsCoveredByDeployed(dm, fm)
}

func freshRuleSetsCoveredByDeployed(deployed, fresh map[string]any) bool {
	freshList, _ := fresh["rule_set"].([]any)
	if len(freshList) == 0 {
		return true
	}
	depList, _ := deployed["rule_set"].([]any)
	index := make(map[string]string, len(depList))
	for _, e := range depList {
		m, _ := e.(map[string]any)
		if m == nil {
			continue
		}
		tag, _ := m["tag"].(string)
		if tag != "" {
			index[tag] = Canonical(m)
		}
	}
	for _, e := range freshList {
		m, _ := e.(map[string]any)
		if m == nil {
			return false
		}
		tag, _ := m["tag"].(string)
		if tag == "" {
			// 没有 tag 的条目无法按 tag 对应,要求完全一致
			if Canonical(m) != "" && !containsCanonical(depList, m) {
				return false
			}
			continue
		}
		want, ok := index[tag]
		if !ok || want != Canonical(m) {
			return false
		}
	}
	return true
}

func containsCanonical(list []any, target map[string]any) bool {
	t := Canonical(target)
	for _, e := range list {
		if Canonical(e) == t {
			return true
		}
	}
	return false
}

func withoutKeys(m map[string]any, keys ...string) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	skip := make(map[string]bool, len(keys))
	for _, k := range keys {
		skip[k] = true
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !skip[k] {
			out[k] = v
		}
	}
	return out
}

// stripInboundDerived 从 inbounds 副本里去掉随 nativeBypass / 入口旁路计划变化、但内核
// 在线换规则接口改不了的集合字段;其余入站字段仍逐项比较,真改 TUN / 监听 / 端口仍会拦。
func stripInboundDerived(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := make([]any, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			out[i] = item
			continue
		}
		cp := make(map[string]any, len(m))
		for k, x := range m {
			if k == "route_exclude_address_set" || k == "route_address_set" {
				continue
			}
			cp[k] = x
		}
		out[i] = cp
	}
	return out
}

func runtimeInboundsEqual(deployed, fresh any) bool {
	return Canonical(stripInboundDerived(deployed)) == Canonical(stripInboundDerived(fresh))
}
