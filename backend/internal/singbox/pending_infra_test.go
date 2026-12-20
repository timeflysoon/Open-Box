package singbox

import "testing"

// 511 的 applied「需要重新部署」分类:明细 → (reason, message)。文案取自 511 面板二进制与 .5 实测。
func TestInfraChange(t *testing.T) {
	cases := []struct {
		name    string
		details []string
		reason  string
		message string
	}{
		{"dns_mode 单独一条", []string{DetailDNSMode}, InfraReasonDNS, "DNS 接管方式变化需要重新部署"},
		{"dns_mode 优先于其它 dns 明细", []string{DetailDNSFakeIP, DetailDNSMode}, InfraReasonDNS, "DNS 接管方式变化需要重新部署"},
		{"dns 基础设置 fakeip", []string{DetailDNSFakeIP}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 基础设置 split 两项", []string{DetailDNSFakeIP, DetailDNSUpstreams}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 上游", []string{DetailDNSUpstreams}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 域名上游", []string{DetailDNSDomainUpstreams}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 重写", []string{DetailDNSRewrite}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 域名过滤", []string{DetailDNSFilter}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"dns 监听 53", []string{DetailDNSListen53}, InfraReasonDNS, "DNS 监听或基础设置变化需要重新部署"},
		{"节点专用 DNS 单独一条", []string{DetailDNSNodeResolver, DetailNodesAndGroups}, InfraReasonDNS, "新增或变更的节点专用 DNS 需要重启内核后生效"},
		{"tun 设置", []string{DetailTunSettings}, InfraReasonEntry, "TUN、监听或系统入口变化需要重新部署"},
		{"旁路端口", []string{DetailBypassPorts}, InfraReasonEntry, "TUN、监听或系统入口变化需要重新部署"},
		{"共享服务器", []string{DetailSharedServers}, InfraReasonEntry, "TUN、监听或系统入口变化需要重新部署"},
		// 非基础设施类(可在线热更新 / 不处理):不拦
		{"节点", []string{DetailNodesAndGroups, DetailChainProxies}, "", ""},
		{"分流", []string{DetailRoutingPolicies}, "", ""},
		{"终端分流", []string{DetailClientRoutes}, "", ""},
		{"直连旁路", []string{DetailDirectBypass}, "", ""},
		{"屏蔽 QUIC", []string{DetailRejectQUIC}, "", ""},
		{"空明细", nil, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason, msg := InfraChange(c.details)
			if reason != c.reason || msg != c.message {
				t.Fatalf("InfraChange(%v) = (%q, %q),想要 (%q, %q)", c.details, reason, msg, c.reason, c.message)
			}
		})
	}
}

// 档案顶层键是否影响配置(511:只改被忽略的键的 PUT 不回 applied)。
func TestProfileKeyAffectsConfig(t *testing.T) {
	for _, k := range []string{"dns", "tun", "routing", "ipv6", "servers", "rejectQuic", "chainProxies", "unknownKey"} {
		if !ProfileKeyAffectsConfig(k) {
			t.Errorf("%s 应算影响配置", k)
		}
	}
	for _, k := range []string{"updates", "traffic", "shareRegions", "serverInfo", "clashApiSecret", "bandwidth", "mihomoTlsSniffPorts"} {
		if ProfileKeyAffectsConfig(k) {
			t.Errorf("%s 应算被忽略的键", k)
		}
	}
}
