package geodata

import (
	"archive/tar"
	"compress/gzip"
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
	"sort"
	"strings"
	"sync"
	"time"
)

// 随包规则库的发布格式(与上游 526 的 panel/server/resources/geodata 一致):
//
//	<发布目录>/manifest.json   schema 1:{schema,source,version,date,counts,files}
//	<发布目录>/geodata.tar.gz  全部 <分类名>.srs(成员在归档根、按名排序)
//
// 运行期内核配置引用的是 <data>/geo-cache/<分类名>.srs(见 core 的 BuildRoute),
// Store 负责按需从 geodata.tar.gz 解到缓存目录,并在目录里写一个 .version 记当前缓存对应的版本。
// 缓存只放配置真正引用的分类(526 也是这么做的:只解用到的),不整包铺开。
const (
	ArchiveName      = "geodata.tar.gz"
	ManifestName     = "manifest.json"
	CacheVersionName = ".version"

	manifestSchema = 1

	// maxManifestBytes 是 manifest.json 的读取上限(526 的约 222 KB)。
	maxManifestBytes = 16 << 20
)

var (
	hex40Re = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hex64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// GeoCounts 是规则库两类分类的个数,与 manifest.counts 一致。
type GeoCounts struct {
	Geoip   int `json:"geoip"`
	Geosite int `json:"geosite"`
}

// GeoManifest 是 manifest.json(schema 1)。
type GeoManifest struct {
	Schema  int               `json:"schema"`
	Source  string            `json:"source"`
	Version string            `json:"version"`
	Date    string            `json:"date"`
	Counts  GeoCounts         `json:"counts"`
	Files   map[string]string `json:"files"`
}

// Validate 校验清单本身自洽:schema / version / date 写法,files 的每个名字都是合法分类,
// counts 与 files 数出来的个数一致。
func (m *GeoManifest) Validate() error {
	if m.Schema != manifestSchema {
		return fmt.Errorf("%s 的 schema 是 %d,只认 %d", ManifestName, m.Schema, manifestSchema)
	}
	if !hex40Re.MatchString(m.Version) {
		return fmt.Errorf("%s 的 version 不是 40 位提交号:%q", ManifestName, m.Version)
	}
	if _, err := time.Parse(time.RFC3339, m.Date); err != nil {
		return fmt.Errorf("%s 的 date 不是 RFC3339:%q", ManifestName, m.Date)
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("%s 的 files 是空的", ManifestName)
	}
	var c GeoCounts
	for name, sum := range m.Files {
		tag, ok := strings.CutSuffix(name, ".srs")
		if !ok || !ValidTag(tag) {
			return fmt.Errorf("%s 的文件名不合法:%q", ManifestName, name)
		}
		if !hex64Re.MatchString(sum) {
			return fmt.Errorf("%s 里 %s 的 sha256 不合法", ManifestName, name)
		}
		if strings.HasPrefix(tag, "geoip-") {
			c.Geoip++
		} else {
			c.Geosite++
		}
	}
	if m.Counts != c {
		return fmt.Errorf("%s 的 counts 与 files 对不上(写 geoip=%d geosite=%d,数出来 geoip=%d geosite=%d)",
			ManifestName, m.Counts.Geoip, m.Counts.Geosite, c.Geoip, c.Geosite)
	}
	return nil
}

// ParseManifest 解析 manifest.json 并校验。
func ParseManifest(raw []byte) (*GeoManifest, error) {
	var m GeoManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s 解析失败:%w", ManifestName, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// ReadManifest 读 dir 下的 manifest.json。
func ReadManifest(dir string) (*GeoManifest, error) {
	if dir == "" {
		return nil, ErrNoLibrary
	}
	f, err := os.Open(filepath.Join(dir, ManifestName))
	if err != nil {
		return nil, fmt.Errorf("读不到 %s:%w", ManifestName, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读 %s 失败:%w", ManifestName, err)
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("%s 太大(超过 %d 字节)", ManifestName, maxManifestBytes)
	}
	return ParseManifest(raw)
}

// Store 是一个发布目录(geodata.tar.gz + manifest.json)加运行期缓存目录(<data>/geo-cache)。
// 所有导出方法并发安全:面板请求与部署可能同时来,内部用一把锁把解包串行化。
type Store struct {
	dir      string
	cacheDir string
	loose    bool // 散 .srs 目录模式(测试用 OpenDirStore):不读归档,Path 直接回目录里的文件

	mu sync.Mutex
	mf *GeoManifest
}

// OpenDirStore 把散 .srs 目录包成一个 Store,只给测试用:没有归档,Path 直接返回目录里的 <tag>.srs。
// 生产路径只走 OpenStore(526 布局:geodata.tar.gz + manifest.json)。
func OpenDirStore(dir string) *Store {
	mf := &GeoManifest{Schema: manifestSchema, Source: "test", Version: strings.Repeat("0", 40), Date: "2026-01-01T00:00:00Z", Files: map[string]string{}}
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".srs") {
				continue
			}
			tag := strings.TrimSuffix(e.Name(), ".srs")
			if !ValidTag(tag) {
				continue
			}
			raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			if rerr != nil {
				continue
			}
			sum := sha256.Sum256(raw)
			mf.Files[e.Name()] = hex.EncodeToString(sum[:])
			if strings.HasPrefix(tag, "geoip-") {
				mf.Counts.Geoip++
			} else {
				mf.Counts.Geosite++
			}
		}
	}
	return &Store{dir: dir, cacheDir: dir, mf: mf, loose: true}
}

// OpenStore 读 dir 下的 manifest.json 并确认 geodata.tar.gz 在。dir 不完整时返回错误;
// 调用方可以照常启动,只是没有随包规则库(和以前目录不存在时一样)。
func OpenStore(dir, cacheDir string) (*Store, error) {
	if dir == "" {
		return nil, ErrNoLibrary
	}
	mf, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(filepath.Join(dir, ArchiveName)); err != nil || !fi.Mode().IsRegular() {
		if err == nil {
			err = errors.New("不是普通文件")
		}
		return nil, fmt.Errorf("规则库归档 %s 读不到:%w", ArchiveName, err)
	}
	return &Store{dir: dir, cacheDir: cacheDir, mf: mf}, nil
}

// Dir 是发布目录。
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// CacheDir 是运行期缓存目录(<data>/geo-cache)。
func (s *Store) CacheDir() string {
	if s == nil {
		return ""
	}
	return s.cacheDir
}

// Manifest 返回清单;没有随包规则库时是 nil。
func (s *Store) Manifest() *GeoManifest {
	if s == nil {
		return nil
	}
	return s.mf
}

// Version 是规则库提交号;没有时为空。
func (s *Store) Version() string {
	if s == nil || s.mf == nil {
		return ""
	}
	return s.mf.Version
}

// Date 是清单里的日期(RFC3339 原文);没有时为空。
func (s *Store) Date() string {
	if s == nil || s.mf == nil {
		return ""
	}
	return s.mf.Date
}

// Counts 是两类分类的个数。
func (s *Store) Counts() GeoCounts {
	if s == nil || s.mf == nil {
		return GeoCounts{}
	}
	return s.mf.Counts
}

// Has 报告清单里有没有这个分类(不碰磁盘)。
func (s *Store) Has(tag string) bool {
	if s == nil || s.mf == nil || !ValidTag(tag) {
		return false
	}
	if s.loose {
		fi, err := os.Stat(filepath.Join(s.dir, tag+".srs"))
		return err == nil && fi.Mode().IsRegular()
	}
	_, ok := s.mf.Files[tag+".srs"]
	return ok
}

// Tags 返回清单里的全部分类名(按名字排序)。
func (s *Store) Tags() []string {
	if s == nil || s.mf == nil {
		return nil
	}
	out := make([]string, 0, len(s.mf.Files))
	for name := range s.mf.Files {
		out = append(out, strings.TrimSuffix(name, ".srs"))
	}
	sort.Strings(out)
	return out
}

// Path 返回缓存里这个分类的 .srs 路径;不在缓存里就按需从 geodata.tar.gz 解出来(校验 sha256)。
func (s *Store) Path(tag string) (string, error) {
	if err := s.Ensure(tag); err != nil {
		return "", err
	}
	if s.loose {
		return filepath.Join(s.dir, tag+".srs"), nil
	}
	return filepath.Join(s.cacheDir, tag+".srs"), nil
}

// Ensure 确保这些分类在缓存里。版本变了(.version 与清单不一致)时把缓存里现有的分类和这次要的
// 一起从新归档重新解一遍:不能先清空再解 —— 正在跑的内核配置还引用着缓存里的文件。
// 任何一个成员解不出来 / 哈希对不上 / 写盘失败,都只清临时目录,缓存目录保持原样。
func (s *Store) Ensure(tags ...string) error {
	if s == nil || s.mf == nil {
		return ErrNoLibrary
	}
	if s.cacheDir == "" {
		return errors.New("没有配置规则库缓存目录")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	want := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, t := range tags {
		if !ValidTag(t) {
			return ErrInvalidTag
		}
		if s.loose {
			if fi, err := os.Stat(filepath.Join(s.dir, t+".srs")); err != nil || !fi.Mode().IsRegular() {
				return ErrNotFound
			}
		} else if _, ok := s.mf.Files[t+".srs"]; !ok {
			return ErrNotFound
		}
		if !seen[t] {
			seen[t] = true
			want = append(want, t)
		}
	}
	if s.loose {
		return nil
	}

	if s.readCacheVersion() == s.mf.Version {
		var missing []string
		for _, t := range want {
			if fi, err := os.Stat(filepath.Join(s.cacheDir, t+".srs")); err != nil || !fi.Mode().IsRegular() {
				missing = append(missing, t)
			}
		}
		if len(missing) == 0 {
			return nil
		}
		return s.extract(missing, nil)
	}

	// 版本不一致:缓存里现有的全刷一遍 + 这次要的。
	old := s.cachedTags()
	inOld := map[string]bool{}
	all := make([]string, 0, len(old)+len(want))
	for _, t := range old {
		inOld[t] = true
		if _, ok := s.mf.Files[t+".srs"]; ok {
			all = append(all, t)
		}
	}
	var drop []string
	for _, t := range old {
		if _, ok := s.mf.Files[t+".srs"]; !ok {
			drop = append(drop, t) // 新版本已经没有这个分类了
		}
	}
	for _, t := range want {
		if !inOld[t] {
			all = append(all, t)
		}
	}
	return s.extract(all, drop)
}

// extract 从归档里解出 want 这些分类(校验 sha256),全部成功后才逐个改名进缓存目录;
// drop 里的旧分类在改名完成后删掉。失败时只删临时目录,缓存目录原样不动。
func (s *Store) extract(want, drop []string) error {
	if err := os.MkdirAll(s.cacheDir, 0o755); err != nil {
		return fmt.Errorf("建规则库缓存目录失败:%w", err)
	}
	tmp, err := os.MkdirTemp(s.cacheDir, ".extract-")
	if err != nil {
		return fmt.Errorf("建规则库临时目录失败:%w", err)
	}
	defer os.RemoveAll(tmp)

	need := make(map[string]bool, len(want))
	for _, t := range want {
		need[t+".srs"] = true
	}
	got := 0
	total := len(need)
	if total > 0 {
		f, err := os.Open(filepath.Join(s.dir, ArchiveName))
		if err != nil {
			return fmt.Errorf("规则库归档读不到:%w", err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("%s 损坏:%w", ArchiveName, err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for got < total {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("%s 损坏:%w", ArchiveName, err)
			}
			name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
			if !need[name] {
				continue
			}
			if hdr.Typeflag != tar.TypeReg {
				return fmt.Errorf("%s 里的 %s 不是普通文件", ArchiveName, name)
			}
			if hdr.Size > MaxFileBytes {
				return fmt.Errorf("%s 里的 %s 太大(%d 字节)", ArchiveName, name, hdr.Size)
			}
			data, err := io.ReadAll(io.LimitReader(tr, MaxFileBytes+1))
			if err != nil {
				return fmt.Errorf("%s 损坏:%w", ArchiveName, err)
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != s.mf.Files[name] {
				return fmt.Errorf("%s 里 %s 的 sha256 与 %s 不符", ArchiveName, name, ManifestName)
			}
			if err := writeFileAtomic(filepath.Join(tmp, name), data, 0o644); err != nil {
				return fmt.Errorf("写规则库缓存临时文件失败:%w", err)
			}
			delete(need, name)
			got++
		}
	}
	if len(need) > 0 {
		missing := make([]string, 0, len(need))
		for name := range need {
			missing = append(missing, name)
		}
		sort.Strings(missing)
		return fmt.Errorf("%w: 归档里缺 %s", ErrNotFound, strings.Join(missing, ", "))
	}
	// 全部解完、哈希都对,才动缓存目录。
	for _, t := range want {
		if err := os.Rename(filepath.Join(tmp, t+".srs"), filepath.Join(s.cacheDir, t+".srs")); err != nil {
			return fmt.Errorf("写入规则库缓存失败:%w", err)
		}
	}
	for _, t := range drop {
		_ = os.Remove(filepath.Join(s.cacheDir, t+".srs"))
	}
	return s.writeCacheVersion()
}

func (s *Store) cacheVersionPath() string { return filepath.Join(s.cacheDir, CacheVersionName) }

// readCacheVersion 读缓存目录里的 .version(去掉首尾空白);没有或读不了返回空。
func (s *Store) readCacheVersion() string {
	b, err := os.ReadFile(s.cacheVersionPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// writeCacheVersion 原子写 .version(临时文件 + 改名),内容与 526 一致:版本号加一个换行。
func (s *Store) writeCacheVersion() error {
	tmp, err := os.CreateTemp(s.cacheDir, ".version-*")
	if err != nil {
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(s.mf.Version + "\n"); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	if err := os.Rename(name, s.cacheVersionPath()); err != nil {
		os.Remove(name)
		return fmt.Errorf("写 %s 失败:%w", CacheVersionName, err)
	}
	return nil
}

// cachedTags 列缓存目录里现有的分类名(看 *.srs,不看 .version)。
func (s *Store) cachedTags() []string {
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".srs") {
			continue
		}
		out = append(out, strings.TrimSuffix(e.Name(), ".srs"))
	}
	sort.Strings(out)
	return out
}

// writeFileAtomic 在目录里写一个临时文件、fsync 后改名成 name。
func writeFileAtomic(name string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(name)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, name); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// VerifyDir 逐成员核对一个发布目录(manifest.json + geodata.tar.gz):
// 归档里每个成员都要在清单里、sha256 对得上,清单里写的文件一个不能少。
// 启动自愈和清理旧根目录前的「新规则库校验通过」都走这里。
func VerifyDir(dir string) (*GeoManifest, error) {
	mf, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, ArchiveName))
	if err != nil {
		return nil, fmt.Errorf("规则库归档读不到:%w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s 损坏:%w", ArchiveName, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := make(map[string]bool, len(mf.Files))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s 损坏:%w", ArchiveName, err)
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		want, ok := mf.Files[name]
		if !ok {
			return nil, fmt.Errorf("%s 里有清单外的文件 %s", ArchiveName, name)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s 里的 %s 不是普通文件", ArchiveName, name)
		}
		if hdr.Size > MaxFileBytes {
			return nil, fmt.Errorf("%s 里的 %s 太大(%d 字节)", ArchiveName, name, hdr.Size)
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(tr, MaxFileBytes+1))
		if err != nil {
			return nil, fmt.Errorf("%s 损坏:%w", ArchiveName, err)
		}
		if n > MaxFileBytes {
			return nil, fmt.Errorf("%s 里的 %s 太大", ArchiveName, name)
		}
		if hex.EncodeToString(h.Sum(nil)) != want {
			return nil, fmt.Errorf("%s 里 %s 的 sha256 与 %s 不符", ArchiveName, name, ManifestName)
		}
		if seen[name] {
			return nil, fmt.Errorf("%s 里有重复的成员 %s", ArchiveName, name)
		}
		seen[name] = true
	}
	if len(seen) != len(mf.Files) {
		return nil, fmt.Errorf("%s 里少了 %d 个清单里的文件", ArchiveName, len(mf.Files)-len(seen))
	}
	return mf, nil
}
