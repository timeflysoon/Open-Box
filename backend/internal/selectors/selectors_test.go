package selectors

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

func TestParseConfigs(t *testing.T) {
	sb := ParseSingBox(map[string]any{"outbounds": []any{
		map[string]any{"type": "selector", "tag": "G", "outbounds": []any{"a", "b"}},
		map[string]any{"type": "urltest", "tag": "U", "outbounds": []any{"a"}},
		map[string]any{"type": "selector", "tag": "空", "outbounds": []any{}},
	}})
	if !reflect.DeepEqual(sb, map[string][]string{"G": {"a", "b"}}) {
		t.Fatalf("sing-box = %v", sb)
	}
	mh := ParseMihomo(map[string]any{"proxy-groups": []any{
		map[string]any{"name": "S", "type": "select", "proxies": []any{"a", "b"}},
		map[string]any{"name": "A", "type": "url-test", "proxies": []any{"a"}},
	}})
	if !reflect.DeepEqual(mh, map[string][]string{"S": {"a", "b"}}) {
		t.Fatalf("mihomo = %v", mh)
	}
}

func TestMigrateRestoresValidChoicesAndDropsStale(t *testing.T) {
	var puts []string
	do := func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
		switch {
		case method == http.MethodGet && path == "/proxies":
			b, _ := json.Marshal(map[string]any{"proxies": map[string]any{
				"G":   map[string]any{"type": "Selector", "now": "默认"},
				"已选":  map[string]any{"type": "Selector", "now": "a"},
				"无期望": map[string]any{"type": "Selector", "now": "x"},
				"被删组": map[string]any{"type": "Selector", "now": "x"},
			}})
			return 200, b, nil
		case method == http.MethodPut:
			var m map[string]string
			_ = json.Unmarshal(body, &m)
			puts = append(puts, path+"="+m["name"])
			return 204, nil, nil
		}
		return 404, nil, nil
	}
	groups := map[string][]string{
		"G":   {"默认", "旧选", "新选"},
		"已选":  {"a", "b"},
		"无期望": {"x", "y"},
		"坏期望": {"p", "q"},
	}
	applied, err := Migrate(context.Background(), groups, map[string]any{
		"G":   "旧选",  // 有效 -> 恢复
		"已选":  "a",   // 当前一致 -> 不 PUT
		"无期望": "",    // 期望空 -> 保留当前值 x
		"坏期望": "zzz", // 不在成员表 -> 不选(当前为空)
		"被删组": "x",   // 配置里已没有 -> 丢弃
	}, do)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"G": "旧选", "已选": "a", "无期望": "x"}
	if !reflect.DeepEqual(applied, want) {
		t.Fatalf("applied=%v want %v", applied, want)
	}
	if !reflect.DeepEqual(puts, []string{"/proxies/G=旧选"}) {
		t.Fatalf("只应恢复变化且有效的 G: %v", puts)
	}
}

// 期望值来自快照 + 待生效覆盖:较新的待生效值优先于旧快照,即使旧值也有效。
func TestMigratePrefersDesiredOverride(t *testing.T) {
	var called string
	do := func(_ context.Context, method, path string, _ []byte) (int, []byte, error) {
		if method == http.MethodGet {
			return 200, []byte(`{"proxies":{"G":{"now":"a"}}}`), nil
		}
		called = path
		return 204, nil, nil
	}
	applied, err := Migrate(context.Background(), map[string][]string{"G": {"a", "b"}}, map[string]any{"G": "b"}, do)
	if err != nil || applied["G"] != "b" || called != "/proxies/G" {
		t.Fatalf("applied=%v called=%q err=%v", applied, called, err)
	}
}

func TestMigrateFailureIsReported(t *testing.T) {
	do := func(_ context.Context, method, path string, _ []byte) (int, []byte, error) {
		if method == http.MethodGet {
			return 200, []byte(`{"proxies":{"G":{"now":"a"}}}`), nil
		}
		return 500, []byte(`{"message":"boom"}`), nil
	}
	if _, err := Migrate(context.Background(), map[string][]string{"G": {"a", "b"}}, map[string]any{"G": "b"}, do); err == nil {
		t.Fatal("PUT 失败应返回错误")
	}
	// GET 失败
	if _, err := Migrate(context.Background(), map[string][]string{"G": {"a"}}, map[string]any{"G": "a"},
		func(context.Context, string, string, []byte) (int, []byte, error) {
			return 0, nil, errors.New("断线")
		}); err == nil {
		t.Fatal("GET 失败应返回错误")
	}
}

func TestMigrateRollsBackPartialChangesOnFailure(t *testing.T) {
	var puts []string
	do := func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
		if method == http.MethodGet {
			return 200, []byte(`{"proxies":{"A":{"now":"a1"},"B":{"now":"b1"}}}`), nil
		}
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		puts = append(puts, path+"="+m["name"])
		if path == "/proxies/B" && m["name"] == "b2" {
			return 500, []byte("boom"), nil
		}
		return 204, nil, nil
	}
	_, err := Migrate(context.Background(), map[string][]string{"A": {"a1", "a2"}, "B": {"b1", "b2"}},
		map[string]any{"A": "a2", "B": "b2"}, do)
	if err == nil {
		t.Fatal("B 切换失败应报错")
	}
	want := []string{"/proxies/A=a2", "/proxies/B=b2", "/proxies/A=a1"}
	if !reflect.DeepEqual(puts, want) {
		t.Fatalf("已切换的 A 应回滚回 a1: got %v want %v", puts, want)
	}
}

func TestParseSkipsUnlockDerivedGroups(t *testing.T) {
	sb := map[string]any{"outbounds": []any{
		map[string]any{"type": "selector", "tag": "__uf:p:p1", "outbounds": []any{"__uf:all-auto:abc"}},
		map[string]any{"type": "selector", "tag": "__uf:all-auto:abc", "outbounds": []any{"n1"}},
		map[string]any{"type": "selector", "tag": "普通", "outbounds": []any{"n1"}},
	}}
	got := ParseSingBox(sb)
	if _, has := got["__uf:p:p1"]; has {
		t.Fatalf("sing-box wrapper selector must be skipped: %v", got)
	}
	if _, has := got["__uf:all-auto:abc"]; has {
		t.Fatalf("sing-box filtered group must be skipped: %v", got)
	}
	if _, has := got["普通"]; !has {
		t.Fatalf("normal selector missing: %v", got)
	}
	mh := map[string]any{"proxy-groups": []any{
		map[string]any{"type": "select", "name": "__uf:p:p1", "proxies": []any{"__uf:all-auto:abc"}},
		map[string]any{"type": "select", "name": "普通", "proxies": []any{"n1"}},
	}}
	gotm := ParseMihomo(mh)
	if _, has := gotm["__uf:p:p1"]; has {
		t.Fatalf("mihomo wrapper selector must be skipped: %v", gotm)
	}
	if _, has := gotm["普通"]; !has {
		t.Fatalf("normal mihomo selector missing: %v", gotm)
	}
}

// 520:故障转移手动页签的内部 selector(__fo:...)要参与选择解析与恢复;只跳过 __uf: 解锁派生组。
func TestParseAndMigrateFailoverManualLane(t *testing.T) {
	sb := ParseSingBox(map[string]any{"outbounds": []any{
		map[string]any{"type": "selector", "tag": "__fo:f:m", "outbounds": []any{"m1", "m2"}},
		map[string]any{"type": "selector", "tag": "__uf:all-auto:x", "outbounds": []any{"n1"}},
	}})
	if !reflect.DeepEqual(sb["__fo:f:m"], []string{"m1", "m2"}) {
		t.Fatalf("sing-box 手动页签 selector 应保留: %v", sb)
	}
	if _, has := sb["__uf:all-auto:x"]; has {
		t.Fatalf("sing-box __uf: 派生组应跳过: %v", sb)
	}
	mh := ParseMihomo(map[string]any{"proxy-groups": []any{
		map[string]any{"name": "__fo:f:m", "type": "select", "proxies": []any{"m1", "m2"}},
		map[string]any{"name": "__uf:all-auto:x", "type": "select", "proxies": []any{"n1"}},
	}})
	if !reflect.DeepEqual(mh["__fo:f:m"], []string{"m1", "m2"}) {
		t.Fatalf("mihomo 手动页签 select 应保留: %v", mh)
	}
	if _, has := mh["__uf:all-auto:x"]; has {
		t.Fatalf("mihomo __uf: 派生组应跳过: %v", mh)
	}

	var putBody string
	do := func(_ context.Context, method, path string, body []byte) (int, []byte, error) {
		if method == http.MethodGet {
			return 200, []byte(`{"proxies":{"__fo:f:m":{"now":"m1"}}}`), nil
		}
		putBody = string(body)
		return 204, nil, nil
	}
	applied, err := Migrate(context.Background(), map[string][]string{"__fo:f:m": {"m1", "m2"}},
		map[string]any{"__fo:f:m": "m2"}, do)
	if err != nil || applied["__fo:f:m"] != "m2" || putBody != `{"name":"m2"}` {
		t.Fatalf("手动页签选择应恢复: applied=%v body=%q err=%v", applied, putBody, err)
	}
}
