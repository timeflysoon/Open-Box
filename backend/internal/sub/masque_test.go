package sub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const masqueBase = "proxies:\n  - name: Good\n    type: trojan\n    server: good.example.com\n    port: 443\n    password: pw\n"

func masqueTestKeys(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(privDER), base64.StdEncoding.EncodeToString(pubDER)
}

func TestClashMasqueParse(t *testing.T) {
	priv, pub := masqueTestKeys(t)
	yaml := masqueBase + fmt.Sprintf(`  - name: MQ
    type: masque
    server: mq.example.com
    port: 443
    private-key: %s
    public-key: %s
    network: " H3-L4PROXY "
    ip: 10.0.0.2/32
    ipv6: fd00::2
    uri: https://example.com
    sni: mq.example.com
    mtu: 1400
    udp: false
    handshake-timeout: 5000
    skip-cert-verify: true
    name-cert-verify: cert.example.com
    congestion-controller: bbr
    cwnd: 32
    bbr-profile: standard
    ip-stack:
      Mode: Auto
      dns_servers: [1.1.1.1]
      nested: {Proxy_Mode: true}
    remote-dns-resolve: true
    dns: [1.1.1.1, " 8.8.8.8 "]
`, priv, pub)
	res, err := Parse([]byte(yaml))
	if err != nil || len(res.Nodes) != 2 {
		t.Fatalf("nodes=%+v skipped=%+v err=%v", res.Nodes, res.Skipped, err)
	}
	n := clashByName(t, res, "MQ")
	if n.Type != "masque" || n.Server != "mq.example.com" || n.ServerPort != 443 {
		t.Fatalf("node=%+v", n)
	}
	f := n.Fields
	if f["private_key"] != priv || f["public_key"] != pub || f["network"] != "h3-l4proxy" ||
		f["ip"] != "10.0.0.2/32" || f["ipv6"] != "fd00::2" || f["uri"] != "https://example.com" || f["sni"] != "mq.example.com" ||
		f["mtu"] != 1400 || f["udp"] != false || f["handshake_timeout"] != 5000 || f["skip_cert_verify"] != true ||
		f["name_cert_verify"] != "cert.example.com" || f["congestion_controller"] != "bbr" || f["cwnd"] != 32 ||
		f["bbr_profile"] != "standard" || f["remote_dns_resolve"] != true {
		t.Fatalf("fields=%#v", f)
	}
	wantStack := map[string]any{"mode": "Auto", "dns_servers": []any{"1.1.1.1"}, "nested": map[string]any{"proxy_mode": true}}
	if !reflect.DeepEqual(f["ip_stack"], wantStack) {
		t.Fatalf("ip_stack=%#v want %#v", f["ip_stack"], wantStack)
	}
	if !reflect.DeepEqual(f["dns"], []any{"1.1.1.1", "8.8.8.8"}) {
		t.Fatalf("dns=%#v", f["dns"])
	}
}

func TestClashMasqueAliasesAndH3L4(t *testing.T) {
	priv, pub := masqueTestKeys(t)
	yaml := masqueBase + fmt.Sprintf(`  - name: MQ2
    type: masque
    server: mq2.example.com
    port: "443"
    private-key: " %s "
    public-key: %s
    network: H3-L4PROXY
    ip_stack: {Mode: auto, dns_servers: [" 1.1.1.1 "]}
    handshake_timeout: 0
    skip_cert_verify: false
    name_cert_verify: cert2.example.com
    congestion_controller: cubic
    bbr_profile: " "
    remote_dns_resolve: false
    dns: 9.9.9.9
`, priv, pub)
	res, err := Parse([]byte(yaml))
	if err != nil || len(res.Nodes) != 2 {
		t.Fatalf("nodes=%+v skipped=%+v err=%v", res.Nodes, res.Skipped, err)
	}
	f := clashByName(t, res, "MQ2").Fields
	wantStack := map[string]any{"mode": "auto", "dns_servers": []any{"1.1.1.1"}}
	if f["network"] != "h3-l4proxy" || !reflect.DeepEqual(f["ip_stack"], wantStack) || f["handshake_timeout"] != 0 ||
		f["skip_cert_verify"] != false || f["remote_dns_resolve"] != false || !reflect.DeepEqual(f["dns"], []any{"9.9.9.9"}) {
		t.Fatalf("fields=%#v", f)
	}
	if _, ok := f["bbr_profile"]; ok {
		t.Fatalf("empty bbr_profile should be omitted: %#v", f)
	}
}

func TestClashMasqueInvalid(t *testing.T) {
	priv, pub := masqueTestKeys(t)
	valid := fmt.Sprintf(`  - name: Bad
    type: masque
    server: mq.example.com
    port: 443
    private-key: %s
    public-key: %s
    ip: 10.0.0.2
`, priv, pub)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing-private", strings.Replace(valid, "    private-key: "+priv+"\n", "", 1), "masque requires valid base64 private-key"},
		{"bad-private", strings.Replace(valid, priv, "abc", 1), "masque requires valid base64 private-key"},
		{"missing-public", strings.Replace(valid, "    public-key: "+pub+"\n", "", 1), "masque requires valid base64 public-key"},
		{"bad-public", strings.Replace(valid, pub, "!!!!", 1), "masque requires valid base64 public-key"},
		{"bad-port", strings.Replace(valid, "port: 443", "port: 70000", 1), "invalid masque port"},
		{"frac-port", strings.Replace(valid, "port: 443", `port: "443.5"`, 1), "invalid masque port"},
		{"bad-network", strings.Replace(valid, "    ip: 10.0.0.2\n", "    network: h2\n    ip: 10.0.0.2\n", 1), "invalid masque network"},
		{"network-h3", strings.Replace(valid, "    ip: 10.0.0.2\n", "    network: h3\n    ip: 10.0.0.2\n", 1), "invalid masque network"},
		{"network-legacy", strings.Replace(valid, "    ip: 10.0.0.2\n", "    network: h3-l4-proxy\n    ip: 10.0.0.2\n", 1), "invalid masque network"},
		{"bad-ip", strings.Replace(valid, "ip: 10.0.0.2", "ip: fd00::1", 1), "invalid masque ip"},
		{"bad-ipv6", strings.Replace(valid, "ip: 10.0.0.2", "ipv6: 10.0.0.2", 1), "invalid masque ipv6"},
		{"need-ip", strings.Replace(valid, "    ip: 10.0.0.2\n", "", 1), "masque requires ip or ipv6"},
		{"mtu-zero", valid + "    mtu: 0\n", "invalid masque mtu"},
		{"mtu-text", valid + "    mtu: abc\n", "invalid masque mtu"},
		{"udp-bad", valid + "    udp: maybe\n", "invalid masque udp"},
		{"handshake-neg", valid + "    handshake-timeout: -1\n", "invalid masque handshake-timeout"},
		{"skip-bad", valid + "    skip-cert-verify: maybe\n", "invalid masque skip-cert-verify"},
		{"cwnd-neg", valid + "    cwnd: -1\n", "invalid masque cwnd"},
		{"ipstack-key", valid + "    ip-stack: {bad.key: x}\n", "invalid masque ip-stack"},
		{"ipstack-proto", valid + "    ip-stack: {__proto__: x}\n", "invalid masque ip-stack"},
		{"ipstack-list", valid + "    ip-stack: [a, b]\n", "invalid masque ip-stack"},
		{"ipstack-bool", valid + "    ip-stack: true\n", "invalid masque ip-stack"},
		{"remote-bad", valid + "    remote-dns-resolve: maybe\n", "invalid masque remote-dns-resolve"},
		{"dns-num", valid + "    dns: 123\n", "invalid masque dns"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := Parse([]byte(masqueBase + c.body))
			if err != nil || len(res.Nodes) != 1 || len(res.Skipped) != 1 || res.Skipped[0].Reason != ReasonInvalid || res.Skipped[0].Detail != c.want {
				t.Fatalf("nodes=%+v skipped=%+v err=%v", res.Nodes, res.Skipped, err)
			}
		})
	}
}

func TestClashMasqueRuntimeValidation(t *testing.T) {
	priv, pub := masqueTestKeys(t)
	valid := fmt.Sprintf(`  - name: Bad
    type: masque
    server: mq.example.com
    port: 443
    private-key: %s
    public-key: %s
    ip: 10.0.0.2
`, priv, pub)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"ipstack-string", valid + "    ip-stack: \"mode=auto\"\n", `level=error msg="proxy 0: 'ip-stack' expected a map, got 'string'"`},
		{"ipstack-lite", valid + "    ip-stack: {mode: LITE}\n", `level=error msg="proxy 0: invalid IP stack mode \"lite\"; expected auto, gvisor, or mips"`},
		{"ipstack-mode-bool", valid + "    ip-stack: {mode: true}\n", `level=error msg="proxy 0: 'ip-stack.mode' expected type 'string', got unconvertible type 'bool'"`},
		{"bad-private-der", strings.Replace(valid, priv, "cHJpdmF0ZS1rZXk=", 1), `level=error msg="proxy 0: failed to parse private key: x509:`},
		{"bad-public-der", strings.Replace(valid, pub, "cHVibGljLWtleQ==", 1), `level=error msg="proxy 0: failed to parse public key:`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := Parse([]byte(masqueBase + c.body))
			if err != nil || len(res.Nodes) != 1 || len(res.Skipped) != 1 || res.Skipped[0].Reason != ReasonInvalid {
				t.Fatalf("nodes=%+v skipped=%+v err=%v", res.Nodes, res.Skipped, err)
			}
			d := res.Skipped[0].Detail
			if !strings.HasPrefix(d, `time="`) || !strings.Contains(d, c.want) {
				t.Fatalf("detail=%q want contains %q", d, c.want)
			}
		})
	}
	// 有效 P-256 密钥、ip-stack 的合法 mode 与大小写/空白归一化通过。
	ok := masqueBase + fmt.Sprintf(`  - name: OK
    type: masque
    server: mq.example.com
    port: 443
    private-key: %s
    public-key: %s
    network: " H3-L4PROXY "
    ip-stack: {Mode: " AUTO "}
`, priv, pub)
	res, err := Parse([]byte(ok))
	if err != nil || len(res.Nodes) != 2 || len(res.Skipped) != 0 {
		t.Fatalf("nodes=%+v skipped=%+v err=%v", res.Nodes, res.Skipped, err)
	}
}

func TestMasqueNoShareLink(t *testing.T) {
	_, err := EncodeLink(Node{Tag: "M", Type: "masque", Server: "m.example.com", ServerPort: 443, Fields: map[string]any{}})
	var nl *ErrNoShareLink
	if !errors.As(err, &nl) || nl.Reason != "MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出" {
		t.Fatalf("err=%v", err)
	}
}

func TestIsMihomoOnlyNode(t *testing.T) {
	for _, typ := range []string{"snell", "mieru", "masque", "naive", "sudoku"} {
		if !IsMihomoOnlyNode(Node{Type: typ}) {
			t.Errorf("%s should be Mihomo-only", typ)
		}
	}
	if !IsMihomoOnlyNode(Node{Type: "vless", Fields: map[string]any{"encryption": "mlkem768x25519plus"}}) {
		t.Error("vless encryption should be Mihomo-only")
	}
	if !IsMihomoOnlyNode(Node{Type: "vless", Fields: map[string]any{"transport": map[string]any{"type": "xhttp"}}}) {
		t.Error("vless xhttp should be Mihomo-only")
	}
	if IsMihomoOnlyNode(Node{Type: "vless", Fields: map[string]any{"encryption": "none"}}) {
		t.Error("vless encryption none is not Mihomo-only")
	}
	if !IsMihomoOnlyNode(Node{Type: "anytls", Fields: map[string]any{"shadow_tls_opts": map[string]any{"version": 3}}}) {
		t.Error("anytls shadow_tls_opts should be Mihomo-only")
	}
	if IsMihomoOnlyNode(Node{Type: "trojan"}) {
		t.Error("trojan is not Mihomo-only")
	}
}
