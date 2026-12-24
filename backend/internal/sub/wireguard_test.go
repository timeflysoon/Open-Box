package sub

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

func TestWireguardShareLinkParse(t *testing.T) {
	n := mustOne(t, "wireguard://priv@wg.example.com:51820?publickey=PUB&address=10.0.0.2/32,fd00::2/128&presharedkey=PSK&mtu=1420#N")
	if n.Type != "wireguard" || n.Server != "wg.example.com" || n.ServerPort != 51820 || n.Tag != "N" || n.OriginalTag != "N" {
		t.Fatalf("node=%+v", n)
	}
	if n.Fields["private_key"] != "priv" || n.Fields["peer_public_key"] != "PUB" || n.Fields["pre_shared_key"] != "PSK" || n.Fields["mtu"] != 1420 {
		t.Fatalf("fields=%+v", n.Fields)
	}
	if !reflect.DeepEqual(n.Fields["local_address"], []any{"10.0.0.2/32", "fd00::2/128"}) {
		t.Fatalf("local_address=%+v", n.Fields["local_address"])
	}

	// wg:// 别名、大小写不敏感 query、IPv6 主机、私钥里的原始 / 与 %2B、+ 解码成空格后还原。
	n = mustOne(t, "WG://ab/cd%2Be%3D@[2001:db8::1]:51820?PublicKey=AAA+BBB&IP=10.0.0.2&MTU=1420&Pre-Shared-Key=AA+BB&remarks=R")
	if n.Type != "wireguard" || n.Server != "2001:db8::1" || n.ServerPort != 51820 || n.Tag != "R" {
		t.Fatalf("node=%+v", n)
	}
	if n.Fields["private_key"] != "ab/cd+e=" || n.Fields["peer_public_key"] != "AAA+BBB" || n.Fields["pre_shared_key"] != "AA+BB" || n.Fields["mtu"] != 1420 {
		t.Fatalf("fields=%+v", n.Fields)
	}

	// 多别名顺序、逗号拆分与去重保序。
	n = mustOne(t, "wg://priv@host:51820?publickey=PUB&address=10.0.0.2/32,10.0.0.2/32&ip=fd00::2&ipv6=fd00::2,192.168.1.1")
	if !reflect.DeepEqual(n.Fields["local_address"], []any{"10.0.0.2/32", "fd00::2", "192.168.1.1"}) {
		t.Fatalf("local_address=%+v", n.Fields["local_address"])
	}

	// 允许空 local_address;非法 mtu 忽略。
	n = mustOne(t, "wg://priv@host:51820?publickey=PUB&mtu=0")
	if a, ok := n.Fields["local_address"].([]any); !ok || len(a) != 0 {
		t.Fatalf("local_address=%#v", n.Fields["local_address"])
	}
	if _, has := n.Fields["mtu"]; has {
		t.Fatalf("mtu=0 不应写入:%+v", n.Fields)
	}
	for _, mtu := range []string{"abc", "-1", "1420.5"} {
		n = mustOne(t, "wg://priv@host:51820?publickey=PUB&mtu="+mtu)
		if _, has := n.Fields["mtu"]; has {
			t.Fatalf("mtu=%s 不应写入:%+v", mtu, n.Fields)
		}
	}

	// tag 回退:fragment > remarks > remark > server:port。
	n = mustOne(t, "wg://priv@host:51820?publickey=PUB&remarks=R&remark=M#F")
	if n.Tag != "F" {
		t.Fatalf("fragment tag=%q", n.Tag)
	}
	n = mustOne(t, "wg://priv@host:51820?publickey=PUB&remark=M")
	if n.Tag != "M" {
		t.Fatalf("remark tag=%q", n.Tag)
	}
	n = mustOne(t, "wg://priv@host:51820?publickey=PUB")
	if n.Tag != "host:51820" {
		t.Fatalf("fallback tag=%q", n.Tag)
	}
}

func TestWireguardShareLinkInvalid(t *testing.T) {
	for _, line := range []string{
		"wireguard://@host:51820?publickey=PUB",
		"wg://priv@host:51820",
		"wg://priv@host?publickey=PUB",
		"wg://priv@host:0?publickey=PUB",
		"wg://priv@host:65536?publickey=PUB",
		"wg://priv@:51820?publickey=PUB",
		"wg://priv@host:51820?publickey=PUB&address=not-an-ip",
		"wg://priv@host:51820?publickey=PUB&address=10.0.0.1/33",
	} {
		res, err := Parse([]byte(line))
		if err != nil || len(res.Nodes) != 0 || len(res.Skipped) != 1 {
			t.Errorf("%s → %+v err=%v", line, res, err)
			continue
		}
		if res.Skipped[0].Reason != ReasonInvalid || res.Skipped[0].Type != "wireguard" {
			t.Errorf("%s skipped=%+v", line, res.Skipped[0])
		}
	}
}

func TestWireguardShareLinkBase64(t *testing.T) {
	lines := "wg://priv@host:51820?publickey=PUB&mtu=1420#W\n"
	res, err := Parse([]byte(base64.StdEncoding.EncodeToString([]byte(lines))))
	if err != nil || res.Format != FormatBase64 || len(res.Nodes) != 1 {
		t.Fatalf("%+v err=%v", res, err)
	}
	if res.Nodes[0].Tag != "W" || res.Nodes[0].Fields["mtu"] != 1420 {
		t.Fatalf("node=%+v", res.Nodes[0])
	}
}

func TestWireguardEncodeMTUAndPSK(t *testing.T) {
	key := "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE="
	key2 := "YmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmI="
	n := Node{Tag: "N", Type: "wireguard", Server: "wg.com", ServerPort: 51820, Fields: map[string]any{
		"private_key":     key,
		"peer_public_key": key2,
		"local_address":   []any{"10.0.0.2/32", "fd00::2/128"},
		"pre_shared_key":  "PSK",
		"mtu":             1420,
	}}
	link, err := EncodeLink(n)
	if err != nil {
		t.Fatal(err)
	}
	want := "wireguard://" + key + "@wg.com:51820?address=10.0.0.2%2F32%2Cfd00%3A%3A2%2F128&mtu=1420&presharedkey=PSK&publickey=YmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmI%3D#N"
	if link != want {
		t.Fatalf("link=%q\nwant=%q", link, want)
	}
	back := mustOne(t, link)
	if !reflect.DeepEqual(back.Fields, n.Fields) {
		t.Fatalf("fields differ\n got  %#v\n want %#v", back.Fields, n.Fields)
	}
	if !strings.HasPrefix(link, "wireguard://") {
		t.Fatalf("scheme=%q", link)
	}
}
