package traffic

import (
	"fmt"
	"testing"
)

// 三条时间线的边界:正好落在界上的那天不该被处理,差一天才处理。
// (TestMaintain 覆盖了主流程;这里钉的是 off-by-one。)
func TestMaintainBoundaries(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, ck, dir := newStore(t, at("2026-01-01", 12, 0))
	rec := func(day string, hosts int) {
		items := make([]Item, 0, hosts)
		for i := 0; i < hosts; i++ {
			items = append(items, item("c", "n", fmt.Sprintf("%s-h%03d.com", day, i), 1, 0, 1, false))
		}
		if err := s.Record(at(day, 9, 0), Delta{Up: int64(hosts), Conns: int64(hosts), Items: items}); err != nil {
			t.Fatal(err)
		}
	}

	// 小时明细:正好 7 天前(2026-10-21)还在,8 天前(2026-10-20)删
	rec("2026-10-21", 3)
	rec("2026-10-20", 3)
	// 合并(526 提前到 7 天):正好 7 天前(2026-10-21)不合并,8 天前(2026-10-20)合并
	rec("2026-10-21", 400)
	rec("2026-10-20", 400)

	ck.t = now
	if err := s.Maintain(now, 12); err != nil {
		t.Fatal(err)
	}

	if n := hourRows(t, dir, "2026-10-21"); n == 0 {
		t.Error("正好 7 天前的小时明细该保留")
	}
	if n := hourRows(t, dir, "2026-10-20"); n != 0 {
		t.Errorf("8 天前的小时明细该删,实际 %d 行", n)
	}

	// 正好 7 天前:整日访问目标数不变(没合并);8 天前:压到 keepHosts+1
	r28, err := s.DayView("2026-10-21", 5000, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if r28.HostsCount <= keepHosts+1 {
		t.Errorf("正好 7 天前不该合并,访问目标应仍多于 %d,实际 %d", keepHosts+1, r28.HostsCount)
	}
	r27, err := s.DayView("2026-10-20", 5000, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if r27.HostsCount != keepHosts+1 {
		t.Errorf("8 天前该合并成 %d 个,实际 %d", keepHosts+1, r27.HostsCount)
	}
}

// keepMonths 的上下限:<=0 按 12 个月,>36 按 36 个月。
func TestMaintainKeepMonthsClamp(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	for _, c := range []struct {
		in       int
		keep2024 bool // 2024-06-01 是否该留
	}{
		{0, false},  // 按 12 个月
		{-5, false}, // 负数按 12 个月
		{36, true},  // 上限 36 个月
		{99, true},  // 超过上限按 36 个月
	} {
		s, ck, _ := newStore(t, at("2026-01-01", 12, 0))
		if err := s.Record(at("2026-10-01", 9, 0), Delta{Up: 1}); err != nil {
			t.Fatal(err)
		}
		if err := s.Record(at("2024-06-01", 9, 0), Delta{Up: 1}); err != nil {
			t.Fatal(err)
		}
		ck.t = now
		if err := s.Maintain(now, c.in); err != nil {
			t.Fatalf("keepMonths=%d:%v", c.in, err)
		}
		if d, err := s.DayView("2026-10-01", 10, nil, true); err != nil || d.Total.Up == 0 {
			t.Errorf("keepMonths=%d:近期的数据被误删: %+v %v", c.in, d.Total, err)
		}
		old, err := s.DayView("2024-06-01", 10, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		kept := old.Total.Up != 0
		if c.keep2024 && !kept {
			t.Errorf("keepMonths=%d:36 个月档应保留 2024-06-01", c.in)
		}
		if !c.keep2024 && kept {
			t.Errorf("keepMonths=%d:12 个月档应删掉 2024-06-01", c.in)
		}
	}
}
