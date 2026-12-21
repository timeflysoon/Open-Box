package clientapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 测试里把迭代次数压到 1000,真实默认值是 20 万次。
const testIter = 1000

func fileSvc(t *testing.T) *Service {
	t.Helper()
	s := newSvc(t, map[string]any{"serverInfo": map[string]any{"name": "客厅 & 书房"}})
	s.KDFIter = testIter
	s.Now = func() time.Time { return time.UnixMilli(1760000000000) }
	s.Version = "0.1.500"
	// 内核配置生成器换成固定的假实现:这里只验封包与 bundle 的外形,配置怎么算由 internal/clientbuild 的测试管
	s.BuildClient = func(context.Context) (*ClientBuilt, error) { return fakeBuilt(), nil }
	return s
}

// fakeBuilt 是一份最小的客户端配置,外形与真的一致。
func fakeBuilt() *ClientBuilt {
	return &ClientBuilt{
		Config:    map[string]any{"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}}},
		Flags:     []any{map[string]any{"tag": "obflip-0123456789ab", "selector": "国内", "on": true}},
		RuleFiles: map[string]any{},
		DirectTag: "direct",
		Failover:  []any{},
		Source:    map[string]any{"engineVersion": 10},
		View: map[string]any{
			"policies": []any{}, "groups": []any{}, "builtins": map[string]any{},
			"subscriptions": []any{}, "icons": map[string]any{},
		},
		Kernel: "1.14.0-openbox",
	}
}

func TestExportFileRoundTrip(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	b, err := s.ExportFile(ctx, "192.168.5.1", "https://box.example.com/p/")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.Issued(ctx)
	if b.Format != BundleFormat || b.Version != BundleVersion || b.Router.ID != is.RouterID || b.Router.Name != hostname() {
		t.Fatalf("文件头: %+v", b)
	}
	if b.KDF.Alg != SealKDF || b.KDF.Iterations != testIter || b.Data == "" {
		t.Fatalf("封包头: %+v data=%q", b.KDF, b.Data)
	}
	// 外壳对齐上游 v0.1.462:只有 format / version / router / kdf / data 五个键
	var shell map[string]any
	raw, _ := json.Marshal(b)
	if err := json.Unmarshal(raw, &shell); err != nil {
		t.Fatal(err)
	}
	if len(shell) != 5 {
		t.Fatalf("外壳应是 5 个键,得到 %d: %s", len(shell), raw)
	}
	for _, k := range []string{"format", "version", "router", "kdf", "data"} {
		if _, ok := shell[k]; !ok {
			t.Fatalf("外壳缺 %s: %s", k, raw)
		}
	}

	plain, err := OpenEnvelope(b.Seal(), is.PairCode, testIter, testIter)
	if err != nil {
		t.Fatalf("配对码应能解开: %v", err)
	}
	var p ClientBundle
	if err := json.Unmarshal(plain, &p); err != nil {
		t.Fatal(err)
	}
	if p.Format != ClientBundleFormat || p.Version != ClientBundleVersion {
		t.Fatalf("bundle 外形: %s v%d", p.Format, p.Version)
	}
	if p.GeneratedAt != "2025-10-09T08:53:20.000Z" {
		t.Fatalf("generatedAt 应是 ISO 时间: %q", p.GeneratedAt)
	}
	if p.Router.ID != is.RouterID || p.Router.LAN != "192.168.5.1" || p.Router.PanelPort != 3036 ||
		p.Router.OpenboxVersion != "0.1.500" {
		t.Fatalf("router: %+v", p.Router)
	}
	if p.Config == nil || p.DirectTag != "direct" || p.Kernel != "1.14.0-openbox" || len(p.Flags) != 1 {
		t.Fatalf("config 段: %+v", p)
	}
	if p.Source["engineVersion"] != float64(10) {
		t.Fatalf("source.engineVersion: %v", p.Source["engineVersion"])
	}
	if p.View["server"] == nil || p.View["background"] != nil {
		t.Fatalf("view 应带 server、没背景时 background 是 null: %+v", p.View)
	}
	if p.Fingerprint == "" || len(p.Fingerprint) != 16 {
		t.Fatalf("指纹: %q", p.Fingerprint)
	}
	// 导出文件里的导入码对齐 511:v=1,带统一设备的 token/key
	if !strings.HasPrefix(p.ImportCode, "openbox://import?v=1&") ||
		!strings.Contains(p.ImportCode, "&t=") || !strings.Contains(p.ImportCode, "&k=") ||
		strings.Contains(p.ImportCode, "&p=") {
		t.Fatalf("导入码: %s", p.ImportCode)
	}
	// 凭据不出现在不封的部分(密文里当然可能有任意字符,所以只看外壳里除 data 以外的部分)
	shellNoData, _ := json.Marshal(map[string]any{
		"format": b.Format, "version": b.Version, "router": b.Router, "kdf": b.KDF,
	})
	if bytes.Contains(shellNoData, []byte(is.PairCode)) || bytes.Contains(shellNoData, []byte(is.Nonce)) {
		t.Fatalf("配对码 / nonce 不能出现在导出文件外层: %s", shellNoData)
	}
}

func TestExportFileWrongOrStaleCodeFails(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	b, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.ClientConfig(ctx)
	wrong := "AAAA"
	if is.PairCode == wrong {
		wrong = "BBBB"
	}
	if _, err := OpenEnvelope(b.Seal(), wrong, testIter, testIter); !errors.Is(err, ErrSealOpen) {
		t.Fatalf("错的配对码: %v", err)
	}
	// 换码后旧文件失效,新文件能用新码解开
	is2, err := s.RotateClientConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenEnvelope(b.Seal(), is2.PairCode, testIter, testIter); !errors.Is(err, ErrSealOpen) {
		t.Fatalf("旧文件应已失效: %v", err)
	}
	b2, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenEnvelope(b2.Seal(), is2.PairCode, testIter, testIter); err != nil {
		t.Fatalf("新文件应能解开: %v", err)
	}
	if b2.Seal().KDF.Salt == b.Seal().KDF.Salt {
		t.Fatal("每次封包 salt 都是随机的")
	}
}

func TestOpenEnvelopeRejectsTamperAndDowngrade(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	b, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.ClientConfig(ctx)
	open := func(e Envelope, min, max int) error {
		_, err := OpenEnvelope(e, is.PairCode, min, max)
		return err
	}
	if err := open(b.Seal(), testIter, testIter); err != nil {
		t.Fatal(err)
	}
	// 改密文
	bad := b.Seal()
	raw, _ := b64.DecodeString(bad.Data)
	raw[len(raw)/2] ^= 0xff
	bad.Data = b64.EncodeToString(raw)
	if !errors.Is(open(bad, testIter, testIter), ErrSealOpen) {
		t.Fatal("改密文应解不开")
	}
	// 改 salt
	bad = b.Seal()
	salt, _ := b64.DecodeString(bad.KDF.Salt)
	salt[0] ^= 0xff
	bad.KDF.Salt = b64.EncodeToString(salt)
	if !errors.Is(open(bad, testIter, testIter), ErrSealOpen) {
		t.Fatal("改 salt 应解不开")
	}
	for name, e := range map[string]Envelope{
		"算法":    {KDF: KDFParams{Alg: "scrypt", Iterations: testIter, Salt: b.Seal().KDF.Salt}, Data: b.Seal().Data},
		"坏salt": {KDF: KDFParams{Alg: SealKDF, Iterations: testIter, Salt: "!!"}, Data: b.Seal().Data},
		"短data": {KDF: b.Seal().KDF, Data: b64.EncodeToString([]byte("short"))},
	} {
		if !errors.Is(open(e, testIter, testIter), ErrSealOpen) {
			t.Fatalf("%s 应解不开", name)
		}
	}
	if !errors.Is(open(b.Seal(), testIter+1, testIter+10), ErrSealOpen) {
		t.Fatal("迭代次数低于下限应拒")
	}
	if !errors.Is(open(b.Seal(), 1, testIter-1), ErrSealOpen) {
		t.Fatal("迭代次数高于上限应拒")
	}
}

func TestSealUsesFreshIVAndSalt(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	a, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Data == b.Data {
		t.Fatal("每次应换 iv/密文")
	}
	if a.KDF.Salt == b.KDF.Salt {
		t.Fatal("每次应换 salt")
	}
}

func TestImportCodeMatchesFrontendFormat(t *testing.T) {
	// 与前端 buildClientImportCode 的字段顺序和 encodeURIComponent 转义一致
	got := ImportCode("0123456789abcdef0123456789abcdef", "客厅 & 书房", "192.168.5.1", 3036, "https://box.example.com:8443/p/", "00ff00ff00ff00ff")
	want := "openbox://import?v=2&r=0123456789abcdef0123456789abcdef&n=%E5%AE%A2%E5%8E%85%20%26%20%E4%B9%A6%E6%88%BF&lan=192.168.5.1&port=3036&pub=https%3A%2F%2Fbox.example.com%3A8443%2Fp%2F&p=00ff00ff00ff00ff"
	if got != want {
		t.Fatalf("\n得到 %s\n想要 %s", got, want)
	}
	// 没有 pub 就不带;lan 为空仍带 lan=
	got = ImportCode("r", "Open-Box", "", 80, "", "n0nce")
	if got != "openbox://import?v=2&r=r&n=Open-Box&lan=&port=80&p=n0nce" {
		t.Fatalf("没有 pub / lan: %s", got)
	}
	// 能被标准库还原
	u, err := url.Parse(ImportCode("r", "a b+c/d", "10.0.0.1", 1, "http://h/", "n0nce"))
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); q.Get("n") != "a b+c/d" || q.Get("pub") != "http://h/" || q.Get("p") != "n0nce" || q.Get("v") != "2" || u.Host != "import" {
		t.Fatalf("还原: %v %s", q, u.Host)
	}
	// encodeURIComponent 不转义的符号
	if escapeComponent("-_.!~*'()") != "-_.!~*'()" || escapeComponent("a/b?c=d#e") != "a%2Fb%3Fc%3Dd%23e" {
		t.Fatal("转义集合不对")
	}
}

func TestExportFileAcceptsRawInput511(t *testing.T) {
	s := fileSvc(t)
	// 511 实测:lan / publicBase 不校验、不 trim,原样进导入码。
	for _, c := range [][2]string{
		{"a b", ""}, {"1.2.3.4&x=1", ""}, {strings.Repeat("a", 254), ""},
		{"", "ftp://h/"}, {"", "::::"}, {"fe80::1", "http://1.2.3.4:3036/"},
	} {
		if _, err := s.ExportFile(context.Background(), c[0], c[1]); err != nil {
			t.Errorf("%v 应被接受: %v", c, err)
		}
	}
}

// 没有接生成器时导出报 ErrClientBuildUnavailable(接口据此回 503),不会写出半个文件。
func TestExportFileWithoutBuilder(t *testing.T) {
	s := fileSvc(t)
	s.BuildClient = nil
	if _, err := s.ExportFile(context.Background(), "", ""); !errors.Is(err, ErrClientBuildUnavailable) {
		t.Fatalf("应报 ErrClientBuildUnavailable,得到 %v", err)
	}
}
