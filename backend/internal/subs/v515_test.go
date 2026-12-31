package subs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func makeTrigger(t *testing.T, st *store.Store, sqlText string) {
	t.Helper()
	if err := store.WithDB(st.Dir(), func(db *sql.DB) error {
		_, err := db.Exec(sqlText)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func dropTrigger(t *testing.T, st *store.Store, name string) {
	t.Helper()
	makeTrigger(t, st, "DROP TRIGGER "+name)
}

func TestLoginSealFailureReturnsError(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatalf("登录只留 pending 明文密码,不应在登录阶段封存:%v", err)
	}
	makeTrigger(t, st, `CREATE TRIGGER fail_login_secret BEFORE INSERT ON app_storage
		WHEN NEW.key = 'openbox/login-secret'
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
	name := "我的订阅"
	_, err = s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true}})
	if err == nil || !strings.Contains(err.Error(), "保存登录密码失败") {
		t.Fatalf("开启定期更新保存时加密密码失败必须报错,得到 %v", err)
	}
	if recs, nodes, derr := s.Dump(ctx); derr != nil || len(recs) != 0 || len(nodes) != 0 {
		t.Fatalf("密码封存失败时订阅与节点应随事务回滚: recs=%v nodes=%v err=%v", recs, nodes, derr)
	}
	if _, ok, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); ok {
		t.Fatal("失败的保存不该留下登录会话")
	}
	dropTrigger(t, st, "fail_login_secret")
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true}})
	if err != nil || saved.NodeCount != 2 {
		t.Fatalf("去掉故障后同一 pending 会话应可重试保存:%+v %v", saved, err)
	}
	raw, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok || !strings.Contains(raw, "sealedPassword") || strings.Contains(raw, "pw123") {
		t.Fatalf("重试成功后应落盘加密凭据: ok=%v raw=%q err=%v", ok, raw, err)
	}
}

func TestCreateLoginSessionRollsBackWithSubscription(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); ok {
		t.Fatal("登录后尚未保存订阅时应只存在内存 pending 会话")
	}
	makeTrigger(t, st, `CREATE TRIGGER fail_login_insert BEFORE INSERT ON app_storage
		WHEN NEW.key = 'openbox/subscription-login/`+res.LoginID+`'
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
	name := "我的订阅"
	auto := map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}
	if _, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: auto}); err == nil {
		t.Fatal("登录凭据写入失败时 Create 应报错")
	}
	if recs, nodes, err := s.Dump(ctx); err != nil || len(recs) != 0 || len(nodes) != 0 {
		t.Fatalf("订阅与节点应随事务回滚: recs=%v nodes=%v err=%v", recs, nodes, err)
	}
	if _, ok, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); ok {
		t.Fatal("失败的 Create 不该留下登录凭据")
	}
	// 去掉故障后同一 pending 会话仍可重试保存。
	dropTrigger(t, st, "fail_login_insert")
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: auto})
	if err != nil {
		t.Fatalf("重试 Create 应成功: %v", err)
	}
	if saved.NodeCount != 2 {
		t.Fatalf("重试后应保存在两个节点: %+v", saved)
	}
	raw, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok || !strings.Contains(raw, "sealedPassword") || strings.Contains(raw, "pw123") {
		t.Fatalf("重试成功后应落盘加密凭据: ok=%v raw=%q err=%v", ok, raw, err)
	}
}

func TestUpdateLoginAutoUpdateRequiresSavedPassword(t *testing.T) {
	st := testStore(t)
	s := New(st, nil)
	ctx := context.Background()
	uid := "11111111-2222-4333-8444-555555555555"
	rec := Record{ID: "s1", Name: "登录订阅", Enabled: true, URL: "https://example.test/sub", Format: "sharelink",
		NodeCount: 1, Rename: map[string]any{"enabled": false},
		Account: map[string]any{"id": uid, "username": "u"}}
	if err := s.persist([]Record{rec}, map[string][]sub.Node{"s1": {{Tag: "A", Type: "trojan", Server: "1.1.1.1", ServerPort: 443}}}); err != nil {
		t.Fatal(err)
	}
	auto := map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}
	_, err := s.Update(ctx, "s1", Input{AutoSet: true, AutoUpdate: auto})
	var ie *InputError
	if !errors.As(err, &ie) || ie.Msg != "登录模式启用定期更新需要先填写密码并重新登录，以便本地保存用于自动刷新订阅链接" {
		t.Fatalf("无已存密码应返回 526 原文,得到 %v", err)
	}
	if got, _ := s.List(ctx); len(got) != 1 || autoUpdateEnabled(got[0].AutoUpdate) {
		t.Fatalf("被拒绝的更新不能写库: %+v", got)
	}

	// 已有只带 authorization、没有密码密文的会话也拦下。
	if err := st.PutSettingRaw(loginKeyPrefix+uid, `{"id":"`+uid+`","authorization":"tok","url":"https://example.test/"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "s1", Input{AutoSet: true, AutoUpdate: auto}); err == nil {
		t.Fatal("没有 sealedPassword 时仍应拒绝")
	}
	// 存有密码密文后允许开启。
	sealed, err := s.sealPassword("pw")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(loginSession{ID: uid, URL: "https://example.test/", Authorization: "tok", SealedPassword: sealed})
	if err := st.PutSettingRaw(loginKeyPrefix+uid, string(b)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "s1", Input{AutoSet: true, AutoUpdate: auto}); err != nil {
		t.Fatalf("已有密码密文应允许开启定期更新: %v", err)
	}
	got, _ := s.List(ctx)
	if len(got) != 1 || got[0].Account["hasSavedPassword"] != true {
		t.Fatalf("有密码密文时列表 account.hasSavedPassword 应为 true:%+v", got[0].Account)
	}
}

func TestPasswordSavedOnlyWhenAutoUpdateEnabled(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Account.HasSavedPassword {
		t.Fatal("登录 pending 阶段不应返回 hasSavedPassword=true")
	}
	if res.Account.At == 0 || res.Account.UserAgent != "clash.meta/1.19.20" {
		t.Fatalf("账号应带 at 与 526 默认 UA:%+v", res.Account)
	}
	if _, ok, err := st.SettingRaw(loginSecretKey); err != nil || ok {
		t.Fatalf("登录 pending 阶段不应提前创建密码密钥: ok=%v err=%v", ok, err)
	}
	s.login.mu.Lock()
	pending := s.login.sessions[res.LoginID]
	s.login.mu.Unlock()
	if pending == nil || pending.sess.Password != "pw123" || pending.sess.SealedPassword != "" {
		t.Fatalf("pending 会话应保留内存明文密码且不提前封存:%+v", pending)
	}

	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}})
	if err != nil {
		t.Fatal(err)
	}
	raw, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok {
		t.Fatalf("保存订阅后会话应落盘:%v %v", ok, err)
	}
	if strings.Contains(raw, "pw123") || strings.Contains(raw, "sealedPassword") || strings.Contains(raw, "passwordSealed") {
		t.Fatalf("未开定期更新不应保存密码或密文:%s", raw)
	}
	recs, err := s.List(ctx)
	if err != nil || len(recs) != 1 {
		t.Fatalf("列表:%v %v", recs, err)
	}
	rec := recs[0]
	if _, has := rec.Account["hasSavedPassword"]; has {
		t.Fatalf("未保存密码时列表不应带 hasSavedPassword:%+v", rec.Account)
	}
	if rec.Account["at"] == nil {
		t.Fatalf("记录账号应保存 at:%+v", rec.Account)
	}
	if rec.Usage == nil || rec.Usage.Upload == nil || *rec.Usage.Upload != 100 || rec.Usage.At == 0 {
		t.Fatalf("登录来源账号用量应落入订阅记录并带 at:%+v", rec.Usage)
	}
	pv, err := s.Preview(ctx, Source{LoginID: res.LoginID}, name, nil)
	if err != nil {
		t.Fatalf("预览应成功:%v", err)
	}
	if pv.Account.HasSavedPassword {
		t.Fatal("Preview 的 account 不应返回 hasSavedPassword=true")
	}
	if pv.Usage == nil || pv.Usage.Upload == nil || *pv.Usage.Upload != 100 {
		t.Fatalf("登录来源预览应带回账号用量:%+v", pv.Usage)
	}
	_, err = s.Update(ctx, saved.ID, Input{AutoSet: true, AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	var ie *InputError
	if !errors.As(err, &ie) || ie.Msg != "登录模式启用定期更新需要先填写密码并重新登录，以便本地保存用于自动刷新订阅链接" {
		t.Fatalf("未保存密码时开启定期更新应被拦下:%v", err)
	}

	// 换一次登录,保存时直接开定期更新:此时才封存密码;列表显示 hasSavedPassword=true,
	// 但 Preview 的 account 仍不带这个字段。
	res2, err := s.Login(ctx, loginInput(site), name, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res2.LoginID},
		AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	if err != nil {
		t.Fatalf("开定期更新创建应成功:%v", err)
	}
	raw2, ok, err := st.SettingRaw(loginKeyPrefix + res2.LoginID)
	if err != nil || !ok || !strings.Contains(raw2, "sealedPassword") || strings.Contains(raw2, "pw123") {
		t.Fatalf("开定期更新保存后才应写入密文:%v %q %v", ok, raw2, err)
	}
	recs, _ = s.List(ctx)
	found := false
	for _, r := range recs {
		if r.Account != nil && r.Account["id"] == res2.LoginID {
			found = true
			if r.Account["hasSavedPassword"] != true {
				t.Fatalf("已保存密码的订阅列表应带 hasSavedPassword=true:%+v", r.Account)
			}
		}
	}
	if !found {
		t.Fatal("找不到第二次创建的订阅")
	}
	pv2, err := s.Preview(ctx, Source{LoginID: res2.LoginID}, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pv2.Account.HasSavedPassword {
		t.Fatal("Preview 的 account 不返回 hasSavedPassword")
	}
	// 落盘的账号信息里也不固化 hasSavedPassword。
	allRecs, _, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range allRecs {
		if r.Account != nil && r.Account["id"] == res2.LoginID {
			if _, has := r.Account["hasSavedPassword"]; has {
				t.Fatalf("存储的账号信息不应带 hasSavedPassword:%+v", r.Account)
			}
		}
	}
}

func TestRefreshAutoReloginPersistsURLAndAccountFallback(t *testing.T) {
	site := newFakeSite(t)
	s, gotURL, st := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID},
		AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟重启:内存会话/缓存清空,从 SQLite 读回会话(只带密码密文),站点换了凭据和订阅地址。
	s.login.mu.Lock()
	delete(s.login.sessions, res.LoginID)
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	site.setToken("TOKEN-2")
	site.setSubPath("/sub?token=new")
	loginBefore, _ := site.counts()
	out, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatalf("自动重登刷新应成功:%v", err)
	}
	if out.Warning != "" || out.Degraded {
		t.Fatalf("重登成功不应带降级告警:%+v", out)
	}
	if loginAfter, _ := site.counts(); loginAfter != loginBefore+1 {
		t.Fatalf("应自动重新登录一次:%d -> %d", loginBefore, loginAfter)
	}
	if !strings.Contains(*gotURL, "token=new") {
		t.Fatalf("刷新应使用站点新订阅地址:%q", *gotURL)
	}
	raw, _, _ := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if !strings.Contains(raw, "TOKEN-2") || !strings.Contains(raw, "sealedPassword") {
		t.Fatalf("新凭据应随订阅事务落盘且保留密码密文:%s", raw)
	}
	recs, _ := s.List(ctx)
	var rec Record
	for _, r := range recs {
		if r.ID == saved.ID {
			rec = r
		}
	}
	if !strings.Contains(rec.URL, "token=new") || len(rec.URLs) == 0 || rec.URLs[0] != rec.URL {
		t.Fatalf("刷新后订阅地址应写回记录:%q %v", rec.URL, rec.URLs)
	}
	if rec.Account == nil || rec.Account["at"] == nil {
		t.Fatalf("刷新后记录应带账号 at:%+v", rec.Account)
	}
	if rec.Usage == nil || rec.Usage.Upload == nil || *rec.Usage.Upload != 100 || rec.Usage.At == 0 {
		t.Fatalf("刷新后记录应有账号用量与 at:%+v", rec.Usage)
	}

	// 重启后自动重登失败(站点拒绝密码登录),但现有会话凭据仍有效:
	// 降级用已有登录状态刷新并给 526 告警,订阅地址继续随新元数据更新。
	site.failLogin = true
	site.setSubPath("/sub?token=new2")
	s.login.mu.Lock()
	delete(s.login.sessions, res.LoginID)
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	loginBefore, _ = site.counts()
	out2, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatalf("已有登录状态仍有效时应降级刷新成功:%v", err)
	}
	if out2.Warning != "自动登录失败（账号或密码错误），已降级使用已有登录状态刷新" || !out2.Degraded {
		t.Fatalf("已有登录状态降级告警或 degraded 不对:%+v", out2)
	}
	if loginAfter, _ := site.counts(); loginAfter != loginBefore+1 {
		t.Fatalf("应尝试自动重新登录一次:%d -> %d", loginBefore, loginAfter)
	}
	if !strings.Contains(*gotURL, "token=new2") {
		t.Fatalf("已有登录状态刷新应使用最新订阅地址:%q", *gotURL)
	}
	recs, _ = s.List(ctx)
	for _, r := range recs {
		if r.ID == saved.ID && !strings.Contains(r.URL, "token=new2") {
			t.Fatalf("降级已有登录状态刷新后地址应更新:%q", r.URL)
		}
	}
}

func TestRefreshNoSavedPasswordFailureKind(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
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
	// 未开定期更新 => 没有保存密码;旧凭据失效后只能按「站点登录刷新失败」降级,
	// 不能写成「自动登录失败」。
	site.setToken("TOKEN-X")
	site.failLogin = true
	s.login.mu.Lock()
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	loginBefore, _ := site.counts()
	out, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatalf("应降级上次订阅链接刷新:%v", err)
	}
	if out.Warning != "站点登录刷新失败（站点登录已失效,请在登录页重新登录），已降级使用上次订阅链接刷新节点" || !out.Degraded {
		t.Fatalf("无保存密码时降级文案不对:%+v", out)
	}
	if loginAfter, _ := site.counts(); loginAfter != loginBefore {
		t.Fatalf("没有保存密码不应尝试密码登录:%d -> %d", loginBefore, loginAfter)
	}
	s.fetch = func(context.Context, string, string) (*sub.Fetched, error) {
		return nil, errors.New("fallback unreachable")
	}
	_, err = s.Refresh(ctx, saved.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "站点登录已失效,请在登录页重新登录；降级拉取上次订阅链接也失败") || strings.Contains(err.Error(), "自动登录失败") {
		t.Fatalf("无保存密码两边都失败的错误不对:%v", err)
	}
}

func TestLoginCacheIsolatedAcrossRelogin(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	if _, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Preview(ctx, Source{LoginID: res.LoginID}, name, nil); err != nil {
		t.Fatal(err)
	}
	loginBefore, subBefore := site.counts()

	// 站点换凭据:旧 authorization 立即失效。等 30 秒元数据缓存过期(测试里直接清缓存)
	// 后重登拿新凭据;重登提交后旧账号缓存也必须清掉。
	site.setToken("TOKEN-2")
	site.setSubPath("/sub?token=new")
	s.login.mu.Lock()
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	if _, err := s.Refresh(ctx, "nope", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("准备步骤: %v", err)
	}
	recs, err := s.List(ctx)
	if err != nil || len(recs) != 1 {
		t.Fatalf("订阅列表: %v %v", recs, err)
	}
	if _, err := s.Refresh(ctx, recs[0].ID, nil); err != nil {
		t.Fatalf("重登刷新应成功: %v", err)
	}
	raw, _, _ := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if !strings.Contains(raw, "TOKEN-2") {
		t.Fatalf("新凭据应随订阅事务落盘: %s", raw)
	}
	// 重登提交后旧账号缓存必须失效:下一次预览会重新向站点取元数据(带新凭据)。
	if _, err := s.Preview(ctx, Source{LoginID: res.LoginID}, name, nil); err != nil {
		t.Fatalf("重登后预览应成功: %v", err)
	}
	loginAfter, subAfter := site.counts()
	if subAfter <= subBefore {
		t.Fatalf("旧账号缓存未被失效,预览没有重新取元数据: sub %d -> %d", subBefore, subAfter)
	}
	_ = loginBefore
	_ = loginAfter
}

func TestPreviewDoesNotAutoReloginOrDegrade(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "我的订阅", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "我的订阅"
	if _, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID}, AutoUpdate: map[string]any{"enabled": true}}); err != nil {
		t.Fatal(err)
	}
	// 让 30 秒账号缓存失效,同时站点旧凭据失效且密码也登不上。
	s.login.mu.Lock()
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	site.setToken("TOKEN-X")
	site.failLogin = true
	loginBefore, _ := site.counts()
	pv, err := s.Preview(ctx, Source{LoginID: res.LoginID}, name, nil)
	if err == nil || !strings.Contains(err.Error(), "站点登录已失效,请在登录页重新登录") {
		t.Fatalf("预览不自动重登也不降级,应直接回站点登录已失效:%+v %v", pv, err)
	}
	if loginAfter, _ := site.counts(); loginAfter != loginBefore {
		t.Fatalf("预览不应尝试密码重新登录:%d -> %d", loginBefore, loginAfter)
	}
}

func TestRefreshLoginFallbackAndFailureMessages(t *testing.T) {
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
	s.login.mu.Lock()
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	site.setToken("TOKEN-X")
	site.failLogin = true
	out, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatalf("刷新降级应成功: %v", err)
	}
	if out.Warning != "自动登录失败（账号或密码错误），已降级使用上次订阅链接刷新节点" {
		t.Fatalf("刷新降级文案不对: %q", out.Warning)
	}
	if !out.Degraded {
		t.Fatal("降级刷新应带 degraded=true")
	}
	// 上次订阅链接也失败:报错直接带原登录失败与降级失败,不重复塞中间的降级告警。
	s.fetch = func(context.Context, string, string) (*sub.Fetched, error) {
		return nil, errors.New("fallback unreachable")
	}
	_, err = s.Refresh(ctx, saved.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "降级拉取上次订阅链接也失败") {
		t.Fatalf("两次都失败应明确报错: %v", err)
	}
	if !strings.Contains(err.Error(), "账号或密码错误；降级拉取上次订阅链接也失败") || strings.Contains(err.Error(), "自动登录失败（") {
		t.Fatalf("两边都失败的组合错误不应包含中间降级告警: %v", err)
	}
}

func TestRefreshRollsBackReloggedInSessionWhenPersistFails(t *testing.T) {
	site := newFakeSite(t)
	s, _, st := newLoginSvc(t, site)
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
	oldRaw, _, _ := st.SettingRaw(loginKeyPrefix + res.LoginID)
	s.login.mu.Lock()
	delete(s.login.sessions, res.LoginID)
	delete(s.login.accounts, res.LoginID)
	s.login.mu.Unlock()
	site.setToken("TOKEN-2")
	makeTrigger(t, st, `CREATE TRIGGER fail_subs_upd BEFORE UPDATE ON app_storage
		WHEN OLD.key = 'openbox/subscriptions'
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
	if _, err := s.Refresh(ctx, saved.ID, nil); err == nil {
		t.Fatal("订阅写入失败时刷新应报错")
	}
	if raw, _, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); raw != oldRaw {
		t.Fatalf("订阅写入失败时重登得到的新凭据也必须回滚: %s", raw)
	}
	dropTrigger(t, st, "fail_subs_upd")
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatalf("恢复后重试应成功: %v", err)
	}
	if raw, _, _ := st.SettingRaw(loginKeyPrefix + res.LoginID); !strings.Contains(raw, "TOKEN-2") {
		t.Fatalf("重试成功后应保存新凭据: %s", raw)
	}
}

func TestComputeDisplacedRenames(t *testing.T) {
	old := []sub.Node{
		{Tag: "A", Type: "trojan", Server: "10.0.0.1", ServerPort: 443},
		{Tag: "B", Type: "trojan", Server: "10.0.0.2", ServerPort: 443},
	}
	// 新节点 server2 顶替名字 A;旧 A(server1) 被去重成 A-2;旧 B 的旧名消失不属于被顶替,不迁移。
	next := []sub.Node{
		{Tag: "A", Type: "trojan", Server: "10.0.0.2", ServerPort: 443},
		{Tag: "A-2", Type: "trojan", Server: "10.0.0.1", ServerPort: 443},
	}
	got := computeDisplacedRenames(old, next)
	want := map[string]string{"A": "A-2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("改名映射 = %v,期望 %v", got, want)
	}
	if len(computeDisplacedRenames(old, old)) != 0 {
		t.Fatal("同名同指纹不该产生迁移")
	}
}

func TestRefreshMigratesDisplacedNodeReferencesAtomically(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	body := "trojan://pw@10.0.0.1:443#A\ntrojan://pw@10.0.0.2:443#B\n"
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		return &sub.Fetched{Body: []byte(body)}, nil
	})
	name := "机场"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "http://example.test/sub"}, Rename: map[string]any{"enabled": false}})
	if err != nil {
		t.Fatal(err)
	}
	if got := storedTags(t, s, saved.ID); !reflect.DeepEqual(got, []string{"A", "B"}) {
		t.Fatalf("初始节点 = %v", got)
	}
	if err := st.Save("profile", map[string]any{
		"chainProxies": []any{map[string]any{"id": "c1", "name": "链", "upstream": "A"}},
		"routing": map[string]any{
			"fallbackDefault": "A",
			"policies":        []any{map[string]any{"name": "P", "default": "A"}, map[string]any{"name": "Q", "default": "B"}},
			"custom": map[string]any{
				"tabs":  []any{map[string]any{"id": "t1", "outbound": "A"}},
				"rules": []any{map[string]any{"id": "r1", "outbound": "A", "tabId": "t1"}},
			},
		},
		"clientRoutes": []any{map[string]any{"id": "cr", "outbound": "A"}},
		"servers":      []any{map[string]any{"id": "srv", "name": "S", "protocol": "mixed", "port": float64(1080), "outbound": "A", "passwordSealed": "keep"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("groups", []any{
		map[string]any{"id": "g1", "name": "G", "type": "selector", "members": []any{"A", "B", "直连"}},
		map[string]any{"id": "g2", "name": "F", "type": "failover", "lanes": []any{map[string]any{"id": "l1", "members": []any{"A", "B"}}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections", map[string]any{"P": "A", "Q": "B", "G": "A", "Other": "直连"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save("selections-pending", map[string]any{"P": "A"}); err != nil {
		t.Fatal(err)
	}

	body = "trojan://pw@10.0.0.2:443#A\ntrojan://pw@10.0.0.1:443#A\n"
	res, err := s.Refresh(ctx, saved.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Warning != "" {
		t.Fatalf("正常重名顶替不该有告警: %q", res.Warning)
	}
	if got := storedTags(t, s, saved.ID); !reflect.DeepEqual(got, []string{"A", "A-2"}) {
		t.Fatalf("刷新后节点 = %v", got)
	}
	var prof map[string]any
	if _, err := st.Load("profile", &prof); err != nil {
		t.Fatal(err)
	}
	if up := prof["chainProxies"].([]any)[0].(map[string]any)["upstream"]; up != "A-2" {
		t.Fatalf("chainProxies[].upstream = %v", up)
	}
	routing := prof["routing"].(map[string]any)
	if routing["fallbackDefault"] != "A-2" {
		t.Fatalf("fallbackDefault = %v", routing["fallbackDefault"])
	}
	ps := routing["policies"].([]any)
	if ps[0].(map[string]any)["default"] != "A-2" || ps[1].(map[string]any)["default"] != "B" {
		t.Fatalf("policies defaults = %v", ps)
	}
	custom := routing["custom"].(map[string]any)
	if custom["tabs"].([]any)[0].(map[string]any)["outbound"] != "A-2" || custom["rules"].([]any)[0].(map[string]any)["outbound"] != "A-2" {
		t.Fatalf("custom refs = %v", custom)
	}
	if prof["clientRoutes"].([]any)[0].(map[string]any)["outbound"] != "A-2" {
		t.Fatalf("clientRoutes = %v", prof["clientRoutes"])
	}
	srv := prof["servers"].([]any)[0].(map[string]any)
	if srv["outbound"] != "A-2" || srv["passwordSealed"] != "keep" {
		t.Fatalf("servers = %v", srv)
	}
	var groups []any
	if _, err := st.Load("groups", &groups); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groups[0].(map[string]any)["members"], []any{"A-2", "B", "直连"}) {
		t.Fatalf("group members = %v", groups[0].(map[string]any)["members"])
	}
	lane := groups[1].(map[string]any)["lanes"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(lane["members"], []any{"A-2", "B"}) {
		t.Fatalf("failover lane members = %v", lane["members"])
	}
	var sel map[string]any
	if _, err := st.Load("selections", &sel); err != nil {
		t.Fatal(err)
	}
	wantSel := map[string]any{"P": "A-2", "Q": "B", "G": "A-2", "Other": "直连"}
	if !reflect.DeepEqual(sel, wantSel) {
		t.Fatalf("selections = %v,期望 %v", sel, wantSel)
	}
	var pend map[string]any
	if _, err := st.Load("selections-pending", &pend); err != nil {
		t.Fatal(err)
	}
	if pend["P"] != "A-2" {
		t.Fatalf("selections-pending = %v", pend)
	}

	// 再来一次改名,让 profile 迁移写入失败:订阅/节点/档案/组/选择必须整体回滚。
	body = "trojan://pw@10.0.0.1:443#A\ntrojan://pw@10.0.0.2:443#A\n"
	makeTrigger(t, st, `CREATE TRIGGER fail_profile_upd BEFORE UPDATE ON app_storage
		WHEN OLD.key = 'openbox/profile'
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`)
	if _, err := s.Refresh(ctx, saved.ID, nil); err == nil {
		t.Fatal("profile 迁移失败时刷新应报错")
	}
	if got := storedTags(t, s, saved.ID); !reflect.DeepEqual(got, []string{"A", "A-2"}) {
		t.Fatalf("失败后节点必须回滚: %v", got)
	}
	var profAfter map[string]any
	if _, err := st.Load("profile", &profAfter); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(profAfter, prof) {
		t.Fatalf("失败后档案必须回滚: %v", profAfter)
	}
	var groupsAfter []any
	if _, err := st.Load("groups", &groupsAfter); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groupsAfter, groups) {
		t.Fatalf("失败后节点组必须回滚: %v", groupsAfter)
	}
	var selAfter map[string]any
	if _, err := st.Load("selections", &selAfter); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(selAfter, wantSel) {
		t.Fatalf("失败后选择必须回滚: %v", selAfter)
	}
	dropTrigger(t, st, "fail_profile_upd")
}

// 530:开启定期更新后密码加密保存；列表给真实位数，reveal 用当前封存密钥解出原文。
func TestRevealLoginPasswordAndLength(t *testing.T) {
	site := newFakeSite(t)
	s, _, _ := newLoginSvc(t, site)
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "可查看密码", nil)
	if err != nil {
		t.Fatal(err)
	}
	name := "可查看密码"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{LoginID: res.LoginID},
		AutoUpdate: map[string]any{"enabled": true, "days": float64(1), "hour": float64(4)}})
	if err != nil {
		t.Fatal(err)
	}
	recs, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range recs {
		if r.ID == saved.ID {
			found = true
			if r.Account["savedPasswordLength"] != 5 {
				t.Fatalf("列表 savedPasswordLength 应为 5: %#v", r.Account["savedPasswordLength"])
			}
		}
	}
	if !found {
		t.Fatal("找不到已保存订阅")
	}
	pw, err := s.RevealLoginPassword(ctx, saved.ID, "")
	if err != nil || pw != "pw123" {
		t.Fatalf("默认账号 reveal: %q %v", pw, err)
	}
	pw, err = s.RevealLoginPassword(ctx, saved.ID, res.LoginID)
	if err != nil || pw != "pw123" {
		t.Fatalf("显式 loginId reveal: %q %v", pw, err)
	}
	if _, err := s.RevealLoginPassword(ctx, "missing", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的订阅应 ErrNotFound: %v", err)
	}
}
