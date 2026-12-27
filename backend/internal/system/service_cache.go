package system

import "time"

// defaultStatusCacheTTL 是状态缓存的有效期。
// 取 2 秒:面板侧边栏、内核卡片、系统提示、Docker 卡片会在同一次刷新里各问一次服务状态,
// 2 秒足够把它们合并成一次系统调用,又不至于让「点了启动/停止之后状态不变」被用户看出来。
const defaultStatusCacheTTL = 2 * time.Second

// cacheTTL 返回生效的 TTL;负数表示关闭缓存(测试里用)。
func (s *Services) cacheTTL() (time.Duration, bool) {
	if s.CacheTTL < 0 {
		return 0, false
	}
	if s.CacheTTL == 0 {
		return defaultStatusCacheTTL, true
	}
	return s.CacheTTL, true
}

// cached 取缓存;没有、过期或缓存关闭时返回 false。
func (s *Services) cached(name string) (ServiceInfo, bool) {
	ttl, on := s.cacheTTL()
	if !on {
		return ServiceInfo{}, false
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c, ok := s.cache[name]
	if !ok {
		return ServiceInfo{}, false
	}
	if time.Since(c.at) >= ttl {
		delete(s.cache, name)
		return ServiceInfo{}, false
	}
	return c.info, true
}

// storeCached 记下这次结果。缓存关闭时什么都不做。
func (s *Services) storeCached(name string, info ServiceInfo) {
	if _, on := s.cacheTTL(); !on {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.cache == nil {
		s.cache = map[string]cachedStatus{}
	}
	s.cache[name] = cachedStatus{info: info, at: time.Now()}
}

// InvalidateStatus 让某个服务的缓存立刻失效(启停之后调用,别让用户看到旧状态)。
func (s *Services) InvalidateStatus(name string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	delete(s.cache, name)
	// 进程可能已被重启/替换:同时丢掉追踪的 PID+startTicks,下次重新解析。
	s.clearTrackedProcs()
}

// InvalidateAll 清掉全部缓存。
func (s *Services) InvalidateAll() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cache = nil
	s.clearTrackedProcs()
}
