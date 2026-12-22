package targetrouting

import (
	"context"
	"errors"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/policyentries"
)

// 511 的目标覆写命中:source=override、排在站点集自己的命中之前;域名精确(子域不算)、IP 单个地址;停用站点集不命中。
func TestFindTargetOverrides(t *testing.T) {
	src := newFake()
	src.routing.TargetOverrides = []policyentries.TargetOverride{
		{Target: "www.netflix.com", PolicyID: "a"},
		{Target: "1.2.3.4", PolicyID: "b"},
		{Target: "example.org", PolicyID: "off"}, // 停用站点集
	}
	s := New(src, &memStore{list: policyList()})
	ctx := context.Background()

	res, err := s.Find(ctx, "www.netflix.com", "domain", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) < 2 {
		t.Fatalf("应有 override + policy 两条命中: %+v", res.Matches)
	}
	m := res.Matches[0]
	if m.Source != SourceOverride || m.Name != "流媒体" || m.PolicyID != "a" || m.Type != TypeDomain || m.Value != "www.netflix.com" || !m.Removable {
		t.Fatalf("override 命中 = %+v", m)
	}
	hasPolicy := false
	for _, x := range res.Matches[1:] {
		if x.Source == SourcePolicy {
			hasPolicy = true
		}
	}
	if !hasPolicy || res.Matches[1].Source != SourceRuleset {
		t.Fatalf("override 之后应先排规则集命中再排站点集自己的命中: %+v", res.Matches)
	}
	// 子域不命中 override(仍然只有 policy 的 domain_suffix 命中)
	res2, _ := s.Find(ctx, "sub.www.netflix.com", "domain", false)
	for _, x := range res2.Matches {
		if x.Source == SourceOverride {
			t.Fatalf("子域不该命中 override: %+v", x)
		}
	}
	// IP 覆写
	res3, _ := s.Find(ctx, "1.2.3.4", "ip", false)
	if len(res3.Matches) != 1 || res3.Matches[0].Source != SourceOverride || res3.Matches[0].Type != typeIP || res3.Matches[0].Value != "1.2.3.4" || res3.Matches[0].Name != "国内" {
		t.Fatalf("IP override 命中 = %+v", res3.Matches)
	}
	// 停用站点集上的覆写不命中
	res4, _ := s.Find(ctx, "example.org", "domain", false)
	if len(res4.Matches) != 0 {
		t.Fatalf("停用站点集的覆写不该命中: %+v", res4.Matches)
	}
}

// 511:DELETE 的 source=override 删的是 routing.targetOverrides 那条(按 value+policyId 匹配);找不到回 409。
func TestRemoveTargetOverride(t *testing.T) {
	ms := &memStore{overrides: []any{
		map[string]any{"target": "example.com", "policyId": "a"},
		map[string]any{"target": "1.2.3.4", "policyId": "a"},
	}}
	s := New(newFake(), ms)
	ctx := context.Background()
	c, err := s.Remove(ctx, RemoveRequest{Source: SourceOverride, PolicyID: "a", Type: TypeDomain, Value: "EXAMPLE.COM."})
	if err != nil || !c.Changed || len(ms.overrides) != 1 {
		t.Fatalf("删 override 失败: c=%+v err=%v left=%v", c, err, ms.overrides)
	}
	var ce *ConflictError
	if _, err := s.Remove(ctx, RemoveRequest{Source: SourceOverride, PolicyID: "a", Type: TypeDomain, Value: "example.com"}); !errors.As(err, &ce) {
		t.Fatalf("再删应 409 ConflictError: %v", err)
	}
}
