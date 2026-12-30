package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// writeLegacyGeo 写一份旧布局(v1.1.581 及以前)的规则库目录:geodata.json + 散 .srs。
func writeLegacyGeo(t *testing.T, dir, version, date string, srs map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	geosite := 0
	for name := range srs {
		if len(name) >= 6 && name[:6] == "geoip-" {
			continue
		}
		geosite++
	}
	body := `{"version":"` + version + `","date":"` + date + `","counts":{"geosite":` + itoa(geosite) + `,"geoip":` + itoa(len(srs)-geosite) + `}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "geodata.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range srs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeNewGeo 写一份 526 布局(geodata.tar.gz + manifest.json)的规则库目录。
func writeNewGeo(t *testing.T, dir, version, date string, srs map[string]string) {
	t.Helper()
	src := t.TempDir()
	writeLegacyGeo(t, src, version, date, srs)
	if _, err := geodata.BuildFromDir(src, dir); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestMigrateLegacyGeoDir(t *testing.T) {
	newSrs := map[string]string{"geosite-cn.srs": "new-cn", "geosite-geo.srs": "new-geo"}
	const ver = "0683769f25b4b938e7242632837e846df546de38"
	setup := func(t *testing.T) (root, geoDir string) {
		t.Helper()
		root = t.TempDir()
		geoDir = filepath.Join(root, "panel", "server", "resources", "geodata")
		writeNewGeo(t, geoDir, ver, "2026-12-30T00:00:00Z", newSrs)
		return root, geoDir
	}
	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}

	t.Run("v1.1.582 还不删(--rollback 目标 v1.1.581 是旧布局,要靠旧目录)", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, ver, "2026-12-30", newSrs)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.582", true, nil) {
			t.Fatal("v1.1.582 不该删旧目录")
		}
		if !exists(old) {
			t.Fatal("旧目录应保留")
		}
	})

	t.Run("v1.1.583 起、新规则库校验通过、journal healthy 才删", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, ver, "2026-12-30", newSrs)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", true, nil) != true {
			t.Fatal("v1.1.583 应删旧目录")
		}
		if exists(old) {
			t.Fatal("旧目录应已删除")
		}
		if _, err := geodata.VerifyDir(geoDir); err != nil {
			t.Fatalf("新目录不该被动:%v", err)
		}
	})

	t.Run("journal 不是 healthy 不删", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, ver, "2026-12-30", newSrs)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", false, nil) {
			t.Fatal("journal 没到 healthy 不该删")
		}
		if !exists(old) {
			t.Fatal("旧目录应保留")
		}
	})

	t.Run("新规则库校验不通过(哈希不符 / 缺归档)不删", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, ver, "2026-12-30", newSrs)
		// 改坏 manifest 里一个哈希 → 逐成员核对不通过
		raw, err := os.ReadFile(filepath.Join(geoDir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		bad := []byte(string(raw))
		for i, c := range bad {
			if c == 'a' && i > 0 {
				bad[i] = 'b'
				break
			}
		}
		if err := os.WriteFile(filepath.Join(geoDir, "manifest.json"), bad, 0o644); err != nil {
			t.Fatal(err)
		}
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", true, nil) {
			t.Fatal("新规则库哈希不符时不该删")
		}
		if !exists(old) {
			t.Fatal("旧目录应保留")
		}
		if err := os.Remove(filepath.Join(geoDir, "manifest.json")); err != nil {
			t.Fatal(err)
		}
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", true, nil) || !exists(old) {
			t.Fatal("新目录没有 manifest.json 时不该删")
		}
	})

	t.Run("没有旧目录 / geoDir 就是旧目录", func(t *testing.T) {
		root, geoDir := setup(t)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", true, nil) {
			t.Fatal("没有旧目录时什么都不做")
		}
		if migrateLegacyGeoDir(root, filepath.Join(root, "geodata"), "v1.1.583", true, nil) {
			t.Fatal("geoDir 与旧目录相同时不该删")
		}
	})
}

func TestJournalAllowsGeoRetire(t *testing.T) {
	dir := t.TempDir()
	j := filepath.Join(dir, "journal.json")
	if !journalAllowsGeoRetire(j) {
		t.Error("没有 journal(update.sh 升级路径)应视为通过")
	}
	if err := os.WriteFile(j, []byte(`{"status":"restarting"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if journalAllowsGeoRetire(j) {
		t.Error("restarting 不该通过")
	}
	if err := os.WriteFile(j, []byte(`{"status":"healthy"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !journalAllowsGeoRetire(j) {
		t.Error("healthy 应通过")
	}
	if err := os.WriteFile(j, []byte(`{"status":"rolled-back"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if journalAllowsGeoRetire(j) {
		t.Error("rolled-back 不该通过")
	}
}

func TestVersionAtLeast(t *testing.T) {
	yes := [][2]string{{"v1.1.583", "v1.1.583"}, {"v1.1.584", "v1.1.583"}, {"v1.2.0", "v1.1.583"}, {"v1.1.583-dirty", "v1.1.583"}}
	for _, c := range yes {
		if !versionAtLeast(c[0], c[1]) {
			t.Errorf("%q 应 >= %q", c[0], c[1])
		}
	}
	no := [][2]string{{"v1.1.582", "v1.1.583"}, {"v1.1.58", "v1.1.583"}, {"dev", "v1.1.583"}, {"", "v1.1.583"}}
	for _, c := range no {
		if versionAtLeast(c[0], c[1]) {
			t.Errorf("%q 不该 >= %q", c[0], c[1])
		}
	}
}
