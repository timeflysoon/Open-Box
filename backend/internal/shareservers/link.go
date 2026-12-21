package shareservers

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

// BuildShareLink 按 511 collector.buildShareLink 的规则把档案里的一台共享服务器拼成节点分享链接。
// 缺 address / 不认识的协议等返回空串。
func BuildShareLink(m map[string]any) string {
	if m == nil {
		return ""
	}
	address, _ := m["address"].(string)
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	host := hostPart(address)
	name := encodeURIComponent(strOf(m["name"]))
	port := formatPort(m["port"])
	if port == "" {
		return ""
	}
	proto, _ := m["protocol"].(string)
	tls, _ := m["tls"].(bool)
	switch proto {
	case "shadowsocks":
		method, _ := m["method"].(string)
		password, _ := m["password"].(string)
		if method == "" || password == "" {
			return ""
		}
		cred := base64.StdEncoding.EncodeToString([]byte(method + ":" + password))
		return "ss://" + cred + "@" + host + ":" + port + "#" + name
	case "vless":
		uuid, _ := m["uuid"].(string)
		if uuid == "" {
			return ""
		}
		q := "encryption=none&security=none&type=tcp"
		if tls {
			q = "encryption=none&security=tls&sni=open-box.local&allowInsecure=1&type=tcp"
		}
		return "vless://" + encodeURIComponent(uuid) + "@" + host + ":" + port + "?" + q + "#" + name
	case "tuic":
		uuid, _ := m["uuid"].(string)
		password, _ := m["password"].(string)
		if uuid == "" || password == "" {
			return ""
		}
		return "tuic://" + encodeURIComponent(uuid) + ":" + encodeURIComponent(password) + "@" + host + ":" + port +
			"?congestion_control=bbr&alpn=h3&allow_insecure=1&sni=open-box.local#" + name
	case "hysteria2":
		password, _ := m["password"].(string)
		if password == "" {
			return ""
		}
		obfs, _ := m["obfs"].(string)
		obfsPart := ""
		if obfs != "" {
			obfsPart = "&obfs=salamander&obfs-password=" + encodeURIComponent(obfs)
		}
		return "hysteria2://" + encodeURIComponent(password) + "@" + host + ":" + port +
			"/?insecure=1&sni=open-box.local" + obfsPart + "#" + name
	case "mixed":
		username, _ := m["username"].(string)
		password, _ := m["password"].(string)
		cred := ""
		if username != "" || password != "" {
			cred = encodeURIComponent(username) + ":" + encodeURIComponent(password) + "@"
		}
		return "socks5://" + cred + host + ":" + port + "#" + name
	}
	return ""
}

// ConnectionHash 是 511 shareConnectionHash:链接去掉 #名字 后的 SHA-256(十六进制)。
// 档案里找不到服务器 / 拼不出链接时链接为空,哈希为 sha256("")。
func ConnectionHash(m map[string]any) string {
	link := BuildShareLink(m)
	if i := strings.IndexByte(link, '#'); i >= 0 {
		link = link[:i]
	}
	sum := sha256.Sum256([]byte(link))
	return hex.EncodeToString(sum[:])
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

func hostPart(addr string) string {
	if strings.Contains(addr, ":") && !strings.HasPrefix(addr, "[") {
		return "[" + addr + "]"
	}
	return addr
}

func formatPort(v any) string {
	switch n := v.(type) {
	case string:
		return strings.TrimSpace(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		return n.String()
	case float64:
		return strconv.FormatInt(int64(n), 10)
	case float32:
		return strconv.FormatInt(int64(n), 10)
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case int32:
		return strconv.FormatInt(int64(n), 10)
	}
	return ""
}

// encodeURIComponent 与 JavaScript 的 encodeURIComponent 相同(和前端拼接链接的口径一致)。
func encodeURIComponent(s string) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '!', c == '~', c == '*', c == '\'', c == '(', c == ')':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}
