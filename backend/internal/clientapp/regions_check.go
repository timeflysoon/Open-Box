package clientapp

// 地区分流(档案 shareRegions)和路由器标识(档案 serverInfo)的保存校验。
// 校验规则与文案对齐上游 v0.1.462/511 的 validateShareRegions / validateServerInfo;
// shareRegions 只校验不规整(511 原样落库,读取时再换算)。serverInfo 返回去空白后的补丁字段。

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MaxShareGroups   = 12
	MaxRulesPerGroup = 200

	maxGroupName = 30
	maxGroupDesc = 120
	maxRuleURL   = 2048

	MaxServerName   = 40
	MaxIconSVGBytes = 64 << 10
)

var (
	groupIDRe     = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	regionRe      = regexp.MustCompile(`^[A-Z]{2}$`)
	regionEmptyRe = regexp.MustCompile(`^([A-Z]{2})?$`)
	geoRe         = regexp.MustCompile(`^[a-z0-9!@._-]{1,80}$`)
	domainRe      = regexp.MustCompile(`^[A-Za-z0-9*_.-]{1,253}$`)
	ruleURLRe     = regexp.MustCompile(`(?i)^https?://\S+$`)
	iconCodeRe    = regexp.MustCompile(`^[A-Za-z0-9:._-]{0,80}$`)
	dotHostRe     = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
	ruleTypes     = []string{"geosite", "geoip", "domain", "domainSuffix", "domainKeyword", "ipcidr", "ruleUrl"}
	actions       = []string{"direct", "proxy"}
	dnsProtos     = []string{"udp", "tcp", "tls"}
)

func oneOf(s string, list []string) bool {
	for _, x := range list {
		if s == x {
			return true
		}
	}
	return false
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// NormalizeShareRegions 校验 shareRegions;511 只把 DNS 里 tls:// 写法换算成
// server(主机)+protocol(tls)+port,其余字段原样保留。
func NormalizeShareRegions(v any) ([]any, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, errors.New("shareRegions must be an array")
	}
	normalizeShareRegionsDNS(arr)
	if err := validateShareRegions(v); err != nil {
		return nil, err
	}
	return arr, nil
}

// normalizeShareRegionsDNS 把每组 dns 的主/备用上游里 tls:// 地址换算成 511 的写法。
// 只改 tls:// 且校验能解析的条目;坏值原样留给 validateShareRegions 报错。
func normalizeShareRegionsDNS(arr []any) {
	for _, raw := range arr {
		g, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		d, ok := g["dns"].(map[string]any)
		if !ok || d == nil {
			continue
		}
		for _, side := range []string{"direct", "proxy"} {
			normalizeShareDoTEntry(d, side, side+"Protocol", side+"Port")
			extras, _ := d[side+"Extras"].([]any)
			for _, it := range extras {
				if m, ok := it.(map[string]any); ok {
					normalizeShareDoTEntry(m, "server", "protocol", "port")
				}
			}
		}
	}
}

func hasShareDoTScheme(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) >= 6 && strings.EqualFold(t[:6], "tls://")
}

func explicitDnsPort(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n >= 1 && n <= 65535
	case int64:
		return int(n), n >= 1 && n <= 65535
	case float64:
		if n != math.Trunc(n) || n < 1 || n > 65535 {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}

// normalizeShareDoTEntry 对齐 511 normalizeDoTEndpointFields / normalizeDoTExtras:
// tls://host[:port] 在 protocol 缺省/空/ null/tls 时换算;显式其它协议不动。
func normalizeShareDoTEntry(m map[string]any, serverKey, protoKey, portKey string) {
	rawServer, ok := m[serverKey].(string)
	if !ok || !hasShareDoTScheme(rawServer) {
		return
	}
	protoRaw, protoHas := m[protoKey]
	protoMode := ""
	if protoHas && protoRaw != nil {
		s, ok := protoRaw.(string)
		if !ok {
			return
		}
		if s != "" && s != "tls" {
			return
		}
		protoMode = s
	}
	host, embedPort, ok := parseShareDoTAddr(rawServer)
	if !ok {
		return
	}
	portRaw, portHas := m[portKey]
	portPresent := portHas && portRaw != nil
	useExisting := !protoHas || (protoRaw != nil && protoMode == "tls")
	newPort := 0
	if embedPort > 0 {
		newPort = embedPort
	} else {
		if useExisting && portPresent {
			p, ok := explicitDnsPort(portRaw)
			if !ok {
				return
			}
			newPort = p
		} else {
			if portPresent {
				if _, ok := explicitDnsPort(portRaw); !ok {
					return
				}
			}
			newPort = 853
		}
	}
	m[serverKey] = host
	m[protoKey] = "tls"
	m[portKey] = float64(newPort)
}

// parseShareDoTAddr 解析 tls://host[:port],返回小写主机(IPv6 去方括号)、端口(未写为 0)。
func parseShareDoTAddr(raw string) (string, int, bool) {
	ts := strings.TrimSpace(raw)
	if !hasShareDoTScheme(ts) {
		return "", 0, false
	}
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
	port := 0
	if ps := u.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p < 1 || p > 65535 {
			return "", 0, false
		}
		port = p
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" || a.IsUnspecified() {
			return "", 0, false
		}
		host = a.String()
	} else if dotHostRe.MatchString(host) {
		host = strings.ToLower(host)
	} else {
		return "", 0, false
	}
	return host, port, true
}

func legacyShareName(m map[string]any) string {
	for _, loc := range []string{"zh-CN", "zh-TW", "en"} {
		if x, ok := m[loc].(string); ok && strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if x, ok := m[k].(string); ok && strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

func validateShareRegions(input any) error {
	arr, ok := input.([]any)
	if !ok {
		return errors.New("shareRegions must be an array")
	}
	if len(arr) > MaxShareGroups {
		return fmt.Errorf("shareRegions allows at most %d groups", MaxShareGroups)
	}
	if len(arr) == 0 {
		return nil
	}
	for _, e := range arr {
		if _, ok := e.(map[string]any); !ok {
			return errors.New("shareRegions entries must be objects")
		}
	}
	ids := map[string]bool{}
	claimed := map[string]string{}
	defaults := 0
	for _, e := range arr {
		g := e.(map[string]any)
		id, ok := g["id"].(string)
		if !ok || !groupIDRe.MatchString(id) {
			return errors.New("shareRegions[].id must match /^[a-z0-9_-]{1,32}$/")
		}
		if ids[id] {
			return fmt.Errorf("shareRegions[].id duplicated: %s", id)
		}
		ids[id] = true

		name := ""
		if s, ok := g["name"].(string); ok {
			name = strings.TrimSpace(s)
		} else if m, ok := g["name"].(map[string]any); ok {
			name = legacyShareName(m)
		}
		if name == "" {
			return fmt.Errorf("shareRegions[%s].name is required", id)
		}
		if utf8.RuneCountInString(name) > maxGroupName {
			return fmt.Errorf("shareRegions[%s].name must be <= %d chars", id, maxGroupName)
		}
		desc := ""
		if s, ok := g["description"].(string); ok {
			desc = strings.TrimSpace(s)
		}
		if utf8.RuneCountInString(desc) > maxGroupDesc {
			return fmt.Errorf("shareRegions[%s].description must be <= %d chars", id, maxGroupDesc)
		}

		regionsRaw, ok := g["regions"].([]any)
		if !ok {
			return fmt.Errorf("shareRegions[%s].regions must be ISO 3166-1 alpha-2 codes", id)
		}
		regions := make([]string, 0, len(regionsRaw))
		for _, it := range regionsRaw {
			s, ok := it.(string)
			if !ok || !regionRe.MatchString(s) {
				return fmt.Errorf("shareRegions[%s].regions must be ISO 3166-1 alpha-2 codes", id)
			}
			regions = append(regions, s)
		}

		outside := false
		if raw, has := g["regionMatch"]; has && raw != nil {
			if s, ok := raw.(string); !ok || (s != "inside" && s != "outside") {
				return errors.New("shareRegions[].regionMatch must be inside or outside")
			} else if s == "outside" {
				outside = true
			}
		}
		if outside && len(regions) == 0 {
			return fmt.Errorf("shareRegions[%s] is used outside its regions, so it needs at least one region", id)
		}
		if !outside {
			for _, r := range regions {
				if other, taken := claimed[r]; taken {
					return fmt.Errorf("region %s is in both %s and %s", r, other, id)
				}
				claimed[r] = id
			}
		}
		if raw, has := g["default"]; has && raw != nil {
			b, ok := raw.(bool)
			if !ok {
				return errors.New("shareRegions[].default must be a boolean")
			}
			if b {
				defaults++
			}
		}
		ca, ok := g["catchAll"].(string)
		if !ok || !oneOf(ca, actions) {
			return fmt.Errorf("shareRegions[%s].catchAll must be one of direct, proxy", id)
		}
		inCN := oneOfStr(regions, "CN")
		if outside {
			inCN = !inCN
		}
		if err := validateShareGroupDNS(id, g["dns"], inCN); err != nil {
			return err
		}
		rulesRaw, ok := g["rules"].([]any)
		if !ok || len(rulesRaw) > MaxRulesPerGroup {
			return fmt.Errorf("shareRegions[%s].rules must be an array (<= %d)", id, MaxRulesPerGroup)
		}
		for _, re := range rulesRaw {
			r, ok := re.(map[string]any)
			if !ok {
				return fmt.Errorf("shareRegions[%s].rules entries must be objects", id)
			}
			typ, _ := r["type"].(string)
			if !oneOf(typ, ruleTypes) {
				return fmt.Errorf("shareRegions[%s].rules[].type must be one of %s", id, strings.Join(ruleTypes, ", "))
			}
			action, _ := r["action"].(string)
			if !oneOf(action, actions) {
				return fmt.Errorf("shareRegions[%s].rules[].action must be one of %s", id, strings.Join(actions, ", "))
			}
			rawVal, hasVal := r["value"]
			val := ""
			if s, ok := rawVal.(string); ok {
				val = strings.TrimSpace(s)
			}
			if !validRuleValue(typ, val) {
				quoted := "undefined"
				if hasVal {
					if b, err := json.Marshal(rawVal); err == nil {
						quoted = string(b)
					}
				}
				return fmt.Errorf("shareRegions[%s] has an invalid %s rule: %s", id, typ, quoted)
			}
		}
	}
	if defaults != 1 {
		return errors.New("shareRegions needs exactly one default group (used when no region matches)")
	}
	return nil
}

func oneOfStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func validDnsUpstream(server string) bool {
	s := strings.TrimSpace(server)
	if s == "" {
		return false
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.IsUnspecified() {
		return false
	}
	return true
}

func validDnsPortVal(v any) bool {
	switch n := v.(type) {
	case int:
		return n >= 1 && n <= 65535
	case float64:
		return n == math.Trunc(n) && n >= 1 && n <= 65535
	case int64:
		return n >= 1 && n <= 65535
	}
	return false
}

type dnsEntry struct {
	server    any
	hasServer bool
	proto     any
	hasProto  bool
	port      any
	hasPort   bool
	bootstrap any
	hasBoot   bool
	extra     bool
}

func dnsFallbackProto(side string) string {
	if side == "proxy" {
		return "tcp"
	}
	return "udp"
}

func validDoTHostName(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" || len(t) > 253 {
		return false
	}
	return dotHostRe.MatchString(t)
}

// validShareDoTServer 对应 511 tls 协议接受的地址:IP、DoT 主机名或合法 tls:// 地址。
func validShareDoTServer(s string) bool {
	t := strings.TrimSpace(s)
	if validDnsUpstream(t) {
		return true
	}
	if hasShareDoTScheme(t) {
		_, _, ok := parseShareDoTAddr(t)
		return ok
	}
	return validDoTHostName(t)
}

func validateShareBootstrap(raw any) error {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return errors.New("bootstrap must be an object")
	}
	srv, isStr := m["server"].(string)
	trimmed := strings.TrimSpace(srv)
	if !isStr || (srv != "wan" && !validDnsUpstream(trimmed)) {
		return errors.New(`bootstrap.server must be an IP address or "wan"`)
	}
	if p, has := m["protocol"]; has && p != nil {
		ps, ok := p.(string)
		if !ok || (ps != "udp" && ps != "tcp") {
			return errors.New("bootstrap.protocol must be udp or tcp")
		}
	}
	if p, has := m["port"]; has && p != nil {
		if !validDnsPortVal(p) {
			return errors.New("bootstrap.port must be 1-65535")
		}
	}
	return nil
}

func validateDNSEntry(id, side string, e dnsEntry) error {
	checkBoot := func() error {
		if !e.hasBoot || e.bootstrap == nil {
			return nil
		}
		if err := validateShareBootstrap(e.bootstrap); err != nil {
			return formatBootstrapErr(id, side, e.extra, err)
		}
		return nil
	}
	sraw, _ := e.server.(string)
	s := strings.TrimSpace(sraw)
	if s == "wan" {
		return checkBoot()
	}
	// 协议先校验(wan 除外)
	proto := dnsFallbackProto(side)
	protoMissing := !e.hasProto || e.proto == nil
	if !protoMissing {
		ps, ok := e.proto.(string)
		if !ok {
			return fmt.Errorf("shareRegions[%s].dns.%s protocol must be udp, tcp or tls", id, side)
		}
		if ps == "" {
			protoMissing = true
		} else {
			if !oneOf(ps, dnsProtos) {
				return fmt.Errorf("shareRegions[%s].dns.%s protocol must be udp, tcp or tls", id, side)
			}
			proto = ps
		}
	}
	// 511:协议缺省/空且是 tls:// 写法(规范化没成功的坏端口)时只查地址本身
	if protoMissing && hasShareDoTScheme(s) {
		if _, _, ok := parseShareDoTAddr(s); !ok {
			q, _ := json.Marshal(e.server)
			return fmt.Errorf("shareRegions[%s].dns.%s must be a valid DoT host, IP, or tls:// address: %s", id, side, string(q))
		}
		return checkBoot()
	}
	if proto == "tls" {
		if !validShareDoTServer(s) {
			q, _ := json.Marshal(e.server)
			return fmt.Errorf("shareRegions[%s].dns.%s must be a valid DoT host, IP, or tls:// address: %s", id, side, string(q))
		}
	} else if !validDnsUpstream(s) {
		q, _ := json.Marshal(e.server)
		return fmt.Errorf("shareRegions[%s].dns.%s must be an IP address or the system DNS: %s", id, side, string(q))
	}
	if e.hasPort && e.port != nil && !validDnsPortVal(e.port) {
		return fmt.Errorf("shareRegions[%s].dns.%s port must be 1-65535", id, side)
	}
	return checkBoot()
}

func formatBootstrapErr(id, side string, extra bool, err error) error {
	if extra {
		return fmt.Errorf("shareRegions[%s].dns.%sExtras[]: %v", id, side, err)
	}
	return fmt.Errorf("shareRegions[%s].dns.%sBootstrap: %v", id, side, err)
}

func validateShareGroupDNS(id string, raw any, inCN bool) error {
	d, isObj := raw.(map[string]any)
	if !isObj || d == nil {
		return nil
	}
	if _, hasD := d["direct"]; !hasD {
		if _, hasP := d["proxy"]; !hasP {
			resolver, _ := d["directResolver"].(string)
			resolver = strings.TrimSpace(resolver)
			if resolver == "" {
				return nil
			}
			if !validDnsUpstream(resolver) {
				q, _ := json.Marshal(d["directResolver"])
				return fmt.Errorf("shareRegions[%s].dns.direct must be an IP address or the system DNS: %s", id, string(q))
			}
			return nil
		}
	}
	for _, side := range []string{"direct", "proxy"} {
		rawHead, has := d[side]
		headStr, strOK := rawHead.(string)
		if !has || !strOK || strings.TrimSpace(headStr) == "" {
			continue
		}
		extrasRaw, _ := d[side+"Extras"].([]any)
		var extras []map[string]any
		for _, it := range extrasRaw {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			sv, ok := m["server"].(string)
			if !ok || strings.TrimSpace(sv) == "" {
				continue
			}
			extras = append(extras, m)
		}
		if len(extras) > 3 {
			return fmt.Errorf("shareRegions[%s].dns.%sExtras allows at most %d backups", id, side, 3)
		}
		entries := make([]dnsEntry, 0, 1+len(extras))
		head := dnsEntry{server: rawHead, hasServer: true, extra: false}
		head.proto, head.hasProto = d[side+"Protocol"]
		head.port, head.hasPort = d[side+"Port"]
		head.bootstrap, head.hasBoot = d[side+"Bootstrap"]
		entries = append(entries, head)
		for _, m := range extras {
			e := dnsEntry{server: m["server"], hasServer: true, extra: true}
			e.proto, e.hasProto = m["protocol"]
			e.port, e.hasPort = m["port"]
			e.bootstrap, e.hasBoot = m["bootstrap"]
			entries = append(entries, e)
		}
		for _, e := range entries {
			if err := validateDNSEntry(id, side, e); err != nil {
				return err
			}
		}
		seen := map[string]bool{}
		for _, e := range entries {
			sraw, _ := e.server.(string)
			key := strings.ToLower(strings.TrimSpace(sraw))
			if seen[key] {
				return fmt.Errorf("shareRegions[%s].dns.%s lists the same upstream twice", id, side)
			}
			seen[key] = true
		}
	}
	if inCN {
		if p, ok := d["proxy"].(string); ok && p == "wan" {
			return fmt.Errorf("shareRegions[%s]: a group for Mainland China cannot use the system DNS on the proxy side (it is polluted for foreign domains)", id)
		}
	}
	return nil
}

// validRuleValue 与前端 ShareRegionEditDialog 的 ruleValueOk 同一套。
func validRuleValue(typ, v string) bool {
	switch typ {
	case "geosite", "geoip":
		return geoRe.MatchString(v)
	case "ipcidr":
		return isIPOrCIDR(v)
	case "ruleUrl":
		return len(v) <= maxRuleURL && ruleURLRe.MatchString(v) && !hasControl(v)
	}
	return domainRe.MatchString(v)
}

// isIPOrCIDR 接受单个 IP 或 IP/前缀长度;不收带区域的地址(fe80::1%eth0),前缀只收纯数字。
func isIPOrCIDR(raw string) bool {
	addr, prefix, hasPrefix := strings.Cut(raw, "/")
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.Zone() != "" {
		return false
	}
	if !hasPrefix {
		return true
	}
	if prefix == "" || len(prefix) > 3 {
		return false
	}
	n := 0
	for _, r := range prefix {
		if r < '0' || r > '9' {
			return false
		}
		n = n*10 + int(r-'0')
	}
	return n <= ip.BitLen()
}

// NormalizeServerInfo 校验 serverInfo 并返回去首尾空白后的补丁字段(整份覆盖由调用方合并)。
func NormalizeServerInfo(v any) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil, errors.New("serverInfo must be an object")
	}
	allowed := map[string]bool{"name": true, "icon": true, "iconSvg": true, "region": true}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !allowed[k] {
			return nil, fmt.Errorf("serverInfo.%s is not allowed", k)
		}
	}
	if x, has := m["name"]; has {
		s, ok := x.(string)
		if !ok || utf8.RuneCountInString(strings.TrimSpace(s)) > MaxServerName {
			return nil, fmt.Errorf("serverInfo.name must be a string (<= %d chars)", MaxServerName)
		}
	}
	if x, has := m["icon"]; has {
		s, ok := x.(string)
		if !ok || !iconCodeRe.MatchString(s) {
			return nil, errors.New("serverInfo.icon must be an icon code")
		}
	}
	if x, has := m["iconSvg"]; has {
		s, ok := x.(string)
		if !ok || len(s) > MaxIconSVGBytes || (s != "" && !strings.HasPrefix(strings.TrimLeft(s, " \t\r\n"), "<svg")) {
			return nil, fmt.Errorf("serverInfo.iconSvg must be SVG markup (<= %d chars)", MaxIconSVGBytes)
		}
	}
	if x, has := m["region"]; has {
		s, ok := x.(string)
		if !ok || !regionEmptyRe.MatchString(s) {
			return nil, errors.New("serverInfo.region must be a two-letter country code or empty")
		}
	}
	out := map[string]any{}
	for _, k := range []string{"name", "icon", "iconSvg", "region"} {
		if x, has := m[k]; has {
			s := x.(string)
			if k == "iconSvg" {
				out[k] = s
			} else {
				out[k] = strings.TrimSpace(s)
			}
		}
	}
	return out, nil
}
