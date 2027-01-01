package sub

import (
	"fmt"
	"strconv"
	"strings"
)

// 530 新增的 Clash 节点协议:naive / sudoku / mieru。
// 字段名沿用上游解析后存下来的 snake_case;校验错误文案也与 530 保持一致。

func xScalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x), true
	case yamlNumber:
		return strings.TrimSpace(string(x)), true
	case bool:
		return strconv.FormatBool(x), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	}
	return "", false
}

func xRawScalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case yamlNumber:
		return strings.TrimSpace(string(x)), true
	case bool:
		return strconv.FormatBool(x), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	}
	return "", false
}

func xFloatValue(v any) (float64, bool) {
	s, ok := xScalarString(v)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f, err == nil
}

func xBoolValue(v any) (bool, bool) { return parseBoolFlagValue(v) }

func xPutString(f map[string]any, key string, v any, outKey string) {
	if s, ok := xScalarString(v); ok && s != "" {
		f[outKey] = s
	}
}

// ---------- naive ----------

func clashNaive(m map[string]any) (map[string]any, error) {
	f := map[string]any{}
	if s, ok := xRawScalarString(m["username"]); ok && s != "" {
		f["username"] = s
	}
	if s, ok := xRawScalarString(m["password"]); ok && s != "" {
		f["password"] = s
	}
	proto := strings.ToLower(strings.TrimSpace(cstr(m, "protocol")))
	if proto != "" {
		if proto != "http" && proto != "https" && proto != "quic" {
			return nil, fmt.Errorf("invalid naive protocol")
		}
		f["protocol"] = proto
	}
	if v, ok := m["sni"]; ok {
		if s, ok := xScalarString(v); ok && s != "" {
			f["sni"] = s
		}
	}
	if v, ok := m["insecure-concurrency"]; ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 || n > 2147483647 {
			return nil, fmt.Errorf("invalid naive insecure-concurrency")
		}
		if n != 0 {
			f["insecure_concurrency"] = n
		}
	}
	if v, ok := m["idle-timeout"]; ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 || n > 2147483647 {
			return nil, fmt.Errorf("invalid naive idle-timeout")
		}
		if n != 0 {
			f["idle_timeout"] = n
		}
	}
	if v, ok := m["tunnel-timeout"]; ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 || n > 2147483647 {
			return nil, fmt.Errorf("invalid naive tunnel-timeout")
		}
		if n != 0 {
			f["tunnel_timeout"] = n
		}
	}
	if v, ok := m["extra-headers"]; ok {
		if s, ok := xScalarString(v); ok && s != "" {
			f["extra_headers"] = s
		} else if !ok {
			return nil, fmt.Errorf("invalid naive extra-headers")
		}
	}
	if v, ok := m["ca"]; ok {
		if s, ok := xScalarString(v); ok && s != "" {
			f["ca"] = s
		}
	}
	if v, ok := m["udp"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid naive udp")
		}
		f["udp"] = b
	}
	if v, ok := m["udp-over-tcp"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid naive udp-over-tcp")
		}
		if b {
			f["udp_over_tcp"] = true
		}
	}
	if v, ok := m["udp-over-tcp-version"]; ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 || n > 2 {
			return nil, fmt.Errorf("invalid naive udp-over-tcp-version")
		}
		if n != 0 {
			f["udp_over_tcp_version"] = n
		}
	}
	if v, ok := m["ech-opts"]; ok {
		if ech := parseNaiveECH(v); ech != nil {
			if proto != "" && proto != "https" && proto != "quic" {
				return nil, fmt.Errorf("naive ECH requires https or quic")
			}
			f["ech_opts"] = ech
		}
	}
	return f, nil
}

func parseNaiveECH(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	enabled := false
	for _, k := range []string{"enable", "enabled"} {
		if raw, has := m[k]; has {
			if b, ok := xBoolValue(raw); ok {
				enabled = b
				break
			}
			return nil
		}
	}
	if !enabled {
		return nil
	}
	out := map[string]any{"enabled": true}
	switch c := m["config"].(type) {
	case string:
		if s := strings.TrimSpace(c); s != "" {
			out["config"] = []any{s}
		}
	case []any:
		list := make([]any, 0, len(c))
		for _, e := range c {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				list = append(list, s)
			}
		}
		if len(list) > 0 {
			out["config"] = list
		}
	case []string:
		list := make([]any, 0, len(c))
		for _, s := range c {
			if strings.TrimSpace(s) != "" {
				list = append(list, s)
			}
		}
		if len(list) > 0 {
			out["config"] = list
		}
	}
	for _, k := range []string{"query_server_name", "query-server-name"} {
		if raw, ok := m[k]; ok {
			if s, ok := xScalarString(raw); ok && s != "" {
				out["query_server_name"] = s
			}
			break
		}
	}
	return out
}

// ---------- sudoku ----------

func clashSudoku(m map[string]any) (map[string]any, error) {
	key := strings.TrimSpace(cstr(m, "key"))
	if key == "" {
		return nil, fmt.Errorf("sudoku requires key")
	}
	f := map[string]any{"key": key}
	if v, ok := m["padding-rate"]; ok {
		n, ok := xFloatValue(v)
		if !ok || n < 0 || n > 1 {
			return nil, fmt.Errorf("invalid sudoku padding-rate")
		}
		if n != 0 {
			f["padding_rate"] = n
		}
	}
	if v, ok := m["aead-method"]; ok {
		xPutString(f, "aead-method", v, "aead_method")
	}
	if v, ok := m["table-type"]; ok {
		xPutString(f, "table-type", v, "table_type")
	}
	if v, ok := m["enable-pure-downlink"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid sudoku enable-pure-downlink")
		}
		f["enable_pure_downlink"] = b
	}
	if v, ok := m["http-mask"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid sudoku http-mask")
		}
		f["http_mask"] = b
	}
	if v, ok := m["http-mask-mode"]; ok {
		xPutString(f, "http-mask-mode", v, "http_mask_mode")
	}
	if v, ok := m["http-mask-tls"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid sudoku http-mask-tls")
		}
		if b {
			f["http_mask_tls"] = true
		}
	}
	if v, ok := m["http-mask-host"]; ok {
		xPutString(f, "http-mask-host", v, "http_mask_host")
	}
	if v, ok := m["path-root"]; ok {
		xPutString(f, "path-root", v, "path_root")
	}
	if v, ok := m["multiplex"]; ok {
		if s, ok := xScalarString(v); !ok {
			return nil, fmt.Errorf("invalid sudoku multiplex")
		} else if s != "" {
			f["multiplex"] = s
		}
	}
	if v, ok := m["http-mask-multiplex"]; ok {
		if s, ok := xScalarString(v); !ok {
			return nil, fmt.Errorf("invalid sudoku http-mask-multiplex")
		} else if s != "" {
			f["http_mask_multiplex"] = s
		}
	}
	var httpmask map[string]any
	if v, ok := m["httpmask"]; ok {
		hm, err := parseSudokuHTTPMask(v)
		if err != nil {
			return nil, err
		}
		httpmask = hm
		f["httpmask"] = hm
	}
	if v, ok := m["custom-table"]; ok {
		xPutString(f, "custom-table", v, "custom_table")
	}
	if v, ok := m["custom-tables"]; ok {
		list, ok := sudokuStringList(v)
		if !ok {
			return nil, fmt.Errorf("invalid sudoku custom-tables")
		}
		if len(list) > 0 {
			f["custom_tables"] = list
		}
	}
	if v, ok := m["server-key"]; ok {
		if s, ok := xScalarString(v); ok && s != "" {
			f["server_key"] = s
		}
	}
	udpMode := ""
	if v, ok := m["udp-mode"]; ok {
		s, ok := xScalarString(v)
		if !ok {
			return nil, fmt.Errorf("invalid sudoku udp-mode")
		}
		s = strings.ToLower(s)
		if s != "" {
			if s != "on" && s != "off" && s != "force" {
				return nil, fmt.Errorf("invalid sudoku udp-mode")
			}
			udpMode = s
			f["udp_mode"] = s
		}
	}
	conns := 0
	if v, ok := m["conns"]; ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 {
			return nil, fmt.Errorf("invalid sudoku conns")
		}
		conns = n
		if n != 0 {
			f["conns"] = n
		}
	}
	serverKey, _ := f["server_key"].(string)
	if serverKey == "" {
		if udpMode != "" || conns != 0 {
			return nil, fmt.Errorf("sudoku udp-mode and conns require server-key")
		}
	} else {
		tableType := strings.ToLower(strings.TrimSpace(cstr(m, "table-type")))
		switch tableType {
		case "", "ascii", "prefer_ascii", "entropy", "prefer_entropy":
		default:
			return nil, fmt.Errorf("invalid sudoku v2 table-type")
		}
		if httpmask != nil {
			if disable, _ := httpmask["disable"].(bool); !disable {
				if cstr(httpmask, "mode") != "" || cstr(httpmask, "path-root") != "" || cstr(httpmask, "multiplex") != "" {
					return nil, fmt.Errorf("sudoku v2 httpmask does not support mode, path-root, or multiplex")
				}
				if host := cstr(httpmask, "host"); strings.Contains(host, "/") {
					return nil, fmt.Errorf("invalid sudoku httpmask host")
				}
				tls, _ := httpmask["tls"].(bool)
				if udpMode == "force" && !tls {
					return nil, fmt.Errorf("sudoku v2 udp-mode force with httpmask requires tls")
				}
			}
		}
	}
	return f, nil
}

func sudokuStringList(v any) ([]any, bool) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil, true
		}
		return []any{s}, true
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			if strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []string:
		out := make([]any, 0, len(x))
		for _, s := range x {
			if strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

func parseSudokuHTTPMask(v any) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid sudoku httpmask")
	}
	out := map[string]any{}
	for k, raw := range m {
		switch k {
		case "disable", "tls":
			b, ok := xBoolValue(raw)
			if !ok {
				return nil, fmt.Errorf("invalid sudoku httpmask")
			}
			out[k] = b
		case "mode", "host", "path-root", "multiplex":
			s, ok := xScalarString(raw)
			if !ok {
				return nil, fmt.Errorf("invalid sudoku httpmask")
			}
			if s != "" {
				out[k] = s
			}
		}
	}
	return out, nil
}

// ---------- mieru ----------

func parseMieruRange(s string) (int, int, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	for _, p := range parts {
		if p == "" {
			return 0, 0, false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return 0, 0, false
			}
		}
	}
	a, err1 := strconv.Atoi(parts[0])
	b, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || a < 1 || a > 65535 || b < 1 || b > 65535 || a > b {
		return 0, 0, false
	}
	return a, b, true
}

func clashMieru(m map[string]any) (map[string]any, error) {
	transport := strings.ToUpper(strings.TrimSpace(cstr(m, "transport")))
	if transport != "TCP" && transport != "UDP" {
		return nil, fmt.Errorf("mieru transport must be TCP or UDP")
	}
	username := cstrRaw(m, "username")
	password := cstrRaw(m, "password")
	if strings.TrimSpace(username) == "" || strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("mieru requires username and password")
	}
	f := map[string]any{"transport": transport, "username": username, "password": password}
	if s, ok := xScalarString(m["port-range"]); ok && s != "" {
		f["port_range"] = s
	}
	for _, pair := range [][2]string{{"multiplexing", "multiplexing"}, {"handshake-mode", "handshake_mode"}, {"traffic-pattern", "traffic_pattern"}} {
		if v, ok := m[pair[0]]; ok {
			if s, ok := xScalarString(v); ok && s != "" {
				f[pair[1]] = s
			}
		}
	}
	if v, ok := m["udp"]; ok {
		b, ok := xBoolValue(v)
		if !ok {
			return nil, fmt.Errorf("invalid mieru udp")
		}
		f["udp"] = b
	}
	return f, nil
}

// newProtoPort 处理 530 新协议各自的端口校验/别名(port-range)及错误文案。
// ok=false 且 msg=="" 时由调用方走通用的 server_port 校验。
func newProtoPort(typ string, m map[string]any) (port int, ok bool, msg string) {
	switch typ {
	case "naive", "sudoku":
		portText := cstr(m, "port")
		p, pok := clashPortValue(m["port"])
		if !pok {
			if raw, has := m["port"]; !has || raw == nil {
				if x, e := parsePort(portText); e == nil {
					p, pok = x, true
				}
			}
		}
		if !pok || p < 1 || p > 65535 {
			return 0, false, "invalid " + typ + " port"
		}
		return p, true, ""
	case "mieru":
		rangeText := strings.TrimSpace(cstr(m, "port-range"))
		raw, hasPort := m["port"]
		if rangeText != "" {
			if hasPort && raw != nil {
				if s, _ := xScalarString(raw); s != "" {
					return 0, false, "mieru port and port-range cannot both be set"
				}
			}
			begin, _, ok := parseMieruRange(rangeText)
			if !ok {
				return 0, false, "invalid mieru port-range"
			}
			return begin, true, ""
		}
		if !hasPort || raw == nil {
			return 0, false, ""
		}
		if s, _ := xScalarString(raw); s == "" {
			return 0, false, ""
		}
		p, pok := clashPortValue(raw)
		if !pok || p < 1 || p > 65535 {
			return 0, false, "invalid mieru port"
		}
		return p, true, ""
	}
	return 0, false, ""
}

// ---------- xhttp(Clash 侧) ----------

var xhttpOptionKeys = map[string]bool{
	"path": true, "host": true, "mode": true, "headers": true,
	"no-grpc-header":  true,
	"x-padding-bytes": true, "x-padding-obfs-mode": true, "x-padding-key": true,
	"x-padding-header": true, "x-padding-placement": true, "x-padding-method": true,
	"uplink-http-method": true,
	"session-placement":  true, "session-key": true, "session-table": true, "session-length": true,
	"seq-placement": true, "seq-key": true,
	"uplink-data-placement": true, "uplink-data-key": true, "uplink-chunk-size": true,
	"sc-max-each-post-bytes": true, "sc-min-posts-interval-ms": true,
	"max-receive-buffer-per-stream": true,
	"reuse-settings":                true, "download-settings": true,
}

func clashXHTTPOptions(m map[string]any) (map[string]any, error) {
	o := cmap(m, "xhttp-opts")
	if o == nil {
		o = cmap(m, "splithttp-opts")
	}
	out := map[string]any{}
	if o == nil {
		return out, nil
	}
	for k, v := range o {
		if !xhttpOptionKeys[k] {
			continue
		}
		if k == "max-receive-buffer-per-stream" {
			n, ok := parseExactIntValue(v)
			if !ok || n < 0 {
				return nil, fmt.Errorf("invalid xhttp max-receive-buffer-per-stream")
			}
			if n != 0 {
				out[k] = n
			}
			continue
		}
		if k == "download-settings" {
			if dm, ok := v.(map[string]any); ok {
				copied, err := copyXHTTPDownloadSettings(dm)
				if err != nil {
					return nil, err
				}
				out[k] = copied
				continue
			}
		}
		out[k] = xhttpNormalizeScalars(v)
	}
	return out, nil
}

func xhttpNormalizeScalars(v any) any {
	switch x := v.(type) {
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
		return s
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			out[k] = xhttpNormalizeScalars(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, val := range x {
			out = append(out, xhttpNormalizeScalars(val))
		}
		return out
	default:
		return v
	}
}

func copyXHTTPDownloadSettings(src map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range src {
		if k == "max-receive-buffer-per-stream" {
			n, ok := parseExactIntValue(v)
			if !ok || n < 0 {
				return nil, fmt.Errorf("invalid xhttp max-receive-buffer-per-stream")
			}
			if n != 0 {
				out[k] = n
			}
			continue
		}
		out[k] = xhttpNormalizeScalars(v)
	}
	if b, ok := xBoolValue(out["tls"]); ok && b {
		if _, has := out["skip-cert-verify"]; !has {
			out["skip-cert-verify"] = true
		}
	}
	return out, nil
}
