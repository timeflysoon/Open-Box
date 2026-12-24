package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type tarEntry struct {
	Mode     int64
	Typeflag byte
	Linkname string
	Body     []byte
	PAX      map[string]string
}

func readTarGz(t *testing.T, data []byte) map[string]tarEntry {
	t.Helper()
	return readTarGzMode(t, data, false)
}

// readTarGzPartial 读没有 tar 结束零块的 gzip 流(APK control 段)。
func readTarGzPartial(t *testing.T, data []byte) map[string]tarEntry {
	t.Helper()
	return readTarGzMode(t, data, true)
}

func readTarGzMode(t *testing.T, data []byte, partial bool) map[string]tarEntry {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string]tarEntry{}
	for {
		h, err := tr.Next()
		if err == io.EOF || (partial && err == io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar read: %v", err)
		}
		out[h.Name] = tarEntry{Mode: h.Mode, Typeflag: h.Typeflag, Linkname: h.Linkname, Body: body, PAX: h.PAXRecords}
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeStage(t *testing.T, version, archMeta string) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "meta.json"), `{"version":"`+version+`","arch":"`+archMeta+`"}`+"\n")
	writeFile(t, filepath.Join(root, "bin/openbox-panel"), "panel-bin")
	writeFile(t, filepath.Join(root, "bin/sing-box"), "sing-box-bin")
	writeFile(t, filepath.Join(root, "panel/dist/index.html"), "<html></html>")
	writeFile(t, filepath.Join(root, "geodata/geosite-cn.srs"), "srs")
	long := "panel/dist/assets/" + strings.Repeat("a", 120) + ".js"
	writeFile(t, filepath.Join(root, long), "console.log(1)")
	writeFile(t, filepath.Join(root, "openwrt/initd/openbox"), "#!/bin/sh\nexit 0\n")
	writeFile(t, filepath.Join(root, "openwrt/initd/openbox-panel"), "#!/bin/sh\nexit 0\n")
	writeFile(t, filepath.Join(root, "openwrt/bin/open-box"), "#!/bin/sh\nexit 0\n")
	writeFile(t, filepath.Join(root, "openwrt/luci/htdocs/luci-static/resources/view/openbox/main.js"), "luci")
	writeFile(t, filepath.Join(root, "openwrt/luci/root/usr/share/luci/menu.d/luci-app-openbox.json"), "{}")
	writeFile(t, filepath.Join(root, "openwrt/luci/root/usr/share/rpcd/acl.d/luci-app-openbox.json"), "{}")
	writeFile(t, filepath.Join(root, "update.sh"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(root, "uninstall.sh"), "#!/bin/sh\n")
	return root
}

func TestBuildArtifactsAmd64(t *testing.T) {
	root := makeStage(t, "v1.1.501", "x64")
	when := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	art, err := buildArtifacts(root, "v1.1.501", "amd64", when, nil)
	if err != nil {
		t.Fatal(err)
	}
	if art.IPKName != "open-box-v1.1.501-openwrt-x64.ipk" || art.APKName != "open-box-v1.1.501-openwrt-x64.apk" {
		t.Fatalf("文件名不对: %s %s", art.IPKName, art.APKName)
	}
	if !bytes.HasPrefix(art.APK, art.ControlGz) || !bytes.Equal(art.APK[len(art.ControlGz):], art.DataGz) {
		t.Fatal("apk 不是 control gzip + data gzip 拼接")
	}

	// ---- ipk ----
	outer := readTarGz(t, art.IPK)
	for _, name := range []string{"./debian-binary", "./control.tar.gz", "./data.tar.gz"} {
		if _, ok := outer[name]; !ok {
			t.Fatalf("ipk 外层缺少 %s", name)
		}
	}
	if string(outer["./debian-binary"].Body) != "2.0\n" {
		t.Fatalf("debian-binary=%q", outer["./debian-binary"].Body)
	}
	ctrl := readTarGz(t, outer["./control.tar.gz"].Body)
	controlText := string(ctrl["./control"].Body)
	for _, want := range []string{"Package: open-box\n", "Version: 1.1.501\n", "Architecture: all\n", "Installed-Size: "} {
		if !strings.Contains(controlText, want) {
			t.Fatalf("control 缺 %q:\n%s", want, controlText)
		}
	}
	if ctrl["./preinst"].Mode != 0o755 || ctrl["./postinst"].Mode != 0o755 || ctrl["./prerm"].Mode != 0o755 {
		t.Fatal("control 脚本权限应为 0755")
	}
	if !strings.Contains(string(ctrl["./preinst"].Body), `if [ "${1:-}" = "install" ]; then`) {
		t.Fatal("ipk preinst 应在 install 时清理旧脚本安装文件")
	}
	if !strings.Contains(string(ctrl["./preinst"].Body), "x86_64|amd64") || !strings.Contains(string(ctrl["./preinst"].Body), "openwrt-arm64") {
		t.Fatal("ipk preinst 架构检查未渲染")
	}
	for _, h := range [][]byte{ctrl["./preinst"].Body, ctrl["./postinst"].Body, ctrl["./prerm"].Body} {
		if strings.Contains(string(h), "@@") {
			t.Fatalf("hook 还有占位符: %s", h)
		}
	}
	if !strings.Contains(string(ctrl["./postinst"].Body), `PANEL_PORT=2026`) || !strings.Contains(string(ctrl["./postinst"].Body), `PANEL_PORT=3036`) {
		t.Fatal("postinst 应保留既有端口(旧 sqlite 2026 / 新装 3036)")
	}
	data := readTarGz(t, outer["./data.tar.gz"].Body)
	for _, name := range []string{
		"./opt/open-box/meta.json", "./opt/open-box/bin/openbox-panel", "./opt/open-box/bin/sing-box",
		"./etc/init.d/openbox", "./etc/init.d/openbox-panel",
		"./www/luci-static/resources/view/openbox/main.js",
		"./usr/share/luci/menu.d/luci-app-openbox.json", "./usr/share/rpcd/acl.d/luci-app-openbox.json",
	} {
		if _, ok := data[name]; !ok {
			t.Fatalf("ipk data 缺少 %s", name)
		}
	}
	if data["./opt/open-box/bin/openbox-panel"].Mode != 0o755 || data["./etc/init.d/openbox"].Mode != 0o755 || data["./opt/open-box/meta.json"].Mode != 0o644 {
		t.Fatalf("权限不对: %+v", data["./opt/open-box/bin/openbox-panel"])
	}
	link, ok := data["./usr/bin/open-box"]
	if !ok || link.Typeflag != tar.TypeSymlink || link.Linkname != "/opt/open-box/openwrt/bin/open-box" {
		t.Fatalf("open-box 软链接不对: %+v", link)
	}

	// ---- apk ----
	ac := readTarGzPartial(t, art.ControlGz)
	ad := readTarGz(t, art.DataGz)
	// 整个 apk 是一份拼接的 gzip/tar 流:必须能一次解出 control 和 data 两段(control 不能提前写 tar 结束块)。
	combined := readTarGz(t, art.APK)
	for _, want := range []string{".PKGINFO", ".pre-install", "opt/open-box/meta.json", "etc/init.d/openbox", "usr/bin/open-box"} {
		if _, ok := combined[want]; !ok {
			t.Fatalf("apk 合并解包缺少 %s", want)
		}
	}
	pi := string(ac[".PKGINFO"].Body)
	for _, want := range []string{"pkgname = open-box\n", "pkgver = 1.1.501-r0\n", "arch = x86_64\n", "origin = open-box\n", "datahash = " + art.DataHash + "\n"} {
		if !strings.Contains(pi, want) {
			t.Fatalf(".PKGINFO 缺 %q:\n%s", want, pi)
		}
	}
	sum := sha256.Sum256(art.DataGz)
	if art.DataHash != hex.EncodeToString(sum[:]) {
		t.Fatal("datahash 必须等于 data gzip 流的 SHA256")
	}
	for _, name := range []string{".pre-install", ".pre-upgrade", ".post-install", ".post-upgrade", ".pre-deinstall"} {
		if _, ok := ac[name]; !ok {
			t.Fatalf("apk control 缺少 %s", name)
		}
		if ac[name].Mode != 0o755 {
			t.Fatalf("%s 权限=%o", name, ac[name].Mode)
		}
	}
	if !strings.Contains(string(ac[".pre-install"].Body), "if true; then") || !strings.Contains(string(ac[".pre-upgrade"].Body), "if false; then") {
		t.Fatal("apk pre-install/pre-upgrade 的首次清理条件不对")
	}
	for _, name := range []string{"opt/open-box/meta.json", "opt/open-box/bin/openbox-panel", "etc/init.d/openbox", "usr/bin/open-box", "www/luci-static/resources/view/openbox/main.js"} {
		if _, ok := ad[name]; !ok {
			t.Fatalf("apk data 缺少 %s", name)
		}
	}
	meta := ad["opt/open-box/meta.json"]
	if meta.PAX["APK-TOOLS.checksum.SHA1"] != sha1Hex(meta.Body) {
		t.Fatalf("普通文件 pax 校验不对: %+v", meta.PAX)
	}
	linkAPK := ad["usr/bin/open-box"]
	if linkAPK.Typeflag != tar.TypeSymlink || linkAPK.Linkname != "/opt/open-box/openwrt/bin/open-box" {
		t.Fatalf("apk symlink 不对: %+v", linkAPK)
	}
	wantLinkSum := sha1.Sum([]byte(linkAPK.Linkname))
	if linkAPK.PAX["APK-TOOLS.checksum.SHA1"] != hex.EncodeToString(wantLinkSum[:]) {
		t.Fatalf("symlink pax 校验不对: %+v", linkAPK.PAX)
	}
	longName := "opt/open-box/panel/dist/assets/" + strings.Repeat("a", 120) + ".js"
	if _, ok := ad[longName]; !ok {
		t.Fatal("长路径文件应通过 pax path 记录保留")
	}
}

func TestBuildArtifactsArm64(t *testing.T) {
	root := makeStage(t, "v1.1.502", "arm64")
	art, err := buildArtifacts(root, "v1.1.502", "arm64", time.Unix(0, 0).UTC(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if art.APKName != "open-box-v1.1.502-openwrt-arm64.apk" {
		t.Fatalf("apk 名=%s", art.APKName)
	}
	ac := readTarGzPartial(t, art.ControlGz)
	if !strings.Contains(string(ac[".PKGINFO"].Body), "arch = aarch64\n") {
		t.Fatalf("arm64 PKGINFO:\n%s", ac[".PKGINFO"].Body)
	}
	if !strings.Contains(string(ac[".pre-install"].Body), "aarch64|arm64") || !strings.Contains(string(ac[".pre-install"].Body), "openwrt-x64") {
		t.Fatal("arm64 pre-install 架构检查未渲染")
	}
	outer := readTarGz(t, art.IPK)
	ctrl := readTarGz(t, outer["./control.tar.gz"].Body)
	if !strings.Contains(string(ctrl["./postinst"].Body), "arm64 (aarch64)") {
		t.Fatal("arm64 postinst 架构检查未渲染")
	}
}

func TestBuildPayloadRejectsMissingFiles(t *testing.T) {
	root := makeStage(t, "v1.1.501", "x64")
	if err := os.Remove(filepath.Join(root, "openwrt/initd/openbox-panel")); err != nil {
		t.Fatal(err)
	}
	if _, err := buildArtifacts(root, "v1.1.501", "amd64", time.Unix(0, 0), nil); err == nil {
		t.Fatal("缺少 init 脚本应失败")
	}
}

func TestRenderedHooksShellSyntax(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("没有 sh,跳过 hook 语法检查")
	}
	root := makeStage(t, "v1.1.501", "x64")
	art, err := buildArtifacts(root, "v1.1.501", "amd64", time.Unix(0, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	outer := readTarGz(t, art.IPK)
	ctrl := readTarGz(t, outer["./control.tar.gz"].Body)
	ac := readTarGzPartial(t, art.ControlGz)
	dir := t.TempDir()
	for name, body := range map[string][]byte{
		"preinst": ctrl["./preinst"].Body, "postinst": ctrl["./postinst"].Body, "prerm": ctrl["./prerm"].Body,
		"pre-install": ac[".pre-install"].Body, "pre-upgrade": ac[".pre-upgrade"].Body,
		"post-install": ac[".post-install"].Body, "post-upgrade": ac[".post-upgrade"].Body,
		"pre-deinstall": ac[".pre-deinstall"].Body,
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, body, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(sh, "-n", p).CombinedOutput(); err != nil {
			t.Fatalf("%s 语法错误:%v\n%s", name, err, out)
		}
	}
}
