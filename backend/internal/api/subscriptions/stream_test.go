package subscriptions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// doStream 用 Accept: application/x-ndjson 发一次请求,把响应拆成逐行 JSON。
func (e *env) doStream(t *testing.T, method, path string, body any) (*httptest.ResponseRecorder, []map[string]any) {
	t.Helper()
	var rd *strings.Reader
	switch b := body.(type) {
	case nil:
		rd = strings.NewReader("")
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = strings.NewReader(string(j))
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Accept", "application/x-ndjson")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(rec.Body.String()), "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("第 %d 行不是 JSON: %q", len(lines)+1, raw)
		}
		lines = append(lines, m)
	}
	return rec, lines
}

// 预览按 ndjson 回:先逐条 fetching 进度,最后一行是 result。
func TestPreviewStreamsProgress(t *testing.T) {
	e := newEnv(t)
	e.pages["https://a.example/sub"] = links("HK 01", "HK 02")
	e.pages["https://b.example/sub"] = links("JP 01")

	rec, lines := e.doStream(t, "POST", "/api/openbox/subscriptions/preview", map[string]any{
		"urlEntries": []map[string]any{
			{"url": "https://a.example/sub", "enabled": true},
			{"url": "https://b.example/sub", "enabled": true},
		},
		"renameOptions": map[string]any{"enabled": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != ndjsonMIME {
		t.Fatalf("content-type %q, want %q", ct, ndjsonMIME)
	}
	if len(lines) < 3 {
		t.Fatalf("只写了 %d 行: %s", len(lines), rec.Body.String())
	}

	var stages []string
	for _, line := range lines[:len(lines)-1] {
		p, ok := line["progress"].(map[string]any)
		if !ok {
			t.Fatalf("不是进度行: %v", line)
		}
		stage, _ := p["stage"].(string)
		stages = append(stages, stage)
		if stage == "fetching" {
			if total, _ := p["total"].(float64); total != 2 {
				t.Fatalf("fetching.total = %v, want 2", p["total"])
			}
		}
	}
	want := []string{"fetching", "fetching", "fetching", "fetching", "parsing", "vetting"}
	if strings.Join(stages, ",") != strings.Join(want, ",") {
		t.Fatalf("阶段序列 %v, want %v", stages, want)
	}
	// fetching 的 completed 要从 0 走到 2
	if c, _ := lines[0]["progress"].(map[string]any)["completed"].(float64); c != 0 {
		t.Fatalf("第一条 completed = %v, want 0", c)
	}
	if c, _ := lines[3]["progress"].(map[string]any)["completed"].(float64); c != 2 {
		t.Fatalf("第四条 completed = %v, want 2", c)
	}

	last := lines[len(lines)-1]
	result, ok := last["result"].(map[string]any)
	if !ok {
		t.Fatalf("最后一行没有 result: %v", last)
	}
	if nodes, _ := result["nodes"].([]any); len(nodes) != 3 {
		t.Fatalf("result.nodes = %v, want 3", result["nodes"])
	}
}

// 不要流时仍是一份普通 JSON(老面板、curl 直接看)。
func TestPreviewWithoutAcceptStaysJSON(t *testing.T) {
	e := newEnv(t)
	e.pages["https://a.example/sub"] = links("HK 01")
	code, m := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://a.example/sub", "renameOptions": map[string]any{"enabled": false},
	})
	if code != http.StatusOK {
		t.Fatalf("status %d %v", code, m)
	}
	if _, has := m["progress"]; has {
		t.Fatalf("普通 JSON 里不该有 progress: %v", m)
	}
	if nodes, _ := m["nodes"].([]any); len(nodes) != 1 {
		t.Fatalf("nodes = %v, want 1", m["nodes"])
	}
}

// 拉取失败:最后一行是 {error, status},状态码取 400(来自订阅服务器)。
func TestPreviewStreamError(t *testing.T) {
	e := newEnv(t)
	rec, lines := e.doStream(t, "POST", "/api/openbox/subscriptions/preview", map[string]any{
		"url": "https://nope.example/sub", "renameOptions": map[string]any{"enabled": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("流式响应头应已发出,status = %d", rec.Code)
	}
	last := lines[len(lines)-1]
	if msg, _ := last["error"].(string); msg == "" {
		t.Fatalf("最后一行没有 error: %v", last)
	}
	if code, _ := last["status"].(float64); code != http.StatusBadRequest {
		t.Fatalf("status = %v, want 400", last["status"])
	}
}

// 保存也走同一条路:进度里要有 saving / applying,最后是 result(带 id)。
func TestCreateStreamsSaveStages(t *testing.T) {
	e := newEnv(t)
	e.pages["https://a.example/sub"] = links("HK 01")
	rec, lines := e.doStream(t, "POST", "/api/openbox/subscriptions", map[string]any{
		"name": "机场 A", "url": "https://a.example/sub", "renameOptions": map[string]any{"enabled": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var stages []string
	for _, line := range lines[:len(lines)-1] {
		if p, ok := line["progress"].(map[string]any); ok {
			stages = append(stages, p["stage"].(string))
		}
	}
	tail := strings.Join(stages, ",")
	if !strings.Contains(tail, "saving") || !strings.HasSuffix(tail, "applying") {
		t.Fatalf("阶段序列 %v,缺 saving / applying", stages)
	}
	result, _ := lines[len(lines)-1]["result"].(map[string]any)
	if id, _ := result["id"].(string); id == "" {
		t.Fatalf("result 没有 id: %v", result)
	}
}

func TestErrStatusRefreshGuard(t *testing.T) {
	if code, msg := errStatus(subs.ErrRefreshSuperseded, "刷新订阅失败"); code != http.StatusConflict || msg != "subscription was refreshed by a newer request" {
		t.Fatalf("stale refresh: %d %q", code, msg)
	}
	if code, msg := errStatus(subs.ErrModifiedWhileRefreshing, "刷新订阅失败"); code != http.StatusBadRequest || msg != "subscription was modified while refreshing; refresh it again" {
		t.Fatalf("modified refresh: %d %q", code, msg)
	}
}
