package hotapply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/mihomo"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func TestSingBoxSwapCommitsSelectionsAfterSuccess(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, `{"log":{"level":"warn"},
	 "outbounds":[
	  {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"new"},
	  {"type":"selector","tag":"手动","outbounds":["HK"]}
	 ],
	 "route":{"final":"手动"}}`)
	var calls []call
	var gotBase, gotApplied map[string]any
	commitCalls := 0
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, Selections: map[string]any{"手动": "HK"}}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func(data []byte) error { return os.WriteFile(cfgPath, data, 0o600) },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:          fakeDoer(200, `{}`, &calls),
		SnapshotSelections: func() (map[string]any, map[string]any, error) {
			return map[string]any{"手动": "旧"}, nil, nil
		},
		CommitSelections: func(_ context.Context, base, applied map[string]any) error {
			commitCalls++
			gotBase, gotApplied = base, applied
			return nil
		},
	}
	res := swap.Apply(context.Background(), &fakeTracker{}, nil)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if commitCalls != 1 || gotBase["手动"] != "旧" || gotApplied["手动"] != "HK" {
		t.Fatalf("commit calls=%d base=%v applied=%v", commitCalls, gotBase, gotApplied)
	}
}

func TestSingBoxSwapCommitFailureRollsBackKernelAndConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, `{"log":{"level":"warn"},
	 "outbounds":[
	  {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"new"},
	  {"type":"selector","tag":"手动","outbounds":["HK"]}
	 ],
	 "route":{"final":"手动"}}`)
	var paths []string
	doer := func(_ context.Context, method, path string, body []byte, secret string) (int, []byte, error) {
		paths = append(paths, path)
		return 200, []byte(`{}`), nil
	}
	track := &fakeTracker{}
	swap := &SingBoxSwap{
		ConfigFile:  cfgPath,
		Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func(data []byte) error { return os.WriteFile(cfgPath, data, 0o600) },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:          doer,
		CommitSelections: func(context.Context, map[string]any, map[string]any) error {
			return errors.New("磁盘满了")
		},
	}
	res := swap.Apply(context.Background(), track, nil)
	if res.OK || !res.RolledBack || res.RollbackFailed {
		t.Fatalf("应回滚成功并报错: %+v", res)
	}
	if len(paths) != 2 || paths[0] != "/openbox/outbounds" || paths[1] != "/openbox/outbounds" {
		t.Fatalf("应发一次应用 + 一次回滚请求: %v", paths)
	}
	now, _ := os.ReadFile(cfgPath)
	if string(now) != deployedCfg {
		t.Fatalf("提交失败后配置必须恢复原样: %s", now)
	}
	if track.count() != 0 {
		t.Fatal("失败了不能记 nodes 已应用")
	}
}

func TestSingBoxSwapRollbackFailureMarksFailOpenRisk(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, `{"outbounds":[{"type":"shadowsocks","tag":"HK","password":"new"}]}`)
	n := 0
	doer := func(context.Context, string, string, []byte, string) (int, []byte, error) {
		n++
		if n == 1 {
			return 200, []byte(`{}`), nil
		}
		return 500, []byte(`{"message":"rollback failed"}`), nil
	}
	swap := &SingBoxSwap{
		ConfigFile:  cfgPath,
		Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return errors.New("写失败") },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		Do:          doer,
	}
	res := swap.Apply(context.Background(), nil, nil)
	if res.OK || !res.RollbackFailed || res.RolledBack {
		t.Fatalf("回滚失败必须标记 RollbackFailed: %+v", res)
	}
	now, _ := os.ReadFile(cfgPath)
	if string(now) != deployedCfg {
		t.Fatal("盘上旧配置应保持不变")
	}
}

func TestSingBoxSwapSnapshotErrorStopsBeforeBuild(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	built := false
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			built = true
			return nil, nil
		},
		SnapshotSelections: func() (map[string]any, map[string]any, error) {
			return nil, nil, errors.New("坏 JSON")
		},
		CommitSelections: func(context.Context, map[string]any, map[string]any) error { return nil },
	}
	res := swap.Apply(context.Background(), nil, nil)
	if res.OK || res.Reason != "error" || built {
		t.Fatalf("快照损坏应直接失败且不生成配置: %+v built=%v", res, built)
	}
}

func TestSingBoxSwapCommitCalledWhenNoOutboundChanges(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, deployedCfg)
	calls := 0
	var applied map[string]any
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, Selections: map[string]any{"手动": "HK"}}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		CommitSelections: func(_ context.Context, _ map[string]any, a map[string]any) error {
			calls++
			applied = a
			return nil
		},
	}
	res := swap.Apply(context.Background(), nil, nil)
	if !res.OK || calls != 1 || !reflect.DeepEqual(applied, map[string]any{"手动": "HK"}) {
		t.Fatalf("配置无变化也应提交待生效选择: res=%+v calls=%d applied=%v", res, calls, applied)
	}
}

func TestMihomoSwapCommitFailureRollsBackConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "old"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	oldRaw := yamlOf(t, deployedMap)
	writeFile(t, cfgPath, oldRaw)
	freshMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "new"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	built := &mihomo.BuildResult{Config: mustOrdered(t, freshMap), Selections: map[string]string{"手动": "HK"}}
	var calls []call
	var hotWrites []string
	var cfgWrites []string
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
		WriteHot: func(data []byte) error {
			hotWrites = append(hotWrites, string(data))
			return nil
		},
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "s", nil },
		Do:         fakeDoer(204, "", &calls),
		CommitSelections: func(context.Context, map[string]any, map[string]any) error {
			return errors.New("保存失败")
		},
	}
	res := swap.Apply(context.Background(), &fakeTracker{}, nil)
	if res.OK || !res.RolledBack || res.RollbackFailed {
		t.Fatalf("应回滚成功并报错: %+v", res)
	}
	if len(calls) != 2 {
		t.Fatalf("应发一次应用 + 一次回滚 reload: %d", len(calls))
	}
	if len(cfgWrites) != 2 || cfgWrites[1] != oldRaw {
		t.Fatalf("旧配置应写回: writes=%d same=%v", len(cfgWrites), len(cfgWrites) > 1 && cfgWrites[1] == oldRaw)
	}
	if len(hotWrites) < 2 || !strings.Contains(hotWrites[len(hotWrites)-1], "old") {
		t.Fatalf("回滚应把旧配置写回临时文件: %v", hotWrites)
	}
}

func TestSingBoxSwapMigrationFailureRollsBackBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, `{"log":{"level":"warn"},"outbounds":[
	 {"type":"shadowsocks","tag":"HK","server":"hk.example.com","server_port":8388,"password":"new"},
	 {"type":"selector","tag":"手动","outbounds":["HK"]}],"route":{"final":"手动"}}`)
	n := 0
	doer := func(context.Context, string, string, []byte, string) (int, []byte, error) {
		n++
		return 200, []byte(`{}`), nil
	}
	committed := false
	swap := &SingBoxSwap{
		ConfigFile:  cfgPath,
		Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func(data []byte) error { return os.WriteFile(cfgPath, data, 0o600) },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		Do:          doer,
		MigrateSelections: func(context.Context, map[string]any, map[string]any, map[string]any) (map[string]any, error) {
			return nil, errors.New("迁移失败")
		},
		CommitSelections: func(context.Context, map[string]any, map[string]any) error {
			committed = true
			return nil
		},
	}
	res := swap.Apply(context.Background(), nil, nil)
	if res.OK || !res.RolledBack || res.RollbackFailed || committed {
		t.Fatalf("迁移失败应回滚且不提交: %+v committed=%v", res, committed)
	}
	if n != 2 {
		t.Fatalf("应有应用 + 回滚两次内核请求: %d", n)
	}
	now, _ := os.ReadFile(cfgPath)
	if string(now) != deployedCfg {
		t.Fatal("迁移失败后配置应恢复原样")
	}
}

func TestSingBoxSwapSkipsSelectionWritesWhenNoChangesAndNoPending(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, deployedCfg)
	commitCalls, migrateCalls := 0, 0
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, Selections: map[string]any{"手动": "HK"}}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		SnapshotSelections: func() (map[string]any, map[string]any, error) {
			return map[string]any{"手动": "旧"}, map[string]any{}, nil
		},
		MigrateSelections: func(context.Context, map[string]any, map[string]any, map[string]any) (map[string]any, error) {
			migrateCalls++
			return nil, nil
		},
		CommitSelections: func(context.Context, map[string]any, map[string]any) error {
			commitCalls++
			return nil
		},
	}
	if res := swap.Apply(context.Background(), nil, nil); !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if migrateCalls != 0 || commitCalls != 0 {
		t.Fatalf("配置无变化且无待生效选择时不应迁移 / 写选择: migrate=%d commit=%d", migrateCalls, commitCalls)
	}
}

func TestSingBoxSwapCommitsPendingWhenNoChangesWithoutMigration(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	fresh := configJSON(t, deployedCfg)
	commitCalls, migrateCalls := 0, 0
	var applied map[string]any
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: fresh, Selections: map[string]any{"手动": "HK"}}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
		SnapshotSelections: func() (map[string]any, map[string]any, error) {
			return map[string]any{"手动": "旧"}, map[string]any{"手动": "HK"}, nil
		},
		MigrateSelections: func(context.Context, map[string]any, map[string]any, map[string]any) (map[string]any, error) {
			migrateCalls++
			return nil, nil
		},
		CommitSelections: func(_ context.Context, _ map[string]any, a map[string]any) error {
			commitCalls++
			applied = a
			return nil
		},
	}
	if res := swap.Apply(context.Background(), nil, nil); !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	if migrateCalls != 0 || commitCalls != 1 || applied["手动"] != "HK" {
		t.Fatalf("无待生效选择时不应迁移但应提交待生效项: migrate=%d commit=%d applied=%v", migrateCalls, commitCalls, applied)
	}
}

func TestMihomoSwapSkipsSelectionWritesWhenNoChangesAndNoPending(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mihomo.yaml")
	deployedMap := map[string]any{
		"proxies":      []any{map[string]any{"name": "HK", "type": "ss", "password": "old"}},
		"proxy-groups": []any{map[string]any{"name": "手动", "type": "select", "proxies": []any{"HK"}}},
		"rules":        []any{"MATCH,手动"},
	}
	oldRaw := yamlOf(t, deployedMap)
	writeFile(t, cfgPath, oldRaw)
	built := &mihomo.BuildResult{Config: mustOrdered(t, deployedMap), Selections: map[string]string{"手动": "HK"}}
	commitCalls, migrateCalls := 0, 0
	swap := &MihomoSwap{
		ConfigFile:  cfgPath,
		HotFile:     filepath.Join(dir, "mihomo.hot.yaml"),
		Build:       func(context.Context) (*mihomo.BuildResult, error) { return built, nil },
		Parse:       mihomo.ParseYAML,
		Marshal:     mihomo.MarshalYAML,
		WriteConfig: func([]byte) error { return nil },
		WriteHot:    func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "s", nil },
		Do:          fakeDoer(204, "", nil),
		SnapshotSelections: func() (map[string]any, map[string]any, error) {
			return map[string]any{"手动": "旧"}, map[string]any{}, nil
		},
		MigrateSelections: func(context.Context, map[string]any, map[string]any, map[string]any) (map[string]any, error) {
			migrateCalls++
			return nil, nil
		},
		CommitSelections: func(context.Context, map[string]any, map[string]any) error {
			commitCalls++
			return nil
		},
	}
	if res := swap.Apply(context.Background(), nil, nil); !res.OK || res.Changed != 0 {
		t.Fatalf("应成功且无变化: %+v", res)
	}
	if migrateCalls != 0 || commitCalls != 0 {
		t.Fatalf("mihomo 配置无变化且无待生效选择时不应迁移 / 写选择: migrate=%d commit=%d", migrateCalls, commitCalls)
	}
}
