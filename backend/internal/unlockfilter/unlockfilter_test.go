package unlockfilter

import (
	"strings"
	"testing"
)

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
	if len(res.Wrappers) != 5 || res.Wrappers[0].FilteredTag != wantAnd || res.Policies[0].EffectiveOutbound != wantAnd {
		t.Fatalf("wrappers/effective wrong: %+v %+v", res.Wrappers, res.Policies[0])
	}
	if res.Targets["Man"] != DerivedPrefix+"p:d" || res.Wrappers[3].FilteredTag != "Man" {
		t.Fatalf("manual target should point to pass-through wrapper: %+v %+v", res.Targets, res.Wrappers)
	}
	if res.Targets["Dir"] != DerivedPrefix+"p:e" || res.Wrappers[4].FilteredTag != "Dir" {
		t.Fatalf("builtin target should point to pass-through wrapper: %+v %+v", res.Targets, res.Wrappers)
	}
	if res.Policies[3].Kind != "inactive_manual" || res.Policies[4].Kind != "inactive_builtin" {
		t.Fatalf("inactive policy kinds wrong: %+v %+v", res.Policies[3], res.Policies[4])
	}
	// netflix:full 同时满足 netflix:originals(上游实测同一批节点)。
	orig := Plan(profileWith(map[string]any{"name": "O", "default": "所有-自动", "unlockFilter": []any{"netflix:originals"}}), nodes, tokens, nil, autoResolver("all-auto", nodes))
	if orig.Policies[0].Matched == nil || len(orig.Policies[0].Matched) != 2 {
		t.Fatalf("originals should match full nodes: %+v", orig.Policies[0])
	}
	// 无匹配时仍生成包装 selector(成员指向 __uf:block),不生成派生组。
	empty := Plan(profileWith(map[string]any{"name": "Empty", "default": "所有-自动", "unlockFilter": []any{"4gtv", "netflix:full"}, "unlockFilterMode": "and"}), nodes, tokens, nil, autoResolver("all-auto", nodes))
	if len(empty.Groups) != 0 || empty.Targets["Empty"] != "__uf:p:Empty" {
		t.Fatalf("blocked plan wrong: %+v", empty)
	}
	if len(empty.Wrappers) != 1 || empty.Wrappers[0].Tag != "__uf:p:Empty" || empty.Wrappers[0].FilteredTag != BlockTag {
		t.Fatalf("blocked wrapper wrong: %+v", empty.Wrappers)
	}
	if empty.Policies[0].Kind != "active" || empty.Policies[0].EffectiveOutbound != BlockTag || empty.Policies[0].DerivedTag == "" || len(empty.Policies[0].Candidates) != 3 {
		t.Fatalf("blocked policy outcome wrong: %+v", empty.Policies[0])
	}
	// 无 token 的当前节点不匹配(改名不继承时),不会回落到直连。
	none := Plan(prof, []string{"n4"}, map[string][]string{"old-name": {"netflix:full", "claude"}}, nil, autoResolver("all-auto", []string{"n4"}))
	for name, target := range none.Targets {
		if !strings.HasPrefix(target, "__uf:p:") {
			t.Fatalf("%s target = %q, want wrapper selector", name, target)
		}
	}
	for _, pp := range none.Policies {
		if pp.Kind == "active" && pp.EffectiveOutbound != BlockTag {
			t.Fatalf("%s effective outbound = %q, want %s", pp.Policy.Name, pp.EffectiveOutbound, BlockTag)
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

func TestPlanFailoverDerivedStripsManualLanes(t *testing.T) {
	prof := profileWith(map[string]any{"id": "ai", "name": "AI", "default": "主备自动", "unlockFilter": []any{"chatgpt"}})
	nodes := []string{"n1", "n2", "n3", "n4"}
	resolve := func(string) TargetInfo {
		return TargetInfo{
			Kind: "auto", LogicalTarget: "主备自动", GroupID: "fo1", GroupType: "failover",
			Lanes: []FailoverLaneInfo{
				{ID: "l1", Name: "主线", Manual: false, Valid: []string{"n1", "n2", "n3"}, OrigSubTag: "__fo:fo1:l1"},
				{ID: "l2", Name: "手动", Manual: true, Valid: []string{"n1"}},
				{ID: "l3", Name: "备用", Manual: false, Valid: []string{"n4"}},
			},
			FailoverSettings: map[string]any{"testUrl": "http://www.gstatic.com/generate_204", "interval": "300s", "tolerance": 100, "timeoutMs": 5000},
		}
	}
	plan := Plan(prof, nodes, map[string][]string{"n1": {"chatgpt"}, "n2": {"claude"}, "n3": {"chatgpt"}}, nil, resolve)
	if len(plan.Policies) != 1 || plan.Policies[0].Kind != "active" {
		t.Fatalf("policies = %+v", plan.Policies)
	}
	pp := plan.Policies[0]
	if !pp.ExcludedManualLanes || len(pp.Matched) != 2 || len(pp.Candidates) != 4 {
		t.Fatalf("failover policy plan wrong: %+v", pp)
	}
	if !plan.NeedBlock || len(plan.Groups) != 1 {
		t.Fatalf("plan failover groups wrong: %+v", plan)
	}
	g := plan.Groups[0]
	if g.Failover == nil || g.Type != "failover" || len(g.SubGroups) != 1 {
		t.Fatalf("group failover wrong: %+v", g)
	}
	if g.SubGroups[0].Tag != g.Tag+":l1" || len(g.SubGroups[0].Members) != 2 || g.SubGroups[0].OrigSubTag != "__fo:fo1:l1" {
		t.Fatalf("subgroup wrong: %+v", g.SubGroups[0])
	}
	if len(g.Members) != 2 || g.Members[0] != g.Tag+":l1" || g.Members[1] != BlockTag {
		t.Fatalf("derived failover selector outbounds = %v", g.Members)
	}
	if g.Failover.RejectTag != BlockTag || len(g.Failover.Lanes) != 2 || g.Failover.SourceGroupID != "fo1" || g.Failover.SourceGroupTag != "主备自动" {
		t.Fatalf("failover def wrong: %+v", g.Failover)
	}
	lane0 := g.Failover.Lanes[0]
	if lane0["mode"] != "urltest" || lane0["subTag"] != g.Tag+":l1" {
		t.Fatalf("lane0 = %+v", lane0)
	}
	lane1 := g.Failover.Lanes[1]
	if lane1["id"] != "l3" || lane1["mode"] != "empty" || lane1["ref"] != nil {
		t.Fatalf("lane1 = %+v", lane1)
	}
	derived, bindings, hash := BuildMetadata(plan)
	entry := derived[g.Tag].(map[string]any)
	if entry["sourceGroupType"] != "failover" || entry["excludedManualLanes"] != true || entry["matchedCount"] != 2 || entry["totalCount"] != 4 || entry["failClosed"] != false {
		t.Fatalf("metadata derived = %+v", entry)
	}
	if bindings["AI"].(map[string]any)["compileStatus"] != "active" || hash == "" {
		t.Fatalf("metadata bindings/hash wrong: %+v %q", bindings, hash)
	}
}
