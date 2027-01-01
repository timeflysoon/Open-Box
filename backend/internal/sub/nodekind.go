package sub

import "strings"

// IsMihomoOnlyNode 报告节点是否只能由 Mihomo 内核承载（上游 isMihomoOnlyNode 的本地口径）：
// snell / mieru / masque / naive / sudoku、带 encryption 或 xhttp 传输的 vless、带 shadow-tls/restls/jls 选项的 anytls。
func IsMihomoOnlyNode(n Node) bool {
	return isMihomoOnlyNodeFields(n.Type, n.Fields)
}

// IsMihomoOnlyNodeMap 同 IsMihomoOnlyNode，入参是 core 协议形状的节点对象 {type, fields}。
func IsMihomoOnlyNodeMap(m map[string]any) bool {
	if m == nil {
		return false
	}
	typ, _ := m["type"].(string)
	fields, _ := m["fields"].(map[string]any)
	return isMihomoOnlyNodeFields(typ, fields)
}

func isMihomoOnlyNodeFields(typ string, fields map[string]any) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "snell", "mieru", "masque", "naive", "sudoku":
		return true
	case "vless":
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
