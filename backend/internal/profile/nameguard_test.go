package profile

import (
	"context"
	"errors"
	"testing"
)

// 511:出站名冲突检查只跟着 chainProxies 走——只存 routing(站点集)不调用 nameGuard
// (站点集撞节点组 / 兜底由 CheckWithReserved 的英文文案先拦;站点集叫成链式代理的名字 511 允许保存)。
func TestPatchCallsNameGuardForChainOnly(t *testing.T) {
	svc, _ := newSvc(t, nil)
	calls := 0
	svc.SetNameGuard(func(_ context.Context, next map[string]any) error {
		calls++
		return errors.New("撞名")
	})
	if _, err := svc.Patch(context.Background(), map[string]any{"routing": map[string]any{"fallbackName": "其他"}}); err != nil {
		t.Fatalf("routing 保存不该调用 nameGuard: %v", err)
	}
	if calls != 0 {
		t.Fatalf("routing 保存不该调用 nameGuard, calls=%d", calls)
	}
	if _, err := svc.Patch(context.Background(), map[string]any{"chainProxies": []any{}}); err == nil {
		t.Fatal("chainProxies 保存应调用 nameGuard 并报错")
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	// 不相关的 patch 不调用。
	if _, err := svc.Patch(context.Background(), map[string]any{"ipv6": true}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("无关 patch 不该调用, calls=%d", calls)
	}
}
