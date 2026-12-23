package mihomo

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

func TestApplyUnlockRoutingMihomoFailClosedReuse(t *testing.T) {
	m := &GroupsModel{
		Groups: []map[string]any{
			{"name": "P1", "type": "select", "proxies": []any{"DIRECT", "所有-自动", "所有-手动"}},
			{"name": "P2", "type": "select", "proxies": []any{"DIRECT", "所有-自动", "所有-手动"}},
			{"name": "P3", "type": "select", "proxies": []any{"DIRECT", "所有-自动", "所有-手动"}},
			{"name": "PM", "type": "select", "proxies": []any{"DIRECT", "所有-手动"}},
			{"name": "所有-自动", "type": "url-test", "proxies": []any{"n1", "n2"}, "url": "http://www.gstatic.com/generate_204", "interval": 300},
			{"name": "所有-手动", "type": "select", "proxies": []any{"DIRECT", "n1", "n2"}},
			{"name": "__uf:dead", "type": "select", "proxies": []any{"n1"}},
		},
		Targets: map[string]string{"P1": "P1", "P2": "P2", "P3": "P3", "PM": "PM", "__uf:dead": "__uf:dead", "n1": "n1", "n2": "n2", "block": "REJECT", "direct": "DIRECT"},
		First:   map[string]string{},
	}
	metas := []map[string]any{
		{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
		{"id": "all-auto", "name": "所有-自动", "type": "urltest"},
		{"id": "all-manual", "name": "所有-手动", "type": "selector"},
		{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
	}
	proxies := []any{map[string]any{"name": "n1"}, map[string]any{"name": "n2"}}
	profile := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full", "chatgpt"}},
		map[string]any{"id": "2", "name": "P2", "default": "所有-自动", "unlockFilter": []any{"chatgpt", "netflix:full"}},
		map[string]any{"id": "3", "name": "P3", "default": "所有-自动", "unlockFilter": []any{"netflix:full", "chatgpt"}, "unlockFilterMode": "or"},
		map[string]any{"id": "4", "name": "PM", "default": "所有-手动", "unlockFilter": []any{"netflix:full"}},
	}}}
	tokens := map[string][]string{"n1": {"netflix:full", "chatgpt"}, "n2": {"netflix:full"}}
	if !applyUnlockRoutingMihomo(m, proxies, metas, profile, tokens, nil, "REJECT") {
		t.Fatalf("expected changed")
	}
	andTag := unlockfilter.DerivedTag("all-auto", []string{"chatgpt", "netflix:full"}, "and")
	orTag := unlockfilter.DerivedTag("all-auto", []string{"chatgpt", "netflix:full"}, "or")
	if !strings.HasPrefix(andTag, "__uf:all-auto:") {
		t.Fatalf("tag format wrong: %s", andTag)
	}
	if m.Targets["P1"] != "__uf:p:1" || m.Targets["P2"] != "__uf:p:2" || m.Targets["P3"] != "__uf:p:3" {
		t.Fatalf("targets = %+v", m.Targets)
	}
	if m.Targets["PM"] != "PM" {
		t.Fatalf("manual selector policy target must stay PM, got %q", m.Targets["PM"])
	}
	if _, has := m.Targets["__uf:dead"]; has {
		t.Fatalf("orphan target not cleaned")
	}
	groups := map[string]map[string]any{}
	for _, g := range m.Groups {
		name, _ := g["name"].(string)
		groups[name] = g
	}
	if _, has := groups["__uf:dead"]; has {
		t.Fatalf("orphan group not cleaned")
	}
	if groups["P1"] == nil {
		t.Fatalf("policy selector should remain")
	}
	andG := groups[andTag]
	if andG == nil || andG["type"] != "url-test" || andG["url"] != "http://www.gstatic.com/generate_204" || andG["interval"] != 300 {
		t.Fatalf("filtered group should clone base url-test options: %+v", andG)
	}
	ms := andG["proxies"].([]any)
	if len(ms) != 1 || ms[0] != "n1" {
		t.Fatalf("and members = %v", ms)
	}
	orG := groups[orTag]
	if len(orG["proxies"].([]any)) != 2 {
		t.Fatalf("or members = %v", orG["proxies"])
	}
	for _, w := range []struct{ name, filtered string }{{"__uf:p:1", andTag}, {"__uf:p:2", andTag}, {"__uf:p:3", orTag}} {
		wg := groups[w.name]
		if wg == nil || wg["type"] != "select" {
			t.Fatalf("wrapper %s missing: %+v", w.name, wg)
		}
		if wp := wg["proxies"].([]any); len(wp) != 1 || wp[0] != w.filtered {
			t.Fatalf("wrapper %s proxies wrong: %v", w.name, wp)
		}
	}
	if _, has := groups[unlockfilter.BlockTag]; has {
		t.Fatalf("matched config should not emit __uf:block group")
	}
	// 无匹配:策略 target 直接 __uf:block;不生成派生组。
	empty := &GroupsModel{Groups: []map[string]any{{"name": "P1", "type": "select", "proxies": []any{"DIRECT", "所有-自动"}}, {"name": "所有-自动", "type": "url-test", "proxies": []any{"n1"}}}, Targets: map[string]string{"P1": "P1", "n1": "n1", "block": "REJECT"}, First: map[string]string{}}
	applyUnlockRoutingMihomo(empty, []any{map[string]any{"name": "n1"}}, metas, map[string]any{"routing": map[string]any{"policies": []any{map[string]any{"name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}}}}}, map[string][]string{"n1": {"claude"}}, nil, "REJECT")
	if empty.Targets["P1"] != unlockfilter.BlockTag {
		t.Fatalf("blocked policy target = %q", empty.Targets["P1"])
	}
	seenBlock := false
	for _, g := range empty.Groups {
		name, _ := g["name"].(string)
		if strings.HasPrefix(name, "__uf:all-auto:") || strings.HasPrefix(name, "__uf:p:") {
			t.Fatalf("blocked policy should not emit derived/wrapper group: %s", name)
		}
		if name == unlockfilter.BlockTag {
			seenBlock = true
		}
	}
	if !seenBlock {
		t.Fatalf("blocked policy should emit __uf:block group")
	}
}
