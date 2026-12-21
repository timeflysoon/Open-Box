package routing

import (
	"sort"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// 域名指定上游(面板 DNS 页的「域名分流上游」卡,档案 dns.domainUpstreams)。
//
// 形状(取自上游 v0.1.482 面板,511 实测配置产物):{enabled: bool, rules: [{id, enabled, matchType, domains,
// protocol, server, port, bootstrap?, note?}]}。511 的配置生成规则:
//   - 只算启用且有规整域名的规则;同一台上游(协议 / 地址 / 端口 / 路径 / 生效的 bootstrap 全部相同,
//     默认端口与显式默认端口视为同一台,IP 上游的 bootstrap 忽略)只建一个 server,按首次出现顺序
//     tag 为 dns-domain-0、dns-domain-1…(从 0 起,停用规则不占号)。
//   - dns.rules 里规则分两段:先所有精确域名(domain)规则,再所有后缀(domainSuffix)规则;两段各自保持
//     原规则顺序,相邻且同一 server tag 的规则合并 domains(去重)。后缀域名按长度从长到短稳定排序。
//   - server 条目带 bootstrap(域名 DoT / DoH 才需要;未指定时退回「上游 DNS」那一刻的地址,udp 53)。
//   - 插入位置(511 实测):DNS 重写之后。
//     · split=true:servers 在重写之后、代理解析器之前;rules 在 HTTPS / SVCB 空应答与域名过滤之后、
//     直连主机 / 订阅加速域名等之前。
//     · split=false:servers 在重写之后、终端自定义 DNS 与 dns-local 之前;rules 在本地主机名、
//     域名过滤之后,终端自定义 DNS 之前(短路径不生成 HTTPS 空应答)。
//
// 域名规整与面板同一口径:去首尾空白、转小写、去掉末尾的点;domainSuffix 另外去掉开头的 "*." 或 ".";带 "*" 的、
// 规整后为空的不要。matchType 只认 "domain" 与 "domainSuffix",别的按 domain 处理。
// 上游地址复用 dnsupstream.go 的 upstreamOf / attachBootstrap;写坏的地址按直连侧的退路处理(退回「上游 DNS」)。
const (
	// MaxDomainUpstreamRules / MaxDomainUpstreamDomains 与面板一致(面板拦得住,这里再兜一层)。
	MaxDomainUpstreamRules   = 200
	MaxDomainUpstreamDomains = 64

	domainUpstreamTagPrefix = "dns-domain-"
)

func domainUpstreamsEnabled(dnsConf any) bool {
	du := jsx.Get(dnsConf, "domainUpstreams")
	if !jsx.Truthy(du) {
		return false
	}
	return jsx.Truthy(jsx.Get(du, "enabled"))
}

// normalizeDomainUpstreamHost:一条域名 → 规整后的写法;不合格返回空串。
func normalizeDomainUpstreamHost(raw any, suffix bool) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	s = strings.ToLower(jsx.Trim(s))
	s = strings.TrimRight(s, ".")
	if suffix {
		if strings.HasPrefix(s, "*.") {
			s = s[2:]
		} else if strings.HasPrefix(s, ".") {
			s = s[1:]
		}
		s = strings.TrimRight(s, ".")
	}
	if s == "" || strings.Contains(s, "*") || len(s) > 253 {
		return ""
	}
	return s
}

// domainUpstreamProtocol:规则协议缺省 / 空 / null 时从地址协议头推断(511:https:// 推断 https,
// tls:// 推断 tls,其余 udp);显式写了协议就照写。
func domainUpstreamProtocol(item any) string {
	if proto, ok := jsx.Get(item, "protocol").(string); ok && proto != "" {
		return proto
	}
	server, _ := jsx.Get(item, "server").(string)
	trimmed := strings.TrimSpace(server)
	if strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		return "https"
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "tls://") {
		return "tls"
	}
	return "udp"
}

// domainUpstreamBootstrapKey:同一台上游的判定放进生效后的 bootstrap(未指定 = 上游 DNS udp 53;
// 只有域名 DoT / DoH 才需要 bootstrap,IP 上游忽略 bootstrap)。
func domainUpstreamBootstrapKey(profile any, up upstream, systemDNS []any) string {
	if !up.Domain || (up.Protocol != "tls" && up.Protocol != "https") {
		return ""
	}
	server := up.BootServer
	proto := up.BootProto
	port := up.BootPort
	if server == nil {
		server = wanServer(profile, systemDNS)
	}
	if proto == "" {
		proto = "udp"
	}
	if port == 0 {
		port = dnsDefaultPort(proto)
	}
	return serverKey(server) + "|" + proto + "|" + strconv.Itoa(port)
}

// sortDomainUpstreamSuffixes:511 对 domainSuffix 列表按域名长度从长到短稳定排序(同长保留原顺序)。
func sortDomainUpstreamSuffixes(domains []string) {
	sort.SliceStable(domains, func(i, j int) bool {
		return len(domains[i]) > len(domains[j])
	})
}

type domainUpstreamRule struct {
	tag     string
	suffix  bool
	domains []string
}

// domainUpstreamRules:按 511 规则生成 dns.rules 里的域名指定上游规则,并用 appendEntries 把每台被用到的上游建出来。
func domainUpstreamRules(profile, dnsConf any, systemDNS []any, appendEntries func(up upstream, tag string)) []any {
	if !domainUpstreamsEnabled(dnsConf) {
		return []any{}
	}
	list, ok := jsx.Get(jsx.Get(dnsConf, "domainUpstreams"), "rules").([]any)
	if !ok {
		return []any{}
	}
	if len(list) > MaxDomainUpstreamRules {
		list = list[:MaxDomainUpstreamRules]
	}
	rules := []domainUpstreamRule{}
	tags := map[string]string{} // 上游指纹 → tag,同一台只建一次
	seq := 0
	for _, item := range list {
		if jsx.Get(item, "enabled") == false {
			continue
		}
		matchType := "domain"
		if mt, isStr := jsx.Get(item, "matchType").(string); isStr && mt == "domainSuffix" {
			matchType = "domainSuffix"
		}
		suffix := matchType == "domainSuffix"
		domains := []string{}
		seen := map[string]bool{}
		raw, _ := jsx.Get(item, "domains").([]any)
		for _, d := range raw {
			h := normalizeDomainUpstreamHost(d, suffix)
			if h == "" || seen[h] {
				continue
			}
			seen[h] = true
			domains = append(domains, h)
			if len(domains) >= MaxDomainUpstreamDomains {
				break
			}
		}
		if len(domains) == 0 {
			continue
		}
		server, ok := jsx.Get(item, "server").(string)
		if !ok || strings.TrimSpace(server) == "" {
			continue
		}
		proto := domainUpstreamProtocol(item)
		up := upstreamOf(profile, server, proto, jsx.Get(item, "port"), "udp", WanUpstream, systemDNS)
		up = attachBootstrap(up, jsx.Get(item, "bootstrap"))
		key := up.Protocol + "|" + serverKey(up.Server) + "|" + strconv.Itoa(up.Port) + "|" + up.Path + "|" + domainUpstreamBootstrapKey(profile, up, systemDNS)
		tag, has := tags[key]
		if !has {
			tag = domainUpstreamTagPrefix + strconv.Itoa(seq)
			seq++
			tags[key] = tag
			appendEntries(up, tag)
		}
		rules = append(rules, domainUpstreamRule{tag: tag, suffix: suffix, domains: domains})
	}
	if len(rules) == 0 {
		return []any{}
	}
	// 先精确域名规则、后后缀规则;两段各自保持规则顺序,相邻同 tag 合并 domains(去重,保序)。
	collect := func(suffix bool) []any {
		out := []any{}
		var curTag string
		var curDomains []string
		curSeen := map[string]bool{}
		flush := func() {
			if curTag == "" {
				return
			}
			if suffix {
				curDomains = append([]string(nil), curDomains...)
				sortDomainUpstreamSuffixes(curDomains)
				out = append(out, map[string]any{"domain_suffix": curDomains, "server": curTag})
			} else {
				out = append(out, map[string]any{"domain": curDomains, "server": curTag})
			}
		}
		for _, r := range rules {
			if r.suffix != suffix {
				continue
			}
			if r.tag != curTag {
				flush()
				curTag = r.tag
				curDomains = nil
				curSeen = map[string]bool{}
			}
			for _, d := range r.domains {
				if curSeen[d] {
					continue
				}
				curSeen[d] = true
				curDomains = append(curDomains, d)
			}
		}
		flush()
		return out
	}
	return append(collect(false), collect(true)...)
}
