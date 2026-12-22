// Package routedecide 按一份已生成的 sing-box 配置里的路由规则(route.rules),预测「访问这个域名或 IP」
// 会命中哪条规则、去哪个出站,给 /api/openbox/penetration 用。
// 自己的设计,依据前端 api/openbox.ts 的 OpenboxPenetrationResult / OpenboxRuleAssumption 类型和注释,
// 以及 sing-box 官方文档对路由规则和规则集的说明(同一条规则里不同条件是「且」,同一个条件的多个值是「或」,
// 规则按顺序取第一条命中的,没有命中走 route.final),没有参照上游。
//
// 两种目标:
//   - 域名:连接带域名,按域名条件判断;对 IP 条件(ip_cidr、ip_is_private、规则集里的 ip_cidr)判断不了——
//     这次没有解析出 IP——记成「前提」(needs 含 destIp),预测按「不满足它」往下走;
//   - IP:连接没有域名,域名条件恒不命中;ip_cidr、ip_is_private、规则集里的 ip_cidr 都能判断。
//
// 域名目标可以带一个 DestIP:终端自己解析出域名后按这个真实地址连进内核,内核再嗅探出域名,所以连接同时带域名和目的 IP
// (core 生成的「看 IP 的规则」都带「连接没有域名」的前提,有域名的连接不会被它们命中;私网直连、节点服务器直连、
// 内核占位段这类不带这个前提的规则则按目的 IP 判)。带了 DestIP,IP 条件(ip_cidr、ip_is_private、ip_version、
// 规则集里的 IP 条目)按它判并在命中时记下(Decision.ViaIP)。
// 拿到的是 fake-ip 占位地址时连接进内核后只按域名判,IP 条件确认不命中、不记成前提(与上游一致);
// 只有域名、连占位地址都没有(没解析到)时才把 IP 条件记成「缺目标 IP」的前提。
//
// 判断不了的条件不猜:来源(source_ip_cidr / source_mac_address)、端口和网络类型(port / port_range / network)、
// 地址族(域名目标的 ip_version)这些前端预留了「前提」的位置,记进 Assumed(needs 取 sourceIp / sourceMac / port / destIp / ipVersion);
// 规则集读不出来、或里面有这次判断不了的规则,没法确定这条规则命不命中,整个预测停下,MatchError 写原因,
// 不给「没命中」的假结论(前端要求把「没能检查」和「确实没命中」分开显示)。
//
// 动作:sniff / hijack-dns / bypass / route-options / resolve 不是「去哪个出站」的决定,跳过(resolve 记 PreResolve);
// reject 和带 outbound 的规则是决定。入站、协议、clash_mode 这类描述连接来历的条件,生成的用户规则里没有,
// 带着它们的规则一律按不命中处理。
//
// 本包只做纯逻辑,不读文件、不联网:规则集是否包含由调用方给的 Sets 回答。
package routedecide

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
)

// Target 是要查的目标:Domain 和 IP 二选一。
type Target struct {
	Domain string
	IP     netip.Addr
	// DestIP 只给域名目标用:终端按解析结果连的那个真实地址;没解析到、或拿到的是占位地址(fake-ip)时留空。
	DestIP netip.Addr
	// FakeIP:内核 DNS 给这个域名的是占位地址,连接进内核时只带域名、没有目的地址。
	FakeIP bool
	// Port 是已知的目标端口(1-65535);0 = 不知道(端口条件记成前提)。
	Port int
	// Network 是已知的连接网络类型("tcp" / "udp");空按 TCP 口径处理(兼容规则路由的推算)。
	Network string
}

// NoResolveKey 是 mihomo 规则的 no-resolve 标记(mihomo.RouteShape 写进推算形状):这条里的 IP 条件
// 只看连接已经带着的目的地址,不会为它去解析域名。响应里的规则不带这个键。
const NoResolveKey = "openbox_no_resolve"

// IsIP 目标是不是 IP 字面量。
func (t Target) IsIP() bool { return t.IP.IsValid() }

// Sets 回答规则集是否包含这个域名 / IP。判断不了返回 dnsdecide.ErrUnknownSet(规则集本身读得出来、
// 只是里面有这次判断不了的规则时,还要带上 dnsdecide.ErrSetPartial)。
type Sets interface {
	Match(ctx context.Context, tag, domain string) (bool, error)
	MatchIP(ctx context.Context, tag string, ip netip.Addr) (bool, error)
}

// FlipFlags 是可选能力:Sets 能回答热切换开关(obflip-<id> / obflip-fallback)此刻是开还是关时实现它
// (*dnsdecide.Bound 实现)。没实现就按「每个开关都关着」处理——和上游 readFlipState 读不到时一样。
type FlipFlags interface {
	FlipFlagOn(ctx context.Context, tag string) (on, ok bool)
}

// View 是从配置里取出来的、判断要用的部分。
type View struct {
	Rules []any
	Final string
	Types map[string]string // 出站 tag → 类型
}

// FromConfig 从完整的 sing-box 配置(已解码成 map)里取出路由部分。没有 route 段返回 error。
func FromConfig(cfg map[string]any) (*View, error) {
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		return nil, errors.New("当前配置里没有 route 段")
	}
	v := &View{Types: map[string]string{}}
	v.Rules, _ = route["rules"].([]any)
	v.Final, _ = route["final"].(string)
	outs, _ := cfg["outbounds"].([]any)
	for _, e := range outs {
		m, _ := e.(map[string]any)
		tag, _ := m["tag"].(string)
		typ, _ := m["type"].(string)
		if tag != "" {
			v.Types[tag] = typ
		}
	}
	return v, nil
}

// 前端 OpenboxRuleAssumption.needs 的取值。
const (
	NeedSourceIP  = "sourceIp"
	NeedSourceMAC = "sourceMac"
	NeedPort      = "port"
	NeedDestIP    = "destIp"
	NeedIPVersion = "ipVersion"
)

// needOrder 是前端把前提写成一行人话时的顺序。与上游一致:目标 IP 排最前(它是「这条规则要按 IP 判、
// 这次没解析到」),然后才是 ipVersion / sourceIp / sourceMac / port(上游 evaluateRuleGroups 的 push 顺序,
// 而 destIp 是调用方 prepend 的)。
var needOrder = []string{NeedDestIP, NeedIPVersion, NeedSourceIP, NeedSourceMAC, NeedPort}

// Assumption 对应前端 OpenboxRuleAssumption:一条「其余条件满足、只差判断不了的条件」的规则。
// Leaf / SameOutcome 要知道内核此刻的线路才算得出,由调用方填。
type Assumption struct {
	Index       int            `json:"index"`
	Rule        map[string]any `json:"rule"`
	Needs       []string       `json:"needs"`
	Outbound    string         `json:"outbound,omitempty"`
	Action      string         `json:"action,omitempty"`
	Leaf        string         `json:"leaf,omitempty"`
	SameOutcome *bool          `json:"sameOutcome,omitempty"`
}

// Decision 是预测结果。
type Decision struct {
	// Index 是命中的规则在 route.rules 里的下标;nil = 没有规则命中、走了 route.final(此时 Rule 为空)。
	Index *int
	Rule  map[string]any
	// Outbound 是决定的出站;Action 为 "reject" 时没有出站。
	Outbound string
	Action   string
	Assumed  []Assumption
	// PreResolve:规则表里有 resolve 动作(以域名进内核的连接先解析成 IP 再判 IP 规则)。
	PreResolve bool
	// ViaIP 是命中这条规则靠的目的地址:域名目标带了 DestIP、并且是 IP 条件命中了才有,否则无效。
	ViaIP netip.Addr
	// MatchError 非空:有规则的规则集没能检查,预测停在那里,不给结论(Index / Outbound 都没有意义)。
	MatchError string
}

type tri int

const (
	no tri = iota
	yes
	unknown // 缺一个条件(记进 needs)
	hard    // 规则集没能检查(MatchError)
)

type evalCtx struct {
	ctx    context.Context
	sets   Sets
	t      Target
	needs  map[string]bool
	err    string // 第一个没能检查的原因
	via    bool   // 命中靠的是 IP 条件(DestIP),域名条件没有自己命中
	domHit bool   // 目的条件里有一个靠域名命中了
	ipHit  bool   // 目的条件里有一个靠目的地址命中了
	// noAddr 为真:当前这条规则带 no-resolve、而连接只有域名(占位地址),它的 IP 条件一定不命中,不是「判断不了」
	noAddr bool
	// fakeOnly 为真:目标是域名、内核 DNS 给的是占位地址(FakeIP)。连接进内核后只按域名判,
	// 按 IP 判的条件本来就不参与——确认不命中,不记成「缺目标 IP」的前提(与上游一致)。
	fakeOnly bool
}

// dest 返回 IP 条件该用的目的地址:IP 目标是它自己,域名目标是 DestIP(可能无效)。
func (e *evalCtx) dest() netip.Addr {
	if e.t.IsIP() {
		return e.t.IP.Unmap()
	}
	return e.t.DestIP.Unmap()
}

// viaDest 在判断是靠域名目标的 DestIP 做出的时候记一笔(命中之后由 evalDefault 决定带不带 viaIp:
// 域名条件自己也命中了就不带,见 evalDefault 末尾)。
func (e *evalCtx) viaDest(r tri) tri {
	if r == yes && !e.t.IsIP() {
		e.ipHit = true
	}
	return r
}

func (e *evalCtx) need(n string) { e.needs[n] = true }

func (e *evalCtx) sortedNeeds() []string {
	out := []string{}
	for _, n := range needOrder {
		if e.needs[n] {
			out = append(out, n)
		}
	}
	return out
}

// 规则里不属于匹配条件的键(动作、选项、结构)。
var skipKeys = map[string]bool{
	"type": true, "mode": true, "rules": true, "invert": true,
	"action": true, "outbound": true, "override_address": true, "override_port": true,
	"sniffer": true, "timeout": true, "strategy": true, "method": true, "no_drop": true,
	"network_strategy": true, "fallback_delay": true, "udp_disable_domain_unmapping": true,
	"udp_connect": true, "udp_timeout": true, "tls_fragment": true, "tls_record_fragment": true,
	// 上游(api/penetration.mjs 的 hasContextCondition / evaluateRuleGroups)不判这两组:
	// network 用来整条跳过(只管 UDP 的规则和一条 TCP 连接无关),source_port 一律当满足——
	// 推算的是一条 TCP 连接,源端口是终端自己随机选的,这里没有它的值,记成前提只会淹掉真正有用的那条。
	"network": true, "source_port": true, "source_port_range": true,
	NoResolveKey: true,
}

// targetNetwork 返回推算用的连接网络类型:没给时按 TCP 处理(规则路由 / 真实路由的推算都是 TCP 口径)。
func targetNetwork(t Target) string {
	if strings.EqualFold(t.Network, "udp") {
		return "udp"
	}
	return "tcp"
}

// ruleMatchesNetwork 报告这条规则管不管这次连接的网络类型:network 缺省就是 tcp+udp;
// 写成 "udp" 或 ["udp"] 的规则只和 UDP 连接有关,推算 TCP 时整条跳过(反之亦然)。
func ruleMatchesNetwork(rule map[string]any, network string) bool {
	v, has := rule["network"]
	if !has || v == nil {
		return true
	}
	for _, s := range strs(v) {
		if strings.EqualFold(s, network) {
			return true
		}
	}
	return false
}

// portMatches 按 462/511 的口径判断已知目标端口是否命中规则里的 port / port_range(两者之间是或)。
func portMatches(rule map[string]any, port int) bool {
	toInt := func(v any) (int, bool) {
		switch x := v.(type) {
		case float64:
			if x == float64(int(x)) {
				return int(x), true
			}
		case int:
			return x, true
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return n, true
			}
		}
		return 0, false
	}
	for _, p := range strs(rule["port"]) {
		if n, ok := toInt(p); ok && n == port {
			return true
		}
	}
	if n, ok := toInt(rule["port"]); ok && n == port {
		return true
	}
	if vals, ok := rule["port"].([]any); ok {
		for _, x := range vals {
			if n, ok := toInt(x); ok && n == port {
				return true
			}
		}
	}
	for _, r := range strs(rule["port_range"]) {
		parts := strings.SplitN(strings.TrimSpace(r), ":", 2)
		if len(parts) != 2 {
			continue
		}
		a, aok := toInt(parts[0])
		b, bok := toInt(parts[1])
		if aok && bok && port >= a && port <= b {
			return true
		}
	}
	if vals, ok := rule["port_range"].([]any); ok {
		for _, x := range vals {
			s, ok := x.(string)
			if !ok {
				continue
			}
			parts := strings.SplitN(strings.TrimSpace(s), ":", 2)
			if len(parts) != 2 {
				continue
			}
			a, aok := toInt(parts[0])
			b, bok := toInt(parts[1])
			if aok && bok && port >= a && port <= b {
				return true
			}
		}
	}
	return false
}

// 热切换开关的命名(engine/flip.mjs 的 FLIP_TAG_PREFIX / FLIP_BYPASS_PREFIX)。
const (
	flipTagPrefix    = "obflip-"
	flipBypassPrefix = "obflip-byp-"
)

func isFlipTag(tag string) bool       { return strings.HasPrefix(tag, flipTagPrefix) }
func isFlipBypassTag(tag string) bool { return strings.HasPrefix(tag, flipBypassPrefix) }

// ruleSetTags 取一条规则里的 rule_set(字符串或数组两种写法)。
func ruleSetTags(rule map[string]any) []string {
	return strs(rule["rule_set"])
}

// flipFlagOfRule 找「含热切换开关的 logical AND 规则」里的开关 tag(上游 engine/flip.mjs 的 flipFlagOfRule):
// 子规则里恰好有一条只写了 rule_set: [obflip-*](入口旁路的 obflip-byp-* 不算)时,它就是开关。
func flipFlagOfRule(rule map[string]any) string {
	if t, _ := rule["type"].(string); t != "logical" {
		return ""
	}
	if m, _ := rule["mode"].(string); m != "and" {
		return ""
	}
	subs, _ := rule["rules"].([]any)
	for _, s := range subs {
		sub, _ := s.(map[string]any)
		if sub == nil {
			continue
		}
		tags := ruleSetTags(sub)
		if len(tags) == 1 && isFlipTag(tags[0]) && !isFlipBypassTag(tags[0]) && len(sub) == 1 {
			return tags[0]
		}
	}
	return ""
}

// flattenFlipRule 按开关状态把一条规则展开成「按当前状态实际生效的样子」(上游 engine/flip.mjs 的 flattenFlipRule):
//
//	含开关的 logical AND 规则:开关关 → live=false(这条此刻不会命中,整条跳过);开 → 把除开关以外的子规则
//	并成一条普通规则(每个子规则是一组条件,并起来与 AND 等价),动作 / 选项照抄;
//	只写了开关的那条(兜底站点集的代理支 { rule_set: [开关], server }):关 → 跳过,开 → 去掉 rule_set 只剩动作;
//	不含开关的规则原样返回。
//
// flags 为 nil(没有接入开关状态)时按「关着」处理,和上游 readFlipState 读不到时一致。
func flattenFlipRule(ctx context.Context, rule map[string]any, flags FlipFlags) (map[string]any, bool) {
	isOn := func(tag string) bool {
		if flags == nil {
			return false
		}
		on, ok := flags.FlipFlagOn(ctx, tag)
		return ok && on
	}
	flag := flipFlagOfRule(rule)
	if flag == "" {
		t, _ := rule["type"].(string)
		tags := ruleSetTags(rule)
		if t != "logical" && len(tags) == 1 && isFlipTag(tags[0]) && !isFlipBypassTag(tags[0]) {
			if !isOn(tags[0]) {
				return nil, false
			}
			out := make(map[string]any, len(rule))
			for k, v := range rule {
				if k != "rule_set" {
					out[k] = v
				}
			}
			return out, true
		}
		return rule, true
	}
	if !isOn(flag) {
		return nil, false
	}
	out := map[string]any{}
	subs, _ := rule["rules"].([]any)
	for _, s := range subs {
		sub, _ := s.(map[string]any)
		if sub == nil {
			continue
		}
		tags := ruleSetTags(sub)
		if len(tags) == 1 && tags[0] == flag && len(sub) == 1 {
			continue // 开关自己不是条件
		}
		for k, v := range sub {
			out[k] = v
		}
	}
	for k, v := range rule {
		switch k {
		case "type", "mode", "rules":
			continue
		default:
			out[k] = v // 动作 / 选项(server、action、outbound …)照抄
		}
	}
	return out, true
}

// Decide 预测 t 的走向。
func Decide(ctx context.Context, v *View, sets Sets, t Target) *Decision {
	if !t.IsIP() {
		t.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(t.Domain), "."))
	}
	flags, _ := sets.(FlipFlags)
	d := &Decision{}
	for i, r := range v.Rules {
		raw, _ := r.(map[string]any)
		if raw == nil {
			continue
		}
		// 热切换开关(engine/flip.mjs):含开关的规则先按开关状态展开——关着的整条跳过(它此刻不会命中),
		// 开着的把其余子规则并成一条普通规则。以前不展开:开关那一条本来是「永不命中 / 匹配一切」的规则集,
		// 并被当成普通集合去解,于是「同条件 + UDP 443 → 拒绝」那条会被说成「缺目标端口的前提」。
		rule, live := flattenFlipRule(ctx, raw, flags)
		if !live {
			continue
		}
		action, _ := rule["action"].(string)
		switch action {
		case "resolve":
			d.PreResolve = true
			continue
		case "sniff", "hijack-dns", "bypass", "route-options":
			continue
		case "", "route", "reject":
		default:
			continue // 不认识的动作:不是「去哪个出站」的决定,不猜
		}
		outbound, _ := rule["outbound"].(string)
		if action != "reject" && outbound == "" {
			continue
		}
		// 只管 UDP 的规则和推算的这条 TCP 连接无关:整条跳过,不记前提(上游同样跳过)
		if !ruleMatchesNetwork(rule, targetNetwork(t)) {
			continue
		}
		ec := &evalCtx{ctx: ctx, sets: sets, t: t, needs: map[string]bool{}}
		switch ec.evalRule(rule) {
		case hard:
			d.MatchError = ec.err
			return d
		case unknown:
			a := Assumption{Index: i, Rule: assumptionRule(rule), Needs: ec.sortedNeeds(), Outbound: outbound}
			// action 只在规则自己写了 action 时才给:上游 v0.1.462 的 api/penetration.mjs 是
			// `if (rule.action !== undefined) a.action = rule.action`,v0.1.511 同一口径(真机上
			// 规则没写 action 的前提条目里没有 action 键),不自己补一个 "route"。
			a.Action = action
			d.Assumed = append(d.Assumed, a)
		case yes:
			idx := i
			d.Index, d.Rule = &idx, publicRule(rule)
			if ec.via {
				d.ViaIP = t.DestIP.Unmap()
			}
			if action == "reject" {
				d.Action = "reject"
			} else {
				// 同上:规则没写 action 就不给 action(上游 v0.1.511 的 matched 里没有这个键;
				// 规则自己写了 action:"route" 才照抄)。
				d.Outbound, d.Action = outbound, action
			}
			return d
		}
	}
	d.Outbound = v.Final
	return d
}

// publicRule 去掉推算用的内部标记(含子规则里的),给响应用。
// assumptionRule 是前提里给前端的那份规则形状。
//
// 逻辑规则(and / or)把条件放在子规则里(例如「openspeedtest 集合 + udp + 443 端口 → 拒绝」),
// 而前端读的是顶层的 port / source_ip_cidr / rule_set …(RouteComparison.vue 的 assumptionLine),
// 顶层没有就显示成「目标端口为  时拒绝」——2026-12-11 真机上 main 就是这样,上游 v0.1.511 能显示出端口。
// 这里把子规则里的这几类条件提到顶层(原来的 rules 原样保留,信息不丢;只影响显示,不影响判定)。
var hoistKeys = []string{
	"port", "port_range", "source_ip_cidr", "source_mac_address",
	"rule_set", "ip_cidr", "ip_is_private", "ip_version",
}

func assumptionRule(rule map[string]any) map[string]any {
	out := publicRule(rule)
	subs, _ := rule["rules"].([]any)
	if len(subs) == 0 {
		return out
	}
	for _, s := range subs {
		m, _ := s.(map[string]any)
		if m == nil {
			continue
		}
		for _, k := range hoistKeys {
			v, ok := m[k]
			if !ok {
				continue
			}
			cur, has := out[k]
			if !has {
				out[k] = v
				continue
			}
			// 顶层已有同名键:两边都是列表就合并(例如两个子规则各带一个 rule_set),否则以顶层为准。
			a, aok := cur.([]any)
			b, bok := v.([]any)
			if aok && bok {
				out[k] = append(append([]any{}, a...), b...)
			}
		}
	}
	return out
}

// flattenGuardLogical 把 core 生成的「正向条件 + !(domain_regex 守卫)」logical AND 规则摊平成
// 511 penetration 响应里 matched.rule / assumption.rule 的普通规则形状:
//
//	logical{ rules:[{ip_cidr 或 rule_set …}, {domain_regex:[…], invert:true}], outbound } → {ip_cidr / rule_set …, outbound}
//
// 守卫只是让规则只对 IP 目标生效,不丢任何实际条件(和 evalRule 里 noDomain 守卫的判法一致)。
func flattenGuardLogical(rule map[string]any) (map[string]any, bool) {
	if t, _ := rule["type"].(string); t != "logical" {
		return nil, false
	}
	if mode, _ := rule["mode"].(string); mode != "and" {
		return nil, false
	}
	subs, _ := rule["rules"].([]any)
	if len(subs) == 0 {
		return nil, false
	}
	out := make(map[string]any, len(rule))
	for k, v := range rule {
		if k == NoResolveKey || k == "type" || k == "mode" || k == "rules" || k == "invert" {
			continue
		}
		out[k] = v
	}
	positive := 0
	for _, s := range subs {
		m, ok := s.(map[string]any)
		if !ok || m == nil {
			return nil, false
		}
		if inv, _ := m["invert"].(bool); inv {
			// core 的 noDomain 守卫只可能是 domain_regex + invert 两项;别的 invert 子规则保持原样
			if len(m) != 2 || m["domain_regex"] == nil {
				return nil, false
			}
			continue
		}
		if t2, _ := m["type"].(string); t2 == "logical" {
			return nil, false
		}
		for k, v := range m {
			if k == NoResolveKey {
				continue
			}
			if k == "invert" {
				if inv, _ := v.(bool); inv {
					return nil, false
				}
				continue
			}
			if cur, has := out[k]; has {
				a, aok := cur.([]any)
				b, bok := v.([]any)
				if aok && bok {
					out[k] = append(append([]any{}, a...), b...)
				} else {
					out[k] = v
				}
			} else {
				out[k] = v
			}
		}
		positive++
	}
	if positive == 0 {
		return nil, false
	}
	return out, true
}

func publicRule(rule map[string]any) map[string]any {
	if flat, ok := flattenGuardLogical(rule); ok {
		return flat
	}
	out := make(map[string]any, len(rule))
	for k, v := range rule {
		if k == NoResolveKey {
			continue
		}
		if subs, ok := v.([]any); ok && k == "rules" {
			list := make([]any, len(subs))
			for i, s := range subs {
				if m, ok := s.(map[string]any); ok {
					list[i] = publicRule(m)
				} else {
					list[i] = s
				}
			}
			v = list
		}
		out[k] = v
	}
	return out
}

func (e *evalCtx) evalRule(rule map[string]any) tri {
	// 只管 UDP 的条件放在逻辑规则的子规则里时(例如「openspeedtest 集合 + udp + 443 端口 → 拒绝」),
	// 和推算的这条 TCP 连接无关,这一项就算不满足——顶层规则是这么整条跳过的,子规则也该一样。
	// 以前子规则里的 network 被当成「已满足」,于是整条逻辑规则因为「缺端口」变成前提:
	// 真机上表现为徽标变「按前提推算」、还多一行「目标端口为  时拒绝」(端口在子规则里,前端读不到)。
	// 上游 v0.1.511 同一条查询的前提是 0 条(2026-12-11 真机对照)。
	if !ruleMatchesNetwork(rule, targetNetwork(e.t)) {
		return no
	}
	var res tri
	if t, _ := rule["type"].(string); t == "logical" {
		res = e.evalLogical(rule)
	} else {
		res = e.evalDefault(rule)
	}
	// 扁平化的 noDomain 守卫(domain_regex + invert 同时带 ip_cidr / ip_version / rule_set):
	// 462/511 的 penetration.mjs 不会把整条规则翻转,否则 IPv4 目标会先因 ip_version:6 判 miss,
	// 再被 invert 翻成 hit,误命中 v6 reject。普通逻辑/端口规则的 invert 仍然保留。
	inv, _ := rule["invert"].(bool)
	if inv {
		_, hasRegex := rule["domain_regex"]
		_, hasIP := rule["ip_cidr"]
		_, hasVer := rule["ip_version"]
		_, hasSet := rule["rule_set"]
		if hasRegex && (hasIP || hasVer || hasSet) {
			inv = false
		}
	}
	if inv {
		switch res {
		case yes:
			return no
		case no:
			return yes
		}
	}
	return res
}

func (e *evalCtx) evalLogical(rule map[string]any) tri {
	subs, _ := rule["rules"].([]any)
	and := rule["mode"] != "or"
	var anyUnknown, anyHard bool
	for _, s := range subs {
		m, _ := s.(map[string]any)
		if m == nil {
			continue
		}
		switch e.evalRule(m) {
		case no:
			if and {
				return no
			}
		case yes:
			if !and {
				return yes
			}
		case unknown:
			anyUnknown = true
		case hard:
			anyHard = true
		}
	}
	switch {
	case anyHard:
		return hard
	case anyUnknown:
		return unknown
	case and:
		return yes
	}
	return no
}

func (e *evalCtx) evalDefault(rule map[string]any) tri {
	var anyNo, anyUnknown, anyHard bool
	add := func(r tri) {
		switch r {
		case no:
			anyNo = true
		case unknown:
			anyUnknown = true
		case hard:
			anyHard = true
		}
	}
	keys := make([]string, 0, len(rule))
	for k := range rule {
		keys = append(keys, k)
	}
	sort.Strings(keys) // map 遍历顺序不定,按名字排,记下的前提和原因才稳定
	addrDone := false
	portDone := false
	noResolve, _ := rule[NoResolveKey].(bool)
	e.noAddr = noResolve && e.t.FakeIP && !e.dest().IsValid()
	e.fakeOnly = e.t.FakeIP && !e.dest().IsValid()
	e.domHit, e.ipHit = false, false
	// 目的条件(domain 组 / ip_cidr / ip_is_private / rule_set)之间是「或」,其余条件(source_* / port /
	// ip_version 等)和它们是「且」——上游 v0.1.511 的 api/penetration.mjs 就是这么算的:先算出 destMatch
	// (任何一个目的条件对上「域名或它解析出的地址」就算对上),再用 Nd() 把其余条件逐项核对。
	// 真机证据:内联后的节点直连规则同时带 domain 和 ip_cidr,查 IP 目标 42.200.177.31(只有 ip_cidr
	// 能对上)511 照样命中;查节点域名时 domain 和 ip_cidr 都列进 entries。
	var destYes, destUnknown, destHard, hasDest bool
	mark := func(r tri, byIP bool) {
		switch r {
		case yes:
			destYes = true
			if byIP {
				e.ipHit = true
			} else {
				e.domHit = true
			}
		case unknown:
			destUnknown = true
		case hard:
			destHard = true
		}
	}
	for _, k := range keys {
		val := rule[k]
		if skipKeys[k] || empty(val) {
			continue
		}
		switch k {
		case "domain", "domain_suffix", "domain_keyword", "domain_regex":
			if !addrDone { // 这四个是同一组,任意一个命中即可
				addrDone = true
				hasDest = true
				if !e.t.IsIP() && dnsdecide.MatchAddr(rule, e.t.Domain) {
					mark(yes, false)
				}
			}
		case "ip_cidr":
			hasDest = true
			mark(e.evalCIDR(val), true)
		case "ip_is_private":
			hasDest = true
			want, _ := val.(bool)
			if a := e.dest(); a.IsValid() {
				if nonPublic(a) == want {
					mark(yes, true)
				}
			}
			// 手写的 ip_is_private 和一个解析不出地址的域名撞上的机会极小:按「不命中」算,不记成
			// 「缺目标 IP」的前提(上游 v0.1.462 的 api/penetration.mjs 就是这么写的,v0.1.511 同口径:
			// 真机上查不出来的域名,上游的前提是 0 条)。
		case "ip_version":
			if a := e.dest(); a.IsValid() {
				add(boolTri(matchIPVersion(val, a)))
			} else {
				e.need(NeedIPVersion)
				add(unknown)
			}
		case "rule_set":
			hasDest = true
			if destYes {
				continue // 别的目的条件已经对上了,规则集不用再看(上游同样只在 destMatch 没对上时才查规则集)
			}
			mark(e.evalRuleSets(val), true)
		case "source_ip_cidr", "source_ip_is_private":
			e.need(NeedSourceIP)
			add(unknown)
		case "source_mac_address":
			e.need(NeedSourceMAC)
			add(unknown)
		case "port", "port_range":
			if portDone {
				continue
			}
			portDone = true
			if e.t.Port > 0 {
				add(boolTri(portMatches(rule, e.t.Port)))
			} else {
				e.need(NeedPort)
				add(unknown)
			}
		default:
			add(no) // 入站、协议、clash_mode 等描述连接来历的条件:见包注释
		}
	}
	if destYes && e.ipHit && !e.domHit && !e.t.IsIP() {
		e.via = true // 域名没对上、靠解析出的地址对上的:告诉界面「这条是按地址命中的」
	}
	// 目的条件确定不满足(一个都没对上、也没有判断不了的)时整条规则就不命中,其余条件缺不缺都不记前提
	// (上游 Nd() 里 destMatch === false 直接判 miss)。
	destNo := hasDest && !destYes && !destUnknown && !destHard
	switch {
	case destNo:
		return no
	case anyNo: // 有一个不满足就不用管判断不了的了
		return no
	case anyHard:
		return hard
	case anyUnknown:
		return unknown
	case destYes || !hasDest:
		return yes
	case destHard:
		return hard
	case destUnknown:
		return unknown
	}
	return no
}

func (e *evalCtx) evalCIDR(val any) tri {
	ip := e.dest()
	if !ip.IsValid() {
		// 手写的 ip_cidr 同 ip_is_private:没有目的地址就按「不命中」算,不记前提(见上面的说明)。
		return no
	}
	for _, s := range strs(val) {
		if pf, err := parseCIDROrAddr(s); err == nil && pf.Contains(ip) {
			return yes
		}
	}
	return no
}

func (e *evalCtx) evalRuleSets(val any) tri {
	out := no
	for _, tag := range strs(val) {
		var m bool
		var err error
		if e.t.IsIP() {
			m, err = e.sets.MatchIP(e.ctx, tag, e.t.IP)
		} else {
			m, err = e.sets.Match(e.ctx, tag, e.t.Domain)
			if m {
				e.domHit = true
			}
			if !m && e.t.DestIP.IsValid() && (err == nil || errors.Is(err, dnsdecide.ErrSetPartial)) {
				// 域名没中(规则集里只能按 IP 判的那部分也读得出来):再按终端会连的那个地址比一遍,判法和 IP 目标一样
				// (读不出来 / 判断不了就是没能检查)
				if m, err = e.sets.MatchIP(e.ctx, tag, e.t.DestIP.Unmap()); m {
					e.viaDest(yes)
				}
			}
		}
		switch {
		case m:
			return yes
		case err == nil:
		case e.noAddr && errors.Is(err, dnsdecide.ErrSetPartial):
			// no-resolve 规则、连接只有域名:规则集里按 IP 判的部分一定不命中
		case e.fakeOnly && errors.Is(err, dnsdecide.ErrSetPartial):
			// 连接拿的是占位地址:内核只按域名判,规则集里按 IP 判的部分不参与,确认不命中
		case !e.t.IsIP() && !e.t.DestIP.IsValid() && errors.Is(err, dnsdecide.ErrSetPartial):
			// 规则集读得出来,但里面有只能按 IP 判的规则:缺的是目标 IP
			e.need(NeedDestIP)
			if out == no {
				out = unknown
			}
		default:
			if e.err == "" {
				e.err = errText(tag, err)
			}
			out = hard
		}
	}
	return out
}

func errText(tag string, err error) string {
	msg := err.Error()
	if strings.Contains(msg, tag) {
		return msg
	}
	return "规则集 " + tag + ":" + msg
}

func boolTri(b bool) tri {
	if b {
		return yes
	}
	return no
}

// nonPublic 对应 ip_is_private:私有、回环、链路本地、组播、未指定地址都算。
func nonPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func matchIPVersion(val any, ip netip.Addr) bool {
	want := 4
	if !ip.Unmap().Is4() {
		want = 6
	}
	var items []any
	switch x := val.(type) {
	case []any:
		items = x
	default:
		items = []any{x}
	}
	for _, it := range items {
		switch n := it.(type) {
		case float64:
			if int(n) == want {
				return true
			}
		case int:
			if n == want {
				return true
			}
		case string:
			if n == fmt.Sprint(want) {
				return true
			}
		}
	}
	return false
}

func parseCIDROrAddr(s string) (netip.Prefix, error) {
	if pf, err := netip.ParsePrefix(s); err == nil {
		return pf.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	}
	return false
}

func strs(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
