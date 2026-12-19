// Package contentfilter 实现 /api/openbox/content-filter*:内容过滤规则集的列表、新建 / 更新、启停、删除、预览、恢复默认、取文本。
// 响应形状取自前端 api/clientApp.ts,没有参照上游:新建 / 更新 / 启停 / 删除 / 恢复默认都回整份最新列表 { sets, sha256, size }。
package contentfilter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	cf "github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
)

// Service 是本分组要用的功能(*contentfilter.Service 满足)。
type Service interface {
	List(ctx context.Context) (cf.List, error)
	Source(ctx context.Context, id string) (string, error)
	Preview(ctx context.Context, in cf.PreviewInput) (string, error)
	Save(ctx context.Context, in cf.SaveInput) (cf.List, error)
	SetEnabled(ctx context.Context, id string, enabled bool) (cf.List, error)
	Delete(ctx context.Context, id string) (cf.List, error)
	RestoreDefaults(ctx context.Context) (cf.List, error)
}

// Deps 是本分组的依赖。
type Deps struct{ Service Service }

// 请求体上限:规则文本最大 512 KiB,加上 JSON 转义和其它字段留足余量。
const maxBody = 2 << 20

type handlers struct{ s Service }

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Service}
	mux.HandleFunc("/api/openbox/content-filter", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.list, http.MethodPost: h.save,
	}))
	mux.HandleFunc("/api/openbox/content-filter/preview", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.preview,
	}))
	mux.HandleFunc("/api/openbox/content-filter/restore-defaults", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.restore,
	}))
	mux.HandleFunc("/api/openbox/content-filter/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: h.patch, http.MethodDelete: h.delete,
	}))
	mux.HandleFunc("/api/openbox/content-filter/{id}/source", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.source,
	}))
}

func fail(w http.ResponseWriter, err error, fallback string) {
	var ie *cf.InputError
	var ri *rulelist.InputError
	var fe *rulelist.FetchError
	switch {
	case errors.As(err, &ie):
		httpx.Error(w, http.StatusBadRequest, ie.Msg)
	case errors.As(err, &ri):
		httpx.Error(w, http.StatusBadRequest, ri.Msg)
	case errors.As(err, &fe):
		httpx.Error(w, http.StatusBadGateway, fe.Msg)
	case errors.Is(err, cf.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, cf.ErrUnsupported):
		httpx.Error(w, http.StatusNotImplemented, err.Error())
	default:
		httpx.Error(w, http.StatusInternalServerError, fallback+": "+err.Error())
	}
}

func (h *handlers) reply(w http.ResponseWriter, l cf.List, err error, fallback string) {
	if err != nil {
		fail(w, err, fallback)
		return
	}
	httpx.JSON(w, http.StatusOK, l)
}

func (h *handlers) list(w http.ResponseWriter, r *http.Request) {
	l, err := h.s.List(r.Context())
	h.reply(w, l, err, "读取内容过滤失败")
}

type saveBody struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Dialect   string         `json:"dialect"`
	SourceURL string         `json:"sourceUrl"`
	Text      *string        `json:"text"`
	Arguments map[string]any `json:"arguments"`
}

func (h *handlers) save(w http.ResponseWriter, r *http.Request) {
	var b saveBody
	// 511:保存接口的坏 JSON / 空体统一回 invalid content filter payload(与 preview 一致)。
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if rerr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(rerr, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		httpx.Error(w, http.StatusBadRequest, "invalid content filter payload")
		return
	}
	if strings.TrimSpace(string(raw)) == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid content filter payload")
		return
	}
	// 字段类型不符按「没传」处理(如 arguments:[] 由服务报规则文件为空),顶层不是对象仍 invalid payload。
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		httpx.Error(w, http.StatusBadRequest, "invalid content filter payload")
		return
	}
	b.ID, _ = m["id"].(string)
	b.Name, _ = m["name"].(string)
	b.Dialect, _ = m["dialect"].(string)
	b.SourceURL, _ = m["sourceUrl"].(string)
	if t, ok := m["text"].(string); ok {
		b.Text = &t
	}
	if a, ok := m["arguments"].(map[string]any); ok {
		b.Arguments = a
	}
	l, err := h.s.Save(r.Context(), cf.SaveInput{
		ID: b.ID, Name: b.Name, Dialect: b.Dialect, SourceURL: b.SourceURL, Text: b.Text, Arguments: b.Arguments,
	})
	if errors.Is(err, cf.ErrNotFound) {
		// 511:POST 带不存在的 id 保存统一 400 规则集不存在(PATCH/DELETE 仍是 404)。
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.reply(w, l, err, "保存内容过滤失败")
}

func (h *handlers) preview(w http.ResponseWriter, r *http.Request) {
	var b saveBody
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if rerr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(rerr, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		httpx.Error(w, http.StatusBadRequest, "invalid content filter payload")
		return
	}
	if strings.TrimSpace(string(raw)) == "" || json.Unmarshal(raw, &b) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid content filter payload")
		return
	}
	text, err := h.s.Preview(r.Context(), cf.PreviewInput{Dialect: b.Dialect, SourceURL: b.SourceURL, Arguments: b.Arguments})
	if err != nil {
		fail(w, err, "解析规则链接失败")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"text": text})
}

func (h *handlers) patch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := h.s.Source(r.Context(), id); err != nil {
		h.reply(w, cf.List{}, err, "修改内容过滤失败")
		return
	}
	var b struct {
		Enabled any `json:"enabled"`
	}
	if !httpx.DecodeJSON(w, r, &b, 4<<10) {
		return
	}
	on, ok := b.Enabled.(bool)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "开关格式不合法")
		return
	}
	l, err := h.s.SetEnabled(r.Context(), id, on)
	h.reply(w, l, err, "修改内容过滤失败")
}

func (h *handlers) delete(w http.ResponseWriter, r *http.Request) {
	l, err := h.s.Delete(r.Context(), r.PathValue("id"))
	h.reply(w, l, err, "删除内容过滤失败")
}

func (h *handlers) restore(w http.ResponseWriter, r *http.Request) {
	l, err := h.s.RestoreDefaults(r.Context())
	h.reply(w, l, err, "恢复默认失败")
}

func (h *handlers) source(w http.ResponseWriter, r *http.Request) {
	text, err := h.s.Source(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, "读取规则文本失败")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"text": text})
}
