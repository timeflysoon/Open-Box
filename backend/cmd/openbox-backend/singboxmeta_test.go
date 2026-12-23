package main

import (
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/entrybypass"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func TestBuildInputsSelectionsSelectorOnly(t *testing.T) {
	cfg := map[string]any{"outbounds": []any{
		map[string]any{"tag": "所有-自动", "type": "urltest"},
		map[string]any{"tag": "所有-手动", "type": "selector"},
		map[string]any{"tag": "节点A", "type": "anytls"},
	}}
	built := &singbox.Built{Config: cfg, Selections: map[string]any{
		"所有-自动": "节点A",
		"所有-手动": "节点A",
	}}
	bi := buildBuildInputs(map[string]any{}, built, map[string]any{}, nil, false)
	sel, _ := bi["selections"].(map[string]any)
	if len(sel) != 1 || sel["所有-手动"] != "节点A" {
		t.Fatalf("selections 应只保留 selector 组: %v", sel)
	}
}

// 526 flip.bypassContent:裁剪过的集合写 sha1(join("\n")) 前 16 位,不再写 "trimmed"。
func TestBuildFlipMetaTrimmedHash(t *testing.T) {
	built := &singbox.Built{
		FlipBypassCandidates: []string{"geoip-cn", "geoip-private", "geoip-us"},
		Bypass: &entrybypass.EntryBypass{
			Enabled: true, Sets: []string{"geoip-cn", "geoip-private"},
			Trimmed: map[string]entrybypass.TrimmedSet{"geoip-cn": {CIDRs: []string{"1.1.8.0/24", "1.2.4.0/24"}}},
		},
	}
	fm := buildFlipMeta(built)
	content, _ := fm["bypassContent"].(map[string]any)
	if content["geoip-cn"] != "sha:2e02f808875b4da8" {
		t.Fatalf("geoip-cn bypassContent=%v", content["geoip-cn"])
	}
	if content["geoip-private"] != "full" {
		t.Fatalf("未裁剪集合应仍为 full: %v", content["geoip-private"])
	}
	if content["geoip-us"] != "placeholder" {
		t.Fatalf("未放行集合应为 placeholder: %v", content["geoip-us"])
	}
}
