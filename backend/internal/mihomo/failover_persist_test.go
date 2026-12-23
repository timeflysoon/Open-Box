package mihomo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPersistFailoverSelectionReordersAndCollectsSelections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mihomo.yaml")
	cfg := map[string]any{
		"mode": "rule",
		"proxies": []any{
			map[string]any{"name": "a", "type": "ss"},
			map[string]any{"name": "b", "type": "ss"},
		},
		"proxy-groups": []any{
			map[string]any{"name": "G", "type": "select", "proxies": []any{"__fo:g:L1", "b", "REJECT"}},
			map[string]any{"name": "Other", "type": "select", "proxies": []any{"x", "y"}},
			map[string]any{"name": "Auto", "type": "url-test", "proxies": []any{"x", "y"}},
			map[string]any{"name": "__fo:g:L1", "type": "select", "proxies": []any{"n1", "n2"}},
		},
	}
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	updates, err := PersistFailoverSelection(path, "G", "b")
	if err != nil {
		t.Fatal(err)
	}
	// 所有 select 组的第一选择都会汇总进快照更新表;url-test 不参与。
	want := map[string]any{"G": "b", "Other": "x", "__fo:g:L1": "n1"}
	if !reflect.DeepEqual(updates, want) {
		t.Fatalf("updates=%v want=%v", updates, want)
	}
	after, _ := os.ReadFile(path)
	parsed, err := ParseYAML(after)
	if err != nil {
		t.Fatal(err)
	}
	groups := parsed["proxy-groups"].([]any)
	g0 := groups[0].(map[string]any)
	gotProxies := g0["proxies"].([]any)
	if len(gotProxies) != 3 || gotProxies[0] != "b" || gotProxies[1] != "__fo:g:L1" || gotProxies[2] != "REJECT" {
		t.Fatalf("G 组成员顺序不对: %v", gotProxies)
	}
	// 其它段落 / 组保持不变
	if parsed["mode"] != "rule" {
		t.Fatalf("顶层其它字段丢了: %v", parsed)
	}
	if got := groups[1].(map[string]any)["proxies"].([]any); len(got) != 2 || got[0] != "x" {
		t.Fatalf("其它组不应变: %v", got)
	}

	// 已经在第一位:不再重写文件
	if err := os.WriteFile(path, after, 0o600); err != nil {
		t.Fatal(err)
	}
	before := append([]byte{}, after...)
	if _, err := PersistFailoverSelection(path, "G", "b"); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != string(before) {
		t.Fatalf("目标已在第一位不应重写文件")
	}
}

func TestPersistFailoverSelectionRejectsMissingGroupOrTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mihomo.yaml")
	raw := []byte(`{"proxy-groups":[{"name":"G","type":"select","proxies":["a","b"]},{"name":"Auto","type":"url-test","proxies":["a","b"]}]}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ group, target string }{
		{"G", "missing"},
		{"Nope", "a"},
		{"Auto", "a"},
	} {
		if _, err := PersistFailoverSelection(path, tc.group, tc.target); err == nil {
			t.Errorf("%v 应报错(不误持久化)", tc)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(raw) {
			t.Fatalf("%v 失败时不应改文件: %s", tc, after)
		}
	}
}

func TestPersistFailoverSelectionParsesYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mihomo.yaml")
	raw := "proxy-groups:\n  - name: G\n    type: select\n    proxies:\n      - a\n      - b\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	updates, err := PersistFailoverSelection(path, "G", "b")
	if err != nil {
		t.Fatal(err)
	}
	if updates["G"] != "b" {
		t.Fatalf("updates=%v", updates)
	}
	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), `"proxies":["b","a"]`) {
		t.Fatalf("重写后 G 组应把 b 放第一位: %s", after)
	}
}

func TestSelectionsStoreMergeSnapshot(t *testing.T) {
	ss, st := newSelectionStore(t)
	if err := ss.Set(map[string]any{"A": "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.SetPending(map[string]any{"A": "pending", "B": "p"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.MergeSnapshot(map[string]any{"A": "n2", "C": "n3", "坏值": 3}); err != nil {
		t.Fatal(err)
	}
	if got := ss.Get(); !reflect.DeepEqual(got, map[string]any{"A": "n2", "C": "n3"}) {
		t.Fatalf("快照合并结果不对: %v", got)
	}
	if got := ss.GetPending(); !reflect.DeepEqual(got, map[string]any{"A": "pending", "B": "p"}) {
		t.Fatalf("合并快照不应动待生效区: %v", got)
	}
	// 无变化 / 空更新不报错
	if err := ss.MergeSnapshot(map[string]any{"A": "n2"}); err != nil {
		t.Fatal(err)
	}
	if err := ss.MergeSnapshot(nil); err != nil {
		t.Fatal(err)
	}
	// 快照损坏:严格报错,不覆盖
	if err := st.PutSettingRaw("openbox/selections", "{bad"); err != nil {
		t.Fatal(err)
	}
	if err := ss.MergeSnapshot(map[string]any{"A": "n9"}); err == nil {
		t.Fatal("快照损坏时 MergeSnapshot 应报错")
	}
	if raw, _, _ := st.SettingRaw("openbox/selections"); raw != "{bad" {
		t.Fatalf("损坏快照不应被静默覆盖: %q", raw)
	}
}
