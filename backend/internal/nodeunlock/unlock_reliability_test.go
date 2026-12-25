package nodeunlock

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/probe"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestLedgerPersistsPreservesOldResultAndMigratesCache(t *testing.T) {
	st := newTestStore(t)
	l := NewLedger(st)
	now := time.Unix(1700000000, 0)
	l.SetNow(func() time.Time { return now })
	items := []Item{
		{ID: "netflix", Status: StatusYes, Detail: DetailFull, Region: "TW"},
		{ID: "chatgpt", Status: StatusBanned, Region: "TW"},
	}
	l.RecordNodeItems("HK-1", "fp1", items, "3/4", "manual", now)
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	// 全部 failed:旧结论保留,不覆盖。
	allFailed := []Item{{ID: "netflix", Status: StatusFailed}, {ID: "chatgpt", Status: StatusFailed}}
	if preserved := l.RecordNodeItems("HK-1", "fp1", allFailed, "3/4", "periodic", now.Add(time.Minute)); !preserved {
		t.Fatalf("all failed should preserve old result")
	}
	// 单个平台 failed:该平台旧结论保留,另一个平台的新结论更新。
	l.RecordNodeItems("HK-1", "fp1", []Item{{ID: "netflix", Status: StatusFailed}, {ID: "chatgpt", Status: StatusYes, Region: "JP"}}, "3/4", "periodic", now.Add(2*time.Minute))
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	// 重启恢复。
	l2 := NewLedger(st)
	got, ok := l2.NodeItems("HK-1")
	if !ok || got["netflix"].Status != StatusYes || got["chatgpt"].Status != StatusYes || got["chatgpt"].Region != "JP" {
		t.Fatalf("restored items wrong: %+v", got)
	}
	if !l2.HasPriorPass("HK-1", "netflix") || !l2.HasPriorPass("HK-1", "chatgpt") {
		t.Fatalf("prior pass mismatch")
	}
	// 指纹 token 对账(改名后新 tag 继承旧 tag 的 token)。
	if toks := l2.EffectiveTokensForFingerprint("fp1"); len(toks) != 3 || toks[0] != "chatgpt" || toks[1] != "netflix:full" || toks[2] != "netflix:originals" {
		t.Fatalf("fingerprint tokens = %v", toks)
	}
	if ok, _ := l2.InspectNodeForPolicy("HK-1", []string{"netflix:full"}, "and"); !ok {
		t.Fatalf("and policy should match")
	}
	if ok, _ := l2.InspectNodeForPolicy("HK-1", []string{"netflix:full", "chatgpt"}, "and"); !ok {
		t.Fatalf("and policy should match both passed platforms")
	}
	if ok, _ := l2.InspectNodeForPolicy("HK-1", []string{"netflix:full", "gemini"}, "and"); ok {
		t.Fatalf("and policy must not match missing platform")
	}
	if ok, _ := l2.InspectNodeForPolicy("HK-1", []string{"chatgpt", "netflix:full"}, "or"); !ok {
		t.Fatalf("or policy should match netflix")
	}
	if ok, _ := l2.InspectNodeForPolicy("missing", []string{"netflix:full"}, "or"); ok {
		t.Fatalf("missing node must not match")
	}

	// 旧缓存键迁移:旧 node-unlock-cache 里的有效结论进入账本。
	st2 := newTestStore(t)
	legacy := map[string]*Result{
		"OLD": {OK: true, At: 123, Streaming: []Item{{ID: "netflix", Status: StatusYes}}},
	}
	raw := map[string]json.RawMessage{}
	for k, v := range legacy {
		b, _ := json.Marshal(v)
		raw[k] = b
	}
	if err := st2.Save("node-unlock-cache", raw); err != nil {
		t.Fatal(err)
	}
	l3 := NewLedger(st2)
	if items, ok := l3.NodeItems("OLD"); !ok || items["netflix"].Status != StatusYes {
		t.Fatalf("legacy cache not migrated: %+v", items)
	}
}

func TestLedgerRateLimitBackoffCorrelatedHoldAndExpiry(t *testing.T) {
	st := newTestStore(t)
	l := NewLedger(st)
	now := time.Now().Truncate(time.Second)
	l.SetNow(func() time.Time { return now })
	rl := []Item{{ID: "netflix", Status: StatusRestricted, Detail: DetailRateLimit}}
	l.RecordNodeItems("n1", "f1", rl, "", "manual", now)
	ps, _ := l.PlatformStateOf("netflix")
	if ps.RateLimitCount != 1 || ps.BackoffPending != true || ps.NextRetryAt == 0 || !ShouldReprobeExpiredRateLimit(&ps, now.Add(time.Hour)) {
		t.Fatalf("first 429 state wrong: %+v", ps)
	}
	if l.IsPlatformBackoff("netflix", now) == false {
		t.Fatalf("platform should be in backoff")
	}
	if l.IsPlatformBackoff("netflix", now.Add(2*time.Hour)) != false || !ShouldReprobeExpiredRateLimit(&ps, now.Add(2*time.Hour)) {
		t.Fatalf("backoff should expire after 5m: %+v", ps)
	}
	// 第二个节点也 429 → 关联 hold 24h。
	l.RecordNodeItems("n2", "f2", rl, "", "manual", now.Add(time.Minute))
	holds := l.CorrelatedHoldPlatforms(now.Add(time.Minute))
	if len(holds) != 1 || holds[0] != "netflix" {
		t.Fatalf("correlated holds = %v", holds)
	}
	if l.BackoffUntil("netflix") <= now.Add(time.Hour).UnixMilli() {
		t.Fatalf("correlated hold must block longer than single backoff")
	}
	// 成功清零限流计数与 hold。
	l.RecordNodeItems("n1", "f1", []Item{{ID: "netflix", Status: StatusYes}}, "", "manual", now.Add(2*time.Minute))
	if holds := l.CorrelatedHoldPlatforms(now.Add(2 * time.Minute)); len(holds) != 0 {
		t.Fatalf("hold should clear on success: %v", holds)
	}
	// 过期清扫。
	l.RecordNodeItems("n1", "f1", rl, "", "manual", now.Add(3*time.Minute))
	l.RecordNodeItems("n2", "f2", rl, "", "manual", now.Add(3*time.Minute))
	if len(l.CorrelatedHoldPlatforms(now.Add(3*time.Minute))) != 1 {
		t.Fatalf("expected hold")
	}
	if n := l.ExpireStaleHolds(now.Add(3*time.Minute + HoldMaxAge() + time.Second)); n == 0 {
		t.Fatalf("expire should remove stale hold")
	}
	if len(l.CorrelatedHoldPlatforms(now.Add(3*time.Minute+HoldMaxAge()+time.Second))) != 0 {
		t.Fatalf("hold not expired")
	}
	// NextRetryAt / missed / hotapply state 持久化。
	l.MarkMissedPeriodic("chatgpt")
	l.MarkBackoffPending("chatgpt", now.Add(time.Hour).UnixMilli())
	l.SetHotApplyState("pending")
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	l2 := NewLedger(st)
	ps2, _ := l2.PlatformStateOf("chatgpt")
	if !ps2.MissedPeriodic || !ps2.BackoffPending || ps2.NextRetryAt == 0 || ps2.HotApplyState != "pending" {
		t.Fatalf("pending state not persisted: %+v", ps2)
	}
}

func fakeUnlockProbes() ProbesJobs {
	return func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		out := make([]probe.Result, len(jobs))
		for i, j := range jobs {
			switch j.URL {
			case disneyDevicesURL:
				out[i] = probe.Result{Status: 201, Body: `{"assertion":"a"}`}
			case disneyTokenURL:
				out[i] = probe.Result{Status: 200, Body: `{"refresh_token":"r"}`}
			case disneyGraphQLURL:
				out[i] = probe.Result{Status: 200, Body: `{"countryCode":"TW","inSupportedLocation":true}`}
			case netflixNonOriginalURL, netflixNonOriginalURL2, netflixOriginalURL:
				out[i] = probe.Result{Status: 301, Location: "https://www.netflix.com/tw-en/title/1"}
			case "https://www.tiktok.com/explore", "https://www.primevideo.com", "https://www.hbomax.com/",
				"https://www.dola.com/chat/", "https://www.4gtv.tv":
				out[i] = probe.Result{Status: 200}
			case "https://api2.4gtv.tv//Vod/GetVodUrl3":
				out[i] = probe.Result{Status: 200}
			case "https://gemini.google.com/?hl=en":
				out[i] = probe.Result{Status: 200}
			case "https://copilot.microsoft.com/c/api/user?api-version=2":
				out[i] = probe.Result{Status: 200, Body: `{"regionCode":"TW"}`}
			default:
				out[i] = probe.Result{Status: 200, Body: "fl=abc\nloc=TW\n"}
			}
		}
		return out, nil
	}
}

func TestQueryPlatformsSubsetBypassesCache(t *testing.T) {
	var calls atomic.Int32
	svc := &Service{ProbesJobs: func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		calls.Add(1)
		return fakeUnlockProbes()(ctx, tag, jobs)
	}}
	full, err := svc.Query(context.Background(), "n1", true)
	if err != nil || len(full.AllItems()) != 12 {
		t.Fatalf("full query failed: %v %d", err, len(full.AllItems()))
	}
	before := calls.Load()
	sub, err := svc.QueryPlatforms(context.Background(), "n1", []string{"netflix", "chatgpt"})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != before+1 {
		t.Fatalf("QueryPlatforms must bypass cache and probe")
	}
	if len(sub.AllItems()) != 2 {
		t.Fatalf("subset items = %+v", sub.AllItems())
	}
	if it, ok := sub.ItemStatus("netflix"); !ok || it.Status != StatusYes {
		t.Fatalf("netflix subset = %+v", it)
	}
}

func TestSchedulerRunDedupeBackoffAndHotApplyRetry(t *testing.T) {
	st := newTestStore(t)
	ledger := NewLedger(st)
	now := time.Unix(1700005000, 0)
	ledger.SetNow(func() time.Time { return now })
	svc := &Service{ProbesJobs: fakeUnlockProbes(), Now: func() time.Time { return now }}
	var probeCalls atomic.Int32
	svc.ProbesJobs = func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error) {
		if len(jobs) > 1 {
			probeCalls.Add(1)
		}
		return fakeUnlockProbes()(ctx, tag, jobs)
	}
	profile := map[string]any{
		"unlockSchedule": map[string]any{"intervalDays": float64(3), "startHour": float64(4)},
		"routing": map[string]any{"policies": []any{
			map[string]any{"id": "p1", "name": "流媒体", "default": "所有-自动", "unlockFilter": []any{"netflix:full", "chatgpt"}, "unlockFilterMode": "and"},
		}},
	}
	catalog := []CatalogEntry{
		{Tag: "A", Fingerprint: "same"},
		{Tag: "B", Fingerprint: "same"},
		{Tag: "C", Fingerprint: "other"},
	}
	var failApply atomic.Bool
	failApply.Store(true)
	var applyCalls atomic.Int32
	sched := NewScheduler(SchedulerOptions{
		Ledger: ledger, Service: svc,
		Catalog: func(context.Context) ([]CatalogEntry, error) { return catalog, nil },
		Profile: func(context.Context) (map[string]any, error) { return profile, nil },
		Groups: func(context.Context) ([]any, error) {
			return []any{
				map[string]any{"id": "builtin-direct", "name": "直连", "type": "selector", "kind": "direct"},
				map[string]any{"id": "all-auto", "name": "所有-自动", "type": "urltest"},
				map[string]any{"id": "builtin-block", "name": "拒绝", "type": "selector", "kind": "block"},
			}, nil
		},
		OnHotApply: func(ctx context.Context, policies []UnlockPolicy) error {
			applyCalls.Add(1)
			if failApply.Load() {
				return errors.New("boom")
			}
			return nil
		},
		Now:            func() time.Time { return now },
		InterNodeDelay: -1,
		ProbeTimeout:   5 * time.Second,
	})
	st0 := sched.Status(context.Background())
	if !st0.Active || st0.Schedule.IntervalDays != 3 || st0.Schedule.StartHour != 4 || st0.NextRunAt == 0 {
		t.Fatalf("active status wrong: %+v", st0)
	}
	if st0.Policies["流媒体"].Status != "blocked_untested" || st0.Policies["流媒体"].MatchedCount != 0 || st0.Policies["流媒体"].EffectiveOutbound != UnlockBlockTag {
		t.Fatalf("baseline policy status should be blocked_untested/0 before probes: %+v", st0.Policies["流媒体"])
	}
	rst, err := sched.RunNow(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	// A/B 同指纹只探一次,加 C 共 2 次。
	if probeCalls.Load() != 2 {
		t.Fatalf("probe calls = %d, want 2 (dedupe by fingerprint)", probeCalls.Load())
	}
	if rst.DedupedNodes != 3 || rst.DedupedChecks != 6 {
		t.Fatalf("dedupe counts = %+v", rst)
	}
	for _, tag := range []string{"A", "B", "C"} {
		if !ledger.HasPriorPass(tag, "netflix:full") || !ledger.HasPriorPass(tag, "chatgpt") {
			t.Fatalf("node %s tokens missing", tag)
		}
	}
	if rst.Policies["流媒体"].MatchedCount != 3 || rst.Policies["流媒体"].Status != "active" {
		t.Fatalf("policy status after run = %+v", rst.Policies["流媒体"])
	}
	if wantTag := unlockfilter.DerivedTag("all-auto", []string{"chatgpt", "netflix:full"}, "and"); rst.Policies["流媒体"].EffectiveOutbound != wantTag {
		t.Fatalf("effective outbound = %q, want %q", rst.Policies["流媒体"].EffectiveOutbound, wantTag)
	}
	if rst.LastError != "boom" || !rst.HotApplyPending || rst.HotApplyState != "failed" {
		t.Fatalf("hot apply failure not surfaced: %+v", rst)
	}
	if ps, _ := ledger.PlatformStateOf("netflix"); ps.HotApplyState != "failed" {
		t.Fatalf("hot apply state = %q", ps.HotApplyState)
	}
	// 退避 pending 唤醒后重试成功清错。
	failApply.Store(false)
	now = now.Add(31 * time.Second)
	sched.tick()
	if got := sched.Status(context.Background()).LastError; got != "" {
		t.Fatalf("hot apply retry should clear error, got %q", got)
	}
	if ps, _ := ledger.PlatformStateOf("netflix"); ps.HotApplyState != "applied" {
		t.Fatalf("hot apply state after retry = %q", ps.HotApplyState)
	}
	// 429 退避:把账本里的 chatgpt 标记为退避,非强制运行应跳过该平台,只探剩下的。
	ledger.ClearBackoff("")
	ledger.MarkBackoffPending("chatgpt", now.Add(10*time.Minute).UnixMilli())
	if err := ledger.Save(); err != nil {
		t.Fatal(err)
	}
	// 直接验证 filterFor429/FilterFor429。
	r := NewUnlockBatchRunner(ledger, func(ctx context.Context, tag string, plats []string) ([]Item, error) {
		res, err := svc.QueryPlatforms(ctx, tag, plats)
		if err != nil {
			return nil, err
		}
		return res.AllItems(), nil
	})
	allowed, skipped := r.FilterFor429(PlatformIDs(), now)
	if len(skipped) != 1 || skipped[0] != "chatgpt" || len(allowed) != 11 {
		t.Fatalf("filterFor429 allowed=%v skipped=%v", allowed, skipped)
	}
	if r.PlatformBackoffUntil("chatgpt") == 0 || r.NextBackoffWakeup() == 0 {
		t.Fatalf("backoff wakeup missing")
	}
	r.ResetBackoff("chatgpt")
	if r.PlatformBackoffUntil("chatgpt") != 0 {
		t.Fatalf("reset backoff failed")
	}
	// 时钟回拨:把最后运行时间放到未来,Status 不能停在永远不跑的下次时间。
	ledger.MarkRunMeta(now.Add(72*time.Hour).UnixMilli(), now.Add(144*time.Hour).UnixMilli(), now.UnixMilli(), "")
	st2 := sched.Status(context.Background())
	if st2.NextRunAt == 0 || st2.NextRunAt > now.Add(4*24*time.Hour).UnixMilli() {
		t.Fatalf("clock rollback nextRunAt stuck: %d (now=%d)", st2.NextRunAt, now.UnixMilli())
	}
	// 批量执行器:全 failed 保留旧结论,跳过 429 平台。
	ledger.ClearBackoff("")
	ledger.MarkBackoffPending("netflix", now.Add(time.Minute).UnixMilli())
	r = NewUnlockBatchRunner(ledger, func(ctx context.Context, tag string, plats []string) ([]Item, error) {
		return nil, errors.New("network down")
	})
	r.Now = func() time.Time { return now }
	r.InterNodeDelay = -1
	res := r.RunBatch(context.Background(), []UnlockBatchTask{{Tag: "A", Fingerprint: "same", Platforms: []string{"netflix", "chatgpt"}}})
	if len(res) != 1 || len(res[0].Skipped) != 1 || res[0].Skipped[0] != "netflix" {
		t.Fatalf("batch 429 filter result = %+v", res)
	}
	if items, _ := ledger.NodeItems("A"); items["netflix"].Status != StatusYes || items["chatgpt"].Status != StatusYes {
		t.Fatalf("all failed batch must preserve old conclusion: %+v", items)
	}
}

func TestSchedulerStatusBaselineJSONShape(t *testing.T) {
	ledger := NewLedger(nil)
	now := time.Unix(1700000000, 0)
	sched := NewScheduler(SchedulerOptions{
		Ledger:  ledger,
		Catalog: func(context.Context) ([]CatalogEntry, error) { return nil, nil },
		Profile: func(context.Context) (map[string]any, error) { return map[string]any{}, nil },
		Now:     func() time.Time { return now },
	})
	st := sched.Status(context.Background())
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"active":false,"running":false,"progress":{"done":0,"total":0},"schedule":{"intervalDays":3,"startHour":4},"lastRunAt":0,"nextRunAt":0,"dedupedNodes":0,"dedupedChecks":0,"correlatedHoldPlatforms":[],"lastError":"","policies":{}}`
	if string(b) != want {
		t.Fatalf("baseline status JSON mismatch:\n got %s\nwant %s", b, want)
	}
	if !strings.Contains(string(b), `"correlatedHoldPlatforms":[]`) {
		t.Fatalf("empty holds must be [] not null")
	}
}

func TestComputePoliciesBlockedNoMatchStatus(t *testing.T) {
	ledger := NewLedger(nil)
	now := time.Unix(1700000000, 0)
	ledger.RecordNodeItems("n1", "f1", []Item{
		{ID: "netflix", Status: StatusFailed},
		{ID: "chatgpt", Status: StatusFailed},
	}, "", "manual", now)
	sched := NewScheduler(SchedulerOptions{Ledger: ledger})
	resolved := []resolvedPolicy{{
		UnlockPolicy:  UnlockPolicy{ID: "p1", Name: "流媒体", Enabled: true, Required: []string{"netflix"}, Mode: "and"},
		Kind:          "active",
		LogicalTarget: "所有-自动",
		GroupID:       "all-auto",
		Candidates:    []string{"n1"},
	}}
	st := sched.ComputePoliciesStatus(resolved)["流媒体"]
	if st.Status != "blocked_no_match" || st.MatchedCount != 0 || st.UntestedCount != 0 || st.EffectiveOutbound != UnlockBlockTag {
		t.Fatalf("blocked policy status = %+v", st)
	}
}
