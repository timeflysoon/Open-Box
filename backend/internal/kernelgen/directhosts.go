package kernelgen

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
)

// lookupDirectHosts 是上游 system/resolve-hosts.mjs 的 resolveHostsToCidrs 的 Go 版:
// 把「订阅和节点站点直连」里的域名在部署时解析成 IP,一并写进直连规则的 ip_cidr。
//
// 直连规则按域名匹配靠的是嗅出来的域名(TLS SNI / HTTP Host / QUIC);按裸 IP 连节点服务器的客户端
// 没有域名可嗅,不写 IP 的话这些连接会落进兜底走代理。解析直接问直连侧的上游 DNS(servers,
// 见 mihomo.upstreamServersForLookup),不走路由器的系统 resolver;失败 / 超时的域名跳过,
// 一个域名都解析不出来也只是不写 IP,不让部署失败。
//
// 这些查询是面板进程自己发起的,必须给 socket 打上内核出站标记(见 newDirectLookupDialer):
// 否则开了 tun 的路由器会把面板发往 223.5.5.5:53 的 UDP 再次抓进内核,每次刷新订阅都在
// /connections 里多出一批不会立刻消失的 DNS 记录,右下角连接数看起来越刷新越多。
// nodeDirectBlockedPrefixes 是 521 起节点直连解析必须排除的 FakeIP/占位网段。
// 上游 ResolveHostsToCIDRs 会用 isUsableNodeDirectAddr 过滤占位地址：节点域名
// 若被上游 DNS 回了 FakeIP，绝不能把 198.18/15 等占位段写进 obnode-direct-ip，
// 否则会被当成真实直连 IP 绕过代理。sing-box/mihomo 的 v4/v6 FakeIP 默认段均在此列。
var nodeDirectBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("fc00::/18"),
}

// usableDirectAddr 对应上游 isUsableNodeDirectAddr：跳过非法、未指定、环回、
// 组播、链路本地以及 FakeIP 占位段地址。
func usableDirectAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		return false
	}
	for _, p := range nodeDirectBlockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func lookupDirectHosts(ctx context.Context, hosts []string, servers []any) ([]string, error) {
	upstreams := resolverServers(servers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]bool{}
	cidrs := []string{}
	add := func(ip netip.Addr) {
		bits := 32
		if ip.Is6() {
			bits = 128
		}
		c := netip.PrefixFrom(ip, bits).String()
		mu.Lock()
		if !seen[c] {
			seen[c] = true
			cidrs = append(cidrs, c)
		}
		mu.Unlock()
	}
	for _, h := range hosts {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
		if host == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if len(upstreams) == 0 {
				// 没有上游:退回系统 resolver(上游 dns.lookup 同款退路),仍由 resolv.conf 决定服务器,
				// 只把底层 Dial 换成打了标记的 dialer,避免这些 UDP 查询被内核 tun 再次抓到。
				r := &net.Resolver{PreferGo: true, Dial: func(dctx context.Context, network, address string) (net.Conn, error) {
					return newDirectLookupDialer().DialContext(dctx, network, address)
				}}
				addrs, err := r.LookupNetIP(cctx, "ip", host)
				if err != nil {
					return
				}
				for _, a := range addrs {
					if usableDirectAddr(a) {
						add(a)
					}
				}
				return
			}
			var sw sync.WaitGroup
			for _, server := range upstreams {
				srv := server
				sw.Add(1)
				go func() {
					defer sw.Done()
					r := &net.Resolver{PreferGo: true, Dial: func(dctx context.Context, _, _ string) (net.Conn, error) {
						return newDirectLookupDialer().DialContext(dctx, "udp", srv)
					}}
					addrs, err := r.LookupNetIP(cctx, "ip", host)
					if err != nil {
						return
					}
					for _, a := range addrs {
						if usableDirectAddr(a) {
							add(a)
						}
					}
				}()
			}
			sw.Wait()
		}()
	}
	wg.Wait()
	sort.Strings(cidrs)
	return cidrs, nil
}

// resolverServers 把直连上游 DNS 的写法(裸 IP、ip:port、[ipv6]:port、udp://…、tcp://…)规整成
// net.Resolver.Dial 要的 host:port;带 zone 的地址(fe80::1%wan6)和不认得的写法跳过,不让它把部署搞挂。
func resolverServers(servers []any) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range servers {
		s, _ := raw.(string)
		s = strings.TrimSpace(s)
		if i := strings.Index(s, "://"); i >= 0 {
			s = s[i+3:]
			if j := strings.IndexAny(s, "/#"); j >= 0 {
				s = s[:j]
			}
		}
		if s == "" || strings.Contains(s, "%") {
			continue
		}
		if !strings.Contains(s, "]:") && strings.Count(s, ":") == 0 {
			s = net.JoinHostPort(s, "53")
		}
		host, port, err := net.SplitHostPort(s)
		if err != nil || port == "" {
			continue
		}
		if _, err := netip.ParseAddr(host); err != nil {
			continue
		}
		addr := net.JoinHostPort(host, port)
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

// 编译期确认签名与 mihomo.BuildDeps.LookupHost 一致。
var _ func(context.Context, []string, []any) ([]string, error) = lookupDirectHosts

// ResolveDirectHostCIDRs 给 sing-box 生成前解析节点/订阅域名的直连 IP(与 mihomo 路径同一套:
// mihomo.HostsOf + upstreamServersForLookup + lookupDirectHosts),结果交给 core 的 directHostCidrs。
func (g *Generator) ResolveDirectHostCIDRs(ctx context.Context, nodes, subs []any) []string {
	if g == nil || g.d.Profiles == nil {
		return nil
	}
	prof, err := g.d.Profiles.Get(ctx)
	if err != nil || prof == nil {
		return nil
	}
	if v, ok := prof["directForNodes"].(bool); ok && !v {
		return nil
	}
	toMaps := func(list []any) []map[string]any {
		out := make([]map[string]any, 0, len(list))
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	hosts := mihomo.HostsOf(toMaps(nodes), toMaps(subs))
	if len(hosts.Domains) == 0 {
		return nil
	}
	sorted := append([]string(nil), hosts.Domains...)
	sort.Strings(sorted)
	var sysDNS []any
	if g.d.SystemDNS != nil {
		for _, s := range g.d.SystemDNS() {
			sysDNS = append(sysDNS, s)
		}
	}
	servers := mihomo.UpstreamServersForLookup(ctx, g.d.Compiler, prof, sysDNS)
	cidrs, err := lookupDirectHosts(ctx, sorted, servers)
	if err != nil {
		return nil
	}
	return mihomo.FilterProfileFakeDirectCIDRs(prof, mihomo.FilterDirectCIDRs(cidrs))
}
