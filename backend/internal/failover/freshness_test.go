package failover

import (
	"context"
	"sync"
	"testing"
	"time"
)

// setupStaleBackup 跑到「主用 a 复查仍不通、备用 b 的通过结果已超过 30 秒」的轮次前。
func setupStaleBackup(t *testing.T, bAt func(clk *clock) int64) (*env, *fakeKernel) {
	t.Helper()
	e := newEnv(t, nil)
	t0 := e.clk.Now().UnixMilli()
	e.k.setDelayAt(func(name string, force bool) (int64, bool) {
		if force {
			return e.clk.Now().UnixMilli(), true
		}
		if name == "b" && bAt != nil {
			return bAt(e.clk), true
		}
		return t0, true
	})
	e.round(0) // 首轮 t0，全部通过
	e.k.setFail("a")
	e.clk.Add(60 * time.Second)
	e.round(0) // t0+60s：a 不通，进入 10 秒复查
	e.clk.Add(10 * time.Second)
	return e, e.k
}

func TestBackupStaleResultForcedProbeBeforeSwitch(t *testing.T) {
	e, k := setupStaleBackup(t, nil)
	k.resetCalls()
	g := e.round(0) // t0+70s 复查轮：a 仍不通，b 的通过结果是 t0（70 秒前）
	if k.selected("G") != "b" {
		t.Fatalf("强制复测通过后应切到备用 b，实际 %s", k.selected("G"))
	}
	if g.CurrentLaneID == nil || *g.CurrentLaneID != "L1" {
		t.Fatalf("当前页签应是 L1: %+v", g)
	}
	// b 应在这一轮被正常测一次 + 因超过 30 秒被强制复测一次（force=true）
	forceB, normalB := 0, 0
	calls := k.calls()
	opts := k.delayOpts()
	for i, name := range calls {
		if name != "b" {
			continue
		}
		if i < len(opts) && opts[i].Force {
			forceB++
		} else {
			normalB++
		}
	}
	if normalB != 1 || forceB != 1 {
		t.Fatalf("b 应正常测 1 次、强制复测 1 次，实际 normal=%d force=%d calls=%v", normalB, forceB, calls)
	}
}

func TestBackupFreshResultNoForcedProbe(t *testing.T) {
	e, k := setupStaleBackup(t, func(clk *clock) int64 {
		// 备用 b 的结果距当前只有 20 秒，不需要强制复测
		return clk.Now().Add(-20 * time.Second).UnixMilli()
	})
	k.resetCalls()
	g := e.round(0)
	if k.selected("G") != "b" {
		t.Fatalf("备用结果足够新时应直接切到 b，实际 %s", k.selected("G"))
	}
	if g.CurrentLaneID == nil || *g.CurrentLaneID != "L1" {
		t.Fatalf("当前页签应是 L1: %+v", g)
	}
	force := 0
	calls := k.calls()
	opts := k.delayOpts()
	for i, name := range calls {
		if name == "b" && i < len(opts) && opts[i].Force {
			force++
		}
	}
	if force != 0 {
		t.Fatalf("30 秒内的备用结果不该强制复测: force=%d calls=%v", force, k.calls())
	}
}

func TestBackupStaleForcedProbeFailureSkipsToReject(t *testing.T) {
	e, k := setupStaleBackup(t, nil)
	k.setFail("a", "c1", "c2") // 主用与最后一个自动页签都不通
	k.setForceFail("b")        // 备用 b 的旧结果通过，但强制现网复测失败
	k.resetCalls()
	g := e.round(0)
	if k.selected("G") == "b" {
		t.Fatalf("强制复测失败的备用不该被切过去: %v", k.calls())
	}
	if k.selected("G") != "reject" {
		t.Fatalf("所有候选都不通时应切到兜底拒绝，实际 %s status=%s", k.selected("G"), g.Status)
	}
	forceB := 0
	calls := k.calls()
	opts := k.delayOpts()
	for i, name := range calls {
		if name == "b" && i < len(opts) && opts[i].Force {
			forceB++
		}
	}
	if forceB != 1 {
		t.Fatalf("应强制复测 b 一次，实际 %d calls=%v", forceB, k.calls())
	}
}

func TestSwitchOnSwitchedExpandsTags(t *testing.T) {
	k := newKernel()
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	t0 := clk.Now().UnixMilli()
	k.setDelayAt(func(_ string, force bool) (int64, bool) {
		if force {
			return clk.Now().UnixMilli(), true
		}
		return t0, true
	})
	var mu sync.Mutex
	var got [][]string
	m := NewManager(Options{
		Kernel: k, Now: clk.Now, Concurrency: 4,
		OnSwitched: func(_ context.Context, tags []string) {
			mu.Lock()
			got = append(got, append([]string(nil), tags...))
			mu.Unlock()
		},
	})
	m.SetPlan(testPlan())
	step := func() {
		m.Step(context.Background())
		m.Wait()
	}
	step()
	k.setFail("a")
	clk.Add(60 * time.Second)
	step()
	clk.Add(10 * time.Second)
	step()
	if k.selected("G") != "b" {
		t.Fatalf("准备:应切到 b，实际 %s", k.selected("G"))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("自动切换成功应回调一次 OnSwitched，实际 %d: %v", len(got), got)
	}
	set := map[string]bool{}
	for _, tag := range got[0] {
		set[tag] = true
	}
	for _, want := range []string{"G", "a", "b", "c1", "c2"} {
		if !set[want] {
			t.Fatalf("OnSwitched tags 缺 %q: %v", want, got[0])
		}
	}
}

func TestStaleUrltestBackupForcesSelectedMemberAndReselect(t *testing.T) {
	e := newEnv(t, nil)
	t0 := e.clk.Now().UnixMilli()
	e.k.setDelayAt(func(_ string, force bool) (int64, bool) {
		if force {
			return e.clk.Now().UnixMilli(), true
		}
		return t0, true
	})
	e.round(0)
	e.k.setFail("a", "b")
	e.clk.Add(60 * time.Second)
	e.round(0)
	e.clk.Add(10 * time.Second)
	e.k.resetCalls()
	e.k.reselects = nil
	g := e.round(0)
	if e.k.selected("G") != "sub2" {
		t.Fatalf("应切到 urltest 备用子组 sub2，实际 %s status=%s", e.k.selected("G"), g.Status)
	}
	opts := e.k.delayOpts()
	force := map[string]int{}
	for i, name := range e.k.calls() {
		if i < len(opts) && opts[i].Force {
			force[name]++
		}
	}
	// 513 真机对照(526):只强制复测内核此刻选中的成员 c1，不 force 全部成员。
	if force["c1"] != 1 || force["c2"] != 0 {
		t.Fatalf("过期的 urltest 备用页签应只强制复测内核选中的 c1: force=%v calls=%v", force, e.k.calls())
	}
	foundReselect := false
	for _, r := range e.k.reselects {
		if r == "sub2" {
			foundReselect = true
		}
	}
	if !foundReselect {
		t.Fatalf("复测后应让内核重选 sub2: %v", e.k.reselects)
	}
	// 强制复测通过后的重新评估不再多发一次 reselect(上游 526 只 reselect 一次)。
	n := 0
	for _, r := range e.k.reselects {
		if r == "sub2" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("sub2 只应 reselect 一次，实际 %d: %v", n, e.k.reselects)
	}
}
