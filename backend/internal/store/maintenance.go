package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 526 的 SQLite 后台维护参数（storage.MaintainWithOptions 默认值）。
const (
	DefaultMaintenanceInitialDelay       = 120 * time.Second
	DefaultWALTruncateInterval           = 10 * time.Minute
	DefaultMaintenanceInterval           = 24 * time.Hour
	DefaultWALMaintenanceTimeout         = 30 * time.Second
	DefaultFullMaintenanceTimeout        = 180 * time.Second
	DefaultWALThresholdBytes       int64 = 4 << 20
	DefaultMinFreelistBytes        int64 = 8 << 20
	DefaultIncrementalVacuumPages        = 2000
	DefaultVacuumMinFreelistBytes  int64 = 32 << 20
	DefaultVacuumMinFreelistRatio        = 0.3
	DefaultVacuumExtraDiskBytes    int64 = 32 << 20
)

// MaintenanceOptions 控制一次 SQLite 后台维护。零值字段使用 526 的默认值。
type MaintenanceOptions struct {
	WALOnly                bool
	WALThresholdBytes      int64
	MinFreelistBytes       int64
	IncrementalVacuumPages int
	VacuumMinFreelistBytes int64
	VacuumMinFreelistRatio float64
	VacuumExtraDiskBytes   int64
	AvailableDisk          func(path string) (int64, bool)
	TempDir                func(dbPath string) string
}

// MaintenanceResult 表示本轮实际做过的维护动作。
type MaintenanceResult struct {
	WALTruncated        bool
	IncrementalVacuumed bool
	Vacuumed            bool
}

func (o MaintenanceOptions) withDefaults() MaintenanceOptions {
	if o.WALThresholdBytes <= 0 {
		o.WALThresholdBytes = DefaultWALThresholdBytes
	}
	if o.MinFreelistBytes <= 0 {
		o.MinFreelistBytes = DefaultMinFreelistBytes
	}
	if o.IncrementalVacuumPages <= 0 {
		o.IncrementalVacuumPages = DefaultIncrementalVacuumPages
	}
	if o.VacuumMinFreelistBytes <= 0 {
		o.VacuumMinFreelistBytes = DefaultVacuumMinFreelistBytes
	}
	if o.VacuumMinFreelistRatio <= 0 {
		o.VacuumMinFreelistRatio = DefaultVacuumMinFreelistRatio
	}
	if o.VacuumExtraDiskBytes <= 0 {
		o.VacuumExtraDiskBytes = DefaultVacuumExtraDiskBytes
	}
	if o.AvailableDisk == nil {
		o.AvailableDisk = defaultAvailableDiskBytes
	}
	if o.TempDir == nil {
		o.TempDir = effectiveSQLiteTempDir
	}
	return o
}

// Maintain 在 dir 上执行一轮 526 等价维护：
//   - WALOnly：只检查 -wal 大小，超过阈值就 wal_checkpoint(TRUNCATE)；
//   - 全量：空闲页 >= 8 MiB 且 auto_vacuum=INCREMENTAL 时 incremental_vacuum(2000)；
//   - 存量旧库 auto_vacuum=NONE、空闲页 >= 32 MiB 且占比 >= 30% 时，检查数据库分区
//     与临时目录可用空间后做一次带 VACUUM 的 INCREMENTAL 迁移。
func Maintain(ctx context.Context, dir string, opts MaintenanceOptions, log *slog.Logger) (MaintenanceResult, error) {
	var res MaintenanceResult
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	opts = opts.withDefaults()
	db, err := openDB(dir)
	if err != nil {
		return res, err
	}
	defer db.Close()
	return maintainOnDB(ctx, db, filepath.Join(dir, DBFileName), dir, opts, log)
}

func maintainOnDB(ctx context.Context, db *sql.DB, dbPath, dir string, opts MaintenanceOptions, log *slog.Logger) (MaintenanceResult, error) {
	var res MaintenanceResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if fi, err := os.Stat(dbPath + "-wal"); err == nil && fi.Size() > opts.WALThresholdBytes {
		if checkpointWALTruncate(ctx, db, log) {
			res.WALTruncated = true
		}
	}
	if opts.WALOnly {
		return res, nil
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	var pageCount, freelist, pageSize, autoVacuum int64
	for _, q := range []struct {
		sql string
		dst *int64
	}{
		{`PRAGMA page_count`, &pageCount},
		{`PRAGMA freelist_count`, &freelist},
		{`PRAGMA page_size`, &pageSize},
		{`PRAGMA auto_vacuum`, &autoVacuum},
	} {
		if err := db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return res, fmt.Errorf("store: 维护查询 %s 失败: %w", q.sql, err)
		}
	}
	freelistBytes := freelist * pageSize
	switch autoVacuum {
	case 2: // INCREMENTAL
		if freelistBytes >= opts.MinFreelistBytes {
			stmt := fmt.Sprintf(`PRAGMA incremental_vacuum(%d);`, opts.IncrementalVacuumPages)
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return res, fmt.Errorf("store: SQLite 增量空洞回收失败: %w", err)
			}
			res.IncrementalVacuumed = true
			if checkpointWALTruncate(ctx, db, log) {
				res.WALTruncated = true
			}
		}
	case 0: // NONE：只有空闲页足够多时才一次性迁移，避免频繁重写整库
		if pageCount <= 0 || freelistBytes < opts.VacuumMinFreelistBytes ||
			float64(freelist)/float64(pageCount) < opts.VacuumMinFreelistRatio {
			return res, nil
		}
		dbSize := pageCount * pageSize
		if st, err := os.Stat(dbPath); err == nil && st.Size() > dbSize {
			dbSize = st.Size()
		}
		need := int64(math.Ceil(float64(dbSize)*1.2)) + opts.VacuumExtraDiskBytes
		if avail, ok := opts.AvailableDisk(dir); !ok || avail < need {
			logWarn(log, "[storage] 跳过 SQLite VACUUM 空洞回收：数据库分区可用空间不足（需要 %d MB，当前可用 %d MB）", need>>20, maxInt64(avail, 0)>>20)
			return res, nil
		}
		tempDir := strings.TrimSpace(opts.TempDir(dbPath))
		if tempDir != "" && filepath.Clean(tempDir) != filepath.Clean(dir) {
			if avail, ok := opts.AvailableDisk(tempDir); !ok || avail < need {
				logWarn(log, "[storage] 跳过 SQLite VACUUM 空洞回收：临时目录 %s 可用空间不足（需要 %d MB，当前可用 %d MB）", tempDir, need>>20, maxInt64(avail, 0)>>20)
				return res, nil
			}
		}
		if err := migrateToIncremental(ctx, db); err != nil {
			return res, err
		}
		res.Vacuumed = true
		if checkpointWALTruncate(ctx, db, log) {
			res.WALTruncated = true
		}
		logInfo(log, "[storage] 已完成存量 SQLite 空洞回收并切换为 INCREMENTAL 模式（回收前空闲 %d MB）", freelistBytes>>20)
	}
	return res, nil
}

// migrateToIncremental 对齐 526 MaintainWithOptions.func2：临时表放文件、切
// auto_vacuum=INCREMENTAL 后 VACUUM；VACUUM 失败把 auto_vacuum 回退为 NONE。
func migrateToIncremental(ctx context.Context, db *sql.DB) error {
	return migrateToIncrementalWith(ctx, db, func(c context.Context, q string) error {
		_, err := db.ExecContext(c, q)
		return err
	})
}

func migrateToIncrementalWith(ctx context.Context, db *sql.DB, exec func(context.Context, string) error) error {
	if err := exec(ctx, `PRAGMA temp_store = FILE;`); err != nil {
		return fmt.Errorf("store: 设置 SQLite 临时表位置失败: %w", err)
	}
	restoreTemp := func() {
		_ = exec(context.Background(), `PRAGMA temp_store = MEMORY;`)
	}
	if err := exec(ctx, `PRAGMA auto_vacuum = INCREMENTAL;`); err != nil {
		restoreTemp()
		return fmt.Errorf("store: 切换 SQLite INCREMENTAL 模式失败: %w", err)
	}
	if err := exec(ctx, `VACUUM;`); err != nil {
		_ = exec(context.Background(), `PRAGMA auto_vacuum = NONE;`)
		restoreTemp()
		return fmt.Errorf("store: SQLite VACUUM 空洞回收失败: %w", err)
	}
	restoreTemp()
	return nil
}

func checkpointWALTruncate(ctx context.Context, db *sql.DB, log *slog.Logger) bool {
	rows, err := db.QueryContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE);`)
	if err != nil {
		logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 失败: %v", err)
		return false
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 失败: %v", err)
		} else {
			logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 失败: 没有返回结果")
		}
		return false
	}
	var busy, logPages, checkpointed int64
	if err := rows.Scan(&busy, &logPages, &checkpointed); err != nil {
		logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 失败: %v", err)
		return false
	}
	if err := rows.Err(); err != nil {
		logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 失败: %v", err)
		return false
	}
	if busy != 0 || checkpointed != logPages {
		logWarn(log, "[storage] WAL checkpoint(TRUNCATE) 未完全截断 (busy=%d, log=%d, checkpointed=%d)", busy, logPages, checkpointed)
		return false
	}
	return true
}

// effectiveSQLiteTempDir 对齐 526：SQLITE_TMPDIR、TMPDIR 优先，其次
// /var/tmp、/usr/tmp、/tmp；只返回实际存在的目录，找不到返回空串。
func effectiveSQLiteTempDir(string) string {
	for _, key := range []string{"SQLITE_TMPDIR", "TMPDIR"} {
		d := strings.TrimSpace(os.Getenv(key))
		if d == "" {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return filepath.Clean(d)
		}
	}
	for _, d := range []string{"/var/tmp", "/usr/tmp", "/tmp"} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return filepath.Clean(d)
		}
	}
	return ""
}

func logWarn(log *slog.Logger, format string, args ...any) {
	if log != nil {
		log.Warn(fmt.Sprintf(format, args...))
	}
}

func logInfo(log *slog.Logger, format string, args ...any) {
	if log != nil {
		log.Info(fmt.Sprintf(format, args...))
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// RunMaintenanceLoop 启动 526 等价的 SQLite 后台维护：
//   - 启动 120s 后先做一次全量维护（180s 超时）；
//   - 之后每 10 分钟检查一次 WAL 截断（30s 超时），每 24 小时全量维护（180s 超时）；
//   - ctx 取消即退出。
func RunMaintenanceLoop(ctx context.Context, dir string, log *slog.Logger) {
	runMaintenanceLoop(ctx, dir, log, MaintenanceOptions{}, maintenanceLoopTiming{})
}

type maintenanceLoopTiming struct {
	initialDelay time.Duration
	walInterval  time.Duration
	fullInterval time.Duration
	walTimeout   time.Duration
	fullTimeout  time.Duration
}

func (t maintenanceLoopTiming) withDefaults() maintenanceLoopTiming {
	if t.initialDelay <= 0 {
		t.initialDelay = DefaultMaintenanceInitialDelay
	}
	if t.walInterval <= 0 {
		t.walInterval = DefaultWALTruncateInterval
	}
	if t.fullInterval <= 0 {
		t.fullInterval = DefaultMaintenanceInterval
	}
	if t.walTimeout <= 0 {
		t.walTimeout = DefaultWALMaintenanceTimeout
	}
	if t.fullTimeout <= 0 {
		t.fullTimeout = DefaultFullMaintenanceTimeout
	}
	return t
}

func runMaintenanceLoop(ctx context.Context, dir string, log *slog.Logger, base MaintenanceOptions, timing maintenanceLoopTiming) {
	if ctx == nil {
		ctx = context.Background()
	}
	timing = timing.withDefaults()
	phase := func(opts MaintenanceOptions, timeout time.Duration, alert string) {
		c, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if _, err := Maintain(c, dir, opts, log); err != nil && ctx.Err() == nil {
			logWarn(log, "%s: %v", alert, err)
		}
	}
	runWAL := func() {
		opts := base
		opts.WALOnly = true
		phase(opts, timing.walTimeout, "[storage] SQLite WAL 后台截断告警")
	}
	runFull := func() {
		opts := base
		opts.WALOnly = false
		phase(opts, timing.fullTimeout, "[storage] SQLite 后台维护告警")
	}

	initial := time.NewTimer(timing.initialDelay)
	select {
	case <-ctx.Done():
		if !initial.Stop() {
			<-initial.C
		}
		return
	case <-initial.C:
	}
	runFull()

	walTick := time.NewTicker(timing.walInterval)
	defer walTick.Stop()
	fullTick := time.NewTicker(timing.fullInterval)
	defer fullTick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-walTick.C:
			runWAL()
		case <-fullTick.C:
			runFull()
		}
	}
}
