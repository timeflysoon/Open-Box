// Package penetration 实现 POST /api/openbox/penetration。
// 请求 {"target": "域名或 IP"},响应形状取自前端 api/openbox.ts 的 OpenboxPenetrationResult,没有参照上游;
// 哪些字段还没做见 internal/penetration 的包注释。
package penetration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdiag"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/penetration"
)

// Service 是本分组要用的功能(*penetration.Service 满足)。
type Service interface {
	Query(ctx context.Context, target string) (*penetration.Result, error)
}

// optionsService 是 *penetration.Service 的可选能力:带上已知目标端口推算。
type optionsService interface {
	QueryWithOptions(ctx context.Context, raw string, port int, network string) (*penetration.Result, error)
}

var errPortRange = errors.New("port must be 1-65535")

// parsePredictPort 按 462/526 的口径校验规则路由的 port:缺省 / null / 空串表示未指定;
// 数字必须是 1-65535 的整数,字符串去掉首尾空白后必须是纯十进制整数(8080.0 不算)。
func parsePredictPort(raw any) (int, error) {
	switch v := raw.(type) {
	case nil:
		return 0, nil
	case float64:
		if v != math.Trunc(v) || v < 1 || v > 65535 {
			return 0, errPortRange
		}
		return int(v), nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 65535 {
			return 0, errPortRange
		}
		return n, nil
	default:
		return 0, errPortRange
	}
}

// Deps 是本分组的依赖。
type Deps struct{ Service Service }

const maxBody = 1 << 10

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Service}
	mux.HandleFunc("/api/openbox/penetration", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.query}))
}

type handlers struct{ s Service }

// decodeBody 按 511 的口径解请求体:空体当空对象;坏 JSON 回 {"message":"<Go 解码错误>"}。
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Message(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return false
		}
		httpx.Message(w, http.StatusBadRequest, err.Error())
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	if err := json.Unmarshal(raw, v); err != nil {
		// 511 实测:坏 JSON 回 Go json.Unmarshal 原文(unexpected end of JSON input 等)。
		httpx.Message(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (h *handlers) query(w http.ResponseWriter, r *http.Request) {
	var in dnsdiag.PredictRouteInput
	if !decodeBody(w, r, &in) {
		return
	}
	port, portErr := parsePredictPort(in.Port)
	if portErr != nil {
		// 462/526 都先校验 target 再校验 port:两个都错时回 target 的错误。
		if _, terr := penetration.ParseTarget(in.Target); terr != nil {
			var ie *penetration.InputError
			if errors.As(terr, &ie) {
				httpx.Message(w, http.StatusBadRequest, ie.Msg)
			} else {
				httpx.Message(w, http.StatusBadRequest, terr.Error())
			}
			return
		}
		httpx.Message(w, http.StatusBadRequest, portErr.Error())
		return
	}
	var res *penetration.Result
	var err error
	if port > 0 {
		if os, ok := h.s.(optionsService); ok {
			res, err = os.QueryWithOptions(r.Context(), in.Target, port, "")
		} else {
			res, err = h.s.Query(r.Context(), in.Target)
		}
	} else {
		res, err = h.s.Query(r.Context(), in.Target)
	}
	if err != nil {
		var ie *penetration.InputError
		switch {
		case errors.As(err, &ie):
			httpx.Message(w, http.StatusBadRequest, ie.Msg)
		case r.Context().Err() != nil:
			httpx.Message(w, http.StatusServiceUnavailable, "查询已取消")
		default:
			httpx.Message(w, http.StatusInternalServerError, "分流推算失败: "+err.Error())
		}
		return
	}
	// 511:顶层与嵌套对象按字典序输出(assumed,chain,dns,finalOutbound,firstLayer,matched,owner,resolved)。
	httpx.JSONSorted(w, http.StatusOK, res)
}
