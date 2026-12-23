package nodeunlock

import (
	"sort"
	"strings"
)

// 12 个解锁平台的稳定 ID(与探测表、面板和上游 routing.policies[].unlockFilter 一致)。
// 顺序:6 个流媒体在前,6 个 AI 在后。
func PlatformIDs() []string {
	out := make([]string, 0, len(streamingProviders)+len(aiProviders))
	for _, p := range streamingProviders {
		out = append(out, p.id)
	}
	for _, p := range aiProviders {
		out = append(out, p.id)
	}
	return out
}

// CapabilityIDs 返回目标分流 unlockFilter 可选的 13 个解锁能力项
// (Netflix 分 netflix:full / netflix:originals,其余 11 个平台同名)。
func CapabilityIDs() []string {
	return []string{
		"tiktok", "primevideo", "disneyplus", "netflix:full", "netflix:originals",
		"max", "4gtv", "chatgpt", "claude", "gemini", "copilot", "grok", "dola",
	}
}

// NormalizeCapability 规范化一个解锁能力项(小写、去空白);未知返回空串。
func NormalizeCapability(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	for _, c := range CapabilityIDs() {
		if c == id {
			return id
		}
	}
	return ""
}

// ItemCapabilities 把单个探测结论折算成解锁能力 token。
// Netflix:yes/full -> netflix:full;originals -> netflix:originals;其余 yes/originals 记平台名。
func ItemCapabilities(it Item) []string {
	if it.ID == "netflix" {
		switch it.Status {
		case StatusYes:
			if it.Detail == DetailFull || it.Detail == "" {
				return []string{"netflix:full", "netflix:originals"}
			}
		case StatusOriginals:
			return []string{"netflix:originals"}
		}
		return nil
	}
	if PlatformUnlocked(it.Status) && IsPlatform(it.ID) {
		return []string{it.ID}
	}
	return nil
}

// ItemsCapabilities 把一组结论折算成去重排序的能力 token 列表。
func ItemsCapabilities(items []Item) []string {
	seen := map[string]bool{}
	for _, it := range items {
		for _, c := range ItemCapabilities(it) {
			seen[c] = true
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// IsPlatform 判断 id 是否属于 12 个已知平台之一。
func IsPlatform(id string) bool {
	for _, p := range streamingProviders {
		if p.id == id {
			return true
		}
	}
	for _, p := range aiProviders {
		if p.id == id {
			return true
		}
	}
	return false
}

// PlatformUnlocked 判断平台结论是否满足「已解锁」：yes 或 originals(仅自制剧)都算可用。
// failed / no / banned / restricted 不算。
func PlatformUnlocked(status string) bool {
	return status == StatusYes || status == StatusOriginals
}

// ItemStatus 在一份 Result 里查某个平台的结论。
func (r *Result) ItemStatus(platform string) (Item, bool) {
	if r == nil {
		return Item{}, false
	}
	for _, it := range r.Streaming {
		if it.ID == platform {
			return it, true
		}
	}
	for _, it := range r.AI {
		if it.ID == platform {
			return it, true
		}
	}
	return Item{}, false
}

// AllItems 按固定顺序返回流媒体 + AI 的全部项。
func (r *Result) AllItems() []Item {
	if r == nil {
		return nil
	}
	out := make([]Item, 0, len(r.Streaming)+len(r.AI))
	out = append(out, r.Streaming...)
	out = append(out, r.AI...)
	return out
}
