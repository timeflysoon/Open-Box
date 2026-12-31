package panelseed

import (
	"embed"
	"encoding/json"
	"fmt"
)

//go:embed defaults/backgrounds/manifest.json defaults/backgrounds/*.jpg defaults/backgrounds/*.png
var backgroundFiles embed.FS

type BackgroundItem struct {
	ID   string `json:"id"`
	File string `json:"file"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

type backgroundManifest struct {
	DefaultID string           `json:"defaultId"`
	Items     []BackgroundItem `json:"items"`
}

// Backgrounds returns the built-in background gallery and its default item.
func Backgrounds() (string, []BackgroundItem, error) {
	raw, err := backgroundFiles.ReadFile("defaults/backgrounds/manifest.json")
	if err != nil {
		return "", nil, err
	}
	var m backgroundManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", nil, fmt.Errorf("panelseed: invalid background manifest: %w", err)
	}
	if m.DefaultID == "" || len(m.Items) == 0 {
		return "", nil, fmt.Errorf("panelseed: empty background manifest")
	}
	return m.DefaultID, m.Items, nil
}

// BackgroundData returns one built-in image and its mime type.
func BackgroundData(id string) ([]byte, string, bool) {
	_, items, err := Backgrounds()
	if err != nil {
		return nil, "", false
	}
	for _, item := range items {
		if item.ID != id || item.File == "" || item.Mime == "" {
			continue
		}
		data, err := backgroundFiles.ReadFile("defaults/backgrounds/" + item.File)
		if err != nil {
			return nil, "", false
		}
		return data, item.Mime, true
	}
	return nil, "", false
}
