package storage

// 面板设置的读写:与官方同一做法,一键一行存在 openbox.sqlite 的 app_storage 里,
// key 就是 config/xxx(不带 openbox/ 前缀),value 是字符串。官方版和自研版读写同一批行。
//
// main 早期把设置合并存成一行 openbox/web-settings(官方没有这个 key);读到它就一次性并进
// config/* 行并删掉,之后库里不再有它。同名的键按两边的 updated_at 取较新的。

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// legacySettingsName 是 main 早期的聚合行,只用于一次性迁移。
const legacySettingsName = "web-settings"

// legacySettingsKey 是聚合行在库里的完整 key(业务数据带 openbox/ 前缀)。
const legacySettingsKey = "openbox/" + legacySettingsName

type settingsFile struct {
	Entries map[string]string `json:"entries"`
}

// loadSettings 读面板设置。库里若还有 main 早期的聚合行,先把它里面的设置并进 config/* 行
// (同名的键取较新的一边,见 mergeLegacy)再删掉聚合行。
func loadSettings(st store.Backend) (map[string]string, error) {
	rows, err := st.RawList(managedPrefix)
	if err != nil {
		return nil, err
	}
	f := settingsFile{}
	found, err := st.Load(legacySettingsName, &f)
	if err != nil {
		return nil, err
	}
	if found {
		merged, err := mergeLegacy(st, rows, f.Entries)
		if err != nil {
			return nil, err
		}
		if err := st.ReplaceRawPrefix(managedPrefix, merged, nil); err != nil {
			return nil, err
		}
		if err := st.Delete(legacySettingsName); err != nil {
			return nil, err
		}
		rows = merged
	}
	out := make(map[string]string, len(rows))
	for k, v := range rows {
		// 值若恰好是 JSON 字符串字面量("...")就脱一层引号,其余原样
		if t := strings.TrimSpace(v); strings.HasPrefix(t, `"`) {
			var str string
			if json.Unmarshal([]byte(t), &str) == nil {
				v = str
			}
		}
		if s, ok := cleanEntry(k, v); ok {
			out[k] = s
		}
	}
	return out, nil
}

// mergeLegacy 把聚合行里的设置并进 config/* 行。只有一边有的键保留;两边都有时:
//   - config/* 行的 updated_at 晚于聚合行:那是之后切回官方版改的,用 config/* 行;
//   - 否则用聚合行:main 保存时只写聚合行,config/* 里的是更早的官方旧值。
//
// 时间相同(秒级精度)或读不懂时也用聚合行,避免把用户在 main 里改过的设置退回旧值。
func mergeLegacy(st store.Backend, rows, legacy map[string]string) (map[string]string, error) {
	rowTimes, err := st.RawUpdatedAt(managedPrefix)
	if err != nil {
		return nil, err
	}
	// 按前缀查会连带匹配到更长的 key,这里只取聚合行本身
	legacyTimes, err := st.RawUpdatedAt(legacySettingsKey)
	if err != nil {
		return nil, err
	}
	legacyAt, legacyOK := parseUpdatedAt(legacyTimes[legacySettingsKey])
	merged := make(map[string]string, len(rows)+len(legacy))
	for k, v := range rows {
		merged[k] = v
	}
	for k, v := range legacy {
		if _, ok := merged[k]; ok {
			rowAt, rowOK := parseUpdatedAt(rowTimes[k])
			if rowOK && legacyOK && rowAt.After(legacyAt) {
				continue
			}
		}
		if s, ok := cleanEntry(k, v); ok {
			merged[k] = s
		}
	}
	return merged, nil
}

// parseUpdatedAt 解析 updated_at:SQLite 的 CURRENT_TIMESTAMP(UTC)或 RFC 3339。
func parseUpdatedAt(s string) (time.Time, bool) {
	for _, layout := range []string{time.DateTime, time.RFC3339Nano} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// saveSettings 用 entries 整体替换面板设置行(前端每次发完整快照)。名字带 password 的已有行不动。
func saveSettings(st store.Backend, entries map[string]string) error {
	if err := st.ReplaceRawPrefix(managedPrefix, entries, hasPassword); err != nil {
		return err
	}
	return st.Delete(legacySettingsName)
}
