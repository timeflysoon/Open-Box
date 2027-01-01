package emit

import (
	"strings"

	"github.com/timeflysoon/Open-Box/core/internal/jsx"
)

// IsMihomoOnlyNode 报告节点是否只能由 Mihomo 内核承载（上游 engine.isMihomoOnlyNode）：
// snell / mieru / masque / naive / sudoku、带 encryption 或 xhttp 传输的 vless、带 shadow-tls/restls/jls 选项的 anytls。
func IsMihomoOnlyNode(node any) bool {
	typ := strings.ToLower(strings.TrimSpace(jsx.ToString(jsx.Get(node, "type"))))
	switch typ {
	case "snell", "mieru", "masque", "naive", "sudoku":
		return true
	case "vless":
		fields, _ := jsx.Get(node, "fields").(map[string]any)
		if fields == nil {
			return false
		}
		if tr, ok := fields["transport"].(map[string]any); ok {
			if tt, _ := tr["type"].(string); strings.EqualFold(strings.TrimSpace(tt), "xhttp") || strings.EqualFold(strings.TrimSpace(tt), "splithttp") {
				return true
			}
		}
		enc, _ := fields["encryption"].(string)
		enc = strings.TrimSpace(enc)
		return enc != "" && !strings.EqualFold(enc, "none")
	case "anytls":
		fields, _ := jsx.Get(node, "fields").(map[string]any)
		if fields == nil {
			return false
		}
		for _, k := range []string{"shadow_tls_opts", "restls_opts", "jls_opts"} {
			if m, ok := fields[k].(map[string]any); ok && len(m) > 0 {
				return true
			}
		}
	}
	return false
}

// SingBoxNodes 过滤掉 sing-box 不支持的 Mihomo-only 节点，保持输入顺序。
func SingBoxNodes(list []any) []any {
	out := make([]any, 0, len(list))
	for _, n := range list {
		if IsMihomoOnlyNode(n) {
			continue
		}
		out = append(out, n)
	}
	return out
}
