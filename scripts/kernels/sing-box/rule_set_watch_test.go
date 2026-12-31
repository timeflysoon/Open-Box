package rule

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/srs"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/json"
)

// tcp20: low-memory builds (the iOS network extension) don't watch compiled .srs rule sets;
// source rule sets (hot-switch flags, node direct lists) are watched everywhere. The
// patch tests run this twice: with the router's tags and with with_low_memory added.
func TestOpenBoxRuleSetWatch(t *testing.T) {
	dir := t.TempDir()
	ruleSet := option.PlainRuleSet{Rules: []option.HeadlessRule{{
		Type:           C.RuleTypeDefault,
		DefaultOptions: option.DefaultHeadlessRule{Domain: []string{"example.com"}},
	}}}
	var compiled bytes.Buffer
	if err := srs.Write(&compiled, ruleSet, C.RuleSetVersion3); err != nil {
		t.Fatal(err)
	}
	binaryPath := filepath.Join(dir, "geosite-test.srs")
	if err := os.WriteFile(binaryPath, compiled.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	source, err := json.Marshal(option.PlainRuleSetCompat{Version: C.RuleSetVersion3, Options: ruleSet})
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(dir, "obflip-test.json")
	if err := os.WriteFile(sourcePath, source, 0o644); err != nil {
		t.Fatal(err)
	}
	logger := log.NewNOPFactory().NewLogger("rule-set")
	load := func(tag string, path string, format string) *LocalRuleSet {
		set, err := NewLocalRuleSet(context.Background(), logger, tag, option.RuleSet{
			Type: C.RuleSetTypeLocal, Format: format, LocalOptions: option.LocalRuleSet{Path: path},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = set.Close() })
		return set
	}
	binary := load("geosite-test", binaryPath, C.RuleSetFormatBinary)
	sourceSet := load("obflip-test", sourcePath, C.RuleSetFormatSource)
	binary.IncRef()
	sourceSet.IncRef()
	updater := NewRuleSetUpdater(context.Background(), logger, []adapter.RuleSet{binary, sourceSet})
	if updater == nil {
		t.Fatal("expected rule-set updater for local rule sets")
	}
	updater.Start()
	t.Cleanup(func() { _ = updater.Close() })
	if updater.watcher == nil {
		t.Fatal("source rule sets must stay watched")
	}
	// LowMemory builds skip binary .srs in RuleSetUpdater, leaving only the source rule set watched.
	binaryOnly := load("geosite-only", binaryPath, C.RuleSetFormatBinary)
	binaryOnly.IncRef()
	binUpdater := NewRuleSetUpdater(context.Background(), logger, []adapter.RuleSet{binaryOnly})
	if binUpdater == nil {
		t.Fatal("expected rule-set updater for binary rule set")
	}
	binUpdater.Start()
	t.Cleanup(func() { _ = binUpdater.Close() })
	if (binUpdater.watcher == nil) != common.LowMemory {
		t.Fatalf("binary rule set watched=%v with LowMemory=%v", binUpdater.watcher != nil, common.LowMemory)
	}
}

func TestOpenBoxRuleSetWatchSharedSources(t *testing.T) {
	baseDir := t.TempDir()
	realDir := filepath.Join(baseDir, "flip-real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(baseDir, "flip-link")
	useDir := realDir
	if err := os.Symlink(realDir, linkDir); err == nil {
		useDir = linkDir
	}

	ctx := WithSourceRuleSetWatcher(context.Background())
	logger := log.NewNOPFactory().NewLogger("source-watch")
	writeSource := func(path, domain string) {
		t.Helper()
		data, err := json.Marshal(option.PlainRuleSetCompat{
			Version: C.RuleSetVersion3,
			Options: option.PlainRuleSet{Rules: []option.HeadlessRule{{
				Type:           C.RuleTypeDefault,
				DefaultOptions: option.DefaultHeadlessRule{Domain: []string{domain}},
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path+".tmp", data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	writeBinary := func(path, domain string) {
		t.Helper()
		var buf bytes.Buffer
		err := srs.Write(&buf, option.PlainRuleSet{Rules: []option.HeadlessRule{{
			Type:           C.RuleTypeDefault,
			DefaultOptions: option.DefaultHeadlessRule{Domain: []string{domain}},
		}}}, C.RuleSetVersion3)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path+".tmp", buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	loadSource := func(dir, tag string) *LocalRuleSet {
		path := filepath.Join(dir, tag+".json")
		writeSource(path, "old."+tag)
		s, err := NewLocalRuleSet(ctx, logger, tag, option.RuleSet{
			Type:         C.RuleSetTypeLocal,
			Format:       C.RuleSetFormatSource,
			LocalOptions: option.LocalRuleSet{Path: path},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}

	a := loadSource(useDir, "flag-a")
	b := loadSource(realDir, "node-direct")
	if a.sharedWatcher == nil || a.sharedWatcher != b.sharedWatcher {
		t.Fatal("source files did not share a watcher")
	}

	var binSet *LocalRuleSet
	binPath := filepath.Join(useDir, "obflip-need.srs")
	writeBinary(binPath, "old.binary.example")
	var err error
	binSet, err = NewLocalRuleSet(ctx, logger, "obflip-need", option.RuleSet{
		Type:         C.RuleSetTypeLocal,
		Format:       C.RuleSetFormatBinary,
		LocalOptions: option.LocalRuleSet{Path: binPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binSet.Close() })
	if common.LowMemory {
		if binSet.sharedWatcher != nil {
			t.Fatal("low-memory binary rule-set must remain unwatched")
		}
	} else {
		if binSet.sharedWatcher != a.sharedWatcher {
			t.Fatal("router/desktop binary .srs rule-set did not share the same parent-dir watcher")
		}
	}

	if err := a.StartContext(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.StartContext(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := binSet.StartContext(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Dynamic registration after watcher already started (e.g. runtime hot rule-set addition).
	lateDir := filepath.Join(baseDir, "late-sub")
	if err := os.MkdirAll(lateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	late := loadSource(lateDir, "late-flag")
	if err := late.StartContext(ctx, nil); err != nil {
		t.Fatal(err)
	}

	await := func(set *LocalRuleSet, domain string) {
		t.Helper()
		end := time.Now().Add(2 * time.Second)
		for time.Now().Before(end) {
			if set.Match(&adapter.InboundContext{Domain: domain}) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("atomic rule-set update for %s did not apply", domain)
	}

	writeSource(filepath.Join(useDir, "flag-a.json"), "new.flag-a")
	await(a, "new.flag-a")

	if !common.LowMemory {
		writeBinary(binPath, "new.binary.example")
		await(binSet, "new.binary.example")
	}

	writeSource(filepath.Join(lateDir, "late-flag.json"), "new.late-flag")
	await(late, "new.late-flag")

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	// Double Close must be race-free and idempotent.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	writeSource(filepath.Join(realDir, "node-direct.json"), "new.node-direct")
	await(b, "new.node-direct")

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := binSet.Close(); err != nil {
		t.Fatal(err)
	}
	if err := late.Close(); err != nil {
		t.Fatal(err)
	}
	if len(a.sharedWatcher.sets) != 0 || a.sharedWatcher.watcher != nil {
		t.Fatal("closed sets remained registered or watcher remained open")
	}
}

func TestOpenBoxWatchDistinctParentsAndFailedReplacement(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := WithSourceRuleSetWatcher(context.Background()).Value(sourceWatcherKey{}).(*sourceRuleSetWatcher)
	for _, name := range []string{"rules", "rules/flip", "rulesets"} {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		set := &LocalRuleSet{}
		w.add(set, filepath.Join(dir, "list.json"))
		defer w.remove(set)
	}
	if err := w.start(); err != nil {
		t.Fatal(err)
	}
	before := w.watcher
	if got := len(before.WatchList()); got != 3 {
		t.Fatalf("only %d of three parents registered", got)
	}
	bad := &LocalRuleSet{}
	w.add(bad, filepath.Join(base, "absent", "list.json"))
	defer w.remove(bad)
	if w.err == nil || w.watcher != before || len(before.WatchList()) != 3 {
		t.Fatal("failed replacement lost the working watcher")
	}
}
