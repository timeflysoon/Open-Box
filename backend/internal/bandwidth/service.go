package bandwidth

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// Sample 对应 OpenboxBandwidthSample。
type Sample struct {
	At         int64   `json:"at"`
	Mbps       float64 `json:"mbps"`
	Failed     bool    `json:"failed,omitempty"`
	LowerBound bool    `json:"lowerBound,omitempty"`
	// Basis 是测这条样本时的测速基准(Settings.Basis);空 = 加这个字段之前的记录,按 Cloudflare 算。
	Basis string `json:"basis,omitempty"`
}

// Measurement 对应 OpenboxBandwidthMeasurement。
type Measurement struct {
	Sample
	Enabled     bool     `json:"enabled,omitempty"`
	Pending     bool     `json:"pending,omitempty"`
	RequestedAt int64    `json:"requestedAt,omitempty"`
	CompletedAt int64    `json:"completedAt,omitempty"`
	Error       string   `json:"error,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	History     []Sample `json:"history,omitempty"`
}

// Status 对应 OpenboxBandwidthStatus。
type Status struct {
	Settings   Settings `json:"settings"`
	Nodes      int      `json:"nodes"`
	DailyBytes int64    `json:"dailyBytes"`
	// 526:按「每日最坏情况」估算的上限(按天周期会在单节点当日最多 3 次尝试),
	// 以及当前自然日累计已下载字节 / 测速尝试次数(按本地日历日换日清零)。
	MaxDailyBytesWithRetries int64                  `json:"maxDailyBytesWithRetries"`
	TodayDownloadedBytes     int64                  `json:"todayDownloadedBytes"`
	TodayAttemptCount        int64                  `json:"todayAttemptCount"`
	Running                  bool                   `json:"running"`
	LastError                string                 `json:"lastError"`
	UpdatedAt                int64                  `json:"updatedAt"`
	Measurements             map[string]Measurement `json:"measurements,omitempty"`
	PendingBySubscription    map[string]int         `json:"pendingBySubscription"`
	// CooldownUntil 是测速目标限流时「自动测速暂缓到」的毫秒时间戳;0 或过期 = 没有暂缓。
	// 对齐上游 v0.1.498:面板据此提示「目标限流,已暂缓至 X」。
	CooldownUntil int64 `json:"cooldownUntil,omitempty"`
}

// QueueResult 对应 OpenboxBandwidthQueueResult。
type QueueResult struct {
	Queued                int            `json:"queued"`
	Joined                int            `json:"joined,omitempty"`
	RequestedAt           int64          `json:"requestedAt,omitempty"`
	PendingBySubscription map[string]int `json:"pendingBySubscription"`
}

// ProfileReader 读档案。
type ProfileReader func(ctx context.Context) (map[string]any, error)

// NodeLister 列出可测节点:name、所属订阅 id、是否启用定期检查。
type NodeLister func(ctx context.Context) ([]NodeRef, error)

// NodeRef 是一个可排队的节点。
type NodeRef struct {
	Name           string
	SubscriptionID string
	Enabled        bool // 订阅开了定期带宽检查
}

// Service 带宽状态与排队(测速执行另接;本包先完成状态机与 API 形状)。
type Service struct {
	Store         *store.Store
	Profile       ProfileReader
	Nodes         NodeLister
	Subscriptions SubscriptionLister
	Now           func() time.Time
	Measure       Measurer
	// Tracker 可选:共享出口协调器；nil 时保持原行为不做协调。
	Tracker *egresscoord.Tracker
	// Fingerprint 可选:按节点名返回稳定指纹，用于构造出口资源集。
	Fingerprint func(node string) string
	// foregroundWait 是手动带宽等待其他前台测速释放的最长时间；0 = 500ms，仅供测试调整。
	foregroundWait time.Duration

	mu       sync.Mutex
	running  bool
	lastErr  string
	updated  int64
	pending  map[string]queueItem // node name → item
	measures map[string]Measurement
	// todayDay/todayBytes/todayAttempts:526 的「今日测速用量」,持久化在
	// openbox/bandwidth-daily-usage,跨重启累计、按本地日历日归零。
	todayDay      string
	todayBytes    int64
	todayAttempts int64
	// attempts 按节点记录当日尝试次数与自动补测时刻(仅内存;失败后最多补测 2 次,
	// 每次间隔 30 分钟,单节点单日最多尝试 3 次)。
	attempts map[string]*nodeAttemptState
	// cooldownUntil 是「测速目标限流,自动测速暂缓到这个时刻」的毫秒时间戳(0 = 没有暂缓)。
	// 上游 v0.1.498 起在带宽状态里给这个字段;命中 403 / 429 时记一段暂缓,
	// 让面板能说清「不是坏了,是站点在限流」,而不是只留一条 lastError。
	cooldownUntil int64
}

type queueItem struct {
	SubID       string
	RequestedAt int64
	Manual      bool
}

type nodeAttemptState struct {
	Day      string
	Attempts int
	Retries  int
	RetryAt  int64 // 毫秒;0 = 当前没有待补测
}

const (
	// 526 的自动补测口径:失败当日最多补测 2 次,单节点单日最多 3 次尝试,补测间隔 30 分钟。
	bandwidthMaxAutoRetries  = 2
	bandwidthMaxDailyPerNode = 3
	bandwidthRetryDelay      = 30 * time.Minute
)

func usageDayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

// 对齐 462：排队前先确认目标存在、订阅未停用，错误交给 API 映射成 404 / 409。
var (
	ErrSubscriptionNotFound = errors.New("Subscription not found")
	ErrSubscriptionDisabled = errors.New("Subscription is disabled")
	ErrNodeNotFound         = errors.New("Node not found")
)

// SubscriptionRef 是排队校验需要的订阅最小信息。
type SubscriptionRef struct {
	ID      string
	Enabled bool
}

// SubscriptionLister 列出全部订阅（含停用的），用于对齐 462 的前置校验。
type SubscriptionLister func(ctx context.Context) ([]SubscriptionRef, error)

const histFile = "bandwidth-history"

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) egressForegroundWait() time.Duration {
	if s.foregroundWait > 0 {
		return s.foregroundWait
	}
	return 500 * time.Millisecond
}

func (s *Service) egressResources(node string) egresscoord.ResourceSet {
	var fps []string
	if s.Fingerprint != nil {
		if fp := strings.TrimSpace(s.Fingerprint(node)); fp != "" {
			fps = append(fps, fp)
		}
	}
	return egresscoord.NormalizeResources(egresscoord.ResourceSet{NodeFingerprints: fps})
}

// HasPendingManual 报告队列里是否有待执行的手动测速任务（供解锁后台探测让路判断）。
func (s *Service) HasPendingManual() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.pending {
		if q.Manual {
			return true
		}
	}
	return false
}

// Status 汇总当前测速参数与排队情况。
func (s *Service) Status(ctx context.Context) (Status, error) {
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return Status{}, err
	}
	nodes, err := s.listNodes(ctx)
	if err != nil {
		return Status{}, err
	}
	enabledCount := 0
	for _, n := range nodes {
		if n.Enabled {
			enabledCount++
		}
	}
	// 526 口径:每天最多测几次向上取整;单次上限按十进制 MB(1,000,000 字节)估算。
	perDay := 0
	if settings.IntervalHours > 0 {
		perDay = int(math.Ceil(24.0 / float64(settings.IntervalHours)))
	}
	daily := int64(perDay) * int64(enabledCount) * int64(settings.MaxDownloadMB) * 1_000_000
	maxDailyWithRetries := daily
	if settings.IntervalUnit == UnitDays {
		// 按天周期:每个测速日额外计入 2 次失败补测,极端上限为 3 次/节点。
		maxDailyWithRetries = int64(bandwidthMaxDailyPerNode) * int64(enabledCount) * int64(settings.MaxDownloadMB) * 1_000_000
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.measures == nil {
		s.measures = map[string]Measurement{}
	}
	if s.pending == nil {
		s.pending = map[string]queueItem{}
	}
	// 合并 pending 到 measurements
	ms := map[string]Measurement{}
	for k, v := range s.measures {
		ms[k] = v.forBasis(settings.Basis())
	}
	pendingBy := map[string]int{}
	for name, q := range s.pending {
		m := ms[name]
		m.Pending = true
		m.RequestedAt = q.RequestedAt
		ms[name] = m
		pendingBy[q.SubID]++
	}
	for _, n := range nodes {
		m := ms[n.Name]
		m.Enabled = n.Enabled
		ms[n.Name] = m
	}
	todayBytes, todayAttempts := s.currentTodayUsageLocked(s.now())
	return Status{
		Settings: settings, Nodes: enabledCount, DailyBytes: daily,
		MaxDailyBytesWithRetries: maxDailyWithRetries,
		TodayDownloadedBytes:     todayBytes,
		TodayAttemptCount:        todayAttempts,
		Running:                  s.running, LastError: s.lastErr, UpdatedAt: s.updated,
		Measurements: ms, PendingBySubscription: pendingBy,
		// 已经过了暂缓期的就不带了(前端只在 > now 时提示)
		CooldownUntil: s.activeCooldownLocked(),
	}, nil
}

// currentTodayUsageLocked 返回当前自然日的累计字节和尝试次数;跨日返回 0。调用方需持有 s.mu。
func (s *Service) currentTodayUsageLocked(now time.Time) (int64, int64) {
	if s.todayDay != usageDayKey(now) {
		return 0, 0
	}
	return s.todayBytes, s.todayAttempts
}

// recordTodayUsage 把一次实际测速尝试计入当前自然日(字节与次数),并持久化。
func (s *Service) recordTodayUsage(bytes int64, attempted bool) {
	if bytes < 0 {
		bytes = 0
	}
	attemptInc := int64(0)
	if attempted {
		attemptInc = 1
	}
	if bytes == 0 && attemptInc == 0 {
		return
	}
	now := s.now()
	day := usageDayKey(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.todayDay != day {
		s.todayDay = day
		s.todayBytes = 0
		s.todayAttempts = 0
	}
	s.todayBytes += bytes
	s.todayAttempts += attemptInc
	s.updated = now.UnixMilli()
	_ = s.saveDailyUsageLocked()
}

// activeCooldownLocked 返回仍然有效的暂缓时刻(毫秒);已过期或没设过返回 0。调用方需持有 s.mu。
func (s *Service) activeCooldownLocked() int64 {
	if s.cooldownUntil <= 0 {
		return 0
	}
	now := s.now().UnixMilli()
	if s.cooldownUntil <= now {
		return 0
	}
	return s.cooldownUntil
}

func (s *Service) loadSettings(ctx context.Context) (Settings, error) {
	if s.Profile == nil {
		return DefaultSettings(), nil
	}
	prof, err := s.Profile(ctx)
	if err != nil {
		return Settings{}, err
	}
	return NormalizeSettings(prof["bandwidth"])
}

func (s *Service) listNodes(ctx context.Context) ([]NodeRef, error) {
	if s.Nodes == nil {
		return nil, nil
	}
	return s.Nodes(ctx)
}

// subscription 在启用订阅列表里找一条；没接订阅读取器时保持旧行为，兼容既有单元测试。
func (s *Service) subscription(ctx context.Context, subID string) (SubscriptionRef, error) {
	if s.Subscriptions == nil {
		return SubscriptionRef{ID: subID, Enabled: true}, nil
	}
	subs, err := s.Subscriptions(ctx)
	if err != nil {
		return SubscriptionRef{}, err
	}
	for _, sub := range subs {
		if sub.ID == subID {
			if !sub.Enabled {
				return SubscriptionRef{}, ErrSubscriptionDisabled
			}
			return sub, nil
		}
	}
	return SubscriptionRef{}, ErrSubscriptionNotFound
}

// QueueSubscription 把某订阅下节点排进队。
func (s *Service) QueueSubscription(ctx context.Context, subID string) (QueueResult, error) {
	if _, err := s.subscription(ctx, subID); err != nil {
		return QueueResult{}, err
	}
	nodes, err := s.listNodes(ctx)
	if err != nil {
		return QueueResult{}, err
	}
	ts := s.now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]queueItem{}
	}
	queued, joined := 0, 0
	for _, n := range nodes {
		if n.SubscriptionID != subID {
			continue
		}
		if _, ok := s.pending[n.Name]; ok {
			joined++
			continue
		}
		s.pending[n.Name] = queueItem{SubID: subID, RequestedAt: ts, Manual: true}
		queued++
	}
	s.updated = ts
	return QueueResult{
		Queued: queued, Joined: joined, RequestedAt: ts,
		PendingBySubscription: s.pendingByLocked(),
	}, nil
}

// QueueNode 把单个节点排进队。
func (s *Service) QueueNode(ctx context.Context, name string) (QueueResult, error) {
	nodes, err := s.listNodes(ctx)
	if err != nil {
		return QueueResult{}, err
	}
	var ref *NodeRef
	for i := range nodes {
		if nodes[i].Name == name {
			ref = &nodes[i]
			break
		}
	}
	if ref == nil {
		// 对齐 462：未知节点先拒绝，不能写进 pending。
		return QueueResult{}, ErrNodeNotFound
	}
	ts := s.now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]queueItem{}
	}
	joined := 0
	queued := 0
	if _, ok := s.pending[name]; ok {
		joined = 1
	} else {
		s.pending[name] = queueItem{SubID: ref.SubscriptionID, RequestedAt: ts, Manual: true}
		queued = 1
	}
	s.updated = ts
	return QueueResult{
		Queued: queued, Joined: joined, RequestedAt: ts,
		PendingBySubscription: s.pendingByLocked(),
	}, nil
}

func (s *Service) pendingByLocked() map[string]int {
	out := map[string]int{}
	for _, q := range s.pending {
		out[q.SubID]++
	}
	return out
}

// Samples 返回一个节点的测速历史(从旧到新,含失败的),给「节点质量」按需读;没测过回 nil。
// 只回当前测速站点下的样本。
func (s *Service) Samples(name string) []Sample {
	// 读档案放在加锁之前;读失败按默认站点
	settings, err := s.loadSettings(context.Background())
	if err != nil {
		settings = DefaultSettings()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.measures[name].forBasis(settings.Basis())
	if len(m.History) == 0 {
		return nil
	}
	return append([]Sample(nil), m.History...)
}
