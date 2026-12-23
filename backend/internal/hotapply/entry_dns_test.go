package hotapply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func TestSingBoxSwapEntryDNSFailureRollsBackAll(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	entryPath := filepath.Join(dir, "entry-bypass.nft")
	if err := os.WriteFile(entryPath, []byte("old-entry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fresh := configJSON(t, `{"log":{"level":"warn"},
	 "outbounds":[
	  {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"new"},
	  {"type":"selector","tag":"手动","outbounds":["HK"]}
	 ],
	 "route":{"final":"手动"}}`)
	var calls []call
	var entryWrites []string
	dnsRestores := 0
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, Entry: "new-entry"}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func(data []byte) error { return os.WriteFile(cfgPath, data, 0o600) },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:          fakeDoer(200, `{}`, &calls),
		EntryFile:   entryPath,
		ApplyEntry: func(_ context.Context, entry string) error {
			entryWrites = append(entryWrites, entry)
			if strings.TrimSpace(entry) == "" {
				return os.Remove(entryPath)
			}
			return os.WriteFile(entryPath, []byte(entry+"\n"), 0o644)
		},
		SnapshotDNS: func(context.Context) (func(context.Context) error, error) {
			return func(context.Context) error { dnsRestores++; return nil }, nil
		},
		DNSForward: func(context.Context) error { return errors.New("dns reflow failed") },
	}
	res := swap.Apply(context.Background(), nil, nil)
	if res.OK || !res.RolledBack || res.RollbackFailed {
		t.Fatalf("应回滚并报错: %+v", res)
	}
	got, _ := os.ReadFile(entryPath)
	if string(got) != "old-entry\n" {
		t.Fatalf("入口文件应恢复旧内容: %q writes=%v", got, entryWrites)
	}
	if dnsRestores != 1 {
		t.Fatalf("应恢复 DNS 快照一次: %d", dnsRestores)
	}
	now, _ := os.ReadFile(cfgPath)
	if string(now) != deployedCfg {
		t.Fatalf("配置应回滚: %s", now)
	}
	if len(calls) != 2 || calls[len(calls)-1].path != "/openbox/outbounds" {
		t.Fatalf("应发应用 + 回滚请求: %+v", calls)
	}
}

func TestMihomoSwapEntryDNSFailureRollsBackAll(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "old"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	oldRaw := yamlOf(t, deployedMap)
	writeFile(t, cfgPath, oldRaw)
	entryPath := filepath.Join(dir, "mihomo-entry-bypass.nft")
	if err := os.WriteFile(entryPath, []byte("old-entry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	built := &mihomo.BuildResult{Config: mustOrdered(t, freshMap), Entry: "new-entry"}
	var calls []call
	var cfgWrites []string
	dnsRestores := 0
	swap := &MihomoSwap{
		ConfigFile: cfgPath,
		HotFile:    filepath.Join(dir, "mihomo.hot.yaml"),
		Build:      func(context.Context) (*mihomo.BuildResult, error) { return built, nil },
		Parse:      mihomo.ParseYAML,
		Marshal:    mihomo.MarshalYAML,
		WriteConfig: func(data []byte) error {
			cfgWrites = append(cfgWrites, string(data))
			return nil
		},
		WriteHot:   func([]byte) error { return nil },
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "s", nil },
		Do:         fakeDoer(204, "", &calls),
		EntryFile:  entryPath,
		ApplyEntry: func(_ context.Context, entry string) error {
			return os.WriteFile(entryPath, []byte(entry+"\n"), 0o644)
		},
		SnapshotDNS: func(context.Context) (func(context.Context) error, error) {
			return func(context.Context) error { dnsRestores++; return nil }, nil
		},
		DNSForward: func(context.Context) error { return errors.New("dns reflow failed") },
	}
	res := swap.Apply(context.Background(), nil, nil)
	if res.OK || !res.RolledBack || res.RollbackFailed {
		t.Fatalf("应回滚并报错: %+v", res)
	}
	got, _ := os.ReadFile(entryPath)
	if string(got) != "old-entry\n" {
		t.Fatalf("入口文件应恢复旧内容: %q", got)
	}
	if dnsRestores != 1 {
		t.Fatalf("应恢复 DNS 快照一次: %d", dnsRestores)
	}
	if len(cfgWrites) < 2 || cfgWrites[len(cfgWrites)-1] != oldRaw {
		t.Fatalf("旧配置应写回: %v", cfgWrites)
	}
}
