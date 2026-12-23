package mihomo

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

var failoverPersistMu sync.Mutex

// PersistFailoverSelection 对应上游 526 的 PersistMihomoFailoverSelection:
//   - 读 mihomo.yaml,找到名为 group 的 select 组,把 target 移到 proxies 第一位(保持其余成员顺序);
//     已经第一位时不重写文件;
//   - 重写后从配置里所有 select 组的第一选择汇总出 selections 更新表(按 mihomo 原始成员名,
//     如 DIRECT / REJECT / 节点 tag),由调用方合并进 selections 快照;
//   - 组不存在 / 组不是 select / target 不在组成员里都返回错误,且一个字节都不写(不误持久化)。
func PersistFailoverSelection(path, group, target string) (map[string]any, error) {
	if group == "" || target == "" {
		return nil, errors.New("缺少组名或切换目标")
	}
	failoverPersistMu.Lock()
	defer failoverPersistMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := ParseYAML(raw)
	if err != nil {
		return nil, err
	}
	groups, ok := cfg["proxy-groups"].([]any)
	if !ok {
		return nil, errors.New("mihomo 配置里没有 proxy-groups")
	}
	found := false
	changed := false
	for _, item := range groups {
		g, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := g["name"].(string)
		if name != group {
			continue
		}
		typ, _ := g["type"].(string)
		if typ != "select" {
			return nil, fmt.Errorf("mihomo 组 %q 不是 select 类型", group)
		}
		found = true
		proxies, ok := g["proxies"].([]any)
		if !ok {
			return nil, fmt.Errorf("mihomo 组 %q 没有成员列表", group)
		}
		pos := -1
		for i, p := range proxies {
			if s, ok := p.(string); ok && s == target {
				pos = i
				break
			}
		}
		if pos < 0 {
			return nil, fmt.Errorf("目标 %q 不在 mihomo 组 %q 的成员里", target, group)
		}
		if pos > 0 {
			reordered := make([]any, 0, len(proxies))
			reordered = append(reordered, target)
			for i, p := range proxies {
				if i == pos {
					continue
				}
				reordered = append(reordered, p)
			}
			g["proxies"] = reordered
			changed = true
		}
		break
	}
	if !found {
		return nil, fmt.Errorf("mihomo 配置里没有名为 %q 的 select 组", group)
	}
	if changed {
		text, err := MarshalYAML(cfg)
		if err != nil {
			return nil, err
		}
		if err := store.WriteFileAtomic(path, text, 0o600); err != nil {
			return nil, err
		}
	}
	// 与上游一致:从调整后的配置重新汇总所有 select 组的第一选择,供调用方合并进快照。
	updates := map[string]any{}
	for _, item := range groups {
		g, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if typ, _ := g["type"].(string); typ != "select" {
			continue
		}
		name, _ := g["name"].(string)
		proxies, _ := g["proxies"].([]any)
		if name == "" || len(proxies) == 0 {
			continue
		}
		if first, ok := proxies[0].(string); ok && first != "" {
			updates[name] = first
		}
	}
	return updates, nil
}
