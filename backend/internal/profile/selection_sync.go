package profile

import (
	"context"
	"strings"
)

// selectionStoredDefault 把实际选中的内置出站名折回档案里的占位符(direct / block),
// 其余组名原样保存。空的内置名表示不映射。
func selectionStoredDefault(pick, directTag, blockTag string) string {
	switch {
	case directTag != "" && pick == directTag:
		return "direct"
	case blockTag != "" && pick == blockTag:
		return "block"
	case pick == "DIRECT":
		return "direct"
	case pick == "REJECT":
		return "block"
	}
	return pick
}

// PersistSelectionDefaults 把当前选择写回档案的「选择即默认」字段:
// routing.policies[].default(按站点集同名)与 routing.fallbackDefault(按兜底名)。
// 读改写都在存储锁内完成,不会和并发档案保存互相覆盖;没有任何变化时返回 false 且不写库。
func (s *Service) PersistSelectionDefaults(ctx context.Context, selections map[string]any, directTag, blockTag string) (bool, error) {
	if len(selections) == 0 {
		return false, nil
	}
	stored := map[string]any{}
	changed := false
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		routing, ok := cur["routing"].(map[string]any)
		if !ok || routing == nil {
			return nil
		}
		rpatch := map[string]any{}
		if list, ok := routing["policies"].([]any); ok && len(list) > 0 {
			np := make([]any, len(list))
			policiesChanged := false
			for i, item := range list {
				m, ok := item.(map[string]any)
				if !ok {
					np[i] = item
					continue
				}
				name, _ := m["name"].(string)
				picked, _ := selections[strings.TrimSpace(name)].(string)
				if name == "" || picked == "" {
					np[i] = item
					continue
				}
				next := selectionStoredDefault(picked, directTag, blockTag)
				if old, _ := m["default"].(string); old == next {
					np[i] = item
					continue
				}
				cp := make(map[string]any, len(m))
				for k, v := range m {
					cp[k] = v
				}
				cp["default"] = next
				np[i] = cp
				policiesChanged = true
			}
			if policiesChanged {
				rpatch["policies"] = np
			}
		}
		fallbackName, _ := routing["fallbackName"].(string)
		fallbackName = strings.TrimSpace(fallbackName)
		if fallbackName == "" {
			fallbackName = "其他"
		}
		if picked, _ := selections[fallbackName].(string); picked != "" {
			next := selectionStoredDefault(picked, directTag, blockTag)
			if old, _ := routing["fallbackDefault"].(string); old != next {
				rpatch["fallbackDefault"] = next
			}
		}
		if len(rpatch) == 0 {
			return nil
		}
		clean := prepare(cur, map[string]any{"routing": rpatch})
		merged := Merge(cur, clean)
		s.migrate(ctx, merged)
		dropRemovedKeys(merged)
		if err := CheckWithReserved(merged, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		stored = merged
		changed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// RenameGroupReferences 在同一个存储写事务里把档案中按组名引用的地方迁到新组名:
// routing.policies[].default、routing.fallbackDefault、clientRoutes[].outbound。
// 组改名时由回调调用;读改写一次完成,避免先读后写覆盖并发的档案修改。
func (s *Service) RenameGroupReferences(ctx context.Context, renames map[string]string) (bool, error) {
	if len(renames) == 0 {
		return false, nil
	}
	stored := map[string]any{}
	changed := false
	err := s.updateProfileStorage(&stored, func() error {
		cur := effective(stored)
		s.migrate(ctx, cur)
		patch := map[string]any{}
		if routing, ok := cur["routing"].(map[string]any); ok && routing != nil {
			rpatch := map[string]any{}
			if policies, ok := routing["policies"].([]any); ok {
				np := make([]any, len(policies))
				policiesChanged := false
				for i, item := range policies {
					m, ok := item.(map[string]any)
					if !ok {
						np[i] = item
						continue
					}
					def, _ := m["default"].(string)
					to, hit := renames[def]
					if !hit || to == "" {
						np[i] = item
						continue
					}
					cp := make(map[string]any, len(m))
					for k, v := range m {
						cp[k] = v
					}
					cp["default"] = to
					np[i] = cp
					policiesChanged = true
				}
				if policiesChanged {
					rpatch["policies"] = np
				}
			}
			if fb, _ := routing["fallbackDefault"].(string); fb != "" {
				if to, hit := renames[fb]; hit && to != "" {
					rpatch["fallbackDefault"] = to
				}
			}
			if len(rpatch) > 0 {
				patch["routing"] = rpatch
			}
		}
		if routes, ok := cur["clientRoutes"].([]any); ok {
			nr := make([]any, len(routes))
			routesChanged := false
			for i, rv := range routes {
				m, ok := rv.(map[string]any)
				if !ok {
					nr[i] = rv
					continue
				}
				ob, _ := m["outbound"].(string)
				to, hit := renames[ob]
				if !hit || to == "" {
					nr[i] = rv
					continue
				}
				cp := make(map[string]any, len(m))
				for k, v := range m {
					cp[k] = v
				}
				cp["outbound"] = to
				nr[i] = cp
				routesChanged = true
			}
			if routesChanged {
				patch["clientRoutes"] = nr
			}
		}
		if len(patch) == 0 {
			return nil
		}
		clean := prepare(cur, patch)
		merged := Merge(cur, clean)
		s.migrate(ctx, merged)
		dropRemovedKeys(merged)
		if err := CheckWithReserved(merged, s.reservedFor(ctx)); err != nil {
			return &ValidationError{Msg: err.Error()}
		}
		stored = merged
		changed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}
