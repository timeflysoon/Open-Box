package profile

import (
	"strings"
	"testing"
)

func validRoutingPatch(routing map[string]any) map[string]any {
	return map[string]any{"routing": routing}
}

func TestUnlockScheduleDefaultsAndValidation(t *testing.T) {
	d := Default()
	us, ok := d["unlockSchedule"].(map[string]any)
	if !ok || us["intervalDays"] != float64(3) || us["startHour"] != float64(4) {
		t.Fatalf("default unlockSchedule = %#v", d["unlockSchedule"])
	}
	cases := []struct {
		p   map[string]any
		err string
	}{
		{map[string]any{"unlockSchedule": "x"}, "unlockSchedule must be an object"},
		{map[string]any{"unlockSchedule": map[string]any{"intervalDays": float64(2)}}, "unlockSchedule.intervalDays must be 1, 3, or 7"},
		{map[string]any{"unlockSchedule": map[string]any{"intervalDays": 3.5}}, "unlockSchedule.intervalDays must be 1, 3, or 7"},
		{map[string]any{"unlockSchedule": map[string]any{"startHour": float64(24)}}, "unlockSchedule.startHour must be an integer between 0 and 23"},
		{map[string]any{"unlockSchedule": map[string]any{"startHour": -1}}, "unlockSchedule.startHour must be an integer between 0 and 23"},
		{map[string]any{"unlockSchedule": map[string]any{"intervalDays": float64(1), "startHour": float64(23)}}, ""},
		{map[string]any{"unlockSchedule": map[string]any{"intervalDays": float64(7), "startHour": float64(0)}}, ""},
	}
	for i, c := range cases {
		err := Check(c.p)
		if c.err == "" && err != nil {
			t.Errorf("case %d unexpected err: %v", i, err)
		}
		if c.err != "" && (err == nil || err.Error() != c.err) {
			t.Errorf("case %d want %q got %v", i, c.err, err)
		}
	}
}

func TestUnlockFilterPolicyValidation(t *testing.T) {
	okPatch := validRoutingPatch(map[string]any{"policies": []any{
		map[string]any{"name": "流媒体", "unlockFilter": []any{"netflix:full", "disneyplus"}, "unlockFilterMode": "and"},
		map[string]any{"name": "AI", "unlockFilter": []any{" ChatGPT ", "NETFLIX:ORIGINALS"}, "unlockFilterMode": "or"},
		map[string]any{"name": "max32", "unlockFilter": func() []any {
			a := make([]any, 32)
			for i := range a {
				a[i] = "chatgpt"
			}
			return a
		}()},
	}})
	if err := Check(okPatch); err != nil {
		t.Fatalf("valid unlockFilter rejected: %v", err)
	}
	cases := []struct {
		routing map[string]any
		want    string
	}{
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": "netflix:full"}}}, "routing.policies[].unlockFilter: unlockFilter 必须是字符串数组"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": []any{"netflix:full", 1}}}}, "routing.policies[].unlockFilter: unlockFilter 只能包含字符串"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": func() []any {
			a := make([]any, 33)
			for i := range a {
				a[i] = "netflix:full"
			}
			return a
		}()}}}, "routing.policies[].unlockFilter: unlockFilter 项数超出限制"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": []any{"unknown"}}}}, "未知的解锁能力项：unknown"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": []any{"netflix"}}}}, "未知的解锁能力项：netflix"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilter": []any{"netflix:full", "netflix:originals"}}}}, "routing.policies[].unlockFilter: Netflix 解锁条件不能同时选择「全部剧集」和「仅自制剧」"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilterMode": float64(1)}}}, "routing.policies[].unlockFilterMode: unlockFilterMode 必须是字符串（and 或 or）"},
		{map[string]any{"policies": []any{map[string]any{"name": "A", "unlockFilterMode": "xor"}}}, "routing.policies[].unlockFilterMode: unlockFilterMode 仅支持 and 或 or"},
		{map[string]any{"custom": map[string]any{"unlockFilter": []any{"netflix:full"}}}, "routing.custom does not support unlockFilter"},
		{map[string]any{"custom": map[string]any{"unlockFilterMode": "or"}}, "routing.custom does not support unlockFilterMode"},
		{map[string]any{"fallbackUnlockFilter": []any{"netflix:full"}}, "fallback target routing does not support unlockFilter"},
		{map[string]any{"fallbackUnlockFilterMode": "or"}, "fallback target routing does not support unlockFilterMode"},
	}
	for _, c := range cases {
		err := Check(validRoutingPatch(c.routing))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want error containing %q, got %v", c.want, err)
		}
	}
}

func TestUnlockSchedulePersistsThroughPatch(t *testing.T) {
	svc, _ := newSvc(t, nil)
	if _, err := svc.Patch(t.Context(), map[string]any{"unlockSchedule": map[string]any{"intervalDays": float64(7), "startHour": float64(6)}}); err != nil {
		t.Fatalf("patch unlockSchedule: %v", err)
	}
	p, err := svc.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	us, _ := p["unlockSchedule"].(map[string]any)
	if us["intervalDays"] != float64(7) || us["startHour"] != float64(6) {
		t.Fatalf("persisted unlockSchedule = %#v", us)
	}
}

func TestUnlockPolicyFieldsNormalized(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := t.Context()
	got, err := svc.Patch(ctx, map[string]any{"routing": map[string]any{"policies": []any{
		map[string]any{"id": "p1", "name": "流媒体", "domain": []any{"x.com"}, "unlockFilter": []any{" Netflix:Full ", "4gtv", "netflix:full"}, "unlockFilterMode": "AND"},
		map[string]any{"id": "p2", "name": "AI", "domain": []any{"y.com"}, "unlockFilter": []any{" ChatGPT "}, "unlockFilterMode": "or"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ps := got["routing"].(map[string]any)["policies"].([]any)
	p1 := ps[0].(map[string]any)
	flt := p1["unlockFilter"].([]any)
	if len(flt) != 2 || flt[0] != "4gtv" || flt[1] != "netflix:full" {
		t.Fatalf("unlockFilter not normalized: %#v", flt)
	}
	if _, has := p1["unlockFilterMode"]; has {
		t.Fatalf("and should omit unlockFilterMode: %#v", p1)
	}
	p2 := ps[1].(map[string]any)
	if p2["unlockFilter"].([]any)[0] != "chatgpt" || p2["unlockFilterMode"] != "or" {
		t.Fatalf("or policy wrong: %#v", p2)
	}
	// GET 读出也保持规整形态。
	read, _ := svc.Get(ctx)
	rp := read["routing"].(map[string]any)["policies"].([]any)[0].(map[string]any)
	if rp["unlockFilter"].([]any)[0] != "4gtv" || rp["unlockFilterMode"] != nil {
		if _, has := rp["unlockFilterMode"]; has {
			t.Fatalf("GET unlockFilterMode not omitted: %#v", rp)
		}
	}
}

func TestUnlockScheduleBackupReplaceRoundTrip(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := t.Context()
	// 整体替换(备份导入):带 unlockSchedule 与策略 unlockFilter 的档案应保留这两项。
	in := map[string]any{
		"unlockSchedule": map[string]any{"intervalDays": float64(7), "startHour": float64(6)},
		"routing": map[string]any{"policies": []any{
			map[string]any{"id": "p1", "name": "流媒体", "unlockFilter": []any{"netflix:full"}, "unlockFilterMode": "or"},
		}},
	}
	got, err := svc.Replace(ctx, in)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	us, _ := got["unlockSchedule"].(map[string]any)
	if us["intervalDays"] != float64(7) || us["startHour"] != float64(6) {
		t.Fatalf("unlockSchedule lost on replace: %#v", us)
	}
	routing, _ := got["routing"].(map[string]any)
	pols, _ := routing["policies"].([]any)
	if len(pols) != 1 {
		t.Fatalf("policies lost: %#v", pols)
	}
	p0 := pols[0].(map[string]any)
	if p0["unlockFilterMode"] != "or" || p0["unlockFilter"] == nil {
		t.Fatalf("unlockFilter lost on replace: %#v", p0)
	}
	// 导入非法 unlockSchedule 应校验拒绝,且不覆盖现有档案。
	if err := svc.CheckReplace(ctx, map[string]any{"unlockSchedule": map[string]any{"intervalDays": float64(2)}}); err == nil || !strings.Contains(err.Error(), "unlockSchedule.intervalDays must be 1, 3, or 7") {
		t.Fatalf("invalid backup unlockSchedule not rejected: %v", err)
	}
	// 导出(Get)仍带 unlockSchedule 默认/值。
	p, _ := svc.Get(ctx)
	if us, _ := p["unlockSchedule"].(map[string]any); us["intervalDays"] != float64(7) {
		t.Fatalf("export unlockSchedule wrong: %#v", p["unlockSchedule"])
	}
}
