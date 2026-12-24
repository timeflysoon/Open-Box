package routing

import (
	"net/netip"
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/ipx"
)

// privatePolicyPunchCIDRs 对应上游 v0.1.520 engine.privatePolicyPunchCIDRs:
// 从目标覆写 IP 与启用目标分流的 ipCidr 里取出与私网段重叠的候选,扣掉本机受保护网段后,
// 得到要从「私网直连」规则 / Mihomo GEOIP,lan / TUN 排除表里挖掉的 CIDR。
//
// 候选顺序:先 targetOverrides 的 IP 目标(仅指向启用策略的),再 activePolicies 的 ipCidr。
// 注意上游口径是「完整候选段减去受保护段」,不是先与私网段求交;最后按候选顺序拆分、去重保序。
func privatePolicyPunchCIDRs(conf Routing, localSubnets []string) []string {
	candidates := []string{}
	for _, ov := range conf.TargetOverrides {
		if _, _, ok := activePolicyByID(conf.ActivePolicies, ov.PolicyID); !ok {
			continue
		}
		if a, ok := ov.IPAddr(); ok {
			candidates = append(candidates, netip.PrefixFrom(a, a.BitLen()).String())
		}
	}
	for _, p := range conf.ActivePolicies {
		candidates = append(candidates, p.IPCidr...)
	}
	if len(candidates) == 0 {
		return []string{}
	}

	private := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("fc00::/7"),
	}
	// 受保护段:本机 LAN + OpenBox TUN + 回环 + 链路本地;组播也显式保护(普通私网候选不会触及,
	// 宽网段如 0.0.0.0/0 时避免把 224/4、ff00::/8 挖出 TUN 排除表)。
	protected := make([]any, 0, len(localSubnets)+8)
	for _, s := range localSubnets {
		protected = append(protected, s)
	}
	for _, s := range []string{
		"172.19.0.0/30", "fdfe:dcba:9876::/126",
		"127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10",
		"224.0.0.0/4", "ff00::/8",
	} {
		protected = append(protected, s)
	}

	out := []string{}
	seen := map[string]bool{}
	for _, raw := range candidates {
		p, ok := punchPrefix(raw)
		if !ok {
			continue
		}
		overlaps := false
		for _, pr := range private {
			if p.Overlaps(pr) {
				overlaps = true
				break
			}
		}
		if !overlaps {
			continue
		}
		for _, part := range ipx.SubtractCidrs([]any{p.String()}, protected) {
			if !seen[part] {
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return out
}

// punchPrefix 解析候选 CIDR 或裸 IP(裸 IP 按 /32、/128),网段规整为网络地址。
func punchPrefix(s string) (netip.Prefix, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Prefix{}, false
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, false
		}
		return p.Masked(), true
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}
