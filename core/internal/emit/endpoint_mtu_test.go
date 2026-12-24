package emit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmitEndpointWireGuardMTU(t *testing.T) {
	node := map[string]any{
		"type": "wireguard", "tag": "W", "server": "w.example.com", "server_port": float64(51820),
		"fields": map[string]any{
			"private_key": "priv", "peer_public_key": "pub", "pre_shared_key": "psk",
			"local_address": []any{"10.0.0.2/32"}, "mtu": float64(1420),
		},
	}
	ep, err := EmitEndpoint(node)
	if err != nil {
		t.Fatal(err)
	}
	if ep["mtu"] != float64(1420) {
		t.Fatalf("mtu=%#v", ep["mtu"])
	}
	b, _ := json.Marshal(ep)
	if !strings.Contains(string(b), `"mtu":1420`) {
		t.Fatalf("endpoint=%s", b)
	}
	// 数字字符串也按 JS Number 语义转换。
	node["fields"].(map[string]any)["mtu"] = "1500"
	ep, err = EmitEndpoint(node)
	if err != nil || ep["mtu"] != float64(1500) {
		t.Fatalf("string mtu=%#v err=%v", ep["mtu"], err)
	}
	// 0 / 空值不写 mtu。
	for _, v := range []any{float64(0), "", nil} {
		node["fields"].(map[string]any)["mtu"] = v
		ep, err = EmitEndpoint(node)
		if err != nil {
			t.Fatal(err)
		}
		if _, has := ep["mtu"]; has {
			t.Fatalf("mtu=%#v 不应输出:%#v", v, ep["mtu"])
		}
	}
}
