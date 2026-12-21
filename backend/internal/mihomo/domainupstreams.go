package mihomo

import (
	"encoding/json"
	"math"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// 指定域名 DNS(档案 dns.domainUpstreams)在 Mihomo 配置里的 511 产物:
//   - nameserver-policy 新增条目,值是单元素数组(如 ["udp://8.8.8.8:53"])
//   - fake-ip-filter 新增 DOMAIN,<域名>,real-ip / DOMAIN-SUFFIX,<域名>,real-ip(real-ip 段)
//   - openbox-domain-upstreams:["DOMAIN,<域名>","DOMAIN-SUFFIX,<域名>"] 的列表
//   - 有可用条目时打开 openbox-upstream-dns
//
// 顺序(511 实测):精确域名按规则/域名出现顺序,后缀域名按「域名长度从长到短」稳定排序;
// 两类都是精确在前、后缀在后。同类型同域名只保留第一条。插入位置:DNS 重写之后、
// 本地主机名(ob-local-dns)/站点集策略之前。
// 上游 URL 按 511 的 Mihomo URL 写法:协议://主机:端口路径,DoT/DoH 主机名带
// #openbox-bootstrap=<编码后的 bootstrap URL>(未指定时用系统上游 DNS udp 53),DoH 另带 openbox-node-post=true。
type domainUpstreamEntry struct {
	Kind      string // DOMAIN / DOMAIN-SUFFIX
	Domain    string
	PolicyKey string
	URL       string
}

type domainUpstreamConfig struct {
	Entries []domainUpstreamEntry
}

func normalizeDomainUpstreamDomain(raw any, suffix bool) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".")
	if suffix {
		if strings.HasPrefix(s, "*.") {
			s = s[2:]
		} else if strings.HasPrefix(s, ".") {
			s = s[1:]
		}
		s = strings.TrimRight(s, ".")
	}
	if s == "" || strings.Contains(s, "*") || len(s) > 253 {
		return ""
	}
	return s
}

func mapNumber(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && n >= 1 && n <= 65535 {
			return int(n), true
		}
	case int:
		if n >= 1 && n <= 65535 {
			return n, true
		}
	case int64:
		if n >= 1 && n <= 65535 {
			return int(n), true
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i >= 1 && i <= 65535 {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil && i >= 1 && i <= 65535 {
			return i, true
		}
	}
	return 0, false
}

func domainUpstreamDefaultBootstrap(profile map[string]any, systemDNS []any) DNSServer {
	for _, s := range systemDNS {
		if v, ok := s.(string); ok && strings.TrimSpace(v) != "" {
			return DNSServer{Protocol: "udp", Server: strings.TrimSpace(v), Port: 53}
		}
	}
	server := "223.5.5.5"
	if dns, _ := profile["dns"].(map[string]any); dns != nil && dns["region"] == "intl" {
		server = "1.1.1.1"
	}
	return DNSServer{Protocol: "udp", Server: server, Port: 53}
}

func ruleBootstrap(rule map[string]any, profile map[string]any, systemDNS []any) *DNSServer {
	b, _ := rule["bootstrap"].(map[string]any)
	if b != nil {
		server := ""
		if s, ok := b["server"].(string); ok {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
				s = s[1 : len(s)-1]
			}
			if s != "" && s != "wan" {
				if ip, err := netip.ParseAddr(s); err == nil && !ip.IsUnspecified() {
					server = s
				}
			}
		}
		if server != "" {
			proto := "udp"
			if p, ok := b["protocol"].(string); ok && p == "tcp" {
				proto = "tcp"
			}
			port := 53
			if n, ok := mapNumber(b["port"]); ok {
				port = n
			}
			return &DNSServer{Protocol: proto, Server: server, Port: port}
		}
	}
	boot := domainUpstreamDefaultBootstrap(profile, systemDNS)
	return &boot
}

func isIPHost(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

// domainUpstreamRuleURL 按 511 的规则口算一条规则对应的 Mihomo nameserver URL。
func domainUpstreamRuleURL(rule map[string]any, profile map[string]any, systemDNS []any) (string, bool) {
	server, _ := rule["server"].(string)
	server = strings.TrimSpace(server)
	if server == "" {
		return "", false
	}
	proto, _ := rule["protocol"].(string)
	if proto == "" {
		low := strings.ToLower(server)
		switch {
		case strings.HasPrefix(low, "https://"):
			proto = "https"
		case strings.HasPrefix(low, "tls://"):
			proto = "tls"
		default:
			proto = "udp"
		}
	}
	port, hasPort := mapNumber(rule["port"])
	switch proto {
	case "https":
		u, err := url.Parse(server)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
			return "", false
		}
		host := u.Hostname()
		p := 443
		if ps := u.Port(); ps != "" {
			n, err := strconv.Atoi(ps)
			if err != nil || n < 1 || n > 65535 {
				return "", false
			}
			p = n
		}
		path := u.EscapedPath()
		if path == "" || path == "/" {
			path = "/dns-query"
		}
		s := DNSServer{Protocol: "https", Server: host, Port: p, Path: path}
		if !isIPHost(host) {
			s.Bootstrap = ruleBootstrap(rule, profile, systemDNS)
		}
		return ServerURLs([]DNSServer{s}, URLOptions{})[0], true
	case "tls":
		host := server
		p := 853
		if hasPort {
			p = port
		}
		explicitPort := false
		if strings.HasPrefix(strings.ToLower(server), "tls://") {
			u, err := url.Parse(server)
			if err != nil || !strings.EqualFold(u.Scheme, "tls") || u.Hostname() == "" {
				return "", false
			}
			host = u.Hostname()
			if ps := u.Port(); ps != "" {
				n, err := strconv.Atoi(ps)
				if err != nil || n < 1 || n > 65535 {
					return "", false
				}
				p = n
				explicitPort = true
			}
		}
		if !explicitPort && !hasPort {
			p = 853
		}
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		if host == "" {
			return "", false
		}
		s := DNSServer{Protocol: "tls", Server: host, Port: p}
		if !isIPHost(host) {
			s.Bootstrap = ruleBootstrap(rule, profile, systemDNS)
		}
		return ServerURLs([]DNSServer{s}, URLOptions{})[0], true
	case "udp", "tcp":
		host := strings.TrimSuffix(strings.TrimPrefix(server, "["), "]")
		p := 53
		if hasPort {
			p = port
		}
		return ServerURLs([]DNSServer{{Protocol: proto, Server: host, Port: p}}, URLOptions{})[0], true
	default:
		// 未识别的协议串按 udp 处理(与 core 的 dnsProtocolOr 回退一致)
		host := strings.TrimSuffix(strings.TrimPrefix(server, "["), "]")
		p := 53
		if hasPort {
			p = port
		}
		return ServerURLs([]DNSServer{{Protocol: "udp", Server: host, Port: p}}, URLOptions{})[0], true
	}
}

// collectDomainUpstreams 读取档案并算出全部 511 产物条目(已去重、已排序)。
func collectDomainUpstreams(profile map[string]any, systemDNS []any) domainUpstreamConfig {
	out := domainUpstreamConfig{Entries: []domainUpstreamEntry{}}
	dns, _ := profile["dns"].(map[string]any)
	if dns == nil {
		return out
	}
	du, _ := dns["domainUpstreams"].(map[string]any)
	if du == nil {
		return out
	}
	if on, ok := du["enabled"].(bool); ok && !on {
		return out
	}
	rules, _ := du["rules"].([]any)
	var exact, suffix []domainUpstreamEntry
	seen := map[string]bool{}
	for _, raw := range rules {
		r, _ := raw.(map[string]any)
		if r == nil {
			continue
		}
		if on, ok := r["enabled"].(bool); ok && !on {
			continue
		}
		matchType, _ := r["matchType"].(string)
		mtSuffix := matchType == "domainSuffix"
		rawDomains, _ := r["domains"].([]any)
		domains := make([]string, 0, len(rawDomains))
		localSeen := map[string]bool{}
		for _, d := range rawDomains {
			h := normalizeDomainUpstreamDomain(d, mtSuffix)
			if h == "" || localSeen[h] {
				continue
			}
			localSeen[h] = true
			domains = append(domains, h)
		}
		if len(domains) == 0 {
			continue
		}
		upURL, ok := domainUpstreamRuleURL(r, profile, systemDNS)
		if !ok {
			continue
		}
		kind, keyPrefix := "DOMAIN", ""
		if mtSuffix {
			kind, keyPrefix = "DOMAIN-SUFFIX", "+."
		}
		for _, d := range domains {
			key := kind + "\x00" + d
			if seen[key] {
				continue
			}
			seen[key] = true
			e := domainUpstreamEntry{Kind: kind, Domain: d, PolicyKey: keyPrefix + d, URL: upURL}
			if mtSuffix {
				suffix = append(suffix, e)
			} else {
				exact = append(exact, e)
			}
		}
	}
	sort.SliceStable(suffix, func(i, j int) bool { return len(suffix[i].Domain) > len(suffix[j].Domain) })
	out.Entries = append(exact, suffix...)
	return out
}
