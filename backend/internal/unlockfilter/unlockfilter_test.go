package unlockfilter

import "testing"

func profileWith(policies ...map[string]any) map[string]any {
	pols := make([]any, len(policies))
	for i, p := range policies {
		pols[i] = p
	}
	return map[string]any{"routing": map[string]any{"policies": pols}}
}

func autoResolver(groupID string, nodes []string) TargetResolver {
	return func(target string) TargetInfo {
		if target == "direct" || target == "直连" {
			return TargetInfo{Kind: "builtin", LogicalTarget: "直连"}
		}
		if target == "所有-手动" {
			return TargetInfo{Kind: "manual", LogicalTarget: "所有-手动", GroupID: "all-manual"}
		}
		return TargetInfo{Kind: "auto", LogicalTarget: "所有-自动", GroupID: groupID, Candidates: nodes}
	}
}

func TestPlanFailClosedReuseAndModes(t *testing.T) {
	prof := profileWith(
		map[string]any{"id": "a", "name": "Netflix", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}, "unlockFilterMode": "and"},
		map[string]any{"id": "b", "name": "Netflix2", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}},
		map[string]any{"id": "c", "name": "AI", "default": "所有-自动", "unlockFilter": []any{"chatgpt", "claude"}, "unlockFilterMode": "or"},
		map[string]any{"id": "d", "name": "Man", "default": "所有-手动", "unlockFilter": []any{"chatgpt"}},
		map[string]any{"id": "e", "name": "Dir", "default": "direct", "unlockFilter": []any{"chatgpt"}},
	)
	nodes := []string{"n1", "n2", "n3"}
	tokens := map[string][]string{
		"n1": {"netflix:full", "chatgpt"},
		"n2": {"claude"},
		"n3": {"netflix:full", "claude"},
	}
	res := Plan(prof, nodes, tokens, nil, autoResolver("all-auto", nodes))
	if len(res.Groups) != 2 {
		t.Fatalf("want 2 derived groups, got %d: %+v", len(res.Groups), res.Groups)
	}
	byMode := map[string]Group{}
	for _, g := range res.Groups {
		byMode[g.Mode] = g
	}
	andTag := "all-auto:" + Hash8([]string{"netflix:full"}, "and")
	wantAnd := DerivedPrefix + andTag
	and := byMode["and"]
	if and.Tag != wantAnd || len(and.PolicyNames) != 2 || len(and.Members) != 2 || and.Members[0] != "n1" || and.Members[1] != "n3" {
		t.Fatalf("and group wrong: %+v wantTag=%s", and, wantAnd)
	}
	or := byMode["or"]
	if len(or.Members) != 3 || or.Tag != DerivedTag("all-auto", []string{"claude", "chatgpt"}, "or") {
		t.Fatalf("or group wrong: %+v", or)
	}
	if res.Targets["Netflix"] != DerivedPrefix+"p:a" || res.Targets["Netflix2"] != DerivedPrefix+"p:b" || res.Targets["AI"] != DerivedPrefix+"p:c" {
		t.Fatalf("targets wrong: %+v", res.Targets)
	}
	if len(res.Wrappers) != 3 || res.Wrappers[0].FilteredTag != wantAnd || res.Policies[0].EffectiveOutbound != wantAnd {
		t.Fatalf("wrappers/effective wrong: %+v %+v", res.Wrappers, res.Policies[0])
	}
	if _, has := res.Targets["Man"]; has {
		t.Fatalf("manual target should be inactive and not rewritten")
	}
	if _, has := res.Targets["Dir"]; has {
		t.Fatalf("builtin target should be inactive and not rewritten")
	}
	// netflix:full 同时满足 netflix:originals(上游实测同一批节点)。
	orig := Plan(profileWith(map[string]any{"name": "O", "default": "所有-自动", "unlockFilter": []any{"netflix:originals"}}), nodes, tokens, nil, autoResolver("all-auto", nodes))
	if orig.Policies[0].Matched == nil || len(orig.Policies[0].Matched) != 2 {
		t.Fatalf("originals should match full nodes: %+v", orig.Policies[0])
	}
	// 无匹配时目标直接是 __uf:block,不生成派生组。
	empty := Plan(profileWith(map[string]any{"name": "Empty", "default": "所有-自动", "unlockFilter": []any{"4gtv", "netflix:full"}, "unlockFilterMode": "and"}), nodes, tokens, nil, autoResolver("all-auto", nodes))
	if len(empty.Groups) != 0 || empty.Targets["Empty"] != BlockTag {
		t.Fatalf("blocked plan wrong: %+v", empty)
	}
	if empty.Policies[0].Kind != "active" || empty.Policies[0].EffectiveOutbound != BlockTag || len(empty.Policies[0].Candidates) != 3 {
		t.Fatalf("blocked policy outcome wrong: %+v", empty.Policies[0])
	}
	// 无 token 的当前节点不匹配(改名不继承时),不会回落到直连。
	none := Plan(prof, []string{"n4"}, map[string][]string{"old-name": {"netflix:full", "claude"}}, nil, autoResolver("all-auto", []string{"n4"}))
	for name, target := range none.Targets {
		if target != BlockTag {
			t.Fatalf("%s target = %q, want %s", name, target, BlockTag)
		}
	}
}

func TestHashMatchesUpstreamAndModeCaseInsensitive(t *testing.T) {
	if got := Hash8([]string{"netflix:full"}, "and"); got != "fa2e2e83" {
		t.Fatalf("and hash = %s, want fa2e2e83 (upstream .5)", got)
	}
	if got := Hash8([]string{"netflix:originals"}, "AND"); got != "efe8db77" {
		t.Fatalf("originals hash = %s, want efe8db77", got)
	}
	if got := Hash8([]string{"netflix:full", "4gtv"}, "and"); got != "0ebee23f" {
		t.Fatalf("multi and hash = %s, want 0ebee23f (sorted array)", got)
	}
	if got := Hash8([]string{"netflix:full"}, "or"); got != "d59b6261" {
		t.Fatalf("single or hash = %s, want d59b6261 (upstream .5)", got)
	}
	if got := Hash8([]string{"4gtv", "netflix:full"}, "or"); got != "7486f4ce" {
		t.Fatalf("multi or hash = %s, want 7486f4ce (upstream .5)", got)
	}
	if Hash8([]string{"netflix:full"}, "and") == Hash8([]string{"netflix:full"}, "or") {
		t.Fatalf("and/or hash must differ")
	}
}

func TestParsePoliciesIgnoresEmptyUnknownAndSorts(t *testing.T) {
	prof := profileWith(
		map[string]any{"name": "off", "enabled": false, "default": "所有-自动", "unlockFilter": []any{"netflix:full"}},
		map[string]any{"name": "empty", "default": "所有-自动", "unlockFilter": []any{}},
		map[string]any{"name": "bad", "default": "所有-自动", "unlockFilter": []any{"unknown"}},
		map[string]any{"name": "ok", "default": "所有-自动", "unlockFilter": []any{"Netflix:Full", " CHATGPT ", "netflix:full"}, "unlockFilterMode": "OR"},
	)
	ps := ParsePolicies(prof)
	if len(ps) != 2 {
		t.Fatalf("ParsePolicies should drop empty/unknown filters: %+v", ps)
	}
	active := 0
	for _, p := range ps {
		if p.Active() {
			active++
			if p.Name != "ok" || p.Mode != "or" || len(p.Required) != 2 || p.Required[0] != "chatgpt" || p.Required[1] != "netflix:full" {
				t.Fatalf("active policy wrong: %+v", p)
			}
		}
	}
	if active != 1 {
		t.Fatalf("want 1 active policy, got %d", active)
	}
}
