package profile

import (
	"context"
	"strings"
	"testing"
)

// 511 实测(.5)的终端分流 / 链式代理校验增量:
//   - clientRoutes[].dns requires a fixed outbound:bypass / admit 条目填了 dns.url 就拒;
//     dns 是空对象 / null / 没填 url 视同没配;dns 值本身的校验(如 bootstrap 缺 url)先报。
//   - chainProxies[].name 不能为 .、.. 或包含 /(文案与节点组 / 站点集一致)。

func TestClientRouteDNS511RequiresFixedOutbound(t *testing.T) {
	bad := []struct{ body, want string }{
		{`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"bypass":true,"dns":{"url":"https://223.5.5.5/dns-query"}}]}`,
			"clientRoutes[].dns requires a fixed outbound"},
		{`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"admit":true,"dns":{"url":"https://223.5.5.5/dns-query"}}]}`,
			"clientRoutes[].dns requires a fixed outbound"},
		// dns 值校验先于「固定出口」检查(511 实测 bootstrap 缺 url 时报的是 nodeDns)
		{`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"bypass":true,"dns":{"bootstrap":"223.5.5.5"}}]}`,
			"clientRoutes[].dns: nodeDns.url is required when bootstrap is set"},
		{`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"dns":{"url":"https://223.5.5.5/dns-query"}}]}`,
			"clientRoutes[].outbound must be a non-empty string"},
		{`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"bypass":true,"dns":{"url":"http://x"}}]}`,
			"clientRoutes[].dns: nodeDns.url must be an https:// DoH address"},
	}
	for _, c := range bad {
		svc, _ := newSvc(t, nil)
		if _, err := svc.Patch(context.Background(), j(t, c.body)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n应是 %q,得到 %v", c.body, c.want, err)
		}
	}
	// 空对象 / null / 固定出口 + dns 都能存(511 实测 200)。
	ok := []string{
		`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"bypass":true,"dns":{}}]}`,
		`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"bypass":true,"dns":null}]}`,
		`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"admit":true,"dns":{}}]}`,
		`{"clientRoutes":[{"id":"r1","name":"T","match":"ip","sources":["192.168.1.10"],"outbound":"direct","dns":{"url":"https://223.5.5.5/dns-query"}}]}`,
	}
	for _, body := range ok {
		svc, _ := newSvc(t, nil)
		if _, err := svc.Patch(context.Background(), j(t, body)); err != nil {
			t.Errorf("%s\n应能保存,得到 %v", body, err)
		}
	}
}

func TestChainProxyName511InvalidNames(t *testing.T) {
	chain := func(name string) string {
		return `{"chainProxies":[{"id":"c1","enabled":true,"name":` + name + `,"link":"trojan://pw@example.com:443","upstream":"所有-自动"}]}`
	}
	for _, c := range []struct{ name, want string }{
		{`"."`, `链式代理名称「.」不能为 .、.. 或包含 /`},
		{`".."`, `链式代理名称「..」不能为 .、.. 或包含 /`},
		{`"a/b"`, `链式代理名称「a/b」不能为 .、.. 或包含 /`},
	} {
		svc, _ := newSvc(t, nil)
		if _, err := svc.Patch(context.Background(), j(t, chain(c.name))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("name=%s 应是 %q,得到 %v", c.name, c.want, err)
		}
	}
	// 含 - 和 . 的普通名字照常能存。
	svc, _ := newSvc(t, nil)
	if _, err := svc.Patch(context.Background(), j(t, chain(`"住宅.A-1"`))); err != nil {
		t.Fatalf("合法名字应能存: %v", err)
	}
}
