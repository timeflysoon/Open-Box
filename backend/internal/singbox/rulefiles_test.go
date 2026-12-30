package singbox

import (
	"context"
	"encoding/json"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func cfgWith(sets ...map[string]any) map[string]any {
	list := make([]any, 0, len(sets))
	for _, s := range sets {
		list = append(list, s)
	}
	return map[string]any{"route": map[string]any{"rule_set": list}}
}

func local(tag, format, path string) map[string]any {
	return map[string]any{"type": "local", "tag": tag, "format": format, "path": path}
}

func TestLocalSetsKeepsOrderAndSkipsRemote(t *testing.T) {
	cfg := cfgWith(
		local("a", "binary", "/x/a.srs"),
		map[string]any{"type": "remote", "tag": "r", "url": "https://e.com/r.srs"},
		local("a", "binary", "/y/a.srs"), // 重复 tag 只留第一条
		local("b", "source", "/x/b.json"),
		map[string]any{"type": "local", "tag": "", "path": "/x/none"}, // 没 tag 的丢掉
	)
	got := LocalSets(cfg)
	if len(got) != 2 || got[0].Tag != "a" || got[0].Path != "/x/a.srs" || got[1].Tag != "b" {
		t.Fatalf("got %+v", got)
	}
	if len(LocalSets(map[string]any{})) != 0 {
		t.Fatal("没有 route 应返回空")
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]Kind{
		"obnode-direct":          KindNodeDirect,
		"obnode-direct-ip":       KindNodeDirect,
		"obflip-ff2082aa78ae":    KindFlipFlag,
		"obflip-fallback":        KindFlipFlag,
		"obflip-byp-geoip-cn":    KindFlipDynamic,
		"obflip-need-all":        KindFlipDynamic,
		"obflip-need-geoip-cn":   KindFlipDynamic,
		"geosite-cn":             KindRuleset,
		"geoip-cn":               KindRuleset,
		"user-ruleset-abcdef012": KindRuleset,
	}
	for tag, want := range cases {
		if got := Classify(LocalSet{Tag: tag}); got != want {
			t.Errorf("%s: got %s want %s", tag, got, want)
		}
	}
}

func TestNodeDirectSource(t *testing.T) {
	b, err := nodeDirectSource(nodeDirectDomainTag, []string{"hk.example.com", "us.example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"version":3,"rules":[{"domain":["hk.example.com","us.example.com"]}]}` {
		t.Fatalf("domain: %s", b)
	}
	b, _ = nodeDirectSource(nodeDirectIPTag, nil, []string{"203.0.113.0/24"})
	if string(b) != `{"version":3,"rules":[{"ip_cidr":["203.0.113.0/24"]}]}` {
		t.Fatalf("ip: %s", b)
	}
	// 空名单用占位
	b, _ = nodeDirectSource(nodeDirectDomainTag, nil, nil)
	if !strings.Contains(string(b), placeholderDomain) {
		t.Fatalf("空域名应有占位: %s", b)
	}
	b, _ = nodeDirectSource(nodeDirectIPTag, nil, nil)
	if !strings.Contains(string(b), placeholderCIDR4) {
		t.Fatalf("空地址应有占位: %s", b)
	}
	if _, err := nodeDirectSource("other", nil, nil); err == nil {
		t.Fatal("不认识的 tag 应报错")
	}
}

func TestDirectHostLists(t *testing.T) {
	d, c := directHostLists(nil)
	if len(d) != 0 || len(c) != 0 {
		t.Fatal("nil 应得到空名单")
	}
	d, c = directHostLists(map[string]any{
		"domains": []any{"a.com", "", 7, "b.com"},
		"cidrs":   []any{"10.0.0.0/8"},
	})
	if len(d) != 2 || d[0] != "a.com" || d[1] != "b.com" || len(c) != 1 {
		t.Fatalf("d=%v c=%v", d, c)
	}
}

// 不需要 sing-box:node-direct 能写,其余如实报缺。
func TestWriteLocalSetsNodeDirectAndMissing(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgWith(
		local("geosite-cn", "binary", filepath.Join(dir, "rules", "geosite-cn.srs")),
		local(nodeDirectDomainTag, "source", filepath.Join(dir, "rules", "obnode-direct.json")),
		local(nodeDirectIPTag, "source", filepath.Join(dir, "rules", "obnode-direct-ip.json")),
		local("obflip-abc123abc123", "source", filepath.Join(dir, "flip", "obflip-abc123abc123.json")),
	)
	direct := map[string]any{"domains": []any{"hk.example.com"}, "cidrs": []any{}}
	rep, err := Files{SingBox: "no-such-sing-box"}.WriteLocalSets(context.Background(), cfg, direct)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Written) != 2 {
		t.Fatalf("written=%v", rep.Written)
	}
	b, err := os.ReadFile(filepath.Join(dir, "rules", "obnode-direct.json"))
	if err != nil || !strings.Contains(string(b), "hk.example.com") {
		t.Fatalf("内容 %s err=%v", b, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("不是合法 JSON: %v", err)
	}
	ip, _ := os.ReadFile(filepath.Join(dir, "rules", "obnode-direct-ip.json"))
	if !strings.Contains(string(ip), placeholderCIDR4) {
		t.Fatalf("空 cidrs 应写占位: %s", ip)
	}
	if st, err := os.Stat(filepath.Join(dir, "rules", "obnode-direct.json")); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) { // Windows 没有 Unix 权限位
		t.Fatalf("权限应为 0600: %v %v", st, err)
	}
	if rep.OK() || len(rep.Missing) != 2 {
		t.Fatalf("missing=%+v", rep.Missing)
	}
	kinds := map[Kind]bool{}
	for _, m := range rep.Missing {
		kinds[m.Kind] = true
		if m.Reason == "" || m.Path == "" || m.Tag == "" {
			t.Fatalf("缺原因 / 路径: %+v", m)
		}
	}
	if !kinds[KindRuleset] || !kinds[KindFlipFlag] {
		t.Fatalf("kinds=%v", kinds)
	}
	// 重复执行:node-direct 按最新名单改写
	rep2, _ := Files{}.WriteLocalSets(context.Background(), cfg, map[string]any{"domains": []any{"new.example.com"}})
	_ = rep2
	b, _ = os.ReadFile(filepath.Join(dir, "rules", "obnode-direct.json"))
	if !strings.Contains(string(b), "new.example.com") || strings.Contains(string(b), "hk.example.com") {
		t.Fatalf("应改写成新名单: %s", b)
	}
}

func TestWriteLocalSetsFormatMismatch(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgWith(
		local(nodeDirectDomainTag, "binary", filepath.Join(dir, "a.json")),
		local("obflip-need-all", "source", filepath.Join(dir, "b.srs")),
	)
	rep, _ := Files{}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Written) != 0 || len(rep.Missing) != 2 {
		t.Fatalf("%+v", rep)
	}
}

func TestWriteLocalSetsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Files{}.WriteLocalSets(ctx, cfgWith(local(nodeDirectDomainTag, "source", filepath.Join(t.TempDir(), "x.json"))), nil)
	if err == nil {
		t.Fatal("ctx 取消应返回 error")
	}
}

func TestFlipDynamicNoSingBox(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgWith(local("obflip-need-all", "binary", filepath.Join(dir, "flip", "obflip-need-all.srs")))
	rep, err := Files{SingBox: "no-such-sing-box"}.WriteLocalSets(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Missing) != 1 || !strings.Contains(rep.Missing[0].Reason, ErrNoSingBox.Error()) {
		t.Fatalf("%+v", rep.Missing)
	}
}

// 需要真实 sing-box:占位 .srs 能编出来、已存在时不覆盖、sing-box check 认得整份配置。
func TestFlipDynamicCompilePlaceholderWithRealSingBox(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	dir := t.TempDir()
	// 没有旁路结论(没接上 / 旧版 core)时,旁路集合写占位:内核要有文件可引用,但不放行任何地址
	path := filepath.Join(dir, "flip", "obflip-byp-geoip-cn.srs")
	cfg := cfgWith(local("obflip-byp-geoip-cn", "binary", path))
	rep, err := Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, nil)
	if err != nil || !rep.OK() || len(rep.Written) != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 8 || string(data[:3]) != "SRS" {
		t.Fatalf("应是 .srs(以 SRS 开头): %q err=%v", data, err)
	}
	// 内容已经是占位 → 不动文件(部署不该每次都让内核重载集合)
	rep, _ = Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Kept) != 1 || len(rep.Written) != 0 {
		t.Fatalf("rep=%+v", rep)
	}
	// 文件被别的东西改过(上一次部署放满过)→ 按结论收回成占位
	if err := os.WriteFile(path, []byte("SRS-custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, _ = Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Written) != 1 || len(rep.Kept) != 0 {
		t.Fatalf("rep=%+v", rep)
	}
	if got := decompile(t, bin, path); !strings.Contains(got, "192.0.2.255") {
		t.Fatalf("应写回占位: %s", got)
	}
	// 临时文件不留
	left, _ := filepath.Glob(filepath.Join(dir, "flip", ".compile-*"))
	if len(left) != 0 {
		t.Fatalf("残留临时文件: %v", left)
	}
}

// obflip-need-all 必须是「全部」,不能是空占位:空占位会让真实 IP 的目标在入口(prerouting)就被放走,
// 根本进不了内核 —— 真机故障就是 sing-box 内核下 Google / OpenAI / Telegram 的真实路由全变成系统直连。
func TestFlipNeedAllIsEverything(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "obflip-need-all.srs")
	cfg := cfgWith(local("obflip-need-all", "binary", path))
	// 模拟老版本写下的空占位:部署时必须被换成「全部」,而不是因为「已存在」被保留。
	// t.TempDir 只建了根目录,flip 子目录要自己建(生产上由 WriteLocalSets 负责)。
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("SRS-stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, nil)
	if err != nil || !rep.OK() || len(rep.Written) != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	back := filepath.Join(dir, "need-all.json")
	if out, err := exec.Command(bin, "rule-set", "decompile", "--output", back, path).CombinedOutput(); err != nil {
		t.Fatalf("decompile: %v %s", err, out)
	}
	raw, err := os.ReadFile(back)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "0.0.0.0/0") || !strings.Contains(string(raw), "::/0") {
		t.Fatalf("need-all 应该是全部网段: %s", raw)
	}
	// 内容没变:第二次部署保留,不白改文件
	rep, _ = Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Kept) != 1 || len(rep.Written) != 0 {
		t.Fatalf("第二次: %+v", rep)
	}
}

// 真实 core 生成的配置 + 真实 sing-box:落盘后,配置里引用的本地规则集只剩「生成不了的」那几类。
// TestNeedAllMakesWhitelistUnreachable:need-all 恒为「全部」,所以 prematch 那条
// `ip daddr != @inet4_route_address_set return` 永远不成立,sing-box 内核下的入口白名单已经不可达。
// need-cidr / need-<tag> 因此只剩配置形状,没有内容也不影响流量。这里把结论钉住,免得有人
// 以为它们还有用、只补一半(要么整套 entryPlan 搬过来并真机验证,要么就保持「全部」)。
func TestNeedAllMakesWhitelistUnreachable(t *testing.T) {
	var src ruleSetSource
	if err := json.Unmarshal([]byte(needAllSource), &src); err != nil {
		t.Fatalf("need-all 的源码不是合法规则集: %v", err)
	}
	if len(src.Rules) != 1 {
		t.Fatalf("need-all 应该只有一条规则: %+v", src.Rules)
	}
	cidrs, _ := src.Rules[0]["ip_cidr"].([]any)
	want := map[string]bool{"0.0.0.0/0": true, "::/0": true}
	if len(cidrs) != len(want) {
		t.Fatalf("need-all 应该是 v4 / v6 的全部网段: %v", cidrs)
	}
	for _, c := range cidrs {
		if !want[c.(string)] {
			t.Fatalf("need-all 里出现了不该有的网段: %v", cidrs)
		}
	}
	// 只剩一个占位地址就说明又退回「空集合」了 —— 那正是真实 IP 进不了内核的老 bug。
	if strings.Contains(needAllSource, placeholderCIDR4) {
		t.Fatal("need-all 不能是占位地址")
	}
}

func TestWriteLocalSetsFromRealBuild(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	e := newEnv(t, System{})
	e.addSub(t, "A", twoNodes)
	built, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 把配置里的 /data 前缀换到临时目录
	root := t.TempDir()
	raw, _ := built.JSON()
	// 把配置里的 /data 前缀换到临时目录。Windows 的 root 带反斜杠,直接塞进 JSON 字符串
	// 会变成非法转义(如 \U),所以统一成正斜杠(sing-box 在 Windows 上也认)。
	rootSlash := filepath.ToSlash(root)
	moved := strings.ReplaceAll(string(raw), `"/data/`, `"`+rootSlash+`/`)
	var cfg map[string]any
	if err := json.Unmarshal([]byte(moved), &cfg); err != nil {
		t.Fatal(err)
	}
	rep, err := Files{SingBox: bin}.WriteLocalSets(context.Background(), cfg, built.DirectHosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Written) < 5 { // 2 个 node-direct + 至少 3 个动态集占位
		t.Fatalf("written=%v", rep.Written)
	}
	for _, m := range rep.Missing {
		if m.Kind != KindFlipFlag && m.Kind != KindRuleset {
			t.Fatalf("不该缺的: %+v", m)
		}
	}
	b, err := os.ReadFile(filepath.Join(root, "rules", "obnode-direct.json"))
	if err != nil || !strings.Contains(string(b), "hk.example.com") || !strings.Contains(string(b), "us.example.com") {
		t.Fatalf("node-direct 内容: %s err=%v", b, err)
	}
}

// 假 .srs:只有文件头,够过 copyGeo 的头检查(不解码)。
func fakeSRS(body string) []byte { return append([]byte("SRS\x03"), body...) }

func writeGeo(t *testing.T, dir, tag string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, tag+".srs"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// 规则库里有的分类拷到配置指定的路径;内容相同再来一次不动;规则库变了才改写。
func TestWriteLocalSetsCopiesGeoFromLibrary(t *testing.T) {
	root := t.TempDir()
	geo := filepath.Join(root, "geo")
	writeGeo(t, geo, "geosite-cn", fakeSRS("v1"))
	writeGeo(t, geo, "geoip-cn", fakeSRS("ip1"))
	dst := filepath.Join(root, "rules")
	cfg := cfgWith(
		local("geosite-cn", "binary", filepath.Join(dst, "geosite-cn.srs")),
		local("geoip-cn", "binary", filepath.Join(dst, "geoip-cn.srs")),
	)
	f := Files{Geo: geodata.OpenDirStore(geo)}
	rep, err := f.WriteLocalSets(context.Background(), cfg, nil)
	if err != nil || !rep.OK() || len(rep.Written) != 2 || len(rep.Kept) != 0 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "geosite-cn.srs"))
	if string(got) != string(fakeSRS("v1")) {
		t.Fatalf("内容 %q", got)
	}
	if st, _ := os.Stat(filepath.Join(dst, "geosite-cn.srs")); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 { // Windows 没有 Unix 权限位
		t.Fatalf("权限应为 0600: %v", st.Mode())
	}
	// 第二次:内容相同,不改写
	rep, _ = f.WriteLocalSets(context.Background(), cfg, nil)
	if !rep.OK() || len(rep.Written) != 0 || len(rep.Kept) != 2 {
		t.Fatalf("第二次 rep=%+v", rep)
	}
	// 规则库更新:只改写变了的那份
	writeGeo(t, geo, "geosite-cn", fakeSRS("v2"))
	rep, _ = f.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Written) != 1 || len(rep.Kept) != 1 || !strings.HasSuffix(rep.Written[0], "geosite-cn.srs") {
		t.Fatalf("更新后 rep=%+v", rep)
	}
	got, _ = os.ReadFile(filepath.Join(dst, "geosite-cn.srs"))
	if string(got) != string(fakeSRS("v2")) {
		t.Fatalf("更新后内容 %q", got)
	}
	// 没有留下临时文件
	ents, _ := os.ReadDir(dst)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".srs") {
			t.Fatalf("残留 %s", e.Name())
		}
	}
}

func TestWriteLocalSetsGeoMissingAndInvalid(t *testing.T) {
	root := t.TempDir()
	geo := filepath.Join(root, "geo")
	writeGeo(t, geo, "geosite-bad", []byte("not an srs"))
	writeGeo(t, geo, "geosite-ok", fakeSRS("x"))
	rules := filepath.Join(root, "rules")
	cfg := cfgWith(
		local("geosite-nope", "binary", filepath.Join(rules, "geosite-nope.srs")),
		local("geosite-bad", "binary", filepath.Join(rules, "geosite-bad.srs")),
		local("geosite-ok", "source", filepath.Join(rules, "geosite-ok.srs")), // 格式不对
		local("list-0123abcd", "binary", filepath.Join(rules, "list-0123abcd.srs")),
	)
	rep, err := Files{Geo: geodata.OpenDirStore(geo)}.WriteLocalSets(context.Background(), cfg, nil)
	// 规则库里没有的分类(geosite-nope)与上游一致:算「没准备好」,不占位、不降级,切换会被拦下。
	if err != nil || len(rep.Written) != 0 || len(rep.Missing) != 4 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if rep.Missing[0].Tag != "geosite-nope" || !strings.Contains(rep.Missing[0].Reason, "规则库里没有分类") {
		t.Errorf("missing[0]=%+v 应是 geosite-nope 缺分类", rep.Missing[0])
	}
	want := []string{"不是有效的 .srs", "格式应为 binary", "用户规则集链接"}
	for j, w := range want {
		i := j + 1
		if !strings.Contains(rep.Missing[i].Reason, w) || rep.Missing[i].Kind != KindRuleset {
			t.Errorf("missing[%d]=%+v 应含 %q", i, rep.Missing[i], w)
		}
	}
	// 坏文件不能被拷过去
	if _, err := os.Stat(filepath.Join(rules, "geosite-bad.srs")); err == nil {
		t.Fatal("坏文件不该落盘")
	}
}

func TestWriteLocalSetsGeoNoLibraryDir(t *testing.T) {
	cfg := cfgWith(local("geoip-cn", "binary", filepath.Join(t.TempDir(), "geoip-cn.srs")))
	rep, _ := Files{}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Missing) != 1 || !strings.Contains(rep.Missing[0].Reason, "-geo-dir") {
		t.Fatalf("rep=%+v", rep)
	}
}

// 规则集目录就是规则库目录:目标和来源是同一个文件,不拷、不动。
func TestWriteLocalSetsGeoSameFile(t *testing.T) {
	dir := t.TempDir()
	writeGeo(t, dir, "geosite-cn", fakeSRS("v1"))
	cfg := cfgWith(local("geosite-cn", "binary", filepath.Join(dir, "geosite-cn.srs")))
	rep, _ := Files{Geo: geodata.OpenDirStore(dir)}.WriteLocalSets(context.Background(), cfg, nil)
	if !rep.OK() || len(rep.Written) != 0 || len(rep.Kept) != 1 {
		t.Fatalf("rep=%+v", rep)
	}
}

// 分类名里的路径穿越不会被当成规则库分类(ValidTag 挡住),只会落入「用户规则集」那一类。
func TestWriteLocalSetsGeoTraversalRejected(t *testing.T) {
	root := t.TempDir()
	writeGeo(t, root, "secret", fakeSRS("x"))
	geo := filepath.Join(root, "geo")
	os.MkdirAll(geo, 0o755)
	cfg := cfgWith(local("geosite-../secret", "binary", filepath.Join(root, "out.srs")))
	rep, _ := Files{Geo: geodata.OpenDirStore(geo)}.WriteLocalSets(context.Background(), cfg, nil)
	if len(rep.Written) != 0 || len(rep.Missing) != 1 {
		t.Fatalf("rep=%+v", rep)
	}
	if _, err := os.Stat(filepath.Join(root, "out.srs")); err == nil {
		t.Fatal("不该落盘")
	}
}

// 真实 sing-box 编出的 .srs 放进规则库 → 拷到规则集目录 → 能被 decompile 读回。
func TestWriteLocalSetsGeoRealSingBoxRoundTrip(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	root := t.TempDir()
	geo := filepath.Join(root, "geo")
	os.MkdirAll(geo, 0o755)
	src := filepath.Join(root, "src.json")
	os.WriteFile(src, []byte(`{"version":3,"rules":[{"domain_suffix":["example.cn","baidu.com"]}]}`), 0o600)
	if out, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(geo, "geosite-cn.srs"), src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}
	dst := filepath.Join(root, "rules", "geosite-cn.srs")
	cfg := cfgWith(local("geosite-cn", "binary", dst))
	rep, err := Files{SingBox: bin, Geo: geodata.OpenDirStore(geo)}.WriteLocalSets(context.Background(), cfg, nil)
	if err != nil || !rep.OK() || len(rep.Written) != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	back := filepath.Join(root, "back.json")
	if out, err := exec.Command(bin, "rule-set", "decompile", "--output", back, dst).CombinedOutput(); err != nil {
		t.Fatalf("decompile: %v %s", err, out)
	}
	b, _ := os.ReadFile(back)
	if !strings.Contains(string(b), "baidu.com") || !strings.Contains(string(b), "example.cn") {
		t.Fatalf("读回内容 %s", b)
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// 规则库里没有某个分类时与上游一致:copyGeo 报「规则库里没有分类」,不写空规则集占位。
func TestMissingGeoClassIsReported(t *testing.T) {
	dir := t.TempDir()
	geo := filepath.Join(dir, "geodata") // 故意建成空目录:里面没有任何 .srs
	if err := os.MkdirAll(geo, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "rules", "geosite-cn.srs")
	_, err := Files{Geo: geodata.OpenDirStore(geo)}.copyGeo("geosite-cn", dst)
	if err == nil || !strings.Contains(err.Error(), "规则库里没有分类 geosite-cn") {
		t.Fatalf("缺分类应如实报错: %v", err)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("缺分类时不该落任何占位文件: %v", serr)
	}
}
