package profile

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// j 把 JSON 文本解成 map,便于写用例。
func j(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("用例 JSON 无效: %v\n%s", err, s)
	}
	return m
}

func TestMerge(t *testing.T) {
	base := j(t, `{"a":1,"o":{"x":1,"y":2,"deep":{"k":1}},"arr":[1,2,3],"gone":true}`)
	patch := j(t, `{"o":{"y":9,"deep":{"z":2}},"arr":[7],"gone":null,"new":"v"}`)
	baseCopy, patchCopy := Clone(base), Clone(patch)

	got := Merge(base, patch)
	want := j(t, `{"a":1,"o":{"x":1,"y":9,"deep":{"k":1,"z":2}},"arr":[7],"new":"v"}`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("合并结果不对\n得到 %v\n期望 %v", got, want)
	}
	if !reflect.DeepEqual(base, baseCopy) || !reflect.DeepEqual(patch, patchCopy) {
		t.Fatal("Merge 不应改动入参")
	}
	// 结果与入参不共享底层数据
	got["o"].(map[string]any)["x"] = 100.0
	if base["o"].(map[string]any)["x"] != 1.0 {
		t.Fatal("结果和 base 共享了 map")
	}
}

func TestDefaultPassesCheck(t *testing.T) {
	for _, region := range []string{RegionCN, RegionIntl} {
		p := Default()
		p["dns"] = DefaultDNS(region)
		if err := Check(p); err != nil {
			t.Fatalf("默认档案(%s)没通过校验: %v", region, err)
		}
	}
}

// 默认分流必须与上游随包的 panel/server/defaults/profile-defaults.json 一致:
// 全新安装的「目标分流」页签因此有 13 张卡(12 个站点集 + 兜底「其他」),
// 加上固定置顶的「前置自定义分流」是 14 张;代理页「策略」页签是 13 个(12 + 前置)。
func TestDefaultRoutingMatchesUpstreamSeed(t *testing.T) {
	r := DefaultRouting()
	seed, err := seedRouting()
	if err != nil {
		t.Fatal(err)
	}
	ps, _ := r["policies"].([]any)
	sp, _ := seed["policies"].([]any)
	if len(ps) != len(sp) || len(ps) != 12 {
		t.Fatalf("默认站点集应为 12 个(与上游种子一致),得到 %d", len(ps))
	}
	wantNames := []string{"Speed", "AI", "Youtube", "TikTok", "Netflix", "Github",
		"Google", "Microsoft", "Apple", "Games", "国外", "国内"}
	for i, e := range ps {
		got := e.(map[string]any)
		want := sp[i].(map[string]any)
		if got["name"] != wantNames[i] {
			t.Fatalf("第 %d 个站点集名字 = %v,期望 %v(Speed 必须排最前,否则 speedtest.net 会被「国外」先接走)", i, got["name"], wantNames[i])
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("站点集 %v 与上游种子不一致:\n got=%v\nwant=%v", wantNames[i], got, want)
		}
	}
	for k, want := range map[string]any{
		"fallbackName": "其他", "fallbackIcon": "globe:generic", "fallbackDefault": "direct",
	} {
		if r[k] != want {
			t.Fatalf("routing.%s = %v,期望 %v", k, r[k], want)
		}
	}
	// 种子里那些改版前的老字段不该出现在默认值里(上游读档案时会把它们迁移删掉)。
	for _, k := range []string{"regions", "regionId", "regionMode", "proxyTag", "outboundOptions", "adBlock", "adRuleset"} {
		if _, has := r[k]; has {
			t.Fatalf("默认分流不该带老字段 %s: %v", k, r)
		}
	}
}

// 默认测速地址与上游 engine/test-url.mjs 一致:HTTP,协议原样保留。
func TestDefaultTestURLsAreHTTP(t *testing.T) {
	if DefaultTestURL != "http://www.gstatic.com/generate_204" {
		t.Fatalf("DefaultTestURL = %q", DefaultTestURL)
	}
	if DefaultDirectTestURL != "http://connectivitycheck.platform.hicloud.com/generate_204" {
		t.Fatalf("DefaultDirectTestURL = %q", DefaultDirectTestURL)
	}
	p := Default()
	if p["testUrl"] != DefaultTestURL || p["directTestUrl"] != DefaultDirectTestURL {
		t.Fatalf("档案默认测速地址 = %v / %v", p["testUrl"], p["directTestUrl"])
	}
	if m := p["traffic"].(map[string]any)["keepMonths"]; m != float64(3) {
		t.Fatalf("traffic.keepMonths 默认应为 3(上游),得到 %v", m)
	}
	if v := p["dns"].(map[string]any)["fakeIpForProxy"]; v != true {
		t.Fatalf("dns.fakeIpForProxy 默认应为 true(上游 2026-09-24 起),得到 %v", v)
	}
}

func TestDefaultDNSByRegion(t *testing.T) {
	cn, intl := DefaultDNS(RegionCN), DefaultDNS(RegionIntl)
	if cn["proxy"] != "1.1.1.1" || cn["proxyProtocol"] != "tcp" {
		t.Errorf("cn 代理上游应是 TCP 1.1.1.1: %v %v", cn["proxy"], cn["proxyProtocol"])
	}
	if intl["proxy"] != WAN || intl["proxyProtocol"] != "udp" {
		t.Errorf("intl 代理上游应是 wan/udp: %v %v", intl["proxy"], intl["proxyProtocol"])
	}
	for _, d := range []map[string]any{cn, intl} {
		if d["direct"] != WAN || d["directProtocol"] != "udp" {
			t.Errorf("直连上游应是 wan/udp: %v", d)
		}
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name    string
		patch   string
		wantErr string // 空 = 应通过
	}{
		{"ipv6 类型错", `{"ipv6":"yes"}`, "ipv6"},
		{"ipv6Proxy 非法", `{"ipv6Proxy":"x"}`, "ipv6Proxy"},
		{"ipv6Proxy bypass 合法", `{"ipv6Proxy":"bypass"}`, ""},
		{"端口模式非法", `{"bypassPortsMode":"x"}`, "bypassPortsMode"},
		{"端口写法合法", `{"bypassPorts":"21114-21119, 2233"}`, ""},
		{"端口中文逗号按上游口径不合法", `{"bypassPorts":"80，443"}`, "bypassPorts"},
		{"端口空格分隔合法", `{"bypassPorts":"80 443"}`, ""},
		{"端口越界", `{"bypassPorts":"70000"}`, "bypassPorts"},
		{"端口范围反了", `{"bypassPorts":"200-100"}`, "must be empty or ports"},
		{"端口含字母", `{"bypassPortsWhitelist":"80,abc"}`, "bypassPortsWhitelist"},
		{"端口为 0", `{"bypassPorts":"0"}`, "bypassPorts"},
		{"Mihomo 额外嗅探端口合法", `{"mihomoTlsSniffPorts":"8443, 9443-9450"}`, ""},
		{"Mihomo 额外嗅探端口为空合法", `{"mihomoTlsSniffPorts":""}`, ""},
		{"Mihomo 额外嗅探端口越界", `{"mihomoTlsSniffPorts":"70000"}`, "mihomoTlsSniffPorts"},
		{"Mihomo 额外嗅探端口范围反了", `{"mihomoTlsSniffPorts":"9450-9443"}`, "must be empty or ports"},
		{"Mihomo 额外嗅探端口类型错", `{"mihomoTlsSniffPorts":8443}`, "mihomoTlsSniffPorts"},
		{"端口过长", `{"bypassPorts":"` + strings.Repeat("1,", 300) + `"}`, "must be empty or ports"},
		{"测速地址非 http", `{"testUrl":"ftp://a.b"}`, "testUrl"},
		{"测速地址无主机", `{"testUrl":"http://"}`, "testUrl"},
		{"测速地址为空合法", `{"directTestUrl":""}`, ""},
		{"状态码合法", `{"testExpectedStatus":"200-399/204"}`, ""},
		{"状态码星号合法", `{"testExpectedStatus":"*"}`, ""},
		{"状态码非法", `{"testExpectedStatus":"abc"}`, "testExpectedStatus"},
		{"状态码范围反", `{"testExpectedStatus":"399-200"}`, "must be status codes"},
		{"tun.stack 非法", `{"tun":{"stack":"x"}}`, "tun.stack"},
		{"tun.mtu 过小", `{"tun":{"mtu":100}}`, "tun.mtu"},
		{"tun.mtu 为 0 合法", `{"tun":{"mtu":0}}`, ""},
		{"tun.mtu 小数", `{"tun":{"mtu":1500.5}}`, "must be an integer"},
		{"tun.tcpMss 过小", `{"tun":{"tcpMss":100}}`, "tun.tcpMss"},
		{"tun 不是对象", `{"tun":5}`, "tun must be an object"},
		{"dns.mode 非法", `{"dns":{"mode":"x"}}`, "dns.mode"},
		{"dns.region 非法", `{"dns":{"region":"us"}}`, "dns.region"},
		{"上游填域名", `{"dns":{"direct":"dns.example.com"}}`, "IP"},
		{"上游填 IPv6 合法", `{"dns":{"proxy":"2606:4700:4700::1111"}}`, ""},
		{"上游协议非法", `{"dns":{"directProtocol":"quic"}}`, "directProtocol"},
		{"上游端口 0", `{"dns":{"proxyPort":0}}`, "proxyPort"},
		{"备用上游 4 个", `{"dns":{"directExtras":[{"server":"1.1.1.1"},{"server":"1.0.0.1"},{"server":"8.8.8.8"},{"server":"8.8.4.4"}]}}`, "at most 3 upstreams"},
		{"备用上游缺 server", `{"dns":{"directExtras":[{"port":53}]}}`, "must match the DNS protocol"},
		{"备用上游合法", `{"dns":{"proxyExtras":[{"server":"8.8.8.8","protocol":"tcp","port":53}]}}`, ""},
		{"备用上游端口越界", `{"dns":{"proxyExtras":[{"server":"8.8.8.8","port":70000}]}}`, "port"},
		{"更新通道 511 不校验（按原样放行）", `{"updates":{"openbox":{"channel":"x"}}}`, ""},
		{"更新时刻越界", `{"updates":{"openbox":{"hour":24}}}`, "hour"},
		{"更新天数为 0", `{"updates":{"openbox":{"days":0}}}`, "days"},
		{"域名上游整份合法", `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"id":"du-1","enabled":true,"matchType":"domain","domains":["a.example"],"protocol":"udp","server":"8.8.8.8"}]}}}`, ""},
		{"域名上游后缀形态合法", `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"matchType":"domainSuffix","domains":["*.corp.example","other.example"],"server":"9.9.9.9","port":5353}]}}}`, ""},
		{"域名上游 DoT 域名合法", `{"dns":{"domainUpstreams":{"enabled":true,"rules":[{"matchType":"domain","domains":["a.example"],"protocol":"tls","server":"dns.google"}]}}}`, ""},
		{"域名上游停用也校验", `{"dns":{"domainUpstreams":{"enabled":false,"rules":[]}}}`, ""},
		{"域名上游 enabled 类型错", `{"dns":{"domainUpstreams":{"enabled":"yes"}}}`, "domainUpstreams.enabled"},
		{"域名上游不是对象", `{"dns":{"domainUpstreams":[]}}`, "domainUpstreams 必须为对象"},
		{"域名上游 rules 不是数组", `{"dns":{"domainUpstreams":{"rules":{}}}}`, "rules 必须为数组"},
		{"域名上游 matchType 非法", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"suffix","domains":["a.example"],"server":"8.8.8.8"}]}}}`, "matchType"},
		{"域名上游缺 server", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":["a.example"]}]}}}`, "不能为空"},
		{"域名上游 server 是 wan", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":["a.example"],"server":"wan"}]}}}`, "不能使用 wan"},
		{"域名上游 udp 填域名", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":["a.example"],"server":"dns.google"}]}}}`, "上游 DNS 地址无效"},
		{"域名上游域名空", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":[],"server":"8.8.8.8"}]}}}`, "必须为非空数组"},
		{"域名上游域名带星", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":["a.*.example"],"server":"8.8.8.8"}]}}}`, "域名格式无效"},
		{"域名上游域名类型错 511 接受", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":[1],"server":"8.8.8.8"}]}}}`, ""},
		{"域名上游规则不是对象", `{"dns":{"domainUpstreams":{"rules":["x"]}}}`, "必须为对象"},
		{"域名上游端口越界", `{"dns":{"domainUpstreams":{"rules":[{"matchType":"domain","domains":["a.example"],"server":"8.8.8.8","port":70000}]}}}`, "port"},
		{"监听 53 端口 开启合法", `{"dns":{"listen53":true}}`, ""},
		{"监听 53 端口 关闭合法", `{"dns":{"listen53":false}}`, ""},
		{"监听 53 端口 类型错", `{"dns":{"listen53":"yes"}}`, "dns.listen53"},
		{"FakeIP 网段留空合法", `{"dns":{"fakeIpRange":""}}`, ""},
		{"FakeIP 网段合法 /16", `{"dns":{"fakeIpRange":"198.20.0.0/16"}}`, ""},
		{"FakeIP 网段合法 /15", `{"dns":{"fakeIpRange":"198.18.0.0/15"}}`, ""},
		{"FakeIP 网段合法 /24", `{"dns":{"fakeIpRange":"192.168.77.0/24"}}`, ""},
		{"FakeIP 网段首尾空白合法", `{"dns":{"fakeIpRange":" 198.20.0.0/16 "}}`, ""},
		{"FakeIP 网段掩码太宽", `{"dns":{"fakeIpRange":"198.18.0.0/14"}}`, "fakeIpRange"},
		{"FakeIP 网段掩码太窄", `{"dns":{"fakeIpRange":"198.20.0.0/25"}}`, "fakeIpRange"},
		{"FakeIP 网段没写掩码", `{"dns":{"fakeIpRange":"198.20.0.0"}}`, "fakeIpRange"},
		{"FakeIP 网段是 IPv6", `{"dns":{"fakeIpRange":"fd00::/16"}}`, "fakeIpRange"},
		{"FakeIP 网段写法错", `{"dns":{"fakeIpRange":"abc"}}`, "fakeIpRange"},
		{"FakeIP 网段类型错", `{"dns":{"fakeIpRange":16}}`, "fakeIpRange"},
		{"不进 FakeIP 整份合法", `{"dns":{"fakeIpFilter":{"enabled":true,"entries":["# 注释","DOMAIN-SUFFIX,example.com,real-ip","","DOMAIN-REGEX,^a{2,3}\\.x$,real-ip","RULE-SET,geosite-cn,fake-ip"]}}}`, ""},
		{"不进 FakeIP 关闭也校验", `{"dns":{"fakeIpFilter":{"enabled":false,"entries":["DOMAIN,a.com,nope"]}}}`, "第 1 行"},
		{"不进 FakeIP 默认空合法", `{"dns":{"fakeIpFilter":{"enabled":false,"entries":[]}}}`, ""},
		{"不进 FakeIP 不是对象", `{"dns":{"fakeIpFilter":[]}}`, "fakeIpFilter 必须是对象"},
		{"不进 FakeIP enabled 类型错", `{"dns":{"fakeIpFilter":{"enabled":"yes"}}}`, "fakeIpFilter.enabled"},
		{"不进 FakeIP entries 不是数组", `{"dns":{"fakeIpFilter":{"entries":"DOMAIN,a.com,real-ip"}}}`, "entries 必须是数组"},
		{"不进 FakeIP entries 含非字符串", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN,a.com,real-ip",5]}}}`, "第 2 行必须是字符串"},
		{"不进 FakeIP 缺动作", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN,a.com"]}}}`, "格式应为"},
		{"不进 FakeIP 动作非法", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN,a.com,block"]}}}`, "动作只能是"},
		{"不进 FakeIP 不许写 MATCH", `{"dns":{"fakeIpFilter":{"entries":["MATCH,x,real-ip"]}}}`, "MATCH"},
		{"不进 FakeIP 通配类型非法形态", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN-WILDCARD,***,real-ip"]}}}`, "通配符"},
		{"不进 FakeIP 不许 IP 类", `{"dns":{"fakeIpFilter":{"entries":["IP-CIDR,1.1.1.0/24,real-ip"]}}}`, "IP 类"},
		{"不进 FakeIP 正则编不过", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN-REGEX,(x,real-ip"]}}}`, "无法编译"},
		{"不进 FakeIP 报错带行号", `{"dns":{"fakeIpFilter":{"entries":["DOMAIN,a.com,real-ip","# c","DOMAIN,b.com,zzz"]}}}`, "第 3 行"},
		{"不进 FakeIP 超过 500 行", `{"dns":{"fakeIpFilter":{"entries":[` + strings.TrimSuffix(strings.Repeat(`"# x",`, 501), ",") + `]}}}`, "最多 500 行"},
		{"不进 FakeIP 恰好 500 行合法", `{"dns":{"fakeIpFilter":{"entries":[` + strings.TrimSuffix(strings.Repeat(`"# x",`, 500), ",") + `]}}}`, ""},
		{"未知字段放行", `{"someFutureKey":{"a":1},"another":[1,2]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Check(Merge(Default(), j(t, c.patch)))
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("应通过,却报错: %v", err)
			case c.wantErr != "" && err == nil:
				t.Fatalf("应报错(含 %q),却通过了", c.wantErr)
			case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
				t.Fatalf("错误信息 %q 不含 %q", err.Error(), c.wantErr)
			}
		})
	}
}

func TestCheckKeepMonths(t *testing.T) {
	for _, in := range []float64{12, 36} {
		p := Default()
		p["traffic"] = map[string]any{"keepMonths": in}
		if err := Check(p); err != nil {
			t.Fatal(err)
		}
		if got := p["traffic"].(map[string]any)["keepMonths"]; got != in {
			t.Errorf("keepMonths %v → %v", in, got)
		}
	}
	for _, in := range []float64{0, -5, 37, 99} {
		p := Default()
		p["traffic"] = map[string]any{"keepMonths": in}
		if err := Check(p); err == nil || !strings.Contains(err.Error(), "traffic.keepMonths must be an integer 1-36") {
			t.Errorf("keepMonths %v 应报 1-36,得到 %v", in, err)
		}
	}
}

// fakeCore 记录调用次数,迁移时把 regions 翻成固定的站点集。
type fakeCore struct {
	migrateCalls atomic.Int32
	migrateErr   error
}

func (f *fakeCore) MigrateRouting(_ context.Context, r map[string]any) (map[string]any, bool, error) {
	f.migrateCalls.Add(1)
	if f.migrateErr != nil {
		return nil, false, f.migrateErr
	}
	return map[string]any{"policies": []any{map[string]any{"id": "legacy-1", "name": "迁移来的"}}, "fallbackName": "其他"}, true, nil
}

func (f *fakeCore) NormalizeGroups(_ context.Context, g []any) ([]any, error) {
	out := []any{map[string]any{"id": "builtin-direct"}}
	out = append(out, g...)
	return append(out, map[string]any{"id": "builtin-block"}), nil
}

func newSvc(t *testing.T, c Core) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 测试结束关掉共享连接:Windows 上不关会让 t.TempDir 清理撞上文件占用
	t.Cleanup(func() { _ = st.Close() })
	return New(st, c, nil), st
}

func TestGetFreshIsDefault(t *testing.T) {
	svc, st := newSvc(t, nil)
	got, err := svc.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("全新档案应等于默认值\n%v", got)
	}
	// 读取不落盘
	if ok, _ := st.Load(storeName, &map[string]any{}); ok {
		t.Fatal("GET 不应该写文件")
	}
}

// Get 的缓存必须返回深拷贝:调用方改了返回值不能污染缓存;profile 写入后缓存要立刻失效。
func TestGetCacheClonesAndInvalidates(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	a, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Get(ctx)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("两次 Get 不一致: %v", err)
	}
	a["testUrl"] = "https://changed.example/204"
	c, err := svc.Get(ctx)
	if err != nil || c["testUrl"] == "https://changed.example/204" {
		t.Fatalf("Get 返回值被缓存共享了: %v %v", c["testUrl"], err)
	}
	want := "https://example.invalid/204"
	if err := st.Save(storeName, map[string]any{"testUrl": want}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Get(ctx)
	if err != nil || d["testUrl"] != want {
		t.Fatalf("profile 写入后缓存未失效: got=%v want=%v err=%v", d["testUrl"], want, err)
	}
}

// TestBusinessPreferenceIsDropped:业务优选整块下线后,老库里残留的 businessPreference 读到就丢,
// 第一次读取顺手落盘清掉;旧面板 / 旧备份把它再带回来也不会写进库。
func TestBusinessPreferenceIsDropped(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	stored := Default()
	stored["businessPreference"] = map[string]any{"enabled": true, "prefer": "speed"}
	if err := st.Save(storeName, stored); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := got["businessPreference"]; has {
		t.Fatalf("读出来的档案不该带 businessPreference: %v", got["businessPreference"])
	}
	var onDisk map[string]any
	if _, err := st.Load(storeName, &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, has := onDisk["businessPreference"]; has {
		t.Fatalf("第一次读取后库里就该没有这个键: %v", onDisk["businessPreference"])
	}
	// 旧前端仍会带这个键:合并时丢掉,不写回
	if _, err := svc.Patch(ctx, j(t, `{"businessPreference":{"enabled":true},"ipv6":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(storeName, &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, has := onDisk["businessPreference"]; has {
		t.Fatalf("Patch 之后库里又出现 businessPreference: %v", onDisk["businessPreference"])
	}
	if onDisk["ipv6"] != true {
		t.Errorf("同一个补丁里的其它字段应当照常生效: %v", onDisk["ipv6"])
	}
}

func TestPatchPersistsFullProfileAndKeepsUnknownKeys(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	got, err := svc.Patch(ctx, j(t, `{"ipv6":true,"dns":{"mode":"hijack"},"shareRegions":[{"id":"a","name":"甲","regions":["JP"],"rules":[],"catchAll":"direct","default":true}],"serverInfo":{"name":"家里"},"someFutureKey":{"k":"v"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got["ipv6"] != true || got["dns"].(map[string]any)["mode"] != "hijack" {
		t.Fatalf("补丁没生效: %v", got)
	}
	// 没动的 dns 字段仍在
	if got["dns"].(map[string]any)["direct"] != WAN {
		t.Fatalf("深度合并丢了 dns.direct: %v", got["dns"])
	}
	// 再来一个补丁,未知键保留
	got2, err := svc.Patch(ctx, j(t, `{"rejectQuic":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if got2["serverInfo"] == nil || got2["shareRegions"] == nil || got2["someFutureKey"] == nil || got2["ipv6"] != true {
		t.Fatalf("后续补丁丢了旧内容: %v", got2)
	}
	// 落盘的是完整档案(默认值变化不会悄悄改变已保存的设置)
	disk := map[string]any{}
	if _, err := st.Load(storeName, &disk); err != nil {
		t.Fatal(err)
	}
	if _, ok := disk["routing"]; !ok {
		t.Fatal("落盘的档案应包含完整的 routing")
	}
	if !reflect.DeepEqual(disk, got2) {
		t.Fatalf("落盘内容与返回值不一致")
	}
}

func TestPatchInvalidDoesNotSave(t *testing.T) {
	svc, st := newSvc(t, nil)
	_, err := svc.Patch(context.Background(), j(t, `{"tun":{"stack":"bogus"}}`))
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("应返回 *ValidationError,得到 %v", err)
	}
	if ok, _ := st.Load(storeName, &map[string]any{}); ok {
		t.Fatal("校验失败不应写文件")
	}
}

func TestPatchNullRestoresDefault(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	if _, err := svc.Patch(ctx, j(t, `{"testUrl":"https://example.com/204"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Patch(ctx, j(t, `{"testUrl":null}`))
	if err != nil {
		t.Fatal(err)
	}
	// null 删键,下一次读取由默认值补上
	again, _ := svc.Get(ctx)
	if again["testUrl"] != Default()["testUrl"] {
		t.Fatalf("删除后应回到默认值,得到 %v(Patch 返回 %v)", again["testUrl"], got["testUrl"])
	}
}

func TestPatchIgnoresRulesetDir(t *testing.T) {
	svc, _ := newSvc(t, nil)
	got, err := svc.Patch(context.Background(), j(t, `{"rulesetDir":"/etc/passwd","ipv6":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, has := got["rulesetDir"]; has {
		t.Fatal("rulesetDir 由服务端决定,不能被客户端写入")
	}
}

func TestChainSummaries(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	// 先放一份带摘要的旧档案(摘要将来由订阅解析写入,这里直接落盘模拟)
	seed := map[string]any{"chainProxies": []any{
		map[string]any{"id": "c1", "link": "ss://YWVzLTEyOC1nY206cA==@1.1.1.1:443#A", "name": "A", "node": map[string]any{"type": "shadowsocks", "server": "1.2.3.4", "port": 8388.0}},
		map[string]any{"id": "c2", "link": "ss://YWVzLTEyOC1nY206cA==@2.2.2.2:443#B", "name": "B", "node": map[string]any{"type": "shadowsocks", "server": "5.6.7.8", "port": 1.0}},
	}}
	if err := st.Save(storeName, seed); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Patch(ctx, j(t, `{"chainProxies":[
		{"id":"c1","link":"ss://YWVzLTEyOC1nY206cA==@1.1.1.1:443#A","name":"A改名","upstream":"u","node":{"type":"伪造","server":"x","port":1}},
		{"id":"c2","link":"ss://YWVzLTEyOC1nY206cA==@3.3.3.3:443#C","name":"B","upstream":"u","node":{"type":"伪造","server":"x","port":1}},
		{"id":"c3","link":"ss://YWVzLTEyOC1nY206cA==@4.4.4.4:443#N","name":"C","upstream":"u","node":{"type":"伪造","server":"x","port":1}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	list := got["chainProxies"].([]any)
	n1 := list[0].(map[string]any)["node"].(map[string]any)
	if n1["server"] != "1.2.3.4" {
		t.Errorf("link 没变应沿用旧摘要,得到 %v", n1)
	}
	if n2, _ := list[1].(map[string]any)["node"].(map[string]any); n2["server"] != "3.3.3.3" {
		t.Errorf("link 变了应按新 link 重算: %v", list[1])
	}
	if n3, _ := list[2].(map[string]any)["node"].(map[string]any); n3["server"] != "4.4.4.4" {
		t.Errorf("新条目应按 link 重算: %v", list[2])
	}
}

func TestLegacyRoutingMigratedOnceAndPersisted(t *testing.T) {
	fc := &fakeCore{}
	svc, st := newSvc(t, fc)
	legacy := map[string]any{"routing": map[string]any{"regions": []any{map[string]any{"id": "r1"}}, "regionId": "r1"}}
	if err := st.Save(storeName, legacy); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := got["routing"].(map[string]any)["policies"].([]any)
	if len(pol) != 1 || pol[0].(map[string]any)["id"] != "legacy-1" {
		t.Fatalf("旧路由应被迁移成站点集,得到 %v", got["routing"])
	}
	if _, has := got["routing"].(map[string]any)["regions"]; has {
		t.Fatal("迁移后不应再有 regions")
	}
	disk := map[string]any{}
	if _, err := st.Load(storeName, &disk); err != nil {
		t.Fatal(err)
	}
	if _, has := disk["routing"].(map[string]any)["regions"]; has {
		t.Fatal("迁移结果应写回档案")
	}
	before := fc.migrateCalls.Load()
	if _, err := svc.Get(ctx); err != nil {
		t.Fatal(err)
	}
	if fc.migrateCalls.Load() != before {
		t.Fatal("已迁移的档案再读取不应再调用核心")
	}
}

func TestLegacyRoutingWithoutCoreOrOnCoreError(t *testing.T) {
	legacy := map[string]any{"routing": map[string]any{"regions": []any{}}}
	for name, c := range map[string]Core{"无核心": nil, "核心报错": &fakeCore{migrateErr: errors.New("boom")}} {
		t.Run(name, func(t *testing.T) {
			svc, st := newSvc(t, c)
			if err := st.Save(storeName, legacy); err != nil {
				t.Fatal(err)
			}
			got, err := svc.Get(context.Background())
			if err != nil {
				t.Fatalf("迁移不可用时读取不应失败: %v", err)
			}
			if _, has := got["routing"].(map[string]any)["regions"]; !has {
				t.Fatal("迁移失败时应保持原样")
			}
		})
	}
}

func TestModernRoutingNeverCallsCore(t *testing.T) {
	fc := &fakeCore{}
	svc, _ := newSvc(t, fc)
	ctx := context.Background()
	if _, err := svc.Patch(ctx, j(t, `{"ipv6":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx); err != nil {
		t.Fatal(err)
	}
	if fc.migrateCalls.Load() != 0 {
		t.Fatal("新版分流不该启动核心进程(路由器上每次 GET 都起子进程太贵)")
	}
}

func TestStoredRoutingNotMixedWithDefaultPolicies(t *testing.T) {
	svc, st := newSvc(t, nil)
	if err := st.Save(storeName, map[string]any{"routing": map[string]any{"policies": []any{}}}); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Get(context.Background())
	if n := len(got["routing"].(map[string]any)["policies"].([]any)); n != 0 {
		t.Fatalf("用户清空的站点集不能被默认值补回来,得到 %d 个", n)
	}
}

func TestDefaultGroups(t *testing.T) {
	svc, _ := newSvc(t, nil)
	if _, err := svc.DefaultGroups(context.Background()); !errors.Is(err, ErrCoreUnavailable) {
		t.Fatalf("无核心应返回 ErrCoreUnavailable,得到 %v", err)
	}
	svc, _ = newSvc(t, &fakeCore{})
	g, err := svc.DefaultGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 上游 defaultGroups():内置直连 + 「所有-自动」+「所有-手动」+ 内置拒绝。
	// 全新安装的代理页「节点」页签因此是 2 张卡、「出站节点」页签是 4 张。
	names := make([]string, 0, len(g))
	for _, e := range g {
		if m, ok := e.(map[string]any); ok {
			n, _ := m["name"].(string)
			names = append(names, n)
		}
	}
	want := []string{"所有-自动", "所有-手动"}
	if len(g) != 4 || !strings.Contains(strings.Join(names, ","), want[0]) ||
		!strings.Contains(strings.Join(names, ","), want[1]) {
		t.Fatalf("默认节点组 = %v, %v", g, err)
	}
	// 511 默认组对象：all-auto/all-manual 不带 enabled/iconScale/keywordMode/testUrl/expectedStatus
	for _, e := range g {
		m, _ := e.(map[string]any)
		if m["id"] == "all-auto" || m["id"] == "all-manual" {
			for _, k := range []string{"enabled", "iconScale", "keywordMode", "testUrl", "expectedStatus"} {
				if _, has := m[k]; has {
					t.Fatalf("默认组 %v 不应带规整字段 %s: %v", m["id"], k, m)
				}
			}
		}
	}
}

func TestPatchConcurrent(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	done := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func(i int) {
			_, err := svc.Patch(ctx, map[string]any{"k" + string(rune('a'+i)): float64(i)})
			done <- err
		}(i)
	}
	for i := 0; i < 20; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	got, _ := svc.Get(ctx)
	for i := 0; i < 20; i++ {
		if got["k"+string(rune('a'+i))] != float64(i) {
			t.Fatalf("并发补丁丢了第 %d 个", i)
		}
	}
}

// 上游 v0.1.493 的测速站点要能存进档案并读回来。
// 这条盯的是 normalizeBandwidth 重建对象时漏写字段的回归:漏了的话
// 接口回 200 但值被静默丢掉,真机上表现为「切了站点没生效」。
func TestPatchBandwidthEndpointPersists(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()

	got, err := svc.Patch(ctx, j(t, `{"bandwidth":{"endpoint":"apple"}}`))
	if err != nil {
		t.Fatalf("切到 apple 应成功: %v", err)
	}
	b, _ := got["bandwidth"].(map[string]any)
	if b["endpoint"] != "apple" {
		t.Fatalf("endpoint 没存上: %v", b)
	}

	// custom 必须带地址,且要一起存下来
	got, err = svc.Patch(ctx, j(t, `{"bandwidth":{"endpoint":"custom","customUrl":"https://speed.example.com/x.bin"}}`))
	if err != nil {
		t.Fatalf("custom + 合法地址应成功: %v", err)
	}
	b, _ = got["bandwidth"].(map[string]any)
	if b["endpoint"] != "custom" || b["customUrl"] != "https://speed.example.com/x.bin" {
		t.Fatalf("custom 站点没存全: %v", b)
	}

	// 从自定义切回内置站点时显式传 customUrl:"" 要清掉旧地址(511 行为)。
	got, err = svc.Patch(ctx, j(t, `{"bandwidth":{"endpoint":"cloudflare","customUrl":""}}`))
	if err != nil {
		t.Fatalf("切回 cloudflare 应成功: %v", err)
	}
	b, _ = got["bandwidth"].(map[string]any)
	if b["endpoint"] != "cloudflare" || b["customUrl"] != "" {
		t.Fatalf("customUrl 应被显式清空: %v", b)
	}

	// 不认识的站点、custom 却没有地址、地址是内网,都要 400
	for _, bad := range []string{
		`{"bandwidth":{"endpoint":"fastly"}}`,
		`{"bandwidth":{"endpoint":"custom"}}`,
		`{"bandwidth":{"endpoint":"custom","customUrl":"http://speed.example.com/x.bin"}}`,
		`{"bandwidth":{"endpoint":"custom","customUrl":"https://192.168.1.5/x.bin"}}`,
	} {
		var ve *ValidationError
		if _, err := svc.Patch(ctx, j(t, bad)); !errors.As(err, &ve) {
			t.Fatalf("%s 应返回 *ValidationError,得到 %v", bad, err)
		}
	}
}

func TestPatchNodeScoreWeightsAndIntervalUnit(t *testing.T) {
	svc, _ := newSvc(t, nil)
	ctx := context.Background()
	got, err := svc.Patch(ctx, j(t, `{"nodeScoreWeights":{"latency":70,"download":15,"jitter":15},"bandwidth":{"intervalHours":48,"intervalUnit":"days","startHour":23}}`))
	if err != nil {
		t.Fatal(err)
	}
	w, _ := got["nodeScoreWeights"].(map[string]any)
	if w["latency"] != 70.0 || w["download"] != 15.0 || w["jitter"] != 15.0 {
		t.Fatalf("权重没存上: %v", got["nodeScoreWeights"])
	}
	b, _ := got["bandwidth"].(map[string]any)
	if b["intervalHours"] != 48.0 || b["intervalUnit"] != "days" || b["startHour"] != 23.0 {
		t.Fatalf("周期没存上: %v", got["bandwidth"])
	}
	for _, bad := range []string{
		`{"nodeScoreWeights":{"latency":50,"download":30,"jitter":30}}`,
		`{"nodeScoreWeights":{"latency":50,"download":50}}`,
		`{"nodeScoreWeights":"40/30/30"}`,
		`{"bandwidth":{"intervalUnit":"weeks"}}`,
		`{"bandwidth":{"startHour":24}}`,
		`{"bandwidth":{"startHour":-1}}`,
		`{"bandwidth":{"startHour":"4"}}`,
	} {
		var ve *ValidationError
		if _, err := svc.Patch(ctx, j(t, bad)); !errors.As(err, &ve) {
			t.Fatalf("%s 应返回 *ValidationError,得到 %v", bad, err)
		}
	}
	again, _ := svc.Get(ctx)
	if w2, _ := again["nodeScoreWeights"].(map[string]any); w2["latency"] != 70.0 {
		t.Fatalf("校验失败不该改动已保存的权重: %v", again["nodeScoreWeights"])
	}
}

// 旧版随包的 https 默认测速地址要改回上游现用的 HTTP 默认(engine/test-url.mjs 的
// ensureTestUrlDefaults),并且落盘,不然每次读都要再改一遍。用户自己填的地址一个字不动。
func TestLegacyTestURLMigratedToHTTP(t *testing.T) {
	svc, st := newSvc(t, nil)
	ctx := context.Background()
	if err := st.Save(storeName, map[string]any{
		"testUrl":       legacyTestURL,
		"directTestUrl": legacyDirectTestURLs[0],
	}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["testUrl"] != DefaultTestURL || got["directTestUrl"] != DefaultDirectTestURL {
		t.Fatalf("旧默认值没迁移: %v / %v", got["testUrl"], got["directTestUrl"])
	}
	var disk map[string]any
	if _, err := st.Load(storeName, &disk); err != nil {
		t.Fatal(err)
	}
	if disk["testUrl"] != DefaultTestURL {
		t.Fatalf("迁移结果没落盘: %v", disk["testUrl"])
	}

	// 用户自定义(哪怕只改了路径 / 主机)不动
	custom := "https://www.gstatic.com/generate_204?probe=1"
	if err := st.Save(storeName, map[string]any{"testUrl": custom}); err != nil {
		t.Fatal(err)
	}
	got, err = svc.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got["testUrl"] != custom {
		t.Fatalf("用户自定义的测速地址被改了: %v", got["testUrl"])
	}
}

// 旧档案里的 endpointCustomUrl 读出来要变成 customUrl,面板才能显示和原样回传。
func TestEffectiveRenamesLegacyCustomURL(t *testing.T) {
	stored := map[string]any{"bandwidth": map[string]any{"endpoint": "custom", "endpointCustomUrl": "https://speed.example.com/old.bin"}}
	b, _ := effective(stored)["bandwidth"].(map[string]any)
	if b["customUrl"] != "https://speed.example.com/old.bin" {
		t.Fatalf("没有改名: %v", b)
	}
	if _, has := b["endpointCustomUrl"]; has {
		t.Fatalf("旧键应去掉: %v", b)
	}
	if _, has := stored["bandwidth"].(map[string]any)["endpointCustomUrl"]; !has {
		t.Fatal("不该改动传入的 stored")
	}
}

// 策略默认出口的哨兵 proxy 读出来要规整成具体组 所有-手动(对齐 511):
// 选择缺失时 main 的 effectiveOutbound 会把 proxy 解析成第一个非内置成员(所有-自动),
// 511 存的是 所有-手动,落到的组不同。
func TestNormalizePolicyDefaults(t *testing.T) {
	stored := j(t, `{"routing":{"fallbackDefault":"direct","policies":[
		{"name":"AI","default":"proxy"},
		{"name":"Microsoft","default":"direct"},
		{"name":"国外","default":"所有-自动"}
	]}}`)
	eff := effective(stored)
	list := eff["routing"].(map[string]any)["policies"].([]any)
	got := []string{}
	for _, item := range list {
		got = append(got, item.(map[string]any)["default"].(string))
	}
	want := []string{"所有-手动", "direct", "所有-自动"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("default 规整结果 %v,期望 %v", got, want)
	}
	// 已保存的那份不被改写(读时规整,写回时按规整后的档案存)
	if stored["routing"].(map[string]any)["policies"].([]any)[0].(map[string]any)["default"] != "proxy" {
		t.Fatal("effective 不应改动入参")
	}
	// 幂等
	if eff2 := effective(stored); !reflect.DeepEqual(eff, eff2) {
		t.Fatal("规整不幂等")
	}
}
