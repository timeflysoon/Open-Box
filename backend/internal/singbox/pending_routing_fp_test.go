package singbox

import (
	"context"
	"reflect"
	"testing"
)

func TestFingerprintUsesRoutingFingerprintCallback(t *testing.T) {
	rfn := func(_ context.Context, routing any) (string, error) {
		m, _ := routing.(map[string]any)
		s, _ := m["stable"].(string)
		return "fp:" + s, nil
	}
	mk := func(p map[string]any) Fingerprint {
		gen := NewGenerator(nil, nil, &fpProfiles{p: p}, fpGroups{}, fpCat{}, System{RoutingFingerprint: rfn}, Options{})
		fp, err := gen.Fingerprint(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return fp
	}
	a := mk(map[string]any{"routing": map[string]any{"stable": "r1", "fallbackDefault": "direct", "policies": []any{map[string]any{"name": "国内", "default": "直连"}}}})
	b := mk(map[string]any{"routing": map[string]any{"stable": "r1", "fallbackDefault": "block", "policies": []any{map[string]any{"name": "国内", "default": "拒绝"}}}})
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("只改默认出口不应改变待重启指纹: a=%v b=%v", a, b)
	}
	c := mk(map[string]any{"routing": map[string]any{"stable": "r2", "fallbackDefault": "direct"}})
	if a[ReasonRoute] == c[ReasonRoute] {
		t.Fatalf("分流规则变化必须改变 route 指纹: a=%v c=%v", a, c)
	}
}
