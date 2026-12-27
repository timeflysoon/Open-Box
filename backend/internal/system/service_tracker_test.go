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

func writeFakeProcStat(t testing.TB, dir string, pid int, comm string, startTicks int64) {
	t.Helper()
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid), name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFakeProcEntry(t, dir, pid, comm, "/usr/bin/"+comm)
	fields := []string{"S", "1"}
	for i := 0; i < 17; i++ {
		fields = append(fields, "0")
	}
	fields = append(fields, strconv.FormatInt(startTicks, 10), "3221225472")
	write("stat", []byte(strconv.Itoa(pid)+" ("+comm+") "+strings.Join(fields, " ")+"\n"))
}

func runningOpenBoxRunner() Runner {
	return fakeRunner(map[string]RunResult{
		"/etc/init.d/openbox running": {Code: 0, Stdout: "running\n"},
		"/etc/init.d/openbox enabled": {Code: 0},
		"/etc/init.d/openbox start":   {Code: 0},
	}, &[]call{})
}

// 第一次解析后缓存 PID+startTicks;第二次只读缓存 PID 的 stat(O(1)),不遍历其它同名进程;
// Do 动作后缓存失效,下次重新解析。
func TestStatusCachedProcO1AndInvalidateOnDo(t *testing.T) {
	dir := t.TempDir()
	writeFakeProcStat(t, dir, 201, "mihomo", 100*600)
	writeFakeProcStat(t, dir, 202, "mihomo", 100*1200)
	ticks := map[int]int64{201: 100 * 600, 202: 100 * 1200}
	calls := map[int]int{}
	upCalls := 0
	s := &Services{
		CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, ProcDir: dir,
		CoreComm: func() string { return "mihomo" },
		ProcStarttime: func(pid int) (int64, error) {
			calls[pid]++
			v, ok := ticks[pid]
			if !ok {
				return 0, os.ErrNotExist
			}
			return v, nil
		},
		ProcUptime: func() (float64, error) { upCalls++; return 10000, nil },
		Run:        runningOpenBoxRunner(),
	}
	ctx := context.Background()
	snap := s.ReadProcSnapshot()
	info, err := s.StatusWithSnapshot(ctx, "openbox", snap)
	if err != nil || !info.Running || info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("首次=%+v err=%v", info, err)
	}
	if calls[201] != 1 || calls[202] != 1 {
		t.Fatalf("首次应读取两个候选 starttime: %v", calls)
	}
	calls = map[int]int{}
	info, err = s.StatusWithSnapshot(ctx, "openbox", snap)
	if err != nil || info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("二次=%+v err=%v", info, err)
	}
	if calls[201] != 1 || calls[202] != 0 {
		t.Fatalf("缓存命中只该读缓存 PID 201 的 stat: %v", calls)
	}
	if upCalls != 2 {
		t.Fatalf("每次读取 uptime 重新算时长: upCalls=%d", upCalls)
	}
	// Do 后必须清追踪缓存,重新解析所有同名进程。
	if _, err := s.Do(ctx, "openbox", "start"); err != nil {
		t.Fatal(err)
	}
	calls = map[int]int{}
	info, err = s.StatusWithSnapshot(ctx, "openbox", snap)
	if err != nil || info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("动作后=%+v err=%v", info, err)
	}
	if calls[201] != 1 || calls[202] != 1 {
		t.Fatalf("动作后应重新解析候选: %v", calls)
	}
}

// 缓存 PID 消失时回退到快照里剩下的进程,不返回旧 uptime。
func TestProcTrackerRebuildsWhenPIDGone(t *testing.T) {
	dir := t.TempDir()
	writeFakeProcStat(t, dir, 201, "mihomo", 100*600)
	writeFakeProcStat(t, dir, 202, "mihomo", 100*1200)
	alive := map[int]int64{201: 100 * 600, 202: 100 * 1200}
	s := &Services{
		CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, ProcDir: dir,
		CoreComm: func() string { return "mihomo" },
		ProcStarttime: func(pid int) (int64, error) {
			v, ok := alive[pid]
			if !ok {
				return 0, errors.New("gone")
			}
			return v, nil
		},
		ProcUptime: func() (float64, error) { return 10000, nil },
		Run:        runningOpenBoxRunner(),
	}
	ctx := context.Background()
	info, _ := s.Status(ctx, "openbox")
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("首次=%+v", info)
	}
	delete(alive, 201)
	info, _ = s.Status(ctx, "openbox")
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 8800 {
		t.Fatalf("PID 消失后应改用 202 算 8800s: %+v", info)
	}
}

// startTicks 变化(PID 被复用/进程重启)也要重建。
func TestProcTrackerRebuildsWhenStartTicksChanged(t *testing.T) {
	dir := t.TempDir()
	writeFakeProcStat(t, dir, 201, "mihomo", 100*600)
	ticks := int64(100 * 600)
	s := &Services{
		CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, ProcDir: dir,
		CoreComm: func() string { return "mihomo" },
		ProcStarttime: func(int) (int64, error) {
			return ticks, nil
		},
		ProcUptime: func() (float64, error) { return 10000, nil },
		Run:        runningOpenBoxRunner(),
	}
	ctx := context.Background()
	info, _ := s.Status(ctx, "openbox")
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 9400 {
		t.Fatalf("首次=%+v", info)
	}
	ticks = 100 * 100 // 进程重启:startTicks 变小 → uptime 9900
	info, _ = s.Status(ctx, "openbox")
	if info.UptimeSeconds == nil || *info.UptimeSeconds != 9900 {
		t.Fatalf("startTicks 变化后应重建: %+v", info)
	}
}

// WaitStopped 绕开状态缓存:缓存里是 running,内核实际退出后应立即返回 true;一直没退则超时 false。
func TestWaitStoppedBypassesCache(t *testing.T) {
	running := true
	s := &Services{
		Kind: InitOpenWrt, Exists: func(string) bool { return true }, CacheTTL: time.Minute,
		Run: func(_ context.Context, name string, args ...string) (RunResult, error) {
			if name == "/etc/init.d/openbox" && len(args) == 1 && args[0] == "running" {
				if running {
					return RunResult{Code: 0, Stdout: "running\n"}, nil
				}
				return RunResult{Code: 1}, nil
			}
			return RunResult{Code: 0}, nil
		},
	}
	ctx := context.Background()
	info, err := s.Status(ctx, "openbox")
	if err != nil || !info.Running {
		t.Fatalf("prefill=%+v err=%v", info, err)
	}
	running = false
	if !s.WaitStopped(ctx, "openbox", time.Second) {
		t.Fatal("内核已退出,WaitStopped 应绕开缓存看到 stopped")
	}
	running = true
	start := time.Now()
	if s.WaitStopped(ctx, "openbox", 30*time.Millisecond) {
		t.Fatal("一直在跑不应返回 true")
	}
	if time.Since(start) < 20*time.Millisecond {
		t.Fatalf("应等满超时才返回,耗时 %v", time.Since(start))
	}
}

// 显式传入 snapshot 时按 snapshot 的候选解析(不退回扫目录),便于 API 一次请求共用快照。
func TestStatusWithSnapshotUsesSnapshotCandidates(t *testing.T) {
	dir := t.TempDir()
	writeFakeProcStat(t, dir, 201, "mihomo", 100*600)
	writeFakeProcStat(t, dir, 202, "mihomo", 100*1200)
	s := &Services{
		CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, ProcDir: dir,
		CoreComm:   func() string { return "mihomo" },
		ProcUptime: func() (float64, error) { return 10000, nil },
		Run:        runningOpenBoxRunner(),
	}
	snap := &ProcSnapshot{Entries: []ProcEntry{{PID: 202, Comm: "mihomo", Cmdline: "/usr/bin/mihomo", Base: "mihomo"}}}
	info, err := s.StatusWithSnapshot(context.Background(), "openbox", snap)
	if err != nil || info.UptimeSeconds == nil || *info.UptimeSeconds != 8800 {
		t.Fatalf("应按快照里的 202 算 8800s: %+v err=%v", info, err)
	}
}

func BenchmarkProcUptimeCachedVsScan(b *testing.B) {
	dir := b.TempDir()
	writeFakeProcStat(b, dir, 400, "mihomo", 120_000)
	for i := 0; i < 300; i++ {
		writeFakeProcEntry(b, dir, 1000+i, "other")
	}
	s := &Services{
		CacheTTL: -1, Kind: InitOpenWrt, Exists: func(string) bool { return true }, ProcDir: dir,
		CoreComm:      func() string { return "mihomo" },
		ProcStarttime: func(int) (int64, error) { return 120_000, nil },
		ProcUptime:    func() (float64, error) { return 10000, nil },
	}
	s.processUptimeSeconds("mihomo")
	b.Run("cached-O1", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = s.processUptimeSeconds("mihomo")
		}
	})
	b.Run("rescan-dir", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s.clearTrackedProcs()
			_ = s.processUptimeSeconds("mihomo")
		}
	})
}
