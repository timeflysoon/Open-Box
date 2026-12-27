package dnsfilter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
)

func TestPutPreflightFailureReturns400WithoutPatching(t *testing.T) {
	f := &fakeProfiles{p: map[string]any{"dns": map[string]any{"filter": dnsfilter.Default().ToMap()}}}
	var gotOld, gotNew dnsfilter.Settings
	called := false
	mux := http.NewServeMux()
	Register(mux, Deps{
		Profiles: f,
		Preflight: func(_ context.Context, old, nw dnsfilter.Settings) error {
			called = true
			gotOld, gotNew = old, nw
			return &dnsfilter.InputError{Msg: "超出设备内存限制：当前设备可用内存仅 40 MB（低于系统保留余量 48 MB），无法保存启用过滤配置"}
		},
	})
	body := `{"enabled":true,"lists":[{"id":"a","name":"A","url":"https://a.com/x","enabled":true}],"allowDomains":[],"autoUpdate":{"enabled":false,"days":1,"hour":4}}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/openbox/dns-filter", strings.NewReader(body)))
	if rec.Code != 400 || !called || len(f.patches) != 0 {
		t.Fatalf("code=%d called=%v patches=%d body=%s", rec.Code, called, len(f.patches), rec.Body)
	}
	var e map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if !strings.Contains(e["error"], "无法保存启用过滤配置") {
		t.Fatalf("error=%q", e["error"])
	}
	if !gotNew.Enabled || len(gotNew.Lists) != 1 || len(gotOld.Lists) != 1 {
		t.Fatalf("old=%+v new=%+v", gotOld, gotNew)
	}
}
