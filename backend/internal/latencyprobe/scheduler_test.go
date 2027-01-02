package latencyprobe

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/latencyhistory"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

type fakeHistory struct {
	mu    sync.Mutex
	syncs int
	adds  []latencyhistory.Input
}

func (f *fakeHistory) Sync(context.Context) (latencyhistory.History, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs++
	return latencyhistory.History{}, nil
}

func (f *fakeHistory) Add(_ context.Context, in []latencyhistory.Input) (latencyhistory.History, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adds = append(f.adds, in...)
	return latencyhistory.History{}, nil
}

func TestParseSingBoxAndMihomoGroups(t *testing.T) {
	sb := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "inner", "outbounds": []any{"a", "b"}},
			map[string]any{"type": "urltest", "tag": "auto", "url": "http://x", "interval": "2m", "expected_status": "204", "outbounds": []any{"inner", "c"}},
			map[string]any{"type": "urltest", "tag": "__fo:1", "url": "http://y", "outbounds": []any{"a"}},
		},
	}
	gs := parseSingBoxGroups(sb)
	if len(gs) != 1 || gs[0].Tag != "auto" || gs[0].Interval != 2*time.Minute || gs[0].Expected != "204" {
		t.Fatalf("sing-box groups: %+v", gs)
	}
	if got := gs[0].Members; len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("leaf members: %v", got)
	}

	mh := map[string]any{
		"proxy-groups": []any{
			map[string]any{"name": "auto", "type": "url-test", "url": "http://x", "interval": float64(300), "expected-status": "200-299", "proxies": []any{"a", "b"}},
			map[string]any{"name": "nested", "type": "select", "proxies": []any{"a"}},
			map[string]any{"name": "__fo:x", "type": "url-test", "url": "http://y", "proxies": []any{"a"}},
		},
	}
	mgs := parseMihomoGroups(mh)
	if len(mgs) != 1 || mgs[0].Tag != "auto" || mgs[0].Interval != 5*time.Minute || mgs[0].Expected != "200-299" {
		t.Fatalf("mihomo groups: %+v", mgs)
	}
}

func TestDemandPerSecUsesShortestIntervalPerKey(t *testing.T) {
	s := New(Options{})
	var groups []Group
	for i := 0; i < 17; i++ {
		groups = append(groups, Group{Tag: "auto", URL: "http://x", Interval: 5 * time.Minute, Members: []string{"n" + string(rune('a'+i))}})
	}
	s.register(groups)
	if got := s.DemandPerSec(); got != 0.06 {
		t.Fatalf("17/300 should be 0.06, got %v", got)
	}
	// 同一节点+地址两个组，取更短 interval，不重复计。
	s.register([]Group{
		{Tag: "long", URL: "http://x", Interval: 5 * time.Minute, Members: []string{"a"}},
		{Tag: "short", URL: "http://x", Interval: 2 * time.Minute, Members: []string{"a"}},
	})
	if got := s.DemandPerSec(); got != 0.01 { // 1/120=0.00833 -> 0.01
		t.Fatalf("shortest interval demand: %v", got)
	}
}

func TestTickProbesDueMembersAndRecordsHistory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a","b"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	var mu sync.Mutex
	var probes []string
	h := &fakeHistory{}
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies:    func(context.Context) ([]singbox.KernelProxy, error) { return nil, nil },
		History:    h,
		Now:        func() time.Time { return now },
		Probe: func(_ context.Context, req ProbeRequest) (Outcome, error) {
			mu.Lock()
			probes = append(probes, req.Member)
			mu.Unlock()
			if req.Member == "b" {
				return Outcome{OK: false, Delay: 0, At: now}, nil
			}
			return Outcome{OK: true, Delay: 42, At: now}, nil
		},
	})
	s.Tick(context.Background())
	if len(probes) != 2 {
		t.Fatalf("probes=%v", probes)
	}
	if h.syncs != 1 {
		t.Fatalf("history sync calls=%d", h.syncs)
	}
	if len(h.adds) != 2 {
		t.Fatalf("samples=%+v", h.adds)
	}
	byName := map[string]latencyhistory.Input{}
	for _, in := range h.adds {
		byName[in.Name] = in
	}
	if a := byName["a"]; a.Delay != 42 || a.URL != "http://test" || a.Expected != "" || a.Reason != "" {
		t.Fatalf("success sample=%+v", a)
	}
	if b := byName["b"]; b.Delay != 0 || b.URL != "http://test" || b.Expected != "" {
		t.Fatalf("failure sample=%+v", b)
	}
	if got := s.DemandPerSec(); got != 0.01 {
		t.Fatalf("demand=%v", got)
	}
	// 同一时间再 tick：a/b 都已经在 interval 内，不再探测。
	s.Tick(context.Background())
	if len(probes) != 2 {
		t.Fatalf("second tick should not probe: %v", probes)
	}
}

type snapshotHistory struct {
	fakeHistory
	snapshots int
}

func (f *snapshotHistory) SyncWithProxies(context.Context, []singbox.KernelProxy) (latencyhistory.History, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs++
	f.snapshots++
	return latencyhistory.History{}, nil
}

func TestTickSkipsFreshKernelHistory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	probed := 0
	h := &fakeHistory{}
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) {
			return []singbox.KernelProxy{{Name: "a", History: []singbox.KernelPoint{{Time: now.Add(-time.Minute).Format(time.RFC3339Nano), Delay: 10}}}}, nil
		},
		History: h,
		Now:     func() time.Time { return now },
		Probe: func(context.Context, ProbeRequest) (Outcome, error) {
			probed++
			return Outcome{OK: true, Delay: 1, At: now}, nil
		},
	})
	s.Tick(context.Background())
	if probed != 0 {
		t.Fatalf("fresh kernel history should skip probe: %d", probed)
	}
	if got := s.DemandPerSec(); got != 0 { // 1/300=0.0033，按 511 保留两位为 0
		t.Fatalf("demand after register=%v", got)
	}
}

func TestTickPassesProxiesSnapshotToHistory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	proxiesCalls := 0
	h := &snapshotHistory{}
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) {
			proxiesCalls++
			return []singbox.KernelProxy{{Name: "a"}}, nil // 没有内核历史 → 到期探测,本轮应复用快照
		},
		History: h,
		Now:     func() time.Time { return now },
		Probe:   func(context.Context, ProbeRequest) (Outcome, error) { return Outcome{OK: true, Delay: 1, At: now}, nil },
	})
	s.Tick(context.Background())
	if proxiesCalls != 1 {
		t.Fatalf("一轮只应读一次内核 /proxies: %d", proxiesCalls)
	}
	if h.snapshots != 1 || h.syncs != 1 {
		t.Fatalf("历史应复用本轮快照(snapshots=%d syncs=%d)", h.snapshots, h.syncs)
	}
}

func TestStoredReasonMapsKernelErrors(t *testing.T) {
	cases := map[string]string{
		"":                          "error",
		"timeout":                   "timeout",
		"context deadline exceeded": "timeout",
		"failed to create session: dns resolve failed: couldn't find ip": "dns",
		"dial tcp: connection refused":                                   "refused",
		"remote end closed connection":                                   "closed",
		"tls: failed to verify certificate":                              "tls",
		"network is unreachable":                                         "unreachable",
	}
	for in, want := range cases {
		if got := storedReason(in); got != want {
			t.Errorf("storedReason(%q)=%q want %q", in, got, want)
		}
	}
}

func TestTickRecordsAutoGroupSample(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	h := &fakeHistory{}
	calls := 0
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) {
			calls++
			// 本轮开头的快照就带自动组当前选择;探测不会再改组选择,补组样本应复用它。
			return []singbox.KernelProxy{{Name: "auto", Type: "URLTest", Now: "a"}}, nil
		},
		History: h,
		Now:     func() time.Time { return now },
		Probe: func(context.Context, ProbeRequest) (Outcome, error) {
			return Outcome{OK: true, Delay: 42, At: now}, nil
		},
	})
	s.Tick(context.Background())
	if calls != 1 {
		t.Fatalf("一轮只应读一次内核 /proxies: %d", calls)
	}
	byName := map[string]latencyhistory.Input{}
	for _, in := range h.adds {
		byName[in.Name] = in
	}
	if len(h.adds) != 2 || byName["a"].Delay != 42 || byName["a"].URL != "http://test" {
		t.Fatalf("node sample=%+v all=%+v", byName["a"], h.adds)
	}
	if g := byName["auto"]; g.Node != "a" || g.Delay != 42 || g.URL != "http://test" {
		t.Fatalf("group sample=%+v", g)
	}
}

func TestInvalidateTagsClearsSharedCacheWithoutForcingProbe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a","b"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	var mu sync.Mutex
	var probes []string
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) {
			hist := []singbox.KernelPoint{{Time: now.Add(-time.Minute).Format(time.RFC3339Nano), Delay: 10}}
			return []singbox.KernelProxy{{Name: "a", History: hist}, {Name: "b", History: hist}}, nil
		},
		History: &fakeHistory{},
		Now:     func() time.Time { return now },
		Probe: func(_ context.Context, req ProbeRequest) (Outcome, error) {
			mu.Lock()
			probes = append(probes, req.Member)
			mu.Unlock()
			return Outcome{OK: true, Delay: 42, At: now}, nil
		},
	})
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(probes)
	}
	s.Tick(context.Background())
	if count() != 0 {
		t.Fatalf("内核历史足够新时不该探测: %v", probes)
	}
	// 共享结果缓存按节点 tag 失效。
	s.Observe("a", "http://test", "", Outcome{OK: true, Delay: 10, At: now})
	s.Observe("b", "http://test", "", Outcome{OK: true, Delay: 20, At: now})
	s.InvalidateTags([]string{"a"})
	s.mu.Lock()
	_, hasA := s.latest[coordKey("a", "http://test", "")]
	_, hasB := s.latest[coordKey("b", "http://test", "")]
	epA := s.tagEpoch["a"]
	s.mu.Unlock()
	if hasA || !hasB || epA == 0 {
		t.Fatalf("失效 a 后应只清 a 并推进代数: hasA=%v hasB=%v epoch=%d", hasA, hasB, epA)
	}
	// 组 tag 失效覆盖组内全部成员。
	s.InvalidateTags([]string{"auto"})
	s.mu.Lock()
	_, hasB = s.latest[coordKey("b", "http://test", "")]
	epB := s.tagEpoch["b"]
	s.mu.Unlock()
	if hasB || epB == 0 {
		t.Fatalf("失效组 auto 后应清 b 并推进代数: hasB=%v epoch=%d", hasB, epB)
	}
	// 上游 526 实测:切换失效不会让调度器绕过自己的 lastTested 提前探测。
	s.Tick(context.Background())
	if count() != 0 {
		t.Fatalf("失效缓存不应强制立即探测: %v", probes)
	}
}

func TestInvalidateTagsDiscardsInFlightProbeResult(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"outbounds":[{"type":"urltest","tag":"auto","url":"http://test","interval":"300s","outbounds":["a","b"]}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	started := make(chan string, 2)
	release := make(chan struct{})
	h := &fakeHistory{}
	s := New(Options{
		ConfigFile: func() string { return cfgPath },
		Kernel:     func() (string, error) { return "sing-box", nil },
		Proxies: func(context.Context) ([]singbox.KernelProxy, error) {
			return []singbox.KernelProxy{{Name: "a"}, {Name: "b"}}, nil
		},
		History: h,
		Now:     func() time.Time { return now },
		Probe: func(_ context.Context, req ProbeRequest) (Outcome, error) {
			started <- req.Member
			<-release
			return Outcome{OK: true, Delay: 42, At: now}, nil
		},
	})
	done := make(chan struct{})
	go func() { s.Tick(context.Background()); close(done) }()
	<-started
	<-started
	// 探测在途时标签被失效：这一代结果属于切换前，不能写回缓存/历史。
	s.InvalidateTags([]string{"a"})
	close(release)
	<-done
	s.mu.Lock()
	_, hasA := s.latest[coordKey("a", "http://test", "")]
	_, hasB := s.latest[coordKey("b", "http://test", "")]
	s.mu.Unlock()
	if hasA || !hasB {
		t.Fatalf("在途旧结果应丢弃、b 应保留: hasA=%v hasB=%v", hasA, hasB)
	}
	h.mu.Lock()
	var names []string
	for _, in := range h.adds {
		names = append(names, in.Name)
	}
	h.mu.Unlock()
	if len(names) != 1 || names[0] != "b" {
		t.Fatalf("历史只应写入 b: %v", names)
	}
}
