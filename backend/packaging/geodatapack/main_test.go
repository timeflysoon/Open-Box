package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/release"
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

func readArchive(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			t.Fatalf("非普通文件:%s", hdr.Name)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = b
	}
	return out
}

func TestRunBuildsDeterministicArchive(t *testing.T) {
	src := newGeoDir(t, testRef)
	out1, out2 := t.TempDir(), t.TempDir()
	args := func(out string) []string {
		return []string{"-dir", src, "-out", out, "-date", "2026-12-22", "-built-at", "2026-12-22T00:00:00Z"}
	}
	if err := run(args(out1)); err != nil {
		t.Fatalf("run(out1):%v", err)
	}
	if err := run(args(out2)); err != nil {
		t.Fatalf("run(out2):%v", err)
	}

	name := "geodata-" + testRef + ".tar.gz"
	sha1, err := os.ReadFile(filepath.Join(out1, name+".sha256"))
	if err != nil {
		t.Fatalf("读 .sha256:%v", err)
	}
	sha2, err := os.ReadFile(filepath.Join(out2, name+".sha256"))
	if err != nil {
		t.Fatalf("读 .sha256:%v", err)
	}
	if string(sha1) != string(sha2) {
		t.Fatalf("同输入两次打包的 .sha256 不同:\n%s\n%s", sha1, sha2)
	}
	fields := strings.Fields(strings.TrimSpace(string(sha1)))
	if len(fields) != 2 || fields[1] != name {
		t.Fatalf(".sha256 格式不对:%q", sha1)
	}
	if sum, err := release.FileSHA256(filepath.Join(out1, name)); err != nil || sum != fields[0] {
		t.Fatalf("归档 sha256 %q 与 .sha256 里写的 %q 对不上(err=%v)", sum, fields[0], err)
	}

	files := readArchive(t, filepath.Join(out1, name))
	wantNames := []string{
		"panel/server/resources/geodata/geodata.json", "panel/server/resources/geodata/geosite-cn.srs", "panel/server/resources/geodata/geoip-cn.srs", "panel/server/resources/geodata/LICENSE",
	}
	for _, n := range wantNames {
		if _, ok := files[n]; !ok {
			t.Errorf("归档里缺 %s(实际:%v)", n, keys(files))
		}
	}
	for _, n := range []string{"panel/server/resources/geodata/REF", "panel/server/resources/geodata/COUNTS", "REF", "COUNTS"} {
		if _, ok := files[n]; ok {
			t.Errorf("归档里不该有 %s", n)
		}
	}
	if string(files["panel/server/resources/geodata/geosite-cn.srs"]) != "SRS\x02geosite" {
		t.Errorf("geosite-cn.srs 内容变了:%q", files["panel/server/resources/geodata/geosite-cn.srs"])
	}
	var g release.GeoData
	if err := json.Unmarshal(files["panel/server/resources/geodata/geodata.json"], &g); err != nil {
		t.Fatalf("geodata.json 解析失败:%v", err)
	}
	if g.Version != testRef || g.Date != "2026-12-22" || g.Counts.Geosite != 1 || g.Counts.Geoip != 1 {
		t.Errorf("geodata.json 内容不对:%+v", g)
	}
}

func TestRunRejectsBadInputs(t *testing.T) {
	t.Run("REF 不是 40 位提交号", func(t *testing.T) {
		src := newGeoDir(t, "not-a-sha")
		if err := run([]string{"-dir", src, "-out", t.TempDir()}); err == nil {
			t.Fatal("应报错")
		}
	})
	t.Run("缺 REF", func(t *testing.T) {
		src := newGeoDir(t, testRef)
		if err := os.Remove(filepath.Join(src, "REF")); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-dir", src, "-out", t.TempDir()}); err == nil {
			t.Fatal("应报错")
		}
	})
	t.Run("不是 SRS", func(t *testing.T) {
		src := newGeoDir(t, testRef)
		writeFile(t, src, "geosite-bad.srs", []byte("not an srs"))
		if err := run([]string{"-dir", src, "-out", t.TempDir()}); err == nil {
			t.Fatal("应报错")
		}
	})
	t.Run("date 格式不对", func(t *testing.T) {
		src := newGeoDir(t, testRef)
		if err := run([]string{"-dir", src, "-out", t.TempDir(), "-date", "2026/12/22"}); err == nil {
			t.Fatal("应报错")
		}
	})
	t.Run("没有 .srs", func(t *testing.T) {
		src := t.TempDir()
		writeFile(t, src, "REF", []byte(testRef+"\n"))
		if err := run([]string{"-dir", src, "-out", t.TempDir()}); err == nil {
			t.Fatal("应报错")
		}
	})
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
