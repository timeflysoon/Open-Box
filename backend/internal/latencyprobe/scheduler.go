// Package latencyprobe 实现面板服务端的后台自动组延迟探测调度与共享探测协调器。
//
// 对齐上游 v0.1.462/511:
//   - 自动 urltest / url-test 组按组 interval 定时探测成员，避免 sing-box 懒惰 URLTest 组闲置时不测；
//   - 同一「节点 + 测速地址 + 可接受状态码」在所有自动组（以及故障转移）间共享最近结果与最短 interval；
//   - 后台探测优先级 priority=background，结果进入延迟历史并联动节点质量。
//
// 状态接口 failover/status.probes 的 demandPerSec / throughputPerSec / backlogMs 直接读这里的协调器。
package latencyprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

const (
	defaultTick      = 30 * time.Second
	defaultInterval  = 300 * time.Second
	defaultTimeout   = 5 * time.Second
	probeWindow      = 3 * time.Minute
	defaultGroupWait = time.Second
)

// Outcome 是一次节点探测的结果。
type Outcome struct {
	OK      bool
	Unknown bool
	Delay   int
	At      time.Time
	Reason  string
}

// ProbeRequest 是一次后台探测请求。
type ProbeRequest struct {
	Member   string
	URL      string
	Expected string
	Interval time.Duration
}

// Group 是一个需要定时探测的自动组。
type Group struct {
	Tag      string
	URL      string
	Expected string
	Interval time.Duration
	Members  []string
}

// History 是延迟历史服务的最小接口（*latencyhistory.Service 满足）。
type History interface {
	Sync(context.Context) (latencyhistory.History, error)
	Add(context.Context, []latencyhistory.Input) (latencyhistory.History, error)
}

// Options 是调度器依赖。
type Options struct {
	// ConfigFile 返回当前内核已部署配置文件（sing-box config.json / mihomo.yaml）。
	ConfigFile func() string
	// Kernel 返回当前内核名（mihomo / sing-box）。
	Kernel  func() (string, error)
	Proxies func(context.Context) ([]singbox.KernelProxy, error)
	History History
	Probe   func(context.Context, ProbeRequest) (Outcome, error)
	Now     func() time.Time
	Tick    time.Duration
	Timeout func() time.Duration
	Log     func(string)
}

// Scheduler 是后台延迟探测调度器，同时暴露 failover/status 需要的探测统计。
type Scheduler struct {
	opts Options

	mu            sync.Mutex
	registrations map[string]map[string]time.Duration // key -> owner -> interval
	latest        map[string]Outcome                  // key -> 最近一次有效结果
	lastTested    map[string]time.Time                // "group\0member" -> 上次发起时刻
	tagEpoch      map[string]uint64                   // tag/member -> 缓存失效代数(旧代探测结果丢弃)
	done          []time.Time                         // 最近 3 分钟完成的探测时刻
	active        int
	busy          bool
}

// New 创建调度器。
func New(o Options) *Scheduler {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = defaultTick
	}
	if o.Timeout == nil {
		o.Timeout = func() time.Duration { return defaultTimeout }
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	return &Scheduler{
		opts:          o,
		registrations: map[string]map[string]time.Duration{},
		latest:        map[string]Outcome{},
		lastTested:    map[string]time.Time{},
		tagEpoch:      map[string]uint64{},
	}
}

// Run 启动后台循环，直到 ctx 结束。启动时立即跑一轮以注册自动组并计算 demand。
func (s *Scheduler) Run(ctx context.Context) {
	tick := func() {
		start := time.Now()
		s.Tick(ctx)
		taskmetrics.Observe("scheduler.tick", time.Since(start), nil)
	}
	tick()
	t := time.NewTicker(s.opts.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}

// Tick 检查一次所有自动组，探测到期的成员。上一轮未结束时跳过。
func (s *Scheduler) Tick(ctx context.Context) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return
	}
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()

	groups, err := s.readGroups()
	if err != nil {
		return
	}
	proxies, err := s.opts.Proxies(ctx)
	if err != nil {
		return
	}
	s.register(groups)

	kernelLatest := map[string]time.Time{}
	for _, p := range proxies {
		var newest time.Time
		for _, h := range p.History {
			if t, err := time.Parse(time.RFC3339Nano, h.Time); err == nil && t.After(newest) {
				newest = t
			}
		}
		if !newest.IsZero() {
			kernelLatest[p.Name] = newest
		}
	}

	type unit struct {
		member   string
		url      string
		expected string
		interval time.Duration
		groups   []string
	}
	now := s.opts.Now()
	units := map[string]*unit{}

	s.mu.Lock()
	for _, g := range groups {
		if strings.TrimSpace(g.URL) == "" || len(g.Members) == 0 {
			continue
		}
		interval := g.Interval
		if interval <= 0 {
			interval = defaultInterval
		}
		for _, member := range g.Members {
			key := coordKey(member, g.URL, g.Expected)
			own := s.lastTested[g.Tag+"\x00"+member]
			observed := kernelLatest[member]
			if shared, ok := s.latest[key]; ok && shared.At.After(observed) {
				observed = shared.At
			}
			since := own
			if since.IsZero() {
				since = observed
			}
			if !since.IsZero() && now.Sub(since) < interval {
				continue
			}
			if shared, ok := s.latest[key]; ok && !shared.At.IsZero() {
				age := now.Sub(shared.At)
				if age >= 0 && age < s.intervalForLocked(key, interval) {
					continue
				}
			}
			uk := member + "\x00" + keyURL(g.URL, g.Expected)
			u := units[uk]
			if u == nil {
				u = &unit{member: member, url: g.URL, expected: g.Expected, interval: interval}
				units[uk] = u
			}
			if interval < u.interval {
				u.interval = interval
			}
			u.groups = append(u.groups, g.Tag)
		}
	}
	s.mu.Unlock()

	if len(units) == 0 {
		return
	}

	unitList := make([]*unit, 0, len(units))
	for _, u := range units {
		unitList = append(unitList, u)
	}
	sort.Slice(unitList, func(i, j int) bool { return unitList[i].member < unitList[j].member })

	results := make([]latencyhistory.Input, 0)
	var resMu sync.Mutex
	var wg sync.WaitGroup
	for _, u := range unitList {
		wg.Add(1)
		go func(u *unit) {
			defer wg.Done()
			s.mu.Lock()
			s.active++
			epoch := s.tagEpoch[u.member]
			s.mu.Unlock()
			pctx := ctx
			cancel := func() {}
			if ctx != nil {
				cctx, c := context.WithTimeout(ctx, s.opts.Timeout()+2*time.Minute+time.Second)
				pctx, cancel = cctx, c
			}
			out, err := s.opts.Probe(pctx, ProbeRequest{Member: u.member, URL: u.url, Expected: u.expected, Interval: u.interval})
			cancel()
			s.mu.Lock()
			s.active--
			s.done = append(s.done, s.opts.Now())
			cut := s.opts.Now().Add(-probeWindow)
			trim := 0
			for trim < len(s.done) && !s.done[trim].After(cut) {
				trim++
			}
			if trim > 0 {
				s.done = append([]time.Time{}, s.done[trim:]...)
			}
			// 513:探测期间标签被失效过(epoch 变了)，这一代结果属于切换前，丢弃不写缓存/历史。
			if s.tagEpoch[u.member] == epoch {
				if err == nil && !out.Unknown {
					if out.At.IsZero() {
						out.At = s.opts.Now()
					}
					if out.OK && out.Delay <= 0 {
						out.OK = false
						out.Delay = 0
					}
					key := coordKey(u.member, u.url, u.expected)
					if old, ok := s.latest[key]; !ok || !out.At.Before(old.At) {
						s.latest[key] = out
					}
					in := latencyhistory.Input{Name: u.member, Time: out.At.UTC().Format(time.RFC3339Nano), URL: u.url, Expected: u.expected}
					if out.OK {
						in.Delay = out.Delay
					} else {
						in.Reason = storedReason(out.Reason)
					}
					resMu.Lock()
					results = append(results, in)
					resMu.Unlock()
				}
				for _, tag := range u.groups {
					s.lastTested[tag+"\x00"+u.member] = now
				}
			}
			s.mu.Unlock()
			if err != nil {
				s.opts.Log(fmt.Sprintf("[latency] 定时测速 %s 没等到结果: %v", u.member, err))
			}
		}(u)
	}
	wg.Wait()

	// 511:自动组的样本也记进延迟历史,带当时选中的节点和该组的 url/expected。
	resByUnit := make(map[string]latencyhistory.Input, len(results))
	for _, in := range results {
		resByUnit[coordKey(in.Name, in.URL, in.Expected)] = in
	}
	if len(groups) > 0 && len(resByUnit) > 0 {
		// 复用本轮开头读到的 /proxies 快照(探测不会改选择),不再为补组样本多问一次内核。
		nowByName := map[string]string{}
		proxyByName := map[string]singbox.KernelProxy{}
		for _, p := range proxies {
			nowByName[p.Name] = p.Now
			proxyByName[p.Name] = p
		}
		for _, g := range groups {
			if strings.TrimSpace(g.URL) == "" || len(g.Members) == 0 {
				continue
			}
			// 内核自己已有该组历史时,后面的 Sync 会带着 url/expected 记一笔,不在这里重复记。
			if gp, ok := proxyByName[g.Tag]; ok && len(gp.History) > 0 {
				continue
			}
			selected := nowByName[g.Tag]
			if selected == "" {
				continue
			}
			key := coordKey(selected, g.URL, g.Expected)
			in, ok := resByUnit[key]
			if !ok {
				s.mu.Lock()
				out, has := s.latest[key]
				s.mu.Unlock()
				if has && !out.At.IsZero() {
					in = latencyhistory.Input{Name: selected, Time: out.At.UTC().Format(time.RFC3339Nano), URL: g.URL, Expected: g.Expected}
					if out.OK {
						in.Delay = out.Delay
					} else {
						in.Reason = storedReason(out.Reason)
					}
				} else if p, hasP := proxyByName[selected]; hasP && len(p.History) > 0 {
					last := p.History[len(p.History)-1]
					in = latencyhistory.Input{Name: selected, Time: last.Time, Delay: last.Delay, URL: g.URL, Expected: g.Expected}
					if last.Delay <= 0 {
						in.Reason = "timeout"
					}
				} else {
					continue
				}
			}
			in.Name = g.Tag
			in.Node = selected
			in.URL = g.URL
			in.Expected = g.Expected
			results = append(results, in)
		}
	}

	if s.opts.History != nil {
		// 本轮开头已经读过内核 /proxies;直接把这份快照交给延迟历史,不再重复请求一次内核。
		if ph, ok := s.opts.History.(interface {
			SyncWithProxies(context.Context, []singbox.KernelProxy) (latencyhistory.History, error)
		}); ok {
			_, _ = ph.SyncWithProxies(ctx, proxies)
		} else {
			_, _ = s.opts.History.Sync(ctx)
		}
		if len(results) > 0 {
			_, _ = s.opts.History.Add(ctx, results)
		}
	}
}

// Observe 把一次外部探测结果并入协调器（测试 / 未来与其他调度共享时用）。
func (s *Scheduler) Observe(member, rawURL, expected string, out Outcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if out.At.IsZero() {
		out.At = s.opts.Now()
	}
	key := coordKey(member, rawURL, expected)
	if old, ok := s.latest[key]; !ok || !out.At.Before(old.At) {
		s.latest[key] = out
	}
}

// InvalidateTags 在故障转移切换 / 手动切换后失效相关 tag 的共享延迟缓存(513):
// 清掉这些节点(或命中组内成员)的共享结果缓存并推进代数，让切换前还在途的旧探测结果不能写回；
// 不重置调度器自己的 lastTested(上游 526 实测:切换后不会因此提前下一轮定时探测)。
func (s *Scheduler) InvalidateTags(tags []string) {
	if len(tags) == 0 {
		return
	}
	want := map[string]bool{}
	for _, raw := range tags {
		if t := strings.TrimSpace(raw); t != "" {
			want[t] = true
		}
	}
	if len(want) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tagEpoch == nil {
		s.tagEpoch = map[string]uint64{}
	}
	members := map[string]bool{}
	for t := range want {
		members[t] = true
	}
	// 组 tag 命中时，组内所有成员一起失效。
	for key, owners := range s.registrations {
		member, _, _ := strings.Cut(key, "\x00")
		for owner := range owners {
			if strings.HasPrefix(owner, "urltest:") && want[strings.TrimPrefix(owner, "urltest:")] {
				members[member] = true
			}
		}
	}
	for m := range members {
		s.tagEpoch[m]++
	}
	for key := range s.latest {
		member, _, _ := strings.Cut(key, "\x00")
		if members[member] {
			delete(s.latest, key)
		}
	}
}

func (s *Scheduler) register(groups []Group) {
	s.mu.Lock()
	defer s.mu.Unlock()
	regs := map[string]map[string]time.Duration{}
	for _, g := range groups {
		if strings.TrimSpace(g.URL) == "" || len(g.Members) == 0 {
			continue
		}
		owner := "urltest:" + g.Tag
		interval := g.Interval
		if interval <= 0 {
			interval = defaultInterval
		}
		for _, m := range g.Members {
			key := coordKey(m, g.URL, g.Expected)
			byOwner := regs[key]
			if byOwner == nil {
				byOwner = map[string]time.Duration{}
				regs[key] = byOwner
			}
			byOwner[owner] = interval
		}
	}
	s.registrations = regs
}

func (s *Scheduler) intervalForLocked(key string, fallback time.Duration) time.Duration {
	min := fallback
	if min <= 0 {
		min = defaultInterval
	}
	for _, interval := range s.registrations[key] {
		if interval > 0 && interval < min {
			min = interval
		}
	}
	return min
}

// DemandPerSec 是每个「节点 + 地址 + 可接受状态码」按其最短 interval 算出的每秒需求，保留两位小数。
func (s *Scheduler) DemandPerSec() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0.0
	for key := range s.registrations {
		interval := s.intervalForLocked(key, 0)
		if interval > 0 {
			total += 1 / interval.Seconds()
		}
	}
	return math.Round(total*100) / 100
}

// ProbeThroughput 是最近 3 分钟真实完成的探测吞吐（每秒），样本不足返回 nil。
func (s *Scheduler) ProbeThroughput() *float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.Now()
	cut := now.Add(-probeWindow)
	i := 0
	for i < len(s.done) && !s.done[i].After(cut) {
		i++
	}
	if i > 0 {
		s.done = append([]time.Time{}, s.done[i:]...)
	}
	if len(s.done) < 2 {
		return nil
	}
	span := s.done[len(s.done)-1].Sub(s.done[0]).Seconds()
	if span <= 0 {
		return nil
	}
	v := math.Round(float64(len(s.done)-1)/span*100) / 100
	return &v
}

// ProbeBacklog 是此刻排队积压（毫秒）。调度器向内核排队由内核 pacer 记录，后端无排队样本时按 511 返回 0。
func (s *Scheduler) ProbeBacklog() *float64 {
	v := 0.0
	return &v
}

// ProbeStats 对应 failover/status.probes 的 interactive / background。
func (s *Scheduler) ProbeStats() (interactive, background int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return 0, s.active
}

// ProbeLanes 对应 failover/status.probes 的 critical / running。
func (s *Scheduler) ProbeLanes() (critical, running int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return 0, s.active
}

func (s *Scheduler) readGroups() ([]Group, error) {
	if s.opts.ConfigFile == nil {
		return nil, errors.New("没有配置路径")
	}
	kernel := "sing-box"
	if s.opts.Kernel != nil {
		if k, err := s.opts.Kernel(); err == nil && k != "" {
			kernel = k
		}
	}
	return ReadGroups(s.opts.ConfigFile(), kernel)
}

// ReadGroups 读当前内核配置里的自动测速组(供延迟历史给组样本补 url/expected)。
func ReadGroups(configFile, kernel string) ([]Group, error) {
	raw, err := os.ReadFile(configFile)
	if err != nil {
		return nil, err
	}
	if kernel == "mihomo" {
		cfg, err := mihomo.ParseYAML(raw)
		if err != nil {
			return nil, err
		}
		return parseMihomoGroups(cfg), nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return parseSingBoxGroups(cfg), nil
}

// storedReason 只保存上游认识的失败原因(与 462 REASONS 和 511 存储口径一致)。
// 内核返回的是整句英文错误,按关键字归到上游的短原因(例如 dns resolve failed → dns)。
func storedReason(reason string) string {
	s := strings.ToLower(strings.TrimSpace(reason))
	switch s {
	case "timeout", "closed", "refused", "dns", "tls", "unreachable", "invalid", "not-found", "unstable", "error":
		return s
	}
	switch {
	case strings.Contains(s, "dns"), strings.Contains(s, "resolve"), strings.Contains(s, "couldn't find ip"):
		return "dns"
	case strings.Contains(s, "timeout"), strings.Contains(s, "timed out"), strings.Contains(s, "deadline exceeded"):
		return "timeout"
	case strings.Contains(s, "refused"):
		return "refused"
	case strings.Contains(s, "closed"), strings.Contains(s, "eof"):
		return "closed"
	case strings.Contains(s, "tls"), strings.Contains(s, "certificate"), strings.Contains(s, "x509"):
		return "tls"
	case strings.Contains(s, "unreachable"), strings.Contains(s, "no route"):
		return "unreachable"
	case strings.Contains(s, "not found"), strings.Contains(s, "not-found"):
		return "not-found"
	case strings.Contains(s, "invalid"):
		return "invalid"
	case strings.Contains(s, "unstable"):
		return "unstable"
	}
	return "error"
}

func parseSingBoxGroups(cfg map[string]any) []Group {
	children := map[string][]string{}
	var rawGroups []Group
	list, _ := cfg["outbounds"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		typ, _ := m["type"].(string)
		tag, _ := m["tag"].(string)
		if tag == "" {
			continue
		}
		members := strList(m["outbounds"])
		if len(members) > 0 || isGroupType(typ) {
			children[tag] = members
		}
		if typ == "urltest" && !isInternalTag(tag) {
			u, _ := m["url"].(string)
			expected, _ := m["expected_status"].(string)
			rawGroups = append(rawGroups, Group{
				Tag: tag, URL: strings.TrimSpace(u), Expected: strings.TrimSpace(expected),
				Interval: parseInterval(m["interval"]), Members: members,
			})
		}
	}
	return expandGroups(rawGroups, children)
}

func parseMihomoGroups(cfg map[string]any) []Group {
	children := map[string][]string{}
	var rawGroups []Group
	list, _ := cfg["proxy-groups"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		typ, _ := m["type"].(string)
		name, _ := m["name"].(string)
		if name == "" {
			continue
		}
		members := strList(m["proxies"])
		if len(members) > 0 || isGroupType(typ) {
			children[name] = members
		}
		if (typ == "url-test" || typ == "urltest") && !isInternalTag(name) {
			u, _ := m["url"].(string)
			expected := strFirst(m, "expected-status", "expected_status")
			rawGroups = append(rawGroups, Group{
				Tag: name, URL: strings.TrimSpace(u), Expected: strings.TrimSpace(expected),
				Interval: parseInterval(m["interval"]), Members: members,
			})
		}
	}
	return expandGroups(rawGroups, children)
}

func expandGroups(in []Group, children map[string][]string) []Group {
	out := make([]Group, 0, len(in))
	for _, g := range in {
		seen := map[string]bool{}
		var leaves []string
		var walk func(string)
		walk = func(name string) {
			if name == "" || seen[name] {
				return
			}
			seen[name] = true
			if list, ok := children[name]; ok {
				for _, child := range list {
					walk(child)
				}
				return
			}
			leaves = append(leaves, name)
		}
		for _, m := range g.Members {
			walk(m)
		}
		g.Members = leaves
		out = append(out, g)
	}
	return out
}

func isGroupType(typ string) bool {
	switch typ {
	case "selector", "urltest", "url-test", "select", "fallback", "loadbalance", "load-balance":
		return true
	}
	return false
}

func isInternalTag(tag string) bool {
	return strings.HasPrefix(tag, "__fo:")
}

func coordKey(member, rawURL, expected string) string {
	return member + "\x00" + rawURL + "\x00" + expected
}

func keyURL(rawURL, expected string) string {
	return rawURL + "\x00" + expected
}

func strList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, s := range x {
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func strFirst(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func parseInterval(v any) time.Duration {
	switch x := v.(type) {
	case float64:
		if x > 0 {
			return time.Duration(x * float64(time.Second))
		}
	case int:
		if x > 0 {
			return time.Duration(x) * time.Second
		}
	case int64:
		if x > 0 {
			return time.Duration(x) * time.Second
		}
	case string:
		if d := parseDurationString(x); d > 0 {
			return d
		}
	}
	return defaultInterval
}

func parseDurationString(s string) time.Duration {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.ParseFloat(strings.TrimSuffix(s, "d"), 64); err == nil && n > 0 {
			return time.Duration(n * float64(24*time.Hour))
		}
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil && n > 0 {
		return time.Duration(n * float64(time.Second))
	}
	return 0
}
