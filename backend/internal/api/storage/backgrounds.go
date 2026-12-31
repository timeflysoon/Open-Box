package storage

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/httpx"
	"github.com/timeflysoon/Open-Box/backend/internal/panelseed"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	backgroundSettingKey  = "config/custom-background-image"
	backgroundLocalPrefix = "local-image-"
	backgroundGalleryKey  = "background-gallery"
	backgroundDataPrefix  = "background-data-"
	maxBackgroundImages   = 20
	seedCreatedAtBase     = int64(1798436000000)
)

var (
	backgroundIDRe  = regexp.MustCompile(`^bg-[a-z0-9][a-z0-9_-]{3,55}$`)
	backgroundMimes = map[string]string{
		"image/png":  "png",
		"image/jpeg": "jpg",
		"image/webp": "webp",
		"image/gif":  "gif",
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
	Size      int    `json:"size"`
	CreatedAt int64  `json:"createdAt"`
}

type backgroundGalleryFile struct {
	Items []backgroundCustomMeta `json:"items"`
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
	OK                  bool                 `json:"ok"`
}

func seedBackgroundItems() (string, []backgroundItemView, error) {
	defaultID, list, err := panelseed.Backgrounds()
	if err != nil {
		return "", nil, err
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
	return defaultID, out, nil
}

func loadGalleryCustom(st *store.Store) ([]backgroundCustomMeta, error) {
	var f backgroundGalleryFile
	if _, err := st.Load(backgroundGalleryKey, &f); err != nil {
		return nil, err
	}
	if f.Items == nil {
		f.Items = []backgroundCustomMeta{}
	}
	return f.Items, nil
}

func saveGalleryCustom(st *store.Store, items []backgroundCustomMeta) error {
	return st.Save(backgroundGalleryKey, backgroundGalleryFile{Items: items})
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
	if _, seeds, err := seedBackgroundItems(); err != nil {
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
	id, present, err := h.resolveActiveBackgroundID()
	if err != nil {
		return "", err
	}
	if !present {
		defaultID, _, err := panelseed.Backgrounds()
		if err != nil {
			return "", err
		}
		return defaultID, nil
	}
	if id == "" {
		return "", nil
	}
	if _, ok, err := h.existingBackgroundItem(id); err != nil || !ok {
		return "", err
	}
	return id, nil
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

func decodeBackgroundImageDataURL(s string) (mime, ext string, size int, ok bool) {
	if !strings.HasPrefix(s, "data:image/") {
		return "", "", 0, false
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return "", "", 0, false
	}
	header := s[len("data:"):comma]
	semi := strings.LastIndexByte(header, ';')
	if semi < 0 || !strings.EqualFold(header[semi+1:], "base64") {
		return "", "", 0, false
	}
	mime = strings.ToLower(header[:semi])
	ext, ok = backgroundMimes[mime]
	if !ok {
		return "", "", 0, false
	}
	raw, err := base64.StdEncoding.DecodeString(s[comma+1:])
	if err != nil || len(raw) == 0 {
		return "", "", 0, false
	}
	return mime, ext, len(raw), true
}

func (h *handlers) createBackgroundItem(img string) (backgroundCustomMeta, error) {
	mime, ext, size, ok := decodeBackgroundImageDataURL(img)
	if !ok {
		return backgroundCustomMeta{}, errInvalidBackgroundMime
	}
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		return backgroundCustomMeta{}, err
	}
	_, seeds, err := seedBackgroundItems()
	if err != nil {
		return backgroundCustomMeta{}, err
	}
	if len(custom)+len(seeds) >= maxBackgroundImages {
		return backgroundCustomMeta{}, errBackgroundGalleryFull
	}
	now := time.Now().UnixMilli()
	var id string
	for attempt := 0; attempt < 8; attempt++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return backgroundCustomMeta{}, err
		}
		id = "bg-" + strconv.FormatInt(now, 10) + "-" + hex.EncodeToString(b[:])
		if !backgroundIDRe.MatchString(id) {
			continue
		}
		if _, exists, err := h.existingBackgroundItem(id); err != nil {
			return backgroundCustomMeta{}, err
		} else if !exists {
			break
		}
	}
	if !backgroundIDRe.MatchString(id) {
		return backgroundCustomMeta{}, errors.New("failed to allocate background image id")
	}
	meta := backgroundCustomMeta{ID: id, Name: "background." + ext, Mime: mime, Size: size, CreatedAt: now}
	if err := h.st.Save(backgroundDataPrefix+id, imageFile{Image: img}); err != nil {
		return backgroundCustomMeta{}, err
	}
	custom = append([]backgroundCustomMeta{meta}, custom...)
	if err := saveGalleryCustom(h.st, custom); err != nil {
		_ = h.st.Delete(backgroundDataPrefix + id)
		return backgroundCustomMeta{}, err
	}
	return meta, nil
}

func (h *handlers) setActiveBackground(id string) error {
	if err := h.st.PutSettingRaw(backgroundSettingKey, backgroundLocalPrefix+id); err != nil {
		return err
	}
	if dataURL, _, ok, err := h.backgroundDataURL(id); err != nil {
		return err
	} else if ok {
		if err := h.st.Save(imageName, imageFile{Image: dataURL}); err != nil {
			return err
		}
	}
	return nil
}

func (h *handlers) clearActiveBackground() error {
	if err := h.st.PutSettingRaw(backgroundSettingKey, ""); err != nil {
		return err
	}
	return h.st.Save(imageName, imageFile{Image: ""})
}

func (h *handlers) backgroundState() (backgroundListView, string, error) {
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		return backgroundListView{}, "", err
	}
	_, seeds, err := seedBackgroundItems()
	if err != nil {
		return backgroundListView{}, "", err
	}
	active, err := h.currentBackgroundID()
	if err != nil {
		return backgroundListView{}, "", err
	}
	view := backgroundListView{ActiveID: active, Items: backgroundViewItems(custom, seeds), MaxCount: maxBackgroundImages}
	customURL := ""
	if active != "" {
		customURL = backgroundLocalPrefix + active
	}
	return view, customURL, nil
}

func writeBackgroundState(w http.ResponseWriter, h *handlers, item *backgroundItemView) {
	view, customURL, err := h.backgroundState()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	out := backgroundMutationView{
		ActiveID: view.ActiveID, CustomBackgroundURL: customURL, Item: item,
		Items: view.Items, MaxCount: view.MaxCount, OK: true,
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
	if data, mime, found := panelseed.BackgroundData(id); found {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
		return
	}
	if _, found, err := h.existingBackgroundItem(id); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	} else if !found {
		httpx.Message(w, http.StatusNotFound, "背景图不存在")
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

func (h *handlers) createBackgroundHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Image json.RawMessage `json:"image"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxImageBody) {
		return
	}
	var img string
	if len(body.Image) == 0 || strings.TrimSpace(string(body.Image)) == "null" || json.Unmarshal(body.Image, &img) != nil || strings.TrimSpace(img) == "" {
		httpx.Message(w, http.StatusBadRequest, "image must be a non-empty string")
		return
	}
	meta, err := h.createBackgroundItem(img)
	if err != nil {
		if errors.Is(err, errInvalidBackgroundMime) {
			httpx.Message(w, http.StatusBadRequest, "invalid background image mime")
		} else if errors.Is(err, errBackgroundGalleryFull) {
			httpx.Message(w, http.StatusBadRequest, "背景图数量已达上限")
		} else {
			httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
		}
		return
	}
	if err := h.setActiveBackground(meta.ID); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
		return
	}
	item := customView(meta)
	writeBackgroundState(w, h, &item)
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
	writeBackgroundState(w, h, nil)
}

func (h *handlers) deleteBackground(w http.ResponseWriter, r *http.Request) {
	id, ok := backgroundPathID(r, "")
	if !ok {
		httpx.Message(w, http.StatusBadRequest, "无效的背景图 ID")
		return
	}
	if strings.HasPrefix(id, "bg-seed-") {
		httpx.Message(w, http.StatusBadRequest, "内置背景图不能删除")
		return
	}
	custom, err := loadGalleryCustom(h.st)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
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
	active, err := h.currentBackgroundID()
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "读取背景图失败: "+err.Error())
		return
	}
	custom = append(custom[:idx], custom[idx+1:]...)
	if err := saveGalleryCustom(h.st, custom); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "删除背景图失败: "+err.Error())
		return
	}
	_ = h.st.Delete(backgroundDataPrefix + id)
	if active == id {
		next := ""
		if len(custom) > 0 {
			next = custom[0].ID
		} else if _, seeds, err := seedBackgroundItems(); err == nil && len(seeds) > 0 {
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
	writeBackgroundState(w, h, nil)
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
	if _, _, _, isImage := decodeBackgroundImageDataURL(img); isImage {
		meta, err := h.createBackgroundItem(img)
		if err != nil {
			if errors.Is(err, errInvalidBackgroundMime) {
				httpx.Message(w, http.StatusBadRequest, "invalid background image mime")
			} else if errors.Is(err, errBackgroundGalleryFull) {
				httpx.Message(w, http.StatusBadRequest, "背景图数量已达上限")
			} else {
				httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
			}
			return
		}
		if err := h.setActiveBackground(meta.ID); err != nil {
			httpx.Error(w, http.StatusInternalServerError, "保存背景图失败: "+err.Error())
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "size": len(img)})
		return
	}
	if err := h.st.Save(imageName, imageFile{Image: img}); err != nil {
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
