package dnsfilter

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sysctx"
)

func fakeMem(files map[string]string) sysctx.Env {
	return sysctx.Env{CgroupDir: "/cg", ReadFile: func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("not found")
	}}
}

func TestNeedsMemoryPreflight(t *testing.T) {
	off := Settings{Lists: []List{{ID: "a", URL: "https://x/a", Enabled: true}}}
	offNoEnabled := Settings{Lists: []List{{ID: "a", URL: "https://x/a", Enabled: false}}}
	on := off
	on.Enabled = true
	if needsMemoryPreflight(off, off) || needsMemoryPreflight(offNoEnabled, offNoEnabled) {
		t.Fatal("unchanged disabled settings should skip preflight even if a list is marked enabled")
	}
	if !needsMemoryPreflight(offNoEnabled, on) || !needsMemoryPreflight(off, offNoEnabled) || !needsMemoryPreflight(on, offNoEnabled) {
		t.Fatal("expected preflight for enabled/old enabled/list state change")
	}
	changed := offNoEnabled
	changed.Lists = []List{{ID: "b", URL: "https://x/b", Enabled: true}}
	if !needsMemoryPreflight(offNoEnabled, changed) {
		t.Fatal("enabling a list should preflight")
	}
}

func TestPreflightSaveBudgetAndContainer(t *testing.T) {
	sv := &Service{Mem: fakeMem(map[string]string{"/proc/meminfo": "MemTotal: 40960 kB\n"})} // 40MB
	err := sv.PreflightSave(context.Background(), Settings{}, Settings{Enabled: true})
	var in *InputError
	if !errors.As(err, &in) || !strings.Contains(in.Msg, "无法保存启用过滤配置") {
		t.Fatalf("err=%v", err)
	}
	// 关闭状态且没改名单：不检查，即使容器读不到
	sv.Mem = fakeMem(map[string]string{"/cg/memory.max": "104857600\n"})
	if err := sv.PreflightSave(context.Background(), Settings{}, Settings{}); err != nil {
		t.Fatalf("disabled unchanged should pass: %v", err)
	}
	// 启用时容器读不到用量：固定提示
	err = sv.PreflightSave(context.Background(), Settings{}, Settings{Enabled: true})
	if !errors.As(err, &in) || in.Msg != "无法读取容器内存用量，暂缓加载名单，请稍后重试" {
		t.Fatalf("container err=%v", err)
	}
}

func TestCheckMemoryAfterLoad(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "list")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(20 << 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	s := Settings{Lists: []List{{ID: "a", URL: "https://x/a", Enabled: true}}}
	sv := &Service{
		Mem:  fakeMem(map[string]string{"/proc/meminfo": "MemTotal: 61440 kB\n"}), // 60MB
		Core: func() string { return "mihomo" },
	}
	err = sv.checkMemory(s, map[string]listState{"a": {URL: "https://x/a", Path: f.Name(), Count: 1000}}, "更新过滤名单", "更新")
	var in *InputError
	if !errors.As(err, &in) || !strings.Contains(in.Msg, "超出设备内存限制") || !strings.Contains(in.Msg, "无法更新") {
		t.Fatalf("err=%v", err)
	}
}
