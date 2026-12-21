package main

import (
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnstest"
)

// upstreamOutbounds 对应 462 api/node-latency.mjs upstreamOutbounds(511 同,供 DNS 上游测试的代理侧用):
// 从分流出口一路按当前选中落到节点、再顺着链式代理的 detour 往下走(最多 8 层),把这条链上的节点出站
// 和它们引用的节点 DNS 解析器取出来放进临时配置。cfg 是 core 现生成的完整 sing-box 配置(选择器 default
// 已是内核此刻选中的项,节点域名的 domain_resolver / 订阅 DNS 也已写好在里面)。
func upstreamOutbounds(cfg map[string]any, upstream string, selections map[string]string) (dnstest.ProxySet, error) {
	byTag := map[string]map[string]any{}
	for _, key := range []string{"outbounds", "endpoints"} {
		list, _ := cfg[key].([]any)
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if tag, _ := m["tag"].(string); tag != "" {
				byTag[tag] = m
			}
		}
	}
	dnsByTag := map[string]map[string]any{}
	if dns, ok := cfg["dns"].(map[string]any); ok {
		list, _ := dns["servers"].([]any)
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if tag, _ := m["tag"].(string); tag != "" {
				dnsByTag[tag] = m
			}
		}
	}
	dnsServers := []any{}
	dnsSeen := map[string]bool{}
	var addDNSFrom func(map[string]any)
	addDNSFrom = func(m map[string]any) {
		add := func(tag string) {
			tag = strings.TrimSpace(tag)
			if tag == "" || dnsSeen[tag] {
				return
			}
			srv := dnsByTag[tag]
			if srv == nil {
				return
			}
			dnsSeen[tag] = true
			cp := make(map[string]any, len(srv))
			for k, v := range srv {
				cp[k] = v
			}
			dnsServers = append(dnsServers, cp)
			addDNSFrom(cp)
		}
		switch dr := m["domain_resolver"].(type) {
		case string:
			add(dr)
		case map[string]any:
			if s, _ := dr["server"].(string); s != "" {
				add(s)
			}
		}
	}

	outbounds := []any{}
	via := ""
	name := upstream
	for depth := 0; depth < 8; depth++ {
		leaf := resolveSelectedLeaf(byTag, selections, name)
		node := byTag[leaf]
		if node == nil || !isProbeNode(node) {
			return dnstest.ProxySet{}, fmt.Errorf("上游「%s」此刻落在「%s」,不是可以测的节点", name, leaf)
		}
		cp := make(map[string]any, len(node))
		for k, v := range node {
			cp[k] = v
		}
		if len(outbounds) > 0 {
			// 上一跳的 detour 指到这一跳的节点 tag(和 462 upstreamOutbounds 一样逐个接起来)
			prev := outbounds[len(outbounds)-1].(map[string]any)
			prev["detour"] = leaf
		}
		outbounds = append(outbounds, cp)
		if via == "" {
			via = leaf
		}
		addDNSFrom(cp)
		next, _ := node["detour"].(string)
		next = strings.TrimSpace(next)
		if next == "" {
			return dnstest.ProxySet{Via: via, Outbounds: outbounds, DNSServers: dnsServers}, nil
		}
		name = next
	}
	return dnstest.ProxySet{}, fmt.Errorf("上游的链式代理嵌套太深")
}

func resolveSelectedLeaf(byTag map[string]map[string]any, selections map[string]string, name string) string {
	cur := name
	for i := 0; i < 32; i++ {
		// 内核此刻的选中项(Clash /proxies 的 now)优先于生成配置里的默认值。
		if next := strings.TrimSpace(selections[cur]); next != "" && next != cur {
			cur = next
			continue
		}
		e := byTag[cur]
		if e == nil {
			return cur
		}
		switch typ, _ := e["type"].(string); typ {
		case "selector", "urltest", "fallback", "loadbalance":
		default:
			return cur
		}
		next, _ := e["default"].(string)
		if next == "" {
			if members, _ := e["outbounds"].([]any); len(members) > 0 {
				next, _ = members[0].(string)
			}
		}
		if next == "" || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func isProbeNode(e map[string]any) bool {
	typ, _ := e["type"].(string)
	switch typ {
	case "", "selector", "urltest", "fallback", "loadbalance", "direct", "block":
		return false
	}
	return true
}
