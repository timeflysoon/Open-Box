package sysres

import (
	"context"
	"errors"
	"sync"
	"time"
)

// TerminalSourceCache 缓存活跃终端的连接来源，合并同一时刻的并发请求。
// 只包住 sysres 的 TerminalSources：路由测试、站点延迟等仍直接调 kctl.Connections，保持实时。
type TerminalSourceCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	now      func() time.Time
	fetch    func(context.Context) ([]TerminalSource, error)
	cached   []TerminalSource
	at       time.Time
	has      bool
	inflight *terminalSourceCall
}

type terminalSourceCall struct {
	done chan struct{}
	srcs []TerminalSource
	err  error
}

// NewTerminalSourceCache 创建缓存；ttl<=0 时按 1 秒处理（上游概览页约 2 秒轮询，
// 缓存 1 秒可避免一个页面刷新周期内重复打内核控制接口）。
func NewTerminalSourceCache(ttl time.Duration, fetch func(context.Context) ([]TerminalSource, error)) *TerminalSourceCache {
	if ttl <= 0 {
		ttl = time.Second
	}
	return &TerminalSourceCache{ttl: ttl, now: time.Now, fetch: fetch}
}

// Get 返回不超过 ttl 的缓存；过期时只让一个调用去取，其余并发调用等同一份结果。
// 失败不写缓存，下一次请求可以重试。
func (c *TerminalSourceCache) Get(ctx context.Context) ([]TerminalSource, error) {
	if c == nil || c.fetch == nil {
		return nil, errors.New("没有接终端来源")
	}
	c.mu.Lock()
	if c.has && c.now().Sub(c.at) < c.ttl {
		out := cloneTerminalSources(c.cached)
		c.mu.Unlock()
		return out, nil
	}
	if call := c.inflight; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return cloneTerminalSources(call.srcs), call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &terminalSourceCall{done: make(chan struct{})}
	c.inflight = call
	c.mu.Unlock()

	srcs, err := c.fetch(ctx)
	call.srcs = cloneTerminalSources(srcs)
	call.err = err

	c.mu.Lock()
	if err == nil {
		c.cached = cloneTerminalSources(srcs)
		c.at = c.now()
		c.has = true
	}
	if c.inflight == call {
		c.inflight = nil
	}
	close(call.done)
	c.mu.Unlock()
	return cloneTerminalSources(srcs), err
}

func cloneTerminalSources(srcs []TerminalSource) []TerminalSource {
	if srcs == nil {
		return nil
	}
	return append([]TerminalSource(nil), srcs...)
}
