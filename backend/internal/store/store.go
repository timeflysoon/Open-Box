// Package store 是持久化。存储结构与上游一致:data/openbox.sqlite 的 app_storage 表
// (key / value / updated_at,value 存 JSON,key 带 openbox/ 前缀)。
//
// 为什么从 JSON 文件换成 SQLite:main 早先用 data/state/<name>.json,官方面板用
// data/openbox.sqlite 的 app_storage,两套完全隔离 —— 官方版用过的 data/ 拿到 main
// 上,节点、订阅、档案全都读不到(真机:面板一片空白,.sqlite 里数据都在)。
// 现在两边同一张表、同一套 key,互相能读。
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// 文件名只允许字母数字、下划线、连字符,防止路径穿越。
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ErrInvalidName 表示文件名不合法。
var ErrInvalidName = errors.New("store: 文件名不合法")

// Store 管理一个目录下的若干 <name>.json 文件。
type Store struct {
	dir   string
	mu    sync.Mutex // 保护 locks / onChange
	locks map[string]*sync.Mutex
	// gate 让 BeginTx 的跨服务事务独占整个存储:普通读写在事务期间排队,
	// 事务从开始到提交/回滚一直独占;普通读之间、写之间仍可并发(写靠 per-key 锁串行)。
	gate *writeGate
	// onChange 是「写成功之后」的通知(在线热更新靠它知道档案 / 节点 / 订阅变了),见 OnChange。
	onChange func(name string)
	// listeners 是额外的只增监听(不参与 OnChange 的替换语义),例如 service/status 缓存失效。
	listeners []func(name string)
}

// Backend 是服务层需要的存储能力,*Store 和事务 *Tx 都实现它。
// 备份导入时把服务临时绑到 *Tx 上,整份导入共享同一个 SQLite 事务。
type Backend interface {
	Load(name string, v any) (bool, error)
	Save(name string, v any) error
	SaveMany(values map[string]any) error
	Update(name string, v any, fn func() error) error
	Delete(name string) error
	RawList(prefix string) (map[string]string, error)
	RawUpdatedAt(prefix string) (map[string]string, error)
	ReplaceRawPrefix(prefix string, rows map[string]string, keep func(string) bool) error
	SettingRaw(key string) (string, bool, error)
	PutSettingRaw(key, value string) error
	DeleteSettingRaw(key string) error
}

var (
	_ Backend = (*Store)(nil)
	_ Backend = (*Tx)(nil)
)

// OnChange 注册一个写入通知:Save / Update / Delete 成功之后以存储键调用(同一时刻只有一个回调,
// 再调用一次就替换)。回调在写锁之外执行,但仍在调用方的 goroutine 里,所以不能在这里做重活 ——
// 热更新自己会攒批(见 backend/internal/hotapply)。
//
// 为什么放在存储层:档案、节点组、订阅、节点是四个不同的接口分组写进去的,逐个接口挂回调容易漏;
// 上游 v0.1.462 的 store.onChange 也是同一种做法(api/hot-apply.mjs 的 createHotApplier)。
func (s *Store) OnChange(fn func(name string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = fn
}

// AddOnChange 追加一个写入监听:与 OnChange 的「再调用一次就替换」不同,它不会被替换,
// 多个监听按注册顺序依次调用;某一个 panic 不影响其它监听与写入结果。供 service/status 缓存失效等
// 附加观察者使用,主通知仍归 hotapply 的 OnChange。
func (s *Store) AddOnChange(fn func(name string)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

func safeNotify(fn func(string), name string) {
	if fn == nil {
		return
	}
	defer func() { _ = recover() }()
	fn(name)
}

// notify 在写成功之后叫一声;回调 panic 不能把写入结果弄成失败(数据已经落库了)。
func (s *Store) notify(name string) {
	s.mu.Lock()
	fn := s.onChange
	extra := append([]func(string){}, s.listeners...)
	s.mu.Unlock()
	safeNotify(fn, name)
	for _, l := range extra {
		safeNotify(l, name)
	}
}

// Open 打开(必要时创建)数据目录并接上 SQLite。目录权限 0700。
//
// dir 是 data/ 目录(不是 state/):库里放的是 openbox.sqlite,与上游同一个位置。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: 创建目录失败: %w", err)
	}
	if err := withDB(dir, func(*sql.DB) error { return nil }); err != nil {
		return nil, err
	}
	return &Store{dir: dir, locks: map[string]*sync.Mutex{}, gate: newWriteGate()}, nil
}

func (s *Store) path(name string) (string, error) {
	if !nameRe.MatchString(name) {
		return "", fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	return filepath.Join(s.dir, name+".json"), nil
}

// ValidName 检查 name 是否可用作 key(只允许字母数字、下划线、连字符)。
func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	return nil
}

// Dir 返回数据目录(迁移、诊断用)。
func (s *Store) Dir() string { return s.dir }

// Close 释放常驻模式下的 SQLite 连接;短连接模式没有需要释放的东西。
// 保留它是为了让进程退出和测试的 t.Cleanup 都能安全调用。
func (s *Store) Close() error {
	if !persistentOn.Load() {
		return nil
	}
	return closePersistentDB(s.dir)
}

func (s *Store) lockFor(name string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.locks[name]
	if !ok {
		l = &sync.Mutex{}
		s.locks[name] = l
	}
	return l
}

// Load 读取 name 并解析进 v。文件不存在返回 (false, nil)。
// 文件存在但内容损坏会返回错误——不要「猜一个」默认值去覆盖用户数据。
func (s *Store) Load(name string, v any) (bool, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	l, err := s.lock(name)
	if err != nil {
		return false, err
	}
	defer l.Unlock()
	return s.load(name, v)
}

// Save 用 v 整体替换 name。写成功之后通知一次(见 OnChange)。
//
// 通知在放锁之后:回调里如果要读同一个键(判断「到底改了什么」),不会把自己锁死。
func (s *Store) Save(name string, v any) error {
	if err := ValidName(name); err != nil {
		return err
	}
	s.gate.RLock()
	l, err := s.lock(name)
	if err != nil {
		s.gate.RUnlock()
		return err
	}
	werr := s.save(name, v)
	l.Unlock()
	s.gate.RUnlock()
	if werr == nil {
		s.notify(name)
	}
	return werr
}

// SaveMany 在一个 SQLite 事务里原子地写多个 key(全部成功才提交,任一步失败整体回滚)。
// 给订阅与节点这类必须成对更新的数据用:不会出现只写了一半的状态;锁按 key 排序一次拿全,
// 提交后按 key 排序逐个通知(OnChange)。
func (s *Store) SaveMany(values map[string]any) error {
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
	s.gate.RLock()
	locks := make([]*sync.Mutex, 0, len(names))
	for _, name := range names {
		l := s.lockFor(name)
		l.Lock()
		locks = append(locks, l)
	}
	werr := sqlSaveMany(s.dir, values, names)
	for i := len(locks) - 1; i >= 0; i-- {
		locks[i].Unlock()
	}
	s.gate.RUnlock()
	if werr == nil {
		for _, name := range names {
			s.notify(name)
		}
	}
	return werr
}

// Update 在持有锁的情况下完成「读 → 改 → 写」:
// 先把现有内容读进 v(不存在时 v 保持原样),再调用 fn 修改 v,fn 返回 nil 才写回。
func (s *Store) Update(name string, v any, fn func() error) error {
	if err := ValidName(name); err != nil {
		return err
	}
	s.gate.RLock()
	l, err := s.lock(name)
	if err != nil {
		s.gate.RUnlock()
		return err
	}
	var werr error
	if _, err := s.load(name, v); err != nil {
		werr = err
	} else if err := fn(); err != nil {
		werr = err
	} else {
		werr = s.save(name, v)
	}
	l.Unlock()
	s.gate.RUnlock()
	if werr == nil {
		s.notify(name)
	}
	return werr
}

// UpdateIfChanged 在持有锁的情况下完成「读 → 改 → 写」;fn 返回 changed=false 时一个字节都不写、
// 也不触发 OnChange。用于「无变化不落库」的档案写回(避免写回原样内容又触发在线热更新形成循环)。
func (s *Store) UpdateIfChanged(name string, v any, fn func() (changed bool, err error)) (bool, error) {
	if err := ValidName(name); err != nil {
		return false, err
	}
	s.gate.RLock()
	l, err := s.lock(name)
	if err != nil {
		s.gate.RUnlock()
		return false, err
	}
	var (
		outcome bool
		werr    error
	)
	if _, err := s.load(name, v); err != nil {
		werr = err
	} else {
		changed, err := fn()
		if err != nil {
			werr = err
		} else if changed {
			werr = s.save(name, v)
			outcome = werr == nil
		}
	}
	l.Unlock()
	s.gate.RUnlock()
	if werr == nil && outcome {
		s.notify(name)
	}
	return outcome, werr
}

// RawList 只读地列出库里 key 以 prefix 开头的全部行(原样的 key 和 value)。
// 用于官方不带 openbox/ 前缀、main 没有对应 name 的数据(例如面板设置的 config/*)。
func (s *Store) RawList(prefix string) (map[string]string, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlRawList(s.dir, prefix)
}

// ReplaceRawPrefix 让库里 key 以 prefix 开头的行恰好等于 rows(原样的 key 和 value,事务内完成),
// rows 里没有的行删掉,keep 返回 true 的行除外。用于官方一键一行的数据(面板设置 config/*)。
func (s *Store) ReplaceRawPrefix(prefix string, rows map[string]string, keep func(string) bool) error {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlReplaceRawPrefix(s.dir, prefix, rows, keep)
}

// RawUpdatedAt 只读地列出库里 key 以 prefix 开头的行各自的 updated_at(原样的 key 和时间文本)。
// 用于比较两份数据哪一份更新(面板设置聚合行的迁移)。
func (s *Store) RawUpdatedAt(prefix string) (map[string]string, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlRawUpdatedAt(s.dir, prefix)
}

// SettingRaw 读一条原样 key 的行(不带 openbox/ 前缀、不做 JSON 处理)。没有这行返回 ("", false, nil)。
// 用于与官方面板共用的设置行:config/access-password 这类值官方就是裸字符串。
func (s *Store) SettingRaw(key string) (string, bool, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlGetRawKey(s.dir, key)
}

// PutSettingRaw 写一条原样 key 的行(值原样存,不加引号、不做 JSON 编码)。
func (s *Store) PutSettingRaw(key, value string) error {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlPutRawKey(s.dir, key, value)
}

// DeleteSettingRaw 删一条原样 key 的行;不存在不算错误。
func (s *Store) DeleteSettingRaw(key string) error {
	s.gate.RLock()
	defer s.gate.RUnlock()
	return sqlDeleteKey(s.dir, key)
}

// Delete 删除 name;不存在不算错误。
func (s *Store) Delete(name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	s.gate.RLock()
	derr := s.deleteLocked(name)
	s.gate.RUnlock()
	if derr == nil {
		s.notify(name)
	}
	return derr
}

// deleteLocked 调用方已持有 gate 读锁;删除单个 key,不通知。
func (s *Store) deleteLocked(name string) error {
	l, err := s.lock(name)
	if err != nil {
		return err
	}
	derr := sqlDelete(s.dir, name)
	l.Unlock()
	return derr
}

// Clear 删掉库里所有业务 key(openbox/ 前缀)、背景图和面板设置行(config/*),keep 里列出的名字除外;
// 返回实际删掉的名字(按 key 排序)。用于恢复出厂设置 ——
// 新增的数据只要走 store 就会被清掉,不用回来改清单。
//
// 老版本遗留的 data/state/*.json 也一并清理(如果还能读到),但不动别的东西:
// 非 .json、不合法的文件名、子目录一概不碰。
func (s *Store) Clear(keep ...string) ([]string, error) {
	s.gate.RLock()
	defer s.gate.RUnlock()
	names, err := sqlList(s.dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	var errs []error
	for _, name := range names {
		if slices.Contains(keep, name) {
			continue
		}
		// 官方库里有带子路径的 key(openbox/repair/login-defaults-…、openbox/private/overview-links、
		// openbox/subscription-login/<uuid>…),去掉前缀后不是合法文件名。它们不是我们写的,
		// 但确实属于用户数据,恢复出厂设置要连它们一起清掉;以前这里会报「文件名不合法」,
		// 于是从官方版转过来的机器一按恢复出厂就整段失败。
		if ValidName(name) != nil {
			if err := sqlDeleteKey(s.dir, keyPrefix+name); err != nil {
				errs = append(errs, err)
				continue
			}
			removed = append(removed, name)
			continue
		}
		if err := s.deleteLocked(name); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, name)
	}
	// 背景图的 key 不带 openbox/ 前缀,上面那条 LIKE 列不到,单独删
	if err := sqlDeleteKey(s.dir, keyBackgroundImage); err != nil {
		errs = append(errs, err)
	}
	// 面板设置与官方一样一键一行(config/xxx,同样不带 openbox/ 前缀),一并清掉;名字带 password 的不动
	if err := sqlDeleteSettingRows(s.dir); err != nil {
		errs = append(errs, err)
	}
	// 老版本的 JSON 文件顺手清掉,免得它们继续占着地方让人误会
	if entries, rerr := os.ReadDir(filepath.Join(s.dir, "state")); rerr == nil {
		for _, e := range entries {
			fn := e.Name()
			if e.IsDir() || !strings.HasSuffix(fn, ".json") {
				continue
			}
			name := strings.TrimSuffix(fn, ".json")
			if !nameRe.MatchString(name) || slices.Contains(keep, name) {
				continue
			}
			_ = os.Remove(filepath.Join(s.dir, "state", fn))
		}
	}
	return removed, errors.Join(errs...)
}

func (s *Store) lock(name string) (*sync.Mutex, error) {
	if _, err := s.path(name); err != nil {
		return nil, err
	}
	l := s.lockFor(name)
	l.Lock()
	return l, nil
}

func (s *Store) load(name string, v any) (bool, error) {
	if err := ValidName(name); err != nil {
		return false, err
	}
	return sqlLoad(s.dir, name, v)
}

func (s *Store) save(name string, v any) error {
	if err := ValidName(name); err != nil {
		return err
	}
	return sqlSave(s.dir, name, v)
}

// WriteFileAtomic 把 data 写到 path:同目录临时文件 → 写入 → fsync → 改名 → fsync 目录。
// 任何时刻读到的都是完整的旧内容或完整的新内容,断电也不会留下半个文件。
func WriteFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("store: 创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(perm); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("store: 设置权限失败: %w", err)
	}
	err = nil
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("store: 写入失败: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("store: fsync 失败: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("store: 关闭临时文件失败: %w", err)
	}
	if err = os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("store: 替换文件失败: %w", err)
	}
	return syncDir(dir)
}

// syncDir 让改名 / 删除落盘。有些系统(Windows)不支持目录 fsync,忽略其错误。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer d.Close()
	_ = d.Sync()
	return nil
}
