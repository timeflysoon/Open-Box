// Package groups 实现 /api/openbox/groups(GET 读取 / PUT 整份覆盖)。
package groups

import (
	"context"
	"errors"
	"net/http"

	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
)

const maxBody = 4 << 20 // 4 MiB

// ApplyResult 是在线热更新的摘要(与订阅保存的 applied 同口径)。
type ApplyResult struct {
	OK      bool
	Changed int
	Skipped string
	Message string
	Reason  string
	// ChainInvalid:这次失败是 511 的链式代理上游无效 / 成环(mihomo),待重启原因按 511 报 system。
	ChainInvalid bool
}

// Deps 是本分组的依赖。
type Deps struct {
	Groups *nodegroups.Service
	// Bandwidth 返回档案里的带宽检测设置(511 的 GET /groups 带这个对象);为空时不带。
	Bandwidth func(ctx context.Context) any
	// Apply 为空时不在这里同步在线更新(只有单测/未装配时);有值时 PUT 响应带 applied。
	Apply func(ctx context.Context) ApplyResult
	// Pending 返回「改了配置但内核还没用上」(原因与明细,对齐 511 的 pendingRestart)。
	Pending func(ctx context.Context) (bool, []string, []string)
}

type handlers struct {
	g         *nodegroups.Service
	bandwidth func(ctx context.Context) any
	apply     func(ctx context.Context) ApplyResult
	pending   func(ctx context.Context) (bool, []string, []string)
}

type pendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
	Details []string `json:"details,omitempty"`
}

type applied struct {
	Changed        int            `json:"changed"`
	OK             bool           `json:"ok"`
	Skipped        string         `json:"skipped,omitempty"`
	Message        string         `json:"message,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	PendingRestart pendingRestart `json:"pendingRestart"`
}

// Register 把本分组的接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{g: d.Groups, bandwidth: d.Bandwidth, apply: d.Apply, pending: d.Pending}
	mux.HandleFunc("/api/openbox/groups", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.get,
		http.MethodPut: h.put,
	}))
}

func (h *handlers) fail(w http.ResponseWriter, err error, what string) {
	var in *nodegroups.InputError
	var ce *core.CoreError
	switch {
	case errors.As(err, &in):
		httpx.Error(w, http.StatusBadRequest, in.Msg)
	case errors.Is(err, nodegroups.ErrCoreUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, err.Error())
	case errors.As(err, &ce):
		httpx.Error(w, http.StatusBadRequest, "节点组无法处理:"+ce.Message)
	default:
		httpx.Error(w, http.StatusInternalServerError, what+err.Error())
	}
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	p, err := h.g.Get(r.Context())
	if err != nil {
		h.fail(w, err, "读取节点组失败: ")
		return
	}
	if h.bandwidth != nil {
		p.Bandwidth = h.bandwidth(r.Context())
	}
	httpx.JSONSorted(w, http.StatusOK, p)
}

func (h *handlers) put(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !httpx.DecodeJSON(w, r, &body, maxBody) {
		return
	}
	groups, ok := body["groups"].([]any)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "groups must be an array")
		return
	}
	res, err := h.g.Save(r.Context(), groups)
	if err != nil {
		h.fail(w, err, "保存节点组失败: ")
		return
	}
	out := map[string]any{
		"ok": true, "groups": res.Groups, "dropped": res.Dropped,
		"dangling": res.Dangling, "renamed": res.Renamed,
	}
	if h.apply != nil {
		ar := h.apply(r.Context())
		pending, reasons, details := false, []string{}, []string{}
		if h.pending != nil {
			pending, reasons, details = h.pending(r.Context())
			if reasons == nil {
				reasons = []string{}
			}
		}
		// 511 实测(.5):链式代理上游无效 / 成环(mihomo)时 pendingRestart 只报 system(明细照旧)。
		if ar.ChainInvalid && pending {
			reasons = []string{"system"}
		}
		pr := pendingRestart{Pending: pending, Reasons: reasons}
		if pending {
			pr.Details = details
		}
		out["applied"] = applied{Changed: ar.Changed, OK: ar.OK, Skipped: ar.Skipped, Message: ar.Message, Reason: ar.Reason,
			PendingRestart: pr}
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}
