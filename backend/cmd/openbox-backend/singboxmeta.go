package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsdecide"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/routedecide"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// 这里构造上游 v0.1.511 sing-box config.meta.json 的三个结构段:
//   - flip:热切换开关状态(策略名→开关 tag、开关状态、入口旁路动态集内容);
//   - dnsUpstreamRoutes:每个 dns-proxy 上游服务器的分流去向(命中规则 / 归属 / 是否拒绝);
//   - buildInputs:这次部署的输入快照(deploySide / directHosts / selections / nativeBypass 等)。

// trimmedCIDRHash 是 526 flip.bypassContent 对裁剪过集合的指纹:sha1(cidrs.join("\n")) 前 16 位,
// 与上游 kernel.trimmedCIDRHash 一致(真机 .5 的 geoip-cn / geoip-private 逐字核过)。
func trimmedCIDRHash(cidrs []string) string {
	sum := sha1.Sum([]byte(strings.Join(cidrs, "\n")))
	return "sha:" + hex.EncodeToString(sum[:])[:16]
}

// buildFlipMeta 组装 flip 段。bypassContent:未放行=placeholder;放行且裁剪过=sha:<16位>;
// 放行整份=full(462 起沿用的标记,526 只把 trimmed 改成了内容指纹)。
func buildFlipMeta(built *singbox.Built) map[string]any {
	names := map[string]any{}
	flags := map[string]any{}
	bypass := map[string]any{}
	content := map[string]any{}
	if built != nil {
		for k, v := range built.FlipNames {
			names[k] = v
		}
		for k, v := range built.FlipFlags {
			flags[k] = v
		}
		for _, tag := range built.FlipBypassCandidates {
			full := false
			var trimmed []string
			if built.Bypass != nil {
				full, trimmed = built.Bypass.Approved(tag)
			}
			bypass[tag] = full
			switch {
			case !full:
				content[tag] = "placeholder"
			case len(trimmed) > 0:
				content[tag] = trimmedCIDRHash(trimmed)
			default:
				content[tag] = "full"
			}
		}
	}
	return map[string]any{
		"bypass":        bypass,
		"bypassContent": content,
		"bypassMode":    "static",
		"flags":         flags,
		"mode":          "hot",
		"names":         names,
	}
}

type dnsRuleOwnerEntry struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Index int    `json:"index"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

func dnsRuleOwnersOf(v any) []dnsRuleOwnerEntry {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var list []dnsRuleOwnerEntry
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return list
}

// ownerAtRule 按 dnsRuleOwners 的 [from,to) 区间找命中规则属于哪个策略/兜底
// (上游 dnsUpstreamRoutes[].owner:{kind,name})。
func ownerAtRule(owners []dnsRuleOwnerEntry, idx int) map[string]any {
	for _, o := range owners {
		if idx >= o.From && idx < o.To {
			return map[string]any{"kind": o.Kind, "name": o.Name}
		}
	}
	return map[string]any{"kind": "", "name": ""}
}

// routeChainOf 从命中的出站开始,按选中项一路跟到最终出站(上游 buildInputs.dnsUpstreamRoutes[].chain)。
func routeChainOf(selections map[string]any, outbound, directTag, blockTag string) []any {
	chain := []any{}
	seen := map[string]bool{}
	cur := outbound
	for i := 0; i < 8 && cur != "" && !seen[cur]; i++ {
		chain = append(chain, cur)
		seen[cur] = true
		if cur == directTag || cur == blockTag {
			break
		}
		next, _ := selections[cur].(string)
		if next == "" || next == cur {
			break
		}
		cur = next
	}
	return chain
}

func anyIntOf(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	}
	return 0, false
}

func anyListOf(v any) []any {
	if l, ok := v.([]any); ok && l != nil {
		return l
	}
	if l, ok := v.([]string); ok {
		out := make([]any, 0, len(l))
		for _, s := range l {
			out = append(out, s)
		}
		return out
	}
	return []any{}
}

func strAnyList(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// buildDNSUpstreamRoutes 给每个 dns-proxy 上游服务器算一次分流决策。
// 返回 top(顶层 dnsUpstreamRoutes:不带 chain)与 withChain(buildInputs 里带 chain 的那份)。
func buildDNSUpstreamRoutes(ctx context.Context, built *singbox.Built, singBoxBin, tmpDir string) (top []any, withChain []any) {
	top, withChain = []any{}, []any{}
	if built == nil || built.Config == nil {
		return
	}
	cfg := built.Config
	dns, _ := cfg["dns"].(map[string]any)
	if dns == nil {
		return
	}
	servers := anyListOf(dns["servers"])
	sets := (&dnsdecide.FileSets{SingBox: singBoxBin, TmpDir: tmpDir}).Bind(dnsdecide.SetDefsFromConfig(cfg))
	view, err := routedecide.FromConfig(cfg)
	if err != nil {
		return
	}
	directTag, blockTag := built.Builtin.Direct, built.Builtin.Block
	if directTag == "" {
		directTag = "direct"
	}
	if blockTag == "" {
		blockTag = "block"
	}
	owners := dnsRuleOwnersOf(built.DNSRuleOwners)
	for _, sv := range servers {
		s, ok := sv.(map[string]any)
		if !ok {
			continue
		}
		tag, _ := s["tag"].(string)
		if tag != "dns-proxy" && !strings.HasPrefix(tag, "dns-proxy__") {
			continue
		}
		raw, _ := s["server"].(string)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var target routedecide.Target
		if ip, err := netip.ParseAddr(raw); err == nil {
			target = routedecide.Target{IP: ip.Unmap()}
		} else {
			target = routedecide.Target{Domain: strings.ToLower(strings.TrimSuffix(raw, "."))}
		}
		d := routedecide.Decide(ctx, view, sets, target)
		if d.MatchError != "" {
			continue
		}
		idx := -1
		if d.Index != nil {
			idx = *d.Index
		}
		reject := d.Action == "reject" || d.Outbound == blockTag
		proto, _ := s["type"].(string)
		port := 53
		if p, ok := anyIntOf(s["server_port"]); ok {
			port = p
		}
		item := map[string]any{
			"outbound":  d.Outbound,
			"owner":     ownerAtRule(owners, idx),
			"port":      port,
			"protocol":  proto,
			"reject":    reject,
			"ruleIndex": idx,
			"server":    raw,
		}
		top = append(top, item)
		with := make(map[string]any, len(item)+1)
		for k, v := range item {
			with[k] = v
		}
		with["chain"] = routeChainOf(built.Selections, d.Outbound, directTag, blockTag)
		withChain = append(withChain, with)
	}
	return top, withChain
}

func directHostListsOf(v any) (domains, cidrs []any) {
	m, _ := v.(map[string]any)
	pick := func(key string) []any {
		list := anyListOf(m[key])
		out := []any{}
		for _, x := range list {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return pick("domains"), pick("cidrs")
}

// buildBuildInputs 组装 buildInputs(上游部署输入快照)。filterEnabled = profile.dns.filter.enabled
// (462 明文 ko:只有 DNS 过滤开着才让 dnsmasq 记查询日志)。
func buildBuildInputs(prof map[string]any, built *singbox.Built, firstLayer map[string]any, routesWithChain []any, filterEnabled bool) map[string]any {
	ports, mode := activeBypassPortsOf(prof)
	if routesWithChain == nil {
		routesWithChain = []any{}
	}
	selections := map[string]any{}
	var domains, cidrs []any
	var local, systemDns []any
	if built != nil {
		// 上游 selections 只记「可选择的组」(selector):运行内核的 urltest 组(如 所有-自动)不进去。
		selectorTags := selectorTagsOf(built.Config)
		for k, v := range built.Selections {
			if len(selectorTags) > 0 && !selectorTags[k] {
				continue
			}
			selections[k] = v
		}
		domains, cidrs = directHostListsOf(built.DirectHosts)
		local = strAnyList(built.LocalSubnets)
		systemDns = strAnyList(built.SystemDNS)
	} else {
		domains, cidrs = []any{}, []any{}
		local, systemDns = []any{}, []any{}
	}
	nativeBypass := map[string]any{}
	if fl, ok := firstLayer["nativeBypass"].(map[string]any); ok {
		for k, v := range fl {
			nativeBypass[k] = v
		}
	}
	// buildInputs.nativeBypass 是解析后的原始结论(526 里不带 firstLayer 才有的 via)。
	delete(nativeBypass, "via")
	return map[string]any{
		"autoRedirectFallback": false,
		"clientBindings":       map[string]any{},
		"deploySide": map[string]any{
			"bypassPorts": map[string]any{"ports": ports, "portsMode": mode},
			"queryLog":    filterEnabled,
			"tcpMss":      mihomo.TunOf(prof).TCPMSS,
		},
		"directHostCidrs":   cidrs,
		"directHostDomains": domains,
		"dnsUpstreamRoutes": routesWithChain,
		"localSubnets":      local,
		"nativeBypass":      nativeBypass,
		"selections":        selections,
		"systemDns":         systemDns,
	}
}

// selectorTagsOf 取配置里 type=selector 的出站 tag 集合(上游 selections 只收这些组)。
func selectorTagsOf(cfg map[string]any) map[string]bool {
	out := map[string]bool{}
	if cfg == nil {
		return out
	}
	for _, o := range anyListOf(cfg["outbounds"]) {
		m, ok := o.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t == "selector" {
			if tag, _ := m["tag"].(string); tag != "" {
				out[tag] = true
			}
		}
	}
	return out
}
