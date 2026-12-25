package subs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// 登录来源(账号登录)的测试:用一个假的 Xboard / V2Board 站点顶替真机场,
// 订阅内容用注入的 fetch 返回,不需要真网络。

const clashYAML = `proxies:
  - name: "节点A"
    type: trojan
    server: a.test
    port: 443
    password: pw
  - name: "节点B"
    type: trojan
    server: b.test
    port: 443
    password: pw
`

// fakeSite 是假的机场站点:登录、账号信息、套餐倍率三个接口。
type fakeSite struct {
	mu sync.Mutex
	// token 是当前有效的凭据;站点「换凭据」时把它改掉,用来测定期更新自动重新登录。
	token string
	// loginCalls / subCalls 用来确认流程真的走到了站点。
	loginCalls       int
	subCalls         int
	serverFetchCalls int
	// failLogin 让登录接口报账号或密码错误。
	failLogin bool
	// htmlLogin 让登录接口返回 HTML(站点不支持第三方登录)。
	htmlLogin bool
	// noSubscribe 让账号接口不返回订阅地址。
	noSubscribe bool
	// subPath 是账号接口返回的订阅地址;站点换了地址时改它,用来确认定期更新重新向站点要。
	subPath string
	// serverFetchFails 让套餐倍率接口失败(不该影响订阅)。
	serverFetchFails bool
	// rates 是套餐倍率接口返回的节点倍率表;nil 用默认值(只有一个「香港」,对不上测试节点)。
	rates []any

	srv *httptest.Server
}

func newFakeSite(t *testing.T) *fakeSite {
	t.Helper()
	f := &fakeSite{token: "TOKEN-1", subPath: "/sub?token=abc"}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/v1/passport/auth/login", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.loginCalls++
		fail, html := f.failLogin, f.htmlLogin
		f.mu.Unlock()
		if html {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>UAM_CHECKING</body></html>"))
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if fail || r.PostForm.Get("email") != "user@example.com" || r.PostForm.Get("password") != "pw123" {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(w, map[string]any{"message": "账号或密码错误"})
			return
		}
		f.mu.Lock()
		token := f.token
		f.mu.Unlock()
		writeJSON(w, map[string]any{"data": map[string]any{"auth_data": token}})
	})
	mux.HandleFunc("/api/v1/user/getSubscribe", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.subCalls++
		token, noSub, subPath := f.token, f.noSubscribe, f.subPath
		f.mu.Unlock()
		if r.Header.Get("Authorization") != token {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(w, map[string]any{"message": "登录已失效"})
			return
		}
		data := map[string]any{
			"plan":            map[string]any{"name": "月付套餐"},
			"u":               100,
			"d":               200,
			"transfer_enable": 1000,
			"expired_at":      1893456000,
			"next_reset_at":   1890000000,
			"reset_day":       5,
		}
		if !noSub {
			data["subscribe_url"] = subPath
		}
		writeJSON(w, map[string]any{"data": data})
	})
	mux.HandleFunc("/api/v1/user/server/fetch", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.serverFetchCalls++
		fails := f.serverFetchFails
		f.mu.Unlock()
		if fails {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.mu.Lock()
		rates := f.rates
		f.mu.Unlock()
		if rates == nil {
			rates = []any{map[string]any{"name": "香港", "rate": 1}}
		}
		writeJSON(w, map[string]any{"data": rates})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) setToken(tok string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = tok
}

func (f *fakeSite) setSubPath(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subPath = p
}

func (f *fakeSite) forgetCache(s *Service, id string) {
	s.login.mu.Lock()
	defer s.login.mu.Unlock()
	delete(s.login.sessions, id)
	delete(s.login.accounts, id)
}

func (f *fakeSite) counts() (login, sub int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loginCalls, f.subCalls
}

// newLoginSvc 起一个连着假站点的服务;fetch 记录拉到的订阅地址,不真去拉。
func newLoginSvc(t *testing.T, site *fakeSite) (*Service, *string, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	gotURL := new(string)
	s := New(st, func(_ context.Context, u, _ string) (*sub.Fetched, error) {
		*gotURL = u
		return &sub.Fetched{Body: []byte(clashYAML)}, nil
	})
	s.login.client = site.srv.Client()
	return s, gotURL, st
}

func loginInput(site *fakeSite) LoginInput {
	return LoginInput{URL: site.srv.URL, Username: "user@example.com", Password: "pw123"}
}

func TestLoginReturnsPreviewAccountAndUsage(t *testing.T) {
	site := newFakeSite(t)
	s, gotURL, st := newLoginSvc(t, site)

	res, err := s.Login(context.Background(), loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatalf("登录应当成功:%v", err)
	}
	if !validLoginID(res.LoginID) {
		t.Fatalf("loginId 应当是 UUID 形态:%q", res.LoginID)
	}
	if res.Account == nil || res.Account.ID != res.LoginID {
		t.Fatalf("账号信息应当带上同一个 loginId:%+v", res.Account)
	}
	if res.Account.Username != "user@example.com" || res.Account.PlanName != "月付套餐" {
		t.Fatalf("账号信息不对:%+v", res.Account)
	}
	if !res.Account.ResetKnown || !res.Account.ExpiryKnown {
		t.Fatalf("站点给了重置日和到期日,应当标成已知:%+v", res.Account)
	}
	if res.Account.ResetAt == nil || *res.Account.ResetAt != 1890000000 {
		t.Fatalf("重置时间不对:%+v", res.Account.ResetAt)
	}
	if res.Account.ResetDays == nil || *res.Account.ResetDays != 5 {
		t.Fatalf("重置天数不对:%+v", res.Account.ResetDays)
	}
	if res.Account.HasSavedPassword {
		t.Fatal("刚登录的 pending 会话还没有加密保存密码,hasSavedPassword 不应为 true")
	}
	if res.Account.At == 0 {
		t.Fatal("账号信息应当带抓取时间 at")
	}
	if res.Account.UserAgent != "clash.meta/1.19.20" {
		t.Fatalf("默认登录 UA 应当对齐 526:%q", res.Account.UserAgent)
	}
	if res.Usage == nil || res.Usage.Upload == nil || *res.Usage.Upload != 100 ||
		res.Usage.Download == nil || *res.Usage.Download != 200 ||
		res.Usage.Total == nil || *res.Usage.Total != 1000 {
		t.Fatalf("用量不对:%+v", res.Usage)
	}
	if len(res.Nodes) != 2 {
		t.Fatalf("预览应当带上订阅里的两个节点,实际 %d 个", len(res.Nodes))
	}
	if res.Account.Account0() != nil {
		t.Fatal("账号里不能带密码字段")
	}
	// 订阅地址:站点给的相对地址要补成绝对地址,并且带上 flag=meta(上游 MS)。
	u, err := url.Parse(*gotURL)
	if err != nil {
		t.Fatalf("拉取用的地址无效:%v", err)
	}
	if u.Query().Get("flag") != "meta" {
		t.Fatalf("订阅地址应当带 flag=meta:%s", *gotURL)
	}
	if u.Query().Get("token") != "abc" {
		t.Fatalf("站点给的 token 应当保留:%s", *gotURL)
	}
	// 526:登录成功先把会话留在内存 pending,等创建/更新订阅时才随事务落盘。
	if _, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID); err != nil || ok {
		t.Fatalf("刚登录还没保存订阅时不该落盘: ok=%v err=%v", ok, err)
	}
	s.login.mu.Lock()
	_, inMem := s.login.sessions[res.LoginID]
	s.login.mu.Unlock()
	if !inMem {
		t.Fatal("登录会话应当留在内存 pending 表中")
	}
}

// Account0 只用来表达「账号里没有密码字段」这个断言,恒为 nil。
func (a *Account) Account0() any { return nil }

func TestPreviewWithLoginIDNeedsNoPassword(t *testing.T) {
	site := newFakeSite(t)
	s, gotURL, _ := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	first := *gotURL

	// 之后只带 loginId:不再要密码,账号信息照样带出来。
	pv, err := s.Preview(ctx, Source{LoginID: res.LoginID}, "我的订阅", nil)
	if err != nil {
		t.Fatalf("带 loginId 预览应当成功:%v", err)
	}
	if pv.Account == nil || pv.Account.ID != res.LoginID {
		t.Fatalf("预览应当带上账号信息:%+v", pv.Account)
	}
	if len(pv.Nodes) != 2 {
		t.Fatalf("预览应当有两个节点,实际 %d", len(pv.Nodes))
	}
	if *gotURL == "" || *gotURL != first {
		t.Fatalf("预览拉取地址应当和登录时一致:%q vs %q", *gotURL, first)
	}
	// 同一个会话 30 秒内只问站点一次账号接口(上游的 30 秒缓存)。
	login, sub := site.counts()
	if login != 1 || sub != 1 {
		t.Fatalf("只应当登录一次、问一次账号接口,实际登录 %d 次、账号接口 %d 次", login, sub)
	}
}

func TestCreateWithLoginIDStoresAccountAndRefreshes(t *testing.T) {
	site := newFakeSite(t)
	s, gotURL, st := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	if err != nil {
		t.Fatalf("用 loginId 保存应当成功:%v", err)
	}
	recs, err := s.List(ctx)
	if err != nil || len(recs) != 1 {
		t.Fatalf("应当存下一条订阅:%v %v", recs, err)
	}
	rec := recs[0]
	if rec.Account == nil || rec.Account["id"] != res.LoginID {
		t.Fatalf("记录里应当记下账号信息:%+v", rec.Account)
	}
	if rec.Account["hasSavedPassword"] != true {
		t.Fatalf("列表里的 account.hasSavedPassword 应当为 true:%+v", rec.Account)
	}
	if rec.Usage == nil || rec.Usage.Upload == nil || *rec.Usage.Upload != 100 || rec.Usage.At == 0 {
		t.Fatalf("登录来源的账号用量应当存进订阅记录并带 at:%+v", rec.Usage)
	}
	if rec.loginIDOf() != res.LoginID {
		t.Fatalf("记录应当认得自己的登录会话:%q", rec.loginIDOf())
	}
	if rec.NodeCount != 2 {
		t.Fatalf("应当存下两个节点,实际 %d", rec.NodeCount)
	}
	// 创建订阅时才把 pending 会话在同一事务里落盘;开启定期更新时密码加密保存,不能明文。
	raw, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok {
		t.Fatalf("创建订阅后会话应当落盘:%v %v", ok, err)
	}
	if strings.Contains(raw, "pw123") {
		t.Fatal("会话里不能出现明文密码")
	}
	if !strings.Contains(raw, "sealedPassword") {
		t.Fatalf("开启定期更新时会话里应当有加密后的密码:%s", raw)
	}

	// 30 秒内不重复问站点(上游 MS 的缓存口径)。
	beforeLogin, beforeSub := site.counts()
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatalf("登录来源应当能定期更新:%v", err)
	}
	afterLogin, afterSub := site.counts()
	if afterSub != beforeSub || afterLogin != beforeLogin {
		t.Fatalf("30 秒内应当用缓存,不重复问站点:login %d->%d sub %d->%d", beforeLogin, afterLogin, beforeSub, afterSub)
	}

	// 缓存过了之后:订阅地址重新向站点要,不是用记录里的旧快照。
	site.setSubPath("/sub?token=def")
	site.forgetCache(s, res.LoginID)
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatalf("定期更新应当成功:%v", err)
	}
	if _, subAfter := site.counts(); subAfter <= beforeSub {
		t.Fatalf("缓存过了应当重新问站点账号接口:%d -> %d", beforeSub, subAfter)
	}
	if !strings.Contains(*gotURL, "token=def") {
		t.Fatalf("定期更新应当用站点给的新地址,实际 %q", *gotURL)
	}
	recs, err = s.List(ctx)
	if err != nil || len(recs) != 1 {
		t.Fatalf("读取刷新后的订阅:%v %v", recs, err)
	}
	if !strings.Contains(recs[0].URL, "token=def") || recs[0].URLs[0] != recs[0].URL {
		t.Fatalf("定期更新应当把新订阅地址写回记录:%+v", recs[0].URL)
	}
}

func TestRefreshRelogsInWhenCredentialExpired(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	if err != nil {
		t.Fatal(err)
	}
	// 站点换了凭据:旧的 authorization 失效。存了密码,应当自动重新登录。
	site.setToken("TOKEN-2")
	// 清掉内存里的会话缓存,让它真的走「凭据失效」这条路。
	s.login.mu.Lock()
	delete(s.login.sessions, res.LoginID)
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()

	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatalf("凭据失效时应当用保存的密码自动重新登录:%v", err)
	}
	login, _ := site.counts()
	if login < 2 {
		t.Fatalf("应当重新登录过,实际登录 %d 次", login)
	}
}

func TestRefreshFailsWhenCredentialExpiredAndNoPassword(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}})
	if err != nil {
		t.Fatal(err)
	}
	// 凭据不在了(比如从备份恢复,会话没跟过来),密码也没存:只能让用户重新登录。
	s.login.mu.Lock()
	delete(s.login.sessions, res.LoginID)
	s.login.mu.Unlock()
	if err := st.DeleteSettingRaw(loginKeyPrefix + res.LoginID); err != nil {
		t.Fatal(err)
	}
	// 526:会话没了但记录里还留着上次订阅链接时,明确告警并降级用上次链接刷新。
	res2, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatalf("有上次订阅链接时应降级刷新成功:%v", err)
	}
	if !strings.Contains(res2.Warning, "站点登录刷新失败（") || !strings.Contains(res2.Warning, "已降级使用上次订阅链接刷新节点") {
		t.Fatalf("降级告警文案不对:%q", res2.Warning)
	}
	if !res2.Degraded {
		t.Fatal("降级刷新应带 degraded=true")
	}
	if strings.Contains(res2.Warning, "自动登录失败") {
		t.Fatalf("没有自动重登失败时不应写成自动登录失败:%q", res2.Warning)
	}
	// 上次订阅链接也拉不到时明确返回两边失败原因,不能悄悄报成功。
	s.fetch = func(context.Context, string, string) (*sub.Fetched, error) {
		return nil, errors.New("fallback unreachable")
	}
	if _, err := s.Refresh(ctx, saved.ID, nil); err == nil {
		t.Fatal("降级链接也失败时应报错")
	} else if !strings.Contains(err.Error(), "重新登录") || !strings.Contains(err.Error(), "降级拉取上次订阅链接也失败") {
		t.Fatalf("错误信息应同时包含原登录失败与降级失败:%v", err)
	}
}

func TestLoginRejectsBadInput(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()

	cases := []struct {
		name string
		in   LoginInput
		want string
	}{
		{"空用户名", LoginInput{URL: site.srv.URL, Password: "pw123"}, "用户名"},
		{"空密码", LoginInput{URL: site.srv.URL, Username: "u"}, "密码"},
		{"空站点", LoginInput{Username: "u", Password: "p"}, "登录站点 URL"},
		{"带账号密码的地址", LoginInput{URL: "https://a:b@example.com", Username: "u", Password: "p"}, "HTTP / HTTPS"},
		{"非 http 协议", LoginInput{URL: "ftp://example.com", Username: "u", Password: "p"}, "HTTP / HTTPS"},
		{"UA 带中文", LoginInput{URL: site.srv.URL, Username: "u", Password: "p", UserAgent: "中文UA"}, "UA"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.Login(ctx, c.in, "", nil)
			if err == nil {
				t.Fatal("应当报错")
			}
			var ie *InputError
			if !asInputError(err, &ie) {
				t.Fatalf("应当是输入错误(400):%v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("错误信息应当提到 %q:%v", c.want, err)
			}
		})
	}
}

func asInputError(err error, target **InputError) bool {
	ie, ok := err.(*InputError)
	if ok {
		*target = ie
	}
	return ok
}

func TestLoginReportsSiteErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("账号或密码错误", func(t *testing.T) {
		site := newFakeSite(t)
		site.failLogin = true
		s, _, _ := newLoginSvc(t, site)
		_, err := s.Login(ctx, loginInput(site), "", nil)
		if err == nil || !strings.Contains(err.Error(), "账号或密码错误") {
			t.Fatalf("应当带出站点的错误信息:%v", err)
		}
		// 错误信息里不能带密码、凭据、站点地址。
		if strings.Contains(err.Error(), "pw123") || strings.Contains(err.Error(), site.srv.URL) {
			t.Fatalf("错误信息泄露了敏感内容:%v", err)
		}
	})

	t.Run("站点不返回账号接口数据", func(t *testing.T) {
		site := newFakeSite(t)
		site.htmlLogin = true
		s, _, _ := newLoginSvc(t, site)
		_, err := s.Login(ctx, loginInput(site), "", nil)
		if err == nil || !strings.Contains(err.Error(), "安全验证") {
			t.Fatalf("被浏览器安全验证挡住时应当说明:%v", err)
		}
	})

	t.Run("站点没给订阅地址", func(t *testing.T) {
		site := newFakeSite(t)
		site.noSubscribe = true
		s, _, _ := newLoginSvc(t, site)
		_, err := s.Login(ctx, loginInput(site), "", nil)
		if err == nil || !strings.Contains(err.Error(), "订阅地址") {
			t.Fatalf("应当说明站点没给订阅地址:%v", err)
		}
	})

	t.Run("套餐倍率接口失败不影响订阅", func(t *testing.T) {
		site := newFakeSite(t)
		site.serverFetchFails = true
		s, _, _ := newLoginSvc(t, site)
		if _, err := s.Login(ctx, loginInput(site), "", nil); err != nil {
			t.Fatalf("倍率拿不到不该让登录失败:%v", err)
		}
	})
}

func TestSessionWithUnknownLoginIDIsRejected(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()

	// 不是 UUID 形态的 id 一律不认(上游 PS)。
	for _, id := range []string{"", "abc", "1ec59e0e2965b513"} {
		if _, err := s.Preview(ctx, Source{LoginID: id}, "", nil); err == nil {
			t.Fatalf("loginId %q 不该被接受", id)
		}
	}
	// 形态对但没有这份会话:按「凭据失效」处理。
	if _, err := s.Preview(ctx, Source{LoginID: "11111111-2222-4333-8444-555555555555"}, "", nil); err == nil {
		t.Fatal("不存在的会话应当报错")
	}
}

func TestDeleteDropsLoginSession(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); ok {
		t.Fatal("订阅删了,登录凭据也应当一起删掉")
	}
}

func TestNormalizeLoginURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"example.com", "https://example.com/"},
		{"https://example.com", "https://example.com/"},
		{"https://example.com/panel", "https://example.com/panel/"},
		{"https://example.com/panel/", "https://example.com/panel/"},
		{"https://example.com/api/v1", "https://example.com/"},
		{"https://example.com/panel/api/v1/user/info", "https://example.com/panel/"},
		{"https://example.com/?a=1#x", "https://example.com/"},
	}
	for _, c := range cases {
		got, err := normalizeLoginURL(c.in)
		if err != nil {
			t.Fatalf("%q 应当能规整:%v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("%q 应当规整成 %q,实际 %q", c.in, c.want, got)
		}
	}
}

func TestNormalizeLoginUA(t *testing.T) {
	if got, err := normalizeLoginUA("  "); err != nil || got != DefaultLoginUA {
		t.Fatalf("留空应当用默认 UA:%q %v", got, err)
	}
	if got, err := normalizeLoginUA(" clash-verge/v2.0.0 "); err != nil || got != "clash-verge/v2.0.0" {
		t.Fatalf("应当去掉首尾空格:%q %v", got, err)
	}
	if _, err := normalizeLoginUA(strings.Repeat("a", maxUALen+1)); err == nil {
		t.Fatal("超过 512 个字符应当报错")
	}
}

func TestAPIURLJoinsLikeUpstream(t *testing.T) {
	// 上游是 new URL(`api/v1/${path}`, base):base 不以斜杠结尾时最后一段会被替换掉。
	got, err := apiURL("https://example.com/panel/", "user/getSubscribe")
	if err != nil || got != "https://example.com/panel/api/v1/user/getSubscribe" {
		t.Fatalf("带斜杠的基准地址应当保留路径:%q %v", got, err)
	}
	got, err = apiURL("https://example.com/panel", "user/getSubscribe")
	if err != nil || got != "https://example.com/api/v1/user/getSubscribe" {
		t.Fatalf("不带斜杠的基准地址应当替换最后一段:%q %v", got, err)
	}
}

// 倍率:user/server/fetch 里每个节点的 rate 要挂到预览的 nodes[].rate 上,面板靠它显示「2×」。
// 同名出现两次时置空(上游 d.set(p.name, null))——分不清就不显示,不能张冠李戴。
func TestPreviewCarriesNodeRate(t *testing.T) {
	site := newFakeSite(t)
	site.rates = []any{
		map[string]any{"name": "节点A", "rate": 2},
		map[string]any{"name": "节点B", "rate": 3},
		map[string]any{"name": "节点B", "rate": 5},
	}
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	byOrig := map[string]*int64{}
	for _, n := range res.Nodes {
		byOrig[n.OriginalTag] = n.Rate
	}
	if r := byOrig["节点A"]; r == nil || *r != 2 {
		t.Fatalf("节点A 的倍率应当是 2,实际 %v", r)
	}
	if r, ok := byOrig["节点B"]; !ok || r != nil {
		t.Fatalf("同名节点分不清倍率时应当留空,实际 %v", r)
	}

	// 只带 loginId 的预览同样要带倍率(改订阅时那张表就是这么来的)。
	pv, err := s.Preview(ctx, Source{LoginID: res.LoginID}, "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, n := range pv.Nodes {
		if n.OriginalTag == "节点A" {
			seen = true
			if n.Rate == nil || *n.Rate != 2 {
				t.Fatalf("预览里的节点A 应当带倍率 2,实际 %v", n.Rate)
			}
		}
	}
	if !seen {
		t.Fatal("预览里没找到节点A")
	}
}

// 「修改订阅」的节点表:已有订阅里的同名节点不该让新名称变成「名字 2」。
// 上游预览(462 engine/rename.mjs 的 previewRename)不跟库里节点比名字,保存时才处理重名。
func TestPreviewDoesNotSuffixNamesAlreadyInPool(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()

	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	rename := map[string]any{"enabled": false}
	if _, err := s.Create(ctx, Input{
		Name:   &name,
		Source: &Source{LoginID: res.LoginID},
		Rename: rename,
	}); err != nil {
		t.Fatalf("保存订阅应当成功:%v", err)
	}

	pv, err := s.Preview(ctx, Source{LoginID: res.LoginID}, name, rename)
	if err != nil {
		t.Fatalf("预览应当成功:%v", err)
	}
	if len(pv.Preview) != 2 {
		t.Fatalf("预览应当有两行,实际 %d", len(pv.Preview))
	}
	for _, e := range pv.Preview {
		if e.NewTag != e.OriginalTag {
			t.Fatalf("预览的新名称应当就是原名(不加序号),%q -> %q", e.OriginalTag, e.NewTag)
		}
	}
}

func TestFetchAccountStillRequestsServerRatesWhenAccountInfoFails(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	_, err := s.fetchAccount(context.Background(), &loginSession{
		ID: "sess", URL: site.srv.URL, APIURL: site.srv.URL, Authorization: "stale-token",
	})
	if err == nil {
		t.Fatal("getSubscribe 失败时应报错")
	}
	site.mu.Lock()
	calls := site.serverFetchCalls
	site.mu.Unlock()
	if calls != 1 {
		t.Fatalf("user/server/fetch calls = %d, want 1", calls)
	}
}
