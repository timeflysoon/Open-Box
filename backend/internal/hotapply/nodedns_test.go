package hotapply

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

const nodeDNSDeployed = `{"log":{"level":"warn"},
 "dns":{"servers":[{"type":"udp","tag":"dns-sub-r1","server":"223.5.5.5"},{"type":"local","tag":"dns-direct"}],"rules":[]},
 "outbounds":[
  {"type":"trojan","tag":"node-1","server":"node.example","server_port":443,"domain_resolver":"dns-sub-r1"},
  {"type":"direct","tag":"direct"}
 ],
 "route":{"final":"direct","rules":[{"domain":["old.example"],"outbound":"direct"}]}}`

const nodeDNSFreshRetired = `{"log":{"level":"warn"},
 "dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[{"domain":["newdns.example"],"server":"dns-direct"}]},
 "outbounds":[{"type":"direct","tag":"direct"}],
 "route":{"final":"direct","rules":[{"domain":["new.example"],"outbound":"direct"}]}}`

const nodeDNSFreshNewResolver = `{"log":{"level":"warn"},
 "dns":{"servers":[{"type":"udp","tag":"dns-sub-r2","server":"119.29.29.29"},{"type":"local","tag":"dns-direct"}],"rules":[]},
 "outbounds":[
  {"type":"trojan","tag":"node-1","server":"node.example","server_port":443,"domain_resolver":"dns-sub-r2"},
  {"type":"direct","tag":"direct"}
 ],
 "route":{"final":"direct","rules":[]}}`

// 停用订阅只让节点 DNS 退役:出站可在线换、route/dns 规则可热加载,旧解析器留在写回的配置里。
func TestSingBoxSwapAllowsRetiredNodeDNSAndHotRules(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, nodeDNSDeployed)
	fresh := configJSON(t, nodeDNSFreshRetired)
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
	if !res.OK {
		t.Fatalf("退役节点 DNS 不应阻止热应用: %+v", res)
	}
	if len(calls) != 2 || calls[0].path != "/openbox/runtime" || calls[1].path != "/openbox/outbounds" {
		t.Fatalf("应走 runtime 规则热换代: %+v", calls)
	}
	var body struct {
		Runtime *struct {
			RouteRules []map[string]any `json:"routeRules"`
			DNSRules   []map[string]any `json:"dnsRules"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(calls[1].body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Runtime == nil || len(body.Runtime.RouteRules) != 1 || len(body.Runtime.DNSRules) != 1 ||
		body.Runtime.RouteRules[0]["domain"].([]any)[0] != "new.example" ||
		body.Runtime.DNSRules[0]["domain"].([]any)[0] != "newdns.example" {
		t.Fatalf("规则热加载正文不对: %s", calls[1].body)
	}
	var next map[string]any
	if err := json.Unmarshal(written, &next); err != nil {
		t.Fatal(err)
	}
	text := string(written)
	if !strings.Contains(text, `"dns-sub-r1"`) {
		t.Fatalf("写回配置应保留已退役解析器供同进程复用: %s", text)
	}
	if !strings.Contains(text, "new.example") || !strings.Contains(text, "newdns.example") || strings.Contains(text, "old.example") {
		t.Fatalf("写回配置应包含新规则且移除旧规则: %s", text)
	}
	if sp, _ := next["dns"].(map[string]any)["servers"].([]any); len(sp) != 2 {
		t.Fatalf("部署态两块 DNS 服务器应保留: %v", sp)
	}
	if track.count() != 1 {
		t.Fatalf("热应用成功应记 nodes: %d", track.count())
	}
}

// 停用订阅后 nativeBypass 派生的 rule_set/旁路集合变化不挡规则热换代;写回保留部署态规则集和入站。
func TestSingBoxSwapRuntimeRulesWithDerivedRuleSetChange(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	deployed := `{"log":{"level":"warn"},
	 "inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-old"]}],
	 "dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
	 "outbounds":[{"type":"direct","tag":"direct"}],
	 "route":{"rules":[{"domain":["old.example"],"outbound":"direct"}],
	  "rule_set":[{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"},{"type":"local","tag":"old-only","format":"binary","path":"/x/old.srs"}]}}`
	writeFile(t, cfgPath, deployed)
	fresh := configJSON(t, `{"log":{"level":"warn"},
	 "inbounds":[{"type":"tun","tag":"tun-in","stack":"mixed","route_exclude_address_set":["obflip-byp-new","geoip-netflix"]}],
	 "dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
	 "outbounds":[{"type":"direct","tag":"direct"}],
	 "route":{"rules":[{"domain":["new.example"],"outbound":"direct"}],
	  "rule_set":[{"type":"local","tag":"keep","format":"binary","path":"/x/keep.srs"}]}}`)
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
	res := swap.Apply(context.Background(), &fakeTracker{}, nil)
	if !res.OK {
		t.Fatalf("派生 rule_set/旁路集合变化不应阻止热换代: %+v", res)
	}
	if len(calls) != 2 || calls[1].path != "/openbox/outbounds" {
		t.Fatalf("应走 runtime 规则热换代: %+v", calls)
	}
	text := string(written)
	if !strings.Contains(text, "new.example") || strings.Contains(text, "old.example") {
		t.Fatalf("规则应换成新的: %s", text)
	}
	if !strings.Contains(text, `"old-only"`) {
		t.Fatalf("写回应保留部署态 rule_set(内核运行中的定义): %s", text)
	}
	if !strings.Contains(text, "obflip-byp-old") {
		t.Fatalf("写回应保留部署态入站的旁路集合: %s", text)
	}
}

// 新增/更换解析器不在部署态配置里:配置级 guard 必须拦住,不写盘不调内核。
func TestSingBoxSwapBlocksNewNodeDNS(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeFile(t, cfgPath, nodeDNSDeployed)
	fresh := configJSON(t, nodeDNSFreshNewResolver)
	var calls []call
	wrote := false
	swap := &SingBoxSwap{
		ConfigFile: cfgPath,
		Build:      func(context.Context) (*singbox.Built, error) { return &singbox.Built{Config: fresh}, nil },
		Check:      func(context.Context, []byte) error { return nil },
		WriteConfig: func([]byte) error {
			wrote = true
			return nil
		},
		Controller: func() (string, string, error) { return "127.0.0.1:9095", "sec", nil },
		Do:         runtimeDoer(&calls, true),
	}
	track := &fakeTracker{}
	res := swap.Apply(context.Background(), track, nil)
	if res.OK || res.Reason != "dns-infrastructure" || res.Message != "新增或变更的节点专用 DNS 需要重启内核后生效" {
		t.Fatalf("新增解析器应被拦住: %+v", res)
	}
	if wrote || len(calls) != 0 || track.count() != 0 {
		t.Fatalf("被拦住不应写盘/调内核/记 nodes: wrote=%v calls=%d track=%d", wrote, len(calls), track.count())
	}
}
