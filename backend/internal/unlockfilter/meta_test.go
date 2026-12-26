package unlockfilter

import "testing"

func TestBuildMetadataMatchesUpstreamV526Hashes(t *testing.T) {
	nodes := []string{"🇯🇵日本03|流媒体解锁|AI", "🇨🇳台湾01|Google play|AI|移动优化"}
	profileActive := profileWith(map[string]any{
		"id": "policy-1788339689004", "name": "AI", "default": "所有-自动",
		"unlockFilter": []any{"chatgpt"},
	})
	resolve := func(string) TargetInfo {
		return TargetInfo{Kind: "auto", LogicalTarget: "所有-自动", GroupID: "all-auto", GroupType: "urltest", Candidates: nodes}
	}
	plan := Plan(profileActive, nodes, map[string][]string{nodes[0]: {"chatgpt"}, nodes[1]: {"chatgpt"}}, nil, resolve)
	derived, bindings, hash := BuildMetadata(plan)
	if hash != "64d6ff482bc020f5" {
		t.Fatalf("active unlockEffectiveHash = %s, want 64d6ff482bc020f5", hash)
	}
	entry, ok := derived["__uf:all-auto:6b0d6a9a"].(map[string]any)
	if !ok || entry["failClosed"] != false || entry["matchedCount"] != 2 || entry["sourceGroupType"] != "urltest" || entry["excludedManualLanes"] != false {
		t.Fatalf("active unlockDerived wrong: %+v", derived)
	}
	b, ok := bindings["AI"].(map[string]any)
	if !ok || b["compileStatus"] != "active" || b["effectiveOutbound"] != "__uf:all-auto:6b0d6a9a" || b["derivedTag"] != "__uf:all-auto:6b0d6a9a" || b["execTag"] != "__uf:p:policy-1788339689004" {
		t.Fatalf("active binding wrong: %+v", bindings)
	}

	profileBlocked := profileWith(map[string]any{
		"id": "policy-1788339689004", "name": "AI", "default": "所有-自动",
		"unlockFilter": []any{"4gtv"},
	})
	planBlocked := Plan(profileBlocked, nodes, nil, nil, resolve)
	derivedB, bindingsB, hashB := BuildMetadata(planBlocked)
	if hashB != "cc028ba8669e6828" {
		t.Fatalf("blocked unlockEffectiveHash = %s, want cc028ba8669e6828", hashB)
	}
	eb, ok := derivedB["__uf:all-auto:701d2b41"].(map[string]any)
	if !ok || eb["failClosed"] != true || eb["matchedCount"] != 0 {
		t.Fatalf("blocked unlockDerived wrong: %+v", derivedB)
	}
	bb, ok := bindingsB["AI"].(map[string]any)
	if !ok || bb["compileStatus"] != "blocked" || bb["effectiveOutbound"] != "__uf:block" || bb["derivedTag"] != "__uf:all-auto:701d2b41" {
		t.Fatalf("blocked binding wrong: %+v", bindingsB)
	}
}

func TestInactivePoliciesStillHaveBindingsAndPassThroughWrappers(t *testing.T) {
	prof := profileWith(
		map[string]any{"id": "m", "name": "Man", "default": "所有-手动", "unlockFilter": []any{"chatgpt"}},
		map[string]any{"id": "d", "name": "Dir", "default": "direct", "unlockFilter": []any{"chatgpt"}},
	)
	nodes := []string{"n1"}
	res := Plan(prof, nodes, map[string][]string{"n1": {"chatgpt"}}, nil, autoResolver("all-auto", nodes))
	derived, bindings, hash := BuildMetadata(res)
	if len(derived) != 0 || hash == "" {
		t.Fatalf("inactive-only metadata wrong: derived=%+v hash=%q", derived, hash)
	}
	m := bindings["Man"].(map[string]any)
	d := bindings["Dir"].(map[string]any)
	if m["compileStatus"] != "inactive_manual" || m["effectiveOutbound"] != "Man" || m["execTag"] != "__uf:p:m" {
		t.Fatalf("inactive manual binding = %+v", m)
	}
	if _, has := m["derivedTag"]; has {
		t.Fatalf("inactive manual binding must omit derivedTag: %+v", m)
	}
	if d["compileStatus"] != "inactive_builtin" || d["effectiveOutbound"] != "Dir" || d["execTag"] != "__uf:p:d" {
		t.Fatalf("inactive builtin binding = %+v", d)
	}
	if res.Targets["Man"] != "__uf:p:m" || res.Targets["Dir"] != "__uf:p:d" {
		t.Fatalf("inactive targets = %+v", res.Targets)
	}
}
