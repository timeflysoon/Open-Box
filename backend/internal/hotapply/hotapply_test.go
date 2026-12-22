package hotapply

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

type fakeTracker struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeTracker) RecordNodes(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.err
}

func (f *fakeTracker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type call struct {
	method, path string
	body         []byte
	secret       string
}

func fakeDoer(status int, resp string, calls *[]call) Doer {
	return func(_ context.Context, method, path string, body []byte, secret string) (int, []byte, error) {
		*calls = append(*calls, call{method: method, path: path, body: body, secret: secret})
		return status, []byte(resp), nil
	}
}

func configJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const deployedCfg = `{"log":{"level":"warn"},
 "outbounds":[
  {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"old"},
  {"type":"selector","tag":"手动","outbounds":["HK"]}
 ],
 "route":{"final":"手动"}}`

// 节点换了密码:节点和拿着它的组一起交给内核,成功后配置写成新的,只记 nodes 这组已应用。
func TestSingBoxSwapAppliesNewOutbounds(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)

	fresh := configJSON(t, `{"log":{"level":"warn"},
	 "outbounds":[
	  {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"new"},
	  {"type":"selector","tag":"手动","outbounds":["HK"]}
	 ],
	 "route":{"final":"手动"}}`)

	var calls []call
	var written []byte
	checked := 0
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build:      func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:      func(context.Context, []byte) error { checked++; return nil },
		WriteConfig: func(data []byte) error {
			written = data
			return os.WriteFile(cfgPath, data, 0o600)
		},
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:         fakeDoer(200, `{"created":[],"replaced":[],"removed":[]}`, &calls),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed != 2 {
		t.Fatalf("应换掉节点和组: %+v", res)
	}
	if checked != 1 {
		t.Fatalf("换之前要 check 一次,实际 %d", checked)
	}
	if len(calls) != 1 || calls[0].method != "PUT" || calls[0].path != "/openbox/outbounds" || calls[0].secret != "sec" {
		t.Fatalf("请求: %+v", calls)
	}
	var body struct {
		Outbounds []map[string]any `json:"outbounds"`
		Remove    []string         `json:"remove"`
	}
	if err := json.Unmarshal(calls[0].body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Outbounds) != 2 || body.Outbounds[0]["password"] != "new" || body.Remove == nil || len(body.Remove) != 0 {
		t.Fatalf("请求体: %s", calls[0].body)
	}
	var next map[string]any
	if err := json.Unmarshal(written, &next); err != nil {
		t.Fatal(err)
	}
	outs, _ := next["outbounds"].([]any)
	if len(outs) != 2 {
		t.Fatalf("写回去的配置: %s", written)
	}
	if route, _ := next["route"].(map[string]any); route["final"] != "手动" {
		t.Fatalf("出站以外的段落要原样: %s", written)
	}
	if track.count() != 1 {
		t.Fatalf("应记一次 nodes,实际 %d", track.count())
	}

	// 再跑一次:运行中的已经是新的,什么都不发
	res = swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed != 0 || len(calls) != 1 || track.count() != 1 {
		t.Fatalf("第二次应什么都不做: %+v calls=%d", res, len(calls))
	}
}

// 老内核没有接口 / 内核核对不过 / 校验不过:配置文件一个字节都不动,也不记 nodes。
func TestSingBoxSwapLeavesConfigAloneOnFailure(t *testing.T) {
	fresh := configJSON(t, `{"outbounds":[{"type":"shadowsocks","tag":"HK","password":"new"}]}`)
	cases := []struct {
		name   string
		status int
		body   string
		check  error
		reason string
	}{
		{"老内核", 404, "", nil, "kernel-old"},
		{"内核拒绝", 409, `{"message":"group[x] holds y"}`, nil, "kernel-error"},
		{"建到一半失败", 500, `{"message":"boom"}`, nil, "kernel-error"},
		{"校验不过", 200, `{}`, errors.New("FATAL: bad"), "validate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "config.json")
			writeFile(t, cfgPath, deployedCfg)
			var calls []call
			wrote := false
			swap := &SingBoxSwap{
				ConfigFile:  cfgPath,
				Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
				Check:       func(context.Context, []byte) error { return c.check },
				WriteConfig: func([]byte) error { wrote = true; return nil },
				Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
				Do:          fakeDoer(c.status, c.body, &calls),
			}
			track := &fakeTracker{}
			res := swap.Apply(context.Background(), track, nil)
			if res.OK || res.Reason != c.reason {
				t.Fatalf("%s: %+v", c.name, res)
			}
			if wrote {
				t.Fatal("失败了不能写配置")
			}
			if track.count() != 0 {
				t.Fatal("失败了不能记 nodes 已应用")
			}
			if c.check != nil && len(calls) != 0 {
				t.Fatal("校验不过不该找内核")
			}
			now, _ := os.ReadFile(cfgPath)
			if string(now) != deployedCfg {
				t.Fatal("配置文件必须保持原样")
			}
		})
	}
}

// 没有配置(内核从没部署过):跳过,不报错。
func TestSingBoxSwapSkipsWhenNoConfig(t *testing.T) {
	swap := &SingBoxSwap{
		ConfigFile: filepath.Join(t.TempDir(), "config.json"),
		Build:      func(context.Context) (*singbox.Built, error) { return nil, nil },
	}
	res := swap.Apply(context.Background(), nil, nil)
	if !res.OK || res.Skipped != "not-deployed" {
		t.Fatalf("%+v", res)
	}
}

// 只有订阅地址变了(出站没变、直连规则集要重写):照样记 nodes,不然右上角会一直提示重启。
func TestSingBoxSwapRecordsNodesForDirectSetsOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, deployedCfg)
	wrote := ""
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, DirectHosts: map[string]any{}}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		WriteNodeDirect: func(context.Context, map[string]any, any) ([]string, error) {
			wrote = "obnode-direct"
			return []string{"obnode-direct"}, nil
		},
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "", nil },
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed != 0 || len(res.NodeDirect) != 1 || wrote == "" {
		t.Fatalf("%+v", res)
	}
	if track.count() != 1 {
		t.Fatal("规则集已按新名单写好,节点这组要记成已应用")
	}
}

// 回归:DoHTTP 的查询参数必须进 RawQuery,不能塞进 Path 被编码成 %3F。
// mihomo 的 PUT /configs?force=true 曾因此实际请求 /configs%3Fforce=true,稳定 404,刷新订阅后一直提示重启。
func TestDoHTTPPreservesQuery(t *testing.T) {
	var gotPath, gotQuery, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		gotBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	status, _, err := DoHTTP(addr, "sec")(context.Background(), http.MethodPut, "/configs?force=true", []byte(`{"path":"/tmp/hot.yaml"}`), "")
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if gotPath != "/configs" || gotQuery != "force=true" || gotAuth != "Bearer sec" || gotBody != `{"path":"/tmp/hot.yaml"}` {
		t.Fatalf("path=%q query=%q auth=%q body=%q", gotPath, gotQuery, gotAuth, gotBody)
	}
}

// mihomo:只有节点变了 → 写临时配置、PUT /configs、把正式配置也换成新的。
func TestMihomoSwapReloadsWhenOnlyNodesChanged(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "old"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	writeFile(t, cfgPath, yamlOf(t, deployedMap))

	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	built := &mihomo.BuildResult{Config: mustOrdered(t, freshMap)}

	var calls []call
	hotWrote, cfgWrote := "", ""
	swap := &MihomoSwap{
		ConfigFile:  cfgPath,
		HotFile:     filepath.Join(dir, "mihomo.hot.yaml"),
		Build:       func(context.Context) (*mihomo.BuildResult, error) { return built, nil },
		Parse:       mihomo.ParseYAML,
		Marshal:     mihomo.MarshalYAML,
		WriteConfig: func(data []byte) error { cfgWrote = string(data); return nil },
		WriteHot:    func(data []byte) error { hotWrote = string(data); return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "s", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed == 0 {
		t.Fatalf("%+v", res)
	}
	if hotWrote == "" || cfgWrote == "" {
		t.Fatal("临时配置和正式配置都要写")
	}
	if len(calls) != 1 || calls[0].method != "PUT" || calls[0].path != "/configs?force=true" {
		t.Fatalf("请求: %+v", calls)
	}
	if !strings.Contains(string(calls[0].body), "mihomo.hot.yaml") {
		t.Fatalf("请求体要指向临时配置: %s", calls[0].body)
	}
	if track.count() != 1 {
		t.Fatal("应记 nodes")
	}
	if _, err := os.Stat(swap.HotFile); !os.IsNotExist(err) {
		t.Fatal("临时配置用完要删掉")
	}
}

// mihomo:非节点段落(如 rules/dns)变了 → 511 口径也是整份 PUT /configs 在线 reload,
// changed 是变化的顶层段落数,不再返回 restart-required。
func TestMihomoSwapReloadsWhenOtherSectionsChanged(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	writeFile(t, cfgPath, "proxies:\n  - name: HK\n    type: ss\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n")

	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss"}},
		"proxy-groups": []any{},
		"rules":        []any{"MATCH,手动"},
	}
	var calls []call
	wrote := ""
	swap := &MihomoSwap{
		ConfigFile: cfgPath,
		HotFile:    filepath.Join(dir, "mihomo.hot.yaml"),
		Build: func(context.Context) (*mihomo.BuildResult, error) {
			return &mihomo.BuildResult{Config: mustOrdered(t, freshMap)}, nil
		},
		Parse:       mihomo.ParseYAML,
		Marshal:     func(any) ([]byte, error) { return []byte("x"), nil },
		WriteConfig: func(data []byte) error { wrote = string(data); return nil },
		WriteHot:    func(data []byte) error { wrote = string(data); return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Reason != "" || res.Changed != 1 {
		t.Fatalf("应整份热重载且 changed=1: %+v", res)
	}
	if len(calls) != 1 || calls[0].method != "PUT" || calls[0].path != "/configs?force=true" || wrote == "" {
		t.Fatalf("应调用 PUT /configs 并写配置: calls=%+v wrote=%q", calls, wrote)
	}
	if track.count() != 1 {
		t.Fatal("整份热重载成功后应记 nodes")
	}
}

// Service:内核没在跑 / 正在部署都跳过;读不到当前内核算失败。
func TestServiceSkips(t *testing.T) {
	sb := &SingBoxSwap{ConfigFile: filepath.Join(t.TempDir(), "config.json")}
	s := &Service{Kernel: func() (string, error) { return "sing-box", nil }, Running: func(context.Context) (bool, error) { return false, nil }, SignBox: sb}
	if res := s.Apply(context.Background()); !res.OK || res.Skipped != "not-running" {
		t.Fatalf("没在跑: %+v", res)
	}
	s.Running = func(context.Context) (bool, error) { return true, nil }
	s.Deploying = func() bool { return true }
	if res := s.Apply(context.Background()); !res.OK || res.Skipped != "deploying" {
		t.Fatalf("正在部署: %+v", res)
	}
	s.Deploying = nil
	s.Kernel = func() (string, error) { return "", errors.New("坏文件") }
	if res := s.Apply(context.Background()); res.OK || res.Reason != "error" {
		t.Fatalf("读不到内核: %+v", res)
	}
}

// 连着几次改动攒成一轮。
func TestServiceDebounces(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	var mu sync.Mutex
	builds := 0
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			mu.Lock()
			builds++
			mu.Unlock()
			return &singbox.Built{Config: configJSON(t, deployedCfg)}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:1", "", nil },
	}
	s := &Service{Kernel: func() (string, error) { return "sing-box", nil }, Running: func(context.Context) (bool, error) { return true, nil }, SignBox: swap, Debounce: 30 * time.Millisecond}
	s.Request()
	s.Request()
	s.Request()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := builds
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if builds != 1 {
		t.Fatalf("三次改动应攒成一轮,实际 %d", builds)
	}
}

// 待重启:在线更新排着 / 正在跑时把 nodes 按住,别的照报。
func TestPendingWatchSuppressesNodesWhenBusy(t *testing.T) {
	base := fakePending{res: singbox.PendingRestart{Pending: true, Reasons: []string{"nodes", "dns"}, Details: []string{"nodes_and_groups", "dns_mode"}}}
	busy := true
	w := PendingWatch{Base: base, Busy: func() bool { return busy }}
	p, err := w.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !p.Pending || strings.Join(p.Reasons, ",") != "dns" || strings.Join(p.Details, ",") != "dns_mode" {
		t.Fatalf("忙时应只剩 dns: %+v", p)
	}
	busy = false
	if p, _ = w.Pending(context.Background()); strings.Join(p.Reasons, ",") != "nodes,dns" {
		t.Fatalf("闲下来要照实报: %+v", p)
	}
	only := fakePending{res: singbox.PendingRestart{Pending: true, Reasons: []string{"nodes"}, Details: []string{"chain_proxies"}}}
	busy = true
	if p, _ = (PendingWatch{Base: only, Busy: func() bool { return true }}).Pending(context.Background()); p.Pending || len(p.Reasons) != 0 || len(p.Details) != 0 {
		t.Fatalf("只有 nodes 时忙就等于没提示: %+v", p)
	}
}

type fakePending struct{ res singbox.PendingRestart }

func (f fakePending) Pending(context.Context) (singbox.PendingRestart, error) { return f.res, nil }

// yamlOf 用项目自己的写出器生成 YAML:解析器只认这种形状(与真机上的 mihomo.yaml 一致)。
func yamlOf(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := mihomo.MarshalYAML(mustOrdered(t, m))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustOrdered(t *testing.T, m map[string]any) *mihomo.OrderedMap {
	t.Helper()
	om := mihomo.NewOrdered()
	for _, k := range []string{"proxies", "proxy-groups", "rules"} {
		if v, ok := m[k]; ok {
			om.Set(k, v)
		}
	}
	return om
}

// 511 实测(.5):mihomo 内核下启用的链式代理被核心丢掉(上游无效 / 成环)时,不写盘不热更新,
// 回 generate 失败「有链式代理的上游无效或存在循环，无法切换到 mihomo」,changed=0。
func TestMihomoSwapRefusesInvalidChainProxy(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	writeFile(t, cfgPath, yamlOf(t, deployedMap))
	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	var calls []call
	wrote := false
	swap := &MihomoSwap{
		ConfigFile: cfgPath,
		HotFile:    filepath.Join(dir, "mihomo.hot.yaml"),
		Build: func(context.Context) (*mihomo.BuildResult, error) {
			return &mihomo.BuildResult{Config: mustOrdered(t, freshMap)}, nil
		},
		Profile: func(context.Context) (map[string]any, error) {
			return map[string]any{"chainProxies": []any{map[string]any{
				"id": "c1", "enabled": true, "name": "坏链", "link": "trojan://pw@example.com:443", "upstream": "不存在",
			}}}, nil
		},
		Parse:       mihomo.ParseYAML,
		Marshal:     func(any) ([]byte, error) { wrote = true; return []byte("x"), nil },
		WriteConfig: func(data []byte) error { wrote = true; return nil },
		WriteHot:    func(data []byte) error { wrote = true; return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if res.OK || res.Reason != "generate" || res.Message != MihomoChainInvalidMessage || !res.ChainInvalid || res.Changed != 0 {
		t.Fatalf("应回 generate 链式代理失败: %+v", res)
	}
	if len(calls) != 0 || wrote {
		t.Fatalf("不该写盘或调内核: calls=%d wrote=%v", len(calls), wrote)
	}
	if track.count() != 0 {
		t.Fatal("失败不该记已应用")
	}
}

func TestInvalidMihomoChains(t *testing.T) {
	cfg := mustOrdered(t, map[string]any{"proxies": []any{
		map[string]any{"name": "HK", "type": "ss"},
		map[string]any{"name": "好链", "type": "trojan"},
	}})
	chain := func(name string, enabled bool, link, up string) map[string]any {
		return map[string]any{"id": name, "name": name, "enabled": enabled, "link": link, "upstream": up}
	}
	link := "trojan://pw@example.com:443"
	cases := []struct {
		name string
		list []any
		want bool
	}{
		{"无链", nil, false},
		{"好链在 proxies 里", []any{chain("好链", true, link, "HK")}, false},
		{"坏链被丢掉", []any{chain("坏链", true, link, "不存在")}, true},
		{"停用的不拦", []any{chain("停用", false, link, "不存在")}, false},
		{"解析不了的跳过", []any{chain("坏链接", true, "not a link", "HK")}, false},
		{"一条好一条坏", []any{chain("好链", true, link, "HK"), chain("坏链", true, link, "不存在")}, true},
	}
	for _, c := range cases {
		prof := map[string]any{"chainProxies": c.list}
		if got := invalidMihomoChains(prof, cfg); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// 511 实测(.5):忙时(在线更新排着 / 正在跑)只摘掉 nodes 原因与 nodes_and_groups 明细;
// chain_proxies 明细保留 —— dns.mode / tun 与链式代理一起改时 details 是 ["dns_mode","chain_proxies"] 这种。
func TestPendingWatchKeepsChainProxiesDetailWhenBusy(t *testing.T) {
	base := fakePending{res: singbox.PendingRestart{
		Pending: true,
		Reasons: []string{"nodes", "dns"},
		Details: []string{"dns_mode", "nodes_and_groups", "chain_proxies"},
	}}
	p, _ := (PendingWatch{Base: base, Busy: func() bool { return true }}).Pending(context.Background())
	if !p.Pending || strings.Join(p.Reasons, ",") != "dns" || strings.Join(p.Details, ",") != "dns_mode,chain_proxies" {
		t.Fatalf("忙时应保留 chain_proxies 明细: %+v", p)
	}
}

// 511 实测(.5):mihomo 坏链 generate 检查排在基础设施类 gate 之前(tun/bypassPorts/servers 与坏链
// 一起改时报 generate 坏链失败);坏链检查通过后才轮到基础设施 gate。
func TestMihomoSwapChainInvalidBeforeInfraGate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	writeFile(t, cfgPath, yamlOf(t, map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss"}},
		"proxy-groups": []any{},
		"rules":        []any{"MATCH,DIRECT"},
	}))
	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss"}},
		"proxy-groups": []any{},
		"rules":        []any{"MATCH,DIRECT"},
	}
	makeSwap := func(chains []any, infraReason string) *MihomoSwap {
		return &MihomoSwap{
			ConfigFile: cfgPath,
			HotFile:    filepath.Join(dir, "mihomo.hot.yaml"),
			Build: func(context.Context) (*mihomo.BuildResult, error) {
				return &mihomo.BuildResult{Config: mustOrdered(t, freshMap)}, nil
			},
			Profile: func(context.Context) (map[string]any, error) {
				return map[string]any{"chainProxies": chains}, nil
			},
			Infra: func(context.Context) (string, string) {
				if infraReason == "" {
					return "", ""
				}
				return infraReason, "TUN、监听或系统入口变化需要重新部署"
			},
			Parse:       mihomo.ParseYAML,
			Marshal:     func(any) ([]byte, error) { return []byte("x"), nil },
			WriteConfig: func([]byte) error { return nil },
			WriteHot:    func([]byte) error { return nil },
			Controller:  func() (string, string, error) { return "127.0.0.1:1", "", nil },
			Do:          func(context.Context, string, string, []byte, string) (int, []byte, error) { return 204, nil, nil },
		}
	}
	bad := []any{map[string]any{"id": "c1", "enabled": true, "name": "坏链", "link": "trojan://pw@example.com:443", "upstream": "不存在"}}
	if res := makeSwap(bad, "entry-infrastructure").Apply(context.Background(), nil, nil); res.OK || res.Reason != "generate" || res.Message != MihomoChainInvalidMessage || !res.ChainInvalid {
		t.Fatalf("坏链应压过 entry-infrastructure: %+v", res)
	}
	good := []any{map[string]any{"id": "c1", "enabled": true, "name": "HK", "link": "trojan://pw@example.com:443", "upstream": "HK"}}
	if res := makeSwap(good, "entry-infrastructure").Apply(context.Background(), nil, nil); res.OK || res.Reason != "entry-infrastructure" {
		t.Fatalf("链正常时应返回基础设施 gate: %+v", res)
	}
}

// mihomo 热重载成功(以及配置无变化)后要把当前输入指纹写回 mihomo.inputs;失败时不写。
func TestMihomoSwapWritesInputFingerprint(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "old"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	writeFile(t, cfgPath, yamlOf(t, deployedMap))
	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	const fp = "b5cc07d77315e568ce4d0ead93ba8ed90737a91c661d6680585e912605ec9a02"
	var calls []call
	var wroteInputs []string
	swap := &MihomoSwap{
		ConfigFile: cfgPath,
		HotFile:    filepath.Join(dir, "mihomo.hot.yaml"),
		Build: func(context.Context) (*mihomo.BuildResult, error) {
			return &mihomo.BuildResult{Config: mustOrdered(t, freshMap), Fingerprint: fp}, nil
		},
		Parse:       mihomo.ParseYAML,
		Marshal:     mihomo.MarshalYAML,
		WriteConfig: func([]byte) error { return nil },
		WriteHot:    func([]byte) error { return nil },
		WriteInputs: func(data []byte) error { wroteInputs = append(wroteInputs, string(data)); return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "s", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	if res := swap.Apply(context.Background(), &fakeTracker{}, nil); !res.OK {
		t.Fatalf("first apply: %+v", res)
	}
	if len(wroteInputs) != 1 || wroteInputs[0] != fp {
		t.Fatalf("热重载成功应写指纹: %v", wroteInputs)
	}
	// 配置没变(changed=0)也应把当前指纹写回,与 462/511 的热更新后写 inputs 一致。
	swap.Build = func(context.Context) (*mihomo.BuildResult, error) {
		return &mihomo.BuildResult{Config: mustOrdered(t, freshMap), Fingerprint: fp}, nil
	}
	different := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	// 先让盘上配置 = freshMap,再 build 同样的 freshMap => changed=0
	writeFile(t, cfgPath, yamlOf(t, different))
	if res := swap.Apply(context.Background(), &fakeTracker{}, nil); !res.OK || res.Changed != 0 {
		t.Fatalf("zero change apply: %+v", res)
	}
	if len(wroteInputs) != 2 {
		t.Fatalf("无变化也应写指纹: %v", wroteInputs)
	}
	// 热重载失败不写。
	swap.Do = fakeDoer(500, "boom", &calls)
	writeFile(t, cfgPath, yamlOf(t, deployedMap))
	if res := swap.Apply(context.Background(), &fakeTracker{}, nil); res.OK {
		t.Fatalf("应失败: %+v", res)
	}
	if len(wroteInputs) != 2 {
		t.Fatalf("失败不该写指纹: %v", wroteInputs)
	}
}
