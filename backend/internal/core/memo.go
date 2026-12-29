package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"
)

// 纯方法:结果只取决于入参(核心无状态,每个方法都是入参的函数)。同一组入参重复调用时
// 直接复用上一次的结果,不再为同一个答案反复拉起 openbox-core 进程。
// 典型场景:状态轮询每 5 秒问一次 routingFingerprint、部署前后各问一次 normalizeRouting /
// builtinTags / forwardPlan——结果完全一样,只是多起了几个进程。
var memoMethods = map[string]bool{
	"routingFingerprint": true,
	"normalizeRouting":   true,
	"builtinTags":        true,
	"forwardPlan":        true,
	"classes":            true,
}

// 缓存上限:纯方法的返回值都很小(指纹几十字节、计划几十 KB),给个天花板防止意外常驻太多。
const (
	memoMaxEntries = 32
	memoMaxTotal   = 8 << 20
	memoMaxSingle  = 1 << 20
)

// WithMemo 打开纯方法调用的结果缓存(见 memoMethods)。带 CallOption 的调用(例如 geoTags)
// 不缓存;失败的结果不缓存;同参数的并发调用只起一个进程,其余等同一次的结果。
func WithMemo() Option { return func(c *Client) { c.memo = newCallMemo() } }

type memoWait struct {
	done chan struct{}
	val  json.RawMessage
	err  error
}

type callMemo struct {
	mu       sync.Mutex
	order    []string
	entries  map[string]json.RawMessage
	total    int
	inflight map[string]*memoWait
}

func newCallMemo() *callMemo {
	return &callMemo{entries: map[string]json.RawMessage{}, inflight: map[string]*memoWait{}}
}

func (m *callMemo) put(key string, v json.RawMessage) {
	if _, ok := m.entries[key]; ok {
		return
	}
	for len(m.order) > 0 && (len(m.order) >= memoMaxEntries || m.total+len(v) > memoMaxTotal) {
		k := m.order[0]
		m.order = m.order[1:]
		m.total -= len(m.entries[k])
		delete(m.entries, k)
	}
	m.entries[key] = v
	m.order = append(m.order, key)
	m.total += len(v)
}

// do 取缓存或(只起一次进程)算出来。key 是完整请求(方法+入参)的摘要。
func (m *callMemo) do(ctx context.Context, key string, fn func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	m.mu.Lock()
	if v, ok := m.entries[key]; ok {
		m.mu.Unlock()
		return v, nil
	}
	if w, ok := m.inflight[key]; ok {
		m.mu.Unlock()
		select {
		case <-w.done:
			return w.val, w.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	w := &memoWait{done: make(chan struct{})}
	if m.inflight == nil {
		m.inflight = map[string]*memoWait{}
	}
	m.inflight[key] = w
	m.mu.Unlock()

	v, err := fn(ctx)
	m.mu.Lock()
	w.val, w.err = v, err
	delete(m.inflight, key)
	if err == nil && len(v) <= memoMaxSingle {
		m.put(key, v)
	}
	m.mu.Unlock()
	close(w.done)
	return v, err
}

func memoKey(request []byte) string {
	sum := sha256.Sum256(request)
	return string(sum[:])
}
