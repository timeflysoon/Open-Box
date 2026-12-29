package latency

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/core"
	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/nodegroups"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

var (
	buildOnce sync.Once
	corePath  string
	buildErr  error
)

// realCore 编译仓库里的 core/ 当真核心用;没有 Go 工具链或编译失败时跳过。
func realCore(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "obcore")
		if err != nil {
			buildErr = err
			return
		}
		corePath = filepath.Join(dir, "openbox-core")
		if runtime.GOOS == "windows" {
			corePath += ".exe" // Windows 上没有扩展名的文件运行不了
		}
		cmd := exec.Command("go", "build", "-o", corePath, "./cmd/openbox-core")
		cmd.Dir = filepath.Join("..", "..", "..", "..", "core")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("%w: %s", err, out)
		}
	})
	if buildErr != nil {
		t.Skipf("编译不了 core,跳过: %v", buildErr)
	}
	return corePath
}

// fwdProxy 是测试用的前向代理:CONNECT 逐层回 200(链式时隧道里还有一层),最后的普通请求回 204。
func fwdProxy(t *testing.T) (port int, hits func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	bump := func() { mu.Lock(); n++; mu.Unlock() }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bump()
		c, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		_ = rw.Flush()
		br := bufio.NewReader(rw)
		for {
			in, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			bump()
			if in.Method == http.MethodConnect {
				_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
				continue
			}
			_, _ = c.Write([]byte("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n"))
			return
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

type env struct {
	mux    *http.ServeMux
	subs   *subs.Service
	prof   *profile.Service
	hist   *latencyhistory.Service
	groups *nodegroups.Service
}

func newEnv(t *testing.T, singbox_ string) *env {
	t.Helper()
	cc := core.New(realCore(t))
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	e := &env{subs: subs.New(st, nil), mux: http.NewServeMux()}
	e.prof = profile.New(st, profile.CoreAdapter{C: cc}, nil)
	groups := nodegroups.New(st, nodegroups.CoreAdapter{C: cc}, e.subs, nodegroups.ChainsFromProfile(e.prof))
	e.groups = groups
	gen := singbox.NewGenerator(cc, st, e.prof, groups, e.subs, singbox.System{}, singbox.Options{
		RulesetDir: "/data/rules", CacheFile: "/data/cache.db", CertPath: "/etc/c.crt", KeyPath: "/etc/c.key",
	})
	e.hist = &latencyhistory.Service{Store: st}
	Register(e.mux, Deps{Gen: gen, Subs: e.subs, Profiles: e.prof, Runner: &probe.Runner{Bin: singbox_, Dir: t.TempDir()}, History: e.hist})
	return e
}

func needSingBox(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("sing-box")
	if err != nil {
		// 云端 Actions 里装了 sing-box,这些用例必须真跑:缺依赖时跳过就等于「绿勾但没测」。
		// 2026-12-07 为此在 CI 里设 REQUIRE_SINGBOX=1,让缺依赖直接红。
		if os.Getenv("REQUIRE_SINGBOX") != "" {
			t.Fatalf("没有 sing-box,而 REQUIRE_SINGBOX 已设置:云端跑测试时缺依赖必须红,不能跳: %v", err)
		}
		t.Skip("没有 sing-box,跳过(设 REQUIRE_SINGBOX=1 可让缺依赖直接失败)")
	}
	return p
}

// 511 订阅分享链接不接受 http(s) 行（链式代理 input 才用 parseHTTPProxy）；测试里需要
// 本地前向代理节点时，用等价 sing-box JSON HTTP outbound，不改变被测的延迟/链式路径。
func httpProxySub(port int, tags ...string) string {
	outs := make([]any, 0, len(tags))
	for _, tag := range tags {
		outs = append(outs, map[string]any{
			"type": "http", "tag": tag, "server": "127.0.0.1", "server_port": port,
			"username": "u", "password": "p",
		})
	}
	b, _ := json.Marshal(map[string]any{"outbounds": outs})
	return string(b)
}

func (e *env) addSub(t *testing.T, name, content string) {
	t.Helper()
	nm := name
	if _, err := e.subs.Create(context.Background(), subs.Input{Name: &nm, Source: &subs.Source{Content: content}, Rename: map[string]any{"enabled": false}}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) post(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

type result struct {
	OK     bool   `json:"ok"`
	Ms     int    `json:"ms"`
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

func decodeResults(t *testing.T, w *httptest.ResponseRecorder) []result {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("状态 %d: %s", w.Code, w.Body)
	}
	var out struct {
		Results []result `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Results
}

const target = "http://t.invalid/"

func TestStoredJobs(t *testing.T) {
	bin := needSingBox(t)
	port, hits := fwdProxy(t)
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(port, "PX 01"))

	// 第 3 个 job 用的是默认 urltest 组名。先确认这个组真的在:否则它和「已删除的节点」
	// 一样,只是因为名字不存在才 not-found —— 断言会空转(2026-12-07 就这么绿了很久)。
	gs, err := e.groups.Groups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inGroup := false
	for _, g := range gs {
		if m, ok := g.(map[string]any); ok && m["name"] == "所有-自动" {
			inGroup = true
		}
	}
	if !inGroup {
		t.Fatalf("默认组「所有-自动」不在节点组里,后面那条 not-found 就证明不了「组不参与节点测速」: %v", gs)
	}

	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"jobs": []any{
		map[string]any{"tag": "PX 01", "url": target},
		map[string]any{"tag": "已删除的节点", "url": target},
		map[string]any{"tag": "所有-自动", "url": target}, // 是默认的 urltest 组(82a801da 起默认组叫这个名)
	}, "timeoutMs": 3000})
	res := decodeResults(t, w)
	if len(res) != 3 {
		t.Fatalf("结果数 %d", len(res))
	}
	if !res[0].OK || res[0].Ms < 1 {
		t.Fatalf("节点应通: %+v", res[0])
	}
	if hits() == 0 {
		t.Fatal("应经节点(前向代理)转发")
	}
	for _, i := range []int{1, 2} {
		if res[i].OK || res[i].Reason != "not-found" {
			t.Fatalf("jobs[%d] 应为 not-found: %+v", i, res[i])
		}
	}
	// 通了的节点记进历史并随响应带回整份;没测的(not-found)不记
	var body struct {
		History latencyhistory.History `json:"history"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if got := body.History["PX 01"]; len(got) != 1 || got[0].Delay < 1 {
		t.Fatalf("响应的 history 里应有 PX 01 的一条样本: %+v", body.History)
	}
	if _, has := body.History["已删除的节点"]; has {
		t.Errorf("not-found 不该记: %+v", body.History)
	}
	if h, _, _ := e.hist.Get(context.Background()); len(h["PX 01"]) != 1 {
		t.Errorf("应已写进服务端的延迟历史: %+v", h)
	}
}

func TestStoredJobsRecordFalse(t *testing.T) {
	bin := needSingBox(t)
	port, _ := fwdProxy(t)
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(port, "PX 01"))
	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"jobs": []any{
		map[string]any{"tag": "PX 01", "url": target, "record": false},
	}, "timeoutMs": 3000})
	if res := decodeResults(t, w); len(res) != 1 || !res[0].OK {
		t.Fatalf("应通: %+v", res)
	}
	// 516:全都 record=false 不记新样本,但响应仍带 history(整份)与 updatedAt
	var body struct {
		History   latencyhistory.History `json:"history"`
		UpdatedAt *int64                 `json:"updatedAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.History == nil || body.UpdatedAt == nil {
		t.Errorf("全都 record=false 时响应仍应带 history 和 updatedAt: %s", w.Body)
	}
	if h, _, _ := e.hist.Get(context.Background()); len(h) != 0 {
		t.Errorf("record=false 不该记: %+v", h)
	}
}

func TestStoredJobsStream(t *testing.T) {
	bin := needSingBox(t)
	port, _ := fwdProxy(t)
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(port, "PX 01", "PX 02"))

	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"progress": true, "jobs": []any{
		map[string]any{"tag": "PX 01", "url": target}, map[string]any{"tag": "PX 02", "url": target}, map[string]any{"tag": "nope", "url": target},
	}})
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	done := map[int]bool{}
	var final []result
	var finalHist latencyhistory.History
	lines := 0
	sc := bufio.NewScanner(w.Body)
	for sc.Scan() {
		lines++
		if lines == 1 && sc.Text() != `{"done":[]}` {
			t.Fatalf("首行应为空 done(516 对齐 462/526): %q", sc.Text())
		}
		var msg struct {
			Done    []int                  `json:"done"`
			Results []result               `json:"results"`
			History latencyhistory.History `json:"history"`
			Error   string                 `json:"error"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			t.Fatalf("不是 JSON 行: %q", sc.Text())
		}
		if msg.History != nil {
			finalHist = msg.History
		}
		if msg.Error != "" {
			t.Fatal(msg.Error)
		}
		for _, i := range msg.Done {
			done[i] = true
		}
		if msg.Results != nil {
			final = msg.Results
		}
	}
	if lines < 5 { // 首行空 done + 3 个 done + 末行 results
		t.Fatalf("行数不对: %d", lines)
	}
	if len(done) != 3 || len(final) != 3 || !final[0].OK || !final[1].OK || final[2].Reason != "not-found" {
		t.Fatalf("done=%v final=%+v", done, final)
	}
	// 带进度的返回:最后一行除了 results 还带整份 history,没测的 nope 不记
	if len(finalHist["PX 01"]) != 1 || len(finalHist["PX 02"]) != 1 {
		t.Fatalf("最后一行应带 history: %+v", finalHist)
	}
	if _, has := finalHist["nope"]; has {
		t.Errorf("not-found 不该记: %+v", finalHist)
	}
}

func TestPreview(t *testing.T) {
	bin := needSingBox(t)
	port, hits := fwdProxy(t)
	e := newEnv(t, bin)
	// 预览没有逐个任务的地址,用档案里的 testUrl
	if _, err := e.prof.Patch(context.Background(), map[string]any{"testUrl": target}); err != nil {
		t.Fatal(err)
	}
	// 没保存的订阅:内容直接给,按预览出来的节点名测
	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{
		"content": httpProxySub(port, "PV 01"), "name": "X", "tags": []string{"PV 01", "没有"},
		"renameOptions": map[string]any{"enabled": false},
	})
	res := decodeResults(t, w)
	if len(res) != 2 || !res[0].OK || res[1].Reason != "not-found" {
		t.Fatalf("%+v", res)
	}
	if hits() == 0 {
		t.Fatal("应经节点转发")
	}
	// 预览不应落盘
	recs, _ := e.subs.List(context.Background())
	if len(recs) != 0 {
		t.Fatalf("预览不该保存订阅: %d", len(recs))
	}
	if w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"content": "x", "tags": []string{}}); w.Code != 400 {
		t.Fatalf("tags 为空应 400: %d", w.Code)
	}
	// 登录来源已实装:loginId 认不出(这里没登录过)与预览同口径,回 400
	if w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"loginId": "abc", "tags": []string{"a"}}); w.Code != 400 {
		t.Fatalf("未知 loginId 应 400: %d %s", w.Code, w.Body)
	}
}

// 526:预览测速按「原名 + occurrences[i]」找节点;同名出站要能分别测,越界/不存在回
// not-found 且 error 为 "not found";请求里的 testUrl 优先于档案测速地址。
func TestPreviewOccurrencesAndTestURL(t *testing.T) {
	bin := needSingBox(t)
	port, hits := fwdProxy(t)
	e := newEnv(t, bin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	// 档案里的默认地址是 t.invalid,只有请求里的 testUrl 生效才可能成功。
	content := fmt.Sprintf(`{"outbounds":[
		{"type":"http","tag":"Dup","server":"127.0.0.1","server_port":%d,"username":"u","password":"p"},
		{"type":"http","tag":"Dup","server":"127.0.0.1","server_port":1,"username":"u","password":"p"}
	]}`, port)
	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{
		"content": content, "name": "T", "renameOptions": map[string]any{"enabled": false},
		"tags": []string{"Dup", "Dup", "Dup", "Dup"}, "occurrences": []any{1.0, 0.0, 5.0, "0"},
		"testUrl": srv.URL, "timeoutMs": 2500,
	})
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res := decodeResults(t, w)
	if len(res) != 4 {
		t.Fatalf("结果数不对: %+v", res)
	}
	if res[0].OK || !res[1].OK || hits() == 0 {
		t.Fatalf("同名节点应按 occurrences 分别取第 2 / 第 1 个: %+v hits=%d", res, hits())
	}
	// 5 越界;字符串 "0" 不是数字,回退到该标签本次请求里的第 4 次出现(下标 3),同样越界。
	if res[2].OK || res[2].Reason != "not-found" || res[2].Error != "not found" {
		t.Fatalf("越界 occurrence 应 not-found + not found: %+v", res[2])
	}
	if res[3].OK || res[3].Reason != "not-found" || res[3].Error != "not found" {
		t.Fatalf("非数字 occurrence 按同名出现次序回退后应越界 not-found: %+v", res[3])
	}
	// 改名后预览表给的是原名(originalTag),测速仍应按原名找到改名后的节点。
	if w := e.post(t, "/api/openbox/nodes/latency", map[string]any{
		"content": httpProxySub(port, "香港 01"), "name": "T", "renameOptions": map[string]any{"enabled": true},
		"tags": []string{"香港 01"}, "testUrl": srv.URL, "timeoutMs": 2500,
	}); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	} else if res := decodeResults(t, w); len(res) != 1 || !res[0].OK {
		t.Fatalf("按原名应测到改名后的节点: %+v", res)
	}
}

func TestPreviewOccurrenceParsing(t *testing.T) {
	raw := []any{1.9, -1.0, "1", nil, map[string]any{"0": 1.0}}
	arr := previewOccurrenceList(raw, len(raw))
	// 1.9 向下取整为 1;负数 / 字符串 / null / 对象按「该标签的第几次出现」回退。
	for i, want := range []int{1, 1, 2, 3, 4} {
		if got := previewOccurrenceAt(arr, i, i); got != want {
			t.Errorf("occurrences[%d]: got %d, want %d", i, got, want)
		}
	}
	// 缺省、非数组、长度不匹配:整份忽略,按 fallback。
	for _, raw := range []any{"bad", map[string]any{"0": 1.0}, 1.0, nil, []any{1.0}} {
		if got := previewOccurrenceList(raw, 2); got != nil {
			t.Errorf("应忽略 occurrences: %v -> %v", raw, got)
		}
	}
	if got := previewOccurrenceAt(nil, 0, 1); got != 1 {
		t.Errorf("缺省应按 fallback: %d", got)
	}
	if got := previewOccurrenceAt([]any{123456789.0}, 0, 0); got != 1000000 {
		t.Errorf("超大值应封顶: %d", got)
	}
	if got := previewTestURL(" http://a.test/ ", "fallback"); got != "http://a.test/" {
		t.Errorf("合法 testUrl 应生效: %q", got)
	}
	for _, bad := range []any{"", "ftp://x", "not a url", "http://", 123.0, nil} {
		if got := previewTestURL(bad, "fallback"); got != "fallback" {
			t.Errorf("非法 testUrl 应回落: %v -> %q", bad, got)
		}
	}
}

func TestChain(t *testing.T) {
	bin := needSingBox(t)
	port, hits := fwdProxy(t)
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(port, "PX 01"))

	w := e.post(t, "/api/openbox/chain-proxies/latency", map[string]any{
		"link": fmt.Sprintf("http://u:p@127.0.0.1:%d#CH", port), "upstream": "PX 01", "testUrl": target, "timeoutMs": 3000,
	})
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out["ok"] != true || out["via"] != "PX 01" || out["ms"] == nil {
		t.Fatalf("%v", out)
	}
	if hits() < 2 {
		t.Fatalf("链式应嵌套两层: %d", hits())
	}
	// 上游是组:via 取组里默认选中的节点
	w = e.post(t, "/api/openbox/chain-proxies/latency", map[string]any{
		"link": fmt.Sprintf("http://u:p@127.0.0.1:%d#CH", port), "upstream": "所有-自动", "testUrl": target, "timeoutMs": 3000,
	})
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out["via"] != "PX 01" {
		t.Fatalf("%d %v", w.Code, out)
	}
	for name, body := range map[string]map[string]any{
		"没有链接":   {"upstream": "PX 01"},
		"没有上游":   {"link": "http://u:p@127.0.0.1:1#CH"},
		"链接解析不了": {"link": "not a link", "upstream": "PX 01"},
	} {
		if w := e.post(t, "/api/openbox/chain-proxies/latency", body); w.Code != 400 {
			t.Fatalf("%s 应 400: %d %s", name, w.Code, w.Body)
		}
	}
	// 511：上游不是可测节点时返回 409，并说明此刻落在哪个节点。
	if w := e.post(t, "/api/openbox/chain-proxies/latency", map[string]any{
		"link": "http://u:p@127.0.0.1:1#CH", "upstream": "不存在的节点",
	}); w.Code != 409 || !strings.Contains(w.Body.String(), "不是可以测的节点") {
		t.Fatalf("上游不存在应 409: %d %s", w.Code, w.Body)
	}
}

func TestNoSingBox(t *testing.T) {
	port, _ := fwdProxy(t)
	e := newEnv(t, "/nonexistent/sing-box")
	e.addSub(t, "A", httpProxySub(port, "PX 01"))
	w := e.post(t, "/api/openbox/nodes/latency", map[string]any{"jobs": []any{map[string]any{"tag": "PX 01", "url": target}}})
	if w.Code != 503 || !strings.Contains(w.Body.String(), "sing-box") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestBadRequests(t *testing.T) {
	e := newEnv(t, "sing-box")
	for _, body := range []map[string]any{{}, {"jobs": []any{}}} {
		if w := e.post(t, "/api/openbox/nodes/latency", body); w.Code != 400 {
			t.Fatalf("%v 应 400: %d", body, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/openbox/nodes/latency", nil)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatalf("GET 应 404: %d", w.Code)
	}
}

func TestResolveVia(t *testing.T) {
	cfg := map[string]any{"outbounds": []any{
		map[string]any{"tag": "n1", "type": "trojan"},
		map[string]any{"tag": "n2", "type": "trojan"},
		map[string]any{"tag": "sel", "type": "selector", "outbounds": []any{"n1", "n2"}, "default": "n2"},
		map[string]any{"tag": "sel2", "type": "selector", "outbounds": []any{"n1", "n2"}},
		map[string]any{"tag": "auto", "type": "urltest", "outbounds": []any{"sel", "n1"}},
		map[string]any{"tag": "loop", "type": "selector", "outbounds": []any{"loop"}},
	}}
	for in, want := range map[string]string{"n1": "n1", "sel": "n2", "sel2": "n1", "auto": "n2", "不存在": "不存在"} {
		if got := ResolveVia(cfg, in); got != want {
			t.Errorf("ResolveVia(%q)=%q want %q", in, got, want)
		}
	}
	if got := ResolveVia(cfg, "loop"); got != "loop" {
		t.Errorf("成环应止步: %q", got)
	}
}

// ipProxy 是 fwdProxy 的变体:隧道里发往 443 端口的 CONNECT(出口 IP 接口)桥接到本机的 TLS 服务 tlsAddr,
// 其余照旧(CONNECT 回 200,普通请求回 204)。这样白名单里的真实主机名不用真上网也能走完整条链路。
func ipProxy(t *testing.T, tlsAddr string) (port int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		_ = rw.Flush()
		br := bufio.NewReader(rw)
		for {
			in, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			if in.Method != http.MethodConnect {
				_, _ = c.Write([]byte("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n"))
				return
			}
			_, _ = c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
			if _, p, _ := net.SplitHostPort(in.Host); p == "443" {
				up, err := net.Dial("tcp", tlsAddr)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, br); _ = up.Close() }()
				_, _ = io.Copy(c, up)
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// fakeIPServices 扮演 Net.Coffee 的 cdn-cgi/trace(上游链式测速用的就是它)。
// 对齐上游 v0.1.396:出口 IP 只查 Net.Coffee 一家,不再有 ip.sb / ipwho.is / ipapi.is。
func fakeIPServices(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cdn-cgi/trace" {
			_, _ = w.Write([]byte(traceSampleIP))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// traceSampleIP 是 Net.Coffee cdn-cgi/trace 的形状(h= 必须是 ip.net.coffee,否则前端认不出来)。
const traceSampleIP = "fl=1\nh=ip.net.coffee\nip=203.0.113.9\nts=1\nloc=TL\n"

func TestChainIP(t *testing.T) {
	bin := needSingBox(t)
	port := ipProxy(t, fakeIPServices(t))
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(port, "PX 01"))
	link := fmt.Sprintf("http://u:p@127.0.0.1:%d#CH", port)
	call := func(ipUrls any) (int, map[string]any) {
		body := map[string]any{"link": link, "upstream": "PX 01", "testUrl": target, "timeoutMs": 3000}
		if ipUrls != nil {
			body["ipUrls"] = ipUrls
		}
		w := e.post(t, "/api/openbox/chain-proxies/latency", body)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// 上游 v0.1.396 起出口 IP 只查 Net.Coffee 的 cdn-cgi/trace;正文原样交回,测速结果不受影响
	code, out := call([]string{"https://ip.net.coffee/cdn-cgi/trace"})
	ip, _ := out["ip"].(map[string]any)
	if code != 200 || out["ok"] != true || out["via"] != "PX 01" || ip == nil || ip["ok"] != true || ip["url"] != "https://ip.net.coffee/cdn-cgi/trace" {
		t.Fatalf("%d %v", code, out)
	}
	if body, _ := ip["body"].(string); !strings.Contains(body, "h=ip.net.coffee") || !strings.Contains(body, "ip=203.0.113.9") {
		t.Fatalf("正文应原样交回: %v", ip)
	}

	// 接口失败(回的是 404):ip.ok=false 并带原因,不带 url / body;测速本身照常成功。
	// 只传了一个地址时 runJob 不会加主机名前缀(fails 只有一条),所以错误就是裸的 "HTTP 404"。
	code, out = call([]string{"https://ip.net.coffee/not-a-trace"})
	ip, _ = out["ip"].(map[string]any)
	if code != 200 || out["ok"] != true || ip == nil || ip["ok"] != false || ip["url"] != nil || ip["body"] != nil ||
		ip["error"] != "HTTP 404" {
		t.Fatalf("%d %v", code, out)
	}

	// 没带 / 带了空数组:没有 ip 字段
	for _, v := range []any{nil, []string{}} {
		if code, out = call(v); code != 200 || out["ok"] != true || out["ip"] != nil {
			t.Fatalf("%v → %d %v", v, code, out)
		}
	}

	// 不在白名单里的地址一律 400，511 文案为「IP 信息接口仅支持 Net.Coffee」，而且一个请求都不会发出去
	for _, bad := range [][]string{
		{"http://ip.net.coffee/cdn-cgi/trace"}, {"https://example.com/ip"}, {"https://u:p@ip.net.coffee"}, {"https://ip.net.coffee:8443"},
		{""}, {"ip.net.coffee"}, {"https://ip.net.coffee", "https://evil.test"}, {"https://ip.net.coffee.evil.test"},
		// 旧的三家已不再放行(对齐上游 v0.1.396)
		{"https://api.ip.sb/geoip"}, {"https://ipwho.is"}, {"https://api.ipapi.is"},
	} {
		code, out = call(bad)
		if msg, _ := out["error"].(string); code != 400 || msg != "IP 信息接口仅支持 Net.Coffee" {
			t.Fatalf("%v 应 400 且提示仅支持 Net.Coffee: %d %v", bad, code, out)
		}
	}
}

// 线路本身不通(上游节点的端口是关的):测速失败,IP 这一项也如实失败,不会因此让整个请求报错。
func TestChainIPLineDown(t *testing.T) {
	bin := needSingBox(t)
	port := ipProxy(t, fakeIPServices(t))
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := l.Addr().(*net.TCPAddr).Port
	l.Close()
	e := newEnv(t, bin)
	e.addSub(t, "A", httpProxySub(dead, "PX 01"))
	w := e.post(t, "/api/openbox/chain-proxies/latency", map[string]any{
		"link": fmt.Sprintf("http://u:p@127.0.0.1:%d#CH", port), "upstream": "PX 01", "testUrl": target, "timeoutMs": 2000,
		"ipUrls": []string{"https://ip.net.coffee/cdn-cgi/trace"},
	})
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	ip, _ := out["ip"].(map[string]any)
	if w.Code != 200 || out["ok"] != false || ip == nil || ip["ok"] != false || ip["error"] == "" {
		t.Fatalf("%d %v", w.Code, out)
	}
}

func TestNormalizeIPURLs(t *testing.T) {
	got, err := normalizeIPURLs([]string{" https://IP.net.coffee/cdn-cgi/trace ", "https://ip.net.coffee/cdn-cgi/trace", "https://ip.net.coffee/#x", "https://ip.net.coffee:443"})
	want := []string{"https://ip.net.coffee/cdn-cgi/trace", "https://ip.net.coffee/", "https://ip.net.coffee"}
	if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
		// 主机名转小写、去掉默认端口 443、去掉片段,再按完整地址去重,保持原顺序
		t.Fatalf("%v %v", got, err)
	}
	var many []string
	for i := 0; i < 6; i++ {
		many = append(many, fmt.Sprintf("https://ip.net.coffee/%d", i))
	}
	if _, err := normalizeIPURLs(many); err == nil || !strings.Contains(err.Error(), "ipUrls") {
		t.Fatalf("超过 5 个应拒绝: %v", err)
	}
	if got, err := normalizeIPURLs(nil); err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestDecodeChainReqTopLevelTypeErrorsMatch511(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"[]", "json: cannot unmarshal array into Go value of type map[string]interface {}"},
		{`"x"`, "json: cannot unmarshal string into Go value of type map[string]interface {}"},
	} {
		if _, msg := decodeChainReq([]byte(c.body)); msg != c.want {
			t.Fatalf("%s: %q", c.body, msg)
		}
	}
}
