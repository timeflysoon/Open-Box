// Package taskmetrics 记录后台任务每轮耗时,给诊断包的 taskMetrics 一段用(对齐上游 v0.1.526)。
//
// 只保留固定长度的最近样本(16 次)和累计值;任务名固定,不按用户输入建 key。
package taskmetrics

import (
	"sync"
	"time"
)

const recentCap = 16

type stat struct {
	runs     uint64
	errors   uint64
	totalDur uint64 // 微秒
	lastDur  uint64
	maxDur   uint64
	lastAt   int64 // 毫秒时间戳
	recent   []uint64
}

var (
	mu  sync.Mutex
	all = map[string]*stat{}
)

// 固定任务名(除例外 C 的 business_pref.poll 外与上游 526 一致)。启动即登记,还没跑过的显示 runs=0。
var defaultNames = []string{
	"bandwidth.cycle", "latency.harvest", "quality.tick", "scheduler.tick",
	"sqlite.write_tx", "traffic.flush", "traffic.poll", "unlock.run", "watchdog.check",
}

func init() {
	for _, n := range defaultNames {
		all[n] = &stat{recent: make([]uint64, 0, recentCap)}
	}
}

// Register 预先登记一个任务名(没有则建空统计)。
func Register(name string) {
	mu.Lock()
	defer mu.Unlock()
	if all[name] == nil {
		all[name] = &stat{recent: make([]uint64, 0, recentCap)}
	}
}

// Observe 记一次任务耗时;err != nil 计入 errors。durUs 小于 0 按 0。
func Observe(name string, d time.Duration, err error) {
	us := d.Microseconds()
	if us < 0 {
		us = 0
	}
	now := time.Now().UnixMilli()
	mu.Lock()
	defer mu.Unlock()
	s := all[name]
	if s == nil {
		s = &stat{recent: make([]uint64, 0, recentCap)}
		all[name] = s
	}
	s.runs++
	if err != nil {
		s.errors++
	}
	s.totalDur += uint64(us)
	s.lastDur = uint64(us)
	if uint64(us) > s.maxDur {
		s.maxDur = uint64(us)
	}
	s.lastAt = now
	if len(s.recent) >= recentCap {
		copy(s.recent, s.recent[1:])
		s.recent[len(s.recent)-1] = uint64(us)
	} else {
		s.recent = append(s.recent, uint64(us))
	}
}

// Snapshot 返回诊断包里的 taskMetrics 形状:任务名 → 汇总。
func Snapshot() map[string]any {
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]any, len(all))
	for name, s := range all {
		recent := make([]uint64, len(s.recent))
		copy(recent, s.recent)
		avg := uint64(0)
		if s.runs > 0 {
			avg = s.totalDur / s.runs
		}
		out[name] = map[string]any{
			"runs": s.runs, "errors": s.errors,
			"totalDurUs": s.totalDur, "avgDurUs": avg, "lastDurUs": s.lastDur, "maxDurUs": s.maxDur,
			"lastAt": s.lastAt, "recentUs": recent,
		}
	}
	return out
}

// Reset 清空(测试用)。
func Reset() {
	mu.Lock()
	all = map[string]*stat{}
	for _, n := range defaultNames {
		all[n] = &stat{recent: make([]uint64, 0, recentCap)}
	}
	mu.Unlock()
}
