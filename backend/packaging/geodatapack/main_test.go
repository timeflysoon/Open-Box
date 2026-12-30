package main

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

const testRef = "0683769f25b4b938e7242632837e846df546de38"

func writeFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// newGeoDir 摆一个 build-geodata.sh 形状的输出目录:REF/COUNTS/*.srs,外加 LICENSE。
func newGeoDir(t *testing.T, ref string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "REF", []byte(ref+"\n"))
	writeFile(t, dir, "COUNTS", []byte("geosite 1\ngeoip 1\n"))
	writeFile(t, dir, "geosite-cn.srs", []byte("SRS\x02geosite"))
	writeFile(t, dir, "geoip-cn.srs", []byte("SRS\x02geoip"))
	writeFile(t, dir, "LICENSE", []byte("license text"))
	return dir
}

func TestLayoutAndArchive(t *testing.T) {
	dir := newGeoDir(t, testRef)
	layout := filepath.Join(t.TempDir(), "geodata")
	out := t.TempDir()
	if err := run([]string{"-dir", dir, "-layout", layout, "-out", out, "-date", "2026-12-30", "-built-at", "2026-12-30T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	// 526 布局:只有这 4 个文件
	ents, err := os.ReadDir(layout)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, ","); got != "LICENSE,SOURCE.txt,geodata.tar.gz,manifest.json" {
		t.Fatalf("布局 = %s", got)
	}
	mf, err := geodata.VerifyDir(layout)
	if err != nil {
		t.Fatal(err)
	}
	if mf.Version != testRef || mf.Date != "2026-12-30T00:00:00Z" || mf.Counts != (geodata.GeoCounts{Geoip: 1, Geosite: 1}) {
		t.Fatalf("manifest = %+v", mf)
	}
	if !strings.Contains(string(mustRead(t, filepath.Join(layout, "SOURCE.txt"))), testRef) {
		t.Fatal("SOURCE.txt 要带提交号")
	}
	// 归档:顶层目录 panel/server/resources/geodata/,4 个文件
	arc := filepath.Join(out, "geodata-"+testRef+".tar.gz")
	f, err := os.Open(arc)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	got := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[hdr.Name] = true
	}
	for _, n := range []string{"LICENSE", "SOURCE.txt", "geodata.tar.gz", "manifest.json"} {
		if !got["panel/server/resources/geodata/"+n] {
			t.Errorf("归档里缺 %s: %v", n, got)
		}
	}
	if _, err := os.Stat(arc + ".sha256"); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBadRef(t *testing.T) {
	dir := newGeoDir(t, "not-a-sha")
	if err := run([]string{"-dir", dir, "-layout", t.TempDir()}); err == nil {
		t.Fatal("坏 REF 应报错")
	}
}
