package singbox

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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
