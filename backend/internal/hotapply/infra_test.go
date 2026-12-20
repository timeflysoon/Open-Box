package hotapply

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// 511:基础设施类改动(dns_mode 等)不做在线热更新,直接回 ok:false + reason + message,
// 不生成配置、不写盘、不调内核。
func TestServiceInfraGateRefusesHotApply(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	built := 0
	var calls []call
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			built++
			return &singbox.Built{Config: configJSON(t, deployedCfg)}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:1", "", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	s := &Service{
		Kernel:  func() (string, error) { return "sing-box", nil },
		Running: func(context.Context) (bool, error) { return true, nil },
		SignBox: swap,
		Infra: func(context.Context) (string, string) {
			return "dns-infrastructure", "DNS 接管方式变化需要重新部署"
		},
	}
	res := s.Apply(context.Background())
	if res.OK || res.Reason != "dns-infrastructure" || res.Message != "DNS 接管方式变化需要重新部署" {
		t.Fatalf("基础设施类改动应被挡住: %+v", res)
	}
	if built != 0 || len(calls) != 0 {
		t.Fatalf("被挡住就不该生成配置或调内核: built=%d calls=%d", built, len(calls))
	}
}

// Infra 回空(非基础设施类)时照常走原来的热更新流程。
func TestServiceInfraGateAllowsOthers(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, deployedCfg)
	var calls []call
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build: func(context.Context) (*singbox.Built, error) {
			return &singbox.Built{Config: configJSON(t, deployedCfg)}, nil
		},
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:1", "", nil },
		Do:          fakeDoer(204, "", &calls),
	}
	called := false
	s := &Service{
		Kernel:  func() (string, error) { return "sing-box", nil },
		Running: func(context.Context) (bool, error) { return true, nil },
		SignBox: swap,
		Infra: func(context.Context) (string, string) {
			called = true
			return "", ""
		},
	}
	res := s.Apply(context.Background())
	if !res.OK || res.Reason != "" {
		t.Fatalf("非基础设施类应照常跑热更新: %+v", res)
	}
	if !called {
		t.Fatal("应问过 Infra 门槛")
	}
}
