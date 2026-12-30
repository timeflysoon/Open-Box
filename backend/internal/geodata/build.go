package geodata

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 本文件是「把旧布局(v1.1.581 及以前:根 geodata/ 散 .srs + geodata.json)转成 526 布局」的写侧:
// 造 manifest.json 与 geodata.tar.gz。发布打包(geodatapack)与启动自愈(旧版面板自更新后的转换)共用。
//
// 526 的 geodata.tar.gz 实测:成员是归档根下的 <分类名>.srs、按名排序、mode 0644、uid/gid 0、
// uname root、mtime 0、无 pax;gzip 头 mtime 0、XFL 2(最高压缩)、OS 255。这里照同一口径写。

// SourceText 是随包规则库的 SOURCE.txt 正文(格式参照 526:来源 URL 带提交号 + 说明 + 许可)。
// 我们不是原样分发上游编译产物,而是用同一提交的 JSON 源码自己编的,所以第二行如实写编译来源。
func SourceText(version string) string {
	return "https://github.com/MetaCubeX/meta-rules-dat/tree/" + version + "/geo\n" +
		"Compiled from MetaCubeX JSON sources at this commit by Open-Box (sing-box rule-set compile).\n" +
		"See LICENSE.\n"
}

// NormalizeDate 把旧清单里的日期(YYYY-MM-DD)补成 RFC3339(当天 00:00:00Z);已经是 RFC3339 的原样返回。
func NormalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if _, err := time.Parse(time.RFC3339, s); err == nil {
		return s
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return s
}

// legacyGeoData 是旧布局目录里的 geodata.json(与 release.GeoData 同形)。
type legacyGeoData struct {
	Version string    `json:"version"`
	Date    string    `json:"date"`
	Counts  GeoCounts `json:"counts"`
}

// ReadLegacyDir 读旧布局目录(<root>/geodata:geodata.json + 散 .srs),把每个 .srs 的 sha256 算出来,
// 返回一份 526 形状的清单。目录不完整 / 有不是 .srs 的分类文件 / 一个 .srs 都没有时报错。
func ReadLegacyDir(dir string) (*GeoManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "geodata.json"))
	if err != nil {
		return nil, fmt.Errorf("读不到旧规则库清单 geodata.json:%w", err)
	}
	var g legacyGeoData
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("旧规则库清单 geodata.json 解析失败:%w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读不了旧规则库目录:%w", err)
	}
	files := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".srs") {
			continue
		}
		tag := strings.TrimSuffix(e.Name(), ".srs")
		if !ValidTag(tag) {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("读旧规则库文件 %s 失败:%w", e.Name(), err)
		}
		h := sha256.New()
		_, cpErr := io.Copy(h, io.LimitReader(f, MaxFileBytes+1))
		f.Close()
		if cpErr != nil {
			return nil, fmt.Errorf("读旧规则库文件 %s 失败:%w", e.Name(), cpErr)
		}
		files[e.Name()] = hex.EncodeToString(h.Sum(nil))
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("旧规则库目录里没有 .srs")
	}
	mf := &GeoManifest{
		Schema:  manifestSchema,
		Source:  "MetaCubeX/meta-rules-dat",
		Version: strings.TrimSpace(g.Version),
		Date:    NormalizeDate(g.Date),
		Files:   files,
	}
	for name := range files {
		if strings.HasPrefix(name, "geoip-") {
			mf.Counts.Geoip++
		} else {
			mf.Counts.Geosite++
		}
	}
	if err := mf.Validate(); err != nil {
		return nil, err
	}
	return mf, nil
}

// BuildFromDir 从旧布局目录(geodata.json + 散 .srs)在 dstDir 里造一份 526 布局:
// manifest.json + geodata.tar.gz + SOURCE.txt(+ LICENSE,旧目录有就带上)。
// 调用方应把 dstDir 建成临时目录再整体改名。
func BuildFromDir(srcDir, dstDir string) (*GeoManifest, error) {
	mf, err := ReadLegacyDir(srcDir)
	if err != nil {
		return nil, err
	}
	if err := writeLayout(srcDir, dstDir, mf); err != nil {
		return nil, err
	}
	return mf, nil
}

// BuildLayout 从散 .srs 目录(build-geodata.sh 的输出)在 dstDir 里造一份 526 布局:
// manifest.json + geodata.tar.gz + SOURCE.txt(+ LICENSE,有就带上)。
// version 是上游提交号(40 位小写十六进制),date 是 RFC3339(YYYY-MM-DD 会给补成当天 00:00:00Z)。
func BuildLayout(srcDir, dstDir, version, date string) (*GeoManifest, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return nil, fmt.Errorf("读规则库目录失败:%w", err)
	}
	mf := &GeoManifest{Schema: manifestSchema, Source: "MetaCubeX/meta-rules-dat", Version: strings.TrimSpace(version), Date: NormalizeDate(date), Files: map[string]string{}}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".srs") {
			continue
		}
		tag := strings.TrimSuffix(e.Name(), ".srs")
		if !ValidTag(tag) {
			return nil, fmt.Errorf("规则库目录里有意外的 .srs 文件:%s", e.Name())
		}
		raw, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("读规则库文件 %s 失败:%w", e.Name(), err)
		}
		if len(raw) <= len(srsMagic) || string(raw[:len(srsMagic)]) != srsMagic {
			return nil, fmt.Errorf("%s 不是有效的 .srs(文件头不是 SRS)", e.Name())
		}
		sum := sha256.Sum256(raw)
		mf.Files[e.Name()] = hex.EncodeToString(sum[:])
		if strings.HasPrefix(tag, "geoip-") {
			mf.Counts.Geoip++
		} else {
			mf.Counts.Geosite++
		}
	}
	if err := mf.Validate(); err != nil {
		return nil, err
	}
	if err := writeLayout(srcDir, dstDir, mf); err != nil {
		return nil, err
	}
	return mf, nil
}

// srsMagic 是 sing-box 二进制规则集的文件头。
const srsMagic = "SRS"

// writeLayout 把清单和归档写进 dstDir(并带 SOURCE.txt / LICENSE)。
func writeLayout(srcDir, dstDir string, mf *GeoManifest) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	if err := writeArchive(filepath.Join(dstDir, ArchiveName), srcDir, mf); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dstDir, ManifestName), manifestJSON(mf), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dstDir, "SOURCE.txt"), []byte(SourceText(mf.Version)), 0o644); err != nil {
		return err
	}
	if lic, err := os.ReadFile(filepath.Join(srcDir, "LICENSE")); err == nil {
		if err := os.WriteFile(filepath.Join(dstDir, "LICENSE"), lic, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// manifestJSON 是 manifest.json 的正文:两空格缩进、末尾换行,键序与 526 的实测一致
// (schema / source / version / date / counts{geoip,geosite} / files 按名排序)。
func manifestJSON(mf *GeoManifest) []byte {
	var b strings.Builder
	b.WriteString("{\n")
	fmt.Fprintf(&b, "  \"schema\": %d,\n", mf.Schema)
	fmt.Fprintf(&b, "  \"source\": %q,\n", mf.Source)
	fmt.Fprintf(&b, "  \"version\": %q,\n", mf.Version)
	fmt.Fprintf(&b, "  \"date\": %q,\n", mf.Date)
	b.WriteString("  \"counts\": {\n")
	fmt.Fprintf(&b, "    \"geoip\": %d,\n", mf.Counts.Geoip)
	fmt.Fprintf(&b, "    \"geosite\": %d\n", mf.Counts.Geosite)
	b.WriteString("  },\n")
	b.WriteString("  \"files\": {\n")
	names := make([]string, 0, len(mf.Files))
	for n := range mf.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for i, n := range names {
		comma := ","
		if i == len(names)-1 {
			comma = ""
		}
		fmt.Fprintf(&b, "    %q: %q%s\n", n, mf.Files[n], comma)
	}
	b.WriteString("  }\n}\n")
	return []byte(b.String())
}

// writeArchive 把 srcDir 里清单列出的 .srs 打成 geodata.tar.gz(526 的成员属性,见文件头注释)。
func writeArchive(dst, srcDir string, mf *GeoManifest) error {
	names := make([]string, 0, len(mf.Files))
	for n := range mf.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	f, err := os.CreateTemp(filepath.Dir(dst), ".geodata-*.tar.gz")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		return err
	}
	gz.Header.ModTime = time.Unix(0, 0).UTC()
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			return err
		}
		hdr := &tar.Header{Name: n, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0).UTC(), Typeflag: tar.TypeReg}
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
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	ok = true
	return nil
}
