package clientapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
)

func fakeSnapshot() contentfilter.Snapshot {
	return contentfilter.Snapshot{
		SHA256: "abc123", Size: 77, Version: 1,
		Hostnames: []string{}, Rules: []contentfilter.Rule{}, Scripts: map[string]string{},
		Sets: []contentfilter.SetMeta{
			{ID: "cf1", Name: "去广告", Dialect: "surge", RuleCount: 2, ScriptCount: 1},
			{ID: "cf2", Name: "重写", Dialect: "quantumultx", RuleCount: 1},
		},
	}
}

func openPlain(t *testing.T, env Envelope, is Issue) map[string]json.RawMessage {
	t.Helper()
	plain, err := OpenEnvelope(env, is.PairCode, testIter, testIter)
	if err != nil {
		t.Fatalf("配对码应能解开: %v", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(plain, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestExportCarriesContentFilterSnapshot(t *testing.T) {
	s := fileSvc(t)
	s.ContentFilter = func(context.Context) (contentfilter.Snapshot, error) { return fakeSnapshot(), nil }
	ctx := context.Background()
	b, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.ClientConfig(ctx)
	plain, err := OpenEnvelope(b.Seal(), is.PairCode, testIter, testIter)
	if err != nil {
		t.Fatal(err)
	}
	var p ClientBundle
	if err := json.Unmarshal(plain, &p); err != nil {
		t.Fatal(err)
	}
	if p.Format != ClientBundleFormat || p.Version != ClientBundleVersion || p.Config == nil {
		t.Fatalf("原有内容不该变: %+v", p)
	}
	cf, ok := p.ContentFilter.(map[string]any)
	if !ok || cf["sha256"] != "abc123" || cf["size"] != float64(77) {
		t.Fatalf("快照: %#v", p.ContentFilter)
	}
	if _, has := cf["document"]; !has {
		t.Fatalf("导出 bundle 的 contentFilter 应带 document: %#v", cf)
	}
	sets, _ := cf["sets"].([]any)
	if len(sets) != 2 {
		t.Fatalf("sets: %#v", cf["sets"])
	}
	if got := sets[0].(map[string]any); got["id"] != "cf1" || got["name"] != "去广告" || got["dialect"] != "surge" || got["ruleCount"] != float64(2) || got["scriptCount"] != float64(1) {
		t.Fatalf("第一份: %#v", got)
	}
}

func TestPayloadEmptySnapshotIsEmptyArrayNotNull(t *testing.T) {
	s := fileSvc(t)
	s.ContentFilter = func(context.Context) (contentfilter.Snapshot, error) {
		return contentfilter.Snapshot{SHA256: "e3b0", Size: 0, Sets: []contentfilter.SetMeta{}, Scripts: map[string]string{}}, nil
	}
	b, err := s.ExportFile(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.ClientConfig(context.Background())
	var raw struct {
		Sets json.RawMessage `json:"sets"`
	}
	if err := json.Unmarshal(openPlain(t, b.Seal(), is)["contentFilter"], &raw); err != nil || string(raw.Sets) != "[]" {
		t.Fatalf("%s %v", raw.Sets, err)
	}
}

func TestContentFilterTooLargePropagates(t *testing.T) {
	s := fileSvc(t)
	s.ContentFilter = func(context.Context) (contentfilter.Snapshot, error) {
		return contentfilter.Snapshot{}, &contentfilter.TooLargeError{Size: 5 << 20, Max: 2 << 20}
	}
	_, err := s.ExportFile(context.Background(), "", "")
	var tl *ContentFilterTooLargeError
	if !errors.As(err, &tl) {
		t.Fatalf("%v", err)
	}
}

func TestContentFilterErrorPropagates(t *testing.T) {
	s := fileSvc(t)
	boom := errors.New("boom")
	s.ContentFilter = func(context.Context) (contentfilter.Snapshot, error) { return contentfilter.Snapshot{}, boom }
	if _, err := s.ExportFile(context.Background(), "", ""); !errors.Is(err, boom) {
		t.Fatalf("%v", err)
	}
}

// 511 bundle 外形:导出文件的 contentFilter.document 是 JSON 字符串、background 带 base64 data;
// token/公开配置只给元数据(无 document / 无 data);fingerprint 不计 background.data。
func TestBundle511ContentFilterBackgroundShapes(t *testing.T) {
	s := fileSvc(t)
	body := `{"hostnames":["a.com"],"rules":[],"scripts":{},"version":1}`
	s.ContentFilter = func(context.Context) (contentfilter.Snapshot, error) { return fakeSnapshot(), nil }
	s.ContentFilterBuilt = func(context.Context) (*contentfilter.Built, error) {
		return &contentfilter.Built{Body: []byte(body)}, nil
	}
	png := []byte("\x89PNG\r\n\x1a\nfake")
	if err := s.Store.Save(backgroundFile, map[string]string{"image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	exp, err := s.ExportFile(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	is, _ := s.ClientConfig(ctx)
	m := openPlain(t, exp.Seal(), is)
	var cf map[string]any
	if err := json.Unmarshal(m["contentFilter"], &cf); err != nil {
		t.Fatal(err)
	}
	if doc, ok := cf["document"].(string); !ok || doc != body {
		t.Fatalf("导出 contentFilter.document 应是 JSON 字符串: %#v", cf["document"])
	}
	if !strings.Contains(string(m["contentFilter"]), `"sets":[{"id":"cf1","name":"去广告"`) {
		t.Fatalf("contentFilter.sets 应保持 SetMeta 字段顺序(id,name,dialect…): %s", m["contentFilter"])
	}
	var expView map[string]any
	json.Unmarshal(m["view"], &expView)
	expBG, _ := expView["background"].(map[string]any)
	if expBG["data"] != base64.StdEncoding.EncodeToString(png) {
		t.Fatalf("导出 background 应带 data: %#v", expBG)
	}

	tok, err := s.clientBundle(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	rawCF, _ := json.Marshal(tok.ContentFilter)
	if strings.Contains(string(rawCF), "document") || !strings.Contains(string(rawCF), `"sha256":"abc123"`) {
		t.Fatalf("token bundle contentFilter 只应是元数据: %s", rawCF)
	}
	tokPlain, err := marshalClientBundle(tok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tokPlain), `"contentFilter":{"hostnames":[`+`],"sets":[{"id":"cf1","name":"去广告"`) {
		t.Fatalf("token bundle contentFilter 顶层键应字典序、sets 保持 SetMeta 字段顺序: %.300s", tokPlain)
	}
	tokBG, _ := tok.View["background"].(map[string]any)
	if _, has := tokBG["data"]; has {
		t.Fatalf("token bundle background 不该带 data: %#v", tokBG)
	}
	for _, k := range []string{"blur", "transparent", "version"} {
		if _, has := tokBG[k]; !has {
			t.Fatalf("token bundle background 缺 %s: %#v", k, tokBG)
		}
	}
	// 指纹忽略 background.data
	a, b := tok, tok
	va := map[string]any{}
	for k, v := range tok.View {
		va[k] = v
	}
	va["background"] = map[string]any{"version": "v1", "transparent": 0, "blur": 0, "data": "AAAA"}
	va2 := map[string]any{}
	for k, v := range tok.View {
		va2[k] = v
	}
	va2["background"] = map[string]any{"version": "v1", "transparent": 0, "blur": 0, "data": "BBBB"}
	a.View, b.View = va, va2
	if fingerprintOf(a) != fingerprintOf(b) {
		t.Fatal("fingerprint 不应受 background.data 影响")
	}
}
