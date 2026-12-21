package profile

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// normalizeDNSUpstreamPatch 对齐 511 的 DNS 上游补丁规整:
// direct / proxy / 两侧 extras / domainUpstreams.rules 里的 tls://host[:port] 在协议缺省、
// 空、null 或 tls 时换算成 server=host、protocol=tls、port=地址内嵌端口(否则补丁显式端口,再否则 853)。
// 显式写了其它协议的 tls:// 不动,留给后面的协议校验报错。
func normalizeDNSUpstreamPatch(dns map[string]any) map[string]any {
	out := Clone(dns).(map[string]any)
	for _, side := range []string{"direct", "proxy"} {
		out = normalizeDNSEndpointMap(out, side, side+"Protocol", side+"Port")
		if extras, ok := out[side+"Extras"].([]any); ok {
			list := make([]any, len(extras))
			for i, it := range extras {
				if m, ok := it.(map[string]any); ok {
					list[i] = normalizeDNSEndpointMap(m, "server", "protocol", "port")
				} else {
					list[i] = it
				}
			}
			out[side+"Extras"] = list
		}
	}
	if du, ok := out["domainUpstreams"].(map[string]any); ok {
		if rules, ok := du["rules"].([]any); ok {
			list := make([]any, len(rules))
			for i, it := range rules {
				if m, ok := it.(map[string]any); ok {
					list[i] = normalizeDNSEndpointMap(m, "server", "protocol", "port")
				} else {
					list[i] = it
				}
			}
			du["rules"] = list
		}
	}
	return out
}

func normalizeDNSEndpointMap(m map[string]any, serverKey, protoKey, portKey string) map[string]any {
	raw, ok := m[serverKey].(string)
	if !ok {
		return m
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 6 || !strings.EqualFold(trimmed[:6], "tls://") {
		return m
	}
	if pv, has := m[protoKey]; has && pv != nil {
		s, isStr := pv.(string)
		if !isStr || (s != "" && s != "tls") {
			return m
		}
	}
	host, embedPort, ok := parseTLSUpstreamURL(raw)
	if !ok {
		return m
	}
	cp := Clone(m).(map[string]any)
	cp[serverKey] = host
	cp[protoKey] = "tls"
	if embedPort > 0 {
		cp[portKey] = float64(embedPort)
	} else if pv, has := m[portKey]; has && pv != nil {
		if n, ok := dnsPortNumber(pv); ok {
			cp[portKey] = float64(n)
		}
		// 显式但非法的端口保留原值,让校验按 511 的端口错误报出来
	} else {
		cp[portKey] = float64(853)
	}
	return cp
}

func parseTLSUpstreamURL(raw string) (string, int, bool) {
	ts := strings.TrimSpace(raw)
	u, err := url.Parse(ts)
	if err != nil || !strings.EqualFold(u.Scheme, "tls") || u.Opaque != "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", 0, false
	}
	if u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return "", 0, false
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return "", 0, false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", 0, false
		}
		return strings.ToLower(host), n, true
	}
	return strings.ToLower(host), 0, true
}

func dnsPortNumber(v any) (int, bool) {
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
	}
	return 0, false
}
