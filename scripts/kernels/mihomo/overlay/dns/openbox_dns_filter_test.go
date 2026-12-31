package dns

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/trie"
	C "github.com/metacubex/mihomo/constant"
	icontext "github.com/metacubex/mihomo/context"
	"github.com/metacubex/mihomo/log"
	D "github.com/miekg/dns"
)

// current takes the mutex before launching its single worker. Acquiring it
// afterwards joins the check without sleeping for the wall-clock poll interval.
func checkDNSFilterUpdate(c *OpenBoxDNSPolicy) {
	c.nextCheck.Store(0)
	c.current()
	c.reloadMu.Lock()
	c.reloadMu.Unlock()
}

func TestOpenBoxDNSFilter(t *testing.T) {
	doc := filterDocument{Sets: map[string][]filterRule{
		"block": {
			{
				Domain:  []string{"exact.test", "weird+dom.test"},
				Suffix:  []string{"ads.test", ".onlysub.test", "*partial.ads.test"},
				Keyword: []string{"adtrack"},
			},
			{Type: "logical", Mode: "and", Rules: []filterRule{{Regex: []string{`^ad[0-9]+\.test$`}}, {Domain: []string{"ad1.test"}, Invert: true}}},
			{Type: "logical", Mode: "and", Rules: []filterRule{{Domain: []string{"q.test"}}, {Query: []json.RawMessage{json.RawMessage(`"A"`)}}}},
		},
		"allow": {{Domain: []string{"safe.ads.test"}}},
	}, Rules: []filterRule{{Type: "logical", Mode: "and", Rules: []filterRule{{Sets: []string{"block"}}, {Sets: []string{"allow"}, Invert: true}}, Action: "predefined", Rcode: "NXDOMAIN"}}, Names: map[string]string{"block": "List"}}
	file := filepath.Join(t.TempDir(), "filter.json")
	write := func() {
		t.Helper()
		b, _ := json.Marshal(doc)
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	snapshot, info, err := loadFilterWithStat(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		host    string
		q       uint16
		blocked bool
	}{
		{"ads.test", 1, true},
		{"sub.ads.test", 28, true},
		{"safe.ads.test", 1, false},
		{"onlysub.test", 1, false},
		{"a.onlysub.test", 1, true},
		{"exact.test", 1, true},
		{"sub.exact.test", 1, false},
		{"weird+dom.test", 1, true},
		{"foo.*partial.ads.test", 1, true},
		{"my-adtrack-cdn.example", 1, true},
		{"ad1.test", 1, false},
		{"ad2.test", 1, true},
		{"q.test", 1, true},
		{"q.test", 28, false},
		{"badads.test", 1, false},
	} {
		if got := snapshot.rules[0](x.host, x.q); got != x.blocked {
			t.Fatalf("%s/%d got %v want %v", x.host, x.q, got, x.blocked)
		}
	}
	c := &OpenBoxDNSPolicy{options: OpenBoxDNSPolicyOptions{Filter: file, Rewrite: []string{"DOMAIN,local.ads.test"}, SuppressHTTPS: true}}
	c.activeFile = info
	c.snapshot.Store(snapshot)
	c.nextCheck.Store(time.Now().Add(time.Second).UnixNano())
	calls := 0
	h := c.wrap(func(_ *icontext.DNSContext, m *D.Msg) (*D.Msg, error) {
		calls++
		r := new(D.Msg).SetReply(m)
		r.Answer = []D.RR{&D.A{Hdr: D.RR_Header{Name: m.Question[0].Name, Rrtype: D.TypeA, Class: 1, Ttl: 1}, A: []byte{198, 18, 0, 10}}}
		return r, nil
	})
	query := func(host string, q uint16) int {
		t.Helper()
		r, e := h(icontext.NewDNSContext(context.Background()), new(D.Msg).SetQuestion(host+".", q))
		if e != nil {
			t.Fatal(e)
		}
		return r.Rcode
	}
	if query("ads.test", D.TypeA) != D.RcodeNameError || calls != 0 {
		t.Fatal("filter must precede FakeIP allocation")
	}
	if query("local.ads.test", D.TypeA) != 0 || calls != 1 {
		t.Fatal("rewrite must precede filter")
	}
	if query("ads.test", D.TypeHTTPS) != 0 || calls != 1 {
		t.Fatal("HTTPS suppression must precede filter")
	}
	// A corrupt update retains the last valid snapshot, and a later valid update heals.
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	checkDNSFilterUpdate(c)
	if query("ads.test", 1) != D.RcodeNameError {
		t.Fatal("invalid update removed protection")
	}
	doc.Sets["block"] = []filterRule{{Domain: []string{"new.test"}}}
	write()
	checkDNSFilterUpdate(c)
	if query("new.test", 1) != D.RcodeNameError || query("ads.test", 1) != 0 {
		t.Fatal("hot reload failed")
	}
}

func TestOpenBoxDNSFilterCompactMemory(t *testing.T) {
	const count = 50000
	suffixes := make([]string, count)
	for i := range count {
		suffixes[i] = fmt.Sprintf("ad-%05d.tracker.example.net", i)
	}
	doc := filterDocument{
		Sets: map[string][]filterRule{
			"block-0": {{Suffix: suffixes[:25000]}},
			"block-1": {{Suffix: suffixes[25000:]}},
		},
		Rules: []filterRule{
			{Type: "logical", Mode: "or", Rules: []filterRule{{Sets: []string{"block-0"}}, {Sets: []string{"block-1"}}}, Action: "predefined", Rcode: "NXDOMAIN"},
		},
		Names: map[string]string{"block-0": "BigList", "block-1": "BigList"},
	}
	file := filepath.Join(t.TempDir(), "big-filter.json")
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	doc = filterDocument{}
	suffixes = nil
	raw = nil

	runtime.GC()
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	snap, err := loadFilter(file)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.rules[0]("sub.ad-00000.tracker.example.net", D.TypeA) ||
		!snap.rules[0]("ad-49999.tracker.example.net", D.TypeAAAA) ||
		snap.rules[0]("clean.example.net", D.TypeA) {
		t.Fatal("compact 50k domain match failed")
	}

	runtime.GC()
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(snap)

	deltaMiB := float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / (1024 * 1024)
	t.Logf("50k rules compact live HeapAlloc delta = %.2f MiB", deltaMiB)
	if deltaMiB >= 6.0 {
		t.Fatalf("expected compact DomainSet live heap < 6 MiB for 50k rules, got %.2f MiB", deltaMiB)
	}
}

func TestOpenBoxDNSPolicyInitStatLockFreeReloadAndDebugGating(t *testing.T) {
	tmpDir := t.TempDir()
	origHome := C.Path.HomeDir()
	C.SetHomeDir(tmpDir)
	defer C.SetHomeDir(origHome)

	file := filepath.Join(tmpDir, "filter.json")
	writeFilter := func(domains ...string) {
		t.Helper()
		doc := filterDocument{
			Sets:  map[string][]filterRule{"block": {{Domain: domains}}},
			Rules: []filterRule{{Sets: []string{"block"}, Action: "predefined", Rcode: "NXDOMAIN"}},
			Names: map[string]string{"block": "TestList"},
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFilter("first.ads.test")

	policy, err := NewOpenBoxDNSPolicy(OpenBoxDNSPolicyOptions{
		Filter:       file,
		LocalDomains: []string{"DOMAIN-SUFFIX,corp.internal", "DOMAIN,exact.lan"},
	})
	if err != nil {
		t.Fatalf("NewOpenBoxDNSPolicy: %v", err)
	}
	// Startup must initialize modified & size so the first check does NOT recompile the rules.
	if policy.activeFile == nil || policy.activeFile.ModTime().IsZero() || policy.activeFile.Size() == 0 {
		t.Fatal("expected initial modified/size populated")
	}
	initialSnap := policy.snapshot.Load()
	checkDNSFilterUpdate(policy)
	if got := policy.snapshot.Load(); got != initialSnap {
		t.Fatal("first DNS query unnecessarily recompiled unchanged filter snapshot")
	}

	// compiledPolicyMatcher precomputed dot-suffixes must match with zero allocations.
	if !policy.localDomMatcher.match("corp.internal") || !policy.localDomMatcher.match("sub.corp.internal") || policy.localDomMatcher.match("badcorp.internal") {
		t.Fatal("compiledPolicyMatcher suffix matching mismatch")
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if !policy.localDomMatcher.match("api.sub.corp.internal") {
			t.Fatal("expected suffix match")
		}
	}); allocs != 0 {
		t.Fatalf("compiledPolicyMatcher.match allocated %.1f times per call, want 0", allocs)
	}

	// Debug log gating: no [OpenBox DNS] debug logs when level=WARNING and no debug subscribers.
	prevLevel := log.Level()
	log.SetLevel(log.WARNING)
	defer log.SetLevel(prevLevel)

	infoSub := log.SubscribeLevel(log.INFO)
	if log.DebugEnabled() {
		log.UnSubscribe(infoSub)
		t.Fatal("INFO subscriber must not enable debug DNS filter logging")
	}
	log.UnSubscribe(infoSub)

	h := policy.wrap(func(_ *icontext.DNSContext, m *D.Msg) (*D.Msg, error) {
		return new(D.Msg).SetReply(m), nil
	})

	// Concurrent lock-free reads while hot-reloading filter file.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				_, _ = h(icontext.NewDNSContext(context.Background()), new(D.Msg).SetQuestion("first.ads.test.", D.TypeA))
			}
		}()
	}
	writeFilter("second.ads.test", "third.ads.test")
	policy.nextCheck.Store(0)
	wg.Wait()
	policy.reloadMu.Lock()
	policy.reloadMu.Unlock()
	checkDNSFilterUpdate(policy)
	resp, err := h(icontext.NewDNSContext(context.Background()), new(D.Msg).SetQuestion("second.ads.test.", D.TypeA))
	if err != nil || resp.Rcode != D.RcodeNameError {
		t.Fatalf("expected reloaded rule to block second.ads.test, got rcode=%v err=%v", resp, err)
	}

	// Subscribing at DEBUG level immediately enables structured [OpenBox DNS] logs.
	debugSub := log.SubscribeLevel(log.DEBUG)
	var unsubOnce sync.Once
	unsub := func() { unsubOnce.Do(func() { log.UnSubscribe(debugSub) }) }
	defer unsub()
	gotLog := make(chan string, 4)
	go func() {
		for ev := range debugSub {
			if strings.HasPrefix(ev.Payload, "[OpenBox DNS] {") {
				gotLog <- ev.Payload
			}
		}
	}()
	_, _ = h(icontext.NewDNSContext(context.Background()), new(D.Msg).SetQuestion("second.ads.test.", D.TypeA))
	select {
	case payload := <-gotLog:
		if !strings.Contains(payload, `"domain":"second.ads.test"`) || !strings.Contains(payload, `"result":"blocked"`) {
			t.Fatalf("unexpected debug filter payload: %s", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for [OpenBox DNS] debug log with debug subscriber")
	}
	unsub()
	if log.DebugEnabled() {
		t.Fatal("DebugEnabled stayed true after unsubscribing debug listener")
	}
}

// Use a fixed two-list fixture so allocations cover JSON decoding and
// compilation only. The package tests also check the retained heap after GC.
func BenchmarkOpenBoxDNSFilterLoad50k(b *testing.B) {
	suffixes := make([]string, 50000)
	for i := range suffixes {
		suffixes[i] = fmt.Sprintf("ad-%05d.tracker.example.net", i)
	}
	doc := filterDocument{
		Sets: map[string][]filterRule{
			"first":  {{Suffix: suffixes[:25000]}},
			"second": {{Suffix: suffixes[25000:]}},
		},
		Rules: []filterRule{{Sets: []string{"first", "second"}, Action: "predefined", Rcode: "NXDOMAIN"}},
	}
	file := filepath.Join(b.TempDir(), "filter.json")
	body, err := json.Marshal(doc)
	if err != nil {
		b.Fatal(err)
	}
	if err = os.WriteFile(file, body, 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := loadFilter(file)
		if err != nil || !s.rules[0]("sub.ad-49999.tracker.example.net", D.TypeA) {
			b.Fatalf("load or match failed: %v", err)
		}
	}
}

func TestOpenBoxDNSFilterVersionAndRetry(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "filter.json")
	version := time.Unix(1640000000, 0)
	// Atomic replacement with the same size and mtime must be detected.
	replace := func(raw string) {
		t.Helper()
		next := filepath.Join(dir, "next.json")
		if err := os.WriteFile(next, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(next, version, version); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, file); err != nil {
			t.Fatal(err)
		}
	}
	body := func(name string) string {
		return fmt.Sprintf(`{"rules":[{"action":"predefined","rcode":"NXDOMAIN","domain":[%q]}]}`, name)
	}
	replace(body("one.test"))
	snap, info, err := loadFilterWithStat(file)
	if err != nil {
		t.Fatal(err)
	}
	p := &OpenBoxDNSPolicy{options: OpenBoxDNSPolicyOptions{Filter: file}, activeFile: info}
	p.snapshot.Store(snap)
	replace(body("two.test"))
	p.reload(func(path string) (*filterSnapshot, os.FileInfo, error) {
		candidate, opened, err := loadFilterWithStat(path)
		replace(body("tri.test"))
		return candidate, opened, err
	})
	if p.snapshot.Load() != snap {
		t.Fatal("stale build published")
	}
	checkDNSFilterUpdate(p)
	latest := p.snapshot.Load()
	if !latest.rules[0]("tri.test", D.TypeA) {
		t.Fatal("same-size replacement not loaded")
	}

	// Match the size and timestamp of the following valid replacement.
	replace(strings.Repeat("{", len(body("fix.test"))))
	checkDNSFilterUpdate(p)
	if p.failedFile == nil || p.retryAfter.IsZero() || p.snapshot.Load() != latest {
		t.Fatal("bad version did not retain last known good rules and back off")
	}
	retried := 0
	counting := func(path string) (*filterSnapshot, os.FileInfo, error) {
		retried++
		return loadFilterWithStat(path)
	}
	p.reload(counting)
	if retried != 0 {
		t.Fatal("unchanged invalid file retried immediately")
	}
	p.retryAfter = time.Now().Add(-time.Second)
	p.reload(counting)
	if retried != 1 {
		t.Fatal("transient failure never retried")
	}
	replace(body("fix.test"))
	checkDNSFilterUpdate(p)
	if p.failedFile != nil || !p.retryAfter.IsZero() || !p.snapshot.Load().rules[0]("fix.test", D.TypeA) {
		t.Fatal("new file inherited previous backoff")
	}
	for _, bad := range []string{"null", body("bad.test") + "{}", body("bad.test") + "garbage"} {
		replace(bad)
		checkDNSFilterUpdate(p)
		if !p.snapshot.Load().rules[0]("fix.test", D.TypeA) {
			t.Fatalf("accepted malformed update %q", bad)
		}
	}
}

func TestOpenBoxDNSFilterSlowReloadKeepsServing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "filter.json")
	if err := os.WriteFile(file, []byte(`{"rules":[{"action":"predefined","rcode":"NXDOMAIN","domain":["ad.test"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &OpenBoxDNSPolicy{options: OpenBoxDNSPolicyOptions{Filter: file}}
	old := &filterSnapshot{}
	p.snapshot.Store(old)
	entered, resume, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(resume) }) }
	defer unblock()
	go func() {
		p.startReload(func(path string) (*filterSnapshot, os.FileInfo, error) {
			close(entered)
			<-resume
			return loadFilterWithStat(path)
		})
		close(returned)
	}()
	for _, ch := range []chan struct{}{entered, returned} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("triggering query waited on the loader")
		}
	}
	for range 100 {
		p.nextCheck.Store(0)
		if p.current() != old {
			t.Fatal("concurrent check replaced snapshot during reload")
		}
	}
	unblock()
	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()
	if s := p.snapshot.Load(); s == old || !s.rules[0]("ad.test", D.TypeA) {
		t.Fatal("completed reload not published")
	}
}

func TestOpenBoxDNSFilterFastBuilderMatchesUpstream(t *testing.T) {
	names := []string{"a", "1a.b-c.d", "_svc._tcp.site.com", ".sub.test", "Ad.Test", "abc..test", "b. ", "", "*.ads.test", "with+plus.test", "中文.测试", "bad.", ".", "..abc", "a..b", " .name", "name.\n", strings.Repeat("a", 260) + ".test"}
	for _, name := range names {
		for _, inclusive := range []bool{false, true} {
			var upstream trie.DomainSetBuilder
			optimized := trie.NewOpenBoxDomainSetBuilder(2)
			key := name
			if inclusive {
				key = "+." + name
			}
			wantErr := upstream.Insert(key)
			gotErr := optimized.InsertOpenBoxDNS(name, inclusive)
			if (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("%q error %v, want %v", key, gotErr, wantErr)
			}
			if wantErr != nil {
				continue
			}
			want, got := upstream.Build(), optimized.Build()
			base := strings.TrimPrefix(name, ".")
			for _, host := range []string{base, strings.ToUpper(base), "host." + base, "nested.test." + base, "not" + base, "test"} {
				if got.Has(host) != want.Has(host) {
					t.Fatalf("lookup %q mismatches upstream for %q", host, key)
				}
			}
		}
	}
}
