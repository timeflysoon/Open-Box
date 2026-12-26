package routetest

import (
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// ConnView 是内核连接表里一条连接,按前端要的样子整理后的视图(route-test 的 exit 和 terminal-test 的 kernel 共用)。
type ConnView struct {
	Chains        []string // 路由选中的在前、最终出口在后(Clash API 给的顺序是反的)
	Rule          string
	RulePayload   string
	DestinationIP string
	Host          string
	NoDomain      bool   // 命中的是只管没有域名的连接的 IP 规则,见 noDomainRule / mihomoRuleText
	ViaProxy      bool   // 最终出口不是 direct 类型的出站
	Owner         *Owner // 命中规则的归属(站点集 / 内置规则),见 owner.go
}

// ViewConfig 是整理一条连接时与内核有关的上下文。两个内核的 Clash API 形状一样,写法不一样:
//   - sing-box 的 rule 本身就是一句能看的说明(`rule_set=[...] => route(...)`),rulePayload 为空;
//     mihomo 的 rule 只有类型名(RuleSet / Domain / AND),内容在 rulePayload 里,见 mihomoRuleText;
//   - 内置出站:mihomo 固定叫 DIRECT / REJECT,而配置里(和 sing-box 那边)用的是用户给的名字。
//
// 界面只该看到一句能读懂的话、一个说得出的名字,这些差别在这里抹平。
type ViewConfig struct {
	Mihomo bool   // 内核是 mihomo
	Direct string // 内置直连在配置里的名字(DIRECT 换成它);空 = 原样
	Block  string // 内置拒绝在配置里的名字(REJECT 换成它);空 = 原样
	// UnlockMeta 是 config.meta.json 的解锁派生元数据:展示前把 __uf: 包装/派生 tag 换回策略/组名。
	UnlockMeta map[string]any
}

// chainName 把内核链路里的内置出站点换成配置里的名字。
func (c ViewConfig) chainName(tag string) string {
	if c.Mihomo {
		switch tag {
		case "DIRECT":
			if c.Direct != "" {
				return c.Direct
			}
		case "REJECT", "REJECT-DROP":
			if c.Block != "" {
				return c.Block
			}
		}
	}
	return tag
}

// isBuiltinLeaf 判断一条链的末尾是不是内置的直连 / 拒绝出站:内核原本的名字(DIRECT / REJECT)
// 或配置里的名字(直连 / 拒绝)。上游判 viaProxy 用的就是「末尾既不是直连也不是拒绝」
// (api/route-test.mjs:`leaf !== tags.direct && leaf !== tags.block`),拒绝的连接因此不算走代理。
func (c ViewConfig) isBuiltinLeaf(raw, mapped string) bool {
	if raw == unlockfilter.BlockTag {
		return true
	}
	switch raw {
	case "DIRECT", "REJECT", "REJECT-DROP":
		return true
	}
	if mapped == "" {
		mapped = raw
	}
	if c.Direct != "" && mapped == c.Direct {
		return true
	}
	return c.Block != "" && (mapped == c.Block || raw == c.Block)
}

// headBuiltin 判断链路的**第一跳**是不是内置的直连 / 拒绝(内核原本的名字 DIRECT / REJECT,
// 或配置里的名字)。返回 (是不是内置, 是不是拒绝)。
func (c ViewConfig) headBuiltin(raw, mapped string) (bool, bool) {
	if mapped == "" {
		mapped = raw
	}
	switch raw {
	case "REJECT", "REJECT-DROP":
		return true, true
	case "DIRECT":
		return true, false
	}
	if c.Block != "" && (mapped == c.Block || raw == c.Block) {
		return true, true
	}
	if c.Direct != "" && (mapped == c.Direct || raw == c.Direct) {
		return true, false
	}
	return false, false
}

// ViewOf 整理一条连接。连接没有链(还没选出口)返回 false。direct 是配置里所有 direct 出站的名字。
func ViewOf(c *singbox.KernelConn, direct []string, cfg ViewConfig) (ConnView, bool) {
	if c == nil || len(c.Chains) == 0 {
		return ConnView{}, false
	}
	chains := make([]string, 0, len(c.Chains))
	for i := len(c.Chains) - 1; i >= 0; i-- {
		chains = append(chains, cfg.chainName(c.Chains[i]))
	}
	if len(cfg.UnlockMeta) > 0 {
		chains = unlockfilter.CleanDisplayChain(chains, cfg.UnlockMeta).Chain
	}
	rule, noDomain := stripRuleGuards(c.Rule)
	if cfg.Mihomo {
		// mihomo 只给类型名和内容,规则是一段 `类型(内容)`;内容里带「连接没有域名才算命中」那层
		// AND 时(mihomo 配置里 IP 规则都套了它,见 core 的 mihomo_rules.go)顺便把 noDomain 认出来。
		// 不带那层的就是普通规则(例如开头的 198.19.0.0/16 REJECT),不算「只管没有域名的连接」——
		// 上游 v0.1.511 在这两种情形下给的就是这个差别,别按目标是不是 IP 猜。
		rule, noDomain = mihomoRuleText(c.Rule, c.RulePayload)
	}
	dest := c.DestIP
	if dest == "" {
		dest = c.RemoteDestIP // mihomo 走 fake-ip 时真地址只记在这里
	}
	return ConnView{
		Chains: chains, Rule: rule, RulePayload: c.RulePayload, DestinationIP: dest, Host: c.Host,
		NoDomain: noDomain,
		// 判「出口是不是直连」要用内核原来的名字:direct 是配置里的 direct 出站名(mihomo 下就是 DIRECT)。
		// 拒绝的连接也不算走代理(上游:leaf 既不是直连也不是拒绝才算)。
		ViaProxy: !contains(direct, c.Chains[0]) && !cfg.isBuiltinLeaf(c.Chains[0], chains[len(chains)-1]),
		// 归属按链路第一跳定(上游 v0.1.511 的 exit.owner 就是这么给的,见 owner.go)。
		// 内核给的链是「实际出口在前」,所以第一跳是它的**最后**一项(反序之后才是 chains[0])。
		Owner: ownerOf(c.Chains[len(c.Chains)-1], chains[0], rule, c.RulePayload, cfg),
	}, true
}
