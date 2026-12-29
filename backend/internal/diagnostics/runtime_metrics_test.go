package diagnostics

import "testing"

func TestReadGoRuntimeMetricsShape(t *testing.T) {
	m := ReadGoRuntimeMetrics()
	for _, k := range []string{"gcCpuSeconds", "gcCycles", "gomaxprocs", "goroutines", "heapObjects", "heapReleasedBytes", "liveHeapBytes", "totalMemoryBytes"} {
		if _, ok := m[k]; !ok {
			t.Errorf("goRuntime 缺 %s: %v", k, m)
		}
	}
	if m["gomaxprocs"].(int) < 1 || m["goroutines"].(uint64) < 1 {
		t.Errorf("gomaxprocs/goroutines=%v/%v", m["gomaxprocs"], m["goroutines"])
	}
	if m["totalMemoryBytes"].(uint64) == 0 {
		t.Errorf("totalMemoryBytes=%v", m["totalMemoryBytes"])
	}
}
