package autorestart

import (
	"errors"
	"strings"
)

const (
	panelScriptSystemd = `svc="$1"
if command -v systemctl >/dev/null 2>&1; then
  systemctl reset-failed openbox-panel.service >/dev/null 2>&1 || true
  exec systemctl --no-block restart openbox-panel.service
fi
[ -x "$svc" ] || { echo "panel service not found: $svc" >&2; exit 127; }
( trap '' HUP INT TERM; ( trap '' HUP INT TERM; sleep 1; exec "$svc" restart ) >/dev/null 2>&1 </dev/null & )`

	panelScriptContainer = `svc="$1"
[ -x "$svc" ] || { echo "panel service not found: $svc" >&2; exit 127; }
( trap '' HUP INT TERM; ( trap '' HUP INT TERM; sleep 1; exec "$svc" restart ) >/dev/null 2>&1 </dev/null & )`

	panelScriptOpenWrt = `svc="$1"
[ -x "$svc" ] || { echo "panel service not found: $svc" >&2; exit 127; }
if [ -r /etc/openwrt_release ] && grep -q '^0::/services/' /proc/self/cgroup 2>/dev/null && [ -w /sys/fs/cgroup/cgroup.procs ]; then
  echo $$ > /sys/fs/cgroup/cgroup.procs 2>/dev/null || true
fi
if command -v setsid >/dev/null 2>&1; then
  ( setsid sh -c 'sleep 1; exec "$1" restart' sh "$svc" >/dev/null 2>&1 </dev/null & )
elif command -v busybox >/dev/null 2>&1 && busybox setsid true >/dev/null 2>&1; then
  ( busybox setsid sh -c 'sleep 1; exec "$1" restart' sh "$svc" >/dev/null 2>&1 </dev/null & )
else
  ( trap '' HUP INT TERM; ( trap '' HUP INT TERM; sleep 1; exec "$svc" restart ) >/dev/null 2>&1 </dev/null & )
fi`
)

// PanelRestartScript 按运行平台选择与上游一致的重启脚本。
// platform 取 systemd / container / 其它（OpenWrt/通用 init 脚本）。
func PanelRestartScript(platform, service string) (string, string, error) {
	svc := strings.TrimSpace(service)
	if svc == "" {
		return "", "", errors.New("system context unavailable")
	}
	switch strings.TrimSpace(platform) {
	case "systemd":
		return panelScriptSystemd, svc, nil
	case "container":
		return panelScriptContainer, svc, nil
	default:
		return panelScriptOpenWrt, svc, nil
	}
}
