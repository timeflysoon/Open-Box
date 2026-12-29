package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// memoFake 起一个记录「真正起了几次进程」的假客户端;reply 依次数返回不同内容。
func memoFake(t *testing.T, replies []string, opts ...Option) (*Client, *int32) {
	t.Helper()
	var n int32
	c := New("unused", opts...)
	c.run = func(_ context.Context, stdin []byte) ([]byte, error) {
		i := int(atomic.AddInt32(&n, 1))
		if i > len(replies) {
			i = len(replies)
		}
		return []byte(replies[i-1]), nil
	}
	return c, &n
}

func TestMemoSameArgsOnlySpawnsOnce(t *testing.T) {
	c, n := memoFake(t, []string{`{"protocol":1,"ok":true,"value":"fp1"}`}, WithMemo())
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		var fp string
		if err := c.CallInto(ctx, "routingFingerprint", []any{map[string]any{"final": "DIRECT"}}, &fp); err != nil {
			t.Fatal(err)
		}
		if fp != "fp1" {
			t.Fatalf("fp=%q", fp)
		}
	}
	if got := atomic.LoadInt32(n); got != 1 {
		t.Fatalf("同参数应只起一次进程,实际 %d", got)
	}
	// 参数变了(哪怕只是路由内容变了一个字)要重新算。
	var fp string
	if err := c.CallInto(ctx, "routingFingerprint", []any{map[string]any{"final": "PROXY"}}, &fp); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("参数变了应重新起进程,实际 %d", got)
	}
}

func TestMemoSkipsNonPureMethodsAndOptions(t *testing.T) {
	c, n := memoFake(t, []string{`{"protocol":1,"ok":true,"value":null}`}, WithMemo())
	ctx := context.Background()
	// 不在纯方法表里的方法每次都得起进程。
	for i := 0; i < 2; i++ {
		if _, err := c.Call(ctx, "configDetailed", []any{map[string]any{"a": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("configDetailed 不应缓存,实际 %d", got)
	}
	// 带 CallOption(geoTags)的调用不缓存,也不污染不带选项的缓存。
	if _, err := c.Call(ctx, "normalizeRouting", []any{map[string]any{"a": 1}}, WithGeoTags([]string{"geosite-cn"})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(ctx, "normalizeRouting", []any{map[string]any{"a": 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(ctx, "normalizeRouting", []any{map[string]any{"a": 1}}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(n); got != 4 {
		t.Fatalf("带选项一次 + 不带选项一次(第二次命中缓存)应为 4,实际 %d", got)
	}
}

func TestMemoDoesNotCacheErrors(t *testing.T) {
	c, n := memoFake(t, []string{
		`{"protocol":1,"ok":false,"error":"还没好"}`,
		`{"protocol":1,"ok":true,"value":"ok"}`,
		`{"protocol":1,"ok":true,"value":"ok"}`,
	}, WithMemo())
	ctx := context.Background()
	if _, err := c.Call(ctx, "builtinTags", []any{[]any{}}); err == nil {
		t.Fatal("第一次应失败")
	}
	raw, err := c.Call(ctx, "builtinTags", []any{[]any{}})
	if err != nil || string(raw) != `"ok"` {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
	if _, err := c.Call(ctx, "builtinTags", []any{[]any{}}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("失败不缓存、成功才缓存:应为 2,实际 %d", got)
	}
}

func TestMemoWithoutOptionDoesNotCache(t *testing.T) {
	c, n := memoFake(t, []string{`{"protocol":1,"ok":true,"value":"x"}`})
	for i := 0; i < 2; i++ {
		if _, err := c.Call(context.Background(), "routingFingerprint", []any{map[string]any{"a": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("没开 WithMemo 不应缓存,实际 %d", got)
	}
}

func TestMemoConcurrentSameArgsSingleFlight(t *testing.T) {
	var n int32
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	c := New("unused", WithMemo())
	c.run = func(_ context.Context, stdin []byte) ([]byte, error) {
		atomic.AddInt32(&n, 1)
		started <- struct{}{}
		<-gate
		return []byte(`{"protocol":1,"ok":true,"value":"same"}`), nil
	}
	var wg sync.WaitGroup
	got := make([]string, 4)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var v string
			if err := c.CallInto(context.Background(), "forwardPlan", []any{map[string]any{"routing": true}}, &v); err != nil {
				t.Error(err)
				return
			}
			got[i] = v
		}(i)
	}
	<-started
	// 给其余 goroutine 一点时间走到等结果的分支,再放行。
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	if atomic.LoadInt32(&n) != 1 {
		t.Fatalf("同参数并发调用应只起一个进程,实际 %d", n)
	}
	for i, v := range got {
		if v != "same" {
			t.Fatalf("got[%d]=%q", i, v)
		}
	}
}

func TestMemoDiffersByMethod(t *testing.T) {
	c, n := memoFake(t, []string{
		`{"protocol":1,"ok":true,"value":"a"}`,
		`{"protocol":1,"ok":true,"value":"b"}`,
	}, WithMemo())
	var out string
	if err := c.CallInto(context.Background(), "normalizeRouting", []any{map[string]any{"x": 1}}, &out); err != nil || out != "a" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if err := c.CallInto(context.Background(), "classes", []any{map[string]any{"x": 1}}, &out); err != nil || out != "b" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("不同方法不能共用缓存,实际 %d", got)
	}
}

func TestMemoReturnsRawJSON(t *testing.T) {
	// 返回值是一段裸 JSON,缓存命中后也要能原样解进不同类型。
	c, _ := memoFake(t, []string{`{"protocol":1,"ok":true,"value":{"tag":"v1.1.600","n":2}}`}, WithMemo())
	raw, err := c.Call(context.Background(), "builtinTags", []any{[]any{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m["tag"] != "v1.1.600" {
		t.Fatalf("m=%v err=%v", m, err)
	}
	raw2, err := c.Call(context.Background(), "builtinTags", []any{[]any{}})
	if err != nil || !strings.Contains(string(raw2), `"v1.1.600"`) {
		t.Fatalf("raw2=%s err=%v", raw2, err)
	}
}
