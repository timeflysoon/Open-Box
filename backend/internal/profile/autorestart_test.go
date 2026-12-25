package profile

import (
	"context"
	"testing"
)

func TestDefaultAutoRestart(t *testing.T) {
	p := Default()
	ar, ok := p["autoRestart"].(map[string]any)
	if !ok {
		t.Fatalf("Default 缺少 autoRestart 对象: %#v", p["autoRestart"])
	}
	if ar["enabled"] != false || ar["hour"] != float64(4) || ar["days"] != float64(1) {
		t.Errorf("autoRestart 默认值: %#v", ar)
	}
	if err := Check(p); err != nil {
		t.Errorf("Default 档案应通过校验: %v", err)
	}
}

func TestCheckAutoRestart(t *testing.T) {
	with := func(v any) map[string]any {
		return map[string]any{"autoRestart": v}
	}
	if err := Check(with(map[string]any{"enabled": true, "hour": float64(0), "days": float64(30)})); err != nil {
		t.Errorf("边界合法值被拒: %v", err)
	}
	if err := Check(with(map[string]any{"enabled": false, "hour": float64(23), "days": float64(1)})); err != nil {
		t.Errorf("边界合法值被拒: %v", err)
	}
	// 缺字段/整个对象没有都放行（默认值在 Default/effective 层补）
	if err := Check(map[string]any{}); err != nil {
		t.Errorf("没有 autoRestart 应放行: %v", err)
	}
	if err := Check(with(map[string]any{})); err != nil {
		t.Errorf("空 autoRestart 应放行: %v", err)
	}

	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"不是对象", "x", "autoRestart must be an object"},
		{"数组", []any{}, "autoRestart must be an object"},
		{"null", nil, "autoRestart must be an object"},
		{"enabled 不是布尔", map[string]any{"enabled": "true"}, "autoRestart.enabled must be a boolean"},
		{"enabled 数字", map[string]any{"enabled": float64(1)}, "autoRestart.enabled must be a boolean"},
		{"hour 负数", map[string]any{"hour": float64(-1)}, "autoRestart.hour must be an integer 0-23"},
		{"hour 24", map[string]any{"hour": float64(24)}, "autoRestart.hour must be an integer 0-23"},
		{"hour 小数", map[string]any{"hour": float64(1.5)}, "autoRestart.hour must be an integer 0-23"},
		{"hour 字符串", map[string]any{"hour": "4"}, "autoRestart.hour must be an integer 0-23"},
		{"hour null", map[string]any{"hour": nil}, "autoRestart.hour must be an integer 0-23"},
		{"days 0", map[string]any{"days": float64(0)}, "autoRestart.days must be an integer 1-30"},
		{"days 31", map[string]any{"days": float64(31)}, "autoRestart.days must be an integer 1-30"},
		{"days 小数", map[string]any{"days": float64(2.5)}, "autoRestart.days must be an integer 1-30"},
		{"days 布尔", map[string]any{"days": true}, "autoRestart.days must be an integer 1-30"},
	}
	for _, c := range cases {
		err := Check(with(c.value))
		if err == nil {
			t.Errorf("%s: 应报错 %q，实际通过", c.name, c.want)
			continue
		}
		if err.Error() != c.want {
			t.Errorf("%s: 错误 %q，期望 %q", c.name, err.Error(), c.want)
		}
	}
}

func TestPatchAutoRestartExplicitNullRejected(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	cases := []struct {
		name  string
		patch map[string]any
		want  string
	}{
		{"whole null", map[string]any{"autoRestart": nil}, "autoRestart must be an object"},
		{"enabled null", map[string]any{"autoRestart": map[string]any{"enabled": nil}}, "autoRestart.enabled must be a boolean"},
		{"hour null", map[string]any{"autoRestart": map[string]any{"hour": nil}}, "autoRestart.hour must be an integer 0-23"},
		{"days null", map[string]any{"autoRestart": map[string]any{"days": nil}}, "autoRestart.days must be an integer 1-30"},
	}
	for _, c := range cases {
		_, err := svc.Patch(ctx, c.patch)
		if err == nil {
			t.Errorf("%s: 应拒绝，实际保存成功", c.name)
			continue
		}
		if err.Error() != c.want {
			t.Errorf("%s: 错误 %q，期望 %q", c.name, err.Error(), c.want)
		}
	}
	// 失败后档案仍是默认值
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ar := got["autoRestart"].(map[string]any)
	if ar["enabled"] != false || ar["hour"] != float64(4) || ar["days"] != float64(1) {
		t.Errorf("失败 patch 改动了档案: %#v", ar)
	}
	// 合法 patch 可保存
	if _, err := svc.Patch(ctx, map[string]any{"autoRestart": map[string]any{"enabled": true, "hour": float64(23), "days": float64(30)}}); err != nil {
		t.Fatalf("合法 patch 失败: %v", err)
	}
	got, _ = svc.Get(ctx)
	ar = got["autoRestart"].(map[string]any)
	if ar["enabled"] != true || ar["hour"] != float64(23) || ar["days"] != float64(30) {
		t.Errorf("保存结果: %#v", ar)
	}
}
