package controllerproxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestForbiddenInternalSelectorSwitchReturns403WithoutForwarding(t *testing.T) {
	resolverCalled := false
	h := New(func() (Target, error) {
		resolverCalled = true
		return Target{}, context.DeadlineExceeded
	})
	var guardCalls []string
	h.OnForbiddenSelectorSwitch(func(method, tag string) bool {
		guardCalls = append(guardCalls, method+" "+tag)
		return tag == "__fo:g:L1" || tag == "__fo:reject" || tag == "__uf:block" || tag == "__ob:x"
	})
	before, after := 0, 0
	h.OnSelectorSwitchBefore(func(context.Context, string, string) { before++ })
	h.OnSelectorSwitch(func(context.Context, string, string) { after++ })
	mux := http.NewServeMux()
	mux.Handle(PrefixREST+"/", h.REST())
	p := httptest.NewServer(mux)
	defer p.Close()

	for _, raw := range []string{"__fo%3Ag%3AL1", "__fo%3Areject", "__uf%3Ablock", "__ob%3Ax"} {
		req, _ := http.NewRequest(http.MethodPut, p.URL+"/api/controller/proxies/"+raw, strings.NewReader(`{"name":"n"}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var m map[string]string
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("%s 应返回 JSON: %d %s", raw, resp.StatusCode, body)
		}
		if resp.StatusCode != http.StatusForbidden || m["message"] != "不允许直接切换内部保留出站" {
			t.Fatalf("%s 应 403 + 精确文案: %d %v", raw, resp.StatusCode, m)
		}
		if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s 应 no-store: %q", raw, cc)
		}
	}
	// 非法 / 空 body 也应在解析前先被拦截
	req, _ := http.NewRequest(http.MethodPut, p.URL+"/api/controller/proxies/__fo%3Ag%3AL1", strings.NewReader(`{bad`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("坏 body 的内部 tag 也应先被 403 拦截: %d", resp.StatusCode)
	}
	if resolverCalled {
		t.Fatal("内部保留出站被拒时不应解析 / 连接内核")
	}
	if before != 0 || after != 0 {
		t.Fatalf("被拒时不应触发任何切换回调: before=%d after=%d", before, after)
	}
	if len(guardCalls) != 5 {
		t.Fatalf("每次 PUT 应只调用一次 guard: %v", guardCalls)
	}
}

func TestAllowedManualLaneSwitchHookOrderAndGuardScope(t *testing.T) {
	var mu sync.Mutex
	var events []string
	var guardCalls []string
	kernel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		events = append(events, "proxy "+r.Method+" "+r.URL.Path+" "+string(body))
		mu.Unlock()
		if strings.Contains(r.URL.Path, "fail") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"bad"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer kernel.Close()

	h := New(fixed(strings.TrimPrefix(kernel.URL, "http://"), ""))
	h.OnForbiddenSelectorSwitch(func(method, tag string) bool {
		mu.Lock()
		guardCalls = append(guardCalls, method+" "+tag)
		mu.Unlock()
		return tag == "__fo:g:L1"
	})
	h.OnSelectorSwitchBefore(func(_ context.Context, group, choice string) {
		mu.Lock()
		events = append(events, "before "+group+" "+choice)
		mu.Unlock()
	})
	h.OnSelectorSwitch(func(_ context.Context, group, choice string) {
		mu.Lock()
		events = append(events, "after "+group+" "+choice)
		mu.Unlock()
	})
	mux := http.NewServeMux()
	mux.Handle(PrefixREST+"/", h.REST())
	p := httptest.NewServer(mux)
	defer p.Close()
	do := func(method, path, body string) int {
		req, _ := http.NewRequest(method, p.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 放行的手动页签子组:before → 转发内核 → after
	if code := do(http.MethodPut, "/api/controller/proxies/__fo%3Ag%3AL2", `{"name":"n1"}`); code != 200 {
		t.Fatalf("手动页签应放行: %d", code)
	}
	// 被拦截的自动页签子组:不转发、不触发 before/after
	if code := do(http.MethodPut, "/api/controller/proxies/__fo%3Ag%3AL1", `{"name":"n1"}`); code != 403 {
		t.Fatalf("自动页签应 403: %d", code)
	}
	// GET 内部 tag:不拦、不触发切换回调
	if code := do(http.MethodGet, "/api/controller/proxies/__fo%3Ag%3AL1", ""); code != 200 {
		t.Fatalf("GET 内部 tag 应放行: %d", code)
	}
	// 没有合法 name 的 PUT:不触发 before/after,但仍转发
	if code := do(http.MethodPut, "/api/controller/proxies/G", `{}`); code != 200 {
		t.Fatalf("空 name PUT 应转发: %d", code)
	}
	// 内核拒绝(400):before 触发过、after 不触发
	if code := do(http.MethodPut, "/api/controller/proxies/fail", `{"name":"n2"}`); code != 400 {
		t.Fatalf("失败 PUT 应透传 400: %d", code)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"before __fo:g:L2 n1",
		"proxy PUT /proxies/__fo:g:L2 {\"name\":\"n1\"}",
		"after __fo:g:L2 n1",
		"proxy GET /proxies/__fo:g:L1 ",
		"proxy PUT /proxies/G {}",
		"before fail n2",
		"proxy PUT /proxies/fail {\"name\":\"n2\"}",
	}
	if len(events) != len(want) {
		t.Fatalf("事件顺序不对:\n got=%v\nwant=%v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("事件[%d]=%q want %q\nall=%v", i, events[i], want[i], events)
		}
	}
	// guard 只对 PUT selector 路径调用(3 次:两个内部 PUT + G/fail 的 PUT,GET 不调用)
	if len(guardCalls) != 4 {
		t.Fatalf("guard 调用次数不符(仅 PUT): %v", guardCalls)
	}
}
