package nodeunlock

import (
	"context"
	"testing"
	"time"
)

func TestSchedulerInactiveProfileSkipsCatalogRead(t *testing.T) {
	ctx := context.Background()
	catalogCalls := 0
	profile := map[string]any{
		"unlockSchedule": map[string]any{"intervalDays": float64(3), "startHour": float64(4)},
		"routing":        map[string]any{"policies": []any{}},
	}
	now := time.Unix(1790000000, 0)
	sched := NewScheduler(SchedulerOptions{
		Ledger: NewLedger(newTestStore(t)),
		Profile: func(context.Context) (map[string]any, error) {
			return profile, nil
		},
		Catalog: func(context.Context) ([]CatalogEntry, error) {
			catalogCalls++
			return []CatalogEntry{{Tag: "A", Fingerprint: "fp-A"}}, nil
		},
		Now: func() time.Time { return now },
	})
	sched.tick()
	if catalogCalls != 0 {
		t.Fatalf("tick 在没有启用策略时不该读目录, got %d", catalogCalls)
	}
	_ = sched.Status(ctx)
	if catalogCalls != 0 {
		t.Fatalf("Status 在没有启用策略时不该读目录, got %d", catalogCalls)
	}
	profile = egressSchedulerProfile()
	_ = sched.Status(ctx)
	if catalogCalls != 1 {
		t.Fatalf("启用策略后 Status 应读一次目录, got %d", catalogCalls)
	}
}
