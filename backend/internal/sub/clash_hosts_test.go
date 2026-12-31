package sub

import "testing"

func TestClashHostsApply(t *testing.T) {
	text := `hosts:
  example.com: 1.2.3.4
  "*.wild.test": 5.6.7.8
  "+.plus.test": 9.9.9.9
proxies:
  - name: t1
    type: trojan
    server: example.com
    port: 443
    password: x
  - name: t2
    type: trojan
    server: sub.wild.test
    port: 443
    password: x
  - name: t3
    type: trojan
    server: plus.test
    port: 443
    password: x
  - name: t4
    type: trojan
    server: a.b.plus.test
    port: 443
    password: x
  - name: t5
    type: trojan
    server: other.com
    port: 443
    password: x
`
	res, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"t1": "1.2.3.4", "t2": "5.6.7.8", "t3": "9.9.9.9", "t4": "9.9.9.9", "t5": "other.com"}
	for _, n := range res.Nodes {
		if want[n.Tag] != n.Server {
			t.Errorf("%s server=%q want %q", n.Tag, n.Server, want[n.Tag])
		}
	}
	if len(res.Nodes) != 5 {
		t.Fatalf("nodes=%d", len(res.Nodes))
	}
}
