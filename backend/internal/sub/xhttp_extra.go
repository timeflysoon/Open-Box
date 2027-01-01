package sub

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Xray 分享链接里的 XHTTP extra(JSON 对象)与 530 节点里 transport.options 的互转。
// 上游 530 的选项键名是 Mihomo 的 xhttp-opts 写法(kebab-case),分享链接 extra 则兼容
// Xray 的 camelCase 与 530 自己写出的部分 kebab 键。

func xhttpExtraFromQuery(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var root any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return nil, fmt.Errorf("invalid XHTTP extra")
	}
	m, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid XHTTP extra")
	}
	opts := map[string]any{}
	// 固定优先级:canonical camelCase > 其他别名;kebab 形态也接受。
	pick := func(keys ...string) (any, bool) {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				return v, true
			}
		}
		return nil, false
	}
	for _, spec := range []struct {
		out  string
		keys []string
	}{
		{"headers", []string{"headers"}},
		{"no-grpc-header", []string{"noGRPCHeader", "no-grpc-header"}},
		{"x-padding-bytes", []string{"xPaddingBytes", "x-padding-bytes"}},
		{"x-padding-obfs-mode", []string{"xPaddingObfsMode", "x-padding-obfs-mode"}},
		{"x-padding-key", []string{"xPaddingKey", "x-padding-key"}},
		{"x-padding-header", []string{"xPaddingHeader", "x-padding-header"}},
		{"x-padding-placement", []string{"xPaddingPlacement", "x-padding-placement"}},
		{"x-padding-method", []string{"xPaddingMethod", "x-padding-method"}},
		{"uplink-http-method", []string{"uplinkHTTPMethod", "uplinkHttpMethod", "uplink-http-method"}},
		{"session-placement", []string{"sessionPlacement", "session-placement"}},
		{"session-key", []string{"sessionKey", "session-key"}},
		{"session-table", []string{"sessionTable", "session-table"}},
		{"session-length", []string{"sessionLength", "session-length"}},
		{"seq-placement", []string{"seqPlacement", "seq-placement"}},
		{"seq-key", []string{"seqKey", "seq-key"}},
		{"uplink-data-placement", []string{"uplinkDataPlacement", "uplink-data-placement"}},
		{"uplink-data-key", []string{"uplinkDataKey", "uplink-data-key"}},
		{"uplink-chunk-size", []string{"uplinkChunkSize", "uplink-chunk-size"}},
		{"sc-max-each-post-bytes", []string{"scMaxEachPostBytes", "sc-max-each-post-bytes"}},
		{"sc-min-posts-interval-ms", []string{"scMinPostsIntervalMs", "sc-min-posts-interval-ms"}},
	} {
		if v, ok := pick(spec.keys...); ok {
			opts[spec.out] = v
		}
	}
	if v, ok := pick("maxReceiveBufferPerStream", "max-receive-buffer-per-stream"); ok {
		n, ok := parseExactIntValue(v)
		if !ok || n < 0 {
			return nil, fmt.Errorf("invalid xhttp max-receive-buffer-per-stream")
		}
		if n != 0 {
			opts["max-receive-buffer-per-stream"] = n
		}
	}
	if v, ok := m["xmux"]; ok && v != nil {
		if mm, ok := v.(map[string]any); ok {
			if rs := xhttpReuseFromXray(mm); len(rs) > 0 {
				opts["reuse-settings"] = rs
			}
		}
	}
	if v, ok := m["downloadSettings"]; ok && v != nil {
		if mm, ok := v.(map[string]any); ok {
			opts["download-settings"] = xhttpDownloadFromXray(mm)
		}
	}
	return opts, nil
}

func xhttpReuseFromXray(m map[string]any) map[string]any {
	out := map[string]any{}
	alias := map[string]string{
		"maxConcurrency":      "max-concurrency",
		"max-connections":     "max-connections",
		"maxConnections":      "max-connections",
		"cMaxReuseTimes":      "c-max-reuse-times",
		"c-max-reuse-times":   "c-max-reuse-times",
		"hMaxRequestTimes":    "h-max-request-times",
		"h-max-request-times": "h-max-request-times",
		"hMaxReusableSecs":    "h-max-reusable-secs",
		"h-max-reusable-secs": "h-max-reusable-secs",
		"hKeepAlivePeriod":    "h-keep-alive-period",
		"h-keep-alive-period": "h-keep-alive-period",
		"max-concurrency":     "max-concurrency",
	}
	for k, v := range m {
		if outKey, ok := alias[k]; ok && v != nil {
			out[outKey] = v
		}
	}
	return out
}

func xhttpApplyTLSSettings(out, tls map[string]any) {
	for k, v := range tls {
		switch k {
		case "allow-insecure", "allowInsecure":
			if b, ok := xBoolValue(v); ok {
				out["skip-cert-verify"] = b
			}
		case "fingerprint":
			if s, ok := xScalarString(v); ok && s != "" {
				out["client-fingerprint"] = s
			}
		case "server-name", "serverName":
			if s, ok := xScalarString(v); ok && s != "" {
				out["servername"] = s
			}
		case "alpn":
			if v != nil {
				out["alpn"] = v
			}
		}
	}
}

func xhttpDownloadFromXray(m map[string]any) map[string]any {
	out := map[string]any{}
	if v, ok := m["address"]; ok && v != nil {
		out["server"] = v
	} else if v, ok := m["server"]; ok && v != nil {
		out["server"] = v
	}
	if v, ok := m["port"]; ok && v != nil {
		out["port"] = v
	}
	sec := ""
	if s, ok := xScalarString(m["security"]); ok {
		sec = strings.ToLower(s)
	}
	if sec == "tls" || sec == "reality" || sec == "xtls" {
		out["tls"] = true
	}
	if ts, ok := m["tlsSettings"].(map[string]any); ok {
		xhttpApplyTLSSettings(out, ts)
	}
	ro := map[string]any{}
	if rs, ok := m["realitySettings"].(map[string]any); ok {
		xhttpApplyTLSSettings(out, rs)
		for _, pair := range [][2]string{{"public-key", "public-key"}, {"publicKey", "public-key"}, {"short-id", "short-id"}, {"shortId", "short-id"}} {
			if v, ok := rs[pair[0]]; ok && v != nil {
				ro[pair[1]] = v
			}
		}
	}
	out["reality-opts"] = ro
	if xs, ok := m["xhttpSettings"].(map[string]any); ok {
		if v, ok := xs["path"]; ok && v != nil {
			out["path"] = v
		}
		if v, ok := xs["host"]; ok && v != nil {
			out["host"] = v
		}
		if v, ok := xs["headers"]; ok && v != nil {
			out["headers"] = v
		}
		if v, ok := xs["mode"]; ok && v != nil {
			out["mode"] = v
		}
		if v, ok := xs["maxReceiveBufferPerStream"]; ok && v != nil {
			if n, ok := parseExactIntValue(v); ok && n > 0 {
				out["max-receive-buffer-per-stream"] = n
			}
		}
		if v, ok := xs["xmux"]; ok && v != nil {
			if mm, ok := v.(map[string]any); ok {
				if rs := xhttpReuseFromXray(mm); len(rs) > 0 {
					out["reuse-settings"] = rs
				}
			}
		}
	}
	return out
}

func xhttpOptionsToExtra(opts map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range opts {
		switch k {
		case "path", "host", "mode":
			continue
		case "no-grpc-header":
			out["noGRPCHeader"] = v
		case "max-receive-buffer-per-stream":
			out["maxReceiveBufferPerStream"] = v
		case "uplink-http-method":
			out["uplinkHTTPMethod"] = v
		case "reuse-settings":
			out["xmux"] = v
		case "download-settings":
			if ds, ok := v.(map[string]any); ok {
				if enc := xhttpDownloadToXray(ds); len(enc) > 0 {
					out["downloadSettings"] = enc
				}
			} else if v != nil {
				out["downloadSettings"] = v
			}
		default:
			out[k] = v
		}
	}
	return out
}

func xhttpDownloadToXray(ds map[string]any) map[string]any {
	out := map[string]any{}
	if v, ok := ds["server"]; ok && v != nil {
		if s, _ := xScalarString(v); s != "" {
			out["address"] = v
		}
	}
	if v, ok := ds["port"]; ok && v != nil {
		out["port"] = v
	}
	ro, _ := ds["reality-opts"].(map[string]any)
	hasReality := len(ro) > 0
	tlsEnabled := false
	if b, ok := xBoolValue(ds["tls"]); ok && b {
		tlsEnabled = true
	}
	if hasReality {
		out["security"] = "reality"
		rs := map[string]any{}
		xhttpTLSCommonToXray(ds, rs)
		for k, v := range ro {
			switch k {
			case "public-key", "publicKey":
				rs["public-key"] = v
			case "short-id", "shortId":
				rs["short-id"] = v
			}
		}
		out["realitySettings"] = rs
	} else if tlsEnabled {
		out["security"] = "tls"
		ts := map[string]any{}
		xhttpTLSCommonToXray(ds, ts)
		if len(ts) > 0 {
			out["tlsSettings"] = ts
		}
	}
	xs := map[string]any{}
	for _, key := range []string{"path", "host", "headers", "mode"} {
		if v, ok := ds[key]; ok && v != nil {
			xs[key] = v
		}
	}
	if v, ok := ds["max-receive-buffer-per-stream"]; ok && v != nil {
		xs["maxReceiveBufferPerStream"] = v
	}
	if v, ok := ds["reuse-settings"]; ok && v != nil {
		xs["xmux"] = v
	}
	if len(xs) > 0 {
		out["xhttpSettings"] = xs
	}
	return out
}

func xhttpTLSCommonToXray(ds, out map[string]any) {
	if v, ok := ds["skip-cert-verify"]; ok && v != nil {
		if b, ok := xBoolValue(v); ok {
			out["allow-insecure"] = b
		}
	}
	if v, ok := ds["client-fingerprint"]; ok && v != nil {
		if s, _ := xScalarString(v); s != "" {
			out["fingerprint"] = s
		}
	}
	if v, ok := ds["servername"]; ok && v != nil {
		if s, _ := xScalarString(v); s != "" {
			out["server-name"] = s
		}
	}
}
