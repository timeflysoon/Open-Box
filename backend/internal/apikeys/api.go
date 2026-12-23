package apikeys

import (
	"errors"
	"net"
	"net/http"
	"strconv"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
)

// Register 注册 API Key 管理接口(只允许 Web 管理员会话访问,API Key 中间件对它们永久拒绝)。
func Register(mux *http.ServeMux, s *Service) {
	h := &handlers{s: s}
	mux.HandleFunc("/api/openbox/api-key-groups", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.listGroups, http.MethodPost: h.createGroup,
	}))
	mux.HandleFunc("/api/openbox/api-key-groups/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: h.updateGroup, http.MethodDelete: h.deleteGroup,
	}))
	mux.HandleFunc("/api/openbox/api-keys", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.listKeys, http.MethodPost: h.createKey,
	}))
	mux.HandleFunc("/api/openbox/api-keys/audit", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.audit,
	}))
	mux.HandleFunc("/api/openbox/api-keys/disable-all", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.disableAll,
	}))
	mux.HandleFunc("/api/openbox/api-keys/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: h.updateKey, http.MethodDelete: h.deleteKey,
	}))
	mux.HandleFunc("/api/openbox/api-keys/{id}/reveal", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.revealKey,
	}))
	mux.HandleFunc("/api/openbox/api-keys/{id}/rotate", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.rotateKey,
	}))
}

type handlers struct{ s *Service }

func setAPIKeySecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func (h *handlers) guardMutation(w http.ResponseWriter, r *http.Request) bool {
	if !h.s.passwordEnabled() {
		h.writeErr(w, errAccessPasswordDisabled())
		return false
	}
	if !httpx.RequireSameOrigin(w, r) {
		return false
	}
	return true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *handlers) writeErr(w http.ResponseWriter, err error) {
	setAPIKeySecurityHeaders(w)
	var ae *Error
	if errors.As(err, &ae) {
		httpx.JSON(w, ae.Status, map[string]any{"code": ae.Code, "message": ae.Message})
		return
	}
	httpx.Error(w, http.StatusInternalServerError, err.Error())
}

func (h *handlers) listGroups(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	list, mods, err := h.s.ListGroups()
	if err != nil {
		h.writeErr(w, internalError(err))
		return
	}
	httpx.JSON(w, http.StatusOK, struct {
		List                []GroupItem `json:"list"`
		MaxGroups           int         `json:"maxGroups"`
		Modules             []ModuleDef `json:"modules"`
		PasswordAuthEnabled bool        `json:"passwordAuthEnabled"`
	}{list, MaxGroups, mods, h.s.passwordEnabled()})
}

type groupBody struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	AccessMode  string              `json:"accessMode"`
	Modules     map[string][]string `json:"modules"`
}

func (h *handlers) createGroup(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	var b groupBody
	if !httpx.DecodeJSON(w, r, &b, 256<<10) {
		return
	}
	item, err := h.s.CreateGroup(b.Name, b.Description, b.AccessMode, b.Modules)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "group_created", GroupID: item.ID, GroupName: item.Name, Method: r.Method,
		Path: r.URL.Path, Status: http.StatusCreated, ClientIP: clientIP(r),
		Detail: "accessMode=" + item.AccessMode + " scopes=" + strconv.Itoa(len(item.Scopes))})
	httpx.JSON(w, http.StatusCreated, map[string]any{"item": item})
}

func (h *handlers) updateGroup(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	var b groupBody
	if !httpx.DecodeJSON(w, r, &b, 256<<10) {
		return
	}
	id := r.PathValue("id")
	item, revoked, err := h.s.UpdateGroup(id, b.Name, b.Description, b.AccessMode, b.Modules)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "group_updated", GroupID: item.ID, GroupName: item.Name, Method: r.Method,
		Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r),
		Detail: "accessMode=" + item.AccessMode + " scopes=" + strconv.Itoa(len(item.Scopes)) + " revokedStreams=" + strconv.Itoa(revoked)})
	httpx.JSON(w, http.StatusOK, struct {
		Item           GroupItem `json:"item"`
		RevokedStreams int       `json:"revokedStreams"`
	}{item, revoked})
}

func (h *handlers) deleteGroup(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	item, err := h.s.DeleteGroup(r.PathValue("id"))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "group_deleted", GroupID: item.ID, GroupName: item.Name, Method: r.Method,
		Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r)})
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *handlers) listKeys(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	list, err := h.s.ListKeys()
	if err != nil {
		h.writeErr(w, internalError(err))
		return
	}
	httpx.JSON(w, http.StatusOK, struct {
		List                []KeyItem `json:"list"`
		MaxKeys             int       `json:"maxKeys"`
		PasswordAuthEnabled bool      `json:"passwordAuthEnabled"`
	}{list, MaxKeys, h.s.passwordEnabled()})
}

type keyBody struct {
	Name          string              `json:"name"`
	GroupID       string              `json:"groupId"`
	AccessMode    string              `json:"accessMode"`
	Modules       map[string][]string `json:"modules"`
	ExpiresInDays *int                `json:"expiresInDays"`
}

func (h *handlers) createKey(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	var b keyBody
	if !httpx.DecodeJSON(w, r, &b, 512<<10) {
		return
	}
	in := KeyInput{Name: b.Name, GroupID: b.GroupID, AccessMode: b.AccessMode, Modules: b.Modules}
	if b.ExpiresInDays != nil {
		in.HasExpiry = true
		in.ExpiresInDays = *b.ExpiresInDays
	}
	item, secret, err := h.s.CreateKey(in)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "key_created", KeyID: item.ID, KeyName: item.Name, GroupID: item.GroupID,
		GroupName: item.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusCreated, ClientIP: clientIP(r)})
	httpx.JSON(w, http.StatusCreated, struct {
		Item   KeyItem `json:"item"`
		Secret string  `json:"secret"`
	}{item, secret})
}

func (h *handlers) updateKey(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	var b struct {
		Name          *string             `json:"name"`
		Enabled       *bool               `json:"enabled"`
		GroupID       *string             `json:"groupId"`
		AccessMode    *string             `json:"accessMode"`
		Modules       map[string][]string `json:"modules"`
		ExpiresInDays *int                `json:"expiresInDays"`
	}
	if !httpx.DecodeJSON(w, r, &b, 512<<10) {
		return
	}
	p := KeyPatch{Name: b.Name, Enabled: b.Enabled, GroupID: b.GroupID, AccessMode: b.AccessMode,
		Modules: b.Modules, HasModules: b.Modules != nil, ExpiresInDays: b.ExpiresInDays}
	id := r.PathValue("id")
	item, revoked, err := h.s.UpdateKey(id, p)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	detail := "enabled=" + strconv.FormatBool(item.Enabled) + " revokedStreams=" + strconv.Itoa(revoked)
	h.s.RecordAudit(AuditEntry{Event: "key_updated", KeyID: item.ID, KeyName: item.Name, GroupID: item.GroupID,
		GroupName: item.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r), Detail: detail})
	httpx.JSON(w, http.StatusOK, struct {
		Item           KeyItem `json:"item"`
		RevokedStreams int     `json:"revokedStreams"`
	}{item, revoked})
}

func (h *handlers) revealKey(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	id := r.PathValue("id")
	secret, err := h.s.RevealKey(id)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	list, _ := h.s.ListKeys()
	var item KeyItem
	for _, it := range list {
		if it.ID == id {
			item = it
			break
		}
	}
	h.s.RecordAudit(AuditEntry{Event: "key_revealed", KeyID: id, KeyName: item.Name, GroupID: item.GroupID,
		GroupName: item.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r)})
	httpx.JSON(w, http.StatusOK, map[string]string{"id": id, "secret": secret})
}

func (h *handlers) rotateKey(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	id := r.PathValue("id")
	item, secret, revoked, err := h.s.RotateKey(id)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "key_rotated", KeyID: item.ID, KeyName: item.Name, GroupID: item.GroupID,
		GroupName: item.GroupName, Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r),
		Detail: "revokedStreams=" + strconv.Itoa(revoked)})
	httpx.JSON(w, http.StatusOK, struct {
		Item           KeyItem `json:"item"`
		RevokedStreams int     `json:"revokedStreams"`
		Secret         string  `json:"secret"`
	}{item, revoked, secret})
}

func (h *handlers) deleteKey(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	item, revoked, err := h.s.DeleteKey(r.PathValue("id"))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "key_deleted", KeyID: item.ID, KeyName: item.Name, GroupID: item.GroupID,
		Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: clientIP(r),
		Detail: "revokedStreams=" + strconv.Itoa(revoked)})
	httpx.JSON(w, http.StatusOK, struct {
		OK             bool `json:"ok"`
		RevokedStreams int  `json:"revokedStreams"`
	}{true, revoked})
}

func (h *handlers) disableAll(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	if !h.guardMutation(w, r) {
		return
	}
	disabled, revoked, err := h.s.DisableAll()
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.s.RecordAudit(AuditEntry{Event: "key_disable_all", Method: r.Method, Path: r.URL.Path, Status: http.StatusOK,
		ClientIP: clientIP(r), Detail: "disabled=" + strconv.Itoa(disabled) + " revokedStreams=" + strconv.Itoa(revoked)})
	httpx.JSON(w, http.StatusOK, struct {
		DisabledCount  int  `json:"disabledCount"`
		OK             bool `json:"ok"`
		RevokedStreams int  `json:"revokedStreams"`
	}{disabled, true, revoked})
}

func (h *handlers) audit(w http.ResponseWriter, r *http.Request) {
	setAPIKeySecurityHeaders(w)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("pageSize"))
	res, err := h.s.QueryAudit(AuditQuery{
		Source: q.Get("source"), KeyID: q.Get("keyId"), GroupID: q.Get("groupId"),
		Event: q.Get("event"), Q: q.Get("q"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if res.Source == "rejections" {
		out := struct {
			Source     string      `json:"source"`
			Page       int         `json:"page"`
			PageSize   int         `json:"pageSize"`
			Total      int         `json:"total"`
			Rejections []Rejection `json:"rejections,omitempty"`
		}{res.Source, res.Page, res.PageSize, res.Total, res.Rejections}
		httpx.JSON(w, http.StatusOK, out)
		return
	}
	out := struct {
		Source   string       `json:"source"`
		Page     int          `json:"page"`
		PageSize int          `json:"pageSize"`
		Total    int          `json:"total"`
		Items    []AuditEntry `json:"items,omitempty"`
	}{res.Source, res.Page, res.PageSize, res.Total, res.Items}
	httpx.JSON(w, http.StatusOK, out)
}

// DisableAllInDataDir 给 CLI `openbox-panel api-key disable-all` 用:不依赖 HTTP 服务。
func DisableAllInDataDir(dataDir string) (int, error) {
	st, err := storeOpen(dataDir)
	if err != nil {
		return 0, err
	}
	svc := New(st, dataDir)
	disabled, _, err := svc.DisableAll()
	return disabled, err
}
