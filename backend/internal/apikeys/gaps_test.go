package apikeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/secretseal"
)

func gapKey(t *testing.T, svc *Service, name, mode string, mods map[string][]string) (KeyItem, string) {
	t.Helper()
	item, secret, err := svc.CreateKey(KeyInput{Name: name, AccessMode: mode, Modules: mods})
	if err != nil {
		t.Fatalf("CreateKey %s: %v", name, err)
	}
	return item, secret
}

func serveKey(svc *Service, h http.Handler) http.Handler { return Require(svc)(h) }

func keyReq(method, target, token, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r.RemoteAddr = "192.168.2.50:12345"
	if token != "" {
		r.Header.Set("X-API-Key", token)
	}
	return r
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是 JSON: %q (%v)", rec.Body.String(), err)
	}
	return m
}

func asAPIError(err error) *Error {
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

func TestSealAADAndErrors(t *testing.T) {
	svc, dir := newTestService(t)
	item, secret := gapKey(t, svc, "seal", AccessReadOnly, map[string][]string{"logs": {"read"}})
	raw, err := os.ReadFile(filepath.Join(dir, ".api-key-seal"))
	if err != nil || len(raw) != 32 {
		t.Fatalf("seal file: %v %d", err, len(raw))
	}
	var keys keysFile
	if _, err := svc.Store.Load(keysStoreName, &keys); err != nil || len(keys.Items) != 1 {
		t.Fatalf("keys: %v", err)
	}
	got, err := secretseal.OpenWithKey(raw, keys.Items[0].KeyCipher, "openbox-api-key-v1:"+item.ID)
	if err != nil || got != secret {
		t.Fatalf("AAD 口径解不开: %q %v", got, err)
	}
	if _, err := secretseal.OpenWithKey(raw, keys.Items[0].KeyCipher, "openbox-api-key-v1:wrong"); !errors.Is(err, secretseal.ErrKeyMismatch) {
		t.Fatalf("错误 AAD 应不匹配: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, ".api-key-seal")); err != nil {
		t.Fatal(err)
	}
	svc2 := New(svc.Store, dir)
	svc2.PasswordEnabled = func() bool { return true }
	if _, err := svc2.RevealKey(item.ID); err == nil {
		t.Fatal("缺封存文件应报错")
	} else if ae := asAPIError(err); ae == nil || ae.Status != 409 || ae.Code != CodeSealMissing ||
		ae.Message != "本机缺少密钥封存文件，无法解密旧明文，请点击「轮换密钥」重新生成" {
		t.Fatalf("missing seal error=%+v", err)
	}
	if _, _, _, err := svc2.RotateKey(item.ID); err != nil {
		t.Fatalf("rotate with missing seal: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".api-key-seal")); err != nil || len(b) != 32 {
		t.Fatalf("rotate 未生成封存密钥: %v %d", err, len(b))
	}
	if err := os.WriteFile(filepath.Join(dir, ".api-key-seal"), []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc3 := New(svc.Store, dir)
	svc3.PasswordEnabled = func() bool { return true }
	if _, err := svc3.RevealKey(item.ID); err == nil {
		t.Fatal("换了封存密钥应报错")
	} else if ae := asAPIError(err); ae == nil || ae.Status != 409 || ae.Code != CodeSealMismatch ||
		ae.Message != "本机封存密钥已变更，旧密文无法解密，请点击「轮换密钥」重新生成" {
		t.Fatalf("mismatch seal error=%+v", err)
	}
}

func TestRateLimiterAndInvalidLimiter(t *testing.T) {
	svc, _ := newTestService(t)
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	_, secret := gapKey(t, svc, "rate", AccessReadOnly, map[string][]string{"logs": {"read"}})
	h := serveKey(svc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) }))

	for i := 0; i < 30; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, keyReq("GET", "/api/health", secret, ""))
		if rec.Code != 200 {
			t.Fatalf("第 %d 次应 200: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/health", secret, ""))
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("第 31 次应 429/Retry-After=1: %d hdr=%q %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
	m := decodeMap(t, rec)
	if m["code"] != CodeRateLimited || m["message"] != "API Key 请求速率超限，请稍后重试" || m["retryAfter"] != float64(1) {
		t.Fatalf("429 body=%v", m)
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("429 headers=%v", rec.Header())
	}
	now = now.Add(500 * time.Millisecond)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/health", secret, ""))
	if rec.Code != 200 {
		t.Fatalf("500ms 后应补回 1 个令牌: %d %s", rec.Code, rec.Body)
	}

	now = now.Add(2 * time.Second)
	for i := 0; i < 19; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, keyReq("GET", "/api/health", "obk_bad", ""))
		if rec.Code != 401 || decodeMap(t, rec)["code"] != CodeInvalidKey {
			t.Fatalf("第 %d 次无效凭据应 401 INVALID: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/health", "obk_bad", ""))
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "900" {
		t.Fatalf("第 20 次应 429 retryAfter=900: %d %s", rec.Code, rec.Body)
	}
	m = decodeMap(t, rec)
	if m["message"] != "无效凭据尝试过于频繁，请稍后重试" || m["retryAfter"] != float64(900) {
		t.Fatalf("invalid limiter body=%v", m)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/health", secret, ""))
	if rec.Code != 200 {
		t.Fatalf("锁定期间有效 Key 应可用: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/openbox/groups?api_key=x", secret, ""))
	if rec.Code != 429 {
		t.Fatalf("查询参数传 Key 锁定时应 429: %d %s", rec.Code, rec.Body)
	}
	now = now.Add(900 * time.Second)
	for _, q := range []string{"api_key=x", "apikey=x", "token=obk_1234567890"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, keyReq("GET", "/api/health?"+q, secret, ""))
		if rec.Code != 401 || decodeMap(t, rec)["code"] != CodeQueryForbidden {
			t.Fatalf("?%s 应 401 QUERY_FORBIDDEN: %d %s", q, rec.Code, rec.Body)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/health?token=abc", secret, ""))
	if rec.Code != 200 {
		t.Fatalf("?token=abc 不该按 Key 处理: %d %s", rec.Code, rec.Body)
	}
}

func TestHeavyGateBeforeScope(t *testing.T) {
	svc, _ := newTestService(t)
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	_, secret := gapKey(t, svc, "heavy", AccessReadOnly, map[string][]string{"logs": {"read"}})
	h := serveKey(svc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, keyReq("GET", "/api/openbox/diagnostics", secret, ""))
		if rec.Code != 403 || decodeMap(t, rec)["code"] != CodeScopeDenied {
			t.Fatalf("前两次应先报 SCOPE_DENIED: %d %s", rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/openbox/diagnostics", secret, ""))
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "10" {
		t.Fatalf("第 3 次重型请求应 429 retryAfter=10(先于 scope): %d %s", rec.Code, rec.Body)
	}
	m := decodeMap(t, rec)
	if m["code"] != CodeRateLimited || m["message"] != "API Key 请求速率超限，请稍后重试" || m["retryAfter"] != float64(10) {
		t.Fatalf("heavy gate body=%v", m)
	}
	now = now.Add(1 * time.Second)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/openbox/diagnostics", secret, ""))
	if rec.Code != 429 || decodeMap(t, rec)["retryAfter"] != float64(9) {
		t.Fatalf("1s 后 retryAfter 应为 9: %d %s", rec.Code, rec.Body)
	}
	now = now.Add(9 * time.Second)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/openbox/diagnostics", secret, ""))
	if rec.Code != 403 {
		t.Fatalf("10s 后窗口过期应回到 SCOPE_DENIED: %d %s", rec.Code, rec.Body)
	}
}

func TestRoutePolicyMatrix(t *testing.T) {
	svc, _ := newTestService(t)
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	_, secret := gapKey(t, svc, "matrix", AccessReadOnly, map[string][]string{"logs": {"read"}})
	h := serveKey(svc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	type tc struct {
		method, path string
		status       int
		code         string
		scopes       []string
		hard         bool
	}
	cases := []tc{
		{"POST", "/api/openbox/client-config/file", 403, CodeScopeDenied, []string{"client_apps:write"}, false},
		{"POST", "/api/openbox/client-config/rotate", 403, CodeScopeDenied, []string{"client_apps:write"}, false},
		{"GET", "/api/openbox/client-config", 403, CodeScopeDenied, []string{"client_apps:read"}, false},
		{"GET", "/api/openbox/dns-filter/preview", 403, CodeScopeDenied, []string{"dns:write"}, false},
		{"POST", "/api/openbox/subscriptions/node-share", 403, CodeScopeDenied, []string{"subscriptions:read"}, false},
		{"GET", "/api/openbox/rulesets/import", 403, CodeScopeDenied, []string{"routing:write"}, false},
		{"GET", "/api/openbox/rulesets/preview", 403, CodeScopeDenied, []string{"routing:write"}, false},
		{"POST", "/api/openbox/rulesets/refresh", 403, CodeScopeDenied, []string{"routing:write"}, false},
		{"GET", "/api/openbox/kernel/switch/preflight", 403, CodeScopeDenied, []string{"kernel:write"}, false},
		{"GET", "/api/openbox/servers/port-check", 403, CodeScopeDenied, []string{"share:read"}, false},
		{"POST", "/api/openbox/servers/port-check", 403, CodeScopeDenied, []string{"share:read"}, false},
		{"GET", "/api/openbox/node-info/x", 403, CodeScopeDenied, []string{"proxies:read"}, false},
		{"POST", "/api/openbox/node-info/x", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/openbox/node-info/x/unlock", 403, CodeScopeDenied, []string{"proxies:read"}, false},
		{"POST", "/api/openbox/node-info/x/unlock", 403, CodeScopeDenied, []string{"proxies:write"}, false},
		{"POST", "/api/openbox/node-info/x/entry-country", 403, CodeRouteHardBlocked, nil, true},
		{"POST", "/api/openbox/node-info/sharing/1.2.3.4", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/openbox/clients", 403, CodeScopeDenied, []string{"connections:read", "clients:read"}, false},
		{"GET", "/api/openbox/site-latency", 403, CodeScopeDenied, []string{"overview:write"}, false},
		{"GET", "/api/openbox/site-latency/history", 403, CodeScopeDenied, []string{"overview:read"}, false},
		{"GET", "/api/openbox/traffic/day", 403, CodeScopeDenied, []string{"overview:read"}, false},
		{"GET", "/api/openbox/service/status", 403, CodeScopeDenied, []string{"overview:read", "kernel:read"}, false},
		{"GET", "/api/openbox/backup", 403, CodeScopeDenied, []string{"backup:read"}, false},
		{"POST", "/api/openbox/factory-reset", 403, CodeScopeDenied, []string{"backup:write"}, false},
		{"GET", "/api/openbox/rulesets/raw", 403, CodeRouteHardBlocked, nil, true},
		{"POST", "/api/openbox/rulesets/check", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/openbox/rulesets/refresh/status", 403, CodeRouteHardBlocked, nil, true},
		{"POST", "/api/openbox/servers/abc/reveal", 403, CodeRouteHardBlocked, nil, true},
		{"POST", "/api/openbox/client-app/share-codes", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/openbox/activation", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/nope", 403, CodeRouteHardBlocked, nil, true},
		{"GET", "/api/open/logs/recent", 200, "", nil, false},
	}
	for _, c := range cases {
		now = now.Add(time.Hour)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, keyReq(c.method, c.path, secret, ""))
		if rec.Code != c.status {
			t.Errorf("%s %s status=%d want %d body=%s", c.method, c.path, rec.Code, c.status, rec.Body)
			continue
		}
		if c.code == "" {
			continue
		}
		m := decodeMap(t, rec)
		if m["code"] != c.code {
			t.Errorf("%s %s code=%v want %s body=%s", c.method, c.path, m["code"], c.code, rec.Body)
		}
		if c.hard {
			if m["hardBlocked"] != true {
				t.Errorf("%s %s 缺 hardBlocked=true", c.method, c.path)
			}
			continue
		}
		rs, _ := m["requiredScopes"].([]any)
		if len(rs) != len(c.scopes) {
			t.Errorf("%s %s requiredScopes=%v want %v", c.method, c.path, rs, c.scopes)
			continue
		}
		for i := range rs {
			if rs[i] != c.scopes[i] {
				t.Errorf("%s %s requiredScopes=%v want %v", c.method, c.path, rs, c.scopes)
			}
		}
	}
}

func TestProfileFieldScopesAndAudit(t *testing.T) {
	svc, _ := newTestService(t)
	_, rw := gapKey(t, svc, "routew", AccessReadWrite, map[string][]string{"routing": {"write"}})
	var lastBody string
	h := serveKey(svc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		lastBody = string(b)
		w.WriteHeader(200)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("PUT", "/api/openbox/profile", rw, `{"autoRestart":{"enabled":false},"routing":{},"dns":{"mode":"hijack"}}`))
	if rec.Code != 403 {
		t.Fatalf("字段越权应 403: %d %s", rec.Code, rec.Body)
	}
	m := decodeMap(t, rec)
	if m["code"] != CodeScopeDenied || m["message"] != "当前 API Key 无权修改以下配置字段：autoRestart, dns" {
		t.Fatalf("字段越权 body=%v", m)
	}
	df, _ := m["deniedFields"].([]any)
	if len(df) != 2 || df[0] != "autoRestart" || df[1] != "dns" {
		t.Fatalf("deniedFields=%v", df)
	}
	rs, _ := m["requiredScopes"].([]any)
	if len(rs) != 2 || rs[0] != "dns:write" || rs[1] != "kernel:write" {
		t.Fatalf("requiredScopes=%v", rs)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("PUT", "/api/openbox/profile", rw, `{"custom":{},"nodePorts":{}}`))
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"deniedFields":["custom","nodePorts"]`) || strings.Contains(rec.Body.String(), "requiredScopes") {
		t.Fatalf("管理员字段拒绝形状: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("PUT", "/api/openbox/profile", rw, `{"routing":{},"unknownField":1}`))
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"deniedFields":["unknownField"]`) || strings.Contains(rec.Body.String(), "requiredScopes") {
		t.Fatalf("未知字段应被拒绝且无 requiredScopes: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("PUT", "/api/openbox/profile", rw, `{"routing":{}}`))
	if rec.Code != 200 || !strings.Contains(lastBody, `"routing"`) {
		t.Fatalf("字段校验不应吞请求体: %d %q", rec.Code, lastBody)
	}
	audit, err := svc.QueryAudit(AuditQuery{Source: "persistent", PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	var foundDenied, foundWrite bool
	for _, e := range audit.Items {
		if e.Event == "api_denied" && e.Method == "PUT" && e.Detail == "" && e.Status == 403 {
			foundDenied = true
		}
		if e.Event == "api_write" && e.Path == "/api/openbox/profile" && e.Status == 200 {
			if len(e.Fields) == 1 && e.Fields[0] == "routing" {
				foundWrite = true
			}
		}
	}
	if !foundDenied || !foundWrite {
		t.Fatalf("审计字段不符: denied=%v write=%v items=%+v", foundDenied, foundWrite, audit.Items)
	}
	_, ro := gapKey(t, svc, "profile-ro", AccessReadOnly, map[string][]string{"logs": {"read"}})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("PUT", "/api/openbox/profile", ro, `{"routing":{}}`))
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "deniedFields") || !strings.Contains(rec.Body.String(), `"routing:write"`) {
		t.Fatalf("路由级拒绝: %d %s", rec.Code, rec.Body)
	}
}

func TestCSRFAndPasswordDisabled(t *testing.T) {
	svc, _ := newTestService(t)
	mux := http.NewServeMux()
	Register(mux, svc)
	do := func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "example.com:3036"
		req.RemoteAddr = "192.168.2.50:12345"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	body := `{"name":"g","accessMode":"read_only","modules":{"logs":["read"]}}`
	for name, hdr := range map[string]map[string]string{
		"无 Origin":        nil,
		"Origin 端口不同":     {"Origin": "http://example.com:9999"},
		"Origin null":     {"Origin": "null"},
		"Origin 多个":       {"Origin": "http://example.com:3036 http://evil.com"},
		"Sec-Fetch 跨站":    {"Origin": "http://example.com:3036", "Sec-Fetch-Site": "cross-site"},
		"Referer 跨站":      {"Referer": "http://evil.com:3036/x"},
		"Origin 用户信息不同端口": {"Origin": "http://u@example.com:80"},
	} {
		rec := do("POST", "/api/openbox/api-key-groups", body, hdr)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "INVALID_REQUEST") || !strings.Contains(rec.Body.String(), "跨源请求已被拒绝（CSRF 校验未通过）") {
			t.Fatalf("%s 应被 CSRF 拒绝: %d %s", name, rec.Code, rec.Body)
		}
	}
	i := 0
	for name, hdr := range map[string]map[string]string{
		"Origin 同源":            {"Origin": "http://example.com:3036"},
		"Origin https 同主机":     {"Origin": "https://example.com:3036"},
		"Origin 尾斜杠":           {"Origin": "http://example.com:3036/"},
		"Referer 同源":           {"Referer": "http://example.com:3036/settings"},
		"Sec-Fetch 同源同 Origin": {"Origin": "http://example.com:3036", "Sec-Fetch-Site": "same-origin"},
	} {
		i++
		b := fmt.Sprintf(`{"name":"g%d","accessMode":"read_only","modules":{"logs":["read"]}}`, i)
		rec := do("POST", "/api/openbox/api-key-groups", b, hdr)
		if rec.Code != 201 {
			t.Fatalf("%s 应通过: %d %s", name, rec.Code, rec.Body)
		}
	}
	svc.PasswordEnabled = func() bool { return false }
	rec := do("GET", "/api/openbox/api-keys", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"passwordAuthEnabled":false`) {
		t.Fatalf("关闭密码保护时列表: %d %s", rec.Code, rec.Body)
	}
	rec = do("DELETE", "/api/openbox/api-keys/key_nope", "", nil)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"code":"ACCESS_PASSWORD_DISABLED"`) || !strings.Contains(rec.Body.String(), "请先开启访问密码后再管理 API Key 或查看明文") {
		t.Fatalf("关闭密码保护时写接口: %d %s", rec.Code, rec.Body)
	}
}

func TestStreamRevocationAndCap(t *testing.T) {
	svc, _ := newTestService(t)
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	item, secret := gapKey(t, svc, "stream", AccessReadOnly, map[string][]string{"subscriptions": {"read"}})
	blocking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ts := httptest.NewServer(serveKey(svc, blocking))
	defer ts.Close()
	client := &http.Client{}
	type res struct {
		status int
		body   string
		hdr    http.Header
		err    error
	}
	openStream := func() chan res {
		ch := make(chan res, 1)
		go func() {
			req, _ := http.NewRequest("GET", ts.URL+"/api/openbox/subscriptions/updates", nil)
			req.Header.Set("X-API-Key", secret)
			resp, err := client.Do(req)
			if err != nil {
				ch <- res{err: err}
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			ch <- res{status: resp.StatusCode, body: string(b), hdr: resp.Header}
		}()
		return ch
	}
	waitActive := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			list, _ := svc.ListKeys()
			for _, k := range list {
				if k.ID == item.ID && k.ActiveStreams == want {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		list, _ := svc.ListKeys()
		t.Fatalf("activeStreams 未到 %d: %+v", want, list)
	}
	var chs []chan res
	for i := 0; i < 4; i++ {
		chs = append(chs, openStream())
	}
	waitActive(4)
	req, _ := http.NewRequest("GET", ts.URL+"/api/openbox/subscriptions/updates", nil)
	req.Header.Set("X-API-Key", secret)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "5" || !strings.Contains(string(b), `"message":"API Key 订阅更新长轮询连接数已达上限"`) || !strings.Contains(string(b), `"retryAfter":5`) {
		t.Fatalf("第 5 条流应 429 上限: %d %s", resp.StatusCode, b)
	}
	rw := AccessReadWrite
	_, revoked, err := svc.UpdateKey(item.ID, KeyPatch{AccessMode: &rw, Modules: map[string][]string{"subscriptions": {"read"}, "logs": {"read"}}, HasModules: true})
	if err != nil || revoked != 4 {
		t.Fatalf("改权限应撤销 4 条流: revoked=%d err=%v", revoked, err)
	}
	for _, ch := range chs {
		r := <-ch
		if r.err != nil || r.status != 403 || !strings.Contains(r.body, `"code":"SCOPE_DENIED"`) || !strings.Contains(r.body, `"message":"API Key 权限已变更，订阅更新连接已中断"`) {
			t.Fatalf("权限变更中断流响应: %+v", r)
		}
	}
	waitActive(0)
	ch := openStream()
	waitActive(1)
	exp := 5
	if _, revoked, err := svc.UpdateKey(item.ID, KeyPatch{ExpiresInDays: &exp}); err != nil || revoked != 1 {
		t.Fatalf("改有效期应撤销 1 条: %d %v", revoked, err)
	}
	if r := <-ch; r.err != nil || r.status != 401 || !strings.Contains(r.body, `"code":"API_KEY_DISABLED"`) || !strings.Contains(r.body, `"message":"API Key 已被停用或吊销"`) {
		t.Fatalf("过期时间变更中断流响应: %+v", r)
	}
	ch = openStream()
	waitActive(1)
	if _, revoked, err := svc.DeleteKey(item.ID); err != nil || revoked != 1 {
		t.Fatalf("删除应撤销 1 条: %d %v", revoked, err)
	}
	if r := <-ch; r.err != nil || r.status != 401 || !strings.Contains(r.body, `"code":"API_KEY_DISABLED"`) {
		t.Fatalf("删除中断流响应: %+v", r)
	}
}

func strPtr(s string) *string { return &s }

func TestValidationBoundariesAndAuditQuery(t *testing.T) {
	svc, _ := newTestService(t)
	expectErr := func(err error, status int, code, msg string) {
		t.Helper()
		ae := asAPIError(err)
		if ae == nil || ae.Status != status || ae.Code != code || (msg != "" && ae.Message != msg) {
			t.Fatalf("err=%+v want %d %s %q", err, status, code, msg)
		}
	}
	_, err := svc.CreateGroup("", "", "", map[string][]string{"logs": {"read"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "名称不能为空")
	_, err = svc.CreateGroup(strings.Repeat("x", 65), "", "", map[string][]string{"logs": {"read"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "名称长度不能超过 64 个字符")
	_, err = svc.CreateGroup("g", strings.Repeat("d", 257), "", map[string][]string{"logs": {"read"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "权限组说明不能超过 256 个字符")
	_, err = svc.CreateGroup("g", "", "weird", map[string][]string{"logs": {"read"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "无效的访问模式，仅支持 read_only 或 read_write")
	_, err = svc.CreateGroup("g", "", "", map[string][]string{"bogus": {"read"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "未知权限模块：bogus")
	_, err = svc.CreateGroup("g", "", "", map[string][]string{"overview": {"admin"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "模块 overview 包含无效动作：admin")
	_, err = svc.CreateGroup("g", "", "", map[string][]string{"logs": {"write"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "模块 logs 为纯只读模块，不支持写权限")
	_, err = svc.CreateGroup("g", "", AccessReadOnly, map[string][]string{"overview": {"write"}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "仅读权限组不允许包含写权限")
	_, err = svc.CreateGroup("g", "", AccessReadOnly, map[string][]string{})
	expectErr(err, 400, "INVALID_PERMISSIONS", "权限组至少需要勾选一项模块权限")
	g, err := svc.CreateGroup("CaseGrp", "", AccessReadOnly, map[string][]string{"logs": {"read"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CreateGroup("casegrp", "", AccessReadOnly, map[string][]string{"logs": {"read"}})
	expectErr(err, 409, "NAME_CONFLICT", "已存在同名权限组：casegrp")

	_, _, err = svc.CreateKey(KeyInput{Name: "", Modules: map[string][]string{"logs": {"read"}}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "名称不能为空")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", GroupID: g.ID, Modules: map[string][]string{"logs": {"read"}}})
	expectErr(err, 400, "INVALID_REQUEST", "不能同时指定权限组和自定义模块权限")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", GroupID: "grp_nope"})
	expectErr(err, 400, "INVALID_REQUEST", "所选权限组不存在")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", AccessMode: AccessReadOnly, Modules: map[string][]string{}})
	expectErr(err, 400, "INVALID_REQUEST", "请选择权限组或至少勾选一项模块权限")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", AccessMode: AccessReadOnly, Modules: map[string][]string{"overview": {}}})
	expectErr(err, 400, "INVALID_PERMISSIONS", "权限组至少需要勾选一项模块权限")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", AccessMode: AccessReadOnly, Modules: map[string][]string{"logs": {"read"}}, HasExpiry: true, ExpiresInDays: -1})
	expectErr(err, 400, "INVALID_REQUEST", "有效期天数必须在 0 到 3650 之间")
	_, _, err = svc.CreateKey(KeyInput{Name: "k", AccessMode: AccessReadOnly, Modules: map[string][]string{"logs": {"read"}}, HasExpiry: true, ExpiresInDays: 3651})
	expectErr(err, 400, "INVALID_REQUEST", "有效期天数必须在 0 到 3650 之间")
	k, _, err := svc.CreateKey(KeyInput{Name: "CaseKey", GroupID: g.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.CreateKey(KeyInput{Name: "casekey", GroupID: g.ID})
	expectErr(err, 409, "NAME_CONFLICT", "已存在同名 API Key：casekey")
	_, err = svc.DeleteGroup(g.ID)
	expectErr(err, 409, "GROUP_IN_USE", "该权限组仍绑定了 1 个 API Key，请先解绑或删除后再移除")
	ro := AccessReadWrite
	_, _, err = svc.UpdateKey(k.ID, KeyPatch{AccessMode: &ro})
	expectErr(err, 400, "INVALID_REQUEST", "已绑定权限组的密钥不支持单独修改访问模式")
	_, _, err = svc.UpdateKey(k.ID, KeyPatch{GroupID: strPtr("grp_nope")})
	expectErr(err, 400, "INVALID_REQUEST", "所选权限组不存在")
	_, _, err = svc.UpdateKey("key_nope", KeyPatch{})
	expectErr(err, 404, "NOT_FOUND", "API Key 不存在")

	mux := http.NewServeMux()
	Register(mux, svc)
	apiCall := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := apiCall("PATCH", "/api/openbox/api-keys/"+k.ID, `{"enabled":false}`); rec.Code != 200 {
		t.Fatalf("disable via api: %d %s", rec.Code, rec.Body)
	}
	if rec := apiCall("PATCH", "/api/openbox/api-keys/"+k.ID, `{"name":"renamed"}`); rec.Code != 200 {
		t.Fatalf("rename via api: %d %s", rec.Code, rec.Body)
	}
	audit, err := svc.QueryAudit(AuditQuery{Source: "persistent", KeyID: k.ID, PageSize: 999})
	if err != nil {
		t.Fatal(err)
	}
	if audit.PageSize != 100 {
		t.Fatalf("pageSize 上限应为 100: %d", audit.PageSize)
	}
	var details []string
	for _, e := range audit.Items {
		if e.Event == "key_updated" {
			details = append(details, e.Detail)
		}
	}
	joined := strings.Join(details, "|")
	if !strings.Contains(joined, "enabled=false revokedStreams=0") {
		t.Fatalf("key_updated detail=%q", joined)
	}
	if _, err := svc.QueryAudit(AuditQuery{Source: "bogus"}); err == nil {
		t.Fatal("非法 source 应报错")
	} else if ae := asAPIError(err); ae == nil || ae.Status != 400 || ae.Code != "INVALID_REQUEST" || ae.Message != "无效的审计来源参数，仅支持 persistent 或 rejections" {
		t.Fatalf("非法 source err=%+v", err)
	}
	for _, q := range []string{k.ID, "key_updated enabled=false"} {
		res, err := svc.QueryAudit(AuditQuery{Source: "persistent", Q: q, PageSize: 100})
		if err != nil {
			t.Fatal(err)
		}
		if res.Total == 0 {
			t.Fatalf("q=%q 应有结果", q)
		}
	}
	res, _ := svc.QueryAudit(AuditQuery{Source: "persistent", Q: "key_updated 409", PageSize: 100})
	if res.Total != 0 {
		t.Fatalf("多词应 AND: %d", res.Total)
	}
}

func TestOpenEndpoints(t *testing.T) {
	svc, _ := newTestService(t)
	_, secret := gapKey(t, svc, "open", AccessReadOnly, map[string][]string{"overview": {"read"}, "logs": {"read"}})
	mux := http.NewServeMux()
	RegisterOpen(mux, OpenDeps{
		Version:      "v0.1.526",
		RouterKernel: func() string { return "sing-box" },
		RecentLogs: func(ctx context.Context, source string, limit int) ([]string, bool, error) {
			return []string{"line-" + source + "-" + fmt.Sprint(limit)}, false, nil
		},
	})
	h := serveKey(svc, mux)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/whoami", secret, ""))
	if rec.Code != 200 {
		t.Fatalf("whoami: %d %s", rec.Code, rec.Body)
	}
	m := decodeMap(t, rec)
	if m["kind"] != "api_key" || m["keyName"] != "open" || m["openboxVersion"] != "v0.1.526" || m["routerKernel"] != "sing-box" || m["accessMode"] != "read_only" || m["scopes"] == nil {
		t.Fatalf("whoami body=%v", m)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/manifest", secret, ""))
	if rec.Code != 200 {
		t.Fatalf("manifest: %d %s", rec.Code, rec.Body)
	}
	mm := decodeMap(t, rec)
	if mm["schema"] != float64(1) || mm["version"] != "v0.1.526" || mm["accessMode"] != "read_only" {
		t.Fatalf("manifest=%v", mm)
	}
	mods, _ := mm["modules"].([]any)
	if len(mods) != 2 {
		t.Fatalf("manifest 应只含 2 个模块: %v", mods)
	}
	common, _ := mm["common"].([]any)
	if len(common) != 3 {
		t.Fatalf("common(无 profile 读权限)=%v", common)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/logs/recent?source=panel&limit=3", secret, ""))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"line-panel-3"`) || !strings.Contains(rec.Body.String(), `"truncated":false`) {
		t.Fatalf("logs recent: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/logs/recent?source=bogus", secret, ""))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "source 仅支持 kernel、panel 或 all") {
		t.Fatalf("logs source 校验: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/logs/recent?limit=abc", secret, ""))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "limit 必须是整数（1..100）") {
		t.Fatalf("logs limit 校验: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/logs/recent?limit=1000", secret, ""))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"limit":100`) {
		t.Fatalf("logs limit clamp: %d %s", rec.Code, rec.Body)
	}
	_, ov := gapKey(t, svc, "ov", AccessReadOnly, map[string][]string{"overview": {"read"}})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/logs/recent", ov, ""))
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"logs:read"`) {
		t.Fatalf("logs recent 需 logs:read: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, keyReq("GET", "/api/open/whoami", ov, ""))
	if rec.Code != 200 {
		t.Fatalf("whoami 任意 Key 可访问: %d %s", rec.Code, rec.Body)
	}
}
