// Package latency 实现 /api/openbox/nodes/latency 和 /api/openbox/chain-proxies/latency(节点测速)。
//
// 测速由 internal/probe 完成:起一个只含被测出站的临时 sing-box,经本机 http 入站发请求并计时。
// 链式代理测速可带 ipUrls:经同一条线路再请求 IP 信息接口,把正文原样交回(前端按答话那一家的格式解析)。
// 已保存节点的测速会按请求里的 record(默认记)把结果写进延迟历史,响应里带回整份 history;预览和链式代理测速不记。
package latency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/controllerproxy"
	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

const (
	maxBody = 16 << 20
	// 与档案默认值同源(上游 engine/test-url.mjs 的 DEFAULT_TEST_URL 是 HTTP,协议原样保留)。
	defaultTestURL = profile.DefaultTestURL
	chainProbeTag  = "ob-chain-probe"
)

// Profiles 读取完整档案(取 testUrl)。
type Profiles interface {
	Get(ctx context.Context) (map[string]any, error)
}

// HistoryRecorder 记延迟历史(*latencyhistory.Service 满足);为 nil 时不记、响应也不带 history。
type HistoryRecorder interface {
	Record(ctx context.Context, entries []latencyhistory.Item) (latencyhistory.History, error)
	// RecordWithInfo 同 Record,另外带回本次改到的名字与前后 updatedAt(516:historyScope=batch 的增量历史)
	RecordWithInfo(ctx context.Context, entries []latencyhistory.Item) (latencyhistory.Recorded, error)
}

// Deps 是本分组的依赖。
type Deps struct {
	Gen      *singbox.Generator
	Subs     *subs.Service
	Profiles Profiles
	Runner   *probe.Runner
	History  HistoryRecorder

	// Kernel 取内核控制接口(Clash API)的地址与 secret,给 nodes/latency/queue 问测速排队用;为 nil 时队列恒回不忙。
	Kernel controllerproxy.Resolver
	// KernelClient 问内核用的 HTTP 客户端;为 nil 用 http.DefaultClient(测试里换成假的)。
	KernelClient *http.Client
}

type handlers struct{ Deps }

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{d}
	mux.HandleFunc("/api/openbox/nodes/latency", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.nodes}))
	mux.HandleFunc("/api/openbox/nodes/latency/queue", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.queue}))
	mux.HandleFunc("/api/openbox/chain-proxies/latency", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.chain}))
}

type storedJob struct {
	Tag    string `json:"tag"`
	URL    string `json:"url"`
	Record *bool  `json:"record"`
	// Expected 是该节点可接受的 HTTP 状态码(空 = 不校验),对齐上游 v0.1.5xx 的 jobs[].expected
	Expected string `json:"expected"`
}

type nodesReq struct {
	// 预览(订阅还没保存):有 url / urls / content / loginId 之一
	URL           string          `json:"url"`
	URLs          []string        `json:"urls"`
	URLEntries    []subs.URLEntry `json:"urlEntries"` // 带启用开关的链接(对齐上游 v0.1.473);有它就以它为准
	Content       string          `json:"content"`
	UserAgent     string          `json:"userAgent"`
	LoginID       string          `json:"loginId"`
	Name          string          `json:"name"`
	RenameOptions map[string]any  `json:"renameOptions"`
	NodeDNS       map[string]any  `json:"nodeDns"`
	Tags          []string        `json:"tags"`
	// 526:预览测速可选 testUrl(不合法/没传就用档案里的测速地址);occurrences[i] 是 tags[i]
	// 在该原名里的第几个(从 0 数,浮点向下取整,负数 / 非数字按 0)。用 any 收:
	// 上游对非数组 / 非数字不报错,统一按 0。
	TestURL     any `json:"testUrl"`
	Occurrences any `json:"occurrences"`
	// 已保存节点
	Jobs     []storedJob `json:"jobs"`
	Progress bool        `json:"progress"`
	// 516:historyScope = batch(只回本批变了的名字) / none(不回历史);缺省或其它值 = 整份
	HistoryScope string `json:"historyScope"`

	TimeoutMs int `json:"timeoutMs"`
}

func (r *nodesReq) isPreview() bool {
	return r.URL != "" || len(r.URLs) > 0 || len(r.URLEntries) > 0 || r.Content != "" || r.LoginID != ""
}

func timeoutOf(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

func (h *handlers) testURL(ctx context.Context) string {
	if p, err := h.Profiles.Get(ctx); err == nil {
		if u, _ := p["testUrl"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	return defaultTestURL
}

// testExpected 是档案里的「可接受状态码」(testExpectedStatus;空 = 不校验)。
func (h *handlers) testExpected(ctx context.Context) string {
	if p, err := h.Profiles.Get(ctx); err == nil {
		if s, _ := p["testExpectedStatus"].(string); strings.TrimSpace(s) != "" {
			return normalizeExpectedStatus(s)
		}
	}
	return ""
}

// normalizeExpectedStatus 把档案里的写法收成内核认的一份(对齐上游 test-url.mjs 的 normalizeExpectedStatus):
// 空 / `*` = 不校验;逗号也当分隔符;去掉空格。写法本身由档案校验保证,这里不做二次判错。
func normalizeExpectedStatus(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if s == "" || s == "*" {
		return ""
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == ',' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(p, "-"); ok && lo == hi {
			p = lo
		}
		out = append(out, p)
	}
	return strings.Join(out, "/")
}

// fail 把服务层错误转成响应。
func fail(w http.ResponseWriter, err error, what string) {
	var ce *core.CoreError
	var ie *subs.InputError
	var fe *sub.FetchError
	switch {
	case errors.Is(err, singbox.ErrCoreUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, probe.ErrNoSingBox):
		httpx.Error(w, http.StatusServiceUnavailable, "找不到 sing-box 可执行文件,无法测速")
	// 登录来源的错误(站点报错、凭据失效、loginId 不认)与订阅预览一样回 400
	case subs.IsLoginError(err):
		httpx.Error(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &ce):
		httpx.Error(w, http.StatusBadRequest, ce.Message)
	case errors.As(err, &ie):
		httpx.Error(w, http.StatusBadRequest, ie.Msg)
	case errors.Is(err, sub.ErrEmpty), errors.Is(err, sub.ErrNoNodes), errors.Is(err, sub.ErrUnrecognized), errors.Is(err, sub.ErrClashInvalid):
		httpx.Error(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &fe):
		httpx.Error(w, http.StatusBadGateway, err.Error())
	default:
		httpx.Error(w, http.StatusInternalServerError, what+": "+err.Error())
	}
}

func validJobURL(s string) bool {
	t := strings.TrimSpace(s)
	if s == "" || len(s) > 2048 || t == "" {
		return false
	}
	if strings.ContainsAny(t, " \t\r\n") {
		return false
	}
	lower := strings.ToLower(t)
	if strings.HasPrefix(lower, "http://") {
		return len(t) > len("http://")
	}
	if strings.HasPrefix(lower, "https://") {
		return len(t) > len("https://")
	}
	return false
}

// previewOccurrenceList 取 occurrences:只有严格是数组且与 tags 等长才生效(462/526 同款);
// 其余情况(缺省、非数组、长度不对)整份忽略,按同名标签的出现次序回退。
func previewOccurrenceList(raw any, n int) []any {
	arr, ok := raw.([]any)
	if !ok || len(arr) != n {
		return nil
	}
	return arr
}

// previewOccurrenceAt 取某一项的 occurrence:正数向下取整(526 接受 1.9 → 1、0.2 → 0);
// 非数字 / 负数 / 缺项按 fallback(该标签在本次请求里是第几次出现,从 0 数)。
// 极大的值不必精确转 int,超过任何实际节点数即可。
func previewOccurrenceAt(arr []any, index, fallback int) int {
	if arr == nil || index < 0 || index >= len(arr) {
		return fallback
	}
	f, ok := arr[index].(float64)
	if !ok || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return fallback
	}
	if f >= 1_000_000 {
		return 1_000_000
	}
	return int(math.Floor(f))
}

// previewTestURL 取请求里的 testUrl:只认合法的 http(s) 地址(与测速任务同一口径),
// 没传 / 非字符串 / 不合法时沿用档案里的测速地址(526 实测:非法 testUrl 不报错,回落默认)。
func previewTestURL(raw any, fallback string) string {
	s, ok := raw.(string)
	if !ok {
		return fallback
	}
	s = strings.TrimSpace(s)
	if !validJobURL(s) {
		return fallback
	}
	return s
}

func (h *handlers) nodes(w http.ResponseWriter, r *http.Request) {
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if rerr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(rerr, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		httpx.Error(w, http.StatusBadRequest, rerr.Error())
		return
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = []byte("{}")
	}
	// 511 先解成 map[string]interface{}:顶层数组/标量的 Go 类型错误文案要与上游逐字一致。
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	previewBody := false
	for _, k := range []string{"url", "urls", "content", "loginId", "urlEntries"} {
		v, ok := env[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case string:
			if x != "" {
				previewBody = true
			}
		case []any:
			if len(x) > 0 {
				previewBody = true
			}
		default:
			previewBody = true
		}
	}
	if !previewBody {
		jv, has := env["jobs"]
		arr, ok := jv.([]any)
		if !has || !ok || len(arr) == 0 {
			httpx.Error(w, http.StatusBadRequest, "jobs must be a non-empty array")
			return
		}
		if len(arr) > 1000 {
			httpx.Error(w, http.StatusBadRequest, "too many targets (max 1000)")
			return
		}
		for _, it := range arr {
			obj, ok := it.(map[string]any)
			if !ok {
				httpx.Error(w, http.StatusBadRequest, "jobs[] must be { tag, url?, record? }")
				return
			}
			tag, ok := obj["tag"].(string)
			if !ok || tag == "" || len([]rune(tag)) > 256 {
				httpx.Error(w, http.StatusBadRequest, "jobs[] must be { tag, url?, record? }")
				return
			}
			if uv, has := obj["url"]; has {
				us, ok := uv.(string)
				if !ok || !validJobURL(us) {
					httpx.Error(w, http.StatusBadRequest, "bad url for "+tag)
					return
				}
			}
		}
	}
	var req nodesReq
	if err := json.Unmarshal(raw, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	var (
		built *singbox.Built
		jobs  []probe.Job
		err   error
		// 预览里没找到的目标(原名 / 同名序号越界):526 的临时测速返回带 error:"not found"
		previewMissing []bool
	)
	if req.isPreview() {
		if len(req.Tags) == 0 {
			httpx.Error(w, http.StatusBadRequest, "tags must be a non-empty array")
			return
		}
		if len(req.Tags) > 100 {
			httpx.Error(w, http.StatusBadRequest, "too many targets (max 100)")
			return
		}
		src := subs.Source{URL: req.URL, URLs: req.URLs, URLEntries: req.URLEntries, Content: req.Content, UserAgent: req.UserAgent, LoginID: req.LoginID}
		nodes, err := h.Subs.PreviewNodes(ctx, src, req.Name, req.RenameOptions)
		if err != nil {
			fail(w, err, "解析订阅失败")
			return
		}
		ov, nodeTags, err := singbox.PreviewOverrideTagged(nodes, req.NodeDNS, req.Name)
		if err != nil {
			fail(w, err, "准备测速失败")
			return
		}
		if built, err = h.Gen.BuildWith(ctx, ov); err != nil {
			fail(w, err, "生成配置失败")
			return
		}
		// 526:tags 里是预览表显示的原名(originalTag),occurrences 是它在同名里的序号。
		// 按预览节点的顺序(与预览表 / PreviewEntry 一致)取对应节点在临时配置里的 tag。
		byOriginal := make(map[string][]string, len(nodes))
		for i := range nodes {
			orig := nodes[i].OriginalTag
			if orig == "" {
				orig = nodes[i].Tag
			}
			byOriginal[orig] = append(byOriginal[orig], nodeTags[i])
		}
		fallbackURL := h.testURL(ctx)
		u := previewTestURL(req.TestURL, fallbackURL)
		exp := h.testExpected(ctx) // 预览测的就是全局地址:可接受状态码与已保存节点同一套
		previewMissing = make([]bool, len(req.Tags))
		occList := previewOccurrenceList(req.Occurrences, len(req.Tags))
		seenRequested := make(map[string]int, len(req.Tags))
		for i, t := range req.Tags {
			fallback := seenRequested[t]
			seenRequested[t]++
			occ := previewOccurrenceAt(occList, i, fallback)
			jobTag := ""
			if list := byOriginal[t]; occ >= 0 && occ < len(list) {
				jobTag = list[occ]
			}
			if jobTag == "" {
				previewMissing[i] = true
			}
			jobs = append(jobs, probe.Job{Tag: jobTag, URL: u, Expected: exp})
		}
	} else {
		if len(req.Jobs) == 0 {
			httpx.Error(w, http.StatusBadRequest, "jobs 不能为空")
			return
		}
		if len(req.Jobs) > probe.MaxJobs {
			httpx.Error(w, http.StatusBadRequest, "一次测的节点太多")
			return
		}
		def := h.testURL(ctx)
		// 可接受状态码只在「测的就是档案里的全局测速地址」时生效(与上游 expectedFor 一致):
		// 组自己的测速地址不改判,否则一个只对 gstatic 有效的 204 / 403 规则会把别的站点也判错。
		expected := ""
		if u := strings.TrimSpace(h.testExpected(ctx)); u != "" {
			expected = u
		}
		for _, j := range req.Jobs {
			u := strings.TrimSpace(j.URL)
			if u == "" {
				u = def
			}
			exp := ""
			if u == def {
				exp = expected
			}
			jobs = append(jobs, probe.Job{Tag: j.Tag, URL: u, Expected: exp})
		}
		// 已保存的节点不在这里生成配置:内核测得了就不需要它,只有回退到临时实例时才生成(runStored)。
	}

	opt := probe.Options{Timeout: clampTestTimeout(timeoutOf(req.TimeoutMs))}

	// 预览的节点还没保存,不进历史;测速走临时实例(上游同样只在预览 / 内核测不了时才自己起实例)。
	if req.isPreview() {
		tags := make([]string, len(jobs))
		for i, j := range jobs {
			tags[i] = j.Tag
		}
		m := probe.Subset(built.Config, tags)
		res, err := h.Runner.Run(ctx, m, jobs, opt)
		if err != nil {
			fail(w, err, "测速失败")
			return
		}
		for i, missing := range previewMissing {
			if missing && i < len(res) {
				res[i] = probe.Result{Reason: "not-found", Error: "not found"}
			}
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"results": res})
		return
	}

	if req.Progress {
		h.streamStored(w, r, jobs, opt, req.Jobs, req.HistoryScope)
		return
	}
	res, err := h.runStored(ctx, jobs, opt, nil)
	if err != nil {
		fail(w, err, "测速失败")
		return
	}
	out := map[string]any{"results": res}
	if rec := h.record(ctx, req.Jobs, res); rec != nil {
		addRecorded(out, rec, req.HistoryScope)
	}
	httpx.JSON(w, http.StatusOK, out)
}

// 手动测速与上游一致:先交给正在运行的内核测(GET /proxies/<名>/delay),内核测不了才回退到临时实例。
// 内核那边 15 秒内同一节点 / 同一地址的结果会复用(interval=15000、force=false),所以连点几次数值稳定,
// 也不会像临时实例那样为每个节点重付一次冷启动的 DNS / 拨号开销。
const (
	// 与上游 engine 的 KERNEL_REUSE_MS 一致:15 秒内刚测过的同一节点直接复用内核结果。
	kernelTestInterval = 15 * time.Second
	// 同时交给内核几个(上游 KERNEL_REQUESTS):内核自己按 interactive 档排队,不用我们在外面堆并发。
	kernelTestRequests = 6
	kernelTestPriority = "interactive"
)

// runStored 测一批已保存的节点(与上游 v0.1.511 同一套):
//  1. 内核里有的节点交给内核测(GET /proxies/<名>/delay,force=false、15 秒去重、interactive 档);
//  2. 内核没在跑 / 内核里没有这个节点时,才回退到临时 sing-box 实例。
//
// 不能一律用临时实例:那是另一个进程,每个节点都要重付一次冷启动的 DNS / 拨号,数值会比内核高出一大截,
// 也没有内核那份「刚测过就直接用」的缓存,连点几次结果乱跳。
func (h *handlers) runStored(ctx context.Context, jobs []probe.Job, opt probe.Options, onDone func(int)) ([]probe.Result, error) {
	res := make([]probe.Result, len(jobs))
	timeout := clampTestTimeout(opt.Timeout)
	done := func(i int) {
		if onDone != nil {
			onDone(i)
		}
	}

	pending := make([]int, 0, len(jobs))
	var target controllerproxy.Target
	kernelOK := false
	if h.Kernel != nil {
		if t, err := h.Kernel(); err == nil {
			target, kernelOK = t, true
		}
	}
	if !kernelOK {
		for i := range jobs {
			pending = append(pending, i)
		}
	} else {
		var mu sync.Mutex
		sem := make(chan struct{}, kernelTestRequests)
		var wg sync.WaitGroup
		for i := range jobs {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int) {
				defer wg.Done()
				defer func() { <-sem }()
				out, err := singbox.KernelDelayAt(ctx, target.Addr, target.Secret, jobs[i].Tag, singbox.DelayOptions{
					URL:      jobs[i].URL,
					Timeout:  timeout,
					Interval: kernelTestInterval,
					Priority: kernelTestPriority,
					Expected: jobs[i].Expected,
				})
				if err != nil {
					mu.Lock()
					pending = append(pending, i)
					mu.Unlock()
					return
				}
				var r probe.Result
				switch {
				case out.Passed():
					ms := int(out.Delay / time.Millisecond)
					if ms < 1 {
						ms = 1
					}
					r = probe.Result{OK: true, Ms: ms, Reused: out.Reused}
				case out.Status == http.StatusGatewayTimeout:
					r = probe.Result{Error: "超时", Reason: "timeout", Reused: out.Reused}
				case out.Status == http.StatusServiceUnavailable:
					// 内核只说「测速失败」,具体原因分不出来(与上游一致);状态码不符也走这里。
					r = probe.Result{Error: kernelFailureText(out.ErrorText), Reason: "error", Reused: out.Reused}
				default:
					// 404(内核里没有 / 刚被删)和其它状态码都交给临时实例,和上游「内核里没有就走测速实例」一致。
					mu.Lock()
					pending = append(pending, i)
					mu.Unlock()
					return
				}
				mu.Lock()
				res[i] = r
				mu.Unlock()
				done(i)
			}(i)
		}
		wg.Wait()
	}

	if len(pending) == 0 {
		return res, nil
	}
	sort.Ints(pending)
	built, err := h.Gen.Build(ctx)
	if err != nil {
		// 内核已经测到的结果仍然有效;一条都没有才算整体失败。
		if kernelOK && len(pending) < len(jobs) {
			for _, i := range pending {
				res[i] = probe.Result{Error: "无法回退到临时实例", Reason: "invalid"}
				done(i)
			}
			return res, nil
		}
		return nil, err
	}
	subJobs := make([]probe.Job, len(pending))
	tags := make([]string, len(pending))
	for k, i := range pending {
		subJobs[k], tags[k] = jobs[i], jobs[i].Tag
	}
	m := probe.Subset(built.Config, tags)
	subOpt := opt
	subOpt.OnDone = func(k int) { done(pending[k]) }
	sub, err := h.Runner.Run(ctx, m, subJobs, subOpt)
	if err != nil {
		if kernelOK && len(pending) < len(jobs) {
			for _, i := range pending {
				res[i] = probe.Result{Error: "临时实例起不来", Reason: "invalid"}
				done(i)
			}
			return res, nil
		}
		return nil, err
	}
	for k, i := range pending {
		res[i] = sub[k]
	}
	return res, nil
}

// clampTestTimeout 把一次测速的超时夹到面板允许的范围(与上游一致:默认 5 秒、1 – 30 秒)。
func clampTestTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		d = probe.DefaultTimeout
	}
	if d < time.Second {
		d = time.Second
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// kernelFailureText 把内核 503 的说明收成一句能直接显示的短句;内核那句英文原文对用户没有信息量。
func kernelFailureText(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" || strings.Contains(strings.ToLower(msg), "error occurred in the delay test") {
		return "连接失败"
	}
	if len([]rune(msg)) > 200 {
		msg = string([]rune(msg)[:200])
	}
	return msg
}

// isFailedReason 报告这个原因算「真测过但没通」,要记一笔 delay=0;not-found / invalid 这种没测的不记。
func isFailedReason(reason string) bool {
	switch reason {
	case "timeout", "refused", "failed", "error", "closed", "dns", "ech-dns", "tls", "unreachable", "resource", "status", "forbidden", "rate_limited":
		return true
	}
	return false
}

// recordOutcome 是一次测速记录的结果。
type recordOutcome struct {
	history           latencyhistory.History
	changed           latencyhistory.History
	updatedAt         int64
	previousUpdatedAt int64
}

// addRecorded 按请求的 historyScope 把记录结果放进响应(516):
//   - "batch":只回本次变了的名字(完整样本列表)+ historyScope/previousUpdatedAt/updatedAt;
//   - "none":不回 history,只回 historyScope/previousUpdatedAt/updatedAt;
//   - 缺省或其它值:整份 history + updatedAt(与旧形状兼容,多了 updatedAt)。
func addRecorded(out map[string]any, rec *recordOutcome, scope string) {
	if rec == nil {
		return
	}
	switch scope {
	case "batch":
		out["history"] = rec.changed
		out["historyScope"] = "batch"
		out["previousUpdatedAt"] = rec.previousUpdatedAt
		out["updatedAt"] = rec.updatedAt
	case "none":
		out["historyScope"] = "none"
		out["previousUpdatedAt"] = rec.previousUpdatedAt
		out["updatedAt"] = rec.updatedAt
	default:
		out["history"] = rec.history
		out["updatedAt"] = rec.updatedAt
	}
}

// record 把已保存节点的测速结果记进延迟历史;不记(没接历史 / 写盘失败)返回 nil,
// 但「没有一条可记」(全是 record=false / not-found)仍返回结果——516 起整份响应也带 history 和 updatedAt。
// 测速本身已经成功,记历史失败不该让它整体失败。
// 只记真测过的:通了记耗时(至少 1),超时 / 被拒 / 失败记 0;invalid / not-found 这类「根本没测」的不记。
// 内核 15 秒去重复用的结果(reused=true)同样要记:这个结果可能是内核后台健康检查刚测出来的,
// 面板的延迟历史里还没有这一笔;跳过会让面板继续显示上一次的旧值(第一次手动测速后卡片残留旧成功数/旧延迟)。
// 节点组经临时实例测出来的结果不知道当时选中了哪个节点,所以这里的样本不带 node(内核同步来的带)。
func (h *handlers) record(ctx context.Context, jobs []storedJob, res []probe.Result) *recordOutcome {
	if h.History == nil || len(jobs) == 0 || len(res) != len(jobs) {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var entries []latencyhistory.Item
	for i, j := range jobs {
		if j.Record != nil && !*j.Record {
			continue
		}
		r := res[i]
		delay := 0
		switch {
		case r.OK:
			delay = r.Ms
			if delay < 1 {
				delay = 1
			}
		case isFailedReason(r.Reason):
		default:
			continue
		}
		// 手动测速记的样本一律带 src=probe(上游 v0.1.511 的口径:内核定时测的同步进来时不带 src),
		// 并带上实际测的地址 / 期望状态(511 节点样本的形状:没有 url 的旧样本前端按地址过滤时会被忽略)。
		smp := latencyhistory.Sample{Time: now, Delay: delay, Src: "probe"}
		if u := strings.TrimSpace(j.URL); u != "" {
			smp.URL = u
			exp := strings.TrimSpace(j.Expected)
			smp.Expected = &exp
		}
		entries = append(entries, latencyhistory.Item{Name: j.Tag, Sample: smp})
	}
	out, err := h.History.RecordWithInfo(ctx, entries)
	if err != nil {
		return nil
	}
	if out.History == nil {
		out.History = latencyhistory.History{}
	}
	if out.Changed == nil {
		out.Changed = latencyhistory.History{}
	}
	return &recordOutcome{
		history:           out.History,
		changed:           out.Changed,
		updatedAt:         out.UpdatedAt,
		previousUpdatedAt: out.PreviousUpdatedAt,
	}
}

// streamStored 回 NDJSON:每测完一个任务一行 {"done":[下标]},最后一行是 {"results":[...]}(出错则 {"error":"..."})。
func (h *handlers) streamStored(w http.ResponseWriter, r *http.Request, jobs []probe.Job, opt probe.Options, stored []storedJob, historyScope string) {
	var mu sync.Mutex
	wrote := false
	fl, _ := w.(http.Flusher)
	line := func(v any) {
		b, _ := json.Marshal(v)
		if !wrote {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			wrote = true
		}
		_, _ = w.Write(append(b, '\n'))
		if fl != nil {
			fl.Flush()
		}
	}
	onDone := func(i int) {
		mu.Lock()
		defer mu.Unlock()
		line(map[string]any{"done": []int{i}})
	}
	// 516 对照(462/526 同):开流先报一行空 done,让客户端立刻拿到响应头与首行。
	mu.Lock()
	line(map[string]any{"done": []int{}})
	mu.Unlock()
	res, err := h.runStored(r.Context(), jobs, opt, onDone)
	mu.Lock()
	defer mu.Unlock()
	if err != nil {
		if !wrote { // 还没开始写:按普通错误回,状态码有意义
			fail(w, err, "测速失败")
			return
		}
		msg := err.Error()
		if errors.Is(err, probe.ErrNoSingBox) {
			msg = "找不到 sing-box 可执行文件,无法测速"
		}
		line(map[string]any{"error": msg})
		return
	}
	out := map[string]any{"results": res}
	if rec := h.record(r.Context(), stored, res); rec != nil {
		addRecorded(out, rec, historyScope)
	}
	line(out)
}

type chainReq struct {
	Link      string   `json:"link"`
	Upstream  string   `json:"upstream"`
	TestURL   string   `json:"testUrl"`
	TimeoutMs int      `json:"timeoutMs"`
	IPURLs    []string `json:"ipUrls"`
}

// IP 信息接口的白名单:前端设置里能选的三家。后端只放行这几个主机,免得「出口 IP」功能变成能让路由器
// 经任意线路去请求任意地址的入口。正文最多交回 16 KiB,和前端类型 OpenboxChainLatencyResult.ip 的约定一致。
var ipHosts = map[string]bool{"ip.net.coffee": true}

const (
	maxIPURLs = 5
	ipBodyMax = 16 << 10
)

// normalizeIPURLs 校验并去重 ipUrls:必须是 https、主机在白名单里、没有账号、端口只能是 443。
// 错误信息里要带「ipUrls」:前端靠它认出「后端的白名单和这边对不上」,丢掉 IP 信息后重测一次。
func normalizeIPURLs(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range list {
		raw = strings.TrimSpace(raw)
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.User != nil || !ipHosts[strings.ToLower(u.Hostname())] || (u.Port() != "" && u.Port() != "443") {
			return nil, errors.New("IP 信息接口仅支持 Net.Coffee")
		}
		u.Fragment = ""
		u.Host = strings.ToLower(u.Hostname()) // 主机名不分大小写、默认端口 443 省掉,「同一个地址」才能去重
		key := u.String()
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	if len(out) > maxIPURLs {
		return nil, errors.New("ipUrls 最多 5 个")
	}
	return out, nil
}

func decodeChainReq(raw []byte) (chainReq, string) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = []byte("{}")
	}
	// 511 解成 map[string]interface{}:顶层数组/标量的 Go 类型错误文案要与上游逐字一致。
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return chainReq{}, err.Error()
	}
	str := func(k string) string {
		v, _ := env[k].(string)
		return v
	}
	var req chainReq
	req.Link, req.Upstream, req.TestURL = str("link"), str("upstream"), str("testUrl")
	if f, ok := env["timeoutMs"].(float64); ok {
		req.TimeoutMs = int(f)
	}
	if arr, ok := env["ipUrls"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				req.IPURLs = append(req.IPURLs, s)
			} else {
				req.IPURLs = append(req.IPURLs, fmt.Sprint(x))
			}
		}
	}
	return req, ""
}

// probeableOutbound 返回配置里 tag 对应的可测出站(节点 / 链式节点);组和内置直连、拒绝不算。
func probeableOutbound(cfg map[string]any, tag string) map[string]any {
	for _, k := range []string{"outbounds", "endpoints"} {
		list, _ := cfg[k].([]any)
		for _, item := range list {
			m, _ := item.(map[string]any)
			if m == nil {
				continue
			}
			t, _ := m["tag"].(string)
			if t != tag {
				continue
			}
			typ, _ := m["type"].(string)
			switch typ {
			case "selector", "urltest", "fallback", "loadbalance", "direct", "block":
				return nil
			}
			return m
		}
	}
	return nil
}

func probeableNode(cfg map[string]any, leaf string) bool { return probeableOutbound(cfg, leaf) != nil }

// maxChainProbeDepth 是链式代理测速时顺着上游 detour 往下落的最大层数(462 api/node-latency.mjs
// upstreamOutbounds / 511 同为 8 层,超过报「上游的链式代理嵌套太深」)。
const maxChainProbeDepth = 8

// chainProxyUpstreams 从档案里取启用的链式代理名 → 上游(detour)。和 462 chainNodes 一样只要解析得出节点的。
func chainProxyUpstreams(prof map[string]any) map[string]string {
	out := map[string]string{}
	list, _ := prof["chainProxies"].([]any)
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok || m == nil {
			continue
		}
		if en, has := m["enabled"].(bool); has && !en {
			continue
		}
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		up, _ := m["upstream"].(string)
		up = strings.TrimSpace(up)
		if name == "" || up == "" {
			continue
		}
		link, _ := m["link"].(string)
		if _, err := sub.ParseChainNode(link); err != nil {
			continue
		}
		out[name] = up
	}
	return out
}

// resolveProbeUpstream 对应 462 api/node-latency.mjs upstreamOutbounds(511 同):
// 先看上游此刻选中的节点;上游本身是链式代理时顺着它的 detour 再落一层(最多 8 层),
// 直到落到不是链式代理的节点。leaf 是最终经手的第一层节点(via 用),errMsg 是 409 的原文。
func resolveProbeUpstream(cfg map[string]any, chains map[string]string, upstream string) (leaf, errMsg string) {
	name := upstream
	for depth := 0; depth < maxChainProbeDepth; depth++ {
		cur := ResolveVia(cfg, name)
		var detour string
		if ob := probeableOutbound(cfg, cur); ob != nil {
			detour, _ = ob["detour"].(string)
		} else if up, ok := chains[cur]; ok {
			// 核心可能把成环 / 上游无效的链式节点从配置里剔掉,但它仍是可测的节点(462 nodeByTag 也收)
			detour = up
		} else {
			return "", fmt.Sprintf("上游「%s」此刻落在「%s」,不是可以测的节点", name, cur)
		}
		if depth == 0 {
			leaf = cur
		}
		detour = strings.TrimSpace(detour)
		if detour == "" {
			return leaf, ""
		}
		name = detour
	}
	return "", "上游的链式代理嵌套太深"
}

func (h *handlers) chain(w http.ResponseWriter, r *http.Request) {
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if rerr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(rerr, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		httpx.Error(w, http.StatusBadRequest, rerr.Error())
		return
	}
	req, derr := decodeChainReq(raw)
	if derr != "" {
		httpx.Error(w, http.StatusBadRequest, derr)
		return
	}
	req.Link, req.Upstream = strings.TrimSpace(req.Link), strings.TrimSpace(req.Upstream)
	if _, err := sub.ParseChainNode(req.Link); err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "没有解析出可用的节点") {
			msg = sub.ErrUnrecognized.Error()
		}
		httpx.Error(w, http.StatusBadRequest, msg)
		return
	}
	if req.Upstream == "" || len([]rune(req.Upstream)) > 64 {
		httpx.Error(w, http.StatusBadRequest, "还没有选上游")
		return
	}
	ipURLs, err := normalizeIPURLs(req.IPURLs)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	base, err := h.Gen.Build(ctx)
	if err != nil {
		fail(w, err, "生成配置失败")
		return
	}
	prof, _ := h.Profiles.Get(ctx)
	leaf, upErr := resolveProbeUpstream(base.Config, chainProxyUpstreams(prof), req.Upstream)
	if upErr != "" {
		httpx.Error(w, http.StatusConflict, upErr)
		return
	}
	ov, err := singbox.ChainOverride(chainProbeTag, req.Link, req.Upstream)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	built, err := h.Gen.BuildWith(ctx, ov)
	if err != nil {
		fail(w, err, "生成配置失败")
		return
	}
	u := strings.TrimSpace(req.TestURL)
	if u == "" {
		u = h.testURL(ctx)
	}
	m := probe.Subset(built.Config, []string{chainProbeTag})
	if !m.Has(chainProbeTag) {
		// 核心把它丢了(上游不存在、成环、协议生成不出出站):没有更具体的原因可报
		httpx.Error(w, http.StatusBadRequest, "这条链式代理生成不出出站,请检查上游是否存在、是否成环")
		return
	}
	// 测速和 IP 地区同一次起内核、并行跑;IP 这一项按 ipUrls 的顺序试到第一个成功
	jobs := []probe.Job{{Tag: chainProbeTag, URL: u}}
	if len(ipURLs) > 0 {
		jobs = append(jobs, probe.Job{Tag: chainProbeTag, URL: ipURLs[0], Capture: ipBodyMax, Fallback: ipURLs[1:]})
	}
	res, err := h.Runner.Run(ctx, m, jobs, probe.Options{Timeout: timeoutOf(req.TimeoutMs)})
	if err != nil {
		fail(w, err, "测速失败")
		return
	}
	out := map[string]any{"via": leaf, "ok": res[0].OK}
	if len(res) > 1 {
		if res[1].OK {
			out["ip"] = map[string]any{"ok": true, "url": res[1].URL, "body": res[1].Body}
		} else {
			out["ip"] = map[string]any{"ok": false, "error": res[1].Error}
		}
	}
	if res[0].OK {
		out["ms"] = res[0].Ms
	} else {
		out["error"] = res[0].Error
		if res[0].Reason != "" {
			out["reason"] = res[0].Reason
		}
	}
	httpx.JSON(w, http.StatusOK, out)
}

// ResolveVia 静态地找出上游「此刻选中的节点」:selector 取 default(没有取第一个成员),urltest 取第一个成员,
// 逐层往下,直到不是组。没有运行中的内核,这只是配置里的默认选择;内核启用后(service 条目)应改读控制接口。
func ResolveVia(cfg map[string]any, tag string) string {
	byTag := map[string]map[string]any{}
	list, _ := cfg["outbounds"].([]any)
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			if t, _ := m["tag"].(string); t != "" {
				byTag[t] = m
			}
		}
	}
	cur := tag
	for i := 0; i < 16; i++ {
		m, ok := byTag[cur]
		if !ok {
			return cur
		}
		typ, _ := m["type"].(string)
		if typ != "selector" && typ != "urltest" {
			return cur
		}
		next, _ := m["default"].(string)
		members, _ := m["outbounds"].([]any)
		if next == "" && len(members) > 0 {
			next, _ = members[0].(string)
		}
		if next == "" {
			return cur
		}
		cur = next
	}
	return cur
}
