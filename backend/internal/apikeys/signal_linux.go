//go:build linux

package apikeys

import (
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// InstallRevokeSignal 监听 SIGUSR1:CLI `api-key disable-all` 用它通知运行中的面板断开活跃 API Key 长连接。
func InstallRevokeSignal(s *Service) {
	if s == nil {
		return
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	go func() {
		for range ch {
			s.RevokeAllStreams()
		}
	}()
}

// NotifyRunningPanel 找到正在 serve 的 openbox-panel 进程并发送 SIGUSR1,返回发送成功的进程数。
func NotifyRunningPanel() int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	self := os.Getpid()
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 || pid == self {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil || len(raw) == 0 {
			continue
		}
		parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		isPanel := false
		isServe := false
		for _, p := range parts {
			if strings.Contains(filepath.Base(p), "openbox-panel") || strings.Contains(filepath.Base(p), "openbox-backend") {
				isPanel = true
			}
			if p == "serve" {
				isServe = true
			}
		}
		if !isPanel || !isServe {
			continue
		}
		proc, err := os.FindProcess(pid)
		if err != nil {
			continue
		}
		if err := proc.Signal(syscall.SIGUSR1); err == nil {
			n++
		}
	}
	return n
}
