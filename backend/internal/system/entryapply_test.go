package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeEntryNft struct {
	calls       []string
	scripts     []string
	tableExists bool
	failApply   bool
	uid         string
}

func (f *fakeEntryNft) run(_ context.Context, name string, args ...string) (RunResult, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch name {
	case "id":
		if f.uid != "" {
			return RunResult{Stdout: f.uid + "\n"}, nil
		}
		return RunResult{Code: 1}, nil
	case "nft":
		joined := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(joined, "list table "):
			if f.tableExists {
				return RunResult{Code: 0}, nil
			}
			return RunResult{Code: 1, Stderr: "No such file or directory"}, nil
		case strings.HasPrefix(joined, "-f "):
			path := args[len(args)-1]
			b, err := os.ReadFile(path)
			if err != nil {
				return RunResult{Code: 1, Stderr: err.Error()}, nil
			}
			f.scripts = append(f.scripts, string(b))
			if f.failApply {
				return RunResult{Code: 1, Stderr: "bad rule"}, nil
			}
			f.tableExists = true
			return RunResult{}, nil
		case strings.HasPrefix(joined, "delete table "):
			if !f.tableExists {
				return RunResult{Code: 1, Stderr: "No such file or directory"}, nil
			}
			f.tableExists = false
			return RunResult{}, nil
		case strings.HasPrefix(joined, "-s list chain "):
			return RunResult{Code: 1}, nil
		}
	}
	return RunResult{Code: 127}, nil
}

func TestApplyEntryBypassWritesFileAndLiveTable(t *testing.T) {
	dir := t.TempDir()
	entryFile := filepath.Join(dir, "entry-bypass.nft")
	if err := os.WriteFile(entryFile, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeEntryNft{tableExists: true, uid: "100"}
	entry := "chain entry_bypass_in {\n\tmeta l4proto { tcp, udp } th dport 22 meta mark set meta mark or 0x02000000\n}"
	if err := ApplyEntryBypassWithText(context.Background(), f.run, dir, entryFile, entry, "old", true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(entryFile)
	if string(b) != entry+"\n" {
		t.Fatalf("入口文件 = %q", b)
	}
	if len(f.scripts) != 1 {
		t.Fatalf("应执行一次 nft -f: %v", f.calls)
	}
	script := f.scripts[0]
	for _, want := range []string{
		"delete table inet openbox",
		"table inet openbox {",
		"chain dns_out {",
		"meta skuid 100",
		entry,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("nft 脚本缺 %q:\n%s", want, script)
		}
	}
}

func TestApplyEntryBypassFailureKeepsOldFile(t *testing.T) {
	dir := t.TempDir()
	entryFile := filepath.Join(dir, "entry-bypass.nft")
	if err := os.WriteFile(entryFile, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeEntryNft{failApply: true}
	err := ApplyEntryBypassWithText(context.Background(), f.run, dir, entryFile, "chain entry_bypass_in {\n}", "old", false)
	if err == nil || !strings.Contains(err.Error(), "无法在线更新入口旁路规则") {
		t.Fatalf("应报错: %v", err)
	}
	b, _ := os.ReadFile(entryFile)
	if string(b) != "old\n" {
		t.Fatalf("失败后文件应保持旧内容: %q", b)
	}
}

func TestApplyEntryBypassEmptyRemovesFileAndTable(t *testing.T) {
	dir := t.TempDir()
	entryFile := filepath.Join(dir, "entry-bypass.nft")
	if err := os.WriteFile(entryFile, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeEntryNft{tableExists: true}
	if err := ApplyEntryBypassWithText(context.Background(), f.run, dir, entryFile, "", "old", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(entryFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("空入口应删除文件: %v", err)
	}
	if f.tableExists {
		t.Fatal("空入口应清掉 nft 表")
	}
}
