package failover

import (
	"encoding/json"
	"strings"
	"time"
)

// StateKey 是故障转移运行状态在 SQLite app_storage 里的原样 key(与官方面板 / 上游 526 一致)。
const StateKey = "openbox/failover-state"

// StateStore 是运行状态持久化需要的最小存储能力。*store.Store 的 SettingRaw /
// PutSettingRaw / DeleteSettingRaw 直接读写 app_storage 里的原样 key。
type StateStore interface {
	SettingRaw(key string) (string, bool, error)
	PutSettingRaw(key, value string) error
}

// persistedGroup 是落盘的一个组的关联信息(与 462 persistedOf / 上游 526 的 JSON 形状一致):
// {laneId, at, lastSwitch, laneOrder, reorder}。只存关联与待办,不存健康/探测结果。
type persistedGroup struct {
	LaneID     *string  `json:"laneId"`
	At         *int64   `json:"at"`
	LastSwitch *Switch  `json:"lastSwitch"`
	LaneOrder  []string `json:"laneOrder"`
	Reorder    *Reorder `json:"reorder"`
}

type persistedFile struct {
	Groups map[string]persistedGroup `json:"groups"`
}

// loadPersistedState 读 openbox/failover-state。没有 / 损坏都返回空 map(和 462 loadPersisted 一样不挡启动)。
func (m *Manager) loadPersistedState() map[string]persistedGroup {
	out := map[string]persistedGroup{}
	if m.store == nil {
		return out
	}
	raw, ok, err := m.store.SettingRaw(StateKey)
	if err != nil {
		m.logf("[failover] 读取状态失败:%v", err)
		return out
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return out
	}
	m.lastPersisted = raw
	var pf persistedFile
	if err := json.Unmarshal([]byte(raw), &pf); err != nil || pf.Groups == nil {
		return out
	}
	for id, g := range pf.Groups {
		if id == "" {
			continue
		}
		out[id] = g
	}
	return out
}

// shouldPersistGroup 判断一个组是否写入运行状态:派生组(id 以 uf: 开头或带 derived 标记)不落盘,
// 避免派生组定义变化后残留旧状态、成为孤儿派生组。
func shouldPersistGroup(g Group) bool {
	if g.Derived {
		return false
	}
	return !strings.HasPrefix(g.ID, "uf:")
}

func persistOfGroup(gr *groupRT) persistedGroup {
	pg := persistedGroup{LaneOrder: append([]string{}, gr.laneOrder...)}
	if pg.LaneOrder == nil {
		pg.LaneOrder = []string{}
	}
	if gr.curLane != "" {
		id := gr.curLane
		pg.LaneID = &id
	}
	if !gr.curSince.IsZero() {
		at := gr.curSince.UnixMilli()
		pg.At = &at
	}
	if gr.lastSwitch != nil {
		ls := *gr.lastSwitch
		pg.LastSwitch = &ls
	}
	if gr.reorder != nil {
		r := *gr.reorder
		pg.Reorder = &r
	}
	return pg
}

// persistLocked 把当前组的关联状态落盘(调用方持 m.mu)。内容与上次写入相同就跳过(脏比对守卫,
// 对应 521 的磁盘写放大优化);写失败只记日志,不阻断调度和切换。
func (m *Manager) persistLocked() {
	groups := make(map[string]persistedGroup, len(m.order))
	for _, id := range m.order {
		gr := m.groups[id]
		if gr == nil || !shouldPersistGroup(gr.g) {
			continue
		}
		groups[id] = persistOfGroup(gr)
	}
	// 内存里的 saved 也跟着更新:进程内 SetPlan 移除了某组后再加回来,不会拿旧关联复活。
	m.saved = groups
	if m.store == nil {
		return
	}
	b, err := json.Marshal(persistedFile{Groups: groups})
	if err != nil {
		m.logf("[failover] 状态序列化失败:%v", err)
		return
	}
	raw := string(b)
	if raw == m.lastPersisted {
		return
	}
	if err := m.store.PutSettingRaw(StateKey, raw); err != nil {
		m.logf("[failover] 状态写不进去:%v", err)
		return
	}
	m.lastPersisted = raw
}

func msToTime(ms *int64) time.Time {
	if ms == nil {
		return time.Time{}
	}
	return time.UnixMilli(*ms)
}
