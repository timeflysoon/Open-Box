package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/dnsfilter"
)

type fakeFilter struct {
	art     map[string]any
	key     string
	enabled bool
	ready   bool
}

func (f fakeFilter) CoreArtifact(context.Context, map[string]any) (map[string]any, string, bool, bool, error) {
	return f.art, f.key, f.enabled, f.ready, nil
}

func filterEnv(t *testing.T) (*env, dnsfilter.Settings, *dnsfilter.Artifact) {
	t.Helper()
	e := newEnv(t, System{})
	e.addSub(t, "A", twoNodes)
	s := dnsfilter.Default()
	s.Enabled = true
	s.Lists = []dnsfilter.List{{ID: "a", Name: "A", URL: "https://x/a", Enabled: true}}
	if _, err := e.prof.Patch(context.Background(), map[string]any{"dns": map[string]any{"filter": s.ToMap()}}); err != nil {
		t.Fatal(err)
	}
	p, err := dnsfilter.ParseList([]byte("||ads.test^\n@@||ok.ads.test^\n"))
	if err != nil {
		t.Fatal(err)
	}
	return e, s, dnsfilter.Compile(s, map[string]*dnsfilter.Parsed{"a": p})
}

func TestBuildPassesFilterArtifactToCore(t *testing.T) {
	e, s, art := filterEnv(t)
	e.gen.WithFilter(fakeFilter{art: art.ForCore("/data/rules"), key: dnsfilter.SettingsKey(s), enabled: true, ready: true})
	b, err := e.gen.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b.Config)
	for _, g := range art.Groups {
		if !strings.Contains(string(raw), g.Tag) {
			t.Errorf("配置里没有过滤规则集 %s", g.Tag)
		}
	}
	// 路径由 filepath.Join 拼出,Windows 上分隔符是反斜杠;JSON 里再转义一次,所以拿同样的方式生成期望值
	wantPath, _ := json.Marshal(filepath.Join("/data/rules", art.Groups[0].Tag+".srs"))
	if !strings.Contains(string(raw), strings.Trim(string(wantPath), `"`)) {
		t.Errorf("规则集路径不对,想要含 %s", wantPath)
	}
}

func TestBuildFilterNotReadyMatches511(t *testing.T) {
	e, s, _ := filterEnv(t)
	// 没接过滤来源(测试里才有的状态):沿用旧行为,生成时当作过滤没开,不报错。
	if b, err := e.gen.Build(context.Background()); err != nil {
		t.Fatalf("没接过滤来源不该报错: %v", err)
	} else if raw, _ := json.Marshal(b.Config); strings.Contains(string(raw), dnsfilter.TagPrefix) {
		t.Errorf("过滤没生效时配置里不该有过滤规则集")
	}
	// 511:接了过滤来源、档案开了过滤但名单还没按当前设置应用 → 生成配置直接报 ErrDNSFilterNotReady。
	e.gen.WithFilter(fakeFilter{key: dnsfilter.SettingsKey(s), enabled: true, ready: false})
	if _, err := e.gen.Build(context.Background()); !errors.Is(err, ErrDNSFilterNotReady) {
		t.Fatalf("还没按设置应用应报 ErrDNSFilterNotReady,实际 %v", err)
	}
	// 档案本身不能被改动(只是生成时当作关)
	prof, _ := e.prof.Get(context.Background())
	if !dnsFilterEnabled(prof) {
		t.Error("不该改动档案里的过滤开关")
	}
}
