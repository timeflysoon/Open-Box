package subscriptions

import (
	"regexp"
	"testing"
)

var apiPreviewTokenRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestPreviewTokenAPIReuseCreateAndUpdate(t *testing.T) {
	e := newEnv(t)
	e.pages["https://a.example/sub"] = links("HK-1", "US-1")
	rename := map[string]any{"enabled": false}

	code, m := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://a.example/sub", "renameOptions": rename,
	})
	if code != 200 {
		t.Fatalf("预览失败: %d %v", code, m)
	}
	token, _ := m["previewToken"].(string)
	if !apiPreviewTokenRe.MatchString(token) {
		t.Fatalf("预览响应应带 UUID previewToken: %v", m)
	}
	if e.calls.Load() != 1 {
		t.Fatalf("首次预览应拉取一次，实际 %d", e.calls.Load())
	}

	// 非字符串 previewToken 按未传忽略，不报 400，照常拉取并签发 token
	code, m = e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://a.example/sub", "renameOptions": rename, "previewToken": 123,
	})
	if code != 200 {
		t.Fatalf("非字符串 previewToken 应忽略: %d %v", code, m)
	}
	token2, _ := m["previewToken"].(string)
	if !apiPreviewTokenRe.MatchString(token2) || e.calls.Load() != 2 {
		t.Fatalf("非字符串 previewToken 应回退正常预览: token=%q calls=%d", token2, e.calls.Load())
	}

	// 带 token 再次预览：同来源同设置不重复拉取，并换新 token
	code, m = e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://a.example/sub", "renameOptions": rename, "previewToken": token2,
	})
	if code != 200 {
		t.Fatalf("带 token 预览失败: %d %v", code, m)
	}
	token3, _ := m["previewToken"].(string)
	if token3 == "" || token3 == token2 || e.calls.Load() != 2 {
		t.Fatalf("带 token 预览应复用快照并签发新 token: %q calls=%d", token3, e.calls.Load())
	}

	// 创建带 token：复用预览结果，不再拉取；列表响应不暴露 previewToken
	code, cm := e.do("POST", "/api/openbox/subscriptions", map[string]any{
		"name": "订阅", "url": "https://a.example/sub", "renameOptions": rename, "previewToken": token3,
	})
	if code != 200 || cm["nodeCount"] != float64(2) {
		t.Fatalf("带 token 创建失败: %d %v", code, cm)
	}
	if e.calls.Load() != 2 {
		t.Fatalf("创建复用预览快照不应再拉取，实际 %d", e.calls.Load())
	}
	id := cm["id"].(string)
	list := e.list(t)
	if len(list) != 1 {
		t.Fatalf("列表应有 1 条: %v", list)
	}
	if _, has := list[0]["previewToken"]; has {
		t.Fatalf("订阅记录不应保存 previewToken: %v", list[0])
	}

	// PATCH 带 token：来源未变时复用快照
	rename2 := map[string]any{"enabled": true}
	code, pm := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://a.example/sub", "renameOptions": rename2,
	})
	if code != 200 || e.calls.Load() != 3 {
		t.Fatalf("更新前预览失败或拉取次数不对: %d %v calls=%d", code, pm, e.calls.Load())
	}
	ptoken, _ := pm["previewToken"].(string)
	code, um := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"name": "新名", "renameOptions": rename2, "previewToken": ptoken,
	})
	if code != 200 || um["name"] != "新名" {
		t.Fatalf("带 token 更新失败: %d %v", code, um)
	}
	if e.calls.Load() != 3 {
		t.Fatalf("更新复用预览快照不应再拉取，实际 %d", e.calls.Load())
	}
	// token 已消费但规则/来源都没变：再次保存不应重新拉取（面板保存总会带 renameOptions）
	code, um = e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"name": "新名", "renameOptions": rename2, "previewToken": ptoken,
	})
	if code != 200 || e.calls.Load() != 3 {
		t.Fatalf("规则未变再次保存不应重新拉取: %d %v calls=%d", code, um, e.calls.Load())
	}
	// 改名规则真的变了且 token 已消费：回退正常拉取
	code, um = e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"name": "新名", "renameOptions": rename, "previewToken": ptoken,
	})
	if code != 200 || e.calls.Load() != 4 {
		t.Fatalf("已消费 token 且规则变化应触发重新拉取: %d %v calls=%d", code, um, e.calls.Load())
	}

	// 无效 token 静默回退；创建里非字符串 token 忽略
	code, _ = e.do("POST", "/api/openbox/subscriptions", map[string]any{
		"name": "回退", "url": "https://a.example/sub", "renameOptions": rename, "previewToken": "not-a-token",
	})
	if code != 200 || e.calls.Load() != 5 {
		t.Fatalf("无效 token 应回退正常创建: %d calls=%d", code, e.calls.Load())
	}
	code, _ = e.do("POST", "/api/openbox/subscriptions", map[string]any{
		"name": "非字符串", "url": "https://a.example/sub", "renameOptions": rename, "previewToken": 456,
	})
	if code != 200 || e.calls.Load() != 6 {
		t.Fatalf("创建里非字符串 previewToken 应忽略: %d calls=%d", code, e.calls.Load())
	}
}
