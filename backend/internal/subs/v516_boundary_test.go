package subs

import (
	"context"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func poolNodeMap(tag string, subID *string) map[string]any {
	m := map[string]any{"tag": tag, "type": "trojan", "server": tag + ".test", "server_port": 443, "fields": map[string]any{}}
	if subID != nil {
		m["subscriptionId"] = *subID
	}
	return m
}

func sp(s string) *string { return &s }

// 516 节点池边界:保留非空 subscriptionId 的孤立节点,跳过停用订阅与空/缺失 subscriptionId 的节点。
func TestActivePoolBoundaryIncludesOrphansAndSkipsEmptySubscriptionID(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Save("subscriptions", []any{
		map[string]any{"id": "s1", "name": "A", "enabled": true, "urls": []any{}},
		map[string]any{"id": "s2", "name": "B", "enabled": false, "urls": []any{}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("nodes", []any{
		poolNodeMap("n1", sp("s1")),
		poolNodeMap("n2", sp("s2")),
		poolNodeMap("orphan", sp("gone")),
		poolNodeMap("empty", sp("")),
		poolNodeMap("missing", nil),
	}); err != nil {
		t.Fatal(err)
	}
	s := New(st, nil)
	ctx := context.Background()
	pool, err := s.PoolNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pool) != 2 || pool[0].Tag != "n1" || pool[1].Tag != "orphan" {
		t.Fatalf("活跃节点池应含启用订阅节点和孤立节点: %+v", pool)
	}
	recs, cat, err := s.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || len(cat) != 2 {
		t.Fatalf("Catalog 应返回全部订阅和活跃节点: recs=%d cat=%d", len(recs), len(cat))
	}
	if cat[0].SubscriptionID != "s1" || cat[0].SubscriptionName != "A" || cat[0].Node.Tag != "n1" {
		t.Fatalf("启用订阅节点信息不对: %+v", cat[0])
	}
	if cat[1].SubscriptionID != "gone" || cat[1].SubscriptionName != "" || cat[1].Node.Tag != "orphan" {
		t.Fatalf("孤立节点信息不对: %+v", cat[1])
	}
}

func TestDedupeNodeTagsWithReserved(t *testing.T) {
	got := dedupeNodeTagsWithReserved([]sub.Node{{Tag: "a"}, {Tag: "a"}, {Tag: "直连"}, {Tag: "a-2"}}, map[string]bool{"直连": true})
	want := []string{"a", "a-2", "直连-2", "a-2-2"}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i].Tag != want[i] {
			t.Fatalf("第 %d 个 tag=%q，应为 %q（全部 %+v）", i, got[i].Tag, want[i], got)
		}
	}
}

func TestRestoreAppendDedupesReservedNonNodeNames(t *testing.T) {
	s, st := seed(t)
	if err := st.Save("groups", []any{map[string]any{"name": "香港-自动"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("profile", map[string]any{
		"chainProxies": []any{map[string]any{"name": "链"}},
		"routing": map[string]any{
			"policies": []any{map[string]any{"name": "AI"}}, "fallbackName": "其他",
		},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Restore(context.Background(), RestoreInput{
		Mode:    RestoreAppend,
		Records: []Record{rrec("c", "C", true)},
		Nodes:   rrn("c", "香港-自动", "链", "AI", "其他", "直连", "普通"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Renamed != 5 {
		t.Fatalf("与 reserved 名冲突的 5 个节点应改名: %+v", res)
	}
	_, nodes, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(nodes["c"]))
	for _, n := range nodes["c"] {
		got = append(got, n.Tag)
	}
	want := []string{"香港-自动-2", "链-2", "AI-2", "其他-2", "直连-2", "普通"}
	if len(got) != len(want) {
		t.Fatalf("改名结果 %v，应为 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("改名结果 %v，应为 %v", got, want)
		}
	}
}
