package mihomo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testVersion29 = "Mihomo Meta v1.19.34-openbox.29 linux amd64 with go1.26.11 unknown time"

var errPreflightBoom = errors.New("进内核前放行规则未通过 nftables 校验：mock entry check failed")

// deployWithPreflightDegrade 用「预检对含 terminal_dns 的入口失败、纯 TUN 入口通过」的假件跑一次部署。
func deployWithPreflightDegrade(t *testing.T, profile map[string]any, version string) (DeployResult, *Deployer, *[]string) {
	t.Helper()
	_, addr := fakeController(t, "s")
	svc := &fakeSvc{running: true}
	res := testResultTun(addr, "s", true)
	res.Entry = "chain terminal_dns {\n}"
	pure := testResultTun(addr, "s", false)
	pure.Entry = "chain entry_bypass_in {\n}"

	d := newDep(t, svc, res)
	d.Paths.Inputs = filepath.Join(filepath.Dir(d.Paths.Config), "mihomo.inputs")
	calls := []string{}
	d.EntryPreflight = func(_ context.Context, entry string) error {
		calls = append(calls, entry)
		if strings.Contains(entry, "terminal_dns") {
			return errPreflightBoom
		}
		return nil
	}
	d.Version = func(context.Context) string { return version }
	d.Rebuild = func(_ context.Context, patch map[string]any) (*BuildResult, error) {
		tun, _ := patch["tun"].(map[string]any)
		if tun["autoRedirect"] != false || len(patch) != 1 || len(tun) != 1 {
			t.Fatalf("降级补丁只能改 tun.autoRedirect(不碰节点端口/fake-ip-filter 等): %v", patch)
		}
		return pure, nil
	}
	d.BypassPortsConfigured = func(context.Context) bool { return BypassPortsConfiguredFromProfile(profile) }
	d.ClientRoutesEnabled = func(context.Context) bool { return ClientRoutesEnabledFromProfile(profile) }
	return d.Deploy(context.Background()), d, &calls
}

func TestMihomoDeployDegradesOnPreflightFailure(t *testing.T) {
	res, d, calls := deployWithPreflightDegrade(t, map[string]any{}, testVersion29)
	if !res.OK || res.Stage != MihomoStageRunning {
		t.Fatalf("预检失败应降级成纯 TUN 并成功: %+v", res)
	}
	if res.Message != "" || res.Warning != redirectFallbackWarning {
		t.Fatalf("message 应为空、warning 为降级文案: %+v", res)
	}
	if len(*calls) != 2 || !strings.Contains((*calls)[1], "entry_bypass") {
		t.Fatalf("应先预检原入口、再预检纯 TUN 入口: %v", *calls)
	}
	text, err := os.ReadFile(d.Paths.Config)
	if err != nil || !strings.Contains(string(text), `"auto-redirect":false`) {
		t.Fatalf("落盘应是 auto-redirect=false: %v %s", err, text)
	}
	meta, err := os.ReadFile(d.Paths.Inputs)
	if err != nil || !strings.Contains(string(meta), "warning") || !strings.Contains(string(meta), "纯 TUN 兼容模式") {
		t.Fatalf("config.meta.json 应带 warning: %v %s", err, meta)
	}
}

// 例外 E 的「节点端口」(nodePorts)与 462 的绕过端口不是同一字段:只配节点端口时仍应降级。
func TestMihomoDegradeIgnoresNodePorts(t *testing.T) {
	profile := map[string]any{
		"nodePorts": map[string]any{"enabled": true, "items": []any{map[string]any{"port": float64(8080)}}},
	}
	if BypassPortsConfiguredFromProfile(profile) {
		t.Fatal("nodePorts 不该被当作绕过端口")
	}
	if ClientRoutesEnabledFromProfile(profile) {
		t.Fatal("nodePorts 不该被当作终端分流")
	}
	res, _, _ := deployWithPreflightDegrade(t, profile, testVersion29)
	if !res.OK || res.Warning != redirectFallbackWarning {
		t.Fatalf("只配节点端口时应仍会降级: %+v", res)
	}
}

func TestMihomoDegradeRefusedWithBypassPorts(t *testing.T) {
	profile := map[string]any{"bypassPorts": "8443"}
	res, _, _ := deployWithPreflightDegrade(t, profile, testVersion29)
	if res.OK || res.Stage != MihomoStageValidate {
		t.Fatalf("有绕过端口不该降级: %+v", res)
	}
	if !strings.Contains(res.Message, "当前端口或终端分流设置需要保留，请修复 nftables 后重试") {
		t.Fatalf("提示应带保留说明: %s", res.Message)
	}
}

func TestMihomoDegradeRefusedWithClientRoutes(t *testing.T) {
	profile := map[string]any{"clientRoutes": []any{map[string]any{"enabled": true, "ips": []any{"192.168.1.9"}}}}
	res, _, _ := deployWithPreflightDegrade(t, profile, testVersion29)
	if res.OK || res.Stage != MihomoStageValidate || !strings.Contains(res.Message, "当前端口或终端分流设置需要保留，请修复 nftables 后重试") {
		t.Fatalf("有启用的终端分流不该降级: %+v", res)
	}
}

func TestMihomoDegradeRequiresBuild8(t *testing.T) {
	res, _, _ := deployWithPreflightDegrade(t, map[string]any{}, "Mihomo Meta v1.19.34-openbox.7 linux amd64")
	if res.OK || res.Stage != MihomoStageValidate {
		t.Fatalf("openbox.7 不该降级: %+v", res)
	}
	if res.Message != errPreflightBoom.Error() {
		t.Fatalf("不该降级时应原样报预检错: %q", res.Message)
	}
}

// 启动期 /openbox/tun 的 error 命中 462 的 redirectTunRe 时,按同一套门槛降级成纯 TUN(单测 mock 该接口)。
func TestMihomoDeployDegradesOnTunRedirectFailure(t *testing.T) {
	const secret = "s"
	const tunErr = "auto-redirect: setup nftables: exit status 1"
	rebuilt := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/openbox/tun" {
			if rebuilt {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"error": tunErr})
			return
		}
		_, _ = w.Write([]byte(`{"meta":true,"version":"v1.19.34-openbox.29"}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	svc := &fakeSvc{running: true}
	res := testResultTun(addr, secret, true)
	res.Entry = "chain terminal_dns {\n}"
	pure := testResultTun(addr, secret, false)
	pure.Entry = "chain entry_bypass_in {\n}"
	d := newDep(t, svc, res)
	d.Paths.Inputs = filepath.Join(filepath.Dir(d.Paths.Config), "mihomo.inputs")
	d.Version = func(context.Context) string { return testVersion29 }
	d.EntryPreflight = func(context.Context, string) error { return nil }
	d.Rebuild = func(_ context.Context, patch map[string]any) (*BuildResult, error) {
		rebuilt = true
		return pure, nil
	}
	d.BypassPortsConfigured = func(context.Context) bool { return false }
	d.ClientRoutesEnabled = func(context.Context) bool { return false }

	got := d.Deploy(context.Background())
	if !got.OK || got.Stage != MihomoStageRunning {
		t.Fatalf("/openbox/tun 命中 redirectTunRe 应降级成纯 TUN 并成功: %+v", got)
	}
	if got.Message != "" || got.Warning != redirectFallbackWarning {
		t.Fatalf("message 应为空、warning 为降级文案: %+v", got)
	}
	text, err := os.ReadFile(d.Paths.Config)
	if err != nil || !strings.Contains(string(text), `"auto-redirect":false`) {
		t.Fatalf("落盘应是 auto-redirect=false: %v %s", err, text)
	}
}

// /openbox/tun 的 error 不命中 redirectTunRe 时不该降级(仍按启动失败恢复原内核设置)。
func TestMihomoDeployTunErrorNotMatchingDoesNotDegrade(t *testing.T) {
	const secret = "s"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/openbox/tun" {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "configure tun interface: invalid argument"})
			return
		}
		_, _ = w.Write([]byte(`{"meta":true,"version":"v1.19.34-openbox.29"}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	svc := &fakeSvc{running: true}
	res := testResultTun(addr, secret, true)
	res.Entry = "chain terminal_dns {\n}"
	d := newDep(t, svc, res)
	d.Version = func(context.Context) string { return testVersion29 }
	d.EntryPreflight = func(context.Context, string) error { return nil }
	d.Rebuild = func(context.Context, map[string]any) (*BuildResult, error) {
		t.Fatal("不命中 redirectTunRe 不该重建配置")
		return nil, nil
	}
	d.BypassPortsConfigured = func(context.Context) bool { return false }
	d.ClientRoutesEnabled = func(context.Context) bool { return false }

	got := d.Deploy(context.Background())
	if got.OK || got.Stage != MihomoStageStart {
		t.Fatalf("不该降级: %+v", got)
	}
	if !strings.Contains(got.Message, "mihomo TUN 启动失败：") {
		t.Fatalf("应带 TUN 错误原因: %s", got.Message)
	}
}
