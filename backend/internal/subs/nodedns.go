package subs

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// 从订阅原文自带的解析器地址里,挑一个能用的预填给用户(上游 detectedNodeDns)。
//
// 挑出来的值必须自己能通过 validateNodeDNS —— 预填一个存不下去的值,用户点保存就吃一条错误,
// 比不填还差。所以:
//   - 地址本身是 IP 的(https://1.1.1.1/dns-query、tls://8.8.8.8:853、223.5.5.5)直接用;
//   - DoH / DoT 的 host 是域名时,必须从同一份配置里再找一个明文 IP 当 bootstrap,
//     找不到就不填(这条是 validateNodeDNS 的硬要求);
//   - 本机 / 内网 / 链路本地 / 组播地址一律不要:把它们填进去,节点域名的解析会落到
//     路由器自己的 dnsmasq 上,等于没配。

// DetectNodeDNS 返回面板 nodeDns 结构({url[, bootstrap]});没有可用的返回 nil。
func DetectNodeDNS(hints []string) map[string]any {
	boot := ""
	for _, h := range hints {
		if ip, ok := plainDNSIP(h); ok {
			boot = ip
			break
		}
	}
	for _, h := range hints {
		addr, isIP, ok := normalizeDNSServer(h)
		if !ok {
			continue
		}
		if isIP {
			return map[string]any{"url": addr}
		}
		if boot == "" {
			boot = "223.5.5.5"
		}
		return map[string]any{"url": addr, "bootstrap": boot}
	}
	return nil
}

// plainDNSIP 认「纯 IP」或「IP:端口」这两种写法,返回其中的 IP(给 bootstrap 用)。
func plainDNSIP(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") {
		return "", false
	}
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = strings.Trim(s, "[]")
	}
	ip := net.ParseIP(host)
	if ip == nil || !usableDNSIP(ip) {
		return "", false
	}
	return ip.String(), true
}

// normalizeDNSServer 把一条候选地址规整成面板认的写法。
// isIP 表示这台的 host 就是 IP(不需要 bootstrap)。
func normalizeDNSServer(raw string) (addr string, isIP bool, ok bool) {
	s := strings.TrimSpace(raw)
	// mihomo 允许在地址后面挂策略(#proxy / #h3 / #direct),提取时剥掉
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if s == "" {
		return "", false, false
	}
	if !strings.Contains(s, "://") {
		// 纯地址:1.1.1.1 / 1.1.1.1:53 / [2001:db8::1]:53
		host, port := splitHostPortLoose(s)
		ip := net.ParseIP(host)
		if ip == nil || !usableDNSIP(ip) {
			return "", false, false
		}
		// 511 detectedNodeDns 对默认端口不补 :53(实测 .5: udp://223.5.5.5)
		if port == 0 {
			return "udp://" + ip.String(), true, true
		}
		return "udp://" + net.JoinHostPort(ip.String(), strconv.Itoa(port)), true, true
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", false, false
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	ip := net.ParseIP(host)
	port := u.Port()
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", false, false
		}
	}
	normURL := func(defPort string, wantPath bool) string {
		hostNorm := host
		if ip != nil {
			hostNorm = ip.String()
		} else {
			hostNorm = strings.ToLower(strings.TrimSuffix(host, "."))
		}
		if port != "" && port != defPort {
			u.Host = net.JoinHostPort(hostNorm, port)
		} else if strings.Contains(hostNorm, ":") {
			u.Host = "[" + hostNorm + "]"
		} else {
			u.Host = hostNorm
		}
		u.Scheme = scheme
		if wantPath && (u.Path == "" || u.Path == "/") {
			u.Path = "/dns-query"
		}
		if !wantPath && u.Path == "/" {
			u.Path = ""
		}
		return u.String()
	}
	switch scheme {
	case "https", "tls":
		if ip != nil {
			if !usableDNSIP(ip) {
				return "", false, false
			}
			return normURL(map[string]string{"https": "443", "tls": "853"}[scheme], scheme == "https"), true, true
		}
		if !usableDNSHost(host) {
			return "", false, false
		}
		return normURL(map[string]string{"https": "443", "tls": "853"}[scheme], scheme == "https"), false, true
	case "tcp", "udp":
		// 面板这两类只认 IP(见 validateNodeDNS)
		if ip == nil || !usableDNSIP(ip) {
			return "", false, false
		}
		if port == "" || port == "53" {
			return scheme + "://" + ip.String(), true, true
		}
		return scheme + "://" + net.JoinHostPort(ip.String(), port), true, true
	}
	return "", false, false
}

// usableDNSIP 排除本机 / 内网 / 链路本地 / 组播 / 未指定地址。
func usableDNSIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return true
}

// usableDNSHost 只认能上公网的域名;localhost、单段名字(dnsmasq / system)和 .local 都不要。
func usableDNSHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || h == "localhost" || !strings.Contains(h, ".") {
		return false
	}
	if strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".localhost") {
		return false
	}
	return len(h) <= 253
}

// splitHostPortLoose 拆 host[:port],不带端口时 port 为 0。
func splitHostPortLoose(s string) (string, int) {
	if h, p, err := net.SplitHostPort(s); err == nil {
		if n, e := strconv.Atoi(p); e == nil && n >= 1 && n <= 65535 {
			return h, n
		}
		return h, 0
	}
	return strings.Trim(s, "[]"), 0
}
