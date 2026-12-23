package unlockschedule

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/nodeunlock"
)

type fakeSched struct {
	runs   []bool
	status nodeunlock.ScheduleStatus
}

func (f *fakeSched) Status(context.Context) nodeunlock.ScheduleStatus { return f.status }
func (f *fakeSched) TriggerRun(force bool, trigger string) bool {
	f.runs = append(f.runs, force)
	return true
}

func TestStatusAndRun(t *testing.T) {
	fs := &fakeSched{status: nodeunlock.ScheduleStatus{
		Schedule: nodeunlock.DefaultScheduleConfig(), CorrelatedHoldPlatforms: []string{},
		Policies: map[string]nodeunlock.UnlockPolicyStatus{},
	}}
	mux := http.NewServeMux()
	Register(mux, Deps{Scheduler: fs})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/openbox/unlock-schedule/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"active", "running", "progress", "schedule", "lastRunAt", "nextRunAt", "dedupedNodes", "dedupedChecks", "correlatedHoldPlatforms", "lastError", "policies"} {
		if _, ok := got[key]; !ok {
			t.Errorf("status missing key %q: %s", key, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/openbox/unlock-schedule/run", strings.NewReader(`{"force":true}`))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	var runResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if rec.Code != http.StatusOK || len(fs.runs) != 1 || !fs.runs[0] || runResp["ok"] != true || runResp["reason"] != "queued" || runResp["started"] != true || runResp["status"] == nil {
		t.Fatalf("run resp=%d runs=%v body=%s", rec.Code, fs.runs, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/openbox/unlock-schedule/run", nil))
	if rec.Code != http.StatusOK || len(fs.runs) != 2 || fs.runs[1] {
		t.Fatalf("empty body run resp=%d runs=%v", rec.Code, fs.runs)
	}
}
