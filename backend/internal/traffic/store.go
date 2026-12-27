package traffic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	// HourKeepDays 是小时明细保留的天数。
	HourKeepDays = 7
	// CollapseAfterDays 是超过这么多天的日子合并冷门访问目标。526 从 30 天提前到 7 天，
	// 并在同一窗口折叠超限的小时桶，避免历史小时流量长尾长期占库。
	CollapseAfterDays = 7
	// CollapseKeepHosts 是整日桶合并后保留的访问目标数(526: 300)。
	CollapseKeepHosts = 300
	// HourlyCollapseKeepHosts 是小时桶合并后保留的访问目标数(526: 100，
	// 真机 .5 折叠 2026-12-25@09 后为 101 行=100+~other)。
	HourlyCollapseKeepHosts = 100
	// OtherLabel 是合并行的内部键，526 与前端 trafficName.ts 都固定识别 ~other。
	OtherLabel = "~other"
	// legacyOtherLabel 是旧 main 写入的中文合并键，维护时迁到 ~other。
	legacyOtherLabel = "其他"
	// PruneBatchDays 是每日正常清理最多处理的小时过期日期数；首次启动用 60 天追赶。
	PruneBatchDays        = 3
	PruneCatchupBatchDays = 60

	keepHosts = CollapseKeepHosts // 一个桶最多留这么多个访问目标,其余并到「其他」

	dayLayout       = "2006-01-02"
	defaultKeepMths = 12

	// 官方 traffic_daily.kind 的三个取值(二进制里就是这么写的)。
	kindTotal = "total"
	kindNode  = "node"
	kindHost  = "host"
)

// Counter 是一组计数。Up = 发往外网的字节(出口),Down = 收到的字节(入口)。
type Counter struct {
	Up    int64 `json:"u"`
	Down  int64 `json:"d"`
	Conns int64 `json:"c"`
}

func (c *Counter) add(o Counter) { c.Up += o.Up; c.Down += o.Down; c.Conns += o.Conns }

// Item 是一次采样里某个(终端,节点,访问目标)的增量。
type Item struct {
	Client, Node, Host string
	Up, Down, Conns    int64
	Direct             bool // 走的是 direct 类型出站
}

// Delta 是一次采样的全部增量:总量取自内核累计总量,Items 来自各连接。
type Delta struct {
	Up, Down, Conns int64
	Items           []Item
	DirectTags      []string
}

// InputError 表示请求参数不合法(接口回 400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Store 是每日流量的存储。所有方法并发安全。
//
// 数据落在 data/openbox.sqlite 的两处:
//   - traffic_daily:官方的表,只记 total / node / host 三个维度(官方就这三样);
//   - main_traffic_cross:main 自己的表,记「终端×节点×访问目标」的交叉,
//     官方的三张表拼不出来,但面板的「下钻」要靠它。
//
// 两张表在同一个库里,官方的那三行官方版本照常读得到。
type Store struct {
	dir string
	now func() time.Time

	mu         sync.Mutex
	directTags []string
}

// Open 打开 dir 下的库。now 为空用 time.Now(按本机时区分天)。
func Open(dir string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	s := &Store{dir: dir, now: now}
	// 确认表可读写(store 包已建好)
	err := store.WithDB(dir, func(db *sql.DB) error {
		var one int
		e := db.QueryRow(`SELECT 1 FROM traffic_daily LIMIT 1`).Scan(&one)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	if err != nil {
		return nil, fmt.Errorf("流量库不可用: %w", err)
	}
	s.loadDirectTags()
	return s, nil
}

func (s *Store) exec(fn func(*sql.DB) error) error { return store.WithDB(s.dir, fn) }

// Record 把一次采样的增量记进 now 所在的那天、那个小时。
// 官方表用 UPSERT 累加(与官方同一条语句),所以并发的另一次采样不会互相覆盖。
func (s *Store) Record(now time.Time, d Delta) error {
	day := now.Format(dayLayout)
	hour := day + "@" + twoDigit(now.Hour())
	if len(d.DirectTags) > 0 {
		// 只在真的变了才写库:采样是每 10 秒一次,内容基本不变,
		// 每次都写等于拿路由器的闪存当草稿纸。
		s.mu.Lock()
		changed := !sameTags(s.directTags, d.DirectTags)
		if changed {
			// 直连出站名要跨重启保留,否则重开后「已排除直连」的标注就丢了。
			// 写库失败不更新内存里的已保存值,下一次采样同一批名字时会继续重试。
			if err := s.saveDirectTags(d.DirectTags); err != nil {
				s.mu.Unlock()
				return fmt.Errorf("保存直连出站名失败: %w", err)
			}
			s.directTags = append([]string(nil), d.DirectTags...)
		}
		s.mu.Unlock()
	}

	type row struct {
		day, kind, key  string
		up, down, conns int64
	}
	var rows []row
	add := func(day, kind, key string, c Counter) {
		rows = append(rows, row{day, kind, key, c.Up, c.Down, c.Conns})
	}
	if d.Up != 0 || d.Down != 0 || d.Conns != 0 {
		t := Counter{Up: d.Up, Down: d.Down, Conns: d.Conns}
		add(day, kindTotal, "", t)
		add(hour, kindTotal, "", t)
	}
	nodeAcc, hostAcc := map[string]Counter{}, map[string]Counter{}
	for _, it := range d.Items {
		c := Counter{Up: it.Up, Down: it.Down, Conns: it.Conns}
		if it.Node != "" {
			e := nodeAcc[it.Node]
			e.add(c)
			nodeAcc[it.Node] = e
		}
		if it.Host != "" {
			e := hostAcc[truncKey(it.Host)]
			e.add(c)
			hostAcc[truncKey(it.Host)] = e
		}
	}
	for k, c := range nodeAcc {
		add(day, kindNode, k, c)
		add(hour, kindNode, k, c)
	}
	for k, c := range hostAcc {
		add(day, kindHost, k, c)
		add(hour, kindHost, k, c)
	}

	return s.exec(func(db *sql.DB) error {
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if len(rows) > 0 {
			// 官方用的就是这条:已有行累加,没有就插入
			const q = `INSERT INTO traffic_daily (day, kind, key, up, down, conns)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(day, kind, key) DO UPDATE SET
up = up + excluded.up,
down = down + excluded.down,
conns = conns + excluded.conns`
			stmt, err := tx.PrepareContext(context.Background(), q)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if _, err := stmt.ExecContext(context.Background(), r.day, r.kind, r.key, r.up, r.down, r.conns); err != nil {
					stmt.Close()
					return err
				}
			}
			stmt.Close()
		}
		if len(d.Items) > 0 {
			const cq = `INSERT INTO main_traffic_cross (day, hour, client, node, host, up, down, conns, direct)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(day, hour, client, node, host) DO UPDATE SET
up = up + excluded.up,
down = down + excluded.down,
conns = conns + excluded.conns,
direct = MAX(direct, excluded.direct)`
			stmt, err := tx.PrepareContext(context.Background(), cq)
			if err != nil {
				return err
			}
			hourNum := now.Hour()
			for _, it := range d.Items {
				dv := 0
				if it.Direct {
					dv = 1
				}
				if _, err := stmt.ExecContext(context.Background(), day, hourNum, it.Client, it.Node, truncKey(it.Host), it.Up, it.Down, it.Conns, dv); err != nil {
					stmt.Close()
					return err
				}
			}
			stmt.Close()
		}
		return tx.Commit()
	})
}

// sameTags 比较两个出站名列表是否一样。
func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// saveDirectTags 把直连出站名存进 app_storage(与官方同一个库)。
func (s *Store) saveDirectTags(tags []string) error {
	return s.exec(func(db *sql.DB) error {
		b, err := json.Marshal(tags)
		if err != nil {
			return err
		}
		_, err = db.Exec(`INSERT INTO app_storage(key, value, updated_at) VALUES('openbox/traffic-direct-tags', ?, CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, string(b))
		return err
	})
}

// loadDirectTags 读回直连出站名。读不到就留空。
func (s *Store) loadDirectTags() {
	var raw string
	err := s.exec(func(db *sql.DB) error {
		return db.QueryRow(`SELECT value FROM app_storage WHERE key='openbox/traffic-direct-tags'`).Scan(&raw)
	})
	if err != nil || raw == "" {
		return
	}
	var tags []string
	if json.Unmarshal([]byte(raw), &tags) != nil {
		return
	}
	s.mu.Lock()
	s.directTags = tags
	s.mu.Unlock()
}

// truncKey 把过长的访问目标截断,避免一条怪域名把库撑大。
func truncKey(k string) string {
	const max = 250
	if len(k) > max {
		return k[:max]
	}
	return k
}

func twoDigit(v int) string {
	return string(rune('0'+v/10)) + string(rune('0'+v%10))
}

// Flush 是兼容用的空操作:每次 Record 都直接写库。
func (s *Store) Flush() error { return nil }

// Reset 清空全部流量统计(用于恢复出厂设置)。
func (s *Store) Reset() error {
	s.mu.Lock()
	s.directTags = nil
	s.mu.Unlock()
	return s.exec(func(db *sql.DB) error {
		if _, err := db.Exec(`DELETE FROM traffic_daily`); err != nil {
			return err
		}
		_, err := db.Exec(`DELETE FROM main_traffic_cross`)
		return err
	})
}

func normalizeKeepMonths(keepMonths int) int {
	if keepMonths <= 0 {
		return defaultKeepMths
	}
	if keepMonths > 36 {
		return 36
	}
	return keepMonths
}

// Maintain 是显式全量维护：删掉超过 keepMonths 个月的日子、超过
// HourKeepDays 天的小时明细，并立即折叠全部超限小时/整日桶（供单测与显式维护）。
// 后台采集使用 PruneBatch + UncollapsedBuckets + CollapseBucket 的增量队列。
func (s *Store) Maintain(now time.Time, keepMonths int) error {
	keepMonths = normalizeKeepMonths(keepMonths)
	cutDel := now.AddDate(0, -keepMonths, 0).Format(dayLayout)
	cutHours := now.AddDate(0, 0, -HourKeepDays).Format(dayLayout)
	err := s.exec(func(db *sql.DB) error {
		if err := migrateOtherLabel(db); err != nil {
			return err
		}
		// 四条删除放进同一个事务:中途失败整体回滚,不留半清理的状态,也只拿一次写锁。
		// 事务必须在合并「其他」之前提交 —— 下面 collapseDay 会自己开事务。
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			return err
		}
		for _, q := range []struct {
			sql string
			arg string
		}{
			{`DELETE FROM main_traffic_cross WHERE day < ?`, cutDel},
			{`DELETE FROM traffic_daily WHERE day < ?`, cutDel},
			// 小时行:YYYY-MM-DD@HH。早于 cutHours 那天的整批删掉
			{`DELETE FROM traffic_daily WHERE instr(day, '@') > 0 AND substr(day, 1, 10) < ?`, cutHours},
			{`DELETE FROM main_traffic_cross WHERE day < ?`, cutHours},
		} {
			if _, e := tx.Exec(q.sql, q.arg); e != nil {
				_ = tx.Rollback()
				return e
			}
		}
		if e := tx.Commit(); e != nil {
			return e
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 7 天内的小时桶和 7 天前的整日桶都按 526 的 findUncollapsedBuckets 规则折叠。
	buckets, err := s.UncollapsedBuckets(now)
	if err != nil {
		return err
	}
	for _, d := range buckets {
		if _, err := s.CollapseBucket(d); err != nil {
			return err
		}
	}
	return nil
}

// PruneBatch 做一次有界的保留期清理：每次最多删除 maxExpiredHourDays 个过期小时
// 日期，首次/改保留月数后可用 60 天追赶，避免一次性重写长尾。只负责剪枝，不折叠。
func (s *Store) PruneBatch(now time.Time, keepMonths, maxExpiredHourDays int) error {
	keepMonths = normalizeKeepMonths(keepMonths)
	if maxExpiredHourDays <= 0 {
		maxExpiredHourDays = PruneBatchDays
	}
	cutDel := now.AddDate(0, -keepMonths, 0).Format(dayLayout)
	cutHours := now.AddDate(0, 0, -HourKeepDays).Format(dayLayout)
	return s.exec(func(db *sql.DB) error {
		if err := migrateOtherLabel(db); err != nil {
			return err
		}
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`DELETE FROM main_traffic_cross WHERE day < ?`, cutDel); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM traffic_daily WHERE day < ?`, cutDel); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT d FROM (
			SELECT substr(day,1,10) AS d FROM traffic_daily
			WHERE instr(day,'@') > 0 AND substr(day,1,10) < ?
			UNION
			SELECT day AS d FROM main_traffic_cross WHERE day < ?
		) ORDER BY d LIMIT ?`, cutHours, cutHours, maxExpiredHourDays)
		if err != nil {
			return err
		}
		var expired []string
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				_ = rows.Close()
				return err
			}
			expired = append(expired, d)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, d := range expired {
			if _, err := tx.Exec(`DELETE FROM traffic_daily WHERE instr(day,'@') > 0 AND substr(day,1,10) = ?`, d); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM main_traffic_cross WHERE day = ?`, d); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

// UncollapsedBuckets 对齐 526 findUncollapsedBuckets：
//   - 近 7 天 [now-7d, today) 的小时 host 桶，排除 ~other 后 host 数 > 300；
//   - 早于 now-7d 的整日 host 桶，排除 ~other 后 host 数 > 300。
//
// 先小时桶后整日桶，每类按 day 升序。
func (s *Store) UncollapsedBuckets(now time.Time) ([]string, error) {
	cut := now.AddDate(0, 0, -CollapseAfterDays).Format(dayLayout)
	today := now.Format(dayLayout)
	var out []string
	err := s.exec(func(db *sql.DB) error {
		query := func(q string, args ...any) error {
			rows, err := db.QueryContext(context.Background(), q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var d string
				if err := rows.Scan(&d); err != nil {
					return err
				}
				out = append(out, d)
			}
			return rows.Err()
		}
		if err := query(`
		SELECT day FROM traffic_daily
		WHERE day >= ? AND day < ? AND instr(day, '@') > 0 AND kind = 'host' AND key != ?
		GROUP BY day
		HAVING COUNT(*) > ?
		ORDER BY day`, cut, today, OtherLabel, HourlyCollapseKeepHosts); err != nil {
			return err
		}
		return query(`
		SELECT day FROM traffic_daily
		WHERE day < ? AND instr(day, '@') = 0 AND kind = 'host' AND key != ?
		GROUP BY day
		HAVING COUNT(*) > ?
		ORDER BY day`, cut, OtherLabel, keepHosts)
	})
	return out, err
}

// CollapseBucket 对单个整日或小时桶做访问目标折叠，返回是否实际发生合并。
func (s *Store) CollapseBucket(day string) (bool, error) {
	var changed bool
	err := s.exec(func(db *sql.DB) error {
		if err := migrateOtherLabel(db); err != nil {
			return err
		}
		var err error
		changed, err = collapseDay(db, day)
		return err
	})
	return changed, err
}

// migrateOtherLabel 把旧 main 写入的「其他」合并行迁到 526 的 ~other；
// 两者同时存在时按流量累加，避免升级后重复显示或丢量。
func migrateOtherLabel(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM traffic_daily WHERE kind = 'host' AND key = ?`, legacyOtherLabel).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT day, up, down, conns FROM traffic_daily WHERE kind = 'host' AND key = ?`, legacyOtherLabel)
	if err != nil {
		return err
	}
	type otherRow struct {
		day             string
		up, down, conns int64
	}
	var all []otherRow
	for rows.Next() {
		var r otherRow
		if err := rows.Scan(&r.day, &r.up, &r.down, &r.conns); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, r := range all {
		if _, err := tx.Exec(`INSERT INTO traffic_daily (day, kind, key, up, down, conns)
VALUES (?, 'host', ?, ?, ?, ?)
ON CONFLICT(day, kind, key) DO UPDATE SET
up = up + excluded.up, down = down + excluded.down, conns = conns + excluded.conns`,
			r.day, OtherLabel, r.up, r.down, r.conns); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM traffic_daily WHERE kind = 'host' AND key = ?`, legacyOtherLabel); err != nil {
		return err
	}
	return tx.Commit()
}

// collapseDay 把一天(或小时)的访问目标里排在 keepHosts 之后的合并成 ~other。
// 526 的 CollapseDay 每次都会重新取除 ~other 外的行；已有 ~other 不妨碍再合并。
func collapseDay(db *sql.DB, day string) (bool, error) {
	rows, err := db.Query(`SELECT key, up, down, conns FROM traffic_daily
WHERE day = ? AND kind = 'host' AND key != ? ORDER BY (up + down) DESC, key`, day, OtherLabel)
	if err != nil {
		return false, err
	}
	type hr struct {
		key             string
		up, down, conns int64
	}
	var all []hr
	for rows.Next() {
		var h hr
		if err := rows.Scan(&h.key, &h.up, &h.down, &h.conns); err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	limit := keepHosts
	if strings.Contains(day, "@") {
		limit = HourlyCollapseKeepHosts
	}
	if len(all) <= limit {
		return false, nil
	}
	var ou, od, oc int64
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, h := range all[limit:] {
		ou += h.up
		od += h.down
		oc += h.conns
		if _, err := tx.Exec(`DELETE FROM traffic_daily WHERE day = ? AND kind = 'host' AND key = ?`, day, h.key); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO traffic_daily (day, kind, key, up, down, conns) VALUES (?, 'host', ?, ?, ?, ?)
ON CONFLICT(day, kind, key) DO UPDATE SET up = up + excluded.up, down = down + excluded.down, conns = conns + excluded.conns`,
		day, OtherLabel, ou, od, oc); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ---- 读 ----

// loadTable 读某天(或某小时)某个 kind 的全部行:key → 计数。
func (s *Store) loadTable(day, kind string) (map[string]Counter, error) {
	out := map[string]Counter{}
	err := s.exec(func(db *sql.DB) error {
		rows, err := db.QueryContext(context.Background(),
			`SELECT key, up, down, conns FROM traffic_daily WHERE day = ? AND kind = ?`, day, kind)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var c Counter
			if err := rows.Scan(&k, &c.Up, &c.Down, &c.Conns); err != nil {
				return err
			}
			if kind == kindNode {
				k = s.canonicalNodeKey(k)
			}
			e := out[k]
			e.add(c)
			out[k] = e
		}
		return rows.Err()
	})
	return out, err
}

// totalOf 读某天(或某小时)的 total 行。
func (s *Store) totalOf(day string) (Counter, error) {
	var c Counter
	err := s.exec(func(db *sql.DB) error {
		return db.QueryRowContext(context.Background(),
			`SELECT up, down, conns FROM traffic_daily WHERE day = ? AND kind = 'total' AND key = ''`,
			day).Scan(&c.Up, &c.Down, &c.Conns)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Counter{}, nil
	}
	return c, err
}

// daysOf 列出所有有整日数据的日期(不含小时行),按时间升序。prefix 是 YYYY-MM 或空。
func (s *Store) daysOf(prefix string) ([]string, error) {
	var out []string
	err := s.exec(func(db *sql.DB) error {
		rows, err := db.QueryContext(context.Background(),
			`SELECT DISTINCT day FROM traffic_daily
WHERE instr(day, '@') = 0 AND day LIKE ?
ORDER BY day`, prefix+"%")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// hoursOf 读某天的 24 小时总量。
func (s *Store) hoursOf(day string) ([24]Counter, error) {
	var out [24]Counter
	err := s.exec(func(db *sql.DB) error {
		rows, err := db.QueryContext(context.Background(),
			`SELECT day, up, down, conns FROM traffic_daily
WHERE day > ? AND day < ? AND kind = 'total' AND instr(day, '@') > 0`,
			day+" ", day+"A")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			var c Counter
			if err := rows.Scan(&d, &c.Up, &c.Down, &c.Conns); err != nil {
				return err
			}
			if h, ok := hourOf(d); ok {
				e := out[h]
				e.add(c)
				out[h] = e
			}
		}
		return rows.Err()
	})
	return out, err
}

// hourOf 从 2026-11-28@14 里取出 14。
func hourOf(day string) (int, bool) {
	i := -1
	for j := 0; j < len(day); j++ {
		if day[j] == '@' {
			i = j
			break
		}
	}
	if i < 0 || i+1 >= len(day) || i+3 < len(day) {
		return 0, false
	}
	h := 0
	for _, r := range day[i+1:] {
		if r < '0' || r > '9' {
			return 0, false
		}
		h = h*10 + int(r-'0')
	}
	if h < 0 || h > 23 {
		return 0, false
	}
	return h, true
}

// crossRows 读某天交叉表里满足条件的行,并按 by 维度汇总。
// 过滤条件里空串表示「不限」。
func (s *Store) crossRows(day string, hour *int, client, node, host, by string, skipDirect bool) (map[string]Counter, error) {
	out := map[string]Counter{}
	var col string
	switch by {
	case dimClient:
		col = "client"
	case dimNode:
		col = "node"
	default:
		col = "host"
	}
	q := `SELECT ` + col + ` AS k, up, down, conns FROM main_traffic_cross WHERE day = ?`
	args := []any{day}
	if hour != nil {
		q += " AND hour = ?"
		args = append(args, *hour)
	}
	if client != "" {
		q += " AND client = ?"
		args = append(args, client)
	}
	if node != "" {
		aliases := s.nodeAliases(node)
		marks := make([]string, len(aliases))
		for i, a := range aliases {
			marks[i] = "?"
			args = append(args, a)
		}
		q += " AND node IN (" + strings.Join(marks, ",") + ")"
	}
	if host != "" {
		q += " AND host = ?"
		args = append(args, host)
	}
	if skipDirect {
		q += " AND direct = 0"
	}
	err := s.exec(func(db *sql.DB) error {
		rows, err := db.QueryContext(context.Background(), q+" ORDER BY (up+down) DESC, k", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var c Counter
			if err := rows.Scan(&k, &c.Up, &c.Down, &c.Conns); err != nil {
				return err
			}
			if by == dimNode {
				k = s.canonicalNodeKey(k)
			}
			e := out[k]
			e.add(c)
			out[k] = e
		}
		return rows.Err()
	})
	return out, err
}

func validDay(day string) bool {
	t, err := time.Parse(dayLayout, day)
	return err == nil && t.Format(dayLayout) == day
}

// directSet 返回哪些出站被当成「直连」。
func (s *Store) directSet() map[string]bool {
	m := map[string]bool{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.directTags {
		m[t] = true
	}
	return m
}

// directDisplayName 把内核内置直连 / 拒绝 tag 换成 511 展示的本地化名字。
func directDisplayName(tag string) string {
	switch tag {
	case "DIRECT":
		return "直连"
	case "REJECT":
		return "拒绝"
	}
	return tag
}

// directTag 是接口要显示的那个直连出站名。
// 内核层 mihomo 的直连 tag 是 DIRECT,511 在流量视图里展示为本地化的「直连」。
func (s *Store) directTag() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.directTags) > 0 {
		return directDisplayName(s.directTags[0])
	}
	return "direct"
}

// canonicalNodeKey 把节点维度的键规整成展示名:内核内置的 DIRECT / REJECT 以及
// 当前内核里所有 direct 类型出站(如 dnsmasq)都归到主直连出站名下,避免切内核后
// 同一份直连流量在流量视图里出现「直连 / DIRECT / dnsmasq」多行(与 511 一致)。
func (s *Store) canonicalNodeKey(key string) string {
	if key == "" {
		return key
	}
	s.mu.Lock()
	first := ""
	direct := false
	if len(s.directTags) > 0 {
		first = s.directTags[0]
		for _, t := range s.directTags {
			if t == key {
				direct = true
				break
			}
		}
	}
	s.mu.Unlock()
	target := "直连"
	if first != "" && first != "DIRECT" && first != "REJECT" {
		target = directDisplayName(first)
	}
	if key == "DIRECT" {
		return target
	}
	if key == "REJECT" {
		return "拒绝"
	}
	if direct {
		if first != "" {
			return directDisplayName(first)
		}
		return target
	}
	return key
}

// nodeAliases 返回某节点键在库里可能出现的所有原始写法(直连类归并后下钻仍能查到历史行)。
func (s *Store) nodeAliases(key string) []string {
	canon := s.canonicalNodeKey(key)
	direct := s.directTag()
	if canon != direct {
		return []string{key}
	}
	s.mu.Lock()
	tags := append([]string(nil), s.directTags...)
	s.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0, len(tags)+4)
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, v := range []string{key, canon, direct, "DIRECT", "直连", "direct"} {
		add(v)
	}
	for _, t := range tags {
		add(t)
	}
	return out
}
