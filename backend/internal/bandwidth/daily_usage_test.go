package bandwidth

import (
	"context"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func fixedBandwidthProfile(intervalHours int, unit string, maxMB int) ProfileReader {
	return func(context.Context) (map[string]any, error) {
		return map[string]any{"bandwidth": map[string]any{
			"intervalHours": float64(intervalHours), "intervalUnit": unit, "maxDownloadMB": float64(maxMB),
		}}, nil
	}
}

func TestStatusDailyBudgetMatches526(t *testing.T) {
	twoNodes := func(context.Context) ([]NodeRef, error) {
		return []NodeRef{{Name: "n1", SubscriptionID: "s1", Enabled: true}, {Name: "n2", SubscriptionID: "s1", Enabled: true}, {Name: "off", SubscriptionID: "s1"}}, nil
	}
	svc := &Service{Profile: fixedBandwidthProfile(24, UnitDays, 10), Nodes: twoNodes}
	st, err := svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Nodes != 2 || st.DailyBytes != 20_000_000 || st.MaxDailyBytesWithRetries != 60_000_000 {
		t.Fatalf("按天预算不符: %+v", st)
	}
	// 按小时向上取整(5 小时 -> 每天最多 5 次),补测上限不额外乘 3。
	svc.Profile = fixedBandwidthProfile(5, UnitHours, 10)
	st, err = svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.DailyBytes != 100_000_000 || st.MaxDailyBytesWithRetries != 100_000_000 {
		t.Fatalf("按小时预算不符: %+v", st)
	}
}

func TestTodayUsagePersistsAndResetsByLocalDay(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	loc := time.FixedZone("UTC+8", 8*3600)
	clock := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	svc := &Service{
		Store:   st,
		Now:     func() time.Time { return clock },
		Profile: fixedBandwidthProfile(24, UnitDays, 10),
		Nodes: func(context.Context) ([]NodeRef, error) {
			return []NodeRef{{Name: "n1", SubscriptionID: "s1", Enabled: true}}, nil
		},
		Measure: func(context.Context, string, int64) MeasureResult { return MeasureResult{Mbps: 1, Bytes: 1234} },
	}
	if _, err := svc.QueueNode(context.Background(), "n1"); err != nil {
		t.Fatal(err)
	}
	svc.RunOnce(context.Background())
	st1, _ := svc.Status(context.Background())
	if st1.TodayDownloadedBytes != 1234 || st1.TodayAttemptCount != 1 {
		t.Fatalf("今日用量未累计: %+v", st1)
	}
	svc2 := &Service{Store: st, Now: func() time.Time { return clock }, Profile: fixedBandwidthProfile(24, UnitDays, 10), Nodes: svc.Nodes}
	svc2.LoadHistory()
	st2, _ := svc2.Status(context.Background())
	if st2.TodayDownloadedBytes != 1234 || st2.TodayAttemptCount != 1 {
		t.Fatalf("重启后今日用量丢失: %+v", st2)
	}
	clock = clock.Add(24 * time.Hour)
	st3, _ := svc2.Status(context.Background())
	if st3.TodayDownloadedBytes != 0 || st3.TodayAttemptCount != 0 {
		t.Fatalf("跨日应归零: %+v", st3)
	}
}

func TestBandwidthFailureAutoRetry526(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	clock := time.Date(2026, 12, 26, 0, 5, 0, 0, loc)
	calls := 0
	svc := &Service{
		Now:     func() time.Time { return clock },
		Profile: fixedBandwidthProfile(24, UnitDays, 10),
		Nodes: func(context.Context) ([]NodeRef, error) {
			return []NodeRef{{Name: "n1", SubscriptionID: "s1", Enabled: true}}, nil
		},
		Measure: func(context.Context, string, int64) MeasureResult {
			calls++
			return MeasureResult{Failed: true, Error: "timeout", Reason: "timeout", Bytes: 500}
		},
	}
	ctx := context.Background()
	if n, err := svc.EnqueueDue(ctx); err != nil || n != 1 {
		t.Fatalf("首次应入队: %d %v", n, err)
	}
	svc.RunOnce(ctx)
	// 第 1 次失败后 30 分钟内不补测,到点补测。
	clock = clock.Add(29 * time.Minute)
	if n, _ := svc.EnqueueDue(ctx); n != 0 {
		t.Fatalf("不到 30 分钟不应补测: %d", n)
	}
	clock = clock.Add(time.Minute)
	if n, _ := svc.EnqueueDue(ctx); n != 1 {
		t.Fatalf("30 分钟后应补测: %d", n)
	}
	svc.RunOnce(ctx)
	clock = clock.Add(30 * time.Minute)
	if n, _ := svc.EnqueueDue(ctx); n != 1 {
		t.Fatalf("第 2 次失败后应再补测: %d", n)
	}
	svc.RunOnce(ctx)
	clock = clock.Add(30 * time.Minute)
	if n, _ := svc.EnqueueDue(ctx); n != 0 {
		t.Fatalf("单日最多 3 次尝试后不得再补测: %d", n)
	}
	if calls != 3 {
		t.Fatalf("应恰好尝试 3 次,得到 %d", calls)
	}
	st, _ := svc.Status(ctx)
	if st.TodayAttemptCount != 3 || st.TodayDownloadedBytes != 1500 {
		t.Fatalf("今日用量不符: %+v", st)
	}
}
