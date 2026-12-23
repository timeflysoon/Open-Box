package mihomo

import (
	"context"
	"reflect"
	"testing"
)

func TestMihomoDeployCommitsSelections(t *testing.T) {
	srv, addr := fakeController(t, "s3cret")
	defer srv.Close()
	res := testResult(addr, "s3cret")
	res.Selections = map[string]string{"G": "n1"}
	d := newDep(t, &fakeSvc{}, res)
	var gotBase, gotApplied map[string]any
	calls := 0
	d.SnapshotSelections = func() (map[string]any, map[string]any, error) {
		return map[string]any{"G": "old"}, nil, nil
	}
	d.CommitSelections = func(_ context.Context, base, applied map[string]any) error {
		calls++
		gotBase, gotApplied = base, applied
		return nil
	}
	// 旧接口 SaveSelections 不应再被调用
	d.SaveSelections = func(map[string]any) error {
		t.Fatal("有 CommitSelections 时不该调用旧 SaveSelections")
		return nil
	}
	out := d.Deploy(context.Background())
	if !out.OK || calls != 1 || gotBase["G"] != "old" || !reflect.DeepEqual(gotApplied, map[string]any{"G": "n1"}) {
		t.Fatalf("ok=%v calls=%d base=%v applied=%v out=%+v", out.OK, calls, gotBase, gotApplied, out)
	}
}
