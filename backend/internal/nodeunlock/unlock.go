// Package nodeunlock 实现 POST /api/openbox/node-info/{tag}/unlock:经一个节点查 6 个流媒体 + 6 个 AI 服务
// 能不能用(对齐上游 v0.1.511 的面板:节点标签浮层的「解锁」页签)。
//
// 探测表与判定口径都按 2026-12-10 真机对账的结果写(上游 v0.1.511 @192.168.2.5、main @192.168.2.6,
// 两台用同一个节点、出口 IP 相同):
//
//   - 上游探的不是各家首页,而是各家**能反映地区限制的端点**:Cloudflare 的 /cdn-cgi/trace、
//     copilot 的 /c/api/user、netflix 的三个固定标题页、disney 的 token、4gtv 的 Vod 接口。
//     只看首页状态码区分不出「全部剧集 / 仅自制剧」,也分不出同一线路下 tiktok 在 HK 判 no、在 TW 判 yes。
//   - region 来自服务自己报的地区:trace 的 loc=、copilot 的 regionCode、netflix 跳转里的 /tw-en/。
//     拿不到就留空(面板不显示)。
//   - 上游后端从 v0.1.463 起闭源,source 里写的 MediaUnlockTest 那个同名开源项目没有 LICENSE,
//     不能 import 也不能拷判定代码;这里的判定是照真机响应自己写的,不是那份代码。
//
// 判定(通用规则,个别站点特判见 judge):
//
//	没拿到响应(连接被 reset / 超时)  → failed(timeout 记 detail)
//	2xx                            → yes
//	301/302 到「同站带地区段」的路径    → yes(netflix 的 /tw-en/title/…)
//	301/302 到别的域名或验证页         → failed(gemini 的 google.com/sorry、max 的 hbomax.com)
//	401/403                        → banned(站点可达但按地区/VPN 拒了)
//	404/405/451                    → no
//	429                            → restricted(rate_limit)
//	5xx                            → failed
package nodeunlock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/egresscoord"
	"github.com/timeflysoon/Open-Box/backend/internal/probe"
)

const (
	cacheTTL   = 30 * time.Minute
	minRefresh = 15 * time.Second
	cacheMax   = 256
	runTimeout = 55 * time.Second // 与面板的 55 秒一致
	// 取回的正文字节数:trace 约 300 字节、copilot 的 JSON 约 500 字节,4KB 足够。
	captureBytes = 4096
	// ChatGPT 首页正文要完整读入(上游 524 最多读 0x80000 = 512KiB):VPN/不支持地区/挑战提示可能在 4KB 之后,
	// 截断会把 banned/vpn 误判成 no。trace 本身仍按 captureBytes 读。
	chatgptCapture = 512 << 10
	// 迪士尼三步的响应上游都按 1MiB 读;GraphQL 授权响应会超过旧注释估的 16KB。
	disneyCapture = 1 << 20
	// 4gtv 的接口响应上游按 1MiB 读;Gemini 首页上游按 2MiB 读(内嵌地区配置在后面)。
	gtv4Capture   = 1 << 20
	geminiCapture = 2 << 20
)

// Source 是返回里 source 字段的值(与上游字面量一致;不代表真的用了那个开源项目,见包注释)。
const Source = "MediaUnlockTest"

// 状态与 detail 的取值,与上游前端的映射逐字一致。
const (
	StatusYes        = "yes"
	StatusOriginals  = "originals"
	StatusRestricted = "restricted"
	StatusBanned     = "banned"
	StatusNo         = "no"
	StatusFailed     = "failed"
	// StatusUntested 是 526 的占位状态:还没有缓存结果时先回 12 个「未检测」,
	// 手动刷新(refresh:true)才真的经节点探测。
	StatusUntested = "untested"

	DetailFull      = "full"
	DetailRateLimit = "rate_limit"
	DetailVPN       = "vpn"
	DetailTimeout   = "timeout"
	// DetailChallenge 是 ChatGPT 的 Cloudflare 人机验证(failed/challenge),前端单独显示「需人机验证」。
	DetailChallenge = "challenge"
)

// 探测时用的浏览器 UA。primevideo / netflix 这类站点对非浏览器 UA 直接断连(实测 EOF)。
const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ErrNoOutbound:这个 tag 在当前配置里没有可探测的出站。
var ErrNoOutbound = errors.New("这个节点在当前配置里没有可用的出站(可能没启用,或是节点组)")

// 出口协调错误（对齐上游 v0.1.522 手动解锁的 409/408 语义）。
var (
	ErrEgressConflict  = errors.New("同一出口正在测速，请稍后重试")
	ErrEgressCanceled  = errors.New("请求已取消")
	ErrEgressBusy      = errors.New("解锁后台探测让路：出口正被其他任务占用")
	ErrEgressPreempted = errors.New("解锁后台探测被前台任务抢占")
)

// Item 是一个服务的检测结果;前端按 id 对上自己的名字表。
// name / region 与上游 v0.1.511 的返回同形:name 是固定的英文品牌名(不进语言包),
// region 是服务自己报的地区(拿不到就空串)。main 的面板不读这两个字段,留着是为了形状一致。
type Item struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Region string `json:"region"`
	// At 是这一项检测完成的时间(毫秒,与顶层一致);未检测的占位项没有。
	At int64 `json:"at,omitempty"`
}

// Result 对应前端 api/openbox.ts 的 OpenboxNodeUnlock。
type Result struct {
	OK        bool   `json:"ok"`
	At        int64  `json:"at"`
	Cached    bool   `json:"cached"`
	Source    string `json:"source"`
	Streaming []Item `json:"streaming"`
	AI        []Item `json:"ai"`
}

// untestedResult 是 526 在没有缓存、且不是手动刷新时的即时回包(不发任何探测)。
func untestedResult() *Result {
	r := &Result{OK: true, At: 0, Cached: true, Source: Source,
		Streaming: make([]Item, 0, len(streamingProviders)),
		AI:        make([]Item, 0, len(aiProviders)),
	}
	for _, p := range streamingProviders {
		r.Streaming = append(r.Streaming, Item{ID: p.id, Name: p.name, Status: StatusUntested})
	}
	for _, p := range aiProviders {
		r.AI = append(r.AI, Item{ID: p.id, Name: p.name, Status: StatusUntested})
	}
	return r
}

// netflix 的三个固定标题页(与上游 511 的探测表逐字一致):
// 81280792 / 70143836 是非原创(授权剧),80018499 是原创。三个都能打开 → 全部剧集;
// 只有原创能打开 → 仅自制剧。实测这三个 ID 在 TW 都返回 301 到 /tw-en/title/<id>。
const (
	netflixNonOriginalURL  = "https://www.netflix.com/title/81280792"
	netflixNonOriginalURL2 = "https://www.netflix.com/title/70143836"
	netflixOriginalURL     = "https://www.netflix.com/title/80018499"
)

// kind 决定怎么判一个服务的响应。
type kind string

const (
	kindStatus  kind = "status"  // 只看状态码(通用规则)
	kindChatGPT kind = "chatgpt" // ChatGPT:并行取 trace 地区 + 首页正文,按 524 的页面/挑战判定
	kindTrace   kind = "trace"   // Cloudflare /cdn-cgi/trace:读 loc= 当地区
	kindJSON    kind = "json"    // 读 JSON 里的 regionCode 当地区
	kindTikTok  kind = "tiktok"  // 302 到 /<地区>/about = 该地区不提供
	kindNetflix kind = "netflix"
	kindGemini  kind = "gemini"
	kindMax     kind = "max"
	kind4GTV    kind = "4gtv"
	kindDisney  kind = "disney" // 三步 OAuth 流程,见 Service.disney
)

// 迪士尼的可用性只能从它自己的授权接口问出来:首页在「不能用」的地区照样 200 且内容一致
// (实测 TW 与 JP 的 HTML 只差一个脚本 hash 的 124 字节),状态码分不出来。
// 流程是 设备注册 → 换令牌 → refreshToken 查询,三步串行:
//
//	devices  201 + assertion
//	token    200 + refresh_token;400 unauthorized_client/forbidden-location = 该地区不能用(判 no)
//	graphql  200,正文里有 inSupportedLocation / countryCode
//
// 客户端密钥是 disneyplus.com 页面里公开的那个(同一份 HTML 里就有 clientApiKey)。
const (
	disneyAPIKey     = "Bearer ZGlzbmV5JmJyb3dzZXImMS4wLjA.Cu56AgSfBTDag5NiRA81oLHkDZfu5L3CKadnefEAY84"
	disneyDevicesURL = "https://disney.api.edge.bamgrid.com/devices"
	disneyTokenURL   = "https://disney.api.edge.bamgrid.com/token"
	disneyGraphQLURL = "https://disney.api.edge.bamgrid.com/graph/v1/device/graphql"
	disneyDeviceBody = `{"deviceFamily":"browser","applicationRuntime":"chrome","deviceProfile":"windows","attributes":{}}`
	disneyTokenForm  = "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Atoken-exchange&latitude=0&longitude=0&platform=browser" +
		"&subject_token_type=urn%3Abamtech%3Aparams%3Aoauth%3Atoken-type%3Adevice&subject_token="
	disneyRefreshQuery = `{"query":"mutation refreshToken($input: RefreshTokenInput!) { refreshToken(refreshToken: $input) { activeSession { sessionId } } }","variables":{"input":{"refreshToken":"%s"}}}`
)

var (
	disneyAssertion = regexp.MustCompile(`"assertion"\s*:\s*"([^"]+)"`)
	disneyRefresh   = regexp.MustCompile(`"refresh_token"\s*:\s*"([^"]+)"`)
	disneyCountry   = regexp.MustCompile(`"countryCode"\s*:\s*"([A-Za-z]{2})"`)
	disneySupported = regexp.MustCompile(`"inSupportedLocation"\s*:\s*(true|false)`)
	// geminiInnerRegion 是上游 checkGemini 从 Gemini 首页 JSON 配置里抓 ISO3 地区的模式。
	geminiInnerRegion = regexp.MustCompile(`,2,1,200,"([A-Z]{3})"`)
)

// provider 是一个要探的服务:顺序与前端的两张表一致。
type provider struct {
	id      string
	name    string
	kind    kind
	method  string // 留空按 GET
	url     string
	body    string
	headers map[string]string
	capture int      // 0 用 captureBytes
	extra   []string // 补充探测(接在所有首页之后),目前只有 netflix 用
}

// streaming 与 ai 是两张表,前端按同样的顺序渲染(流媒体在前)。
var streamingProviders = []provider{
	// tiktok 在不提供的地区(HK)会把 /explore 302 到 /hk/about,只看状态码会当成「跳转=可用」。
	{id: "tiktok", name: "TikTok", kind: kindTikTok, url: "https://www.tiktok.com/explore"},
	{id: "primevideo", name: "Amazon Prime", kind: kindStatus, url: "https://www.primevideo.com"},
	{id: "disneyplus", name: "Disney+", kind: kindDisney, url: disneyDevicesURL},
	{
		id: "netflix", name: "Netflix", kind: kindNetflix, url: netflixNonOriginalURL,
		extra: []string{netflixNonOriginalURL2, netflixOriginalURL},
	},
	// max.com 现在整站 301 到 hbomax.com(品牌合并),两边的地区可用性一样;
	// 直接探 hbomax.com 才看得到 200 / 403,不会被那条固定跳转盖住。
	{id: "max", name: "HBO MAX", kind: kindMax, url: "https://www.hbomax.com/"},
	// 4gtv 的 Vod 接口只认 POST;GET 会 405。上游探的就是这个接口。
	{
		id: "4gtv", name: "4GTV", kind: kind4GTV, method: "POST",
		url:     "https://api2.4gtv.tv//Vod/GetVodUrl3",
		body:    "value=D33jXJ0JVFkBqV%2BZSi1mhPltbejAbPYbDnyI9hmfqjKaQwRQdj7ZKZRAdb16%2FRUrE8vGXLFfNKBLKJv%2BfDSiD%2BZJlUa5Msps2P4IWuTrUP1%2BCnS255YfRadf%2BKLUhIPj",
		headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		capture: gtv4Capture,
	},
}

var aiProviders = []provider{
	{id: "chatgpt", name: "ChatGPT", kind: kindChatGPT, url: "https://chatgpt.com/cdn-cgi/trace",
		extra: []string{"https://chatgpt.com/"}},
	{id: "claude", name: "Claude", kind: kindTrace, url: "https://claude.ai/cdn-cgi/trace"},
	{id: "gemini", name: "Gemini", kind: kindGemini, url: "https://gemini.google.com/?hl=en",
		headers: map[string]string{
			"Cookie": "SOCS=CAESHAgBEhJnd3NfMjAyNDA4MTEtMF9SQzIaAmVuIAEaBgiA5--1Bg",
			"Accept": "text/html",
		},
		capture: geminiCapture},
	{id: "copilot", name: "Copilot", kind: kindJSON, url: "https://copilot.microsoft.com/c/api/user?api-version=2"},
	{id: "grok", name: "Grok", kind: kindTrace, url: "https://grok.com/cdn-cgi/trace"},
	{id: "dola", name: "Dola", kind: kindStatus, url: "https://www.dola.com/chat/"},
}

// Probes 经 tag 这个出站依次探 urls(结果按传入顺序返回,没探到的项以零值占位)。
type Probes func(ctx context.Context, tag string, urls []string) ([]probe.Result, error)

// ProbesJobs 是带方法/UA 的版本;给不了就用 Probes(全部按 GET)。
type ProbesJobs func(ctx context.Context, tag string, jobs []probe.Job) ([]probe.Result, error)

// Service 查一个节点的解锁情况。零值不可用,至少要给 Probes 或 ProbesJobs。
type Service struct {
	Probes     Probes
	ProbesJobs ProbesJobs
	Now        func() time.Time // 只给测试替换
	// Ledger 非空时,完整 Query(节点信息手动解锁)的结果会写入持久化账本。
	Ledger *Ledger
	// Fingerprint 可选:给节点 tag 返回稳定指纹(用于改名/去重后继承 token)。
	Fingerprint func(tag string) string
	// OnRecorded 可选:手动解锁结果写入账本后回调(主程序用它触发解锁策略热应用)。
	OnRecorded func(tag string)
	// Tracker 可选:共享出口协调器；nil 时保持原行为不做协调。
	Tracker *egresscoord.Tracker
	// EgressWait 是手动解锁等待其他前台测速释放的最长时间；0 = 500ms，仅供测试调整。
	EgressWait time.Duration

	mu       sync.Mutex
	cache    map[string]entry
	inflight map[string]*queryCall
}

type queryCall struct {
	done chan struct{}
	res  *Result
	err  error
}

type entry struct {
	res Result
	at  time.Time
}

// traceLoc 从 /cdn-cgi/trace 的正文里取 loc=(两位国家码)。
var traceLoc = regexp.MustCompile(`(?m)^loc=([A-Za-z0-9]{2})\s*$`)

// jsonRegion 取 JSON 里的 "regionCode":"XX"。
var jsonRegion = regexp.MustCompile(`"regionCode"\s*:\s*"([A-Za-z]{2})"`)

// netflixRegion 从跳转地址里取地区段:/tw-en/title/… 或 /tw/title/…
var netflixRegion = regexp.MustCompile(`netflix\.com/([a-z]{2})(?:-[a-z]{2})?/title/`)

// claude / chatgpt / grok 的探测地址都是 /cdn-cgi/trace(与上游一致),它在任何出口都 200,
// 可用性只能靠服务自己的地区名单:
//
//	claude 在 HK 会把首页 302 到 claude.com/app-unavailable-in-region(判 no);
//	chatgpt 在 HK 判 banned(OpenAI 不提供服务);
//	grok 在 TW/HK/SG 首页回 403 + Cloudflare 挑战页(判 banned)。
var (
	claudeBlocked  = map[string]bool{"HK": true, "MO": true, "CN": true}
	chatgptBlocked = map[string]bool{"HK": true, "MO": true, "CN": true}
	grokBlocked    = map[string]bool{"TW": true, "HK": true, "MO": true, "CN": true, "SG": true}
)

// chatgptRegions 是上游 v0.1.524 内置的 ChatGPT 支持地区集合(从 524 二进制初始化表逐项读出,共 161 个)。
// 首页正常且出口地区在这个集合里才算可用;不支持的地区判 no(被墙页/403 也按此区分 no 与 failed)。
var chatgptRegions = map[string]bool{
	"AL": true, "DZ": true, "AD": true, "AO": true, "AG": true, "AR": true, "AM": true, "AU": true,
	"AT": true, "AZ": true, "BS": true, "BD": true, "BB": true, "BE": true, "BZ": true, "BJ": true,
	"BT": true, "BA": true, "BW": true, "BR": true, "BG": true, "BF": true, "CV": true, "CA": true,
	"CL": true, "CO": true, "KM": true, "CR": true, "HR": true, "CY": true, "DK": true, "DJ": true,
	"DM": true, "DO": true, "EC": true, "SV": true, "EE": true, "FJ": true, "FI": true, "FR": true,
	"GA": true, "GM": true, "GE": true, "DE": true, "GH": true, "GR": true, "GD": true, "GT": true,
	"GN": true, "GW": true, "GY": true, "HT": true, "HN": true, "HU": true, "IS": true, "IN": true,
	"ID": true, "IQ": true, "IE": true, "IL": true, "IT": true, "JM": true, "JP": true, "JO": true,
	"KZ": true, "KE": true, "KI": true, "KW": true, "KG": true, "LV": true, "LB": true, "LS": true,
	"LR": true, "LI": true, "LT": true, "LU": true, "MG": true, "MW": true, "MY": true, "MV": true,
	"ML": true, "MT": true, "MH": true, "MR": true, "MU": true, "MX": true, "MC": true, "MN": true,
	"ME": true, "MA": true, "MZ": true, "MM": true, "NA": true, "NR": true, "NP": true, "NL": true,
	"NZ": true, "NI": true, "NE": true, "NG": true, "MK": true, "NO": true, "OM": true, "PK": true,
	"PW": true, "PA": true, "PG": true, "PE": true, "PH": true, "PL": true, "PT": true, "QA": true,
	"RO": true, "RW": true, "KN": true, "LC": true, "VC": true, "WS": true, "SM": true, "ST": true,
	"SN": true, "RS": true, "SC": true, "SL": true, "SG": true, "SK": true, "SI": true, "SB": true,
	"ZA": true, "ES": true, "LK": true, "SR": true, "SE": true, "CH": true, "TH": true, "TG": true,
	"TO": true, "TT": true, "TN": true, "TR": true, "TV": true, "UG": true, "AE": true, "US": true,
	"UY": true, "VU": true, "ZM": true, "BO": true, "BN": true, "CG": true, "CZ": true, "VA": true,
	"FM": true, "MD": true, "PS": true, "KR": true, "TW": true, "TZ": true, "TL": true, "GB": true,
	"AQ": true,
}

// normalizeChatGPTRegion 统一地区码(去空白、转大写);trace 对 Tor 出口报 T1,页面显示按上游用 TOR。
func normalizeChatGPTRegion(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "T1" {
		return "TOR"
	}
	return s
}

// isCloudflareChallengeResponse 与上游同名函数同口径:cf-mitigated: challenge 或正文里的挑战页特征。
// body 需为小写。函数从 523 起就存在,524 的 checkChatGPT 仍沿用。
func isCloudflareChallengeResponse(cfMitigated bool, lowerBody string) bool {
	if cfMitigated {
		return true
	}
	for _, marker := range []string{
		"just a moment", "cf-challenge", "challenge-platform",
		"attention required! | cloudflare", "__cf_chl_",
	} {
		if strings.Contains(lowerBody, marker) {
			return true
		}
	}
	return false
}

// isHealthyChatGPTWebResponse 对齐上游同名函数的返回:(是否健康, 不健康原因)。
// 200:正文长度不在 1..4095 时直接视为健康(抓取上限内看不到坏页特征就不误杀);
// 否则出现 500/502/503/504 的错误页标题或正文时判 bad_response。
// 3xx:仅允许 https/无协议 且主机为 chatgpt.com / *.chatgpt.com / auth.openai.com / auth0.openai.com,
// 带 userinfo/反斜杠/其它主机分别判 invalid_redirect / unexpected_redirect;落到 /error、/blocked、
// /forbidden、/unavailable、cf-challenge 路径时按 http_<status> 失败。其它状态按 http_<status> 失败。
func isHealthyChatGPTWebResponse(status int, location, lowerBody string) (bool, string) {
	if status == 200 {
		if len(lowerBody) < 1 || len(lowerBody) > 4095 {
			return true, ""
		}
		for _, marker := range []string{
			"<title>500", "<title>502", "<title>503", "<title>504",
			"500 internal server error", "502 bad gateway", "503 service unavailable",
		} {
			if strings.Contains(lowerBody, marker) {
				return false, "bad_response"
			}
		}
		return true, ""
	}
	if status >= 300 && status <= 399 {
		if location == "" {
			return false, "invalid_redirect"
		}
		u, err := url.Parse(location)
		if err != nil || u.User != nil || strings.Contains(location, "\\") {
			return false, "invalid_redirect"
		}
		host := strings.ToLower(u.Hostname())
		hostOK := host == "chatgpt.com" || strings.HasSuffix(host, ".chatgpt.com") ||
			host == "auth.openai.com" || host == "auth0.openai.com"
		if u.Scheme != "" && u.Scheme != "https" {
			return false, "invalid_redirect"
		}
		if !hostOK {
			return false, "unexpected_redirect"
		}
		if u.Path != "" && !strings.HasPrefix(u.Path, "/") {
			return false, "invalid_redirect"
		}
		target := strings.ToLower(u.Path)
		if u.RawQuery != "" {
			target += "?" + strings.ToLower(u.RawQuery)
		}
		for _, marker := range []string{"/error", "/blocked", "/forbidden", "/unavailable", "cf-challenge"} {
			if strings.Contains(target, marker) {
				return false, fmt.Sprintf("http_%d", status)
			}
		}
		return true, ""
	}
	return false, fmt.Sprintf("http_%d", status)
}

// judgeChatGPT 是 524 的 ChatGPT 判定:同时看 trace(地区)与首页正文。
//   - 挑战:failed/challenge(前端显示「需人机验证」),并保留同地区近期通过节点的资格;
//   - VPN/代理出口页:banned/vpn;地区不支持:no;429:failed/rate_limit;
//   - 正常首页再按支持地区表判 yes/no,坏页/异常跳转按 failed/<reason>。
func judgeChatGPT(p provider, trace, web probe.Result) Item {
	it := Item{ID: p.id, Name: p.name, Status: StatusFailed}
	if trace.Status == 0 || web.Status == 0 {
		if trace.Status == 0 {
			it.Status, it.Detail = failedOf(trace)
		} else {
			it.Status, it.Detail = failedOf(web)
		}
		return it
	}
	loc := strings.ToUpper(strings.TrimSpace(locOf(trace.Body)))
	if loc == "" {
		return it
	}
	region := normalizeChatGPTRegion(loc)
	it.Region = region
	if web.Status == 429 {
		it.Status, it.Detail = StatusFailed, DetailRateLimit
		return it
	}
	raw := web.Body
	lower := strings.ToLower(raw)
	location := strings.ToLower(strings.TrimSpace(web.Location))
	titleChatGPT := web.Status == 200 &&
		(strings.Contains(lower, "<title>chatgpt</title>") || strings.Contains(lower, "<title>chatgpt - "))
	challenge := web.CfMitigated ||
		strings.Contains(lower, "window._cf_chl_opt") ||
		strings.Contains(lower, "<title>just a moment") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		isCloudflareChallengeResponse(false, lower)
	if challenge {
		it.Status, it.Detail = StatusFailed, DetailChallenge
		return it
	}
	vpn := false
	if !titleChatGPT && strings.Contains(raw, "VPN") {
		vpn = true
	}
	for _, marker := range []string{
		"disallowed isp", "anonymous proxy", "disable your vpn", "using a vpn", "using vpn",
	} {
		if strings.Contains(lower, marker) {
			vpn = true
		}
	}
	if web.Status >= 400 && strings.Contains(lower, "vpn") {
		vpn = true
	}
	if vpn {
		it.Status, it.Detail = StatusBanned, DetailVPN
		return it
	}
	for _, marker := range []string{
		"unavailable in your country", "not available in your country",
		"unsupported_country", "unsupported country", "unsupported-country",
	} {
		if strings.Contains(lower, marker) {
			it.Status = StatusNo
			return it
		}
	}
	if web.Status == 403 && loc != "T1" && !chatgptRegions[loc] {
		it.Status = StatusNo
		return it
	}
	if ok, reason := isHealthyChatGPTWebResponse(web.Status, location, lower); !ok {
		it.Status, it.Detail = StatusFailed, reason
		return it
	}
	if loc == "T1" {
		it.Status, it.Region = StatusYes, "TOR"
		return it
	}
	if chatgptRegions[loc] {
		it.Status = StatusYes
		return it
	}
	it.Status = StatusNo
	return it
}

func locOf(body string) string {
	if m := traceLoc.FindStringSubmatch(body); len(m) == 2 {
		return strings.ToUpper(m[1])
	}
	return ""
}

// followGeminiRedirects 按上游 checkGemini 跟随最多 2 跳允许的 Gemini 重定向。
func (s *Service) followGeminiRedirects(ctx context.Context, tag string, home probe.Result) probe.Result {
	for hop := 0; hop < 2; hop++ {
		if home.Status < 300 || home.Status > 399 {
			break
		}
		loc := strings.TrimSpace(home.Location)
		if loc == "" || isGeminiLoginRedirect(loc) {
			break
		}
		u, err := url.Parse(loc)
		if err != nil || u == nil || !isGeminiAllowedRedirectHost(u.Hostname(), "gemini.google.com") {
			break
		}
		if s.ProbesJobs == nil {
			if s.Probes == nil {
				break
			}
			got, err := s.Probes(ctx, tag, []string{u.String()})
			if err != nil || len(got) == 0 {
				return probe.Result{}
			}
			home = got[0]
			continue
		}
		got, err := s.ProbesJobs(ctx, tag, []probe.Job{{
			Tag: tag, URL: u.String(), Capture: geminiCapture, UA: browserUA, Headers: aiProviders[2].headers,
		}})
		if err != nil || len(got) == 0 {
			return probe.Result{}
		}
		home = got[0]
	}
	return home
}

// judge 把一次探测(首页 + 补充)折成一项。exitRegion 是同一次检测里 trace 报的出口地区,
// 只有 4gtv 用得上(见 kind4GTV 分支)。
func judge(p provider, home probe.Result, extra []probe.Result, exitRegion string) Item {
	it := Item{ID: p.id, Name: p.name, Status: StatusFailed}
	switch p.kind {
	case kindChatGPT:
		var web probe.Result
		if len(extra) > 0 {
			web = extra[0]
		}
		return judgeChatGPT(p, home, web)

	case kindTrace:
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		if home.Status < 200 || home.Status > 299 {
			it.Status, it.Detail = classifyStatus(home.Status)
			return it
		}
		loc := locOf(home.Body)
		it.Region = loc
		if loc == "" {
			// trace 读不到 loc:站点答话了但内容不对,按失败算(上游有 PROVIDER_RESPONSE_NOT_JSON 一类)
			it.Status = StatusFailed
			return it
		}
		switch p.id {
		case "claude":
			if claudeBlocked[loc] {
				it.Status = StatusNo
				return it
			}
		case "chatgpt":
			if chatgptBlocked[loc] {
				it.Status = StatusBanned
				return it
			}
		case "grok":
			if grokBlocked[loc] {
				it.Status = StatusBanned
				return it
			}
		}
		it.Status = StatusYes
		return it

	case kindTikTok:
		// 不提供的地区会把 /explore 302 到 /<地区>/about(实测 HK → /hk/about),
		// 只看「3xx 即通」会把这种情况当成可用。
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		if home.Status >= 300 && home.Status <= 399 {
			if strings.Contains(home.Location, "/about") {
				it.Status = StatusNo
				return it
			}
			it.Status = StatusYes
			return it
		}
		it.Status, it.Detail = classifyStatus(home.Status)
		return it

	case kindJSON:
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		if home.Status < 200 || home.Status > 299 {
			it.Status, it.Detail = classifyStatus(home.Status)
			return it
		}
		if m := jsonRegion.FindStringSubmatch(home.Body); len(m) == 2 {
			it.Region = strings.ToUpper(m[1])
			it.Status = StatusYes
			return it
		}
		// 200 但没有 regionCode:不是预期的 JSON(可能是登录页/挑战页)
		it.Status = StatusFailed
		return it

	case kindNetflix:
		// 三个标题页:任一 301/302 到 /<地区>-xx/title/ 就说明这个标题在该地区可用。
		all := append([]probe.Result{home}, extra...)
		usable := 0
		for _, r := range all {
			if r.Status >= 300 && r.Status <= 399 {
				if m := netflixRegion.FindStringSubmatch(r.Location); len(m) == 2 {
					if it.Region == "" {
						it.Region = strings.ToUpper(m[1])
					}
					usable++
				}
			} else if r.Status >= 200 && r.Status <= 299 {
				usable++
			}
		}
		switch {
		case usable == 0:
			// 三个都不通:看首个响应是什么(403 → banned,连不上 → failed)
			it.Status, it.Detail = classifyStatus(home.Status)
			if home.Status == 0 {
				it.Status, it.Detail = failedOf(home)
			}
		case usable == len(all):
			it.Status, it.Detail = StatusYes, DetailFull
		default:
			// 只有原创能打开 → 仅自制剧;非原创能打开 → 全部剧集
			if isOpen(home) || (len(extra) > 0 && isOpen(extra[0])) {
				it.Status, it.Detail = StatusYes, DetailFull
			} else {
				it.Status = StatusOriginals
			}
		}
		return it

	case kindGemini:
		// 526 上游 checkGemini 的完整判定:
		//   429 → failed/rate_limit;403 → banned;
		//   301/302/303/307/308 跟随 gemini/google 同意页重定向(最多 2 跳),跳 accounts.google.com → failed/login_redirect;
		//   正文里 `,2,1,200,"XXX"` 的 ISO3 映射成 ISO2,再按 Gemini 可用地区表判 yes/no(地区显示 ISO2);
		//   没有地区字段但出现 unsupported 文案 → no;其余 → failed。
		if home.Status == 429 {
			it.Status, it.Detail = StatusFailed, DetailRateLimit
			return it
		}
		if home.Status == 403 {
			it.Status = StatusBanned
			return it
		}
		if home.Status >= 300 && home.Status <= 399 {
			loc := strings.TrimSpace(home.Location)
			if loc == "" {
				return it
			}
			if isGeminiLoginRedirect(loc) {
				it.Status, it.Detail = StatusFailed, "login_redirect"
				return it
			}
			if _, err := url.Parse(loc); err != nil {
				it.Detail = "invalid_redirect"
				return it
			}
			return it
		}
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		body := home.Body
		lower := strings.ToLower(body)
		if m := geminiInnerRegion.FindStringSubmatch(body); len(m) == 2 {
			iso3 := strings.ToUpper(m[1])
			iso2 := geminiISO3ToISO2[iso3]
			if iso2 == "" {
				it.Status = StatusFailed
				return it
			}
			it.Region = iso2
			if geminiSupportedRegions[iso2] {
				it.Status = StatusYes
			} else {
				it.Status = StatusNo
			}
			return it
		}
		if isGeminiUnsupportedText(lower) {
			it.Status = StatusNo
			return it
		}
		it.Status = StatusFailed
		return it

	case kindMax:
		// 探的是 hbomax.com 本身:2xx 就是能用,401/403 是「这个地区不提供」,其余按状态码。
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		it.Status, it.Detail = classifyStatus(home.Status)
		return it

	case kind4GTV:
		// 526 上游 check4GTV:POST 固定表单体,解析响应 JSON 的首字段 success(bool):
		// true → yes,false → no,连不上/解析失败 → failed。不再按出口地区猜。
		if home.Status == 0 {
			it.Status, it.Detail = failedOf(home)
			return it
		}
		var payload struct {
			Success bool `json:"success"`
		}
		if err := json.Unmarshal([]byte(home.Body), &payload); err != nil {
			it.Status = StatusFailed
			return it
		}
		if payload.Success {
			it.Status = StatusYes
		} else {
			it.Status = StatusNo
		}
		return it

	case kindDisney:
		// 走 Service.disney 单独跑,这里只是兜底(Probes 里没有 ProbesJobs 时)。
		it.Status = StatusFailed
		return it
	}

	// 通用:只看状态码
	if home.Status == 0 {
		it.Status, it.Detail = failedOf(home)
		return it
	}
	it.Status, it.Detail = classifyStatus(home.Status)
	return it
}

// isGeminiLoginRedirect 报告重定向是否落到 Google 登录页(Gemini 的登录重定向按上游算 failed/login_redirect)。
func isGeminiLoginRedirect(loc string) bool {
	u, err := url.Parse(strings.TrimSpace(loc))
	if err != nil || u == nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "accounts.google.com")
}

// isGeminiAllowedRedirectHost 是上游 isAllowedGeminiRedirectHost:允许 gemini.google.com、
// consent.google.com 与原主机;accounts.google.com 由调用方单独判成 login_redirect。
func isGeminiAllowedRedirectHost(host, origHost string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "gemini.google.com", "consent.google.com":
		return true
	}
	return h != "" && h == strings.ToLower(strings.TrimSpace(origHost))
}

// isGeminiUnsupportedText 是上游 isGeminiRegionUnsupportedText 的 7 条地区不支持提示。
func isGeminiUnsupportedText(lower string) bool {
	for _, marker := range []string{
		"gemini isn't currently supported in your country",
		"gemini is not currently supported in your country",
		"isn't currently supported in your country",
		"not currently supported in your country",
		"gemini is not available in your country",
		"not available in your country",
		"not currently supported in your country",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// isOpen:这个标题页是不是「能打开」(2xx,或 3xx 且跳转里带地区段)。
func isOpen(r probe.Result) bool {
	if r.Status >= 200 && r.Status <= 299 {
		return true
	}
	return r.Status >= 300 && r.Status <= 399 && netflixRegion.MatchString(r.Location)
}

// failedOf:没拿到响应时的状态与 detail。
func failedOf(r probe.Result) (string, string) {
	if r.Reason == "timeout" {
		return StatusFailed, DetailTimeout
	}
	return StatusFailed, ""
}

// classifyStatus 把 HTTP 状态码折成 (status, detail)。
func classifyStatus(code int) (string, string) {
	switch {
	case code == 0:
		return StatusFailed, ""
	case code >= 200 && code <= 299:
		return StatusYes, ""
	case code == 429:
		return StatusRestricted, DetailRateLimit
	case code == 401 || code == 403:
		return StatusBanned, ""
	case code == 451:
		return StatusBanned, DetailVPN
	case code >= 300 && code <= 399:
		// 3xx 没被具体站点接住:站点答话了,算可访问
		return StatusYes, ""
	case code >= 500:
		return StatusFailed, ""
	default:
		return StatusNo, ""
	}
}

// hasRegion:这个结论要不要带地区(上游只在「服务答话了」的项上显示地区,failed 的不带)。
func hasRegion(status string) bool {
	switch status {
	case StatusYes, StatusOriginals, StatusRestricted, StatusBanned:
		return true
	}
	return false
}

// decisive:至少有一个服务给出了结论(不是 failed)。全部 failed 时面板保留上一次结果。
func decisive(items []Item) bool {
	for _, it := range items {
		// 526:untested 占位不是结论(与前端 ki 同口径);空状态同样不算。
		if it.Status != "" && it.Status != StatusFailed && it.Status != StatusUntested {
			return true
		}
	}
	return false
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) egressForegroundWait() time.Duration {
	if s.EgressWait > 0 {
		return s.EgressWait
	}
	return 500 * time.Millisecond
}

func (s *Service) egressResources(tag string) egresscoord.ResourceSet {
	var fps []string
	if s.Fingerprint != nil && strings.TrimSpace(tag) != "" {
		if fp := strings.TrimSpace(s.Fingerprint(tag)); fp != "" {
			fps = append(fps, fp)
		}
	}
	return egresscoord.NormalizeResources(egresscoord.ResourceSet{NodeFingerprints: fps})
}

// disney 跑迪士尼的三步 OAuth 流程(见 kindDisney 的注释),把结果折成一项。
// 每一步都是一次独立的探测(各自经这个节点出去);任何一步没拿到预期响应就按失败算。
func (s *Service) disney(ctx context.Context, tag string) Item {
	it := Item{ID: "disneyplus", Name: "Disney+"}
	if s.ProbesJobs == nil {
		it.Status = StatusFailed
		return it
	}
	call := func(method, target, body string, headers map[string]string) probe.Result {
		// 这三步的正文比别家大得多:换令牌的响应约 5KB(refresh_token 在后半段)、
		// GraphQL 约 13KB(countryCode 也在后半段),按 4KB 截会取不到字段。
		j := probe.Job{Tag: tag, URL: target, Method: method, Body: body, Headers: headers,
			Capture: disneyCapture, UA: browserUA}
		got, err := s.ProbesJobs(ctx, tag, []probe.Job{j})
		if err != nil || len(got) == 0 {
			return probe.Result{}
		}
		return got[0]
	}
	jsonHdr := map[string]string{"Content-Type": "application/json; charset=UTF-8", "Authorization": disneyAPIKey}
	formHdr := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Authorization": disneyAPIKey}

	dev := call("POST", disneyDevicesURL, disneyDeviceBody, jsonHdr)
	m := disneyAssertion.FindStringSubmatch(dev.Body)
	if len(m) != 2 {
		it.Status = StatusFailed
		return it
	}
	if strings.Contains(dev.Body, "403 ERROR") {
		it.Status = StatusNo
		return it
	}

	// 上游对 assertion 做 QueryEscape(含 '='/'+' 等字符,不转义会让换令牌端点回 400)。
	tok := call("POST", disneyTokenURL, disneyTokenForm+url.QueryEscape(m[1]), formHdr)
	if tok.Status == 403 || strings.Contains(tok.Body, "forbidden-location") {
		// 该地区不在迪士尼的授权范围里:站点可达,但用不了。
		it.Status = StatusNo
		return it
	}
	rt := disneyRefresh.FindStringSubmatch(tok.Body)
	if tok.Status < 200 || tok.Status > 299 || len(rt) != 2 {
		it.Status = StatusFailed
		return it
	}
	gqlBody, _ := json.Marshal(map[string]any{
		"query": `mutation refreshToken($input: RefreshTokenInput!) {
            refreshToken(refreshToken: $input) {
                activeSession {
                    sessionId
                }
            }
        }`,
		"variables": map[string]any{"input": map[string]any{"refreshToken": rt[1]}},
	})
	gq := call("POST", disneyGraphQLURL, string(gqlBody), jsonHdr)
	if gq.Status < 200 || gq.Status > 299 {
		it.Status = StatusFailed
		return it
	}
	if c := disneyCountry.FindStringSubmatch(gq.Body); len(c) == 2 {
		it.Region = strings.ToUpper(c[1])
	}
	sup := disneySupported.FindStringSubmatch(gq.Body)
	switch {
	case len(sup) == 2 && sup[1] == "true":
		it.Status = StatusYes
	case len(sup) == 2:
		// 有明确结论但这一地区还没上线(上游把它算作不可用)
		it.Status = StatusNo
	default:
		it.Status = StatusFailed
	}
	return it
}

// Query 查一个节点。refresh 为真时跳过缓存(15 秒内刚查过的仍按缓存答,与出口查询同一口径)。
func (s *Service) Query(ctx context.Context, tag string, refresh bool) (*Result, error) {
	if tag == "" {
		return nil, ErrNoOutbound
	}
	// 526:打开面板的「读」不占用出口协调:有缓存给缓存,没有就立即回未检测占位;
	// 只有手动刷新(refresh:true)才申请出口、起内核探测。
	if !refresh {
		s.mu.Lock()
		if e, ok := s.cache[tag]; ok && !e.res.Empty() {
			out := e.res
			out.Cached = true
			s.mu.Unlock()
			return &out, nil
		}
		s.mu.Unlock()
		return untestedResult(), nil
	}
	var claim *egresscoord.Claim
	if s.Tracker != nil {
		h, err := s.Tracker.AcquireForeground(ctx, egresscoord.KindUnlockManual, s.egressForegroundWait(), s.egressResources(tag))
		if err != nil {
			switch {
			case errors.Is(err, egresscoord.ErrManualConflict):
				return nil, ErrEgressConflict
			case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
				return nil, ErrEgressCanceled
			default:
				return nil, err
			}
		}
		claim = h
		defer claim.Release()
	}
	// 并发刷新去重:同一 tag 已有一轮在跑时等它的结果,不重复起临时内核;等待方 ctx 取消可立即返回。
	s.mu.Lock()
	if s.inflight == nil {
		s.inflight = map[string]*queryCall{}
	}
	if call, ok := s.inflight[tag]; ok {
		s.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			out := *call.res
			out.Cached = true
			return &out, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &queryCall{done: make(chan struct{})}
	s.inflight[tag] = call
	s.mu.Unlock()

	res, err := s.query(ctx, tag, nil, true, refresh)
	// 526:untested 占位(At=0)不落缓存、不记账,等手动刷新真的探测后才保存。
	if err == nil && res != nil && res.At > 0 {
		s.mu.Lock()
		if s.cache == nil {
			s.cache = map[string]entry{}
		}
		// 重新写回缓存:并发期间别的 tag 的清空缓存不应丢掉本轮结果。
		if len(s.cache) < cacheMax {
			s.cache[tag] = entry{res: *res, at: s.now()}
		}
		s.mu.Unlock()
		if s.Ledger != nil {
			fp := ""
			if s.Fingerprint != nil {
				fp = s.Fingerprint(tag)
			}
			s.Ledger.RecordNodeItems(tag, fp, res.AllItems(), "", "node-info", s.now())
			_ = s.Ledger.Save()
			if s.OnRecorded != nil {
				s.OnRecorded(tag)
			}
		}
	}
	s.mu.Lock()
	call.res, call.err = res, err
	delete(s.inflight, tag)
	close(call.done)
	s.mu.Unlock()
	return res, err
}

// ExportCache 返回当前内存缓存快照(启动迁移用)。
func (s *Service) ExportCache() map[string]*Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]*Result, len(s.cache))
	for tag, e := range s.cache {
		if e.res.Empty() {
			continue
		}
		cp := e.res
		out[tag] = &cp
	}
	return out
}

// QueryPlatforms 只探测 platforms 指定的平台,并且始终绕过缓存(调度器/账本重测用)。
// 返回的 Result 只包含被请求的平台。空列表按全部平台处理。
func (s *Service) QueryPlatforms(ctx context.Context, tag string, platforms []string) (*Result, error) {
	var allow map[string]bool
	if len(platforms) > 0 {
		allow = make(map[string]bool, len(platforms))
		for _, id := range platforms {
			if IsPlatform(id) {
				allow[id] = true
			}
		}
		if len(allow) == 0 {
			return &Result{OK: true, At: s.now().UnixMilli(), Source: Source}, nil
		}
	}
	runCtx := ctx
	var claim *egresscoord.Claim
	if s.Tracker != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cctx, cancel := context.WithCancel(ctx)
		h, ok := s.Tracker.TryAcquire(egresscoord.KindUnlockBg, s.egressResources(tag), cancel)
		if !ok {
			cancel()
			return nil, ErrEgressBusy
		}
		claim = h
		runCtx = cctx
		defer func() {
			claim.Release()
			cancel()
		}()
	}
	res, err := s.query(runCtx, tag, allow, false, true)
	if claim != nil && claim.HadInterference() {
		return nil, ErrEgressPreempted
	}
	return res, err
}

func (s *Service) query(ctx context.Context, tag string, allow map[string]bool, useCache, refresh bool) (*Result, error) {
	if tag == "" {
		return nil, ErrNoOutbound
	}
	now := s.now()

	if useCache {
		s.mu.Lock()
		if s.cache == nil {
			s.cache = map[string]entry{}
		}
		if e, ok := s.cache[tag]; ok && !e.res.Empty() {
			if !refresh || now.Sub(e.at) < minRefresh {
				out := e.res
				out.Cached = true
				s.mu.Unlock()
				return &out, nil
			}
		}
		s.mu.Unlock()
		// 526:没有缓存且不是手动刷新 → 直接回「未检测」占位,不起内核、不探测。
		if !refresh {
			return untestedResult(), nil
		}
	}
	if s.Probes == nil && s.ProbesJobs == nil {
		return nil, errors.New("解锁检测没有配置探测来源")
	}

	all := make([]provider, 0, len(streamingProviders)+len(aiProviders))
	streamCount := 0
	for _, p := range streamingProviders {
		if allow != nil && !allow[p.id] {
			continue
		}
		all = append(all, p)
		streamCount++
	}
	for _, p := range aiProviders {
		if allow != nil && !allow[p.id] {
			continue
		}
		all = append(all, p)
	}

	// 每个服务一个主地址,补充探测(迪士尼的三步、netflix 的两个标题页)接在后面。
	// 迪士尼不能并进这一批(要按上一步的结果串起来),它的主地址位置留空,结果单独跑。
	jobAt := make([]int, len(all))
	jobs := make([]probe.Job, 0, len(all)+4)
	for i, p := range all {
		if p.kind == kindDisney {
			jobAt[i] = -1
			continue
		}
		jobAt[i] = len(jobs)
		jobCap := captureBytes
		if p.capture > 0 {
			jobCap = p.capture
		}
		jobs = append(jobs, probe.Job{Tag: tag, URL: p.url, Capture: jobCap, UA: browserUA,
			Method: p.method, Body: p.body, Headers: p.headers})
	}
	extraAt := make(map[int]int, 1)
	// traceAt 记下所有 trace 任务的结果位置,出口地区就从这些里取第一个成功的。
	var traceAt []int
	for i, p := range all {
		if p.kind == kindTrace && jobAt[i] >= 0 {
			traceAt = append(traceAt, jobAt[i])
		}
		if len(p.extra) > 0 {
			extraAt[i] = len(jobs)
			extraCap := captureBytes
			if p.kind == kindChatGPT {
				extraCap = chatgptCapture
			}
			for _, u := range p.extra {
				jobs = append(jobs, probe.Job{Tag: tag, URL: u, Capture: extraCap, UA: browserUA})
			}
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	var got []probe.Result
	var err error
	if len(jobs) > 0 {
		if s.ProbesJobs != nil {
			got, err = s.ProbesJobs(runCtx, tag, jobs)
		} else {
			urls := make([]string, len(jobs))
			for i, j := range jobs {
				urls[i] = j.URL
			}
			got, err = s.Probes(runCtx, tag, urls)
		}
		if err != nil {
			return nil, err
		}
	}

	// 出口地区:同一次检测里 trace 报的 loc=。4gtv 只能靠它分地区(见 kind4GTV)。
	exitRegion := ""
	for _, at := range traceAt {
		if r := resultAt(got, at); r.Status >= 200 && r.Status <= 299 {
			if loc := locOf(r.Body); loc != "" {
				exitRegion = loc
				break
			}
		}
	}

	res := Result{OK: true, At: now.UnixMilli(), Source: Source}
	for i, p := range all {
		var it Item
		if p.kind == kindDisney {
			it = s.disney(runCtx, tag)
		} else {
			home := resultAt(got, jobAt[i])
			if p.kind == kindGemini {
				home = s.followGeminiRedirects(runCtx, tag, home)
			}
			var extra []probe.Result
			if at, ok := extraAt[i]; ok {
				extra = resultsBetween(got, at, len(p.extra))
			}
			it = judge(p, home, extra, exitRegion)
		}
		it.At = res.At // 526 每项带同一个检测时间
		if i < streamCount {
			res.Streaming = append(res.Streaming, it)
		} else {
			res.AI = append(res.AI, it)
		}
	}

	// 服务自己没报地区的,用本次的出口地区补上(上游在 7 个地区都是这么显示的:
	// 有结论的项都带地区,唯独 4gtv 不带;failed 的项也不带)。
	for _, list := range [][]Item{res.Streaming, res.AI} {
		for i := range list {
			if list[i].Region == "" && exitRegion != "" && list[i].ID != "4gtv" && hasRegion(list[i].Status) {
				list[i].Region = exitRegion
			}
		}
	}

	if useCache {
		s.mu.Lock()
		if len(s.cache) >= cacheMax {
			s.cache = map[string]entry{}
		}
		s.cache[tag] = entry{res: res, at: now}
		s.mu.Unlock()
	}

	out := res
	return &out, nil
}

// resultAt 取第 i 个探测结果;没给到(长度不够)按「没响应」算。
func resultAt(got []probe.Result, i int) probe.Result {
	if i >= len(got) {
		return probe.Result{}
	}
	return got[i]
}

// resultsBetween 取从 at 开始的 n 个结果;缺的按「没响应」补齐,长度总是 n。
func resultsBetween(got []probe.Result, at, n int) []probe.Result {
	out := make([]probe.Result, n)
	for i := 0; i < n; i++ {
		out[i] = resultAt(got, at+i)
	}
	return out
}

// AllFailed:一份结果的 12 项全是 failed(面板据此提示「全部失败或超时」)。
func (r *Result) AllFailed() bool {
	if r == nil {
		return true
	}
	return !decisive(append(append([]Item{}, r.Streaming...), r.AI...))
}

// Empty:还没有任何结果(零值)。
func (r *Result) Empty() bool {
	return r == nil || (!r.OK && len(r.Streaming) == 0 && len(r.AI) == 0)
}
