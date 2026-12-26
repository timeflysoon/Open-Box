package unlockfilter

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// BuildMetadata 生成部署到 config.meta.json 的解锁派生元数据(对齐上游 v0.1.526):
//   - unlockDerived:  派生组 tag -> 过滤信息 / 匹配数 / 来源自动组;
//   - policyUnlockBindings: 所有启用策略(含 inactive_builtin / inactive_manual)的固定中转绑定;
//   - unlockEffectiveHash: 绑定 + 解锁相关 outbounds 的规范 JSON 64 位摘要。
func BuildMetadata(res *PlanResult) (map[string]any, map[string]any, string) {
	if res == nil {
		return nil, nil, ""
	}
	derived := map[string]any{}
	bindings := map[string]any{}
	for _, pp := range res.Policies {
		if pp.Kind == "active" {
			tag := pp.DerivedTag
			if tag == "" {
				tag = DerivedTag(pp.GroupID, pp.Policy.Required, pp.Policy.Mode)
			}
			filter := make([]string, 0, len(pp.Policy.Required))
			filter = append(filter, pp.Policy.Required...)
			failClosed := pp.EffectiveOutbound == BlockTag
			groupType := pp.LogicalGroupType
			if groupType == "" {
				groupType = "urltest"
			}
			derived[tag] = map[string]any{
				"excludedManualLanes": pp.ExcludedManualLanes,
				"failClosed":          failClosed,
				"filter":              filter,
				"filterMode":          NormalizeMode(pp.Policy.Mode),
				"matchedCount":        len(pp.Matched),
				"sourceGroupId":       pp.GroupID,
				"sourceGroupTag":      pp.LogicalTarget,
				"sourceGroupType":     groupType,
				"totalCount":          len(pp.Candidates),
			}
		}
		pid := pp.Policy.ID
		if pid == "" {
			pid = pp.Policy.Name
		}
		compileStatus := pp.Kind
		if pp.Kind == "active" {
			if pp.EffectiveOutbound == BlockTag {
				compileStatus = "blocked"
			} else {
				compileStatus = "active"
			}
		}
		b := map[string]any{
			"compileStatus":     compileStatus,
			"effectiveOutbound": pp.EffectiveOutbound,
			"execTag":           pp.WrapperTag,
			"logicalTarget":     pp.LogicalTarget,
			"policyId":          pid,
		}
		if pp.Kind == "active" {
			tag := pp.DerivedTag
			if tag == "" {
				tag = DerivedTag(pp.GroupID, pp.Policy.Required, pp.Policy.Mode)
			}
			b["derivedTag"] = tag
		}
		bindings[pp.Policy.Name] = b
	}
	if len(bindings) == 0 {
		return nil, nil, ""
	}

	// effectiveHash: bindings 按 policyName 排序、解锁 outbounds 按 tag 排序后取规范 JSON 的 sha256 前 16 位。
	names := make([]string, 0, len(bindings))
	for name := range bindings {
		names = append(names, name)
	}
	sort.Strings(names)
	bindingRows := make([]any, 0, len(names))
	for _, name := range names {
		bm, _ := bindings[name].(map[string]any)
		bindingRows = append(bindingRows, map[string]any{
			"policyName":        name,
			"policyId":          bm["policyId"],
			"logicalTarget":     bm["logicalTarget"],
			"effectiveOutbound": bm["effectiveOutbound"],
			"compileStatus":     bm["compileStatus"],
		})
	}
	outRows := hashOutboundRows(res)
	sort.SliceStable(outRows, func(i, j int) bool {
		return fmt.Sprint(outRows[i]["tag"]) < fmt.Sprint(outRows[j]["tag"])
	})
	sum := sha256.Sum256([]byte(canonicalCompactJSON(map[string]any{"bindings": bindingRows, "outbounds": outRows})))
	effectiveHash := hex.EncodeToString(sum[:])[:16]
	return derived, bindings, effectiveHash
}

func hashOutboundRows(res *PlanResult) []map[string]any {
	rows := make([]map[string]any, 0)
	add := func(tag, typ string, outbounds []string) {
		row := map[string]any{"tag": tag, "type": typ}
		if len(outbounds) > 0 {
			row["outbounds"] = outbounds
		}
		rows = append(rows, row)
	}
	if res.NeedBlock {
		add(BlockTag, "block", nil)
	}
	for _, g := range res.Groups {
		if g.Failover != nil {
			for _, sg := range g.SubGroups {
				add(sg.Tag, "urltest", sg.Members)
			}
			add(g.Tag, "selector", g.Members)
			continue
		}
		typ := g.Type
		if typ == "" {
			typ = "urltest"
		}
		add(g.Tag, typ, g.Members)
	}
	for _, pp := range res.Policies {
		add(pp.WrapperTag, "selector", []string{pp.EffectiveOutbound})
	}
	return rows
}

// ExecPolicyName 把内部包装 selector tag(__uf:p:<id>)映射回策略名;非包装 tag 返回空串。
func ExecPolicyName(meta map[string]any, tag string) string {
	if tag == "" || len(meta) == 0 {
		return ""
	}
	m, ok := meta["policyUnlockBindings"].(map[string]any)
	if !ok {
		return ""
	}
	for name, raw := range m {
		b, _ := raw.(map[string]any)
		if b == nil {
			continue
		}
		if execTag, _ := b["execTag"].(string); execTag != "" && execTag == tag {
			return name
		}
	}
	return ""
}

// DisplayCleanup 是穿透/真实路由展示前对解锁内部 tag 的清理结果。
type DisplayCleanup struct {
	Chain      []string
	FailClosed bool
	Reason     string
	execMap    map[string]string
	sourceMap  map[string]string
}

// MapTag 把内部 exec/派生 tag 换成界面上的策略/组名;非内部 tag 原样返回。
func (c DisplayCleanup) MapTag(tag string) string {
	if c.execMap != nil {
		if v, ok := c.execMap[tag]; ok {
			return v
		}
	}
	if c.sourceMap != nil {
		if v, ok := c.sourceMap[tag]; ok {
			return v
		}
	}
	return tag
}

// CleanDisplayChain 去掉/替换链路里的 __uf: 技术 tag(上游 dnsdiag.cleanUnlockDisplayChain):
//   - __uf:p:<id> -> 策略名;
//   - __uf:<组>:<指纹> -> 来源自动组名;
//   - 保留 __uf:block 并标记 failClosed,同时生成解锁拒绝原因。
func CleanDisplayChain(chain []string, meta map[string]any) DisplayCleanup {
	out := DisplayCleanup{Chain: []string{}, execMap: map[string]string{}, sourceMap: map[string]string{}}
	if len(chain) == 0 {
		return out
	}
	execToPolicy := map[string]string{}
	sourceToName := map[string]string{}
	filters := map[string][]string{}
	bindings := map[string]map[string]any{}
	if m, ok := meta["policyUnlockBindings"].(map[string]any); ok {
		for name, raw := range m {
			b, _ := raw.(map[string]any)
			if b == nil {
				continue
			}
			bindings[name] = b
			if execTag, _ := b["execTag"].(string); execTag != "" {
				execToPolicy[execTag] = name
			}
			derivedTag, _ := b["derivedTag"].(string)
			if derivedTag != "" {
				if lt, _ := b["logicalTarget"].(string); lt != "" {
					sourceToName[derivedTag] = lt
				}
			}
		}
	}
	if m, ok := meta["unlockDerived"].(map[string]any); ok {
		for tag, raw := range m {
			d, _ := raw.(map[string]any)
			if d == nil {
				continue
			}
			if src, _ := d["sourceGroupTag"].(string); src != "" {
				sourceToName[tag] = src
			}
			if fl, ok := d["filter"].([]any); ok {
				list := make([]string, 0, len(fl))
				for _, x := range fl {
					if s, ok := x.(string); ok {
						list = append(list, s)
					}
				}
				filters[tag] = list
			} else if fl, ok := d["filter"].([]string); ok {
				filters[tag] = append([]string{}, fl...)
			}
		}
	}
	for k, v := range execToPolicy {
		out.execMap[k] = v
	}
	for k, v := range sourceToName {
		out.sourceMap[k] = v
	}
	appendTag := func(tag string) {
		if len(out.Chain) > 0 && out.Chain[len(out.Chain)-1] == tag {
			return
		}
		out.Chain = append(out.Chain, tag)
	}
	blockedPolicy := ""
	for _, tag := range chain {
		switch {
		case tag == BlockTag:
			out.FailClosed = true
			appendTag(tag)
		default:
			if name, ok := execToPolicy[tag]; ok {
				if blockedPolicy == "" {
					blockedPolicy = name
				}
				appendTag(name)
				continue
			}
			if src, ok := sourceToName[tag]; ok {
				appendTag(src)
				continue
			}
			appendTag(tag)
		}
	}
	if out.FailClosed {
		if blockedPolicy != "" {
			b := bindings[blockedPolicy]
			derivedTag, _ := b["derivedTag"].(string)
			filter := filters[derivedTag]
			if len(filter) > 0 {
				out.Reason = fmt.Sprintf("目标分流「%s」要求解锁 [%s]，当前组内无匹配节点（已拒绝）", blockedPolicy, strings.Join(filter, ", "))
			}
		}
		if out.Reason == "" {
			out.Reason = "命中流媒体解锁筛选但当前无符合条件的可用节点（__uf:block）"
		}
	}
	return out
}
