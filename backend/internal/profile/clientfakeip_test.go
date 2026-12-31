package profile

import (
	"strings"
	"testing"
)

func TestClientFakeIPRangeValidation(t *testing.T) {
	ok := []string{"", "198.20.0.0/16", "8.8.8.0/24", " 198.20.0.0/16 ", "10.1.0.0/16", "100.64.0.0/16", "172.16.0.0/16", "192.168.0.0/16"}
	for _, v := range ok {
		if err := Check(map[string]any{"clientFakeIpRange": v}); err != nil {
			t.Errorf("clientFakeIpRange %q 应合法: %v", v, err)
		}
	}
	bad := map[string]string{
		"198.20.0.0/14":  "掩码范围",
		"198.20.0.0/25":  "掩码范围",
		"bad":            "掩码范围",
		"198.18.0.0/16":  "路由器网段",
		"198.19.0.0/16":  "保留或内部网段",
		"127.0.0.0/16":   "保留或内部网段",
		"169.254.0.0/16": "保留或内部网段",
		"224.0.0.0/16":   "保留或内部网段",
		"240.1.0.0/16":   "保留或内部网段",
	}
	for v, want := range bad {
		err := Check(map[string]any{"clientFakeIpRange": v})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("clientFakeIpRange %q 应报含 %q 的错，得到 %v", v, want, err)
		}
	}
	if err := Check(map[string]any{"clientFakeIpRange": 123}); err == nil || err.Error() != "clientFakeIpRange must be a string" {
		t.Errorf("非字符串应报类型错，得到 %v", err)
	}
	if got := EffectiveClientFakeIPRange(map[string]any{}); got != DefaultClientFakeIPv4 {
		t.Errorf("缺省客户端 FakeIP = %q", got)
	}
	if got := EffectiveClientFakeIPRange(map[string]any{"clientFakeIpRange": "198.20.0.0/16"}); got != "198.20.0.0/16" {
		t.Errorf("显式客户端 FakeIP = %q", got)
	}
	for in, want := range map[string]string{
		" 198.20.1.2/16 ": "198.20.0.0/16",
		"   ":             "",
		"bad":             "bad",
	} {
		if got := normalizeClientFakeIPRangeValue(in); got != want {
			t.Errorf("normalizeClientFakeIPRangeValue(%q) = %v, want %q", in, got, want)
		}
	}
}
