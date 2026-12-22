package config

import (
	"regexp"
	"testing"
)

func nd(url string, extra map[string]any) map[string]any {
	m := map[string]any{"url": url}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// 明文 UDP/TCP 只收 IP、不带路径;DoT/DoH 的域名仍要 bootstrap。
func TestValidateNodeDNSProtocols(t *testing.T) {
	ok := []map[string]any{
		nd("udp://223.5.5.5", nil),
		nd("tcp://223.5.5.5:5353", nil),
		nd("tls://223.5.5.5:853", nil),
		nd("https://223.5.5.5/dns-query", nil),
		nd("https://dns.example/dns-query", map[string]any{"bootstrap": "223.5.5.5"}),
		nd("tls://dns.example", map[string]any{"bootstrap": "223.5.5.5"}),
	}
	for _, m := range ok {
		if msg := ValidateNodeDNS(m); msg != "" {
			t.Errorf("%v 应通过,得到 %q", m, msg)
		}
	}
	bad := []map[string]any{
		nd("udp://223.5.5.5/dns-query", nil), // 明文不能带路径
		nd("udp://dns.example", nil),         // 明文只收 IP
		nd("tcp://223.5.5.5:0", nil),
		nd("tcp://223.5.5.5:70000", nil),
		nd("udp://", nil),
		nd("udp://223.5.5.5", map[string]any{"bootstrap": "1.1.1.1"}),
		nd("https://dns.example/dns-query", nil),
	}
	for _, m := range bad {
		if msg := ValidateNodeDNS(m); msg == "" {
			t.Errorf("%v 应报错", m)
		}
	}
}

func TestNormalizeNodeDNSProtocols(t *testing.T) {
	cases := []struct {
		in   any
		prot string
		host string
		port int
	}{
		{nd("udp://223.5.5.5", nil), "udp", "223.5.5.5", 53},
		{nd("tcp://223.5.5.5:5353", nil), "tcp", "223.5.5.5", 5353},
		{nd("tls://1.1.1.1", nil), "tls", "1.1.1.1", 853},
		{nd("https://1.1.1.1/dns-query", nil), "https", "1.1.1.1", 443},
		{nd("udp://223.5.5.5", map[string]any{"port": float64(5300)}), "udp", "223.5.5.5", 5300},
	}
	for _, c := range cases {
		got := NormalizeNodeDNS(c.in)
		if got == nil || got.Protocol != c.prot || got.Server != c.host || got.Port != c.port {
			t.Errorf("%v → %+v,期望 %s %s:%d", c.in, got, c.prot, c.host, c.port)
		}
	}
}

func TestNodeDNSServersShape(t *testing.T) {
	udpTag, udpSrvs, ok := NodeDNSServers(nd("udp://223.5.5.5", nil), "sub-1")
	if !ok || len(udpSrvs) != 1 {
		t.Fatalf("udp: %v %v", udpTag, udpSrvs)
	}
	if udpSrvs[0]["type"] != "udp" || udpSrvs[0]["server"] != "223.5.5.5" || udpSrvs[0]["tag"] != udpTag {
		t.Fatalf("udp 形状不对: %v", udpSrvs[0])
	}
	if _, has := udpSrvs[0]["server_port"]; has {
		t.Fatalf("53 不该写 server_port: %v", udpSrvs[0])
	}
	if !regexp.MustCompile(`^dns-sub-[0-9a-f]{12}$`).MatchString(udpTag) {
		t.Fatalf("tag 形状不对: %s", udpTag)
	}

	tcpTag, tcpSrvs, _ := NodeDNSServers(nd("tcp://223.5.5.5:5353", nil), "sub-1")
	if tcpSrvs[0]["type"] != "tcp" || tcpSrvs[0]["server_port"] != 5353 || tcpTag == udpTag {
		t.Fatalf("tcp 形状/tag 不对: %v %s", tcpSrvs[0], tcpTag)
	}

	// DoT 的 853 是缺省,不写;DoH 非缺省 path 要写
	tlsTag, tlsSrvs, _ := NodeDNSServers(nd("tls://1.1.1.1", nil), "sub-1")
	if tlsSrvs[0]["type"] != "tls" {
		t.Fatalf("tls 形状不对: %v", tlsSrvs[0])
	}
	if _, has := tlsSrvs[0]["server_port"]; has {
		t.Fatalf("853 不该写 server_port: %v", tlsSrvs[0])
	}
	_, httpsSrvs, _ := NodeDNSServers(nd("https://1.1.1.1/custom", nil), "sub-1")
	if httpsSrvs[0]["path"] != "/custom" {
		t.Fatalf("DoH path 应保留: %v", httpsSrvs[0])
	}
	_ = tlsTag
}

// 同一份 nodeDns 永远同一个 tag;两条订阅用同一份 nodeDns 只生成一台解析器。
func TestNodeDNSTagStableAndDeduped(t *testing.T) {
	tag1, _, _ := NodeDNSServers(nd("udp://223.5.5.5", nil), "sub-a")
	tag2, _, _ := NodeDNSServers(nd("udp://223.5.5.5", nil), "sub-b")
	if tag1 != tag2 {
		t.Fatalf("同一份 nodeDns 的 tag 应稳定: %s vs %s", tag1, tag2)
	}
	plan := PlanNodeDNS([]any{
		map[string]any{"id": "a", "enabled": true, "nodeDns": nd("udp://223.5.5.5", nil)},
		map[string]any{"id": "b", "enabled": true, "nodeDns": nd("udp://223.5.5.5", nil)},
		map[string]any{"id": "c", "enabled": true, "nodeDns": nd("tcp://223.5.5.5", nil)},
	})
	if len(plan.Servers) != 2 {
		t.Fatalf("同 nodeDns 应合并成一台: %v", plan.Servers)
	}
	if plan.Lookup("a") != tag1 || plan.Lookup("c") == tag1 {
		t.Fatalf("Lookup 不对: a=%s c=%s", plan.Lookup("a"), plan.Lookup("c"))
	}
}

// IP 直写节点不带 resolver(域名型才需要);这条与 511 的节点 DNS 逻辑无关,是 main 的既有设计。
func TestWithNodeResolverSkipsIPServer(t *testing.T) {
	ipNode := map[string]any{"type": "vless", "server": "1.2.3.4"}
	if got := WithNodeResolver(ipNode, "dns-sub-x"); got["domain_resolver"] != nil {
		t.Fatalf("IP 节点不该带 resolver: %v", got)
	}
	domNode := map[string]any{"type": "vless", "server": "node.example"}
	if got := WithNodeResolver(domNode, "dns-sub-x"); got["domain_resolver"] == nil ||
		got["domain_resolver"].(map[string]any)["server"] != "dns-sub-x" {
		t.Fatalf("域名节点应带 resolver: %v", got)
	}
	// 511 实测:IPv6 开启时 resolver 写成纯 tag 字符串,关闭时才是带 strategy 的对象。
	if got := WithNodeResolverFor(domNode, "dns-sub-x", true); got["domain_resolver"] != "dns-sub-x" {
		t.Fatalf("IPv6 开启时 domain_resolver 应为字符串: %v", got)
	}
	if got := WithNodeResolverFor(domNode, "dns-sub-x", false); got["domain_resolver"].(map[string]any)["server"] != "dns-sub-x" {
		t.Fatalf("IPv6 关闭时 domain_resolver 应为对象: %v", got)
	}
}

// 511 实测:tag = sha256("协议|主机|端口|路径|bootstrap")[:12],默认端口写 0,
// DoH 默认路径 /dns-query 写空。四个 IP 与一个 DoH 样例都来自 .5 的 config/preview。
func TestNodeDNSTagMatches511(t *testing.T) {
	for _, c := range []struct {
		raw string
		tag string
	}{
		{`{"url":"udp://223.5.5.5"}`, "dns-sub-f7be06d94398"},
		{`{"url":"udp://119.29.29.29"}`, "dns-sub-6779da8faf85"},
		{`{"url":"udp://8.8.8.8"}`, "dns-sub-0d27ff5f35e9"},
		{`{"url":"udp://1.1.1.1"}`, "dns-sub-31969c13df1f"},
		// 显式 53 与默认 53 在 511 里是同一个 tag
		{`{"url":"udp://223.5.5.5:53"}`, "dns-sub-f7be06d94398"},
		{`{"url":"https://dns.alidns.com/dns-query","bootstrap":"223.5.5.5"}`, "dns-sub-3ea8128e390e"},
	} {
		tag, _, ok := NodeDNSServers(vecJSON(t, c.raw), "s1")
		if !ok || tag != c.tag {
			t.Errorf("%s → %q,要 %q", c.raw, tag, c.tag)
		}
	}
}
