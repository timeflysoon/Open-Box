package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// 与官方的 app_storage 结构互操作。真机表结构:
//
//	CREATE TABLE app_storage (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL)
//
// key 用 openbox/ 前缀,value 是 JSON 字符串。这里钉住 key 映射、读写、文件位置。
func TestSQLiteCompatWithOfficialSchema(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close() })

	if got := storageKey("profile"); got != "openbox/profile" {
		t.Fatalf("profile → %q,想要 openbox/profile", got)
	}
	// 这个 key 在官方库里不带前缀
	if got := storageKey("background-image"); got != "__background_image__" {
		t.Fatalf("background-image → %q", got)
	}

	if err := s.Save("profile", map[string]any{"mode": "hijack"}); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	found, err := s.Load("profile", &got)
	if err != nil || !found || got["mode"] != "hijack" {
		t.Fatalf("读回失败: found=%v got=%v err=%v", found, got, err)
	}

	// 必须能用官方那个 key 直接查到 —— 这是「与官方共用一个库」的实质
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT value FROM app_storage WHERE key='openbox/profile'`).Scan(&raw); err != nil {
		t.Fatalf("按官方 key 查不到: %v", err)
	}
	if raw != `{"mode":"hijack"}` {
		t.Fatalf("value 应是紧凑 JSON,实际 %s", raw)
	}

	if _, err := os.Stat(filepath.Join(dir, DBFileName)); err != nil {
		t.Fatalf("库文件不是 %s: %v", DBFileName, err)
	}

	if err := s.Delete("profile"); err != nil {
		t.Fatal(err)
	}
	if found, _ := s.Load("profile", &got); found {
		t.Fatal("删掉后不该还读得到")
	}
}

// Clear 删 openbox/ 前缀下的业务 key + 面板设置行(config/*),但不动别的行、也不动 keep 里的名字。
//
// 历史:这条测试原先断言「官方自己的 config/* 不该被清掉」——那时面板设置只存在 main 自己的聚合行
// openbox/web-settings 里,config/* 是官方独有的。现在 main 与官方一样一键一行写 config/*,
// 若恢复出厂不清它们,重置后 GET 又把这些行读回来,「恢复出厂设置」对面板设置就等于没生效。
func TestClearOnlyTouchesOwnKeys(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close() })

	if err := s.Save("profile", map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("groups", []any{}); err != nil {
		t.Fatal(err)
	}
	// 面板设置行(与官方同一批):普通键要清掉,名字带 password 的保留
	db, err := sdb(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO app_storage(key,value) VALUES('config/theme-mode','"dark"'),('config/access-password','pw')`); err != nil {
		t.Fatal(err)
	}

	kept, err := s.Clear("groups")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0] != "profile" {
		t.Fatalf("应只删 profile,实际 %v", kept)
	}
	if found, _ := s.Load("groups", &[]any{}); !found {
		t.Fatal("keep 里的不该被删")
	}
	var theme, pw int
	if err := db.QueryRow(`SELECT count(*) FROM app_storage WHERE key='config/theme-mode'`).Scan(&theme); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM app_storage WHERE key='config/access-password'`).Scan(&pw); err != nil {
		t.Fatal(err)
	}
	if theme != 0 {
		t.Fatalf("恢复出厂应清掉面板设置行,实际还剩 %d 行", theme)
	}
	if pw != 1 {
		t.Fatal("名字带 password 的行不该被清掉")
	}
}

// SaveMany 必须在一个事务里同时落多个 key;任一 key 失败时前面的写入也要回滚,且成功才通知。
func TestSaveManyAtomicAndOnChange(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMany(map[string]any{"nodes": []string{"old"}, "subscriptions": map[string]any{"n": 1}}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	st.OnChange(func(name string) { seen = append(seen, name) })
	if err := st.SaveMany(map[string]any{"nodes": []string{"new"}, "subscriptions": map[string]any{"n": 2}}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != "nodes" || seen[1] != "subscriptions" {
		t.Fatalf("通知顺序 = %v", seen)
	}
	// 在 subscriptions 上挂一个失败触发器,让事务在写完 nodes 之后失败。
	if err := WithDB(dir, func(db *sql.DB) error {
		_, e := db.Exec(`CREATE TRIGGER fail_subs BEFORE INSERT ON app_storage
			WHEN NEW.key = 'openbox/subscriptions'
			BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	seen = nil
	if err := st.SaveMany(map[string]any{"nodes": []string{"half"}, "subscriptions": map[string]any{"n": 3}}); err == nil {
		t.Fatal("触发器失败时 SaveMany 应报错")
	}
	if len(seen) != 0 {
		t.Fatalf("事务失败不该通知 onChange: %v", seen)
	}
	var nodes []string
	if ok, err := st.Load("nodes", &nodes); err != nil || !ok || len(nodes) != 1 || nodes[0] != "new" {
		t.Fatalf("nodes 应回滚为 new: ok=%v err=%v nodes=%v", ok, err, nodes)
	}
	var subs map[string]any
	if ok, err := st.Load("subscriptions", &subs); err != nil || !ok || subs["n"] != float64(2) {
		t.Fatalf("subscriptions 应保持 n=2: ok=%v err=%v subs=%v", ok, err, subs)
	}
}

func TestPersistentDBReusesConnectionUntilStoreClose(t *testing.T) {
	persistentOn.Store(true)
	t.Cleanup(func() { persistentOn.Store(false) })
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = s.Close()
		}
	})
	if err := s.Save("profile", map[string]any{"mode": "rule"}); err != nil {
		t.Fatal(err)
	}
	key := filepath.Clean(dir)
	persistentMu.Lock()
	db1 := persistentDBs[key]
	persistentMu.Unlock()
	if db1 == nil {
		t.Fatal("常驻模式应缓存 SQLite 连接")
	}
	for i := 0; i < 3; i++ {
		var got map[string]any
		ok, err := s.Load("profile", &got)
		if err != nil || !ok || got["mode"] != "rule" {
			t.Fatalf("第 %d 次读失败: ok=%v err=%v got=%v", i, ok, err, got)
		}
	}
	persistentMu.Lock()
	db2 := persistentDBs[key]
	persistentMu.Unlock()
	if db2 != db1 {
		t.Fatal("Store.Close 之前应复用同一条连接")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	persistentMu.Lock()
	_, stillThere := persistentDBs[key]
	persistentMu.Unlock()
	if stillThere {
		t.Fatal("Store.Close 应移除缓存的连接")
	}
	// 关闭后还能重新打开继续用
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	var got map[string]any
	if ok, err := s2.Load("profile", &got); err != nil || !ok || got["mode"] != "rule" {
		t.Fatalf("重开读取失败: ok=%v err=%v got=%v", ok, err, got)
	}
}
