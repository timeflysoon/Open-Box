package sub

import (
	"bytes"
	"encoding/base64"
	"strings"
)

// MaxNodes 是一份订阅最多导入的节点数,防止异常内容撑爆内存。
const MaxNodes = 5000

// Parse 识别订阅内容的格式并解析。顺序:sing-box JSON → Clash YAML → 分享链接 → base64(解码后再按链接解析)。
func Parse(content []byte) (*Result, error) {
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	text := strings.TrimSpace(string(content))
	if strings.HasPrefix(text, "\ufeff") {
		text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	}
	if text == "" {
		return nil, ErrEmpty
	}

	if text[0] == '{' {
		res, err := parseSingBox([]byte(text))
		if err != nil {
			return nil, err
		}
		return finish(res)
	}
	if looksLikeClash(text) {
		res, err := parseClash(text)
		if err != nil {
			return nil, err
		}
		return finish(res)
	}
	if startsWithShareLink(text) {
		return finish(parseLinks(text, FormatLinks))
	}
	if decoded, ok := decodeBase64(text); ok {
		dt := strings.TrimSpace(strings.TrimPrefix(decoded, "\xef\xbb\xbf"))
		if startsWithShareLink(dt) {
			return finish(parseLinks(dt, FormatBase64))
		}
		if len(dt) > 0 && dt[0] == '{' {
			res, err := parseSingBox([]byte(dt))
			if err != nil {
				return nil, err
			}
			return finish(res)
		}
		if looksLikeClash(dt) {
			res, err := parseClash(dt)
			if err != nil {
				return nil, err
			}
			return finish(res)
		}
	}
	return nil, ErrUnrecognized
}

// isShadowrocketMetaLine 判断 Shadowrocket 订阅正文里的元数据行:
// STATUS= / REMARKS= / MAX=(大小写不敏感),且整行不含 "://"。
// 对齐上游 526 engine.isShadowrocketMetaLine;带链接内容的同名行不按元数据跳过。
func isShadowrocketMetaLine(line string) bool {
	if strings.Contains(line, "://") {
		return false
	}
	return hasPrefixFold(line, "STATUS=") || hasPrefixFold(line, "REMARKS=") || hasPrefixFold(line, "MAX=")
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// startsWithShareLink 按 462/511/526 口径:跳过空行、# / // 注释行和 Shadowrocket 元数据行,
// 取首个有效行,只认支持的分享链接协议开头。
func startsWithShareLink(text string) bool {
	for _, ln := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") || strings.HasPrefix(ln, "//") || isShadowrocketMetaLine(ln) {
			continue
		}
		i := strings.Index(ln, "://")
		if i < 0 {
			return false
		}
		switch strings.ToLower(ln[:i]) {
		case "ss", "ssr", "vmess", "vless", "trojan", "hysteria2", "hy2", "tuic", "anytls", "wireguard", "wg", "socks", "socks5", "socks5h", "socks4", "socks4a", "naive", "naive+https", "naive+quic", "naive+http", "mierus":
			return true
		}
		return false
	}
	return false
}

func finish(res *Result) (*Result, error) {
	if res == nil {
		return nil, ErrUnrecognized
	}
	if len(res.Nodes) > MaxNodes {
		res.Nodes = res.Nodes[:MaxNodes]
	}
	return res, nil
}

// decodeBase64 依次尝试标准 / URL 编码、带或不带填充;内容里的空白(换行)先去掉。
func decodeBase64(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, s)
	if s == "" {
		return "", false
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// parseLinks 按行解析分享链接;空行、# / // 注释行和 Shadowrocket 元数据行忽略。
func parseLinks(text, format string) *Result {
	res := &Result{Format: format, Nodes: []Node{}, Skipped: []Skipped{}}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || isShadowrocketMetaLine(line) {
			continue
		}
		node, skip := parseLink(line)
		if skip != nil {
			res.Skipped = append(res.Skipped, *skip)
			continue
		}
		res.Nodes = append(res.Nodes, *node)
		if len(res.Nodes) >= MaxNodes {
			break
		}
	}
	return res
}
