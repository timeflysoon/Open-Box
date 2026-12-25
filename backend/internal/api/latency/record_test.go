package latency

import (
	"context"
	"errors"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

type fakeHist struct {
	got     []latencyhistory.Item
	hist    latencyhistory.History
	changed latencyhistory.History
	prev    int64
	updated int64
	err     error
}

func (f *fakeHist) Record(_ context.Context, items []latencyhistory.Item) (latencyhistory.History, error) {
	f.got = append(f.got, items...)
	return f.hist, f.err
}

func (f *fakeHist) RecordWithInfo(_ context.Context, items []latencyhistory.Item) (latencyhistory.Recorded, error) {
	f.got = append(f.got, items...)
	changed := f.changed
	if changed == nil {
		changed = latencyhistory.History{}
	}
	return latencyhistory.Recorded{History: f.hist, Changed: changed, PreviousUpdatedAt: f.prev, UpdatedAt: f.updated}, f.err
}

func ptr(b bool) *bool { return &b }

func TestRecordMapsResultsToSamples(t *testing.T) {
	f := &fakeHist{hist: latencyhistory.History{"a": nil}}
	h := &handlers{Deps{History: f}}
	jobs := []storedJob{
		{Tag: "通"}, {Tag: "快到 0 毫秒"}, {Tag: "超时"}, {Tag: "被拒"}, {Tag: "失败"},
		{Tag: "不存在"}, {Tag: "无效"}, {Tag: "不记", Record: ptr(false)}, {Tag: "显式要记", Record: ptr(true)},
	}
	res := []probe.Result{
		{OK: true, Ms: 120}, {OK: true, Ms: 0}, {Reason: "timeout"}, {Reason: "refused"}, {Reason: "failed"},
		{Reason: "not-found"}, {Reason: "invalid"}, {OK: true, Ms: 50}, {OK: true, Ms: 70},
	}
	if rec := h.record(context.Background(), jobs, res); rec == nil {
		t.Fatal("有记录应返回历史")
	}
	want := map[string]int{"通": 120, "快到 0 毫秒": 1, "超时": 0, "被拒": 0, "失败": 0, "显式要记": 70}
	if len(f.got) != len(want) {
		t.Fatalf("记了 %d 条,应为 %d: %+v", len(f.got), len(want), f.got)
	}
	for _, it := range f.got {
		d, ok := want[it.Name]
		if !ok || it.Sample.Delay != d || it.Sample.Node != "" || it.Sample.Time == "" {
			t.Errorf("样本不对: %+v", it)
		}
	}
	for _, it := range f.got {
		if it.Name == "不存在" || it.Name == "无效" || it.Name == "不记" {
			t.Errorf("%s 不该记", it.Name)
		}
	}
}

func TestRecordSkipsWhenNothingToRecord(t *testing.T) {
	f := &fakeHist{hist: latencyhistory.History{}}
	h := &handlers{Deps{History: f}}
	ctx := context.Background()
	if h.record(ctx, nil, nil) != nil {
		t.Error("预览(没有已保存的 jobs)不记")
	}
	// 516:全部显式 record=false 不记新样本,但响应仍回带 history(增量 scope 下是 {})与 updatedAt
	if rec := h.record(ctx, []storedJob{{Tag: "a", Record: ptr(false)}}, []probe.Result{{OK: true, Ms: 5}}); rec == nil || len(f.got) != 0 {
		t.Error("全都 record=false 不记新样本,但应回带 history")
	}
	if rec := h.record(ctx, []storedJob{{Tag: "a"}}, []probe.Result{{Reason: "not-found"}}); rec == nil || len(f.got) != 0 {
		t.Error("全是没测的不记新样本,但仍回带 history")
	}
	if h.record(ctx, []storedJob{{Tag: "a"}, {Tag: "b"}}, []probe.Result{{OK: true, Ms: 5}}) != nil {
		t.Error("结果数对不上不记(防御)")
	}
	if (&handlers{}).record(ctx, []storedJob{{Tag: "a"}}, []probe.Result{{OK: true, Ms: 5}}) != nil {
		t.Error("没接历史不记")
	}
}

func TestRecordFailureDoesNotBreakTest(t *testing.T) {
	h := &handlers{Deps{History: &fakeHist{err: errors.New("磁盘满了")}}}
	if got := h.record(context.Background(), []storedJob{{Tag: "a"}}, []probe.Result{{OK: true, Ms: 5}}); got != nil {
		t.Errorf("写历史失败应不带 history、测速结果照常: %v", got)
	}
	// 写成功但历史是 nil(没内容)要回空表而不是 nil,前端才会替换
	h = &handlers{Deps{History: &fakeHist{}}}
	if got := h.record(context.Background(), []storedJob{{Tag: "a"}}, []probe.Result{{OK: true, Ms: 5}}); got == nil || len(got.history) != 0 {
		t.Errorf("应回空表: %v", got)
	}
}

func TestAddRecordedScopes(t *testing.T) {
	rec := &recordOutcome{
		history:           latencyhistory.History{"A": {}, "B": {}},
		changed:           latencyhistory.History{"A": {}},
		updatedAt:         20,
		previousUpdatedAt: 10,
	}
	batch := map[string]any{}
	addRecorded(batch, rec, "batch")
	if batch["historyScope"] != "batch" || batch["previousUpdatedAt"] != int64(10) || batch["updatedAt"] != int64(20) {
		t.Fatalf("batch 响应字段: %v", batch)
	}
	if h, ok := batch["history"].(latencyhistory.History); !ok || len(h) != 1 || h["A"] == nil {
		t.Fatalf("batch 应只回本次变了的名字: %v", batch["history"])
	}
	none := map[string]any{}
	addRecorded(none, rec, "none")
	if none["historyScope"] != "none" || none["previousUpdatedAt"] != int64(10) || none["updatedAt"] != int64(20) {
		t.Fatalf("none 响应字段: %v", none)
	}
	if _, has := none["history"]; has {
		t.Fatalf("none 不应带 history: %v", none)
	}
	for _, scope := range []string{"", "full", "weird"} {
		full := map[string]any{}
		addRecorded(full, rec, scope)
		if len(full) != 2 || full["updatedAt"] != int64(20) {
			t.Fatalf("%q 应回整份 history + updatedAt: %v", scope, full)
		}
		if _, has := full["historyScope"]; has {
			t.Fatalf("%q 不应带 historyScope: %v", scope, full)
		}
		h, ok := full["history"].(latencyhistory.History)
		if !ok || len(h) != 2 {
			t.Fatalf("%q 应回整份历史: %v", scope, full["history"])
		}
	}
	addRecorded(map[string]any{}, nil, "batch") // nil 不写任何字段
}
