package singbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelhttp"
)

// KernelPoint 是内核记的一次测速:Time 是 RFC3339 时间,Delay 是毫秒。
type KernelPoint struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

// KernelProxy 是 Clash API `GET /proxies` 里一个代理的、和延迟历史有关的部分。
// 节点组的 Now 是它当前选中的节点名;All 是组里所有可选的成员;内核每个代理只留最新一次(测失败时记录被删掉)。
type KernelProxy struct {
	Name    string
	Type    string
	Now     string
	All     []string
	History []KernelPoint
}

// ControllerFromFile 从正式配置里取内核控制接口(Clash API)的本机地址和 secret。
// 配置读不到、不是合法 JSON、没有开控制接口都返回 error;secret 可以为空(没设密码)。
func ControllerFromFile(configFile string) (addr, secret string, err error) {
	addr, secret, _, err = loadConfigSummary(configFile)
	return addr, secret, err
}

// KernelProxies 读正在运行的 sing-box 的代理列表和各自的测速记录(只读,GET /proxies,sing-box 官方 Clash API)。
// 控制地址和 secret 取自正式配置;内核没在跑、没开控制接口、鉴权失败都返回 error。
func KernelProxies(ctx context.Context, configFile string) ([]KernelProxy, error) {
	addr, secret, _, err := loadConfigSummary(configFile)
	if err != nil {
		return nil, err
	}
	return KernelProxiesAt(ctx, addr, secret)
}

// KernelProxiesAt 直接按控制地址和 secret 读代理列表(不读配置文件)。
func KernelProxiesAt(ctx context.Context, addr, secret string) ([]KernelProxy, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u := url.URL{Scheme: "http", Host: addr, Path: "/proxies"}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := kernelhttp.Do(req)
	if err != nil {
		return nil, errors.New("控制接口连不上(内核没在运行?)")
	}
	body, rerr := kernelhttp.ReadBody(resp, 32<<20)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("控制接口返回 %d", resp.StatusCode)
	}
	if rerr != nil {
		return nil, errors.New("控制接口的返回格式不对")
	}
	return parseKernelProxies(bytes.NewReader(body))
}

func parseKernelProxies(r io.Reader) ([]KernelProxy, error) {
	var doc struct {
		Proxies map[string]struct {
			Type    string        `json:"type"`
			Now     string        `json:"now"`
			All     []string      `json:"all"`
			History []KernelPoint `json:"history"`
		} `json:"proxies"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, errors.New("控制接口的返回格式不对")
	}
	out := make([]KernelProxy, 0, len(doc.Proxies))
	for name, p := range doc.Proxies {
		all := p.All
		if all == nil {
			all = []string{}
		}
		out = append(out, KernelProxy{Name: name, Type: p.Type, Now: p.Now, All: all, History: p.History})
	}
	return out, nil
}
