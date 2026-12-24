package config

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/clientroutes"
	"github.com/timeflysoon/Open-Box/core/internal/directhosts"
	"github.com/timeflysoon/Open-Box/core/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/core/internal/emit"
	"github.com/timeflysoon/Open-Box/core/internal/groups"
	"github.com/timeflysoon/Open-Box/core/internal/ipx"
	"github.com/timeflysoon/Open-Box/core/internal/jsx"
	"github.com/timeflysoon/Open-Box/core/internal/routing"
	"github.com/timeflysoon/Open-Box/core/internal/servers"
)

// 对应基线 engine/config.mjs 的 buildConfigDetailed(逐段对照,注释里写了对应的基线段落)。
// 入参是新版 Node 发给核心的那一份:除基线的解构参数外,多了 platform、chainNodes(链式代理候选,Node 解析好的)、
// filterExpectedKey,profile 里多了 clashApiSecret。clientBindings 用于按 IPv6 绑定扩展终端分流来源(见 clientroutes.ExpandSourcesWithBindings);platform 只有 container 有行为(dns-in-lan,见 README)。

const defaultCachePath = "/opt/open-box/data/cache.db"

// toAny 把任意值走一遍 JSON,得到和 Node 收到的一样的形态(map[string]any / []any / float64 ...)。
func toAny(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

func asList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{}
}

func anyStrings(list []any) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func strsToAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// appendTo 往 m[key] 这个数组末尾追加(不存在就新建)。
func appendTo(m map[string]any, key string, items ...any) {
	var cur []any
	switch v := m[key].(type) {
	case []any:
		cur = v
	case []map[string]any:
		for _, e := range v {
			cur = append(cur, e)
		}
	}
	m[key] = append(append([]any{}, cur...), items...)
}

func localEntry(tag, format, path string) map[string]any {
	return map[string]any{"type": "local", "tag": tag, "format": format, "path": path}
}

// BuildDetailed 返回 {config, dnsRuleOwners, directHosts, failover, flipFlags, nativeBypass, warnings}
// (后三个是自研多带的,基线没有;warnings 记录装配时跳过了什么)。
func BuildDetailed(args any) (map[string]any, error) {
	get := func(k string) any { return jsx.Get(args, k) }
	rawNodes := asList(get("nodes"))
	nodes := emit.SingBoxNodes(rawNodes)
	profile := get("profile")
	userGroups := get("userGroups")
	subscriptions := asList(get("subscriptions"))

	selections := map[string]any{}
	if m, ok := get("selections").(map[string]any); ok {
		selections = m
	}
	cacheFilePath := defaultCachePath
	if v := get("cacheFilePath"); !jsx.IsUndefined(v) {
		cacheFilePath = jsx.ToString(v)
	}
	rulesetDir := DefaultRulesetDir
	if v := get("rulesetDir"); !jsx.IsUndefined(v) {
		// null 当空字符串(上游拼路径时是 rulesetDir ?? "")
		if v == nil {
			rulesetDir = ""
		} else {
			rulesetDir = jsx.ToString(v)
		}
	}
	var tlsCert any = map[string]any{"certPath": "/opt/open-box/etc/certs/server.crt", "keyPath": "/opt/open-box/etc/certs/server.key"}
	if v := get("tlsCert"); !jsx.IsUndefined(v) {
		tlsCert = v
	}
	inlineDirectHosts := get("inlineDirectHosts")
	if jsx.IsUndefined(inlineDirectHosts) {
		inlineDirectHosts = false
	}

	// ---- 订阅和节点站点直连(默认开)----
	var dh *routing.DirectHosts
	if jsx.Get(profile, "directForNodes") != false {
		h := directhosts.Collect(nodes, subscriptions)
		seen := map[string]bool{}
		cidrs := []string{}
		add := func(c string) {
			if !seen[c] {
				seen[c] = true
				cidrs = append(cidrs, c)
			}
		}
		for _, c := range h.Cidrs {
			add(c)
		}
		for _, c := range asList(get("directHostCidrs")) {
			if s, ok := c.(string); ok {
				add(s)
			}
		}
		kept := []string{}
		for _, c := range cidrs {
			if !directhosts.IsSharedCdnCidr(c) {
				kept = append(kept, c)
			}
		}
		domains := h.Domains
		if domains == nil {
			domains = []string{}
		}
		dh = &routing.DirectHosts{Domains: domains, Cidrs: kept}
	}
	var directHostSets *routing.DirectHostSets
	if dh != nil && !jsx.Truthy(inlineDirectHosts) {
		directHostSets = &routing.DirectHostSets{Domain: directhosts.NodeDirectDomainTag, IP: directhosts.NodeDirectIPTag}
	}
	var inlineHosts *routing.DirectHosts
	if directHostSets == nil && dh != nil {
		if inlineDirectHosts != "aligned" {
			inlineHosts = dh
		} else {
			inlineHosts = &routing.DirectHosts{Domains: dh.Domains, Cidrs: dh.Cidrs}
			if len(dh.Domains) == 0 {
				inlineHosts.Domains = []string{directhosts.NodeDirectPlaceholderDomain}
			}
			if len(dh.Cidrs) == 0 {
				inlineHosts.Cidrs = []string{directhosts.NodeDirectPlaceholderCidr}
			}
		}
	}

	// ---- 链式代理:核对过上游和环之后并进节点表 ----
	chain, err := resolveChainNodes(get("chainNodes"), rawNodes, userGroups)
	if err != nil {
		return nil, err
	}
	chain = emit.SingBoxNodes(chain)
	allNodes := append(append([]any{}, nodes...), chain...)
	wireguardNodes, outboundNodes := []any{}, []any{}
	for _, n := range allNodes {
		if jsx.Get(n, "type") == "wireguard" {
			wireguardNodes = append(wireguardNodes, n)
		} else {
			outboundNodes = append(outboundNodes, n)
		}
	}

	// ---- 节点组 ----
	var groupsIn any = userGroups
	if !jsx.Truthy(groupsIn) {
		groupsIn = []any{}
	}
	emitRes, err := groups.EmitUserGroups(groupsIn, allNodes, map[string]any{
		"testUrl":        jsx.Get(profile, "testUrl"),
		"expectedStatus": jsx.Get(profile, "testExpectedStatus"),
		// 客户端配置(档案里 disableBandwidth = true)不带带宽择优
		"disableBandwidth": jsx.Get(profile, "disableBandwidth"),
		// 节点评分权重(档案 nodeScoreWeights):写进开着带宽择优的 urltest / loadbalance
		"nodeScoreWeights": jsx.Get(profile, "nodeScoreWeights"),
	})
	if err != nil {
		return nil, err
	}
	b := routing.NewBuiltin(emitRes.Builtin.Direct, emitRes.Builtin.Block, emitRes.Builtin.DirectEnabled, emitRes.Builtin.BlockEnabled)
	userGroupOutbounds := asList(toAny(emitRes.Outbounds))

	// ---- 站点集 selector ----
	if err := routing.ValidatePolicyIPCIDR(jsx.Get(profile, "routing")); err != nil {
		return nil, err
	}
	routingConf := routing.NormalizeRouting(jsx.Get(profile, "routing"))
	groupTags := emitRes.PublicTags
	policyMemberTags := routing.PolicyOutboundOptions(groupTags, b)
	asSelector := func(tag, preferred string) map[string]any {
		return map[string]any{
			"type": "selector", "tag": tag, "outbounds": strsToAny(policyMemberTags),
			"default": routing.EffectiveOutbound(preferred, policyMemberTags, b),
		}
	}
	outbounds := append([]any{}, userGroupOutbounds...)
	for _, p := range routingConf.ActivePolicies {
		outbounds = append(outbounds, asSelector(p.Name, p.Default))
	}
	outbounds = append(outbounds, asSelector(routingConf.Fallback.Name, routingConf.Fallback.Default))

	// ---- 节点出站 / endpoint ----
	nodeDns := PlanNodeDNS(subscriptions)
	for _, n := range outboundNodes {
		o, err := emit.EmitOutbound(n)
		if err != nil {
			return nil, err
		}
		resolver := nodeDns.Lookup(jsx.Get(n, "subscriptionId"))
		if resolver == "" && !jsx.Truthy(jsx.Get(n, "chain")) {
			// 订阅没配节点 DNS:与 511 一样显式指到 dns-direct(而不是留给内核的 default_domain_resolver)。
			// 链式代理不是订阅:511 实测链式节点不带 domain_resolver(既没有默认 dns-direct,也不吃链路的 dns 字段)。
			resolver = "dns-direct"
		}
		outbounds = append(outbounds, WithNodeResolverFor(o, resolver, jsx.Truthy(jsx.Get(profile, "ipv6"))))
	}
	endpoints := []any{}
	for _, n := range wireguardNodes {
		e, err := emit.EmitEndpoint(n)
		if err != nil {
			return nil, err
		}
		endpoints = append(endpoints, e)
	}

	dnsMode := routing.DNSMode(profile)
	if dnsMode == "dnsmasq" {
		outbounds = append(outbounds, map[string]any{"type": "direct", "tag": DNSMasqOutboundTag, "bind_interface": "lo"})
	}
	if dup, found := FindDuplicateTag(append(append([]any{}, outbounds...), endpoints...)); found {
		return nil, fmt.Errorf("出站名称重复:「%s」——节点组、站点集、节点、内置直连/拒绝之间不能同名,请改名后再启动", dup)
	}

	// ---- 终端分流 / 出口类别 ----
	// clientBindings: Node 在 IPv6 开启且模式非 bypass 时传入,用于把 IPv4 终端来源扩展出绑定的 IPv6
	clientRoutes := clientroutes.NormalizeClientRoutes(jsx.Get(profile, "clientRoutes"), map[string]any{
		"directTag":      b.Direct(),
		"ipv6Bindings":   jsx.Get(args, "clientBindings"),
		"clientBindings": jsx.Get(args, "clientBindings"),
	})
	// 自定义 DNS:终端分流自己配的,或直选的链式代理配的(规则自己的优先);每条给一台专用 DNS 服务器
	clientRoutes, clientDNSServers := PlanClientDNS(clientRoutes, profile)
	knownOutbounds := map[string]bool{}
	for _, o := range append(append([]any{}, outbounds...), endpoints...) {
		if t, ok := jsx.Get(o, "tag").(string); ok {
			knownOutbounds[t] = true
		}
	}
	// 前置自定义分流里「引用了规则集、出口又不在已知出站表里」的行(节点组被删 / 停用):连接侧本来就跳过
	// 这种行,但 DNS 侧原先会照写引用 `geosite-xxx` 的解析规则,而这份规则集在路由里没声明,sing-box 1.14
	// 起会拒绝整份配置(内核起不来)。这里只算出「哪几行要跳」交给 DNS,行本身不删,下标仍与档案一致。
	skipRuleSetRows := routing.DanglingRuleSetRows(routingConf.Custom.Rules, knownOutbounds, b)
	classes := routing.PolicyClasses(jsx.Get(profile, "routing"), policyMemberTags, b, selections)
	isProxyOutbound := func(tag string) bool {
		if tag == b.Direct() || tag == b.Block() {
			return false
		}
		if c, has := classes[tag]; has {
			return c == "proxy"
		}
		return true
	}
	var rejectV6For, rejectQuicFor func(string) bool
	if routing.IPv6ProxyMode(profile) == "ipv4" {
		rejectV6For = isProxyOutbound
	}
	if jsx.Get(profile, "rejectQuic") == true {
		rejectQuicFor = isProxyOutbound
	}
	filtering, err := dnsfilter.Build(profile, get("dnsFilter"), get("filterExpectedKey"))
	if err != nil {
		return nil, err
	}

	tun := jsx.Get(profile, "tun")
	autoRedirect := jsx.Truthy(tun) && jsx.Truthy(jsx.Get(tun, "autoRedirect")) && dnsMode != "off"
	directBypass := jsx.Get(profile, "directBypass") != false
	splitDNS := jsx.Truthy(jsx.Get(profile, "dns")) && jsx.Truthy(jsx.Get(jsx.Get(profile, "dns"), "split"))
	admitDirect := clientroutes.AdmitDNSDirect(jsx.Get(profile, "clientRoutes"), map[string]any{"dnsMode": dnsMode, "autoRedirect": autoRedirect, "splitDns": splitDNS})
	admitTag := ""
	if admitDirect {
		admitTag = DNSDirectInboundTag
	}

	// ---- DNS ----
	dnsOpts := routing.DNSOptions{
		SystemDNS: asList(get("systemDns")), GroupTags: groupTags, Builtin: b, Selections: selections,
		DirectHostSets: directHostSets, RuleLists: routing.ParseRuleLists(get("ruleLists")), ClientRoutes: clientRoutes,
		KnownOutbounds: knownOutbounds, FilterRules: filtering.Rules, SkipRuleSetRows: skipRuleSetRows,
		GhfastDirect:     jsx.Truthy(get("ghfastDirect")),
		ClientDNSServers: clientDNSServers,
		Terminal:         routing.TerminalDNS{AutoRedirect: autoRedirect, DirectBypassOff: !directBypass, AdmitDirect: admitTag},
	}
	if inlineHosts != nil {
		dnsOpts.DirectDomains = inlineHosts.Domains
	}
	dnsRes, err := routing.BuildDNS(profile, dnsOpts)
	if err != nil {
		return nil, err
	}
	dns := toAny(dnsRes.DNS).(map[string]any)
	if len(nodeDns.Servers) > 0 {
		for _, s := range nodeDns.Servers {
			appendTo(dns, "servers", s)
		}
	}

	// ---- 路由 ----
	v6InTun := routing.IPv6InTun(profile)
	tunCidrs := []string{TunV4Net}
	if v6InTun {
		tunCidrs = []string{TunV4Net, TunV6Net}
	}
	dnsmasqTag := ""
	if dnsMode == "dnsmasq" {
		dnsmasqTag = DNSMasqOutboundTag
	}
	geoCacheDir := ""
	// 生产布局是 <DataDir>/rulesets(随包 geo 集缓存在同级 geo-cache);测试/旧布局不拆。
	if strings.HasSuffix(rulesetDir, "/rulesets") {
		geoCacheDir = rulesetDir[:strings.LastIndex(rulesetDir, "/")] + "/geo-cache"
	}
	localSubnets := asList(get("localSubnets"))
	localSubnetList := anyStrings(localSubnets)
	var subProxyRoutes []routing.SubscriptionProxyRoute
	for _, pr := range directhosts.CollectProxyRoutes(subscriptions) {
		subProxyRoutes = append(subProxyRoutes, routing.SubscriptionProxyRoute{Outbound: pr.Outbound, Domains: pr.Domains, Cidrs: pr.Cidrs})
	}
	routeRaw, _ := routing.BuildRoute(jsx.Get(profile, "routing"), rulesetDir, routing.RouteOptions{
		GeoCacheDir: geoCacheDir,
		DNSMode:     dnsMode, DirectTag: b.Direct(), BlockTag: b.Block(), DirectHostSets: directHostSets, DirectHosts: inlineHosts,
		SubscriptionProxyRoutes: subProxyRoutes,
		RejectV6For:             rejectV6For, RejectQuicFor: rejectQuicFor, TunCidrs: tunCidrs, DnsmasqTag: dnsmasqTag,
		ClientRoutes: clientRoutes, KnownOutbounds: knownOutbounds, RuleLists: routing.ParseRuleLists(get("ruleLists")),
		PreMatchBypass: autoRedirect && directBypass, DNSDirectInbound: admitTag,
		GhfastDirect: jsx.Truthy(get("ghfastDirect")),
		LocalSubnets: localSubnetList,
	})
	route := toAny(routeRaw).(map[string]any)
	if len(filtering.Sets) > 0 {
		appendTo(route, "rule_set", filtering.Sets...)
	}
	if directHostSets != nil {
		for _, s := range directhosts.NodeDirectRuleSets(rulesetDir) {
			appendTo(route, "rule_set", s)
		}
	}
	flipDir := FlipDirFor(rulesetDir)
	if v := get("flipDir"); jsx.Truthy(v) {
		flipDir = jsx.ToString(v)
	}
	normRouting := routing.NormalizeRouting(jsx.Get(profile, "routing"))
	seenFlag := map[string]bool{}
	routing.FlipFlagMap(normRouting).Each(func(_, tag string) {
		if !seenFlag[tag] {
			seenFlag[tag] = true
			appendTo(route, "rule_set", localEntry(tag, "source", flipDir+"/"+tag+".json"))
		}
	})

	// ---- tun 入站 ----
	tunAddress := []any{TunV4}
	if v6InTun {
		tunAddress = []any{TunV4, TunV6}
	}
	holes := []any{TunV4Net, TunV6Net}
	if autoRedirect && dnsMode == "hijack" {
		holes = append(append([]any{}, localSubnets...), TunV4Net, TunV6Net)
	}
	fakeIP := routing.DNSFakeIPEnabled(profile)
	if fakeIP {
		// v4 池改过网段(面板「FakeIP 网段」)时可能落在 192.168/16 这类被排除的私网里,挖出来才进得了 TUN;
		// 缺省池 198.19.0.0/16 本来就不在排除表里,挖洞是空操作,老档案的输出不变。
		holes = append(holes, routing.FakeIPRange(profile))
	}
	if fakeIP && routing.IPv6ProxyMode(profile) == "node" {
		holes = append(holes, routing.FakeIPV6)
	}
	excludeBase := strsToAny(TunExcludeV4)
	if v6InTun {
		excludeBase = append(excludeBase, strsToAny(TunExcludeV6)...)
	}
	protectedSubnets := append(append([]any{}, localSubnets...), TunV4Net, TunV6Net, "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10")
	if routing.CustomPolicyActive(routingConf.Custom) {
		for _, rule := range routingConf.Custom.Rules {
			if rule.Type != "ipCidr" {
				continue
			}
			if _, ok := ipx.ParseCidr(rule.Value); !ok {
				continue
			}
			target := routing.CustomOutboundTag(rule, b)
			if target == b.Direct() || target == b.Block() || !knownOutbounds[target] {
				continue
			}
			overlaps := false
			for _, base := range excludeBase {
				if ipx.CidrsOverlap(base, rule.Value) {
					overlaps = true
					break
				}
			}
			if !overlaps {
				continue
			}
			for _, h := range ipx.SubtractCidrs([]any{rule.Value}, protectedSubnets) {
				holes = append(holes, h)
			}
		}
	}
	for _, h := range routing.PrivatePolicyPunchCIDRs(jsx.Get(profile, "routing"), localSubnetList) {
		holes = append(holes, h)
	}
	routeExclude := ipx.SubtractCidrs(excludeBase, holes)
	if autoRedirect {
		routeExclude = ipx.SubtractCidrs(strsToAny(routeExclude), strsToAny(EndOfAddressSpace))
	}
	tunInbound := map[string]any{
		"type": "tun", "interface_name": TunInterfaceName, "tag": "tun-in", "address": tunAddress,
		"auto_route": true, "strict_route": routing.IPv6ProxyMode(profile) != "bypass", "stack": TunStack(profile),
		"route_exclude_address": strsToAny(routeExclude), "udp_timeout": TunUDPTimeout,
	}
	if mtu := TunMTU(profile); mtu != 0 {
		tunInbound["mtu"] = mtu
	}
	if autoRedirect {
		tunInbound["auto_redirect"] = true
		// 与上游 v0.1.511 的 tun 入站一致:显式写 auto_redirect_output_mark。
		// 33554468 = 0x02000024,是 sing-box auto_redirect 的固定输出标记(默认值),不从本机其他
		// mark 推导;内核据此自己建 `8997: from all fwmark 0x2000024 lookup main` 与
		// `9000 … goto 9002`,让「内核自己发出、经 redirect 的包」不再被重定向。tun 的输入标记是
		// 0x2023 / 0x2024,两者不同,互不冲突。
		tunInbound["auto_redirect_output_mark"] = float64(TunOutputMark)
	} else {
		// 511 口径:纯 tun(含 auto_redirect 起不来降级 / DNS「禁用」)不写 tun 的输出标记,
		// 改在 route.default_mark 写同一个值,给内核自身出站连接打标,免得回环进 tun。
		route["default_mark"] = float64(TunOutputMark)
	}
	if bypassMacs := clientroutes.BypassSources(jsx.Get(profile, "clientRoutes")).Macs; autoRedirect && len(bypassMacs) > 0 {
		tunInbound["exclude_mac_address"] = strsToAny(bypassMacs)
	}
	admit := clientroutes.AdmitSources(jsx.Get(profile, "clientRoutes"))
	if autoRedirect && len(admit.Macs) > 0 && len(admit.IPs) == 0 {
		tunInbound["include_mac_address"] = strsToAny(admit.Macs)
	}
	if autoRedirect && dnsMode != "off" {
		tunInbound["dns_mode"] = "hijack"
		if v6InTun {
			tunInbound["dns_address"] = []any{TunV4Peer, TunV6Peer}
		} else {
			tunInbound["dns_address"] = []any{TunV4Peer}
		}
	} else {
		tunInbound["dns_mode"] = "disabled"
	}

	// ---- 入口原生旁路 ----
	// 计划是纯函数(上游 engine/routing-model.mjs 的 nativeBypassPlan):说「哪些站点集想放行、前面哪些规则会抢地址」。
	// 有没有入参都要算一份——入参 nativeBypass 是后端做完集合解码与重叠核对之后的结论,计划本身要回给后端去做这件事
	// (上游 Node 端 system/native-bypass.mjs 就是拿这份计划去解码 .srs 的;不交出去,后端只能自己再算一遍)。
	bypassPlan := routing.NativeBypassPlan(jsx.Get(profile, "routing"), map[string]any{
		"members":    strsToAny(policyMemberTags),
		"builtin":    map[string]any{"direct": b.Direct(), "block": b.Block(), "directEnabled": emitRes.Builtin.DirectEnabled, "blockEnabled": emitRes.Builtin.BlockEnabled},
		"selections": selections, "clientRoutes": toAny(clientRoutes), "fakeIp": fakeIP, "dnsMode": dnsMode, "enabled": directBypass,
	})
	var bypassEnabled bool
	var bypassSets []string
	var bypassReason string
	var trimmed map[string]bool
	if nb := get("nativeBypass"); jsx.Truthy(nb) && isObjectLike(nb) {
		bypassEnabled = jsx.Truthy(jsx.Get(nb, "enabled"))
		for _, s := range asList(jsx.Get(nb, "sets")) {
			if str, ok := s.(string); ok {
				bypassSets = append(bypassSets, str)
			}
		}
		trimmed = map[string]bool{}
		if tm, ok := jsx.Get(nb, "trimmed").(map[string]any); ok {
			for k, v := range tm {
				trimmed[k] = jsx.Truthy(v)
			}
		}
	} else {
		bypassEnabled, bypassSets, bypassReason = bypassPlan.Enabled, bypassPlan.Sets, bypassPlan.Reason
	}
	// nativeBypass:这份配置实际用上的入口原生旁路(自研多带的键,基线没有),给后端的 terminal-test firstLayer 用。
	// auto_redirect 开着时旁路走热切换集合,名单是每个 geoip- 候选;没开时是计划(或入参 nativeBypass)给出的集合,
	// 开关与名单都有才算生效,与下面写进 tun 入站的条件一致。reason 只有计划给了才有,入参覆盖时为空串。
	nativeBypass := map[string]any{"enabled": false, "sets": []any{}, "reason": bypassReason}
	if autoRedirect {
		cands := routing.FlipBypassCandidates(normRouting)
		nativeBypass["enabled"], nativeBypass["sets"] = len(cands) > 0, strsToAny(cands)
	} else if bypassEnabled && len(bypassSets) > 0 {
		nativeBypass["enabled"], nativeBypass["sets"] = true, strsToAny(bypassSets)
	}
	if autoRedirect {
		candidates := routing.FlipBypassCandidates(normRouting)
		if len(candidates) > 0 {
			sets := []any{}
			for _, t := range candidates {
				sets = append(sets, routing.FlipBypassTag(t))
				appendTo(route, "rule_set", localEntry(routing.FlipBypassTag(t), "binary", flipDir+"/"+routing.FlipBypassTag(t)+".srs"))
			}
			tunInbound["route_exclude_address_set"] = sets
		}
		need := append([]string{}, routing.FlipNeedFixed...)
		for _, t := range candidates {
			need = append(need, routing.FlipNeedTag(t))
		}
		tunInbound["route_address_set"] = strsToAny(need)
		for _, t := range need {
			appendTo(route, "rule_set", localEntry(t, "binary", flipDir+"/"+t+".srs"))
		}
	} else if bypassEnabled && len(bypassSets) > 0 {
		trimmedTags, whole := []string{}, []string{}
		for _, t := range bypassSets {
			if trimmed[t] {
				trimmedTags = append(trimmedTags, t)
			} else {
				whole = append(whole, t)
			}
		}
		sets := strsToAny(whole)
		for _, t := range trimmedTags {
			sets = append(sets, routing.FlipBypassTag(t))
		}
		tunInbound["route_exclude_address_set"] = sets
		for _, t := range trimmedTags {
			appendTo(route, "rule_set", localEntry(routing.FlipBypassTag(t), "binary", flipDir+"/"+routing.FlipBypassTag(t)+".srs"))
		}
	}

	// ---- 入站 ----
	inbounds := []any{tunInbound, map[string]any{"type": "mixed", "tag": PanelInboundTag, "listen": "127.0.0.1", "listen_port": PanelInboundPort}}
	listen := "0.0.0.0"
	if jsx.Truthy(jsx.Get(profile, "ipv6")) {
		listen = "::"
	}
	inbounds = append(inbounds, map[string]any{"type": "direct", "tag": "dns-in", "listen": listen, "listen_port": DNSInboundPort})
	// 53 端口的 LAN 入站:容器部署一直开;systemd 部署由档案 dns.listen53 === true 打开(上游 v0.1.485,
	// DNS 页「监听 53 端口」)。openwrt 的 53 归 dnsmasq,不开。
	lanDNS53 := jsx.Get(args, "platform") == "container" ||
		(jsx.Get(args, "platform") == "systemd" && jsx.Get(jsx.Get(profile, "dns"), "listen53") == true)
	if lanDNS53 {
		// 额外监听 0.0.0.0:53 的 dns-in-lan,和 dns-in 一样当 DNS 劫持(容器部分对官方 v0.1.353 差分核对)
		inbounds = append(inbounds, map[string]any{"type": "direct", "tag": DNSLanInboundTag, "listen": "0.0.0.0", "listen_port": DNSLanInboundPort})
	}
	if admitDirect {
		inbounds = append(inbounds, map[string]any{"type": "direct", "tag": DNSDirectInboundTag, "listen": listen, "listen_port": DNSDirectInboundPort})
	}
	shareInbounds := asList(toAny(servers.BuildServerInbounds(jsx.Get(profile, "servers"), tlsCert)))
	inbounds = append(inbounds, shareInbounds...)
	shareTags := []any{}
	for _, i := range shareInbounds {
		shareTags = append(shareTags, jsx.Get(i, "tag"))
	}
	// ---- 节点端口:一个节点一个本地入站,配一条 inbound 路由规则直连该节点 ----
	// 与共享网络入口不同,这里不看分流:端口进来的流量必须原样走目标节点。
	nodeExists := func(tag string) bool {
		for _, n := range allNodes {
			if jsx.Get(n, "tag") == tag {
				return true
			}
		}
		return false
	}
	// 本机已占用的端口:固定端口 + 共享网络入口。节点端口撞上任何一个都要跳过并记警告,
	// 否则 sing-box 会因端口被占用整个起不来。只影响节点端口自己,不改其它入站。
	takenPorts := map[int]string{
		PanelInboundPort:     "面板入站",
		DNSInboundPort:       "DNS 入站",
		DNSDirectInboundPort: "白名单终端 DNS",
	}
	if lanDNS53 {
		takenPorts[DNSLanInboundPort] = "53 端口 DNS 入站"
	}
	for _, i := range shareInbounds {
		m, ok := i.(map[string]any)
		if !ok {
			continue
		}
		if p, has := m["listen_port"]; has {
			if n, isNum := toIntStrict(p); isNum {
				takenPorts[n] = "共享网络入口"
			}
		}
	}
	nodeInbounds, nodePortRules, nodePortWarnings := buildNodePortInbounds(profile, nodeExists, takenPorts)
	inbounds = append(inbounds, nodeInbounds...)
	// 节点端口的入站 tag 一并加进 shareTags:终端规则(按来源 IP 分流)不能先命中它们,
	// 否则语义就和 mihomo 的 proxy: 不一致了。
	for _, i := range nodeInbounds {
		shareTags = append(shareTags, jsx.Get(i, "tag"))
	}
	route["rules"] = clientroutes.GuardTerminalRules(route["rules"], shareTags)
	// 节点端口规则必须排在全局 sniff 之后。
	// TUN + FakeIP 下,客户端经节点端口发来的目标地址可能是假 IP;嗅探把域名还原出来,
	// 后面的 route 规则才能把这条连接送到正确节点。放在 sniff 之前会让内核拿到假 IP 直接出站。
	if len(nodePortRules) > 0 {
		route["rules"] = insertAfterSniff(asList(route["rules"]), nodePortRules)
	}
	if lanDNS53 {
		route["rules"] = append([]any{map[string]any{"action": "hijack-dns", "inbound": []any{DNSLanInboundTag}}}, asList(route["rules"])...)
	}
	if jsx.Truthy(dns["rules"]) {
		dns["rules"] = clientroutes.GuardTerminalRules(dns["rules"], shareTags)
	}

	// ---- 装配 ----
	clash := map[string]any{"external_controller": "127.0.0.1:9095"}
	if secret := jsx.Get(profile, "clashApiSecret"); !jsx.IsUndefined(secret) {
		clash["secret"] = secret
	}
	cachePath := cacheFilePath
	if fakeIP {
		cachePath = routing.FakeIPCachePath(cacheFilePath, profile)
	}
	if fakeIP {
		for _, o := range outbounds {
			m, ok := o.(map[string]any)
			if !ok || m["type"] != "selector" {
				continue
			}
			tag, _ := m["tag"].(string)
			selected, has := selections[tag]
			if !has {
				continue
			}
			for _, member := range asList(m["outbounds"]) {
				if member == selected {
					m["default"] = selected
					break
				}
			}
		}
	}
	config := map[string]any{
		"log": map[string]any{"level": "warn"}, "dns": dns, "inbounds": inbounds, "outbounds": outbounds, "route": route,
		"experimental": map[string]any{"clash_api": clash, "cache_file": map[string]any{"enabled": true, "path": cachePath, "store_fakeip": fakeIP}},
	}
	if len(endpoints) > 0 {
		config["endpoints"] = endpoints
	}
	owners := toAny(dnsRes.RuleOwners)
	if owners == nil {
		owners = []any{}
	}
	var directHostsOut any
	if dh != nil {
		directHostsOut = map[string]any{"domains": strsToAny(dh.Domains), "cidrs": strsToAny(dh.Cidrs)}
	}
	failover := toAny(emitRes.Failover)
	if failover == nil {
		failover = []any{}
	}
	// flipFlags:此刻每个热切换开关(obflip-<id> / obflip-fallback)该是开还是关(ON = 不是直连)。和配置同一次算出,
	// 后端据此写开关文件的初始内容,不用再起一次子进程、也不会和配置算出两种结果。基线没有这个键(开关状态由 Node 端算),
	// 所以金标准比对时要先去掉它;没有站点集时是空对象、不是 null。
	flipFlags := map[string]any{}
	for tag, on := range routing.FlipFlagStates(normRouting, classes) {
		flipFlags[tag] = on
	}
	// flipNames / flipBypassCandidates:热切换元数据(上游 sing-box config.meta.json 的 flip 段)要的两份输入:
	// 策略名 → 开关 tag、入口旁路的 geoip-* 候选列表(去重保序)。自研多带的键,金标准比对时去掉。
	flipNames := map[string]any{}
	routing.FlipFlagMap(normRouting).Each(func(name, tag string) {
		flipNames[name] = tag
	})
	flipBypassCandidates := strsToAny(routing.FlipBypassCandidates(normRouting))
	// fakeIpPools 是此刻真正会发出去的占位池,与上游 system/deploy.mjs 的 writeEntry 同一口径
	// (fakeIpCidrs):没开 FakeIP 时为空;v6 只在 IPv6 分层是 node 时才有——那时内核才连 AAAA
	// 一起发占位地址(routing.dns.go 的 fakeIPTypes)。v4 可被档案 dns.fakeIpRange 改,所以由这里
	// 给出实际值,后端不用再猜。自研多带的键,基线没有;金标准比对时去掉它。
	fakeIPPools := []any{}
	if routing.DNSFakeIPEnabled(profile) {
		fakeIPPools = append(fakeIPPools, routing.FakeIPRange(profile))
		if routing.IPv6ProxyMode(profile) == "node" {
			fakeIPPools = append(fakeIPPools, routing.FakeIPV6)
		}
	}
	out := map[string]any{"config": config, "dnsRuleOwners": owners, "directHosts": directHostsOut, "failover": failover, "flipFlags": flipFlags, "flipNames": flipNames, "flipBypassCandidates": flipBypassCandidates, "nativeBypass": nativeBypass,
		// nativeBypassPlan 是上面那份计划本身(交集还没核对),后端据此解码集合、扣掉 FakeIP 池与前面规则重叠的段,
		// 决定每个 obflip-byp-<geoip> 动态集该写「整份」「裁剪过的」还是「占位」(上游 system/native-bypass.mjs)。
		// 自研多带的键,基线没有;金标准比对时去掉它。
		"nativeBypassPlan": toAny(bypassPlan),
		"fakeIpPools":      fakeIPPools,
		// builtin 是内置直连 / 拒绝的当前 tag(用户可改名)。入口 nft 要按它把终端分流规整成
		// 「走直连 / 走拒绝 / 走节点」三类,不给出就得从 outbounds 的 type 反推。自研多带的键,
		// 基线没有;金标准比对时去掉它。
		"builtin": map[string]any{"direct": b.Direct(), "block": b.Block()},
	}
	// warnings:装配时「跳过了什么」的说明(目前只有节点端口会产出)。
	// 没有警告时【不出现这个键】——金标准比对按基线逐字节校验,多一个空键也算不一致。
	if len(nodePortWarnings) > 0 {
		out["warnings"] = strsToAny(nodePortWarnings)
	}
	return out, nil
}

func isObjectLike(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// insertAfterSniff 把 rules 插到全局 sniff 动作之后。
// 找不到 sniff 动作时退化成「放最前面」——这时至少不会把节点端口规则弄丢。
func insertAfterSniff(existing []any, rules []any) []any {
	if len(rules) == 0 {
		return existing
	}
	idx := -1
	for i, r := range existing {
		if m, ok := r.(map[string]any); ok && m["action"] == "sniff" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return append(append([]any{}, rules...), existing...)
	}
	out := make([]any, 0, len(existing)+len(rules))
	out = append(out, existing[:idx+1]...)
	out = append(out, rules...)
	out = append(out, existing[idx+1:]...)
	return out
}
