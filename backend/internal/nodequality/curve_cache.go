package nodequality

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"hash/fnv"
	"math"
	"sort"
)

// maxCurveCache 是订阅评分结果缓存的条目上限（对齐上游 v0.1.526 的 64 条 LRU）。
const maxCurveCache = 64

// maxSummaryCache 是节点探测汇总缓存的上限，避免目录长期变化时无界增长。
const maxSummaryCache = 20000

// curveCacheKey 是订阅评分结果/曲线的复用键。
// 与上游 526 的 qualitySubCurveCacheBaseKey 同一思路：订阅与条件、成员集合、
// 每节点探测修订、每节点带宽历史指纹、配置代号；流量统计不属于评分输入，不进 key。
type curveCacheKey struct {
	subID     string
	condition string
	hour      int64
	gen       uint64
	members   [32]byte
	probes    uint64
	bandwidth uint64
}

// curveNodeCache 是一个节点在缓存时刻算出的评分结果。
type curveNodeCache struct {
	tag        string
	ev         evaluated
	scoreAt    int64
	scoreStale bool
	dl         download
	hasDL      bool
	probe      summary // 仅探测侧字段，用于校验时间推进后汇总未变
}

// curveCacheEntry 是一次订阅评分（节点分、订阅汇总、评分历史）的完整复用结果。
type curveCacheEntry struct {
	key           curveCacheKey
	nodes         []curveNodeCache
	ag            aggregate
	history       []scorePoint
	subScoreAt    int64
	subScoreStale bool
	persisted     bool
}

// summaryCacheEntry 是单个节点的探测侧汇总缓存（不含流量字段，流量每次查询按小时槽位刷新）。
type summaryCacheEntry struct {
	rev    uint64
	hour   int64
	sm     summary
	oldest int64
	next   int64
}

// curveKeyFor 生成订阅的复用键。
func (s *Service) curveKeyFor(sub Subscription, uniq []NodeInfo, cond string, nowMs int64, bw map[string][]BWSample) curveCacheKey {
	k := curveCacheKey{
		subID:     sub.ID,
		condition: cond,
		hour:      hourOf(nowMs),
		gen:       s.cfgGen,
	}
	// 成员集合：tag + protocol + region 排序后哈希，改名/换协议/换区域都会换 key。
	lines := make([]string, 0, len(uniq))
	seen := make(map[string]bool, len(uniq))
	for _, n := range uniq {
		if seen[n.Tag] {
			continue
		}
		seen[n.Tag] = true
		lines = append(lines, n.Tag+"\x00"+n.Protocol+"\x00"+n.Region)
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{0})
	}
	copy(k.members[:], h.Sum(nil))

	// 每节点探测修订：只有目标节点的新探测会让它变化。
	tags := make([]string, 0, len(seen))
	for tag := range seen {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	ph := fnv.New64a()
	var buf [8]byte
	for _, tag := range tags {
		_, _ = ph.Write([]byte(tag))
		_, _ = ph.Write([]byte{0})
		binary.LittleEndian.PutUint64(buf[:], s.probeRev[tag])
		_, _ = ph.Write(buf[:])
	}
	k.probes = ph.Sum64()

	// 每节点带宽历史指纹：样本时间/速度/失败/下限任一变化都会换 key。
	bh := fnv.New64a()
	for _, tag := range tags {
		_, _ = bh.Write([]byte(tag))
		_, _ = bh.Write([]byte{0})
		for _, smp := range bw[tag] {
			binary.LittleEndian.PutUint64(buf[:], uint64(smp.At))
			_, _ = bh.Write(buf[:])
			binary.LittleEndian.PutUint64(buf[:], math.Float64bits(smp.Mbps))
			_, _ = bh.Write(buf[:])
			if smp.Failed {
				_, _ = bh.Write([]byte{1})
			} else {
				_, _ = bh.Write([]byte{0})
			}
			if smp.LowerBound {
				_, _ = bh.Write([]byte{1})
			} else {
				_, _ = bh.Write([]byte{0})
			}
		}
	}
	k.bandwidth = bh.Sum64()
	return k
}

// prevCurveHistoryLocked 找同一订阅/条件/成员集合上一次缓存的结果历史（探测修订变化导致 miss 时
// 可直接在其基础上追加当前点，不必每次重放整条历史曲线）。调用方须持有 s.mu。
func (s *Service) prevCurveHistoryLocked(subID, condition string, members [32]byte) []scorePoint {
	for k, elem := range s.curveCache {
		if elem == nil || k.subID != subID || k.condition != condition || k.members != members || k.gen != s.cfgGen {
			continue
		}
		if entry, ok := elem.Value.(*curveCacheEntry); ok && entry != nil && len(entry.history) > 0 {
			return append([]scorePoint{}, entry.history...)
		}
	}
	return nil
}

// getCurveLocked 查订阅评分缓存；命中时把条目移到 LRU 队首。调用方须持有 s.mu。
func (s *Service) getCurveLocked(k curveCacheKey) (*curveCacheEntry, bool) {
	elem, ok := s.curveCache[k]
	if !ok || elem == nil {
		return nil, false
	}
	entry, _ := elem.Value.(*curveCacheEntry)
	if entry == nil {
		delete(s.curveCache, k)
		if s.curveLRU != nil {
			s.curveLRU.Remove(elem)
		}
		return nil, false
	}
	if s.curveLRU != nil {
		s.curveLRU.MoveToFront(elem)
	}
	return entry, true
}

// putCurveLocked 写入订阅评分缓存；同 key 覆盖，超出上限淘汰最久未使用条目。调用方须持有 s.mu。
func (s *Service) putCurveLocked(entry *curveCacheEntry) {
	if entry == nil {
		return
	}
	if s.curveCache == nil {
		s.curveCache = map[curveCacheKey]*list.Element{}
	}
	if s.curveLRU == nil {
		s.curveLRU = list.New()
	}
	if elem, ok := s.curveCache[entry.key]; ok && elem != nil {
		elem.Value = entry
		s.curveLRU.MoveToFront(elem)
		return
	}
	elem := s.curveLRU.PushFront(entry)
	s.curveCache[entry.key] = elem
	for s.curveLRU.Len() > maxCurveCache {
		back := s.curveLRU.Back()
		if back == nil {
			break
		}
		s.curveLRU.Remove(back)
		if old, ok := back.Value.(*curveCacheEntry); ok {
			delete(s.curveCache, old.key)
		}
	}
}

// ClearCurveCache 清空订阅评分结果/曲线缓存（对齐 526 的 clearCurveCache）。
// store 的 nodes/subscriptions/profile 写入后调用；配置代号递增，防止清空瞬间的并发写入回填旧结果。
func (s *Service) ClearCurveCache() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfgGen++
	s.curveCache = nil
	s.curveLRU = nil
}

// CachedCurveCount 返回当前订阅评分缓存条目数（测试与诊断用）。
func (s *Service) CachedCurveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.curveCache)
}

// summaryForQueryLocked 取节点探测汇总（按 probeRev+小时缓存），再按本次时间片刷新流量字段并并入 union。
// 调用方须持有 s.mu。
func (s *Service) summaryForQueryLocked(tag string, nowMs int64, union map[int64][]byte) summary {
	hours := s.data.Nodes[tag]
	if len(hours) == 0 {
		return summary{}
	}
	hour := hourOf(nowMs)
	if s.sumCache == nil {
		s.sumCache = map[string]summaryCacheEntry{}
	}
	windowMs := int64(windowHours) * hourMs
	entry, ok := s.sumCache[tag]
	valid := ok && entry.rev == s.probeRev[tag] && entry.hour == hour
	if valid && entry.oldest != 0 && nowMs-entry.oldest >= windowMs {
		valid = false // 有探测滑出 24 小时窗口
	}
	if valid && entry.next != 0 && nowMs >= entry.next {
		valid = false // 有之前未到时间的探测进入窗口
	}
	if !valid {
		sm, oldest, next := hours.summarizeProbesBounds(nowMs)
		if len(s.sumCache) >= maxSummaryCache {
			s.sumCache = map[string]summaryCacheEntry{}
		}
		entry = summaryCacheEntry{rev: s.probeRev[tag], hour: hour, sm: sm, oldest: oldest, next: next}
		s.sumCache[tag] = entry
	}
	sm := entry.sm
	sm.Up, sm.Down, sm.ActiveMs = hours.trafficTotals(nowMs, union)
	return sm
}

func samePtrFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameProbeSummary(a, b summary) bool {
	return a.Success == b.Success && a.Failure == b.Failure &&
		a.FirstAt == b.FirstAt && a.LastAt == b.LastAt && a.LastOK == b.LastOK &&
		a.LatencyCount == b.LatencyCount && a.JitterCount == b.JitterCount &&
		samePtrFloat(a.Latency, b.Latency) && samePtrFloat(a.Jitter, b.Jitter)
}

// curveEntryValid 校验缓存结果在当前时间下仍然准确：
// 节点状态（健康/过期/失败）、探测侧汇总和带宽下载汇总必须与缓存时刻一致；流量字段不进缓存，单独刷新。
func curveEntryValid(entry *curveCacheEntry, uniq []NodeInfo, sms []summary, dls []*download, nowMs, freshMs int64) bool {
	if entry == nil || len(entry.nodes) != len(uniq) || len(sms) != len(uniq) || len(dls) != len(uniq) {
		return false
	}
	for i := range uniq {
		n := &entry.nodes[i]
		if n.tag != uniq[i].Tag {
			return false
		}
		if !sameProbeSummary(n.probe, sms[i]) {
			return false
		}
		if n.ev.State != stateFromSummary(sms[i], nowMs, freshMs) {
			return false
		}
		has := dls[i] != nil
		if has != n.hasDL {
			return false
		}
		if has && *dls[i] != n.dl {
			return false
		}
	}
	return true
}
