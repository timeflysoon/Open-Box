package sub

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// parseLink 解析一条分享链接。返回节点,或返回「没能导入」的说明(二者必有其一)。
func parseLink(line string) (*Node, *Skipped) {
	i := strings.Index(line, "://")
	if i < 0 {
		name := nameOf(line)
		if name == "" {
			name = strings.TrimSpace(line)
		}
		// 511:无 :// 的行若含大写 ASCII 字母,按 unsupported-type 记 type=lower(整行);全小写按 invalid。
		typ := ""
		reason := ReasonInvalid
		if hasUpperASCII(line) {
			typ = strings.ToLower(strings.TrimSpace(line))
			reason = ReasonUnsupportedType
		}
		return nil, &Skipped{Name: name, Type: typ, Reason: reason}
	}
	schemeRaw := line[:i]
	if !validShareScheme(schemeRaw) {
		return nil, &Skipped{Name: nameOf(line), Reason: ReasonInvalid}
	}
	scheme := strings.ToLower(schemeRaw)
	var (
		n   *Node
		err error
	)
	switch scheme {
	case "ss":
		n, err = parseSS(line)
	case "vmess":
		n, err = parseVMess(line)
	case "vless":
		n, err = parseVLESS(line)
	case "trojan":
		n, err = parseTrojan(line)
	case "hysteria2", "hy2":
		n, err = parseHysteria2(line)
	case "tuic":
		n, err = parseTUIC(line)
	case "anytls":
		n, err = parseAnyTLS(line)
	case "wireguard", "wg":
		n, err = parseWireguard(line)
	case "socks", "socks5", "socks5h":
		n, err = parseSocks(line, "5")
	case "socks4", "socks4a":
		n, err = parseSocks(line, scheme[len("socks"):])
	case "naive", "naive+https", "naive+quic", "naive+http":
		n, err = parseNaiveLink(line, scheme)
	case "mierus":
		n, err = parseMieruLink(line)
	default:
		return nil, &Skipped{Name: nameOf(line), Type: scheme, Reason: ReasonUnsupportedType}
	}
	skipType := scheme
	switch scheme {
	case "hysteria2", "hy2":
		skipType = "hysteria2"
	case "wireguard", "wg":
		skipType = "wireguard"
	case "socks", "socks5", "socks5h", "socks4", "socks4a":
		skipType = "socks"
	case "naive", "naive+https", "naive+quic", "naive+http":
		skipType = "naive"
	case "mierus":
		skipType = "mieru"
	}
	if err != nil {
		var ue *unsupportedError
		if asUnsupported(err, &ue) {
			return nil, &Skipped{Name: nameOf(line), Type: skipType, Reason: ue.reason, Detail: ue.detail}
		}
		return nil, &Skipped{Name: nameOf(line), Type: skipType, Reason: ReasonInvalid}
	}
	if detail := checkReality(n); detail != "" {
		return nil, &Skipped{Name: nameOf(line), Type: skipType, Reason: ReasonInvalid, Detail: detail}
	}
	n.OriginalTag = n.Tag
	return n, nil
}

type unsupportedError struct{ reason, detail string }

func (e *unsupportedError) Error() string { return e.reason + ": " + e.detail }

func asUnsupported(err error, target **unsupportedError) bool {
	if e, ok := err.(*unsupportedError); ok {
		*target = e
		return true
	}
	return false
}

func hasUpperASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

// validShareScheme 对齐 526 engine.parseSubscription 的 scheme 校验:
// ^[a-zA-Z][a-zA-Z0-9+.-]*$。不合法时按无效链接记录(空 type + invalid)。
func validShareScheme(s string) bool {
	if s == "" || !isASCIILetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if isASCIILetter(c) || (c >= '0' && c <= '9') || c == '+' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// nameOf 取链接末尾 #fragment 作为节点名,没有就退回协议名。
func nameOf(line string) string {
	if i := strings.LastIndex(line, "#"); i >= 0 && i+1 < len(line) {
		if s, err := url.PathUnescape(line[i+1:]); err == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	rs := []rune(strings.TrimSpace(line))
	if len(rs) > 40 {
		rs = rs[:40]
	}
	return string(rs)
}

// parsed 是拆开的 URI:Go 的 url.Parse 对「userinfo 里有 base64 / 特殊字符」「主机是 IPv6」的容忍度不够,
// 所以分享链接统一用自己的轻量拆分。
type parsed struct {
	user, pass string
	hasPass    bool
	host       string
	port       string // 原样,可能为空或带多端口写法
	query      url.Values
	fragment   string
}

func splitURI(raw string) (*parsed, error) {
	i := strings.Index(raw, "://")
	if i < 0 {
		return nil, fmt.Errorf("不是链接")
	}
	rest := raw[i+3:]
	p := &parsed{}
	if j := strings.Index(rest, "#"); j >= 0 {
		raw := rest[j+1:]
		if s, err := url.PathUnescape(raw); err == nil {
			p.fragment = s
		} else {
			p.fragment = raw
		}
		rest = rest[:j]
	}
	if j := strings.Index(rest, "?"); j >= 0 {
		q, _ := url.ParseQuery(rest[j+1:])
		p.query = q
		rest = rest[:j]
	} else {
		p.query = url.Values{}
	}
	rest = strings.TrimRight(rest, "/")
	if j := strings.Index(rest, "/"); j >= 0 { // 路径部分(如 /?...)忽略
		rest = rest[:j]
	}
	auth := rest
	if j := strings.LastIndex(rest, "@"); j >= 0 {
		ui := rest[:j]
		auth = rest[j+1:]
		if k := strings.Index(ui, ":"); k >= 0 {
			ru, rp := ui[:k], ui[k+1:]
			var err error
			if p.user, err = url.PathUnescape(ru); err != nil {
				p.user = ru
			}
			if p.pass, err = url.PathUnescape(rp); err != nil {
				p.pass = rp
			}
			p.hasPass = true
		} else {
			if u, err := url.PathUnescape(ui); err != nil {
				p.user = ui
			} else {
				p.user = u
			}
		}
	}
	host, port := auth, ""
	if strings.HasPrefix(auth, "[") { // IPv6
		k := strings.Index(auth, "]")
		if k < 0 {
			// 511:缺右括号时按普通 host:port 拆(最后冒号)。
			if j := strings.LastIndex(auth, ":"); j >= 0 {
				host, port = auth[:j], auth[j+1:]
			} else {
				host = auth
			}
		} else {
			host = auth[1:k]
			if len(auth) > k+1 {
				if auth[k+1] != ':' {
					return nil, fmt.Errorf("地址格式不对")
				}
				port = auth[k+2:]
			}
		}
	} else if k := strings.LastIndex(auth, ":"); k >= 0 {
		host, port = auth[:k], auth[k+1:]
	}
	p.host = strings.TrimSpace(host)
	p.port = strings.TrimSpace(port)
	return p, nil
}

func (p *parsed) qRaw(keys ...string) string {
	for _, k := range keys {
		if v := p.query.Get(k); v != "" {
			return v
		}
	}
	return ""
}

func (p *parsed) q(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(p.query.Get(k)); v != "" {
			return v
		}
	}
	return ""
}

// parseVMessAid 按 511 口径解析 VMess alter_id：取前导整数(4.5→4、4abc→4、abc→0)；
// 超出 int64 报错跳过；负数或超出 JS 安全整数回 0。
func parseVMessAid(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
	}
	j := i
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j == i {
		return 0, nil
	}
	n, err := strconv.ParseInt(s[:j], 10, 64)
	if err != nil || n == 9223372036854775807 {
		return 0, fmt.Errorf("aid 不合法")
	}
	if n < 0 || n > 9007199254740991 {
		return 0, nil
	}
	return int(n), nil
}

func parsePort(s string) (int, error) {
	t := strings.TrimSpace(s)
	i, j := 0, 0
	if t != "" && (t[0] == '+' || t[0] == '-') {
		i, j = 1, 1
	}
	for j < len(t) && t[j] >= '0' && t[j] <= '9' {
		j++
	}
	if j == i {
		return 0, fmt.Errorf("端口不合法:%q", s)
	}
	n, err := strconv.ParseInt(t[:j], 10, 64)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("端口不合法:%q", s)
	}
	return int(n), nil
}

// endpoint 校验主机和端口,返回 server / server_port。
func (p *parsed) endpoint(defaultPort int) (string, int, error) {
	if p.host == "" {
		return "", 0, fmt.Errorf("缺少服务器地址")
	}
	if p.port == "" {
		if defaultPort == 0 {
			return "", 0, fmt.Errorf("缺少端口")
		}
		return p.host, defaultPort, nil
	}
	port, err := parsePort(p.port)
	if err != nil {
		return "", 0, err
	}
	return p.host, port, nil
}

func newNode(typ, tag, server string, port int, fields map[string]any) *Node {
	if tag == "" {
		tag = server + ":" + strconv.Itoa(port)
	}
	return &Node{Tag: tag, Type: typ, Server: server, ServerPort: port, Fields: fields}
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func splitList(s string) []any {
	var out []any
	for _, e := range strings.Split(s, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// tlsFrom 按 v2rayN / Xray 的 security / sni / alpn / fp / pbk / sid 约定生成 tls 字段。
func tlsFrom(p *parsed, security string, defaultOn bool, fallbackSNI string) map[string]any {
	sec := strings.ToLower(strings.TrimSpace(security))
	if sec == "" {
		if !defaultOn {
			return nil
		}
		sec = "tls"
	}
	if sec != "tls" && sec != "reality" && sec != "xtls" {
		return nil
	}
	tls := map[string]any{"enabled": true}
	sni := p.q("sni", "peer", "serverName")
	if sni == "" {
		sni = fallbackSNI
	}
	if sni != "" {
		tls["server_name"] = sni
	}
	if a := p.q("alpn"); a != "" {
		tls["alpn"] = splitList(a)
	}
	if isTruthyQuery(p.q("allowInsecure"), p.q("insecure")) {
		tls["insecure"] = true
	}
	if fp := p.q("fp", "fingerprint"); fp != "" && fp != "none" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": normalizeUtlsFingerprint(fp)}
	}
	if sec == "reality" {
		r := map[string]any{"enabled": true}
		if pbk := p.q("pbk", "publicKey"); pbk != "" {
			r["public_key"] = pbk
		}
		if sid := p.q("sid", "shortId"); sid != "" {
			if norm, ok := normalizeRealityShortID(sid); ok {
				r["short_id"] = norm
			}
		}
		tls["reality"] = r
		if _, ok := tls["utls"]; !ok {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
		}
	}
	return tls
}

func isTruthyQuery(vals ...string) bool {
	for _, v := range vals {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true":
			return true
		}
	}
	return false
}

// transportFrom 按 type / host / path / serviceName 约定生成 transport 字段。tcp 返回 nil。
func transportFrom(netType, host, path, serviceName string) (map[string]any, error) {
	switch strings.ToLower(netType) {
	case "", "tcp", "raw":
		return nil, nil
	case "ws":
		t := map[string]any{"type": "ws"}
		if path != "" {
			t["path"] = path
		}
		if host != "" {
			t["headers"] = map[string]any{"Host": host}
		}
		return t, nil
	case "grpc":
		t := map[string]any{"type": "grpc"}
		if serviceName != "" {
			t["service_name"] = serviceName
		}
		return t, nil
	case "h2", "http":
		t := map[string]any{"type": "http"}
		if host != "" {
			t["host"] = splitList(host)
		}
		if path != "" {
			t["path"] = path
		}
		return t, nil
	case "httpupgrade":
		t := map[string]any{"type": "httpupgrade"}
		if host != "" {
			t["host"] = host
		}
		if path != "" {
			t["path"] = path
		}
		return t, nil
	case "xhttp", "splithttp":
		t := map[string]any{"type": "xhttp"}
		if host != "" {
			t["host"] = host
		}
		if path != "" {
			t["path"] = path
		}
		return t, nil
	case "quic":
		t := map[string]any{"type": "quic"}
		if host != "" {
			t["host"] = host
		}
		if path != "" {
			t["path"] = path
		}
		return t, nil
	}
	return nil, &unsupportedError{reason: ReasonUnsupportedTransport, detail: "unsupported transport: " + netType}
}

func parseVLESS(raw string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	// 511:VLESS 分享链接只接受 encryption 为空或 none。
	if enc := p.q("encryption"); enc != "" && !strings.EqualFold(enc, "none") {
		return nil, fmt.Errorf("不支持的 encryption:%s", enc)
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"uuid": p.user}
	if flow := normalizeVlessFlow(p.q("flow")); flow != "" {
		f["flow"] = flow
	}
	nt := strings.ToLower(p.q("type"))
	var tr map[string]any
	if nt == "xhttp" || nt == "splithttp" {
		opts := map[string]any{}
		if host := p.q("host"); host != "" {
			opts["host"] = host
		}
		if path := p.q("path"); path != "" {
			opts["path"] = path
		}
		if mode := p.q("mode"); mode != "" {
			opts["mode"] = mode
		}
		if extraRaw := p.q("extra"); extraRaw != "" {
			exOpts, xerr := xhttpExtraFromQuery(extraRaw)
			if xerr != nil {
				return nil, xerr
			}
			for k, v := range exOpts {
				opts[k] = v
			}
		}
		tr = map[string]any{"type": "xhttp", "options": opts}
	} else {
		tr, err = transportFrom(nt, p.q("host"), p.q("path"), p.q("serviceName", "service_name"))
		if err != nil {
			return nil, err
		}
	}
	if tr != nil {
		f["transport"] = tr
	}
	fallback := server
	if tr != nil {
		if host := p.q("host"); host != "" {
			fallback = host
		} else if opts := cmap(tr, "options"); opts != nil {
			if host := cstr(opts, "host"); host != "" {
				fallback = host
			}
		}
		if fallback == server && nt != "xhttp" && nt != "splithttp" {
			if h, ok := tr["headers"].(map[string]any); ok {
				if host := cstr(h, "Host", "host"); host != "" {
					fallback = host
				}
			}
		}
	}
	if tls := tlsFrom(p, p.q("security"), false, fallback); tls != nil {
		f["tls"] = tls
	}
	return newNode("vless", p.fragment, server, port, f), nil
}

func parseTrojan(raw string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	if nt := strings.ToLower(p.q("type")); nt == "xhttp" || nt == "splithttp" {
		return nil, &unsupportedError{reason: ReasonUnsupportedTransport, detail: "unsupported transport: " + nt}
	}
	pw := p.user
	if p.hasPass {
		pw = p.user + ":" + p.pass
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"password": pw}
	tr, err := transportFrom(p.q("type"), p.q("host"), p.q("path"), p.q("serviceName", "service_name"))
	if err != nil {
		return nil, err
	}
	if tr != nil {
		f["transport"] = tr
	}
	fallback := server
	if tr != nil {
		if host := p.q("host"); host != "" {
			fallback = host
		} else if h, ok := tr["headers"].(map[string]any); ok {
			if host := cstr(h, "Host", "host"); host != "" {
				fallback = host
			}
		}
	}
	tls := tlsFrom(p, p.q("security"), true, fallback)
	if tls == nil {
		tls = map[string]any{"enabled": true}
		if fallback != "" {
			tls["server_name"] = fallback
		}
	}
	f["tls"] = tls
	return newNode("trojan", p.fragment, server, port, f), nil
}

func parseAnyTLS(raw string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	pw := p.user
	if p.hasPass {
		pw = p.user + ":" + p.pass
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"password": pw}
	if tls := tlsFrom(p, "tls", true, server); tls != nil {
		f["tls"] = tls
	} else {
		f["tls"] = map[string]any{"enabled": true, "server_name": server}
	}
	return newNode("anytls", p.fragment, server, port, f), nil
}

func parseHysteria2(raw string) (*Node, error) {
	// 主机后可以直接写多端口:hy2://pw@host:443,5000-6000/?...
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	pw := p.user
	if p.hasPass {
		pw = p.user + ":" + p.pass
	}
	hop := p.q("mport")
	if strings.ContainsAny(p.port, ",-") {
		// 511:主端口取第一段,跳跃端口保留整个 URI 端口列表(查询参数 mport 优先)。
		hop = firstNonEmpty(hop, p.port)
		first := p.port
		if j := strings.IndexAny(first, ",-"); j >= 0 {
			first = first[:j]
		}
		p.port = first
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"password": pw}
	if tls := tlsFrom(p, "tls", true, server); tls != nil {
		f["tls"] = tls
	} else {
		f["tls"] = map[string]any{"enabled": true, "server_name": server}
	}
	if o := p.q("obfs"); o != "" && !strings.EqualFold(o, "none") {
		obfs := map[string]any{"type": o}
		if op := p.qRaw("obfs-password", "obfs_password"); op != "" {
			obfs["password"] = op
		}
		f["obfs"] = obfs
	}
	if ports := normalizeHopPorts(hop); len(ports) > 0 {
		f["server_ports"] = ports
		if iv := normalizeHopInterval(p.q("hop-interval", "hopInterval", "hop_interval")); iv != "" {
			f["hop_interval"] = iv
		}
	}
	return newNode("hysteria2", p.fragment, server, port, f), nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func parseTUIC(raw string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"uuid": p.user, "password": p.pass}
	if cc := p.qRaw("congestion_control"); cc != "" {
		f["congestion_control"] = cc
	}
	if tls := tlsFrom(p, "tls", true, server); tls != nil {
		f["tls"] = tls
	} else {
		f["tls"] = map[string]any{"enabled": true, "server_name": server}
	}
	return newNode("tuic", p.fragment, server, port, f), nil
}

func printableText(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// decodeSocksWholeBase64 处理 socks://BASE64(user:pass@host:port) 旧写法。
func decodeSocksWholeBase64(raw string) string {
	i := strings.Index(raw, "://")
	if i < 0 {
		return raw
	}
	rest := raw[i+3:]
	cut := len(rest)
	for _, sep := range []string{"#", "?"} {
		if j := strings.Index(rest, sep); j >= 0 && j < cut {
			cut = j
		}
	}
	auth := rest[:cut]
	if auth == "" || strings.ContainsAny(auth, "@:") {
		return raw
	}
	cands := []string{auth, strings.TrimRight(auth, "/")}
	for _, c := range cands {
		d, ok := decodeBase64(c)
		if ok && printableText(d) && strings.ContainsAny(d, "@:") {
			return raw[:i+3] + d + rest[cut:]
		}
	}
	return raw
}

func parseSocks(raw string, version string) (*Node, error) {
	raw = decodeSocksWholeBase64(raw)
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	user, pass := p.user, p.pass
	// 常见写法:socks://BASE64(user:pass)@host:port
	if !p.hasPass && user != "" {
		if d, ok := decodeBase64(user); ok && strings.Contains(d, ":") {
			kv := strings.SplitN(d, ":", 2)
			user, pass = kv[0], kv[1]
		}
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{}
	if user != "" {
		f["username"] = user
	}
	if pass != "" {
		f["password"] = pass
	}
	if version != "" && version != "5" {
		f["version"] = version
	}
	return newNode("socks", p.fragment, server, port, f), nil
}

func parseHTTPProxy(raw string, secure bool) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	def := 80
	if secure {
		def = 443
	}
	server, port, err := p.endpoint(def)
	if err != nil {
		return nil, err
	}
	f := map[string]any{}
	if p.user != "" {
		f["username"] = p.user
	}
	if p.pass != "" {
		f["password"] = p.pass
	}
	if secure {
		tls := map[string]any{"enabled": true}
		if sni := p.q("sni"); sni != "" {
			tls["server_name"] = sni
		}
		f["tls"] = tls
	}
	return newNode("http", p.fragment, server, port, f), nil
}

// parseSS 支持 SIP002(ss://BASE64(method:pw)@host:port 与 ss://method:pw@host:port,可带 ?plugin=)
// 以及旧写法 ss://BASE64(method:pw@host:port)。
func parseSS(raw string) (*Node, error) {
	body := raw[len("ss://"):]
	frag := ""
	if j := strings.Index(body, "#"); j >= 0 {
		frag, _ = url.PathUnescape(body[j+1:])
		body = body[:j]
	}
	// 旧写法:没有 @,整段是 base64
	if !strings.Contains(body, "@") {
		q := ""
		if j := strings.Index(body, "?"); j >= 0 {
			q, body = body[j+1:], body[:j]
		}
		d, ok := decodeBase64(strings.TrimRight(body, "/"))
		if !ok {
			return nil, fmt.Errorf("无法解码")
		}
		raw = "ss://" + d
		if q != "" {
			raw += "?" + q
		}
	} else {
		raw = "ss://" + body
	}
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	method, pw := p.user, p.pass
	if !p.hasPass { // userinfo 是 base64(method:password)
		d, ok := decodeBase64(p.user)
		if !ok || !strings.Contains(d, ":") {
			return nil, fmt.Errorf("缺少加密方式或密码")
		}
		kv := strings.SplitN(d, ":", 2)
		method, pw = kv[0], kv[1]
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"method": method, "password": pw}
	if pl := p.q("plugin"); pl != "" {
		name, opts := pl, ""
		if j := strings.Index(pl, ";"); j >= 0 {
			name, opts = strings.TrimSpace(pl[:j]), pl[j+1:]
		}
		switch strings.ToLower(name) {
		case "obfs", "obfs-local", "simple-obfs", "v2ray-plugin":
			name = strings.ToLower(name)
			if name == "simple-obfs" || name == "obfs" {
				name = "obfs-local"
			}
			f["plugin"] = name
			if opts != "" {
				var keep []string
				for _, seg := range strings.Split(opts, ";") {
					if seg != "" {
						keep = append(keep, seg)
					}
				}
				if len(keep) > 0 {
					f["plugin_opts"] = strings.Join(keep, ";")
				}
			}
		default:
			return nil, &unsupportedError{reason: ReasonUnsupportedPlugin, detail: name}
		}
	}
	return newNode("shadowsocks", frag, server, port, f), nil
}

// parseVMess 解析 v2rayN 的 vmess://BASE64(JSON)。
func parseVMess(raw string) (*Node, error) {
	body := raw[len("vmess://"):]
	if j := strings.Index(body, "#"); j >= 0 {
		body = body[:j]
	}
	d, ok := decodeBase64(strings.TrimRight(body, "/"))
	if !ok {
		return nil, fmt.Errorf("无法解码")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(d), &m); err != nil {
		return nil, fmt.Errorf("不是合法的 JSON:%v", err)
	}
	// 511:VMess JSON 字段按 511 各自的取值口径:
	// - str:真值转文本(0/false/null 视为空),用于 ps/scy/net/host/path/alpn/fp 等;
	// - anyStr:标量转文本(0/false 保留),用于 sni;
	// - add/id 只接受字符串(add:null/非串按缺服务器处理,id 非串报错、id:null 视空)。
	str := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return v
		case float64:
			if v == 0 {
				return ""
			}
			return strconv.FormatFloat(v, 'f', -1, 64)
		case bool:
			if v {
				return "true"
			}
			return ""
		}
		return ""
	}
	anyStr := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(v)
		}
		return ""
	}
	trim := func(k string) string { return strings.TrimSpace(str(k)) }
	server, _ := m["add"].(string)
	if server == "" {
		return nil, fmt.Errorf("缺少服务器地址")
	}
	port, err := parsePort(str("port"))
	if err != nil {
		return nil, err
	}
	id := ""
	if v, ok := m["id"]; ok && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("id 类型不对")
		}
		id = s
	}
	alter, err := parseVMessAid(str("aid"))
	if err != nil {
		return nil, err
	}
	f := map[string]any{"uuid": id, "alter_id": alter}
	sc := str("scy")
	if sc == "" {
		sc = "auto"
	}
	f["security"] = sc
	pathVal := trim("path")
	hostVal := ""
	hostSNI := ""
	if hv, ok := m["host"]; ok && hv != nil {
		switch x := hv.(type) {
		case string:
			hostVal = strings.TrimSpace(x)
			hostSNI = hostVal
		case float64:
			if x != 0 {
				return nil, fmt.Errorf("host 类型不对")
			}
			hostSNI = "0"
		case bool:
			if x {
				return nil, fmt.Errorf("host 类型不对")
			}
			hostSNI = "false"
		}
	}
	netVal := trim("net")
	// 511:VMess JSON 不接受 xhttp/splithttp(与 VLESS/Ant 分享链接不同)。
	switch strings.ToLower(netVal) {
	case "xhttp", "splithttp":
		return nil, &unsupportedError{reason: ReasonUnsupportedTransport, detail: "unsupported transport: " + netVal}
	}
	service := ""
	if strings.EqualFold(netVal, "grpc") {
		service = strings.TrimLeft(pathVal, "/")
	}
	tr, err := transportFrom(netVal, hostVal, pathVal, service)
	if err != nil {
		return nil, err
	}
	if tr != nil {
		f["transport"] = tr
	}
	if t := strings.ToLower(trim("tls")); t == "tls" || t == "reality" {
		tls := map[string]any{"enabled": true}
		sni := strings.TrimSpace(anyStr("sni"))
		if sni == "" && strings.ToLower(netVal) != "tcp" {
			sni = hostSNI
		}
		if sni != "" {
			tls["server_name"] = sni
		}
		if a := trim("alpn"); a != "" {
			tls["alpn"] = splitList(a)
		}
		if fp := trim("fp"); fp != "" && fp != "none" {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": normalizeUtlsFingerprint(fp)}
		}
		if t := strings.ToLower(trim("allowInsecure")); t == "1" || t == "true" {
			tls["insecure"] = true
		} else if t := strings.ToLower(trim("insecure")); t == "1" || t == "true" {
			tls["insecure"] = true
		}
		f["tls"] = tls
	}
	return newNode("vmess", str("ps"), server, port, f), nil
}
