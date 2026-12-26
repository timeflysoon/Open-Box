package singbox

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

func decodeJSONMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func unlockGroupsMeta() []any {
	return []any{
		map[string]any{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
		map[string]any{"id": "all-auto", "name": "所有-自动", "type": "urltest"},
		map[string]any{"id": "all-manual", "name": "所有-手动", "type": "selector"},
		map[string]any{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
	}
}

func TestApplyUnlockRoutingFailClosedReuseAndCleanup(t *testing.T) {
	cfg := decodeJSONMap(t, `{
		"outbounds":[
			{"type":"selector","tag":"P1","outbounds":["直连","所有-自动","所有-手动"],"default":"所有-自动"},
			{"type":"selector","tag":"P2","outbounds":["直连","所有-自动","所有-手动"],"default":"所有-自动"},
			{"type":"selector","tag":"P3","outbounds":["直连","所有-自动","所有-手动"],"default":"所有-自动"},
			{"type":"selector","tag":"PM","outbounds":["直连","所有-手动"],"default":"所有-手动"},
			{"type":"urltest","tag":"所有-自动","outbounds":["直连","n1","n2","所有-手动"],"url":"http://www.gstatic.com/generate_204","interval":"300s","tolerance":100},
			{"type":"selector","tag":"所有-手动","outbounds":["直连","n1","n2"],"default":"n1"},
			{"type":"selector","tag":"__uf:dead","outbounds":["n1"],"default":"n1"},
			{"type":"selector","tag":"G","outbounds":["直连","__uf:dead"],"default":"直连"},
			{"type":"direct","tag":"直连"},
			{"type":"vless","tag":"n1"},
			{"type":"vless","tag":"n2"}
		],
		"route":{"rules":[
			{"domain":["a.com"],"outbound":"P1"},
			{"domain":["b.com"],"outbound":"P2"},
			{"domain":["c.com"],"outbound":"P3"},
			{"domain":["m.com"],"outbound":"PM"},
			{"domain":["d.com"],"outbound":"__uf:dead"}
		],"final":"PM"}
	}`)
	profile := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full", "chatgpt"}},
		map[string]any{"id": "2", "name": "P2", "default": "所有-自动", "unlockFilter": []any{"chatgpt", "netflix:full"}, "unlockFilterMode": "and"},
		map[string]any{"id": "3", "name": "P3", "default": "所有-自动", "unlockFilter": []any{"netflix:full", "chatgpt"}, "unlockFilterMode": "or"},
		map[string]any{"id": "4", "name": "PM", "default": "所有-手动", "unlockFilter": []any{"netflix:full"}},
	}}}
	tokens := map[string][]string{"n1": {"netflix:full", "chatgpt"}, "n2": {"netflix:full"}}
	if !ApplyUnlockRouting(cfg, profile, unlockGroupsMeta(), tokens, nil) {
		t.Fatalf("expected config changed")
	}
	// 再次应用应幂等且不产生重复派生组。
	before, _ := json.Marshal(cfg)
	ApplyUnlockRouting(cfg, profile, unlockGroupsMeta(), tokens, nil)
	after, _ := json.Marshal(cfg)
	if string(before) != string(after) {
		t.Fatalf("ApplyUnlockRouting not idempotent:\n%s\n%s", before, after)
	}

	route := cfg["route"].(map[string]any)
	rules := route["rules"].([]any)
	out := func(i int) string { return rules[i].(map[string]any)["outbound"].(string) }
	andTag := unlockfilter.DerivedTag("all-auto", []string{"chatgpt", "netflix:full"}, "and")
	orTag := unlockfilter.DerivedTag("all-auto", []string{"chatgpt", "netflix:full"}, "or")
	if !strings.HasPrefix(andTag, "__uf:all-auto:") || !strings.HasPrefix(orTag, "__uf:all-auto:") {
		t.Fatalf("derived tags wrong format: %s / %s", andTag, orTag)
	}
	if out(0) != "__uf:p:1" || out(1) != "__uf:p:2" {
		t.Fatalf("policies should route via wrapper selectors: got %s / %s", out(0), out(1))
	}
	if out(2) != "__uf:p:3" {
		t.Fatalf("or policy target wrong: %s", out(2))
	}
	if out(3) != "__uf:p:4" || route["final"] != "__uf:p:4" {
		t.Fatalf("manual selector policy should route via pass-through wrapper: %s / %v", out(3), route["final"])
	}
	if len(rules) != 4 {
		t.Fatalf("rule referencing orphan derived group should be dropped, got %d rules", len(rules))
	}
	byTag := map[string]map[string]any{}
	for _, raw := range cfg["outbounds"].([]any) {
		m := raw.(map[string]any)
		byTag[m["tag"].(string)] = m
	}
	if _, exists := byTag["__uf:dead"]; exists {
		t.Fatalf("orphan derived group not cleaned")
	}
	andGroup := byTag[andTag]
	if andGroup == nil || andGroup["type"] != "urltest" || andGroup["url"] != "http://www.gstatic.com/generate_204" || andGroup["interval"] != "300s" {
		t.Fatalf("filtered group should clone base urltest options: %+v", andGroup)
	}
	if _, hasDefault := andGroup["default"]; hasDefault {
		t.Fatalf("urltest clone should not carry default: %+v", andGroup)
	}
	members := andGroup["outbounds"].([]any)
	if len(members) != 1 || members[0] != "n1" {
		t.Fatalf("and group members wrong: %+v", andGroup)
	}
	for _, w := range []struct{ tag, filtered string }{{"__uf:p:1", andTag}, {"__uf:p:2", andTag}, {"__uf:p:3", orTag}} {
		wg := byTag[w.tag]
		if wg == nil || wg["type"] != "selector" || wg["default"] != w.filtered {
			t.Fatalf("wrapper %s wrong: %+v", w.tag, wg)
		}
		wm := wg["outbounds"].([]any)
		if len(wm) != 1 || wm[0] != w.filtered {
			t.Fatalf("wrapper %s members wrong: %+v", w.tag, wg)
		}
	}
	orMembers := byTag[orTag]["outbounds"].([]any)
	if len(orMembers) != 2 {
		t.Fatalf("or group members wrong: %+v", orMembers)
	}
	g := byTag["G"]["outbounds"].([]any)
	if len(g) != 1 || g[0] != "直连" {
		t.Fatalf("stale member not cleaned: %+v", g)
	}
	if wg := byTag["__uf:p:4"]; wg == nil || wg["default"] != "PM" || wg["outbounds"].([]any)[0] != "PM" {
		t.Fatalf("manual wrapper wrong: %+v", wg)
	}
	var derivedOrder []string
	for _, raw := range cfg["outbounds"].([]any) {
		tag := raw.(map[string]any)["tag"].(string)
		if strings.HasPrefix(tag, unlockfilter.DerivedPrefix) {
			derivedOrder = append(derivedOrder, tag)
		}
	}
	wantOrder := []string{andTag, orTag, "__uf:p:1", "__uf:p:2", "__uf:p:3", "__uf:p:4"}
	if strings.Join(derivedOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("derived outbounds order = %v, want %v", derivedOrder, wantOrder)
	}
	if _, has := byTag["__uf:block"]; has {
		t.Fatalf("matched policy config should not emit __uf:block")
	}

	// 无匹配:规则指向包装 selector(成员直指 __uf:block),不生成派生组,不放行直连。
	profileBlocked := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}},
	}}}
	cfg2 := decodeJSONMap(t, `{"outbounds":[{"type":"selector","tag":"P1","outbounds":["直连","所有-自动"],"default":"所有-自动"},{"type":"urltest","tag":"所有-自动","outbounds":["直连","n2"],"url":"http://www.gstatic.com/generate_204"},{"type":"direct","tag":"直连"},{"type":"vless","tag":"n2"}],"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	ApplyUnlockRouting(cfg2, profileBlocked, unlockGroupsMeta(), map[string][]string{"n2": {"claude"}}, nil)
	if got := cfg2["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"]; got != "__uf:p:1" {
		t.Fatalf("blocked policy rule target = %v, want __uf:p:1", got)
	}
	seenBlock := false
	seenWrapper := false
	for _, raw := range cfg2["outbounds"].([]any) {
		tag := raw.(map[string]any)["tag"].(string)
		if strings.HasPrefix(tag, "__uf:all-auto:") {
			t.Fatalf("blocked policy should not emit derived group: %s", tag)
		}
		if tag == "__uf:p:1" {
			seenWrapper = true
			wg := raw.(map[string]any)
			members, _ := wg["outbounds"].([]any)
			if wg["type"] != "selector" || len(members) != 1 || members[0] != unlockfilter.BlockTag {
				t.Fatalf("blocked wrapper wrong: %+v", wg)
			}
		}
		if tag == "__uf:block" && raw.(map[string]any)["type"] == "block" {
			seenBlock = true
		}
	}
	if !seenBlock || !seenWrapper {
		t.Fatalf("blocked policy config missing block outbound or wrapper selector: block=%v wrapper=%v", seenBlock, seenWrapper)
	}
	// 内置直连目标:inactive_builtin,规则改指包装 selector -> 策略自身。
	cfg3 := decodeJSONMap(t, `{"outbounds":[{"type":"selector","tag":"P1","outbounds":["直连","所有-自动"],"default":"直连"},{"type":"selector","tag":"所有-自动","outbounds":["直连","n2"],"default":"n2"},{"type":"direct","tag":"直连"},{"type":"vless","tag":"n2"}],"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	ApplyUnlockRouting(cfg3, map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "direct", "unlockFilter": []any{"netflix:full"}},
	}}}, unlockGroupsMeta(), map[string][]string{"n2": {"netflix:full"}}, nil)
	if got := cfg3["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"]; got != "__uf:p:1" {
		t.Fatalf("builtin target rule should point to pass-through wrapper, got %v", got)
	}
	foundWrapper := false
	for _, raw := range cfg3["outbounds"].([]any) {
		m := raw.(map[string]any)
		if m["tag"] == "__uf:p:1" {
			foundWrapper = true
			if m["type"] != "selector" || len(m["outbounds"].([]any)) != 1 || m["outbounds"].([]any)[0] != "P1" || m["default"] != "P1" {
				t.Fatalf("inactive builtin wrapper wrong: %+v", m)
			}
		}
	}
	if !foundWrapper {
		t.Fatalf("inactive builtin wrapper missing")
	}
}

func TestUnlockRulesNeedRestart(t *testing.T) {
	base := decodeJSONMap(t, `{"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	same := decodeJSONMap(t, `{"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	if UnlockRulesNeedRestart(base, same) {
		t.Fatalf("identical rule structure should not require restart")
	}
	withDerived := decodeJSONMap(t, `{"route":{"rules":[{"domain":["a.com"],"outbound":"__uf:all-auto:abcd1234"}]}}`)
	if !UnlockRulesNeedRestart(base, withDerived) {
		t.Fatalf("policy -> derived target change must require restart")
	}
	other := decodeJSONMap(t, `{"route":{"rules":[{"domain":["a.com"],"outbound":"__uf:all-auto:deadbeef"}]}}`)
	if !UnlockRulesNeedRestart(withDerived, other) {
		t.Fatalf("derived fingerprint change must require restart")
	}
}

func TestUnlockStructureChangedForInactivePolicyRules(t *testing.T) {
	profile := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "direct", "unlockFilter": []any{"netflix:full"}},
	}}}
	deployed := decodeJSONMap(t, `{"route":{"rules":[{"domain":["x.com"],"outbound":"其他"}]}}`)
	fresh := decodeJSONMap(t, `{"route":{"rules":[{"domain":["x.com"],"outbound":"其他"},{"domain":["unlock-test.invalid"],"outbound":"P1"}]}}`)
	if !UnlockStructureChanged(deployed, fresh, profile) {
		t.Fatalf("adding unlock policy rule (even inactive_builtin) must require redeploy")
	}
	if UnlockStructureChanged(fresh, fresh, profile) {
		t.Fatalf("same unlock policy rules should not require redeploy")
	}
	noUnlockProfile := map[string]any{"routing": map[string]any{"policies": []any{}}}
	if UnlockStructureChanged(deployed, fresh, noUnlockProfile) {
		t.Fatalf("without unlock policies ordinary routing changes are not unlock structural")
	}
}

func TestApplyUnlockRoutingFailoverDerivedAndMeta(t *testing.T) {
	cfg := decodeJSONMap(t, `{
		"outbounds":[
			{"type":"selector","tag":"P1","outbounds":["直连","主备自动"],"default":"主备自动"},
			{"type":"selector","tag":"主备自动","outbounds":["__fo:fo1:l1","n4","拒绝"],"default":"__fo:fo1:l1","interrupt_exist_connections":true},
			{"type":"urltest","tag":"__fo:fo1:l1","outbounds":["n1","n2","n3"],"url":"http://www.gstatic.com/generate_204","interval":"300s","tolerance":100,"idle_timeout":"12h","interrupt_exist_connections":true},
			{"type":"direct","tag":"直连"},
			{"type":"block","tag":"拒绝"},
			{"type":"vless","tag":"n1"},
			{"type":"vless","tag":"n2"},
			{"type":"vless","tag":"n3"},
			{"type":"vless","tag":"n4"}
		],
		"route":{"rules":[{"domain":["chatgpt.com"],"outbound":"P1"}]}
	}`)
	groups := []any{
		map[string]any{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
		map[string]any{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
		map[string]any{"id": "fo1", "name": "主备自动", "type": "failover", "lanes": []any{
			map[string]any{"id": "l1", "name": "主线", "members": []any{"n1", "n2", "n3"}},
			map[string]any{"id": "l2", "name": "手动", "members": []any{"n1"}, "manual": true},
			map[string]any{"id": "l3", "name": "备用", "members": []any{"n4"}},
		}},
	}
	profile := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "ai", "name": "P1", "default": "主备自动", "unlockFilter": []any{"chatgpt"}},
	}}}
	failovers := []any{
		map[string]any{
			"id": "fo1", "tag": "主备自动", "rejectTag": "拒绝",
			"lanes": []any{
				map[string]any{"id": "l1", "name": "主线", "members": []any{"n1", "n2", "n3"}, "valid": []any{"n1", "n2", "n3"}, "mode": "urltest", "subTag": "__fo:fo1:l1"},
				map[string]any{"id": "l2", "name": "手动", "members": []any{"n1"}, "valid": []any{"n1"}, "mode": "single", "ref": "n1"},
				map[string]any{"id": "l3", "name": "备用", "members": []any{"n4"}, "valid": []any{"n4"}, "mode": "single", "ref": "n4"},
			},
			"settings": map[string]any{"interval": "300s", "intervalMs": 300000, "tolerance": 100, "testUrl": "http://www.gstatic.com/generate_204", "timeoutMs": 5000, "failureThreshold": 2, "restorePrimary": true, "recoveryHoldMs": 60000},
		},
	}
	tokens := map[string][]string{"n1": {"chatgpt"}, "n2": {"claude"}, "n3": {"chatgpt"}, "n4": {"claude"}}
	changed, derived, bindings, hash, combined := ApplyUnlockRoutingWithMeta(cfg, profile, groups, tokens, nil, failovers)
	if !changed || hash == "" {
		t.Fatalf("changed=%v hash=%q", changed, hash)
	}
	tag := unlockfilter.DerivedTag("fo1", []string{"chatgpt"}, "and")
	if tag != "__uf:fo1:6b0d6a9a" {
		t.Fatalf("derived tag = %s", tag)
	}
	if got := cfg["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"]; got != "__uf:p:ai" {
		t.Fatalf("rule target = %q", got)
	}
	byTag := map[string]map[string]any{}
	for _, raw := range cfg["outbounds"].([]any) {
		m := raw.(map[string]any)
		byTag[strOf(m["tag"])] = m
	}
	sub := byTag[tag+":l1"]
	if sub == nil || sub["type"] != "urltest" || len(sub["outbounds"].([]any)) != 2 || sub["outbounds"].([]any)[0] != "n1" || sub["outbounds"].([]any)[1] != "n3" {
		t.Fatalf("derived lane subgroup wrong: %+v", sub)
	}
	der := byTag[tag]
	if der == nil || der["type"] != "selector" || len(der["outbounds"].([]any)) != 2 || der["outbounds"].([]any)[0] != tag+":l1" || der["outbounds"].([]any)[1] != unlockfilter.BlockTag || der["default"] != tag+":l1" {
		t.Fatalf("derived failover selector wrong: %+v", der)
	}
	if _, has := byTag[unlockfilter.BlockTag]; !has {
		t.Fatalf("missing __uf:block outbound")
	}
	wrapper := byTag["__uf:p:ai"]
	if wrapper == nil || wrapper["default"] != tag || wrapper["outbounds"].([]any)[0] != tag {
		t.Fatalf("wrapper wrong: %+v", wrapper)
	}
	entry := derived[tag].(map[string]any)
	if entry["sourceGroupType"] != "failover" || entry["excludedManualLanes"] != true || entry["matchedCount"] != 2 || entry["totalCount"] != 4 || entry["failClosed"] != false {
		t.Fatalf("derived meta wrong: %+v", entry)
	}
	if bindings["P1"].(map[string]any)["effectiveOutbound"] != tag {
		t.Fatalf("binding wrong: %+v", bindings)
	}
	combinedArr, ok := combined.([]any)
	if !ok || len(combinedArr) != 2 {
		t.Fatalf("combined failovers = %#v", combined)
	}
	found := false
	for _, item := range combinedArr {
		fm, _ := item.(map[string]any)
		if fm["tag"] == tag {
			found = true
			if fm["id"] != "uf:fo1:6b0d6a9a" || fm["derived"] != true || fm["sourceGroupId"] != "fo1" || fm["sourceGroupTag"] != "主备自动" || fm["rejectTag"] != unlockfilter.BlockTag {
				t.Fatalf("derived failover def wrong: %+v", fm)
			}
			lanes, _ := fm["lanes"].([]map[string]any)
			if len(lanes) != 2 {
				t.Fatalf("derived failover lanes should exclude manual: %+v", fm["lanes"])
			}
		}
	}
	if !found {
		t.Fatalf("derived failover not merged: %#v", combined)
	}
}
