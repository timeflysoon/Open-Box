package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/release"
)

// componentsFile 是上游发布的 <版本>-components.json 的结构(schema 2)。
//
// scripts/update.sh(526 原文)的组件升级路径会调:
//
//	openbox-panel component-update plan   <components.json> <安装根> [架构] [期望版本]
//	openbox-panel component-update verify <components.json> <暂存目录> [架构] [期望版本]
//
// plan 按输出决定每个组件「沿用本机」还是「下载清单里的 asset」;verify 在组件都下载/解包
// 到暂存目录之后、替换现有安装之前核对暂存目录与清单是否一致。两者都只读,不改任何文件。
type componentsFile struct {
	Schema     int                     `json:"schema"`
	Version    string                  `json:"version"`
	Arch       string                  `json:"arch"`
	Components map[string]componentRef `json:"components"`
}

// componentRef 是一个可独立更新的组件(app / kernel / kernel-mihomo / geo)。
//   - app/kernel/kernel-mihomo:files 是「相对路径 → sha256」,用来判本机那份是否已是这个版本;
//   - geo:没有 files,清单给 manifestSha256(geodata/manifest.json 的哈希)与
//     archiveSha256(geodata/geodata.tar.gz 的哈希),二者都在暂存目录的
//     panel/server/resources/geodata/ 下。
type componentRef struct {
	Version        string            `json:"version"`
	Asset          string            `json:"asset"`
	SHA256         string            `json:"sha256"`
	Size           flexSize          `json:"size"`
	Files          map[string]string `json:"files"`
	ManifestSHA256 string            `json:"manifestSha256"`
	ArchiveSHA256  string            `json:"archiveSha256"`
}

// flexSize 是组件的 size 字段。526 的清单里它写数字;我们的发布把 size 写成字符串——
// 旧版(只有 plan、没有 verify 的 v1.1.501–581)把 size 当 int64 解析,遇到字符串会
// json.Unmarshal 失败 rc=1,update.sh 的 `component-update plan ... || return 1` 静默退回
// 整包升级(方案 A:不改 update.sh)。新版这里两种都收。
type flexSize int64

func (s *flexSize) UnmarshalJSON(b []byte) error {
	t := strings.Trim(strings.TrimSpace(string(b)), "\"")
	if t == "" || t == "null" {
		*s = 0
		return nil
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return err
	}
	*s = flexSize(n)
	return nil
}

// geoRelDir 是随包规则库在安装根 / 暂存目录里的相对位置。
const geoRelDir = "panel/server/resources/geodata"

const componentUsage = "用法: openbox-panel component-update <plan|verify> <components.json> <安装根> [架构] [期望版本]"

var (
	sha256Re    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	geoVerRe    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	assetNameRe = regexp.MustCompile(`^open-box-.+-linux-(x64|arm64)-(app|kernel|kernel-mihomo|geo)\.tar\.gz$`)
)

// runComponentUpdate 实现 `openbox-panel component-update <plan|verify> …`。
// 退出码与 526 实测一致:成功 0(verify 成功不打印任何东西),清单/校验失败 1,用法错 2。
func runComponentUpdate(args []string) int {
	if len(args) < 1 || (args[0] != "plan" && args[0] != "verify") {
		fmt.Fprintln(os.Stderr, componentUsage)
		return 2
	}
	mode, rest := args[0], args[1:]
	if len(rest) < 2 {
		fmt.Fprintln(os.Stderr, componentUsage)
		return 2
	}
	listPath, root := rest[0], rest[1]
	arch, expected := "", ""
	if len(rest) >= 3 {
		arch = rest[2]
	}
	if len(rest) >= 4 {
		expected = rest[3]
	}

	cf, err := loadComponents(listPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := checkManifest(cf, arch, expected); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if mode == "plan" {
		return runComponentPlan(cf, root)
	}
	return runComponentVerify(cf, root)
}

func loadComponents(listPath string) (*componentsFile, error) {
	raw, err := os.ReadFile(listPath)
	if err != nil {
		return nil, fmt.Errorf("读不到组件清单: %v", err)
	}
	var cf componentsFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return nil, fmt.Errorf("组件清单解析失败: %v", err)
	}
	return &cf, nil
}

// componentNames 是清单里出现的组件名,按 526 实测的输出顺序:app、kernel、kernel-mihomo、geo,
// 其余(不认识的)按字母排在后面。
func componentNames(cf *componentsFile) []string {
	var names []string
	seen := map[string]bool{}
	for _, n := range []string{"app", "kernel", "kernel-mihomo", "geo"} {
		if _, ok := cf.Components[n]; ok {
			names = append(names, n)
			seen[n] = true
		}
	}
	var rest []string
	for n := range cf.Components {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	return append(names, rest...)
}

// checkManifest 校验清单本身:版本/架构是否适用、每个组件字段是否合法。
// 消息沿用 526 真机实测的写法(update.sh 把它打到 stderr)。
func checkManifest(cf *componentsFile, arch, expected string) error {
	if cf.Version == "" || cf.Arch == "" {
		return errors.New("组件清单版本或架构不匹配")
	}
	if arch != "" && !archMatches(cf.Arch, arch) {
		return errors.New("组件清单版本或架构不匹配")
	}
	if expected != "" && expected != cf.Version {
		return errors.New("组件清单版本或架构不匹配")
	}
	for _, name := range componentNames(cf) {
		c := cf.Components[name]
		if err := checkComponentRef(cf, name, c); err != nil {
			return err
		}
	}
	return nil
}

func checkComponentRef(cf *componentsFile, name string, c componentRef) error {
	switch name {
	case "app", "kernel", "kernel-mihomo", "geo":
	default:
		return fmt.Errorf("组件清单不合法: %s", name)
	}
	if strings.TrimSpace(c.Version) == "" || strings.TrimSpace(c.Asset) == "" || !sha256Re.MatchString(c.SHA256) || c.Size < 0 {
		return fmt.Errorf("组件清单不合法: %s", name)
	}
	// 资产名要能看出是哪个版本/架构/组件:open-box-<版本>-linux-<arch>-<组件>.tar.gz
	// (526 实测:改名、换架构、换组件名都会被判不合法)
	if !assetNameRe.MatchString(c.Asset) || !strings.Contains(c.Asset, "-linux-"+cf.Arch+"-"+name+".tar.gz") {
		return fmt.Errorf("组件清单不合法: %s", name)
	}
	if name == "app" && c.Version != cf.Version {
		return errors.New("程序版本不匹配")
	}
	if name == "geo" {
		if !geoVerRe.MatchString(c.Version) || !sha256Re.MatchString(c.ManifestSHA256) || !sha256Re.MatchString(c.ArchiveSHA256) {
			return errors.New("Geo 清单不合法")
		}
	}
	for rel, sha := range c.Files {
		if rel == "" || strings.Contains(rel, "..") || !sha256Re.MatchString(sha) {
			return fmt.Errorf("组件文件清单不合法: %s", name)
		}
	}
	return nil
}

// runComponentPlan 输出 update.sh 读的组件计划,每行(制表符分隔):
//
//	<组件名> <动作> <资产名> <sha256> <大小>
//
// 动作只有 reuse / download 两种。与 526 实测一致:
//   - app 恒为 download(update.sh 的 reuse 分支只认 kernel / kernel-mihomo / geo,
//     给 app 回 reuse 会走到 `*) die "无法复用程序组件:app"`);
//   - kernel / kernel-mihomo:清单列的每个文件在本机都在且 sha256 一致 → reuse;
//   - geo:本机 panel/server/resources/geodata/manifest.json 与 geodata.tar.gz 的 sha256
//     分别等于清单的 manifestSha256 / archiveSha256 → reuse。
func runComponentPlan(cf *componentsFile, root string) int {
	for _, name := range componentNames(cf) {
		c := cf.Components[name]
		action := "download"
		switch name {
		case "kernel", "kernel-mihomo":
			if componentUpToDate(root, c) {
				action = "reuse"
			}
		case "geo":
			if geoUpToDate(root, c) {
				action = "reuse"
			}
		}
		fmt.Printf("%s\t%s\t%s\t%s\t%d\n", name, action, c.Asset, c.SHA256, c.Size)
	}
	return 0
}

// geoUpToDate:本机随包规则库的两个清单文件与清单里 geo 组件的哈希一致。
func geoUpToDate(root string, c componentRef) bool {
	if c.ManifestSHA256 == "" || c.ArchiveSHA256 == "" {
		return false
	}
	got, err := fileSHA256(filepath.Join(root, filepath.FromSlash(geoRelDir), "manifest.json"))
	if err != nil || !strings.EqualFold(got, c.ManifestSHA256) {
		return false
	}
	got, err = fileSHA256(filepath.Join(root, filepath.FromSlash(geoRelDir), "geodata.tar.gz"))
	if err != nil || !strings.EqualFold(got, c.ArchiveSHA256) {
		return false
	}
	return true
}

// runComponentVerify 核对暂存目录(STAGE_DIR:各组件已下载/解包、还没替换现有安装)与清单:
//  1. meta.json 在,且 version/arch 与清单一致;
//  2. 有 geo 组件时 meta.json 的 geoVersion 等于清单里 geo.version;
//  3. 逐组件核对:app/kernel/kernel-mihomo 按 files 逐文件比 sha256(二进制还要有执行位、
//     是 ELF);geo 比 geodata/manifest.json 与 geodata/geodata.tar.gz 的 sha256。
//
// 全部通过返回 0 且不打印;任何一项不过把原因打到 stderr 返回 1。只读,不改暂存目录与
// 现有安装——失败时 update.sh 看到非 0 就 die「组合后的安装包校验失败,现有安装未改动」。
func runComponentVerify(cf *componentsFile, root string) int {
	fail := func(msg string) int {
		fmt.Fprintln(os.Stderr, msg)
		return 1
	}
	meta, err := readVerifyMeta(root)
	if err != nil {
		return fail(err.Error())
	}
	if meta.Version != cf.Version || (meta.Arch != "" && cf.Arch != "" && !archMatches(meta.Arch, cf.Arch)) {
		return fail("安装包元数据与组件清单不匹配")
	}
	if geo, ok := cf.Components["geo"]; ok && meta.GeoVersion != geo.Version {
		return fail("安装包 Geo 元数据与组件清单不匹配")
	}
	// 526 实测:进逐组件核对之前先看 mihomo 内核在不在、能不能执行(是 ELF 才算可执行),
	// 缺/没执行位/不是 ELF 都单独报这一句。
	if _, ok := cf.Components["kernel-mihomo"]; ok {
		if !executableELF(filepath.Join(root, "bin", "mihomo")) {
			return fail("安装包缺少可执行的 mihomo 内核")
		}
	}
	for _, name := range componentNames(cf) {
		c := cf.Components[name]
		if err := verifyComponent(root, name, c); err != nil {
			return fail(err.Error())
		}
	}
	return 0
}

// readVerifyMeta 读暂存目录的 meta.json(版本、架构、geoVersion)。
func readVerifyMeta(root string) (release.Meta, error) {
	raw, err := os.ReadFile(filepath.Join(root, release.MetaName))
	if err != nil {
		return release.Meta{}, errors.New("缺少 meta.json")
	}
	var m release.Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return release.Meta{}, errors.New("安装包元数据与组件清单不匹配")
	}
	return m, nil
}

func verifyComponent(root, name string, c componentRef) error {
	if name == "geo" {
		dir := filepath.Join(root, filepath.FromSlash(geoRelDir))
		if got, err := fileSHA256(filepath.Join(dir, "manifest.json")); err != nil || !strings.EqualFold(got, c.ManifestSHA256) {
			return fmt.Errorf("组件校验失败: geo")
		}
		if got, err := fileSHA256(filepath.Join(dir, "geodata.tar.gz")); err != nil || !strings.EqualFold(got, c.ArchiveSHA256) {
			return fmt.Errorf("组件校验失败: geo")
		}
		return nil
	}
	rels := make([]string, 0, len(c.Files))
	for rel := range c.Files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		want := c.Files[rel]
		p := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			// 缺 mihomo 内核时 526 单独给一句话(老安装可能本来就没装 mihomo)
			if name == "kernel-mihomo" && rel == "bin/mihomo" {
				return errors.New("安装包缺少可执行的 mihomo 内核")
			}
			return verifyFail(name, rel)
		}
		if strings.HasPrefix(rel, "bin/") {
			// Windows 上 Go 的 FileMode 不带权限位(写文件时也不保留),只在类 Unix 上判执行位
			if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
				return fmt.Errorf("二进制文件无执行权限: %s", p)
			}
			if err := checkELF(p); err != nil {
				return fmt.Errorf("ELF 头部不完整: %s", p)
			}
		}
		got, err := fileSHA256(p)
		if err != nil || !strings.EqualFold(got, want) {
			return verifyFail(name, rel)
		}
	}
	return nil
}

// verifyFail 拼「组件校验失败」那句:526 实测 app 的失败带文件名(只有 bin/openbox-panel 一项),
// kernel / kernel-mihomo 只报组件名。
func verifyFail(name, rel string) error {
	if name == "app" {
		return fmt.Errorf("组件校验失败: %s (%s)", name, rel)
	}
	return fmt.Errorf("组件校验失败: %s", name)
}

// executableELF:文件存在、是普通文件、(类 Unix 上)有执行位、且是 ELF。
func executableELF(p string) bool {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
		return false
	}
	return checkELF(p) == nil
}

// checkELF 看文件头:至少 64 字节(ELF64 头)且以 \x7fELF 开头。只做这一层形状检查,
// 与 526 实测的「ELF 头部不完整」一致,不解析段表。
func checkELF(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	var h [64]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return err
	}
	if !bytes.HasPrefix(h[:], []byte{0x7f, 'E', 'L', 'F'}) {
		return errors.New("not elf")
	}
	return nil
}

// archMatches:上游清单里写 x64 / arm64,本程序内部用 amd64 / arm64。
func archMatches(manifestArch, hostArch string) bool {
	norm := func(s string) string {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "x64", "x86_64", "amd64":
			return "amd64"
		case "arm64", "aarch64":
			return "arm64"
		}
		return strings.ToLower(strings.TrimSpace(s))
	}
	return norm(manifestArch) == norm(hostArch)
}

// componentUpToDate:清单里列的每个文件在本机都存在且 sha256 一致。
// 只比清单写了的文件——没写的不猜(比如 geo 组件列的是归档而非单文件)。
func componentUpToDate(root string, c componentRef) bool {
	if len(c.Files) == 0 {
		return false
	}
	for rel, want := range c.Files {
		// 清单里的路径是 Unix 写法,统一用 path 而不是 filepath 拼
		p := filepath.Join(root, filepath.FromSlash(path.Clean("/"+rel)))
		got, err := fileSHA256(p)
		if err != nil {
			return false
		}
		if !strings.EqualFold(got, want) {
			return false
		}
	}
	return true
}

// fileSHA256 算一个文件的 sha256(小写十六进制)。
func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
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
