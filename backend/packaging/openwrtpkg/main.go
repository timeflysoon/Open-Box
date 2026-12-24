// Command openwrtpkg 把已经摆好的发布暂存目录打成 OpenWrt 离线安装包:
//
//	open-box-<版本>-openwrt-<x64|arm64>.ipk  (opkg / OpenWrt 24 及之前)
//	open-box-<版本>-openwrt-<x64|arm64>.apk  (apk / OpenWrt 25+)
//
// 两种包共用同一份暂存目录:全部文件装到 /opt/open-box,另外把 init 脚本、命令行软链接和
// LuCI 页面铺到系统路径。格式对齐上游 v0.1.526 Release 产物:
//   - .ipk:外层 gzip tar(debian-binary / control.tar.gz / data.tar.gz),control 含
//     control / preinst / postinst / prerm;数据条目以 ./ 开头。
//   - .apk:两个拼接的 gzip 流(control + data),control 含 .PKGINFO 和
//     .pre-install/.pre-upgrade/.post-install/.post-upgrade/.pre-deinstall;数据文件带
//     APK-TOOLS.checksum.SHA1 pax 记录,.PKGINFO 的 datahash 是 data gzip 流的 SHA256。
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed hooks/preinst.sh.tmpl hooks/postinst.sh.tmpl hooks/prerm.sh.tmpl hooks/predeinstall.sh.tmpl
var hookFS embed.FS

const (
	repoURL       = "https://github.com/timeflysoon/Open-Box"
	rootInPackage = "opt/open-box"
)

type archInfo struct {
	archCase    string // uname -m 允许值
	archLabel   string // 错误提示里的架构说明
	otherArch   string // 另一种包的后缀提示
	pkgArch     string // .PKGINFO arch
	openwrtArch string // 文件名里的 x64 / arm64
	descArch    string // 描述里的 linux-x64 / linux-arm64
}

func archOf(arch string) (archInfo, error) {
	switch arch {
	case "amd64":
		return archInfo{archCase: "x86_64|amd64", archLabel: "x64 (x86_64)", otherArch: "openwrt-arm64", pkgArch: "x86_64", openwrtArch: "x64", descArch: "x64"}, nil
	case "arm64":
		return archInfo{archCase: "aarch64|arm64", archLabel: "arm64 (aarch64)", otherArch: "openwrt-x64", pkgArch: "aarch64", openwrtArch: "arm64", descArch: "arm64"}, nil
	default:
		return archInfo{}, fmt.Errorf("不支持的架构 %q(只认 amd64 / arm64)", arch)
	}
}

type pkgEntry struct {
	Name     string // 包内目标路径(不带开头的 ./)
	Dir      bool
	Mode     int64
	Linkname string
	Src      string // 普通文件来源;为空时用 Data
	Data     []byte
	Size     int64
	SHA1     string // 文件内容 / 软链接目标的 SHA1(apk pax checksum)
}

type artifacts struct {
	IPK       []byte
	APK       []byte
	IPKName   string
	APKName   string
	DataHash  string
	ControlGz []byte
	DataGz    []byte
	Payload   []pkgEntry
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "OpenWrt 离线包打包失败:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("openwrtpkg", flag.ContinueOnError)
	root := fs.String("root", "", "暂存目录(里面已经摆好 bin/、panel/、meta.json、openwrt/ …)")
	version := fs.String("version", "", "发布版本号,如 v1.1.501")
	arch := fs.String("arch", "", "amd64 / arm64")
	out := fs.String("out", "", "输出目录")
	builtAt := fs.String("built-at", "", "构建时间(RFC3339),默认现在(UTC)")
	modesFile := fs.String("modes", "", "权限表(每行「<八进制权限> <路径>」),不给就按内置规则")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *root == "" || *version == "" || *arch == "" || *out == "" {
		return fmt.Errorf("必须给 -root / -version / -arch / -out")
	}
	when := time.Now().UTC().Truncate(time.Second)
	if *builtAt != "" {
		t, err := time.Parse(time.RFC3339, *builtAt)
		if err != nil {
			return fmt.Errorf("-built-at 不是 RFC3339:%w", err)
		}
		when = t.UTC()
	}
	var modes map[string]string
	if *modesFile != "" {
		var err error
		modes, err = readModes(*modesFile)
		if err != nil {
			return err
		}
	}
	art, err := buildArtifacts(*root, *version, *arch, when, modes)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	ipkPath := filepath.Join(*out, art.IPKName)
	apkPath := filepath.Join(*out, art.APKName)
	if err := os.WriteFile(ipkPath, art.IPK, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(apkPath, art.APK, 0o644); err != nil {
		return err
	}
	if err := writeSidecar(ipkPath); err != nil {
		return err
	}
	if err := writeSidecar(apkPath); err != nil {
		return err
	}
	fmt.Printf("OpenWrt 离线包完成:%s(%d 字节) / %s(%d 字节)\n", ipkPath, len(art.IPK), apkPath, len(art.APK))
	return nil
}

func writeSidecar(path string) error {
	sum, err := fileSHA256(path)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	return os.WriteFile(path+".sha256", []byte(sum+"  "+name+"\n"), 0o644)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha1Hex(data []byte) string {
	s := sha1.Sum(data)
	return hex.EncodeToString(s[:])
}

func fileSHA1(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readModes(name string) (map[string]string, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("读不到权限表 %s:%w", name, err)
	}
	table := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s 第 %d 行格式不对:%q", name, i+1, line)
		}
		table[fields[1]] = fields[0]
	}
	return table, nil
}

func parseMode(s string) (int64, error) {
	var n uint32
	if _, err := fmt.Sscanf(s, "%o", &n); err != nil {
		return 0, err
	}
	if n > 0o777 {
		return 0, fmt.Errorf("权限位超出 0777:%q", s)
	}
	return int64(n), nil
}

func defaultMode(rel string) int64 {
	switch {
	case rel == "bin/core-build.json":
		return 0o644
	case strings.HasPrefix(rel, "bin/"),
		strings.HasPrefix(rel, "openwrt/initd/"),
		strings.HasPrefix(rel, "openwrt/bin/"),
		strings.HasPrefix(rel, "debian/bin/"),
		strings.HasSuffix(rel, ".sh"):
		return 0o755
	default:
		return 0o644
	}
}

func stageMode(rel string, modes map[string]string) (int64, error) {
	if modes != nil {
		if s, ok := modes[rel]; ok {
			return parseMode(s)
		}
	}
	return defaultMode(rel), nil
}

func buildPayload(root, arch string, modes map[string]string) ([]pkgEntry, int64, error) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, 0, fmt.Errorf("暂存目录不存在:%s", root)
	}
	entries := map[string]pkgEntry{}
	put := func(e pkgEntry) error {
		if e.Name == "" {
			return fmt.Errorf("包内路径为空")
		}
		if old, ok := entries[e.Name]; ok {
			if old.Dir == e.Dir && old.Mode == e.Mode && old.Linkname == e.Linkname && old.Src == e.Src && bytes.Equal(old.Data, e.Data) {
				return nil
			}
			return fmt.Errorf("包内路径重复:%s", e.Name)
		}
		entries[e.Name] = e
		return nil
	}
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		target := rootInPackage + "/" + rel
		if d.IsDir() {
			return put(pkgEntry{Name: target, Dir: true, Mode: 0o755})
		}
		inf, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return put(pkgEntry{Name: target, Mode: 0o777, Linkname: link, SHA1: sha1Hex([]byte(link))})
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("暂存目录里有不支持的文件类型:%s", rel)
		}
		mode, err := stageMode(rel, modes)
		if err != nil {
			return fmt.Errorf("%s 的权限不对:%w", rel, err)
		}
		sum, err := fileSHA1(p)
		if err != nil {
			return err
		}
		return put(pkgEntry{Name: target, Mode: mode, Src: p, Size: inf.Size(), SHA1: sum})
	}); err != nil {
		return nil, 0, err
	}
	for _, rel := range []string{"meta.json", "bin/openbox-panel", "openwrt/initd/openbox", "openwrt/initd/openbox-panel", "openwrt/bin/open-box", "update.sh", "uninstall.sh"} {
		if _, ok := entries[rootInPackage+"/"+rel]; !ok {
			return nil, 0, fmt.Errorf("暂存目录缺少 %s", rel)
		}
	}
	addMapped := func(stageRel, target string, mode int64) error {
		src, ok := entries[rootInPackage+"/"+stageRel]
		if !ok {
			return fmt.Errorf("暂存目录缺少 %s(打包需要)", stageRel)
		}
		cp := src
		cp.Name = target
		cp.Mode = mode
		return put(cp)
	}
	if err := addMapped("openwrt/initd/openbox", "etc/init.d/openbox", 0o755); err != nil {
		return nil, 0, err
	}
	if err := addMapped("openwrt/initd/openbox-panel", "etc/init.d/openbox-panel", 0o755); err != nil {
		return nil, 0, err
	}
	if err := addMapped("openwrt/luci/root/usr/share/luci/menu.d/luci-app-openbox.json", "usr/share/luci/menu.d/luci-app-openbox.json", 0o644); err != nil {
		return nil, 0, err
	}
	if err := addMapped("openwrt/luci/root/usr/share/rpcd/acl.d/luci-app-openbox.json", "usr/share/rpcd/acl.d/luci-app-openbox.json", 0o644); err != nil {
		return nil, 0, err
	}
	viewDir := filepath.Join(root, "openwrt", "luci", "htdocs", "luci-static", "resources", "view", "openbox")
	viewFiles, err := os.ReadDir(viewDir)
	if err != nil {
		return nil, 0, fmt.Errorf("读不到 LuCI 视图目录 %s:%w", viewDir, err)
	}
	viewCount := 0
	for _, vf := range viewFiles {
		if vf.IsDir() {
			continue
		}
		stageRel := "openwrt/luci/htdocs/luci-static/resources/view/openbox/" + vf.Name()
		if err := addMapped(stageRel, "www/luci-static/resources/view/openbox/"+vf.Name(), 0o644); err != nil {
			return nil, 0, err
		}
		viewCount++
	}
	if viewCount == 0 {
		return nil, 0, fmt.Errorf("LuCI 视图目录为空:%s", viewDir)
	}
	linkTarget := "/opt/open-box/openwrt/bin/open-box"
	if err := put(pkgEntry{Name: "usr/bin/open-box", Mode: 0o777, Linkname: linkTarget, SHA1: sha1Hex([]byte(linkTarget))}); err != nil {
		return nil, 0, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	for _, name := range names {
		parts := strings.Split(name, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if _, ok := entries[dir]; !ok {
				entries[dir] = pkgEntry{Name: dir, Dir: true, Mode: 0o755}
			}
		}
	}
	out := make([]pkgEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	var total int64
	for _, e := range out {
		if !e.Dir && e.Linkname == "" {
			total += e.Size
		}
	}
	return out, total, nil
}

func renderHook(name string, ai archInfo, freshCond string) ([]byte, error) {
	raw, err := hookFS.ReadFile("hooks/" + name)
	if err != nil {
		return nil, err
	}
	s := string(raw)
	s = strings.ReplaceAll(s, "@@ARCH_CASE@@", ai.archCase)
	s = strings.ReplaceAll(s, "@@ARCH_LABEL@@", ai.archLabel)
	s = strings.ReplaceAll(s, "@@OTHER_ARCH@@", ai.otherArch)
	if freshCond != "" {
		s = strings.ReplaceAll(s, "@@FRESH_CLEANUP_COND@@", freshCond)
	}
	if strings.Contains(s, "@@") {
		return nil, fmt.Errorf("hook %s 还有未替换的占位符", name)
	}
	return []byte(s), nil
}

func tarGzBytes(entries []pkgEntry, prefix string, apkPax bool, builtAt time.Time) ([]byte, error) {
	return tarGz(entries, prefix, apkPax, builtAt, true)
}

// tarGzPartial 生成不带 tar 结束零块的 gzip 流,给 APK 的 control 段用:APK 的 control 与
// data 是同一份 tar 流被切成两段 gzip,control 段不能提前写结束块,否则解包器会在这里停下,
// 看不到后面的 data 文件。
func tarGzPartial(entries []pkgEntry, prefix string, apkPax bool, builtAt time.Time) ([]byte, error) {
	return tarGz(entries, prefix, apkPax, builtAt, false)
}

func tarGz(entries []pkgEntry, prefix string, apkPax bool, builtAt time.Time, closeTar bool) ([]byte, error) {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gz.Header.ModTime = builtAt.UTC()
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		name := prefix + e.Name
		if e.Dir && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		hdr := &tar.Header{
			Name: name, Mode: e.Mode, ModTime: builtAt.UTC(),
			Uid: 0, Gid: 0, Uname: "root", Gname: "root", Format: tar.FormatPAX,
		}
		switch {
		case e.Dir:
			hdr.Typeflag = tar.TypeDir
		case e.Linkname != "":
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.Linkname
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = e.Size
			if len(e.Data) > 0 {
				hdr.Size = int64(len(e.Data))
			}
		}
		if apkPax && (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeSymlink) {
			hdr.PAXRecords = map[string]string{"APK-TOOLS.checksum.SHA1": e.SHA1}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, fmt.Errorf("写 tar 头 %s:%w", e.Name, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if len(e.Data) > 0 || e.Src == "" {
			if _, err := tw.Write(e.Data); err != nil {
				return nil, err
			}
			continue
		}
		f, err := os.Open(e.Src)
		if err != nil {
			return nil, err
		}
		n, cerr := io.Copy(tw, f)
		_ = f.Close()
		if cerr != nil {
			return nil, cerr
		}
		if n != hdr.Size {
			return nil, fmt.Errorf("%s 写入长度不符:%d != %d", e.Name, n, hdr.Size)
		}
	}
	if closeTar {
		if err := tw.Close(); err != nil {
			return nil, err
		}
	} else if err := tw.Flush(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildArtifacts(root, version, arch string, builtAt time.Time, modes map[string]string) (*artifacts, error) {
	ai, err := archOf(arch)
	if err != nil {
		return nil, err
	}
	payload, totalSize, err := buildPayload(root, arch, modes)
	if err != nil {
		return nil, err
	}
	verNoV := strings.TrimPrefix(version, "v")
	if verNoV == "" {
		return nil, fmt.Errorf("版本号为空")
	}
	preinstIPK, err := renderHook("preinst.sh.tmpl", ai, `if [ "${1:-}" = "install" ]; then`)
	if err != nil {
		return nil, err
	}
	preinstAPK, err := renderHook("preinst.sh.tmpl", ai, "if true; then")
	if err != nil {
		return nil, err
	}
	preupgradeAPK, err := renderHook("preinst.sh.tmpl", ai, "if false; then")
	if err != nil {
		return nil, err
	}
	postinst, err := renderHook("postinst.sh.tmpl", ai, "")
	if err != nil {
		return nil, err
	}
	prerm, err := renderHook("prerm.sh.tmpl", ai, "")
	if err != nil {
		return nil, err
	}
	predeinstall, err := renderHook("predeinstall.sh.tmpl", ai, "")
	if err != nil {
		return nil, err
	}
	desc := fmt.Sprintf("Open-Box transparent proxy router suite (linux-%s, built-in sing-box and mihomo)", ai.descArch)

	// ---------- .ipk ----------
	controlText := fmt.Sprintf("Package: open-box\nVersion: %s\nArchitecture: all\nSection: net\nMaintainer: Open-Box\nURL: %s\nInstalled-Size: %d\nDescription: %s\n", verNoV, repoURL, totalSize, desc)
	controlEntries := []pkgEntry{
		{Name: "control", Mode: 0o644, Data: []byte(controlText), Size: int64(len(controlText))},
		{Name: "preinst", Mode: 0o755, Data: preinstIPK, Size: int64(len(preinstIPK))},
		{Name: "postinst", Mode: 0o755, Data: postinst, Size: int64(len(postinst))},
		{Name: "prerm", Mode: 0o755, Data: prerm, Size: int64(len(prerm))},
	}
	controlTarGz, err := tarGzBytes(controlEntries, "./", false, builtAt)
	if err != nil {
		return nil, fmt.Errorf("打 control.tar.gz 失败:%w", err)
	}
	dataTarGzIPK, err := tarGzBytes(payload, "./", false, builtAt)
	if err != nil {
		return nil, fmt.Errorf("打 data.tar.gz 失败:%w", err)
	}
	outerEntries := []pkgEntry{
		{Name: "./debian-binary", Mode: 0o644, Data: []byte("2.0\n"), Size: 4},
		{Name: "./control.tar.gz", Mode: 0o644, Data: controlTarGz, Size: int64(len(controlTarGz))},
		{Name: "./data.tar.gz", Mode: 0o644, Data: dataTarGzIPK, Size: int64(len(dataTarGzIPK))},
	}
	ipkBytes, err := tarGzBytes(outerEntries, "", false, builtAt)
	if err != nil {
		return nil, fmt.Errorf("打 .ipk 失败:%w", err)
	}

	// ---------- .apk ----------
	dataGz, err := tarGzBytes(payload, "", true, builtAt)
	if err != nil {
		return nil, fmt.Errorf("打 apk data 失败:%w", err)
	}
	dataSum := sha256.Sum256(dataGz)
	dataHash := hex.EncodeToString(dataSum[:])
	pkgInfo := fmt.Sprintf("pkgname = open-box\npkgver = %s-r0\npkgdesc = %s\nurl = %s\nsize = %d\narch = %s\norigin = open-box\ndatahash = %s\n",
		verNoV, desc, repoURL, totalSize, ai.pkgArch, dataHash)
	apkControlEntries := []pkgEntry{
		{Name: ".PKGINFO", Mode: 0o644, Data: []byte(pkgInfo), Size: int64(len(pkgInfo))},
		{Name: ".pre-install", Mode: 0o755, Data: preinstAPK, Size: int64(len(preinstAPK))},
		{Name: ".pre-upgrade", Mode: 0o755, Data: preupgradeAPK, Size: int64(len(preupgradeAPK))},
		{Name: ".post-install", Mode: 0o755, Data: postinst, Size: int64(len(postinst))},
		{Name: ".post-upgrade", Mode: 0o755, Data: postinst, Size: int64(len(postinst))},
		{Name: ".pre-deinstall", Mode: 0o755, Data: predeinstall, Size: int64(len(predeinstall))},
	}
	controlGz, err := tarGzPartial(apkControlEntries, "", false, builtAt)
	if err != nil {
		return nil, fmt.Errorf("打 apk control 失败:%w", err)
	}
	apkBytes := append(append([]byte{}, controlGz...), dataGz...)

	base := fmt.Sprintf("open-box-%s-openwrt-%s", version, ai.openwrtArch)
	return &artifacts{
		IPK: ipkBytes, APK: apkBytes,
		IPKName: base + ".ipk", APKName: base + ".apk",
		DataHash: dataHash, ControlGz: controlGz, DataGz: dataGz, Payload: payload,
	}, nil
}
