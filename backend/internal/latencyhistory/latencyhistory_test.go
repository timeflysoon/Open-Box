package latencyhistory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func newSvc(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	clock := time.UnixMilli(1_700_000_000_000)
	s := &Service{
		Store: st, Now: func() time.Time { clock = clock.Add(time.Second); return clock },
		// 单测默认关掉后台定时器,需要落盘时显式 flushNow 或使用短窗口用例,避免 12 秒等待。
		FlushDelay: time.Hour, FlushMaxWait: 2 * time.Hour,
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func ts(sec int) string { return time.Unix(1_700_000_000+int64(sec), 0).UTC().Format(time.RFC3339) }

func TestSyncWithProxiesUsesSnapshotWithoutKernelCall(t *testing.T) {
	s, _ := newSvc(t)
	kernelCalls := 0
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		kernelCalls++
		return nil, errors.New("不该再请求内核")
	}
	h, err := s.SyncWithProxies(context.Background(), []singbox.KernelProxy{
		{Name: "HK", Type: "Shadowsocks", History: []singbox.KernelPoint{{Time: ts(10), Delay: 35}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if kernelCalls != 0 {
		t.Fatalf("SyncWithProxies 不应再调用 Kernel: %d", kernelCalls)
	}
	if len(h["HK"]) != 1 || h["HK"][0].Delay != 35 {
		t.Fatalf("快照里的历史应合入: %+v", h)
	}
}

func TestAddMergesSortsDedupsAndCaps(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	if h, up, err := s.Get(ctx); err != nil || len(h) != 0 || up != 0 {
		t.Fatalf("空状态: %v %v %v", h, up, err)
	}
	var in []Input
	for i := 14; i >= 0; i-- { // 乱序上报 15 条
		in = append(in, Input{Name: "HK", Time: ts(i), Delay: 0})
	}
	in = append(in, Input{Name: "HK", Time: ts(3), Delay: 0}) // 重复时刻
	h, err := s.Add(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(h["HK"]) != MaxSamples || h["HK"][0].Time != ts(5) || h["HK"][9].Time != ts(14) {
		t.Fatalf("应只留最新 10 条且从旧到新: %v", h["HK"])
	}
	_, up1, _ := s.Get(ctx)
	if up1 == 0 {
		t.Fatal("有变化应记 updatedAt")
	}
	// 完全重复的上报:没变化,updatedAt 不动
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(14), Delay: 0}}); err != nil {
		t.Fatal(err)
	}
	if _, up2, _ := s.Get(ctx); up2 != up1 {
		t.Errorf("没变化不该动 updatedAt: %d → %d", up1, up2)
	}
	// 比最旧的还旧的样本进不来
	h, _ = s.Add(ctx, []Input{{Name: "HK", Time: ts(-100), Delay: 0}})
	if h["HK"][0].Time != ts(5) {
		t.Errorf("过旧的样本不该挤掉新的: %v", h["HK"][0])
	}
	if _, up3, _ := s.Get(ctx); up3 != up1 {
		t.Errorf("被截掉的样本等于没变化,不该动 updatedAt: %d → %d", up1, up3)
	}
}

func TestAddValidationRejectsWholeBatch(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	bad := []Input{{Name: "ok", Time: ts(1), Delay: 5}}
	for name, x := range map[string]Input{
		"空名字":  {Name: " ", Time: ts(1)},
		"时间坏了": {Name: "a", Time: "昨天"},
		"没有时间": {Name: "a"},
		"负延迟":  {Name: "a", Time: ts(1), Delay: -1},
		"延迟太大": {Name: "a", Time: ts(1), Delay: maxDelayMs + 1},
		"名字太长": {Name: string(make([]rune, maxNameLen+1)), Time: ts(1)},
	} {
		var ie *InputError
		if _, err := s.Add(ctx, append(append([]Input{}, bad...), x)); !errors.As(err, &ie) {
			t.Errorf("%s 应是 InputError: %v", name, err)
		}
	}
	if h, _, _ := s.Get(ctx); len(h) != 0 {
		t.Errorf("有一条不合法整批都不记: %v", h)
	}
	big := make([]Input, MaxPerRequest+1)
	var ie *InputError
	if _, err := s.Add(ctx, big); !errors.As(err, &ie) {
		t.Errorf("超过单次上限应拒绝: %v", err)
	}
}

func TestSyncFromKernel(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "HK", Type: "Trojan", History: []singbox.KernelPoint{{Time: ts(1), Delay: 120}}},
			{Name: "自动选择", Type: "URLTest", Now: "HK", History: []singbox.KernelPoint{{Time: ts(2), Delay: 130}}},
			{Name: "坏的", Type: "Trojan", History: []singbox.KernelPoint{{Time: "x", Delay: 1}, {Time: ts(3), Delay: 0}}},
			{Name: "直连", Type: "Direct"},
		}, nil
	}
	h, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 2 || h["HK"][0].Delay != 120 || h["HK"][0].Node != "" || h["自动选择"][0].Node != "HK" {
		t.Fatalf("同步结果: %v", h)
	}
	_, up1, _ := s.Get(ctx)
	if _, err := s.Sync(ctx); err != nil { // 内核没新数据
		t.Fatal(err)
	}
	if _, up2, _ := s.Get(ctx); up2 != up1 {
		t.Error("没新数据不该动 updatedAt")
	}
}

func TestSyncCachesSampleTestLookupsPerProxy(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	var pts []singbox.KernelPoint
	for i := 0; i < MaxSamples; i++ {
		pts = append(pts, singbox.KernelPoint{Time: ts(i + 1), Delay: 100 + i})
	}
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "HK", Type: "Trojan", History: pts},
			{Name: "自动选择", Type: "URLTest", Now: "HK", History: pts},
			{Name: "手动选择", Type: "Selector", Now: "HK", History: pts},
		}, nil
	}
	nodeCalls, groupCalls := 0, 0
	s.NodeTest = func(name string) (string, string) {
		nodeCalls++
		if name != "HK" {
			t.Errorf("NodeTest name=%q", name)
		}
		return "http://test/204", "204"
	}
	s.GroupTest = func(name string) (string, string) {
		groupCalls++
		return "http://test/204", "204"
	}
	h, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h["HK"]) != MaxSamples || len(h["自动选择"]) != MaxSamples || len(h["手动选择"]) != MaxSamples {
		t.Fatalf("同步条数不对: %d %d %d", len(h["HK"]), len(h["自动选择"]), len(h["手动选择"]))
	}
	if h["HK"][0].URL != "http://test/204" || h["HK"][0].Expected == nil || *h["HK"][0].Expected != "204" {
		t.Fatalf("节点样本元信息不对: %+v", h["HK"][0])
	}
	if nodeCalls != 1 {
		t.Errorf("同一次 Sync 每个节点只应查一次 NodeTest, got %d", nodeCalls)
	}
	if groupCalls != 2 {
		t.Errorf("同一次 Sync 每个组只应查一次 GroupTest, got %d", groupCalls)
	}
}

func TestSyncUsesTestDefaultsOncePerSync(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "HK", Type: "Trojan", History: []singbox.KernelPoint{{Time: ts(1), Delay: 70}}},
			{Name: "JP", Type: "Trojan", History: []singbox.KernelPoint{{Time: ts(1), Delay: 80}}},
			{Name: "自动选择", Type: "URLTest", Now: "HK", History: []singbox.KernelPoint{{Time: ts(1), Delay: 71}}},
			{Name: "手动选择", Type: "Selector", Now: "HK", History: []singbox.KernelPoint{{Time: ts(1), Delay: 72}}},
		}, nil
	}
	nodeCalls, groupCalls := 0, 0
	s.NodeTest = func(string) (string, string) {
		t.Error("设置了 NodeTestDefaults 时不该逐节点调用 NodeTest")
		return "", ""
	}
	s.GroupTest = func(string) (string, string) {
		t.Error("设置了 GroupTestDefaults 时不该逐组调用 GroupTest")
		return "", ""
	}
	s.NodeTestDefaults = func() (string, string) {
		nodeCalls++
		return " http://test/204 ", " 204 "
	}
	s.GroupTestDefaults = func() map[string][2]string {
		groupCalls++
		return map[string][2]string{"自动选择": {"http://group/302", "200"}}
	}
	h, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if nodeCalls != 1 || groupCalls != 1 {
		t.Fatalf("默认测速设置一次 Sync 只应读取一次, got node=%d group=%d", nodeCalls, groupCalls)
	}
	if got := h["HK"]; len(got) != 1 || got[0].URL != "http://test/204" || got[0].Expected == nil || *got[0].Expected != "204" {
		t.Fatalf("HK 样本元信息不对: %+v", got)
	}
	if got := h["JP"]; len(got) != 1 || got[0].URL != "http://test/204" || got[0].Expected == nil || *got[0].Expected != "204" {
		t.Fatalf("JP 样本元信息不对: %+v", got)
	}
	if got := h["自动选择"]; len(got) != 1 || got[0].URL != "http://group/302" || got[0].Expected == nil || *got[0].Expected != "200" {
		t.Fatalf("组样本元信息不对: %+v", got)
	}
	if got := h["手动选择"]; len(got) != 1 || got[0].URL != "" || got[0].Expected != nil {
		t.Fatalf("普通 selector 不该带测速元信息: %+v", got)
	}
}

func TestSync511SampleMetaArchiveAndStaleCleanup(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	// 旧格式样本:当前节点 / 自动组 / 普通 selector 都没有 url/expected;另外有一条已消失节点的历史
	if _, err := s.Add(ctx, []Input{
		{Name: "HK", Time: ts(1), Delay: 11},
		{Name: "自动选择", Time: ts(1), Delay: 12, Node: "HK"},
		{Name: "手动选择", Time: ts(1), Delay: 13, Node: "HK"},
		{Name: "旧节点", Time: ts(1), Delay: 14},
	}); err != nil {
		t.Fatal(err)
	}
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "HK", Type: "Trojan", History: []singbox.KernelPoint{{Time: ts(2), Delay: 70}}},
			{Name: "自动选择", Type: "URLTest", Now: "HK", History: []singbox.KernelPoint{{Time: ts(2), Delay: 71}}},
			{Name: "手动选择", Type: "Selector", Now: "HK", History: []singbox.KernelPoint{{Time: ts(2), Delay: 72}}},
			{Name: "直连", Type: "Direct", History: []singbox.KernelPoint{{Time: ts(2), Delay: 30}}},
			{Name: "GLOBAL", Type: "Selector", Now: "手动选择"},
		}, nil
	}
	s.NodeTest = func(string) (string, string) { return "http://www.gstatic.com/generate_204", "204" }
	s.GroupTest = func(name string) (string, string) {
		if name == "自动选择" {
			return "http://www.gstatic.com/generate_204", "204"
		}
		return "", ""
	}
	h, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 {
		t.Fatalf("只应保留当前 3 个名字: %v", h)
	}
	for _, gone := range []string{"旧节点", "直连", "GLOBAL"} {
		if _, ok := h[gone]; ok {
			t.Fatalf("%s 不该出现在 API 历史里", gone)
		}
	}
	hk := h["HK"]
	if len(hk) != 2 || hk[0].URL != "http://www.gstatic.com/generate_204" || hk[0].Expected == nil || *hk[0].Expected != "204" {
		t.Fatalf("HK 旧样本没补上 511 字段或新样本不对: %+v", hk)
	}
	if hk[1].URL != "http://www.gstatic.com/generate_204" || hk[1].Expected == nil || *hk[1].Expected != "204" || hk[1].Delay != 70 {
		t.Fatalf("HK 内核样本字段不对: %+v", hk[1])
	}
	auto := h["自动选择"]
	if len(auto) != 2 || auto[0].URL != "http://www.gstatic.com/generate_204" || auto[0].Expected == nil || *auto[0].Expected != "204" {
		t.Fatalf("自动组样本应带 url/expected: %+v", auto)
	}
	manual := h["手动选择"]
	if len(manual) != 2 || manual[0].URL != "" || manual[0].Expected != nil || manual[1].URL != "" || manual[1].Expected != nil {
		t.Fatalf("普通 selector 样本不该带 url/expected: %+v", manual)
	}
	if err := s.flushNow(); err != nil {
		t.Fatal(err)
	}
	f := &file{}
	if _, err := s.Store.Load("latency-history", f); err != nil {
		t.Fatal(err)
	}
	if len(f.Archive["旧节点"]) != 1 || f.Archive["旧节点"][0].Delay != 14 {
		t.Fatalf("消失的节点应归档: %+v", f.Archive)
	}
	// 同名节点回来时从归档取回
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "HK", Type: "Trojan"},
			{Name: "自动选择", Type: "URLTest", Now: "HK"},
			{Name: "手动选择", Type: "Selector", Now: "HK"},
			{Name: "旧节点", Type: "Trojan"},
		}, nil
	}
	h, err = s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h["旧节点"]) != 1 || h["旧节点"][0].Delay != 14 || h["旧节点"][0].URL != "http://www.gstatic.com/generate_204" {
		t.Fatalf("归档节点回来后应恢复并补字段: %+v", h["旧节点"])
	}
}

func TestSyncWithoutKernelReturnsExisting(t *testing.T) {
	s, dir := newSvc(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 0}}); err != nil {
		t.Fatal(err)
	}
	if err := s.flushNow(); err != nil { // 526 起 Add 只改内存,显式落盘后再验证
		t.Fatal(err)
	}
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) { return nil, errors.New("连不上") }
	h, err := s.Sync(ctx)
	if err != nil || len(h["HK"]) != 1 {
		t.Fatalf("内核读不到应回现有的、不报错: %v %v", h, err)
	}
	s.Kernel = nil
	if h, err := s.Sync(ctx); err != nil || len(h["HK"]) != 1 {
		t.Fatalf("没接内核同上: %v %v", h, err)
	}
	// 没变化时不写盘:落盘的 updatedAt 不动
	before := store.RawValue(dir, "latency-history")
	if before == "" {
		t.Fatal("应该已经写过一次")
	}
	time.Sleep(20 * time.Millisecond)
	_, _ = s.Sync(ctx)
	if after := store.RawValue(dir, "latency-history"); after != before {
		t.Error("没变化不该写盘")
	}
}

func TestNameCapAndConcurrency(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = s.Add(ctx, []Input{{Name: fmt.Sprintf("n%d", i%4), Time: ts(i), Delay: 0}})
		}(i)
	}
	wg.Wait()
	h, _, _ := s.Get(ctx)
	total := 0
	for _, l := range h {
		total += len(l)
	}
	if len(h) != 4 || total != 20 {
		t.Fatalf("并发上报不该丢(4 个名字共 20 条): %d 个名字 %d 条", len(h), total)
	}
	f := &file{History: History{}}
	for i := 0; i < MaxNames; i++ {
		f.History[fmt.Sprint(i)] = nil
	}
	if merge(f, "new", Sample{Time: ts(1)}) {
		t.Error("名字数到上限后不再收新名字")
	}
	if !merge(f, "5", Sample{Time: ts(1)}) {
		t.Error("已有的名字照常收")
	}
}

func TestRecordAndSeparateFile(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nodes := &Service{Store: st, FlushDelay: time.Hour, FlushMaxWait: 2 * time.Hour}
	sites := &Service{Store: st, File: "site-latency-history", FlushDelay: time.Hour, FlushMaxWait: 2 * time.Hour}
	t.Cleanup(func() { _ = nodes.Close(); _ = sites.Close() })
	ctx := context.Background()
	at := "2026-10-28T08:00:00Z"
	h, err := sites.Record(ctx, []Item{{Name: "baidu", Sample: Sample{Time: at, Delay: 30, Node: "直连"}}})
	if err != nil || len(h["baidu"]) != 1 || h["baidu"][0].Node != "直连" {
		t.Fatalf("%v %v", h, err)
	}
	// 同一时刻再记:不变,仍返回现有的历史
	h, err = sites.Record(ctx, []Item{{Name: "baidu", Sample: Sample{Time: at, Delay: 99}}})
	if err != nil || len(h["baidu"]) != 1 || h["baidu"][0].Delay != 30 {
		t.Fatalf("%v %v", h, err)
	}
	// 两份历史互不混
	if nh, _, _ := nodes.Get(ctx); len(nh) != 0 {
		t.Fatalf("节点历史不该看到站点的记录:%v", nh)
	}
	if sh, _, _ := sites.Get(ctx); len(sh["baidu"]) != 1 {
		t.Fatal(sh)
	}
	// 落盘后两份历史分别在各自文件里;节点写入不会连带改写站点文件。
	if err := sites.Close(); err != nil {
		t.Fatal(err)
	}
	sf := &file{}
	if ok, err := st.Load("site-latency-history", sf); err != nil || !ok || len(sf.History["baidu"]) != 1 {
		t.Fatalf("站点历史应落在 site-latency-history: ok=%v f=%+v err=%v", ok, sf, err)
	}
	if nf := (&file{}); func() bool { ok, _ := st.Load("latency-history", nf); return ok }() {
		t.Fatalf("节点历史文件不该被站点写入: %+v", nf)
	}
	if _, err := nodes.Add(ctx, []Input{{Name: "HK", Time: at, Delay: 50}}); err != nil {
		t.Fatal(err)
	}
	if err := nodes.flushNow(); err != nil {
		t.Fatal(err)
	}
	nf := &file{}
	if ok, err := st.Load("latency-history", nf); err != nil || !ok || len(nf.History["HK"]) != 1 || len(nf.History["baidu"]) != 0 {
		t.Fatalf("节点历史应只含节点记录: ok=%v f=%+v err=%v", ok, nf, err)
	}
	sf2 := &file{}
	if ok, err := st.Load("site-latency-history", sf2); err != nil || !ok || len(sf2.History["baidu"]) != 1 || len(sf2.History["HK"]) != 0 {
		t.Fatalf("站点历史文件不该被节点写入: ok=%v f=%+v err=%v", ok, sf2, err)
	}
}

func TestSampleMetaAndGroupEnrichment(t *testing.T) {
	s, _ := newSvc(t)
	s.Kernel = func(context.Context) ([]singbox.KernelProxy, error) {
		return []singbox.KernelProxy{
			{Name: "auto", Type: "URLTest", Now: "node-a", History: []singbox.KernelPoint{{Time: ts(1), Delay: 80}}},
			{Name: "node-a", Type: "Shadowsocks", History: []singbox.KernelPoint{{Time: ts(2), Delay: 70}}},
		}, nil
	}
	s.GroupTest = func(name string) (string, string) {
		if name == "auto" {
			return "http://www.gstatic.com/generate_204", "204"
		}
		return "", ""
	}
	h, err := s.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	g := h["auto"][0]
	if g.Node != "node-a" || g.URL != "http://www.gstatic.com/generate_204" || g.Expected == nil || *g.Expected != "204" {
		t.Fatalf("组样本应带 node/url/expected: %+v", g)
	}
	_, err = s.Add(context.Background(), []Input{{Name: "node-a", Time: ts(3), Delay: 0, Reason: "timeout", URL: "http://www.gstatic.com/generate_204", Expected: "204"}})
	if err != nil {
		t.Fatal(err)
	}
	h, _, _ = s.Get(context.Background())
	n := h["node-a"][len(h["node-a"])-1]
	if n.Reason != "timeout" || n.URL != "http://www.gstatic.com/generate_204" || n.Expected == nil || *n.Expected != "204" {
		t.Fatalf("失败样本应保留 reason/url/expected: %+v", n)
	}
}

func TestUpdatedAtStrictlyMonotonic(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	fixed := time.UnixMilli(1_700_000_000_500)
	s.Now = func() time.Time { return fixed } // 同一毫秒内连续写
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 5}}); err != nil {
		t.Fatal(err)
	}
	_, up1, _ := s.Get(ctx)
	if up1 == 0 {
		t.Fatal("应有 updatedAt")
	}
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(2), Delay: 6}}); err != nil {
		t.Fatal(err)
	}
	_, up2, _ := s.Get(ctx)
	if up2 <= up1 {
		t.Fatalf("同一毫秒的第二次写入 updatedAt 必须严格更大: %d → %d", up1, up2)
	}
	// 系统时钟回拨:仍然只能往前走
	s.Now = func() time.Time { return fixed.Add(-time.Hour) }
	if _, err := s.Record(ctx, []Item{{Name: "HK", Sample: Sample{Time: ts(3), Delay: 7}}}); err != nil {
		t.Fatal(err)
	}
	_, up3, _ := s.Get(ctx)
	if up3 <= up2 {
		t.Fatalf("时钟回拨后 updatedAt 不能倒退: %d → %d", up2, up3)
	}
	// 没变化:updatedAt 不动
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(3), Delay: 7}}); err != nil {
		t.Fatal(err)
	}
	if _, up4, _ := s.Get(ctx); up4 != up3 {
		t.Fatalf("没变化不该动 updatedAt: %d → %d", up3, up4)
	}
}

func TestRecordWithInfoChangedAndPrev(t *testing.T) {
	s, _ := newSvc(t)
	ctx := context.Background()
	res, err := s.RecordWithInfo(ctx, []Item{
		{Name: "A", Sample: Sample{Time: ts(1), Delay: 10}},
		{Name: "B", Sample: Sample{Time: ts(1), Delay: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.History) != 2 || len(res.Changed) != 2 || res.PreviousUpdatedAt != 0 || res.UpdatedAt <= 0 {
		t.Fatalf("首次记录: %+v", res)
	}
	prev := res.UpdatedAt
	// 只改 A:Changed 只含 A,PreviousUpdatedAt 是上一次的 updatedAt
	res2, err := s.RecordWithInfo(ctx, []Item{
		{Name: "A", Sample: Sample{Time: ts(2), Delay: 11}},
		{Name: "A", Sample: Sample{Time: ts(2), Delay: 11}}, // 重复
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Changed) != 1 || len(res2.Changed["A"]) != 2 {
		t.Fatalf("Changed 只应含 A 且是完整列表: %+v", res2.Changed)
	}
	if _, has := res2.Changed["B"]; has {
		t.Fatalf("B 没变不该出现在 Changed: %+v", res2.Changed)
	}
	if res2.PreviousUpdatedAt != prev || res2.UpdatedAt <= prev {
		t.Fatalf("前后水位不对: %+v", res2)
	}
	// 完全重复:没变化,Changed 空、前后相等
	res3, err := s.RecordWithInfo(ctx, []Item{{Name: "A", Sample: Sample{Time: ts(2), Delay: 11}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res3.Changed) != 0 || res3.UpdatedAt != res2.UpdatedAt || res3.PreviousUpdatedAt != res2.UpdatedAt {
		t.Fatalf("没变化时 Changed 应为空、前后水位相等且不动: %+v", res3)
	}
}

// v0.1.521:延迟历史改为异步防抖合并落盘。记录立刻改内存并推进 updatedAt,但 DB 在静默窗口后
// 才写一次;窗口内多条变更一起落盘。
func TestDebouncedFlushCoalescesAndWaitsForQuietWindow(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = 500 * time.Millisecond
	s.FlushMaxWait = 5 * time.Second
	ctx := context.Background()
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 10}}); err != nil {
		t.Fatal(err)
	}
	h, up1, err := s.Get(ctx)
	if err != nil || len(h["HK"]) != 1 || up1 == 0 {
		t.Fatalf("内存应立即可见: %v %d %v", h, up1, err)
	}
	if raw := store.RawValue(dir, "latency-history"); raw != "" {
		t.Fatalf("写完不应立刻落盘: %s", raw)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(2), Delay: 20}}); err != nil {
		t.Fatal(err)
	}
	if raw := store.RawValue(dir, "latency-history"); raw != "" {
		t.Fatalf("防抖窗口内第二次写也不应立刻落盘: %s", raw)
	}
	_, up2, _ := s.Get(ctx)
	if up2 <= up1 {
		t.Fatalf("updatedAt 应随内存变更立即增长: %d -> %d", up1, up2)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw := store.RawValue(dir, "latency-history")
		if strings.Contains(raw, ts(1)) && strings.Contains(raw, ts(2)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到合并落盘: %q", raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 落盘后 API 水位不回退。
	if _, up3, _ := s.Get(ctx); up3 != up2 {
		t.Fatalf("落盘不应改 updatedAt: %d -> %d", up2, up3)
	}
}

// 连续变更不断重置 12s 尾部防抖时,最长等待 30s 到点必须先落一次盘(这里用短窗口验证同一逻辑)。
func TestDebouncedFlushForcesWriteAtMaxWait(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = 5 * time.Second
	s.FlushMaxWait = 250 * time.Millisecond
	ctx := context.Background()
	start := time.Now()
	var firstPersist time.Duration
	for i := 1; i <= 10; i++ {
		if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(i), Delay: i}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(60 * time.Millisecond)
		if firstPersist == 0 {
			if raw := store.RawValue(dir, "latency-history"); raw != "" {
				firstPersist = time.Since(start)
				if !strings.Contains(raw, ts(1)) {
					t.Fatalf("第一次落盘应含首批样本: %s", raw)
				}
			}
		}
	}
	if firstPersist == 0 {
		t.Fatal("连续变更时最长等待到点应已落盘一次")
	}
	if firstPersist >= 2*time.Second {
		t.Fatalf("首次落盘耗时 %v,不像最长等待 250ms 触发(尾部防抖是 5s)", firstPersist)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw := store.RawValue(dir, "latency-history")
	for i := 1; i <= 10; i++ {
		if !strings.Contains(raw, ts(i)) {
			t.Fatalf("Close 后最终快照缺第 %d 条: %s", i, raw)
		}
	}
}

func TestCloseFlushesPendingAndRestartReadsIt(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = time.Hour
	s.FlushMaxWait = 2 * time.Hour
	ctx := context.Background()
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 7}}); err != nil {
		t.Fatal(err)
	}
	if raw := store.RawValue(dir, "latency-history"); raw != "" {
		t.Fatalf("未到窗口不应已落盘: %s", raw)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if raw := store.RawValue(dir, "latency-history"); !strings.Contains(raw, ts(1)) {
		t.Fatalf("Close 应补写脏数据: %q", raw)
	}
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	s2 := &Service{Store: st2, FlushDelay: time.Hour, FlushMaxWait: 2 * time.Hour}
	t.Cleanup(func() { _ = s2.Close() })
	h, up, err := s2.Get(ctx)
	if err != nil || len(h["HK"]) != 1 || h["HK"][0].Delay != 7 || up == 0 {
		t.Fatalf("重启后应读到落盘样本: %v %d %v", h, up, err)
	}
}

func TestFlushFailureKeepsDirtyAndRetries(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = 30 * time.Millisecond
	s.FlushMaxWait = 200 * time.Millisecond
	ctx := context.Background()
	var writes atomic.Int32
	s.writeFile = func(name string, v any) error {
		if writes.Add(1) == 1 {
			return errors.New("模拟写失败")
		}
		return s.Store.Save(name, v)
	}
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 8}}); err != nil {
		t.Fatal(err)
	}
	// 第一次定时落盘失败后必须保留 dirty 并按重排的定时器自动重试,不需要外部再次触发。
	deadline := time.Now().Add(2 * time.Second)
	for {
		raw := store.RawValue(dir, "latency-history")
		if writes.Load() >= 2 && strings.Contains(raw, ts(1)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("写失败后未自动重试落盘: writes=%d raw=%q", writes.Load(), raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if writes.Load() != 2 {
		t.Fatalf("应失败一次后重试一次,实际写次数 %d", writes.Load())
	}
	if h, up, _ := s.Get(ctx); len(h["HK"]) != 1 || up == 0 {
		t.Fatalf("写失败不能回滚内存状态: %v %d", h, up)
	}
}

func TestResetDropsPendingAndCache(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = 80 * time.Millisecond
	s.FlushMaxWait = 500 * time.Millisecond
	ctx := context.Background()
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(1), Delay: 9}}); err != nil {
		t.Fatal(err)
	}
	if err := s.flushNow(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.Clear(); err != nil {
		t.Fatal(err)
	}
	// 清库后又来一条还没到防抖窗口的样本,随后恢复出厂调用 Reset:不能把旧缓存写回去。
	if _, err := s.Add(ctx, []Input{{Name: "HK", Time: ts(2), Delay: 10}}); err != nil {
		t.Fatal(err)
	}
	s.Reset()
	time.Sleep(150 * time.Millisecond)
	if raw := store.RawValue(dir, "latency-history"); raw != "" {
		t.Fatalf("Reset 后旧缓存不应写回: %q", raw)
	}
	h, up, err := s.Get(ctx)
	if err != nil || len(h) != 0 || up != 0 {
		t.Fatalf("Reset 后应回空状态: %v %d %v", h, up, err)
	}
}

func TestDebouncedFlushConcurrentRecords(t *testing.T) {
	s, dir := newSvc(t)
	s.FlushDelay = 10 * time.Millisecond
	s.FlushMaxWait = 60 * time.Millisecond
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = s.Add(ctx, []Input{{Name: fmt.Sprintf("n%d", i%4), Time: ts(i), Delay: i}})
			_, _, _ = s.Get(ctx)
		}(i)
	}
	wg.Wait()
	time.Sleep(120 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw := store.RawValue(dir, "latency-history")
	for i := 0; i < 20; i++ {
		if !strings.Contains(raw, ts(i)) {
			t.Fatalf("并发异步落盘丢了第 %d 条: %s", i, raw)
		}
	}
}
