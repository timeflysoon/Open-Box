package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// applyLuciAPKCompat keeps stock OpenWrt 25.12 LuCI's local .apk upload working.
// apk-tools requires a trusted signature for local files while stock
// package-manager-call does not pass --allow-untrusted.  The helper script
// installs a narrow wrapper (local file installs only) and backs up the stock
// script; it is idempotent and a no-op on systems without apk.
func applyLuciAPKCompat(cfg system.Config, log *slog.Logger) {
	runLuciAPKCompat(cfg, log, "install")
}

// restoreLuciAPKCompat undoes the wrapper during uninstall (via cleanup).
func restoreLuciAPKCompat(cfg system.Config, log *slog.Logger) {
	runLuciAPKCompat(cfg, log, "restore")
}

func runLuciAPKCompat(cfg system.Config, log *slog.Logger, action string) {
	if cfg.InstallRoot == "" || system.DetectInitHere() != system.InitOpenWrt || os.Geteuid() != 0 {
		return
	}
	script := filepath.Join(cfg.InstallRoot, "openwrt", "bin", "luci-apk-compat.sh")
	if st, err := os.Stat(script); err != nil || !st.Mode().IsRegular() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", script, action, cfg.InstallRoot)
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Warn("LuCI 本地上传 APK 兼容层操作失败", "action", action, "err", err, "output", strings.TrimSpace(string(out)))
	}
}
