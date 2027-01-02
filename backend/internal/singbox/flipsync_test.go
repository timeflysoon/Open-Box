package singbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// flipCfg 造一份只带两个开关文件和一个普通规则集的已部署配置。
func flipCfg(dir string) map[string]any {
	set := func(tag, name, format string) any {
		return map[string]any{"type": "local", "tag": tag, "format": format, "path": filepath.Join(dir, name)}
	}
	return map[string]any{"route": map[string]any{"rule_set": []any{
		set("obflip-aaa", "obflip-aaa.json", "source"),
		set("obflip-fallback", "obflip-fallback.json", "source"),
		set("geosite-cn", "geosite-cn.srs", "binary"),
	}}}
}

func readFlag(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSelectionsOfOnlyKeepsSelectors(t *testing.T) {
	got := selectionsOf([]KernelProxy{
		{Name: "Google", Type: "Selector", Now: "自有节点"},
		{Name: "自有节点", Type: "Selector", Now: "台湾01"},
		{Name: "自动", Type: "URLTest", Now: "香港01"},
		{Name: "直连", Type: "Direct"},
		{Name: "空组", Type: "Selector"},
	})
	if len(got) != 2 || got["Google"] != "自有节点" || got["自有节点"] != "台湾01" {
		t.Fatalf("selections = %v", got)
	}
}

func TestWriteFlipFlagsOnlyTouchesFlags(t *testing.T) {
	dir := t.TempDir()
	cfg := flipCfg(dir)
	geo := filepath.Join(dir, "geosite-cn.srs")
	if err := os.WriteFile(geo, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := (Files{}).WriteFlipFlags(cfg, map[string]bool{"obflip-aaa": true, "obflip-fallback": false})
	if err != nil || len(changed) != 2 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if readFlag(t, dir, "obflip-aaa.json") != flipFlagOnSource || readFlag(t, dir, "obflip-fallback.json") != flipFlagOffSource {
		t.Fatal("开关内容不对")
	}
	if b, _ := os.ReadFile(geo); string(b) != "keep" {
		t.Fatal("不该动普通规则集")
	}
	// 内容没变:不改写
	changed, err = (Files{}).WriteFlipFlags(cfg, map[string]bool{"obflip-aaa": true, "obflip-fallback": false})
	if err != nil || len(changed) != 0 {
		t.Fatalf("第二次不该改写: changed=%v err=%v", changed, err)
	}
	// flips 里没有的 tag 不动(不知道状态就不猜)
	changed, _ = (Files{}).WriteFlipFlags(cfg, map[string]bool{"obflip-aaa": false})
	if len(changed) != 1 || readFlag(t, dir, "obflip-fallback.json") != flipFlagOffSource {
		t.Fatalf("changed=%v", changed)
	}
}

type flipFixture struct {
	dir       string
	sel       map[string]any
	selErr    error
	flags     map[string]bool
	builds    int
	flushed   int
	now       time.Time
	hashCalls int
	stale     int
}

func (f *flipFixture) syncer() *FlipSyncer {
	return &FlipSyncer{
		Selections: func(context.Context) (map[string]any, error) { return f.sel, f.selErr },
		Build: func(context.Context) (*Built, error) {
			f.builds++
			return &Built{FlipFlags: f.flags}, nil
		},
		Config:      func() (map[string]any, error) { return flipCfg(f.dir), nil },
		AfterChange: func(context.Context) { f.flushed++ },
		now:         func() time.Time { return f.now },
	}
}

func TestFlipSyncerFollowsSelectionChange(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel:   map[string]any{"Google": "直连"},
		flags: map[string]bool{"obflip-aaa": false, "obflip-fallback": false}}
	s := f.syncer()
	ctx := context.Background()

	s.Tick(ctx) // 第一次:写出初始状态
	if f.builds != 1 || readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOffSource || f.flushed != 1 {
		t.Fatalf("builds=%d flushed=%d", f.builds, f.flushed)
	}
	s.Tick(ctx) // 选择没变:不再装配
	if f.builds != 1 {
		t.Fatalf("选择没变不该重新装配: %d", f.builds)
	}
	// 用户在代理页把 Google 改成走节点:开关翻成「开」,并清一次缓存
	f.sel = map[string]any{"Google": "自有节点"}
	f.flags = map[string]bool{"obflip-aaa": true, "obflip-fallback": false}
	s.Tick(ctx)
	if f.builds != 2 || readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOnSource || f.flushed != 2 {
		t.Fatalf("builds=%d flushed=%d flag=%s", f.builds, f.flushed, readFlag(t, f.dir, "obflip-aaa.json"))
	}
	// 选择变了但开关结果相同(换了个节点):装配了,但没有文件被改写,不清缓存
	f.sel = map[string]any{"Google": "自有节点", "自有节点": "台湾02"}
	s.Tick(ctx)
	if f.builds != 3 || f.flushed != 2 {
		t.Fatalf("builds=%d flushed=%d", f.builds, f.flushed)
	}
}

func TestFlipSyncerResyncsAfterKernelRestart(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"Google": "自有节点"}, flags: map[string]bool{"obflip-aaa": true, "obflip-fallback": false}}
	s := f.syncer()
	ctx := context.Background()
	s.Tick(ctx)
	f.selErr = errors.New("内核没在跑")
	s.Tick(ctx) // 内核停了:不装配
	if f.builds != 1 {
		t.Fatalf("builds=%d", f.builds)
	}
	f.selErr = nil
	s.Tick(ctx) // 内核起来(选择相同):也要重新对一次,开关文件可能是部署时按默认写的
	if f.builds != 2 {
		t.Fatalf("内核重启后应重新同步: builds=%d", f.builds)
	}
}

func TestFlipSyncerBackoffAfterFailure(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0), sel: map[string]any{"a": "b"}}
	fails := 0
	s := f.syncer()
	s.Build = func(context.Context) (*Built, error) { fails++; return nil, errors.New("core 不可用") }
	ctx := context.Background()
	s.Tick(ctx)
	s.Tick(ctx) // 退避期内不重试
	if fails != 1 {
		t.Fatalf("fails=%d", fails)
	}
	f.now = f.now.Add(31 * time.Second)
	s.Tick(ctx)
	if fails != 2 {
		t.Fatalf("退避过后应重试: fails=%d", fails)
	}
}

func TestFlipSyncerInactiveAndNoFlipFlags(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0), sel: map[string]any{"a": "b"}}
	s := f.syncer()
	s.Active = func() bool { return false }
	s.Tick(context.Background())
	if f.builds != 0 {
		t.Fatal("非 sing-box 内核不该装配")
	}
	s.Active = nil
	f.flags = nil // core 没给 flipFlags:不写
	s.Tick(context.Background())
	if f.flushed != 0 {
		t.Fatal("没有 flipFlags 不该清缓存")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "obflip-aaa.json")); err == nil {
		t.Fatal("没有 flipFlags 不该写文件")
	}
}

// ---- routingHash 闸:分流设置改过、内核还没重新部署时,一个开关文件都不写 ----

// hashGate 给同步器装上指纹闸:recorded 是部署 / 内核启动时记下的,cur 是此刻算出来的。
func (f *flipFixture) hashGate(recorded string, hasRecord bool, cur string, curErr error) *FlipSyncer {
	s := f.syncer()
	s.RoutingHash = func(context.Context) (string, error) {
		f.hashCalls++
		return cur, curErr
	}
	s.DeployedHash = func() (string, bool) { return recorded, hasRecord }
	s.OnStale = func(context.Context) { f.stale++ }
	return s
}

func TestFlipSyncerWritesWhenRoutingHashMatches(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"Google": "自有节点"}, flags: map[string]bool{"obflip-aaa": true, "obflip-fallback": false}}
	s := f.hashGate("aaa111", true, "aaa111", nil)
	s.Tick(context.Background())
	if f.builds != 1 || readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOnSource || f.flushed != 1 || f.stale != 0 {
		t.Fatalf("指纹一致应当照常写:builds=%d flushed=%d stale=%d", f.builds, f.flushed, f.stale)
	}
}

func TestFlipSyncerSkipsWhenRoutingHashDiffers(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"Google": "自有节点"}, flags: map[string]bool{"obflip-aaa": true, "obflip-fallback": false}}
	s := f.hashGate("aaa111", true, "bbb222", nil)
	s.Tick(context.Background())
	if f.builds != 0 {
		t.Fatalf("指纹不一致不该装配:builds=%d", f.builds)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "obflip-aaa.json")); err == nil {
		t.Fatal("指纹不一致时一个开关文件都不该写")
	}
	if f.flushed != 0 || f.stale != 1 {
		t.Fatalf("不该清缓存、应当触发回退:flushed=%d stale=%d", f.flushed, f.stale)
	}
	// 退避期内不重算指纹(免得每 3 秒起一次 core 进程)
	f.now = f.now.Add(time.Second)
	s.Tick(context.Background())
	if f.hashCalls != 1 {
		t.Fatalf("退避期内不该重算:hashCalls=%d", f.hashCalls)
	}
	// 用户重新部署之后指纹对上了:照常写
	f.now = f.now.Add(31 * time.Second)
	s.DeployedHash = func() (string, bool) { return "bbb222", true }
	s.Tick(context.Background())
	if f.builds != 1 || readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOnSource || f.stale != 1 {
		t.Fatalf("指纹一致后应照常写:builds=%d stale=%d", f.builds, f.stale)
	}
}

func TestFlipSyncerWithoutRoutingHashGate(t *testing.T) {
	// 没装闸(老装配):行为与以前一致
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"a": "b"}, flags: map[string]bool{"obflip-aaa": true}}
	s := f.syncer()
	s.Tick(context.Background())
	if f.builds != 1 || readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOnSource {
		t.Fatalf("没装闸不该改变行为:builds=%d", f.builds)
	}
}

func TestFlipSyncerProceedsWithoutRecordedHash(t *testing.T) {
	// 没有记录(从没通过本后端部署过 / 老版本升上来):不判断,照常写
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"a": "b"}, flags: map[string]bool{"obflip-aaa": true}}
	s := f.hashGate("", false, "aaa111", nil)
	s.Tick(context.Background())
	if f.builds != 1 || f.stale != 0 {
		t.Fatalf("没有记录不该拦:builds=%d stale=%d", f.builds, f.stale)
	}
}

func TestFlipSyncerSkipsWhenRoutingHashUnreadable(t *testing.T) {
	// 算不出此刻的指纹:不确定就不写
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"a": "b"}, flags: map[string]bool{"obflip-aaa": true}}
	s := f.hashGate("aaa111", true, "", errors.New("core 不可用"))
	s.Tick(context.Background())
	if f.builds != 0 || f.stale != 1 || f.flushed != 0 {
		t.Fatalf("算不出指纹不该写:builds=%d stale=%d flushed=%d", f.builds, f.stale, f.flushed)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "obflip-aaa.json")); err == nil {
		t.Fatal("算不出指纹时一个开关文件都不该写")
	}
}

// ---- dnsmasq 转发名单随翻面重算:只在有开关文件真的变了时才算 ----

func TestFlipSyncerReflowsOnlyWhenFilesChanged(t *testing.T) {
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel:   map[string]any{"Google": "直连"},
		flags: map[string]bool{"obflip-aaa": false, "obflip-fallback": false}}
	var order []string
	s := f.syncer()
	s.AfterChange = func(context.Context) { order = append(order, "flush") }
	s.DNSForward = func(context.Context) error { order = append(order, "reflow"); return nil }
	ctx := context.Background()

	s.Tick(ctx) // 第一次:写出初始状态(文件从无到有,算变了)
	if fmt.Sprint(order) != "[reflow flush]" {
		t.Fatalf("有文件变了:先重算名单再清缓存:%v", order)
	}
	// 选择变了但开关结果相同:一个文件都没变 → 不重算、不清缓存
	order = nil
	f.sel = map[string]any{"Google": "直连", "自有节点": "台湾02"}
	s.Tick(ctx)
	if f.builds != 2 || len(order) != 0 {
		t.Fatalf("没有文件变就不该重算、不该清缓存:%v builds=%d", order, f.builds)
	}
	// 开关真的翻面:重算 + 清缓存
	order = nil
	f.sel = map[string]any{"Google": "自有节点"}
	f.flags = map[string]bool{"obflip-aaa": true, "obflip-fallback": false}
	s.Tick(ctx)
	if fmt.Sprint(order) != "[reflow flush]" {
		t.Fatalf("开关变了应当重算 + 清缓存:%v", order)
	}
}

func TestFlipSyncerReflowErrorRollsBackAndRetries(t *testing.T) {
	// 翻面后重算失败:开关文件、入口与 DNS 快照都要回滚,不清缓存,退避后重试成功。
	f := &flipFixture{dir: t.TempDir(), now: time.Unix(1000, 0),
		sel: map[string]any{"a": "b"}, flags: map[string]bool{"obflip-aaa": true}}
	s := f.syncer()
	fail := true
	calls := 0
	s.DNSForward = func(context.Context) error {
		calls++
		if fail {
			return errors.New("算不出计划")
		}
		return nil
	}
	ctx := context.Background()
	s.Tick(ctx)
	if _, err := os.Stat(filepath.Join(f.dir, "obflip-aaa.json")); err == nil {
		t.Fatal("重算失败时开关文件应回滚成不存在")
	}
	if f.flushed != 0 {
		t.Fatalf("名单没跟上时不该清缓存:flushed=%d", f.flushed)
	}
	fail = false
	f.now = f.now.Add(31 * time.Second)
	s.Tick(ctx)
	if calls != 2 {
		t.Fatalf("退避过后应重试: calls=%d", calls)
	}
	if readFlag(t, f.dir, "obflip-aaa.json") != flipFlagOnSource {
		t.Fatal("重试成功后开关文件应写出")
	}
	if f.flushed != 1 {
		t.Fatalf("成功后才清缓存:flushed=%d", f.flushed)
	}
}

// Run 平时不靠高频轮询:选择变化由 Trigger 立刻触发, Interval 只是长远兜底。
func TestFlipSyncerRunTriggerChecksImmediately(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	sel := map[string]any{"a": "b"}
	flags := map[string]bool{"obflip-aaa": true}
	builtCh := make(chan int, 8)
	changedCh := make(chan struct{}, 8)
	builds := 0
	s := &FlipSyncer{
		Selections: func(context.Context) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			cp := make(map[string]any, len(sel))
			for k, v := range sel {
				cp[k] = v
			}
			return cp, nil
		},
		Build: func(context.Context) (*Built, error) {
			mu.Lock()
			n := builds
			builds++
			cp := make(map[string]bool, len(flags))
			for k, v := range flags {
				cp[k] = v
			}
			mu.Unlock()
			builtCh <- n
			return &Built{FlipFlags: cp}, nil
		},
		Config:      func() (map[string]any, error) { return flipCfg(dir), nil },
		AfterChange: func(context.Context) { changedCh <- struct{}{} },
		Interval:    time.Hour, // 确保下面这次重装配只能由 Trigger 触发,等不到定时轮询
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()
	waitBuild := func(want int) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case got := <-builtCh:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("等待第 %d 次装配超时", want+1)
			}
		}
	}
	waitChange := func() {
		t.Helper()
		select {
		case <-changedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("等待开关文件重写超时")
		}
	}
	waitBuild(0)
	waitChange()
	if readFlag(t, dir, "obflip-aaa.json") != flipFlagOnSource {
		t.Fatal("第一次应写出开状态")
	}
	mu.Lock()
	sel = map[string]any{"a": "c"}
	flags = map[string]bool{"obflip-aaa": false}
	mu.Unlock()
	s.Trigger()
	waitBuild(1)
	waitChange()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run 没有在 ctx 取消后退出")
	}
	if readFlag(t, dir, "obflip-aaa.json") != flipFlagOffSource {
		t.Fatal("Trigger 后应立即按新选择写出关状态")
	}
}

func TestFlipSyncerNilTriggerDoesNotPanic(t *testing.T) {
	var nilSync *FlipSyncer
	nilSync.Trigger() // 不得 panic
}
