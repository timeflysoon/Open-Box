package kernelgen

import (
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
)

// nativeBypassPlanKey 的算法照上游 jn():sets / pending / fakeIp 的稳定指纹,
// 成员排序、pending 按站点集名排、against 的 geoip / cidrs 也排序,不含 enabled / reason。
func TestBypassPlanKey(t *testing.T) {
	p := entrybypass.BypassPlan{
		Enabled: true, Reason: "不该进指纹",
		Sets:   []string{"b", "a"},
		FakeIP: true,
		Pending: []entrybypass.PendingItem{
			{Policy: "乙", Sets: []string{"y", "x"}, Against: []entrybypass.EarlierRule{{Name: "n", Geoip: []string{"g2", "g1"}, Cidrs: []string{"2.2.2.0/24", "1.1.1.0/24"}}}},
			{Policy: "甲", Sets: []string{"z"}, Against: []entrybypass.EarlierRule{}},
		},
	}
	// pending 按 policy 排(UTF-8 字节序:乙 < 甲);键序与上游 jn() 一致:sets → pending → fakeIp
	want := `{"sets":["a","b"],"pending":[{"policy":"乙","sets":["x","y"],"against":[{"name":"n","geoip":["g1","g2"],"cidrs":["1.1.1.0/24","2.2.2.0/24"]}]},{"policy":"甲","sets":["z"],"against":[]}],"fakeIp":true}`
	if got := bypassPlanKey(p); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// 解出来的旁路结论(没有 pending)要补成空数组;526 起生效时带 via(nft/route),
// 不给 firstLayer 里出现 null。
func TestEntryBypassMap(t *testing.T) {
	m := entryBypassMap(entrybypass.EntryBypass{Enabled: true, Sets: []string{"geoip-cn"}}, false)
	if m["enabled"] != true {
		t.Fatalf("%v", m)
	}
	if m["via"] != "route" {
		t.Fatalf("纯 tun 应带 via=route: %v", m["via"])
	}
	if nft := entryBypassMap(entrybypass.EntryBypass{Enabled: true, Sets: []string{"geoip-cn"}}, true); nft["via"] != "nft" {
		t.Fatalf("nft 应带 via=nft: %v", nft["via"])
	}
	if off := entryBypassMap(entrybypass.EntryBypass{Enabled: false, Sets: []string{}}, false); off["via"] != nil {
		t.Fatalf("未启用不应带 via: %v", off)
	}
	if sets, _ := m["sets"].([]any); len(sets) != 1 {
		t.Fatalf("%v", m["sets"])
	}
	if pending, _ := m["pending"].([]any); pending == nil {
		t.Fatalf("pending 要给空数组: %v", m["pending"])
	}
}

// 档案指纹(Pu)的形状:只带上游用到的几个键。
func TestInputsOf(t *testing.T) {
	profile := map[string]any{
		"dns":          map[string]any{"mode": "dnsmasq", "split": true, "fakeIpForProxy": true, "other": 1},
		"directBypass": true,
		"clientRoutes": []any{map[string]any{"id": "x"}},
		"tun":          map[string]any{"autoRedirect": true, "stack": "mixed"},
	}
	m := inputsOf(profile)
	dns, _ := m["dns"].(map[string]any)
	if len(dns) != 3 || dns["mode"] != "dnsmasq" {
		t.Fatalf("%v", dns)
	}
	tun, _ := m["tun"].(map[string]any)
	if len(tun) != 1 || tun["autoRedirect"] != true {
		t.Fatalf("%v", tun)
	}
	if m["directBypass"] != true {
		t.Fatalf("%v", m)
	}
	if routes, _ := m["clientRoutes"].([]any); len(routes) != 1 {
		t.Fatalf("%v", m["clientRoutes"])
	}
}
