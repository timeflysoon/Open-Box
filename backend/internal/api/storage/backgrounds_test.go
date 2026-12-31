package storage

import (
	"net/http/httptest"
	"testing"
)

func TestBuiltInBackgroundsListAndServe(t *testing.T) {
	h, _ := newHandler(t)
	code, body := call(h, "GET", "/api/backgrounds", "")
	if code != 200 {
		t.Fatalf("list status=%d body=%v", code, body)
	}
	if body["defaultId"] != "bg-seed-06" {
		t.Fatalf("default background = %v", body["defaultId"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 12 {
		t.Fatalf("built-in backgrounds=%d, want 12", len(items))
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != "bg-seed-01" || first["url"] != "/api/backgrounds/bg-seed-01" {
		t.Fatalf("first item=%v", first)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/backgrounds/bg-seed-06", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Body.Len() < 1000 {
		t.Fatalf("serve status=%d type=%q bytes=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/backgrounds/missing", nil))
	if rec.Code != 404 {
		t.Fatalf("missing background status=%d", rec.Code)
	}
}
