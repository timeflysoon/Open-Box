//go:build !linux

package apikeys

// InstallRevokeSignal 在非 Linux 上是空操作。
func InstallRevokeSignal(*Service) {}

// NotifyRunningPanel 在非 Linux 上不发送信号。
func NotifyRunningPanel() int { return 0 }
