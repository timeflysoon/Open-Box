package apikeys

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func newTestService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := New(st, dir)
	svc.PasswordEnabled = func() bool { return true }
	return svc, dir
}

func TestGroupKeyLifecycle(t *testing.T) {
	svc, dir := newTestService(t)
	g, err := svc.CreateGroup("只读组", "desc", AccessReadOnly, map[string][]string{"overview": {"read"}, "proxies": {"read"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.ID, "grp_") || len(g.Scopes) != 2 || g.Scopes[0] != "overview:read" || g.BoundKeyCount != 0 {
		t.Fatalf("group=%+v", g)
	}
	item, secret, err := svc.CreateKey(KeyInput{Name: "监控", GroupID: g.ID, HasExpiry: true, ExpiresInDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(item.ID, "key_") || !strings.HasPrefix(secret, "obk_") || len(secret) != 47 {
		t.Fatalf("item=%+v secret=%q", item, secret)
	}
	if item.GroupName != "只读组" || len(item.Modules) != 2 || item.ExpiresAt == "" || item.Expired {
		t.Fatalf("item=%+v", item)
	}
	if !strings.HasPrefix(item.KeyPrefix, "obk_") || !strings.Contains(item.KeyPrefix, "••••••••") || strings.Contains(item.KeyPrefix, secret[8:12]) {
		t.Fatalf("prefix=%q", item.KeyPrefix)
	}
	// 本地封存密钥文件
	if b, err := os.ReadFile(filepath.Join(dir, ".api-key-seal")); err != nil || len(b) != 32 {
		t.Fatalf("seal file: %v len=%d", err, len(b))
	}
	got, err := svc.RevealKey(item.ID)
	if err != nil || got != secret {
		t.Fatalf("reveal=%q err=%v", got, err)
	}
	ar, err := svc.AuthenticateToken(secret)
	if err != nil || ar.KeyID != item.ID || len(ar.Scopes) != 2 {
		t.Fatalf("auth=%+v err=%v", ar, err)
	}
	if _, err := svc.AuthenticateToken("obk_invalid"); err == nil {
		t.Fatal("invalid key should fail")
	}
	// 更新权限组后绑定 key 实时获得写权限
	g2, revoked, err := svc.UpdateGroup(g.ID, "只读组", "desc", AccessWriteMode(), map[string][]string{"overview": {"read", "write"}, "proxies": {"read"}})
	if err != nil || revoked != 0 || !strings.Contains(strings.Join(g2.Scopes, ","), "overview:write") {
		t.Fatalf("g2=%+v revoked=%d err=%v", g2, revoked, err)
	}
	ar, _ = svc.AuthenticateToken(secret)
	if !allowsAny(ar, []string{"overview:write"}) {
		t.Fatalf("group update should grant write: %+v", ar)
	}
	// 轮换后旧密钥失效
	ritem, newSecret, _, err := svc.RotateKey(item.ID)
	if err != nil || newSecret == secret || ritem.KeyPrefix == item.KeyPrefix {
		t.Fatalf("rotate=%+v err=%v", ritem, err)
	}
	if _, err := svc.AuthenticateToken(secret); err == nil {
		t.Fatal("old secret should fail after rotate")
	}
	if _, err := svc.AuthenticateToken(newSecret); err != nil {
		t.Fatalf("new secret should work: %v", err)
	}
	// 不能删除仍被绑定的权限组
	if _, err := svc.DeleteGroup(g.ID); err == nil {
		t.Fatal("bound group delete should fail")
	}
	// 停用/启用
	off := false
	upd, _, err := svc.UpdateKey(item.ID, KeyPatch{Enabled: &off})
	if err != nil || upd.Enabled {
		t.Fatalf("disable: %+v %v", upd, err)
	}
	if _, err := svc.AuthenticateToken(newSecret); err == nil || !strings.Contains(err.Error(), "已停用") {
		t.Fatalf("disabled key auth err=%v", err)
	}
	on := true
	if _, _, err := svc.UpdateKey(item.ID, KeyPatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if disabled, _, err := svc.DisableAll(); err != nil || disabled != 1 {
		t.Fatalf("disable all=%d err=%v", disabled, err)
	}
	if _, _, err := svc.DeleteKey(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
}

func AccessWriteMode() string { return AccessReadWrite }

func TestMiddlewareScopesAuditAndRejections(t *testing.T) {
	svc, _ := newTestService(t)
	// 只读 logs 的密钥:访问 profile 被拒并记录 api_denied,访问 api-keys 永远拒绝
	_, secret, err := svc.CreateKey(KeyInput{Name: "日志", AccessMode: AccessReadOnly, Modules: map[string][]string{"logs": {"read"}}})
	if err != nil {
		t.Fatal(err)
	}
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) })
	h := Require(svc)(okHandler)
	do := func(method, p, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, p, strings.NewReader("{}"))
		req.RemoteAddr = "192.168.2.50:12345"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("GET", "/api/health", secret); rec.Code != 200 {
		t.Fatalf("health %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/openbox/profile", secret); rec.Code != 403 || !strings.Contains(rec.Body.String(), `"SCOPE_DENIED"`) || !strings.Contains(rec.Body.String(), `"requiredScopes"`) {
		t.Fatalf("profile %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/openbox/api-keys", secret); rec.Code != 403 || !strings.Contains(rec.Body.String(), `"ROUTE_HARD_BLOCKED"`) {
		t.Fatalf("api-keys %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/auth/change-password", secret); rec.Code != 403 || !strings.Contains(rec.Body.String(), `"hardBlocked":true`) {
		t.Fatalf("change-password %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/openbox/profile", "obk_bad"); rec.Code != 401 || !strings.Contains(rec.Body.String(), `"API_KEY_INVALID"`) {
		t.Fatalf("bad key %d %s", rec.Code, rec.Body)
	}
	// 拒绝遥测聚合
	res, err := svc.QueryAudit(AuditQuery{Source: "rejections"})
	if err != nil || res.Total != 1 || res.Rejections[0].Code != CodeInvalidKey || res.Rejections[0].Count != 1 {
		t.Fatalf("rejections=%+v err=%v", res, err)
	}
	// 写权限的密钥:允许写接口并产生 api_write 审计
	_, rw, err := svc.CreateKey(KeyInput{Name: "读写", AccessMode: AccessReadWrite, Modules: map[string][]string{"routing": {"read", "write"}}})
	if err != nil {
		t.Fatal(err)
	}
	if rec := do("PUT", "/api/openbox/profile", rw); rec.Code != 200 {
		t.Fatalf("rw profile %d %s", rec.Code, rec.Body)
	}
	audit, err := svc.QueryAudit(AuditQuery{Source: "persistent", PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	events := map[string]int{}
	for _, e := range audit.Items {
		events[e.Event]++
	}
	if events["api_denied"] < 3 || events["api_write"] != 1 {
		b, _ := json.Marshal(audit.Items)
		t.Fatalf("audit events=%v items=%s", events, b)
	}
	// 列表字段形状
	list, err := svc.ListKeys()
	if err != nil || len(list) != 2 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
}

var _ = context.Background
