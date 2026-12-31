package subs

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 登录来源:用机场账号(Xboard / V2Board)登录,服务端记下凭据,之后预览 / 保存 / 定期更新
// 只带 loginId,不再传密码。
//
// 行为对齐上游 v0.1.462 的 Node 明文实现(panel/server/index.mjs):
//
//	CS 登录   POST <站点>/api/v1/passport/auth/login,表单 email / password,取 data.auth_data 当凭据
//	IS 取会话 内存里没过期的那份,否则读持久化;凭据不在了按「登录已失效」处理
//	MS 取账号 GET user/getSubscribe + user/server/fetch,拿订阅地址(subscribe_url,没有就用 token
//	         拼 api/v1/client/subscribe,一律加 flag=meta)、套餐名、流量、重置日
//	iu 请求   20 秒超时、响应体上限 1 MiB、重定向不跟随(manual)
//
// 上游 v0.1.462 不保存密码(会话 30 分钟过期后要手动重新登录)。v0.1.500 起多了
// hasSavedPassword 字段,定期更新要能自动登录(面板文案 subscriptionLoginAutoUpdateNeedPassword:
// 「以便本地加密保存用于自动登录刷新订阅链接」);526 只在保存订阅且开启定期更新时把
// pending 的内存密码用 AES-256-GCM 封存进会话,列表接口按当前会话现算 hasSavedPassword。

const (
	loginKeyPrefix = "openbox/subscription-login/"
	loginSecretKey = "openbox/login-secret"

	loginTTL        = 30 * time.Minute // 上游 lI = 1800 * 1000
	accountCacheTTL = 30 * time.Second // 上游 3e4
	maxSessions     = 32               // 上游 Nr.size >= 32
	maxAccountCache = 64               // 上游 Go.size > 64

	providerTimeout = 20 * time.Second // 上游 AbortSignal.timeout(2e4)
	providerMaxBody = 1 << 20          // 上游 1024 * 1024

	maxUsernameLen = 320
	maxPasswordLen = 4096
	maxUALen       = 512
	maxAuthLen     = 16384
	maxPlanNameLen = 200
	maxPlanRateLen = 200
)

// DefaultLoginUA 是登录请求的默认 User-Agent(上游 Ap[0])。
const DefaultLoginUA = "clash.meta/1.19.20"

// LoginUAs 是登录表单里 UA 的候选(上游 Ap),面板的占位符按这个来。
var LoginUAs = []string{
	"clash.meta/1.19.20",
	"clash-verge/v2.4.5",
	"ClashMetaForAndroid/2.11.14",
	"mihomo/1.19.20",
	"sing-box/1.14.4",
	"Open-Box/1.0",
}

// Account 是登录来源的账号信息(上游 MS 里的 c)。密码不回传。
type Account struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	UserAgent string `json:"userAgent"`
	Username  string `json:"username"`
	// APIOrigin 是自动识别出来的 API 地址的源(上游 apiOrigin);没识别出来就没有这个字段。
	APIOrigin   string `json:"apiOrigin,omitempty"`
	PlanName    string `json:"planName"`
	ResetAt     *int64 `json:"resetAt"`
	ResetDays   *int64 `json:"resetDays"`
	ResetKnown  bool   `json:"resetKnown"`
	ExpiryKnown bool   `json:"expiryKnown"`
	At          int64  `json:"at,omitempty"`
	// HasSavedPassword 只在订阅列表响应里按当前会话是否存有密码密文现算;
	// 登录/预览响应与存储的记录里不带这个字段。
	HasSavedPassword bool `json:"hasSavedPassword,omitempty"`
	// SavedPasswordLength 是 530 列表响应的已保存密码真实位数(按字符数),只在有密文时出现。
	SavedPasswordLength int `json:"savedPasswordLength,omitempty"`
}

// LoginInput 是登录表单(上游 CS 的 t)。
type LoginInput struct {
	URL       string
	UserAgent string
	Username  string
	Password  string
	// DirectWebsite / DirectSubscription / ProxyOutbound 是登录时随表单带的直连与代理出口设置。
	DirectWebsite      *bool
	DirectSubscription *bool
	ProxyOutbound      string
}

// LoginResult 是登录成功的结果:预览本身 + loginId + 账号(上游 a.post("/login") 的响应)。
type LoginResult struct {
	*Preview
	LoginID string   `json:"loginId"`
	Account *Account `json:"account"`
}

// providerError 是登录站点那边的错误。Code 对齐上游 iu 抛出的 code,登录流程据此决定
// 要不要再试一次「自动识别 API 地址」(上游 CS 的 catch 分支)。
type providerError struct {
	Code string
	Msg  string
}

func (e *providerError) Error() string { return e.Msg }

const (
	codeUnreachable = "PROVIDER_UNREACHABLE"
	codeNotJSON     = "PROVIDER_RESPONSE_NOT_JSON"
	codeAPINotFound = "PROVIDER_API_NOT_FOUND"
)

// ErrLoginExpired 是登录凭据不在了(会话过期、没随备份迁移、登录来源被删)。
var ErrLoginExpired = errors.New("登录凭据已失效或未随备份迁移,请重新登录")

// ErrNoLoginSession 是 loginId 不合法(不是 UUID 形态)。
var ErrNoLoginSession = errors.New("请先登录并获取订阅信息")

// ErrSiteAuthExpired 是站点说凭据失效了(上游 iu 的 401 / 403)。
var ErrSiteAuthExpired = errors.New("站点登录已失效,请在登录页重新登录")

// autoLoginError 标记「自动重新登录」这一步失败(区别于会话不存在/站点接口本身报错),
// 刷新降级时据此选 526 的「自动登录失败」/「站点登录刷新失败」文案。
type autoLoginError struct{ err error }

func (e *autoLoginError) Error() string { return e.err.Error() }
func (e *autoLoginError) Unwrap() error { return e.err }

// IsLoginError 判断是不是登录来源的错误:站点那边的报错、凭据失效、loginId 不认。
// 上游对这类错误一律回 400(panel/server/index.mjs 里 /login、/preview 的 catch 都是
// p.status(400)),所以调用方按 400 映射,不按「拉取失败」回 502。
func IsLoginError(err error) bool {
	if err == nil {
		return false
	}
	var pe *providerError
	return errors.As(err, &pe) ||
		errors.Is(err, ErrLoginExpired) ||
		errors.Is(err, ErrNoLoginSession) ||
		errors.Is(err, ErrSiteAuthExpired)
}

// loginSession 是一次登录的凭据(上游 CS 里的 n)。
type loginSession struct {
	ID            string `json:"id"`
	URL           string `json:"url"`
	APIURL        string `json:"apiUrl,omitempty"`
	UserAgent     string `json:"userAgent"`
	Username      string `json:"username"`
	Authorization string `json:"authorization"`
	// Password 只在内存 pending 会话里保留明文,等保存订阅且开启定期更新时才加密落盘;
	// 绝不写入 SQLite 或响应。
	Password string `json:"-"`
	// SealedPassword 是加密后的登录密码;定期更新用它自动重新登录。
	SealedPassword string `json:"sealedPassword,omitempty"`
	// PasswordLength 是封存时密码的字符数,530 用来显示真实位数的密文占位。
	PasswordLength int `json:"passwordLength,omitempty"`
	// ProxyOutbound 是保存订阅时写入的代理出口,账号元数据缓存指纹与刷新路径按它区分。
	ProxyOutbound string `json:"proxyOutbound,omitempty"`
}

// accountData 是上游 MS 的返回:账号信息、用量、订阅地址。
type accountData struct {
	Account *Account
	Usage   *sub.Usage
	URL     string
	// Rates 是 user/server/fetch 给的节点倍率表(name → 倍率),上游 MS 拿它显示「2×」。
	// 同一个名字出现多次时置空(上游 d.has(p.name) ? d.set(p.name,null) : ...):分不清哪个
	// 节点的倍率,宁可不显示,也不能张冠李戴。
	Rates map[string]*int64
}

type sessionEntry struct {
	sess    *loginSession
	expires time.Time
	pending bool // 登录成功但还没随订阅写入落盘(只在内存里)
}

type accountEntry struct {
	data *accountData
	at   time.Time
	sig  string
	rev  uint64
}

type accountInflight struct {
	done chan struct{}
	data *accountData
	err  error
}

// loginState 是登录来源的进程内状态(上游的 Nr / Go 两张表)。持久化在 store 里,
// 这两张表只是省掉每次都读盘 / 请求站点。
type loginState struct {
	mu       sync.Mutex
	sessions map[string]*sessionEntry
	accounts map[string]*accountEntry
	revs     map[string]uint64
	inflight map[string]*accountInflight
	client   *http.Client
}

func newLoginState() *loginState {
	return &loginState{
		sessions: map[string]*sessionEntry{},
		accounts: map[string]*accountEntry{},
		revs:     map[string]uint64{},
		inflight: map[string]*accountInflight{},
		client:   &http.Client{Timeout: providerTimeout},
	}
}

var (
	loginIDRe    = regexp.MustCompile(`^[0-9a-f-]{36}$`) // 上游 PS
	apiV1TailRe  = regexp.MustCompile(`/api/v1(?:/.*)?$`)
	nonASCIIUARe = regexp.MustCompile(`[^\x20-\x7e]`)
	// 站点首页里 API 地址的写法(上游 sI):staticBaseUrl / apiBaseUrl / api_base_url / apiBase /
	// baseURL,以及 window.settings.host。
	apiBaseRe = regexp.MustCompile(`["']?(?:staticBaseUrl|apiBaseUrl|api_base_url|apiBase|baseURL)["']?\s*:\s*\[?\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')`)
	// Go 的 regexp 重复次数上限是 1000,上游的 {0,8192} 在这里按 1000 封顶(window.settings 那一段够用)。
	settingsRe = regexp.MustCompile(`window\.settings\s*=\s*\{[^}]{0,1000}\}`)
	hostRe     = regexp.MustCompile(`["']?host["']?\s*:\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')`)
	// 站点把登录接口挡在浏览器安全验证后面时,响应体里会出现这些字样(上游 iu 的 catch 分支)。
	challengeRe = regexp.MustCompile(`(?i)UAM_CHECKING|SECURITY_VERIFICATION|Checking your Browser|challenge-platform|cf-chl-`)
	// 错误信息里别带站点地址、密码、凭据(上游 fI)。
	anyURLRe = regexp.MustCompile(`https?://\S+`)
)

func validLoginID(id string) bool { return loginIDRe.MatchString(id) }

// newLoginID 生成登录会话 id。上游用 randomUUID(),前端按 UUID 认(loginId 会被写进
// account.id,面板拿它判断「还是不是上一次登录的那份」),所以不能用订阅 id 的 16 位十六进制。
func newLoginID() string { return newUUID() }

// normalizeLoginURL 对齐上游 dI:没写协议补 https;只收 http / https,不带账号密码;
// 清掉 query 和 hash;路径去掉结尾的 /api/v1... 再补一个斜杠。
func normalizeLoginURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("请填写登录站点 URL")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", errors.New("登录站点 URL 无效")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", errors.New("登录站点只支持 HTTP / HTTPS 地址")
	}
	u.RawQuery = ""
	u.Fragment = ""
	p := apiV1TailRe.ReplaceAllString(u.Path, "")
	u.Path = strings.TrimRight(p, "/") + "/"
	return u.String(), nil
}

// normalizeLoginUA 对齐上游 uI:只能是不超过 512 个字符的可见 ASCII;留空用默认 UA。
func normalizeLoginUA(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if len(t) > maxUALen || nonASCIIUARe.MatchString(t) {
		return "", errors.New("UA 只能填写不超过 512 个字符的英文请求标识")
	}
	if t == "" {
		return DefaultLoginUA, nil
	}
	return t, nil
}

// numOrNil 对齐上游 Ys:null / 空串 / 负数 / 非数字都当没有。
func numOrNil(v any) *int64 {
	var f float64
	switch t := v.(type) {
	case nil:
		return nil
	case float64:
		f = t
	case json.Number:
		parsed, err := t.Float64()
		if err != nil {
			return nil
		}
		f = parsed
	case string:
		if t == "" {
			return nil
		}
		parsed, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return nil
		}
		f = parsed
	case bool:
		return nil
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	n := int64(f)
	return &n
}

// tsOrNil 对齐上游 OS:0 也当没有(时间戳 0 没有意义)。
func tsOrNil(v any) *int64 {
	n := numOrNil(v)
	if n == nil || *n == 0 {
		return nil
	}
	return n
}

// redactProviderMessage 对齐上游 fI:把密码 / 凭据 / 用户名换成 [已隐藏],站点地址换成 [站点地址],
// 并且截到 300 个字符以内。
func redactProviderMessage(msg string, secrets ...string) string {
	r := msg
	for _, s := range secrets {
		if s != "" {
			r = strings.ReplaceAll(r, s, "[已隐藏]")
		}
	}
	r = anyURLRe.ReplaceAllString(r, "[站点地址]")
	if len(r) > 300 {
		r = r[:300]
	}
	return r
}

// apiURL 把站点地址和 API 路径拼起来(上游 new URL(`api/v1/${t}`, su(e)) 的语义:
// 基准地址不以斜杠结尾时,最后一段会被替换掉)。
func apiURL(base, path string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	ref, err := url.Parse("api/v1/" + path)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(ref).String(), nil
}

// Login 登录站点并取回订阅地址与账号信息(上游 CS + MS),顺带按登录后的来源做一次预览。
func (s *Service) Login(ctx context.Context, in LoginInput, name string, rename map[string]any) (*LoginResult, error) {
	username := strings.TrimSpace(in.Username)
	if username == "" || len(in.Username) > maxUsernameLen {
		return nil, bad("请填写用户名")
	}
	if in.Password == "" || len(in.Password) > maxPasswordLen {
		return nil, bad("请填写密码")
	}
	site, err := normalizeLoginURL(in.URL)
	if err != nil {
		return nil, bad("%s", err.Error())
	}
	ua, err := normalizeLoginUA(in.UserAgent)
	if err != nil {
		return nil, bad("%s", err.Error())
	}
	st := proxySettings{directWebsite: boolOn(in.DirectWebsite), directSubscription: boolOn(in.DirectSubscription), directNodes: true, proxyOutbound: strings.TrimSpace(in.ProxyOutbound)}
	if _, verr := s.validateProxyConfig(ctx, st, true, true); verr != nil {
		return nil, verr
	}
	pctx, cleanup, perr := s.openProxy(ctx, st, true, true, "")
	if perr != nil {
		return nil, perr
	}
	defer cleanup()
	ctx = pctx
	sess := &loginSession{ID: newLoginID(), URL: site, UserAgent: ua, Username: username, Password: in.Password, ProxyOutbound: st.proxyOutbound}
	report(ctx, Progress{Stage: "login", Host: hostOf(site)})
	data, err := s.loginAndFetch(ctx, sess, in.Password)
	if err != nil {
		return nil, err
	}
	// 526:登录成功先只留在内存 pending 会话里,等创建/更新订阅时再在同一个
	// SQLite 事务里落盘;没保存订阅就取消或进程重启不会留孤儿凭据。
	s.rememberSessionWithState(sess, true)
	s.rememberAccount(sess.ID, sessionSignature(sess), s.sessionRev(sess.ID), data)

	// 直接拿刚解析好的来源做预览(上游 CS 里预览走的是同一份 MS 结果),倍率表随来源一起带上。
	pvResolved := &resolved{
		urls:         []string{data.URL},
		entries:      []URLEntry{{URL: data.URL, Enabled: true}},
		ua:           ua,
		account:      data.Account,
		loginID:      sess.ID,
		rates:        data.Rates,
		usage:        cloneUsage(data.Usage),
		loginSess:    sess,
		loginPending: true,
	}
	pvResolved.setSettings(st)
	pv, res, usage, err := s.previewResolved(ctx, pvResolved, name, rename)
	if err != nil {
		// 登录成了但订阅拉不下来:这份 pending 凭据没人用,清掉内存态。
		s.forgetSession(sess.ID)
		return nil, err
	}
	if pv.Warning == "" && pvResolved.warning == "" {
		fp := s.previewFingerprintForLogin(ctx, sess.ID, st)
		pv.PreviewToken = s.cachePreviewSnapshot(fp, pvResolved, res, usage)
	}
	pv.Account = data.Account
	return &LoginResult{Preview: pv, LoginID: sess.ID, Account: data.Account}, nil
}

// loginAndFetch 登录并取账号信息;站点地址直接当 API 地址失败时,再试一次自动识别(上游 CS 的 catch)。
func (s *Service) loginAndFetch(ctx context.Context, sess *loginSession, password string) (*accountData, error) {
	auth, err := s.providerLogin(ctx, sess, password)
	if err == nil {
		sess.Authorization = auth
		return s.accountInfo(ctx, sess, true)
	}
	var pe *providerError
	if !errors.As(err, &pe) {
		return nil, err
	}
	switch pe.Code {
	case codeNotJSON, codeAPINotFound, codeUnreachable:
	default:
		return nil, err
	}
	// 用户填的可能是站点首页,API 在别处:从首页里找一次 API 地址再试(上游 pm 的 sI 部分)。
	if guessed := s.guessAPIURL(ctx, sess.URL); guessed != "" && guessed != sess.URL {
		sess.APIURL = guessed
		auth, err = s.providerLogin(ctx, sess, password)
		if err != nil {
			return nil, err
		}
		sess.Authorization = auth
		return s.accountInfo(ctx, sess, true)
	}
	return nil, err
}

// providerLogin 走站点登录接口拿凭据(上游 iu(..., "passport/auth/login", {password}))。
func (s *Service) providerLogin(ctx context.Context, sess *loginSession, password string) (string, error) {
	raw, err := s.providerAPI(ctx, sess, "passport/auth/login", &password)
	if err != nil {
		return "", err
	}
	var body struct {
		AuthData string `json:"auth_data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", &providerError{Code: codeNotJSON, Msg: "站点未返回登录凭据,请检查账号或验证码要求"}
	}
	auth := body.AuthData
	if auth == "" || len(auth) > maxAuthLen || strings.ContainsAny(auth, "\r\n") {
		return "", errors.New("站点未返回登录凭据,请检查账号或验证码要求")
	}
	return auth, nil
}

// providerAPI 请求站点的 API(上游 iu)。password 非空时是登录请求(POST 表单),否则带上凭据 GET。
func (s *Service) providerAPI(ctx context.Context, sess *loginSession, path string, password *string) (json.RawMessage, error) {
	endpoint, err := apiURL(sess.apiBase(), path)
	if err != nil {
		return nil, &providerError{Code: codeUnreachable, Msg: "登录站点 URL 无效"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &providerError{Code: codeUnreachable, Msg: "无法连接登录站点,请检查 URL、网络和 HTTPS 证书"}
	}
	req.Header.Set("User-Agent", sess.UserAgent)
	req.Header.Set("Accept", "application/json")
	if password != nil {
		form := url.Values{}
		form.Set("email", sess.Username)
		form.Set("password", *password)
		req.Method = http.MethodPost
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Body = io.NopCloser(strings.NewReader(form.Encode()))
		req.ContentLength = int64(len(form.Encode()))
	} else {
		req.Header.Set("Authorization", sess.Authorization)
	}
	// 上游 redirect: "manual" —— 重定向一律不当成功,让用户填最终地址。
	proxyURL := ProxyURLFromContext(ctx)
	if proxyURL != nil && isLoopbackHost(endpoint) {
		proxyURL = nil
	}
	base := clientWithProxy(s.login.client, proxyURL)
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, &providerError{Code: codeUnreachable, Msg: "无法连接登录站点,请检查 URL、网络和 HTTPS 证书"}
	}
	defer res.Body.Close()
	if (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) && password == nil {
		return nil, ErrSiteAuthExpired
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, errors.New("登录接口发生重定向,请填写站点最终 URL")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, providerMaxBody+1))
	if err != nil {
		return nil, &providerError{Code: codeUnreachable, Msg: "无法连接登录站点,请检查 URL、网络和 HTTPS 证书"}
	}
	if len(body) > providerMaxBody {
		return nil, errors.New("站点账号响应过大")
	}
	var doc struct {
		Data    json.RawMessage `json:"data"`
		Message string          `json:"message"`
		Status  any             `json:"status"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		if challengeRe.Match(body) {
			return nil, &providerError{Code: codeNotJSON, Msg: "登录接口被站点浏览器安全验证拦截，请使用机场提供的 API 地址，或联系机场允许第三方客户端访问登录接口"}
		}
		return nil, &providerError{Code: codeNotJSON, Msg: "该站点未返回账号接口数据,目前支持 Xboard / V2Board 登录"}
	}
	// 上游:!ok || data 为空 / false || status 是 "fail" / false 都算失败。
	failed := res.StatusCode < 200 || res.StatusCode >= 300 ||
		len(doc.Data) == 0 || string(doc.Data) == "null" || string(doc.Data) == "false"
	if st, ok := doc.Status.(string); ok && st == "fail" {
		failed = true
	}
	if st, ok := doc.Status.(bool); ok && !st {
		failed = true
	}
	if failed {
		secret := sess.Authorization
		if password != nil {
			secret = *password
		}
		msg := redactProviderMessage(doc.Message, secret, sess.Username)
		if msg == "" {
			msg = fmt.Sprintf("站点账号请求失败（HTTP %d）", res.StatusCode)
		}
		pe := &providerError{Msg: msg}
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
			pe.Code = codeAPINotFound
		}
		return nil, pe
	}
	return doc.Data, nil
}

func (sess *loginSession) apiBase() string {
	if sess.APIURL != "" {
		return sess.APIURL
	}
	return sess.URL
}

// accountInfo 取账号信息与订阅地址(上游 MS)。30 秒内同一个会话只取一次,除非 force。
// 缓存按会话内容指纹 + 修订号绑定:同一 loginID 重登/换凭据后不能命中旧缓存,
// 并发旧请求晚到的结果也不能覆盖新会话的缓存。
func (s *Service) accountInfo(ctx context.Context, sess *loginSession, force bool) (*accountData, error) {
	sig := sessionSignature(sess)
	rev := s.sessionRev(sess.ID)
	if !force {
		if d := s.cachedAccount(sess.ID, sig, rev); d != nil {
			return d, nil
		}
		key := sess.ID + "|" + sig + "|" + strconv.FormatUint(rev, 10)
		s.login.mu.Lock()
		if s.login.inflight == nil {
			s.login.inflight = map[string]*accountInflight{}
		}
		if call, ok := s.login.inflight[key]; ok {
			s.login.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil {
					return nil, call.err
				}
				return call.data, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		call := &accountInflight{done: make(chan struct{})}
		s.login.inflight[key] = call
		s.login.mu.Unlock()
		data, err := s.fetchAccount(ctx, sess)
		s.login.mu.Lock()
		delete(s.login.inflight, key)
		call.data, call.err = data, err
		close(call.done)
		s.login.mu.Unlock()
		if err == nil {
			s.rememberAccount(sess.ID, sig, rev, data)
		}
		return data, err
	}
	data, err := s.fetchAccount(ctx, sess)
	if err == nil {
		s.rememberAccount(sess.ID, sig, rev, data)
	}
	return data, err
}

func (s *Service) fetchAccount(ctx context.Context, sess *loginSession) (*accountData, error) {
	// 上游是 Promise.all:两个请求总是同时发出,即使 getSubscribe 失败也会请求
	// user/server/fetch(降级/失效检查时同样如此)。
	type rateResult struct {
		raw json.RawMessage
		err error
	}
	rateCh := make(chan rateResult, 1)
	go func() {
		raw, err := s.providerAPI(ctx, sess, "user/server/fetch", nil)
		rateCh <- rateResult{raw: raw, err: err}
	}()
	subRaw, err := s.providerAPI(ctx, sess, "user/getSubscribe", nil)
	rr := <-rateCh
	if err != nil {
		return nil, err
	}
	var info map[string]any
	if err := json.Unmarshal(subRaw, &info); err != nil {
		return nil, errors.New("站点没有返回有效的订阅地址")
	}
	// user/server/fetch 只用来算套餐倍率,拿不到不影响订阅;上游是 Promise.all,这里不因它失败。
	rateRaw, rerr := rr.raw, rr.err
	rates := map[string]*int64{}
	if rerr != nil {
		if s.log != nil {
			s.log.Debug("站点套餐倍率没取到", "error", rerr)
		}
	} else {
		rates = parseRates(rateRaw)
	}

	subURL, err := subscribeURL(info, sess.apiBase())
	if err != nil {
		return nil, err
	}
	acc := &Account{
		ID:          sess.ID,
		URL:         sess.URL,
		UserAgent:   sess.UserAgent,
		Username:    sess.Username,
		PlanName:    planName(info),
		ResetAt:     tsOrNil(info["next_reset_at"]),
		ResetDays:   numOrNil(info["reset_day"]),
		ExpiryKnown: hasKey(info, "expired_at"),
		At:          s.now().UnixMilli(),
	}
	acc.ResetKnown = hasKey(info, "next_reset_at") || hasKey(info, "reset_day")
	if sess.APIURL != "" {
		if u, perr := url.Parse(sess.APIURL); perr == nil {
			acc.APIOrigin = u.Scheme + "://" + u.Host
		}
	}
	return &accountData{
		Account: acc,
		Usage: &sub.Usage{
			Upload:   numOrNil(info["u"]),
			Download: numOrNil(info["d"]),
			Total:    numOrNil(info["transfer_enable"]),
			Expire:   tsOrNil(info["expired_at"]),
		},
		URL:   subURL,
		Rates: rates,
	}, nil
}

// parseRates 解析 user/server/fetch 的 data(上游 MS 里 `for (const p of a)`):数组里每项是
// {name, rate},name 不是字符串就跳过,rate 走 numOrNil(空串 / 负数 / 非数字都算没有)。
// 同一个 name 出现两次就把这一项的倍率置空——上游同样这么做,分不清就不显示。
func parseRates(raw json.RawMessage) map[string]*int64 {
	rates := map[string]*int64{}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return rates
	}
	for _, item := range list {
		name, ok := item["name"].(string)
		if !ok || name == "" {
			continue
		}
		if _, seen := rates[name]; seen {
			rates[name] = nil
			continue
		}
		rates[name] = numOrNil(item["rate"])
	}
	return rates
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func planName(info map[string]any) string {
	plan, ok := info["plan"].(map[string]any)
	if !ok {
		return ""
	}
	name, ok := plan["name"].(string)
	if !ok {
		return ""
	}
	if len(name) > maxPlanNameLen {
		name = name[:maxPlanNameLen]
	}
	return name
}

// subscribeURL 从 user/getSubscribe 的返回里取订阅地址(上游 MS):
// 有 subscribe_url 用它,否则用 token 拼 api/v1/client/subscribe;一律加 flag=meta。
func subscribeURL(info map[string]any, base string) (string, error) {
	var u *url.URL
	if raw, ok := info["subscribe_url"].(string); ok && raw != "" {
		b, err := url.Parse(base)
		if err != nil {
			return "", errors.New("站点没有返回有效的订阅地址")
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return "", errors.New("站点没有返回有效的订阅地址")
		}
		u = b.ResolveReference(ref)
	} else if token, ok := info["token"].(string); ok && token != "" {
		built, err := apiURL(base, "client/subscribe")
		if err != nil {
			return "", errors.New("站点没有返回有效的订阅地址")
		}
		parsed, err := url.Parse(built)
		if err != nil {
			return "", errors.New("站点没有返回有效的订阅地址")
		}
		q := parsed.Query()
		q.Set("token", token)
		parsed.RawQuery = q.Encode()
		u = parsed
	} else {
		return "", errors.New("站点没有返回有效的订阅地址")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", errors.New("站点没有返回有效的订阅地址")
	}
	q := u.Query()
	q.Set("flag", "meta")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// guessAPIURL 从站点首页里找 API 地址(上游 pm 里 sI 的部分):
// staticBaseUrl / apiBaseUrl / api_base_url / apiBase / baseURL,或 window.settings.host。
// 上游还会处理浏览器安全验证和跨页爬取,这里只做首页这一次。
func (s *Service) guessAPIURL(ctx context.Context, site string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", DefaultLoginUA)
	req.Header.Set("Accept", "text/html,application/javascript,application/json")
	proxyURL := ProxyURLFromContext(ctx)
	if proxyURL != nil && isLoopbackHost(site) {
		proxyURL = nil
	}
	base := clientWithProxy(s.login.client, proxyURL)
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, providerMaxBody))
	if err != nil {
		return ""
	}
	text := string(body)
	raw := ""
	if m := apiBaseRe.FindStringSubmatch(text); len(m) == 2 {
		raw = unquote(m[1])
	} else if block := settingsRe.FindString(text); block != "" {
		if m := hostRe.FindStringSubmatch(block); len(m) == 2 {
			raw = unquote(m[1])
		}
	}
	if raw == "" {
		return ""
	}
	normalized, err := normalizeLoginURL(raw)
	if err != nil {
		return ""
	}
	return normalized
}

// unquote 去掉 JS 字符串字面量的引号和转义(上游 oI)。
func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		inner := s[1 : len(s)-1]
		var out strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					out.WriteByte('\n')
				case 't':
					out.WriteByte('\t')
				default:
					out.WriteByte(inner[i])
				}
				continue
			}
			out.WriteByte(inner[i])
		}
		return out.String()
	}
	return s
}

// session 取登录会话(上游 IS):先看内存里没过期的那份,否则读持久化。
func (s *Service) session(loginID string) (*loginSession, error) {
	sess, _, err := s.sessionEntry(loginID)
	return sess, err
}

func (s *Service) sessionEntry(loginID string) (*loginSession, bool, error) {
	if !validLoginID(loginID) {
		return nil, false, ErrNoLoginSession
	}
	s.ensureLoginState()
	s.login.mu.Lock()
	if e, ok := s.login.sessions[loginID]; ok {
		if e.expires.After(s.now()) {
			sess, pending := e.sess, e.pending
			s.login.mu.Unlock()
			return sess, pending, nil
		}
		delete(s.login.sessions, loginID)
	}
	s.login.mu.Unlock()
	raw, ok, err := s.st.SettingRaw(loginKeyPrefix + loginID)
	if err != nil || !ok || raw == "" {
		return nil, false, ErrLoginExpired
	}
	var sess loginSession
	if err := json.Unmarshal([]byte(raw), &sess); err != nil || sess.Authorization == "" || sess.ID != loginID {
		return nil, false, ErrLoginExpired
	}
	s.rememberSessionWithState(&sess, false)
	return &sess, false, nil
}

// loginResolved 把 loginId 换成「订阅地址 + 账号信息」,给预览 / 保存 / 更新用。
// 普通路径只使用现有会话和 30 秒元数据缓存:站点凭据失效时直接把原错误交回调用方,
// 不在预览/保存里偷偷重新登录;定期刷新(loginResolvedRefresh)才有自动重登与降级。
func (s *Service) loginResolved(ctx context.Context, loginID string, st proxySettings) (*resolved, error) {
	sess, pending, err := s.sessionEntry(loginID)
	if err != nil {
		return nil, err
	}
	cp := *sess
	cp.ProxyOutbound = strings.TrimSpace(st.proxyOutbound)
	data, err := s.accountInfo(ctx, &cp, false)
	if err != nil {
		return nil, err
	}
	r := resolvedFromLogin(&cp, data, st)
	r.loginSess = &cp
	r.loginPending = pending
	return r, nil
}

// loginResolvedRefresh 是定期更新/刷新路径的登录解析:
//   - 30 秒缓存命中时直接复用;
//   - 缓存过期且本地有加密保存的密码时,先尝试自动重新登录并强制拉一份新账号元数据;
//   - 自动登录失败则退回现有登录状态重新拉元数据,成功时给出「已降级使用已有登录状态刷新」告警;
//   - 现有登录状态也失效时把自动登录错误交给上层,由上层降级用上次订阅链接。
func (s *Service) loginResolvedRefresh(ctx context.Context, loginID string, st proxySettings) (*resolved, error) {
	sess, pending, err := s.sessionEntry(loginID)
	if err != nil {
		return nil, err
	}
	cp := *sess
	cp.ProxyOutbound = strings.TrimSpace(st.proxyOutbound)
	if data := s.cachedAccount(cp.ID, sessionSignature(&cp), s.sessionRev(cp.ID)); data != nil {
		r := resolvedFromLogin(&cp, data, st)
		r.loginSess, r.loginPending = &cp, pending
		return r, nil
	}
	var autoErr error
	if cp.SealedPassword != "" {
		fresh, rerr := s.relogin(ctx, &cp)
		if rerr == nil {
			fresh.ProxyOutbound = strings.TrimSpace(st.proxyOutbound)
			data, derr := s.accountInfo(ctx, fresh, true)
			if derr != nil {
				return nil, derr
			}
			r := resolvedFromLogin(fresh, data, st)
			r.loginSess = fresh
			r.loginChanged = true
			r.loginPending = pending
			return r, nil
		}
		autoErr = rerr
	}
	data, derr := s.accountInfo(ctx, &cp, true)
	if derr == nil {
		r := resolvedFromLogin(&cp, data, st)
		if autoErr != nil {
			r.warning = fmt.Sprintf("自动登录失败（%s），已降级使用已有登录状态刷新", autoErr.Error())
		}
		r.loginSess = &cp
		r.loginPending = pending
		return r, nil
	}
	if autoErr != nil {
		return nil, &autoLoginError{err: autoErr}
	}
	return nil, derr
}

func resolvedFromLogin(sess *loginSession, data *accountData, st proxySettings) *resolved {
	ua := sess.UserAgent
	if ua == "" {
		ua = DefaultLoginUA
	}
	r := &resolved{
		urls:    []string{data.URL},
		entries: []URLEntry{{URL: data.URL, Enabled: true}},
		ua:      ua,
		account: data.Account,
		loginID: sess.ID,
		rates:   data.Rates,
		usage:   cloneUsage(data.Usage),
	}
	r.setSettings(st)
	return r
}

func cloneUsage(u *sub.Usage) *sub.Usage {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

// hasSavedLoginPassword 给订阅列表的 account.hasSavedPassword 用:只有会话里已经有
// 加密保存的密码时为 true;pending 明文密码不算(尚未随保存事务封存)。
func (s *Service) savedLoginPasswordInfo(loginID string) (bool, int) {
	if !validLoginID(loginID) {
		return false, 0
	}
	var sess *loginSession
	s.ensureLoginState()
	s.login.mu.Lock()
	if e, ok := s.login.sessions[loginID]; ok && e != nil && e.sess != nil {
		cp := *e.sess
		sess = &cp
	}
	s.login.mu.Unlock()
	if sess == nil {
		raw, ok, err := s.st.SettingRaw(loginKeyPrefix + loginID)
		if err != nil || !ok || raw == "" {
			return false, 0
		}
		var disk loginSession
		if err := json.Unmarshal([]byte(raw), &disk); err != nil {
			return false, 0
		}
		sess = &disk
	}
	if sess.SealedPassword == "" {
		return false, 0
	}
	n := sess.PasswordLength
	if n <= 0 {
		if pw, err := s.openPassword(sess.SealedPassword); err == nil {
			n = utf8.RuneCountInString(pw)
		}
	}
	return true, n
}

func (s *Service) hasSavedLoginPassword(loginID string) bool {
	ok, _ := s.savedLoginPasswordInfo(loginID)
	return ok
}

// relogin 用加密保存的密码重新登录,换一份新凭据(上游 v0.1.500 的定期更新行为)。
func (s *Service) relogin(ctx context.Context, sess *loginSession) (*loginSession, error) {
	if sess.SealedPassword == "" {
		return nil, ErrLoginExpired
	}
	password, err := s.openPassword(sess.SealedPassword)
	if err != nil {
		return nil, ErrLoginExpired
	}
	next := *sess
	next.Authorization = ""
	auth, err := s.providerLogin(ctx, &next, password)
	if err != nil {
		return nil, err
	}
	next.Authorization = auth
	return &next, nil
}

func (s *Service) ensureLoginState() *loginState {
	if s.login == nil {
		s.login = newLoginState()
	}
	return s.login
}

// sessionSignature 把会话里所有影响账号/订阅元数据的凭据字段拼成指纹。同一 loginID
// 换了 URL / API 地址 / UA / 用户名 / 凭据 / 密码密文后指纹就变了,旧缓存不会被串用。
func sessionSignature(sess *loginSession) string {
	if sess == nil {
		return ""
	}
	h := sha256.New()
	for _, part := range []string{sess.ID, sess.URL, sess.APIURL, sess.UserAgent, sess.Username, sess.Authorization, sess.SealedPassword, sess.ProxyOutbound} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (s *Service) sessionRev(id string) uint64 {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	return s.login.revs[id]
}

func (s *Service) bumpSessionRevLocked(id string) {
	if s.login.revs == nil {
		s.login.revs = map[string]uint64{}
	}
	s.login.revs[id]++
}

func (s *Service) rememberSession(sess *loginSession) {
	s.rememberSessionWithState(sess, false)
}

func (s *Service) rememberSessionWithState(sess *loginSession, pending bool) {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	now := s.now()
	for id, e := range s.login.sessions {
		if !e.expires.After(now) {
			delete(s.login.sessions, id)
		}
	}
	for len(s.login.sessions) >= maxSessions {
		for id := range s.login.sessions {
			delete(s.login.sessions, id)
			break
		}
	}
	s.login.sessions[sess.ID] = &sessionEntry{sess: sess, expires: now.Add(loginTTL), pending: pending}
}

// sameLoginCredentialsExceptSecret 判断两个会话除了密码明/密文状态之外是否完全一样。
// 登录 pending 保存时把明文密码封存进会话、清掉明文,这不是换了账号凭据,不应把
// 30 秒账号元数据缓存清掉;真正的重登会改 Authorization,仍按凭据变更处理。
func sameLoginCredentialsExceptSecret(a, b *loginSession) bool {
	if a == nil || b == nil {
		return false
	}
	return a.ID == b.ID && a.URL == b.URL && a.APIURL == b.APIURL &&
		a.UserAgent == b.UserAgent && a.Username == b.Username && a.Authorization == b.Authorization &&
		a.ProxyOutbound == b.ProxyOutbound
}

// installSessionInMemory 更新内存会话;若会话内容(签名)变了就推进修订号并丢掉旧账号缓存,
// 让并发在途的旧请求无法把上一份凭据的元数据写回来。只发生 pending→已保存的密码封存
// 变化时保留缓存,并把缓存签名改到新会话上。
func (s *Service) installSessionInMemory(sess *loginSession, pending bool) {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	id := sess.ID
	var prevSess *loginSession
	if prev, ok := s.login.sessions[id]; ok && prev != nil {
		prevSess = prev.sess
	}
	prevSig := ""
	if prevSess != nil {
		prevSig = sessionSignature(prevSess)
	}
	newSig := sessionSignature(sess)
	if prevSig != "" && prevSig != newSig {
		if sameLoginCredentialsExceptSecret(prevSess, sess) {
			if e, ok := s.login.accounts[id]; ok && e != nil && e.sig == prevSig && e.rev == s.login.revs[id] {
				e.sig = newSig
			}
		} else {
			s.bumpSessionRevLocked(id)
			delete(s.login.accounts, id)
		}
	}
	now := s.now()
	for sid, e := range s.login.sessions {
		if !e.expires.After(now) {
			delete(s.login.sessions, sid)
		}
	}
	s.login.sessions[id] = &sessionEntry{sess: sess, expires: now.Add(loginTTL), pending: pending}
}

func (s *Service) cachedAccount(id, sig string, rev uint64) *accountData {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	e, ok := s.login.accounts[id]
	if !ok || e.sig != sig || e.rev != rev || s.now().Sub(e.at) >= accountCacheTTL {
		return nil
	}
	return e.data
}

func (s *Service) rememberAccount(id, sig string, rev uint64, data *accountData) {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	// 晚到的旧请求结果不能覆盖已更新/已删除会话的缓存。
	if s.login.revs[id] != rev {
		return
	}
	for len(s.login.accounts) >= maxAccountCache {
		for k := range s.login.accounts {
			delete(s.login.accounts, k)
			break
		}
	}
	s.login.accounts[id] = &accountEntry{data: data, at: s.now(), sig: sig, rev: rev}
}

func (s *Service) forgetAccount(id string) {
	s.ensureLoginState()
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	delete(s.login.accounts, id)
}

// forgetSession 清掉内存里的登录会话、账号缓存与降级用的旧元数据。
func (s *Service) forgetSession(loginID string) {
	if !validLoginID(loginID) {
		return
	}
	s.ensureLoginState()
	s.login.mu.Lock()
	delete(s.login.sessions, loginID)
	delete(s.login.accounts, loginID)
	s.bumpSessionRevLocked(loginID)
	s.login.mu.Unlock()
}

// dropSession 删掉登录凭据(兼容旧路径);先删存储再清内存,删失败时内存不被提前清空。
func (s *Service) dropSession(loginID string) error {
	if !validLoginID(loginID) {
		return nil
	}
	if err := s.st.DeleteSettingRaw(loginKeyPrefix + loginID); err != nil {
		return fmt.Errorf("删除登录凭据失败: %w", err)
	}
	s.forgetSession(loginID)
	return nil
}

// loginKey 是加密登录密码的密钥:第一次用到时随机生成 32 字节,存在数据目录里。
func (s *Service) loginKey() ([]byte, error) {
	raw, ok, err := s.st.SettingRaw(loginSecretKey)
	if err != nil {
		return nil, err
	}
	if ok && raw != "" {
		if k, derr := base64.StdEncoding.DecodeString(raw); derr == nil && len(k) == 32 {
			return k, nil
		}
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := s.st.PutSettingRaw(loginSecretKey, base64.StdEncoding.EncodeToString(k)); err != nil {
		return nil, err
	}
	return k, nil
}

// loginKeyTx 是事务内版本的密钥读取/创建:保存订阅的事务已持有写锁,不能在事务里再
// 走 Store.SettingRaw/PutSettingRaw(会被写门挡住)。密钥也在同一事务里提交/回滚。
func (s *Service) loginKeyTx(tx *store.Tx) ([]byte, error) {
	raw, ok, err := tx.SettingRaw(loginSecretKey)
	if err != nil {
		return nil, err
	}
	if ok && raw != "" {
		if k, derr := base64.StdEncoding.DecodeString(raw); derr == nil && len(k) == 32 {
			return k, nil
		}
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := tx.PutSettingRaw(loginSecretKey, base64.StdEncoding.EncodeToString(k)); err != nil {
		return nil, err
	}
	return k, nil
}

func sealPasswordWithKey(key []byte, plain string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(iv, iv, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// sealPassword 用 AES-256-GCM 把登录密码加密成 base64(iv || 密文 || tag)。
func (s *Service) sealPassword(plain string) (string, error) {
	key, err := s.loginKey()
	if err != nil {
		return "", err
	}
	return sealPasswordWithKey(key, plain)
}

func (s *Service) openPassword(sealed string) (string, error) {
	key, err := s.loginKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("密文太短")
	}
	iv, body := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, iv, body, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
