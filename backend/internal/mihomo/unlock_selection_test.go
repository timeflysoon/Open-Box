package mihomo

import "testing"

func TestSelectionsIgnoreUnlockDerivedGroups(t *testing.T) {
	sel := map[string]any{"AI": "所有-手动", "__uf:p:p1": "__uf:all-auto:abc", "__uf:all-auto:abc": "n1"}
	out := normalizeSelections(sel)
	if _, has := out["__uf:p:p1"]; has {
		t.Fatalf("normalizeSelections kept wrapper: %v", out)
	}
	if _, has := out["__uf:all-auto:abc"]; has {
		t.Fatalf("normalizeSelections kept filtered group: %v", out)
	}
	if out["AI"] != "所有-手动" {
		t.Fatalf("normal selection lost: %v", out)
	}
	tags := SelectionsToTags(map[string]string{"AI": "所有-手动", "__uf:all-auto:abc": "n1"}, BuiltinNames{Direct: "直连", Block: "拒绝"})
	if _, has := tags["__uf:all-auto:abc"]; has {
		t.Fatalf("SelectionsToTags kept derived group: %v", tags)
	}
}
