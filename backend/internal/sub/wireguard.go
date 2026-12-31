package sub

import (
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// parseWireguard 解析 WireGuard 分享链接(wireguard:// 或 wg://)。
// 对应上游 520 engine.parseShare 的 wireguard 分支:
//   - 私钥取最后一个 @ 之前的部分,unescape + TrimSpace,必填;
//   - 主机端口取 @ 之后到第一个 / 之前,端口必填且 1..65535;
//   - query key 先 TrimSpace 再转小写,同名多值保留;
//   - 公钥别名 publickey/public_key/public-key/peer_public_key,取首个非空值,必填;
//   - 本地地址别名 address/ip/local_address/local-address/ipv6,逗号分隔、netip 校验、去重保序;
//   - PSK 别名 presharedkey/pre_shared_key/pre-shared-key/psk,取首个非空值,可选;
//   - mtu 只接受精确正整数,非法值忽略;
//   - tag 依次取 fragment、query remarks、query remark,空则交给 newNode 回退 server:port。
func parseWireguard(raw string) (*Node, error) {
	i := strings.Index(raw, "://")
	if i < 0 {
		return nil, fmt.Errorf("不是链接")
	}
	body := raw[i+3:]

	fragment := ""
	if j := strings.Index(body, "#"); j >= 0 {
		fragment = body[j+1:]
		body = body[:j]
	}
	query := url.Values{}
	if j := strings.Index(body, "?"); j >= 0 {
		// url.ParseQuery 出错时仍返回已解析的部分,与上游 net/url.parseQuery 一致。
		query, _ = url.ParseQuery(body[j+1:])
		body = body[:j]
	}

	at := strings.LastIndex(body, "@")
	if at <= 0 {
		return nil, fmt.Errorf("缺少私钥")
	}
	privRaw := body[:at]
	hostPart := body[at+1:]
	if j := strings.Index(hostPart, "/"); j >= 0 {
		hostPart = hostPart[:j]
	}
	priv := privRaw
	if u, err := url.PathUnescape(privRaw); err == nil {
		priv = u
	}
	priv = strings.TrimSpace(priv)
	if priv == "" {
		return nil, fmt.Errorf("缺少私钥")
	}
	server, port, err := parseWireguardHostPort(hostPart)
	if err != nil {
		return nil, err
	}

	lower := map[string][]string{}
	for k, vals := range query {
		lk := strings.ToLower(strings.TrimSpace(k))
		lower[lk] = append(lower[lk], vals...)
	}

	pub := firstQueryValue(lower, "publickey", "public_key", "public-key", "peer_public_key")
	pub = strings.ReplaceAll(pub, " ", "+")
	if pub == "" {
		return nil, fmt.Errorf("缺少公钥")
	}

	fields := map[string]any{
		"private_key":     priv,
		"peer_public_key": pub,
	}
	addrs := []any{}
	seen := map[string]bool{}
	for _, key := range []string{"address", "ip", "local_address", "local-address", "ipv6"} {
		for _, val := range lower[key] {
			for _, part := range strings.Split(val, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if strings.Contains(part, "/") {
					if _, err := netip.ParsePrefix(part); err != nil {
						return nil, fmt.Errorf("本地地址不合法:%s", part)
					}
				} else if _, err := netip.ParseAddr(part); err != nil {
					return nil, fmt.Errorf("本地地址不合法:%s", part)
				}
				if seen[part] {
					continue
				}
				seen[part] = true
				addrs = append(addrs, part)
			}
		}
	}
	fields["local_address"] = addrs

	if psk := firstQueryValue(lower, "presharedkey", "pre_shared_key", "pre-shared-key", "psk"); psk != "" {
		fields["pre_shared_key"] = strings.ReplaceAll(psk, " ", "+")
	}
	if vals := lower["mtu"]; len(vals) > 0 {
		for _, v := range vals {
			s := strings.TrimSpace(v)
			if s == "" {
				continue
			}
			if n, ok := parseWireguardMTU(s); ok {
				fields["mtu"] = n
			}
			break
		}
	}
	if n, ok := firstPositiveUint16(lower, "workers"); ok {
		fields["workers"] = n
	}
	if n, ok := firstPositiveUint16(lower, "persistent-keepalive", "persistent_keepalive", "keepalive", "persistent_keepalive_interval"); ok {
		fields["persistent_keepalive_interval"] = n
	}
	if vals := firstQueryValue(lower, "reserved"); vals != "" {
		if reserved, ok := parseWireguardReserved(vals); ok {
			fields["reserved"] = reserved
		}
	}

	tag := fragment
	if u, err := url.PathUnescape(fragment); err == nil {
		tag = u
	}
	tag = strings.TrimSpace(tag)
	if tag == "" {
		for _, key := range []string{"remarks", "remark"} {
			vals := query[key]
			if len(vals) == 0 {
				continue
			}
			if s := strings.TrimSpace(vals[0]); s != "" {
				tag = s
				break
			}
		}
	}
	return newNode("wireguard", tag, server, port, fields), nil
}

func firstQueryValue(q map[string][]string, keys ...string) string {
	for _, k := range keys {
		for _, v := range q[k] {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func parseWireguardHostPort(s string) (string, int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, fmt.Errorf("缺少服务器地址")
	}
	host, portText := s, ""
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end < 0 {
			return "", 0, fmt.Errorf("地址格式不对")
		}
		host = s[1:end]
		rest := s[end+1:]
		if strings.HasPrefix(rest, ":") {
			portText = rest[1:]
		} else if rest != "" {
			return "", 0, fmt.Errorf("地址格式不对")
		}
	} else {
		idx := strings.LastIndex(s, ":")
		if idx < 0 {
			return "", 0, fmt.Errorf("缺少端口")
		}
		host, portText = s[:idx], s[idx+1:]
	}
	host = strings.TrimSpace(host)
	portText = strings.TrimSpace(portText)
	if host == "" {
		return "", 0, fmt.Errorf("缺少服务器地址")
	}
	if portText == "" {
		return "", 0, fmt.Errorf("缺少端口")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("端口不合法:%q", portText)
	}
	return host, port, nil
}

// parseWireguardMTU 对应上游 parseShare 的 MTU 取值:TrimSpace 后只接受纯数字正整数。
func parseWireguardMTU(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// positiveInt 取精确正整数:整数类型、整数值浮点数、整数字符串(含 YAML 数字)。
// 非数字、小数、0、负数都返回 false。
func positiveInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		if x > 0 {
			return x, true
		}
	case int64:
		if x > 0 && x <= int64(^uint(0)>>1) {
			return int(x), true
		}
	case float64:
		if x > 0 && x == math.Trunc(x) && x <= float64(1<<53) {
			return int(x), true
		}
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && f <= float64(1<<53) && f == math.Trunc(f) {
			return int(f), true
		}
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if s == "" {
			return 0, false
		}
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && f <= float64(1<<53) && f == math.Trunc(f) {
			return int(f), true
		}
	}
	return 0, false
}

func firstPositiveUint16(q map[string][]string, keys ...string) (int, bool) {
	for _, k := range keys {
		for _, raw := range q[k] {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err == nil && n > 0 && n <= 65535 {
				return n, true
			}
		}
	}
	return 0, false
}

func parseWireguardReserved(raw string) ([]int, bool) {
	parts := strings.Split(raw, ",")
	if len(parts) != 3 {
		return nil, false
	}
	out := make([]int, 0, 3)
	for _, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 0 || n > 255 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}
