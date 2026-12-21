// Package dnstest 实现 DNS 上游测试(/api/openbox/dns/upstream-test)的服务层。
//
// 对齐 462 明文 api/dns-upstream-test.mjs 与 511 实测行为:
//   - 写一份临时 sing-box 配置,让内核跑 `sing-box tools fetch -c <配置> <测速地址>`;
//     解析成功与否看 stderr 里的 `lookup <host>: ...`(与 462 describeFetchFailure 同一套文案),
//     ms 是整个临时内核进程的耗时;
//   - 直连侧 / 「上游 DNS」固定只用候选上游一条解析器,默认出站 direct;
//   - 代理侧先按「目标分流」判候选上游地址(带协议对应的 tcp/udp 与端口)走哪条线路:
//     拒绝 → 直接报错;命中直连(站点集当前选直连也算)→ 从路由器直连测并写 note;
//     走代理 → 按命中的线路导出节点出站和节点 DNS 解析器,候选上游 detour 到这条线路,
//     取测速地址本身走 direct 出站,测测速地址域名时仍问候选上游(即 462 的代理侧配置)。
//
// 请求校验/响应字段在 511 基础上含 DoT/DoH 与 bootstrap(462 只收 UDP/TCP IP,
// 511 实测接受 DoT/DoH 并按同样 tools fetch 流程返回 warning/ms)。
package dnstest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// InputError 表示请求本身不合法(接口回 400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// UnavailableError 表示现在测不了(接口回 503):没有 sing-box、核心不可用等。
type UnavailableError struct{ Msg string }

func (e *UnavailableError) Error() string { return e.Msg }

// ErrNoSingBox 是找不到 sing-box 可执行文件时的内部错误(接口层映射成 503)。
var ErrNoSingBox = errors.New("找不到 sing-box 可执行文件")

const (
	// WanToken 是「上游 DNS」记号(与前端、core 一致)。
	WanToken        = "wan"
	defaultPort     = 53
	defaultProxyNS  = "www.gstatic.com"
	defaultDirNS    = "connectivitycheck.platform.hicloud.com"
	wanFallbackCN   = "223.5.5.5" // 读不到系统上游 DNS 时,与 core 的 wanFallbackUpstream 一致
	wanFallbackIntl = "1.1.1.1"
	// DefaultDirectTestURL 与 462 engine/test-url.mjs 的 DEFAULT_DIRECT_TEST_URL 一致。
	DefaultDirectTestURL = "http://connectivitycheck.platform.hicloud.com/generate_204"
	// DEFAULT_TIMEOUT_MS(462):临时配置进程最多等 15 秒;内核自己 DNS 超时约 10 秒。
	defaultTimeoutMs = 15000
)

// Request 与前端 OpenboxDnsUpstreamTestPayload 一致。
type Request struct {
	Side      string          `json:"side"`
	Server    string          `json:"server"`
	Protocol  string          `json:"protocol"`
	Port      int             `json:"port"`
	Bootstrap json.RawMessage `json:"-"`
	portSet   bool
}

// UnmarshalJSON 记录 port 是否显式给出(511:缺省为 53,显式 0/越界是 400)。
func (r *Request) UnmarshalJSON(data []byte) error {
	var raw struct {
		Side      string          `json:"side"`
		Server    string          `json:"server"`
		Protocol  string          `json:"protocol"`
		Port      json.RawMessage `json:"port"`
		Bootstrap json.RawMessage `json:"bootstrap"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Side, r.Server, r.Protocol = raw.Side, raw.Server, raw.Protocol
	r.Bootstrap = raw.Bootstrap
	r.Port, r.portSet = 0, false
	if len(raw.Port) > 0 && string(raw.Port) != "null" {
		var n int
		if err := json.Unmarshal(raw.Port, &n); err != nil {
			return err
		}
		r.Port, r.portSet = n, true
	}
	return nil
}

// RequestFromMap 按 511 的口径从 map[string]interface{} 组装请求:字段类型不符按零值处理
// (port 非数字字符串按显式给出但非法,交给 Test 报「端口填 1~65535」),而不是让整个请求体解码失败。
func RequestFromMap(m map[string]any) Request {
	var r Request
	r.Side, _ = m["side"].(string)
	r.Server, _ = m["server"].(string)
	r.Protocol, _ = m["protocol"].(string)
	if v, ok := m["port"]; ok && v != nil {
		r.portSet = true
		switch x := v.(type) {
		case float64:
			if x == float64(int(x)) {
				r.Port = int(x)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				r.Port = n
			}
		}
	}
	if v, ok := m["bootstrap"]; ok && v != nil {
		if b, err := json.Marshal(v); err == nil {
			r.Bootstrap = b
		}
	}
	return r
}

// Result 与前端 OpenboxDnsUpstreamTestResult 一致。
type Result struct {
	OK       bool     `json:"ok"`
	Ms       int      `json:"ms"`
	Server   string   `json:"server"`
	Protocol string   `json:"protocol"`
	Port     int      `json:"port"`
	Via      string   `json:"via"`
	Chain    []string `json:"chain,omitempty"`
	Policy   string   `json:"policy,omitempty"`
	Wan      bool     `json:"wan,omitempty"`
	Note     string   `json:"note,omitempty"`
	Warning  string   `json:"warning,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// RouteResult 是目标分流对候选上游地址的推算结果(462 api/dns-upstream-route.mjs routeForUpstream)。
type RouteResult struct {
	Outbound  string
	Action    string
	Reject    bool
	OwnerKind string
	OwnerName string
	Chain     []string
	RuleIndex int // 命中的规则下标(0 起);没命中是 -1
	DirectTag string
	BlockTag  string
	Error     string // 推算失败(软错误):按直连兜底并写 note
}

// ProxySet 是某条分流出口对应的临时节点出站与节点 DNS 解析器(462 api/node-latency.mjs upstreamOutbounds)。
type ProxySet struct {
	Via        string
	Outbounds  []any
	DNSServers []any
}

// Tester 是 DNS 上游测试服务。
type Tester struct {
	// WAN 返回系统此刻的上游 DNS;为空或返回空都按「读不到」处理。
	WAN func() []string
	// Region 返回档案里的 DNS 地区("cn" / "intl");为空或别的值按 "cn"。
	Region func(ctx context.Context) string
	// Profile 读完整档案(取 directTestUrl / ipv6 / dns.direct 等);读不到用空档案。
	Profile func(ctx context.Context) (map[string]any, error)
	// RouteFor 按目标分流推算候选上游会走哪条线路(462 routeForUpstream)。nil = 不推算(按直连)。
	RouteFor func(ctx context.Context, server string, port int, network string) RouteResult
	// OutboundsFor 取分流出口对应的临时节点出站与节点 DNS 解析器(462 upstreamOutbounds);出错时回退直连并写 note。
	OutboundsFor func(ctx context.Context, upstream string) (ProxySet, error)
	// Exec 执行一次 `sing-box tools fetch -c <配置路径> <URL>`;nil 时按 Bin 真起进程(测试里换掉)。
	Exec func(ctx context.Context, cfgPath, url string) (code int, stderr string, err error)
	// Bin 是 sing-box 可执行文件路径;Dir 放临时配置(0700),空用系统临时目录。
	Bin      string
	Dir      string
	Platform string // 默认 runtime.GOOS;linux 时临时配置带 default_mark(462 probeRoute)
}

// defaultPortOf 返回协议默认端口。
func defaultPortOf(proto string) int {
	switch proto {
	case "tls":
		return 853
	case "https":
		return 443
	}
	return defaultPort
}

// validDoTHost:DoT 地址可为 IP 或主机名(含单标签,如 localhost);每段只认字母数字和连字符。
func validDoTHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsUnspecified()
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

type bootInfo struct {
	server string
	proto  string
	port   int
}

// profileOf 取档案;读不到按空档案,不把测试失败。
func (t *Tester) profileOf(ctx context.Context) map[string]any {
	if t.Profile == nil {
		return map[string]any{}
	}
	p, err := t.Profile(ctx)
	if err != nil || p == nil {
		return map[string]any{}
	}
	return p
}

// probeURL 对应 462 probeUrl(profile.directTestUrl, DEFAULT_DIRECT_TEST_URL):
// 配置的测速地址必须带域名，否则退回默认那条(IP 地址不会发生 DNS 解析)。
func probeURL(profile map[string]any) (string, string) {
	urlOf := func(raw string) (string, string) {
		s := strings.TrimSpace(raw)
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return "", ""
		}
		return s, u.Hostname()
	}
	if raw, _ := profile["directTestUrl"].(string); raw != "" {
		if s, host := urlOf(raw); s != "" && net.ParseIP(host) == nil {
			return s, host
		}
	}
	s, host := urlOf(DefaultDirectTestURL)
	return s, host
}

// dnsStrategy 对应 462 engine/dns.mjs 的 dnsStrategy。
func dnsStrategy(profile map[string]any) string {
	if v, _ := profile["ipv6"].(bool); v {
		return "prefer_ipv4"
	}
	return "ipv4_only"
}

// directUpstreamEntry 对应 462 engine/dns.mjs 的 directUpstream + dnsServerEntry:
// 档案里的直连 DNS(默认 wan)化成一条 DNS 服务器对象,供代理侧临时配置解析节点/域名。
func directUpstreamEntry(profile map[string]any, wan []string, region string, tag string) map[string]any {
	raw, proto, port := "", "udp", defaultPort
	if dns, ok := profile["dns"].(map[string]any); ok {
		raw, _ = dns["direct"].(string)
		if p, ok := dns["directProtocol"].(string); ok && p != "" {
			proto = p
		}
		if n, ok := number(dns["directPort"]); ok && n >= 1 && n <= 65535 {
			port = n
		}
	}
	raw = strings.TrimSpace(raw)
	server := normalizeUpstream(raw)
	if server == "" || raw == WanToken {
		fb := wanFallbackCN
		if region == "intl" {
			fb = wanFallbackIntl
		}
		server = fb
		for _, s := range wan {
			if s = strings.TrimSpace(s); s != "" {
				server = s
				break
			}
		}
		proto, port = "udp", defaultPort
	}
	if proto != "udp" && proto != "tcp" && proto != "tls" && proto != "https" {
		proto = "udp"
	}
	entry := map[string]any{"type": proto, "server": server, "tag": tag}
	if port != defaultPortOf(proto) {
		entry["server_port"] = port
	}
	return entry
}

func number(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if x == float64(int(x)) {
			return int(x), true
		}
	case int:
		return x, true
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n, true
		}
	}
	return 0, false
}

// normalizeUpstream 把档案里可能遗留的 URL / [IPv6] 折成裸主机;折不出返回空串。
func normalizeUpstream(raw string) string {
	if raw == "" {
		return ""
	}
	host := raw
	if i := strings.Index(host, "://"); i >= 0 {
		u, err := url.Parse(host)
		if err != nil {
			return ""
		}
		host = u.Hostname()
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if net.ParseIP(host) == nil {
		return ""
	}
	return host
}

// routeWithMark 对应 462 probeRoute:linux 上临时实例打内核自身流量标记(0x2024)。
func (t *Tester) routeWithMark(route map[string]any) map[string]any {
	platform := t.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	if platform == "linux" {
		route["default_mark"] = 0x2024
	}
	return route
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// probeConfig 生成临时配置(对应 462 api/dns-upstream-test.mjs 的 config)。
// 返回配置、用于 stderr 匹配的测速地址主机名、以及需要被清理的额外字段。
func (t *Tester) probeConfig(profile map[string]any, candidate map[string]any, boot *bootInfo, wan []string, region string, proxy *ProxySet, candidateDetour string) map[string]any {
	needResolver := false
	host, _ := candidate["server"].(string)
	if net.ParseIP(host) == nil {
		typ, _ := candidate["type"].(string)
		if typ == "tls" || typ == "https" {
			needResolver = true
		}
	}
	if proxy == nil {
		servers := []any{}
		srv := cloneMap(candidate)
		srv["tag"] = "probe"
		if needResolver {
			if boot != nil {
				bootSrv := map[string]any{"type": boot.proto, "server": boot.server, "tag": "probe-bootstrap"}
				if boot.port != defaultPort {
					bootSrv["server_port"] = boot.port
				}
				servers = append(servers, bootSrv)
				srv["domain_resolver"] = "probe-bootstrap"
			} else {
				servers = append(servers, map[string]any{"type": "local", "tag": "probe-local"})
				srv["domain_resolver"] = "probe-local"
			}
		}
		servers = append([]any{srv}, servers...)
		route := map[string]any{"default_domain_resolver": "probe"}
		return map[string]any{
			"log":       map[string]any{"level": "error", "timestamp": false},
			"dns":       map[string]any{"servers": servers, "final": "probe", "strategy": dnsStrategy(profile)},
			"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
			"route":     t.routeWithMark(route),
		}
	}
	// 代理侧:直连侧解析器(给节点域名 / bootstrap)+ 候选上游(经分流 detour)+ 节点自带解析器。
	directSrv := directUpstreamEntry(profile, wan, region, "bootstrap")
	srv := cloneMap(candidate)
	srv["tag"] = "probe"
	if candidateDetour != "" {
		srv["detour"] = candidateDetour
	}
	servers := []any{directSrv, srv}
	if needResolver {
		if boot != nil {
			bootSrv := map[string]any{"type": boot.proto, "server": boot.server, "tag": "probe-bootstrap"}
			if boot.port != defaultPort {
				bootSrv["server_port"] = boot.port
			}
			servers = append(servers, bootSrv)
			srv["domain_resolver"] = "probe-bootstrap"
		} else {
			srv["domain_resolver"] = "bootstrap"
		}
	}
	if proxy != nil {
		servers = append(servers, proxy.DNSServers...)
	}
	outbounds := []any{map[string]any{"type": "direct", "tag": "direct", "domain_resolver": map[string]any{"server": "probe"}}}
	if proxy != nil {
		outbounds = append(outbounds, proxy.Outbounds...)
	}
	route := map[string]any{"default_domain_resolver": "bootstrap", "final": "direct"}
	return map[string]any{
		"log":       map[string]any{"level": "error", "timestamp": false},
		"dns":       map[string]any{"servers": servers, "final": "bootstrap", "strategy": dnsStrategy(profile)},
		"outbounds": outbounds,
		"route":     t.routeWithMark(route),
	}
}

// Test 做一次测试。参数不合法返回 *InputError;现在测不了返回 *UnavailableError。
func (t *Tester) Test(ctx context.Context, req Request) (Result, error) {
	side := strings.TrimSpace(req.Side)
	if side != "direct" && side != "proxy" {
		return Result{}, &InputError{"side must be direct or proxy"}
	}
	proto := req.Protocol
	if proto != "udp" && proto != "tcp" && proto != "tls" && proto != "https" {
		return Result{}, &InputError{"protocol must be one of udp, tcp, tls, https"}
	}
	port := req.Port
	if !req.portSet && port == 0 {
		port = defaultPortOf(proto)
	}
	if port < 1 || port > 65535 {
		return Result{}, &InputError{"端口填 1~65535"}
	}
	boot := (*bootInfo)(nil)
	if len(req.Bootstrap) > 0 && strings.TrimSpace(string(req.Bootstrap)) != "null" {
		var b map[string]any
		if err := json.Unmarshal(req.Bootstrap, &b); err != nil || b == nil {
			return Result{}, &InputError{"bootstrap must be an object"}
		}
		var bs, bp string
		bp = "udp"
		bport := defaultPort
		if v, has := b["server"]; has && v != nil {
			s, ok := v.(string)
			ip := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "["), "]")
			if !ok || (strings.TrimSpace(s) != "wan" && (net.ParseIP(ip) == nil || net.ParseIP(ip).IsUnspecified())) {
				return Result{}, &InputError{`bootstrap.server must be an IP address or "wan"`}
			}
			if strings.TrimSpace(s) != "wan" {
				bs = ip
			}
		}
		if v, has := b["protocol"]; has && v != nil {
			s, ok := v.(string)
			if !ok || (s != "udp" && s != "tcp") {
				return Result{}, &InputError{"bootstrap.protocol must be udp or tcp"}
			}
			bp = s
		}
		if v, has := b["port"]; has && v != nil {
			f, ok := v.(float64)
			if !ok || f < 1 || f > 65535 || f != float64(int(f)) {
				return Result{}, &InputError{"bootstrap.port must be 1-65535"}
			}
			bport = int(f)
		}
		if bs != "" {
			boot = &bootInfo{server: bs, proto: bp, port: bport}
		}
	}
	if t.Exec == nil {
		bin := t.Bin
		if bin == "" {
			bin = "sing-box"
		}
		if _, err := exec.LookPath(bin); err != nil {
			return Result{}, &UnavailableError{"找不到 sing-box 可执行文件,无法测试"}
		}
	}

	res := Result{Protocol: proto, Port: port}
	server := strings.TrimSpace(req.Server)
	profile := t.profileOf(ctx)
	var wan []string
	if t.WAN != nil {
		wan = t.WAN()
	}
	region := "cn"
	if t.Region != nil {
		if r := t.Region(ctx); r != "" {
			region = r
		}
	}
	queryHost := ""
	queryPath := ""
	wanMode := false
	if server == WanToken {
		wanMode = true
		res.Wan, res.Protocol, res.Port = true, "udp", defaultPort
		var note string
		res.Server, note = t.wanServer(ctx)
		if side == "proxy" && note == "" {
			res.Note = "上游 DNS 固定直连,从路由器直接测"
		} else if note != "" {
			res.Note = note
		}
		queryHost = res.Server
	} else {
		switch proto {
		case "https":
			// 511:DoH 地址必须是完整 https:// 地址,不带查询串 / 用户信息 / 片段;路径空或 "/" 用 /dns-query
			u, err := url.Parse(server)
			if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
				return Result{}, &InputError{"DoH 地址需为有效 HTTPS URL"}
			}
			if ps := u.Port(); ps != "" {
				n, perr := strconv.Atoi(ps)
				if perr != nil || n < 1 || n > 65535 {
					return Result{}, &InputError{"DoH 地址需为有效 HTTPS URL"}
				}
				res.Port = n
			}
			queryHost = u.Hostname()
			queryPath = u.EscapedPath()
			if queryPath == "" || queryPath == "/" {
				queryPath = "/dns-query"
			}
			res.Server = server
		case "tls":
			host := server
			if len(server) >= 6 && strings.EqualFold(server[:6], "tls://") {
				u, err := url.Parse(server)
				if err != nil || !strings.EqualFold(u.Scheme, "tls") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.Path != "" {
					return Result{}, &InputError{"DoT 地址需为有效域名、IP 或 tls:// 地址"}
				}
				if ps := u.Port(); ps != "" {
					n, perr := strconv.Atoi(ps)
					if perr != nil || n < 1 || n > 65535 {
						return Result{}, &InputError{"DoT 地址需为有效域名、IP 或 tls:// 地址"}
					}
					res.Port = n
				}
				host = u.Hostname()
			}
			if !validDoTHost(host) {
				return Result{}, &InputError{"DoT 地址需为有效域名、IP 或 tls:// 地址"}
			}
			queryHost = host
			res.Server = server
		default:
			// 511:udp / tcp 只收裸 IP(方括号 IPv6 也不行)
			if p := net.ParseIP(server); p == nil || p.IsUnspecified() {
				return Result{}, &InputError{"只填 IP 地址"}
			}
			queryHost = server
			res.Server = server
		}
	}

	// 候选上游在临时配置里的 DNS server 对象。
	candidate := map[string]any{"type": res.Protocol, "server": queryHost}
	if res.Port != defaultPortOf(res.Protocol) {
		candidate["server_port"] = res.Port
	}
	if res.Protocol == "https" && queryPath != "" {
		candidate["path"] = queryPath
	}
	cfg := map[string]any(nil)
	proxySet := (*ProxySet)(nil)
	detour := ""
	if side == "proxy" && !wanMode {
		if t.RouteFor != nil {
			rr := t.RouteFor(ctx, queryHost, res.Port, networkOf(res.Protocol))
			ownerName := ""
			if rr.OwnerKind == "policy" || rr.OwnerKind == "custom" {
				ownerName = rr.OwnerName
			}
			reject := rr.Reject || rr.Action == "reject" || (rr.BlockTag != "" && rr.Outbound == rr.BlockTag)
			switch {
			case rr.Error != "":
				res.Note = fmt.Sprintf("按目标分流判不出 %s 走哪条线路(%s),这次从路由器直连测", res.Server, rr.Error)
			case reject:
				label := ""
				if ownerName != "" {
					label = fmt.Sprintf(",「%s」", ownerName)
				}
				return Result{OK: false, Ms: 0, Server: res.Server, Protocol: res.Protocol, Port: res.Port,
					Error: fmt.Sprintf("目标分流拒绝访问 %s(第 %d 条%s),内核不会去问它", res.Server, rr.RuleIndex+1, label)}, nil
			case rr.Outbound == "" || rr.Outbound == rr.DirectTag || (len(rr.Chain) > 0 && rr.Chain[len(rr.Chain)-1] == rr.DirectTag):
				res.Note = fmt.Sprintf("按目标分流,%s 走直连", res.Server)
				if ownerName != "" {
					res.Note += fmt.Sprintf("(「%s」)", ownerName)
				}
			default:
				hops := rr.Chain
				if len(hops) == 0 {
					hops = []string{rr.Outbound}
				}
				shown := hops
				if ownerName != "" && len(hops) > 1 && hops[0] == ownerName {
					shown = hops[1:]
				}
				if t.OutboundsFor == nil {
					res.Note = fmt.Sprintf("目标分流给 %s 的线路「%s」此刻测不了(未接入节点出站),这次从路由器直连测", res.Server, rr.Outbound)
				} else if up, err := t.OutboundsFor(ctx, rr.Outbound); err != nil || len(up.Outbounds) == 0 {
					why := "节点出站为空"
					if err != nil {
						why = err.Error()
					}
					res.Note = fmt.Sprintf("目标分流给 %s 的线路「%s」此刻测不了(%s),这次从路由器直连测", res.Server, rr.Outbound, why)
				} else {
					proxySet = &up
					detour = up.Via
					res.Via = strings.Join(shown, " → ")
					res.Chain = append([]string(nil), shown...)
					if ownerName != "" {
						res.Policy = ownerName
					} else {
						res.Policy = rr.Outbound
					}
				}
			}
		}
	}
	cfg = t.probeConfig(profile, candidate, boot, wan, region, proxySet, detour)

	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return Result{}, err
	}
	dir := t.Dir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("创建临时目录失败: %w", err)
	}
	f, err := os.CreateTemp(dir, "dnstest-*.json")
	if err != nil {
		return Result{}, fmt.Errorf("创建临时配置失败: %w", err)
	}
	cfgPath := f.Name()
	defer os.Remove(cfgPath)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return Result{}, err
	}
	if _, err := f.Write(cfgBytes); err != nil {
		f.Close()
		return Result{}, err
	}
	if err := f.Close(); err != nil {
		return Result{}, err
	}
	probeURLVal, probeHost := probeURL(profile)
	startedAt := time.Now()
	code, stderr, runErr := t.runFetch(ctx, cfgPath, probeURLVal)
	ms := int(time.Since(startedAt).Milliseconds())
	if errors.Is(runErr, ErrNoSingBox) {
		return Result{}, &UnavailableError{"找不到 sing-box 可执行文件,无法测试"}
	}
	if runErr != nil {
		return Result{}, runErr
	}
	res.Ms = ms
	if code == 0 {
		res.OK = true
		return res, nil
	}
	if strings.TrimSpace(stderr) == "" {
		res.Error = "超时没有应答:该地址可能不支持此协议,或这条线路不通"
		return res, nil
	}
	failure := describeFetchFailure(stderr, probeHost)
	if failure.dnsFailed {
		res.Error = failure.reason
		return res, nil
	}
	res.OK = true
	res.Warning = "解析成功,但取测速地址失败:" + failure.reason
	return res, nil
}

// networkOf 把协议映射到目标分流的网络类型(462 dns-upstream-route: udp → udp,其余 tcp)。
func networkOf(proto string) string {
	if proto == "udp" {
		return "udp"
	}
	return "tcp"
}

// describeFetchFailure 从 tools fetch 的 stderr 最后一行取失败原因(462 describeFetchFailure 逐行移植)。
type fetchFailure struct {
	dnsFailed bool
	reason    string
}

func describeFetchFailure(stderr, host string) fetchFailure {
	stripAnsi := regexpAnsi(stderr)
	rawLines := strings.Split(stripAnsi, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if s := strings.TrimSpace(l); s != "" {
			lines = append(lines, s)
		}
	}
	last := ""
	if len(lines) > 0 {
		last = lines[len(lines)-1]
	}
	at := -1
	if host != "" {
		at = strings.Index(last, "lookup "+host+": ")
	}
	if at < 0 {
		reason := cutRunes(stripFatalPrefix(last), 200)
		return fetchFailure{dnsFailed: false, reason: reason}
	}
	inner := strings.TrimSpace(last[at+len("lookup "+host+": "):])
	if strings.HasPrefix(inner, "(") && strings.HasSuffix(inner, ")") {
		inner = inner[1 : len(inner)-1]
	}
	first := inner
	if i := strings.Index(first, " | "); i >= 0 {
		first = first[:i]
	}
	if strings.HasPrefix(first, "exchange4:") {
		first = strings.TrimSpace(strings.TrimPrefix(first, "exchange4:"))
	} else if strings.HasPrefix(first, "exchange6:") {
		first = strings.TrimSpace(strings.TrimPrefix(first, "exchange6:"))
	}
	lower := strings.ToLower(first)
	var reason string
	switch {
	case strings.Contains(lower, "context deadline exceeded") || strings.Contains(lower, "i/o timeout"):
		reason = "超时没有应答:该地址可能不支持此协议,或这条线路不通"
	case strings.Contains(lower, "connection refused"):
		reason = "连接被拒绝:该地址在此协议的端口上没有服务"
	case strings.Contains(lower, "reset by peer"):
		reason = "连接被重置:该地址在此协议的端口上没有服务,或被拦"
	case strings.Contains(lower, "x509") || strings.Contains(lower, "certificate") || strings.Contains(lower, "tls") || strings.Contains(lower, "handshake"):
		reason = "TLS 握手失败:" + first
	default:
		upper := strings.ToUpper(first)
		for _, code := range []string{"NXDOMAIN", "SERVFAIL", "REFUSED", "FORMERR", "NOTIMP"} {
			if strings.HasPrefix(upper, code) {
				reason = "上游回了 " + code + ":它不认测速地址的域名,换一台上游"
				break
			}
		}
		if reason == "" {
			reason = first
		}
	}
	return fetchFailure{dnsFailed: true, reason: cutRunes(reason, 200)}
}

func regexpAnsi(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func stripFatalPrefix(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "FATAL[") {
		if i := strings.Index(s, "]"); i >= 0 {
			s = strings.TrimSpace(s[i+1:])
		}
	}
	return s
}

func cutRunes(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

func (t *Tester) wanServer(ctx context.Context) (server, note string) {
	if t.WAN != nil {
		for _, s := range t.WAN() {
			if s = strings.TrimSpace(s); s != "" {
				return s, ""
			}
		}
	}
	fb := wanFallbackCN
	if t.Region != nil && t.Region(ctx) == "intl" {
		fb = wanFallbackIntl
	}
	return fb, "读不到系统的上游 DNS,这里测的是退回用的 " + fb
}

func (t *Tester) runFetch(ctx context.Context, cfgPath, url string) (int, string, error) {
	if t.Exec != nil {
		code, stderr, err := t.Exec(ctx, cfgPath, url)
		return code, stderr, err
	}
	bin := t.Bin
	if bin == "" {
		bin = "sing-box"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return 0, "", ErrNoSingBox
	}
	cctx, cancel := context.WithTimeout(ctx, defaultTimeoutMs*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "tools", "fetch", "-c", cfgPath, url)
	var stderr bytes.Buffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if cctx.Err() == context.DeadlineExceeded {
				return ee.ExitCode(), "", nil
			}
			return ee.ExitCode(), stderr.String(), nil
		}
		if cctx.Err() == context.DeadlineExceeded {
			return 124, "", nil
		}
		return 0, stderr.String(), err
	}
	return 0, stderr.String(), nil
}
