package apikeys

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
)

type ctxKey int

const (
	apiKeyCtxKey     ctxKey = 1
	apiKeyAuthCtxKey ctxKey = 2
)

// IsAPIKeyRequest 报告当前请求是否通过 API Key 认证(用于对敏感响应脱敏,例如客户端配对码)。
func IsAPIKeyRequest(ctx context.Context) bool {
	v, _ := ctx.Value(apiKeyCtxKey).(bool)
	return v
}

// APIKeyAuth 返回当前请求的 API Key 认证信息;非 API Key 请求返回 false。
func APIKeyAuth(ctx context.Context) (AuthResult, bool) {
	ar, ok := ctx.Value(apiKeyAuthCtxKey).(AuthResult)
	return ar, ok
}

func rawHeaderValues(r *http.Request, name string) ([]string, bool) {
	for k, v := range r.Header {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return nil, false
}

// apiKeyToken 取请求里的 API Key。
// 优先级:Authorization: Bearer <非空> > X-API-Key 头(存在但为空也算一次 API Key 认证尝试)。
// Bearer 后为空或不是 Bearer 时回退到 X-API-Key;没有 API Key 请求头返回 present=false 交给 Cookie 会话守卫。
func apiKeyToken(r *http.Request) (token string, present bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) >= 6 && strings.EqualFold(auth[:6], "bearer") && (len(auth) == 6 || auth[6] == ' ' || auth[6] == '\t') {
		rest := strings.TrimSpace(auth[6:])
		if rest != "" {
			return rest, true
		}
	}
	if vals, ok := rawHeaderValues(r, "X-API-Key"); ok {
		if len(vals) > 0 {
			return strings.TrimSpace(vals[0]), true
		}
		return "", true
	}
	return "", false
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

func hasPathPrefix(clean, prefix string) bool {
	return clean == prefix || strings.HasPrefix(clean, prefix+"/")
}

var heavyRoutes = map[string]bool{
	"GET /api/openbox/backup":                  true,
	"POST /api/openbox/backup/import":          true,
	"GET /api/openbox/config/preview":          true,
	"POST /api/openbox/deploy":                 true,
	"GET /api/openbox/diagnostics":             true,
	"POST /api/openbox/dns/upstream-test":      true,
	"POST /api/openbox/factory-reset":          true,
	"POST /api/openbox/kernel/switch":          true,
	"GET /api/openbox/kernel/switch/preflight": true,
	"POST /api/openbox/rollback":               true,
	"PUT /api/openbox/system/timezone":         true,
	"POST /api/openbox/terminal-test":          true,
	"POST /api/openbox/update/cancel":          true,
	"POST /api/openbox/update/run":             true,
}

func isHeavyRoute(method, clean string) bool {
	if heavyRoutes[method+" "+clean] {
		return true
	}
	switch method {
	case http.MethodPost:
		if strings.HasPrefix(clean, "/api/openbox/bandwidth/nodes/") && len(clean) > len("/api/openbox/bandwidth/nodes/") {
			return true
		}
		if strings.HasPrefix(clean, "/api/openbox/bandwidth/subscriptions/") && len(clean) > len("/api/openbox/bandwidth/subscriptions/") {
			return true
		}
		if strings.HasPrefix(clean, "/api/openbox/service/core/") && len(clean) > len("/api/openbox/service/core/") {
			return true
		}
	}
	return false
}

// routePolicy 返回该请求需要的任一权限;hard 为 true 表示永远禁止 API Key 访问。
// 对齐上游 v0.1.526 的完整路由 scope 矩阵(见 docs/UPSTREAM-DIFF.md)。
func routePolicy(method, rawPath string) (scopes []string, hard bool) {
	clean := path.Clean(rawPath)
	if !strings.HasPrefix(clean, "/api/") {
		return nil, true
	}
	if clean == "/api/health" {
		return []string{}, false
	}
	// ---- 永久禁区 ----
	for _, p := range []string{
		"/api/auth",
		"/api/openbox/activation",
		"/api/openbox/api-keys",
		"/api/openbox/api-key-groups",
		"/api/private",
		"/api/openbox/license",
		"/api/openbox/display-links",
		"/api/openbox/overview-links",
	} {
		if hasPathPrefix(clean, p) {
			return nil, true
		}
	}
	if clean == "/api/openbox/client-app/share-codes" || strings.HasPrefix(clean, "/api/openbox/client-app/share-codes/") {
		return nil, true
	}
	if clean == "/api/openbox/rulesets/check" || clean == "/api/openbox/rulesets/raw" || clean == "/api/openbox/rulesets/refresh/status" {
		return nil, true
	}
	if clean == "/api/openbox/servers" || strings.HasPrefix(clean, "/api/openbox/servers/") && !strings.HasPrefix(clean, "/api/openbox/servers/port-check") {
		return nil, true
	}
	if clean == "/api/openbox/chain-proxies" {
		return nil, true
	}
	if clean == "/api/open/probe/url" {
		if method == http.MethodPost {
			return readScopes("routes"), false
		}
		return nil, true
	}
	if clean == "/api/open/diagnose/url" {
		return nil, true
	}
	if clean == "/api/open/whoami" || clean == "/api/open/manifest" {
		return []string{}, false
	}
	if clean == "/api/open/logs/recent" {
		if method == http.MethodGet {
			return readScopes("logs"), false
		}
		return nil, true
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
		if method == http.MethodPut {
			return writeScopes("routing", "clients", "dns", "chain", "share", "client_apps", "kernel"), false
		}
		if method == http.MethodGet {
			return readScopes("routing", "clients", "dns", "chain", "share", "client_apps", "kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/profile/defaults":
		return readScopes("kernel", "dns", "routing"), false
	case clean == "/api/openbox/profile/target-routing":
		return w(readScopes("routing"), writeScopes("routing")), false
	case clean == "/api/openbox/route-test" || clean == "/api/openbox/penetration":
		if method == http.MethodPost {
			return readScopes("routes"), false
		}
		return nil, true
	case clean == "/api/openbox/terminal-test":
		if method == http.MethodPost {
			return writeScopes("routes"), false
		}
		return nil, true
	case clean == "/api/openbox/terminal-test/capability":
		if method == http.MethodGet {
			return readScopes("routes"), false
		}
		return nil, true
	case clean == "/api/openbox/tutorial-videos":
		if method == http.MethodGet {
			return readScopes("overview"), false
		}
		return nil, true
	case clean == "/api/openbox/tutorial-videos/refresh":
		if method == http.MethodPost {
			return writeScopes("overview"), false
		}
		return nil, true
	case clean == "/api/openbox/unlock-schedule/status":
		if method == http.MethodGet {
			return readScopes("proxies"), false
		}
		return nil, true
	case clean == "/api/openbox/unlock-schedule/run":
		if method == http.MethodPost {
			return writeScopes("proxies"), false
		}
		return nil, true
	case clean == "/api/openbox/business-preference/status":
		if method == http.MethodGet {
			return readScopes("overview"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/subscriptions"):
		if clean == "/api/openbox/subscriptions/node-share" && method == http.MethodPost {
			return readScopes("subscriptions"), false
		}
		if clean == "/api/openbox/subscriptions/updates" && method == http.MethodGet {
			return readScopes("subscriptions"), false
		}
		return w(readScopes("subscriptions"), writeScopes("subscriptions")), false
	case strings.HasPrefix(clean, "/api/openbox/subscription-shares"):
		return w(readScopes("subscriptions"), writeScopes("subscriptions")), false
	case clean == "/api/openbox/groups":
		return w(readScopes("groups"), writeScopes("groups")), false
	case clean == "/api/openbox/defaults/groups":
		return readScopes("groups"), false
	case clean == "/api/openbox/defaults/routing":
		return readScopes("routing"), false
	case clean == "/api/openbox/policies/entries":
		return readScopes("routing"), false
	case strings.HasPrefix(clean, "/api/openbox/rulesets"):
		switch clean {
		case "/api/openbox/rulesets/entries":
			if method == http.MethodGet {
				return readScopes("routing"), false
			}
		case "/api/openbox/rulesets/import", "/api/openbox/rulesets/preview", "/api/openbox/rulesets/refresh":
			return writeScopes("routing"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/node-quality"):
		return w(readScopes("overview"), writeScopes("overview")), false
	case strings.HasPrefix(clean, "/api/openbox/site-latency"):
		if clean == "/api/openbox/site-latency/history" && method == http.MethodGet {
			return readScopes("overview"), false
		}
		return writeScopes("overview"), false
	case strings.HasPrefix(clean, "/api/openbox/traffic"):
		return readScopes("overview"), false
	case clean == "/api/openbox/system/resources":
		return readScopes("overview"), false
	case clean == "/api/openbox/service/status":
		return readScopes("overview", "kernel"), false
	case clean == "/api/openbox/kernel/version":
		return readScopes("overview", "kernel"), false
	case clean == "/api/openbox/deploy/state":
		return readScopes("overview", "kernel"), false
	case clean == "/api/openbox/kernel/mihomo/compatibility":
		return readScopes("kernel"), false
	case clean == "/api/openbox/kernel/switch/preflight":
		return writeScopes("kernel"), false
	case clean == "/api/openbox/kernel/switch":
		if method == http.MethodPost {
			return writeScopes("kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/deploy":
		if method == http.MethodPost {
			return writeScopes("kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/rollback":
		if method == http.MethodPost {
			return writeScopes("kernel"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/service/core/"):
		if method == http.MethodPost {
			return writeScopes("kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/system/timezone":
		return w(readScopes("kernel"), writeScopes("kernel")), false
	case clean == "/api/openbox/diagnostics":
		if method == http.MethodGet {
			return readScopes("kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/update/check" || clean == "/api/openbox/update/notes" || clean == "/api/openbox/update/status":
		if method == http.MethodGet {
			return readScopes("kernel"), false
		}
		return nil, true
	case clean == "/api/openbox/update/run" || clean == "/api/openbox/update/cancel":
		if method == http.MethodPost {
			return writeScopes("kernel"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/chain-proxies/latency"):
		if method == http.MethodPost {
			return writeScopes("chain"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/node-info/"):
		rest := strings.TrimPrefix(clean, "/api/openbox/node-info/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			last := parts[len(parts)-1]
			if last == "unlock" || last == "exit" {
				if method == http.MethodGet {
					return readScopes("proxies"), false
				}
				if method == http.MethodPost {
					return writeScopes("proxies"), false
				}
				return nil, true
			}
		}
		if method == http.MethodGet {
			return readScopes("proxies"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/bandwidth"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case strings.HasPrefix(clean, "/api/openbox/latency-history"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case strings.HasPrefix(clean, "/api/openbox/failover"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case strings.HasPrefix(clean, "/api/openbox/nodes/latency"):
		return w(readScopes("proxies"), writeScopes("proxies")), false
	case clean == "/api/openbox/clients":
		if write {
			return writeScopes("clients"), false
		}
		return readScopes("connections", "clients"), false
	case strings.HasPrefix(clean, "/api/openbox/servers/port-check"):
		return readScopes("share"), false
	case strings.HasPrefix(clean, "/api/openbox/content-filter"):
		return w(readScopes("client_apps"), writeScopes("client_apps")), false
	case strings.HasPrefix(clean, "/api/openbox/client-config"):
		if clean == "/api/openbox/client-config" {
			return w(readScopes("client_apps"), writeScopes("client_apps")), false
		}
		return writeScopes("client_apps"), false
	case clean == "/api/openbox/client-app/info":
		if method == http.MethodGet {
			return readScopes("client_apps"), false
		}
		return nil, true
	case clean == "/api/openbox/client-app/egress-country":
		if method == http.MethodPost {
			return writeScopes("client_apps"), false
		}
		return nil, true
	case strings.HasPrefix(clean, "/api/openbox/dns-filter"):
		switch clean {
		case "/api/openbox/dns-filter/summary":
			if method == http.MethodGet {
				return readScopes("overview", "dns"), false
			}
		case "/api/openbox/dns-filter/preview":
			return writeScopes("dns"), false
		case "/api/openbox/dns-filter", "/api/openbox/dns-filter/records":
			if method == http.MethodGet {
				return readScopes("dns"), false
			}
			return writeScopes("dns"), false
		}
		return writeScopes("dns"), false
	case strings.HasPrefix(clean, "/api/openbox/dns"):
		if clean == "/api/openbox/dns/region-detect" {
			return w(readScopes("dns"), writeScopes("dns")), false
		}
		if clean == "/api/openbox/dns/wan" && method == http.MethodGet {
			return readScopes("dns"), false
		}
		if clean == "/api/openbox/dns/flush-cache" || clean == "/api/openbox/dns/upstream-test" {
			return writeScopes("dns"), false
		}
		return w(readScopes("dns"), writeScopes("dns")), false
	case clean == "/api/openbox/icons" || strings.HasPrefix(clean, "/api/openbox/icons/"):
		return w(readScopes("panel"), writeScopes("panel")), false
	case clean == "/api/openbox/config/preview":
		if method == http.MethodGet {
			return readScopes("backup"), false
		}
		return nil, true
	case clean == "/api/openbox/backup":
		if method == http.MethodGet {
			return readScopes("backup"), false
		}
		return nil, true
	case clean == "/api/openbox/backup/import":
		if method == http.MethodPost {
			return writeScopes("backup"), false
		}
		return nil, true
	case clean == "/api/openbox/factory-reset":
		if method == http.MethodPost {
			return writeScopes("backup"), false
		}
		return nil, true
	case clean == "/api/controller-ws/connections":
		return readScopes("connections"), false
	case clean == "/api/controller-ws/memory", clean == "/api/controller-ws/traffic":
		return readScopes("overview"), false
	case clean == "/api/controller-ws/logs":
		return readScopes("logs"), false
	case strings.HasPrefix(clean, "/api/controller-ws/"):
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

// 字段级 profile 权限:PUT /api/openbox/profile 时按顶层字段核对具体 module:write。
var profileFieldScopes = map[string]string{
	"autoRestart": "kernel:write", "bandwidth": "kernel:write", "businessPreference": "kernel:write",
	"bypassPorts": "kernel:write", "bypassPortsMode": "kernel:write", "bypassPortsWhitelist": "kernel:write",
	"directBypass": "kernel:write", "directForNodes": "kernel:write", "directTestUrl": "kernel:write",
	"ipv6": "kernel:write", "ipv6Proxy": "kernel:write", "mihomoTlsSniffPorts": "kernel:write",
	"nodeScoreWeights": "kernel:write", "rejectQuic": "kernel:write", "testExpectedStatus": "kernel:write",
	"testUrl": "kernel:write", "traffic": "kernel:write", "tun": "kernel:write",
	"unlockSchedule": "kernel:write", "updates": "kernel:write",
	"chainProxies": "chain:write",
	"clientRoutes": "clients:write",
	"dns":          "dns:write",
	"serverInfo":   "client_apps:write",
	"shareRegions": "client_apps:write",
	"servers":      "share:write",
	"routing":      "routing:write",
}

var profileAdminOnlyFields = map[string]bool{
	"custom": true, "fallbackDefault": true, "fallbackIcon": true,
	"fallbackName": true, "nodePorts": true, "policies": true,
}

// readOrderedTopLevelKeys 按 JSON 输入顺序取顶层键,并把请求体还原给后续 handler。
func readOrderedTopLevelKeys(r *http.Request) []string {
	if r.Body == nil {
		return nil
	}
	const maxBody = 4 << 20
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil
	}
	var keys []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			break
		}
		k, ok := kt.(string)
		if !ok {
			break
		}
		keys = append(keys, k)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			break
		}
	}
	return keys
}

func checkProfileFields(ar AuthResult, keys []string) (denied []string, required []string) {
	reqSet := map[string]bool{}
	for _, k := range keys {
		scope, ok := profileFieldScopes[k]
		if !ok {
			// 仅 Web 管理员字段与未知字段一律拒绝(不列 requiredScopes)
			denied = append(denied, k)
			continue
		}
		if !hasScope(ar, scope) {
			denied = append(denied, k)
			reqSet[scope] = true
		}
	}
	for sc := range reqSet {
		required = append(required, sc)
	}
	sort.Strings(required)
	return denied, required
}

func hasForbiddenQueryKey(r *http.Request) bool {
	q := r.URL.Query()
	for k, vals := range q {
		lk := strings.ToLower(k)
		switch lk {
		case "api_key", "apikey":
			return true
		case "token":
			for _, v := range vals {
				if strings.HasPrefix(strings.TrimSpace(v), "obk_") {
					return true
				}
			}
		}
	}
	return false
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

func setKeyResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeKeyJSON(w http.ResponseWriter, status int, body string) {
	setKeyResponseHeaders(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func writeKeyError(w http.ResponseWriter, status int, code, msg string) {
	writeKeyJSON(w, status, `{"code":`+quoteJSON(code)+`,"message":`+quoteJSON(msg)+"}\n")
}

func writeRateLimited(w http.ResponseWriter, msg string, retry int) {
	if retry < 1 {
		retry = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(retry))
	writeKeyJSON(w, http.StatusTooManyRequests,
		`{"code":"`+CodeRateLimited+`","message":`+quoteJSON(msg)+`,"retryAfter":`+strconv.Itoa(retry)+"}\n")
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

func writeProfileFieldDenied(w http.ResponseWriter, denied, required []string) {
	msg := "当前 API Key 无权修改以下配置字段：" + strings.Join(denied, ", ")
	body := `{"code":"` + CodeScopeDenied + `","message":` + quoteJSON(msg)
	if len(required) > 0 {
		body += `,"requiredScopes":` + quoteStringArray(required)
	}
	body += `,"deniedFields":` + quoteStringArray(denied) + "}\n"
	writeKeyJSON(w, http.StatusForbidden, body)
}

// Require 是 API Key 鉴权中间件。
//   - 非 API Key 请求(无 Bearer 非空令牌、无 X-API-Key 头)交给后续 Cookie 会话守卫;
//   - URL 查询参数带 api_key / apikey 时,任何 /api/ 请求直接 401;
//   - 无效凭据(无效密钥、查询参数传 Key)按 IP 限速;
//   - 有效 Key 依次做令牌桶限流、重型探测滑动窗口、路由 scope、profile 字段级权限;
//   - 只有订阅更新长轮询计入活跃流,可被停用/权限变更/轮换/删除/全部停用中断。
func Require(s *Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clean := path.Clean(r.URL.Path)
			if !strings.HasPrefix(clean, "/api/") {
				next.ServeHTTP(w, r)
				return
			}
			ip := requestIP(r)
			// 1) 查询参数传 Key 一律拒绝,并计入无效凭据尝试。
			if hasForbiddenQueryKey(r) {
				if locked, retry := s.invalidAttempt(ip); locked {
					s.RecordRejection(CodeRateLimited, r.URL.Path, ip)
					writeRateLimited(w, "无效凭据尝试过于频繁，请稍后重试", retry)
					return
				}
				s.RecordRejection(CodeQueryForbidden, r.URL.Path, ip)
				writeKeyError(w, http.StatusUnauthorized, CodeQueryForbidden,
					"禁止通过 URL 查询参数传递 API Key，请改用 X-API-Key 或 Authorization: Bearer 请求头")
				return
			}
			token, present := apiKeyToken(r)
			if !present {
				next.ServeHTTP(w, r)
				return
			}
			if !s.passwordSet() {
				writeKeyError(w, http.StatusForbidden, CodePasswordSetupRequired,
					"请先完成面板管理员初始密码设置后再使用 API Key")
				return
			}
			ar, err := s.AuthenticateToken(token)
			if err != nil {
				var ae *AuthError
				if errors.As(err, &ae) {
					if locked, retry := s.invalidAttempt(ip); locked {
						s.RecordRejection(CodeRateLimited, r.URL.Path, ip)
						writeRateLimited(w, "无效凭据尝试过于频繁，请稍后重试", retry)
						return
					}
					s.RecordRejection(ae.Code, r.URL.Path, ip)
					writeKeyError(w, ae.Status, ae.Code, ae.Message)
					return
				}
				writeKeyError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "服务内部错误")
				return
			}
			// 2) 令牌桶限流(所有有效 API Key 请求都计数,越权/硬禁止也计数)。
			if ok, retry := s.allowKeyRequest(ar.KeyID); !ok {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				writeRateLimited(w, "API Key 请求速率超限，请稍后重试", retry)
				return
			}
			// 3) 重型探测滑动窗口(先于 scope 检查)。
			if isHeavyRoute(r.Method, clean) {
				if ok, retry := s.allowHeavy(ar.KeyID); !ok {
					_ = s.TouchUsage(ar.KeyID, ip, false)
					writeRateLimited(w, "API Key 请求速率超限，请稍后重试", retry)
					return
				}
			}
			// 4) 路由级 scope。
			scopes, hard := routePolicy(r.Method, r.URL.Path)
			if hard {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				s.RecordAudit(AuditEntry{Event: "api_denied", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden, ClientIP: ip,
					Detail: CodeRouteHardBlocked})
				writeKeyJSON(w, http.StatusForbidden, `{"code":"`+CodeRouteHardBlocked+`","message":"该接口受安全策略保护，禁止通过 API Key 访问","hardBlocked":true}`+"\n")
				return
			}
			if len(scopes) > 0 && !allowsAny(ar, scopes) {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				s.RecordAudit(AuditEntry{Event: "api_denied", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden, ClientIP: ip,
					Detail: CodeScopeDenied})
				msg := "当前 API Key 缺少访问权限，需要以下任一权限：" + strings.Join(scopes, " 或 ")
				writeKeyJSON(w, http.StatusForbidden, `{"code":"`+CodeScopeDenied+`","message":`+quoteJSON(msg)+`,"requiredScopes":`+quoteStringArray(scopes)+"}\n")
				return
			}
			// 5) profile PUT 字段级权限。
			var profileFields []string
			if r.Method == http.MethodPut && clean == "/api/openbox/profile" {
				keys := readOrderedTopLevelKeys(r)
				profileFields = keys
				if denied, required := checkProfileFields(ar, keys); len(denied) > 0 {
					_ = s.TouchUsage(ar.KeyID, ip, false)
					s.RecordAudit(AuditEntry{Event: "api_denied", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
						GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden, ClientIP: ip})
					writeProfileFieldDenied(w, denied, required)
					return
				}
			}
			// 6) 订阅更新长轮询:每 key 最多 4 条活跃流,并登记到 StreamRegistry。
			isStream := r.Method == http.MethodGet && clean == "/api/openbox/subscriptions/updates"
			if isStream && s.activeCount(ar.KeyID) >= updatesStreamCap {
				_ = s.TouchUsage(ar.KeyID, ip, false)
				writeRateLimited(w, "API Key 订阅更新长轮询连接数已达上限", updatesStreamRetry)
				return
			}
			setKeyResponseHeaders(w)
			ctx := context.WithValue(r.Context(), apiKeyCtxKey, true)
			ctx = context.WithValue(ctx, apiKeyAuthCtxKey, ar)
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			if isStream {
				ctx, cancel := context.WithCancel(ctx)
				stop, entry := s.RegisterStream(ar.KeyID, cancel)
				next.ServeHTTP(sw, r.WithContext(ctx))
				stop()
				cancel()
				if rev := entry.reason(); rev != nil && !sw.wrote {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					writeKeyJSON(w, rev.Status, `{"code":`+quoteJSON(rev.Code)+`,"message":`+quoteJSON(rev.Message)+"}\n")
				}
			} else {
				next.ServeHTTP(sw, r.WithContext(ctx))
			}
			_ = s.TouchUsage(ar.KeyID, ip, true)
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				e := AuditEntry{Event: "api_write", KeyID: ar.KeyID, KeyName: ar.KeyName, GroupID: ar.GroupID,
					GroupName: ar.GroupName, Method: r.Method, Path: r.URL.Path, Status: sw.status, ClientIP: ip}
				if clean == "/api/openbox/profile" && len(profileFields) > 0 {
					e.Fields = profileFields
				}
				s.RecordAudit(e)
			}
		})
	}
}
