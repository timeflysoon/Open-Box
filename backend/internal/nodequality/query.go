package nodequality

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

// Query 对应前端 OpenboxNodeQualityQuery,外加上游多的分页参数 page / nodePage。
type Query struct {
	Page             int    // 订阅页码,默认 1
	PageSize         int    // 每页订阅数,默认 20,1~100
	AllSubscriptions bool   // 一页给全部订阅
	Search           string // 订阅名含这段文字(不分大小写);只筛订阅,不筛节点
	Details          string // 要展开节点列表的订阅 id
	NodePage         int    // 展开时的节点页码,默认 1
	NodePageSize     int    // 展开时每页节点数,默认 20,1~100
	AllNodes         bool   // 展开时一页给全部节点
	Node             string // 要带图表数据的节点 tag(须在展开的这一页里,且 Details 要有)
}

// Sample 对应 OpenboxQualitySample。
type Sample struct {
	At         int64   `json:"at"`
	Value      float64 `json:"value"`
	Failed     bool    `json:"failed,omitempty"`
	LowerBound bool    `json:"lowerBound,omitempty"`
}

// Charts 对应节点的 charts:Bandwidth 只在 BandwidthEnabled 为真时出现。
type Charts struct {
	Latency          []Sample `json:"latency"`
	BandwidthEnabled bool     `json:"bandwidthEnabled"`
	Bandwidth        []Sample `json:"bandwidth,omitempty"`
}

// Node 对应 OpenboxQualityNode(字段与上游一致)。lastAt / firstAt 没有检测时是 0。
type Node struct {
	// 字段顺序对齐 511 响应(字典序);freshMs/lastProbeOK/sampleAgeMs 为 main 旧有额外字段,511 不返回。
	ActiveMs       int64    `json:"activeMs"`
	Availability   *float64 `json:"availability"`
	Checks         int      `json:"checks"`
	Down           int64    `json:"down"`
	Download       *float64 `json:"download"`
	DownloadAt     *int64   `json:"downloadAt"`
	DownloadFailed bool     `json:"downloadFailed"`
	DownloadStale  bool     `json:"downloadStale"`
	FirstAt        int64    `json:"firstAt"`
	Inactive       bool     `json:"inactive"`
	Jitter         *float64 `json:"jitter"`
	LastAt         int64    `json:"lastAt"`
	Latency        *float64 `json:"latency"`
	LowerBound     bool     `json:"lowerBound"`
	Protocol       string   `json:"protocol"`
	Provisional    bool     `json:"provisional"`
	Region         string   `json:"region"`
	Score          *int     `json:"score"`
	ScoreAt        int64    `json:"scoreAt"`
	ScoreStale     bool     `json:"scoreStale"`
	State          string   `json:"state"`
	Tag            string   `json:"tag"`
	Up             int64    `json:"up"`
	Upload         *float64 `json:"upload"`
	Charts         *Charts  `json:"charts,omitempty"`
}

// SubscriptionQuality 对应 OpenboxQualitySubscription(字段与上游一致)。
type SubscriptionQuality struct {
	// 字段顺序对齐 511 响应(字典序);嵌套 scoreHistory 保持结构体顺序 at,score,provisional。
	ActiveMs       int64        `json:"activeMs"`
	Assessed       int          `json:"assessed"`
	Availability   *float64     `json:"availability"`
	BandwidthCheck bool         `json:"bandwidthCheck"`
	BandwidthCount int          `json:"bandwidthCount"`
	Checks         int          `json:"checks"`
	Coverage       float64      `json:"coverage"`
	Down           int64        `json:"down"`
	Download       *float64     `json:"download"`
	Enabled        bool         `json:"enabled"`
	Failed         int          `json:"failed"`
	Grade          string       `json:"grade"`
	ID             string       `json:"id"`
	Jitter         *float64     `json:"jitter"`
	Latency        *float64     `json:"latency"`
	Mode           string       `json:"mode"`
	Name           string       `json:"name"`
	NodePage       int          `json:"nodePage,omitempty"`
	NodePageSize   int          `json:"nodePageSize,omitempty"`
	Nodes          []Node       `json:"nodes,omitempty"`
	Provisional    bool         `json:"provisional"`
	Score          *int         `json:"score"`
	ScoreAt        int64        `json:"scoreAt"`
	ScoreHistory   []scorePoint `json:"scoreHistory"`
	ScoreStale     bool         `json:"scoreStale"`
	Total          int          `json:"total"`
	Unknown        int          `json:"unknown"`
	Up             int64        `json:"up"`
	Upload         *float64     `json:"upload"`
	Usable         int          `json:"usable"`
}

// Result 对应 OpenboxNodeQuality。
type Result struct {
	At            int64                 `json:"at"`
	WindowHours   int                   `json:"windowHours"`
	PeriodHours   float64               `json:"periodHours"`
	Total         int                   `json:"total"`
	Page          int                   `json:"page"`
	PageSize      int                   `json:"pageSize"`
	Subscriptions []SubscriptionQuality `json:"subscriptions"`
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// pageOf 按上游的口径算页码和切片范围:size 先夹到 1~100(all 时取全部),页码夹到 1~总页数。
func pageOf(total, page, size int, all bool) (p, sz, from, to int) {
	if all {
		sz = total
		if sz < 1 {
			sz = 1
		}
	} else {
		if size <= 0 {
			size = defaultPageSize
		}
		sz = clampInt(size, 1, maxPageSize)
	}
	pages := (total + sz - 1) / sz
	if pages < 1 {
		pages = 1
	}
	if page <= 0 {
		page = 1
	}
	p = clampInt(page, 1, pages)
	from = (p - 1) * sz
	to = p * sz
	if from > total {
		from = total
	}
	if to > total {
		to = total
	}
	return
}

// 按节点评分从高到低排(没有分排最后),同分保持原来的顺序(对齐 511:评分高的节点/订阅在前)。
func scoreOrderKey(score *int) int {
	if score == nil {
		return -1
	}
	return *score
}

// downloadOf 取一个节点下载测速的汇总。
//
// 对齐上游 v0.1.491:最近最多 10 个统一周期(至少 48 小时)内的最近 10 次测速记录(含成功与失败),
// 有效速度对**成功样本**按「从新到旧 0.65 衰减加权」估算;窗口内**失败次数**另按 1.5 倍几何阶梯
// 扣减下载单项分(在 score.go 里按带宽权重等比折算,不倒扣延时与抖动)。
// 最新记录需在两个周期内,否则视为没有(与旧版一致)。
//
// 为什么不再用简单平均:简单平均里一次很久以前的高速会把近期的明显下滑掩盖掉,
// 上游 491 的 release notes 说的就是「更及时反映近期带宽变化」。
func downloadOf(list []BWSample, nowMs, periodMs int64) *download {
	// 只取窗口内的记录(成功与失败都算),按时间升序
	var win []BWSample
	for _, p := range list {
		if p.At <= nowMs && p.At > nowMs-bwWindowMs(periodMs) {
			win = append(win, p)
		}
	}
	if len(win) == 0 {
		return nil
	}
	sort.SliceStable(win, func(i, j int) bool { return win[i].At < win[j].At })

	var ok []BWSample
	// v0.1.492:失败不再是简单计数,而是**按距今时间以 2 个周期为半衰期衰减**计入等效失败次数
	// (久远的失败自然淡化)。等效次数用于扣分阶梯;另外单独记「最新连续失败次数」,
	// 连续 3 次就判带宽失败(492 新增的判定条件,替代了原来的「累计 5 次」)。
	var failWeight float64
	streak := 0
	for _, p := range win { // win 已按时间升序
		if !p.Failed && p.Mbps > 0 {
			ok = append(ok, p)
			streak = 0
		} else {
			age := nowMs - p.At
			failWeight += math.Pow(0.5, float64(age)/float64(2*periodMs))
			streak++
		}
	}
	fails := int(math.Round(failWeight))
	if fails > bwMaxFails {
		fails = bwMaxFails
	}
	d := &download{Count: len(ok), Fails: fails, FailStreak: streak}
	if len(win) > 0 {
		d.At = win[len(win)-1].At
	}
	for _, p := range win {
		if p.LowerBound {
			d.LowerBound = true
		}
	}
	if len(ok) == 0 {
		// 有记录但一次都没成功:带宽失败,没有有效速度
		d.Failed = true
		return d
	}
	if len(ok) > fullSamples {
		ok = ok[len(ok)-fullSamples:]
	}
	d.Count = len(ok)
	// 从新到旧衰减加权:最新的样本权重 1,往前每一条再乘 0.65
	var sw, sv float64
	w := 1.0
	for i := len(ok) - 1; i >= 0; i-- {
		sw += w
		sv += w * ok[i].Mbps
		w *= bwDecay
	}
	d.Mbps = sv / sw
	// v0.1.492 的判定:无成功样本(上面已返回)、**最新连续 3 次失败**、或扣分把下载分扣到 0
	// 都判带宽失败。原来的「累计 5 次」已由「连续 3 次」替代。
	if streak >= bwFailStreak {
		d.Failed = true
	}
	return d
}

// 上游 v0.1.491 的带宽窗口与扣分参数。
const (
	// bwDecay 是成功样本从新到旧的衰减系数
	bwDecay = 0.65
	// bwMaxFails 是扣分阶梯的上限档数(等效失败次数超过它就不再增加扣分)
	bwMaxFails = 5
	// bwFailStreak 是「最新连续失败到这个次数就判带宽失败」(上游 v0.1.492)
	bwFailStreak = 3
	// bwFailStep 是失败扣分的几何阶梯底数(2 倍,上游 v0.1.511)
	bwFailStep = 2.0
	// bwDropUnit 是阶梯首项对应的系数(6 分,由 511 文案的「刚失败 1 次扣 6 分」定)
	bwDropUnit = 6.0
	// bwDropBaseWeight 是上面的分对应的权重基准(30%)
	bwDropBaseWeight = 30.0
	// bwWindowHours 是带宽统计窗口的最小小时数(至少 48 小时)
	bwWindowHours = 48
)

// bwWindowMs 是带宽统计窗口:最近 10 个周期与 48 小时取大者。
func bwWindowMs(periodMs int64) int64 {
	w := 10 * periodMs
	if min := int64(bwWindowHours) * 3600 * 1000; w < min {
		w = min
	}
	return w
}

// latencyChart 把自己攒的探测和延迟历史合并成图表用的序列:同一时刻以自己攒的为准,最近 60 条。
func latencyChart(own []Sample, hist []HistSample, nowMs int64) []Sample {
	byAt := map[int64]Sample{}
	for _, h := range hist {
		if h.At > nowMs || nowMs-h.At >= windowHours*hourMs || h.Delay < 0 {
			continue
		}
		smp := Sample{At: h.At, Value: float64(h.Delay)}
		if h.Delay == 0 {
			smp.Failed = true
		}
		byAt[h.At] = smp
	}
	for _, o := range own {
		byAt[o.At] = o
	}
	out := make([]Sample, 0, len(byAt))
	for _, v := range byAt {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	if len(out) > maxProbes {
		out = out[len(out)-maxProbes:]
	}
	return out
}

// scoreInputs 取当前测速周期和权重;Query 与节点历史接口共用,保证 condition 一致。
func (s *Service) scoreInputs(ctx context.Context) (int64, scoreweights.Weights) {
	period := 12 * time.Hour
	if s.Period != nil {
		if p := s.Period(ctx); p > 0 {
			period = p
		}
	}
	weights := scoreweights.Default()
	if s.Weights != nil {
		if w, ok := s.Weights(ctx); ok {
			weights = w
		}
	}
	return period.Milliseconds(), weights
}

// ScoreHistoryResult 是 GET /node-quality/scores/history 的响应(511 同形)。
type ScoreHistoryResult struct {
	At      int64            `json:"at"`
	History []NodeScorePoint `json:"history"`
	Tag     string           `json:"tag"`
}

// ScoreHistory 取一个节点当前 condition 下的评分历史,按 at 升序。
// 默认 10 条,最多 60 条(与 511 一致);未知 / 空 tag 返回空数组,不报错。
func (s *Service) ScoreHistory(ctx context.Context, tag string, limit int) ScoreHistoryResult {
	if limit <= 0 {
		limit = 10
	}
	if limit > maxNodeHistory {
		limit = maxNodeHistory
	}
	periodMs, weights := s.scoreInputs(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := s.nodeScoreHistoryLocked(tag, nodeCondition(periodMs, weights), limit)
	if out == nil {
		out = []NodeScorePoint{}
	}
	return ScoreHistoryResult{At: s.now().UnixMilli(), History: out, Tag: tag}
}

// Query 回答一次查询。
func (s *Service) Query(ctx context.Context, q Query) (Result, error) {
	// v0.1.498:同样的查询在 TTL 内直接复用,避免面板多处同时问时重复拉目录 + 遍历全节点算分。
	if res, ok := s.getCachedQuery(q); ok {
		return res, nil
	}
	res, err := s.queryUncached(ctx, q)
	if err != nil {
		return res, err
	}
	s.storeCachedQuery(q, res)
	return res, nil
}

// queryUncached 是真正现算的那一份(原 Query 的实现)。
func (s *Service) queryUncached(ctx context.Context, q Query) (Result, error) {
	var subs []Subscription
	if s.Catalog != nil {
		var err error
		if subs, err = s.Catalog(ctx); err != nil {
			return Result{}, err
		}
	}
	periodMs, weights := s.scoreInputs(ctx)
	fresh := defaultFreshMs
	if s.FreshFor > 0 {
		fresh = s.FreshFor.Milliseconds()
	}

	// 订阅按名字筛;分页前的总数是筛完的
	search := strings.ToLower(strings.TrimSpace(q.Search))
	var picked []Subscription
	for _, sub := range subs {
		if search == "" || strings.Contains(strings.ToLower(sub.Name), search) {
			picked = append(picked, sub)
		}
	}

	// 下载历史、延迟历史都在拿本服务的锁之前取好(它们各有自己的锁,避免和观察钩子互相等)
	bw := map[string][]BWSample{}
	if s.Bandwidth != nil {
		for _, sub := range picked {
			for _, n := range sub.Nodes {
				if _, ok := bw[n.Tag]; !ok {
					bw[n.Tag] = s.Bandwidth(n.Tag)
				}
			}
		}
	}
	var hist []HistSample
	if q.Details != "" && q.Node != "" && s.History != nil {
		hist = s.History(ctx, q.Node)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	nowMs := s.now().UnixMilli()

	// 这一轮评分的「条件」:测速周期 + 三项权重。条件变了,旧分不沿用(与上游 condition 一致)。
	nodeCond := nodeCondition(periodMs, weights)
	type built struct{ sq SubscriptionQuality }
	all := make([]built, 0, len(picked))
	for _, sub := range picked {
		union := map[int64][]byte{}
		rows := make([]nodeRow, 0, len(sub.Nodes))
		nodes := make([]Node, 0, len(sub.Nodes))
		seenTag := map[string]bool{}
		// tags 是这个订阅的成员(排序后参与订阅条件的哈希);downTags 是「最近一次探测是失败」的节点,
		// 订阅沿用旧分时要按 down 重算一次(与上游 J 集合一致)。
		tags := make([]string, 0, len(sub.Nodes))
		downTags := map[string]bool{}
		for _, ni := range sub.Nodes {
			if seenTag[ni.Tag] {
				continue
			}
			seenTag[ni.Tag] = true
			var sm summary
			hours := s.data.Nodes[ni.Tag]
			if hours != nil {
				sm = hours.summarize(nowMs, union)
			}
			ev := evaluate(sm, downloadOf(bw[ni.Tag], nowMs, periodMs), nowMs, periodMs, fresh, weights)
			tags = append(tags, ni.Tag)
			if sm.LastAt > 0 && sm.LastAt <= nowMs && !sm.LastOK {
				downTags[ni.Tag] = true
			}
			// 这一轮测不出分(state 是 stale / unknown)时,按上游口径沿用上一次的分:
			//   - 最近一次探测就是失败(节点此刻是 down 的「前身」)不沿用,宁可没有分,也不能报旧的好分;
			//   - 否则先查 last;没有就按「上次探测时刻」重算一次(带宽也取那个时刻之前的),算出来就记住。
			var scoreAt int64
			var scoreStale bool
			switch {
			case ev.Score != nil:
				scoreAt = sm.LastAt
				if ev.DownloadAt != nil && *ev.DownloadAt > scoreAt {
					scoreAt = *ev.DownloadAt
				}
				s.rememberScoreLocked("node", ni.Tag, nodeCond, lastScore{At: scoreAt, Score: *ev.Score, Provisional: ev.Provisional})
			case ev.State == "stale" || ev.State == "unknown":
				var ls lastScore
				ok := false
				if !downTags[ni.Tag] {
					ls, ok = s.lastScoreLocked("node", ni.Tag, nodeCond)
				}
				if !ok && !downTags[ni.Tag] && ev.State == "stale" && sm.LastOK && sm.LastAt > 0 && sm.LastAt <= nowMs {
					past := evaluate(sm, downloadOf(bw[ni.Tag], sm.LastAt, periodMs), sm.LastAt, periodMs, fresh, weights)
					if past.Score != nil {
						ls = lastScore{At: sm.LastAt, Score: *past.Score, Provisional: past.Provisional}
						ok = true
						s.rememberScoreLocked("node", ni.Tag, nodeCond, ls)
					}
				}
				if ok {
					sc := ls.Score
					ev.Score = &sc
					ev.Provisional = ls.Provisional
					scoreAt, scoreStale = ls.At, true
				}
			}
			// 节点级评分历史(511 的 node_quality_score_history):每次算出一个新分记一条;
			// 这一轮没有分(失败 / 还测不出来)也记一条 failed,score 为 null。沿用旧分(scoreStale)不重复记。
			if ev.Score != nil && !scoreStale {
				sc := *ev.Score
				at := scoreAt
				if at <= 0 {
					at = nowMs
				}
				s.pushNodeScoreHistoryLocked(ni.Tag, nodeCond, NodeScorePoint{At: at, Score: &sc, Provisional: ev.Provisional})
			} else if ev.Score == nil {
				s.pushNodeScoreHistoryLocked(ni.Tag, nodeCond, NodeScorePoint{At: nowMs, Failed: true})
			}
			rows = append(rows, nodeRow{ev: ev, up: sm.Up, down: sm.Down})
			n := Node{
				Availability: ev.Availability, Latency: ev.Latency, Jitter: ev.Jitter, Download: ev.Download,
				State: ev.State, Score: ev.Score, ScoreAt: scoreAt, ScoreStale: scoreStale,
				Provisional: ev.Provisional, Checks: ev.Checks,
				FirstAt: sm.FirstAt, LastAt: sm.LastAt, DownloadAt: ev.DownloadAt,
				LowerBound: ev.LowerBound, DownloadStale: ev.DownloadStale, DownloadFailed: ev.DownloadFailed,
				ActiveMs: sm.ActiveMs, Up: sm.Up, Down: sm.Down,
				Tag: ni.Tag, Protocol: ni.Protocol, Region: ni.Region, Inactive: !sub.Enabled,
			}
			if q.Details == sub.ID && q.Node == ni.Tag {
				c := &Charts{Latency: []Sample{}}
				if sub.Enabled {
					c.Latency = latencyChart(hours.probeSeries(nowMs), hist, nowMs)
					var series []Sample
					for _, p := range bw[ni.Tag] {
						smp := Sample{At: p.At, Value: p.Mbps, Failed: p.Failed, LowerBound: p.LowerBound}
						if p.Failed {
							smp.Value = 0
						}
						series = append(series, smp)
					}
					sort.SliceStable(series, func(i, j int) bool { return series[i].At < series[j].At })
					c.BandwidthEnabled = sub.BandwidthCheck || len(series) > 0
					if c.BandwidthEnabled {
						c.Bandwidth = series
						if c.Bandwidth == nil {
							c.Bandwidth = []Sample{}
						}
					}
				}
				n.Charts = c
			}
			nodes = append(nodes, n)
		}
		ag := aggregateNodes(rows)
		// 订阅整体分数的沿用(对齐上游 v0.1.462):
		//   1) 覆盖率够且算出了分 → 记住这一份,scoreAt 取「这一轮最早可以用到的时刻」;
		//   2) 覆盖率不够 / 没有分 → 用上一次的(grade 一起),标 stale;
		//   3) 没有 last,但本轮有节点沿用了旧分或有节点最近一次探测失败 → 按「失败的当 down、沿用的当 healthy」重算一次,
		//      算得出来就用,仍标 stale。这样内核停掉 / 全部超时时,卡片上不会整段消失。
		sort.Strings(tags)
		subCond := subscriptionCondition(nodeCond, tags)
		var scoreAt int64
		var scoreStale bool
		if ag.Coverage >= minCoverage && ag.Score != nil {
			for _, n := range nodes {
				if n.State != "healthy" && n.State != "down" {
					continue
				}
				if n.ScoreAt > scoreAt {
					scoreAt = n.ScoreAt
				}
				if n.LastAt > scoreAt {
					scoreAt = n.LastAt
				}
			}
			s.rememberScoreLocked("subscription", sub.ID, subCond, lastScore{At: scoreAt, Score: *ag.Score, Grade: ag.Grade, Provisional: ag.Provisional})
			s.pushScoreHistoryLocked(sub.ID, subCond, scorePoint{At: scoreAt, Score: *ag.Score, Provisional: ag.Provisional})
		} else if ls, ok := s.lastScoreLocked("subscription", sub.ID, subCond); ok {
			sc := ls.Score
			ag.Score, ag.Grade, ag.Provisional = &sc, ls.Grade, ls.Provisional
			scoreAt, scoreStale = ls.At, true
		} else {
			anyStale := false
			for _, n := range nodes {
				if n.ScoreStale || (n.State == "stale" && downTags[n.Tag]) {
					anyStale = true
					break
				}
			}
			if anyStale {
				rows2 := append([]nodeRow(nil), rows...)
				for i, n := range nodes {
					if i >= len(rows2) {
						break
					}
					if downTags[n.Tag] {
						rows2[i].ev.State, rows2[i].ev.Score = "down", nil
					} else if n.ScoreStale {
						rows2[i].ev.State = "healthy"
					}
				}
				if ag2 := aggregateNodes(rows2); ag2.Score != nil {
					ag.Score = ag2.Score
					for _, n := range nodes {
						if n.ScoreAt > scoreAt {
							scoreAt = n.ScoreAt
						}
						if downTags[n.Tag] && n.LastAt > scoreAt {
							scoreAt = n.LastAt
						}
					}
					scoreStale = true
				}
			}
		}
		var active int64
		for _, b := range union {
			active += popcountMs(b)
		}
		sq := SubscriptionQuality{
			ID: sub.ID, Name: sub.Name, Mode: sub.Mode, Enabled: sub.Enabled, BandwidthCheck: sub.BandwidthCheck,
			Total: ag.Total, Usable: ag.Usable, Failed: ag.Failed, Unknown: ag.Unknown, Assessed: ag.Assessed,
			Coverage: ag.Coverage, Score: ag.Score, ScoreAt: scoreAt, ScoreStale: scoreStale,
			ScoreHistory: append([]scorePoint{}, s.scoreHistoryLocked(sub.ID, subCond)...),
			Grade:        ag.Grade, Checks: ag.Checks, Provisional: ag.Provisional,
			Availability: ag.Availability, Latency: ag.Latency, Jitter: ag.Jitter, Download: ag.Download, Upload: ag.Upload,
			BandwidthCount: ag.BandwidthCount, Up: ag.Up, Down: ag.Down, ActiveMs: active,
		}
		if q.Details == sub.ID || (q.AllNodes && q.Details == "") {
			sort.SliceStable(nodes, func(i, j int) bool { return scoreOrderKey(nodes[i].Score) > scoreOrderKey(nodes[j].Score) })
			np, nsz, from, to := pageOf(len(nodes), q.NodePage, q.NodePageSize, q.AllNodes)
			if q.Details == "" {
				// 只要分数表(GET /node-quality/scores):不分页,一条订阅的全部节点都要
				from, to, np, nsz = 0, len(nodes), 1, len(nodes)
			}
			sq.Nodes = append([]Node{}, nodes[from:to]...)
			sq.NodePage, sq.NodePageSize = np, nsz
		}
		all = append(all, built{sq: sq})
	}
	sort.SliceStable(all, func(i, j int) bool { return scoreOrderKey(all[i].sq.Score) > scoreOrderKey(all[j].sq.Score) })
	page, size, from, to := pageOf(len(all), q.Page, q.PageSize, q.AllSubscriptions)
	out := Result{
		At: nowMs, WindowHours: windowHours, PeriodHours: float64(periodMs) / float64(hourMs),
		Total: len(all), Page: page, PageSize: size, Subscriptions: make([]SubscriptionQuality, 0, to-from),
	}
	for _, b := range all[from:to] {
		out.Subscriptions = append(out.Subscriptions, b.sq)
	}
	return out, nil
}

// bwDrop 是默认 30% 带宽权重下,带宽失败 n 次后扣减下载单项分的值。
// **上游 v0.1.511 的口径**:`qualityBandwidthHelp` / `nodeScoreWeightsHelpIntro` 改成
// 「按 2 倍几何阶梯扣减下载单项分(默认 30% 带宽权重下,刚失败 1 次扣 6 分、等效 2 次扣 18 分)」。
// 相邻增量等比、公比 2、首项 6,累加成等比数列求和:
//
//	drop(n) = min(30, 6·(2ⁿ−1))
//
// 逐项:n=1 → 6;n=2 → 18;n=3 → 42,封顶成 30。
//
// 与旧版(v0.1.491 的 1.5 倍阶梯 3 / 7.5 / 14.25 / 24.375 / 30)的差别只在底数与首项。
// **511 文案只给了前两档**,没有再列封顶值;这里沿用同一个封顶 30(= 30% 权重下该维度
// 能贡献的上限),所以从第 3 次失败起就扣到顶,与「下载单项扣至 0 分」等价。
// n 的语义(窗口内等效失败次数、已按半衰期衰减)与调用处一致,不在这里重复衰减。
func bwDrop(n int) float64 {
	if n <= 0 {
		return 0
	}
	d := bwDropUnit * (math.Pow(bwFailStep, float64(n)) - 1)
	if d > bwDropBaseWeight {
		return bwDropBaseWeight
	}
	return d
}

// nodeCondition 是节点分的「条件」:测速周期 + 三项权重。与上游一致,条件变了旧分就不再沿用
// (改了权重还拿旧权重算出的分对比,会得出错的结论)。
func nodeCondition(periodMs int64, w scoreweights.Weights) string {
	return strconv.FormatInt(periodMs, 10) + "/" + strconv.FormatFloat(w.Latency, 'g', -1, 64) +
		"/" + strconv.FormatFloat(w.Jitter, 'g', -1, 64) + "/" + strconv.FormatFloat(w.Download, 'g', -1, 64)
}

// subscriptionCondition 是订阅分的条件:节点条件 + 成员集合(排序后)的哈希。
// 订阅换了一批节点,旧的订阅整体分就不该再沿用。
func subscriptionCondition(nodeCond string, tags []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(nodeCond))
	for _, t := range tags {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(t))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NodeScore 是 GET /api/openbox/node-quality/scores 里一条节点的分。
// 字段与上游 v0.1.510 逐键一致(实测 /scores):downloadFailed / provisional / score / scoreStale / state。
type NodeScore struct {
	DownloadFailed bool   `json:"downloadFailed"`
	Provisional    bool   `json:"provisional"`
	Score          *int   `json:"score"`
	ScoreStale     bool   `json:"scoreStale"`
	State          string `json:"state"`
}

// ScoresResult 对齐上游 GET /api/openbox/node-quality/scores:一次给全部节点的分,
// 面板的延迟标签 / 代理页整页评分只问这一支,不用按订阅逐条展开。
type ScoresResult struct {
	At     int64                `json:"at"`
	Scores map[string]NodeScore `json:"scores"`
}

// Scores 回答一次「全部节点的分」。
func (s *Service) Scores(ctx context.Context) (ScoresResult, error) {
	res, err := s.Query(ctx, Query{AllSubscriptions: true, AllNodes: true})
	if err != nil {
		return ScoresResult{}, err
	}
	out := ScoresResult{At: res.At, Scores: make(map[string]NodeScore)}
	for _, sub := range res.Subscriptions {
		for _, n := range sub.Nodes {
			out.Scores[n.Tag] = NodeScore{Score: n.Score, ScoreStale: n.ScoreStale, Provisional: n.Provisional, DownloadFailed: n.DownloadFailed, State: n.State}
		}
	}
	return out, nil
}
