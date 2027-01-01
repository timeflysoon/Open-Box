package subshare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"gopkg.in/yaml.v3"
)

// 公开 /sub/<token> 下发(STATUS 2026-11-04 授权;对齐上游「凭 token 取订阅」的行为,实现自写)。

var (
	// ErrPublicNotFound 统一 404:token 不对、分享停用、没有节点等。
	ErrPublicNotFound = errors.New("not found")
	ErrPublicDisabled = errors.New("disabled")
	// ErrPublicLocked 限速。
	ErrPublicLocked = errors.New("locked")
	// ErrUpstream 上游订阅不可用(511 返回 502)。
	ErrUpstream = errors.New("上游订阅暂时无法获取")
)

// NodesFor 返回某几份订阅里的启用节点(调用方用订阅服务实现)。
type NodesFor func(ctx context.Context, subscriptionIDs []string) ([]sub.Node, *sub.Usage, error)

// Public 是对外下发服务。
type Public struct {
	Shares  *Service
	Nodes   NodesFor
	Sources SourcesFor
	Now     func() time.Time
	// 限速与缓存
	mu       sync.Mutex
	fails    map[string]failEntry
	cache    map[string]cacheEntry
	inflight int
}

type failEntry struct {
	n     int
	until time.Time
}

type cacheEntry struct {
	body     []byte
	etag     string
	userinfo string
	at       time.Time
	key      string
}

func (p *Public) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func tokenHash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func validPublicToken(tok string) bool {
	if len(tok) < minTokenLen || len(tok) > maxTokenLen {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (p *Public) findByToken(ctx context.Context, tok string) (Share, error) {
	if !validPublicToken(tok) {
		return Share{}, ErrPublicNotFound
	}
	list, err := p.Shares.List(ctx)
	if err != nil {
		return Share{}, err
	}
	want := tokenHash(tok)
	for _, sh := range list {
		sum := sha256.Sum256([]byte(sh.Token))
		if hex.EncodeToString(sum[:]) == want {
			if !sh.Enabled {
				return Share{}, ErrPublicDisabled
			}
			return sh, nil
		}
	}
	return Share{}, ErrPublicNotFound
}

func (p *Public) rateOK(ip string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fails == nil {
		p.fails = map[string]failEntry{}
	}
	e := p.fails[ip]
	if e.until.After(p.now()) {
		return ErrPublicLocked
	}
	return nil
}

func (p *Public) rateFail(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fails == nil {
		p.fails = map[string]failEntry{}
	}
	e := p.fails[ip]
	e.n++
	// 10 次后锁 1 分钟起
	if e.n >= 10 {
		d := time.Minute
		for i := 10; i < e.n && d < 15*time.Minute; i++ {
			d *= 2
		}
		if d > 15*time.Minute {
			d = 15 * time.Minute
		}
		e.until = p.now().Add(d)
	}
	p.fails[ip] = e
}

func (p *Public) rateOK2(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.fails, ip)
}

// DetectFormatEx 解析显式 ?format= 与 UA，按 511 实测规则：
// UA/format 任一含 clash 或 mihomo -> clash；仅 singbox/sing-box -> application/json；
// base64 -> sing-box JSON 的 base64；其余（含未知值）-> sing-box JSON text/plain。
func DetectFormatEx(format, ua string) (string, bool) {
	f := strings.ToLower(strings.TrimSpace(format))
	u := strings.ToLower(ua)
	if strings.Contains(f, "clash") || strings.Contains(f, "mihomo") || strings.Contains(u, "clash") || strings.Contains(u, "mihomo") {
		return "clash", f != ""
	}
	if f == "base64" {
		return "base64", true
	}
	if f == "singbox" || f == "sing-box" {
		return "singbox", true
	}
	return "default", f != ""
}

// DetectFormat 保留旧调用方的行为;新 handler 用 DetectFormatEx。
func DetectFormat(format, ua string) string {
	f := strings.ToLower(strings.TrimSpace(format))
	switch f {
	case "singbox", "sing-box", "sfa", "sfm", "sfi":
		return "singbox"
	case "clash", "clashmeta", "mihomo":
		return "clash"
	case "base64", "v2ray", "links", "":
		if f == "" {
			ua = strings.ToLower(ua)
			if strings.Contains(ua, "clash") || strings.Contains(ua, "mihomo") {
				return "clash"
			}
			if strings.Contains(ua, "sing-box") || strings.Contains(ua, "sfa") || strings.Contains(ua, "sfm") {
				return "singbox"
			}
		}
		return "base64"
	default:
		return "base64"
	}
}

// Result 是一次公开下发的结果。
type Result struct {
	Body        []byte
	ContentType string
	ETag        string
	Userinfo    string
}

// Serve 生成订阅正文。format 已是 DetectFormat 的结果。
func (p *Public) Serve(ctx context.Context, token, format, ip string) (Result, error) {
	if err := p.rateOK(ip); err != nil {
		return Result{}, err
	}
	sh, err := p.findByToken(ctx, token)
	if err != nil {
		p.rateFail(ip)
		if errors.Is(err, ErrPublicDisabled) {
			return Result{}, ErrPublicDisabled
		}
		return Result{}, ErrPublicNotFound
	}
	if p.Nodes == nil {
		p.rateFail(ip)
		return Result{}, ErrPublicNotFound
	}
	nodes, usage, err := p.Nodes(ctx, sh.SubscriptionIDs)
	if err != nil {
		p.rateFail(ip)
		return Result{}, ErrUpstream
	}
	if len(nodes) == 0 {
		p.rateFail(ip)
		return Result{}, p.upstreamError(ctx, sh)
	}
	p.rateOK2(ip)

	if format == "default" {
		body, err := buildSingBox(nodes)
		if err != nil {
			return Result{}, ErrPublicNotFound
		}
		return Result{Body: body, ContentType: "text/plain; charset=utf-8"}, nil
	}

	cacheKey := fmt.Sprintf("%s|%s|%d", sh.ID, format, sh.UpdatedAt)
	if nb, err := json.Marshal(nodes); err == nil {
		sum := sha256.Sum256(nb)
		cacheKey += "|" + hex.EncodeToString(sum[:8])
	}
	for _, n := range nodes {
		cacheKey += "|" + n.Tag
	}

	p.mu.Lock()
	if p.cache != nil {
		if c, ok := p.cache[sh.ID+"|"+format]; ok && c.key == cacheKey {
			out := Result{Body: c.body, ContentType: ctype(format)}
			p.mu.Unlock()
			return out, nil
		}
	}
	if p.inflight >= 2 {
		p.mu.Unlock()
		// 简单等待
		time.Sleep(50 * time.Millisecond)
		p.mu.Lock()
	}
	p.inflight++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.inflight--
		p.mu.Unlock()
	}()

	var body []byte
	switch format {
	case "singbox":
		body, err = buildSingBox(nodes)
	case "clash":
		body, err = buildClash(nodes)
	default:
		body, err = buildBase64(nodes)
	}
	if err != nil {
		return Result{}, ErrPublicNotFound
	}
	_ = usage
	p.mu.Lock()
	if p.cache == nil {
		p.cache = map[string]cacheEntry{}
	}
	p.cache[sh.ID+"|"+format] = cacheEntry{body: body, key: cacheKey, at: p.now()}
	p.mu.Unlock()
	return Result{Body: body, ContentType: ctype(format)}, nil
}

func ctype(format string) string {
	switch format {
	case "singbox":
		return "application/json; charset=utf-8"
	case "clash":
		return "text/yaml; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}

func formatUserinfo(u *sub.Usage) string {
	if u == nil {
		return ""
	}
	parts := []string{}
	if u.Upload != nil {
		parts = append(parts, fmt.Sprintf("upload=%d", *u.Upload))
	}
	if u.Download != nil {
		parts = append(parts, fmt.Sprintf("download=%d", *u.Download))
	}
	if u.Total != nil {
		parts = append(parts, fmt.Sprintf("total=%d", *u.Total))
	}
	if u.Expire != nil {
		parts = append(parts, fmt.Sprintf("expire=%d", *u.Expire))
	}
	return strings.Join(parts, "; ")
}

func buildSingBox(nodes []sub.Node) ([]byte, error) {
	outs := make([]any, 0, len(nodes))
	eps := make([]any, 0)
	for _, n := range nodes {
		if sub.IsMihomoOnlyNode(n) {
			continue
		}
		if n.Type == "wireguard" {
			eps = append(eps, buildWireguardEndpoint(n))
			continue
		}
		o := map[string]any{"tag": n.Tag, "type": n.Type, "server": n.Server, "server_port": n.ServerPort}
		for k, v := range publicEmitFields(n) {
			o[k] = v
		}
		outs = append(outs, o)
	}
	doc := map[string]any{"outbounds": outs}
	if len(eps) > 0 {
		doc["endpoints"] = eps
	}
	return json.MarshalIndent(doc, "", "  ")
}

func buildWireguardEndpoint(n sub.Node) map[string]any {
	f := publicEmitFields(n)
	peer := map[string]any{
		"address":     n.Server,
		"port":        n.ServerPort,
		"public_key":  f["peer_public_key"],
		"allowed_ips": []any{"0.0.0.0/0", "::/0"},
	}
	if v, ok := f["pre_shared_key"]; ok && v != nil && fmt.Sprint(v) != "" {
		peer["pre_shared_key"] = v
	}
	addrs := []any{}
	if list, ok := f["local_address"].([]any); ok {
		for _, a := range list {
			addrs = append(addrs, wireguardPrefix(fmt.Sprint(a)))
		}
	}
	out := map[string]any{"type": "wireguard", "system": false, "address": addrs, "peers": []any{peer}, "tag": n.Tag}
	if v, ok := f["private_key"]; ok {
		out["private_key"] = v
	}
	if mtu, ok := publicWireguardMTU(f["mtu"]); ok {
		out["mtu"] = mtu
	}
	return out
}

func publicWireguardMTU(v any) (int, bool) {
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
		if x > 0 && x <= float64(1<<53) && x == float64(int64(x)) {
			return int(x), true
		}
	case string:
		s := strings.TrimSpace(x)
		if s != "" {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

func wireguardPrefix(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "/") {
		return s
	}
	if strings.Contains(s, ":") {
		return s + "/128"
	}
	return s + "/32"
}

// publicEmitFields 按 462 emit-outbound/buildTls 的口径处理公开下发字段，不修改存储节点。
func publicEmitFields(n sub.Node) map[string]any {
	f := map[string]any{}
	for k, v := range n.Fields {
		f[k] = v
	}
	if tls, ok := f["tls"].(map[string]any); ok {
		t := map[string]any{}
		for k, v := range tls {
			t[k] = v
		}
		if enabled, has := t["enabled"].(bool); !has || enabled {
			reality, isReality := t["reality"].(map[string]any)
			if isReality && reality != nil {
				if en, ok := reality["enabled"].(bool); !ok || en {
					r := map[string]any{}
					for k, v := range reality {
						r[k] = v
					}
					if sid, ok := r["short_id"]; ok {
						if s, valid := normalizeShortID(fmt.Sprint(sid)); valid {
							r["short_id"] = s
						} else {
							delete(r, "short_id")
						}
					}
					t["reality"] = r
					t["utls"] = normalizePublicUtls(t["utls"])
					delete(t, "insecure")
				}
			} else {
				t["insecure"] = true
				if u, ok := t["utls"]; ok {
					t["utls"] = normalizePublicUtls(u)
				}
				if n.Type == "hysteria2" || n.Type == "tuic" {
					delete(t, "utls")
				}
			}
			if tr, ok := f["transport"].(map[string]any); ok {
				if typ, _ := tr["type"].(string); typ == "ws" || typ == "httpupgrade" {
					if alpn, ok := t["alpn"].([]any); ok && len(alpn) > 0 {
						t["alpn"] = []any{"http/1.1"}
					}
				}
			}
		}
		f["tls"] = t
	}
	if n.Type == "vmess" {
		if sc, ok := f["security"].(string); !ok || sc == "" {
			f["security"] = "auto"
		}
	}
	if tr, ok := f["transport"].(map[string]any); ok {
		f["transport"] = publicEmitTransport(tr)
	}
	return f
}

func publicStrings(v any) []any {
	out := []any{}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s := strings.TrimSpace(fmt.Sprint(e)); s != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, e := range x {
			if s := strings.TrimSpace(e); s != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, e := range strings.Split(x, ",") {
			if s := strings.TrimSpace(e); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func publicEmitTransport(tr map[string]any) map[string]any {
	typ, _ := tr["type"].(string)
	out := map[string]any{}
	switch typ {
	case "http":
		out["type"] = "http"
		host := publicStrings(tr["host"])
		if len(host) == 0 {
			if h, ok := tr["headers"].(map[string]any); ok {
				host = publicStrings(h["Host"])
				if len(host) == 0 {
					host = publicStrings(h["host"])
				}
			}
		}
		if len(host) > 0 {
			out["host"] = host
		}
		if p, ok := tr["path"]; ok {
			out["path"] = p
		}
		if m, ok := tr["method"]; ok {
			out["method"] = m
		}
		if h, ok := tr["headers"].(map[string]any); ok {
			rest := map[string]any{}
			for k, v := range h {
				if !strings.EqualFold(k, "host") {
					rest[k] = v
				}
			}
			if len(rest) > 0 {
				out["headers"] = rest
			}
		}
	case "httpupgrade":
		out["type"] = "httpupgrade"
		host := publicStrings(tr["host"])
		if len(host) == 0 {
			if h, ok := tr["headers"].(map[string]any); ok {
				host = publicStrings(h["Host"])
			}
		}
		if len(host) > 0 {
			out["host"] = host[0]
		}
		if p, ok := tr["path"]; ok {
			out["path"] = p
		}
		if h, ok := tr["headers"].(map[string]any); ok {
			rest := map[string]any{}
			for k, v := range h {
				if !strings.EqualFold(k, "host") {
					rest[k] = v
				}
			}
			if len(rest) > 0 {
				out["headers"] = rest
			}
		}
	case "grpc":
		out["type"] = "grpc"
		name, _ := tr["service_name"].(string)
		if name == "" {
			name, _ = tr["path"].(string)
		}
		if name != "" {
			out["service_name"] = strings.TrimLeft(name, "/")
		}
	default:
		for k, v := range tr {
			out[k] = v
		}
	}
	return out
}

func normalizePublicUtls(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return map[string]any{"enabled": true, "fingerprint": "chrome"}
	}
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	if en, ok := out["enabled"].(bool); ok && !en {
		return map[string]any{"enabled": true, "fingerprint": "chrome"}
	}
	fp := "chrome"
	if v, ok := out["fingerprint"]; ok && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
		fp = strings.TrimSpace(fmt.Sprint(v))
		if strings.EqualFold(fp, "unsafe") {
			fp = "chrome"
		}
	}
	out["enabled"] = true
	out["fingerprint"] = fp
	return out
}

func normalizeShortID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" || s == "undefined" || len(s) > 16 {
		return "", false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", false
		}
	}
	return s, true
}

func buildBase64(nodes []sub.Node) ([]byte, error) {
	b, err := buildSingBox(nodes)
	if err != nil {
		return nil, err
	}
	return []byte(base64.StdEncoding.EncodeToString(b)), nil
}

func buildClash(nodes []sub.Node) ([]byte, error) {
	proxies := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		proxies = append(proxies, clashProxy(n))
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(4)
	if err := enc.Encode(map[string]any{"proxies": proxies}); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return b.Bytes(), nil
}

// clashProxy 对应 462 engine/subscription-share-names.mjs 的 toClashProxy：
// 保留连接参数（TLS/SNI/insecure/utls/reality/transport/plugin、vmess、wireguard），不能只输出账号密码。
func clashProxy(n sub.Node) map[string]any {
	fields := publicEmitFields(n)
	typ := clashType(n.Type)
	p := map[string]any{"name": n.Tag, "type": typ, "server": n.Server, "port": n.ServerPort}
	if n.Type == "naive" || n.Type == "sudoku" || n.Type == "mieru" {
		for k, v := range fields {
			if k == "ech_opts" {
				p["ech-opts"] = publicECHOpts(v)
				continue
			}
			p[strings.ReplaceAll(k, "_", "-")] = v
		}
		if n.Type == "mieru" {
			if pr, _ := fields["port_range"].(string); strings.TrimSpace(pr) != "" {
				delete(p, "port")
			}
		}
		return p
	}
	if n.Type == "masque" {
		masqueClashFields(p, fields)
	}
	for _, k := range []string{"password", "uuid", "flow", "username", "obfs"} {
		if v, ok := fields[k]; ok && v != nil {
			p[k] = v
		}
	}
	if n.Type == "shadowsocks" {
		if v, ok := fields["method"].(string); ok && v != "" {
			p["cipher"] = v
		}
	}
	if n.Type == "vmess" {
		security := "auto"
		if v, ok := fields["security"].(string); ok && v != "" {
			security = v
		}
		p["cipher"] = security
		p["alterId"] = intField(fields["alter_id"])
	}
	if n.Type == "wireguard" {
		if v, ok := fields["private_key"].(string); ok && v != "" {
			p["private-key"] = v
		}
		if v, ok := fields["peer_public_key"].(string); ok && v != "" {
			p["public-key"] = v
		}
		if addr, ok := fields["local_address"]; ok {
			var first any
			if list, ok := addr.([]any); ok && len(list) > 0 {
				first = list[0]
			} else if str, ok := addr.(string); ok {
				first = str
			}
			if first != nil {
				p["ip"] = strings.SplitN(fmt.Sprint(first), "/", 2)[0]
			}
		}
	}
	if plugin, ok := fields["plugin"].(string); ok && plugin != "" {
		if plugin == "obfs-local" {
			plugin = "obfs"
		}
		p["plugin"] = plugin
		raw, _ := fields["plugin_opts"].(string)
		opts, flags := parsePluginOpts(raw)
		if plugin == "obfs" {
			m := map[string]any{}
			if v := firstOpt(opts, "obfs", "mode"); v != "" {
				m["mode"] = v
			}
			if v := firstOpt(opts, "obfs-host", "host"); v != "" {
				m["host"] = v
			}
			if len(m) > 0 {
				p["plugin-opts"] = m
			}
		} else if plugin == "v2ray-plugin" {
			m := map[string]any{}
			for _, k := range []string{"mode", "host", "path"} {
				if v := opts[k]; v != "" {
					m[k] = v
				}
			}
			if flags["tls"] {
				m["tls"] = true
			}
			if opts["mux"] == "0" || opts["mux"] == "false" {
				m["mux"] = false
			}
			if len(m) > 0 {
				p["plugin-opts"] = m
			}
		} else if len(opts) > 0 {
			p["plugin-opts"] = opts
		}
	}
	if tls, ok := fields["tls"].(map[string]any); ok && tls != nil {
		enabled := true
		if v, ok := tls["enabled"].(bool); ok {
			enabled = v
		}
		p["tls"] = enabled
		if v, ok := tls["server_name"].(string); ok && v != "" {
			sniKey := "sni"
			if n.Type == "vmess" || n.Type == "vless" {
				sniKey = "servername"
			}
			p[sniKey] = v
		}
		if v, ok := tls["insecure"].(bool); ok && v {
			p["skip-cert-verify"] = true
		}
		if utls, ok := tls["utls"].(map[string]any); ok {
			if fp, ok := utls["fingerprint"].(string); ok && fp != "" {
				p["client-fingerprint"] = fp
			}
		}
		if reality, ok := tls["reality"].(map[string]any); ok {
			if pk, ok := reality["public_key"].(string); ok && pk != "" {
				ro := map[string]any{"public-key": pk}
				if sid, ok := reality["short_id"].(string); ok && sid != "" {
					ro["short-id"] = sid
				}
				p["reality-opts"] = ro
			}
		}
	}
	if tr, ok := fields["transport"].(map[string]any); ok && tr != nil {
		if ttype, ok := tr["type"].(string); ok && ttype != "" {
			network := ttype
			if ttype == "http" {
				network = "h2"
			}
			p["network"] = network
			switch ttype {
			case "ws":
				wo := map[string]any{}
				if path, ok := tr["path"].(string); ok && path != "" {
					wo["path"] = path
				}
				if headers, ok := tr["headers"].(map[string]any); ok && len(headers) > 0 {
					wo["headers"] = headers
				}
				if len(wo) > 0 {
					p["ws-opts"] = wo
				}
			case "grpc":
				if svc, ok := tr["service_name"].(string); ok && svc != "" {
					p["grpc-opts"] = map[string]any{"grpc-service-name": svc}
				}
			case "http":
				ho := map[string]any{}
				if path, ok := tr["path"].(string); ok && path != "" {
					ho["path"] = []string{path}
				}
				host := ""
				if hs := publicStrings(tr["host"]); len(hs) > 0 {
					host = fmt.Sprint(hs[0])
				}
				if host == "" {
					if headers, ok := tr["headers"].(map[string]any); ok {
						if h, ok := headers["Host"].(string); ok {
							host = h
						}
					}
				}
				if host != "" {
					ho["headers"] = map[string]any{"Host": []string{host}}
				}
				if len(ho) > 0 {
					p["http-opts"] = ho
				}
			case "xhttp", "splithttp":
				p["network"] = "xhttp"
				opts := map[string]any{}
				if o, ok := tr["options"].(map[string]any); ok {
					for k, v := range o {
						opts[k] = v
					}
				} else {
					for k, v := range tr {
						if k == "type" || k == "options" {
							continue
						}
						opts[k] = v
					}
				}
				p["xhttp-opts"] = opts
			}
		}
	}
	if obfs, ok := fields["obfs"].(map[string]any); ok {
		if typ, ok := obfs["type"].(string); ok && typ != "" {
			p["obfs"] = typ
			if pw, ok := obfs["password"].(string); ok && pw != "" {
				p["obfs-password"] = pw
			}
		}
	}
	if n.Type == "hysteria2" {
		if ports := clashHopPorts(fields["server_ports"]); ports != "" {
			p["ports"] = ports
		}
		if iv, ok := fields["hop_interval"]; ok {
			if sec := clashHopInterval(iv); sec > 0 {
				p["hop-interval"] = sec
			}
		}
	}
	return p
}

func publicECHOpts(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, val := range m {
		switch k {
		case "enabled", "enable":
			if b, ok := val.(bool); ok && b {
				out["enable"] = true
			}
		case "query_server_name", "query-server-name":
			out["query-server-name"] = val
		case "config":
			if list, ok := val.([]any); ok && len(list) == 1 {
				out["config"] = list[0]
			} else {
				out["config"] = val
			}
		default:
			out[strings.ReplaceAll(k, "_", "-")] = val
		}
	}
	return out
}

func masqueClashFields(p, fields map[string]any) {
	str := func(key string) string {
		v, ok := fields[key]
		if !ok || v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
	for _, key := range []string{"private_key", "public_key", "ip", "ipv6", "uri"} {
		if s := str(key); s != "" {
			p[strings.ReplaceAll(key, "_", "-")] = s
		}
	}
	if v, ok := fields["sni"]; ok && v != nil {
		if s := sub.SanitizeTLSServerName(v); s != "" {
			p["sni"] = s
		}
	}
	network := str("network")
	if network != "" {
		p["network"] = network
	}
	if v, ok := fields["mtu"]; ok {
		if n, ok := masqueExactInt(v); ok && n > 0 {
			p["mtu"] = n
		}
	}
	if network != "h3-l4proxy" {
		if v, ok := fields["udp"]; ok && v != nil {
			p["udp"] = v
		}
	}
	if v, ok := fields["handshake_timeout"]; ok {
		if n, ok := masqueExactInt(v); ok && n >= 0 {
			p["handshake-timeout"] = n
		}
	}
	if v, ok := fields["skip_cert_verify"].(bool); ok {
		p["skip-cert-verify"] = v
	}
	// 526 ToClashProxy 对 name_cert_verify 只识别 bool（解析端存的是 string，按上游现状会省略）。
	if v, ok := fields["name_cert_verify"].(bool); ok {
		p["name-cert-verify"] = v
	}
	if s := str("congestion_controller"); s != "" {
		p["congestion-controller"] = s
	}
	if v, ok := fields["cwnd"]; ok {
		if n, ok := masqueExactInt(v); ok && n >= 0 {
			p["cwnd"] = n
		}
	}
	if s := str("bbr_profile"); s != "" {
		p["bbr-profile"] = s
	}
	if v, ok := fields["ip_stack"]; ok && v != nil {
		switch x := v.(type) {
		case map[string]any:
			if len(x) > 0 {
				p["ip-stack"] = x
			}
		case string:
			if s := strings.TrimSpace(x); s != "" {
				p["ip-stack"] = s
			}
		}
	}
	if v, ok := fields["remote_dns_resolve"].(bool); ok {
		p["remote-dns-resolve"] = v
	}
	if v, ok := fields["dns"]; ok {
		var list []string
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					list = append(list, strings.TrimSpace(s))
				}
			}
		case []string:
			for _, s := range x {
				if s = strings.TrimSpace(s); s != "" {
					list = append(list, s)
				}
			}
		}
		if len(list) > 0 {
			p["dns"] = list
		}
	}
}

func masqueExactInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		n := int64(x)
		if float64(n) != x {
			return 0, false
		}
		return int(n), true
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
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	return 0, false
}

func parsePluginOpts(raw string) (map[string]string, map[string]bool) {
	opts, flags := map[string]string{}, map[string]bool{}
	for _, item := range strings.Split(raw, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if i := strings.IndexByte(item, '='); i > 0 {
			k := strings.TrimSpace(item[:i])
			v := strings.TrimSpace(item[i+1:])
			if k != "" {
				opts[k] = v
			}
		} else {
			flags[item] = true
		}
	}
	return opts, flags
}

func firstOpt(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := m[k]; v != "" {
			return v
		}
	}
	return ""
}

func clashHopPorts(v any) string {
	var parts []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			parts = append(parts, fmt.Sprint(e))
		}
	case []string:
		parts = append(parts, x...)
	case string:
		if strings.TrimSpace(x) != "" {
			parts = strings.Split(x, ",")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	for i, s := range parts {
		parts[i] = strings.ReplaceAll(strings.TrimSpace(s), ":", "-")
	}
	return strings.Join(parts, ",")
}

func clashHopInterval(v any) int {
	s := strings.TrimSpace(fmt.Sprint(v))
	if n, err := strconv.Atoi(strings.TrimSuffix(s, "s")); err == nil && n > 0 {
		return n
	}
	return 0
}

func intField(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		if n, err := strconv.Atoi(x); err == nil {
			return n
		}
	}
	return 0
}

func clashType(t string) string {
	switch t {
	case "shadowsocks":
		return "ss"
	case "socks":
		return "socks5"
	default:
		return t
	}
}

func yamlQuote(s string) string {
	if s == "" || strings.ContainsAny(s, ":#{}[],&*?|-<>=!%@`\"'") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func encodeLink(n sub.Node) string {
	l, err := sub.EncodeLink(n)
	if err != nil {
		return ""
	}
	return l
}

func urlQueryEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// WriteHTTP 写公开响应。
func WriteHTTP(w http.ResponseWriter, r *http.Request, res Result) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", res.ContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Body)
}
