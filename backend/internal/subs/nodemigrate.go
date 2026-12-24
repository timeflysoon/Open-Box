package subs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

// nodeStableFingerprint 用节点里不随改名变化的字段算稳定指纹:用于在同一次订阅写入前后
// 识别「还是同一个节点」。tag / originalTag / region / rate / subscriptionId 都不算进去,
// 否则改名规则一改就认不出旧节点了。
func nodeStableFingerprint(n sub.Node) string {
	payload := struct {
		Type   string         `json:"type"`
		Server string         `json:"server"`
		Port   int            `json:"port"`
		Fields map[string]any `json:"fields"`
	}{Type: n.Type, Server: n.Server, Port: n.ServerPort, Fields: n.Fields}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// computeDisplacedRenames 比较同一订阅更新前后的节点集,找出「同一个物理节点换了 tag」的映射。
// 典型场景:刷新后新节点顶替了旧名字(如新来一个同名节点占了「A」),旧节点被去重成「A-2」;
// 这时旧引用 A 应当迁到旧节点的新名字 A-2,而不是被新来的节点继承。
// 映射只做一步替换(快照式),返回 nil 表示没有需要迁移的改名。
func computeDisplacedRenames(before, after []sub.Node) map[string]string {
	if len(before) == 0 || len(after) == 0 {
		return nil
	}
	oldFP := make([]string, len(before))
	for i := range before {
		oldFP[i] = nodeStableFingerprint(before[i])
	}
	newFP := make([]string, len(after))
	for i := range after {
		newFP[i] = nodeStableFingerprint(after[i])
	}
	usedNew := make([]bool, len(after))
	matchedOld := make([]bool, len(before))

	// 先配同名同指纹的节点:它们没有换名字,不产生迁移。
	for i, o := range before {
		if o.Tag == "" {
			continue
		}
		for j, n := range after {
			if usedNew[j] || n.Tag != o.Tag || newFP[j] != oldFP[i] {
				continue
			}
			usedNew[j] = true
			matchedOld[i] = true
			break
		}
	}

	renames := map[string]string{}
	for i, o := range before {
		if matchedOld[i] || o.Tag == "" {
			continue
		}
		found := -1
		for j := range after {
			if usedNew[j] || newFP[j] != oldFP[i] {
				continue
			}
			found = j
			break
		}
		if found < 0 {
			continue
		}
		usedNew[found] = true
		if n := after[found]; n.Tag != "" && n.Tag != o.Tag {
			if _, exists := renames[o.Tag]; !exists {
				renames[o.Tag] = n.Tag
			}
		}
	}
	if len(renames) == 0 {
		return nil
	}
	return renames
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
