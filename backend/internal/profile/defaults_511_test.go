package profile

import (
	"context"
	"reflect"
	"testing"
)

// 511 全新档案的可选字段形态:未设置时不预置 fakeIpRange / domainUpstreams / fakeIpFilter / filter,
// bandwidth 不带 intervalUnit/startHour,updates 不带 days/channel,rewrite 默认已种入两条规则
// (initialized=1,无 enabled 键)。
func TestDefaultDNSMatches511Fresh(t *testing.T) {
	d := DefaultDNS(RegionCN)
	for _, k := range []string{"fakeIpRange", "domainUpstreams", "fakeIpFilter", "filter"} {
		if _, has := d[k]; has {
			t.Fatalf("511 默认 dns 不应预置 %s: %#v", k, d[k])
		}
	}
	p := Default()
	if _, has := p["chainProxies"]; has {
		t.Fatal("511 默认档案不应预置 chainProxies")
	}
	bw, _ := p["bandwidth"].(map[string]any)
	for _, k := range []string{"intervalUnit", "startHour"} {
		if _, has := bw[k]; has {
			t.Fatalf("511 默认 bandwidth 不应预置 %s: %#v", k, bw)
		}
	}
	up, _ := p["updates"].(map[string]any)["openbox"].(map[string]any)
	if len(up) != 2 || up["auto"] != false || up["hour"] != 4.0 {
		t.Fatalf("511 默认 updates 应只有 auto/hour: %#v", up)
	}
	rw, _ := d["rewrite"].(map[string]any)
	if rw == nil || numberEquals(rw["initialized"], 1) == false {
		t.Fatalf("默认 rewrite 应 initialized=1: %#v", d["rewrite"])
	}
	if _, has := rw["enabled"]; has {
		t.Fatalf("默认 rewrite 不应带 enabled 键: %#v", rw)
	}
	if !reflect.DeepEqual(rw["rules"], DefaultDNSRewrite()) {
		t.Fatalf("默认 rewrite 规则不符: %#v", rw["rules"])
	}
}

// 511 实测:仅保存 intervalHours 不写回 intervalUnit/startHour;显式写了才保存。
func TestPatchBandwidthOptionalOnlyExplicit(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	got, err := svc.Patch(ctx, j(t, `{"bandwidth":{"intervalHours":24}}`))
	if err != nil {
		t.Fatal(err)
	}
	bw, _ := got["bandwidth"].(map[string]any)
	if bw["intervalHours"] != 24.0 {
		t.Fatalf("intervalHours 没存上: %v", bw)
	}
	for _, k := range []string{"intervalUnit", "startHour"} {
		if _, has := bw[k]; has {
			t.Fatalf("未显式给出 %s 不应自动写入: %v", k, bw)
		}
	}
	got, err = svc.Patch(ctx, j(t, `{"bandwidth":{"intervalUnit":"hours"}}`))
	if err != nil {
		t.Fatal(err)
	}
	bw, _ = got["bandwidth"].(map[string]any)
	if bw["intervalUnit"] != "hours" {
		t.Fatalf("显式 intervalUnit 应保存: %v", bw)
	}
	if _, has := bw["startHour"]; has {
		t.Fatalf("未显式给出 startHour 仍不应写入: %v", bw)
	}
	got, err = svc.Patch(ctx, j(t, `{"bandwidth":{"startHour":4}}`))
	if err != nil {
		t.Fatal(err)
	}
	bw, _ = got["bandwidth"].(map[string]any)
	if bw["intervalUnit"] != "hours" || bw["startHour"] != 4.0 {
		t.Fatalf("显式给出的两项应保留: %v", bw)
	}
}

// 511 实测:可选 DNS 字段只有显式写入才出现;显式写空串/空结构也保留。
func TestPatchOptionalDNSFieldsOnlyExplicit(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dns, _ := got["dns"].(map[string]any)
	for _, k := range []string{"fakeIpRange", "domainUpstreams", "fakeIpFilter"} {
		if _, has := dns[k]; has {
			t.Fatalf("全新档案不应带 %s: %#v", k, dns[k])
		}
	}
	// 改无关键不引入它们
	if got, err = svc.Patch(ctx, j(t, `{"dns":{"region":"intl"}}`)); err != nil {
		t.Fatal(err)
	}
	dns, _ = got["dns"].(map[string]any)
	for _, k := range []string{"fakeIpRange", "domainUpstreams", "fakeIpFilter"} {
		if _, has := dns[k]; has {
			t.Fatalf("改 region 不应引入 %s: %#v", k, dns[k])
		}
	}
	// 显式空串保留
	got, err = svc.Patch(ctx, j(t, `{"dns":{"fakeIpRange":""}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx)
	dns, _ = got["dns"].(map[string]any)
	if v, ok := dns["fakeIpRange"].(string); !ok || v != "" {
		t.Fatalf("显式 fakeIpRange=\"\" 应保留: %#v", dns["fakeIpRange"])
	}
	// 显式 fakeIpFilter 只保留补丁给的内容,不补 entries/entriesByMode
	got, err = svc.Patch(ctx, j(t, `{"dns":{"fakeIpFilter":{"enabled":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fif, _ := got["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)
	if len(fif) != 1 || fif["enabled"] != true {
		t.Fatalf("fakeIpFilter 应只含显式字段: %#v", fif)
	}
	// 显式 entriesByMode 保留
	got, err = svc.Patch(ctx, j(t, `{"dns":{"fakeIpFilter":{"mode":"whitelist","entries":[],"entriesByMode":{"whitelist":["a.com"],"blacklist":[],"rule":[]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fif, _ = got["dns"].(map[string]any)["fakeIpFilter"].(map[string]any)
	if _, has := fif["entriesByMode"]; !has {
		t.Fatalf("显式 entriesByMode 应保留: %#v", fif)
	}
}

// 旧 main 自动落盘的默认值只清一次;非默认值和用户显式重新写入的值都保留。
func TestRepairLegacyMainDefaults(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	stored := Default()
	bw := stored["bandwidth"].(map[string]any)
	bw["intervalUnit"] = "hours"
	bw["startHour"] = float64(4)
	dns := stored["dns"].(map[string]any)
	dns["fakeIpRange"] = ""
	dns["fakeIpFilter"] = map[string]any{
		"enabled": false, "mode": "rule", "entries": []any{},
		"entriesByMode": map[string]any{"blacklist": []any{}, "whitelist": []any{}, "rule": []any{}},
	}
	dns["rewrite"] = map[string]any{"enabled": false, "initialized": float64(0), "rules": []any{}}
	stored["updates"] = map[string]any{"openbox": map[string]any{"auto": false, "days": float64(1), "hour": float64(4), "channel": "auto"}}
	if err := st.Save(storeName, stored); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bw, _ = got["bandwidth"].(map[string]any)
	for _, k := range []string{"intervalUnit", "startHour"} {
		if _, has := bw[k]; has {
			t.Fatalf("旧默认 bandwidth.%s 应清掉: %v", k, bw)
		}
	}
	dns, _ = got["dns"].(map[string]any)
	if _, has := dns["fakeIpRange"]; has {
		t.Fatalf("旧默认 fakeIpRange 应清掉: %#v", dns)
	}
	fif, _ := dns["fakeIpFilter"].(map[string]any)
	if _, has := fif["entriesByMode"]; has {
		t.Fatalf("旧默认 entriesByMode 应清掉: %#v", fif)
	}
	if fif["enabled"] != false || fif["mode"] != "rule" {
		t.Fatalf("fakeIpFilter 其余字段应保留: %#v", fif)
	}
	rw, _ := dns["rewrite"].(map[string]any)
	if _, has := rw["enabled"]; has {
		t.Fatalf("迁移后的 rewrite 不应带 enabled: %#v", rw)
	}
	if !numberEquals(rw["initialized"], 1) || len(rw["rules"].([]any)) != 2 {
		t.Fatalf("旧空 rewrite 应迁成 511 默认两条: %#v", rw)
	}
	up, _ := got["updates"].(map[string]any)["openbox"].(map[string]any)
	if _, has := up["channel"]; has {
		t.Fatalf("旧默认 updates.channel 应清掉: %#v", up)
	}
	if _, has := up["days"]; has {
		t.Fatalf("旧默认 updates.days=1 应清掉: %#v", up)
	}
	// 已落盘清理
	var saved map[string]any
	if _, err := st.Load(storeName, &saved); err != nil {
		t.Fatal(err)
	}
	sbw, _ := saved["bandwidth"].(map[string]any)
	if _, has := sbw["intervalUnit"]; has {
		t.Fatalf("清理应写回存储: %#v", sbw)
	}
	// 迁移后用户显式写入默认形态,后续读取要保留
	got, err = svc.Patch(ctx, j(t, `{"bandwidth":{"intervalUnit":"hours","startHour":4},"dns":{"fakeIpRange":""}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx)
	if bw, _ := got["bandwidth"].(map[string]any); bw["intervalUnit"] != "hours" || bw["startHour"] != 4.0 {
		t.Fatalf("迁移后显式值应保留: %#v", bw)
	}
	if v, ok := got["dns"].(map[string]any)["fakeIpRange"].(string); !ok || v != "" {
		t.Fatalf("迁移后显式 fakeIpRange 应保留: %#v", got["dns"])
	}
}

func TestRepairLegacyMainDefaultsKeepsNonDefaults(t *testing.T) {
	svc, st := newSvc(t, nil)
	stored := Default()
	bw := stored["bandwidth"].(map[string]any)
	bw["intervalUnit"] = "days"
	bw["startHour"] = float64(23)
	dns := stored["dns"].(map[string]any)
	dns["fakeIpRange"] = "198.20.0.0/16"
	dns["fakeIpFilter"] = map[string]any{
		"enabled": true, "mode": "whitelist",
		"entriesByMode": map[string]any{"whitelist": []any{"a.com"}, "blacklist": []any{}, "rule": []any{}},
	}
	dns["rewrite"] = map[string]any{"initialized": float64(1), "rules": []any{map[string]any{"id": "mine"}}}
	if err := st.Save(storeName, stored); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if bw, _ := got["bandwidth"].(map[string]any); bw["intervalUnit"] != "days" || bw["startHour"] != 23.0 {
		t.Fatalf("非默认 bandwidth 应保留: %#v", bw)
	}
	dns, _ = got["dns"].(map[string]any)
	if dns["fakeIpRange"] != "198.20.0.0/16" {
		t.Fatalf("非空 fakeIpRange 应保留: %#v", dns["fakeIpRange"])
	}
	if fif, _ := dns["fakeIpFilter"].(map[string]any); fif["entriesByMode"] == nil {
		t.Fatalf("非空 entriesByMode 应保留: %#v", fif)
	}
	if rw, _ := dns["rewrite"].(map[string]any); rw["rules"].([]any)[0].(map[string]any)["id"] != "mine" {
		t.Fatalf("自定义 rewrite 应保留: %#v", rw)
	}
}
