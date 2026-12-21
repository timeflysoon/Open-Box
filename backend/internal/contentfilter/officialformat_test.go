package contentfilter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 官方的 openbox/content-filter 是裸数组、文本随集合存在 text 里(真机:面板报
// 「cannot unmarshal array into Go value of type contentfilter.file」)。
// 这里按官方形状写进库,确认能读、文本留在行里、之后写回仍是官方形状。
func TestLoadOfficialArrayFormat(t *testing.T) {
	e := newEnv(t)
	official := []map[string]any{{
		"id": "off1", "name": "官方甲", "dialect": "surge", "enabled": true,
		"text": "[URL Rewrite]\n^https://a\\.com/ reject\n",
	}, {
		"id": "off2", "name": "官方乙", "dialect": "surge", "enabled": false,
	}}
	if err := e.st.Save(fileName, official); err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.List(ctx())
	if err != nil || len(l.Sets) != 2 || l.Sets[0].ID != "off1" || !l.Sets[0].Enabled {
		t.Fatalf("读官方数组失败: %+v %v", l, err)
	}
	src, err := e.svc.Source(ctx(), "off1")
	if err != nil || src != "[URL Rewrite]\n^https://a\\.com/ reject\n" {
		t.Fatalf("官方集合里的文本读不到: %q %v", src, err)
	}
	// 改动一次后仍能读,而且库里是裸数组
	if _, err := e.svc.SetEnabled(ctx(), "off2", true); err != nil {
		t.Fatal(err)
	}
	var back []map[string]any
	if ok, err := e.st.Load(fileName, &back); err != nil || !ok || len(back) != 2 {
		t.Fatalf("写回的不是官方的裸数组: %v %v %v", back, ok, err)
	}
	// 文本留在库里那一行,不另落文件
	if back[0]["text"] != "[URL Rewrite]\n^https://a\\.com/ reject\n" {
		t.Fatalf("写回后官方行里的 text 丢了: %v", back[0])
	}
	if ents, _ := os.ReadDir(e.dir); len(ents) != 0 {
		t.Fatalf("不该再写 <Dir> 文件: %v", ents)
	}
}

// 官方行里的 text / rules / scripts / 本包不认识的键,改一次启用状态、改一次文本后都不能丢。
func TestWriteBackKeepsOfficialFields(t *testing.T) {
	e := newEnv(t)
	rule := map[string]any{"id": "r-1", "action": "reject", "dialect": "surge", "pattern": "^https://a\\.com/", "params": map[string]any{"status": 200}}
	official := []map[string]any{{
		"id": "off1", "name": "官方甲", "dialect": "surge", "sourceUrl": "https://x/y", "enabled": true,
		"text": "[URL Rewrite]\n^https://a\\.com/ reject\n", "rules": []any{rule}, "hostnames": []string{"a.com"},
		"scripts": map[string]string{"h1": "console.log(1)"}, "updatedAt": "2026-11-01T00:00:00Z",
		"skippedScripts": 1, "skippedUnsupported": 2, "skippedRouting": 3, "skippedUnrepresentable": 4,
		"futureField": map[string]any{"k": "v"},
	}}
	if err := e.st.Save(fileName, official); err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.List(ctx())
	if err != nil || len(l.Sets) != 1 || l.Sets[0].RuleCount != 1 || l.Sets[0].Skipped != 10 {
		t.Fatalf("官方行读出来的计数不对: %+v %v", l.Sets, err)
	}
	if _, err := e.svc.SetEnabled(ctx(), "off1", false); err != nil {
		t.Fatal(err)
	}
	var back []map[string]json.RawMessage
	if _, err := e.st.Load(fileName, &back); err != nil || len(back) != 1 {
		t.Fatal(err, back)
	}
	for _, k := range []string{"text", "rules", "scripts", "hostnames", "futureField", "skippedUnsupported", "skippedRouting", "skippedUnrepresentable", "skippedScripts", "sourceUrl"} {
		if _, ok := back[0][k]; !ok {
			t.Fatalf("写回后丢了 %s: %v", k, back[0])
		}
	}
	if string(back[0]["enabled"]) != "false" {
		t.Fatalf("enabled 没写进去: %s", back[0]["enabled"])
	}
	// 重新保存(改了文本):规则重新分析,旧的「跳过」计数作废,未知键仍在
	nt := "[MITM]\nhostname = a.com\n[URL Rewrite]\n^https://b\\.com/ reject\n"
	if _, err := e.svc.Save(ctx(), SaveInput{ID: "off1", Name: "官方甲", Dialect: "surge", Text: &nt}); err != nil {
		t.Fatal(err)
	}
	back = nil
	if _, err := e.st.Load(fileName, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back[0]["futureField"]; !ok {
		t.Fatal("重新保存后未知键丢了")
	}
	for _, k := range skippedKeys {
		if _, ok := back[0][k]; !ok || string(back[0][k]) != "0" {
			t.Fatalf("重新分析后 %s 应为 0: %v", k, back[0])
		}
	}
	if src, _ := e.svc.Source(ctx(), "off1"); src != nt {
		t.Fatalf("文本没更新: %q", src)
	}
}

// main 早期把文本和结构化结果写在 <Dir>/<id>.txt / .json:读得到,第一次写入时迁进库里,文件随即删掉。
func TestMigrateLegacyFiles(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	txt := "[URL Rewrite]\n^https://a\\.com/ reject\n"
	_ = os.WriteFile(filepath.Join(e.dir, "old1.txt"), []byte(txt), 0o600)
	_ = os.WriteFile(filepath.Join(e.dir, "old1.json"), []byte(`{"id":"old1","name":"旧","dialect":"surge","hostnames":[],"rules":[{"id":"r1","dialect":"surge","pattern":"^a","action":"reject"}],"scripts":{}}`), 0o600)
	legacy := map[string]any{"sets": []map[string]any{{"id": "old1", "name": "旧", "dialect": "surge", "enabled": true}}}
	if err := e.st.Save(fileName, legacy); err != nil {
		t.Fatal(err)
	}
	if src, err := e.svc.Source(ctx(), "old1"); err != nil || src != txt {
		t.Fatalf("读不到旧文本: %q %v", src, err)
	}
	if _, err := e.svc.SetEnabled(ctx(), "old1", true); err != nil {
		t.Fatal(err)
	}
	var back []map[string]any
	if _, err := e.st.Load(fileName, &back); err != nil || back[0]["text"] != txt || back[0]["rules"] == nil {
		t.Fatalf("旧文件没迁进库: %v %v", back, err)
	}
	if ents, _ := os.ReadDir(e.dir); len(ents) != 0 {
		t.Fatalf("迁完应删旧文件: %v", ents)
	}
}

// 旧数据只有 <id>.txt、没有结构化结果:写回后原有计数不能归零。
func TestTextOnlyLegacyKeepsCounts(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dir, "old1.txt"), []byte("[URL Rewrite]\n^https://a\\.com/ reject\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{"sets": []map[string]any{{"id": "old1", "name": "旧", "dialect": "surge", "enabled": false, "ruleCount": 3, "scriptCount": 2}}}
	if err := e.st.Save(fileName, legacy); err != nil {
		t.Fatal(err)
	}
	// 连写两次:第二次读到的已经是迁进库里的行
	for _, on := range []bool{true, false} {
		l, err := e.svc.SetEnabled(ctx(), "old1", on)
		if err != nil || len(l.Sets) != 1 || l.Sets[0].RuleCount != 3 || l.Sets[0].ScriptCount != 2 {
			t.Fatalf("计数丢了: %+v %v", l.Sets, err)
		}
	}
}

// main 早期写的对象格式 {"sets":[...]} 仍然要能读。
func TestLoadLegacyObjectFormat(t *testing.T) {
	e := newEnv(t)
	legacy := map[string]any{"sets": []map[string]any{{"id": "old1", "name": "旧", "dialect": "surge", "enabled": true}}}
	if err := e.st.Save(fileName, legacy); err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.List(ctx())
	if err != nil || len(l.Sets) != 1 || l.Sets[0].ID != "old1" {
		t.Fatalf("读旧对象格式失败: %+v %v", l, err)
	}
}
