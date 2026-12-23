// Package controllerproxy 把面板的请求转发给 sing-box 的控制接口(Clash API):
//   - /api/controller/<路径>     REST(代理、规则、连接、配置、延迟测试……),响应原样回传,流式响应边到边转;
//   - /api/controller-ws/<路径>  WebSocket(connections / logs / memory / traffic),握手和帧原样转发。
//
// 前端的 axios 把 baseURL 设成 /api/controller、WebSocket 连 /api/controller-ws/<名字>(api/index.ts),
// 所以这两个前缀就是前端对后端的全部约定;连不上内核时回 502(前端据此不弹一堆报错)。
// 自己的设计,用标准库的反向代理,没有参照上游,无新依赖。
//
// 安全:
//   - 这两个前缀在登录保护之内(和其它 /api/ 接口一样),代理本身不另做登录;
//   - 内核的 secret 只由后端从正式配置里读出来、加在发给内核的请求上,不会出现在发给浏览器的任何内容里;
//   - 浏览器带来的 Cookie / Authorization / 自己的 token 参数一律不转给内核;
//   - WebSocket 只接受同源(Origin 的主机和 Host 一致,没有 Origin 的非浏览器客户端放行),挡跨站劫持。
package controllerproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

const (
	// PrefixREST / PrefixWS 是前端用的两个前缀。
	PrefixREST = "/api/controller"
	PrefixWS   = "/api/controller-ws"
)

// Target 是内核控制接口的地址(host:port)和 secret。
type Target struct{ Addr, Secret string }

// Resolver 每次请求时取当前的控制接口(内核可能被重新部署成别的端口)。
type Resolver func() (Target, error)

// FileResolver 从正式配置文件里取,按文件的修改时间和大小缓存:没变就不重新解析(配置可能有几 MB,面板又轮询得很勤)。
func FileResolver(configFile string) Resolver {
	return fileResolver(configFile, singbox.ControllerFromFile)
}

// KernelResolver 按当前路由器内核选配置文件:sing-box 读 <ConfigDir>/config.json,mihomo 读
// <ConfigDir>/mihomo.yaml。两个内核的控制接口地址与密钥都在各自的配置文件里,而且控制接口的形状
// (REST + WebSocket 的路径)是一样的,所以转发层只需要换「从哪读」。
//
// 为什么需要:真机上 router-kernel = mihomo 时,只读 config.json 会让代理页、连接页、实时流量/日志
// 整片 502(2026-11-25 真机联调复现)。kernel 为空或读不出来时按 sing-box(与 system.ReadRouterKernel
// 的默认一致),让不知道内核的调用方行为不变。
func KernelResolver(configDir string, kernel func() (string, error)) Resolver {
	sbx := fileResolver(filepath.Join(configDir, "config.json"), singbox.ControllerFromFile)
	mih := fileResolver(filepath.Join(configDir, "mihomo.yaml"), mihomo.ControllerFromFile)
	return func() (Target, error) {
		if kernel != nil {
			if k, err := kernel(); err == nil && k == system.KernelMihomo {
				return mih()
			}
		}
		return sbx()
	}
}

// fileResolver 是两种配置共用的缓存读取:parse 把文件解析成地址与密钥。
func fileResolver(configFile string, parse func(string) (string, string, error)) Resolver {
	var mu sync.Mutex
	var cached Target
	var cachedErr error
	var mod time.Time
	var size int64 = -1
	return func() (Target, error) {
		mu.Lock()
		defer mu.Unlock()
		st, err := os.Stat(configFile)
		if err != nil {
			return Target{}, errors.New("读不到当前配置(内核还没部署过?)")
		}
		if st.ModTime().Equal(mod) && st.Size() == size {
			return cached, cachedErr
		}
		addr, secret, err := parse(configFile)
		mod, size = st.ModTime(), st.Size()
		cached, cachedErr = Target{Addr: addr, Secret: secret}, err
		return cached, cachedErr
	}
}

// SelectionHook 在用户通过控制接口成功切换 selector(PUT /proxies/<组> 返回 2xx)之后调用。
// 后端用它把新的选择记进待生效选择区,再触发热更新 / 部署时原子提交。
type SelectionHook func(ctx context.Context, group, choice string)

// Handler 是转发处理器,按前缀分别取 REST() 和 WS()。
type Handler struct {
	resolve   Resolver
	transport *http.Transport
	onSelect  SelectionHook
}

// New 创建处理器。
func New(resolve Resolver) *Handler {
	tr := kernelhttp.NewTransport()
	tr.DialContext = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
	tr.ResponseHeaderTimeout = 120 * time.Second // 延迟测试等会等很久,和面板侧的超时对齐
	tr.DisableCompression = true                 // 不替浏览器改 Accept-Encoding,响应原样回传
	return &Handler{resolve: resolve, transport: tr}
}

// OnSelectorSwitch 设置 selector 切换成功后的回调,返回 h 方便链式调用。
func (h *Handler) OnSelectorSwitch(fn SelectionHook) *Handler {
	h.onSelect = fn
	return h
}

// REST 处理 /api/controller/…。
func (h *Handler) REST() http.Handler { return h.handler(PrefixREST, false) }

// WS 处理 /api/controller-ws/…。
func (h *Handler) WS() http.Handler { return h.handler(PrefixWS, true) }

func badGateway(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadGateway)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (h *Handler) handler(prefix string, ws bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ws && !sameOrigin(r) {
			http.Error(w, "不允许跨站连接", http.StatusForbidden)
			return
		}
		escaped := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
		if escaped == "" {
			escaped = "/"
		}
		if !strings.HasPrefix(escaped, "/") { // 比如 /api/controllerx
			http.NotFound(w, r)
			return
		}
		path, err := url.PathUnescape(escaped)
		if err != nil || hasDotDot(path) {
			http.Error(w, "路径不合法", http.StatusBadRequest)
			return
		}
		t, err := h.resolve()
		if err != nil {
			badGateway(w, "内核控制接口不可用:"+err.Error())
			return
		}
		var (
			selectionGroup, selectionChoice string
			selectionRecorder               *statusRecorder
		)
		if !ws && h.onSelect != nil && r.Method == http.MethodPut {
			if g, ok := selectorPath(escaped, path); ok {
				if choice := readSelectorChoice(r); choice != "" {
					selectionGroup, selectionChoice = g, choice
					selectionRecorder = &statusRecorder{ResponseWriter: w}
					w = selectionRecorder
				}
			}
		}
		p := &httputil.ReverseProxy{
			Transport:     h.transport,
			FlushInterval: -1, // 流式响应(日志、流量)边到边转
			Rewrite: func(pr *httputil.ProxyRequest) {
				out := pr.Out
				out.URL.Scheme, out.URL.Host, out.Host = "http", t.Addr, t.Addr
				out.URL.Path, out.URL.RawPath = path, escaped
				// 浏览器自己带的凭据不转给内核;内核的 secret 由这里加
				out.Header.Del("Cookie")
				out.Header.Del("Authorization")
				out.Header.Del("Referer")
				q := pr.In.URL.Query()
				if q.Has("token") {
					q.Del("token")
					out.URL.RawQuery = q.Encode()
				}
				if t.Secret != "" {
					out.Header.Set("Authorization", "Bearer "+t.Secret)
					if ws { // WebSocket 握手时内核也认 token 参数
						q.Set("token", t.Secret)
						out.URL.RawQuery = q.Encode()
					}
				}
				if ws {
					out.Header.Set("Origin", "http://"+t.Addr)
				}
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				if errors.Is(err, r.Context().Err()) && r.Context().Err() != nil {
					return // 浏览器自己走了
				}
				// 与上游 v0.1.509 一致:502 的 message 是底层错误原文。
				// 实测 .5 把调试头指到死端口时回 {"message":"Get \"http://127.0.0.1:1/version\": dial tcp ...: connect: connection refused"};
				// v0.1.462 的明文是 t.status(502).json({message:l.message}),同样是原始错误。
				badGateway(w, err.Error())
			},
		}
		p.ServeHTTP(w, r)
		if selectionRecorder != nil && selectionGroup != "" && selectionChoice != "" {
			if code := selectionRecorder.statusCode(); code >= 200 && code < 300 {
				h.onSelect(r.Context(), selectionGroup, selectionChoice)
			}
		}
	})
}

// selectorPath 判断请求是不是单个 selector 的 PUT(/proxies/<组>),不是 /proxies/<组>/delay 这类子路径。
func selectorPath(escaped, path string) (string, bool) {
	const prefix = "/proxies/"
	if !strings.HasPrefix(escaped, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(escaped, prefix)
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	group := strings.TrimPrefix(path, prefix)
	if group == "" || strings.Contains(group, "/") {
		return "", false
	}
	return group, true
}

// readSelectorChoice 读出并还原 PUT /proxies/<组> 的请求体,取出 {"name":"..."}。
// 读不出来 / 没有 name 时返回空串,仍由反向代理按原样转发并交给内核报错。
func readSelectorChoice(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return ""
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var body struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(data, &body) != nil {
		return ""
	}
	return strings.TrimSpace(body.Name)
}

// statusRecorder 记录反向代理回给浏览器的状态码(只在 selector 切换路径上用)。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) statusCode() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func hasDotDot(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// sameOrigin:浏览器发的 WebSocket 握手会带 Origin,只放行主机和 Host 一致的;没有 Origin 的(非浏览器客户端)放行。
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}
