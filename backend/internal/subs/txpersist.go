package subs

import (
	"context"
	"fmt"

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
	if err := s.persistWith(tx, recs, nodes); err != nil {
		return err
	}
	var saved *savedLoginSession
	if opt.session != nil && opt.session.sess != nil {
		sealPassword := false
		for i := range recs {
			if recs[i].loginIDOf() == opt.session.sess.ID && autoUpdateEnabled(recs[i].AutoUpdate) {
				sealPassword = true
				break
			}
		}
		saved, err = s.saveLoginSessionInTx(ctx, tx, opt.session.sess, sealPassword)
		if err != nil {
			return err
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
	s.applySavedLoginSession(saved)
	s.notify()
	return nil
}
