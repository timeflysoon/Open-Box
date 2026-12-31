package sub

import (
	"encoding/json"
	"strconv"
)

// 核心 emit 认识的节点类型(wireguard 是 endpoint,字段不同,这里按订阅里常见写法照收)。
var singBoxNodeTypes = map[string]bool{
	"shadowsocks": true, "vmess": true, "vless": true, "trojan": true, "hysteria2": true,
	"tuic": true, "anytls": true, "socks": true, "http": true, "wireguard": true,
}

// SupportedBySingBox 报告节点类型是否由 sing-box 出站生成器认识。
// 订阅预览/save 的内核校验只校验这些类型:511 对不认识的类型(如 snell)保留、不交给内核剔掉。
func SupportedBySingBox(typ string) bool {
	return typ == "wireguard" || singBoxNodeTypes[typ]
}

// 不是节点的内置出站类型,直接忽略(不算「没能导入」)。
var singBoxNonNode = map[string]bool{
	"direct": true, "block": true, "dns": true, "selector": true, "urltest": true,
}

func singBoxTag(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func singBoxPort(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case string:
		p, err := parsePort(x)
		return p, err == nil
	}
	return 0, false
}

// parseSingBox 读 sing-box 配置里的 outbounds(也接受直接给一个出站数组)。
func parseSingBox(data []byte) (*Result, error) {
	var outs []any
	var top any
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, ErrUnrecognized
	}
	v, ok := top.(map[string]any)
	if !ok {
		return nil, ErrUnrecognized
	}
	arr, ok := v["outbounds"].([]any)
	if !ok {
		return nil, ErrUnrecognized
	}
	outs = arr
	// 511:sing-box 订阅不回传节点 DNS 提示(detectedNodeDns 仅来自 Clash 配置)。
	res := &Result{Format: FormatSingBox, Nodes: []Node{}, Skipped: []Skipped{}}
	for _, o := range outs {
		m, ok := o.(map[string]any)
		if !ok {
			res.Skipped = append(res.Skipped, Skipped{})
			continue
		}
		typ, _ := m["type"].(string)
		tag := singBoxTag(m["tag"])
		if singBoxNonNode[typ] {
			continue
		}
		if !singBoxNodeTypes[typ] {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ})
			continue
		}
		server, _ := m["server"].(string)
		port, portOK := singBoxPort(m["server_port"])
		if server == "" || !portOK || port < 1 || port > 65535 {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ, Reason: ReasonInvalid})
			continue
		}
		fields := map[string]any{}
		for k, v := range m {
			switch k {
			case "tag", "type", "server", "server_port":
			default:
				fields[k] = v
			}
		}
		// 511:sing-box 的 xhttp transport 只保留 type(不保留 host/path 等选项),且仅 VLESS 可用。
		if tr, ok := fields["transport"].(map[string]any); ok {
			if tt, _ := tr["type"].(string); tt == "xhttp" {
				if typ != "vless" {
					res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ, Reason: ReasonInvalid})
					continue
				}
				fields["transport"] = map[string]any{"type": "xhttp"}
			}
		}
		n := newNode(typ, tag, server, port, fields)
		if detail := checkReality(n); detail != "" {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ, Reason: ReasonInvalid, Detail: detail})
			continue
		}
		n.OriginalTag = n.Tag
		res.Nodes = append(res.Nodes, *n)
		if len(res.Nodes) >= MaxNodes {
			break
		}
	}
	if len(res.Nodes) < MaxNodes {
		parseSingBoxEndpoints(v, res)
	}
	return res, nil
}

// parseSingBoxEndpoints 采 sing-box 的 wireguard endpoint(对应旧 Node 的 singbox-in.mjs):
// server/port 取第一个 peer,tag 原样,address 作为 local_address。
func parseSingBoxEndpoints(doc map[string]any, res *Result) {
	arr, ok := doc["endpoints"].([]any)
	if !ok {
		return
	}
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok || m["type"] != "wireguard" {
			continue
		}
		tag := singBoxTag(m["tag"])
		peer := map[string]any{}
		if peers, ok := m["peers"].([]any); ok && len(peers) > 0 {
			if pm, ok := peers[0].(map[string]any); ok {
				peer = pm
			}
		}
		server, _ := peer["address"].(string)
		port, portOK := singBoxPort(peer["port"])
		if server == "" || !portOK || port < 1 || port > 65535 {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: "wireguard", Reason: ReasonInvalid})
			continue
		}
		local := []any{}
		if a, ok := m["address"].([]any); ok {
			local = a
		}
		fields := map[string]any{
			"private_key":     m["private_key"],
			"peer_public_key": peer["public_key"],
			"local_address":   local,
		}
		if psk, ok := peer["pre_shared_key"]; ok && psk != nil && psk != "" {
			fields["pre_shared_key"] = psk
		}
		if mtu, ok := m["mtu"]; ok {
			fields["mtu"] = mtu
		}
		if reserved, ok := peer["reserved"].([]any); ok && len(reserved) == 3 {
			fields["reserved"] = reserved
		}
		if keepalive, ok := positiveInt(peer["persistent_keepalive_interval"]); ok && keepalive <= 65535 {
			fields["persistent_keepalive_interval"] = keepalive
		}
		if workers, ok := positiveInt(m["workers"]); ok && workers <= 65535 {
			fields["workers"] = workers
		}
		if allowed, ok := peer["allowed_ips"].([]any); ok && len(allowed) > 0 {
			fields["allowed_ips"] = allowed
		}
		n := newNode("wireguard", tag, server, port, fields)
		n.OriginalTag = n.Tag
		res.Nodes = append(res.Nodes, *n)
		if len(res.Nodes) >= MaxNodes {
			return
		}
	}
}
