package sub

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 核心 emit 认识的节点类型(wireguard 是 endpoint,字段不同,这里按订阅里常见写法照收)。
var singBoxNodeTypes = map[string]bool{
	"shadowsocks": true, "vmess": true, "vless": true, "trojan": true, "hysteria2": true,
	"tuic": true, "anytls": true, "socks": true, "http": true,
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

// parseSingBox 读 sing-box 配置里的 outbounds(也接受直接给一个出站数组)。
func parseSingBox(data []byte) (*Result, error) {
	var outs []any
	var top any
	if err := json.Unmarshal(data, &top); err != nil {
		// 上游 engine/singbox-in.mjs 对坏 JSON 返回空集,不抛错。
		return &Result{Format: FormatSingBox, Nodes: []Node{}, Skipped: []Skipped{}}, nil
	}
	var hints []string
	switch v := top.(type) {
	case map[string]any:
		// 只有 endpoints(比如纯 wireguard)的配置也要认;两样都没有才算认不出。
		if arr, ok := v["outbounds"].([]any); ok {
			outs = arr
		}
		hints = singboxDNSHints(v)
	case []any:
		outs = v
	}
	res := &Result{Format: FormatSingBox, Nodes: []Node{}, Skipped: []Skipped{}, DNSHints: hints}
	for _, o := range outs {
		m, ok := o.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		tag, _ := m["tag"].(string)
		if singBoxNonNode[typ] {
			continue
		}
		if !singBoxNodeTypes[typ] {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ})
			continue
		}
		server, _ := m["server"].(string)
		pf, _ := m["server_port"].(float64)
		port := int(pf)
		if strings.TrimSpace(server) == "" || port < 1 || port > 65535 {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ, Reason: ReasonInvalid, Detail: "缺少服务器地址或端口"})
			continue
		}
		if t, ok := m["transport"].(map[string]any); ok {
			if _, err := transportFrom(fmt.Sprint(t["type"]), "", "", ""); err != nil {
				res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: typ, Reason: ReasonUnsupportedTransport, Detail: fmt.Sprint(t["type"])})
				continue
			}
		}
		fields := map[string]any{}
		for k, v := range m {
			switch k {
			case "tag", "type", "server", "server_port":
			default:
				fields[k] = v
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
	if v, ok := top.(map[string]any); ok && len(res.Nodes) < MaxNodes {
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
		tag, _ := m["tag"].(string)
		peer := map[string]any{}
		if peers, ok := m["peers"].([]any); ok && len(peers) > 0 {
			if pm, ok := peers[0].(map[string]any); ok {
				peer = pm
			}
		}
		server, _ := peer["address"].(string)
		pf, _ := peer["port"].(float64)
		port := int(pf)
		if strings.TrimSpace(server) == "" || port < 1 || port > 65535 {
			res.Skipped = append(res.Skipped, Skipped{Name: tag, Type: "wireguard", Reason: ReasonInvalid, Detail: "缺少服务器地址或端口"})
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
		n := newNode("wireguard", tag, server, port, fields)
		n.OriginalTag = n.Tag
		res.Nodes = append(res.Nodes, *n)
		if len(res.Nodes) >= MaxNodes {
			return
		}
	}
}
