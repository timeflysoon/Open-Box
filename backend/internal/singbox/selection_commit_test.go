package singbox

import (
	"context"
	"reflect"
	"testing"
)

func TestDeployCommitsSelectionsOnlyOnSuccess(t *testing.T) {
	var gotBase, gotApplied map[string]any
	calls := 0
	d := newDP(t, map[string]any{"marker": "new"}, &fakeSvc{})
	d.Build = &fakeBuild{built: &Built{Config: map[string]any{"marker": "new"}, Selections: map[string]any{"G": "n1"}}}
	d.SnapshotSelections = func() (map[string]any, map[string]any, error) {
		return map[string]any{"G": "old"}, nil, nil
	}
	d.CommitSelections = func(_ context.Context, base, applied map[string]any) error {
		calls++
		gotBase, gotApplied = base, applied
		return nil
	}
	if res := d.Deploy(context.Background()); !res.OK || calls != 1 {
		t.Fatalf("部署成功应提交一次选择: %+v calls=%d", res, calls)
	}
	if gotBase["G"] != "old" || !reflect.DeepEqual(gotApplied, map[string]any{"G": "n1"}) {
		t.Fatalf("base=%v applied=%v", gotBase, gotApplied)
	}

	// 第二眼崩溃回滚:不能提交选择
	calls = 0
	svc2 := &fakeSvc{running: true}
	crashAt(svc2, 3)
	d2 := newDP(t, map[string]any{"marker": "new"}, svc2)
	d2.Build = &fakeBuild{built: &Built{Config: map[string]any{"marker": "new"}, Selections: map[string]any{"G": "n2"}}}
	d2.SnapshotSelections = d.SnapshotSelections
	d2.CommitSelections = func(context.Context, map[string]any, map[string]any) error { calls++; return nil }
	writeCfg(t, d2, "old")
	if res := d2.Deploy(context.Background()); res.OK || calls != 0 {
		t.Fatalf("回滚的部署不能提交选择: %+v calls=%d", res, calls)
	}
}
