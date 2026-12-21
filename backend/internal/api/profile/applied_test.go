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
