package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/release"
)

// legacyGeoRetireFrom 是允许清掉旧布局残留目录 <root>/geodata 的最早版本。
//
// v1.1.581 及以前,随包规则库放在 <root>/geodata;v1.1.582 起改到 <root>/panel/server/resources/geodata
// (与上游 526 的包内布局一致)。526 原文的 update.sh 的 COMPONENTS 只有 node panel bin openwrt debian,
// 升级时不碰根 geodata/,于是旧目录会留在原地。
//
// 为什么不在第一个新布局版本(v1.1.582)就删:那一版的 `update.sh --rollback` 目标是 v1.1.581(旧布局),
// 回滚时 panel/ 被整个换成旧版(里面没有 server/resources/geodata),而根 geodata/ 不在 update.sh 的
// 替换清单里——旧版只能靠这个旧目录。从 v1.1.583 起 --rollback 的目标是 v1.1.582(已是新布局),
// 旧目录才清。
const legacyGeoRetireFrom = "v1.1.583"

// migrateLegacyGeoDir 在面板启动时(服务接请求之前)一次性清掉旧布局残留的 <root>/geodata。
// 返回是否删了旧目录。任何一条不满足都只记日志、不动旧目录:
//  1. 当前安装版本 ≥ legacyGeoRetireFrom(见上);
//  2. 新目录(geoDir)完整可用:geodata.json 能读、counts 非零、.srs 文件数不少于 counts 之和;
//  3. 旧目录里没有比随包更新的 Geo(比较两边 geodata.json 的 date):有的话先把旧的那份搬进新目录再删,
//     免得升级后规则库反而倒退(用户在面板里更新过 Geo 的场景)。
func migrateLegacyGeoDir(root, geoDir, version string, log *slog.Logger) bool {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if root == "" || geoDir == "" {
		return false
	}
	oldDir := filepath.Join(root, "geodata")
	if filepath.Clean(oldDir) == filepath.Clean(geoDir) {
		return false
	}
	if _, err := os.Stat(oldDir); err != nil {
		return false
	}
	if !versionAtLeast(version, legacyGeoRetireFrom) {
		return false
	}
	cur, ok := readGeoData(geoDir)
	if !ok || !geoDirComplete(geoDir, cur) {
		log.Warn("旧版规则库目录还在,但新目录的规则库不完整,先不清理", "old", oldDir, "new", geoDir)
		return false
	}
	if old, ok := readGeoData(oldDir); ok && geoNewer(old, cur) {
		if err := copyGeoFiles(oldDir, geoDir); err != nil {
			log.Warn("旧目录的规则库比随包的新,但搬不过来,先保留旧目录", "err", err)
			return false
		}
		log.Info("旧目录的规则库比随包的新,已搬进新目录", "version", old.Version, "date", old.Date)
	}
	if err := os.RemoveAll(oldDir); err != nil {
		log.Warn("清理旧版规则库目录失败", "dir", oldDir, "err", err)
		return false
	}
	log.Info("已清理旧版残留的规则库目录", "dir", oldDir)
	return true
}

func readGeoData(dir string) (release.GeoData, bool) {
	f, err := os.Open(filepath.Join(dir, release.GeoDataName))
	if err != nil {
		return release.GeoData{}, false
	}
	defer f.Close()
	g, err := release.ParseGeoData(f)
	if err != nil {
		return release.GeoData{}, false
	}
	return g, true
}

// geoDirComplete:geodata.json 说有多少类,目录里就至少有多少个 .srs(少了说明没解全/被截断)。
func geoDirComplete(dir string, g release.GeoData) bool {
	want := g.Counts.Geosite + g.Counts.Geoip
	if want <= 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".srs") {
			n++
		}
	}
	return n >= want
}

// geoNewer:旧目录的规则库版本不同、且日期更晚(YYYY-MM-DD 字典序即时间序)。
func geoNewer(old, cur release.GeoData) bool {
	if old.Version == cur.Version {
		return false
	}
	if old.Date == "" || cur.Date == "" {
		return false
	}
	return old.Date > cur.Date
}

// copyGeoFiles 把旧目录里的规则库文件(.srs 与 geodata.json)拷进新目录,覆盖同名文件。
func copyGeoFiles(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name != release.GeoDataName && !strings.HasSuffix(name, ".srs") {
			continue
		}
		if err := copyFile(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".migrating"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// versionAtLeast 比较两个形如 v1.1.583 的版本号(数值逐段比较);任何一边读不出数字就当不满足。
func versionAtLeast(v, min string) bool {
	a, ok1 := versionNums(v)
	b, ok2 := versionNums(min)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func versionNums(v string) ([]int, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return nil, false
	}
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}
