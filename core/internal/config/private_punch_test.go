package config

import (
	"net/netip"
	"testing"
)

// v0.1.520:目标分流 ipCidr / 目标覆写里的私网段不能被 TUN route_exclude 排除,同时继续保护
// 本机 LAN、回环、链路本地、TUN 与组播。
func TestBuildTunPolicyPrivateCIDRHoles(t *testing.T) {
	a := sk("A", "s1.example.com", 1)
	profile := `"profile":{"dns":{"mode":"off"},"routing":{"policies":[` +
		`{"id":"p","name":"内网代理","default":"proxy","ipCidr":["10.10.0.0/16","8.8.8.0/24"]}],` +
		`"targetOverrides":[{"target":"192.168.1.5","policyId":"p"}]},"fallbackDefault":"direct"}` +
		`,"localSubnets":["10.10.0.0/24","192.168.2.0/24"]`
	res := bhMust(t, `{"nodes":[`+a+`],"userGroups":[{"id":"s","name":"S","members":["A"]}],`+profile+`}`)
	ex := tunExclude(t, tunOf(t, res))
	covers := func(addr string) bool {
		a := netip.MustParseAddr(addr)
		for _, c := range ex {
			p, err := netip.ParsePrefix(c)
			if err == nil && p.Contains(a) {
				return true
			}
		}
		return false
	}
	// 10.10.0.0/16 去掉 localSubnet 10.10.0.0/24 后剩下的片段不再被排除。
	if covers("10.10.1.1") || covers("10.10.255.1") {
		t.Fatalf("10.10/16 应被挖出 TUN 排除表: %v", ex)
	}
	// 192.168.1.5/32 被挖出;本机 LAN、TUN、回环、链路本地、组播继续排除。
	if covers("192.168.1.5") {
		t.Fatalf("目标覆写 192.168.1.5/32 应被挖出: %v", ex)
	}
	for _, keep := range []string{"10.10.0.1", "192.168.2.1", "169.254.1.1", "224.0.0.1"} {
		if !covers(keep) {
			t.Fatalf("受保护地址 %s 不应被挖掉: %v", keep, ex)
		}
	}
	// TUN 网段本来就不在 route_exclude_address 里,挖洞后也不能被重新排除。
	if covers("172.19.0.1") {
		t.Fatalf("TUN 网段不应进入排除表: %v", ex)
	}
	// 公网段不产生洞。
	if covers("8.8.8.8") {
		t.Fatalf("公网段不该进入 TUN 排除变化: %v", ex)
	}
}
