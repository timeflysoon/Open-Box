package mihomo

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// 双内核 3e-2:装配 Mihomo 的 DNS 段(对应上游 v0.1.462 Node 的 `EC` / `vt` / `nw` / `Ct` / `CE`)。
//
// 上游只把这份 config 塞进 mihomo.yaml 的 `dns:`,把 providers 并进 `rule-providers`,
// 所以这里返回的也是这两样:config(键按上游顺序)和 providers(tag → file 型 provider)。
//
// 两侧的上游 DNS 不在这里取:core 的 `mihomo/mihomoDnsUpstreams` 给(DNSUpstreamSet),
// 与 sing-box 配置共用同一套取法,避免两边漂移。

// DNS 段的固定值(上游 EC / Ia)。
const (
	DNSListenPort  = 7853 // dns.listen 的端口
	DNSRewritePort = 7854 // DNS 重写的监听端口(nameserver-policy 里指向它)
	DNSAdmitPort   = 7855 // 白名单终端的单独 DNS 端口

	fakeIPRangeV4   = "198.18.0.1/16"
	fakeIPRangeV6   = "2001:2:0:8000::1/49"
	rewriteDNSValue = "udp://127.0.0.1:7854"
	// localDNSRegex 是 ob-local-dns 规则集:单标签主机名与常见内网后缀(上游 fC)。
	localDNSRegex       = `(^[^.]+$|\.(lan|local|home|internal|home\.arpa)$)`
	ruleTargetDelimiter = ","
)

// ghfastDirectHosts 是上游 v0.1.509 写死的订阅加速域名(真机 .5 的 mihomo.yaml:
// `DOMAIN,ghfast.top,DIRECT` 三条路由规则 + fake-ip-filter 里同样的 real-ip 三条)。
// v0.1.462 没有这三条,是 509 新增的,所以 main 按 509 补上。
var ghfastDirectHosts = []string{"ghfast.top", "gh-proxy.com", "gh.llkk.cc"}

// DNSUpstreamBoot 是上游 DNS 的 bootstrap 解析器(与 core 的 mihomoDnsUpstreams 同形)。
type DNSUpstreamBoot struct {
	Protocol string `json:"protocol"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
}

// DNSUpstreamServer 是一台上游 DNS(与 core 的 mihomoDnsUpstreams 同形)。
type DNSUpstreamServer struct {
	Protocol  string           `json:"protocol"`
	Server    string           `json:"server"`
	Port      int              `json:"port"`
	Path      string           `json:"path,omitempty"`
	Wan       bool             `json:"wan,omitempty"`
	Bootstrap *DNSUpstreamBoot `json:"bootstrap,omitempty"`
}

// DNSUpstreamSet 是 core 的 mihomoDnsUpstreams 的返回:直连 / 代理两侧各一台主上游,加各自的额外上游。
type DNSUpstreamSet struct {
	Direct       DNSUpstreamServer   `json:"direct"`
	Proxy        DNSUpstreamServer   `json:"proxy"`
	DirectExtras []DNSUpstreamServer `json:"directExtras"`
	ProxyExtras  []DNSUpstreamServer `json:"proxyExtras"`
}

// ParseDNSUpstreams 解析 core 的 mihomoDnsUpstreams 返回值。
func ParseDNSUpstreams(raw json.RawMessage) (DNSUpstreamSet, error) {
	var set DNSUpstreamSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return set, fmt.Errorf("core: 解析 mihomoDnsUpstreams 的返回值失败: %w", err)
	}
	return set, nil
}

// FetchDNSUpstreams 调 core 的 mihomoDnsUpstreams(入参与 sing-box 配置那一侧同源:
// profile + systemDns)。3e-5 装配 mihomo.yaml 时用它拿 DNSBuildInput.Upstreams。
func FetchDNSUpstreams(ctx context.Context, call Call, profile any, systemDNS []any) (DNSUpstreamSet, error) {
	if systemDNS == nil {
		systemDNS = []any{}
	}
	raw, err := call(ctx, "mihomoDnsUpstreams", map[string]any{"profile": profile, "systemDns": systemDNS})
	if err != nil {
		return DNSUpstreamSet{}, err
	}
	return ParseDNSUpstreams(raw)
}

func (s DNSUpstreamServer) dnsServer() DNSServer {
	out := DNSServer{Protocol: s.Protocol, Server: s.Server, Port: s.Port, Path: s.Path, WAN: s.Wan}
	if s.Bootstrap != nil {
		out.Bootstrap = &DNSServer{Protocol: s.Bootstrap.Protocol, Server: s.Bootstrap.Server, Port: s.Bootstrap.Port}
	}
	return out
}

// DNSRewriteRule 是规整后的一条 DNS 重写(上游 nw)。
type DNSRewriteRule struct {
	ID        string
	Enabled   bool
	Source    string
	Domain    string
	Addresses []string
	Note      string
}

// DNSRewrite 是 DNS 重写配置(上游 vt)。
type DNSRewrite struct {
	Enabled     bool
	Initialized bool
	Rules       []DNSRewriteRule
}

// NormalizeDNSRewrite 对应上游 vt / nw:把档案里的 dns.rewrite 规整成「能用」的规则。
// 丢掉源域名不合法、目标为空、或「泛域名目标但源不是泛域名」的条目(上游的 filter)。
// 这里只管 Mihomo 段用得到的部分;面板保存时的校验仍由面板自己做。
func NormalizeDNSRewrite(dns map[string]any) DNSRewrite {
	raw, _ := dns["rewrite"].(map[string]any)
	out := DNSRewrite{Enabled: true}
	if raw == nil {
		return out
	}
	if b, ok := raw["enabled"].(bool); ok && !b {
		out.Enabled = false
	}
	out.Initialized = truthy(raw["initialized"])
	for i, item := range rawArray(raw["rules"]) {
		rule := normalizeRewriteRule(item, i)
		if rule.Source == "" || (rule.Domain == "" && len(rule.Addresses) == 0) {
			continue
		}
		// 泛域名的目标只有源也是泛域名时才有意义(上游 !qr(domain) || qr(source))
		if isWildcardHost(rule.Domain) && !isWildcardHost(rule.Source) {
			continue
		}
		out.Rules = append(out.Rules, rule)
	}
	return out
}

func normalizeRewriteRule(item any, index int) DNSRewriteRule {
	m, _ := item.(map[string]any)
	rule := DNSRewriteRule{Enabled: true}
	if m == nil {
		rule.ID = fmt.Sprintf("rw-%d", index+1)
		return rule
	}
	if id, ok := m["id"].(string); ok && strings.TrimSpace(id) != "" {
		rule.ID = strings.TrimSpace(id)
	} else {
		rule.ID = fmt.Sprintf("rw-%d", index+1)
	}
	if b, ok := m["enabled"].(bool); ok {
		rule.Enabled = b
	}
	rule.Source = normalizeRewriteHost(m["source"], true)
	rule.Domain = normalizeRewriteHost(m["domain"], true)
	if rule.Domain == "" {
		seen := map[string]bool{}
		for _, a := range rawArray(m["addresses"]) {
			ip := normalizeRewriteAddress(a)
			if ip != "" && !seen[ip] {
				seen[ip] = true
				rule.Addresses = append(rule.Addresses, ip)
			}
		}
	}
	if s, ok := m["note"].(string); ok {
		rule.Note = truncateRunes(strings.TrimSpace(s), 200)
	}
	return rule
}

// normalizeRewriteHost 对应上游 Ct:去空白、转小写、去掉末尾的点,允许 *. 开头的泛域名。
// 标签只认字母数字和 _ -(不能以 - 开头 / 结尾),整串不超过 253,不合格返回空串。
func normalizeRewriteHost(raw any, allowWildcard bool) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".")
	wildcard := false
	if allowWildcard && strings.HasPrefix(s, "*.") {
		wildcard = true
		s = s[2:]
	}
	if s == "" || len(s) > 253 || strings.Contains(s, "*") {
		return ""
	}
	for _, label := range strings.Split(s, ".") {
		if !validHostLabel(label) {
			return ""
		}
	}
	if wildcard {
		return "*." + s
	}
	return s
}

func validHostLabel(label string) bool {
	if label == "" || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isWildcardHost(s string) bool { return strings.HasPrefix(s, "*.") }

// normalizeRewriteAddress 对应上游 rw:能当 IP 解析才收,统一成小写(IPv6 的写法归一)。
func normalizeRewriteAddress(raw any) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	// net.ParseIP 认的地址才收;上游也是「能解析就原样收」,不重写 IPv6 的写法。
	if net.ParseIP(s) != nil {
		return s
	}
	return ""
}

// truthy 是 JS 的真值判断(档案里的 0 / 1 也算)。
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// decodeRuleTarget 对应上游 dg:规则里的出口名如果写成 ~openbox~<base64url>,还原成原名
// (名字里有逗号 / 括号 / 首尾空白时 core 会这样写)。不是这个前缀就原样返回。
func decodeRuleTarget(s string) string {
	const prefix = "~openbox~"
	if !strings.HasPrefix(s, prefix) {
		return s
	}
	if b, err := base64.RawURLEncoding.DecodeString(s[len(prefix):]); err == nil {
		return string(b)
	}
	return s
}

// DNSBuildInput 是 BuildDNSConfig 的入参。
type DNSBuildInput struct {
	Profile     map[string]any // 档案(取 ipv6 / dns.mode / dns.split / dns.fakeIpForProxy / dns.rewrite)
	Rules       []string       // mihomoTargetRules 的 rules
	ClassOf     func(name string) string
	Kinds       map[string]string // 规则集名 → domain / ipcidr(只认 domain 的进 DNS)
	Upstreams   DNSUpstreamSet    // core 的 mihomoDnsUpstreams
	SystemDNS   []any             // 系统上游 DNS(domainUpstreams 的默认 bootstrap 用,与 core 的 wanServer 同源)
	FilterPath  string            // 域名过滤产物文件(filter-<key>.json,绝对路径);空 = 没有已应用的过滤
	TerminalDNS []any             // 终端分流那一侧的 DNS 行(3e-5 装配时给,空 = 没有)

	EndTerminal    int // rules 的段下标(见 RulesModel)
	DirectTerminal int
	FirstPolicy    int

	IPv6Mode string // node / ipv4 / bypass / off(上游 qt)
	Platform string // openwrt / container / linux …

	// ProxyHosts 是所有代理(节点 / 链式 / 共享)的服务器域名,按 proxies 里的出现顺序去重。
	// 上游 v0.1.509 会把它们逐条写进 fake-ip-filter 的 real-ip 段:
	// 代理服务器自己必须解析出真实 IP(见真机 .5 mihomo.yaml),否则连不上。
	ProxyHosts []string

	DeployedProviders map[string]Provider // 上次已经写过的 provider(tag → 条目),能复用就复用
	// MRS 把 yaml 载荷转成 .mrs;nil = 退回 yaml(测试)。
	MRS MRSEncoder
}

// DNSBuildResult 是 DNS 段的产物。
type DNSBuildResult struct {
	Providers map[string]Provider
	Config    *OrderedMap
	// Warnings 是装配时跳过了什么(例如「不进 FakeIP 的域名」里引用了没注册的规则集)。
	// 跳过不能静默:带进 BuildResult.Warnings,由 Deployer 合并进部署响应 warning(不写进 mihomo.inputs 指纹)。
	Warnings []string
}

// normalizeProxyHosts 去掉空值、IP 字面量与重复项,保留首次出现的顺序。
// IP 字面量写进 fake-ip-filter 是噪音(fake-ip 只换域名),上游不会出现这种条目。
func normalizeProxyHosts(hosts []string) []string {
	seen := make(map[string]bool, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			continue
		}
		if _, err := netip.ParseAddr(h); err == nil {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

// mihomoFakeIPRange 是上游 internal/kernel.MihomoFakeIPRangeOption(真机 v0.1.509 反汇编):
// 档案 dns.fakeIpRange 填了合法 IPv4 网段时取「网络地址 +1」当 mihomo 的 fake-ip-range
// (198.20.0.0/16 → 198.20.0.1/16,和上游写死的 198.18.0.1/16 同一写法:占位地址从 +1 起);
// 没填 / 不是 IPv4 CIDR 时用上游写死的 198.18.0.1/16。上游不校验 +1 之后是否还在网段内(/24 的 .255 会进到下一段),
// 这里同样不校验,保持逐字节一致。
func mihomoFakeIPRange(dns map[string]any) string {
	s, _ := dns["fakeIpRange"].(string)
	if s = strings.TrimSpace(s); s != "" {
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is4() {
			if next := p.Addr().Next(); next.Is4() {
				return fmt.Sprintf("%s/%d", next, p.Bits())
			}
		}
	}
	return fakeIPRangeV4
}

// BuildDNSConfig 对应上游 EC:装配 dns 段与它要用的 rule-providers。
// rulesDir 必须已存在(provider 文件写在这里);fs 一般传 OSFS。
func BuildDNSConfig(fs FS, rulesDir string, in DNSBuildInput) (*DNSBuildResult, error) {
	profile := in.Profile
	if profile == nil {
		profile = map[string]any{}
	}
	dns, _ := profile["dns"].(map[string]any)
	if dns == nil {
		dns = map[string]any{}
	}
	platform := in.Platform
	if platform == "" {
		platform = "linux"
	}
	split := isTrue(dns["split"])
	fakeIP := FakeIPForProxy(profile)

	direct := in.Upstreams.Direct.dnsServer()
	proxy := in.Upstreams.Proxy.dnsServer()

	directList := []DNSServer{direct}
	proxyList := []DNSServer{proxy}
	if split {
		for _, e := range in.Upstreams.DirectExtras {
			directList = append(directList, e.dnsServer())
		}
		for _, e := range in.Upstreams.ProxyExtras {
			proxyList = append(proxyList, e.dnsServer())
		}
	}
	directURLs := ServerURLs(directList, URLOptions{})
	proxyURLs := ServerURLs(proxyList, URLOptions{Route: true, IPv4Only: in.IPv6Mode == "ipv4"})

	// 有 openbox-* 参数(补丁内核才认的那种)或配置了指定域名 DNS 时要打开 openbox-upstream-dns
	duInfo := collectDomainUpstreams(profile, in.SystemDNS)
	openboxParam := hasOpenboxParam(directURLs) || len(duInfo.Entries) > 0
	if split || len(in.TerminalDNS) > 0 {
		openboxParam = openboxParam || hasOpenboxParam(proxyURLs)
	}

	providers := map[string]Provider{}
	policy := NewOrdered()
	var fakeIPFilter []string
	// 集合模式(blacklist / whitelist)下,内核整张表只能有一份名单:
	// DNS 重写、本地主机名这些 rule 写法的条目不能混进去(会被当域名,多字段直接报错)。
	// 所以这两类先单独攒着,最后按模式决定要不要合流。
	var rewriteFilter []string
	var localNameFilter []string
	var rewriteMatches []string

	// DNS 重写:源域名 → 本地 7854
	rewrite := NormalizeDNSRewrite(dns)
	if rewrite.Enabled {
		for _, r := range rewrite.Rules {
			if !r.Enabled {
				continue
			}
			name := r.Source
			if strings.HasPrefix(name, "*.") {
				name = "." + name[2:]
			}
			policy.Set(name, rewriteDNSValue)
			match := "DOMAIN," + name
			if strings.HasPrefix(name, ".") {
				match = `DOMAIN-REGEX,^.+\.` + strings.ReplaceAll(name[1:], ".", `\.`) + "$"
			}
			rewriteFilter = append(rewriteFilter, match+",real-ip")
			rewriteMatches = append(rewriteMatches, match)
		}
	}
	// 指定域名 DNS:511 排在重写之后、本地主机名 / 站点集策略之前;值是单元素数组
	for _, e := range duInfo.Entries {
		policy.Set(e.PolicyKey, []string{e.URL})
	}

	// 内网主机名(单标签 / .lan 之类)走本地 DNS:container 平台没有本地 DNS,不用这条
	if platform != "container" && DNSModeOf(profile) == "hijack" {
		if p, ok := in.DeployedProviders["ob-local-dns"]; ok {
			providers["ob-local-dns"] = p
		} else {
			p, err := WriteProviderEncoded(fs, rulesDir, "ob-local-dns", NewSource(3, Rule{Strs("domain_regex", localDNSRegex)}), "domain", in.MRS)
			if err != nil {
				return nil, err
			}
			providers["ob-local-dns"] = p
		}
		local := "system://"
		if platform == "openwrt" {
			local = "udp://127.0.0.1:53"
		}
		policy.Set("rule-set:ob-local-dns", local)
		localNameFilter = append(localNameFilter, "RULE-SET,ob-local-dns,real-ip")
	}

	// 分流里能落到 DNS 的那几类规则:每条按它的出口分类选上游
	type dnsRule struct {
		typ   string
		value string
		class string
	}
	var parsed []dnsRule
	var exempt []string
	fallback := "direct"
	if split {
		for i, line := range in.Rules {
			if i < in.EndTerminal || (i >= in.DirectTerminal && i < in.FirstPolicy) {
				// 511 实测:openbox-terminal-dns-exempt 收的正是前置自定义分流 + 直连主机(ghfast /
				// 订阅节点域名)这些域名规则的原文,顺序同规则表;终端分流段与站点集段不算。
				// 这些规则不进下面的 nameserver-policy(直连主机另有补充逻辑)。
				if i >= in.DirectTerminal && i < in.FirstPolicy {
					if typ, value, ok := domainRuleOf(line, in.Kinds); ok {
						exempt = append(exempt, typ+","+value)
					}
				}
				continue
			}
			parts := strings.SplitN(line, ruleTargetDelimiter, 3)
			if len(parts) < 2 {
				continue
			}
			typ, value := parts[0], parts[1]
			if typ == "MATCH" {
				// MATCH 只有两项:类型 + 出口
				if in.ClassOf != nil {
					fallback = in.ClassOf(decodeRuleTarget(value))
				}
				continue
			}
			target := ""
			if len(parts) == 3 {
				target = decodeRuleTarget(parts[2])
			}
			switch typ {
			case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
			case "RULE-SET":
				if in.Kinds[value] != "domain" {
					continue
				}
			default:
				continue
			}
			class := "direct"
			if in.ClassOf != nil {
				class = in.ClassOf(target)
			}
			parsed = append(parsed, dnsRule{typ: typ, value: value, class: class})
			if i < in.DirectTerminal {
				exempt = append(exempt, typ+","+value)
			}
		}
	}

	serversFor := func(class string) []string {
		switch class {
		case "proxy":
			return proxyURLs
		case "reject":
			return []string{"rcode://refused"}
		}
		return directURLs
	}

	// FakeIP:决定哪些域名进假 IP 池
	var warnings []string
	filterMode := ""
	if fakeIP {
		// 用户的「不进 FakeIP 的域名」。三种模式的语义不同,详见 userFakeIPFilter:
		//   rule                → 用户条目 + 按分流推出的自动条目 + MATCH(先到先得)
		//   blacklist/whitelist → 只有用户名单,交给内核按集合语义匹配
		userMode, userLines, userWarnings := userFakeIPFilter(dns, in.Kinds, providers)
		filterMode = userMode
		fakeIPFilter = append(fakeIPFilter, rewriteFilter...)
		// 指定域名 DNS:511 紧跟重写之后、本地主机名与订阅加速域名之前
		for _, e := range duInfo.Entries {
			fakeIPFilter = append(fakeIPFilter, e.Kind+","+e.Domain+",real-ip")
		}
		fakeIPFilter = append(fakeIPFilter, localNameFilter...)
		// 上游 v0.1.509 写死的三条订阅加速域名:直连 + 不进假 IP(真机 .5 mihomo.yaml
		// 的 fake-ip-filter 第 3~5 条,顺序也照它)。462 没有这三条,属于 509 新增。
		for _, h := range ghfastDirectHosts {
			fakeIPFilter = append(fakeIPFilter, "DOMAIN,"+h+",real-ip")
		}
		// 代理服务器域名:必须解析出真实 IP,否则 FakeIP 会把节点地址也换成占位地址。
		// 上游把 proxies 里每个域名型 server 按出现顺序写在这里(真机 .5 第 6~18 条)。
		for _, h := range normalizeProxyHosts(in.ProxyHosts) {
			fakeIPFilter = append(fakeIPFilter, "DOMAIN,"+h+",real-ip")
		}
		fakeIPFilter = append(fakeIPFilter, userLines...)
		warnings = append(warnings, userWarnings...)
		// 只有用户真的选了集合模式才走集合分支;功能没启用(空模式)必须按 rule,
		// 否则自动条目会被一起跳过,等于把「按分流决定方向」这个能力弄丢。
		if userMode == "blacklist" || userMode == "whitelist" {
			// 集合模式:整张表只放用户名单。DNS 重写与本地主机名虽然是 real-ip 语义,
			// 但它们是 rule 写法(带动作三段式),内核在集合模式里会把整串当域名,不能混进去。
			fakeIPFilter = append([]string{}, userLines...)
		} else {
			filterMode = "rule"
			for _, r := range parsed {
				suffix := "real-ip"
				if r.class == "proxy" {
					suffix = "fake-ip"
				}
				fakeIPFilter = append(fakeIPFilter, r.typ+","+r.value+","+suffix)
			}
		}
	}

	for _, r := range parsed {
		tag := r.value
		if r.typ != "RULE-SET" {
			tag = "ob-dns-" + ruleTagHash(r.typ, r.value)
			// 511 对这类单域名规则用 inline provider(behavior: domain, payload 一条),
			// 不再落 .yaml 文件;DOMAIN-SUFFIX 的 payload 写 "+.<域名>"(真机 .5 一致)。
			if !hasProvider(providers, tag) {
				value := r.value
				if r.typ == "DOMAIN-SUFFIX" {
					value = "+." + value
				}
				providers[tag] = Provider{Type: "inline", Behavior: "domain", Payload: []string{value}}
			}
		}
		key := "rule-set:" + tag
		if policy.Has(key) {
			continue
		}
		list := serversFor(r.class)
		if len(list) == 1 {
			policy.Set(key, list[0])
		} else {
			policy.Set(key, list)
		}
	}

	// 订阅加速域名与节点域名也要走直连 DNS(511 的 nameserver-policy 里同样是 rule-set:ob-dns-*,
	// provider 为 inline 一条)。它们已经写进 fake-ip-filter 的 real-ip 段,这里补 DNS 方向。
	// 526:DNS 分流关掉(split=false)时整段 nameserver-policy 都不加(真机 .5 只有两条重写)。
	if split {
		directNS := serversFor("direct")
		for _, h := range append(append([]string{}, ghfastDirectHosts...), normalizeProxyHosts(in.ProxyHosts)...) {
			tag := "ob-dns-" + ruleTagHash("DOMAIN", h)
			if !hasProvider(providers, tag) {
				providers[tag] = Provider{Type: "inline", Behavior: "domain", Payload: []string{h}}
			}
			key := "rule-set:" + tag
			if policy.Has(key) {
				continue
			}
			if len(directNS) == 1 {
				policy.Set(key, directNS[0])
			} else {
				policy.Set(key, directNS)
			}
		}
	}

	ipv6 := isTrue(profile["ipv6"])
	listen := "0.0.0.0:7853"
	if ipv6 {
		listen = "[::]:7853"
	}

	cfg := NewOrdered()
	cfg.Set("enable", true)
	cfg.Set("listen", listen)
	cfg.Set("ipv6", ipv6)
	if fakeIP {
		cfg.Set("enhanced-mode", "fake-ip")
	} else {
		cfg.Set("enhanced-mode", "redir-host")
	}
	cfg.Set("fake-ip-range", mihomoFakeIPRange(dns))
	range6 := ""
	if in.IPv6Mode == "node" {
		range6 = fakeIPRangeV6
	}
	cfg.Set("fake-ip-range6", range6)
	boot := direct
	if direct.Bootstrap != nil {
		boot = *direct.Bootstrap
	}
	cfg.Set("default-nameserver", []string{ServerURL(boot)})
	cfg.Set("use-system-hosts", false)
	// proxy-server-nameserver:解析代理服务器域名用的上游。上游 v0.1.509 写的是「直连 DNS」
	// 原样(真机 .5 = ["udp://223.5.5.5:53"]),不带 #RULES —— 代理隧道还没起来时,
	// 这个解析不能依赖规则分流。此前这里错用了代理 DNS(#RULES),等于让隧道自己解析自己。
	cfg.Set("proxy-server-nameserver", directURLs)
	cfg.Set("direct-nameserver", directURLs)
	cfg.Set("nameserver", serversFor(fallback))
	// 指定域名 DNS 已在重写之后、本地主机名 / 站点集策略之前并入 policy;这里按原顺序输出。
	cfg.Set("nameserver-policy", policy)
	if len(duInfo.Entries) > 0 {
		list := make([]string, 0, len(duInfo.Entries))
		for _, e := range duInfo.Entries {
			list = append(list, e.Kind+","+e.Domain)
		}
		cfg.Set("openbox-domain-upstreams", list)
	}
	cfg.SetIf(openboxParam || in.IPv6Mode == "bypass" || platform == "container", "openbox-upstream-dns", true)
	// 容器部署一直监听 53;systemd 部署由档案 dns.listen53 === true 打开(上游 v0.1.485,DNS 页「监听 53 端口」)
	cfg.SetIf(platform == "container" || (platform == "systemd" && dns["listen53"] == true), "openbox-lan-dns-listen", "0.0.0.0:53")
	cfg.SetIf(in.IPv6Mode == "bypass", "openbox-real-ipv6", true)
	// 上游 v0.1.511 的 mihomo.yaml 没有 openbox-admit-dns-listen / -local 两个键;
	// openbox-dns-policy.local:没有终端 DNS 行时是 false,有 openbox-terminal-dns 时是 true
	//(真机 .5 实测 2026-12-21:base false,加终端分流后 true)。
	policyBlock := NewOrdered()
	policyBlock.Set("rewrite", nonNilStrings(rewriteMatches))
	policyBlock.Set("local", len(in.TerminalDNS) > 0)
	policyBlock.Set("suppress-https", split)
	if in.FilterPath != "" {
		// 511:域名过滤产物文件路径;打过补丁的 mihomo 读它执行名单拦截
		policyBlock.Set("filter", in.FilterPath)
	}
	cfg.Set("openbox-dns-policy", policyBlock)

	if len(in.TerminalDNS) > 0 {
		cfg.Set("openbox-terminal-dns", in.TerminalDNS)
		cfg.Set("openbox-terminal-dns-rewrite", nonNilStrings(rewriteMatches))
		cfg.Set("openbox-terminal-dns-exempt", nonNilStrings(exempt))
		cfg.Set("openbox-terminal-proxy-nameserver", proxyURLs)
		if platform != "container" {
			localNS := "system://"
			if platform == "openwrt" {
				localNS = "udp://127.0.0.1:53"
			}
			cfg.Set("openbox-terminal-local-nameserver", []string{localNS})
		}
	}
	if fakeIP {
		// rule 模式要补收尾 MATCH;集合模式(blacklist / whitelist)不收尾,
		// 未命中时的方向由模式本身决定(blacklist → 发假 IP,whitelist → 拿真 IP)。
		if filterMode == "rule" {
			tail := "real-ip"
			if fallback == "proxy" {
				tail = "fake-ip"
			}
			cfg.Set("fake-ip-filter-mode", "rule")
			cfg.Set("fake-ip-filter", append(append([]string{}, fakeIPFilter...), "MATCH,"+tail))
		} else {
			// 集合模式(blacklist / whitelist):不写 MATCH,也不掺系统自动条目。
			// 语义与内核一致,两者都是「集合 + 单一方向」,与顺序无关:
			//   blacklist —— 命中任何一行就返回真实 IP,没命中一律发 fake-ip
			//   whitelist —— 命中才发 fake-ip,没命中返回真实 IP
			// 注意这与本模块自己的 rule 模式结果不同:rule 末尾补 MATCH,<tail>,
			// 按分流自动推出的条目也在里面,所以没命中的域名方向由 tail 决定。
			// 用户选了集合模式,就是只要这一张名单,不再跟随分流。
			cfg.Set("fake-ip-filter-mode", filterMode)
			if len(fakeIPFilter) > 0 {
				cfg.Set("fake-ip-filter", fakeIPFilter)
			}
		}
	}

	return &DNSBuildResult{Providers: providers, Config: cfg, Warnings: warnings}, nil
}

// ruleTagHash 对应上游 `ob-dns-` + sha256("<类型>,<值>") 的前 16 位十六进制。
func ruleTagHash(typ, value string) string {
	sum := sha256.Sum256([]byte(typ + "," + value))
	return hex.EncodeToString(sum[:])[:16]
}

func hasProvider(m map[string]Provider, tag string) bool { _, ok := m[tag]; return ok }

func hasOpenboxParam(urls []string) bool {
	for _, u := range urls {
		if strings.Contains(u, "openbox-") {
			return true
		}
	}
	return false
}

// domainRuleOf 取一条规则里的域名类条件(与 nameserver-policy 解析同一口径),不是域名类规则返回 ok=false。
func domainRuleOf(line string, kinds map[string]string) (typ, value string, ok bool) {
	parts := strings.SplitN(line, ruleTargetDelimiter, 3)
	if len(parts) < 2 || parts[0] == "MATCH" {
		return "", "", false
	}
	typ, value = parts[0], parts[1]
	switch typ {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
		return typ, value, true
	case "RULE-SET":
		if kinds[value] == "domain" {
			return typ, value, true
		}
	}
	return "", "", false
}

// mihomoDNSUpstreamBypassIPs 收集 mihomo 入口旁路要放行的直连 DNS 上游 IP:
// 直连主上游、直连备用(含 v0.1.521 自动并入的其余系统 DNS)以及它们各自的 bootstrap。
// 只给真实 IP 文本,域名 / DoH URL 交给 BuildEntryNft 的 upstreamIPList 过滤。
func mihomoDNSUpstreamBypassIPs(set DNSUpstreamSet) []string {
	out := []string{}
	add := func(u DNSUpstreamServer) {
		if u.Server != "" {
			out = append(out, u.Server)
		}
		if u.Bootstrap != nil && u.Bootstrap.Server != "" {
			out = append(out, u.Bootstrap.Server)
		}
	}
	add(set.Direct)
	for _, u := range set.DirectExtras {
		add(u)
	}
	return out
}
