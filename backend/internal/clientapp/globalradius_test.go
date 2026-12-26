package clientapp

import (
	"context"
	"encoding/json"
	"testing"
)

func TestGlobalRadiusValues(t *testing.T) {
	s := newSvc(t, nil)
	set := func(corner, legacy *string) {
		t.Helper()
		for k, v := range map[string]*string{"config/corner-radius": corner, "config/global-radius": legacy} {
			if v == nil {
				if err := s.Store.DeleteSettingRaw(k); err != nil {
					t.Fatal(err)
				}
			} else if err := s.Store.PutSettingRaw(k, *v); err != nil {
				t.Fatal(err)
			}
		}
	}
	str := func(v string) *string { return &v }
	cases := []struct {
		name        string
		corner, leg *string
		want        int
	}{
		{"都没有", nil, nil, 16},
		{"新键 16", str("16"), nil, 16},
		{"新键 25", str("25"), nil, 25},
		{"四舍五入 17.6", str("17.6"), nil, 18},
		{"四舍五入 17.4", str("17.4"), nil, 17},
		{"最小 0", str("0"), nil, 0},
		{"负数夹 0", str("-5"), nil, 0},
		{"超上限夹 50", str("88"), nil, 50},
		{"空白", str(" 25 "), nil, 25},
		{"空串", str(""), nil, 16},
		{"非数字", str("abc"), nil, 16},
		{"NaN", str("NaN"), nil, 16},
		{"Inf", str("+Inf"), nil, 16},
		{"新键非法不回落旧键", str("abc"), str("20"), 16},
		{"旧键 15 归一", nil, str("15"), 16},
		{"旧键 16 归一", nil, str("16"), 16},
		{"旧键 15.0 归一", nil, str("15.0"), 16},
		{"旧键 18", nil, str("18"), 18},
		{"旧键 20", nil, str("20"), 20},
		{"旧键 17.6 四舍五入", nil, str("17.6"), 18},
		{"旧键超上限", nil, str("88"), 50},
		{"旧键非法", nil, str("bad"), 16},
	}
	for _, tc := range cases {
		set(tc.corner, tc.leg)
		if got := s.GlobalRadius(); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
	if got := (&Service{}).GlobalRadius(); got != 16 {
		t.Errorf("nil store: %d", got)
	}
}

func TestGlobalRadiusInBundleRegionsAndFingerprint(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	if err := s.Store.PutSettingRaw("config/corner-radius", "25"); err != nil {
		t.Fatal(err)
	}
	is, err := s.ClientConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b25, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := OpenEnvelope(b25.Seal(), is.PairCode, testIter, testIter)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(plain, &m); err != nil {
		t.Fatal(err)
	}
	if m["globalRadius"] != float64(25) {
		t.Fatalf("bundle globalRadius=%v", m["globalRadius"])
	}
	fp25 := m["fingerprint"]
	if err := s.Store.PutSettingRaw("config/corner-radius", "16"); err != nil {
		t.Fatal(err)
	}
	b16, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	plain16, err := OpenEnvelope(b16.Seal(), is.PairCode, testIter, testIter)
	if err != nil {
		t.Fatal(err)
	}
	var m16 map[string]any
	if err := json.Unmarshal(plain16, &m16); err != nil {
		t.Fatal(err)
	}
	if m16["globalRadius"] != float64(16) || m16["fingerprint"] != fp25 {
		t.Fatalf("globalRadius 不应进 fingerprint: r16=%v fp16=%v fp25=%v", m16["globalRadius"], m16["fingerprint"], fp25)
	}
	reg, err := s.Regions(ctx, is.RouterID)
	if err != nil {
		t.Fatal(err)
	}
	if reg.GlobalRadius != 16 {
		t.Fatalf("regions globalRadius=%d", reg.GlobalRadius)
	}
	if err := s.Store.PutSettingRaw("config/corner-radius", "33"); err != nil {
		t.Fatal(err)
	}
	reg, err = s.Regions(ctx, is.RouterID)
	if err != nil || reg.GlobalRadius != 33 {
		t.Fatalf("regions globalRadius=%d err=%v", reg.GlobalRadius, err)
	}
}
