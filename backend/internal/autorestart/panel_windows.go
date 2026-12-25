//go:build windows

package autorestart

import (
	"context"
	"errors"
)

// RestartPanelDetached 在 Windows 上没有实现：面板服务重启只跑在路由器 / Debian / 容器里。
func RestartPanelDetached(ctx context.Context, platform, service string) error {
	return errors.New("这个平台上不支持脱离进程组重启面板")
}
