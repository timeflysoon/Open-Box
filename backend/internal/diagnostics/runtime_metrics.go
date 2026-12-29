package diagnostics

import (
	"runtime"
	"runtime/metrics"
)

// ReadGoRuntimeMetrics 返回 526 诊断包的 goRuntime 段:进程的 Go 运行时快照。
// 指标名取自上游 526 二进制里的固定列表,顺序无关(JSON 键按字典序输出)。
func ReadGoRuntimeMetrics() map[string]any {
	names := []string{
		"/gc/cycles/total:gc-cycles",
		"/cpu/classes/gc/total:cpu-seconds",
		"/memory/classes/heap/objects:bytes",
		"/gc/heap/objects:objects",
		"/memory/classes/total:bytes",
		"/memory/classes/heap/released:bytes",
		"/sched/goroutines:goroutines",
	}
	samples := make([]metrics.Sample, len(names))
	for i, n := range names {
		samples[i].Name = n
	}
	metrics.Read(samples)
	uintOf := func(i int) uint64 {
		if samples[i].Value.Kind() == metrics.KindUint64 {
			return samples[i].Value.Uint64()
		}
		return 0
	}
	floatOf := func(i int) float64 {
		if samples[i].Value.Kind() == metrics.KindFloat64 {
			return samples[i].Value.Float64()
		}
		return 0
	}
	return map[string]any{
		"gcCycles":          uintOf(0),
		"gcCpuSeconds":      floatOf(1),
		"liveHeapBytes":     uintOf(2),
		"heapObjects":       uintOf(3),
		"totalMemoryBytes":  uintOf(4),
		"heapReleasedBytes": uintOf(5),
		"goroutines":        uintOf(6),
		"gomaxprocs":        runtime.GOMAXPROCS(0),
	}
}
