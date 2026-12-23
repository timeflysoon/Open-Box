package profile

import (
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strings"
)

var routeTagRe = regexp.MustCompile(`^[A-Za-z0-9._!@-]+$`)

var policyListFields = []string{"domain", "domainSuffix", "domainKeyword", "ipCidr"}

var customRuleTypes = []string{"domainSuffix", "domain", "domainKeyword", "ipCidr", "geosite", "geoip", "ruleUrl", "ruleset", "port"}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func plainObj(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

func isStringArray(v any) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, it := range list {
		if _, ok := it.(string); !ok {
			return false
		}
	}
	return true
}

func isIconScaleValid(v any) bool {
	f, ok := v.(float64)
	if !ok {
		if n, ok := v.(int); ok {
			f = float64(n)
		} else {
			return false
		}
	}
	return !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) && math.Abs(f) <= 20
}

// checkPolicyRuleUrls 对应 462/511 validateProfilePatch 中提前执行的 ruleUrls 校验。
func checkPolicyRuleUrls(p map[string]any) error {
	routing, ok := p["routing"].(map[string]any)
	if !ok || routing == nil {
		return nil
	}
	list, ok := routing["policies"].([]any)
	if !ok {
		return nil
	}
	for _, it := range list {
		pol, ok := it.(map[string]any)
		if !ok || pol == nil {
			continue
		}
		raw, has := pol["ruleUrls"]
		if !has {
			continue
		}
		arr, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("routing.policies[].ruleUrls must be an array")
		}
		for _, u := range arr {
			s, ok := u.(string)
			if !ok {
				return fmt.Errorf("routing.policies[].ruleUrls must be http(s) URLs")
			}
			s = strings.TrimSpace(s)
			ls := strings.ToLower(s)
			if !(strings.HasPrefix(ls, "http://") || strings.HasPrefix(ls, "https://")) || strings.ContainsAny(s, " \t\r\n") {
				return fmt.Errorf("routing.policies[].ruleUrls must be http(s) URLs")
			}
		}
	}
	return nil
}

// checkCustomPolicyPatch 是 511 的补丁级 routing.custom 校验:含 tabs 联动(补丁里带了 tabs 却没带 rules → 400),
// 只看补丁里的 custom 对象,不看合并后的档案。
func checkCustomPolicyPatch(p map[string]any) error {
	routing, ok := p["routing"].(map[string]any)
	if !ok {
		return nil
	}
	custom, has := routing["custom"]
	if !has {
		return nil
	}
	return validateCustomPolicy(custom)
}

func validateCustomPolicy(v any) error { return validateCustomPolicyMode(v, true) }

// validateCustomPolicyMerged 校验合并后的 routing.custom:不含 tabs 联动(511 实测联动校验只看补丁里的 custom 对象,
// 只改 rules 的补丁不会因为档案里旧 tabs 的 tabId 对不上而被打回)。
func validateCustomPolicyMerged(v any) error { return validateCustomPolicyMode(v, false) }

func validateCustomPolicyMode(v any, checkTabs bool) error {
	custom, ok := plainObj(v)
	if !ok {
		return fmt.Errorf("routing.custom must be an object")
	}
	if _, has := custom["unlockFilter"]; has {
		return fmt.Errorf("routing.custom does not support unlockFilter")
	}
	if _, has := custom["unlockFilterMode"]; has {
		return fmt.Errorf("routing.custom does not support unlockFilterMode")
	}
	if x, has := custom["name"]; has {
		s, ok := x.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return fmt.Errorf("routing.custom.name must be a non-empty string")
		}
	}
	if x, has := custom["icon"]; has {
		if _, ok := x.(string); !ok {
			return fmt.Errorf("routing.custom.icon must be a string")
		}
	}
	if x, has := custom["iconScale"]; has {
		if !isIconScaleValid(x) {
			return fmt.Errorf("routing.custom.iconScale must be an integer within ±20")
		}
	}
	if x, has := custom["enabled"]; has {
		if _, ok := x.(bool); !ok {
			return fmt.Errorf("routing.custom.enabled must be a boolean")
		}
	}
	// tabs(511 增量):前置自定义分流按出站分页签;带 tabs 时,每条规则的 tabId 必须指向某个页签、
	// outbound 与该页签一致,且整列规则按页签顺序排列(页签顺序 = 匹配顺序)。
	type customTab struct{ id, outbound string }
	var tabs []customTab
	hasTabs := false
	if x, has := custom["tabs"]; has && checkTabs {
		arr, ok := x.([]any)
		if !ok {
			return fmt.Errorf("routing.custom.tabs must be an array")
		}
		if _, hasRules := custom["rules"]; !hasRules {
			return fmt.Errorf("routing.custom.tabs requires rules")
		}
		hasTabs = true
		seen := map[string]bool{}
		for _, it := range arr {
			t, ok := plainObj(it)
			if !ok {
				return fmt.Errorf("routing.custom.tabs[].id must be a non-empty string of at most 128 characters")
			}
			id, ok := t["id"].(string)
			if !ok || strings.TrimSpace(id) == "" || len(id) > 128 {
				return fmt.Errorf("routing.custom.tabs[].id must be a non-empty string of at most 128 characters")
			}
			if seen[id] {
				return fmt.Errorf("routing.custom.tabs[].id must be unique")
			}
			seen[id] = true
			ob, ok := t["outbound"].(string)
			if !ok {
				return fmt.Errorf("routing.custom.tabs[].outbound must be a string")
			}
			tabs = append(tabs, customTab{id, ob})
		}
	}
	raw, has := custom["rules"]
	if !has {
		return nil
	}
	if _, ok := raw.([]any); !ok {
		return fmt.Errorf("routing.custom.rules must be an array")
	}
	lastTab := -1
	for _, it := range raw.([]any) {
		r, ok := plainObj(it)
		if !ok {
			return fmt.Errorf("routing.custom.rules entries must be objects")
		}
		typ, _ := r["type"].(string)
		if !containsStr(customRuleTypes, typ) {
			return fmt.Errorf("routing.custom.rules[].type must be one of %s", strings.Join(customRuleTypes, ", "))
		}
		val, ok := r["value"].(string)
		if !ok || strings.TrimSpace(val) == "" {
			return fmt.Errorf("routing.custom.rules[].value is required")
		}
		out, ok := r["outbound"].(string)
		if !ok || strings.TrimSpace(out) == "" {
			return fmt.Errorf("routing.custom.rules[].outbound is required")
		}
		if x, has := r["note"]; has {
			if _, ok := x.(string); !ok {
				return fmt.Errorf("routing.custom.rules[].note must be a string")
			}
		}
		if typ == "ruleUrl" {
			ls := strings.ToLower(strings.TrimSpace(val))
			if !(strings.HasPrefix(ls, "http://") || strings.HasPrefix(ls, "https://")) {
				return fmt.Errorf("routing.custom.rules[].value must be an http(s) URL when type is ruleUrl")
			}
		}
		if typ == "port" {
			if !validPortSpec(val) {
				return fmt.Errorf("routing.custom.rules[].value must be ports like 51820 or 1000-2000 (comma separated) when type is port")
			}
		}
		if typ == "geosite" || typ == "geoip" || typ == "ruleset" {
			tag := typ + "-" + strings.TrimSpace(val)
			if typ == "ruleset" {
				tag = strings.TrimSpace(val)
			}
			if !routeTagRe.MatchString(tag) {
				return fmt.Errorf("routing.custom.rules[] ruleset name must match /^[A-Za-z0-9._-]+$/")
			}
		}
		if hasTabs {
			x, has := r["tabId"]
			if !has {
				return fmt.Errorf("routing.custom.rules[].tabId must reference a tab")
			}
			tid, ok := x.(string)
			if !ok || strings.TrimSpace(tid) == "" {
				return fmt.Errorf("routing.custom.rules[].tabId must be a non-empty string")
			}
			tabIdx := -1
			for i, tb := range tabs {
				if tb.id == tid {
					tabIdx = i
					break
				}
			}
			if tabIdx < 0 {
				return fmt.Errorf("routing.custom.rules[].tabId must reference a tab")
			}
			if out != tabs[tabIdx].outbound {
				return fmt.Errorf("routing.custom.rules[].outbound must match its tab")
			}
			if tabIdx < lastTab {
				return fmt.Errorf("routing.custom.rules must follow tab order")
			}
			lastTab = tabIdx
		}
	}
	return nil
}

// outboundNameInvalid:名字会当内核出站 tag 用 —— "." / ".." / 含 "/" 一律不行(511 实测)。
func outboundNameInvalid(name string) bool {
	return name == "." || name == ".." || strings.Contains(name, "/")
}

// validTargetOverrideDestination 是路由目标覆写(routing.targetOverrides[].target)的目标校验,511 实测:
// 合法 IP(带 zone 的不行)或域名式标签(字母数字和连字符,可带结尾点;单标签 / 纯数字也行;
// 下划线、通配符、CIDR、URL、端口都不行)。
func validTargetOverrideDestination(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validateTargetOverrides 是 511 的 routing.targetOverrides 校验:数组,每项 {target, policyId}
// (target 是合法目标、policyId 必须是字符串;空串也放行,不要求引用已存在的站点集 —— 511 实测)。
func validateTargetOverrides(v any) error {
	const msg = "routing.targetOverrides must contain valid destinations and policy IDs"
	list, ok := v.([]any)
	if !ok {
		return fmt.Errorf("%s", msg)
	}
	for _, it := range list {
		m, ok := plainObj(it)
		if !ok {
			return fmt.Errorf("%s", msg)
		}
		t, ok := m["target"].(string)
		if !ok || !validTargetOverrideDestination(t) {
			return fmt.Errorf("%s", msg)
		}
		if _, ok := m["policyId"].(string); !ok {
			return fmt.Errorf("%s", msg)
		}
	}
	return nil
}

func validPortSpec(s string) bool {
	tokens := splitPortTokens(s)
	if len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		lo, hi, hasRange := strings.Cut(tok, "-")
		a, err := parsePort(lo)
		if err != nil {
			return false
		}
		if hasRange {
			b, err := parsePort(hi)
			if err != nil || a > b {
				return false
			}
		}
	}
	return true
}

func validatePolicies(v any, fallbackName string, reserved []string) error {
	list, ok := v.([]any)
	if !ok {
		return fmt.Errorf("routing.policies must be an array")
	}
	resSet := map[string]bool{}
	for _, r := range reserved {
		resSet[r] = true
	}
	seen := map[string]bool{}
	for _, it := range list {
		p, ok := plainObj(it)
		if !ok {
			return fmt.Errorf("routing.policies entries must be objects")
		}
		name, ok := p["name"].(string)
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return fmt.Errorf("routing.policies[].name is required")
		}
		// 511:名字会当出站 tag,"." / ".." / 含 "/" 一律不行(在查重之前判,511 实测重名 a/b 也报这条)
		if outboundNameInvalid(name) {
			return fmt.Errorf("routing.policies[].name %q must not be \".\", \"..\" or contain \"/\"", name)
		}
		if seen[name] {
			return fmt.Errorf("routing.policies[].name %q is duplicated", name)
		}
		seen[name] = true
		if resSet[name] {
			return fmt.Errorf("routing.policies[].name %q collides with a node group / built-in outbound name", name)
		}
		if name == "其他" || (fallbackName != "" && name == fallbackName) {
			return fmt.Errorf("routing.policies[].name %q is reserved for the built-in fallback", name)
		}
		if x, has := p["enabled"]; has {
			if _, ok := x.(bool); !ok {
				return fmt.Errorf("routing.policies[].enabled must be a boolean")
			}
		}
		if x, has := p["default"]; has {
			if _, ok := x.(string); !ok {
				return fmt.Errorf("routing.policies[].default must be a string")
			}
		}
		if x, has := p["icon"]; has {
			if _, ok := x.(string); !ok {
				return fmt.Errorf("routing.policies[].icon must be a string")
			}
		}
		if x, has := p["iconScale"]; has {
			if !isIconScaleValid(x) {
				return fmt.Errorf("routing.policies[].iconScale must be an integer within ±20")
			}
		}
		if x, has := p["unlockFilter"]; has {
			if err := validateUnlockFilter(x); err != nil {
				return fmt.Errorf("routing.policies[].unlockFilter: %w", err)
			}
		}
		if x, has := p["unlockFilterMode"]; has {
			if err := validateUnlockFilterMode(x); err != nil {
				return fmt.Errorf("routing.policies[].unlockFilterMode: %w", err)
			}
		}
		if x, has := p["rulesets"]; has {
			if !isStringArray(x) {
				return fmt.Errorf("routing.policies[].rulesets must be an array of strings")
			}
			for _, u := range x.([]any) {
				if !routeTagRe.MatchString(u.(string)) {
					return fmt.Errorf("routing.policies[].rulesets entries must match /^[A-Za-z0-9._-]+$/")
				}
			}
		}
		for _, field := range policyListFields {
			if x, has := p[field]; has {
				if !isStringArray(x) {
					return fmt.Errorf("routing.policies[].%s must be an array of strings", field)
				}
			}
		}
		// 511:v0.1.500 起站点集端口条件 ports,格式同前置自定义分流的 port 行,每一项都得合法
		if x, has := p["ports"]; has {
			if !isStringArray(x) {
				return fmt.Errorf("routing.policies[].ports must be an array of strings")
			}
			for _, v := range x.([]any) {
				if !validPortSpec(v.(string)) {
					return fmt.Errorf("routing.policies[].ports must contain ports like 51820 or 1000-2000")
				}
			}
		}
		if x, has := p["notes"]; has {
			notes, ok := x.(map[string]any)
			if !ok || notes == nil {
				return fmt.Errorf("routing.policies[].notes must be an object of strings")
			}
			for _, val := range notes {
				if _, ok := val.(string); !ok {
					return fmt.Errorf("routing.policies[].notes must be an object of strings")
				}
			}
		}
	}
	return nil
}

// 解锁能力平台 ID(与 nodeunlock.PlatformIDs 一致;避免 profile 依赖 nodeunlock 的探测实现)。
var unlockPlatformIDs = map[string]bool{
	"tiktok": true, "primevideo": true, "disneyplus": true, "netflix:full": true, "netflix:originals": true,
	"max": true, "4gtv": true, "chatgpt": true, "claude": true, "gemini": true, "copilot": true, "grok": true, "dola": true,
}

const maxUnlockFilterItems = 32

func validateUnlockFilter(v any) error {
	list, ok := v.([]any)
	if !ok {
		return fmt.Errorf("unlockFilter 必须是字符串数组")
	}
	for _, it := range list {
		if _, ok := it.(string); !ok {
			return fmt.Errorf("unlockFilter 只能包含字符串")
		}
	}
	if len(list) > maxUnlockFilterItems {
		return fmt.Errorf("unlockFilter 项数超出限制")
	}
	hasFull, hasOriginals := false, false
	for _, it := range list {
		s := it.(string)
		id := strings.ToLower(strings.TrimSpace(s))
		if !unlockPlatformIDs[id] {
			return fmt.Errorf("未知的解锁能力项：%s", s)
		}
		if id == "netflix:full" {
			hasFull = true
		}
		if id == "netflix:originals" {
			hasOriginals = true
		}
	}
	if hasFull && hasOriginals {
		return fmt.Errorf("Netflix 解锁条件不能同时选择「全部剧集」和「仅自制剧」")
	}
	return nil
}

func validateUnlockFilterMode(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("unlockFilterMode 必须是字符串（and 或 or）")
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "and", "or":
		return nil
	default:
		return fmt.Errorf("unlockFilterMode 仅支持 and 或 or")
	}
}

// ValidateUnlockFilterList 导出给核心/调度器复用:规范化平台 ID 列表(去空白、去重、保序)。
func ValidateUnlockFilterList(v any) ([]string, error) {
	if err := validateUnlockFilter(v); err != nil {
		return nil, err
	}
	list := v.([]any)
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, it := range list {
		id := strings.ToLower(strings.TrimSpace(it.(string)))
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}
