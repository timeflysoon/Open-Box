package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// 与 462/511 的 diagnostics.mjs 一致:这些插件会抢 tun / nft / DNS。
var conflictPlugins = []string{"openclash", "passwall", "passwall2", "nikki", "mihomo", "shellcrash", "homeproxy", "ssr-plus"}

// KERNEL_PROCESS_SCRIPT 取自上游 diagnostics.mjs:从 /proc 里列出内核进程、RSS 和命令行。
const KERNEL_PROCESS_SCRIPT = `for f in $(grep -lE "[s]ing-box|[m]ihomo" /proc/[0-9]*/cmdline 2>/dev/null); do p=${f%/cmdline}; echo "${p#/proc/} $(sed -n "s/^VmRSS:[[:space:]]*//p" "$p/status" 2>/dev/null) $(tr "\000" " " < "$f" 2>/dev/null)"; done`

// KERNEL_CRASH_SCRIPT 取自上游 v0.1.526(readKernelCrashLog):从系统日志里捞出崩溃相关行,
// 每次命中后带 31 行上下文,最后只留最近 120 行。没有命中时输出为空。
const KERNEL_CRASH_SCRIPT = `command -v logread >/dev/null 2>&1 || exit 127; logread | awk 'BEGIN{pat="panic:|fatal error:|runtime error:|concurrent map|nil pointer|index out of range|sigsegv|sigabrt|sigbus|oom-killer|out of memory|crash loop"; rem=0; n=0} {low=tolower($0); if (low ~ pat) {rem=31} if (rem>0) {buf[n++]=$0; rem--}} END{s=n-120; if(s<0)s=0; for(i=s;i<n;i++) print buf[i]}'`

// CollectUpstream 返回 v0.1.511 形状的诊断包。旧 Collect 保留给已有测试和内部调用;
// 这个版本把 511 新增的 versions/settings/subscriptions/measurements/lastDeploy 也带上,
// 这四个节由 main 注入(它们要用到档案、订阅、测速和故障转移服务)。
func (s *Service) CollectUpstream(ctx context.Context) map[string]any {
	out := map[string]any{
		"format":        "open-box-diagnostics",
		"generatedAt":   s.now().UTC().Format(time.RFC3339),
		"versions":      s.versions(ctx),
		"system":        s.systemUpstream(ctx),
		"kernel":        s.kernelUpstream(ctx),
		"settings":      s.settingsUpstream(ctx),
		"subscriptions": s.subscriptions(ctx),
		"measurements":  s.measurements(ctx),
		"lastDeploy":    s.lastDeploy(),
		"logs":          s.logsUpstream(ctx),
	}
	if s.DNSHolders != nil {
		holders := s.DNSHolders(ctx)
		if holders == nil {
			holders = []system.DNSHolder{}
		}
		out["dnsPort53"] = holders
	} else {
		out["dnsPort53"] = []system.DNSHolder{}
	}
	// v0.1.526 新增的三段:运行时快照、API Key 摘要、后台任务耗时。
	out["goRuntime"] = ReadGoRuntimeMetrics()
	if s.APIKeys != nil {
		if st := s.APIKeys(); st != nil {
			out["apiKeys"] = st
		}
	}
	if s.TaskMetrics != nil {
		if m := s.TaskMetrics(); m != nil {
			out["taskMetrics"] = m
		} else {
			out["taskMetrics"] = map[string]any{}
		}
	} else {
		out["taskMetrics"] = map[string]any{}
	}
	return out
}

func (s *Service) versions(ctx context.Context) map[string]any {
	if s.Versions != nil {
		if v := s.Versions(ctx); v != nil {
			return v
		}
	}
	singBox := ""
	if s.KernelVersion != nil {
		singBox = s.KernelVersion(ctx)
	}
	return map[string]any{
		"openBox": s.Version, "singBox": singBox, "node": nil, "builtAt": nil, "sourceCommit": nil,
	}
}

func (s *Service) settingsUpstream(ctx context.Context) any {
	if s.Settings != nil {
		if v := s.Settings(ctx); v != nil {
			return Redact(v)
		}
	}
	p, err := s.profileMap(ctx)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return Redact(map[string]any{
		"dns": p["dns"], "ipv6": p["ipv6"], "tun": p["tun"],
		"directForNodes": p["directForNodes"], "rejectQuic": p["rejectQuic"], "directBypass": p["directBypass"],
		"bypassPorts": p["bypassPorts"], "bypassPortsWhitelist": p["bypassPortsWhitelist"], "bypassPortsMode": p["bypassPortsMode"],
		"routing": p["routing"], "clientRoutes": p["clientRoutes"],
		"testUrl": p["testUrl"], "testExpectedStatus": p["testExpectedStatus"],
		"nodeScoreWeights": p["nodeScoreWeights"], "bandwidth": p["bandwidth"],
		"groups": []any{}, "chainProxies": []any{},
	})
}

func (s *Service) subscriptions(context.Context) any {
	if s.Subscriptions != nil {
		if v := s.Subscriptions(); v != nil {
			return v
		}
	}
	return []any{}
}

func (s *Service) measurements(context.Context) any {
	if s.Measurements != nil {
		if v := s.Measurements(); v != nil {
			return v
		}
	}
	return map[string]any{}
}

func (s *Service) lastDeploy() any {
	if s.LastDeploy != nil {
		return s.LastDeploy()
	}
	return nil
}

func (s *Service) profileMap(ctx context.Context) (map[string]any, error) {
	if s.Profile == nil {
		return nil, fmt.Errorf("没有配置")
	}
	return s.Profile(ctx)
}

func (s *Service) runOut(ctx context.Context, name string, args ...string) string {
	res, err := s.run()(ctx, name, args...)
	if err != nil {
		return err.Error()
	}
	out := res.Stdout
	if strings.TrimSpace(res.Stderr) != "" {
		out = strings.TrimRight(out, "\n") + "\n" + res.Stderr
	}
	return strings.TrimSpace(out)
}

func (s *Service) systemUpstream(ctx context.Context) map[string]any {
	boardRaw := s.runOut(ctx, "ubus", "call", "system", "board")
	var board any = boardRaw
	var b map[string]any
	if json.Unmarshal([]byte(boardRaw), &b) == nil {
		board = map[string]any{
			"model": b["model"], "board_name": b["board_name"], "kernel": b["kernel"], "release": b["release"],
		}
	}
	arch := s.runOut(ctx, "uname", "-m")
	uptime := 0.0
	if f := strings.Fields(s.runOut(ctx, "cat", "/proc/uptime")); len(f) > 0 {
		if n, err := strconv.ParseFloat(f[0], 64); err == nil {
			uptime = n
		}
	}
	mem := map[string]any{"MemTotal": nil, "MemAvailable": nil}
	if b, err := s.read("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			for _, k := range []string{"MemTotal", "MemAvailable"} {
				if strings.HasPrefix(line, k+":") {
					if f := strings.Fields(line); len(f) >= 2 {
						if n, err := strconv.ParseFloat(f[1], 64); err == nil {
							mem[k] = fmt.Sprintf("%d MB", int(n/1024+0.5))
						}
					}
				}
			}
		}
	}
	root := filepath.Dir(filepath.Dir(s.ConfigFile))
	disk := s.runOut(ctx, "df", "-k", root)
	plugins := []string{}
	for _, name := range conflictPlugins {
		if fileExists("/etc/init.d/" + name) {
			plugins = append(plugins, name)
		}
	}
	tun := fileExists("/dev/net/tun") || fileExists("/dev/tun")
	return map[string]any{
		"board": board, "arch": arch, "uptimeSeconds": uptime,
		"memTotal": mem["MemTotal"], "memAvailable": mem["MemAvailable"], "disk": disk,
		"tunDevice": tun, "conflictingPlugins": plugins, "nodePreload": strings.TrimSpace(os.Getenv("LD_PRELOAD")),
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (s *Service) kernelUpstream(ctx context.Context) map[string]any {
	status := ""
	if s.ServiceStatus != nil {
		if info, err := s.ServiceStatus(ctx, s.CoreService); err == nil {
			status = strings.TrimSpace(ScrubString(info.Raw))
		} else {
			status = strings.TrimSpace(ScrubString(err.Error()))
		}
	}
	var config any
	if s.ConfigFile != "" {
		if b, err := s.read(s.ConfigFile); err == nil {
			var v any
			if json.Unmarshal(b, &v) == nil {
				config = Redact(v)
			}
		}
	}
	var meta any
	if s.ConfigMeta != nil {
		if m, err := s.ConfigMeta(); err == nil {
			meta = m
		}
	}
	flip := map[string]any{}
	if s.KernelFlip != nil {
		if f := s.KernelFlip(ctx); f != nil {
			flip = f
		}
	}
	return map[string]any{
		"status":     status,
		"processes":  ScrubString(s.runOut(ctx, "sh", "-c", KERNEL_PROCESS_SCRIPT)),
		"nftTables":  s.runOut(ctx, "nft", "list", "tables"),
		"configMeta": meta,
		"flip":       flip,
		"config":     config,
	}
}

func (s *Service) logsUpstream(ctx context.Context) map[string]any {
	text := func(name string) string {
		v := s.serviceLog(ctx, name)
		if lines, ok := v.([]string); ok {
			return strings.Join(lines, "\n")
		}
		if m, ok := v.(map[string]any); ok {
			if e, ok := m["error"].(string); ok {
				return e
			}
		}
		return ""
	}
	// 526:内核崩溃上下文(kernelCrash),没有命中时是空串。
	crash := ""
	if res, err := s.run()(ctx, "sh", "-c", KERNEL_CRASH_SCRIPT); err == nil && strings.TrimSpace(res.Stdout) != "" {
		crash = ScrubString(strings.TrimSpace(res.Stdout))
	}
	return map[string]any{"kernel": text(s.CoreService), "panel": text(s.PanelService), "kernelCrash": crash}
}

var _ = time.Second
