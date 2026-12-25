package nodeunlock

import (
	"context"
	"errors"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
)

// UnlockBatchTask 是批量解锁探测中的一个节点任务。
type UnlockBatchTask struct {
	Tag         string
	Fingerprint string
	Tags        []string // 同指纹共享探测结果的全部 tag
	Platforms   []string // 只探这些平台;空 = 全部
	ScheduleKey string
	Trigger     string
	Force       bool
}

// BatchItem 是单个节点任务的结果。
type BatchItem struct {
	Tag       string
	Items     []Item
	Err       error
	Skipped   []string // 429 退避跳过的平台
	RateLimit []string // 本次遇到 429 的平台
	Preserved bool     // 全 failed 时保留旧结论
	Yielded   string   // 出口协调让路/被抢占原因；非空时未探测也未写账本
}

// UnlockBatchHooks 是批处理对外回调。
type UnlockBatchHooks struct {
	OnProgress            func(done, total int)
	OnRateSkipped         func(tag, platform string, until int64)
	OnPlatformRateLimited func(tag, platform string, until int64)
	OnAllFailed           func(tag string)
	OnNodeResult          func(BatchItem)
}

// UnlockBatchRunner 实现 12 平台批量探测的分块、节点间隔、429 退避与唤醒、并发去重/取消。
// Probe 是底层探测函数(主线用 sing-box 临时内核 ProbesJobsVia;mihomo 可在 Probe 内适配,结果等效)。
type UnlockBatchRunner struct {
	Ledger         *Ledger
	Probe          func(ctx context.Context, tag string, platforms []string) ([]Item, error)
	Now            func() time.Time
	InterNodeDelay time.Duration
	Timeout        time.Duration
	Concurrency    int
	Hooks          UnlockBatchHooks
	// Tracker 可选:共享出口协调器，后台批量探测遇手动任务时让路/被抢占。
	Tracker *egresscoord.Tracker
	// ForegroundPending 可选:报告是否有等待执行的手动前台任务（例如手动带宽队列非空）。
	ForegroundPending func() bool
	// Fingerprint 可选:按 tag 返回稳定节点指纹，用于构造出口资源集。
	Fingerprint func(tag string) string

	mu           sync.Mutex
	backoffUntil map[string]int64
	active       map[string]bool
	cancel       context.CancelFunc
}

// NewUnlockBatchRunner 创建批处理执行器。
func NewUnlockBatchRunner(ledger *Ledger, probe func(ctx context.Context, tag string, platforms []string) ([]Item, error)) *UnlockBatchRunner {
	return &UnlockBatchRunner{
		Ledger: ledger, Probe: probe, Now: time.Now,
		InterNodeDelay: 200 * time.Millisecond, Timeout: 55 * time.Second, Concurrency: 1,
		backoffUntil: map[string]int64{}, active: map[string]bool{},
	}
}

func (r *UnlockBatchRunner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// DetectUnlockBatchLimit 返回一轮批处理允许的并发节点数(路由器资源有限,默认 1 个节点、最多 4 个)。
func DetectUnlockBatchLimit() int {
	n := runtime.NumCPU() / 2
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	return n
}

// filterFor429 从待探平台里剔除处于 429 退避/hold 的平台。
func filterFor429(platforms []string, backoffUntil map[string]int64, nowMs int64) (allowed, skipped []string) {
	for _, id := range platforms {
		if until := backoffUntil[id]; until > nowMs {
			skipped = append(skipped, id)
		} else {
			allowed = append(allowed, id)
		}
	}
	return allowed, skipped
}

// FilterFor429 是导出给调度器/测试用的版本。
func (r *UnlockBatchRunner) FilterFor429(platforms []string, now time.Time) (allowed, skipped []string) {
	r.mu.Lock()
	bo := map[string]int64{}
	for k, v := range r.backoffUntil {
		bo[k] = v
	}
	r.mu.Unlock()
	if r.Ledger != nil {
		for _, id := range PlatformIDs() {
			if until := r.Ledger.BackoffUntil(id); until > bo[id] {
				bo[id] = until
			}
			if ps := r.Ledger.platformSnapshot(id); ps != nil && ps.RateLimitNotBefore > bo[id] {
				bo[id] = ps.RateLimitNotBefore
			}
		}
	}
	return filterFor429(platforms, bo, now.UnixMilli())
}

func (l *Ledger) platformSnapshot(id string) *PlatformState {
	l.mu.Lock()
	defer l.mu.Unlock()
	ps := l.state.Platforms[id]
	if ps == nil {
		return nil
	}
	cp := *ps
	return &cp
}

// PlatformBackoffUntil 返回平台当前退避到期毫秒(0=无)。
func (r *UnlockBatchRunner) PlatformBackoffUntil(platform string) int64 {
	r.mu.Lock()
	until := r.backoffUntil[platform]
	r.mu.Unlock()
	if r.Ledger != nil {
		if u := r.Ledger.BackoffUntil(platform); u > until {
			until = u
		}
	}
	return until
}

// NextBackoffWakeup 返回最近的退避到期时间(0=没有)。
func (r *UnlockBatchRunner) NextBackoffWakeup() int64 {
	r.mu.Lock()
	var next int64
	for _, v := range r.backoffUntil {
		if v > 0 && (next == 0 || v < next) {
			next = v
		}
	}
	r.mu.Unlock()
	if r.Ledger != nil {
		if u := r.Ledger.NextHoldExpiry(); u > 0 && (next == 0 || u < next) {
			next = u
		}
	}
	return next
}

// RecordPlatformOutcome 记录平台结果(429 时写退避并触发回调),返回是否限流与到期时间。
func (r *UnlockBatchRunner) RecordPlatformOutcome(tag, platform string, it Item) (bool, int64) {
	var limited bool
	var until int64
	if r.Ledger != nil {
		limited, until = r.Ledger.RecordPlatformOutcome(tag, platform, it, r.now())
	}
	if limited {
		r.mu.Lock()
		if until > r.backoffUntil[platform] {
			r.backoffUntil[platform] = until
		}
		r.mu.Unlock()
		if r.Hooks.OnPlatformRateLimited != nil {
			r.Hooks.OnPlatformRateLimited(tag, platform, until)
		}
	}
	return limited, until
}

// RestorePlatformBackoff 从账本恢复所有平台的退避(启动恢复/重置时用)。
func (r *UnlockBatchRunner) RestorePlatformBackoff() {
	if r.Ledger == nil {
		return
	}
	bo := map[string]int64{}
	for _, id := range PlatformIDs() {
		if until := r.Ledger.BackoffUntil(id); until > 0 {
			bo[id] = until
		}
	}
	r.mu.Lock()
	r.backoffUntil = bo
	r.mu.Unlock()
}

// ResetBackoff 清除某个平台(空=全部)的内存退避与账本退避状态。
func (r *UnlockBatchRunner) ResetBackoff(platform string) {
	r.mu.Lock()
	if platform == "" {
		r.backoffUntil = map[string]int64{}
	} else {
		delete(r.backoffUntil, platform)
	}
	r.mu.Unlock()
	if r.Ledger != nil {
		r.Ledger.ClearBackoff(platform)
	}
}

type backgroundYieldError struct{ reason string }

func (e *backgroundYieldError) Error() string { return "background unlock yielded: " + e.reason }

func (r *UnlockBatchRunner) backgroundYieldReason() string {
	if r.Tracker != nil && r.Tracker.HasActiveForeground() {
		return "foreground_preempt"
	}
	if r.ForegroundPending != nil && r.ForegroundPending() {
		return "bandwidth_busy"
	}
	return ""
}

func (r *UnlockBatchRunner) taskResources(task UnlockBatchTask) egresscoord.ResourceSet {
	fp := strings.TrimSpace(task.Fingerprint)
	if fp == "" && r.Fingerprint != nil {
		fp = strings.TrimSpace(r.Fingerprint(task.Tag))
	}
	if fp == "" {
		fp = strings.TrimSpace(task.Tag)
	}
	if fp == "" && len(task.Tags) > 0 {
		fp = strings.TrimSpace(task.Tags[0])
	}
	return egresscoord.ResourcesForNode(fp)
}

// shouldYieldBeforeNode 在开始下一个节点前检查取消、出口协调并等待节点间隔。
func (r *UnlockBatchRunner) shouldYieldBeforeNode(ctx context.Context, idx int) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if reason := r.backgroundYieldReason(); reason != "" {
		return &backgroundYieldError{reason: reason}
	}
	if idx == 0 {
		return nil
	}
	if err := r.waitInterNodeDelay(ctx); err != nil {
		return err
	}
	if reason := r.backgroundYieldReason(); reason != "" {
		return &backgroundYieldError{reason: reason}
	}
	return nil
}

func (r *UnlockBatchRunner) waitInterNodeDelay(ctx context.Context) error {
	if r.InterNodeDelay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(r.InterNodeDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *UnlockBatchRunner) emitAllFailed(task UnlockBatchTask, platforms []string, cause error) BatchItem {
	items := make([]Item, 0, len(platforms))
	for _, id := range platforms {
		items = append(items, Item{ID: id, Name: providerName(id), Status: StatusFailed})
	}
	bi := BatchItem{Tag: task.Tag, Items: items, Err: cause}
	if r.Hooks.OnAllFailed != nil {
		r.Hooks.OnAllFailed(task.Tag)
	}
	return bi
}

func providerName(id string) string {
	for _, p := range streamingProviders {
		if p.id == id {
			return p.name
		}
	}
	for _, p := range aiProviders {
		if p.id == id {
			return p.name
		}
	}
	return id
}

func (r *UnlockBatchRunner) recordNodeRateLimits(tag string, items []Item, now time.Time) []string {
	out := []string{}
	for _, it := range items {
		if it.Status == StatusRestricted && it.Detail == DetailRateLimit {
			out = append(out, it.ID)
			until := int64(0)
			if r.Ledger != nil {
				until = r.Ledger.BackoffUntil(it.ID)
				if until == 0 {
					until = now.Add(5 * time.Minute).UnixMilli()
				}
			}
			r.mu.Lock()
			if until > r.backoffUntil[it.ID] {
				r.backoffUntil[it.ID] = until
			}
			r.mu.Unlock()
			if r.Hooks.OnPlatformRateLimited != nil {
				r.Hooks.OnPlatformRateLimited(tag, it.ID, until)
			}
		}
	}
	return out
}

func (r *UnlockBatchRunner) runSingBoxChunk(ctx context.Context, task UnlockBatchTask, platforms []string) ([]Item, error) {
	return r.Probe(ctx, task.Tag, platforms)
}

func (r *UnlockBatchRunner) runMihomoChunk(ctx context.Context, task UnlockBatchTask, platforms []string) ([]Item, error) {
	// 主线探测经临时 sing-box 内核完成结果等效;mihomo 场景复用同一 Probe 适配器。
	return r.Probe(ctx, task.Tag, platforms)
}

// RunChunk 对单个任务执行探测:过滤 429 退避平台 → 调用 Probe → 写账本。
func (r *UnlockBatchRunner) RunChunk(ctx context.Context, task UnlockBatchTask) BatchItem {
	now := r.now()
	platforms := task.Platforms
	if len(platforms) == 0 {
		platforms = PlatformIDs()
	}
	allowed, skipped := r.FilterFor429(platforms, now)
	for _, id := range skipped {
		if r.Hooks.OnRateSkipped != nil {
			r.Hooks.OnRateSkipped(task.Tag, id, r.PlatformBackoffUntil(id))
		}
	}
	if len(allowed) == 0 {
		// 全部平台都在退避窗口内:本轮跳过,保留旧结论。
		return BatchItem{Tag: task.Tag, Skipped: skipped}
	}
	if r.Probe == nil {
		return r.emitAllFailed(task, allowed, errors.New("解锁检测没有配置探测来源"))
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 55 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	var items []Item
	var err error
	if r.Tracker == nil {
		items, err = r.runSingBoxChunk(cctx, task, allowed)
		cancel()
	} else {
		if reason := r.backgroundYieldReason(); reason != "" {
			cancel()
			return BatchItem{Tag: task.Tag, Skipped: skipped, Yielded: reason}
		}
		probeCtx, pcancel := context.WithCancel(cctx)
		claim, ok := r.Tracker.TryAcquire(egresscoord.KindUnlockBg, r.taskResources(task), pcancel)
		if !ok {
			pcancel()
			cancel()
			reason := r.backgroundYieldReason()
			if reason == "" {
				reason = "bandwidth_busy"
			}
			return BatchItem{Tag: task.Tag, Skipped: skipped, Yielded: reason}
		}
		items, err = r.runSingBoxChunk(probeCtx, task, allowed)
		interfered := claim.HadInterference()
		claim.Release()
		pcancel()
		cancel()
		if interfered {
			return BatchItem{Tag: task.Tag, Skipped: skipped, Yielded: "foreground_preempt"}
		}
	}
	if err != nil {
		bi := r.emitAllFailed(task, allowed, err)
		bi.Skipped = skipped
		r.recordToLedger(task, bi.Items, true)
		return bi
	}
	// 只保留被请求平台的项,并按平台顺序。
	byID := map[string]Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	ordered := make([]Item, 0, len(allowed))
	for _, id := range allowed {
		if it, ok := byID[id]; ok {
			ordered = append(ordered, it)
		}
	}
	rateLimited := r.recordNodeRateLimits(task.Tag, ordered, r.now())
	preserved := r.recordToLedger(task, ordered, false)
	return BatchItem{Tag: task.Tag, Items: ordered, Skipped: skipped, RateLimit: rateLimited, Preserved: preserved}
}

func (r *UnlockBatchRunner) recordToLedger(task UnlockBatchTask, items []Item, forceAllFailed bool) bool {
	if r.Ledger == nil {
		return false
	}
	tags := task.Tags
	if len(tags) == 0 {
		tags = []string{task.Tag}
	}
	preserved := false
	now := r.now()
	for _, tag := range tags {
		fp := task.Fingerprint
		if fp == "" {
			fp = task.Tag
		}
		if r.Ledger.RecordNodeItems(tag, fp, items, task.ScheduleKey, task.Trigger, now) {
			preserved = true
		}
	}
	_ = r.Ledger.Save()
	return preserved
}

// RunBatch 并发(Concurrency 限制)执行一批任务;同指纹/同 tag 只探一次,ctx 取消后停止派发并保留已完成结果。
func (r *UnlockBatchRunner) RunBatch(ctx context.Context, tasks []UnlockBatchTask) []BatchItem {
	if r.Ledger != nil {
		r.RestorePlatformBackoff()
	}
	// 按 tag/指纹去重:重复任务的 tag 归并到首个任务的 Tags 列表。
	dedup := make([]UnlockBatchTask, 0, len(tasks))
	seen := map[string]int{}
	for _, t := range tasks {
		key := t.Fingerprint
		if key == "" {
			if len(t.Tags) > 0 && t.Tags[0] != "" {
				key = t.Tags[0]
			} else {
				key = t.Tag
			}
		}
		if idx, ok := seen[key]; ok {
			dedup[idx].Tags = appendUnique(dedup[idx].Tags, t.Tag)
			continue
		}
		seen[key] = len(dedup)
		if len(t.Tags) == 0 {
			t.Tags = []string{t.Tag}
		}
		dedup = append(dedup, t)
	}
	total := len(dedup)
	results := make([]BatchItem, total)
	workers := r.Concurrency
	if workers <= 0 {
		workers = 1
	}
	if workers > DetectUnlockBatchLimit() {
		workers = DetectUnlockBatchLimit()
	}
	if workers > total {
		workers = total
	}
	if workers == 0 {
		return results
	}
	batchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()

	// 并发去重:同一时刻同一 tag 的重复运行由 active 阻止。
	var once sync.Mutex
	next := 0
	done := 0
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				once.Lock()
				if batchCtx.Err() != nil || next >= total {
					once.Unlock()
					return
				}
				idx := next
				next++
				once.Unlock()
				task := dedup[idx]
				r.mu.Lock()
				if r.active[task.Tag] {
					r.mu.Unlock()
					// 已有一个相同的探测在运行:本轮去重跳过。
					results[idx] = BatchItem{Tag: task.Tag, Skipped: PlatformIDs()}
					once.Lock()
					done++
					if r.Hooks.OnProgress != nil {
						r.Hooks.OnProgress(done, total)
					}
					once.Unlock()
					continue
				}
				r.active[task.Tag] = true
				r.mu.Unlock()
				if err := r.shouldYieldBeforeNode(batchCtx, idx); err != nil {
					var ye *backgroundYieldError
					if errors.As(err, &ye) {
						results[idx] = BatchItem{Tag: task.Tag, Yielded: ye.reason}
					} else {
						results[idx] = BatchItem{Tag: task.Tag, Err: err}
					}
				} else {
					results[idx] = r.RunChunk(batchCtx, task)
				}
				r.mu.Lock()
				delete(r.active, task.Tag)
				r.mu.Unlock()
				once.Lock()
				done++
				d := done
				once.Unlock()
				if r.Hooks.OnProgress != nil {
					r.Hooks.OnProgress(d, total)
				}
				if r.Hooks.OnNodeResult != nil {
					r.Hooks.OnNodeResult(results[idx])
				}
			}
		}()
	}
	wg.Wait()
	r.mu.Lock()
	r.cancel = nil
	r.mu.Unlock()
	if ctx.Err() != nil {
		for i := range results {
			if results[i].Tag == "" && i < len(dedup) {
				results[i] = BatchItem{Tag: dedup[i].Tag, Err: ctx.Err()}
			}
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return false })
	return results
}

func appendUnique(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// ClearBackoff 清除账本里某个平台(空=全部)的 429 退避与关联 hold。
func (l *Ledger) ClearBackoff(platform string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	clear := func(ps *PlatformState) {
		if ps == nil {
			return
		}
		ps.RateLimitNotBefore = 0
		ps.RateLimitedAt = 0
		ps.RateLimitCount = 0
		ps.CorrelatedHold = false
		ps.CorrelatedHoldSince = 0
		ps.TaggedParticipants = nil
		ps.BackoffPending = false
	}
	if platform == "" {
		for _, ps := range l.state.Platforms {
			clear(ps)
		}
		l.state.Holds = map[string]HoldState{}
	} else {
		clear(l.state.Platforms[platform])
		for k := range l.state.Holds {
			if len(k) > len(platform)+1 && k[len(k)-len(platform):] == platform {
				delete(l.state.Holds, k)
			}
		}
	}
	l.dirty = true
	_ = l.saveLocked()
}
