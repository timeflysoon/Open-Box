package singbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// obflip-byp-<geoip> 是 tun 的 route_exclude_address_set,决定「直连目标不进内核」。
// 内容照上游 system/flip-files.mjs 的契约:只有旁路结论点头的集合才放满(或放裁剪过的那份),
// 其余一律占位——包括「上次部署放满了、这次该收回」的情况。
func TestFlipBypassFilledFromGeoLibrary(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	geo := t.TempDir()
	// 造一份「规则库」:geoip-testfx.srs
	src := filepath.Join(t.TempDir(), "src.json")
	if err := os.WriteFile(src, []byte(`{"version":3,"rules":[{"ip_cidr":["1.2.3.0/24"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(geo, "geoip-testfx.srs"), src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "obflip-byp-geoip-testfx.srs")
	cfg := cfgWith(local("obflip-byp-geoip-testfx", "binary", path))

	// 旁路结论点头:整份放行 → 原集合的拷贝
	files := Files{SingBox: bin, Geo: geodata.OpenDirStore(geo), Bypass: &entrybypass.EntryBypass{
		Enabled: true, Sets: []string{"geoip-testfx"}, Trimmed: map[string]entrybypass.TrimmedSet{},
	}}
	rep, err := files.WriteLocalSetsFlip(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Missing) != 0 {
		t.Fatalf("不该有缺失: %+v", rep.Missing)
	}
	got := decompile(t, bin, path)
	if !strings.Contains(got, "1.2.3.0/24") {
		t.Errorf("没有写入真实网段: %s", got)
	}
	if strings.Contains(got, "192.0.2.255") {
		t.Errorf("还在用占位: %s", got)
	}
}

// 旁路结论没点头(此刻走代理 / 被 FakeIP 池覆盖 / 前面规则抢走):必须写占位。
// 而且**上次写满过的文件要收回来**——留着不动就会继续把这些地址在入口放走。
func TestFlipBypassNotApprovedResetsToPlaceholder(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	geo := t.TempDir()
	src := filepath.Join(t.TempDir(), "src.json")
	if err := os.WriteFile(src, []byte(`{"version":3,"rules":[{"ip_cidr":["1.2.3.0/24"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(geo, "geoip-testfx.srs"), src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "obflip-byp-geoip-testfx.srs")
	cfg := cfgWith(local("obflip-byp-geoip-testfx", "binary", path))

	// 第一次:点头,放满
	files := Files{SingBox: bin, Geo: geodata.OpenDirStore(geo), Bypass: &entrybypass.EntryBypass{
		Enabled: true, Sets: []string{"geoip-testfx"}, Trimmed: map[string]entrybypass.TrimmedSet{},
	}}
	if _, err := files.WriteLocalSetsFlip(context.Background(), cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := decompile(t, bin, path); !strings.Contains(got, "1.2.3.0/24") {
		t.Fatalf("第一次应放满: %s", got)
	}

	// 第二次:计划里没有它了(站点集改成走代理)→ 收回成占位
	files.Bypass = &entrybypass.EntryBypass{Enabled: false, Sets: []string{}, Trimmed: map[string]entrybypass.TrimmedSet{}}
	rep, err := files.WriteLocalSetsFlip(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Written) != 1 {
		t.Fatalf("应当重写了那份集合: %+v", rep)
	}
	got := decompile(t, bin, path)
	if !strings.Contains(got, "192.0.2.255") || strings.Contains(got, "1.2.3.0/24") {
		t.Fatalf("应收回成占位,实际: %s", got)
	}
}

// 裁剪过的集合按剩下的网段另编一份(上游 GitHub #224):FakeIP 池、前面规则重叠的段都不在集合里。
func TestFlipBypassTrimmedUsesPlanCidrs(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "obflip-byp-geoip-testfx.srs")
	cfg := cfgWith(local("obflip-byp-geoip-testfx", "binary", path))

	files := Files{SingBox: bin, Geo: geodata.OpenDirStore(t.TempDir()), Bypass: &entrybypass.EntryBypass{
		Enabled: true, Sets: []string{"geoip-testfx"},
		Trimmed: map[string]entrybypass.TrimmedSet{"geoip-testfx": {CIDRs: []string{"1.2.3.0/24"}}},
	}}
	rep, err := files.WriteLocalSetsFlip(context.Background(), cfg, nil, nil)
	if err != nil || !rep.OK() {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	got := decompile(t, bin, path)
	if !strings.Contains(got, "1.2.3.0/24") {
		t.Errorf("没有写入裁剪后的网段: %s", got)
	}
}

// 规则库里没有这个分类时(自定义 / 只在远端有的集合)不能让整次部署失败:
// 写一份占位让内核能起来,面板的入口诊断会如实显示「集合还是空占位」。
func TestFlipBypassMissingTagFallsBackToPlaceholder(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "x.srs")
	cfg := cfgWith(local("obflip-byp-geoip-nothere", "binary", path))
	rep, err := (Files{SingBox: bin, Geo: geodata.OpenDirStore(t.TempDir())}).WriteLocalSetsFlip(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Missing) != 0 {
		t.Fatalf("不该因为缺少可选集合卡住部署: %+v", rep.Missing)
	}
	if got := decompile(t, bin, path); !strings.Contains(got, "192.0.2.255") {
		t.Errorf("没有退回占位: %s", got)
	}
}

// 护栏:整数条链路走一遍(计划 → 解码集合 → 扣掉 FakeIP 池 → 落盘),集合里不能还有占位地址。
// 这条锁的是真机故障:占位地址进了直连集合会在入口先被放走,终端连上去就是超时(「真实路由」没有连接信息)。
func TestFlipBypassNeverCarriesFakeIPPool(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	// 计划:geoip-private 走直连、要放行;FakeIP 开着
	plan := entrybypass.BypassPlan{Enabled: true, Sets: []string{"geoip-private"}, FakeIP: true}
	res := entrybypass.Build(context.Background(), &plan, entrybypass.Deps{
		Shape: func(_ context.Context, tag string) (entrybypass.RuleShape, error) {
			if tag != "geoip-private" {
				return entrybypass.RuleShape{}, os.ErrNotExist
			}
			return entrybypass.RuleShape{CIDRs: []string{"10.0.0.0/8", "198.19.0.0/16"}, DomainKeys: []string{}, OtherKeys: []string{}}, nil
		},
		FakeIPPools: []string{"198.19.0.0/16"},
	})
	if !res.Enabled {
		t.Fatalf("应当放行: %+v", res.Checked)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "flip", "obflip-byp-geoip-private.srs")
	cfg := cfgWith(local("obflip-byp-geoip-private", "binary", path))
	files := Files{SingBox: bin, Geo: geodata.OpenDirStore(t.TempDir()), Bypass: &res}
	if _, err := files.WriteLocalSetsFlip(context.Background(), cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := decompile(t, bin, path)
	if strings.Contains(got, "198.19.") || strings.Contains(got, "198.18.") {
		t.Fatalf("旁路集合里出现了 FakeIP 池: %s", got)
	}
	if !strings.Contains(got, "10.0.0.0/8") {
		t.Fatalf("直连网段应当还在: %s", got)
	}
}

// ResolveBypass:core 交出来的计划 → 用随包规则库解码 → 扣掉 FakeIP 池,给出「放行哪些网段」。
// 这条路径是这次修复的主线(以前 sing-box 侧根本没接,所有候选集合一律写满网段)。
func TestResolveBypassDeductsPoolFromGeoLibrary(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("没有 sing-box,跳过")
	}
	geo := t.TempDir()
	src := filepath.Join(t.TempDir(), "src.json")
	if err := os.WriteFile(src, []byte(`{"version":3,"rules":[{"ip_cidr":["10.0.0.0/8","198.19.0.0/16"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "rule-set", "compile", "--output", filepath.Join(geo, "geoip-fx.srs"), src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}
	files := Files{SingBox: bin, Geo: geodata.OpenDirStore(geo)}
	plan := map[string]any{"enabled": true, "sets": []any{"geoip-fx"}, "pending": []any{}, "fakeIp": true, "reason": ""}
	res, err := files.ResolveBypass(context.Background(), plan, []string{"198.19.0.0/16", "2001:2::/49"})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || !res.Enabled {
		t.Fatalf("应当放行: %+v", res)
	}
	full, cidrs := res.Approved("geoip-fx")
	if !full || len(cidrs) != 1 || cidrs[0] != "10.0.0.0/8" {
		t.Fatalf("扣完应只剩 10.0.0.0/8:full=%v cidrs=%v", full, cidrs)
	}
	// 计划里没有的集合不放行
	if ok, _ := res.Approved("geoip-us"); ok {
		t.Fatal("geoip-us 不该放行")
	}
	// 没有规则库时不给结论(全部写占位),不阻断部署
	if got, err := (Files{SingBox: bin}).ResolveBypass(context.Background(), plan, nil); err != nil || got != nil {
		t.Fatalf("没有规则库不该报错、也不该给结论: %v %v", got, err)
	}
}
