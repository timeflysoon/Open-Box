// Package authapi 实现 /api/auth/* 接口和保护其它 /api 接口的鉴权中间件。
//
// 响应格式与上游 v0.1.462 / v0.1.509 逐键一致(真机比对过):
//   - 状态:{ enabled, authenticated, passwordSet };首次运行(没设过密码)为 {false, true, false}
//   - 没设密码时访问受保护接口:403 {"error":"PASSWORD_SETUP_REQUIRED", "message":"…"}
//   - 没登录:401 {"code":"ACCESS_PASSWORD_REQUIRED","message":"Access password authentication required","enabled":true,"authenticated":false}
//   - 密码错误:401 {"code":"ACCESS_PASSWORD_INVALID","message":"Invalid access password"}(没有 error 字段)
//   - 设置 / 修改密码的失败码放在 error 字段;登录成功 {enabled,authenticated},登出 {enabled,authenticated:false}
package authapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/auth"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
)

// CookieName 是会话 Cookie 的名字。
const CookieName = "openbox_session"

// 与前端 store/auth.ts 里的常量一一对应。
const (
	CodeAccessRequired = "ACCESS_PASSWORD_REQUIRED"
	CodeAccessInvalid  = "ACCESS_PASSWORD_INVALID"
	CodeAccessLocked   = "ACCESS_LOCKED"
	CodeSetupRequired  = "PASSWORD_SETUP_REQUIRED"
	CodeAlreadySet     = "PASSWORD_ALREADY_SET"
	CodeTooShort       = "PASSWORD_TOO_SHORT"
	CodeTooLong        = "PASSWORD_TOO_LONG"
)

const maxBody = 4 << 10 // 登录 / 设置密码的请求体很小

// Deps 是本分组的依赖。
type Deps struct {
	Auth *auth.Manager
	Log  *slog.Logger
	// DisableAPIKeys 在改密码勾选「同时停用全部 API Key」时调用,返回 (disabled, revokedStreams, err)。
	DisableAPIKeys func() (int, int, error)
}

type handlers struct {
	auth           *auth.Manager
	log            *slog.Logger
	disableAPIKeys func() (int, int, error)
}

// Register 把 /api/auth/* 挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{auth: d.Auth, log: d.Log, disableAPIKeys: d.DisableAPIKeys}
	if h.log == nil {
		h.log = slog.Default()
	}
	mux.HandleFunc("/api/auth/status", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.status}))
	mux.HandleFunc("/api/auth/setup", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.setup}))
	mux.HandleFunc("/api/auth/login", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.login}))
	mux.HandleFunc("/api/auth/logout", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.logout}))
	mux.HandleFunc("/api/auth/change-password", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.changePassword}))
}

type statusBody struct {
	OK            bool `json:"ok,omitempty"`
	Enabled       bool `json:"enabled"`
	Authenticated bool `json:"authenticated"`
	PasswordSet   bool `json:"passwordSet"`
}

func (h *handlers) currentStatus(r *http.Request) statusBody {
	if !h.auth.PasswordSet() {
		return statusBody{Enabled: false, Authenticated: true, PasswordSet: false}
	}
	if !h.auth.AccessPasswordEnabled() {
		return statusBody{Enabled: false, Authenticated: true, PasswordSet: true}
	}
	return statusBody{Enabled: true, Authenticated: h.authenticated(r), PasswordSet: true}
}

func (h *handlers) authenticated(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	return err == nil && h.auth.Authenticated(c.Value)
}

func (h *handlers) status(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	httpx.JSONSorted(w, http.StatusOK, h.currentStatus(r))
}

type passwordBody struct {
	Password string `json:"password"`
}

func (h *handlers) setup(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if h.auth.PasswordSet() {
		h.writeError(w, auth.ErrAlreadySet)
		return
	}
	var body passwordBody
	if !httpx.DecodeJSON(w, r, &body, maxBody) {
		return
	}
	token, err := h.auth.Setup(body.Password)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.log.Info("已设置访问密码", "client", clientKey(r))
	setSession(w, r, token)
	// 上游 setup 成功是 {enabled, authenticated, passwordSet}(没有 ok)
	httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": true, "authenticated": true, "passwordSet": true})
}

func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if h.auth.PasswordSet() && !h.auth.AccessPasswordEnabled() {
		httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": false, "authenticated": true})
		return
	}
	// 511(v0.1.511)实测:请求体按 Go json.Unmarshal 解析成 map;
	//   - 坏 JSON(含 "{"/"[]") → 400 {"error":"INVALID_JSON","message":"<Go 原文案>"};
	//   - 空体 / 非对象 password / 错密码 → 401 带 authenticated:false, enabled:true。
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON")
		return
	}
	raw := map[string]any{}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &raw); err != nil {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "INVALID_JSON", "message": err.Error()})
			return
		}
	}
	password, _ := raw["password"].(string)
	token, err := h.auth.Login(password, clientKey(r))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidPassword) {
			h.log.Warn("登录失败:密码错误", "client", clientKey(r))
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{
				"code": CodeAccessInvalid, "message": "Invalid access password",
				"enabled": true, "authenticated": false,
			})
			return
		}
		h.writeError(w, err)
		return
	}
	setSession(w, r, token)
	// 与上游 v0.1.462 / v0.1.509 逐键一致:只有 enabled + authenticated。
	// 自研以前多带 ok / passwordSet,已去掉(前端 store/auth.ts 对缺省字段本来就有兜底)。
	httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": true, "authenticated": true})
}

func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r),
	})
	// 与上游一致:{authenticated:false, enabled:true}(以前是 {"ok":true})
	httpx.JSON(w, http.StatusOK, map[string]bool{"enabled": true, "authenticated": false})
}

func (h *handlers) changePassword(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	// 511 实测:不要求会话,只校验 currentPassword;JSON 解析口径与登录一致
	// (空体当空对象;语法/类型错误 400 {"error":"INVALID_JSON","message":...})。
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON")
		return
	}
	raw := map[string]any{}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &raw); err != nil {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "INVALID_JSON", "message": err.Error()})
			return
		}
	}
	current, _ := raw["currentPassword"].(string)
	newPassword, _ := raw["newPassword"].(string)
	disableAll, hasDisableAll := raw["disableAllApiKeys"].(bool)
	if !h.auth.PasswordSet() {
		h.writeError(w, auth.ErrNotSetup)
		return
	}
	token, err := h.auth.ChangePassword(current, newPassword, clientKey(r))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidPassword) {
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{
				"code": CodeAccessInvalid, "message": "Current password is incorrect",
			})
			return
		}
		h.writeErrorPrefix(w, err, "New ")
		return
	}
	disabledKeys := 0
	if hasDisableAll && disableAll && h.disableAPIKeys != nil {
		disabled, _, derr := h.disableAPIKeys()
		if derr != nil {
			h.log.Warn("修改密码后停用 API Key 失败", "err", derr)
		} else {
			disabledKeys = disabled
		}
	}
	h.log.Info("已修改访问密码", "client", clientKey(r))
	setSession(w, r, token)
	// 上游改密码成功是 {ok, enabled, authenticated}(没有 passwordSet)
	resp := map[string]any{"ok": true, "enabled": true, "authenticated": true}
	if hasDisableAll && disableAll {
		resp["disabledApiKeys"] = disabledKeys
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// writeError 把鉴权错误写成与上游 v0.1.462 / v0.1.509 一致的响应体。
//
// 上游的形状不统一,但都是固定的三种:
//   - 密码设置/长度类:{"error":"<CODE>","message":"<英文>"}(error 里放机器码);
//   - 登录/改密密码错:{"code":"ACCESS_PASSWORD_INVALID","message":"…"}(没有 error 字段);
//   - 限流:{"code":"ACCESS_LOCKED","message":"Too many failed attempts, try again in Ns","retryAfter":N}。
//
// 文案照抄上游(前端按 code 走自己的 i18n,不显示这句)。
func (h *handlers) writeError(w http.ResponseWriter, err error) {
	h.writeErrorPrefix(w, err, "")
}

// writeErrorPrefix 的 prefix 用于改密码场景:上游那里是 "New password must be at least 4 characters"。
func (h *handlers) writeErrorPrefix(w http.ResponseWriter, err error, prefix string) {
	var locked *auth.LockedError
	switch {
	case errors.Is(err, auth.ErrNotSetup):
		httpx.ErrorCode(w, http.StatusForbidden, CodeSetupRequired, "Access password has not been configured yet")
	case errors.Is(err, auth.ErrAlreadySet):
		httpx.ErrorCode(w, http.StatusConflict, CodeAlreadySet, "Access password is already configured")
	case errors.Is(err, auth.ErrTooShort):
		msg := prefix + "Password must be at least 4 characters"
		if prefix != "" {
			msg = prefix + "password must be at least 4 characters"
		}
		httpx.ErrorCode(w, http.StatusBadRequest, CodeTooShort, msg)
	case errors.Is(err, auth.ErrTooLong):
		msg := prefix + "Password is too long"
		if prefix != "" {
			msg = prefix + "password is too long"
		}
		httpx.ErrorCode(w, http.StatusBadRequest, CodeTooLong, msg)
	case errors.Is(err, auth.ErrInvalidPassword):
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"code": CodeAccessInvalid, "message": "Invalid access password",
		})
	case errors.As(err, &locked):
		secs := int(math.Ceil(locked.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		httpx.JSON(w, http.StatusTooManyRequests, map[string]any{
			"code":       CodeAccessLocked,
			"message":    "Too many failed attempts, try again in " + strconv.Itoa(secs) + "s",
			"retryAfter": secs,
		})
	default:
		h.log.Error("鉴权接口内部错误", "err", err)
		httpx.Error(w, http.StatusInternalServerError, "服务内部错误")
	}
}

// Require 保护 /api 下的路径。豁免与拦截顺序按上游 v0.1.462 / v0.1.509 实测:
//   - 不受守卫:/api/health、/api/auth/status、/api/auth/setup、/api/auth/change-password
//     (未设密时 change-password 由处理函数自己回 409,不是守卫的 403);
//   - 没设密码时,/api/auth/login 与 /api/auth/logout 也在守卫之下,回 403 PASSWORD_SETUP_REQUIRED;
//   - 设了密码之后,login / logout 不需要会话(否则永远登不进去),其余 /api/ 路径要会话;
//   - /api 本身(不带斜杠)不在守卫范围:上游实测未登录 GET/POST /api 都是 200 + 前端入口页,
//     与 462 的 `!path.startsWith("/api/") → next()` 一致。
func Require(m *auth.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 511 实测:守卫用清理并忽略大小写的路径判断(/API/openbox/... → 401、
			// /api//health 归一成 /api/health 后豁免、/API/health 放行后落 404)；
			// 路由本身仍然大小写敏感,所以这里 p 只用于守卫分类,不用于转发。
			if apikeys.IsAPIKeyRequest(r.Context()) {
				// 已由外层 API Key 中间件完成认证与授权,不再要求面板会话 Cookie。
				next.ServeHTTP(w, r)
				return
			}
			p := guardPath(r.URL.Path)
			if !strings.HasPrefix(p, "/api/") {
				next.ServeHTTP(w, r)
				return
			}
			switch p {
			case "/api/health", "/api/auth/status", "/api/auth/setup", "/api/auth/change-password":
				// 511:change-password 与 setup 一样不受会话守卫约束,自己校验原密码。
				next.ServeHTTP(w, r)
				return
			}
			if !m.PasswordSet() {
				httpx.NoStore(w)
				httpx.ErrorCode(w, http.StatusForbidden, CodeSetupRequired, "尚未设置访问密码,请先设置")
				return
			}
			if !m.AccessPasswordEnabled() {
				next.ServeHTTP(w, r)
				return
			}
			if p == "/api/auth/login" || p == "/api/auth/logout" {
				next.ServeHTTP(w, r)
				return
			}
			if c, err := r.Cookie(CookieName); err != nil || !m.Authenticated(c.Value) {
				httpx.NoStore(w)
				// 与上游逐键一致:{authenticated, code, enabled, message}(上游没有 error 字段)
				httpx.JSON(w, http.StatusUnauthorized, map[string]any{
					"code": CodeAccessRequired, "message": "Access password authentication required",
					"enabled": true, "authenticated": false,
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func guardPath(raw string) string {
	if raw == "" {
		return "/"
	}
	p := path.Clean(raw)
	if len(raw) > 1 && strings.HasSuffix(raw, "/") && p != "/" {
		p += "/"
	}
	return strings.ToLower(p)
}

func setSession(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", MaxAge: int(auth.SessionTTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r),
	})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// clientKey 取连接对端 IP 用于限速。不信任 X-Forwarded-For:任何人都能伪造它来绕过限速。
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
