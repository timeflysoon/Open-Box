package subs

import (
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// nameConflict 对齐 526 的 outboundNameOwners/findNameConflicts:
// 节点之间重名由改名/去重自动加序号,不算冲突;节点名和链式代理、节点组、目标分流
// (站点集/兜底)或内置出站同名则拒绝保存/更新/刷新,并告诉用户是在这条订阅的
// 改名规则里改掉,还是给占用这个名字的出站改名。
// 只在能读到档案/节点组时检查,读不到就放行(不因为读失败挡住保存)。
func (s *Service) nameConflict(nodes []sub.Node, subName, action string) error {
	owners := map[string]string{} // 出站名 -> 「类别「名字」」
	addOwner := func(name, label string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, exists := owners[name]; !exists {
			owners[name] = fmt.Sprintf("%s「%s」", label, name)
		}
	}
	fallback := "其他"
	if prof := s.loadMap("profile"); prof != nil {
		if list, ok := prof["chainProxies"].([]any); ok {
			for _, it := range list {
				if m, ok := it.(map[string]any); ok {
					if en, has := m["enabled"].(bool); has && !en {
						continue
					}
					if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
						addOwner(name, "链式代理")
					}
				}
			}
		}
		if routing, ok := prof["routing"].(map[string]any); ok {
			if list, ok := routing["policies"].([]any); ok {
				for _, it := range list {
					if m, ok := it.(map[string]any); ok {
						if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
							addOwner(name, "目标分流")
						}
					}
				}
			}
			if fb, _ := routing["fallbackName"].(string); strings.TrimSpace(fb) != "" {
				fallback = strings.TrimSpace(fb)
			}
		}
	}
	addOwner(fallback, "兜底目标分流")
	if raw := s.loadAny("groups"); raw != nil {
		var list []any
		switch v := raw.(type) {
		case []any:
			list = v
		case map[string]any:
			list, _ = v["groups"].([]any)
		}
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
					addOwner(name, "节点组")
				}
			}
		}
	}
	// 内置直连 / 拒绝出站也占名字。
	addOwner("直连", "内置出口")
	addOwner("拒绝", "内置出口")

	for _, n := range nodes {
		owner, hit := owners[n.Tag]
		if !hit {
			continue
		}
		if action == "update" || action == "refresh" {
			return bad("更新后的节点「%s」和%s同名,这次更新没有保存(旧节点照用)。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字", n.Tag, owner, owner)
		}
		label := "订阅"
		if subName != "" {
			label = fmt.Sprintf("订阅「%s」", subName)
		}
		return bad("%s的节点「%s」和%s同名,没有保存。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字", label, n.Tag, owner, owner)
	}
	return nil
}

func (s *Service) loadMap(name string) map[string]any {
	var raw any
	if _, err := s.st.Load(name, &raw); err != nil {
		return nil
	}
	m, _ := raw.(map[string]any)
	return m
}

func (s *Service) loadAny(name string) any {
	var raw any
	if _, err := s.st.Load(name, &raw); err != nil {
		return nil
	}
	return raw
}
