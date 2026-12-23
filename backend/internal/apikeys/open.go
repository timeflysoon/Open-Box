package apikeys

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// OpenDeps 是 /api/open/* 诊断接口的依赖。
type OpenDeps struct {
	Version      string
	RouterKernel func() string
	// RecentLogs 可选;为空时使用系统日志命令(logread/journalctl)。
	RecentLogs func(ctx context.Context, source string, limit int) (lines []string, truncated bool, err error)
}

var openHandlersMu sync.Mutex
var openHandlers OpenDeps

// RegisterOpen 注册 /api/open/whoami、/api/open/manifest、/api/open/logs/recent。
// 这些路由仍经过外层 Cookie/API Key 守卫;API Key 请求在中间件里按 scope 放行。
func RegisterOpen(mux *http.ServeMux, d OpenDeps) {
	openHandlersMu.Lock()
	openHandlers = d
	openHandlersMu.Unlock()
	mux.HandleFunc("/api/open/whoami", func(w http.ResponseWriter, r *http.Request) { d.whoami(w, r) })
	mux.HandleFunc("/api/open/manifest", func(w http.ResponseWriter, r *http.Request) { d.manifest(w, r) })
	mux.HandleFunc("/api/open/logs/recent", func(w http.ResponseWriter, r *http.Request) { d.recentLogs(w, r) })
}

func (d OpenDeps) kernelName() string {
	if d.RouterKernel != nil {
		if k := strings.TrimSpace(d.RouterKernel()); k != "" {
			return k
		}
	}
	return "sing-box"
}

func jsonUnmarshalString(s string, v any) error { return json.Unmarshal([]byte(s), v) }

func (d OpenDeps) whoami(w http.ResponseWriter, r *http.Request) {
	setKeyResponseHeaders(w)
	if ar, ok := APIKeyAuth(r.Context()); ok {
		mode := AccessReadOnly
		if hasAnyWrite(ar.Modules) {
			mode = AccessReadWrite
		}
		expires := ar.ExpiresAt
		groupID, groupName := ar.GroupID, ar.GroupName
		scopes := ar.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		httpxJSON(w, http.StatusOK, struct {
			AccessMode     string              `json:"accessMode"`
			ExpiresAt      string              `json:"expiresAt"`
			GroupID        string              `json:"groupId"`
			GroupName      string              `json:"groupName"`
			KeyID          string              `json:"keyId"`
			KeyName        string              `json:"keyName"`
			KeyPrefix      string              `json:"keyPrefix"`
			Kind           string              `json:"kind"`
			Modules        map[string][]string `json:"modules"`
			OpenboxVersion string              `json:"openboxVersion"`
			RouterKernel   string              `json:"routerKernel"`
			Scopes         []string            `json:"scopes"`
		}{mode, expires, groupID, groupName, ar.KeyID, ar.KeyName, ar.KeyPrefix, "api_key",
			ar.Modules, d.Version, d.kernelName(), scopes})
		return
	}
	httpxJSON(w, http.StatusOK, struct {
		AccessMode     string `json:"accessMode"`
		Kind           string `json:"kind"`
		OpenboxVersion string `json:"openboxVersion"`
		RouterKernel   string `json:"routerKernel"`
	}{AccessReadWrite, "session", d.Version, d.kernelName()})
}

var profileReadScopes = []string{
	"routing:read", "clients:read", "dns:read", "chain:read", "share:read", "client_apps:read", "kernel:read",
}
var profileWriteScopes = []string{
	"routing:write", "clients:write", "dns:write", "chain:write", "share:write", "client_apps:write", "kernel:write",
}

func (d OpenDeps) manifest(w http.ResponseWriter, r *http.Request) {
	setKeyResponseHeaders(w)
	ar, isKey := APIKeyAuth(r.Context())
	catalog := loadManifestCatalog()
	modules := make([]manifestModule, 0, len(catalog))
	accessMode := AccessReadWrite
	if isKey {
		if hasAnyWrite(ar.Modules) {
			accessMode = AccessReadWrite
		} else {
			accessMode = AccessReadOnly
		}
	}
	for _, raw := range catalog {
		mod := raw
		count := 0
		for _, p := range ar.Modules[mod.ID] {
			if p == "read" {
				count |= 1
			}
			if p == "write" {
				count |= 2
			}
		}
		if isKey {
			if count == 0 {
				continue
			}
			mod.Read = append([]string(nil), raw.Read...)
			mod.ProfileRead = append([]string(nil), raw.ProfileRead...)
			if count&2 != 0 {
				mod.Actions = []string{"read", "write"}
				mod.Write = append([]string(nil), raw.Write...)
				mod.ProfileWrite = append([]string(nil), raw.ProfileWrite...)
				if raw.Semantics != nil {
					s := *raw.Semantics
					mod.Semantics = &s
				}
			} else {
				mod.Actions = []string{"read"}
				mod.Write = nil
				mod.ProfileWrite = nil
				mod.Semantics = nil
			}
		}
		modules = append(modules, mod)
	}
	common := []string{"GET /api/health", "GET /api/open/manifest", "GET /api/open/whoami"}
	if !isKey {
		common = append(common, "GET /api/openbox/profile", "PUT /api/openbox/profile")
	} else {
		if allowsAny(ar, profileReadScopes) {
			common = append(common, "GET /api/openbox/profile")
		}
		if allowsAny(ar, profileWriteScopes) {
			common = append(common, "PUT /api/openbox/profile")
		}
	}
	httpxJSON(w, http.StatusOK, struct {
		Schema       int    `json:"schema"`
		Version      string `json:"version"`
		RouterKernel string `json:"routerKernel"`
		AccessMode   string `json:"accessMode"`
		Auth         struct {
			Headers              []string `json:"headers"`
			QueryParamsForbidden []string `json:"queryParamsForbidden"`
		} `json:"auth"`
		Common  []string         `json:"common"`
		Modules []manifestModule `json:"modules"`
	}{
		Schema: 1, Version: d.Version, RouterKernel: d.kernelName(), AccessMode: accessMode,
		Auth: struct {
			Headers              []string `json:"headers"`
			QueryParamsForbidden []string `json:"queryParamsForbidden"`
		}{[]string{"X-API-Key", "Authorization: Bearer <key>"}, []string{"api_key", "apikey", "token"}},
		Common: common, Modules: modules,
	})
}

func (d OpenDeps) recentLogs(w http.ResponseWriter, r *http.Request) {
	setKeyResponseHeaders(w)
	q := r.URL.Query()
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	if source == "" {
		source = "kernel"
	}
	if source != "kernel" && source != "panel" && source != "all" {
		writeKeyError(w, http.StatusBadRequest, "INVALID_REQUEST", "source 仅支持 kernel、panel 或 all")
		return
	}
	limit := 50
	if raw, ok := q["limit"]; ok && len(raw) > 0 {
		n, err := strconv.Atoi(strings.TrimSpace(raw[0]))
		if err != nil || n < 1 {
			writeKeyError(w, http.StatusBadRequest, "INVALID_REQUEST", "limit 必须是整数（1..100）")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	fn := d.RecentLogs
	if fn == nil {
		fn = defaultRecentLogs
	}
	lines, truncated, err := fn(r.Context(), source, limit)
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取日志失败："+err.Error())
		return
	}
	if lines == nil {
		lines = []string{}
	}
	httpxJSON(w, http.StatusOK, struct {
		Source    string   `json:"source"`
		Limit     int      `json:"limit"`
		Lines     []string `json:"lines"`
		Truncated bool     `json:"truncated"`
	}{source, limit, lines, truncated})
}

func defaultRecentLogs(ctx context.Context, source string, limit int) ([]string, bool, error) {
	panel := []string{}
	if source == "panel" {
		return panel, false, nil
	}
	var out string
	if b, err := exec.CommandContext(ctx, "logread").Output(); err == nil {
		out = string(b)
	} else if b2, err2 := exec.CommandContext(ctx, "journalctl", "-n", "300", "--no-pager", "-o", "short-iso").Output(); err2 == nil {
		out = string(b2)
	} else {
		return nil, false, nil
	}
	raw := strings.Split(strings.TrimRight(out, "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimRight(l, "\r")
		if l == "" {
			continue
		}
		low := strings.ToLower(l)
		if strings.Contains(low, "mihomo[") || strings.Contains(low, "sing-box[") || strings.Contains(low, "openbox-core[") {
			if source == "all" {
				l = "[kernel] " + l
			}
			lines = append(lines, l)
		}
	}
	truncated := false
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
		truncated = true
	}
	if source == "all" {
		pl := make([]string, 0, len(panel)+len(lines))
		for _, l := range panel {
			pl = append(pl, "[panel] "+l)
		}
		pl = append(pl, lines...)
		if len(pl) > limit {
			pl = pl[len(pl)-limit:]
			truncated = true
		}
		lines = pl
	}
	return lines, truncated, nil
}

func httpxJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeKeyError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "响应编码失败")
		return
	}
	body = append(body, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
