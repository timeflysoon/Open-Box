package nodequality

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// 相同订阅输入下，不同查询参数（搜索/分页/展开）应复用同一份订阅评分结果与曲线。
func TestCurveCacheReusesAcrossQueryParams(t *testing.T) {
	s, _ := newSvc(t, oneSub("a", "b"))
	feed(s, "a", 4, func(i int) int { return 80 + i*5 })
	feed(s, "b", 4, func(i int) int { return 0 })

	r1 := query(t, s, Query{})
	if s.curveMisses != 1 || s.curveHits != 0 {
		t.Fatalf("首次应 miss: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	r2 := query(t, s, Query{Search: "机场", AllNodes: true, Details: "s1"})
	if s.curveMisses != 1 || s.curveHits != 1 {
		t.Fatalf("同输入不同查询参数应命中缓存: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	if len(r1.Subscriptions) != 1 || len(r2.Subscriptions) != 1 {
		t.Fatalf("订阅数不对: %d %d", len(r1.Subscriptions), len(r2.Subscriptions))
	}
	a, b := r1.Subscriptions[0], r2.Subscriptions[0]
	if a.Score == nil || b.Score == nil || *a.Score != *b.Score || a.ScoreAt != b.ScoreAt {
		t.Fatalf("复用结果不一致: %+v vs %+v", a, b)
	}
	if len(a.ScoreHistory) != len(b.ScoreHistory) || len(b.ScoreHistory) == 0 {
		t.Fatalf("评分历史不一致: %d vs %d", len(a.ScoreHistory), len(b.ScoreHistory))
	}
	if got := s.CachedCurveCount(); got != 1 {
		t.Fatalf("应只有 1 条订阅评分缓存: %d", got)
	}
}

// 新探测 / 带宽样本 / 权重条件 / 显式清空都必须让缓存失效。
func TestCurveCacheInvalidatedByInputs(t *testing.T) {
	s, _ := newSvc(t, oneSub("a"))
	feed(s, "a", 4, func(i int) int { return 100 })
	bwNow := map[string][]BWSample{}
	s.Bandwidth = func(tag string) []BWSample { return bwNow[tag] }
	query(t, s, Query{})
	if s.curveMisses != 1 {
		t.Fatalf("首次 miss=%d", s.curveMisses)
	}

	// 新探测：只改该节点 probeRev
	s.ObserveLatency("a", t0.Add(-30*time.Second), 90)
	query(t, s, Query{})
	if s.curveMisses != 2 || s.curveHits != 0 {
		t.Fatalf("新探测后应 miss: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}

	// 带宽样本变化
	bwNow["a"] = []BWSample{{At: t0.Add(-time.Minute).UnixMilli(), Mbps: 50}}
	query(t, s, Query{})
	if s.curveMisses != 3 {
		t.Fatalf("带宽样本变化应 miss: misses=%d", s.curveMisses)
	}

	// 权重条件变化
	s.Weights = func(context.Context) (scoreweights.Weights, bool) {
		return scoreweights.Weights{Latency: 55, Download: 25, Jitter: 20}, true
	}
	query(t, s, Query{})
	if s.curveMisses != 4 {
		t.Fatalf("条件变化应 miss: misses=%d", s.curveMisses)
	}
	query(t, s, Query{})
	if s.curveHits != 1 {
		t.Fatalf("条件不变应 hit: hits=%d", s.curveHits)
	}

	// Store 的 nodes/subscriptions/profile 通知走 ClearCurveCache
	s.ClearCurveCache()
	if got := s.CachedCurveCount(); got != 0 {
		t.Fatalf("ClearCurveCache 后应为空: %d", got)
	}
	query(t, s, Query{})
	if s.curveMisses != 5 {
		t.Fatalf("清空后应 miss: misses=%d", s.curveMisses)
	}
}

// 流量写入（Tick）不改变探测修订/带宽指纹：曲线缓存命中，但响应里的流量/活跃时长要刷新。
func TestCurveCacheTrafficTickHitsAndRefreshesTraffic(t *testing.T) {
	s, c := newSvc(t, oneSub("a"))
	feed(s, "a", 3, func(i int) int { return 100 })
	snaps := []singbox.KernelSnapshot{
		{Conns: []singbox.KernelConn{{ID: "1", Source: "192.168.1.5", Chains: []string{"a", "g"}, Upload: 0, Download: 0}}},
		{Conns: []singbox.KernelConn{{ID: "1", Source: "192.168.1.5", Chains: []string{"a", "g"}, Upload: 100, Download: 200}}},
		{Conns: []singbox.KernelConn{{ID: "1", Source: "192.168.1.5", Chains: []string{"a", "g"}, Upload: 160, Download: 260}}},
	}
	i := 0
	s.Conns = func(context.Context) (singbox.KernelSnapshot, error) { sn := snaps[i]; i++; return sn, nil }
	ctx := context.Background()
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	c.t = t0.Add(10 * time.Second)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	r1 := query(t, s, Query{Details: "s1"})
	if r1.Subscriptions[0].Up != 100 || r1.Subscriptions[0].Down != 200 {
		t.Fatalf("首次流量不对: %+v", r1.Subscriptions[0])
	}
	if s.curveMisses != 1 || s.curveHits != 0 {
		t.Fatalf("首次应 miss: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}

	c.t = t0.Add(20 * time.Second)
	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	r2 := query(t, s, Query{Details: "s1"})
	if s.curveMisses != 1 || s.curveHits != 1 {
		t.Fatalf("流量 Tick 不应使曲线缓存失效: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	if r2.Subscriptions[0].Up != 160 || r2.Subscriptions[0].Down != 260 {
		t.Fatalf("流量字段未刷新: up=%d down=%d", r2.Subscriptions[0].Up, r2.Subscriptions[0].Down)
	}
	if len(r2.Subscriptions[0].ScoreHistory) != len(r1.Subscriptions[0].ScoreHistory) {
		t.Fatalf("流量更新不应改变评分历史点数: %d -> %d", len(r1.Subscriptions[0].ScoreHistory), len(r2.Subscriptions[0].ScoreHistory))
	}
}

// 缓存容量 64，超出淘汰最久未使用条目。
func TestCurveCacheLRU64(t *testing.T) {
	s, _ := newSvc(t, oneSub("a"))
	feed(s, "a", 2, func(i int) int { return 100 })
	setW := func(i int) {
		s.Weights = func(context.Context) (scoreweights.Weights, bool) {
			return scoreweights.Weights{Latency: float64(i + 1), Download: 30, Jitter: 30}, true
		}
	}
	for i := 0; i < 65; i++ {
		setW(i)
		query(t, s, Query{})
	}
	if got := s.CachedCurveCount(); got != maxCurveCache {
		t.Fatalf("容量应保持 %d: %d", maxCurveCache, got)
	}
	if s.curveMisses != 65 {
		t.Fatalf("65 个不同条件都应 miss: %d", s.curveMisses)
	}
	// 第 1 个 key 已淘汰：再问要 miss
	setW(0)
	query(t, s, Query{})
	if s.curveMisses != 66 || s.curveHits != 0 {
		t.Fatalf("最旧条目应已淘汰: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	// 最后一个 key 仍在：命中
	setW(64)
	query(t, s, Query{})
	if s.curveHits != 1 || s.curveMisses != 66 {
		t.Fatalf("最新条目应命中: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
}

// 时间推进使节点从 healthy 变成 stale（无新探测）时不能复用旧状态，应重算。
func TestCurveCacheTimeStateValidated(t *testing.T) {
	s, c := newSvc(t, oneSub("a"))
	feed(s, "a", 3, func(i int) int { return 100 })
	r1 := query(t, s, Query{Details: "s1"})
	if r1.Subscriptions[0].Nodes[0].State != "healthy" {
		t.Fatalf("初始应 healthy: %s", r1.Subscriptions[0].Nodes[0].State)
	}
	if s.curveMisses != 1 {
		t.Fatalf("miss=%d", s.curveMisses)
	}
	c.t = t0.Add(10 * time.Minute) // 最后探测在 t0-1m，超过 10 分钟新鲜时限
	r2 := query(t, s, Query{Details: "s1"})
	if s.curveMisses != 2 {
		t.Fatalf("状态变化应重算: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	if r2.Subscriptions[0].Nodes[0].State != "stale" {
		t.Fatalf("推进后应 stale: %s", r2.Subscriptions[0].Nodes[0].State)
	}
}

// 并发同 key 查询只真正计算一次，其余命中缓存。
func TestCurveCacheConcurrentSingleCompute(t *testing.T) {
	s, _ := newSvc(t, oneSub("a", "b"))
	feed(s, "a", 5, func(i int) int { return 100 })
	feed(s, "b", 5, func(i int) int { return 80 })
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Query(ctx, Query{AllSubscriptions: true}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if s.curveMisses != 1 || s.curveHits != 7 {
		t.Fatalf("并发应只算一次: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	if got := s.CachedCurveCount(); got != 1 {
		t.Fatalf("应只有 1 条缓存: %d", got)
	}
}

// 后台 Snapshot：有新探测时追加历史点；输入不变时复用且不重复写点。
func TestCurveCacheSnapshotRecordsHistory(t *testing.T) {
	s, _ := newSvc(t, oneSub("a"))
	feed(s, "a", 3, func(i int) int { return 100 })
	ctx := context.Background()
	if err := s.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	h1 := query(t, s, Query{}).Subscriptions[0].ScoreHistory
	if len(h1) != 1 {
		t.Fatalf("首次快照应记 1 点: %d", len(h1))
	}
	if err := s.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if s.curveMisses != 1 || s.curveHits < 1 {
		t.Fatalf("无新数据快照应命中缓存: hits=%d misses=%d", s.curveHits, s.curveMisses)
	}
	s.ObserveLatency("a", t0.Add(-30*time.Second), 90)
	if err := s.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	h2 := query(t, s, Query{}).Subscriptions[0].ScoreHistory
	if len(h2) != 2 {
		t.Fatalf("新探测后快照应追加 1 点: %d", len(h2))
	}
	if s.curveMisses != 2 {
		t.Fatalf("新探测应重算: misses=%d", s.curveMisses)
	}
}

// 缓存命中结果必须与清空缓存后现算的结果逐字节一致（含节点详情图表与评分历史）。
func TestCurveCacheMatchesFreshCompute(t *testing.T) {
	s, c := newSvc(t, oneSub("a", "b"))
	feed(s, "a", 6, func(i int) int { return 80 + i*7 })
	feed(s, "b", 6, func(i int) int { return 0 })
	bw := map[string][]BWSample{
		"a": {{At: t0.Add(-2 * time.Minute).UnixMilli(), Mbps: 42.5}},
		"b": {{At: t0.Add(-90 * time.Second).UnixMilli(), Mbps: 0, Failed: true}},
	}
	s.Bandwidth = func(tag string) []BWSample { return bw[tag] }
	snaps := []singbox.KernelSnapshot{
		{Conns: []singbox.KernelConn{{ID: "1", Source: "192.168.1.5", Chains: []string{"a", "g"}, Upload: 0, Download: 0}}},
		{Conns: []singbox.KernelConn{{ID: "1", Source: "192.168.1.5", Chains: []string{"a", "g"}, Upload: 100, Download: 300}}},
	}
	i := 0
	s.Conns = func(context.Context) (singbox.KernelSnapshot, error) { sn := snaps[i]; i++; return sn, nil }
	ctx := context.Background()
	_ = s.Tick(ctx)
	c.t = t0.Add(10 * time.Second)
	_ = s.Tick(ctx)

	q := Query{Details: "s1", AllNodes: true, Node: "a"}
	rHit := query(t, s, q)
	if s.curveMisses != 1 {
		t.Fatalf("miss=%d", s.curveMisses)
	}
	rCached := query(t, s, q)
	if s.curveHits != 1 {
		t.Fatalf("hit=%d", s.curveHits)
	}
	s.ClearCurveCache()
	rFresh := query(t, s, q)
	if s.curveMisses != 2 {
		t.Fatalf("清空后应重算: misses=%d", s.curveMisses)
	}
	jb := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if jb(rHit) != jb(rCached) || jb(rCached) != jb(rFresh) {
		t.Fatalf("缓存结果与现算不一致:\nhit=%s\ncached=%s\nfresh=%s", jb(rHit), jb(rCached), jb(rFresh))
	}

	// 再推进到 stale 状态，同样缓存结果应与现算一致
	c.t = t0.Add(10 * time.Minute)
	rStaleCached := query(t, s, q) // 状态校验不通过 -> 重算并更新缓存
	if s.curveMisses != 3 {
		t.Fatalf("状态变化应重算: misses=%d", s.curveMisses)
	}
	rStale := query(t, s, q)
	if s.curveHits != 2 {
		t.Fatalf("stale 命中应计 hit: hits=%d", s.curveHits)
	}
	s.ClearCurveCache()
	rStaleFresh := query(t, s, q)
	if jb(rStale) != jb(rStaleCached) || jb(rStale) != jb(rStaleFresh) {
		t.Fatalf("stale 缓存与现算不一致:\ncached=%s\nfresh=%s", jb(rStaleCached), jb(rStaleFresh))
	}
}

// 基准：命中缓存复用订阅评分结果，对比清空曲线+汇总缓存后的完整现算。
func benchSvc(b *testing.B) (*Service, *clock) {
	b.Helper()
	tags := make([]string, 40)
	for i := range tags {
		tags[i] = "node-" + string(rune('A'+i%26)) + string(rune('a'+i/26))
	}
	s, c := newSvc(b, oneSub(tags...))
	// 每节点 24 小时、每 15 分钟一条探测（共 97 条），模拟一个较大的订阅。
	for _, tag := range tags {
		for i := 0; i < 96; i++ {
			s.ObserveLatency(tag, t0.Add(-time.Duration(96-i)*15*time.Minute), 80+(i%30))
		}
	}
	return s, c
}

func BenchmarkCurveCacheHit(b *testing.B) {
	s, _ := benchSvc(b)
	ctx := context.Background()
	if _, err := s.Query(ctx, Query{AllSubscriptions: true, AllNodes: true}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Query(ctx, Query{AllSubscriptions: true, AllNodes: true}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCurveCacheMiss(b *testing.B) {
	s, _ := benchSvc(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.mu.Lock()
		s.curveCache = nil
		s.curveLRU = nil
		s.sumCache = nil
		s.mu.Unlock()
		if _, err := s.Query(ctx, Query{AllSubscriptions: true, AllNodes: true}); err != nil {
			b.Fatal(err)
		}
	}
}

// 权重条件变化（新 condition）时，应从节点 24h 探测历史回放订阅评分曲线，而不是只有当前 1 个点。
func TestCurveReplayOnNewCondition(t *testing.T) {
	s, _ := newSvc(t, oneSub("a", "b"))
	// 两个节点过去 2 小时每 5 分钟一条探测（落在 24 个 5 分钟桶）
	for i := 0; i < 24; i++ {
		at := t0.Add(-time.Duration(24-i) * 5 * time.Minute)
		s.ObserveLatency("a", at, 100+i)
		s.ObserveLatency("b", at.Add(2*time.Second), 150+i) // 同桶里更晚的时刻应成为该桶点的时间
	}
	r1 := query(t, s, Query{})
	if len(r1.Subscriptions[0].ScoreHistory) == 0 {
		t.Fatal("默认条件应有历史")
	}
	s.Weights = func(context.Context) (scoreweights.Weights, bool) {
		return scoreweights.Weights{Latency: 50, Download: 25, Jitter: 25}, true
	}
	r2 := query(t, s, Query{})
	h := r2.Subscriptions[0].ScoreHistory
	if len(h) < 20 {
		t.Fatalf("新 condition 应回放出历史曲线: %d", len(h))
	}
	for i := 1; i < len(h); i++ {
		if h[i].At <= h[i-1].At {
			t.Fatalf("回放历史应按 at 升序: %+v", h)
		}
	}
	// 回放点时间来自桶内最新探测时刻（b 比 a 晚 2 秒）
	if h[0].At%curveBucketMs == (t0.Add(-24*5*time.Minute).UnixMilli())%curveBucketMs {
		t.Fatalf("桶时间应取桶内最新探测: %d", h[0].At)
	}
	// 同条件再次查询命中缓存，历史不变
	r3 := query(t, s, Query{})
	if len(r3.Subscriptions[0].ScoreHistory) != len(h) {
		t.Fatalf("缓存命中历史应不变: %d -> %d", len(h), len(r3.Subscriptions[0].ScoreHistory))
	}
}
