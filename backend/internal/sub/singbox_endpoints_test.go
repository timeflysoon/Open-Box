package sub

import "testing"

// 对应 511:endpoints 里的 wireguard 也采成节点,但顶层必须带 outbounds 数组;
// 只有 endpoints、没有 outbounds 的配置按无法识别处理。
func TestSingBoxWireGuardEndpoints(t *testing.T) {
	if _, err := Parse([]byte(`{"endpoints":[{"type":"wireguard","tag":"WG","peers":[{"address":"wg.com","port":51820,"public_key":"PUB="}]}]}`)); err != ErrUnrecognized {
		t.Fatalf("endpoints-only err=%v", err)
	}
	cfg := `{"outbounds":[],"endpoints":[{"type":"wireguard","tag":"WG","address":["10.0.0.2/32"],
	  "private_key":"PRIV=","mtu":1420,"peers":[{"address":"wg.com","port":51820,"public_key":"PUB=","pre_shared_key":"PSK="}]},
	  {"type":"wireguard","tag":"bad","peers":[{"port":0}]}]}`
	res, err := Parse([]byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if res.Format != FormatSingBox || len(res.Nodes) != 1 || len(res.Skipped) != 1 {
		t.Fatalf("nodes=%+v skipped=%+v", res.Nodes, res.Skipped)
	}
	n := res.Nodes[0]
	if n.Tag != "WG" || n.OriginalTag != "WG" || n.Type != "wireguard" || n.Server != "wg.com" || n.ServerPort != 51820 {
		t.Fatalf("%+v", n)
	}
	if n.Fields["private_key"] != "PRIV=" || n.Fields["peer_public_key"] != "PUB=" || n.Fields["pre_shared_key"] != "PSK=" || n.Fields["mtu"] != float64(1420) {
		t.Fatalf("fields=%+v", n.Fields)
	}
	if a, ok := n.Fields["local_address"].([]any); !ok || len(a) != 1 || a[0] != "10.0.0.2/32" {
		t.Fatalf("local_address=%+v", n.Fields["local_address"])
	}
	if res.Skipped[0].Name != "bad" || res.Skipped[0].Type != "wireguard" || res.Skipped[0].Reason != ReasonInvalid {
		t.Fatalf("skipped=%+v", res.Skipped[0])
	}
}

func TestSingBoxEndpointsWithOutbounds(t *testing.T) {
	cfg := `{"outbounds":[{"type":"shadowsocks","tag":"SS","server":"1.1.1.1","server_port":8388,"method":"aes-256-gcm","password":"p"}],
	  "endpoints":[{"type":"wireguard","tag":"WG","address":["10.0.0.2/32"],"private_key":"K","peers":[{"address":"wg.com","port":51820,"public_key":"P"}]}]}`
	res, err := Parse([]byte(cfg))
	if err != nil || len(res.Nodes) != 2 {
		t.Fatalf("%+v err=%v", res, err)
	}
	if res.Nodes[0].Tag != "SS" || res.Nodes[1].Tag != "WG" {
		t.Fatalf("顺序/内容不对:%+v", res.Nodes)
	}
}
