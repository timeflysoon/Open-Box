package singbox

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// KernelVersion 对应前端的 OpenboxKernelVersion。
type KernelVersion struct {
	Version string `json:"version"` // 如 1.14.4;没读到是空字符串
	Raw     string `json:"raw"`     // `sing-box version` 的原始输出(截断)
	OK      bool   `json:"ok"`      // false = sing-box 缺失或无法执行
}

const versionTimeout = 10 * time.Second

var versionRe = regexp.MustCompile(`(?m)^sing-box version (\S+)`)

// 版本探测结果缓存:key 是「内核类型 + 二进制路径」,值带 size+mtime。
// 每次 /kernel/version、update status 都起一次 `<bin> version`/`-v` 太浪费(每次都要把几十 MB 的二进制读一遍);
// 二进制被换掉(升级内核)或切换内核后路径变了,size/mtime 不同就重新探测。
type versionCacheEntry struct {
	size int64
	mod  int64
	v    KernelVersion
}

var (
	versionCacheMu sync.Mutex
	versionCache   = map[string]versionCacheEntry{}
)

func cachedVersion(kind, exe string, run func() KernelVersion) KernelVersion {
	fi, err := os.Stat(exe)
	if err != nil {
		return run()
	}
	key := kind + "|" + exe
	versionCacheMu.Lock()
	e, ok := versionCache[key]
	versionCacheMu.Unlock()
	if ok && e.size == fi.Size() && e.mod == fi.ModTime().UnixNano() {
		return e.v
	}
	v := run()
	// 只缓存成功结果。请求取消、升级替换瞬间二进制短暂不可执行等都会让 run 返回
	// OK=false/raw 为空；若连失败一起缓存，二进制恢复后仍会一直报“未知”，只能重启面板。
	if !v.OK {
		return v
	}
	versionCacheMu.Lock()
	versionCache[key] = versionCacheEntry{size: fi.Size(), mod: fi.ModTime().UnixNano(), v: v}
	versionCacheMu.Unlock()
	return v
}

// ReadKernelVersion 运行 `<bin> version` 并解析版本号。读不到不是 error,返回 OK=false。
func ReadKernelVersion(ctx context.Context, bin string) KernelVersion {
	if bin == "" {
		bin = "sing-box"
	}
	exe, err := exec.LookPath(bin)
	if err != nil {
		return KernelVersion{}
	}
	return cachedVersion("sing-box", exe, func() KernelVersion {
		cctx, cancel := context.WithTimeout(ctx, versionTimeout)
		defer cancel()
		out := &limitedWriter{max: 2048}
		cmd := exec.CommandContext(cctx, exe, "version")
		cmd.Stdout, cmd.Stderr = out, out
		runErr := cmd.Run()
		rawOut := out.buf.String()
		raw := strings.TrimSpace(rawOut)
		if runErr != nil {
			return KernelVersion{Raw: rawOut}
		}
		m := versionRe.FindStringSubmatch(raw)
		if m == nil {
			return KernelVersion{Raw: rawOut}
		}
		// 511 的 raw 是命令原始输出(末尾换行保留),version 仍是首行 trim 后的版本号。
		return KernelVersion{Version: m[1], Raw: rawOut, OK: true}
	})
}

// ReadMihomoVersion 运行 `<bin> -v` 并取标准输出的第一行当版本(如「Mihomo Meta v1.19.0 linux amd64 …」),
// 对齐上游 v0.1.462 的读法:退出码 0 且第一行非空才算 OK;Raw 是标准输出加标准错误(截断)。
// 面板自己把这行整理成 mihomo-1.19.0 的样子(KernelServiceCard.vue),所以这里不解析。
// 读不到不是 error,返回 OK=false。
func ReadMihomoVersion(ctx context.Context, bin string) KernelVersion {
	if bin == "" {
		bin = "mihomo"
	}
	exe, err := exec.LookPath(bin)
	if err != nil {
		return KernelVersion{}
	}
	return cachedVersion("mihomo", exe, func() KernelVersion {
		cctx, cancel := context.WithTimeout(ctx, versionTimeout)
		defer cancel()
		stdout, stderr := &limitedWriter{max: 2048}, &limitedWriter{max: 2048}
		cmd := exec.CommandContext(cctx, exe, "-v")
		cmd.Stdout, cmd.Stderr = stdout, stderr
		runErr := cmd.Run()
		rawOut := stdout.buf.String() + stderr.buf.String()
		if runErr != nil {
			return KernelVersion{Raw: rawOut}
		}
		first, _, _ := strings.Cut(stdout.buf.String(), "\n")
		first = strings.TrimSpace(first)
		return KernelVersion{Version: first, Raw: rawOut, OK: first != ""}
	})
}
