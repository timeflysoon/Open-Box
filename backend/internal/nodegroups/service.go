// Package nodegroups 是节点组(用户自定义策略组)的服务层。
//
//	groups.json  {"groups":[...]}  已经过 core normalizeGroups 补全的节点组(含内置直连 / 拒绝)
//
// 规范化、成员解析、环检测都由 openbox-core 做(normalizeGroups / emitGroups),这里只负责:
// 整份覆盖保存、重名校验、改名时迁移其它组对它的引用、报告悬空成员和被丢弃的组、
// 以及给前端成员选择器的节点清单。不碰 sing-box,也不重启内核。
package nodegroups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

const (
	fileGroups = "groups"

	// MaxGroups、MaxNameRunes 是外部输入的上限。
	MaxGroups    = 200
	MaxNameRunes = 100
)

// Types 是前端可选的组类型。
var Types = []string{"selector", "urltest", "failover", "loadbalance"}

// ErrCoreUnavailable:openbox-core 不可用(没装或没配置)。
var ErrCoreUnavailable = errors.New("openbox-core 不可用,无法处理节点组")

// InputError 是用户输入有问题(400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &InputError{Msg: fmt.Sprintf(format, a...)} }

// Dropped 是生成配置时会被丢弃的组(目前只有 cycle:成员互相引用成环)。
type Dropped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Core 是用到的核心方法。
type Core interface {
	// NormalizeGroups 对应 normalizeGroups:补全字段并带上内置直连 / 拒绝。
	NormalizeGroups(ctx context.Context, groups []any) ([]any, error)
	// EmitGroups 对应 emitGroups:返回会被丢弃的组。nodes 元素为 {tag, regionName, chain}。
	EmitGroups(ctx context.Context, groups []any, nodes []any) ([]Dropped, error)
}

// ChainNode 是启用的链式代理(它在节点清单里以 chain 节点出现)。
type ChainNode struct{ Name, Upstream string }

// Chains 读取启用的链式代理。
type Chains func(ctx context.Context) ([]ChainNode, error)

// Catalog 是订阅目录(subs.Service 实现)。
type Catalog interface {
	Catalog(ctx context.Context) ([]subs.Record, []subs.CatalogNode, error)
}

// NameInfo 是节点组重名检查要用的站点集信息(来自档案 routing)。
type NameInfo struct {
	Policies []string // routing.policies[].name(含停用的)
	Fallback string   // 兜底站点集名;空 = 默认「其他」
}

// Service 是节点组服务。
type Service struct {
	st     store.Backend
	core   Core
	cat    Catalog
	chains Chains
	// nameInfo 读站点集名(可为 nil):保存节点组时组名不能和站点集 / 兜底同名。
	nameInfo func(ctx context.Context) (NameInfo, error)
	// onRenamed 在组名改了之后被调(可为 nil),把选中项快照里的旧组名迁到新组名。
	// 用回调而不是直接依赖 mihomo 包,是为了让 nodegroups 不认识「选中项」这件事。
	onRenamed func(renamed []Renamed)

	cache *payloadCache
}

// payloadCache 单独放堆上:RestoreTx 会浅拷贝 Service 换 tx,不能把带锁的缓存字段一起拷走。
type payloadCache struct {
	mu      sync.Mutex
	payload *Payload
	valid   bool
	gen     uint64
}

// SetNameInfo 设置站点集名来源(main.go 从档案服务接线)。不设置时只跳过站点集 / 兜底那几条同名检查。
func (s *Service) SetNameInfo(fn func(ctx context.Context) (NameInfo, error)) { s.nameInfo = fn }

// NameInfoFromProfile 从档案的 routing 里取站点集名和兜底名。
func NameInfoFromProfile(p *profile.Service) func(ctx context.Context) (NameInfo, error) {
	return func(ctx context.Context) (NameInfo, error) {
		prof, err := p.Get(ctx)
		if err != nil {
			return NameInfo{}, err
		}
		return NameInfoFromProfileMap(prof), nil
	}
}

// NameInfoFromProfileMap 是 NameInfoFromProfile 的纯函数版本,给事务导入直接用替换后的档案算。
func NameInfoFromProfileMap(prof map[string]any) NameInfo {
	info := NameInfo{Fallback: "其他"}
	routing, _ := prof["routing"].(map[string]any)
	if routing == nil {
		return info
	}
	if list, ok := routing["policies"].([]any); ok {
		for _, it := range list {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
				info.Policies = append(info.Policies, strings.TrimSpace(name))
			}
		}
	}
	if name, _ := routing["fallbackName"].(string); strings.TrimSpace(name) != "" {
		info.Fallback = strings.TrimSpace(name)
	}
	return info
}

func (s *Service) profileNameInfo(ctx context.Context) (NameInfo, error) {
	if s.nameInfo == nil {
		return NameInfo{Fallback: "其他"}, nil
	}
	return s.nameInfo(ctx)
}

// SetOnRenamed 设置「组名改了之后」的回调(main.go 用来同步选中项快照)。
// 不做这是有意为之的兜底:回调为空时行为与以前完全一致。
func (s *Service) SetOnRenamed(fn func(renamed []Renamed)) { s.onRenamed = fn }

// New 创建服务。core 为 nil 时读写都返回 ErrCoreUnavailable;chains 可为 nil。
func New(st *store.Store, c Core, cat Catalog, chains Chains) *Service {
	s := &Service{st: st, core: c, cat: cat, chains: chains, cache: &payloadCache{}}
	if st != nil {
		st.AddOnChange(func(string) {
			s.cache.mu.Lock()
			s.cache.gen++
			s.cache.valid = false
			s.cache.payload = nil
			s.cache.mu.Unlock()
		})
	}
	return s
}

// ChainsFromProfile 从档案的 chainProxies 里取启用且有名字的链式代理。
func ChainsFromProfile(p *profile.Service) Chains {
	return func(ctx context.Context) ([]ChainNode, error) {
		prof, err := p.Get(ctx)
		if err != nil {
			return nil, err
		}
		list, _ := prof["chainProxies"].([]any)
		out := []ChainNode{}
		for _, e := range list {
			m, ok := e.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			if en, has := m["enabled"].(bool); has && !en {
				continue
			}
			if strings.TrimSpace(name) == "" {
				continue
			}
			up, _ := m["upstream"].(string)
			out = append(out, ChainNode{Name: name, Upstream: up})
		}
		return out, nil
	}
}

type groupsFile struct {
	Groups []any `json:"groups"`
}

// AvailableNode 对应前端 OpenboxGroupsPayload.availableNodes 的元素。
type AvailableNode struct {
	Name           string `json:"name"`
	Subscription   string `json:"subscription"`
	SubscriptionID string `json:"subscriptionId,omitempty"`
	Chain          bool   `json:"chain,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	Region         string `json:"region,omitempty"`
}

// ChainProxyScope 是动态组订阅范围里代表「链式代理」的那一项(对齐上游 v0.1.476 的 chain-proxy);
// 链式节点的 subscriptionId 统一是它,和 core 里分组匹配用的值一致。
const ChainProxyScope = "chain-proxy"

// SubRef 是订阅范围下拉的一项。
type SubRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Payload 对应前端 OpenboxGroupsPayload。
type Payload struct {
	Groups          []any           `json:"groups"`
	Bandwidth       any             `json:"bandwidth,omitempty"`
	Types           []string        `json:"types"`
	AvailableNodes  []AvailableNode `json:"availableNodes"`
	Subscriptions   []SubRef        `json:"subscriptions"`
	AvailableGroups []string        `json:"availableGroups"`
}

// stored 返回当前生效的节点组:存过就用存的,没存过用默认(不落盘)。
//
// 需要「首次读取即落地」的地方(Groups / Get)用 storedAndSeed。
//
// 两种存档格式都要认:
//   - 官方的 openbox/groups 是**裸数组** [{...}, {...}];
//   - main 早期写的是对象 {"groups":[...]}。
//
// 读的时候先按数组试,不是数组再按对象解 —— 这样官方写的数据 main 能读,
// main 老版本留下的也能读。写入一律用官方格式(见 Save)。
func (s *Service) stored(ctx context.Context) ([]any, error) { return s.storedWith(ctx, false) }

// storedAndSeed 与 stored 一样,但没存过时把默认组(所有-自动 / 所有-手动)规范化后落地。
//
// 与上游一致(store/openbox-store.mjs 的 getGroups:第一次读取时落地两个默认组并写回):
// 「默认值」只在这里定义一次,前端拿到的永远是真实存在的记录,而不是靠界面临时编两条出来;
// 也让默认组的变化不会在用户已经用过之后突然追加 / 改名。
// 写回失败(只读根目录 / 闪存满)不该让读节点组整件事失败:照常返回这份默认组,下次再读会重试。
func (s *Service) storedAndSeed(ctx context.Context) ([]any, error) {
	return s.storedWith(ctx, true)
}

func (s *Service) storedWith(ctx context.Context, seed bool) ([]any, error) {
	var raw any
	found, err := s.st.Load(fileGroups, &raw)
	if err != nil {
		return nil, err
	}
	if found {
		switch v := raw.(type) {
		case []any:
			return v, nil
		case map[string]any:
			if g, ok := v["groups"].([]any); ok {
				return g, nil
			}
		}
	}
	if s.core == nil {
		return nil, ErrCoreUnavailable
	}
	seeded, err := s.core.NormalizeGroups(ctx, profile.DefaultGroupsInput())
	if err != nil {
		return nil, err
	}
	if seed {
		if err := s.st.Save(fileGroups, seeded); err != nil {
			slog.Warn("写入默认节点组失败,下次读取会重试", "err", err)
		}
	}
	return seeded, nil
}

// Groups 返回当前节点组(给配置生成用)。
func (s *Service) Groups(ctx context.Context) ([]any, error) { return s.storedAndSeed(ctx) }

// GroupsForReserve 只读当前节点组(没存过时返回规范化后的默认组,不落盘)。
// 给档案保存前的保留名检查用:校验过程不应该顺手写库。
func (s *Service) GroupsForReserve(ctx context.Context) ([]any, error) {
	return s.storedWith(ctx, false)
}

func (s *Service) nodes(ctx context.Context) ([]AvailableNode, []SubRef, error) {
	nodes := []AvailableNode{}
	subsList := []SubRef{}
	if s.cat != nil {
		recs, cn, err := s.cat.Catalog(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range recs {
			subsList = append(subsList, SubRef{ID: r.ID, Name: r.Name})
		}
		for _, n := range cn {
			nodes = append(nodes, AvailableNode{
				Name:           n.Node.Tag,
				Subscription:   n.SubscriptionName,
				SubscriptionID: n.SubscriptionID,
				Region:         n.Node.RegionName,
			})
		}
	}
	if s.chains != nil {
		cs, err := s.chains(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, c := range cs {
			nodes = append(nodes, AvailableNode{Name: c.Name, Chain: true, Upstream: c.Upstream, SubscriptionID: ChainProxyScope})
		}
	}
	return nodes, subsList, nil
}

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

// enabled:缺省视为启用。
func enabled(m map[string]any) bool {
	v, ok := m["enabled"].(bool)
	return !ok || v
}

// clonePayload 复制顶层切片,避免调用方(如 API 处理器补 bandwidth 字段)改到缓存对象;
// 组对象本身只读。
func clonePayload(p *Payload) *Payload {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Groups = append([]any(nil), p.Groups...)
	cp.AvailableNodes = append([]AvailableNode(nil), p.AvailableNodes...)
	cp.Subscriptions = append([]SubRef(nil), p.Subscriptions...)
	cp.AvailableGroups = append([]string(nil), p.AvailableGroups...)
	return &cp
}

// Get 返回 GET /api/openbox/groups 的内容。
// 没变更时复用上一份结果:概览每次刷新都要组/节点/链式代理,直接读库+读档案约为 4ms CPU。
func (s *Service) Get(ctx context.Context) (*Payload, error) {
	var gen uint64
	if c := s.cache; c != nil {
		c.mu.Lock()
		if c.valid && c.payload != nil {
			p := clonePayload(c.payload)
			c.mu.Unlock()
			return p, nil
		}
		gen = c.gen
		c.mu.Unlock()
	}
	p, err := s.getUncached(ctx)
	if err != nil {
		return nil, err
	}
	if c := s.cache; c != nil {
		c.mu.Lock()
		if c.gen == gen {
			c.payload = clonePayload(p)
			c.valid = true
		}
		c.mu.Unlock()
	}
	return p, nil
}

func (s *Service) getUncached(ctx context.Context) (*Payload, error) {
	groups, err := s.storedAndSeed(ctx)
	if err != nil {
		return nil, err
	}
	nodes, subsList, err := s.nodes(ctx)
	if err != nil {
		return nil, err
	}
	// 511 的 GET /groups 对每个组都带 iconScale / keywordMode(core 的 pristineBuiltin 默认对象
	// 不带这两键,旧存储里落下的内置组因此会缺字段);输出时按默认值补全,不改用户存储。
	out := make([]any, 0, len(groups))
	for _, g := range groups {
		if m, ok := g.(map[string]any); ok {
			if _, has := m["iconScale"]; !has {
				m["iconScale"] = 0
			}
			if _, has := m["keywordMode"]; !has {
				m["keywordMode"] = "or"
			}
		}
		out = append(out, g)
	}
	// 511 的 availableGroups 只列用户可选的组:内置直连 / 拒绝(kind=direct/block)不在里面
	avail := []string{}
	for _, g := range out {
		if m, ok := g.(map[string]any); ok && enabled(m) && str(m, "kind") == "" {
			if n := str(m, "name"); n != "" {
				avail = append(avail, n)
			}
		}
	}
	return &Payload{Groups: out, Types: Types, AvailableNodes: nodes, Subscriptions: subsList, AvailableGroups: avail}, nil
}

// Renamed 是一次保存里被改名的组。
type Renamed struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Dangling 是某个组里既不是节点也不是组的成员(生成配置时会被忽略)。
type Dangling struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

// SaveResult 对应 PUT /api/openbox/groups 的响应。
type SaveResult struct {
	OK       bool       `json:"ok"`
	Groups   []any      `json:"groups"`
	Dropped  []Dropped  `json:"dropped"`
	Dangling []Dangling `json:"dangling"`
	Renamed  []Renamed  `json:"renamed"`
}

// rewriteMembers 把组 m 里引用 from 的成员改成 to(去重,保持顺序),返回是否有改动。
func rewriteMembers(m map[string]any, from, to string) bool {
	changed := false
	fix := func(list []any) ([]any, bool) {
		seen := map[string]bool{}
		out := make([]any, 0, len(list))
		hit := false
		for _, v := range list {
			s, _ := v.(string)
			if s == from {
				s, hit = to, true
			}
			if s != "" && seen[s] {
				continue
			}
			if s != "" {
				seen[s] = true
			}
			out = append(out, s)
		}
		return out, hit
	}
	if ms, ok := m["members"].([]any); ok {
		if out, hit := fix(ms); hit {
			m["members"], changed = out, true
		}
	}
	if lanes, ok := m["lanes"].([]any); ok {
		for _, l := range lanes {
			lm, ok := l.(map[string]any)
			if !ok {
				continue
			}
			if ms, ok := lm["members"].([]any); ok {
				if out, hit := fix(ms); hit {
					lm["members"], changed = out, true
				}
			}
		}
	}
	return changed
}

// allMembers 返回组里引用的全部成员名(static 的 members + failover 各页签的 members)。
func allMembers(m map[string]any) []string {
	var out []string
	add := func(list []any) {
		for _, v := range list {
			if s, ok := v.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	if ms, ok := m["members"].([]any); ok {
		add(ms)
	}
	if lanes, ok := m["lanes"].([]any); ok {
		for _, l := range lanes {
			if lm, ok := l.(map[string]any); ok {
				if ms, ok := lm["members"].([]any); ok {
					add(ms)
				}
			}
		}
	}
	return out
}

// checkedGroups 是 Save 和 Restore 共用的前半段:数量与形状 → 核心规范化 → 名字校验。
// tags 在规范化之后才取(取不到就报错),是「已有节点名」(含启用的链式代理),组名不能与它们重名。
// 返回规范化后的组,以及按 id 索引的组(Save 对旧档改名时用)。
func (s *Service) checkedGroups(ctx context.Context, in []any, tags func() (map[string]bool, error)) ([]any, map[string]map[string]any, error) {
	if s.core == nil {
		return nil, nil, ErrCoreUnavailable
	}
	if len(in) > MaxGroups {
		return nil, nil, bad("节点组最多 %d 个", MaxGroups)
	}
	for _, g := range in {
		m, ok := g.(map[string]any)
		if !ok {
			return nil, nil, bad("分组定义不是对象")
		}
		// 以下按 462 api/groups.mjs / 511 实测:类型、成员模式、内部前缀、名字里的 . / .. / 、
		// 可接受状态码写错了要在归一化之前直接说出来,不能被归一化成默认值蒙混过去。
		if v, has := m["type"]; has && v != nil {
			valid := false
			if t, isStr := v.(string); isStr {
				for _, x := range Types {
					if t == x {
						valid = true
						break
					}
				}
			}
			if !valid {
				return nil, nil, bad("分组「%s」的类型不合法:%v", rawGroupName(m), v)
			}
		}
		if v, has := m["mode"]; has && v != nil {
			ms, isStr := v.(string)
			if !isStr || (ms != "static" && ms != "dynamic") {
				return nil, nil, bad("分组「%s」的成员模式不合法:%v", rawGroupName(m), v)
			}
		}
		if name, isStr := m["name"].(string); isStr {
			t := strings.TrimSpace(name)
			if strings.HasPrefix(t, "__fo:") {
				return nil, nil, bad("分组名不能以「__fo:」开头,这个前缀留给内部出站")
			}
			if t == "." || t == ".." || strings.Contains(t, "/") {
				return nil, nil, bad("分组名「%s」不能为 .、.. 或包含 /", t)
			}
		}
		if v, has := m["expectedStatus"]; has && v != nil {
			if !validExpectedStatusValue(v) {
				return nil, nil, bad("分组「%s」的可接受状态码写法不对:%v(状态码或范围,用 / 隔开,如 200-399 或 204)", rawGroupName(m), v)
			}
		}
	}
	norm, err := s.core.NormalizeGroups(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	tagSet, err := tags()
	if err != nil {
		return nil, nil, err
	}
	// 负载均衡的专属校验看的是用户提交的原始内容(规范化会把越界的间隔悄悄改回默认值,用户就不知道了)。
	prev, _ := s.stored(ctx)
	if err := checkLoadBalance(in, tagSet, prev); err != nil {
		return nil, nil, err
	}
	if err := checkBandwidthField(in); err != nil {
		return nil, nil, err
	}

	// 名字校验:非空、不超长、组与组不重名、不与节点重名(sing-box 出站 tag 全局唯一)。
	byName := map[string]bool{}
	byID := map[string]map[string]any{}
	for _, g := range norm {
		m, ok := g.(map[string]any)
		if !ok {
			return nil, nil, bad("节点组格式不正确")
		}
		name := str(m, "name")
		if strings.TrimSpace(name) == "" {
			return nil, nil, bad("节点组名称不能为空")
		}
		if utf8.RuneCountInString(name) > MaxNameRunes {
			return nil, nil, bad("节点组名称不能超过 %d 个字符:%s", MaxNameRunes, name)
		}
		if byName[name] {
			return nil, nil, bad("分组名称重复:%s", name)
		}
		byName[name] = true
		if id := str(m, "id"); id != "" {
			byID[id] = m
		}
	}
	return norm, byID, nil
}

// rawGroupName 取用户提交的原始组名(报「分组「X」…」时用,未归一化的空名就是空串)。
func rawGroupName(m map[string]any) string {
	if s, ok := m["name"].(string); ok {
		return s
	}
	if v, has := m["name"]; has && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

var groupExpectedPartRe = regexp.MustCompile(`^\d{3}(?:\s*-\s*\d{3})?$`)

// validExpectedStatusValue 与 462 engine/test-url.mjs normalizeExpectedStatus / core
// NormalizeExpectedStatus 同一口径:空 / "*" / null 合法(不限);否则是 100-599 的状态码或区间,
// 用 / 或 , 隔开,区间前小后大。
func validExpectedStatusValue(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	if !ok {
		return false
	}
	text := strings.TrimSpace(s)
	if text == "" || text == "*" {
		return true
	}
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == '/' || r == ',' })
	anyPart := false
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		anyPart = true
		if !groupExpectedPartRe.MatchString(p) {
			return false
		}
		lo, hi := p, p
		if i := strings.IndexByte(p, '-'); i >= 0 {
			lo, hi = strings.TrimSpace(p[:i]), strings.TrimSpace(p[i+1:])
		}
		from, err1 := strconv.Atoi(lo)
		to, err2 := strconv.Atoi(hi)
		if err1 != nil || err2 != nil || from < 100 || to > 599 || to < from {
			return false
		}
	}
	return anyPart
}

// checkGroupNameConflicts 对应 462 api/groups.mjs / 511 实测的保存节点组重名检查:
//  1. 组名不能是兜底站点集占着的名字(默认「其他」或档案里的 routing.fallbackName),也不能是
//     站点集名或 dnsmasq 回送出站;
//  2. 组名不能和启用的链式代理同名;
//  3. saveNameError:组名不能和节点、内置出口重名(节点报「订阅「X」的节点」)。
//
// 重复组名(含覆盖内置直连 / 拒绝)在 checkedGroups 里已经按「分组名称重复:X」拦掉了。
func (s *Service) checkGroupNameConflicts(norm []any, nodes []AvailableNode, info NameInfo) error {
	fallback := info.Fallback
	if fallback == "" {
		fallback = "其他"
	}
	polSet := map[string]bool{}
	for _, p := range info.Policies {
		polSet[p] = true
	}
	chainSet := map[string]bool{}
	for _, n := range nodes {
		if n.Chain {
			if nm := strings.TrimSpace(n.Name); nm != "" {
				chainSet[nm] = true
			}
		}
	}
	for _, g := range norm {
		m, ok := g.(map[string]any)
		if !ok {
			continue
		}
		name := str(m, "name")
		if name == "其他" || name == fallback {
			return bad("「%s」是兜底站点集占着的名字,分组不能叫这个", name)
		}
		if polSet[name] || name == "dnsmasq" {
			return bad("「%s」已经是一个站点集的名字,分组不能和站点集同名", name)
		}
		if chainSet[name] {
			return bad("「%s」已经是一个链式代理的名字,分组不能和它同名", name)
		}
	}

	// saveNameError(owners, ['group','builtin']):按名字首次出现的顺序找第一处涉及节点组 / 内置出口的冲突。
	type owner struct{ name, kind, label string }
	owners := []owner{}
	for _, n := range nodes {
		nm := strings.TrimSpace(n.Name)
		if nm == "" {
			continue
		}
		if n.Chain {
			owners = append(owners, owner{nm, "chain", "链式代理"})
			continue
		}
		label := "节点"
		if sub := strings.TrimSpace(n.Subscription); sub != "" {
			label = fmt.Sprintf("订阅「%s」的节点", sub)
		}
		owners = append(owners, owner{nm, "node", label})
	}
	for _, g := range norm {
		m, _ := g.(map[string]any)
		kind, label := "group", "节点组"
		if k, _ := m["kind"].(string); k != "" {
			kind, label = "builtin", "内置出口"
		}
		owners = append(owners, owner{str(m, "name"), kind, label})
	}
	for _, p := range info.Policies {
		owners = append(owners, owner{p, "policy", "站点集"})
	}
	owners = append(owners, owner{fallback, "policy", "站点集"})

	order := []string{}
	byName := map[string][]owner{}
	for _, o := range owners {
		if _, seen := byName[o.name]; !seen {
			order = append(order, o.name)
		}
		byName[o.name] = append(byName[o.name], o)
	}
	for _, nm := range order {
		list := byName[nm]
		if len(list) < 2 {
			continue
		}
		allNodes, relevant := true, false
		for _, o := range list {
			if o.kind != "node" {
				allNodes = false
			}
			if o.kind == "group" || o.kind == "builtin" {
				relevant = true
			}
		}
		if allNodes || !relevant {
			continue
		}
		labels := []string{}
		seenLabel := map[string]bool{}
		for _, o := range list {
			if !seenLabel[o.label] {
				seenLabel[o.label] = true
				labels = append(labels, o.label)
			}
		}
		if len(labels) > 1 {
			return bad("名称「%s」重复:%s同名,不能保存。请换一个名字", nm, strings.Join(labels, "和"))
		}
		return bad("名称「%s」重复:两个%s同名,不能保存。请换一个名字", nm, labels[0])
	}
	return nil
}

// nodeTags 是当前节点清单里的全部名字。
func (s *Service) nodeTags(ctx context.Context) ([]AvailableNode, map[string]bool, error) {
	nodes, _, err := s.nodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	tagSet := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		tagSet[n.Name] = true
	}
	return nodes, tagSet, nil
}

// Save 整份覆盖节点组。流程:规范化 → 校验名字 → 迁移改名引用 → 再规范化 → 报告悬空 / 丢弃 → 落盘。
func (s *Service) Save(ctx context.Context, in []any) (*SaveResult, error) {
	var nodes []AvailableNode
	var tagSet map[string]bool
	norm, byID, err := s.checkedGroups(ctx, in, func() (map[string]bool, error) {
		var err error
		nodes, tagSet, err = s.nodeTags(ctx)
		return tagSet, err
	})
	if err != nil {
		return nil, err
	}
	info, err := s.profileNameInfo(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.checkGroupNameConflicts(norm, nodes, info); err != nil {
		return nil, err
	}

	// 改名:按 id 对旧档,名字变了的把其它组里的引用迁移过去。
	old, err := s.stored(ctx)
	if err != nil && !errors.Is(err, ErrCoreUnavailable) {
		return nil, err
	}
	renamed := []Renamed{}
	for _, og := range old {
		om, ok := og.(map[string]any)
		if !ok {
			continue
		}
		nm, found := byID[str(om, "id")]
		if !found || str(om, "id") == "" {
			continue
		}
		from, to := str(om, "name"), str(nm, "name")
		if from == "" || from == to {
			continue
		}
		renamed = append(renamed, Renamed{From: from, To: to})
		for _, g := range norm {
			if m := g.(map[string]any); str(m, "id") != str(nm, "id") {
				rewriteMembers(m, from, to)
			}
		}
	}
	if len(renamed) > 0 {
		// 引用变了,让核心按最新的成员再规范化一遍(去重、清理)。
		if norm, err = s.core.NormalizeGroups(ctx, norm); err != nil {
			return nil, err
		}
	}

	return s.finish(ctx, norm, nodes, tagSet, renamed)
}

// finish 是 Save 和 Restore 共用的后半段:报告悬空成员、让核心算会被丢弃的组、落盘。
func (s *Service) finish(ctx context.Context, norm []any, nodes []AvailableNode, tagSet map[string]bool, renamed []Renamed) (*SaveResult, error) {
	// 悬空成员:既不是节点也不是(任何)组。
	names := map[string]bool{}
	for _, g := range norm {
		names[str(g.(map[string]any), "name")] = true
	}
	dangling := []Dangling{}
	for _, g := range norm {
		m := g.(map[string]any)
		if str(m, "mode") == "dynamic" && str(m, "type") != "failover" {
			continue // 动态组的成员是现算的
		}
		var miss []string
		seen := map[string]bool{}
		for _, name := range allMembers(m) {
			if !tagSet[name] && !names[name] && !seen[name] {
				seen[name] = true
				miss = append(miss, name)
			}
		}
		if len(miss) > 0 {
			dangling = append(dangling, Dangling{Name: str(m, "name"), Members: miss})
		}
	}

	// 环:按保存后的内容让核心算一遍(只看会不会被丢弃,不落配置)。
	emitNodes := make([]any, 0, len(nodes))
	for _, n := range nodes {
		emitNodes = append(emitNodes, map[string]any{"tag": n.Name, "regionName": n.Region, "chain": n.Chain, "subscriptionId": n.SubscriptionID, "detour": n.Upstream})
	}
	dropped, err := s.core.EmitGroups(ctx, norm, emitNodes)
	if err != nil {
		if strings.Contains(err.Error(), "load balance supports at most") { // 动态组命中太多节点这类,是用户能改的输入问题
			return nil, bad("%s", err.Error())
		}
		return nil, err
	}
	if dropped == nil {
		dropped = []Dropped{}
	}

	// 按官方格式写:裸数组。官方面板读的也是这一份,写成 {"groups":...} 它认不出来。
	if err := s.st.Save(fileGroups, norm); err != nil {
		return nil, err
	}
	// 组名改了之后把选中项快照里的旧名字迁到新名字(v0.1.499 的持久化要求之一)。
	// 放在保存成功之后:保存失败时组名没变,快照也不该动。
	if len(renamed) > 0 && s.onRenamed != nil {
		s.onRenamed(renamed)
	}
	return &SaveResult{OK: true, Groups: norm, Dropped: dropped, Dangling: dangling, Renamed: renamed}, nil
}

// CheckRestore 只校验、不写盘:in 能不能作为整份节点组导入。tags 是导入之后会存在的节点名
// (启用订阅的节点 + 启用的链式代理),组名不能与它们重名。返回规范化后的组。
func (s *Service) CheckRestore(ctx context.Context, in []any, tags map[string]bool) ([]any, error) {
	norm, _, err := s.checkedGroups(ctx, in, func() (map[string]bool, error) { return tags, nil })
	if err != nil {
		return nil, err
	}
	for _, g := range norm {
		m, ok := g.(map[string]any)
		if !ok {
			continue
		}
		if name := str(m, "name"); tags[name] {
			return nil, bad("名称「%s」重复:节点和节点组同名,不能保存。请换一个名字", name)
		}
	}
	return norm, nil
}

// Restore 把 in 整份写成节点组,给备份导入用。和 Save 的区别:不对旧档做「改名迁移」——
// 备份文件里的引用本来就是自洽的,拿旧档的 id 去改写它反而会改错;其余(规范化、重名校验、
// 悬空 / 被丢弃的报告)一样。节点名取当前存着的节点,所以要在订阅和档案恢复之后调用。
func (s *Service) Restore(ctx context.Context, in []any) (*SaveResult, error) {
	var nodes []AvailableNode
	var tagSet map[string]bool
	norm, _, err := s.checkedGroups(ctx, in, func() (map[string]bool, error) {
		var err error
		nodes, tagSet, err = s.nodeTags(ctx)
		return tagSet, err
	})
	if err != nil {
		return nil, err
	}
	info, err := s.profileNameInfo(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.checkGroupNameConflicts(norm, nodes, info); err != nil {
		return nil, err
	}
	return s.finish(ctx, norm, nodes, tagSet, nil)
}

// RestoreTx 是事务版 Restore:节点、节点名字集合、站点集信息都由调用方按「本事务里恢复后的
// 档案与订阅节点」算好传入,事务内只读写 tx,不再回读原 Store;其余校验与落盘和 Restore 一致。
func (s *Service) RestoreTx(ctx context.Context, tx *store.Tx, in []any, nodes []AvailableNode, tagSet map[string]bool, info NameInfo) (*SaveResult, error) {
	cp := *s
	cp.st = tx
	cp.cat = nil
	cp.chains = nil
	cp.cache = nil
	cp.nameInfo = func(context.Context) (NameInfo, error) { return info, nil }
	norm, _, err := cp.checkedGroups(ctx, in, func() (map[string]bool, error) { return tagSet, nil })
	if err != nil {
		return nil, err
	}
	if err := cp.checkGroupNameConflicts(norm, nodes, info); err != nil {
		return nil, err
	}
	return cp.finish(ctx, norm, nodes, tagSet, nil)
}

// 负载均衡(loadbalance)的限制:检测间隔 5s ~ 24h;成员只能是真实节点(不能放组),最多 64 个。
const (
	LoadBalanceMaxNodes      = 64
	loadBalanceMinIntervalMs = 5000.0
	loadBalanceMaxIntervalMs = 24 * 3600 * 1000.0
)

var bareNumberRe = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
var durationRe = regexp.MustCompile(`^(\d+(?:\.\d+)?(?:ms|s|m|h))+$`)
var durationPartRe = regexp.MustCompile(`(\d+(?:\.\d+)?)(ms|s|m|h)`)

// intervalMs 把 "30s" / "5m" / "1h30m" / "5000ms" / "30"(纯数字当秒)转成毫秒;写法不对返回 false。
func intervalMs(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if bareNumberRe.MatchString(v) {
		n, _ := strconv.ParseFloat(v, 64)
		return n * 1000, true
	}
	if !durationRe.MatchString(v) {
		return 0, false
	}
	total := 0.0
	for _, m := range durationPartRe.FindAllStringSubmatch(v, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		switch m[2] {
		case "ms":
			total += n
		case "s":
			total += n * 1000
		case "m":
			total += n * 60000
		case "h":
			total += n * 3600000
		}
	}
	return total, true
}

// checkLoadBalance 校验用户提交的负载均衡组。prev 是已保存的组:这个组原来就有的成员即使现在不是节点了也放行,
// 免得订阅换了一批节点之后,用户连改个间隔都存不了。
func checkLoadBalance(in []any, tagSet map[string]bool, prev []any) error {
	prevMembers := map[string]map[string]bool{}
	for _, p := range prev {
		pm, ok := p.(map[string]any)
		if !ok || str(pm, "type") != "loadbalance" || str(pm, "id") == "" {
			continue
		}
		set := map[string]bool{}
		for _, name := range allMembers(pm) {
			set[name] = true
		}
		prevMembers[str(pm, "id")] = set
	}
	for _, g := range in {
		m, ok := g.(map[string]any)
		if !ok || str(m, "type") != "loadbalance" {
			continue
		}
		name := str(m, "name")
		if iv, has := m["interval"]; has && iv != nil && iv != "" {
			ivs, isStr := iv.(string)
			ms, valid := intervalMs(ivs)
			if !isStr || !valid || ms < loadBalanceMinIntervalMs || ms > loadBalanceMaxIntervalMs {
				return bad("负载均衡「%s」的检测间隔范围为 5s 到 24h", name)
			}
		}
		if str(m, "mode") == "dynamic" {
			continue // 动态组的成员是现算的,个数在生成配置时检查
		}
		members, isList := m["members"].([]any)
		if !isList {
			return bad("负载均衡「%s」的 members 必须是节点数组", name)
		}
		uniq := map[string]bool{}
		for _, v := range members {
			if ms, isStr := v.(string); isStr {
				uniq[ms] = true
			}
		}
		if len(uniq) > LoadBalanceMaxNodes {
			return bad("负载均衡「%s」最多支持 %d 个节点", name, LoadBalanceMaxNodes)
		}
		old := prevMembers[str(m, "id")]
		for _, v := range members {
			ms, isStr := v.(string)
			if !isStr || strings.TrimSpace(ms) == "" {
				return bad("负载均衡「%s」包含无效成员", name)
			}
			if !tagSet[ms] && !old[ms] {
				return bad("负载均衡「%s」只能添加真实节点：%s", name, ms)
			}
		}
	}
	return nil
}

// checkBandwidthField:组上的 bandwidth 必须是布尔(启用带宽择优);没有该键也可以。
func checkBandwidthField(in []any) error {
	for i, g := range in {
		m, ok := g.(map[string]any)
		if !ok {
			continue
		}
		v, has := m["bandwidth"]
		if !has || v == nil {
			continue
		}
		if _, ok := v.(bool); !ok {
			name, _ := m["name"].(string)
			if name == "" {
				name = fmt.Sprintf("#%d", i+1)
			}
			return bad("节点组 %s 的 bandwidth 必须是布尔", name)
		}
	}
	return nil
}
