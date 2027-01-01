// Package subs 是订阅的服务层:订阅元数据 + 每个订阅的节点池,存成 JSON 文件(D6)。
//
//	subscriptions.json  {"subscriptions":[Record...]}   前端列表直接读这份(不含节点)
//	sub-nodes.json      {"nodes":{"<id>":[sub.Node...]}} 改名 / 过滤之后进入节点池的节点
//
// 解析在 internal/sub。这里不碰 sing-box,也不重启内核:订阅的动作只改节点池,
// 返回的 changed 告诉前端「重启内核生效」。
package subs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

const (
	fileSubs  = "subscriptions"
	fileNodes = "nodes"

	MaxURLs     = 20
	MaxNameLen  = 100
	MaxContent  = 8 << 20
	maxKeywords = 500
)

// 业务错误(调用方按类型映射状态码)。
var (
	ErrNotFound = errors.New("subscription not found")
	// ErrNoLogin 已经不返回了(登录来源在 v0.1.500 前后补齐,错误改用 IsLoginError 判断)。
	// 留著名是为了不让外面的调用方编译不过。
	ErrNoLogin = errors.New("暂不支持账号登录来源的订阅")
)

// InputError 是用户输入有问题(400)。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &InputError{Msg: fmt.Sprintf(format, a...)} }

// Record 是订阅的元数据,字段与前端 OpenboxSubscription 一致。
type Record struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	URL        string         `json:"url"`
	Enabled    bool           `json:"enabled"`
	AutoUpdate map[string]any `json:"autoUpdate"`
	URLs       []string       `json:"urls,omitempty"`
	// URLEntries 是带「启用 / 停用」的链接列表(对齐上游 v0.1.473 的 urlEntries);url / urls 只留启用的,给旧读法用。
	URLEntries []URLEntry     `json:"urlEntries,omitempty"`
	Content    string         `json:"content,omitempty"`
	Format     string         `json:"format"`
	NodeCount  int            `json:"nodeCount"`
	Rename     map[string]any `json:"renameOptions,omitempty"`
	NodeDNS    map[string]any `json:"nodeDns,omitempty"`
	// NodeDNSManual 为真表示 nodeDns 是用户手填的;false/省略表示预览按原文自动填的
	// (或没配)。511 存储与响应字段是 nodeDnsManual(请求输入仍是 nodeDnsAuto)。
	NodeDNSManual bool           `json:"nodeDnsManual,omitempty"`
	CreatedAt     int64          `json:"createdAt"`
	UpdatedAt     int64          `json:"updatedAt"`
	Usage         *sub.Usage     `json:"usage"`
	UserAgent     string         `json:"userAgent,omitempty"`
	Account       map[string]any `json:"account,omitempty"`
	Skipped       []sub.Skipped  `json:"skipped,omitempty"` // 最近一次解析没能导入的条目(前端不读,留给诊断)
	// BandwidthCheck 是「定期带宽检查」(前端 bandwidthCheck)。只影响自动测速入队,不进 sing-box 配置。
	BandwidthCheck bool `json:"bandwidthCheck"`
	// FetchError 是最近一次建订阅时全部 URL 拉取失败的原因(0 节点占位记录)。
	FetchError string `json:"fetchError,omitempty"`
	// DirectWebsite / DirectSubscription / DirectNodes 是「官网直连」「订阅链接直连」「节点直连」:
	// 前两个是上游 v0.1.473 拆出来的,DirectWebsite 是上游 v0.1.509 补上的(462 只有一个合并开关、没有官网)。
	// DirectWebsite 关了,登录来源订阅的官网(account.url)不进直连;DirectSubscription 关了,这条订阅的
	// 链接主机不进直连;DirectNodes 关了,它名下节点的服务器地址不进直连。
	// nil(没设置)= 开,所以老记录行为不变;只在明确设成 false 时才写出。
	DirectWebsite      *bool `json:"directWebsite,omitempty"`
	DirectSubscription *bool `json:"directSubscription,omitempty"`
	DirectNodes        *bool `json:"directNodes,omitempty"`
	// ProxyOutbound 是关闭官网直连或订阅链接直连时面板后台拉取/登录以及内核路由使用的代理出口名。
	ProxyOutbound string `json:"proxyOutbound,omitempty"`
	// KernelStale 是「本订阅有多少节点还没进已部署的内核配置」(上游 v0.1.499 的
	// 「订阅节点尚未同步到内核」提示用)。不落盘,只在列表接口的响应里现算现给,
	// 不进存储也不进 client bundle 的 source.subscriptions。
	KernelStale int `json:"-"`
}

// UnmarshalJSON 兼容旧 main 落盘的 nodeDnsAuto:false/true,换算成 511 的 nodeDnsManual。
// 511 存储/响应只有 nodeDnsManual(true 才写),请求输入才用 nodeDnsAuto。
func (rec *Record) UnmarshalJSON(data []byte) error {
	type plain Record
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return recordTypeError(err)
	}
	// 只有老数据才可能带 nodeDnsAuto;没有这个键时不必再全量解一遍记录(每条订阅省一次 JSON 解码)。
	if bytes.Contains(data, []byte(`"nodeDnsAuto"`)) {
		var legacy struct {
			NodeDNSAuto *bool `json:"nodeDnsAuto"`
		}
		if err := json.Unmarshal(data, &legacy); err != nil {
			return recordTypeError(err)
		}
		if legacy.NodeDNSAuto != nil && !out.NodeDNSManual && out.NodeDNS != nil && !*legacy.NodeDNSAuto {
			out.NodeDNSManual = true
		}
	}
	*rec = Record(out)
	return nil
}

// recordTypeError 给 Record 自定义反序列化里冒出的类型错误补上 subscriptions 前缀,
// 让备份导入接口能按字段路径识别「订阅 / 节点形状不对」(否则内部字段名只有 id / name)。
func recordTypeError(err error) error {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) && te.Field != "" && !strings.HasPrefix(te.Field, "subscriptions") {
		cp := *te
		cp.Field = "subscriptions." + te.Field
		return &cp
	}
	return err
}

// subsFile / nodesFile 是旧的落盘格式(main 早期版本)。
// 现在写的是官方格式:subscriptions 直接是数组,nodes 是扁平数组;
// 这两个类型保留下来只为了兼容读取老数据。
type subsFile struct {
	Subscriptions []Record `json:"subscriptions"`
}

type nodesFile struct {
	Nodes map[string][]sub.Node `json:"nodes"`
}

// flattenNodes 把「按订阅分组」的节点池摊平成官方格式:
// 每个节点带上自己的 subscriptionId,顺序按 recs 里的订阅顺序。
func flattenNodes(recs []Record, nodes map[string][]sub.Node, order []string) []sub.Node {
	out := make([]sub.Node, 0, len(nodes))
	seen := map[string]bool{}
	for _, r := range recs {
		seen[r.ID] = true
		for _, n := range nodes[r.ID] {
			n.SubscriptionID = r.ID
			out = append(out, n)
		}
	}
	// 订阅已被删掉但节点还留着的,也写出来,不丢数据
	ids := make([]string, 0, len(nodes))
	for _, id := range order {
		if !seen[id] {
			if _, ok := nodes[id]; ok {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	}
	rest := make([]string, 0, len(nodes))
	for id := range nodes {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	ids = append(ids, rest...)
	for _, id := range ids {
		for _, n := range nodes[id] {
			n.SubscriptionID = id
			out = append(out, n)
		}
	}
	return out
}

// Fetcher 抽象订阅拉取,测试里替换。
type Fetcher func(ctx context.Context, rawURL, userAgent string) (*sub.Fetched, error)

// Service 并发安全:写操作串行(含拉取),读不加服务层锁(store 自己有文件锁)。
type Service struct {
	st        store.Backend
	fetch     Fetcher
	now       func() time.Time
	mu        sync.Mutex
	nodeOrder []string // 节点池里订阅 id 的原出现顺序(删掉的订阅也要保序)

	login *loginState  // 登录来源的会话与账号缓存(见 login.go)
	log   *slog.Logger // 登录来源里「不影响主流程」的问题记在这里

	wmu  sync.Mutex    // 护 wake
	wake chan struct{} // 下一次写盘时关闭(见 revision.go)

	orderMu    sync.Mutex        // 护 nodeOrder(读列表与提交可能并发)
	guardMu    sync.Mutex        // 护 refreshGen / modSeq(见 refreshguard.go)
	refreshGen map[string]uint64 // 订阅 id → 最新刷新代际
	modSeq     map[string]uint64 // 订阅 id → 非刷新修改序号

	revMu       sync.Mutex // 护 revision 计数器状态(见 revision.go)
	revID       string
	revCount    uint64
	nodesCount  uint64
	recsDigest  string
	nodesDigest string
	revInit     bool
	vet         Vetter        // 内核节点校验;nil 表示不校验(测试/核心不可用)
	proxy       *ProxySupport // 订阅代理出口校验与临时代理;nil 表示未装配(测试/核心不可用)

	cacheMu      sync.Mutex
	previewCache *previewSnapshotCache
}

// NodeRejection 是内核校验不认的节点及原因。
type NodeRejection struct {
	Tag   string
	Error string
}

// Vetter 用 sing-box check 过滤内核不认的节点;unlocated 非空表示报错定位不到具体节点。
type Vetter func(ctx context.Context, nodes []sub.Node) (rejected []NodeRejection, unlocated string, err error)

// SetVetter 接上内核节点校验(启动装配时调用)。
func (s *Service) SetVetter(v Vetter) { s.mu.Lock(); s.vet = v; s.mu.Unlock() }

// vetApplied 过滤内核不认的节点并补进 skipped。对应上游 vetResolved:校验失败(核心不可用等)
// 只记日志、不误删节点;返回 dropped 供 preview/save/refresh 写回 skipped。
func (s *Service) vetApplied(ctx context.Context, ap *Applied) []sub.Skipped {
	if s.vet == nil || len(ap.Nodes) == 0 {
		return nil
	}
	rejected, unlocated, err := s.vet(ctx, ap.Nodes)
	if err != nil {
		s.log.Warn("内核检查节点没做成，先照常处理", "error", err)
		return nil
	}
	if unlocated != "" {
		s.log.Warn("内核检查节点时报错，认不出是哪个节点", "error", unlocated)
	}
	if len(rejected) == 0 {
		return nil
	}
	bad := map[string]string{}
	for _, r := range rejected {
		if r.Tag != "" {
			bad[r.Tag] = r.Error
		}
	}
	if len(bad) == 0 {
		return nil
	}
	kept := make([]sub.Node, 0, len(ap.Nodes))
	dropped := make([]sub.Skipped, 0, len(bad))
	for _, n := range ap.Nodes {
		if msg, isBad := bad[n.Tag]; isBad {
			name := n.OriginalTag
			if name == "" {
				name = n.Tag
			}
			if msg == "" {
				msg = "内核校验未通过"
			}
			dropped = append(dropped, sub.Skipped{Name: name, Type: n.Type, Reason: sub.ReasonInvalid, Detail: msg})
			continue
		}
		kept = append(kept, n)
	}
	ap.Nodes = kept
	prev := make([]PreviewEntry, 0, len(ap.Preview))
	for _, p := range ap.Preview {
		if _, isBad := bad[p.NewTag]; !isBad {
			prev = append(prev, p)
		}
	}
	ap.Preview = prev
	return dropped
}

// New 创建服务。fetch 为 nil 时用 sub.Fetch + 默认 HTTP 客户端。
func New(st *store.Store, fetch Fetcher) *Service {
	if fetch == nil {
		client := sub.NewClient()
		fetch = func(ctx context.Context, u, ua string) (*sub.Fetched, error) {
			proxyURL := ProxyURLFromContext(ctx)
			if proxyURL != nil && isLoopbackHost(u) {
				proxyURL = nil
			}
			fetched, err := sub.Fetch(ctx, clientWithProxy(client, proxyURL), u, ua)
			if err == nil || proxyURL != nil || isLoopbackHost(u) || !isTransportFetchError(err) {
				return fetched, err
			}
			// 526:直连 Go HTTP 传输失败(连接被重置/超时等)且本机面板代理在监听时,
			// 自动改走 127.0.0.1:7891 再试;仍失败再回退系统 curl。只在直连路径做,
			// 已显式配置代理出口的请求不改变用户的出口选择。
			fallback := localPanelProxyURL()
			if fallback != nil {
				fetched2, err2 := sub.Fetch(ctx, clientWithProxy(client, fallback), u, ua)
				if err2 == nil {
					return fetched2, nil
				}
				if !isTransportFetchError(err2) {
					return nil, err2
				}
				if fetched3, err3 := fetchWithCurl(ctx, u, ua, fallback); err3 == nil {
					return fetched3, nil
				}
			}
			if fetched4, err4 := fetchWithCurl(ctx, u, ua, nil); err4 == nil {
				return fetched4, nil
			}
			return nil, err
		}
	}
	return &Service{st: st, fetch: fetch, now: time.Now, login: newLoginState(), log: slog.Default()}
}

// Source 是订阅来源:urls 与 content 二选一(content 优先)。
type Source struct {
	URL        string
	URLs       []string
	URLEntries []URLEntry // 传了就以它为准(url / urls 忽略)
	Content    string
	UserAgent  string
	LoginID    string
	// DirectWebsite / DirectSubscription / DirectNodes / ProxyOutbound 是预览/拉取时的直连与代理出口设置。
	DirectWebsite      *bool
	DirectSubscription *bool
	DirectNodes        *bool
	ProxyOutbound      string
}

// URLEntry 是一条订阅链接和它的开关;停用的链接保留在列表里,但不拉取。
type URLEntry struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

type resolved struct {
	urls    []string   // 启用的链接(拉取用)
	entries []URLEntry // 全部链接(含停用)
	content string
	ua      string
	// loginID / account 只在登录来源有值:预览要把账号信息带给前端,保存要把它记进记录。
	loginID string
	account *Account
	// rates 是站点给的节点倍率表(name → 倍率),只有登录来源有值(user/server/fetch);
	// 拉下来的节点按原名对上它,面板在原名称后面显示「2×」。链接订阅没有这张表。
	rates map[string]*int64
	// usage 是登录来源账号接口给的用量;订阅响应头没带用量时用它兜底并随记录保存。
	usage *sub.Usage
	// 登录来源解析时带回的会话变化与降级告警:写入路径把它放进同一事务,
	// 只读预览路径由 finishReadResolved 处理。
	loginSess    *loginSession
	loginChanged bool
	loginPending bool
	warning      string
	// 直连开关与代理出口:预览/保存/刷新时按这份设置决定要不要经代理出口拉取。
	directWebsite      bool
	directSubscription bool
	directNodes        bool
	proxyOutbound      string
}

// resolveSource 把来源规整成能拉取的形态。只有 loginId 时走登录来源:凭据在服务端,
// 订阅地址由站点账号接口给出(见 login.go)。登录来源同时还带了地址 / 内容时按普通来源处理,
// 与上游 normalizeSource 的判断一致。
func (s *Service) resolveSource(ctx context.Context, src Source) (*resolved, error) {
	if src.LoginID != "" && src.URL == "" && len(src.URLs) == 0 && len(src.URLEntries) == 0 && strings.TrimSpace(src.Content) == "" {
		r, err := s.loginResolved(ctx, src.LoginID, settingsFromSource(src))
		if err != nil {
			return nil, err
		}
		r.setSettings(settingsFromSource(src))
		return r, nil
	}
	return normalizeSource(src)
}

func normalizeSource(s Source) (*resolved, error) {
	r := &resolved{ua: strings.TrimSpace(s.UserAgent)}
	r.setSettings(settingsFromSource(s))
	if len(r.ua) > 200 {
		return nil, bad("User-Agent 太长")
	}
	if strings.TrimSpace(s.Content) != "" {
		if len(s.Content) > MaxContent {
			return nil, bad("粘贴的内容过大(上限 %d MiB)", MaxContent>>20)
		}
		r.content = s.Content
		return r, nil
	}
	// 传了 urlEntries 就以它为准;否则 url 是 urls 里的第一条,两个都传时 url 排最前,都按「启用」处理。按字面去重
	list := s.URLEntries
	if len(list) == 0 {
		for _, u := range append([]string{s.URL}, s.URLs...) {
			list = append(list, URLEntry{URL: u, Enabled: true})
		}
	}
	seen := map[string]bool{}
	for _, e := range list {
		u := strings.TrimSpace(e.URL)
		if u == "" || seen[u] {
			continue
		}
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme == "" || pu.Hostname() == "" {
			return nil, bad("invalid url")
		}
		if pu.Scheme != "http" && pu.Scheme != "https" {
			return nil, bad("only http and https urls are supported")
		}
		seen[u] = true
		r.entries = append(r.entries, URLEntry{URL: u, Enabled: e.Enabled})
		if e.Enabled {
			r.urls = append(r.urls, u)
		}
	}
	if len(r.entries) == 0 {
		return nil, bad("url or content is required")
	}
	if len(r.entries) > MaxURLs {
		return nil, bad("订阅地址最多 %d 条", MaxURLs)
	}
	if len(r.urls) == 0 {
		return nil, bad("至少启用一条订阅链接")
	}
	return r, nil
}

// load 拉取 / 解析原始节点(改名之前)。
func (s *Service) load(ctx context.Context, r *resolved) (*sub.Result, *sub.Usage, error) {
	if r.content != "" {
		report(ctx, Progress{Stage: "parsing"})
		res, err := sub.Parse([]byte(r.content))
		if err == nil {
			attachRates(res, r.rates)
			if len(res.Nodes) == 0 {
				return nil, nil, bad("%s", describeEmpty(res))
			}
		}
		return res, nil, err
	}
	merged := &sub.Result{Nodes: []sub.Node{}, Skipped: []sub.Skipped{}}
	var usage *sub.Usage
	var formats []string
	total := len(r.urls)
	for i, u := range r.urls {
		report(ctx, Progress{Stage: "fetching", Host: hostOf(u), Total: total, Completed: i})
		f, res, err := s.fetchAndParse(ctx, u, r.ua)
		if err != nil {
			if len(r.urls) > 1 {
				return nil, nil, fmt.Errorf("第 %d 条订阅地址:%w", i+1, err)
			}
			return nil, nil, err
		}
		if usage == nil {
			usage = f.Usage
		}
		formats = appendUnique(formats, res.Format)
		merged.Nodes = append(merged.Nodes, res.Nodes...)
		merged.Skipped = append(merged.Skipped, res.Skipped...)
		for _, h := range res.DNSHints {
			merged.DNSHints = appendUnique(merged.DNSHints, h)
		}
		report(ctx, Progress{Stage: "fetching", Host: hostOf(u), Total: total, Completed: i + 1})
	}
	merged.Format = strings.Join(formats, "+")
	if len(merged.Nodes) == 0 {
		return nil, nil, fmt.Errorf("%w:%s", sub.ErrNoNodes, describeEmpty(merged))
	}
	report(ctx, Progress{Stage: "parsing"})
	attachRates(merged, r.rates)
	return merged, usage, nil
}

// describeEmpty 把「一个节点都没有」的原因按协议 + 原因分组,对应上游 526
// configapi.DescribeEmptyResult。
func describeEmpty(res *sub.Result) string {
	if res == nil || res.Format == "" || res.Format == "unknown" {
		return sub.ErrUnrecognized.Error()
	}
	format := res.Format
	if len(res.Skipped) == 0 {
		return fmt.Sprintf("订阅解析成功（%s 格式）,但里面一个节点都没有。", format)
	}
	counts := map[string]int{}
	order := []string{}
	for _, s := range res.Skipped {
		name := s.Type
		if name == "" {
			name = "认不出的行"
		}
		label := name + "（" + skipReasonLabel(s) + "）"
		if counts[label] == 0 {
			order = append(order, label)
		}
		counts[label]++
	}
	parts := make([]string, 0, len(order))
	for _, label := range order {
		parts = append(parts, fmt.Sprintf("%d 个 %s", counts[label], label))
	}
	return fmt.Sprintf("订阅解析成功（%s 格式）,但节点都用不了:%s。", format, strings.Join(parts, "、"))
}

func skipReasonLabel(s sub.Skipped) string {
	switch s.Reason {
	case "unsupported-transport":
		d := strings.TrimPrefix(s.Detail, "unsupported transport: ")
		return strings.ToUpper(d) + " 传输,内核没有这种传输"
	case "unsupported-plugin":
		return s.Detail + " 插件不支持"
	case "invalid":
		return "链接或字段写法不对"
	default:
		return "不支持这种协议"
	}
}

// fetchAndParse 拉一份订阅并解析。用户没指定 UA 时按上游的 UA 列表依次尝试:
// HTTP 非 2xx(429 立即停)或解析出零个节点就换下一个,传输层错误直接停
// (不再拿同一地址反复超时)。全部失败时按 526 口径选最终诊断:
// 最佳非空正文空解析结果 → 结构性/传输错误 → HTTP 状态聚合 → 最佳空正文结果。
func (s *Service) fetchAndParse(ctx context.Context, rawURL, ua string) (*sub.Fetched, *sub.Result, error) {
	uas := []string{ua}
	if strings.TrimSpace(ua) == "" {
		uas = sub.SubscriptionUserAgents
	}
	var statuses []int
	tried := map[string]bool{}
	var best *emptyDiagnostic
	var structErr, transportErr error
	recordEmpty := func(res *sub.Result, origin error, body []byte) {
		bodyEmpty := strings.TrimSpace(string(body)) == ""
		format, skipped := "", 0
		if res != nil {
			format, skipped = res.Format, len(res.Skipped)
		}
		rank := parsedDiagnosticRank(format, skipped, bodyEmpty)
		if best == nil || rank > best.rank {
			best = &emptyDiagnostic{result: res, origin: origin, bodyEmpty: bodyEmpty, rank: rank}
		}
	}
	for _, a := range uas {
		var f *sub.Fetched
		var err error
		// 526: 非 429 的 HTTP 拒绝会拿同一 UA 再试一次;429 立即停。
		for attempt := 0; attempt < 2; attempt++ {
			f, err = s.fetch(ctx, rawURL, a)
			if err == nil {
				break
			}
			if code, ok := fetchErrorStatus(err); ok && code != 429 && attempt == 0 {
				continue
			}
			break
		}
		if err != nil {
			if code, ok := fetchErrorStatus(err); ok {
				tried[a] = true
				if code > 0 {
					statuses = append(statuses, code)
				}
				if code == 429 {
					break
				}
				continue
			}
			transportErr = err
			break
		}
		if f == nil {
			transportErr = errors.New("订阅服务器返回空响应")
			break
		}
		res, err := sub.Parse(f.Body)
		if err == nil && len(res.Nodes) > 0 {
			return f, res, nil
		}
		if err == nil {
			recordEmpty(res, nil, f.Body)
			continue
		}
		if errors.Is(err, sub.ErrEmpty) || errors.Is(err, sub.ErrUnrecognized) {
			recordEmpty(nil, err, f.Body)
			continue
		}
		if structErr == nil {
			structErr = err
		}
	}
	if best != nil && !best.bodyEmpty {
		return nil, nil, best.failure()
	}
	if structErr != nil {
		return nil, nil, structErr
	}
	if transportErr != nil {
		return nil, nil, transportErr
	}
	if len(statuses) > 0 {
		return nil, nil, &sub.FetchError{Msg: describeRejection(statuses, len(tried))}
	}
	if best != nil {
		return nil, nil, best.failure()
	}
	if len(tried) > 0 {
		return nil, nil, &sub.FetchError{Msg: describeRejection(nil, len(tried))}
	}
	return nil, nil, sub.ErrNoNodes
}

// attachRates 把站点的节点倍率按原名挂到节点上(上游 MS 里 `rates.get(originalTag || tag)`
// 那一步)。没这张表(链接订阅)或表里没有这个原名时不动,节点上留空,面板也就不显示「×」。
func attachRates(res *sub.Result, rates map[string]*int64) {
	if res == nil || len(rates) == 0 {
		return
	}
	for i := range res.Nodes {
		n := &res.Nodes[i]
		key := n.OriginalTag
		if key == "" {
			key = n.Tag
		}
		if r, ok := rates[key]; ok {
			n.Rate = r
		}
	}
}

func containsString(a []string, v string) bool {
	for _, e := range a {
		if e == v {
			return true
		}
	}
	return false
}

func appendUnique(a []string, v string) []string {
	for _, e := range a {
		if e == v {
			return a
		}
	}
	return append(a, v)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- 读 ----

// loadAll 读订阅与节点池。格式同时兼容两种:
//   - 官方:openbox/subscriptions 是裸数组,openbox/nodes 是扁平数组(节点自带 subscriptionId);
//   - main 旧版:{"subscriptions":[...]} 与 {"nodes":{"<id>":[...]}}。
//
// 写回去一律用官方格式,这样官方面板也能读到同一份数据。
func (s *Service) loadAll() ([]Record, map[string][]sub.Node, error) {
	return s.loadAllWith(s.st)
}

func (s *Service) loadAllWith(st store.Backend) ([]Record, map[string][]sub.Node, error) {
	recs, err := s.loadSubsWith(st)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := s.loadNodesWith(st)
	if err != nil {
		return nil, nil, err
	}
	return recs, nodes, nil
}

type subscriptionsWire []Record

// UnmarshalJSON 直接解成 []Record:官方是裸数组,旧版是 {"subscriptions":[...]}。
// 之前先解成 any 再 Marshal 回字节再 Unmarshal,一次读请求要做两遍全量 JSON。
func (w *subscriptionsWire) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if bytes.Equal(b, []byte("null")) {
		*w = nil
		return nil
	}
	if len(b) == 0 {
		return fmt.Errorf("订阅数据格式不对: 空内容")
	}
	switch b[0] {
	case '[':
		var out []Record
		if err := json.Unmarshal(b, &out); err != nil {
			return err
		}
		backfillUsageAt(out)
		*w = out
		return nil
	case '{':
		var obj struct {
			Subscriptions []Record `json:"subscriptions"`
		}
		if err := json.Unmarshal(b, &obj); err != nil {
			return err
		}
		backfillUsageAt(obj.Subscriptions)
		*w = obj.Subscriptions
		return nil
	default:
		return fmt.Errorf("订阅数据格式不对: 顶层的格式既不是数组也不是对象")
	}
}

func (s *Service) loadSubsWith(st store.Backend) ([]Record, error) {
	var recs subscriptionsWire
	if _, err := st.Load(fileSubs, &recs); err != nil {
		return nil, err
	}
	if recs == nil {
		return nil, nil
	}
	return []Record(recs), nil
}

// backfillUsageAt 给老记录补 usage.at:511 的用量时间与记录最近更新时间同源(462 的 pb(a, now)),
// 旧数据落盘时少了这个字段,读到后按 UpdatedAt 回填(下次保存即持久化)。
func backfillUsageAt(recs []Record) {
	for i := range recs {
		if recs[i].Usage != nil && recs[i].Usage.At == 0 {
			recs[i].Usage.At = recs[i].UpdatedAt
		}
	}
}

type nodesWire struct {
	flat     []sub.Node
	grouped  map[string][]sub.Node
	isFlat   bool
	isObject bool
}

// UnmarshalJSON 直接解成节点:官方是扁平数组,旧版是 {"nodes":{...}}。
func (w *nodesWire) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	switch b[0] {
	case '[':
		if err := json.Unmarshal(b, &w.flat); err != nil {
			return err
		}
		w.isFlat = true
		return nil
	case '{':
		var obj struct {
			Nodes map[string][]sub.Node `json:"nodes"`
		}
		if err := json.Unmarshal(b, &obj); err != nil {
			return err
		}
		w.grouped = obj.Nodes
		w.isObject = true
		return nil
	default:
		return fmt.Errorf("节点数据格式不对: 顶层的格式既不是数组也不是对象")
	}
}

func (s *Service) loadNodesWith(st store.Backend) (map[string][]sub.Node, error) {
	var wire nodesWire
	if _, err := st.Load(fileNodes, &wire); err != nil {
		return nil, err
	}
	out := map[string][]sub.Node{}
	if wire.isFlat {
		// 官方:扁平数组,按 subscriptionId 分组
		s.orderMu.Lock()
		for _, n := range wire.flat {
			id := n.SubscriptionID
			if id != "" && !containsString(s.nodeOrder, id) {
				s.nodeOrder = append(s.nodeOrder, id)
			}
			// 内存里按订阅分组存放,归属由 map 的 key 表达;
			// 清掉字段再比较,才不会被「读进来有、刚解析出的没有」误判成有变化。
			n.SubscriptionID = ""
			out[id] = append(out[id], n)
		}
		s.orderMu.Unlock()
		return out, nil
	}
	if wire.isObject {
		if wire.grouped != nil {
			return wire.grouped, nil
		}
		return out, nil
	}
	return out, nil
}

// List 返回全部订阅(按用户排序),不含节点。
func (s *Service) List(ctx context.Context) ([]Record, error) {
	// 列表不返回节点,只读订阅记录即可;loadAll 会顺带反序列化整个节点池,概览每次刷新都白读一遍。
	recs, err := s.loadSubsWith(s.st)
	if err != nil {
		return nil, err
	}
	if recs == nil {
		recs = []Record{}
	}
	// 526:列表里的 account.hasSavedPassword 按当前是否真有加密保存的密码现算;
	// Login / Preview 的 account 不带这个字段,存储里的账号信息也不落这个字段。
	for i := range recs {
		id := recs[i].loginIDOf()
		if id == "" || recs[i].Account == nil {
			continue
		}
		cp := make(map[string]any, len(recs[i].Account)+1)
		for k, v := range recs[i].Account {
			cp[k] = v
		}
		if saved, n := s.savedLoginPasswordInfo(id); saved {
			cp["hasSavedPassword"] = true
			if n > 0 {
				cp["savedPasswordLength"] = n
			} else {
				delete(cp, "savedPasswordLength")
			}
		} else {
			delete(cp, "hasSavedPassword")
			delete(cp, "savedPasswordLength")
		}
		recs[i].Account = cp
	}
	return recs, nil
}

// NodeNamesFor 用调用方已经读到的订阅记录只加载节点池,避免列表接口重复反序列化订阅。
func (s *Service) NodeNamesFor(ctx context.Context, recs []Record) (map[string][]string, error) {
	nodes, err := s.loadNodesWith(s.st)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(recs))
	for _, r := range recs {
		names := make([]string, 0, len(nodes[r.ID]))
		for _, n := range nodes[r.ID] {
			names = append(names, n.Tag)
		}
		out[r.ID] = names
	}
	return out, nil
}

// NodeNamesBySubscription 返回每条订阅的节点名列表(用于算「有多少节点还没进内核」)。
// 与 PoolNodes 不同:这里不筛启用状态,调用方自己决定要不要用到某条订阅。
func (s *Service) NodeNamesBySubscription(ctx context.Context) (map[string][]string, error) {
	recs, nodes, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(recs))
	for _, r := range recs {
		names := make([]string, 0, len(nodes[r.ID]))
		for _, n := range nodes[r.ID] {
			names = append(names, n.Tag)
		}
		out[r.ID] = names
	}
	return out, nil
}

// PoolNodes 按订阅顺序返回已启用订阅的节点池(给配置生成用)。
func (s *Service) PoolNodes(ctx context.Context) ([]sub.Node, error) {
	recs, nodes, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	active := s.activePoolNodes(recs, nodes)
	out := make([]sub.Node, 0, len(active))
	for _, cn := range active {
		out = append(out, cn.Node)
	}
	return out, nil
}

// CatalogNode 是节点池里的一个节点和它所属的订阅(给节点组的成员选择器用)。
type CatalogNode struct {
	SubscriptionID   string
	SubscriptionName string
	BandwidthCheck   bool
	Node             sub.Node
}

// activePoolNodes 返回当前活跃节点池,对齐上游 526 kernel.ActiveNodes 的边界:
//   - 跳过 subscriptionId 缺失/空串的节点(空 id 在 loadNodesWith 里归到 "" 分组);
//   - 跳过停用订阅的节点;
//   - 保留 subscriptionId 非空但已找不到对应订阅记录的孤立节点(不丢数据);
//   - 顺序按订阅记录顺序,其后按孤立订阅原出现顺序(nodeOrder)与剩余 id 排序。
func (s *Service) activePoolNodes(recs []Record, nodes map[string][]sub.Node) []CatalogNode {
	recByID := make(map[string]*Record, len(recs))
	disabled := make(map[string]bool, len(recs))
	for i := range recs {
		r := &recs[i]
		if r.ID == "" {
			continue
		}
		if _, ok := recByID[r.ID]; !ok {
			recByID[r.ID] = r
		}
		if !r.Enabled {
			disabled[r.ID] = true
		}
	}
	out := []CatalogNode{}
	seen := map[string]bool{}
	add := func(id string, rec *Record) {
		if id == "" || seen[id] || disabled[id] {
			return
		}
		seen[id] = true
		for _, n := range nodes[id] {
			cn := CatalogNode{SubscriptionID: id, Node: n}
			if rec != nil {
				cn.SubscriptionName, cn.BandwidthCheck = rec.Name, rec.BandwidthCheck
			}
			out = append(out, cn)
		}
	}
	for i := range recs {
		r := &recs[i]
		if r.ID == "" {
			continue
		}
		if !r.Enabled {
			seen[r.ID] = true
			continue
		}
		add(r.ID, r)
	}
	s.orderMu.Lock()
	order := append([]string(nil), s.nodeOrder...)
	s.orderMu.Unlock()
	for _, id := range order {
		if id == "" {
			continue
		}
		if _, isRec := recByID[id]; isRec {
			continue
		}
		add(id, nil)
	}
	rest := make([]string, 0, len(nodes))
	for id := range nodes {
		if id == "" || seen[id] {
			continue
		}
		if _, isRec := recByID[id]; isRec {
			continue
		}
		rest = append(rest, id)
	}
	sort.Strings(rest)
	for _, id := range rest {
		add(id, nil)
	}
	return out
}

// Catalog 返回全部订阅(含停用的)和活跃节点池(启用订阅 + 孤立节点),按订阅顺序。
func (s *Service) Catalog(ctx context.Context) ([]Record, []CatalogNode, error) {
	return s.catalogWith(s.st)
}

// CatalogTx 是事务版 Catalog:能看到本事务里 RestoreTx 刚写入的订阅与节点。
func (s *Service) CatalogTx(ctx context.Context, tx *store.Tx) ([]Record, []CatalogNode, error) {
	return s.catalogWith(tx)
}

func (s *Service) catalogWith(st store.Backend) ([]Record, []CatalogNode, error) {
	recs, nodes, err := s.loadAllWith(st)
	if err != nil {
		return nil, nil, err
	}
	if recs == nil {
		recs = []Record{}
	}
	return recs, s.activePoolNodes(recs, nodes), nil
}

func takenTags(recs []Record, nodes map[string][]sub.Node, exceptID string) map[string]bool {
	t := map[string]bool{}
	inRec := make(map[string]bool, len(recs))
	for _, r := range recs {
		inRec[r.ID] = true
		if r.ID == exceptID {
			continue
		}
		for _, n := range nodes[r.ID] {
			t[n.Tag] = true
		}
	}
	for id, ns := range nodes {
		if inRec[id] {
			continue
		}
		for _, n := range ns {
			t[n.Tag] = true
		}
	}
	return t
}

// ---- 预览 ----

// NodeSummary 对应前端 OpenboxNodeSummary。
type NodeSummary struct {
	Tag         string `json:"tag"`
	OriginalTag string `json:"originalTag"`
	Type        string `json:"type"`
	Server      string `json:"server"`
	RegionCode  string `json:"regionCode"`
	// Rate 是机场给的节点倍率(登录来源才有,见 attachRates);面板在原名称后面显示「2×」。
	Rate *int64 `json:"rate,omitempty"`
}

// Preview 对应前端 OpenboxSubscriptionPreview。
type Preview struct {
	Format   string           `json:"format"`
	Nodes    []NodeSummary    `json:"nodes"`
	Skipped  []sub.Skipped    `json:"skipped"`
	Excluded []map[string]any `json:"excluded"`
	Disabled []map[string]any `json:"disabled"`
	Preview  []PreviewEntry   `json:"preview"`
	Groups   []map[string]any `json:"groups"`
	Usage    *sub.Usage       `json:"usage"`
	// Account 只在登录来源有值(前端 OpenboxSubscriptionPreview.account)。
	Account *Account `json:"account,omitempty"`
	// DetectedNodeDNS 是订阅原文 dns 段里读到的、可以拿来解析节点域名的地址(上游 v0.1.500
	// 的 detectedNodeDns)。面板拿它预填「订阅 DNS 解析」,用户没动过时才用;原文没有 dns 段
	// (链接订阅)时为空。字段名对齐上游,但这里的值是「读出来的」,不是联网探测的。
	DetectedNodeDNS map[string]any `json:"detectedNodeDns,omitempty"`
	// Warning 是登录来源降级刷新等不改结果但需要提示的信息(526 降级文案)。
	Warning string `json:"warning,omitempty"`
	// PreviewToken 是预览快照的一次性复用凭证(上游 512):保存 / 再次预览同来源同设置时带上，
	// 后端命中快照就不再拉一次订阅；不落盘，也不出现在订阅列表里。
	PreviewToken string `json:"previewToken,omitempty"`
}

func names(list []string) []map[string]any {
	out := []map[string]any{}
	for _, n := range list {
		out = append(out, map[string]any{"name": n})
	}
	return out
}

func summaries(nodes []sub.Node) []NodeSummary {
	out := make([]NodeSummary, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, NodeSummary{
			Tag: n.Tag, OriginalTag: n.OriginalTag, Type: n.Type, Server: n.Server,
			RegionCode: n.RegionCode, Rate: n.Rate,
		})
	}
	return out
}

// Preview 不落盘:拉取 → 解析 → 改名过滤。**不跟已有订阅的节点比名字**:上游预览(462
// engine/rename.mjs 的 previewRename)压根不传 taken,界面上「新名称」就是规则算出来的原名 /
// 模板名。main 早先拿全库节点名当占用,「修改订阅」里每个名字都会变成「名字 2」——那是保存时
// 的规则,不该显示在这里。真正的重名处理仍在保存路径(apply 的 taken)。
func (s *Service) Preview(ctx context.Context, src Source, name string, rename map[string]any) (*Preview, error) {
	return s.PreviewWithToken(ctx, src, name, rename, "")
}

// PreviewWithToken 是带预览快照 token 的 Preview(上游 512):来源、直连/代理出口、启用前缀时
// 的名称与改名规则都没变时直接复用快照，不再拉一次订阅；token 无效时照常拉取并签发新 token。
func (s *Service) PreviewWithToken(ctx context.Context, src Source, name string, rename map[string]any, previewToken string) (*Preview, error) {
	st := settingsFromSource(src)
	hasWebsite, hasURL := sourceHasWebsite(src), sourceHasURL(src)
	proxyName, err := s.validateProxyConfig(ctx, st, hasWebsite, hasURL)
	if err != nil {
		return nil, err
	}
	st.proxyOutbound = proxyName
	src.ProxyOutbound = proxyName
	fp := s.previewFingerprint(ctx, src)
	if snap := s.peekPreviewSnapshot(fp, previewToken); snap != nil {
		r := cloneResolved(snap.resolved)
		r.setSettings(st)
		pv, err := s.previewFromResult(ctx, r, snap.result, snap.usage, name, rename)
		if err != nil {
			return nil, err
		}
		if pv.Warning == "" && r.warning == "" {
			pv.PreviewToken = s.cachePreviewSnapshot(fp, r, snap.result, snap.usage)
		}
		return pv, nil
	}
	pctx, cleanup, err := s.openProxy(ctx, st, hasWebsite, hasURL, "")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	ctx = pctx
	if src.LoginID != "" {
		report(ctx, Progress{Stage: "login", Host: hostOf(src.URL)})
	}
	r, err := s.resolveSource(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := s.finishReadResolved(ctx, r); err != nil {
		return nil, err
	}
	pv, res, usage, err := s.previewResolved(ctx, r, name, rename)
	if err != nil {
		return nil, err
	}
	if pv.Warning == "" && r.warning == "" {
		pv.PreviewToken = s.cachePreviewSnapshot(fp, r, res, usage)
	}
	return pv, nil
}

// previewResolved 是 Preview 的内核:来源已经解析好时直接用它(登录成功后紧接着的那次预览
// 就是这么来的,省掉一次重复的账号接口调用,也能把倍率表一起带上)。同时返回原始解析结果与
// 用量，供预览快照缓存后续复用时跳过拉取。
func (s *Service) previewResolved(ctx context.Context, r *resolved, name string, rename map[string]any) (*Preview, *sub.Result, *sub.Usage, error) {
	res, usage, err := s.load(ctx, r)
	if err != nil {
		return nil, nil, nil, err
	}
	pv, err := s.previewFromResult(ctx, r, res, usage, name, rename)
	return pv, res, usage, err
}

func (s *Service) previewFromResult(ctx context.Context, r *resolved, res *sub.Result, usage *sub.Usage, name string, rename map[string]any) (*Preview, error) {
	if usage == nil && r.usage != nil {
		usage = cloneUsage(r.usage)
	}
	ap := apply(res.Nodes, parseRenameOpts(rename), name, nil)
	report(ctx, Progress{Stage: "vetting", Nodes: len(ap.Nodes)})
	dropped := s.vetApplied(ctx, &ap)
	skipped := append(nonNilSkipped(res.Skipped), dropped...)
	if len(ap.Nodes) == 0 && len(dropped) > 0 {
		rc := *res
		rc.Skipped = skipped
		return nil, bad("%s", describeEmpty(&rc))
	}
	return &Preview{
		Format: res.Format, Nodes: summaries(ap.Nodes), Skipped: skipped,
		Excluded: names(ap.Excluded), Disabled: names(ap.Disabled), Preview: ap.Preview,
		Groups: groupNodesByRegion(ap.Nodes, ""), Usage: usage, Account: r.account,
		DetectedNodeDNS: DetectNodeDNS(res.DNSHints), Warning: r.warning,
	}, nil
}

// PreviewNodes 做与 Preview 相同的拉取、解析、改名过滤,但返回完整的节点(给测速用,不落盘)。
func (s *Service) PreviewNodes(ctx context.Context, src Source, name string, rename map[string]any) ([]sub.Node, error) {
	pctx, cleanup, proxyName, err := s.prepareSourceProxy(ctx, src)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	ctx = pctx
	src.ProxyOutbound = proxyName
	r, err := s.resolveSource(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := s.finishReadResolved(ctx, r); err != nil {
		return nil, err
	}
	res, _, err := s.load(ctx, r)
	if err != nil {
		return nil, err
	}
	// 与预览同一个口径:不比已有节点名(上游预览也不比),且同样做内核校验过滤。
	ap := apply(res.Nodes, parseRenameOpts(rename), name, nil)
	dropped := s.vetApplied(ctx, &ap)
	if len(ap.Nodes) == 0 && len(dropped) > 0 {
		rc := *res
		rc.Skipped = append(nonNilSkipped(res.Skipped), dropped...)
		return nil, bad("%s", describeEmpty(&rc))
	}
	return ap.Nodes, nil
}

func nonNilSkipped(s []sub.Skipped) []sub.Skipped {
	if s == nil {
		return []sub.Skipped{}
	}
	return s
}

// ---- 写 ----

// SaveResult 对应前端 OpenboxSubscriptionSaveResult。
type SaveResult struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	NodeCount  int           `json:"nodeCount"`
	Skipped    []sub.Skipped `json:"skipped"`
	Changed    bool          `json:"changed"`
	Degraded   bool          `json:"degraded,omitempty"`
	FailedURLs []FailedURL   `json:"failedUrls,omitempty"`
	Warning    string        `json:"warning,omitempty"`
}

type FailedURL struct {
	URL   string `json:"url"`
	Error string `json:"error"`
}

// Input 是新增 / 修改的字段;指针和 nil 表示「没传」(PATCH 只改传了的)。
type Input struct {
	Name       *string
	Source     *Source // 传了 url / urls / content 之一才非 nil
	UserAgent  *string
	Rename     map[string]any // nil = 没传
	AutoUpdate map[string]any
	AutoSet    bool
	NodeDNS    map[string]any
	NodeDNSSet bool
	// NodeDNSAuto 只有和 nodeDns 一起传才有意义:true 表示前端填的是预览时的检测值,
	// 后端存成「下次还能被覆盖」。没传 = 手填。
	NodeDNSAuto    *bool
	Enabled        *bool
	BandwidthCheck *bool // nil = 没传
	// DirectWebsite / DirectSubscription / DirectNodes:nil = 没传;传 true 存成 nil(默认就是开)
	DirectWebsite      *bool
	DirectSubscription *bool
	DirectNodes        *bool
	// ProxyOutbound:nil = 没传;空串 = 清除;非空 = 指定代理出口。
	ProxyOutbound *string
	// PreviewToken 是预览响应带回的快照凭证;只在创建 / 更新时用于复用预览结果，不落盘。
	PreviewToken string
}

func validateName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" {
		return "", bad("name is required")
	}
	if len([]rune(n)) > MaxNameLen {
		return "", bad("订阅名称最多 %d 个字", MaxNameLen)
	}
	return n, nil
}

func validateRename(m map[string]any) error {
	for _, k := range []string{"excludeKeywords", "disabled", "featureKeywords"} {
		if a, ok := m[k].([]any); ok && len(a) > maxKeywords*10 {
			return bad("renameOptions.%s 条目过多", k)
		}
	}
	if a, ok := m["regionDict"].([]any); ok {
		if len(a) > maxKeywords {
			return bad("地区关键词最多 %d 行", maxKeywords)
		}
		for _, e := range a {
			if em, ok := e.(map[string]any); ok {
				if kws, ok := em["keywords"].([]any); ok && len(kws) > maxKeywords*10 {
					return bad("renameOptions.regionDict 条目过多")
				}
			}
		}
	}
	if a, ok := m["excludeKeywords"].([]any); ok && len(a) > maxKeywords {
		return bad("过滤关键词最多 %d 条", maxKeywords)
	}
	return nil
}

func validateAutoUpdate(m map[string]any) error {
	if m == nil {
		return nil
	}
	normalizeAutoUpdate(m)
	if _, ok := m["enabled"].(bool); !ok {
		return bad("autoUpdate.enabled 必须是布尔值")
	}
	if mode, _ := m["mode"].(string); mode == "hours" {
		return nil
	}
	return nil
}

// normalizeAutoUpdate 把越界/缺失的计划值裁剪成 462 的合法范围:
// hours 缺省 6、1~23;days 缺省 1、1~30;hour 缺省 0、0~23。
func normalizeAutoUpdate(m map[string]any) {
	if on, ok := m["enabled"].(bool); ok && !on {
		return
	}
	clamp := func(v any, lo, hi, def int) int {
		f, ok := v.(float64)
		if !ok {
			return def
		}
		n := int(f + 0.5)
		if n < lo {
			return lo
		}
		if n > hi {
			return hi
		}
		return n
	}
	if mode, _ := m["mode"].(string); mode == "hours" {
		m["hours"] = float64(clamp(m["hours"], 1, 23, 6))
		delete(m, "days")
		delete(m, "hour")
		return
	}
	m["days"] = float64(clamp(m["days"], 1, 30, 1))
	m["hour"] = float64(clamp(m["hour"], 0, 23, 0))
	delete(m, "mode")
}

// ValidateNodeDNS 校验一份订阅的节点 DNS({url, bootstrap}),给别的包(装配 Mihomo 配置)复用同一套规则。
func ValidateNodeDNS(m map[string]any) error { return validateNodeDNS(m) }

// nodeDNSManualAfterSet 计算 511 的 nodeDnsManual:
//   - 输入带 nodeDnsAuto:true -> 自动填,manual=false;
//   - 输入带 nodeDnsAuto:false -> 手填,manual=true;
//   - 没带 nodeDnsAuto:有 nodeDns 值 -> 手填 true;nodeDns 为 null(清空) -> 保持原值
//     (511 实测:旧 manual=true 清空后仍 true,旧 false 新建清空仍 false)。
func nodeDNSManualAfterSet(in Input, current bool) bool {
	if in.NodeDNSAuto != nil {
		return !*in.NodeDNSAuto
	}
	if in.NodeDNS != nil {
		return true
	}
	return current
}

func validateNodeDNS(m map[string]any) error {
	if m == nil {
		return nil
	}
	// 面板存的是 {url, bootstrap},url 写成 https:// tls:// tcp:// udp:// 之一;
	// 官方写法 {protocol, server, port, bootstrap} 也认(导入官方备份时会遇到)。
	raw, _ := m["url"].(string)
	addr := strings.TrimSpace(raw)
	bootstrap, _ := m["bootstrap"].(string)
	bootstrap = strings.TrimSpace(bootstrap)
	if addr == "" {
		server, _ := m["server"].(string)
		if server = strings.TrimSpace(server); server != "" {
			proto, _ := m["protocol"].(string)
			proto = strings.ToLower(strings.TrimSpace(proto))
			if proto == "" {
				proto = "https"
			}
			if strings.Contains(server, "://") {
				addr = server
			} else if proto == "tls" {
				addr = "tls://" + bracketIPv6(server)
				if port, ok := m["port"].(float64); ok && port == float64(int(port)) && port >= 1 && port <= 65535 {
					addr += ":" + strconv.Itoa(int(port))
				}
			} else {
				addr = "https://" + bracketIPv6(server)
			}
		}
	}
	if addr == "" {
		return bad("节点 DNS 地址必须是 https:// tls:// tcp:// 或 udp:// 开头的地址")
	}
	if len(addr) > 2048 {
		return bad("节点 DNS 地址太长")
	}
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "tls" && u.Scheme != "tcp" && u.Scheme != "udp") {
		return bad("节点 DNS 地址必须是 https:// tls:// tcp:// 或 udp:// 开头的地址")
	}
	if port := u.Port(); port != "" {
		if n, perr := strconv.Atoi(port); perr != nil || n < 1 || n > 65535 {
			return bad("节点 DNS 地址的端口只能是 1~65535")
		}
	}
	if net.ParseIP(u.Hostname()) != nil {
		return nil
	}
	if u.Scheme == "udp" || u.Scheme == "tcp" {
		return bad("节点 DNS 的 udp / tcp 地址只能是 IP")
	}
	if net.ParseIP(bootstrap) == nil {
		return bad("DoH / DoT 地址里是域名时,必须填写用来解析它的 DNS(IP)")
	}
	return nil
}

func bracketIPv6(h string) string {
	if ip := net.ParseIP(h); ip != nil && strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

func shareCurlError(raw string, err error) string {
	msg := err.Error()
	host, port := raw, "80"
	if u, e := url.Parse(raw); e == nil && u.Hostname() != "" {
		host = u.Hostname()
		if p := u.Port(); p != "" {
			port = p
		} else if u.Scheme == "https" {
			port = "443"
		}
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "拒绝连接") || strings.Contains(low, "connection refused"):
		return "curl: (7) Failed to connect to " + host + " port " + port + " after 0 ms: Error"
	case strings.Contains(msg, "超时") || strings.Contains(low, "timeout") || strings.Contains(low, "timed out"):
		return "curl: (28) Operation timed out after 14002 milliseconds with 0 bytes received"
	default:
		return msg
	}
}

func shareFetchError(raw string, err error) string {
	msg := err.Error()
	host := raw
	if u, e := url.Parse(raw); e == nil && u.Host != "" {
		host = u.Host
		if u.Port() == "" {
			if u.Scheme == "https" {
				host += ":443"
			} else {
				host += ":80"
			}
		}
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "拒绝连接") || strings.Contains(low, "connection refused"):
		return `failed to fetch subscription: Get "[已隐藏]": dial tcp ` + host + `: connect: connection refused`
	case strings.Contains(msg, "超时") || strings.Contains(low, "timeout") || strings.Contains(low, "timed out"):
		return `failed to fetch subscription: Get "[已隐藏]": context deadline exceeded`
	default:
		return `failed to fetch subscription: Get "[已隐藏]": ` + msg
	}
}

// Create 新增订阅:拉取并解析成功才保存(拉不下来时按 511 留 0 节点占位记录)。
// ValidateCreateSource 供接口层按 511 的创建顺序先校验 name 与来源 URL/内容(在 renameOptions/autoUpdate/nodeDns 之前)。
func ValidateCreateSource(name *string, src Source) error {
	if name == nil {
		return bad("name is required")
	}
	if _, err := validateName(*name); err != nil {
		return err
	}
	if src.LoginID == "" {
		if _, err := normalizeSource(src); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Create(ctx context.Context, in Input) (*SaveResult, error) {
	if in.Source == nil {
		return nil, bad("url or content is required")
	}
	src := *in.Source
	if in.UserAgent != nil {
		src.UserAgent = *in.UserAgent
	}
	if in.DirectWebsite != nil {
		src.DirectWebsite = in.DirectWebsite
	}
	if in.DirectSubscription != nil {
		src.DirectSubscription = in.DirectSubscription
	}
	if in.DirectNodes != nil {
		src.DirectNodes = in.DirectNodes
	}
	if in.ProxyOutbound != nil {
		src.ProxyOutbound = *in.ProxyOutbound
	}
	if in.Name == nil {
		return nil, bad("name is required")
	}
	name, err := validateName(*in.Name)
	if err != nil {
		return nil, err
	}
	if src.LoginID == "" {
		if _, err := normalizeSource(src); err != nil {
			return nil, err
		}
	}
	st := settingsFromSource(src)
	hasWebsite, hasURL := sourceHasWebsite(src), sourceHasURL(src)
	proxyName, verr := s.validateProxyConfig(ctx, st, hasWebsite, hasURL)
	if verr != nil {
		return nil, verr
	}
	st.proxyOutbound = proxyName
	src.ProxyOutbound = proxyName
	fp := s.previewFingerprint(ctx, src)
	snap := s.peekPreviewSnapshot(fp, in.PreviewToken)
	var r *resolved
	if snap != nil {
		r = cloneResolved(snap.resolved)
		r.setSettings(st)
	} else {
		pctx, cleanup, perr := s.openProxy(ctx, st, hasWebsite, hasURL, "")
		if perr != nil {
			return nil, perr
		}
		defer cleanup()
		ctx = pctx
		if src.LoginID != "" {
			report(ctx, Progress{Stage: "login", Host: hostOf(src.URL)})
		}
		r, err = s.resolveSource(ctx, src)
		if err != nil {
			return nil, err
		}
	}
	if err := validateRename(in.Rename); err != nil {
		return nil, err
	}
	if err := validateAutoUpdate(in.AutoUpdate); err != nil {
		return nil, err
	}
	if err := validateNodeDNS(in.NodeDNS); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	reused := snap != nil
	var res *sub.Result
	var usage *sub.Usage
	if reused {
		res = cloneSubResult(snap.result)
		usage = cloneUsage(snap.usage)
	} else {
		res, usage, err = s.load(ctx, r)
	}
	if err != nil {
		if r.content != "" || len(r.urls) == 0 {
			return nil, err
		}
		recs, nodes, lerr := s.loadAll()
		if lerr != nil {
			return nil, lerr
		}
		ts := s.now().UnixMilli()
		rec := Record{ID: newID(), Name: name, Enabled: true, Format: "unknown", NodeCount: 0,
			Rename: in.Rename, NodeDNS: in.NodeDNS, AutoUpdate: in.AutoUpdate, CreatedAt: ts, UpdatedAt: ts,
			UserAgent: r.ua, FetchError: shareFetchError(r.urls[0], err)}
		rec.NodeDNSManual = nodeDNSManualAfterSet(in, false)
		if in.Enabled != nil {
			rec.Enabled = *in.Enabled
		}
		if in.BandwidthCheck != nil {
			rec.BandwidthCheck = *in.BandwidthCheck
		}
		rec.DirectWebsite, rec.DirectSubscription, rec.DirectNodes = directFlag(src.DirectWebsite), directFlag(src.DirectSubscription), directFlag(src.DirectNodes)
		rec.ProxyOutbound = strings.TrimSpace(r.proxyOutbound)
		rec.setSource(r)
		nodes[rec.ID] = []sub.Node{}
		recs = append(recs, rec)
		if perr := s.persistTx(ctx, recs, nodes, persistOptions{session: sessionWriteFromResolved(r)}); perr != nil {
			return nil, perr
		}
		failed := make([]FailedURL, 0, len(r.urls))
		curlErr := shareCurlError(r.urls[0], err)
		for _, u := range r.urls {
			failed = append(failed, FailedURL{URL: u, Error: curlErr})
		}
		warning := "全部订阅地址拉取失败：" + strings.Join(r.urls, "、") + "（" + curlErr + "），订阅已保存为 0 个节点，可稍后刷新"
		if r.warning != "" {
			warning = r.warning + "；" + warning
		}
		changed := r.proxyOutbound != "" && ((r.directSubscription == false && len(r.urls) > 0) || (r.loginID != "" && r.directWebsite == false))
		return &SaveResult{ID: rec.ID, Name: rec.Name, NodeCount: 0, Skipped: []sub.Skipped{}, Changed: changed,
			Degraded: true, FailedURLs: failed,
			Warning: warning}, nil
	}
	recs, nodes, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	if usage == nil && r.usage != nil {
		usage = cloneUsage(r.usage)
	}
	ap := apply(res.Nodes, parseRenameOpts(in.Rename), name, takenTags(recs, nodes, ""))
	report(ctx, Progress{Stage: "vetting", Nodes: len(ap.Nodes)})
	dropped := s.vetApplied(ctx, &ap)
	skipped := append(nonNilSkipped(res.Skipped), dropped...)
	if len(ap.Nodes) == 0 {
		if len(dropped) > 0 {
			rc := *res
			rc.Skipped = skipped
			return nil, bad("%s", describeEmpty(&rc))
		}
		return nil, bad("过滤和禁用之后没有剩下可导入的节点")
	}
	if err := s.nameConflict(ap.Nodes, name, "save"); err != nil {
		return nil, err
	}
	ts := s.now().UnixMilli()
	if usage != nil {
		usage.At = ts
	}
	rec := Record{
		ID: newID(), Name: name, Enabled: true, Format: res.Format, NodeCount: len(ap.Nodes),
		Rename: in.Rename, NodeDNS: in.NodeDNS, AutoUpdate: in.AutoUpdate,
		CreatedAt: ts, UpdatedAt: ts, Usage: usage, UserAgent: r.ua, Skipped: skipped,
	}
	rec.NodeDNSManual = nodeDNSManualAfterSet(in, false)
	if in.Enabled != nil {
		rec.Enabled = *in.Enabled
	}
	if in.BandwidthCheck != nil {
		rec.BandwidthCheck = *in.BandwidthCheck
	}
	rec.DirectWebsite, rec.DirectSubscription, rec.DirectNodes = directFlag(src.DirectWebsite), directFlag(src.DirectSubscription), directFlag(src.DirectNodes)
	rec.ProxyOutbound = strings.TrimSpace(r.proxyOutbound)
	rec.setSource(r)
	nodes[rec.ID] = ap.Nodes
	recs = append(recs, rec)
	report(ctx, Progress{Stage: "saving"})
	if err := s.persistTx(ctx, recs, nodes, persistOptions{session: sessionWriteFromResolved(r)}); err != nil {
		return nil, err
	}
	if reused {
		s.deletePreviewSnapshot(in.PreviewToken)
	}
	report(ctx, Progress{Stage: "applying"})
	return &SaveResult{ID: rec.ID, Name: rec.Name, NodeCount: rec.NodeCount, Skipped: nonNilSkipped(skipped), Changed: rec.Enabled, Warning: r.warning}, nil
}

func (rec *Record) setSource(r *resolved) {
	rec.Content = r.content
	rec.URLs = nil
	rec.URL = ""
	rec.URLEntries = nil
	rec.Account = accountMap(r.account)
	if len(r.urls) > 0 {
		rec.URL = r.urls[0]
		// 462/511 在单 URL 时也返回 urls 数组;只有 url 没有 urls 会让旧读法缺字段。
		rec.URLs = append([]string(nil), r.urls...)
	}
	if len(r.entries) > 0 {
		rec.URLEntries = append([]URLEntry(nil), r.entries...)
	}
}

// accountMap 把账号信息存成记录里的 map(前端直接读 account);没有账号就是 nil。
func accountMap(a *Account) map[string]any {
	if a == nil {
		return nil
	}
	cp := *a
	cp.HasSavedPassword = false // 只由列表接口按当前会话现算,不固化进记录
	raw, err := json.Marshal(&cp)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

// accountFromMap 是 accountMap 的反向:记录里的账号信息读回结构体。
func accountFromMap(m map[string]any) *Account {
	if len(m) == 0 {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var a Account
	if err := json.Unmarshal(raw, &a); err != nil || a.ID == "" {
		return nil
	}
	return &a
}

// loginIDOf 读记录里记下的登录会话 id(登录来源才有)。
func (rec *Record) loginIDOf() string {
	if a := accountFromMap(rec.Account); a != nil {
		return a.ID
	}
	return ""
}

func (rec *Record) source() *resolved {
	r := &resolved{content: rec.Content, ua: rec.UserAgent, account: accountFromMap(rec.Account)}
	r.setSettings(settingsFromRecord(rec))
	if a := r.account; a != nil {
		r.loginID = a.ID
	}
	switch {
	case len(rec.URLEntries) > 0:
		r.entries = append([]URLEntry(nil), rec.URLEntries...)
		for _, e := range rec.URLEntries {
			if e.Enabled {
				r.urls = append(r.urls, e.URL)
			}
		}
	case len(rec.URLs) > 0:
		r.urls = rec.URLs
	case rec.URL != "":
		r.urls = []string{rec.URL}
	}
	if len(rec.URLEntries) == 0 {
		for _, u := range r.urls {
			r.entries = append(r.entries, URLEntry{URL: u, Enabled: true})
		}
	}
	return r
}

// persist 把订阅元数据与节点放在同一个 SQLite 事务里写(Store.SaveMany):要么都成功,要么都回滚,
// 修掉 512 之前先写一个 key 再写另一个 key 中途失败会留下半截状态的问题。
func (s *Service) persist(recs []Record, nodes map[string][]sub.Node) error {
	if err := s.persistWith(s.st, recs, nodes); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Service) persistWith(st store.Backend, recs []Record, nodes map[string][]sub.Node) error {
	live := map[string][]sub.Node{}
	for _, r := range recs {
		live[r.ID] = nodes[r.ID]
	}
	s.orderMu.Lock()
	order := append([]string{}, s.nodeOrder...)
	s.orderMu.Unlock()
	if err := st.SaveMany(map[string]any{
		"nodes":         flattenNodes(recs, live, order),
		"subscriptions": recs,
	}); err != nil {
		return fmt.Errorf("保存订阅与节点失败: %w", err)
	}
	return nil
}

func indexOf(recs []Record, id string) int {
	for i := range recs {
		if recs[i].ID == id {
			return i
		}
	}
	return -1
}

// Update 修改订阅,只改传了的字段。来源、User-Agent、改名规则变了(或开了名称前缀而名称变了)才重新拉取;
// 单纯改名 / 开关 / 计划不联网,提供商连不上也能改。
//
// 526:需要重新拉取的更新走与刷新相同的代际保护(先 beginRefresh,在途时释放全局锁做网络拉取,
// 提交锁内检查是否被更新的请求抢先);并发的纯元数据修改先落库,慢更新提交时把本次输入盖到最新记录上,
// 不会用旧快照把别人的改名/开关覆盖掉。
func (s *Service) Update(ctx context.Context, id string, in Input) (*SaveResult, error) {
	if err := validateRename(in.Rename); err != nil {
		return nil, err
	}
	if in.AutoSet {
		if err := validateAutoUpdate(in.AutoUpdate); err != nil {
			return nil, err
		}
	}
	if in.NodeDNSSet {
		if err := validateNodeDNS(in.NodeDNS); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	recs, nodes, err := s.loadAll()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	i := indexOf(recs, id)
	if i < 0 {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	rec := recs[i]
	var newName string
	nameChanged := false
	if in.Name != nil {
		n, err := validateName(*in.Name)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		newName = n
		nameChanged = n != rec.Name
	}
	// 慢路径:来源 / UserAgent / 改名选项真的变了,或带前缀时改名,可能需要网络拉取。
	// 面板保存时总会带 renameOptions;规则没变时不该因此重新拉订阅(一次性订阅会被重复消耗)。
	renameChanged := in.Rename != nil && !reflect.DeepEqual(rec.Rename, in.Rename)
	needSlow := in.Source != nil || in.UserAgent != nil || renameChanged ||
		(nameChanged && parseRenameOpts(rec.Rename).usePrefix)
	if !needSlow {
		wasEnabled := rec.Enabled
		wasDirect := rec.directKey()
		wasNodeDNS := rec.NodeDNS
		oldAuto := rec.AutoUpdate
		if in.Name != nil {
			rec.Name = newName
		}
		if in.Rename != nil {
			rec.Rename = in.Rename
		}
		applyUpdateScalars(&rec, in)
		proxyName, verr := s.validateProxyConfig(ctx, settingsFromRecord(&rec), recordHasWebsite(&rec), recordHasURL(&rec))
		if verr != nil {
			s.mu.Unlock()
			return nil, verr
		}
		rec.ProxyOutbound = proxyName
		rec.UpdatedAt = s.now().UnixMilli()
		recs[i] = rec
		var tokenSnap *previewSnapshot
		if strings.TrimSpace(in.PreviewToken) != "" {
			fp := s.previewFingerprint(ctx, updateFingerprintSource(&rec, in, settingsFromRecord(&rec)))
			tokenSnap = s.peekPreviewSnapshot(fp, in.PreviewToken)
		}
		validate := s.loginAutoUpdateGuard(rec, oldAuto, in, nil)
		report(ctx, Progress{Stage: "saving"})
		if err := s.persistTx(ctx, recs, nodes, persistOptions{validate: validate}); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if tokenSnap != nil {
			s.deletePreviewSnapshot(in.PreviewToken)
		}
		s.bumpMod(id)
		report(ctx, Progress{Stage: "applying"})
		s.mu.Unlock()
		nodeDNSChanged := !reflect.DeepEqual(wasNodeDNS, rec.NodeDNS)
		changed := rec.Enabled != wasEnabled || (rec.Enabled && (rec.directKey() != wasDirect || nodeDNSChanged))
		return &SaveResult{ID: rec.ID, Name: rec.Name, NodeCount: rec.NodeCount, Skipped: nonNilSkipped(rec.Skipped), Changed: changed}, nil
	}
	recSnap := rec
	recsSnap := recs
	nodesSnap := nodes
	beforeSnap := append([]sub.Node(nil), nodes[id]...)
	wasEnabled := rec.Enabled
	wasDirect := rec.directKey()
	s.mu.Unlock()

	candSettings := settingsFromRecord(&recSnap)
	if in.DirectWebsite != nil {
		candSettings.directWebsite = *in.DirectWebsite
	}
	if in.DirectSubscription != nil {
		candSettings.directSubscription = *in.DirectSubscription
	}
	if in.DirectNodes != nil {
		candSettings.directNodes = *in.DirectNodes
	}
	if in.ProxyOutbound != nil {
		candSettings.proxyOutbound = strings.TrimSpace(*in.ProxyOutbound)
	}
	hasWebsite, hasURL := recordHasWebsite(&recSnap), recordHasURL(&recSnap)
	if in.Source != nil {
		hasWebsite, hasURL = sourceHasWebsite(*in.Source), sourceHasURL(*in.Source)
	}
	proxyName, verr := s.validateProxyConfig(ctx, candSettings, hasWebsite, hasURL)
	if verr != nil {
		return nil, verr
	}
	candSettings.proxyOutbound = proxyName
	fp := s.previewFingerprint(ctx, updateFingerprintSource(&recSnap, in, candSettings))
	snap := s.peekPreviewSnapshot(fp, in.PreviewToken)
	var resolvedNew *resolved
	var preloaded *previewSnapshot
	if snap != nil {
		preloaded = snap
		if in.Source != nil || in.UserAgent != nil || recSnap.loginIDOf() != "" {
			r := cloneResolved(snap.resolved)
			r.setSettings(candSettings)
			resolvedNew = r
		}
	} else {
		pctx, cleanup, perr := s.openProxy(ctx, candSettings, hasWebsite, hasURL, "")
		if perr != nil {
			return nil, perr
		}
		defer cleanup()
		ctx = pctx
		if in.Source != nil || in.UserAgent != nil {
			src := Source{URLEntries: recSnap.source().entries, Content: recSnap.Content, UserAgent: recSnap.UserAgent}
			src.DirectWebsite = &candSettings.directWebsite
			src.DirectSubscription = &candSettings.directSubscription
			src.DirectNodes = &candSettings.directNodes
			src.ProxyOutbound = candSettings.proxyOutbound
			if in.Source != nil {
				src = *in.Source
				src.UserAgent = recSnap.UserAgent
				if in.DirectWebsite != nil {
					src.DirectWebsite = in.DirectWebsite
				}
				if in.DirectSubscription != nil {
					src.DirectSubscription = in.DirectSubscription
				}
				if in.DirectNodes != nil {
					src.DirectNodes = in.DirectNodes
				}
				if in.ProxyOutbound != nil {
					src.ProxyOutbound = *in.ProxyOutbound
				}
			}
			if in.UserAgent != nil {
				src.UserAgent = *in.UserAgent
			}
			r, rerr := s.resolveSource(ctx, src)
			if rerr != nil {
				return nil, rerr
			}
			r.setSettings(candSettings)
			resolvedNew = r
		}
	}
	cand := recSnap
	rebuild := false
	if in.Name != nil {
		cand.Name = newName
	}
	if resolvedNew != nil {
		if !reflect.DeepEqual(resolvedNew, recSnap.source()) {
			rebuild = true
		}
		cand.setSource(resolvedNew)
		cand.UserAgent = resolvedNew.ua
	}
	if in.Rename != nil {
		cand.Rename = in.Rename
		if renameChanged {
			rebuild = true
		}
	}
	if nameChanged && parseRenameOpts(cand.Rename).usePrefix {
		rebuild = true
	}
	applyUpdateScalars(&cand, in)
	cand.ProxyOutbound = proxyName
	var after []sub.Node
	var sessionWrite *sessionWrite
	var warn string
	var token uint64
	if rebuild {
		token = s.beginRefresh(id)
		var rerr error
		after, sessionWrite, warn, rerr = s.rebuild(ctx, &cand, recsSnap, nodesSnap, resolvedNew, preloaded)
		if rerr != nil {
			return nil, rerr
		}
	} else {
		after = beforeSnap
	}
	if resolvedNew != nil {
		if sessionWrite == nil {
			sessionWrite = sessionWriteFromResolved(resolvedNew)
		}
		if resolvedNew.warning != "" && !strings.Contains(warn, resolvedNew.warning) {
			if warn == "" {
				warn = resolvedNew.warning
			} else {
				warn = resolvedNew.warning + "；" + warn
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if rebuild && s.refreshIsStale(id, token) {
		return nil, ErrRefreshSuperseded
	}
	recs2, nodes2, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	oldRecsPool := append([]Record(nil), recs2...)
	oldNodesPool := map[string][]sub.Node{}
	for rid, ns := range nodes2 {
		oldNodesPool[rid] = append([]sub.Node(nil), ns...)
	}
	i2 := indexOf(recs2, id)
	if i2 < 0 {
		return nil, ErrNotFound
	}
	latest := recs2[i2]
	applyUpdateFieldsToLatest(&latest, in, newName, resolvedNew, &cand, rebuild)
	latest.ProxyOutbound = proxyName
	latest.UpdatedAt = s.now().UnixMilli()
	if rebuild && latest.Usage != nil {
		latest.Usage.At = latest.UpdatedAt
	}
	recs2[i2] = latest
	if rebuild {
		if err := s.nameConflict(after, latest.Name, "update"); err != nil {
			return nil, err
		}
		nodes2[id] = after
	}
	var renames map[string]string
	if rebuild {
		renames = computePoolRenames(oldRecsPool, oldNodesPool, recs2, nodes2)
	}
	validate := s.loginAutoUpdateGuard(latest, recSnap.AutoUpdate, in, sessionWrite)
	report(ctx, Progress{Stage: "saving"})
	if err := s.persistTx(ctx, recs2, nodes2, persistOptions{renames: renames, session: sessionWrite, validate: validate}); err != nil {
		return nil, err
	}
	if preloaded != nil {
		s.deletePreviewSnapshot(in.PreviewToken)
	}
	s.bumpMod(id)
	oldLogin := recSnap.loginIDOf()
	if oldLogin != "" && oldLogin != latest.loginIDOf() && !loginIDUsedByRecords(recs2, oldLogin) {
		s.forgetSession(oldLogin)
	}
	report(ctx, Progress{Stage: "applying"})
	changed := latest.Enabled != wasEnabled ||
		(latest.Enabled && (!reflect.DeepEqual(beforeSnap, after) || latest.directKey() != wasDirect || !reflect.DeepEqual(recSnap.NodeDNS, latest.NodeDNS)))
	return &SaveResult{ID: latest.ID, Name: latest.Name, NodeCount: latest.NodeCount, Skipped: nonNilSkipped(latest.Skipped), Changed: changed, Degraded: warn != "", Warning: warn}, nil
}

func autoUpdateEnabled(m map[string]any) bool {
	on, _ := m["enabled"].(bool)
	return on
}

func loginIDUsedByRecords(recs []Record, loginID string) bool {
	if loginID == "" {
		return false
	}
	for i := range recs {
		if recs[i].loginIDOf() == loginID {
			return true
		}
	}
	return false
}

// loginAutoUpdateGuard 对齐 526:登录来源订阅从「没开定期更新」切到开启时,
// 本地必须已经有加密保存的登录密码;否则自动刷新到点只会失败。校验放在写事务里,
// 避免和并发删除凭据互相踩。本次同时提交的新会话已带密码密文时不需要再读库。
func (s *Service) loginAutoUpdateGuard(latest Record, oldAuto map[string]any, in Input, session *sessionWrite) func(*store.Tx) error {
	if !in.AutoSet || !autoUpdateEnabled(latest.AutoUpdate) || autoUpdateEnabled(oldAuto) {
		return nil
	}
	id := latest.loginIDOf()
	if !validLoginID(id) {
		return nil
	}
	if session != nil && session.sess != nil && session.sess.ID == id &&
		(session.sess.SealedPassword != "" || session.sess.Password != "") {
		return nil
	}
	return func(tx *store.Tx) error {
		ok, err := s.hasSavedLoginPasswordInTx(tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return bad("登录模式启用定期更新需要先填写密码并重新登录，以便本地保存用于自动刷新订阅链接")
		}
		return nil
	}
}

// applyUpdateScalars 把 Update 输入里直接覆盖的元数据字段写到记录上(不涉及联网)。
func applyUpdateScalars(rec *Record, in Input) {
	if in.AutoSet {
		rec.AutoUpdate = in.AutoUpdate
	}
	if in.NodeDNSSet {
		rec.NodeDNS = in.NodeDNS
		rec.NodeDNSManual = nodeDNSManualAfterSet(in, rec.NodeDNSManual)
	}
	if in.Enabled != nil {
		rec.Enabled = *in.Enabled
	}
	if in.BandwidthCheck != nil {
		rec.BandwidthCheck = *in.BandwidthCheck
	}
	if in.DirectWebsite != nil {
		rec.DirectWebsite = directFlag(in.DirectWebsite)
	}
	if in.DirectSubscription != nil {
		rec.DirectSubscription = directFlag(in.DirectSubscription)
	}
	if in.DirectNodes != nil {
		rec.DirectNodes = directFlag(in.DirectNodes)
	}
	if in.ProxyOutbound != nil {
		rec.ProxyOutbound = strings.TrimSpace(*in.ProxyOutbound)
	}
}

// applyUpdateFieldsToLatest 在慢路径提交时把本次输入与拉取结果盖到最新记录上,
// 保留并发期间别人改过而本次没传的字段(如并发改名)。
func applyUpdateFieldsToLatest(latest *Record, in Input, name string, resolvedNew *resolved, cand *Record, rebuild bool) {
	if in.Name != nil {
		latest.Name = name
	}
	if resolvedNew != nil {
		latest.setSource(resolvedNew)
		latest.UserAgent = resolvedNew.ua
	}
	if in.Rename != nil {
		latest.Rename = in.Rename
	}
	applyUpdateScalars(latest, in)
	if rebuild {
		latest.Format = cand.Format
		latest.NodeCount = cand.NodeCount
		latest.Skipped = cand.Skipped
		if cand.Usage != nil {
			latest.Usage = cand.Usage
		}
	}
}

// directFlag 把「开」存成 nil(默认值),只有明确关才存 false。
func directFlag(v *bool) *bool {
	if v == nil || *v {
		return nil
	}
	off := false
	return &off
}

// directKey 把影响「订阅和节点站点直连」的字段拼成一个串,前后比较就知道配置要不要重新生成。
func (rec *Record) directKey() string {
	on := func(v *bool) string {
		if v != nil && !*v {
			return "0"
		}
		return "1"
	}
	return on(rec.DirectWebsite) + on(rec.DirectSubscription) + on(rec.DirectNodes) + "|" + strings.TrimSpace(rec.ProxyOutbound) + "|" + strings.Join(rec.source().urls, "\n")
}

// loginRefreshFailureKind 按 526 的两种降级告警归类:
// 自动重新登录失败 -> 自动登录失败;会话缺失或站点账号接口刷新失败 -> 站点登录刷新失败。
func loginRefreshFailureKind(err error) string {
	var ale *autoLoginError
	if errors.As(err, &ale) {
		return "自动登录失败"
	}
	return "站点登录刷新失败"
}

// rebuild 按记录里保存的来源重新拉取 / 解析 / 改名,更新 rec 的格式、用量、节点数、skipped。
// 登录来源解析失败时按 526 降级用记录里上次订阅链接继续拉取,并返回告警文案;
// 登录会话的重登变更作为 sessionWrite 返回,由调用方和订阅写入放进同一个事务提交。
func (s *Service) rebuild(ctx context.Context, rec *Record, recs []Record, nodes map[string][]sub.Node, override *resolved, preloaded *previewSnapshot) ([]sub.Node, *sessionWrite, string, error) {
	src := rec.source()
	var sw *sessionWrite
	var warn string
	var loginErr error
	// 登录来源:订阅地址每次都向站点重新要(token 会变),不能只用记录里的快照。
	if id := rec.loginIDOf(); id != "" {
		report(ctx, Progress{Stage: "login"})
		var r *resolved
		var err error
		if override != nil && override.loginID == id {
			r = override
		} else {
			r, err = s.loginResolvedRefresh(ctx, id, settingsFromRecord(rec))
		}
		if err != nil {
			fallback := rec.source()
			if fallback.content == "" && len(fallback.urls) == 0 {
				return nil, nil, "", err
			}
			loginErr = err
			warn = fmt.Sprintf("%s（%s），已降级使用上次订阅链接刷新节点", loginRefreshFailureKind(err), err.Error())
			src = fallback
		} else {
			src = r
			rec.setSource(r)
			rec.UserAgent = r.ua
			sw = sessionWriteFromResolved(r)
			warn = r.warning
		}
	}
	var res *sub.Result
	var usage *sub.Usage
	if preloaded != nil {
		res = cloneSubResult(preloaded.result)
		usage = cloneUsage(preloaded.usage)
	} else {
		var err error
		res, usage, err = s.load(ctx, src)
		if err != nil {
			if loginErr != nil {
				return nil, nil, "", fmt.Errorf("%s；降级拉取上次订阅链接也失败:%w", loginErr.Error(), err)
			}
			return nil, nil, "", err
		}
	}
	if usage == nil && src.usage != nil {
		usage = cloneUsage(src.usage)
	}
	ap := apply(res.Nodes, parseRenameOpts(rec.Rename), rec.Name, takenTags(recs, nodes, rec.ID))
	report(ctx, Progress{Stage: "vetting", Nodes: len(ap.Nodes)})
	dropped := s.vetApplied(ctx, &ap)
	skipped := append(nonNilSkipped(res.Skipped), dropped...)
	if len(ap.Nodes) == 0 {
		if len(dropped) > 0 {
			rc := *res
			rc.Skipped = skipped
			return nil, nil, "", bad("%s", describeEmpty(&rc))
		}
		return nil, nil, "", bad("过滤和禁用之后没有剩下可导入的节点")
	}
	rec.Format = res.Format
	rec.NodeCount = len(ap.Nodes)
	rec.Skipped = skipped
	if usage != nil {
		rec.Usage = usage
	}
	return ap.Nodes, sw, warn, nil
}

// Refresh 重新拉取并只替换这个订阅的节点;renameOptions 传了就一并保存。
// 526:网络拉取在全局写锁之外进行(同一订阅可并发刷新),提交锁内按代际丢弃过期旧响应;
// 拉取期间被非刷新类修改(如改名)则不覆盖新记录并提示重新刷新。
func (s *Service) Refresh(ctx context.Context, id string, rename map[string]any) (*SaveResult, error) {
	if err := validateRename(rename); err != nil {
		return nil, err
	}
	token := s.beginRefresh(id)
	s.mu.Lock()
	recs, nodes, err := s.loadAll()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	i := indexOf(recs, id)
	if i < 0 {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	rec := recs[i]
	if rec.source().content == "" && len(rec.source().urls) == 0 {
		s.mu.Unlock()
		return nil, bad("这个订阅没有可重新拉取的来源")
	}
	before := append([]sub.Node(nil), nodes[id]...)
	modAtStart := s.modSeqOf(id)
	st := settingsFromRecord(&rec)
	hasWebsite, hasURL := recordHasWebsite(&rec), recordHasURL(&rec)
	s.mu.Unlock()

	if rename != nil {
		rec.Rename = rename
	}
	pctx, cleanup, perr := s.openProxy(ctx, st, hasWebsite, hasURL, fetchMissingProxyMessage(st, hasWebsite))
	if perr != nil {
		return nil, perr
	}
	defer cleanup()
	ctx = pctx
	after, sessionWrite, warn, err := s.rebuild(ctx, &rec, recs, nodes, nil, nil)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshIsStale(id, token) {
		return nil, ErrRefreshSuperseded
	}
	if s.modSeqOf(id) != modAtStart {
		return nil, ErrModifiedWhileRefreshing
	}
	recs2, nodes2, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	oldRecsPool := append([]Record(nil), recs2...)
	oldNodesPool := map[string][]sub.Node{}
	for rid, ns := range nodes2 {
		oldNodesPool[rid] = append([]sub.Node(nil), ns...)
	}
	i2 := indexOf(recs2, id)
	if i2 < 0 {
		return nil, ErrNotFound
	}
	latest := recs2[i2]
	if rename != nil {
		latest.Rename = rename
	}
	latest.Format = rec.Format
	latest.NodeCount = rec.NodeCount
	latest.Skipped = rec.Skipped
	latest.Content = rec.Content
	latest.URL = rec.URL
	latest.URLs = append([]string(nil), rec.URLs...)
	latest.URLEntries = append([]URLEntry(nil), rec.URLEntries...)
	if rec.Account != nil {
		cp := make(map[string]any, len(rec.Account))
		for k, v := range rec.Account {
			cp[k] = v
		}
		latest.Account = cp
	}
	latest.UserAgent = rec.UserAgent
	if rec.Usage != nil {
		latest.Usage = cloneUsage(rec.Usage)
	}
	if err := s.nameConflict(after, latest.Name, "refresh"); err != nil {
		return nil, err
	}
	latest.UpdatedAt = s.now().UnixMilli()
	if latest.Usage != nil {
		latest.Usage.At = latest.UpdatedAt
	}
	recs2[i2] = latest
	nodes2[id] = after
	renames := computePoolRenames(oldRecsPool, oldNodesPool, recs2, nodes2)
	report(ctx, Progress{Stage: "saving"})
	if err := s.persistTx(ctx, recs2, nodes2, persistOptions{renames: renames, session: sessionWrite}); err != nil {
		return nil, err
	}
	s.bumpMod(id)
	report(ctx, Progress{Stage: "applying"})
	return &SaveResult{ID: latest.ID, Name: latest.Name, NodeCount: latest.NodeCount, Skipped: nonNilSkipped(latest.Skipped),
		Changed: latest.Enabled && !reflect.DeepEqual(before, after), Degraded: warn != "", Warning: warn}, nil
}

// Delete 删除订阅及其节点。
func (s *Service) Delete(ctx context.Context, id string) (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, nodes, err := s.loadAll()
	if err != nil {
		return false, err
	}
	i := indexOf(recs, id)
	if i < 0 {
		// 511 的删除是幂等的：不存在的 id 也是成功、changed=false。
		return false, nil
	}
	changed = recs[i].Enabled && len(nodes[id]) > 0
	loginID := recs[i].loginIDOf()
	recs = append(recs[:i:i], recs[i+1:]...)
	delete(nodes, id)
	// 存储支持事务时,订阅元数据、节点和登录凭据一次提交:任何一步失败都整体回滚。
	if starter, ok := s.st.(interface{ BeginTx() (*store.Tx, error) }); ok {
		tx, err := starter.BeginTx()
		if err != nil {
			return false, fmt.Errorf("开启删除事务失败: %w", err)
		}
		if err := s.persistWith(tx, recs, nodes); err != nil {
			_ = tx.Rollback()
			return false, err
		}
		if validLoginID(loginID) {
			if err := tx.DeleteSettingRaw(loginKeyPrefix + loginID); err != nil {
				_ = tx.Rollback()
				return false, fmt.Errorf("删除登录凭据失败: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		s.forgetSession(loginID)
		s.bumpRefresh(id)
		s.bumpMod(id)
		s.notify()
		return changed, nil
	}
	if err := s.persist(recs, nodes); err != nil {
		return false, err
	}
	s.bumpRefresh(id)
	s.bumpMod(id)
	if err := s.dropSession(loginID); err != nil {
		return changed, err
	}
	return changed, nil
}

// Reorder 按 ids 重排;ids 必须正好是现有全部订阅 id 的一个排列。
func (s *Service) Reorder(ctx context.Context, ids []string) ([]Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, nodes, err := s.loadAll()
	if err != nil {
		return nil, false, err
	}
	if len(ids) != len(recs) {
		return nil, false, bad("ids must list every subscription exactly once")
	}
	byID := map[string]Record{}
	for _, r := range recs {
		byID[r.ID] = r
	}
	out := make([]Record, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		r, ok := byID[id]
		if !ok || seen[id] {
			return nil, false, bad("ids must list every subscription exactly once")
		}
		seen[id] = true
		out = append(out, r)
	}
	changed := false
	for i := range out {
		if out[i].ID != recs[i].ID {
			changed = true
			break
		}
	}
	if !changed {
		return recs, false, nil
	}
	if err := s.persist(out, nodes); err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// NodesForShare 按订阅 id 列表收集**启用**订阅的节点,并合并 usage(给 /sub/<token> 用)。
func (s *Service) NodesForShare(ctx context.Context, ids []string) ([]sub.Node, *sub.Usage, error) {
	recs, nodes, err := s.loadAll()
	if err != nil {
		return nil, nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := []sub.Node{}
	var usage *sub.Usage
	for _, r := range recs {
		if !want[r.ID] || !r.Enabled {
			continue
		}
		out = append(out, nodes[r.ID]...)
		if r.Usage != nil {
			usage = mergeUsage(usage, r.Usage)
		}
	}
	return out, usage, nil
}

func mergeUsage(a, b *sub.Usage) *sub.Usage {
	if a == nil {
		if b == nil {
			return nil
		}
		c := *b
		return &c
	}
	if b == nil {
		return a
	}
	c := *a
	add := func(dst **int64, src *int64) {
		if src == nil {
			return
		}
		if *dst == nil {
			v := *src
			*dst = &v
			return
		}
		**dst += *src
	}
	add(&c.Upload, b.Upload)
	add(&c.Download, b.Download)
	add(&c.Total, b.Total)
	if b.Expire != nil && (c.Expire == nil || *b.Expire < *c.Expire) {
		v := *b.Expire
		c.Expire = &v
	}
	return &c
}
