// Command geodatapack 把 build-geodata.sh 编出来的规则库目录打成 526 布局的规则库。
//
// 用法(在 backend/ 下):
//
//	go run ./packaging/geodatapack -dir <build-geodata 输出目录> -layout <目录>
//	go run ./packaging/geodatapack -dir <build-geodata 输出目录> -out <输出目录> [-date 2026-12-31] [-built-at RFC3339]
//
// 526 的布局(panel/server/resources/geodata/):LICENSE、SOURCE.txt、geodata.tar.gz、manifest.json。
//   - version 取自 <dir>/REF(上游 sing 分支的 40 位提交号);
//   - date 是 RFC3339:传 YYYY-MM-DD 会给补成当天 00:00:00Z,不传取今天(UTC);
//   - counts / files 由 geodata.BuildLayout 现数 *.srs 得到(sha256 逐个文件算)。
//
// 两种输出:
//   - -layout <目录>:把 4 个文件直接写进 <目录>(build-package.sh 用它摆暂存目录);
//   - -out <输出目录>:打 geodata-<提交号>.tar.gz(顶层目录 panel/server/resources/geodata/,
//     与安装包里的同构,`tar -xzf … -C <安装根>` 直接落到那里)和 .sha256。
package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/release"
)

const (
	// topDir 是归档里的顶层目录名:与安装包里的 panel/server/resources/geodata 同路径,
	// `tar -xzf … -C <安装根>` 直接落到那里。
	topDir = "panel/server/resources/geodata"
	// refName 是 build-geodata.sh 写下的上游提交号文件。
	refName = "REF"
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
	layout := fl.String("layout", "", "把 526 布局的 4 个文件直接写进这个目录(安装包的 panel/server/resources/geodata)")
	date := fl.String("date", "", "清单 date(YYYY-MM-DD 或 RFC3339);默认今天(UTC)")
	builtAt := fl.String("built-at", "", "归档内文件时间(RFC3339);默认现在(UTC)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *dir == "" || (*out == "" && *layout == "") {
		return errors.New("必须给 -dir,以及 -out 或 -layout 至少一个")
	}
	when := time.Now().UTC().Truncate(time.Second)
	if *builtAt != "" {
		t, err := time.Parse(time.RFC3339, *builtAt)
		if err != nil {
			return fmt.Errorf("-built-at 不是 RFC3339:%w", err)
		}
		when = t.UTC()
	}
	day := strings.TrimSpace(*date)
	if day == "" {
		day = time.Now().UTC().Format("2006-01-02")
	}
	day = geodata.NormalizeDate(day)
	if _, err := time.Parse(time.RFC3339, day); err != nil {
		return fmt.Errorf("-date 不是 YYYY-MM-DD 或 RFC3339:%q", *date)
	}
	version, err := readRef(*dir)
	if err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "geodatapack-")
	if err != nil {
		return fmt.Errorf("建暂存目录失败:%w", err)
	}
	defer os.RemoveAll(tmp)
	mf, err := geodata.BuildLayout(*dir, tmp, version, day)
	if err != nil {
		return err
	}
	if _, err := geodata.VerifyDir(tmp); err != nil {
		return fmt.Errorf("归档自检失败:%w", err)
	}
	if *layout != "" {
		if err := copyLayout(tmp, *layout); err != nil {
			return err
		}
	}
	if *out != "" {
		if _, err := writeOut(tmp, *out, version, when); err != nil {
			return err
		}
	}
	fmt.Printf("规则库:%s 版本 %s 日期 %s(geosite %d 份 / geoip %d 份)\n",
		version, version, day, mf.Counts.Geosite, mf.Counts.Geoip)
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

// copyLayout 把 526 布局的 4 个文件(有 LICENSE 才带)写进 dst。
func copyLayout(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("建 %s 失败:%w", dst, err)
	}
	for _, name := range []string{geodata.ManifestName, geodata.ArchiveName, "SOURCE.txt", "LICENSE"} {
		in, err := os.Open(filepath.Join(src, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		data, err := io.ReadAll(in)
		in.Close()
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// writeOut 把 526 布局目录打成 geodata-<提交号>.tar.gz(顶层 panel/server/resources/geodata/)与 .sha256。
func writeOut(layoutDir, outDir, version string, when time.Time) (string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", fmt.Errorf("建输出目录失败:%w", err)
	}
	outDir, err := filepath.Abs(outDir)
	if err != nil {
		return "", err
	}
	base := fmt.Sprintf("geodata-%s.tar.gz", version)
	archivePath := filepath.Join(outDir, base)
	tmpArchive := archivePath + ".tmp"
	_ = os.Remove(tmpArchive)
	if err := writeArchive(tmpArchive, layoutDir, when); err != nil {
		_ = os.Remove(tmpArchive)
		return "", fmt.Errorf("打归档失败:%w", err)
	}
	if err := os.Rename(tmpArchive, archivePath); err != nil {
		_ = os.Remove(tmpArchive)
		return "", fmt.Errorf("归档落盘失败:%w", err)
	}
	sum, err := release.FileSHA256(archivePath)
	if err != nil {
		return "", fmt.Errorf("算归档 sha256 失败:%w", err)
	}
	sf, err := os.Create(archivePath + ".sha256")
	if err != nil {
		return "", fmt.Errorf("写 .sha256 失败:%w", err)
	}
	if werr := release.WriteSums(sf, release.Sums{base: sum}); werr != nil {
		sf.Close()
		return "", fmt.Errorf("写 .sha256 失败:%w", werr)
	}
	if err := sf.Close(); err != nil {
		return "", fmt.Errorf("写 .sha256 失败:%w", err)
	}
	fmt.Printf("规则库归档:%s\n  sha256:%s\n", archivePath, sum)
	return archivePath, nil
}

// writeArchive 把 526 布局目录打成归档:顶层目录 topDir,成员按名排序、时间固定为 when。
func writeArchive(dst, layoutDir string, when time.Time) error {
	names := []string{"LICENSE", "SOURCE.txt", geodata.ManifestName, geodata.ArchiveName}
	sort.Strings(names)
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(layoutDir, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		hdr := &tar.Header{Name: topDir + "/" + name, Mode: 0o644, Size: int64(len(data)), ModTime: when, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Close()
}
