package nodeidentity

import (
	"reflect"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestStripOneDedupeSuffixAndRoot(t *testing.T) {
	cases := []struct {
		in   string
		out  string
		ok   bool
		root string
	}{
		{"香港-01", "香港-01", false, "香港-01"},
		{"香港-01-2", "香港-01", true, "香港-01"},
		{"香港-01-10", "香港-01", true, "香港-01"},
		{"香港-01-2-3", "香港-01-2", true, "香港-01"},
		{"香港-01-1", "香港-01-1", false, "香港-01-1"},
		{"香港-01-02", "香港-01-02", false, "香港-01-02"},
		{"香港-01-0", "香港-01-0", false, "香港-01-0"},
		{"香港-01-x", "香港-01-x", false, "香港-01-x"},
		{"-2", "-2", false, "-2"},
	}
	for _, c := range cases {
		got, ok := StripOneDedupeSuffix(c.in)
		if got != c.out || ok != c.ok {
			t.Errorf("StripOneDedupeSuffix(%q) = %q,%v; want %q,%v", c.in, got, ok, c.out, c.ok)
		}
		if r := DedupeTagRoot(c.in); r != c.root {
			t.Errorf("DedupeTagRoot(%q) = %q, want %q", c.in, r, c.root)
		}
	}
}

func TestMatchesAutoRenameBase(t *testing.T) {
	cases := []struct {
		tag, base string
		want      bool
	}{
		{"香港-01", "香港-{seq}", true},
		{"香港-123", "香港-{seq}", true},
		{"香港-01-2", "香港-{seq}", true},
		{"香港-01-2-3", "香港-{seq}", true},
		{"香港-01-1", "香港-{seq}", false}, // -1 不是去重后缀(从 2 起)
		{"香港--2", "香港-{seq}", false},
		{"香港-01X", "香港-{seq}", false},
		{"香港-", "香港-{seq}", false},
		{"香港-01", "香港-{seq}-v6", false},
		{"香港-01-v6", "香港-{seq}-v6", true},
		{"HK-01", "香港-{seq}", false},
		{"香港-01", "香港", false}, // 没有 {seq} 占位
		{"机场 | 香港-01", "机场 | 香港-{seq}", true},
	}
	for _, c := range cases {
		if got := MatchesAutoRenameBase(c.tag, c.base); got != c.want {
			t.Errorf("MatchesAutoRenameBase(%q,%q)=%v want %v", c.tag, c.base, got, c.want)
		}
	}
}

func TestFingerprintStableAcrossMetadataAndCredentials(t *testing.T) {
	fields := func(uuid, method string) map[string]any {
		return map[string]any{
			"uuid":    uuid,
			"method":  method,
			"tls":     map[string]any{"enabled": true, "server_name": "Example.COM"},
			"network": "ws",
		}
	}
	a := sub.Node{Tag: "香港-01", OriginalTag: "HK 1", Type: "vless", Server: "Example.COM.", ServerPort: 443,
		Fields: fields("uuid-1", "aes-256-gcm"), RegionCode: "HK", RegionName: "香港",
		SubscriptionID: "s1", AutoRenameBase: "香港-{seq}"}
	b := a
	b.Tag, b.OriginalTag, b.RegionCode, b.RegionName, b.SubscriptionID, b.AutoRenameBase = "新名字-9", "HK 9", "US", "美国", "s2", ""
	rate := int64(2)
	b.Rate = &rate
	b.Fields = fields("uuid-2", "aes-256-gcm") // 客户端口令变化不影响物理身份
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatalf("改名/凭据变化不该改变连接指纹: %s vs %s", Fingerprint(a), Fingerprint(b))
	}
	// 规范化:类型/主机大小写与尾点、端口数字类型不影响指纹。
	c := a
	c.Type, c.Server = "VLESS", "example.com"
	c.Fields = fields("uuid-1", "aes-256-gcm")
	if Fingerprint(a) != Fingerprint(c) {
		t.Fatalf("类型/主机规范化后应同指纹: %s vs %s", Fingerprint(a), Fingerprint(c))
	}
	// 连接结构变化必须换指纹。
	for name, mutate := range map[string]func(*sub.Node){
		"服务器":  func(n *sub.Node) { n.Server = "other.example.com" },
		"端口":   func(n *sub.Node) { n.ServerPort = 8443 },
		"类型":   func(n *sub.Node) { n.Type = "trojan" },
		"加密方法": func(n *sub.Node) { n.Fields["method"] = "chacha20-ietf-poly1305" },
		"TLS SNI": func(n *sub.Node) {
			n.Fields = fields("uuid-1", "aes-256-gcm")
			n.Fields["tls"] = map[string]any{"enabled": true, "server_name": "other.example.com"}
		},
	} {
		x := a
		x.Fields = fields("uuid-1", "aes-256-gcm")
		mutate(&x)
		if Fingerprint(a) == Fingerprint(x) {
			t.Errorf("%s 变化应改变指纹", name)
		}
	}
}

func oldNode(tag, orig, base, server string, subID string) sub.Node {
	return sub.Node{Tag: tag, OriginalTag: orig, AutoRenameBase: base, SubscriptionID: subID,
		Type: "trojan", Server: server, ServerPort: 443, Fields: map[string]any{"password": "x"}}
}

func TestRenamesSequenceDriftAddNode(t *testing.T) {
	base := "香港-{seq}"
	old := []sub.Node{
		oldNode("香港-01", "HK1", base, "10.0.0.1", "s1"),
		oldNode("香港-02", "HK2", base, "10.0.0.2", "s1"),
	}
	next := []sub.Node{
		oldNode("香港-01", "HK0", base, "10.0.0.0", "s1"), // 新节点占走 01
		oldNode("香港-02", "HK1", base, "10.0.0.1", "s1"),
		oldNode("香港-03", "HK2", base, "10.0.0.2", "s1"),
	}
	want := map[string]string{"香港-01": "香港-02", "香港-02": "香港-03"}
	if got := Renames(old, next); !reflect.DeepEqual(got, want) {
		t.Fatalf("增节点序号漂移映射 = %v,期望 %v", got, want)
	}
}

func TestRenamesDuplicateFingerprintReorderedByOriginalTag(t *testing.T) {
	base := "香港-{seq}"
	// 两台连接结构相同(同指纹)的节点,provider 调换顺序导致自动序号互换。
	old := []sub.Node{
		oldNode("香港-01", "HK1", base, "10.0.0.1", "s1"),
		oldNode("香港-02", "HK2", base, "10.0.0.1", "s1"),
	}
	next := []sub.Node{
		oldNode("香港-01", "HK2", base, "10.0.0.1", "s1"),
		oldNode("香港-02", "HK1", base, "10.0.0.1", "s1"),
	}
	want := map[string]string{"香港-01": "香港-02", "香港-02": "香港-01"}
	if got := Renames(old, next); !reflect.DeepEqual(got, want) {
		t.Fatalf("同指纹重排应按 originalTag 配对: %v,期望 %v", got, want)
	}
}

func TestRenamesDoesNotMismatchManualOverride(t *testing.T) {
	// 同指纹重复项:手工改名节点(autoRenameBase 空)与自动编号节点互换位置。
	// 旧手工「香港-01」必须跟到新手工「香港-01-2」,不能被新自动「香港-01」抢走。
	old := []sub.Node{
		oldNode("香港-01", "M", "", "10.0.0.1", "s1"),
		oldNode("香港-01-2", "A", "香港-{seq}", "10.0.0.1", "s1"),
	}
	next := []sub.Node{
		oldNode("香港-01", "A", "香港-{seq}", "10.0.0.1", "s1"),
		oldNode("香港-01-2", "M", "", "10.0.0.1", "s1"),
	}
	want := map[string]string{"香港-01": "香港-01-2", "香港-01-2": "香港-01"}
	if got := Renames(old, next); !reflect.DeepEqual(got, want) {
		t.Fatalf("手工改名节点被误配: %v,期望 %v", got, want)
	}

	// 旧手工节点消失、新自动节点恰好顶替同名:原始名不同且一个手工一个自动,不能配对。
	old2 := []sub.Node{oldNode("我的节点", "M", "", "10.0.0.1", "s1")}
	next2 := []sub.Node{oldNode("我的节点", "A", "我的节点{seq}", "10.0.0.1", "s1")}
	if got := Renames(old2, next2); len(got) != 0 {
		t.Fatalf("手工改名节点不该被新自动节点误配: %v", got)
	}
}

func TestRenamesSubscriptionsAndStableNames(t *testing.T) {
	old := []sub.Node{
		oldNode("香港-01", "HK1", "香港-{seq}", "10.0.0.1", "s1"),
		oldNode("香港-01", "OTHER", "", "10.0.0.1", "s2"), // 另一个订阅同 tag,不串桶
	}
	next := []sub.Node{
		oldNode("香港-02", "HK1", "香港-{seq}", "10.0.0.1", "s1"),
		oldNode("香港-01", "OTHER", "", "10.0.0.1", "s2"),
	}
	want := map[string]string{"香港-01": "香港-02"}
	if got := Renames(old, next); !reflect.DeepEqual(got, want) {
		t.Fatalf("跨订阅同 tag 不应串用: %v,期望 %v", got, want)
	}
}

func TestRenamesKeepsDedupeSuffixMapping(t *testing.T) {
	base := "香港-{seq}"
	old := []sub.Node{
		oldNode("香港-01", "HK1", base, "10.0.0.1", "s1"),
		oldNode("香港-01-2", "HK1", base, "10.0.0.1", "s1"),
	}
	next := []sub.Node{
		oldNode("香港-02", "HK1", base, "10.0.0.1", "s1"),
		oldNode("香港-02-2", "HK1", base, "10.0.0.1", "s1"),
	}
	got := Renames(old, next)
	if len(got) != 2 || got["香港-01"] != "香港-02" || got["香港-01-2"] != "香港-02-2" {
		t.Fatalf("去重后缀漂移映射不对: %v", got)
	}
}
