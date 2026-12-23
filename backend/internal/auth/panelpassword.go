package auth

// 与官方面板共用同一个访问密码。
//
// 官方面板把密码明文存在 openbox.sqlite 的 app_storage 里,两行:
//
//	config/access-password          密码原文(裸字符串,不是 JSON)
//	config/access-password-enabled  true / false
//
// LuCI 的「查看密码」也读这两行(openwrt/bin/open-box 的 read_password →
// `bin/openbox-panel password <db>`)。main 早先只把 PBKDF2 哈希存在 openbox/auth,
// 两边不同源:官方设的密码登不进 main(报「密码错误」),main 设的密码在 LuCI 里
// 显示「读不到密码」。现在双写:
//
//   - 校验仍以 openbox/auth 里的哈希为准(明文不参与校验);
//   - 同时把明文镜像到官方那两行 —— 官方本来就这么存,LuCI 能看,切回官方版也能用;
//   - 启动时若只有官方那两行,就按它重建哈希(官方版的用户升级到 main 后密码不变)。
//
// 恢复出厂会两处一起删(见 Reset)。

import (
	"log/slog"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	// PanelPasswordKey 是官方面板存密码原文的行。
	PanelPasswordKey = "config/access-password"
	// PanelPasswordEnabledKey 是官方面板的「启用访问密码」开关。
	PanelPasswordEnabledKey = "config/access-password-enabled"
)

// mirrorPanelPassword 把密码原文写进官方那两行(先写它,再写本地的哈希)。
func (m *Manager) mirrorPanelPassword(st store.Backend, password string) error {
	if err := st.PutSettingRaw(PanelPasswordKey, password); err != nil {
		return err
	}
	return st.PutSettingRaw(PanelPasswordEnabledKey, "true")
}

// clearPanelPassword 删掉官方那两行(恢复出厂时用)。
func (m *Manager) clearPanelPassword() error {
	e1 := m.store.DeleteSettingRaw(PanelPasswordKey)
	e2 := m.store.DeleteSettingRaw(PanelPasswordEnabledKey)
	if e1 != nil {
		return e1
	}
	return e2
}

// adoptPanelPassword 在本地没有 openbox/auth 时,按官方面板保存的密码重建哈希。
//
// 这是「官方版建的密码,升级到 main 后还能用」的那一步:没有它,用户会看到首次设置弹窗,
// 而官方的密码还留在库里、LuCI 也能显示,看起来就像密码丢了。
func (m *Manager) adoptPanelPassword() error {
	pw, ok, err := m.store.SettingRaw(PanelPasswordKey)
	if err != nil {
		return err
	}
	if !ok || pw == "" {
		return nil
	}
	if enabled, has, err := m.store.SettingRaw(PanelPasswordEnabledKey); err != nil {
		return err
	} else if has && strings.EqualFold(strings.TrimSpace(enabled), "false") {
		// 官方面板把访问密码关掉了:不接管,面板保持「无需密码」
		return nil
	}
	// 不走 validatePassword:官方允许的密码长度不一定和 main 的规则一致,
	// 已有的密码不能因为规则差异被丢掉。容量上限仍然生效,避免拿超长串去做 60 万次 PBKDF2。
	if len(pw) > MaxPasswordBytes {
		slog.Warn("官方面板保存的访问密码过长,按未设置处理", "bytes", len(pw))
		return nil
	}
	if _, err := m.persist(pw); err != nil {
		return err
	}
	slog.Info("已按官方面板保存的访问密码初始化访问密码")
	return nil
}

// PasswordFromDB 读官方面板保存的密码原文,给 `openbox-panel password <db>` 用(只读)。
// 没设置过或已关闭返回 ok=false。
func PasswordFromDB(dbPath string) (string, bool, error) {
	pw, ok, err := store.ReadSettingFromFile(dbPath, PanelPasswordKey)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	pw = strings.TrimRight(pw, "\r\n")
	if pw == "" {
		return "", false, nil
	}
	if enabled, has, err := store.ReadSettingFromFile(dbPath, PanelPasswordEnabledKey); err != nil {
		return "", false, err
	} else if has && strings.EqualFold(strings.TrimSpace(enabled), "false") {
		return "", false, nil
	}
	return pw, true, nil
}

// AccessPasswordEnabled 报告访问密码保护是否处于开启状态(passwordAuthEnabled)。
// 已设置密码但官方 config/access-password-enabled 为 false 时返回 false;
// 没有该设置行时按已设置密码即开启处理。
func (m *Manager) AccessPasswordEnabled() bool {
	if !m.PasswordSet() {
		return false
	}
	enabled, ok, err := m.store.SettingRaw(PanelPasswordEnabledKey)
	if err != nil || !ok {
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(enabled), "false")
}
