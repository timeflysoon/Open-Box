package hotapply

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

func runtimeDoer(calls *[]call, supported bool) Doer {
	return func(_ context.Context, method, path string, body []byte, secret string) (int, []byte, error) {
		*calls = append(*calls, call{method: method, path: path, body: body, secret: secret})
		if method == http.MethodGet && path == "/openbox/runtime" {
			if supported {
				return 200, []byte(`{"rules":1}`), nil
			}
			return 404, []byte(`404 page not found`), nil
		}
		if method == http.MethodPut && path == "/openbox/outbounds" {
			return 200, []byte(`{"created":[],"replaced":[],"removed":[],"runtime":true}`), nil
		}
		return 404, nil, nil
	}
}

const runtimeDeployedCfg = `{"log":{"level":"warn"},
 "outbounds":[{"type":"direct","tag":"direct"}],
 "dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[{"domain":["old.example"],"server":"dns-direct"}]},
 "route":{"final":"direct","rules":[{"domain":["old.example"],"outbound":"direct"}]}}`

const runtimeFreshCfg = `{"log":{"level":"warn"},
 "outbounds":[{"type":"direct","tag":"direct"}],
 "dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[{"domain":["sub.example"],"server":"dns-direct"}]},
 "route":{"final":"direct","rules":[{"domain":["sub.example"],"outbound":"direct"}]}}`

func TestSingBoxSwapAppliesRuntimeRules(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, runtimeDeployedCfg)
	fresh := configJSON(t, runtimeFreshCfg)
	var calls []call
	var written []byte
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build:      func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:      func(context.Context, []byte) error { return nil },
		WriteConfig: func(data []byte) error {
			written = data
			return os.WriteFile(cfgPath, data, 0o600)
		},
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:         runtimeDoer(&calls, true),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed != 2 {
		t.Fatalf("route / dns 规则各热换代一项,changed 应为 2: %+v", res)
	}
	if len(calls) != 2 || calls[0].method != http.MethodGet || calls[0].path != "/openbox/runtime" ||
		calls[1].method != http.MethodPut || calls[1].path != "/openbox/outbounds" {
		t.Fatalf("调用顺序/路径不对: %+v", calls)
	}
	var body struct {
		Outbounds []any `json:"outbounds"`
		Runtime   *struct {
			RouteRules []map[string]any `json:"routeRules"`
			DNSRules   []map[string]any `json:"dnsRules"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(calls[1].body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Runtime == nil || len(body.Runtime.RouteRules) != 1 || body.Runtime.DNSRules == nil {
		t.Fatalf("PUT 正文缺 runtime 规则: %s", calls[1].body)
	}
	if body.Runtime.RouteRules[0]["outbound"] != "direct" || body.Runtime.DNSRules[0]["server"] != "dns-direct" {
		t.Fatalf("规则内容不对: %s", calls[1].body)
	}
	var next map[string]any
	if err := json.Unmarshal(written, &next); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "sub.example") {
		t.Fatalf("写回的 config.json 应包含新规则: %s", written)
	}
	if route, _ := next["route"].(map[string]any); route["final"] != "direct" {
		t.Fatalf("route.final 应保持原样: %s", written)
	}
	if track.count() != 1 {
		t.Fatalf("规则热换代成功应记 nodes: %d", track.count())
	}
}

type pendingFakeTracker struct {
	fakeTracker
	pending singbox.PendingRestart
}

func (p *pendingFakeTracker) Pending(context.Context) (singbox.PendingRestart, error) {
	return p.pending, nil
}

func TestSingBoxSwapNoConfigChangeRecordsNodes(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, runtimeDeployedCfg)
	fresh := configJSON(t, runtimeDeployedCfg)
	wrote := false
	swap := &SingBoxSwap{
		ConfigFile:  cfgPath,
		Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:       func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error { wrote = true; return nil },
		Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
	}
	track := &pendingFakeTracker{pending: singbox.PendingRestart{Pending: true, Reasons: []string{singbox.ReasonNodes}}}
	res := swap.Apply(context.Background(), track, nil)
	if !res.OK || res.Changed != 0 || wrote {
		t.Fatalf("配置没变不应写盘: %+v wrote=%v", res, wrote)
	}
	if track.count() != 1 {
		t.Fatalf("配置已和输入一致且挂着 nodes 待重启时应记 nodes,实际 %d", track.count())
	}
	// 没挂 nodes 时什么都不做,不白写记录。
	clean := &pendingFakeTracker{}
	res = swap.Apply(context.Background(), clean, nil)
	if !res.OK || res.Changed != 0 || wrote || clean.count() != 0 {
		t.Fatalf("没有待重启不应记 nodes: %+v wrote=%v track=%d", res, wrote, clean.count())
	}
}

func TestSingBoxSwapRuntimeRulesUnsupportedOrOtherSections(t *testing.T) {
	t.Run("内核不支持规则换代", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.json")
		writeFile(t, cfgPath, runtimeDeployedCfg)
		fresh := configJSON(t, runtimeFreshCfg)
		var calls []call
		wrote := false
		swap := &SingBoxSwap{
			ConfigFile:  cfgPath,
			Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
			Check:       func(context.Context, []byte) error { return nil },
			WriteConfig: func([]byte) error { wrote = true; return nil },
			Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
			Do:          runtimeDoer(&calls, false),
		}
		track := &fakeTracker{}
		res := swap.Apply(context.Background(), track, nil)
		if !res.OK || res.Changed != 0 || wrote || track.count() != 0 {
			t.Fatalf("不支持时不应热换代或写配置: %+v wrote=%v track=%d", res, wrote, track.count())
		}
		if len(calls) != 1 || calls[0].path != "/openbox/runtime" {
			t.Fatalf("只应探测能力: %+v", calls)
		}
	})
	t.Run("其他段落也变了不热换代", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.json")
		writeFile(t, cfgPath, runtimeDeployedCfg)
		fresh := configJSON(t, strings.Replace(runtimeFreshCfg, `"final":"direct"`, `"final":"other"`, 1))
		var calls []call
		wrote := false
		swap := &SingBoxSwap{
			ConfigFile:  cfgPath,
			Build:       func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
			Check:       func(context.Context, []byte) error { return nil },
			WriteConfig: func([]byte) error { wrote = true; return nil },
			Controller:  func() (string, string, error) { return "127.0.0.1:9095", "", nil },
			Do:          runtimeDoer(&calls, true),
		}
		res := swap.Apply(context.Background(), &fakeTracker{}, nil)
		if !res.OK || res.Changed != 0 || wrote || len(calls) != 0 {
			t.Fatalf("route.final 变化只能重启: %+v wrote=%v calls=%d", res, wrote, len(calls))
		}
	})
}
