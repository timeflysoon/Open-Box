package dnstest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

type execCall struct {
	cfg     map[string]any
	cfgPath string
	url     string
}

type fakeExec struct {
	calls  []execCall
	code   int
	stderr string
	err    error
}

func (f *fakeExec) Exec(_ context.Context, cfgPath, url string) (int, string, error) {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return 0, "", err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return 0, "", err
	}
	f.calls = append(f.calls, execCall{cfg: cfg, cfgPath: cfgPath, url: url})
	if f.err != nil {
		return 0, f.stderr, f.err
	}
	return f.code, f.stderr, nil
}

func newTester(fe *fakeExec) *Tester {
	return &Tester{
		WAN:    func() []string { return []string{"192.168.1.1", "8.8.8.8"} },
		Region: func(context.Context) string { return "cn" },
		Profile: func(context.Context) (map[string]any, error) {
			return map[string]any{"directTestUrl": "http://probe.example/generate_204"}, nil
		},
		Exec:     fe.Exec,
		Platform: "windows",
	}
}

func TestTest_InputErrors(t *testing.T) {
	tt := newTester(&fakeExec{})
	for name, req := range map[string]Request{
		"side 为空":          {Protocol: "udp", Server: "1.1.1.1"},
		"side 不认识":         {Side: "both", Protocol: "udp", Server: "1.1.1.1"},
		"协议为空":             {Side: "direct", Server: "1.1.1.1"},
		"协议大写":             {Side: "direct", Server: "1.1.1.1", Protocol: "UDP"},
		"域名不收(udp)":        {Side: "direct", Protocol: "udp", Server: "dns.google"},
		"协议不支持":            {Side: "direct", Server: "1.1.1.1", Protocol: "quic"},
		"端口太大":             {Side: "direct", Protocol: "udp", Server: "1.1.1.1", Port: 70000},
		"端口为负":             {Side: "direct", Protocol: "udp", Server: "1.1.1.1", Port: -1},
		"端口显式 0":           {Side: "direct", Protocol: "udp", Server: "1.1.1.1", portSet: true},
		"0.0.0.0":          {Side: "direct", Protocol: "udp", Server: "0.0.0.0"},
		"空地址":              {Side: "direct", Protocol: "udp"},
		"DoH 非 https":      {Side: "direct", Protocol: "https", Server: "http://dns.example/dns-query"},
		"DoH 带路径查询":        {Side: "direct", Protocol: "https", Server: "https://dns.example/dns-query?x=1"},
		"bootstrap 非对象":    {Side: "direct", Protocol: "udp", Server: "1.1.1.1", Bootstrap: json.RawMessage(`[]`)},
		"bootstrap server": {Side: "direct", Protocol: "udp", Server: "1.1.1.1", Bootstrap: json.RawMessage(`{"server":"dns.example"}`)},
		"bootstrap proto":  {Side: "direct", Protocol: "udp", Server: "1.1.1.1", Bootstrap: json.RawMessage(`{"server":"223.5.5.5","protocol":"tls"}`)},
	} {
		_, err := tt.Test(context.Background(), req)
		var ie *InputError
		if !errors.As(err, &ie) {
			t.Errorf("%s: 想要 *InputError,得到 %v", name, err)
		}
	}
}

func TestTest_DirectConfigAndSuccess(t *testing.T) {
	fe := &fakeExec{code: 0}
	res, err := newTester(fe).Test(context.Background(), Request{Side: "direct", Server: "2001:4860:4860::8888", Protocol: "udp", Port: 5353})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Server != "2001:4860:4860::8888" || res.Protocol != "udp" || res.Port != 5353 || res.Error != "" || res.Warning != "" {
		t.Fatalf("res = %+v", res)
	}
	if len(fe.calls) != 1 {
		t.Fatalf("calls = %d", len(fe.calls))
	}
	if fe.calls[0].url != "http://probe.example/generate_204" {
		t.Errorf("url = %q", fe.calls[0].url)
	}
	cfg := fe.calls[0].cfg
	if log, _ := cfg["log"].(map[string]any); log["level"] != "error" || log["timestamp"] != false {
		t.Errorf("log = %v", cfg["log"])
	}
	dns := cfg["dns"].(map[string]any)
	if dns["final"] != "probe" || dns["strategy"] != "ipv4_only" {
		t.Errorf("dns = %v", dns)
	}
	servers := dns["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers = %v", servers)
	}
	srv := servers[0].(map[string]any)
	if srv["type"] != "udp" || srv["server"] != "2001:4860:4860::8888" || srv["server_port"] != float64(5353) || srv["tag"] != "probe" {
		t.Errorf("候选上游对象不对: %v", srv)
	}
	route := cfg["route"].(map[string]any)
	if route["default_domain_resolver"] != "probe" || route["default_mark"] != nil {
		t.Errorf("windows 下 route = %v", route)
	}
	obs := cfg["outbounds"].([]any)
	if len(obs) != 1 || obs[0].(map[string]any)["type"] != "direct" || obs[0].(map[string]any)["tag"] != "direct" {
		t.Errorf("outbounds = %v", obs)
	}
	// 默认端口不写 server_port:udp 53 / tls 853 / https 443
	fe2 := &fakeExec{code: 0}
	_, _ = newTester(fe2).Test(context.Background(), Request{Side: "direct", Server: "223.5.5.5", Protocol: "udp"})
	s := fe2.calls[0].cfg["dns"].(map[string]any)["servers"].([]any)[0].(map[string]any)
	if _, has := s["server_port"]; has {
		t.Errorf("默认端口不该写 server_port: %v", s)
	}
	fe3 := &fakeExec{code: 0}
	resTLS, err := newTester(fe3).Test(context.Background(), Request{Side: "direct", Server: "dns.alidns.com", Protocol: "tls"})
	if err != nil || resTLS.Port != 853 || resTLS.Server != "dns.alidns.com" || !resTLS.OK {
		t.Fatalf("tls 默认:%+v %v", resTLS, err)
	}
	d3 := fe3.calls[0].cfg["dns"].(map[string]any)
	servers3 := d3["servers"].([]any)
	tlsSrv := servers3[0].(map[string]any)
	if tlsSrv["type"] != "tls" || tlsSrv["server"] != "dns.alidns.com" || tlsSrv["domain_resolver"] != "probe-local" {
		t.Errorf("tls 候选对象不对: %v", tlsSrv)
	}
	if len(servers3) != 2 || servers3[1].(map[string]any)["type"] != "local" {
		t.Errorf("DoT 主机名应带本机解析器: %v", servers3)
	}
}

func TestTest_PlatformMarkAndStrategy(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.Platform = "linux"
	tt.Profile = func(context.Context) (map[string]any, error) {
		return map[string]any{"directTestUrl": "https://probe.example/x", "ipv6": true}, nil
	}
	if _, err := tt.Test(context.Background(), Request{Side: "direct", Server: "1.1.1.1", Protocol: "udp"}); err != nil {
		t.Fatal(err)
	}
	cfg := fe.calls[0].cfg
	if cfg["route"].(map[string]any)["default_mark"] != float64(0x2024) {
		t.Errorf("linux 应带 default_mark: %v", cfg["route"])
	}
	if cfg["dns"].(map[string]any)["strategy"] != "prefer_ipv4" {
		t.Errorf("ipv6 开时 strategy: %v", cfg["dns"])
	}
}

func TestTest_DoHBootstrapConfig(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.Profile = func(context.Context) (map[string]any, error) { return map[string]any{}, nil }
	res, err := tt.Test(context.Background(), Request{Side: "direct", Server: "https://dns.example/custom", Protocol: "https", Bootstrap: json.RawMessage(`{"server":"223.5.5.5","protocol":"tcp","port":5353}`)})
	if err != nil || !res.OK || res.Server != "https://dns.example/custom" || res.Port != 443 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if fe.calls[0].url != DefaultDirectTestURL {
		t.Errorf("默认测速地址: %q", fe.calls[0].url)
	}
	d := fe.calls[0].cfg["dns"].(map[string]any)
	servers := d["servers"].([]any)
	srv := servers[0].(map[string]any)
	if srv["type"] != "https" || srv["server"] != "dns.example" || srv["path"] != "/custom" || srv["domain_resolver"] != "probe-bootstrap" {
		t.Errorf("DoH 候选对象: %v", srv)
	}
	boot := servers[1].(map[string]any)
	if boot["type"] != "tcp" || boot["server"] != "223.5.5.5" || boot["server_port"] != float64(5353) || boot["tag"] != "probe-bootstrap" {
		t.Errorf("bootstrap 对象: %v", boot)
	}
}

func TestTest_FetchFailureAndWarning(t *testing.T) {
	cases := []struct {
		name    string
		code    int
		stderr  string
		ok      bool
		errText string
		warning string
	}{
		{"连接被拒绝", 1, "FATAL[0000] lookup probe.example: exchange4: connection refused", false, "连接被拒绝:该地址在此协议的端口上没有服务", ""},
		{"连接被重置", 1, "lookup probe.example: exchange4: connection reset by peer", false, "连接被重置:该地址在此协议的端口上没有服务,或被拦", ""},
		{"超时", 1, "FATAL[0000] lookup probe.example: exchange4: context deadline exceeded | exchange6: context deadline exceeded", false, "超时没有应答:该地址可能不支持此协议,或这条线路不通", ""},
		{"NXDOMAIN", 1, "lookup probe.example: exchange4: NXDOMAIN", false, "上游回了 NXDOMAIN:它不认测速地址的域名,换一台上游", ""},
		{"TLS 握手失败", 1, "lookup probe.example: exchange4: tls: failed to verify certificate: x509: certificate signed by unknown authority", false, "TLS 握手失败:tls: failed to verify certificate: x509: certificate signed by unknown authority", ""},
		{"空 stderr 算超时", 1, "", false, "超时没有应答:该地址可能不支持此协议,或这条线路不通", ""},
		{"解析成功取网页失败", 1, `Get "http://probe.example/generate_204": dial tcp 1.2.3.4:80: i/o timeout`, true, "", `解析成功,但取测速地址失败:Get "http://probe.example/generate_204": dial tcp 1.2.3.4:80: i/o timeout`},
	}
	for _, c := range cases {
		fe := &fakeExec{code: c.code, stderr: c.stderr}
		res, err := newTester(fe).Test(context.Background(), Request{Side: "direct", Server: "1.1.1.1", Protocol: "udp"})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if res.OK != c.ok || res.Error != c.errText || res.Warning != c.warning {
			t.Errorf("%s: res=%+v", c.name, res)
		}
		if res.Ms < 0 {
			t.Errorf("%s: ms = %d", c.name, res.Ms)
		}
	}
}

func TestTest_Wan(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.Profile = func(context.Context) (map[string]any, error) { return map[string]any{}, nil }
	res, err := tt.Test(context.Background(), Request{Side: "proxy", Server: "wan", Protocol: "tcp", Port: 853})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Wan || res.Server != "192.168.1.1" || res.Protocol != "udp" || res.Port != 53 || res.Via != "" || res.Note != "上游 DNS 固定直连,从路由器直接测" {
		t.Errorf("res = %+v", res)
	}
	srv := fe.calls[0].cfg["dns"].(map[string]any)["servers"].([]any)[0].(map[string]any)
	if srv["type"] != "udp" || srv["server"] != "192.168.1.1" {
		t.Errorf("wan 任务不对: %v", srv)
	}
	for region, want := range map[string]string{"cn": "223.5.5.5", "intl": "1.1.1.1", "": "223.5.5.5"} {
		fe := &fakeExec{code: 0}
		tt := newTester(fe)
		tt.WAN = func() []string { return nil }
		r := region
		tt.Region = func(context.Context) string { return r }
		res, _ := tt.Test(context.Background(), Request{Side: "direct", Server: "wan", Protocol: "udp"})
		if res.Server != want || !strings.Contains(res.Note, want) {
			t.Errorf("地区 %q: %+v", region, res)
		}
	}
}

func TestTest_ProxyDirectRoute(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.RouteFor = func(_ context.Context, server string, port int, network string) RouteResult {
		if server != "1.1.1.1" || port != 53 || network != "udp" {
			t.Errorf("route 参数: %s %d %s", server, port, network)
		}
		return RouteResult{Outbound: "国外", OwnerKind: "policy", OwnerName: "国外", Chain: []string{"国外", "直连"}, RuleIndex: 39, DirectTag: "直连", BlockTag: "拒绝"}
	}
	res, err := tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Note != "按目标分流,1.1.1.1 走直连(「国外」)" || res.Via != "" || res.Policy != "" || len(res.Chain) != 0 {
		t.Errorf("res = %+v", res)
	}
	if fe.calls[0].url != "http://probe.example/generate_204" {
		t.Errorf("代理侧也用 directTestUrl: %q", fe.calls[0].url)
	}
	cfg := fe.calls[0].cfg
	if obs := cfg["outbounds"].([]any); len(obs) != 1 || obs[0].(map[string]any)["type"] != "direct" {
		t.Errorf("直连兜底配置: %v", obs)
	}
	// 没有 owner 的直接提示
	fe2 := &fakeExec{code: 0}
	tt2 := newTester(fe2)
	tt2.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Outbound: "direct", DirectTag: "direct", BlockTag: "block"}
	}
	r2, _ := tt2.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if !r2.OK || r2.Note != "按目标分流,1.1.1.1 走直连" {
		t.Errorf("r2 = %+v", r2)
	}
}

func TestTest_ProxyRejectAndErrors(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Outbound: "拒绝", Action: "reject", OwnerKind: "custom", OwnerName: "自定义", RuleIndex: 4, DirectTag: "直连", BlockTag: "拒绝"}
	}
	res, err := tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if err != nil || res.OK || res.Ms != 0 || res.Error != "目标分流拒绝访问 1.1.1.1(第 5 条,「自定义」),内核不会去问它" {
		t.Errorf("res=%+v err=%v", res, err)
	}
	if len(fe.calls) != 0 {
		t.Error("拒绝不该起内核")
	}
	// 出口等于内置拒绝也算拒绝
	fe = &fakeExec{code: 0}
	tt = newTester(fe)
	tt.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Outbound: "拒绝", BlockTag: "拒绝", DirectTag: "直连", RuleIndex: 0}
	}
	res, _ = tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if res.Error != "目标分流拒绝访问 1.1.1.1(第 1 条),内核不会去问它" {
		t.Errorf("拒绝兜底: %+v", res)
	}
	// route 推算失败:按直连测并写 note
	fe = &fakeExec{code: 0}
	tt = newTester(fe)
	tt.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Error: "规则集读不了"}
	}
	res, _ = tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if !res.OK || res.Note != "按目标分流判不出 1.1.1.1 走哪条线路(规则集读不了),这次从路由器直连测" {
		t.Errorf("route 失败: %+v", res)
	}
	if len(fe.calls) != 1 {
		t.Error("route 失败仍应按直连测")
	}
	// 找不到节点出站:直连兜底
	fe = &fakeExec{code: 0}
	tt = newTester(fe)
	tt.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Outbound: "国外", OwnerKind: "policy", OwnerName: "国外", Chain: []string{"国外", "节点B"}, RuleIndex: 1, DirectTag: "直连", BlockTag: "拒绝"}
	}
	tt.OutboundsFor = func(context.Context, string) (ProxySet, error) { return ProxySet{}, errors.New("boom") }
	res, _ = tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "udp"})
	if res.Note != "目标分流给 1.1.1.1 的线路「国外」此刻测不了(boom),这次从路由器直连测" {
		t.Errorf("出站失败: %+v", res)
	}
}

func TestTest_ProxyViaNodeConfig(t *testing.T) {
	fe := &fakeExec{code: 0}
	tt := newTester(fe)
	tt.RouteFor = func(context.Context, string, int, string) RouteResult {
		return RouteResult{Outbound: "国外", OwnerKind: "policy", OwnerName: "国外", Chain: []string{"国外", "节点B", "节点A"}, RuleIndex: 2, DirectTag: "直连", BlockTag: "拒绝"}
	}
	tt.OutboundsFor = func(ctx context.Context, upstream string) (ProxySet, error) {
		if upstream != "国外" {
			t.Errorf("upstream = %q", upstream)
		}
		return ProxySet{
			Via:        "节点B",
			Outbounds:  []any{map[string]any{"type": "http", "tag": "节点B", "detour": "节点A"}, map[string]any{"type": "http", "tag": "节点A"}},
			DNSServers: []any{map[string]any{"type": "udp", "tag": "dns-sub-1", "server": "223.5.5.5"}},
		}, nil
	}
	res, err := tt.Test(context.Background(), Request{Side: "proxy", Server: "1.1.1.1", Protocol: "tcp", Port: 853})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Via != "节点B → 节点A" || res.Policy != "国外" || !reflect.DeepEqual(res.Chain, []string{"节点B", "节点A"}) {
		t.Fatalf("res = %+v", res)
	}
	cfg := fe.calls[0].cfg
	if cfg["route"].(map[string]any)["final"] != "direct" || cfg["route"].(map[string]any)["default_domain_resolver"] != "bootstrap" {
		t.Errorf("route = %v", cfg["route"])
	}
	dns := cfg["dns"].(map[string]any)
	if dns["final"] != "bootstrap" {
		t.Errorf("dns.final = %v", dns["final"])
	}
	servers := dns["servers"].([]any)
	if len(servers) != 3 {
		t.Fatalf("servers = %v", servers)
	}
	boot := servers[0].(map[string]any)
	if boot["tag"] != "bootstrap" || boot["type"] != "udp" || boot["server"] != "192.168.1.1" {
		t.Errorf("bootstrap 上游解析器: %v", boot)
	}
	cand := servers[1].(map[string]any)
	if cand["tag"] != "probe" || cand["type"] != "tcp" || cand["server"] != "1.1.1.1" || cand["server_port"] != float64(853) || cand["detour"] != "节点B" {
		t.Errorf("候选上游: %v", cand)
	}
	if servers[2].(map[string]any)["tag"] != "dns-sub-1" {
		t.Errorf("节点 DNS 解析器: %v", servers[2])
	}
	obs := cfg["outbounds"].([]any)
	if len(obs) != 3 {
		t.Fatalf("outbounds = %v", obs)
	}
	direct := obs[0].(map[string]any)
	if direct["tag"] != "direct" || direct["type"] != "direct" || direct["domain_resolver"].(map[string]any)["server"] != "probe" {
		t.Errorf("direct 出站: %v", direct)
	}
	if obs[1].(map[string]any)["tag"] != "节点B" || obs[2].(map[string]any)["tag"] != "节点A" {
		t.Errorf("节点出站: %v", obs)
	}
}

func TestTest_Errors(t *testing.T) {
	ctx := context.Background()
	// 没有 sing-box → 503
	tt := newTester(&fakeExec{})
	tt.Exec = nil
	tt.Bin = "sing-box-不存在-测试"
	_, err := tt.Test(ctx, Request{Side: "direct", Server: "1.1.1.1", Protocol: "udp"})
	var ue *UnavailableError
	if !errors.As(err, &ue) {
		t.Errorf("想要 *UnavailableError: %v", err)
	}
	// Exec 返回普通错误原样带出
	tt = newTester(&fakeExec{})
	tt.Exec = func(context.Context, string, string) (int, string, error) { return 0, "", errors.New("坏了") }
	if _, err := tt.Test(ctx, Request{Side: "direct", Server: "1.1.1.1", Protocol: "udp"}); err == nil {
		t.Error("普通错误应带回")
	}
}

func TestProbeURL(t *testing.T) {
	cases := []struct {
		p    map[string]any
		want string
	}{
		{map[string]any{"directTestUrl": "http://example.org:8080/x"}, "http://example.org:8080/x"},
		{map[string]any{"directTestUrl": " http://www.baidu.com/ "}, "http://www.baidu.com/"},
		{map[string]any{"directTestUrl": "http://1.2.3.4/x"}, DefaultDirectTestURL},
		{map[string]any{"directTestUrl": "not a url"}, DefaultDirectTestURL},
		{map[string]any{"directTestUrl": 5}, DefaultDirectTestURL},
		{nil, DefaultDirectTestURL},
	}
	for _, c := range cases {
		if got, host := probeURL(c.p); got != c.want || host == "" {
			t.Errorf("%v: got %q %q want %q", c.p, got, host, c.want)
		}
	}
}
