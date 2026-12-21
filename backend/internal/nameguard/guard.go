// Package nameguard 检查出站名冲突:节点、链式代理、节点组、站点集、兜底在
// sing-box / mihomo 里是同一个命名空间,重名会让内核直接 FATAL。
//
// 订阅保存/刷新和节点组保存各自已有检查;这里补「单独保存站点集 / 链式代理」这条路径。
// 511 实测(与 462 saveNameError 的差别):
//   - 链式代理名撞节点 / 节点组(含内置出口)/ 站点集(含兜底)统一报一句:
//     「链式代理的名称「X」已被节点、节点组或站点集占用,请换一个」;
//   - 反过来,站点集叫成链式代理的名字 511 允许保存(不再拦),站点集撞节点组 / 兜底
//     由档案校验(routing.policies[].name ...)先报英文错误,这里不重复。
package nameguard

import (
	"fmt"
	"strings"
)

// Check 检查档案里这次要保存的链式代理,是否与节点名、节点组名(含内置出口)、
// 站点集名或兜底站点集重名。nodes / groups 读不到时传空即可,只做档案内部的检查。
func Check(profile map[string]any, nodeTags []string, groups []any) error {
	taken := map[string]bool{}
	for _, t := range nodeTags {
		if t = strings.TrimSpace(t); t != "" {
			taken[t] = true
		}
	}
	for _, it := range groups {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
			taken[strings.TrimSpace(name)] = true
		}
	}
	fallback := "其他"
	if routing, ok := profile["routing"].(map[string]any); ok {
		if list, ok := routing["policies"].([]any); ok {
			for _, it := range list {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
					taken[strings.TrimSpace(name)] = true
				}
			}
		}
		if name, _ := routing["fallbackName"].(string); strings.TrimSpace(name) != "" {
			fallback = strings.TrimSpace(name)
		}
	}
	taken[fallback] = true

	if list, ok := profile["chainProxies"].([]any); ok {
		for _, it := range list {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			if en, has := m["enabled"].(bool); has && !en {
				continue
			}
			name, _ := m["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if taken[name] {
				return fmt.Errorf("链式代理的名称「%s」已被节点、节点组或站点集占用,请换一个", name)
			}
		}
	}
	return nil
}
