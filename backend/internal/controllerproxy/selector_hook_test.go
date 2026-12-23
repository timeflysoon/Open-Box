package controllerproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSelectorSwitchHookOnlyOnSuccessfulPut(t *testing.T) {
	k := newKernel(t, "s3")
	var mu sync.Mutex
	var calls [][2]string
	h := New(fixed(strings.TrimPrefix(k.URL, "http://"), "s3")).OnSelectorSwitch(func(_ context.Context, group, choice string) {
		mu.Lock()
		calls = append(calls, [2]string{group, choice})
		mu.Unlock()
	})
	mux := http.NewServeMux()
	mux.Handle(PrefixREST+"/", h.REST())
	p := httptest.NewServer(mux)
	defer p.Close()

	do := func(method, path, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, p.URL+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := do(http.MethodPut, "/api/controller/proxies/%E7%BB%84?x=1", `{"name":"HK 01"}`); code != 200 {
		t.Fatalf("PUT 应转发成功: %d", code)
	}
	if code := do(http.MethodGet, "/api/controller/proxies/%E7%BB%84", ""); code != 200 {
		t.Fatalf("GET status=%d", code)
	}
	if code := do(http.MethodPut, "/api/controller/proxies/%E7%BB%84/delay", `{"name":"HK"}`); code != 200 {
		t.Fatalf("子路径 status=%d", code)
	}
	if code := do(http.MethodPut, "/api/controller/proxies/%E7%BB%84", `{"name":""}`); code != 200 {
		t.Fatalf("空 name status=%d", code)
	}
	mu.Lock()
	got := append([][2]string{}, calls...)
	mu.Unlock()
	if len(got) != 1 || got[0][0] != "组" || got[0][1] != "HK 01" {
		t.Fatalf("仅成功的 selector PUT 应触发一次回调: %v", got)
	}

	// 内核返回失败(secret 不匹配 -> 401)时不触发回调。
	mu.Lock()
	calls = nil
	mu.Unlock()
	bad := New(fixed(strings.TrimPrefix(k.URL, "http://"), "wrong")).OnSelectorSwitch(func(_ context.Context, group, choice string) {
		mu.Lock()
		calls = append(calls, [2]string{group, choice})
		mu.Unlock()
	})
	mux2 := http.NewServeMux()
	mux2.Handle(PrefixREST+"/", bad.REST())
	p2 := httptest.NewServer(mux2)
	defer p2.Close()
	req, _ := http.NewRequest(http.MethodPut, p2.URL+"/api/controller/proxies/G", strings.NewReader(`{"name":"n"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("假内核应拒绝: %d", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 0 {
		t.Fatalf("失败的 PUT 不应触发回调: %v", calls)
	}
}
