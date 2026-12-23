// Package unlockschedule 实现 GET /api/openbox/unlock-schedule/status 与
// POST /api/openbox/unlock-schedule/run(目标分流解锁定时复测的状态与立即复测入口,对齐 v0.1.514)。
package unlockschedule

import (
	"context"
	"net/http"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/nodeunlock"
)

// Scheduler 是本接口需要的调度器能力(*nodeunlock.Scheduler 满足)。
type Scheduler interface {
	Status(ctx context.Context) nodeunlock.ScheduleStatus
	TriggerRun(force bool, trigger string) bool
}

// Deps 是依赖;Scheduler 为 nil 时接口返回 503。
type Deps struct{ Scheduler Scheduler }

// Register 挂载两个接口。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{s: d.Scheduler}
	mux.HandleFunc("/api/openbox/unlock-schedule/status", httpx.Methods(map[string]http.HandlerFunc{http.MethodGet: h.status}))
	mux.HandleFunc("/api/openbox/unlock-schedule/run", httpx.Methods(map[string]http.HandlerFunc{http.MethodPost: h.run}))
}

type handlers struct{ s Scheduler }

func (h *handlers) status(w http.ResponseWriter, r *http.Request) {
	if h.s == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "解锁调度器不可用")
		return
	}
	httpx.JSON(w, http.StatusOK, h.s.Status(r.Context()))
}

// run:body 可空;{"force":true}(或 ?force=1)跳过 429 退避与到期判断强制全平台复测。
// 触发成功返回 200 + 当前状态;已在运行也是 200 + 当前状态(running=true),不重复开轮次。
func (h *handlers) run(w http.ResponseWriter, r *http.Request) {
	if h.s == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "解锁调度器不可用")
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	if r.ContentLength != 0 && !httpx.DecodeJSON(w, r, &req, 4<<10) {
		return
	}
	force := req.Force || r.URL.Query().Get("force") == "1"
	started := h.s.TriggerRun(force, "manual")
	reason := "queued"
	if !started {
		reason = "running"
	}
	httpx.JSON(w, http.StatusOK, struct {
		OK      bool                      `json:"ok"`
		Reason  string                    `json:"reason"`
		Started bool                      `json:"started"`
		Status  nodeunlock.ScheduleStatus `json:"status"`
	}{OK: true, Reason: reason, Started: started, Status: h.s.Status(r.Context())})
}
