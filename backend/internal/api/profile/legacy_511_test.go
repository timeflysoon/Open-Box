package profile

import "testing"

// 官方老档案里已有顶层旧字段时原样保留,不被 routing 里的同名值覆盖;缺的才从 routing 补。
func TestWithLegacyTopLevelPreservesExisting(t *testing.T) {
	stored := map[string]any{"policies": []any{"stored"}}
	p := map[string]any{
		"routing": map[string]any{
			"policies":        []any{"routing"},
			"fallbackName":    "其他",
			"fallbackDefault": "direct",
		},
		"policies": stored["policies"],
	}
	out := withLegacyTopLevel(p)
	if got := out["policies"].([]any)[0]; got != "stored" {
		t.Fatalf("已有顶层 policies 不应被覆盖: %#v", out["policies"])
	}
	if out["fallbackName"] != "其他" || out["fallbackDefault"] != "direct" {
		t.Fatalf("缺失的顶层旧字段应从 routing 补: %#v", out)
	}
}
