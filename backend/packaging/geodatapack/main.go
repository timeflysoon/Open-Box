// Command geodatapack 把 build-geodata.sh 编出来的规则库目录打成可独立发布的归档。
//
// 用法(在 backend/ 下):
//
//	go run ./packaging/geodatapack -dir <build-geodata 输出目录> -out <输出目录> \
//	    [-date 2026-12-22] [-built-at <RFC3339>]
//
// 版本号 / 清单 / 份数与整包发布同一口径(见 backend/internal/release 与 build-package.sh):
//   - version 取自 <dir>/REF(上游 sing 分支的 40 位提交号),不另外编号;
//   - date 是 UTC 年月日(与 build-package.sh 的 -geodata-date "$(date -u +%Y-%m-%d)" 一致);
//   - counts 由 release.CountGeoFiles 数 *.srs 得到;geodata.json 用 release.WriteGeoData 写。
//
// 产物:
//   - <out>/geodata-<提交号>.tar.gz        顶层目录 panel/server/resources/geodata/:*.srs + geodata.json + LICENSE(有才带),
//     与安装包里的 panel/server/resources/geodata/ 目录同构,解到安装根即落到那里(与上游 526 的布局一致);
//   - <out>/geodata-<提交号>.tar.gz.sha256  "<64 位 sha256>  geodata-<提交号>.tar.gz",
//     与固定 Release 上内核源码包的 .sha256 同一格式。
//
// 归档里的文件按名字排序(geodata.json 排最前)、时间固定为构建时间,同一份输入打出来的包一致。
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/release"
)

const (
	// topDir 是归档里的顶层目录名:与安装包里的 panel/server/resources/geodata 同路径,
	// `tar -xzf … -C <安装根>` 直接落到那里。
	topDir = "panel/server/resources/geodata"
	// refName 是 build-geodata.sh 写下的上游提交号文件。
	refName = "REF"
	// srsMagic 是二进制规则集的文件头(见 sing-box common/srs / build-geodata.sh 的自检)。
	srsMagic = "SRS"
	// maxGeoDataBytes 是读 geodata.json 的上限(与 release 的 manifest 上限同量级,实际只有几百字节)。
	maxGeoDataBytes = 1 << 20
)

var refRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "geodatapack:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fl := flag.NewFlagSet("geodatapack", flag.ContinueOnError)
	dir := fl.String("dir", "", "build-geodata.sh 的输出目录(含 *.srs 与 REF)")
	out := fl.String("out", "", "输出目录(放 geodata-<提交号>.tar.gz 与 .tar.gz.sha256)")
	date := fl.String("date", "", "geodata.json 的 date,YYYY-MM-DD;默认今天(UTC)")
	builtAt := fl.String("built-at", "", "归档内文件时间(RFC3339);默认现在(UTC)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *out == "" {
		return errors.New("必须给 -dir 与 -out")
	}
	when := time.Now().UTC().Truncate(time.Second)
	if *builtAt != "" {
		t, err := time.Parse(time.RFC3339, *builtAt)
		if err != nil {
			return fmt.Errorf("-built-at 不是 RFC3339:%w", err)
		}
		when = t.UTC()
	}
	day := *date
	if day == "" {
		day = time.Now().UTC().Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return fmt.Errorf("-date 不是 YYYY-MM-DD:%q", day)
	}
	version, err := readRef(*dir)
	if err != nil {
		return err
	}
	archive, sum, counts, err := build(*dir, *out, version, day, when)
	if err != nil {
		return err
	}
	fmt.Printf("规则库归档:%s\n  sha256:%s\n  版本:%s 日期:%s(geosite %d 份 / geoip %d 份)\n",
		archive, sum, version, day, counts.Geosite, counts.Geoip)
	return nil
}

// readRef 读 build-geodata.sh 写下的上游提交号(整包发布也是拿这个当 geodata 版本)。
func readRef(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, refName))
	if err != nil {
		return "", fmt.Errorf("读不到 %s(应是 build-geodata.sh 的输出目录):%w", filepath.Join(dir, refName), err)
	}
	ref := strings.TrimSpace(string(b))
	if !refRe.MatchString(ref) {
		return "", fmt.Errorf("%s 不是 40 位小写十六进制提交号:%q", filepath.Join(dir, refName), ref)
	}
	return ref, nil
}

// build 生成归档并写 .sha256。返回归档的完整路径、归档的 sha256 与份数。
func build(srcDir, outDir, version, day string, when time.Time) (archivePath, sum string, counts release.GeoCounts, err error) {
	srcDir, err = filepath.Abs(srcDir)
	if err != nil {
		return "", "", counts, err
	}
	counts, err = release.CountGeoFiles(srcDir)
	if err != nil {
		return "", "", counts, fmt.Errorf("读规则库目录失败:%w", err)
	}
	if counts.Geosite == 0 && counts.Geoip == 0 {
		return "", "", counts, fmt.Errorf("%s 里没有 .srs", srcDir)
	}
	names, err := srsFiles(srcDir)
	if err != nil {
		return "", "", counts, err
	}
	if len(names) != counts.Geosite+counts.Geoip {
		return "", "", counts, fmt.Errorf("规则集文件数 %d 与份数统计对不上(geosite %d + geoip %d)",
			len(names), counts.Geosite, counts.Geoip)
	}

	tmp, err := os.MkdirTemp("", "geodatapack-")
	if err != nil {
		return "", "", counts, fmt.Errorf("建暂存目录失败:%w", err)
	}
	defer os.RemoveAll(tmp)

	// 暂存目录只收与安装包 geodata/ 相同的东西:*.srs、LICENSE(有才带)与 geodata.json。
	// build-geodata.sh 的 REF / COUNTS 不进归档(整包里也是打包阶段写进 geodata.json 后就不带它们)。
	stage := filepath.Join(tmp, topDir)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", "", counts, err
	}
	for _, name := range names {
		if err := copyFile(filepath.Join(srcDir, name), filepath.Join(stage, name)); err != nil {
			return "", "", counts, fmt.Errorf("复制 %s 失败:%w", name, err)
		}
	}
	if lic := filepath.Join(srcDir, "LICENSE"); isRegularFile(lic) {
		if err := copyFile(lic, filepath.Join(stage, "LICENSE")); err != nil {
			return "", "", counts, fmt.Errorf("复制 LICENSE 失败:%w", err)
		}
	}
	g := release.GeoData{Version: version, Date: day, Counts: counts}
	if err := release.WriteGeoData(stage, g); err != nil {
		return "", "", counts, fmt.Errorf("写 %s 失败:%w", release.GeoDataName, err)
	}
	// 回读一遍,确认写出来的清单过得了整包同一个解析函数
	raw, err := os.ReadFile(filepath.Join(stage, release.GeoDataName))
	if err != nil {
		return "", "", counts, err
	}
	if _, err := release.ParseGeoData(bytes.NewReader(raw)); err != nil {
		return "", "", counts, err
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", counts, fmt.Errorf("建输出目录失败:%w", err)
	}
	outDir, err = filepath.Abs(outDir)
	if err != nil {
		return "", "", counts, err
	}
	base := fmt.Sprintf("geodata-%s.tar.gz", version)
	archivePath = filepath.Join(outDir, base)
	tmpArchive := archivePath + ".tmp"
	_ = os.Remove(tmpArchive)
	if err := writeArchive(tmpArchive, stage, when); err != nil {
		_ = os.Remove(tmpArchive)
		return "", "", counts, fmt.Errorf("打归档失败:%w", err)
	}
	// 先自检归档再改名成正式文件,失败不留半成品
	if err := verifyArchive(tmpArchive, version, day, counts); err != nil {
		_ = os.Remove(tmpArchive)
		return "", "", counts, fmt.Errorf("归档自检失败:%w", err)
	}
	if err := os.Rename(tmpArchive, archivePath); err != nil {
		_ = os.Remove(tmpArchive)
		return "", "", counts, fmt.Errorf("归档落盘失败:%w", err)
	}
	if sum, err = release.FileSHA256(archivePath); err != nil {
		return "", "", counts, fmt.Errorf("算归档 sha256 失败:%w", err)
	}
	// .sha256 与固定 Release 上内核源码包同一格式:"<sha256>  <资产名>\n"
	sf, err := os.Create(archivePath + ".sha256")
	if err != nil {
		return "", "", counts, fmt.Errorf("写 .sha256 失败:%w", err)
	}
	if werr := release.WriteSums(sf, release.Sums{base: sum}); werr != nil {
		sf.Close()
		return "", "", counts, fmt.Errorf("写 .sha256 失败:%w", werr)
	}
	if err := sf.Close(); err != nil {
		return "", "", counts, fmt.Errorf("写 .sha256 失败:%w", err)
	}
	return archivePath, sum, counts, nil
}

// srsFiles 列出 dir 里会被收进归档的规则集文件,并做最低限度的自检:
// 名字必须是 geosite-*.srs / geoip-*.srs,普通文件,文件头是 SRS(与 build-geodata.sh 的检查一致)。
func srsFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".srs") {
			continue
		}
		if !strings.HasPrefix(name, "geosite-") && !strings.HasPrefix(name, "geoip-") {
			return nil, fmt.Errorf("规则库目录里有意外的 .srs 文件:%s", name)
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("规则库文件不是普通文件:%s", name)
		}
		if err := checkSRS(filepath.Join(dir, name)); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func checkSRS(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() <= int64(len(srsMagic)) {
		return fmt.Errorf("%s 不是有效的 .srs(文件太小)", filepath.Base(path))
	}
	buf := make([]byte, len(srsMagic))
	if _, err := io.ReadFull(f, buf); err != nil {
		return fmt.Errorf("读 %s 失败:%w", filepath.Base(path), err)
	}
	if string(buf) != srsMagic {
		return fmt.Errorf("%s 不是有效的 .srs(文件头不是 SRS)", filepath.Base(path))
	}
	return nil
}

// writeArchive 把 stageDir(里面只有普通文件)打成 tar.gz,每个文件前面加 topDir/。
// geodata.json 排最前面,其余按名字排序;时间固定为 when,保证同一输入打出来的包一致。
func writeArchive(path, stageDir string, when time.Time) error {
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return fmt.Errorf("暂存目录里有非普通文件:%s", e.Name())
		}
		names = append(names, e.Name())
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i] == release.GeoDataName || names[j] == release.GeoDataName {
			return names[i] == release.GeoDataName
		}
		return names[i] < names[j]
	})

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		f.Close()
		return err
	}
	if !when.IsZero() {
		gz.Header.ModTime = when
	}
	tw := tar.NewWriter(gz)
	for _, name := range names {
		if err := appendFile(tw, name, filepath.Join(stageDir, name), when); err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func appendFile(tw *tar.Writer, name, disk string, when time.Time) error {
	src, err := os.Open(disk)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:     topDir + "/" + name,
		Mode:     0o644,
		Size:     info.Size(),
		Typeflag: tar.TypeReg,
		ModTime:  when,
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, src)
	return err
}

// verifyArchive 重新打开打好的归档,确认结构、清单与份数都对得上。
func verifyArchive(path, version, day string, want release.GeoCounts) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	var got *release.GeoData
	geosite, geoip := 0, 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("归档里有非普通文件:%s", hdr.Name)
		}
		if !strings.HasPrefix(hdr.Name, topDir+"/") {
			return fmt.Errorf("归档里有顶层目录之外的路径:%s", hdr.Name)
		}
		name := strings.TrimPrefix(hdr.Name, topDir+"/")
		if name == "" || strings.ContainsAny(name, `/\`) || name == ".." {
			return fmt.Errorf("归档路径不合法:%s", hdr.Name)
		}
		if seen[name] {
			return fmt.Errorf("归档里重复出现:%s", name)
		}
		seen[name] = true
		switch {
		case name == release.GeoDataName:
			raw, err := io.ReadAll(io.LimitReader(tr, maxGeoDataBytes))
			if err != nil {
				return err
			}
			g, err := release.ParseGeoData(bytes.NewReader(raw))
			if err != nil {
				return err
			}
			got = &g
		case strings.HasPrefix(name, "geosite-") && strings.HasSuffix(name, ".srs"):
			geosite++
		case strings.HasPrefix(name, "geoip-") && strings.HasSuffix(name, ".srs"):
			geoip++
		}
	}
	if got == nil {
		return fmt.Errorf("归档里没有 %s", release.GeoDataName)
	}
	if got.Version != version {
		return fmt.Errorf("%s 的 version 是 %q,应为 %q", release.GeoDataName, got.Version, version)
	}
	if got.Date != day {
		return fmt.Errorf("%s 的 date 是 %q,应为 %q", release.GeoDataName, got.Date, day)
	}
	if got.Counts != want || geosite != want.Geosite || geoip != want.Geoip {
		return fmt.Errorf("份数对不上:清单 %+v,归档里 geosite %d / geoip %d,期望 %+v",
			got.Counts, geosite, geoip, want)
	}
	return nil
}

func isRegularFile(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", src)
	}
	var perm fs.FileMode = 0o644
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
