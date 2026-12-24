package directhosts

import (
	"reflect"
	"testing"
)

func TestCollectProxyRoutes(t *testing.T) {
	subs := []any{
		map[string]any{
			"id": "s1", "proxyOutbound": " 组A ", "directSubscription": false, "directWebsite": false,
			"urlEntries": []any{
				map[string]any{"url": "https://Sub1.Example.com/a", "enabled": true},
				map[string]any{"url": "https://off.example.com/b", "enabled": false},
				map[string]any{"url": "https://sub1.example.com/dup", "enabled": true},
			},
			"account": map[string]any{"url": "https://Panel.Example.net/login", "apiOrigin": "https://API.Example.net"},
		},
		map[string]any{
			"id": "s2", "proxyOutbound": "组B", "directWebsite": false,
			"url":     "https://direct.example.org/sub",
			"account": map[string]any{"url": "https://panel2.example.net/"},
		},
		map[string]any{
			"id": "s3", "url": "https://skip.example.com/", "directSubscription": false,
		},
		map[string]any{
			"id": "s4", "proxyOutbound": "组A", "directSubscription": false,
			"url": "http://192.0.2.10/sub",
		},
	}
	got := CollectProxyRoutes(subs)
	want := []ProxyRoute{
		{Outbound: "组A", Domains: []string{"sub1.example.com", "panel.example.net", "api.example.net"}, Cidrs: []string{"192.0.2.10/32"}},
		{Outbound: "组B", Domains: []string{"panel2.example.net"}, Cidrs: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectProxyRoutes:\n got %+v\nwant %+v", got, want)
	}
	if got := CollectProxyRoutes(nil); len(got) != 0 {
		t.Fatalf("nil 应返回空列表: %+v", got)
	}
}
