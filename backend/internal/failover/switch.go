package failover

import (
	"context"
	"time"
)

// switchTo 把父 selector 切到 target 并读回确认。调用方必须持有 switchMu,
// 且已经确认这一轮仍是当前计划里的当前 seq。
func (m *Manager) switchTo(ctx context.Context, group, target string) (string, error) {
	if err := m.k.Select(ctx, group, target); err != nil {
		return "", err
	}
	// 再读回 now 确认:内核没照做就按切换失败处理,不谎报已经切过去。
	check, err := m.k.Proxies(ctx)
	if err != nil {
		return "", err
	}
	got := ""
	if p, ok := check[group]; ok {
		got = p.Now
	}
	if got != target {
		return "", errSwitchVerify(got)
	}
	// 把切换结果持久化:目标不是内部派生前缀(__fo: / __uf:)时,
	//   - mihomo 内核:重排 mihomo.yaml 对应 select 组并合并 selections 快照;
	//   - 其它内核:直接更新 selections 快照(与上游 526 一样,面板重启 / 重新部署后仍是切换后的页签)。
	// 持久化失败只记日志,不回滚已经成功的内核切换。
	if target != "" && !isInternalTargetRef(target) {
		if m.isMihomo != nil && m.isMihomo() && m.persistMihomo != nil {
			if err := m.persistMihomo(ctx, group, target); err != nil {
				m.logf("[failover] %s 持久化 mihomo 切换失败:%s", group, err.Error())
			}
		} else if m.persistSelection != nil {
			if err := m.persistSelection(ctx, group, target); err != nil {
				m.logf("[failover] %s 持久化选择失败:%s", group, err.Error())
			}
		}
	}
	return target, nil
}

// scheduleCloseFailedConnections 在 mihomo 内核下切换成功后异步请内核断开旧出站上的失败连接。
// 失败只记日志,不影响已经成功的切换状态和下一轮调度;非 mihomo / 未注入钩子时跳过。
func (m *Manager) scheduleCloseFailedConnections(g Group, reason, previous, selected string, plan roundPlan, interval time.Duration) {
	if m.isMihomo == nil || !m.isMihomo() || m.closeConns == nil {
		return
	}
	if selected == "" || previous == selected {
		return
	}
	req := FailedConnectionsRequest{
		Group:    g.Tag,
		Previous: previous,
		Selected: selected,
		URL:      plan.url,
		Expected: plan.expected,
		MaxAgeMS: failedConnectionsMaxAgeMS(interval),
		Reason:   reason,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := m.closeConns(ctx, req); err != nil {
			m.logf("[failover] %s 断开故障连接重试耗尽:%v", g.Tag, err)
		}
	}()
}
