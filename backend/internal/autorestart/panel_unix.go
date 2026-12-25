//go:build !windows

package autorestart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// RestartPanelDetached 脱离当前进程组重启面板。
// 脚本先起一个 setsid / 双 fork 的后台进程，延迟 1 秒后执行服务 restart；本进程马上返回。
func RestartPanelDetached(ctx context.Context, platform, service string) error {
	script, svc, err := PanelRestartScript(platform, service)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(rctx, "sh", "-c", script, "sh", svc)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		if msg := strings.TrimSpace(stdout.String()); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("exit code %d", ee.ExitCode())
		}
		return fmt.Errorf("exit code %d", -1)
	}
	return nil
}
