package subscriptions

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/subs"
)

func useFakeProxySupport(e *env, valid map[string]bool) {
	e.svc.SetProxySupport(subs.ProxySupport{
		Validate: func(_ context.Context, name string) error {
			if valid[name] {
				return nil
			}
			return fmt.Errorf("代理出口「%s」不存在或已停用", name)
		},
		Resolve: func(context.Context, string) (*url.URL, func(), error) {
			u, _ := url.Parse("http://127.0.0.1:7891")
			return u, func() {}, nil
		},
	})
}

func TestProxyOutboundParseAndValidation(t *testing.T) {
	e := newEnv(t)
	useFakeProxySupport(e, map[string]bool{"香港组": true})
	e.pages["https://a/1"] = links("A")

	if code, m := e.do("POST", "/api/openbox/subscriptions", map[string]any{"name": "x", "url": "https://a/1", "proxyOutbound": 123}); code != 400 || m["error"] != "proxyOutbound must be a string" {
		t.Fatalf("非字符串 proxyOutbound 应 400: %d %v", code, m)
	}
	long := strings.Repeat("a", 129)
	if code, m := e.do("POST", "/api/openbox/subscriptions", map[string]any{"name": "x", "url": "https://a/1", "proxyOutbound": long}); code != 400 || m["error"] != "proxyOutbound length exceeds limit" {
		t.Fatalf("超长 proxyOutbound 应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions", map[string]any{"name": "x", "url": "https://a/1", "directSubscription": false}); code != 400 || m["error"] != "关闭官网直连或订阅链接直连时必须选择代理出口" {
		t.Fatalf("关闭订阅直连未选代理出口应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions", map[string]any{"name": "x", "url": "https://a/1", "directSubscription": false, "proxyOutbound": "不存在"}); code != 400 || m["error"] != "代理出口「不存在」已不存在或已停用，请重新选择" {
		t.Fatalf("不存在的代理出口应 400: %d %v", code, m)
	}
	code, m := e.do("POST", "/api/openbox/subscriptions", map[string]any{"name": "x", "url": "https://a/1", "directSubscription": false, "proxyOutbound": " 香港组 "})
	if code != 200 {
		t.Fatalf("带有效代理出口应成功: %d %v", code, m)
	}
	s := e.list(t)[0]
	if s["proxyOutbound"] != "香港组" || s["directSubscription"] != false {
		t.Fatalf("列表应返回 proxyOutbound 与直连开关: %v", s)
	}
}

func TestProxyOutboundPreviewAndLoginParse(t *testing.T) {
	e := newEnv(t)
	useFakeProxySupport(e, map[string]bool{"香港组": true})
	e.pages["https://a/1"] = links("A")

	if code, m := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{"url": "https://a/1", "directSubscription": false}); code != 400 || m["error"] != "关闭官网直连或订阅链接直连时必须选择代理出口" {
		t.Fatalf("预览关闭直连未选代理出口应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{"url": "https://a/1", "proxyOutbound": 12}); code != 400 || m["error"] != "proxyOutbound must be a string" {
		t.Fatalf("预览非字符串 proxyOutbound 应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions/preview", map[string]any{"url": "https://a/1", "directSubscription": false, "proxyOutbound": "香港组"}); code != 200 {
		t.Fatalf("预览带有效代理出口应成功: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions/login", map[string]any{"url": "https://a/1", "username": "u", "password": "p", "proxyOutbound": 1}); code != 400 || m["error"] != "proxyOutbound must be a string" {
		t.Fatalf("登录非字符串 proxyOutbound 应 400: %d %v", code, m)
	}
}

func TestProxyOutboundUpdateAndNodeShare(t *testing.T) {
	e := newEnv(t)
	useFakeProxySupport(e, map[string]bool{"香港组": true})
	e.pages["https://a/1"] = links("A")
	id := e.create(t, "订阅", "https://a/1", nil)

	if code, m := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{"proxyOutbound": "不存在"}); code != 200 || m["changed"] != true {
		t.Fatalf("直连开着时 PATCH 未知代理出口应保存: %d %v", code, m)
	}
	if code, m := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{"directSubscription": false, "proxyOutbound": "不存在"}); code != 400 || m["error"] != "代理出口「不存在」已不存在或已停用，请重新选择" {
		t.Fatalf("关闭直连时 PATCH 无效代理出口应 400: %d %v", code, m)
	}
	code, m := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{"directSubscription": false, "proxyOutbound": "香港组"})
	if code != 200 || m["changed"] != true {
		t.Fatalf("PATCH 关闭直连并选出口应成功并标记配置变化: %d %v", code, m)
	}
	if code, m := e.do("PATCH", "/api/openbox/subscriptions/"+id, map[string]any{"proxyOutbound": ""}); code != 400 || m["error"] != "关闭官网直连或订阅链接直连时必须选择代理出口" {
		t.Fatalf("关闭直连时清空出口应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions/node-share", map[string]any{"url": "https://a/1", "directSubscription": false, "originalTag": "A"}); code != 400 || m["error"] != "关闭官网直连或订阅链接直连时必须选择代理出口" {
		t.Fatalf("节点分享关闭直连未选出口应 400: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/openbox/subscriptions/node-share", map[string]any{"url": "https://a/1", "directSubscription": false, "proxyOutbound": "香港组", "originalTag": "A"}); code != 200 || m["link"] == "" {
		t.Fatalf("节点分享带有效代理出口应成功: %d %v", code, m)
	}
}
