package subs

import (
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// outboundOwners 收集会占用出站命名空间的所有者:出站名 -> 「类别「名字」」。
// 节点本身不算在内(节点之间重名由改名/去重处理)。
func (s *Service) outboundOwners() map[string]string {
	return s.outboundOwnersWith(s.st)
}

func (s *Service) outboundOwnersWith(st store.Backend) map[string]string {
	owners := map[string]string{}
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
	if prof := loadMapWith(st, "profile"); prof != nil {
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
	if raw := loadAnyWith(st, "groups"); raw != nil {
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
	return owners
}

// reservedNonNodeNames 对齐上游 526 configapi.reservedNonNodeNames:
// 非节点出站占用的名字集合(节点组、链式代理、目标分流/兜底、内置直连/拒绝)。
func (s *Service) reservedNonNodeNames() map[string]bool {
	return s.reservedNonNodeNamesWith(s.st)
}

func (s *Service) reservedNonNodeNamesWith(st store.Backend) map[string]bool {
	owners := s.outboundOwnersWith(st)
	out := make(map[string]bool, len(owners))
	for name := range owners {
		out[name] = true
	}
	return out
}

// nameConflict 对齐 526 的 outboundNameOwners/findNameConflicts:
// 节点之间重名由改名/去重自动加序号,不算冲突;节点名和链式代理、节点组、目标分流
// (站点集/兜底)或内置出站同名则拒绝保存/更新/刷新,并告诉用户是在这条订阅的
// 改名规则里改掉,还是给占用这个名字的出站改名。
// 只在能读到档案/节点组时检查,读不到就放行(不因为读失败挡住保存)。
func (s *Service) nameConflict(nodes []sub.Node, subName, action string) error {
	owners := s.outboundOwners()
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

func loadMapWith(st store.Backend, name string) map[string]any {
	var raw any
	if _, err := st.Load(name, &raw); err != nil {
		return nil
	}
	m, _ := raw.(map[string]any)
	return m
}

func loadAnyWith(st store.Backend, name string) any {
	var raw any
	if _, err := st.Load(name, &raw); err != nil {
		return nil
	}
	return raw
}
