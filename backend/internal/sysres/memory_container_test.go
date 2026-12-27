package sysres

import (
	"testing"
)

func TestMemoryContainerCgroupClamp(t *testing.T) {
	s, dir, _ := fixture(t)
	write(t, dir, "cg/memory.max", "819200\n")
	write(t, dir, "cg/memory.current", "716800\n")
	write(t, dir, "cg/memory.stat", "anon 600000\ninactive_file 102400\n")
	inside := true
	s.Container = &inside
	s.CgroupDir = dir + "/cg"
	m := s.memory()
	if m == nil {
		t.Fatal("nil memory")
	}
	// 总 = min(1000KB, 800KB) = 800KB；可用 = min(400KB, 800-(700-100)=200KB) = 200KB；已用重算 600KB
	if m.Total != 800*1024 || m.Available != 200*1024 || m.Used != 600*1024 {
		t.Fatalf("clamped memory: %+v", m)
	}
}

func TestMemoryContainerUnreadableKeepsHostReading(t *testing.T) {
	s, dir, _ := fixture(t)
	write(t, dir, "cg/memory.max", "819200\n") // 只有限额，没有用量
	inside := true
	s.Container = &inside
	s.CgroupDir = dir + "/cg"
	m := s.memory()
	if m == nil {
		t.Fatal("nil memory")
	}
	// 读不到 cgroup 用量时保留 meminfo 读数，不能显示成 0
	if m.Total != 1000*1024 || m.Available != 400*1024 || m.Used != 600*1024 {
		t.Fatalf("fallback memory: %+v", m)
	}
}

func TestMemoryNonContainerIgnoresCgroup(t *testing.T) {
	s, dir, _ := fixture(t)
	write(t, dir, "cg/memory.max", "819200\n")
	write(t, dir, "cg/memory.current", "716800\n")
	write(t, dir, "cg/memory.stat", "inactive_file 102400\n")
	outside := false
	s.Container = &outside
	s.CgroupDir = dir + "/cg"
	m := s.memory()
	if m == nil || m.Total != 1000*1024 || m.Available != 400*1024 {
		t.Fatalf("non-container memory: %+v", m)
	}
}
