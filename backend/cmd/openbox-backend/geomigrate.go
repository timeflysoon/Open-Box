package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
	"github.com/timeflysoon/Open-Box/backend/internal/update"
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

// migrateLegacyGeoDir 在面板启动时清掉旧布局残留的 <root>/geodata(一次性)。返回是否删了。
// 三个条件缺一不可,任何一条不满足都只记日志、不动旧目录:
//  1. 当前安装版本 ≥ legacyGeoRetireFrom(见上);
//  2. 新规则库(526 布局)逐成员核对 sha256 通过:manifest.json 能读、geodata.tar.gz 里每个成员
//     都在清单里且哈希对得上、清单里写的一个不少(geodata.VerifyDir);
//  3. 本次升级的 journal 已是 healthy(journalHealthy;没有 journal 的 update.sh 升级路径传 true)。
//     旧版面板自更新还没自检完 / 已回滚时不能删 —— 回滚回旧版本还要用旧目录。
func migrateLegacyGeoDir(root, geoDir, version string, journalHealthy bool, log *slog.Logger) bool {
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
	if !journalHealthy {
		log.Info("本次升级的 journal 还不是 healthy,先不清理旧规则库目录", "old", oldDir)
		return false
	}
	if _, err := geodata.VerifyDir(geoDir); err != nil {
		log.Warn("新规则库校验没通过,先不清理旧规则库目录", "old", oldDir, "new", geoDir, "err", err)
		return false
	}
	if err := os.RemoveAll(oldDir); err != nil {
		log.Warn("清理旧版规则库目录失败", "dir", oldDir, "err", err)
		return false
	}
	log.Info("已清理旧版残留的规则库目录", "dir", oldDir)
	return true
}

// journalAllowsGeoRetire 看 <data>/update/journal.json 能不能作为「本次升级已 healthy」的依据:
//   - 没有 journal(update.sh 升级 / 新装):true;
//   - status == healthy:true;
//   - 其余(restarting / committing / rolled-back / failed):false。
func journalAllowsGeoRetire(journalPath string) bool {
	j, err := update.ReadJournal(journalPath)
	if err != nil {
		return false
	}
	if j == nil {
		return true
	}
	return j.Status == update.JournalHealthy
}

// waitJournalThenRetireLegacyGeo 在后台等 recoverUpdate 把 journal 写成 healthy(旧版面板自更新后
// 的启动自检是并发的),再按 migrateLegacyGeoDir 的条件清旧目录。等不到就这次不删。
func waitJournalThenRetireLegacyGeo(ctx context.Context, cfg system.Config, version string, log *slog.Logger) {
	journal := filepath.Join(cfg.DataDir, "update", update.JournalName)
	deadline := time.Now().Add(90 * time.Second)
	for {
		j, err := update.ReadJournal(journal)
		if err != nil {
			log.Warn("读升级日志失败,先不清理旧规则库目录", "err", err)
			return
		}
		if j == nil || j.Status == update.JournalHealthy {
			migrateLegacyGeoDir(cfg.InstallRoot, cfg.GeoDir, version, true, log)
			return
		}
		if j.Status == update.JournalRolledBack || j.Status == update.JournalFailed {
			migrateLegacyGeoDir(cfg.InstallRoot, cfg.GeoDir, version, false, log)
			return
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			log.Info("升级日志还没到 healthy,这次不清理旧规则库目录", "status", j.Status)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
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
