package nodeunlock

import (
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/unlockfilter"
)

// UnlockDerivedPrefix / UnlockBlockTag 是目标分流解锁派生组与严格拒绝组(对齐上游 v0.1.515)。
const (
	UnlockDerivedPrefix = "__uf:"
	UnlockBlockTag      = "__uf:block"
)

// UnlockPolicy 是档案里一条带解锁筛选的目标分流。
type UnlockPolicy struct {
	ID       string
	Name     string
	Enabled  bool
	Required []string
	Mode     string // and / or
	Default  string
}

// Active 判断策略是否启用了解锁筛选。
func (p UnlockPolicy) Active() bool { return p.Enabled && len(p.Required) > 0 }

// DerivedTag 返回该策略对应的内部派生组 tag:__uf:<8 位指纹>。
func (p UnlockPolicy) DerivedTag() string {
	return unlockfilter.DerivedPrefix + UnlockFilterHash8(p.Required, p.Mode)
}

// Key 是状态映射 policies 里的键(优先 id,否则 name)。
func (p UnlockPolicy) Key() string {
	if p.ID != "" {
		return p.ID
	}
	return p.Name
}

// NormalizeUnlockFilterMode 规范化模式,空串按 and。
func NormalizeUnlockFilterMode(mode string) string { return unlockfilter.NormalizeMode(mode) }

// UnlockFilterHash8 计算解锁筛选条件的 8 位稳定指纹(能力项小写排序后与模式一起哈希)。
func UnlockFilterHash8(capabilities []string, mode string) string {
	return unlockfilter.Hash8(capabilities, mode)
}

// ParseUnlockPolicies 从完整档案里读出带 unlockFilter 的目标分流规则。
func ParseUnlockPolicies(profile map[string]any) []UnlockPolicy {
	routing, _ := profile["routing"].(map[string]any)
	if routing == nil {
		return nil
	}
	list, _ := routing["policies"].([]any)
	out := make([]UnlockPolicy, 0)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		filterRaw, has := m["unlockFilter"]
		if !has {
			continue
		}
		var listVal []string
		switch x := filterRaw.(type) {
		case []any:
			for _, it := range x {
				if s, ok := it.(string); ok {
					if id := NormalizeCapability(s); id != "" {
						listVal = append(listVal, id)
					}
				}
			}
		case []string:
			for _, s := range x {
				if id := NormalizeCapability(s); id != "" {
					listVal = append(listVal, id)
				}
			}
		}
		required := NormalizeCapabilityList(listVal)
		if len(required) == 0 {
			continue
		}
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		enabled := true
		if v, ok := m["enabled"].(bool); ok {
			enabled = v
		}
		mode, _ := m["unlockFilterMode"].(string)
		def, _ := m["default"].(string)
		out = append(out, UnlockPolicy{
			ID: strings.TrimSpace(id), Name: strings.TrimSpace(name), Enabled: enabled,
			Required: required, Mode: NormalizeUnlockFilterMode(mode), Default: def,
		})
	}
	return out
}

// UnlockPolicyStatus 是 /unlock-schedule/status 里每条策略的解锁匹配摘要(字段对齐 v0.1.526 实测)。
type UnlockPolicyStatus struct {
	PolicyID            string   `json:"policyId"`
	Status              string   `json:"status"`
	LogicalTarget       string   `json:"logicalTarget"`
	EffectiveOutbound   string   `json:"effectiveOutbound"`
	Filter              []string `json:"filter"`
	FilterMode          string   `json:"filterMode"`
	MatchedCount        int      `json:"matchedCount"`
	TotalCount          int      `json:"totalCount"`
	UntestedCount       int      `json:"untestedCount"`
	MatchedNodes        []string `json:"matchedNodes,omitempty"`
	UntestedNodes       []string `json:"untestedNodes,omitempty"`
	ExcludedManualLanes bool     `json:"excludedManualLanes"`
	UpdatedAt           int64    `json:"updatedAt"`
}
