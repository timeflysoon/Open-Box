package diagnostics

import (
	"context"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

func TestCollectUpstreamShape(t *testing.T) {
	s, _ := newSvc(t, system.InitOpenWrt, openwrtFiles, system.RunResult{Stdout: "running\n"})
	out := s.CollectUpstream(context.Background())
	for _, k := range []string{"format", "generatedAt", "versions", "system", "kernel", "settings", "subscriptions", "measurements", "lastDeploy", "logs", "dnsPort53", "goRuntime", "taskMetrics"} {
		if _, ok := out[k]; !ok {
			t.Errorf("缺 %s: %v", k, out)
		}
	}
	if out["format"] != "open-box-diagnostics" {
		t.Errorf("format=%v", out["format"])
	}
	sys := out["system"].(map[string]any)
	for _, k := range []string{"board", "arch", "uptimeSeconds", "memTotal", "memAvailable", "disk", "tunDevice", "conflictingPlugins", "nodePreload"} {
		if _, ok := sys[k]; !ok {
			t.Errorf("system 缺 %s", k)
		}
	}
	k := out["kernel"].(map[string]any)
	for _, key := range []string{"status", "processes", "nftTables", "configMeta", "flip", "config"} {
		if _, ok := k[key]; !ok {
			t.Errorf("kernel 缺 %s", key)
		}
	}
	if out["subscriptions"] == nil || out["measurements"] == nil {
		t.Errorf("511 段为空: %v", out)
	}
}

func TestCollectUpstreamUsesInjectedSections(t *testing.T) {
	s, _ := newSvc(t, system.InitOpenWrt, openwrtFiles, system.RunResult{Stdout: "running"})
	s.Versions = func(context.Context) map[string]any { return map[string]any{"openBox": "v9"} }
	s.Settings = func(context.Context) map[string]any { return map[string]any{"ipv6": true} }
	s.Subscriptions = func() []any { return []any{map[string]any{"id": "s1"}} }
	s.Measurements = func() map[string]any { return map[string]any{"failover": map[string]any{"running": true}} }
	s.LastDeploy = func() any { return map[string]any{"stage": "running"} }
	s.APIKeys = func() map[string]any { return map[string]any{"keyCount": 2} }
	s.TaskMetrics = func() map[string]any { return map[string]any{"demo.task": map[string]any{"runs": 1}} }
	out := s.CollectUpstream(context.Background())
	if out["versions"].(map[string]any)["openBox"] != "v9" ||
		out["settings"].(map[string]any)["ipv6"] != true ||
		len(out["subscriptions"].([]any)) != 1 ||
		out["measurements"].(map[string]any)["failover"].(map[string]any)["running"] != true ||
		out["lastDeploy"].(map[string]any)["stage"] != "running" {
		t.Fatalf("%v", out)
	}
	if out["apiKeys"].(map[string]any)["keyCount"] != 2 || out["taskMetrics"].(map[string]any)["demo.task"] == nil {
		t.Fatalf("526 新增段: apiKeys=%v taskMetrics=%v", out["apiKeys"], out["taskMetrics"])
	}
	if _, ok := out["logs"].(map[string]any)["kernelCrash"]; !ok {
		t.Fatalf("logs 缺 kernelCrash: %v", out["logs"])
	}
	if status, _ := out["kernel"].(map[string]any)["status"].(string); status != "running" {
		t.Fatalf("kernel.status 应去尾部换行, 得到 %q", status)
	}
}
