package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

type countingController struct {
	inner *fake
	calls int
}

func (c *countingController) Status(ctx context.Context, name string) (system.ServiceInfo, error) {
	c.calls++
	return c.inner.Status(ctx, name)
}

func (c *countingController) Do(ctx context.Context, name, action string) (system.ActionResult, error) {
	return c.inner.Do(ctx, name, action)
}

func newCountingStatus(t *testing.T) (*fake, *countingController, *StatusCache, *http.ServeMux) {
	t.Helper()
	yes := true
	f := &fake{statuses: map[string]system.ServiceInfo{
		"sing-box": {Running: true, Raw: "running\n", Autostart: &yes},
	}}
	ctrl := &countingController{inner: f}
	cache := NewStatusCache()
	mux := http.NewServeMux()
	Register(mux, Deps{Services: ctrl, Kind: system.InitOpenWrt, CoreService: "sing-box", PanelName: "openbox-panel", Arch: "x64", StatusCache: cache})
	return f, ctrl, cache, mux
}

func TestStatusCacheHitTTLExpireAndInvalidate(t *testing.T) {
	_, ctrl, cache, mux := newCountingStatus(t)
	now := time.Now()
	cache.now = func() time.Time { return now }

	rec1 := do(mux, http.MethodGet, "/api/openbox/service/status")
	rec2 := do(mux, http.MethodGet, "/api/openbox/service/status")
	if rec1.Code != 200 || rec2.Code != 200 || rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("cache responses differ: %d %d\n%s\n%s", rec1.Code, rec2.Code, rec1.Body.String(), rec2.Body.String())
	}
	if ctrl.calls != 1 {
		t.Fatalf("5s 内第二次应命中缓存,Status 调用次数=%d", ctrl.calls)
	}
	// TTL 到期重算
	now = now.Add(6 * time.Second)
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if ctrl.calls != 2 {
		t.Fatalf("TTL 过期应重算,Status 调用次数=%d", ctrl.calls)
	}
	// 显式失效后重算
	cache.Invalidate()
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if ctrl.calls != 3 {
		t.Fatalf("Invalidate 后应重算,Status 调用次数=%d", ctrl.calls)
	}
}

func TestStatusCacheInvalidatedByAction(t *testing.T) {
	_, ctrl, _, mux := newCountingStatus(t)
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if ctrl.calls != 1 {
		t.Fatalf("calls=%d", ctrl.calls)
	}
	// 缓存命中
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if ctrl.calls != 1 {
		t.Fatalf("calls=%d", ctrl.calls)
	}
	rec := do(mux, http.MethodPost, "/api/openbox/service/core/stop")
	if rec.Code != 200 {
		t.Fatalf("action=%d %s", rec.Code, rec.Body.String())
	}
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if ctrl.calls != 2 {
		t.Fatalf("动作后应失效并重算,Status 调用次数=%d", ctrl.calls)
	}
}

func TestStatusCacheDoesNotCacheErrors(t *testing.T) {
	f := &fake{statErr: errors.New("boom")}
	ctrl := &countingController{inner: f}
	cache := NewStatusCache()
	mux := http.NewServeMux()
	Register(mux, Deps{Services: ctrl, Kind: system.InitOpenWrt, CoreService: "sing-box", StatusCache: cache})
	for i := 0; i < 2; i++ {
		rec := do(mux, http.MethodGet, "/api/openbox/service/status")
		if rec.Code != 500 || !strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("error response=%d %s", rec.Code, rec.Body.String())
		}
	}
	if ctrl.calls != 2 {
		t.Fatalf("错误不应缓存: calls=%d", ctrl.calls)
	}
}

// 缓存代数:lookup 之后发生 Invalidate,旧计算结果不得回填。
func TestStatusCacheGenerationPreventsStaleStore(t *testing.T) {
	cache := NewStatusCache()
	_, gen, hit := cache.lookup()
	if hit {
		t.Fatal("空缓存不应命中")
	}
	cache.Invalidate()
	cache.store(statusResponse{Arch: "stale"}, gen)
	if _, _, hit := cache.lookup(); hit {
		t.Fatal("失效前开始的旧计算不应回填缓存")
	}
	_, gen2, _ := cache.lookup()
	cache.store(statusResponse{Arch: "fresh"}, gen2)
	got, _, hit := cache.lookup()
	if !hit || got.Arch != "fresh" {
		t.Fatalf("当前代计算应能回填: hit=%v arch=%q", hit, got.Arch)
	}
}

// 内核停着时 526 的 core 仍带 uptimeSeconds:null 且 raw 为 "inactive\n"。
func TestStatusStoppedCoreKeepsNullUptime(t *testing.T) {
	yes := true
	f := &fake{statuses: map[string]system.ServiceInfo{
		"sing-box": {Running: false, Raw: "inactive\n", Autostart: &yes},
	}}
	mux := http.NewServeMux()
	Register(mux, Deps{Services: f, Kind: system.InitOpenWrt, CoreService: "sing-box"})
	rec := do(mux, http.MethodGet, "/api/openbox/service/status")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	core := got["core"].(map[string]any)
	if core["raw"] != "inactive\n" || core["running"] != false {
		t.Fatalf("core=%v", core)
	}
	v, ok := core["uptimeSeconds"]
	if !ok || v != nil {
		t.Fatalf("停着时应有 uptimeSeconds:null, got ok=%v v=%v", ok, v)
	}
}

type stopWaitFake struct {
	*fake
	waitCalls int
	waitOK    bool
}

func (w *stopWaitFake) WaitStopped(context.Context, string, time.Duration) bool {
	w.waitCalls++
	return w.waitOK
}

func TestActionStopWaitsForStopped(t *testing.T) {
	for _, tc := range []struct {
		waitOK   bool
		wantOK   bool
		wantText string
	}{
		{waitOK: true, wantOK: true},
		{waitOK: false, wantOK: false, wantText: "内核在 20 秒内没有退出（running）"},
	} {
		w := &stopWaitFake{fake: &fake{
			result:   system.ActionResult{OK: true, Code: 0},
			statuses: map[string]system.ServiceInfo{"sing-box": {Running: true, Raw: "running\n"}},
		}, waitOK: tc.waitOK}
		mux := http.NewServeMux()
		Register(mux, Deps{Services: w, Kind: system.InitOpenWrt, CoreService: "sing-box"})
		rec := do(mux, http.MethodPost, "/api/openbox/service/core/stop")
		if rec.Code != 200 || w.waitCalls != 1 {
			t.Fatalf("code=%d waitCalls=%d body=%s", rec.Code, w.waitCalls, rec.Body.String())
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["ok"] != tc.wantOK {
			t.Fatalf("waitOK=%v got=%v", tc.waitOK, got)
		}
		if tc.wantText != "" && !strings.Contains(got["stderr"].(string), tc.wantText) {
			t.Fatalf("stderr=%v want substring %q", got["stderr"], tc.wantText)
		}
	}
	// 非 stop 动作不进入 WaitStopped。
	w := &stopWaitFake{fake: &fake{result: system.ActionResult{OK: true}}, waitOK: true}
	mux := http.NewServeMux()
	Register(mux, Deps{Services: w, Kind: system.InitOpenWrt, CoreService: "sing-box"})
	_ = do(mux, http.MethodPost, "/api/openbox/service/core/enable")
	if w.waitCalls != 0 {
		t.Fatalf("enable 不该等待停止: %d", w.waitCalls)
	}
}

// 526 的 stop/enable/disable 响应不带 durationMs;stop 还会关闭开机自启。
func TestSimpleServiceActionsOmitDurationMs(t *testing.T) {
	for _, action := range []string{"stop", "enable", "disable"} {
		f := &fake{result: system.ActionResult{OK: true, DurationMs: 123}}
		mux := http.NewServeMux()
		Register(mux, Deps{Services: f, Kind: system.InitOpenWrt, CoreService: "sing-box"})
		rec := do(mux, http.MethodPost, "/api/openbox/service/core/"+action)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "durationMs") {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body.String())
		}
		if action == "stop" && (len(f.did) != 2 || !strings.HasSuffix(f.did[1], " disable")) {
			t.Fatalf("stop 后应 disable 自启: %v", f.did)
		}
	}
}

type snapshotControllerFake struct {
	inner       *fake
	snaps       int
	statusCalls int
	statusSnap  *system.ProcSnapshot
}

func (s *snapshotControllerFake) Status(ctx context.Context, name string) (system.ServiceInfo, error) {
	return s.inner.Status(ctx, name)
}

func (s *snapshotControllerFake) Do(ctx context.Context, name, action string) (system.ActionResult, error) {
	return s.inner.Do(ctx, name, action)
}

func (s *snapshotControllerFake) ReadProcSnapshot() *system.ProcSnapshot {
	s.snaps++
	return &system.ProcSnapshot{Dir: "/proc", Entries: []system.ProcEntry{{PID: 1, Comm: "x"}}}
}

func (s *snapshotControllerFake) StatusWithSnapshot(ctx context.Context, name string, snap *system.ProcSnapshot) (system.ServiceInfo, error) {
	s.statusCalls++
	s.statusSnap = snap
	return s.inner.Status(ctx, name)
}

type snapshotConflictsFake struct {
	calls     int
	withCalls int
	snap      *system.ProcSnapshot
	found     []system.Conflict
}

func (c *snapshotConflictsFake) Find(context.Context) ([]system.Conflict, error) {
	c.calls++
	return c.found, nil
}

func (c *snapshotConflictsFake) FindWithSnapshot(_ context.Context, snap *system.ProcSnapshot) ([]system.Conflict, error) {
	c.withCalls++
	c.snap = snap
	return c.found, nil
}

// service/status 一次请求只读一次快照,并将其复用给内核运行时长与冲突检测;
// 缓存命中时二者都不再调用。
func TestStatusReadsProcSnapshotOnceAndSharesIt(t *testing.T) {
	inner := &fake{statuses: map[string]system.ServiceInfo{"sing-box": {Running: true, Raw: "running\n"}}}
	svc := &snapshotControllerFake{inner: inner}
	cf := &snapshotConflictsFake{found: []system.Conflict{{ID: "standalone-mihomo-123", Label: "第三方 mihomo (PID 123)", Running: true}}}
	cache := NewStatusCache()
	mux := http.NewServeMux()
	Register(mux, Deps{Services: svc, Conflicts: cf, Kind: system.InitOpenWrt, CoreService: "sing-box", StatusCache: cache})

	rec := do(mux, http.MethodGet, "/api/openbox/service/status")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "standalone-mihomo-123") {
		t.Fatalf("status=%d %s", rec.Code, rec.Body.String())
	}
	if svc.snaps != 1 || svc.statusCalls != 1 || cf.withCalls != 1 || cf.calls != 0 {
		t.Fatalf("snapshot reads=%d statusSnap=%d conflictSnap=%d fallback=%d", svc.snaps, svc.statusCalls, cf.withCalls, cf.calls)
	}
	if svc.statusSnap == nil || svc.statusSnap != cf.snap {
		t.Fatalf("运行时长和冲突检测应复用同一个快照: %p vs %p", svc.statusSnap, cf.snap)
	}
	// 缓存命中:不再读快照/查状态/查冲突。
	_ = do(mux, http.MethodGet, "/api/openbox/service/status")
	if svc.snaps != 1 || svc.statusCalls != 1 || cf.withCalls != 1 {
		t.Fatalf("缓存命中后仍有调用: snaps=%d status=%d conflicts=%d", svc.snaps, svc.statusCalls, cf.withCalls)
	}
}
