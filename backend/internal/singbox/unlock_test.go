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
	if out(3) != "PM" || route["final"] != "PM" {
		t.Fatalf("manual selector policy must remain unchanged: %s / %v", out(3), route["final"])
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
	var derivedOrder []string
	for _, raw := range cfg["outbounds"].([]any) {
		tag := raw.(map[string]any)["tag"].(string)
		if strings.HasPrefix(tag, unlockfilter.DerivedPrefix) {
			derivedOrder = append(derivedOrder, tag)
		}
	}
	for i := 1; i < len(derivedOrder); i++ {
		if derivedOrder[i-1] > derivedOrder[i] {
			t.Fatalf("derived groups not sorted: %v", derivedOrder)
		}
	}
	if _, has := byTag["__uf:block"]; has {
		t.Fatalf("matched policy config should not emit __uf:block")
	}

	// 无匹配:策略规则直接指向 __uf:block,不生成派生组,不放行直连。
	profileBlocked := map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "所有-自动", "unlockFilter": []any{"netflix:full"}},
	}}}
	cfg2 := decodeJSONMap(t, `{"outbounds":[{"type":"selector","tag":"P1","outbounds":["直连","所有-自动"],"default":"所有-自动"},{"type":"urltest","tag":"所有-自动","outbounds":["直连","n2"],"url":"http://www.gstatic.com/generate_204"},{"type":"direct","tag":"直连"},{"type":"vless","tag":"n2"}],"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	ApplyUnlockRouting(cfg2, profileBlocked, unlockGroupsMeta(), map[string][]string{"n2": {"claude"}}, nil)
	if got := cfg2["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"]; got != unlockfilter.BlockTag {
		t.Fatalf("blocked policy rule target = %v, want %s", got, unlockfilter.BlockTag)
	}
	seenBlock := false
	for _, raw := range cfg2["outbounds"].([]any) {
		tag := raw.(map[string]any)["tag"].(string)
		if strings.HasPrefix(tag, "__uf:all-auto:") || strings.HasPrefix(tag, "__uf:p:") {
			t.Fatalf("blocked policy should not emit derived/wrapper group: %s", tag)
		}
		if tag == "__uf:block" && raw.(map[string]any)["type"] == "block" {
			seenBlock = true
		}
	}
	if !seenBlock {
		t.Fatalf("blocked policy config missing __uf:block block outbound")
	}
	// 内置直连目标:inactive_builtin,规则保持策略名。
	cfg3 := decodeJSONMap(t, `{"outbounds":[{"type":"selector","tag":"P1","outbounds":["直连","所有-自动"],"default":"直连"},{"type":"selector","tag":"所有-自动","outbounds":["直连","n2"],"default":"n2"},{"type":"direct","tag":"直连"},{"type":"vless","tag":"n2"}],"route":{"rules":[{"domain":["a.com"],"outbound":"P1"}]}}`)
	ApplyUnlockRouting(cfg3, map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "1", "name": "P1", "default": "direct", "unlockFilter": []any{"netflix:full"}},
	}}}, unlockGroupsMeta(), map[string][]string{"n2": {"netflix:full"}}, nil)
	if got := cfg3["route"].(map[string]any)["rules"].([]any)[0].(map[string]any)["outbound"]; got != "P1" {
		t.Fatalf("builtin target rule should remain P1, got %v", got)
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
