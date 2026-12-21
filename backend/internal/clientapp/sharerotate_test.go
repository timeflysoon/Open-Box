package clientapp

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRotateShare(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	rid, _ := e.s.RouterID(ctx)
	before, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
	if err != nil {
		t.Fatal(err)
	}
	deploys := 0
	e.s.Running = func(context.Context) (bool, error) { return true, nil }
	e.s.Deploy = func(context.Context) DeployResult { deploys++; return DeployResult{OK: true} }
	e.s.UpdateServer = func(_ context.Context, id string, change func(map[string]any) error) (map[string]any, error) {
		for _, it := range *e.servers {
			m := it.(map[string]any)
			if m["id"] == id {
				cp := cloneAnyMap(m)
				if err := change(cp); err != nil {
					return nil, err
				}
				return cp, nil
			}
		}
		return nil, ErrServerNotFound
	}
	e.s.Now = func() time.Time { return time.UnixMilli(1760001234000) }
	r, err := e.s.RotateShare(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if !validPairCode(r.PairCode) || !validGen(r.Gen) || r.PairCode == before["a"].PairCode || r.Gen == before["a"].Gen {
		t.Fatalf("rotate 应换配对码和代数: %+v vs %+v", r, before["a"])
	}
	if r.Applied != AppliedRestarted || deploys != 1 {
		t.Fatalf("内核运行时应部署并回 restarted: applied=%q deploys=%d", r.Applied, deploys)
	}
	// 无认证的 mixed 服务器也照样部署(511 行为)
	if r.Server["id"] != "a" {
		t.Fatalf("server 字段: %+v", r.Server)
	}
	if _, err := e.s.RotateShare(ctx, "nope"); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("不存在的服务器: %v", err)
	}
	// 状态里保存新码/代数
	var st state
	e.s.Store.Load(stateFile, &st)
	if st.Shares["a"] == nil || st.Shares["a"].PairCode != r.PairCode || st.Shares["a"].Gen != r.Gen {
		t.Fatalf("状态未更新: %+v", st.Shares["a"])
	}
	_ = rid
}

func cloneAnyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
