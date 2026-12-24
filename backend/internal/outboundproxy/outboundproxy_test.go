package outboundproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveLeafMessages(t *testing.T) {
	proxies := map[string]clashProxy{
		"直连": {Name: "直连", Type: "direct"},
		"拒绝": {Name: "拒绝", Type: "block"},
		"n1": {Name: "n1", Type: "vless"},
		"g1": {Name: "g1", Type: "selector", Now: "n1"},
		"g2": {Name: "g2", Type: "selector", Now: "直连"},
		"g3": {Name: "g3", Type: "urltest", Now: "拒绝"},
		"g4": {Name: "g4", Type: "selector"},
		"a":  {Name: "a", Type: "selector", Now: "b"},
		"b":  {Name: "b", Type: "selector", Now: "a"},
	}
	cases := []struct {
		name, want, wantLeaf string
	}{
		{"无", "代理出口「无」不存在或已停用", ""},
		{"a", "代理出口「a」存在循环依赖", ""},
		{"g2", "代理出口「g2」当前落点为直连，不需要经临时代理转发", ""},
		{"g3", "代理出口「g3」当前没有可用节点（落点「拒绝」）", ""},
		{"g4", "代理出口「g4」当前没有可用节点（落点「g4」）", ""},
		{"g1", "", "n1"},
		{"n1", "", "n1"},
	}
	for _, c := range cases {
		leaf, err := resolveLeaf(c.name, proxies)
		if c.want != "" {
			if err == nil || err.Error() != c.want {
				t.Errorf("%s: got (%q,%v), want error %q", c.name, leaf, err, c.want)
			}
			continue
		}
		if err != nil || leaf != c.wantLeaf {
			t.Errorf("%s: got (%q,%v), want leaf %q", c.name, leaf, err, c.wantLeaf)
		}
	}
}

func TestResolveKernelNotRunning(t *testing.T) {
	s := New(Deps{})
	if _, _, err := s.Resolve(context.Background(), "g1"); err == nil || err.Error() != "内核没在运行(回环入站连不上)" {
		t.Fatalf("没有控制接口应报内核没在运行: %v", err)
	}
}

func TestResolveUnsupportedLeafForTempProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxies" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"proxies":{"直连":{"name":"直连","type":"direct"},"n1":{"name":"n1","type":"vless"},"g1":{"name":"g1","type":"selector","now":"n1"}}}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	s := New(Deps{
		Controller:    func() (string, string, error) { return addr, "", nil },
		SingBoxConfig: func(context.Context) (map[string]any, error) { return map[string]any{"outbounds": []any{}}, nil },
	})
	if _, _, err := s.Resolve(context.Background(), "g1"); err == nil || err.Error() != "代理出口节点「n1」不支持作为临时代理" {
		t.Fatalf("配置里没有叶子应报不支持: %v", err)
	}
}
