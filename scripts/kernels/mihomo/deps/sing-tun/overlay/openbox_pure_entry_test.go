//go:build linux

package tun

import (
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOpenboxPureTunPassMark(t *testing.T) {
	const mark = 0x02000000
	tun := NativeTun{options: Options{
		AutoRoute:            true,
		Inet4Address:         []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")},
		Inet6Address:         []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")},
		IPRoute2TableIndex:   2022,
		IPRoute2RuleIndex:    9000,
		AutoRedirectPassMark: mark,
	}}
	for _, enabled := range []bool{true, false} {
		found := map[int]bool{}
		if !enabled {
			tun.options.AutoRedirectPassMark = 0
		}
		for _, rule := range tun.rules() {
			if !rule.MarkSet || rule.Mark != mark {
				continue
			}
			found[rule.Family] = true
			if rule.Priority != 9000 || rule.Goto != 9010 || rule.Mask != mark || rule.Invert {
				t.Fatalf("pass rule does not skip only the TUN policy range: %+v", rule)
			}
		}
		if enabled && (!found[unix.AF_INET] || !found[unix.AF_INET6]) || !enabled && len(found) != 0 {
			t.Fatalf("enabled %v, pass rules: %+v", enabled, found)
		}
	}
}

func TestOpenboxAutoRedirectLegacyIptablesSkipsPassMark(t *testing.T) {
	t.Setenv("OPENBOX_MIHOMO_ENTRY_BYPASS", "")
	opts := Options{
		AutoRedirectPassMark: 0x02000000,
	}
	ar, err := NewAutoRedirect(AutoRedirectOptions{
		TunOptions:      &opts,
		DisableNFTables: true,
	})
	if err != nil {
		t.Fatalf("expected legacy iptables auto-redirect without explicit entry bypass to succeed, got %v", err)
	}
	if ar == nil {
		t.Fatalf("expected non-nil AutoRedirect")
	}
	if opts.AutoRedirectPassMark != 0 {
		t.Fatalf("expected AutoRedirectPassMark to be cleared on legacy iptables, got 0x%x", opts.AutoRedirectPassMark)
	}

	t.Setenv("OPENBOX_MIHOMO_ENTRY_BYPASS", "1")
	optsExplicit := Options{
		AutoRedirectPassMark: 0x02000000,
	}
	if _, err := NewAutoRedirect(AutoRedirectOptions{
		TunOptions:      &optsExplicit,
		DisableNFTables: true,
	}); err == nil {
		t.Fatalf("expected explicit OPENBOX_MIHOMO_ENTRY_BYPASS=1 without nftables to return error")
	}
}
