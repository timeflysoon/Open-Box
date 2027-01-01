package sub

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func normJSON(t *testing.T, s string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("bad json %q: %v", s, err)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestNewProtocolClashParseAndEncode(t *testing.T) {
	y := `proxies:
  - name: N1
    type: naive
    server: n.example.com
    port: 443
    username: "u@x"
    password: "p:w"
    protocol: https
    sni: sni.example.com
    insecure-concurrency: 3
    idle-timeout: 30
    tunnel-timeout: 60
    extra-headers: "X-A: b"
    udp: true
    udp-over-tcp: true
    udp-over-tcp-version: 2
    ech-opts: {enable: true, query-server-name: q.example}
  - name: S1
    type: sudoku
    server: s.example.com
    port: 8443
    key: abc
    aead-method: chacha20-poly1305
    padding-rate: 0.25
    table-type: prefer_ascii
    enable-pure-downlink: true
    http-mask: true
    http-mask-mode: legacy
    http-mask-tls: true
    http-mask-host: h.example.com
    path-root: /x
    multiplex: auto
    http-mask-multiplex: "false"
    httpmask: {disable: false, tls: true, host: h.example.com}
    server-key: sk
    udp-mode: force
    conns: 2
  - name: M1
    type: mieru
    server: m.example.com
    port-range: 1000-2000
    transport: tcp
    username: mu
    password: mp
    multiplexing: MULTIPLEXING_HIGH
    handshake-mode: HANDSHAKE_NO_WAIT
    udp: true
  - name: X1
    type: vless
    server: x.example.com
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    tls: true
    servername: x.example.com
    network: xhttp
    xhttp-opts:
      path: /x
      host: h.example.com
      mode: auto
      headers: {X-A: a}
      x-padding-bytes: "100"
      reuse-settings: {max-concurrency: "2"}
      max-receive-buffer-per-stream: "4096"
      download-settings: {path: /d, port: 8443, tls: true}
`
	res, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Nodes) != 4 || len(res.Skipped) != 0 {
		t.Fatalf("nodes=%d skipped=%+v", len(res.Nodes), res.Skipped)
	}
	wantFields := []string{
		`{"ech_opts":{"enabled":true,"query_server_name":"q.example"},"extra_headers":"X-A: b","idle_timeout":30,"insecure_concurrency":3,"password":"p:w","protocol":"https","sni":"sni.example.com","tunnel_timeout":60,"udp":true,"udp_over_tcp":true,"udp_over_tcp_version":2,"username":"u@x"}`,
		`{"aead_method":"chacha20-poly1305","conns":2,"enable_pure_downlink":true,"http_mask":true,"http_mask_host":"h.example.com","http_mask_mode":"legacy","http_mask_multiplex":"false","http_mask_tls":true,"httpmask":{"disable":false,"host":"h.example.com","tls":true},"key":"abc","multiplex":"auto","padding_rate":0.25,"path_root":"/x","server_key":"sk","table_type":"prefer_ascii","udp_mode":"force"}`,
		`{"handshake_mode":"HANDSHAKE_NO_WAIT","multiplexing":"MULTIPLEXING_HIGH","password":"mp","port_range":"1000-2000","transport":"TCP","udp":true,"username":"mu"}`,
		`{"tls":{"enabled":true,"server_name":"x.example.com"},"transport":{"options":{"download-settings":{"path":"/d","port":8443,"skip-cert-verify":true,"tls":true},"headers":{"X-A":"a"},"host":"h.example.com","max-receive-buffer-per-stream":4096,"mode":"auto","path":"/x","reuse-settings":{"max-concurrency":"2"},"x-padding-bytes":"100"},"type":"xhttp"},"uuid":"11111111-1111-1111-1111-111111111111"}`,
	}
	for i, want := range wantFields {
		b, _ := json.Marshal(res.Nodes[i].Fields)
		if string(b) != normJSON(t, want) {
			t.Fatalf("node %d fields:\ngot  %s\nwant %s", i, b, want)
		}
	}
	if res.Nodes[2].ServerPort != 1000 {
		t.Fatalf("mieru server port=%d", res.Nodes[2].ServerPort)
	}
	// 分享链接(与 530 实测形状一致)
	wantLinks := []string{
		"naive+https://u%40x:p%3Aw@n.example.com:443?extra-headers=X-A%3A+b&idle-timeout=30&insecure-concurrency=3&sni=sni.example.com&tunnel-timeout=60&udp=true&udp-over-tcp=true&udp-over-tcp-version=2#N1",
		"",
		"mierus://mu:mp@m.example.com?handshake-mode=HANDSHAKE_NO_WAIT&multiplexing=MULTIPLEXING_HIGH&port=1000-2000&profile=M1&protocol=TCP#M1",
		"",
	}
	for i, want := range wantLinks {
		got, err := EncodeLink(res.Nodes[i])
		if i == 1 {
			if err == nil || !strings.Contains(err.Error(), "Sudoku 协议暂无通用分享链接格式") {
				t.Fatalf("sudoku link err=%v", err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("link %d: %v", i, err)
		}
		if want != "" && got != want {
			t.Fatalf("link %d:\ngot  %s\nwant %s", i, got, want)
		}
	}
	if got, err := EncodeLink(res.Nodes[3]); err != nil {
		t.Fatal(err)
	} else {
		u, err := url.Parse(got)
		if err != nil {
			t.Fatal(err)
		}
		if u.Scheme != "vless" || u.Query().Get("type") != "xhttp" || u.Query().Get("mode") != "auto" || !strings.HasPrefix(u.Query().Get("extra"), "{") {
			t.Fatalf("vless xhttp link=%s", got)
		}
	}
}

func TestNewProtocolClashErrors(t *testing.T) {
	valid := "  - {name: V, type: naive, server: v.example.com, port: 443, username: u, password: p, protocol: https}\n"
	cases := []struct{ name, node, want string }{
		{"naive port", "{name: N, type: naive, server: n, port: 99999, username: u, password: p}", "invalid naive port"},
		{"naive protocol", "{name: N, type: naive, server: n, port: 443, username: u, password: p, protocol: ftp}", "invalid naive protocol"},
		{"naive idle", "{name: N, type: naive, server: n, port: 443, username: u, password: p, idle-timeout: 30s}", "invalid naive idle-timeout"},
		{"naive ech", "{name: N, type: naive, server: n, port: 443, username: u, password: p, protocol: http, ech-opts: {enable: true}}", "naive ECH requires https or quic"},
		{"sudoku key", "{name: S, type: sudoku, server: s, port: 443}", "sudoku requires key"},
		{"sudoku server-key", "{name: S, type: sudoku, server: s, port: 443, key: abc, udp-mode: on}", "sudoku udp-mode and conns require server-key"},
		{"sudoku httpmask mode", "{name: S, type: sudoku, server: s, port: 443, key: abc, server-key: sk, httpmask: {mode: x}}", "sudoku v2 httpmask does not support mode, path-root, or multiplex"},
		{"sudoku force tls", "{name: S, type: sudoku, server: s, port: 443, key: abc, server-key: sk, udp-mode: force, httpmask: {host: h}}", "sudoku v2 udp-mode force with httpmask requires tls"},
		{"mieru transport", "{name: M, type: mieru, server: m, port: 1, username: u, password: p, transport: SCTP}", "mieru transport must be TCP or UDP"},
		{"mieru auth", "{name: M, type: mieru, server: m, port: 1, transport: TCP}", "mieru requires username and password"},
		{"mieru both", "{name: M, type: mieru, server: m, port: 1, port-range: 1000-2000, username: u, password: p, transport: TCP}", "mieru port and port-range cannot both be set"},
		{"mieru range", "{name: M, type: mieru, server: m, port-range: abc, username: u, password: p, transport: TCP}", "invalid mieru port-range"},
		{"xhttp max buffer", "{name: X, type: vless, server: x, port: 443, uuid: 11111111-1111-1111-1111-111111111111, network: xhttp, xhttp-opts: {max-receive-buffer-per-stream: -1}}", "invalid xhttp max-receive-buffer-per-stream"},
	}
	for _, c := range cases {
		res, err := Parse([]byte("proxies:\n" + valid + "  - " + c.node + "\n"))
		if err != nil {
			t.Fatalf("%s: unexpected parse error %v", c.name, err)
		}
		if len(res.Skipped) != 1 {
			t.Fatalf("%s: skipped=%+v", c.name, res.Skipped)
		}
		if res.Skipped[0].Detail != c.want {
			t.Fatalf("%s: got %q want %q", c.name, res.Skipped[0].Detail, c.want)
		}
	}
}

func TestNewProtocolLinkParse(t *testing.T) {
	extra := `{"downloadSettings":{"address":"d.example.com","port":8443,"security":"tls","tlsSettings":{"allow-insecure":true,"server-name":"d.example.com"},"xhttpSettings":{"path":"/d","host":"dh.example.com","headers":{"D-A":"b"},"mode":"packet-up","maxReceiveBufferPerStream":2048,"xmux":{"maxConcurrency":2}}},"headers":{"X-H":"v"},"uplinkHTTPMethod":"PUT","xPaddingBytes":"64","xmux":{"cMaxReuseTimes":"7","maxConcurrency":"4"}}`
	u := "vless://11111111-1111-1111-1111-111111111111@x.example.com:443?encryption=none&security=tls&sni=x.example.com&type=xhttp&host=h.example.com&path=%2Fx&mode=auto&extra=" + url.QueryEscape(extra) + "#X1"
	res, err := Parse([]byte(u))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Nodes) != 1 {
		t.Fatalf("nodes=%d skipped=%+v", len(res.Nodes), res.Skipped)
	}
	b, _ := json.Marshal(res.Nodes[0].Fields["transport"])
	want := `{"options":{"download-settings":{"headers":{"D-A":"b"},"host":"dh.example.com","max-receive-buffer-per-stream":2048,"mode":"packet-up","path":"/d","port":8443,"reality-opts":{},"reuse-settings":{"max-concurrency":2},"server":"d.example.com","servername":"d.example.com","skip-cert-verify":true,"tls":true},"headers":{"X-H":"v"},"host":"h.example.com","mode":"auto","path":"/x","reuse-settings":{"c-max-reuse-times":"7","max-concurrency":"4"},"uplink-http-method":"PUT","x-padding-bytes":"64"},"type":"xhttp"}`
	if string(b) != normJSON(t, want) {
		t.Fatalf("transport:\ngot  %s\nwant %s", b, want)
	}
	// xhttp 的 headers.Host 不参与缺省 SNI
	u2 := "vless://11111111-1111-1111-1111-111111111111@x.example.com:443?encryption=none&security=tls&type=xhttp&path=%2Fx&extra=" + url.QueryEscape(`{"headers":{"Host":"hh.example.com"}}`) + "#X1"
	res, err = Parse([]byte(u2))
	if err != nil {
		t.Fatal(err)
	}
	tls := res.Nodes[0].Fields["tls"].(map[string]any)
	if tls["server_name"] != "x.example.com" {
		t.Fatalf("xhttp tls server_name=%v", tls["server_name"])
	}
	// 非法 extra
	if _, err := parseVLESS("vless://11111111-1111-1111-1111-111111111111@x.example.com:443?type=xhttp&extra=%7Bbad#X"); err == nil || !strings.Contains(err.Error(), "invalid XHTTP extra") {
		t.Fatalf("bad extra err=%v", err)
	}
	// naive + mieru 链接
	for _, link := range []string{
		"naive+https://u:p@n.example.com:443?extra-headers=X-A%3A+b&idle-timeout=30&sni=n.example.com&udp=true#N",
		"mierus://u:p@m.example.com?handshake-mode=HANDSHAKE_NO_WAIT&multiplexing=MULTIPLEXING_HIGH&port=1000-2000&protocol=TCP#M",
	} {
		res, err := Parse([]byte(link))
		if err != nil || len(res.Nodes) != 1 {
			t.Fatalf("parse %s: %v %+v", link, err, res)
		}
	}
}
