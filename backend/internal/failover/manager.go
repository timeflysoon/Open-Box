package failover

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 故障转移管理器:按每个组的检测间隔去测各页签的节点,按结果改父 selector 的当前选择(主备切换)。
//
// 逻辑对齐上游(参考 v0.1.462 的 engine/failover-core.mjs 与 system/failover-manager.mjs,
// 字段与节奏按 v0.1.509 的 /api/openbox/failover/status 校准):
//
//   - 一轮:GET /proxies 确认内核可达、父组和页签引用都在(部署到一半 / 内核重启时不动手);
//     组内所有有效节点各测一次(同一节点被几个页签共用只测一次),多节点页签先让内核按已有结果
//     重选(reselect_only)再读回 now 确认内核实际选中的是通过的节点;确认不了的页签这轮算「未知」,
//     不算恢复也不算失败。
//   - 页签健康:通过 = 有节点通过;失败 = 所有有效节点都明确失败;其余 = 未知。空页签永远不可用。
//   - 决策:当前页签仍通过就留着(备用延迟更低不是切换理由)。当前页签确认失败 → 10 秒后强制复查
//     当前页签一次 → 复查通过就回到正常周期,复查仍不通才按页签顺序转到第一个通过的候选(不看
//     档案里的 failureThreshold);当前不是主用、主用连续通过满 recoveryHoldMs 且开了「恢复后切回」
//     就切回主用;全部候选都确认失败就切到兜底拒绝(不转直连),之后每 60 秒复查一次,有候选恢复
//     再切回去;未知不触发任何切换。
//   - 用户改了页签顺序(按稳定页签 id 的先后比)是一次「按新优先级重选」的待办:更靠前的页签这轮
//     确认通过就挪过去,不要求当前页签先失败、也和「恢复后切回」开关无关。
//   - 切换 = PUT /proxies/<父组> {name},再读回 now 确认;失败保留实际状态并记原因。
//
// 自动选择是运行状态,不回写用户的页签顺序;只把「当前在哪个页签」按稳定页签 id 记在运行数据里,
// 配置重新生成后据此恢复关联,但健康一定重新检测过才动手。
//
// 调度:每个组的轮次各跑各的,Step 只把到点的组派出去、不等它们跑完;配置一变各组按顺序错开 2 秒
// 再开始。测速都经面板全局的一份名额(和内核的 4 个一样多),用户点出来的与复查轮排在前,
// 例行检测排在后。

const (
	defaultIntervalMs  = 300000 // 组没设间隔时的默认值(和 core 的 300s 一致)
	minIntervalMs      = 5000   // 上游 roundIntervalOf 的下限:再短就是在轰炸节点
	defaultTimeoutMs   = 5000
	defaultConcurrency = 4
	maxErrLen          = 200

	// 当前页签不通之后多久复查一次(上游 RECHECK_DELAY_MS)
	recheckDelay = 10 * time.Second
	// 已经切到兜底拒绝时多久再看一次(上游 REJECT_RETRY_MS)
	rejectRetry = 60 * time.Second
	// 513:选定备用页签前，目标最近一次通过结果超过 30 秒就先强制现网复测再切。
	backupFreshness = 30 * time.Second
	// 内核读不到 / 父组和映射对不上时多久再看一次
	skipRetry = 10 * time.Second
	// 配置一变各组首轮错开多少
	firstRoundStagger = 2 * time.Second
	// 一轮最长多久:超过就当卡住了,作废重来
	roundWatchdog = time.Hour
)

// 取值与前端 latencyReasonText 认得的 kind 一致。
const (
	KindTimeout  = "timeout"
	KindNotFound = "not-found"
	KindError    = "error"
)

// NodeResult 对应前端 OpenboxFailoverLaneStatus.nodes 里的一项。
type NodeResult struct {
	OK     *bool   `json:"ok"`
	Delay  *int    `json:"delay"` // 毫秒
	At     int64   `json:"at"`    // 测的时间(毫秒时间戳)
	Reason *string `json:"reason"`
	Kind   *string `json:"kind,omitempty"`
	Error  *string `json:"error,omitempty"`
}

// Round 是正在跑的一轮的进度(前端「检测中 x / y」)。
type Round struct {
	StartedAt int64 `json:"startedAt"`
	Done      int   `json:"done"`
	Total     int   `json:"total"`
}

// SwitchEnd 是一次切换的一端。
type SwitchEnd struct {
	LaneID *string `json:"laneId"` // 拒绝出站或不在计划里的是 null
	Ref    string  `json:"ref"`
}

// Switch 是最近一次主备切换。
type Switch struct {
	At     int64     `json:"at"`
	From   SwitchEnd `json:"from"`
	To     SwitchEnd `json:"to"`
	Reason string    `json:"reason"`
}

// Reorder 是「用户改了页签顺序、还没按新顺序重选完」的待办(前端原样显示)。
type Reorder struct {
	Since     int64  `json:"since"`
	Reason    string `json:"reason"` // priority-changed / order-unknown
	Evaluated bool   `json:"evaluated"`
}

// LaneRuntime 是一个页签的运行数据。
type LaneRuntime struct {
	Health     string // up / down / unknown
	FailStreak int
	UpSince    *int64
	KernelNow  *string // 多节点页签:内核子组此刻选中的节点
	Confirmed  *bool   // 多节点页签:那个节点这一轮是否通过
	Nodes      map[string]NodeResult
}

// GroupRuntime 是一个组的运行数据(只读快照)。
type GroupRuntime struct {
	ID             string
	Status         string // pending / ok / backup / failing / reject / unknown
	Paused         string
	LastError      string
	CurrentLaneID  *string
	CurrentSince   *int64
	KernelNow      *string
	LastSwitch     *Switch
	LastRoundAt    *int64
	NextRoundAt    *int64
	LaneOrder      []string
	Reorder        *Reorder
	InFlight       bool
	Round          *Round
	ManualRecheck  bool
	RecheckPending bool
	Lanes          map[string]LaneRuntime // 页签 id → 运行数据
}

// Options 是管理器的依赖和参数。
type Options struct {
	Kernel Kernel
	// Now 是时钟,空 = time.Now。
	Now func() time.Time
	// Concurrency 是同时进行的节点检测数的上限(所有组共用),0 = 4。
	Concurrency int
	// Store 是运行状态持久化(openbox/failover-state)。nil = 不落盘(单测 / 旧调用点)。
	Store StateStore
	// Logf 记运行日志(可空)。用于 [failover] 状态落盘、轮次作废、mihomo 持久化、断连重试等。
	Logf func(format string, args ...any)
	// IsMihomo 报告当前路由器内核是不是 mihomo;空 = 按非 mihomo 处理。
	IsMihomo func() bool
	// PersistMihomo 在 mihomo 内核下切到非内部前缀目标成功后调用,由主程序重排 mihomo.yaml
	// 对应 select 组并把选择合并进 selections 快照。失败只记日志,不回滚已成功的内核切换。
	PersistMihomo func(ctx context.Context, group, target string) error
	// PersistSelection 在非 mihomo 内核(或未注入 PersistMihomo)下切到非内部前缀目标成功后调用,
	// 由主程序把 [group]=target 写进 selections 快照;这样面板重启 / 重新部署后仍用切换后的页签。
	// 内部派生前缀(__fo: / __uf:)不写快照。失败只记日志。
	PersistSelection func(ctx context.Context, group, target string) error
	// CloseFailedConnections 在 mihomo 内核下切换成功后异步清理旧出站上的失败连接;
	// nil 或非 mihomo 时跳过。失败只记日志,不影响切换结果与下次调度。
	CloseFailedConnections func(ctx context.Context, req FailedConnectionsRequest) error
	// OnSwitched 在自动切换成功后调用(513):主程序用来失效旧延迟缓存、刷新探测。
	// tags 已展开为组 / 旧新目标与相关页签的有效节点 tag。
	OnSwitched func(ctx context.Context, tags []string)
}

type laneRT struct {
	health     string
	failStreak int
	upSince    time.Time
	kernelNow  string
	confirmed  *bool
	nodes      map[string]NodeResult
}

type groupRT struct {
	g         Group
	lanes     map[string]*laneRT
	nodes     map[string]NodeResult // 节点名 → 最近一次检测结果(所有页签共用)
	laneOrder []string
	reorder   *Reorder

	status          string
	paused          string
	lastError       string
	curLane         string // 当前页签 id;"" = 不是任何页签
	curKnown        bool   // 读到过内核当前选择
	curRef          string
	kernelNow       string
	curSince        time.Time
	lastSwitch      *Switch
	lastRoundAt     time.Time
	lastFullRoundAt time.Time
	nextAt          time.Time
	inFlight        bool
	round           *Round
	manualRecheckAt time.Time
	recheckPending  bool
	planFull        bool   // 这一轮是不是整组盘点(拒绝状态下两次盘点之间只测候选)
	rejectRef       string // 当前内核里兜底拒绝的真实出站名(由 plan 按父 selector 成员解析,如 mihomo 的 REJECT)
	primaryUpSince  time.Time
	seq             int // 每次作废进行中的一轮就加一
	cancel          context.CancelFunc
}

// Manager 是故障转移管理器。方法都可以并发调用。
type Manager struct {
	k   Kernel
	now func() time.Time
	lim *limiter

	// switchMu 串行化对内核选择 / 计划的修改(内核切换、SetPlan、Refresh、Recheck、
	// CancelForTags / RefreshForTags)。锁顺序固定为 switchMu -> mu。
	// 这样用户手动切换触发 CancelForTags 时,进行中的 Select + 读回一定先结束,用户 PUT 最后落地;
	// 旧轮次也绝不可能在计划已替换后再向内核发 Select。
	switchMu sync.Mutex

	mu            sync.Mutex
	order         []string
	groups        map[string]*groupRT
	wg            sync.WaitGroup
	saved         map[string]persistedGroup
	lastPersisted string

	store            StateStore
	logfFn           func(format string, args ...any)
	isMihomo         func() bool
	persistMihomo    func(ctx context.Context, group, target string) error
	persistSelection func(ctx context.Context, group, target string) error
	closeConns       func(ctx context.Context, req FailedConnectionsRequest) error
	onSwitched       func(ctx context.Context, tags []string)

	// testHookBeforeSwitch 仅供单测稳定复现「决策已算出、还没拿到 switchMu」的并发作废窗口。
	testHookBeforeSwitch func()

	// 探测吞吐采样(对应前端 OpenboxProbeStats 的 throughputPerSec / backlogMs):
	// 只统计真正测完的次数,按最近 probeWindow 内的完成数折算每秒;积压 = 此刻想测却排不上队的等待时长。
	probeMu       sync.Mutex
	probeDone     []time.Time
	probeBacklog  time.Duration
	probeBacklogA time.Time

	// 每秒要测几个(按各组间隔;管理器的真实需求)
	demandMu sync.Mutex
}

// probeWindow 是吞吐统计的滑动窗口(上游按最近 3 分钟的真实探测处理能力统计)。
const probeWindow = 3 * time.Minute

// NewManager 创建管理器(还没有计划,SetPlan 之后才有组)。
// 有 Store 时会先读 openbox/failover-state,SetPlan 时把上次的关联 / 页签顺序待办恢复进来。
func NewManager(o Options) *Manager {
	n := o.Concurrency
	if n <= 0 {
		n = defaultConcurrency
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	m := &Manager{
		k: o.Kernel, now: now, lim: newLimiter(n), groups: map[string]*groupRT{},
		store: o.Store, logfFn: o.Logf, isMihomo: o.IsMihomo,
		persistMihomo: o.PersistMihomo, persistSelection: o.PersistSelection,
		closeConns: o.CloseFailedConnections, onSwitched: o.OnSwitched,
		saved: map[string]persistedGroup{},
	}
	m.saved = m.loadPersistedState()
	return m
}

func (m *Manager) logf(format string, args ...any) {
	if m != nil && m.logfFn != nil {
		m.logfFn(format, args...)
	}
}

// isCurrent 报告某个 groupRT + seq 此刻还是不是管理器里的当前组(调用方持 m.mu)。
func (m *Manager) isCurrentLocked(gr *groupRT, seq int) bool {
	if gr == nil || gr.seq != seq {
		return false
	}
	return m.groups[gr.g.ID] == gr
}

// SetPlan 换上新的计划(部署成功后调用)。页签顺序没变的组保留运行数据;新增的、内容变了的组从头来过,
// 并按组的先后错开首轮;没有了的组连同进行中的一轮一起丢掉。
// 运行关联 / 页签顺序待办在 prev 不存在(面板重启)时从 openbox/failover-state 恢复。
func (m *Manager) SetPlan(p Plan) {
	now := m.now()
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.groups
	m.groups = map[string]*groupRT{}
	m.order = m.order[:0]
	i := 0
	for _, g := range p {
		prev := old[g.ID]
		delete(old, g.ID)
		if prev != nil {
			// 旧组对象上的 goroutine 即使还在跑,也不能再向内核发 Select 或写新计划的状态。
			prev.seq++
			if prev.cancel != nil {
				prev.cancel()
				prev.cancel = nil
			}
			prev.inFlight, prev.round = false, nil
		}
		var saved *persistedGroup
		if sg, ok := m.saved[g.ID]; ok {
			cp := sg
			saved = &cp
		}
		gr := m.newGroupRT(g, prev, saved, now)
		gr.nextAt = now.Add(time.Duration(i) * firstRoundStagger)
		i++
		m.groups[g.ID] = gr
		m.order = append(m.order, g.ID)
	}
	for _, gone := range old { // 没有了的组:作废进行中的一轮
		gone.seq++
		if gone.cancel != nil {
			gone.cancel()
			gone.cancel = nil
		}
		gone.inFlight, gone.round = false, nil
	}
	m.persistLocked()
}

func (m *Manager) newGroupRT(g Group, prev *groupRT, saved *persistedGroup, now time.Time) *groupRT {
	lanes := append([]Lane(nil), g.Lanes...)
	sort.SliceStable(lanes, func(i, j int) bool { return lanes[i].Index < lanes[j].Index })
	g.Lanes = lanes
	gr := &groupRT{g: g, lanes: map[string]*laneRT{}, nodes: map[string]NodeResult{}, status: "pending", nextAt: now, laneOrder: []string{}}
	for _, l := range g.Lanes {
		gr.lanes[l.ID] = &laneRT{health: "unknown", nodes: map[string]NodeResult{}}
		gr.laneOrder = append(gr.laneOrder, l.ID)
	}
	if prev == nil && saved == nil {
		return gr
	}
	laneIDs := map[string]bool{}
	for _, l := range g.Lanes {
		laneIDs[l.ID] = true
	}
	// 关联提示(对齐 462 initFailoverState):优先上一版状态里仍存在的页签,
	// 否则用落盘记录里的 laneId;健康没重新核过之前不据此宣布任何事。
	if prev != nil && prev.curLane != "" && laneIDs[prev.curLane] {
		gr.curLane = prev.curLane
	} else if saved != nil && saved.LaneID != nil && laneIDs[*saved.LaneID] {
		gr.curLane = *saved.LaneID
	}
	if prev != nil && !prev.curSince.IsZero() {
		gr.curSince = prev.curSince
	} else if saved != nil && saved.At != nil {
		gr.curSince = msToTime(saved.At)
	}
	if prev != nil && prev.lastSwitch != nil {
		ls := *prev.lastSwitch
		gr.lastSwitch = &ls
	} else if saved != nil && saved.LastSwitch != nil {
		ls := *saved.LastSwitch
		gr.lastSwitch = &ls
	}

	// 页签顺序(稳定 id 的先后)和上次已经应用的顺序比:变了就是用户改了主备优先级,
	// 记一条待办;上次没办完的待办带过来;老的落盘记录没有顺序信息时记一次「按当前顺序校正」。
	var prevOrder []string
	if prev != nil {
		prevOrder = append([]string{}, prev.laneOrder...)
	} else if saved != nil && saved.LaneOrder != nil {
		prevOrder = append([]string{}, saved.LaneOrder...)
	}
	var carried *Reorder
	if prev != nil && prev.reorder != nil {
		carried = prev.reorder
	} else if saved != nil && saved.Reorder != nil {
		carried = saved.Reorder
	}
	if carried != nil {
		r := *carried
		gr.reorder = &r
	}
	if prevOrder != nil && !sameOrder(prevOrder, gr.laneOrder) {
		gr.reorder = &Reorder{Since: now.UnixMilli(), Reason: "priority-changed"}
		m.logf("[failover] %s:页签顺序从 %s 改成 %s,下一轮按新顺序重选", g.Tag, strings.Join(prevOrder, "/"), strings.Join(gr.laneOrder, "/"))
	} else if prevOrder == nil && saved != nil && gr.reorder == nil {
		gr.reorder = &Reorder{Since: now.UnixMilli(), Reason: "order-unknown"}
	}
	return gr
}

func sameOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameGroup(a, b Group) bool {
	ab, _ := jsonKey(a)
	bb, _ := jsonKey(b)
	return ab == bb
}

// Refresh 让所有组马上重新检测一轮(进行中的一轮作废,首轮按顺序错开)。POST /failover/refresh 用。
func (m *Manager) Refresh() {
	now := m.now()
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := 0
	for _, id := range m.order {
		gr := m.groups[id]
		m.invalidate(gr)
		gr.nextAt = now.Add(time.Duration(i) * firstRoundStagger)
		i++
	}
}

// Recheck 把一个组的所有节点强制全测一遍(进行中的一轮作废)。组不存在返回 false。POST /failover/recheck 用。
func (m *Manager) Recheck(id string) bool {
	now := m.now()
	m.switchMu.Lock()
	defer m.switchMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	gr, ok := m.groups[id]
	if !ok {
		return false
	}
	m.invalidate(gr)
	gr.manualRecheckAt = now
	gr.nextAt = now
	return true
}

// invalidate 作废进行中的一轮(调用方持锁)。那一轮的 goroutine 结束时发现序号变了就什么也不改。
func (m *Manager) invalidate(gr *groupRT) {
	gr.seq++
	if gr.cancel != nil {
		gr.cancel()
		gr.cancel = nil
	}
	gr.inFlight = false
	gr.round = nil
}

// Wait 等所有已经开始的检测轮结束(测试和优雅退出用)。
func (m *Manager) Wait() { m.wg.Wait() }

// Probes 返回全局测速名额此刻在用几个、一共几个(所有组共用)。
func (m *Manager) Probes() (inUse, limit int) { return m.lim.counts() }

// Running 说明管理器后台循环是否在运行。511/462 的 status.running 为 !stopped,
// 与当前有没有故障转移组无关:没有组时管理循环仍然在跑。
func (m *Manager) Running() bool { return true }

// Step 看一遍所有组,到时间的、没在检测的就各开一个 goroutine 去检测一轮,然后立刻返回。后台循环每秒调一次。
func (m *Manager) Step(ctx context.Context) {
	now := m.now()
	type job struct {
		gr  *groupRT
		seq int
	}
	var jobs []job
	m.mu.Lock()
	for _, id := range m.order {
		gr := m.groups[id]
		if gr.inFlight {
			if gr.round != nil && now.Sub(time.UnixMilli(gr.round.StartedAt)) > roundWatchdog {
				m.invalidate(gr) // 卡住的一轮作废,10 秒后再来
				gr.nextAt = now.Add(skipRetry)
			}
			continue
		}
		if gr.nextAt.After(now) {
			continue
		}
		gr.inFlight = true
		gr.round = &Round{StartedAt: now.UnixMilli()}
		jobs = append(jobs, job{gr, gr.seq})
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.wg.Add(1)
		go func(j job) {
			defer m.wg.Done()
			m.runRound(ctx, j.gr, j.seq)
		}(j)
	}
}

// Snapshot 返回所有组此刻的运行数据(深拷贝)。
func (m *Manager) Snapshot() []GroupRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]GroupRuntime, 0, len(m.order))
	for _, id := range m.order {
		gr := m.groups[id]
		rt := GroupRuntime{
			ID: gr.g.ID, Status: gr.status, Paused: gr.paused, LastError: gr.lastError, InFlight: gr.inFlight,
			ManualRecheck: !gr.manualRecheckAt.IsZero(), RecheckPending: gr.recheckPending,
			LastRoundAt: ms(gr.lastRoundAt), NextRoundAt: ms(gr.nextAt), CurrentSince: ms(gr.curSince),
			LaneOrder: append([]string{}, gr.laneOrder...),
			Lanes:     map[string]LaneRuntime{},
		}
		if gr.curLane != "" {
			v := gr.curLane
			rt.CurrentLaneID = &v
		}
		if gr.curKnown {
			v := gr.curRef
			rt.KernelNow = &v
		}
		if gr.lastSwitch != nil {
			s := *gr.lastSwitch
			rt.LastSwitch = &s
		}
		if gr.reorder != nil {
			r := *gr.reorder
			rt.Reorder = &r
		}
		if gr.round != nil {
			r := *gr.round
			rt.Round = &r
		}
		for id, l := range gr.lanes {
			lr := LaneRuntime{Health: l.health, FailStreak: l.failStreak, UpSince: ms(l.upSince), Nodes: map[string]NodeResult{}}
			if l.kernelNow != "" {
				v := l.kernelNow
				lr.KernelNow = &v
			}
			if l.confirmed != nil {
				v := *l.confirmed
				lr.Confirmed = &v
			}
			for k, v := range l.nodes {
				lr.Nodes[k] = v
			}
			rt.Lanes[id] = lr
		}
		out = append(out, rt)
	}
	return out
}

func ms(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	v := t.UnixMilli()
	return &v
}

// ---- 一轮检测 ----

// probeItem 是这一轮要测的一个节点。
type probeItem struct {
	tag      string
	force    bool
	since    time.Time
	priority string
}

// roundPlan 是一轮的执行参数。
type roundPlan struct {
	url           string
	expected      string
	timeout       time.Duration
	interval      time.Duration
	recheck       bool
	manualRecheck bool
	manualAt      time.Time
	probes        []probeItem
}

func (m *Manager) runRound(parent context.Context, gr *groupRT, seq int) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	m.mu.Lock()
	if !m.isCurrentLocked(gr, seq) {
		m.mu.Unlock()
		return
	}
	gr.cancel = cancel
	g := gr.g
	interval := intervalOf(g.Settings)
	m.mu.Unlock()

	finish := func(apply func()) bool { // 持锁收尾;这一轮已经被作废 / 计划已替换就什么也不改
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.isCurrentLocked(gr, seq) {
			return false
		}
		if apply != nil {
			apply()
		}
		return true
	}

	proxies, err := m.k.Proxies(ctx)
	if err != nil {
		finish(func() {
			gr.paused = "kernel"
			gr.lastError = "读不到内核的当前状态(内核没在运行?): " + clip(err.Error())
			gr.endRound(m.now(), interval, "kernel", false)
		})
		return
	}
	if ctx.Err() != nil {
		finish(func() { gr.inFlight, gr.round = false, nil })
		return
	}

	startedAt := m.now()
	var plan roundPlan
	var skip string
	m.mu.Lock()
	if !m.isCurrentLocked(gr, seq) {
		m.mu.Unlock()
		return
	}
	plan, skip = gr.plan(proxies, startedAt)
	m.mu.Unlock()
	if skip != "" {
		finish(func() { gr.endRound(m.now(), interval, skip, false) })
		return
	}

	// 1. 测:这一轮的测速项一次全交给名额排队,拿到名额才发
	results := map[string]NodeResult{}
	if plan.url != "" && len(plan.probes) > 0 {
		finish(func() { gr.round.Total = len(plan.probes) })
		var mu sync.Mutex
		var wg sync.WaitGroup
		var done atomic.Int64
		for _, it := range plan.probes {
			wg.Add(1)
			go func(it probeItem) {
				defer wg.Done()
				r := m.probeNode(ctx, it, plan, func() {
					n := int(done.Add(1))
					finish(func() {
						if gr.round != nil {
							gr.round.Done = n
						}
					})
				})
				mu.Lock()
				results[it.tag] = r
				mu.Unlock()
			}(it)
		}
		wg.Wait()
	}
	if ctx.Err() != nil { // 被作废或整体退出:不用半截的结果
		finish(func() {
			if parent.Err() != nil {
				gr.inFlight, gr.round = false, nil
			}
		})
		return
	}

	// 2. 记结果(「重新检测」的全量强制测速这一轮做完了)
	ok := finish(func() {
		gr.lastError = ""
		gr.paused = ""
		for tag, r := range results {
			gr.recordNode(tag, r)
		}
		if plan.manualRecheck && gr.manualRecheckAt.Equal(plan.manualAt) {
			gr.manualRecheckAt = time.Time{}
		}
	})
	if !ok {
		return
	}

	// 3. 再确认内核还在,然后判页签健康(多节点页签要让内核按已有结果重选,再读回 now)
	proxies, err = m.k.Proxies(ctx)
	if err != nil {
		finish(func() {
			gr.paused = "kernel"
			gr.lastError = "读不到内核的当前状态(内核没在运行?): " + clip(err.Error())
			gr.endRound(m.now(), interval, "kernel", false)
		})
		return
	}
	if !finish(nil) || ctx.Err() != nil { // 这期间被作废 / 换计划了:不再向内核发任何动作
		finish(func() {
			if parent.Err() != nil {
				gr.inFlight, gr.round = false, nil
			}
		})
		return
	}
	assessed, parentNow := gr.assessLanes(ctx, m, proxies, plan, startedAt, true)
	if ctx.Err() != nil {
		finish(func() {
			if parent.Err() != nil {
				gr.inFlight, gr.round = false, nil
			}
		})
		return
	}

	// 4. 决策 → 切换(PUT 父组,再读回 now 确认)。
	// 进入切换前必须持有 switchMu,并在锁内重新确认这一轮仍属于当前计划 / 当前 seq:
	// 旧轮次即使已经算完决策,只要在这期间被 Refresh/Recheck/SetPlan/手动切换作废,就绝不再发 Select。
	var dec *decision
	var preDecide decideState
	at := m.now()
	ok = finish(func() {
		gr.applyAssess(assessed)
		gr.curKnown = true
		gr.curRef = parentNow
		preDecide = gr.snapshotDecideState()
		dec = gr.decide(parentNow, plan.recheck, at)
	})
	if !ok {
		return
	}
	// 513:决策要切到的目标页签最近一次通过结果超过 30 秒（或只有旧缓存结果）时，先强制现网复测
	// 目标页签会用到的节点，重新判定健康并再次决策，确认仍通过才真正切换；最多补测这一轮。
	if dec != nil && dec.toLane != "" && dec.toRef != "" && dec.toRef != parentNow && plan.url != "" {
		var forceItems []probeItem
		m.mu.Lock()
		if m.isCurrentLocked(gr, seq) {
			forceItems = gr.staleTargetProbes(dec.toLane, proxies, m.now())
		}
		m.mu.Unlock()
		if len(forceItems) > 0 {
			fresh := map[string]NodeResult{}
			var mu sync.Mutex
			var wg sync.WaitGroup
			for _, it := range forceItems {
				wg.Add(1)
				go func(it probeItem) {
					defer wg.Done()
					r := m.probeNode(ctx, it, plan, func() {})
					mu.Lock()
					fresh[it.tag] = r
					mu.Unlock()
				}(it)
			}
			wg.Wait()
			forcedPass := len(fresh) > 0
			for _, r := range fresh {
				if r.OK == nil || !*r.OK {
					forcedPass = false
					break
				}
			}
			if ctx.Err() != nil {
				finish(func() {
					if parent.Err() != nil {
						gr.inFlight, gr.round = false, nil
					}
				})
				return
			}
			if !finish(func() {
				for tag, r := range fresh {
					gr.recordNode(tag, r)
				}
			}) {
				return
			}
			proxies, err = m.k.Proxies(ctx)
			if err != nil {
				finish(func() {
					gr.paused = "kernel"
					gr.lastError = "读不到内核的当前状态(内核没在运行?): " + clip(err.Error())
					gr.endRound(m.now(), interval, "kernel", false)
				})
				return
			}
			if !finish(nil) || ctx.Err() != nil {
				finish(func() {
					if parent.Err() != nil {
						gr.inFlight, gr.round = false, nil
					}
				})
				return
			}
			// 强制复测通过时,只有目标本身是 urltest 页签才跳过重新评估里的 reselect；
			// 目标是 single/selector 时其它自动页签仍按上游行为重新评估并 reselect。
			allowReselect := true
			if forcedPass && dec != nil {
				for _, l := range g.Lanes {
					if l.ID == dec.toLane && l.Mode == "urltest" {
						allowReselect = false
						break
					}
				}
			}
			assessed, parentNow = gr.assessLanes(ctx, m, proxies, plan, startedAt, allowReselect)
			if ctx.Err() != nil {
				finish(func() {
					if parent.Err() != nil {
						gr.inFlight, gr.round = false, nil
					}
				})
				return
			}
			at = m.now()
			ok = finish(func() {
				gr.restoreDecideState(preDecide)
				gr.applyAssess(assessed)
				gr.curKnown = true
				gr.curRef = parentNow
				dec = gr.decide(parentNow, plan.recheck, at)
			})
			if !ok {
				return
			}
		}
	}
	var selErr error
	var switchedTo string
	if dec != nil && dec.toRef != "" && dec.toRef != parentNow {
		if hook := m.testHookBeforeSwitch; hook != nil {
			hook()
		}
		m.switchMu.Lock()
		m.mu.Lock()
		current := m.isCurrentLocked(gr, seq)
		m.mu.Unlock()
		if !current {
			m.switchMu.Unlock()
			return // 已被作废 / 换计划:旧轮次不得再碰内核
		}
		if ctx.Err() != nil {
			m.switchMu.Unlock()
			finish(func() {
				if parent.Err() != nil {
					gr.inFlight, gr.round = false, nil
				}
			})
			return
		}
		switchedTo, selErr = m.switchTo(ctx, g.Tag, dec.toRef)
		m.switchMu.Unlock()
	}
	applied := finish(func() {
		if dec != nil && selErr != nil {
			gr.lastError = "切换失败: " + clip(selErr.Error())
		}
		gr.finishRound(dec, parentNow, switchedTo, at, startedAt)
		gr.endRound(at, interval, "", true)
		m.persistLocked()
	})
	if !applied {
		return
	}
	if switchedTo != "" && dec != nil {
		if m.onSwitched != nil {
			m.onSwitched(ctx, m.ExpandTags([]string{g.Tag, parentNow, switchedTo}))
		}
		m.scheduleCloseFailedConnections(g, dec.reason, parentNow, switchedTo, plan, interval)
	}
}

// recordNode 记一个节点的检测结果。513 真机对照(526):较旧时间戳的结果不能覆盖已有的更新结果
// (内核 force=false 可能返回缓存里的旧测速时间，避免把刚强制复测过的新结果又冲掉)。
func (gr *groupRT) recordNode(tag string, r NodeResult) {
	if prev, ok := gr.nodes[tag]; ok && prev.At > r.At {
		return
	}
	gr.nodes[tag] = r
}

// probeNode 占一个检测名额测一个节点。名额按 priority 分三档排队(与内核那三档同一套说法)。
func (m *Manager) probeNode(ctx context.Context, it probeItem, plan roundPlan, progress func()) NodeResult {
	waitStart := m.now()
	if !m.lim.acquire(ctx, it.priority) {
		reason := "cancelled"
		return NodeResult{At: m.now().UnixMilli(), Reason: &reason}
	}
	m.recordBacklog(m.now().Sub(waitStart))
	defer m.lim.release(rankOf(it.priority))

	r := m.k.Delay(ctx, it.tag, DelayOptions{
		URL: plan.url, Timeout: plan.timeout, Force: it.force, Since: it.since,
		Interval: plan.interval, Priority: it.priority, Expected: plan.expected,
	})
	m.recordProbeDone()
	progress()
	return NodeResult{OK: r.OK, Delay: r.Delay, At: r.At, Reason: r.Reason, Kind: r.Kind, Error: r.Error}
}

// plan 算这一轮要测什么(持锁)。skip 非空表示这轮不动手(内核和映射对不上 / 父组不在)。
func (gr *groupRT) plan(proxies map[string]ProxyState, at time.Time) (roundPlan, string) {
	g := gr.g
	s := g.Settings
	parent, ok := proxies[g.Tag]
	if !ok || parent.All == nil || len(parent.All) == 0 {
		return roundPlan{}, "parent-missing"
	}
	inAll := func(ref string) bool {
		for _, t := range parent.All {
			if t == ref {
				return true
			}
		}
		return false
	}
	for _, l := range g.Lanes {
		switch l.Mode {
		case "empty":
			continue
		case "single":
			if l.Ref == nil || strings.TrimSpace(*l.Ref) == "" {
				return roundPlan{}, "kernel-mismatch"
			}
		case "selector", "urltest":
			if l.SubTag == nil || strings.TrimSpace(*l.SubTag) == "" {
				return roundPlan{}, "kernel-mismatch"
			}
		default:
			if laneTargetRef(l) == "" {
				return roundPlan{}, "kernel-mismatch"
			}
		}
		target := laneTargetRef(l)
		if target == "" || !inAll(target) {
			return roundPlan{}, "kernel-mismatch"
		}
		if _, ok := proxies[target]; !ok {
			return roundPlan{}, "kernel-mismatch"
		}
	}
	reject, ok := resolveRejectTag(g.RejectTag, parent, proxies)
	if !ok {
		return roundPlan{}, "kernel-mismatch"
	}
	gr.rejectRef = reject
	url := testURLOf(s.TestURL)
	interval := intervalOf(s)
	recheck := gr.recheckPending
	inReject := reject != "" && parent.Now == reject
	manualAt := gr.manualRecheckAt
	forced := map[string]bool{}
	if recheck {
		// 复查的是「内核此刻选中的那个页签」,不是上一轮记下的那个:用户可能刚在界面上把父组切走了
		if cur := gr.laneForNow(parent.Now); cur != nil {
			for _, t := range recheckTargets(*cur, parent.Now, proxies) {
				forced[t] = true
			}
		}
	}
	if inReject {
		for _, t := range rejectTargets(g.Lanes, proxies) {
			forced[t] = true
		}
	}
	candidatesOnly := inReject && manualAt.IsZero() && !gr.lastFullRoundAt.IsZero() && at.Sub(gr.lastFullRoundAt) < interval
	gr.planFull = !candidatesOnly
	// 526:整组盘点按间隔到期才真正发探测;refresh 等提前触发的决策轮沿用已有结果，
	// 只有手动重测或拒绝态候选轮才无条件探测。
	probeDue := !manualAt.IsZero() || recheck || gr.lastFullRoundAt.IsZero() || at.Sub(gr.lastFullRoundAt) >= interval
	tags := []string{}
	if candidatesOnly {
		for t := range forced {
			tags = append(tags, t)
		}
	} else if probeDue {
		seen := map[string]bool{}
		for _, l := range g.Lanes {
			for _, t := range l.Valid {
				if !seen[t] {
					seen[t] = true
					tags = append(tags, t)
				}
			}
		}
	}
	sort.Strings(tags)
	p := roundPlan{
		url: url, expected: s.ExpectedStatus, timeout: nodeTimeout(s.TimeoutMs),
		interval: interval, recheck: recheck, manualAt: manualAt,
		manualRecheck: !manualAt.IsZero(),
	}
	for _, t := range tags {
		// 优先级按上游 526 roundPlan:例行检测 background,强制复查 critical,「重新检测」force + interactive
		it := probeItem{tag: t, priority: "background"}
		if !manualAt.IsZero() && !forced[t] {
			it.force, it.since, it.priority = true, manualAt, "interactive"
			p.probes = append(p.probes, it)
			continue
		}
		it.force = forced[t]
		if it.force {
			if prev, ok := gr.nodes[t]; ok && prev.OK != nil && !*prev.OK && prev.At > 0 {
				it.since = time.UnixMilli(prev.At)
			} else {
				it.since = gr.lastRoundAt
			}
			it.priority = "critical" // 复查轮要保流量,排最前
		} else if recheck {
			it.priority = "critical" // 复查轮里别的节点真要测也排最前
		}
		p.probes = append(p.probes, it)
	}
	return p, ""
}

// recheckTargets 复查看哪几个节点:当前页签(手动选择的只看用户选中的那个节点)。
func recheckTargets(l Lane, parentNow string, proxies map[string]ProxyState) []string {
	target := laneTargetRef(l)
	if target == "" || l.Mode == "empty" || target != parentNow {
		return nil
	}
	if l.Mode == "selector" {
		if l.SubTag == nil {
			return nil
		}
		picked := laneNow(l, proxies)
		for _, v := range l.Valid {
			if v == picked {
				return []string{picked}
			}
		}
		return nil
	}
	if l.Mode == "urltest" {
		// 多节点页签里有节点通过就按通过集合复查;整组有效节点都排上(与 462 一致)
		return append([]string{}, l.Valid...)
	}
	return append([]string{}, l.Valid...)
}

// rejectTargets 已经在兜底拒绝上时每个页签强制测哪一个。
func rejectTargets(lanes []Lane, proxies map[string]ProxyState) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range lanes {
		if l.Mode == "empty" || len(l.Valid) == 0 {
			continue
		}
		pick := l.Valid[0]
		if l.SubTag != nil {
			now := laneNow(l, proxies)
			for _, v := range l.Valid {
				if v == now {
					pick = now
					break
				}
			}
		}
		if !seen[pick] {
			seen[pick] = true
			out = append(out, pick)
		}
	}
	return out
}

// laneAssess 是一个页签这一轮的判定结果。
type laneAssess struct {
	id        string
	health    string
	confirmed *bool
	kernelNow string
	nodes     map[string]NodeResult
}

// assessLanes 判每个页签这一轮的健康(不持锁:多节点页签要调内核重选)。
// applyAssess 把判定结果写进运行数据(持锁)。
func (gr *groupRT) applyAssess(list []laneAssess) {
	for _, a := range list {
		l := gr.lanes[a.id]
		if l == nil {
			continue
		}
		l.kernelNow, l.confirmed = a.kernelNow, a.confirmed
		l.health = a.health
		for k, v := range a.nodes {
			l.nodes[k] = v
		}
	}
}

type decision struct {
	toRef    string
	toLane   string // "" = 拒绝出站
	reason   string
	fromLane string
	fromRef  string
	reorder  bool
	recheck  bool
}

// decide 按这一轮的结果定要不要切(持锁)。返回 nil = 不切。
func (gr *groupRT) decide(parentNow string, recheckRound bool, at time.Time) *decision {
	g := gr.g
	cur := gr.laneForNow(parentNow)
	if cur != nil && cur.ID != gr.curLane {
		if gr.curSince.IsZero() {
			gr.curSince = at
		}
		gr.curLane = cur.ID
	}
	if cur == nil {
		gr.curLane = ""
	}
	// 连续通过 / 连续失败的计时
	for _, l := range g.Lanes {
		rt := gr.lanes[l.ID]
		if rt == nil {
			continue
		}
		if rt.health == "up" {
			if rt.upSince.IsZero() {
				rt.upSince = at
			}
		} else {
			rt.upSince = time.Time{}
		}
		if rt.health == "down" {
			rt.failStreak++
		} else if rt.health == "up" {
			rt.failStreak = 0
		}
	}
	if len(g.Lanes) > 0 {
		rt := gr.lanes[g.Lanes[0].ID]
		if rt != nil && rt.health == "up" {
			if gr.primaryUpSince.IsZero() {
				gr.primaryUpSince = at
			}
		} else {
			gr.primaryUpSince = time.Time{}
		}
	}

	hold := time.Duration(max(g.Settings.RecoveryHoldMs, 0)) * time.Millisecond
	firstUp := func(except string) *Lane {
		for i := range g.Lanes {
			l := g.Lanes[i]
			if l.ID != except && laneTargetRef(l) != "" && gr.healthOf(l.ID) == "up" {
				return &l
			}
		}
		return nil
	}
	anyUnknown := false
	for _, l := range g.Lanes {
		if gr.healthOf(l.ID) == "unknown" {
			anyUnknown = true
			break
		}
	}
	mk := func(to *Lane, reason string, reorder bool) *decision {
		d := &decision{reason: reason, fromLane: gr.curLane, fromRef: parentNow, reorder: reorder, recheck: recheckRound}
		if to == nil || laneTargetRef(*to) == "" {
			d.toRef = gr.rejectTarget()
		} else {
			d.toRef, d.toLane = laneTargetRef(*to), to.ID
		}
		return d
	}

	var target *Lane
	var toReject bool
	var reason string
	moved := false
	// 按新顺序重选的待办
	if cur != nil && gr.reorder != nil {
		var preferred *Lane
		for i := range g.Lanes {
			if laneTargetRef(g.Lanes[i]) != "" && gr.healthOf(g.Lanes[i].ID) == "up" {
				preferred = &g.Lanes[i]
				break
			}
		}
		if preferred != nil && !gr.unknownAbove(preferred) {
			switch {
			case preferred.ID == cur.ID:
				gr.settleIfDone()
			case !gr.reorder.Evaluated && gr.reorder.Reason == "priority-changed":
				target, reason, moved = preferred, "priority-changed", true
			case preferred.Index == 0:
				if !g.Settings.RestorePrimary {
					gr.settleReorder("目标是主用而「恢复后切回」关着")
				} else {
					gr.reorder.Evaluated = true
				}
			default:
				p := gr.lanes[preferred.ID]
				if !gr.reorder.Evaluated || (p != nil && !p.upSince.IsZero() && at.Sub(p.upSince) >= hold) {
					target, reason, moved = preferred, "priority-changed", true
				} else {
					gr.reorder.Evaluated = true
				}
			}
		}
	}
	if target != nil {
		// 按新顺序重选已经定了目标
	} else if cur != nil {
		if gr.healthOf(cur.ID) == "up" {
			if g.Settings.RestorePrimary && cur.Index != 0 && !gr.primaryUpSince.IsZero() && at.Sub(gr.primaryUpSince) >= hold {
				first := &g.Lanes[0]
				if gr.healthOf(first.ID) == "up" {
					target, reason = first, "restore-primary"
				}
			}
		} else if gr.healthOf(cur.ID) == "down" && recheckRound {
			// 复查仍不通:换页签
			if next := firstUp(cur.ID); next != nil {
				target, reason = next, "lane-failed"
			} else if !anyUnknown && gr.rejectTarget() != "" {
				toReject, reason = true, "all-failed"
			}
		}
	} else {
		if next := firstUp(""); next != nil {
			reason = "initial"
			if gr.isRejectRef(parentNow) {
				reason = "recovered"
			}
			target = next
		} else if !anyUnknown && gr.rejectTarget() != "" && parentNow != gr.rejectTarget() {
			toReject, reason = true, "all-failed"
		}
	}
	if target == nil && !toReject {
		return nil
	}
	if target != nil && laneTargetRef(*target) == parentNow {
		// 内核已经在这个页签上:不用切,只把关联挪过去
		if target.ID != gr.curLane {
			gr.curLane, gr.curSince = target.ID, at
			if moved && gr.reorder != nil {
				gr.reorder.Evaluated = true
			}
		}
		return nil
	}
	return mk(target, reason, moved)
}

// errSwitchVerify 是「PUT 之后读回的选择不是要切的那个」。
func errSwitchVerify(got string) error {
	if got == "" {
		got = "(空)"
	}
	return errors.New("切过去之后读回的是 " + got)
}

// rejectTarget 返回当前内核里兜底拒绝的真实出站名:plan 解析出的实际成员优先,否则回退计划里的值。
func (gr *groupRT) rejectTarget() string {
	if gr.rejectRef != "" {
		return gr.rejectRef
	}
	return gr.g.RejectTag
}

func (gr *groupRT) isRejectRef(ref string) bool {
	if ref == "" {
		return false
	}
	return ref == gr.g.RejectTag || (gr.rejectRef != "" && ref == gr.rejectRef)
}

func (gr *groupRT) healthOf(id string) string {
	if rt := gr.lanes[id]; rt != nil {
		return rt.health
	}
	return "unknown"
}

func (gr *groupRT) laneForNow(now string) *Lane {
	if now == "" || gr.isRejectRef(now) {
		return nil
	}
	if gr.curLane != "" {
		for i := range gr.g.Lanes {
			l := &gr.g.Lanes[i]
			if l.ID == gr.curLane && laneTargetRef(*l) == now {
				return l
			}
		}
	}
	for i := range gr.g.Lanes {
		l := &gr.g.Lanes[i]
		if laneTargetRef(*l) == now {
			return l
		}
	}
	return nil
}

func (gr *groupRT) unknownAbove(l *Lane) bool {
	for i := range gr.g.Lanes {
		x := &gr.g.Lanes[i]
		if x.Index < l.Index && gr.healthOf(x.ID) == "unknown" {
			return true
		}
	}
	return false
}

func (gr *groupRT) settleReorder(why string) {
	if gr.reorder == nil {
		return
	}
	gr.reorder = nil
}

// settleIfDone 当前页签就是新顺序里第一个通过的:落定(或记为已判断)。
func (gr *groupRT) settleIfDone() {
	if gr.reorder == nil || gr.curLane == "" {
		return
	}
	var cur, preferred *Lane
	for i := range gr.g.Lanes {
		l := &gr.g.Lanes[i]
		if l.ID == gr.curLane {
			cur = l
		}
		if preferred == nil && gr.healthOf(l.ID) == "up" {
			preferred = l
		}
	}
	if cur == nil || gr.healthOf(cur.ID) != "up" || preferred == nil || preferred.ID != cur.ID {
		return
	}
	if gr.unknownAbove(preferred) {
		return
	}
	nothingAbove := true
	for i := range gr.g.Lanes {
		l := &gr.g.Lanes[i]
		if l.Index < cur.Index && l.Mode != "empty" {
			nothingAbove = false
			break
		}
	}
	if nothingAbove || gr.reorder.Reason != "priority-changed" {
		gr.settleReorder("当前已是顺序里第一个通过的页签")
	} else {
		gr.reorder.Evaluated = true
	}
}

// finishRound 收尾(持锁):记切换、复查待办、状态。
func (gr *groupRT) finishRound(d *decision, parentNow, switchedTo string, at, startedAt time.Time) {
	g := gr.g
	if d != nil && switchedTo != "" {
		from := SwitchEnd{Ref: parentNow}
		if d.fromLane != "" {
			id := d.fromLane
			from.LaneID = &id
		}
		to := SwitchEnd{Ref: switchedTo}
		if d.toLane != "" {
			id := d.toLane
			to.LaneID = &id
		}
		gr.lastSwitch = &Switch{At: at.UnixMilli(), From: from, To: to, Reason: d.reason}
		gr.curLane, gr.curSince, gr.curKnown, gr.curRef = d.toLane, at, true, switchedTo
		gr.lastError = ""
		if d.reorder && gr.reorder != nil {
			gr.reorder.Evaluated = true
		}
	}
	var cur *Lane
	if gr.curLane != "" {
		for i := range g.Lanes {
			if g.Lanes[i].ID == gr.curLane {
				cur = &g.Lanes[i]
			}
		}
	}
	moved := switchedTo != ""
	// 当前页签不通(第一次)→ 10 秒后复查;复查仍不通就换页签
	gr.recheckPending = cur != nil && !moved && (gr.healthOf(cur.ID) == "down" || (d != nil && d.recheck && gr.healthOf(cur.ID) == "unknown"))
	gr.settleIfDone()
	kernelSel := parentNow
	if moved {
		kernelSel = switchedTo
	}
	gr.kernelNow = kernelSel
	switch {
	case gr.isRejectRef(kernelSel) || cur == nil:
		gr.status = "reject"
	case gr.healthOf(cur.ID) == "up" && cur.Index == 0:
		gr.status = "ok"
	case gr.healthOf(cur.ID) == "up":
		gr.status = "backup"
	case gr.healthOf(cur.ID) == "down":
		gr.status = "failing"
	default:
		gr.status = "unknown"
	}
	gr.lastRoundAt = startedAt
	if gr.planFull {
		gr.lastFullRoundAt = startedAt
	}
}

// endRound 记「这一轮结束了」并排下一轮(持锁)。没跑完的轮次(skip)不更新 lastRoundAt:
// 那一轮什么都没测出来,上游 finishRound 只在真跑完时记这个时刻。
func (gr *groupRT) endRound(now time.Time, interval time.Duration, skip string, kernelOK bool) {
	gr.inFlight, gr.round = false, nil
	if skip == "" {
		gr.lastRoundAt = now
	}
	if skip != "" {
		if skip == "kernel" {
			gr.paused = "kernel"
		} else {
			gr.paused = skip
		}
		gr.nextAt = now.Add(min(interval, skipRetry))
		return
	}
	gr.paused = ""
	gr.nextAt = now.Add(gr.nextDelay(interval))
}

// nextDelay 是下一轮隔多久(对齐上游 nextRoundDelay)。
func (gr *groupRT) nextDelay(interval time.Duration) time.Duration {
	if gr.recheckPending {
		// 526:复查轮固定 10 秒后再跑，不随更短的组间隔缩短(真机 5s 间隔实测 10s)。
		return recheckDelay
	}
	unconfirmed := false
	for _, l := range gr.lanes {
		if l.confirmed != nil && !*l.confirmed {
			unconfirmed = true
			break
		}
	}
	if unconfirmed {
		return min(skipRetry, interval)
	}
	if gr.status == "reject" {
		return min(rejectRetry, interval)
	}
	return interval
}

// ---- 探测名额 ----

// 测速的三档优先级,与上游 probe-limiter 的 RANK 一致:
//   - critical:复查轮 / 正在用的页签可能挂了,保流量,排最前;
//   - interactive:例行的故障转移检测、用户点出来的测速,有人在等;
//   - background:内核自己的定时测速,只能占一半名额(不能被饿死,也不能占满)。
const (
	rankCritical    = 0
	rankInteractive = 1
	rankBackground  = 2
)

// rankOf 把 priority 字符串折成档位;不认得的按 interactive(和上游 rankOf 一样)。
func rankOf(priority string) int {
	switch priority {
	case "critical":
		return rankCritical
	case "background":
		return rankBackground
	}
	return rankInteractive
}

// limiter 是面板全局的探测名额(和内核那 4 个一样多)。三档排队,空出来的名额先给 critical;
// interactive 与 background 都在等、background 一个都没在跑时先给它一个;background 最多占一半。
type limiter struct {
	mu      sync.Mutex
	limit   int
	inUse   int
	bgInUse int
	running [3]int // 各档在跑几个
	queues  [3][]chan struct{}
}

func newLimiter(limit int) *limiter { return &limiter{limit: limit} }

// bgMax 是 background 同时能占几个名额(上游 Math.max(1, Math.floor(slots / 2)))。
func (l *limiter) bgMax() int { return max(1, l.limit/2) }

func (l *limiter) canStart(rank int) bool {
	if l.inUse >= l.limit {
		return false
	}
	return rank != rankBackground || l.bgInUse < l.bgMax()
}

// waitingAhead 说同档或更急的档是否已经有人在排队。
func (l *limiter) waitingAhead(rank int) bool {
	for r := 0; r <= rank; r++ {
		if len(l.queues[r]) > 0 {
			return true
		}
	}
	return false
}

// begin 占一个名额(调用方持锁)。
func (l *limiter) begin(rank int) {
	l.inUse++
	l.running[rank]++
	if rank == rankBackground {
		l.bgInUse++
	}
}

func (l *limiter) counts() (inUse, limit int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.inUse, l.limit
}

// stats 返回 interactive / background 两档此刻在测的节点数(前端 OpenboxProbeStats 用)。
func (l *limiter) stats() (interactive, background int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running[rankInteractive] + l.running[rankCritical], l.running[rankBackground]
}

func (l *limiter) acquire(ctx context.Context, priority string) bool {
	rank := rankOf(priority)
	l.mu.Lock()
	if !l.waitingAhead(rank) && l.canStart(rank) {
		l.begin(rank)
		l.mu.Unlock()
		return true
	}
	ch := make(chan struct{})
	l.queues[rank] = append(l.queues[rank], ch)
	l.mu.Unlock()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		l.mu.Lock()
		if l.removeQueued(rank, ch) {
			l.mu.Unlock()
			return false
		}
		l.mu.Unlock()
		<-ch // 已经派到名额了:让出去
		l.release(rank)
		return false
	}
}

func (l *limiter) removeQueued(rank int, ch chan struct{}) bool {
	q := l.queues[rank]
	for i, c := range q {
		if c == ch {
			l.queues[rank] = append(q[:i], q[i+1:]...)
			return true
		}
	}
	return false
}

// dispatch 把空出来的名额按档派出去:critical 先;background 一个都没在跑时先给它一个;
// 再 interactive;最后才轮到 background 的其余(受 bgMax 限制)。
func (l *limiter) dispatch() {
	for l.inUse < l.limit {
		var ch chan struct{}
		var rank int
		switch {
		case len(l.queues[rankCritical]) > 0:
			rank = rankCritical
		case len(l.queues[rankBackground]) > 0 && l.bgInUse == 0:
			rank = rankBackground
		case len(l.queues[rankInteractive]) > 0:
			rank = rankInteractive
		case len(l.queues[rankBackground]) > 0 && l.bgInUse < l.bgMax():
			rank = rankBackground
		default:
			return
		}
		ch = l.queues[rank][0]
		l.queues[rank] = l.queues[rank][1:]
		l.begin(rank)
		close(ch)
	}
}

func (l *limiter) release(rank int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inUse--
	l.running[rank]--
	if rank == rankBackground {
		l.bgInUse--
	}
	l.dispatch()
}

// ---- 采样 / 工具 ----

// recordProbeDone 记一次探测完成(带时间戳,自动裁掉窗口外的旧样本)。
func (m *Manager) recordProbeDone() {
	t := m.now()
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	m.probeDone = append(m.probeDone, t)
	cut := t.Add(-probeWindow)
	i := 0
	for i < len(m.probeDone) && !m.probeDone[i].After(cut) {
		i++
	}
	if i > 0 {
		m.probeDone = append([]time.Time{}, m.probeDone[i:]...)
	}
}

// recordBacklog 记一次「想测但排不上队」的等待时长。
func (m *Manager) recordBacklog(d time.Duration) {
	if d <= 0 {
		return
	}
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	now := m.now()
	if now.Sub(m.probeBacklogA) > time.Minute || d > m.probeBacklog {
		m.probeBacklog, m.probeBacklogA = d, now
	}
}

// ProbeThroughput 是最近 probeWindow 内每秒真正测完几个节点;样本不足返回 nil。
func (m *Manager) ProbeThroughput() *float64 {
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	if len(m.probeDone) < 2 {
		return nil
	}
	span := m.probeDone[len(m.probeDone)-1].Sub(m.probeDone[0]).Seconds()
	if span <= 0 {
		return nil
	}
	v := float64(len(m.probeDone)-1) / span
	return &v
}

// ProbeBacklog 是此刻探测排队积压(毫秒);没有积压或样本太旧返回 0。
// 511 的 probes.backlogMs 始终为数字(空闲时为 0),不是 null。
func (m *Manager) ProbeBacklog() *float64 {
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	if m.probeBacklog <= 0 || m.now().Sub(m.probeBacklogA) > time.Minute {
		v := 0.0
		return &v
	}
	v := float64(m.probeBacklog / time.Millisecond)
	return &v
}

// ProbeStats 对应前端 OpenboxProbeStats.interactive / background。
func (m *Manager) ProbeStats() (interactive, background int) { return m.lim.stats() }

// ProbeLanes 给出临界档与三档合计的在测数。
func (m *Manager) ProbeLanes() (critical, running int) {
	m.lim.mu.Lock()
	defer m.lim.mu.Unlock()
	return m.lim.running[rankCritical], m.lim.running[0] + m.lim.running[1] + m.lim.running[2]
}

// DemandPerSec 是按各组间隔每秒要测几个(上限:每个页签的有效节点都测)。
func (m *Manager) DemandPerSec() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total float64
	for _, id := range m.order {
		gr := m.groups[id]
		nodes := 0
		for _, l := range gr.g.Lanes {
			nodes += len(l.Valid)
		}
		total += float64(nodes) / intervalOf(gr.g.Settings).Seconds()
	}
	return total
}

// testURLOf 是这一轮用的测速地址:只去掉首尾空白,协议原样保留(随包内核认 http)。
// 没设地址就是空:这一轮一个节点都不测、页签全算未知、也不切换(上游 kernelTestUrl 只 trim,不拿默认地址兜底)。
func testURLOf(u string) string {
	return strings.TrimSpace(u)
}

func intervalOf(s Settings) time.Duration {
	v := int64(s.IntervalMs)
	if v <= 0 {
		v = defaultIntervalMs
	}
	return time.Duration(max(v, minIntervalMs)) * time.Millisecond
}

func nodeTimeout(msv int64) time.Duration {
	if msv <= 0 {
		msv = defaultTimeoutMs
	}
	return time.Duration(msv) * time.Millisecond
}

func clip(s string) string {
	r := []rune(s)
	if len(r) > maxErrLen {
		return string(r[:maxErrLen]) + "…"
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

func min(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func max[T int | int64 | float64](a, b T) T {
	if a > b {
		return a
	}
	return b
}

// 管理器提供探测吞吐 / 积压采样(可选能力)。
var _ ProbeSampler = (*Manager)(nil)
