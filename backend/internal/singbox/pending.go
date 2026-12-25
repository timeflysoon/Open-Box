package singbox

// 「待重启」判断:配置已经改了、内核还跑着旧配置(服务状态的 pendingRestart)。
//
// 自己的设计,依据前端 OpenboxServiceStatus.pendingRestart 的类型和 composables/kernelService.ts 的用法
// (原因取 nodes / dns / route / inbounds / system 五个键,内核在运行且 pending 为真才提示),没有参照上游。
//
// 做法:每次部署成功时,把「生成这份配置用到的输入」按原因分组各算一个指纹,存进 applied-config;
// 服务状态按同样的办法现算一份,和存着的比,不一样的原因就是待重启的原因。只读已存的数据,
// 不调用 core、不联网、不碰系统,所以前端每 10 秒轮询也不贵。
//
// 约定:
//   - 没有记录(从没通过本后端部署成功过,或指纹没算出来)= 不判断,不猜「有改动」;
//   - 指纹在生成配置之前取:取完到生成之间用户又改了东西,宁可多报一次待重启(再部署一次就清掉),也不漏报;
//   - 回滚、校验失败的部署不更新记录(内核跑的还是旧配置,记录也还是旧配置的);
//   - 本机输入(/etc/resolv.conf、局域网网段)不进指纹:它们会自己变,不是用户的改动,报出来只会让提示莫名出现;
//   - 规则集链接的远端内容、DNS 过滤名单的内容也不进指纹:前者由「立即更新」自己报 needsRestart,
//     后者只在「应用」时变,应用本身就会部署;但「过滤是否已按当前设置应用」进指纹(见 FilterKey)。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// 待重启的原因。取值就是前端 RESTART_REASON_KEYS 的键,不能改。
const (
	ReasonNodes    = "nodes"    // 节点、节点组、链式代理、测速地址
	ReasonDNS      = "dns"      // DNS 设置、地区、IPv6、域名过滤是否生效
	ReasonRoute    = "route"    // 分流规则、终端分流、直连旁路、屏蔽 QUIC
	ReasonInbounds = "inbounds" // 共享网络服务器(tun 参数归 system,实测 511)
	ReasonSystem   = "system"   // 其它会进配置的档案键
)

// reasonOrder 是原因在响应里的固定顺序（与 526 实测一致:dns 在 nodes 前）。
var reasonOrder = []string{ReasonDNS, ReasonNodes, ReasonRoute, ReasonInbounds, ReasonSystem}

// 待重启的明细码(对齐上游 v0.1.486 面板的 pendingRestart.details,取值就是前端 RESTART_DETAIL_KEYS 的键,不能改)。
// 明细比原因细:同一个原因(例如 dns)下,改了 DNS 劫持方式、改了 FakeIP 设置是两条。
// **推断点 / 待维护者复核**:上游服务端闭源,明细码与档案键的对应关系是按各码的中文文案自己定的,见 detailParts。
const (
	DetailDNSMode            = "dns_mode"
	DetailDNSListen53        = "dns_listen_53"
	DetailDNSFakeIP          = "dns_fakeip"
	DetailDNSUpstreams       = "dns_upstreams"
	DetailDNSDomainUpstreams = "dns_domain_upstreams"
	DetailDNSRewrite         = "dns_rewrite"
	DetailDNSFilter          = "dns_filter"
	DetailDNSNodeResolver    = "dns_node_resolver"
	DetailRoutingPolicies    = "routing_policies"
	DetailRoutingRuleLists   = "routing_rule_lists" // 目前不产出:规则集链接的远端内容不进指纹(见文件头),留给「立即更新」的 needsRestart
	DetailDirectBypass       = "direct_bypass"
	DetailRejectQUIC         = "reject_quic"
	DetailClientRoutes       = "client_routes"
	DetailTunSettings        = "tun_settings"
	DetailIPv6Settings       = "ipv6_settings"
	DetailBypassPorts        = "bypass_ports"
	DetailMihomoSniffPorts   = "mihomo_sniff_ports" // 目前不产出:mihomoTlsSniffPorts 仍在 profileKeyIgnored(指纹不知道在跑哪个内核)
	DetailSharedServers      = "shared_servers"
	DetailChainProxies       = "chain_proxies"
	DetailNodesAndGroups     = "nodes_and_groups"
	DetailLegacyDeploy       = "legacy_deploy" // 上次部署记录里没有明细指纹(旧版本写的),只知道原因、不知道改了什么
)

// detailOrder 是明细在响应里的固定顺序(与前端 RESTART_DETAIL_KEYS 的顺序一致)。
var detailOrder = []string{
	DetailDNSMode, DetailDNSListen53, DetailDNSFakeIP, DetailDNSUpstreams, DetailDNSDomainUpstreams,
	DetailDNSRewrite, DetailDNSFilter, DetailDNSNodeResolver, DetailRoutingPolicies, DetailRoutingRuleLists,
	DetailDirectBypass, DetailRejectQUIC, DetailClientRoutes, DetailTunSettings, DetailIPv6Settings,
	DetailBypassPorts, DetailMihomoSniffPorts, DetailSharedServers, DetailChainProxies, DetailNodesAndGroups,
}

// 511 的「需要重新部署」分类(实测 .5 的 PUT /api/openbox/profile 响应 applied):
// 改动落在基础设施上时 511 不做在线热更新,回 ok:false + reason + message,等用户重新部署。
// reason / 文案取自 511 面板二进制(kernel.(*Manager).applyMihomoHotConfig 引用的三条,
// 以及 applyHotOutbounds 引用的那条节点专用 DNS)。
const (
	InfraReasonDNS   = "dns-infrastructure"
	InfraReasonEntry = "entry-infrastructure"

	infraMsgDNSMode  = "DNS 接管方式变化需要重新部署"
	infraMsgDNSBasic = "DNS 监听或基础设置变化需要重新部署"
	infraMsgNodeDNS  = "新增或变更的节点专用 DNS 需要重启内核后生效"
	infraMsgEntry    = "TUN、监听或系统入口变化需要重新部署"
)

// InfraChange 把待重启明细归到 511 的基础设施类:是的话返回 applied 的 reason 与 message,不是返回空。
// 顺序按 511 的语义:dns_mode 单独一条;节点专用 DNS 单独一条;其余 dns 基础设置一条;tun / 监听 / 入口一条。
func InfraChange(details []string) (reason, message string) {
	has := func(code string) bool {
		for _, d := range details {
			if d == code {
				return true
			}
		}
		return false
	}
	// 511 实测(.5):DNS 上游类改动(proxy / proxyProtocol / directProtocol / region / domainUpstreams /
	// rewrite / fakeIpFilter)与 bypassPorts 在 mihomo 整份 reload 里能直接生效,不拦;会拦的只有
	// 接管方式(mode)、节点专用 DNS、TUN / 共享服务器,以及 FakeIP/监听 53/DNS 过滤这些 DNS 基础设置。
	// 入口类(TUN / 共享服务器)与 DNS 基础设置一起改时 511 报入口类(X3/Y2/Y3 实测)。
	switch {
	case has(DetailDNSMode):
		return InfraReasonDNS, infraMsgDNSMode
	case has(DetailDNSNodeResolver):
		return InfraReasonDNS, infraMsgNodeDNS
	case has(DetailTunSettings), has(DetailSharedServers):
		return InfraReasonEntry, infraMsgEntry
	case has(DetailDNSListen53), has(DetailDNSFakeIP), has(DetailDNSFilter):
		return InfraReasonDNS, infraMsgDNSBasic
	}
	return "", ""
}

// InfraReasons 是基础设施类挡下时 511 的 pendingRestart.reasons(实测 .5):
//   - dns.mode / 节点专用 DNS / DNS 基础设置 → ["dns"];
//   - 入口类里改了共享服务器 → ["inbounds"](压过 tun:Y1/Y3 实测,即使 tun 也改了);
//   - 只有 tun → ["system"];
//   - bypassPorts 单独不会挡;与其它入口项一起时也不单独贡献原因(X5 实测)。
func InfraReasons(details []string) []string {
	has := func(code string) bool {
		for _, d := range details {
			if d == code {
				return true
			}
		}
		return false
	}
	switch {
	case has(DetailDNSMode), has(DetailDNSNodeResolver):
		return []string{ReasonDNS}
	case has(DetailSharedServers):
		return []string{ReasonInbounds}
	case has(DetailTunSettings):
		return []string{ReasonSystem}
	case has(DetailDNSListen53), has(DetailDNSFakeIP), has(DetailDNSFilter):
		return []string{ReasonDNS}
	}
	return nil
}

// InfraChangeEarly 是 511 在生成配置之前就拦住的那一类:只有 DNS 接管方式(dns.mode)变化。
// 511 实测(.5):dns.mode 和坏链一起改时报 dns-infrastructure(压过 generate);tun / bypassPorts /
// servers / DNS 基础设置和坏链一起改时报 generate 坏链失败(见 InfraChange 的调用顺序)。
func InfraChangeEarly(details []string) (reason, message string) {
	for _, d := range details {
		if d == DetailDNSMode {
			return InfraReasonDNS, infraMsgDNSMode
		}
	}
	return "", ""
}

// ProfileKeyAffectsConfig 报告档案顶层键会不会影响配置(进待重启指纹)。
// 被忽略的键(updates / traffic / shareRegions …)不算 —— 511 对只改这类键的 PUT 不回 applied。
func ProfileKeyAffectsConfig(key string) bool {
	_, ignored := profileReason(key)
	return !ignored
}

// detailKeyPrefix 是明细指纹在 Fingerprint 里的键前缀(和原因的键放在同一张表里,落盘格式不变、旧记录照常读)。
const detailKeyPrefix = "d:"

// detailSchemeVersion 是待重启指纹(原因分桶 + 明细分组)口径的版本。口径一变就 +1:
// 旧版本写的记录哈希分桶不同、比不出来 —— Pending 见到版本更低的记录直接当「没有待重启」(不冒假提示),
// 启动时 AdoptBaseline 会把现状重记为基线(带当前版本),之后照常比。
// v2: dns.split 同时归进 dns_fakeip 与 dns_upstreams 两组(511 实测 details 两项都报);
//
//	tun 的原因从 inbounds 改成 system(511 实测 reasons 是 ["system"])。
//
// v3: profile.routing 的哈希改用 core routingFingerprint(忽略 default/fallbackDefault/notes),
//
//	旧记录在 AdoptBaseline 时按当前口径重记。
//
// v4: 指纹带上当前启用订阅的节点专用 DNS 解析器集合元数据;应用记录的集合视为内核进程里仍保留的
// 解析器,只有当前需要集合不是它子集时才报新增/变更。v3 旧记录启动时经 AdoptBaseline 重记。
const detailSchemeVersion = 4

// profileKeyReason:档案键 → 原因。依据是 core 实际读取的键(core/internal/config 里 jsx.Get(profile, …))
// 加上后端自己读的 chainProxies。没列出的键一律归「系统」(见 profileReason)。
// 进内核前放行的端口(bypassPorts / bypassPortsWhitelist / bypassPortsMode)故意不列:上游的提示里它们
// 显示为「系统设置」,这里保持一致,走默认的「系统」归类。
var profileKeyReason = map[string]string{
	"testUrl": ReasonNodes, "directTestUrl": ReasonNodes, "testExpectedStatus": ReasonNodes, "chainProxies": ReasonNodes,
	"nodeScoreWeights": ReasonNodes, // core 把它写进开着带宽择优的 urltest / loadbalance 的 node_score_weights
	"dns":              ReasonDNS, "region": ReasonDNS, "ipv6": ReasonDNS, "ipv6Proxy": ReasonDNS,
	"routing": ReasonRoute, "clientRoutes": ReasonRoute, "directBypass": ReasonRoute, "directForNodes": ReasonRoute,
	"rejectQuic": ReasonRoute,
	"servers":    ReasonInbounds,
	"tun":        ReasonSystem, // 511 实测:tun 改动 pendingRestart.reasons 是 ["system"],不是 inbounds
}

// profileKeyIgnored:确定不会进 sing-box 配置的档案键。改它们不该提示重启。
// updates 是自动更新计划,traffic 是流量保留月数,shareRegions / serverInfo 是给手机 App 的,clashApiSecret 是后端自己加的,bandwidth 是测速参数(只在后端调度,不进配置;节点组自己的 bandwidth 开关在 userGroups 里,归「节点」),mihomoTlsSniffPorts 只有 Mihomo 的配置会用(sing-box 配置不读它;core 生成 Mihomo 配置那一步做完后改成归「系统」,见 STATUS.md 双内核第 3 步)。
// directForNodes 读「订阅和节点站点直连」的总开关(档案里没写就是开着,与 core 的默认一致)。
func directForNodes(profile map[string]any) bool {
	if v, ok := profile["directForNodes"].(bool); ok {
		return v
	}
	return true
}

// subFingerprint 把一条订阅缩成指纹用的样子。
//
// 「订阅和节点站点直连」关着时,订阅地址 / 节点服务器不进配置的任何一段(直连规则集都不生成),
// 改它们不该提示重启 —— 上游的待重启比的是配置文件本身,这种改动在那里根本比不出来。
// 开着时相反:地址变了要么换出站、要么重写直连规则集,两样都由在线更新收掉(见 hotapply)。
func subFingerprint(r subs.Record, direct bool) subInput {
	// 粘贴来源没有官网/订阅链接:直连开关与 proxyOutbound 不影响内核配置,不进指纹。
	hasSource := strings.TrimSpace(r.URL) != "" || len(r.URLs) > 0 || len(r.URLEntries) > 0 || r.Account != nil
	if !hasSource {
		return subInput{ID: r.ID, Name: r.Name, NodeDNS: r.NodeDNS}
	}
	proxy := ""
	websiteOff := r.Account != nil && r.DirectWebsite != nil && !*r.DirectWebsite
	subOff := r.DirectSubscription != nil && !*r.DirectSubscription
	if r.ProxyOutbound != "" && (websiteOff || subOff) {
		proxy = r.ProxyOutbound
	}
	if !direct {
		return subInput{ID: r.ID, Name: r.Name, NodeDNS: r.NodeDNS, ProxyOutbound: proxy}
	}
	return subInput{ID: r.ID, Name: r.Name, URL: r.URL, URLs: r.URLs, NodeDNS: r.NodeDNS,
		URLEntries: r.URLEntries, DirectWebsite: r.DirectWebsite,
		DirectSubscription: r.DirectSubscription, DirectNodes: r.DirectNodes, ProxyOutbound: proxy}
}

var profileKeyIgnored = map[string]bool{
	"updates": true, "autoRestart": true, "traffic": true, "shareRegions": true, "serverInfo": true, "clashApiSecret": true, "bandwidth": true, "mihomoTlsSniffPorts": true,
	// unlockSchedule 只在后端调度器里用,不进内核配置,改它不该提示重启。
	"unlockSchedule": true,
}

func profileReason(key string) (reason string, ignored bool) {
	if profileKeyIgnored[key] {
		return "", true
	}
	if r, ok := profileKeyReason[key]; ok {
		return r, false
	}
	return ReasonSystem, false
}

// Fingerprint:原因 → 这一组输入的指纹(十六进制)。
type Fingerprint map[string]string

// FingerprintInput 是生成配置用到的输入(与 Generator.BuildWith 读的一致)。
type FingerprintInput struct {
	Profile map[string]any
	Groups  []any
	Subs    []subs.Record      // 全部订阅;只有启用的参与
	Nodes   []subs.CatalogNode // 已启用订阅的节点
	// FilterKey 非空 = 域名过滤已按当前设置应用、会写进配置(启用且产物就绪);空 = 配置里没有过滤。
	FilterKey string
}

// subInput 是订阅里会影响配置的字段(id / 名字 / 是否启用 / 地址 / 节点 DNS)。
// 用量、更新时间、节点数等刷新一次就变的字段不算,否则每次刷新订阅都会提示重启。
type subInput struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	URL     string         `json:"url"`
	URLs    []string       `json:"urls,omitempty"`
	NodeDNS map[string]any `json:"nodeDns"`
	// 下面三个影响「订阅和节点站点直连」的主机集合
	URLEntries         []subs.URLEntry `json:"urlEntries,omitempty"`
	DirectWebsite      *bool           `json:"directWebsite,omitempty"`
	DirectSubscription *bool           `json:"directSubscription,omitempty"`
	DirectNodes        *bool           `json:"directNodes,omitempty"`
	// ProxyOutbound 影响关闭直连的订阅域名走哪个代理出口(512)。
	ProxyOutbound string `json:"proxyOutbound,omitempty"`
}

// ComputeFingerprint 按原因分组算指纹。同样的输入永远得到同样的结果(map 键由 encoding/json 排序)。
func ComputeFingerprint(in FingerprintInput) Fingerprint {
	parts := make(map[string]map[string]any, len(reasonOrder))
	for _, r := range reasonOrder {
		parts[r] = map[string]any{}
	}
	for k, v := range in.Profile {
		r, ignored := profileReason(k)
		if ignored {
			continue
		}
		if k == "dns" {
			// core 只读 dns.filter.enabled,而且过滤是否生效要看产物是否就绪(下面的 filter),
			// 所以名单名字、自动更新计划这些 dns.filter 里的东西不参与
			v = withoutKey(v, "filter")
		}
		parts[r]["profile."+k] = v
	}
	parts[ReasonNodes]["groups"] = in.Groups
	directNodes := directForNodes(in.Profile)
	var subList []subInput
	for _, r := range in.Subs {
		if r.Enabled {
			subList = append(subList, subFingerprint(r, directNodes))
		}
	}
	parts[ReasonNodes]["subscriptions"] = subList
	type nodeInput struct {
		Subscription string `json:"subscription"`
		Node         any    `json:"node"`
	}
	nodes := make([]nodeInput, 0, len(in.Nodes))
	for _, n := range in.Nodes {
		nodes = append(nodes, nodeInput{Subscription: n.SubscriptionID, Node: n.Node})
	}
	parts[ReasonNodes]["nodes"] = nodes
	parts[ReasonDNS]["filter"] = in.FilterKey

	fp := make(Fingerprint, len(parts))
	for r, p := range parts {
		fp[r] = hashOf(p)
	}
	return fp
}

func withoutKey(v any, key string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		if k != key {
			out[k] = x
		}
	}
	return out
}

func hashOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		// 输入都来自 JSON,正常不会失败;万一失败也要给一个确定的值,不能让整个判断报废
		b = []byte(fmt.Sprintf("%#v", v))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// detailParts 把同样的输入再按明细码分一遍组。只是「怎么分」不同,输入的范围与 ComputeFingerprint 完全一样
// (被忽略的档案键、不进指纹的本机输入这里也都不看),所以「有明细变了」必然伴随「有原因变了」。
//
// 对应关系(推断,上游闭源):
//   - dns.mode → dns_mode;dns.listen53 → dns_listen_53;dns.fakeIpForProxy / fakeIpRange / fakeIpFilter → dns_fakeip;
//     dns.domainUpstreams → dns_domain_upstreams;dns.rewrite → dns_rewrite;dns 里其余的键
//     (direct* / proxy* / split / region 以及将来新增的)和顶层 region → dns_upstreams;
//   - 域名过滤「是否已按当前设置应用」→ dns_filter;各订阅的 nodeDns → dns_node_resolver;
//   - routing → routing_policies;clientRoutes → client_routes;directBypass / directForNodes → direct_bypass;rejectQuic → reject_quic;
//   - tun → tun_settings;ipv6 / ipv6Proxy → ipv6_settings;bypassPorts / bypassPortsWhitelist / bypassPortsMode → bypass_ports;
//   - servers → shared_servers;chainProxies → chain_proxies;
//   - 节点组、订阅(不含 nodeDns)、节点、测速地址与期望状态码、节点评分权重 → nodes_and_groups;
//   - 其余落在「系统」的键没有对应的明细码:只有原因,前端按原因显示。
func detailParts(in FingerprintInput) map[string]map[string]any {
	parts := make(map[string]map[string]any, len(detailOrder))
	for _, c := range detailOrder {
		parts[c] = map[string]any{}
	}
	put := func(code, key string, v any) { parts[code][key] = v }
	for k, v := range in.Profile {
		if _, ignored := profileReason(k); ignored {
			continue
		}
		switch k {
		case "dns":
			m, ok := v.(map[string]any)
			if !ok {
				put(DetailDNSUpstreams, "dns", v)
				continue
			}
			for dk, dv := range m {
				switch dk {
				case "filter":
					// 与 ComputeFingerprint 一致:只看 FilterKey(见下)
				case "mode":
					put(DetailDNSMode, dk, dv)
				case "listen53":
					put(DetailDNSListen53, dk, dv)
				case "fakeIpForProxy", "fakeIpRange":
					put(DetailDNSFakeIP, dk, dv)
				case "fakeIpFilter":
					// 511 实测(.5):fakeIpFilter 变动明细归 dns_upstreams(不是 dns_fakeip),且能热更新
					put(DetailDNSUpstreams, dk, dv)
				case "split":
					// 511 实测:改 dns.split → details 同时报 dns_fakeip 与 dns_upstreams
					put(DetailDNSFakeIP, dk, dv)
					put(DetailDNSUpstreams, dk, dv)
				case "domainUpstreams":
					put(DetailDNSDomainUpstreams, dk, dv)
				case "rewrite":
					put(DetailDNSRewrite, dk, dv)
				default:
					put(DetailDNSUpstreams, dk, dv)
				}
			}
		case "region":
			put(DetailDNSUpstreams, "profile.region", v)
		case "routing":
			put(DetailRoutingPolicies, k, v)
		case "clientRoutes":
			put(DetailClientRoutes, k, v)
		case "directBypass", "directForNodes":
			put(DetailDirectBypass, k, v)
		case "rejectQuic":
			put(DetailRejectQUIC, k, v)
		case "tun":
			put(DetailTunSettings, k, v)
		case "ipv6", "ipv6Proxy":
			put(DetailIPv6Settings, k, v)
		case "bypassPorts", "bypassPortsWhitelist", "bypassPortsMode":
			put(DetailBypassPorts, k, v)
		case "servers":
			put(DetailSharedServers, k, v)
		case "chainProxies":
			put(DetailChainProxies, k, v)
		case "testUrl", "directTestUrl", "testExpectedStatus", "nodeScoreWeights":
			put(DetailNodesAndGroups, "profile."+k, v)
		}
	}
	put(DetailDNSFilter, "filter", in.FilterKey)
	put(DetailNodesAndGroups, "groups", in.Groups)
	type resolver struct {
		ID      string         `json:"id"`
		NodeDNS map[string]any `json:"nodeDns"`
	}
	var resolvers []resolver
	var subList []subInput
	for _, r := range in.Subs {
		if !r.Enabled {
			continue
		}
		resolvers = append(resolvers, resolver{ID: r.ID, NodeDNS: r.NodeDNS})
		// 526 实测:节点专用 DNS 变更同时影响出站(domain_resolver)与 dns.servers,
		// 明细同时报 dns_node_resolver 与 nodes_and_groups。
		subList = append(subList, subFingerprint(r, directForNodes(in.Profile)))
	}
	put(DetailDNSNodeResolver, "resolvers", resolvers)
	put(DetailNodesAndGroups, "subscriptions", subList)
	type nodeInput struct {
		Subscription string `json:"subscription"`
		Node         any    `json:"node"`
	}
	nodes := make([]nodeInput, 0, len(in.Nodes))
	for _, n := range in.Nodes {
		nodes = append(nodes, nodeInput{Subscription: n.SubscriptionID, Node: n.Node})
	}
	put(DetailNodesAndGroups, "nodes", nodes)
	return parts
}

// ComputeDetailFingerprint 按明细码分组算指纹,键带 detailKeyPrefix,可以直接并进 ComputeFingerprint 的结果。
func ComputeDetailFingerprint(in FingerprintInput) Fingerprint {
	parts := detailParts(in)
	fp := make(Fingerprint, len(parts))
	for c, p := range parts {
		fp[detailKeyPrefix+c] = hashOf(p)
	}
	return fp
}

// profileWithRoutingFingerprint 把 profile.routing 换成 core 的规范化分流指纹:
// routingFingerprint 会丢掉 default / fallbackDefault / notes / note(代理页每次切线路都会写回选择),
// 所以只改默认出口不会触发 route 待重启;分流规则本身变了指纹仍会变。
func profileWithRoutingFingerprint(ctx context.Context, prof map[string]any, fn func(context.Context, any) (string, error)) map[string]any {
	if fn == nil || prof == nil {
		return prof
	}
	routing, has := prof["routing"]
	if !has {
		return prof
	}
	fp, err := fn(ctx, routing)
	if err != nil || fp == "" {
		return prof
	}
	cp := make(map[string]any, len(prof))
	for k, v := range prof {
		cp[k] = v
	}
	cp["routing"] = map[string]any{"fingerprint": fp}
	return cp
}

// Fingerprint 按当前已保存的数据算一份指纹。只读(分流指纹由注入的回调向 core 计算)。
func (g *Generator) Fingerprint(ctx context.Context) (Fingerprint, error) {
	prof, err := g.profiles.Get(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := g.groups.Groups(ctx)
	if err != nil {
		return nil, err
	}
	recs, cnodes, err := g.cat.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	// 与 BuildWith 一致:开了过滤、而且产物就绪(按当前设置应用过)才会写进配置
	prof = profileWithRoutingFingerprint(ctx, prof, g.sys.RoutingFingerprint)
	in := FingerprintInput{Profile: prof, Groups: groups, Subs: recs, Nodes: cnodes}
	if dnsFilterEnabled(prof) && g.filter != nil {
		_, key, _, ready, err := g.filter.CoreArtifact(ctx, prof)
		if err != nil {
			return nil, fmt.Errorf("读取域名过滤状态失败: %w", err)
		}
		if ready {
			in.FilterKey = key
		}
	}
	fp := ComputeFingerprint(in)
	for k, v := range ComputeDetailFingerprint(in) {
		fp[k] = v
	}
	fp[nodeDNSResolversKey] = nodeDNSMetaValue(in)
	return fp, nil
}

// ---------- 记录与比对 ----------

const fileApplied = "applied-config"

type appliedFile struct {
	Fingerprint   Fingerprint `json:"fingerprint"`
	At            int64       `json:"at"`                      // 毫秒,仅供人看
	DetailVersion int         `json:"detailVersion,omitempty"` // 明细指纹分组口径的版本,见 detailSchemeVersion
}

// FingerprintSource 提供当前输入的指纹(*Generator 满足)。
type FingerprintSource interface {
	Fingerprint(ctx context.Context) (Fingerprint, error)
}

// PendingRestart 对应前端的 pendingRestart。Reasons / Details 永远是数组(不是 null),按固定顺序。
// Details 是更细的明细码(见 detailOrder):空数组 = 判断不出具体改了什么,前端回退到按 Reasons 显示。
type PendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
	Details []string `json:"details"`
}

// Applied 记「上次成功部署用的输入指纹」,并和当前的比。
type Applied struct {
	Store  *store.Store
	Source FingerprintSource
	Now    func() time.Time
	// SingBoxActive 报告当前内核是不是 sing-box;节点专用 DNS 退役(停用/删除订阅后旧解析器
	// 留在同进程里)的方向性判断只适用于 sing-box。nil 视为 true。
	SingBoxActive func() bool
}

func (a *Applied) singBoxActive() bool {
	return a.SingBoxActive == nil || a.SingBoxActive()
}

// nodeDNSRetirable 报告当前需要的节点 DNS 解析器是否全部已在部署态保留集合里
// (即只是退役/复用,没有新增或更换解析器)。双方都要带 v4 元数据才成立。
func nodeDNSRetirable(rec, cur Fingerprint) bool {
	retained, okRec := parseNodeDNSMeta(rec[nodeDNSResolversKey])
	current, okCur := parseNodeDNSMeta(cur[nodeDNSResolversKey])
	return okRec && okCur && subsetNodeDNS(current, retained)
}

// Snapshot 取当前输入的指纹(部署在生成配置之前调用)。
func (a *Applied) Snapshot(ctx context.Context) (Fingerprint, error) {
	return a.Source.Fingerprint(ctx)
}

// Record 把一次成功部署用的指纹存下来。fp 为空 = 这次没取到指纹,把旧记录清掉
// (旧记录描述的是更早的配置,留着会报出不存在的改动)。
func (a *Applied) Record(fp Fingerprint) error {
	if len(fp) == 0 {
		return a.Store.Delete(fileApplied)
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	return a.Store.Save(fileApplied, appliedFile{Fingerprint: fp, At: now().UnixMilli(), DetailVersion: detailSchemeVersion})
}

// AdoptBaseline 在进程启动时把当前输入当作「已应用」的基线。
//
// 为什么需要它:自研后端与官方面板(以及手动改配置)都会重启内核并把新配置写进
// mihomo.yaml / config.json,但**只有自研后端的部署器会写 applied-config.json**。
// 于是「官方面板部署过、之后换成自研后端」这种场景下,记录停留在很久以前,
// 一接管就报一堆「有改动要重启内核」,而其实内核跑的已经是最新配置(2026-11-27 真机现象:
// 官方面板时角标 0,换自研后端立刻变 2,对比发现 applied 记录停在 11-26、mihomo.yaml 是 16:15 的)。
//
// 判据:已部署配置文件的修改时间比记录时间**新** => 说明中间有别人部署过,接管现状为基线;
// 记录不存在、或配置文件比记录旧(说明是自研后端自己部署的)时什么都不做。
// deployedFile 为空或文件读不到时也不做(推不出结论就不猜)。
func (a *Applied) AdoptBaseline(ctx context.Context, deployedFile string) (bool, error) {
	if deployedFile == "" {
		return false, nil
	}
	st, err := os.Stat(deployedFile)
	if err != nil {
		return false, nil
	}
	var rec appliedFile
	has, err := a.Store.Load(fileApplied, &rec)
	if err != nil {
		return false, err
	}
	// 没有记录:第一次接管,直接把现状当基线(否则一开始就会报全部改动)
	if !has {
		fp, ferr := a.Source.Fingerprint(ctx)
		if ferr != nil || len(fp) == 0 {
			return false, ferr
		}
		return true, a.Record(fp)
	}
	// 记录是旧口径(明细分组/原因归类版本更低):指纹的哈希分桶都变过,没法和现在的比,
	// 直接把现状重记为基线 —— 否则升级后会冒出一堆假的待重启(见 detailSchemeVersion)。
	if rec.DetailVersion < detailSchemeVersion {
		fp, ferr := a.Source.Fingerprint(ctx)
		if ferr != nil || len(fp) == 0 {
			return false, ferr
		}
		return true, a.Record(fp)
	}
	// 配置文件比记录新 = 中间被外部部署过
	if st.ModTime().UnixMilli() <= rec.At {
		return false, nil
	}
	fp, ferr := a.Source.Fingerprint(ctx)
	if ferr != nil || len(fp) == 0 {
		return false, ferr
	}
	return true, a.Record(fp)
}

// nodesDetailCodes 是「节点」这个原因下的明细码:在线换出站成功之后,这两条也要一起记成已应用,
// 否则原因清掉了、明细还挂在那里(前端按明细说话,会继续提示「节点和节点组」)。
var nodesDetailCodes = []string{DetailNodesAndGroups, DetailChainProxies}

// RecordWhole 把「此刻的全部输入」记为已应用(整份配置热加载之后用,如 mihomo 的 PUT /configs 整份 reload)。
// 没有记录时什么都不做(从没通过本后端部署过,本来就不判断待重启)。
func (a *Applied) RecordWhole(ctx context.Context) error {
	var rec appliedFile
	ok, err := a.Store.Load(fileApplied, &rec)
	if err != nil || !ok {
		return err
	}
	fp, err := a.Source.Fingerprint(ctx)
	if err != nil || len(fp) == 0 {
		return err
	}
	return a.Record(fp)
}

// RecordNodes 只把「节点」这一组记成已应用。
//
// 用在「出站已经在线换进内核、但内核没重启」之后(见 backend/internal/hotapply):内核里的出站
// 此刻就是新的,所以 nodes 这一组不该再提示;而 DNS / 分流 / 入站还是旧配置,那几组必须继续报,
// 所以不能像 Record 那样整份覆盖。
//
// 没有记录时什么都不做(从没通过本后端部署过,本来就不判断待重启)。
// 记录的时间戳跟着更新成现在:在线换出站会重写 config.json(修改时间变新),而 AdoptBaseline
// 把「配置文件比记录新」当成「中间有别人部署过」,不改时间戳的话下次启动会把 DNS / 分流那几组
// 待重启一并当成已应用,提示就丢了。
func (a *Applied) RecordNodes(ctx context.Context) error {
	var rec appliedFile
	ok, err := a.Store.Load(fileApplied, &rec)
	if err != nil || !ok || len(rec.Fingerprint) == 0 {
		return err
	}
	cur, err := a.Source.Fingerprint(ctx)
	if err != nil {
		return err
	}
	if cur[ReasonNodes] == "" {
		// 算不出当前指纹(别的 FingerprintSource):不猜,保持原样
		return nil
	}
	// sing-box:当前需要新增/更换节点专用 DNS 解析器(不在部署态保留集合里)时,
	// 在线换出站根本没把它带进去,不能把 nodes 记成已应用,否则待重启提示会被误清。
	if a.singBoxActive() {
		retained, okRec := parseNodeDNSMeta(rec.Fingerprint[nodeDNSResolversKey])
		current, okCur := parseNodeDNSMeta(cur[nodeDNSResolversKey])
		if okRec && okCur && !subsetNodeDNS(current, retained) {
			return nil
		}
	}
	rec.Fingerprint[ReasonNodes] = cur[ReasonNodes]
	for _, c := range nodesDetailCodes {
		if k := detailKeyPrefix + c; cur[k] != "" {
			rec.Fingerprint[k] = cur[k]
		}
	}
	// sing-box 热换代不重启内核:已退役的节点专用 DNS 服务器仍留在进程里,当前所需解析器
	// 若全部来自部署态保留集合,就把 dns_node_resolver 明细也同步成当前状态;新增/更换解析器
	// 不在子集内,保留旧明细,让待重启/基础设施 gate 继续报。
	if a.singBoxActive() && nodeDNSRetirable(rec.Fingerprint, cur) {
		if k := detailKeyPrefix + DetailDNSNodeResolver; cur[k] != "" {
			rec.Fingerprint[k] = cur[k]
		}
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	rec.At = now().UnixMilli()
	return a.Store.Save(fileApplied, rec)
}

// routeDetailCodes / dnsDetailCodes 是 route / dns 原因下可由规则热换代收掉的明细码。
var (
	routeDetailCodes = []string{
		DetailRoutingPolicies, DetailRoutingRuleLists, DetailDirectBypass, DetailRejectQUIC, DetailClientRoutes,
	}
	dnsDetailCodes = []string{
		DetailDNSMode, DetailDNSListen53, DetailDNSFakeIP, DetailDNSUpstreams, DetailDNSDomainUpstreams,
		DetailDNSRewrite, DetailDNSFilter, DetailDNSNodeResolver,
	}
)

// RecordRuntimeRules 在 sing-box runtime.routeRules / dnsRules 在线生效后,把本次确实换入的
// route / dns 规则相关待重启组与明细记为已应用;其它原因保持原样。
func (a *Applied) RecordRuntimeRules(ctx context.Context, route, dns bool) error {
	if !route && !dns {
		return nil
	}
	var rec appliedFile
	ok, err := a.Store.Load(fileApplied, &rec)
	if err != nil || !ok || len(rec.Fingerprint) == 0 {
		return err
	}
	cur, err := a.Source.Fingerprint(ctx)
	if err != nil || len(cur) == 0 {
		return err
	}
	if route && cur[ReasonRoute] != "" {
		rec.Fingerprint[ReasonRoute] = cur[ReasonRoute]
		for _, c := range routeDetailCodes {
			if k := detailKeyPrefix + c; cur[k] != "" {
				rec.Fingerprint[k] = cur[k]
			}
		}
	}
	if dns && cur[ReasonDNS] != "" {
		rec.Fingerprint[ReasonDNS] = cur[ReasonDNS]
		for _, c := range dnsDetailCodes {
			if k := detailKeyPrefix + c; cur[k] != "" {
				rec.Fingerprint[k] = cur[k]
			}
		}
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	rec.At = now().UnixMilli()
	return a.Store.Save(fileApplied, rec)
}

// RecordEntry 把「入口旁路在线应用」覆盖的系统明细(目前是 bypass_ports)记为已应用。
// 只有本次变化的明细码全部落在 codes 里时才更新 ReasonSystem 与对应明细键;同时还改了
// 其它未在线应用的键时保持原记录,让待重启提示照常保留。
func (a *Applied) RecordEntry(ctx context.Context, codes ...string) error {
	var rec appliedFile
	ok, err := a.Store.Load(fileApplied, &rec)
	if err != nil || !ok || len(rec.Fingerprint) == 0 {
		return err
	}
	cur, err := a.Source.Fingerprint(ctx)
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, c := range codes {
		allowed[c] = true
	}
	var changed []string
	for _, c := range detailOrder {
		k := detailKeyPrefix + c
		if rec.Fingerprint[k] != cur[k] {
			changed = append(changed, c)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	for _, c := range changed {
		if !allowed[c] {
			return nil
		}
	}
	rec.Fingerprint[ReasonSystem] = cur[ReasonSystem]
	for _, c := range changed {
		k := detailKeyPrefix + c
		rec.Fingerprint[k] = cur[k]
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	rec.At = now().UnixMilli()
	return a.Store.Save(fileApplied, rec)
}

// Pending 比较存着的记录和当前输入。没有记录就是「没有」,读不到记录或算不出当前指纹返回错误(调用方当作没有)。
func (a *Applied) Pending(ctx context.Context) (PendingRestart, error) {
	out := PendingRestart{Reasons: []string{}, Details: []string{}}
	var rec appliedFile
	ok, err := a.Store.Load(fileApplied, &rec)
	if err != nil {
		return out, err
	}
	if !ok || len(rec.Fingerprint) == 0 {
		return out, nil
	}
	// 旧口径的记录(升级前写的,明细分组/原因归类版本更低):指纹的哈希分桶变过,比出来全是假的。
	// 不当成待重启(免得冒假提示);启动时 AdoptBaseline 会把现状重记为基线,之后照常比。
	if rec.DetailVersion < detailSchemeVersion {
		return out, nil
	}
	cur, err := a.Source.Fingerprint(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range reasonOrder {
		if rec.Fingerprint[r] != cur[r] {
			out.Reasons = append(out.Reasons, r)
		}
	}
	out.Pending = len(out.Reasons) > 0
	if out.Pending {
		out.Details = pendingDetails(rec.Fingerprint, cur, a.singBoxActive())
		// 节点专用 DNS 新增/更换在 526 下同时属于 dns 与 nodes 原因(dns 段与出站都变了);
		// 纯退役时明细已被上面的方向性逻辑去掉，不会走到这里。
		if a.singBoxActive() && hasDetailCode(out.Details, DetailDNSNodeResolver) && !hasReason(out.Reasons, ReasonDNS) {
			out.Reasons = append(out.Reasons, ReasonDNS)
			sortReasonOrder(out.Reasons)
		}
	}
	return out, nil
}

func hasDetailCode(details []string, code string) bool {
	for _, d := range details {
		if d == code {
			return true
		}
	}
	return false
}

func hasReason(reasons []string, reason string) bool {
	for _, r := range reasons {
		if r == reason {
			return true
		}
	}
	return false
}

func sortReasonOrder(reasons []string) {
	rank := make(map[string]int, len(reasonOrder))
	for i, r := range reasonOrder {
		rank[r] = i
	}
	for i := 1; i < len(reasons); i++ {
		for j := i; j > 0; j-- {
			a, b := rank[reasons[j-1]], rank[reasons[j]]
			if a <= b {
				break
			}
			reasons[j-1], reasons[j] = reasons[j], reasons[j-1]
		}
	}
}

// pendingDetails 比较两份指纹里的明细。当前指纹带明细、而上次部署的记录里一个明细都没有(旧版本写的),
// 说明只知道原因、不知道具体改了什么:给 legacy_deploy,提示重新部署一次让记录带上明细。
// 当前指纹不带明细(别的 FingerprintSource)就不产出明细,前端回退到原因。
// retireNodeDNS 为真(sing-box)且当前所需节点 DNS 解析器全是部署态保留集合的子集时,
// 退役/复用不报 dns_node_resolver;只有新增或更换才报。
func pendingDetails(rec, cur Fingerprint, retireNodeDNS bool) []string {
	out := []string{}
	hasDetail := func(fp Fingerprint) bool {
		for k := range fp {
			if strings.HasPrefix(k, detailKeyPrefix) {
				return true
			}
		}
		return false
	}
	if !hasDetail(cur) {
		return out
	}
	if !hasDetail(rec) {
		return append(out, DetailLegacyDeploy)
	}
	retired := retireNodeDNS && nodeDNSRetirable(rec, cur)
	for _, c := range detailOrder {
		if rec[detailKeyPrefix+c] == cur[detailKeyPrefix+c] {
			continue
		}
		if c == DetailDNSNodeResolver && retired {
			continue
		}
		out = append(out, c)
	}
	return out
}

// Tracker 是部署用到的记录接口(*Applied 满足)。
type Tracker interface {
	Snapshot(ctx context.Context) (Fingerprint, error)
	Record(fp Fingerprint) error
}

// snapshot 在生成配置之前取指纹;取不到只写日志,这次部署照常进行(部署成功后会清掉旧记录)。
func (d *Deployer) snapshot(ctx context.Context) Fingerprint {
	if d.Track == nil {
		return nil
	}
	fp, err := d.Track.Snapshot(ctx)
	if err != nil {
		slog.Warn("取部署输入指纹失败,这次部署后不判断「待重启」", "error", err)
		return nil
	}
	return fp
}

// recordApplied 在部署成功后存指纹。存失败只写日志,不影响部署结果(系统已经变了,调用方必须拿到真实结果)。
func (d *Deployer) recordApplied(fp Fingerprint) {
	if d.Track == nil {
		return
	}
	if err := d.Track.Record(fp); err != nil {
		slog.Warn("记录部署输入指纹失败,「待重启」的判断可能不准", "error", err)
	}
}
