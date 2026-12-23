package probeurl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/urlprobe"
)

type fakeService struct {
	res *urlprobe.URLProbeResult
	err error
}

func (f fakeService) Probe(context.Context, urlprobe.URLProbeInput) (*urlprobe.URLProbeResult, error) {
	if f.res == nil && f.err == nil {
		return nil, &urlprobe.InputError{Msg: "bad"}
	}
	return f.res, f.err
}

func TestBadRequestShape(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Deps{Service: fakeService{}})
	for _, body := range []string{`{}`, `{"url":"http://x/","outbounds":"x"}`, `not json`} {
		req := httptest.NewRequest(http.MethodPost, "/api/open/probe/url", strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("%s -> %d %s", body, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || m["code"] != "INVALID_REQUEST" || m["message"] == "" {
			t.Errorf("%s -> %s", body, rec.Body.String())
		}
	}
}

func TestResponseNoHTMLEscape(t *testing.T) {
	res := &urlprobe.URLProbeResult{URL: "http://x/?a=1&b=2", Mode: "fast", Results: []urlprobe.URLProbeItemResult{{
		Outbound: "x", OK: false, Error: "clash api GET /proxies/x/delay?expected=204&force=true: status 503",
	}}}
	mux := http.NewServeMux()
	Register(mux, Deps{Service: fakeService{res: res}})
	req := httptest.NewRequest(http.MethodPost, "/api/open/probe/url", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, `\u0026`) || !strings.Contains(body, `"url":"http://x/?a=1&b=2"`) {
		t.Errorf("响应不应转义 &: %s", body)
	}
	if !strings.Contains(body, `"results":[{"outbound":"x","ok":false,`) {
		t.Errorf("字段顺序/形状: %s", body)
	}
}
