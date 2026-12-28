package subs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 本机内核 mixed 入站固定端口;与 update 包、526 面板一致。
var localPanelProxyAddr = "127.0.0.1:7891"

// 测试接缝:默认拨一下 7891 看是否在监听。
var localPanelProxyDial = func(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func localPanelProxyURL() *url.URL {
	if !localPanelProxyDial(localPanelProxyAddr) {
		return nil
	}
	u, _ := url.Parse("http://" + localPanelProxyAddr)
	return u
}

func isTransportFetchError(err error) bool {
	var fe *sub.FetchError
	return errors.As(err, &fe) && fe.StatusCode == 0
}

func curlConfigQuote(v string) string {
	v = strings.ReplaceAll(v, "\\", "\\\\")
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return `"` + v + `"`
}

// fetchWithCurl 是 526 configapi.curlFetch 的最小等价实现:Go HTTP 走不通时用系统 curl
// 再试一次。URL(含订阅 token)只写进 stdin 的 curl --config 配置,不出现在进程参数或日志里。
func fetchWithCurl(ctx context.Context, rawURL, userAgent string, proxyURL *url.URL) (*sub.Fetched, error) {
	bin, err := exec.LookPath("curl")
	if err != nil {
		return nil, errors.New("curl binary not found")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("订阅地址必须是 http:// 或 https:// 开头的有效地址")
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = sub.DefaultUserAgent
	}
	hdrs, err := os.CreateTemp("", "openbox-curl-h-*")
	if err != nil {
		return nil, err
	}
	hdrPath := hdrs.Name()
	_ = hdrs.Close()
	defer os.Remove(hdrPath)
	body, err := os.CreateTemp("", "openbox-curl-b-*")
	if err != nil {
		os.Remove(hdrPath)
		return nil, err
	}
	bodyPath := body.Name()
	_ = body.Close()
	defer os.Remove(bodyPath)

	var cfg strings.Builder
	cfg.WriteString("url = " + curlConfigQuote(u.String()) + "\n")
	cfg.WriteString("user-agent = " + curlConfigQuote(userAgent) + "\n")
	cfg.WriteString("location\nmax-redirs = 3\ninsecure\nsilent\nshow-error\nfail\n")
	cfg.WriteString("connect-timeout = 5\nmax-time = 15\n")
	cfg.WriteString("dump-header = " + curlConfigQuote(hdrPath) + "\n")
	cfg.WriteString("output = " + curlConfigQuote(bodyPath) + "\n")
	if proxyURL != nil {
		cfg.WriteString("proxy = " + curlConfigQuote(proxyURL.String()) + "\n")
		cfg.WriteString("noproxy = " + curlConfigQuote("localhost,127.0.0.1,::1") + "\n")
	} else {
		cfg.WriteString("noproxy = \"*\"\n")
	}
	args := []string{"--config", "-", "--write-out", "%{http_code}"}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = strings.NewReader(cfg.String())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	code := 0
	if n := len(out); n >= 3 {
		if c, e := strconv.Atoi(out[n-3:]); e == nil {
			code = c
		}
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			rc := ee.ExitCode()
			if code >= 400 && code <= 599 {
				return nil, &sub.FetchError{Msg: describeHTTPStatusLocal(code), StatusCode: code}
			}
			return nil, &sub.FetchError{Msg: curlExitText(rc, u)}
		}
		return nil, runErr
	}
	if code < 200 || code > 299 {
		if code == 0 {
			code = 200
		}
		return nil, &sub.FetchError{Msg: describeHTTPStatusLocal(code), StatusCode: code}
	}
	f, err := os.Open(bodyPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, sub.MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > sub.MaxBodyBytes {
		return nil, fmt.Errorf("订阅内容超过 %d MiB", sub.MaxBodyBytes>>20)
	}
	var usage *sub.Usage
	if hb, e := os.ReadFile(hdrPath); e == nil {
		usage = parseLastUserinfo(string(hb))
	}
	return &sub.Fetched{Body: data, Usage: usage}, nil
}

func parseLastUserinfo(raw string) *sub.Usage {
	blocks := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n\n")
	var val string
	for _, b := range blocks {
		for _, line := range strings.Split(b, "\n") {
			if i := strings.IndexByte(line, ':'); i > 0 && strings.EqualFold(strings.TrimSpace(line[:i]), "subscription-userinfo") {
				val = strings.TrimSpace(line[i+1:])
			}
		}
	}
	if val == "" {
		return nil
	}
	return sub.ParseUserinfo(val)
}

func describeHTTPStatusLocal(code int) string { return sub.DescribeHTTPStatus(code) }

func curlExitText(rc int, u *url.URL) string {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	switch rc {
	case 6:
		return "curl: (6) Could not resolve host: " + host
	case 7:
		return "curl: (7) Failed to connect to " + host + " port " + port + " after 0 ms: Error"
	case 28:
		return "curl: (28) Operation timed out after 15002 milliseconds with 0 bytes received"
	case 56:
		return "curl: (56) Recv failure: Connection reset by peer"
	case 35:
		return "curl: (35) TLS connect error"
	default:
		return fmt.Sprintf("curl: (%d) request failed", rc)
	}
}
