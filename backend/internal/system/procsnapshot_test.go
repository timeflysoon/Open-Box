package system

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// writeFakeProcEntry 在假 /proc 目录里写一个进程的 comm/cmdline。
func writeFakeProcEntry(t testing.TB, procDir string, pid int, comm string, args ...string) string {
	t.Helper()
	dir := filepath.Join(procDir, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if comm != "" {
		if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if len(args) > 0 {
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(strings.Join(args, "\x00")+"\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadProcSnapshotDir(t *testing.T) {
	dir := t.TempDir()
	writeFakeProcEntry(t, dir, 100, "hold", "/tmp/svcprobe/mihomo", "-d", "/tmp")
	writeFakeProcEntry(t, dir, 101, "kworker/0:1") // 内核线程:只有 comm,cmdline 空
	// 非数字目录和读不到 comm/cmdline 的空目录都应跳过。
	if err := os.MkdirAll(filepath.Join(dir, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "102"), 0o755); err != nil {
		t.Fatal(err)
	}
	snap := ReadProcSnapshotDir(dir)
	if snap == nil || snap.Dir != dir {
		t.Fatalf("snap=%+v", snap)
	}
	if len(snap.Entries) != 2 {
		t.Fatalf("entries=%+v", snap.Entries)
	}
	a, b := snap.Entries[0], snap.Entries[1]
	if a.PID != 100 || a.Comm != "hold" || a.Cmdline != "/tmp/svcprobe/mihomo -d /tmp" || a.Base != "mihomo" {
		t.Fatalf("a=%+v", a)
	}
	if b.PID != 101 || b.Comm != "kworker/0:1" || b.Cmdline != "" || b.Base != "" {
		t.Fatalf("b=%+v", b)
	}
}

func TestReadProcSnapshotDirMissing(t *testing.T) {
	snap := ReadProcSnapshotDir(filepath.Join(t.TempDir(), "no-such-proc"))
	if snap == nil || len(snap.Entries) != 0 {
		t.Fatalf("snap=%+v", snap)
	}
}
