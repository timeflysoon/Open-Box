package mihomo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeport"
)

// 装配整份 mihomo.yaml(双内核 3e-5;对应上游 v0.1.462 Node 的 di 本体)。
//
// 这一步把 3e-1 ~ 3e-4 的产物拼起来:组与代理(core)、规则(core)、DNS 段(3e-2)、
// 入口旁路的「直连 IP 段」与 nft(3e-4),再按上游字面量的键序写成一份配置。
// 上游是闭源服务端在跑,看不到它把这份对象落成 YAML 的细节;**键序按 di 里的字面量顺序**,
// 条件键(`...cond?{k:v}:{}`)按同样的条件展开。
//
// 与上游的两处有意省略:
//   - `resolveDirectHosts`(装配时现查节点域名)默认关:需要联网的解析器由调用方注入 directHostLookup 才有;
//     没注入时按上游「没给 resolver」的样子算(不产生 nodeDirectResolution)。
//   - 已部署配置的复用由调用方判断后传 DeployedBypass(in 里),这里不自己比指纹。

// Mihomo 配置里的固定项(上游 di / 常量)。
const (
	mihomoMixedPort = 7891
	// 511 的 mihomo 纯 TUN 配置固定写 routing-mark=33554468(0x02000024),与 sing-box 的
	// route.default_mark 同一个值;它让 mihomo 自身 DNS / DIRECT 出站绕过 TUN,避免 loopback。
	mihomoRoutingMark = 0x02000024
	// mihomoAutoRedirectOutputMark 是 511 在 auto-redirect 下写的 auto-redirect-output-mark
	// (0x02000024,与 sing-box 的 auto_redirect_output_mark 同一个值)。
	mihomoAutoRedirectOutputMark = 0x02000024
	mihomoAdmitDNSPort           = 7855 // Ia
	mihomoHealthHost             = "openbox-health.invalid"
	mihomoTrafficHealthHost      = "openbox-traffic-health.invalid"
	mihomoHealthAddr             = "192.0.2.1"
	mihomoTrafficHealthAddr      = "127.0.0.1"
	// Mihomo 自己的两个假 IP 池(与 sing-box 的 198.19.0.0/16 不同,别混)。
	mihomoPoolV4      = "198.18.0.0/16"
	mihomoPoolV6      = "2001:2:0:8000::/49"
	mihomoRejectV4    = "198.19.0.0/16"
	mihomoRejectV6    = "2001:2::/49"
	mihomoEntryDirect = "ob-entry-direct"
	// 共享网络入口的名字前缀与终端自定义 DNS 的 tag 前缀(上游 vu / Df)。
	shareNamePrefix  = "share-"
	routeDNSPrefix   = "dns-terminal-custom-"
	defaultBootstrap = "1.1.1.1"
)

// NoNftEntryReason 是纯 TUN(没有 nft 重定向)时入口模式固定的原因文案(上游 In)。
const NoNftEntryReason = "没有 nft 重定向(纯 tun),入口名单不能在线换,只用黑名单"

// DirectBypassOffReason 是「直连不进内核」关掉时的原因文案(上游 engine/core 同一条)。
const DirectBypassOffReason = "后端设置里关掉了「直连不进内核」:所有流量都进内核,入口不放行"

// MihomoEntryNftReason 是 mihomo 白名单入口改用入口 nft 排除集合时的固定原因文案(上游 526)。
const MihomoEntryNftReason = "Mihomo 使用入口 nft 排除集合按来源放行直连地址"

// defaultTunDNS 是 TUN 的 DNS 地址(上游 Qa)。
var defaultTunDNS = TunDNS{V4: "198.18.0.2", V6: "fdfe:dcba:9876::2"}

// DeployedBypass 是「上一份配置里的入口旁路可以整块复用」时的快照(上游 r.deployedBypass)。
type DeployedBypass struct {
	Provider *Provider
	Entry    string
}

// BuildInput 是装配一份 Mihomo 配置要用到的全部数据(字段名对齐上游 di 的解构参数)。
type BuildInput struct {
	Platform       string           // openwrt / container / linux …
	DataDir        string           // 数据目录(Mihomo 的 -d 是 <DataDir>/mihomo)
	Profile        map[string]any   // 档案
	Nodes          []map[string]any // 节点
	Groups         []map[string]any // 用户分组
	Subscriptions  []map[string]any // 订阅(取节点 DNS 与直连主机)
	RuleLists      map[string]any   // 用户规则集链接(tag → {url, domain, ip})
	Selections     map[string]any   // 面板里选中的节点
	SystemDNS      []any            // 系统 DNS(core 的 mihomoDnsUpstreams 用)
	Secret         string           // external-controller 的密钥
	ChainNodes     []any            // 链式节点(上游 et(profile))
	ClientBindings any              // 上游 r.clientBindings(现在 core 不产出 ipv6Only 行,留位)
	LanIfaces      []string         // 局域网口(入口 nft 用;调用方读好传进来)
	LocalSubnets   []string         // 本机局域网网段(526:策略 ipCidr 挖 GEOIP,lan 时保护它们)

	// 已部署配置里的 rule-providers(tag → 条目):能复用就不再转换规则集。
	DeployedProviders     map[string]Provider
	AllowNewRuleProviders bool
	// DeployedBypass 不为空 = 入口旁路整块复用(含 nft 与直连 IP 段)。
	DeployedBypass *DeployedBypass
	// BaseCacheKey 是上游的 baseCacheKey(非空时组与规则的缓存键以它打底)。
	BaseCacheKey string
	// UnlockTokens 是解锁账本里每个节点 tag 已解锁的平台列表(tag → [platform id])。
	// 带 unlockFilter 的目标分流据此生成 __uf: 派生组;nil 时按 0 个匹配处理(严格 __uf:block)。
	UnlockTokens map[string][]string
}

// BuildDeps 是装配要的外部能力。
type BuildDeps struct {
	FS         FS
	Compiler   *Compiler
	Converter  *Converter        // 规则集转 provider(3e-3)
	Deployed   *DeployedReader   // 读回已部署 provider 里的网段(3e-4d)
	EntryCache *EntryDirectCache // 可 nil

	// Bypass 是入口旁路要的入参(规则集形状 / 用户规则集 / .srs 路径)。
	Bypass EntryBypassDeps
	// RulesDir 是 provider 落盘目录(<DataDir>/mihomo/rules)。
	RulesDir string
	// MihomoDir 是 Mihomo 的 -d 目录(<DataDir>/mihomo)。
	MihomoDir string

	// ReadFile 读证书(共享网络入口的 TLS);nil 表示没有 TLS 入口,遇到 TLS 入口就报错。
	ReadFile func(path string) (string, error)
	TLSCert  string
	TLSKey   string

	// LookupHost 是「装配时现查节点域名」用的解析器(上游 r.directHostLookup);nil = 不查。
	LookupHost         func(ctx context.Context, hosts []string, servers []any) ([]string, error)
	ResolveDirectHosts bool
}

// BuildResult 是装配的产物。Config 直接写成 mihomo.yaml;Entry 写成 mihomo-entry-bypass.nft。
type BuildResult struct {
	Config               *OrderedMap
	Entry                string
	Failover             json.RawMessage
	Monitoring           json.RawMessage
	NodeDirectResolution any
	Providers            map[string]Provider
	// FirstLayer 是这次部署时第一层的判定,写进 config.meta.json 的 firstLayer(规则路由原样回传)。
	FirstLayer map[string]any
	// Selections 是装配后各组此刻的第一选择({组名: 节点名}),切换成功后存成选中项快照。
	Selections map[string]string
	// Warnings 是装配时「跳过了什么」的说明(不让内核起不来,但也不能让用户以为全部生效)。
	Warnings []string
	// Fingerprint 是这次装配输入对应的 mihomo.inputs 64 位输入指纹(对齐 511 kernel.MihomoInputsFingerprint)。
	Fingerprint string
	// UnlockDerived / PolicyUnlockBindings / UnlockEffectiveHash 写进 config.meta.json 的解锁元数据。
	UnlockDerived        map[string]any
	PolicyUnlockBindings map[string]any
	UnlockEffectiveHash  string
	// Nodes / Subscriptions 是这次装配用到的节点与订阅:校验失败时 DescribeConfigError 用它们把
	// 内核的编号报错说成「节点「X」，订阅「Y」，原名「Z」」(与 singbox.Built 的同名字段同义)。
	Nodes         []map[string]any `json:"-"`
	Subscriptions []map[string]any `json:"-"`
}

// shapeWithPreloaded 把本轮转换规则集时已经还原出的形状放在入口旁路形状查询的最前面,
// 命中的 tag 不再走下一次 `sing-box rule-set decompile`。
func shapeWithPreloaded(base ShapeFunc, preloaded map[string]RuleShape) ShapeFunc {
	if len(preloaded) == 0 {
		return base
	}
	return func(ctx context.Context, tag string) (RuleShape, error) {
		if sh, ok := preloaded[tag]; ok {
			return sh.Clone(), nil
		}
		if base == nil {
			return RuleShape{}, errors.New("没有取规则集形状的方法")
		}
		return base(ctx, tag)
	}
}

// BuildConfig 对应上游 di:装配整份配置。
func BuildConfig(ctx context.Context, in BuildInput, d BuildDeps) (*BuildResult, error) {
	platform := in.Platform
	if platform == "" {
		platform = "linux"
	}
	profile := in.Profile
	if profile == nil {
		profile = map[string]any{}
	}
	// dnsmasq 只有 OpenWrt 有;别的平台按劫持算(上游 di 开头那一句)。
	if platform != "openwrt" && nestedString(profile, "dns", "mode") == "dnsmasq" {
		profile = withDNSMode(profile, "hijack")
	}
	if strings.TrimSpace(in.Secret) == "" {
		return nil, errors.New("缺少 Open-Box 内核控制密钥")
	}
	if d.Compiler == nil {
		return nil, errors.New("mihomo: 装配需要 Compiler")
	}
	if d.FS == nil {
		d.FS = OSFS{}
	}
	rulesDir := d.RulesDir
	mihomoDir := d.MihomoDir
	if rulesDir == "" {
		rulesDir = rulesDirOf(in.DataDir)
	}
	if mihomoDir == "" {
		mihomoDir = mihomoDirOf(in.DataDir)
	}
	if err := d.FS.MkdirAll(rulesDir); err != nil {
		return nil, err
	}

	builtin, err := d.Compiler.BuiltinTags(ctx, in.Groups)
	if err != nil {
		return nil, err
	}
	routing, err := d.Compiler.NormalizeRouting(ctx, profile["routing"])
	if err != nil {
		return nil, err
	}

	// 站点集与前置自定义分流要用到的规则集(上游 p)。
	wanted, err := providerTags(routing, in.RuleLists)
	if err != nil {
		return nil, err
	}

	model, err := d.Compiler.Groups(ctx, GroupsInput{
		Profile: profile, Nodes: in.Nodes, Groups: in.Groups, ChainNodes: in.ChainNodes, Selections: in.Selections,
	}, in.BaseCacheKey)
	if err != nil {
		return nil, err
	}
	classOf := model.ClassOf()

	// 节点的「节点 DNS」:域名节点补一条 openbox-node-dns。
	proxies := withNodeDNS(model.Proxies, in.Nodes, in.Subscriptions)
	directHostsEnabled := true
	if v, ok := profile["directForNodes"].(bool); ok && !v {
		directHostsEnabled = false
	}
	directHosts := Hosts{Domains: []string{}, CIDRs: []string{}}
	if directHostsEnabled {
		directHosts = HostsOf(in.Nodes, in.Subscriptions)
	}
	proxyHosts := dnsProxyHosts(proxies, directHosts.Domains, directHostsEnabled)

	directTag := targetOf(model, "direct", "DIRECT")
	blockTag := targetOf(model, "block", "REJECT")

	// 目标分流解锁筛选(v0.1.514):在生成规则之前改写 model.Targets 并追加 __uf: 派生组,
	// 策略名对应的规则/终端/目标覆写全部改指派生组;无匹配节点时派生组指向 __uf:block。
	_, unlockDerived, policyUnlockBindings, unlockEffectiveHash := applyUnlockRoutingMihomoWithMeta(model, proxies, in.Groups, profile, in.UnlockTokens, in.Selections, blockTag)

	dnsMode := nestedString(profile, "dns", "mode")
	if dnsMode == "" {
		dnsMode = "hijack"
	}
	autoRedirect := true
	if v, ok := nestedValue(profile, "tun", "autoRedirect").(bool); ok && !v {
		autoRedirect = false
	}
	if dnsMode == "off" {
		autoRedirect = false
	}
	ipv6Mode := IPv6Mode(profile)

	opts := RouteOpts{
		DNSMode: dnsMode, AutoRedirect: autoRedirect, PureTun: !autoRedirect,
		DirectBypass: boolPtr(profile["directBypass"]),
		SplitDNS:     isTrue(nestedValue(profile, "dns", "split")),
		DirectTag:    builtin.Direct, BlockTag: builtin.Block,
	}
	admitDNS := AdmitDNSEnabled(profile["clientRoutes"], opts)

	// 终端分流:先按内置出站名规整,再把出口换成分组名;strict = 不是「不进内核」且出口不是直连 / 拒绝。
	routes := NormalizeClientRoutes(profile["clientRoutes"], builtin.Direct)
	// 511 mihomo 实测(.5):终端规则直选启用的链式代理、自己没配 dns 时继承链路的 dns
	// (openbox-terminal-dns 里 action=custom、nameserver=链路 dns 的 url;sing-box 那边不继承)。
	if chainDNS := enabledChainDNS(profile["chainProxies"]); len(chainDNS) > 0 {
		for i := range routes {
			if routes[i].Bypass || routes[i].DNS != nil {
				continue
			}
			if d, ok := chainDNS[routes[i].Outbound]; ok {
				cp := *d
				routes[i].DNS = &cp
			}
		}
	}
	terminalRoutes := make([]ClientRoute, 0, len(routes))
	for _, r := range routes {
		n := r
		out, known := model.Targets[r.Outbound]
		if !known {
			out = blockTag
		} else {
			out = aliasTarget(r.Outbound, model, builtin)
		}
		n.Outbound = out
		n.Strict = !r.Bypass && out != builtin.Direct && out != builtin.Block
		terminalRoutes = append(terminalRoutes, n)
	}

	// 规则集 provider:已部署的直接复用,缺的才转换。
	newTags := make([]string, 0, len(wanted))
	for _, tag := range wanted {
		if _, ok := in.DeployedProviders[tag]; !ok {
			newTags = append(newTags, tag)
		}
	}
	if in.DeployedProviders != nil && !in.AllowNewRuleProviders && len(newTags) > 0 {
		return nil, fmt.Errorf("已部署的规则集缺少 %s", newTags[0])
	}
	converted := &Converted{Providers: map[string]Provider{}, Kinds: map[string]string{}, Shapes: map[string]RuleShape{}}
	if len(newTags) > 0 {
		if d.Converter == nil {
			return nil, errors.New("mihomo: 需要转换规则集,但没给 Converter")
		}
		converted, err = d.Converter.Convert(ctx, newTags)
		if err != nil {
			return nil, err
		}
	}
	providers := map[string]Provider{}
	kinds := map[string]string{}
	for _, tag := range wanted {
		p, ok := in.DeployedProviders[tag]
		if !ok {
			p = converted.Providers[tag]
		}
		providers[tag] = p
		k := converted.Kinds[tag]
		if k == "" {
			k = providerKind(p)
		}
		kinds[tag] = k
	}

	// 节点与订阅要直连解析的主机(上游 hn / U)。
	hosts := directHosts
	directCIDRs := filterDirectCIDRs(hosts.CIDRs)
	var nodeDirect any
	if d.ResolveDirectHosts && d.LookupHost != nil && len(hosts.Domains) > 0 {
		sorted := append([]string(nil), hosts.Domains...)
		sortStrings(sorted)
		servers := upstreamServersForLookup(ctx, d.Compiler, profile, in.SystemDNS)
		key := StableJSON([]any{sorted, servers})
		// 526:「直连不进内核」关着时不再解析节点域名的直连 IP(规则里也不带这些 CIDR),
		// 但 nodeDirectResolution 仍留 {key, cidrs:null} 供指纹/诊断对照。
		if !directBypassOn(profile) {
			nodeDirect = map[string]any{"key": key, "cidrs": nil}
		} else {
			cidrs, err := d.LookupHost(ctx, sorted, servers)
			if err != nil {
				return nil, err
			}
			cidrs = FilterProfileFakeDirectCIDRs(profile, filterDirectCIDRs(cidrs))
			directCIDRs = mergeCIDRs(directCIDRs, cidrs)
			nodeDirect = map[string]any{"key": key, "cidrs": cidrs}
		}
	}

	subProxyRoutes := CollectSubscriptionProxyRoutes(in.Subscriptions)
	rules, err := d.Compiler.TargetRules(ctx, RulesInput{
		Routing: profile["routing"], Providers: kinds, RuleLists: in.RuleLists, Targets: model.Targets,
		DirectDomains: hosts.Domains, DirectCIDRs: directCIDRs, TerminalRoutes: terminalRoutes,
		LocalSubnets: in.LocalSubnets, SubscriptionProxyRoutes: subProxyRoutes,
	}, in.BaseCacheKey)
	if err != nil {
		return nil, err
	}

	// 入口旁路:直连 IP 段的 provider + 入口 nft。
	bypassPorts := BypassPortsOf(profile)
	admitList := TerminalSet{}
	if autoRedirect {
		admitList = AdmitLists(profile["clientRoutes"])
	}
	// 白名单端口、或有「只决定谁进内核」的终端时,入口 nft 要按局域网口写规则。
	needLanIfaces := (bypassPorts.Mode == "whitelist" && NormalizePorts(bypassPorts.Ports) != "") ||
		len(admitList.IPs) > 0
	var entryDirect EntryDirect
	emitted, err := d.Compiler.PublicTags(ctx, in.Groups, in.Nodes)
	if err != nil {
		return nil, err
	}
	members := membersOf(emitted.PublicTags, builtin)
	// 旁路计划不管入口 nft 这份要不要复用已部署的都要算:config.meta.json 的 firstLayer.nativeBypass 用它。
	var routePlan RoutePlan
	havePlan := autoRedirect && directBypassOn(profile)
	if havePlan {
		routePlan, err = d.Compiler.RoutePlan(ctx, RoutePlanInput{
			Profile: profile, Builtin: builtin, Members: members,
			Selections: in.Selections, Model: model,
		})
		if err != nil {
			return nil, err
		}
	}
	bypassDeps := d.Bypass
	// 入口旁路要的形状直接取本轮转换规则集时已经还原出来的那份(上游同一趟装配不再二次解码)。
	bypassDeps.Shape = shapeWithPreloaded(bypassDeps.Shape, converted.Shapes)
	entryDeps := EntryDirectDeps{
		FS: d.FS, RulesDir: rulesDir, MihomoDir: mihomoDir,
		Bypass: bypassDeps, Deployed: in.DeployedProviders,
		MRS: converterMRS(d),
	}
	entryDeps.Bypass.FakeIPPools = bypassPoolsForProfile(profile)
	reuseBypass := in.DeployedBypass != nil
	if reuseBypass || !havePlan {
		entryDirect = EntryDirect{FallbackKeepIPv4: []string{}}
	} else {
		entryDirect, err = BuildEntryDirect(ctx, routePlan, entryDeps, d.EntryCache)
		if err != nil {
			return nil, err
		}
	}

	// 入口计划:firstLayer.entryMode 与白名单兜底共用同一份 core entryPlan 结果。
	var entryPlan *EntryPlan
	if autoRedirect && directBypassOn(profile) {
		if variant, eerr := d.Compiler.EntryPlanOf(ctx, profile["routing"], PlanOptions{
			Members: members, Builtin: builtin, Selections: in.Selections,
			ClientRoutes: NormalizeClientRoutes(profile["clientRoutes"], builtin.Direct),
			FakeIP:       FakeIPForProxy(profile), DNSMode: dnsMode,
		}); eerr == nil {
			entryPlan = &variant
		}
	}
	// DNS 上游要在入口 nft 之前取:v0.1.521 的纯 TUN 入口也要给路由器自己发往直连 DNS
	// 上游的 53 查询打放行位(否则 dnsmasq 上游查询被入口拦回自身形成自环)。
	upstreams, err := FetchDNSUpstreams(ctx, d.Compiler.call, profile, in.SystemDNS)
	if err != nil {
		return nil, err
	}
	entry := ""
	// 511 的 mihomo 入口改成「用入口 nft 排除集合按来源放行直连地址」后,即使没有终端分流
	// 也要算这份兜底(真机 .5 在 clientRoutes 为空时仍写 fallback_keep4 + entry_bypass_in);
	// 462 只在有终端走代理时才算。这里只补 mihomo 路径(单独立计划,不改 sing-box 的 RoutePlan)。
	if !reuseBypass && havePlan && len(entryDirect.FallbackKeepIPv4) == 0 && autoRedirect &&
		entryPlan != nil && entryPlan.Mode == entryModeWhitelist {
		entryDirect.FallbackKeepIPv4 = FallbackKeepIPv4(ctx, entryDeps.bypassDeps().Shape,
			entryPlan.NeedSets, entryPlan.NeedCidrs, entryDirectReserved())
	}
	if reuseBypass {
		entry = in.DeployedBypass.Entry
		entryDirect.Provider = in.DeployedBypass.Provider
	} else {
		if needLanIfaces && len(in.LanIfaces) == 0 {
			if bypassPorts.Mode == "whitelist" && NormalizePorts(bypassPorts.Ports) != "" {
				return nil, errors.New("找不到可应用端口白名单的局域网接口")
			}
			return nil, errors.New("找不到可应用终端白名单的局域网接口")
		}
		proxyTerminals := TerminalSet{}
		for _, r := range terminalRoutes {
			if r.Bypass {
				continue
			}
			proxyTerminals.IPs = append(proxyTerminals.IPs, r.Sources...)
			if r.IPv6Only {
				proxyTerminals.IPv6Macs = append(proxyTerminals.IPv6Macs, r.Macs...)
			} else {
				proxyTerminals.Macs = append(proxyTerminals.Macs, r.Macs...)
			}
		}
		entry = BuildEntryNft(EntryNftInput{
			Ports: bypassPorts.Ports, PortsMode: bypassPorts.Mode, ClientRoutes: profile["clientRoutes"],
			AutoRedirect: autoRedirect, PureTun: !autoRedirect, LANIfaces: in.LanIfaces,
			DirectIPCidrs: entryDirect.DirectIPCidrs, FallbackKeepIPv4: entryDirect.FallbackKeepIPv4,
			TCPMss: TunOf(profile).TCPMSS, TerminalDNS: EntryLists(terminalCandidates(routes, profile, builtin), opts), DNSV6: isTrue(profile["ipv6"]),
			FakeIPCidrs:  FakeIPCidrs{V4: []string{mihomoPoolV4, mihomoRejectV4}, V6: []string{mihomoPoolV6, mihomoRejectV6}},
			AdmitDNSPort: pickInt(admitDNS, mihomoAdmitDNSPort), ProxyTerminals: proxyTerminals,
			TunDNSAddresses: defaultTunDNS, ProtectTunDNS: true,
			// 511 的 dnsmasq 兜底:auto_redirect 下把局域网终端发往非私网的 53 改回本机 53。
			// 实测 511:纯 TUN(auto_redirect 关闭)或 hijack 模式都不写这条 terminal_dns 链。
			LANRedirectDNS: autoRedirect && dnsMode == "dnsmasq",
			DNSUpstreamIPs: mihomoDNSUpstreamBypassIPs(upstreams),
		})
	}

	// DNS 段。
	terminalDNS := buildTerminalDNS(terminalRoutes, classOf, builtin, dnsMode, opts, upstreams, profile, ipv6Mode)
	filterPath := ""
	if filter := dnsfilter.FromProfile(profile); filter.Enabled && in.DataDir != "" {
		candidate := filepath.Join(in.DataDir, "mihomo", "filter-"+dnsfilter.SettingsKey511(filter)+".json")
		if d.FS.Exists(candidate) {
			filterPath = candidate
		}
	}
	dnsResult, err := BuildDNSConfig(d.FS, rulesDir, DNSBuildInput{
		Profile: profile, Rules: rules.Rules, ClassOf: classOf, Kinds: kinds, Upstreams: upstreams, SystemDNS: in.SystemDNS,
		FilterPath:  filterPath,
		TerminalDNS: terminalDNS, EndTerminal: rules.EndTerminal, DirectTerminal: rules.DirectTerminal,
		FirstPolicy: rules.FirstPolicy, IPv6Mode: ipv6Mode, Platform: platform,
		DeployedProviders: in.DeployedProviders, ProxyHosts: proxyHosts,
		MRS: converterMRS(d),
	})
	if err != nil {
		return nil, err
	}
	for tag, p := range dnsResult.Providers {
		providers[tag] = p
	}

	// rules:三条健康 / 假 IP 兜底,加共享入口的 IN-NAME,再逐条补 IPv4-only 与 QUIC 的拒绝。
	finalRules := []string{
		"DOMAIN," + mihomoTrafficHealthHost + "," + directTag,
		"IP-CIDR," + mihomoRejectV4 + "," + blockTag + ",no-resolve",
		"IP-CIDR6," + mihomoRejectV6 + "," + blockTag + ",no-resolve",
	}
	servers := enabledServers(profile["servers"])
	inName := make([]string, 0, len(servers))
	for _, s := range servers {
		out := strings.TrimSpace(strOf(s["outbound"]))
		if out == "" {
			continue
		}
		target := blockTag
		if t, ok := model.Targets[out]; ok {
			target = t
		}
		inName = append(inName, "IN-NAME,"+shareName(s)+","+ruleTargetName(target))
	}
	all := append(append([]string{}, inName...), rules.Rules...)
	for i, rule := range all {
		inTerminal := i >= len(inName)+rules.FirstTerminal && i < len(inName)+rules.EndTerminal
		match, target := splitRule(rule)
		// 511 实测的终端分流规则写法(按来源认终端的规则只作用于 LAN 经 tun 进来的连接,
		// 不接共享网络入站):AND,((IN-NAME,DEFAULT-TUN),(<来源条件>)),<出口>;
		// 出口是代理类时后面再跟一条同来源的 REJECT(511 真机 .5 就是这么写的)。
		if isTerminalSourceRule(match) {
			wrapped := "AND,((IN-NAME,DEFAULT-TUN),(" + match + "))," + target
			finalRules = append(finalRules, wrapped)
			if classOf(decodeRuleTarget(target)) == "proxy" {
				finalRules = append(finalRules, "AND,((IN-NAME,DEFAULT-TUN),("+match+")),"+blockTag)
			}
			continue
		}
		if classOf(decodeRuleTarget(target)) == "proxy" {
			if ipv6Mode == "ipv4" {
				if match == "MATCH" {
					finalRules = append(finalRules, "IP-CIDR6,::/0,"+blockTag+",no-resolve")
				} else {
					finalRules = append(finalRules, "AND,((IP-CIDR6,::/0,no-resolve),("+match+")),"+blockTag)
				}
			}
			if !inTerminal && isTrue(profile["rejectQuic"]) && !strings.Contains(match, "DST-PORT,") {
				base := "(NETWORK,udp),(DST-PORT,443)"
				m := base
				if match != "MATCH" {
					m = base + ",(" + match + ")"
				}
				finalRules = append(finalRules, "AND,("+m+"),"+blockTag)
			}
		}
		finalRules = append(finalRules, rule)
	}

	// 装配期「跳过了什么」的收集处:dns 段先放进来,节点端口再往里加,最后随 BuildResult 返回。
	warnings := append([]string(nil), dnsResult.Warnings...)
	shareListeners, err := buildListeners(servers, d)
	if err != nil {
		return nil, err
	}
	// 节点端口(listeners 的另一来源):一个节点一个本地端口,靠 proxy 字段直连该节点。
	// 必须并进同一份 listeners——mihomo 只认一个 listeners 数组,另起一份会把共享网络入口覆盖掉。
	nodePortListeners, npWarnings := buildNodePortListeners(profile, model, shareListeners, d)
	warnings = append(warnings, npWarnings...)
	listeners := append(shareListeners, nodePortListeners...)

	tun := TunOf(profile)
	cfg := NewOrdered()
	cfg.Set("mode", "rule")
	cfg.Set("ipv6", isTrue(profile["ipv6"]))
	cfg.Set("allow-lan", false)
	cfg.Set("bind-address", "127.0.0.1")
	cfg.Set("external-controller", MihomoControllerAddr)
	cfg.Set("secret", in.Secret)
	cfg.Set("log-level", "warning")
	cfg.Set("mixed-port", mihomoMixedPort)
	if len(model.Builtins) > 0 {
		builtins := NewOrdered()
		for _, k := range sortedKeysOf(model.Builtins) {
			builtins.Set(k, model.Builtins[k])
		}
		cfg.Set("openbox-builtin-names", builtins)
	}
	if !autoRedirect {
		cfg.Set("routing-mark", mihomoRoutingMark)
	}
	hostsMap := NewOrdered()
	hostsMap.Set(mihomoHealthHost, mihomoHealthAddr)
	hostsMap.Set(mihomoTrafficHealthHost, mihomoTrafficHealthAddr)
	cfg.Set("hosts", hostsMap)
	profileSection := NewOrdered()
	profileSection.Set("store-selected", false)
	profileSection.Set("store-fake-ip", true)
	cfg.Set("profile", profileSection)

	tunSection := NewOrdered()
	tunSection.Set("enable", true)
	tunSection.Set("device", tunDevice)
	tunSection.Set("stack", tun.Stack)
	tunSection.Set("auto-route", true)
	tunSection.Set("auto-redirect", autoRedirect)
	if autoRedirect {
		tunSection.Set("auto-redirect-output-mark", mihomoAutoRedirectOutputMark)
	}
	tunSection.Set("auto-detect-interface", false)
	if ipv6Mode == "bypass" {
		tunSection.Set("inet6-address", []any{})
	}
	if !autoRedirect && len(admitList.IPs) == 0 && len(admitList.Macs) > 0 {
		tunSection.Set("include-mac-address", toAnyList(admitList.Macs))
	}
	if dnsMode == "hijack" {
		tunSection.Set("dns-mode", "hijack")
		tunSection.Set("dns-hijack", []any{"any:53", "tcp://any:53"})
	} else {
		tunSection.Set("dns-mode", "disabled")
		strict := strictTerminalExists(terminalRoutes)
		hijack := []any{}
		if strict {
			hijack = append(hijack, defaultTunDNS.V4+":53", "tcp://"+defaultTunDNS.V4+":53")
			if ipv6Mode == "node" || ipv6Mode == "ipv4" {
				hijack = append(hijack, "["+defaultTunDNS.V6+"]:53", "tcp://["+defaultTunDNS.V6+"]:53")
			}
		}
		tunSection.Set("dns-hijack", hijack)
	}
	if entryDirect.Provider != nil {
		tunSection.Set("route-exclude-address-set", []any{mihomoEntryDirect})
	}
	if tun.MTU != 0 {
		tunSection.Set("mtu", tun.MTU)
	}
	cfg.Set("tun", tunSection)

	sniffer := NewOrdered()
	sniffer.Set("enable", true)
	sniffer.Set("parse-pure-ip", true)
	sniffer.Set("override-destination", false)
	sniff := NewOrdered()
	sniff.Set("HTTP", NewOrdered())
	ports := SniffPorts(profile)
	if len(ports) > 0 {
		tls := NewOrdered()
		list := append([]any{443}, ports...)
		tls.Set("ports", dedupeAny(list))
		sniff.Set("TLS", tls)
	} else {
		sniff.Set("TLS", NewOrdered())
	}
	sniff.Set("QUIC", NewOrdered())
	sniffer.Set("sniff", sniff)
	cfg.Set("sniffer", sniffer)

	cfg.Set("dns", dnsResult.Config)
	cfg.Set("proxies", proxies)
	if len(listeners) > 0 {
		cfg.Set("listeners", listeners)
	}
	cfg.Set("proxy-groups", toAnyList2(model.Groups))
	rp := NewOrdered()
	setProvider := func(tag string, p Provider) {
		item := NewOrdered()
		if p.Type == "inline" {
			// inline:只有 type / behavior / payload,没有 format 与 path(511 的 ob-dns-*)。
			item.Set("type", p.Type)
			item.Set("behavior", p.Behavior)
			item.Set("payload", toAnyList(p.Payload))
			rp.Set(tag, item)
			return
		}
		item.Set("type", p.Type)
		item.Set("behavior", p.Behavior)
		item.Set("format", p.Format)
		item.Set("path", p.Path)
		rp.Set(tag, item)
	}
	for _, tag := range sortedKeysOf(providers) {
		setProvider(tag, providers[tag])
	}
	if entryDirect.Provider != nil {
		setProvider(mihomoEntryDirect, *entryDirect.Provider)
	}
	cfg.Set("rule-providers", rp)
	cfg.Set("rules", toAnyList(finalRules))

	// 部署时写进 config.meta.json 的 firstLayer(规则路由原样回传它,见 penetration.MetaFirstLayer)。
	// 键集按上游 v0.1.511 的 mihomo 部署在真机 .5 上写下的那一份(2026-12-11 逐键核过):
	// dnsMode、dnsForward*(由 DNS 接管写)、nativeBypass、entryMode、policyClasses、directIpBypassCount、
	// sourceScopedFallback、fakeIp、ipv6、rejectQuic、dnsSourceRules。
	classes, err := d.Compiler.Classes(ctx, profile["routing"], members, builtin, RouteSelections(model, nil, builtin, in.Selections))
	if err != nil {
		return nil, err
	}
	nativeBypass := map[string]any{"enabled": false, "sets": []any{}, "reason": ""}
	if havePlan {
		bypass := BuildEntryBypass(ctx, &routePlan.Plan, entryDeps.bypassDeps())
		nativeBypass = map[string]any{"enabled": bypass.Enabled, "sets": toAnyList(bypass.Sets), "reason": bypass.Reason}
	} else if !directBypassOn(profile) {
		nativeBypass["reason"] = DirectBypassOffReason
	}
	entryMode := map[string]any{"mode": "blacklist", "needSets": []any{}, "needCidrs": 0, "directAnswer": false}
	whitelistFallback := false
	if autoRedirect {
		switch {
		case !directBypassOn(profile):
			entryMode["reason"] = DirectBypassOffReason
		case entryPlan != nil && entryPlan.Mode == entryModeWhitelist:
			// mihomo 的白名单入口走入口 nft 排除集合(fallback_keep4),元数据用 526 的固定说明。
			entryMode["reason"] = MihomoEntryNftReason
			whitelistFallback = true
		case entryPlan != nil:
			entryMode["reason"] = entryPlan.Reason
		default:
			entryMode["reason"] = MihomoEntryNftReason
		}
	} else {
		entryMode["reason"] = NoNftEntryReason
		if nativeBypass["reason"] == "" {
			nativeBypass["reason"] = NoNftEntryReason
		}
	}
	if enabled, _ := nativeBypass["enabled"].(bool); enabled {
		if autoRedirect {
			nativeBypass["via"] = "nft"
		} else {
			nativeBypass["via"] = "route"
		}
	}
	dnsSourceRules := len(routes) > 0
	if dnsMode != "hijack" {
		dnsSourceRules = len(terminalDNS) > 0
	}
	policyClasses := map[string]any{}
	for k, v := range classes {
		policyClasses[k] = v
	}
	firstLayer := map[string]any{
		"dnsMode":        dnsMode,
		"nativeBypass":   nativeBypass,
		"entryMode":      entryMode,
		"policyClasses":  policyClasses,
		"fakeIp":         FakeIPForProxy(profile),
		"ipv6":           ipv6Mode,
		"rejectQuic":     isTrue(profile["rejectQuic"]),
		"dnsSourceRules": dnsSourceRules,
	}
	if autoRedirect {
		firstLayer["directIpBypassCount"] = len(routePlan.DirectIP.CIDRs)
		if whitelistFallback {
			firstLayer["sourceScopedFallback"] = true
		}
	}

	return &BuildResult{
		Config: cfg, Entry: entry, Failover: nonEmptyJSON(model.Failover),
		UnlockDerived: unlockDerived, PolicyUnlockBindings: policyUnlockBindings, UnlockEffectiveHash: unlockEffectiveHash,
		Monitoring: nil, NodeDirectResolution: nodeDirect, Providers: providers,
		Selections: cloneSelections(model.First),
		Warnings:   warnings,
		Nodes:      in.Nodes, Subscriptions: in.Subscriptions,
		FirstLayer: firstLayer,
	}, nil
}

// ---- 小工具 ----

func rulesDirOf(dataDir string) string  { return joinPath(mihomoDirOf(dataDir), "rules") }
func mihomoDirOf(dataDir string) string { return joinPath(dataDir, "mihomo") }

// SelectionsAny 把装配后的选中项转成存储用的 map[string]any(切换成功后写快照用)。
func (r *BuildResult) SelectionsAny() map[string]any {
	out := map[string]any{}
	if r == nil {
		return out
	}
	for k, v := range r.Selections {
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func cloneSelections(first map[string]string) map[string]string {
	out := make(map[string]string, len(first))
	for k, v := range first {
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func nestedValue(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func nestedString(m map[string]any, keys ...string) string {
	s, _ := nestedValue(m, keys...).(string)
	return s
}

func withDNSMode(profile map[string]any, mode string) map[string]any {
	out := make(map[string]any, len(profile))
	for k, v := range profile {
		out[k] = v
	}
	dns, _ := profile["dns"].(map[string]any)
	nd := make(map[string]any, len(dns)+1)
	for k, v := range dns {
		nd[k] = v
	}
	nd["mode"] = mode
	out["dns"] = nd
	return out
}

func boolPtr(v any) *bool {
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}

func directBypassOn(profile map[string]any) bool {
	if v, ok := profile["directBypass"].(bool); ok {
		return v
	}
	return true
}

func pickInt(cond bool, v int) int {
	if cond {
		return v
	}
	return 0
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

func targetOf(m *GroupsModel, name, fallback string) string {
	if t, ok := m.Targets[name]; ok && t != "" {
		return t
	}
	return fallback
}

// providerKind 是上游 `N[se].behavior==="ipcidr"?"ipcidr":"domain"`。
func providerKind(p Provider) string {
	if p.Behavior == "ipcidr" {
		return "ipcidr"
	}
	return "domain"
}

// aliasTarget 对应上游 `x`:字面量 direct / block 换成内置出站此刻的名字,别的(组名、节点名)原样。
func aliasTarget(name string, m *GroupsModel, b BuiltinNames) string {
	switch name {
	case "direct":
		return b.Direct
	case "block":
		return b.Block
	}
	return name
}

// membersOf 对应上游 zr:候选出站 = 公开成员里去掉「被停用的内置直连 / 拒绝」;一个不剩就用内置直连。
func membersOf(publicTags []string, b BuiltinNames) []string {
	out := make([]string, 0, len(publicTags))
	for _, t := range publicTags {
		switch {
		case t == b.Direct:
			if b.directOn() {
				out = append(out, t)
			}
		case t == b.Block:
			if b.blockOn() {
				out = append(out, t)
			}
		default:
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return []string{b.Direct}
	}
	return out
}

// dnsProxyHosts 是 fake-ip-filter / nameserver-policy 的代理域名列表：先按 proxies 里的出现顺序取代理
// 服务器域名，再按 511 的顺序追加节点 / 订阅直连域名（directForNodes 关闭时不追加）。
func dnsProxyHosts(proxies []any, directDomains []string, directEnabled bool) []string {
	hosts := proxyServerHosts(proxies)
	if directEnabled {
		hosts = normalizeProxyHosts(append(append([]string{}, hosts...), directDomains...))
	}
	return normalizeProxyHosts(hosts)
}

// proxyServerHosts 取 proxies 里的 server 字段(按出现顺序)。IP 字面量与重复项交给
// normalizeProxyHosts 过滤。上游 v0.1.509 的 fake-ip-filter 里代理域名正是按 proxies
// 顺序排列的(真机 .5:kttwo → tw → tw2 → kg → …)。
func proxyServerHosts(proxies []any) []string {
	hosts := make([]string, 0, len(proxies))
	for _, p := range proxies {
		m, _ := p.(map[string]any)
		if m == nil {
			continue
		}
		// 511 实测:链式代理(dialer-proxy)的服务器域名不进 fake-ip-filter / nameserver-policy
		if strOf(m["dialer-proxy"]) != "" {
			continue
		}
		hosts = append(hosts, strOf(m["server"]))
	}
	return normalizeProxyHosts(hosts)
}

func withNodeDNS(proxies []any, nodes []map[string]any, subs []map[string]any) []any {
	dns := NodeDNSOf(subs, nil)
	bySub := map[string]NodeDNS{}
	for _, n := range dns {
		bySub[n.ID] = n
	}
	byTag := map[string]map[string]any{}
	for _, n := range nodes {
		if n == nil {
			continue
		}
		byTag[strOf(n["tag"])] = n
	}
	out := make([]any, 0, len(proxies))
	for _, p := range proxies {
		m, _ := p.(map[string]any)
		if m == nil {
			out = append(out, p)
			continue
		}
		node := byTag[strOf(m["name"])]
		sub := NodeDNS{}
		if node != nil {
			sub = bySub[strOf(node["subscriptionId"])]
		}
		server := strOf(m["server"])
		if sub.ID == "" || server == "" || isIPText(server) {
			out = append(out, p)
			continue
		}
		cp := make(map[string]any, len(m)+1)
		for k, v := range m {
			cp[k] = v
		}
		item := NewOrdered()
		item.Set("nameserver", sub.Nameserver)
		if sub.HasBootstrap {
			item.Set("bootstrap", sub.Bootstrap)
		}
		cp["openbox-node-dns"] = item
		out = append(out, cp)
	}
	return out
}

func enabledServers(v any) []map[string]any {
	var out []map[string]any
	for _, item := range rawArray(v) {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if en, ok := m["enabled"].(bool); ok && !en {
			continue
		}
		out = append(out, m)
	}
	return out
}

// shareName 是上游 vu:共享网络入口在配置里的名字。
func shareName(s map[string]any) string {
	if id, ok := s["id"].(string); ok && id != "" {
		return shareNamePrefix + id
	}
	if n, ok := s["name"].(string); ok && n != "" {
		return shareNamePrefix + n
	}
	return shareNamePrefix + "x"
}

// isTerminalSourceRule 判断一条规则是不是终端分流产生的来源条件规则。
func isTerminalSourceRule(match string) bool {
	return strings.HasPrefix(match, "SRC-IP-CIDR,") || strings.HasPrefix(match, "OPENBOX-SRC-MAC,")
}

func splitRule(rule string) (match, target string) {
	if m := ruleWithNoResolve.FindStringSubmatch(rule); m != nil {
		return m[1] + ",no-resolve", m[2]
	}
	i := strings.LastIndex(rule, ",")
	if i < 0 {
		return rule, ""
	}
	return rule[:i], rule[i+1:]
}

var (
	ruleWithNoResolve = regexp.MustCompile(`^([^,()]+,[^,()]+),([^,()]+),no-resolve$`)
	unsafeTargetRe    = regexp.MustCompile(`[,()\x00-\x1f\x7f-\x9f]`)
	// specialNamePrefix 是上游 Lu:名字不能直接写进规则时,编成 ~openbox~<base64url>。
	specialNamePrefix = "~openbox~"
	cloudflareRanges  = []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
		"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
		"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
		"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22", "2400:cb00::/32",
		"2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32",
		"2a06:98c0::/29", "2c0f:f248::/32",
	}
)

// isCloudflareRange 是上游 mw:节点直连解析的结果要排除 Cloudflare 的段(它们走代理才有意义)。
func isCloudflareRange(cidr string) bool {
	for _, r := range cloudflareRanges {
		if sameCIDRRange(r, cidr) {
			return true
		}
	}
	return false
}

// sameCIDRRange 判断 cidr 是否落在 r 里(上游 fl 的网段版:比前缀)。
func sameCIDRRange(r, cidr string) bool {
	a, ok := ParseCIDR(r)
	if !ok {
		return false
	}
	b, ok := ParseCIDR(cidr)
	if !ok || a.Family != b.Family || a.Prefix > b.Prefix {
		return false
	}
	shift := uint(familyBits(a.Family) - a.Prefix)
	left := new(big.Int).Rsh(a.Net, shift)
	right := new(big.Int).Rsh(b.Net, shift)
	return left.Cmp(right) == 0
}

// safeTagPart 是上游 d0:tag 里只留字母数字、下划线与横线,最多 40 个字。
func safeTagPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	return b.String()
}

// validDNSHost 是上游 Mf:合法 IP 或像域名(每个标签 1~63,只认字母数字与 -)。
func validDNSHost(h string) bool {
	if isIPText(h) {
		return true
	}
	if h == "" || len(h) > 253 {
		return false
	}
	for _, part := range strings.Split(h, ".") {
		if part == "" || len(part) > 63 {
			return false
		}
		for i, r := range part {
			ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-'
			if !ok || (i == 0 || i == len(part)-1) && r == '-' {
				return false
			}
		}
	}
	return true
}

// ruleTargetName 对应上游 wC:名字里有逗号 / 括号 / 控制字符,或首尾有空格时,编码成 ~openbox~<base64url>。
func ruleTargetName(s string) string {
	if strings.HasPrefix(s, specialNamePrefix) || strings.TrimSpace(s) != s || unsafeTargetRe.MatchString(s) {
		return specialNamePrefix + base64.RawURLEncoding.EncodeToString([]byte(s))
	}
	return s
}

// terminalCandidates 对应上游 F:开了分 DNS、自带 DNS、严格出口、出口是拒绝的终端分流行。
func terminalCandidates(routes []ClientRoute, profile map[string]any, b BuiltinNames) []ClientRoute {
	split := isTrue(nestedValue(profile, "dns", "split"))
	out := make([]ClientRoute, 0, len(routes))
	for _, r := range routes {
		if split || r.DNS != nil || r.Strict || r.Outbound == b.Block {
			out = append(out, r)
		}
	}
	return out
}

func strictTerminalExists(routes []ClientRoute) bool {
	for _, r := range routes {
		if r.Strict {
			return true
		}
	}
	return false
}

func nonEmptyJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// upstreamServersForLookup 是上游 `Bn(d,c)`:直连侧的上游 DNS(只给解析器用)。
// 取法与生成 mihomo.yaml 的 DNS 上游同源(core 的 mihomoDnsUpstreams),不另抄一份档案解析,
// 免得「部署用的上游」和「内核直连解析用的上游」对不上。取不到(老 core / core 不可用)时退回系统 DNS。
func upstreamServersForLookup(ctx context.Context, c *Compiler, profile map[string]any, systemDNS []any) []any {
	set, err := c.DNSUpstreams(ctx, profile, systemDNS)
	if err != nil {
		return systemDNS
	}
	out := []any{}
	for _, u := range append([]DNSUpstreamServer{set.Direct}, set.DirectExtras...) {
		s := lookupServerText(u, systemDNS)
		if s == "" {
			continue
		}
		dup := false
		for _, x := range out {
			if x == s {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return systemDNS
	}
	return out
}

// lookupServerText 把一台上游 DNS 写成 node:dns 那种 host:port(IPv6 加方括号),和上游 Bn 一致:
// wan 上游用系统 DNS;DoH / DoT 用它的 bootstrap(没有就用系统 DNS 的第一台);端口省略时是 53。
func lookupServerText(u DNSUpstreamServer, systemDNS []any) string {
	server, port := u.Server, u.Port
	if u.Wan && len(systemDNS) > 0 {
		if s, ok := systemDNS[0].(string); ok && s != "" {
			return joinLookupHost(s, 53)
		}
	}
	if u.Protocol == "https" || u.Protocol == "tls" {
		port = 53
		if u.Bootstrap != nil && u.Bootstrap.Server != "" {
			server = u.Bootstrap.Server
		} else if len(systemDNS) > 0 {
			if s, ok := systemDNS[0].(string); ok {
				server = s
			}
		}
	}
	if server == "" {
		return ""
	}
	if port == 0 {
		port = 53
	}
	return joinLookupHost(server, port)
}

// UpstreamServersForLookup 导出直连解析用的上游 DNS 取法(与 mihomo 装配同一份口径),
// 给 sing-box 路径在生成前解析节点域名直连 IP 复用。
func UpstreamServersForLookup(ctx context.Context, c *Compiler, profile map[string]any, systemDNS []any) []any {
	return upstreamServersForLookup(ctx, c, profile, systemDNS)
}

// FilterDirectCIDRs 导出直连 CIDR 过滤(去掉空串与 Cloudflare 段),给 sing-box 路径复用。
func FilterDirectCIDRs(in []string) []string { return filterDirectCIDRs(in) }

// FilterProfileFakeDirectCIDRs 扣掉内核/档案的 FakeIP 占位段，口径同上游
// profileFakeExcludeCIDRs + isUsableNodeDirectAddr：198.18.0.0/15、2001:2::/48、
// fc00::/18，以及档案 dns.fakeIpRange 自定义的 IPv4 段。
func FilterProfileFakeDirectCIDRs(profile map[string]any, in []string) []string {
	excludes := []string{"198.18.0.0/15", "2001:2::/48", "fc00::/18"}
	if dns, _ := profile["dns"].(map[string]any); dns != nil {
		if s, ok := dns["fakeIpRange"].(string); ok {
			if p, err := netip.ParsePrefix(strings.TrimSpace(s)); err == nil && p.Addr().Is4() {
				excludes = append(excludes, p.Masked().String())
			}
		}
	}
	out := make([]string, 0, len(in))
	for _, c := range in {
		if c == "" {
			continue
		}
		skip := false
		for _, ex := range excludes {
			if sameCIDRRange(ex, c) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, c)
		}
	}
	return out
}

func joinLookupHost(host string, port int) string {
	if port == 53 {
		return host
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]:" + strconv.Itoa(port)
	}
	return host + ":" + strconv.Itoa(port)
}

// converterMRS 取出规则集转换器上的 .mrs 编码器(nil = 没有内核文件,退回 yaml)。
func converterMRS(d BuildDeps) MRSEncoder {
	if d.Converter == nil {
		return nil
	}
	return d.Converter.MRS
}

func filterDirectCIDRs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, c := range in {
		if c == "" || isCloudflareRange(c) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func mergeCIDRs(a, b []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, c := range list {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

func isIPText(s string) bool { return ipFamily(s) != 0 }

func ipFamily(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	ip := net.ParseIP(strings.Trim(s, "[]"))
	if ip == nil {
		return 0
	}
	if ip.To4() != nil && !strings.Contains(s, ":") {
		return 4
	}
	return 6
}

func toAnyList(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func toAnyList2(in []map[string]any) []any {
	out := make([]any, len(in))
	for i, m := range in {
		out[i] = m
	}
	return out
}

func dedupeAny(in []any) []any {
	seen := map[any]bool{}
	out := make([]any, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func stringList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return in
}

func sortedKeysOf[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

func joinPath(parts ...string) string {
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			clean = append(clean, p)
		}
	}
	return filepath.Join(clean...)
}

// ---- provider 名单 ----

// providerTags 对应上游 `f.activePolicies.flatMap($s)` 加前置自定义分流里的规则集。
func providerTags(r RoutingModel, ruleLists map[string]any) ([]string, error) {
	var tags []string
	add := func(list []string) {
		for _, tag := range list {
			tags = append(tags, expandRuleset(tag, ruleLists)...)
		}
	}
	for _, p := range r.ActivePolicies {
		add(p.Rulesets)
	}
	if r.Custom.active() {
		for _, rule := range r.Custom.Rules {
			if tag := ruleSetTagOf(rule); tag != "" {
				tags = append(tags, expandRuleset(tag, ruleLists)...)
			}
		}
	}
	// 去重保序
	seen := map[string]bool{}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	// 用户规则集链接没准备好就整份报错(上游同一句文案)。
	for _, tag := range out {
		if !isListTag(tag) {
			continue
		}
		base := strings.TrimSuffix(tag, "-ip")
		entry, _ := ruleLists[base].(map[string]any)
		// 档案里没有这条链接(或没登记 domain / ip)就算没准备好——上游这时候也直接抛错。
		if entry == nil {
			return nil, errRuleListNotReady
		}
		if strings.HasSuffix(tag, "-ip") {
			if !isTrue(entry["ip"]) {
				return nil, errRuleListNotReady
			}
		} else if !isTrue(entry["domain"]) {
			return nil, errRuleListNotReady
		}
	}
	return out, nil
}

var errRuleListNotReady = errors.New("规则集链接尚未准备好，无法生成 mihomo 配置")

// expandRuleset 对应上游 $s 的单条:list-* 按规则集链接有没有 domain / ip 拆成两条,别的原样。
func expandRuleset(tag string, ruleLists map[string]any) []string {
	if !isListTag(tag) {
		return []string{tag}
	}
	entry, _ := ruleLists[tag].(map[string]any)
	if entry == nil {
		return []string{tag}
	}
	out := []string{}
	if isTrue(entry["domain"]) {
		out = append(out, tag)
	}
	if isTrue(entry["ip"]) {
		out = append(out, tag+"-ip")
	}
	return out
}

// ruleSetTagOf 对应上游 To:把一条前置自定义分流换成它引用的规则集名。
func ruleSetTagOf(rule CustomRule) string {
	switch rule.Type {
	case "geosite", "geoip":
		return rule.Type + "-" + rule.Value
	case "ruleset":
		return rule.Value
	case "ruleUrl":
		return fnvListTag(rule.Value)
	}
	return ""
}

func isListTag(tag string) bool { return strings.HasPrefix(tag, "list-") }

// fnvListTag 对应上游 Mt:规则集链接按 URL 算 list-<fnv1a 8 位十六进制>。
func fnvListTag(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return "list-" + fmt.Sprintf("%08x", h)
}

// ---- 终端 DNS ----

// buildTerminalDNS 对应上游 di 里 G 那一段:把要自定义 DNS / 严格出口的终端分流写成 DNS 段认的行。
func buildTerminalDNS(routes []ClientRoute, classOf func(string) string, builtin BuiltinNames, dnsMode string, opts RouteOpts, upstreams DNSUpstreamSet, profile map[string]any, ipv6Mode string) []any {
	blockTag := builtin.Block
	directTag := builtin.Direct
	picked := terminalCandidates(routes, profile, builtin)
	// 不进内核的排前面(上游 `[...F.filter(se=>se.bypass),...F.filter(se=>!se.bypass)]`)。
	ordered := make([]ClientRoute, 0, len(picked))
	for _, r := range picked {
		if r.Bypass {
			ordered = append(ordered, r)
		}
	}
	for _, r := range picked {
		if !r.Bypass {
			ordered = append(ordered, r)
		}
	}

	strictServer, strictBoot := strictUpstream(upstreams)
	out := make([]any, 0, len(ordered))
	for _, r := range ordered {
		if dnsMode != "hijack" && !EntryRouteActive(r, opts) {
			continue
		}
		var custom []*OrderedMap
		if r.Outbound != blockTag {
			custom = routeDNSServers(r.DNS, r.ID)
		}
		item := NewOrdered()
		item.Set("sources", toAnyList(r.Sources))
		if len(r.Macs) > 0 {
			item.Set("macs", toAnyList(r.Macs))
		}
		if r.IPv6Only {
			item.Set("ipv6-only", true)
		}
		if ipv6Mode == "ipv4" && r.Outbound != blockTag && classOf(r.Outbound) == "proxy" {
			item.Set("ipv4-only", true)
		}
		if r.Strict {
			item.Set("outbound", r.Outbound)
		}
		switch {
		case custom != nil:
			item.Set("action", "custom")
		case r.Bypass || r.Outbound == directTag:
			item.Set("action", "direct")
		case r.Outbound == blockTag:
			item.Set("action", "reject")
		default:
			item.Set("action", "proxy")
		}
		if r.Bypass {
			item.Set("bypass", true)
		}
		if custom != nil {
			item.Set("nameserver", r.DNS.URL)
			if len(custom) > 1 {
				proto := "udp"
				if r.Strict {
					proto = "tcp"
				}
				server := strOf(custom[1].vals["server"])
				item.Set("bootstrap", ServerURL(DNSServer{Protocol: proto, Server: server, Port: 53}))
			}
		} else if r.Strict && strictServer != nil {
			item.Set("nameserver", ServerURL(*strictServer))
			if strictBoot != nil {
				item.Set("bootstrap", ServerURL(*strictBoot))
			}
		}
		out = append(out, item)
	}
	return out
}

// strictUpstream 对应上游 cw:严格出口的终端没有自定义 DNS 时,用代理侧上游;
// 代理侧是「路由器自己的 DNS」时换成 tcp://1.1.1.1:53(wan 不能直接写进 Mihomo)。
func strictUpstream(u DNSUpstreamSet) (*DNSServer, *DNSServer) {
	p := u.Proxy
	if p.Wan {
		s := DNSServer{Protocol: "tcp", Server: defaultBootstrap, Port: 53}
		return &s, nil
	}
	s := p.dnsServer()
	var boot *DNSServer
	if p.Bootstrap != nil {
		boot = &DNSServer{Protocol: "tcp", Server: p.Bootstrap.Server, Port: p.Bootstrap.Port}
	}
	return &s, boot
}

// routeDNSServers 对应上游 Ff / f0:把一条终端分流的自定义 DNS 写成 Mihomo 的 dns server 列表
// (第 0 个是它自己,第 1 个是解析它域名的 bootstrap,有才给)。
func routeDNSServers(dns *RouteDNS, id string) []*OrderedMap {
	if dns == nil {
		return nil
	}
	raw := strings.TrimSpace(dns.URL)
	if raw == "" {
		return nil
	}
	tag := routeDNSPrefix + safeTagPart(id) + ".upstream"
	mk := func(typ, name, host string, port int, path string) *OrderedMap {
		m := NewOrdered()
		m.Set("type", typ)
		m.Set("tag", name)
		m.Set("server", host)
		switch typ {
		case "udp", "tcp":
			if port != 53 {
				m.Set("server_port", port)
			}
		case "tls":
			if port != 853 {
				m.Set("server_port", port)
			}
		case "https":
			if port != 443 {
				m.Set("server_port", port)
			}
			if path != "" && path != "/dns-query" {
				m.Set("path", path)
			}
		}
		return m
	}
	if typ, host, port, ok := simpleDNSURL(raw); ok {
		return []*OrderedMap{mk(typ, tag, host, port, "")}
	}
	host, port, path, typ, ok := complexDNSURL(raw)
	if !ok {
		return nil
	}
	main := mk(typ, tag, host, port, path)
	if isIPText(host) || strings.TrimSpace(dns.Bootstrap) == "" {
		return []*OrderedMap{main}
	}
	main.Set("domain_resolver", tag+"-bootstrap")
	boot := NewOrdered()
	boot.Set("type", "udp")
	boot.Set("tag", tag+"-bootstrap")
	boot.Set("server", strings.TrimSpace(dns.Bootstrap))
	return []*OrderedMap{main, boot}
}

// simpleDNSURL 对应上游 l0:udp:// / tcp:// 且主机必须是 IP。
func simpleDNSURL(raw string) (typ, host string, port int, ok bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", 0, false
	}
	switch u.Scheme {
	case "udp", "tcp":
	default:
		return "", "", 0, false
	}
	h := strings.Trim(u.Hostname(), "[]")
	port = 53
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return "", "", 0, false
		}
		port = n
	}
	if !isIPText(h) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", 0, false
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", 0, false
	}
	if port < 1 || port > 65535 {
		return "", "", 0, false
	}
	return u.Scheme, h, port, true
}

// complexDNSURL 对应上游 u0 / c0:tls://(默认 853)或 https://(默认 443)。
func complexDNSURL(raw string) (host string, port int, path, typ string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, "", "", false
	}
	switch u.Scheme {
	case "tls":
		h := strings.Trim(u.Hostname(), "[]")
		if strings.ContainsAny(raw, "?# \t") || !validDNSHost(h) || u.User != nil {
			return "", 0, "", "", false
		}
		if u.Path != "" && u.Path != "/" {
			return "", 0, "", "", false
		}
		port = 853
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil {
				return "", 0, "", "", false
			}
			port = n
		}
		if port < 1 || port > 65535 {
			return "", 0, "", "", false
		}
		return h, port, "", "tls", true
	case "https":
		if u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", 0, "", "", false
		}
		if u.Port() == "0" {
			return "", 0, "", "", false
		}
		h := strings.Trim(u.Hostname(), "[]")
		port = 443
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil {
				return "", 0, "", "", false
			}
			port = n
		}
		p := u.Path
		if p == "" {
			p = "/"
		}
		if u.RawQuery != "" {
			p += "?" + u.RawQuery
		}
		return h, port, p, "https", true
	}
	return "", 0, "", "", false
}

// ---- 共享网络入口(listeners) ----

// buildListeners 对应上游 RE:把档案里启用的共享网络入口写成 Mihomo 的 listeners。
// 需要 TLS 的入口(tuic / hysteria2 / vless+tls)要证书:没给读取方式就报错,免得静默降级成明文。
func buildListeners(servers []map[string]any, d BuildDeps) ([]any, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	needTLS := false
	for _, s := range servers {
		if serverNeedsTLS(s) {
			needTLS = true
			break
		}
	}
	var cert, key string
	if needTLS {
		if d.ReadFile == nil || d.TLSCert == "" || d.TLSKey == "" {
			return nil, errors.New("共享网络入口需要 TLS 证书,但没给证书路径与读取方式")
		}
		c, err := d.ReadFile(d.TLSCert)
		if err != nil {
			return nil, err
		}
		k, err := d.ReadFile(d.TLSKey)
		if err != nil {
			return nil, err
		}
		cert, key = c, k
	}
	out := make([]any, 0, len(servers))
	for _, s := range servers {
		proto := strOf(s["protocol"])
		name := shareName(s)
		item := NewOrdered()
		item.Set("name", name)
		item.Set("type", proto)
		item.Set("listen", "::")
		item.Set("port", s["port"])
		switch proto {
		case "shadowsocks":
			item.Set("cipher", s["method"])
			item.Set("password", s["password"])
			item.Set("udp", true)
		case "vless":
			user := NewOrdered()
			user.Set("uuid", strOf(s["uuid"]))
			item.Set("users", []any{user})
			if serverNeedsTLS(s) {
				item.Set("certificate", cert)
				item.Set("private-key", key)
			} else {
				item.Set("allow-insecure", true)
			}
		case "tuic":
			item.Set("certificate", cert)
			item.Set("private-key", key)
			users := NewOrdered()
			users.Set(strOf(s["uuid"]), strOf(s["password"]))
			item.Set("users", users)
			item.Set("congestion-controller", "bbr")
			item.Set("alpn", []any{"h3"})
		case "hysteria2":
			item.Set("certificate", cert)
			item.Set("private-key", key)
			users := NewOrdered()
			users.Set(name, strOf(s["password"]))
			item.Set("users", users)
			item.Set("alpn", []any{"h3"})
			if obfs := strOf(s["obfs"]); obfs != "" {
				item.Set("obfs", "salamander")
				item.Set("obfs-password", obfs)
			}
		case "mixed":
			item.Set("udp", false)
			users := []any{}
			if u := strOf(s["username"]); u != "" {
				one := NewOrdered()
				one.Set("username", u)
				one.Set("password", strOf(s["password"]))
				users = append(users, one)
			}
			item.Set("users", users)
		default:
			return nil, fmt.Errorf("共享网络入口「%s」的协议无效", name)
		}
		out = append(out, item)
	}
	return out, nil
}

// serverNeedsTLS 是上游 Gm:tuic / hysteria2,以及开了 TLS 的 vless。
func serverNeedsTLS(s map[string]any) bool {
	switch strOf(s["protocol"]) {
	case "tuic", "hysteria2":
		return true
	case "vless":
		return isTrue(s["tls"])
	}
	return false
}

// ---- 节点端口(listeners 的另一来源) ----

// nodePortNameSuffix 是节点端口监听器的名字后缀,避免和共享网络的 share-<id> 撞名。
const nodePortNameSuffix = "_p"

// buildNodePortListeners 把档案 nodePorts 里启用中的条目写成 mihomo 的 listeners。
//
// 与共享网络入口的区别:那些是「对外提供代理」的入口(协议五花八门、可能要证书);
// 这里是「一个节点一个本地端口」,类型只有 mixed/socks/http,靠 proxy 字段把流量直连到该节点。
//
// 安全网:
//   - proxy 指向的节点在当前装配里不存在(订阅刷新后改名、节点被删)时跳过该条并记警告,
//     不让整份配置失败——mihomo 文档明确写 proxy 名字不合法会报错;
//   - 名字与共享网络入口重名、端口与共享网络入口或固定端口冲突时同样跳过并警告。
func buildNodePortListeners(profile map[string]any, model *GroupsModel, share []any, d BuildDeps) ([]any, []string) {
	raw := profile["nodePorts"]
	if raw == nil {
		return nil, nil
	}
	cfg, err := nodeport.Parse(raw)
	if err != nil || !cfg.Enabled {
		// 保存时已经校验过;这里再出事(比如手改档案)就当没开,不阻断部署。
		return nil, nil
	}
	entries := cfg.EnabledEntries()
	if len(entries) == 0 {
		return nil, nil
	}

	// 已占用的端口:共享网络入口 + 本机固定端口。冲突就跳过,让内核能起来。
	taken := map[int]string{}
	for _, item := range share {
		m, ok := item.(*OrderedMap)
		if !ok {
			continue
		}
		if p, has := m.Get("port"); has {
			if n, ok := toIntAny(p); ok {
				taken[n] = "共享网络入口"
			}
		}
	}
	for p, use := range reservedPorts() {
		taken[p] = use
	}

	// 节点名 → 是否在当前装配里。model.Targets 是出站别名表,节点名直接在 nodes 里。
	known := map[string]bool{}
	if model != nil {
		for name := range model.Targets {
			known[name] = true
		}
	}
	for _, e := range entries {
		known[e.Tag] = known[e.Tag] || false
	}

	var out []any
	var warnings []string
	usedName := map[string]bool{}
	for _, e := range entries {
		name := e.Tag + nodePortNameSuffix
		if usedName[name] {
			warnings = append(warnings, "节点端口:"+e.Tag+" 的监听器名字重复,已跳过")
			continue
		}
		if use, bad := taken[e.Port]; bad {
			warnings = append(warnings, fmt.Sprintf("节点端口:%s 的端口 %d 与%s冲突,已跳过", e.Tag, e.Port, use))
			continue
		}
		if !nodeInModel(model, e.Tag) {
			warnings = append(warnings, fmt.Sprintf("节点端口:%s 在当前节点列表里找不到(可能已改名或被删),已跳过", e.Tag))
			continue
		}
		item := NewOrdered()
		item.Set("name", name)
		item.Set("type", cfg.Type)
		item.Set("listen", cfg.Listen)
		item.Set("port", e.Port)
		item.Set("udp", cfg.UDP)
		item.Set("proxy", e.Tag)
		if len(cfg.Users) > 0 {
			users := make([]any, 0, len(cfg.Users))
			for _, u := range cfg.Users {
				one := NewOrdered()
				one.Set("username", u.Username)
				one.Set("password", u.Password)
				users = append(users, one)
			}
			item.Set("users", users)
		}
		out = append(out, item)
		usedName[name] = true
		taken[e.Port] = "节点端口:" + e.Tag
	}
	return out, warnings
}

// nodeInModel 判断节点名是不是本次装配里真实存在的出站。
// model.Proxies 是已经生成好的 mihomo proxies 列表,每一项的 name 就是节点 tag。
// 元素类型是 map[string]any(不是 *OrderedMap)——两种都兼容,免得上游换了容器类型就静默失效。
func nodeInModel(model *GroupsModel, tag string) bool {
	if model == nil {
		return false
	}
	for _, item := range model.Proxies {
		switch m := item.(type) {
		case *OrderedMap:
			if v, has := m.Get("name"); has && strOf(v) == tag {
				return true
			}
		case map[string]any:
			if strOf(m["name"]) == tag {
				return true
			}
		}
	}
	return false
}

// reservedPorts 是本机固定端口 → 用途。与 core/internal/config/consts.go、
// mihomo 的 DNS 段常量保持一致;节点端口不能占这些。
func reservedPorts() map[int]string {
	return map[int]string{
		53:   "DNS",
		3036: "面板后端",
		7853: "DNS 入站",
		7854: "DNS 重写",
		7855: "白名单终端 DNS",
		7891: "面板/内核混合入站",
		9095: "内核控制接口",
	}
}

// toIntAny 把 OrderedMap 里取出的数字转 int。
func toIntAny(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), n == float64(int(n))
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}

// enabledChainDNS 取启用的链式代理名 → 可用的自定义 DNS(与 core PlanClientDNS 原先的继承口径一致,
// 511 mihomo 的终端 DNS 实测仍会继承;sing-box 不继承,见 core/internal/config/clientdns.go)。
func enabledChainDNS(list any) map[string]*RouteDNS {
	out := map[string]*RouteDNS{}
	arr, _ := list.([]any)
	for _, it := range arr {
		m, ok := it.(map[string]any)
		if !ok || m == nil {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		name := strings.TrimSpace(stringOf(m["name"]))
		if name == "" {
			continue
		}
		if d, ok := routeDNS(m["dns"]); ok {
			out[name] = d
		}
	}
	return out
}
