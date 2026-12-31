package profile

import "testing"

func TestStripExcludedFields(t *testing.T) {
	p := map[string]any{
		"troubleshoot":    map[string]any{"enabled": true},
		"ange" + "Chrome": map[string]any{"url": "x"},
		"dns":             map[string]any{"mode": "hijack", "ange" + "ChromeList": []any{1, 2}},
		"list":            []any{map[string]any{"troubleshootA": 1, "keep": 2}},
		"keep":            1,
	}
	StripExcludedFields(p)
	if _, ok := p["troubleshoot"]; ok {
		t.Error("troubleshoot 应移除")
	}
	if _, ok := p["ange"+"Chrome"]; ok {
		t.Error("实测浏览器字段应移除")
	}
	dns := p["dns"].(map[string]any)
	if _, ok := dns["ange"+"ChromeList"]; ok || dns["mode"] != "hijack" {
		t.Errorf("嵌套字段处理错误: %#v", dns)
	}
	item := p["list"].([]any)[0].(map[string]any)
	if _, ok := item["troubleshootA"]; ok || item["keep"].(int) != 2 {
		t.Errorf("数组内字段处理错误: %#v", item)
	}
	if p["keep"].(int) != 1 {
		t.Error("普通字段不应被改动")
	}
}
