package failover

import (
	"strings"
	"time"
)

// laneTargetRef 解析一个页签在父 selector 里的「逻辑目标」出站:
//   - 单节点页签:就是那个节点 tag;
//   - 多节点页签(urltest / 手动 selector):是内部子组 subTag;
//   - 空页签 / 缺少有效引用的页签:空串(不可切换)。
//
// 442/462 的旧实现到处直接解引用 lane.Ref;遇到缺 ref/subTag 的计划会 panic 或把空串当目标。
// 这里统一成一处解析,plan 校验、assess、recheck/reject 目标、laneForNow、decide 都走它。
func laneTargetRef(l Lane) string {
	switch l.Mode {
	case "empty":
		return ""
	case "single":
		if l.Ref != nil {
			return strings.TrimSpace(*l.Ref)
		}
		return ""
	case "selector", "urltest":
		if l.SubTag != nil && strings.TrimSpace(*l.SubTag) != "" {
			return strings.TrimSpace(*l.SubTag)
		}
		if l.Ref != nil {
			return strings.TrimSpace(*l.Ref)
		}
		return ""
	default:
		if l.Ref != nil {
			return strings.TrimSpace(*l.Ref)
		}
		return ""
	}
}

// laneNow 解析一个多节点页签此刻在内核里实际选中的节点:
// single 页签是节点本身,selector / urltest 读内部子组的 now;empty / 缺 subTag 返回空。
func laneNow(l Lane, proxies map[string]ProxyState) string {
	switch l.Mode {
	case "single":
		return laneTargetRef(l)
	case "selector", "urltest":
		if l.SubTag == nil {
			return ""
		}
		if p, ok := proxies[*l.SubTag]; ok {
			return p.Now
		}
		return ""
	default:
		return ""
	}
}

// firstPassingNode 返回页签有效节点里第一个这轮明确通过的节点(按页签 valid 顺序)。
// 上游 526 用它在多节点页签的判定里确认「有节点通过」/ 兜底候选;主备选择仍以内核子组实际 now 为准。
func firstPassingNode(l Lane, nodes map[string]NodeResult) string {
	for _, t := range l.Valid {
		if r, ok := nodes[t]; ok && r.OK != nil && *r.OK {
			return t
		}
	}
	return ""
}

// isInternalTargetRef 判断切换目标是否内部派生前缀(__fo: / __uf:);
// 这类目标不能写进面板的 selections 快照(否则重启装配时会被当成用户选择去套)。
func isInternalTargetRef(ref string) bool {
	return strings.HasPrefix(ref, FailoverPrefix) || strings.HasPrefix(ref, UnlockDerivedPrefix)
}

// failedConnectionsMaxAgeMS 是断开故障连接接口接受的连接最大年龄:上游按 2×检测间隔并夹在
// [30 秒, 24 小时] 之间(见 526 closeFailedConnections)。
func failedConnectionsMaxAgeMS(interval time.Duration) int64 {
	v := interval.Milliseconds()
	if v <= 0 {
		v = defaultIntervalMs
	}
	v *= 2
	if v < 30_000 {
		v = 30_000
	}
	if v > 86_400_000 {
		v = 86_400_000
	}
	return v
}

// hasMember 判断 parent.All 里有没有 tag。
func hasMember(all []string, tag string) bool {
	for _, t := range all {
		if t == tag {
			return true
		}
	}
	return false
}

// resolveRejectTag 解析故障转移计划里的兜底拒绝目标在当前内核里的真实出站名。
// 计划(由 core 按面板内置组名生成)里 RejectTag 通常是「拒绝」/__fo:reject 等;sing-box 配置里同名存在;
// mihomo 配置里内置拒绝出站固定叫 REJECT(即使面板内置组改过显示名),所以计划名不在父 selector 成员里时
// 按父 selector 实际成员解析到 REJECT / 拒绝 / block / __fo:reject 中存在的那个。
func resolveRejectTag(planReject string, parent ProxyState, proxies map[string]ProxyState) (string, bool) {
	if planReject == "" {
		return "", true
	}
	if hasMember(parent.All, planReject) {
		if _, ok := proxies[planReject]; !ok {
			return "", false
		}
		return planReject, true
	}
	for _, alias := range []string{"REJECT", "拒绝", "block", FailoverRejectTag} {
		if hasMember(parent.All, alias) {
			if _, ok := proxies[alias]; ok {
				return alias, true
			}
		}
	}
	return "", false
}
