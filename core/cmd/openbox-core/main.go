// openbox-core:无状态的 stdin/stdout JSON 计算核心。
// 自研后端已进程内调用(core/engine);这个二进制保留给升级自检与需要独立进程的场合,
// 与进程内调用共用同一份注册表。
package main

import (
	"os"

	"github.com/timeflysoon/Open-Box/core/engine"
)

func main() {
	// 退出码恒为 0:任何失败都已在 Serve 里变成 ok:false。
	engine.Serve(os.Stdin, os.Stdout)
}
