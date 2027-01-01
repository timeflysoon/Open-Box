package subshare

import (
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
	"gopkg.in/yaml.v3"
)

func TestBuildClashNewProtocols(t *testing.T) {
	y := `proxies:
  - name: N1
    type: naive
    server: n.example.com
    port: 443
    username: u
    password: p
    protocol: https
    idle-timeout: 30
    ech-opts: {enable: true, query-server-name: q.example}
  - name: M1
    type: mieru
    server: m.example.com
    port-range: 1000-2000
    transport: TCP
    username: mu
    password: mp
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
      max-receive-buffer-per-stream: "4096"
      download-settings: {path: /d, port: 8443, tls: true}
  - name: S1
    type: sudoku
    server: s.example.com
    port: 8443
    key: abc
    httpmask: {disable: false, host: h.example.com, tls: true}
`
	res, err := sub.Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	cl, err := buildClash(res.Nodes)
	if err != nil {
		t.Fatal(err)
	}
	text := string(cl)
	for _, want := range []string{
		"type: naive",
		"enable: true",
		"query-server-name: q.example",
		"type: mieru",
		"port-range: 1000-2000",
		"type: vless",
		"network: xhttp",
		"xhttp-opts:",
		"max-receive-buffer-per-stream: 4096",
		"skip-cert-verify: true",
		"port: 8443",
		"type: sudoku",
		"httpmask:",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("clash output missing %q:\n%s", want, text)
		}
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(cl, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Proxies) != 4 {
		t.Fatalf("proxies=%d", len(doc.Proxies))
	}
	if _, has := doc.Proxies[1]["port"]; has {
		t.Fatalf("mieru port should be omitted with port-range: %v", doc.Proxies[1])
	}
}
