package failover

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMihomoSwitchPersistsAndClosesFailedConnections(t *testing.T) {
	k, _, m := setupSwitchReady(t, nil)
	var mu sync.Mutex
	var persists []string
	m.isMihomo = func() bool { return true }
	m.persistMihomo = func(_ context.Context, group, target string) error {
		mu.Lock()
		persists = append(persists, group+"->"+target)
		mu.Unlock()
		return nil
	}
	m.persistSelection = func(_ context.Context, group, target string) error {
		mu.Lock()
		persists = append(persists, "sel:"+group+"->"+target)
		mu.Unlock()
		return nil
	}
	closeCh := make(chan FailedConnectionsRequest, 1)
	m.closeConns = func(_ context.Context, req FailedConnectionsRequest) error {
		closeCh <- req
		return nil
	}
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "b" {
		t.Fatalf("应切到 b: %s", k.selected("G"))
	}
	mu.Lock()
	gotPersist := append([]string{}, persists...)
	mu.Unlock()
	if len(gotPersist) != 1 || gotPersist[0] != "G->b" {
		t.Fatalf("mihomo 切换应持久化一次: %v", gotPersist)
	}
	select {
	case req := <-closeCh:
		if req.Group != "G" || req.Previous != "a" || req.Selected != "b" ||
			req.URL != "http://t.test/204" || req.Expected != "" || req.Reason != "lane-failed" {
			t.Fatalf("清理请求参数不对: %+v", req)
		}
		if req.MaxAgeMS != 120000 { // 60000ms 间隔 ×2,夹在 [30s, 24h]
			t.Fatalf("maxAgeMS=%d want 120000", req.MaxAgeMS)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("切换成功后应异步调用失败连接清理")
	}
	snap := m.Snapshot()[0]
	if snap.LastSwitch == nil || snap.LastSwitch.To.Ref != "b" || snap.Status != "backup" {
		t.Fatalf("切换状态不对: %+v", snap)
	}
}

func TestMihomoPersistSkipsInternalTargets(t *testing.T) {
	k := newKernel()
	k.all["G"] = append(k.all["G"], "__fo:g:l", "__uf:private", "b")
	var mu sync.Mutex
	var persists []string
	m := NewManager(Options{
		Kernel:   k,
		IsMihomo: func() bool { return true },
		PersistMihomo: func(_ context.Context, group, target string) error {
			mu.Lock()
			persists = append(persists, group+"->"+target)
			mu.Unlock()
			return nil
		},
	})
	for _, target := range []string{"__fo:g:l", "__uf:private", "__fo:reject"} {
		k.mu.Lock()
		k.sel["G"] = "a"
		k.mu.Unlock()
		got, err := m.switchTo(context.Background(), "G", target)
		if err != nil || got != target {
			t.Fatalf("switchTo %q: got=%q err=%v", target, got, err)
		}
	}
	if len(persists) != 0 {
		t.Fatalf("内部派生前缀目标不得持久化: %v", persists)
	}
	// 普通目标才持久化(单节点节点 tag 与多节点页签子组 tag 都持久化)
	k.mu.Lock()
	k.sel["G"] = "a"
	k.mu.Unlock()
	if _, err := m.switchTo(context.Background(), "G", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.switchTo(context.Background(), "G", "sub2"); err != nil {
		t.Fatal(err)
	}
	if len(persists) != 2 || persists[0] != "G->b" || persists[1] != "G->sub2" {
		t.Fatalf("普通目标应持久化: %v", persists)
	}
}

func TestMihomoSwitchToMultiNodeLanePersistsAndClosesConnections(t *testing.T) {
	k := newKernel()
	clk := &clock{t: time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)}
	var persistMu sync.Mutex
	var persists []string
	closeCh := make(chan FailedConnectionsRequest, 1)
	m := NewManager(Options{
		Kernel:   k,
		Now:      clk.Now,
		IsMihomo: func() bool { return true },
		PersistMihomo: func(_ context.Context, group, target string) error {
			persistMu.Lock()
			persists = append(persists, group+"->"+target)
			persistMu.Unlock()
			return nil
		},
		CloseFailedConnections: func(_ context.Context, req FailedConnectionsRequest) error {
			closeCh <- req
			return nil
		},
	})
	m.SetPlan(testPlan())
	m.Step(context.Background())
	m.Wait()
	k.setFail("a", "b")
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	clk.Add(10 * time.Second)
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "sub2" {
		t.Fatalf("应切到多节点页签子组 sub2: %s", k.selected("G"))
	}
	persistMu.Lock()
	got := append([]string{}, persists...)
	persistMu.Unlock()
	if len(got) != 1 || got[0] != "G->sub2" {
		t.Fatalf("多节点页签目标也应持久化: %v", got)
	}
	select {
	case req := <-closeCh:
		if req.Selected != "sub2" || req.Previous != "a" || req.Reason != "lane-failed" {
			t.Fatalf("多节点切换清理请求不对: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("多节点切换后应异步清理失败连接")
	}
}

func TestMihomoPersistFailureDoesNotRollbackSwitch(t *testing.T) {
	k, _, m := setupSwitchReady(t, nil)
	logs := &logSink{}
	m.logfFn = logs.add
	m.isMihomo = func() bool { return true }
	m.persistMihomo = func(context.Context, string, string) error {
		return context.DeadlineExceeded // 任意错误
	}
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "b" {
		t.Fatalf("持久化失败不回滚已成功的切换: %s", k.selected("G"))
	}
	snap := m.Snapshot()[0]
	if snap.LastSwitch == nil || snap.LastSwitch.To.Ref != "b" || snap.Status != "backup" {
		t.Fatalf("切换状态应保留: %+v", snap)
	}
	if !strings.Contains(logs.text(), "[failover] G 持久化 mihomo 切换失败:context deadline exceeded") {
		t.Fatalf("应记持久化失败日志: %s", logs.text())
	}
}

func TestNonMihomoPersistsSnapshotAndSkipsMihomoHooks(t *testing.T) {
	k, _, m := setupSwitchReady(t, nil)
	var mu sync.Mutex
	var persisted []string
	closed := 0
	m.isMihomo = func() bool { return false }
	m.persistMihomo = func(context.Context, string, string) error {
		mu.Lock()
		persisted = append(persisted, "mihomo")
		mu.Unlock()
		return nil
	}
	m.persistSelection = func(_ context.Context, group, target string) error {
		mu.Lock()
		persisted = append(persisted, group+"->"+target)
		mu.Unlock()
		return nil
	}
	m.closeConns = func(context.Context, FailedConnectionsRequest) error {
		mu.Lock()
		closed++
		mu.Unlock()
		return nil
	}
	m.Step(context.Background())
	m.Wait()
	if k.selected("G") != "b" {
		t.Fatalf("sing-box 切换照常: %s", k.selected("G"))
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	p := append([]string{}, persisted...)
	c := closed
	mu.Unlock()
	if len(p) != 1 || p[0] != "G->b" || c != 0 {
		t.Fatalf("非 mihomo 应只写 selections 快照、不调 mihomo 持久化 / 清理连接: persist=%v close=%d", p, c)
	}
}

func TestPersistSelectionSkipsInternalTargets(t *testing.T) {
	k := newKernel()
	k.all["G"] = append(k.all["G"], "__fo:g:l", "__uf:private", "b", "sub2")
	var mu sync.Mutex
	var persisted []string
	m := NewManager(Options{
		Kernel:   k,
		IsMihomo: func() bool { return false },
		PersistSelection: func(_ context.Context, group, target string) error {
			mu.Lock()
			persisted = append(persisted, group+"->"+target)
			mu.Unlock()
			return nil
		},
		PersistMihomo: func(context.Context, string, string) error {
			mu.Lock()
			persisted = append(persisted, "mihomo")
			mu.Unlock()
			return nil
		},
	})
	for _, target := range []string{"__fo:g:l", "__uf:private", "__fo:reject"} {
		k.mu.Lock()
		k.sel["G"] = "a"
		k.mu.Unlock()
		if got, err := m.switchTo(context.Background(), "G", target); err != nil || got != target {
			t.Fatalf("switchTo %q: got=%q err=%v", target, got, err)
		}
	}
	if len(persisted) != 0 {
		t.Fatalf("内部前缀目标不得写入快照: %v", persisted)
	}
	for _, target := range []string{"b", "sub2"} {
		k.mu.Lock()
		k.sel["G"] = "a"
		k.mu.Unlock()
		if _, err := m.switchTo(context.Background(), "G", target); err != nil {
			t.Fatal(err)
		}
	}
	if len(persisted) != 2 || persisted[0] != "G->b" || persisted[1] != "G->sub2" {
		t.Fatalf("普通目标应写快照: %v", persisted)
	}
}

func TestCloseFailedConnectionsErrorIsLoggedOnly(t *testing.T) {
	k, clk, m := setupSwitchReady(t, nil)
	logs := &logSink{}
	m.logfFn = logs.add
	m.isMihomo = func() bool { return true }
	m.closeConns = func(context.Context, FailedConnectionsRequest) error {
		return &statusErr{code: 503}
	}
	m.Step(context.Background())
	m.Wait()
	waitFor(t, func() bool { return strings.Contains(logs.text(), "断开故障连接重试耗尽:HTTP 503") })
	snap := m.Snapshot()[0]
	if k.selected("G") != "b" || snap.LastSwitch == nil || snap.LastSwitch.To.Ref != "b" || snap.Status != "backup" {
		t.Fatalf("连接清理失败不应影响切换状态: %+v", snap)
	}
	// 下一次调度照常
	clk.Add(60 * time.Second)
	m.Step(context.Background())
	m.Wait()
	if g := m.Snapshot()[0]; g.InFlight || g.Paused == "kernel" {
		t.Fatalf("清理失败不应影响下次调度: %+v", g)
	}
}

type statusErr struct{ code int }

func (e *statusErr) Error() string { return "HTTP 503" }

func TestFailedConnectionsMaxAgeClamp(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want int64
	}{
		{time.Second, 30000},
		{60000 * time.Millisecond, 120000},
		{20 * time.Hour, 86400000},
		{0, 600000},
	}
	for _, c := range cases {
		if got := failedConnectionsMaxAgeMS(c.in); got != c.want {
			t.Errorf("failedConnectionsMaxAgeMS(%v)=%d want %d", c.in, got, c.want)
		}
	}
}

func TestCloseFailedConnectionsHTTP(t *testing.T) {
	old := connectionRetryDelay
	connectionRetryDelay = time.Millisecond
	defer func() { connectionRetryDelay = old }()

	var mu sync.Mutex
	var attempts int
	var gotBody map[string]any
	var gotAuth, gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openbox/failover/connections" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		attempts++
		n := attempts
		gotAuth, gotCT = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		_ = json.Unmarshal(b, &gotBody)
		mu.Unlock()
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(`{"closed":2}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	req := FailedConnectionsRequest{
		Group: "G", Previous: "a", Selected: "b", URL: "http://t.test/204",
		Expected: "204", MaxAgeMS: 120000, Reason: "all-failed",
	}
	if err := CloseFailedConnectionsHTTP(context.Background(), addr, "s3", req); err != nil {
		t.Fatalf("重试两次后第三次成功应返回 nil: %v", err)
	}
	mu.Lock()
	if attempts != 3 || gotAuth != "Bearer s3" || gotCT != "application/json" {
		t.Fatalf("attempts=%d auth=%q ct=%q", attempts, gotAuth, gotCT)
	}
	for _, key := range []string{"group", "previous", "selected", "url", "expected", "maxAgeMS", "reason"} {
		if _, ok := gotBody[key]; !ok {
			t.Fatalf("请求体缺少 %s: %v", key, gotBody)
		}
	}
	if gotBody["reason"] != "all-failed" || gotBody["group"] != "G" || gotBody["selected"] != "b" {
		t.Fatalf("请求体值不对: %v", gotBody)
	}
	mu.Unlock()

	// lane-failed(默认失败原因)不出现在请求体里
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = nil
		_ = json.Unmarshal(b, &gotBody)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer okSrv.Close()
	req.Reason = "lane-failed"
	if err := CloseFailedConnectionsHTTP(context.Background(), strings.TrimPrefix(okSrv.URL, "http://"), "", req); err != nil {
		t.Fatalf("成功应返回 nil: %v", err)
	}
	mu.Lock()
	if _, has := gotBody["reason"]; has {
		t.Fatalf("lane-failed 不应带 reason: %v", gotBody)
	}
	mu.Unlock()

	// 重试耗尽返回 HTTP 状态码
	badAttempts := 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badAttempts++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	err := CloseFailedConnectionsHTTP(context.Background(), strings.TrimPrefix(bad.URL, "http://"), "", req)
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("重试耗尽应返回 HTTP 503: %v", err)
	}
	if badAttempts != 3 {
		t.Fatalf("默认重试 3 次,实际 %d", badAttempts)
	}
}
