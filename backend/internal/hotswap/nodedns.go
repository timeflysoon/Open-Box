package hotswap

import (
	"sort"
	"strings"
)

// 节点专用 DNS 在 sing-box 配置里的服务器 tag 前缀/后缀(对齐 core/internal/config/nodedns.go)。
// 停用或删除订阅后,部署态里还留着它之前用的 dns-sub-* 服务器(以及域名的 -bootstrap 引导服务器);
// 这些解析器在当前进程里已经加载、只是不再被任何启用订阅使用,比较「需要重启吗」时不能算变化。
const (
	nodeDNSPrefix          = "dns-sub-"
	nodeDNSBootstrapSuffix = "-bootstrap"
	nodeDNSAltMarker       = "__alt"
)

// normalizeNodeDNSTag 把节点专用 DNS 的服务器 tag 归一成基础 tag:
// dns-sub-<hash> / dns-sub-<hash>-bootstrap / dns-sub-<hash>__alt... 都归到 dns-sub-<hash>。
// 非节点 DNS tag 返回空串。
func normalizeNodeDNSTag(raw string) string {
	tag := strings.TrimSpace(raw)
	if !strings.HasPrefix(tag, nodeDNSPrefix) {
		return ""
	}
	tag = strings.TrimSuffix(tag, nodeDNSBootstrapSuffix)
	if before, _, ok := strings.Cut(tag, nodeDNSAltMarker); ok {
		tag = before
	}
	return tag
}

// serverTag 取一份 DNS 服务器对象里的 tag(非字符串按空处理)。
func serverTag(v any) string {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	tag, _ := m["tag"].(string)
	return strings.TrimSpace(tag)
}

// collectSubDNSServers 取配置 dns.servers 里全部节点专用 DNS 服务器,按 tag/内容稳定排序。
func collectSubDNSServers(cfg map[string]any) []any {
	dns, _ := cfg["dns"].(map[string]any)
	if dns == nil {
		return []any{}
	}
	servers, _ := dns["servers"].([]any)
	out := make([]any, 0, len(servers))
	for _, v := range servers {
		if normalizeNodeDNSTag(serverTag(v)) == "" {
			continue
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := serverTag(out[i]), serverTag(out[j])
		if ti != tj {
			return ti < tj
		}
		return Canonical(out[i]) < Canonical(out[j])
	})
	return out
}

// resolverRefTag 取节点的 domain_resolver 引用:字符串 tag,或对象形态的 server。
func resolverRefTag(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		if x == nil {
			return ""
		}
		s, _ := x["server"].(string)
		return strings.TrimSpace(s)
	}
	return ""
}

// markReferencedNodeDNS 递归清掉在 fresh 配置里仍被引用的节点 DNS 基础 tag
// (domain_resolver / final / 规则里的 server 等)。仍被引用的解析器不能当作已退役删掉。
func markReferencedNodeDNS(v any, retired map[string]bool) {
	switch x := v.(type) {
	case string:
		if tag := normalizeNodeDNSTag(x); tag != "" {
			delete(retired, tag)
		}
	case []any:
		for _, item := range x {
			markReferencedNodeDNS(item, retired)
		}
	case map[string]any:
		if x == nil {
			return
		}
		for k, val := range x {
			switch k {
			case "domain_resolver", "default_domain_resolver", "final", "server":
				if tag := normalizeNodeDNSTag(resolverRefTag(val)); tag != "" {
					delete(retired, tag)
				}
			}
			markReferencedNodeDNS(val, retired)
		}
	}
}

// MissingDeployedDNSResolvers 返回 fresh 的 outbounds/endpoints 引用、但 deployed 的 dns.servers
// 里没有的 resolver tag(去重、排序)。非空表示当前配置需要内核进程里还没有的解析器,只能重启。
func MissingDeployedDNSResolvers(deployed, fresh map[string]any) []string {
	deployedTags := map[string]bool{}
	if dns, _ := deployed["dns"].(map[string]any); dns != nil {
		if servers, ok := dns["servers"].([]any); ok {
			for _, v := range servers {
				if tag := serverTag(v); tag != "" {
					deployedTags[tag] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	out := []string{}
	scan := func(list any) {
		items, _ := list.([]any)
		for _, item := range items {
			m, _ := item.(map[string]any)
			if m == nil {
				continue
			}
			tag := resolverRefTag(m["domain_resolver"])
			if tag == "" || deployedTags[tag] || seen[tag] {
				continue
			}
			seen[tag] = true
			out = append(out, tag)
		}
	}
	scan(fresh["outbounds"])
	scan(fresh["endpoints"])
	sort.Strings(out)
	return out
}

// WithoutRetiredNodeDNS 返回 deployed 的副本:去掉其中已退役的节点专用 DNS 服务器
// (deployed 的 dns.servers 里有、fresh 的 dns.servers 里已没有的 dns-sub-* 及其 -bootstrap),
// 以及仍被 fresh 引用而被排除的解析器。用于待重启比较和规则热换代判断,不用于写盘。
func WithoutRetiredNodeDNS(deployed, fresh map[string]any) map[string]any {
	if deployed == nil {
		return deployed
	}
	depDNS, _ := deployed["dns"].(map[string]any)
	if depDNS == nil {
		return deployed
	}
	depServers, _ := depDNS["servers"].([]any)
	if len(depServers) == 0 {
		return deployed
	}
	freshDNS, _ := fresh["dns"].(map[string]any)
	if freshDNS == nil {
		return deployed
	}
	freshServers, _ := freshDNS["servers"].([]any)

	present := map[string]bool{}
	for _, v := range freshServers {
		if tag := normalizeNodeDNSTag(serverTag(v)); tag != "" {
			present[tag] = true
		}
	}
	retired := map[string]bool{}
	for _, v := range depServers {
		if tag := normalizeNodeDNSTag(serverTag(v)); tag != "" && !present[tag] {
			retired[tag] = true
		}
	}
	if len(retired) == 0 {
		return deployed
	}
	// fresh 仍引用的解析器不是退役项:保留在 deployed 副本里,避免比较时误删。
	markReferencedNodeDNS(freshDNS["final"], retired)
	if route, _ := fresh["route"].(map[string]any); route != nil {
		markReferencedNodeDNS(route["default_domain_resolver"], retired)
	}
	markReferencedNodeDNS(freshDNS["rules"], retired)
	if route, _ := fresh["route"].(map[string]any); route != nil {
		markReferencedNodeDNS(route["rules"], retired)
	}
	if len(retired) == 0 {
		return deployed
	}

	kept := make([]any, 0, len(depServers))
	for _, v := range depServers {
		tag := normalizeNodeDNSTag(serverTag(v))
		if tag != "" && retired[tag] {
			continue
		}
		kept = append(kept, v)
	}
	out := make(map[string]any, len(deployed))
	for k, v := range deployed {
		out[k] = v
	}
	dnsCopy := make(map[string]any, len(depDNS))
	for k, v := range depDNS {
		dnsCopy[k] = v
	}
	dnsCopy["servers"] = kept
	out["dns"] = dnsCopy
	return out
}

// NodeDNSServersChanged 报告 fresh 需要的节点专用 DNS 是否与部署态内核已有的不同:
//   - fresh 的出站/端点引用了 deployed dns.servers 里没有的解析器 -> 变化(只能用重启加入);
//   - 否则把 deployed 里已退役的节点 DNS 去掉后,和 fresh 的节点 DNS 服务器集合比较。
//
// 停用/删除订阅只会让解析器退役,不触发变化;同进程内重新启用同一解析器仍为 false。
func NodeDNSServersChanged(deployed, fresh map[string]any) bool {
	if len(MissingDeployedDNSResolvers(deployed, fresh)) > 0 {
		return true
	}
	cleaned := WithoutRetiredNodeDNS(deployed, fresh)
	return Canonical(collectSubDNSServers(cleaned)) != Canonical(collectSubDNSServers(fresh))
}
