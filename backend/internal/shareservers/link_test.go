package shareservers

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestBuildShareLink511(t *testing.T) {
	cases := []struct {
		name string
		srv  map[string]any
		want string
	}{
		{"ss", map[string]any{"name": "HK 01", "protocol": "shadowsocks", "address": "1.2.3.4", "port": float64(8388), "method": "aes-256-gcm", "password": "pw"}, "ss://YWVzLTI1Ni1nY206cHc=@1.2.3.4:8388#HK%2001"},
		{"vless none", map[string]any{"name": "n", "protocol": "vless", "address": "a.example.com", "port": 443, "uuid": "11111111-2222-3333-4444-555555555555"}, "vless://11111111-2222-3333-4444-555555555555@a.example.com:443?encryption=none&security=none&type=tcp#n"},
		{"vless tls ipv6", map[string]any{"name": "v6", "protocol": "vless", "address": "2001:db8::1", "port": 8443, "uuid": "11111111-2222-3333-4444-555555555555", "tls": true}, "vless://11111111-2222-3333-4444-555555555555@[2001:db8::1]:8443?encryption=none&security=tls&sni=open-box.local&allowInsecure=1&type=tcp#v6"},
		{"tuic", map[string]any{"name": "t", "protocol": "tuic", "address": "t.example.com", "port": 443, "uuid": "u-1", "password": "p@1"}, "tuic://u-1:p%401@t.example.com:443?congestion_control=bbr&alpn=h3&allow_insecure=1&sni=open-box.local#t"},
		{"hysteria2 obfs", map[string]any{"name": "h", "protocol": "hysteria2", "address": "h.example.com", "port": 443, "password": "pw", "obfs": "salamander pw"}, "hysteria2://pw@h.example.com:443/?insecure=1&sni=open-box.local&obfs=salamander&obfs-password=salamander%20pw#h"},
		{"mixed no auth", map[string]any{"name": "m", "protocol": "mixed", "address": "192.168.1.5", "port": 1080}, "socks5://192.168.1.5:1080#m"},
		{"mixed auth", map[string]any{"name": "m", "protocol": "mixed", "address": "192.168.1.5", "port": 1080, "username": "u", "password": "p:w"}, "socks5://u:p%3Aw@192.168.1.5:1080#m"},
		{"缺地址", map[string]any{"name": "x", "protocol": "vless", "uuid": "u"}, ""},
		{"未知协议", map[string]any{"name": "x", "protocol": "trojan", "address": "1.2.3.4", "port": 443}, ""},
	}
	for _, c := range cases {
		if got := BuildShareLink(c.srv); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestConnectionHash(t *testing.T) {
	srv := map[string]any{"name": "a", "protocol": "mixed", "address": "192.168.1.5", "port": 1080}
	link := "socks5://192.168.1.5:1080"
	sum := sha256.Sum256([]byte(link))
	if got := ConnectionHash(srv); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash=%s", got)
	}
	// 改名字不影响连接哈希
	srv2 := map[string]any{"name": "b", "protocol": "mixed", "address": "192.168.1.5", "port": 1080}
	if ConnectionHash(srv) != ConnectionHash(srv2) {
		t.Fatal("改名不应改变连接哈希")
	}
}
