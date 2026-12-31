// Package profile 实现 /api/openbox/profile、/api/openbox/profile/defaults 和 /api/openbox/defaults/*。
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/autorestart"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/hotapply"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

const maxPatchBody = 1 << 20 // 1 MiB

// ApplyResult 是一次在线热更新(hotapply.Service.RunNow)的返回摘要。
type ApplyResult struct {
	OK      bool
	Changed int
	Skipped string
	Message string
	Reason  string
	// ChainInvalid:这次失败是 511 的链式代理上游无效 / 成环(mihomo),待重启原因按 511 报 system。
	ChainInvalid bool
}

// ApplyFunc 是保存档案后同步跑的一轮在线热更新(511:基础设施类改动之外走这一步)。
type ApplyFunc func(ctx context.Context) ApplyResult

// PendingFunc 返回最终是否仍待重启、原因与明细(511:applied.pendingRestart 带 details)。
type PendingFunc func(ctx context.Context) (pending bool, reasons, details []string)

// Deps 是本分组的依赖。
type Deps struct {
	Profile *profile.Service
	Apply   ApplyFunc
	Pending PendingFunc
	// ChainInvalid 报告当前档案在 mihomo 下有没有上游无效 / 成环的启用链式代理(只在基础设施类
	// 待重启时用:511 里坏链 generate 失败排在 dns.mode 之后、其余基础设施类之前)。
	ChainInvalid func(ctx context.Context) bool
	// OnAutoRestartPlanChanged 在 PUT 改了 autoRestart 且计划(e/h/d)变化时调用。
	OnAutoRestartPlanChanged func(ctx context.Context)
}

type handlers struct {
	p                    *profile.Service
	apply                ApplyFunc
	pending              PendingFunc
	chainInvalid         func(ctx context.Context) bool
	onAutoRestartChanged func(ctx context.Context)
}

type pendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
	Details []string `json:"details,omitempty"`
}

type applied struct {
	Changed        int            `json:"changed"`
	OK             bool           `json:"ok"`
	Skipped        string         `json:"skipped,omitempty"`
	Message        string         `json:"message,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	PendingRestart pendingRestart `json:"pendingRestart"`
}

// Register 把本分组的接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{p: d.Profile, apply: d.Apply, pending: d.Pending, chainInvalid: d.ChainInvalid, onAutoRestartChanged: d.OnAutoRestartPlanChanged}
	mux.HandleFunc("/api/openbox/profile", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.get,
		http.MethodPut: h.put,
	}))
	mux.HandleFunc("/api/openbox/profile/defaults", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.regionDefaults,
	}))
	mux.HandleFunc("/api/openbox/defaults/routing", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.defaultRouting,
	}))
	mux.HandleFunc("/api/openbox/defaults/groups", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.defaultGroups,
	}))
}

// withLegacyTopLevel 把 routing 里的 5 个旧字段同时放到顶层(511 档案响应同时给顶层与 routing.* 两份,
// 老前端/备份工具读顶层)。只影响响应,不改存储内容。
func withLegacyTopLevel(p map[string]any) map[string]any {
	routing, _ := p["routing"].(map[string]any)
	if routing == nil {
		return p
	}
	for _, k := range []string{"custom", "fallbackDefault", "fallbackIcon", "fallbackName", "policies"} {
		if _, has := p[k]; has {
			continue
		}
		if v, ok := routing[k]; ok {
			p[k] = v
		}
	}
	return p
}

func profileResponse(p map[string]any) map[string]any {
	return withLegacyTopLevel(profile.MaskedProfile(p))
}

// profileEnvelope 对齐 530:routingRevision 是响应顶层字段(不是 profile 内字段),
// 前端取到后自行挂到 profile 上供 RoutingPage 回传 expectedRevision。
func profileEnvelope(p map[string]any) map[string]any {
	return map[string]any{
		"profile":         profileResponse(p),
		"routingRevision": profile.RoutingRevision(p["routing"]),
	}
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	p, err := h.p.Get(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, profileEnvelope(p))
}

// patchTouchesConfig:patch 里有没有会影响配置的顶层键。511 对只改 updates 之类被忽略键的 PUT 不回 applied。
func patchTouchesConfig(patch map[string]any) bool {
	for k := range patch {
		if singbox.ProfileKeyAffectsConfig(k) {
			return true
		}
	}
	return false
}

// appliedAfterPatch 是 511 口径的「保存之后」:先看待重启明细,属基础设施类(DNS / 入口)的不做在线热更新,
// 回 ok:false + reason + message(文案对齐 511);其余同步跑一轮在线热更新,并带回最终的 pendingRestart
// (含 details)。没有接判断依赖(单测 / 未装配)时返回 nil,响应里不带 applied。
func (h *handlers) appliedAfterPatch(ctx context.Context) *applied {
	if h.pending == nil && h.apply == nil {
		return nil
	}
	ap := applied{OK: true, PendingRestart: pendingRestart{Reasons: []string{}}}
	pending, reasons, details := false, []string{}, []string{}
	if h.pending != nil {
		pending, reasons, details = h.pending(ctx)
		if reasons == nil {
			reasons = []string{}
		}
	}
	if pending {
		// 511 实测(.5):dns.mode 接管方式变化在生成配置之前就拦住,压过坏链 generate 失败;
		// 其余基础设施类(DNS 基础设置 / 入口类)排在坏链检查之后。
		if reason, msg := singbox.InfraChangeEarly(details); reason != "" {
			ap.OK = false
			ap.Reason = reason
			ap.Message = msg
			ap.PendingRestart = pendingRestart{Pending: true, Reasons: singbox.InfraReasons(details), Details: details}
			return &ap
		}
		if h.chainInvalid != nil && h.chainInvalid(ctx) {
			ap.OK = false
			ap.Reason = "generate"
			ap.Message = hotapply.MihomoChainInvalidMessage
			ap.PendingRestart = pendingRestart{Pending: true, Reasons: []string{"system"}, Details: details}
			return &ap
		}
		if reason, msg := singbox.InfraChange(details); reason != "" {
			ap.OK = false
			ap.Reason = reason
			ap.Message = msg
			ap.PendingRestart = pendingRestart{Pending: true, Reasons: singbox.InfraReasons(details), Details: details}
			return &ap
		}
	}
	chainInvalid := false
	if h.apply != nil {
		r := h.apply(ctx)
		ap.OK, ap.Changed, ap.Skipped, ap.Message, ap.Reason = r.OK, r.Changed, r.Skipped, r.Message, r.Reason
		chainInvalid = r.ChainInvalid
	}
	if h.pending != nil {
		pending, reasons, details = h.pending(ctx)
		if reasons == nil {
			reasons = []string{}
		}
		ap.PendingRestart = pendingRestart{Pending: pending, Reasons: reasons}
		if pending {
			ap.PendingRestart.Details = details
		}
	}
	// 511 实测(.5):mihomo 下链式代理上游无效 / 成环时 applied{ok:false, reason:"generate",
	// message:"有链式代理的上游无效或存在循环，无法切换到 mihomo"} 的 pendingRestart 只报
	// reasons:["system"](明细照旧,如 ["chain_proxies"]),不报 nodes。
	if chainInvalid && ap.PendingRestart.Pending {
		ap.PendingRestart.Reasons = []string{"system"}
	}
	return &ap
}

func (h *handlers) put(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if !httpx.DecodeJSONObject(w, r, &patch, maxPatchBody, "patch must be an object") {
		return
	}
	// 511/462:先按补丁里的 dns.filter 原样校验(不先与旧档合并,缺 enabled 就报 enabled 文案)。
	if dns, ok := patch["dns"].(map[string]any); ok {
		if fv, has := dns["filter"]; has && fv != nil {
			b, _ := json.Marshal(fv)
			if _, err := dnsfilter.ParseSettings(b); err != nil {
				httpx.Error(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	oldPlan := autorestart.Plan{}
	_, touchesAutoRestart := patch["autoRestart"]
	if touchesAutoRestart {
		if cur, gerr := h.p.Get(r.Context()); gerr == nil {
			oldPlan = autorestart.ParsePlan(cur)
		}
	}
	p, err := h.p.Patch(r.Context(), patch)
	if err != nil {
		if errors.Is(err, profile.ErrRoutingConflict) {
			httpx.JSON(w, http.StatusConflict, map[string]string{
				"code": "ROUTING_CONFLICT", "error": "分流规则已在其他窗口更改，请刷新后重试",
			})
			return
		}
		var ve *profile.ValidationError
		if errors.As(err, &ve) {
			httpx.Error(w, http.StatusBadRequest, ve.Msg)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "保存档案失败: "+err.Error())
		return
	}
	if touchesAutoRestart && h.onAutoRestartChanged != nil && oldPlan.Changed(autorestart.ParsePlan(p)) {
		h.onAutoRestartChanged(r.Context())
	}
	resp := profileEnvelope(p)
	// 511:patch 非空且触及会影响配置的档案键时,保存后统一算一份 applied 带回。
	// 基础设施类改动(DNS 接管方式 / DNS 基础设置 / TUN、监听或系统入口)不做在线热更新,
	// 回 ok:false + reason + message;其余键同步跑一轮在线热更新(见 appliedAfterPatch)。
	if len(patch) > 0 && patchTouchesConfig(patch) {
		if ap := h.appliedAfterPatch(r.Context()); ap != nil {
			resp["applied"] = ap
		}
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// regionDefaults 同时服务两个前端调用(fetchProfileDefaults 读 defaults,
// fetchDnsRewriteDefaults 读 dnsRewriteDefaults),所以两个字段都给。
func (h *handlers) regionDefaults(w http.ResponseWriter, r *http.Request) {
	// 511:other / hkmo(忽略大小写) -> direct;缺省/cn/intl/未知 -> proxy;不返回 400。
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	httpx.JSON(w, http.StatusOK, map[string]any{
		"defaults":           profile.RegionDefaults(region),
		"dnsRewriteDefaults": profile.DefaultDNSRewrite(),
	})
}

func (h *handlers) defaultRouting(w http.ResponseWriter, _ *http.Request) {
	routing := profile.SeedRouting()
	if routing == nil {
		httpx.Message(w, http.StatusServiceUnavailable, "随包的默认档案不可用")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"routing": routing})
}

func (h *handlers) defaultGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := h.p.DefaultGroups(r.Context())
	if err != nil {
		if errors.Is(err, profile.ErrCoreUnavailable) {
			httpx.Error(w, http.StatusServiceUnavailable, "openbox-core 不可用,暂时无法生成默认节点组")
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "生成默认节点组失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"groups": groups})
}
