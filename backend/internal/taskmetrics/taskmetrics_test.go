package taskmetrics

import (
	"errors"
	"testing"
	"time"
)

func TestObserveSnapshot(t *testing.T) {
	Reset()
	defer Reset()
	for i := 0; i < 20; i++ {
		d := time.Duration(i+1) * time.Microsecond
		var err error
		if i%4 == 0 {
			err = errors.New("x")
		}
		Observe("demo.task", d, err)
	}
	snap := Snapshot()
	m, ok := snap["demo.task"].(map[string]any)
	if !ok {
		t.Fatalf("缺 demo.task: %v", snap)
	}
	if m["runs"].(uint64) != 20 || m["errors"].(uint64) != 5 {
		t.Fatalf("runs/errors=%v/%v", m["runs"], m["errors"])
	}
	if m["totalDurUs"].(uint64) != 210 || m["avgDurUs"].(uint64) != 10 {
		t.Fatalf("total/avg=%v/%v", m["totalDurUs"], m["avgDurUs"])
	}
	if m["maxDurUs"].(uint64) != 20 || m["lastDurUs"].(uint64) != 20 {
		t.Fatalf("max/last=%v/%v", m["maxDurUs"], m["lastDurUs"])
	}
	recent := m["recentUs"].([]uint64)
	if len(recent) != recentCap || recent[0] != 5 || recent[len(recent)-1] != 20 {
		t.Fatalf("recent=%v", recent)
	}
	if m["lastAt"].(int64) == 0 {
		t.Fatal("lastAt 应为毫秒时间戳")
	}
}
