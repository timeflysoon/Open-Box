package mihomo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// IPv6Mode 是档案里 ipv6 / ipv6Proxy 合成的模式:off(没开 ipv6)、ipv4(IPv6 流量不走代理、只走 IPv4)、
// bypass(IPv6 直连)、node(IPv6 也交给节点)。
func IPv6Mode(profile map[string]any) string {
	if on, _ := profile["ipv6"].(bool); !on {
		return "off"
	}
	switch p, _ := profile["ipv6Proxy"].(string); p {
	case "ipv4":
		return "ipv4"
	case "bypass":
		return "bypass"
	}
	return "node"
}

// Tun 是档案 tun 里 Mihomo 用得到的三项(取值不合格一律退回默认)。
type Tun struct {
	Stack  string // mixed / gvisor / system,默认 mixed
	MTU    int    // 0 = 内核默认,否则 1280~65535
	TCPMSS int    // 0 = 不钳制,否则 536~65495
}

// TunOf 读档案的 tun。
func TunOf(profile map[string]any) Tun {
	t := Tun{Stack: "mixed"}
	m, _ := profile["tun"].(map[string]any)
	if m == nil {
		return t
	}
	switch s, _ := m["stack"].(string); s {
	case "mixed", "gvisor", "system":
		t.Stack = s
	}
	if n, ok := intOf(m["mtu"]); ok && (n == 0 || (n >= 1280 && n <= 65535)) {
		t.MTU = n
	}
	if n, ok := intOf(m["tcpMss"]); ok && (n == 0 || (n >= 536 && n <= 65495)) {
		t.TCPMSS = n
	}
	return t
}

// intOf 只认整数(JSON 解出来是 float64,也可能直接是 int)。
func intOf(v any) (int, bool) {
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

var (
	looseIPv4 = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)
	looseIPv6 = regexp.MustCompile(`(?i)^[0-9a-f:.]+$`)
	hostChars = regexp.MustCompile(`^[a-z0-9.-]+$`)
)

// Hosts 是节点和订阅要「直连解析」的主机:域名和 IP 段(IPv4 写 /32,IPv6 写 /128)。
type Hosts struct {
	Domains []string
	CIDRs   []string
}

// HostsOf 收集节点服务器(跳过链式节点)和订阅(各个启用的地址、官网地址)里的主机。
// 去掉首尾空白、小写、去掉方括号和末尾的点;localhost、空、不像域名(没有点)的丢掉。
//
// 订阅上的三个开关都在这儿生效(没设置或不是 false 都按开):
//   - directWebsite:关了,官网(account.url / 识别出来的 apiOrigin)不进直连;
//   - directSubscription:关了,订阅链接的主机不进直连;
//   - directNodes:关了,它名下节点的服务器地址不进直连。
//
// 口径必须与 sing-box 一侧 core/internal/directhosts.Collect 一致——两个内核直连的域名不一样,
// 就是同一个开关在两个内核下行为不同。
func HostsOf(nodes, subs []map[string]any) Hosts {
	domains, cidrs := map[string]bool{}, map[string]bool{}
	var dOrder, cOrder []string
	add := func(raw string) {
		h := strings.ToLower(strings.TrimSpace(raw))
		h = strings.TrimPrefix(h, "[")
		h = strings.TrimSuffix(h, "]")
		h = strings.TrimSuffix(h, ".")
		if h == "" || h == "localhost" {
			return
		}
		switch {
		case looseIPv4.MatchString(h):
			if c := h + "/32"; !cidrs[c] {
				cidrs[c] = true
				cOrder = append(cOrder, c)
			}
		case strings.Contains(h, ":") && looseIPv6.MatchString(h):
			if c := h + "/128"; !cidrs[c] {
				cidrs[c] = true
				cOrder = append(cOrder, c)
			}
		case hostChars.MatchString(h) && strings.Contains(h, "."):
			if !domains[h] {
				domains[h] = true
				dOrder = append(dOrder, h)
			}
		}
	}
	// 各订阅的开关先收成 id 集合,后面的节点 / 链接 / 官网三段分别按它过滤。
	// 老记录里没有这些键 = 开;只有明确写 false 才算关(与 subs.directFlag 的存法一致)。
	noWebsite, noDirectSub, noDirectNodes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, s := range subs {
		if s == nil {
			continue
		}
		id, _ := s["id"].(string)
		if id == "" {
			continue
		}
		if s["directWebsite"] == false {
			noWebsite[id] = true
		}
		if s["directSubscription"] == false {
			noDirectSub[id] = true
		}
		if s["directNodes"] == false {
			noDirectNodes[id] = true
		}
	}
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if chain, _ := n["chain"].(bool); chain {
			continue
		}
		if id, _ := n["subscriptionId"].(string); id != "" && noDirectNodes[id] {
			continue
		}
		if s, ok := n["server"].(string); ok {
			add(s)
		}
	}
	for _, s := range subs {
		if s == nil {
			continue
		}
		id, _ := s["id"].(string)
		var urls []any
		if !noDirectSub[id] {
			if entries, ok := s["urlEntries"].([]any); ok {
				for _, e := range entries {
					if m, _ := e.(map[string]any); m != nil && m["enabled"] == true {
						urls = append(urls, m["url"])
					}
				}
			} else if list, ok := s["urls"].([]any); ok && len(list) > 0 {
				urls = list
			} else {
				urls = []any{s["url"]}
			}
		}
		// 官网:登录来源才知道站点地址,没登录过就没有 account,自然什么都不加
		if acc, _ := s["account"].(map[string]any); acc != nil && !noWebsite[id] {
			urls = append(urls, acc["url"], acc["apiOrigin"])
		}
		for _, u := range urls {
			raw, _ := u.(string)
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			if pu, err := url.Parse(raw); err == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
				add(pu.Hostname())
			}
		}
	}
	return Hosts{Domains: dOrder, CIDRs: cOrder}
}

// 参与输入指纹的档案键:改了其中任何一个,Mihomo 的配置就得重新生成。
// 与上游 v0.1.511 的 kernel.MihomoInputsFingerprint 同一组 18 个键(含 businessPreference)。
// 例外 C 下 main 的档案服务会丢弃 businessPreference;这里仍按 511 原样取值,缺键就是 null。
var fingerprintKeys = []string{
	"ipv6", "ipv6Proxy", "directBypass", "directForNodes", "bypassPorts", "bypassPortsMode", "bypassPortsWhitelist",
	"tun", "dns", "routing", "rejectQuic", "clientRoutes", "servers", "testUrl", "testExpectedStatus",
	"chainProxies", "nodeScoreWeights", "businessPreference",
}

// Fingerprint 是 Mihomo 一侧的「输入指纹」:档案里影响配置的那些键、节点、用户分组、直连主机、各订阅的节点 DNS 的摘要。
// 与上游 v0.1.511 kernel.MihomoInputsFingerprint(闭源二进制 mihomo_config.go:1372-1408)逐项一致:
//   - x 固定包含 18 个档案键(缺键写 null;与 upstream Go map 取值的语义一致),嗅探端口规整后非空再追加
//     mihomoTlsSniffPorts,directForNodes 不是显式 false 时追加 nodeDirectResolved:true;
//   - 直连主机同时收节点 server 与订阅 URL/官网(CollectDirectHosts 口径,保持出现顺序、不排序);
//   - 节点 DNS 条目按订阅顺序输出 [id, {nameserver, 可选 bootstrap}];
//   - 最后对 [x, nodes, groups, {domains,cidrs}, pairs] 做 Go encoding/json 规范序列化再 SHA-256。
//
// 启动 Mihomo 成功时写进 mihomo.inputs(64 位小写 hex、无换行)。
func Fingerprint(profile map[string]any, nodes, groups any, subs []map[string]any, valid func(map[string]any) error) string {
	x := map[string]any{}
	for _, k := range fingerprintKeys {
		// 不写成 if ok:511 对缺键也赋值,encoding/json 会输出 null。
		x[k] = profile[k]
	}
	if ports := SniffPorts(profile); len(ports) > 0 {
		x["mihomoTlsSniffPorts"] = ports
	}
	if b, ok := profile["directForNodes"].(bool); !ok || b {
		x["nodeDirectResolved"] = true
	}
	hosts := HostsOf(mapSlice(nodes), subs)
	nd := NodeDNSOf(subs, valid)
	pairs := make([]any, 0, len(nd))
	for _, n := range nd {
		item := map[string]any{"nameserver": n.Nameserver}
		if n.HasBootstrap {
			item["bootstrap"] = n.Bootstrap
		}
		pairs = append(pairs, []any{n.ID, item})
	}
	payload := []any{x, nodes, groups, map[string]any{"domains": nonNil(hosts.Domains), "cidrs": nonNil(hosts.CIDRs)}, pairs}
	if pr := CollectSubscriptionProxyRoutes(subs); len(pr) > 0 {
		payload = append(payload, map[string]any{"subscriptionProxyRoutes": pr})
	}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// mapSlice 把 []map[string]any 或 []any 里的 map 交给 HostsOf;JSON 序列化仍用调用方给的原始 nodes。
func mapSlice(v any) []map[string]any {
	switch t := v.(type) {
	case []map[string]any:
		return t
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// nonNil 保留出现顺序(511 的 CollectDirectHosts 不排序),只把 nil 变成空数组。
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
