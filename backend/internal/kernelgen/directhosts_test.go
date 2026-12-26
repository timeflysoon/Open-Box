package kernelgen

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

// 上游 DNS 的写法规整:裸 IP 补 53、udp:// / tcp:// 去 scheme、带 zone 与不认得的写法跳过。
func TestResolverServers(t *testing.T) {
	got := resolverServers([]any{"223.5.5.5", "udp://1.1.1.1:53", "tcp://8.8.8.8", "[2001:4860:4860::8888]:53",
		"fe80::1%wan6", "", "not-an-ip", 42, "223.5.5.5:53"})
	want := []string{"223.5.5.5:53", "1.1.1.1:53", "8.8.8.8:53", "[2001:4860:4860::8888]:53"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// 521：节点域名解析结果落在 FakeIP 占位段时不能写成直连 IP（.5 真机
// obnode-direct-ip 为空；.6 旧实现把 198.18.x 写了进去）。
func TestUsableDirectAddrFiltersFakeIP(t *testing.T) {
	for _, s := range []string{"198.18.11.249", "198.19.255.1", "2001:2::1", "2001:2:0:8000::1", "fc00::1", "127.0.0.1", "::1", "fe80::1", "224.0.0.1"} {
		if usableDirectAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s 不应作为节点直连地址", s)
		}
	}
	for _, s := range []string{"203.0.113.7", "223.5.5.5", "10.0.0.8", "2001:db8::1"} {
		if !usableDirectAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s 应作为节点直连地址", s)
		}
	}
}

// 一个域名都解析不出来时不报错、不给空网段(部署不能因为节点域名查不动而失败)。
func TestLookupDirectHostsBadHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立刻超时:模拟上游全查不动
	cidrs, err := lookupDirectHosts(ctx, []string{"node.example.com", ""}, []any{"223.5.5.5"})
	if err != nil || len(cidrs) != 0 {
		t.Fatalf("cidrs=%v err=%v", cidrs, err)
	}
	if got := resolverServers(nil); len(got) != 0 {
		t.Fatalf("没有上游时不该造出地址: %v", got)
	}
}

// 装配时把节点域名解析成 IP 并进直连规则(上游 di 的 resolveDirectHosts):
// 结果写进 nodeDirectResolution(给规则路由内联用),域名列表 + 直连上游组成它的 key;
// 同一个 key 复用上次的解析结果,不重复查。
type directHostCatalog struct{}

func (directHostCatalog) Catalog(context.Context) ([]subs.Record, []subs.CatalogNode, error) {
	return []subs.Record{}, []subs.CatalogNode{{Node: sub.Node{Tag: "n1", Type: "ss", Server: "node.example.com", ServerPort: 8388}}}, nil
}

func TestMihomoBuildResolvesDirectHosts(t *testing.T) {
	fs := newMemFS()
	d := minimalDeps(t, fs, fakeLists{})
	d.Catalog = directHostCatalog{}
	d.Profiles = fakeProfiles{p: map[string]any{
		"ipv6": false, "directForNodes": true,
		"tun":     map[string]any{"stack": "mixed", "autoRedirect": false},
		"dns":     map[string]any{"mode": "hijack", "split": false, "direct": "223.5.5.5"},
		"servers": []any{}, "clientRoutes": []any{},
	}}
	calls := 0
	d.LookupHost = func(_ context.Context, hosts []string, servers []any) ([]string, error) {
		calls++
		if !reflect.DeepEqual(hosts, []string{"node.example.com"}) || !reflect.DeepEqual(servers, []any{"223.5.5.5"}) {
			t.Fatalf("hosts=%v servers=%v", hosts, servers)
		}
		return []string{"203.0.113.7/32"}, nil
	}
	res, err := New(d).MihomoBuild(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m, _ := res.NodeDirectResolution.(map[string]any)
	if m == nil || !reflect.DeepEqual(m["cidrs"], []string{"203.0.113.7/32"}) || calls != 1 {
		t.Fatalf("nodeDirectResolution=%v calls=%d", res.NodeDirectResolution, calls)
	}
	if key, _ := m["key"].(string); key == "" || !strings.Contains(key, "node.example.com") {
		t.Fatalf("key=%q", key)
	}
}

// 选择来源:实时选择优先;内核没在跑时退回保存的快照,并把 mihomo 时代的内置名翻成内置组名。
// mihomo 侧只是把「翻译」补到快照回退这一步:实时那条路径的返回与以前完全相同,
// 快照里本来就是内置组名(直连/拒绝)的条目也原样不变。
func TestKernelgenSelectionsFallbackTranslation(t *testing.T) {
	groups := []any{}
	d := minimalDeps(t, newMemFS(), fakeLists{})
	d.Compiler = mihomo.NewCompiler(func(_ context.Context, method string, _ ...any) (json.RawMessage, error) {
		if method == "builtinTags" {
			return json.RawMessage(`{"direct":"直连","block":"拒绝","directEnabled":true,"blockEnabled":true}`), nil
		}
		return nil, fmt.Errorf("unexpected %s", method)
	})
	d.Selections = func(context.Context) map[string]any {
		return map[string]any{"Microsoft": "DIRECT", "国内": "直连", "AI": "所有-手动"}
	}
	g := New(d)
	// 实时选择拿不到(nil):退回快照并翻译
	got := g.selections(context.Background(), groups)
	if got["Microsoft"] != "直连" || got["国内"] != "直连" || got["AI"] != "所有-手动" {
		t.Fatalf("快照翻译: %v", got)
	}
	// 实时选择有值:和以前一样按 SelectionsToTags 返回
	d.LiveSelections = func(context.Context) (map[string]string, error) {
		return map[string]string{"Microsoft": "DIRECT", "AI": "n1"}, nil
	}
	got = New(d).selections(context.Background(), groups)
	if got["Microsoft"] != "直连" || got["AI"] != "n1" {
		t.Fatalf("实时选择: %v", got)
	}
}
