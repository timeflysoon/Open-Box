package update

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// testUpdateShSha256 是 update.sh.sha256 附件内容的校验和部分(64 位小写十六进制,后面跟两个空格和 update.sh)。
const testUpdateShSha256 = "653c0b0b448ee2fa1690c9652018cc52b516bd304ffe429dcbbf439b7629419d"

// useLiveTestServer 把“GitHub 直连/镜像/API”都指到本地假服务器,且不探测真实本机代理。
func useLiveTestServer(t *testing.T, github, api string, mirrors []string, proxy string) {
	t.Helper()
	og, oa, om, op := updateGitHubBase, updateAPIBase, builtinUpdateMirrors, localProxyProbe
	updateGitHubBase, updateAPIBase = github, api
	builtinUpdateMirrors = mirrors
	localProxyProbe = func() string { return proxy }
	t.Cleanup(func() {
		updateGitHubBase, updateAPIBase, builtinUpdateMirrors, localProxyProbe = og, oa, om, op
	})
}

func TestLiveLatestDirectRedirect(t *testing.T) {
	var mu sync.Mutex
	var methods, paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/releases/download/v1.1.600/update.sh.sha256") {
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
			return
		}
		http.Redirect(w, r, "https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.600", http.StatusFound)
	}))
	defer srv.Close()
	// 直连源使用本服务器的地址，Location 仍是真实 GitHub 路径，tagFromReleaseURL 只看路径。
	useLiveTestServer(t, srv.URL, srv.URL, nil, "")

	c := &Checker{Arch: "amd64"}
	tag, via, err := c.latestLive(context.Background(), "auto")
	if err != nil || tag != "v1.1.600" || via != "direct" {
		t.Fatalf("tag=%q via=%q err=%v", tag, via, err)
	}
	if len(methods) != 2 || methods[0] != http.MethodHead || !strings.HasSuffix(paths[0], "/releases/latest") ||
		methods[1] != http.MethodGet || !strings.HasSuffix(paths[1], "/releases/download/v1.1.600/update.sh.sha256") {
		t.Fatalf("应 HEAD releases/latest 一次(不跟随跳转)+ 取该版本 update.sh.sha256 一次: methods=%v paths=%v", methods, paths)
	}
	res, err := c.Check(context.Background(), "v1.1.563")
	if err != nil || !res.HasUpdate || res.Latest != "v1.1.600" || res.Via != "direct" {
		t.Fatalf("check=%+v err=%v", res, err)
	}
}

func TestLiveLatestFallsBackToMirrorSequentially(t *testing.T) {
	var mu sync.Mutex
	directHits, mirrorHits := 0, 0
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		directHits++
		mu.Unlock()
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer direct.Close()
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mirrorHits++
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/releases/download/v1.1.700/update.sh.sha256") {
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/releases/latest") {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/releases/tag/v1.1.700", http.StatusFound)
	}))
	defer mirrorSrv.Close()
	// 镜像前缀必须带尾斜杠；把假服务器地址当作前缀，测试同时覆盖 <前缀><完整地址> 的拼法。
	prefix := mirrorSrv.URL + "/"
	useLiveTestServer(t, direct.URL, direct.URL, []string{prefix}, "")

	tag, via, err := (&Checker{Arch: "amd64"}).latestLive(context.Background(), "auto")
	if err != nil || tag != "v1.1.700" || via != prefix {
		t.Fatalf("tag=%q via=%q err=%v", tag, via, err)
	}
	// 直连只问一次 HEAD(502 再问一次 atom 兜底),随后按顺序换到镜像:HEAD 拿到 tag,再取一次 update.sh.sha256 确认是路由器正式版。
	if mirrorHits != 2 || directHits != 2 {
		t.Fatalf("直连失败后应换镜像成功(HEAD + update.sh.sha256): direct=%d mirror=%d", directHits, mirrorHits)
	}
}

func TestLiveLatestAtomFallbackOrdersVersions(t *testing.T) {
	var mu sync.Mutex
	var atomHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		atomHits++
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			// 有些镜像不回跳转，只回 200；应继续走 atom，而不是把 200 当版本号。
			_, _ = io.WriteString(w, "<html>not a redirect</html>")
		case strings.HasSuffix(r.URL.Path, "/update.sh.sha256"):
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
		case strings.HasSuffix(r.URL.Path, "/releases.atom"):
			_, _ = io.WriteString(w, `<?xml version="1.0"?><feed>
<entry><link href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.599"/></entry>
<entry><link href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.610"/></entry>
<entry><link href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.600"/></entry>
</feed>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	useLiveTestServer(t, srv.URL, srv.URL, nil, "")

	tag, via, err := (&Checker{Arch: "amd64"}).latestLive(context.Background(), "auto")
	if err != nil || tag != "v1.1.610" || via != "direct" {
		t.Fatalf("tag=%q via=%q err=%v", tag, via, err)
	}
	if atomHits == 0 {
		t.Fatal("atom 兜底没有被请求")
	}
}

// 526 的 isRouterRelease:没有 update.sh.sha256(或内容不是 64 位十六进制)的发布不算路由器正式版,
// HEAD 指到它也要跳过,回退 atom 按版本从高到低找第一个带升级脚本校验和的版本。
func TestLiveLatestRequiresRouterReleaseAsset(t *testing.T) {
	feed := `<?xml version="1.0"?><feed>
<entry><link href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.900"/></entry>
<entry><link href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.899"/></entry>
</feed>`
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			http.Redirect(w, r, "/releases/tag/v1.1.900", http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/releases.atom"):
			_, _ = io.WriteString(w, feed)
		case strings.HasSuffix(r.URL.Path, "/v1.1.900/update.sh.sha256"):
			_, _ = io.WriteString(w, "not-a-checksum")
		case strings.HasSuffix(r.URL.Path, "/v1.1.899/update.sh.sha256"):
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	useLiveTestServer(t, srv.URL, srv.URL, nil, "")

	tag, via, err := (&Checker{Arch: "amd64"}).latestLive(context.Background(), "auto")
	if err != nil || tag != "v1.1.899" || via != "direct" {
		t.Fatalf("应跳过没有升级脚本校验和的 v1.1.900 取 v1.1.899: tag=%q via=%q err=%v", tag, via, err)
	}

	// 所有候选都不带合法校验和:报 526 同款错误,而不是把不带升级脚本的版本当最新版。
	none := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			http.Redirect(w, r, "/releases/tag/v1.1.900", http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/releases.atom"):
			_, _ = io.WriteString(w, feed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer none.Close()
	useLiveTestServer(t, none.URL, none.URL, nil, "")
	_, _, err = (&Checker{Arch: "amd64"}).latestLive(context.Background(), "auto")
	if err == nil || !strings.Contains(err.Error(), "没有找到包含升级脚本的路由器正式版") || !strings.Contains(err.Error(), "没能取到路由器最新版本号") {
		t.Fatalf("应报没有路由器正式版: %v", err)
	}
}

// 镜像顺序:ghfast.top 在前,其次 gh-proxy.com、gh.llkk.cc(同 462 的 UPDATE_MIRRORS / 上游 526 update.sh BUILTIN_MIRRORS)。
func TestBuiltinUpdateMirrorsOrder(t *testing.T) {
	if len(builtinUpdateMirrors) != 3 || !strings.Contains(builtinUpdateMirrors[0], "ghfast.top") ||
		!strings.Contains(builtinUpdateMirrors[1], "gh-proxy.com") || !strings.Contains(builtinUpdateMirrors[2], "gh.llkk.cc") {
		t.Fatalf("内置镜像顺序不对: %v", builtinUpdateMirrors)
	}
}

func TestLiveLatestUsesLocalProxy(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	var host string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		host = r.Host
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/update.sh.sha256") {
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
			return
		}
		http.Redirect(w, r, "/releases/tag/v1.1.777", http.StatusFound)
	}))
	defer proxy.Close()
	useLiveTestServer(t, "http://github.test", "http://api.test", nil, proxy.URL)

	tag, via, err := (&Checker{Arch: "amd64"}).latestLive(context.Background(), "direct")
	if err != nil || tag != "v1.1.777" || via != "direct" {
		t.Fatalf("tag=%q via=%q err=%v", tag, via, err)
	}
	if hits != 2 || host != "github.test" {
		t.Fatalf("应经本机 mixed 入站访问 github.test(HEAD latest + update.sh.sha256): hits=%d host=%q", hits, host)
	}
}

func TestPlanLiveBuildsReleaseAssetURLs(t *testing.T) {
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			http.Redirect(w, r, "/releases/tag/v1.1.600", http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/releases/download/v1.1.600/update.sh.sha256") {
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
			return
		}
		http.NotFound(w, r)
	}))
	defer direct.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer fail.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			http.Redirect(w, r, "/releases/tag/v1.1.700", http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/releases/download/v1.1.700/update.sh.sha256") {
			_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
			return
		}
		http.NotFound(w, r)
	}))
	defer mirror.Close()
	useLiveTestServer(t, direct.URL, direct.URL, []string{mirror.URL + "/"}, "")

	c := &Checker{Arch: "amd64"}
	p, err := c.Plan(context.Background(), "auto", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Tag != "v1.1.600" || p.Arch != "amd64" || p.Via != "" {
		t.Fatalf("plan=%+v", p)
	}
	wantArchive := direct.URL + "/timeflysoon/Open-Box/releases/download/v1.1.600/openbox-v1.1.600-linux-amd64.tar.gz"
	wantSums := direct.URL + "/timeflysoon/Open-Box/releases/download/v1.1.600/SHA256SUMS"
	if p.Archive.Name != "openbox-v1.1.600-linux-amd64.tar.gz" || p.Archive.URL != wantArchive ||
		p.Sums.Name != "SHA256SUMS" || p.Sums.URL != wantSums {
		t.Fatalf("archive=%+v sums=%+v", p.Archive, p.Sums)
	}
	// 指定 tag 时不再探最新版，直接按该 tag 拼地址。
	p2, err := c.Plan(context.Background(), "direct", "v1.1.599")
	if err != nil || p2.Tag != "v1.1.599" || !strings.Contains(p2.Archive.URL, "/releases/download/v1.1.599/") {
		t.Fatalf("plan2=%+v err=%v", p2, err)
	}

	// auto 下直连不可用则用镜像，Via 保留镜像前缀供下载器拼地址。
	useLiveTestServer(t, fail.URL, fail.URL, []string{mirror.URL + "/"}, "")
	p3, err := c.Plan(context.Background(), "mirror", "")
	if err != nil || p3.Tag != "v1.1.700" || p3.Via != mirror.URL+"/" {
		t.Fatalf("plan3=%+v err=%v", p3, err)
	}
}

func TestFetchLiveTextSingleAttemptOnServerError(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.Error(w, "temporary", http.StatusBadGateway)
	}))
	defer srv.Close()
	_, status, err := (&Checker{}).fetchLiveText(context.Background(), liveSource{}, srv.URL, 1024)
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") || status != 0 || hits != 1 {
		t.Fatalf("5xx 不重试,只问一次: status=%d err=%v hits=%d", status, err, hits)
	}
}

// 直连不通、第一个镜像也不行时,按顺序一个一个问(462 的 fetchLatestTag):全程同一时刻最多一个请求在飞。
func TestLiveLatestMirrorsTriedOneByOne(t *testing.T) {
	var mu sync.Mutex
	var log []string
	var inFlight, maxInFlight int
	handler := func(name string, redirect bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			log = append(log, name+" "+r.Method+" "+r.URL.Path)
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			inFlight--
			mu.Unlock()
			if strings.HasSuffix(r.URL.Path, "/update.sh.sha256") {
				_, _ = io.WriteString(w, testUpdateShSha256+"  update.sh")
				return
			}
			if redirect && r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/releases/latest") {
				http.Redirect(w, r, "/releases/tag/v1.1.800", http.StatusFound)
				return
			}
			http.Error(w, "nope", http.StatusBadGateway)
		}
	}
	direct := httptest.NewServer(handler("direct", false))
	defer direct.Close()
	m1 := httptest.NewServer(handler("m1", false))
	defer m1.Close()
	m2 := httptest.NewServer(handler("m2", true))
	defer m2.Close()
	useLiveTestServer(t, direct.URL, direct.URL, []string{m1.URL + "/", m2.URL + "/"}, "")

	tag, via, err := (&Checker{Arch: "amd64"}).latestLive(context.Background(), "auto")
	if err != nil || tag != "v1.1.800" || via != m2.URL+"/" {
		t.Fatalf("tag=%q via=%q err=%v", tag, via, err)
	}
	if maxInFlight != 1 {
		t.Fatalf("来源只能逐个尝试,同一时刻最多一个请求: max=%d log=%v", maxInFlight, log)
	}
	// 顺序:直连(HEAD latest,再 atom)→ m1(HEAD latest,再 atom)→ m2(HEAD latest 拿到跳转就停)。
	firstM2 := -1
	for i, l := range log {
		if strings.HasPrefix(l, "m2 ") {
			firstM2 = i
			break
		}
	}
	if firstM2 < 0 || !strings.HasPrefix(log[0], "direct ") {
		t.Fatalf("顺序不对: log=%v", log)
	}
	before := strings.Join(log[:firstM2], "|")
	if !strings.Contains(before, "direct HEAD") || !strings.Contains(before, "m1 HEAD") {
		t.Fatalf("m2 之前应先试过直连和 m1: log=%v", log)
	}
	after := strings.Join(log[firstM2:], "|")
	if strings.Contains(after, "m1 ") || strings.Contains(after, "direct ") {
		t.Fatalf("拿到版本号就停,不再回头问前面的来源: log=%v", log)
	}
}

func TestOpenRetriesAfterConnectionReset(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if n == 1 {
			// 模拟首连被 TLS/连接重置：直接劫持并关掉底层连接。
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			return
		}
		_, _ = io.WriteString(w, "payload")
	}))
	defer srv.Close()
	var got string
	err := open(context.Background(), &http.Client{}, srv.URL, func(r io.Reader, _ int64) error {
		b, err := io.ReadAll(r)
		got = string(b)
		return err
	})
	if err != nil || got != "payload" || hits != 2 {
		t.Fatalf("got=%q err=%v hits=%d", got, err, hits)
	}
}

func TestNotesLiveAtomFallbackConvertsHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/releases/tags/"):
			http.Error(w, "rate limited", http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/releases.atom"):
			_, _ = io.WriteString(w, `<feed><entry>
<id>tag:github.com,2008:Repository/1/v1.1.600</id>
<updated>2026-12-28T08:24:24Z</updated>
<link rel="alternate" href="https://github.com/timeflysoon/Open-Box/releases/tag/v1.1.600"/>
<title>v1.1.600</title>
<content type="html">&lt;h2&gt;标题&lt;/h2&gt;&lt;ul&gt;&lt;li&gt;修了 &lt;code&gt;check&lt;/code&gt;&lt;/li&gt;&lt;li&gt;第二项&lt;/li&gt;&lt;/ul&gt;</content>
</entry></feed>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	useLiveTestServer(t, srv.URL, srv.URL, nil, "")

	n := (&Checker{Arch: "amd64"}).Notes(context.Background(), "v1.1.600")
	if n.Note == nil {
		t.Fatalf("应回退 atom: %+v", n)
	}
	if n.Note.Version != "v1.1.600" || !strings.HasPrefix(n.Note.Date, "2026-12-28") ||
		!strings.Contains(n.Note.Body, "## 标题") || !strings.Contains(n.Note.Body, "- 修了 `check`") ||
		!strings.Contains(n.Note.Body, "- 第二项") || strings.Contains(n.Note.Body, "<") {
		t.Fatalf("atom 说明=%+v", n.Note)
	}
	if n.Via != "direct" {
		t.Fatalf("via=%q", n.Via)
	}
}

func TestDownloadViasOrderAndDedupe(t *testing.T) {
	old := builtinUpdateMirrors
	builtinUpdateMirrors = []string{"https://m1.example/", "https://m2.example/"}
	t.Cleanup(func() { builtinUpdateMirrors = old })

	got := downloadVias("direct", "https://plan-mirror.example/", "https://cfg.example/")
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("direct 只能直连: %v", got)
	}
	got = downloadVias("mirror", "https://plan-mirror.example/", "https://cfg.example/")
	want := []string{"https://plan-mirror.example/", "https://cfg.example/", "https://m1.example/", "https://m2.example/"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("mirror 顺序=%v want %v", got, want)
	}
	got = downloadVias("auto", "https://plan-mirror.example/", "")
	want = []string{"", "https://plan-mirror.example/", "https://m1.example/", "https://m2.example/"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("auto 顺序=%v want %v", got, want)
	}
	got = downloadVias("auto", "api", "")
	want = []string{"", "https://m1.example/", "https://m2.example/"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("auto+api 顺序=%v want %v", got, want)
	}
}

func TestSpeedGuardReaderAbortsSlowSource(t *testing.T) {
	g := &speedGuardReader{
		r:       strings.NewReader("0123456789"),
		started: time.Now().Add(-time.Second),
		window:  10 * time.Millisecond,
		min:     1024,
	}
	buf := make([]byte, 16)
	n, err := g.Read(buf)
	if n != 10 {
		t.Fatalf("n=%d", n)
	}
	if _, ok := err.(errTooSlow); !ok {
		t.Fatalf("应报低速: %v", err)
	}
	// 速度足够时不报错。
	g2 := &speedGuardReader{r: strings.NewReader("0123456789"), started: time.Now().Add(-time.Second), window: 10 * time.Millisecond, min: 1}
	if _, err := g2.Read(buf); err != nil {
		t.Fatalf("够快不该报错: %v", err)
	}
}

func TestRunFallsBackToMirrorWhenDirectDownloadFails(t *testing.T) {
	s, f := newUpgradeService(t, files())
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(f.archive.archive)
	}))
	defer mirror.Close()
	old := builtinUpdateMirrors
	builtinUpdateMirrors = []string{mirror.URL + "/"}
	t.Cleanup(func() { builtinUpdateMirrors = old })
	f.set(func(f *fakeUpgrade) { f.failArchive = true })
	if err := s.Run("auto"); err != nil {
		t.Fatal(err)
	}
	st := waitJob(t, s)
	if st.Status.Stage != StageFailed || !strings.Contains(st.Status.Message, "还没有实现") {
		t.Fatalf("应走到提交前才停: %+v", st.Status)
	}
	for _, want := range []string{"换来源重试下载", "校验通过"} {
		if !strings.Contains(st.LogTail, want) {
			t.Fatalf("日志缺 %q:\n%s", want, st.LogTail)
		}
	}
	if st.Status.Source != mirror.URL+"/" {
		t.Fatalf("最终 source=%q", st.Status.Source)
	}
}

func TestNotesLiveUsesSourcesAndAssetFallback(t *testing.T) {
	var mu sync.Mutex
	apiHits, assetHits := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/repos/timeflysoon/Open-Box/releases/tags/v1.1.600"):
			mu.Lock()
			apiHits++
			mu.Unlock()
			_, _ = io.WriteString(w, `{"tag_name":"v1.1.600","published_at":"2026-12-28T00:00:00Z","body":"修了更新检查"}`)
		case strings.HasSuffix(r.URL.Path, "/releases/download/v1.1.600/release-notes.md"):
			mu.Lock()
			assetHits++
			mu.Unlock()
			_, _ = io.WriteString(w, "附件说明")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	useLiveTestServer(t, srv.URL, srv.URL, nil, "")

	n := (&Checker{Arch: "amd64"}).Notes(context.Background(), "v1.1.600")
	if n.Note == nil || n.Note.Body != "修了更新检查" || n.Note.Date == "" || n.Via != "direct" || apiHits != 1 {
		t.Fatalf("notes=%+v apiHits=%d", n, apiHits)
	}

	// API 不可用时回退 release-notes.md。
	failAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/releases/tags/") {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, "附件说明")
	}))
	defer failAPI.Close()
	useLiveTestServer(t, failAPI.URL, failAPI.URL, nil, "")
	n2 := (&Checker{Arch: "amd64"}).Notes(context.Background(), "v1.1.600")
	if n2.Note == nil || n2.Note.Body != "附件说明" || n2.Via != "direct" {
		t.Fatalf("notes fallback=%+v", n2)
	}
	_ = assetHits
}
