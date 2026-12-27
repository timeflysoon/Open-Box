package traffic

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

func recordHosts(t *testing.T, s *Store, day string, hour, hosts int) int64 {
	t.Helper()
	items := make([]Item, 0, hosts)
	var sum int64
	for i := 0; i < hosts; i++ {
		up := int64(i + 1)
		sum += up
		items = append(items, item("c", "n", fmt.Sprintf("%s-h%03d.example", day, i), up, 0, 1, false))
	}
	now := at(day, hour, 0)
	if err := s.Record(now, Delta{Up: sum, Conns: int64(hosts), Items: items}); err != nil {
		t.Fatal(err)
	}
	return sum
}

func hostRow(t *testing.T, s *Store, day, key string) Counter {
	t.Helper()
	var c Counter
	err := s.exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT up, down, conns FROM traffic_daily WHERE day=? AND kind='host' AND key=?`, day, key).Scan(&c.Up, &c.Down, &c.Conns)
	})
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return c
}

func hostCount(t *testing.T, s *Store, day string) int {
	t.Helper()
	var n int
	if err := s.exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT COUNT(*) FROM traffic_daily WHERE day=? AND kind='host'`, day).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFoldAfterSevenDaysAndOtherKey(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, ck, dir := newStore(t, at("2026-01-01", 12, 0))
	_ = ck
	sum22 := recordHosts(t, s, "2026-10-22", 9, 305) // 7 天内的小时桶应折叠；整日桶不折
	recordHosts(t, s, "2026-10-21", 9, 305)          // 正好 7 天前：小时桶折，整日桶不折
	recordHosts(t, s, "2026-10-20", 9, 305)          // 8 天前：整日桶折
	if OtherLabel != "~other" || CollapseAfterDays != 7 || CollapseKeepHosts != 300 || HourlyCollapseKeepHosts != 100 {
		t.Fatalf("常量偏离 526: other=%q days=%d keep=%d hourly=%d", OtherLabel, CollapseAfterDays, CollapseKeepHosts, HourlyCollapseKeepHosts)
	}

	buckets, err := s.UncollapsedBuckets(now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, b := range buckets {
		got[b] = true
	}
	for _, want := range []string{"2026-10-22@09", "2026-10-21@09", "2026-10-20"} {
		if !got[want] {
			t.Errorf("待折叠桶缺 %s，实际 %v", want, buckets)
		}
	}
	for _, unwanted := range []string{"2026-10-22", "2026-10-21", "2026-10-20@09"} {
		if got[unwanted] {
			t.Errorf("不该折叠的桶 %s 出现在 %v", unwanted, buckets)
		}
	}

	changed, err := s.CollapseBucket("2026-10-22@09")
	if err != nil || !changed {
		t.Fatalf("折叠小时桶失败: changed=%v err=%v", changed, err)
	}
	if n := hostCount(t, s, "2026-10-22@09"); n != HourlyCollapseKeepHosts+1 {
		t.Fatalf("小时后桶应保留 %d 行，实际 %d", HourlyCollapseKeepHosts+1, n)
	}
	other := hostRow(t, s, "2026-10-22@09", OtherLabel)
	if other.Up == 0 {
		t.Fatal("折叠后 ~other 行没有流量")
	}
	var total int64
	if err := s.exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT COALESCE(SUM(up),0) FROM traffic_daily WHERE day=? AND kind='host'`, "2026-10-22@09").Scan(&total)
	}); err != nil {
		t.Fatal(err)
	}
	if total != sum22 {
		t.Fatalf("小时后桶折叠改变合计: %d -> %d", sum22, total)
	}
	// 已折叠桶再次扫描不应重复计入；再次折叠幂等。
	if buckets, err = s.UncollapsedBuckets(now); err != nil {
		t.Fatal(err)
	}
	for _, b := range buckets {
		if b == "2026-10-22@09" {
			t.Fatal("已折叠桶仍被列为待折叠")
		}
	}
	if changed, err = s.CollapseBucket("2026-10-22@09"); err != nil || changed {
		t.Fatalf("重复折叠应幂等: changed=%v err=%v", changed, err)
	}

	// Maintain 全量路径：删 8 天前小时行、折 8 天前整日桶，7 天内整日桶保持原样。
	if err := s.Maintain(now, 12); err != nil {
		t.Fatal(err)
	}
	if n := hostCount(t, s, "2026-10-20"); n != keepHosts+1 {
		t.Errorf("8 天前整日桶应折叠成 %d 行，实际 %d", keepHosts+1, n)
	}
	if n := hostCount(t, s, "2026-10-22"); n != 305 {
		t.Errorf("7 天内整日桶不该折叠，实际 %d 行", n)
	}
	if n := hourRows(t, dir, "2026-10-20"); n != 0 {
		t.Errorf("8 天前小时明细该删，实际 %d 行", n)
	}
	if n := hostCount(t, s, "2026-10-22@09"); n != HourlyCollapseKeepHosts+1 {
		t.Errorf("Maintain 后小时桶应保持折叠，实际 %d 行", n)
	}
	// 10-21 正好 7 天前的整日桶不折。
	if n := hostCount(t, s, "2026-10-21"); n != 305 {
		t.Errorf("正好 7 天前的整日桶不该折叠，实际 %d 行", n)
	}
}

func TestLegacyOtherLabelMigratesToTildeOther(t *testing.T) {
	s, _, _ := newStore(t, at("2026-01-01", 12, 0))
	if err := s.exec(func(db *sql.DB) error {
		if _, err := db.Exec(`INSERT INTO traffic_daily(day,kind,key,up,down,conns) VALUES
			('2026-10-20','host','其他',7,8,2),
			('2026-10-20','host','~other',3,4,1)`); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CollapseBucket("2026-10-20"); err != nil {
		t.Fatal(err)
	}
	got := hostRow(t, s, "2026-10-20", OtherLabel)
	if got != (Counter{Up: 10, Down: 12, Conns: 3}) {
		t.Fatalf("旧「其他」未合并到 ~other: %+v", got)
	}
	if legacy := hostRow(t, s, "2026-10-20", legacyOtherLabel); legacy != (Counter{}) {
		t.Fatalf("旧键仍存在: %+v", legacy)
	}
}

func TestCollectorFoldQueueOnePerFlush(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, _, _ := newStore(t, at("2026-01-01", 12, 0))
	recordHosts(t, s, "2026-10-19", 9, 305)
	recordHosts(t, s, "2026-10-20", 9, 305)
	c := &Collector{Store: s, Now: func() time.Time { return now }}
	c.pruneIfDue(now)
	if len(c.collapseQueue) != 2 || c.collapseQueue[0] != "2026-10-19" || c.collapseQueue[1] != "2026-10-20" {
		t.Fatalf("首次 prune 应入队两个整日桶: %v", c.collapseQueue)
	}
	c.collapseOne()
	if n := hostCount(t, s, "2026-10-19"); n != keepHosts+1 {
		t.Errorf("第一轮应只折 10-19，行数 %d", n)
	}
	if n := hostCount(t, s, "2026-10-20"); n != 305 {
		t.Errorf("第一轮不应提前折 10-20，行数 %d", n)
	}
	if len(c.collapseQueue) != 1 || c.collapseQueue[0] != "2026-10-20" {
		t.Fatalf("队列应剩 10-20: %v", c.collapseQueue)
	}
	c.collapseOne()
	if n := hostCount(t, s, "2026-10-20"); n != keepHosts+1 {
		t.Errorf("第二轮应折 10-20，行数 %d", n)
	}
	if len(c.collapseQueue) != 0 {
		t.Fatalf("队列应清空: %v", c.collapseQueue)
	}
}

func TestCollectorCollapseHourlyThenDailySameFlush(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, _, _ := newStore(t, at("2026-01-01", 12, 0))
	recordHosts(t, s, "2026-10-26", 9, 105)
	recordHosts(t, s, "2026-10-20", 9, 305)
	c := &Collector{Store: s, Now: func() time.Time { return now }}
	c.pruneIfDue(now)
	if len(c.collapseQueue) != 2 || c.collapseQueue[0] != "2026-10-26@09" || c.collapseQueue[1] != "2026-10-20" {
		t.Fatalf("队列表述与 526 不一致: %v", c.collapseQueue)
	}
	// 526 collapseOne：小时桶成功后继续下一个候选，遇到整日桶成功后结束本轮。
	c.collapseOne()
	if n := hostCount(t, s, "2026-10-26@09"); n != HourlyCollapseKeepHosts+1 {
		t.Errorf("同轮应先折小时桶保持 101 行，实际 %d", n)
	}
	if n := hostCount(t, s, "2026-10-20"); n != keepHosts+1 {
		t.Errorf("同轮小时桶后应继续折整日桶成 301 行，实际 %d", n)
	}
	if len(c.collapseQueue) != 0 {
		t.Fatalf("队列应清空: %v", c.collapseQueue)
	}
}

func TestCollectorCollapseStopsAfterDaily(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, _, _ := newStore(t, at("2026-01-01", 12, 0))
	recordHosts(t, s, "2026-10-19", 9, 305)
	recordHosts(t, s, "2026-10-20", 9, 305)
	c := &Collector{Store: s, Now: func() time.Time { return now }}
	c.pruneIfDue(now)
	c.collapseOne()
	if n := hostCount(t, s, "2026-10-19"); n != keepHosts+1 {
		t.Errorf("第一轮应折 10-19，行数 %d", n)
	}
	if n := hostCount(t, s, "2026-10-20"); n != 305 {
		t.Errorf("整日桶成功后本轮应停止，10-20 行数 %d", n)
	}
	if len(c.collapseQueue) != 1 || c.collapseQueue[0] != "2026-10-20" {
		t.Fatalf("队列应剩 10-20: %v", c.collapseQueue)
	}
}

func TestCollectorCollapseFailureRetriesAndDrops(t *testing.T) {
	s, _, _ := newStore(t, at("2026-01-01", 12, 0))
	var errs []string
	c := &Collector{Store: s, OnError: func(e error) { errs = append(errs, e.Error()) }}
	c.collapseQueue = []string{"2026-10-20"}
	if err := s.exec(func(db *sql.DB) error {
		_, err := db.Exec(`DROP TABLE traffic_daily`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// 526 失败时把桶移回队尾，attempt>3 才丢弃并清计数；整日桶失败后结束本轮。
	for i := 1; i <= 4; i++ {
		c.collapseOne()
		if len(c.collapseQueue) != 1 && i < 4 {
			t.Fatalf("第 %d 次失败后应保留重试: %v", i, c.collapseQueue)
		}
	}
	if len(c.collapseQueue) != 0 {
		t.Fatalf("四次失败后应丢弃坏桶: %v", c.collapseQueue)
	}
	if len(c.collapseAttempts) != 0 {
		t.Fatalf("丢弃后应清掉尝试计数: %v", c.collapseAttempts)
	}
	if len(errs) != 4 || !strings.Contains(errs[0], "attempt=1") || !strings.Contains(errs[3], "折叠历史域名桶失败(2026-10-20, attempt=4)") {
		t.Fatalf("重试日志不对: %v", errs)
	}
}

func TestPruneBatchIsBounded(t *testing.T) {
	now := at("2026-10-28", 12, 0)
	s, _, dir := newStore(t, at("2026-01-01", 12, 0))
	for _, day := range []string{"2026-10-17", "2026-10-18", "2026-10-19"} {
		recordHosts(t, s, day, 9, 1)
	}
	if err := s.PruneBatch(now, 12, 2); err != nil {
		t.Fatal(err)
	}
	if hourRows(t, dir, "2026-10-17") != 0 || hourRows(t, dir, "2026-10-18") != 0 {
		t.Fatal("首轮应删掉最老的两个过期小时日期")
	}
	if hourRows(t, dir, "2026-10-19") == 0 {
		t.Fatal("首轮不应删到 10-19")
	}
	if err := s.PruneBatch(now, 12, 2); err != nil {
		t.Fatal(err)
	}
	if hourRows(t, dir, "2026-10-19") != 0 {
		t.Fatal("第二轮应删掉 10-19 小时明细")
	}
	// 整日汇总保留。
	if hostCount(t, s, "2026-10-17") == 0 {
		t.Fatal("剪枝不应删掉整日汇总")
	}
}
