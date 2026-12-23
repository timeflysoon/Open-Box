package profile

import (
	"context"
	"testing"
)

func TestPersistSelectionDefaultsWritesPoliciesAndFallback(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	prof, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	routing, _ := prof["routing"].(map[string]any)
	policies, _ := routing["policies"].([]any)
	if len(policies) < 2 {
		t.Fatalf("默认路由站点集不足: %v", routing)
	}
	p1 := policies[0].(map[string]any)["name"].(string)
	p2 := policies[1].(map[string]any)["name"].(string)
	fallbackName, _ := routing["fallbackName"].(string)
	if fallbackName == "" {
		fallbackName = "其他"
	}
	changed, err := svc.PersistSelectionDefaults(ctx, map[string]any{
		p1: "直连", p2: "节点X", fallbackName: "拒绝",
	}, "直连", "拒绝")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gr := got["routing"].(map[string]any)
	if gr["fallbackDefault"] != "block" {
		t.Fatalf("fallbackDefault = %v,期望 block", gr["fallbackDefault"])
	}
	find := func(name string) map[string]any {
		for _, item := range gr["policies"].([]any) {
			m := item.(map[string]any)
			if m["name"] == name {
				return m
			}
		}
		return nil
	}
	if d := find(p1)["default"]; d != "direct" {
		t.Fatalf("%s default = %v,期望 direct", p1, d)
	}
	if d := find(p2)["default"]; d != "节点X" {
		t.Fatalf("%s default = %v,期望 节点X", p2, d)
	}
	// 同样的选择再写一次应是无变化,不重复落库。
	changed, err = svc.PersistSelectionDefaults(ctx, map[string]any{
		p1: "直连", p2: "节点X", fallbackName: "拒绝",
	}, "直连", "拒绝")
	if err != nil || changed {
		t.Fatalf("重复写入应为 no-op: changed=%v err=%v", changed, err)
	}
	// 选择改成内置拒绝 -> block
	changed, err = svc.PersistSelectionDefaults(ctx, map[string]any{p1: "拒绝"}, "直连", "拒绝")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, _ = svc.Get(ctx)
	if d := got["routing"].(map[string]any)["policies"].([]any)[0].(map[string]any)["default"]; d != "block" {
		t.Fatalf("改成拒绝后 default = %v", d)
	}
}

func TestRenameGroupReferencesAtomic(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	if _, err := svc.Patch(ctx, map[string]any{
		"routing": map[string]any{
			"fallbackDefault": "旧组",
			"policies":        []any{map[string]any{"name": "站点", "default": "旧组"}, map[string]any{"name": "别的", "default": "保持"}},
		},
		"clientRoutes": []any{map[string]any{
			"id": "r1", "name": "设备", "match": "ip", "sources": []any{"192.168.1.10/32"}, "outbound": "旧组",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := svc.RenameGroupReferences(ctx, map[string]string{"旧组": "新组"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	routing := got["routing"].(map[string]any)
	if routing["fallbackDefault"] != "新组" {
		t.Fatalf("fallbackDefault = %v", routing["fallbackDefault"])
	}
	ps := routing["policies"].([]any)
	if ps[0].(map[string]any)["default"] != "新组" || ps[1].(map[string]any)["default"] != "保持" {
		t.Fatalf("policies = %v", ps)
	}
	routes := got["clientRoutes"].([]any)
	if routes[0].(map[string]any)["outbound"] != "新组" {
		t.Fatalf("clientRoutes = %v", routes)
	}
	changed, err = svc.RenameGroupReferences(ctx, map[string]string{"不存在": "新名"})
	if err != nil || changed {
		t.Fatalf("无引用应返回 false: changed=%v err=%v", changed, err)
	}
}
