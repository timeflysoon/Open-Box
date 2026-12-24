package mihomo

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// 520:本机局域网网段要传给 core 的 mihomoTargetRules,由 core 统一计算策略私网段挖洞与保护范围。
func TestBuildConfigPassesLocalSubnetsToTargetRules(t *testing.T) {
	base := minimalCall(t)
	var got map[string]any
	call := func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
		if method == "mihomoTargetRules" && len(args) > 0 {
			got, _ = args[0].(map[string]any)
		}
		return base.call(ctx, method, args...)
	}
	in := minimalInput()
	in.LocalSubnets = []string{"192.168.2.0/24", "fd00::/64"}
	if _, err := BuildConfig(context.Background(), in, BuildDeps{
		FS: newMemFS(), Compiler: NewCompiler(call),
		RulesDir: "/d/mihomo/rules", MihomoDir: "/d/mihomo",
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.2.0/24", "fd00::/64"}
	if !reflect.DeepEqual(got["localSubnets"], want) {
		t.Fatalf("mihomoTargetRules 应收到本机网段 %v,实际 %#v", want, got["localSubnets"])
	}
	if _, old := got["policyDirectCidrs"]; old {
		t.Fatalf("不再传旧的 policyDirectCidrs: %#v", got["policyDirectCidrs"])
	}
}
