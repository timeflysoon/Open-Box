// Package urlprobe 实现连接页「改分流」的目标连通性探测(POST /api/open/probe/url)。
//
// 对齐上游 v0.1.526(闭源,按前端 dist 契约与真机行为做等效自构):
//   - fast 模式:直接调用当前内核的 Clash API /proxies/<出站>/delay,快速测延迟(不要求出站连上目标 HTTP 语义);
//   - full 模式:按当前内核配置解析出站(经 Clash API /proxies 的 now 链找到实际叶子节点):
//     · 直连叶子:本进程内直连探测(HEAD/GET 用 http.Client,TLS 只做 TCP+TLS 握手);
//     · 阻断叶子:直接返回 blocked「当前出口拒绝连接」;
//     · 代理叶子:起一个临时的单用途 sing-box HTTP 代理(只含解析出的叶子及其依赖),
//     经它发 HEAD/GET 或 CONNECT + TLS 握手,返回状态码、延迟、证书/非 TLS/错误分类。
//
// 响应字段顺序、错误文案、参数默认值与取值范围均按 .5 v0.1.526 实测对齐。
package urlprobe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

const (
	ModeFast = "fast"
	ModeFull = "full"

	MethodHead = "HEAD"
	MethodGet  = "GET"
	MethodTLS  = "TLS"

	defaultTimeoutMs = 6000
	minTimeoutMs     = 500
	maxTimeoutMs     = 10000
	defaultExpected  = "200-399"

	probeDNSLocal = "ob-urlprobe-local"
	probeInbound  = "openbox-probe-local"
	maxBody       = 64 << 10
	startupWait   = 8 * time.Second
)

// InputError 是请求参数不合法(接口回 400 INVALID_REQUEST)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// URLProbeInput 是 POST /api/open/probe/url 的请求体(类型名与上游一致,JSON 解码错误原文才能对上)。
type URLProbeInput struct {
	URL         string   `json:"url"`
	Outbounds   []string `json:"outbounds"`
	Mode        string   `json:"mode"`
	RequireLive bool     `json:"requireLive,omitempty"`
	Method      string   `json:"method"`
	Expected    string   `json:"expected"`
	TimeoutMs   int      `json:"timeoutMs,omitempty"`
}

// URLProbeItemResult 是单个出口的探测结果(字段顺序与上游 JSON 一致)。
type URLProbeItemResult struct {
	Outbound         string `json:"outbound"`
	ResolvedLeaf     string `json:"resolvedLeaf,omitempty"`
	IsDirect         bool   `json:"isDirect,omitempty"`
	OK               bool   `json:"ok"`
	Status           int    `json:"status,omitempty"`
	DelayMs          int    `json:"delayMs,omitempty"`
	Error            string `json:"error,omitempty"`
	Blocked          bool   `json:"blocked,omitempty"`
	CertificateError bool   `json:"certificateError,omitempty"`
	NonTLSResponse   bool   `json:"nonTLSResponse,omitempty"`
}

// URLProbeResult 是成功响应体(字段顺序 url / mode / results)。
type URLProbeResult struct {
	URL     string               `json:"url"`
	Mode    string               `json:"mode"`
	Results []URLProbeItemResult `json:"results"`
}

type parsedInput struct {
	urlRaw    string
	u         *url.URL
	outbounds []string
	mode      string
	method    string
	expected  string
	expRule   expectedRule
	timeout   time.Duration
}

type expectedRule struct {
	wildcard bool
	ranges   [][2]int
}

func (r expectedRule) allows(code int) bool {
	if r.wildcard {
		return true
	}
	for _, rg := range r.ranges {
		if code >= rg[0] && code <= rg[1] {
			return true
		}
	}
	return false
}

// parseExpected 解析 expected 状态码表达式:支持 *、单个码、a-b 区间,多个用 / 或 , 分隔;空按默认 200-399。
// 100..599 以外的码、非法区间、非 * 表达式中出现 * 都算非法。
func parseExpected(raw string) (expectedRule, string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		val = defaultExpected
	}
	invalid := &InputError{Msg: "expected 状态码表达式无效（示例：200-399、200/204 或 *）"}
	if val == "*" {
		return expectedRule{wildcard: true}, val, nil
	}
	rule := expectedRule{}
	parts := strings.FieldsFunc(val, func(r rune) bool { return r == '/' || r == ',' })
	// "200/"、"/200" 都接受:空段忽略;但不能整串都是分隔符。
	if len(parts) == 0 {
		return expectedRule{}, "", invalid
	}
	for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == '/' || r == ',' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "*" {
			return expectedRule{}, "", invalid
		}
		if i := strings.IndexByte(part, '-'); i >= 0 {
			lo, err1 := strconv.Atoi(strings.TrimSpace(part[:i]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(part[i+1:]))
			if err1 != nil || err2 != nil || lo < 100 || hi > 599 || lo > hi {
				return expectedRule{}, "", invalid
			}
			rule.ranges = append(rule.ranges, [2]int{lo, hi})
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 100 || n > 599 {
			return expectedRule{}, "", invalid
		}
		rule.ranges = append(rule.ranges, [2]int{n, n})
	}
	if len(rule.ranges) == 0 {
		return expectedRule{}, "", invalid
	}
	return rule, val, nil
}

// validate 规整并校验请求参数(顺序对齐 .5:url → outbounds → mode → method → expected → TLS 限制)。
func validate(in URLProbeInput) (*parsedInput, error) {
	raw := strings.TrimSpace(in.URL)
	if raw == "" {
		return nil, &InputError{Msg: "url 不能为空"}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, &InputError{Msg: "目标 URL 格式无效：invalid URL"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, &InputError{Msg: "目标 URL 格式无效：invalid URL: http or https required"}
	}
	if u.User != nil {
		return nil, &InputError{Msg: "目标 URL 格式无效：invalid URL: userinfo not allowed"}
	}
	var obs []string
	seen := map[string]bool{}
	for _, o := range in.Outbounds {
		o = strings.TrimSpace(o)
		if o == "" || seen[o] {
			continue
		}
		seen[o] = true
		obs = append(obs, o)
	}
	if len(obs) == 0 {
		return nil, &InputError{Msg: "outbounds 不能为空"}
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = ModeFast
	}
	if mode != ModeFast && mode != ModeFull {
		return nil, &InputError{Msg: "mode 仅支持 fast 或 full"}
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = MethodGet
	}
	if method != MethodHead && method != MethodGet && method != MethodTLS {
		return nil, &InputError{Msg: "method 仅支持 HEAD 或 GET"}
	}
	rule, expected, err := parseExpected(in.Expected)
	if err != nil {
		return nil, err
	}
	if method == MethodTLS && !(mode == ModeFull && len(obs) == 1 && scheme == "https") {
		return nil, &InputError{Msg: "TLS 测试仅支持面板单个出口的完整探测"}
	}
	ms := in.TimeoutMs
	if ms <= 0 {
		ms = defaultTimeoutMs
	}
	if ms < minTimeoutMs {
		ms = minTimeoutMs
	}
	if ms > maxTimeoutMs {
		ms = maxTimeoutMs
	}
	return &parsedInput{
		urlRaw: raw, u: u, outbounds: obs, mode: mode, method: method,
		expected: expected, expRule: rule, timeout: time.Duration(ms) * time.Millisecond,
	}, nil
}

// Deps 是 Service 的依赖。
type Deps struct {
	// Controller 返回当前内核 Clash API 地址和 secret(与 controllerproxy 同口径)。
	Controller func() (addr, secret string, err error)
	// SingBox 是 sing-box 可执行文件;TmpDir 放临时配置。
	SingBox string
	TmpDir  string
	// SingBoxConfig 返回当前用于生成临时代理的 sing-box 配置(outbounds / endpoints / dns)。
	SingBoxConfig func(ctx context.Context) (map[string]any, error)
}

// Service 执行 URL 探测。
type Service struct {
	d Deps
}

func New(d Deps) *Service { return &Service{d: d} }

type clashProxy struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Now  string `json:"now"`
}

type clashProxiesResp struct {
	Proxies map[string]clashProxy `json:"proxies"`
}

type resolvedRef struct {
	outbound string
	leaf     string
	leafType string
	isDirect bool
	blocked  bool
	errMsg   string
	apiName  string // fast 模式 Clash API 路径里用的名字(直连别名 "direct" 用直连标签)
}

func (s *Service) controller() (string, string, error) {
	if s.d.Controller == nil {
		return "", "", errors.New("没有内核控制接口")
	}
	addr, secret, err := s.d.Controller()
	if err != nil || strings.TrimSpace(addr) == "" {
		if err == nil {
			err = errors.New("没有内核控制接口")
		}
		return "", "", err
	}
	return addr, secret, nil
}

func (s *Service) fetchProxies(ctx context.Context, addr, secret string) (map[string]clashProxy, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := kernelhttp.Do(req)
	if err != nil {
		return nil, err
	}
	body, err := kernelhttp.ReadBody(resp, 4<<20)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out clashProxiesResp
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.Proxies == nil {
		out.Proxies = map[string]clashProxy{}
	}
	return out.Proxies, nil
}

func builtinTags(proxies map[string]clashProxy) (directTag, blockTag string) {
	// 优先取通行的内置名(直连/拒绝);main 的配置里还可能有同类型的 dnsmasq 等直连出站,不能按字典序误选。
	pick := func(prefer []string, types ...string) string {
		for _, want := range prefer {
			if p, ok := proxies[want]; ok {
				for _, t := range types {
					if strings.EqualFold(p.Type, t) {
						return want
					}
				}
			}
		}
		best := ""
		for name, p := range proxies {
			for _, t := range types {
				if strings.EqualFold(p.Type, t) && (best == "" || name < best) {
					best = name
				}
			}
		}
		return best
	}
	directTag = pick([]string{"直连", "direct"}, "direct")
	blockTag = pick([]string{"拒绝", "block", "reject"}, "reject", "block")
	if directTag == "" {
		directTag = "直连"
	}
	if blockTag == "" {
		blockTag = "拒绝"
	}
	return directTag, blockTag
}

// resolve 按 Clash API /proxies 的 now 链解析出口(对齐上游 resolveOutboundRef 的可见行为)。
// 直连叶子的 resolvedLeaf 统一显示为面板内置名「直连」(mihomo 内核的 Clash API 标签是 DIRECT)。
func resolve(name string, proxies map[string]clashProxy, directTag, blockTag string) resolvedRef {
	ref := resolvedRef{outbound: name, apiName: name}
	// 直连别名 direct 指向当前直连出站标签;大小写变体在原实现里能解析出叶子但取不到当前选择。
	if name == "direct" {
		ref.leaf = "直连"
		ref.isDirect = true
		ref.apiName = directTag
		return ref
	}
	if strings.EqualFold(name, "direct") && name != directTag {
		ref.leaf = "直连"
		ref.isDirect = true
		ref.errMsg = "内核中没有此出口的当前选择"
		return ref
	}
	if _, ok := proxies[name]; !ok {
		if name == "直连" {
			// mihomo 下内核标签是 DIRECT,面板内置名「直连」不在 proxies 里。
			ref.leaf = "直连"
			ref.isDirect = true
			ref.errMsg = "内核中没有此出口的当前选择"
			return ref
		}
		ref.errMsg = fmt.Sprintf("代理出口「%s」不存在或已停用", name)
		return ref
	}
	cur := name
	visited := map[string]bool{}
	for {
		if visited[cur] {
			ref.errMsg = fmt.Sprintf("代理出口 %s 存在循环依赖", name)
			ref.leaf = ""
			ref.isDirect = false
			return ref
		}
		visited[cur] = true
		info, ok := proxies[cur]
		if !ok {
			ref.errMsg = "内核中没有此出口的当前选择"
			return ref
		}
		if info.Now != "" && info.Now != cur {
			cur = info.Now
			continue
		}
		// 选择器类组没有 now(内核没给出当前选择)时按上游文案报错。
		switch strings.ToLower(info.Type) {
		case "selector", "urltest", "fallback", "loadbalance":
			if info.Now == "" {
				ref.errMsg = "内核中没有此出口的当前选择"
				ref.leaf = cur
				return ref
			}
		}
		break
	}
	leaf := proxies[cur]
	if leaf.Name == "" {
		leaf.Name = cur
	}
	ref.leafType = leaf.Type
	ltype := strings.ToLower(leaf.Type)
	if ltype == "direct" || cur == directTag {
		ref.leaf = "直连"
		ref.isDirect = true
		return ref
	}
	ref.leaf = cur
	ref.blocked = strings.Contains(ltype, "reject") || ltype == "block" || cur == blockTag
	return ref
}

// Probe 校验并执行一次 URL 探测。
func (s *Service) Probe(ctx context.Context, in URLProbeInput) (*URLProbeResult, error) {
	pi, err := validate(in)
	if err != nil {
		return nil, err
	}
	res := &URLProbeResult{URL: pi.urlRaw, Mode: pi.mode, Results: []URLProbeItemResult{}}
	addr, secret, cerr := s.controller()
	var proxies map[string]clashProxy
	if cerr == nil {
		proxies, cerr = s.fetchProxies(ctx, addr, secret)
	}
	if cerr != nil {
		// 内核控制接口读不到:仍然按出口逐项回报(直连/别名没有代理链可查时给出兜底文案)。
		proxies = map[string]clashProxy{}
	}
	directTag, blockTag := builtinTags(proxies)
	refs := make([]resolvedRef, len(pi.outbounds))
	for i, name := range pi.outbounds {
		if cerr != nil && name != "direct" && name != "直连" {
			refs[i] = resolvedRef{outbound: name, errMsg: "内核没在运行(回环入站连不上)"}
			continue
		}
		refs[i] = resolve(name, proxies, directTag, blockTag)
	}
	if pi.mode == ModeFast {
		s.fillFast(ctx, pi, addr, secret, refs, res)
		return res, nil
	}
	s.fillFull(ctx, pi, refs, res)
	return res, nil
}

func itemBase(ref resolvedRef) URLProbeItemResult {
	return URLProbeItemResult{Outbound: ref.outbound, ResolvedLeaf: ref.leaf, IsDirect: ref.isDirect}
}

func (s *Service) fillFast(ctx context.Context, pi *parsedInput, addr, secret string, refs []resolvedRef, out *URLProbeResult) {
	q := url.Values{}
	q.Set("expected", pi.expected)
	q.Set("force", "true")
	q.Set("interval", "0")
	q.Set("timeout", strconv.Itoa(int(pi.timeout/time.Millisecond)))
	q.Set("url", pi.urlRaw)
	for _, ref := range refs {
		item := itemBase(ref)
		if ref.errMsg != "" {
			item.Error = ref.errMsg
			out.Results = append(out.Results, item)
			continue
		}
		if ref.blocked {
			item.Error = "当前出口拒绝连接"
			item.Blocked = true
			out.Results = append(out.Results, item)
			continue
		}
		if addr == "" {
			item.Error = "内核没在运行(回环入站连不上)"
			out.Results = append(out.Results, item)
			continue
		}
		pathq := "/proxies/" + url.PathEscape(ref.apiName) + "/delay?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+pathq, nil)
		if err != nil {
			item.Error = err.Error()
			out.Results = append(out.Results, item)
			continue
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := kernelhttp.Do(req)
		if err != nil {
			item.Error = err.Error()
			out.Results = append(out.Results, item)
			continue
		}
		body, rerr := kernelhttp.ReadBody(resp, 1<<20)
		if rerr != nil {
			item.Error = rerr.Error()
			out.Results = append(out.Results, item)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			item.Error = fmt.Sprintf("clash api GET %s: status %d: %s", pathq, resp.StatusCode, strings.TrimSpace(string(body)))
			out.Results = append(out.Results, item)
			continue
		}
		var parsed struct {
			Delay int `json:"delay"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			item.Error = fmt.Sprintf("clash api GET %s: %v", pathq, err)
			out.Results = append(out.Results, item)
			continue
		}
		item.OK = true
		item.DelayMs = parsed.Delay
		out.Results = append(out.Results, item)
	}
}

func (s *Service) fillFull(ctx context.Context, pi *parsedInput, refs []resolvedRef, out *URLProbeResult) {
	out.Results = make([]URLProbeItemResult, len(refs))
	// 先收集需要临时 sing-box 代理的叶子(非直连、非阻断、无解析错误)。
	leafSet := []string{}
	seenLeaf := map[string]bool{}
	for _, ref := range refs {
		if ref.errMsg != "" || ref.blocked || ref.isDirect || ref.leaf == "" || seenLeaf[ref.leaf] {
			continue
		}
		seenLeaf[ref.leaf] = true
		leafSet = append(leafSet, ref.leaf)
	}
	var runner *proxyRunner
	var runnerErr error
	if len(leafSet) > 0 {
		runner, runnerErr = s.startProxy(ctx, leafSet)
		if runner != nil {
			defer runner.close()
		}
	}
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i := range refs {
		ref := refs[i]
		item := itemBase(ref)
		if ref.errMsg != "" {
			item.Error = ref.errMsg
			out.Results[i] = item
			continue
		}
		if ref.blocked {
			item.Error = "当前出口拒绝连接"
			item.Blocked = true
			out.Results[i] = item
			continue
		}
		if ref.isDirect {
			out.Results[i] = s.probeDirect(ctx, pi, ref)
			continue
		}
		if runnerErr != nil || runner == nil {
			item.Error = "sing-box 临时批测实例启动失败"
			if runnerErr != nil {
				item.Error += ":" + runnerErr.Error()
			}
			out.Results[i] = item
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, ref resolvedRef) {
			defer wg.Done()
			defer func() { <-sem }()
			out.Results[i] = s.probeViaProxy(ctx, pi, ref, runner)
		}(i, ref)
	}
	wg.Wait()
}

func (s *Service) probeDirect(ctx context.Context, pi *parsedInput, ref resolvedRef) URLProbeItemResult {
	item := itemBase(ref)
	if pi.method == MethodTLS {
		r := tlsProbe(ctx, pi, "", "")
		item.OK, item.DelayMs, item.Error = r.ok, r.delayMs, r.errMsg
		item.CertificateError, item.NonTLSResponse = r.certErr, r.nonTLS
		return item
	}
	r := httpProbe(ctx, pi, nil)
	item.OK, item.Status, item.DelayMs, item.Error = r.ok, r.status, r.delayMs, r.errMsg
	return item
}

type probeOutcome struct {
	ok      bool
	status  int
	delayMs int
	errMsg  string
	certErr bool
	nonTLS  bool
}

func elapsedMs(start time.Time) int {
	ms := int(time.Since(start) / time.Millisecond)
	if ms < 0 {
		return 0
	}
	return ms
}

func newHTTPClient(proxyURL *url.URL, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: timeout,
	}
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// httpProbe 做 HEAD/GET 探测(直接或通过本地临时代理);超时由 ctx 控制。
func httpProbe(parent context.Context, pi *parsedInput, proxyURL *url.URL) probeOutcome {
	ctx, cancel := context.WithTimeout(parent, pi.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, pi.method, pi.urlRaw, nil)
	if err != nil {
		return probeOutcome{errMsg: err.Error()}
	}
	req.Header.Set("User-Agent", "openbox-probe/1")
	client := newHTTPClient(proxyURL, pi.timeout)
	start := time.Now()
	resp, err := client.Do(req)
	delay := elapsedMs(start)
	if err != nil {
		return probeOutcome{delayMs: delay, errMsg: err.Error()}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if delay < 1 {
		delay = 1
	}
	res := probeOutcome{status: resp.StatusCode, delayMs: delay}
	if pi.expRule.allows(resp.StatusCode) {
		res.ok = true
		return res
	}
	res.errMsg = fmt.Sprintf("HTTP %d 不符合预期 %s", resp.StatusCode, pi.expected)
	return res
}

// proxyRunner 是一个临时 sing-box HTTP 代理进程,按用户名把连接送到指定叶子出站。
type proxyRunner struct {
	port   int
	users  map[string]string // leaf -> username
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *proxyRunner) proxyURLFor(leaf string) *url.URL {
	u := r.users[leaf]
	return &url.URL{Scheme: "http", User: url.UserPassword(u, u), Host: fmt.Sprintf("127.0.0.1:%d", r.port)}
}

func (r *proxyRunner) close() {
	if r.cancel != nil {
		r.cancel()
	}
	if r.done != nil {
		select {
		case <-r.done:
		case <-time.After(3 * time.Second):
		}
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (s *Service) startProxy(ctx context.Context, leafTags []string) (*proxyRunner, error) {
	if s.d.SingBoxConfig == nil {
		return nil, errors.New("没有内核配置来源")
	}
	cfgMap, err := s.d.SingBoxConfig(ctx)
	if err != nil {
		return nil, err
	}
	mat := probe.Subset(cfgMap, leafTags)
	users := make(map[string]string, len(leafTags))
	userList := make([]any, 0, len(leafTags))
	rules := make([]any, 0, len(leafTags))
	for i, tag := range leafTags {
		if !mat.Has(tag) {
			return nil, fmt.Errorf("内核配置里没有出口 %s", tag)
		}
		u := fmt.Sprintf("u%d", i+1)
		users[tag] = u
		userList = append(userList, map[string]any{"username": u, "password": u})
		rules = append(rules, map[string]any{"auth_user": []any{u}, "outbound": tag})
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	servers := append([]any{map[string]any{"type": "local", "tag": probeDNSLocal}}, mat.DNS...)
	cfg := map[string]any{
		"log": map[string]any{"level": "error"},
		"dns": map[string]any{"servers": servers, "final": probeDNSLocal},
		"inbounds": []any{map[string]any{
			"type": "http", "tag": probeInbound, "listen": "127.0.0.1", "listen_port": port, "users": userList,
		}},
		"outbounds": mat.Outbounds,
		"route":     map[string]any{"rules": rules, "default_domain_resolver": probeDNSLocal},
	}
	if len(mat.Endpoints) > 0 {
		cfg["endpoints"] = mat.Endpoints
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	dir := s.d.TmpDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "singbox-proxy-*.json")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(name)
		return nil, err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(name)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return nil, err
	}
	bin := s.d.SingBox
	if bin == "" {
		bin = "sing-box"
	}
	exe, err := exec.LookPath(bin)
	if err != nil {
		os.Remove(name)
		return nil, err
	}
	pctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(pctx, exe, "run", "-c", name)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		os.Remove(name)
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		os.Remove(name)
		close(done)
	}()
	// 等临时 HTTP 入站就绪。
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(startupWait)
	for {
		if c, derr := net.DialTimeout("tcp", addr, 100*time.Millisecond); derr == nil {
			c.Close()
			break
		}
		select {
		case <-done:
			cancel()
			return nil, errors.New("sing-box 启动后立即退出")
		case <-ctx.Done():
			cancel()
			return nil, ctx.Err()
		default:
			if time.Now().After(deadline) {
				cancel()
				return nil, errors.New("sing-box 启动超时")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return &proxyRunner{port: port, users: users, cancel: cancel, done: done}, nil
}

func (s *Service) probeViaProxy(ctx context.Context, pi *parsedInput, ref resolvedRef, runner *proxyRunner) URLProbeItemResult {
	item := itemBase(ref)
	pu := runner.proxyURLFor(ref.leaf)
	if pi.method == MethodTLS {
		r := tlsProbe(ctx, pi, pu.Host, pu.User.String())
		item.OK, item.DelayMs, item.Error = r.ok, r.delayMs, r.errMsg
		item.CertificateError, item.NonTLSResponse = r.certErr, r.nonTLS
		return item
	}
	r := httpProbe(ctx, pi, pu)
	item.OK, item.Status, item.DelayMs, item.Error = r.ok, r.status, r.delayMs, r.errMsg
	return item
}

// tlsProbe 做 TCP+TLS 握手探测;proxyAddr 非空时先经本地 HTTP 代理发 CONNECT 建隧道。
// proxyUserInfo 是 "user:pass"(空表示无认证)。
func tlsProbe(parent context.Context, pi *parsedInput, proxyAddr, proxyUserInfo string) probeOutcome {
	ctx, cancel := context.WithTimeout(parent, pi.timeout)
	defer cancel()
	host := pi.u.Hostname()
	port := pi.u.Port()
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(host, port)
	start := time.Now()
	var conn net.Conn
	var err error
	dialer := &net.Dialer{Timeout: pi.timeout}
	if proxyAddr == "" {
		conn, err = dialer.DialContext(ctx, "tcp", target)
	} else {
		conn, err = dialViaProxy(ctx, dialer, proxyAddr, proxyUserInfo, target)
	}
	if err != nil {
		if ctx.Err() != nil && parent.Err() == nil {
			err = ctx.Err()
		}
		delay := elapsedMs(start)
		if delay < 1 {
			delay = 1
		}
		res := probeOutcome{delayMs: delay, errMsg: err.Error()}
		classifyTLSError(err, &res)
		return res
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host})
	err = tc.HandshakeContext(ctx)
	delay := elapsedMs(start)
	if delay < 1 {
		delay = 1
	}
	if err != nil {
		res := probeOutcome{delayMs: delay, errMsg: err.Error()}
		classifyTLSError(err, &res)
		return res
	}
	return probeOutcome{ok: true, delayMs: delay}
}

func classifyTLSError(err error, res *probeOutcome) {
	if err == nil {
		return
	}
	msg := err.Error()
	if strings.Contains(msg, "certificate") || strings.Contains(msg, "x509:") {
		res.certErr = true
	}
	if strings.Contains(msg, "first record does not look like a TLS handshake") ||
		strings.Contains(msg, "oversized record") || strings.Contains(msg, "record overflow") {
		res.nonTLS = true
	}
}

// dialViaProxy 经本地 HTTP 代理发 CONNECT 到 target,返回已建立隧道的连接。
func dialViaProxy(ctx context.Context, dialer *net.Dialer, proxyAddr, userInfo, target string) (net.Conn, error) {
	c, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	hdr := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if userInfo != "" {
		hdr += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(userInfo)) + "\r\n"
	}
	hdr += "\r\n"
	if _, err := io.WriteString(c, hdr); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		c.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		c.Close()
		return nil, fmt.Errorf("线路不通(%s)", strings.TrimSpace(strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode))))
	}
	_ = c.SetDeadline(time.Time{})
	return &bufferedConn{Conn: c, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// TargetPath 仅用于测试/文档:返回 fast 模式请求的 Clash API 路径与查询串。
func TargetPath(name, expected, rawURL string, timeoutMs int) string {
	q := url.Values{}
	q.Set("expected", expected)
	q.Set("force", "true")
	q.Set("interval", "0")
	q.Set("timeout", strconv.Itoa(timeoutMs))
	q.Set("url", rawURL)
	return "/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode()
}
