package emit

import "testing"

func TestIsMihomoOnlyNode(t *testing.T) {
	for _, typ := range []string{"snell", "mieru", "masque", "naive", "sudoku"} {
		if !IsMihomoOnlyNode(map[string]any{"type": typ}) {
			t.Errorf("%s should be Mihomo-only", typ)
		}
	}
	if !IsMihomoOnlyNode(map[string]any{"type": "vless", "fields": map[string]any{"encryption": "mlkem768x25519plus"}}) {
		t.Error("vless encryption should be Mihomo-only")
	}
	if !IsMihomoOnlyNode(map[string]any{"type": "vless", "fields": map[string]any{"transport": map[string]any{"type": "xhttp"}}}) {
		t.Error("vless xhttp should be Mihomo-only")
	}
	if IsMihomoOnlyNode(map[string]any{"type": "vless", "fields": map[string]any{"encryption": "none"}}) {
		t.Error("vless encryption none should not be Mihomo-only")
	}
	if !IsMihomoOnlyNode(map[string]any{"type": "anytls", "fields": map[string]any{"jls_opts": map[string]any{"x": 1}}}) {
		t.Error("anytls jls_opts should be Mihomo-only")
	}
	if IsMihomoOnlyNode(map[string]any{"type": "trojan"}) {
		t.Error("trojan should not be Mihomo-only")
	}
	list := []any{
		map[string]any{"tag": "a", "type": "trojan"},
		map[string]any{"tag": "m", "type": "masque"},
		map[string]any{"tag": "b", "type": "vless"},
		map[string]any{"tag": "n", "type": "naive"},
		map[string]any{"tag": "s", "type": "sudoku"},
		map[string]any{"tag": "x", "type": "vless", "fields": map[string]any{"transport": map[string]any{"type": "xhttp"}}},
	}
	got := SingBoxNodes(list)
	if len(got) != 2 || got[0].(map[string]any)["tag"] != "a" || got[1].(map[string]any)["tag"] != "b" {
		t.Fatalf("SingBoxNodes=%v", got)
	}
}
