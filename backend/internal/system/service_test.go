package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type call struct {
	name string
	args string
}

// fakeRunner 按「命令 + 参数」查预设的结果,并记录调用。
func fakeRunner(res map[string]RunResult, calls *[]call) Runner {
	return func(ctx context.Context, name string, args ...string) (RunResult, error) {
		key := name + " " + strings.Join(args, " ")
		*calls = append(*calls, call{name, strings.Join(args, " ")})
		if r, ok := res[key]; ok {
			return r, nil
		}
		return RunResult{Code: 1}, nil
	}
}

func TestValidServiceName(t *testing.T) {
	for _, ok := range []string{"sing-box", "openbox-backend", "a", "a.b_c@d", "sing-box@1"} {
		if err := ValidServiceName(ok); err != nil {
			t.Errorf("%q 应合法: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-rf", "a b", "a;b", "a/b", "a$(x)", "a\nb", strings.Repeat("a", 65), "../x"} {
		if err := ValidServiceName(bad); !errors.Is(err, ErrBadName) {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
}

func TestDetectInit(t *testing.T) {
	has := func(paths ...string) func(string) bool {
		m := map[string]bool{}
		for _, p := range paths {
			m[p] = true
		}
		return func(p string) bool { return m[p] }
	}
	found := func(string) (string, error) { return "/bin/systemctl", nil }
	missing := func(string) (string, error) { return "", errors.New("no") }
	if got := DetectInit(has("/etc/openwrt_release", "/etc/init.d"), missing); got != InitOpenWrt {
		t.Errorf("openwrt: %s", got)
	}
	if got := DetectInit(has("/run/systemd/system"), found); got != InitSystemd {
		t.Errorf("systemd: %s", got)
	}
	// 装了 systemctl 但没在用 systemd 跑(比如容器)→ none
	if got := DetectInit(has(), found); got != InitNone {
		t.Errorf("none: %s", got)
	}
	// OpenWrt 判断优先
	if got := DetectInit(has("/etc/openwrt_release", "/etc/init.d", "/run/systemd/system"), found); got != InitOpenWrt {
		t.Errorf("openwrt 优先: %s", got)
	}
}

func TestStatusOpenWrt(t *testing.T) {
	var calls []call
	// CacheTTL: -1 关掉状态缓存——这个用例会在中途换掉 Run 再查一次,期望拿到新结果。
	s := &Services{CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, Run: fakeRunner(map[string]RunResult{
		"/etc/init.d/sing-box running": {Code: 0},
		"/etc/init.d/sing-box enabled": {Code: 0},
	}, &calls)}
	info, err := s.Status(context.Background(), "sing-box")
	if err != nil || !info.Running || info.Raw != "running\n" || info.Autostart == nil || !*info.Autostart {
		t.Fatalf("%+v %v", info, err)
	}
	// 没在跑、没开自启
	s.Run = fakeRunner(map[string]RunResult{}, &calls)
	info, _ = s.Status(context.Background(), "sing-box")
	if info.Running || info.Raw != "inactive\n" || info.Autostart == nil || *info.Autostart {
		t.Fatalf("%+v", info)
	}
}

func TestStatusOpenWrtUptime(t *testing.T) {
	// 假 /proc:两个 mihomo 进程(取 starttime 最小的那个),comm 带空格和括号验证 stat 解析。
	dir := t.TempDir()
	writeStat := func(pid int, comm string, startTicks int64) {
		d := filepath.Join(dir, strconv.Itoa(pid))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "comm"), []byte(comm+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// comm 之后:state(第 3 字段)…starttime(第 22 字段)、vsize(第 23 字段)。
		// 也就是 f[0]=state、f[19]=starttime、f[20]=vsize;vsize 用真实量级(约 3 GB)当干扰值,
		// 读歪到下标 20 就会算出负数、夹成 0,这条用例必须失败。
		fields := []string{"S", "1"}
		for i := 0; i < 17; i++ {
			fields = append(fields, "0")
		}
		fields = append(fields, strconv.FormatInt(startTicks, 10), "3221225472")
		stat := strconv.Itoa(pid) + " (" + comm + ") " + strings.Join(fields, " ") + "\n"
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeStat(200, "mihomo", 100*600)  // 600 秒前启动
	writeStat(201, "mihomo", 100*1200) // 更晚启动,应被忽略
	writeStat(300, "sing-box", 100*999)

	var calls []call
	s := &Services{CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true },
		ProcDir: dir, ProcUptime: func() (float64, error) { return 10000, nil },
		CoreComm: func() string { return "mihomo" },
		Run: fakeRunner(map[string]RunResult{
			"/etc/init.d/openbox running": {Code: 0},
			"/etc/init.d/openbox enabled": {Code: 0},
		}, &calls)}
	info, err := s.Status(context.Background(), "openbox")
	if err != nil || !info.Running {
		t.Fatalf("%+v %v", info, err)
	}
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("uptime=%v want 9400 (10000 - 600)", info.UptimeSeconds)
	}

	// 没在跑时不给运行时长
	calls = nil
	s.Run = fakeRunner(map[string]RunResult{}, &calls)
	info, _ = s.Status(context.Background(), "openbox")
	if info.Running || info.UptimeSeconds != nil {
		t.Fatalf("没在跑不该有运行时长: %+v", info)
	}
}

func TestStatusSystemd(t *testing.T) {
	var calls []call
	// CacheTTL: -1 关掉状态缓存(同上,中途换 Run 要立刻生效)。
	s := &Services{CacheTTL: -1, Kind: InitSystemd, ProcUptime: func() (float64, error) { return 1000.5, nil }, Run: fakeRunner(map[string]RunResult{
		"systemctl is-active sing-box":                                             {Stdout: "active\n"},
		"systemctl is-enabled sing-box":                                            {Stdout: "enabled\n"},
		"systemctl show sing-box --property=ActiveEnterTimestampMonotonic --value": {Stdout: "400000000\n"},
	}, &calls)}
	info, err := s.Status(context.Background(), "sing-box")
	if err != nil || !info.Running || info.Raw != "active" {
		t.Fatalf("%+v %v", info, err)
	}
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 600 {
		t.Fatalf("uptime=%v", info.UptimeSeconds)
	}
	// 非 active:不查运行时长
	calls = nil
	s.Run = fakeRunner(map[string]RunResult{"systemctl is-active sing-box": {Stdout: "failed\n", Code: 3}}, &calls)
	info, _ = s.Status(context.Background(), "sing-box")
	if info.Running || info.Raw != "failed" || info.UptimeSeconds != nil {
		t.Fatalf("%+v", info)
	}
	for _, c := range calls {
		if strings.Contains(c.args, "show") {
			t.Fatalf("没在跑不该查运行时长: %+v", calls)
		}
	}
}

func TestStatusNoInitAndBadName(t *testing.T) {
	s := &Services{Kind: InitNone, Run: func(context.Context, string, ...string) (RunResult, error) { return RunResult{}, nil }}
	if _, err := s.Status(context.Background(), "sing-box"); !errors.Is(err, ErrNoInit) {
		t.Fatalf("err=%v", err)
	}
	if _, err := s.Status(context.Background(), "a;b"); !errors.Is(err, ErrBadName) {
		t.Fatalf("err=%v", err)
	}
}

func TestDo(t *testing.T) {
	var calls []call
	run := fakeRunner(map[string]RunResult{
		"/etc/init.d/sing-box restart": {Code: 0},
		"systemctl start sing-box":     {Code: 1, Stderr: "Job failed\n"},
	}, &calls)
	ow := &Services{Kind: InitOpenWrt, Exists: func(string) bool { return true }, Run: run}
	r, err := ow.Do(context.Background(), "sing-box", "restart")
	if err != nil || !r.OK || r.Code != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	sd := &Services{Kind: InitSystemd, Run: run}
	r, err = sd.Do(context.Background(), "sing-box", "start")
	if err != nil || r.OK || r.Code != 1 || r.Stderr != "Job failed" {
		t.Fatalf("失败应带退出码和 stderr: %+v %v", r, err)
	}
	if calls[len(calls)-1].name != "systemctl" || calls[len(calls)-1].args != "start sing-box" {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestDoRejects(t *testing.T) {
	ran := false
	s := &Services{Kind: InitSystemd, Run: func(context.Context, string, ...string) (RunResult, error) { ran = true; return RunResult{}, nil }}
	for _, bad := range []string{"", "reload", "kill", "start;reboot", "RESTART", "mask"} {
		if _, err := s.Do(context.Background(), "sing-box", bad); !errors.Is(err, ErrBadAction) {
			t.Errorf("%q 应拒绝: %v", bad, err)
		}
	}
	if _, err := s.Do(context.Background(), "--now", "start"); !errors.Is(err, ErrBadName) {
		t.Errorf("以 - 开头的服务名应拒绝: %v", err)
	}
	if _, err := (&Services{Kind: InitNone, Run: s.Run}).Do(context.Background(), "x", "start"); !errors.Is(err, ErrNoInit) {
		t.Errorf("没有服务管理器: %v", err)
	}
	if ran {
		t.Fatal("被拒绝的请求不该运行任何命令")
	}
}

func TestDoCommandCannotStartAndTimeout(t *testing.T) {
	s := &Services{Kind: InitSystemd, Run: func(context.Context, string, ...string) (RunResult, error) {
		return RunResult{}, errors.New("exec: not found")
	}}
	r, err := s.Do(context.Background(), "sing-box", "start")
	if err != nil || r.OK || r.Code != -1 || !strings.Contains(r.Stderr, "not found") {
		t.Fatalf("%+v %v", r, err)
	}
	slow := &Services{Kind: InitSystemd, ActionTimeout: 20 * time.Millisecond, Run: func(ctx context.Context, _ string, _ ...string) (RunResult, error) {
		<-ctx.Done()
		return RunResult{}, ctx.Err()
	}}
	r, _ = slow.Do(context.Background(), "sing-box", "restart")
	if r.OK || !strings.Contains(r.Stderr, "超时") {
		t.Fatalf("超时: %+v", r)
	}
}

func TestExecRunnerExitCode(t *testing.T) {
	res, err := ExecRunner(context.Background(), "sh", "-c", "echo out; echo err >&2; exit 3")
	if err != nil || res.Code != 3 || strings.TrimSpace(res.Stdout) != "out" || strings.TrimSpace(res.Stderr) != "err" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := ExecRunner(context.Background(), "/no/such/binary"); err == nil {
		t.Fatal("启动不了应返回 error")
	}
}

// init 脚本不存在时要单独报 MissingScriptError,上层才能给「重新运行安装脚本」这种可照做的提示。
// 起因:卸载脚本 scripts/uninstall.sh 会 rm -f /etc/init.d/openbox,之后面板三项状态都是「—」,
// 而原来的报错只说「查询服务状态失败」,用户看不出缺的是哪个文件。
func TestStatusReportsMissingScript(t *testing.T) {
	s := &Services{
		Kind:   InitOpenWrt,
		Exists: func(string) bool { return false },
		Run: func(context.Context, string, ...string) (RunResult, error) {
			t.Fatal("脚本都不在,不该去执行")
			return RunResult{}, nil
		},
	}
	_, err := s.Status(context.Background(), "openbox")
	var miss *MissingScriptError
	if !errors.As(err, &miss) {
		t.Fatalf("应是 MissingScriptError,实际 %T %v", err, err)
	}
	if miss.Path != "/etc/init.d/openbox" {
		t.Errorf("路径不对: %s", miss.Path)
	}
	if !strings.Contains(miss.Error(), "/etc/init.d/openbox") {
		t.Errorf("错误文案该带上路径: %s", miss.Error())
	}
}

// 脚本在的时候行为不变(不能因为加了检查就把正常路径弄坏)。
func TestStatusRunsWhenScriptExists(t *testing.T) {
	s := &Services{
		Kind:   InitOpenWrt,
		Exists: func(string) bool { return true },
		Run: fakeRunner(map[string]RunResult{
			"/etc/init.d/openbox running": {Code: 0},
			"/etc/init.d/openbox enabled": {Code: 0},
		}, &[]call{}),
		CacheTTL: -1,
	}
	info, err := s.Status(context.Background(), "openbox")
	if err != nil || !info.Running {
		t.Fatalf("%+v %v", info, err)
	}
}
