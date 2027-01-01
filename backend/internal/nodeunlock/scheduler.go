package nodeunlock

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// ScheduleConfig 是档案 unlockSchedule 的运行时形态。
type ScheduleConfig struct {
	IntervalDays int `json:"intervalDays"`
	StartHour    int `json:"startHour"`
}

// DefaultScheduleConfig 对齐上游默认值 intervalDays=3,startHour=4。
func DefaultScheduleConfig() ScheduleConfig { return ScheduleConfig{IntervalDays: 3, StartHour: 4} }

// ParseScheduleConfig 从档案读出 unlockSchedule;缺失或非法字段回落默认值。
func ParseScheduleConfig(profile map[string]any) ScheduleConfig {
	cfg := DefaultScheduleConfig()
	m, _ := profile["unlockSchedule"].(map[string]any)
	if m == nil {
		return cfg
	}
	if v, ok := intValue(m["intervalDays"]); ok && (v == 1 || v == 3 || v == 7) {
		cfg.IntervalDays = v
	}
	if v, ok := intValue(m["startHour"]); ok && v >= 0 && v <= 23 {
		cfg.StartHour = v
	}
	return cfg
}

func intValue(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		i := int(x)
		return i, float64(i) == x
	case int:
		return x, true
	case int64:
		return int(x), true
	}
	return 0, false
}

// Progress 是当前一轮调度任务的进度。
type Progress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// ScheduleStatus 是 GET /api/openbox/unlock-schedule/status 的响应形状(对齐 .5 v0.1.526 实测)。
type ScheduleStatus struct {
	Active                  bool                          `json:"active"`
	Running                 bool                          `json:"running"`
	Progress                Progress                      `json:"progress"`
	Schedule                ScheduleConfig                `json:"schedule"`
	LastRunAt               int64                         `json:"lastRunAt"`
	NextRunAt               int64                         `json:"nextRunAt"`
	DedupedNodes            int                           `json:"dedupedNodes"`
	DedupedChecks           int                           `json:"dedupedChecks"`
	CorrelatedHoldPlatforms []string                      `json:"correlatedHoldPlatforms"`
	LastError               string                        `json:"lastError"`
	HotApplyPending         bool                          `json:"hotApplyPending,omitempty"`
	HotApplyState           string                        `json:"hotApplyState,omitempty"`
	Policies                map[string]UnlockPolicyStatus `json:"policies"`
}

// CatalogEntry 是调度器能看到的一个可探测节点。
type CatalogEntry struct {
	Tag         string
	Fingerprint string
}

// SchedulerOptions 是装配调度器需要的回调。
type SchedulerOptions struct {
	Ledger  *Ledger
	Service *Service
	Catalog func(ctx context.Context) ([]CatalogEntry, error)
	Profile func(ctx context.Context) (map[string]any, error)
	// Groups 返回节点组元数据(名称/id/type/kind/enabled/members/keywords);nil 时按默认自动组解析。
	Groups func(ctx context.Context) ([]any, error)
	// OnHotApply 在一轮结果变化后尝试在线应用派生组(__uf:)。失败返回的错误会记为 lastError 并安排重试。
	OnHotApply func(ctx context.Context, policies []UnlockPolicy) error
	// Now 只给测试替换时钟。
	Now func() time.Time
	// InterNodeDelay 是同一批节点之间的间隔;0 = 默认 200ms;负数 = 不等待(测试)。
	InterNodeDelay time.Duration
	// ProbeTimeout 是单节点探测超时;0 = 55s。
	ProbeTimeout time.Duration
	// Tracker 可选:共享出口协调器，让后台解锁探测给手动测速/手动解锁让路。
	Tracker *egresscoord.Tracker
	// ForegroundPending 可选:报告是否有等待执行的手动前台任务（例如手动带宽测速队列非空）。
	ForegroundPending func() bool
}

// Scheduler 负责定时/补测/退避唤醒与热应用(目标分流解锁筛选)。
type Scheduler struct {
	ledger *Ledger
	svc    *Service
	opts   SchedulerOptions
	now    func() time.Time

	mu              sync.Mutex
	running         bool
	progress        Progress
	lastError       string
	dedupedNodes    int
	dedupedChecks   int
	forceReprobe    bool
	queued          bool
	pendingForce    map[string]bool
	backoffPending  map[string]int64 // platform -> wakeup ms
	missedPeriodic  map[string]bool
	hotApplyPending bool
	hotApplyState   string
	hotApplyRetryAt int64
	lastNow         time.Time
	lastRunCfg      string
	lastPolicyKey   string
	// backgroundYielded 表示最近一轮后台探测因前台任务让路/被抢占而提前结束，待前台释放后继续。
	backgroundYielded bool

	runMu     sync.Mutex // 串行化实际探测轮次
	wake      chan struct{}
	stop      chan struct{}
	wg        sync.WaitGroup
	started   bool
	ctxCancel context.CancelFunc
}

// NewScheduler 创建调度器。
func NewScheduler(opts SchedulerOptions) *Scheduler {
	if opts.Ledger == nil {
		opts.Ledger = NewLedger(nil)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	s := &Scheduler{
		ledger: opts.Ledger, svc: opts.Service, opts: opts, now: now,
		pendingForce: map[string]bool{}, backoffPending: map[string]int64{}, missedPeriodic: map[string]bool{},
		wake: make(chan struct{}, 1), stop: make(chan struct{}),
	}
	if st := opts.Ledger.HotApplyState(); st == "pending" || st == "failed" {
		s.hotApplyPending = true
		s.hotApplyState = st
		s.hotApplyRetryAt = now().UnixMilli()
	}
	return s
}

func (s *Scheduler) logf(format string, args ...any) {
	_ = fmt.Sprintf(format, args...)
}

func (s *Scheduler) backgroundBlocked() bool {
	if s.opts.Tracker != nil && s.opts.Tracker.HasActiveForeground() {
		return true
	}
	return s.opts.ForegroundPending != nil && s.opts.ForegroundPending()
}

func (s *Scheduler) takeBackgroundYielded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	yielded := s.backgroundYielded
	s.backgroundYielded = false
	return yielded
}

func (s *Scheduler) markBackgroundYielded() {
	s.mu.Lock()
	s.backgroundYielded = true
	s.mu.Unlock()
}

// Start 启动后台循环。
func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.stop = make(chan struct{})
	s.wg.Add(1)
	s.mu.Unlock()
	go s.loop()
}

// Stop 停止后台循环;正在进行的探测用调度器内部 context 取消。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return
	}
	s.started = false
	if s.ctxCancel != nil {
		s.ctxCancel()
	}
	close(s.stop)
	s.mu.Unlock()
	s.wg.Wait()
}

// Reset 重新读取状态(档案变化/内核切换后调用)。
func (s *Scheduler) Reset() { s.wakeLoop() }

// OnConfigChanged / OnPolicySelectionChanged / OnNodeRecovered / OnForegroundUnlockChanged / OnKernelReconcile
// 都是外部事件钩子:唤醒调度器重新计算计划。
func (s *Scheduler) OnConfigChanged()          { s.wakeLoop() }
func (s *Scheduler) OnPolicySelectionChanged() { s.wakeLoop() }
func (s *Scheduler) OnNodeRecovered(tag string) {
	if tag == "" {
		return
	}
	s.mu.Lock()
	s.pendingForce[tag] = true
	s.mu.Unlock()
	s.wakeLoop()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.tryHotApply(ctx)
	}()
}
func (s *Scheduler) OnForegroundUnlockChanged() { s.wakeLoop() }
func (s *Scheduler) OnKernelReconcile()         { s.wakeLoop(); s.triggerHotApplyRetry() }

func (s *Scheduler) wakeLoop() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) triggerHotApplyRetry() {
	s.mu.Lock()
	pending := s.hotApplyPending
	s.mu.Unlock()
	if pending {
		s.tryHotApply(context.Background())
	}
}

// ConfirmAppliedUnlockSnapshot 在部署/热应用确认生效后清除待重试状态。
func (s *Scheduler) ConfirmAppliedUnlockSnapshot() {
	s.mu.Lock()
	s.hotApplyPending = false
	s.hotApplyState = "applied"
	s.hotApplyRetryAt = 0
	s.lastError = ""
	s.mu.Unlock()
	s.ledger.SetHotApplyState("applied")
	s.ledger.MarkRunMeta(0, 0, 0, "")
}

func (s *Scheduler) profileNow(ctx context.Context) map[string]any {
	if s.opts.Profile == nil {
		return map[string]any{}
	}
	p, err := s.opts.Profile(ctx)
	if err != nil || p == nil {
		return map[string]any{}
	}
	return p
}

func (s *Scheduler) catalogNow(ctx context.Context) []CatalogEntry {
	if s.opts.Catalog == nil {
		return nil
	}
	list, err := s.opts.Catalog(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]CatalogEntry, 0, len(list))
	for _, e := range list {
		if e.Tag == "" || seen[e.Tag] {
			continue
		}
		seen[e.Tag] = true
		if e.Fingerprint == "" {
			e.Fingerprint = e.Tag
		}
		out = append(out, e)
	}
	return out
}

func (s *Scheduler) groupsNow(ctx context.Context) []map[string]any {
	if s.opts.Groups == nil {
		return nil
	}
	list, err := s.opts.Groups(ctx)
	if err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, raw := range list {
		if m, ok := raw.(map[string]any); ok && m != nil {
			out = append(out, m)
		}
	}
	return out
}

// ComputeNextRunAt 计算 strictly after now 的下一次运行时间(本地时区 startHour,每 intervalDays 天)。
func ComputeNextRunAt(now time.Time, cfg ScheduleConfig) int64 {
	if cfg.IntervalDays != 1 && cfg.IntervalDays != 3 && cfg.IntervalDays != 7 {
		cfg.IntervalDays = 3
	}
	if cfg.StartHour < 0 || cfg.StartHour > 23 {
		cfg.StartHour = 4
	}
	loc := now.Location()
	cand := time.Date(now.Year(), now.Month(), now.Day(), cfg.StartHour, 0, 0, 0, loc)
	if !cand.After(now) {
		cand = cand.AddDate(0, 0, cfg.IntervalDays)
	}
	return cand.UnixMilli()
}

func (s *Scheduler) computeNextRunAt(now time.Time, cfg ScheduleConfig) int64 {
	return ComputeNextRunAt(now, cfg)
}

// ensureNextRunAt 保证 nextRunAt 有效;时钟回拨或过期时重算(避免 now < last 卡死)。
func (s *Scheduler) ensureNextRunAt(now time.Time, cfg ScheduleConfig, metaLastRun, metaNext int64) int64 {
	nowMs := now.UnixMilli()
	maxFuture := now.AddDate(0, 0, cfg.IntervalDays+1).UnixMilli()
	if metaNext == 0 || metaNext > maxFuture || (metaLastRun > 0 && nowMs < metaLastRun) {
		metaNext = s.computeNextRunAt(now, cfg)
	}
	return metaNext
}

// ShouldReprobeExpiredRateLimit 判断平台的 429 退避是否已到期需要复测。
func ShouldReprobeExpiredRateLimit(ps *PlatformState, now time.Time) bool {
	if ps == nil {
		return false
	}
	if ps.RateLimitNotBefore == 0 {
		return false
	}
	return ps.RateLimitNotBefore <= now.UnixMilli()
}

// resolvedPolicy 是带上逻辑出口解析结果的解锁策略。
type resolvedPolicy struct {
	UnlockPolicy
	Kind                string // active / inactive_builtin / inactive_manual
	LogicalTarget       string
	GroupID             string
	Candidates          []string
	ExcludedManualLanes bool
}

// resolveTarget 把策略默认出口解析为上游同口径的逻辑目标。
func resolveTarget(p UnlockPolicy, metas []map[string]any, catalog []CatalogEntry) resolvedPolicy {
	directName, blockName := "直连", "拒绝"
	for _, m := range metas {
		if k, _ := m["kind"].(string); k == "direct" {
			if n, _ := m["name"].(string); n != "" {
				directName = n
			}
		} else if k == "block" {
			if n, _ := m["name"].(string); n != "" {
				blockName = n
			}
		}
	}
	rp := resolvedPolicy{UnlockPolicy: p, LogicalTarget: directName}
	t := strings.TrimSpace(p.Default)
	lower := strings.ToLower(t)
	if lower == "direct" || t == "直连" || t == "builtin-direct" || t == directName {
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = directName
		return rp
	}
	if lower == "block" || t == "拒绝" || t == "builtin-block" || t == blockName {
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = blockName
		return rp
	}
	var found map[string]any
	if t != "" {
		for _, m := range metas {
			name, _ := m["name"].(string)
			id, _ := m["id"].(string)
			if name == t || (id != "" && id == t) {
				found = m
				break
			}
		}
	}
	if found == nil && (lower == "proxy" || t == "") {
		for _, m := range metas {
			if k, _ := m["kind"].(string); k != "" {
				continue
			}
			if en, ok := m["enabled"].(bool); ok && !en {
				continue
			}
			found = m
			break
		}
	}
	if found == nil {
		// 未知目标(含节点 tag)按 core 兜底逻辑走内置直连。
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = directName
		return rp
	}
	name, _ := found["name"].(string)
	id, _ := found["id"].(string)
	typ, _ := found["type"].(string)
	kind, _ := found["kind"].(string)
	enabled := true
	if v, ok := found["enabled"].(bool); ok {
		enabled = v
	}
	if !enabled {
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = directName
		return rp
	}
	if kind == "direct" {
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = name
		if rp.LogicalTarget == "" {
			rp.LogicalTarget = directName
		}
		return rp
	}
	if kind == "block" {
		rp.Kind = "inactive_builtin"
		rp.LogicalTarget = name
		if rp.LogicalTarget == "" {
			rp.LogicalTarget = blockName
		}
		return rp
	}
	switch typ {
	case "selector":
		rp.Kind = "inactive_manual"
		rp.LogicalTarget = name
		return rp
	case "failover":
		rawLanes, _ := found["lanes"].([]any)
		hasAuto := false
		for _, rawLane := range rawLanes {
			lm, _ := rawLane.(map[string]any)
			if lm == nil {
				continue
			}
			if lm["manual"] == true {
				rp.ExcludedManualLanes = true
			} else {
				hasAuto = true
			}
		}
		if !hasAuto {
			rp.Kind = "inactive_manual"
			rp.LogicalTarget = name
			return rp
		}
		rp.Kind = "active"
		rp.LogicalTarget = name
		rp.GroupID = id
		if rp.GroupID == "" {
			rp.GroupID = name
		}
		rp.Candidates = resolveFailoverCandidates(found, catalog)
		return rp
	case "urltest", "loadbalance":
		rp.Kind = "active"
		rp.LogicalTarget = name
		rp.GroupID = id
		if rp.GroupID == "" {
			rp.GroupID = name
		}
		rp.Candidates = resolveGroupCandidates(found, metas, catalog, 0)
		if rp.Candidates == nil {
			rp.Candidates = catalogTags(catalog)
		}
		return rp
	}
	rp.Kind = "inactive_builtin"
	rp.LogicalTarget = directName
	return rp
}

func catalogTags(catalog []CatalogEntry) []string {
	out := make([]string, 0, len(catalog))
	for _, c := range catalog {
		out = append(out, c.Tag)
	}
	return out
}

// resolveGroupCandidates 近似解析组内真实节点:静态成员按名字匹配,动态无关键词组(如「所有-自动」)取全部节点。
func resolveGroupCandidates(g map[string]any, metas []map[string]any, catalog []CatalogEntry, depth int) []string {
	if g == nil || depth > 4 {
		return nil
	}
	typ, _ := g["type"].(string)
	kind, _ := g["kind"].(string)
	if kind == "direct" || kind == "block" || typ == "selector" {
		return nil
	}
	byName := map[string]map[string]any{}
	for _, m := range metas {
		if n, _ := m["name"].(string); n != "" {
			byName[n] = m
		}
	}
	valid := map[string]bool{}
	for _, c := range catalog {
		valid[c.Tag] = true
	}
	out := []string{}
	seen := map[string]bool{}
	add := func(tag string) {
		if valid[tag] && !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	members := strListAny(g["members"])
	keywords := strListAny(g["keywords"])
	_ = byName
	for _, mem := range members {
		if valid[mem] {
			add(mem)
		}
	}
	for _, kw := range keywords {
		kl := strings.ToLower(strings.TrimSpace(kw))
		if kl == "" {
			continue
		}
		for _, c := range catalog {
			if strings.Contains(strings.ToLower(c.Tag), kl) {
				add(c.Tag)
			}
		}
	}
	if len(members) == 0 && len(keywords) == 0 {
		// 动态组无关键词/成员 = 全部节点(默认「所有-自动」等)。
		for _, c := range catalog {
			add(c.Tag)
		}
	}
	return out
}

// resolveFailoverCandidates 返回故障转移自动组非手动页签里出现的真实节点(并集,保序)。
func resolveFailoverCandidates(g map[string]any, catalog []CatalogEntry) []string {
	valid := map[string]bool{}
	for _, c := range catalog {
		valid[c.Tag] = true
	}
	rawLanes, _ := g["lanes"].([]any)
	out := []string{}
	seen := map[string]bool{}
	for _, rawLane := range rawLanes {
		lm, _ := rawLane.(map[string]any)
		if lm == nil || lm["manual"] == true {
			continue
		}
		for _, tag := range strListAny(lm["members"]) {
			if valid[tag] && !seen[tag] {
				seen[tag] = true
				out = append(out, tag)
			}
		}
	}
	return out
}

func strListAny(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return x
	}
	return nil
}

// hasActiveUnlockPolicy 报告档案里是否至少有一条启用的解锁筛选策略。
func hasActiveUnlockPolicy(profile map[string]any) bool {
	for _, p := range ParseUnlockPolicies(profile) {
		if p.Active() {
			return true
		}
	}
	return false
}

func (s *Scheduler) resolvePolicies(ctx context.Context, profile map[string]any, catalog []CatalogEntry) []resolvedPolicy {
	policies := ParseUnlockPolicies(profile)
	metas := s.groupsNow(ctx)
	out := make([]resolvedPolicy, 0, len(policies))
	for _, p := range policies {
		if !p.Active() {
			continue
		}
		p.Required = unlockfilter.NormalizeRequired(p.Required)
		p.Mode = unlockfilter.NormalizeMode(p.Mode)
		if len(p.Required) == 0 {
			continue
		}
		out = append(out, resolveTarget(p, metas, catalog))
	}
	return out
}

// capabilityProbePlatforms 把能力项映射到实际探测平台(netflix:full/originals -> netflix)。
func capabilityProbePlatforms(capability string) []string {
	c := strings.ToLower(strings.TrimSpace(capability))
	if c == "netflix:full" || c == "netflix:originals" {
		return []string{"netflix"}
	}
	if IsPlatform(c) {
		return []string{c}
	}
	return nil
}

func requiredProbePlatforms(resolved []resolvedPolicy) []string {
	set := map[string]bool{}
	for _, rp := range resolved {
		if rp.Kind != "active" {
			continue
		}
		for _, c := range rp.Required {
			for _, pf := range capabilityProbePlatforms(c) {
				set[pf] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for _, id := range PlatformIDs() {
		if set[id] {
			out = append(out, id)
		}
	}
	return out
}

// ComputePoliciesStatus 按账本给每条解锁策略算匹配状态(字段对齐 upstream v0.1.526)。
func (s *Scheduler) ComputePoliciesStatus(resolved []resolvedPolicy) map[string]UnlockPolicyStatus {
	out := map[string]UnlockPolicyStatus{}
	for _, rp := range resolved {
		st := UnlockPolicyStatus{
			PolicyID: rp.ID, Status: rp.Kind, LogicalTarget: rp.LogicalTarget,
			EffectiveOutbound: rp.Name, Filter: append([]string{}, rp.Required...), FilterMode: rp.Mode,
			ExcludedManualLanes: rp.ExcludedManualLanes,
		}
		if rp.ID == "" {
			st.PolicyID = rp.Name
		}
		if rp.Kind != "active" {
			st.EffectiveOutbound = rp.Name
			out[policyStatusKey(rp.UnlockPolicy)] = st
			continue
		}
		st.TotalCount = len(rp.Candidates)
		matched := make([]string, 0)
		untested := make([]string, 0)
		var updatedAt int64
		for _, tag := range rp.Candidates {
			items, has := s.ledger.NodeItems(tag)
			effective, _ := s.ledger.EffectiveNodeItems(tag)
			if e, ok := s.ledger.NodeEntryOf(tag); ok && e.CheckedAt > updatedAt {
				updatedAt = e.CheckedAt
			}
			if !has || !itemsTestedFor(items, rp.Required) {
				untested = append(untested, tag)
				continue
			}
			if nodeMatchesCapabilities(effective, rp.Required, rp.Mode) {
				matched = append(matched, tag)
			}
		}
		st.MatchedCount = len(matched)
		st.UntestedCount = len(untested)
		st.MatchedNodes = matched
		st.UntestedNodes = untested
		st.UpdatedAt = updatedAt
		if len(matched) > 0 {
			st.Status = "active"
			st.EffectiveOutbound = unlockfilter.DerivedTag(rp.GroupID, rp.Required, rp.Mode)
		} else {
			st.EffectiveOutbound = UnlockBlockTag
			if len(untested) > 0 {
				st.Status = "blocked_untested"
			} else {
				st.Status = "blocked_no_match"
			}
		}
		out[policyStatusKey(rp.UnlockPolicy)] = st
	}
	return out
}

func policyStatusKey(p UnlockPolicy) string {
	if p.Name != "" {
		return p.Name
	}
	if p.ID != "" {
		return p.ID
	}
	return p.Default
}

func itemsTestedFor(items map[string]Item, required []string) bool {
	if len(items) == 0 {
		return false
	}
	for _, c := range required {
		for _, pf := range capabilityProbePlatforms(c) {
			if _, ok := items[pf]; !ok {
				return false
			}
		}
	}
	return true
}

func nodeMatchesCapabilities(items map[string]Item, required []string, mode string) bool {
	toks := map[string]bool{}
	for _, c := range ItemsCapabilities(itemsToSlice(items)) {
		toks[c] = true
	}
	return unlockfilter.Match(toks, required, mode)
}

// Status 返回当前调度状态(形状对齐上游 v0.1.526 的 GET /api/openbox/unlock-schedule/status)。
func (s *Scheduler) Status(ctx context.Context) ScheduleStatus {
	profile := s.profileNow(ctx)
	cfg := ParseScheduleConfig(profile)
	var catalog []CatalogEntry
	if hasActiveUnlockPolicy(profile) {
		catalog = s.catalogNow(ctx)
	}
	resolved := s.resolvePolicies(ctx, profile, catalog)
	now := s.now()

	s.mu.Lock()
	running := s.running
	progress := s.progress
	lastErr := s.lastError
	hotPending := s.hotApplyPending
	hotState := s.hotApplyState
	s.mu.Unlock()
	if hotState == "" {
		hotState = s.ledger.HotApplyState()
	}

	lastRunAt, nextRunAt, _, metaErr := s.ledger.Meta()
	active := len(resolved) > 0
	dedupedNodes, dedupedChecks := 0, 0
	if active {
		nextRunAt = s.ensureNextRunAt(now, cfg, lastRunAt, nextRunAt)
		// 对齐上游 deduped 计数:计划内唯一节点数 / 去重后的「节点+探测平台」检查数。
		nodeSet := map[string]bool{}
		checkSet := map[string]bool{}
		for _, rp := range resolved {
			if rp.Kind != "active" {
				continue
			}
			for _, tag := range rp.Candidates {
				nodeSet[tag] = true
				for _, c := range rp.Required {
					for _, pf := range capabilityProbePlatforms(c) {
						checkSet[tag+"|"+pf] = true
					}
				}
			}
		}
		dedupedNodes = len(nodeSet)
		dedupedChecks = len(checkSet)
	} else {
		nextRunAt = 0
	}
	if lastErr == "" {
		lastErr = metaErr
	}
	if le := s.ledger.LoadError(); le != nil && lastErr == "" {
		lastErr = le.Error()
	}
	holds := s.ledger.CorrelatedHoldPlatforms(now)
	pol := s.ComputePoliciesStatus(resolved)
	return ScheduleStatus{
		Active: active, Running: running, Progress: progress, Schedule: cfg,
		LastRunAt: lastRunAt, NextRunAt: nextRunAt,
		DedupedNodes: dedupedNodes, DedupedChecks: dedupedChecks,
		CorrelatedHoldPlatforms: holds, LastError: lastErr,
		HotApplyPending: hotPending, HotApplyState: hotState, Policies: pol,
	}
}

// RunOptions 是内部运行参数。
type RunOptions struct {
	Force         bool
	Trigger       string
	OnlyTags      []string
	OnlyPlatforms []string
}

// RunNow 同步执行一轮复测(供 POST /unlock-schedule/run 的异步 goroutine 或测试调用)。
func (s *Scheduler) RunNow(ctx context.Context, force bool) (*ScheduleStatus, error) {
	return s.Run(ctx, RunOptions{Force: force, Trigger: "manual"})
}

// Run 执行一轮探测/复测并更新账本。只探测当前启用策略实际需要的平台(netflix:full -> netflix 等),
// 按节点指纹去重、遵守 429 退避(force 时忽略退避强制刷新)。
func (s *Scheduler) Run(ctx context.Context, opts RunOptions) (*ScheduleStatus, error) {
	start := time.Now()
	st, err := s.run(ctx, opts)
	taskmetrics.Observe("unlock.run", time.Since(start), err)
	return st, err
}

func (s *Scheduler) run(ctx context.Context, opts RunOptions) (*ScheduleStatus, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	now := s.now()
	profile := s.profileNow(ctx)
	cfg := ParseScheduleConfig(profile)
	catalog := s.catalogNow(ctx)
	s.pruneRemovedNodes(catalog)
	resolved := s.resolvePolicies(ctx, profile, catalog)
	workPolicies := make([]UnlockPolicy, 0, len(resolved))
	for _, rp := range resolved {
		if rp.Kind == "active" {
			workPolicies = append(workPolicies, rp.UnlockPolicy)
		}
	}
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}
	if len(workPolicies) == 0 {
		// 没有可执行的自动组解锁策略(全部 inactive):不改账本、不探测。
		st := s.Status(ctx)
		return &st, nil
	}
	tags := make([]CatalogEntry, 0, len(catalog))
	if len(opts.OnlyTags) > 0 {
		want := map[string]bool{}
		for _, t := range opts.OnlyTags {
			want[t] = true
		}
		for _, c := range catalog {
			if want[c.Tag] {
				tags = append(tags, c)
			}
		}
	} else {
		tags = catalog
	}

	groupsByFP := map[string][]CatalogEntry{}
	fpOrder := []string{}
	for _, c := range tags {
		fp := c.Fingerprint
		if fp == "" {
			fp = c.Tag
		}
		if _, ok := groupsByFP[fp]; !ok {
			fpOrder = append(fpOrder, fp)
		}
		groupsByFP[fp] = append(groupsByFP[fp], c)
	}
	dedupedNodes := len(tags)
	dedupedChecks := len(fpOrder)

	requiredPlatforms := requiredProbePlatforms(resolved)
	excludedPlatforms := map[string]bool{}
	if !opts.Force {
		for _, id := range PlatformIDs() {
			if s.ledger.IsPlatformBackoff(id, now) {
				excludedPlatforms[id] = true
			}
		}
	}
	platformsForProbe := []string{}
	for _, id := range requiredPlatforms {
		if excludedPlatforms[id] {
			continue
		}
		if len(opts.OnlyPlatforms) > 0 {
			ok := false
			for _, wanted := range opts.OnlyPlatforms {
				if wanted == id || (id == "netflix" && (wanted == "netflix:full" || wanted == "netflix:originals")) {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		platformsForProbe = append(platformsForProbe, id)
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, errors.New("unlock schedule is already running")
	}
	s.running = true
	s.progress = Progress{Done: 0, Total: len(fpOrder)}
	s.lastError = ""
	s.dedupedNodes = dedupedNodes
	s.dedupedChecks = dedupedChecks
	s.ledger.SetDedupCounts(dedupedNodes, dedupedChecks)
	runCtx, cancel := context.WithCancel(ctx)
	s.ctxCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.running = false
		// 保留上一轮进度(上游完成后 running=false 仍显示 done/total)。
		s.ctxCancel = nil
		s.mu.Unlock()
	}()

	probeTimeout := s.opts.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = 55 * time.Second
	}
	delay := s.opts.InterNodeDelay
	if delay == 0 {
		delay = 200 * time.Millisecond
	}
	var runErr error
	processed := 0
	yielded := false
	for _, fp := range fpOrder {
		if runCtx.Err() != nil {
			runErr = runCtx.Err()
			break
		}
		if s.backgroundBlocked() {
			yielded = true
			break
		}
		group := groupsByFP[fp]
		probeTag := group[0].Tag
		var items []Item
		nodePlatforms := platformsForProbe
		if len(nodePlatforms) > 0 && s.ledger.ChatGPTPlatformHeld(probeTag, now) {
			filtered := make([]string, 0, len(nodePlatforms))
			for _, id := range nodePlatforms {
				if id != "chatgpt" {
					filtered = append(filtered, id)
				}
			}
			nodePlatforms = filtered
		}
		if len(nodePlatforms) > 0 && s.svc != nil {
			cctx, pcancel := context.WithTimeout(runCtx, probeTimeout)
			res, err := s.svc.QueryPlatforms(cctx, probeTag, nodePlatforms)
			pcancel()
			if err != nil {
				if errors.Is(err, ErrEgressBusy) || errors.Is(err, ErrEgressPreempted) {
					yielded = true
					break
				}
				if runCtx.Err() != nil {
					runErr = runCtx.Err()
					break
				}
				for _, id := range nodePlatforms {
					items = append(items, Item{ID: id, Status: StatusFailed})
				}
				runErr = err
			} else if res != nil {
				items = res.AllItems()
			}
		} else if len(platformsForProbe) > 0 {
			s.mu.Lock()
			for _, id := range requiredPlatforms {
				if excludedPlatforms[id] {
					s.recordRateSkippedLocked(id, now, delay)
				}
			}
			s.mu.Unlock()
		}
		for _, c := range group {
			s.ledger.RecordNodeItems(c.Tag, fp, items, scheduleKey(cfg, workPolicies), opts.Trigger, s.now())
		}
		processed++
		s.mu.Lock()
		s.progress.Done = processed
		s.mu.Unlock()
		if delay > 0 && processed < len(fpOrder) {
			select {
			case <-time.After(delay):
			case <-runCtx.Done():
				runErr = runCtx.Err()
			}
		}
	}
	if yielded {
		s.mu.Lock()
		s.backgroundYielded = true
		s.running = false
		s.ctxCancel = nil
		s.mu.Unlock()
		if processed > 0 {
			_ = s.ledger.Save()
		}
		st := s.Status(ctx)
		return &st, nil
	}
	if runErr != nil && runCtx.Err() != nil {
		s.mu.Lock()
		if s.lastError == "" {
			s.lastError = "解锁复测已取消"
		}
		s.mu.Unlock()
	}
	end := s.now()
	metaLast, metaNext, _, _ := s.ledger.Meta()
	next := s.ensureNextRunAt(end, cfg, metaLast, metaNext)
	lastErr := ""
	s.mu.Lock()
	lastErr = s.lastError
	if runErr != nil && lastErr == "" && runCtx.Err() == nil {
		lastErr = runErr.Error()
	}
	s.mu.Unlock()
	s.ledger.MarkRunMeta(end.UnixMilli(), next, end.UnixMilli(), lastErr)
	if err := s.ledger.Save(); err != nil {
		s.mu.Lock()
		if s.lastError == "" {
			s.lastError = err.Error()
		}
		s.mu.Unlock()
	}
	// 本轮探测结束:先落下 running=false,再做热应用并返回最终状态。
	s.mu.Lock()
	s.backgroundYielded = false
	s.running = false
	s.ctxCancel = nil
	s.mu.Unlock()
	// 结果变化后尝试把派生组热应用进内核;失败保留安全态并安排重试。
	s.tryHotApply(ctx)
	st := s.Status(ctx)
	if runErr != nil && runCtx.Err() != nil {
		return &st, runErr
	}
	return &st, nil
}

func scheduleKey(cfg ScheduleConfig, policies []UnlockPolicy) string {
	parts := []string{fmt.Sprintf("%d/%d", cfg.IntervalDays, cfg.StartHour)}
	for _, p := range policies {
		if p.Active() {
			parts = append(parts, p.Name+":"+UnlockFilterHash8(p.Required, p.Mode))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

// pruneRemovedNodes 清掉账本里已不在当前节点目录的条目(tag 或指纹在目录里就保留,改名不丢资格)。
// 节点被移除后再加回时账本里没有旧结论,调度器会立即重新检测,不会沿用旧版本留下的过期结论。
func (s *Scheduler) pruneRemovedNodes(catalog []CatalogEntry) {
	if len(catalog) == 0 {
		return
	}
	keep := make(map[string]bool, len(catalog)*2)
	for _, c := range catalog {
		if c.Tag != "" {
			keep[c.Tag] = true
		}
		if c.Fingerprint != "" {
			keep[c.Fingerprint] = true
		}
	}
	if n := s.ledger.PruneNodes(keep); n > 0 {
		_ = s.ledger.Save()
	}
}

func (s *Scheduler) recordRateSkippedLocked(platform string, now time.Time, delay time.Duration) {
	until := s.ledger.BackoffUntil(platform)
	if until <= now.UnixMilli() {
		until = now.Add(delay).UnixMilli()
	}
	s.backoffPending[platform] = until
	s.missedPeriodic[platform] = true
	s.ledger.MarkBackoffPending(platform, until)
	s.ledger.MarkMissedPeriodic(platform)
}

// needsImmediateRun 判断是否存在账本里缺失的「当前可执行策略要求的平台」结论。
func (s *Scheduler) needsImmediateRun(resolved []resolvedPolicy, catalog []CatalogEntry, now time.Time) bool {
	if len(catalog) == 0 {
		return false
	}
	const cooldown = 10 * time.Minute
	nowMs := now.UnixMilli()
	for _, rp := range resolved {
		if rp.Kind != "active" {
			continue
		}
		for _, tag := range rp.Candidates {
			items, hasEntry := s.ledger.NodeItems(tag)
			var checkedAt int64
			if e, ok := s.ledger.NodeEntryOf(tag); ok {
				checkedAt = e.CheckedAt
			}
			recentlyTried := hasEntry && checkedAt > 0 && nowMs-checkedAt < cooldown.Milliseconds()
			needs := false
			for _, c := range rp.Required {
				for _, pf := range capabilityProbePlatforms(c) {
					if s.ledger.IsPlatformBackoff(pf, now) {
						continue
					}
					if pf == "chatgpt" && s.ledger.ChatGPTPlatformHeld(tag, now) {
						continue
					}
					if _, has := items[pf]; !has || !hasEntry {
						needs = true
					}
				}
			}
			if needs && !recentlyTried {
				return true
			}
		}
	}
	return false
}

func (s *Scheduler) tryHotApply(ctx context.Context) {
	if s.opts.OnHotApply == nil {
		return
	}
	profile := s.profileNow(ctx)
	policies := ParseUnlockPolicies(profile)
	if err := s.opts.OnHotApply(ctx, policies); err != nil {
		msg := err.Error()
		if msg == "" {
			msg = "解锁策略热应用失败，将自动重试"
		}
		s.mu.Lock()
		s.lastError = msg
		s.hotApplyPending = true
		s.hotApplyState = "failed"
		s.hotApplyRetryAt = s.now().Add(30 * time.Second).UnixMilli()
		s.mu.Unlock()
		s.ledger.SetHotApplyState("failed")
		s.ledger.MarkRunMeta(0, 0, 0, msg)
		return
	}
	s.mu.Lock()
	s.hotApplyPending = false
	s.hotApplyState = "applied"
	s.hotApplyRetryAt = 0
	s.lastError = ""
	s.mu.Unlock()
	s.ledger.SetHotApplyState("applied")
	s.ledger.MarkRunMeta(0, 0, 0, "")
}

// loop 是后台调度循环:每秒检查一次到期/退避唤醒/时钟回拨/热应用重试。
func (s *Scheduler) loop() {
	defer s.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-s.wake:
		case <-ticker.C:
		}
		s.tick()
	}
}

func (s *Scheduler) tick() {
	s.mu.Lock()
	busy := s.running || s.queued
	s.mu.Unlock()
	if busy {
		return
	}
	// 周期/增量复测可能持续数分钟;不能按短超时取消,否则每轮跑到一半会被截断。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	now := s.now()
	nowMs := now.UnixMilli()
	backoffDue := false
	for _, ps := range s.ledger.PendingPlatforms() {
		if ps.BackoffPending || ps.CorrelatedHold {
			if (ps.NextRetryAt > 0 && ps.NextRetryAt <= nowMs) || (ps.RateLimitNotBefore > 0 && ps.RateLimitNotBefore <= nowMs) {
				backoffDue = true
			}
		} else if ps.MissedPeriodic {
			backoffDue = true
		}
	}
	s.ledger.ExpireStaleHolds(now)

	profile := s.profileNow(ctx)
	cfg := ParseScheduleConfig(profile)
	// 没有任何启用的筛选策略时不用每秒读全量订阅/节点目录:这台机器平时只有调度状态展示,
	// 目录读取会反复反序列化订阅与节点(实测约 8ms/s CPU)。等策略启用后再读目录并顺带清理旧节点。
	var catalog []CatalogEntry
	if hasActiveUnlockPolicy(profile) {
		catalog = s.catalogNow(ctx)
		s.pruneRemovedNodes(catalog)
	}
	resolved := s.resolvePolicies(ctx, profile, catalog)
	active := len(resolved) > 0
	work := false
	for _, rp := range resolved {
		if rp.Kind == "active" {
			work = true
			break
		}
	}

	s.mu.Lock()
	if !s.lastNow.IsZero() && now.Before(s.lastNow.Add(-time.Minute)) {
		s.backoffPending = map[string]int64{}
		s.missedPeriodic = map[string]bool{}
	}
	s.lastNow = now
	cfgKey := fmt.Sprintf("%d/%d", cfg.IntervalDays, cfg.StartHour)
	policyKey := ""
	for _, rp := range resolved {
		policyKey += rp.Name + ":" + unlockfilter.Hash8(rp.Required, rp.Mode) + ":" + rp.Kind + ":" + rp.GroupID + ","
	}
	cfgChanged := cfgKey != s.lastRunCfg || policyKey != s.lastPolicyKey
	s.lastRunCfg, s.lastPolicyKey = cfgKey, policyKey
	force := s.forceReprobe
	s.forceReprobe = false
	hotPending := s.hotApplyPending
	hotRetry := s.hotApplyRetryAt
	s.mu.Unlock()

	if cfgChanged {
		s.ledger.SetSchedule(cfg)
		s.wakeLoop()
	}
	if work && s.backgroundBlocked() {
		s.markBackgroundYielded()
		return
	}
	if work && s.takeBackgroundYielded() {
		if _, err := s.Run(ctx, RunOptions{Trigger: "resume"}); err != nil {
			s.logf("resume run: %v", err)
		}
		return
	}
	if active {
		lastRunAt, nextRunAt, _, _ := s.ledger.Meta()
		next := s.ensureNextRunAt(now, cfg, lastRunAt, nextRunAt)
		if work && (force || (next > 0 && next <= now.UnixMilli())) {
			if next > 0 && next <= now.UnixMilli() {
				s.mu.Lock()
				for _, pf := range requiredProbePlatforms(resolved) {
					s.missedPeriodic[pf] = true
					s.ledger.MarkMissedPeriodic(pf)
				}
				s.mu.Unlock()
			}
			if _, err := s.Run(ctx, RunOptions{Force: force, Trigger: "periodic"}); err != nil {
				s.mu.Lock()
				if s.lastError == "" {
					s.lastError = err.Error()
				}
				s.mu.Unlock()
			}
			return
		}
	}
	if work && backoffDue {
		if _, err := s.Run(ctx, RunOptions{Trigger: "backoff"}); err != nil {
			s.logf("backoff wake run: %v", err)
		}
		return
	}
	if work && s.needsImmediateRun(resolved, catalog, now) {
		if _, err := s.Run(ctx, RunOptions{Trigger: "delta"}); err != nil {
			s.logf("delta run: %v", err)
		}
		return
	}
	if hotPending && hotRetry > 0 && hotRetry <= now.UnixMilli() {
		s.tryHotApply(ctx)
	}
}

// TriggerRun 异步触发一轮运行(供 API 使用)。若已在运行/排队返回 false。
func (s *Scheduler) TriggerRun(force bool, trigger string) bool {
	s.mu.Lock()
	if s.running || s.queued {
		s.mu.Unlock()
		return false
	}
	s.queued = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			s.mu.Lock()
			s.queued = false
			s.mu.Unlock()
		}()
		if _, err := s.Run(ctx, RunOptions{Force: force, Trigger: trigger}); err != nil {
			s.mu.Lock()
			if s.lastError == "" {
				s.lastError = err.Error()
			}
			s.mu.Unlock()
		}
	}()
	return true
}

// IsRunningOrQueued 报告是否有运行/排队中的轮次(API /run 返回 started/queued 用)。
func (s *Scheduler) IsRunningOrQueued() (running, queued bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running, s.queued
}

// BackoffWakeup 返回下一次 429 退避唤醒时间(0 表示没有)。
func (s *Scheduler) BackoffWakeup() int64 { return s.ledger.NextHoldExpiry() }

// DedupedCounts 返回最近一轮的去重计数。
func (s *Scheduler) DedupedCounts() (nodes, checks int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dedupedNodes, s.dedupedChecks
}

// MissedPeriodicPlatforms 返回有待补测标记的平台。
func (s *Scheduler) MissedPeriodicPlatforms() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.missedPeriodic))
	for id := range s.missedPeriodic {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
