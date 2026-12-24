package subs

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func v512Bool(v bool) *bool { return &v }

func fakeProxySupport(valid map[string]bool, proxyURL *url.URL) (ProxySupport, *int32, *[]string) {
	var resolved int32
	var seen []string
	return ProxySupport{
		Validate: func(_ context.Context, name string) error {
			if valid[name] {
				return nil
			}
			return fmt.Errorf("代理出口「%s」不存在或已停用", name)
		},
		Resolve: func(_ context.Context, name string) (*url.URL, func(), error) {
			atomic.AddInt32(&resolved, 1)
			seen = append(seen, name)
			return proxyURL, func() {}, nil
		},
	}, &resolved, &seen
}

func TestV512ProxyOutboundFetchAndPersistence(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	var gotProxy []string
	fetch := func(ctx context.Context, _ string, _ string) (*sub.Fetched, error) {
		p := ""
		if u := ProxyURLFromContext(ctx); u != nil {
			p = u.String()
		}
		gotProxy = append(gotProxy, p)
		return &sub.Fetched{Body: []byte(clashYAML)}, nil
	}
	s := New(st, fetch)
	proxyURL, _ := url.Parse("http://127.0.0.1:7891")
	support, resolved, seen := fakeProxySupport(map[string]bool{"香港组": true}, proxyURL)
	s.SetProxySupport(support)

	name := "带出口"
	if _, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "https://a.test/sub", DirectSubscription: v512Bool(false), ProxyOutbound: ""}}); err == nil || err.Error() != "关闭官网直连或订阅链接直连时必须选择代理出口" {
		t.Fatalf("关闭直连未选出口应报必填: %v", err)
	}
	if _, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "https://a.test/sub", DirectSubscription: v512Bool(false), ProxyOutbound: "不存在"}}); err == nil || err.Error() != "代理出口「不存在」已不存在或已停用，请重新选择" {
		t.Fatalf("不存在的出口应报错: %v", err)
	}
	if len(gotProxy) != 0 || atomic.LoadInt32(resolved) != 0 {
		t.Fatalf("校验失败不该发起拉取或临时代理: %v %d", gotProxy, *resolved)
	}
	saved, err := s.Create(ctx, Input{Name: &name, Source: &Source{URL: "https://a.test/sub", DirectSubscription: v512Bool(false), ProxyOutbound: " 香港组 "}})
	if err != nil || saved.NodeCount != 2 {
		t.Fatalf("带有效代理出口创建应成功: %+v %v", saved, err)
	}
	if len(gotProxy) == 0 || gotProxy[0] != "http://127.0.0.1:7891" {
		t.Fatalf("拉取应走临时代理: %v", gotProxy)
	}
	if atomic.LoadInt32(resolved) != 1 || len(*seen) != 1 || (*seen)[0] != "香港组" {
		t.Fatalf("应解析一次香港组: %d %v", *resolved, *seen)
	}
	recs, err := s.List(ctx)
	if err != nil || len(recs) != 1 || recs[0].ProxyOutbound != "香港组" || recs[0].DirectSubscription == nil || *recs[0].DirectSubscription {
		t.Fatalf("记录应保存 trim 后的 proxyOutbound 与直连开关: %+v %v", recs, err)
	}

	// 直连开着时允许保存未知出口名(真正用到时再校验);粘贴来源忽略 proxyOutbound
	gotProxy = nil
	other := "直连开"
	if _, err := s.Create(ctx, Input{Name: &other, Source: &Source{URL: "https://a.test/sub2", ProxyOutbound: "不存在"}}); err != nil {
		t.Fatalf("直连开着时未知出口应允许保存: %v", err)
	}
	recs, err = s.List(ctx)
	if err != nil || len(recs) != 2 {
		t.Fatalf("应有两条订阅: %+v %v", recs, err)
	}
	found := false
	for _, r := range recs {
		if r.Name == "直连开" {
			found = r.ProxyOutbound == "不存在" && (r.DirectSubscription == nil || *r.DirectSubscription)
		}
	}
	if !found {
		t.Fatalf("直连开着时应保存 proxyOutbound: %+v", recs)
	}
	paste := "粘贴"
	if _, err := s.Create(ctx, Input{Name: &paste, Source: &Source{Content: clashYAML, DirectSubscription: v512Bool(false), ProxyOutbound: "所有-手动"}}); err != nil {
		t.Fatalf("粘贴来源应忽略 proxyOutbound 并成功: %v", err)
	}
	recs, err = s.List(ctx)
	if err != nil || len(recs) != 3 {
		t.Fatalf("应有三条订阅: %+v %v", recs, err)
	}
	for _, r := range recs {
		if r.Name == "粘贴" && r.ProxyOutbound != "" {
			t.Fatalf("粘贴来源不应保存 proxyOutbound: %+v", r)
		}
	}

	// 预览也按同样的设置走代理,且不影响落盘
	gotProxy = nil
	if _, err := s.Preview(ctx, Source{URL: "https://a.test/sub", DirectSubscription: v512Bool(false), ProxyOutbound: "香港组"}, "预览", nil); err != nil {
		t.Fatalf("预览应成功: %v", err)
	}
	if len(gotProxy) != 1 || gotProxy[0] != "http://127.0.0.1:7891" {
		t.Fatalf("预览拉取应走代理: %v", gotProxy)
	}

	// 修改触发重新拉取(慢路径)同样走代理
	gotProxy = nil
	if _, err := s.Update(ctx, saved.ID, Input{Rename: map[string]any{"enabled": false}}); err != nil {
		t.Fatalf("慢路径更新应成功: %v", err)
	}
	if len(gotProxy) != 1 || gotProxy[0] != "http://127.0.0.1:7891" {
		t.Fatalf("慢路径更新拉取应走代理: %v", gotProxy)
	}

	// 组改名迁移订阅 proxyOutbound 引用
	if changed, err := s.RenameOutboundReferences(ctx, map[string]string{"香港组": "香港新组"}); err != nil || !changed {
		t.Fatalf("改名迁移应成功: changed=%v err=%v", changed, err)
	}
	recs, err = s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, r := range recs {
		if r.ID == saved.ID {
			found = r.ProxyOutbound == "香港新组"
		}
	}
	if !found {
		t.Fatalf("proxyOutbound 应随组改名迁移: %+v", recs)
	}
	recs2, nodes2, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	for i := range recs2 {
		if recs2[i].ID == saved.ID {
			recs2[i].ProxyOutbound = "香港组"
		}
	}
	if err := s.persist(recs2, nodes2); err != nil {
		t.Fatal(err)
	}

	// 刷新：有效出口走代理；缺失/失效出口给出 512 文案
	gotProxy = nil
	if _, err := s.Refresh(ctx, saved.ID, nil); err != nil {
		t.Fatalf("刷新应成功: %v", err)
	}
	if len(gotProxy) != 1 || gotProxy[0] != "http://127.0.0.1:7891" {
		t.Fatalf("刷新拉取应走代理: %v", gotProxy)
	}
	recs, nodes, err := s.loadAll()
	if err != nil {
		t.Fatal(err)
	}
	for i := range recs {
		if recs[i].ID == saved.ID {
			recs[i].ProxyOutbound = ""
		}
	}
	if err := s.persist(recs, nodes); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx, saved.ID, nil); err == nil || err.Error() != "已关闭订阅链接直连，但未配置可用代理出口，请编辑订阅选择代理出口" {
		t.Fatalf("缺失出口刷新应报 512 文案: %v", err)
	}
	for i := range recs {
		if recs[i].ID == saved.ID {
			recs[i].ProxyOutbound = "已删除"
		}
	}
	if err := s.persist(recs, nodes); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refresh(ctx, saved.ID, nil); err == nil || err.Error() != "代理出口「已删除」已不存在或已停用，请重新选择" {
		t.Fatalf("失效出口刷新应报 512 文案: %v", err)
	}
}

func TestV512LoginUsesProxyAndStoresSessionProxy(t *testing.T) {
	site := newFakeSite(t)
	s, gotURL, st := newLoginSvc(t, site)
	ctx := context.Background()

	var hits int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		outReq := r.Clone(r.Context())
		outReq.RequestURI = ""
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	support, resolved, _ := fakeProxySupport(map[string]bool{"香港组": true, "美国组": true}, proxyURL)
	s.SetProxySupport(support)

	in := loginInput(site)
	in.DirectWebsite = v512Bool(false)
	in.DirectSubscription = v512Bool(false)
	in.ProxyOutbound = "香港组"
	res, err := s.Login(ctx, in, "登录订阅", nil)
	if err != nil {
		t.Fatalf("带代理出口登录应成功: %v", err)
	}
	// 回环站点不走临时代理(与上游 526 一致),但带代理出口登录仍会解析并启动一次代理。
	if atomic.LoadInt32(&hits) != 0 || atomic.LoadInt32(resolved) == 0 {
		t.Fatalf("回环站点不应经代理请求: hits=%d resolved=%d", hits, atomic.LoadInt32(resolved))
	}

	name := "登录订阅"
	src := &Source{LoginID: res.LoginID, DirectWebsite: v512Bool(false), DirectSubscription: v512Bool(false), ProxyOutbound: "香港组"}
	saved, err := s.Create(ctx, Input{Name: &name, Source: src})
	if err != nil {
		t.Fatalf("保存登录订阅应成功: %v", err)
	}
	raw, ok, err := st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok || !strings.Contains(raw, `"proxyOutbound":"香港组"`) {
		t.Fatalf("登录会话应随订阅写入 proxyOutbound: ok=%v raw=%s err=%v", ok, raw, err)
	}
	// 只改订阅代理出口时，登录会话里的 proxyOutbound 也同步更新
	next := "美国组"
	if _, err := s.Update(ctx, saved.ID, Input{ProxyOutbound: &next}); err != nil {
		t.Fatalf("切换代理出口应成功: %v", err)
	}
	raw, ok, err = st.SettingRaw(loginKeyPrefix + res.LoginID)
	if err != nil || !ok || !strings.Contains(raw, `"proxyOutbound":"美国组"`) {
		t.Fatalf("登录会话 proxyOutbound 应同步更新: ok=%v raw=%s err=%v", ok, raw, err)
	}
	_ = gotURL
}

func TestClientWithProxyForNonLoopback(t *testing.T) {
	var seen string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.String()
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	}))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	c := clientWithProxy(http.DefaultClient, pu)
	resp, err := c.Get("http://example.invalid/sub")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if seen != "http://example.invalid/sub" {
		t.Fatalf("非回环请求应走代理: %q", seen)
	}
}
