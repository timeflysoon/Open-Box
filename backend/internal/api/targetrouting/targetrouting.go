// Package targetrouting 实现 /api/openbox/profile/target-routing(连接页「改分流」):
// GET 按目标查命中的目标分流(?target=&type=&original=,或 ?target=&first=1 只取第一个命中),POST 加规则,DELETE 删规则。
// 逻辑在 internal/targetrouting;本包只做参数解析、状态码和 applied。
package targetrouting

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/targetrouting"
)

const maxBody = 64 << 10

// PendingFunc 判断「配置改了、内核还没用上」。内核没在运行、或判断不了时返回 (false, nil)
// (与服务状态的 pendingRestart、订阅保存的 applied 同一个口径)。
type PendingFunc func(ctx context.Context) (pending bool, reasons []string)

// ApplyResult 是一次在线热更新(hotapply.Service.RunNow)的返回摘要。
type ApplyResult struct {
	OK      bool
	Changed int
	Skipped string
	Message string
}

// ApplyFunc 是增删之后同步跑的一轮在线热更新(511:和档案保存同一套,响应带 changed)。
type ApplyFunc func(ctx context.Context) ApplyResult

// Deps 是本分组的依赖。
type Deps struct {
	Service *targetrouting.Service
	Pending PendingFunc // 为空 = applied 恒为「没应用」
	Apply   ApplyFunc   // 为空 = 不做在线热更新(单测 / 未装配),退回旧口径
}

type handlers struct {
	s       *targetrouting.Service
	pending PendingFunc
	apply   ApplyFunc
}

// Register 把本分组的接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Service, pending: d.Pending, apply: d.Apply}
	mux.HandleFunc("/api/openbox/profile/target-routing", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:    h.get,
		http.MethodPost:   h.post,
		http.MethodPut:    h.post, // 511:PUT 与 POST 同一校验/处理(空体→400 Invalid destination or routing policy)
		http.MethodDelete: h.del,
	}))
}

// fail 把服务层的错误翻成状态码。注意 404 不能用:前端把 404 当成「后端不支持此操作」。
func fail(w http.ResponseWriter, err error, what string) {
	var in *targetrouting.InputError
	var ce *targetrouting.ConflictError
	var ve *profile.ValidationError
	switch {
	case errors.As(err, &in):
		httpx.Error(w, http.StatusBadRequest, in.Msg)
	case errors.As(err, &ce):
		httpx.Error(w, http.StatusConflict, ce.Msg)
	case errors.As(err, &ve):
		httpx.Error(w, http.StatusBadRequest, ve.Msg)
	case errors.Is(err, targetrouting.ErrCoreUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, "openbox-core 不可用,暂时无法查看目标分流")
	default:
		httpx.Error(w, http.StatusInternalServerError, what+": "+err.Error())
	}
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	first := q.Get("first") == "1"
	res, err := h.s.FindWithOriginal(r.Context(), q.Get("target"), q.Get("type"), q.Get("original"), first)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		var in *targetrouting.InputError
		var ve *profile.ValidationError
		if errors.As(err, &in) || errors.As(err, &ve) {
			httpx.Error(w, http.StatusBadRequest, "Invalid destination")
			return
		}
		fail(w, err, "查询目标分流失败")
		return
	}
	if first {
		var name any
		if res.First != nil {
			name = res.First.Name
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"name": name})
		return
	}
	httpx.JSONTopSorted(w, http.StatusOK, res.Lookup)
}

type addBody struct {
	Target    string   `json:"target"`
	Type      string   `json:"type"`
	PolicyIDs []string `json:"policyIds"`
}

type pendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
}

// applied 是保存之后「内核用上没有」(前端 OpenboxTargetRoutingApplied)。511 实测:增删之后同步做一轮在线热更新
// (和档案保存同一套),成功回 ok:true + changed(变化的顶层配置段落数),最终待重启看 pendingRestart;
// 没接 Apply(单测 / 未装配)或档案没变时退回旧口径:ok = !pending、changed=0,档案没变时 skipped="unchanged"。
type applied struct {
	Changed        int            `json:"changed"`
	OK             bool           `json:"ok"`
	Skipped        string         `json:"skipped,omitempty"`
	Message        string         `json:"message,omitempty"`
	PendingRestart pendingRestart `json:"pendingRestart"`
}

func (h *handlers) applied(ctx context.Context, c *targetrouting.Change) applied {
	a := applied{}
	if h.apply != nil && c.Changed {
		r := h.apply(ctx)
		a.OK, a.Changed, a.Message = r.OK, r.Changed, r.Message
	}
	var pending bool
	var reasons []string
	if h.pending != nil {
		pending, reasons = h.pending(ctx)
	}
	if reasons == nil {
		reasons = []string{}
	}
	if h.apply == nil || !c.Changed {
		a.OK = !pending
	}
	a.PendingRestart = pendingRestart{Pending: pending, Reasons: reasons}
	if !c.Changed {
		a.Skipped = "unchanged"
	}
	return a
}

func (h *handlers) reply(w http.ResponseWriter, r *http.Request, c *targetrouting.Change, err error, what string) {
	if err != nil {
		fail(w, err, what)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"applied": h.applied(r.Context(), c)})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any, errMsg string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	err := json.NewDecoder(r.Body).Decode(v)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return false
	}
	httpx.Error(w, http.StatusBadRequest, errMsg)
	return false
}

func (h *handlers) post(w http.ResponseWriter, r *http.Request) {
	var b addBody
	if !decodeBody(w, r, &b, "Invalid destination or routing policy") {
		return
	}
	c, err := h.s.Add(r.Context(), b.Target, b.Type, b.PolicyIDs)
	h.reply(w, r, c, err, "保存目标分流失败")
}

func (h *handlers) del(w http.ResponseWriter, r *http.Request) {
	var b targetrouting.RemoveRequest
	if !decodeBody(w, r, &b, "Invalid rule") {
		return
	}
	c, err := h.s.Remove(r.Context(), b)
	h.reply(w, r, c, err, "删除目标分流规则失败")
}
