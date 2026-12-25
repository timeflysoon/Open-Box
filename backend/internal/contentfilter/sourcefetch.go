package contentfilter

// 抓规则来源链接和规则里的脚本(`script-path`)用的取文本函数。
//
// 口径对齐上游 v0.1.411(维护者授权只读参考 catch-up-upstream 面板服务端;代码全部自写,没有粘贴源码;
// 上游抓规则来源和抓脚本是同一个函数,这里也是):
//   - 只收 https;v0.1.518 起放宽内网 / 局域网地址限制,不再按主机名或实际连接 IP 拦截私网,只保留协议 / URL 格式校验;
//   - 重定向自己跟,最多 3 次(第 4 个重定向响应报错),每一跳都重新校验 https;
//   - 10 秒超时;响应体最多 512 KiB(先看 Content-Length,再按实际读到的字节数,超了报错不截断);
//   - Content-Type 没有或为空放行,否则主类型要是 text/* 或 application/octet-stream、javascript、x-javascript、yaml、x-yaml。
//   - 默认客户端不走环境里的代理,直接连目标。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxSourceBytes 是一次抓取最多读多少字节(规则来源和脚本都是 512 KiB)。
	MaxSourceBytes = 512 * 1024
	// SourceTimeout 是一次抓取的总超时(含重定向)。
	SourceTimeout = 10 * time.Second
	// maxRedirects 是最多跟几次重定向。
	maxRedirects = 3
)

// SourceError 是抓取失败。Reason 是机器可读的原因码:
// source_url_invalid / source_url_not_https / source_redirect_without_location /
// source_redirect_invalid / source_redirect_not_https / source_too_many_redirects /
// source_fetch_failed[:状态码] / source_content_type_unsupported:<Content-Type> / source_too_large / source_fetch_timeout。
type SourceError struct {
	Reason string
	URL    string
	Cause  error
}

func (e *SourceError) Error() string {
	return fmt.Sprintf("source fetch failed: %s (%s)", e.Reason, e.URL)
}
func (e *SourceError) Unwrap() error { return e.Cause }

func srcErr(reason, u string) *SourceError { return &SourceError{Reason: reason, URL: u} }

// FetchOptions 是可选项,全部可以不填。
type FetchOptions struct {
	// Client 换掉默认的(带连接时校验的)客户端,测试用;重定向无论它怎么设置都由 FetchSource 自己跟。
	Client *http.Client
	// Timeout 是总超时,0 = SourceTimeout。
	Timeout time.Duration
}

// checkSourceURL 校验一个要抓的链接,返回解析后的 URL。
func checkSourceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, srcErr("source_url_invalid", raw)
	}
	if u.Scheme != "https" {
		return nil, srcErr("source_url_not_https", raw)
	}
	return u, nil
}

// directTransport 是不走环境代理的直连 Transport。
func directTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   SourceTimeout,
		ResponseHeaderTimeout: SourceTimeout,
		MaxIdleConns:          2,
		IdleConnTimeout:       30 * time.Second,
	}
}

func contentTypeOK(h string) bool {
	if strings.TrimSpace(h) == "" {
		return true
	}
	main, _, _ := strings.Cut(h, ";")
	main = strings.ToLower(strings.TrimSpace(main))
	if strings.HasPrefix(main, "text/") {
		return true
	}
	switch main {
	case "application/octet-stream", "application/javascript", "application/x-javascript", "application/yaml", "application/x-yaml":
		return true
	}
	return false
}

func isRedirect(code int) bool {
	switch code {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// FetchSource 抓一个 https 链接的文本。非法 UTF-8 字节换成 U+FFFD(脚本的 sha256 按换完之后的正文算)。
// 失败一律是 *SourceError(调用方自己取消 ctx 时返回 ctx 的错误)。
func FetchSource(ctx context.Context, raw string, o *FetchOptions) (string, error) {
	var opt FetchOptions
	if o != nil {
		opt = *o
	}
	u, err := checkSourceURL(raw)
	if err != nil {
		return "", err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = SourceTimeout
	}
	client := opt.Client
	if client == nil {
		tr := directTransport()
		defer tr.CloseIdleConnections()
		client = &http.Client{Transport: tr}
	}
	// 直接用 Transport 发请求:重定向、畸形的 Location 都由这里自己处理,每一跳都要校验
	rt := client.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}

	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fail := func(err error) error {
		var se *SourceError
		switch {
		case errors.As(err, &se):
			return se
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(tctx.Err(), context.DeadlineExceeded):
			return srcErr("source_fetch_timeout", raw)
		}
		e := srcErr("source_fetch_failed", raw)
		e.Cause = err
		return e
	}

	for i := 0; i <= maxRedirects; i++ {
		req, err := http.NewRequestWithContext(tctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return "", fail(err)
		}
		req.Header.Set("Accept", "text/plain, text/*;q=0.9, application/octet-stream;q=0.8")
		resp, err := rt.RoundTrip(req)
		if err != nil {
			return "", fail(err)
		}
		if isRedirect(resp.StatusCode) {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			if loc == "" {
				return "", srcErr("source_redirect_without_location", raw)
			}
			next, err := u.Parse(loc)
			if err != nil {
				return "", srcErr("source_redirect_invalid", loc)
			}
			if next.Scheme != "https" {
				return "", srcErr("source_redirect_not_https", next.String())
			}
			u = next
			continue
		}
		body, err := readSource(resp, raw)
		_ = resp.Body.Close()
		if err != nil {
			return "", fail(err)
		}
		return strings.ToValidUTF8(string(body), "\uFFFD"), nil
	}
	return "", srcErr("source_too_many_redirects", raw)
}

func readSource(resp *http.Response, raw string) ([]byte, error) {
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, srcErr("source_fetch_failed:"+strconv.Itoa(resp.StatusCode), raw)
	}
	ct := resp.Header.Get("Content-Type")
	if !contentTypeOK(ct) {
		return nil, srcErr("source_content_type_unsupported:"+ct, raw)
	}
	if resp.ContentLength > MaxSourceBytes {
		return nil, srcErr("source_too_large", raw)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxSourceBytes {
		return nil, srcErr("source_too_large", raw)
	}
	return b, nil
}
