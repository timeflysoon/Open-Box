package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/api/storage"
	"github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/subs"
	"github.com/timeflysoon/Open-Box/backend/internal/subshare"
)

// 给真实备份服务接上分享与内容过滤,覆盖导入事务里全部数据种类。
func wireExtraBackupServices(e realEnv) {
	e.svc.Shares = &subshare.Service{Store: e.st}
	e.svc.ContentFilter = &contentfilter.Service{Store: e.st}
}

func rawSettings(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	rows, err := st.RawList("config/")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestImportTransactionRollsBackEverythingOnLateFailure(t *testing.T) {
	ctx := context.Background()
	src := newRealEnv(t)
	wireExtraBackupServices(src)
	if _, err := src.prof.Patch(ctx, map[string]any{"ipv6": true, "testUrl": "https://t.test/204"}); err != nil {
		t.Fatal(err)
	}
	name := "订阅一"
	r, err := src.subs.Create(ctx, subs.Input{Name: &name, Source: &subs.Source{Content: "trojan://pw1@h1.test:443#甲\ntrojan://pw2@h2.test:443#乙"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.groups.Save(ctx, []any{map[string]any{"id": "g1", "name": "我的组", "type": "selector", "mode": "static", "members": []any{"甲"}, "enabled": true}}); err != nil {
		t.Fatal(err)
	}
	pa := storage.Panel{Store: src.st}
	if err := pa.ReplaceSettings(ctx, map[string]string{"config/theme-mode": "dark"}); err != nil {
		t.Fatal(err)
	}
	if err := pa.SetBackgroundImage(ctx, "data:image/png;base64,AAAA"); err != nil {
		t.Fatal(err)
	}
	if err := src.svc.Shares.Replace(ctx, []subshare.Share{{ID: "sh1", Name: "分享", Token: strings.Repeat("a", 48), Enabled: true, SubscriptionIDs: []string{r.ID}, CreatedAt: 1, UpdatedAt: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := src.svc.ContentFilter.RestoreBackup(ctx, json.RawMessage(`[{"id":"r1","name":"规则","enabled":true,"text":"||example.com^"}]`)); err != nil {
		t.Fatal(err)
	}
	exported, err := src.svc.Export(ctx, Options{Subscriptions: true, ChainProxies: true, ClientRoutes: true, Servers: true})
	if err != nil {
		t.Fatal(err)
	}
	var file ImportFile
	if err := json.Unmarshal([]byte(jsonOf(t, exported)), &file); err != nil {
		t.Fatal(err)
	}

	dst := newRealEnv(t)
	wireExtraBackupServices(dst)
	// 先成功导入一次,让目标库里每个 key 都存在,便于让最后一步 background-image 的 UPDATE 失败。
	if _, err := dst.svc.Import(ctx, &file, subs.RestoreReplace); err != nil {
		t.Fatal(err)
	}
	before := mustExport(t, dst)
	beforeJSON := jsonOf(t, before)
	beforeSettings := rawSettings(t, dst.st)
	beforeCF, err := dst.svc.ContentFilter.BackupRaw(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.WithDB(dst.st.Dir(), func(db *sql.DB) error {
		_, e := db.Exec(`CREATE TRIGGER fail_bg BEFORE UPDATE ON app_storage
			WHEN NEW.key = '__background_image__'
			BEGIN SELECT RAISE(ABORT, 'bg write failed'); END;`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	dst.st.OnChange(func(name string) { seen = append(seen, name) })

	_, err = dst.svc.Import(ctx, &file, subs.RestoreReplace)
	var pe *PartialError
	if !errors.As(err, &pe) || !pe.RolledBack {
		t.Fatalf("应是已回滚的 PartialError,得到 %T %v", err, err)
	}
	if !strings.Contains(err.Error(), "已全部回滚") || !strings.Contains(err.Error(), "背景图") {
		t.Fatalf("错误信息应说明回滚与步骤: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("回滚后不应触发任何 OnChange: %v", seen)
	}
	if after := jsonOf(t, mustExport(t, dst)); after != beforeJSON {
		t.Fatalf("失败的导入不应改变任何数据\n前 %s\n后 %s", beforeJSON, after)
	}
	if got := rawSettings(t, dst.st); jsonOf(t, got) != jsonOf(t, beforeSettings) {
		t.Fatalf("面板设置行应全部回滚\n前 %v\n后 %v", beforeSettings, got)
	}
	if afterCF, err := dst.svc.ContentFilter.BackupRaw(ctx); err != nil || string(afterCF) != string(beforeCF) {
		t.Fatalf("内容过滤应回滚: err=%v 前 %s 后 %s", err, beforeCF, afterCF)
	}

	// 去掉触发器后可以正常导入并通知。
	if err := store.WithDB(dst.st.Dir(), func(db *sql.DB) error {
		_, e := db.Exec(`DROP TRIGGER fail_bg`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	seen = nil
	if _, err := dst.svc.Import(ctx, &file, subs.RestoreReplace); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 {
		t.Fatal("提交成功应触发 OnChange 通知")
	}
}

func TestImportTransactionPreservesPasswordsAndLegacySettingsAtomic(t *testing.T) {
	ctx := context.Background()
	e := newRealEnv(t)
	if err := e.st.PutSettingRaw("config/access-password", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutSettingRaw("config/theme-mode", "old"); err != nil {
		t.Fatal(err)
	}
	file := &ImportFile{
		Format: Format, Version: f64(1),
		Profile: map[string]any{"ipv6": true},
		Groups:  []any{},
		PanelSettings: map[string]any{
			"config/theme-mode": "new",
			// 密码键即使出现在文件里也应被忽略、不覆盖
			"config/access-password": "hacked",
		},
	}
	if _, err := e.svc.Import(ctx, file, ""); err != nil {
		t.Fatal(err)
	}
	if pw, ok, err := e.st.SettingRaw("config/access-password"); err != nil || !ok || pw != "secret" {
		t.Fatalf("密码行不应被备份导入改动: %q %v %v", pw, ok, err)
	}
	if theme, ok, err := e.st.SettingRaw("config/theme-mode"); err != nil || !ok || theme != "new" {
		t.Fatalf("主题应更新为 new: %q %v %v", theme, ok, err)
	}
}
