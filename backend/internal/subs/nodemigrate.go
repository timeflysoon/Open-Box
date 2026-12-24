package subs

import (
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/nodeidentity"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// computeDisplacedRenames 比较同一订阅更新前后的节点，返回「同一个物理节点换了 tag」的映射。
// 516 起改用共享 nodeidentity：按订阅 + 稳定连接指纹分桶，结合 originalTag 与
// autoRenameBase({seq}) 处理序号漂移/去重后缀，不误配手工改名节点。
func computeDisplacedRenames(before, after []sub.Node) map[string]string {
	return nodeidentity.Renames(before, after)
}

// poolNodeList 把按订阅分组的节点池摊成带 subscriptionId 的节点列表（供身份映射分桶）。
// 不改内存里的节点；订阅顺序稳定，桶内顺序保持解析后的原始顺序。
func poolNodeList(recs []Record, nodes map[string][]sub.Node) []sub.Node {
	out := make([]sub.Node, 0, len(nodes))
	for _, r := range recs {
		for _, n := range nodes[r.ID] {
			n.SubscriptionID = r.ID
			out = append(out, n)
		}
	}
	return out
}

// computePoolRenames 比较整份旧/新节点池的身份映射：除本次修改的订阅外，其它订阅里
// 因重名去重/顶替发生改名的节点也一并迁移引用（516）。
func computePoolRenames(oldRecs []Record, oldNodes map[string][]sub.Node, newRecs []Record, newNodes map[string][]sub.Node) map[string]string {
	return nodeidentity.Renames(poolNodeList(oldRecs, oldNodes), poolNodeList(newRecs, newNodes))
}

// migrateNodeReferencesTx 在订阅/节点写入的同一个 SQLite 事务里迁移所有 main 已支持的节点名引用:
//   - openbox/selections、openbox/selections-pending 的选中节点值;
//   - openbox/groups 的组成员,含故障转移各页签 lanes[].members;
//   - openbox/profile 的 chainProxies[].upstream、routing.policies[].default、
//     routing.fallbackDefault、routing.custom.tabs[].outbound、routing.custom.rules[].outbound、
//     clientRoutes[].outbound、servers[].outbound。
//
// 直接操作存储里的原始 JSON 结构而不是调各服务:一是与订阅写入共享事务且不重复拿锁,
// 二是这些引用字段在用户没碰其它设置时必须原样保留(包括共享服务器凭据的封存字段)。
func migrateNodeReferencesTx(tx *store.Tx, renames map[string]string) error {
	if len(renames) == 0 {
		return nil
	}
	if err := migrateSelectionNodeRefsTx(tx, renames); err != nil {
		return err
	}
	if err := migrateGroupNodeRefsTx(tx, renames); err != nil {
		return err
	}
	if err := migrateProfileNodeRefsTx(tx, renames); err != nil {
		return err
	}
	return nil
}

func migrateStringRef(m map[string]any, key string, renames map[string]string) bool {
	cur, ok := m[key].(string)
	if !ok || cur == "" {
		return false
	}
	to, hit := renames[cur]
	if !hit || to == "" || to == cur {
		return false
	}
	m[key] = to
	return true
}

func migrateSelectionNodeRefsTx(tx *store.Tx, renames map[string]string) error {
	for _, key := range []string{"selections", "selections-pending"} {
		var raw map[string]any
		found, err := tx.Load(key, &raw)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", key, err)
		}
		if !found || len(raw) == 0 {
			continue
		}
		changed := false
		for k, v := range raw {
			if strings.HasPrefix(k, "__uf:") {
				continue
			}
			tag, ok := v.(string)
			if !ok || tag == "" || k == "" {
				continue
			}
			if to, hit := renames[tag]; hit && to != "" && to != tag {
				raw[k] = to
				changed = true
			}
		}
		if !changed {
			continue
		}
		if err := tx.Save(key, raw); err != nil {
			return fmt.Errorf("写入 %s 失败: %w", key, err)
		}
	}
	return nil
}

func migrateMemberList(list []any, renames map[string]string) ([]any, bool) {
	out := make([]any, 0, len(list))
	changed := false
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			out = append(out, item)
			continue
		}
		if to, hit := renames[s]; hit && to != "" && to != s {
			s = to
			changed = true
		}
		out = append(out, s)
	}
	if !changed {
		return list, false
	}
	// 改名后可能与同组另一个成员重名:按第一次出现去重,保持顺序。
	seen := map[string]bool{}
	deduped := make([]any, 0, len(out))
	for _, item := range out {
		if s, ok := item.(string); ok {
			if seen[s] {
				continue
			}
			seen[s] = true
		}
		deduped = append(deduped, item)
	}
	return deduped, true
}

func migrateGroupList(list []any, renames map[string]string) bool {
	changed := false
	for _, item := range list {
		g, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if ms, ok := g["members"].([]any); ok {
			if next, ch := migrateMemberList(ms, renames); ch {
				g["members"] = next
				changed = true
			}
		}
		if lanes, ok := g["lanes"].([]any); ok {
			for _, lv := range lanes {
				lm, ok := lv.(map[string]any)
				if !ok {
					continue
				}
				if ms, ok := lm["members"].([]any); ok {
					if next, ch := migrateMemberList(ms, renames); ch {
						lm["members"] = next
						changed = true
					}
				}
			}
		}
	}
	return changed
}

func migrateGroupNodeRefsTx(tx *store.Tx, renames map[string]string) error {
	var raw any
	found, err := tx.Load("groups", &raw)
	if err != nil {
		return fmt.Errorf("读取节点组失败: %w", err)
	}
	if !found || raw == nil {
		return nil
	}
	var changed bool
	switch v := raw.(type) {
	case []any:
		changed = migrateGroupList(v, renames)
	case map[string]any:
		list, ok := v["groups"].([]any)
		if !ok {
			return nil
		}
		changed = migrateGroupList(list, renames)
	default:
		return nil
	}
	if !changed {
		return nil
	}
	if err := tx.Save("groups", raw); err != nil {
		return fmt.Errorf("写入节点组失败: %w", err)
	}
	return nil
}

func migrateOutboundList(list []any, renames map[string]string) bool {
	changed := false
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if migrateStringRef(m, "outbound", renames) {
			changed = true
		}
	}
	return changed
}

func migrateProfileNodeRefsTx(tx *store.Tx, renames map[string]string) error {
	var raw map[string]any
	found, err := tx.Load("profile", &raw)
	if err != nil {
		return fmt.Errorf("读取档案失败: %w", err)
	}
	if !found || raw == nil {
		return nil
	}
	changed := false
	if list, ok := raw["chainProxies"].([]any); ok {
		for _, item := range list {
			m, ok := item.(map[string]any)
			if ok && migrateStringRef(m, "upstream", renames) {
				changed = true
			}
		}
	}
	if routing, ok := raw["routing"].(map[string]any); ok && routing != nil {
		if policies, ok := routing["policies"].([]any); ok {
			for _, item := range policies {
				m, ok := item.(map[string]any)
				if ok && migrateStringRef(m, "default", renames) {
					changed = true
				}
			}
		}
		if migrateStringRef(routing, "fallbackDefault", renames) {
			changed = true
		}
		if custom, ok := routing["custom"].(map[string]any); ok && custom != nil {
			for _, key := range []string{"tabs", "rules"} {
				if list, ok := custom[key].([]any); ok {
					if migrateOutboundList(list, renames) {
						changed = true
					}
				}
			}
		}
	}
	for _, key := range []string{"clientRoutes", "servers"} {
		if list, ok := raw[key].([]any); ok {
			if migrateOutboundList(list, renames) {
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	if err := tx.Save("profile", raw); err != nil {
		return fmt.Errorf("写入档案失败: %w", err)
	}
	return nil
}
