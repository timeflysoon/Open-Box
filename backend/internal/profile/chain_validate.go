package profile

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

var chainIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// checkChainProxies 对应上游 validateChainProxies(panel/server/engine/chain-proxy.mjs):
// 形状、id、名称、上游及节点内容解析，错误文案与 462/511 对齐。
func checkChainProxies(p map[string]any) error {
	raw, ok := p["chainProxies"]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return fmt.Errorf("chainProxies must be an array")
	}
	if len(list) > 64 {
		return fmt.Errorf("chainProxies: at most 64 entries")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok || m == nil {
			return fmt.Errorf("chainProxies entries must be objects")
		}
		id, _ := m["id"].(string)
		if !chainIDRe.MatchString(id) {
			return fmt.Errorf("chainProxies[].id must match /^[A-Za-z0-9_-]{1,40}$/")
		}
		if ids[id] {
			return fmt.Errorf("chainProxies[].id duplicated: %s", id)
		}
		ids[id] = true
		if en, has := m["enabled"]; has {
			if _, ok := en.(bool); !ok {
				return fmt.Errorf("chainProxies[].enabled must be a boolean")
			}
		}
		nameRaw, isStr := m["name"].(string)
		name := strings.TrimSpace(nameRaw)
		if !isStr || name == "" || utf8.RuneCountInString(nameRaw) > 64 {
			return fmt.Errorf("链式代理的名称不能为空(最多 64 个字符)")
		}
		// 511:链式代理名就是出站 tag,"." / ".." / 含 "/" 一律不行
		if outboundNameInvalid(name) {
			return fmt.Errorf("链式代理名称「%s」不能为 .、.. 或包含 /", name)
		}
		if names[name] {
			return fmt.Errorf("链式代理名称重复:「%s」", name)
		}
		names[name] = true
		up, isStr := m["upstream"].(string)
		up = strings.TrimSpace(up)
		if !isStr || up == "" {
			return fmt.Errorf("链式代理「%s」还没有选上游", name)
		}
		if up == name {
			return fmt.Errorf("链式代理「%s」的上游不能是它自己", name)
		}
		link, isStr := m["link"].(string)
		if !isStr || utf8.RuneCountInString(link) > 16384 {
			return fmt.Errorf("链式代理「%s」的节点内容无效", name)
		}
		if _, err := sub.ParseChainNode(link); err != nil {
			return fmt.Errorf("链式代理「%s」:%s", name, err.Error())
		}
	}
	return nil
}
