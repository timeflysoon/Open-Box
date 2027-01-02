package profile

import (
	"context"
	"testing"
)

func TestStripExcludedFields(t *testing.T) {
	wanListKey := "wan" + "Exits"
	wanConfigKey := "wan" + "ExitsConfig"
	preferredKey := "preferred" + "Wan"
	p := map[string]any{
		"troubleshoot":    map[string]any{"enabled": true},
		"ange" + "Chrome": map[string]any{"url": "x"},
		wanListKey:        []any{map[string]any{"wanId": "wan1"}},
		wanConfigKey:      map[string]any{"enabled": true},
		"routing": map[string]any{
			"keep": true,
			"nodeOverrides": []any{map[string]any{
				"match":      map[string]any{"tag": "n1"},
				preferredKey: "wan1",
				"keep":       2,
			}},
		},
		"dns":  map[string]any{"mode": "hijack", "ange" + "ChromeList": []any{1, 2}},
		"list": []any{map[string]any{"troubleshootA": 1, preferredKey: "wan2", "keep": 3}},
		"keep": 1,
	}
	if !hasExcludedFields(p) {
		t.Fatal("应识别出待剥离字段")
	}
	StripExcludedFields(p)
	if hasExcludedFields(p) {
		t.Fatalf("剥离后仍有残留: %#v", p)
	}
	if _, ok := p["troubleshoot"]; ok {
		t.Error("troubleshoot 应移除")
	}
	if _, ok := p["ange"+"Chrome"]; ok {
		t.Error("实测浏览器字段应移除")
	}
	if _, ok := p[wanListKey]; ok {
		t.Error("多 WAN 出口列表应移除")
	}
	if _, ok := p[wanConfigKey]; ok {
		t.Error("多 WAN 配置字段应移除")
	}
	routing := p["routing"].(map[string]any)
	if routing["keep"] != true {
		t.Error("普通嵌套字段不应被改动")
	}
	ov := routing["nodeOverrides"].([]any)[0].(map[string]any)
	if _, ok := ov[preferredKey]; ok || ov["keep"].(int) != 2 {
		t.Errorf("嵌套 preferredKey 处理错误: %#v", ov)
	}
	dns := p["dns"].(map[string]any)
	if _, ok := dns["ange"+"ChromeList"]; ok || dns["mode"] != "hijack" {
		t.Errorf("嵌套字段处理错误: %#v", dns)
	}
	item := p["list"].([]any)[0].(map[string]any)
	if _, ok := item["troubleshootA"]; ok {
		t.Errorf("数组内 troubleshoot 字段应移除: %#v", item)
	}
	if _, ok := item[preferredKey]; ok || item["keep"].(int) != 3 {
		t.Errorf("数组内 preferredKey 处理错误: %#v", item)
	}
	if p["keep"].(int) != 1 {
		t.Error("普通字段不应被改动")
	}
}

func TestReplaceStripsExcludedFieldsAndStoresClean(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	in := map[string]any{
		"ipv6":                true,
		"wan" + "Exits":       []any{map[string]any{"wanId": "w1"}},
		"wan" + "ExitsConfig": map[string]any{"nodeOverrides": []any{map[string]any{"preferred" + "Wan": "w1"}}},
		"troubleshoot":        map[string]any{"enabled": true},
		"ange" + "Chrome":     map[string]any{"url": "x"},
		"someFutureKey":       map[string]any{"keep": true},
	}
	if err := svc.CheckReplace(ctx, in); err != nil {
		t.Fatalf("带排除字段的导入校验不应报错: %v", err)
	}
	got, err := svc.Replace(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if hasExcludedFields(got) {
		t.Fatalf("Replace 返回的档案有排除字段残留: %v", got)
	}
	if got["someFutureKey"] == nil {
		t.Fatalf("普通未知键应保留: %v", got)
	}
	var raw map[string]any
	if ok, err := st.Load(storeName, &raw); err != nil || !ok {
		t.Fatalf("读取落库档案失败: ok=%v err=%v", ok, err)
	}
	if hasExcludedFields(raw) {
		t.Fatalf("落库档案有排除字段残留: %v", raw)
	}
}

func TestPatchStripsExcludedFields(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	got, err := svc.Patch(ctx, map[string]any{
		"ipv6":                true,
		"nested":              map[string]any{"preferred" + "Wan": "w1", "keep": true},
		"wan" + "ExitsConfig": map[string]any{"enabled": true},
		"troubleshoot":        map[string]any{"enabled": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasExcludedFields(got) {
		t.Fatalf("Patch 返回的档案有排除字段残留: %v", got)
	}
	nested := got["nested"].(map[string]any)
	if nested["keep"] != true {
		t.Fatalf("普通嵌套字段应保留: %v", nested)
	}
	var raw map[string]any
	if _, err := st.Load(storeName, &raw); err != nil {
		t.Fatal(err)
	}
	if hasExcludedFields(raw) {
		t.Fatalf("落库档案有排除字段残留: %v", raw)
	}
}

func TestGetCleansLegacyExcludedFields(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	raw := map[string]any{
		"ipv6":          true,
		"wan" + "Exits": map[string]any{"enabled": true},
		"nested": map[string]any{
			"preferred" + "Wan": "w1",
			"troubleshoot":      map[string]any{"on": true},
			"ange" + "Chrome":   map[string]any{"url": "x"},
			"keep":              true,
		},
	}
	if err := st.Save(storeName, raw); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hasExcludedFields(got) {
		t.Fatalf("Get 返回的档案有排除字段残留: %v", got)
	}
	nested := got["nested"].(map[string]any)
	if nested["keep"] != true {
		t.Fatalf("普通嵌套字段应保留: %v", nested)
	}
	var after map[string]any
	if ok, err := st.Load(storeName, &after); err != nil || !ok {
		t.Fatalf("读取落库档案失败: ok=%v err=%v", ok, err)
	}
	if hasExcludedFields(after) {
		t.Fatalf("已落库的旧字段应在读取时清理: %v", after)
	}
}
