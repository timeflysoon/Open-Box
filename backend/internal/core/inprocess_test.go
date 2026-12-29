package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWithInProcessCallsEmbeddedCore(t *testing.T) {
	var n int32
	var lastReq string
	in := func(req []byte) []byte {
		atomic.AddInt32(&n, 1)
		lastReq = string(req)
		if strings.Contains(lastReq, `"method":"routingFingerprint"`) {
			return []byte(`{"protocol":1,"ok":true,"value":"fp-inproc"}` + "\n")
		}
		return []byte(`{"protocol":1,"ok":false,"error":"未知方法: boom"}` + "\n")
	}
	c := New("", WithMemo(), WithInProcess(in))
	var fp string
	if err := c.CallInto(context.Background(), "routingFingerprint", []any{map[string]any{"final": "DIRECT"}}, &fp); err != nil || fp != "fp-inproc" {
		t.Fatalf("fp=%q err=%v", fp, err)
	}
	if !strings.Contains(lastReq, `"protocol":1`) || !strings.Contains(lastReq, `"routingFingerprint"`) {
		t.Fatalf("请求应是 openbox-core 的 JSON 协议: %s", lastReq)
	}
	// 纯方法缓存照常生效:同参数第二次不再进进程内核心。
	if err := c.CallInto(context.Background(), "routingFingerprint", []any{map[string]any{"final": "DIRECT"}}, &fp); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("同参数应命中缓存,实际调用 %d 次", got)
	}
	// 核心返回 ok:false 仍是 *CoreError(和起子进程时同一套解析)。
	_, err := c.Call(context.Background(), "normalizeGroups", nil)
	var ce *CoreError
	if !errors.As(err, &ce) || ce.Message != "未知方法: boom" {
		t.Fatalf("应得到 *CoreError,实际 %v", err)
	}
}

func TestWithInProcessHonorsCanceledContext(t *testing.T) {
	var n int32
	c := New("", WithInProcess(func([]byte) []byte {
		atomic.AddInt32(&n, 1)
		return []byte(`{"protocol":1,"ok":true,"value":null}`)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Call(ctx, "normalizeGroups", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消的 ctx 应直接返回 context.Canceled,实际 %v", err)
	}
	if atomic.LoadInt32(&n) != 0 {
		t.Fatalf("ctx 已取消不应再调用核心")
	}
}
