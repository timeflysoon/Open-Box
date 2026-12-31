package sub

import "testing"

func TestWireGuardShareAdvancedParameters(t *testing.T) {
	n := mustOne(t, "wireguard://priv@wg.example.com:51820?public_key=pub&address=10.0.0.2/32&reserved=1,2,3&persistent-keepalive=25&workers=4#WG")
	f := n.Fields
	if got := f["reserved"]; len(got.([]int)) != 3 || got.([]int)[2] != 3 {
		t.Fatalf("reserved=%#v", got)
	}
	if f["persistent_keepalive_interval"] != 25 || f["workers"] != 4 {
		t.Fatalf("advanced fields=%#v", f)
	}
	// 非法 reserved / keepalive 不生成会被内核拒绝的字段。
	bad := mustOne(t, "wireguard://priv@wg.example.com:51820?public_key=pub&reserved=1,2&persistent-keepalive=0")
	if _, ok := bad.Fields["reserved"]; ok {
		t.Fatal("invalid reserved preserved")
	}
	if _, ok := bad.Fields["persistent_keepalive_interval"]; ok {
		t.Fatal("zero keepalive preserved")
	}
}

func TestClashWireGuardAdvancedParameters(t *testing.T) {
	doc := `proxies:
  - name: WG-AM
    type: wireguard
    server: wg.example.com
    port: 51820
    private-key: priv
    public-key: pub
    ip: 10.0.0.2
    reserved: [1, 2, 3]
    persistent-keepalive: 25
    workers: 4
    allowed-ips: [0.0.0.0/0]
    amnezia-wg-option:
      jc: 4
      jmin: 40
      jmax: 70
      s1: 10
      h1: 1234
      i1: pad
`
	res, err := Parse([]byte(doc))
	if err != nil || len(res.Nodes) != 1 {
		t.Fatalf("Parse: nodes=%d skipped=%+v err=%v", len(res.Nodes), res.Skipped, err)
	}
	f := res.Nodes[0].Fields
	if f["persistent_keepalive_interval"] != 25 || f["workers"] != 4 {
		t.Fatalf("fields=%#v", f)
	}
	if r, ok := f["reserved"].([]int); !ok || len(r) != 3 || r[1] != 2 {
		t.Fatalf("reserved=%#v", f["reserved"])
	}
	if a, ok := f["amnezia"].(map[string]any); !ok || a["h1"] != 1234 || a["i1"] != "pad" {
		t.Fatalf("amnezia=%#v", f["amnezia"])
	}
}
