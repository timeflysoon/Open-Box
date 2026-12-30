package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeGeo(t *testing.T, dir, version, date string, srs map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"version":"` + version + `","date":"` + date + `","counts":{"geosite":` + itoa(len(srs)) + `,"geoip":0}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "geodata.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range srs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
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
	setup := func(t *testing.T) (root, geoDir string) {
		t.Helper()
		root = t.TempDir()
		geoDir = filepath.Join(root, "panel", "server", "resources", "geodata")
		writeGeo(t, geoDir, "0683769f25b4b938e7242632837e846df546de38", "2026-12-30", newSrs)
		return root, geoDir
	}
	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}

	t.Run("v1.1.582 还不删(--rollback 目标 v1.1.581 是旧布局,要靠旧目录)", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeGeo(t, old, "0683769f25b4b938e7242632837e846df546de38", "2026-12-30", newSrs)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.582", nil) {
			t.Fatal("v1.1.582 不该删旧目录")
		}
		if !exists(old) {
			t.Fatal("旧目录应保留")
		}
	})

	t.Run("v1.1.583 起删掉旧目录", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeGeo(t, old, "0683769f25b4b938e7242632837e846df546de38", "2026-12-30", newSrs)
		if !migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) {
			t.Fatal("v1.1.583 应删旧目录")
		}
		if exists(old) {
			t.Fatal("旧目录应已删除")
		}
		if b, err := os.ReadFile(filepath.Join(geoDir, "geosite-cn.srs")); err != nil || string(b) != "new-cn" {
			t.Fatalf("新目录不该被动:%q %v", b, err)
		}
	})

	t.Run("新目录不完整就不删", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeGeo(t, old, "0683769f25b4b938e7242632837e846df546de38", "2026-12-30", newSrs)
		// 删掉一个新目录的 .srs → counts 说 2 个,实际只剩 1 个
		if err := os.Remove(filepath.Join(geoDir, "geosite-geo.srs")); err != nil {
			t.Fatal(err)
		}
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) {
			t.Fatal("新目录不完整时不该删")
		}
		if !exists(old) {
			t.Fatal("旧目录应保留")
		}
		// geodata.json 都没有 → 也不删
		if err := os.Remove(filepath.Join(geoDir, "geodata.json")); err != nil {
			t.Fatal(err)
		}
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) || !exists(old) {
			t.Fatal("新目录没有 geodata.json 时不该删")
		}
	})

	t.Run("旧目录的 Geo 比随包新:先搬进新目录再删", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeGeo(t, old, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "2027-01-05", map[string]string{
			"geosite-cn.srs": "user-updated-cn", "geosite-geo.srs": "user-updated-geo",
		})
		if !migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) {
			t.Fatal("旧目录更新时也该搬完再删")
		}
		if exists(old) {
			t.Fatal("旧目录应已删除")
		}
		for name, want := range map[string]string{"geosite-cn.srs": "user-updated-cn", "geosite-geo.srs": "user-updated-geo"} {
			if b, err := os.ReadFile(filepath.Join(geoDir, name)); err != nil || string(b) != want {
				t.Fatalf("新目录没拿到更新版 %s:%q %v", name, b, err)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(geoDir, "geodata.json")); !contains(string(b), "aaaaaaaa") {
			t.Fatalf("geodata.json 应换成旧目录那份:%s", b)
		}
	})

	t.Run("旧目录更旧:直接删,不动新目录", func(t *testing.T) {
		root, geoDir := setup(t)
		old := filepath.Join(root, "geodata")
		writeGeo(t, old, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "2026-01-01", map[string]string{"geosite-cn.srs": "ancient"})
		if !migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) {
			t.Fatal("应删")
		}
		if b, _ := os.ReadFile(filepath.Join(geoDir, "geosite-cn.srs")); string(b) != "new-cn" {
			t.Fatalf("新目录不该被旧数据覆盖:%q", b)
		}
	})

	t.Run("没有旧目录 / geoDir 就是旧目录", func(t *testing.T) {
		root, geoDir := setup(t)
		if migrateLegacyGeoDir(root, geoDir, "v1.1.583", nil) {
			t.Fatal("没有旧目录时什么都不做")
		}
		if migrateLegacyGeoDir(root, filepath.Join(root, "geodata"), "v1.1.583", nil) {
			t.Fatal("geoDir 与旧目录相同时不该删")
		}
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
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
