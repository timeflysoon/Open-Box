package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// ErrNoShareLink 表示这个节点生成不出分享链接(类型不支持,或缺少必要字段)。
type ErrNoShareLink struct{ Reason string }

func (e *ErrNoShareLink) Error() string { return e.Reason }

func noLink(format string, a ...any) error {
	return &ErrNoShareLink{Reason: fmt.Sprintf(format, a...)}
}

// EncodeLink 把节点编码成单条分享链接,是 parseLink 的反向:ss(SIP002)/ vmess(v2rayN)/ vless / trojan /
// hysteria2 / tuic / anytls / socks5 / http(s)。链接里的节点名用 n.Tag。
// 只写 parseLink 读得回来的字段(tls / transport / reality / obfs / 跳跃端口 / ss 插件),所以
// parseLink(EncodeLink(n)) 与 n 在这些字段上一致;其余字段(如 multiplex)分享链接没有通行写法,不输出。
func EncodeLink(n Node) (string, error) {
	if strings.TrimSpace(n.Server) == "" || n.ServerPort < 1 || n.ServerPort > 65535 {
		return "", noLink("节点地址或端口无效")
	}
	f := n.Fields
	if f == nil {
		f = map[string]any{}
	}
	switch n.Type {
	case "shadowsocks", "ss":
		return encodeSS(n, f)
	case "vmess":
		return encodeVMess(n, f)
	case "vless":
		return encodeVLESS(n, f)
	case "trojan":
		return encodeTrojan(n, f)
	case "anytls":
		return encodeAnyTLS(n, f)
	case "hysteria2", "hy2":
		return encodeHysteria2(n, f)
	case "tuic":
		return encodeTUIC(n, f)
	case "socks", "socks5":
		return encodeSocks(n, f)
	case "http", "https":
		return encodeHTTP(n, f)
	case "wireguard":
		return encodeWireguard(n, f)
	case "snell":
		return "", noLink("Snell 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出")
	case "masque":
		return "", noLink("MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出")
	case "naive":
		return encodeNaive(n, f)
	case "mieru":
		return encodeMieru(n, f)
	case "sudoku":
		return "", noLink("Sudoku 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出")
	}
	return "", noLink("暂不支持为 %s 类型的节点生成分享链接", n.Type)
}

// ---- 小工具 ----

func fstr(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	}
	return ""
}

func fmap(m map[string]any, k string) map[string]any {
	v, _ := m[k].(map[string]any)
	return v
}

func fbool(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

// flist 把字符串或字符串数组读成列表。
func flist(m map[string]any, k string) []string {
	switch v := m[k].(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []string:
		return v
	case []any:
		var out []string
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// pathEsc 做 URL 路径/用户信息/fragment 转义,对齐 511 的 url.PathEscape。
func pathEsc(s string) string { return url.PathEscape(s) }

// hostPort 拼 host:port,IPv6 加方括号。
func hostPort(server string, port int) string {
	if strings.HasPrefix(server, "[") {
		if !strings.Contains(server, "]") {
			server += "]"
		}
	} else if strings.Contains(server, ":") {
		server = "[" + server + "]"
	}
	return server + ":" + strconv.Itoa(port)
}

// query 收集查询参数,空值跳过;输出时按参数名排序并用 QueryEscape(空格为 +),对齐 511。
type query struct{ pairs [][2]string }

func (q *query) add(k, v string) {
	if v == "" {
		return
	}
	q.pairs = append(q.pairs, [2]string{k, v})
}

func (q *query) String() string {
	if len(q.pairs) == 0 {
		return ""
	}
	ps := append([][2]string(nil), q.pairs...)
	sort.SliceStable(ps, func(i, j int) bool { return ps[i][0] < ps[j][0] })
	parts := make([]string, 0, len(ps))
	for _, p := range ps {
		parts = append(parts, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
	}
	return "?" + strings.Join(parts, "&")
}

func fragment(tag string) string {
	if strings.TrimSpace(tag) == "" {
		return ""
	}
	return "#" + pathEsc(tag)
}

// addTLS 把 tls 字段写成 security / sni / alpn / fp / pbk / sid / allowInsecure。
// defaultOn 对应 parseLink 里该协议的默认(trojan 默认开 TLS):默认开而节点没开时要明写 security=none,否则读回来会变成开。
func addTLS(q *query, tls map[string]any, defaultOn bool) {
	enabled := tls != nil && fbool(tls, "enabled")
	reality := fmap(tls, "reality")
	switch {
	case reality != nil && fbool(reality, "enabled"):
		q.add("security", "reality")
	case enabled:
		q.add("security", "tls")
	case defaultOn:
		q.add("security", "none")
		return
	default:
		return
	}
	q.add("sni", fstr(tls, "server_name"))
	q.add("alpn", strings.Join(flist(tls, "alpn"), ","))
	if u := fmap(tls, "utls"); u != nil && fbool(u, "enabled") {
		q.add("fp", fstr(u, "fingerprint"))
	}
	if reality != nil && fbool(reality, "enabled") {
		q.add("pbk", fstr(reality, "public_key"))
		q.add("sid", fstr(reality, "short_id"))
	}
	if fbool(tls, "insecure") {
		q.add("allowInsecure", "1")
	}
}

// transportParts 把 transport 字段还原成 (type, host, path, serviceName);tcp(没有 transport)返回空 type。
func transportParts(tr map[string]any) (typ, host, path, service string, err error) {
	if tr == nil {
		return "", "", "", "", nil
	}
	switch t := fstr(tr, "type"); t {
	case "", "tcp":
		return "", "", "", "", nil
	case "ws":
		if h := fmap(tr, "headers"); h != nil {
			host = fstr(h, "Host")
			if host == "" {
				host = fstr(h, "host")
			}
		}
		return "ws", host, fstr(tr, "path"), "", nil
	case "grpc":
		return "grpc", "", "", fstr(tr, "service_name"), nil
	case "http":
		host := strings.Join(flist(tr, "host"), ",")
		if host == "" {
			if h := fmap(tr, "headers"); h != nil {
				host = fstr(h, "Host")
				if host == "" {
					host = fstr(h, "host")
				}
			}
		}
		return "http", host, fstr(tr, "path"), "", nil
	case "httpupgrade":
		return "httpupgrade", fstr(tr, "host"), fstr(tr, "path"), "", nil
	case "xhttp", "splithttp":
		opts := xhttpTransportOptions(tr)
		host := fstr(opts, "host")
		path := fstr(opts, "path")
		if host == "" {
			if h := fmap(opts, "headers"); h != nil {
				host = fstr(h, "Host")
				if host == "" {
					host = fstr(h, "host")
				}
			}
		}
		if path == "" {
			path = fstr(tr, "path")
		}
		return "xhttp", host, path, "", nil
	case "quic":
		return "quic", fstr(tr, "host"), fstr(tr, "path"), "", nil
	default:
		host := fstr(tr, "host")
		if host == "" {
			if h := fmap(tr, "headers"); h != nil {
				host = fstr(h, "Host")
				if host == "" {
					host = fstr(h, "host")
				}
			}
		}
		return t, host, fstr(tr, "path"), fstr(tr, "service_name"), nil
	}
}

// ---- 各协议 ----

func encodeVLESS(n Node, f map[string]any) (string, error) {
	uuid := fstr(f, "uuid")
	typ, host, path, service, err := transportParts(fmap(f, "transport"))
	if err != nil {
		return "", err
	}
	if typ == "" {
		typ = "tcp"
	}
	q := &query{}
	q.add("encryption", "none")
	q.add("flow", fstr(f, "flow"))
	addTLS(q, fmap(f, "tls"), true)
	q.add("type", typ)
	q.add("host", host)
	q.add("path", path)
	q.add("serviceName", service)
	if typ == "xhttp" {
		opts := xhttpTransportOptions(fmap(f, "transport"))
		q.add("mode", fstr(opts, "mode"))
		if extra := xhttpOptionsToExtra(opts); len(extra) > 0 {
			b, err := json.Marshal(extra)
			if err != nil {
				return "", err
			}
			q.add("extra", string(b))
		}
	}
	return "vless://" + pathEsc(uuid) + "@" + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func encodeTrojan(n Node, f map[string]any) (string, error) {
	pw := fstr(f, "password")
	typ, host, path, service, err := transportParts(fmap(f, "transport"))
	if err != nil {
		return "", err
	}
	if typ == "" {
		typ = "tcp"
	}
	q := &query{}
	addTLS(q, fmap(f, "tls"), false)
	q.add("type", typ)
	q.add("host", host)
	q.add("path", path)
	q.add("serviceName", service)
	return "trojan://" + pathEsc(pw) + "@" + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func encodeAnyTLS(n Node, f map[string]any) (string, error) {
	pw := fstr(f, "password")
	q := &query{}
	if tls := fmap(f, "tls"); tls != nil && fbool(tls, "enabled") {
		q.add("security", "tls")
		q.add("sni", fstr(tls, "server_name"))
		q.add("alpn", strings.Join(flist(tls, "alpn"), ","))
		if u := fmap(tls, "utls"); u != nil && fbool(u, "enabled") {
			q.add("fp", fstr(u, "fingerprint"))
		}
		if fbool(tls, "insecure") {
			q.add("insecure", "1")
		}
	}
	return "anytls://" + pathEsc(pw) + "@" + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func encodeHysteria2(n Node, f map[string]any) (string, error) {
	pw := fstr(f, "password")
	q := &query{}
	q.add("security", "tls")
	if tls := fmap(f, "tls"); tls != nil {
		q.add("sni", fstr(tls, "server_name"))
		q.add("alpn", strings.Join(flist(tls, "alpn"), ","))
		if fbool(tls, "insecure") {
			q.add("insecure", "1")
		}
	}
	if o := fmap(f, "obfs"); o != nil {
		q.add("obfs", fstr(o, "type"))
		q.add("obfs-password", fstr(o, "password"))
	}
	if ports := flist(f, "server_ports"); len(ports) > 0 {
		parts := make([]string, 0, len(ports))
		for _, p := range ports {
			if a, b, ok := strings.Cut(p, ":"); ok {
				if a == b {
					parts = append(parts, a)
				} else {
					parts = append(parts, a+"-"+b)
				}
			} else {
				parts = append(parts, p)
			}
		}
		q.add("mport", strings.Join(parts, ","))
		q.add("hop-interval", fstr(f, "hop_interval"))
	}
	return "hysteria2://" + pathEsc(pw) + "@" + hostPort(n.Server, n.ServerPort) + "/" + q.String() + fragment(n.Tag), nil
}

func encodeTUIC(n Node, f map[string]any) (string, error) {
	uuid := fstr(f, "uuid")
	if uuid == "" {
		return "", noLink("节点缺少 uuid")
	}
	q := &query{}
	q.add("congestion_control", fstr(f, "congestion_control"))
	q.add("security", "tls")
	if tls := fmap(f, "tls"); tls != nil {
		q.add("sni", fstr(tls, "server_name"))
		q.add("alpn", strings.Join(flist(tls, "alpn"), ","))
		if fbool(tls, "insecure") {
			q.add("allow_insecure", "1")
		}
	}
	return "tuic://" + pathEsc(uuid) + ":" + pathEsc(fstr(f, "password")) + "@" + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func userinfo(f map[string]any) string {
	u, p := fstr(f, "username"), fstr(f, "password")
	switch {
	case u == "" && p == "":
		return ""
	case p == "":
		return pathEsc(u) + ":@"
	}
	return pathEsc(u) + ":" + pathEsc(p) + "@"
}

func encodeSocks(n Node, f map[string]any) (string, error) {
	scheme := "socks5"
	if v := fstr(f, "version"); v == "4" || v == "4a" {
		scheme = "socks" + v
	}
	return scheme + "://" + userinfo(f) + hostPort(n.Server, n.ServerPort) + fragment(n.Tag), nil
}

func encodeHTTP(n Node, f map[string]any) (string, error) {
	scheme := "http"
	if tls := fmap(f, "tls"); tls != nil && fbool(tls, "enabled") {
		scheme = "https"
	}
	return scheme + "://" + userinfo(f) + hostPort(n.Server, n.ServerPort) + fragment(n.Tag), nil
}

func encodeSS(n Node, f map[string]any) (string, error) {
	method, pw := fstr(f, "method"), fstr(f, "password")
	if method == "" {
		return "", noLink("节点缺少加密方式")
	}
	ui := base64.RawURLEncoding.EncodeToString([]byte(method + ":" + pw))
	out := "ss://" + ui + "@" + hostPort(n.Server, n.ServerPort)
	if plugin := fstr(f, "plugin"); plugin != "" {
		v := plugin
		if opts := fstr(f, "plugin_opts"); opts != "" {
			v += ";" + opts
		}
		out += "/?plugin=" + url.QueryEscape(strings.TrimSpace(v))
	}
	return out + fragment(n.Tag), nil
}

func encodeVMess(n Node, f map[string]any) (string, error) {
	uuid := fstr(f, "uuid")
	typ, host, path, service, err := transportParts(fmap(f, "transport"))
	if err != nil {
		return "", err
	}
	if typ == "" {
		typ = "tcp"
	}
	if typ == "h2" {
		typ = "http"
	}
	if typ == "grpc" {
		path = service // v2rayN 的 gRPC 把 serviceName 放在 path
	}
	aid := 0
	switch v := f["alter_id"].(type) {
	case int:
		aid = v
	case float64:
		aid = int(v)
	}
	m := map[string]any{
		"v": "2", "ps": n.Tag, "add": n.Server, "port": n.ServerPort,
		"id": uuid, "aid": aid, "scy": firstNonEmpty(fstr(f, "security"), "auto"),
		"net": typ, "type": "none",
	}
	if host != "" {
		m["host"] = host
	}
	if path != "" {
		m["path"] = path
	}
	if tls := fmap(f, "tls"); tls != nil && fbool(tls, "enabled") {
		m["tls"] = "tls"
		if v := fstr(tls, "server_name"); v != "" {
			m["sni"] = v
		}
		if v := strings.Join(flist(tls, "alpn"), ","); v != "" {
			m["alpn"] = v
		}
		if u := fmap(tls, "utls"); u != nil && fbool(u, "enabled") {
			if v := fstr(u, "fingerprint"); v != "" {
				m["fp"] = v
			}
		}
	} else {
		m["tls"] = ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return "vmess://" + base64.StdEncoding.EncodeToString(b), nil
}

func encodeWireguard(n Node, f map[string]any) (string, error) {
	priv := fstr(f, "private_key")
	if priv == "" {
		return "", noLink("节点缺少私钥")
	}
	q := &query{}
	q.add("address", strings.Join(flist(f, "local_address"), ","))
	if n, ok := positiveInt(f["mtu"]); ok {
		q.add("mtu", strconv.Itoa(n))
	}
	q.add("presharedkey", fstr(f, "pre_shared_key"))
	q.add("publickey", fstr(f, "peer_public_key"))
	return "wireguard://" + url.PathEscape(priv) + "@" + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func hostOnly(server string) string {
	if strings.HasPrefix(server, "[") {
		return server
	}
	if strings.Contains(server, ":") {
		return "[" + server + "]"
	}
	return server
}

func userinfoPair(u, p string) string {
	if u == "" && p == "" {
		return ""
	}
	if p == "" {
		return url.User(u).String() + "@"
	}
	return url.UserPassword(u, p).String() + "@"
}

func xhttpTransportOptions(tr map[string]any) map[string]any {
	if tr == nil {
		return map[string]any{}
	}
	if opts := fmap(tr, "options"); opts != nil {
		return opts
	}
	out := map[string]any{}
	for k, v := range tr {
		if k == "type" {
			continue
		}
		out[k] = v
	}
	return out
}

func encodeNaive(n Node, f map[string]any) (string, error) {
	proto := strings.ToLower(strings.TrimSpace(fstr(f, "protocol")))
	if proto == "" {
		proto = "https"
	}
	q := &query{}
	q.add("sni", fstr(f, "sni"))
	q.add("insecure-concurrency", fstr(f, "insecure_concurrency"))
	q.add("idle-timeout", fstr(f, "idle_timeout"))
	q.add("tunnel-timeout", fstr(f, "tunnel_timeout"))
	q.add("extra-headers", fstr(f, "extra_headers"))
	if fbool(f, "udp") {
		q.add("udp", "true")
	}
	if fbool(f, "udp_over_tcp") {
		q.add("udp-over-tcp", "true")
	}
	if v := fstr(f, "udp_over_tcp_version"); v != "" && v != "0" {
		q.add("udp-over-tcp-version", v)
	}
	ui := userinfoPair(fstr(f, "username"), fstr(f, "password"))
	return "naive+" + proto + "://" + ui + hostPort(n.Server, n.ServerPort) + q.String() + fragment(n.Tag), nil
}

func encodeMieru(n Node, f map[string]any) (string, error) {
	transport := fstr(f, "transport")
	if transport == "" {
		return "", noLink("节点缺少传输协议")
	}
	q := &query{}
	q.add("handshake-mode", fstr(f, "handshake_mode"))
	q.add("multiplexing", fstr(f, "multiplexing"))
	port := fstr(f, "port_range")
	if port == "" {
		port = strconv.Itoa(n.ServerPort)
	}
	q.add("port", port)
	q.add("profile", n.Tag)
	q.add("protocol", transport)
	q.add("traffic-pattern", fstr(f, "traffic_pattern"))
	ui := userinfoPair(fstr(f, "username"), fstr(f, "password"))
	return "mierus://" + ui + hostOnly(n.Server) + q.String() + fragment(n.Tag), nil
}
