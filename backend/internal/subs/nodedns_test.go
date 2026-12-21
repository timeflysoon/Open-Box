package subs

import (
	"encoding/json"
	"reflect"
	"testing"
)

// 纯 IP 补成 udp://ip:53;DoH 的 host 就是 IP 时原样保留。
func TestDetectNodeDNSSimple(t *testing.T) {
	got := DetectNodeDNS([]string{"223.5.5.5"})
	want := map[string]any{"url": "udp://223.5.5.5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	got = DetectNodeDNS([]string{"https://1.1.1.1/dns-query"})
	want = map[string]any{"url": "https://1.1.1.1/dns-query"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// DoH 的 host 是域名时必须配上 bootstrap,否则 validateNodeDNS 存不下。
func TestDetectNodeDNSUsesBootstrap(t *testing.T) {
	got := DetectNodeDNS([]string{"https://doh.pub/dns-query", "223.5.5.5", "119.29.29.29"})
	want := map[string]any{"url": "https://doh.pub/dns-query", "bootstrap": "223.5.5.5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// 只有域名 DoH、没有可用 IP:511 回退默认 bootstrap 223.5.5.5
	got = DetectNodeDNS([]string{"https://doh.pub/dns-query"})
	want = map[string]any{"url": "https://doh.pub/dns-query", "bootstrap": "223.5.5.5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("没有 bootstrap 应该回退默认, got %v want %v", got, want)
	}
}

// 本机 / 链路本地 / localhost / 单段名字过滤;511 允许私网地址。
func TestDetectNodeDNSRejectsUnusable(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "::1", "169.254.1.1", "0.0.0.0", "224.0.0.1", "localhost", "dnsmasq", "http://1.1.1.1/dns-query"} {
		if got := DetectNodeDNS([]string{h}); got != nil {
			t.Errorf("%s 应该被过滤, got %v", h, got)
		}
	}
	for _, h := range []string{"192.168.1.1", "10.0.0.1", "fd00::1"} {
		if got := DetectNodeDNS([]string{h}); got == nil {
			t.Errorf("%s 511 应该接受, got nil", h)
		}
	}
}

// mihomo 的策略后缀(#proxy / #h3)要剥掉;tcp / udp 只认 IP。
func TestDetectNodeDNSNormalizes(t *testing.T) {
	got := DetectNodeDNS([]string{"https://dns.google/dns-query#proxy", "1.1.1.1"})
	want := map[string]any{"url": "https://dns.google/dns-query", "bootstrap": "1.1.1.1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	got = DetectNodeDNS([]string{"udp://223.5.5.5", "tls://8.8.8.8:853"})
	want = map[string]any{"url": "udp://223.5.5.5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := DetectNodeDNS([]string{"https://1.1.1.1:443/dns-query"}); !reflect.DeepEqual(got, map[string]any{"url": "https://1.1.1.1/dns-query"}) {
		t.Fatalf("默认端口应去掉: %v", got)
	}
	if got := DetectNodeDNS([]string{"tls://8.8.8.8:853"}); !reflect.DeepEqual(got, map[string]any{"url": "tls://8.8.8.8"}) {
		t.Fatalf("tls 853 应去掉: %v", got)
	}
}

// 挑出来的值必须过得了 validateNodeDNS,否则预填等于给用户埋一个保存不了的坑。
func TestDetectNodeDNSPassesValidation(t *testing.T) {
	cases := [][]string{
		{"223.5.5.5"},
		{"https://1.1.1.1/dns-query"},
		{"https://doh.pub/dns-query", "223.5.5.5"},
		{"tls://8.8.8.8", "1.1.1.1"},
		{"udp://223.5.5.5:53"},
	}
	for _, hints := range cases {
		got := DetectNodeDNS(hints)
		if got == nil {
			t.Fatalf("%v 应该能挑出值", hints)
		}
		if err := validateNodeDNS(got); err != nil {
			t.Errorf("%v -> %v 过不了校验: %v", hints, got, err)
		}
	}
}

// nodeDNSManualAfterSet 对齐 511:nodeDnsAuto=true 为自动(manual=false),false/不带且有值为手填(manual=true),
// 不带且 nodeDns=null(清空)保持原 manual 值。
func TestNodeDNSManualAfterSet(t *testing.T) {
	yes := true
	no := false
	val := map[string]any{"url": "https://1.1.1.1/dns-query"}
	cases := []struct {
		in      Input
		current bool
		want    bool
	}{
		{Input{NodeDNS: val, NodeDNSAuto: &yes}, false, false},
		{Input{NodeDNS: val, NodeDNSAuto: &no}, false, true},
		{Input{NodeDNS: val}, false, true},
		{Input{NodeDNS: nil, NodeDNSAuto: &yes}, true, false},
		{Input{NodeDNS: nil}, true, true},
		{Input{NodeDNS: nil}, false, false},
	}
	for i, c := range cases {
		if got := nodeDNSManualAfterSet(c.in, c.current); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

// 旧 main 落盘的 nodeDnsAuto 要迁移成 511 的 nodeDnsManual;新 JSON 不输出 nodeDnsAuto/kernelStale/空字段。
func TestRecordLegacyNodeDNSAutoUnmarshal(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"旧手填", `{"nodeDns":{"url":"https://1.1.1.1/dns-query"},"nodeDnsAuto":false}`, true},
		{"旧自动", `{"nodeDns":{"url":"https://1.1.1.1/dns-query"},"nodeDnsAuto":true}`, false},
		{"旧无 DNS", `{"nodeDns":null,"nodeDnsAuto":false}`, false},
		{"已有 manual", `{"nodeDns":{"url":"https://1.1.1.1/dns-query"},"nodeDnsManual":true}`, true},
		{"无标记有值", `{"nodeDns":{"url":"https://1.1.1.1/dns-query"}}`, false},
	}
	for _, c := range cases {
		var r Record
		if err := json.Unmarshal([]byte(c.raw), &r); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if r.NodeDNSManual != c.want {
			t.Errorf("%s: NodeDNSManual=%v want %v", c.name, r.NodeDNSManual, c.want)
		}
		if c.want && len(r.NodeDNS) == 0 {
			t.Errorf("%s: nodeDns 丢了: %#v", c.name, r.NodeDNS)
		}
	}
	b, err := json.Marshal(Record{ID: "x", NodeDNSManual: false, KernelStale: 3})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"nodeDns", "nodeDnsManual", "nodeDnsAuto", "kernelStale"} {
		if _, has := m[k]; has {
			t.Errorf("新序列化不应输出 %s: %s", k, b)
		}
	}
	b2, _ := json.Marshal(Record{ID: "x", NodeDNSManual: true, NodeDNS: map[string]any{"url": "https://1.1.1.1/dns-query"}})
	var m2 map[string]any
	_ = json.Unmarshal(b2, &m2)
	if m2["nodeDnsManual"] != true || m2["nodeDns"] == nil {
		t.Errorf("手填应输出 nodeDnsManual/nodeDns: %s", b2)
	}
}
