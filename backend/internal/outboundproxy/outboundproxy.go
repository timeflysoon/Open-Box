// Package outboundproxy 为「订阅代理出口」提供按指定出站拉取的临时代理。
//
// 面板后台需要经订阅选择的 proxyOutbound 拉订阅 / 登录站点时，先向运行中的内核
// Clash API 解析该出站此刻落到哪个叶子节点，再用随包 sing-box 起一个只监听
// 127.0.0.1 的临时 HTTP 代理（配置从当前内核配置摘出该叶子及其依赖），
// 请求结束立即关闭并删除临时配置。与 internal/urlprobe 的临时代理同一套做法，
// 但这里只需要一个出口、返回一个 http.ProxyURL 可用的代理地址。
package outboundproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	dnsTag      = "ob-outboundproxy-local"
	inboundTag  = "openbox-outboundproxy-local"
	startupWait = 8 * time.Second
	maxDepth    = 32
)

// Deps 是 Service 的依赖。
type Deps struct {
	// Controller 返回当前内核 Clash API 地址和 secret（与 controllerproxy 同口径）。
	Controller func() (addr, secret string, err error)
	// SingBox 是 sing-box 可执行文件；TmpDir 放临时配置。
	SingBox string
	TmpDir  string
	// SingBoxConfig 返回当前用于生成临时代理的 sing-box 配置（outbounds / endpoints / dns）。
	SingBoxConfig func(ctx context.Context) (map[string]any, error)
}

// Service 解析 proxyOutbound 并启动临时代理。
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

func (s *Service) controller() (string, string, error) {
	if s.d.Controller == nil {
		return "", "", errors.New("内核没在运行(回环入站连不上)")
	}
	addr, secret, err := s.d.Controller()
	if err != nil || strings.TrimSpace(addr) == "" {
		return "", "", errors.New("内核没在运行(回环入站连不上)")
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
		return nil, errors.New("内核没在运行(回环入站连不上)")
	}
	body, err := kernelhttp.ReadBody(resp, 4<<20)
	if err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, errors.New("代理出口服务未就绪")
	}
	var out clashProxiesResp
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	if out.Proxies == nil {
		out.Proxies = map[string]clashProxy{}
	}
	return out.Proxies, nil
}

func builtinTags(proxies map[string]clashProxy) (directTag, blockTag string) {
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

func isGroupType(t string) bool {
	switch strings.ToLower(t) {
	case "selector", "urltest", "fallback", "loadbalance":
		return true
	}
	return false
}

// resolveLeaf 把出站名沿 Clash API 的 now 链解析成叶子，并按上游 512 的文案报错。
func resolveLeaf(name string, proxies map[string]clashProxy) (leaf string, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("出口名称不能为空")
	}
	directTag, blockTag := builtinTags(proxies)
	if name == "direct" || name == "直连" || name == directTag {
		return "", fmt.Errorf("代理出口「%s」当前落点为直连，不需要经临时代理转发", name)
	}
	if name == "block" || name == "拒绝" || name == blockTag {
		return "", fmt.Errorf("代理出口「%s」当前没有可用节点（落点「%s」）", name, name)
	}
	if _, ok := proxies[name]; !ok {
		return "", fmt.Errorf("代理出口「%s」不存在或已停用", name)
	}
	cur := name
	visited := map[string]bool{}
	depth := 0
	for {
		if visited[cur] {
			return "", fmt.Errorf("代理出口「%s」存在循环依赖", name)
		}
		if depth > maxDepth {
			return "", fmt.Errorf("代理出口「%s」链路层数超过限制", name)
		}
		visited[cur] = true
		info, ok := proxies[cur]
		if !ok {
			return "", fmt.Errorf("代理出口「%s」不存在或已停用", name)
		}
		if info.Now != "" && info.Now != cur {
			cur = info.Now
			depth++
			continue
		}
		ltype := strings.ToLower(info.Type)
		if isGroupType(ltype) {
			return "", fmt.Errorf("代理出口「%s」当前没有可用节点（落点「%s」）", name, cur)
		}
		if ltype == "direct" || cur == directTag {
			return "", fmt.Errorf("代理出口「%s」当前落点为直连，不需要经临时代理转发", name)
		}
		if ltype == "reject" || ltype == "block" || strings.Contains(ltype, "reject") || cur == blockTag {
			return "", fmt.Errorf("代理出口「%s」当前没有可用节点（落点「%s」）", name, cur)
		}
		return cur, nil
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

type proxyRunner struct {
	port   int
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (r *proxyRunner) proxyURL() *url.URL {
	return &url.URL{Scheme: "http", User: url.UserPassword("u1", "u1"), Host: "127.0.0.1:" + strconv.Itoa(r.port)}
}

func (r *proxyRunner) close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
		if r.done != nil {
			select {
			case <-r.done:
			case <-time.After(3 * time.Second):
			}
		}
	})
}

func (s *Service) startProxy(ctx context.Context, leaf string) (*proxyRunner, error) {
	if s.d.SingBoxConfig == nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	cfgMap, err := s.d.SingBoxConfig(ctx)
	if err != nil || len(cfgMap) == 0 {
		return nil, errors.New("代理出口服务未就绪")
	}
	mat := probe.Subset(cfgMap, []string{leaf})
	if !mat.Has(leaf) {
		return nil, fmt.Errorf("代理出口节点「%s」不支持作为临时代理", leaf)
	}
	port, err := freePort()
	if err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	servers := append([]any{map[string]any{"type": "local", "tag": dnsTag}}, mat.DNS...)
	cfg := map[string]any{
		"log": map[string]any{"level": "error"},
		"dns": map[string]any{"servers": servers, "final": dnsTag},
		"inbounds": []any{map[string]any{
			"type": "http", "tag": inboundTag, "listen": "127.0.0.1", "listen_port": port,
			"users": []any{map[string]any{"username": "u1", "password": "u1"}},
		}},
		"outbounds": mat.Outbounds,
		"route": map[string]any{
			"rules":                   []any{map[string]any{"auth_user": []any{"u1"}, "outbound": leaf}},
			"default_domain_resolver": dnsTag,
		},
	}
	if len(mat.Endpoints) > 0 {
		cfg["endpoints"] = mat.Endpoints
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	dir := s.d.TmpDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	f, err := os.CreateTemp(dir, "singbox-subproxy-*.json")
	if err != nil {
		return nil, errors.New("代理出口服务未就绪")
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(name)
		return nil, errors.New("代理出口服务未就绪")
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(name)
		return nil, errors.New("代理出口服务未就绪")
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return nil, errors.New("代理出口服务未就绪")
	}
	bin := s.d.SingBox
	if bin == "" {
		bin = "sing-box"
	}
	exe, err := exec.LookPath(bin)
	if err != nil {
		os.Remove(name)
		return nil, errors.New("代理出口服务未就绪")
	}
	pctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(pctx, exe, "run", "-c", name)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		os.Remove(name)
		return nil, errors.New("代理出口服务未就绪")
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		os.Remove(name)
		close(done)
	}()
	addr := "127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(startupWait)
	for {
		if c, derr := net.DialTimeout("tcp", addr, 100*time.Millisecond); derr == nil {
			c.Close()
			break
		}
		select {
		case <-done:
			cancel()
			return nil, errors.New("代理出口服务未就绪")
		case <-ctx.Done():
			cancel()
			return nil, ctx.Err()
		default:
			if time.Now().After(deadline) {
				cancel()
				return nil, fmt.Errorf("临时代理端口 %d 未就绪", port)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return &proxyRunner{port: port, cancel: cancel, done: done}, nil
}

// Resolve 解析 outbound 并启动一个只转发该出口的临时 HTTP 代理。
// 返回的 cleanup 必须在请求结束后调用（可重复调用）。
func (s *Service) Resolve(ctx context.Context, outbound string) (*url.URL, func(), error) {
	addr, secret, err := s.controller()
	if err != nil {
		return nil, nil, err
	}
	proxies, err := s.fetchProxies(ctx, addr, secret)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := resolveLeaf(outbound, proxies)
	if err != nil {
		return nil, nil, err
	}
	runner, err := s.startProxy(ctx, leaf)
	if err != nil {
		return nil, nil, err
	}
	return runner.proxyURL(), runner.close, nil
}
