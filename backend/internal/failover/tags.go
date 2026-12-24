package failover

import (
	"strings"
	"time"
)

// 内部保留出站前缀。与 core 的 groups 包及上游 526 的约定一致:
//   - __fo: 故障转移父组内部的子组(自动 urltest 或手动 selector)与兜底拒绝 __fo:reject;
//   - __uf: 目标分流解锁派生出的内部组(本项不生成,但必须保护并跳过持久化);
//   - __ob: Open-Box 其它内部保留出站。
const (
	FailoverPrefix         = "__fo:"
	UnlockDerivedPrefix    = "__uf:"
	ReservedInternalPrefix = "__ob:"
	FailoverRejectTag      = "__fo:reject"
)

// IsReservedInternalTag 判断 tag 是否带内部保留前缀。保留前缀与上游一致:__fo: / __uf: / __ob:。
func IsReservedInternalTag(tag string) bool {
	return strings.HasPrefix(tag, FailoverPrefix) ||
		strings.HasPrefix(tag, UnlockDerivedPrefix) ||
		strings.HasPrefix(tag, ReservedInternalPrefix)
}

// IsFailoverLaneTag 判断 tag 是否是合法的故障转移页签子组标签(__fo:<groupID>:<laneID>)。
// __fo:reject、只有一段的 __fo:xxx、空 lane、带首尾空白的都不算;与上游 526 的 IsFailoverLaneTag 一致。
func IsFailoverLaneTag(tag string) bool {
	if tag == "" || strings.TrimSpace(tag) != tag {
		return false
	}
	if !strings.HasPrefix(tag, FailoverPrefix) {
		return false
	}
	rest := strings.TrimPrefix(tag, FailoverPrefix)
	if rest == "" || rest == "reject" {
		return false
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx >= len(rest)-1 {
		return false
	}
	group, lane := rest[:idx], rest[idx+1:]
	if strings.TrimSpace(group) == "" || strings.TrimSpace(lane) == "" {
		return false
	}
	return true
}

// InternalSwitchForbidden 是面板控制接口 PUT /proxies/<tag> 的内部保留出站拦截规则(与上游 526 一致):
//   - 只有 PUT 才拦,GET 等放行;
//   - 非内部保留 tag 放行;
//   - __fo:/__uf:/__ob: 中只有「故障转移页签子组」且回调 isManualLane 认定是手动选择页签时才放行;
//     __fo:reject、自动 urltest 页签、__uf:、__ob: 一律拒绝;
//   - isManualLane 为 nil 时按上游行为:合法故障转移页签标签放行(主程序一定会传入回调)。
func InternalSwitchForbidden(method, tag string, isManualLane func(string) bool) bool {
	if !strings.EqualFold(strings.TrimSpace(method), "PUT") {
		return false
	}
	if !IsReservedInternalTag(tag) {
		return false
	}
	if !IsFailoverLaneTag(tag) {
		return true
	}
	if isManualLane == nil {
		return false
	}
	return !isManualLane(tag)
}

// GroupContainsAnyTag 判断故障转移组的任一出站 / 节点 / 页签引用命中 tags 里的任意一个。
// 对应上游 failoverGroupContainsAnyTag:组 tag、rejectTag、每个页签的 ref / subTag / valid / members。
func GroupContainsAnyTag(g Group, tags []string) bool {
	if len(tags) == 0 {
		return false
	}
	want := make(map[string]bool, len(tags))
	for _, t := range tags {
		if t != "" {
			want[t] = true
		}
	}
	if len(want) == 0 {
		return false
	}
	if want[g.Tag] || want[g.RejectTag] || want[g.SourceGroupID] {
		return true
	}
	for _, l := range g.Lanes {
		if l.Ref != nil && want[*l.Ref] {
			return true
		}
		if l.SubTag != nil && want[*l.SubTag] {
			return true
		}
		for _, t := range l.Valid {
			if want[t] {
				return true
			}
		}
		for _, t := range l.Members {
			if want[t] {
				return true
			}
		}
	}
	return false
}

// ManualLaneInPlan 判断 tag 是否是给定故障转移计划里某个手动选择页签的子组:
// mode=selector 且 subTag 精确匹配;派生组(derived)与自动 urltest / 单节点页签都不算。
// 主程序在管理器计划未命中时也会拿 config.meta / groups 里的计划复用同一判定(520)。
func ManualLaneInPlan(plan Plan, tag string) bool {
	if tag == "" {
		return false
	}
	for _, g := range plan {
		if g.Derived {
			continue
		}
		for _, l := range g.Lanes {
			if l.Mode == "selector" && l.SubTag != nil && *l.SubTag == tag {
				return true
			}
		}
	}
	return false
}

// IsManualLane 判断 tag 是否是当前计划里某个故障转移组的手动选择页签子组(mode=selector,且 subTag 匹配)。
// 自动 urltest 页签、单节点页签、派生组等都不算。
func (m *Manager) IsManualLane(tag string) bool {
	if tag == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.order {
		gr := m.groups[id]
		if gr == nil || gr.g.Derived {
			continue
		}
		for _, l := range gr.g.Lanes {
			if l.Mode == "selector" && l.SubTag != nil && *l.SubTag == tag {
				return true
			}
		}
	}
	return false
}

// CancelForTags 按出站 / 节点 tag 取消命中的故障转移组正在进行的一轮(手动切换出站前调用)。
// 返回取消了轮次的组数;取消原因文案与上游一致:「节点出口已切换」。
func (m *Manager) CancelForTags(tags []string) int {
	if len(tags) == 0 {
		return 0
	}
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, id := range m.order {
		gr := m.groups[id]
		if gr == nil || !GroupContainsAnyTag(gr.g, tags) {
			continue
		}
		if !gr.inFlight && gr.round == nil && gr.cancel == nil {
			continue
		}
		m.cancelRoundLocked(gr, "节点出口已切换")
		n++
	}
	return n
}

// RefreshForTags 按出站 / 节点 tag 取消命中的组进行中的轮次,并安排一轮立即执行的全量强制复查
// (manualRecheckAt=now、nextRoundAt=0)。手动切换出站成功后调用,与上游 526 的 RefreshForTags 一致。
// 返回命中的组数。
func (m *Manager) RefreshForTags(tags []string) int {
	if len(tags) == 0 {
		return 0
	}
	now := m.now()
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, id := range m.order {
		gr := m.groups[id]
		if gr == nil || !GroupContainsAnyTag(gr.g, tags) {
			continue
		}
		if gr.inFlight || gr.round != nil || gr.cancel != nil {
			m.cancelRoundLocked(gr, "节点出口已切换")
		}
		gr.manualRecheckAt = now
		gr.nextAt = time.Time{}
		n++
	}
	return n
}

// ExpandTags 把组 / 页签引用 tag 展开成组 tag 与相关页签的有效节点 tag(513 延迟缓存失效用)。
// 切换后主程序拿它去清 latencyprobe 的共享结果缓存；保留原 tags，去重且忽略空串。
func (m *Manager) ExpandTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(tags)+4)
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, t := range tags {
		add(t)
	}
	for _, id := range m.order {
		gr := m.groups[id]
		if gr == nil || !GroupContainsAnyTag(gr.g, tags) {
			continue
		}
		add(gr.g.Tag)
		for _, l := range gr.g.Lanes {
			for _, v := range l.Valid {
				add(v)
			}
		}
	}
	return out
}

// cancelRoundLocked 作废进行中的一轮并记日志(调用方持锁)。
func (m *Manager) cancelRoundLocked(gr *groupRT, why string) {
	if gr == nil {
		return
	}
	if !gr.inFlight && gr.round == nil && gr.cancel == nil {
		return
	}
	m.invalidate(gr)
	if why != "" {
		m.logf("[failover] %s:正在进行的一轮作废(%s)", gr.g.Tag, why)
	}
}
