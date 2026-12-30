package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shaOf(t *testing.T, b []byte) string {
	t.Helper()
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// 组件内容与清单一致 → reuse;不一致或缺失 → download。
// 这个判断决定 update.sh 升级时要不要重新下载 mihomo 内核:
// 判错成 reuse 会让新版本带着旧内核跑,判错成 download 只是多下一次。
func TestComponentUpToDate(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("mihomo-binary")
	if err := os.WriteFile(filepath.Join(root, "bin", "mihomo"), content, 0o755); err != nil {
		t.Fatal(err)
	}
	good := shaOf(t, content)

	if !componentUpToDate(root, componentRef{Files: map[string]string{"bin/mihomo": good}}) {
		t.Fatal("内容一致时应判 up-to-date")
	}
	if componentUpToDate(root, componentRef{Files: map[string]string{"bin/mihomo": good + "0"}}) {
		t.Fatal("sha 不一致时应判需要下载")
	}
	if componentUpToDate(root, componentRef{Files: map[string]string{"bin/sing-box": good}}) {
		t.Fatal("文件不存在时应判需要下载")
	}
	// 清单没写 files:不猜,一律按需要下载处理
	if componentUpToDate(root, componentRef{}) {
		t.Fatal("清单没列文件时不该判 up-to-date")
	}
}

// 上游清单写 x64 / arm64,本程序内部用 amd64 / arm64,要能对上。
func TestArchMatches(t *testing.T) {
	yes := [][2]string{
		{"x64", "amd64"}, {"x86_64", "amd64"}, {"arm64", "arm64"},
		{"aarch64", "arm64"}, {"amd64", "amd64"},
	}
	for _, c := range yes {
		if !archMatches(c[0], c[1]) {
			t.Errorf("%q 与 %q 应视为同一架构", c[0], c[1])
		}
	}
	if archMatches("x64", "arm64") {
		t.Error("x64 与 arm64 不该视为同一架构")
	}
}

// ---------- component-update verify / plan(契约取自 526 真机实测) ----------

const testGeoVer = "0683769f25b4b938e7242632837e846df546de38"

func elfStub(name string) []byte {
	h := make([]byte, 64)
	copy(h, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	return append(h, []byte(name)...)
}

type compFixture struct {
	root string
	list string
	cf   componentsFile
}

// newCompFixture 造一份「暂存目录 + 清单」都齐全的样本:verify 应通过,plan 应是
// app=download / kernel=reuse / kernel-mihomo=reuse / geo=reuse。
func newCompFixture(t *testing.T) *compFixture {
	t.Helper()
	root := t.TempDir()
	geoDir := filepath.Join(root, "panel", "server", "resources", "geodata")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(geoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := map[string][]byte{
		"bin/openbox-panel": elfStub("panel"),
		"bin/sing-box":      elfStub("sing-box"),
		"bin/mihomo":        elfStub("mihomo"),
	}
	for rel, b := range bin {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	geoManifest := []byte(`{"schema":1,"version":"` + testGeoVer + `","date":"2026-12-30","counts":{"geoip":1,"geosite":1},"files":{}}` + "\n")
	geoArchive := []byte("fake-geodata-archive")
	if err := os.WriteFile(filepath.Join(geoDir, "manifest.json"), geoManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(geoDir, "geodata.tar.gz"), geoArchive, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"version": "v0.1.526", "arch": "x64", "geoVersion": testGeoVer})
	if err := os.WriteFile(filepath.Join(root, "meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	z := strings.Repeat("0", 64)
	cf := componentsFile{Schema: 2, Version: "v0.1.526", Arch: "x64", Components: map[string]componentRef{
		"app": {Version: "v0.1.526", Asset: "open-box-v0.1.526-linux-x64-app.tar.gz", SHA256: z, Size: 1,
			Files: map[string]string{"bin/openbox-panel": shaOf(t, bin["bin/openbox-panel"])}},
		"kernel": {Version: "1.14.4-openbox-72", Asset: "open-box-v0.1.526-linux-x64-kernel.tar.gz", SHA256: z, Size: 1,
			Files: map[string]string{"bin/sing-box": shaOf(t, bin["bin/sing-box"])}},
		"kernel-mihomo": {Version: "v1.19.34-openbox.33", Asset: "open-box-v0.1.526-linux-x64-kernel-mihomo.tar.gz", SHA256: z, Size: 1,
			Files: map[string]string{"bin/mihomo": shaOf(t, bin["bin/mihomo"])}},
		"geo": {Version: testGeoVer, Asset: "open-box-v0.1.526-linux-x64-geo.tar.gz", SHA256: z, Size: 1,
			ManifestSHA256: shaOf(t, geoManifest), ArchiveSHA256: shaOf(t, geoArchive)},
	}}
	f := &compFixture{root: root, cf: cf}
	f.writeManifest(t)
	return f
}

func (f *compFixture) writeManifest(t *testing.T) {
	t.Helper()
	b, err := json.MarshalIndent(f.cf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.list = filepath.Join(t.TempDir(), "components.json")
	if err := os.WriteFile(f.list, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// capture 换掉 stdout / stderr 跑 f,返回退出码与两边输出。
func capture(t *testing.T, f func() int) (int, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	re, we, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = wo, we
	code := f()
	wo.Close()
	we.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	ob, _ := io.ReadAll(ro)
	eb, _ := io.ReadAll(re)
	return code, string(ob) + string(eb)
}

func (f *compFixture) verify(t *testing.T, arch, expected string) (int, string) {
	args := []string{"verify", f.list, f.root}
	if arch != "" {
		args = append(args, arch)
		if expected != "" {
			args = append(args, expected)
		}
	}
	return capture(t, func() int { return runComponentUpdate(args) })
}

func TestComponentVerifyPass(t *testing.T) {
	f := newCompFixture(t)
	// 成功:rc 0,什么都不打印(update.sh 只看退出码)
	if code, out := f.verify(t, "x64", ""); code != 0 || out != "" {
		t.Fatalf("verify 应通过且静默:code=%d out=%q", code, out)
	}
	if code, out := f.verify(t, "x64", "v0.1.526"); code != 0 || out != "" {
		t.Fatalf("带期望版本也应通过:code=%d out=%q", code, out)
	}
	if code, _ := f.verify(t, "amd64", ""); code != 0 {
		t.Fatalf("amd64 与 x64 同架构,应通过")
	}
}

// 失败场景:退出码 1、stderr 有原因,而且暂存目录(现有安装的替身)一个字节都不动。
func TestComponentVerifyFailures(t *testing.T) {
	cases := []struct {
		name     string
		want     string
		arch     string
		expected string
		mutate   func(t *testing.T, f *compFixture)
	}{
		{name: "文件缺失", want: "组件校验失败: kernel", mutate: func(t *testing.T, f *compFixture) {
			mustRemove(t, filepath.Join(f.root, "bin", "sing-box"))
		}},
		{name: "哈希不符", want: "组件校验失败: app (bin/openbox-panel)", mutate: func(t *testing.T, f *compFixture) {
			appendByte(t, filepath.Join(f.root, "bin", "openbox-panel"))
		}},
		{name: "架构不符", want: "组件清单版本或架构不匹配", arch: "arm64"},
		{name: "期望版本不符", want: "组件清单版本或架构不匹配", arch: "x64", expected: "v0.1.999"},
		{name: "缺 meta.json", want: "缺少 meta.json", mutate: func(t *testing.T, f *compFixture) {
			mustRemove(t, filepath.Join(f.root, "meta.json"))
		}},
		{name: "meta 版本不符", want: "安装包元数据与组件清单不匹配", mutate: func(t *testing.T, f *compFixture) {
			rewriteMeta(t, f.root, func(m map[string]any) { m["version"] = "v0.1.999" })
		}},
		{name: "meta 架构不符", want: "安装包元数据与组件清单不匹配", mutate: func(t *testing.T, f *compFixture) {
			rewriteMeta(t, f.root, func(m map[string]any) { m["arch"] = "arm64" })
		}},
		{name: "meta geoVersion 不符", want: "安装包 Geo 元数据与组件清单不匹配", mutate: func(t *testing.T, f *compFixture) {
			rewriteMeta(t, f.root, func(m map[string]any) { m["geoVersion"] = "1111111111111111111111111111111111111111" })
		}},
		{name: "geo manifest.json 被改", want: "组件校验失败: geo", mutate: func(t *testing.T, f *compFixture) {
			appendByte(t, filepath.Join(f.root, "panel", "server", "resources", "geodata", "manifest.json"))
		}},
		{name: "geo geodata.tar.gz 被改", want: "组件校验失败: geo", mutate: func(t *testing.T, f *compFixture) {
			appendByte(t, filepath.Join(f.root, "panel", "server", "resources", "geodata", "geodata.tar.gz"))
		}},
		{name: "mihomo 缺失", want: "安装包缺少可执行的 mihomo 内核", mutate: func(t *testing.T, f *compFixture) {
			mustRemove(t, filepath.Join(f.root, "bin", "mihomo"))
		}},
		{name: "不是 ELF", want: "ELF 头部不完整", mutate: func(t *testing.T, f *compFixture) {
			notELF := []byte("#!/bin/sh\necho not an elf binary\n" + strings.Repeat("#", 80))
			mustWrite(t, filepath.Join(f.root, "bin", "openbox-panel"), notELF, 0o755)
			editComp(f, "app", func(c *componentRef) { c.Files["bin/openbox-panel"] = shaOf(t, notELF) })
			f.writeManifest(t)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCompFixture(t)
			if tc.mutate != nil {
				tc.mutate(t, f)
			}
			before := treeHashes(t, f.root)
			code, out := f.verify(t, tc.arch, tc.expected)
			if code != 1 {
				t.Fatalf("应失败:code=%d out=%q", code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("输出里应有 %q,实际 %q", tc.want, out)
			}
			if after := treeHashes(t, f.root); after != before {
				t.Fatal("verify 失败时不该改动暂存目录")
			}
		})
	}
}

// 清单本身不合法:在碰暂存目录之前就报出来(消息取自 526 实测)。
func TestComponentManifestRejects(t *testing.T) {
	cases := []struct {
		name string
		want string
		mod  func(f *compFixture)
	}{
		{"未知组件", "组件清单不合法: foo", func(f *compFixture) {
			f.cf.Components["foo"] = f.cf.Components["kernel"]
		}},
		{"资产名不对", "组件清单不合法: app", func(f *compFixture) { editComp(f, "app", func(c *componentRef) { c.Asset = "app.tar.gz" }) }},
		{"资产名架构不对", "组件清单不合法: app", func(f *compFixture) {
			editComp(f, "app", func(c *componentRef) { c.Asset = "open-box-v0.1.526-linux-arm64-app.tar.gz" })
		}},
		{"sha256 不是 64 位", "组件清单不合法: app", func(f *compFixture) { editComp(f, "app", func(c *componentRef) { c.SHA256 = "xyz" }) }},
		{"大小为负", "组件清单不合法: app", func(f *compFixture) { editComp(f, "app", func(c *componentRef) { c.Size = -1 }) }},
		{"app 版本与清单不一致", "程序版本不匹配", func(f *compFixture) { editComp(f, "app", func(c *componentRef) { c.Version = "v9.9.9" }) }},
		{"文件哈希不合法", "组件文件清单不合法: app", func(f *compFixture) { editComp(f, "app", func(c *componentRef) { c.Files["bin/x"] = "zz" }) }},
		{"文件路径越界", "组件文件清单不合法: app", func(f *compFixture) {
			editComp(f, "app", func(c *componentRef) { c.Files["../escape"] = strings.Repeat("0", 64) })
		}},
		{"geo 版本不是 40 位", "Geo 清单不合法", func(f *compFixture) { editComp(f, "geo", func(c *componentRef) { c.Version = "zzz" }) }},
		{"geo 哈希不合法", "Geo 清单不合法", func(f *compFixture) { editComp(f, "geo", func(c *componentRef) { c.ManifestSHA256 = "zz" }) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCompFixture(t)
			tc.mod(f)
			f.writeManifest(t)
			code, out := f.verify(t, "x64", "")
			if code != 1 || !strings.Contains(out, tc.want) {
				t.Fatalf("code=%d out=%q,想要 %q", code, out, tc.want)
			}
		})
	}
}

// plan 的输出要与 526 实测一致:app 恒 download(update.sh 没有 app 的 reuse 分支),
// kernel / kernel-mihomo / geo 一致时 reuse,列间用制表符。
func TestComponentPlan(t *testing.T) {
	f := newCompFixture(t)
	code, out := capture(t, func() int {
		return runComponentUpdate([]string{"plan", f.list, f.root, "x64"})
	})
	if code != 0 {
		t.Fatalf("plan 失败:%d %q", code, out)
	}
	want := []string{
		"app\tdownload\topen-box-v0.1.526-linux-x64-app.tar.gz\t" + strings.Repeat("0", 64) + "\t1",
		"kernel\treuse\topen-box-v0.1.526-linux-x64-kernel.tar.gz\t" + strings.Repeat("0", 64) + "\t1",
		"kernel-mihomo\treuse\topen-box-v0.1.526-linux-x64-kernel-mihomo.tar.gz\t" + strings.Repeat("0", 64) + "\t1",
		"geo\treuse\topen-box-v0.1.526-linux-x64-geo.tar.gz\t" + strings.Repeat("0", 64) + "\t1",
	}
	if got := strings.Split(strings.TrimRight(out, "\n"), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("plan 输出不对:\n%s", out)
	}
	// geo 清单文件变了 → geo 变 download
	appendByte(t, filepath.Join(f.root, "panel", "server", "resources", "geodata", "manifest.json"))
	_, out = capture(t, func() int { return runComponentUpdate([]string{"plan", f.list, f.root, "x64"}) })
	if !strings.Contains(out, "geo\tdownload\t") {
		t.Fatalf("geo 哈希不一致应 download:%s", out)
	}
	// mihomo 不在 → kernel-mihomo 变 download
	mustRemove(t, filepath.Join(f.root, "bin", "mihomo"))
	_, out = capture(t, func() int { return runComponentUpdate([]string{"plan", f.list, f.root, "x64"}) })
	if !strings.Contains(out, "kernel-mihomo\tdownload\t") {
		t.Fatalf("mihomo 缺失应 download:%s", out)
	}
}

func TestComponentUpdateUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"bogus"}, {"verify"}, {"plan", "only.json"}} {
		code, out := capture(t, func() int { return runComponentUpdate(args) })
		if code != 2 || !strings.Contains(out, "component-update") {
			t.Fatalf("args=%v code=%d out=%q", args, code, out)
		}
	}
}

func editComp(f *compFixture, name string, mod func(c *componentRef)) {
	c := f.cf.Components[name]
	mod(&c)
	f.cf.Components[name] = c
}

func mustRemove(t *testing.T, p string) {
	t.Helper()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, b, mode); err != nil {
		t.Fatal(err)
	}
}

func appendByte(t *testing.T, p string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(" ")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func rewriteMeta(t *testing.T, root string, mod func(map[string]any)) {
	t.Helper()
	p := filepath.Join(root, "meta.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mod(m)
	b, _ := json.Marshal(m)
	mustWrite(t, p, b, 0o644)
}

// treeHashes 记下目录里每个文件的 sha256,用来断言「失败不改动」。
func treeHashes(t *testing.T, root string) string {
	t.Helper()
	var sb strings.Builder
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		sb.WriteString(filepath.ToSlash(rel) + " " + shaOf(t, b) + "\n")
		return nil
	})
	return sb.String()
}
