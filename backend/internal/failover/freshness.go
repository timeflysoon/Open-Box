package failover

import "time"

// decideState 记录 decide 会改动的运行字段，供「目标结果太旧 → 强制复测 → 重新决策」时回滚第一次决策的副作用。
// decide 会累加 failStreak / 设置 upSince / primaryUpSince / 改 reorder 状态；同一轮不能重复计入。
type decideState struct {
	curLane        string
	curSince       time.Time
	primaryUpSince time.Time
	lanes          map[string]laneDecideState
	reorder        *Reorder
}

type laneDecideState struct {
	upSince    time.Time
	failStreak int
}

func (gr *groupRT) snapshotDecideState() decideState {
	st := decideState{
		curLane: gr.curLane, curSince: gr.curSince, primaryUpSince: gr.primaryUpSince,
		lanes: make(map[string]laneDecideState, len(gr.lanes)),
	}
	for id, rt := range gr.lanes {
		if rt != nil {
			st.lanes[id] = laneDecideState{upSince: rt.upSince, failStreak: rt.failStreak}
		}
	}
	if gr.reorder != nil {
		r := *gr.reorder
		st.reorder = &r
	}
	return st
}

func (gr *groupRT) restoreDecideState(st decideState) {
	gr.curLane, gr.curSince, gr.primaryUpSince = st.curLane, st.curSince, st.primaryUpSince
	for id, ls := range st.lanes {
		if rt := gr.lanes[id]; rt != nil {
			rt.upSince, rt.failStreak = ls.upSince, ls.failStreak
		}
	}
	if st.reorder != nil {
		r := *st.reorder
		gr.reorder = &r
	} else {
		gr.reorder = nil
	}
}

// staleTargetProbes 检查决策要切过去的目标页签最近一次通过结果是否还新鲜（513：30 秒）。
// 返回需要强制现网复测的节点项；空表示结果够新或目标页签不是 up，不需要额外复测。
func (gr *groupRT) staleTargetProbes(laneID string, proxies map[string]ProxyState, now time.Time) []probeItem {
	if laneID == "" {
		return nil
	}
	var lane *Lane
	for i := range gr.g.Lanes {
		if gr.g.Lanes[i].ID == laneID {
			lane = &gr.g.Lanes[i]
			break
		}
	}
	if lane == nil || lane.Mode == "empty" || gr.healthOf(lane.ID) != "up" {
		return nil
	}
	rt := gr.lanes[lane.ID]
	// 先看决定这个页签健康的节点（urltest 看所有通过节点，selector 看内核当前选中节点，single 看唯一节点）。
	var check []string
	switch lane.Mode {
	case "single":
		if len(lane.Valid) > 0 {
			check = []string{lane.Valid[0]}
		}
	case "selector":
		if rt != nil && rt.kernelNow != "" {
			check = []string{rt.kernelNow}
		} else if n := laneNow(*lane, proxies); n != "" {
			check = []string{n}
		} else {
			check = append([]string(nil), lane.Valid...)
		}
	case "urltest":
		for _, t := range lane.Valid {
			if r, ok := gr.nodes[t]; ok && r.OK != nil && *r.OK {
				check = append(check, t)
			}
		}
		if len(check) == 0 {
			check = append([]string(nil), lane.Valid...)
		}
	default:
		check = append([]string(nil), lane.Valid...)
	}
	if len(check) == 0 {
		return nil
	}
	fresh := false
	for _, t := range check {
		if r, ok := gr.nodes[t]; ok && r.OK != nil && *r.OK && r.At > 0 && now.Sub(time.UnixMilli(r.At)) <= backupFreshness {
			fresh = true
			break
		}
		if pt, ok := proxies[t]; ok && pt.Latest != nil && pt.Latest.Delay > 0 && now.Sub(pt.Latest.At) <= backupFreshness {
			fresh = true
			break
		}
	}
	if fresh {
		return nil
	}
	// 超过 30 秒没有新的通过结果：强制复测目标页签真正会用到的节点（selector 只测当前选中，
	// urltest 测全部有效节点后再让内核重选）。
	tags := recheckTargets(*lane, laneTargetRef(*lane), proxies)
	if len(tags) == 0 {
		tags = append([]string(nil), lane.Valid...)
	}
	items := make([]probeItem, 0, len(tags))
	seen := map[string]bool{}
	for _, t := range tags {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		var since time.Time
		if r, ok := gr.nodes[t]; ok && r.At > 0 {
			since = time.UnixMilli(r.At)
		} else if pt, ok := proxies[t]; ok && pt.Latest != nil && !pt.Latest.At.IsZero() {
			since = pt.Latest.At
		}
		items = append(items, probeItem{tag: t, force: true, since: since, priority: "critical"})
	}
	return items
}
