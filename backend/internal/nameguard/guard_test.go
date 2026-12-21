package nameguard

import (
	"strings"
	"testing"
)

const chainTakenMsg = "链式代理的名称「%s」已被节点、节点组或站点集占用,请换一个"

func TestCheck(t *testing.T) {
	groups := []any{
		map[string]any{"name": "香港-自动"},
		map[string]any{"name": "直连", "kind": "direct"},
	}
	profile := map[string]any{
		"chainProxies": []any{map[string]any{"name": "住宅", "enabled": true}},
		"routing": map[string]any{
			"policies":     []any{map[string]any{"name": "AI"}},
			"fallbackName": "其他",
		},
	}
	cases := []struct {
		name  string
		prof  map[string]any
		nodes []string
		ok    bool
	}{
		{"无冲突", profile, []string{"HK-01"}, true},
		{"链撞节点", profile, []string{"住宅"}, false},
		{"链撞组", map[string]any{"chainProxies": []any{map[string]any{"name": "香港-自动"}}}, nil, false},
		{"链撞内置出口", map[string]any{"chainProxies": []any{map[string]any{"name": "直连"}}}, nil, false},
		{"链撞站点集", map[string]any{"chainProxies": []any{map[string]any{"name": "AI"}},
			"routing": map[string]any{"policies": []any{map[string]any{"name": "AI"}}}}, nil, false},
		{"链撞兜底", map[string]any{"chainProxies": []any{map[string]any{"name": "其他"}}}, nil, false},
		{"链撞改名后的兜底", map[string]any{"chainProxies": []any{map[string]any{"name": "兜底X"}},
			"routing": map[string]any{"fallbackName": "兜底X"}}, nil, false},
		{"停用的链不拦", map[string]any{"chainProxies": []any{map[string]any{"name": "住宅", "enabled": false}}}, []string{"住宅"}, true},
		{"站点集撞节点放行", profile, []string{"AI"}, true},
	}
	for _, c := range cases {
		err := Check(c.prof, c.nodes, groups)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v", c.name, err)
		}
		if err != nil && !strings.HasPrefix(c.name, "链撞") {
			t.Errorf("%s: 不应报错: %v", c.name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "已被节点、节点组或站点集占用,请换一个") {
			t.Errorf("%s: 文案不对: %v", c.name, err)
		}
	}
	// 511 文案逐字核对。
	err := Check(map[string]any{"chainProxies": []any{map[string]any{"name": "住宅"}}}, []string{"住宅"}, groups)
	want := "链式代理的名称「住宅」已被节点、节点组或站点集占用,请换一个"
	if err == nil || err.Error() != want {
		t.Fatalf("chain-node 文案: got %v want %s", err, want)
	}
	// 站点集不再由 nameGuard 检查(撞节点组 / 兜底由档案校验的英文文案负责)。
	if err := Check(profile, nil, []any{map[string]any{"name": "AI"}}); err != nil {
		t.Fatalf("站点集撞节点组不该由 nameGuard 报: %v", err)
	}
	// 链式代理和站点集互撞:链式代理一侧仍要拦。
	prof := map[string]any{
		"chainProxies": []any{map[string]any{"name": "X"}},
		"routing":      map[string]any{"policies": []any{map[string]any{"name": "X"}}},
	}
	if err := Check(prof, nil, nil); err == nil || err.Error() != "链式代理的名称「X」已被节点、节点组或站点集占用,请换一个" {
		t.Fatalf("链式代理与站点集同名应报错: %v", err)
	}
}
