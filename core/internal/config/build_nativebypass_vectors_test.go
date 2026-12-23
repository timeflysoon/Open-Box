package config

import "testing"

// 自写测试向量:BuildDetailed 返回的 nativeBypass({enabled, sets, reason},自研多带,基线没有),
// 给后端 terminal-test 的 firstLayer 用。期望值人工推算,与同一份配置里 tun 入站实际写进去的旁路集合对照:
//   - auto_redirect 开着:旁路走热切换集合,名单是站点集里走直连的 geoip- 候选(此例 geoip-cn),与 route_exclude_address_set
//     里的 obflip-byp-geoip-cn 一一对应;入参 nativeBypass 此时不起作用,所以不影响结果;没有候选就是关、名单为空数组(入参没给 nativeBypass 时 reason 仍取旁路计划给的原因);
//   - 没开 auto_redirect、入参没给 nativeBypass:取旁路计划(默认兜底直连、站点集直连 → geoip-cn 整份进 route_exclude_address_set);
//     directBypass 关着或兜底走代理时没有可放行的集合 → 关,且 reason 非空(计划给的原因);
//   - 没开 auto_redirect、入参给了 nativeBypass 对象:enabled 真值且名单里有字符串项才算生效,非字符串项丢掉,reason 为空串;
//   - 结果键序固定 enabled / reason / sets(map 序列化按字母序),名单永远是数组、不是 null。

func TestBuildNativeBypass(t *testing.T) {
	cn := `{"id":"p1","name":"国内","default":"direct","rulesets":["geoip-cn"]}`
	rt := `,"routing":{"policies":[` + cn + `]}`
	cases := []struct{ name, profile, top, want string }{
		{"auto_redirect:取直连候选", `{"dns":{},"tun":{"autoRedirect":true}` + rt + `}`, ``, `{"enabled":true,"reason":"","sets":["geoip-cn"]}`},
		{"auto_redirect:入参 nativeBypass 不起作用", `{"dns":{},"tun":{"autoRedirect":true}` + rt + `}`, `,"nativeBypass":{"enabled":true,"sets":["geoip-private"]}`, `{"enabled":true,"reason":"","sets":["geoip-cn"]}`},
		{"auto_redirect:没有候选", `{"dns":{},"tun":{"autoRedirect":true}}`, ``, `{"enabled":false,"reason":"走直连的目标分流里没有 geoip 规则集,入口没有可用的 IP 集合","sets":[]}`},
		{"无 auto_redirect:取计划", `{"dns":{}` + rt + `}`, ``, `{"enabled":true,"reason":"","sets":["geoip-cn"]}`},
		{"入参对象:生效", `{"dns":{}}`, `,"nativeBypass":{"enabled":true,"sets":["geoip-cn","geoip-us"]}`, `{"enabled":true,"reason":"","sets":["geoip-cn","geoip-us"]}`},
		{"入参对象:非字符串项丢掉", `{"dns":{}}`, `,"nativeBypass":{"enabled":true,"sets":["geoip-cn",5,null]}`, `{"enabled":true,"reason":"","sets":["geoip-cn"]}`},
		{"入参对象:enabled 假", `{"dns":{}}`, `,"nativeBypass":{"enabled":false,"sets":["geoip-cn"]}`, `{"enabled":false,"reason":"","sets":[]}`},
		{"入参对象:名单空", `{"dns":{}}`, `,"nativeBypass":{"enabled":true,"sets":[]}`, `{"enabled":false,"reason":"","sets":[]}`},
	}
	for _, c := range cases {
		res := tl(t, c.profile, c.top)
		if got := bhJSON(t, res["nativeBypass"]); got != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.name, got, c.want)
		}
	}
}

// 没有生效的旁路时 reason 必须有内容(计划给的原因),sets 是空数组;原因文字本身由 bypass 的自写向量覆盖,这里只钉「非空」。
func TestBuildNativeBypassOffHasReason(t *testing.T) {
	cn := `{"id":"p1","name":"国内","default":"direct","rulesets":["geoip-cn"]}`
	for name, p := range map[string]string{
		"directBypass 关": `{"dns":{},"directBypass":false,"routing":{"policies":[` + cn + `]}}`,
		"兜底走代理":          `{"dns":{},"routing":{"policies":[` + cn + `],"fallbackDefault":"S"}}`,
		"没有站点集":          `{"dns":{}}`,
	} {
		res := tl(t, p, "")
		nb := res["nativeBypass"].(map[string]any)
		if nb["enabled"] != false {
			t.Errorf("%s: enabled=%v", name, nb["enabled"])
		}
		if got := bhJSON(t, nb["sets"]); got != `[]` {
			t.Errorf("%s: sets=%s", name, got)
		}
		if r, _ := nb["reason"].(string); r == "" {
			t.Errorf("%s: reason 为空", name)
		}
	}
}

// nativeBypass 与 tun 入站里实际写的旁路集合必须一致(没开 auto_redirect 时整份集合原样出现在 route_exclude_address_set)。
func TestBuildNativeBypassMatchesTun(t *testing.T) {
	cn := `{"id":"p1","name":"国内","default":"direct","rulesets":["geoip-cn"]}`
	res := tl(t, `{"dns":{},"routing":{"policies":[`+cn+`]}}`, "")
	nb := res["nativeBypass"].(map[string]any)
	if got, want := bhJSON(t, nb["sets"]), bhJSON(t, tunOf(t, res)["route_exclude_address_set"]); got != want {
		t.Errorf("nativeBypass.sets=%s 与 tun route_exclude_address_set=%s 不一致", got, want)
	}
}

// nativeBypassPlan:同一次生成里把「计划」本身也交出去(后端据此解码集合、扣掉 FakeIP 池与前面规则重叠的段)。
// 上游 Node 端 system/native-bypass.mjs 拿的就是这一份;不交出去,后端只能自己再算一遍,两份口径迟早走岔。
func TestBuildNativeBypassPlanExported(t *testing.T) {
	cn := `{"id":"p1","name":"国内","default":"direct","rulesets":["geoip-cn"]}`
	res := tl(t, `{"dns":{"fakeIpForProxy":true},"routing":{"policies":[`+cn+`]}}`, "")
	plan, ok := res["nativeBypassPlan"].(map[string]any)
	if !ok {
		t.Fatalf("没有 nativeBypassPlan: %v", res["nativeBypassPlan"])
	}
	if plan["enabled"] != true {
		t.Errorf("enabled=%v", plan["enabled"])
	}
	if got := bhJSON(t, plan["sets"]); got != `["geoip-cn"]` {
		t.Errorf("sets=%s", got)
	}
	// FakeIP 开着 → 计划允许「走代理的域名按占位地址算」
	if plan["fakeIp"] != true {
		t.Errorf("fakeIp=%v", plan["fakeIp"])
	}
	// 入参给了 nativeBypass 时计划照给(入参只覆盖 tun 里用的那份结论,不影响计划本身)
	res2 := tl(t, `{"dns":{}}`, `,"nativeBypass":{"enabled":true,"sets":["geoip-us"]}`)
	if p2, ok := res2["nativeBypassPlan"].(map[string]any); !ok || p2["enabled"] != false {
		t.Errorf("没有入参对应的站点集时计划应当是关的: %v", res2["nativeBypassPlan"])
	}
}

// fakeIpPools:此刻真正会发出去的占位池,与上游 writeEntry 的 fakeIpCidrs 同一口径
// (没开 FakeIP 为空;v6 只在 IPv6 分层是 node 时才有)。v4 可被档案 dns.fakeIpRange 改。
// 后端扣旁路集合时用它们;写死成上游的 198.19.0.0/16 在改过池的设备上等于没扣,
// 多扣一段没人用得到的 v6 池则是让入口 nft 与上游对不上。
func TestBuildFakeIPPoolsFollowProfile(t *testing.T) {
	cases := []struct{ profile, want string }{
		{`{"dns":{}}`, `[]`}, // 没开 FakeIP:不会有占位地址,池是空的
		{`{"dns":{"fakeIpForProxy":true}}`, `["198.19.0.0/16"]`},
		{`{"dns":{"fakeIpForProxy":true},"ipv6":true}`, `["198.19.0.0/16","2001:2::/49"]`},
		{`{"dns":{"fakeIpForProxy":true},"ipv6":true,"ipv6Proxy":"ipv4"}`, `["198.19.0.0/16"]`},
		{`{"dns":{"fakeIpForProxy":true,"fakeIpRange":"198.20.0.0/16"},"ipv6":true}`, `["198.20.0.0/16","2001:2::/49"]`},
		{`{"dns":{"fakeIpForProxy":true,"split":false}}`, `[]`},
	}
	for _, c := range cases {
		res := tl(t, c.profile, "")
		if got := bhJSON(t, res["fakeIpPools"]); got != c.want {
			t.Errorf("%s → %s,想要 %s", c.profile, got, c.want)
		}
	}
}
