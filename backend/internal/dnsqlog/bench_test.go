package dnsqlog

import (
	"fmt"
	"testing"
	"time"
)

// BenchmarkSummarizeLargeWindow 模拟 24 个小时桶、每桶 300 个被拦截域名（48 小时保留上限内）
// 的 /summary 轮询负载：基线缓存应当让稳态读取不再逐桶聚合排序。
func BenchmarkSummarizeLargeWindow(b *testing.B) {
	l := New()
	at := t0
	end := hourOf(at)
	for i := 0; i < 24; i++ {
		h := end - int64(i)*int64(time.Hour/time.Millisecond)
		ag := &hourAgg{Queries: 3000 + i, Blocked: 900, Elapsed: 12000, Timed: 800, Domains: map[string]int{}}
		for j := 0; j < 300; j++ {
			ag.Domains[fmt.Sprintf("ads%d-%03d.example.com", i, j)] = 3 + (i+j)%7
		}
		l.hours[h] = ag
		l.dirty = true
	}
	_ = l.Summarize(at) // 预热：稳态轮询时基线已建好
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = l.Summarize(at)
	}
}
