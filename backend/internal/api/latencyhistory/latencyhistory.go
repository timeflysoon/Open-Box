// Package latencyhistory 实现 /api/openbox/latency-history 的四个接口:
// GET 整份历史、GET version(只回 updatedAt,前端每 15 秒轮询)、POST samples(面板上报超时)、POST sync(立刻读一次内核)。
// 响应形状取自前端 api/openbox.ts,没有参照上游。
package latencyhistory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	lh "github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
)

// Service 是本分组要用的功能(*latencyhistory.Service 满足)。
type Service interface {
	Get(ctx context.Context) (lh.History, int64, error)
	Add(ctx context.Context, in []lh.Input) (lh.History, error)
	Sync(ctx context.Context) (lh.History, error)
}

// Deps 是本分组的依赖。
type Deps struct{ Service Service }

const maxBody = 256 << 10

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Service}
	mux.HandleFunc("/api/openbox/latency-history", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.get}))
	mux.HandleFunc("/api/openbox/latency-history/version", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.version}))
	mux.HandleFunc("/api/openbox/latency-history/samples", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.samples}))
	mux.HandleFunc("/api/openbox/latency-history/sync", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.sync}))
}

type handlers struct{ s Service }

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	hist, up, err := h.s.Get(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"history": nonNil(hist), "updatedAt": up})
}

func (h *handlers) version(w http.ResponseWriter, r *http.Request) {
	_, up, err := h.s.Get(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"updatedAt": up})
}

const badSampleMsg = "samples[] must be { name, time (ISO), delay >= 0, node? }"

func parseSamples(raw []byte) ([]lh.Input, string) {
	if strings.TrimSpace(string(raw)) == "" {
		return nil, "samples must be an array"
	}
	// 511 先解成 map[string]interface{}:顶层数组/标量的类型错误文案与上游一致。
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err.Error()
	}
	if env == nil {
		return nil, "samples must be an array"
	}
	sv, ok := env["samples"]
	if !ok || sv == nil {
		return nil, "samples must be an array"
	}
	items, ok := sv.([]any)
	if !ok {
		return nil, "samples must be an array"
	}
	if len(items) > 500 {
		return nil, "too many samples"
	}
	out := make([]lh.Input, 0, len(items))
	for _, it := range items {
		obj, ok := it.(map[string]any)
		if !ok {
			return nil, badSampleMsg
		}
		name, ok := obj["name"].(string)
		if !ok || name == "" {
			return nil, badSampleMsg
		}
		ts, ok := obj["time"].(string)
		if !ok {
			return nil, badSampleMsg
		}
		if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
			return nil, badSampleMsg
		}
		delay, ok := obj["delay"].(float64)
		if !ok || math.IsNaN(delay) || math.IsInf(delay, 0) || delay < 0 {
			return nil, badSampleMsg
		}
		if nv, has := obj["node"]; has {
			if _, ok := nv.(string); !ok {
				return nil, badSampleMsg
			}
		}
		out = append(out, lh.Input{Name: name, Time: ts, Delay: int(delay)})
	}
	return out, ""
}

func (h *handlers) samples(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		httpx.MessageNoEscape(w, http.StatusRequestEntityTooLarge, "请求体太大或读取失败")
		return
	}
	items, msg := parseSamples(raw)
	if msg != "" {
		httpx.MessageNoEscape(w, http.StatusBadRequest, msg)
		return
	}
	hist, err := h.s.Add(r.Context(), items)
	if err != nil {
		var ie *lh.InputError
		if errors.As(err, &ie) {
			httpx.MessageNoEscape(w, http.StatusBadRequest, badSampleMsg)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{"ok": true, "history": nonNil(hist)}
	// 516:回包带上记录后的 updatedAt(前端用水位判断本地镜像要不要推进)
	if _, up, gerr := h.s.Get(r.Context()); gerr == nil {
		out["updatedAt"] = up
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (h *handlers) sync(w http.ResponseWriter, r *http.Request) {
	hist, err := h.s.Sync(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{"history": nonNil(hist)}
	if _, up, gerr := h.s.Get(r.Context()); gerr == nil {
		out["updatedAt"] = up
	}
	httpx.JSON(w, http.StatusOK, out)
}

func nonNil(h lh.History) lh.History {
	if h == nil {
		return lh.History{}
	}
	return h
}
