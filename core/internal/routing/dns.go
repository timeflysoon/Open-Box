package routing

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/clientroutes"
	"github.com/timeflysoon/Open-Box/core/internal/dnsrewrite"
	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// 对应上游 engine/dns.mjs(基线 v0.1.318 快照)的 buildDnsWithResolvers:生成 sing-box 的 dns 段,
// 同时交出「谁用哪台解析器」的映射(Resolvers)和每条 dns.rules 归谁(RuleOwners)。
// 输出用 map[string]any(sing-box 不在乎键序;数组里的规则顺序才是语义,逐条保持)。
//
// 相对旧版(backup 分支)的主要变化,都在 buildDnsWithResolvers 里:
//   - 代理侧只有一组解析器(dns-proxy + 每个备用上游一台 dns-proxy__altN),不再每个站点集 / 自定义出口 / 终端各开一台;
//   - 直连侧 / 代理侧都可以配备用上游,和主上游并发竞速(evaluate + respond),谁先给出 NOERROR 用谁的;
//   - 站点集和兜底的代理支包进热切换开关(flip.go),直连支紧跟其后,翻面只改开关文件、不重启内核;
//   - 终端分流按终端答:「不进内核」「直连」的终端用单独的 dns-terminal-direct;dnsmasq 模式下本地主机名交回 dnsmasq;
//   - HTTPS / SVCB 查询直接回 NOERROR 空应答;DNS 重写、订阅 / 节点站点直连的规则集、FakeIP、IPv6 分层照新基线。

const (
	FakeIPV4 = "198.19.0.0/16"
	FakeIPV6 = "2001:2::/49"
	// fakeIPCacheV6 是缓存文件名里的 v6 段:511 的 FakeIP 范围已换成 2001:2::/49,
	// 但 cache_file 仍沿用 462/旧版本的 fc00::/18,不能跟着改,否则升级后找不到旧缓存。
	fakeIPCacheV6 = "fc00::/18"
	fakeIPTag     = "dns-fakeip"

	// ForeignFakeIPV4 / ForeignFakeIPV6 是「另一个内核」的假 IP 池(mihomo 的 198.18.0.0/16 与 2001:2:0:8000::/49)。
	// sing-box 模式下上游 v0.1.511 在 route.rules 里紧跟 tun 防回环那条 reject 之后把这两个段整个拒绝
	// (2026-12-11 真机:.5 的 config.json 第 5 条 `{"action":"reject","ip_cidr":["198.18.0.0/16","2001:2:0:8000::/49"]}`;
	// v0.1.462 的 sing-box 配置里没有这一条,511 才有 → 按协议对齐 511)。
	ForeignFakeIPV4 = "198.18.0.0/16"
	ForeignFakeIPV6 = "2001:2:0:8000::/49"

	// ProxyResolverTag 是代理侧的解析器:走代理的域名(站点集、兜底、前置自定义分流、终端分流)都交给它。
	// 连上游走哪条线路由部署时的「目标分流」按上游地址判(Node 端写 detour),这里先写兜底的 selector。
	ProxyResolverTag = "dns-proxy"
	// TerminalDirectTag 是按终端答的直连解析器:和 dns-direct 同一个上游,单独一个 tag。内核只把 dns-direct 那一组的
	// 应答写进入口放行集合,这些终端的答案不能写进去。
	TerminalDirectTag = "dns-terminal-direct"
)

var localSuffixes = []string{".lan", ".local", ".home", ".internal", ".home.arpa"}

// FakeIPCachePath:按地址池隔离缓存文件(旧内核清理单栈 FakeIP 缓存时缺失的 IPv6 bucket 会使事务回滚;
// 升级换池后也不会继续返回旧占位地址)。池子取档案里此刻生效的那份(见 FakeIPRange)。
func FakeIPCachePath(base string, profile any) string {
	pool := FakeIPRange(profile) + "-" + fakeIPCacheV6
	return base + ".fakeip-" + regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(pool, "_")
}

// FakeIPRange:v4 的 fake-ip 地址池(sing-box 的 inet4_range)。档案 dns.fakeIpRange 合法时用它,
// 否则用缺省 198.19.0.0/16。合法 = IPv4 CIDR、掩码 /15~/24(与面板校验同一口径),主机位非零的按该掩码
// 的网络地址写进配置(sing-box 只收网络地址,写错会让整份配置起不来);IPv6 池没有公开材料,不跟着改。
func FakeIPRange(profile any) string {
	raw, ok := jsx.Get(jsx.Get(profile, "dns"), "fakeIpRange").(string)
	if !ok {
		return FakeIPV4
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil || !p.Addr().Is4() {
		return FakeIPV4
	}
	if p.Bits() < 15 || p.Bits() > 24 {
		return FakeIPV4
	}
	return p.Masked().String()
}

// DNSStrategy:内核解析的地址族。没开 IPv6 只要 A(路由器上 v6 出不去)。
func DNSStrategy(profile any) string {
	if jsx.Truthy(jsx.Get(profile, "ipv6")) {
		return "prefer_ipv4"
	}
	return "ipv4_only"
}

// DirectHostSets:订阅和节点站点直连的本地规则集(部署时的 directHostSets)。地址变了只换文件、不重启内核。
// DirectHostSets 是订阅和节点站点直连的两份本地规则集 tag(域名 / IP);dns 只用域名那份,route 两份都用。
type DirectHostSets struct{ Domain, IP string }

// TerminalDNS 对应 options.terminalDns。
type TerminalDNS struct {
	AutoRedirect bool
	// DirectBypassOff 为真表示「直连不进内核」关着(JS 里 directBypass === false)。取反存放,零值就是 JS 的缺省(开)。
	DirectBypassOff bool
	// AdmitDirect:「只让这些终端进内核」名单外终端的专用入站 tag(engine/config.mjs 的 DNS_DIRECT_INBOUND_TAG);空串 = 没有。
	AdmitDirect string
}

// DNSOptions 是旧版 buildDns 的 options。
type DNSOptions struct {
	SystemDNS      []any                // 部署时读到的系统上游 DNS;「上游 DNS」取第一个真值
	GroupTags      []string             // 节点管理里出到配置的条目(含内置直连 / 拒绝)
	Builtin        builtinTags          // 内置出站的当前名字与启用开关
	Selections     map[string]any       // 内核里各 selector 当前的选择
	DirectHostSets *DirectHostSets      // 订阅和节点站点直连(规则集形态,部署用);nil = 没有
	DirectDomains  []string             // 订阅和节点站点直连(直接给域名,测试用);DirectHostSets 为 nil 时才用
	RuleLists      ruleLists            // 规则集链接的形状表
	ClientRoutes   []clientroutes.Route // 终端分流(normalizeClientRoutes 整理过的)
	KnownOutbounds map[string]bool      // nil = 没传(不检查)
	FilterRules    []any                // 域名过滤产生的 DNS 规则
	Terminal       TerminalDNS
	// SkipRuleSetRows 按行下标标记「引用了规则集、出口又不在已知出站表里」的前置自定义行:
	// 这些行不写 DNS 规则(否则会引用路由里没声明的规则集,sing-box 1.14 起判整份配置非法)。
	// 行本身不删,下标仍与档案一致,Resolvers.Custom 也照样占位。nil = 不跳(直接调 BuildDNS 的测试不受影响)。
	SkipRuleSetRows []bool
	// GhfastDirect:订阅加速域名用直连侧解析(同路由那条)。生产装配置 true,测试默认 false。
	GhfastDirect bool
	// ClientDNSServers:终端自己配的自定义 DNS 服务器(dns-terminal-custom-<id>.upstream;由 config.PlanClientDNS 生成)。
	// 511 实测排在代理侧解析器之后、FakeIP 服务器之前。
	ClientDNSServers []map[string]any
	// DnsmasqLocalTunRules:v0.1.521 起正式装配(dnsmasq 模式)给 tun-in 进来的本地主机名
	// 追加 dns-local 两条规则,避免 53 改 hijack-dns 后被 FakeIP/直连上游吞掉。直接调 BuildDNS 的
	// 旧向量默认 false,由 config.BuildDetailed 置 true,生产行为与真机 .5 一致。
	DnsmasqLocalTunRules bool
}

// Resolvers 是「谁用哪台解析器」:站点集名 → 解析器 tag、前置自定义分流每一行 → tag(拒绝行 / 纯 IP 行为 null)、
// 指定终端的来源 → tag、兜底 → tag。routing 的 buildRoute 按它给路由规则加「先解析再判 IP 规则」的 resolve 动作。
type Resolvers struct {
	Policies map[string]string `json:"policies"`
	Custom   []any             `json:"custom"`
	Clients  []ClientResolver  `json:"clients"`
	Fallback string            `json:"fallback"`
}

type ClientResolver struct {
	Sources []string `json:"sources"`
	Server  string   `json:"server"`
}

// RuleOwner:每条 dns.rules 归谁。内核日志里 `dns: match[N]` 只给规则下标,直连应答放行要知道命中的是哪个站点集,
// 才能按站点集顺序判「前面有没有走代理的 IP 规则会先抢走这个地址」。记成区段 [From, To)。
// Kind:custom(前置自定义第 Index 行)/ directHosts / client / policy(第 Index 个站点集)/ fallback。
type RuleOwner struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Kind  string `json:"kind"`
	Index int    `json:"index"`
	Name  string `json:"name"`
}

type DNSResult struct {
	DNS        map[string]any `json:"dns"`
	Resolvers  Resolvers      `json:"resolvers"`
	RuleOwners []RuleOwner    `json:"ruleOwners"`
}

// DNSFakeIPEnabled:只给走代理的域名发占位地址。
func DNSFakeIPEnabled(profile any) bool {
	dns := jsx.Get(profile, "dns")
	if !jsx.Truthy(dns) {
		return false
	}
	return jsx.Get(dns, "split") != false && jsx.Get(dns, "fakeIpForProxy") == true
}

// IPv6ProxyMode:off / node / ipv4 / bypass。
func IPv6ProxyMode(profile any) string {
	if !jsx.Truthy(profile) || !jsx.Truthy(jsx.Get(profile, "ipv6")) {
		return "off"
	}
	switch jsx.Get(profile, "ipv6Proxy") {
	case "ipv4":
		return "ipv4"
	case "bypass":
		return "bypass"
	}
	return "node"
}

// IPv6InTun:开着 ipv6 且不是「不进内核」。
func IPv6InTun(profile any) bool {
	return jsx.Truthy(jsx.Get(profile, "ipv6")) && IPv6ProxyMode(profile) != "bypass"
}

// DNSMode 取 (profile.dns && profile.dns.mode) || 'hijack';非字符串的真值不等于任何已知模式。
func DNSMode(profile any) string {
	m := jsx.Get(jsx.Get(profile, "dns"), "mode")
	if !jsx.Truthy(m) {
		return "hijack"
	}
	if s, ok := m.(string); ok {
		return s
	}
	return "\x00non-string"
}

// customDnsMatch:前置自定义分流的一行 → 一条 DNS 规则的匹配部分。只按 IP / 端口分流的行不进 DNS。
func customDnsMatch(r CustomRule, l ruleLists) map[string]any {
	if r.Type == "ipCidr" || r.Type == "geoip" || r.Type == "port" {
		return nil
	}
	if tag := customRuleTag(r); tag != "" {
		tags := dnsRulesetTags([]string{tag}, l)
		if len(tags) == 0 {
			return nil
		}
		return map[string]any{"rule_set": tags}
	}
	field := map[string]string{"domain": "domain", "domainSuffix": "domain_suffix", "domainKeyword": "domain_keyword"}[r.Type]
	if field == "" {
		return nil
	}
	return map[string]any{field: []string{r.Value}}
}

// dnsSafeMatch 把匹配条件里「只含 ip_cidr 的 rule_set」剔掉,返回新的 map(不需要改时原样返回)。
//
// sing-box 1.14 起,DNS 规则里引用只含 ip_cidr 的 rule_set(geoip-*、规则集链接的 <tag>-ip)
// 会被判成 Legacy Address Filter Fields,启动直接 FATAL:
//
//	initialize dns router: validate dns rule[2]: sub rule[0]:
//	Legacy Address Filter Fields in DNS rules is deprecated in sing-box 1.14.0
//
// 真机表现:切内核到 sing-box 时预检「目标内核配置」未通过,切不过去。
// 全被剔掉时把 rule_set 键删掉,不留空数组。
func dnsSafeMatch(match map[string]any) map[string]any {
	raw, has := match["rule_set"]
	if !has {
		return match
	}
	// rule_set 可能是 []string(内部生成)或 []any(从 JSON 解出来)
	var all []string
	switch v := raw.(type) {
	case []string:
		all = v
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				all = append(all, s)
			}
		}
	default:
		return match
	}
	kept := make([]string, 0, len(all))
	for _, t := range all {
		if isIPRuleSetTag(t) {
			continue
		}
		kept = append(kept, t)
	}
	if len(kept) == len(all) {
		return match
	}
	out := make(map[string]any, len(match))
	for k, v := range match {
		out[k] = v
	}
	if len(kept) == 0 {
		delete(out, "rule_set")
	} else {
		out["rule_set"] = kept
	}
	return out
}

// policyDnsRule:策略的域名类条件 → 一条 DNS 规则(ip_cidr 不进来)。
func policyDnsRule(p Policy, server string, l ruleLists) map[string]any {
	rule := map[string]any{}
	if server != "" {
		rule["server"] = server
	}
	if tags := dnsRulesetTags(p.Rulesets, l); len(tags) > 0 {
		rule["rule_set"] = tags
	}
	if len(p.Domain) > 0 {
		rule["domain"] = p.Domain
	}
	if len(p.DomainSuffix) > 0 {
		rule["domain_suffix"] = p.DomainSuffix
	}
	if len(p.DomainKeyword) > 0 {
		rule["domain_keyword"] = p.DomainKeyword
	}
	return rule
}

func hasDomainCondition(p Policy, l ruleLists) bool {
	return len(dnsRulesetTags(p.Rulesets, l)) > 0 || len(p.Domain) > 0 || len(p.DomainSuffix) > 0 || len(p.DomainKeyword) > 0
}

func withKeys(base map[string]any, kv ...any) map[string]any {
	out := make(map[string]any, len(base)+len(kv)/2)
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func merge(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// extraTag:备用上游的服务器 tag,主 tag 后面挂序号(从 1 起)。tag 只在配置内部用,不对外。
func extraTag(tag string, i int) string { return fmt.Sprintf("%s__alt%d", tag, i+1) }

func httpsRRRule() map[string]any {
	// HTTPS(65)/ SVCB(64)类型的查询直接回 NOERROR 空应答:浏览器并发发 A / AAAA / HTTPS 三种查询,HTTPS 那条经代理侧
	// 解析器常常没有应答,浏览器要等它超时(约 10 秒)才重试。HTTPS 记录只用来做 ECH / ALPN 提示,没有它浏览器直接按 A / AAAA 连。
	return map[string]any{"query_type": []string{"HTTPS", "SVCB"}, "action": "predefined", "rcode": "NOERROR"}
}

func localNameRules(dnsMode string) []any {
	// 劫持模式下局域网的查询根本到不了 dnsmasq,而本地主机名(DHCP 租约名、/etc/hosts、*.lan)只有 dnsmasq 认得:
	// 这类名字交给 local(→ 路由器自己的 dnsmasq),其余一律不走 local。dnsmasq 转发模式不需要:客户端本来就先经过 dnsmasq。
	if dnsMode != "hijack" {
		return []any{}
	}
	return []any{
		map[string]any{"domain_suffix": localSuffixes, "server": "dns-local"},
		map[string]any{"domain_regex": []string{"^[^.]+$"}, "server": "dns-local"},
	}
}

// BuildDNS 相当于 buildDnsWithResolvers(profile, options)。
func BuildDNS(profile any, o DNSOptions) (DNSResult, error) {
	dnsConf := jsx.Get(profile, "dns")
	if jsx.IsUndefined(dnsConf) {
		return DNSResult{}, errors.New("Cannot read properties of undefined (reading 'split')")
	}
	if dnsConf == nil {
		return DNSResult{}, errors.New("Cannot read properties of null (reading 'split')")
	}
	strategy := DNSStrategy(profile)
	dnsMode := DNSMode(profile)
	b := o.Builtin
	directUp := directUpstream(profile, o.SystemDNS)
	directEntries := dnsServerEntries(directUp, "dns-direct", "", profile, o.SystemDNS)
	localRules := localNameRules(dnsMode)
	localServers := []any{}
	if len(localRules) > 0 {
		localServers = append(localServers, map[string]any{"type": "local", "tag": "dns-local"})
	}

	resolvers := Resolvers{Policies: map[string]string{}, Custom: []any{}, Clients: []ClientResolver{}, Fallback: "dns-direct"}
	ruleOwners := []RuleOwner{}

	// DNS 重写(engine/dns-rewrite.mjs):命中源域名的查询交给面板进程开的重写服务,排在所有规则最前面。
	rewrite := dnsrewrite.NormalizeDnsRewrite(dnsConf)
	rewriteRules := []any{}
	if rewrite.Enabled {
		rewriteRules = dnsrewrite.RewriteDnsRules(rewrite.Rules)
	}
	filterRules := o.FilterRules
	rewriteServers := []any{}
	if len(rewriteRules) > 0 {
		rewriteServers = append(rewriteServers, dnsrewrite.RewriteDnsServer())
	}

	// 终端分流:哪些终端的解析由内核按终端答。劫持模式下内核接得到每台终端的查询,老样子全部按终端答;
	// dnsmasq 模式下只有入口把查询转给内核 DNS 入站的那几类才看得到来源。
	split := jsx.Truthy(jsx.Get(dnsConf, "split"))
	tdo := clientroutes.TerminalDNSOptions{
		DNSMode: dnsMode, AutoRedirect: o.Terminal.AutoRedirect, DirectBypass: !o.Terminal.DirectBypassOff,
		SplitDNS: split, DirectTag: b.direct, BlockTag: b.block,
	}
	answersPerTerminal := func(cr clientroutes.Route) bool {
		return dnsMode == "hijack" || clientroutes.TerminalDNSRedirected(cr, tdo)
	}
	// 自定义 DNS:配了专用解析器的终端,查询一律交给它(排在本地主机名、域名过滤之后,其余规则之前),
	// 路由侧「先解析再判 IP 规则」的 resolve 也用它,和终端实际拿到的地址一致。
	terminalCustomRules := []any{}
	for _, cr := range o.ClientRoutes {
		if cr.DNSTag == "" || !answersPerTerminal(cr) {
			continue
		}
		match := clientroutes.SourceMatch(cr)
		if match == nil {
			continue
		}
		terminalCustomRules = append(terminalCustomRules, merge(match, map[string]any{"server": cr.DNSTag}))
		if _, byIP := match["source_ip_cidr"]; byIP {
			resolvers.Clients = append(resolvers.Clients, ClientResolver{cr.Sources, cr.DNSTag})
		}
	}
	// 「只让这些终端进内核」名单外终端的专用入站:查询一律直连解析。
	admitInbound := o.Terminal.AdmitDirect
	// dnsmasq 模式下转进来的终端不再经过 dnsmasq:本地主机名照劫持模式的办法交回 dnsmasq,只管这些终端。
	terminalLocalRules := []any{}
	if dnsMode == "dnsmasq" {
		// v0.1.521:53 端口改由 hijack-dns 接管后,从 tun-in 进来的本地主机名查询不再经过
		// dnsmasq 出站回送;本地后缀 / 单标签名字统一交给 dns-local(系统 resolver → dnsmasq),
		// 与劫持模式和 mihomo 的本地域名处理保持一致,避免被 FakeIP / 直连上游吞掉。
		matches := []map[string]any{}
		if o.DnsmasqLocalTunRules {
			matches = append(matches, map[string]any{"inbound": []string{"tun-in"}})
		}
		for _, cr := range o.ClientRoutes {
			// 511 split=false:只有配了自定义 DNS 的终端才生成这类本地主机名规则(「只让这些进内核」名单不生成)。
			if !split && cr.DNSTag == "" {
				continue
			}
			if !clientroutes.TerminalDNSRedirected(cr, tdo) {
				continue
			}
			if m := clientroutes.SourceMatch(cr); m != nil {
				matches = append(matches, m)
			}
		}
		if admitInbound != "" && split {
			matches = append(matches, map[string]any{"inbound": []string{admitInbound}})
		}
		for _, m := range matches {
			terminalLocalRules = append(terminalLocalRules,
				merge(m, map[string]any{"domain_suffix": localSuffixes, "server": "dns-local"}),
				merge(m, map[string]any{"domain_regex": []string{"^[^.]+$"}, "server": "dns-local"}))
		}
	}

	if !split {
		servers := []any{}
		for _, e := range directEntries {
			servers = append(servers, e)
		}
		servers = append(servers, rewriteServers...)
		// 511 split=false:域名指定上游的 server 紧跟重写、排在终端自定义 DNS 与 dns-local 之前
		duRules := domainUpstreamRules(profile, dnsConf, o.SystemDNS, func(up upstream, tag string) {
			for _, e := range dnsServerEntries(up, tag, "", profile, o.SystemDNS) {
				servers = append(servers, e)
			}
		})
		for _, cs := range o.ClientDNSServers {
			servers = append(servers, cs)
		}
		if len(localRules) > 0 || len(terminalLocalRules) > 0 {
			servers = append(servers, localServers...)
			if len(localServers) == 0 {
				servers = append(servers, map[string]any{"type": "local", "tag": "dns-local"})
			}
		}
		only := map[string]any{"servers": servers, "final": "dns-direct", "strategy": strategy, "reverse_mapping": true}
		if len(rewriteRules) > 0 || len(localRules) > 0 || len(terminalLocalRules) > 0 || len(duRules) > 0 || len(filterRules) > 0 || len(terminalCustomRules) > 0 {
			rules := []any{}
			rules = append(rules, rewriteRules...)
			rules = append(rules, localRules...)
			rules = append(rules, terminalLocalRules...)
			rules = append(rules, filterRules...)
			rules = append(rules, duRules...)
			if len(terminalCustomRules) > 0 {
				ruleOwners = append(ruleOwners, RuleOwner{From: len(rules), To: len(rules) + len(terminalCustomRules), Kind: "client", Index: 0, Name: ""})
				rules = append(rules, terminalCustomRules...)
			}
			only["rules"] = rules
		}
		return DNSResult{DNS: only, Resolvers: resolvers, RuleOwners: ruleOwners}, nil
	}

	conf := normalizeRouting(jsx.Get(profile, "routing"))
	proxyUp := proxyUpstream(profile, o.SystemDNS)
	proxyExtras := proxyExtraUpstreams(profile, o.SystemDNS)
	directExtras := directExtraUpstreams(profile, o.SystemDNS)
	// 代理侧只有这一组解析器:detour 先写兜底的 selector,部署时按目标分流改成上游地址该走的出口。
	// 上游 DNS 固定直连,不写 detour。
	proxyDetour := func(up upstream) string {
		if up.Wan {
			return ""
		}
		return conf.Fallback.Name
	}
	servers := []any{}
	appendEntries := func(up upstream, tag, detour string) {
		for _, e := range dnsServerEntries(up, tag, detour, profile, o.SystemDNS) {
			servers = append(servers, e)
		}
	}
	for _, e := range directEntries {
		servers = append(servers, e)
	}
	for i, up := range directExtras {
		appendEntries(up, extraTag("dns-direct", i), "")
	}
	servers = append(servers, rewriteServers...)
	// 511 split=true:域名指定上游的 server 紧跟重写、排在代理侧解析器之前。
	duRules := domainUpstreamRules(profile, dnsConf, o.SystemDNS, func(up upstream, tag string) {
		appendEntries(up, tag, "")
	})
	appendEntries(proxyUp, ProxyResolverTag, proxyDetour(proxyUp))
	for i, up := range proxyExtras {
		appendEntries(up, extraTag(ProxyResolverTag, i), proxyDetour(up))
	}
	// 终端自定义 DNS(511 实测:紧跟代理侧解析器,在 FakeIP / dns-local 之前)
	for _, cs := range o.ClientDNSServers {
		servers = append(servers, cs)
	}

	// 511 规则顺序:重写 → 本地主机名 / 终端本地 → HTTPS 空应答 → 域名过滤 → 域名指定上游 → 直连主机 / 加速域名 → 终端自定义 → 站点集 → 兜底。
	rules := []any{}
	rules = append(rules, rewriteRules...)
	rules = append(rules, localRules...)
	rules = append(rules, terminalLocalRules...)
	rules = append(rules, httpsRRRule())
	rules = append(rules, filterRules...)
	rules = append(rules, duRules...)

	own := func(kind string, index int, name string, body func()) {
		from := len(rules)
		body()
		if len(rules) > from {
			ruleOwners = append(ruleOwners, RuleOwner{From: from, To: len(rules), Kind: kind, Index: index, Name: name})
		}
	}

	// 按终端答的直连解析器:有终端用到时才建,备用上游跟 dns-direct 一样竞速。
	terminalDirectServers := false
	terminalDirect := func() string {
		if !terminalDirectServers {
			terminalDirectServers = true
			appendEntries(directUp, TerminalDirectTag, "")
			for i, up := range directExtras {
				appendEntries(up, extraTag(TerminalDirectTag, i), "")
			}
		}
		return TerminalDirectTag
	}

	// 每个站点集的域名怎么解析,看它此刻实际走哪:走直连 → dns-direct;走代理 → 代理侧解析器。"此刻走哪"优先用内核里
	// 当前的选择(selections),内核没在跑时才退回档案里的默认。
	members := policyOutboundOptions(o.GroupTags, b)
	selections := o.Selections
	if selections == nil {
		selections = map[string]any{}
	}
	goesDirect := func(name, def string) bool { return policyGoesDirect(name, def, members, b, selections) }

	fakeIP := DNSFakeIPEnabled(profile)
	v6mode := IPv6ProxyMode(profile)
	// 代理 v6 降为 IPv4:走代理的匹配 AAAA 直接回空(NOERROR、没有记录)。用 predefined 动作而不是规则上的
	// strategy: ipv4_only——后者在 sing-box 1.14 里是遗留写法,和 query_type 不能共存、启动直接 FATAL。
	proxyV4Only := v6mode == "ipv4"
	// FakeIP 的占位只在「代理也管 v6」(交给节点)时连 AAAA 一起给。
	fakeIPTypes := []string{"A"}
	if v6mode == "node" {
		fakeIPTypes = []string{"A", "AAAA"}
	}
	emptyAAAA := func(match map[string]any) map[string]any {
		return merge(match, map[string]any{"query_type": []string{"AAAA"}, "action": "predefined", "rcode": "NOERROR"})
	}

	// 竞速规则:mk(tail) 负责套上这条规则该有的条件(普通规则 / 带热切换开关的 logical),这里只管「并发发起 +
	// 谁先回 NOERROR 谁赢 + 都没成时落回普通规则」。没配备用上游时退化成一条普通规则。
	// 响应 tag 必须整份配置唯一(内核:duplicate evaluate tag 直接 FATAL);同一条规则被 splitRuleSetConditions 拆成几段时,每段各占一个号。
	raceSeq := 0
	pushRaceOrPlain := func(mk func(tail map[string]any) any, tag string, extras []upstream) {
		if len(extras) == 0 {
			rules = append(rules, mk(map[string]any{"server": tag}))
			return
		}
		tags := []string{tag}
		for i := range extras {
			tags = append(tags, extraTag(tag, i))
		}
		round := raceSeq
		raceSeq++
		responseTag := func(i int) string { return fmt.Sprintf("race-%d-%d", round, i) }
		for i, t := range tags {
			rules = append(rules, mk(map[string]any{"action": "evaluate", "server": t, "tag": responseTag(i)}))
		}
		// respond 规则只按响应 tag 匹配,不带域名条件:tag 是这一段专属的,不会串台。
		for i := range tags {
			rules = append(rules, map[string]any{"match_response": responseTag(i), "response_rcode": "NOERROR", "action": "respond", "race": true})
		}
		// 几个上游都没给出 NOERROR:落回主上游那条普通规则,行为和单上游时一样。
		rules = append(rules, mk(map[string]any{"server": tag}))
	}
	plain := func(match map[string]any) func(map[string]any) any {
		return func(tail map[string]any) any { return merge(match, tail) }
	}
	// dnsSafe 把匹配条件里「只含 ip_cidr 的 rule_set」剔掉。
	//
	// sing-box 1.14 起,DNS 规则里出现这种 rule_set 会被判成 Legacy Address Filter Fields,
	// 启动直接 FATAL(initialize dns router: validate dns rule[N]: sub rule[0] ...)。
	// dnsRulesetTags 已经在源头过滤了 geoip-* / <tag>-ip / 只含 IP 的形状,这里是最后一道:
	// splitRuleSetConditions 会把 rule_set 拆进子规则,其它调用点(自定义分流、直连主机、
	// 终端分流)也可能带进来,统一在写进 dns.rules 之前再筛一遍。
	dnsSafe := dnsSafeMatch
	pushProxyRule := func(match map[string]any, tag string) {
		for _, part := range splitRuleSetConditions(dnsSafe(match)) {
			if proxyV4Only {
				rules = append(rules, emptyAAAA(part))
			}
			if fakeIP {
				rules = append(rules, merge(part, map[string]any{"query_type": fakeIPTypes, "server": fakeIPTag}))
			}
			pushRaceOrPlain(plain(part), tag, proxyExtras)
		}
	}

	// 热切换(flip.go):站点集此刻走直连还是走代理不定死在规则结构里。每个站点集两支都写——包了开关的代理支在前,
	// 直连支紧跟其后——翻面只改写开关文件,不重启内核。前置自定义分流 / 终端分流那两块的出口是设置里定死的,不用成对。
	flipFlags := FlipFlagMap(conf)
	pushFlipPair := func(match map[string]any, tag, flag string) {
		sw := func() map[string]any { return map[string]any{"rule_set": []string{flag}} } // 每条规则各用一份,不共享
		for _, part := range splitRuleSetConditions(match) {
			if proxyV4Only {
				rules = append(rules, andRule([]map[string]any{part, sw(), {"query_type": []string{"AAAA"}}}, map[string]any{"action": "predefined", "rcode": "NOERROR"}))
			}
			// FakeIP:占位地址那条排在真实解析器前面,同样挂着开关(翻到直连后 A 查询就回真实地址)。
			if fakeIP {
				rules = append(rules, andRule([]map[string]any{part, sw(), {"query_type": fakeIPTypes}}, map[string]any{"server": fakeIPTag}))
			}
			pushRaceOrPlain(func(tail map[string]any) any { return andRule([]map[string]any{part, sw()}, tail) }, tag, proxyExtras)
			pushRaceOrPlain(plain(part), "dns-direct", directExtras)
		}
	}

	// 「不进内核」的终端整台不进内核,前置自定义分流也管不到它们,解析排在前置自定义分流前面:一律直连解析、给真实地址
	// (前置自定义分流里走代理的域名会拿到占位地址,那只有内核认得)。
	bypassFrom := len(rules)
	if admitInbound != "" {
		pushRaceOrPlain(plain(map[string]any{"inbound": []string{admitInbound}}), terminalDirect(), directExtras)
	}
	for _, cr := range o.ClientRoutes {
		if !cr.Bypass || !answersPerTerminal(cr) {
			continue
		}
		match := clientroutes.SourceMatch(cr)
		if match == nil {
			continue
		}
		pushRaceOrPlain(plain(match), terminalDirect(), directExtras)
		if _, byIP := match["source_ip_cidr"]; byIP {
			resolvers.Clients = append(resolvers.Clients, ClientResolver{cr.Sources, TerminalDirectTag})
		}
	}
	if len(rules) > bypassFrom {
		ruleOwners = append(ruleOwners, RuleOwner{From: bypassFrom, To: len(rules), Kind: "client", Index: 0, Name: ""})
	}

	if customPolicyActive(conf.Custom) {
		for customIndex, rule := range conf.Custom.Rules {
			customIndex, rule := customIndex, rule
			own("custom", customIndex, "", func() {
				// 出口不在已知出站表里、又引用了规则集的行:不写规则(见 DNSOptions.SkipRuleSetRows),
				// 否则 DNS 会引用路由里没声明的规则集,sing-box 1.14 起拒绝整份配置。
				if customIndex < len(o.SkipRuleSetRows) && o.SkipRuleSetRows[customIndex] {
					resolvers.Custom = append(resolvers.Custom, nil)
					return
				}
				match := customDnsMatch(rule, o.RuleLists)
				if match == nil {
					resolvers.Custom = append(resolvers.Custom, nil)
					return
				}
				target := customOutboundTag(rule, b)
				if target == b.direct {
					pushRaceOrPlain(plain(match), "dns-direct", directExtras)
					resolvers.Custom = append(resolvers.Custom, "dns-direct")
					return
				}
				// 出口是拒绝的行:解析也拒,和连接侧一致(明确拒绝不能变成「先解析再说」)。
				if target == b.block {
					rules = append(rules, merge(match, map[string]any{"action": "reject"}))
					resolvers.Custom = append(resolvers.Custom, nil)
					return
				}
				pushProxyRule(match, ProxyResolverTag)
				resolvers.Custom = append(resolvers.Custom, ProxyResolverTag)
			})
		}
	}

	// 订阅和节点站点直连:它们的域名也用直连侧解析。部署的配置引用域名那份本地规则集(地址变了只换文件、不重启内核);
	// 直接给地址的(测试)照旧写进规则。
	if o.DirectHostSets != nil {
		own("directHosts", 0, "", func() {
			pushRaceOrPlain(plain(map[string]any{"rule_set": []string{o.DirectHostSets.Domain}}), "dns-direct", directExtras)
		})
	} else if len(o.DirectDomains) > 0 {
		own("directHosts", 0, "", func() {
			pushRaceOrPlain(plain(map[string]any{"domain": o.DirectDomains}), "dns-direct", directExtras)
		})
	}

	// 订阅加速域名(上游 v0.1.509 写死):交给直连侧解析,排在节点/订阅直连之后,位置与 511 的 dns 规则一致
	if o.GhfastDirect {
		own("ghfast", 0, "", func() {
			pushRaceOrPlain(plain(map[string]any{"domain": append([]string{}, ghfastDirectDomains...)}), "dns-direct", directExtras)
		})
	}
	// 终端自定义 DNS(511 实测排在直连主机 / 订阅加速域名之后、站点集与终端分流之前)
	if len(terminalCustomRules) > 0 {
		ruleOwners = append(ruleOwners, RuleOwner{From: len(rules), To: len(rules) + len(terminalCustomRules), Kind: "client", Index: 0, Name: ""})
		rules = append(rules, terminalCustomRules...)
	}

	// 终端分流:指定来源的终端,解析跟着它的出口是直连还是代理(直连给真实地址,代理给占位地址 / 交给代理侧解析器)。
	// 「不进内核」的终端上面已经答过了,这里不再写。
	clientFrom := len(rules)
	for _, cr := range o.ClientRoutes {
		// 配了自定义 DNS 的终端上面已经有专用规则(terminalCustomRules),511 实测不再生成
		// 代理侧 / FakeIP / 直连解析规则。
		if cr.Bypass || cr.DNSTag != "" || !answersPerTerminal(cr) {
			continue
		}
		match := clientroutes.SourceMatch(cr)
		if match == nil || cr.Outbound == "" {
			continue
		}
		_, byIP := match["source_ip_cidr"]
		if cr.Outbound == b.block {
			rules = append(rules, merge(match, map[string]any{"action": "reject"}))
			continue
		}
		if cr.Outbound == b.direct {
			pushRaceOrPlain(plain(match), terminalDirect(), directExtras)
			if byIP {
				resolvers.Clients = append(resolvers.Clients, ClientResolver{cr.Sources, TerminalDirectTag})
			}
			continue
		}
		if o.KnownOutbounds != nil && !o.KnownOutbounds[cr.Outbound] {
			continue
		}
		pushProxyRule(merge(match, nil), ProxyResolverTag)
		if byIP {
			resolvers.Clients = append(resolvers.Clients, ClientResolver{cr.Sources, ProxyResolverTag})
		}
	}
	if len(rules) > clientFrom {
		ruleOwners = append(ruleOwners, RuleOwner{From: clientFrom, To: len(rules), Kind: "client", Index: 0, Name: ""})
	}

	// 目标覆写(511 增量):域名型的覆写按站点集的 DNS 规则同一套走(挂该站点集的开关),排在站点集 DNS 规则之前
	for _, ov := range conf.TargetOverrides {
		policy, idx, ok := activePolicyByID(conf.ActivePolicies, ov.PolicyID)
		if !ok {
			continue
		}
		if _, isIP := ov.IPAddr(); isIP {
			continue
		}
		flag, _ := flipFlags.Get(policy.Name)
		pseudo := Policy{Domain: []string{ov.Target}}
		own("policy", idx, policy.Name, func() {
			pushFlipPair(policyDnsRule(pseudo, "", o.RuleLists), ProxyResolverTag, flag)
		})
	}

	for index, policy := range conf.ActivePolicies {
		index, policy := index, policy
		if !hasDomainCondition(policy, o.RuleLists) {
			continue
		}
		// 此刻走直连的站点集也写代理那一支(挂着开关):它随时可能翻到代理。
		flag, _ := flipFlags.Get(policy.Name)
		own("policy", index, policy.Name, func() {
			pushFlipPair(policyDnsRule(policy, "", o.RuleLists), ProxyResolverTag, flag)
		})
		if goesDirect(policy.Name, policy.Default) {
			resolvers.Policies[policy.Name] = "dns-direct"
		} else {
			resolvers.Policies[policy.Name] = ProxyResolverTag
		}
	}
	fallbackFrom := len(rules)

	if goesDirect(conf.Fallback.Name, conf.Fallback.Default) {
		resolvers.Fallback = "dns-direct"
	} else {
		resolvers.Fallback = ProxyResolverTag
	}
	// final 带不了条件,代理支写成显式规则排在最后,顺序:AAAA 空应答(代理 v6 降为 IPv4 时)→ FakeIP 占位 → 代理侧解析器;
	// 都挂在兜底的开关上。final 固定指直连侧。
	fallbackSwitch := func() map[string]any { return map[string]any{"rule_set": []string{FlipFallbackTag}} }
	if proxyV4Only {
		rules = append(rules, andRule([]map[string]any{fallbackSwitch(), {"query_type": []string{"AAAA"}}}, map[string]any{"action": "predefined", "rcode": "NOERROR"}))
	}
	if fakeIP {
		// v6 占位段只在「代理也管 v6」(交给节点)时给;降级和不进内核都不给——不进内核时终端拿到占位 v6 会直接往 WAN 发。
		fs := map[string]any{"type": "fakeip", "tag": fakeIPTag, "inet4_range": FakeIPRange(profile)}
		if v6mode == "node" {
			fs["inet6_range"] = FakeIPV6
		}
		servers = append(servers, fs)
		// 兜底走代理时,上面都没命中的域名 A(交给节点时连 AAAA)也发占位地址。
		rules = append(rules, andRule([]map[string]any{fallbackSwitch(), {"query_type": fakeIPTypes}}, map[string]any{"server": fakeIPTag}))
	}
	// 兜底代理支的真实解析器排在最后(其它查询类型、以及没开 FakeIP 时的 A 都走它)。
	pushRaceOrPlain(func(tail map[string]any) any { return merge(fallbackSwitch(), tail) }, ProxyResolverTag, proxyExtras)
	if len(localServers) > 0 || len(terminalLocalRules) > 0 {
		servers = append(servers, map[string]any{"type": "local", "tag": "dns-local"})
	}
	// final 带不了条件,也就没法竞速。直连侧配了备用上游时,在规则表最后补一段无条件的竞速:前面都没命中的查询走到这里,
	// 几家一起问、谁先回 NOERROR 用谁的;都没成就落到 final(主上游)。没配备用时这段整个不生成。
	if len(directExtras) > 0 {
		tags := []string{"dns-direct"}
		for i := range directExtras {
			tags = append(tags, extraTag("dns-direct", i))
		}
		round := raceSeq
		raceSeq++
		for i, t := range tags {
			rules = append(rules, map[string]any{"action": "evaluate", "server": t, "tag": fmt.Sprintf("race-%d-%d", round, i)})
		}
		for i := range tags {
			rules = append(rules, map[string]any{"match_response": fmt.Sprintf("race-%d-%d", round, i), "response_rcode": "NOERROR", "action": "respond", "race": true})
		}
	}
	if len(rules) > fallbackFrom {
		ruleOwners = append(ruleOwners, RuleOwner{From: fallbackFrom, To: len(rules), Kind: "fallback", Index: 0, Name: conf.Fallback.Name})
	}
	dns := map[string]any{
		"servers": servers,
		"rules":   rules,
		// 兜底走代理时由上面那条挂着开关的规则接走;走直连时落到这里。
		"final":           "dns-direct",
		"strategy":        strategy,
		"reverse_mapping": true,
	}
	// 出口处统一再筛一遍:把每条 DNS 规则里「只含 ip_cidr 的规则集」剔掉。
	//
	// 为什么放在最后而不是依赖各个 pushXxx 自己筛:生成 DNS 规则的地方有七八处
	// (policyDnsRule、pushFlipPair、自定义分流、直连主机、终端分流、ClientRoutes…),
	// 只要有一处漏了,sing-box 1.14 就会整份配置 FATAL:
	//   validate dns rule[N]: sub rule[0]:
	//   Legacy Address Filter Fields in DNS rules is deprecated
	// 之前就是在 pushProxyRule 里加了 dnsSafe、pushFlipPair 里没加,于是换个入口
	// 又报同一个错。在这里收口,以后新增规则生成点也不用再记得这件事。
	dns["rules"] = sanitizeDNSRules(rules)
	return DNSResult{DNS: dns, Resolvers: resolvers, RuleOwners: ruleOwners}, nil
}

// sanitizeDNSRules 把 DNS 规则里只含 ip_cidr 的 rule_set 引用剔掉。
//
// 处理的是两类形状:
//   - 顶层 rule_set(单条规则直接引用)
//   - 嵌套的 sub-rule(andRule / orRule 生成的 {"type":"logical","rules":[...]} 之类)
//
// 一个 rule_set 被剔空时删掉该键,不留空数组(sing-box 会认为那是不合法的引用)。
// 一条规则如果剔完之后既没有 rule_set 也没有其它匹配条件,它就成了"匹配一切",
// 那种规则必须整条丢掉 —— 留着会把后面的 dns-direct 兜底规则挡住。
func sanitizeDNSRules(rules []any) []any {
	out := make([]any, 0, len(rules))
	for _, r := range rules {
		m, ok := r.(map[string]any)
		if !ok {
			out = append(out, r)
			continue
		}
		nm, keep := sanitizeDNSRule(m)
		if keep {
			out = append(out, nm)
		}
	}
	return out
}

// sanitizeDNSRule 处理单条规则;keep 为 false 表示这条规则应当整条丢掉。
func sanitizeDNSRule(m map[string]any) (map[string]any, bool) {
	// 先递归处理嵌套的 sub-rule。
	//
	// 子规则被剔空时按逻辑类型处理:and 少一个条件会变"宽",mandatory 上不安全,
	// 所以 and 里只要少了子规则就整条丢弃;or 少一个条件只是少一条分支,可以保留。
	if subs, ok := m["rules"].([]any); ok {
		before := len(subs)
		kept := sanitizeDNSRules(subs)
		m["rules"] = kept
		if len(kept) != before {
			mode, _ := m["mode"].(string)
			if mode != "or" {
				return nil, false
			}
			if len(kept) == 0 {
				return nil, false
			}
		}
	}

	raw, has := m["rule_set"]
	if !has {
		return m, true
	}
	var all []string
	switch v := raw.(type) {
	case []string:
		all = v
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				all = append(all, s)
			}
		}
	default:
		return m, true
	}
	kept := make([]string, 0, len(all))
	for _, t := range all {
		if isIPRuleSetTag(t) {
			continue
		}
		kept = append(kept, t)
	}
	if len(kept) == len(all) {
		return m, true
	}
	if len(kept) == 0 {
		delete(m, "rule_set")
		// 剔空之后如果没有任何匹配条件了,这条规则会变成"匹配一切",必须丢掉
		if !hasDNSMatchCondition(m) {
			return nil, false
		}
		return m, true
	}
	m["rule_set"] = kept
	return m, true
}

// hasDNSMatchCondition 判断规则里除了 server/action 之类的结果字段外,还有没有匹配条件。
func hasDNSMatchCondition(m map[string]any) bool {
	for k := range m {
		switch k {
		case "server", "action", "rcode", "tag", "race", "match_response",
			"response_rcode", "rewrite_ttl", "type", "rules":
			continue
		default:
			return true
		}
	}
	return false
}
