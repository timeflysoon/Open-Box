package system

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// ProcEntry 是一次 /proc 快照里的一个进程。
// Cmdline 把 NUL 分隔的参数拼成单行空格分隔,供冲突检测的整条命令行正则使用;
// Base 是 argv[0] 的路径 basename(独立代理检测按它比较,不依赖 comm)。
type ProcEntry struct {
	PID     int
	Comm    string
	Cmdline string
	Base    string
}

// ProcSnapshot 是在一个时间点读到的进程表。service/status 一次请求里,
// 内核运行时长、插件冲突兜底、独立代理检测共用同一份,不再各自扫 /proc。
type ProcSnapshot struct {
	Dir     string
	Entries []ProcEntry
}

// ReadProcSnapshotDir 读一次 procDir(通常 /proc)。读不到目录或单个进程刚好退出都跳过,
// 不因为读不到进程表就让状态接口报错。
func ReadProcSnapshotDir(procDir string) *ProcSnapshot {
	if procDir == "" {
		procDir = "/proc"
	}
	out := &ProcSnapshot{Dir: procDir}
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return out
	}
	out.Entries = make([]ProcEntry, 0, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		dir := filepath.Join(procDir, e.Name())
		commB, _ := os.ReadFile(filepath.Join(dir, "comm"))
		cmdlineB, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		comm := strings.TrimSpace(string(commB))
		cmdline, base := normalizeProcCmdline(string(cmdlineB))
		if comm == "" && cmdline == "" {
			continue
		}
		out.Entries = append(out.Entries, ProcEntry{PID: pid, Comm: comm, Cmdline: cmdline, Base: base})
	}
	return out
}

// normalizeProcCmdline 把 /proc/<pid>/cmdline 的 NUL 分隔参数规范成空格分隔的单行,
// 同时取 argv[0] 的 basename。空 cmdline(内核线程/僵尸进程)返回空串。
func normalizeProcCmdline(raw string) (string, string) {
	if raw == "" {
		return "", ""
	}
	parts := strings.Split(raw, "\x00")
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return "", ""
	}
	base := path.Base(parts[0])
	cmdline := strings.TrimSpace(strings.Join(parts, " "))
	return cmdline, base
}
