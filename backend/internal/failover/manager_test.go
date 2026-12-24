package failover

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

var (
	errKernelDown = errors.New("connection refused")
	errSelect     = &singbox.KernelError{Status: 400, Message: "Selector update error: not found"}
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type fakeKernel struct {
	mu           sync.Mutex
	sel          map[string]string
	all          map[string][]string
	selErr       error
	fail         map[string]bool // 节点 → 测不通(内核回 503)
	failForce    map[string]bool // 节点 → 强制测(force=true)时测不通
	infra        map[string]bool // 节点 → 测速基础设施出问题(OK=null)
	delayAt      func(name string, force bool) (int64, bool)
	delays       []string // 测过的节点(按顺序)
	urls         []string
	opts         []DelayOptions
	selects      [][2]string
	selectErr    error
	reselects    []string
	reselectNoop bool
	block        chan struct{} // 非 nil 时 Delay 先等它
	inflight     int
	maxFlight    int
}

func newKernel() *fakeKernel {
	return &fakeKernel{
		sel:       map[string]string{"G": "a", "sub2": "c1"},
		all:       map[string][]string{"G": {"a", "b", "sub2", "reject"}, "sub2": {"c1", "c2"}},
		fail:      map[string]bool{},
		failForce: map[string]bool{},
		infra:     map[string]bool{},
	}
}

func (k *fakeKernel) Selected(context.Context) (map[string]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.selErr != nil {
		return nil, k.selErr
	}
	out := map[string]string{}
	for a, b := range k.sel {
		out[a] = b
	}
	return out, nil
}

func (k *fakeKernel) Proxies(context.Context) (map[string]ProxyState, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.selErr != nil {
		return nil, k.selErr
	}
	out := map[string]ProxyState{}
	for g, m := range k.all {
		out[g] = ProxyState{Now: k.sel[g], All: append([]string{}, m...)}
	}
	for _, m := range k.all {
		for _, t := range m {
			if _, isGroup := k.all[t]; isGroup {
				continue
			}
			if _, ok := out[t]; !ok {
				out[t] = ProxyState{}
			}
		}
	}
	return out, nil
}

func (k *fakeKernel) Delay(ctx context.Context, name string, o DelayOptions) DelayResult {
	k.mu.Lock()
	k.delays = append(k.delays, name)
	k.urls = append(k.urls, o.URL)
	k.opts = append(k.opts, o)
	k.inflight++
	if k.inflight > k.maxFlight {
		k.maxFlight = k.inflight
	}
	blk := k.block
	infra, bad := k.infra[name], k.fail[name] || (o.Force && k.failForce[name])
	delayAt := k.delayAt
	k.mu.Unlock()
	defer func() { k.mu.Lock(); k.inflight--; k.mu.Unlock() }()
	if blk != nil {
		select {
		case <-blk:
		case <-ctx.Done():
			reason := "cancelled"
			return DelayResult{At: 0, Reason: &reason}
		}
	}
	at := time.Now().UnixMilli()
	if delayAt != nil {
		if v, ok := delayAt(name, o.Force); ok {
			at = v
		}
	}
	if !infra && !bad {
		ok, d := true, 50
		return DelayResult{OK: &ok, Delay: &d, At: at}
	}
	if infra {
		reason := "http-500"
		return DelayResult{At: at, Reason: &reason}
	}
	ok := false
	reason, kind := "failed", KindError
	msg := "An error occurred in the delay test"
	if bad {
		reason, kind = "timeout", KindTimeout
	}
	return DelayResult{OK: &ok, At: at, Reason: &reason, Kind: &kind, Error: &msg}
}

func (k *fakeKernel) Reselect(_ context.Context, group, _ string, _ time.Duration, _ string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reselects = append(k.reselects, group)
	members, ok := k.all[group]
	if !ok {
		return false
	}
	if k.reselectNoop {
		return true
	}
	for _, m := range members {
		if !k.fail[m] && !k.infra[m] {
			k.sel[group] = m
			return true
		}
	}
	return true
}

func (k *fakeKernel) Select(_ context.Context, group, choice string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.selectErr != nil {
		return k.selectErr
	}
	k.sel[group] = choice
	k.selects = append(k.selects, [2]string{group, choice})
	return nil
}

func (k *fakeKernel) setFail(names ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.fail = map[string]bool{}
	for _, n := range names {
		k.fail[n] = true
	}
}

func (k *fakeKernel) setDelayAt(fn func(name string, force bool) (int64, bool)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.delayAt = fn
}

func (k *fakeKernel) setForceFail(names ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.failForce = map[string]bool{}
	for _, n := range names {
		k.failForce[n] = true
	}
}

func (k *fakeKernel) setInfra(names ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.infra = map[string]bool{}
	for _, n := range names {
		k.infra[n] = true
	}
}

func (k *fakeKernel) selected(g string) string { k.mu.Lock(); defer k.mu.Unlock(); return k.sel[g] }
func (k *fakeKernel) calls() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.delays...)
}
func (k *fakeKernel) delayOpts() []DelayOptions {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]DelayOptions(nil), k.opts...)
}
func (k *fakeKernel) resetCalls() {
	k.mu.Lock()
	k.delays, k.urls, k.opts, k.reselects = nil, nil, nil, nil
	k.mu.Unlock()
}

// testPlan:主用 a(单节点)、备用 b(单节点)、再备用 sub2(urltest,c1 / c2)。
func testPlan() Plan {
	return Plan{{
		ID: "g1", Tag: "G", RejectTag: "reject",
		Settings: Settings{IntervalMs: 60000, TimeoutMs: 2000, FailureThreshold: 3, RestorePrimary: true, RecoveryHoldMs: 120000, TestURL: "http://t.test/204"},
		Lanes: []Lane{
			{ID: "L0", Name: "主用", Index: 0, Members: []string{"a"}, Valid: []string{"a"}, Mode: "single", Ref: sp("a")},
			{ID: "L1", Name: "备用", Index: 1, Members: []string{"b"}, Valid: []string{"b"}, Mode: "single", Ref: sp("b")},
			{ID: "L2", Name: "再备", Index: 2, Members: []string{"c1", "c2"}, Valid: []string{"c1", "c2"}, Mode: "urltest", Ref: sp("sub2"), SubTag: sp("sub2")},
		},
	}}
}

type env struct {
	t   *testing.T
	k   *fakeKernel
	clk *clock
	m   *Manager
}

func newEnv(t *testing.T, mut func(p Plan)) *env {
	t.Helper()
	k := newKernel()
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	p := testPlan()
	if mut != nil {
		mut(p)
	}
	m := NewManager(Options{Kernel: k, Now: clk.Now, Concurrency: 4})
	m.SetPlan(p)
	return &env{t: t, k: k, clk: clk, m: m}
}

// round 开始一轮并等它做完;随后把时间推进 adv(默认一个间隔)。
func (e *env) round(adv ...time.Duration) GroupRuntime {
	e.t.Helper()
	e.m.Step(context.Background())
	e.m.Wait()
	g := e.m.Snapshot()[0]
	d := 60 * time.Second
	if len(adv) > 0 {
		d = adv[0]
	}
	e.clk.Add(d)
	return g
}

func (e *env) lane(g GroupRuntime, id string) LaneRuntime { return g.Lanes[id] }

func TestFirstRoundTestsEveryNode(t *testing.T) {
	e := newEnv(t, nil)
	if g := e.m.Snapshot()[0]; g.Status != "pending" || g.LastRoundAt != nil {
		t.Fatalf("还没测过应是 pending:%+v", g)
	}
	g := e.round(0)
	if g.Status != "ok" || g.LastRoundAt == nil || g.NextRoundAt == nil || *g.NextRoundAt-*g.LastRoundAt != 60000 {
		t.Fatalf("%+v", g)
	}
	for _, id := range []string{"L0", "L1", "L2"} {
		l := e.lane(g, id)
		if l.Health != "up" || l.FailStreak != 0 || l.UpSince == nil {
			t.Fatalf("%s:%+v", id, l)
		}
	}
	if g.CurrentLaneID == nil || *g.CurrentLaneID != "L0" || g.KernelNow == nil || *g.KernelNow != "a" || g.InFlight || g.Round != nil {
		t.Fatalf("%+v", g)
	}
	// 一轮把所有页签的有效节点都测一遍(上游 plan.probes 就是这么排的)
	calls := e.k.calls()
	for _, n := range []string{"a", "b", "c1", "c2"} {
		found := false
		for _, c := range calls {
			if c == n {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s 没被测:%v", n, calls)
		}
	}
	// 多节点页签:内核按已有结果重选后选中的是通过的 c1
	if l2 := e.lane(g, "L2"); l2.KernelNow == nil || *l2.KernelNow != "c1" || l2.Confirmed == nil || !*l2.Confirmed {
		t.Fatalf("%+v", l2)
	}
	if len(e.k.selects) != 0 {
		t.Fatal("一切正常不该切")
	}
	// 测速地址按用户给的协议原样用(随包内核认 http)
	for _, u := range e.k.urls {
		if u != "http://t.test/204" {
			t.Fatalf("检测地址应原样传:%s", u)
		}
	}
	// 没到下一轮时间:再 Step 不会再测
	e.clk.Add(-30 * time.Second)
	e.k.resetCalls()
	e.m.Step(context.Background())
	e.m.Wait()
	if len(e.k.calls()) != 0 {
		t.Fatalf("没到时间不该测:%v", e.k.calls())
	}
}

func TestLaneDownRechecksThenSwitches(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	e.k.setFail("a")
	g := e.round(0) // 主用不通:先排 10 秒后复查,不切
	if e.k.selected("G") != "a" || len(e.k.selects) != 0 {
		t.Fatalf("第一次不通不该切:%s %v", e.k.selected("G"), e.k.selects)
	}
	if !g.RecheckPending || g.Status != "failing" || g.NextRoundAt == nil || *g.NextRoundAt-*g.LastRoundAt != 10000 {
		t.Fatalf("应 10 秒后复查:%+v", g)
	}
	e.clk.Add(10 * time.Second)
	g = e.round(0) // 复查仍不通:换页签
	if e.k.selected("G") != "b" {
		t.Fatalf("复查仍不通应切到 b:%s", e.k.selected("G"))
	}
	if g.LastSwitch == nil || g.LastSwitch.From.LaneID == nil || *g.LastSwitch.From.LaneID != "L0" || *g.LastSwitch.To.LaneID != "L1" || g.LastSwitch.To.Ref != "b" {
		t.Fatalf("%+v", g.LastSwitch)
	}
	if g.CurrentLaneID == nil || *g.CurrentLaneID != "L1" || g.Status != "backup" || g.RecheckPending {
		t.Fatalf("%+v", g)
	}
	if g.NextRoundAt == nil || *g.NextRoundAt-*g.LastRoundAt != 60000 {
		t.Fatalf("换到新页签应回到正常周期:%+v", g)
	}
}

func TestRestorePrimaryAfterHold(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	e.k.setFail("a")
	e.round()
	e.round() // 复查仍不通 → b
	if e.k.selected("G") != "b" {
		t.Fatal("准备:应在 b")
	}
	// a 恢复:连续通过满 120 秒才切回
	e.k.setFail()
	g := e.round() // a 开始可用(upSince = 此刻)
	if e.k.selected("G") != "b" || e.lane(g, "L0").UpSince == nil {
		t.Fatalf("刚恢复不该切回:%s", e.k.selected("G"))
	}
	e.round() // +60 秒
	if e.k.selected("G") != "b" {
		t.Fatal("才持续 60 秒,不该切回")
	}
	g = e.round() // +120 秒
	if e.k.selected("G") != "a" || g.LastSwitch == nil || g.LastSwitch.Reason != "restore-primary" || g.Status != "ok" {
		t.Fatalf("持续可用满 120 秒应切回 a:%s %+v", e.k.selected("G"), g.LastSwitch)
	}
}

func TestNoRestoreWhenRestorePrimaryOff(t *testing.T) {
	e := newEnv(t, func(p Plan) { p[0].Settings.RestorePrimary = false })
	e.round()
	e.k.setFail("a")
	e.round()
	e.round()
	if e.k.selected("G") != "b" {
		t.Fatal("应已切到 b")
	}
	e.k.setFail()
	for i := 0; i < 6; i++ {
		e.round()
	}
	if e.k.selected("G") != "b" {
		t.Fatalf("restorePrimary 关着不该切回:%s", e.k.selected("G"))
	}
}

func TestAllDownGoesToRejectThenRetriesEveryMinute(t *testing.T) {
	// 间隔 10 分钟:拒绝态每分钟的复查轮只测候选,整组盘点照旧按间隔来
	e := newEnv(t, func(p Plan) { p[0].Settings.IntervalMs = 600000 })
	e.round(10 * time.Minute)
	e.k.setFail("a", "b", "c1", "c2")
	g := e.round(0) // 全挂:先 10 秒后复查
	if len(e.k.selects) != 0 || !g.RecheckPending {
		t.Fatalf("%+v", g)
	}
	e.clk.Add(10 * time.Second)
	g = e.round(0) // 复查仍全挂、没有未知 → 拒绝
	if e.k.selected("G") != "reject" || g.Status != "reject" || g.CurrentLaneID != nil || g.LastSwitch == nil || g.LastSwitch.To.LaneID != nil || g.LastSwitch.To.Ref != "reject" {
		t.Fatalf("%s %+v", e.k.selected("G"), g)
	}
	if g.NextRoundAt == nil || *g.NextRoundAt-*g.LastRoundAt != 60000 {
		t.Fatalf("在拒绝上应每 60 秒再看一次:%+v", g)
	}
	// 拒绝状态下两次整组盘点之间只测候选(每个页签一个)
	e.k.resetCalls()
	e.clk.Add(60 * time.Second)
	g = e.round(0)
	if got := e.k.calls(); len(got) != 3 {
		t.Fatalf("拒绝态复查只测每个页签的候选:%v", got)
	}
	// b 恢复:从拒绝切回(优先级最高的可用页签)
	e.k.setFail("a", "c1", "c2")
	e.clk.Add(60 * time.Second)
	g = e.round()
	if e.k.selected("G") != "b" || g.LastSwitch == nil || g.LastSwitch.Reason != "recovered" {
		t.Fatalf("%s %+v", e.k.selected("G"), g.LastSwitch)
	}
}

func TestPriorityChangeMovesToFirstUpLane(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	e.k.setFail("a")
	e.round()
	e.round() // 切到 b
	if e.k.selected("G") != "b" {
		t.Fatal("准备:应在 b")
	}
	// 用户把备用 2 排到第一位:下一轮按新顺序重选(不要求当前页签先失败)
	e.k.setFail("a")
	p := testPlan()
	p[0].Lanes[2], p[0].Lanes[0] = p[0].Lanes[0], p[0].Lanes[2]
	p[0].Lanes[0].Index, p[0].Lanes[1].Index, p[0].Lanes[2].Index = 0, 1, 2
	e.m.SetPlan(p)
	g := e.m.Snapshot()[0]
	if g.Reorder == nil || g.Reorder.Reason != "priority-changed" {
		t.Fatalf("应记「按新顺序重选」的待办:%+v", g)
	}
	// 新顺序里第一个通过的是 sub2:c1 / c2 都通
	e.clk.Add(2 * time.Second)
	g = e.round()
	if e.k.selected("G") != "sub2" {
		t.Fatalf("应按新顺序挪到 sub2:%s", e.k.selected("G"))
	}
	if g.Reorder != nil && !g.Reorder.Evaluated {
		t.Fatalf("挪到位应标记已判断:%+v", g.Reorder)
	}
}

func TestKernelUnreachableRetriesInTenSeconds(t *testing.T) {
	e := newEnv(t, nil)
	e.k.selErr = errKernelDown
	g := e.round(0)
	// 读不到内核的这轮什么都没测出来:不记「上次检测」的时刻(对齐上游:skip 不更新 lastRoundAt),10 秒后再看
	if !strings.Contains(g.LastError, "内核") || len(e.k.calls()) != 0 || g.NextRoundAt == nil || g.LastRoundAt != nil {
		t.Fatalf("%+v calls=%v", g, e.k.calls())
	}
	if got := *g.NextRoundAt - e.clk.Now().UnixMilli(); got != 10000 {
		t.Fatalf("10 秒后再看,实际 %d ms:%+v", got, g)
	}
	if g.Paused != "kernel" {
		t.Fatalf("%+v", g)
	}
	e.k.selErr = nil
	e.clk.Add(10 * time.Second)
	g = e.round(0)
	if g.LastError != "" || g.Status != "ok" || g.Paused != "" {
		t.Fatalf("%+v", g)
	}
}

func TestRecheckTestsEveryNode(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	e.k.resetCalls()
	if e.m.Recheck("nope") {
		t.Fatal("不存在的组应返回 false")
	}
	if !e.m.Recheck("g1") {
		t.Fatal("g1 存在")
	}
	if snap := e.m.Snapshot()[0]; !snap.ManualRecheck {
		t.Fatalf("%+v", snap)
	}
	g := e.round(0)
	if len(e.k.calls()) != 4 { // a b c1 c2 全测
		t.Fatalf("重新检测应测全部节点:%v", e.k.calls())
	}
	if g.ManualRecheck {
		t.Fatalf("做完应清掉标记:%+v", g)
	}
	if l2 := e.lane(g, "L2"); l2.Nodes["c1"].OK == nil || l2.Nodes["c2"].OK == nil {
		t.Fatalf("%+v", l2.Nodes)
	}
}

func TestMultiNodeLaneReselectsToPassingNode(t *testing.T) {
	e := newEnv(t, nil)
	e.k.setFail("c1") // 内核子组原本选中的 c1 不通,c2 通
	g := e.round()
	l2 := e.lane(g, "L2")
	if l2.Health != "up" || l2.Confirmed == nil || !*l2.Confirmed || l2.KernelNow == nil || *l2.KernelNow != "c2" {
		t.Fatalf("%+v", l2)
	}
	if l2.Nodes["c1"].OK == nil || *l2.Nodes["c1"].OK || l2.Nodes["c2"].OK == nil || !*l2.Nodes["c2"].OK {
		t.Fatalf("%+v", l2.Nodes)
	}
}

func TestUnconfirmedLaneRetriesInTenSeconds(t *testing.T) {
	e := newEnv(t, nil)
	// 内核子组停在失败的 c1 上、重选也不生效:513 真机对照(526)把这种未确认判为 down,10 秒后再看
	e.k.setFail("c1")
	e.k.reselectNoop = true
	g := e.round(0)
	if l2 := e.lane(g, "L2"); l2.Health != "down" {
		t.Fatalf("%+v", l2)
	}
	if g.NextRoundAt == nil || *g.NextRoundAt-*g.LastRoundAt != 10000 {
		t.Fatalf("有页签没确认应很快再看:%+v", g)
	}
}

func TestEmptyLaneIsDownAndNeverProbed(t *testing.T) {
	e := newEnv(t, func(p Plan) {
		p[0].Lanes = append(p[0].Lanes, Lane{ID: "L3", Name: "空", Index: 3, Members: []string{"x"}, Valid: []string{}, Mode: "empty"})
	})
	g := e.round(0)
	if l := e.lane(g, "L3"); l.Health != "down" || len(l.Nodes) != 0 {
		t.Fatalf("%+v", l)
	}
	for _, c := range e.k.calls() {
		if c == "x" {
			t.Fatal("没有有效节点的页签不测")
		}
	}
}

func TestCurrentSelectionNotInPlanAligns(t *testing.T) {
	e := newEnv(t, nil)
	e.k.sel["G"] = "zzz" // 比如重新部署后,当前选择不在计划里
	g := e.round()
	if e.k.selected("G") != "a" || g.LastSwitch == nil || g.LastSwitch.Reason != "initial" {
		t.Fatalf("按优先级选 a:%s %+v", e.k.selected("G"), g.LastSwitch)
	}
	// 都不可用、当前选择又不在计划里:没有「当前页签」可等,直接去兜底拒绝
	e2 := newEnv(t, nil)
	e2.k.sel["G"] = "zzz"
	e2.k.setFail("a", "b", "c1", "c2")
	e2.round()
	if e2.k.selected("G") != "reject" {
		t.Fatalf("%s", e2.k.selected("G"))
	}
}

func TestSelectFailureIsReportedAndRetried(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	e.k.setFail("a")
	e.k.selectErr = errSelect
	e.round() // 不通 → 复查
	e.clk.Add(10 * time.Second)
	g := e.round()
	if g.LastSwitch != nil || !strings.Contains(g.LastError, "切换失败") || e.k.selected("G") != "a" {
		t.Fatalf("%+v", g)
	}
	e.k.selectErr = nil
	e.clk.Add(60 * time.Second)
	g = e.round()
	if e.k.selected("G") != "b" || g.LastSwitch == nil || g.LastError != "" {
		t.Fatalf("%s %+v", e.k.selected("G"), g)
	}
}

func TestFailureKindsAndInfraUnknown(t *testing.T) {
	e := newEnv(t, nil)
	e.k.setFail("a")  // 内核回 503
	e.k.setInfra("b") // 测速接口自己出问题 → 未知
	g := e.round(0)
	a, b := e.lane(g, "L0").Nodes["a"], e.lane(g, "L1").Nodes["b"]
	if a.OK == nil || *a.OK || a.Kind == nil || *a.Kind != KindTimeout {
		t.Fatalf("%+v", a)
	}
	if b.OK != nil || b.Reason == nil || *b.Reason != "http-500" {
		t.Fatalf("%+v", b)
	}
	if e.lane(g, "L1").Health != "unknown" {
		t.Fatalf("探不清的页签算未知:%+v", e.lane(g, "L1"))
	}
}

func TestSetPlanResetsHealthAndDetectsOrderChange(t *testing.T) {
	e := newEnv(t, nil)
	e.k.setFail("a")
	e.round()
	if e.lane(e.m.Snapshot()[0], "L0").Health != "down" {
		t.Fatal("准备")
	}
	e.m.SetPlan(testPlan()) // 顺序没变:保留关联,健康重新核
	g := e.m.Snapshot()[0]
	if l := e.lane(g, "L0"); l.Health != "unknown" {
		t.Fatalf("配置重新生成后健康要重新测:%+v", l)
	}
	if g.Reorder != nil {
		t.Fatalf("顺序没变不该有待办:%+v", g.Reorder)
	}
	p := testPlan()
	p[0].Lanes[0], p[0].Lanes[1] = p[0].Lanes[1], p[0].Lanes[0]
	p[0].Lanes[0].Index, p[0].Lanes[1].Index = 0, 1
	e.m.SetPlan(p)
	if g := e.m.Snapshot()[0]; g.Reorder == nil || g.Reorder.Reason != "priority-changed" {
		t.Fatalf("顺序变了应记待办:%+v", g)
	}
	e.m.SetPlan(Plan{})
	if !e.m.Running() || len(e.m.Snapshot()) != 0 {
		t.Fatal("没有计划时管理循环仍在运行,但没有组")
	}
}

func TestRefreshInvalidatesInFlightRound(t *testing.T) {
	e := newEnv(t, nil)
	e.k.block = make(chan struct{})
	e.m.Step(context.Background())
	waitFor(t, func() bool { return len(e.k.calls()) >= 1 })
	if g := e.m.Snapshot()[0]; !g.InFlight || g.Round == nil || g.Round.StartedAt == 0 {
		t.Fatalf("%+v", g)
	}
	e.m.Refresh()
	if g := e.m.Snapshot()[0]; g.InFlight {
		t.Fatal("作废后不该还显示在检测")
	}
	close(e.k.block)
	e.m.Wait()
	if g := e.m.Snapshot()[0]; g.LastRoundAt != nil || e.lane(g, "L0").Health != "unknown" {
		t.Fatalf("被作废的一轮不该写结果:%+v", g)
	}
	e.k.block = nil
	e.clk.Add(2 * time.Second)
	g := e.round(0)
	if g.LastRoundAt == nil || e.lane(g, "L0").Health != "up" {
		t.Fatalf("%+v", g)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	k := newKernel()
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	m := NewManager(Options{Kernel: k, Now: clk.Now, Concurrency: 2})
	var members []string
	for i := 0; i < 10; i++ {
		members = append(members, "n"+itoa(i))
	}
	k.all["sub"] = members
	k.sel["sub"] = "n0"
	k.all["G"] = []string{"sub", "reject"}
	k.sel["G"] = "sub"
	m.SetPlan(Plan{{ID: "g", Tag: "G", RejectTag: "reject", Settings: Settings{IntervalMs: 60000, TimeoutMs: 1000, TestURL: "http://t.test/204"},
		Lanes: []Lane{{ID: "L", Name: "x", Index: 0, Members: members, Valid: members, Mode: "urltest", Ref: sp("sub"), SubTag: sp("sub")}}}})
	k.block = make(chan struct{})
	m.Recheck("g") // 全测
	m.Step(context.Background())
	waitFor(t, func() bool { k.mu.Lock(); defer k.mu.Unlock(); return k.inflight >= 2 })
	time.Sleep(50 * time.Millisecond)
	close(k.block)
	m.Wait()
	if k.maxFlight > 2 {
		t.Fatalf("并发上限是 2,实际同时有 %d 个", k.maxFlight)
	}
	if len(k.calls()) != 10 {
		t.Fatalf("%v", k.calls())
	}
}

func TestDeadlineOnShutdownLeavesNoRoundInFlight(t *testing.T) {
	e := newEnv(t, nil)
	e.k.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	e.m.Step(ctx)
	waitFor(t, func() bool { return len(e.k.calls()) >= 1 })
	cancel() // 整体退出
	e.m.Wait()
	if g := e.m.Snapshot()[0]; g.InFlight || g.Round != nil {
		t.Fatalf("退出后不该还显示在检测:%+v", g)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 没设检测地址就不测:上游 roundPlan 里 url 为空时一个 probe 都不排,页签全算未知、不切换。
func TestNoTestURLProbesNothing(t *testing.T) {
	e := newEnv(t, func(p Plan) { p[0].Settings.TestURL = "" })
	g := e.round(0)
	if got := e.k.calls(); len(got) != 0 {
		t.Fatalf("没设检测地址不该测任何节点:%v", got)
	}
	if len(e.k.selects) != 0 || g.Status != "unknown" {
		t.Fatalf("%+v selects=%v", g, e.k.selects)
	}
	for _, id := range []string{"L0", "L1", "L2"} {
		if l := e.lane(g, id); l.Health != "unknown" {
			t.Fatalf("%s:%+v", id, l)
		}
	}
}

// 测速优先级按上游 526:例行检测是 background;复查轮(当前页签确认失败)整轮都是 critical(保流量)。
func TestProbePriorityFollowsUpstream(t *testing.T) {
	e := newEnv(t, nil)
	e.round()
	if len(e.k.opts) == 0 {
		t.Fatal("准备:第一轮应测过节点")
	}
	for _, o := range e.k.opts {
		if o.Priority != "background" {
			t.Fatalf("例行检测应是 background:%+v", o)
		}
	}
	e.k.setFail("a")
	e.round(0)
	if g := e.m.Snapshot()[0]; !g.RecheckPending {
		t.Fatalf("准备:主用不通应挂上复查:%+v", g)
	}
	e.k.resetCalls()
	e.clk.Add(10 * time.Second)
	e.round(0)
	if len(e.k.opts) == 0 || len(e.k.opts) != len(e.k.calls()) {
		t.Fatalf("复查轮应测过节点:%+v", e.k.calls())
	}
	for _, o := range e.k.opts {
		if o.Priority != "critical" {
			t.Fatalf("复查轮应是 critical:%+v", o)
		}
	}
}

// 名额按三档:background 最多占一半(limit=4 时最多 2 个在跑),其余排队。
func TestLimiterBackgroundCap(t *testing.T) {
	l := newLimiter(4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 4; i++ {
		go func() { _ = l.acquire(ctx, "background") }()
	}
	// 等到「2 个在跑 + 2 个在排队」都成立再断言。只等 bgInUse==2 不够:另外两个
	// goroutine 可能还没调度到,甚至只交了半个,此时 queued 是 0 或 1,断言随机失败。
	waitFor(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.bgInUse == 2 && len(l.queues[rankBackground]) == 2
	})
	l.mu.Lock()
	bg, queued, inUse := l.bgInUse, len(l.queues[rankBackground]), l.inUse
	l.mu.Unlock()
	if bg != 2 || inUse != 2 || queued != 2 {
		t.Fatalf("background 应最多占一半:在跑 %d 队列 %d 总在用 %d", bg, queued, inUse)
	}
}

// 名额满了之后空出来一个:先给在排队的 critical,background 继续等。
func TestLimiterCriticalFirst(t *testing.T) {
	l := newLimiter(4)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if !l.acquire(ctx, "interactive") {
			t.Fatal("acquire 失败")
		}
	}
	bgDone := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() {
			if l.acquire(ctx, "background") {
				bgDone <- struct{}{}
			}
		}()
	}
	waitFor(t, func() bool { l.mu.Lock(); defer l.mu.Unlock(); return len(l.queues[rankBackground]) == 2 })
	critDone := make(chan struct{})
	go func() { _ = l.acquire(ctx, "critical"); close(critDone) }()
	waitFor(t, func() bool { l.mu.Lock(); defer l.mu.Unlock(); return len(l.queues[rankCritical]) == 1 })
	l.release(rankInteractive)
	<-critDone
	l.mu.Lock()
	stillBg := len(l.queues[rankBackground])
	l.mu.Unlock()
	if stillBg != 2 {
		t.Fatalf("critical 应插到 background 前面,background 还剩 %d", stillBg)
	}
}

func TestRefreshWithinIntervalDoesNotProbe(t *testing.T) {
	e := newEnv(t, nil)
	e.round(0) // 首轮测过全部节点
	e.k.resetCalls()
	e.m.Refresh() // 距上一轮整组盘点还不到 interval:只重排决策,不再发节点探测
	g := e.round(0)
	if len(e.k.calls()) != 0 {
		t.Fatalf("间隔内 refresh 不该探测节点: %v", e.k.calls())
	}
	if g.Status != "ok" || g.LastRoundAt == nil {
		t.Fatalf("%+v", g)
	}
}

func TestOlderProbeResultDoesNotOverwriteNewer(t *testing.T) {
	gr := &groupRT{nodes: map[string]NodeResult{}}
	ok := true
	gr.recordNode("a", NodeResult{OK: &ok, At: 200})
	gr.recordNode("a", NodeResult{OK: &ok, At: 100})
	if got := gr.nodes["a"].At; got != 200 {
		t.Fatalf("旧时间戳结果不应覆盖新结果: %d", got)
	}
	gr.recordNode("a", NodeResult{OK: &ok, At: 300})
	if got := gr.nodes["a"].At; got != 300 {
		t.Fatalf("新结果应覆盖: %d", got)
	}
}
