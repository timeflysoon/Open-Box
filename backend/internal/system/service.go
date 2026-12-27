package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 服务控制:启动 / 停止 / 重启 / 开机自启 sing-box(和后端自己)。
// 只通过系统自带的服务管理器做事,不自己 fork 常驻进程:
//   - OpenWrt:/etc/init.d/<名字> start|stop|restart|enable|disable|running|enabled
//   - systemd:systemctl start|stop|restart|enable|disable <名字>,查询用 is-active / is-enabled
//
// 所有会改系统状态的调用都在这里;测试用假的 Runner,真机验证由维护者做。

// InitKind 是这台机器的服务管理器。
type InitKind string

const (
	InitOpenWrt InitKind = "openwrt"
	InitSystemd InitKind = "systemd"
	InitNone    InitKind = "none"
)

// 错误。
var (
	ErrNoInit    = errors.New("没有识别到受支持的服务管理器(OpenWrt procd 或 systemd)")
	ErrBadAction = errors.New("不支持的服务操作")
	ErrBadName   = errors.New("服务名只能包含字母、数字和 . _ @ -")
)

// serviceNameRe:服务名会拼进命令行,只放行最保守的字符,并且不能以 - 开头(避免被当成选项)。
var serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9_.@][A-Za-z0-9_.@-]*$`)

// ValidServiceName 检查服务名是否可以安全地传给服务管理器。
func ValidServiceName(name string) error {
	if len(name) == 0 || len(name) > 64 || !serviceNameRe.MatchString(name) {
		return ErrBadName
	}
	return nil
}

// Actions 是允许的操作。
var Actions = map[string]bool{"start": true, "stop": true, "restart": true, "enable": true, "disable": true}

// MissingScriptError 表示服务管理器要找的 init 脚本不存在。
// 单独成一种错误:上层要据此给用户一句能照做的提示(重新运行安装脚本),
// 而不是包成含糊的「查询服务状态失败」。
type MissingScriptError struct {
	Path string
}

func (e *MissingScriptError) Error() string {
	return "缺少 Open-Box 内核服务脚本 " + e.Path
}

// ServiceInfo 对应前端的 OpenboxServiceInfo。
type ServiceInfo struct {
	Running       bool   `json:"running"`
	Raw           string `json:"raw"`
	Autostart     *bool  `json:"autostart,omitempty"`
	UptimeSeconds *int64 `json:"uptimeSeconds"`
}

// ActionResult 对应前端的 OpenboxServiceActionResult。
type ActionResult struct {
	OK         bool   `json:"ok"`
	Code       int    `json:"code"`
	Stderr     string `json:"stderr"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// RunResult 是一次命令的结果。
type RunResult struct {
	Stdout string
	Stderr string
	Code   int // 命令自己的退出码
}

// Runner 运行命令。命令能启动但退出码非 0 不算 error(看 RunResult.Code);只有根本启动不了才返回 error。
type Runner func(ctx context.Context, name string, args ...string) (RunResult, error)

const maxOut = 4096

type capWriter struct {
	buf bytes.Buffer
	max int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// ExecRunner 是真正运行命令的 Runner(输出各只留前 4 KiB,够看服务操作的报错)。
func ExecRunner(ctx context.Context, name string, args ...string) (RunResult, error) {
	return execRun(ctx, maxOut, name, args...)
}

// ExecRunnerCap 返回一个标准输出最多留 max 字节的 Runner(读系统日志这类输出长的命令用)。
func ExecRunnerCap(max int) Runner {
	return func(ctx context.Context, name string, args ...string) (RunResult, error) {
		return execRun(ctx, max, name, args...)
	}
}

func execRun(ctx context.Context, max int, name string, args ...string) (RunResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, errw := &capWriter{max: max}, &capWriter{max: maxOut}
	cmd.Stdout, cmd.Stderr = out, errw
	err := cmd.Run()
	res := RunResult{Stdout: out.buf.String(), Stderr: errw.buf.String()}
	if err == nil {
		return res, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.Code = ee.ExitCode()
		return res, nil
	}
	return res, err
}

// DetectInit 判断服务管理器。exists 判断路径是否存在,lookPath 查可执行文件;测试里注入假的。
func DetectInit(exists func(string) bool, lookPath func(string) (string, error)) InitKind {
	if exists("/etc/openwrt_release") && exists("/etc/init.d") {
		return InitOpenWrt
	}
	if _, err := lookPath("systemctl"); err == nil && exists("/run/systemd/system") {
		return InitSystemd
	}
	return InitNone
}

// DetectInitHere 用真实的文件系统判断。
func DetectInitHere() InitKind {
	return DetectInit(func(p string) bool { _, err := os.Stat(p); return err == nil }, exec.LookPath)
}

// Services 操作某一种服务管理器下的服务。
type Services struct {
	Kind InitKind
	Run  Runner
	// RunLog 读长日志(logread -e <内核>)用,输出可比 4 KiB 大得多;nil 时退回 Run。
	RunLog Runner
	// ProcUptime 读系统已运行的秒数(/proc/uptime),算 systemd 服务的运行时长用;nil 则不给运行时长。
	ProcUptime func() (float64, error)
	// ProcDir 是 /proc 的路径,算 OpenWrt 下内核进程运行时长用。为空用 "/proc",测试里换假的。
	ProcDir string
	// ProcStarttime 读 /proc/<pid>/stat 的 starttime(自开机起的 clock tick 数);nil 用默认实现。测试里换假的。
	ProcStarttime func(pid int) (int64, error)
	// CoreComm 返回当前内核进程名("sing-box" / "mihomo"):OpenWrt 下没有 systemd 的 ActiveEnterTimestamp,
	// 按内核进程在 /proc 里的 starttime 算运行时长。nil 或空表示不算(界面显示「—」,不猜)。
	CoreComm func() string
	// StatusTimeout / ActionTimeout 为 0 时用默认值(10 秒 / 60 秒)。
	StatusTimeout time.Duration
	ActionTimeout time.Duration
	// cache 是状态查询的短 TTL 缓存(对齐上游 v0.1.498 的「进程与服务状态缓存」)。
	// 一次 Status() 要跑 2~3 条系统命令(init.d running + enabled / systemctl is-active +
	// is-enabled + show),而面板侧边栏、内核卡片、系统提示等多处会同时问同一个服务;
	// 缓存两秒能把这一串重复调用压成一次,状态变化仍能被下一次刷新看到。
	// 只在指针上使用(本仓所有调用点都是 &Services{}),不要按值复制。
	cacheMu  sync.Mutex
	cache    map[string]cachedStatus
	CacheTTL time.Duration // 0 = 默认 2 秒;负数 = 关闭缓存(测试用)
	// procTrack 缓存内核进程的 PID+startTicks(按 procDir+comm 区分):
	// 命中时只读 /proc/<pid>/stat 校验 startTicks,不再扫整个 /proc 找 comm。
	// 对齐 526 ProcessTracker 的 O(1) 核心存活探测;启停/失效时清空。
	procTrackMu sync.Mutex
	procTrack   map[string]trackedProc
	// Exists 判断文件存不存在,只用于「init 脚本丢了」这条诊断。nil 走 os.Stat;
	// 测试里换成恒真,免得假 Runner 的用例被真实文件系统拦住。
	Exists func(path string) bool
}

// scriptExists 是 Exists 的实际实现:nil 时用 os.Stat。
func (s *Services) scriptExists(path string) bool {
	if s.Exists != nil {
		return s.Exists(path)
	}
	_, err := os.Stat(path)
	return err == nil
}

type cachedStatus struct {
	info ServiceInfo
	at   time.Time
}

type trackedProc struct {
	pid        int
	startTicks int64
}

func (s *Services) statusTimeout() time.Duration {
	if s.StatusTimeout > 0 {
		return s.StatusTimeout
	}
	return 10 * time.Second
}

func (s *Services) actionTimeout() time.Duration {
	if s.ActionTimeout > 0 {
		return s.ActionTimeout
	}
	return 60 * time.Second
}

func (s *Services) run(ctx context.Context, timeout time.Duration, name string, args ...string) (RunResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := s.Run(cctx, name, args...)
	if err != nil && cctx.Err() != nil {
		return res, fmt.Errorf("命令超时(%s): %s", timeout, name)
	}
	return res, err
}

// Status 查询服务状态。服务不存在、没在跑都不是错误,返回 Running=false。
// 结果按 CacheTTL(默认 2 秒)缓存:面板多处会同时问同一个服务,没必要每条都跑一遍系统命令。
func (s *Services) Status(ctx context.Context, name string) (ServiceInfo, error) {
	return s.StatusWithSnapshot(ctx, name, nil)
}

// StatusWithSnapshot 与 Status 相同,但 OpenWrt 下计算运行时长时优先用调用方已经读好的
// 进程快照(snap=nil 时退回自己扫 /proc)。service/status 一次请求把同一份快照同时交给
// 运行时长与冲突检测,避免重复全扫。
func (s *Services) StatusWithSnapshot(ctx context.Context, name string, snap *ProcSnapshot) (ServiceInfo, error) {
	if err := ValidServiceName(name); err != nil {
		return ServiceInfo{}, err
	}
	if info, ok := s.cached(name); ok {
		return info, nil
	}
	info, err := s.statusUncachedWithSnapshot(ctx, name, snap)
	if err != nil {
		return info, err
	}
	s.storeCached(name, info)
	return info, nil
}

// statusUncached 是真正去问系统的那一份(原 Status 的实现)。
func (s *Services) statusUncached(ctx context.Context, name string) (ServiceInfo, error) {
	return s.statusUncachedWithSnapshot(ctx, name, nil)
}

func (s *Services) statusUncachedWithSnapshot(ctx context.Context, name string, snap *ProcSnapshot) (ServiceInfo, error) {
	switch s.Kind {
	case InitOpenWrt:
		script := "/etc/init.d/" + name
		// 脚本不在就直接说清楚缺哪个文件:否则这里抛出的错会一路被包成「查询服务状态失败」,
		// 面板上三个状态一起变成「—」,用户看不出是卸载脚本把 /etc/init.d/openbox 删了
		// (见 scripts/uninstall.sh 的 rm -f),只以为面板坏了。
		if !s.scriptExists(script) {
			return ServiceInfo{}, &MissingScriptError{Path: script}
		}
		run, err := s.run(ctx, s.statusTimeout(), script, "running")
		if err != nil {
			return ServiceInfo{}, fmt.Errorf("查询服务状态失败: %w", err)
		}
		// 526 的 sysctx.ServiceStatus 走 init 脚本 status，停着时 raw 带末尾换行("inactive\n")；
		// main 调 running 无输出，这里补上换行以保持响应字节形状一致。
		info := ServiceInfo{Running: run.Code == 0, Raw: "inactive\n"}
		if info.Running {
			// 511 透传 init 脚本 running 的原始输出（含末尾换行），不 TrimSpace。
			info.Raw = run.Stdout
			if strings.TrimSpace(info.Raw) == "" {
				info.Raw = "running\n"
			}
			// OpenWrt(procd)没有 systemd 的 ActiveEnterTimestampMonotonic:按当前内核进程在 /proc 里的
			// starttime 算运行时长,前端侧边栏的「运行时长」才有值。取不到就留空(不猜)。
			if s.CoreComm != nil {
				if secs := s.processUptimeSecondsWithSnapshot(s.CoreComm(), snap); secs != nil {
					info.UptimeSeconds = secs
				}
			}
		}
		if en, err := s.run(ctx, s.statusTimeout(), script, "enabled"); err == nil {
			v := en.Code == 0
			info.Autostart = &v
		}
		return info, nil
	case InitSystemd:
		act, err := s.run(ctx, s.statusTimeout(), "systemctl", "is-active", name)
		if err != nil {
			return ServiceInfo{}, fmt.Errorf("查询服务状态失败: %w", err)
		}
		raw := strings.TrimSpace(act.Stdout)
		if raw == "" {
			raw = "unknown"
		}
		info := ServiceInfo{Running: raw == "active", Raw: raw}
		if en, err := s.run(ctx, s.statusTimeout(), "systemctl", "is-enabled", name); err == nil {
			v := en.Code == 0
			info.Autostart = &v
		}
		if info.Running && s.ProcUptime != nil {
			if sh, err := s.run(ctx, s.statusTimeout(), "systemctl", "show", name, "--property=ActiveEnterTimestampMonotonic", "--value"); err == nil {
				if us, err := strconv.ParseInt(strings.TrimSpace(sh.Stdout), 10, 64); err == nil && us > 0 {
					if up, err := s.ProcUptime(); err == nil {
						if secs := int64(up) - us/1_000_000; secs >= 0 {
							info.UptimeSeconds = &secs
						}
					}
				}
			}
		}
		return info, nil
	}
	return ServiceInfo{}, ErrNoInit
}

// Do 对服务执行 start / stop / restart / enable / disable。命令失败不返回 error,
// 而是 OK=false 并带上退出码和 stderr,让界面直接显示。
func (s *Services) Do(ctx context.Context, name, action string) (ActionResult, error) {
	if err := ValidServiceName(name); err != nil {
		return ActionResult{}, err
	}
	if !Actions[action] {
		return ActionResult{}, ErrBadAction
	}
	var cmd string
	var args []string
	switch s.Kind {
	case InitOpenWrt:
		cmd, args = "/etc/init.d/"+name, []string{action}
	case InitSystemd:
		cmd, args = "systemctl", []string{action, name}
	default:
		return ActionResult{}, ErrNoInit
	}
	t0 := time.Now()
	res, err := s.run(ctx, s.actionTimeout(), cmd, args...)
	// 启停/自启动作之后立刻让缓存失效,否则接下来 2 秒内的状态查询会读到动作前的旧值,
	// 用户点了「启动」却看到还在「未运行」。不管成功失败都清(失败时状态也可能已经变了)。
	s.InvalidateStatus(name)
	if err != nil {
		return ActionResult{OK: false, Code: -1, Stderr: err.Error(), DurationMs: time.Since(t0).Milliseconds()}, nil
	}
	return ActionResult{OK: res.Code == 0, Code: res.Code, Stderr: strings.TrimSpace(res.Stderr), DurationMs: time.Since(t0).Milliseconds()}, nil
}

// WaitStopped 轮询到服务真正停下(procd stop 是异步收尾),或超时/ctx 结束返回 false。
// 每次轮询绕开 Services 的状态缓存,避免刚停下时读到动作前的结果;对齐上游停止动作的等待语义。
func (s *Services) WaitStopped(ctx context.Context, name string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		s.InvalidateStatus(name)
		info, err := s.StatusWithSnapshot(ctx, name, nil)
		if err == nil && !info.Running {
			return true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			s.InvalidateStatus(name)
			return false
		}
		select {
		case <-ctx.Done():
			s.InvalidateStatus(name)
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ReadProcUptime 读 /proc/uptime 的第一个数(系统已运行的秒数)。
func ReadProcUptime() (float64, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, errors.New("/proc/uptime 为空")
	}
	return strconv.ParseFloat(f[0], 64)
}

// readProcStarttime 读 /proc/<pid>/stat 里第 22 个字段 starttime(进程启动时刻,单位是 clock tick)。
// comm(第 2 字段)可能含空格和括号,所以从最后一个 ')' 之后的字段开始数。
func readProcStarttime(procDir string, pid int) (int64, error) {
	b, err := os.ReadFile(procDir + "/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, err
	}
	close := bytes.LastIndexByte(b, ')')
	if close < 0 || close+1 >= len(b) {
		return 0, errors.New("stat 里没有 comm 结束括号")
	}
	f := strings.Fields(string(b[close+1:]))
	// comm 之后第 1 个是 state(第 3 字段),第 N 字段落在 f[N-3]:starttime 是第 22 字段,下标 19。
	// 下标 20 是第 23 字段 vsize(进程虚拟内存字节数,内核进程通常是几 GB),拿它当启动时刻算出来的
	// 运行时长必为负数、被夹到 0,界面就会永远停在「不足 1 分钟」。真机对照:
	// pid 6183 的 starttime=470039680(/proc/uptime 4701602.94,算得 1206 秒 ≈ 20 分钟)。
	if len(f) < 20 {
		return 0, errors.New("stat 字段不足 22 个")
	}
	return strconv.ParseInt(f[19], 10, 64)
}

// processUptimeSeconds 按进程名 comm 在 /proc 里找这个进程,用「系统 uptime - 进程 starttime」算出它跑了多久。
// 同名可能有多个进程(内核重载时短暂并存),取 starttime 最小的那个(最先启动、当前在跑的实例)。
// 任一环节读不到返回 nil——界面显示「—」,不拿别的内核或别的时间猜。
func (s *Services) processUptimeSeconds(comm string) *int64 {
	return s.processUptimeSecondsWithSnapshot(comm, nil)
}

func (s *Services) procDirPath() string {
	if s.ProcDir != "" {
		return s.ProcDir
	}
	return "/proc"
}

// ReadProcSnapshot 用 Services 自己的 ProcDir 读一次快照,供 service/status 合并扫描用。
func (s *Services) ReadProcSnapshot() *ProcSnapshot {
	return ReadProcSnapshotDir(s.procDirPath())
}

func (s *Services) startTicksReader(procDir string) func(pid int) (int64, error) {
	if s.ProcStarttime != nil {
		return s.ProcStarttime
	}
	return func(pid int) (int64, error) { return readProcStarttime(procDir, pid) }
}

func (s *Services) procUptimeReader() func() (float64, error) {
	if s.ProcUptime != nil {
		return s.ProcUptime
	}
	return ReadProcUptime
}

func (s *Services) trackedProc(procDir, comm string) (trackedProc, bool) {
	s.procTrackMu.Lock()
	defer s.procTrackMu.Unlock()
	p, ok := s.procTrack[procDir+"\x00"+comm]
	return p, ok
}

func (s *Services) trackProc(procDir, comm string, p trackedProc) {
	s.procTrackMu.Lock()
	defer s.procTrackMu.Unlock()
	if s.procTrack == nil {
		s.procTrack = map[string]trackedProc{}
	}
	s.procTrack[procDir+"\x00"+comm] = p
}

func (s *Services) forgetTrackedProc(procDir, comm string) {
	s.procTrackMu.Lock()
	defer s.procTrackMu.Unlock()
	delete(s.procTrack, procDir+"\x00"+comm)
}

func (s *Services) clearTrackedProcs() {
	s.procTrackMu.Lock()
	defer s.procTrackMu.Unlock()
	s.procTrack = nil
}

// processUptimeSecondsWithSnapshot 按进程名 comm 取运行时长。
// 快路径(对齐 526 ProcessTracker):先验证上次缓存的 PID 的 starttime 未变,
// 只读 /proc/<pid>/stat 与 /proc/uptime 两个文件,不扫 /proc 目录;
// 缓存缺失或 PID 被复用/退出时才用传入的 snapshot(无 snapshot 则 FindProcs)重建。
func (s *Services) processUptimeSecondsWithSnapshot(comm string, snap *ProcSnapshot) *int64 {
	if comm == "" {
		return nil
	}
	procDir := s.procDirPath()
	readStart := s.startTicksReader(procDir)
	upFn := s.procUptimeReader()
	if mark, ok := s.trackedProc(procDir, comm); ok {
		ticks, err := readStart(mark.pid)
		if err == nil && ticks == mark.startTicks {
			up, err := upFn()
			if err != nil {
				return nil
			}
			return uptimeFromTicks(up, ticks)
		}
		s.forgetTrackedProc(procDir, comm)
	}
	var pids []int
	if snap != nil {
		for _, e := range snap.Entries {
			if e.PID <= 1 || e.PID == os.Getpid() || e.Comm != comm {
				continue
			}
			pids = append(pids, e.PID)
		}
	} else {
		pids = FindProcs(procDir, comm)
	}
	if len(pids) == 0 {
		return nil
	}
	var oldest int64
	bestPID := -1
	found := false
	for _, pid := range pids {
		ticks, err := readStart(pid)
		if err != nil || ticks < 0 {
			continue
		}
		if !found || ticks < oldest {
			oldest, bestPID, found = ticks, pid, true
		}
	}
	if !found {
		return nil
	}
	s.trackProc(procDir, comm, trackedProc{pid: bestPID, startTicks: oldest})
	up, err := upFn()
	if err != nil {
		return nil
	}
	return uptimeFromTicks(up, oldest)
}

func uptimeFromTicks(up float64, startTicks int64) *int64 {
	// starttime 的单位是 clock tick(Linux 上固定 100),换成秒;内核刚启动时可能算出负数,按 0 处理。
	secs := int64(up) - startTicks/100
	if secs < 0 {
		secs = 0
	}
	return &secs
}
