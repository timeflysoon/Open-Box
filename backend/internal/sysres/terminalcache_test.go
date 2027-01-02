package sysres

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTerminalSourceCacheTTLAndClone(t *testing.T) {
	now := time.Unix(100, 0)
	calls := 0
	c := NewTerminalSourceCache(time.Second, func(context.Context) ([]TerminalSource, error) {
		calls++
		return []TerminalSource{{IP: "192.168.1.9", MAC: "aa:bb:cc:dd:ee:ff", Inbound: "tun-in"}}, nil
	})
	c.now = func() time.Time { return now }

	got, err := c.Get(context.Background())
	if err != nil || len(got) != 1 || got[0].IP != "192.168.1.9" {
		t.Fatalf("first get: %+v err=%v", got, err)
	}
	got[0].IP = "changed" // 调用方改返回值不应污染缓存
	again, err := c.Get(context.Background())
	if err != nil || len(again) != 1 || again[0].IP != "192.168.1.9" || calls != 1 {
		t.Fatalf("within ttl should reuse cache: calls=%d got=%+v err=%v", calls, again, err)
	}
	now = now.Add(999 * time.Millisecond)
	if _, err := c.Get(context.Background()); err != nil || calls != 1 {
		t.Fatalf("999ms should still hit cache: calls=%d err=%v", calls, err)
	}
	now = now.Add(time.Millisecond)
	if _, err := c.Get(context.Background()); err != nil || calls != 2 {
		t.Fatalf("ttl expired should fetch again: calls=%d err=%v", calls, err)
	}
}

func TestTerminalSourceCacheCoalescesConcurrent(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	var calls atomic.Int32
	c := NewTerminalSourceCache(time.Second, func(context.Context) ([]TerminalSource, error) {
		calls.Add(1)
		entered <- struct{}{}
		<-gate
		return []TerminalSource{{IP: "192.168.1.10"}}, nil
	})

	const workers = 8
	results := make([][]TerminalSource, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = c.Get(context.Background())
		}(i)
	}
	close(start)
	<-entered
	close(gate)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("concurrent callers should share one fetch, calls=%d", calls.Load())
	}
	for i := range results {
		if errs[i] != nil || len(results[i]) != 1 || results[i][0].IP != "192.168.1.10" {
			t.Fatalf("worker %d: got=%+v err=%v", i, results[i], errs[i])
		}
	}
	// 并发那一批返回后仍在 TTL 内，后续请求不再触发新 fetch。
	if _, err := c.Get(context.Background()); err != nil || calls.Load() != 1 {
		t.Fatalf("post-burst get should hit cache: calls=%d err=%v", calls.Load(), err)
	}
}

func TestTerminalSourceCacheDoesNotCacheError(t *testing.T) {
	var calls atomic.Int32
	sentinel := errors.New("kernel unavailable")
	c := NewTerminalSourceCache(time.Second, func(context.Context) ([]TerminalSource, error) {
		if calls.Add(1) == 1 {
			return nil, sentinel
		}
		return []TerminalSource{{IP: "192.168.1.11"}}, nil
	})
	if _, err := c.Get(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("first error = %v", err)
	}
	got, err := c.Get(context.Background())
	if err != nil || len(got) != 1 || got[0].IP != "192.168.1.11" || calls.Load() != 2 {
		t.Fatalf("error must not be cached: calls=%d got=%+v err=%v", calls.Load(), got, err)
	}
}

func TestTerminalSourceCacheWaiterHonorsContext(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	var calls atomic.Int32
	c := NewTerminalSourceCache(time.Second, func(context.Context) ([]TerminalSource, error) {
		calls.Add(1)
		entered <- struct{}{}
		<-release
		return []TerminalSource{{IP: "192.168.1.12"}}, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := c.Get(context.Background())
		done <- err
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Get(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting caller should honor its ctx, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("owner fetch failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want 1", calls.Load())
	}
}
