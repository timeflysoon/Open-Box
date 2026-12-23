package subscriptions

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// 订阅的导入进度用 ndjson 逐行回,行格式与上游 v0.1.511 一致:
//
//	{"progress":{"stage":"fetching","host":"example.com","total":2,"completed":1}}
//	{"result":{...与普通 JSON 响应同形...}}
//	{"error":"订阅地址不可达","status":502}
//
// 客户端不要求流时不走这条路(浏览器直接打开、老面板),响应仍是一份普通 JSON。
const ndjsonMIME = "application/x-ndjson"

// acceptsNDJSON 判断客户端要不要流式:Accept 里明确要 application/x-ndjson 才算。
func acceptsNDJSON(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept"), ",") {
		mt := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if mt == ndjsonMIME || mt == "application/ndjson" {
			return true
		}
	}
	return false
}

// stream 往响应里逐行写;客户端断开后 write 失败,后续写全部跳过(不再记日志、不重试)。
type stream struct {
	enc     *json.Encoder
	flusher http.Flusher
	ok      bool
}

func newStream(w http.ResponseWriter) *stream {
	w.Header().Set("Content-Type", ndjsonMIME)
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	f, _ := w.(http.Flusher)
	return &stream{enc: json.NewEncoder(w), flusher: f, ok: true}
}

func (s *stream) write(v any) {
	if !s.ok {
		return
	}
	if err := s.enc.Encode(v); err != nil {
		s.ok = false
		return
	}
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

// progress 是给 subs.WithProgress 用的回调,一条进度一行。
func (s *stream) progress(p subs.Progress) {
	s.write(map[string]any{"progress": p})
}

func (s *stream) result(v any) {
	s.write(map[string]any{"result": v})
}

func (s *stream) fail(err error, what string) {
	code, msg := errStatus(err, what)
	s.write(map[string]any{"error": msg, "status": code})
}

// errStatus 把服务层错误翻成 HTTP 状态码与给用户看的文案。JSON 与 ndjson 两条路共用一份,
// 免得同一种错在两条路上回不同的码。
func errStatus(err error, what string) (int, string) {
	var ie *subs.InputError
	switch {
	case errors.As(err, &ie):
		return http.StatusBadRequest, ie.Msg
	case errors.Is(err, subs.ErrNotFound):
		return http.StatusNotFound, err.Error()
	// 526 并发刷新:被更新的刷新/更新抢先 -> 409;拉取期间记录被改 -> 400。
	case errors.Is(err, subs.ErrRefreshSuperseded):
		return http.StatusConflict, err.Error()
	case errors.Is(err, subs.ErrModifiedWhileRefreshing):
		return http.StatusBadRequest, err.Error()
	// 登录来源的错误(站点那边的问题、凭据失效、loginId 不认)一律 400,对齐上游
	// panel/server/index.mjs 里 /login、/preview 的 catch(p.status(400))。
	case subs.IsLoginError(err):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, sub.ErrEmpty), errors.Is(err, sub.ErrNoNodes), errors.Is(err, sub.ErrUnrecognized), errors.Is(err, sub.ErrClashInvalid):
		return http.StatusBadRequest, err.Error()
	default:
		// 对齐 511(实测 v0.1.511 订阅预览/刷新拉取失败均 400:HTTP 403 拒绝、连接超时都是 400)。
		// 462 api/subscriptions.mjs 的 /:id/refresh catch 也是统一 400。
		var fe *sub.FetchError
		if errors.As(err, &fe) {
			return http.StatusBadRequest, err.Error()
		}
		return http.StatusInternalServerError, what + ": " + err.Error()
	}
}
