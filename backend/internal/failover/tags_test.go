package failover

import "testing"

func tagsPlan() Plan {
	return Plan{{
		ID: "g1", Tag: "G", RejectTag: "__fo:reject",
		Settings: Settings{IntervalMs: 60000, TimeoutMs: 2000, TestURL: "http://t.test/204"},
		Lanes: []Lane{
			{ID: "L0", Index: 0, Mode: "single", Ref: sp("a"), Valid: []string{"a"}, Members: []string{"a"}},
			{ID: "L1", Index: 1, Mode: "urltest", Ref: sp("__fo:g1:L1"), SubTag: sp("__fo:g1:L1"), Valid: []string{"b", "c"}, Members: []string{"b", "c"}},
			{ID: "L2", Index: 2, Mode: "selector", Ref: sp("__fo:g1:L2"), SubTag: sp("__fo:g1:L2"), Valid: []string{"d", "e"}, Members: []string{"d", "e"}},
		},
	}}
}

func TestInternalTagClassification(t *testing.T) {
	cases := []struct {
		tag          string
		reserved     bool
		failoverLane bool
	}{
		{"__fo:g1:L1", true, true},
		{"__fo:g1:L1~", true, true},
		{"__fo:reject", true, false},
		{"__fo:g1", true, false},
		{"__fo:", true, false},
		{"__fo:g1:", true, false},
		{"__fo::L1", true, false},
		{" __fo:g1:L1", false, false},
		{"__fo:g1:L1 ", true, false},
		{"__uf:block", true, false},
		{"__uf:private", true, false},
		{"__ob:internal", true, false},
		{"G", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		if got := IsReservedInternalTag(c.tag); got != c.reserved {
			t.Errorf("IsReservedInternalTag(%q)=%v want %v", c.tag, got, c.reserved)
		}
		if got := IsFailoverLaneTag(c.tag); got != c.failoverLane {
			t.Errorf("IsFailoverLaneTag(%q)=%v want %v", c.tag, got, c.failoverLane)
		}
	}
}

func TestInternalSwitchForbidden(t *testing.T) {
	m := NewManager(Options{Kernel: &noopKernel{}})
	m.SetPlan(tagsPlan())
	manual := func(tag string) bool { return m.IsManualLane(tag) }

	cases := []struct {
		method string
		tag    string
		want   bool
	}{
		{"PUT", "__fo:g1:L2", false}, // 手动 selector 页签:放行
		{"PUT", "__fo:g1:L1", true},  // 自动 urltest 页签:拒绝
		{"PUT", "__fo:reject", true},
		{"PUT", "__fo:unknown:L9", true},
		{"PUT", "__uf:block", true},
		{"PUT", "__uf:private", true},
		{"PUT", "__ob:anything", true},
		{"PUT", "G", false}, // 普通组 / 父组:放行
		{"PUT", "a", false},
		{"GET", "__fo:g1:L1", false},
		{"GET", "__uf:block", false},
		{"POST", "__ob:x", false},
		{"put", "__uf:block", true}, // 方法大小写不敏感
	}
	for _, c := range cases {
		if got := InternalSwitchForbidden(c.method, c.tag, manual); got != c.want {
			t.Errorf("InternalSwitchForbidden(%s,%q)=%v want %v", c.method, c.tag, got, c.want)
		}
	}
	// 回调为空时按上游语义:合法故障转移页签标签放行,其余内部 tag 仍拒绝。
	if InternalSwitchForbidden("PUT", "__fo:g1:L1", nil) {
		t.Fatal("按上游语义合法故障转移页签标签在回调为空时放行")
	}
	if !InternalSwitchForbidden("PUT", "__fo:reject", nil) || !InternalSwitchForbidden("PUT", "__uf:x", nil) {
		t.Fatal("非页签内部 tag 必须拒绝")
	}
}

func TestManagerIsManualLane(t *testing.T) {
	m := NewManager(Options{Kernel: &noopKernel{}})
	m.SetPlan(tagsPlan())
	for tag, want := range map[string]bool{
		"__fo:g1:L2": true,
		"__fo:g1:L1": false,
		"__fo:g1:L0": false,
		"a":          false,
		"":           false,
	} {
		if got := m.IsManualLane(tag); got != want {
			t.Errorf("IsManualLane(%q)=%v want %v", tag, got, want)
		}
	}
}

func TestGroupContainsAnyTag(t *testing.T) {
	g := tagsPlan()[0]
	for _, tag := range []string{"G", "__fo:reject", "a", "__fo:g1:L1", "__fo:g1:L2", "c", "d"} {
		if !GroupContainsAnyTag(g, []string{"nope", tag}) {
			t.Errorf("tag %q 应命中组", tag)
		}
	}
	if GroupContainsAnyTag(g, []string{"nope", ""}) {
		t.Fatal("无关 tag 不应命中")
	}
	if GroupContainsAnyTag(g, nil) {
		t.Fatal("空 tags 不应命中")
	}
	// 派生组带 sourceGroupId 时按源组匹配
	d := Group{ID: "uf:g1", Tag: "__uf:x", Derived: true, SourceGroupID: "g1"}
	if !GroupContainsAnyTag(d, []string{"g1"}) {
		t.Fatal("派生组应按 sourceGroupId 命中")
	}
}

func TestManualLaneInPlanSkipsDerivedGroups(t *testing.T) {
	plan := tagsPlan()
	derived := Group{ID: "uf:g2", Tag: "__uf:derived", Derived: true, Lanes: []Lane{
		{ID: "L0", Mode: "selector", Ref: sp("__fo:uf:g2:L0"), SubTag: sp("__fo:uf:g2:L0"), Valid: []string{"a", "b"}},
	}}
	plan = append(plan, derived)
	if !ManualLaneInPlan(plan, "__fo:g1:L2") {
		t.Fatal("普通组手动 selector 页签应识别")
	}
	if ManualLaneInPlan(plan, "__fo:g1:L1") {
		t.Fatal("自动 urltest 页签不算手动页签")
	}
	if ManualLaneInPlan(plan, "__fo:uf:g2:L0") {
		t.Fatal("派生组的手动页签不应放行")
	}
	m := NewManager(Options{Kernel: &noopKernel{}})
	m.SetPlan(plan)
	if m.IsManualLane("__fo:uf:g2:L0") {
		t.Fatal("Manager.IsManualLane 应跳过派生组")
	}
}
