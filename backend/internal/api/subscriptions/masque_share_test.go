package subscriptions

import "testing"

func TestNodeShareMasqueRejected(t *testing.T) {
	e := newEnv(t)
	e.pages["https://mq"] = "proxies:\n" +
		"  - {name: MQ, type: masque, server: m.example.com, port: 443, private-key: cHJpdmF0ZS1rZXk=, public-key: cHVibGljLWtleQ==, ip: 10.0.0.2}\n"
	code, m := e.do("POST", "/api/openbox/subscriptions/node-share", map[string]any{
		"url": "https://mq", "originalTag": "MQ", "renameOptions": map[string]any{"enabled": false},
	})
	if code != 400 || m["error"] != "MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出" {
		t.Fatalf("%d %v", code, m)
	}
}
