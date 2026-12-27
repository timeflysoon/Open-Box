package service

import (
	"sync"
	"time"
)

// defaultStatusCacheTTL 对齐 526 (*Manager).getServiceStatusJSON 的 5 秒整体缓存:
// 面板侧边栏 / 内核卡片 / 系统提示会在一次刷新里多次请求 service/status,
// 把整个 JSON 缓存 5 秒,每个周期只真正查一次服务、一次 /proc 快照与一次 pending。
const defaultStatusCacheTTL = 5 * time.Second

type statusCacheEntry struct {
	resp statusResponse
	at   time.Time
}

// StatusCache 是 GET /api/openbox/service/status 的整体响应缓存。
// 带代数防并发回填:计算开始时记下 gen,写回时若已被 Invalidate 增代则丢弃本次结果,
// 对齐 526 Manager 的 +0x498 代数检查;TTL 到期或 Invalidate 后下一次请求重算。
type StatusCache struct {
	mu    sync.Mutex
	entry *statusCacheEntry
	gen   uint64
	TTL   time.Duration // 0 = 默认 5 秒;负数 = 关闭缓存(测试用)
	now   func() time.Time
}

// NewStatusCache 返回默认 5s TTL 的缓存,main 在注册路由前创建并注册 store 失效监听。
func NewStatusCache() *StatusCache {
	return &StatusCache{}
}

func (c *StatusCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *StatusCache) ttl() (time.Duration, bool) {
	if c == nil {
		return 0, false
	}
	if c.TTL < 0 {
		return 0, false
	}
	if c.TTL == 0 {
		return defaultStatusCacheTTL, true
	}
	return c.TTL, true
}

// Invalidate 清空缓存并递增代数;动作、store 写入、内核切换后调用。
func (c *StatusCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.entry = nil
	c.mu.Unlock()
}

// lookup 返回缓存响应(命中时)以及当前代数(未命中时供计算完成后回填校验)。
func (c *StatusCache) lookup() (statusResponse, uint64, bool) {
	if c == nil {
		return statusResponse{}, 0, false
	}
	ttl, on := c.ttl()
	if !on {
		c.mu.Lock()
		defer c.mu.Unlock()
		return statusResponse{}, c.gen, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	gen := c.gen
	if c.entry != nil && c.clock().Sub(c.entry.at) < ttl {
		return c.entry.resp, gen, true
	}
	return statusResponse{}, gen, false
}

// store 只有自 lookup 以来代数未变时才写回,避免失效前开始的慢计算覆盖新状态。
func (c *StatusCache) store(resp statusResponse, gen uint64) {
	if c == nil {
		return
	}
	if _, on := c.ttl(); !on {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	c.entry = &statusCacheEntry{resp: resp, at: c.clock()}
}
