package egresscoord

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeResourcesDefaultWANAndDedupe(t *testing.T) {
	got := NormalizeResources(ResourceSet{NodeFingerprints: []string{" a ", "", "a", "b"}, WANInterface: "  "})
	if got.WANInterface != DefaultWAN || len(got.NodeFingerprints) != 2 || got.NodeFingerprints[0] != "a" || got.NodeFingerprints[1] != "b" {
		t.Fatalf("normalize = %+v", got)
	}
	if r := ResourcesForNode(""); r.WANInterface != DefaultWAN || len(r.NodeFingerprints) != 0 {
		t.Fatalf("empty node resources = %+v", r)
	}
}

func TestTryAcquireDomainsAndPreemption(t *testing.T) {
	tr := NewTracker()
	res := ResourcesForNode("node-a")
	unlock, ok := tr.TryAcquire(KindUnlockManual, res, nil)
	if !ok {
		t.Fatal("first unlock claim should acquire")
	}
	// 同域可并行。
	unlock2, ok := tr.TryAcquire(KindUnlockManual, res, nil)
	if !ok {
		t.Fatal("same domain should not conflict")
	}
	// 后台带宽跨域冲突。
	if c, ok := tr.TryAcquire(KindBandwidthBg, res, nil); ok || c != nil {
		t.Fatal("background bandwidth must yield to unlock claim")
	}
	unlock.Release()
	unlock2.Release()

	// 前台抢占后台并触发 cancelPreempt。
	tr2 := NewTracker()
	bgCanceled := atomic.Int32{}
	bgRes := ResourceSet{NodeFingerprints: []string{"same"}, WANInterface: "wan0"}
	bg2, ok := tr2.TryAcquire(KindBandwidthBg, bgRes, func() { bgCanceled.Add(1) })
	if !ok {
		t.Fatal("background claim")
	}
	fgRes := ResourceSet{NodeFingerprints: []string{"same"}, WANInterface: "wan0"}
	fg, ok := tr2.TryAcquire(KindUnlockManual, fgRes, nil)
	if !ok || fg == nil {
		t.Fatal("foreground should preempt background")
	}
	if !bg2.HadInterference() || bgCanceled.Load() != 1 {
		t.Fatalf("background interference=%v cancel=%d", bg2.HadInterference(), bgCanceled.Load())
	}
	if fg.HadInterference() {
		t.Fatal("foreground claim must not be marked interfered")
	}
	// 另一个前台冲突，且 TryAcquire 失败不能误触发抢占。
	if c, ok := tr2.TryAcquire(KindBandwidthManual, fgRes, nil); ok || c != nil {
		t.Fatal("foreground vs foreground conflict")
	}
	bg2.Release()
	fg.Release()
}

func TestResourcesOverlapRules(t *testing.T) {
	tr := NewTracker()
	// 不同 WAN、不同指纹不冲突。
	a, ok := tr.TryAcquire(KindUnlockManual, ResourceSet{WANInterface: "wan0", NodeFingerprints: []string{"a"}}, nil)
	if !ok {
		t.Fatal("acquire a")
	}
	if _, ok := tr.TryAcquire(KindBandwidthBg, ResourceSet{WANInterface: "wan1", NodeFingerprints: []string{"b"}}, nil); !ok {
		t.Fatal("different WAN and fingerprint should not conflict")
	}
	// 不同 WAN 但指纹交集冲突。
	if _, ok := tr.TryAcquire(KindBandwidthBg, ResourceSet{WANInterface: "wan1", NodeFingerprints: []string{"a"}}, nil); ok {
		t.Fatal("fingerprint overlap must conflict")
	}
	if !tr.HasConflict(KindBandwidthBg, ResourceSet{WANInterface: "wan0"}) {
		t.Fatal("same WAN must conflict")
	}
	a.Release()
}

func TestAcquireForegroundTimeoutAndWakeup(t *testing.T) {
	tr := NewTracker()
	res := ResourcesForNode("n")
	first, ok := tr.TryAcquire(KindBandwidthManual, res, nil)
	if !ok {
		t.Fatal("first foreground")
	}
	if _, err := tr.AcquireForeground(context.Background(), KindUnlockManual, 30*time.Millisecond, res); !errors.Is(err, ErrManualConflict) {
		t.Fatalf("timeout err = %v, want ErrManualConflict", err)
	}
	// ctx 取消优先返回 ctx.Err。
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	if _, err := tr.AcquireForeground(ctx, KindUnlockManual, time.Second, res); !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx err = %v", err)
	}
	// 释放后应立刻被唤醒获取。
	done := make(chan *Claim, 1)
	go func() {
		c, err := tr.AcquireForeground(context.Background(), KindUnlockManual, time.Second, res)
		if err == nil {
			done <- c
		}
	}()
	time.Sleep(15 * time.Millisecond)
	first.Release()
	select {
	case c := <-done:
		c.Release()
	case <-time.After(time.Second):
		t.Fatal("waiting foreground was not woken by release")
	}
	if tr.HasActiveClaims() {
		t.Fatal("claims should be empty after releases")
	}
	select {
	case <-tr.NotifyCh():
	default:
		t.Fatal("NotifyCh should be closed when idle")
	}
}

func TestForegroundDoesNotMutateOnConflict(t *testing.T) {
	tr := NewTracker()
	res := ResourcesForNode("n")
	bg, ok := tr.TryAcquire(KindBandwidthBg, res, nil)
	if !ok {
		t.Fatal("bg")
	}
	fg, ok := tr.TryAcquire(KindUnlockManual, res, nil)
	if !ok {
		t.Fatal("fg")
	}
	// 现在再来一个前台：除 fg 外没有别的后台可抢占，失败不得改变已有状态。
	if _, ok := tr.TryAcquire(KindBandwidthManual, res, nil); ok {
		t.Fatal("second foreground conflict expected")
	}
	if !bg.HadInterference() || fg.HadInterference() {
		t.Fatal("existing interference flags changed")
	}
	fg.Release()
	bg.Release()
}
