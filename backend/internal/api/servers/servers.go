// Package servers 实现 /api/openbox/servers/*(「共享网络」)。
// 目前只有 port-check;服务器本身存在档案的 servers 里,走 /api/openbox/profile 读写。
package servers

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/portcheck"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
)

// PortChecker 判断端口能不能用(*portcheck.Checker 实现),测试里换假的。
type PortChecker interface {
	Check(ctx context.Context, port int, id string) (portcheck.Result, error)
}

// Deps 是本分组的依赖。Ports 为空时 port-check 返回 503;Reveal 为空时 reveal 返回 503。
type Deps struct {
	Ports          PortChecker
	Reveal         func(ctx context.Context, id string) (profile.ServerSecret, error)
	Audit          func(apikeys.AuditEntry)
	SecretsEnabled func() bool
}

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("/api/openbox/servers/port-check", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:  d.portCheck,
		http.MethodPost: d.portCheck,
	}))
	mux.HandleFunc("/api/openbox/servers/{id}/reveal", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: d.reveal,
	}))
}

func requestIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// reveal 返回一台共享服务器的明文密码与分享链接(仅 Web 管理员会话 + 同源 CSRF 校验)。
func (d Deps) reveal(w http.ResponseWriter, r *http.Request) {
	if d.SecretsEnabled != nil && !d.SecretsEnabled() {
		httpx.NoStore(w)
		httpx.JSON(w, http.StatusForbidden, map[string]string{"code": "ACCESS_PASSWORD_DISABLED", "message": "面板未开启访问密码保护，请先开启访问密码后再查看或导出明文凭据"})
		return
	}
	if !httpx.RequireSameOrigin(w, r) {
		return
	}
	if d.Reveal == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "共享服务器凭据查看未启用")
		return
	}
	id := r.PathValue("id")
	sec, err := d.Reveal(r.Context(), id)
	if err != nil {
		if profile.IsServerSecretNotFound(err) {
			httpx.NoStore(w)
			httpx.JSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND", "message": "共享服务器不存在"})
			return
		}
		if code, msg, ok := profile.ServerSealErrorCode(err); ok {
			httpx.NoStore(w)
			httpx.JSON(w, http.StatusConflict, map[string]string{"code": code, "message": msg})
			return
		}
		httpx.NoStore(w)
		httpx.JSON(w, http.StatusInternalServerError, map[string]string{"code": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	if d.Audit != nil {
		d.Audit(apikeys.AuditEntry{Event: "server_secret_revealed", KeyID: sec.ID, KeyName: sec.Name,
			Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: requestIP(r),
			Detail: "hasObfs=" + strconv.FormatBool(sec.Obfs != "")})
	}
	httpx.JSON(w, http.StatusOK, struct {
		ID        string `json:"id"`
		Obfs      string `json:"obfs"`
		Password  string `json:"password"`
		ShareLink string `json:"shareLink"`
	}{sec.ID, sec.Obfs, sec.Password, sec.ShareLink})
}

// portCheck 对应前端 checkServerPort:GET ?port=&id=,回 { ok, reason?, name? }。
// 端口不是 1–65535 的整数不是请求错误,而是检测结果(ok:false, reason:"invalid"),前端据此提示;
// 读不到端口占用情况才回错误(前端显示「端口检测失败」)。
func (d Deps) portCheck(w http.ResponseWriter, r *http.Request) {
	if d.Ports == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "端口检测未启用")
		return
	}
	q := r.URL.Query()
	portRaw := strings.TrimSpace(q.Get("port"))
	id := q.Get("id")
	// 511:POST 支持 JSON 请求体里的 port(数字或数字字符串)/id,且 body 优先于 query。
	if r.Method == http.MethodPost {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		if len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m != nil {
			if v, has := m["port"]; has {
				switch x := v.(type) {
				case float64:
					portRaw = strconv.FormatFloat(x, 'f', -1, 64)
				case string:
					portRaw = strings.TrimSpace(x)
				default:
					portRaw = ""
				}
			}
			if v, ok := m["id"].(string); ok {
				id = v
			}
		}
	}
	port, err := strconv.Atoi(portRaw)
	if err != nil {
		port = 0
	}
	res, err := d.Ports.Check(r.Context(), port, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取端口占用情况失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}
