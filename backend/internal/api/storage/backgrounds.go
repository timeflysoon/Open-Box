package storage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/panelseed"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	backgroundSettingKey  = "config/custom-background-image"
	backgroundLocalPrefix = "local-image-"
	backgroundGalleryKey  = "background-gallery"
	backgroundSeededKey   = "openbox/background-gallery-seeded"
	backgroundDataPrefix  = "background-data-"
	backgroundHiddenSeeds = "background-hidden-seeds"
	maxBackgroundImages   = 20
	seedCreatedAtBase     = int64(1798436000000)
)

var (
	backgroundIDRe  = regexp.MustCompile(`^bg-[a-z0-9][a-z0-9_-]{3,55}$`)
	backgroundMimes = map[string]string{
		"image/png":  "png",
		"image/jpeg": "jpg",
		"image/jpg":  "jpg",
		"image/webp": "webp",
		"image/gif":  "gif",
		"image/avif": "avif",
	}
	errInvalidBackgroundMime = errors.New("invalid background image mime")
	errBackgroundGalleryFull = errors.New("background gallery full")
)

type imageFile struct {
	Image string `json:"image"`
}

type backgroundCustomMeta struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Ext       string `json:"ext,omitempty"`
	Size      int    `json:"size"`
	Hash      string `json:"hash,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

type backgroundGalleryFile struct {
	ActiveID string                 `json:"activeId"`
	Items    []backgroundCustomMeta `json:"items"`
}

type backgroundHiddenSeedsFile struct {
	IDs []string `json:"ids"`
}

type backgroundItemView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int    `json:"size"`
	CreatedAt int64  `json:"createdAt"`
	URL       string `json:"url"`
}

type backgroundListView struct {
	ActiveID string               `json:"activeId"`
	Items    []backgroundItemView `json:"items"`
	MaxCount int                  `json:"maxCount"`
}

type backgroundMutationView struct {
	ActiveID            string               `json:"activeId"`
	CustomBackgroundURL string               `json:"customBackgroundURL"`
	Item                *backgroundItemView  `json:"item,omitempty"`
	Items               []backgroundItemView `json:"items"`
	MaxCount            int                  `json:"maxCount"`
	Deduplicated        bool                 `json:"deduplicated,omitempty"`
	OK                  bool                 `json:"ok"`
}

var (
	seedItemsOnce    sync.Once
	seedDefaultID    string
	seedItemsCached  []backgroundItemView
	seedItemsLoadErr error
)

func seedBackgroundItems() (string, []backgroundItemView, error) {
	seedItemsOnce.Do(func() {
		defaultID, list, err := panelseed.Backgrounds()
		if err != nil {
			seedItemsLoadErr = err
			return
		}
		out := make([]backgroundItemView, 0, len(list))
		for i, item := range list {
			data, mime, ok := panelseed.BackgroundData(item.ID)
			if !ok {
				continue
			}
			if mime == "" {
				mime = item.Mime
			}
			out = append(out, backgroundItemView{
				ID: item.ID, Name: item.Name, Mime: mime, Size: len(data),
				CreatedAt: seedCreatedAtBase - int64(i),
				URL:       "/api/background-images/" + item.ID,
			})
		}
		seedDefaultID, seedItemsCached = defaultID, out
	})
	out := make([]backgroundItemView, len(seedItemsCached))
	copy(out, seedItemsCached)
	return seedDefaultID, out, seedItemsLoadErr
}

func loadGalleryFile(st *store.Store) (backgroundGalleryFile, error) {
	var f backgroundGalleryFile
	if _, err := st.Load(backgroundGalleryKey, &f); err != nil {
		return backgroundGalleryFile{}, err
	}
	if f.Items == nil {
		f.Items = []backgroundCustomMeta{}
	}
	return f, nil
}

func saveGalleryFile(st *store.Store, f backgroundGalleryFile) error {
	if f.Items == nil {
		f.Items = []backgroundCustomMeta{}
	}
	return st.Save(backgroundGalleryKey, f)
}

func loadGalleryCustom(st *store.Store) ([]backgroundCustomMeta, error) {
	f, err := loadGalleryFile(st)
	if err != nil {
		return nil, err
	}
	return f.Items, nil
}

func saveGalleryCustom(st *store.Store, items []backgroundCustomMeta) error {
	f, err := loadGalleryFile(st)
	if err != nil {
		return err
	}
	f.Items = items
	return saveGalleryFile(st, f)
}

func loadHiddenSeeds(st *store.Store) (map[string]bool, error) {
	var f backgroundHiddenSeedsFile
	if _, err := st.Load(backgroundHiddenSeeds, &f); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(f.IDs))
	for _, id := range f.IDs {
		out[id] = true
	}
	return out, nil
}

func saveHiddenSeeds(st *store.Store, hidden map[string]bool) error {
	ids := make([]string, 0, len(hidden))
	for id := range hidden {
		ids = append(ids, id)
	}
	return st.Save(backgroundHiddenSeeds, backgroundHiddenSeedsFile{IDs: ids})
}

func (h *handlers) visibleSeedItems() (string, []backgroundItemView, error) {
	defaultID, seeds, err := seedBackgroundItems()
	if err != nil {
		return "", nil, err
	}
	hidden, err := loadHiddenSeeds(h.st)
	if err != nil {
		return "", nil, err
	}
	out := make([]backgroundItemView, 0, len(seeds))
	for _, item := range seeds {
		if !hidden[item.ID] {
			out = append(out, item)
		}
	}
	if len(out) > 0 && hidden[defaultID] {
		defaultID = out[0].ID
	}
	if len(out) == 0 {
		defaultID = ""
	}
	return defaultID, out, nil
}

func customView(m backgroundCustomMeta) backgroundItemView {
	return backgroundItemView{
		ID: m.ID, Name: m.Name, Mime: m.Mime, Size: m.Size, CreatedAt: m.CreatedAt,
		URL: "/api/background-images/" + m.ID,
	}
}

func backgroundViewItems(custom []backgroundCustomMeta, seeds []backgroundItemView) []backgroundItemView {
	out := make([]backgroundItemView, 0, len(custom)+len(seeds))
	for _, item := range custom {
		out = append(out, customView(item))
	}
	out = append(out, seeds...)
	return out
}

func (h *handlers) resolveActiveBackgroundID() (string, bool, error) {
	raw, ok, err := h.st.SettingRaw(backgroundSettingKey)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, backgroundLocalPrefix) {
		return "", true, nil
	}
	id := strings.TrimPrefix(raw, backgroundLocalPrefix)
	if id == "" {
		return "", true, nil
	}
	return id, true, nil
}

func (h *handlers) existingBackgroundItem(id string) (backgroundItemView, bool, error) {
	if _, seeds, err := h.visibleSeedItems(); err != nil {
		return backgroundItemView{}, false, err
	} else {
		for _, item := range seeds {
			if item.ID == id {
				return item, true, nil
			}
		}
	}
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		return backgroundItemView{}, false, err
	}
	for _, item := range custom {
		if item.ID == id {
			return customView(item), true, nil
		}
	}
	return backgroundItemView{}, false, nil
}

func (h *handlers) currentBackgroundID() (string, error) {
	if err := h.ensureBackgroundGallery(); err != nil {
		return "", err
	}
	f, err := loadGalleryFile(h.st)
	if err != nil {
		return "", err
	}
	id := f.ActiveID
	if id == "" {
		return "", nil
	}
	if _, ok, err := h.existingBackgroundItem(id); err != nil || !ok {
		return "", err
	}
	return id, nil
}

// ensureBackgroundGallery 把旧版只存自定义列表、当前背景另存 config 的状态迁到
// 上游 v0.1.530 的图库结构:选中项 activeId 记在 openbox/background-gallery,
// 首次迁移后写入 openbox/background-gallery-seeded=v1。
func (h *handlers) ensureBackgroundGallery() error {
	if raw, ok, err := h.st.SettingRaw(backgroundSeededKey); err != nil {
		return err
	} else if ok && strings.TrimSpace(raw) != "" {
		return nil
	}
	f, err := loadGalleryFile(h.st)
	if err != nil {
		return err
	}
	raw, present, err := h.st.SettingRaw(backgroundSettingKey)
	if err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	remoteURL := present && raw != "" && !strings.HasPrefix(raw, backgroundLocalPrefix)
	selectedLocal := ""
	if strings.HasPrefix(raw, backgroundLocalPrefix) {
		id := strings.TrimPrefix(raw, backgroundLocalPrefix)
		if id != "" {
			if _, exists, err := h.existingBackgroundItem(id); err != nil {
				return err
			} else if exists {
				selectedLocal = id
			}
		}
	}
	if f.ActiveID == "" {
		if remoteURL {
			f.ActiveID = ""
		} else if selectedLocal != "" {
			f.ActiveID = selectedLocal
		} else {
			defaultID, _, err := h.visibleSeedItems()
			if err != nil {
				return err
			}
			f.ActiveID = defaultID
		}
	}
	if err := saveGalleryFile(h.st, f); err != nil {
		return err
	}
	if err := h.st.PutSettingRaw(backgroundSeededKey, "v1"); err != nil {
		return err
	}
	if f.ActiveID != "" && !remoteURL {
		return h.writeActiveBackground(f.ActiveID)
	}
	return nil
}

// writeActiveBackground 只同步 config/custom-background-image 与旧接口用的
// __background_image__ 原始值(上游 530 存裸 data URL,不是 JSON 对象)。
func (h *handlers) writeActiveBackground(id string) error {
	if err := h.st.PutSettingRaw(backgroundSettingKey, backgroundLocalPrefix+id); err != nil {
		return err
	}
	if dataURL, _, ok, err := h.backgroundDataURL(id); err != nil {
		return err
	} else if ok {
		if err := h.st.PutSettingRaw("__background_image__", dataURL); err != nil {
			return err
		}
	}
	return nil
}

func (h *handlers) backgroundDataURL(id string) (string, string, bool, error) {
	if data, mime, ok := panelseed.BackgroundData(id); ok {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), mime, true, nil
	}
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		return "", "", false, err
	}
	for _, item := range custom {
		if item.ID != id {
			continue
		}
		var f imageFile
		ok, err := h.st.Load(backgroundDataPrefix+id, &f)
		if err != nil {
			return "", "", false, err
		}
		if !ok || f.Image == "" {
			return "", "", false, nil
		}
		return f.Image, item.Mime, true, nil
	}
	return "", "", false, nil
}

var errBackgroundContentMismatch = errors.New("background content mismatch")

func detectImageMime(raw []byte) string {
	switch {
	case len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png"
	case len(raw) >= 3 && raw[0] == 0xff && raw[1] == 0xd8 && raw[2] == 0xff:
		return "image/jpeg"
	case len(raw) >= 6 && (string(raw[:6]) == "GIF87a" || string(raw[:6]) == "GIF89a"):
		return "image/gif"
	case len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		return "image/webp"
	case len(raw) >= 12 && string(raw[4:8]) == "ftyp":
		end := len(raw)
		if end > 40 {
			end = 40
		}
		brands := raw[8:end]
		if bytes.Contains(brands, []byte("avif")) || bytes.Contains(brands, []byte("avis")) {
			return "image/avif"
		}
	}
	return ""
}

func decodeBackgroundImageDataURL(s string) (mime, ext string, size int, raw []byte, err error) {
	if !strings.HasPrefix(s, "data:image/") {
		return "", "", 0, nil, errInvalidBackgroundMime
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return "", "", 0, nil, errInvalidBackgroundMime
	}
	header := s[len("data:"):comma]
	semi := strings.LastIndexByte(header, ';')
	if semi < 0 || !strings.EqualFold(header[semi+1:], "base64") {
		return "", "", 0, nil, errInvalidBackgroundMime
	}
	declared := strings.ToLower(header[:semi])
	ext, ok := backgroundMimes[declared]
	if !ok {
		return "", "", 0, nil, errInvalidBackgroundMime
	}
	raw, err = base64.StdEncoding.DecodeString(s[comma+1:])
	if err != nil || len(raw) == 0 {
		return "", "", 0, nil, errBackgroundContentMismatch
	}
	if declared == "image/jpg" {
		declared = "image/jpeg"
	}
	detected := detectImageMime(raw)
	if detected == "" || detected != declared {
		return "", "", 0, nil, errBackgroundContentMismatch
	}
	return declared, ext, len(raw), raw, nil
}

func (h *handlers) createBackgroundItem(img, name string) (backgroundItemView, bool, error) {
	mime, ext, size, raw, err := decodeBackgroundImageDataURL(img)
	if err != nil {
		return backgroundItemView{}, false, err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])

	// 相同图片(含默认图库)不重复占位置:返回已有那张,只切换为当前背景。
	if _, seeds, err := h.visibleSeedItems(); err != nil {
		return backgroundItemView{}, false, err
	} else {
		for _, item := range seeds {
			if data, _, ok := panelseed.BackgroundData(item.ID); ok {
				seedSum := sha256.Sum256(data)
				if hex.EncodeToString(seedSum[:]) == hash {
					return item, true, nil
				}
			}
		}
	}

	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		return backgroundItemView{}, false, err
	}
	for _, item := range custom {
		if item.Hash == hash {
			return customView(item), true, nil
		}
	}
	_, seeds, err := h.visibleSeedItems()
	if err != nil {
		return backgroundItemView{}, false, err
	}
	if len(custom)+len(seeds) >= maxBackgroundImages {
		return backgroundItemView{}, false, errBackgroundGalleryFull
	}
	now := time.Now().UnixMilli()
	var id string
	for attempt := 0; attempt < 8; attempt++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return backgroundItemView{}, false, err
		}
		id = "bg-" + strconv.FormatInt(now, 10) + "-" + hex.EncodeToString(b[:])
		if !backgroundIDRe.MatchString(id) {
			continue
		}
		if _, exists, err := h.existingBackgroundItem(id); err != nil {
			return backgroundItemView{}, false, err
		} else if !exists {
			break
		}
	}
	if !backgroundIDRe.MatchString(id) {
		return backgroundItemView{}, false, errors.New("failed to allocate background image id")
	}
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = "background." + ext
	}
	meta := backgroundCustomMeta{ID: id, Name: displayName, Mime: mime, Ext: ext, Size: size, Hash: hash, CreatedAt: now}
	if err := h.st.Save(backgroundDataPrefix+id, imageFile{Image: img}); err != nil {
		return backgroundItemView{}, false, err
	}
	custom = append([]backgroundCustomMeta{meta}, custom...)
	if err := saveGalleryCustom(h.st, custom); err != nil {
		_ = h.st.Delete(backgroundDataPrefix + id)
		return backgroundItemView{}, false, err
	}
	return customView(meta), false, nil
}

func (h *handlers) setActiveBackground(id string) error {
	if err := h.ensureBackgroundGallery(); err != nil {
		return err
	}
	f, err := loadGalleryFile(h.st)
	if err != nil {
		return err
	}
	f.ActiveID = id
	if err := saveGalleryFile(h.st, f); err != nil {
		return err
	}
	return h.writeActiveBackground(id)
}

func (h *handlers) clearActiveBackground() error {
	if err := h.ensureBackgroundGallery(); err != nil {
		return err
	}
	f, err := loadGalleryFile(h.st)
	if err != nil {
		return err
	}
	f.ActiveID = ""
	if err := saveGalleryFile(h.st, f); err != nil {
		return err
	}
	if err := h.st.PutSettingRaw(backgroundSettingKey, ""); err != nil {
		return err
	}
	return h.st.PutSettingRaw("__background_image__", "")
}

func (h *handlers) backgroundState() (backgroundListView, string, error) {
	if err := h.ensureBackgroundGallery(); err != nil {
		return backgroundListView{}, "", err
	}
	f, err := loadGalleryFile(h.st)
	if err != nil {
		return backgroundListView{}, "", err
	}
	custom := f.Items
	if custom == nil {
		custom = []backgroundCustomMeta{}
	}
	_, seeds, err := h.visibleSeedItems()
	if err != nil {
		return backgroundListView{}, "", err
	}
	active := ""
	if f.ActiveID != "" {
		for _, item := range seeds {
			if item.ID == f.ActiveID {
				active = f.ActiveID
				break
			}
		}
		if active == "" {
			for _, item := range custom {
				if item.ID == f.ActiveID {
					active = f.ActiveID
					break
				}
			}
		}
	}
	view := backgroundListView{ActiveID: active, Items: backgroundViewItems(custom, seeds), MaxCount: maxBackgroundImages}
	customURL := ""
	if active != "" {
		customURL = backgroundLocalPrefix + active
	}
	return view, customURL, nil
}

func writeBackgroundState(w http.ResponseWriter, h *handlers, item *backgroundItemView, deduplicated bool) {
	view, customURL, err := h.backgroundState()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	out := backgroundMutationView{
		ActiveID: view.ActiveID, CustomBackgroundURL: customURL, Item: item,
		Items: view.Items, MaxCount: view.MaxCount, Deduplicated: deduplicated, OK: true,
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (h *handlers) listBackgrounds(w http.ResponseWriter, _ *http.Request) {
	view, _, err := h.backgroundState()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, view)
}

func backgroundPathID(r *http.Request, suffix string) (string, bool) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/background-images/")
	if suffix != "" {
		if !strings.HasSuffix(rest, suffix) {
			return "", false
		}
		rest = strings.TrimSuffix(rest, suffix)
	}
	if rest == "" || strings.Contains(rest, "/") || !backgroundIDRe.MatchString(rest) {
		return "", false
	}
	return rest, true
}

func (h *handlers) getBackground(w http.ResponseWriter, r *http.Request) {
	id, ok := backgroundPathID(r, "")
	if !ok {
		httpx.Message(w, http.StatusBadRequest, "无效的背景图 ID")
		return
	}
	if _, found, err := h.existingBackgroundItem(id); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	} else if !found {
		httpx.Message(w, http.StatusNotFound, "背景图不存在")
		return
	}
	if data, mime, found := panelseed.BackgroundData(id); found {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
		return
	}
	dataURL, mime, ok, err := h.backgroundDataURL(id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	if !ok {
		httpx.Message(w, http.StatusNotFound, "背景图不存在")
		return
	}
	data, err := base64.StdEncoding.DecodeString(dataURL[strings.IndexByte(dataURL, ',')+1:])
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败")
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func writeBackgroundCreateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errInvalidBackgroundMime):
		httpx.Message(w, http.StatusBadRequest, "不支持的图片格式，请上传 JPG、PNG、WebP、GIF 或 AVIF 图片")
	case errors.Is(err, errBackgroundContentMismatch):
		httpx.Message(w, http.StatusBadRequest, "图片内容与格式不匹配")
	case errors.Is(err, errBackgroundGalleryFull):
		httpx.Message(w, http.StatusBadRequest, "背景图数量已达上限（最多 20 张），请先删除不需要的图片")
	default:
		httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
	}
}

func (h *handlers) createBackgroundHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Image json.RawMessage `json:"image"`
		Name  string          `json:"name"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxImageBody) {
		return
	}
	var img string
	if len(body.Image) == 0 || strings.TrimSpace(string(body.Image)) == "null" || json.Unmarshal(body.Image, &img) != nil || strings.TrimSpace(img) == "" {
		httpx.Message(w, http.StatusBadRequest, "image must be a non-empty string")
		return
	}
	item, deduplicated, err := h.createBackgroundItem(img, body.Name)
	if err != nil {
		writeBackgroundCreateError(w, err)
		return
	}
	if err := h.setActiveBackground(item.ID); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
		return
	}
	writeBackgroundState(w, h, &item, deduplicated)
}

func (h *handlers) activateBackground(w http.ResponseWriter, r *http.Request) {
	id, ok := backgroundPathID(r, "/active")
	if !ok {
		httpx.Message(w, http.StatusBadRequest, "无效的背景图 ID")
		return
	}
	if _, found, err := h.existingBackgroundItem(id); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	} else if !found {
		httpx.Message(w, http.StatusNotFound, "背景图不存在")
		return
	}
	if err := h.setActiveBackground(id); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
		return
	}
	writeBackgroundState(w, h, nil, false)
}

func (h *handlers) deleteBackground(w http.ResponseWriter, r *http.Request) {
	id, ok := backgroundPathID(r, "")
	if !ok {
		httpx.Message(w, http.StatusBadRequest, "无效的背景图 ID")
		return
	}
	_, allSeeds, err := seedBackgroundItems()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	isSeed := false
	for _, item := range allSeeds {
		if item.ID == id {
			isSeed = true
			break
		}
	}
	active, err := h.currentBackgroundID()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	if isSeed {
		hidden, err := loadHiddenSeeds(h.st)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
			return
		}
		if hidden[id] {
			httpx.Message(w, http.StatusNotFound, "背景图不存在")
			return
		}
		hidden[id] = true
		if err := saveHiddenSeeds(h.st, hidden); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
			return
		}
	} else {
		idx := -1
		for i := range custom {
			if custom[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			httpx.Message(w, http.StatusNotFound, "背景图不存在")
			return
		}
		custom = append(custom[:idx], custom[idx+1:]...)
		if err := saveGalleryCustom(h.st, custom); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
			return
		}
		_ = h.st.Delete(backgroundDataPrefix + id)
	}
	if active == id {
		next := ""
		if len(custom) > 0 {
			next = custom[0].ID
		} else if _, seeds, err := h.visibleSeedItems(); err == nil && len(seeds) > 0 {
			next = seeds[0].ID
		}
		if next == "" {
			if err := h.clearActiveBackground(); err != nil {
				httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
				return
			}
		} else if err := h.setActiveBackground(next); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
			return
		}
	}
	writeBackgroundState(w, h, nil, false)
}

func (h *handlers) getImage(w http.ResponseWriter, _ *http.Request) {
	f := imageFile{}
	_, err := h.st.Load(imageName, &f)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, f)
}

func (h *handlers) putImage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Image json.RawMessage `json:"image"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxImageBody) {
		return
	}
	var img string
	if len(body.Image) == 0 || strings.TrimSpace(string(body.Image)) == "null" || json.Unmarshal(body.Image, &img) != nil {
		httpx.Message(w, http.StatusBadRequest, "image must be a string")
		return
	}
	if img == "" {
		if err := h.clearActiveBackground(); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "size": 0})
		return
	}
	if _, _, _, _, decodeErr := decodeBackgroundImageDataURL(img); decodeErr == nil {
		item, _, err := h.createBackgroundItem(img, "")
		if err != nil {
			writeBackgroundCreateError(w, err)
			return
		}
		if err := h.setActiveBackground(item.ID); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "size": len(img)})
		return
	}
	if err := h.st.PutSettingRaw("__background_image__", img); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "size": len(img)})
}

func (h *handlers) deleteImage(w http.ResponseWriter, _ *http.Request) {
	if err := h.clearActiveBackground(); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}
