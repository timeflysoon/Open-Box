package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManualLaneFallbackFromConfigMeta(t *testing.T) {
	dir := t.TempDir()
	meta := `{"failover":[{"id":"f","tag":"FO","rejectTag":"__fo:reject","lanes":[
		{"id":"m","index":0,"mode":"selector","ref":"__fo:f:m","subTag":"__fo:f:m","valid":["a","b"],"members":["a","b"]},
		{"id":"u","index":1,"mode":"urltest","ref":"__fo:f:u","subTag":"__fo:f:u","valid":["a","b"],"members":["a","b"]}
	],"settings":{}}]}`
	if err := os.WriteFile(filepath.Join(dir, "config.meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	if !manualLaneInConfigMeta(dir, "__fo:f:m") {
		t.Fatal("config.meta 里的手动 selector 页签应识别")
	}
	if manualLaneInConfigMeta(dir, "__fo:f:u") || manualLaneInConfigMeta(dir, "__fo:reject") {
		t.Fatal("自动 urltest / 拒绝页签不应识别为手动页签")
	}
}

func TestManualLaneFallbackFromGroups(t *testing.T) {
	groups := []any{
		map[string]any{"id": "f", "name": "FO", "derived": false, "lanes": []any{
			map[string]any{"id": "m", "manual": true},
			map[string]any{"id": "u"},
		}},
		map[string]any{"id": "uf:f", "name": "__uf:derived", "derived": true, "lanes": []any{
			map[string]any{"id": "m", "manual": true},
		}},
	}
	if !manualLaneInGroups(groups, "__fo:f:m") {
		t.Fatal("groups 里 manual:true 的页签应识别")
	}
	if manualLaneInGroups(groups, "__fo:f:u") {
		t.Fatal("非 manual 页签不应识别")
	}
	if manualLaneInGroups(groups, "__fo:uf:f:m") {
		t.Fatal("派生组里的页签不应识别")
	}
}

func TestWithoutInternalSelectionsKeepsFailoverManualLane(t *testing.T) {
	in := map[string]any{"__fo:f:m": "m2", "__uf:all-auto:x": "n1", "G": "n2"}
	out := withoutInternalSelections(in)
	if out["__fo:f:m"] != "m2" || out["G"] != "n2" {
		t.Fatalf("__fo: 手动页签选择应保留: %v", out)
	}
	if _, has := out["__uf:all-auto:x"]; has {
		t.Fatalf("__uf: 派生组选择应剔除: %v", out)
	}
}
