package panelseed

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureBackgroundFilesCopiesDefaultGallery(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureBackgroundFiles(dir); err != nil {
		t.Fatal(err)
	}
	_, items, err := Backgrounds()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		data, err := os.ReadFile(filepath.Join(dir, "backgrounds", item.File))
		if err != nil {
			t.Fatalf("missing %s: %v", item.File, err)
		}
		embedded, _, ok := BackgroundData(item.ID)
		if !ok || len(data) != len(embedded) {
			t.Fatalf("%s size mismatch", item.File)
		}
	}
	// 已存在的文件不覆盖:改一个字节后再调用应保留改动。
	path := filepath.Join(dir, "backgrounds", items[0].File)
	if err := os.WriteFile(path, []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureBackgroundFiles(dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "custom" {
		t.Fatalf("existing file overwritten: %q", got)
	}
}
