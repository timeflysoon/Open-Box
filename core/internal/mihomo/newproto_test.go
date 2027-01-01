package mihomo

import (
	"encoding/json"
	"testing"
)

func TestNewProtocolProxies(t *testing.T) {
	cases := []struct{ name, node, want string }{
		{"vless-xhttp", `{"type":"vless","tag":"x","server":"x.example.com","server_port":443,"fields":{"uuid":"11111111-1111-1111-1111-111111111111","tls":{"enabled":true,"server_name":"x.example.com"},"transport":{"type":"xhttp","options":{"download-settings":{"path":"/d","port":8443,"skip-cert-verify":true,"tls":true},"headers":{"X-A":"a"},"host":"h.example.com","max-receive-buffer-per-stream":4096,"mode":"auto","path":"/x","reuse-settings":{"max-concurrency":"2"},"x-padding-bytes":"100"}}}}`,
			`{"name":"x","type":"vless","server":"x.example.com","port":443,"uuid":"11111111-1111-1111-1111-111111111111","udp":true,"tls":true,"servername":"x.example.com","skip-cert-verify":true,"network":"xhttp","xhttp-opts":{"download-settings":{"path":"/d","port":8443,"skip-cert-verify":true,"tls":true},"headers":{"X-A":"a"},"host":"h.example.com","max-receive-buffer-per-stream":4096,"mode":"auto","path":"/x","reuse-settings":{"max-concurrency":"2"},"x-padding-bytes":"100"}}`},
		{"naive", `{"type":"naive","tag":"n","server":"n.example.com","server_port":443,"fields":{"username":"u","password":"p","protocol":"https","sni":"sni.example.com","insecure_concurrency":3,"idle_timeout":30,"tunnel_timeout":60,"extra_headers":"X-A: b","udp":true,"udp_over_tcp":true,"udp_over_tcp_version":2,"ech_opts":{"enabled":true,"query_server_name":"q.example"}}}`,
			`{"name":"n","type":"naive","server":"n.example.com","port":443,"username":"u","password":"p","protocol":"https","sni":"sni.example.com","insecure-concurrency":3,"idle-timeout":30,"tunnel-timeout":60,"extra-headers":"X-A: b","udp":true,"udp-over-tcp":true,"udp-over-tcp-version":2,"ech-opts":{"enable":true,"query-server-name":"q.example"}}`},
		{"sudoku", `{"type":"sudoku","tag":"s","server":"s.example.com","server_port":8443,"fields":{"key":"abc","padding_rate":0.25,"aead_method":"chacha20-poly1305","table_type":"prefer_ascii","enable_pure_downlink":true,"http_mask":true,"http_mask_mode":"legacy","http_mask_tls":true,"http_mask_host":"h.example.com","path_root":"/x","multiplex":"auto","httpmask":{"disable":false,"host":"h.example.com","tls":true},"udp_mode":"force","conns":2,"server_key":"sk"}}`,
			`{"name":"s","type":"sudoku","server":"s.example.com","port":8443,"key":"abc","padding-rate":0.25,"aead-method":"chacha20-poly1305","table-type":"prefer_ascii","enable-pure-downlink":true,"http-mask":true,"http-mask-mode":"legacy","http-mask-tls":true,"http-mask-host":"h.example.com","path-root":"/x","multiplex":"auto","httpmask":{"disable":false,"host":"h.example.com","tls":true},"udp-mode":"force","conns":2,"server-key":"sk"}`},
		{"mieru", `{"type":"mieru","tag":"m","server":"m.example.com","server_port":9000,"fields":{"transport":"TCP","username":"mu","password":"mp","multiplexing":"MULTIPLEXING_HIGH","handshake_mode":"HANDSHAKE_NO_WAIT","udp":true}}`,
			`{"name":"m","type":"mieru","server":"m.example.com","port":9000,"transport":"TCP","username":"mu","password":"mp","multiplexing":"MULTIPLEXING_HIGH","handshake-mode":"HANDSHAKE_NO_WAIT","udp":true}`},
		{"mieru-range", `{"type":"mieru","tag":"m","server":"m.example.com","server_port":1000,"fields":{"transport":"TCP","username":"mu","password":"mp","port_range":"1000-2000"}}`,
			`{"name":"m","type":"mieru","server":"m.example.com","transport":"TCP","username":"mu","password":"mp","port-range":"1000-2000"}`},
	}
	for _, c := range cases {
		got, err := run(t, c.node)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		b, _ := json.Marshal(got[0])
		if string(b) != norm(t, c.want) {
			t.Fatalf("%s:\ngot  %s\nwant %s", c.name, b, c.want)
		}
	}
}
