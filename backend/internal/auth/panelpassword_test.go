package auth

// 与官方面板共用密码:双写、接管、恢复出厂时的清理。
//
// 真机上的现场:openbox.sqlite 里 config/access-password 是 '1111'、enabled 是 true(LuCI 能显示),
// 而 main 因为只认 openbox/auth,既不认这个密码、又让 LuCI 显示「读不到密码」。这组用例就是锁这条链路。

import (
	"path/filepath"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

func openStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func mustRaw(t *testing.T, st *store.Store, key string) string {
	t.Helper()
	v, ok, err := st.SettingRaw(key)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("%s 应该存在", key)
	}
	return v
}

// 面板里设置密码后,官方那两行要跟着写好(LuCI「查看密码」读的就是它)。
func TestSetupMirrorsPanelPassword(t *testing.T) {
	m, _, dir := newMgr(t)
	if _, err := m.Setup("11111111"); err != nil {
		t.Fatal(err)
	}
	st := openStore(t, dir)
	if got := mustRaw(t, st, PanelPasswordKey); got != "11111111" {
		t.Fatalf("明文镜像 = %q,期望 11111111", got)
	}
	if got := mustRaw(t, st, PanelPasswordEnabledKey); got != "true" {
		t.Fatalf("启用开关 = %q,期望 true", got)
	}
}

// 改密码要同步覆盖镜像,不能留旧密码。
func TestChangePasswordUpdatesMirror(t *testing.T) {
	m, _, dir := newMgr(t)
	if _, err := m.Setup("11111111"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ChangePassword("11111111", "22222222", "c"); err != nil {
		t.Fatal(err)
	}
	if got := mustRaw(t, openStore(t, dir), PanelPasswordKey); got != "22222222" {
		t.Fatalf("改密后镜像 = %q,期望 22222222", got)
	}
}

// 官方版设过密码、本地没有 openbox/auth:启动时按官方密码重建哈希,密码不变、不用重新设置。
func TestAdoptPanelPasswordFromOfficialRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	st := openStore(t, dir)
	if err := st.PutSettingRaw(PanelPasswordKey, "1111"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw(PanelPasswordEnabledKey, "true"); err != nil {
		t.Fatal(err)
	}

	m, err := NewManager(st, WithIterations(1000))
	if err != nil {
		t.Fatal(err)
	}
	if !m.PasswordSet() {
		t.Fatal("应该接管官方面板保存的密码")
	}
	if _, err := m.Login("1111", "c"); err != nil {
		t.Fatalf("官方密码应该能登录: %v", err)
	}
	// 接管之后再启动一次,读的是本地哈希,仍然能登
	m2, err := NewManager(st, WithIterations(1000))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Login("1111", "c"); err != nil {
		t.Fatalf("重新加载后仍应能登录: %v", err)
	}
}

// 官方把访问密码关掉了(enabled=false):不接管,面板保持无需密码。
func TestAdoptSkipsDisabledPassword(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	st := openStore(t, dir)
	if err := st.PutSettingRaw(PanelPasswordKey, "1111"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw(PanelPasswordEnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(st, WithIterations(1000))
	if err != nil {
		t.Fatal(err)
	}
	if m.PasswordSet() {
		t.Fatal("官方已关闭访问密码时不应接管")
	}
}

// 恢复出厂:本地哈希和官方两行一起清掉,重启后不能再按官方密码把哈希重建回来。
func TestResetClearsPanelPassword(t *testing.T) {
	m, _, dir := newMgr(t)
	if _, err := m.Setup("11111111"); err != nil {
		t.Fatal(err)
	}
	if err := m.Reset(); err != nil {
		t.Fatal(err)
	}
	st := openStore(t, dir)
	if _, ok, err := st.SettingRaw(PanelPasswordKey); err != nil || ok {
		t.Fatalf("恢复出厂后 config/access-password 应该被删掉(ok=%v err=%v)", ok, err)
	}
	if _, ok, err := st.SettingRaw(PanelPasswordEnabledKey); err != nil || ok {
		t.Fatalf("恢复出厂后 config/access-password-enabled 应该被删掉(ok=%v err=%v)", ok, err)
	}
	m2, err := NewManager(st, WithIterations(1000))
	if err != nil {
		t.Fatal(err)
	}
	if m2.PasswordSet() {
		t.Fatal("恢复出厂后重新启动不应再接管出密码")
	}
}

// `openbox-panel password <db>` 读的就是这两个函数:有密码给原文,没设置过给 ok=false。
func TestPasswordFromDB(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	st := openStore(t, dir)
	if err := st.PutSettingRaw(PanelPasswordKey, "1111"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSettingRaw(PanelPasswordEnabledKey, "true"); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, store.DBFileName)

	pw, ok, err := PasswordFromDB(db)
	if err != nil || !ok || pw != "1111" {
		t.Fatalf("PasswordFromDB = (%q,%v,%v),期望 (1111,true,nil)", pw, ok, err)
	}

	// 库不在:按「还没设置」处理,不能报错(首次安装时 LuCI 会问这一句)
	if _, ok, err := PasswordFromDB(filepath.Join(dir, "missing.sqlite")); err != nil || ok {
		t.Fatalf("库不存在应返回 (false,nil),得到 (%v,%v)", ok, err)
	}

	// 关掉访问密码:不显示密码
	if err := st.PutSettingRaw(PanelPasswordEnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := PasswordFromDB(db); err != nil || ok {
		t.Fatalf("enabled=false 时应返回 (false,nil),得到 (%v,%v)", ok, err)
	}
}
