package profile

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/profile"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func newAppliedHandler(t *testing.T, pending PendingFunc, apply ApplyFunc) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mux := http.NewServeMux()
	Register(mux, Deps{Profile: profile.New(st, nil, nil), Apply: apply, Pending: pending})
	return mux
}

// sameJSON:两段 JSON 语义相等(键序、空格不算)。
func sameJSON(t *testing.T, got any, want string) bool {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(a, b)
}

// 511 实测(.5):PUT 改 dns.mode → applied{changed:0, ok:false, message:"DNS 接管方式变化需要重新部署",
// reason:"dns-infrastructure", pendingRestart:{details:["dns_mode"], pending:true, reasons:["dns"]}},
// 不做在线热更新。
func TestPutAppliedInfraRefused(t *testing.T) {
	applyCalled := false
	h := newAppliedHandler(t,
		func(context.Context) (bool, []string, []string) {
			return true, []string{"dns"}, []string{"dns_mode"}
		},
		func(context.Context) ApplyResult {
			applyCalled = true
			return ApplyResult{OK: true}
		},
	)
	code, body := call(h, "PUT", "/api/openbox/profile", `{"dns":{"mode":"hijack"}}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	if applyCalled {
		t.Fatal("基础设施类改动(dns_mode)不该跑在线热更新")
	}
	want := `{"changed":0,"ok":false,"message":"DNS 接管方式变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_mode"]}}`
	if !sameJSON(t, body["applied"], want) {
		t.Fatalf("applied = %v\n想要     %s", body["applied"], want)
	}
}

// 非基础设施类(分流)的待重启照常跑在线热更新;热更新完成后按新的待重启状态回 applied。
func TestPutAppliedRunsHotApplyForNonInfra(t *testing.T) {
	pendingCalls, applyCalls := 0, 0
	h := newAppliedHandler(t,
		func(context.Context) (bool, []string, []string) {
			pendingCalls++
			if pendingCalls == 1 {
				return true, []string{"route"}, []string{"routing_policies"}
			}
			return false, []string{}, []string{}
		},
		func(context.Context) ApplyResult {
			applyCalls++
			return ApplyResult{OK: true, Changed: 1}
		},
	)
	code, body := call(h, "PUT", "/api/openbox/profile", `{"routing":{"custom":{"enabled":false}}}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	if applyCalls != 1 {
		t.Fatalf("应跑一轮在线热更新,实际 %d", applyCalls)
	}
	want := `{"changed":1,"ok":true,"pendingRestart":{"pending":false,"reasons":[]}}`
	if !sameJSON(t, body["applied"], want) {
		t.Fatalf("applied = %v\n想要 %s", body["applied"], want)
	}
}

// 511:只改被忽略的键(updates)或空补丁时,响应里不带 applied。
func TestPutNoAppliedForIgnoredOrEmptyPatch(t *testing.T) {
	h := newAppliedHandler(t,
		func(context.Context) (bool, []string, []string) { return true, []string{"dns"}, []string{"dns_mode"} },
		func(context.Context) ApplyResult { t.Fatal("不该跑在线热更新"); return ApplyResult{} },
	)
	for _, body := range []string{`{"updates":{"openbox":{"auto":false}}}`, `{}`} {
		code, resp := call(h, "PUT", "/api/openbox/profile", body)
		if code != 200 {
			t.Fatalf("%s: %d %v", body, code, resp)
		}
		if _, has := resp["applied"]; has {
			t.Fatalf("%s: 不该带 applied: %v", body, resp["applied"])
		}
	}
}

// 没有接判断依赖(单测 / 未装配)时不带 applied —— 与改之前一致。
func TestPutAppliedAbsentWithoutDeps(t *testing.T) {
	h := newHandler(t, nil)
	code, body := call(h, "PUT", "/api/openbox/profile", `{"dns":{"mode":"hijack"}}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	if _, has := body["applied"]; has {
		t.Fatalf("没接依赖不该带 applied: %v", body["applied"])
	}
}

// 511 实测(.5):mihomo 下链式代理上游无效 / 成环时,在线热更新回 generate 失败,
// pendingRestart 只报 reasons:["system"]、details:["chain_proxies"],不报 nodes。
func TestPutAppliedChainInvalidMihomoRefused(t *testing.T) {
	pendingCalls := 0
	h := newAppliedHandler(t,
		func(context.Context) (bool, []string, []string) {
			pendingCalls++
			if pendingCalls == 1 {
				return false, []string{}, []string{}
			}
			return true, []string{"nodes"}, []string{"chain_proxies"}
		},
		func(context.Context) ApplyResult {
			return ApplyResult{OK: false, Reason: "generate", Message: "有链式代理的上游无效或存在循环，无法切换到 mihomo", ChainInvalid: true}
		},
	)
	code, body := call(h, "PUT", "/api/openbox/profile", `{"chainProxies":[{"id":"c1","enabled":true,"name":"cycA","link":"trojan://pw@example.com:443","upstream":"cycB"}]}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	want := `{"changed":0,"ok":false,"message":"有链式代理的上游无效或存在循环，无法切换到 mihomo","reason":"generate","pendingRestart":{"pending":true,"reasons":["system"],"details":["chain_proxies"]}}`
	if !sameJSON(t, body["applied"], want) {
		t.Fatalf("applied = %v\n想要     %s", body["applied"], want)
	}
}

func newAppliedHandlerWithChain(t *testing.T, pending PendingFunc, apply ApplyFunc, chainInvalid func(context.Context) bool) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mux := http.NewServeMux()
	Register(mux, Deps{Profile: profile.New(st, nil, nil), Apply: apply, Pending: pending, ChainInvalid: chainInvalid})
	return mux
}

// 511 实测(.5):基础设施类与链式代理一起保存时的组合口径。
func TestPutAppliedInfraChainCombos(t *testing.T) {
	cases := []struct {
		name    string
		reasons []string
		details []string
		invalid bool
		apply   bool
		want    string
	}{
		{
			"dns.mode+合法链", []string{"dns"}, []string{"dns_mode", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"DNS 接管方式变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_mode","chain_proxies"]}}`,
		},
		{
			"dns.mode+坏链(dns 压过 generate)", []string{"dns"}, []string{"dns_mode", "chain_proxies"}, true, false,
			`{"changed":0,"ok":false,"message":"DNS 接管方式变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_mode","chain_proxies"]}}`,
		},
		{
			"fakeIpForProxy+坏链(generate 压过 DNS 基础)", []string{"dns"}, []string{"dns_fakeip", "chain_proxies"}, true, false,
			`{"changed":0,"ok":false,"message":"有链式代理的上游无效或存在循环，无法切换到 mihomo","reason":"generate","pendingRestart":{"pending":true,"reasons":["system"],"details":["dns_fakeip","chain_proxies"]}}`,
		},
		{
			"fakeIpForProxy+合法链(DNS 基础)", []string{"dns"}, []string{"dns_fakeip", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"DNS 监听或基础设置变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_fakeip","chain_proxies"]}}`,
		},
		{
			"tun.mtu+合法链", []string{"system"}, []string{"tun_settings", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"TUN、监听或系统入口变化需要重新部署","reason":"entry-infrastructure","pendingRestart":{"pending":true,"reasons":["system"],"details":["tun_settings","chain_proxies"]}}`,
		},
		{
			"tun.mtu+坏链(generate 压过入口)", []string{"system"}, []string{"tun_settings", "chain_proxies"}, true, false,
			`{"changed":0,"ok":false,"message":"有链式代理的上游无效或存在循环，无法切换到 mihomo","reason":"generate","pendingRestart":{"pending":true,"reasons":["system"],"details":["tun_settings","chain_proxies"]}}`,
		},
		{
			"dns.proxy+合法链(热更新放行)", []string{"dns"}, []string{"dns_upstreams", "chain_proxies"}, false, true,
			`{"changed":2,"ok":true,"pendingRestart":{"pending":false,"reasons":[]}}`,
		},
		{
			"dns.mode+tun+坏链(只报 dns)", []string{"dns", "system"}, []string{"dns_mode", "tun_settings", "chain_proxies"}, true, false,
			`{"changed":0,"ok":false,"message":"DNS 接管方式变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_mode","tun_settings","chain_proxies"]}}`,
		},
		{
			"dns.mode+servers+坏链(只报 dns)", []string{"dns", "inbounds"}, []string{"dns_mode", "shared_servers", "chain_proxies"}, true, false,
			`{"changed":0,"ok":false,"message":"DNS 接管方式变化需要重新部署","reason":"dns-infrastructure","pendingRestart":{"pending":true,"reasons":["dns"],"details":["dns_mode","shared_servers","chain_proxies"]}}`,
		},
		{
			"tun+servers+合法链(inbounds 压过 system)", []string{"system", "inbounds"}, []string{"tun_settings", "shared_servers", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"TUN、监听或系统入口变化需要重新部署","reason":"entry-infrastructure","pendingRestart":{"pending":true,"reasons":["inbounds"],"details":["tun_settings","shared_servers","chain_proxies"]}}`,
		},
		{
			"tun+dns_fakeip+合法链(入口压过 DNS 基础)", []string{"dns", "system"}, []string{"dns_fakeip", "tun_settings", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"TUN、监听或系统入口变化需要重新部署","reason":"entry-infrastructure","pendingRestart":{"pending":true,"reasons":["system"],"details":["dns_fakeip","tun_settings","chain_proxies"]}}`,
		},
		{
			"bypassPorts+servers+合法链(reasons 只报 inbounds)", []string{"system", "inbounds"}, []string{"bypass_ports", "shared_servers", "chain_proxies"}, false, false,
			`{"changed":0,"ok":false,"message":"TUN、监听或系统入口变化需要重新部署","reason":"entry-infrastructure","pendingRestart":{"pending":true,"reasons":["inbounds"],"details":["bypass_ports","shared_servers","chain_proxies"]}}`,
		},
	}
	for _, c := range cases {
		applyCalls := 0
		pendingCalls := 0
		h := newAppliedHandlerWithChain(t,
			func(context.Context) (bool, []string, []string) {
				pendingCalls++
				if c.apply && pendingCalls > 1 {
					return false, []string{}, []string{}
				}
				return true, c.reasons, c.details
			},
			func(context.Context) ApplyResult {
				applyCalls++
				return ApplyResult{OK: true, Changed: 2}
			},
			func(context.Context) bool { return c.invalid },
		)
		code, body := call(h, "PUT", "/api/openbox/profile", `{"chainProxies":[]}`)
		if code != 200 {
			t.Fatalf("%s: %d %v", c.name, code, body)
		}
		if !sameJSON(t, body["applied"], c.want) {
			t.Errorf("%s: applied = %v\n想要 %s", c.name, body["applied"], c.want)
		}
		if (applyCalls > 0) != c.apply {
			t.Errorf("%s: applyCalls=%d want called=%v", c.name, applyCalls, c.apply)
		}
	}
}
