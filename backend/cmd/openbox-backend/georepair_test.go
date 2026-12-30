package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

func TestRepairGeoLayout(t *testing.T) {
	const (
		verStaging = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		verOld     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		verGeoDir  = "cccccccccccccccccccccccccccccccccccccccc"
	)
	srs := map[string]string{"geosite-cn.srs": "cn", "geoip-cn.srs": "ip"}
	layout := func(t *testing.T) (root, geoDir, dataDir, staging string) {
		t.Helper()
		root = t.TempDir()
		geoDir = filepath.Join(root, "panel", "server", "resources", "geodata")
		dataDir = filepath.Join(root, "data")
		staging = filepath.Join(dataDir, "update", "v1.1.582", "panel", "server", "resources", "geodata")
		return
	}
	readManifest := func(t *testing.T, dir string) *geodata.GeoManifest {
		t.Helper()
		mf, err := geodata.ReadManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		return mf
	}

	t.Run("已经是好的 526 布局:不动", func(t *testing.T) {
		root, geoDir, dataDir, _ := layout(t)
		writeNewGeo(t, geoDir, verGeoDir, "2026-12-01T00:00:00Z", srs)
		if repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("已完整时不该再修")
		}
		if mf := readManifest(t, geoDir); mf.Version != verGeoDir {
			t.Fatalf("版本被改了:%s", mf.Version)
		}
	})

	t.Run("只有暂存新包:从暂存搬成 526 布局,源不动", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		writeNewGeo(t, staging, verStaging, "2026-12-20T00:00:00Z", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应从暂存修好")
		}
		if mf := readManifest(t, geoDir); mf.Version != verStaging || mf.Date != "2026-12-20T00:00:00Z" {
			t.Fatalf("manifest = %+v", mf)
		}
		if _, err := geodata.VerifyDir(geoDir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(staging, "geodata.tar.gz")); err != nil {
			t.Fatal("暂存源数据不该被删")
		}
	})

	t.Run("只有旧根:从旧布局转换(日期补成 RFC3339),旧根不动", func(t *testing.T) {
		root, geoDir, dataDir, _ := layout(t)
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, verOld, "2026-12-05", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应从旧根修好")
		}
		mf := readManifest(t, geoDir)
		if mf.Version != verOld || mf.Date != "2026-12-05T00:00:00Z" {
			t.Fatalf("manifest = %+v", mf)
		}
		if _, err := geodata.VerifyDir(geoDir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(old, "geodata.json")); err != nil {
			t.Fatal("旧根源数据不该被删")
		}
	})

	t.Run("两个源都在:取 date 较新的(旧根更新 → 用旧根)", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		writeNewGeo(t, staging, verStaging, "2026-12-01T00:00:00Z", srs)
		writeLegacyGeo(t, filepath.Join(root, "geodata"), verOld, "2026-12-25", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应修好")
		}
		if mf := readManifest(t, geoDir); mf.Version != verOld {
			t.Fatalf("应取较新的旧根,得到 %s", mf.Version)
		}
	})

	t.Run("两个源都在:暂存更新 → 用暂存", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		writeNewGeo(t, staging, verStaging, "2026-12-28T00:00:00Z", srs)
		writeLegacyGeo(t, filepath.Join(root, "geodata"), verOld, "2026-12-25", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应修好")
		}
		if mf := readManifest(t, geoDir); mf.Version != verStaging {
			t.Fatalf("应取较新的暂存,得到 %s", mf.Version)
		}
	})

	t.Run("date 相同:取暂存新包", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		writeNewGeo(t, staging, verStaging, "2026-12-25T00:00:00Z", srs)
		writeLegacyGeo(t, filepath.Join(root, "geodata"), verOld, "2026-12-25", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应修好")
		}
		if mf := readManifest(t, geoDir); mf.Version != verStaging {
			t.Fatalf("date 相同应取暂存,得到 %s", mf.Version)
		}
	})

	t.Run("暂存坏了:退回旧根", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		writeNewGeo(t, staging, verStaging, "2026-12-28T00:00:00Z", srs)
		if err := os.WriteFile(filepath.Join(staging, "geodata.tar.gz"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeLegacyGeo(t, filepath.Join(root, "geodata"), verOld, "2026-12-25", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("暂存坏了应退回旧根")
		}
		if mf := readManifest(t, geoDir); mf.Version != verOld {
			t.Fatalf("应取旧根,得到 %s", mf.Version)
		}
	})

	t.Run("两个源都没有 / 都不可用:返回 false,不建目录", func(t *testing.T) {
		root, geoDir, dataDir, _ := layout(t)
		if repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("没有源时不该报修好")
		}
		if _, err := os.Stat(geoDir); !os.IsNotExist(err) {
			t.Fatalf("没有源时不该建出 geoDir:%v", err)
		}
		// 旧根存在但 geodata.json 坏了 → 也算不可用
		old := filepath.Join(root, "geodata")
		writeLegacyGeo(t, old, verOld, "2026-12-05", srs)
		if err := os.WriteFile(filepath.Join(old, "geodata.json"), []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		if repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("旧根清单坏了不该修好")
		}
	})

	t.Run("geoDir 已存在但损坏:替换掉", func(t *testing.T) {
		root, geoDir, dataDir, staging := layout(t)
		if err := os.MkdirAll(geoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(geoDir, "junk.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeNewGeo(t, staging, verStaging, "2026-12-20T00:00:00Z", srs)
		if !repairGeoLayout(root, geoDir, dataDir, "v1.1.582", nil) {
			t.Fatal("应修好")
		}
		if _, err := os.Stat(filepath.Join(geoDir, "junk.txt")); !os.IsNotExist(err) {
			t.Fatal("损坏的旧内容应被替换")
		}
		if _, err := geodata.VerifyDir(geoDir); err != nil {
			t.Fatal(err)
		}
	})
}
