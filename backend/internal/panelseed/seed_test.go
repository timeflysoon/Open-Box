package panelseed

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// 随包快照必须保持 526 的默认外观:这几个值是面板「前端面板」页签上看得见的默认值,
// 改动它们等于改默认外观,测试盯住它们。上游 526 新装默认开启面板背景。
func TestDefaultEntriesMatchUpstream509(t *testing.T) {
	e, err := DefaultEntries()
	if err != nil {
		t.Fatalf("读随包默认设置失败: %v", err)
	}
	want := map[string]string{
		"config/corner-radius":              "16",
		"config/dashboard-transparent":      "75",
		"config/blur-intensity":             "7",
		"config/theme-mode":                 "system",
		"config/custom-background-enabled":  "true",
		"config/custom-background-image":    "local-image-1788361724032",
		"config/use-large-proxy-group-icon": "true",
	}
	for k, v := range want {
		if got, ok := e[k]; !ok || got != v {
			t.Errorf("%s = %q(存在=%v),上游是 %q", k, got, ok, v)
		}
	}
	if len(e) != 81 {
		t.Errorf("随包默认设置应为 81 条(上游 80 条 + 面板背景开启),实际 %d", len(e))
	}
	for k := range e {
		if !strings.HasPrefix(k, SettingPrefix) || strings.HasPrefix(k, "config/access-") {
			t.Errorf("不该预置的 key: %s", k)
		}
	}
}

// 默认背景图必须是随包那张 JPEG,与上游 v0.1.526 的 background-image.txt 字节一致。
func TestDefaultBackgroundIsUpstreamJPEG(t *testing.T) {
	b := DefaultBackground()
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(b, prefix) {
		t.Fatalf("默认背景图不是 data:image/jpeg 开头: %.40q", b)
	}
	if len(b) < 30000 {
		t.Errorf("默认背景图只有 %d 字节,不像是随包那张", len(b))
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(b, prefix))
	if err != nil {
		t.Fatalf("默认背景图 base64 解码失败: %v", err)
	}
	const wantSHA256 = "77479b6de9584e4a904de9e9215179dd2e9b3da4ebdd0e648c79d01207a066e8"
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != wantSHA256 {
		t.Fatalf("默认背景图 SHA256 = %s,应为 526 随包值 %s", got, wantSHA256)
	}
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	return st
}

// 全新安装:config/* 全部写入,外加背景图那一行。
func TestSeedOnFreshInstall(t *testing.T) {
	st := newStore(t)
	n, err := Seed(st)
	if err != nil {
		t.Fatalf("Seed 失败: %v", err)
	}
	want, err := DefaultEntries()
	if err != nil {
		t.Fatal(err)
	}
	if n != len(want)+1 {
		t.Fatalf("写入 %d 行,应为 %d 行(设置 %d + 背景图 1)", n, len(want)+1, len(want))
	}
	rows, err := st.RawList(SettingPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(want) {
		t.Fatalf("库里 %d 条设置,应为 %d 条", len(rows), len(want))
	}
	if got := rows["config/corner-radius"]; got != "16" {
		t.Errorf("corner-radius 落库为 %q,应为 16", got)
	}
	if got := rows["config/dashboard-transparent"]; got != "75" {
		t.Errorf("dashboard-transparent 落库为 %q,应为 75", got)
	}
	if got := rows["config/custom-background-enabled"]; got != "true" {
		t.Errorf("custom-background-enabled 落库为 %q,应为 true", got)
	}
	if got := rows["config/custom-background-image"]; got != "local-image-1788361724032" {
		t.Errorf("custom-background-image 落库为 %q,应为 526 默认背景", got)
	}
	// 背景图:上游写裸 data URL(不是 JSON),main 读的时候自己兼容
	raw, ok, err := st.SettingRaw(BackgroundKey)
	if err != nil || !ok {
		t.Fatalf("背景图没写进去: ok=%v err=%v", ok, err)
	}
	if !strings.HasPrefix(raw, "data:image/jpeg;base64,") {
		t.Errorf("背景图不是裸 data URL: %.40q", raw)
	}
}

// 已经在用的安装:一条 config/* 都不许动(含用户自己删掉默认背景图的情况)。
func TestSeedSkipsExistingInstall(t *testing.T) {
	st := newStore(t)
	if err := st.PutSettingRaw("config/corner-radius", "15"); err != nil {
		t.Fatal(err)
	}
	n, err := Seed(st)
	if err != nil {
		t.Fatalf("Seed 失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("已有设置时不该写入,实际写了 %d 行", n)
	}
	rows, _ := st.RawList(SettingPrefix)
	if len(rows) != 1 || rows["config/corner-radius"] != "15" {
		t.Fatalf("已有设置被改动: %v", rows)
	}
	if _, ok, _ := st.SettingRaw(BackgroundKey); ok {
		t.Error("已有设置的安装不该被塞进默认背景图")
	}
}

// 连跑两次:第二次是空操作,值不变(幂等)。
func TestSeedIsIdempotent(t *testing.T) {
	st := newStore(t)
	if _, err := Seed(st); err != nil {
		t.Fatal(err)
	}
	if n, err := Seed(st); err != nil || n != 0 {
		t.Fatalf("第二次 Seed 应为空操作,得到 n=%d err=%v", n, err)
	}
	if err := st.PutSettingRaw("config/corner-radius", "20"); err != nil {
		t.Fatal(err)
	}
	if _, err := Seed(st); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.SettingRaw("config/corner-radius"); got != "20" {
		t.Errorf("用户改过的值被默认值盖掉了: %q", got)
	}
}

// 老安装(补充播种逻辑之前装的):没有背景图、透明度 / 模糊还是前端出厂值 → 补一次,
// 补完打标记;第二次不再动。
func TestRepairAddsDefaultBackgroundOnce(t *testing.T) {
	st := newStore(t)
	for k, v := range map[string]string{
		"config/dashboard-transparent": "90",
		"config/blur-intensity":        "10",
		"config/corner-radius":         "16",
	} {
		if err := st.PutSettingRaw(k, v); err != nil {
			t.Fatal(err)
		}
	}
	ok, err := Repair(st)
	if err != nil || !ok {
		t.Fatalf("Repair 应补一次: ok=%v err=%v", ok, err)
	}
	if _, has, _ := st.SettingRaw(BackgroundKey); !has {
		t.Fatal("背景图没补上")
	}
	if got, _, _ := st.SettingRaw("config/custom-background-image"); got == "" {
		t.Fatal("默认背景地址没写")
	}
	if got, _, _ := st.SettingRaw("config/custom-background-enabled"); got != "true" {
		t.Fatalf("默认背景开关应写成 true,实际 %q", got)
	}
	if got, _, _ := st.SettingRaw("config/dashboard-transparent"); got != "75" {
		t.Errorf("透明度应改成 75,实际 %q", got)
	}
	if got, _, _ := st.SettingRaw("config/blur-intensity"); got != "7" {
		t.Errorf("模糊应改成 7,实际 %q", got)
	}
	if _, done, _ := st.SettingRaw(RepairKey); !done {
		t.Error("没打标记,下次启动会再补一遍")
	}
	// 用户之后清掉背景,不会再被塞回来
	if err := st.DeleteSettingRaw(BackgroundKey); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw("config/custom-background-image", ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := Repair(st); ok || err != nil {
		t.Fatalf("第二次 Repair 应为空操作: ok=%v err=%v", ok, err)
	}
	if _, has, _ := st.SettingRaw(BackgroundKey); has {
		t.Error("清掉之后又被补回来了")
	}
}

// 用户调过的透明度 / 模糊不动,只补背景。
func TestRepairKeepsUserTunedValues(t *testing.T) {
	st := newStore(t)
	for k, v := range map[string]string{
		"config/dashboard-transparent": "60",
		"config/blur-intensity":        "20",
	} {
		if err := st.PutSettingRaw(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Repair(st); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.SettingRaw("config/dashboard-transparent"); got != "60" {
		t.Errorf("用户调过的透明度被改了: %q", got)
	}
	if got, _, _ := st.SettingRaw("config/blur-intensity"); got != "20" {
		t.Errorf("用户调过的模糊被改了: %q", got)
	}
	if _, has, _ := st.SettingRaw(BackgroundKey); !has {
		t.Error("背景图应该补上")
	}
}

// 已经有背景图的安装:一个字都不改。
func TestRepairSkipsWhenImagePresent(t *testing.T) {
	st := newStore(t)
	if err := st.PutSettingRaw(BackgroundKey, "data:image/png;base64,AAAA"); err != nil {
		t.Fatal(err)
	}
	if ok, err := Repair(st); ok || err != nil {
		t.Fatalf("已有背景图时不该动: ok=%v err=%v", ok, err)
	}
	if got, _, _ := st.SettingRaw(BackgroundKey); got != "data:image/png;base64,AAAA" {
		t.Errorf("背景图被覆盖了: %q", got)
	}
}
