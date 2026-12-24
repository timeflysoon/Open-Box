package mihomo

import (
	"net/url"
	"strings"
)

// SubscriptionProxyRoute 是关闭官网直连 / 订阅链接直连的订阅域名要走的代理出口（512）。
type SubscriptionProxyRoute struct {
	Outbound string
	Domains  []string
	CIDRs    []string
}

type proxyRouteBuilder struct {
	order []string
	byOut map[string]*SubscriptionProxyRoute
	seenD map[string]bool
	seenC map[string]bool
}

func (b *proxyRouteBuilder) route(outbound string) *SubscriptionProxyRoute {
	r, ok := b.byOut[outbound]
	if !ok {
		r = &SubscriptionProxyRoute{Outbound: outbound, Domains: []string{}, CIDRs: []string{}}
		b.byOut[outbound] = r
		b.order = append(b.order, outbound)
	}
	return r
}

func (b *proxyRouteBuilder) add(outbound, raw string) {
	h := strings.ToLower(strings.TrimSpace(raw))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "" || h == "localhost" {
		return
	}
	switch {
	case looseIPv4.MatchString(h):
		c := h + "/32"
		if !b.seenC[c] {
			b.seenC[c] = true
			r := b.route(outbound)
			r.CIDRs = append(r.CIDRs, c)
		}
	case strings.Contains(h, ":") && looseIPv6.MatchString(h):
		c := h + "/128"
		if !b.seenC[c] {
			b.seenC[c] = true
			r := b.route(outbound)
			r.CIDRs = append(r.CIDRs, c)
		}
	case hostChars.MatchString(h) && strings.Contains(h, "."):
		if !b.seenD[h] {
			b.seenD[h] = true
			r := b.route(outbound)
			r.Domains = append(r.Domains, h)
		}
	}
}

// CollectSubscriptionProxyRoutes 与 sing-box 一侧 core/internal/directhosts.CollectProxyRoutes
// 同一口径：directSubscription 关 → 启用的订阅链接主机；directWebsite 关 → 官网 url / apiOrigin。
func CollectSubscriptionProxyRoutes(subs []map[string]any) []SubscriptionProxyRoute {
	b := &proxyRouteBuilder{byOut: map[string]*SubscriptionProxyRoute{}, seenD: map[string]bool{}, seenC: map[string]bool{}}
	for _, s := range subs {
		if s == nil {
			continue
		}
		outbound, _ := s["proxyOutbound"].(string)
		outbound = strings.TrimSpace(outbound)
		if outbound == "" {
			continue
		}
		var hosts []string
		if s["directSubscription"] == false {
			var urls []any
			if entries, ok := s["urlEntries"].([]any); ok && len(entries) > 0 {
				for _, e := range entries {
					if m, _ := e.(map[string]any); m != nil && m["enabled"] == true {
						urls = append(urls, m["url"])
					}
				}
			} else if list, ok := s["urls"].([]any); ok && len(list) > 0 {
				urls = list
			} else {
				urls = []any{s["url"]}
			}
			for _, u := range urls {
				raw, _ := u.(string)
				raw = strings.TrimSpace(raw)
				if raw == "" {
					continue
				}
				if pu, err := url.Parse(raw); err == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
					hosts = append(hosts, pu.Hostname())
				}
			}
		}
		if s["directWebsite"] == false {
			if acc, _ := s["account"].(map[string]any); acc != nil {
				for _, key := range []string{"url", "apiOrigin"} {
					raw, _ := acc[key].(string)
					raw = strings.TrimSpace(raw)
					if raw == "" {
						continue
					}
					if pu, err := url.Parse(raw); err == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
						hosts = append(hosts, pu.Hostname())
					}
				}
			}
		}
		for _, h := range hosts {
			b.add(outbound, h)
		}
	}
	out := make([]SubscriptionProxyRoute, 0, len(b.order))
	for _, name := range b.order {
		if r := b.byOut[name]; r != nil && (len(r.Domains) > 0 || len(r.CIDRs) > 0) {
			out = append(out, *r)
		}
	}
	return out
}
