package sub

import (
	"reflect"
	"testing"
)

// 511:URL 只取 proxy-server-nameserver;有它时 default-nameserver 作为 bootstrap 候选,nameserver 不读。
func TestClashDNSHints(t *testing.T) {
	text := `mixed-port: 7890
dns:
  enable: true
  proxy-server-nameserver:
    - https://doh.pub/dns-query
  default-nameserver:
    - 223.5.5.5
    - 119.29.29.29
  nameserver:
    - https://dns.alidns.com/dns-query
    - 223.5.5.5
rules:
  - MATCH,DIRECT
proxies:
  - name: a
    type: ss
    server: 1.2.3.4
    port: 443
    cipher: aes-128-gcm
    password: x
`
	got := clashDNSHints(text)
	want := []string{"https://doh.pub/dns-query", "223.5.5.5", "119.29.29.29"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("clashDNSHints = %v, want %v", got, want)
	}
}

// 只有 nameserver 或 default-nameserver 时不算(511);没有 dns 段也是空。
func TestClashDNSHintsFallbackAndMissing(t *testing.T) {
	only := "dns:\n  nameserver: 1.1.1.1\nproxies:\n  - name: a\n"
	if got := clashDNSHints(only); len(got) != 0 {
		t.Fatalf("只有 nameserver 应为空: got %v", got)
	}
	onlyDefault := "dns:\n  default-nameserver: [1.1.1.1]\nproxies:\n  - name: a\n"
	if got := clashDNSHints(onlyDefault); len(got) != 0 {
		t.Fatalf("只有 default-nameserver 应为空: got %v", got)
	}
	none := "proxies:\n  - name: a\n    type: ss\n"
	if got := clashDNSHints(none); len(got) != 0 {
		t.Fatalf("没有 dns 段应该空,got %v", got)
	}
}

// sing-box 两种写法都认,带 detour 的排前面。
func TestSingboxDNSHints(t *testing.T) {
	top := map[string]any{
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"tag": "local", "address": "223.5.5.5"},
				map[string]any{"tag": "remote", "address": "https://1.1.1.1/dns-query", "detour": "proxy"},
				map[string]any{"tag": "new", "type": "tls", "server": "8.8.8.8", "server_port": float64(853)},
				map[string]any{"tag": "skipme", "type": "dhcp"},
			},
		},
	}
	got := singboxDNSHints(top)
	// detour 的那条排最前,其余按 servers 里的顺序
	want := []string{"https://1.1.1.1/dns-query", "223.5.5.5", "tls://8.8.8.8:853"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("singboxDNSHints = %v, want %v", got, want)
	}
}

// 1.12 起 type:"https" + server (+ path) 的写法要拼成 DoH 地址。
func TestSingboxDNSHintsHTTPStyle(t *testing.T) {
	top := map[string]any{
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"tag": "a", "type": "https", "server": "dns.google", "server_port": float64(443), "path": "/dns-query"},
			},
		},
	}
	got := singboxDNSHints(top)
	want := []string{"https://dns.google:443/dns-query"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// 端到端:Clash 原文解析出来的 DNSHints 会挂到 Result 上(链接订阅没有)。
func TestParseCarriesDNSHints(t *testing.T) {
	clash := "dns:\n  proxy-server-nameserver:\n    - https://doh.pub/dns-query\nproxies:\n  - name: a\n    type: ss\n    server: 1.2.3.4\n    port: 443\n    cipher: aes-128-gcm\n    password: x\n"
	res, err := Parse([]byte(clash))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.DNSHints) != 1 || res.DNSHints[0] != "https://doh.pub/dns-query" {
		t.Fatalf("DNSHints = %v", res.DNSHints)
	}

	links := "ss://YWVzLTEyOC1nY206cGFzcw==@1.2.3.4:443#a\n"
	res2, err := Parse([]byte(links))
	if err != nil {
		t.Fatalf("Parse links: %v", err)
	}
	if len(res2.DNSHints) != 0 {
		t.Fatalf("链接订阅不该有 DNSHints: %v", res2.DNSHints)
	}
}
