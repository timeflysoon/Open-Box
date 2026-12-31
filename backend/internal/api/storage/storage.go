// Package storage 实现前端的两个「持久化小仓库」:
//   - /api/storage:把浏览器 localStorage 里 config/ 开头的设置同步到后端,换浏览器也能保留;
//   - /api/background-image:自定义背景图(data URL)。
package storage

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	imageName = "background-image"

	managedPrefix = "config/"
	// 前端早期把登录状态也存进过 localStorage,现在会主动剔除;后端同样丢弃,不落盘。
	legacyAuthKey = "config/access-password-authenticated"

	maxSettingsBody = 4 << 20 // 4 MiB
	maxEntries      = 2000
	maxKeyBytes     = 256
	maxImageBody    = 12 << 20 // 12 MiB(data URL 含 base64 膨胀)
	imagePrefix     = "data:image/"
)

// Deps 是本分组的依赖。
type Deps struct{ Store *store.Store }

type handlers struct{ st *store.Store }

// Register 把本分组的接口挂到 mux 上。
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{st: d.Store}
	mux.HandleFunc("/api/storage", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:   h.getSettings,
		http.MethodPut:   h.putSettings,
		http.MethodPatch: h.patchSettings,
	}))
	mux.HandleFunc("/api/background-image", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:    h.getImage,
		http.MethodPut:    h.putImage,
		http.MethodDelete: h.deleteImage,
	}))
	mux.HandleFunc("/api/background-images", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:  h.listBackgrounds,
		http.MethodPost: h.createBackgroundHandler,
	}))
	mux.HandleFunc("/api/background-images/", httpx.Methods(map[string]http.HandlerFunc{
		http.MethodGet:    h.getBackground,
		http.MethodPut:    h.activateBackground,
		http.MethodDelete: h.deleteBackground,
	}))
}

func (h *handlers) getSettings(w http.ResponseWriter, _ *http.Request) {
	entries, err := loadSettings(h.st)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取设置失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, settingsFile{Entries: entries})
}

// putSettings 用请求里的快照整体替换已保存的设置(前端每次发送完整快照)。
// 不合规的条目(前缀不对、值不是字符串、键过长、遗留的登录状态键)直接丢弃而不是整体报错,
// 与前端 normalizeManagedStorageSnapshot 的做法一致。
const entriesBadMsg = "entries must be an object with string values"
const patchBadMsg = "entries must be an object with string values and removed must be an array of keys"

// parseStringMap 解析 entries 对象,要求每个值都是字符串(511 w1 口径)。
func parseStringMap(raw json.RawMessage) (map[string]any, bool) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	for _, v := range m {
		if _, ok := v.(string); !ok {
			return nil, false
		}
	}
	return m, true
}

func (h *handlers) putSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Entries json.RawMessage `json:"entries"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxSettingsBody) {
		return
	}
	entries, ok := parseStringMap(body.Entries)
	if !ok {
		httpx.Message(w, http.StatusBadRequest, entriesBadMsg)
		return
	}
	if len(entries) > maxEntries {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "设置条目过多")
		return
	}
	clean := make(map[string]string, len(entries))
	for k, v := range entries {
		if s, ok := cleanEntry(k, v); ok {
			clean[k] = s
		}
	}
	if err := saveSettings(h.st, clean); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存设置失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(clean)})
}

// patchSettings 对应 PATCH /api/storage:删除 removed 里的键并合并 entries(511 的 D4 口径)。
func (h *handlers) patchSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Entries json.RawMessage `json:"entries"`
		Removed json.RawMessage `json:"removed"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxSettingsBody) {
		return
	}
	entries := map[string]any{}
	if len(body.Entries) > 0 && strings.TrimSpace(string(body.Entries)) != "null" {
		m, ok := parseStringMap(body.Entries)
		if !ok {
			httpx.Message(w, http.StatusBadRequest, patchBadMsg)
			return
		}
		entries = m
	}
	removed := []string{}
	if len(body.Removed) > 0 && strings.TrimSpace(string(body.Removed)) != "null" {
		if err := json.Unmarshal(body.Removed, &removed); err != nil {
			httpx.Message(w, http.StatusBadRequest, patchBadMsg)
			return
		}
	}
	current, err := loadSettings(h.st)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取设置失败: "+err.Error())
		return
	}
	for _, k := range removed {
		delete(current, k)
	}
	for k, v := range entries {
		if s, ok := cleanEntry(k, v); ok {
			current[k] = s
		}
	}
	if err := saveSettings(h.st, current); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存设置失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "updated": len(entries), "removed": len(removed)})
}

// cleanEntry 判断一条设置能不能存:值是字符串、键以 config/ 开头且不超长、不是遗留的登录状态键。
func cleanEntry(k string, v any) (string, bool) {
	s, ok := v.(string)
	if !ok || !strings.HasPrefix(k, managedPrefix) || len(k) > maxKeyBytes || k == legacyAuthKey {
		return "", false
	}
	return s, true
}
