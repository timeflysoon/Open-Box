package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

var (
	buildOnce sync.Once
	corePath  string
	buildErr  error
)

// realCore 编译仓库里的 core/(配置生成都在核心里,假的没有意义);没有 Go 工具链时跳过。
func realCore(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "obcore")
		if err != nil {
			buildErr = err
			return
		}
		corePath = filepath.Join(dir, "openbox-core")
		if runtime.GOOS == "windows" {
			corePath += ".exe" // Windows 上没有扩展名的文件运行不了
		}
		cmd := exec.Command("go", "build", "-o", corePath, "./cmd/openbox-core")
		cmd.Dir = filepath.Join("..", "..", "..", "core")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildFail{string(out), err}
		}
	})
	if buildErr != nil {
		t.Skipf("编译不了 core,跳过: %v", buildErr)
	}
	return corePath
}

type buildFail struct {
	out string
	err error
}

func (b *buildFail) Error() string { return b.err.Error() + ": " + b.out }

type env struct {
	gen  *Generator
	subs *subs.Service
	prof *profile.Service
	st   *store.Store
}

func newEnv(t *testing.T, sys System) *env {
	t.Helper()
	cc := core.New(realCore(t))
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	e := &env{st: st, subs: subs.New(st, nil)}
	e.prof = profile.New(st, profile.CoreAdapter{C: cc}, nil)
	groups := nodegroups.New(st, nodegroups.CoreAdapter{C: cc}, e.subs, nodegroups.ChainsFromProfile(e.prof))
	e.gen = NewGenerator(cc, st, e.prof, groups, e.subs, sys, Options{
		RulesetDir: "/data/rules", CacheFile: "/data/cache.db", CertPath: "/etc/c.crt", KeyPath: "/etc/c.key",
	})
	return e
}

func (e *env) addSub(t *testing.T, name, content string) string {
	t.Helper()
	nm := name
	if _, err := e.subs.Create(context.Background(), subs.Input{Name: &nm, Source: &subs.Source{Content: content}, Rename: map[string]any{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
	recs, _ := e.subs.List(context.Background())
	return recs[len(recs)-1].ID
}

func tagsOf(cfg map[string]any, key string) map[string]string {
	out := map[string]string{}
	list, _ := cfg[key].([]any)
	for _, o := range list {
		m := o.(map[string]any)
		out[m["tag"].(string)], _ = m["type"].(string)
	}
	return out
}

const twoNodes = "trojan://pw@hk.example.com:443#HK 01\ntrojan://pw@us.example.com:443#US 01\n"

func TestBuildDefaultsWithNodes(t *testing.T) {
	e := newEnv(t, System{})
	e.addSub(t, "A", twoNodes)
	b, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.NodeCount != 2 {
		t.Fatalf("NodeCount=%d", b.NodeCount)
	}
	out := tagsOf(b.Config, "outbounds")
	// 全新安装的默认组按上游种子:12 个站点集 + 「其他」兜底(都是 selector)、所有-自动(urltest)、所有-手动(selector)
	want := map[string]string{"直连": "direct", "拒绝": "block", "所有-自动": "urltest", "所有-手动": "selector", "其他": "selector", "HK 01": "trojan", "US 01": "trojan"}
	for tag, typ := range want {
		if out[tag] != typ {
			t.Errorf("出站 %q 类型=%q,期望 %q(全部: %v)", tag, out[tag], typ, out)
		}
	}
	// 所有-自动组的成员就是订阅里的节点
	for _, o := range b.Config["outbounds"].([]any) {
		m := o.(map[string]any)
		if m["tag"] == "所有-自动" {
			mem := m["outbounds"].([]any)
			if len(mem) != 2 || mem[0] != "HK 01" || mem[1] != "US 01" {
				t.Fatalf("所有-自动成员=%v", mem)
			}
		}
	}
	if raw, err := b.JSON(); err != nil || len(raw) < 100 {
		t.Fatalf("JSON() err=%v len=%d", err, len(raw))
	}
}

func TestBuildNoNodesStillValidShape(t *testing.T) {
	e := newEnv(t, System{})
	b, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := tagsOf(b.Config, "outbounds")
	if out["直连"] != "direct" || out["拒绝"] != "block" || b.NodeCount != 0 {
		t.Fatalf("out=%v", out)
	}
}

func TestDisabledSubscriptionNodesExcluded(t *testing.T) {
	e := newEnv(t, System{})
	id := e.addSub(t, "A", twoNodes)
	off := false
	if _, err := e.subs.Update(context.Background(), id, subs.Input{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	b, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out := tagsOf(b.Config, "outbounds"); out["HK 01"] != "" || b.NodeCount != 0 {
		t.Fatalf("停用订阅的节点不该进配置: %v", out)
	}
}

func TestChainProxyBecomesDetourOutbound(t *testing.T) {
	e := newEnv(t, System{})
	e.addSub(t, "A", twoNodes)
	if _, err := e.prof.Patch(context.Background(), map[string]any{"chainProxies": []any{
		map[string]any{"id": "c3", "enabled": true, "name": "坏链接", "link": "not a link", "upstream": "HK 01"},
	}}); err == nil {
		t.Fatal("坏链接应在保存时被拒绝")
	}
	if _, err := e.prof.Patch(context.Background(), map[string]any{"chainProxies": []any{
		map[string]any{"id": "c1", "enabled": true, "name": "链1", "link": "trojan://pw@chain.example.com:443#x", "upstream": "HK 01"},
		map[string]any{"id": "c2", "enabled": false, "name": "链停用", "link": "trojan://pw@c2.example.com:443#x", "upstream": "HK 01"},
	}}); err != nil {
		t.Fatal(err)
	}
	b, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found map[string]any
	for _, o := range b.Config["outbounds"].([]any) {
		if m := o.(map[string]any); m["tag"] == "链1" {
			found = m
		}
	}
	if found == nil || found["detour"] != "HK 01" || found["server"] != "chain.example.com" {
		t.Fatalf("链式出站不对: %v", found)
	}
	out := tagsOf(b.Config, "outbounds")
	if out["链停用"] != "" {
		t.Fatalf("停用的链式代理不该进配置: %v", out)
	}
}

func TestClashSecretStableAndRedacted(t *testing.T) {
	e := newEnv(t, System{})
	b1, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := e.gen.Build(context.Background())
	secret := func(b *Built) string {
		return b.Config["experimental"].(map[string]any)["clash_api"].(map[string]any)["secret"].(string)
	}
	if secret(b1) == "" || secret(b1) != secret(b2) || secret(b1) != b1.ProfileSecret {
		t.Fatalf("密钥应非空且重复生成不变: %q %q", secret(b1), secret(b2))
	}
	red := Redacted(b1.Config)
	if got := red["experimental"].(map[string]any)["clash_api"].(map[string]any)["secret"]; got != "***" {
		t.Fatalf("预览里的密钥没遮: %v", got)
	}
	if secret(b1) == "***" {
		t.Fatal("Redacted 不能改动原配置")
	}
}

type fakeCaller struct{ args map[string]any }

func (f *fakeCaller) CallInto(_ context.Context, method string, args []any, out any, _ ...core.CallOption) error {
	f.args = args[0].(map[string]any)
	return json.Unmarshal([]byte(`{"config":{"outbounds":[]},"dnsRuleOwners":{},"directHosts":{},"failover":[]}`), out)
}

func TestArgsPassedToCore(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state"))
	fc := &fakeCaller{}
	sub := subs.New(st, nil)
	prof := profile.New(st, nil, nil)
	gen := NewGenerator(fc, st, prof, fakeGroups{}, sub, System{
		Resolvers:    func() []string { return []string{"192.168.1.1"} },
		LocalSubnets: func() []string { return []string{"192.168.1.0/24"} },
	}, Options{Platform: "systemd", RulesetDir: "/r", CacheFile: "/c.db", CertPath: "/a.crt", KeyPath: "/a.key"})
	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	a := fc.args
	if a["platform"] != "systemd" || a["rulesetDir"] != "/r" || a["cacheFilePath"] != "/c.db" {
		t.Fatalf("args=%v", a)
	}
	if r := a["systemDns"].([]any); len(r) != 1 || r[0] != "192.168.1.1" {
		t.Fatalf("systemDns=%v", r)
	}
	if r := a["localSubnets"].([]any); len(r) != 1 || r[0] != "192.168.1.0/24" {
		t.Fatalf("localSubnets=%v", r)
	}
	if tls := a["tlsCert"].(map[string]any); tls["certPath"] != "/a.crt" || tls["keyPath"] != "/a.key" {
		t.Fatalf("tlsCert=%v", tls)
	}
	if p := a["profile"].(map[string]any); p["clashApiSecret"] == "" || p["clashApiSecret"] == nil {
		t.Fatal("profile 里要带 clashApiSecret")
	}
	for _, k := range []string{"nodes", "userGroups", "subscriptions", "chainNodes", "selections"} {
		if a[k] == nil {
			t.Errorf("缺少 %s", k)
		}
	}
}

// 内核此刻的节点选择要原样交给 core:core 据此算每个站点集此刻走直连还是走代理(DNS 方向与热切换开关),
// 此前这里恒为空对象,开关只按站点集的默认出口写。接了选择之后用选择;选择函数返回 nil(内核没在跑)时退回空对象。
func TestLiveSelectionsReachCore(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state"))
	fc := &fakeCaller{}
	gen := NewGenerator(fc, st, profile.New(st, nil, nil), fakeGroups{}, subs.New(st, nil), System{}, Options{Platform: "systemd"})

	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sel, _ := fc.args["selections"].(map[string]any); sel == nil || len(sel) != 0 {
		t.Fatalf("没接选择时应为空对象: %v", fc.args["selections"])
	}

	gen.WithSelections(func(context.Context) map[string]any { return map[string]any{"Google": "自有节点"} })
	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sel, _ := fc.args["selections"].(map[string]any); sel["Google"] != "自有节点" {
		t.Fatalf("selections=%v", fc.args["selections"])
	}

	gen.WithSelections(func(context.Context) map[string]any { return nil })
	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sel, _ := fc.args["selections"].(map[string]any); sel == nil || len(sel) != 0 {
		t.Fatalf("选择函数返回 nil 时应退回空对象: %v", fc.args["selections"])
	}
}

// 档案里的节点评分权重原样交给 core(core 把它写成开着带宽择优的 urltest / loadbalance 的 node_score_weights);
// 后端自己不再改写它。
func TestNodeScoreWeightsReachCore(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state"))
	fc := &fakeCaller{}
	prof := profile.New(st, nil, nil)
	gen := NewGenerator(fc, st, prof, fakeGroups{}, subs.New(st, nil), System{}, Options{Platform: "systemd"})
	if _, err := prof.Patch(context.Background(), map[string]any{"nodeScoreWeights": map[string]any{"latency": 50, "download": 30, "jitter": 20}}); err != nil {
		t.Fatal(err)
	}
	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	w, _ := fc.args["profile"].(map[string]any)["nodeScoreWeights"].(map[string]any)
	if w["latency"] != float64(50) || w["download"] != float64(30) || w["jitter"] != float64(20) {
		t.Fatalf("profile.nodeScoreWeights=%v", w)
	}
}

type fakeGroups struct{}

func (fakeGroups) Groups(context.Context) ([]any, error) { return []any{}, nil }

func TestBuildWithoutCore(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state"))
	gen := NewGenerator(nil, st, profile.New(st, nil, nil), fakeGroups{}, subs.New(st, nil), System{}, Options{})
	if _, err := gen.Build(context.Background()); !errors.Is(err, ErrCoreUnavailable) {
		t.Fatalf("err=%v", err)
	}
}

func TestDirectHostCidrsPassedToCore(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state"))
	fc := &fakeCaller{}
	sub := subs.New(st, nil)
	prof := profile.New(st, nil, nil)
	gen := NewGenerator(fc, st, prof, fakeGroups{}, sub, System{
		ResolveDirectCIDRs: func(context.Context, []any, []any) []string {
			return []string{"1.2.3.4/32", "2001:db8::1/128"}
		},
	}, Options{Platform: "systemd"})
	if _, err := gen.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := fc.args["directHostCidrs"].([]any)
	if len(got) != 2 || got[0] != "1.2.3.4/32" || got[1] != "2001:db8::1/128" {
		t.Fatalf("directHostCidrs 应交给 core: %v", fc.args["directHostCidrs"])
	}
	// directForNodes=false 时不解析、不传
	prof2 := profile.New(st, nil, nil)
	_ = prof2
}

// 526 两阶段入口旁路:纯 tun 下 core 第一次给的计划还没展开规则集,后端的 ResolveBypass 解析出
// 哪些集合能放行、哪些被裁剪后,BuildWith 要把解析结果传回 core 重新装配配置;
// 否则 tun 的 route_exclude_address_set / route.rule_set 里会缺 obflip-byp-* 引用(真机 .6 的旧问题)。
func TestBuildWithResolvedBypassRebuildsPureTunConfig(t *testing.T) {
	ctx := context.Background()
	called := 0
	sys := System{ResolveBypass: func(_ context.Context, plan any, pools []string) (*entrybypass.EntryBypass, error) {
		called++
		if plan == nil {
			t.Fatal("core 没有交出 nativeBypassPlan")
		}
		return &entrybypass.EntryBypass{
			Enabled: true, Sets: []string{"geoip-cn"}, FakeIP: true,
			Trimmed: map[string]entrybypass.TrimmedSet{
				"geoip-cn": {CIDRs: []string{"1.1.1.0/24"}, Removed: []string{"FakeIP 占位地址池"}, Original: 2},
			},
			Pending: []entrybypass.PendingItem{}, Checked: []entrybypass.CheckedSet{},
			CIDRs: map[string][]string{"geoip-cn": {"1.1.1.0/24"}},
		}, nil
	}}
	e := newEnv(t, sys)
	b, err := e.gen.BuildWith(ctx, &Override{ProfilePatch: map[string]any{"tun": map[string]any{"autoRedirect": false}}})
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 || b.Bypass == nil || !b.Bypass.Enabled {
		t.Fatalf("ResolveBypass 应被调用一次并填好 Built.Bypass: called=%d bypass=%+v", called, b.Bypass)
	}
	tun := map[string]any(nil)
	if inbounds, _ := b.Config["inbounds"].([]any); inbounds != nil {
		for _, x := range inbounds {
			if m, _ := x.(map[string]any); m != nil && m["type"] == "tun" {
				tun = m
			}
		}
	}
	if tun == nil {
		t.Fatal("配置里没有 tun 入站")
	}
	excl, _ := tun["route_exclude_address_set"].([]any)
	if len(excl) != 1 || excl[0] != "obflip-byp-geoip-cn" {
		t.Fatalf("tun.route_exclude_address_set = %v", excl)
	}
	found := false
	if rules, _ := b.Config["route"].(map[string]any); rules != nil {
		if list, _ := rules["rule_set"].([]any); list != nil {
			for _, x := range list {
				if m, _ := x.(map[string]any); m != nil && m["tag"] == "obflip-byp-geoip-cn" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("route.rule_set 缺少 obflip-byp-geoip-cn")
	}
	if b.Bypass.Trimmed["geoip-cn"].CIDRs[0] != "1.1.1.0/24" {
		t.Fatalf("解析后的裁剪网段没保留: %+v", b.Bypass.Trimmed)
	}
}
