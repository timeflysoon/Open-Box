// Package profile 实现 /api/openbox/profile、/api/openbox/profile/defaults 和 /api/openbox/defaults/*。
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
)

const maxPatchBody = 1 << 20 // 1 MiB

// ApplyResult 是一次在线热更新(hotapply.Service.RunNow)的返回摘要。
type ApplyResult struct {
	OK      bool
	Changed int
	Skipped string
	Message string
}

// ApplyFunc 对应 462 api/profile.mjs 的 applyNow:patch 触及出站相关键时同步热更新。
type ApplyFunc func(ctx context.Context) ApplyResult

// PendingFunc 返回最终是否仍待重启及原因(511 增量)。
type PendingFunc func(ctx context.Context) (bool, []string)

// Deps 是本分组的依赖。
type Deps struct {
	Profile *profile.Service
	Apply   ApplyFunc
	Pending PendingFunc
}

type handlers struct {
	p       *profile.Service
	apply   ApplyFunc
	pending PendingFunc
}

type pendingRestart struct {
	Pending bool     `json:"pending"`
	Reasons []string `json:"reasons"`
}

type applied struct {
	Changed        int            `json:"changed"`
	OK             bool           `json:"ok"`
	Skipped        string         `json:"skipped,omitempty"`
	Message        string         `json:"message,omitempty"`
	PendingRestart pendingRestart `json:"pendingRestart"`
}

// Register 把本分组的接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{p: d.Profile, apply: d.Apply, pending: d.Pending}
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
		if v, ok := routing[k]; ok {
			p[k] = v
		}
	}
	return p
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	p, err := h.p.Get(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"profile": withLegacyTopLevel(p)})
}

// put 把请求体当作补丁深度合并进档案(前端每次只发有改动的部分)。
func (h *handlers) appliedFor(ctx context.Context) *applied {
	if h.apply == nil {
		return nil
	}
	ap := applied{OK: true}
	r := h.apply(ctx)
	ap.OK, ap.Changed, ap.Skipped, ap.Message = r.OK, r.Changed, r.Skipped, r.Message
	pending, reasons := false, []string{}
	if h.pending != nil {
		pending, reasons = h.pending(ctx)
		if reasons == nil {
			reasons = []string{}
		}
	}
	ap.PendingRestart = pendingRestart{Pending: pending, Reasons: reasons}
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
	p, err := h.p.Patch(r.Context(), patch)
	if err != nil {
		var ve *profile.ValidationError
		if errors.As(err, &ve) {
			httpx.Error(w, http.StatusBadRequest, ve.Msg)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "保存档案失败: "+err.Error())
		return
	}
	resp := map[string]any{"profile": withLegacyTopLevel(p)}
	// 462/511:patch 触及出站相关键(chainProxies/testUrl/testExpectedStatus/routing)时同步热更新并带 applied。
	for _, k := range []string{"chainProxies", "testUrl", "testExpectedStatus", "routing"} {
		if _, ok := patch[k]; ok {
			if ap := h.appliedFor(r.Context()); ap != nil {
				resp["applied"] = ap
			}
			break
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
