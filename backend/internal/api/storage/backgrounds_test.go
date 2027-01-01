package storage

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/panelseed"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII="

func TestBackgroundGallery530API(t *testing.T) {
	h, st := newHandler(t)
	if _, err := panelseed.Seed(st); err != nil {
		t.Fatal(err)
	}
	code, body := call(h, "GET", "/api/background-images", "")
	if code != 200 {
		t.Fatalf("list status=%d body=%v", code, body)
	}
	if body["activeId"] != "bg-seed-06" || body["maxCount"] != float64(20) {
		t.Fatalf("list=%v", body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 12 {
		t.Fatalf("items=%d", len(items))
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != "bg-seed-01" || first["url"] != "/api/background-images/bg-seed-01" || first["size"] != float64(189800) || first["createdAt"] != float64(1798436000000) {
		t.Fatalf("first=%v", first)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/background-images/bg-seed-06", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Body.Len() != 66065 {
		t.Fatalf("serve code=%d type=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
	for path, want := range map[string]int{"/api/background-images/nope": 400, "/api/background-images/bg-nope-xxxx": 404} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// 上传:创建自定义图并设为当前;列表第一项是自定义图,旧接口同步返回数据 URL。
	postBody := `{"image":"` + tinyPNG + `"}`
	code, body = call(h, "POST", "/api/background-images", postBody)
	if code != 200 || body["ok"] != true {
		t.Fatalf("post %d %v", code, body)
	}
	item, _ := body["item"].(map[string]any)
	id, _ := item["id"].(string)
	if !strings.HasPrefix(id, "bg-") || item["name"] != "background.png" || item["size"] != float64(68) {
		t.Fatalf("item=%v", item)
	}
	if body["activeId"] != id || body["customBackgroundURL"] != "local-image-"+id || len(body["items"].([]any)) != 13 {
		t.Fatalf("post state=%v", body)
	}
	if _, legacy := call(h, "GET", "/api/background-image", ""); legacy["image"] != tinyPNG {
		t.Fatalf("legacy image=%v", legacy)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/background-images/"+id, nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() != 68 {
		t.Fatalf("custom image status=%d type=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// 激活内置图后删除自定义图,当前选择保持内置图。
	code, body = call(h, "PUT", "/api/background-images/bg-seed-01/active", "{}")
	if code != 200 || body["activeId"] != "bg-seed-01" || body["customBackgroundURL"] != "local-image-bg-seed-01" || len(body["items"].([]any)) != 13 {
		t.Fatalf("activate %d %v", code, body)
	}
	code, body = call(h, "DELETE", "/api/background-images/"+id, "")
	if code != 200 || body["activeId"] != "bg-seed-01" || len(body["items"].([]any)) != 12 {
		t.Fatalf("delete %d %v", code, body)
	}

	// 旧接口上传图片也会创建自定义图并激活;DELETE 清除当前选择但保留图库。
	code, body = call(h, "PUT", "/api/background-image", postBody)
	if code != 200 || body["ok"] != true || body["size"] != float64(len(tinyPNG)) {
		t.Fatalf("legacy put %d %v", code, body)
	}
	_, list := call(h, "GET", "/api/background-images", "")
	if len(list["items"].([]any)) != 13 || !strings.HasPrefix(list["activeId"].(string), "bg-") {
		t.Fatalf("after legacy put list=%v", list)
	}
	activeID := list["activeId"].(string)
	code, body = call(h, "DELETE", "/api/background-image", "")
	if code != 200 || body["ok"] != true {
		t.Fatalf("legacy delete %d %v", code, body)
	}
	_, list = call(h, "GET", "/api/background-images", "")
	if list["activeId"] != "" {
		t.Fatalf("legacy delete active=%v", list["activeId"])
	}
	code, body = call(h, "PUT", "/api/background-images/"+activeID+"/active", "{}")
	if code != 200 || body["activeId"] != activeID {
		t.Fatalf("reactivate custom %d %v", code, body)
	}
	code, body = call(h, "DELETE", "/api/background-images/"+activeID, "")
	if code != 200 || body["activeId"] != "bg-seed-01" || len(body["items"].([]any)) != 12 {
		t.Fatalf("delete active custom %d %v", code, body)
	}
}

func TestBackgroundGalleryPersistsActiveSelection(t *testing.T) {
	h, st := newHandler(t)
	// 模拟旧版 main 的库:图库只有自定义列表、没有 activeId,当前背景设置还是空串。
	if err := st.PutSettingRaw("openbox/background-gallery", `{"items":[]}`); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw("config/custom-background-image", ""); err != nil {
		t.Fatal(err)
	}
	code, body := call(h, "GET", "/api/background-images", "")
	if code != 200 || body["activeId"] != "bg-seed-06" {
		t.Fatalf("migrated list=%d %v", code, body)
	}
	raw, ok, err := st.SettingRaw("openbox/background-gallery")
	if err != nil || !ok || !strings.Contains(raw, `"activeId":"bg-seed-06"`) {
		t.Fatalf("gallery raw=%q ok=%v err=%v", raw, ok, err)
	}
	if raw, ok, err := st.SettingRaw("openbox/background-gallery-seeded"); err != nil || !ok || raw != "v1" {
		t.Fatalf("seeded marker=%q ok=%v err=%v", raw, ok, err)
	}
	if raw, ok, err := st.SettingRaw("config/custom-background-image"); err != nil || !ok || raw != "local-image-bg-seed-06" {
		t.Fatalf("custom background setting=%q ok=%v err=%v", raw, ok, err)
	}
	if raw, ok, err := st.SettingRaw("__background_image__"); err != nil || !ok || !strings.HasPrefix(raw, "data:image/jpeg;base64,") {
		t.Fatalf("legacy background raw prefix ok=%v err=%v", ok, err)
	}
	var list map[string]any
	if code, list = call(h, "GET", "/api/background-images", ""); code != 200 || list["activeId"] != "bg-seed-06" {
		t.Fatalf("second list=%d %v", code, list)
	}
	if code, body = call(h, "PUT", "/api/background-images/bg-seed-01/active", "{}"); code != 200 || body["activeId"] != "bg-seed-01" {
		t.Fatalf("activate=%d %v", code, body)
	}
	raw, _, _ = st.SettingRaw("openbox/background-gallery")
	if !strings.Contains(raw, `"activeId":"bg-seed-01"`) {
		t.Fatalf("gallery after activate=%q", raw)
	}
	if code, body = call(h, "DELETE", "/api/background-image", ""); code != 200 {
		t.Fatalf("clear=%d %v", code, body)
	}
	raw, _, _ = st.SettingRaw("openbox/background-gallery")
	if !strings.Contains(raw, `"activeId":""`) {
		t.Fatalf("gallery after clear=%q", raw)
	}
	if _, list = call(h, "GET", "/api/background-images", ""); list["activeId"] != "" {
		t.Fatalf("cleared list=%v", list)
	}
}

func TestBackgroundGalleryValidation(t *testing.T) {
	h, _ := newHandler(t)
	for _, tc := range []struct {
		body string
		code int
		msg  string
	}{
		{`{}`, 400, "image must be a non-empty string"},
		{`{"image":123}`, 400, "image must be a non-empty string"},
		{`{"image":"hello"}`, 400, "不支持的图片格式，请上传 JPG、PNG、WebP、GIF 或 AVIF 图片"},
		{`{"image":"data:text/plain;base64,aGVsbG8="}`, 400, "不支持的图片格式，请上传 JPG、PNG、WebP、GIF 或 AVIF 图片"},
		{`{"image":"data:image/png;base64,QUJD"}`, 400, "图片内容与格式不匹配"},
	} {
		code, got := call(h, "POST", "/api/background-images", tc.body)
		if code != tc.code || got["message"] != tc.msg {
			t.Errorf("%s => %d %v", tc.body, code, got)
		}
	}
	code, got := call(h, "PUT", "/api/background-images/nope/active", "{}")
	if code != 400 || got["message"] != "无效的背景图 ID" {
		t.Fatalf("bad active id => %d %v", code, got)
	}
	code, got = call(h, "DELETE", "/api/background-images/bg-nope-xxxx", "")
	if code != 404 || got["message"] != "背景图不存在" {
		t.Fatalf("missing delete => %d %v", code, got)
	}
	var list map[string]any
	_, _ = call(h, "GET", "/api/background-images", "")
	if code, _ := call(h, "POST", "/api/background-images", `{"image":"`+tinyPNG+`"}`); code != 200 {
		t.Fatalf("tiny upload => %d", code)
	}
	_ = json.Unmarshal([]byte(`{}`), &list)
}
