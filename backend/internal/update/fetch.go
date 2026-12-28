package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxSums 是 SHA256SUMS 的读取上限(几十行,64 KiB 足够)。
const maxSums = 64 << 10

// defaultDownloadClient 是下载用的客户端:**不设整体超时**(一个 100 MB 的包在慢线路上要几分钟),
// 只限制建连与等响应头的时间;卡住不动的连接靠 ctx 取消或用户点取消来收场。
func defaultDownloadClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
}

// downloadClientForURL:目标不是本机地址且内核 mixed 入站在监听时,走 127.0.0.1:7891。
// 上游面板的更新下载/检查也复用这个入口(用户当前规则决定直连还是代理),避免
// 路由器本机直连 GitHub/镜像被 FakeIP 或链路重置卡住。
func downloadClientForURL(rawURL string) *http.Client {
	u, err := url.Parse(rawURL)
	if err == nil {
		host := strings.ToLower(u.Hostname())
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			if proxy := localProxyURL(); proxy != "" {
				if pu, err := url.Parse(proxy); err == nil {
					tr := &http.Transport{
						Proxy:                 http.ProxyURL(pu),
						DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
						TLSHandshakeTimeout:   8 * time.Second,
						ResponseHeaderTimeout: 30 * time.Second,
					}
					return &http.Client{Transport: tr}
				}
			}
		}
	}
	return defaultDownloadClient()
}

// assetURL 把资产地址套上通道:直连用原地址,镜像则前面加前缀(M6 第八节)。
func assetURL(a Asset, via string) string {
	if via == "" || via == "api" || via == "direct" {
		return a.URL
	}
	return via + a.URL
}

// normalizeVia 把内部来源标记归一成下载用的前缀:空串 = 直连,其它 = 镜像前缀。
func normalizeVia(via string) string {
	switch via {
	case "", "api", "direct":
		return ""
	}
	if strings.HasPrefix(via, "http://") || strings.HasPrefix(via, "https://") {
		if !strings.HasSuffix(via, "/") {
			via += "/"
		}
	}
	return via
}

// downloadVias 给出这次升级要依次试的下载来源。上游脚本在直连被 TLS 重置/超时后
// 会自动换内置镜像;后端也照这个顺序走,不能因为探测最新版时只有某个镜像应答,
// 就死在这一个镜像上(镜像下大包可能只有几十 KB/s,而直连随时可能恢复)。
func downloadVias(channel, planVia, mirrorPrefix string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(v string) {
		v = normalizeVia(v)
		if seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	cfgMirror := ""
	if p := strings.TrimSpace(mirrorPrefix); p != "" {
		cfgMirror = p
	}
	switch channel {
	case "direct":
		add("")
	case "mirror":
		add(planVia)
		if cfgMirror != "" {
			add(cfgMirror)
		}
		for _, m := range builtinUpdateMirrors {
			add(m)
		}
	default: // auto
		add("")
		add(planVia)
		if cfgMirror != "" {
			add(cfgMirror)
		}
		for _, m := range builtinUpdateMirrors {
			add(m)
		}
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

type errTooSlow struct{}

func (errTooSlow) Error() string { return "下载速度持续低于 32KB/s,换下一个来源" }

// speedGuardReader 防止一个慢到不可用的镜像把整次升级拖成几十分钟。只在有其它
// 来源可换时使用;最后只剩一个来源时不套它,免得慢网络下把唯一能下的来源也掐掉。
type speedGuardReader struct {
	r       io.Reader
	started time.Time
	window  time.Duration
	min     int64
	bytes   int64
}

func (g *speedGuardReader) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	if n > 0 {
		g.bytes += int64(n)
	}
	if err == nil && time.Since(g.started) >= g.window {
		if g.bytes < g.min {
			return n, errTooSlow{}
		}
		g.started = time.Now()
		g.bytes = 0
	}
	return n, err
}

// open 发起一次 GET 并把响应体交给 fn。非 200 直接失败;Content-Length 未知时 total 为 0。
// 刚建连时被断流(TLS reset 等,常见于直连 GitHub)会原地重试两次,拿到 200 后开始读正文。
func open(ctx context.Context, client *http.Client, rawURL string, fn func(r io.Reader, total int64) error) error {
	if client == nil {
		client = downloadClientForURL(rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return errors.New("下载地址不对")
	}
	req.Header.Set("User-Agent", "openbox-backend")
	var resp *http.Response
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		if attempt < 3 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if err != nil {
		return errors.New("下载失败:连不上服务器")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败:服务器回了状态码 %d", resp.StatusCode)
	}
	return fn(resp.Body, resp.ContentLength)
}

// fetchSums 取 SHA256SUMS 的内容。它和安装包走同一个通道(镜像若恶意可以同时改两个,v1 接受这个限制)。
func fetchSums(ctx context.Context, client *http.Client, a Asset, via string) ([]byte, error) {
	var out []byte
	err := open(ctx, client, assetURL(a, via), func(r io.Reader, _ int64) error {
		b, err := io.ReadAll(io.LimitReader(r, maxSums+1))
		if err != nil {
			return errors.New("读取 SHA256SUMS 失败")
		}
		if len(b) > maxSums {
			return errors.New("SHA256SUMS 大得不像话,拒绝使用")
		}
		out = b
		return nil
	})
	return out, err
}
