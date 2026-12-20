package sub

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 对应 462 engine/node-fields.mjs 的归一函数：解析阶段就按上游节点字段口径落库，
// 避免同一份订阅在 preview / 公开分享 / 内核配置中出现不同类型或非法值。
var (
	realityShortIDRe = regexp.MustCompile(`^[0-9a-fA-F]{1,16}$`)
	hopSplitRe       = regexp.MustCompile(`[,，;\s]+`)
	hopPartRe        = regexp.MustCompile(`^(\d{1,5})(?:[-:~](\d{1,5}))?$`)
	hopIntRe         = regexp.MustCompile(`^\d+$`)
	hopDurRe         = regexp.MustCompile(`^\d+(ms|s|m|h)$`)
)

func normalizeUtlsFingerprint(v any) string {
	if v == nil {
		return ""
	}
	s := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	switch s {
	case "", "none":
		return ""
	case "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized":
		return s
	}
	return "chrome"
}

func normalizeRealityShortID(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "null" || s == "undefined" || !realityShortIDRe.MatchString(s) {
		return "", false
	}
	return s, true
}

func normalizeVlessFlow(flow string) string {
	v := strings.TrimSpace(flow)
	if v == "" || v == "none" {
		return ""
	}
	if strings.HasPrefix(v, "xtls-rprx-vision") {
		return "xtls-rprx-vision"
	}
	return ""
}

func normalizeHopPorts(v any) []any {
	if v == nil {
		return []any{}
	}
	var parts []string
	if a, ok := v.([]any); ok {
		for _, e := range a {
			if s := strings.TrimSpace(fmt.Sprint(e)); s != "" {
				parts = append(parts, s)
			}
		}
	} else {
		for _, e := range hopSplitRe.Split(strings.TrimSpace(fmt.Sprint(v)), -1) {
			if s := strings.TrimSpace(e); s != "" {
				parts = append(parts, s)
			}
		}
	}
	out := []any{}
	var firstA, firstB int
	for i, part := range parts {
		m := hopPartRe.FindStringSubmatch(part)
		if m == nil {
			return []any{}
		}
		a, _ := strconv.Atoi(m[1])
		b := a
		if m[2] != "" {
			b, _ = strconv.Atoi(m[2])
		}
		if a < 1 || b > 65535 || a > b {
			return []any{}
		}
		if i == 0 {
			firstA, firstB = a, b
		}
		out = append(out, strconv.Itoa(a)+":"+strconv.Itoa(b))
	}
	if len(out) == 1 && firstA == firstB {
		return []any{}
	}
	return out
}

func normalizeHopInterval(v any) string {
	if v == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(v))
	if text == "" {
		return ""
	}
	if hopIntRe.MatchString(text) {
		n, err := strconv.Atoi(text)
		if err == nil && n >= 5 {
			return strconv.Itoa(n) + "s"
		}
		return ""
	}
	if hopDurRe.MatchString(text) {
		return text
	}
	return ""
}
