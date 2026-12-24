package failover

import (
	"context"
	"time"
)

func (gr *groupRT) assessLanes(ctx context.Context, m *Manager, proxies map[string]ProxyState, plan roundPlan, startedAt time.Time, allowReselect bool) ([]laneAssess, string) {
	g := gr.g
	m.mu.Lock()
	nodes := make(map[string]NodeResult, len(gr.nodes))
	for k, v := range gr.nodes {
		nodes[k] = v
	}
	m.mu.Unlock()

	// 1. 先算出每个页签这轮的通过节点 / 是否全失败
	type pre struct {
		okNodes   []string
		allFailed bool
	}
	pres := make(map[string]pre, len(g.Lanes))
	needReselect := false
	for _, l := range g.Lanes {
		if l.Mode != "urltest" || l.SubTag == nil {
			continue
		}
		p := pre{allFailed: len(l.Valid) > 0}
		for _, t := range l.Valid {
			r, has := nodes[t]
			if has && r.OK != nil && *r.OK {
				p.okNodes = append(p.okNodes, t)
			}
			if !has || r.OK == nil || *r.OK {
				p.allFailed = false
			}
		}
		pres[l.ID] = p
		if len(p.okNodes) > 0 {
			needReselect = true
		}
	}
	// 2. 有节点通过的多节点页签:让内核按已有结果重选(不重新测),再读回它实际选中的
	//    513 真机对照(526):强制复测通过后的重新评估不再多发一次 reselect。
	if needReselect && allowReselect {
		for _, l := range g.Lanes {
			if l.Mode != "urltest" || l.SubTag == nil || len(pres[l.ID].okNodes) == 0 {
				continue
			}
			_ = m.k.Reselect(ctx, *l.SubTag, plan.url, plan.timeout, plan.expected)
		}
		if fresh, err := m.k.Proxies(ctx); err == nil {
			proxies = fresh
		}
	}

	// 3. 判每个页签的健康
	out := make([]laneAssess, 0, len(g.Lanes))
	for _, l := range g.Lanes {
		a := laneAssess{id: l.ID, nodes: map[string]NodeResult{}}
		for _, t := range l.Valid {
			if r, ok := nodes[t]; ok {
				a.nodes[t] = r
			}
		}
		if l.Mode == "empty" {
			a.health = "down"
			out = append(out, a)
			continue
		}
		if plan.url == "" {
			a.health = "unknown"
			out = append(out, a)
			continue
		}
		switch l.Mode {
		case "single":
			p := pres[l.ID]
			switch {
			case len(l.Valid) > 0 && nodes[l.Valid[0]].OK != nil && *nodes[l.Valid[0]].OK:
				a.health = "up"
			case len(l.Valid) > 0 && nodes[l.Valid[0]].OK != nil:
				a.health = "down"
			case len(p.okNodes) > 0:
				a.health = "up"
			default:
				a.health = "unknown"
			}
		case "selector":
			if l.SubTag == nil {
				a.health = "unknown"
				out = append(out, a)
				continue
			}
			a.kernelNow = laneNow(l, proxies)
			confirmed := a.kernelNow != ""
			a.confirmed = &confirmed
			r, has := nodes[a.kernelNow]
			switch {
			case has && r.OK != nil && *r.OK:
				a.health = "up"
			case has && r.OK != nil && !*r.OK:
				a.health = "down"
			default:
				a.health = "unknown"
			}
		default: // urltest
			p := pres[l.ID]
			if len(p.okNodes) == 0 {
				if p.allFailed {
					a.health = "down"
				} else {
					a.health = "unknown"
				}
				out = append(out, a)
				continue
			}
			if l.SubTag == nil {
				a.health = "unknown"
				out = append(out, a)
				continue
			}
			a.kernelNow = laneNow(l, proxies)
			confirmed := false
			for _, t := range p.okNodes {
				if t == a.kernelNow {
					confirmed = true
					break
				}
			}
			if !confirmed {
				// 内核自己复查 / 手动测速拿到了比这一轮的失败更新的通过,同样算确认
				if pt, ok := proxies[a.kernelNow]; ok && pt.Latest != nil && pt.Latest.Delay > 0 {
					fresh := !pt.Latest.At.Before(startedAt.Add(-time.Second))
					if !fresh {
						if seen, ok := nodes[a.kernelNow]; ok && seen.OK != nil && !*seen.OK && seen.At > 0 {
							fresh = pt.Latest.At.After(time.UnixMilli(seen.At))
						}
					}
					confirmed = fresh
				}
			}
			a.confirmed = &confirmed
			if confirmed {
				a.health = "up"
			} else if r, has := nodes[a.kernelNow]; has && r.OK != nil && !*r.OK {
				// 513 真机对照(526):内核实际选中的节点本轮明确失败，即使别的成员旧结果通过也算 down。
				a.health = "down"
			} else {
				a.health = "unknown"
			}
		}
		out = append(out, a)
	}
	parentNow := proxies[g.Tag].Now
	return out, parentNow
}
