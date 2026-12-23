package system

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readMeta(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, initdMetaFile))
	if err != nil {
		t.Fatalf("读元数据:%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("解析元数据:%v(%s)", err, raw)
	}
	return m
}

func TestDNSForwardMeta(t *testing.T) {
	// dnsmasq + domains:名单条数、展开与超集说明都记下来
	got := DNSForwardMeta("dnsmasq",
		TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com", "b.com"},
			Expanded: []ExpandedItem{{Tag: "geosite-x", Count: 12}},
			Superset: []SupersetItem{{Tag: "geosite-x", Regex: ".*\\.x$", Suffix: "x"}}},
		TakeoverPlan{Mode: PlanDomains})
	want := map[string]any{
		"dnsForward": "domains", "dnsForwardReason": "", "dnsForwardPlanned": "domains",
		"dnsForwardDomains": 2, "dnsForwardExpanded": []string{"geosite-x:12"},
		"dnsForwardSuperset": []string{"geosite-x:x"},
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || jsonOf(t, g) != jsonOf(t, v) {
			t.Errorf("%s = %v,想要 %v", k, got[k], v)
		}
	}
	// 计划阶段是 all、展开后降级成 all:两个形态分开记(上游 dnsForwardPlanned 与 dnsForward)
	got = DNSForwardMeta("dnsmasq", TakeoverPlan{Mode: PlanAll, Reason: "展不开"}, TakeoverPlan{Mode: PlanDomains})
	if got["dnsForward"] != "all" || got["dnsForwardPlanned"] != "domains" || got["dnsForwardReason"] != "展不开" || got["dnsForwardDomains"] != 0 {
		t.Fatalf("降级:%v", got)
	}
	// 非 dnsmasq:hijack → all,其它 → none,计划与实际都是这个口径
	for mode, want := range map[string]string{"hijack": "all", "off": "none", "": "none"} {
		got = DNSForwardMeta(mode, TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}}, TakeoverPlan{Mode: PlanDomains})
		if got["dnsForward"] != want || got["dnsForwardPlanned"] != want || got["dnsForwardReason"] != "" || got["dnsForwardDomains"] != 0 {
			t.Fatalf("%s:%v", mode, got)
		}
	}
	// 接管拿到空形态时按全量转发算(applyLocked 的同一个默认)
	if got = DNSForwardMeta("dnsmasq", TakeoverPlan{}, TakeoverPlan{}); got["dnsForward"] != "all" || got["dnsForwardPlanned"] != "all" {
		t.Fatalf("空形态:%v", got)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRecordForwardKeepsOtherKeys(t *testing.T) {
	dir := t.TempDir()
	s := &InitdDNSState{ConfigDir: dir, DataDir: t.TempDir()}
	ctx := context.Background()
	if err := s.Prepare(ctx, "dnsmasq"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordForward(ctx, "dnsmasq",
		TakeoverPlan{Mode: PlanDomains},
		TakeoverPlan{Mode: PlanDomains, Domains: []string{"a.com"}, Expanded: []ExpandedItem{{Tag: "t", Count: 1}}}); err != nil {
		t.Fatal(err)
	}
	meta := readMeta(t, dir)
	if meta["dnsMode"] != "dnsmasq" {
		t.Fatalf("Prepare 写的 dnsMode 被抹掉了:%v", meta)
	}
	fl, _ := meta["firstLayer"].(map[string]any)
	if fl == nil || fl["dnsMode"] != "dnsmasq" || fl["dnsForward"] != "domains" || fl["dnsForwardDomains"] != float64(1) {
		t.Fatalf("firstLayer:%v", meta["firstLayer"])
	}
	// 再 Prepare 一次(停 / 重启内核之前):firstLayer 不能被整份覆盖掉
	if err := s.Prepare(ctx, "hijack"); err != nil {
		t.Fatal(err)
	}
	meta = readMeta(t, dir)
	if meta["dnsMode"] != "hijack" {
		t.Fatalf("dnsMode:%v", meta["dnsMode"])
	}
	if fl, _ = meta["firstLayer"].(map[string]any); fl == nil || fl["dnsForward"] != "domains" || fl["dnsMode"] != "hijack" {
		t.Fatalf("Prepare 应保留 other keys 并同步 firstLayer.dnsMode:%v", meta)
	}
	// 读侧拿到的就是这份
	got, ok := ReadForwardMeta(dir)
	if !ok || got.DNSMode != "hijack" || got.Forward != "domains" || got.Domains != 1 ||
		len(got.Expanded) != 1 || got.Expanded[0] != "t:1" || got.Planned != "domains" {
		t.Fatalf("ReadForwardMeta = %+v, %v", got, ok)
	}
}

func TestReadForwardMetaWithoutRecord(t *testing.T) {
	dir := t.TempDir()
	// 没有元数据 / 老版本只写了 dnsMode / 坏 JSON:都拿不到,调用方退回按现状推算
	if _, ok := ReadForwardMeta(dir); ok {
		t.Fatal("没有元数据不该拿到")
	}
	if err := os.WriteFile(filepath.Join(dir, initdMetaFile), []byte(`{"dnsMode":"dnsmasq"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadForwardMeta(dir); ok {
		t.Fatal("没有 firstLayer 不该拿到")
	}
	if err := os.WriteFile(filepath.Join(dir, initdMetaFile), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadForwardMeta(dir); ok {
		t.Fatal("坏 JSON 不该拿到")
	}
	// 有 firstLayer 但没写形态:同样不猜
	if err := os.WriteFile(filepath.Join(dir, initdMetaFile), []byte(`{"firstLayer":{"dnsMode":"dnsmasq"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadForwardMeta(dir); ok {
		t.Fatal("firstLayer 没有 dnsForward 不该拿到")
	}
}

// 部署时把第一层判定合并进 config.meta.json 的 firstLayer:DNS 转发那几个键(接管之后才写)要留着,
// 新键并进去;老元数据缺键时照样写,不报错。
func TestRecordFirstLayerMerge(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.meta.json"),
		[]byte(`{"dnsMode":"dnsmasq","firstLayer":{"dnsMode":"dnsmasq","dnsForward":"all","dnsForwardReason":"x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &InitdDNSState{ConfigDir: dir}
	if err := s.RecordFirstLayer(context.Background(), map[string]any{
		"nativeBypass": map[string]any{"enabled": true}, "rejectQuic": true,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	fl, _ := meta["firstLayer"].(map[string]any)
	if fl["dnsForward"] != "all" || fl["dnsForwardReason"] != "x" || fl["rejectQuic"] != true {
		t.Fatalf("%v", fl)
	}
	if nb, _ := fl["nativeBypass"].(map[string]any); nb["enabled"] != true {
		t.Fatalf("%v", fl)
	}
	// 另一个内核留下的键要清掉(切内核后键集不同):先塞一个多余键再写一次
	if err := s.RecordFirstLayer(context.Background(), map[string]any{"fakeIp": true}); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "config.meta.json"))
	_ = json.Unmarshal(raw, &meta)
	fl, _ = meta["firstLayer"].(map[string]any)
	if _, has := fl["nativeBypass"]; has {
		t.Fatalf("不该留下另一个内核的键: %v", fl)
	}
	if fl["dnsForward"] != "all" || fl["fakeIp"] != true {
		t.Fatalf("DNS 转发的键要保留: %v", fl)
	}
	// 没有 firstLayer 的元数据:新建一份,不报错
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "config.meta.json"), []byte(`{"dnsMode":"hijack"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&InitdDNSState{ConfigDir: dir2}).RecordFirstLayer(context.Background(), map[string]any{"fakeIp": true}); err != nil {
		t.Fatal(err)
	}
}
