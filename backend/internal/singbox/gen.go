// Package singbox 负责「生成 sing-box 配置并校验」(M1)。
//
// 生成本身由 openbox-core 的 configDetailed 完成(节点出站、节点组、站点集、DNS、路由、入站……),
// 这里只做装配:把订阅节点池、节点组、档案、链式代理、系统信息按 core 要的形状交给它。
// 校验是 `sing-box check -c <文件>`。本包不启停 sing-box,也不改系统(见 DESIGN「变更安全」)。
package singbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

const fileRuntime = "runtime" // {"clashApiSecret": "..."}

// ErrCoreUnavailable:openbox-core 不可用。
var ErrCoreUnavailable = errors.New("openbox-core 不可用,无法生成配置")

// ErrDNSFilterNotReady:档案开了域名过滤,但当前设置还没应用出对应的名单产物(511 实测的 500 文案)。
var ErrDNSFilterNotReady = errors.New("域名过滤名单尚未准备好,请更新名单后应用 DNS 设置")

// Caller 是用到的核心调用(*core.Client 满足)。
type Caller interface {
	CallInto(ctx context.Context, method string, args []any, out any, opts ...core.CallOption) error
}

// Profiles 读取完整档案;Groups 读取节点组;Catalog 读取订阅与节点。
type (
	Profiles interface {
		Get(ctx context.Context) (map[string]any, error)
	}
	Groups interface {
		Groups(ctx context.Context) ([]any, error)
	}
	Catalog interface {
		Catalog(ctx context.Context) ([]subs.Record, []subs.CatalogNode, error)
	}
)

// System 提供和这台机器有关的输入;测试里换成固定值。
type System struct {
	Resolvers    func() []string          // 系统 DNS(给直连解析用),没有就空
	LocalSubnets func() []string          // 本机局域网网段(tun 排除用)
	LANIfaces    func() ([]string, error) // 局域网口(入口 nft 的 iifname),没有就空
	// DirectAnswerFlag 报告内核的直连应答开关文件是否存在。存在时内核会往 direct_answered4/6
	// 两个集合里写地址,入口 nft 才需要给这些地址写规则。
	DirectAnswerFlag func() bool
	// EntryNft 生成入口旁路 nft 的正文;由 main 注入 mihomo 的实现(两个内核共用同一份,
	// 见 entrynft.go)。nil = 不生成(预览等不落盘的路径)。
	EntryNft EntryNftFunc
	// ResolveDirectCIDRs 在生成前解析节点/订阅域名的直连 IP(CIDR 列表),结果作为 directHostCidrs
	// 交给 core(上游 resolveHostsToCidrs)。nil = 不解析。
	ResolveDirectCIDRs func(ctx context.Context, nodes, subs []any) []string
	// ResolveBypass 把 core 的入口旁路计划解码成「哪些集合能在入口放行、放行哪些网段」。
	// 接上后 BuildWith 会在纯 tun 路径把解析后的结论传回 core 重新装配配置(上游 v0.1.462 的
	// nativeBypassPlan → resolveNativeBypass → dp 两阶段),并直接填好 Built.Bypass;
	// nil = 只按 core 返回的计划生成(旧调用方 / 测试)。
	ResolveBypass func(ctx context.Context, plan any, pools []string) (*entrybypass.EntryBypass, error)
	// RoutingFingerprint 算 core 的 routingFingerprint(忽略 default / fallbackDefault / notes 等
	// 只影响页面选择、不影响分流规则的字段)。接上后待重启指纹用它替代原始 routing,避免
	// 「选择即默认」写回档案默认出口时误报 route 待重启(上游 v0.1.526 同口径)。
	RoutingFingerprint func(ctx context.Context, routing any) (string, error)
}

// Options 是装配用的路径和平台。
type Options struct {
	Platform   string // openwrt / systemd / container,默认 openwrt
	RulesetDir string // 规则集(.srs)目录
	CacheFile  string // sing-box 的 cache.db
	CertPath   string // 共享网络服务端的证书
	KeyPath    string
}

// Generator 生成配置。
type Generator struct {
	core     Caller
	st       *store.Store
	profiles Profiles
	groups   Groups
	cat      Catalog
	sys      System
	opt      Options
	filter   FilterSource
	// selections 返回正在运行的内核里各 selector 组此刻选中的出站({组: 出站});nil / 返回 nil = 按档案默认装配。
	selections func(ctx context.Context) map[string]any
	// unlockTokens 返回解锁账本里每个节点 tag 已通过的平台(用于目标分流解锁派生组 __uf:)。
	unlockTokens func(ctx context.Context) map[string][]string
}

// FilterSource 提供域名过滤的产物(*dnsfilter.Service 满足)。
// enabled 为假:档案里没开过滤,什么都不用传。ready 为假:开了但还没按当前设置应用过,
// 生成配置时当作过滤还没生效(把档案里的 dns.filter.enabled 当作关),
// 免得 core 因为产物对不上而拒绝生成,连带测速、预览都用不了。
type FilterSource interface {
	CoreArtifact(ctx context.Context, prof map[string]any) (artifact map[string]any, key string, enabled, ready bool, err error)
}

// WithFilter 接上域名过滤的产物来源;不接就不传 dnsFilter(档案里开了过滤也当作没生效)。返回 g 方便链式调用。
func (g *Generator) WithFilter(f FilterSource) *Generator {
	g.filter = f
	return g
}

// WithSelections 接上「内核此刻的选择」。生成配置时 core 要知道每个站点集此刻走直连还是走代理,
// 才能把 DNS 解析方向(热切换开关 obflip-*、解析器)和连接方向对齐;不接就按档案里的默认出口算,
// 用户在代理页改过选择之后,DNS 会继续按默认(多半是直连)解析,境外域名拿到被污染的真实地址。
// f 返回 nil(内核没在跑等)时同样退回默认。返回 g 方便链式调用。
func (g *Generator) WithSelections(f func(ctx context.Context) map[string]any) *Generator {
	g.selections = f
	return g
}

// WithUnlockTokens 接上解锁账本 token(tag → 已解锁平台)。nil 时任何带 unlockFilter 的策略都按无匹配处理
// (严格 fail-closed,生成 __uf:block 而不是放行直连)。
func (g *Generator) WithUnlockTokens(f func(ctx context.Context) map[string][]string) *Generator {
	g.unlockTokens = f
	return g
}

// filterOff 返回 p 的副本,其中 dns.filter.enabled 为 false;不改 p。
func filterOff(p map[string]any) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		out[k] = v
	}
	dns, _ := p["dns"].(map[string]any)
	nd := make(map[string]any, len(dns))
	for k, v := range dns {
		nd[k] = v
	}
	f, _ := dns["filter"].(map[string]any)
	nf := make(map[string]any, len(f)+1)
	for k, v := range f {
		nf[k] = v
	}
	nf["enabled"] = false
	nd["filter"] = nf
	out["dns"] = nd
	return out
}

// NewGenerator 创建生成器。core 为 nil 时 Build 返回 ErrCoreUnavailable。
func NewGenerator(c Caller, st *store.Store, p Profiles, g Groups, cat Catalog, sys System, opt Options) *Generator {
	if opt.Platform == "" {
		opt.Platform = "openwrt"
	}
	return &Generator{core: c, st: st, profiles: p, groups: g, cat: cat, sys: sys, opt: opt}
}

// Built 是一次生成的结果。
type Built struct {
	Config        map[string]any `json:"config"`
	DNSRuleOwners any            `json:"dnsRuleOwners"`
	DirectHosts   any            `json:"directHosts"`
	Failover      any            `json:"failover"`
	// Entry 是入口旁路的 nft 正文(落盘到 etc/entry-bypass.nft);空串 = 这份配置不需要。
	Entry string `json:"-"`
	// FlipFlags 是 core 随配置给出的热切换开关状态(开关 tag → 此刻是否不是直连);core 没给(旧版本)时为 nil。
	FlipFlags map[string]bool `json:"flipFlags"`
	// BypassPlan 是 core 算出的入口旁路计划(还想放行哪些站点集、前面哪些规则会抢地址);core 没给(旧版本)时为 nil。
	BypassPlan any `json:"nativeBypassPlan"`
	// FakeIPPools 是此刻生效的 FakeIP 占位池(core 按档案算好;旧版本没有时退回上游的两个固定值)。
	FakeIPPools []string `json:"fakeIpPools"`
	// Builtin 是内置直连 / 拒绝两组的名字(core 算的)。客户端模板要用它给出 bundle 的 directTag
	// (上游 v0.1.462 的 builtinTags(groups).direct 同位物)。
	Builtin BuiltinTags `json:"builtin"`
	// Bypass 是上面那份计划解码、扣完地址之后的结论,由部署流程用随包规则库算出来(Files.ResolveBypass)。
	Bypass        *entrybypass.EntryBypass `json:"-"`
	NodeCount     int                      `json:"-"`
	ProfileSecret string                   `json:"-"`
	// Nodes / Subscriptions 是这次生成用到的节点与订阅(上游 deployConfig 的 nodes / subscriptions):
	// 校验失败时 describeConfigError 用它们把内核的编号报错说成「节点「X」，订阅「Y」」。
	Nodes         []any `json:"-"`
	Subscriptions []any `json:"-"`
	// Profile / Groups / Selections 是这次生成用的输入:部署时算 config.meta.json 的 firstLayer 用,不落盘。
	Profile    map[string]any `json:"-"`
	Groups     []any          `json:"-"`
	Selections map[string]any `json:"-"`
	// PolicyMembers 是兜底 selector 此刻的成员(上游 sing-box config.meta.json 的 dnsPolicyMembers)。
	PolicyMembers []string `json:"-"`
	// FlipNames / FlipBypassCandidates 是 core configDetailed 随配置给出的热切换元数据输入
	// (策略名→obflip-* tag、入口旁路 geoip-* 候选),上游 sing-box config.meta.json 的 flip 段用。
	FlipNames            map[string]string `json:"-"`
	FlipBypassCandidates []string          `json:"-"`
	// LocalSubnets / SystemDNS 是这次生成时交给 core 的本机网段 / 系统 DNS(上游 buildInputs 用)。
	LocalSubnets []string `json:"-"`
	SystemDNS    []string `json:"-"`
	// FirstLayer 是这次部署要写进 config.meta.json 的 firstLayer(除 DNS 转发那 7 个键之外的部分),
	// 由 kernelgen 生成后算好;部署流程在 DNS 接管之后合并写盘。nil = 不算。
	FirstLayer map[string]any `json:"-"`
	// UnlockDerived / PolicyUnlockBindings / UnlockEffectiveHash 写进 config.meta.json 的解锁元数据。
	UnlockDerived        map[string]any
	PolicyUnlockBindings map[string]any
	UnlockEffectiveHash  string
	// ListIssues:规则集链接没处理好的(tag → 原因),只有 ListedBuilder 会填;部署据此把原因写给用户。
	ListIssues     map[string]string `json:"-"`
	rawConfigBytes []byte
}

// JSON 返回配置的紧凑 JSON(给落盘 / 校验用)。
func (b *Built) JSON() ([]byte, error) {
	if b.rawConfigBytes != nil {
		return b.rawConfigBytes, nil
	}
	return json.Marshal(b.Config)
}

// InvalidateRaw 让下次 JSON() 按 Config 重新序列化。部署后处理改过 Config 之后必须调用,
// 否则会写出 core 的原始字节(rawConfigBytes),改动静默丢失。
func (b *Built) InvalidateRaw() { b.rawConfigBytes = nil }

// ClashSecret 取(没有就生成并保存)内核控制接口的密钥。双内核切换的预检与装配也要用它。
func (g *Generator) ClashSecret() (string, error) { return g.clashSecret() }

// clashSecret 取(没有就生成并保存)内核控制接口的密钥:重启之后保持不变,面板才连得上。
func (g *Generator) clashSecret() (string, error) {
	var rt struct {
		ClashAPISecret string `json:"clashApiSecret"`
	}
	err := g.st.Update(fileRuntime, &rt, func() error {
		if rt.ClashAPISecret != "" {
			return nil
		}
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		rt.ClashAPISecret = hex.EncodeToString(b)
		return nil
	})
	return rt.ClashAPISecret, err
}

func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

func nodeJSON(cn subs.CatalogNode) (map[string]any, error) {
	m, err := toMap(cn.Node)
	if err != nil {
		return nil, err
	}
	m["subscriptionId"] = cn.SubscriptionID // 节点 DNS(按订阅配置)靠它找到所属订阅
	return m, nil
}

// chainNodes 把档案里启用的链式代理解析成候选节点:tag = 名字,detour = 上游,chain = true。
// 解析不了的跳过(core 还会再核对上游是否存在 / 成环)。
func filterSingBoxNodeMaps(list []any) []any {
	out := make([]any, 0, len(list))
	for _, n := range list {
		if m, ok := n.(map[string]any); ok && sub.IsMihomoOnlyNodeMap(m) {
			continue
		}
		out = append(out, n)
	}
	return out
}

func chainNodes(profile map[string]any) []any {
	list, _ := profile["chainProxies"].([]any)
	out := []any{}
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		name, _ := m["name"].(string)
		link, _ := m["link"].(string)
		up, _ := m["upstream"].(string)
		name = strings.TrimSpace(name)
		if name == "" || strings.TrimSpace(link) == "" || up == "" {
			continue
		}
		n0, err := sub.ParseChainNode(link)
		if err != nil || n0 == nil {
			continue
		}
		n, err := toMap(*n0)
		if err != nil {
			continue
		}
		n["tag"], n["detour"], n["chain"] = name, up, true
		delete(n, "originalTag")
		delete(n, "regionCode")
		out = append(out, n)
	}
	return out
}

// Override 让一次生成临时换掉一部分输入(测速用),不落盘、不影响已保存的数据。
type Override struct {
	// Nodes 非 nil:只用这些节点(带 subscriptionId),订阅换成 Subs,节点组与档案里的链式代理都不带
	// (核心补内置的直连 / 拒绝)。用于测还没保存的订阅预览。
	Nodes []any
	Subs  []any
	// ExtraChains 额外加上的链式节点(tag / detour / chain 已填好),用于测链式代理编辑框里还没保存的那一份。
	ExtraChains []any
	// RuleLists 非 nil:传给 core 的 ruleLists(规则集链接编出了域名 / IP 哪几份),core 据此决定引用哪几份 .srs。
	// 不传时 core 对每个链接只引用 list-<hash> 一份。
	RuleLists map[string]ListShape
	// ProfilePatch 非 nil:先盖在档案上再交给 core(部署降级用,比如 {"tun": {"autoRedirect": false}})。
	// 只能改标量 / 整块替换,DNS 过滤、节点、订阅这些照常从档案取。
	ProfilePatch map[string]any
}

// PreviewOverride 把一份预览出来的节点(还没保存的订阅)变成 Override。
func PreviewOverride(nodes []sub.Node, nodeDNS map[string]any, name string) (*Override, error) {
	o, _, err := PreviewOverrideTagged(nodes, nodeDNS, name)
	return o, err
}

// PreviewOverrideTagged 与 PreviewOverride 相同,并返回每个节点在临时配置里的实际 tag
// (与传入 nodes 一一对应)。526 起预览测速按「原名 + 同名里的第几个」选节点:同名的节点
// 仍然都放进配置,但配置里的 tag 必须互不相同,否则内核会以「出站名称重复」拒绝生成。
func PreviewOverrideTagged(nodes []sub.Node, nodeDNS map[string]any, name string) (*Override, []string, error) {
	const previewID = "preview"
	o := &Override{Nodes: []any{}, Subs: []any{map[string]any{"id": previewID, "name": name, "enabled": true, "nodeDns": nodeDNS}}}
	tags := make([]string, 0, len(nodes))
	used := make(map[string]bool, len(nodes))
	for i, n := range nodes {
		m, err := nodeJSON(subs.CatalogNode{SubscriptionID: previewID, SubscriptionName: name, Node: n})
		if err != nil {
			return nil, nil, err
		}
		tag, _ := m["tag"].(string)
		if used[tag] {
			base := tag
			for k := i; ; k++ {
				candidate := base + "#preview-" + strconv.Itoa(k)
				if !used[candidate] {
					tag = candidate
					break
				}
			}
			m["tag"] = tag
		}
		used[tag] = true
		tags = append(tags, tag)
		o.Nodes = append(o.Nodes, m)
	}
	return o, tags, nil
}

// ChainOverride 把一条链式代理(分享链接 + 上游)变成只含它的 Override;链接解析不了返回错误。
func ChainOverride(tag, link, upstream string) (*Override, error) {
	n0, err := sub.ParseChainNode(link)
	if err != nil || n0 == nil {
		return nil, errors.New("链式代理的链接解析不了")
	}
	n, err := toMap(*n0)
	if err != nil {
		return nil, err
	}
	n["tag"], n["detour"], n["chain"] = tag, upstream, true
	delete(n, "originalTag")
	delete(n, "regionCode")
	return &Override{ExtraChains: []any{n}}, nil
}

// Build 调用核心生成配置。
func (g *Generator) Build(ctx context.Context) (*Built, error) { return g.BuildWith(ctx, nil) }

// BuildWith 与 Build 相同,但可用 Override 临时替换节点或加链式节点。o 为 nil 就是 Build。
func (g *Generator) BuildWith(ctx context.Context, o *Override) (*Built, error) {
	if g.core == nil {
		return nil, ErrCoreUnavailable
	}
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
	secret, err := g.clashSecret()
	if err != nil {
		return nil, fmt.Errorf("读取内核控制密钥失败: %w", err)
	}

	replaced := o != nil && o.Nodes != nil
	nodes := make([]any, 0, len(cnodes))
	for _, cn := range cnodes {
		m, err := nodeJSON(cn)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, m)
	}
	subList := make([]any, 0, len(recs))
	for _, r := range recs {
		if replaced {
			break
		}
		if !r.Enabled {
			continue
		}
		m, err := toMap(r)
		if err != nil {
			return nil, err
		}
		subList = append(subList, m)
	}

	p := make(map[string]any, len(prof)+1)
	for k, v := range prof {
		p[k] = v
	}
	MergePatch(p, o.profilePatch())
	p["clashApiSecret"] = secret
	var filterArt map[string]any
	var filterKey string
	if enabled := dnsFilterEnabled(prof); enabled {
		if g.filter != nil {
			art, key, _, ready, err := g.filter.CoreArtifact(ctx, prof)
			if err != nil {
				return nil, fmt.Errorf("读取域名过滤状态失败: %w", err)
			}
			if ready {
				filterArt, filterKey = art, key
			}
			// 511:已启用过滤但还没按当前设置应用名单产物时,生成配置(预览 / 部署)直接报
			// 「域名过滤名单尚未准备好,请更新名单后应用 DNS 设置」,不把过滤悄悄当成关。
		} else {
			p, filterArt = filterOff(p), nil
		}
	}

	var chains []any
	if replaced {
		nodes, subList, groups = o.Nodes, o.Subs, []any{}
	} else {
		chains = chainNodes(prof)
	}
	if o != nil {
		chains = append(chains, o.ExtraChains...)
	}
	if chains == nil {
		chains = []any{}
	}
	nodes = filterSingBoxNodeMaps(nodes)
	chains = filterSingBoxNodeMaps(chains)

	var resolvers, subnets []string
	if g.sys.Resolvers != nil {
		resolvers = g.sys.Resolvers()
	}
	if g.sys.LocalSubnets != nil {
		subnets = g.sys.LocalSubnets()
	}
	selections := map[string]any{}
	if g.selections != nil {
		if live := g.selections(ctx); live != nil {
			selections = live
		}
	}
	directHostCidrs := []any{}
	if g.sys.ResolveDirectCIDRs != nil {
		if v, ok := prof["directForNodes"].(bool); !ok || v {
			if cidrs := g.sys.ResolveDirectCIDRs(ctx, nodes, subList); len(cidrs) > 0 {
				directHostCidrs = strs(cidrs)
			}
		}
	}
	args := map[string]any{
		"platform":        g.opt.Platform,
		"directHostCidrs": directHostCidrs,
		"cacheFilePath":   g.opt.CacheFile,
		"rulesetDir":      g.opt.RulesetDir,
		"tlsCert":         map[string]any{"certPath": g.opt.CertPath, "keyPath": g.opt.KeyPath},
		"selections":      selections,
		"nodes":           nodes,
		"userGroups":      groups,
		"subscriptions":   subsForCore(subList),
		"profile":         p,
		"systemDns":       strs(resolvers),
		"localSubnets":    strs(subnets),
		// 订阅加速域名(上游 v0.1.509 写死的三条):route 直连 + dns 直连解析。462 没有,511 有。
		"ghfastDirect": true,
		"chainNodes":   chains,
	}
	if o != nil && o.RuleLists != nil {
		args["ruleLists"] = o.RuleLists
	}
	if filterArt != nil {
		args["dnsFilter"], args["filterExpectedKey"] = filterArt, filterKey
	}
	type configDetailedResult struct {
		Config               json.RawMessage   `json:"config"`
		DNSRuleOwners        any               `json:"dnsRuleOwners"`
		DirectHosts          any               `json:"directHosts"`
		Failover             any               `json:"failover"`
		FlipFlags            map[string]bool   `json:"flipFlags"`
		BypassPlan           any               `json:"nativeBypassPlan"`
		FakeIPPools          []string          `json:"fakeIpPools"`
		Builtin              BuiltinTags       `json:"builtin"`
		FlipNames            map[string]string `json:"flipNames"`
		FlipBypassCandidates []string          `json:"flipBypassCandidates"`
	}
	callCore := func(in any, out *configDetailedResult) error {
		if err := g.core.CallInto(ctx, "configDetailed", []any{in}, out); err != nil {
			var ce *core.CoreError
			if errors.As(err, &ce) && ce.Message == ErrDNSFilterNotReady.Error() {
				return ErrDNSFilterNotReady
			}
			return err
		}
		return nil
	}
	var res configDetailedResult
	if err := callCore(args, &res); err != nil {
		return nil, err
	}
	// 入口旁路两阶段:core 给的计划先把规则集解码、扣掉 FakeIP 池与前面规则重叠的段;纯 tun 没有
	// 热切换 nft 集合,配置必须按解析后的 nativeBypass(去哪几份、哪些被裁剪)重新装配一遍,
	// 否则 tun 的 route_exclude_address_set 和 route.rule_set 里会缺 obflip-byp-* 引用
	// (上游 deploy.mjs 的 bp → Dr(resolveNativeBypass) → dp 顺序)。
	var resolvedBypass *entrybypass.EntryBypass
	if g.sys.ResolveBypass != nil && res.BypassPlan != nil {
		if bp, berr := g.sys.ResolveBypass(ctx, res.BypassPlan, res.FakeIPPools); berr == nil && bp != nil {
			resolvedBypass = bp
			if !profileAutoRedirect(p) {
				var plan entrybypass.BypassPlan
				if raw, merr := json.Marshal(res.BypassPlan); merr == nil && json.Unmarshal(raw, &plan) == nil && bypassPlanNeedsResolvedConfig(plan, *bp) {
					args["nativeBypass"] = bypassInputMap(bp)
					var res2 configDetailedResult
					if err := callCore(args, &res2); err != nil {
						return nil, err
					}
					res = res2
				}
			}
		}
	}
	flipNames := res.FlipNames
	if flipNames == nil {
		flipNames = map[string]string{}
	}
	flipCandidates := res.FlipBypassCandidates
	if flipCandidates == nil {
		flipCandidates = []string{}
	}
	localSubnets := append([]string{}, subnets...)
	systemDNS := append([]string{}, resolvers...)
	b := &Built{DNSRuleOwners: res.DNSRuleOwners, DirectHosts: res.DirectHosts, Failover: res.Failover, FlipFlags: res.FlipFlags,
		BypassPlan: res.BypassPlan, FakeIPPools: res.FakeIPPools, Builtin: res.Builtin, Bypass: resolvedBypass,
		FlipNames: flipNames, FlipBypassCandidates: flipCandidates,
		LocalSubnets: localSubnets, SystemDNS: systemDNS,
		NodeCount: len(nodes), ProfileSecret: secret, rawConfigBytes: []byte(res.Config),
		Nodes: nodes, Subscriptions: subList,
		Profile: p, Groups: groups, Selections: selections}
	if err := json.Unmarshal(res.Config, &b.Config); err != nil {
		return nil, fmt.Errorf("核心返回的配置不是 JSON 对象: %w", err)
	}
	// 目标分流解锁筛选(v0.1.514):按账本 token 生成 __uf: 派生组并把策略规则改指派生组;
	// 无匹配节点时派生组指向 __uf:block（严格拒绝,不放行直连）。没有启用解锁策略时清理孤儿派生组。
	if g.unlockTokens != nil || hasUnlockPolicies(p) {
		tokens := map[string][]string{}
		if g.unlockTokens != nil {
			if t := g.unlockTokens(ctx); t != nil {
				tokens = t
			}
		}
		if changed, derivedMeta, bindingsMeta, effectiveHash, combinedFailover := ApplyUnlockRoutingWithMeta(b.Config, p, groups, tokens, selections, res.Failover); changed {
			b.InvalidateRaw()
			b.UnlockDerived = derivedMeta
			b.PolicyUnlockBindings = bindingsMeta
			b.UnlockEffectiveHash = effectiveHash
			if combinedFailover != nil {
				b.Failover = combinedFailover
			}
		} else if len(tokens) > 0 || hasUnlockPolicies(p) {
			// 无变化也记录当前绑定,穿透/路由结果显示用
			b.UnlockDerived = derivedMeta
			b.PolicyUnlockBindings = bindingsMeta
			b.UnlockEffectiveHash = effectiveHash
			if combinedFailover != nil {
				b.Failover = combinedFailover
			}
		}
	}
	// 入口旁路(etc/entry-bypass.nft):端口放行与不进内核的终端。
	// 这一步以前完全没有——sing-box 下「进内核前放行端口」因此是个只写进档案、没有实现的开关。
	if g.sys.EntryNft != nil {
		var lanIfaces []string
		if g.sys.LANIfaces != nil {
			lanIfaces, err = g.sys.LANIfaces()
			if err != nil {
				return nil, fmt.Errorf("读取局域网接口失败: %w", err)
			}
		}
		// 直连应答放行:上游 system/deploy.mjs 传的是 directAnswered: autoRedirect——只要有 nft
		// 重定向就建这两个带超时的集合(集合空着时规则不命中,等于没有)。以前这里只看
		// DirectAnswerFlag 那个文件,而没有任何代码创建它,于是集合从来不建、直连站点的真实
		// 地址也就从来不会被入口放行。保留 flag 作为「内核支持」的额外信号。
		directAnswered := cfgAutoRedirect(b.Config)
		if !directAnswered && g.sys.DirectAnswerFlag != nil {
			directAnswered = g.sys.DirectAnswerFlag()
		}
		entry, eerr := g.sys.EntryNft(EntryNftRequest{
			Profile: p, Config: b.Config, LANIfaces: lanIfaces,
			DirectAnswered: directAnswered, FakeIPPools: b.FakeIPPools, Builtin: res.Builtin,
		})
		if eerr != nil {
			return nil, eerr
		}
		b.Entry = entry
	}
	return b, nil
}

// dnsFilterEnabled 档案里是否开了域名过滤。
func dnsFilterEnabled(prof map[string]any) bool {
	dns, _ := prof["dns"].(map[string]any)
	f, _ := dns["filter"].(map[string]any)
	on, _ := f["enabled"].(bool)
	return on
}

func strs(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// Redacted 返回去掉密钥的配置副本(给前端预览用,不让密钥出现在页面里)。
func Redacted(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	if exp, ok := cfg["experimental"].(map[string]any); ok {
		e := make(map[string]any, len(exp))
		for k, v := range exp {
			e[k] = v
		}
		if api, ok := e["clash_api"].(map[string]any); ok {
			a := make(map[string]any, len(api))
			for k, v := range api {
				a[k] = v
			}
			if _, has := a["secret"]; has {
				a["secret"] = "***"
			}
			e["clash_api"] = a
		}
		out["experimental"] = e
	}
	return out
}

// profileAutoRedirect 与 core build.go 的 autoRedirect 同口径:
// tun 存在且 autoRedirect 为真、DNS 不是 off(缺 tun 时按假)。
func profileAutoRedirect(p map[string]any) bool {
	tun, _ := p["tun"].(map[string]any)
	if tun == nil {
		return false
	}
	on, _ := tun["autoRedirect"].(bool)
	if !on {
		return false
	}
	dns, _ := p["dns"].(map[string]any)
	mode, _ := dns["mode"].(string)
	return mode != "off"
}

// bypassPlanNeedsResolvedConfig 判断纯 tun 配置有没有必要按解析后的结论重装配:
// core 第一次按计划(未展开规则集)生成;解析会去掉没通过核对的集合、换成裁剪过的集合,
// 这两件事都会改变 tun 的 route_exclude_address_set / route.rule_set。
func bypassPlanNeedsResolvedConfig(plan entrybypass.BypassPlan, resolved entrybypass.EntryBypass) bool {
	if plan.Enabled != resolved.Enabled || len(resolved.Trimmed) > 0 {
		return true
	}
	if len(plan.Sets) != len(resolved.Sets) {
		return true
	}
	for i := range plan.Sets {
		if plan.Sets[i] != resolved.Sets[i] {
			return true
		}
	}
	return false
}

// bypassInputMap 把解析后的旁路结论收成 core 认的入参形状(只带 core 用到的 enabled / sets / trimmed)。
func bypassInputMap(b *entrybypass.EntryBypass) map[string]any {
	sets := make([]any, 0, len(b.Sets))
	for _, s := range b.Sets {
		sets = append(sets, s)
	}
	trimmed := map[string]any{}
	for tag, ts := range b.Trimmed {
		trimmed[tag] = map[string]any{"cidrs": append([]string{}, ts.CIDRs...)}
	}
	return map[string]any{"enabled": b.Enabled, "sets": sets, "trimmed": trimmed}
}

// cfgAutoRedirect 报告这份配置的 tun 入站是不是 auto_redirect(有 nft 重定向)。
func cfgAutoRedirect(cfg map[string]any) bool {
	inbounds, _ := cfg["inbounds"].([]any)
	for _, o := range inbounds {
		m, _ := o.(map[string]any)
		if m == nil || m["type"] != "tun" {
			continue
		}
		on, _ := m["auto_redirect"].(bool)
		return on
	}
	return false
}

// profilePatch 是 Override 上要盖进档案的那几项;没有 Override 时为空。
func (o *Override) profilePatch() map[string]any {
	if o == nil {
		return nil
	}
	return o.ProfilePatch
}

// MergePatch 把 patch 逐层盖进 dst(只处理 map[string]any 这一层嵌套;整块替换也行)。
// 例如 {"tun": {"autoRedirect": false}} 只改 tun 的那个键,不会把 tun 的其它设置抹掉。
//
// 导出是因为 auto_redirect 降级要重新生成配置,kernelgen 那条(mihomo.yaml)也得按同一规则盖补丁
// —— 两份配置的 tun 段是同一个形状,没必要各写一份合并逻辑。
func MergePatch(dst, patch map[string]any) {
	for k, v := range patch {
		sub, ok := v.(map[string]any)
		if !ok {
			dst[k] = v
			continue
		}
		cur, ok := dst[k].(map[string]any)
		if !ok {
			cur = map[string]any{}
		}
		merged := make(map[string]any, len(cur)+len(sub))
		for kk, vv := range cur {
			merged[kk] = vv
		}
		MergePatch(merged, sub)
		dst[k] = merged
	}
}
