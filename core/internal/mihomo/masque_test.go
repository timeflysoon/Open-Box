package mihomo

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMasqueProxy(t *testing.T) {
	node := `{"type":"masque","tag":"m","server":"m.example.com","server_port":443,"fields":{
	  "private_key":"priv","public_key":"pub","network":"H3","ip":"10.0.0.2","ipv6":"fd00::2","uri":"u",
	  "sni":"m.example.com:443","mtu":1400,"udp":false,"handshake_timeout":5000,"skip_cert_verify":true,
	  "name_cert_verify":"cert.example.com","congestion_controller":"bbr","cwnd":32,"bbr_profile":"standard",
	  "ip_stack":{"mode":"lite"},"remote_dns_resolve":true,"dns":["1.1.1.1"]}}`
	got, err := run(t, node)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got[0])
	want := `{"name":"m","type":"masque","server":"m.example.com","port":443,"private-key":"priv","public-key":"pub","udp":false,"network":"h3","ip":"10.0.0.2","ipv6":"fd00::2","uri":"u","sni":"m.example.com","mtu":1400,"handshake-timeout":5000,"skip-cert-verify":true,"name-cert-verify":"cert.example.com","congestion-controller":"bbr","cwnd":32,"bbr-profile":"standard","ip-stack":{"mode":"lite"},"remote-dns-resolve":true,"dns":["1.1.1.1"]}`
	if string(b) != norm(t, want) {
		t.Fatalf("got %s\nwant %s", b, want)
	}
}

func TestMasqueProxyDefaultsAndH3L4(t *testing.T) {
	// 默认 udp true；显式 false 覆盖；h3-l4-proxy 不输出 udp；<=0 的数值/仅 true 的布尔省略。
	node := `{"type":"masque","tag":"m","server":"s","server_port":443,"fields":{"private_key":"priv","public_key":"pub","network":"h3-l4-proxy","mtu":0,"handshake_timeout":0,"skip_cert_verify":false,"remote_dns_resolve":false,"cwnd":0}}`
	got, err := run(t, node)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got[0])
	want := `{"name":"m","type":"masque","server":"s","port":443,"private-key":"priv","public-key":"pub","network":"h3-l4-proxy"}`
	if string(b) != norm(t, want) {
		t.Fatalf("got %s\nwant %s", b, want)
	}

	node2 := `{"type":"masque","tag":"m","server":"s","server_port":443,"fields":{"private_key":"priv","public_key":"pub","ip":"10.0.0.2"}}`
	got, err = run(t, node2)
	if err != nil {
		t.Fatal(err)
	}
	p := got[0].(map[string]any)
	if p["udp"] != true {
		t.Fatalf("default udp=%v", p["udp"])
	}

	node3 := `{"type":"masque","tag":"m","server":"s","server_port":443,"fields":{"private_key":"priv","public_key":"pub","ip":"10.0.0.2","udp":false}}`
	got, err = run(t, node3)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].(map[string]any)["udp"] != false {
		t.Fatalf("explicit udp=%v", got[0].(map[string]any)["udp"])
	}
}

func TestMasqueMissingKeysError(t *testing.T) {
	_, err := run(t, `{"type":"masque","tag":"m","server":"s","server_port":443,"fields":{"public_key":"pub","ip":"10.0.0.2"}}`)
	if err == nil || !strings.Contains(err.Error(), "节点「m」的 MASQUE private-key/public-key 暂不支持 mihomo") {
		t.Fatalf("err=%v", err)
	}
	var args any
	if err := json.Unmarshal([]byte(`{"profile":{"routing":{}},"nodes":[{"type":"masque","tag":"m","server":"s","server_port":443,"fields":{"ip":"10.0.0.2"}}],"groups":[],"chainNodes":[],"selections":{}}`), &args); err != nil {
		t.Fatal(err)
	}
	problems := Compatibility(args)
	if len(problems) != 1 || problems[0] != "节点「m」的 MASQUE private-key/public-key 暂不支持 mihomo" {
		t.Fatalf("problems=%v", problems)
	}
}
