package apikeys

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"path"
	"strings"
)

type ctxKey int

const apiKeyCtxKey ctxKey = 1

// IsAPIKeyRequest 报告当前请求是否通过 API Key 认证(用于对敏感响应脱敏,例如客户端配对码)。
func IsAPIKeyRequest(ctx context.Context) bool {
	v, _ := ctx.Value(apiKeyCtxKey).(bool)
	return v
}

// bearerToken 取 Authorization: Bearer 后的值;没有 Bearer 头返回 "", false。
func bearerToken(r *http.Request) (string, bool) {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) < 6 || !strings.EqualFold(h[:6], "bearer") {
		return "", false
	}
	rest := strings.TrimSpace(h[6:])
	if rest == "" {
		return "", true
	}
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		rest = rest[:i]
	}
	return rest, true
}

func requestIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func hasScope(ar AuthResult, want string) bool {
	mod, action, ok := strings.Cut(want, ":")
	if !ok {
		return false
	}
	ps := ar.Modules[mod]
	for _, p := range ps {
		if p == action {
			return true
		}
		if action == "read" && p == "write" {
			return true
		}
	}
	return false
}

func allowsAny(ar AuthResult, scopes []string) bool {
	for _, sc := range scopes {
		if hasScope(ar, sc) {
			return true
		}
	}
	return false
}

func readScopes(mods ...string) []string {
	out := make([]string, 0, len(mods))
	for _, m := range mods {
		out = append(out, m+":read")
	}
	return out
}

func writeScopes(mods ...string) []string {
	out := make([]string, 0, len(mods))
	for _, m := range mods {
		out = append(out, m+":write")
	}
	return out
}

// routePolicy 返回该请求需要的任一权限;hard 为 true 表示永远禁止 API Key 访问。
// 与上游 v0.1.526 实测对齐:未知/不匹配的方法路径默认拒绝,API Key 管理、认证、
// 激活、分享码/配对码凭据与含凭据文件导出等始终拒绝 API Key。
func routePolicy(method, p string) (scopes []string, hard bool) {
	clean := path.Clean(p)
	if !strings.HasPrefix(clean, "/api/") {
		return nil, true
	}
	if clean == "/api/health" {
		return []string{}, false
	}
	// 永久禁区:认证、激活、API Key 自身、分享码、凭据导出文件、内部接口。
	for _, prefix := range []string{
		"/api/auth/", "/api/auth",
		"/api/openbox/activation", "/api/openbox/activation/",
		"/api/openbox/tutorial-videos",
		"/api/openbox/api-keys", "/api/openbox/api-key-groups",
		"/api/openbox/client-app/share-codes",
		"/api/openbox/client-config/file",
		"/api/openbox/client-config/rotate",
		"/api/private",
	} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") || (strings.HasSuffix(prefix, "/") && strings.HasPrefix(clean, prefix)) {
			// tutorial-videos 实际允许 overview:read 之外的策略?上游对 key 放行且需要 overview:read,
			// 这里单独放行(见下面),不放进永久禁区。
			if strings.HasPrefix(prefix, "/api/openbox/tutorial-videos") {
				continue
			}
			return nil, true
		}
	}
	write := method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
	w := func(reads, writes []string) []string {
		if write {
			return writes
		}
		return reads
	}
	switch {
	case clean == "/api/storage" || strings.HasPrefix(clean, "/api/background-image"):
		return w(readScopes("panel"), writeScopes("panel")), false
	case clean == "/api/openbox/profile":
		return w(readScopes("routing", "clients", "dns", "chain", "share", "client_apps", "kernel"),
			writeScopes("routing", "clients", "dns", "chain", "share", "client_apps", "kernel")), false
	case clean == "/api/openbox/profile/defaults":
		return readScopes("kernel", "dns", "routing"), false
	case clean == "/api/openbox/profile/target-routing":
		return w(readScopes("routing"), writeScopes("routing")), false
	case strings.HasPrefix(clean, "/api/open/probe/url"):
		if method == http.MethodPost {
			return readScopes("routes"), false
		}
		return nil, true
	case clean == "/api/openbox/route-test" || strings.HasPrefix(clean, "/api/openbox/penetration"):
		if method == http.MethodPost || method == http.MethodGet {
			return readScopes("routes"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/terminal-test"):
		if strings.HasSuffix(clean, "/capability") {
			return readScopes("routes"), false
		}
		return w(readScopes("routes"), writeScopes("routes")), false
	case strings.HasPrefix(clean, "/api/openbox/subscriptions") || strings.HasPrefix(clean, "/api/openbox/subscription-shares"):
		return w(readScopes("subscriptions"), writeScopes("subscriptions")), false
	case strings.HasPrefix(clean, "/api/openbox/groups") || strings.HasPrefix(clean, "/api/openbox/defaults/groups"):
		return w(readScopes("groups"), writeScopes("groups")), false
	case strings.HasPrefix(clean, "/api/openbox/defaults/routing"):
		return readScopes("routing"), false
	case strings.HasPrefix(clean, "/api/openbox/rulesets") || strings.HasPrefix(clean, "/api/openbox/policies"):
		return w(readScopes("routing"), writeScopes("routing")), false
	case strings.HasPrefix(clean, "/api/openbox/node-quality"):
		return w(readScopes("overview"), writeScopes("overview")), false
	case strings.HasPrefix(clean, "/api/openbox/site-latency"):
		if strings.HasSuffix(clean, "/history") {
			return readScopes("overview"), false
		}
		// 上游 GET /site-latency 也会触发刷新,因此要求 overview:write。
		return writeScopes("overview"), false
	case strings.HasPrefix(clean, "/api/openbox/traffic"):
		return w(readScopes("overview"), writeScopes("overview")), false
	case strings.HasPrefix(clean, "/api/openbox/system/resources") || clean == "/api/openbox/tutorial-videos":
		return readScopes("overview"), false
	case clean == "/api/openbox/service/status" || clean == "/api/openbox/kernel/version" ||
		clean == "/api/openbox/deploy/state":
		return readScopes("overview", "kernel"), false
	case strings.HasPrefix(clean, "/api/openbox/dns-filter/summary"):
		return readScopes("overview", "dns"), false
	case strings.HasPrefix(clean, "/api/openbox/service/") || strings.HasPrefix(clean, "/api/openbox/kernel/") ||
		clean == "/api/openbox/deploy" || strings.HasPrefix(clean, "/api/openbox/rollback") ||
		strings.HasPrefix(clean, "/api/openbox/update/") || strings.HasPrefix(clean, "/api/openbox/system/timezone"):
		return w(readScopes("kernel"), writeScopes("kernel")), false
	case strings.HasPrefix(clean, "/api/openbox/diagnostics"):
		return readScopes("kernel"), false
	case strings.HasPrefix(clean, "/api/openbox/bandwidth") || strings.HasPrefix(clean, "/api/openbox/latency-history") ||
		strings.HasPrefix(clean, "/api/openbox/failover") || strings.HasPrefix(clean, "/api/openbox/node-info") ||
		strings.HasPrefix(clean, "/api/openbox/nodes/latency"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case strings.HasPrefix(clean, "/api/openbox/chain-proxies"):
		return w(readScopes("chain"), writeScopes("chain")), false
	case strings.HasPrefix(clean, "/api/openbox/clients"):
		if write {
			return writeScopes("clients"), false
		}
		return readScopes("connections", "clients"), false
	case strings.HasPrefix(clean, "/api/openbox/servers"):
		if clean == "/api/openbox/servers" {
			return nil, true
		}
		if strings.HasPrefix(clean, "/api/openbox/servers/port-check") {
			return readScopes("share"), false
		}
		return w(readScopes("share"), writeScopes("share")), false
	case strings.HasPrefix(clean, "/api/openbox/content-filter"):
		return w(readScopes("client_apps"), writeScopes("client_apps")), false
	case strings.HasPrefix(clean, "/api/openbox/client-config"):
		return w(readScopes("client_apps"), writeScopes("client_apps")), false
	case strings.HasPrefix(clean, "/api/openbox/client-app"):
		return w(readScopes("client_apps"), writeScopes("client_apps")), false
	case strings.HasPrefix(clean, "/api/openbox/dns"):
		return w(readScopes("dns"), writeScopes("dns")), false
	case strings.HasPrefix(clean, "/api/openbox/icons"):
		return w(readScopes("panel"), writeScopes("panel")), false
	case strings.HasPrefix(clean, "/api/openbox/config/preview"):
		return w(readScopes("backup"), writeScopes("backup")), false
	case strings.HasPrefix(clean, "/api/openbox/backup"):
		return w(readScopes("backup"), writeScopes("backup")), false
	case strings.HasPrefix(clean, "/api/openbox/factory-reset"):
		return writeScopes("backup"), false
	case strings.HasPrefix(clean, "/api/controller-ws/"):
		if strings.Contains(clean, "traffic") {
			return readScopes("overview"), false
		}
		return readScopes("connections"), false
	case clean == "/api/controller/proxies" || strings.HasPrefix(clean, "/api/controller/proxies/"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case clean == "/api/controller/connections" || strings.HasPrefix(clean, "/api/controller/connections/"):
		return w(readScopes("connections"), writeScopes("connections")), false
	case clean == "/api/controller/rules" || strings.HasPrefix(clean, "/api/controller/rules/"):
		return readScopes("routing"), false
	case clean == "/api/controller/cache" || strings.HasPrefix(clean, "/api/controller/cache/"):
		return writeScopes("dns", "proxies"), false
	}
	return nil, true
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status, w.wrote = http.StatusOK, true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("底层连接不支持 Hijack")
	}
	if !w.wrote {
		w.status, w.wrote = http.StatusSwitchingProtocols, true
	}
	return h.Hijack()
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func writeKeyError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	body := `{"code":` + quoteJSON(code) + `,"message":` + quoteJSON(msg) + `}`
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body + "\n"))
}

func quoteJSON(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Require 是 API Key 鉴权中间件:只有带 Authorization: Bearer 的请求走这里,
// 其它请求交给后面的 Cookie 会话鉴权中间件。API Key 请求若认证/授权失败不会回退到 Cookie。
func Require(s *Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, hasBearer := bearerToken(r)
			if !hasBearer {
				next.ServeHTTP(w, r)
				return
			}
			clean := path.Clean(r.URL.Path)
			if !strings.HasPrefix(clean, "/api/") {
				next.ServeHTTP(w, r)
				return
			}
			ip := requestIP(r)
			ar, err := s.AuthenticateToken(token)
			if err != nil {
				var ae *AuthError
				if errors.As(err, &ae) {
					s.RecordRejection(ae.Code, r.URL.Path, ip)
					if ae.KeyID != "" {
						_ = s.TouchUsage(ae.KeyID, ip, false)
					}
					writeKeyError(w, ae.Status, ae.Code, ae.Message)
					return
				}
				writeKeyError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "服务内部错误")
				return
			}
			scopes, hard := routePolicy(r.Method, r.URL.Path)
			if hard {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				s.RecordAudit(AuditEntry{Event: "api_denied", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden, ClientIP: ip,
					Detail: CodeRouteHardBlocked})
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"` + CodeRouteHardBlocked + `","message":"该接口受安全策略保护，禁止通过 API Key 访问","hardBlocked":true}` + "\n"))
				return
			}
			if len(scopes) > 0 && !allowsAny(ar, scopes) {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				s.RecordAudit(AuditEntry{Event: "api_denied", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden, ClientIP: ip,
					Detail: CodeScopeDenied})
				w.Header().Set("Cache-Control", "no-store")
				msg := "当前 API Key 缺少访问权限，需要以下任一权限：" + strings.Join(scopes, " 或 ")
				body := `{"code":"` + CodeScopeDenied + `","message":` + quoteJSON(msg) + `,"requiredScopes":` + quoteStringArray(scopes) + `}`
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(body + "\n"))
				return
			}
			if err := s.TouchUsage(ar.KeyID, ip, true); err != nil {
				writeKeyError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "保存 API Key 使用记录失败")
				return
			}
			ctx, cancel := context.WithCancel(r.Context())
			ctx = context.WithValue(ctx, apiKeyCtxKey, true)
			defer cancel()
			untrack := s.TrackStream(ar.KeyID, cancel)
			defer untrack()
			w.Header().Set("Cache-Control", "no-store")
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			r2 := r.WithContext(ctx)
			next.ServeHTTP(sw, r2)
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				s.RecordAudit(AuditEntry{Event: "api_write", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: sw.status, ClientIP: ip})
			}
		})
	}
}

func quoteStringArray(xs []string) string {
	if len(xs) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range xs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(quoteJSON(x))
	}
	b.WriteByte(']')
	return b.String()
}
