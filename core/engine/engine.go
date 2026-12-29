// Package engine 把 openbox-core 的计算核心做成同进程可调用的入口。
//
// 自研后端(openbox-panel)直接链接本包:配置生成、指纹、DNS 计划等都在面板进程内完成,
// 不再为每次调用起一个 openbox-core 子进程(对齐上游 526 的单进程形态)。
// openbox-core 二进制仍保留,和进程内调用共用同一份注册表(cmd/openbox-core 只调 Serve),
// 两边的方法清单不会漂移。
package engine

import (
	"bytes"
	"io"
	"sort"
	"sync"

	"github.com/timeflysoon/Open-Box/core/internal/authz"
	"github.com/timeflysoon/Open-Box/core/internal/config"
	"github.com/timeflysoon/Open-Box/core/internal/groups"
	"github.com/timeflysoon/Open-Box/core/internal/mihomo"
	"github.com/timeflysoon/Open-Box/core/internal/protocol"
	"github.com/timeflysoon/Open-Box/core/internal/routing"
)

// registry 是全部方法的注册表(只构造一次;处理器都是无状态的纯函数)。
var registry = newRegistry()

// mu 串行化进程内调用:核心是按「一个进程处理一个请求」写的,没有为并发访问做同步;
// 进程内共用一份注册表时同一时刻只让它处理一个请求(单次调用都是毫秒级)。
var mu sync.Mutex

func newRegistry() *protocol.Registry {
	r := protocol.NewRegistry()
	routing.Register(r)
	groups.Register(r)
	config.Register(r)
	mihomo.Register(r)
	authz.Register(r)
	return r
}

// Methods 返回已注册的方法名(排序后),供诊断与测试核对方法清单。
func Methods() []string {
	out := registry.Methods()
	sort.Strings(out)
	return out
}

// Serve 用同一份 JSON 协议处理一次请求:读 in、写 out(openbox-core 二进制入口用)。
func Serve(in io.Reader, out io.Writer) {
	mu.Lock()
	defer mu.Unlock()
	protocol.Serve(in, out, registry)
}

// Invoke 在进程内处理一次请求:入参是发给 openbox-core 的请求 JSON,返回值是它写出的响应 JSON。
func Invoke(request []byte) []byte {
	var out bytes.Buffer
	Serve(bytes.NewReader(request), &out)
	return out.Bytes()
}
