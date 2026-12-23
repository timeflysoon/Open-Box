package contentfilter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// BackupRaw 导出原始规则集数组（与 511 备份 contentFilter 字段同形）。
func (s *Service) BackupRaw(ctx context.Context) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func parseBackup(raw json.RawMessage) (*file, error) {
	// 511:备份里的 contentFilter 必须是数组;{} / null 等形状一律不合法(不能按空集合放行)。
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '[' {
		return nil, &InputError{Msg: "内容过滤数据格式不对"}
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, &InputError{Msg: "内容过滤数据格式不对"}
	}
	if len(f.Sets) > MaxSets {
		return nil, &InputError{Msg: fmt.Sprintf("内容过滤规则集不能超过 %d 份", MaxSets)}
	}
	seen := map[string]bool{}
	for _, st := range f.Sets {
		if !idRe.MatchString(st.ID) {
			return nil, &InputError{Msg: "内容过滤规则 id 不合法"}
		}
		if seen[st.ID] {
			return nil, &InputError{Msg: "内容过滤规则 id 重复"}
		}
		seen[st.ID] = true
	}
	return &f, nil
}

// CheckBackup 校验备份里的 contentFilter 是否可导入，不写任何数据。
func (s *Service) CheckBackup(raw json.RawMessage) error {
	_, err := parseBackup(raw)
	return err
}

// RestoreBackup 用备份里的 contentFilter 整体替换当前规则集。
func (s *Service) RestoreBackup(_ context.Context, raw json.RawMessage) error {
	f, err := parseBackup(raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Store.Save(fileName, f); err != nil {
		return err
	}
	s.cache = nil
	return nil
}

// RestoreBackupTx 是事务版 RestoreBackup,供备份导入把内容过滤规则写进同一个事务。
// 缓存清空在事务提交前做也无害:回滚时下次读取会重新按库里的旧数据计算。
func (s *Service) RestoreBackupTx(_ context.Context, tx *store.Tx, raw json.RawMessage) error {
	f, err := parseBackup(raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := tx.Save(fileName, f); err != nil {
		return err
	}
	s.cache = nil
	return nil
}
