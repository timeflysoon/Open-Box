package nodequality

import (
	"sort"

	"github.com/timeflysoon/Open-Box/backend/internal/scoreweights"
)

// curveBucketMs 是订阅评分回放的采样桶：5 分钟一个桶，每个有探测的桶取桶内最新探测时刻。
// 与 526 的 replaySubscriptionCurve 一致：拿成员节点保存的 24 小时探测历史重建订阅评分曲线。
const curveBucketMs = 5 * 60 * 1000

// replaySubscriptionCurveLocked 从成员节点的历史探测/带宽重建订阅评分曲线（旧→新，最多 maxHistory 点）。
// 调用方须持有 s.mu。
func (s *Service) replaySubscriptionCurveLocked(uniq []NodeInfo, nowMs, periodMs int64, weights scoreweights.Weights, fresh int64, bw map[string][]BWSample) []scorePoint {
	windowMs := int64(windowHours) * hourMs
	buckets := map[int64]int64{}
	for _, ni := range uniq {
		for _, hd := range s.data.Nodes[ni.Tag] {
			if hd == nil {
				continue
			}
			for _, p := range hd.Probes {
				if p[0] > nowMs || nowMs-p[0] >= windowMs {
					continue
				}
				b := p[0] / curveBucketMs
				if p[0] > buckets[b] {
					buckets[b] = p[0]
				}
			}
		}
	}
	if len(buckets) == 0 {
		return nil
	}
	keys := make([]int64, 0, len(buckets))
	for b := range buckets {
		keys = append(keys, b)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	if len(keys) > maxHistory {
		keys = keys[len(keys)-maxHistory:]
	}
	out := make([]scorePoint, 0, len(keys))
	for _, b := range keys {
		at := buckets[b]
		rows := make([]nodeRow, 0, len(uniq))
		for _, ni := range uniq {
			sm := summarizeAt(s.data.Nodes[ni.Tag], at)
			dl := downloadOf(bw[ni.Tag], at, periodMs)
			ev := evaluate(sm, dl, at, periodMs, fresh, weights)
			rows = append(rows, nodeRow{ev: ev})
		}
		ag := aggregateNodes(rows)
		if ag.Coverage >= minCoverage && ag.Score != nil {
			out = append(out, scorePoint{At: at, Score: *ag.Score, Provisional: ag.Provisional})
		}
	}
	return out
}

// summarizeAt 按历史时刻 at 汇总节点探测（窗口为 at 往前 24 小时），与当前 summarize 的
// 中位数/抖动口径一致，但只统计截至 at 的探测，供评分曲线回放使用。
func summarizeAt(n nodeHours, at int64) summary {
	var sm summary
	if len(n) == 0 {
		return sm
	}
	windowMs := int64(windowHours) * hourMs
	hrs := make([]int64, 0, len(n))
	for h := range n {
		if h >= hourOf(at-windowMs) {
			hrs = append(hrs, h)
		}
	}
	sort.Slice(hrs, func(i, j int) bool { return hrs[i] < hrs[j] })
	var lats, jits []float64
	var prev [2]int64
	havePrev := false
	for _, h := range hrs {
		d := n[h]
		if d == nil {
			continue
		}
		for _, p := range d.Probes {
			if p[0] > at || at-p[0] >= windowMs {
				continue
			}
			ok := p[1] > 0
			if ok {
				sm.Success++
				lats = append(lats, float64(p[1]))
				if havePrev && prev[1] > 0 && p[0]-prev[0] < jitterGapMs {
					diff := p[1] - prev[1]
					if diff < 0 {
						diff = -diff
					}
					jits = append(jits, float64(diff))
				}
			} else {
				sm.Failure++
			}
			if sm.FirstAt == 0 || p[0] < sm.FirstAt {
				sm.FirstAt = p[0]
			}
			if p[0] >= sm.LastAt {
				sm.LastAt, sm.LastOK = p[0], ok
			}
			prev, havePrev = p, true
		}
	}
	if len(lats) > maxKeep {
		lats = lats[len(lats)-maxKeep:]
	}
	if len(jits) > maxKeep {
		jits = jits[len(jits)-maxKeep:]
	}
	sm.Latency, sm.LatencyCount = median(lats), len(lats)
	sm.Jitter, sm.JitterCount = meanOf(jits), len(jits)
	return sm
}

// mergeScoreHistory 合并持久历史、回放曲线和当前点；同一 at 保留已有/当前点，最多 limit 条。
func mergeScoreHistory(existing, replay []scorePoint, current *scorePoint, limit int) []scorePoint {
	byAt := map[int64]scorePoint{}
	for _, p := range replay {
		if p.At > 0 {
			byAt[p.At] = p
		}
	}
	for _, p := range existing {
		if p.At > 0 {
			byAt[p.At] = p
		}
	}
	if current != nil && current.At > 0 {
		byAt[current.At] = *current
	}
	if len(byAt) == 0 {
		return nil
	}
	keys := make([]int64, 0, len(byAt))
	for at := range byAt {
		keys = append(keys, at)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	if limit > 0 && len(keys) > limit {
		keys = keys[len(keys)-limit:]
	}
	out := make([]scorePoint, 0, len(keys))
	for _, at := range keys {
		out = append(out, byAt[at])
	}
	return out
}

// replaceScoreHistoryLocked 用合并后的曲线替换订阅评分历史（最多 60 点），并标记待落盘。
func (s *Service) replaceScoreHistoryLocked(id, condition string, pts []scorePoint) {
	k := scoreKey("subscription-history", id, condition)
	if len(pts) == 0 {
		if _, ok := s.data.Hist[k]; ok {
			delete(s.data.Hist, k)
			s.dirty = true
		}
		return
	}
	if len(pts) > maxHistory {
		pts = pts[len(pts)-maxHistory:]
	}
	old := s.data.Hist[k]
	same := len(old) == len(pts)
	if same {
		for i := range pts {
			if old[i] != pts[i] {
				same = false
				break
			}
		}
	}
	if same {
		return
	}
	if s.data.Hist == nil {
		s.data.Hist = map[string][]scorePoint{}
	}
	s.data.Hist[k] = append([]scorePoint{}, pts...)
	s.dirty = true
}
