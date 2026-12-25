package subscriptions

import (
	"context"
	"net/http"
	"reflect"
	"testing"
)

// PATCH nodeDns 对启用订阅属于配置变化:要同步跑在线热更新,并把失败 reason 与 pendingRestart.details 带回。
func TestPatchNodeDNSChangeRunsAppliedWithReasonDetails(t *testing.T) {
	e := newEnv(t)
	e.pages["https://a.example/sub"] = links("A")
	id := e.create(t, "S", "https://a.example/sub", map[string]any{
		"nodeDns": map[string]any{"url": "udp://223.5.5.5"},
	})
	applyCalls := 0
	details := []string{"dns_node_resolver", "nodes_and_groups"}
	reasons := []string{"dns", "nodes"}
	mux := http.NewServeMux()
	Register(mux, Deps{
		Subs:    e.svc,
		Runtime: func(context.Context) (bool, bool) { return true, true },
		Apply: func(context.Context) ApplyResult {
			applyCalls++
			return ApplyResult{OK: false, Message: "新增或变更的节点专用 DNS 需要重启内核后生效", Reason: "dns-infrastructure"}
		},
		PendingDetails: func(context.Context) (bool, []string, []string) {
			return true, reasons, details
		},
	})
	e.h = mux

	code, m := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"nodeDns": map[string]any{"url": "udp://119.29.29.29"},
	})
	if code != 200 || m["changed"] != true || applyCalls != 1 {
		t.Fatalf("PATCH nodeDns 应触发在线热更新: code=%d apply=%d m=%v", code, applyCalls, m)
	}
	ap, _ := m["applied"].(map[string]any)
	if ap == nil || ap["ok"] != false || ap["changed"] != float64(0) || ap["reason"] != "dns-infrastructure" ||
		ap["message"] != "新增或变更的节点专用 DNS 需要重启内核后生效" {
		t.Fatalf("applied 字段不对: %v", ap)
	}
	pr, _ := ap["pendingRestart"].(map[string]any)
	if pr == nil || pr["pending"] != true {
		t.Fatalf("pendingRestart=%v", pr)
	}
	if got := toStrings(pr["reasons"]); !reflect.DeepEqual(got, []string{"dns", "nodes"}) {
		t.Fatalf("reasons=%v", pr["reasons"])
	}
	if got := toStrings(pr["details"]); !reflect.DeepEqual(got, details) {
		t.Fatalf("details=%v", pr["details"])
	}

	// 停用订阅改 nodeDns 不影响配置,不算 changed,不带 applied。
	code, m = e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{"enabled": false})
	if code != 200 || m["changed"] != true {
		t.Fatalf("停用: %d %v", code, m)
	}
	applyBefore := applyCalls
	code, m = e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"nodeDns": map[string]any{"url": "udp://223.5.5.5"},
	})
	if code != 200 || m["changed"] != false || m["applied"] != nil || applyCalls != applyBefore {
		t.Fatalf("停用订阅改 nodeDns 不应触发热更新: %d %v apply=%d", code, m, applyCalls)
	}
	// 相同 nodeDns 不改 changed。
	code, m = e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{
		"nodeDns": map[string]any{"url": "udp://223.5.5.5"},
	})
	if code != 200 || m["changed"] != false || m["applied"] != nil {
		t.Fatalf("相同 nodeDns 不应变化: %d %v", code, m)
	}
}

func toStrings(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if s, ok2 := v.([]string); ok2 {
			return s
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
