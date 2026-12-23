package mihomo

import (
	"errors"
	"sort"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// SelectionsPendingKey 是「待生效选择」在存储里的名字(与快照同形:{组名: 节点名})。
// 用户在内核控制接口里切 selector 时先记到这里,等下一次在线热更新 / 部署成功时再由
// CommitHotApply 原子地合并进快照并清掉已消费项。这样并发切换与热更新不会互相覆盖。
const SelectionsPendingKey = "selections-pending"

// selectionTx 是 *store.Tx 与测试 fake 共用的最小事务能力。
type selectionTx interface {
	Load(name string, v any) (bool, error)
	Save(name string, v any) error
	Delete(name string) error
}

type selectionsTxStore interface {
	BeginTx() (*store.Tx, error)
}

type selectionsDeleter interface {
	Delete(name string) error
}

// directTx 给只实现 Load/Save 的旧 fake/自定义存储兜底(没有真正事务,只在单测/异常路径用)。
type directTx struct{ st SelectionsStorage }

func (d directTx) Load(name string, v any) (bool, error) { return d.st.Load(name, v) }
func (d directTx) Save(name string, v any) error         { return d.st.Save(name, v) }
func (d directTx) Delete(name string) error {
	if del, ok := d.st.(selectionsDeleter); ok {
		return del.Delete(name)
	}
	return d.st.Save(name, map[string]any{})
}

func (s SelectionsStore) withTx(fn func(tx selectionTx) error) error {
	if s.Store == nil {
		return errors.New("没有选中项存储")
	}
	if begin, ok := s.Store.(selectionsTxStore); ok {
		tx, err := begin.BeginTx()
		if err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return fn(directTx{st: s.Store})
}

func normalizeSelections(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		// 内部解锁派生组(__uf:)不写进选择快照/待生效,旧的脏记录在下次提交时顺手清掉。
		if len(k) >= 5 && k[:5] == "__uf:" {
			continue
		}
		name, ok := v.(string)
		if ok && k != "" && name != "" {
			out[k] = name
		}
	}
	return out
}

func selectionStrings(in map[string]any) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if s, ok := v.(string); ok && k != "" && s != "" {
			out[k] = s
		}
	}
	return out
}

func loadSelectionMap(tx selectionTx, key string, strict bool) (map[string]any, bool, error) {
	var raw map[string]any
	ok, err := tx.Load(key, &raw)
	if err != nil {
		if strict {
			return map[string]any{}, false, err
		}
		return map[string]any{}, false, nil
	}
	if !ok || raw == nil {
		return map[string]any{}, false, nil
	}
	return normalizeSelections(raw), true, nil
}

func sameSelectionMap(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || v != bv {
			return false
		}
	}
	return true
}

// GetPending 读待生效选择。和 Get 一样容错:没有 / 损坏都返回空 map(不挡装配)。
func (s SelectionsStore) GetPending() map[string]any {
	out := map[string]any{}
	if s.Store == nil {
		return out
	}
	var raw map[string]any
	ok, err := s.Store.Load(SelectionsPendingKey, &raw)
	if err != nil || !ok {
		return out
	}
	return normalizeSelections(raw)
}

// Effective 返回「快照 + 待生效选择」,待生效覆盖快照。装配 / 热更新 / DNS 方向判断都该用它。
func (s SelectionsStore) Effective() map[string]any {
	return MergeSelections(s.Get(), s.GetPending())
}

// MergeSelections 合并多层选择,后面的覆盖前面的;只保留非空字符串。
func MergeSelections(layers ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, layer := range layers {
		for k, v := range layer {
			if name, ok := v.(string); ok && k != "" && name != "" {
				out[k] = name
			}
		}
	}
	return out
}

// SetPending 整体替换待生效选择;空 map 删掉存储行(与上游 SetPendingSelectionOverrides 一致)。
func (s SelectionsStore) SetPending(sel map[string]any) error {
	out := normalizeSelections(sel)
	return s.withTx(func(tx selectionTx) error {
		if len(out) == 0 {
			return tx.Delete(SelectionsPendingKey)
		}
		return tx.Save(SelectionsPendingKey, out)
	})
}

// SetPendingOverride 记录 / 清除单个组的待生效选择。只改待生效区,不动快照:
// 下一次热更新或部署成功提交时再合并进快照,避免与进行中的热更新互相覆盖。
func (s SelectionsStore) SetPendingOverride(group, choice string) error {
	if group == "" {
		return errors.New("缺少选择组名")
	}
	return s.withTx(func(tx selectionTx) error {
		cur, _, err := loadSelectionMap(tx, SelectionsPendingKey, true)
		if err != nil {
			return err
		}
		if choice == "" {
			if _, has := cur[group]; !has {
				return nil
			}
			delete(cur, group)
		} else {
			if v, _ := cur[group].(string); v == choice {
				return nil
			}
			cur[group] = choice
		}
		if len(cur) == 0 {
			return tx.Delete(SelectionsPendingKey)
		}
		return tx.Save(SelectionsPendingKey, cur)
	})
}

// ClearPending 从待生效选择里删掉给定组;删空后连存储行一起删掉。
func (s SelectionsStore) ClearPending(keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	return s.withTx(func(tx selectionTx) error {
		cur, exists, err := loadSelectionMap(tx, SelectionsPendingKey, true)
		if err != nil || !exists {
			return err
		}
		changed := false
		for _, k := range keys {
			if k == "" {
				continue
			}
			if _, has := cur[k]; has {
				delete(cur, k)
				changed = true
			}
		}
		if !changed {
			return nil
		}
		if len(cur) == 0 {
			return tx.Delete(SelectionsPendingKey)
		}
		return tx.Save(SelectionsPendingKey, cur)
	})
}

// SetChoice 记录用户在内核里已成功切换的单个 selector 选择:
// 在同一事务里写入快照并保留同值的待生效项(用于防进行中的热更新旧结果回写),下一次热更新提交时消费清理。
func (s SelectionsStore) SetChoice(group, choice string) error {
	if group == "" {
		return errors.New("缺少选择组名")
	}
	return s.withTx(func(tx selectionTx) error {
		cur, snapExists, err := loadSelectionMap(tx, SelectionsKey, true)
		if err != nil {
			return err
		}
		pend, pendExists, err := loadSelectionMap(tx, SelectionsPendingKey, true)
		if err != nil {
			return err
		}
		curChanged := false
		pendChanged := false
		if choice == "" {
			if _, has := cur[group]; has {
				delete(cur, group)
				curChanged = true
			}
			if _, has := pend[group]; has {
				delete(pend, group)
				pendChanged = true
			}
		} else {
			if v, _ := cur[group].(string); v != choice {
				cur[group] = choice
				curChanged = true
			}
			if v, _ := pend[group].(string); v != choice {
				pend[group] = choice
				pendChanged = true
			}
		}
		if curChanged {
			if len(cur) == 0 {
				if snapExists {
					if err := tx.Delete(SelectionsKey); err != nil {
						return err
					}
				}
			} else if err := tx.Save(SelectionsKey, cur); err != nil {
				return err
			}
		}
		if pendChanged {
			if len(pend) == 0 {
				if pendExists {
					if err := tx.Delete(SelectionsPendingKey); err != nil {
						return err
					}
				}
			} else if err := tx.Save(SelectionsPendingKey, pend); err != nil {
				return err
			}
		}
		return nil
	})
}

// MergeSnapshot 把 updates 合并进 selections 快照(只改快照,不动待生效区);值没有变化时不落库。
// 故障转移在 mihomo 内核下切换成功后,把 mihomo.yaml 里各 select 组的第一选择合并进快照时用。
func (s SelectionsStore) MergeSnapshot(updates map[string]any) error {
	up := normalizeSelections(updates)
	if len(up) == 0 {
		return nil
	}
	return s.withTx(func(tx selectionTx) error {
		cur, exists, err := loadSelectionMap(tx, SelectionsKey, true)
		if err != nil {
			return err
		}
		changed := false
		for k, v := range up {
			if old, ok := cur[k]; !ok || old != v {
				cur[k] = v
				changed = true
			}
		}
		if !changed {
			return nil
		}
		if len(cur) == 0 {
			if exists {
				return tx.Delete(SelectionsKey)
			}
			return nil
		}
		return tx.Save(SelectionsKey, cur)
	})
}

// SnapshotSelectionsForHotApply 在同一个事务里读出快照与待生效选择。
// 两者 JSON 损坏时返回错误(调用方应拒绝热更新,不能拿半份状态去覆盖)。
func (s SelectionsStore) SnapshotForHotApply() (snapshot, pending map[string]any, err error) {
	snapshot, pending = map[string]any{}, map[string]any{}
	err = s.withTx(func(tx selectionTx) error {
		var e error
		snapshot, _, e = loadSelectionMap(tx, SelectionsKey, true)
		if e != nil {
			return e
		}
		pending, _, e = loadSelectionMap(tx, SelectionsPendingKey, true)
		return e
	})
	if err != nil {
		return snapshot, pending, err
	}
	return snapshot, pending, nil
}

// HotApplyCommit 是一次热更新 / 部署成功后的选择提交参数。
type HotApplyCommit struct {
	// Base 是构建 / 应用开始前读到的快照。只有当前快照仍等于 Base 的键才允许被 Applied 覆盖,
	// 防止把并发写入的新选择覆盖回旧值。
	Base map[string]any
	// Applied 是这次实际应用进内核的选择(通常来自实时内核或合并后的有效选择)。
	Applied map[string]any
	// ClearPending 是额外允许清理的待生效键(除 Applied 中已消费的键之外)。
	ClearPending []string
}

// HotApplyCommitResult 是提交后的最终状态。
type HotApplyCommitResult struct {
	Snapshot map[string]any
	Pending  map[string]any
	Changed  bool
}

// CommitHotApply 在一个事务里提交热更新 / 部署后的选择:
//   - Applied 只覆盖「当前快照仍等于 Base」的键(并发改过的保留现状);
//   - 待生效选择若已经与最终快照相同,或等于这次应用值 / 显式清理且未被并发改新,就消费掉;
//   - 未被消费的较新待生效选择保留下来,不会被旧热更新结果覆盖;
//   - 两个 key 原子写入,空 map 删行。
func (s SelectionsStore) CommitHotApply(c HotApplyCommit) (HotApplyCommitResult, error) {
	res := HotApplyCommitResult{Snapshot: map[string]any{}, Pending: map[string]any{}}
	base := normalizeSelections(c.Base)
	applied := normalizeSelections(c.Applied)
	clear := map[string]bool{}
	for _, k := range c.ClearPending {
		if k != "" {
			clear[k] = true
		}
	}
	for k := range applied {
		clear[k] = true
	}
	err := s.withTx(func(tx selectionTx) error {
		curSnap, _, err := loadSelectionMap(tx, SelectionsKey, true)
		if err != nil {
			return err
		}
		curPend, _, err := loadSelectionMap(tx, SelectionsPendingKey, true)
		if err != nil {
			return err
		}
		origSnap := normalizeSelections(curSnap)
		origPend := normalizeSelections(curPend)

		nextSnap := normalizeSelections(curSnap)
		for _, k := range sortedSelectionKeys(applied) {
			v, _ := applied[k].(string)
			if v == "" {
				continue
			}
			cur, hasCur := nextSnap[k]
			baseVal, hasBase := base[k]
			switch {
			case !hasCur:
				// 基线里没有这个键才允许新建;基线里有但当前已消失(例如刚被组改名迁走)
				// 说明并发删除/改名过,旧热更新结果不能把它复活。
				if !hasBase {
					nextSnap[k] = v
				}
			case cur == v:
				// 已经是目标值
			case hasBase && cur == baseVal:
				nextSnap[k] = v
			}
		}

		nextPend := normalizeSelections(curPend)
		for _, k := range sortedSelectionKeys(nextPend) {
			pv, _ := nextPend[k].(string)
			if sv, _ := nextSnap[k].(string); sv != "" && sv == pv {
				delete(nextPend, k)
				continue
			}
			if !clear[k] {
				continue
			}
			if av, ok := applied[k].(string); ok && av == pv {
				delete(nextPend, k)
				continue
			}
			if bv, ok := base[k].(string); ok && bv == pv {
				delete(nextPend, k)
			}
		}

		snapChanged := !sameSelectionMap(origSnap, nextSnap)
		pendChanged := !sameSelectionMap(origPend, nextPend)
		if snapChanged {
			if len(nextSnap) == 0 {
				if err := tx.Delete(SelectionsKey); err != nil {
					return err
				}
			} else if err := tx.Save(SelectionsKey, nextSnap); err != nil {
				return err
			}
		}
		if pendChanged {
			if len(nextPend) == 0 {
				if err := tx.Delete(SelectionsPendingKey); err != nil {
					return err
				}
			} else if err := tx.Save(SelectionsPendingKey, nextPend); err != nil {
				return err
			}
		}
		res = HotApplyCommitResult{Snapshot: nextSnap, Pending: nextPend, Changed: snapChanged || pendChanged}
		return nil
	})
	if err != nil {
		return HotApplyCommitResult{}, err
	}
	return res, nil
}

func sortedSelectionKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RenameGroups 在同一个事务里把快照与待生效选择里的旧组名迁到新组名(组改名后用)。
// 新名已有选择时不覆盖;两边都没变化返回 false。
func (s SelectionsStore) RenameGroups(pairs [][2]string) (bool, error) {
	if len(pairs) == 0 {
		return false, nil
	}
	changed := false
	err := s.withTx(func(tx selectionTx) error {
		snap, snapExists, err := loadSelectionMap(tx, SelectionsKey, true)
		if err != nil {
			return err
		}
		pend, pendExists, err := loadSelectionMap(tx, SelectionsPendingKey, true)
		if err != nil {
			return err
		}
		nextSnap := RenameSelections(snap, pairs)
		nextPend := RenameSelections(pend, pairs)
		if nextSnap != nil {
			changed = true
			nextSnap = normalizeSelections(nextSnap)
			if len(nextSnap) == 0 {
				if snapExists {
					if err := tx.Delete(SelectionsKey); err != nil {
						return err
					}
				}
			} else if err := tx.Save(SelectionsKey, nextSnap); err != nil {
				return err
			}
		}
		if nextPend != nil {
			changed = true
			nextPend = normalizeSelections(nextPend)
			if len(nextPend) == 0 {
				if pendExists {
					if err := tx.Delete(SelectionsPendingKey); err != nil {
						return err
					}
				}
			} else if err := tx.Save(SelectionsPendingKey, nextPend); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, err
}

// selectionStrings 保留给需要只读 map[string]string 的调用方(目前是测试/调试辅助)。
func (s SelectionsStore) selectionStrings() map[string]string {
	return selectionStrings(s.Effective())
}
