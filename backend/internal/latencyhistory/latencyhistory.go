// Package latencyhistory 攒每个节点 / 节点组最近 10 次测速结果,后端记、所有浏览器共享。
// 响应形状取自前端 api/openbox.ts 的 OpenboxLatencyHistory 和 store/latencyHistory.ts 的用法,没有参照上游:
//   - 样本 {time, delay, node?}:time 是 RFC3339 时间,delay 是毫秒,0 表示不通;
//     节点组的样本带 node(当时选中的节点),节点自己的没有;
//   - 每个名字只留最新 10 条,按时间从旧到新;同一时刻只留一条;
//   - updatedAt 是最近一次真有内容变化的时刻(毫秒),前端每 15 秒拿它和手头的比,变了才拉整份。
package latencyhistory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	// MaxSamples 每个名字最多留几条(与前端 MAX_LATENCY_HISTORY 一致)。
	MaxSamples = 10
	// MaxNames 最多记多少个名字,防止文件无限长大。
	MaxNames = 5000
	// MaxPerRequest 一次 POST samples 最多几条。
	MaxPerRequest = 500
	maxNameLen    = 200
	maxDelayMs    = 10 * 60 * 1000
	fileName      = "latency-history"
	// v0.1.521:延迟历史改为异步防抖合并落盘。上游 v0.1.526 NewLatencyHistory 默认值:
	// 尾部防抖 12 秒、自首次变脏最长 30 秒(scheduleMainFlushLocked)。
	defaultFlushDelay   = 12 * time.Second
	defaultFlushMaxWait = 30 * time.Second
)

// Sample 是一次测速结果。
type Sample struct {
	Time     string  `json:"time"`
	Delay    int     `json:"delay"`
	Node     string  `json:"node,omitempty"`
	Reason   string  `json:"reason,omitempty"`
	URL      string  `json:"url,omitempty"`
	Expected *string `json:"expected,omitempty"`
	// Src 是这条样本的来源:空 = 内核测的,"probe" = 面板临时实例测的(与上游 v0.1.511 一致)。
	Src string `json:"src,omitempty"`
}

// History 是名字 → 样本(从旧到新)。
type History map[string][]Sample

// Input 是面板上报的一条(超时):没有 node。
type Input struct {
	Name     string `json:"name"`
	Time     string `json:"time"`
	Delay    int    `json:"delay"`
	Node     string `json:"-"`
	Reason   string `json:"-"`
	URL      string `json:"-"`
	Expected string `json:"-"`
}

// InputError 是上报的内容有问题(400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

type file struct {
	History History `json:"history"`
	// Archive 存当前内核里已经不存在的名字的历史(与上游按指纹归档等价,只是按名字归档):
	// API 只返回 History,同名节点回来时再取回,避免换订阅 / 切内核丢历史。
	Archive   History `json:"archive,omitempty"`
	UpdatedAt int64   `json:"updatedAt"`
}

// Service 读写延迟历史。
type Service struct {
	Store *store.Store
	// Kernel 读内核当前的代理和测速记录;nil 或返回 error 时 Sync 只回现有的历史。
	Kernel func(ctx context.Context) ([]singbox.KernelProxy, error)
	Now    func() time.Time
	// Observe 每合入一条新的节点样本(不含节点组的)调一次,delay<=0 是失败;重复的样本不会再调。
	// 给「节点质量」攒 24 小时的检测统计用;在 store 的更新锁里调,回调里不能再碰这份历史。nil 不调。
	Observe func(name string, at time.Time, delay int)
	// File 是存放历史的文件名(在 store 里);空 = "latency-history"。站点延迟用另一个文件,和节点历史互不混。
	File string
	// GroupTest 返回组的测速地址与期望状态,用于给内核同步来的组样本补 url/expected(511 形状)。
	GroupTest func(name string) (url, expected string)
	// NodeTest 返回节点的测速地址与期望状态,用于给内核同步来的节点样本补 url/expected(511 形状)。
	NodeTest func(name string) (url, expected string)
	// NodeTestDefaults 可选:设置后一次 Sync 最多调用一次,返回值供本次所有节点样本共用。
	// 生产用它避免每个节点都重复读档案;需要按节点变化时留空并设置 NodeTest。
	NodeTestDefaults func() (url, expected string)
	// GroupTestDefaults 可选:设置后一次 Sync 最多调用一次,返回组名到测速设置的映射。
	// 生产用它避免每个自动组都重复读内核配置;需要按组查询时留空并设置 GroupTest。
	GroupTestDefaults func() map[string][2]string
	// FlushDelay / FlushMaxWait 是异步落盘的尾部防抖与自首次变脏的最长等待;<=0 用 526 默认 12s / 30s。
	// 只给测试缩短窗口用,生产留空即对齐上游。
	FlushDelay   time.Duration
	FlushMaxWait time.Duration

	mu         sync.Mutex // 保护下面的内存缓存、脏标记与定时器
	flushMu    sync.Mutex // 串行化 JSON 序列化与 SQLite 写入
	loaded     bool
	f          *file
	dirty      bool
	dirtySeq   uint64
	firstDirty time.Time
	timer      *time.Timer
	timerGen   uint64
	closed     bool
	writeFile  func(name string, v any) error // 仅单测注入写失败/写次数;nil 走 Store.Save
}

func (s *Service) file() string {
	if s.File != "" {
		return s.File
	}
	return fileName
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Get 返回整份历史和 updatedAt(从没记过是空表和 0)。
func (s *Service) Get(context.Context) (History, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.ensureLoadedLocked()
	if err != nil {
		return nil, 0, err
	}
	return cloneHistory(f.History), f.UpdatedAt, nil
}

func (s *Service) ensureLoadedLocked() (*file, error) {
	if s.loaded && s.f != nil {
		return s.f, nil
	}
	f := &file{}
	if _, err := s.Store.Load(s.file(), f); err != nil {
		return nil, fmt.Errorf("读取延迟历史失败: %w", err)
	}
	if f.History == nil {
		f.History = History{}
	}
	s.f = f
	s.loaded = true
	return f, nil
}

func cloneSamples(in []Sample) []Sample {
	if in == nil {
		return nil
	}
	out := make([]Sample, len(in))
	copy(out, in)
	return out
}

func cloneHistory(in History) History {
	if in == nil {
		return nil
	}
	out := make(History, len(in))
	for name, list := range in {
		out[name] = cloneSamples(list)
	}
	return out
}

func cloneFile(in *file) *file {
	out := &file{UpdatedAt: in.UpdatedAt}
	if in.History != nil {
		out.History = cloneHistory(in.History)
	}
	if in.Archive != nil {
		out.Archive = cloneHistory(in.Archive)
	}
	return out
}

// Add 记面板上报的样本(超时),返回整份最新的历史。任何一条不合法整批拒绝,什么都不记。
func (s *Service) Add(_ context.Context, in []Input) (History, error) {
	if len(in) > MaxPerRequest {
		return nil, &InputError{Msg: fmt.Sprintf("一次最多上报 %d 条", MaxPerRequest)}
	}
	type item struct {
		name string
		smp  Sample
	}
	items := make([]item, 0, len(in))
	for i, x := range in {
		name := strings.TrimSpace(x.Name)
		if name == "" || len([]rune(name)) > maxNameLen {
			return nil, &InputError{Msg: fmt.Sprintf("第 %d 条的名字为空或太长", i+1)}
		}
		t, err := parseTime(x.Time)
		if err != nil {
			return nil, &InputError{Msg: fmt.Sprintf("第 %d 条的时间不是有效的 RFC3339 时间", i+1)}
		}
		if x.Delay < 0 || x.Delay > maxDelayMs {
			return nil, &InputError{Msg: fmt.Sprintf("第 %d 条的延迟不在 0 – %d 毫秒内", i+1, maxDelayMs)}
		}
		smp := Sample{Time: t.UTC().Format(time.RFC3339Nano), Delay: x.Delay, Node: x.Node, Reason: x.Reason, URL: x.URL}
		if x.URL != "" || x.Expected != "" {
			exp := x.Expected
			smp.Expected = &exp
		}
		items = append(items, item{name, smp})
	}
	var out History
	err := s.mutate(func(f *file) bool {
		changed := false
		for _, it := range items {
			changed = s.merge(f, it.name, it.smp) || changed
		}
		out = cloneHistory(f.History)
		return changed
	})
	return out, err
}

// Item 是要记的一条带线路的样本(站点延迟用)。
type Item struct {
	Name   string
	Sample Sample
}

// Record 记几条样本(调用方保证内容合法:名字非空、时间是 RFC3339、延迟在范围内),返回整份最新的历史。
func (s *Service) Record(_ context.Context, items []Item) (History, error) {
	var out History
	err := s.mutate(func(f *file) bool {
		changed := false
		for _, it := range items {
			changed = s.merge(f, it.Name, it.Sample) || changed
		}
		out = cloneHistory(f.History)
		return changed
	})
	if err != nil {
		return nil, err
	}
	if out == nil { // 没有变化时回调不填 out:读现有的
		h, _, err := s.Get(context.Background())
		return h, err
	}
	return out, nil
}

// sampleTest 返回一个内核代理的测速地址与期望状态(511:节点和自动测速组带,普通 selector 不带)。
func (s *Service) sampleTest(p singbox.KernelProxy) (string, string) {
	if isGroup(p.Type) {
		if s.GroupTest == nil {
			return "", ""
		}
		u, exp := s.GroupTest(p.Name)
		u = strings.TrimSpace(u)
		if u == "" {
			return "", ""
		}
		return u, strings.TrimSpace(exp)
	}
	if s.NodeTest == nil {
		return "", ""
	}
	u, exp := s.NodeTest(p.Name)
	u = strings.TrimSpace(u)
	if u == "" {
		return "", ""
	}
	return u, strings.TrimSpace(exp)
}

// isBuiltinOutbound:内置直连 / 拒绝 / 全局入口不是节点,不进延迟历史(511 的 API 里没有这些 key)。
func isBuiltinOutbound(p singbox.KernelProxy) bool {
	name := strings.ToUpper(strings.TrimSpace(p.Name))
	if name == "GLOBAL" || name == "DIRECT" || name == "REJECT" || name == "REJECT-DROP" || name == "PASS" || name == "COMPATIBLE" {
		return true
	}
	if strings.HasPrefix(name, "__OPENBOX_BUILTIN_") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(p.Type)) {
	case "direct", "reject", "block", "rejectdrop", "reject-drop", "pass", "compatible", "dns":
		return true
	}
	return false
}

// Sync 读一次内核,把它记着的测速结果合进来,返回整份历史。内核读不到不是错误(没有新东西可合),照样回现有的。
// 内核里 delay 为 0 的不记(测失败时内核是删记录,不会留 0;超时由面板自己上报)。
// 内核读得到时同时对齐 511 的键集合与字段:当前不存在的名字移进 Archive(不再从 API 返回),
// 当前节点 / 自动测速组的旧样本补上 url / expected。
func (s *Service) Sync(ctx context.Context) (History, error) {
	var proxies []singbox.KernelProxy
	kernelOK := false
	if s.Kernel != nil {
		if p, err := s.Kernel(ctx); err == nil {
			proxies = p
			kernelOK = true
		}
	}
	return s.syncWithProxies(ctx, proxies, kernelOK)
}

// SyncWithProxies 用调用方刚读到的内核代理快照合入历史,不再单独请求一次内核(后台调度器已经读过)。
func (s *Service) SyncWithProxies(ctx context.Context, proxies []singbox.KernelProxy) (History, error) {
	return s.syncWithProxies(ctx, proxies, true)
}

func (s *Service) syncWithProxies(ctx context.Context, proxies []singbox.KernelProxy, kernelOK bool) (History, error) {
	var out History
	type testInfo struct{ url, expected string }
	trimTest := func(u, exp string) testInfo {
		u = strings.TrimSpace(u)
		if u == "" {
			return testInfo{}
		}
		return testInfo{url: u, expected: strings.TrimSpace(exp)}
	}
	var nodeDefault testInfo
	nodeDefaultsReady := false
	nodeDefaults := func() testInfo {
		if nodeDefaultsReady {
			return nodeDefault
		}
		nodeDefaultsReady = true
		if s.NodeTestDefaults != nil {
			u, exp := s.NodeTestDefaults()
			nodeDefault = trimTest(u, exp)
		}
		return nodeDefault
	}
	var groupDefaults map[string]testInfo
	groupDefaultsReady := false
	groupDefaultsOf := func() map[string]testInfo {
		if groupDefaultsReady {
			return groupDefaults
		}
		groupDefaultsReady = true
		groupDefaults = map[string]testInfo{}
		if s.GroupTestDefaults != nil {
			for name, setting := range s.GroupTestDefaults() {
				groupDefaults[name] = trimTest(setting[0], setting[1])
			}
		}
		return groupDefaults
	}
	testCache := map[string]testInfo{}
	testOf := func(p singbox.KernelProxy) (string, string) {
		if ti, ok := testCache[p.Name]; ok {
			return ti.url, ti.expected
		}
		var ti testInfo
		if isGroup(p.Type) && s.GroupTestDefaults != nil {
			ti = groupDefaultsOf()[p.Name]
		} else if !isGroup(p.Type) && s.NodeTestDefaults != nil {
			ti = nodeDefaults()
		} else {
			u, exp := s.sampleTest(p)
			u = strings.TrimSpace(u)
			if u != "" {
				ti = testInfo{url: u, expected: strings.TrimSpace(exp)}
			}
		}
		testCache[p.Name] = ti
		return ti.url, ti.expected
	}
	err := s.mutate(func(f *file) bool {
		changed := false
		active := map[string]bool{}
		types := map[string]string{}
		if kernelOK {
			for _, p := range proxies {
				types[p.Name] = p.Type
				name := strings.TrimSpace(p.Name)
				if name == "" || len([]rune(name)) > maxNameLen || isBuiltinOutbound(p) {
					continue
				}
				active[p.Name] = true
			}
			// 组当前选中的是内置直连 / 拒绝时测不出来的(511 里不会留下 node=直连 的组样本)
			isBuiltinRef := func(name string) bool {
				if name == "" {
					return false
				}
				if typ, ok := types[name]; ok {
					return isBuiltinOutbound(singbox.KernelProxy{Name: name, Type: typ})
				}
				return isBuiltinOutbound(singbox.KernelProxy{Name: name})
			}
			groupSelectsBuiltin := func(p singbox.KernelProxy) bool {
				return isGroup(p.Type) && p.Now != "" && isBuiltinRef(p.Now)
			}
			// 当前不存在的名字归档,不进 API;同名节点回来时从归档取回。
			for name, list := range f.History {
				if active[name] {
					continue
				}
				if len(list) > 0 {
					if f.Archive == nil {
						f.Archive = History{}
					}
					f.Archive[name] = list
				}
				delete(f.History, name)
				changed = true
			}
			for name := range active {
				if list, ok := f.Archive[name]; ok && len(list) > 0 && len(f.History[name]) == 0 {
					f.History[name] = list
					delete(f.Archive, name)
					changed = true
				}
			}
			// 旧样本补 511 字段:节点和自动测速组带 url/expected,普通 selector 不带;
			// 组样本里 node 是内置直连 / 拒绝的旧记录清掉(上游不记这种组样本)。
			for _, p := range proxies {
				if !active[p.Name] {
					continue
				}
				list := f.History[p.Name]
				if len(list) == 0 {
					continue
				}
				if isGroup(p.Type) {
					if groupSelectsBuiltin(p) {
						delete(f.History, p.Name)
						changed = true
						continue
					}
					kept := list[:0]
					for _, item := range list {
						if item.Node != "" && isBuiltinRef(item.Node) {
							changed = true
							continue
						}
						kept = append(kept, item)
					}
					list = kept
					if len(list) == 0 {
						delete(f.History, p.Name)
						changed = true
						continue
					}
				}
				needTest := false
				for i := range list {
					if list[i].URL == "" || list[i].Expected == nil {
						needTest = true
						break
					}
				}
				if needTest {
					if u, exp := testOf(p); u != "" {
						for i := range list {
							if list[i].URL == "" {
								list[i].URL = u
								changed = true
							}
							if list[i].Expected == nil {
								e := exp
								list[i].Expected = &e
								changed = true
							}
						}
					}
				}
				f.History[p.Name] = list
			}
		}
		for _, p := range proxies {
			if strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > maxNameLen || isBuiltinOutbound(p) {
				continue
			}
			{
				typ, ok := types[p.Now]
				if isGroup(p.Type) && p.Now != "" &&
					((ok && isBuiltinOutbound(singbox.KernelProxy{Name: p.Now, Type: typ})) ||
						(!ok && isBuiltinOutbound(singbox.KernelProxy{Name: p.Now}))) {
					continue
				}
			}
			u, exp := testOf(p)
			for _, pt := range p.History {
				t, err := parseTime(pt.Time)
				if err != nil || pt.Delay <= 0 || pt.Delay > maxDelayMs {
					continue
				}
				smp := Sample{Time: t.UTC().Format(time.RFC3339Nano), Delay: pt.Delay}
				if isGroup(p.Type) {
					smp.Node = p.Now
				}
				if u != "" {
					e := exp
					smp.URL = u
					smp.Expected = &e
				}
				changed = s.merge(f, p.Name, smp) || changed
			}
		}
		out = cloneHistory(f.History)
		return changed
	})
	return out, err
}

func isGroup(typ string) bool {
	switch strings.ToLower(typ) {
	case "selector", "urltest", "fallback", "loadbalance":
		return true
	}
	return false
}

// mutate 在内存缓存锁里读改写;fn 返回 false 表示没变化:不标脏、不写盘、不动 updatedAt。
func (s *Service) mutate(fn func(f *file) bool) error {
	_, _, err := s.mutateEx(fn)
	return err
}

// mutateEx 同 mutate,另外返回变更前后的 updatedAt(没变化时两者都等于当前值)。
// v0.1.516:updatedAt 严格单调递增——同一毫秒内多次变更、系统时钟回拨都不会重复或倒退,
// 前端把 updatedAt 当版本水位用(批量测速的增量历史靠它判断能不能合入、要不要重拉整份)。
// v0.1.521:内存立即更新并推进 updatedAt,磁盘写入按 12s 防抖/30s 最长时间异步合并。
func (s *Service) mutateEx(fn func(f *file) bool) (prev, cur int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.ensureLoadedLocked()
	if err != nil {
		return 0, 0, err
	}
	prev = f.UpdatedAt
	if !fn(f) {
		return prev, prev, nil
	}
	cur = s.now().UnixMilli()
	if cur <= prev {
		cur = prev + 1
	}
	f.UpdatedAt = cur
	s.markDirtyLocked(time.Now())
	return prev, cur, nil
}

func (s *Service) flushDelay() time.Duration {
	if s.FlushDelay > 0 {
		return s.FlushDelay
	}
	return defaultFlushDelay
}

func (s *Service) flushMaxWait() time.Duration {
	if s.FlushMaxWait > 0 {
		return s.FlushMaxWait
	}
	return defaultFlushMaxWait
}

// markDirtyLocked 在持有 s.mu 时调用:标脏、推进 dirtySeq(给 flush 判断期间是否又有新变化)并重排定时器。
func (s *Service) markDirtyLocked(now time.Time) {
	s.dirty = true
	s.dirtySeq++
	if s.closed {
		return
	}
	if s.firstDirty.IsZero() {
		s.firstDirty = now
	}
	s.scheduleLocked(now)
}

func (s *Service) scheduleLocked(now time.Time) {
	if s.closed || !s.dirty || s.Store == nil {
		return
	}
	if s.firstDirty.IsZero() {
		s.firstDirty = now
	}
	delay := s.flushDelay()
	maxWait := s.flushMaxWait()
	if maxWait > 0 {
		remain := maxWait - now.Sub(s.firstDirty)
		if remain <= 0 {
			delay = 0
		} else if remain < delay {
			delay = remain
		}
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timerGen++
	gen := s.timerGen
	s.timer = time.AfterFunc(delay, func() { s.runTimerFlush(gen) })
}

func (s *Service) runTimerFlush(gen uint64) {
	s.mu.Lock()
	if s.closed || gen != s.timerGen {
		s.mu.Unlock()
		return
	}
	s.timer = nil
	if !s.dirty {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	_ = s.flushPending()
}

// flushPending 把当前内存快照写到 SQLite。期间又有新变化时不清 dirty 并继续等下一轮;
// 写失败保留脏标记并重试,不让 API 的已成功内存更新回滚。
func (s *Service) flushPending() error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	if s.f == nil || !s.dirty {
		s.mu.Unlock()
		return nil
	}
	snap := cloneFile(s.f)
	seq := s.dirtySeq
	s.firstDirty = time.Time{}
	s.mu.Unlock()

	var err error
	if s.writeFile != nil {
		err = s.writeFile(s.file(), snap)
	} else {
		err = s.Store.Save(s.file(), snap)
	}
	now := time.Now()

	s.mu.Lock()
	if err != nil {
		if s.dirty {
			if s.firstDirty.IsZero() {
				s.firstDirty = now
			}
			s.scheduleLocked(now)
		}
		s.mu.Unlock()
		return err
	}
	if s.dirtySeq == seq {
		s.dirty = false
		s.firstDirty = time.Time{}
		if s.timer != nil {
			s.timer.Stop()
			s.timer = nil
		}
		s.timerGen++
	} else if !s.closed {
		if s.firstDirty.IsZero() {
			s.firstDirty = now
		}
		s.scheduleLocked(now)
	}
	s.mu.Unlock()
	return nil
}

// flushNow 立即落盘(测试与 Close 用);没有脏数据时是空操作。
func (s *Service) flushNow() error { return s.flushPending() }

// Close 停掉定时器并把还没到防抖时间的脏数据写盘。进程优雅退出时调用。
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerGen++
	needFlush := s.dirty && s.f != nil && s.Store != nil
	s.mu.Unlock()
	if !needFlush {
		return nil
	}
	return s.flushPending()
}

// Reset 丢弃内存缓存和未落盘的脏数据并停掉定时器,下次读取重新从数据库加载。
// 恢复出厂清库后调用,避免旧缓存复活或随后把旧数据写回去。
func (s *Service) Reset() {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerGen++
	s.loaded = false
	s.f = nil
	s.dirty = false
	s.dirtySeq++
	s.firstDirty = time.Time{}
	s.mu.Unlock()
}

// Recorded 是一次记录的结果(批量测速 historyScope=batch 用):
// History 是整份最新历史;Changed 只含本次真正改到的名字(每个都是完整样本列表);
// PreviousUpdatedAt / UpdatedAt 是记录前后的版本水位。
type Recorded struct {
	History           History
	Changed           History
	PreviousUpdatedAt int64
	UpdatedAt         int64
}

// RecordWithInfo 记几条样本并返回整份历史、本次改到的名字与前后版本水位。
// 内容不合法由调用方保证(同 Record);写盘失败时 err 非空。
func (s *Service) RecordWithInfo(_ context.Context, items []Item) (Recorded, error) {
	res := Recorded{Changed: History{}}
	prev, cur, err := s.mutateEx(func(f *file) bool {
		changed := false
		for _, it := range items {
			if s.merge(f, it.Name, it.Sample) {
				changed = true
				res.Changed[it.Name] = cloneSamples(f.History[it.Name])
			}
		}
		res.History = cloneHistory(f.History)
		return changed
	})
	res.PreviousUpdatedAt = prev
	res.UpdatedAt = cur
	if err != nil {
		return res, err
	}
	return res, nil
}

// merge 是 merge 加上 Observe 钩子:真合入了一条节点自己的样本才通知。
func (s *Service) merge(f *file, name string, smp Sample) bool {
	if !merge(f, name, smp) {
		return false
	}
	if s.Observe != nil && smp.Node == "" {
		if t, err := parseTime(smp.Time); err == nil {
			s.Observe(name, t, smp.Delay)
		}
	}
	return true
}

// merge 把一条样本并进 name 的列表:同一时刻已有就不动;超出 10 条丢最旧的。返回是否有变化。
func merge(f *file, name string, smp Sample) bool {
	list, exists := f.History[name]
	if !exists && len(f.History) >= MaxNames {
		return false
	}
	nt, _ := parseTime(smp.Time)
	for _, e := range list {
		if et, err := parseTime(e.Time); err == nil && et.Equal(nt) {
			return false
		}
	}
	list = append(append(make([]Sample, 0, len(list)+1), list...), smp) // 复制一份:别在 map 里那个切片的底层数组上排序
	sort.SliceStable(list, func(i, j int) bool {
		a, _ := parseTime(list[i].Time)
		b, _ := parseTime(list[j].Time)
		return a.Before(b)
	})
	if len(list) > MaxSamples {
		list = list[len(list)-MaxSamples:]
		kept := false
		for _, e := range list {
			kept = kept || e.Time == smp.Time
		}
		if !kept { // 比现有的最旧一条还旧,挤进来就被截掉:等于没变化
			return false
		}
	}
	f.History[name] = list
	return true
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty")
	}
	return time.Parse(time.RFC3339Nano, s)
}
