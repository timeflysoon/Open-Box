package subshare

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func strPtr(s string) *string { return &s }

func TestPublicServeBase64AndSingBox(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{Store: st, NewToken: func() string { return "0123456789abcdef0123456789abcdef0123456789abcdef" }}
	name, ids := "s", []string{"sub1"}
	sh, err := svc.Create(context.Background(), Input{Name: &name, Host: strPtr("h"), SubscriptionIDs: &ids})
	if err != nil {
		t.Fatal(err)
	}
	p := &Public{
		Shares: svc,
		Nodes: func(ctx context.Context, ids []string) ([]sub.Node, *sub.Usage, error) {
			return []sub.Node{{
				Tag: "n1", Type: "shadowsocks", Server: "1.2.3.4", ServerPort: 8388,
				Fields: map[string]any{"method": "aes-128-gcm", "password": "pw"},
			}}, nil, nil
		},
	}
	res, err := p.Serve(context.Background(), sh.Token, "base64", "10.0.0.1")
	if err != nil || len(res.Body) == 0 {
		t.Fatalf("%v %v", res, err)
	}
	res2, err := p.Serve(context.Background(), sh.Token, "singbox", "10.0.0.1")
	if err != nil || res2.ContentType == "" {
		t.Fatal(err)
	}
	if _, err := p.Serve(context.Background(), "bad-token-bad-token-bad-token-bad", "base64", "10.0.0.1"); err != ErrPublicNotFound {
		t.Fatalf("%v", err)
	}
}

func TestPublicSingBoxWireguardMTU(t *testing.T) {
	nodes := []sub.Node{{Tag: "WG", Type: "wireguard", Server: "wg.example.com", ServerPort: 51820, Fields: map[string]any{
		"private_key": "PRIV", "peer_public_key": "PUB", "pre_shared_key": "PSK",
		"local_address": []any{"10.0.0.2"}, "mtu": 1420,
	}}}
	sb, err := buildSingBox(nodes)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(sb, &doc); err != nil {
		t.Fatal(err)
	}
	ep := doc["endpoints"].([]any)[0].(map[string]any)
	if ep["mtu"] != float64(1420) {
		t.Fatalf("mtu=%#v body=%s", ep["mtu"], sb)
	}
	peer := ep["peers"].([]any)[0].(map[string]any)
	if peer["pre_shared_key"] != "PSK" {
		t.Fatalf("peer=%+v", peer)
	}
	nodes[0].Fields["mtu"] = 0
	sb, err = buildSingBox(nodes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sb), `"mtu"`) {
		t.Fatalf("mtu=0 不应输出:%s", sb)
	}
}

func TestPublicShareEmitAndNoETag(t *testing.T) {
	sh := Share{ID: "s1", Token: "0123456789abcdef0123456789abcdef0123456789abcdef", Enabled: true, SubscriptionIDs: []string{"sub1"}}
	p := &Public{
		Shares: &Service{Store: nil},
		Nodes: func(ctx context.Context, ids []string) ([]sub.Node, *sub.Usage, error) {
			return []sub.Node{{Tag: "n1", Type: "anytls", Server: "a.example.com", ServerPort: 443, Fields: map[string]any{"password": "pw", "tls": map[string]any{"enabled": true, "server_name": "sni.example.com"}}}}, nil, nil
		},
	}
	// bypass Shares lookup: test format builders directly.
	nodes := []sub.Node{{Tag: "n1", Type: "anytls", Server: "a.example.com", ServerPort: 443, Fields: map[string]any{"password": "pw", "tls": map[string]any{"enabled": true, "server_name": "sni.example.com"}}}}
	cl, err := buildClash(nodes)
	if err != nil || !strings.Contains(string(cl), "sni: sni.example.com") || !strings.Contains(string(cl), "skip-cert-verify: true") {
		t.Fatalf("clash=%s err=%v", cl, err)
	}
	sb, err := buildSingBox(nodes)
	if err != nil || !strings.Contains(string(sb), `"insecure": true`) {
		t.Fatalf("singbox=%s err=%v", sb, err)
	}
	b64, err := buildBase64(nodes)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := base64.StdEncoding.DecodeString(string(b64))
	if err != nil || string(dec) != string(sb) {
		t.Fatalf("base64 decode mismatch")
	}
	res := Result{Body: []byte("x"), ContentType: "text/plain; charset=utf-8"}
	rr := httptest.NewRecorder()
	WriteHTTP(rr, httptest.NewRequest("GET", "/sub/t", nil), res)
	if rr.Header().Get("ETag") != "" || rr.Header().Get("Subscription-Userinfo") != "" || rr.Code != 200 {
		t.Fatalf("headers=%v code=%d", rr.Header(), rr.Code)
	}
	_ = sh
	_ = p
}
