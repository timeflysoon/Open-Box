package subs

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestNameConflictAgainstGroupsAndPolicies(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(st, nil)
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
	check := func(tag, action, want string) {
		t.Helper()
		err := s.nameConflict([]sub.Node{{Tag: tag}}, "机场", action)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s(%s) 错误文案 = %v,应含 %q", tag, action, err, want)
		}
	}
	check("AI", "save", "订阅「机场」的节点「AI」和目标分流「AI」同名,没有保存。请在这条订阅的改名规则里改掉这个名字,或者给目标分流「AI」换个名字")
	check("香港-自动", "save", "和节点组「香港-自动」同名")
	check("链", "update", "更新后的节点「链」和链式代理「链」同名,这次更新没有保存(旧节点照用)。请在这条订阅的改名规则里改掉这个名字,或者给链式代理「链」换个名字")
	check("其他", "refresh", "更新后的节点「其他」和兜底目标分流「其他」同名")
	check("直连", "save", "节点「直连」和内置出口「直连」同名")
	if err := s.nameConflict([]sub.Node{{Tag: "普通节点"}}, "机场", "save"); err != nil {
		t.Fatalf("不该报错: %v", err)
	}
}
