// Package shareservers 校验并规整档案里的 servers(「共享网络」:本机开给局域网 / 别的设备连的入站)。
//
// 校验规则对齐上游 v0.1.462/511 的 validateServers(panel/server/api/profile.mjs):
// id/名称/协议/端口(含保留与重复)/类型/各协议必填字段;字段值原样保留(除 icon/iconSvg 由上游去掉)。
package shareservers

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxServers = 64 // 保留常量供内部旧测试引用;上游不限制条数

var protocols = map[string]bool{"shadowsocks": true, "vless": true, "tuic": true, "hysteria2": true, "mixed": true}

// ssMethods 是上游 SS_METHODS(顺序与错误文案一致),值用于 Rekey 生成 2022 系列密钥长度。
var ssMethods = map[string]int{
	"aes-256-gcm":             0,
	"aes-128-gcm":             0,
	"chacha20-ietf-poly1305":  0,
	"2022-blake3-aes-256-gcm": 32,
}

var (
	serverIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	serverUUIDRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Normalize 校验 servers 并返回副本(入参不改)。
func Normalize(v any) ([]any, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("servers must be an array")
	}
	out := make([]any, 0, len(list))
	ids := map[string]bool{}
	ports := map[int]bool{}
	for _, e := range list {
		s, ok := e.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("servers entries must be objects")
		}
		id, _ := s["id"].(string)
		if !serverIDRe.MatchString(id) {
			return nil, fmt.Errorf("servers[].id must match /^[A-Za-z0-9_-]{1,40}$/")
		}
		if ids[id] {
			return nil, fmt.Errorf("servers[].id duplicated: %s", id)
		}
		ids[id] = true
		if v, has := s["enabled"]; has {
			if _, ok := v.(bool); !ok {
				return nil, fmt.Errorf("servers[].enabled must be a boolean")
			}
		}
		if v, has := s["shareToClient"]; has {
			if _, ok := v.(bool); !ok {
				return nil, fmt.Errorf("servers[].shareToClient must be a boolean")
			}
		}
		name, isStr := s["name"].(string)
		if !isStr || strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 40 {
			return nil, fmt.Errorf("servers[].name must be a non-empty string (<= 40 chars)")
		}
		proto, isStr := s["protocol"].(string)
		if !isStr || !protocols[proto] {
			return nil, fmt.Errorf("servers[].protocol must be one of shadowsocks, vless, tuic, hysteria2, mixed")
		}
		port, err := intOf(s["port"])
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("servers[].port must be an integer 1-65535")
		}
		if reservedServerPort(port) {
			return nil, fmt.Errorf("servers[].port %d is reserved", port)
		}
		if ports[port] {
			return nil, fmt.Errorf("servers[].port duplicated: %d", port)
		}
		ports[port] = true
		if v, has := s["address"]; has {
			if _, ok := v.(string); !ok {
				return nil, fmt.Errorf("servers[].address must be a string")
			}
		}
		if v, has := s["tls"]; has {
			if _, ok := v.(bool); !ok {
				return nil, fmt.Errorf("servers[].tls must be a boolean")
			}
		}
		if v, has := s["obfs"]; has {
			if _, ok := v.(string); !ok {
				return nil, fmt.Errorf("servers[].obfs must be a string")
			}
		}
		if v, has := s["username"]; has {
			if _, ok := v.(string); !ok {
				return nil, fmt.Errorf("servers[].username must be a string")
			}
		}
		hasPw := truthy(s["password"]) || truthy(s["passwordSealed"])
		if proto == "mixed" && truthy(s["username"]) != hasPw {
			return nil, fmt.Errorf("servers[].username and password must be set together for mixed")
		}
		needPassword := proto == "shadowsocks" || proto == "tuic" || proto == "hysteria2"
		if needPassword {
			if !hasPw {
				return nil, fmt.Errorf("servers[].password is required for %s", proto)
			}
		}
		needUUID := proto == "vless" || proto == "tuic"
		if needUUID {
			if u, ok := s["uuid"].(string); !ok || !serverUUIDRe.MatchString(u) {
				return nil, fmt.Errorf("servers[].uuid must be a UUID for %s", proto)
			}
		}
		if proto == "shadowsocks" {
			m, _ := s["method"].(string)
			if _, ok := ssMethods[m]; !ok {
				return nil, fmt.Errorf("servers[].method must be one of aes-256-gcm, aes-128-gcm, chacha20-ietf-poly1305, 2022-blake3-aes-256-gcm")
			}
		}
		cp := make(map[string]any, len(s))
		for k, val := range s {
			if k == "icon" || k == "iconSvg" {
				continue
			}
			cp[k] = val
		}
		cp["port"] = port
		out = append(out, cp)
	}
	return out, nil
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}

func reservedServerPort(port int) bool {
	if port == panelPort() {
		return true
	}
	switch port {
	case 9095, 7853, 7891, 53, 22, 80, 443:
		return true
	}
	return false
}

// panelPort 从启动环境 PORT 取面板端口(与上游 panelPort() 同源);未设置时按默认 3036。
func panelPort() int {
	raw := strings.TrimSpace(os.Getenv("PORT"))
	if raw == "" {
		return 3036
	}
	if _, p, err := net.SplitHostPort(raw); err == nil {
		raw = p
	} else if strings.HasPrefix(raw, ":") {
		raw = strings.TrimPrefix(raw, ":")
	} else if i := strings.LastIndex(raw, ":"); i >= 0 && !strings.Contains(raw, "[") {
		raw = raw[i+1:]
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 3036
	}
	return n
}

func intOf(v any) (int, error) {
	switch n := v.(type) {
	case float64:
		if n != math.Trunc(n) || math.IsInf(n, 0) || math.IsNaN(n) || math.Abs(n) > 1<<31 {
			return 0, fmt.Errorf("not integer")
		}
		return int(n), nil
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		return int(i), err
	}
	return 0, fmt.Errorf("not integer")
}
