// Package clientbuild 把「路由器自己用的内核配置」改写成「手机上跑的那份」(Open-Box App 的本地分流)。
//
// 对齐上游 v0.1.462 的 engine/client-config.mjs + engine/client-build.mjs:
// 不另写一套生成器 —— 部署用的那个入口(singbox.Generator.BuildWith)带上 clientProfilePatch 生成一份,
// 再用 Template 改写成客户端模板;路由器自己的配置代码一行没动,路由器配置逐字不变由构造保证。
// 模板里没有 inbounds / experimental / log:这些由客户端按平台自己补。
package clientbuild

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// ClientFakeIPV4 是客户端 FakeIP 缺省段（上游 530 #1145），可被档案 clientFakeIpRange 覆盖。
	ClientFakeIPV4 = "198.19.0.0/16"
	// RouterFakeIPV4 是上游 530 路由器侧的缺省 FakeIP 段（用于冲突提示与 App 同步字段）。
	RouterFakeIPV4 = "198.18.0.0/16"
	// ClientRulesetDir / ClientFlipDir / ClientCacheFile 是客户端内核工作目录下的相对路径。
	ClientRulesetDir = "rulesets"
	ClientFlipDir    = "flip"
	ClientCacheFile  = "cache.db"
	// EngineVersion 是客户端引擎的基础版本;实际值由 EngineVersionFor 按档案/分组特性计算(10~13)。
	EngineVersion = 10
)

// FlipTagPrefix / FlipFallbackTag / FlipBypassPrefix / FlipNeedPrefix 是热切换开关规则集的命名,
// 与 core 的 routing.FlipTag 一致。
const (
	FlipTagPrefix    = "obflip-"
	FlipFallbackTag  = FlipTagPrefix + "fallback"
	FlipBypassPrefix = FlipTagPrefix + "byp-"
	FlipNeedPrefix   = FlipTagPrefix + "need-"
	// NodeDirectDomainTag / NodeDirectIPTag 是「订阅和节点站点直连」的两份本地规则集。
	NodeDirectDomainTag = "obnode-direct"
	NodeDirectIPTag     = "obnode-direct-ip"
)

// IsFlipTag 报告 tag 是不是热切换开关(含旁路 / 白名单的动态集)。
func IsFlipTag(tag string) bool { return strings.HasPrefix(tag, FlipTagPrefix) }

// IsFlipBypassTag 报告 tag 是不是入口旁路的动态集。
func IsFlipBypassTag(tag string) bool { return strings.HasPrefix(tag, FlipBypassPrefix) }

// IsFlipNeedTag 报告 tag 是不是入口白名单那一侧的动态集。
func IsFlipNeedTag(tag string) bool { return strings.HasPrefix(tag, FlipNeedPrefix) }

// IsNodeDirectTag 报告 tag 是不是「订阅和节点站点直连」的两份规则集。
func IsNodeDirectTag(tag string) bool { return tag == NodeDirectDomainTag || tag == NodeDirectIPTag }

// Patch 是生成前盖在档案上的补丁(浅合并,嵌套的对象整份给):关掉只在路由器上成立的东西。
// 对齐上游 clientProfilePatch。
func Patch(profile map[string]any) map[string]any {
	dns, _ := profile["dns"].(map[string]any)
	tun, _ := profile["tun"].(map[string]any)
	outTun := make(map[string]any, len(tun)+1)
	for k, v := range tun {
		outTun[k] = v
	}
	// 没有 nft:不开 auto_redirect,配置里就不会出现入口旁路 / 白名单那几份动态集
	outTun["autoRedirect"] = false

	outDNS := make(map[string]any, len(dns)+3)
	for k, v := range dns {
		outDNS[k] = v
	}
	// 路由器的 dnsmasq 转发、「禁用」模式在手机上都没有意义:手机上的查询一律进内核
	outDNS["mode"] = "hijack"
	rewrite, _ := dns["rewrite"].(map[string]any)
	outRewrite := map[string]any{"rules": []any{}}
	for k, v := range rewrite {
		outRewrite[k] = v
	}
	// DNS 重写靠面板进程在 127.0.0.1:7854 开的服务,手机上没有
	outRewrite["enabled"] = false
	outDNS["rewrite"] = outRewrite
	filter, _ := dns["filter"].(map[string]any)
	outFilter := make(map[string]any, len(filter)+1)
	for k, v := range filter {
		outFilter[k] = v
	}
	// 域名过滤的名单编在路由器上,先不带
	outFilter["enabled"] = false
	outDNS["filter"] = outFilter

	return map[string]any{
		// 手机上没有局域网终端:终端分流、共享网络入站、入口旁路都不要
		"clientRoutes": []any{},
		"servers":      []any{},
		"directBypass": false,
		"ipv6":         false,
		"tun":          outTun,
		"dns":          outDNS,
		// 手机端不跑带宽监控:对齐 511 clientProfilePatch
		"disableBandwidth": true,
	}
}

// Flag 是一个热切换开关(bundle.flags 的一项)。
type Flag struct {
	Tag      string `json:"tag"`
	Selector string `json:"selector"`
	On       bool   `json:"on"`
}

// TemplateOptions 是 Template 的输入。
type TemplateOptions struct {
	// Selections 是路由器此刻各 selector 的选择(客户端的默认值跟它走)。
	Selections map[string]any
	// FlagState 是开关 tag → 此刻是否不是直连(core 的 flipFlags)。
	FlagState map[string]bool
	// FlagSelectors 是开关 tag → 站点集名字(App 按它把开关文件对应回页签)。
	FlagSelectors map[string]string
	// KeepDirect 为真时保留路由器的 dns-direct 原样(用户关掉了「客户端直连 DNS 使用当前网络」);
	// 否则换成 {type: local} = 用手机此刻网络的系统 DNS。对齐上游 clientSystemDns。
	KeepDirect bool
	// ClientFakeIPRange 是写入客户端 fakeip 服务器的 IPv4 段（#1145），空则用 ClientFakeIPV4。
	ClientFakeIPRange string
}

// Template 把路由器配置改写成客户端模板。对齐上游 toClientTemplate。
// 返回改写后的配置、热切换开关表、需要随包下发的本地规则集 tag。
func Template(cfg map[string]any, opt TemplateOptions) (map[string]any, []Flag, []string, error) {
	out, err := deepCopy(cfg)
	if err != nil {
		return nil, nil, nil, err
	}

	// 入站整段删掉:只认路由器入站的规则(劫持模式下 dns-in 收到的一律当 DNS)在手机上永远不命中,
	// 所以先把它们的 tag 记下来,下面按这些 tag 过滤规则
	routerInbounds := map[string]bool{}
	if arr, ok := out["inbounds"].([]any); ok {
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				if tag, _ := m["tag"].(string); tag != "" {
					routerInbounds[tag] = true
				}
			}
		}
	}
	delete(out, "inbounds")
	delete(out, "experimental")
	delete(out, "log")

	if arr, ok := out["outbounds"].([]any); ok {
		for _, it := range arr {
			m, ok := it.(map[string]any)
			if !ok || m["type"] != "selector" {
				continue
			}
			chosen, _ := opt.Selections[str(m["tag"])].(string)
			if chosen == "" {
				continue
			}
			if containsStr(m["outbounds"], chosen) {
				m["default"] = chosen
			}
		}
	}
	// 511 客户端模板:domain_resolver 对象规整为字符串 server(去掉 strategy)
	if arr, ok := out["outbounds"].([]any); ok {
		for _, it := range arr {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			if dr, ok := m["domain_resolver"].(map[string]any); ok {
				if srv, _ := dr["server"].(string); srv != "" {
					m["domain_resolver"] = srv
				} else {
					delete(m, "domain_resolver")
				}
			}
		}
	}

	// DNS:直连侧改用手机当前网络的系统 DNS(路由器那边填的直连上游可能是局域网地址,出门就不通);FakeIP 换成客户端的段
	dns, _ := out["dns"].(map[string]any)
	if dns != nil {
		if servers, ok := dns["servers"].([]any); ok {
			for i, it := range servers {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				if m["tag"] == "dns-direct" {
					if !opt.KeepDirect {
						servers[i] = map[string]any{"type": "local", "tag": "dns-direct"}
					}
					continue
				}
				if m["type"] == "fakeip" {
					clientRange := opt.ClientFakeIPRange
					if clientRange == "" {
						clientRange = ClientFakeIPV4
					}
					m["inet4_range"] = clientRange
				}
			}
			dns["servers"] = servers
		}
		// 511 客户端模板:去掉 ghfast 直连解析规则
		if rules, ok := dns["rules"].([]any); ok {
			kept := make([]any, 0, len(rules))
			for _, it := range rules {
				if m, ok := it.(map[string]any); ok && isGhfastRule(m) {
					continue
				}
				kept = append(kept, it)
			}
			dns["rules"] = kept
		}
	}

	route, _ := out["route"].(map[string]any)
	if route == nil {
		route = map[string]any{}
		out["route"] = route
	}
	route["auto_detect_interface"] = true
	delete(route, "default_mark")
	if rules, ok := route["rules"].([]any); ok {
		kept := make([]any, 0, len(rules))
		for _, it := range rules {
			if m, ok := it.(map[string]any); ok {
				if onlyRouterInbounds(m, routerInbounds) || isGhfastRule(m) || isForeignFakeIPReject(m) {
					continue
				}
			}
			kept = append(kept, it)
		}
		route["rules"] = kept
	}

	flags := []Flag{}
	ruleSets := []string{}
	if arr, ok := route["rule_set"].([]any); ok {
		for _, it := range arr {
			entry, ok := it.(map[string]any)
			if !ok {
				continue
			}
			tag, _ := entry["tag"].(string)
			switch {
			case IsFlipBypassTag(tag) || IsFlipNeedTag(tag):
				// 入口旁路 / 白名单的动态集只在 auto_redirect 下生成;补丁关掉了它,出现就是补丁漏了
				return nil, nil, nil, fmt.Errorf("客户端配置里不该有入口动态集:%s", tag)
			case IsFlipTag(tag):
				entry["path"] = ClientFlipDir + "/" + tag + ".json"
				flags = append(flags, Flag{Tag: tag, Selector: opt.FlagSelectors[tag], On: opt.FlagState[tag]})
			case IsNodeDirectTag(tag):
				// 订阅和节点站点直连的两份(source 格式 JSON):App 按节点自己写,不从路由器下载
				entry["path"] = ClientRulesetDir + "/" + tag + ".json"
			case entry["type"] == "local":
				entry["path"] = ClientRulesetDir + "/" + tag + ".srs"
				ruleSets = append(ruleSets, tag)
			}
		}
	}
	return out, flags, ruleSets, nil
}

var ghfastDirectDomains = []string{"ghfast.top", "gh-proxy.com", "gh.llkk.cc"}

func sameStringList(v any, want []string) bool {
	arr, ok := v.([]any)
	if !ok || len(arr) != len(want) {
		return false
	}
	for i, it := range arr {
		s, ok := it.(string)
		if !ok || s != want[i] {
			return false
		}
	}
	return true
}

func isGhfastRule(m map[string]any) bool {
	return sameStringList(m["domain"], ghfastDirectDomains)
}

func isForeignFakeIPReject(m map[string]any) bool {
	act, _ := m["action"].(string)
	if act != "reject" {
		return false
	}
	arr, ok := m["ip_cidr"].([]any)
	if !ok || len(arr) != 2 {
		return false
	}
	a, _ := arr[0].(string)
	b, _ := arr[1].(string)
	return (a == "198.18.0.0/16" && b == "2001:2:0:8000::/49") || (a == "2001:2:0:8000::/49" && b == "198.18.0.0/16")
}

// onlyRouterInbounds 报告这条规则是不是「只对路由器自己的入站生效」:带 inbound 列表、不是取反、
// 且列表里每一个都是路由器的入站。这样的规则在手机上没有意义,一起删掉。
func onlyRouterInbounds(rule map[string]any, routerInbounds map[string]bool) bool {
	list, ok := rule["inbound"].([]any)
	if !ok || len(list) == 0 {
		return false
	}
	if inv, _ := rule["invert"].(bool); inv {
		return false
	}
	for _, it := range list {
		tag, _ := it.(string)
		if !routerInbounds[tag] {
			return false
		}
	}
	return true
}

// NodeDirectSources 是「订阅和节点站点直连」两份规则集文件的内容(source 格式,版本 3)。
// 没有地址时是空规则集(内核认,什么都不命中)。对齐上游 nodeDirectSources。
func NodeDirectSources(directHosts any) map[string]any {
	domains, cidrs := hostLists(directHosts)
	return map[string]any{
		NodeDirectDomainTag: map[string]any{"version": 3, "rules": rulesOf("domain", domains)},
		NodeDirectIPTag:     map[string]any{"version": 3, "rules": rulesOf("ip_cidr", cidrs)},
	}
}

func rulesOf(key string, values []string) []any {
	if len(values) == 0 {
		return []any{}
	}
	list := make([]any, len(values))
	for i, v := range values {
		list[i] = v
	}
	return []any{map[string]any{key: list}}
}

// hostLists 从 core 给的 directHosts 里取域名与网段两串。
func hostLists(directHosts any) (domains, cidrs []string) {
	m, ok := directHosts.(map[string]any)
	if !ok {
		return nil, nil
	}
	return strList(m["domains"]), strList(m["cidrs"])
}

func strList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// containsStr 报告 arr(any 切片)里有没有字符串 s。
func containsStr(arr any, s string) bool {
	list, ok := arr.([]any)
	if !ok {
		return false
	}
	for _, it := range list {
		if v, ok := it.(string); ok && v == s {
			return true
		}
	}
	return false
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// deepCopy 用 JSON 往返复制一份(配置本身就是 JSON,结构化克隆的等价物)。
func deepCopy(v map[string]any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("复制配置失败: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("复制配置失败: %w", err)
	}
	return out, nil
}
