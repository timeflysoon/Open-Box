package mihomo

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// mihomoNodeError 是上游 mihomoProxy 的「节点「<tag>」的 <detail> 暂不支持 mihomo」错误载体。
type mihomoNodeError struct{ detail string }

func (e *mihomoNodeError) Error() string { return e.detail }

func formatNodeError(tag string, err error) string {
	if me, ok := err.(*mihomoNodeError); ok {
		return fmt.Sprintf("节点「%s」的 %s 暂不支持 mihomo", tag, me.detail)
	}
	return fmt.Sprintf("%s: %v", tag, err)
}

func jsStringAny(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return fmt.Sprint(x)
	}
}

func parseExactIntAny(v any) (int64, bool) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, false
			}
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	case float64:
		n := int64(x)
		if float64(n) != x || x > float64(1<<63-1) || x < -float64(1<<63) {
			return 0, false
		}
		return n, true
	case int:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

func parseBoolFlagAny(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "0", "false":
			return false, true
		case "1", "true":
			return true, true
		}
	case float64:
		if x == 0 {
			return false, true
		}
		if x == 1 {
			return true, true
		}
	case int:
		if x == 0 {
			return false, true
		}
		if x == 1 {
			return true, true
		}
	case int64:
		if x == 0 {
			return false, true
		}
		if x == 1 {
			return true, true
		}
	}
	return false, false
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = cloneAny(v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = cloneAny(v)
		}
		return out
	default:
		return v
	}
}

func sanitizeTLSServerNameAny(v any) string {
	s := strings.TrimSpace(jsStringAny(v))
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "[") {
		i := strings.IndexByte(s, ']')
		if i <= 1 {
			return ""
		}
		inside := strings.TrimSpace(s[1:i])
		rest := s[i+1:]
		if rest == "" {
			return inside
		}
		if !strings.HasPrefix(rest, ":") || !validPortDigits(rest[1:]) {
			return ""
		}
		return inside
	}
	if strings.Count(s, ":") == 1 {
		host, port, _ := strings.Cut(s, ":")
		if strings.ContainsAny(host, " \t\r\n") || !validPortDigits(port) {
			return ""
		}
		return strings.TrimSpace(host)
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	return s
}

func validPortDigits(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

// masqueProxy 对应上游 mihomoProxy 的 masque 分支。
func masqueProxy(node any) (map[string]any, error) {
	fields, _ := jsx.Get(node, "fields").(map[string]any)
	if fields == nil {
		fields = map[string]any{}
	}
	priv, _ := fields["private_key"].(string)
	priv = strings.TrimSpace(priv)
	pub, _ := fields["public_key"].(string)
	pub = strings.TrimSpace(pub)
	if priv == "" || pub == "" {
		return nil, &mihomoNodeError{detail: "MASQUE private-key/public-key"}
	}
	p := map[string]any{
		"name":        jsx.Get(node, "tag"),
		"type":        "masque",
		"server":      jsx.Get(node, "server"),
		"port":        jsx.Get(node, "server_port"),
		"private-key": priv,
		"public-key":  pub,
		"udp":         true,
	}
	if d, ok := jsx.Get(node, "detour").(string); ok && d != "" {
		p["dialer-proxy"] = d
	}
	network := ""
	if v, ok := fields["network"].(string); ok {
		network = strings.ToLower(strings.TrimSpace(v))
		if network != "" {
			p["network"] = network
		}
	}
	for _, key := range []string{"ip", "ipv6", "uri"} {
		if v, ok := fields[key].(string); ok {
			if v = strings.TrimSpace(v); v != "" {
				p[key] = v
			}
		}
	}
	if v, ok := fields["sni"]; ok && v != nil {
		if s := sanitizeTLSServerNameAny(v); s != "" {
			p["sni"] = s
		}
	}
	if v, ok := fields["mtu"]; ok {
		if n, ok := parseExactIntAny(v); ok && n > 0 {
			p["mtu"] = int(n)
		}
	}
	if v, ok := fields["handshake_timeout"]; ok {
		if n, ok := parseExactIntAny(v); ok && n > 0 {
			p["handshake-timeout"] = int(n)
		}
	}
	if v, ok := fields["skip_cert_verify"]; ok {
		if b, ok := parseBoolFlagAny(v); ok && b {
			p["skip-cert-verify"] = true
		}
	}
	if v, ok := fields["name_cert_verify"].(string); ok {
		if v = strings.TrimSpace(v); v != "" {
			p["name-cert-verify"] = v
		}
	}
	if v, ok := fields["congestion_controller"].(string); ok {
		if v = strings.TrimSpace(v); v != "" {
			p["congestion-controller"] = v
		}
	}
	if v, ok := fields["cwnd"]; ok {
		if n, ok := parseExactIntAny(v); ok && n > 0 {
			p["cwnd"] = int(n)
		}
	}
	if v, ok := fields["bbr_profile"].(string); ok {
		if v = strings.TrimSpace(v); v != "" {
			p["bbr-profile"] = v
		}
	}
	if v, ok := fields["ip_stack"]; ok && v != nil {
		p["ip-stack"] = cloneAny(v)
	}
	if v, ok := fields["remote_dns_resolve"]; ok {
		if b, ok := parseBoolFlagAny(v); ok && b {
			p["remote-dns-resolve"] = true
		}
	}
	if v, ok := fields["dns"]; ok {
		if list, ok := v.([]any); ok && len(list) > 0 {
			p["dns"] = cloneAny(list)
		}
	}
	if network == "h3-l4-proxy" {
		delete(p, "udp")
	} else if v, ok := fields["udp"]; ok {
		if b, ok := parseBoolFlagAny(v); ok {
			p["udp"] = b
		}
	}
	return p, nil
}
