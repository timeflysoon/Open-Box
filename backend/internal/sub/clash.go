package sub

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrClashInvalid 表示内容像 Clash 配置,但 proxies 部分的 YAML 读不懂(语法错误、用了不支持的写法)。
var ErrClashInvalid = errors.New("Clash 订阅无法解析")

var clashMarker = regexp.MustCompile(`(?m)^proxies\s*:`)
var clashHostsMarker = regexp.MustCompile(`(?m)^hosts\s*:`)

func looksLikeClash(text string) bool { return clashMarker.MatchString(text) }

// Clash 里不是真节点的条目,直接忽略(不算「没能导入」)。
var clashNonNode = map[string]bool{
	"direct": true, "reject": true, "reject-drop": true, "pass": true, "dns": true, "compatible": true,
}

// extractProxiesSection 从整份 Clash 配置里切出顶层 proxies 段。
// 只解析这一段:配置里其它部分(规则、DNS、多行文本)用了什么 YAML 写法都不影响订阅导入。
func extractProxiesSection(text string) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, l := range lines {
		if clashMarker.MatchString(strings.TrimRight(l, "\r")) {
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
	// 保留 proxies 段之前的顶层锚点定义(如 base: &b {...}),proxies 里的 <<: *b 才能解析。
	var anchors []string
	for i := 0; i < start; i++ {
		l := strings.TrimRight(lines[i], "\r")
		if l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '#' {
			continue
		}
		if strings.Contains(l, "&") {
			anchors = append(anchors, l)
			for j := i + 1; j < start; j++ {
				lj := strings.TrimRight(lines[j], "\r")
				if lj == "" || lj[0] == ' ' || lj[0] == '\t' || lj[0] == '#' {
					if lj != "" {
						anchors = append(anchors, lj)
					}
					continue
				}
				break
			}
		}
	}
	if len(anchors) > 0 {
		return strings.Join(append(anchors, lines[start:end]...), "\n")
	}
	return strings.Join(lines[start:end], "\n")
}

// parseClash 解析 Clash / Mihomo 配置里的 proxies。proxy-providers 不处理(那是别的订阅地址)。
// extractTopSection 从整份 Clash 配置里切出某个顶层段（如 hosts），到下一个顶层键为止。
// parseClashHostsMap 解析顶层 hosts 映射（#1149）：域名 → IP。支持 Clash 的
// 通配写法 `+.example.com`（自身及子域）和 `*.example.com`（仅子域）。
func parseClashHostsMap(text string) map[string]string {
	sec := extractTopSection(text, clashHostsMarker)
	if sec == "" {
		return nil
	}
	v, err := parseYAML(sec)
	if err != nil {
		return nil
	}
	top, _ := v.(map[string]any)
	hm, _ := top["hosts"].(map[string]any)
	if len(hm) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, raw := range hm {
		var val string
		switch x := raw.(type) {
		case string:
			val = strings.TrimSpace(x)
		case yamlNumber:
			val = strings.TrimSpace(string(x))
		}
		if k = strings.TrimSpace(k); k != "" && val != "" {
			out[strings.ToLower(k)] = val
		}
	}
	return out
}

// applyClashHosts 按 hosts 映射改写节点 server（先精确匹配，再通配匹配）。
func applyClashHosts(hosts map[string]string, server string) string {
	if len(hosts) == 0 || server == "" {
		return server
	}
	h := strings.ToLower(strings.TrimSuffix(server, "."))
	if v, ok := hosts[h]; ok {
		return v
	}
	best := ""
	bestVal := ""
	for pat, val := range hosts {
		var suffix string
		switch {
		case strings.HasPrefix(pat, "+."):
			suffix = pat[1:] // ".example.com"
			if h != pat[2:] && !strings.HasSuffix(h, suffix) {
				continue
			}
		case strings.HasPrefix(pat, "*."):
			suffix = pat[1:]
			if !strings.HasSuffix(h, suffix) || h == pat[2:] {
				continue
			}
		default:
			continue
		}
		if len(suffix) > len(best) {
			best, bestVal = suffix, val
		}
	}
	if bestVal != "" {
		return bestVal
	}
	return server
}

func parseClash(text string) (*Result, error) {
	v, err := parseYAML(extractProxiesSection(text))
	if err != nil {
		if errors.Is(err, errYAMLDuplicateKey) || errors.Is(err, errYAMLAliasNotFound) || errors.Is(err, errYAMLBadMerge) {
			return &Result{Format: FormatClash, Nodes: []Node{}, Skipped: []Skipped{}}, nil
		}
		return nil, fmt.Errorf("%w:%v", ErrClashInvalid, err)
	}
	top, _ := v.(map[string]any)
	list, _ := top["proxies"].([]any)
	res := &Result{Format: FormatClash, Nodes: []Node{}, Skipped: []Skipped{}, DNSHints: clashDNSHints(text)}
	clashHosts := parseClashHostsMap(text)
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		n, skip := clashNode(m)
		if skip != nil {
			res.Skipped = append(res.Skipped, *skip)
			continue
		}
		if n == nil {
			continue
		}
		if clashHosts != nil {
			n.Server = applyClashHosts(clashHosts, n.Server)
		}
		res.Nodes = append(res.Nodes, *n)
		if len(res.Nodes) >= MaxNodes {
			break
		}
	}
	return res, nil
}

// ---- 取值小工具 ----

// cstr 取第一个非空的标量,统一成字符串(YAML 解析器里数字都是字符串,布尔是 bool)。
func cstr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case yamlNumber:
			if s := strings.TrimSpace(string(v)); s != "" {
				return s
			}
		case bool:
			return strconv.FormatBool(v)
		}
	}
	return ""
}

// cstrRaw 取字符串原文(不 TrimSpace);数字/布尔仍转文本。用于密码/uuid/用户名等凭据字段。
func cstrRaw(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			return v
		case yamlNumber:
			return strings.TrimSpace(string(v))
		case bool:
			return strconv.FormatBool(v)
		}
	}
	return ""
}

func cbool(m map[string]any, key string) (val, set bool) {
	switch v := m[key].(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1":
			return true, true
		case "false", "0":
			return false, true
		}
	case yamlNumber:
		switch strings.TrimSpace(string(v)) {
		case "1":
			return true, true
		case "0":
			return false, true
		}
	}
	return false, false
}

func cmap(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

// clist 取字符串列表;写成逗号分隔的单个字符串也认。
func clist(m map[string]any, key string) []string {
	var out []string
	switch v := m[key].(type) {
	case []any:
		for _, e := range v {
			var s string
			switch x := e.(type) {
			case string:
				s = x
			case yamlNumber:
				s = string(x)
			}
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, e := range strings.Split(v, ",") {
			if e = strings.TrimSpace(e); e != "" {
				out = append(out, e)
			}
		}
	case yamlNumber:
		for _, e := range strings.Split(string(v), ",") {
			if e = strings.TrimSpace(e); e != "" {
				out = append(out, e)
			}
		}
	}
	return out
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// anyList 保留列表元素的 YAML 类型(字符串/数字/布尔),给 alpn 这类要原样交给内核校验的字段用。
func anyList(m map[string]any, key string) []any {
	out := []any{}
	switch v := m[key].(type) {
	case []any:
		for _, e := range v {
			switch x := e.(type) {
			case string:
				out = append(out, x)
			case yamlNumber:
				if f, err := strconv.ParseFloat(strings.TrimSpace(string(x)), 64); err == nil {
					out = append(out, f)
				}
			case bool:
				out = append(out, x)
			}
		}
	case string:
		for _, e := range strings.Split(v, ",") {
			if e = strings.TrimSpace(e); e != "" {
				out = append(out, e)
			}
		}
	case yamlNumber:
		if f, err := strconv.ParseFloat(strings.TrimSpace(string(v)), 64); err == nil {
			out = append(out, f)
		}
	case bool:
		out = append(out, v)
	}
	return out
}

// clashPortValue 按 YAML 标量类型解析端口:未加引号的数字按 YAML 语义(0123 八进制、0x 十六进制、
// 小数截断),带引号/普通字符串按十进制浮点文本解析。
func clashPortValue(raw any) (int, bool) {
	switch x := raw.(type) {
	case yamlNumber:
		s := strings.TrimSpace(string(x))
		if n, err := strconv.ParseInt(s, 0, 64); err == nil {
			return int(n), true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f), true
		}
	case string:
		if p, err := parsePort(x); err == nil {
			return p, true
		}
	}
	return 0, false
}

func yamlNumberText(s string) string {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 0, 64); err == nil {
		return strconv.FormatInt(n, 10)
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return s
}

func clashValueText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case yamlNumber:
		return yamlNumberText(string(x))
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// clashRawScalar 保留 YAML 标量类型(yamlNumber→float64, bool/string 原样)。
func clashRawScalar(v any) any {
	switch x := v.(type) {
	case yamlNumber:
		if f, err := strconv.ParseFloat(strings.TrimSpace(string(x)), 64); err == nil {
			return f
		}
	case string, bool:
		return x
	}
	return nil
}

func clashRawPath(v any) any {
	p := clashRawFirst(v)
	if s, ok := p.(string); ok {
		return strings.TrimSpace(s)
	}
	return p
}

func clashRawFirst(v any) any {
	if a, ok := v.([]any); ok {
		if len(a) > 0 {
			return clashRawScalar(a[0])
		}
		return nil
	}
	return clashRawScalar(v)
}

// ---- 节点 ----

func yamlScalarString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case yamlNumber:
		return strings.TrimSpace(string(x))
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func clashFieldTruthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case yamlNumber:
		n, err := strconv.ParseFloat(strings.TrimSpace(string(x)), 64)
		return err == nil && n != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		if s == "true" || s == "on" {
			return true
		}
		if s == "" || s == "false" || s == "no" || s == "off" {
			return false
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return n != 0
		}
		return false
	default:
		return false
	}
}

func rawClashFields(m map[string]any) map[string]any {
	fields := map[string]any{}
	for k, v := range m {
		switch k {
		case "name", "type", "server", "port":
			continue
		}
		fields[k] = v
	}
	return fields
}

func clashNodeName(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case yamlNumber:
		return strings.TrimSpace(string(x))
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func clashNode(m map[string]any) (*Node, *Skipped) {
	name := clashNodeName(m["name"])
	rawType := cstr(m, "type")
	typ := strings.ToLower(rawType)
	skip := func(reason, detail string) *Skipped {
		return &Skipped{Name: name, Type: rawType, Reason: reason, Detail: detail}
	}
	if netw := strings.ToLower(cstr(m, "network")); (netw == "xhttp" || netw == "splithttp") && (typ == "vmess" || typ == "trojan") {
		return nil, skip(ReasonUnsupportedTransport, "unsupported transport: "+netw)
	}
	switch typ {
	case "ss", "vmess", "vless", "trojan", "hysteria2", "hy2", "tuic", "anytls", "wireguard", "socks5", "http", "snell", "masque", "naive", "sudoku", "mieru":
	default:
		return nil, skip(ReasonUnsupportedType, "")
	}
	server := ""
	if raw, ok := m["server"]; ok {
		if sv, isStr := raw.(string); isStr {
			server = sv
		}
	}
	if server == "" {
		return nil, skip(ReasonInvalid, "node requires a string server")
	}
	portText := cstr(m, "port")
	if portText == "" && (typ == "hysteria2" || typ == "hy2") {
		// 只写了 ports 范围:取第一个端口当主端口
		first := strings.SplitN(strings.SplitN(cstr(m, "ports"), ",", 2)[0], "-", 2)[0]
		portText = strings.TrimSpace(first)
	}
	port, portOK := 0, false
	if typ == "naive" || typ == "sudoku" || typ == "mieru" {
		p, ok, msg := newProtoPort(typ, m)
		if msg != "" {
			return nil, skip(ReasonInvalid, msg)
		}
		port, portOK = p, ok
	}
	if !portOK {
		port, portOK = clashPortValue(m["port"])
		if !portOK {
			if _, has := m["port"]; !has || m["port"] == nil {
				if p, e := parsePort(portText); e == nil {
					port, portOK = p, true
				}
			}
		}
	}
	if typ == "masque" {
		n, ok := parseExactIntValue(m["port"])
		if !ok || n < 1 || n > 65535 {
			return nil, skip(ReasonInvalid, "invalid masque port")
		}
		port, portOK = n, true
	}
	if !portOK || port < 1 || port > 65535 {
		return nil, skip(ReasonInvalid, "invalid server_port: "+portText)
	}

	nodeType := typ
	var err error
	var fields map[string]any
	switch typ {
	case "ss":
		nodeType = "shadowsocks"
		fields, err = clashSS(m)
	case "vmess":
		fields, err = clashVMess(m)
	case "vless":
		fields, err = clashVLESS(m)
	case "trojan":
		fields, err = clashTrojan(m)
	case "hysteria2", "hy2":
		nodeType = "hysteria2"
		fields, err = clashHysteria2(m)
	case "tuic":
		fields, err = clashTUIC(m)
	case "anytls":
		fields, err = clashAnyTLS(m)
	case "wireguard":
		fields = clashWireguard(m)
	case "socks5":
		if v, ok := cbool(m, "tls"); ok && v {
			return nil, skip(ReasonInvalid, "socks5 over tls unsupported")
		}
		nodeType = "socks"
		fields = clashAuth(m)
	case "http":
		fields = clashAuth(m)
		if v, ok := cbool(m, "tls"); ok && v {
			tls := map[string]any{"enabled": true}
			if sni := cstr(m, "sni", "servername"); sni != "" {
				tls["server_name"] = sni
			} else if server := cstr(m, "server"); server != "" {
				tls["server_name"] = server
			}
			fields["tls"] = tls
		}
	case "snell":
		// 511 把 snell 当可保留的未知协议节点:字段原样带过去,并做最小校验(psk 必填;version<3 不支持 UDP)。
		if cstr(m, "psk") == "" {
			return nil, skip(ReasonInvalid, "snell requires psk")
		}
		version := 1
		if raw := yamlScalarString(m["version"]); raw != "" {
			if n, e := strconv.Atoi(raw); e == nil {
				version = n
			}
		}
		if clashFieldTruthy(m["udp"]) && version < 3 {
			ts := time.Now().UTC().Format(time.RFC3339Nano)
			return nil, skip(ReasonInvalid, fmt.Sprintf(`time="%s" level=error msg="proxy 0: snell version %d not support UDP"`, ts, version))
		}
		fields = rawClashFields(m)
	case "masque":
		fields, err = clashMasque(m)
	case "naive":
		fields, err = clashNaive(m)
	case "sudoku":
		fields, err = clashSudoku(m)
	case "mieru":
		fields, err = clashMieru(m)
	default:
		// 511:未知协议跳过为 unsupported-type(只保留 snell)。
		return nil, skip(ReasonUnsupportedType, "")
	}
	if err != nil {
		var ue *unsupportedError
		if asUnsupported(err, &ue) {
			return nil, skip(ue.reason, ue.detail)
		}
		return nil, skip(ReasonInvalid, err.Error())
	}
	n := newNode(nodeType, name, server, port, fields)
	if detail := checkReality(n); detail != "" {
		return nil, skip(ReasonInvalid, detail)
	}
	n.OriginalTag = n.Tag
	return n, nil
}

func clashAuth(m map[string]any) map[string]any {
	f := map[string]any{}
	if u := cstrRaw(m, "username"); u != "" {
		f["username"] = u
	}
	if p := cstrRaw(m, "password"); p != "" {
		f["password"] = p
	}
	return f
}

// clashTLS 生成 tls 字段。fixed 为真表示这类协议必走 TLS(trojan / hysteria2 / tuic / anytls),
// 配置里的 tls: false 不起作用;否则以配置里的 tls 为准(没写就是关)。有 reality-opts 一律开。
func clashTLS(m map[string]any, on, fixed, quic bool) map[string]any {
	reality := cmap(m, "reality-opts")
	if v, ok := cbool(m, "tls"); ok && !fixed {
		on = v
	}
	if fixed {
		on = true
	}
	if reality != nil {
		on = true
	}
	if !on {
		return nil
	}
	tls := map[string]any{"enabled": true}
	sni := cstr(m, "servername", "sni")
	if sni == "" {
		if tr, err := clashTransport(m); err == nil {
			if tt, _ := tr["type"].(string); tt == "xhttp" {
				// 530:xhttp 只认 xhttp-opts.host 作为缺省 SNI,headers.Host 不参与。
				if opts := cmap(tr, "options"); opts != nil {
					sni = cstr(opts, "host")
				}
			} else if h := cmap(tr, "headers"); h != nil {
				sni = cstr(h, "Host", "host")
			}
		}
	}
	if sni != "" {
		tls["server_name"] = sni
	}
	if a := anyList(m, "alpn"); len(a) > 0 {
		tls["alpn"] = a
	}
	if v, ok := cbool(m, "skip-cert-verify"); ok && v {
		tls["insecure"] = true
	}
	if fp := cstr(m, "client-fingerprint"); fp != "" && fp != "none" {
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": normalizeUtlsFingerprint(fp)}
	}
	if reality != nil {
		r := map[string]any{"enabled": true}
		if pk := clashValueText(reality["public-key"]); pk != "" {
			r["public_key"] = pk
		}
		if sid := clashValueText(reality["short-id"]); sid != "" {
			if norm, ok := normalizeRealityShortID(sid); ok {
				r["short_id"] = norm
			}
		}
		tls["reality"] = r
		if _, ok := tls["utls"]; !ok {
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
		}
	}
	_ = quic
	return tls
}

// clashHeaders 把 headers 映射整理成 {名: 值};值是列表时取第一个。
func clashHeaders(h map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range h {
		switch t := v.(type) {
		case string:
			if t = strings.TrimSpace(t); t != "" {
				out[k] = t
			}
		case yamlNumber:
			if f, err := strconv.ParseFloat(strings.TrimSpace(string(t)), 64); err == nil {
				out[k] = f
			}
		case bool:
			out[k] = t
		case []any:
			if len(t) > 0 {
				switch x := t[0].(type) {
				case string:
					if x = strings.TrimSpace(x); x != "" {
						out[k] = x
					}
				case yamlNumber:
					if f, err := strconv.ParseFloat(strings.TrimSpace(string(x)), 64); err == nil {
						out[k] = f
					}
				}
			}
		}
	}
	return out
}

func headerFold(h map[string]any, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

// clashTransport 按 network / *-opts 生成 transport;tcp 返回 nil。
func clashTransport(m map[string]any) (map[string]any, error) {
	network := strings.ToLower(cstr(m, "network"))
	switch network {
	case "", "tcp":
		return nil, nil
	case "ws", "websocket":
		o := cmap(m, "ws-opts")
		headers := clashHeaders(cmap(o, "headers"))
		if up, _ := cbool(o, "v2ray-http-upgrade"); up {
			t := map[string]any{"type": "httpupgrade"}
			if h := headerFold(headers, "Host"); h != "" {
				t["host"] = h
			}
			if v := clashRawPath(o["path"]); v != nil {
				t["path"] = v
			}
			return t, nil
		}
		t := map[string]any{"type": "ws"}
		if v, ok := o["path"]; ok && v != nil {
			isZeroNum := false
			if f, ok := clashRawFirst(v).(float64); ok && f == 0 {
				isZeroNum = true
			}
			if p := strings.TrimSpace(fmt.Sprint(v)); !isZeroNum && p != "" {
				t["path"] = p
			}
		}
		if len(headers) > 0 {
			t["headers"] = headers
		}
		if n, err := strconv.Atoi(cstr(o, "max-early-data")); err == nil && n > 0 {
			t["max_early_data"] = n
			hn := cstr(o, "early-data-header-name")
			if hn == "" {
				hn = "Sec-WebSocket-Protocol"
			}
			t["early_data_header_name"] = hn
		}
		return t, nil
	case "grpc":
		o := cmap(m, "grpc-opts")
		t := map[string]any{"type": "grpc"}
		if s := cstr(o, "grpc-service-name"); s != "" {
			t["service_name"] = s
		}
		return t, nil
	case "h2", "http":
		o := cmap(m, "h2-opts")
		if o == nil {
			o = cmap(m, "http-opts")
		}
		t := map[string]any{"type": "http"}
		// 462 buildClashTransport: h2/http 的 host 只取第一个，并写成 headers.Host 供 TLS 兜底。
		// 511:字符串 host trim 后进入 transport;未加引号的数字/布尔仅保留给 TLS sni 兜底,不输出 host。
		var hostVal any
		if hv, ok := o["host"]; ok && hv != nil {
			raw := hv
			if arr, ok := raw.([]any); ok {
				if len(arr) == 0 {
					raw = nil
				} else {
					raw = arr[0]
				}
			}
			switch x := raw.(type) {
			case string:
				if s := strings.TrimSpace(x); s != "" {
					hostVal = s
				}
			case yamlNumber, bool:
				hostVal = x
			}
		}
		if hostVal == nil {
			if h := clist(cmap(o, "headers"), "Host"); len(h) > 0 {
				hostVal = h[0]
			}
		}
		if hostVal != nil {
			t["headers"] = map[string]any{"Host": hostVal}
		}
		if v := clashRawPath(o["path"]); v != nil {
			t["path"] = v
		}
		if me := cstr(o, "method"); me != "" {
			t["method"] = me
		}
		return t, nil
	case "httpupgrade", "quic":
		return map[string]any{"type": network}, nil
	case "xhttp", "splithttp":
		opts, err := clashXHTTPOptions(m)
		if err != nil {
			return nil, err
		}
		// 530:选项整体放进 transport.options(Mihomo 的 xhttp-opts 形状,键名保持 kebab-case)。
		return map[string]any{"type": "xhttp", "options": opts}, nil
	}
	return nil, &unsupportedError{reason: ReasonUnsupportedTransport, detail: "unsupported transport: " + network}
}

func clashSS(m map[string]any) (map[string]any, error) {
	method, pw := cstrRaw(m, "cipher"), cstrRaw(m, "password")
	f := map[string]any{"method": method, "password": pw}
	opts := cmap(m, "plugin-opts")
	switch plugin := strings.ToLower(cstr(m, "plugin")); plugin {
	case "":
	case "obfs", "obfs-local", "simple-obfs":
		f["plugin"] = "obfs-local"
		mode := cstrRaw(opts, "mode")
		if mode == "" {
			mode = "http"
		}
		po := "obfs=" + mode
		if h := cstrRaw(opts, "host"); h != "" {
			po += ";obfs-host=" + h
		}
		f["plugin_opts"] = po
	case "v2ray-plugin":
		f["plugin"] = "v2ray-plugin"
		mode := cstrRaw(opts, "mode")
		if mode == "" {
			mode = "websocket"
		}
		po := "mode=" + mode
		if h := cstrRaw(opts, "host"); h != "" {
			po += ";host=" + h
		}
		if p := cstrRaw(opts, "path"); p != "" {
			po += ";path=" + p
		}
		if tls, _ := cbool(opts, "tls"); tls {
			po += ";tls"
		}
		if v, ok := opts["mux"]; ok {
			if b, isBool := v.(bool); (isBool && !b) || fmt.Sprint(v) == "0" || fmt.Sprint(v) == "false" {
				po += ";mux=0"
			}
		}
		f["plugin_opts"] = po
	default:
		return nil, &unsupportedError{reason: ReasonUnsupportedPlugin, detail: plugin}
	}
	return f, nil
}

func clashVMess(m map[string]any) (map[string]any, error) {
	id := cstrRaw(m, "uuid")
	alter, _ := strconv.Atoi(cstr(m, "alterId", "alter-id", "alter_id"))
	f := map[string]any{"uuid": id, "alter_id": alter}
	f["security"] = cstrRaw(m, "cipher")
	if f["security"] == "" {
		f["security"] = "auto"
	}
	if err := clashStream(m, f, false); err != nil {
		return nil, err
	}
	return f, nil
}

func clashVLESS(m map[string]any) (map[string]any, error) {
	id := cstrRaw(m, "uuid")
	if enc := cstr(m, "encryption"); enc != "" && !strings.EqualFold(enc, "none") {
		return nil, &unsupportedError{reason: ReasonUnsupportedType, detail: "vless encryption"}
	}
	f := map[string]any{"uuid": id}
	if flow := normalizeVlessFlow(cstr(m, "flow")); flow != "" {
		f["flow"] = flow
	}
	if err := clashStream(m, f, false); err != nil {
		return nil, err
	}
	return f, nil
}

func clashTrojan(m map[string]any) (map[string]any, error) {
	pw := cstrRaw(m, "password")
	f := map[string]any{"password": pw}
	if err := clashStream(m, f, true); err != nil {
		return nil, err
	}
	return f, nil
}

// clashStream 写入 tls 与 transport。
func clashStream(m, f map[string]any, tlsFixed bool) error {
	tr, err := clashTransport(m)
	if err != nil {
		return err
	}
	if tr != nil {
		f["transport"] = tr
	}
	if tls := clashTLS(m, false, tlsFixed, false); tls != nil {
		f["tls"] = tls
	}
	return nil
}

func clashHysteria2(m map[string]any) (map[string]any, error) {
	pw := cstrRaw(m, "password")
	f := map[string]any{"password": pw}
	f["tls"] = clashTLS(m, true, true, true)
	if o := cstr(m, "obfs"); o != "" && !strings.EqualFold(o, "none") {
		obfs := map[string]any{"type": o}
		if op := cstrRaw(m, "obfs-password"); op != "" {
			obfs["password"] = op
		}
		f["obfs"] = obfs
	}
	if ports := normalizeHopPorts(cstr(m, "ports", "mport")); len(ports) > 0 {
		f["server_ports"] = ports
		if iv := normalizeHopInterval(cstr(m, "hop-interval")); iv != "" {
			f["hop_interval"] = iv
		}
	}
	return f, nil
}

func clashWireguard(m map[string]any) map[string]any {
	f := map[string]any{}
	if v := cstr(m, "private-key", "private_key"); v != "" {
		f["private_key"] = v
	}
	if v := cstr(m, "public-key", "public_key"); v != "" {
		f["peer_public_key"] = v
	}
	addrs := []any{}
	if v := cstr(m, "ip", "ipv4"); v != "" {
		addrs = append(addrs, v)
	}
	if v := cstr(m, "ipv6"); v != "" {
		addrs = append(addrs, v)
	}
	f["local_address"] = addrs
	if v := cstr(m, "preshared-key", "pre-shared-key", "preshared_key"); v != "" {
		f["pre_shared_key"] = v
	}
	if n, ok := positiveInt(m["mtu"]); ok {
		f["mtu"] = n
	}
	if n, ok := positiveInt(m["workers"]); ok && n <= 65535 {
		f["workers"] = n
	}
	for _, key := range []string{"persistent-keepalive", "persistent_keepalive"} {
		if n, ok := positiveInt(m[key]); ok && n <= 65535 {
			f["persistent_keepalive_interval"] = n
			break
		}
	}
	if reserved := clashWireguardReserved(m["reserved"]); len(reserved) == 3 {
		f["reserved"] = reserved
	}
	if allowed := clashStringList(m["allowed-ips"], m["allowed_ips"]); len(allowed) > 0 {
		f["allowed_ips"] = allowed
	}
	if amnezia := clashAmneziaOptions(m); len(amnezia) > 0 {
		f["amnezia"] = amnezia
	}
	return f
}

func clashWireguardReserved(v any) []int {
	var out []int
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			n, ok := positiveIntOrZero(item)
			if !ok || n > 255 {
				return nil
			}
			out = append(out, n)
		}
	case string:
		for _, part := range strings.Split(x, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || n < 0 || n > 255 {
				return nil
			}
			out = append(out, n)
		}
	}
	return out
}

func positiveIntOrZero(v any) (int, bool) {
	if n, ok := positiveInt(v); ok {
		return n, true
	}
	if f, ok := v.(float64); ok && f == 0 {
		return 0, true
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) == "0" {
		return 0, true
	}
	return 0, false
}

func clashStringList(values ...any) []any {
	for _, v := range values {
		switch x := v.(type) {
		case []any:
			out := make([]any, 0, len(x))
			for _, item := range x {
				if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				return out
			}
		case string:
			out := []any{}
			for _, part := range strings.Split(x, ",") {
				if s := strings.TrimSpace(part); s != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

func clashAmneziaOptions(m map[string]any) map[string]any {
	source, _ := m["amnezia-wg-option"].(map[string]any)
	if source == nil {
		source, _ = m["amnezia_wg_option"].(map[string]any)
	}
	if source == nil {
		// 部分 Clash 订阅把 AmneziaWG 参数平铺在节点上。
		source = m
	}
	keys := []string{"jc", "jmin", "jmax", "s1", "s2", "h1", "h2", "h3", "h4"}
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := source[k]; ok {
			if n, ok := positiveInt(v); ok {
				out[k] = n
			}
		}
	}
	for _, k := range []string{"i1", "i2", "i3", "i4", "i5"} {
		if v, ok := source[k].(string); ok && strings.TrimSpace(v) != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	// jmin/jmax 必须满足 jmin <= jmax；不合法时整组丢弃，避免生成内核拒绝的配置。
	if jmin, ok1 := out["jmin"].(int); ok1 {
		if jmax, ok2 := out["jmax"].(int); ok2 && jmin > jmax {
			return nil
		}
	}
	return out
}

func clashTUIC(m map[string]any) (map[string]any, error) {
	id := cstrRaw(m, "uuid")
	if id == "" && cstr(m, "token") != "" {
		return nil, &unsupportedError{reason: ReasonUnsupportedType, detail: "tuic v4"}
	}
	f := map[string]any{"uuid": id, "password": cstrRaw(m, "password")}
	if cc := cstrRaw(m, "congestion-controller", "congestion-control", "congestion_control"); cc != "" {
		f["congestion_control"] = cc
	}
	f["tls"] = clashTLS(m, true, true, true)
	return f, nil
}

func clashAnyTLS(m map[string]any) (map[string]any, error) {
	pw := cstrRaw(m, "password")
	f := map[string]any{"password": pw}
	f["tls"] = clashTLS(m, true, true, false)
	return f, nil
}
