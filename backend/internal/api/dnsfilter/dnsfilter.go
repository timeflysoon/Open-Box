// Package dnsfilter 实现 /api/openbox/dns-filter 里的设置读写(GET 状态、PUT 保存设置)、
// GET /api/openbox/dns-filter/preview(名单预览)和 POST /api/openbox/dns-filter/apply(下载名单并应用)。
// 以及 GET /api/openbox/dns-filter/records、/summary(dnsmasq 查询日志的记录与统计,数据来自 internal/dnsqlog)。
package dnsfilter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/dnsqlog"
	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/rulelist"
)

const maxBody = 256 << 10

// Profiles 是本分组需要的档案读写(*profile.Service 实现它),测试里换假的。
type Profiles interface {
	Get(ctx context.Context) (map[string]any, error)
	Patch(ctx context.Context, patch map[string]any) (map[string]any, error)
}

// Applier 是名单的状态与应用(*dnsfilter.Service 实现它),测试里换假的。
type Applier interface {
	Status(ctx context.Context) (dnsfilter.Status, error)
	Apply(ctx context.Context, update bool, listID string) (dnsfilter.Status, error)
}

// QueryLog 是查询记录与统计的来源(*dnsqlog.Log 满足),测试里换假的。
type QueryLog interface {
	Records(q dnsqlog.Query) dnsqlog.Page
	Summarize(now time.Time) dnsqlog.Summary
	Connected() bool
}

// Deps 是本分组的依赖。
type Deps struct {
	Profiles Profiles
	// Filter 提供带名单统计的状态和「应用」;为空时 GET 只回设置、apply 返回 503。
	Filter Applier
	// Preview 下载并解析一份名单、分页返回(*dnsfilter.Previewer.Preview);为空时 preview 返回 503。
	Preview func(ctx context.Context, q dnsfilter.PreviewQuery) (*dnsfilter.Preview, error)
	// Preflight 在 PUT 保存前检查设备内存是否够（*dnsfilter.Service.PreflightSave 实现）；为空跳过。
	Preflight func(ctx context.Context, old, nw dnsfilter.Settings) error
	// Log 提供查询记录与统计;为空时两个接口照常回 200,只是没有数据、connected 为假。
	Log QueryLog
	// Now 给统计用,默认 time.Now。
	Now func() time.Time
}

// Register 把接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{p: d.Profiles, preview: d.Preview, filter: d.Filter, preflight: d.Preflight, log: d.Log, now: d.Now}
	mux.HandleFunc("/api/openbox/dns-filter", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.get,
		http.MethodPut: h.put,
	}))
	mux.HandleFunc("/api/openbox/dns-filter/apply", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodPost: h.apply,
	}))
	mux.HandleFunc("/api/openbox/dns-filter/preview", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.previewList,
	}))
	mux.HandleFunc("/api/openbox/dns-filter/records", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.records,
	}))
	mux.HandleFunc("/api/openbox/dns-filter/summary", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet: h.summary,
	}))
}

type handlers struct {
	p         Profiles
	preview   func(ctx context.Context, q dnsfilter.PreviewQuery) (*dnsfilter.Preview, error)
	filter    Applier
	preflight func(ctx context.Context, old, nw dnsfilter.Settings) error
	log       QueryLog
	now       func() time.Time
}

// apply 对应前端 applyDnsFilter:POST {update?: bool, listId?: string}。
// update 为真重新下载启用的名单(带 listId 只重下那一份);之后编成规则集并部署。
// 已有一次应用在进行、或内核没在运行(名单已更新但没应用)409;名单一份都不可用、请求有问题 400;部署失败 500(消息里写着回滚情况)。
func (h *handlers) apply(w http.ResponseWriter, r *http.Request) {
	if h.filter == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "名单应用不可用")
		return
	}
	// 511:先解成 map[string]any;顶层数组/标量的类型错误文案为 map[string]interface {};
	// 字段类型不符按零值处理(null/update 非布尔按 false,listId 非字符串按空)。
	var req struct {
		Update bool
		ListID string
	}
	if raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10)); err != nil {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体太大或读取失败")
		return
	} else if len(strings.TrimSpace(string(raw))) > 0 {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			httpx.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Update, _ = m["update"].(bool)
		req.ListID, _ = m["listId"].(string)
	}
	req.ListID = strings.TrimSpace(req.ListID)
	if req.ListID != "" {
		// 511:只能更新已启用的过滤名单(与 462 api/dns-filter.mjs 同口径)。
		if p, err := h.p.Get(r.Context()); err == nil {
			ok := false
			for _, l := range dnsfilter.FromProfile(p).Lists {
				if l.ID == req.ListID && l.Enabled {
					ok = true
					break
				}
			}
			if !ok {
				httpx.Error(w, http.StatusBadRequest, "只能更新已启用的过滤名单")
				return
			}
		}
	}
	st, err := h.filter.Apply(r.Context(), req.Update, req.ListID)
	if err != nil {
		var in *dnsfilter.InputError
		var ae *dnsfilter.ApplyError
		switch {
		case errors.Is(err, dnsfilter.ErrBusy), errors.Is(err, dnsfilter.ErrNotRunning):
			httpx.Error(w, http.StatusConflict, err.Error())
		case errors.Is(err, dnsfilter.ErrNoUsableList), errors.As(err, &in):
			httpx.Error(w, http.StatusBadRequest, err.Error())
		case errors.As(err, &ae):
			httpx.Error(w, http.StatusInternalServerError, ae.Msg)
		default:
			httpx.Error(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	httpx.JSONTopSorted(w, http.StatusOK, st)
}

// previewList 对应前端 fetchDnsFilterPreview:GET ?url=&search=&action=&page=&pageSize=。
// 只预览、不保存、不应用;地址和名单内容有问题 400,拉取失败 502。
func (h *handlers) previewList(w http.ResponseWriter, r *http.Request) {
	action := r.URL.Query().Get("action")
	if action != "" && action != "all" && action != "allow" && action != "block" {
		httpx.Error(w, http.StatusBadRequest, "无效的规则筛选类型")
		return
	}
	if h.preview == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "名单预览不可用")
		return
	}
	q := r.URL.Query()
	u := strings.TrimSpace(q.Get("url"))
	if u == "" {
		httpx.Error(w, http.StatusBadRequest, "请填写名单网址")
		return
	}
	pu, perr := url.Parse(u)
	if perr != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Hostname() == "" || pu.User != nil {
		httpx.Error(w, http.StatusBadRequest, "名单地址必须是 HTTP / HTTPS 网址,且不能包含用户名或密码")
		return
	}
	res, err := h.preview(r.Context(), dnsfilter.PreviewQuery{
		URL: u, Search: q.Get("search"), Action: q.Get("action"),
		Page: intParam(q.Get("page")), PageSize: intParam(q.Get("pageSize")),
	})
	if err != nil {
		var in *rulelist.InputError
		var fe *rulelist.FetchError
		switch {
		case errors.As(err, &in):
			httpx.Error(w, http.StatusBadRequest, in.Msg)
		case errors.As(err, &fe):
			httpx.Error(w, http.StatusBadRequest, fe.Msg)
		case errors.Is(err, dnsfilter.ErrTooMany):
			httpx.Error(w, http.StatusBadRequest, err.Error())
		default:
			httpx.Error(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

// intParam 解析正整数查询参数;不是数字按 0(由预览用默认值 / 收回到范围内)。
func intParam(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	if h.filter != nil {
		st, err := h.filter.Status(r.Context())
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpx.JSONTopSorted(w, http.StatusOK, st)
		return
	}
	p, err := h.p.Get(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSONTopSorted(w, http.StatusOK, dnsfilter.BuildStatus(dnsfilter.FromProfile(p)))
}

// put 校验后只改档案里的 dns.filter,别的档案内容不动;返回保存后的状态
// (前端不读返回值,给出来方便调试)。校验不过 400,档案不变。
func (h *handlers) put(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "请求体太大或读取失败")
		return
	}
	s, err := dnsfilter.ParseSettings(raw)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.preflight != nil {
		old := dnsfilter.Settings{}
		if cur, gerr := h.p.Get(r.Context()); gerr == nil {
			old = dnsfilter.FromProfile(cur)
		}
		if perr := h.preflight(r.Context(), old, s); perr != nil {
			var in *dnsfilter.InputError
			if errors.As(perr, &in) {
				httpx.Error(w, http.StatusBadRequest, in.Msg)
			} else {
				httpx.Error(w, http.StatusBadRequest, perr.Error())
			}
			return
		}
	}
	p, err := h.p.Patch(r.Context(), map[string]any{"dns": map[string]any{"filter": s.ToMap()}})
	if err != nil {
		if ve, ok := err.(*profile.ValidationError); ok {
			httpx.Error(w, http.StatusBadRequest, ve.Msg)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, "保存设置失败: "+err.Error())
		return
	}
	// 511 实测:PUT 成功只回 {"settings": ...}(不是完整 status)。
	httpx.JSON(w, http.StatusOK, map[string]any{"settings": dnsfilter.FromProfile(p)})
}

// enabled 读「过滤是否启用」:有 Filter 时取它的状态,否则读档案。
func (h *handlers) enabled(ctx context.Context) (bool, error) {
	if h.filter != nil {
		st, err := h.filter.Status(ctx)
		return st.Settings.Enabled, err
	}
	p, err := h.p.Get(ctx)
	if err != nil {
		return false, err
	}
	return dnsfilter.FromProfile(p).Enabled, nil
}

// records 对应前端 fetchDnsFilterRecords:GET ?search=&result=&page=&pageSize=。
// 返回 dnsmasq 查询日志里最近的查询(新的在前),result 为 "" 是全部、"dnsmasq" 是 dnsmasq 自己答的(缓存和本地记录)、
// 其余按 blocked / allowed / error / unknown / cached / local 精确匹配;每页最多 1000 条,默认 20。没有日志来源时回空页,不报错。
func (h *handlers) records(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	size := intParam(q.Get("pageSize"))
	if h.log == nil {
		if size <= 0 {
			size = 20
		}
		if size > 1000 {
			size = 1000
		}
		httpx.JSON(w, http.StatusOK, dnsqlog.Page{Rows: []dnsqlog.Record{}, Page: 1, PageSize: size})
		return
	}
	httpx.JSON(w, http.StatusOK, h.log.Records(dnsqlog.Query{
		Search: q.Get("search"), Result: q.Get("result"), Page: intParam(q.Get("page")), PageSize: size,
	}))
}

// summary 对应前端 fetchDnsFilterSummary:最近 24 小时的查询数、拦截数、平均耗时、每小时曲线和热门域名。
// enabled 是过滤开关;connected 是查询日志是否接上了(没接上时数字全是 0)。
func (h *handlers) summary(w http.ResponseWriter, r *http.Request) {
	enabled, err := h.enabled(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now
	if h.now != nil {
		now = h.now
	}
	var s dnsqlog.Summary
	connected := false
	if h.log != nil {
		s, connected = h.log.Summarize(now()), h.log.Connected()
	} else {
		s = dnsqlog.New().Summarize(now())
	}
	// 511 顶层按字典序输出，但 hourly / topDomains 内层保持结构体字段顺序。
	httpx.JSON(w, http.StatusOK, map[string]any{
		"enabled": enabled, "connected": connected,
		"queries": s.Queries, "blocked": s.Blocked, "averageMs": s.AverageMs,
		"elapsed": s.Elapsed, "timed": s.Timed, "hourly": s.Hourly, "topDomains": s.TopDomains,
	})
}
