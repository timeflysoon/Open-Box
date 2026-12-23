package mihomo

import (
	"context"
	"net/netip"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
)

// 入口旁路的实现搬到了 internal/entrybypass(两个内核共用一份,与上游 system/native-bypass.mjs 的位置一致)。
// 这里保留原来的类型名与函数名,mihomo 的调用点(entrydirect / routeshape / entrynft)不用改。

// EarlierRule 是 bypassPlan 里「排在前面的规则」。
type EarlierRule = entrybypass.EarlierRule

// PendingItem 是 bypassPlan 里一个「要放行、但前面有规则会抢地址」的站点集。
type PendingItem = entrybypass.PendingItem

// BypassPlan 是 core bypassPlan 的结果(上游的 gn)。
type BypassPlan = entrybypass.BypassPlan

// UserList 是一份用户规则集链接的信息。
type UserList = entrybypass.UserList

// CheckedSet 是一个站点集的检查结果。
type CheckedSet = entrybypass.CheckedSet

// TrimmedSet 是被扣过地址的规则集。
type TrimmedSet = entrybypass.TrimmedSet

// EntryBypass 是入口旁路的结论。
type EntryBypass = entrybypass.EntryBypass

// EntryBypassDeps 是 BuildEntryBypass 要的外部东西。
type EntryBypassDeps = entrybypass.Deps

// BuildEntryBypass 对应上游 ii。plan 为 nil、或没有要放行的站点集时,返回空结果(只带 plan 的 fakeIp 与 reason)。
//
// 扣除用的池和上游一致是 sing-box 的占位段(fakeIPPools:198.19.0.0/16、2001:2::/49)——上游 native-bypass.mjs
// 写死 FAKEIP_V4/V6,两个内核共用这一份结论。mihomo 自己的占位段(198.18.0.0/16、2001:2:0:8000::/49)与
// 它的 REJECT 段由 entrydirect 在合并直连 IP 段之后统一扣(entryDirectReserved),口径与上游 provider 相同;
// 这里不重复扣,免得同一份池出现两个来源、以后只改了一处。
func BuildEntryBypass(ctx context.Context, plan *BypassPlan, d EntryBypassDeps) EntryBypass {
	if len(d.FakeIPPools) == 0 {
		d.FakeIPPools = fakeIPPools
	}
	return entrybypass.Build(ctx, plan, d)
}

// containsString 报告 list 里有没有 s。
func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// bypassPoolsForProfile 是 mihomo 侧算入口旁路要扣的 FakeIP 池,口径同上游 526:
// v4 取档案 dns.fakeIpRange(合法 IPv4 CIDR /15~/24 取网络地址),没填用 sing-box 的 198.19.0.0/16;
// v6 固定 2001:2::/49(不论 ipv6 是否开)。
func bypassPoolsForProfile(profile map[string]any) []string {
	v4 := fakeIPv4Pool
	if dns, _ := profile["dns"].(map[string]any); dns != nil {
		if s, ok := dns["fakeIpRange"].(string); ok {
			if p, err := netip.ParsePrefix(strings.TrimSpace(s)); err == nil && p.Addr().Is4() && p.Bits() >= 15 && p.Bits() <= 24 {
				v4 = p.Masked().String()
			}
		}
	}
	return []string{v4, fakeIPv6Pool}
}
