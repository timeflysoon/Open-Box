package store

import (
	"database/sql"
	"errors"
	"testing"
)

// BeginTx 提交后所有 key 一起生效并按 key 排序通知;事务里读得到本事务尚未提交的写入。
func TestTxCommitVisibleInsideAndNotifiesAfterCommit(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save("b", map[string]any{"v": 1}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	st.OnChange(func(name string) { seen = append(seen, name) })

	tx, err := st.BeginTx()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Save("a", map[string]any{"v": 10}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Save("b", map[string]any{"v": 20}); err != nil {
		t.Fatal(err)
	}
	if err := tx.PutSettingRaw("config/theme", "dark"); err != nil {
		t.Fatal(err)
	}
	// 事务内能读到刚写的数据
	var got map[string]any
	if ok, err := tx.Load("a", &got); err != nil || !ok || got["v"] != float64(10) {
		t.Fatalf("事务内应读到新值: ok=%v err=%v got=%v", ok, err, got)
	}
	if raw, ok, err := tx.SettingRaw("config/theme"); err != nil || !ok || raw != "dark" {
		t.Fatalf("事务内读原始设置失败: %q %v %v", raw, ok, err)
	}
	if len(seen) != 0 {
		t.Fatalf("提交前不应通知: %v", seen)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != "a" || seen[1] != "b" {
		t.Fatalf("提交后通知顺序应为 [a b],得到 %v", seen)
	}
	if ok, err := st.Load("b", &got); err != nil || !ok || got["v"] != float64(20) {
		t.Fatalf("提交后应读到新值: ok=%v err=%v got=%v", ok, err, got)
	}
	if raw, ok, err := st.SettingRaw("config/theme"); err != nil || !ok || raw != "dark" {
		t.Fatalf("提交后原始设置应可见: %q %v %v", raw, ok, err)
	}
}

// 事务中途失败后 Rollback:此前写过的 key 全部回滚,不通知 OnChange。
func TestTxRollbackRevertsAllKeysAndDoesNotNotify(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save("a", map[string]any{"v": 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("b", map[string]any{"v": 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw("config/keep", "old"); err != nil {
		t.Fatal(err)
	}
	if err := WithDB(dir, func(db *sql.DB) error {
		_, e := db.Exec(`CREATE TRIGGER fail_b BEFORE UPDATE ON app_storage
			WHEN NEW.key = 'openbox/b'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	st.OnChange(func(name string) { seen = append(seen, name) })

	tx, err := st.BeginTx()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Save("a", map[string]any{"v": 2}); err != nil {
		t.Fatal(err)
	}
	if err := tx.ReplaceRawPrefix("config/", map[string]string{"config/keep": "new", "config/extra": "x"}, nil); err != nil {
		t.Fatal(err)
	}
	err = tx.Save("b", map[string]any{"v": 2})
	if err == nil {
		t.Fatal("触发器的失败应让 Save 报错")
	}
	if rerr := tx.Rollback(); rerr != nil {
		t.Fatal(rerr)
	}
	if err := tx.Save("a", map[string]any{"v": 3}); !errors.Is(err, ErrTxDone) {
		t.Fatalf("回滚后继续用事务应返回 ErrTxDone,得到 %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("回滚不该通知 OnChange: %v", seen)
	}
	var a map[string]any
	if ok, err := st.Load("a", &a); err != nil || !ok || a["v"] != float64(1) {
		t.Fatalf("a 应回滚为 1: ok=%v err=%v a=%v", ok, err, a)
	}
	if raw, ok, err := st.SettingRaw("config/keep"); err != nil || !ok || raw != "old" {
		t.Fatalf("原始设置应回滚为 old: %q %v %v", raw, ok, err)
	}
	if _, ok, err := st.SettingRaw("config/extra"); err != nil || ok {
		t.Fatalf("回滚后不应留下新增设置: ok=%v err=%v", ok, err)
	}
}

// 事务期间普通写入会等事务结束后再落库,不会用旧快照覆盖事务写入。
func TestTxBlocksConcurrentStoreWrite(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save("a", map[string]any{"v": 1}); err != nil {
		t.Fatal(err)
	}
	tx, err := st.BeginTx()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Save("a", map[string]any{"v": 2}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		// 模拟并发写:阻塞到事务结束,再写自己的值
		done <- st.Update("a", &map[string]any{}, func() error { return nil })
	}()
	select {
	case err := <-done:
		t.Fatalf("事务未结束前普通写入不应完成: %v", err)
	default:
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
