package kernelwatchdog

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeKernel 是测试里的内核与面板。
type fakeKernel struct {
	mu sync.Mutex

	running   bool
	autostart bool
	busy      bool
	// deployStageRunning 持久化部署状态为 running(530 的 isDeployStageRunning)。
	deployStageRunning bool
	// restartErr 非空:拉起内核这一步直接失败。
	restartErr error
	// stayDown:拉起之后内核仍然没在跑(模拟拉起失败)。
	stayDown bool
	summary  string
	// runErr 非空:读状态直接报错。
	runErr error

	restarted  int
	fused      int
	recorded   []string
	panelReset time.Time
}

func (f *fakeKernel) Running(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runErr != nil {
		return false, f.runErr
	}
	return f.running, nil
}

func (f *fakeKernel) Autostart(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.autostart, nil
}

func (f *fakeKernel) Restart(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarted++
	if f.restartErr != nil {
		return f.restartErr
	}
	if !f.stayDown {
		f.running = true
	}
	return nil
}

func (f *fakeKernel) CrashSummary(context.Context) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.summary == "" {
		return NoCrashSummary
	}
	return f.summary
}

func (f *fakeKernel) Fuse(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fused++
	f.running = false
	f.autostart = false
	return nil
}

func (f *fakeKernel) Busy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy
}

func (f *fakeKernel) DeployStageRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deployStageRunning
}

func (f *fakeKernel) PanelRestartedAt() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.panelReset
}

func (f *fakeKernel) Record(_ context.Context, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, msg)
}

func (f *fakeKernel) snapshot() (restarted, fused int, recorded []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.restarted, f.fused, append([]string{}, f.recorded...)
}

// newWD 造一个看门狗:间隔、宽限、窗口都调小,等待直接返回 true(不真的睡)。
func newWD(k *fakeKernel, now func() time.Time) *Watchdog {
	return New(k, Options{
		Interval: time.Millisecond, Grace: time.Minute, Window: 10 * time.Minute,
		VerifyAfter: time.Millisecond, VerifyWait: 2 * time.Millisecond,
		Now: now, Sleep: func(context.Context, time.Duration) bool { return true },
	})
}

func TestWatchdogWaitsOneIntervalBeforeFirstCheck(t *testing.T) {
	k := &fakeKernel{running: false, autostart: true}
	w := New(k, Options{
		Interval: 80 * time.Millisecond, Grace: time.Minute, Window: 10 * time.Minute,
		VerifyAfter: time.Millisecond, VerifyWait: 2 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)
	if r, _, _ := k.snapshot(); r != 0 {
		cancel()
		<-done
		t.Fatalf("启动后的第一个间隔内不应检查/拉起内核: restarted=%d", r)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if r, _, _ := k.snapshot(); r == 1 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("等待一个间隔后应执行首次检查并拉起内核")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestWatchdogIgnoresHealthyAndGuardedStates(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		k    *fakeKernel
	}{
		{"内核在跑", &fakeKernel{running: true, autostart: true}},
		{"自启关着(用户手动停的 / 回滚关掉的)", &fakeKernel{running: false, autostart: false}},
		{"部署正在进行", &fakeKernel{running: false, autostart: true, busy: true}},
		{"持久化部署状态 running", &fakeKernel{running: false, autostart: true, deployStageRunning: true}},
		{"读不到状态", &fakeKernel{running: false, autostart: true, runErr: errors.New("ubus 挂了")}},
		{"面板刚重启过内核(宽限内)", &fakeKernel{running: false, autostart: true, panelReset: now.Add(-10 * time.Second)}},
	}
	for _, c := range cases {
		w := newWD(c.k, func() time.Time { return now })
		w.Check(context.Background())
		if r, f, rec := c.k.snapshot(); r != 0 || f != 0 || len(rec) != 0 {
			t.Fatalf("%s: 不该动内核: restarted=%d fused=%d recorded=%v", c.name, r, f, rec)
		}
	}
}

func TestWatchdogRestartsOnceThenKeepsWatching(t *testing.T) {
	now := time.Now()
	k := &fakeKernel{running: false, autostart: true}
	w := newWD(k, func() time.Time { return now })
	w.Check(context.Background())
	r, f, rec := k.snapshot()
	if r != 1 || f != 0 || len(rec) != 0 {
		t.Fatalf("第一次异常应只拉起、不熔断、不写状态: restarted=%d fused=%d recorded=%v", r, f, rec)
	}
	if !k.running {
		t.Fatal("内核应已被拉起")
	}
}

func TestWatchdogFusesWhenRestartDoesNotBringKernelUp(t *testing.T) {
	now := time.Now()
	k := &fakeKernel{running: false, autostart: true, stayDown: true, summary: "FATAL[0000] start service: x"}
	w := newWD(k, func() time.Time { return now })
	w.Check(context.Background())
	r, f, rec := k.snapshot()
	if r != 1 || f != 1 || len(rec) != 1 {
		t.Fatalf("拉起后仍没在跑应熔断: restarted=%d fused=%d recorded=%v", r, f, rec)
	}
	want := "内核异常停机且自动恢复失败（重启后内核仍未运行），已恢复直连。最近内核日志：FATAL[0000] start service: x"
	if rec[0] != want {
		t.Fatalf("熔断提示应逐字对齐 511:\n得到 %q\n想要 %q", rec[0], want)
	}
}

func TestWatchdogFusesWhenRestartCommandFails(t *testing.T) {
	now := time.Now()
	k := &fakeKernel{running: false, autostart: true, restartErr: errors.New("Command failed")}
	w := newWD(k, func() time.Time { return now })
	w.Check(context.Background())
	_, f, rec := k.snapshot()
	if f != 1 || len(rec) != 1 || !strings.Contains(rec[0], "内核异常停机且自动恢复失败（Command failed）") {
		t.Fatalf("拉起命令失败应熔断并带上原因: fused=%d recorded=%v", f, rec)
	}
}

func TestWatchdogFusesOnSecondAbnormalWithinWindow(t *testing.T) {
	now := time.Now()
	k := &fakeKernel{running: false, autostart: true}
	w := newWD(k, func() time.Time { return now })

	w.Check(context.Background()) // 第一次:拉起
	if !k.running {
		t.Fatal("第一次应把内核拉起来")
	}
	// 内核又停了,90 秒后看门狗再看一次(在 10 分钟窗口内)
	k.mu.Lock()
	k.running = false
	k.mu.Unlock()
	now = now.Add(90 * time.Second)
	w.Check(context.Background())

	_, f, rec := k.snapshot()
	if f != 1 || len(rec) != 1 {
		t.Fatalf("10 分钟内再次异常应熔断: fused=%d recorded=%v", f, rec)
	}
	want := "内核在 10 分钟 内再次异常熔断停机，已恢复直连。最近内核日志：" + NoCrashSummary
	if rec[0] != want {
		t.Fatalf("熔断提示应逐字对齐 511:\n得到 %q\n想要 %q", rec[0], want)
	}
}

func TestWatchdogTreatsAbnormalAfterWindowAsFirst(t *testing.T) {
	now := time.Now()
	k := &fakeKernel{running: false, autostart: true}
	w := newWD(k, func() time.Time { return now })

	w.Check(context.Background()) // 第一次:拉起
	k.mu.Lock()
	k.running = false
	k.mu.Unlock()
	now = now.Add(11 * time.Minute) // 超过 10 分钟窗口
	w.Check(context.Background())

	r, f, rec := k.snapshot()
	if r != 2 || f != 0 || len(rec) != 0 {
		t.Fatalf("超过窗口的再次异常应按第一次处理(只拉起): restarted=%d fused=%d recorded=%v", r, f, rec)
	}
}

func TestFormatWindow(t *testing.T) {
	cases := map[time.Duration]string{
		30 * time.Second: "30 秒",
		10 * time.Minute: "10 分钟",
		90 * time.Minute: "1 小时",
	}
	for d, want := range cases {
		if got := FormatWindow(d); got != want {
			t.Fatalf("FormatWindow(%s) = %q,想要 %q", d, got, want)
		}
	}
}
