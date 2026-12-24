package mihomo

import (
	"reflect"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func newSelectionStore(t *testing.T) (SelectionsStore, *store.Store) {
	t.Helper()
	t.Setenv("OPENBOX_STORE_JOURNAL", "memory")
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return SelectionsStore{Store: st}, st
}

func TestSelectionsStorePendingLifecycle(t *testing.T) {
	ss, st := newSelectionStore(t)
	if got := ss.GetPending(); len(got) != 0 {
		t.Fatalf("初始应为空: %v", got)
	}
	if err := ss.SetPending(map[string]any{"A": "n1", "坏值": 2, "": "x"}); err != nil {
		t.Fatal(err)
	}
	if got := ss.GetPending(); !reflect.DeepEqual(got, map[string]any{"A": "n1"}) {
		t.Fatalf("GetPending = %v", got)
	}
	if err := ss.SetPendingOverride("A", "n2"); err != nil {
		t.Fatal(err)
	}
	if got := ss.GetPending(); got["A"] != "n2" {
		t.Fatalf("SetPendingOverride = %v", got)
	}
	if err := ss.ClearPending([]string{"A"}); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if ok, err := st.Load(SelectionsPendingKey, &raw); err != nil || ok {
		t.Fatalf("删空后应删除存储行: ok=%v err=%v", ok, err)
	}
	if err := ss.SetPending(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetPending(nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.Load(SelectionsPendingKey, &raw); err != nil || ok {
		t.Fatalf("空 map 应删除存储行: ok=%v err=%v", ok, err)
	}
}

func TestSelectionsStoreSnapshotForHotApply(t *testing.T) {
	ss, st := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetPending(map[string]any{"B": "n2"}); err != nil {
		t.Fatal(err)
	}
	snapshot, pending, err := ss.SnapshotForHotApply()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot, map[string]any{"A": "n1"}) || !reflect.DeepEqual(pending, map[string]any{"B": "n2"}) {
		t.Fatalf("snapshot=%v pending=%v", snapshot, pending)
	}
	if eff := ss.Effective(); !reflect.DeepEqual(eff, map[string]any{"A": "n1", "B": "n2"}) {
		t.Fatalf("Effective = %v", eff)
	}
	// 损坏的快照:Snapshot 严格报错,Get/GetPending 仍容错为空(不挡装配,但拒绝热更新覆盖)。
	if err := st.PutSettingRaw("openbox/selections", "{bad"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ss.SnapshotForHotApply(); err == nil {
		t.Fatal("快照 JSON 损坏时应返回错误")
	}
	if got := ss.Get(); len(got) != 0 {
		t.Fatalf("Get 容错应为空: %v", got)
	}
}

func TestCommitHotApplyConsumesPendingAndKeepsNewerChoice(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetPendingOverride("A", "n2"); err != nil {
		t.Fatal(err)
	}
	res, err := ss.CommitHotApply(HotApplyCommit{
		Base:    map[string]any{"A": "n1"},
		Applied: map[string]any{"A": "n2", "新组": "n9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Snapshot, map[string]any{"A": "n2", "新组": "n9"}) {
		t.Fatalf("提交后快照 = %v", res.Snapshot)
	}
	if len(res.Pending) != 0 {
		t.Fatalf("已消费的待生效选择应清掉: %v", res.Pending)
	}

	// 热更新构建期间用户又切到 n3:旧结果 n2 不能覆盖快照/待生效里的新选择。
	if err := ss.SetPendingOverride("A", "n3"); err != nil {
		t.Fatal(err)
	}
	res, err = ss.CommitHotApply(HotApplyCommit{
		Base:    map[string]any{"A": "n2", "新组": "n9"},
		Applied: map[string]any{"A": "n2", "新组": "n9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Snapshot["A"] != "n2" {
		t.Fatalf("旧热更新结果不能改成别的: %v", res.Snapshot)
	}
	if res.Pending["A"] != "n3" {
		t.Fatalf("较新的待生效选择必须保留: %v", res.Pending)
	}
	// 下一次构建带上 n3 再提交 -> 快照更新为 n3,待生效清掉。
	res, err = ss.CommitHotApply(HotApplyCommit{
		Base:    res.Snapshot,
		Applied: map[string]any{"A": "n3", "新组": "n9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Snapshot["A"] != "n3" || len(res.Pending) != 0 {
		t.Fatalf("追上最新选择后应提交并清空 pending: %+v", res)
	}
}

func TestCommitHotApplyDoesNotOverwriteConcurrentSnapshot(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	// 模拟构建后另一个写入把快照改成了 n9。
	if err := ss.Set(map[string]any{"A": "n9"}); err != nil {
		t.Fatal(err)
	}
	res, err := ss.CommitHotApply(HotApplyCommit{
		Base:    map[string]any{"A": "n1"},
		Applied: map[string]any{"A": "n2", "B": "m1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Snapshot["A"] != "n9" {
		t.Fatalf("并发写入的 n9 不能被旧结果覆盖: %v", res.Snapshot)
	}
	if res.Snapshot["B"] != "m1" {
		t.Fatalf("原本不存在的键应写入: %v", res.Snapshot)
	}
}

func TestCommitHotApplyRollbackOnCorruptPending(t *testing.T) {
	ss, st := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw("openbox/selections-pending", "{bad"); err != nil {
		t.Fatal(err)
	}
	if _, err := ss.CommitHotApply(HotApplyCommit{
		Base:    map[string]any{"A": "n1"},
		Applied: map[string]any{"A": "n2"},
	}); err == nil {
		t.Fatal("待生效 JSON 损坏时提交应报错")
	}
	var raw map[string]any
	if ok, err := st.Load(SelectionsKey, &raw); err != nil || !ok || raw["A"] != "n1" {
		t.Fatalf("事务失败后快照必须保持原样: %v ok=%v err=%v", raw, ok, err)
	}
}

func TestRenameGroupsMigratesSnapshotAndPendingAtomically(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.Set(map[string]any{"旧组": "A", "目标": "B"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetPending(map[string]any{"旧组": "C"}); err != nil {
		t.Fatal(err)
	}
	// 旧组 -> 目标(目标是已有键,不覆盖),再把 目标 -> 最终(链式迁移)。
	changed, err := ss.RenameGroups([][2]string{{"旧组", "目标"}, {"目标", "最终"}})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	snapshot, pending, err := ss.SnapshotForHotApply()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot, map[string]any{"最终": "B"}) {
		t.Fatalf("快照迁移结果 = %v", snapshot)
	}
	if !reflect.DeepEqual(pending, map[string]any{"最终": "C"}) {
		t.Fatalf("待生效迁移结果 = %v", pending)
	}
	// 无匹配不改动
	changed, err = ss.RenameGroups([][2]string{{"不存在", "新名"}})
	if err != nil || changed {
		t.Fatalf("无匹配应返回 false: changed=%v err=%v", changed, err)
	}
}

func TestCommitHotApplyDoesNotResurrectRenamedGroup(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.Set(map[string]any{"旧组": "A"}); err != nil {
		t.Fatal(err)
	}
	base := map[string]any{"旧组": "A"}
	if _, err := ss.RenameGroups([][2]string{{"旧组", "新组"}}); err != nil {
		t.Fatal(err)
	}
	res, err := ss.CommitHotApply(HotApplyCommit{
		Base:    base,
		Applied: map[string]any{"旧组": "A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Snapshot, map[string]any{"新组": "A"}) {
		t.Fatalf("并发改名后不能被旧热更新结果复活旧组: %v", res.Snapshot)
	}
}

func TestSetChoiceWritesSnapshotAndPending(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1", "B": "n2"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetChoice("A", "n3"); err != nil {
		t.Fatal(err)
	}
	snap, pend, err := ss.SnapshotForHotApply()
	if err != nil {
		t.Fatal(err)
	}
	if snap["A"] != "n3" || snap["B"] != "n2" || pend["A"] != "n3" || len(pend) != 1 {
		t.Fatalf("SetChoice snap=%v pend=%v", snap, pend)
	}
	// 热更新提交(即使带的是旧结果)不应覆盖快照;消费后 pending 清掉。
	res, err := ss.CommitHotApply(HotApplyCommit{Base: map[string]any{"A": "n1", "B": "n2"}, Applied: map[string]any{"A": "n1", "B": "n2"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Snapshot["A"] != "n3" || len(res.Pending) != 0 {
		t.Fatalf("旧热更新不能覆盖 SetChoice: %+v", res)
	}
}

func TestSetChoiceKeepsFailoverManualLane(t *testing.T) {
	ss, _ := newSelectionStore(t)
	if err := ss.SetChoice("__fo:f:m", "m2"); err != nil {
		t.Fatal(err)
	}
	if got := ss.Get()["__fo:f:m"]; got != "m2" {
		t.Fatalf("快照应保留手动页签选择: %v", ss.Get())
	}
	if got := ss.GetPending()["__fo:f:m"]; got != "m2" {
		t.Fatalf("待生效应保留手动页签选择: %v", ss.GetPending())
	}
	if got := ss.Effective()["__fo:f:m"]; got != "m2" {
		t.Fatalf("有效选择应保留手动页签选择: %v", ss.Effective())
	}
}
