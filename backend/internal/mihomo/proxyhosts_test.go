package mihomo

import (
	"strings"
	"testing"
)

// 上游 v0.1.509(真机 .5 的 mihomo.yaml):
//   - proxy-server-nameserver 是直连 DNS 原样(udp://223.5.5.5:53),不带 #RULES;
//   - fake-ip-filter 里每个域名型代理服务器各有一条 DOMAIN,<host>,real-ip,顺序与 proxies 一致;
//   - 写死 ghfast.top / gh-proxy.com / gh.llkk.cc 三条,排在重写条目之后、代理域名之前。
//
// 这三处此前 main 都没有(proxy-server-nameserver 错用了代理 DNS、代理域名一条都没进名单)。
func TestFakeIPFilterCoversProxyHosts(t *testing.T) {
	in := fakeIPFilterInput(nil, nil, false)
	in.ProxyHosts = []string{"a.example.net", "b.example.net", "a.example.net", "11.22.33.44"}
	r, err := BuildDNSConfig(newMemFS(), "/d/mihomo/rules", in)
	if err != nil {
		t.Fatal(err)
	}
	got := fakeIPFilterOf(t, r)

	// 重写条目(a.test 在 fakeIPFilterInput 里) → ghfast 三条 → 代理域名(去重、丢 IP) → 其余
	wantHead := []string{
		"DOMAIN,a.test,real-ip",
		"RULE-SET,ob-local-dns,real-ip",
		"DOMAIN,ghfast.top,real-ip",
		"DOMAIN,gh-proxy.com,real-ip",
		"DOMAIN,gh.llkk.cc,real-ip",
		"DOMAIN,a.example.net,real-ip",
		"DOMAIN,b.example.net,real-ip",
	}
	if len(got) < len(wantHead) || strings.Join(got[:len(wantHead)], "|") != strings.Join(wantHead, "|") {
		t.Fatalf("fake-ip-filter 头部 =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantHead, "\n"))
	}
	// IP 字面量不该写进名单,重复项也不该出现两次
	for _, line := range got {
		if strings.Contains(line, "11.22.33.44") {
			t.Errorf("IP 字面量被写进了 fake-ip-filter: %s", line)
		}
	}
	if n := strings.Count(strings.Join(got, "\n"), "DOMAIN,a.example.net,real-ip"); n != 1 {
		t.Errorf("重复的代理域名写了 %d 次", n)
	}

	// 代理服务器解析用直连 DNS,且不带 #RULES
	cfg := dnsConfigMap(t, r)
	ns, _ := cfg["proxy-server-nameserver"].([]string)
	if len(ns) != 1 || ns[0] != "udp://223.5.5.5:53" {
		t.Errorf("proxy-server-nameserver = %v", ns)
	}
	if strings.Contains(ns[0], "#RULES") {
		t.Error("proxy-server-nameserver 不该带 #RULES:隧道未就绪时这个解析不能依赖分流")
	}
}
