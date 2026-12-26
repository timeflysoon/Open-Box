package mihomo

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func tunCfg(auto bool) map[string]any {
	m := map[string]any{"type": "tun"}
	if auto {
		m["auto_redirect"] = true
	}
	return map[string]any{"inbounds": []any{m}}
}

// 进内核前放行的端口:黑名单要把「去程与回程」都打上放行位,本机发出的也要打。
func TestEntryNftFromProfilePorts(t *testing.T) {
	profile := map[string]any{"bypassPorts": "22,3389"}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(true), LANIfaces: []string{"br-lan"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"chain entry_bypass_in", "chain entry_bypass_out",
		"th dport { 22, 3389 }", "th sport { 22, 3389 }", "0x02000000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺 %q:\n%s", want, out)
		}
	}
}

// 端口白名单要按局域网口写;拿不到接口名时宁可报错,也不要生成一份不生效的规则。
func TestEntryNftFromProfileWhitelistNeedsLAN(t *testing.T) {
	profile := map[string]any{"bypassPortsWhitelist": "443", "bypassPortsMode": "whitelist"}
	if _, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(true)}); err == nil {
		t.Fatal("没有局域网口应当报错")
	}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(true), LANIfaces: []string{"br-lan"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `iifname { "br-lan" }`) || !strings.Contains(out, "th dport != { 443 }") {
		t.Errorf("白名单规则不对:\n%s", out)
	}
}

// 纯 TUN(没有 auto_redirect)靠连接跟踪的应答方向放行。
func TestEntryNftFromProfilePureTun(t *testing.T) {
	profile := map[string]any{"bypassPorts": "22"}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(false)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ct direction reply meta mark set meta mark or 0x02000000") {
		t.Errorf("纯 TUN 缺应答方向放行:\n%s", out)
	}
}

// 不进内核的终端:按来源地址打放行位。
func TestEntryNftFromProfileBypassTerminal(t *testing.T) {
	profile := map[string]any{"clientRoutes": []any{
		map[string]any{"enabled": true, "bypass": true, "match": "ip", "sources": []any{"192.168.1.50"}},
	}}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(true), LANIfaces: []string{"br-lan"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ip saddr { 192.168.1.50/32 }") {
		t.Errorf("缺终端放行:\n%s", out)
	}
}

// TUN 的 tcpMss 两个内核都靠入口 nft 实现(sing-box 的 tun 没有这个选项)。
func TestEntryNftFromProfileTCPMss(t *testing.T) {
	profile := map[string]any{"tun": map[string]any{"tcpMss": float64(1400)}}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: profile, Config: tunCfg(true)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "chain tcp_mss_out") || !strings.Contains(out, "maxseg size set 1400") {
		t.Errorf("缺 MSS 钳制:\n%s", out)
	}
}

// 什么都没有时不该产出规则(否则会白建一张 nft 表)。
func TestEntryNftFromProfileEmpty(t *testing.T) {
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: map[string]any{}, Config: tunCfg(true)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("空档案不该产出规则:\n%s", out)
	}
}

// 端口放行必须排除 FakeIP 占位池(上游 GitHub #572 / #517):占位地址只有内核认得,
// 放走之后从 WAN 发出去哪都到不了。sing-box 的池是 core 随配置给的,不能靠猜。
func TestEntryNftFromProfileExcludesFakeIPPool(t *testing.T) {
	profile := map[string]any{"bypassPorts": "443"}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{
		Profile: profile, Config: tunCfg(true), LANIfaces: []string{"br-lan"},
		FakeIPPools: []string{"198.19.0.0/16", "2001:2::/49"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"meta nfproto ipv4 ip daddr != { 198.19.0.0/16 }",
		"meta nfproto ipv6 ip6 daddr != { 2001:2::/49 }",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("端口放行没排除 FakeIP 池,缺 %q:/n%s", want, out)
		}
	}
}

// 终端分流「直连」的终端:查询在 dnsmasq 之前改道进内核 DNS 入站(7853),
// 否则 dnsmasq 转发的来源都是本机,内核按终端答解析的那部分失效。
func TestEntryNftFromProfileTerminalDNS(t *testing.T) {
	profile := map[string]any{
		"dns": map[string]any{"split": true, "mode": "dnsmasq"},
		"clientRoutes": []any{
			map[string]any{"enabled": true, "match": "ip", "sources": []any{"192.168.1.50"}, "outbound": "direct"},
		},
	}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{
		Profile: profile, Config: tunCfg(true), LANIfaces: []string{"br-lan"},
		Builtin: singbox.BuiltinTags{Direct: "direct", Block: "block"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "chain terminal_dns") || !strings.Contains(out, "redirect to :7853") {
		t.Errorf("缺终端 DNS 改道:\n%s", out)
	}
}

// auto_redirect + TUN DNS 时,sing-box 也要有 511 的三条链:
// 路由器自身到直连 DNS 走 main 表(entry_bypass_out),终端绕过 dnsmasq 直打 TUN DNS / fake-ip 池要 drop。
func TestEntryNftFromProfileProtectTunDNS(t *testing.T) {
	cfg := map[string]any{
		"inbounds": []any{map[string]any{"type": "tun", "auto_redirect": true, "dns_mode": "hijack",
			"dns_address": []any{"172.19.0.2"}}},
		"dns": map[string]any{"servers": []any{
			map[string]any{"type": "udp", "tag": "dns-direct", "server": "223.5.5.5"},
			map[string]any{"type": "tcp", "tag": "dns-proxy", "server": "1.1.1.1", "detour": "其他"},
			map[string]any{"type": "fakeip", "tag": "dns-fakeip"},
		}},
	}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{
		Profile: map[string]any{}, Config: cfg, LANIfaces: []string{"br-lan"},
		FakeIPPools: []string{"198.19.0.0/16"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"chain entry_bypass_out",
		`meta skuid 0 ip daddr { 223.5.5.5 } meta l4proto { tcp, udp } th dport 53`,
		"chain terminal_dns_forward", "chain terminal_dns_egress",
		`oifname != "openbox-tun" ip daddr 172.19.0.2 meta l4proto { tcp, udp } th dport 53 counter drop`,
		`oifname != "openbox-tun" ip daddr 198.18.0.0/15 counter drop`,
		`oifname != "openbox-tun" ip6 daddr fdfe:dcba:9876::2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺 %q:\n%s", want, out)
		}
	}

	// 关掉 auto_redirect:511 仍保留终端 DNS 防泄露链(纯 tun 也拦直打 TUN DNS),
	// 但没有 DNS 上游记号与 dnsmasq 的 terminal_dns 改道链。
	cfgPure := map[string]any{"inbounds": []any{map[string]any{"type": "tun", "tag": "tun-in"}}}
	out, err = BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: map[string]any{}, Config: cfgPure})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"chain terminal_dns_forward", "chain terminal_dns_egress", `oifname != "openbox-tun" ip daddr 172.19.0.2 meta l4proto { tcp, udp } th dport 53 counter drop`} {
		if !strings.Contains(out, want) {
			t.Errorf("纯 tun 缺 %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"chain terminal_dns {", "meta skuid 0 ip daddr"} {
		if strings.Contains(out, bad) {
			t.Errorf("纯 tun 不该有 %q:\n%s", bad, out)
		}
	}

	// 直连 DNS 是 DoT 域名时,取它 bootstrap 的 IP(不猜)
	cfg2 := map[string]any{
		"inbounds": []any{map[string]any{"type": "tun", "auto_redirect": true,
			"dns_address": []any{"172.19.0.2"}}},
		"dns": map[string]any{"servers": []any{
			map[string]any{"type": "tls", "tag": "dns-direct", "server": "dns.example", "domain_resolver": "dns-direct-bootstrap"},
			map[string]any{"type": "udp", "tag": "dns-direct-bootstrap", "server": "223.6.6.6"},
		}},
	}
	out, err = BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: map[string]any{}, Config: cfg2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ip daddr { 223.6.6.6 }") {
		t.Errorf("DoT 直连 DNS 应取 bootstrap IP:\n%s", out)
	}
}

func TestEntryNftFromProfilePureTunDNSUpstreamBypass(t *testing.T) {
	cfg := tunCfg(false)
	cfg["dns"] = map[string]any{"servers": []any{
		map[string]any{"tag": "dns-direct", "server": "223.5.5.5", "type": "udp"},
		map[string]any{"tag": "dns-direct__alt1", "server": "119.29.29.29", "type": "udp"},
	}}
	out, err := BuildEntryNftFromProfile(singbox.EntryNftRequest{Profile: map[string]any{}, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "meta skuid 0 ip daddr { 119.29.29.29, 223.5.5.5 } meta l4proto { tcp, udp } th dport 53") {
		t.Fatalf("纯 TUN 缺直连 DNS 上游放行(521):\n%s", out)
	}
}
