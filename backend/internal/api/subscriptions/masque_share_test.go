package subscriptions

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"testing"
)

func TestNodeShareMasqueRejected(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, _ := x509.MarshalECPrivateKey(key)
	pubDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	priv := base64.StdEncoding.EncodeToString(privDER)
	pub := base64.StdEncoding.EncodeToString(pubDER)
	e := newEnv(t)
	e.pages["https://mq"] = fmt.Sprintf("proxies:\n  - {name: MQ, type: masque, server: m.example.com, port: 443, private-key: %s, public-key: %s, ip: 10.0.0.2}\n", priv, pub)
	code, m := e.do("POST", "/api/openbox/subscriptions/node-share", map[string]any{
		"url": "https://mq", "originalTag": "MQ", "renameOptions": map[string]any{"enabled": false},
	})
	if code != 400 || m["error"] != "MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出" {
		t.Fatalf("%d %v", code, m)
	}
}
