// Package nodequality 攒「节点质量」(概览页「节点质量」卡,GET /api/openbox/node-quality)要用的数据并算分。
//
// 口径对齐上游 v0.1.423 的服务端(panel/server/index.mjs 里的 node-quality):
// 按小时存检测统计、中位数延时、连续探测的波动、下载最近 10 次的平均、分段线性评分、订阅汇总与分档。
// 评分和汇总在 score.go,按小时存的原始统计在 hours.go,查询与响应形状在 query.go。
//
// 与上游不同的地方(都是这边缺少对应的来源):
//   - 上游按「节点配置的身份」记账,改名不丢历史、同一个节点不重复计;这里按节点 tag 记;
//   - 上游只记「探测地址与档案里设的测试地址一致」的样本;延迟历史没有记地址,这里全部接收;
//   - 上游每个节点有自己的「新鲜时限」;这里统一 10 分钟(Service.FreshFor 可改);
//   - 上传没有测速来源,恒为 null。
//
// 数据来源:
//   - 延迟:latencyhistory 每合入一条新样本调一次 ObserveLatency(delay<=0 记失败);
//   - 带宽:查询时从带宽服务的历史读(Service.Bandwidth),不另存;
//   - 使用时长与业务流量:Run 里每 10 秒读一次内核 /connections(排除面板自己的探测:来源是回环地址的连接)。
//
// 存储:文件 node-quality,只在有变化时每分钟写一次盘(路由器闪存),退出时再写一次。
package nodequality

import (
	"container/list"
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

const (
	fileName    = "node-quality"
	fileVersion = 3
	maxNames    = 5000
	maxNameLen  = 200
	// maxScores 是 last 表的条数上限(超了就丢最旧的一半)。
	maxScores     = 20000
	tickInterval  = 10 * time.Second
	flushInterval = time.Minute
	resolveEvery  = time.Minute
)

type file struct {
	V     int                  `json:"v"`
	Nodes map[string]nodeHours `json:"nodes"`
	// Last 是「上一次算出来的分数」,按 scope|id|condition 存。对齐上游 node_quality_last_scores:
	// 这一轮测不出分(state 是 stale / unknown)时沿用上一次的分,并在响应里标 scoreStale + scoreAt,
	// 面板上「上次评分 · 时间」就是读它。condition 把权重 / 测速周期变了之前的旧分隔开。
	Last map[string]lastScore `json:"last,omitempty"`
	// Hist 是订阅整体评分的历史(每次算出新的分追加一个点,每个订阅留最近 60 个)。
	// 对齐上游 node_quality_score_history;面板的订阅分趋势读的就是 subscriptions[].scoreHistory。
	Hist map[string][]scorePoint `json:"hist,omitempty"`
	// NodeHist 是节点级评分历史(511 的 node_quality_score_history):按节点 tag + condition 留最近 60 条。
	NodeHist  map[string][]NodeScorePoint `json:"nodeHist,omitempty"`
	UpdatedAt int64                       `json:"updatedAt"`
}

// scorePoint 是订阅评分历史里的一个点(与上游 v0.1.510 的 scoreHistory 逐键一致)。
type scorePoint struct {
	At          int64 `json:"at"`
	Score       int   `json:"score"`
	Provisional bool  `json:"provisional,omitempty"`
}

// NodeScorePoint 是节点级评分历史的一条(511 的 node_quality_score_history)。
// 失败点没有分,score 必须是 null,failed=true。
type NodeScorePoint struct {
	At          int64 `json:"at"`
	Score       *int  `json:"score"`
	Failed      bool  `json:"failed,omitempty"`
	Provisional bool  `json:"provisional"`
}

// lastScore 是一次评分结果(节点或订阅)。
type lastScore struct {
	At          int64  `json:"at"`
	Score       int    `json:"score"`
	Grade       string `json:"grade,omitempty"`
	Provisional bool   `json:"provisional,omitempty"`
}

// NodeInfo 是目录里的一个节点。
type NodeInfo struct{ Tag, Region, Protocol string }

// Subscription 是目录里的一个订阅。
type Subscription struct {
	ID, Name       string
	Mode           string // login | subscription | node
	Enabled        bool
	BandwidthCheck bool // 开了定期带宽检查
	Nodes          []NodeInfo
}

// BWSample 是一次下载测速。
type BWSample struct {
	At         int64 // 毫秒
	Mbps       float64
	Failed     bool
	LowerBound bool
}

// HistSample 是延迟历史里一条节点自己的样本。
type HistSample struct {
	At    int64 // 毫秒
	Delay int   // 0 = 不通
}

// Service 攒数据并回答查询。零值不可用:至少要给 Store 和 Catalog。
type Service struct {
	Store *store.Store
	// Catalog 返回订阅及其节点(顺序即展示顺序)。
	Catalog func(ctx context.Context) ([]Subscription, error)
	// Conns 读内核当前连接;nil 时不采集使用时长 / 业务流量。
	Conns func(ctx context.Context) (singbox.KernelSnapshot, error)
	// Period 是带宽测速周期;nil 或 <=0 用 12 小时。下载样本超过两个周期不算「当前」。
	Period func(ctx context.Context) time.Duration
	// Weights 取档案里的评分权重;nil 或 ok=false 用默认 40 / 30 / 30。
	Weights func(ctx context.Context) (scoreweights.Weights, bool)
	// Bandwidth 取一个节点的下载测速历史(从旧到新);nil 时没有下载数据。不能在回调里再进本服务。
	Bandwidth func(tag string) []BWSample
	// History 取一个节点的延迟历史,图表里和自己攒的探测合并;nil 时只用自己攒的。不能在回调里再进本服务。
	History func(ctx context.Context, tag string) []HistSample
	// FreshFor 是检测结果的新鲜时限;<=0 用 10 分钟。
	FreshFor time.Duration
	Now      func() time.Time
	// Interval 是读连接的间隔;<=0 用 10 秒。
	Interval time.Duration

	mu     sync.Mutex
	loaded bool
	data   file
	dirty  bool

	have    bool
	prevAt  time.Time
	seen    map[string][2]int64
	known   map[string]bool // 目录里的节点 tag;nil = 目录读不到,不过滤
	knownAt time.Time

	// 查询结果缓存(对齐上游 v0.1.498 的「探测评分查询」缓存)。
	// Query 每次都要拉一遍订阅与节点目录(Catalog)、评分权重、测速周期,再遍历全部节点算评分;
	// 面板上「节点评分」卡、节点悬浮窗、代理页评分表可能在几秒内各问一次,没必要各算一遍。
	// 只缓存完全相同的查询(参数全等),命中才用;任何写入(RecordProbe 等)都会清掉。
	// version 每次有探测/流量写入就 +1;查询缓存按它判断是否过期。
	// 用版本号而不是「写入时清缓存」:写入在 s.mu 里,清缓存要拿 qmu,直接跨锁容易出错。
	version  uint64
	qmu      sync.Mutex
	qcache   map[string]cachedQuery
	QueryTTL time.Duration // 0 = 默认 15 秒;负数 = 关闭缓存(测试用)

	// v0.1.522 订阅评分结果/曲线复用缓存（对齐上游 526 的 curve cache）。
	// 与 Query 级缓存不同：它不依赖 Query 参数，而是按订阅+条件+成员集合+每节点探测修订+
	// 每节点带宽历史指纹分键；流量统计变化不使其失效（响应里的流量字段走 summaryForQueryLocked 刷新）。
	probeRev    map[string]uint64
	sumCache    map[string]summaryCacheEntry
	curveCache  map[curveCacheKey]*list.Element
	curveLRU    *list.List
	cfgGen      uint64
	curveHits   uint64
	curveMisses uint64
}

type cachedQuery struct {
	res Result
	at  time.Time
	ver uint64
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	s.data = file{V: fileVersion, Nodes: map[string]nodeHours{}, Last: map[string]lastScore{}, Hist: map[string][]scorePoint{}, NodeHist: map[string][]NodeScorePoint{}}
	if s.Store == nil {
		return
	}
	var f file
	// v2 的旧文件照读:只是没有 last(上次评分),小时统计不能丢
	if ok, err := s.Store.Load(fileName, &f); err == nil && ok && (f.V == fileVersion || f.V == 2) {
		if f.Nodes != nil {
			s.data.Nodes = f.Nodes
		}
		if f.Last != nil {
			s.data.Last = f.Last
		}
		if f.Hist != nil {
			s.data.Hist = f.Hist
		}
		if f.NodeHist != nil {
			s.data.NodeHist = f.NodeHist
		}
		s.data.UpdatedAt = f.UpdatedAt
	}
}

// scoreKey 是 last 表的键:scope(node/subscription) + id(节点 tag / 订阅 id) + condition。
func scoreKey(scope, id, condition string) string {
	return scope + "\x00" + id + "\x00" + condition
}

// lastScoreLocked 取上一次的分;没有返回 false。调用方须持有 s.mu。
func (s *Service) lastScoreLocked(scope, id, condition string) (lastScore, bool) {
	v, ok := s.data.Last[scoreKey(scope, id, condition)]
	return v, ok
}

// rememberScoreLocked 记下这一次的分。与上游一致:**不比已有的更晚就不覆盖**
// (乱序算出来的旧分不能把新分盖掉)。调用方须持有 s.mu。
func (s *Service) rememberScoreLocked(scope, id, condition string, v lastScore) {
	if v.At <= 0 {
		return
	}
	k := scoreKey(scope, id, condition)
	if old, ok := s.data.Last[k]; ok && old.At > v.At {
		return
	}
	if s.data.Last == nil {
		s.data.Last = map[string]lastScore{}
	}
	if len(s.data.Last) >= maxScores {
		s.trimScoresLocked()
	}
	s.data.Last[k] = v
	s.dirty = true
}

// maxHistory 是每个订阅保留的评分点数(与上游一致:最近 60 个)。
const maxHistory = 60

// pushScoreHistoryLocked 追加一个订阅评分点。同一个时刻只留一个(30 秒轮询会反复报到同一个 at)。
func (s *Service) pushScoreHistoryLocked(id, condition string, p scorePoint) {
	if p.At <= 0 {
		return
	}
	k := scoreKey("subscription-history", id, condition)
	list := s.data.Hist[k]
	if n := len(list); n > 0 && list[n-1].At >= p.At {
		return
	}
	list = append(list, p)
	if len(list) > maxHistory {
		list = list[len(list)-maxHistory:]
	}
	if s.data.Hist == nil {
		s.data.Hist = map[string][]scorePoint{}
	}
	s.data.Hist[k] = list
	s.dirty = true
}

// scoreHistoryLocked 取一个订阅的评分历史(旧→新)。
func (s *Service) scoreHistoryLocked(id, condition string) []scorePoint {
	return s.data.Hist[scoreKey("subscription-history", id, condition)]
}

// maxNodeHistory 是每个节点、每个 condition 保留的评分点数(511 的库里是 60)。
const maxNodeHistory = 60

// pushNodeScoreHistoryLocked 追加一条节点评分历史。同一时刻只留一条。
func (s *Service) pushNodeScoreHistoryLocked(tag, condition string, p NodeScorePoint) {
	if p.At <= 0 {
		return
	}
	if s.data.NodeHist == nil {
		s.data.NodeHist = map[string][]NodeScorePoint{}
	}
	k := scoreKey("node-history", tag, condition)
	list := s.data.NodeHist[k]
	if n := len(list); n > 0 && list[n-1].At >= p.At {
		return
	}
	list = append(list, p)
	if len(list) > maxNodeHistory {
		list = list[len(list)-maxNodeHistory:]
	}
	s.data.NodeHist[k] = list
	s.dirty = true
}

// nodeScoreHistoryLocked 取一个节点的评分历史(旧→新),只返最后 limit 条。
func (s *Service) nodeScoreHistoryLocked(tag, condition string, limit int) []NodeScorePoint {
	list := s.data.NodeHist[scoreKey("node-history", tag, condition)]
	if len(list) > limit {
		list = list[len(list)-limit:]
	}
	out := make([]NodeScorePoint, len(list))
	copy(out, list)
	return out
}

// trimScoresLocked 在表过大时丢掉最旧的一半,别让路由器闪存被这张表撑爆。
func (s *Service) trimScoresLocked() {
	if len(s.data.Last) < maxScores {
		return
	}
	type kv struct {
		k  string
		at int64
	}
	all := make([]kv, 0, len(s.data.Last))
	for k, v := range s.data.Last {
		all = append(all, kv{k: k, at: v.At})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
	for _, e := range all[:len(all)/2] {
		delete(s.data.Last, e.k)
	}
}

func (s *Service) nodeLocked(name string) nodeHours {
	n := s.data.Nodes[name]
	if n == nil {
		if len(s.data.Nodes) >= maxNames {
			return nil
		}
		n = nodeHours{}
		s.data.Nodes[name] = n
	}
	return n
}

func validName(name string) bool {
	return name != "" && len([]rune(name)) <= maxNameLen
}

// ObserveLatency 记一次节点延迟检测;delay==0 表示失败,delay<0 不记。
// 时刻不在 24 小时窗口里、或不比同一整点里最近一次更晚(重复、乱序)的样本忽略。节点组的样本不要传进来。
func (s *Service) ObserveLatency(name string, at time.Time, delay int) {
	name = strings.TrimSpace(name)
	if !validName(name) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	n := s.nodeLocked(name)
	if n == nil {
		return
	}
	if n.recordProbe(at.UnixMilli(), delay, s.now().UnixMilli()) {
		s.dirty = true
		s.version++ // 有新探测结果,查询缓存作废
		if s.probeRev == nil {
			s.probeRev = map[string]uint64{}
		}
		s.probeRev[name]++
	} else if len(n) == 0 {
		delete(s.data.Nodes, name)
	}
}

func isLoopback(src string) bool {
	return src == "127.0.0.1" || src == "::1" || strings.HasPrefix(src, "127.")
}

func leaf(chains []string) string {
	if len(chains) == 0 {
		return ""
	}
	return chains[0]
}

func (s *Service) resolveKnown(ctx context.Context, now time.Time) {
	if s.Catalog == nil || (s.known != nil && now.Sub(s.knownAt) < resolveEvery) {
		return
	}
	subs, err := s.Catalog(ctx)
	if err != nil {
		return
	}
	m := map[string]bool{}
	for _, sub := range subs {
		for _, n := range sub.Nodes {
			m[n.Tag] = true
		}
	}
	s.known, s.knownAt = m, now
}

// Tick 读一次内核连接,把这一轮的流量增量记进去。第一次只记基线。
// 使用时长按「这一轮有字节增量」把最近一段时间(最多 10 秒)铺成 2 秒一格的活跃槽位。
func (s *Service) Tick(ctx context.Context) error {
	if s.Conns == nil {
		return nil
	}
	snap, err := s.Conns(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	now := s.now()
	if err != nil {
		s.have = false
		return err
	}
	seen := make(map[string][2]int64, len(snap.Conns))
	if !s.have {
		for _, k := range snap.Conns {
			seen[k.ID] = [2]int64{k.Upload, k.Download}
		}
		s.have, s.prevAt, s.seen = true, now, seen
		return nil
	}
	iv := s.Interval
	if iv <= 0 {
		iv = tickInterval
	}
	elapsed := now.Sub(s.prevAt)
	if elapsed <= 0 || elapsed > 3*iv {
		elapsed = iv
	}
	s.resolveKnown(ctx, now)
	direct := map[string]bool{}
	for _, t := range snap.DirectTags {
		direct[t] = true
	}
	type delta struct{ up, down int64 }
	nodes := map[string]*delta{}
	for _, k := range snap.Conns {
		seen[k.ID] = [2]int64{k.Upload, k.Download}
		if isLoopback(k.Source) {
			continue // 面板自己的探测(测速、站点延迟、路由测试)不算使用
		}
		tag := leaf(k.Chains)
		if tag == "" || direct[tag] {
			continue
		}
		if s.known != nil && !s.known[tag] {
			continue
		}
		prev, old := s.seen[k.ID]
		up, down := k.Upload-prev[0], k.Download-prev[1]
		if !old || up < 0 || down < 0 {
			up, down = k.Upload, k.Download
		}
		if up == 0 && down == 0 {
			continue
		}
		d := nodes[tag]
		if d == nil {
			d = &delta{}
			nodes[tag] = d
		}
		d.up += up
		d.down += down
	}
	s.seen, s.prevAt = seen, now
	if len(nodes) == 0 {
		return nil
	}
	for tag, d := range nodes {
		if n := s.nodeLocked(tag); n != nil {
			n.recordTraffic(now.UnixMilli(), d.up, d.down, elapsed.Milliseconds())
			s.dirty = true
		}
	}
	s.version++ // 有新的流量写入,查询缓存作废
	return nil
}

// Flush 把有变化的数据落盘(同时丢掉窗口外的整点)。
func (s *Service) Flush(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if !s.dirty || s.Store == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()
	for k, n := range s.data.Nodes {
		if !n.trim(nowMs) {
			delete(s.data.Nodes, k)
		}
	}
	s.data.UpdatedAt = nowMs
	if err := s.Store.Save(fileName, s.data); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// Run 每隔一小段时间读一次内核连接、每分钟把有变化的数据落盘,直到 ctx 结束(结束前再落盘一次)。
func (s *Service) Run(ctx context.Context) {
	iv := s.Interval
	if iv <= 0 {
		iv = tickInterval
	}
	tick := time.NewTicker(iv)
	defer tick.Stop()
	flush := time.NewTicker(flushInterval)
	defer flush.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.Flush(fctx); err != nil {
				slog.Warn("节点质量:退出前写盘失败", "error", err)
			}
			cancel()
			return
		case <-tick.C:
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			start := time.Now()
			_ = s.Tick(cctx) // 内核没起来读不到时不报错、不记
			taskmetrics.Observe("quality.tick", time.Since(start), nil)
			cancel()
		case <-flush.C:
			// 每分钟记录一次后台评分快照（526 的定期快照；评分曲线/节点分按修订复用缓存）。
			sctx, scancel := context.WithTimeout(ctx, 8*time.Second)
			_ = s.Snapshot(sctx)
			scancel()
			fctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := s.Flush(fctx); err != nil {
				slog.Warn("节点质量:写盘失败", "error", err)
			}
			cancel()
		}
	}
}
