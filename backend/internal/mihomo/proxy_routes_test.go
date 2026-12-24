package mihomo

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestCollectSubscriptionProxyRoutes(t *testing.T) {
	subs := []map[string]any{
		{
			"id": "s1", "proxyOutbound": " 组A ", "directSubscription": false, "directWebsite": false,
			"urlEntries": []any{
				map[string]any{"url": "https://Sub1.Example.com/a", "enabled": true},
				map[string]any{"url": "https://off.example.com/b", "enabled": false},
			},
			"account": map[string]any{"url": "https://Panel.Example.net/login", "apiOrigin": "https://api.example.net"},
		},
		{
			"id": "s2", "proxyOutbound": "组B", "directWebsite": false,
			"url":     "https://direct.example.org/sub",
			"account": map[string]any{"url": "https://panel2.example.net/"},
		},
		{"id": "s3", "url": "https://skip.example.com/", "directSubscription": false},
	}
	got := CollectSubscriptionProxyRoutes(subs)
	want := []SubscriptionProxyRoute{
		{Outbound: "组A", Domains: []string{"sub1.example.com", "panel.example.net", "api.example.net"}, CIDRs: []string{}},
		{Outbound: "组B", Domains: []string{"panel2.example.net"}, CIDRs: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectSubscriptionProxyRoutes:\n got %+v\nwant %+v", got, want)
	}
}

func TestMihomoFingerprintIncludesSubscriptionProxyRoutes(t *testing.T) {
	base := map[string]any{"id": "s1", "url": "https://sub.example.com/a", "directSubscription": false, "proxyOutbound": "组A"}
	other := map[string]any{"id": "s1", "url": "https://sub.example.com/a", "directSubscription": false, "proxyOutbound": "组B"}
	profile := map[string]any{"routing": map[string]any{}}
	a := Fingerprint(profile, []any{}, []any{}, []map[string]any{base}, func(map[string]any) error { return nil })
	b := Fingerprint(profile, []any{}, []any{}, []map[string]any{other}, func(map[string]any) error { return nil })
	if a == b {
		t.Fatal("proxyOutbound 变化应改变 mihomo 输入指纹")
	}
	none := map[string]any{"id": "s1", "url": "https://sub.example.com/a", "directSubscription": false}
	c := Fingerprint(profile, []any{}, []any{}, []map[string]any{none}, func(map[string]any) error { return nil })
	if a == c {
		t.Fatal("配置 proxyOutbound 应改变 mihomo 输入指纹")
	}
}

func TestBuildConfigPassesSubscriptionProxyRoutes(t *testing.T) {
	base := minimalCall(t)
	var got map[string]any
	call := func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
		if method == "mihomoTargetRules" && len(args) > 0 {
			got, _ = args[0].(map[string]any)
		}
		return base.call(ctx, method, args...)
	}
	in := minimalInput()
	in.Subscriptions = []map[string]any{{
		"id": "s1", "url": "https://sub.example.com/a", "directSubscription": false, "proxyOutbound": "PROXY",
	}}
	if _, err := BuildConfig(context.Background(), in, BuildDeps{
		FS: newMemFS(), Compiler: NewCompiler(call),
		RulesDir: "/d/mihomo/rules", MihomoDir: "/d/mihomo",
	}); err != nil {
		t.Fatal(err)
	}
	routes, ok := got["subscriptionProxyRoutes"].([]SubscriptionProxyRoute)
	if !ok || len(routes) != 1 || routes[0].Outbound != "PROXY" || !reflect.DeepEqual(routes[0].Domains, []string{"sub.example.com"}) {
		t.Fatalf("mihomoTargetRules 应收到订阅代理出口路由: %#v", got["subscriptionProxyRoutes"])
	}
}
