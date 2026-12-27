package system

// 与别的代理工具冲突的检测(对齐上游 v0.1.462 system/conflicts.mjs)。
//
// 同一台路由器上不能同时跑两个代理工具:两边都要接管防火墙、DNS 和路由,同时跑只会互相踩
// (上游 GitHub #426:PassWall 的 7 个 sing-box 都在跑,它挂在 fw4 上的脚本让每次防火墙重载
// 拖几十秒,内核卡在启动)。名单只认六个插件的 init 脚本 + 它们常驻进程的运行目录:
// PassWall / OpenClash / SSR+ 的 init 脚本不是 procd 那套、自己起进程,`init.d status` 认不出
// 它们在跑,所以再按进程认一遍。只认运行目录(PassWall 的程序都从 /tmp/etc/passwall 起),
// 不认 /usr/share/passwall 这类脚本目录:插件关着时它的界面 / 定时任务也会临时跑那里的脚本。
//
// 只读:只问服务管理器「这个服务在不在跑」、只读 /proc,不停、不改任何东西。

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ConflictCandidate 是一个可能与内核抢流量的代理插件。
type ConflictCandidate struct {
	ID    string
	Label string
	// Initd 是它的 init 脚本;装了才会有这个文件(没装就一条命令都不跑)。
	Initd string
	// Process 匹配常驻进程命令行里的运行目录。
	Process *regexp.Regexp
}

// ConflictKnownServices 与上游 CONFLICT_SERVICES 一一对应(顺序即返回顺序)。
var ConflictKnownServices = []ConflictCandidate{
	{ID: "openclash", Label: "OpenClash", Initd: "/etc/init.d/openclash", Process: regexp.MustCompile(`/etc/openclash/`)},
	{ID: "nikki", Label: "Nikki", Initd: "/etc/init.d/nikki", Process: regexp.MustCompile(`/etc/nikki/`)},
	{ID: "passwall", Label: "PassWall", Initd: "/etc/init.d/passwall", Process: regexp.MustCompile(`/(?:tmp|var)/etc/passwall/`)},
	{ID: "passwall2", Label: "PassWall2", Initd: "/etc/init.d/passwall2", Process: regexp.MustCompile(`/(?:tmp|var)/etc/passwall2/`)},
	{ID: "shadowsocksr", Label: "ShadowSocksR Plus+", Initd: "/etc/init.d/shadowsocksr", Process: regexp.MustCompile(`/(?:tmp|var)/etc/(?:ssrplus|shadowsocksr)/`)},
	{ID: "homeproxy", Label: "HomeProxy", Initd: "/etc/init.d/homeproxy", Process: regexp.MustCompile(`/(?:tmp|var)/run/homeproxy/`)},
}

// Conflict 对应前端的 OpenboxConflictService。
type Conflict struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Running bool   `json:"running"`
}

// ProcessArgsScript 保留给排查包/兼容引用,进程检测本身已改为直接读快照,不再起 shell 扫 /proc。
const ProcessArgsScript = `cat /proc/[0-9]*/cmdline 2>/dev/null | tr "\000" "\n"`

// ConflictDetector 找出正在运行的冲突插件。
type ConflictDetector struct {
	Svc        *Services
	Candidates []ConflictCandidate // nil = ConflictKnownServices
	Exclude    []string            // 不算冲突的 init 脚本路径(自己的内核服务)
	Exists     func(string) bool   // 判断路径是否存在
}

// procStatusRunning 判断 `<initd> status` 的输出是不是「真在跑」:
// procd 对「已注册但零进程实例」(内核崩溃后放弃重启)会报 "active with no instances",
// 这类文本含 "active" 但不代表真的在跑;必须出现 "running" 且不含 "no instances"。
func procStatusRunning(code int, stdout, stderr string) bool {
	raw := stdout + stderr
	if code != 0 || !strings.Contains(strings.ToLower(raw), "running") {
		return false
	}
	return !strings.Contains(strings.ToLower(raw), "no instances")
}

// Find 返回正在运行的冲突插件(只含在跑的,Running 恒为 true,与前端的约定一致)。
// 内部自己读一次 /proc 快照;service/status 这种已经读过快照的调用方用 FindWithSnapshot 复用。
func (d *ConflictDetector) Find(ctx context.Context) ([]Conflict, error) {
	return d.FindWithSnapshot(ctx, nil)
}

// FindWithSnapshot 与 Find 相同,但可复用调用方已读好的进程快照。顺序对齐 526:
// 先按六个插件的 init 脚本/运行目录报,再按进程表追加独立运行的 mihomo/clash/sing-box 代理。
func (d *ConflictDetector) FindWithSnapshot(ctx context.Context, snap *ProcSnapshot) ([]Conflict, error) {
	out := []Conflict{}
	if d == nil || d.Svc == nil || d.Svc.Kind != InitOpenWrt {
		return out, nil
	}
	cands := d.Candidates
	if cands == nil {
		cands = ConflictKnownServices
	}
	skip := map[string]bool{}
	for _, p := range d.Exclude {
		skip[p] = true
	}
	var installed []ConflictCandidate
	for _, c := range cands {
		if c.Initd == "" || skip[c.Initd] {
			continue
		}
		if d.Exists != nil && !d.Exists(c.Initd) {
			continue
		}
		installed = append(installed, c)
	}
	// 526 的独立代理检测每次都要看进程表,所以即使六个插件都没装也要读一次快照;
	// 同一请求里运行时长已经读好的快照直接复用。
	if snap == nil {
		snap = d.Svc.ReadProcSnapshot()
	}
	var firstErr error
	for _, c := range installed {
		res, err := d.Svc.run(ctx, 10*time.Second, c.Initd, "status")
		running := false
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("查询 %s 的状态失败: %w", c.Label, err)
			}
		default:
			running = procStatusRunning(res.Code, res.Stdout, res.Stderr)
		}
		if !running && c.Process != nil {
			running = processMatchesSnapshot(snap, c.Process)
		}
		if running {
			out = append(out, Conflict{ID: c.ID, Label: c.Label, Running: true})
		}
	}
	out = append(out, detectStandaloneProxyConflicts(snap)...)
	return out, firstErr
}

func processMatchesSnapshot(snap *ProcSnapshot, re *regexp.Regexp) bool {
	if snap == nil {
		return false
	}
	for _, e := range snap.Entries {
		if e.Cmdline != "" && re.MatchString(e.Cmdline) {
			return true
		}
	}
	return false
}

// 526 DetectStandaloneProxyConflictsWithSnapshot 的进程名与过滤条件。
var (
	// clash/mihomo 系列的命令行命中这些版本/帮助/检查参数时不报独立代理
	// (sing-box 不套这条,只要求参数里有 run;以 .5 实测与反汇编分支为准)。
	clashProbeFlagRe   = regexp.MustCompile(`(?:^|\s)-(?:v|-?version|t|h|-?help)(?:\s|$)`)
	pBoxArgRe          = regexp.MustCompile(`(?i)p-box`)
	ownOpenBoxPatterns = []string{
		"/opt/open-box/",
		"openbox-panel",
		"openbox-kernel",
		"config.candidate.json",
		"config.hot.json",
		"config.probe.json",
		"mihomo.candidate.yaml",
		"mihomo.hot.yaml",
	}
)

func isOwnOpenBoxCmdline(cmdline string) bool {
	if cmdline == "" {
		return false
	}
	for _, p := range ownOpenBoxPatterns {
		if strings.Contains(cmdline, p) {
			return true
		}
	}
	return false
}

func singBoxHasRunArg(cmdline string) bool {
	fields := strings.Fields(cmdline)
	for i := 1; i < len(fields); i++ {
		if fields[i] == "run" {
			return true
		}
	}
	return false
}

func matchesConflictPluginProcess(cmdline string) bool {
	for _, c := range ConflictKnownServices {
		if c.Process != nil && c.Process.MatchString(cmdline) {
			return true
		}
	}
	return false
}

// detectStandaloneProxyConflicts 对应 526 DetectStandaloneProxyConflictsWithSnapshot:
// 先跳过六插件运行目录命中的进程(它们已按插件报),再按 cmdline basename:
// mihomo/clash/clash-meta/clash.meta 在未带版本/帮助/检查参数时算第三方;
// sing-box 要求参数中有独立参数 run;整条 cmdline 命中 (?i)p-box 时改报唯一的 standalone-p-box
// (首次出现生效)。自有 Open-Box 进程(内核、面板、候选/热配置校验)不报。
func detectStandaloneProxyConflicts(snap *ProcSnapshot) []Conflict {
	out := []Conflict{}
	if snap == nil {
		return out
	}
	pboxSeen := false
	for _, e := range snap.Entries {
		if e.Cmdline == "" || e.Base == "" || isOwnOpenBoxCmdline(e.Cmdline) {
			continue
		}
		if matchesConflictPluginProcess(e.Cmdline) {
			continue
		}
		name := e.Base
		switch name {
		case "clash", "mihomo", "clash-meta", "clash.meta":
			if clashProbeFlagRe.MatchString(e.Cmdline) {
				continue
			}
		case "sing-box":
			if !singBoxHasRunArg(e.Cmdline) {
				continue
			}
		default:
			continue
		}
		if pBoxArgRe.MatchString(e.Cmdline) {
			if pboxSeen {
				continue
			}
			pboxSeen = true
			out = append(out, Conflict{
				ID:      "standalone-p-box",
				Label:   fmt.Sprintf("P-Box (%s, PID %d)", name, e.PID),
				Running: true,
			})
			continue
		}
		out = append(out, Conflict{
			ID:      fmt.Sprintf("standalone-%s-%d", name, e.PID),
			Label:   fmt.Sprintf("第三方 %s (PID %d)", name, e.PID),
			Running: true,
		})
	}
	return out
}

// ---- 谁占着 53 端口(只记录,不拦截) ----
//
// 上面那张表只认六个**代理插件**的 init 脚本,认不出 AdGuard Home、GL.iNet 固件的「覆盖所有客户端 DNS」
// 这类东西 —— 它们不是代理,不该拦着部署,但它们抢了 53 就会让终端的查询不经内核,现象是「域名分流
// 不生效 / 网页打不开」(上游 GitHub #200 就是 GL-MT6000)。所以这里只**如实记录**谁在听 53,放进诊断包,
// 排查时一眼能看见;不做拦截、不猜品牌。dnsmasq 和 sing-box 是自己人:正常接管时本来就是它们在听。

// DNSHolder 是一个占着 53 端口的进程(诊断包里的一行)。
type DNSHolder struct {
	Process string `json:"process"`
	Line    string `json:"line"`
}

var (
	dnsHolderOursRe   = regexp.MustCompile(`^(?:dnsmasq|sing-box)$`)
	dnsHolderPort53Re = regexp.MustCompile(`(?i)(?:^|\s)(?:[0-9.]+|\[[0-9a-f:]+\]|\*):53\s`)
	// netstat 是 `1234/dnsmasq`,ss 是 `users:(("dnsmasq",pid=1234,fd=5))`
	dnsHolderPidNameRe = regexp.MustCompile(`(\d+)/([\w.+-]+)`)
	dnsHolderSsNameRe  = regexp.MustCompile(`\(\("([\w.+-]+)"`)
)

// DetectDNSHolders 列出正在监听 53 端口的其它进程(按进程名去重、保持首次出现的顺序)。
// ss 和 netstat 只问第一个有输出的(与上游一致):两个都查只会把同一件事写两遍。
func (s *Services) DetectDNSHolders(ctx context.Context) []DNSHolder {
	if s == nil || s.Run == nil || s.Kind != InitOpenWrt {
		return nil
	}
	var holders []DNSHolder
	for _, cmd := range [][]string{{"ss", "-lnp"}, {"netstat", "-lnp"}} {
		res, err := s.run(ctx, 5*time.Second, cmd[0], cmd[1:]...)
		if err != nil || strings.TrimSpace(res.Stdout) == "" {
			continue
		}
		for _, line := range strings.Split(res.Stdout, "\n") {
			if !dnsHolderPort53Re.MatchString(line) {
				continue
			}
			name := ""
			if m := dnsHolderPidNameRe.FindStringSubmatch(line); m != nil {
				name = m[2]
			} else if m := dnsHolderSsNameRe.FindStringSubmatch(line); m != nil {
				name = m[1]
			}
			if name == "" || dnsHolderOursRe.MatchString(name) {
				continue
			}
			dup := false
			for _, h := range holders {
				if h.Process == name {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			text := strings.TrimSpace(line)
			if len(text) > 200 {
				text = text[:200]
			}
			holders = append(holders, DNSHolder{Process: name, Line: text})
		}
		break
	}
	return holders
}
