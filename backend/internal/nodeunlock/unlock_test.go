package nodeunlock

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

// 位置约定:批里的任务按 providers 的顺序(迪士尼要三步串行,不进这一批),
// 后面接 netflix 的两个补充标题页。
const (
	atTikTok     = 0
	atPrime      = 1
	atNetflix    = 2
	atMax        = 3
	at4GTV       = 4
	atChatGPT    = 5
	atClaude     = 6
	atGemini     = 7
	atCopilot    = 8
	atGrok       = 9
	atDola       = 10
	atNetflixNF  = 11 // 70143836(非原创)
	atNetflixOG  = 12 // 80018499(原创)
	atChatGPTWeb = 13 // chatgpt.com 首页(524 起与 trace 并行探)
	totalResults = 14
)

func ok(code int) probe.Result { return probe.Result{OK: code >= 200 && code <= 299, Status: code} }

func redir(code int, loc string) probe.Result {
	return probe.Result{Status: code, Location: loc}
}

func withBody(code int, body string) probe.Result {
	return probe.Result{OK: code >= 200 && code <= 299, Status: code, Body: body}
}

func noResp(reason string) probe.Result { return probe.Result{Reason: reason} }

// defaults 造一份「全部正常」的探测结果(TW 线路),测试里只改关心的那几项。
func defaults() []probe.Result {
	out := make([]probe.Result, totalResults)
	out[atTikTok] = ok(200)
	out[atPrime] = ok(200)
	out[atNetflix] = redir(301, "https://www.netflix.com/tw-en/title/81280792")
	out[atMax] = ok(200)
	out[at4GTV] = withBody(202, `{"success":true}`)
	out[atChatGPT] = withBody(200, "fl=abc\nh=chatgpt.com\nip=1.2.3.4\nloc=TW\nwarp=off\n")
	// 正常首页:有 ChatGPT 标题、带脚本里常见的 VPN 字样也不误判(524 正常页面误判修复点之一)。
	out[atChatGPTWeb] = withBody(200, "<html><head><title>ChatGPT</title></head><body><script>const vpnTip='VPN'</script></body></html>")
	out[atClaude] = withBody(200, "fl=abc\nh=claude.ai\nip=1.2.3.4\nloc=TW\nwarp=off\n")
	out[atGemini] = withBody(200, `AF_initDataCallback(...,2,1,200,"TWN")`)
	out[atCopilot] = withBody(200, `{"id":"x","regionCode":"TW","isPro":false}`)
	out[atGrok] = withBody(200, "fl=abc\nh=grok.com\nip=1.2.3.4\nloc=JP\nwarp=off\n")
	out[atDola] = ok(200)
	out[atNetflixNF] = redir(301, "https://www.netflix.com/tw-en/title/70143836")
	out[atNetflixOG] = redir(301, "https://www.netflix.com/tw-en/title/80018499")
	return out
}

func fakeProbes(results []probe.Result, calls *int) Probes {
	return func(_ context.Context, _ string, urls []string) ([]probe.Result, error) {
		if calls != nil {
			*calls++
		}
		if results == nil {
			out := make([]probe.Result, len(urls))
			for i := range out {
				out[i] = probe.Result{Reason: "timeout"}
			}
			return out, nil
		}
		return results, nil
	}
}

// query 用给定的结果跑一次,返回按 id 索引的项。
func query(t *testing.T, results []probe.Result) map[string]Item {
	t.Helper()
	svc := &Service{Probes: fakeProbes(results, nil)}
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Streaming) != 6 || len(res.AI) != 6 {
		t.Fatalf("项数不对:%d / %d", len(res.Streaming), len(res.AI))
	}
	out := map[string]Item{}
	for _, it := range append(append([]Item{}, res.Streaming...), res.AI...) {
		out[it.ID] = it
	}
	return out
}

func TestClassifyStatus(t *testing.T) {
	cases := []struct {
		code   int
		status string
		detail string
	}{
		{200, StatusYes, ""},
		{204, StatusYes, ""},
		{301, StatusYes, ""},
		{401, StatusBanned, ""},
		{403, StatusBanned, ""},
		{404, StatusNo, ""},
		{405, StatusNo, ""},
		{429, StatusRestricted, DetailRateLimit},
		{451, StatusBanned, DetailVPN},
		{503, StatusFailed, ""},
		{0, StatusFailed, ""},
	}
	for _, c := range cases {
		status, detail := classifyStatus(c.code)
		if status != c.status || detail != c.detail {
			t.Errorf("%d: got %q/%q, want %q/%q", c.code, status, detail, c.status, c.detail)
		}
	}
}

func TestTraceReadsRegion(t *testing.T) {
	// 正常:loc=TW → yes + region
	if it := query(t, defaults())["chatgpt"]; it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("chatgpt:%+v", it)
	}
	// 200 但正文没有 loc(不是 trace):按失败算,不是「可用」
	r := defaults()
	r[atChatGPT] = withBody(200, "<html>login</html>")
	if it := query(t, r)["chatgpt"]; it.Status != StatusFailed {
		t.Fatalf("没有 loc 应判 failed:%+v", it)
	}
}

func TestTikTokUnavailableRedirect(t *testing.T) {
	// HK 的 /explore 302 到 /hk/about:该地区不提供,上游判 no
	r := defaults()
	r[atTikTok] = redir(302, "https://www.tiktok.com/hk/about")
	if it := query(t, r)["tiktok"]; it.Status != StatusNo {
		t.Fatalf("跳 /about 应判 no:%+v", it)
	}
	// 同站普通跳转仍算可用
	r = defaults()
	r[atTikTok] = redir(302, "https://www.tiktok.com/foryou")
	if it := query(t, r)["tiktok"]; it.Status != StatusYes {
		t.Fatalf("普通跳转应判 yes:%+v", it)
	}
}

func TestClaudeRegionBlocked(t *testing.T) {
	// trace 在哪个出口都 200,HK 这类不提供的地区只能按 loc 判 no(实测 HK 首页会 302 到
	// claude.com/app-unavailable-in-region),TW/KR/JP 判 yes。
	r := defaults()
	r[atClaude] = withBody(200, "fl=abc\nloc=HK\n")
	if it := query(t, r)["claude"]; it.Status != StatusNo || it.Region != "HK" {
		t.Fatalf("HK 应判 no:%+v", it)
	}
	if it := query(t, defaults())["claude"]; it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("TW 应判 yes:%+v", it)
	}
}

func TestGrokRegion(t *testing.T) {
	// grok 在 TW/HK/SG 判 banned(这些地区首页回 403 + Cloudflare 挑战页),KR/JP/MY 判 yes。
	for _, loc := range []string{"TW", "HK", "SG"} {
		r := defaults()
		r[atGrok] = withBody(200, "loc="+loc+"\n")
		if it := query(t, r)["grok"]; it.Status != StatusBanned || it.Region != loc {
			t.Fatalf("%s 应判 banned:%+v", loc, it)
		}
	}
	for _, loc := range []string{"KR", "JP", "MY"} {
		r := defaults()
		r[atGrok] = withBody(200, "loc="+loc+"\n")
		if it := query(t, r)["grok"]; it.Status != StatusYes {
			t.Fatalf("%s 应判 yes:%+v", loc, it)
		}
	}
}

func TestCopilotRegionCode(t *testing.T) {
	if it := query(t, defaults())["copilot"]; it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("copilot:%+v", it)
	}
	// 200 但不是预期的 JSON(登录页/挑战页)
	r := defaults()
	r[atCopilot] = withBody(200, "<html>sign in</html>")
	if it := query(t, r)["copilot"]; it.Status != StatusFailed {
		t.Fatalf("没有 regionCode 应判 failed:%+v", it)
	}
}

func TestNetflix(t *testing.T) {
	// 三个标题页都能打开 → 全部剧集 + 地区
	if it := query(t, defaults())["netflix"]; it.Status != StatusYes || it.Detail != DetailFull || it.Region != "TW" {
		t.Fatalf("全部剧集:%+v", it)
	}
	// 两个非原创都 404、只有原创能开 → 仅自制剧
	r := defaults()
	r[atNetflix] = ok(404)
	r[atNetflixNF] = ok(404)
	if it := query(t, r)["netflix"]; it.Status != StatusOriginals || it.Region != "TW" {
		t.Fatalf("仅自制剧:%+v", it)
	}
	// 三个都被封 → banned
	r = defaults()
	r[atNetflix] = ok(403)
	r[atNetflixNF] = ok(403)
	r[atNetflixOG] = ok(403)
	if it := query(t, r)["netflix"]; it.Status != StatusBanned {
		t.Fatalf("全封:%+v", it)
	}
	// 连不上 → failed
	r = defaults()
	r[atNetflix] = noResp("timeout")
	r[atNetflixNF] = noResp("timeout")
	r[atNetflixOG] = noResp("timeout")
	if it := query(t, r)["netflix"]; it.Status != StatusFailed || it.Detail != DetailTimeout {
		t.Fatalf("超时:%+v", it)
	}
}

func TestGeminiSorryPage(t *testing.T) {
	// 302 到 google.com/sorry = 异常流量验证页,上游判 failed
	r := defaults()
	r[atGemini] = redir(302, "https://www.google.com/sorry/index?continue=https://gemini.google.com/")
	if it := query(t, r)["gemini"]; it.Status != StatusFailed {
		t.Fatalf("sorry 页应判 failed:%+v", it)
	}
	// 直接 200 且正文地区是 Gemini 可用地区 → 可用
	if it := query(t, defaults())["gemini"]; it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("200 应判 yes/TW:%+v", it)
	}
	// 跳 accounts.google.com → failed/login_redirect
	r = defaults()
	r[atGemini] = redir(302, "https://accounts.google.com/ServiceLogin")
	if it := query(t, r)["gemini"]; it.Status != StatusFailed || it.Detail != "login_redirect" {
		t.Fatalf("登录跳转应判 login_redirect:%+v", it)
	}
	// 不支持的地区码(HKG → HK 不在可用表)→ no
	r = defaults()
	r[atGemini] = withBody(200, `...,2,1,200,"HKG"`)
	if it := query(t, r)["gemini"]; it.Status != StatusNo || it.Region != "HK" {
		t.Fatalf("HK 应判 no:%+v", it)
	}
}

func TestMaxStatus(t *testing.T) {
	// 探的是 hbomax.com 本身:200 → 可用,403 → 这个地区不提供,连不上 → failed
	if it := query(t, defaults())["max"]; it.Status != StatusYes {
		t.Fatalf("200 应判 yes:%+v", it)
	}
	r := defaults()
	r[atMax] = ok(403)
	if it := query(t, r)["max"]; it.Status != StatusBanned {
		t.Fatalf("403 应判 banned:%+v", it)
	}
	r = defaults()
	r[atMax] = noResp("timeout")
	if it := query(t, r)["max"]; it.Status != StatusFailed || it.Detail != DetailTimeout {
		t.Fatalf("超时应判 failed:%+v", it)
	}
}

func Test4GTVByRegion(t *testing.T) {
	// 526 上游按响应 JSON 的 success 字段判,与出口地区无关。
	if it := query(t, defaults())["4gtv"]; it.Status != StatusYes {
		t.Fatalf("success:true 应判 yes:%+v", it)
	}
	r := defaults()
	r[at4GTV] = withBody(202, `{"success":false}`)
	if it := query(t, r)["4gtv"]; it.Status != StatusNo {
		t.Fatalf("success:false 应判 no:%+v", it)
	}
	r = defaults()
	r[at4GTV] = withBody(202, `not-json`)
	if it := query(t, r)["4gtv"]; it.Status != StatusFailed {
		t.Fatalf("坏 JSON 应判 failed:%+v", it)
	}
	// 连不上 → failed
	r = defaults()
	r[at4GTV] = noResp("timeout")
	if it := query(t, r)["4gtv"]; it.Status != StatusFailed || it.Detail != DetailTimeout {
		t.Fatalf("超时应判 failed/timeout:%+v", it)
	}
}

func disneyProbes(batch []probe.Result, dev, tok, gq probe.Result) ProbesJobs {
	return func(_ context.Context, _ string, jobs []probe.Job) ([]probe.Result, error) {
		if len(jobs) == 1 {
			switch jobs[0].URL {
			case disneyDevicesURL:
				return []probe.Result{dev}, nil
			case disneyTokenURL:
				return []probe.Result{tok}, nil
			case disneyGraphQLURL:
				return []probe.Result{gq}, nil
			}
			return []probe.Result{{}}, nil
		}
		out := make([]probe.Result, len(jobs))
		copy(out, batch)
		return out, nil
	}
}

func disneyQuery(t *testing.T, dev, tok, gq probe.Result) Item {
	t.Helper()
	svc := &Service{ProbesJobs: disneyProbes(defaults(), dev, tok, gq)}
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range res.Streaming {
		if it.ID == "disneyplus" {
			return it
		}
	}
	t.Fatal("没有 disneyplus 项")
	return Item{}
}

const (
	disneyOKDev = `{"assertion":"eyJhbGciOiJIUzUxMiJ9.aaa.bbb"}`
	disneyOKTok = `{"refresh_token":"rt-123","access_token":"at-1"}`
	disneyOKGQ  = `{"data":{"refreshToken":{"activeSession":{"sessionId":"s1"}}},` +
		`"extensions":{"location":{"countryCode":"TW"},"inSupportedLocation":true}}`
)

func TestDisney(t *testing.T) {
	// 三步都通 → yes + 地区
	it := disneyQuery(t, withBody(201, disneyOKDev), withBody(200, disneyOKTok), withBody(200, disneyOKGQ))
	if it.Status != StatusYes || it.Region != "TW" {
		t.Fatalf("全通应判 yes/TW:%+v", it)
	}
	// 令牌端点回 forbidden-location(该地区不在授权范围)→ no
	tok := withBody(400, `{"error":"unauthorized_client","error_description":"forbidden-location"}`)
	if it := disneyQuery(t, withBody(201, disneyOKDev), tok, withBody(200, disneyOKGQ)); it.Status != StatusNo {
		t.Fatalf("forbidden-location 应判 no:%+v", it)
	}
	// 明确 not supported → no
	gq := withBody(200, `{"extensions":{"location":{"countryCode":"JP"},"inSupportedLocation":false}}`)
	if it := disneyQuery(t, withBody(201, disneyOKDev), withBody(200, disneyOKTok), gq); it.Status != StatusNo || it.Region != "JP" {
		t.Fatalf("not supported 应判 no/JP:%+v", it)
	}
	// 设备注册没给 assertion → failed
	if it := disneyQuery(t, withBody(500, ""), withBody(200, disneyOKTok), withBody(200, disneyOKGQ)); it.Status != StatusFailed {
		t.Fatalf("设备注册失败应判 failed:%+v", it)
	}
	// 令牌拿到了但 GraphQL 答非预期 → failed
	if it := disneyQuery(t, withBody(201, disneyOKDev), withBody(200, disneyOKTok), withBody(200, `{"data":{}}`)); it.Status != StatusFailed {
		t.Fatalf("GraphQL 无结论应判 failed:%+v", it)
	}
}

func TestQueryShapeAndOrder(t *testing.T) {
	svc := &Service{Probes: fakeProbes(defaults(), nil)}
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Source != Source || res.At == 0 {
		t.Fatalf("头不对:%+v", res)
	}
	wantStreaming := []string{"tiktok", "primevideo", "disneyplus", "netflix", "max", "4gtv"}
	wantAI := []string{"chatgpt", "claude", "gemini", "copilot", "grok", "dola"}
	for i, it := range res.Streaming {
		if it.ID != wantStreaming[i] {
			t.Errorf("流媒体 %d 应是 %s:%+v", i, wantStreaming[i], it)
		}
	}
	for i, it := range res.AI {
		if it.ID != wantAI[i] {
			t.Errorf("AI %d 应是 %s:%+v", i, wantAI[i], it)
		}
	}
	if res.AllFailed() {
		t.Error("有结论时不该算全部失败")
	}
}

func TestQueryCacheAndRefresh(t *testing.T) {
	now := time.Unix(1000, 0)
	calls := 0
	svc := &Service{Probes: fakeProbes(nil, &calls), Now: func() time.Time { return now }}

	// 526:没有缓存且不是刷新 → 立即回 12 个「未检测」占位,不发探测、不缓存。
	first, err := svc.Query(context.Background(), "n1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !first.OK || first.At != 0 || !first.Cached || calls != 0 || first.Streaming[0].Status != StatusUntested || first.AI[5].Status != StatusUntested {
		t.Fatalf("第一次应为未检测占位: %+v calls=%d", first, calls)
	}

	// refresh:true 才真的探测;结果带检测时间,每一项也带同一时间。
	got, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cached || calls != 1 || got.At == 0 || got.Streaming[0].Status == StatusUntested || got.Streaming[0].At != got.At {
		t.Fatalf("首次刷新: cached=%v calls=%d %+v", got.Cached, calls, got.Streaming[0])
	}

	second, _ := svc.Query(context.Background(), "n1", false)
	if !second.Cached || calls != 1 || second.At != got.At {
		t.Fatalf("缓存命中: cached=%v calls=%d at=%d", second.Cached, calls, second.At)
	}

	now = now.Add(5 * time.Second)
	third, _ := svc.Query(context.Background(), "n1", true)
	if !third.Cached || calls != 1 {
		t.Fatalf("15 秒内 refresh: cached=%v calls=%d", third.Cached, calls)
	}

	now = now.Add(20 * time.Second)
	fourth, _ := svc.Query(context.Background(), "n1", true)
	if fourth.Cached || calls != 2 {
		t.Fatalf("超时后 refresh: cached=%v calls=%d", fourth.Cached, calls)
	}

	// 另一个节点首次非刷新只拿占位;手动刷新才探。
	other, err := svc.Query(context.Background(), "n2", false)
	if err != nil || other.At != 0 || other.Streaming[0].Status != StatusUntested || calls != 2 {
		t.Fatalf("新节点占位: %+v calls=%d err=%v", other, calls, err)
	}
	if _, err := svc.Query(context.Background(), "n2", true); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("另一个节点刷新应重新探:calls=%d", calls)
	}
}

func TestQueryNoOutbound(t *testing.T) {
	svc := &Service{Probes: func(context.Context, string, []string) ([]probe.Result, error) {
		return nil, ErrNoOutbound
	}}
	if _, err := svc.Query(context.Background(), "n1", true); !errors.Is(err, ErrNoOutbound) {
		t.Fatalf("想要 ErrNoOutbound,got %v", err)
	}
	if _, err := svc.Query(context.Background(), "", false); !errors.Is(err, ErrNoOutbound) {
		t.Fatalf("空 tag 想要 ErrNoOutbound,got %v", err)
	}
}

func TestQueryShortResultsFillFailed(t *testing.T) {
	svc := &Service{Probes: fakeProbes(defaults()[:2], nil)}
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Streaming) != 6 || len(res.AI) != 6 {
		t.Fatalf("项数不对:%d / %d", len(res.Streaming), len(res.AI))
	}
	if res.Streaming[3].Status != StatusFailed || res.AI[5].Status != StatusFailed {
		t.Fatalf("没给到的项应为 failed:%+v %+v", res.Streaming[3], res.AI[5])
	}
}

func TestProbeTableMatchesUpstream(t *testing.T) {
	// 探测表按上游 v0.1.511 的 dist 逐字对齐,改这里要先对过上游。
	want := map[string]string{
		"tiktok":     "https://www.tiktok.com/explore",
		"primevideo": "https://www.primevideo.com",
		// 迪士尼的可用性只能问它自己的授权接口(首页在哪个地区都一样),这里是流程第一步
		"disneyplus": disneyDevicesURL,
		"netflix":    "https://www.netflix.com/title/81280792",
		// max.com 整站 301 到 hbomax.com,直接探后者才看得到地区差异
		"max":     "https://www.hbomax.com/",
		"4gtv":    "https://api2.4gtv.tv//Vod/GetVodUrl3",
		"chatgpt": "https://chatgpt.com/cdn-cgi/trace",
		"claude":  "https://claude.ai/cdn-cgi/trace",
		"gemini":  "https://gemini.google.com/?hl=en",
		"copilot": "https://copilot.microsoft.com/c/api/user?api-version=2",
		"grok":    "https://grok.com/cdn-cgi/trace",
		"dola":    "https://www.dola.com/chat/",
	}
	for _, p := range append(append([]provider{}, streamingProviders...), aiProviders...) {
		if w, ok := want[p.id]; !ok {
			t.Errorf("多出的服务 %s", p.id)
		} else if p.url != w {
			t.Errorf("%s 的地址是 %s,上游是 %s", p.id, p.url, w)
		}
	}
	if len(streamingProviders)+len(aiProviders) != len(want) {
		t.Errorf("服务数不对:%d", len(streamingProviders)+len(aiProviders))
	}
	// 4gtv 只认 POST;netflix 三个标题页
	for _, p := range streamingProviders {
		if p.id == "4gtv" && p.method != "POST" {
			t.Errorf("4gtv 应走 POST")
		}
		if p.id == "netflix" && len(p.extra) != 2 {
			t.Errorf("netflix 应有 2 个补充标题页")
		}
	}
}

func TestProbeJobsCarryMethodAndUA(t *testing.T) {
	var batch []probe.Job
	svc := &Service{ProbesJobs: func(_ context.Context, _ string, jobs []probe.Job) ([]probe.Result, error) {
		if len(jobs) == 1 { // 迪士尼的三步
			return []probe.Result{{}}, nil
		}
		batch = append([]probe.Job{}, jobs...)
		return defaults(), nil
	}}
	if _, err := svc.Query(context.Background(), "n1", true); err != nil {
		t.Fatal(err)
	}
	if len(batch) != totalResults {
		t.Fatalf("批里应有 %d 个任务,实际 %d", totalResults, len(batch))
	}
	if batch[at4GTV].Method != "POST" || batch[at4GTV].Body == "" {
		t.Errorf("4gtv 任务应带 POST 与正文:%+v", batch[at4GTV])
	}
	if batch[atNetflix].UA == "" || batch[atChatGPT].UA == "" {
		t.Errorf("任务应带浏览器 UA")
	}
	for _, j := range batch {
		if j.URL == disneyDevicesURL {
			t.Errorf("迪士尼不该进这一批(要三步串行)")
		}
	}
}

// 迪士尼的三步要带上 Authorization 与 Content-Type,否则 token 端点回 api-key.invalid。
func TestDisneyFlowCarriesHeaders(t *testing.T) {
	var steps []probe.Job
	svc := &Service{ProbesJobs: func(_ context.Context, _ string, jobs []probe.Job) ([]probe.Result, error) {
		if len(jobs) != 1 {
			out := make([]probe.Result, len(jobs))
			copy(out, defaults())
			return out, nil
		}
		steps = append(steps, jobs[0])
		switch jobs[0].URL {
		case disneyDevicesURL:
			return []probe.Result{withBody(201, disneyOKDev)}, nil
		case disneyTokenURL:
			return []probe.Result{withBody(200, disneyOKTok)}, nil
		}
		return []probe.Result{withBody(200, disneyOKGQ)}, nil
	}}
	if _, err := svc.Query(context.Background(), "n1", true); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 {
		t.Fatalf("迪士尼应跑 3 步,实际 %d", len(steps))
	}
	for _, j := range steps {
		if j.Headers["Authorization"] == "" || j.Headers["Content-Type"] == "" {
			t.Errorf("%s 缺请求头:%+v", j.URL, j.Headers)
		}
	}
	if steps[1].Method != "POST" || steps[1].Body == "" {
		t.Errorf("换令牌应带 POST 与表单正文:%+v", steps[1])
	}
	if steps[0].UA == "" {
		t.Errorf("流程里的请求也要带浏览器 UA")
	}
}

// 返回形状对齐上游 v0.1.511:每条都带 id / name / status / detail / region,
// detail 与 region 即使是空串也要出现(上游是空串,不是省略)。
func TestItemJSONShape(t *testing.T) {
	svc := &Service{Probes: fakeProbes(defaults(), nil)}
	res, err := svc.Query(context.Background(), "n1", true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(res.Streaming[3])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "name", "status", "detail", "region"} {
		if _, ok := m[k]; !ok {
			t.Errorf("缺字段 %q:%s", k, b)
		}
	}
	if m["name"] != "Netflix" {
		t.Errorf("name 应是固定的英文品牌名:%v", m["name"])
	}
}

func TestChatGPTRegionBlocked(t *testing.T) {
	// OpenAI 不向 HK 提供服务:511 在 HK 判 banned,trace 仍是 200,只能按 loc 判
	r := defaults()
	r[atChatGPT] = withBody(200, "fl=abc\nh=chatgpt.com\nloc=HK\n")
	if it := query(t, r)["chatgpt"]; it.Status != StatusNo || it.Region != "HK" {
		t.Fatalf("HK(无 VPN 文案的正常页)应判 no:%+v", it)
	}
	if it := query(t, defaults())["chatgpt"]; it.Status != StatusYes {
		t.Fatalf("TW 应判 yes:%+v", it)
	}
}
