package main

import (
	"context"
	"testing"
)

func TestCachedUnlockTokensEvaluatesOnce(t *testing.T) {
	calls := 0
	fn := cachedUnlockTokens(func(context.Context) map[string][]string {
		calls++
		return map[string][]string{"n1": {"chatgpt"}}
	})
	for i := 0; i < 3; i++ {
		got := fn(context.Background())
		if len(got["n1"]) != 1 || got["n1"][0] != "chatgpt" {
			t.Fatalf("snapshot tokens = %v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("deployment snapshot evaluated %d times, want 1", calls)
	}
}
