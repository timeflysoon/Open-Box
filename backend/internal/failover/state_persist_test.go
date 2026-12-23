package failover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeStateStore struct {
	mu         sync.Mutex
	raw        string
	has        bool
	writes     int
	failWrites error
	lastKey    string
}

func (s *fakeStateStore) SettingRaw(key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastKey = key
	return s.raw, s.has, nil
}

func (s *fakeStateStore) PutSettingRaw(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastKey = key
	if s.failWrites != nil {
		return s.failWrites
	}
	s.writes++
	s.raw, s.has = value, true
	return nil
}

func (s *fakeStateStore) seed(raw string) {
	s.mu.Lock()
	s.raw, s.has = raw, true
	s.mu.Unlock()
}

func (s *fakeStateStore) snapshot() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.raw, s.writes
}

type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSink) add(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logSink) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func stateEnv(t *testing.T, store *fakeStateStore, logs *logSink, clk *clock) (*fakeKernel, *Manager) {
	t.Helper()
	k := newKernel()
	if clk == nil {
		clk = &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	}
	opts := Options{Kernel: k, Now: clk.Now, Concurrency: 4}
	if store != nil {
		opts.Store = store
	}
	if logs != nil {
		opts.Logf = logs.add
	}
	m := NewManager(opts)
	m.SetPlan(testPlan())
	return k, m
}

func TestStatePersistRoundTrip(t *testing.T) {
	store := &fakeStateStore{}
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	k, m := stateEnv(t, store, nil, clk)
	m.Step(context.Background())
	m.Wait()
	raw, writes := store.snapshot()
	if writes == 0 || store.lastKey != StateKey {
		t.Fatalf("应写 openbox/failover-state: writes=%d key=%q", writes, store.lastKey)
	}
	var pf persistedFile
	if err := json.Unmarshal([]byte(raw), &pf); err != nil {
		t.Fatalf("落盘 JSON 不合法: %v %s", err, raw)
	}
	pg, ok := pf.Groups["g1"]
	if !ok || pg.LaneID == nil || *pg.LaneID != "L0" || pg.At == nil || pg.LastSwitch != nil || len(pg.LaneOrder) != 3 {
		t.Fatalf("初始状态不对: %+v raw=%s", pg, raw)
	}

	// 主用失败 → 复查 → 切到 b,状态落盘 lastSwitch / laneId=L1
	k.setFail("a")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "b" {
		t.Fatalf("应切到 b: %s", k.selected("G"))
	}
	raw, _ = store.snapshot()
	pf = persistedFile{}
	if err := json.Unmarshal([]byte(raw), &pf); err != nil {
		t.Fatal(err)
	}
	pg = pf.Groups["g1"]
	if pg.LaneID == nil || *pg.LaneID != "L1" || pg.LastSwitch == nil || pg.LastSwitch.To.Ref != "b" || pg.LastSwitch.Reason != "lane-failed" {
		t.Fatalf("切换后落盘状态不对: %+v raw=%s", pg, raw)
	}
	switchAt := pg.LastSwitch.At

	// 重建 Manager(模拟重启):从 openbox/failover-state 恢复关联 / 最近切换 / 时间。
	k2 := newKernel()
	m2 := NewManager(Options{Kernel: k2, Now: clk.Now, Store: store})
	m2.SetPlan(testPlan())
	snap := m2.Snapshot()[0]
	if snap.CurrentLaneID == nil || *snap.CurrentLaneID != "L1" {
		t.Fatalf("应恢复 currentLaneId=L1: %+v", snap)
	}
	if snap.CurrentSince == nil || *snap.CurrentSince != switchAt {
		t.Fatalf("应恢复 currentSince=%d: %+v", switchAt, snap)
	}
	if snap.LastSwitch == nil || snap.LastSwitch.To.Ref != "b" || snap.LastSwitch.At != switchAt {
		t.Fatalf("应恢复 lastSwitch: %+v", snap.LastSwitch)
	}
	if snap.Reorder != nil {
		t.Fatalf("顺序未变不该有待办: %+v", snap.Reorder)
	}
	// 健康要重新测过才动手:恢复的只是关联提示
	if snap.Lanes["L0"].Health != "unknown" || snap.Status != "pending" {
		t.Fatalf("恢复后健康应为 unknown / pending: %+v", snap)
	}
	// 启动时重新持久化同样内容(去掉可能由旧版本写进来的多余组)以外,不应无故重复写
	_, writesBefore := store.snapshot()
	m2.SetPlan(testPlan())
	if _, writesAfter := store.snapshot(); writesAfter != writesBefore {
		t.Fatalf("状态没变不应重复落盘: %d -> %d", writesBefore, writesAfter)
	}
}

func TestStatePersistRestoreOrderStates(t *testing.T) {
	now := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
	clk := &clock{t: now}

	// 老记录没有 laneOrder:记一次 order-unknown 校正待办
	store := &fakeStateStore{}
	store.seed(`{"groups":{"g1":{"laneId":"L1","at":123456,"lastSwitch":null,"laneOrder":null,"reorder":null}}}`)
	m := NewManager(Options{Kernel: newKernel(), Now: clk.Now, Store: store})
	m.SetPlan(testPlan())
	snap := m.Snapshot()[0]
	if snap.Reorder == nil || snap.Reorder.Reason != "order-unknown" || snap.Reorder.Evaluated || snap.Reorder.Since != now.UnixMilli() {
		t.Fatalf("应记 order-unknown: %+v", snap.Reorder)
	}
	if snap.CurrentLaneID == nil || *snap.CurrentLaneID != "L1" || snap.CurrentSince == nil || *snap.CurrentSince != 123456 {
		t.Fatalf("应恢复 saved laneId/at: %+v", snap)
	}

	// 落盘顺序与当前计划不同:priority-changed 重新开始
	store2 := &fakeStateStore{}
	store2.seed(`{"groups":{"g1":{"laneId":"L1","at":1,"lastSwitch":null,"laneOrder":["L2","L1","L0"],"reorder":{"since":1,"reason":"priority-changed","evaluated":true}}}}`)
	logs := &logSink{}
	m2 := NewManager(Options{Kernel: newKernel(), Now: clk.Now, Store: store2, Logf: logs.add})
	m2.SetPlan(testPlan())
	r := m2.Snapshot()[0].Reorder
	if r == nil || r.Reason != "priority-changed" || r.Evaluated || r.Since != now.UnixMilli() {
		t.Fatalf("顺序变化应重置 priority-changed 待办: %+v", r)
	}
	if !strings.Contains(logs.text(), "页签顺序从 L2/L1/L0 改成 L0/L1/L2") {
		t.Fatalf("应记页签顺序变化日志: %s", logs.text())
	}

	// 顺序一致:带过来的待办原样恢复(evaluated 保留)
	store3 := &fakeStateStore{}
	store3.seed(`{"groups":{"g1":{"laneId":"L1","at":2,"lastSwitch":null,"laneOrder":["L0","L1","L2"],"reorder":{"since":111,"reason":"priority-changed","evaluated":true}}}}`)
	m3 := NewManager(Options{Kernel: newKernel(), Now: clk.Now, Store: store3})
	m3.SetPlan(testPlan())
	r3 := m3.Snapshot()[0].Reorder
	if r3 == nil || r3.Since != 111 || !r3.Evaluated || r3.Reason != "priority-changed" {
		t.Fatalf("应原样恢复已带过来的待办: %+v", r3)
	}
}

func TestStatePersistSkipsDerivedAndRemovesMissing(t *testing.T) {
	store := &fakeStateStore{}
	store.seed(`{"groups":{"g1":{"laneId":"L0","at":1,"lastSwitch":null,"laneOrder":["L0","L1","L2"],"reorder":null},"uf:derived":{"laneId":"X","at":2,"lastSwitch":null,"laneOrder":["X"],"reorder":null},"gone":{"laneId":"Z","at":3,"lastSwitch":null,"laneOrder":["Z"],"reorder":null}}}`)
	clk := &clock{t: time.Unix(1000, 0)}
	m := NewManager(Options{Kernel: newKernel(), Now: clk.Now, Store: store})
	m.SetPlan(testPlan())
	raw, _ := store.snapshot()
	var pf persistedFile
	if err := json.Unmarshal([]byte(raw), &pf); err != nil {
		t.Fatal(err)
	}
	if _, ok := pf.Groups["g1"]; !ok || len(pf.Groups) != 1 {
		t.Fatalf("应只保留当前计划里的组并清理孤儿 / 派生状态: %s", raw)
	}

	// 计划里即使包含派生组,也不落派生组状态
	p := testPlan()
	p = append(p, Group{ID: "uf:g1", Tag: "__uf:derived", Derived: true, RejectTag: "__fo:reject",
		Settings: Settings{IntervalMs: 60000},
		Lanes:    []Lane{{ID: "L0", Index: 0, Mode: "single", Ref: sp("x"), Valid: []string{"x"}, Members: []string{"x"}}}})
	m.SetPlan(p)
	raw, _ = store.snapshot()
	if strings.Contains(raw, "uf:g1") {
		t.Fatalf("派生组状态不应落盘: %s", raw)
	}

	// 移除全部组:旧状态全部清干净
	m.SetPlan(Plan{})
	raw, _ = store.snapshot()
	if raw != `{"groups":{}}` {
		t.Fatalf("空计划应把旧组状态全部清掉: %s", raw)
	}
	if len(m.Snapshot()) != 0 {
		t.Fatal("空计划后不应有运行时组残留")
	}
}

func TestStatePersistWriteFailureAndDirtyGuard(t *testing.T) {
	store := &fakeStateStore{failWrites: errors.New("disk full")}
	logs := &logSink{}
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	k, m := stateEnv(t, store, logs, clk)
	if !strings.Contains(logs.text(), "[failover] 状态写不进去:disk full") {
		t.Fatalf("写失败应只记日志: %s", logs.text())
	}
	// 写存储失败不阻断调度 / 切换
	m.Step(context.Background())
	m.Wait()
	if g := m.Snapshot()[0]; g.Status != "ok" || g.CurrentLaneID == nil || *g.CurrentLaneID != "L0" {
		t.Fatalf("状态写失败不应影响调度: %+v", g)
	}

	store.mu.Lock()
	store.failWrites = nil
	store.mu.Unlock()
	clk.Add(60 * time.Second)
	m.Step(context.Background()) // 下一轮:健康正常、状态不变,此时才成功落盘一次
	m.Wait()
	raw1, writes1 := store.snapshot()
	if writes1 != 1 {
		t.Fatalf("恢复写入后第一次应落盘: writes=%d raw=%s", writes1, raw1)
	}
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	_, writes2 := store.snapshot()
	if writes2 != writes1 {
		t.Fatalf("状态没变不应重复写盘: %d -> %d", writes1, writes2)
	}
	// 切换改变状态后才再写
	k.setFail("a")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait()
	raw3, writes3 := store.snapshot()
	if writes3 <= writes2 || !strings.Contains(raw3, `"laneId":"L1"`) {
		t.Fatalf("切换后应落盘新状态: writes=%d -> %d raw=%s", writes2, writes3, raw3)
	}
}
