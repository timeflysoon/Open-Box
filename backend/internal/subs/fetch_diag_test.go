package subs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

type diagResp struct {
	body string
	err  error
}

func runFetchDiag(t *testing.T, resp []diagResp, ua string) (*sub.Fetched, *sub.Result, error, []string) {
	t.Helper()
	var seen []string
	s := &Service{fetch: func(_ context.Context, _, a string) (*sub.Fetched, error) {
		idx := len(seen)
		seen = append(seen, a)
		if idx >= len(resp) {
			return nil, errors.New("unexpected extra fetch")
		}
		if resp[idx].err != nil {
			return nil, resp[idx].err
		}
		return &sub.Fetched{Body: []byte(resp[idx].body)}, nil
	}}
	f, res, err := s.fetchAndParse(context.Background(), "https://x.example/sub", ua)
	return f, res, err, seen
}

func fillDiag(n int, r diagResp) []diagResp {
	out := make([]diagResp, n)
	for i := range out {
		out[i] = r
	}
	return out
}

// failPairs 把每个 UA 的非 429 失败扩成两次尝试（526 同一 UA 重试一次）。
func failPairs(items []diagResp) []diagResp {
	out := make([]diagResp, 0, len(items)*2)
	for _, r := range items {
		if r.err != nil {
			if fe, ok := r.err.(*sub.FetchError); ok && fe.StatusCode == 429 {
				out = append(out, r)
				continue
			}
			if strings.Contains(r.err.Error(), "429") {
				out = append(out, r)
				continue
			}
			out = append(out, r, r)
			continue
		}
		out = append(out, r)
	}
	return out
}

func TestFetchAndParseEmptyDiagnosticRank(t *testing.T) {
	// 识别成功但有 skipped(3) 胜过识别成功零节点(2)。
	resps := fillDiag(len(sub.SubscriptionUserAgents), diagResp{body: "hello world"})
	resps[0] = diagResp{body: `{"outbounds":[]}`}
	resps[1] = diagResp{body: "proxies:\n  - {name: a, type: badtype, server: 1.1.1.1, port: 1}\n"}
	_, _, err, _ := runFetchDiag(t, resps, "")
	if err == nil || !strings.Contains(err.Error(), "clash 格式") || !strings.Contains(err.Error(), "1 个 badtype（不支持这种协议）") {
		t.Fatalf("应选带 skipped 的 clash 诊断: %v", err)
	}

	// 同为识别成功零节点(2)时保留先尝试的 UA。
	resps = fillDiag(len(sub.SubscriptionUserAgents), diagResp{body: "hello world"})
	resps[0] = diagResp{body: `{"outbounds":[]}`}
	resps[1] = diagResp{body: "proxies: []"}
	_, _, err, _ = runFetchDiag(t, resps, "")
	if err == nil || err.Error() != "订阅解析成功（singbox 格式）,但里面一个节点都没有。" {
		t.Fatalf("同分应保留首个 singbox: %v", err)
	}

	// 识别成功零节点(2)胜过未识别非空正文(1)。
	resps = fillDiag(len(sub.SubscriptionUserAgents), diagResp{body: "hello world"})
	resps[1] = diagResp{body: "proxies: []"}
	_, _, err, _ = runFetchDiag(t, resps, "")
	if err == nil || err.Error() != "订阅解析成功（clash 格式）,但里面一个节点都没有。" {
		t.Fatalf("应选 clash 而非 unknown: %v", err)
	}

	// 未识别非空正文(1)胜过空正文未识别(0)。
	resps = fillDiag(len(sub.SubscriptionUserAgents), diagResp{body: "hello world"})
	resps[0] = diagResp{body: "   \n\t"}
	_, _, err, _ = runFetchDiag(t, resps, "")
	if err != sub.ErrUnrecognized {
		t.Fatalf("应返回 ErrUnrecognized: %v", err)
	}
}

func TestFetchAndParseEmptyBodyDoesNotHideErrors(t *testing.T) {
	// 空正文候选(0)不压过传输错误（传输错误不重试）。
	resps := []diagResp{
		{body: "   \n"},
		{err: errors.New("连不上")},
		{body: "hello world"},
	}
	_, _, err, seen := runFetchDiag(t, resps, "")
	if err == nil || err.Error() != "连不上" || len(seen) != 2 {
		t.Fatalf("err=%v seen=%d", err, len(seen))
	}

	// 空正文候选(0)不压过状态码聚合;零节点空响应不计入 tried(上游拒绝日志口径)。
	resps = []diagResp{{body: "  "}}
	rest := fillDiag(len(sub.SubscriptionUserAgents)-1, diagResp{err: &sub.FetchError{Msg: "forbid", StatusCode: 403}})
	rest[1] = diagResp{err: &sub.FetchError{Msg: "bad gateway", StatusCode: 502}}
	rest[2] = diagResp{err: &sub.FetchError{Msg: "bad gateway", StatusCode: 502}}
	rest[4] = diagResp{err: &sub.FetchError{Msg: "server error", StatusCode: 500}}
	resps = append(resps, failPairs(rest)...)
	_, _, err, _ = runFetchDiag(t, resps, "")
	want := "订阅服务器拒绝了请求(HTTP 403 / 500 / 502,换了 7 种客户端标识都不行),请联系机场确认是否限制第三方客户端"
	if err == nil || err.Error() != want {
		t.Fatalf("err=%v\nwant=%s", err, want)
	}
}

func TestFetchAndParseRejectionStatuses(t *testing.T) {
	// 首次 429 立即停并限流（不重试）。
	_, _, err, seen := runFetchDiag(t, []diagResp{{err: &sub.FetchError{Msg: "rate", StatusCode: 429}}}, "")
	if err == nil || err.Error() != "订阅服务器限流了(HTTP 429,请求太频繁),过一会儿再刷新" || len(seen) != 1 {
		t.Fatalf("err=%v seen=%d", err, len(seen))
	}

	// 403 重试一次后 429 停止,只保留非 429 状态码,但 tried 仍计入 429 的 UA。
	resps := []diagResp{
		{err: &sub.FetchError{Msg: "forbid", StatusCode: 403}},
		{err: &sub.FetchError{Msg: "forbid", StatusCode: 403}},
		{err: &sub.FetchError{Msg: "rate", StatusCode: 429}},
	}
	_, _, err, seen = runFetchDiag(t, resps, "")
	want := "订阅链接被机场拒绝(HTTP 403,换了 2 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制"
	if err == nil || err.Error() != want || len(seen) != 3 {
		t.Fatalf("err=%v seen=%d", err, len(seen))
	}

	// 全部机场拒绝状态码:去重升序,使用实际尝试次数。
	codes := []int{401, 403, 403, 410, 404, 401, 403, 410}
	var base []diagResp
	for _, c := range codes {
		base = append(base, diagResp{err: &sub.FetchError{Msg: "reject", StatusCode: c}})
	}
	_, _, err, seen = runFetchDiag(t, failPairs(base), "")
	want = "订阅链接被机场拒绝(HTTP 401 / 403 / 404 / 410,换了 8 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制"
	if err == nil || err.Error() != want || len(seen) != 16 {
		t.Fatalf("err=%v seen=%d\nwant=%s", err, len(seen), want)
	}

	// 全部 5xx。
	codes = []int{500, 502, 503, 500, 504, 502, 500, 503}
	base = nil
	for _, c := range codes {
		base = append(base, diagResp{err: &sub.FetchError{Msg: "5xx", StatusCode: c}})
	}
	_, _, err, seen = runFetchDiag(t, failPairs(base), "")
	want = "订阅服务器出错(HTTP 500 / 502 / 503 / 504),稍后再试;一直这样请联系机场"
	if err == nil || err.Error() != want || len(seen) != 16 {
		t.Fatalf("err=%v seen=%d\nwant=%s", err, len(seen), want)
	}

	// 用户指定 UA 时同一 UA 尝试两次,tried=1。
	_, _, err, seen = runFetchDiag(t, failPairs([]diagResp{{err: &sub.FetchError{Msg: "reject", StatusCode: 403}}}), "my-ua")
	want = "订阅链接被机场拒绝(HTTP 403,换了 1 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制"
	if err == nil || err.Error() != want || len(seen) != 2 {
		t.Fatalf("err=%v seen=%d", err, len(seen))
	}
}

func TestFetchAndParseLegacyHTTPErrorStatusText(t *testing.T) {
	resps := fillDiag(len(sub.SubscriptionUserAgents)*2, diagResp{err: errors.New("HTTP 403")})
	_, _, err, seen := runFetchDiag(t, resps, "")
	want := "订阅链接被机场拒绝(HTTP 403,换了 8 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制"
	if err == nil || err.Error() != want || len(seen) != len(sub.SubscriptionUserAgents)*2 {
		t.Fatalf("err=%v seen=%d", err, len(seen))
	}
}
