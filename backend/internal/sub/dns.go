package sub

import (
	"net"
	"regexp"
	"strconv"
	"strings"
)

// 订阅原文里自带的「解析节点域名的 DNS」地址。
//
// 面板上的「订阅 DNS 解析」就是这一类地址;上游把它从配置里读出来预填给用户,响应字段叫
// detectedNodeDns。名字里的 detected 是「从订阅里读到的」,不是去网络上探测 —— 这里只负责把
// 原文里的地址取出来,能不能用(本机 / 内网 / 乱写)由上层 internal/subs 规整时判。

var clashDNSMarker = regexp.MustCompile(`(?m)^dns\s*:`)

// extractDNSSection 从整份 Clash 配置里切出顶层 dns 段。
// 边界规则与 extractProxiesSection 一致:缩进的、注释、序列项、闭合括号都算这一段,
// 遇到下一个不缩进的顶层键结束。
func extractDNSSection(text string) string {
	return extractTopSection(text, clashDNSMarker)
}

func extractTopSection(text string, marker *regexp.Regexp) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, l := range lines {
		if marker.MatchString(strings.TrimRight(l, "\r")) {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\r")
		if l == "" {
			continue
		}
		switch l[0] {
		case ' ', '\t', '#', '-', ']', '}':
			continue
		}
		end = i
		break
	}
	return strings.Join(lines[start:end], "\n")
}

// clashDNSHints 取 Clash / Mihomo 配置里能用来解析节点域名的 DNS 地址,按优先顺序。
//
// 三组都收,顺序和 mihomo 的语义对应:
//
//	proxy-server-nameserver  解析代理服务器(节点)域名专用 —— 就是「节点 DNS」本身
//	default-nameserver       解析上面那些 DNS 服务器自己域名用的 bootstrap
//	nameserver               全局 DNS,最后的候选
//
// 上层挑第一个可用的当地址;bootstrap 也从这份列表里找(DoH 的 host 是域名时必须有它才存得下)。
func clashDNSHints(text string) []string {
	sec := extractDNSSection(text)
	if sec == "" {
		return nil
	}
	v, err := parseYAML(sec)
	if err != nil {
		return nil
	}
	top, _ := v.(map[string]any)
	dns, _ := top["dns"].(map[string]any)
	if dns == nil {
		return nil
	}
	if v, ok := cbool(dns, "enable"); ok && !v {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	// 511:URL 候选只取 proxy-server-nameserver;default-nameserver 只在有 proxy-server-nameserver 时作为 bootstrap 候选。
	// 标量字符串不按逗号拆(整串交给 normalize 校验)。
	for _, addr := range dnsHintList(dns, "proxy-server-nameserver") {
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	if len(out) > 0 {
		for _, addr := range dnsHintList(dns, "default-nameserver") {
			if !seen[addr] {
				seen[addr] = true
				out = append(out, addr)
			}
		}
	}
	return out
}

func dnsHintList(m map[string]any, key string) []string {
	var out []string
	switch v := m[key].(type) {
	case []any:
		for _, e := range v {
			switch x := e.(type) {
			case string:
				if s := strings.TrimSpace(x); s != "" {
					out = append(out, s)
				}
			case yamlNumber:
				if s := strings.TrimSpace(string(x)); s != "" {
					out = append(out, s)
				}
			}
		}
	case string:
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	case yamlNumber:
		if s := strings.TrimSpace(string(v)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// singboxDNSHints 取 sing-box 配置 dns.servers 里的地址。
//
// 两种写法都认:老的 address:"https://1.1.1.1/dns-query";1.12 起的 type + server (+ server_port / path)。
// 带 detour 的排前面 —— 那几条是「走代理去解析」的,和 mihomo 的 proxy-server-nameserver 同义,
// 正是节点域名该用的那一类;其余(直连 / 系统)只作兜底。
func singboxDNSHints(top map[string]any) []string {
	dns, _ := top["dns"].(map[string]any)
	if dns == nil {
		return nil
	}
	servers, _ := dns["servers"].([]any)
	var direct, proxied []string
	for _, it := range servers {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		addr := ""
		if s, _ := m["address"].(string); strings.TrimSpace(s) != "" {
			addr = strings.TrimSpace(s)
		} else {
			typ, _ := m["type"].(string)
			server, _ := m["server"].(string)
			server = strings.TrimSpace(server)
			if server == "" {
				continue
			}
			port := 0
			if pf, ok := m["server_port"].(float64); ok {
				port = int(pf)
			}
			switch strings.ToLower(strings.TrimSpace(typ)) {
			case "https":
				path, _ := m["path"].(string)
				if strings.TrimSpace(path) == "" {
					path = "/dns-query"
				}
				addr = "https://" + joinHostPortIfAny(server, port) + path
			case "tls":
				addr = "tls://" + joinHostPortIfAny(server, port)
			case "udp", "tcp":
				addr = strings.ToLower(strings.TrimSpace(typ)) + "://" + joinHostPortIfAny(server, port)
			default:
				continue
			}
		}
		if !dnsAddrSchemaOK(addr) {
			continue
		}
		if detour, _ := m["detour"].(string); strings.TrimSpace(detour) != "" {
			proxied = append(proxied, addr)
		} else {
			direct = append(direct, addr)
		}
	}
	return append(proxied, direct...)
}

// joinHostPortIfAny 拼 host[:port];没给端口就原样返回(让上层按 scheme 决定默认端口)。
func joinHostPortIfAny(host string, port int) string {
	if port < 1 || port > 65535 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// dnsAddrSchemaOK 粗筛一遍 scheme:这里只收面板 nodeDns 认的四种,别的(quic://、dhcp://)留着也没用。
// 不带 scheme 的(老写法 address: "223.5.5.5")放行,由上层按 IP 判断。
func dnsAddrSchemaOK(addr string) bool {
	i := strings.Index(addr, "://")
	if i <= 0 {
		return !strings.Contains(addr, "://")
	}
	switch strings.ToLower(addr[:i]) {
	case "https", "tls", "tcp", "udp":
		return true
	}
	return false
}
