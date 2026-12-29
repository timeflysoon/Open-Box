package nodequality

import (
	"sort"

	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
)

// buildSubscriptionLocked 计算一个订阅的节点分、订阅汇总与评分历史，并复用 v0.1.522 的评分结果缓存。
// 调用方须持有 s.mu；bw/hist 已在拿锁前取好，避免与观察钩子互等锁。
func (s *Service) buildSubscriptionLocked(q Query, sub Subscription, nowMs, periodMs int64, weights scoreweights.Weights, fresh int64, bw map[string][]BWSample, hist []HistSample, nodeCond string) SubscriptionQuality {
	// 成员去重：保持原有节点顺序（重复 tag 只算一次，与旧逻辑一致）。
	uniq := make([]NodeInfo, 0, len(sub.Nodes))
	seenTag := map[string]bool{}
	for _, ni := range sub.Nodes {
		if seenTag[ni.Tag] {
			continue
		}
		seenTag[ni.Tag] = true
		uniq = append(uniq, ni)
	}
	tags := make([]string, 0, len(uniq))
	for _, ni := range uniq {
		tags = append(tags, ni.Tag)
	}
	sort.Strings(tags)
	subCond := subscriptionCondition(nodeCond, tags)

	// 节点探测汇总（按节点修订+小时复用；流量字段每次按小时槽位刷新并并入 union）。
	union := map[int64][]byte{}
	sms := make([]summary, len(uniq))
	dls := make([]*download, len(uniq))
	for i, ni := range uniq {
		sms[i] = s.summaryForQueryLocked(ni.Tag, nowMs, union)
		dls[i] = downloadOf(bw[ni.Tag], nowMs, periodMs)
	}

	key := s.curveKeyFor(sub, uniq, subCond, nowMs, bw)
	entry, hit := s.getCurveLocked(key)
	if hit && curveEntryValid(entry, uniq, sms, dls, nowMs, fresh) {
		s.curveHits++
		ag := entry.ag
		var up, down int64
		for i := range sms {
			up += sms[i].Up
			down += sms[i].Down
		}
		ag.Up, ag.Down = up, down
		return s.finishSubscriptionLocked(q, sub, uniq, sms, bw, hist, nowMs, entry.nodes, ag, entry.history, entry.subScoreAt, entry.subScoreStale, subCond, union, false)
	}
	s.curveMisses++
	prevHistory := s.prevCurveHistoryLocked(sub.ID, subCond, key.members)

	// 未命中：按原算法计算（并写 Last/NodeHist/Hist，与旧行为一致）。
	nodeRes := make([]curveNodeCache, len(uniq))
	downTags := map[string]bool{}
	for i, ni := range uniq {
		sm := sms[i]
		dl := dls[i]
		ev := evaluate(sm, dl, nowMs, periodMs, fresh, weights)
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
		nc := curveNodeCache{tag: ni.Tag, ev: ev, scoreAt: scoreAt, scoreStale: scoreStale, hasDL: dl != nil, probe: sm}
		if dl != nil {
			nc.dl = *dl
		}
		nodeRes[i] = nc
	}

	rows := make([]nodeRow, len(uniq))
	for i := range uniq {
		rows[i] = nodeRow{ev: nodeRes[i].ev, up: sms[i].Up, down: sms[i].Down}
	}
	ag := aggregateNodes(rows)
	// 订阅整体分数的沿用(对齐上游 v0.1.462):
	//   1) 覆盖率够且算出了分 → 记住这一份,scoreAt 取「这一轮最早可以用到的时刻」;
	//   2) 覆盖率不够 / 没有分 → 用上一次的(grade 一起),标 stale;
	//   3) 没有 last,但本轮有节点沿用了旧分或有节点最近一次探测失败 → 按「失败的当 down、沿用的当 healthy」重算一次,
	//      算得出来就用,仍标 stale。这样内核停掉 / 全部超时时,卡片上不会整段消失。
	var scoreAt int64
	var scoreStale bool
	var current *scorePoint
	if ag.Coverage >= minCoverage && ag.Score != nil {
		for i := range nodeRes {
			st := nodeRes[i].ev.State
			if st != "healthy" && st != "down" {
				continue
			}
			if nodeRes[i].scoreAt > scoreAt {
				scoreAt = nodeRes[i].scoreAt
			}
			if sms[i].LastAt > scoreAt {
				scoreAt = sms[i].LastAt
			}
		}
		s.rememberScoreLocked("subscription", sub.ID, subCond, lastScore{At: scoreAt, Score: *ag.Score, Grade: ag.Grade, Provisional: ag.Provisional})
		current = &scorePoint{At: scoreAt, Score: *ag.Score, Provisional: ag.Provisional}
	} else if ls, ok := s.lastScoreLocked("subscription", sub.ID, subCond); ok {
		sc := ls.Score
		ag.Score, ag.Grade, ag.Provisional = &sc, ls.Grade, ls.Provisional
		scoreAt, scoreStale = ls.At, true
	} else {
		anyStale := false
		for i := range nodeRes {
			if nodeRes[i].scoreStale || (nodeRes[i].ev.State == "stale" && downTags[nodeRes[i].tag]) {
				anyStale = true
				break
			}
		}
		if anyStale {
			rows2 := append([]nodeRow(nil), rows...)
			for i := range nodeRes {
				if i >= len(rows2) {
					break
				}
				if downTags[nodeRes[i].tag] {
					rows2[i].ev.State, rows2[i].ev.Score = "down", nil
				} else if nodeRes[i].scoreStale {
					rows2[i].ev.State = "healthy"
				}
			}
			if ag2 := aggregateNodes(rows2); ag2.Score != nil {
				ag.Score = ag2.Score
				for i := range nodeRes {
					if nodeRes[i].scoreAt > scoreAt {
						scoreAt = nodeRes[i].scoreAt
					}
					if downTags[nodeRes[i].tag] && sms[i].LastAt > scoreAt {
						scoreAt = sms[i].LastAt
					}
				}
				scoreStale = true
			}
		}
	}

	// 订阅评分曲线回放/合并（对齐 526 的 replaySubscriptionCurve + mergeSubscriptionScoreHistory）：
	//   - 第一次缓存 miss（含配置条件变化、重启、清空缓存）：从成员节点 24h 探测历史回放 5 分钟桶曲线，
	//     与已有持久历史和当前点合并，取最新 60 点并落盘；
	//   - 后续探测修订变化导致的 miss：复用上一次同订阅同条件缓存的历史，只追加当前点，避免重复回放；
	//   - 无新点评分（stale/fallback）时只补历史曲线，不虚增当前点。
	existing := s.scoreHistoryLocked(sub.ID, subCond)
	base := existing
	if prevHistory != nil {
		base = prevHistory
	} else {
		replay := s.replaySubscriptionCurveLocked(uniq, nowMs, periodMs, weights, fresh, bw)
		base = mergeScoreHistory(existing, replay, nil, maxHistory)
	}
	merged := mergeScoreHistory(base, nil, current, maxHistory)
	if len(merged) > 0 || len(existing) > 0 {
		s.replaceScoreHistoryLocked(sub.ID, subCond, merged)
	}
	history := append([]scorePoint{}, merged...)
	// 同一订阅评分缓存的 entry.history 返回副本；缓存里保持独立切片，避免应答被调用方改写污染缓存。
	s.putCurveLocked(&curveCacheEntry{
		key: key, nodes: nodeRes, ag: ag, history: append([]scorePoint{}, history...),
		subScoreAt: scoreAt, subScoreStale: scoreStale, persisted: true,
	})
	return s.finishSubscriptionLocked(q, sub, uniq, sms, bw, hist, nowMs, nodeRes, ag, history, scoreAt, scoreStale, subCond, union, true)
}

// finishSubscriptionLocked 把节点结果、订阅汇总与历史组装成响应，并按需附带详情图表。
func (s *Service) finishSubscriptionLocked(q Query, sub Subscription, uniq []NodeInfo, sms []summary, bw map[string][]BWSample, hist []HistSample, nowMs int64, nodeRes []curveNodeCache, ag aggregate, history []scorePoint, scoreAt int64, scoreStale bool, subCond string, union map[int64][]byte, _ bool) SubscriptionQuality {
	fresh := defaultFreshMs
	if s.FreshFor > 0 {
		fresh = s.FreshFor.Milliseconds()
	}
	nodes := make([]Node, 0, len(uniq))
	for i, ni := range uniq {
		sm := sms[i]
		nr := nodeRes[i]
		ev := nr.ev
		age := int64(0)
		if sm.LastAt > 0 && nowMs >= sm.LastAt {
			age = nowMs - sm.LastAt
		}
		n := Node{
			Availability: ev.Availability, Latency: ev.Latency, Jitter: ev.Jitter, Download: ev.Download,
			State: ev.State, Score: ev.Score, ScoreAt: nr.scoreAt, ScoreStale: nr.scoreStale,
			Provisional: ev.Provisional, Checks: ev.Checks,
			FirstAt: sm.FirstAt, LastAt: sm.LastAt, DownloadAt: ev.DownloadAt,
			LowerBound: ev.LowerBound, DownloadStale: ev.DownloadStale, DownloadFailed: ev.DownloadFailed,
			FreshMs: fresh, LastProbeOK: sm.LastOK, SampleAgeMs: age,
			ActiveMs: sm.ActiveMs, Up: sm.Up, Down: sm.Down,
			Tag: ni.Tag, Protocol: ni.Protocol, Region: ni.Region, Inactive: !sub.Enabled,
		}
		if q.Details == sub.ID && q.Node == ni.Tag {
			hours := s.data.Nodes[ni.Tag]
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
	var active int64
	for _, b := range union {
		active += popcountMs(b)
	}
	sq := SubscriptionQuality{
		ID: sub.ID, Name: sub.Name, Mode: sub.Mode, Enabled: sub.Enabled, BandwidthCheck: sub.BandwidthCheck,
		Total: ag.Total, Usable: ag.Usable, Failed: ag.Failed, Unknown: ag.Unknown, Assessed: ag.Assessed,
		Coverage: ag.Coverage, Score: ag.Score, ScoreAt: scoreAt, ScoreStale: scoreStale,
		ScoreHistory: append([]scorePoint{}, history...),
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
	return sq
}
