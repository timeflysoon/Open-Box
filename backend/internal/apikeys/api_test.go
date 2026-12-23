package apikeys

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIHandlersCRUD(t *testing.T) {
	svc, _ := newTestService(t)
	mux := http.NewServeMux()
	Register(mux, svc)
	do := func(method, p, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, p, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
		req.RemoteAddr = "192.168.2.50:12345"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	// 权限组
	rec := do("POST", "/api/openbox/api-key-groups", `{"name":"只读组","description":"d","accessMode":"read_only","modules":{"overview":["read"]}}`)
	if rec.Code != 201 {
		t.Fatalf("create group %d %s", rec.Code, rec.Body)
	}
	var gr struct {
		Item GroupItem `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &gr)
	gid := gr.Item.ID
	if gid == "" || gr.Item.AccessMode != "read_only" || len(gr.Item.Scopes) != 1 {
		t.Fatalf("group=%+v", gr.Item)
	}
	// 只读组不能带写
	rec = do("POST", "/api/openbox/api-key-groups", `{"name":"x","accessMode":"read_only","modules":{"overview":["read","write"]}}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "INVALID_PERMISSIONS") {
		t.Fatalf("readonly write %d %s", rec.Code, rec.Body)
	}
	// 创建 key
	rec = do("POST", "/api/openbox/api-keys", `{"name":"监控","groupId":"`+gid+`","expiresInDays":7}`)
	if rec.Code != 201 {
		t.Fatalf("create key %d %s", rec.Code, rec.Body)
	}
	var kr struct {
		Item   KeyItem `json:"item"`
		Secret string  `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &kr)
	kid := kr.Item.ID
	if kid == "" || !strings.HasPrefix(kr.Secret, "obk_") || kr.Item.GroupName != "只读组" {
		t.Fatalf("key=%+v secret=%q", kr.Item, kr.Secret)
	}
	// 尽量打开响应头 no-store
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control=%q", rec.Header().Get("Cache-Control"))
	}
	// 列表
	rec = do("GET", "/api/openbox/api-keys", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"maxKeys":32`) || !strings.Contains(rec.Body.String(), `"passwordAuthEnabled":true`) {
		t.Fatalf("list keys %d %s", rec.Code, rec.Body)
	}
	// reveal
	rec = do("POST", "/api/openbox/api-keys/"+kid+"/reveal", `{}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), kr.Secret) {
		t.Fatalf("reveal %d %s", rec.Code, rec.Body)
	}
	// 修改启停
	rec = do("PATCH", "/api/openbox/api-keys/"+kid, `{"enabled":false}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"revokedStreams":0`) {
		t.Fatalf("disable %d %s", rec.Code, rec.Body)
	}
	// 轮换
	rec = do("POST", "/api/openbox/api-keys/"+kid+"/rotate", `{}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"secret":"obk_`) {
		t.Fatalf("rotate %d %s", rec.Code, rec.Body)
	}
	// 停用全部
	rec = do("POST", "/api/openbox/api-keys/disable-all", `{}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("disable-all %d %s", rec.Code, rec.Body)
	}
	// 审计
	rec = do("GET", "/api/openbox/api-keys/audit?pageSize=100", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"event":"key_created"`) || !strings.Contains(rec.Body.String(), `"event":"key_rotated"`) || !strings.Contains(rec.Body.String(), `"event":"key_disable_all"`) {
		t.Fatalf("audit %d %s", rec.Code, rec.Body)
	}
	// 删除密钥和组
	if rec := do("DELETE", "/api/openbox/api-keys/"+kid, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("delete key %d %s", rec.Code, rec.Body)
	}
	if rec := do("DELETE", "/api/openbox/api-key-groups/"+gid, ""); rec.Code != 200 {
		t.Fatalf("delete group %d %s", rec.Code, rec.Body)
	}
	// 错误码
	if rec := do("POST", "/api/openbox/api-keys", `{"name":"x","accessMode":"read_only","modules":{}}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), `"code":"INVALID_REQUEST"`) {
		t.Fatalf("bad key body %d %s", rec.Code, rec.Body)
	}
}
