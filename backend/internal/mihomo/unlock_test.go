package mihomo

import (
	"encoding/json"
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
	if m.Targets["PM"] != "__uf:p:4" {
		t.Fatalf("manual selector policy target should point to pass-through wrapper, got %q", m.Targets["PM"])
	}
	if _, has := m.Targets["__uf:dead"]; has {
		t.Fatalf("orphan target not cleaned")
	}
	groups := map[string]map[string]any{}
	for _, g := range m.Groups {
		name, _ := g["name"].(string)
		groups[name] = g
	}
	if pmw := groups["__uf:p:4"]; pmw == nil || pmw["type"] != "select" || pmw["hidden"] != true || len(pmw["proxies"].([]any)) != 1 || pmw["proxies"].([]any)[0] != "PM" {
		t.Fatalf("manual wrapper wrong: %+v", pmw)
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
	// 无匹配:策略 target 仍是包装 selector(成员指向 __uf:block);不生成派生组。
	empty := &GroupsModel{Groups: []map[string]any{{"name": "P1", "type": "select", "proxies": []any{"DIRECT", "所有-自动"}}, {"name": "所有-自动", "type": "url-test", "proxies": []any{"n1"}}}, Targets: map[string]string{"P1": "P1", "n1": "n1", "block": "REJECT"}, First: map[string]string{}}
	applyUnlockRoutingMihomo(empty, []any{map[string]any{"name": "n1"}}, metas, map[string]any{"routing": map[string]any{"policies": []any{map[string]any{"name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}}}}}, map[string][]string{"n1": {"claude"}}, nil, "REJECT")
	if empty.Targets["P1"] != "__uf:p:P1" {
		t.Fatalf("blocked policy target = %q", empty.Targets["P1"])
	}
	seenBlock := false
	seenWrapper := false
	for _, g := range empty.Groups {
		name, _ := g["name"].(string)
		if strings.HasPrefix(name, "__uf:all-auto:") {
			t.Fatalf("blocked policy should not emit derived group: %s", name)
		}
		if name == "__uf:p:P1" {
			seenWrapper = true
			proxies, _ := g["proxies"].([]any)
			if g["type"] != "select" || len(proxies) != 1 || proxies[0] != unlockfilter.BlockTag {
				t.Fatalf("blocked wrapper wrong: %+v", g)
			}
		}
		if name == unlockfilter.BlockTag {
			seenBlock = true
		}
	}
	if !seenBlock || !seenWrapper {
		t.Fatalf("blocked policy should emit __uf:block and wrapper selector: block=%v wrapper=%v", seenBlock, seenWrapper)
	}
}

func TestApplyUnlockRoutingMihomoFailoverDerived(t *testing.T) {
	failoverRaw := json.RawMessage(`[{"id":"fo1","tag":"主备自动","rejectTag":"REJECT","lanes":[{"id":"l1","name":"主线","members":["n1","n2","n3"],"valid":["n1","n2","n3"],"mode":"urltest","subTag":"__fo:fo1:l1"},{"id":"l2","name":"手动","members":["n1"],"valid":["n1"],"mode":"single","ref":"n1"},{"id":"l3","name":"备用","members":["n4"],"valid":["n4"],"mode":"single","ref":"n4"}],"settings":{"interval":"300s","intervalMs":300000,"tolerance":100,"testUrl":"http://www.gstatic.com/generate_204","timeoutMs":5000,"failureThreshold":2,"restorePrimary":true,"recoveryHoldMs":60000}}]`)
	m := &GroupsModel{
		Groups: []map[string]any{
			{"name": "P1", "type": "select", "proxies": []any{"DIRECT", "主备自动"}},
			{"name": "主备自动", "type": "select", "proxies": []any{"__fo:fo1:l1", "n4", "REJECT"}},
			{"name": "__fo:fo1:l1", "type": "url-test", "proxies": []any{"n1", "n2", "n3"}, "url": "http://www.gstatic.com/generate_204", "interval": 300, "tolerance": 100},
		},
		Targets:  map[string]string{"P1": "P1", "主备自动": "主备自动", "__fo:fo1:l1": "__fo:fo1:l1", "direct": "DIRECT", "block": "REJECT", "n1": "n1", "n2": "n2", "n3": "n3", "n4": "n4"},
		First:    map[string]string{},
		Failover: failoverRaw,
	}
	metas := []map[string]any{
		{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
		{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
		{"id": "fo1", "name": "主备自动", "type": "failover", "lanes": []any{
			map[string]any{"id": "l1", "name": "主线", "members": []any{"n1", "n2", "n3"}},
			map[string]any{"id": "l2", "name": "手动", "members": []any{"n1"}, "manual": true},
			map[string]any{"id": "l3", "name": "备用", "members": []any{"n4"}},
		}},
	}
	proxies := []any{map[string]any{"name": "n1"}, map[string]any{"name": "n2"}, map[string]any{"name": "n3"}, map[string]any{"name": "n4"}}
	profile := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "ai", "name": "P1", "default": "主备自动", "unlockFilter": []any{"chatgpt"}},
	}}}
	changed, derived, bindings, hash := applyUnlockRoutingMihomoWithMeta(m, proxies, metas, profile,
		map[string][]string{"n1": {"chatgpt"}, "n2": {"claude"}, "n3": {"chatgpt"}, "n4": {"claude"}}, nil, "REJECT")
	if !changed || hash == "" {
		t.Fatalf("changed=%v hash=%q", changed, hash)
	}
	tag := unlockfilter.DerivedTag("fo1", []string{"chatgpt"}, "and")
	if m.Targets["P1"] != "__uf:p:ai" {
		t.Fatalf("P1 target = %q", m.Targets["P1"])
	}
	groups := map[string]map[string]any{}
	for _, g := range m.Groups {
		groups[g["name"].(string)] = g
	}
	sub := groups[tag+":l1"]
	if sub == nil || sub["type"] != "url-test" || sub["hidden"] != true || len(sub["proxies"].([]any)) != 2 || sub["proxies"].([]any)[0] != "n1" || sub["proxies"].([]any)[1] != "n3" {
		t.Fatalf("derived lane subgroup wrong: %+v", sub)
	}
	der := groups[tag]
	if der == nil || der["type"] != "select" || der["hidden"] != true || len(der["proxies"].([]any)) != 2 || der["proxies"].([]any)[0] != tag+":l1" || der["proxies"].([]any)[1] != unlockfilter.BlockTag {
		t.Fatalf("derived failover selector wrong: %+v", der)
	}
	block := groups[unlockfilter.BlockTag]
	if block == nil || block["type"] != "select" || block["hidden"] != true || block["proxies"].([]any)[0] != "REJECT" {
		t.Fatalf("block group wrong: %+v", block)
	}
	wrapper := groups["__uf:p:ai"]
	if wrapper == nil || wrapper["hidden"] != true || wrapper["proxies"].([]any)[0] != tag {
		t.Fatalf("wrapper wrong: %+v", wrapper)
	}
	if m.First[wrapperTagForTest("ai")] == "" || m.First[tag] == "" {
		t.Fatalf("first entries missing: %+v", m.First)
	}
	if derived[tag].(map[string]any)["excludedManualLanes"] != true {
		t.Fatalf("derived meta wrong: %+v", derived[tag])
	}
	if bindings["P1"].(map[string]any)["derivedTag"] != tag {
		t.Fatalf("bindings wrong: %+v", bindings)
	}
	var fos []map[string]any
	if err := json.Unmarshal(m.Failover, &fos); err != nil || len(fos) != 2 {
		t.Fatalf("failover raw = %s err=%v", m.Failover, err)
	}
	found := false
	for _, fm := range fos {
		if fm["tag"] == tag {
			found = true
			if fm["derived"] != true || fm["sourceGroupId"] != "fo1" || fm["rejectTag"] != unlockfilter.BlockTag || len(fm["lanes"].([]any)) != 2 {
				t.Fatalf("derived failover def wrong: %+v", fm)
			}
		}
	}
	if !found {
		t.Fatalf("derived failover missing: %+v", fos)
	}
}

func wrapperTagForTest(id string) string { return unlockfilter.DerivedPrefix + "p:" + id }
