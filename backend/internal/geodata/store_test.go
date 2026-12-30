package geodata

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// makeStoreDir 用一份散 .srs 目录造出 526 布局(geodata.tar.gz + manifest.json)的发布目录。
func makeStoreDir(t *testing.T, version string, srs map[string]string) string {
	t.Helper()
	src := t.TempDir()
	geosite, geoip := 0, 0
	for name, content := range srs {
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "geoip-") {
			geoip++
		} else {
			geosite++
		}
	}
	gj := `{"version":"` + version + `","date":"2026-12-22","counts":{"geosite":` + itoaTest(geosite) + `,"geoip":` + itoaTest(geoip) + `}}`
	if err := os.WriteFile(filepath.Join(src, "geodata.json"), []byte(gj), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if _, err := BuildFromDir(src, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestStoreLazyExtractAndVersion(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{
		"geosite-cn.srs": "cn-data",
		"geoip-cn.srs":   "ip-data",
		"geosite-us.srs": "us-data",
	})
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st, err := OpenStore(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version() != ver || st.Date() != "2026-12-22T00:00:00Z" || st.Counts() != (GeoCounts{Geoip: 1, Geosite: 2}) {
		t.Fatalf("manifest 读出来不对: %s %s %+v", st.Version(), st.Date(), st.Counts())
	}
	if !st.Has("geosite-cn") || st.Has("geosite-nope") {
		t.Fatal("Has 不对")
	}
	if got := st.Tags(); len(got) != 3 {
		t.Fatalf("Tags = %v", got)
	}
	// 没要过的分类不该出现在缓存里(按需解,和 526 一样)
	if _, err := os.Stat(filepath.Join(cache, "geosite-cn.srs")); !os.IsNotExist(err) {
		t.Fatal("还没要过就解出来了")
	}
	p, err := st.Path("geosite-cn")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "cn-data" {
		t.Fatalf("解出来的内容不对: %q %v", b, err)
	}
	if got := listDir(t, cache); len(got) != 2 || !containsStr(got, "geosite-cn.srs") || !containsStr(got, ".version") {
		t.Fatalf("缓存目录 = %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(cache, ".version")); string(b) != ver+"\n" {
		t.Fatalf(".version = %q", b)
	}
	// 再要一个:只多一个文件
	if _, err := st.Path("geoip-cn"); err != nil {
		t.Fatal(err)
	}
	if got := listDir(t, cache); len(got) != 3 {
		t.Fatalf("缓存目录 = %v", got)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestStoreCorruptArchive(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{"geosite-cn.srs": "cn-data", "geosite-us.srs": "us-data"})
	// 先正常解一次,让缓存里有东西
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st, err := OpenStore(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Path("geosite-cn"); err != nil {
		t.Fatal(err)
	}
	// 把归档弄坏 → 要新分类时报错清楚,缓存目录原样(旧文件还在,没有半截文件)
	if err := os.WriteFile(filepath.Join(dir, ArchiveName), []byte("not a gzip"), 0o644); err != nil {
		t.Fatal(err)
	}
	st2, err := OpenStore(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Path("geosite-us"); err == nil {
		t.Fatal("归档坏了应报错")
	} else if !strings.Contains(err.Error(), ArchiveName) {
		t.Errorf("报错应带归档名: %v", err)
	}
	if got := listDir(t, cache); len(got) != 2 {
		t.Fatalf("失败后缓存目录不该多东西: %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(cache, "geosite-cn.srs")); string(b) != "cn-data" {
		t.Fatalf("旧缓存文件被动了: %q", b)
	}
}

func TestStoreHashMismatch(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{"geosite-cn.srs": "cn-data", "geosite-us.srs": "us-data"})
	// 改 manifest 里 geosite-cn 的哈希 → 解它时对不上
	mf, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	mf.Files["geosite-cn.srs"] = strings.Repeat("f", 64)
	raw := manifestJSON(mf)
	if err := os.WriteFile(filepath.Join(dir, ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st, err := OpenStore(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Path("geosite-cn"); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("应报 sha256 不符: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "geosite-cn.srs")); !os.IsNotExist(err) {
		t.Fatal("哈希不符不该落文件")
	}
	if got := listDir(t, cache); len(got) != 0 {
		t.Fatalf("缓存目录不该留临时文件: %v", got)
	}
	// 没被改的另一个分类照常可用
	if _, err := st.Path("geosite-us"); err != nil {
		t.Fatal(err)
	}
	// VerifyDir 也要报出来
	if _, err := VerifyDir(dir); err == nil {
		t.Fatal("VerifyDir 应报哈希不符")
	}
}

func TestStoreMissingTag(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{"geosite-cn.srs": "cn-data"})
	st, err := OpenStore(dir, filepath.Join(t.TempDir(), "geo-cache"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Path("geosite-nope"); err != ErrNotFound {
		t.Fatalf("缺分类应回 ErrNotFound,得到 %v", err)
	}
	if err := st.Ensure("geoip-nope"); err != ErrNotFound {
		t.Fatalf("缺分类应回 ErrNotFound,得到 %v", err)
	}
	if err := st.Ensure("bad tag!"); err != ErrInvalidTag {
		t.Fatalf("不合法分类应回 ErrInvalidTag,得到 %v", err)
	}
}

func TestStoreDiskFullLikeError(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{"geosite-cn.srs": "cn-data"})
	// 缓存目录的位置被一个普通文件占着 → 建目录失败(相当于写不进去)
	blocker := filepath.Join(t.TempDir(), "geo-cache")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(dir, blocker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Path("geosite-cn"); err == nil {
		t.Fatal("写不进去时应报错")
	} else if !strings.Contains(err.Error(), "缓存") {
		t.Errorf("报错要说清是缓存写不进去: %v", err)
	}
	// 源数据不动
	if _, err := VerifyDir(dir); err != nil {
		t.Fatalf("源数据不该被动: %v", err)
	}
}

func TestStoreConcurrentEnsure(t *testing.T) {
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	dir := makeStoreDir(t, ver, map[string]string{
		"geosite-cn.srs": "cn-data",
		"geoip-cn.srs":   "ip-data",
		"geosite-us.srs": "us-data",
	})
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st, err := OpenStore(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{"geosite-cn", "geoip-cn", "geosite-us"}
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := st.Path(tags[i%len(tags)])
			if err != nil {
				errs <- err
				return
			}
			if b, err := os.ReadFile(p); err != nil || len(b) == 0 {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := listDir(t, cache); len(got) != 4 {
		t.Fatalf("并发后缓存目录 = %v", got)
	}
}

func TestStoreVersionChangeRefreshesWithoutGap(t *testing.T) {
	const v1 = "0683769f25b4b938e7242632837e846df546de38"
	const v2 = "1111111111111111111111111111111111111111"
	dir1 := makeStoreDir(t, v1, map[string]string{"geosite-cn.srs": "old-cn", "geoip-cn.srs": "old-ip", "geosite-us.srs": "old-us"})
	dir2 := makeStoreDir(t, v2, map[string]string{"geosite-cn.srs": "new-cn", "geoip-cn.srs": "new-ip", "geosite-jp.srs": "new-jp"})
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st1, _ := OpenStore(dir1, cache)
	for _, tag := range []string{"geosite-cn", "geoip-cn", "geosite-us"} {
		if _, err := st1.Path(tag); err != nil {
			t.Fatal(err)
		}
	}
	// 新版本:缓存里现有的分类要按新归档刷一遍(不是先清空),新要的也解出来
	st2, err := OpenStore(dir2, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Path("geosite-jp"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"geosite-cn.srs": "new-cn", "geoip-cn.srs": "new-ip", "geosite-jp.srs": "new-jp"} {
		if b, err := os.ReadFile(filepath.Join(cache, name)); err != nil || string(b) != want {
			t.Fatalf("%s = %q %v,想要 %q", name, b, err, want)
		}
	}
	// 新版本已经没有的分类被清掉
	if _, err := os.Stat(filepath.Join(cache, "geosite-us.srs")); !os.IsNotExist(err) {
		t.Fatal("新版本没有的分类应清掉")
	}
	if b, _ := os.ReadFile(filepath.Join(cache, ".version")); string(b) != v2+"\n" {
		t.Fatalf(".version = %q", b)
	}
}

func TestStoreVersionChangeFailureKeepsOldCache(t *testing.T) {
	const v1 = "0683769f25b4b938e7242632837e846df546de38"
	const v2 = "2222222222222222222222222222222222222222"
	dir1 := makeStoreDir(t, v1, map[string]string{"geosite-cn.srs": "old-cn"})
	dir2 := makeStoreDir(t, v2, map[string]string{"geosite-cn.srs": "new-cn"})
	cache := filepath.Join(t.TempDir(), "geo-cache")
	st1, _ := OpenStore(dir1, cache)
	if _, err := st1.Path("geosite-cn"); err != nil {
		t.Fatal(err)
	}
	// 新归档坏了 → 刷新失败,旧缓存(正在跑的内核还在用)原样保留,.version 还是旧版
	if err := os.WriteFile(filepath.Join(dir2, ArchiveName), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	st2, err := OpenStore(dir2, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Path("geosite-cn"); err == nil {
		t.Fatal("坏归档应报错")
	}
	if b, _ := os.ReadFile(filepath.Join(cache, "geosite-cn.srs")); string(b) != "old-cn" {
		t.Fatalf("旧缓存被动了: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(cache, ".version")); string(b) != v1+"\n" {
		t.Fatalf(".version = %q", b)
	}
}

func TestManifestValidate(t *testing.T) {
	good := `{"schema":1,"source":"MetaCubeX/meta-rules-dat","version":"0683769f25b4b938e7242632837e846df546de38","date":"2026-12-22T03:27:09Z","counts":{"geoip":1,"geosite":1},"files":{"geoip-cn.srs":"` + strings.Repeat("a", 64) + `","geosite-cn.srs":"` + strings.Repeat("b", 64) + `"}}`
	if _, err := ParseManifest([]byte(good)); err != nil {
		t.Fatalf("好清单不该报错: %v", err)
	}
	for name, bad := range map[string]string{
		"schema":  strings.Replace(good, `"schema":1`, `"schema":2`, 1),
		"version": strings.Replace(good, "0683769f25b4b938e7242632837e846df546de38", "xyz", 1),
		"date":    strings.Replace(good, "2026-12-22T03:27:09Z", "2026-12-22", 1),
		"counts":  strings.Replace(good, `"geoip":1`, `"geoip":5`, 1),
		"name":    strings.Replace(good, "geoip-cn.srs", "geoip-../x.srs", 1),
		"hash":    strings.Replace(good, strings.Repeat("a", 64), "zz", 1),
		"json":    "{",
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("%s 不对的清单应报错", name)
		}
	}
}
