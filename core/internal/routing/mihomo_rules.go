package routing

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// mihomoTargetRules:站点集、前置自定义分流、终端分流、订阅 / 节点直连 → Mihomo 的 rules 字符串。
//
// 调用形状取自上游 v0.1.462 的 Node:入参 {routing, providers, ruleLists, targets, directDomains, directCIDRs,
// terminalRoutes, sections},返回 {rules, firstTerminal, endTerminal, directTerminal, firstPolicy}。
//
// 【推断,待真机核对】规则表各段怎么排没有明文,下面的排法是从 Node 对四个下标的用法反推的:
//
//	[firstTerminal, endTerminal)   「严格」终端分流(出口是节点 / 组,Node 给的 strict=true)——排最前,压过前置自定义
//	[endTerminal, directTerminal)  前置自定义分流(Node 把这一段的域名规则收进终端 DNS 的豁免名单)
//	[directTerminal, firstPolicy)  内网 / NTP / 订阅节点直连 + 其余终端分流(直连、拒绝、不进内核);分流 DNS 规划跳过这一段
//	[firstPolicy, 末尾)            站点集(按用户排的顺序),最后一条 MATCH 是兜底
//
// 与 sing-box 的顺序(前置自定义最前、终端分流在站点集之前)不同。要改排法只改 MihomoTargetRules 末尾的拼接顺序和下标。
// 不在这里做的:IPv6 / QUIC 拒绝(Node 逐条插)、入口 IN-NAME 规则、fake-ip / 流量检测的前置规则。

var escapeRe = regexp.MustCompile("[,()\\x00-\\x1f\\x7f-\\x9f]")

const escapedPrefix = "~openbox~"

// encodeTarget:出口名里有逗号 / 括号 / 控制字符、首尾空白,或本身以 ~openbox~ 开头时,
// 用 ~openbox~ + base64url 写(内核解析规则时会还原),否则原样。
func encodeTarget(name string) string {
	if strings.HasPrefix(name, escapedPrefix) || strings.TrimSpace(name) != name || escapeRe.MatchString(name) {
		return escapedPrefix + base64.RawURLEncoding.EncodeToString([]byte(name))
	}
	return name
}

type terminalRoute struct {
	Match    string   `json:"match"`
	Outbound string   `json:"outbound"`
	Bypass   bool     `json:"bypass"`
	Strict   bool     `json:"strict"`
	Sources  []string `json:"sources"`
	Macs     []string `json:"macs"`
}

// MihomoRulesResult 是 mihomoTargetRules 的返回。
type MihomoRulesResult struct {
	Rules          []string `json:"rules"`
	FirstTerminal  int      `json:"firstTerminal"`
	EndTerminal    int      `json:"endTerminal"`
	DirectTerminal int      `json:"directTerminal"`
	FirstPolicy    int      `json:"firstPolicy"`
}

// ipOnlyRule 把一条 IP 条件(match 里已经带了 no-resolve)包成「连接没有域名时才算」的规则:
// `AND,((NOT,((DOMAIN-REGEX,^.+$))),(<match>)),<target>`。
// 写法与上游 v0.1.511 的 mihomo.yaml 一致(2026-12-11 在 .5 上逐条核过)。
func ipOnlyRule(match, target string) string {
	return "AND,((NOT,((DOMAIN-REGEX,^.+$))),(" + match + "))," + target
}

// policyRuleSetTags 把站点集引用的规则集按域名类 / IP 类分开(顺序沿用站点集里的顺序)。
func policyRuleSetTags(p Policy, l ruleLists) (domain, ip []string) {
	for _, t := range routeRulesetTags(p.Rulesets, l) {
		if isIPRuleSetTag(t) {
			ip = append(ip, t)
		} else {
			domain = append(domain, t)
		}
	}
	return domain, ip
}

// normalizeCIDR 把 CIDR 规整成网络地址(74.125.250.129/24 → 74.125.250.0/24),
// 与上游 v0.1.511 的 mihomo.yaml 一致。解析失败原样返回,交给内核报错。
func normalizeCIDR(s string) string {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		return s
	}
	return p.Masked().String()
}

// MihomoTargetRules 的入参见上。
func MihomoTargetRules(args any) (*MihomoRulesResult, error) {
	if err := ValidatePolicyIPCIDR(jsx.Get(args, "routing")); err != nil {
		return nil, err
	}
	conf := normalizeRouting(jsx.Get(args, "routing"))
	lists := parseRuleLists(jsx.Get(args, "ruleLists"))
	kinds, _ := jsx.Get(args, "providers").(map[string]any)
	targets, _ := jsx.Get(args, "targets").(map[string]any)
	targetOf := func(name string) (string, bool) {
		v, ok := targets[name].(string)
		return v, ok
	}
	strs := func(key string) []string {
		out := []string{}
		if l, ok := jsx.Get(args, key).([]any); ok {
			for _, x := range l {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	policyDirectCIDRs := privatePolicyPunchCIDRs(conf, strs("localSubnets"))
	type subProxyRoute struct {
		Outbound string   `json:"outbound"`
		Domains  []string `json:"domains"`
		CIDRs    []string `json:"cidrs"`
	}
	var subProxyRoutes []subProxyRoute
	if raw := jsx.Get(args, "subscriptionProxyRoutes"); !jsx.Nullish(raw) {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &subProxyRoutes); err != nil {
			return nil, fmt.Errorf("subscriptionProxyRoutes: %w", err)
		}
	}
	var terminals []terminalRoute
	if raw := jsx.Get(args, "terminalRoutes"); !jsx.Nullish(raw) {
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &terminals); err != nil {
			return nil, fmt.Errorf("terminalRoutes: %w", err)
		}
	}

	// 一条 sing-box 风格的匹配条件 → 若干条 Mihomo 规则(同一出口,OR 关系)。
	// IP 类一律带 no-resolve:只管已经是 IP 的连接,不为了匹配 IP 规则去解析域名(对应 sing-box 里 ip 规则只看没有域名的连接)。
	//
	// 另外 IP 条件还要套一层「连接没有域名」的前提(上游 v0.1.511 的 mihomo.yaml 就是这么写的,2026-12-11 真机核过):
	//
	//	AND,((NOT,((DOMAIN-REGEX,^.+$))),(RULE-SET,geoip-cloudflare,no-resolve)),国外
	//
	// sing-box 的 IP 规则本来就只看没有域名的连接;只写 no-resolve 时,mihomo 会拿嗅探出来的域名 + 目的 IP
	// 去比 IP 规则,于是 example.com 这种「有域名、解析到 Cloudflare」的连接被 geoip-cloudflare 截走
	// (真机:上游走兜底「其他 → 直连」,自研走「国外」)。
	convert := func(m map[string]any, target string) ([]string, error) {
		var out []string
		t := encodeTarget(target)
		for _, p := range [][2]string{{"domain", "DOMAIN"}, {"domain_suffix", "DOMAIN-SUFFIX"}, {"domain_keyword", "DOMAIN-KEYWORD"}} {
			if l, ok := m[p[0]].([]string); ok {
				for _, v := range l {
					out = append(out, p[1]+","+v+","+t)
				}
			}
		}
		if l, ok := m["ip_cidr"].([]string); ok {
			for _, v := range l {
				out = append(out, ipOnlyRule("IP-CIDR,"+normalizeCIDR(v)+",no-resolve", t))
			}
		}
		if l, ok := m["port"].([]int); ok {
			for _, v := range l {
				out = append(out, fmt.Sprintf("DST-PORT,%d,%s", v, t))
			}
		}
		if l, ok := m["port_range"].([]string); ok {
			for _, v := range l {
				out = append(out, "DST-PORT,"+strings.ReplaceAll(v, ":", "-")+","+t)
			}
		}
		// 规则集排在域名 / IP / 端口之后(511 的 Speed 段:域名 → ip_cidr → 规则集)。
		if tags, ok := m["rule_set"].([]string); ok {
			for _, tag := range tags {
				kind, ok := kinds[tag].(string)
				if !ok {
					return nil, fmt.Errorf("mihomo 不支持规则集 %s", tag)
				}
				if kind == "ipcidr" {
					out = append(out, ipOnlyRule("RULE-SET,"+tag+",no-resolve", t))
				} else {
					out = append(out, "RULE-SET,"+tag+","+t)
				}
			}
		}
		return out, nil
	}

	var strict, custom, direct, policies []string

	// 前置自定义分流
	if customPolicyActive(conf.Custom) {
		for _, rule := range conf.Custom.Rules {
			name := rule.Outbound
			target, ok := targetOf(name)
			if !ok {
				continue // 出口不认识:和 sing-box 一样整行跳过
			}
			for _, part := range customRuleParts(rule, lists, name) {
				rs, err := convert(part.rule, target)
				if err != nil {
					return nil, err
				}
				custom = append(custom, rs...)
			}
		}
	}

	// 内网 / NTP / 订阅节点直连
	// 内网那条上游写的是小写 `GEOIP,lan`(2026-12-11 真机核过),不套「没有域名」的前提。
	directTarget, ok := targetOf("direct")
	if !ok {
		directTarget = "DIRECT"
	}
	dt := encodeTarget(directTarget)
	lanRule := "GEOIP,lan," + dt + ",no-resolve"
	if len(policyDirectCIDRs) > 0 {
		lanRule = "AND,((GEOIP,lan,no-resolve)"
		for _, c := range policyDirectCIDRs {
			lanRule += ",(NOT,((IP-CIDR," + normalizeCIDR(c) + ",no-resolve)))"
		}
		lanRule += ")," + dt
	}
	direct = append(direct, lanRule, "AND,((NETWORK,udp),(DST-PORT,123)),"+dt)
	// 上游 v0.1.511 写死的三条订阅加速域名直连(462 没有,509 起新增)。
	for _, d := range ghfastDirectDomains {
		direct = append(direct, "DOMAIN,"+d+","+dt)
	}
	for _, d := range strs("directDomains") {
		direct = append(direct, "DOMAIN,"+d+","+dt)
	}
	for _, c := range strs("directCIDRs") {
		// 511 的 mihomo.yaml 对 v4/v6 一律写 IP-CIDR(含 /128),并把网段规整到网络地址;
		// 462/自研此前对 v6 写 IP-CIDR6、保留 74.125.250.129/24 这样的主机位。
		direct = append(direct, ipOnlyRule("IP-CIDR,"+normalizeCIDR(c)+",no-resolve", dt))
	}
	// 订阅代理出口(512):关闭官网直连或订阅链接直连的域名走订阅指定的 proxyOutbound。
	for _, pr := range subProxyRoutes {
		target, ok := targetOf(pr.Outbound)
		if !ok || pr.Outbound == "direct" || pr.Outbound == "block" {
			continue
		}
		t := encodeTarget(target)
		for _, d := range pr.Domains {
			direct = append(direct, "DOMAIN,"+d+","+t)
		}
		for _, c := range pr.CIDRs {
			direct = append(direct, ipOnlyRule("IP-CIDR,"+normalizeCIDR(c)+",no-resolve", t))
		}
	}

	// 终端分流:严格的排最前,其余跟在直连后面
	for _, tr := range terminals {
		target, ok := targetOf(tr.Outbound)
		if tr.Outbound == "" || !ok {
			continue
		}
		t := encodeTarget(target)
		var rs []string
		if tr.Match == "mac" {
			for _, m := range tr.Macs {
				rs = append(rs, "OPENBOX-SRC-MAC,"+m+","+t)
			}
		} else {
			for _, s := range tr.Sources {
				rs = append(rs, "SRC-IP-CIDR,"+s+","+t)
			}
		}
		// 511 实测(.5):严格终端规则(出口是节点 / 组)与所有按 MAC 认的终端规则都排在自定义分流前面
		// (严格段);只有非严格、按 IP 认的终端规则(直连 / 拒绝 / 不进内核)跟在直连主机后面。
		if tr.Strict || tr.Match == "mac" {
			strict = append(strict, rs...)
		} else {
			direct = append(direct, rs...)
		}
	}

	// 目标覆写(511 增量):按列表顺序排在站点集规则之前;出口是该站点集(selector 名)
	for _, ov := range conf.TargetOverrides {
		policy, _, ok := activePolicyByID(conf.ActivePolicies, ov.PolicyID)
		if !ok {
			continue
		}
		target, ok := targetOf(policy.Name)
		if !ok {
			continue
		}
		var m map[string]any
		if a, isIP := ov.IPAddr(); isIP {
			m = map[string]any{"ip_cidr": []string{netip.PrefixFrom(a, a.BitLen()).String()}}
		} else {
			m = map[string]any{"domain": []string{ov.Target}}
		}
		rs, err := convert(m, target)
		if err != nil {
			return nil, err
		}
		policies = append(policies, rs...)
	}

	// 站点集:每个拆成「看域名」「看 IP」「看端口」三份,按用户排的顺序
	for _, policy := range conf.ActivePolicies {
		target, ok := targetOf(policy.Name)
		if !ok {
			continue
		}
		domain, ip, port := policyRouteMatches(policy, lists)
		delete(domain, "rule_set")
		delete(ip, "rule_set")
		for _, m := range []map[string]any{domain, ip, port} {
			if m == nil {
				continue
			}
			rs, err := convert(m, target)
			if err != nil {
				return nil, err
			}
			policies = append(policies, rs...)
		}
		// 规则集排在域名 / IP / 端口之后(511 的 Speed 段:域名 → ip_cidr → 规则集);
		// 域名类规则集在前、IP 类在后(511 的国内段:geosite-cn → geoip-cn)。
		dTags, iTags := policyRuleSetTags(policy, lists)
		for _, tags := range [][]string{dTags, iTags} {
			if len(tags) == 0 {
				continue
			}
			rs, err := convert(map[string]any{"rule_set": tags}, target)
			if err != nil {
				return nil, err
			}
			policies = append(policies, rs...)
		}
	}
	fb, ok := targetOf(conf.Fallback.Name)
	if !ok {
		return nil, fmt.Errorf("fallback %q is not a known outbound", conf.Fallback.Name)
	}
	policies = append(policies, "MATCH,"+encodeTarget(fb))

	res := &MihomoRulesResult{FirstTerminal: 0}
	res.EndTerminal = len(strict)
	res.DirectTerminal = res.EndTerminal + len(custom)
	res.FirstPolicy = res.DirectTerminal + len(direct)
	res.Rules = append(append(append(append([]string{}, strict...), custom...), direct...), policies...)
	return res, nil
}
