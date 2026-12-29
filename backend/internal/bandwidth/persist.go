package bandwidth

import (
	"context"
	"fmt"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

type histFileData struct {
	UpdatedAt    int64                  `json:"updatedAt"`
	Measurements map[string]Measurement `json:"measurements"`
}

const dailyUsageFile = "bandwidth-daily-usage"

// dailyUsageRecord 是 526 的今日测速用量持久化形状(与上游同键同字段)。
type dailyUsageRecord struct {
	Day      string `json:"day"`
	Bytes    int64  `json:"bytes"`
	Attempts int64  `json:"attempts"`
}

// LoadHistory 从数据目录读回上次的测量(进程启动时调用一次)。
func (s *Service) LoadHistory() {
	if s.Store == nil {
		return
	}
	var f histFileData
	if ok, err := s.Store.Load(histFile, &f); err == nil && ok && f.Measurements != nil {
		s.mu.Lock()
		s.measures = f.Measurements
		s.updated = f.UpdatedAt
		s.mu.Unlock()
	}
	// 526:今日用量独立存一份;坏数据忽略,不阻塞历史恢复。
	var usage dailyUsageRecord
	if ok, err := s.Store.Load(dailyUsageFile, &usage); err == nil && ok && usage.Day != "" {
		if usage.Bytes < 0 {
			usage.Bytes = 0
		}
		if usage.Attempts < 0 {
			usage.Attempts = 0
		}
		s.mu.Lock()
		s.todayDay = usage.Day
		s.todayBytes = usage.Bytes
		s.todayAttempts = usage.Attempts
		s.mu.Unlock()
	}
}

func (s *Service) saveDailyUsageLocked() error {
	if s.Store == nil {
		return nil
	}
	rec := dailyUsageRecord{Day: s.todayDay, Bytes: s.todayBytes, Attempts: s.todayAttempts}
	if err := s.Store.Save(dailyUsageFile, rec); err != nil {
		return fmt.Errorf("保存今日测速用量失败: %w", err)
	}
	return nil
}

func (s *Service) saveHistoryLocked() error {
	if s.Store == nil {
		return nil
	}
	f := histFileData{UpdatedAt: s.updated, Measurements: s.measures}
	if err := s.Store.Save(histFile, f); err != nil {
		return fmt.Errorf("保存测速历史失败: %w", err)
	}
	return nil
}

// KeepWindow 历史样本最长保留多久。优先档案 traffic.keepMonths(按约 30 天/月),最少 24 小时。
func (s *Service) KeepWindow(ctx context.Context) time.Duration {
	d := 24 * time.Hour
	if s.Profile == nil {
		return d
	}
	prof, err := s.Profile(ctx)
	if err != nil || prof == nil {
		return d
	}
	tr, _ := prof["traffic"].(map[string]any)
	if tr == nil {
		return d
	}
	months, _ := asInt(tr["keepMonths"])
	if months < 1 {
		months = 1
	}
	if months > 24 {
		months = 24
	}
	return time.Duration(months) * 30 * 24 * time.Hour
}

func (s *Service) pruneHistoryLocked(ctx context.Context) {
	win := s.KeepWindow(ctx)
	cut := s.now().Add(-win).UnixMilli()
	for name, m := range s.measures {
		h := m.History[:0]
		for _, sample := range m.History {
			if sample.At >= cut {
				h = append(h, sample)
			}
		}
		m.History = h
		s.measures[name] = m
	}
}

// EnqueueDue 把「启用定期检查」且已到下一次测速时刻(Settings.NextDue:按小时是距上次完成满 intervalHours,按天是隔 N 天后的 startHour 点)的节点排进队。
func (s *Service) EnqueueDue(ctx context.Context) (int, error) {
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return 0, err
	}
	nodes, err := s.listNodes(ctx)
	if err != nil {
		return 0, err
	}
	now := s.now()
	ts := now.UnixMilli()
	day := usageDayKey(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]queueItem{}
	}
	if s.measures == nil {
		s.measures = map[string]Measurement{}
	}
	n := 0
	for _, node := range nodes {
		if !node.Enabled {
			continue
		}
		if _, ok := s.pending[node.Name]; ok {
			continue
		}
		// 526:失败后的自动补测独立于常规周期;到点且当日尝试次数未满就重新入队。
		if st := s.attempts[node.Name]; st != nil && st.Day == day && st.RetryAt > 0 {
			if st.Attempts < bandwidthMaxDailyPerNode && ts >= st.RetryAt {
				st.RetryAt = 0
				s.pending[node.Name] = queueItem{SubID: node.SubscriptionID, RequestedAt: ts, Manual: false}
				n++
				continue
			}
			if st.Attempts >= bandwidthMaxDailyPerNode {
				st.RetryAt = 0
			}
		}
		m := s.measures[node.Name].forBasis(settings.Basis())
		if m.CompletedAt > 0 && now.Before(settings.NextDue(time.UnixMilli(m.CompletedAt).In(now.Location()))) {
			continue
		}
		s.pending[node.Name] = queueItem{SubID: node.SubscriptionID, RequestedAt: ts, Manual: false}
		n++
	}
	if n > 0 {
		s.updated = ts
	}
	return n, nil
}

// Loop 后台循环:按周期入队 + 消化队列。ctx 取消时退出。
func (s *Service) Loop(ctx context.Context) {
	s.LoadHistory()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		start := time.Now()
		_, _ = s.EnqueueDue(ctx)
		s.RunOnce(ctx)
		taskmetrics.Observe("bandwidth.cycle", time.Since(start), nil)
		if s.Tracker != nil && s.HasPendingManual() && s.Tracker.HasActiveClaims() {
			select {
			case <-ctx.Done():
				return
			case <-s.Tracker.NotifyCh():
			case <-t.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
