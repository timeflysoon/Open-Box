// Package penetration 实现 POST /api/openbox/penetration 的逻辑:给一个域名或 IP,
// 按已部署配置里的路由规则(见 routedecide)预测会命中哪条规则、去哪个出站,再顺着内核当前选中的节点一路走到叶子。
// 响应形状取自前端 api/openbox.ts 的 OpenboxPenetrationResult,自己的设计,没有参照上游。
//
// 这一版做了:matched(规则下标和内容、出站 / 动作)、owner(内置规则的类别、站点集)、assumed(带 leaf / sameOutcome)、
// preResolve、dns(复用真实路由测试的 DNS 判定)、chain / finalOutbound / chainError、matchError、routingStale。
// entries / entriesTotal(命中的具体条目)、resolved(域名经内核 DNS 解析的结果)、viaIp(规则是按解析出的地址命中的)也做了。
// 域名目标:终端自己解析后按真实地址连进内核、内核再嗅探出域名,所以连接同时带域名和目的 IP;推算按「第一个真实 IPv4(没有就第一个 IPv6)」
// 当目的 IP,去比不带「连接没有域名」前提的 IP 规则(私网直连、节点服务器直连、内核占位段等)。解析到的是占位地址(fake-ip)、
// 解析失败时没有目的 IP,IP 条件仍记成前提。
// firstLayer / preMatch 从已部署配置和档案推算(拿不到就不带),与前端 dist 的契约对齐;见 STATUS.md。
package penetration

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
	"github.com/timeflysoon/Open-Box/backend/internal/routedecide"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// InputError 是用户输入的问题(接口回 400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

var targetPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// DNSPredictor 预测域名的 DNS 走向(*routetest.DNSPredictor 满足)。
// 用 PredictPlain:「规则路由」不带 runtimeChain / runtimeLeaf(上游 v0.1.511 的 penetration 响应里没有这两个键)。
type DNSPredictor interface {
	PredictPlain(ctx context.Context, domain string) (*dnsdecide.Decision, error)
}

// Resolver 向内核的 DNS 入站解析一个域名(*routetest.Service 满足):返回答案里有没有占位地址(fake-ip)、
// 所有 A / AAAA 地址;没有任何地址时 errText 是原因。
type Resolver interface {
	ResolveName(ctx context.Context, name string) (fakeIP bool, addrs []string, errText string)
}

// Service 的依赖都是函数 / 接口,测试里换假的。
type Service struct {
	// Config 读已部署的配置;规则集的解码缓存跟着 Sets 走。
	Config func() (map[string]any, error)
	// Sets 按配置里的规则集定义回答「规则集是否包含」。
	Sets func(cfg map[string]any) routedecide.Sets
	DNS  DNSPredictor // 可为空
	// Resolver 解析域名目标,给 resolved 字段和目的 IP 用;nil = 不解析(没有 resolved,IP 条件记成前提)。
	Resolver Resolver
	// Proxies 读内核的代理列表;nil 或返回 error 时线路写 chainError。
	Proxies func(ctx context.Context) ([]singbox.KernelProxy, error)
	// Mihomo 报告当前内核是不是 mihomo;nil = 按不是处理。
	// 只有 mihomo 把内置出站叫 DIRECT / REJECT(配置里用的是用户给的名字,上游的推算结果里显示的也是后者)。
	Mihomo func(ctx context.Context) bool
	// Builtin 返回内置直连 / 拒绝在配置里的名字;nil 或读不到 = 链里原样保留内核的名字。
	Builtin func(ctx context.Context) (direct, block string)
	// UnlockMeta 返回 config.meta.json 的解锁派生元数据;nil = 不做 __uf: 显示清理。
	UnlockMeta func(ctx context.Context) map[string]any
	// Stale 报告「内核还在跑旧的分流配置」;nil = 否。
	Stale func(ctx context.Context) bool
	// CustomName 返回前置自定义分流(固定置顶那一条)的名字。只在命中的规则落在自定义分流那一段时才调用;
	// nil 或返回空 = 不知道名字,这时不给 owner(不猜)。
	CustomName func(ctx context.Context) string
	// FirstLayer 返回部署时写下的那一层判定(config.meta.json 的 firstLayer,原样回传,见 MetaFirstLayer);nil = 响应不带这个字段。
	FirstLayer func(ctx context.Context) map[string]any
	// PreMatch 给这次查询的入口预判;nil = 响应不带这个字段,前端按 firstLayer 显示。
	// 只有已部署配置里真有「首包预判放行」规则(不带出口的 bypass)时才会被调用——上游同样如此,
	// 没有这类规则时入口那一步交给 firstLayer 的入口模式说。
	PreMatch func(ctx context.Context, in PreMatchInput) *PreMatch
}

type Matched struct {
	Index    int            `json:"index"`
	Rule     map[string]any `json:"rule"`
	Outbound string         `json:"outbound,omitempty"`
	Action   string         `json:"action,omitempty"`
	// ViaIP:这条规则是按目的 IP 命中的(域名解析出来的地址落进了规则里的 IP 条件),就是那个地址。
	ViaIP string `json:"viaIp,omitempty"`
	// Entries 是具体命中的条目(最多 maxEntries 条),EntriesTotal 是命中的总数;Source 是规则集名,规则自己写的条件是 "custom"。
	Entries      []Entry `json:"entries,omitempty"`
	EntriesTotal int     `json:"entriesTotal,omitempty"`
	// OwnerName 只在命中前置自定义分流时给(它的出站是具体节点或直连,名字对不上,界面不能拿出站名当归属)。
	OwnerName string `json:"ownerName,omitempty"`
}

// Entry 对应前端 matched.entries 的一项。
type Entry struct {
	Type   string `json:"type"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

const maxEntries = 20

// EntrySets 是可选能力:规则集能说出具体命中了哪些条目(*dnsdecide.Bound 满足);Sets 不满足时就不给 entries。
type EntrySets interface {
	Entries(ctx context.Context, tag, domain string, ip netip.Addr) ([]dnsdecide.Entry, error)
}

type Owner struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Resolved 对应前端 resolved:推算时向内核 DNS 解析这个域名的结果。
type Resolved struct {
	FakeIP    bool     `json:"fakeIp,omitempty"` // 内核返回的是占位地址(连接进内核后按域名找回目标)
	Addresses []string `json:"addresses"`
	Error     string   `json:"error,omitempty"`
}

type Result struct {
	Matched          *Matched                 `json:"matched"`
	Owner            *Owner                   `json:"owner,omitempty"`
	Assumed          []routedecide.Assumption `json:"assumed,omitempty"`
	PreResolve       bool                     `json:"preResolve,omitempty"`
	DNS              any                      `json:"dns,omitempty"`
	Resolved         *Resolved                `json:"resolved,omitempty"`
	Chain            []string                 `json:"chain"`
	FinalOutbound    *string                  `json:"finalOutbound"`
	ChainError       string                   `json:"chainError,omitempty"`
	MatchError       string                   `json:"matchError,omitempty"`
	RoutingStale     bool                     `json:"routingStale,omitempty"`
	FailClosed       bool                     `json:"failClosed,omitempty"`
	UnlockFailClosed bool                     `json:"unlockFailClosed,omitempty"`
	UnlockReason     string                   `json:"unlockReason,omitempty"`
	FirstLayer       map[string]any           `json:"firstLayer,omitempty"`
	PreMatch         *PreMatch                `json:"preMatch,omitempty"`
}

// ParseTarget 校验并规范化目标:IP 字面量,或域名(小写、去掉末尾的点)。
func ParseTarget(raw string) (routedecide.Target, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return routedecide.Target{}, &InputError{"target is required"}
	}
	// 与 462/511 的 isValidPenetrationTarget 一致:只按字符集与不能以 "-" 开头校验,
	// 不做严格的域名/IP 语法解析(a..b、host:80、超长串都由调用方按域名继续推算)。
	if strings.HasPrefix(t, "-") || !targetPattern.MatchString(t) {
		return routedecide.Target{}, &InputError{"target must be a valid domain or IP address"}
	}
	if a, err := netip.ParseAddr(t); err == nil {
		return routedecide.Target{IP: a.Unmap()}, nil
	}
	t = strings.TrimSuffix(strings.ToLower(t), ".")
	return routedecide.Target{Domain: t}, nil
}

// Query 做一次推算。读不到配置返回 error(接口回 500 / 提示还没部署);其余问题写进响应字段。
func (s *Service) Query(ctx context.Context, raw string) (*Result, error) {
	return s.query(ctx, raw, 0, "")
}

// QueryWithOptions 同 Query,但带上已知的目标端口与连接网络类型(tcp / udp)。
// DNS 上游测试的「按目标分流」用它按上游协议与端口推算会走哪条线路;端口 0 / 网络空保持 Query 的口径。
func (s *Service) QueryWithOptions(ctx context.Context, raw string, port int, network string) (*Result, error) {
	return s.query(ctx, raw, port, network)
}

func (s *Service) query(ctx context.Context, raw string, port int, network string) (*Result, error) {
	t, err := ParseTarget(raw)
	if err != nil {
		return nil, err
	}
	t.Port, t.Network = port, network
	cfg, err := s.Config()
	if err != nil {
		return nil, err
	}
	v, err := routedecide.FromConfig(cfg)
	if err != nil {
		return nil, err
	}
	sets := s.Sets(cfg)
	var resolved *Resolved
	if !t.IsIP() && s.Resolver != nil {
		resolved = s.resolve(ctx, t.Domain)
		t.FakeIP = resolved.FakeIP
		if !resolved.FakeIP {
			t.DestIP = pickDest(resolved.Addresses)
		}
	}
	d := routedecide.Decide(ctx, v, sets, t)

	res := &Result{Chain: []string{}, Assumed: d.Assumed, PreResolve: d.PreResolve, Resolved: resolved}
	if s.FirstLayer != nil {
		res.FirstLayer = s.FirstLayer(ctx)
	}
	if s.PreMatch != nil && hasPreMatchRules(v.Rules) {
		// 目标此刻的地址:IP 目标就是它自己;域名目标是这次解析出来的那个,拿到占位地址时为空
		// (连接进内核后按域名找回目标,入口按 IP 分不出它是不是节点服务器)
		targetIP := ""
		fakeIP := false
		if t.IsIP() {
			targetIP = t.IP.String()
		} else if resolved != nil {
			fakeIP = resolved.FakeIP
			if !resolved.FakeIP {
				if a := pickDest(resolved.Addresses); a.IsValid() {
					targetIP = a.String()
				}
			}
		}
		res.PreMatch = s.PreMatch(ctx, PreMatchInput{Rules: v.Rules, TargetIP: targetIP, FakeIP: fakeIP, Sets: sets})
	}
	if s.Stale != nil {
		res.RoutingStale = s.Stale(ctx)
	}
	switch {
	case t.IsIP():
		res.DNS = map[string]any{"skipped": true}
	case s.DNS == nil:
		res.DNS = map[string]any{"error": "DNS 判定没有接入"}
	default:
		if dd, err := s.DNS.PredictPlain(ctx, t.Domain); err != nil {
			res.DNS = map[string]any{"error": fmt.Sprintf("DNS 判定失败: %v", err)}
		} else {
			res.DNS = dd
		}
	}
	if d.MatchError != "" {
		// 没能检查:不给「没命中」的结论,也不往下走线路
		res.MatchError = d.MatchError
		res.Assumed = nil
		return res, nil
	}

	if d.Index != nil {
		res.Matched = &Matched{Index: *d.Index, Rule: d.Rule, Outbound: d.Outbound, Action: d.Action}
		et := t
		if d.ViaIP.IsValid() {
			res.Matched.ViaIP = d.ViaIP.String()
		}
		// 条目要把「域名」和「它解析出的地址」两个目标各自对上的条件都列出来(上游 v0.1.511 的 entries
		// 就是这么列的):真机上查节点域名,内联的节点直连规则同时列出 domain 和 ip_cidr 两条。
		// 拿到的只是占位地址(FakeIP)时不按地址列(上游同样只按域名)。
		if !et.IP.IsValid() && t.DestIP.IsValid() {
			et.IP = t.DestIP
		}
		if es, ok := sets.(EntrySets); ok {
			all := collectEntries(ctx, es, d.Rule, et)
			res.Matched.EntriesTotal = len(all)
			if len(all) > maxEntries {
				all = all[:maxEntries]
			}
			res.Matched.Entries = all
		}
	}
	res.Owner = ownerOf(d, v, func() string {
		if s.CustomName == nil {
			return ""
		}
		return s.CustomName(ctx)
	})
	if res.Owner != nil && res.Owner.Kind == "custom" && res.Matched != nil {
		res.Matched.OwnerName = res.Owner.Name
	}

	// 线路:从命中的出站(没命中是 final)出发,顺着内核当前选中的节点走到叶子;reject 没有线路。
	// finalLeaf 是「这次推算结果的叶子」:没有线路(拒绝 / 没有出站)时为空,前提的 sameOutcome 一律 false。
	var now map[string]string
	var known map[string]bool
	finalLeaf := ""
	if d.Action != "reject" && d.Outbound != "" {
		var perr error
		now, known, perr = s.proxyState(ctx)
		if perr != nil {
			res.Chain = []string{d.Outbound}
			res.ChainError = "读不到内核的代理列表,线路只到这一层: " + perr.Error()
			finalLeaf = d.Outbound // 读不到内核状态:按名字比(上游 v0.1.462 的 api/penetration.mjs 同样处理)
		} else {
			res.Chain = s.chainNames(ctx, drill(d.Outbound, now, known))
			// finalOutbound 是命中那条规则指向的出站(上游 v0.1.511 给的就是这一层,2026-12-11 真机核过:
			// 百度 → 「国内」、谷歌 → 「Google」,不是链末尾的节点)。
			policy := d.Outbound
			res.FinalOutbound = &policy
			finalLeaf = res.Chain[len(res.Chain)-1]
		}
	} else if len(res.Assumed) > 0 {
		// 命中的是拒绝 / 没有出站:这次没有线路可走,但前提的叶子照样要按内核此刻的线路算
		// (上游 v0.1.511 真机:命中拒绝时前提条目照样带 leaf)。读不到就按出站名比。
		now, known, _ = s.proxyState(ctx)
	}
	// 每一条前提都要给 sameOutcome(上游 v0.1.462 的 api/penetration.mjs 就是这么写的,511 同一口径):
	// 前端按它决定这条前提要不要提示——给不出就等于「有影响」,徽标会从「已推算」变成「按前提推算」。
	// 命中的是拒绝 / 没有线路时也要标(真机:172.19.0.1 命中拒绝,上游的前提条目照样带 leaf 与 sameOutcome=false)。
	//   - 前提是拒绝:和这次命中的结果一样(也命中拒绝)才算没影响;
	//   - 前提没有出站:有影响;
	//   - 其余:看它命中时的叶子是不是和这次结果的叶子同一个。
	for i := range res.Assumed {
		a := &res.Assumed[i]
		switch {
		case a.Action == "reject":
			same := res.Matched != nil && res.Matched.Action == "reject"
			a.SameOutcome = &same
		case a.Outbound == "":
			same := false
			a.SameOutcome = &same
		default:
			leaf := a.Outbound // 读不到内核代理列表时按名字比
			if now != nil {
				l := s.chainNames(ctx, drill(a.Outbound, now, known))
				leaf = l[len(l)-1]
			}
			a.Leaf = leaf
			same := finalLeaf != "" && leaf == finalLeaf
			a.SameOutcome = &same
		}
	}
	if s.UnlockMeta != nil {
		if meta := s.UnlockMeta(ctx); len(meta) > 0 {
			if policyName := unlockfilter.ExecPolicyName(meta, d.Outbound); policyName != "" {
				if res.Owner != nil && res.Owner.Kind == "policy" && res.Owner.Name == d.Outbound {
					res.Owner.Name = policyName
				}
				if res.FinalOutbound != nil && *res.FinalOutbound == d.Outbound {
					name := policyName
					res.FinalOutbound = &name
				}
			}
			clean := unlockfilter.CleanDisplayChain(res.Chain, meta)
			res.Chain = clean.Chain
			if clean.FailClosed {
				res.FailClosed = true
				res.UnlockFailClosed = true
				res.UnlockReason = clean.Reason
			}
		}
	}
	return res, nil
}

// resolve 经内核 DNS 解析域名。解析失败不算接口错误,写在 error 里;地址总是个数组(没有时为空)。
func (s *Service) resolve(ctx context.Context, name string) *Resolved {
	fake, addrs, errText := s.Resolver.ResolveName(ctx, name)
	if addrs == nil {
		addrs = []string{}
	}
	return &Resolved{FakeIP: fake, Addresses: addrs, Error: errText}
}

// pickDest 选终端会连的那个地址:第一个 IPv4,没有就第一个 IPv6;解析不出来的条目跳过;一个都没有返回无效地址。
func pickDest(addrs []string) netip.Addr {
	var v6 netip.Addr
	for _, s := range addrs {
		a, err := netip.ParseAddr(s)
		if err != nil {
			continue
		}
		a = a.Unmap()
		if a.Is4() {
			return a
		}
		if !v6.IsValid() {
			v6 = a
		}
	}
	return v6
}

func (s *Service) proxyState(ctx context.Context) (now map[string]string, known map[string]bool, err error) {
	if s.Proxies == nil {
		return nil, nil, fmt.Errorf("没有接入内核")
	}
	ps, err := s.Proxies(ctx)
	if err != nil {
		return nil, nil, err
	}
	now, known = make(map[string]string, len(ps)), make(map[string]bool, len(ps))
	for _, p := range ps {
		now[p.Name], known[p.Name] = p.Now, true
	}
	return now, known, nil
}

// chainNames 把链路里的内置出站换成配置里的名字(只有 mihomo 才把内置直连 / 拒绝叫 DIRECT / REJECT)。
func (s *Service) chainNames(ctx context.Context, chain []string) []string {
	if s.Mihomo == nil || !s.Mihomo(ctx) || s.Builtin == nil {
		return chain
	}
	direct, block := s.Builtin(ctx)
	if direct == "" && block == "" {
		return chain
	}
	out := make([]string, len(chain))
	for i, n := range chain {
		switch n {
		case "DIRECT":
			if direct != "" {
				n = direct
			}
		case "REJECT", "REJECT-DROP":
			if block != "" {
				n = block
			}
		}
		out[i] = n
	}
	return out
}

const maxChain = 8

// drill 从 name 出发沿着「当前选中」往下走,最多 maxChain 层(防环)。选中的是内核代理列表里没有的叶子(内置直连等)也记进去。
func drill(name string, now map[string]string, known map[string]bool) []string {
	chain := []string{name}
	for i := 0; i < maxChain && known[name]; i++ {
		next := now[name]
		if next == "" {
			break
		}
		chain = append(chain, next)
		name = next
	}
	return chain
}

// ownerOf 判断命中的规则属于谁:先看是不是前置自定义分流(按它在配置里的位置认,见 inCustomSpan),
// 再按内置规则的形状认(私网、NTP、节点站点、终端、内核占位段),出站是站点集分组的算站点集;
// 认不出的不给,不猜。没有规则命中走 final:final 是站点集分组时算站点集,否则算内置的「其他」。
// customName 取前置自定义分流的名字(只在命中它时才调用)。
func ownerOf(d *routedecide.Decision, v *routedecide.View, customName func() string) *Owner {
	if d.Index == nil {
		// 没有规则命中、走 final。上游 v0.1.511 对 example.com(没命中任何规则、final = 「其他」)
		// 给的是 {kind:"policy", name:"其他"}——2026-12-11 真机核过;main 原来一律给 builtin/other。
		switch v.Types[d.Outbound] {
		case "selector", "urltest", "loadbalance":
			return &Owner{Kind: "policy", Name: d.Outbound}
		}
		return &Owner{Kind: "builtin", Name: "other"}
	}
	if inCustomSpan(v, *d.Index) {
		// 自定义分流的规则形状和别的规则撞得上(例如它的 IP 段拒绝版带 ip_cidr),所以位置优先于形状;
		// 不知道名字就不给 owner,不退回去按形状猜
		if customName != nil {
			if name := customName(); name != "" {
				return &Owner{Kind: "custom", Name: name}
			}
		}
		return nil
	}
	r := d.Rule
	switch {
	case r["ip_is_private"] == true:
		return &Owner{Kind: "builtin", Name: "private"}
	case hasKey(r, "port") && r["network"] == "udp" && d.Outbound != "" && !hasKey(r, "rule_set") && !hasKey(r, "domain_suffix"):
		return &Owner{Kind: "builtin", Name: "ntp"}
	case usesNodeSet(r):
		return &Owner{Kind: "builtin", Name: "nodes"}
	case hasKey(r, "source_ip_cidr"):
		return &Owner{Kind: "builtin", Name: "clients"}
	case d.Action == "reject" && hasKey(r, "ip_cidr"):
		return &Owner{Kind: "builtin", Name: "kernel"}
	// 内联后的节点直连(上游 v0.1.511 的推算规则表把节点地址直接写进规则,见 dnsdecide.InlineNodeDirect):
	// 出站是内置直连、规则带 domain / domain_suffix / ip_cidr 的算「订阅和节点站点直连」
	// (上游 engine/rule-owner.mjs 同一口径;真机:节点服务器域名 → {kind:"builtin", name:"nodes"})。
	case v.Types[d.Outbound] == "direct" && (hasKey(r, "domain") || hasKey(r, "domain_suffix") || hasKey(r, "ip_cidr")):
		return &Owner{Kind: "builtin", Name: "nodes"}
	}
	switch v.Types[d.Outbound] {
	case "selector", "urltest", "loadbalance":
		if hasKey(r, "rule_set") || hasKey(r, "domain_suffix") || hasKey(r, "domain") || hasKey(r, "ip_cidr") {
			return &Owner{Kind: "policy", Name: d.Outbound}
		}
	}
	return nil
}

// inCustomSpan 判断第 idx 条规则是不是前置自定义分流生成的。core 生成路由时的顺序是固定的:
// 入口预判放行(bypass)→ sniff → DNS 劫持 → tun 防回环拒绝 / dnsmasq 转发 → 前置自定义分流 → 私网直连(ip_is_private)→ ……。
// 所以「开头那串基础设施规则之后、第一条私网直连之前」就是自定义分流那一段;段是空的说明没有启用(或没有规则)。
// 找不到私网直连(配置不是 core 生成的)就不认,不猜。
func inCustomSpan(v *routedecide.View, idx int) bool {
	hi := -1
	for i, x := range v.Rules {
		if m, ok := x.(map[string]any); ok && m["ip_is_private"] == true {
			hi = i
			break
		}
	}
	if hi < 0 || idx >= hi {
		return false
	}
	lo := 0
	for lo < hi {
		m, ok := v.Rules[lo].(map[string]any)
		if !ok || !isInfraRule(m) {
			break
		}
		lo++
	}
	return idx >= lo
}

// isInfraRule 认 core 放在自定义分流前面的那几种基础规则的形状(都不是用户写的)。
func isInfraRule(r map[string]any) bool {
	if _, ok := r["override_address"]; ok { // dnsmasq 模式:tun 网段 53 端口转给 dnsmasq
		return true
	}
	switch r["action"] {
	case "sniff", "hijack-dns", "bypass":
		return true
	case "reject":
		// tun 防回环:恰好只有 ip_cidr 和 action 两个键;自定义分流的拒绝版还带 ip_version / 域名等别的键
		_, hasCIDR := r["ip_cidr"]
		return hasCIDR && len(r) == 2
	}
	return false
}

func hasKey(r map[string]any, k string) bool {
	if _, ok := r[k]; ok {
		return true
	}
	subs, _ := r["rules"].([]any)
	for _, x := range subs {
		if m, ok := x.(map[string]any); ok && hasKey(m, k) {
			return true
		}
	}
	return false
}

func usesNodeSet(r map[string]any) bool {
	var tags []string
	switch x := r["rule_set"].(type) {
	case string:
		tags = []string{x}
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				tags = append(tags, s)
			}
		}
	}
	for _, t := range tags {
		if strings.HasPrefix(t, "obnode-") {
			return true
		}
	}
	return false
}

// collectEntries 收集命中的规则里具体命中了哪些条目:规则自己写的条件(来源 custom)在前,再按规则集在规则里出现的顺序展开。
// 逻辑规则只看里面没有取反的子规则;规则集读不出来就跳过(命中与否已经由推算判过了,这里只是补充说明)。同一条目只记一次。
func collectEntries(ctx context.Context, es EntrySets, rule map[string]any, t routedecide.Target) []Entry {
	var out []Entry
	seen := map[Entry]bool{}
	add := func(e Entry) {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	var tags []string
	var walk func(r map[string]any)
	walk = func(r map[string]any) {
		if inv, _ := r["invert"].(bool); inv {
			return
		}
		for _, e := range dnsdecide.RuleEntries(r, t.Domain, t.IP) {
			add(Entry{Type: e.Type, Value: e.Value, Source: "custom"})
		}
		switch x := r["rule_set"].(type) {
		case string:
			tags = append(tags, x)
		case []any:
			for _, v := range x {
				if s, ok := v.(string); ok {
					tags = append(tags, s)
				}
			}
		}
		subs, _ := r["rules"].([]any)
		for _, sub := range subs {
			if m, ok := sub.(map[string]any); ok {
				walk(m)
			}
		}
	}
	walk(rule)
	// 规则集只列「让这条规则命中的那一份」:上游 v0.1.511 在命中后按 onlyTags:[命中的 tag] 展开,
	// 真机上 www.tiktok.com 命中 {rule_set:["geosite-tiktok","geosite-tiktok@!cn"]} 只列 geosite-tiktok 一条
	// (main 原来两份都列,多出一条)。
	for _, tag := range tags {
		es2, err := es.Entries(ctx, tag, t.Domain, t.IP)
		if err != nil || len(es2) == 0 {
			continue
		}
		for _, e := range es2 {
			add(Entry{Type: e.Type, Value: e.Value, Source: tag})
		}
		break
	}
	return out
}
