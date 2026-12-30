package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// repairGeoLayout 在启动时把「旧版面板自更新」留下的安装修成 526 布局。
//
// 这是 main 独有的旧布局迁移兼容(526 没有这段:上游从没有过根 geodata/ 的布局),不是新例外。
//
// 背景:v1.1.501–581 的面板内更新(backend/internal/update 的 replaceList)换的是
// bin / panel/dist / geodata(根) / openwrt / debian。新包没有根 geodata,新布局目录
// panel/server/resources/geodata 又不在旧清单里 —— 旧版面板自更新到新包后,新二进制起来
// 找不到规则库(真机复现:.5 v1.1.581 → v1.1.582 后 update/status 没有 geo 字段、
// /api/openbox/rulesets/entries 报「随包规则库目录不存在」)。
//
// 选源(按新旧,不按固定顺序):
//  1. 暂存 data/update/<当前版本>/panel/server/resources/geodata —— 旧版 commit 没搬走的新包原样;
//  2. 旧根 <root>/geodata —— 旧布局:geodata.json + 散 .srs。
//
// 两个都可用时取 date 较新的(date 相同取暂存新包),免得用户在面板里更新过的 Geo 被降级。
// 落盘:先在 geoDir 的父目录建临时目录,按 manifest 逐成员核对 sha256,全部通过后原子改名成 geoDir;
// 中途断电 / 磁盘不足只清临时目录,源数据一律不动,下次启动重来。
// 两个源都不可用:返回 false,调用方只记日志,面板照常启动。
func repairGeoLayout(root, geoDir, dataDir, version string, log *slog.Logger) bool {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if geoDir == "" {
		return false
	}
	if _, err := geodata.VerifyDir(geoDir); err == nil {
		return false // 已经是好的 526 布局,不用修
	}
	stagingDir := ""
	if version != "" && dataDir != "" {
		stagingDir = filepath.Join(dataDir, "update", version, "panel", "server", "resources", "geodata")
	}
	oldDir := ""
	if root != "" {
		oldDir = filepath.Join(root, "geodata")
	}

	type candidate struct {
		kind string // "staging" | "oldroot"
		date time.Time
	}
	var cands []candidate
	if mf, err := geodata.VerifyDir(stagingDir); err == nil {
		if t, err := time.Parse(time.RFC3339, mf.Date); err == nil {
			cands = append(cands, candidate{"staging", t})
		}
	}
	if mf, err := geodata.ReadLegacyDir(oldDir); err == nil {
		if t, err := time.Parse(time.RFC3339, mf.Date); err == nil {
			cands = append(cands, candidate{"oldroot", t})
		}
	}
	if len(cands) == 0 {
		log.Error("随包规则库缺失或损坏,且没有可用的旧布局规则库可以迁移;面板继续启动,但规则集相关功能不可用",
			"geoDir", geoDir, "staging", stagingDir, "old", oldDir)
		return false
	}
	// date 较新的优先;相同取暂存新包(候选按 staging、oldroot 的顺序加进来,严格大于才替换)。
	pick := cands[0]
	for _, c := range cands[1:] {
		if c.date.After(pick.date) {
			pick = c
		}
	}

	if err := os.MkdirAll(filepath.Dir(geoDir), 0o755); err != nil {
		log.Error("建规则库父目录失败,先不迁移", "err", err)
		return false
	}
	tmp, err := os.MkdirTemp(filepath.Dir(geoDir), ".geodata-repair-")
	if err != nil {
		log.Error("建规则库临时目录失败,先不迁移", "err", err)
		return false
	}
	defer os.RemoveAll(tmp)

	switch pick.kind {
	case "staging":
		for _, name := range []string{geodata.ManifestName, geodata.ArchiveName, "SOURCE.txt", "LICENSE"} {
			if err := copyFileIfExists(filepath.Join(stagingDir, name), filepath.Join(tmp, name)); err != nil {
				log.Error("从暂存目录拷规则库失败,先不迁移", "err", err)
				return false
			}
		}
	case "oldroot":
		if _, err := geodata.BuildFromDir(oldDir, tmp); err != nil {
			log.Error("从旧规则库目录转换失败,先不迁移", "err", err)
			return false
		}
	}
	// 逐成员核对 sha256(暂存拷过来的 / 刚转出来的),通过才替换。
	if _, err := geodata.VerifyDir(tmp); err != nil {
		log.Error("迁移出的规则库校验没通过,先不迁移", "err", err)
		return false
	}
	if err := os.RemoveAll(geoDir); err != nil {
		log.Error("清掉损坏的规则库目录失败,先不迁移", "err", err)
		return false
	}
	if err := os.Rename(tmp, geoDir); err != nil {
		log.Error("规则库迁移改名失败,先不迁移", "err", err)
		return false
	}
	log.Info("已把随包规则库迁移成 526 布局", "from", pick.kind, "dir", geoDir, "date", pick.date.Format(time.RFC3339))
	return true
}

// copyFileIfExists 拷一个文件(源不存在就跳过)。
func copyFileIfExists(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
