package sub

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/socketmark"
)

const (
	// MaxBodyBytes 是订阅内容的大小上限(路由器内存小;正常订阅远小于这个值)。
	MaxBodyBytes = 5 << 20
	// DefaultUserAgent:多数机场按 UA 决定返回格式,v2rayN 会拿到分享链接 / base64。
	DefaultUserAgent = "v2rayN/7.0"
	// DefaultFetchTimeout 是单次拉取的总超时。
	DefaultFetchTimeout = 15 * time.Second
)

// SubscriptionUserAgents 是自动拉订阅时依次尝试的 UA,顺序与上游 526
// configapi.SubscriptionUserAgentsFor 一致:Clash 类在前、sing-box 次之、Shadowrocket、Open-Box 最后。
var SubscriptionUserAgents = []string{
	"clash.meta/1.19.20",
	"clash-verge/v2.4.5",
	"ClashMetaForAndroid/2.11.14",
	"mihomo/1.19.20",
	"clash-verge-rev/2.4.5",
	"sing-box/1.14.4",
	"Shadowrocket/2680",
	"Open-Box/1.0",
}

// FetchError 表示「订阅服务器那一头」的问题(连不上、超时、HTTP 非 2xx、内容过大),
// 与调用方自己传错地址区分开,接口层据此返回 502 而不是 400。
// StatusCode 仅在 HTTP 非 2xx 时填写,供多 UA 诊断聚合状态码使用。
type FetchError struct {
	Msg        string
	StatusCode int
}

func (e *FetchError) Error() string { return e.Msg }

func fetchErr(format string, a ...any) error { return &FetchError{Msg: fmt.Sprintf(format, a...)} }

// NewClient 返回拉订阅用的 HTTP 客户端:不校验 https 证书。
//
// 为什么必须这样:面板上「订阅链接」的提示写的是「支持内网 / 本机地址,不校验 https 证书」,
// 而路由器上常常没有完整的根证书包;按默认校验,每一份 https 订阅都会失败,报出来只有一句
// 「无法连接订阅服务器」,用户完全看不出是证书问题(实测:tls: failed to verify certificate)。
// 订阅地址本来就是用户自己填的私密链接,不校验证书与这里的信任模型一致。
func NewClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	// 订阅域名的 DNS 查询由面板进程自己发起:解析走带内核出站标记的直连上游,避免开了
	// tun 的路由器把这次查询再抓进内核、在 /connections 留下一条 UDP 记录(刷新订阅后
	// 右下角连接数每次多 1);TCP 连接仍交给普通 dialer,保持原来的直连/分流路径。
	tr.DialContext = socketmark.DialContext
	// 每次拉取都用新连接,不复用连接池:511 每次拉取也使用独立连接(不跨内核复用);
	// 实测 .5 刷新期间无 curl 子进程,由 openbox-panel 自己建立连接。
	// 切内核(sing-box -> mihomo)会销毁旧内核的 TUN,切换前留在池里的 keep-alive 连接随之中断,
	// 但 Go 的 Transport 仍会把后续请求复用到它上面,一直等到 15s 超时;设备上同时刻 curl 正常。
	tr.DisableKeepAlives = true
	// DisableKeepAlives 对 HTTP/2 多路复用连接不生效,连 ALPN 协商一起关掉,保证一请求一连接。
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &http.Client{
		Timeout:   DefaultFetchTimeout,
		Transport: tr,
		// 与上游 engine/subscription-fetch.mjs 一致:最多 3 次跳转。
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("重定向次数过多")
			}
			return nil
		},
	}
}

func clientUsesProxy(c *http.Client, req *http.Request) bool {
	if c == nil || req == nil {
		return false
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr == nil || tr.Proxy == nil {
		return false
	}
	u, err := tr.Proxy(req)
	return err == nil && u != nil
}

// Usage 是响应头 subscription-userinfo 里的用量;缺的字段为 nil(前端当 null)。
type Usage struct {
	Upload   *int64 `json:"upload"`
	Download *int64 `json:"download"`
	Total    *int64 `json:"total"`
	Expire   *int64 `json:"expire"`
	// At 是用量最近一次获取/更新的时刻(毫秒)。511 / 462 的订阅记录都带它,
	// 创建/刷新/重拉时写,旧记录缺省时由 subs.loadSubs 按 UpdatedAt 回填。
	At int64 `json:"at,omitempty"`
}

// Fetched 是一次拉取的结果。
type Fetched struct {
	Body  []byte
	Usage *Usage // 响应头没带用量时为 nil
}

// Fetch 拉取订阅地址。只接受 http / https;内容超过 MaxBodyBytes 报错而不是截断。
// 错误信息里不带完整 URL(里面常有 token)。
func Fetch(ctx context.Context, client *http.Client, rawURL, userAgent string) (*Fetched, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("订阅地址必须是 http:// 或 https:// 开头的有效地址")
	}
	if client == nil {
		client = NewClient()
	}
	if userAgent = strings.TrimSpace(userAgent); userAgent == "" {
		userAgent = DefaultUserAgent
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("订阅地址无效")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := client.Do(req)
	if err != nil {
		if clientUsesProxy(client, req) {
			return nil, fetchErr("failed to fetch subscription: %v", err)
		}
		if ctx.Err() != nil {
			return nil, fetchErr("拉取订阅已取消或超时(%s)", u.Hostname())
		}
		return nil, fetchErr("%s", curlFetchErrorText(u, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &FetchError{Msg: describeHTTPStatus(resp.StatusCode), StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, fetchErr("读取订阅内容失败(%s)", u.Hostname())
	}
	if len(body) > MaxBodyBytes {
		return nil, fetchErr("订阅内容超过 %d MiB", MaxBodyBytes>>20)
	}
	return &Fetched{Body: body, Usage: ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))}, nil
}

// DescribeHTTPStatus 导出给 curl 回退共用,文案与 Go HTTP 路径一致。
func DescribeHTTPStatus(code int) string { return describeHTTPStatus(code) }

// describeHTTPStatus 按上游 engine/subscription-fetch.mjs 的口径说明状态码。
func describeHTTPStatus(code int) string {
	switch {
	case code == 429:
		return "订阅服务器限流了(HTTP 429,请求太频繁),过一会儿再刷新"
	case code == 401 || code == 403 || code == 404 || code == 410:
		return fmt.Sprintf("订阅链接被机场拒绝(HTTP %d,换了 8 种客户端标识都一样):可能是访问策略、请求标识或订阅链接权限问题,不能据此判断节点失效。请检查订阅链接,或联系机场确认请求限制", code)
	case code >= 500:
		return fmt.Sprintf("订阅服务器出错(HTTP %d),稍后再试;一直这样请联系机场", code)
	default:
		return fmt.Sprintf("订阅服务器拒绝了请求(HTTP %d,换了 8 种客户端标识都不行),请联系机场确认是否限制第三方客户端", code)
	}
}

// curlFetchErrorText 对齐 511 实测的 curl 失败明细（同时保持 URL token 不出现在错误中）。
func curlFetchErrorText(u *url.URL, err error) string {
	host, port := u.Hostname(), u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "failed to resolve host " + strconv.Quote(dnsErr.Name) + ": " + dnsErr.Error()
	}
	switch describeConnErr(err) {
	case "对方拒绝连接,端口没开或地址写错了":
		return "curl: (7) Failed to connect to " + host + " port " + port + " after 0 ms: Error"
	case "连接超时,对方没响应":
		return "curl: (28) Connection timed out after 10002 milliseconds"
	case "域名解析失败,这台路由器解析不了这个地址":
		return "curl: (6) Could not resolve host: " + host
	case "连接被对方重置", "连接被中断":
		return "curl: (56) Recv failure: Connection reset by peer"
	default:
		return "curl: (7) Failed to connect to " + host + " port " + port + " after 0 ms: Error"
	}
}

// describeConnErr 把连接错误归成一句中文原因,让人分得清是域名解析、证书、被拒绝还是不通。
// 不带网址(里面常有 token),也不带底层错误原文(原文里有解析到的 IP)。
//
// 判据首选 errors.As 解到 *os.SyscallError / *net.DNSError,不靠匹配错误文本:
// 实测 Windows 上错误是「connectex: No connection could be made because the target
// machine actively refused it」,与 Linux 的「connection refused」完全不同,而且
// `errors.Is(err, syscall.ECONNREFUSED)` 在 Windows 上返回 false(Err 被包在
// *os.SyscallError 里)。所以这里先剥到 errno 再比,文本只作最后兜底。
func describeConnErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var (
		dnsErr *net.DNSError
		ua     x509.UnknownAuthorityError
		he     x509.HostnameError
		ci     x509.CertificateInvalidError
		rh     tls.RecordHeaderError
		ne     net.Error
	)
	// 剥到最内层的 errno:Windows 下它是 *os.SyscallError 里的 WSAECONNREFUSED。
	var sysErr *os.SyscallError
	if errors.As(err, &sysErr) {
		err = sysErr.Err
	}
	msg := err.Error()
	switch {
	case errors.As(err, &dnsErr) || errors.As(err, &ue) && strings.Contains(msg, "no such host"):
		return "域名解析失败,这台路由器解析不了这个地址"
	case errors.As(err, &ua) || errors.As(err, &he) || errors.As(err, &ci):
		return "证书校验失败"
	case errors.As(err, &rh):
		return "对方不是 https 服务,这个端口按明文回应"
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(msg, "actively refused"):
		return "对方拒绝连接,端口没开或地址写错了"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH):
		return "网络不可达,这台路由器出不去"
	case errors.Is(err, syscall.ECONNRESET):
		return "连接被对方重置"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "连接被中断"
	case errors.As(err, &ne) && ne.Timeout():
		return "连接超时,对方没响应"
	}
	return "连接失败"
}

// ParseUserinfo 解析 "upload=1; download=2; total=3; expire=1700000000"。
// 一个有效字段都没有返回 nil;expire 为 0 或空表示不限期,记为 nil。
func ParseUserinfo(h string) *Usage {
	if strings.TrimSpace(h) == "" {
		return nil
	}
	u := &Usage{}
	found := false
	for _, part := range strings.Split(h, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64) // 个别机场写成小数 / 科学计数
		if err != nil || n < 0 {
			continue
		}
		v := int64(n)
		switch strings.ToLower(strings.TrimSpace(kv[0])) {
		case "upload":
			u.Upload = &v
		case "download":
			u.Download = &v
		case "total":
			if v == 0 {
				continue
			}
			u.Total = &v
		case "expire":
			if v == 0 {
				continue
			}
			u.Expire = &v
		default:
			continue
		}
		found = true
	}
	if !found {
		return nil
	}
	return u
}
