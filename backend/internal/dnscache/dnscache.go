// Package dnscache 把「清 DNS 缓存」的链路合在一起:节点直连 IP 刷新、内核、7854 DNS 重写、
// dnsmasq、systemd-resolved。每一层独立尝试、互不影响;只是让缓存失效,不改配置、不重启,
// 所以不需要回滚。顺序对齐上游 v0.1.521:先刷新节点直连 IP,再内核 → 重写 → 本地 dnsmasq/resolved。
package dnscache

import (
	"context"
	"log/slog"
	"time"
)

// Result 对应上游 v0.1.521 /api/openbox/dns/flush-cache 的返回:
// kernel / rewrite / dnsmasq / resolved 各层是否清成功,nodeDirectUpdated 是本次节点直连 IP 是否变化。
type Result struct {
	Kernel            bool `json:"kernel"`
	Rewrite           bool `json:"rewrite"`
	Dnsmasq           bool `json:"dnsmasq"`
	Resolved          bool `json:"resolved"`
	NodeDirectUpdated bool `json:"nodeDirectUpdated"`
}

// Any 是有没有任何实际清缓存层成功。上游 521 的 200/503 只看 kernel/dnsmasq/resolved,
// rewrite 只是面板自己 7854 规则缓存的失效结果,不算「清掉了缓存」。
func (r Result) Any() bool { return r.Kernel || r.Dnsmasq || r.Resolved }

// Layers 是各层的实现;为空的层按「没清掉」处理。
type Layers struct {
	// NodeDirect 在清内核缓存之前刷新节点直连 IP;返回 true 表示写回的直连 IP 有变化。
	NodeDirect func(ctx context.Context) bool
	Kernel     func(ctx context.Context) error // 失败的原因只记日志
	Rewrite    func(ctx context.Context) bool
	Dnsmasq    func(ctx context.Context) bool
	Resolved   func(ctx context.Context) bool
	Log        *slog.Logger
}

const (
	perLayer             = 8 * time.Second
	nodeDirectLayerLimit = 20 * time.Second
)

// Flush 按上游 v0.1.521 的顺序执行:节点直连 IP → 内核 → 7854 重写 → dnsmasq → resolved。
// Kernel/Dnsmasq/Resolved 每层最多 8 秒,节点直连刷新最多 20 秒;一层卡住、失败都不拖累后面。
func (l Layers) Flush(ctx context.Context) Result {
	var r Result
	if l.NodeDirect != nil {
		c, cancel := context.WithTimeout(ctx, nodeDirectLayerLimit)
		r.NodeDirectUpdated = l.NodeDirect(c)
		cancel()
	}
	if l.Kernel != nil {
		c, cancel := context.WithTimeout(ctx, perLayer)
		err := l.Kernel(c)
		cancel()
		r.Kernel = err == nil
		if err != nil && l.Log != nil {
			l.Log.Debug("清内核 DNS 缓存没成功", "error", err)
		}
	}
	if l.Rewrite != nil {
		c, cancel := context.WithTimeout(ctx, perLayer)
		r.Rewrite = l.Rewrite(c)
		cancel()
	}
	if l.Dnsmasq != nil {
		c, cancel := context.WithTimeout(ctx, perLayer)
		r.Dnsmasq = l.Dnsmasq(c)
		cancel()
	}
	if l.Resolved != nil {
		c, cancel := context.WithTimeout(ctx, perLayer)
		r.Resolved = l.Resolved(c)
		cancel()
	}
	return r
}
