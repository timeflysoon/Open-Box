package store

// SQLite 后端:与上游同一个存储结构。
//
// 上游把业务数据存在 data/openbox.sqlite 的 app_storage 表里(表结构从真机 .schema 取回):
//
//	CREATE TABLE app_storage (
//	    key TEXT PRIMARY KEY,
//	    value TEXT NOT NULL,
//	    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
//	);
//
// key 用 openbox/ 前缀(openbox/profile、openbox/subscriptions、openbox/nodes…),
// value 是 JSON 字符串。main 早先用的是 data/state/<name>.json,两套完全隔离,
// 于是「官方版用过的 data/ 拿到自研版就什么都读不到」——真机现象是面板一片空白,
// 而 openbox.sqlite 里数据都在(节点 27KB、订阅 5.8KB)。
//
// 现在统一到这张表:name → "openbox/"+name,value 原样存 JSON。
// 官方写的 main 能读,main 写的官方也能读。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

// DBFileName 是库文件名,与上游一致(init 脚本里的 ZASHBOARD_DB_PATH 指向它)。
const DBFileName = "openbox.sqlite"

// keyPrefix 是上游给业务数据加的前缀。
const keyPrefix = "openbox/"

// keyBackgroundImage 在官方库里不带 openbox/ 前缀,单独处理。
const keyBackgroundImage = "__background_image__"

// 每次操作开一个短连接、用完立刻关掉。
//
// 为什么不长期持有连接池:SQLite 的句柄会一直占用文件,而 t.TempDir 之类的
// 目录清理要删 openbox.sqlite。Windows 上未关闭的句柄会让清理失败(报「文件被
// 另一个进程占用」)。短连接实测 0.24ms/次,面板的存取频率完全吃得下,
// 换来的是「任何时刻都不持有文件句柄」—— 备份、迁移、删库都不会被自己挡住。
//
// 建表只做一次:同一进程里同一个路径成功建过表就记下来,省掉重复的 DDL。
var (
	sqlMu    sync.Mutex
	schemaOK = map[string]bool{}
)

// schema 与官方逐字一致。IF NOT EXISTS:库里已经有表时不动它。
const schemaSQL = `CREATE TABLE IF NOT EXISTS app_storage (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
  );
CREATE TABLE IF NOT EXISTS traffic_daily (
      day TEXT NOT NULL,
      kind TEXT NOT NULL,
      key TEXT NOT NULL,
      up INTEGER NOT NULL DEFAULT 0,
      down INTEGER NOT NULL DEFAULT 0,
      conns INTEGER NOT NULL DEFAULT 0,
      PRIMARY KEY (day, kind, key)
    ) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS dns_filter_hours (hour INTEGER PRIMARY KEY, queries INTEGER NOT NULL DEFAULT 0, blocked INTEGER NOT NULL DEFAULT 0, elapsed REAL NOT NULL DEFAULT 0, timed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS dns_filter_domains (hour INTEGER, domain TEXT, count INTEGER NOT NULL, PRIMARY KEY(hour,domain));
CREATE TABLE IF NOT EXISTS dns_filter_records (id INTEGER PRIMARY KEY, at INTEGER, domain TEXT, qtype TEXT, source TEXT, result TEXT, list TEXT, elapsed REAL, via TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS dns_filter_records_at ON dns_filter_records(at);
CREATE TABLE IF NOT EXISTS node_quality_hours(identity TEXT NOT NULL, condition TEXT NOT NULL,hour INTEGER NOT NULL,data TEXT NOT NULL,PRIMARY KEY(identity,condition,hour)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS node_quality_last_scores (
    scope TEXT NOT NULL, id TEXT NOT NULL, condition TEXT NOT NULL, at INTEGER NOT NULL,
    score INTEGER NOT NULL, grade TEXT, provisional INTEGER NOT NULL,
    PRIMARY KEY(scope,id,condition)
  ) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS bandwidth_samples (
      identity TEXT NOT NULL,
      at INTEGER NOT NULL,
      mbps REAL NOT NULL,
      failed INTEGER NOT NULL,
      lower_bound INTEGER NOT NULL,
      PRIMARY KEY(identity, at)
    ) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS bandwidth_samples_by_time ON bandwidth_samples(at);
CREATE TABLE IF NOT EXISTS bandwidth_history_bindings (
      node TEXT NOT NULL,
      identity TEXT NOT NULL,
      PRIMARY KEY(node, identity)
    ) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS main_traffic_cross (
      day TEXT NOT NULL,
      hour INTEGER NOT NULL,
      client TEXT NOT NULL,
      node TEXT NOT NULL,
      host TEXT NOT NULL,
      up INTEGER NOT NULL DEFAULT 0,
      down INTEGER NOT NULL DEFAULT 0,
      conns INTEGER NOT NULL DEFAULT 0,
      direct INTEGER NOT NULL DEFAULT 0,
      PRIMARY KEY (day, hour, client, node, host)
    ) WITHOUT ROWID;`

// openDB 打开一个连接(限制 1 个)并确保表建好;调用方负责 Close。
func openDB(dir string) (*sql.DB, error) {
	p := filepath.Join(dir, DBFileName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: 创建目录失败: %w", err)
	}
	// 打开参数与 526 的 dsnForPath 对齐：WAL、NORMAL、1000 页自动 checkpoint、
	// 8 MiB 页缓存、临时表放内存、60 秒 busy_timeout。短连接每次操作都会应用
	// 这组参数，避免只改某一条连接却让后续操作退回 SQLite 默认值。
	//
	// 测试里(OPENBOX_STORE_JOURNAL=memory)改用 MEMORY:WAL 会额外留下 -wal / -shm
	// 两个文件,Windows 上目录清理会报「文件被占用」,而那不是测试要验证的东西。
	// 生产始终是 WAL,与官方同一个模式。
	journal := strings.TrimSpace(os.Getenv("OPENBOX_STORE_JOURNAL"))
	if journal == "" {
		journal = "WAL"
	}
	dsn := sqliteDSN(p, journal)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: 打开 %s 失败: %w", p, err)
	}
	// 单写者:SQLite 的写锁是库级的,限制成 1 个连接能避免自己把自己锁住。
	db.SetMaxOpenConns(1)
	if err := ensureSchema(p, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func sqliteDSN(path, journal string) string {
	return "file:" + path +
		"?_pragma=journal_mode(" + journal + ")" +
		"&_pragma=busy_timeout(60000)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=wal_autocheckpoint(1000)" +
		"&_pragma=cache_size(-8000)" +
		"&_pragma=temp_store(MEMORY)"
}

// 生产常驻进程复用一条已打开好的连接:openDB 每次都会重新打开 SQLite、应用全部 PRAGMA,
// 每次 Load 约 5ms CPU(节点解锁调度每秒读档案时尤其明显)。默认仍用短连接,
// 测试里创建/删除临时目录不受常驻句柄影响;main 启动时显式打开常驻模式。
var (
	persistentOn  atomic.Bool
	persistentMu  sync.Mutex
	persistentDBs = map[string]*sql.DB{}
)

// EnablePersistentDB 让进程内的 withDB 按目录复用同一条 SQLite 连接,直到 Store.Close。
// 必须在第一次访问存储前调用。Windows 上仍保持短连接:测试会直接删临时目录,
// 常驻句柄会让清理失败;生产目标 OpenWrt 是 Linux。
func EnablePersistentDB() {
	if runtime.GOOS != "windows" {
		persistentOn.Store(true)
	}
}

func persistentDB(dir string) (*sql.DB, error) {
	key := filepath.Clean(dir)
	persistentMu.Lock()
	defer persistentMu.Unlock()
	if db, ok := persistentDBs[key]; ok {
		return db, nil
	}
	db, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	persistentDBs[key] = db
	return db, nil
}

func closePersistentDB(dir string) error {
	key := filepath.Clean(dir)
	persistentMu.Lock()
	db := persistentDBs[key]
	delete(persistentDBs, key)
	persistentMu.Unlock()
	if db == nil {
		return nil
	}
	return db.Close()
}

// withDB 在短连接模式下每次打开并在返回前关闭;常驻模式复用已打开的连接。
func withDB(dir string, fn func(*sql.DB) error) error {
	if persistentOn.Load() {
		db, err := persistentDB(dir)
		if err != nil {
			return err
		}
		return fn(db)
	}
	db, err := openDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

// ensureSchema 保证同一个库在本进程里只建一次表。
//
// 为什么必须串行:冷启动时好几个请求会同时碰存储,各自开连接跑建表。
// CREATE TABLE IF NOT EXISTS 结果幂等,但并发时它们互相抢库级写锁,抢不到的那个
// 要等 busy_timeout 用完才放弃 —— 实测 20 个并发(busy_timeout 5 秒)有 8 个
// 直接报 "建表失败: database is locked"。而且原来的无锁读写 map 本身也是数据
// 竞态,高并发下可能 panic。这里「判断 → 建表 → 标记」整段在同一把锁里,
// 后来的直接跳过。
//
// 锁内先判一次再建(双重检查):大部分请求在第一次之后就走 schemaOK 的快路径。
// 这把锁只管本进程;库与官方面板共用,官方进程不走这里 —— 跨进程靠 busy_timeout,
// 以及下面遇到 SQLITE_BUSY 时的退避重试。
func ensureSchema(path string, db *sql.DB) error {
	sqlMu.Lock()
	defer sqlMu.Unlock()
	if schemaOK[path] {
		return nil
	}
	// 建表可能撞上「另一个进程正在建/正在写」(官方面板与 main 共用这个库),
	// 撞上就退避重试:50/100/200/400/800ms,总计约 1.5 秒。库通常早被官方建好了,
	// 这段只是保险,正常情况下第一次就过。
	backoff := []time.Duration{50, 100, 200, 400, 800}
	var err error
	for attempt := 0; ; attempt++ {
		if err = prepareAutoVacuum(db); err != nil {
			if isBusy(err) && attempt < len(backoff) {
				time.Sleep(backoff[attempt] * time.Millisecond)
				continue
			}
			return fmt.Errorf("store: 初始化 SQLite auto_vacuum 失败: %w", err)
		}
		if _, err = db.Exec(schemaSQL); err == nil {
			break
		}
		if !isBusy(err) || attempt >= len(backoff) {
			return fmt.Errorf("store: 建表失败: %w", err)
		}
		time.Sleep(backoff[attempt] * time.Millisecond)
	}
	schemaOK[path] = true
	return nil
}

// prepareAutoVacuum 对齐 526 的 initSchemaAndPragmas：
//   - 全新空库(page_count=0)先设 auto_vacuum=INCREMENTAL 再建表；
//   - 只有 1~4 页的小库用一次 VACUUM 切到 INCREMENTAL（失败回退 NONE）；
//   - 已有多页的旧库不在打开时强行 VACUUM，交给后台维护按空闲页与磁盘空间判断。
func prepareAutoVacuum(db *sql.DB) error {
	var pageCount, autoVacuum int64
	if err := db.QueryRow(`PRAGMA page_count`).Scan(&pageCount); err != nil {
		return err
	}
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		return err
	}
	if autoVacuum != 0 || pageCount > 4 {
		return nil
	}
	if pageCount == 0 {
		_, err := db.Exec(`PRAGMA auto_vacuum = INCREMENTAL;`)
		return err
	}
	if _, err := db.Exec(`PRAGMA temp_store = FILE;`); err != nil {
		return err
	}
	defer func() { _, _ = db.Exec(`PRAGMA temp_store = MEMORY;`) }()
	if _, err := db.Exec(`PRAGMA auto_vacuum = INCREMENTAL;`); err != nil {
		return err
	}
	if _, err := db.Exec(`VACUUM;`); err != nil {
		_, _ = db.Exec(`PRAGMA auto_vacuum = NONE;`)
		return nil
	}
	return nil
}

// isBusy 判断是不是「库被别的连接/进程占着」这类可重试的错误。
func isBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database table is locked")
}

// Close 兼容旧调用点:短连接不常驻,这里没有需要释放的东西。
// 保留它是为了让进程退出时的 defer 不必改。
func Close() error { return nil }

// WithDB 给需要直接读写官方表的包用(流量、DNS 过滤、节点质量)。
// 连接是短生命周期的:fn 返回后立即关闭,不长期持有文件句柄。
func WithDB(dir string, fn func(*sql.DB) error) error { return withDB(dir, fn) }

// storageKey 把内部 name 映射成上游的 key。
func storageKey(name string) string {
	if name == "background-image" {
		return keyBackgroundImage
	}
	return keyPrefix + name
}

// sqlLoad 读一行并反序列化。没有这行返回 (false, nil)。
func sqlLoad(dir, name string, v any) (bool, error) {
	var raw string
	err := withDB(dir, func(db *sql.DB) error {
		return db.QueryRowContext(context.Background(),
			`SELECT value FROM app_storage WHERE key = ?`, storageKey(name)).Scan(&raw)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: 读 %s 失败: %w", name, err)
	}
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	if name == "background-image" {
		raw = normalizeBackground(raw)
	}
	// 内容坏了要报错,不要「猜一个」默认值去覆盖用户数据
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return true, fmt.Errorf("store: %s 的内容不是合法 JSON: %w", name, err)
	}
	return true, nil
}

// normalizeBackground 把官方库里 __background_image__ 的值统一成 {"image": "<data URL>"}。
//
// 官方存的是裸的 data URL(上游随包的 background-image.txt 就是 data:image/...),
// 不是 JSON;main 自己写的是 {"image": ...}。按 JSON 去解官方的值会报
// 「invalid character 'd'」,背景图接口因此 500。这里两种都认:
// 对象原样返回,JSON 字符串和裸文本包成对象。
func normalizeBackground(raw string) string {
	t := strings.TrimSpace(raw)
	if strings.HasPrefix(t, "{") {
		return raw
	}
	img := t
	if strings.HasPrefix(t, `"`) {
		var str string
		if json.Unmarshal([]byte(t), &str) == nil {
			img = str
		}
	}
	b, _ := json.Marshal(map[string]string{"image": img})
	return string(b)
}

// sqlRawList 列出 key 以 prefix 开头的全部行,原样返回 value(不做 JSON 解析、不去前缀)。
// 给「官方用别的 key 存、main 还没迁」的数据做只读兜底用。
func sqlRawList(dir, prefix string) (map[string]string, error) {
	out := map[string]string{}
	err := withDB(dir, func(db *sql.DB) error {
		rows, e := db.QueryContext(context.Background(),
			`SELECT key, value FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if e := rows.Scan(&k, &v); e != nil {
				return e
			}
			out[k] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: 列 %s 开头的 key 失败: %w", prefix, err)
	}
	return out, nil
}

// sqlSave 整体替换一行。
func sqlSave(dir, name string, v any) error {
	start := time.Now()
	var err error
	defer func() { taskmetrics.Observe("sqlite.write_tx", time.Since(start), err) }()
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: 序列化 %s 失败: %w", name, err)
	}
	err = withDB(dir, func(db *sql.DB) error {
		_, e := db.ExecContext(context.Background(),
			`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
			storageKey(name), string(b))
		return e
	})
	if err != nil {
		return fmt.Errorf("store: 写 %s 失败: %w", name, err)
	}
	return nil
}

// sqlSaveMany 在单个事务里写多行;先全部序列化,再按 names 顺序执行,任一步失败整体回滚。
func sqlSaveMany(dir string, values map[string]any, names []string) error {
	start := time.Now()
	var err error
	defer func() { taskmetrics.Observe("sqlite.write_tx", time.Since(start), err) }()
	type item struct {
		name string
		key  string
		raw  string
	}
	items := make([]item, 0, len(names))
	for _, name := range names {
		b, err := json.Marshal(values[name])
		if err != nil {
			return fmt.Errorf("store: 序列化 %s 失败: %w", name, err)
		}
		items = append(items, item{name: name, key: storageKey(name), raw: string(b)})
	}
	err = withDB(dir, func(db *sql.DB) error {
		ctx := context.Background()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, it := range items {
			if _, e := tx.ExecContext(ctx,
				`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
				 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
				it.key, it.raw); e != nil {
				return fmt.Errorf("store: 写 %s 失败: %w", it.name, e)
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return fmt.Errorf("store: 保存多键失败: %w", err)
	}
	return nil
}

// sqlDelete 删一行;不存在不算错误。
func sqlDelete(dir, name string) error {
	err := withDB(dir, func(db *sql.DB) error {
		_, e := db.ExecContext(context.Background(),
			`DELETE FROM app_storage WHERE key = ?`, storageKey(name))
		return e
	})
	if err != nil {
		return fmt.Errorf("store: 删除 %s 失败: %w", name, err)
	}
	return nil
}

// sqlList 列出全部业务 key(去掉 openbox/ 前缀),给 Clear 用。
func sqlList(dir string) ([]string, error) {
	var out []string
	err := withDB(dir, func(db *sql.DB) error {
		rows, e := db.QueryContext(context.Background(),
			`SELECT key FROM app_storage WHERE key LIKE ? ORDER BY key`, keyPrefix+"%")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if e := rows.Scan(&k); e != nil {
				return e
			}
			out = append(out, strings.TrimPrefix(k, keyPrefix))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: 列 key 失败: %w", err)
	}
	return out, nil
}

// sdb 给测试用:返回一个连到该目录的连接,由调用方负责 Close。
// 生产代码一律走 withDB,不会长期持有句柄。
func sdb(dir string) (*sql.DB, error) {
	// 与生产路径共用打开、PRAGMA、建表和 auto_vacuum 初始化，避免测试库与
	// 真机库的参数不一致。
	return openDB(dir)
}

// PutRaw 直接写一条原始 value(测试用:模拟「数据被外部写坏」)。
func PutRaw(dir, name, value string) error {
	return withDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO app_storage(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, storageKey(name), value)
		return err
	})
}

// RawValue 读出原始 value(测试用:确认损坏的内容没被覆盖)。读不到返回空串。
func RawValue(dir, name string) string {
	var raw string
	if err := withDB(dir, func(db *sql.DB) error {
		return db.QueryRow(`SELECT value FROM app_storage WHERE key=?`, storageKey(name)).Scan(&raw)
	}); err != nil {
		return ""
	}
	return raw
}

// sqlDeleteKey 按完整 key 删一行(给不带 openbox/ 前缀的特殊 key 用)。
func sqlDeleteKey(dir, key string) error {
	return withDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM app_storage WHERE key = ?`, key)
		return err
	})
}

// sqlGetRawKey 按完整 key 读一行原始 value(不解析 JSON、不加前缀)。没有这行返回 ("", false, nil)。
func sqlGetRawKey(dir, key string) (string, bool, error) {
	var raw string
	err := withDB(dir, func(db *sql.DB) error {
		return db.QueryRow(`SELECT value FROM app_storage WHERE key = ?`, key).Scan(&raw)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: 读 %s 失败: %w", key, err)
	}
	return raw, true, nil
}

// sqlPutRawKey 写一行完整 key 的原始 value(不做 JSON 编码)。
// 官方的面板设置就是裸字符串(config/theme-mode 存 light,不是 "light"),密码也一样。
func sqlPutRawKey(dir, key, value string) error {
	return withDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, key, value)
		return err
	})
}

// ReadSettingFromFile 只读一条原样 key 的行,直接按库文件路径打开。
//
// 给命令行工具(`openbox-panel password <db>`)用:不建目录、不建表、不改任何东西。
// 库文件不存在按「没有这行」处理(首次安装时还没建库)。
func ReadSettingFromFile(dbPath, key string) (string, bool, error) {
	st, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("store: 读 %s 失败: %w", dbPath, err)
	}
	if st.IsDir() {
		return "", false, fmt.Errorf("store: %s 是目录,不是库文件", dbPath)
	}
	dsn := "file:" + dbPath + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", false, fmt.Errorf("store: 打开 %s 失败: %w", dbPath, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var raw string
	err = db.QueryRow(`SELECT value FROM app_storage WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: 读 %s 失败: %w", key, err)
	}
	return raw, true, nil
}

// sqlSaveIfAbsent 只在 key 不存在时写入,已有内容一律不动(官方数据优先)。
// 返回是否真的写进去了。
//
// 用一条 INSERT ... ON CONFLICT DO NOTHING 代替「先查再写」:两步之间有窗口,
// 库被官方面板占着时查询会失败,把「查不到」当成「没有」就会覆盖官方数据。
// 这里影响行数为 0 就说明已经有了,无需再查。
func sqlSaveIfAbsent(dir, name string, v any) (bool, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return false, fmt.Errorf("store: 序列化 %s 失败: %w", name, err)
	}
	var n int64
	err = withDB(dir, func(db *sql.DB) error {
		res, e := db.ExecContext(context.Background(),
			`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
			 ON CONFLICT(key) DO NOTHING`,
			storageKey(name), string(b))
		if e != nil {
			return e
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("store: 写 %s 失败: %w", name, err)
	}
	return n > 0, nil
}

// sqlRawUpdatedAt 列出 key 以 prefix 开头的行的 updated_at,原样返回文本。
func sqlRawUpdatedAt(dir, prefix string) (map[string]string, error) {
	out := map[string]string{}
	err := withDB(dir, func(db *sql.DB) error {
		rows, err := db.Query(
			`SELECT key, updated_at FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, at string
			if err := rows.Scan(&k, &at); err != nil {
				return err
			}
			out[k] = at
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: 读取 %s 开头行的时间失败: %w", prefix, err)
	}
	return out, nil
}

// sqlReplaceRawPrefix 在一个事务里让 key 以 prefix 开头的行恰好等于 rows(key、value 都原样,不加 openbox/ 前缀):
// rows 里没有的行删掉(keep 返回 true 的除外),有的写入,值没变的不动。
//
// 官方面板设置是一键一行(config/xxx),前端每次发完整快照,官方的做法就是「整体替换」。
func sqlReplaceRawPrefix(dir, prefix string, rows map[string]string, keep func(string) bool) error {
	for k := range rows {
		if !strings.HasPrefix(k, prefix) {
			return fmt.Errorf("store: key %q 不以 %q 开头", k, prefix)
		}
	}
	err := withDB(dir, func(db *sql.DB) error {
		ctx := context.Background()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		cur, err := tx.QueryContext(ctx,
			`SELECT key FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
		if err != nil {
			return err
		}
		var stale []string
		for cur.Next() {
			var k string
			if e := cur.Scan(&k); e != nil {
				_ = cur.Close()
				return e
			}
			if _, ok := rows[k]; !ok && (keep == nil || !keep(k)) {
				stale = append(stale, k)
			}
		}
		if e := cur.Err(); e != nil {
			_ = cur.Close()
			return e
		}
		// 单连接:游标不关就没法在同一个事务里继续执行语句
		if e := cur.Close(); e != nil {
			return e
		}
		for _, k := range stale {
			if _, e := tx.ExecContext(ctx, `DELETE FROM app_storage WHERE key = ?`, k); e != nil {
				return e
			}
		}
		for k, v := range rows {
			if _, e := tx.ExecContext(ctx,
				`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
				 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP
				 WHERE app_storage.value <> excluded.value`, k, v); e != nil {
				return e
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
	}
	return nil
}

// sqlDeleteSettingRows 删掉官方面板设置行(config/ 开头),名字带 password 的不动(那是登录相关)。
func sqlDeleteSettingRows(dir string) error {
	return withDB(dir, func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM app_storage
			WHERE substr(key, 1, 7) = 'config/' AND instr(lower(key), 'password') = 0`)
		return err
	})
}
