package nodeunlock

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// UnlockScheduleStateKey 是解锁账本与调度状态在 app_storage 里的键(对齐上游 v0.1.514:
// openbox/unlock-schedule-state)。
const UnlockScheduleStateKey = "unlock-schedule-state"

// PlatformState 是账本里一个平台的最近结论、限流/关联 hold 与调度标记。
type PlatformState struct {
	LastCheckedAt       int64    `json:"lastCheckedAt,omitempty"`
	LastStatus          string   `json:"lastStatus,omitempty"`
	LastDetail          string   `json:"lastDetail,omitempty"`
	LastRegion          string   `json:"lastRegion,omitempty"`
	RateLimitedAt       int64    `json:"rateLimitedAt,omitempty"`
	RateLimitCount      int      `json:"rateLimitCount,omitempty"`
	RateLimitNotBefore  int64    `json:"rateLimitNotBefore,omitempty"`
	NextRetryAt         int64    `json:"nextRetryAt,omitempty"`
	CorrelatedHold      bool     `json:"correlatedHold,omitempty"`
	CorrelatedHoldSince int64    `json:"correlatedHoldSince,omitempty"`
	BackoffPending      bool     `json:"backoffPending,omitempty"`
	MissedPeriodic      bool     `json:"missedPeriodic,omitempty"`
	LastCompletedCycle  int64    `json:"lastCompletedCycle"`
	ScheduleKey         string   `json:"scheduleKey,omitempty"`
	DecisiveRegion      string   `json:"decisiveRegion,omitempty"`
	TaggedParticipants  []string `json:"taggedParticipants,omitempty"`
	HotApplyState       string   `json:"hotApplyState,omitempty"`
}

// NodeEntry 是一个节点的最近一次有效解锁结论。AllFailed 时保留旧 Items(不覆盖)。
type NodeEntry struct {
	Tag         string          `json:"tag"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	At          int64           `json:"at"`
	CheckedAt   int64           `json:"checkedAt,omitempty"`
	Items       map[string]Item `json:"items,omitempty"`
	AllFailed   bool            `json:"allFailed,omitempty"`
	ScheduleKey string          `json:"scheduleKey,omitempty"`
	Trigger     string          `json:"trigger,omitempty"`
	PriorPass   map[string]bool `json:"priorPass,omitempty"`
	// DecisiveItems/DecisiveAt 保存每个平台最近一次非 failed 的判定(对应上游 record_json 的 decisive* 字段)。
	// ChatGPT 返回 failed/challenge 时界面照常显示「需人机验证」,但同地区近期通过过的节点在资格判定
	// (解锁派生组/策略匹配)里仍沿用这里的通过结论,直到出现新的非挑战结论或超过 HoldMaxAge。
	DecisiveItems map[string]Item  `json:"decisiveItems,omitempty"`
	DecisiveAt    map[string]int64 `json:"decisiveAt,omitempty"`
	// ChatGPT 连续挑战计数与单节点重试 hold(524:首次 15 分钟,之后 6 小时,最多保留 3 次)。
	ChatGPTChallengeCount int   `json:"chatgptChallengeCount,omitempty"`
	ChatGPTHoldUntil      int64 `json:"chatgptHoldUntil,omitempty"`
}

// HoldState 记录过期清扫用的关联 hold。
type HoldState struct {
	Since int64 `json:"since"`
	Until int64 `json:"until"`
}

// PersistedState 是 openbox/unlock-schedule-state 的落盘形态。
type PersistedState struct {
	Version            int                       `json:"version"`
	Schedule           ScheduleConfig            `json:"schedule,omitempty"`
	LastRunAt          int64                     `json:"lastRunAt,omitempty"`
	NextRunAt          int64                     `json:"nextRunAt,omitempty"`
	LastCompletedCycle int64                     `json:"lastCompletedCycle,omitempty"`
	Nodes              map[string]*NodeEntry     `json:"nodes,omitempty"`
	Platforms          map[string]*PlatformState `json:"platforms,omitempty"`
	Holds              map[string]HoldState      `json:"holds,omitempty"`
	LastError          string                    `json:"lastError,omitempty"`
	DedupedNodes       int                       `json:"dedupedNodes,omitempty"`
	DedupedChecks      int                       `json:"dedupedChecks,omitempty"`
	HotApplyState      string                    `json:"hotApplyState,omitempty"`
}

// Ledger 是解锁结论与平台限流的持久化账本。零值不可用,用 NewLedger。
type Ledger struct {
	mu       sync.Mutex
	st       *store.Store
	state    PersistedState
	loadErr  error
	now      func() time.Time
	onChange func()
	dirty    bool
	legacy   map[string]*Result
}

// NewLedger 创建账本并从 app_storage 恢复。损坏的状态不静默覆盖,记录 loadErr 并从空账本开始。
func NewLedger(st *store.Store) *Ledger {
	l := &Ledger{st: st, now: time.Now}
	l.state = PersistedState{Version: 1, Nodes: map[string]*NodeEntry{}, Platforms: map[string]*PlatformState{}, Holds: map[string]HoldState{}}
	if st != nil {
		var got PersistedState
		ok, err := st.Load(UnlockScheduleStateKey, &got)
		if err != nil {
			l.loadErr = err
		} else if ok {
			if got.Nodes == nil {
				got.Nodes = map[string]*NodeEntry{}
			}
			if got.Platforms == nil {
				got.Platforms = map[string]*PlatformState{}
			}
			if got.Holds == nil {
				got.Holds = map[string]HoldState{}
			}
			if got.Version <= 0 {
				got.Version = 1
			}
			for _, e := range got.Nodes {
				l.initDecisiveLocked(e)
			}
			l.state = got
		}
	}
	if l.st != nil && len(l.state.Nodes) == 0 {
		// 514:从 v511/512 的旧缓存键迁移一次(旧键只读,不删除,便于回滚旧版本)。
		for _, key := range []string{"node-unlock-cache", "node-info-cache"} {
			var raw map[string]json.RawMessage
			ok, err := l.st.Load(key, &raw)
			if err != nil || !ok {
				continue
			}
			for tag, msg := range raw {
				var res Result
				if json.Unmarshal(msg, &res) == nil && !res.Empty() && !res.AllFailed() {
					e := &NodeEntry{Tag: tag, At: res.At, Items: map[string]Item{}}
					for _, it := range res.AllItems() {
						e.Items[it.ID] = it
					}
					e.PriorPass = passedSet(e.Items)
					l.initDecisiveLocked(e)
					l.state.Nodes[tag] = e
				}
			}
			if len(l.state.Nodes) > 0 {
				l.dirty = true
				break
			}
		}
	}
	l.migrateFromNodeInfoCacheLocked()
	l.expireStaleHoldsLocked(l.now())
	return l
}

// LoadError 返回启动恢复状态时的错误(如果有)。
func (l *Ledger) LoadError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loadErr
}

// SetNow 只给测试替换时钟。
func (l *Ledger) SetNow(fn func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fn == nil {
		l.now = time.Now
	} else {
		l.now = fn
	}
}

// SetOnChange 设置账本变化回调(调度器持久化/热应用触发)。
func (l *Ledger) SetOnChange(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onChange = fn
}

func (l *Ledger) nowMs() int64 { return l.now().UnixMilli() }

// migrateFromNodeInfoCacheLocked 从 node-info 缓存里恢复旧的解锁结论(v511 及以前的缓存没有账本)。
// main 可以把旧的 node-info 缓存注入为 LegacyNodeResults;没设置时什么也不做。
func (l *Ledger) migrateFromNodeInfoCacheLocked() {
	if l.legacy == nil || len(l.state.Nodes) > 0 {
		return
	}
	for tag, res := range l.legacy {
		if res == nil || res.Empty() || res.AllFailed() {
			continue
		}
		e := &NodeEntry{Tag: tag, At: res.At, Items: map[string]Item{}}
		for _, it := range res.AllItems() {
			e.Items[it.ID] = it
		}
		e.PriorPass = passedSet(e.Items)
		l.initDecisiveLocked(e)
		l.state.Nodes[tag] = e
	}
}

// SetLegacyNodeResults 注入旧 node-info 缓存(main 在构建账本时调用,用于一次性迁移)。
func (l *Ledger) SetLegacyNodeResults(m map[string]*Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.legacy = m
	l.migrateFromNodeInfoCacheLocked()
}

func passedSet(items map[string]Item) map[string]bool {
	out := map[string]bool{}
	for _, c := range ItemsCapabilities(itemsToSlice(items)) {
		out[c] = true
	}
	return out
}

func itemsToSlice(items map[string]Item) []Item {
	out := make([]Item, 0, len(items))
	for _, it := range items {
		out = append(out, it)
	}
	return out
}

// initDecisiveLocked 补齐旧账本的 decisive 字段(从当前非 failed 结论迁移)。
func (l *Ledger) initDecisiveLocked(e *NodeEntry) {
	if e.DecisiveItems == nil {
		e.DecisiveItems = map[string]Item{}
	}
	if e.DecisiveAt == nil {
		e.DecisiveAt = map[string]int64{}
	}
	for id, it := range e.Items {
		if it.Status == StatusFailed {
			continue
		}
		if _, ok := e.DecisiveItems[id]; !ok {
			e.DecisiveItems[id] = it
			if e.DecisiveAt[id] == 0 {
				e.DecisiveAt[id] = e.At
			}
		}
	}
}

func isChatGPTChallengeItem(it Item) bool {
	return it.ID == "chatgpt" && it.Status == StatusFailed && it.Detail == DetailChallenge
}

// isRateLimitItem:429 在上游 ChatGPT 新检测里是 failed/rate_limit,其余平台仍是 restricted/rate_limit。
func isRateLimitItem(it Item) bool {
	return it.Detail == DetailRateLimit
}

// effectiveItemsLocked 返回用于资格/策略判定的结论:ChatGPT 挑战显示的 failed/challenge 若满足
// 「同地区、近期通过、未超过连续挑战上限」则用 DecisiveItems 里的上次通过结论代替。
func (l *Ledger) effectiveItemsLocked(e *NodeEntry, ms int64) map[string]Item {
	out := make(map[string]Item, len(e.Items))
	for k, v := range e.Items {
		out[k] = v
	}
	cur, ok := out["chatgpt"]
	if !ok || !isChatGPTChallengeItem(cur) {
		return out
	}
	d, has := e.DecisiveItems["chatgpt"]
	at := e.DecisiveAt["chatgpt"]
	if has && d.Status == StatusYes && d.Region == cur.Region && at > 0 && ms >= at && ms-at <= HoldMaxAgeMs() {
		out["chatgpt"] = d
	}
	return out
}

func (l *Ledger) platformLocked(id string) *PlatformState {
	ps := l.state.Platforms[id]
	if ps == nil {
		ps = &PlatformState{}
		l.state.Platforms[id] = ps
	}
	return ps
}

// ExpireStaleHolds 清理过期的关联 hold 与超过窗口的限流计数。
func (l *Ledger) ExpireStaleHolds(now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expireStaleHoldsLocked(now)
}

func (l *Ledger) expireStaleHoldsLocked(now time.Time) int {
	ms := now.UnixMilli()
	removed := 0
	for k, h := range l.state.Holds {
		if h.Until > 0 && h.Until <= ms {
			delete(l.state.Holds, k)
			removed++
			l.dirty = true
		}
	}
	const maxAge = int64(24 * time.Hour / time.Millisecond)
	for id, ps := range l.state.Platforms {
		if ps.CorrelatedHold && ps.CorrelatedHoldSince > 0 && ms-ps.CorrelatedHoldSince > maxAge {
			ps.CorrelatedHold = false
			ps.CorrelatedHoldSince = 0
			ps.TaggedParticipants = nil
			ps.RateLimitNotBefore = 0
			ps.NextRetryAt = 0
			ps.BackoffPending = false
			l.dirty = true
			removed++
		}
		if ps.RateLimitNotBefore > 0 && ps.RateLimitNotBefore <= ms && !ps.CorrelatedHold {
			ps.RateLimitNotBefore = 0
			ps.BackoffPending = false
			ps.NextRetryAt = 0
			l.dirty = true
			removed++
		}
		if ps.RateLimitedAt > 0 && ms-ps.RateLimitedAt > maxAge {
			ps.RateLimitedAt = 0
			ps.RateLimitCount = 0
			l.dirty = true
		}
		_ = id
	}
	for _, e := range l.state.Nodes {
		if e.ChatGPTHoldUntil > 0 && e.ChatGPTHoldUntil <= ms {
			e.ChatGPTHoldUntil = 0
			l.dirty = true
		}
		if at := e.DecisiveAt["chatgpt"]; at > 0 && ms-at > maxAge {
			delete(e.DecisiveItems, "chatgpt")
			delete(e.DecisiveAt, "chatgpt")
			l.dirty = true
		}
	}
	return removed
}

// HoldMaxAge 返回关联 hold 的最长保留时间。
func HoldMaxAge() time.Duration { return 24 * time.Hour }

// NextHoldExpiry 返回最近一个 hold / 限流退避到期的毫秒时间戳(0 表示没有)。
func (l *Ledger) NextHoldExpiry() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	var next int64
	for _, h := range l.state.Holds {
		if h.Until > 0 && (next == 0 || h.Until < next) {
			next = h.Until
		}
	}
	for _, ps := range l.state.Platforms {
		if ps.RateLimitNotBefore > 0 && (next == 0 || ps.RateLimitNotBefore < next) {
			next = ps.RateLimitNotBefore
		}
	}
	return next
}

// HoldMaxAgeMs 对齐上游命名的毫秒形式。
func HoldMaxAgeMs() int64 { return HoldMaxAge().Milliseconds() }

// CorrelatedHoldPlatforms 返回当前处于关联 hold 的平台(稳定排序)。
func (l *Ledger) CorrelatedHoldPlatforms(now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireStaleHoldsLocked(now)
	out := []string{}
	for id, ps := range l.state.Platforms {
		if ps.CorrelatedHold {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// SetSchedule 保存当前调度配置(变化时持久化)。
func (l *Ledger) SetSchedule(cfg ScheduleConfig) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state.Schedule != cfg {
		l.state.Schedule = cfg
		l.dirty = true
		l.saveLocked()
	}
}

// Schedule 返回已保存的调度配置。
func (l *Ledger) Schedule() ScheduleConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.Schedule
}

// MarkRunMeta 记录一轮运行的开始/结束信息。
func (l *Ledger) MarkRunMeta(lastRunAt, nextRunAt, lastCompletedCycle int64, lastErr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lastRunAt > 0 {
		// 时钟回拨保护:不能用更小的时间覆盖已记录的运行时间。
		if lastRunAt > l.state.LastRunAt {
			l.state.LastRunAt = lastRunAt
		}
	}
	if nextRunAt > 0 {
		l.state.NextRunAt = nextRunAt
	}
	if lastCompletedCycle > l.state.LastCompletedCycle {
		l.state.LastCompletedCycle = lastCompletedCycle
	}
	l.state.LastError = lastErr
	l.dirty = true
	l.saveLocked()
}

// Meta 返回运行元数据快照。
func (l *Ledger) Meta() (lastRunAt, nextRunAt, lastCompletedCycle int64, lastErr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.LastRunAt, l.state.NextRunAt, l.state.LastCompletedCycle, l.state.LastError
}

// Save 强制持久化账本。
func (l *Ledger) Save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.saveLocked()
}

func (l *Ledger) saveLocked() error {
	l.dirty = false
	if l.st == nil {
		return nil
	}
	err := l.st.Save(UnlockScheduleStateKey, &l.state)
	if err != nil {
		l.dirty = true
	}
	return err
}

// IsPlatformBackoff 判断平台当前是否在 429 退避窗口内。
func (l *Ledger) IsPlatformBackoff(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.state.Platforms[id]
	if ps == nil {
		return false
	}
	return ps.RateLimitNotBefore > now.UnixMilli() || ps.CorrelatedHold
}

// BackoffUntil 返回平台退避到期时间(0 表示无)。
func (l *Ledger) BackoffUntil(id string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.state.Platforms[id]
	if ps == nil {
		return 0
	}
	if ps.CorrelatedHold && ps.CorrelatedHoldSince > 0 {
		until := ps.CorrelatedHoldSince + HoldMaxAgeMs()
		if ps.RateLimitNotBefore > until {
			until = ps.RateLimitNotBefore
		}
		return until
	}
	return ps.RateLimitNotBefore
}

// RecordPlatformOutcome 记录一个平台在一个节点上的探测结果,处理 429 退避与关联 hold。
// 返回是否处于 429 退避以及新的退避到期毫秒。
func (l *Ledger) RecordPlatformOutcome(tag, id string, it Item, now time.Time) (rateLimited bool, backoffUntil int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ms := now.UnixMilli()
	ps := l.platformLocked(id)
	ps.LastCheckedAt = ms
	if isRateLimitItem(it) {
		ps.RateLimitedAt = ms
		ps.RateLimitCount++
		if ps.RateLimitCount >= 2 && !ps.CorrelatedHold {
			ps.CorrelatedHold = true
			ps.CorrelatedHoldSince = ms
			ps.TaggedParticipants = nil
		}
		if ps.CorrelatedHold {
			until := ps.CorrelatedHoldSince + HoldMaxAgeMs()
			if until > ps.RateLimitNotBefore {
				ps.RateLimitNotBefore = until
			}
			if tag != "" && !containsString(ps.TaggedParticipants, tag) {
				ps.TaggedParticipants = append(ps.TaggedParticipants, tag)
			}
			l.state.Holds[tag+"|"+id] = HoldState{Since: ps.CorrelatedHoldSince, Until: until}
		} else {
			// 指数退避:5m, 10m, 20m, 40m, 上限 1h。
			delay := 5 * time.Minute
			for i := 1; i < ps.RateLimitCount && delay < time.Hour; i++ {
				delay *= 2
			}
			if delay > time.Hour {
				delay = time.Hour
			}
			ps.RateLimitNotBefore = ms + delay.Milliseconds()
		}
		ps.BackoffPending = true
		ps.NextRetryAt = ps.RateLimitNotBefore
		l.dirty = true
		return true, ps.RateLimitNotBefore
	}
	if it.Status != StatusFailed {
		ps.LastStatus = it.Status
		ps.LastDetail = it.Detail
		if it.Region != "" {
			ps.LastRegion = it.Region
			ps.DecisiveRegion = it.Region
		}
		ps.RateLimitCount = 0
		ps.RateLimitedAt = 0
		ps.RateLimitNotBefore = 0
		ps.CorrelatedHold = false
		ps.CorrelatedHoldSince = 0
		ps.TaggedParticipants = nil
		ps.BackoffPending = false
		ps.MissedPeriodic = false
		ps.NextRetryAt = 0
		l.dirty = true
	}
	return false, ps.RateLimitNotBefore
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// NodeFingerprint 用节点结构算一个稳定的 16 位指纹(用于同名/相似节点去重与重命名后 token 继承)。
func NodeFingerprint(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// RecordNodeItems 记录一个节点的完整探测结果。返回是否保留了旧结论。
func (l *Ledger) RecordNodeItems(tag, fp string, items []Item, scheduleKey, trigger string, now time.Time) (preserved bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ms := now.UnixMilli()
	l.expireStaleHoldsLocked(now)
	prev := l.state.Nodes[tag]
	e := prev
	if e == nil {
		e = &NodeEntry{Tag: tag, Items: map[string]Item{}}
	}
	l.initDecisiveLocked(e)
	if fp != "" {
		e.Fingerprint = fp
	}
	e.CheckedAt = ms
	e.ScheduleKey = scheduleKey
	e.Trigger = trigger

	next := map[string]Item{}
	// 先继承旧结论:同平台本次 failed 且旧结论有效时保留旧项(旧的唯一结论不被一次超时清掉)。
	if prev != nil {
		for id, it := range prev.Items {
			if it.Status != StatusFailed {
				next[id] = it
			}
		}
	}
	allFailed := true
	seen := map[string]bool{}
	incomingRaw := map[string]Item{}
	var challenge *Item
	for i := range items {
		it := items[i]
		if it.ID == "" {
			continue
		}
		seen[it.ID] = true
		incomingRaw[it.ID] = it
		if isChatGPTChallengeItem(it) {
			// 524:人机验证是「有结论」的失败,要显示出来(不能当成超时把旧 yes 藏在下面)。
			allFailed = false
			cp := it
			challenge = &cp
			next[it.ID] = it
			continue
		}
		if it.Status != StatusFailed {
			allFailed = false
			next[it.ID] = it
		} else if _, hasOld := next[it.ID]; !hasOld {
			next[it.ID] = it
		}
	}
	hasNormalDecisive := false
	for id := range seen {
		if id == "chatgpt" && challenge != nil {
			continue
		}
		if next[id].Status != StatusFailed {
			hasNormalDecisive = true
		}
	}
	if len(seen) == 0 || allFailed {
		// 全 failed(不是人机验证):旧结论原样保留,只记录已尝试。
		e.AllFailed = true
		if prev == nil {
			e.Items = itemsToMap(items)
		}
		l.state.Nodes[tag] = e
		l.dirty = true
		return prev != nil && len(prev.Items) > 0
	}
	if challenge != nil {
		l.applyChatGPTChallengeLocked(e, *challenge, now)
	}
	if raw, ok := incomingRaw["chatgpt"]; ok && challenge == nil {
		e.ChatGPTChallengeCount = 0
		e.ChatGPTHoldUntil = 0
		if raw.Status != StatusFailed {
			e.DecisiveItems["chatgpt"] = raw
			e.DecisiveAt["chatgpt"] = ms
		}
	}
	// 合并平台结论(未包含的平台保持旧值)。
	for id, it := range next {
		if !seen[id] || id == "chatgpt" && challenge != nil {
			continue
		}
		if it.Status != StatusFailed {
			if id != "chatgpt" {
				e.DecisiveItems[id] = it
				e.DecisiveAt[id] = ms
			}
			l.recordPlatformLocked(tag, id, it, now)
		}
	}
	e.Items = next
	e.AllFailed = false
	if hasNormalDecisive {
		e.At = ms
	}
	eff := l.effectiveItemsLocked(e, ms)
	e.PriorPass = passedSet(eff)
	l.state.Nodes[tag] = e
	l.dirty = true
	return false
}

// applyChatGPTChallengeLocked 处理 ChatGPT failed/challenge:
// 同地区近期通过(24h 内)且连续挑战未超过 3 次时保留资格(DecisiveItems),首次 hold 15 分钟,
// 之后 6 小时;超出上限则清掉保留资格,让派生组不再把该节点当通过。
func (l *Ledger) applyChatGPTChallengeLocked(e *NodeEntry, it Item, now time.Time) {
	ms := now.UnixMilli()
	e.ChatGPTChallengeCount++
	if e.ChatGPTChallengeCount > 3 {
		e.ChatGPTChallengeCount = 3
		delete(e.DecisiveItems, "chatgpt")
		delete(e.DecisiveAt, "chatgpt")
		e.ChatGPTHoldUntil = ms + int64(15*time.Minute/time.Millisecond)
		return
	}
	d, has := e.DecisiveItems["chatgpt"]
	at := e.DecisiveAt["chatgpt"]
	regionOK := it.Region == "TOR" || chatgptRegions[it.Region]
	recent := at > 0 && ms >= at && ms-at <= HoldMaxAgeMs()
	if !has || d.Status != StatusYes || d.Region != it.Region || !regionOK || !recent {
		delete(e.DecisiveItems, "chatgpt")
		delete(e.DecisiveAt, "chatgpt")
		e.ChatGPTChallengeCount = 3
		e.ChatGPTHoldUntil = ms + int64(15*time.Minute/time.Millisecond)
		return
	}
	delay := int64(15 * time.Minute / time.Millisecond)
	if e.ChatGPTChallengeCount >= 2 {
		delay = int64(6 * time.Hour / time.Millisecond)
	}
	e.ChatGPTHoldUntil = ms + delay
}

func (l *Ledger) recordPlatformLocked(tag, id string, it Item, now time.Time) {
	ms := now.UnixMilli()
	ps := l.platformLocked(id)
	ps.LastCheckedAt = ms
	if isRateLimitItem(it) {
		ps.RateLimitedAt = ms
		ps.RateLimitCount++
		if ps.RateLimitCount >= 2 && !ps.CorrelatedHold {
			ps.CorrelatedHold = true
			ps.CorrelatedHoldSince = ms
			ps.TaggedParticipants = nil
		}
		if ps.CorrelatedHold {
			until := ps.CorrelatedHoldSince + HoldMaxAgeMs()
			if until > ps.RateLimitNotBefore {
				ps.RateLimitNotBefore = until
			}
			if tag != "" && !containsString(ps.TaggedParticipants, tag) {
				ps.TaggedParticipants = append(ps.TaggedParticipants, tag)
			}
			l.state.Holds[tag+"|"+id] = HoldState{Since: ps.CorrelatedHoldSince, Until: until}
		} else {
			delay := 5 * time.Minute
			for i := 1; i < ps.RateLimitCount && delay < time.Hour; i++ {
				delay *= 2
			}
			if delay > time.Hour {
				delay = time.Hour
			}
			ps.RateLimitNotBefore = ms + delay.Milliseconds()
		}
		ps.BackoffPending = true
		ps.NextRetryAt = ps.RateLimitNotBefore
		return
	}
	ps.LastStatus = it.Status
	ps.LastDetail = it.Detail
	if it.Region != "" {
		ps.LastRegion = it.Region
		ps.DecisiveRegion = it.Region
	}
	ps.RateLimitCount = 0
	ps.RateLimitedAt = 0
	ps.RateLimitNotBefore = 0
	ps.NextRetryAt = 0
	ps.CorrelatedHold = false
	ps.CorrelatedHoldSince = 0
	ps.TaggedParticipants = nil
	ps.BackoffPending = false
	ps.MissedPeriodic = false
}

func itemsToMap(items []Item) map[string]Item {
	out := map[string]Item{}
	for _, it := range items {
		if it.ID != "" {
			out[it.ID] = it
		}
	}
	return out
}

// NodeItems 返回节点的最新结论(含保留的旧结论)。
func (l *Ledger) NodeItems(tag string) (map[string]Item, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	if e == nil {
		return nil, false
	}
	out := make(map[string]Item, len(e.Items))
	for k, v := range e.Items {
		out[k] = v
	}
	return out, true
}

// EffectiveNodeItems 返回资格/策略判定用的结论(ChatGPT 挑战期间用保留的同地区通过结论)。
func (l *Ledger) EffectiveNodeItems(tag string) (map[string]Item, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	if e == nil {
		return nil, false
	}
	return l.effectiveItemsLocked(e, l.nowMs()), true
}

// ChatGPTPlatformHeld 返回该节点 ChatGPT 挑战 hold 是否仍生效(用于调度器跳过该节点上的 chatgpt)。
func (l *Ledger) ChatGPTPlatformHeld(tag string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	return e != nil && e.ChatGPTHoldUntil > now.UnixMilli()
}

// NodeEntryOf 返回节点账本条目副本。
func (l *Ledger) NodeEntryOf(tag string) (NodeEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	if e == nil {
		return NodeEntry{}, false
	}
	cp := *e
	cp.Items = make(map[string]Item, len(e.Items))
	for k, v := range e.Items {
		cp.Items[k] = v
	}
	cp.DecisiveItems = make(map[string]Item, len(e.DecisiveItems))
	for k, v := range e.DecisiveItems {
		cp.DecisiveItems[k] = v
	}
	cp.DecisiveAt = make(map[string]int64, len(e.DecisiveAt))
	for k, v := range e.DecisiveAt {
		cp.DecisiveAt[k] = v
	}
	cp.PriorPass = passedSet(l.effectiveItemsLocked(e, l.nowMs()))
	return cp, true
}

// HasPriorPass 判断节点是否有某个解锁能力项的历史成功结论(平台 ID 归一为能力项)。
func (l *Ledger) HasPriorPass(tag, platform string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	if e == nil {
		return false
	}
	items := l.effectiveItemsLocked(e, l.nowMs())
	tok := NormalizeCapability(platform)
	if tok == "" {
		if id := strings.ToLower(strings.TrimSpace(platform)); id != "" {
			for _, c := range ItemsCapabilities(itemsToSlice(items)) {
				if c == id || strings.HasPrefix(c, id+":") {
					return true
				}
			}
		}
		return false
	}
	for _, c := range ItemsCapabilities(itemsToSlice(items)) {
		if c == tok {
			return true
		}
	}
	return false
}

// PassedTokens 返回节点当前解锁通过的能力项 token(netflix:full / netflix:originals 等)。
func (l *Ledger) PassedTokens(tag string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.state.Nodes[tag]
	if e == nil {
		return nil
	}
	return ItemsCapabilities(itemsToSlice(l.effectiveItemsLocked(e, l.nowMs())))
}

// EffectiveTokensForFingerprint 汇总同一指纹节点(改名/重复订阅)的有效解锁 token。
func (l *Ledger) EffectiveTokensForFingerprint(fp string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	set := map[string]bool{}
	for _, e := range l.state.Nodes {
		if fp == "" || e.Fingerprint != fp {
			continue
		}
		// 判定当前有效:最近一次有效结论仍为通过(挑战保留期内沿用同地区通过资格)。
		for _, c := range ItemsCapabilities(itemsToSlice(l.effectiveItemsLocked(e, l.nowMs()))) {
			set[c] = true
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// InspectNodeForPolicy 返回节点对某条策略解锁能力筛选条件的匹配结果与原因。
func (l *Ledger) InspectNodeForPolicy(tag string, required []string, mode string) (bool, string) {
	if len(required) == 0 {
		return true, ""
	}
	l.mu.Lock()
	e := l.state.Nodes[tag]
	var items map[string]Item
	if e != nil {
		items = l.effectiveItemsLocked(e, l.nowMs())
	}
	l.mu.Unlock()
	if e == nil || len(items) == 0 {
		return false, "no_result"
	}
	toks := map[string]bool{}
	for _, c := range ItemsCapabilities(itemsToSlice(items)) {
		toks[c] = true
	}
	if mode == "" {
		mode = "and"
	}
	if mode == "or" {
		for _, p := range required {
			id := NormalizeCapability(p)
			if id != "" && toks[id] {
				return true, ""
			}
		}
		return false, "unmatched"
	}
	for _, p := range required {
		id := NormalizeCapability(p)
		if id == "" || !toks[id] {
			return false, "unmatched"
		}
	}
	return true, ""
}

// EvaluatePlatformDelta 比较节点新结果与旧结果,返回状态发生变化的能力项 / 平台 ID。
func EvaluatePlatformDelta(prev, next map[string]Item) []string {
	old := map[string]bool{}
	cur := map[string]bool{}
	for _, c := range ItemsCapabilities(itemsToSlice(prev)) {
		old[c] = true
	}
	for _, c := range ItemsCapabilities(itemsToSlice(next)) {
		cur[c] = true
	}
	changed := []string{}
	for c := range old {
		if !cur[c] {
			changed = append(changed, c)
		}
	}
	for c := range cur {
		if !old[c] {
			changed = append(changed, c)
		}
	}
	sort.Strings(changed)
	return changed
}

// PruneNodes 删除已不在节点目录里的账本条目,返回删除数量。
func (l *Ledger) PruneNodes(keep map[string]bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for tag, e := range l.state.Nodes {
		if keep[tag] || (e.Fingerprint != "" && keep[e.Fingerprint]) {
			continue
		}
		delete(l.state.Nodes, tag)
		n++
		l.dirty = true
	}
	return n
}

// Snapshot 返回账本状态的只读 JSON 副本(诊断/测试用)。
func (l *Ledger) Snapshot() PersistedState {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, _ := json.Marshal(l.state)
	var out PersistedState
	_ = json.Unmarshal(b, &out)
	return out
}

// NormalizeCapabilityList 去空白、转小写、去重并保序;忽略未知能力项。
func NormalizeCapabilityList(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		id := NormalizeCapability(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// NormalizePlatformList 去空白、去重并保序;忽略未知平台。
func NormalizePlatformList(list []string) []string {
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		id := strings.TrimSpace(raw)
		if !IsPlatform(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// MarkBackoffPending 标记平台进入 429 退避待唤醒(持久化 NextRetryAt/BackoffPending)。
func (l *Ledger) MarkBackoffPending(platform string, until int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.platformLocked(platform)
	if until > ps.RateLimitNotBefore {
		ps.RateLimitNotBefore = until
	}
	ps.BackoffPending = true
	ps.NextRetryAt = until
	l.state.Holds[platform] = HoldState{Since: l.nowMs(), Until: until}
	l.dirty = true
}

// MarkMissedPeriodic 标记平台有一次错过的周期复测(等待补测)。
func (l *Ledger) MarkMissedPeriodic(platform string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.platformLocked(platform)
	ps.MissedPeriodic = true
	l.dirty = true
}

// SetHotApplyState 记录解锁策略热应用状态(applied / pending / failed)。
func (l *Ledger) SetHotApplyState(state string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state.HotApplyState = state
	for _, ps := range l.state.Platforms {
		ps.HotApplyState = state
	}
	l.dirty = true
}

// SetDedupCounts 持久化最近一轮的去重计数。
func (l *Ledger) SetDedupCounts(nodes, checks int) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state.DedupedNodes = nodes
	l.state.DedupedChecks = checks
	l.dirty = true
}

// DedupCounts 返回持久化的去重计数。
func (l *Ledger) DedupCounts() (nodes, checks int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.DedupedNodes, l.state.DedupedChecks
}

// PendingPlatforms 返回待复测/退避待唤醒/错过周期的平台标记(诊断/测试用)。
func (l *Ledger) PendingPlatforms() map[string]PlatformState {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]PlatformState{}
	for id, ps := range l.state.Platforms {
		if ps.BackoffPending || ps.MissedPeriodic || ps.NextRetryAt > 0 || ps.CorrelatedHold {
			out[id] = *ps
		}
	}
	return out
}

// PlatformStateOf 返回平台状态副本。
func (l *Ledger) PlatformStateOf(id string) (PlatformState, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.state.Platforms[id]
	if ps == nil {
		return PlatformState{}, false
	}
	return *ps, true
}

// RestoreBackoff 把平台退避恢复到账本(RestorePlatformBackoff 的对账入口)。
func (l *Ledger) RestoreBackoff(platform string, until int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.platformLocked(platform)
	ps.RateLimitNotBefore = until
	ps.NextRetryAt = until
	ps.BackoffPending = until > l.nowMs()
	l.dirty = true
}

// HotApplyState 返回持久化的解锁策略热应用状态。
func (l *Ledger) HotApplyState() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.HotApplyState
}
