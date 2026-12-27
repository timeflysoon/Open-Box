package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// synchronizedBuffer 供后台维护循环的单测并发写日志、主测试协程同时读日志；
// bytes.Buffer 本身不是并发安全的，CI 的 -race 会报数据竞争。
type synchronizedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *synchronizedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *synchronizedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureSlog() (*slog.Logger, *synchronizedBuffer) {
	buf := &synchronizedBuffer{}
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

func pragmaInt(t *testing.T, db *sql.DB, q string) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow(q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func pragmaText(t *testing.T, db *sql.DB, q string) string {
	t.Helper()
	var v string
	if err := db.QueryRow(q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestSQLitePRAGMAsAndFreshAutoVacuum(t *testing.T) {
	t.Setenv("OPENBOX_STORE_JOURNAL", "")
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save("profile", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := pragmaText(t, db, `PRAGMA journal_mode`); got != "wal" {
		t.Fatalf("journal_mode=%q, want wal", got)
	}
	if got := pragmaInt(t, db, `PRAGMA cache_size`); got != -8000 {
		t.Fatalf("cache_size=%d, want -8000 (8 MiB)", got)
	}
	if got := pragmaInt(t, db, `PRAGMA temp_store`); got != 2 {
		t.Fatalf("temp_store=%d, want 2 (MEMORY)", got)
	}
	if got := pragmaInt(t, db, `PRAGMA synchronous`); got != 1 {
		t.Fatalf("synchronous=%d, want 1 (NORMAL)", got)
	}
	if got := pragmaInt(t, db, `PRAGMA wal_autocheckpoint`); got != 1000 {
		t.Fatalf("wal_autocheckpoint=%d, want 1000", got)
	}
	if got := pragmaInt(t, db, `PRAGMA busy_timeout`); got != 60000 {
		t.Fatalf("busy_timeout=%d, want 60000", got)
	}
	if got := pragmaInt(t, db, `PRAGMA auto_vacuum`); got != 2 {
		t.Fatalf("fresh auto_vacuum=%d, want 2 (INCREMENTAL)", got)
	}
	// 重新打开同库仍是 INCREMENTAL，不重复改写旧库。
	db2, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := pragmaInt(t, db2, `PRAGMA auto_vacuum`); got != 2 {
		t.Fatalf("reopen auto_vacuum=%d, want 2", got)
	}
}

func TestMaintainWALTruncateAndDataKept(t *testing.T) {
	t.Setenv("OPENBOX_STORE_JOURNAL", "")
	dir := t.TempDir()
	holder, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 2<<20)
	if err := s.Save("profile", map[string]any{"big": big}); err != nil {
		t.Fatal(err)
	}
	wd := filepath.Join(dir, DBFileName+"-wal")
	before, err := os.Stat(wd)
	if err != nil {
		t.Fatalf("WAL 未生成: %v", err)
	}
	if before.Size() <= 4<<20 {
		t.Logf("WAL 大小 %d 未超默认 4MiB，改用低阈值触发", before.Size())
	}
	log, _ := captureSlog()
	res, err := Maintain(context.Background(), dir, MaintenanceOptions{
		WALOnly:           true,
		WALThresholdBytes: 1,
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	if !res.WALTruncated {
		t.Fatal("WAL 超过阈值但没有截断")
	}
	after, err := os.Stat(wd)
	if err == nil && after.Size() != 0 {
		t.Fatalf("WAL 截断后大小=%d, want 0", after.Size())
	}
	var got map[string]any
	found, err := s.Load("profile", &got)
	if err != nil || !found || got["big"] != big {
		t.Fatalf("WAL 截断后数据丢失: found=%v err=%v", found, err)
	}
	// 未超阈值不做截断。
	if err := s.Save("profile", map[string]any{"big": "small"}); err != nil {
		t.Fatal(err)
	}
	if res, err := Maintain(context.Background(), dir, MaintenanceOptions{
		WALOnly:           true,
		WALThresholdBytes: 1 << 60,
	}, log); err != nil || res.WALTruncated {
		t.Fatalf("低于阈值不应截断: res=%+v err=%v", res, err)
	}
}

func TestMaintainIncrementalVacuum(t *testing.T) {
	t.Setenv("OPENBOX_STORE_JOURNAL", "")
	dir := t.TempDir()
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if err := WithDB(dir, func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		blob := strings.Repeat("a", 32<<10)
		for i := 0; i < 160; i++ {
			if _, err := tx.Exec(`INSERT INTO app_storage(key,value) VALUES(?,?)`, fmt.Sprintf("openbox/row-%d", i), blob); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		_, err = db.Exec(`DELETE FROM app_storage WHERE key LIKE 'openbox/row-%'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := pragmaInt(t, db, `PRAGMA freelist_count`)
	pageSize := pragmaInt(t, db, `PRAGMA page_size`)
	t.Logf("before freelist=%d page_size=%d bytes=%d", before, pageSize, before*pageSize)
	if before == 0 {
		t.Fatal("构造 freelist 失败")
	}
	// 用小阈值覆盖逻辑；默认常量另在下方断言。
	log, _ := captureSlog()
	res, err := Maintain(context.Background(), dir, MaintenanceOptions{
		MinFreelistBytes:       1,
		IncrementalVacuumPages: 20,
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IncrementalVacuumed || !res.WALTruncated {
		t.Fatalf("应执行 incremental_vacuum+checkpoint: %+v", res)
	}
	after := pragmaInt(t, db, `PRAGMA freelist_count`)
	if after >= before {
		t.Fatalf("incremental_vacuum 后 freelist 未下降: %d -> %d", before, after)
	}
	if DefaultMinFreelistBytes != 8<<20 || DefaultIncrementalVacuumPages != 2000 ||
		DefaultWALThresholdBytes != 4<<20 || DefaultVacuumMinFreelistBytes != 32<<20 {
		t.Fatalf("默认常量偏离 526: wal=%d minFree=%d pages=%d vacuumMin=%d",
			DefaultWALThresholdBytes, DefaultMinFreelistBytes, DefaultIncrementalVacuumPages, DefaultVacuumMinFreelistBytes)
	}
	db.Close()
}

func makeLegacyDatabase(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, DBFileName)
	raw, err := sql.Open("sqlite", "file:"+p+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	blob := strings.Repeat("z", 20<<10)
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`CREATE TABLE legacy_blob(id INTEGER PRIMARY KEY, b TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 160; i++ {
		if _, err := tx.Exec(`INSERT INTO legacy_blob(b) VALUES(?)`, blob); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DELETE FROM legacy_blob`); err != nil {
		t.Fatal(err)
	}
	if got := pragmaInt(t, raw, `PRAGMA auto_vacuum`); got != 0 {
		t.Fatalf("legacy auto_vacuum=%d, want 0", got)
	}
}

func TestMaintainLegacyVacuumDiskGuardsAndMigration(t *testing.T) {
	t.Setenv("OPENBOX_STORE_JOURNAL", "")
	dir := t.TempDir()
	makeLegacyDatabase(t, dir)
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	log, buf := captureSlog()
	// 数据库分区不足。
	res, err := Maintain(context.Background(), dir, MaintenanceOptions{
		VacuumMinFreelistBytes: 1,
		VacuumMinFreelistRatio: 0.01,
		VacuumExtraDiskBytes:   1,
		AvailableDisk:          func(string) (int64, bool) { return 1, true },
		TempDir:                func(string) string { return "" },
	}, log)
	if err != nil || res.Vacuumed {
		t.Fatalf("磁盘不足应跳过: res=%+v err=%v", res, err)
	}
	if !strings.Contains(buf.String(), "数据库分区可用空间不足") {
		t.Fatalf("缺数据库分区不足日志: %s", buf.String())
	}
	if got := pragmaInt(t, sdbMust(t, dir), `PRAGMA auto_vacuum`); got != 0 {
		t.Fatalf("跳过 VACUUM 后 auto_vacuum=%d, want 0", got)
	}

	// 临时目录不足（数据库分区充足）。
	buf.Reset()
	res, err = Maintain(context.Background(), dir, MaintenanceOptions{
		VacuumMinFreelistBytes: 1,
		VacuumMinFreelistRatio: 0.01,
		VacuumExtraDiskBytes:   1,
		AvailableDisk: func(path string) (int64, bool) {
			if path == "/fake/sqlite-tmp" {
				return 1, true
			}
			return 1 << 40, true
		},
		TempDir: func(string) string { return "/fake/sqlite-tmp" },
	}, log)
	if err != nil || res.Vacuumed {
		t.Fatalf("临时目录不足应跳过: res=%+v err=%v", res, err)
	}
	if !strings.Contains(buf.String(), "临时目录 /fake/sqlite-tmp 可用空间不足") {
		t.Fatalf("缺临时目录不足日志: %s", buf.String())
	}
	if got := pragmaInt(t, sdbMust(t, dir), `PRAGMA auto_vacuum`); got != 0 {
		t.Fatalf("跳过 VACUUM 后 auto_vacuum=%d, want 0", got)
	}

	// 两个分区都够：迁移成功并写日志。
	buf.Reset()
	res, err = Maintain(context.Background(), dir, MaintenanceOptions{
		VacuumMinFreelistBytes: 1,
		VacuumMinFreelistRatio: 0.01,
		VacuumExtraDiskBytes:   1,
		AvailableDisk:          func(string) (int64, bool) { return 1 << 40, true },
		TempDir:                func(string) string { return dir },
	}, log)
	if err != nil || !res.Vacuumed {
		t.Fatalf("应完成 VACUUM 迁移: res=%+v err=%v log=%s", res, err, buf.String())
	}
	if !strings.Contains(buf.String(), "已完成存量 SQLite 空洞回收并切换为 INCREMENTAL 模式") {
		t.Fatalf("缺迁移成功日志: %s", buf.String())
	}
	if got := pragmaInt(t, sdbMust(t, dir), `PRAGMA auto_vacuum`); got != 2 {
		t.Fatalf("迁移后 auto_vacuum=%d, want 2", got)
	}
}

func sdbMust(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestMigrateToIncrementalRollsBackOnVacuumFailure(t *testing.T) {
	dir := t.TempDir()
	makeLegacyDatabase(t, dir)
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := pragmaInt(t, db, `PRAGMA auto_vacuum`); got != 0 {
		t.Fatalf("前置库 auto_vacuum=%d, want 0 (NONE)", got)
	}
	boom := errors.New("vacuum boom")
	exec := func(c context.Context, q string) error {
		if q == `VACUUM;` {
			return boom
		}
		_, err := db.ExecContext(c, q)
		return err
	}
	if err := migrateToIncrementalWith(context.Background(), db, exec); !errors.Is(err, boom) {
		t.Fatalf("want vacuum error, got %v", err)
	}
	if got := pragmaInt(t, db, `PRAGMA auto_vacuum`); got != 0 {
		t.Fatalf("VACUUM 失败后 auto_vacuum=%d, want 0 (NONE)", got)
	}
	if got := pragmaInt(t, db, `PRAGMA temp_store`); got != 2 {
		t.Fatalf("VACUUM 失败后 temp_store=%d, want 2 (MEMORY)", got)
	}
}

func TestRunMaintenanceLoopLogsErrorsAndStops(t *testing.T) {
	root := t.TempDir()
	notDir := filepath.Join(root, "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, buf := captureSlog()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runMaintenanceLoop(ctx, notDir, log, MaintenanceOptions{}, maintenanceLoopTiming{
			initialDelay: 10 * time.Millisecond, walInterval: 10 * time.Millisecond, fullInterval: 15 * time.Millisecond,
			walTimeout: 50 * time.Millisecond, fullTimeout: 50 * time.Millisecond,
		})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s := buf.String()
		if strings.Contains(s, "SQLite WAL 后台截断告警") && strings.Contains(s, "SQLite 后台维护告警") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("维护循环 ctx 取消后未退出")
	}
	got := buf.String()
	if !strings.Contains(got, "SQLite WAL 后台截断告警") || !strings.Contains(got, "SQLite 后台维护告警") {
		t.Fatalf("缺循环错误日志: %s", got)
	}
}
