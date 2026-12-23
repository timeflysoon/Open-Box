package failover

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestLaneTargetResolutionHelpers(t *testing.T) {
	proxies := map[string]ProxyState{
		"G":           {Now: "a", All: []string{"a", "sub", "__fo:reject"}},
		"a":           {},
		"sub":         {Now: "c2", All: []string{"c1", "c2"}},
		"reject":      {},
		"__fo:reject": {},
	}
	single := Lane{ID: "L0", Mode: "single", Ref: sp("a"), Valid: []string{"a"}}
	selector := Lane{ID: "L1", Mode: "selector", Ref: sp("sub"), SubTag: sp("sub"), Valid: []string{"c1", "c2"}}
	urltest := Lane{ID: "L2", Mode: "urltest", Ref: sp("sub"), SubTag: sp("sub"), Valid: []string{"c1", "c2"}}
	empty := Lane{ID: "L3", Mode: "empty"}

	if got := laneTargetRef(single); got != "a" {
		t.Fatalf("single target=%q", got)
	}
	if got := laneTargetRef(selector); got != "sub" {
		t.Fatalf("selector target=%q", got)
	}
	if got := laneTargetRef(urltest); got != "sub" {
		t.Fatalf("urltest target=%q", got)
	}
	if got := laneTargetRef(empty); got != "" {
		t.Fatalf("empty target=%q", got)
	}
	if got := laneNow(single, proxies); got != "a" {
		t.Fatalf("single now=%q", got)
	}
	if got := laneNow(selector, proxies); got != "c2" {
		t.Fatalf("selector now 应读 subTag.now=%q", got)
	}
	if got := laneNow(urltest, proxies); got != "c2" {
		t.Fatalf("urltest now=%q", got)
	}
	if got := laneNow(empty, proxies); got != "" {
		t.Fatalf("empty now=%q", got)
	}

	okTrue, okFalse, reason := true, false, "timeout"
	nodes := map[string]NodeResult{
		"c1": {OK: &okFalse, Reason: &reason},
		"c2": {OK: &okTrue},
	}
	if got := firstPassingNode(urltest, nodes); got != "c2" {
		t.Fatalf("firstPassingNode=%q", got)
	}
	nodes["c1"] = NodeResult{} // 未知不算通过
	if got := firstPassingNode(urltest, nodes); got != "c2" {
		t.Fatalf("未知跳过,firstPassingNode=%q", got)
	}
	delete(nodes, "c2")
	if got := firstPassingNode(urltest, nodes); got != "" {
		t.Fatalf("无通过节点应空: %q", got)
	}

	if isInternalTargetRef("a") || !isInternalTargetRef("__fo:g:l") || !isInternalTargetRef("__uf:x") {
		t.Fatal("内部前缀判断不对")
	}
}

func TestPlanValidationLogicalTargets(t *testing.T) {
	now := time.Unix(1000, 0)
	baseProxies := func() map[string]ProxyState {
		return map[string]ProxyState{
			"G":      {Now: "a", All: []string{"a", "sub", "reject"}},
			"a":      {},
			"sub":    {Now: "c1", All: []string{"c1", "c2"}},
			"reject": {},
			"c1":     {},
			"c2":     {},
		}
	}
	goodGroup := func() Group {
		return Group{
			ID: "g1", Tag: "G", RejectTag: "reject",
			Settings: Settings{IntervalMs: 60000, TimeoutMs: 1000, TestURL: "http://t.test/204"},
			Lanes: []Lane{
				{ID: "L0", Index: 0, Mode: "single", Ref: sp("a"), Valid: []string{"a"}, Members: []string{"a"}},
				{ID: "L1", Index: 1, Mode: "urltest", Ref: sp("sub"), SubTag: sp("sub"), Valid: []string{"c1", "c2"}, Members: []string{"c1", "c2"}},
				{ID: "L2", Index: 2, Mode: "empty"},
			},
		}
	}
	gr := func(g Group) *groupRT {
		return &groupRT{g: g, lanes: map[string]*laneRT{}, nodes: map[string]NodeResult{}}
	}

	if p, skip := gr(goodGroup()).plan(baseProxies(), now); skip != "" || len(p.probes) != 3 {
		t.Fatalf("合法计划不应 skip: skip=%q probes=%d", skip, len(p.probes))
	}

	// 父组缺失 → parent-missing
	pm := baseProxies()
	delete(pm, "G")
	if _, skip := gr(goodGroup()).plan(pm, now); skip != "parent-missing" {
		t.Fatalf("父组缺失应 parent-missing: %q", skip)
	}

	cases := []struct {
		name string
		mut  func(g *Group, p map[string]ProxyState)
	}{
		{"single 缺 ref", func(g *Group, p map[string]ProxyState) { g.Lanes[0].Ref = nil }},
		{"single ref 不在父组成员", func(g *Group, p map[string]ProxyState) { g.Lanes[0].Ref = sp("zzz") }},
		{"single ref 对应 proxy 缺失", func(g *Group, p map[string]ProxyState) { delete(p, "a") }},
		{"urltest 缺 subTag", func(g *Group, p map[string]ProxyState) { g.Lanes[1].SubTag = nil }},
		{"urltest subTag 不在父组成员", func(g *Group, p map[string]ProxyState) { g.Lanes[1].SubTag = sp("subx"); g.Lanes[1].Ref = sp("subx") }},
		{"urltest subTag 对应 proxy 缺失", func(g *Group, p map[string]ProxyState) { delete(p, "sub") }},
		{"selector 缺 subTag", func(g *Group, p map[string]ProxyState) {
			g.Lanes[1] = Lane{ID: "L1", Index: 1, Mode: "selector", Ref: sp("sub"), Valid: []string{"c1", "c2"}}
			g.Lanes[1].SubTag = nil
		}},
		{"reject 不在父组成员", func(g *Group, p map[string]ProxyState) { g.RejectTag = "reject2" }},
		{"reject 对应 proxy 缺失", func(g *Group, p map[string]ProxyState) { delete(p, "reject") }},
	}
	for _, c := range cases {
		g := goodGroup()
		p := baseProxies()
		c.mut(&g, p)
		if _, skip := gr(g).plan(p, now); skip != "kernel-mismatch" {
			t.Errorf("%s: 应 kernel-mismatch,实际 %q", c.name, skip)
		}
	}
}

func TestPlanWithNilRefDoesNotPanicInDecide(t *testing.T) {
	// 即使绕过 plan 校验直接进 decide,缺 ref 的坏页签也不能 panic,更不能被当成可切换目标。
	g := Group{ID: "g1", Tag: "G", RejectTag: "reject", Lanes: []Lane{
		{ID: "L0", Index: 0, Mode: "single", Ref: nil, Valid: []string{"a"}},
	}}
	gr := &groupRT{g: g, lanes: map[string]*laneRT{
		"L0": {health: "up", nodes: map[string]NodeResult{}},
	}, nodes: map[string]NodeResult{}}
	d := gr.decide("zzz", false, time.Unix(1000, 0))
	if d == nil || d.toRef != "reject" {
		t.Fatalf("缺 ref 页签应被跳过并走兜底拒绝: %+v", d)
	}
}

func TestManualSelectorLaneUsesKernelSelectedNode(t *testing.T) {
	k := newKernel()
	k.all = map[string][]string{
		"G":           {"__fo:g1:man", "b", "reject"},
		"__fo:g1:man": {"m1", "m2"},
	}
	k.sel = map[string]string{"G": "__fo:g1:man", "__fo:g1:man": "m2"}
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	m := NewManager(Options{Kernel: k, Now: clk.Now, Concurrency: 4})
	m.SetPlan(Plan{{
		ID: "g1", Tag: "G", RejectTag: "reject",
		Settings: Settings{IntervalMs: 60000, TimeoutMs: 1000, TestURL: "http://t.test/204"},
		Lanes: []Lane{
			{ID: "L0", Index: 0, Mode: "selector", Ref: sp("__fo:g1:man"), SubTag: sp("__fo:g1:man"), Valid: []string{"m1", "m2"}, Members: []string{"m1", "m2"}},
			{ID: "L1", Index: 1, Mode: "single", Ref: sp("b"), Valid: []string{"b"}, Members: []string{"b"}},
		},
	}})
	m.Step(context.Background())
	m.Wait()
	snap := m.Snapshot()[0]
	l0 := snap.Lanes["L0"]
	if l0.Health != "up" || l0.KernelNow == nil || *l0.KernelNow != "m2" || l0.Confirmed == nil || !*l0.Confirmed {
		t.Fatalf("手动页签应读用户选中的 m2: %+v", l0)
	}
	if len(k.selects) != 0 || k.selected("G") != "__fo:g1:man" {
		t.Fatalf("健康时不该乱切: selects=%v G=%s", k.selects, k.selected("G"))
	}

	// 用户选中的 m2 坏了而 m1 正常:手动页签按内核实际选中的 m2 判定失败,
	// 不能因为 m1 通过就认为整个页签可用。
	k.setFail("m2")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	if g := m.Snapshot()[0]; !g.RecheckPending || g.Lanes["L0"].Health != "down" {
		t.Fatalf("m2 失败后页签应 down 并进入复查: %+v", g.Lanes["L0"])
	}
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "b" {
		t.Fatalf("手动页签选中的 m2 复查仍失败应切到备用 b: %s selects=%v", k.selected("G"), k.selects)
	}
	if g := m.Snapshot()[0]; g.LastSwitch == nil || g.LastSwitch.Reason != "lane-failed" || g.LastSwitch.To.Ref != "b" {
		t.Fatalf("%+v", g.LastSwitch)
	}
}

func TestOrphanInternalGroupsIgnoredByPlan(t *testing.T) {
	e := newEnv(t, nil)
	// 内核里多了孤儿 __fo: / __uf: 组(不在已部署计划里):不影响判定,也不误切。
	e.k.mu.Lock()
	e.k.all["__fo:orphan:l"] = []string{"x", "y"}
	e.k.sel["__fo:orphan:l"] = "x"
	e.k.all["__fo:orphan:l2"] = []string{"x", "y"}
	e.k.sel["__fo:orphan:l2"] = "x"
	e.k.all["__fo:reject"] = []string{}
	e.k.sel["__fo:reject"] = ""
	e.k.mu.Unlock()
	g := e.round(0)
	if g.Status != "ok" || len(e.k.selects) != 0 {
		t.Fatalf("孤儿内部组不应干扰计划: %+v selects=%v", g, e.k.selects)
	}
}

func TestParsePlanDerivedFields(t *testing.T) {
	raw := `[{"id":"uf:g1","tag":"__uf:derived","derived":true,"sourceGroupId":"g1","rejectTag":"__fo:reject","settings":{"intervalMs":60000},"lanes":[{"id":"L0","index":0,"mode":"single","ref":"a","valid":["a"],"members":["a"]}]}]`
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	p, err := ParsePlan(v)
	if err != nil || len(p) != 1 {
		t.Fatalf("%v %+v", err, p)
	}
	if !p[0].Derived || p[0].SourceGroupID != "g1" || p[0].ID != "uf:g1" {
		t.Fatalf("派生组字段未保留: %+v", p[0])
	}
}

func TestMihomoLogicalRejectAliasResolvesToREJECT(t *testing.T) {
	now := time.Unix(1000, 0)
	proxies := map[string]ProxyState{
		"G":         {Now: "P0-1B-BAD", All: []string{"P0-1B-BAD", "JP01", "REJECT"}},
		"P0-1B-BAD": {},
		"JP01":      {},
		"REJECT":    {},
	}
	g := Group{
		ID: "g1", Tag: "G", RejectTag: "拒绝", // core 计划里是面板内置组名,mihomo 配置里实际成员叫 REJECT
		Settings: Settings{IntervalMs: 60000, TimeoutMs: 1000, TestURL: "http://t.test/204"},
		Lanes: []Lane{
			{ID: "L0", Index: 0, Mode: "single", Ref: sp("P0-1B-BAD"), Valid: []string{"P0-1B-BAD"}},
			{ID: "L1", Index: 1, Mode: "single", Ref: sp("JP01"), Valid: []string{"JP01"}},
		},
	}
	gr := &groupRT{g: g, lanes: map[string]*laneRT{
		"L0": {health: "down", nodes: map[string]NodeResult{}},
		"L1": {health: "up", nodes: map[string]NodeResult{}},
	}, nodes: map[string]NodeResult{}, status: "pending", curLane: "L0"}
	plan, skip := gr.plan(proxies, now)
	if skip != "" || len(plan.probes) != 2 {
		t.Fatalf("mihomo 拒绝别名应通过 plan 校验: skip=%q probes=%d", skip, len(plan.probes))
	}
	if gr.rejectRef != "REJECT" {
		t.Fatalf("应解析到 mihomo 实际拒绝出站 REJECT: %q", gr.rejectRef)
	}
	// 全部失败时目标应是 REJECT(不是不存在的「拒绝」)
	proxies["G"] = ProxyState{Now: "P0-1B-BAD", All: []string{"P0-1B-BAD", "JP01", "REJECT"}}
	gr.lanes["L1"].health = "down"
	dec := gr.decide("P0-1B-BAD", true, now)
	if dec == nil || dec.toRef != "REJECT" || dec.reason != "all-failed" {
		t.Fatalf("全失败应切到 REJECT: %+v", dec)
	}
	proxies["G"] = ProxyState{Now: "REJECT", All: []string{"P0-1B-BAD", "JP01", "REJECT"}}
	if cur := gr.laneForNow("REJECT"); cur != nil {
		t.Fatalf("REJECT 不应被当成页签: %+v", cur)
	}
	gr.lanes["L1"].health = "up"
	proxies["G"] = ProxyState{Now: "REJECT", All: []string{"P0-1B-BAD", "JP01", "REJECT"}}
	dec2 := gr.decide("REJECT", true, now)
	if dec2 == nil || dec2.reason != "recovered" || dec2.toRef != "JP01" {
		t.Fatalf("拒绝状态恢复应切回可用页签: %+v", dec2)
	}
	// 计划 rejectTag 不在父成员且没有任何别名 -> kernel-mismatch
	proxies["G"] = ProxyState{Now: "P0-1B-BAD", All: []string{"P0-1B-BAD", "JP01"}}
	if _, skip := (&groupRT{g: g}).plan(proxies, now); skip != "kernel-mismatch" {
		t.Fatalf("没有可用拒绝目标应 kernel-mismatch: %q", skip)
	}
}
