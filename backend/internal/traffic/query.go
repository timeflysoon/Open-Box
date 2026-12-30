package traffic

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Row 对应前端 OpenboxTrafficRow(Name、Self 由接口层补)。
type Row struct {
	Key   string `json:"key"`
	Up    int64  `json:"up"`
	Down  int64  `json:"down"`
	Conns int64  `json:"conns"`
	Name  string `json:"name,omitempty"`
	// Self 非空表示这一行的来源是路由器自己的地址(不是局域网里的终端)。
	// 前端据此显示「本机 · WAN pppoe-wan」这类标注,并且不允许改名。
	Self *SelfRef `json:"self,omitempty"`
}

// SelfRef 说明这个本机地址属于哪类网卡。Kind 取 lan / wan / other。
type SelfRef struct {
	Iface string `json:"iface,omitempty"`
	Kind  string `json:"kind"`
}

// Sum 是 up / down 两个数（字段顺序对齐 511 响应：down、up）。
type Sum struct {
	Down int64 `json:"down"`
	Up   int64 `json:"up"`
}

// Total 是 up / down / conns 三个数（字段顺序对齐 511 响应：conns、down、up）。
type Total struct {
	Conns int64 `json:"conns"`
	Down  int64 `json:"down"`
	Up    int64 `json:"up"`
}

// DirectInfo 对应前端的 direct 字段:Excluded 为真表示走直连出站的流量已从数字里扣掉。
type DirectInfo struct {
	Excluded bool   `json:"excluded"`
	Tag      string `json:"tag"`
}

// DaySummary 是月视图里的一天。
type DaySummary struct {
	Day   string `json:"day"`
	Up    int64  `json:"up"`
	Down  int64  `json:"down"`
	Conns int64  `json:"conns"`
}

// Average 是月视图日均（上游 v0.1.526 返回两位小数的浮点值）。
type Average struct {
	Down float64 `json:"down"`
	Up   float64 `json:"up"`
}

// MonthResult 对应前端 OpenboxTrafficMonth。
type MonthResult struct {
	Month   string       `json:"month"`
	Today   string       `json:"today"`
	Days    []DaySummary `json:"days"`
	Total   Total        `json:"total"`
	Avg     Average      `json:"avg"`
	AvgDays int          `json:"avgDays"`
	Direct  DirectInfo   `json:"direct"`
}

// HourPoint 对应前端 OpenboxTrafficHour（字段顺序对齐 511 响应：conns、down、hour、up）。
type HourPoint struct {
	Conns int64 `json:"conns"`
	Down  int64 `json:"down"`
	Hour  int   `json:"hour"`
	Up    int64 `json:"up"`
}

// DayResult 对应前端 OpenboxTrafficDay。
type DayResult struct {
	Day                string      `json:"day"`
	Today              string      `json:"today"`
	Total              Total       `json:"total"`
	Nodes              []Row       `json:"nodes"`
	Hosts              []Row       `json:"hosts"`
	Clients            []Row       `json:"clients"`
	HostsCount         int         `json:"hostsCount"`
	ClientsCount       int         `json:"clientsCount"`
	Other              Sum         `json:"other"`
	Hours              []HourPoint `json:"hours"`
	NowHour            int         `json:"nowHour"`
	Hour               *int        `json:"hour"`
	HourDetailKeepDays int         `json:"hourDetailKeepDays"`
	Direct             DirectInfo  `json:"direct"`
}

// DrillResult 对应前端 OpenboxTrafficDrill。
type DrillResult struct {
	Day   string `json:"day"`
	Hour  *int   `json:"hour"`
	Kind  string `json:"kind"`
	Key   string `json:"key"`
	By    string `json:"by"`
	Count int    `json:"count"`
	Sum   Sum    `json:"sum"`
	Rows  []Row  `json:"rows"`
}

// UsageResult 对应前端 OpenboxTrafficUsage。
type UsageResult struct {
	Rows              int    `json:"rows"`
	Days              int    `json:"days"`
	Bytes             int64  `json:"bytes"`
	DayBytes          int64  `json:"dayBytes"`
	OldBytes          int64  `json:"oldBytes"`
	OldDays           int    `json:"oldDays"`
	HourBytes         int64  `json:"hourBytes"`
	HourDays          int    `json:"hourDays"`
	PerDay            int64  `json:"perDay"`
	HourPerDay        int64  `json:"hourPerDay"`
	HourKeepDays      int    `json:"hourKeepDays"`
	CollapseAfterDays int    `json:"collapseAfterDays"`
	CollapseKeepHosts int    `json:"collapseKeepHosts"`
	OldPerDay         int64  `json:"oldPerDay"`
	OldestDay         string `json:"oldestDay"`
	NewestDay         string `json:"newestDay"`
}

var monthRe = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

const (
	dimClient = "client"
	dimNode   = "node"
	dimHost   = "host"
)

var _ = sql.ErrNoRows

// Month 返回一个月里每天的合计。month 为空是本月。
// 对齐上游 v0.1.526：days 固定列出该月每一个自然日（无数据/未来日期补零），
// 日均分母 avgDays 只算截至今天的当月天数（过去月份为整月天数，未来月份为 0），
// avg = total / avgDays 并四舍五入到两位小数。
func (s *Store) Month(month string, countDirect bool) (MonthResult, error) {
	now := s.now()
	if month == "" {
		month = now.Format("2006-01")
	}
	if !monthRe.MatchString(month) {
		return MonthResult{}, &InputError{"month 要写成 YYYY-MM"}
	}
	first, _ := time.ParseInLocation("2006-01", month, now.Location())
	daysInMonth := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day()
	res := MonthResult{
		Month: month, Today: now.Format(dayLayout), Days: make([]DaySummary, 0, daysInMonth),
		Direct: DirectInfo{Excluded: !countDirect, Tag: s.directTag()},
	}
	days, err := s.daysOf(month)
	if err != nil {
		return MonthResult{}, err
	}
	byDay := make(map[string]Counter, len(days))
	for _, d := range days {
		c, err := s.totalOf(d)
		if err != nil {
			return MonthResult{}, err
		}
		if !countDirect {
			var sub Counter
			sub, err = s.directOf(d, nil)
			if err != nil {
				return MonthResult{}, err
			}
			c.Up -= sub.Up
			c.Down -= sub.Down
			c.Conns -= sub.Conns
		}
		byDay[d] = c
	}
	for day := 1; day <= daysInMonth; day++ {
		d := fmt.Sprintf("%s-%02d", month, day)
		c := byDay[d]
		res.Days = append(res.Days, DaySummary{Day: d, Up: c.Up, Down: c.Down, Conns: c.Conns})
		res.Total.Up += c.Up
		res.Total.Down += c.Down
		res.Total.Conns += c.Conns
	}
	current := now.Format("2006-01")
	switch {
	case month < current:
		res.AvgDays = daysInMonth
	case month == current:
		res.AvgDays = now.Day()
	}
	if res.AvgDays > 0 {
		res.Avg = Average{
			Up:   math.Round(float64(res.Total.Up)/float64(res.AvgDays)*100) / 100,
			Down: math.Round(float64(res.Total.Down)/float64(res.AvgDays)*100) / 100,
		}
	}
	return res, nil
}

// directOf 算出某天(或某小时)里走直连出站的部分,用来在「不统计直连」时扣掉。
func (s *Store) directOf(day string, hour *int) (Counter, error) {
	var c Counter
	q := `SELECT COALESCE(SUM(up),0), COALESCE(SUM(down),0), COALESCE(SUM(conns),0)
FROM main_traffic_cross WHERE day = ? AND direct = 1`
	args := []any{day}
	if hour != nil {
		q += " AND hour = ?"
		args = append(args, *hour)
	}
	err := s.exec(func(db *sql.DB) error {
		return db.QueryRowContext(context.Background(), q, args...).Scan(&c.Up, &c.Down, &c.Conns)
	})
	return c, err
}

// rowsOfKind 从官方 traffic_daily 取某个维度的榜单(整日)。
// 节点与访问目标用这份:官方的合并(超过 keepHosts 的目标并到「其他」)就作用在这张表上。
func (s *Store) rowsOfKind(day, kind string, limit int) ([]Row, error) {
	m, err := s.loadTable(day, kind)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(m))
	for k, c := range m {
		rows = append(rows, Row{Key: k, Up: c.Up, Down: c.Down, Conns: c.Conns})
	}
	sortRows(rows)
	return clip(rows, limit), nil
}

// dimRows 从交叉表取某个维度的榜单(能按小时、能扣直连)。
func (s *Store) dimRows(day string, hour *int, dim string, limit int, countDirect bool) ([]Row, error) {
	m, err := s.crossRows(day, hour, "", "", "", dim, !countDirect)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(m))
	for k, c := range m {
		rows = append(rows, Row{Key: k, Up: c.Up, Down: c.Down, Conns: c.Conns})
	}
	sortRows(rows)
	return clip(rows, limit), nil
}

// DayView 返回一天(hour 不为空时只看那个小时)的节点、访问目标、终端三份榜单和 24 小时曲线。
func (s *Store) DayView(day string, limit int, hour *int, countDirect bool) (DayResult, error) {
	limit, err := s.checkLimit(limit)
	if err != nil {
		return DayResult{}, err
	}
	if hour != nil && (*hour < 0 || *hour > 23) {
		return DayResult{}, &InputError{"hour 要在 0 到 23 之间"}
	}
	if !validDay(day) {
		return DayResult{}, &InputError{"日期格式不对,要写成 YYYY-MM-DD"}
	}
	now := s.now()
	key := day
	if hour != nil {
		key = day + "@" + twoDigit(*hour)
	}
	total, err := s.totalOf(key)
	if err != nil {
		return DayResult{}, err
	}
	if !countDirect {
		sub, err := s.directOf(day, hour)
		if err != nil {
			return DayResult{}, err
		}
		total.Up -= sub.Up
		total.Down -= sub.Down
		total.Conns -= sub.Conns
	}
	// 扣直连必须用交叉表(官方表没有直连标记);不扣时整日视图用官方表,
	// 那边的访问目标做过合并(超过 keepHosts 并到「其他」)。
	var nodes, hosts []Row
	useOfficial := countDirect && hour == nil
	if useOfficial {
		nodes, err = s.rowsOfKind(day, kindNode, 0)
		if err != nil {
			return DayResult{}, err
		}
		hosts, err = s.rowsOfKind(day, kindHost, 0)
		if err != nil {
			return DayResult{}, err
		}
	} else {
		nodes, err = s.dimRows(day, hour, dimNode, 0, countDirect)
		if err != nil {
			return DayResult{}, err
		}
		hosts, err = s.dimRows(day, hour, dimHost, 0, countDirect)
		if err != nil {
			return DayResult{}, err
		}
	}
	clients, err := s.dimRows(day, hour, dimClient, 0, countDirect)
	if err != nil {
		return DayResult{}, err
	}
	var nodeSum Sum
	for _, r := range nodes {
		nodeSum.Up += r.Up
		nodeSum.Down += r.Down
	}
	res := DayResult{
		Day: day, Today: now.Format(dayLayout),
		Total:      Total{Up: total.Up, Down: total.Down, Conns: total.Conns},
		Nodes:      clip(nodes, limit),
		Hosts:      clip(hosts, limit),
		Clients:    clip(clients, limit),
		HostsCount: len(hosts), ClientsCount: len(clients),
		Other:   Sum{Up: max64(0, total.Up-nodeSum.Up), Down: max64(0, total.Down-nodeSum.Down)},
		Hours:   make([]HourPoint, 24),
		NowHour: now.Hour(), Hour: hour, HourDetailKeepDays: HourKeepDays,
		Direct: DirectInfo{Excluded: !countDirect, Tag: s.directTag()},
	}
	hours, err := s.hoursOf(day)
	if err != nil {
		return DayResult{}, err
	}
	if !countDirect {
		for h := 0; h < 24; h++ {
			sub, err := s.directOf(day, &h)
			if err != nil {
				return DayResult{}, err
			}
			e := hours[h]
			e.Up -= sub.Up
			e.Down -= sub.Down
			e.Conns -= sub.Conns
			hours[h] = e
		}
	}
	for h := 0; h < 24; h++ {
		c := hours[h]
		res.Hours[h] = HourPoint{Hour: h, Up: c.Up, Down: c.Down, Conns: c.Conns}
	}
	return res, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// Drill 把一条记录(kind 维度里的 key)按另一个维度 by 拆开。kind 和 by 必须不同。
func (s *Store) Drill(day string, hour *int, kind, key, by string, limit int, countDirect bool) (DrillResult, error) {
	valid := func(d string) bool { return d == dimClient || d == dimNode || d == dimHost }
	if !valid(kind) || !valid(by) || kind == by {
		return DrillResult{}, &InputError{"kind 和 by 要在 client / node / host 里选,并且不能相同"}
	}
	if key == "" {
		return DrillResult{}, &InputError{"key 不能为空"}
	}
	limit, err := s.checkLimit(limit)
	if err != nil {
		return DrillResult{}, err
	}
	if !validDay(day) {
		return DrillResult{}, &InputError{"日期格式不对,要写成 YYYY-MM-DD"}
	}
	var client, node, host string
	switch kind {
	case dimClient:
		client = key
	case dimNode:
		node = key
	default:
		host = key
	}
	m, err := s.crossRows(day, hour, client, node, host, by, !countDirect)
	if err != nil {
		return DrillResult{}, err
	}
	rows := make([]Row, 0, len(m))
	var sum Sum
	for k, c := range m {
		rows = append(rows, Row{Key: k, Up: c.Up, Down: c.Down, Conns: c.Conns})
		sum.Up += c.Up
		sum.Down += c.Down
	}
	sortRows(rows)
	return DrillResult{
		Day: day, Hour: hour, Kind: kind, Key: key, By: by,
		Count: len(rows), Sum: sum, Rows: clip(rows, limit),
	}, nil
}

// Usage 估算库里存了多少、每天大概涨多少。
func (s *Store) Usage() UsageResult {
	now := s.now()
	res := UsageResult{HourKeepDays: HourKeepDays, CollapseAfterDays: CollapseAfterDays, CollapseKeepHosts: CollapseKeepHosts}
	all, err := s.daysOf("")
	if err != nil {
		return res
	}
	res.Days = len(all)
	if res.Days > 0 {
		res.OldestDay, res.NewestDay = all[0], all[len(all)-1]
	}
	cut := now.AddDate(0, 0, -CollapseAfterDays).Format(dayLayout)
	var rows, bytes, hourBytes int64
	var recent, old, hourRows []int64
	dayBytes := map[string]int64{}
	hourDays := map[string]bool{}
	_ = s.exec(func(db *sql.DB) error {
		r, err := db.Query(`SELECT day, kind, key FROM traffic_daily`)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var d, k, key string
			if err := r.Scan(&d, &k, &key); err != nil {
				return err
			}
			// 与官方同一估算口径:每行约 LENGTH(day)+LENGTH(kind)+LENGTH(key)+40
			sz := int64(len(d) + len(k) + len(key) + 40)
			rows++
			bytes += sz
			if strings.IndexByte(d, '@') >= 0 {
				hourBytes += sz
				hourRows = append(hourRows, sz)
				hourDays[d[:len(dayLayout)]] = true
			} else {
				dayBytes[d] += sz
			}
		}
		return r.Err()
	})
	res.Rows = int(rows)
	res.Bytes = bytes
	var oldBytes int64
	for d, b := range dayBytes {
		if d < cut {
			old = append(old, b)
			oldBytes += b
			res.OldDays++
		} else {
			recent = append(recent, b)
		}
	}
	res.DayBytes, res.OldBytes, res.HourBytes = sum(dayBytes), oldBytes, hourBytes
	res.HourDays = len(hourDays)
	res.PerDay, res.HourPerDay, res.OldPerDay = avgTail(recent, 14), avgTail(hourRows, 14), avgTail(old, 14)
	return res
}

// sum 求一组按天字节数的总和。
func sum(v map[string]int64) int64 {
	var n int64
	for _, x := range v {
		n += x
	}
	return n
}

// avgTail 取最后 n 个数的平均。
func avgTail(v []int64, n int) int64 {
	if len(v) == 0 {
		return 0
	}
	if len(v) > n {
		v = v[len(v)-n:]
	}
	var s int64
	for _, x := range v {
		s += x
	}
	return s / int64(len(v))
}

// RecentSources 返回最近 days 天里出现过的来源地址(终端维度),按天从新到旧、去重。
func (s *Store) RecentSources(days int) []string {
	if days <= 0 {
		days = 1
	}
	now := s.now()
	seen := map[string]bool{}
	var out []string
	for i := 0; i < days; i++ {
		day := now.AddDate(0, 0, -i).Format(dayLayout)
		m, err := s.crossRows(day, nil, "", "", "", dimClient, false)
		if err != nil {
			continue
		}
		for c := range m {
			if !usableSource(c) || seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// usableSource 判断这个来源地址值不值得当成「已知终端」。
func usableSource(s string) bool {
	if s == "" || s == unknown {
		return false
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return !a.IsLoopback() && !a.IsUnspecified() && !a.IsLinkLocalUnicast()
}

func sortRows(rows []Row) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].Up+rows[i].Down, rows[j].Up+rows[j].Down
		if a != b {
			return a > b
		}
		return rows[i].Key < rows[j].Key
	})
}

func clip(rows []Row, limit int) []Row {
	if limit > 0 && len(rows) > limit {
		return rows[:limit]
	}
	return rows
}

func (s *Store) checkLimit(limit int) (int, error) {
	if limit == 0 {
		return 500, nil
	}
	if limit < 0 || limit > 5000 {
		return 0, &InputError{"limit 要在 1 到 5000 之间"}
	}
	return limit, nil
}
