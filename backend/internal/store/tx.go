package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Tx 是一个跨多个业务 key 的 SQLite 事务(单连接、BEGIN IMMEDIATE)。
// 事务内读到的是本事务已写入的值;Commit 全部生效才通知 OnChange,失败由调用方 Rollback 后
// 所有改动一起消失。备份导入用它把档案 / 订阅 / 节点组 / 设置 / 内容过滤 / 背景图放进同一个事务。
//
// BeginTx 持着 Store.gate 写锁直到 Commit / Rollback,期间其它写入排队,
// 但普通读取(以及事务里通过原 Store 做的只读回调)照常看到提交前的旧状态,不会死锁。
type Tx struct {
	s       *Store
	ctx     context.Context
	db      *sql.DB
	conn    *sql.Conn
	touched map[string]bool
	done    bool
}

// ErrTxDone 表示事务已经提交或回滚。
var ErrTxDone = errors.New("store: 事务已结束")

// writeGate 是读优先的读写闸门:普通读/写共享读侧,可并发;事务独占写侧。
// 读优先保证「持有读侧时再读一次存储」(例如 Update 回调里读别的 key)不会在事务等待时自锁。
type writeGate struct {
	mu      sync.Mutex
	cond    *sync.Cond
	readers int
	writer  bool
}

func newWriteGate() *writeGate {
	g := &writeGate{}
	g.cond = sync.NewCond(&g.mu)
	return g
}

func (g *writeGate) RLock() {
	g.mu.Lock()
	for g.writer {
		g.cond.Wait()
	}
	g.readers++
	g.mu.Unlock()
}

func (g *writeGate) RUnlock() {
	g.mu.Lock()
	g.readers--
	if g.readers == 0 {
		g.cond.Broadcast()
	}
	g.mu.Unlock()
}

func (g *writeGate) Lock() {
	g.mu.Lock()
	for g.writer || g.readers > 0 {
		g.cond.Wait()
	}
	g.writer = true
	g.mu.Unlock()
}

func (g *writeGate) Unlock() {
	g.mu.Lock()
	g.writer = false
	g.cond.Broadcast()
	g.mu.Unlock()
}

// BeginTx 开启一个独占写入的 SQLite 事务。用完必须 Commit 或 Rollback。
func (s *Store) BeginTx() (*Tx, error) {
	s.gate.Lock()
	ctx := context.Background()
	db, err := openDB(s.dir)
	if err != nil {
		s.gate.Unlock()
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		s.gate.Unlock()
		return nil, fmt.Errorf("store: 开启事务失败: %w", err)
	}
	// BEGIN IMMEDIATE:一开始就拿写锁,事务期间不会被别的连接(官方面板等)插入写入;
	// 读取仍按 WAL 快照看到提交前的完整旧状态。
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		_ = conn.Close()
		_ = db.Close()
		s.gate.Unlock()
		return nil, fmt.Errorf("store: 开启事务失败: %w", err)
	}
	return &Tx{s: s, ctx: ctx, db: db, conn: conn, touched: map[string]bool{}}, nil
}

func (t *Tx) live() error {
	if t == nil || t.done {
		return ErrTxDone
	}
	return nil
}

// Commit 提交事务;提交成功后按 key 排序通知 OnChange。
func (t *Tx) Commit() error {
	if err := t.live(); err != nil {
		return err
	}
	if err := t.finish(true); err != nil {
		return err
	}
	names := make([]string, 0, len(t.touched))
	for name := range t.touched {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.s.notify(name)
	}
	return nil
}

// Rollback 回滚事务并释放写入锁。重复调用无操作。
func (t *Tx) Rollback() error {
	if t == nil || t.done {
		return nil
	}
	return t.finish(false)
}

func (t *Tx) finish(commit bool) error {
	t.done = true
	var err error
	if commit {
		_, err = t.conn.ExecContext(t.ctx, "COMMIT")
		if err != nil {
			_, _ = t.conn.ExecContext(t.ctx, "ROLLBACK")
		}
	} else {
		_, err = t.conn.ExecContext(t.ctx, "ROLLBACK")
	}
	_ = t.conn.Close()
	_ = t.db.Close()
	t.s.gate.Unlock()
	if err != nil {
		if commit {
			return fmt.Errorf("store: 提交事务失败: %w", err)
		}
		return fmt.Errorf("store: 回滚事务失败: %w", err)
	}
	return nil
}

// Load 在事务里读 name;能读到本事务尚未提交的写入。
func (t *Tx) Load(name string, v any) (bool, error) {
	if err := t.live(); err != nil {
		return false, err
	}
	if err := ValidName(name); err != nil {
		return false, err
	}
	var raw string
	err := t.conn.QueryRowContext(t.ctx, `SELECT value FROM app_storage WHERE key = ?`, storageKey(name)).Scan(&raw)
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
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return true, fmt.Errorf("store: %s 的内容不是合法 JSON: %w", name, err)
	}
	return true, nil
}

// Save 在事务里整体替换一行(提交前其它连接看不到)。
func (t *Tx) Save(name string, v any) error {
	if err := t.live(); err != nil {
		return err
	}
	if err := ValidName(name); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: 序列化 %s 失败: %w", name, err)
	}
	if _, err := t.conn.ExecContext(t.ctx,
		`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
		storageKey(name), string(b)); err != nil {
		return fmt.Errorf("store: 写 %s 失败: %w", name, err)
	}
	t.touched[name] = true
	return nil
}

// Update 在事务里完成读 → 改 → 写;fn 返回错误时不写。
func (t *Tx) Update(name string, v any, fn func() error) error {
	if err := t.live(); err != nil {
		return err
	}
	if err := ValidName(name); err != nil {
		return err
	}
	if _, err := t.Load(name, v); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	return t.Save(name, v)
}

// UpdateIfChanged 是事务内的「读 → 改 → 写」:fn 返回 changed=false 时不在事务里写这一项。
func (t *Tx) UpdateIfChanged(name string, v any, fn func() (changed bool, err error)) (bool, error) {
	if err := t.live(); err != nil {
		return false, err
	}
	if err := ValidName(name); err != nil {
		return false, err
	}
	if _, err := t.Load(name, v); err != nil {
		return false, err
	}
	changed, err := fn()
	if err != nil || !changed {
		return false, err
	}
	if err := t.Save(name, v); err != nil {
		return false, err
	}
	return true, nil
}

// SaveMany 在事务里原子地写多个 key(全部成功才提交)。
func (t *Tx) SaveMany(values map[string]any) error {
	if err := t.live(); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	names := make([]string, 0, len(values))
	for name := range values {
		if err := ValidName(name); err != nil {
			return err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	type item struct {
		name string
		raw  string
	}
	items := make([]item, 0, len(names))
	for _, name := range names {
		b, err := json.Marshal(values[name])
		if err != nil {
			return fmt.Errorf("store: 序列化 %s 失败: %w", name, err)
		}
		items = append(items, item{name: name, raw: string(b)})
	}
	for _, it := range items {
		if _, err := t.conn.ExecContext(t.ctx,
			`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
			storageKey(it.name), it.raw); err != nil {
			return fmt.Errorf("store: 写 %s 失败: %w", it.name, err)
		}
	}
	for _, name := range names {
		t.touched[name] = true
	}
	return nil
}

// Delete 在事务里删除 name;不存在不算错误。
func (t *Tx) Delete(name string) error {
	if err := t.live(); err != nil {
		return err
	}
	if err := ValidName(name); err != nil {
		return err
	}
	if _, err := t.conn.ExecContext(t.ctx, `DELETE FROM app_storage WHERE key = ?`, storageKey(name)); err != nil {
		return fmt.Errorf("store: 删除 %s 失败: %w", name, err)
	}
	t.touched[name] = true
	return nil
}

// RawList 在事务里列出以 prefix 开头的行(含本事务尚未提交的改动)。
func (t *Tx) RawList(prefix string) (map[string]string, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	rows, err := t.conn.QueryContext(t.ctx,
		`SELECT key, value FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
	if err != nil {
		return nil, fmt.Errorf("store: 列 %s 开头的 key 失败: %w", prefix, err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("store: 列 %s 开头的 key 失败: %w", prefix, err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 列 %s 开头的 key 失败: %w", prefix, err)
	}
	return out, nil
}

// RawUpdatedAt 在事务里列出行时间。
func (t *Tx) RawUpdatedAt(prefix string) (map[string]string, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	out := map[string]string{}
	rows, err := t.conn.QueryContext(t.ctx,
		`SELECT key, updated_at FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
	if err != nil {
		return nil, fmt.Errorf("store: 读取 %s 开头行的时间失败: %w", prefix, err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, at string
		if err := rows.Scan(&k, &at); err != nil {
			return nil, fmt.Errorf("store: 读取 %s 开头行的时间失败: %w", prefix, err)
		}
		out[k] = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 读取 %s 开头行的时间失败: %w", prefix, err)
	}
	return out, nil
}

// ReplaceRawPrefix 在事务里让 prefix 开头的行恰好等于 rows;keep 返回 true 的已有行保留。
func (t *Tx) ReplaceRawPrefix(prefix string, rows map[string]string, keep func(string) bool) error {
	if err := t.live(); err != nil {
		return err
	}
	for k := range rows {
		if !strings.HasPrefix(k, prefix) {
			return fmt.Errorf("store: key %q 不以 %q 开头", k, prefix)
		}
	}
	cur, err := t.conn.QueryContext(t.ctx,
		`SELECT key FROM app_storage WHERE substr(key, 1, length(?)) = ?`, prefix, prefix)
	if err != nil {
		return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
	}
	var stale []string
	for cur.Next() {
		var k string
		if err := cur.Scan(&k); err != nil {
			_ = cur.Close()
			return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
		}
		if _, ok := rows[k]; !ok && (keep == nil || !keep(k)) {
			stale = append(stale, k)
		}
	}
	if err := cur.Err(); err != nil {
		_ = cur.Close()
		return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
	}
	// 单连接:游标关掉后才能继续在同一个事务里执行语句。
	if err := cur.Close(); err != nil {
		return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
	}
	for _, k := range stale {
		if _, err := t.conn.ExecContext(t.ctx, `DELETE FROM app_storage WHERE key = ?`, k); err != nil {
			return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
		}
	}
	for k, v := range rows {
		if _, err := t.conn.ExecContext(t.ctx,
			`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP
			 WHERE app_storage.value <> excluded.value`, k, v); err != nil {
			return fmt.Errorf("store: 替换 %s 开头的行失败: %w", prefix, err)
		}
	}
	return nil
}

// SettingRaw 在事务里读一条原始 key。
func (t *Tx) SettingRaw(key string) (string, bool, error) {
	if err := t.live(); err != nil {
		return "", false, err
	}
	var raw string
	err := t.conn.QueryRowContext(t.ctx, `SELECT value FROM app_storage WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: 读 %s 失败: %w", key, err)
	}
	return raw, true, nil
}

// PutSettingRaw 在事务里写一条原始 key。
func (t *Tx) PutSettingRaw(key, value string) error {
	if err := t.live(); err != nil {
		return err
	}
	_, err := t.conn.ExecContext(t.ctx,
		`INSERT INTO app_storage(key, value, updated_at) VALUES(?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, key, value)
	if err != nil {
		return fmt.Errorf("store: 写 %s 失败: %w", key, err)
	}
	return nil
}

// DeleteSettingRaw 在事务里删一条原始 key。
func (t *Tx) DeleteSettingRaw(key string) error {
	if err := t.live(); err != nil {
		return err
	}
	if _, err := t.conn.ExecContext(t.ctx, `DELETE FROM app_storage WHERE key = ?`, key); err != nil {
		return fmt.Errorf("store: 删除 %s 失败: %w", key, err)
	}
	return nil
}
