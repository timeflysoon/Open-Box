package subs

import (
	"context"
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// persistOptions 携带与订阅/节点必须同事务提交的附加写入。
type persistOptions struct {
	renames  map[string]string
	session  *sessionWrite
	validate func(*store.Tx) error
}

// persistTx 在单个 SQLite 事务里写订阅元数据、节点、登录凭据与节点改名引用迁移;
// 任一步失败都整体回滚,提交成功后才更新内存会话缓存并唤醒订阅长轮询。
func (s *Service) persistTx(ctx context.Context, recs []Record, nodes map[string][]sub.Node, opt persistOptions) error {
	starter, ok := s.st.(interface{ BeginTx() (*store.Tx, error) })
	if !ok {
		return fmt.Errorf("存储不支持事务,无法保存订阅")
	}
	tx, err := starter.BeginTx()
	if err != nil {
		return fmt.Errorf("开启保存事务失败: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if opt.validate != nil {
		if err := opt.validate(tx); err != nil {
			return err
		}
	}
	if len(opt.renames) > 0 {
		for i := range recs {
			old := strings.TrimSpace(recs[i].ProxyOutbound)
			if old == "" {
				continue
			}
			if to, ok := opt.renames[old]; ok && to != "" && to != old {
				recs[i].ProxyOutbound = to
			}
		}
	}
	if err := s.persistWith(tx, recs, nodes); err != nil {
		return err
	}
	// 保存订阅时同步把订阅记录上的 proxyOutbound 写到对应登录会话，刷新/自动重登沿用同一出口。
	sessionProxy := map[string]string{}
	for i := range recs {
		if id := recs[i].loginIDOf(); id != "" {
			sessionProxy[id] = strings.TrimSpace(recs[i].ProxyOutbound)
		}
	}
	var savedSessions []*savedLoginSession
	if opt.session != nil && opt.session.sess != nil {
		sess := opt.session.sess
		if proxy, ok := sessionProxy[sess.ID]; ok && sess.ProxyOutbound != proxy {
			cp := *sess
			cp.ProxyOutbound = proxy
			sess = &cp
		}
		sealPassword := false
		for i := range recs {
			if recs[i].loginIDOf() == sess.ID && autoUpdateEnabled(recs[i].AutoUpdate) {
				sealPassword = true
				break
			}
		}
		saved, err := s.saveLoginSessionInTx(ctx, tx, sess, sealPassword)
		if err != nil {
			return err
		}
		savedSessions = append(savedSessions, saved)
	}
	for loginID, proxy := range sessionProxy {
		if opt.session != nil && opt.session.sess != nil && opt.session.sess.ID == loginID {
			continue
		}
		ss, err := s.updateLoginSessionProxyInTx(tx, loginID, proxy)
		if err != nil {
			return err
		}
		if ss != nil {
			savedSessions = append(savedSessions, ss)
		}
	}
	if len(opt.renames) > 0 {
		if err := migrateNodeReferencesTx(tx, opt.renames); err != nil {
			return fmt.Errorf("迁移节点引用失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	for _, ss := range savedSessions {
		s.applySavedLoginSession(ss)
	}
	s.notify()
	return nil
}
