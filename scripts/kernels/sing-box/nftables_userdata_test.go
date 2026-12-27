package userdata

import "testing"

func TestOpenBoxUserDataMalformedDoesNotPanic(t *testing.T) {
	malformed := []struct {
		name string
		raw  []byte
	}{
		{name: "nil", raw: nil},
		{name: "empty", raw: []byte{}},
		{name: "single-byte", raw: []byte{byte(TypeComment)}},
		// Exact reproducer shape: cap=11, udata[1]='n'(110) => 2+110=112 > 11.
		{name: "raw-11-bytes-len-110", raw: []byte("in_openwrt!")},
		// Raw 11-byte interface name "openbox-tun" (udata[1]='p'=112 => 2+112=114 > 11).
		{name: "raw-openbox-tun", raw: []byte("openbox-tun")},
		{name: "truncated-comment", raw: []byte{byte(TypeComment), 20, 'a', 'b', 'c'}},
		{name: "valid-first-then-malformed-tail", raw: append(Append(nil, TypeEbtablesPolicy, []byte{1, 2}), []byte("in_openwrt!")...)},
		{name: "max-length-byte", raw: []byte{byte(TypeComment), 0xff, 'x'}},
	}

	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			if got := Get(tc.raw, TypeComment); got != nil {
				t.Fatalf("Get(%q) = %x, want nil", tc.raw, got)
			}
			if s, ok := GetString(tc.raw, TypeComment); ok || s != "" {
				t.Fatalf("GetString(%q) = (%q, %v), want (\"\", false)", tc.raw, s, ok)
			}
			if v, ok := GetUint32(tc.raw, TypeComment); ok || v != 0 {
				t.Fatalf("GetUint32(%q) = (%d, %v), want (0, false)", tc.raw, v, ok)
			}
		})
	}

	// Zero-length TLV followed by a valid comment must advance and parse cleanly without looping.
	const wantComment = "!sing-box: Accept traffic from tun"
	withEmptyPrefix := append([]byte{byte(TypeEbtablesPolicy), 0}, AppendString(nil, TypeComment, wantComment)...)
	if got, ok := GetString(withEmptyPrefix, TypeComment); !ok || got != wantComment {
		t.Fatalf("GetString(zero-len prefix) = (%q, %v), want (%q, true)", got, ok, wantComment)
	}

	// Short payload for GetUint32 must return false instead of panicking in LittleEndian.Uint32.
	shortU32 := Append(nil, TypesCount, []byte{1, 2})
	if v, ok := GetUint32(shortU32, TypesCount); ok || v != 0 {
		t.Fatalf("GetUint32(short) = (%d, %v), want (0, false)", v, ok)
	}

	// Valid GetUint32 round-trip must still work.
	validU32 := AppendUint32(nil, TypesCount, 0x01020304)
	if v, ok := GetUint32(validU32, TypesCount); !ok || v != 0x01020304 {
		t.Fatalf("GetUint32(valid) = (0x%x, %v), want (0x01020304, true)", v, ok)
	}
}
