package entrybypass

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func fakeShape(sets map[string]RuleShape) ShapeFunc {
	return func(_ context.Context, tag string) (RuleShape, error) {
		if s, ok := sets[tag]; ok {
			return s, nil
		}
		return RuleShape{}, errors.New("规则库里没有这个分类")
	}
}

// 假 IP 池由调用方给(上游写死 198.19.0.0/16;main 的 v4 池可以按档案改):
// 占位地址必须从直连集合里扣掉,否则它们会在入口先被放走,内核里的域名规则根本没机会执行。
func TestBuildDeductsGivenFakeIPPools(t *testing.T) {
	plan := BypassPlan{Enabled: true, Sets: []string{"geoip-private"}, FakeIP: true}
	shapes := map[string]RuleShape{
		"geoip-private": {CIDRs: []string{"10.0.0.0/8", "198.20.0.0/15"}, DomainKeys: []string{}, OtherKeys: []string{}},
	}
	// 这台设备的池是 198.20.0.0/15(档案 dns.fakeIpRange 改过),不是上游的 198.19.0.0/16
	res := Build(context.Background(), &plan, Deps{Shape: fakeShape(shapes), FakeIPPools: []string{"198.20.0.0/15", "2001:2::/49"}})
	if !res.Enabled {
		t.Fatalf("应当放行: %+v", res.Checked)
	}
	if got := res.CIDRs["geoip-private"]; len(got) != 1 || got[0] != "10.0.0.0/8" {
		t.Fatalf("应只留下 10.0.0.0/8,实际 %v", got)
	}
	if tr := res.Trimmed["geoip-private"]; len(tr.Removed) == 0 || !strings.Contains(strings.Join(tr.Removed, ","), "FakeIP") {
		t.Fatalf("应记下扣掉 FakeIP 池: %+v", tr)
	}
}

// 没传池子时用上游的两个固定值(与 Node 端 FAKEIP_V4 / FAKEIP_V6 一致)。
func TestBuildDefaultsToUpstreamPools(t *testing.T) {
	plan := BypassPlan{Enabled: true, Sets: []string{"geoip-test"}, FakeIP: true}
	shapes := map[string]RuleShape{
		"geoip-test": {CIDRs: []string{DefaultFakeIPv4Pool, "1.2.3.0/24"}, DomainKeys: []string{}, OtherKeys: []string{}},
	}
	res := Build(context.Background(), &plan, Deps{Shape: fakeShape(shapes)})
	if got := res.CIDRs["geoip-test"]; len(got) != 1 || got[0] != "1.2.3.0/24" {
		t.Fatalf("默认池没扣掉: %v", got)
	}
}

// 到地址空间末尾的区间:终点收回一个地址(sing-tun 编不进 nft 集合,连同集合里别的段会让 auto_redirect 起不来)。
func TestBuildTrimsEndOfAddressSpace(t *testing.T) {
	plan := BypassPlan{Enabled: true, Sets: []string{"geoip-private"}}
	shapes := map[string]RuleShape{
		"geoip-private": {CIDRs: []string{"224.0.0.0/3"}, DomainKeys: []string{}, OtherKeys: []string{}},
	}
	res := Build(context.Background(), &plan, Deps{Shape: fakeShape(shapes)})
	if !res.Enabled {
		t.Fatalf("应当放行: %+v", res.Checked)
	}
	for _, c := range res.CIDRs["geoip-private"] {
		if strings.HasSuffix(c, "/0") || c == "224.0.0.0/3" {
			t.Fatalf("末尾区间没有收回:%v", res.CIDRs["geoip-private"])
		}
	}
}

// 带域名 / 端口等条件的集合不能整份按 IP 放行(会放大直连范围),一律走兼容路径进内核。
func TestBuildBlocksNonPureIPSet(t *testing.T) {
	plan := BypassPlan{Enabled: true, Sets: []string{"geosite-cn"}}
	shapes := map[string]RuleShape{
		"geosite-cn": {CIDRs: []string{"1.2.3.0/24"}, DomainKeys: []string{"domain_suffix"}, OtherKeys: []string{}},
	}
	res := Build(context.Background(), &plan, Deps{Shape: fakeShape(shapes)})
	if res.Enabled || len(res.Sets) != 0 {
		t.Fatalf("不该放行: %+v", res.Sets)
	}
	if !strings.Contains(res.Reason, "不是纯目标 IP 规则") {
		t.Fatalf("原因不对: %s", res.Reason)
	}
}

// 计划里没有的集合:Approved 必须是 false(调用方据此写占位,不能沿用上次写满的文件)。
func TestApprovedOnlyForPlanSets(t *testing.T) {
	res := EntryBypass{Enabled: true, Sets: []string{"geoip-cn"}, Trimmed: map[string]TrimmedSet{
		"geoip-cn": {CIDRs: []string{"1.2.3.0/24"}},
	}}
	if full, cidrs := res.Approved("geoip-cn"); !full || len(cidrs) != 1 {
		t.Fatalf("geoip-cn 应放行并带裁剪网段:%v %v", full, cidrs)
	}
	if full, _ := res.Approved("geoip-us"); full {
		t.Fatal("geoip-us 不在计划里,不该放行")
	}
	off := EntryBypass{Enabled: false, Sets: []string{"geoip-cn"}}
	if full, _ := off.Approved("geoip-cn"); full {
		t.Fatal("结论整体未启用时不该放行")
	}
}

// 526:core 的 fakeIpPools 在 IPv6 关闭时只带 v4,但 nativeBypass 仍要扣固定 v6 池 2001:2::/49。
func TestEnsureDefaultFakeIPv6(t *testing.T) {
	if got := EnsureDefaultFakeIPv6(nil); len(got) != 0 {
		t.Fatalf("空池保持为空(走默认两个): %v", got)
	}
	got := EnsureDefaultFakeIPv6([]string{"198.20.0.0/15"})
	if len(got) != 2 || got[0] != "198.20.0.0/15" || got[1] != DefaultFakeIPv6Pool {
		t.Fatalf("应补默认 v6 池: %v", got)
	}
	both := EnsureDefaultFakeIPv6([]string{"198.19.0.0/16", DefaultFakeIPv6Pool})
	if len(both) != 2 {
		t.Fatalf("已有 v6 池不应重复追加: %v", both)
	}
}
