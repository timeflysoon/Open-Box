// Package routetest 实现 POST /api/openbox/route-test 的「真实访问」部分(响应里的 exit):
// 让一次真实的访问经内核的面板入站走一遍路由,再从内核的连接列表里认出这条连接,告诉用户它命中了哪条规则、
// 实际走了哪条线路(站点集 → 组 → 节点)、连到了哪个 IP。
// 自己的设计,依据前端 api/openbox.ts 的 OpenboxRouteTest / OpenboxProbeMethod 类型和注释、RouteComparison.vue 的用法,
// 以及 sing-box 官方 Clash API 的 GET /connections,没有参照上游。
//
// dns(按已部署配置里的 DNS 规则预测这个域名会问哪台服务器)见 dns.go;请求带 sourceIp 时按这台终端预测,
// 并在响应里带 context(解析和访问仍由面板发起,sourceVerified 恒为 false)。
// (resolve 做了:见 resolve.go 和 dns.go 的 annotateResolve;exit6 做了:见 exit6.go;connectTo / noDomain 也做了)
//
// GET / HEAD / TLS 的做法与 sitelatency 相同(复用它的 DialTunnel):先向面板入站发 HTTP CONNECT 建隧道,连接开着的时候读一次
// /connections,按「来源 127.0.0.1:本地端口」找到自己那条。HTTP CONNECT 不能用来判断「内核连上目标没有」(见 tcp.go),
// 所以 TCP 方式改走 SOCKS5。探测前先让内核丢掉 DNS 缓存(只是让缓存失效,不改配置),
// 这样看到的是此刻线路真的问出来的结果;清不掉也照常测。
package routetest

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/sitelatency"
)

const (
	// DefaultTimeout 是整次探测(建隧道 + 请求或握手)的超时。
	DefaultTimeout = 8 * time.Second

	maxTargetLen = 253
	maxBodyRead  = 64 << 10 // GET 读到 64 KiB 就够了,不用把整页拉完
)

// 前端 OpenboxProbeMethod 的四个取值。
const (
	MethodGET  = "GET"
	MethodHEAD = "HEAD"
	MethodTCP  = "TCP"
	MethodTLS  = "TLS"
)

// InputError 是请求的内容有问题(400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Input 是请求体。Port 为 0 表示没指定;Method 为空按 GET。
// SourceIP 可选:给了就按这台终端预测 DNS 判定(见 dnsdecide.Source),解析和访问仍由面板自己发起。
type Input struct {
	Target   string `json:"target"`
	Port     int    `json:"port"`
	Method   string `json:"method"`
	SourceIP string `json:"sourceIp,omitempty"`
}

// UnmarshalJSON 对齐 511/462 的端口口径：port 可能是数字或数字字符串，
// 不是 1–65535 的整数就当没给（随后按目标/方式回落 80 或 443），而不是让整个请求体解码失败。
func (in *Input) UnmarshalJSON(data []byte) error {
	var raw struct {
		Target   string `json:"target"`
		Port     any    `json:"port"`
		Method   string `json:"method"`
		SourceIP string `json:"sourceIp"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*in = InputFromFields(raw.Target, raw.Port, raw.Method, raw.SourceIP)
	return nil
}

// InputFromFields 把原始字段(port 可能是数字/数字字符串/其它)按统一端口口径组装成 Input。
func InputFromFields(target string, port any, method, sourceIP string) Input {
	in := Input{Target: target, Method: method, SourceIP: sourceIP}
	switch v := port.(type) {
	case float64:
		if v == float64(int64(v)) && v >= 1 && v <= 65535 {
			in.Port = int(v)
		}
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && n == float64(int64(n)) && n >= 1 && n <= 65535 {
			in.Port = int(n)
		}
	}
	return in
}

// Context 对应前端 OpenboxRouteTest.context:DNS 判定是按这台终端预测的,解析和访问不是它自己发的。
type Context struct {
	SourceIP       string `json:"sourceIp"`
	PredictedFor   string `json:"predictedFor"`   // 恒为 "terminal"
	ProbeOrigin    string `json:"probeOrigin"`    // 恒为 "panel"
	SourceVerified bool   `json:"sourceVerified"` // 恒为 false:终端的实际路径要在终端上观测
}

// Exit 对应前端 OpenboxRouteTest.exit(只列这一部分实现了的字段)。
//
// 字段口径与上游 v0.1.511 一致(2026-12-11 在两台真机上逐字段核过):
//   - url / ok / method / ms 每次都有(ms 失败时也有);
//   - 认到线路时(连接表或内核的最近拨号记录)chains / rule / rulePayload / destinationIP / viaProxy / owner
//     一起给出,rulePayload 与 destinationIP 即使是空串也写出来;
//   - 没认到线路时这些都不写,只给 notSeen 与 debug(连接表此刻的条数和末尾几条,见 ExitDebug)。
type Exit struct {
	URL              string            `json:"url"`
	OK               bool              `json:"ok"`
	Status           *int              `json:"status,omitempty"`
	MS               *int              `json:"ms"`
	Error            string            `json:"error,omitempty"`
	Chains           []string          `json:"chains,omitempty"`
	Rule             string            `json:"rule,omitempty"`
	RulePayload      string            `json:"rulePayload,omitempty"`
	DestinationIP    string            `json:"destinationIP,omitempty"`
	ConnectTo        string            `json:"connectTo,omitempty"` // 像终端一样按解析出的第一个真实 IPv4 去连时,这个 IP;目标是 IP / 没有可用答案时没有
	ViaProxy         *bool             `json:"viaProxy,omitempty"`
	NoDomain         bool              `json:"noDomain,omitempty"` // 命中的是只管没有域名的连接的 IP 规则,见 noDomainRule
	Method           string            `json:"method"`
	Challenge        string            `json:"challenge,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"` // 响应头里能说明「谁应答的」那几个(上游只给 server / cf-ray)
	Owner            *Owner            `json:"owner,omitempty"`   // 命中规则的归属,见 owner.go
	NotSeen          bool              `json:"notSeen,omitempty"`
	ConnectionsError string            `json:"connectionsError,omitempty"`
	// Debug:没认到线路时给出「此刻连接表里有几条、末尾几条是谁」,和上游 v0.1.511 同一口径
	// (v0.1.462 的 api/route-test.mjs:`exit.debug = { connections: found.total, sample: found.sample }`)。
	Debug *ExitDebug `json:"debug,omitempty"`

	// seen 记这次探测有没有认到线路;只影响 JSON 的形状(见 MarshalJSON),不往外发。
	seen bool
}

// ExitDebug 是 notSeen 时附带的连接表快照:connections 是连接表此刻的条数,
// sample 是末尾最多 5 条的「域名|目标 IP」(上游 v0.1.462 的写法,取 metadata.host / metadata.destinationIP)。
type ExitDebug struct {
	Connections int      `json:"connections"`
	Sample      []string `json:"sample"`
}

// debugOf 按上游的口径把连接快照压成 debug。
func debugOf(snap singbox.KernelSnapshot) *ExitDebug {
	d := &ExitDebug{Connections: len(snap.Conns), Sample: []string{}}
	for i := max(0, len(snap.Conns)-5); i < len(snap.Conns); i++ {
		c := snap.Conns[i]
		d.Sample = append(d.Sample, c.Host+"|"+c.DestIP)
	}
	return d
}

// MarshalJSON 按上游的形状输出:认到线路时 rulePayload / destinationIP 空也写出来,
// ms 缺省时给 0(上游失败时也有 ms)。
func (e Exit) MarshalJSON() ([]byte, error) {
	type plain Exit
	b, err := json.Marshal(plain(e))
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if _, ok := m["ms"]; !ok || string(m["ms"]) == "null" {
		m["ms"] = json.RawMessage("0")
	}
	if e.seen {
		if _, ok := m["rulePayload"]; !ok {
			m["rulePayload"] = json.RawMessage(`""`)
		}
		if _, ok := m["destinationIP"]; !ok {
			m["destinationIP"] = json.RawMessage(`""`)
		}
	}
	return json.Marshal(m)
}

// Result 对应前端 OpenboxRouteTest。DNS 是 {skipped:true} 或 {error:"..."},见包注释。
type Result struct {
	Target  string   `json:"target"`
	DNS     any      `json:"dns"`               // {skipped:true} / {error} / *dnsdecide.Decision
	Context *Context `json:"context,omitempty"` // 请求里带了 sourceIp 且目标是域名时才有
	Resolve *Resolve `json:"resolve,omitempty"` // 目标是域名时才有
	Exit6   *Exit6   `json:"exit6,omitempty"`   // 有 AAAA 答案时才有,见 exit6.go
	Exit    Exit     `json:"exit"`
}

// MarshalJSON 让响应对象按 511 的口径按键名字典序输出(顶层与嵌套对象都一致)。
func (r Result) MarshalJSON() ([]byte, error) {
	type plain Result
	b, err := json.Marshal(plain(r))
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Service 做一次真实路由探测。
type Service struct {
	// Snapshot 读内核的连接快照;nil 或返回 error 时只是认不出线路(exit.connectionsError 说明原因)。
	Snapshot func(ctx context.Context) (singbox.KernelSnapshot, error)
	// FlushDNS 在探测前让内核丢掉 DNS 缓存;nil 或失败都只是不清,照常探测。
	FlushDNS func(ctx context.Context) error
	// ProxyAddr 是面板入站地址,空 = sitelatency.PanelProxyAddr。
	ProxyAddr string
	// DNS 预测响应里的 dns(按已部署配置里的 DNS 规则判断这个域名问哪台服务器);nil = 不预测,回「未接入」。
	DNS *DNSPredictor
	// DNSAddr 是内核的 DNS 入站地址,空 = system.DefaultKernelDNSAddr。
	DNSAddr string
	// NeighborMAC 查邻居表里某台终端的 MAC(请求带 sourceIp 时用);nil 或查不到 = 不带 MAC,source_mac_address 记成前提。
	NeighborMAC func(ctx context.Context, ip string) string
	// IPv6 返回档案是否开了 IPv6(开了才再查一次 AAAA);nil 当作没开。
	IPv6 func(ctx context.Context) bool
	// Kernel 返回当前路由器内核(sing-box / mihomo),用来认「内核自己的 fake-ip 池」;nil 或读不出来按 sing-box。
	Kernel func() (string, error)
	// Builtin 返回内置直连 / 拒绝在配置里的名字(内核链路里的 DIRECT / REJECT 要换成它们再给界面看,
	// 上游就是这么显示的);nil = 原样显示内核对这两个出站的叫法。
	Builtin func(ctx context.Context) (direct, block string)
	// UnlockMeta 返回 config.meta.json 的解锁派生元数据;nil = 不做 __uf: 显示清理。
	UnlockMeta func(ctx context.Context) map[string]any
	// RecentRoutes 读内核记的最近拨号记录(Open-Box mihomo 补丁的 /openbox/recent-routes);
	// 连接表里查不到这次探测时用补规则与线路(见 routehistory.go);nil = 不做补充。
	RecentRoutes func(ctx context.Context) ([]singbox.RecentRoute, error)
	// FakeIPRange 返回档案里的 dns.fakeIpRange(空 = 用该内核的默认段);nil 当作空。
	FakeIPRange func(ctx context.Context) string
	// Timeout 是整次探测的超时,0 = DefaultTimeout。
	Timeout time.Duration
	// TLSConfig 给 GET / HEAD / TLS 用,nil = 系统默认(只有测试会设)。
	TLSConfig *tls.Config
}

// ownFakePool 取当前内核自己的 fake-ip 池(见 resolve.go 的 ownFakePool)。
func (s *Service) ownFakePool() []netip.Prefix {
	kernel, rangeV4 := "", ""
	if s.Kernel != nil {
		if k, err := s.Kernel(); err == nil {
			kernel = k
		}
	}
	if s.FakeIPRange != nil {
		rangeV4 = s.FakeIPRange(context.Background())
	}
	return ownFakePool(kernel, rangeV4)
}

// viewConfig 取整理连接要用的内核上下文(见 ViewConfig)。读不到内核按 sing-box 处理。
func (s *Service) viewConfig(ctx context.Context) ViewConfig {
	cfg := ViewConfig{}
	if s.Kernel != nil {
		if k, err := s.Kernel(); err == nil && k == "mihomo" {
			cfg.Mihomo = true
		}
	}
	if s.Builtin != nil {
		cfg.Direct, cfg.Block = s.Builtin(ctx)
	}
	if s.UnlockMeta != nil {
		cfg.UnlockMeta = s.UnlockMeta(ctx)
	}
	return cfg
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return DefaultTimeout
}

func (s *Service) proxyAddr() string {
	if s.ProxyAddr != "" {
		return s.ProxyAddr
	}
	return sitelatency.PanelProxyAddr
}

// Parse 校验并补默认值:目标只认字母、数字和 . _ : -(与前端 isValidPenetrationTarget 一致,不能以 - 开头),
// 端口 0 或 1–65535,方式是 GET / HEAD / TCP / TLS(空按 GET,大小写不分)。
func Parse(in Input) (Input, error) {
	in.Target = strings.TrimSpace(in.Target)
	if in.Target == "" || !validTarget(in.Target) {
		return in, &InputError{Msg: "target must be a domain or IP"}
	}
	switch m := strings.ToUpper(strings.TrimSpace(in.Method)); m {
	case "":
		in.Method = MethodGET
	case MethodGET, MethodHEAD, MethodTCP, MethodTLS:
		in.Method = m
	default:
		return in, &InputError{Msg: "method must be GET, HEAD, TCP or TLS"}
	}
	if in.Port < 1 || in.Port > 65535 {
		in.Port = 0
	}
	// 端口没给就按方式定:TCP / GET / HEAD 对 IP 目标用 80(和浏览器直连一个 IP 一样),
	// 其余 443。TLS 一律 443 —— 上游 v0.1.511 就是这个口径(v0.1.462 对 IP 目标给 80,
	// 真机上 `tls://1.1.1.1:80` 必然失败,511 改掉了)。
	if in.Port == 0 {
		if in.Method != MethodTLS && isIP(in.Target) {
			in.Port = 80
		} else {
			in.Port = 443
		}
	}
	// 来源只用来预测 DNS 判定:不是合法 IP 就当没给(与上游一致,不报错)
	in.SourceIP = strings.TrimSpace(in.SourceIP)
	if in.SourceIP != "" {
		if ip, err := netip.ParseAddr(in.SourceIP); err == nil {
			in.SourceIP = ip.Unmap().String()
		} else {
			in.SourceIP = ""
		}
	}
	return in, nil
}

func validTarget(v string) bool {
	if v == "" || v[0] == '-' {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

func isIP(target string) bool {
	_, err := netip.ParseAddr(target)
	return err == nil
}

// ProbeURL 是这次探测的地址。前端把它显示成「方式 + 地址」,所以写法要和探测方式一致(上游同一口径):
//
//	tcp://host:443    TCP 方式:主机 + 端口
//	tls://host:443    TLS 方式
//	https://host/     GET / HEAD:端口 80 用 http,443 不写端口,其它写 `https://host:端口/`
func ProbeURL(target string, port int, method string) string {
	if port == 0 { // 还没走 Parse 就直接问(测试、老调用):按同一套默认值补齐
		if method != MethodTLS && isIP(target) {
			port = 80
		} else {
			port = 443
		}
	}
	switch method {
	case MethodTCP, MethodTLS:
		return strings.ToLower(method) + "://" + net.JoinHostPort(target, strconv.Itoa(port))
	}
	scheme, host := "https", target
	if isIP(target) && strings.Contains(target, ":") {
		host = "[" + target + "]" // IPv6 字面量
	}
	if port == 80 {
		scheme = "http"
	}
	if (scheme == "http" && port == 80) || (scheme == "https" && port == 443) {
		return scheme + "://" + host + "/"
	}
	return scheme + "://" + host + ":" + strconv.Itoa(port) + "/"
}

// Run 做一次探测。请求内容有问题返回 *InputError;探测本身失败(不通、超时)不算错,写在 exit.error 里。
func (s *Service) Run(ctx context.Context, in Input) (*Result, error) {
	in, err := Parse(in)
	if err != nil {
		return nil, err
	}
	res := &Result{Target: in.Target, DNS: s.predictDNS(ctx, in)}
	res.Exit = Exit{URL: ProbeURL(in.Target, in.Port, in.Method), Method: in.Method}
	// 请求指定了终端来源:上面的 DNS 判定是按该终端预测的;解析和访问仍是面板自己发起、没有该终端的来源
	if in.SourceIP != "" && !isIP(in.Target) {
		res.Context = &Context{SourceIP: in.SourceIP, PredictedFor: "terminal", ProbeOrigin: "panel", SourceVerified: false}
	}

	if s.FlushDNS != nil {
		fctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.FlushDNS(fctx)
		cancel()
	}

	// 目标是域名时,先经内核的 DNS 入站真问一次(AAAA 只在档案开了 IPv6 时才问)
	if !isIP(in.Target) {
		ipv6 := s.IPv6 != nil && s.IPv6(ctx)
		res.Resolve = s.resolve(ctx, in.Target, ipv6)
		annotateResolve(res.Resolve, res.DNS)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}

	pctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	viewCfg := s.viewConfig(ctx)
	// 像终端那样:DNS 给了 IPv4 答案就按第一个去连(Host / SNI / 证书校验仍用域名);拿到的是内核发的
	// 占位地址(FakeIP)也一样连——终端拿到的就是它,连接进内核后按它找回域名(上游路由测试同一做法)。
	// 只有查不到答案时才让内核按域名去连
	connectTo := ""
	if ad, ok := firstV4(res.Resolve); ok {
		connectTo = ad.String()
	}
	res.Exit.ConnectTo = connectTo
	probeStart := time.Now()
	var probed *probed
	switch in.Method {
	case MethodTLS:
		probed = s.probeTLS(pctx, in, connectTo)
	case MethodTCP:
		probed = s.probeTCP(pctx, in, connectTo)
	default:
		probed = s.probeHTTP(pctx, in, connectTo)
	}
	defer probed.close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	res.Exit.OK, res.Exit.Status, res.Exit.MS, res.Exit.Challenge = probed.ok, probed.status, probed.ms, probed.challenge
	res.Exit.Headers = probed.headers
	if probed.err != nil {
		res.Exit.Error = errText(probed.err)
	}
	if res.Exit.MS == nil {
		res.Exit.MS = millis(time.Since(probeStart)) // 上游失败时也带 ms
	}
	// 线路证据失败时也要填:失败前采到的那条连接说明「命中了哪条规则、准备走哪条线」,
	// 恰恰是排障最需要的东西。以前这里只在成功分支里填,失败一律「无法判定」。
	conn, direct := probed.stopWatch()
	s.fillRoute(ctx, &res.Exit, probed.portValue(), conn, direct)
	// 内核自己记的最近拨号记录(只有 Open-Box 的 mihomo 补丁有;sing-box 与 v0.1.462 在这个位置都是 notSeen):
	// 连接表里没认到时用它补规则与线路(拒绝的目标、查不出来的域名都属于这种,见 routehistory.go);
	// TCP 方式下「内核为什么没连上」也以它记的 dialError 为准(上游 v0.1.511 就是这么给的)。
	if viewCfg.Mihomo {
		if rec, ok := s.recentRoute(ctx, in, probed.portValue(), probeStart, in.Method == MethodTCP); ok {
			if res.Exit.NotSeen && fillFromRecent(&res.Exit, rec, viewCfg) {
				res.Exit.NotSeen = false
			}
			// TCP 方式:内核把这次拨号跑完了,以它的记录为准(上游 v0.1.511 就是这么给结论和错误原文的)。
			// 记录还在 dialing(内核没在预算内结束)时不改,照探测自己的结论给。
			if in.Method == MethodTCP {
				switch rec.DialState {
				case "established":
					res.Exit.OK, res.Exit.Status, res.Exit.Error = true, nil, ""
				case "failed", "rejected":
					res.Exit.OK, res.Exit.Status = false, nil
					if rec.DialError != "" {
						res.Exit.Error = rec.DialError
					} else {
						res.Exit.Error = "connection closed" // 被规则拒绝:内核不给原因,上游给的就是这句
					}
				}
			}
		}
	}
	// AAAA 再访问与上面主探测的成败无关:v4 不通时 v6 的结果恰恰是用户想看的
	res.Exit6 = s.probeExit6(ctx, in, res.Resolve)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return res, nil
}

func dnsPlaceholder(target string) map[string]any {
	if isIP(target) {
		return map[string]any{"skipped": true}
	}
	return map[string]any{"error": "DNS 判定暂未实现(这次只做了真实访问和线路)"}
}

type probed struct {
	ok        bool
	status    *int
	ms        *int
	challenge string
	headers   map[string]string // 响应头里能说明「谁应答的」那几个,见 pickHeaders
	port      string            // 连到面板入站的本地端口,认线路用
	err       error
	closers   []func()

	svc   *Service        // 用它的控制接口采样(可为 nil,服务本身不会)
	ctx   context.Context // 探测的上下文,采样跟着它退出
	mu    sync.Mutex
	watch *connWatch
}

// newProbed 建一个探测结果。svc / ctx 只给连接表采样用。
func (s *Service) newProbed(ctx context.Context) *probed {
	return &probed{svc: s, ctx: ctx}
}

// setPort 记下连面板入站用的本地端口,并在第一次拿到端口时开始采样连接表。
// 端口由各探测方式在隧道/套接字建立后立刻给出:HTTP 在 DialContext 里,TLS / TCP 在建连后。
func (p *probed) setPort(port string) {
	if port == "" {
		return
	}
	p.mu.Lock()
	p.port = port
	if p.watch == nil && p.svc != nil {
		p.watch = startConnWatch(p.ctx, p.svc.Snapshot, p.portValue)
	}
	p.mu.Unlock()
}

func (p *probed) portValue() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.port
}

// stopWatch 停掉采样并取回证据(没开始或没采到都返回 nil)。
func (p *probed) stopWatch() (*singbox.KernelConn, []string) {
	p.mu.Lock()
	w := p.watch
	p.watch = nil
	p.mu.Unlock()
	return w.Close()
}

func (p *probed) close() {
	for _, f := range p.closers {
		f()
	}
}

func millis(d time.Duration) *int {
	v := max(int((d+500*time.Microsecond)/time.Millisecond), 1)
	return &v
}

// probeHTTP 发一次 GET 或 HEAD。证书校验照常(校验失败就是失败);3xx 不跟随,拿到什么状态码报什么。
// connectTo 非空时,隧道连的是这个 IP(端口不变),请求的 Host、TLS 的 SNI 和证书校验仍然用域名,像终端拿到 DNS 答案后那样。
func (s *Service) probeHTTP(ctx context.Context, in Input, connectTo string) *probed {
	p := s.newProbed(ctx)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			c, port, err := sitelatency.DialTunnel(ctx, s.proxyAddr(), s.timeout(), withConnectTo(addr, connectTo))
			if err == nil {
				p.setPort(port)
			}
			return c, err
		},
		TLSClientConfig:     s.TLSConfig,
		TLSHandshakeTimeout: s.timeout(),
		DisableCompression:  true,
		DisableKeepAlives:   false, // 连接要在读连接表时还开着
	}
	p.closers = append(p.closers, tr.CloseIdleConnections)
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	method := http.MethodGet
	if in.Method == MethodHEAD {
		method = http.MethodHead
	}
	req, err := http.NewRequestWithContext(ctx, method, ProbeURL(in.Target, in.Port, in.Method), nil)
	if err != nil {
		p.err = err
		return p
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; OpenBox route-test)")
	start := time.Now()
	resp, err := client.Do(req)
	took := time.Since(start)
	if err != nil {
		p.err = err
		return p
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyRead)) // 读掉正文,连接才会留在空闲池里
	_ = resp.Body.Close()
	p.ok, p.ms = true, millis(took)
	st := resp.StatusCode
	p.status = &st
	p.headers = pickHeaders(resp.Header)
	// Cloudflare 的人机验证:请求本身是通的,403 / 503 不是线路问题。官方用响应头 cf-mitigated: challenge 标明。
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("cf-mitigated")), "challenge") {
		p.challenge = "cloudflare"
	}
	return p
}

// probeTLS 建隧道后做一次 TLS 握手,耗时是「建隧道 + 握手」。目标是 IP 时证书通常对不上,所以不校验证书
// (只测连通与握手);目标是域名时照常校验。
// connectTo 的含义同 probeHTTP:只换连接的地址,SNI 和证书校验仍用域名。
func (s *Service) probeTLS(ctx context.Context, in Input, connectTo string) *probed {
	p := s.newProbed(ctx)
	port := in.Port
	if port == 0 {
		port = 443
	}
	addr := withConnectTo(net.JoinHostPort(in.Target, strconv.Itoa(port)), connectTo)
	start := time.Now()
	c, lport, err := sitelatency.DialTunnel(ctx, s.proxyAddr(), s.timeout(), addr)
	if err != nil {
		p.err = err
		return p
	}
	p.setPort(lport)
	p.closers = append(p.closers, func() { _ = c.Close() })
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.TLSConfig != nil {
		cfg = s.TLSConfig.Clone()
	}
	if cfg.ServerName == "" {
		cfg.ServerName = in.Target // 目标是 IP 时 Go 比对证书里的 IP 项
	}
	if isIP(in.Target) && s.TLSConfig == nil {
		cfg.InsecureSkipVerify = true // 默认配置下 IP 目标的证书通常对不上;这里只测连通和握手
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	tc := tls.Client(c, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		p.err = err
		return p
	}
	_ = c.SetDeadline(time.Time{})
	p.ok, p.ms = true, millis(time.Since(start))
	return p
}

// fillRoute 填线路、规则、目标 IP。conn 是探测过程中采到的证据(可能为空),空才现读一次连接表。
// 认不出不算失败:成功路径记 notSeen,失败路径保持空(错误本身已经说明了问题)。
func (s *Service) fillRoute(ctx context.Context, ex *Exit, port string, conn *singbox.KernelConn, direct []string) {
	if s.Snapshot == nil || port == "" {
		return
	}
	if conn != nil {
		if v, ok := ViewOf(conn, direct, s.viewConfig(ctx)); ok {
			applyView(ex, v)
			return
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	snap, err := s.Snapshot(cctx)
	if err != nil {
		ex.ConnectionsError = err.Error()
		return
	}
	var found *singbox.KernelConn
	for i := range snap.Conns {
		c := &snap.Conns[i]
		if c.SourcePort == port && isLoopback(c.Source) {
			found = c // 同一端口只会有一条;万一重复取最后一条
		}
	}
	v, ok := ViewOf(found, snap.DirectTags, s.viewConfig(ctx))
	if !ok {
		// 上游 v0.1.462 的连接表会给 debug;v0.1.511 在 mihomo 下查不到时不给(真机 .5 对
		// 198.19.0.1 / 不存在域名都是 chains 有值、没有 debug),按 511 只留 notSeen。
		ex.NotSeen = true
		return
	}
	applyView(ex, v)
}

// applyView 把连接表里的一条连接落到响应上。
func applyView(ex *Exit, v ConnView) {
	ex.Chains, ex.Rule, ex.RulePayload, ex.DestinationIP = v.Chains, v.Rule, v.RulePayload, v.DestinationIP
	ex.NoDomain = v.NoDomain
	ex.ViaProxy = &v.ViaProxy
	ex.Owner = v.Owner
	ex.seen = true
}

// pickHeaders 只留能说明「谁应答的」那几个响应头。上游 v0.1.511 在 exit.headers 里只给 server 与 cf-ray
// (2026-12-11 真机核过:百度 / 谷歌 / 维基 / 阿里镜像 / Cloudflare 测速站,无一例外),多的不给。
func pickHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for _, k := range []string{"server", "cf-ray"} {
		if v := strings.TrimSpace(h.Get(k)); v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// withConnectTo 把 host:port 里的主机换成 ip(端口不变);ip 为空原样返回。
func withConnectTo(addr, ip string) string {
	if ip == "" {
		return addr
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return net.JoinHostPort(ip, port)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func isLoopback(ip string) bool {
	a := net.ParseIP(ip)
	return a != nil && a.IsLoopback()
}
