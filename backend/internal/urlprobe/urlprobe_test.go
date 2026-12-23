package urlprobe

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseExpected(t *testing.T) {
	ok := []string{"*", "", "200", "200/204", "200,204", "200-299", "200-399", "200/", "/200", " 200 ", "200-299/404"}
	for _, s := range ok {
		if _, _, err := parseExpected(s); err != nil {
			t.Errorf("parseExpected(%q) 应合法: %v", s, err)
		}
	}
	bad := []string{"2xx", "1000", "99", "600", "200-", "-300", "200-100", "* / 200", ",", "/"}
	for _, s := range bad {
		if _, _, err := parseExpected(s); err == nil {
			t.Errorf("parseExpected(%q) 应非法", s)
		}
	}
	// 默认值 200-399
	r, v, err := parseExpected("")
	if err != nil || v != "200-399" || !r.allows(200) || !r.allows(399) || r.allows(400) {
		t.Errorf("默认 expected = %+v %q %v", r, v, err)
	}
	r, _, _ = parseExpected("*")
	if !r.allows(200) || !r.allows(503) || !r.allows(401) {
		t.Errorf("* 应接受任意状态码")
	}
}

func TestValidate(t *testing.T) {
	base := URLProbeInput{URL: " http://127.0.0.1:3036/ ", Outbounds: []string{"直连", " 直连 ", ""}, Mode: "FULL", Method: "head", Expected: "", TimeoutMs: 1}
	pi, err := validate(base)
	if err != nil {
		t.Fatal(err)
	}
	if pi.urlRaw != "http://127.0.0.1:3036/" || pi.mode != ModeFull || pi.method != MethodHead || pi.expected != "200-399" || pi.timeout != 500*1e6 || len(pi.outbounds) != 1 {
		t.Errorf("validate = %+v", pi)
	}
	cases := []struct {
		in  URLProbeInput
		msg string
	}{
		{URLProbeInput{}, "url 不能为空"},
		{URLProbeInput{URL: "ftp://example.com/", Outbounds: []string{"x"}}, "目标 URL 格式无效：invalid URL: http or https required"},
		{URLProbeInput{URL: "not a url", Outbounds: []string{"x"}}, "目标 URL 格式无效：invalid URL"},
		{URLProbeInput{URL: "https://user:pass@example.com/", Outbounds: []string{"x"}}, "目标 URL 格式无效：invalid URL: userinfo not allowed"},
		{URLProbeInput{URL: "http://example.com/", Outbounds: []string{" "}}, "outbounds 不能为空"},
		{URLProbeInput{URL: "http://example.com/", Outbounds: []string{"x"}, Mode: "bogus"}, "mode 仅支持 fast 或 full"},
		{URLProbeInput{URL: "http://example.com/", Outbounds: []string{"x"}, Method: "POST"}, "method 仅支持 HEAD 或 GET"},
		{URLProbeInput{URL: "http://example.com/", Outbounds: []string{"x"}, Expected: "2xx"}, "expected 状态码表达式无效（示例：200-399、200/204 或 *）"},
		{URLProbeInput{URL: "http://example.com/", Outbounds: []string{"x"}, Method: "TLS"}, "TLS 测试仅支持面板单个出口的完整探测"},
		{URLProbeInput{URL: "https://example.com/", Outbounds: []string{"x", "y"}, Mode: "full", Method: "TLS"}, "TLS 测试仅支持面板单个出口的完整探测"},
	}
	for _, c := range cases {
		_, err := validate(c.in)
		var ie *InputError
		if !errors.As(err, &ie) || ie.Msg != c.msg {
			t.Errorf("validate(%+v) = %v,想要 %q", c.in, err, c.msg)
		}
	}
}

func TestResolve(t *testing.T) {
	proxies := map[string]clashProxy{
		"直连":      {Name: "直连", Type: "Direct"},
		"拒绝":      {Name: "拒绝", Type: "Reject"},
		"其他":      {Name: "其他", Type: "Selector", Now: "直连"},
		"Speed":   {Name: "Speed", Type: "Selector", Now: "US"},
		"US":      {Name: "US", Type: "AnyTLS"},
		"dnsmasq": {Name: "dnsmasq", Type: "Direct"},
	}
	d, b := builtinTags(proxies)
	if d != "直连" || b != "拒绝" {
		t.Fatalf("builtinTags = %q %q", d, b)
	}
	ref := resolve("Speed", proxies, d, b)
	if ref.leaf != "US" || ref.isDirect || ref.blocked || ref.errMsg != "" {
		t.Errorf("Speed ref = %+v", ref)
	}
	ref = resolve("其他", proxies, d, b)
	if ref.leaf != "直连" || !ref.isDirect || ref.errMsg != "" {
		t.Errorf("其他 ref = %+v", ref)
	}
	ref = resolve("direct", proxies, d, b)
	if ref.leaf != "直连" || !ref.isDirect || ref.apiName != "直连" {
		t.Errorf("direct ref = %+v", ref)
	}
	ref = resolve("Direct", proxies, d, b)
	if ref.leaf != "直连" || !ref.isDirect || ref.errMsg != "内核中没有此出口的当前选择" {
		t.Errorf("Direct ref = %+v", ref)
	}
	ref = resolve("拒绝", proxies, d, b)
	if !ref.blocked || ref.errMsg != "" {
		t.Errorf("拒绝 ref = %+v", ref)
	}
	ref = resolve("不存在", proxies, d, b)
	if ref.errMsg != "代理出口「不存在」不存在或已停用" || ref.leaf != "" {
		t.Errorf("不存在 ref = %+v", ref)
	}
}

func TestFastProbeAgainstFakeController(t *testing.T) {
	var seenAuth, seenPath, seenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/proxies" {
			_ = json.NewEncoder(w).Encode(map[string]any{"proxies": map[string]any{
				"直连":    map[string]any{"name": "直连", "type": "Direct"},
				"拒绝":    map[string]any{"name": "拒绝", "type": "Reject"},
				"Speed": map[string]any{"name": "Speed", "type": "Selector", "now": "US"},
				"US":    map[string]any{"name": "US", "type": "AnyTLS"},
			}})
			return
		}
		seenAuth = r.Header.Get("Authorization")
		seenPath = r.URL.EscapedPath()
		seenQuery = r.URL.RawQuery
		if strings.Contains(r.URL.Path, "Speed") {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"unexpected status 200"}`))
			return
		}
		_, _ = w.Write([]byte(`{"delay":7}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	svc := New(Deps{Controller: func() (string, string, error) { return addr, "sec", nil }})
	res, err := svc.Probe(context.Background(), URLProbeInput{
		URL: "http://127.0.0.1:3036/", Outbounds: []string{"直连", "Speed", "拒绝", "不存在"}, Mode: "fast", TimeoutMs: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "fast" || len(res.Results) != 4 {
		t.Fatalf("res = %+v", res)
	}
	if !res.Results[0].OK || res.Results[0].DelayMs != 7 || !res.Results[0].IsDirect || res.Results[0].ResolvedLeaf != "直连" {
		t.Errorf("direct result = %+v", res.Results[0])
	}
	if res.Results[1].OK || !strings.HasPrefix(res.Results[1].Error, "clash api GET /proxies/Speed/delay?") || !strings.Contains(res.Results[1].Error, "status 503: {\"error\":\"unexpected status 200\"}") {
		t.Errorf("speed result = %+v", res.Results[1])
	}
	if !res.Results[2].Blocked || res.Results[2].Error != "当前出口拒绝连接" {
		t.Errorf("blocked result = %+v", res.Results[2])
	}
	if res.Results[3].Error != "代理出口「不存在」不存在或已停用" {
		t.Errorf("missing result = %+v", res.Results[3])
	}
	if seenAuth != "Bearer sec" || seenPath != "/proxies/Speed/delay" || !strings.Contains(seenQuery, "timeout=500") || !strings.Contains(seenQuery, "expected=200-399") {
		t.Errorf("clash 请求 auth=%q path=%q query=%q", seenAuth, seenPath, seenQuery)
	}
}

func TestFullDirectProbeAndExpected(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	ctl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"proxies": map[string]any{
			"直连": map[string]any{"name": "直连", "type": "Direct"},
		}})
	}))
	defer ctl.Close()
	addr := strings.TrimPrefix(ctl.URL, "http://")
	svc := New(Deps{Controller: func() (string, string, error) { return addr, "", nil }})
	res, err := svc.Probe(context.Background(), URLProbeInput{
		URL: ts.URL + "/x", Outbounds: []string{"直连"}, Mode: "full", Method: "HEAD", Expected: "*", TimeoutMs: 2000,
	})
	if err != nil || len(res.Results) != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	r := res.Results[0]
	if !r.OK || r.Status != 204 || r.DelayMs < 1 || !r.IsDirect || r.ResolvedLeaf != "直连" {
		t.Errorf("result = %+v", r)
	}
	// expected 不匹配
	res, _ = svc.Probe(context.Background(), URLProbeInput{
		URL: ts.URL + "/x", Outbounds: []string{"直连"}, Mode: "full", Method: "HEAD", Expected: "200", TimeoutMs: 2000,
	})
	r = res.Results[0]
	if r.OK || r.Status != 204 || r.Error != "HTTP 204 不符合预期 200" {
		t.Errorf("mismatch result = %+v", r)
	}
	// http URL 的 TLS 被参数校验拒绝
	if _, err := svc.Probe(context.Background(), URLProbeInput{
		URL: ts.URL + "/x", Outbounds: []string{"直连"}, Mode: "full", Method: "TLS",
	}); err == nil {
		t.Errorf("http TLS 应报 InputError")
	}
}
