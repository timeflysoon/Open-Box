package sub

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	masqueBase64Re = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)
	masqueStackKey = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	masqueDigitsRe = regexp.MustCompile(`^\d+$`)
)

func masqueAnyString(v any) string {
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
	case yamlNumber:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func masqueTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f != 0
		}
		return s != "" && s != "0"
	default:
		return true
	}
}

func masqueAlias(m map[string]any, first, second string) (any, bool) {
	if v, ok := m[first]; ok && masqueTruthy(v) {
		return v, true
	}
	if v, ok := m[second]; ok {
		return v, true
	}
	return nil, false
}

func parseExactIntValue(v any) (int, bool) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if !masqueDigitsRe.MatchString(s) {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, false
		}
		return n, true
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if masqueDigitsRe.MatchString(s) {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n > int64(^uint(0)>>1) || n < -int64(^uint(0)>>1)-1 {
				return 0, false
			}
			return int(n), true
		}
		if n, err := strconv.ParseInt(s, 0, 64); err == nil {
			if n > int64(^uint(0)>>1) || n < -int64(^uint(0)>>1)-1 {
				return 0, false
			}
			return int(n), true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f == float64(int64(f)) {
			n := int64(f)
			if float64(n) == f && n <= int64(^uint(0)>>1) && n >= -int64(^uint(0)>>1)-1 {
				return int(n), true
			}
		}
		return 0, false
	case int:
		return x, true
	case int64:
		if x > int64(^uint(0)>>1) || x < -int64(^uint(0)>>1)-1 {
			return 0, false
		}
		return int(x), true
	case float64:
		n := int64(x)
		if float64(n) != x || x > float64(int64(^uint(0)>>1)) || x < float64(-int64(^uint(0)>>1)-1) {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}

func parseBoolFlagValue(v any) (bool, bool) {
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
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			if n == 0 {
				return false, true
			}
			if n == 1 {
				return true, true
			}
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			if f == 0 {
				return false, true
			}
			if f == 1 {
				return true, true
			}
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
	case float64:
		if x == 0 {
			return false, true
		}
		if x == 1 {
			return true, true
		}
	}
	return false, false
}

func isValidStdBase64(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s)%4 != 0 || !masqueBase64Re.MatchString(s) {
		return false
	}
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) > 0
}

func masqueMihomoErrorf(format string, args ...any) error {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	msg := fmt.Sprintf("proxy 0: "+format, args...)
	return fmt.Errorf("time=%q level=error msg=%q", ts, msg)
}

func validateMasqueIP(s string, wantV6 bool) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	var addr netip.Addr
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return "", false
		}
		addr = p.Addr()
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return "", false
		}
		addr = a
	}
	if wantV6 {
		if !addr.Is6() || addr.Is4() {
			return "", false
		}
	} else if !addr.Is4() {
		return "", false
	}
	return s, true
}

func parseMasqueDNS(v any) ([]any, bool) {
	out := []any{}
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s != "" {
			out = append(out, s)
		}
		return out, true
	case []string:
		for _, e := range x {
			if s := strings.TrimSpace(e); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []any:
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

func sanitizeMasqueIPStackValue(v any, depth int) (any, bool) {
	if depth > 4 {
		return nil, false
	}
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		if strings.ContainsAny(x, "\r\n\x00") {
			return nil, false
		}
		return strings.TrimSpace(x), true
	case bool:
		return x, true
	case int:
		return x, true
	case int64:
		return x, true
	case float64:
		return x, true
	case yamlNumber:
		return x, true
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			s, ok := sanitizeMasqueIPStackValue(e, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			key := strings.TrimSpace(k)
			if key == "" || !masqueStackKey.MatchString(key) {
				return nil, false
			}
			lower := strings.ToLower(key)
			if lower == "__proto__" || lower == "constructor" || lower == "prototype" {
				return nil, false
			}
			s, ok := sanitizeMasqueIPStackValue(val, depth+1)
			if !ok {
				return nil, false
			}
			if s == nil {
				continue
			}
			out[lower] = s
		}
		return out, true
	}
	return nil, false
}

func sanitizeMasqueIPStack(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		if strings.ContainsAny(x, "\r\n\x00") {
			return nil, false
		}
		s := strings.TrimSpace(x)
		if s == "" {
			return nil, true
		}
		return s, true
	case map[string]any:
		out, ok := sanitizeMasqueIPStackValue(x, 0)
		if !ok {
			return nil, false
		}
		if out == nil {
			return map[string]any{}, true
		}
		return out, true
	}
	return nil, false
}

// validateMasqueIPStackRuntime 对齐上游 mihomoProxy 转换 ip-stack 时的校验:
// 非空字符串按 mapstructure 报 expected a map; map 里的 mode 只接受
// auto/gvisor/mips(大小写不敏感、空值跳过),错误为 mihomo 日志形态。
func validateMasqueIPStackRuntime(v any) error {
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			return masqueMihomoErrorf("'ip-stack' expected a map, got 'string'")
		}
		return nil
	case map[string]any:
		mode, ok := x["mode"]
		if !ok || mode == nil {
			return nil
		}
		switch mv := mode.(type) {
		case string:
			s := strings.ToLower(strings.TrimSpace(mv))
			if s == "" || s == "auto" || s == "gvisor" || s == "mips" {
				return nil
			}
			return masqueMihomoErrorf("invalid IP stack mode %q; expected auto, gvisor, or mips", s)
		case bool:
			return masqueMihomoErrorf("'ip-stack.mode' expected type 'string', got unconvertible type 'bool'")
		case yamlNumber:
			s := strings.ToLower(strings.TrimSpace(string(mv)))
			return masqueMihomoErrorf("invalid IP stack mode %q; expected auto, gvisor, or mips", s)
		case int, int64, float64:
			s := strings.ToLower(strings.TrimSpace(fmt.Sprint(mv)))
			return masqueMihomoErrorf("invalid IP stack mode %q; expected auto, gvisor, or mips", s)
		default:
			return masqueMihomoErrorf("'ip-stack.mode' expected type 'string', got unconvertible type '%T'", mv)
		}
	}
	return nil
}

// SanitizeTLSServerName 对齐上游 engine.SanitizeTLSServerName 的常用形态：
// 去掉首尾空白，支持 `[IPv6]` / `host:port`（端口 1..65535），含空白字符时返回空。
func SanitizeTLSServerName(v any) string {
	s := strings.TrimSpace(masqueAnyString(v))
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
		if !strings.HasPrefix(rest, ":") || !masquePortDigits(rest[1:]) {
			return ""
		}
		return inside
	}
	if strings.Count(s, ":") == 1 {
		host, port, _ := strings.Cut(s, ":")
		if strings.ContainsAny(host, " \t\r\n") || !masquePortDigits(port) {
			return ""
		}
		return strings.TrimSpace(host)
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	return s
}

func masquePortDigits(s string) bool {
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

// clashMasque 解析 Clash 的 type: masque 节点，字段名与校验对齐上游 v0.1.520+。
func clashMasque(m map[string]any) (map[string]any, error) {
	priv, _ := m["private-key"].(string)
	priv = strings.TrimSpace(priv)
	if !isValidStdBase64(priv) {
		return nil, fmt.Errorf("masque requires valid base64 private-key")
	}
	pub, _ := m["public-key"].(string)
	pub = strings.TrimSpace(pub)
	if !isValidStdBase64(pub) {
		return nil, fmt.Errorf("masque requires valid base64 public-key")
	}
	f := map[string]any{"private_key": priv, "public_key": pub}

	network := ""
	if s, ok := m["network"].(string); ok {
		network = strings.ToLower(strings.TrimSpace(s))
	}
	if network != "" {
		if network != "h3-l4proxy" {
			return nil, fmt.Errorf("invalid masque network")
		}
		f["network"] = network
	}

	ip := ""
	if s, ok := m["ip"].(string); ok {
		if v, ok := validateMasqueIP(s, false); ok {
			ip = v
			f["ip"] = v
		} else if strings.TrimSpace(s) != "" {
			return nil, fmt.Errorf("invalid masque ip")
		}
	}
	ipv6 := ""
	if s, ok := m["ipv6"].(string); ok {
		if v, ok := validateMasqueIP(s, true); ok {
			ipv6 = v
			f["ipv6"] = v
		} else if strings.TrimSpace(s) != "" {
			return nil, fmt.Errorf("invalid masque ipv6")
		}
	}
	if network != "h3-l4proxy" && ip == "" && ipv6 == "" {
		return nil, fmt.Errorf("masque requires ip or ipv6")
	}

	if s, ok := m["uri"].(string); ok {
		if s = strings.TrimSpace(s); s != "" {
			f["uri"] = s
		}
	}
	if v, ok := m["sni"]; ok && v != nil {
		if s := SanitizeTLSServerName(v); s != "" {
			f["sni"] = s
		}
	}
	if v, ok := m["mtu"]; ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			n, ok := parseExactIntValue(v)
			if !ok || n <= 0 {
				return nil, fmt.Errorf("invalid masque mtu")
			}
			f["mtu"] = n
		}
	}
	if v, ok := m["udp"]; ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			b, ok := parseBoolFlagValue(v)
			if !ok {
				return nil, fmt.Errorf("invalid masque udp")
			}
			f["udp"] = b
		}
	}
	if v, ok := masqueAlias(m, "handshake-timeout", "handshake_timeout"); ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			n, ok := parseExactIntValue(v)
			if !ok || n < 0 {
				return nil, fmt.Errorf("invalid masque handshake-timeout")
			}
			f["handshake_timeout"] = n
		}
	}
	if v, ok := masqueAlias(m, "skip-cert-verify", "skip_cert_verify"); ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			b, ok := parseBoolFlagValue(v)
			if !ok {
				return nil, fmt.Errorf("invalid masque skip-cert-verify")
			}
			f["skip_cert_verify"] = b
		}
	}
	if v, ok := masqueAlias(m, "name-cert-verify", "name_cert_verify"); ok && v != nil {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				f["name_cert_verify"] = s
			}
		}
	}
	if v, ok := masqueAlias(m, "congestion-controller", "congestion_controller"); ok && v != nil {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				f["congestion_controller"] = s
			}
		}
	}
	if v, ok := m["cwnd"]; ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			n, ok := parseExactIntValue(v)
			if !ok || n < 0 {
				return nil, fmt.Errorf("invalid masque cwnd")
			}
			f["cwnd"] = n
		}
	}
	if v, ok := masqueAlias(m, "bbr-profile", "bbr_profile"); ok && v != nil {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				f["bbr_profile"] = s
			}
		}
	}
	if v, ok := masqueAlias(m, "ip-stack", "ip_stack"); ok && v != nil {
		out, ok := sanitizeMasqueIPStack(v)
		if !ok {
			return nil, fmt.Errorf("invalid masque ip-stack")
		}
		if out != nil {
			f["ip_stack"] = out
		}
	}
	if v, ok := masqueAlias(m, "remote-dns-resolve", "remote_dns_resolve"); ok && v != nil {
		if strings.TrimSpace(masqueAnyString(v)) != "" {
			b, ok := parseBoolFlagValue(v)
			if !ok {
				return nil, fmt.Errorf("invalid masque remote-dns-resolve")
			}
			f["remote_dns_resolve"] = b
		}
	}
	if v, ok := m["dns"]; ok && v != nil {
		out, ok := parseMasqueDNS(v)
		if !ok {
			return nil, fmt.Errorf("invalid masque dns")
		}
		if len(out) > 0 {
			f["dns"] = out
		}
	}
	if v, ok := f["ip_stack"]; ok {
		if err := validateMasqueIPStackRuntime(v); err != nil {
			return nil, err
		}
	}
	privBytes, err := base64.StdEncoding.DecodeString(priv)
	if err != nil {
		return nil, fmt.Errorf("masque requires valid base64 private-key")
	}
	if _, err := x509.ParseECPrivateKey(privBytes); err != nil {
		return nil, masqueMihomoErrorf("failed to parse private key: %v", err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pub)
	if err != nil {
		return nil, fmt.Errorf("masque requires valid base64 public-key")
	}
	pubAny, err := x509.ParsePKIXPublicKey(pubBytes)
	if err != nil {
		return nil, masqueMihomoErrorf("failed to parse public key: %v", err)
	}
	if _, ok := pubAny.(*ecdsa.PublicKey); !ok {
		return nil, masqueMihomoErrorf("failed to assert public key as ECDSA")
	}
	return f, nil
}
