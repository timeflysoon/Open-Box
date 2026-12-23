package subs

import "errors"

// 526 的订阅刷新并发保护(subscriptionRefreshGuard):
//   - 每次刷新/带重新拉取的更新开始时调用 beginRefresh,给该订阅发一个新代际;更早的在途请求即变旧(stale);
//   - 提交前在写锁内检查 isStale:被更新的请求抢先则返回 ErrRefreshSuperseded(HTTP 409);
//   - 非刷新类修改(改名、开关等)不换代际,只递增 modSeq;在途刷新提交时发现记录被改过返回
//     ErrModifiedWhileRefreshing(HTTP 400),不覆盖新修改。
var (
	ErrRefreshSuperseded       = errors.New("subscription was refreshed by a newer request")
	ErrModifiedWhileRefreshing = errors.New("subscription was modified while refreshing; refresh it again")
)

func (s *Service) beginRefresh(id string) uint64 {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if s.refreshGen == nil {
		s.refreshGen = map[string]uint64{}
	}
	s.refreshGen[id]++
	return s.refreshGen[id]
}

func (s *Service) refreshIsStale(id string, token uint64) bool {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	return s.refreshGen[id] != token
}

// bumpRefresh 让该订阅当前所有在途刷新/更新都过期(删除或整体恢复时用)。
func (s *Service) bumpRefresh(id string) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if s.refreshGen == nil {
		s.refreshGen = map[string]uint64{}
	}
	s.refreshGen[id]++
}

// bumpAllRefreshes 让所有已登记的在途刷新/更新都过期(整体恢复/重排替换数据时用)。
func (s *Service) bumpAllRefreshes() {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	for id := range s.refreshGen {
		s.refreshGen[id]++
	}
}

func (s *Service) modSeqOf(id string) uint64 {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	return s.modSeq[id]
}

func (s *Service) bumpMod(id string) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if s.modSeq == nil {
		s.modSeq = map[string]uint64{}
	}
	s.modSeq[id]++
}
