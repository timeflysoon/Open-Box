package singbox

import "testing"

func TestFilterSingBoxNodeMaps(t *testing.T) {
	list := []any{
		map[string]any{"tag": "a", "type": "trojan"},
		map[string]any{"tag": "m", "type": "masque"},
		map[string]any{"tag": "s", "type": "snell"},
		map[string]any{"tag": "v", "type": "vless", "fields": map[string]any{"encryption": "mlkem768x25519plus"}},
		map[string]any{"tag": "v2", "type": "vless", "fields": map[string]any{"encryption": "none"}},
		map[string]any{"tag": "y", "type": "anytls", "fields": map[string]any{"jls_opts": map[string]any{"x": 1}}},
	}
	got := filterSingBoxNodeMaps(list)
	if len(got) != 2 || got[0].(map[string]any)["tag"] != "a" || got[1].(map[string]any)["tag"] != "v2" {
		t.Fatalf("filtered=%v", got)
	}
}
