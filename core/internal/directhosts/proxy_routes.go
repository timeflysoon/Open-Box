package directhosts

import (
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
	"github.com/timeflysoon/Open-Box/core/internal/urlx"
)

// ProxyRoute 是关闭官网直连 / 订阅链接直连的订阅域名要走的代理出口。
// 域名与 IP 段按出现顺序去重；Outbound 是订阅上的 proxyOutbound。
type ProxyRoute struct {
	Outbound string   `json:"outbound"`
	Domains  []string `json:"domains"`
	Cidrs    []string `json:"cidrs"`
}

type proxyRouteBuilder struct {
	order []string
	byOut map[string]*ProxyRoute
	seenD map[string]bool
	seenC map[string]bool
}

func (b *proxyRouteBuilder) route(outbound string) *ProxyRoute {
	r, ok := b.byOut[outbound]
	if !ok {
		r = &ProxyRoute{Outbound: outbound, Domains: []string{}, Cidrs: []string{}}
		b.byOut[outbound] = r
		b.order = append(b.order, outbound)
	}
	return r
}

func (b *proxyRouteBuilder) add(outbound, host string) {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "" || h == "localhost" {
		return
	}
	switch {
	case v4Re.MatchString(h):
		c := h + "/32"
		if !b.seenC[c] {
			b.seenC[c] = true
			r := b.route(outbound)
			r.Cidrs = append(r.Cidrs, c)
		}
	case strings.Contains(h, ":") && v6Re.MatchString(h):
		c := h + "/128"
		if !b.seenC[c] {
			b.seenC[c] = true
			r := b.route(outbound)
			r.Cidrs = append(r.Cidrs, c)
		}
	case domainRe.MatchString(h) && strings.Contains(h, "."):
		if !b.seenD[h] {
			b.seenD[h] = true
			r := b.route(outbound)
			r.Domains = append(r.Domains, h)
		}
	}
}

// CollectProxyRoutes 收集订阅上关闭了直连、且配置了 proxyOutbound 的域名/IP。
// 与 Collect 的取主机口径一致：directSubscription 关 → 启用的订阅链接主机；
// directWebsite 关 → 官网 account.url / apiOrigin。没有 proxyOutbound 的订阅跳过。
func CollectProxyRoutes(subscriptions any) []ProxyRoute {
	arr, ok := subscriptions.([]any)
	if !ok {
		return []ProxyRoute{}
	}
	b := &proxyRouteBuilder{byOut: map[string]*ProxyRoute{}, seenD: map[string]bool{}, seenC: map[string]bool{}}
	for _, s := range arr {
		if s == nil {
			continue
		}
		rawOutbound, _ := jsx.Get(s, "proxyOutbound").(string)
		outbound := strings.TrimSpace(rawOutbound)
		if outbound == "" {
			continue
		}
		if jsx.Get(s, "directSubscription") == false {
			urls := []any{jsx.Get(s, "url")}
			if l, ok := jsx.Get(s, "urls").([]any); ok && len(l) > 0 {
				urls = l
			}
			if l, ok := jsx.Get(s, "urlEntries").([]any); ok && len(l) > 0 {
				urls = urls[:0:0]
				for _, e := range l {
					if jsx.Get(e, "enabled") != false {
						urls = append(urls, jsx.Get(e, "url"))
					}
				}
			}
			for _, raw := range urls {
				str, isStr := raw.(string)
				if !isStr {
					continue
				}
				rawURL := jsx.Trim(str)
				if rawURL == "" {
					continue
				}
				if h, ok := urlx.Hostname(rawURL); ok {
					b.add(outbound, h)
				}
			}
		}
		if jsx.Get(s, "directWebsite") == false {
			acc := jsx.Get(s, "account")
			for _, key := range []string{"url", "apiOrigin"} {
				raw, isStr := jsx.Get(acc, key).(string)
				if !isStr {
					continue
				}
				if rawURL := jsx.Trim(raw); rawURL != "" {
					if h, ok := urlx.Hostname(rawURL); ok {
						b.add(outbound, h)
					}
				}
			}
		}
	}
	out := make([]ProxyRoute, 0, len(b.order))
	for _, name := range b.order {
		if r := b.byOut[name]; r != nil && (len(r.Domains) > 0 || len(r.Cidrs) > 0) {
			out = append(out, *r)
		}
	}
	return out
}
