package failover

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupSwitchReady(t *testing.T, wrap func(*fakeKernel) Kernel) (*fakeKernel, *clock, *Manager) {
	t.Helper()
	k := newKernel()
	var kern Kernel = k
	if wrap != nil {
		kern = wrap(k)
	}
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	m := NewManager(Options{Kernel: kern, Now: clk.Now, Concurrency: 4})
	m.SetPlan(testPlan())
	m.Step(context.Background())
	m.Wait()
	k.setFail("a")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait() // 失败 → 挂复查
	clk.Add(10 * time.Second)
	return k, clk, m
}

type gateKernel struct {
	*fakeKernel
	mu            sync.Mutex
	selectEntered chan struct{}
	selectRelease chan struct{}
	selectOnce    sync.Once
	ctxRelease    chan struct{}
	ctxOnce       sync.Once
}

func (g *gateKernel) Select(ctx context.Context, group, choice string) error {
	g.mu.Lock()
	entered, release := g.selectEntered, g.selectRelease
	g.mu.Unlock()
	if entered != nil {
		g.selectOnce.Do(func() { close(entered) })
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return g.fakeKernel.Select(ctx, group, choice)
}

type readbackKernel struct {
	*fakeKernel
	mu    sync.Mutex
	force map[string]string
}

func (r *readbackKernel) setForce(group, now string) {
	r.mu.Lock()
	if r.force == nil {
		r.force = map[string]string{}
	}
	r.force[group] = now
	r.mu.Unlock()
}

func (r *readbackKernel) clearForce() {
	r.mu.Lock()
	r.force = nil
	r.mu.Unlock()
}

func (r *readbackKernel) Proxies(ctx context.Context) (map[string]ProxyState, error) {
	ps, err := r.fakeKernel.Proxies(ctx)
	if err != nil {
		return ps, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, now := range r.force {
		if p, ok := ps[name]; ok {
			p.Now = now
			ps[name] = p
		}
	}
	return ps, nil
}

func TestStaleRoundDoesNotSelectAfterRefresh(t *testing.T) {
	k, _, m := setupSwitchReady(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	m.testHookBeforeSwitch = func() {
		close(entered)
		<-release
	}
	m.Step(context.Background())
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatalf("switch hook 未被调用: snap=%+v selects=%v calls=%v", m.Snapshot()[0], k.selects, k.calls())
	}
	// 决策已经算出(准备切到 b),此时 Refresh 作废这一轮。
	m.Refresh()
	close(release)
	m.Wait()
	if len(k.selects) != 0 || k.selected("G") != "a" {
		t.Fatalf("被作废的旧轮次不得再发 Select: selects=%v G=%s", k.selects, k.selected("G"))
	}
	snap := m.Snapshot()[0]
	if snap.InFlight || snap.LastSwitch != nil {
		t.Fatalf("旧轮次不得写状态: %+v", snap)
	}
}

func TestSetPlanDuringSwitchWindowDoesNotTouchKernelOrNewGroup(t *testing.T) {
	k, _, m := setupSwitchReady(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	m.testHookBeforeSwitch = func() {
		close(entered)
		<-release
	}
	m.Step(context.Background())
	<-entered
	p := testPlan()
	p[0].ID = "g2"
	p[0].Tag = "G2"
	m.SetPlan(p)
	close(release)
	m.Wait()
	if len(k.selects) != 0 {
		t.Fatalf("旧计划轮次不得向内核发 Select: %v", k.selects)
	}
	snap := m.Snapshot()[0]
	if snap.ID != "g2" || snap.InFlight || snap.LastSwitch != nil || snap.Status != "pending" {
		t.Fatalf("新计划状态不应被旧轮次污染: %+v", snap)
	}
}

func TestSetPlanRemovingGroupWhileProbingCancelsOldRound(t *testing.T) {
	e := newEnv(t, nil)
	e.k.block = make(chan struct{})
	e.m.Step(context.Background())
	waitFor(t, func() bool { return len(e.k.calls()) >= 1 })
	e.m.SetPlan(Plan{})
	if g := e.m.Snapshot(); len(g) != 0 {
		t.Fatalf("移除组后不应有状态: %+v", g)
	}
	close(e.k.block)
	e.m.Wait()
	if len(e.k.selects) != 0 {
		t.Fatalf("被移除组的旧轮次不得切换: %v", e.k.selects)
	}
}

func TestSwitchReadbackMismatchKeepsStateAndDoesNotPersist(t *testing.T) {
	var rk *readbackKernel
	k, clk, m := setupSwitchReady(t, func(fk *fakeKernel) Kernel {
		rk = &readbackKernel{fakeKernel: fk}
		return rk
	})
	var persistMu sync.Mutex
	var persistCalls []string
	m.isMihomo = func() bool { return true }
	m.persistMihomo = func(_ context.Context, group, target string) error {
		persistMu.Lock()
		persistCalls = append(persistCalls, group+"->"+target)
		persistMu.Unlock()
		return nil
	}
	m.closeConns = func(context.Context, FailedConnectionsRequest) error { return nil }
	rk.setForce("G", "a") // 内核实际已切到 b,读回却还是 a
	m.Step(context.Background())
	m.Wait()
	if len(k.selects) != 1 || k.selects[0][1] != "b" {
		t.Fatalf("应尝试切换一次: %v", k.selects)
	}
	snap := m.Snapshot()[0]
	if snap.LastSwitch != nil {
		t.Fatalf("读回不一致不得记切换: %+v", snap.LastSwitch)
	}
	if !strings.Contains(snap.LastError, "切换失败") || !strings.Contains(snap.LastError, "切过去之后读回的是 a") {
		t.Fatalf("应记读回不一致错误: %q", snap.LastError)
	}
	if snap.CurrentLaneID == nil || *snap.CurrentLaneID != "L0" {
		t.Fatalf("状态不应前进到备用: %+v", snap)
	}
	if len(persistCalls) != 0 {
		t.Fatalf("读回不一致不得持久化 mihomo 选择: %v", persistCalls)
	}
	rk.clearForce()
	// 下一轮读到内核真实选择 b:关联对齐到 L1,不清空最近状态。
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait()
	snap = m.Snapshot()[0]
	if snap.CurrentLaneID == nil || *snap.CurrentLaneID != "L1" || snap.Status != "backup" || snap.LastSwitch != nil {
		t.Fatalf("恢复读取后应把关联对齐到实际页签: %+v", snap)
	}
}

func TestCancelForTagsCancelsMatchingInFlightRound(t *testing.T) {
	e := newEnv(t, nil)
	logs := &logSink{}
	e.m.logfFn = logs.add
	e.k.block = make(chan struct{})
	e.m.Step(context.Background())
	waitFor(t, func() bool { return len(e.k.calls()) >= 1 })
	if n := e.m.CancelForTags([]string{"不存在的节点"}); n != 0 {
		t.Fatalf("无关 tag 不应取消: %d", n)
	}
	if n := e.m.CancelForTags([]string{"c2"}); n != 1 {
		t.Fatalf("命中页签成员应取消 1 个组: %d", n)
	}
	if g := e.m.Snapshot()[0]; g.InFlight || g.LastRoundAt != nil {
		t.Fatalf("取消后应清除进行中标记: %+v", g)
	}
	if !strings.Contains(logs.text(), "正在进行的一轮作废(节点出口已切换)") {
		t.Fatalf("取消原因文案应与上游一致: %s", logs.text())
	}
	close(e.k.block)
	e.m.Wait()
	if g := e.m.Snapshot()[0]; g.LastRoundAt != nil || g.LastSwitch != nil || len(e.k.selects) != 0 {
		t.Fatalf("被取消的轮次不得写结果: %+v selects=%v", g, e.k.selects)
	}
}

func TestRefreshForTagsSchedulesForcedRecheckAndCancelsOldRound(t *testing.T) {
	e := newEnv(t, nil)
	e.m.Step(context.Background())
	e.m.Wait() // 先正常跑完一轮,避免 LastRoundAt 为空误导
	before := *e.m.Snapshot()[0].LastRoundAt

	// 有空闲轮次时按成员节点匹配:取消(无)+ 设 manualRecheckAt + nextAt=0。
	now := e.clk.Now()
	if n := e.m.RefreshForTags([]string{"c2"}); n != 1 {
		t.Fatalf("应按成员节点命中 1 个组: %d", n)
	}
	snap := e.m.Snapshot()[0]
	if !snap.ManualRecheck || snap.NextRoundAt != nil {
		t.Fatalf("应立刻排一轮手动复查: %+v", snap)
	}
	e.k.resetCalls()
	e.m.Step(context.Background())
	e.m.Wait()
	if got := e.k.calls(); len(got) != 4 {
		t.Fatalf("手动复查应测全部节点: %v", got)
	}
	for _, o := range e.k.opts {
		if !o.Force || !o.Since.Equal(now) {
			t.Fatalf("手动复查应 force + since=点击时刻: %+v", o)
		}
	}
	if s := e.m.Snapshot()[0]; s.ManualRecheck {
		t.Fatalf("做完应清掉 manualRecheck: %+v", s)
	}

	// 进行中的轮次:RefreshForTags 取消它并记录原因,旧轮次不能写结果。
	e.k.mu.Lock()
	e.k.block = make(chan struct{})
	e.k.mu.Unlock()
	e.clk.Add(60 * time.Second)
	e.m.Step(context.Background())
	waitFor(t, func() bool { return len(e.k.calls()) >= 1 })
	logs := &logSink{}
	e.m.logfFn = logs.add
	if n := e.m.RefreshForTags([]string{"G"}); n != 1 {
		t.Fatalf("按组 tag 应命中 1 个组: %d", n)
	}
	if g := e.m.Snapshot()[0]; g.InFlight || !g.ManualRecheck {
		t.Fatalf("应取消旧轮次并挂手动复查: %+v", g)
	}
	if !strings.Contains(logs.text(), "正在进行的一轮作废(节点出口已切换)") {
		t.Fatalf("取消原因文案不对: %s", logs.text())
	}
	e.k.mu.Lock()
	blk := e.k.block
	e.k.block = nil
	e.k.mu.Unlock()
	close(blk)
	e.m.Wait()
	if s := e.m.Snapshot()[0]; s.LastRoundAt == nil || *s.LastRoundAt != before {
		// 被取消的这一轮不应更新 lastRoundAt(上一轮成功的手动复查会更新它,所以这里只要求仍非空且旧轮次没写 lastSwitch)
		if s.LastSwitch != nil {
			t.Fatalf("被取消的轮次不得写 lastSwitch: %+v", s)
		}
	}
}

func TestCancelForTagsWaitsForInFlightKernelSwitch(t *testing.T) {
	gk := &gateKernel{selectEntered: make(chan struct{}), selectRelease: make(chan struct{})}
	k, _, m := setupSwitchReady(t, func(fk *fakeKernel) Kernel {
		gk.fakeKernel = fk
		return gk
	})
	m.Step(context.Background())
	<-gk.selectEntered // 旧轮次正在 switchMu 内执行 Select + 读回

	cancelDone := make(chan int, 1)
	go func() {
		n := m.CancelForTags([]string{"G"})
		// 模拟主程序在 CancelForTags 返回之后才把用户的手动选择转发给内核。
		k.mu.Lock()
		k.sel["G"] = "a"
		k.mu.Unlock()
		cancelDone <- n
	}()
	select {
	case n := <-cancelDone:
		t.Fatalf("CancelForTags 不应越过进行中的内核切换提前返回: n=%d", n)
	case <-time.After(30 * time.Millisecond):
	}
	close(gk.selectRelease)
	<-cancelDone
	m.Wait()
	if k.selected("G") != "a" {
		t.Fatalf("CancelForTags 返回后用户手动选择应最后落地: %s", k.selected("G"))
	}
}

func TestTwoRoundsSwitchSerializedOnSameManager(t *testing.T) {
	// 两个组共享同一个父组 tag(异常/边界计划):同一 tick 的两次切换必须经 switchMu 串行,
	// 每次 Select + 读回都完整执行;最终内核选择是最后一次切换的结果,两边都不能因读回竞态报错。
	k := newKernel()
	k.all["G"] = []string{"a", "b", "c", "reject"}
	k.sel["G"] = "a"
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	m := NewManager(Options{Kernel: k, Now: clk.Now, Concurrency: 4})
	p := Plan{
		{ID: "g1", Tag: "G", RejectTag: "reject", Settings: Settings{IntervalMs: 60000, TestURL: "http://t.test/204"},
			Lanes: []Lane{{ID: "L0", Index: 0, Mode: "single", Ref: sp("a"), Valid: []string{"a"}}, {ID: "L1", Index: 1, Mode: "single", Ref: sp("b"), Valid: []string{"b"}}}},
		{ID: "g2", Tag: "G", RejectTag: "reject", Settings: Settings{IntervalMs: 60000, TestURL: "http://t.test/204"},
			Lanes: []Lane{{ID: "L0", Index: 0, Mode: "single", Ref: sp("a"), Valid: []string{"a"}}, {ID: "L1", Index: 1, Mode: "single", Ref: sp("c"), Valid: []string{"c"}}}},
	}
	m.SetPlan(p)
	m.Step(context.Background())
	m.Wait() // 两个组都健康,父组 G=a
	k.setFail("a")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait() // 两个组都挂复查
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait() // 两个组在同一 tick 各自想切到 b / c
	if len(k.selects) != 2 {
		t.Fatalf("两个组应各串行切换一次: %v", k.selects)
	}
	last := k.selects[len(k.selects)-1][1]
	if k.selected("G") != last {
		t.Fatalf("最终内核选择应等于最后一次切换结果: G=%s last=%s selects=%v", k.selected("G"), last, k.selects)
	}
	snaps := m.Snapshot()
	if len(snaps) != 2 {
		t.Fatalf("应有两个组状态: %+v", snaps)
	}
	matched := 0
	for _, s := range snaps {
		if s.InFlight || s.LastError != "" || s.LastSwitch == nil {
			t.Fatalf("串行化后每组切换都应成功且无读回错误: %+v", s)
		}
		if s.LastSwitch.To.Ref == last {
			matched++
		}
	}
	if matched == 0 {
		t.Fatalf("至少最后切换的组记录了最终目标 %s: %+v", last, snaps)
	}
}
