// Package subscriptions 实现 /api/openbox/subscriptions*(订阅 CRUD、排序、刷新、预览、节点分享;login 暂不支持)。
package subscriptions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/apikeys"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

const maxBody = 16 << 20 // 粘贴的节点内容可能较大

// PendingFunc 判断「配置改了、内核还没用上」。内核没在运行、或判断不了时返回 (false, nil)——
// 与服务状态的 pendingRestart 同一个口径(main.go 用同一个 *singbox.Applied 接进来)。
type PendingFunc func(ctx context.Context) (pending bool, reasons []string)

// PendingDetailsFunc 是带明细码的 PendingFunc(对齐 526 订阅 applied 的 pendingRestart.details)。
type PendingDetailsFunc func(ctx context.Context) (pending bool, reasons []string, details []string)

// DeployedNodesFunc 给出「已部署进内核的节点名集合」,用来算 kernelStale。
type DeployedNodesFunc func(ctx context.Context) (map[string]struct{}, error)

// RuntimeFunc 告诉接口「内核此刻在不在跑、有没有已部署的配置」。两个都不成立时,订阅的动作只写进了档案,
// 说「已生效」是假的:上游 v0.1.509 的 applied 用 skipped=not-running / not-deployed 表达这件事,
// 面板据此提示「已保存」而不是「已生效」。为空 = 判断不了,退回只看 pending。
type RuntimeFunc func(ctx context.Context) (running bool, deployed bool)

// ApplyResult 是一次在线热更新(hotapply.Service.RunNow)的返回摘要;对齐 462 的 appliedSummary + 511 增量。
type ApplyResult struct {
	OK      bool
	Changed int
	Skipped string
	Message string
	Reason  string
}

// ApplyFunc 把此刻的节点在线换进内核(不重启内核)。异步攒批之外,订阅动作在返回前同步跑一轮,
// 让刷新响应带着真实的 applied.changed/ok,与 462 applyIfChanged / 511 口径一致。
type ApplyFunc func(ctx context.Context) ApplyResult

// Deps 是本分组的依赖。
type Deps struct {
	Subs           *subs.Service
	Pending        PendingFunc        // 为空 = 保存 / 刷新的返回里不带 applied
	PendingDetails PendingDetailsFunc // 非空时优先用(带 pendingRestart.details)
	Runtime        RuntimeFunc        // 为空 = applied 里不带 skipped
	Apply          ApplyFunc          // 为空 = 不在这里同步在线更新(只有单测/未装配时)
	// DeployedNodes 返回已部署配置里的节点名集合;为空时列表接口不算 kernelStale。
	DeployedNodes DeployedNodesFunc
	// UpdatesWait 是 updates 长轮询最长挂多久,0 = 20 秒(面板那边 25 秒没回就掐掉重来)。
	UpdatesWait time.Duration
	// Audit / SecretsEnabled 和共享服务器 reveal 同一套:查看订阅登录密码记审计、要求开着访问密码。
	Audit          func(apikeys.AuditEntry)
	SecretsEnabled func() bool
}

type handlers struct {
	s              *subs.Service
	pending        PendingFunc
	pendingDetails PendingDetailsFunc
	runtime        RuntimeFunc
	apply          ApplyFunc
	deployed       DeployedNodesFunc
	wait           time.Duration
	audit          func(apikeys.AuditEntry)
	secretsEnabled func() bool
}

// applied 是保存 / 刷新之后「内核用上没有」:订阅的动作从不自动重启内核(重启会断开连接,什么时候重启由
// 用户决定)。节点变了先同步做一次在线更新:RunNow 成功 ok=true、changed 是换了的出站数;失败 ok=false、
// message 写原因、reason 写原因码。pendingRestart 是最终仍在等重启的原因(511 增量),面板按它提示
// 「重启内核后生效」;details 是更细的明细码(526 增量)。
// skipped 表示「连核心里都还没这份配置」:not-running(内核没在跑)/ not-deployed(还没有已部署配置),
// 这时面板只说「已保存」。
type applied struct {
	OK             bool           `json:"ok"`
	Changed        int            `json:"changed"`
	Skipped        string         `json:"skipped,omitempty"`
	Message        string         `json:"message,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	PendingRestart pendingRestart `json:"pendingRestart"`
}

type pendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
	Details []string `json:"details,omitempty"`
}

// saved 在 subs.SaveResult 之外多带一个 applied(没有就不出现这个键)。
type saved struct {
	subs.SaveResult
	Applied *applied `json:"applied,omitempty"`
}

func (h *handlers) pendingState(ctx context.Context) (bool, []string, []string) {
	if h.pendingDetails != nil {
		pending, reasons, details := h.pendingDetails(ctx)
		if reasons == nil {
			reasons = []string{}
		}
		return pending, reasons, details
	}
	if h.pending != nil {
		pending, reasons := h.pending(ctx)
		if reasons == nil {
			reasons = []string{}
		}
		return pending, reasons, nil
	}
	return false, []string{}, nil
}

// appliedFor 是 462 applyIfChanged 的同一口径:节点池/配置变了才走在线热更新并生成 applied。
// 没有接判断依赖(单测 / 未装配)时返回 nil,响应里不带 applied。
func (h *handlers) appliedFor(ctx context.Context, changed bool) *applied {
	if !changed || (h.pending == nil && h.pendingDetails == nil && h.runtime == nil && h.apply == nil) {
		return nil
	}
	// 内核没在跑、或压根还没有已部署的配置:这次改动只落在档案里,给 skipped 让面板说「已保存」。
	if h.runtime != nil {
		if running, deployed := h.runtime(ctx); !running || !deployed {
			skip := "not-running"
			if running {
				skip = "not-deployed"
			}
			return &applied{OK: false, Skipped: skip}
		}
	}
	ap := applied{OK: true}
	if h.apply != nil {
		// 462:订阅动作返回前 applyIfChanged → applyNow(在线换出站,不重启内核);
		// 这样才能把本次是否换了节点、换成功没有如实告诉面板,而不是先回成功再由后台补失败。
		r := h.apply(ctx)
		ap.OK, ap.Changed, ap.Skipped, ap.Message, ap.Reason = r.OK, r.Changed, r.Skipped, r.Message, r.Reason
	}
	pending, reasons, details := h.pendingState(ctx)
	if h.apply == nil {
		// 单测 / 未接热更新时保持旧口径:没有在线应用就不算 ok。
		ap.OK = !pending
	}
	ap.PendingRestart = pendingRestart{Pending: pending, Reasons: reasons}
	if pending && len(details) > 0 {
		ap.PendingRestart.Details = details
	}
	return &ap
}

// withApplied 给保存 / 刷新的结果补上 applied。节点池没变、或没接判断时原样返回。
func (h *handlers) withApplied(ctx context.Context, res *subs.SaveResult) any {
	if res == nil {
		return res
	}
	ap := h.appliedFor(ctx, res.Changed)
	if ap == nil {
		return res
	}
	return saved{SaveResult: *res, Applied: ap}
}

// Register 把本分组的接口挂到 mux 上。字面路径(preview / login / node-share / order)比 {id} 优先。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Subs, pending: d.Pending, pendingDetails: d.PendingDetails, runtime: d.Runtime, apply: d.Apply, deployed: d.DeployedNodes, wait: d.UpdatesWait,
		audit: d.Audit, secretsEnabled: d.SecretsEnabled}
	if h.wait <= 0 {
		h.wait = 20 * time.Second
	}
	mux.HandleFunc("/api/openbox/subscriptions", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.list, http.MethodPost: h.create,
	}))
	mux.HandleFunc("/api/openbox/subscriptions/preview", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.preview, http.MethodPut: h.patch}))
	mux.HandleFunc("/api/openbox/subscriptions/login", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.login}))
	mux.HandleFunc("/api/openbox/subscriptions/node-share", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.nodeShare}))
	mux.HandleFunc("/api/openbox/subscriptions/updates", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.updates}))
	mux.HandleFunc("/api/openbox/subscriptions/order", httpx.Methods(map[string]http.HandlerFunc{http.MethodPut: h.order}))
	mux.HandleFunc("/api/openbox/subscriptions/{id}", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPatch: h.patch, http.MethodDelete: h.delete,
	}))
	mux.HandleFunc("/api/openbox/subscriptions/{id}/refresh", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.refresh}))
	mux.HandleFunc("/api/openbox/subscriptions/{id}/reveal", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.revealPassword}))
}

// decode 读请求体为 JSON 对象。字段逐个检查(parse),这样能区分「没传」和「传了 null」。
func decode(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return nil, false
		}
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	trimmed := bytes.TrimSpace(body)
	raw := map[string]any{}
	if len(trimmed) == 0 {
		// 511:空请求体当空对象,由后续必填项校验给文案。
		return raw, true
	}
	// 511 用 json.Unmarshal:语法错误原样返回 Go 的文案;顶层不是对象统一报 body must be a JSON object。
	if err := json.Unmarshal(trimmed, new(json.RawMessage)); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	if trimmed[0] != '{' {
		httpx.Error(w, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	if raw == nil {
		httpx.Error(w, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	return raw, true
}

func str(raw map[string]any, k string) (*string, bool) {
	v, ok := raw[k]
	if !ok || v == nil {
		return nil, true
	}
	s, isStr := v.(string)
	if !isStr {
		return nil, false
	}
	return &s, true
}

func obj(raw map[string]any, k string) (m map[string]any, set bool, ok bool) {
	v, has := raw[k]
	if !has {
		return nil, false, true
	}
	if v == nil {
		return nil, true, true
	}
	m, isObj := v.(map[string]any)
	return m, true, isObj
}

// parseOptionalProxyOutboundField 解析可选的 proxyOutbound：nil/缺省 = 没传，字符串按 trim 后返回，
// 类型或长度不对返回给用户看的错误文案（对齐 512）。
func parseOptionalProxyOutboundField(raw map[string]any) (*string, string) {
	v, has := raw["proxyOutbound"]
	if !has || v == nil {
		return nil, ""
	}
	s, ok := v.(string)
	if !ok {
		return nil, "proxyOutbound must be a string"
	}
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 128 {
		return nil, "proxyOutbound length exceeds limit"
	}
	return &s, ""
}

// parse 把原始 JSON 转成 subs.Input 和预览用的来源。
func parse(w http.ResponseWriter, raw map[string]any, create bool) (subs.Input, subs.Source, bool) {
	fail := func(msg string) (subs.Input, subs.Source, bool) {
		httpx.Error(w, http.StatusBadRequest, msg)
		return subs.Input{}, subs.Source{}, false
	}
	var in subs.Input
	var src subs.Source
	// 511 的预览/创建接口对非字符串的可选字段按「没传」处理(如 url:123 / name:123)，
	// 不在字段类型上返回 400；真正缺失必填项时由 normalizeSource / Create 报对应文案。
	optStr := func(k string) *string {
		v, ok := raw[k].(string)
		if !ok {
			return nil
		}
		return &v
	}
	in.Name = optStr("name")
	u := optStr("url")
	c := optStr("content")
	ua := optStr("userAgent")
	lid := optStr("loginId")
	if u != nil {
		src.URL = *u
	}
	if c != nil {
		src.Content = *c
	}
	if lid != nil {
		src.LoginID = *lid
	}
	if ua != nil {
		src.UserAgent = *ua
		in.UserAgent = ua
	}
	if v, ok := raw["urls"]; ok && v != nil {
		arr, isArr := v.([]any)
		if !isArr {
			return fail("urls 必须是字符串数组")
		}
		for _, e := range arr {
			s, isStr := e.(string)
			if !isStr {
				return fail("urls 必须是字符串数组")
			}
			src.URLs = append(src.URLs, s)
		}
	}
	if v, ok := raw["urlEntries"]; ok && v != nil {
		arr, isArr := v.([]any)
		if !isArr {
			return fail("urlEntries 必须是数组")
		}
		for _, e := range arr {
			m, isObj := e.(map[string]any)
			if !isObj {
				return fail("urlEntries 的每一项必须是对象")
			}
			us, isStr := m["url"].(string)
			if !isStr {
				return fail("urlEntries 的 url 必须是字符串")
			}
			en := true
			if ev, has := m["enabled"]; has && ev != nil {
				b, isBool := ev.(bool)
				if !isBool {
					return fail("urlEntries 的 enabled 必须是布尔值")
				}
				en = b
			}
			src.URLEntries = append(src.URLEntries, subs.URLEntry{URL: us, Enabled: en})
		}
	}
	if u != nil || c != nil || len(src.URLs) > 0 || len(src.URLEntries) > 0 || src.LoginID != "" {
		cp := src
		in.Source = &cp
	}
	var ok bool
	// 511 创建口径:直连开关类型 → name/来源 → renameOptions/autoUpdate/nodeDns/其它开关。
	for _, k := range []string{"directWebsite", "directSubscription", "directNodes"} {
		v, has := raw[k]
		if !has || v == nil {
			continue
		}
		b, isBool := v.(bool)
		if !isBool {
			return fail(k + " must be a boolean")
		}
		switch k {
		case "directWebsite":
			in.DirectWebsite = &b
		case "directSubscription":
			in.DirectSubscription = &b
		default:
			in.DirectNodes = &b
		}
	}
	proxy, proxyErr := parseOptionalProxyOutboundField(raw)
	if proxyErr != "" {
		return fail(proxyErr)
	}
	in.ProxyOutbound = proxy
	if pt, ok := raw["previewToken"].(string); ok {
		in.PreviewToken = pt
	}
	src.DirectWebsite, src.DirectSubscription, src.DirectNodes = in.DirectWebsite, in.DirectSubscription, in.DirectNodes
	if proxy != nil {
		src.ProxyOutbound = *proxy
	}
	if in.Source != nil {
		cp := *in.Source
		cp.DirectWebsite, cp.DirectSubscription, cp.DirectNodes = src.DirectWebsite, src.DirectSubscription, src.DirectNodes
		cp.ProxyOutbound = src.ProxyOutbound
		in.Source = &cp
	}
	if in.NodeDNS, in.NodeDNSSet, ok = obj(raw, "nodeDns"); !ok {
		return fail("nodeDns must be an object")
	}
	if create && in.Source != nil {
		if err := subs.ValidateCreateSource(in.Name, src); err != nil {
			return fail(err.Error())
		}
	}
	// 511:renameOptions 非对象按未传处理(预览同样宽松),不在这里 400。
	if m, isObj := raw["renameOptions"].(map[string]any); isObj {
		in.Rename = m
	}
	if in.AutoUpdate, in.AutoSet, ok = obj(raw, "autoUpdate"); !ok {
		return fail("autoUpdate 必须是对象或 null")
	}
	if v, has := raw["nodeDnsAuto"]; has && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return fail("nodeDnsAuto 必须是布尔值")
		}
		in.NodeDNSAuto = &b
	}
	if v, has := raw["enabled"]; has && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return fail("enabled 必须是布尔值")
		}
		in.Enabled = &b
	}
	if v, has := raw["bandwidthCheck"]; has && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return fail("bandwidthCheck 必须是布尔值")
		}
		in.BandwidthCheck = &b
	}
	return in, src, true
}

func (h *handlers) fail(w http.ResponseWriter, err error, what string) {
	code, msg := errStatus(err, what)
	httpx.Error(w, code, msg)
}

func (h *handlers) list(w http.ResponseWriter, r *http.Request) {
	recs, err := h.s.List(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取订阅失败: "+err.Error())
		return
	}
	h.fillKernelStale(r.Context(), recs)
	// 511 的 GET /subscriptions 始终把三个直连开关序列化成显式布尔值(true=默认开)。
	// main 的 Record 用指针保存「未设置」，这里在响应副本上补成 true，匹配 511。
	for i := range recs {
		if len(recs[i].URLs) == 0 {
			if len(recs[i].URLEntries) > 0 {
				for _, e := range recs[i].URLEntries {
					if e.Enabled {
						recs[i].URLs = append(recs[i].URLs, e.URL)
					}
				}
			} else if recs[i].URL != "" {
				recs[i].URLs = []string{recs[i].URL}
			}
		}
		if recs[i].DirectWebsite == nil {
			v := true
			recs[i].DirectWebsite = &v
		}
		if recs[i].DirectSubscription == nil {
			v := true
			recs[i].DirectSubscription = &v
		}
	}
	// KernelStale 不落盘、也不进 bundle(Record 里 json:"-");列表响应现算后显式带回显式 0。
	out := make([]any, len(recs))
	for i := range recs {
		raw, err := json.Marshal(recs[i])
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, "读取订阅失败: "+err.Error())
			return
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "读取订阅失败: "+err.Error())
			return
		}
		m["kernelStale"] = recs[i].KernelStale
		out[i] = m
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"subscriptions": out})
}

// fillKernelStale 给每条订阅补上 KernelStale:本订阅的节点里有多少个还没进已部署的内核配置。
// 上游 v0.1.499 的「订阅节点尚未同步到内核」提示用它。算不出来(没接依赖 / 内核没在跑 / 读不到配置)时
// 保持 0,前端按没有处理,不误报。
func (h *handlers) fillKernelStale(ctx context.Context, recs []subs.Record) {
	if h.deployed == nil || len(recs) == 0 {
		return
	}
	deployed, err := h.deployed(ctx)
	if err != nil || deployed == nil {
		return
	}
	names, err := h.s.NodeNamesBySubscription(ctx)
	if err != nil {
		return
	}
	for i := range recs {
		stale := 0
		for _, n := range names[recs[i].ID] {
			if _, ok := deployed[n]; !ok {
				stale++
			}
		}
		recs[i].KernelStale = stale
	}
}

func (h *handlers) create(w http.ResponseWriter, r *http.Request) {
	raw, ok := decode(w, r)
	if !ok {
		return
	}
	in, _, ok := parse(w, raw, true)
	if !ok {
		return
	}
	if !acceptsNDJSON(r) {
		res, err := h.s.Create(r.Context(), in)
		if err != nil {
			h.fail(w, err, "保存订阅失败")
			return
		}
		httpx.JSONSorted(w, http.StatusOK, h.withApplied(r.Context(), res))
		return
	}
	st := newStream(w)
	res, err := h.s.Create(subs.WithProgress(r.Context(), st.progress), in)
	if err != nil {
		st.fail(err, "保存订阅失败")
		return
	}
	st.result(h.withApplied(r.Context(), res))
}

func parsePreview(raw map[string]any) (subs.Input, subs.Source, string) {
	var in subs.Input
	var src subs.Source
	optBool := func(k string) *bool {
		if b, ok := raw[k].(bool); ok {
			return &b
		}
		return nil
	}
	src.DirectWebsite = optBool("directWebsite")
	src.DirectSubscription = optBool("directSubscription")
	src.DirectNodes = optBool("directNodes")
	proxy, proxyErr := parseOptionalProxyOutboundField(raw)
	if proxyErr != "" {
		return in, src, proxyErr
	}
	in.ProxyOutbound = proxy
	if proxy != nil {
		src.ProxyOutbound = *proxy
	}
	if pt, ok := raw["previewToken"].(string); ok {
		in.PreviewToken = pt
	}
	optStr := func(k string) *string {
		if v, ok := raw[k].(string); ok {
			return &v
		}
		return nil
	}
	in.Name = optStr("name")
	if u := optStr("url"); u != nil {
		src.URL = *u
	}
	if c := optStr("content"); c != nil {
		src.Content = *c
	}
	if ua := optStr("userAgent"); ua != nil {
		src.UserAgent = *ua
		in.UserAgent = ua
	}
	if lid := optStr("loginId"); lid != nil {
		src.LoginID = *lid
	}
	// 511 preview:content 优先；可选字段类型不对时按没传处理，不做写入校验。
	if src.Content == "" {
		if a, ok := raw["urls"].([]any); ok {
			for _, e := range a {
				if u, ok := e.(string); ok {
					src.URLs = append(src.URLs, u)
				}
			}
		}
		if a, ok := raw["urlEntries"].([]any); ok {
			for _, e := range a {
				m, ok := e.(map[string]any)
				if !ok {
					continue
				}
				u, ok := m["url"].(string)
				if !ok {
					continue
				}
				en := true
				if b, ok := m["enabled"].(bool); ok {
					en = b
				}
				src.URLEntries = append(src.URLEntries, subs.URLEntry{URL: u, Enabled: en})
			}
		}
	}
	if m, ok := raw["renameOptions"].(map[string]any); ok {
		in.Rename = m
	}
	if src.URL != "" || len(src.URLs) > 0 || len(src.URLEntries) > 0 || src.Content != "" || src.LoginID != "" {
		cp := src
		in.Source = &cp
	}
	return in, src, ""
}

func (h *handlers) preview(w http.ResponseWriter, r *http.Request) {
	raw, ok := decode(w, r)
	if !ok {
		return
	}
	in, src, perr := parsePreview(raw)
	if perr != "" {
		httpx.Error(w, http.StatusBadRequest, perr)
		return
	}
	name := ""
	if in.Name != nil {
		name = *in.Name
	}
	if !acceptsNDJSON(r) {
		res, err := h.s.PreviewWithToken(r.Context(), src, name, in.Rename, in.PreviewToken)
		if err != nil {
			h.fail(w, err, "预览订阅失败")
			return
		}
		httpx.JSONSorted(w, http.StatusOK, res)
		return
	}
	st := newStream(w)
	res, err := h.s.PreviewWithToken(subs.WithProgress(r.Context(), st.progress), src, name, in.Rename, in.PreviewToken)
	if err != nil {
		st.fail(err, "预览订阅失败")
		return
	}
	st.result(res)
}

// login 登录来源:用机场账号(Xboard / V2Board)登录,返回预览 + loginId + 账号信息。
// 密码只在这一次请求里出现,服务端加密存进会话,之后预览 / 保存 / 定期更新只带 loginId。
func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	raw, ok := decode(w, r)
	if !ok {
		return
	}
	// 511:可选字段类型不对时按没传处理,由 Login 的必填校验给文案。
	optStr := func(k string) string {
		v, ok := raw[k].(string)
		if !ok {
			return ""
		}
		return v
	}
	var in subs.LoginInput
	in.URL = optStr("url")
	in.UserAgent = optStr("userAgent")
	in.Username = optStr("username")
	in.Password = optStr("password")
	if b, ok := raw["directWebsite"].(bool); ok {
		in.DirectWebsite = &b
	}
	if b, ok := raw["directSubscription"].(bool); ok {
		in.DirectSubscription = &b
	}
	proxy, proxyErr := parseOptionalProxyOutboundField(raw)
	if proxyErr != "" {
		httpx.Error(w, http.StatusBadRequest, proxyErr)
		return
	}
	if proxy != nil {
		in.ProxyOutbound = *proxy
	}
	name := optStr("name")
	rename, _, _ := obj(raw, "renameOptions")
	if rename == nil {
		rename = nil
	}
	if !acceptsNDJSON(r) {
		res, err := h.s.Login(r.Context(), in, name, rename)
		if err != nil {
			h.fail(w, err, "登录订阅失败")
			return
		}
		httpx.JSONSorted(w, http.StatusOK, res)
		return
	}
	st := newStream(w)
	res, err := h.s.Login(subs.WithProgress(r.Context(), st.progress), in, name, rename)
	if err != nil {
		st.fail(err, "登录订阅失败")
		return
	}
	st.result(res)
}

func (h *handlers) patch(w http.ResponseWriter, r *http.Request) {
	// 511:先确认订阅存在(不存在直接 404 subscription not found),再看请求体。
	id := r.PathValue("id")
	if id == "" {
		// PUT /subscriptions/preview 这类字面路径被动态 {id} 更新捕获时,511 把字面词当 id(缺失→404 subscription not found)。
		id = strings.TrimPrefix(r.URL.Path, "/api/openbox/subscriptions/")
		id = strings.Trim(id, "/")
	}
	recs, err := h.s.List(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取订阅失败: "+err.Error())
		return
	}
	found := false
	for i := range recs {
		if recs[i].ID == id {
			found = true
			break
		}
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, subs.ErrNotFound.Error())
		return
	}
	raw, ok := decode(w, r)
	if !ok {
		return
	}
	in, _, ok := parse(w, raw, false)
	if !ok {
		return
	}
	if !acceptsNDJSON(r) {
		res, err := h.s.Update(r.Context(), id, in)
		if err != nil {
			h.fail(w, err, "修改订阅失败")
			return
		}
		httpx.JSONSorted(w, http.StatusOK, h.withApplied(r.Context(), res))
		return
	}
	st := newStream(w)
	res, err := h.s.Update(subs.WithProgress(r.Context(), st.progress), id, in)
	if err != nil {
		st.fail(err, "修改订阅失败")
		return
	}
	st.result(h.withApplied(r.Context(), res))
}

func (h *handlers) delete(w http.ResponseWriter, r *http.Request) {
	changed, err := h.s.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		h.fail(w, err, "删除订阅失败")
		return
	}
	out := map[string]any{"ok": true, "changed": changed}
	if ap := h.appliedFor(r.Context(), changed); ap != nil {
		out["applied"] = ap
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

func (h *handlers) order(w http.ResponseWriter, r *http.Request) {
	// 511 实测:/order 坏 JSON 也当空对象处理,统一由 ids 校验回 ids must be an array of strings。
	raw := map[string]any{}
	if body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody)); err == nil {
		_ = json.Unmarshal(bytes.TrimSpace(body), &raw)
	}
	arr, isArr := raw["ids"].([]any)
	if !isArr {
		httpx.Error(w, http.StatusBadRequest, "ids must be an array of strings")
		return
	}
	ids := make([]string, 0, len(arr))
	for _, e := range arr {
		s, isStr := e.(string)
		if !isStr {
			httpx.Error(w, http.StatusBadRequest, "ids must be an array of strings")
			return
		}
		ids = append(ids, s)
	}
	recs, changed, err := h.s.Reorder(r.Context(), ids)
	if err != nil {
		h.fail(w, err, "排序失败")
		return
	}
	out := map[string]any{"ok": true, "subscriptions": recs, "changed": changed}
	if ap := h.appliedFor(r.Context(), changed); ap != nil {
		out["applied"] = ap
	}
	httpx.JSONSorted(w, http.StatusOK, out)
}

func (h *handlers) refresh(w http.ResponseWriter, r *http.Request) {
	// 511:先确认订阅存在(不存在直接 404 subscription not found),再看请求体。
	id := r.PathValue("id")
	recs, err := h.s.List(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取订阅失败: "+err.Error())
		return
	}
	found := false
	for i := range recs {
		if recs[i].ID == id {
			found = true
			break
		}
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, subs.ErrNotFound.Error())
		return
	}
	var req struct {
		Rename map[string]any `json:"renameOptions"`
	}
	if !httpx.DecodeJSON(w, r, &req, 1<<20) {
		return
	}
	res, err := h.s.Refresh(r.Context(), id, req.Rename)
	if err != nil {
		h.fail(w, err, "刷新订阅失败")
		return
	}
	httpx.JSONSorted(w, http.StatusOK, h.withApplied(r.Context(), res))
}

// revealPassword 是 530 的「查看已保存登录密码」:POST /api/openbox/subscriptions/{id}/reveal,body 可带 {loginId}。
func (h *handlers) revealPassword(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	if h.secretsEnabled != nil && !h.secretsEnabled() {
		httpx.JSON(w, http.StatusForbidden, map[string]string{"code": "ACCESS_PASSWORD_DISABLED", "message": "面板未开启访问密码保护，请先开启访问密码后再查看或导出明文凭据"})
		return
	}
	if !httpx.RequireSameOrigin(w, r) {
		return
	}
	raw, ok := decode(w, r)
	if !ok {
		return
	}
	loginID := ""
	if v, has := raw["loginId"]; has && v != nil {
		s, isStr := v.(string)
		if !isStr {
			httpx.Error(w, http.StatusBadRequest, "loginId must be a string")
			return
		}
		loginID = s
	}
	id := r.PathValue("id")
	pw, err := h.s.RevealLoginPassword(r.Context(), id, loginID)
	if err != nil {
		switch {
		case errors.Is(err, subs.ErrNotFound):
			httpx.JSON(w, http.StatusNotFound, map[string]string{"code": "NOT_FOUND", "message": "订阅不存在"})
		case errors.Is(err, subs.ErrLoginPasswordMissing):
			httpx.JSON(w, http.StatusConflict, map[string]string{"code": "NO_SAVED_PASSWORD", "message": "该订阅没有已保存的登录密码"})
		case errors.Is(err, subs.ErrLoginSealKeyMissing):
			httpx.JSON(w, http.StatusConflict, map[string]string{"code": "SEAL_KEY_MISSING", "message": "本机凭据封存密钥缺失，无法解密原密码，请重新填写密码并登录保存"})
		case errors.Is(err, subs.ErrLoginSealKeyMismatch):
			httpx.JSON(w, http.StatusConflict, map[string]string{"code": "SEAL_KEY_MISMATCH", "message": "本机凭据封存密钥已变更，无法解密原密码，请重新填写密码并登录保存"})
		default:
			httpx.JSON(w, http.StatusBadRequest, map[string]string{"code": "REVEAL_FAILED", "message": err.Error()})
		}
		return
	}
	if h.audit != nil {
		name := ""
		if recs, lerr := h.s.List(r.Context()); lerr == nil {
			for i := range recs {
				if recs[i].ID == id {
					name = recs[i].Name
				}
			}
		}
		host, _, serr := net.SplitHostPort(r.RemoteAddr)
		if serr != nil {
			host = r.RemoteAddr
		}
		h.audit(apikeys.AuditEntry{Event: "subscription_secret_revealed", KeyID: id, KeyName: name,
			Method: r.Method, Path: r.URL.Path, Status: http.StatusOK, ClientIP: host})
	}
	httpx.JSONSorted(w, http.StatusOK, map[string]any{"password": pw})
}

// updates 是订阅页的长轮询:?since=<上次拿到的 revision>。版本和 since 不同(或 since 为空)就立刻返回
// {revision, nodesRevision};相同就挂住,等订阅 / 节点变了或挂满 UpdatesWait 再返回(没变时 revision 原样)。
// 面板拿到 nodesRevision 变了才重新拉节点和服务状态,只有 revision 变了就只刷新订阅列表。
func (h *handlers) updates(w http.ResponseWriter, r *http.Request) {
	httpx.NoStore(w)
	rev, err := h.s.WaitRevision(r.Context(), r.URL.Query().Get("since"), h.wait)
	if err != nil {
		if r.Context().Err() != nil {
			return // 客户端断开(切页 / 隐藏标签页 / 超时重来),不用回
		}
		httpx.Error(w, http.StatusInternalServerError, "读取订阅版本失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, rev)
}
