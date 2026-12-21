package singbox

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// 明细分组/原因归类口径升级(detailSchemeVersion):升级前写的旧记录(DetailVersion 0)哈希分桶变过、
// 比不出来,Pending 不当成待重启(不冒假提示);启动时 AdoptBaseline 把现状重记为基线(带当前版本),
// 之后照常按明细比。
func TestAppliedOldDetailSchemeIsRebaselined(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	in := baseInput()
	// 旧版本写的记录:带旧口径明细哈希,但 DetailVersion 缺省 0
	if err := st.Save(fileApplied, appliedFile{Fingerprint: fullFingerprint(in), At: 1}); err != nil {
		t.Fatal(err)
	}
	cur := baseInput()
	cur.Profile["tun"] = map[string]any{"stack": "gvisor"}
	src := &fakeSource{fp: fullFingerprint(cur)}
	a := &Applied{Store: st, Source: src}
	if p, err := a.Pending(ctx); err != nil || p.Pending {
		t.Fatalf("旧口径记录不该报待重启(升级过渡): %+v %v", p, err)
	}
	// 启动时 AdoptBaseline:把现状重记为基线(带当前版本)
	deployed := filepath.Join(t.TempDir(), "mihomo.yaml")
	if err := os.WriteFile(deployed, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if adopted, err := a.AdoptBaseline(ctx, deployed); err != nil || !adopted {
		t.Fatalf("旧口径记录应被 AdoptBaseline 重记: %v %v", adopted, err)
	}
	var rec appliedFile
	if ok, err := st.Load(fileApplied, &rec); !ok || err != nil || rec.DetailVersion != detailSchemeVersion {
		t.Fatalf("重记后记录应带当前明细口径版本 %d: %v %v %+v", detailSchemeVersion, ok, err, rec)
	}
	if p, _ := a.Pending(ctx); p.Pending {
		t.Fatalf("重记后不该再提示: %+v", p)
	}
	// 之后照常按明细比
	cur.Profile["dns"] = map[string]any{"region": "cn", "mode": "hijack"}
	src.mu.Lock()
	src.fp = fullFingerprint(cur)
	src.mu.Unlock()
	if p, _ := a.Pending(ctx); !reflect.DeepEqual(p.Details, []string{DetailDNSMode}) || !reflect.DeepEqual(p.Reasons, []string{ReasonDNS}) {
		t.Fatalf("重记后应恢复按明细比: %+v", p)
	}
}

// 511 实测(.5):基础设施类 gate 的归类与顺序。
//   - 只有 dns.mode 接管方式压过坏链 generate(InfraChangeEarly);
//   - DNS 上游类(proxy / protocol / region / fakeIpFilter / domainUpstreams / rewrite)不拦,热更新即可;
//   - FakeIP / 监听 53 / DNS 过滤 与 TUN / 端口白名单 / 共享服务器归基础设施类(排在 generate 之后)。
func TestInfraChange511Classification(t *testing.T) {
	cases := []struct {
		name    string
		details []string
		reason  string
		early   bool
	}{
		{"dns_mode", []string{DetailDNSMode, DetailChainProxies}, InfraReasonDNS, true},
		{"dns_mode+tun", []string{DetailDNSMode, DetailTunSettings, DetailChainProxies}, InfraReasonDNS, true},
		{"dns_fakeip", []string{DetailDNSFakeIP, DetailChainProxies}, InfraReasonDNS, false},
		{"split(fakeip+upstreams)", []string{DetailDNSFakeIP, DetailDNSUpstreams}, InfraReasonDNS, false},
		{"dns_upstreams 不拦", []string{DetailDNSUpstreams, DetailChainProxies}, "", false},
		{"domain_upstreams 不拦", []string{DetailDNSDomainUpstreams}, "", false},
		{"rewrite 不拦", []string{DetailDNSRewrite}, "", false},
		{"fakeIpFilter(dns_upstreams) 不拦", []string{DetailDNSUpstreams}, "", false},
		{"tun", []string{DetailTunSettings, DetailChainProxies}, InfraReasonEntry, false},
		{"bypass_ports 不拦", []string{DetailBypassPorts}, "", false},
		{"shared_servers", []string{DetailSharedServers}, InfraReasonEntry, false},
		{"tun+dns_mode", []string{DetailDNSMode, DetailTunSettings}, InfraReasonDNS, true},
		// 入口类压过 DNS 基础设置(X3/Y2/Y3 实测)
		{"tun+dns_fakeip", []string{DetailDNSFakeIP, DetailTunSettings}, InfraReasonEntry, false},
		{"servers+dns_fakeip", []string{DetailDNSFakeIP, DetailSharedServers}, InfraReasonEntry, false},
	}
	for _, c := range cases {
		r, _ := InfraChange(c.details)
		if r != c.reason {
			t.Errorf("%s: InfraChange=%q want %q", c.name, r, c.reason)
		}
		er, _ := InfraChangeEarly(c.details)
		if (er != "") != c.early {
			t.Errorf("%s: InfraChangeEarly=%q early=%v want %v", c.name, er, er != "", c.early)
		}
	}
	// 文案逐字核对(511 实测)
	if r, m := InfraChange([]string{DetailDNSMode}); r != InfraReasonDNS || m != infraMsgDNSMode {
		t.Errorf("dns_mode 文案: %q %q", r, m)
	}
	if r, m := InfraChange([]string{DetailTunSettings}); r != InfraReasonEntry || m != infraMsgEntry {
		t.Errorf("tun 文案: %q %q", r, m)
	}
	// 挡下时 pendingRestart.reasons 的口径(511 实测)
	reasonCases := []struct {
		name    string
		details []string
		want    string
	}{
		{"dns_mode", []string{DetailDNSMode, DetailTunSettings, DetailChainProxies}, "dns"},
		{"dns_fakeip", []string{DetailDNSFakeIP, DetailChainProxies}, "dns"},
		{"tun", []string{DetailTunSettings, DetailChainProxies}, "system"},
		{"tun+dns_fakeip", []string{DetailDNSFakeIP, DetailTunSettings, DetailChainProxies}, "system"},
		{"servers", []string{DetailSharedServers, DetailChainProxies}, "inbounds"},
		{"tun+servers", []string{DetailTunSettings, DetailSharedServers, DetailChainProxies}, "inbounds"},
		{"bypass+servers", []string{DetailBypassPorts, DetailSharedServers, DetailChainProxies}, "inbounds"},
	}
	for _, c := range reasonCases {
		got := strings.Join(InfraReasons(c.details), ",")
		if got != c.want {
			t.Errorf("%s: InfraReasons=%q want %q", c.name, got, c.want)
		}
	}
}
