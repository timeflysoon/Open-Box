package authapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/auth"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

type env struct {
	t   *testing.T
	srv *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// 这个测试结束时关掉共享连接,否则 t.TempDir 的清理在 Windows 上会撞上文件占用。
	// Cleanup 后进先出:这里注册的比 TempDir 的晚,所以先于它执行。
	t.Cleanup(func() { _ = st.Close() })
	m, err := auth.NewManager(st, auth.WithIterations(1000))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, Deps{Auth: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	mux.HandleFunc("/api/private", func(w http.ResponseWriter, _ *http.Request) { httpx.JSON(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) { httpx.JSON(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("/index.html", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("page")) })
	srv := httptest.NewServer(Require(m)(mux))
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv}
}

func (e *env) client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

type result struct {
	status int
	body   map[string]any
	resp   *http.Response
}

func (e *env) do(c *http.Client, method, path, body string) result {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	return result{status: resp.StatusCode, body: m, resp: resp}
}

func (r result) want(t *testing.T, status int, key, val string) {
	t.Helper()
	if r.status != status {
		t.Fatalf("状态 %d, 期望 %d, 响应 %v", r.status, status, r.body)
	}
	if key != "" && r.body[key] != val {
		t.Fatalf("%s = %v, 期望 %q (响应 %v)", key, r.body[key], val, r.body)
	}
}

// wantAuth 断言登录 / 设密 / 改密的成功响应:上游只有 enabled + authenticated(没有 passwordSet)。
func (r result) wantAuth(t *testing.T, enabled, authed bool) {
	t.Helper()
	if r.status != 200 || r.body["enabled"] != enabled || r.body["authenticated"] != authed {
		t.Fatalf("状态不符: %d %v, 期望 enabled=%v authenticated=%v", r.status, r.body, enabled, authed)
	}
	if _, has := r.body["passwordSet"]; has {
		t.Fatalf("登录响应不该带 passwordSet(上游没有): %v", r.body)
	}
}

func (r result) wantStatus(t *testing.T, enabled, authed, set bool) {
	t.Helper()
	if r.status != 200 || r.body["enabled"] != enabled || r.body["authenticated"] != authed || r.body["passwordSet"] != set {
		t.Fatalf("状态不符: %d %v, 期望 enabled=%v authenticated=%v passwordSet=%v", r.status, r.body, enabled, authed, set)
	}
}

func TestFullFlow(t *testing.T) {
	e := newEnv(t)
	c := e.client()

	// 首次运行:没设密码
	e.do(c, "GET", "/api/auth/status", "").wantStatus(t, false, true, false)
	e.do(c, "GET", "/api/private", "").want(t, 403, "error", "PASSWORD_SETUP_REQUIRED")
	e.do(c, "POST", "/api/auth/login", `{"password":"abcd"}`).want(t, 403, "error", "PASSWORD_SETUP_REQUIRED")
	e.do(c, "POST", "/api/auth/change-password", `{"currentPassword":"a","newPassword":"bbbb"}`).want(t, 403, "error", "PASSWORD_SETUP_REQUIRED")
	if r := e.do(c, "GET", "/index.html", ""); r.resp.StatusCode != 200 {
		t.Fatal("静态页面不应被鉴权拦截")
	}

	// 设置密码
	e.do(c, "POST", "/api/auth/setup", `{"password":"abc"}`).want(t, 400, "error", "PASSWORD_TOO_SHORT")
	e.do(c, "POST", "/api/auth/setup", `not json`).want(t, 400, "error", "invalid character 'o' in literal null (expecting 'u')")
	r := e.do(c, "POST", "/api/auth/setup", `{"password":"secret-1"}`)
	r.wantStatus(t, true, true, true)
	var session *http.Cookie
	for _, ck := range r.resp.Cookies() {
		if ck.Name == CookieName {
			session = ck
		}
	}
	if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode || session.Path != "/" || session.MaxAge <= 0 {
		t.Fatalf("会话 Cookie 属性不对: %+v", session)
	}
	if session.Secure {
		t.Fatal("HTTP 访问时不应带 Secure(浏览器会丢掉 Cookie)")
	}
	e.do(c, "POST", "/api/auth/setup", `{"password":"another1"}`).want(t, 409, "error", "PASSWORD_ALREADY_SET")

	// 已登录
	e.do(c, "GET", "/api/private", "").want(t, 200, "", "")
	e.do(c, "GET", "/api/auth/status", "").wantStatus(t, true, true, true)

	// 另一个浏览器:未登录
	other := e.client()
	e.do(other, "GET", "/api/auth/status", "").wantStatus(t, true, false, true)
	e.do(other, "GET", "/api/private", "").want(t, 401, "code", "ACCESS_PASSWORD_REQUIRED")
	e.do(other, "GET", "/api/health", "").want(t, 200, "", "")
	e.do(other, "POST", "/api/auth/login", `{"password":"nope"}`).want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	e.do(other, "GET", "/api/private", "").want(t, 401, "code", "ACCESS_PASSWORD_REQUIRED")
	e.do(other, "POST", "/api/auth/login", `{"password":"secret-1"}`).wantAuth(t, true, true)
	e.do(other, "GET", "/api/private", "").want(t, 200, "", "")

	// 修改密码:必须先登录,必须给对当前密码
	// 511:change-password 不要求会话,但原密码必须是当前密码
	r = e.do(e.client(), "POST", "/api/auth/change-password", `{"currentPassword":"bad","newPassword":"newpass1"}`)
	r.want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	if r.body["message"] != "Current password is incorrect" {
		t.Fatalf("错误原密码文案不对: %v", r.body)
	}
	e.do(c, "POST", "/api/auth/change-password", `{"currentPassword":"bad","newPassword":"newpass1"}`).want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	e.do(c, "POST", "/api/auth/change-password", `{"currentPassword":"secret-1","newPassword":"abc"}`).want(t, 400, "error", "PASSWORD_TOO_SHORT")
	e.do(c, "POST", "/api/auth/change-password", `{"currentPassword":"secret-1","newPassword":"newpass1"}`).wantAuth(t, true, true)
	// 本机会话因重发 Cookie 保持有效,另一个浏览器的会话失效
	e.do(c, "GET", "/api/private", "").want(t, 200, "", "")
	e.do(other, "GET", "/api/private", "").want(t, 401, "code", "ACCESS_PASSWORD_REQUIRED")
	e.do(e.client(), "POST", "/api/auth/login", `{"password":"secret-1"}`).want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	e.do(other, "POST", "/api/auth/login", `{"password":"newpass1"}`).wantAuth(t, true, true)

	// 登出
	lo := e.do(c, "POST", "/api/auth/logout", "")
	lo.want(t, 200, "", "")
	cleared := false
	for _, ck := range lo.resp.Cookies() {
		if ck.Name == CookieName && ck.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("登出应清除 Cookie")
	}
	e.do(c, "GET", "/api/private", "").want(t, 401, "code", "ACCESS_PASSWORD_REQUIRED")
	e.do(c, "GET", "/api/auth/status", "").wantStatus(t, true, false, true)
}

func TestLoginRateLimitOverHTTP(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	e.do(c, "POST", "/api/auth/setup", `{"password":"secret-1"}`)
	other := e.client()
	for i := 0; i < 5; i++ {
		e.do(other, "POST", "/api/auth/login", `{"password":"bad"}`).want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	}
	r := e.do(other, "POST", "/api/auth/login", `{"password":"secret-1"}`)
	r.want(t, 429, "code", "ACCESS_LOCKED")
	if r.resp.Header.Get("Retry-After") == "" || !strings.Contains(r.body["message"].(string), "Too many failed attempts") {
		t.Fatalf("429 应带 Retry-After 和上游同款提示: %v", r.body)
	}
	if r.body["retryAfter"] == nil {
		t.Fatalf("429 应带 retryAfter(上游有这个字段): %v", r.body)
	}
}

func TestSecureCookieBehindHTTPSProxy(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/auth/setup", strings.NewReader(`{"password":"secret-1"}`))
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var secure bool
	for _, ck := range resp.Cookies() {
		secure = secure || (ck.Name == CookieName && ck.Secure)
	}
	if !secure {
		t.Fatal("经 HTTPS 反代访问时 Cookie 应带 Secure")
	}
}

func TestMethodsAndResponseHeaders(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	// 没设密码时 login 在守卫之下(上游 462 的豁免集合只有 health/status/setup),所以是 403
	e.do(c, "GET", "/api/auth/login", "").want(t, 403, "error", "PASSWORD_SETUP_REQUIRED")
	e.do(c, "GET", "/api/auth/setup", "").want(t, 404, "", "")
	e.do(c, "POST", "/api/auth/status", "").want(t, 404, "", "")
	if cc := e.do(c, "GET", "/api/auth/status", "").resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("鉴权响应不应被缓存: %q", cc)
	}
}

// TestChangePasswordNonPostIs404 覆盖「非 POST 的 change-password 由路由器回 404」:
// 实测 v0.1.509 的 GET/PUT/DELETE/PATCH 都是 404 纯文本(它的 auth 组没有会话中间件,
// 改密由处理函数自查),而 v0.1.462 是全局守卫先回 401。两版不一致,按口径对齐 509。
func TestChangePasswordNonPostIs404(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	// 先设好密码,确保走的是「设了密码」这条分支
	e.do(c, "POST", "/api/auth/setup", `{"password":"11111111"}`).want(t, 200, "", "")
	for _, m := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		r := e.do(c, m, "/api/auth/change-password", "")
		// 路由层 404 是纯文本,解析不出 JSON,所以 body 是 nil
		if r.status != 404 || r.body != nil {
			t.Fatalf("%s 应是 404 纯文本: %d %v", m, r.status, r.body)
		}
	}
	// 511:POST 不要求会话,错误原密码回 ACCESS_PASSWORD_INVALID
	r := e.do(e.client(), "POST", "/api/auth/change-password", `{"currentPassword":"x","newPassword":"yyyy"}`)
	r.want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	if r.body["message"] != "Current password is incorrect" {
		t.Fatalf("文案不对: %v", r.body)
	}
}

// TestLoginTolerantBody 覆盖「空体 / 坏 JSON 当空密码试一次」:
// 实测 v0.1.509 对这两种请求体都回 401 ACCESS_PASSWORD_INVALID(并计入失败次数),不是 400。
func TestLoginBodyErrors(t *testing.T) {
	e := newEnv(t)
	e.do(e.client(), "POST", "/api/auth/setup", `{"password":"11111111"}`).want(t, 200, "", "")
	// 511:空体按空密码试一次 → 401,带 authenticated/enabled
	r := e.do(e.client(), "POST", "/api/auth/login", "")
	r.want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	if r.body["authenticated"] != false || r.body["enabled"] != true {
		t.Fatalf("401 应带 authenticated:false, enabled:true: %v", r.body)
	}
	// 511:坏 JSON → 400 INVALID_JSON(message 为 Go 原文)
	r = e.do(e.client(), "POST", "/api/auth/login", "notjson")
	r.want(t, 400, "error", "INVALID_JSON")
	if r.body["message"] != "invalid character 'o' in literal null (expecting 'u')" {
		t.Fatalf("message = %v", r.body["message"])
	}
	e.do(e.client(), "POST", "/api/auth/login", `{"password":""}`).want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
}

func TestOversizedBodyRejected(t *testing.T) {
	e := newEnv(t)
	big := `{"password":"` + strings.Repeat("x", 10_000) + `"}`
	e.do(e.client(), "POST", "/api/auth/setup", big).want(t, 413, "", "")
}

func TestChangePassword511NoSessionAndBadJSON(t *testing.T) {
	e := newEnv(t)
	e.do(e.client(), "POST", "/api/auth/setup", `{"password":"11111111"}`).want(t, 200, "", "")
	// 坏 JSON:400 INVALID_JSON,不要求会话
	r := e.do(e.client(), "POST", "/api/auth/change-password", `{`)
	r.want(t, 400, "error", "INVALID_JSON")
	if r.body["message"] != "unexpected end of JSON input" {
		t.Fatalf("message = %v", r.body["message"])
	}
	// 空体/数组口径与 login 相同
	e.do(e.client(), "POST", "/api/auth/change-password", "").want(t, 401, "code", "ACCESS_PASSWORD_INVALID")
	r = e.do(e.client(), "POST", "/api/auth/change-password", `[]`)
	r.want(t, 400, "error", "INVALID_JSON")
	// 没有会话+原密码正确也能改(511 实测)
	e.do(e.client(), "POST", "/api/auth/change-password", `{"currentPassword":"11111111","newPassword":"22222222"}`).wantAuth(t, true, true)
	e.do(e.client(), "POST", "/api/auth/login", `{"password":"22222222"}`).wantAuth(t, true, true)
}
