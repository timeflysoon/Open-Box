// Package probeurl 实现连接页「改分流」连通性探测接口 POST /api/open/probe/url。
// 逻辑在 internal/urlprobe;本包只做请求体解码与错误形状({code:"INVALID_REQUEST",message})。
package probeurl

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/urlprobe"
)

// Service 是探测服务(*urlprobe.Service 满足)。
type Service interface {
	Probe(ctx context.Context, in urlprobe.URLProbeInput) (*urlprobe.URLProbeResult, error)
}

type Deps struct {
	Service Service
}

type handlers struct{ s Service }

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func invalid(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, apiError{Code: "INVALID_REQUEST", Message: msg})
}

// Register 把接口挂到 mux 上(只接受 POST,其余交给 httpx.Methods 按全站约定处理)。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Service}
	mux.HandleFunc("/api/open/probe/url", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.post}))
}

func (h *handlers) post(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, (64<<10)+1))
	if err != nil {
		invalid(w, "无效的 JSON 请求体："+err.Error())
		return
	}
	if len(raw) > 64<<10 {
		invalid(w, "无效的请求体：过大")
		return
	}
	var in urlprobe.URLProbeInput
	if err := json.Unmarshal(raw, &in); err != nil {
		invalid(w, "无效的 JSON 请求体："+err.Error())
		return
	}
	res, err := h.s.Probe(r.Context(), in)
	if err != nil {
		var ie *urlprobe.InputError
		if errors.As(err, &ie) {
			invalid(w, ie.Msg)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusInternalServerError, apiError{Code: "INTERNAL_ERROR", Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
