package subshare

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestPublicClashMasqueExport(t *testing.T) {
	n := sub.Node{Tag: "M", Type: "masque", Server: "m.example.com", ServerPort: 443, Fields: map[string]any{
		"private_key": "priv", "public_key": "pub", "network": "h3-l4proxy", "ip": "10.0.0.2", "ipv6": "fd00::2",
		"uri": "u", "sni": "m.example.com:443", "mtu": 1400, "udp": false, "handshake_timeout": 0,
		"skip_cert_verify": false, "name_cert_verify": "cert.example.com", "congestion_controller": "bbr",
		"cwnd": 32, "bbr_profile": "standard", "ip_stack": map[string]any{"mode": "auto"},
		"remote_dns_resolve": false, "dns": []any{"1.1.1.1"},
	}}
	p := clashProxy(n)
	checks := map[string]any{
		"name": "M", "type": "masque", "server": "m.example.com", "port": 443,
		"private-key": "priv", "public-key": "pub", "network": "h3-l4proxy", "ip": "10.0.0.2", "ipv6": "fd00::2",
		"uri": "u", "sni": "m.example.com", "mtu": 1400, "handshake-timeout": 0,
		"skip-cert-verify": false, "congestion-controller": "bbr", "cwnd": 32, "bbr-profile": "standard",
		"remote-dns-resolve": false,
	}
	for k, want := range checks {
		if p[k] != want {
			t.Errorf("%s = %#v, want %#v (proxy=%#v)", k, p[k], want, p)
		}
	}
	if _, ok := p["udp"]; ok {
		t.Errorf("h3-l4proxy should omit udp: %#v", p)
	}
	if _, ok := p["name-cert-verify"]; ok {
		t.Errorf("526 ToClashProxy only exports bool name_cert_verify; string should be omitted: %#v", p)
	}
	if list, ok := p["dns"].([]string); !ok || len(list) != 1 || list[0] != "1.1.1.1" {
		t.Errorf("dns=%#v", p["dns"])
	}
	cl, err := buildClash([]sub.Node{n})
	if err != nil || !strings.Contains(string(cl), "type: masque") || !strings.Contains(string(cl), "private-key: priv") || !strings.Contains(string(cl), "ip-stack:") {
		t.Fatalf("clash=%s err=%v", cl, err)
	}

	plain := n
	plain.Fields = map[string]any{"private_key": "priv", "public_key": "pub", "udp": true}
	if p := clashProxy(plain); p["udp"] != true {
		t.Fatalf("default network should export udp: %#v", p)
	}
}

func TestPublicSingBoxSkipsMasque(t *testing.T) {
	nodes := []sub.Node{
		{Tag: "M", Type: "masque", Server: "m.example.com", ServerPort: 443, Fields: map[string]any{"private_key": "priv", "public_key": "pub", "ip": "10.0.0.2"}},
		{Tag: "T", Type: "trojan", Server: "t.example.com", ServerPort: 443, Fields: map[string]any{"password": "pw"}},
	}
	b, err := buildSingBox(nodes)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := doc["outbounds"].([]any)
	if len(out) != 1 || out[0].(map[string]any)["tag"] != "T" {
		t.Fatalf("sing-box should skip masque: %s", b)
	}
}
