package subs

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

var previewTokenUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func newPreviewTestService(t *testing.T) (*Service, *int) {
	t.Helper()
	st := testStore(t)
	count := 0
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		count++
		return &sub.Fetched{Body: []byte(clashYAML)}, nil
	})
	return s, &count
}

func TestPreviewSnapshotCacheTTLMaxAndFingerprint(t *testing.T) {
	c := newPreviewSnapshotCache()
	base := time.Unix(1000, 0)
	r := &resolved{urls: []string{"https://a.test/sub"}, ua: "ua"}
	res := &sub.Result{Format: "sharelink", Nodes: []sub.Node{{Tag: "A"}}}
	tok := c.put(base, "fp1", r, res, nil)
	if !previewTokenUUIDRe.MatchString(tok) {
		t.Fatalf("token 应是 UUID v4: %q", tok)
	}
	if got := c.peek(base.Add(14*time.Minute), tok, "fp1"); got == nil || got.result == nil || len(got.result.Nodes) != 1 {
		t.Fatalf("未过期且指纹一致应命中: %+v", got)
	}
	// 指纹不匹配:未命中；token 仍保留到过期（与上游一致，改回原设置仍可用）
	if got := c.peek(base.Add(time.Minute), tok, "fp2"); got != nil {
		t.Fatalf("指纹不匹配不该命中: %+v", got)
	}
	if got := c.peek(base.Add(time.Minute), tok, "fp1"); got == nil {
		t.Fatal("指纹不匹配不应删除 token")
	}
	// 15 分钟过期
	tok2 := c.put(base, "fp1", r, res, nil)
	if got := c.peek(base.Add(previewSnapshotTTL+time.Second), tok2, "fp1"); got != nil {
		t.Fatalf("超过 15 分钟应过期: %+v", got)
	}
	// 最多 16 条，第 17 条挤掉最早插入的
	c = newPreviewSnapshotCache()
	var first string
	for i := 0; i < previewSnapshotMax; i++ {
		tok := c.put(base.Add(time.Duration(i)*time.Second), "fp", r, res, nil)
		if i == 0 {
			first = tok
		}
	}
	last := c.put(base.Add(20*time.Second), "fp", r, res, nil)
	if c.len() != previewSnapshotMax {
		t.Fatalf("缓存上限应为 %d，实际 %d", previewSnapshotMax, c.len())
	}
	if c.peek(base.Add(20*time.Second), first, "fp") != nil {
		t.Fatal("最早插入的快照应被淘汰")
	}
	if c.peek(base.Add(20*time.Second), last, "fp") == nil {
		t.Fatal("最新插入的快照应保留")
	}
	// warning 结果不缓存 token
	s := &Service{now: func() time.Time { return base }}
	if got := s.cachePreviewSnapshot("fp", &resolved{warning: "降级"}, res, nil); got != "" {
		t.Fatalf("带 warning 不应签发 token: %q", got)
	}
}

func TestPreviewTokenReuseAndInvalidation(t *testing.T) {
	s, count := newPreviewTestService(t)
	ctx := context.Background()
	src := Source{URL: "https://a.test/sub"}
	rename := map[string]any{"enabled": false}

	pv, err := s.Preview(ctx, src, "订阅", rename)
	if err != nil || pv.PreviewToken == "" || !previewTokenUUIDRe.MatchString(pv.PreviewToken) {
		t.Fatalf("预览应签发 previewToken: %+v %v", pv, err)
	}
	if *count != 1 {
		t.Fatalf("首次预览应拉取一次，实际 %d", *count)
	}
	pv2, err := s.PreviewWithToken(ctx, src, "订阅", rename, pv.PreviewToken)
	if err != nil || pv2.PreviewToken == "" {
		t.Fatalf("同来源同设置带 token 预览应成功: %+v %v", pv2, err)
	}
	if *count != 1 {
		t.Fatalf("带有效 token 再次预览不应重复拉取，实际 %d", *count)
	}
	if pv2.PreviewToken == pv.PreviewToken {
		t.Fatal("复用预览应签发新的 token")
	}

	// 改名规则变化:快照存的是改名前的原始结果，复用时按新规则重新改名，不重新拉取
	pvRename, err := s.PreviewWithToken(ctx, src, "订阅", map[string]any{"enabled": true}, pv2.PreviewToken)
	if err != nil {
		t.Fatalf("改名规则变化应复用快照: %v", err)
	}
	if *count != 1 {
		t.Fatalf("改名规则变化不应重新拉取，实际 %d", *count)
	}
	if len(pvRename.Nodes) == 0 || pvRename.Nodes[0].Tag != "其他-01" {
		t.Fatalf("改名规则变化应按新规则重新改名: %+v", pvRename.Nodes)
	}

	// 启用前缀时名称变化:同样复用原始快照，按新名称加前缀
	prefixRename := map[string]any{"enabled": false, "usePrefix": true}
	pvPrefix, err := s.PreviewWithToken(ctx, src, "名称B", prefixRename, pvRename.PreviewToken)
	if err != nil {
		t.Fatalf("启用前缀改名应复用快照: %v", err)
	}
	if *count != 1 {
		t.Fatalf("启用前缀时名称变化不应重新拉取，实际 %d", *count)
	}
	if len(pvPrefix.Nodes) == 0 || pvPrefix.Nodes[0].Tag != "名称B | 节点A" {
		t.Fatalf("启用前缀时名称变化应按新名称加前缀: %+v", pvPrefix.Nodes)
	}

	// 普通 URL 来源的 directWebsite 不影响拉取结果，复用快照
	directOff := false
	srcDirect := src
	srcDirect.DirectWebsite = &directOff
	pvDirect, err := s.PreviewWithToken(ctx, srcDirect, "订阅", rename, pvPrefix.PreviewToken)
	if err != nil {
		t.Fatalf("URL 来源改 directWebsite 应复用快照: %v", err)
	}
	if *count != 1 {
		t.Fatalf("URL 来源 directWebsite 变化不应重新拉取，实际 %d", *count)
	}

	// 代理出口变化:需要重新拉取
	srcProxy := src
	srcProxy.ProxyOutbound = "某个出口"
	pvProxy, err := s.PreviewWithToken(ctx, srcProxy, "订阅", rename, pvDirect.PreviewToken)
	if err != nil {
		t.Fatalf("改代理出口后应回退预览: %v", err)
	}
	if *count != 2 {
		t.Fatalf("代理出口变化应重新拉取，实际 %d", *count)
	}

	// 来源变化:需要重新拉取
	pvSrc, err := s.PreviewWithToken(ctx, Source{URL: "https://b.test/sub"}, "订阅", rename, pvProxy.PreviewToken)
	if err != nil {
		t.Fatalf("改来源后应回退预览: %v", err)
	}
	if *count != 3 {
		t.Fatalf("来源变化应重新拉取，实际 %d", *count)
	}

	// UA 变化:需要重新拉取
	pvUA0, err := s.Preview(ctx, src, "订阅", rename)
	if err != nil || pvUA0.PreviewToken == "" {
		t.Fatalf("重新预览应成功: %v", err)
	}
	if *count != 4 {
		t.Fatalf("重新预览应拉取一次，实际 %d", *count)
	}
	srcUA := src
	srcUA.UserAgent = "other-ua"
	_ = pvSrc
	if _, err := s.PreviewWithToken(ctx, srcUA, "订阅", rename, pvUA0.PreviewToken); err != nil {
		t.Fatalf("改 UA 后应回退预览: %v", err)
	}
	if *count != 5 {
		t.Fatalf("UA 变化应重新拉取，实际 %d", *count)
	}
}

func TestPreviewTokenCreateReusesAndConsumes(t *testing.T) {
	s, count := newPreviewTestService(t)
	ctx := context.Background()
	src := Source{URL: "https://a.test/sub"}
	rename := map[string]any{"enabled": false}
	pv, err := s.Preview(ctx, src, "订阅", rename)
	if err != nil || pv.PreviewToken == "" {
		t.Fatalf("预览应签发 token: %+v %v", pv, err)
	}
	if *count != 1 {
		t.Fatalf("预览拉取次数不对: %d", *count)
	}
	// 校验失败不应消费 token
	name := "订阅"
	badDNS := map[string]any{"url": "udp://example.com"}
	if _, err := s.Create(ctx, Input{Name: &name, Source: &src, Rename: rename, NodeDNSSet: true, NodeDNS: badDNS, PreviewToken: pv.PreviewToken}); err == nil {
		t.Fatal("非法节点 DNS 应校验失败")
	}
	saved, err := s.Create(ctx, Input{Name: &name, Source: &src, Rename: rename, PreviewToken: pv.PreviewToken})
	if err != nil || saved.NodeCount != 2 {
		t.Fatalf("带有效 token 创建应成功: %+v %v", saved, err)
	}
	if *count != 1 {
		t.Fatalf("创建复用预览快照不应再拉取，实际 %d", *count)
	}
	if s.previewSnapshots().len() != 0 {
		t.Fatalf("创建成功后应消费 token，剩余 %d", s.previewSnapshots().len())
	}
	// token 已被消费:再次使用会回退正常拉取
	name2 := "订阅2"
	if _, err := s.Create(ctx, Input{Name: &name2, Source: &src, Rename: rename, PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("token 失效后应回退正常创建: %v", err)
	}
	if *count != 2 {
		t.Fatalf("已消费 token 应触发重新拉取，实际 %d", *count)
	}
}

func TestPreviewTokenUpdateReusesAndConsumes(t *testing.T) {
	s, count := newPreviewTestService(t)
	ctx := context.Background()
	src := Source{URL: "https://a.test/sub"}
	rename := map[string]any{"enabled": false}
	name := "订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &src, Rename: rename})
	if err != nil {
		t.Fatalf("初始创建失败: %v", err)
	}
	if *count != 1 {
		t.Fatalf("初始创建拉取次数不对: %d", *count)
	}
	renameOn := map[string]any{"enabled": true}
	pv, err := s.Preview(ctx, src, "订阅", renameOn)
	if err != nil || pv.PreviewToken == "" {
		t.Fatalf("预览应签发 token: %+v %v", pv, err)
	}
	if *count != 2 {
		t.Fatalf("预览拉取次数不对: %d", *count)
	}
	// 校验失败不应消费 token
	if _, err := s.Update(ctx, saved.ID, Input{NodeDNSSet: true, NodeDNS: map[string]any{"url": "udp://example.com"}, Rename: renameOn, PreviewToken: pv.PreviewToken}); err == nil {
		t.Fatal("非法节点 DNS 应校验失败")
	}
	newName := "改名"
	res, err := s.Update(ctx, saved.ID, Input{Name: &newName, Rename: renameOn, PreviewToken: pv.PreviewToken})
	if err != nil || res.Name != newName {
		t.Fatalf("带有效 token 更新应成功: %+v %v", res, err)
	}
	if *count != 2 {
		t.Fatalf("更新复用预览快照不应再拉取，实际 %d", *count)
	}
	if s.previewSnapshots().len() != 0 {
		t.Fatalf("更新成功后应消费 token，剩余 %d", s.previewSnapshots().len())
	}
	// 规则没变、只带同名规则再次保存:不触发重建也不重新拉取（token 已消费）
	if _, err := s.Update(ctx, saved.ID, Input{Name: &newName, Rename: renameOn, PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("规则未变再次更新应成功: %v", err)
	}
	if *count != 2 {
		t.Fatalf("规则未变再次更新不应重新拉取，实际 %d", *count)
	}
	// 改名规则真的变了且 token 已消费:回退正常拉取
	name2 := "再改名"
	if _, err := s.Update(ctx, saved.ID, Input{Name: &name2, Rename: rename, PreviewToken: pv.PreviewToken}); err != nil {
		t.Fatalf("规则变化后应回退正常更新: %v", err)
	}
	if *count != 3 {
		t.Fatalf("已消费 token 且规则变化应触发重新拉取，实际 %d", *count)
	}
}

func TestPreviewTokenLoginReuseAndSave(t *testing.T) {
	site := newFakeSite(t)
	st := testStore(t)
	fetches := 0
	s := New(st, func(context.Context, string, string) (*sub.Fetched, error) {
		fetches++
		return &sub.Fetched{Body: []byte(clashYAML)}, nil
	})
	s.login.client = site.srv.Client()
	ctx := context.Background()
	res, err := s.Login(ctx, loginInput(site), "登录订阅", nil)
	if err != nil || res.PreviewToken == "" || !previewTokenUUIDRe.MatchString(res.PreviewToken) {
		t.Fatalf("登录预览应签发 previewToken: %+v %v", res, err)
	}
	if fetches != 1 {
		t.Fatalf("登录预览应拉取一次，实际 %d", fetches)
	}
	// 用登录 token 再预览同一登录来源:不重复拉取，并换新 token；改改名规则同样复用原始快照
	loginSrc := Source{LoginID: res.LoginID}
	pv, err := s.PreviewWithToken(ctx, loginSrc, "登录订阅", nil, res.PreviewToken)
	if err != nil || pv.PreviewToken == "" {
		t.Fatalf("登录来源带 token 预览应成功: %+v %v", pv, err)
	}
	if fetches != 1 {
		t.Fatalf("登录来源复用快照不应再拉取，实际 %d", fetches)
	}
	if s.previewSnapshots().len() != 2 {
		t.Fatalf("登录 token + 复用预览新 token 应各留一条，实际 %d", s.previewSnapshots().len())
	}
	renameOn := map[string]any{"enabled": true}
	pvRename, err := s.PreviewWithToken(ctx, loginSrc, "登录订阅", renameOn, pv.PreviewToken)
	if err != nil || pvRename.PreviewToken == "" {
		t.Fatalf("登录来源改改名规则应复用快照: %+v %v", pvRename, err)
	}
	if fetches != 1 {
		t.Fatalf("登录来源改改名规则不应再拉取，实际 %d", fetches)
	}
	if len(pvRename.Nodes) == 0 || pvRename.Nodes[0].Tag != "其他-01" {
		t.Fatalf("登录来源改改名规则应按新规则改名: %+v", pvRename.Nodes)
	}
	name := "登录订阅"
	saved, err := s.Create(ctx, Input{Name: &name, Source: &loginSrc, Rename: renameOn, PreviewToken: pvRename.PreviewToken})
	if err != nil || saved.NodeCount != 2 {
		t.Fatalf("登录来源带 token 创建应成功: %+v %v", saved, err)
	}
	if fetches != 1 {
		t.Fatalf("登录来源创建复用快照不应再拉取，实际 %d", fetches)
	}
	if s.previewSnapshots().len() != 2 {
		t.Fatalf("登录来源创建成功后应消费新 token，剩余 %d", s.previewSnapshots().len())
	}
	recs, err := s.List(ctx)
	if err != nil || len(recs) != 1 || recs[0].Account == nil || recs[0].Account["id"] != res.LoginID {
		t.Fatalf("登录来源记录应保存账号信息: %+v %v", recs, err)
	}
}
