package emit

import (
	"encoding/json"
	"testing"
)

func TestEmitEndpointWireGuardAdvancedParameters(t *testing.T) {
	node := map[string]any{
		"type": "wireguard", "tag": "W", "server": "w.example.com", "server_port": float64(51820),
		"fields": map[string]any{
			"private_key": "priv", "peer_public_key": "pub",
			"local_address": []any{"10.0.0.2/32"}, "reserved": []any{float64(1), float64(2), float64(3)},
			"persistent_keepalive_interval": float64(25), "workers": float64(4),
			"allowed_ips": []any{"10.0.0.0/8"},
		},
	}
	ep, err := EmitEndpoint(node)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ep)
	var got struct {
		Workers float64 `json:"workers"`
		Peers   []struct {
			Reserved   []int    `json:"reserved"`
			Keepalive  float64  `json:"persistent_keepalive_interval"`
			AllowedIPs []string `json:"allowed_ips"`
		} `json:"peers"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err, string(b))
	}
	if got.Workers != 4 || len(got.Peers) != 1 || len(got.Peers[0].Reserved) != 3 || got.Peers[0].Keepalive != 25 || len(got.Peers[0].AllowedIPs) != 1 || got.Peers[0].AllowedIPs[0] != "10.0.0.0/8" {
		t.Fatalf("endpoint=%s", b)
	}
}
