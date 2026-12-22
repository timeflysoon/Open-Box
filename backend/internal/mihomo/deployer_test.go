package mihomo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatch"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// ---------- 假件 ----------

const testFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type fakeSvc struct {
	mu      sync.Mutex
	running bool
	calls   []string
	// failAction 指定的动作返回失败
	failAction string
	// afterStart 在 start/restart 成功后被调用(用来模拟内核起来 / 起不来)
	afterStart func()
	// dieAfterStart:起来了立刻又没(procd 拉起后崩掉的样子)—— 状态照样要报「没在跑」。
	dieAfterStart bool
}

func (f *fakeSvc) setDie(v bool) {
	f.mu.Lock()
	f.dieAfterStart = v
	f.mu.Unlock()
}

func (f *fakeSvc) Status(context.Context, string) (system.ServiceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return system.ServiceInfo{Running: f.running}, nil
}

func (f *fakeSvc) Do(_ context.Context, _, action string) (system.ActionResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, action)
	fail := action == f.failAction
	after := f.afterStart
	if !fail && (action == "start" || action == "restart") {
		f.running = !f.dieAfterStart
	} else if !fail && action == "stop" {
		f.running = false
	}
	f.mu.Unlock()
	if fail {
		return system.ActionResult{Code: 1, Stderr: "boom"}, nil
	}
	if after != nil && (action == "start" || action == "restart") {
		after()
	}
	return system.ActionResult{OK: true, Code: 0}, nil
}

func (f *fakeSvc) callList() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

type fakeBuild struct {
	res *BuildResult
	err error
}

func (b fakeBuild) BuildMihomo(context.Context) (*BuildResult, error) { return b.res, b.err }

func testResult(addr, secret string) *BuildResult {
	m := NewOrdered()
	m.Set("external-controller", addr)
	m.Set("secret", secret)
	m.Set("mode", "rule")
	return &BuildResult{Config: m, Fingerprint: testFingerprint}
}

// newDep 造一个部署器:配置目录用临时目录,mihomo 可执行文件用假脚本(永远 `-t` 通过)。
// fakeExe 造一个假的可执行文件:按 exit 退出。Windows 上只有 .bat 能被 exec 执行,
// 所以按 runtime.GOOS 选形态(CI 是 Linux、本机是 Windows,两边都要能跑)。
func fakeExe(t *testing.T, dir string, exit int, stderr string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, "mihomo.bat")
		body := "@echo off\r\n"
		if stderr != "" {
			body += "echo " + stderr + " 1>&2\r\n"
		}
		body += "exit /b " + strconv.Itoa(exit) + "\r\n"
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(dir, "mihomo")
	body := "#!/bin/sh\n"
	if stderr != "" {
		body += "echo '" + stderr + "' >&2\n"
	}
	body += "exit " + strconv.Itoa(exit) + "\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// newDep 造一个部署器:配置目录用临时目录,mihomo 可执行文件用假件(永远 `-t` 通过)。
func newDep(t *testing.T, svc *fakeSvc, res *BuildResult) *Deployer {
	t.Helper()
	dir := t.TempDir()
	return &Deployer{
		Build:         fakeBuild{res: res},
		Paths:         ArtifactPaths{Config: filepath.Join(dir, "mihomo.yaml")},
		Mihomo:        fakeExe(t, dir, 0, ""),
		Service:       svc,
		ServiceName:   "openbox",
		HealthTimeout: 80 * time.Millisecond,
		Poll:          5 * time.Millisecond,
	}
}

// fakeController 起一个假的 mihomo 控制接口,带 secret 校验。
func fakeController(t *testing.T, secret string) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret != "" && r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte(`{"meta":true,"version":"v1.19.34-openbox.22"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, strings.TrimPrefix(srv.URL, "http://")
}

// ---------- 流程 ----------

// 服务没在跑:启动 → 控制接口 200 → 成功;配置写成 mihomo.yaml 且权限 0600。
func TestMihomoDeployFirstTime(t *testing.T) {
	srv, addr := fakeController(t, "s3cret")
	_ = srv
	svc := &fakeSvc{}
	d := newDep(t, svc, testResult(addr, "s3cret"))
	res := d.Deploy(context.Background())
	if !res.OK || res.Stage != MihomoStageRunning || res.BadTags == nil {
		t.Fatalf("%+v", res)
	}
	// 部署成功后还要打开开机自启(上游行为:装完/部署后重启会自动回来)
	if svc.callList() != "start,enable" {
		t.Fatalf("调用:%s", svc.callList())
	}
	b, err := os.ReadFile(d.Paths.Config)
	if err != nil || !strings.Contains(string(b), "external-controller") {
		t.Fatalf("配置没写对:%v %s", err, b)
	}
	// Windows 上没有 0600 权限位(文件权限是另一套机制),这条只在类 Unix 上判;
	// CI(Linux)会走到,本机(Windows)跳过。与仓库里其它权限类断言同一口径。
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(d.Paths.Config); fi.Mode().Perm() != 0o600 {
			t.Fatalf("含 secret 的配置必须 0600:%v", fi.Mode())
		}
	}
	if _, err := os.Stat(d.PrevPath()); !os.IsNotExist(err) {
		t.Fatalf("第一次部署没有旧配置可备份:%v", err)
	}
	if _, err := os.Stat(d.Paths.Config + ".candidate"); !os.IsNotExist(err) {
		t.Fatalf("临时校验文件要删掉:%v", err)
	}
}

// 校验不过(-t 失败)时什么都不碰。
func TestMihomoDeployCheckFailsTouchesNothing(t *testing.T) {
	dir := t.TempDir()
	svc := &fakeSvc{}
	d := &Deployer{
		Build:         fakeBuild{res: testResult("127.0.0.1:1", "x")},
		Paths:         ArtifactPaths{Config: filepath.Join(dir, "mihomo.yaml")},
		Mihomo:        fakeExe(t, dir, 1, "bad config"),
		Service:       svc,
		ServiceName:   "openbox",
		HealthTimeout: 50 * time.Millisecond,
		Poll:          time.Millisecond,
	}
	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageValidate || !strings.Contains(res.Message, "bad config") {
		t.Fatalf("%+v", res)
	}
	if svc.callList() != "" {
		t.Fatalf("校验失败不该动服务:%s", svc.callList())
	}
	if _, err := os.Stat(d.Paths.Config); !os.IsNotExist(err) {
		t.Fatalf("不该写正式配置:%v", err)
	}
}

// 控制接口答不上话(401,正是真机那次问题的形状):511 的口径是恢复原内核设置,
// stage=start、提示「未收到目标内核的控制接口响应,已恢复原内核设置」,不换回直连。
func TestMihomoDeployVerifyFailsRestoresKernel(t *testing.T) {
	_, goodAddr := fakeController(t, "old-secret")
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer badSrv.Close()
	badAddr := strings.TrimPrefix(badSrv.URL, "http://")

	svc := &fakeSvc{running: true}
	d := newDep(t, svc, testResult(badAddr, "new-secret"))
	// 先放一份「旧配置」,它的控制接口是好的
	old := testResult(goodAddr, "old-secret")
	oldText, _ := MarshalYAML(old.Config)
	if err := os.WriteFile(d.Paths.Config, oldText, 0o600); err != nil {
		t.Fatal(err)
	}

	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageStart {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(res.Message, "未收到目标内核的控制接口响应") {
		t.Fatalf("原因应是控制接口没答话:%s", res.Message)
	}
	if !strings.Contains(res.Message, "已恢复原内核设置") {
		t.Fatalf("应说明已恢复原内核设置:%s", res.Message)
	}
	// 调用序列:restart(新配置)→ restart(恢复原内核);不 stop、不回直连
	if c := svc.callList(); c != "restart,restart" {
		t.Fatalf("调用序列:%s", c)
	}
	// 落盘的应是恢复后的旧配置
	text, err := os.ReadFile(d.Paths.Config)
	if err != nil || !strings.Contains(string(text), "old-secret") {
		t.Fatalf("该写回旧配置:%v %s", err, text)
	}
}

// fakeLog 是一份会增长的 syslog:内核每崩一次就多一行,标记之后才看得到新的 FATAL。
type fakeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *fakeLog) add(line string) {
	l.mu.Lock()
	l.lines = append(l.lines, line)
	l.mu.Unlock()
}

func (l *fakeLog) get(context.Context) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.lines...)
}

// testResultTun 是一份带 tun 段的配置(auto_redirect 按参数)。
func testResultTun(addr, secret string, autoRedirect bool) *BuildResult {
	m := NewOrdered()
	m.Set("external-controller", addr)
	m.Set("secret", secret)
	m.Set("mode", "rule")
	tun := NewOrdered()
	tun.Set("enable", true)
	tun.Set("auto-redirect", autoRedirect)
	m.Set("tun", tun)
	return &BuildResult{Config: m, Fingerprint: testFingerprint}
}

// 起不来:按内核原话原样再起一次(tun 撞旧状态),仍不行就恢复原内核设置。
// 511 的提示是「内核没有进入运行状态,<恢复结果>」,stage=start。
func TestMihomoDeployReportsKernelFatal(t *testing.T) {
	_, addr := fakeController(t, "s")
	log := &fakeLog{}
	svc := &fakeSvc{running: true, dieAfterStart: true}
	pid := 300
	svc.afterStart = func() {
		// 每次崩都是新进程,syslog 里多一行(sing-tun 把 tun 的错误原话写在 msg 里)
		pid++
		log.add(`Fri Dec  4 21:35:08 2026 daemon.err mihomo[` + strconv.Itoa(pid) +
			`]: time="2026-12-04T21:35:08Z" level=fatal msg="Start TUN listening error: configure tun interface: device or resource busy"`)
	}
	d := newDep(t, svc, testResult(addr, "s"))
	d.KernelLog = log.get
	old := kernelwatch.StartRetrySettle
	kernelwatch.StartRetrySettle = time.Millisecond
	t.Cleanup(func() { kernelwatch.StartRetrySettle = old })

	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageStart {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(res.Message, reasonNotRunning) {
		t.Fatalf("原因应是内核没有进入运行状态:%s", res.Message)
	}
	// 恢复原内核时内核照样起不来,要如实说恢复失败
	if !strings.Contains(res.Message, "恢复原内核失败："+reasonNotRunning) {
		t.Fatalf("恢复失败要如实说:%s", res.Message)
	}
	// 起 tun 撞旧状态:原样再起一次(restart → restart),第二次还不行就恢复原内核(再 restart)
	if c := svc.callList(); c != "restart,restart,restart" {
		t.Fatalf("调用序列:%s", c)
	}
}

// 511 的 mihomo 没有 auto_redirect 降级:带 auto-redirect 原话时只原样再起一次,
// 仍不行就恢复原内核设置,不会重新生成一份纯 tun 配置(实测 0/2/8 秒都不降级)。
func TestMihomoDeployAutoRedirectRetriesButDoesNotDegrade(t *testing.T) {
	_, addr := fakeController(t, "s")
	log := &fakeLog{}
	svc := &fakeSvc{running: true, dieAfterStart: true}
	pid := 300
	svc.afterStart = func() {
		pid++
		log.add(`Fri Dec  4 21:35:08 2026 daemon.err mihomo[` + strconv.Itoa(pid) +
			`]: time="2026-12-04T21:35:08Z" level=fatal msg="Start TUN listening error: auto redirect: set route: no buffer space available"`)
	}
	d := newDep(t, svc, testResultTun(addr, "s", true))
	d.KernelLog = log.get
	old := kernelwatch.StartRetrySettle
	kernelwatch.StartRetrySettle = time.Millisecond
	t.Cleanup(func() { kernelwatch.StartRetrySettle = old })

	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageStart {
		t.Fatalf("不该降级成纯 tun:%+v", res)
	}
	if strings.Contains(res.Message, "纯 tun") {
		t.Fatalf("511 mihomo 不降级:%s", res.Message)
	}
	// 落盘的仍是这份带 auto-redirect 的配置(没被重新生成过)
	text, err := os.ReadFile(d.Paths.Config)
	if err != nil || !strings.Contains(string(text), `"auto-redirect":true`) {
		t.Fatalf("配置不该被改写:%v %s", err, text)
	}
	if res.Watch != nil {
		t.Fatal("511 mihomo 没有后台盯防")
	}
}

// 启动失败也要回滚。
func TestMihomoDeployStartFailsRollsBack(t *testing.T) {
	_, addr := fakeController(t, "s")
	svc := &fakeSvc{running: true, failAction: "restart"}
	d := newDep(t, svc, testResult(addr, "s"))
	oldText, _ := MarshalYAML(testResult(addr, "s").Config)
	if err := os.WriteFile(d.Paths.Config, oldText, 0o600); err != nil {
		t.Fatal(err)
	}
	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageStart || !res.RolledBack {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(res.Message, "boom") {
		t.Fatalf("要带上原因:%s", res.Message)
	}
}

// 生成失败走 validate,不碰任何东西。
func TestMihomoDeployBuildFails(t *testing.T) {
	svc := &fakeSvc{}
	d := newDep(t, svc, nil)
	d.Build = fakeBuild{err: errors.New("装配坏了")}
	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageValidate || !strings.Contains(res.Message, "装配坏了") {
		t.Fatalf("%+v", res)
	}
	if svc.callList() != "" {
		t.Fatalf("不该动服务:%s", svc.callList())
	}
}

// 并发第二次要回 Busy,不进响应体。
func TestMihomoDeployBusy(t *testing.T) {
	_, addr := fakeController(t, "s")
	svc := &fakeSvc{}
	d := newDep(t, svc, testResult(addr, "s"))
	// 占住锁
	d.mu.Lock()
	res := d.Deploy(context.Background())
	d.mu.Unlock()
	if !res.Busy {
		t.Fatalf("第二次应回 Busy:%+v", res)
	}
}

// 部署成功要调 SavePlan(把故障转移计划存下来)——sing-box 那条一直有,mihomo 这条漏过:
// 真机上配了 failover 组、部署成功,failover.json 仍是空的、failover/status 的 groups 一直空。
func TestMihomoDeploySavesFailoverPlan(t *testing.T) {
	srv, addr := fakeController(t, "s3cret")
	defer srv.Close()
	var saved []any
	d := newDep(t, &fakeSvc{}, testResult(addr, "s3cret"))
	d.SavePlan = func(v any) error { saved = append(saved, v); return nil }
	res := d.Deploy(context.Background())
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	if len(saved) != 1 {
		t.Fatalf("SavePlan 应该被调一次,实际 %d 次", len(saved))
	}
}

// SavePlan 失败不改变部署结果(内核是好的),错误写进 Message。
func TestMihomoDeploySavePlanFailureKeepsOK(t *testing.T) {
	srv, addr := fakeController(t, "s3cret")
	defer srv.Close()
	d := newDep(t, &fakeSvc{}, testResult(addr, "s3cret"))
	d.SavePlan = func(any) error { return errors.New("磁盘满了") }
	res := d.Deploy(context.Background())
	if !res.OK || !strings.Contains(res.Message, "磁盘满了") {
		t.Fatalf("%+v", res)
	}
}

// 部署成功要记录输入指纹(Track),否则 pendingRestart 永远清不掉。
func TestMihomoDeployRecordsFingerprint(t *testing.T) {
	srv, addr := fakeController(t, "s3cret")
	defer srv.Close()
	rec := &fakeTracker{fp: singbox.Fingerprint{"d:nodes": "abc"}}
	d := newDep(t, &fakeSvc{}, testResult(addr, "s3cret"))
	d.Track = rec
	res := d.Deploy(context.Background())
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	if rec.snapshotCalls != 1 || rec.recordCalls != 1 {
		t.Fatalf("Snapshot/Record 应各调一次,实际 %d/%d", rec.snapshotCalls, rec.recordCalls)
	}
	if rec.recorded["d:nodes"] != "abc" {
		t.Fatalf("记录的指纹不对:%v", rec.recorded)
	}
}

type fakeTracker struct {
	fp            singbox.Fingerprint
	snapshotCalls int
	recordCalls   int
	recorded      singbox.Fingerprint
}

func (f *fakeTracker) Snapshot(context.Context) (singbox.Fingerprint, error) {
	f.snapshotCalls++
	return f.fp, nil
}

func (f *fakeTracker) Record(fp singbox.Fingerprint) error {
	f.recordCalls++
	f.recorded = fp
	return nil
}

// 511 的 mihomo 没有「3 秒后再看一眼」的第二眼,也没有后台盯防:
// 起来立刻又崩的,部署当场判失败(stage=start),不交出 Watch。
func TestMihomoNoSecondLookOrWatch(t *testing.T) {
	_, addr := fakeController(t, "s")
	svc := &fakeSvc{running: true, dieAfterStart: true}
	d := newDep(t, svc, testResult(addr, "s"))
	res := d.Deploy(context.Background())
	if res.OK || res.Stage != MihomoStageStart || res.Watch != nil {
		t.Fatalf("511 mihomo 应返回 start 且不交出盯防: %+v", res)
	}
	if !strings.Contains(res.Message, reasonNotRunning) {
		t.Fatalf("原因应是内核没有进入运行状态:%s", res.Message)
	}
}

// 511 在启动成功后才写 mihomo.inputs:部署失败/回滚时旧指纹文件必须原样保留。
func TestMihomoDeployFailureKeepsOldInputs(t *testing.T) {
	_, addr := fakeController(t, "s")
	svc := &fakeSvc{running: true, failAction: "restart"}
	d := newDep(t, svc, testResult(addr, "s"))
	d.Paths.Inputs = filepath.Join(filepath.Dir(d.Paths.Config), "mihomo.inputs")
	const oldFP = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := os.WriteFile(d.Paths.Inputs, []byte(oldFP), 0o600); err != nil {
		t.Fatal(err)
	}
	res := d.Deploy(context.Background())
	if res.OK {
		t.Fatalf("应失败: %+v", res)
	}
	got, err := os.ReadFile(d.Paths.Inputs)
	if err != nil || string(got) != oldFP {
		t.Fatalf("失败部署不该覆盖旧 mihomo.inputs: %v %q", err, got)
	}
}
