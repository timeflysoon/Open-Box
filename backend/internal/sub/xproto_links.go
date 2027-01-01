package sub

import (
	"fmt"
	"strconv"
	"strings"
)

func queryBool(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	}
	return false, false
}

func queryInt(v string) (int, bool) {
	s := strings.TrimSpace(v)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func parseNaiveLink(raw, scheme string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	server, port, err := p.endpoint(0)
	if err != nil {
		return nil, err
	}
	protocol := strings.ToLower(strings.TrimSpace(p.q("protocol")))
	if protocol == "" {
		switch strings.ToLower(scheme) {
		case "naive+http":
			protocol = "http"
		case "naive+quic":
			protocol = "quic"
		default:
			protocol = "https"
		}
	}
	if protocol != "http" && protocol != "https" && protocol != "quic" {
		return nil, fmt.Errorf("invalid naive protocol")
	}
	f := map[string]any{"protocol": protocol}
	if p.user != "" {
		f["username"] = p.user
	}
	if p.hasPass && p.pass != "" {
		f["password"] = p.pass
	}
	if s := p.q("sni"); s != "" {
		f["sni"] = s
	}
	if v := p.q("insecure-concurrency"); v != "" {
		n, ok := queryInt(v)
		if !ok || n < 0 {
			return nil, fmt.Errorf("invalid naive insecure-concurrency")
		}
		if n != 0 {
			f["insecure_concurrency"] = n
		}
	}
	if v := p.q("idle-timeout"); v != "" {
		n, ok := queryInt(v)
		if !ok || n < 0 {
			return nil, fmt.Errorf("invalid naive idle-timeout")
		}
		if n != 0 {
			f["idle_timeout"] = n
		}
	}
	if v := p.q("tunnel-timeout"); v != "" {
		n, ok := queryInt(v)
		if !ok || n < 0 {
			return nil, fmt.Errorf("invalid naive tunnel-timeout")
		}
		if n != 0 {
			f["tunnel_timeout"] = n
		}
	}
	if v := p.qRaw("extra-headers"); v != "" {
		f["extra_headers"] = strings.TrimSpace(v)
	}
	if v := p.q("udp"); v != "" {
		b, ok := queryBool(v)
		if !ok {
			return nil, fmt.Errorf("invalid naive udp")
		}
		f["udp"] = b
	}
	if v := p.q("udp-over-tcp"); v != "" {
		b, ok := queryBool(v)
		if !ok {
			return nil, fmt.Errorf("invalid naive udp-over-tcp")
		}
		if b {
			f["udp_over_tcp"] = true
		}
	}
	if v := p.q("udp-over-tcp-version"); v != "" {
		n, ok := queryInt(v)
		if !ok || n < 0 || n > 2 {
			return nil, fmt.Errorf("invalid naive udp-over-tcp-version")
		}
		if n != 0 {
			f["udp_over_tcp_version"] = n
		}
	}
	return newNode("naive", p.fragment, server, port, f), nil
}

func parseMieruLink(raw string) (*Node, error) {
	p, err := splitURI(raw)
	if err != nil {
		return nil, err
	}
	if p.host == "" {
		return nil, fmt.Errorf("缺少服务器地址")
	}
	transport := strings.ToUpper(strings.TrimSpace(p.q("protocol")))
	if transport != "TCP" && transport != "UDP" {
		return nil, fmt.Errorf("mieru transport must be TCP or UDP")
	}
	username, password := p.user, p.pass
	if strings.TrimSpace(username) == "" || strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("mieru requires username and password")
	}
	portVal := strings.TrimSpace(p.q("port"))
	if portVal == "" {
		portVal = strings.TrimSpace(p.port)
	}
	if portVal == "" {
		return nil, fmt.Errorf("缺少端口")
	}
	port := 0
	portRange := ""
	if strings.Contains(portVal, "-") {
		a, _, ok := parseMieruRange(portVal)
		if !ok {
			return nil, fmt.Errorf("invalid mieru port-range")
		}
		port = a
		portRange = portVal
	} else {
		n, e := parsePort(portVal)
		if e != nil {
			return nil, fmt.Errorf("invalid mieru port")
		}
		port = n
	}
	f := map[string]any{"transport": transport, "username": username, "password": password}
	if portRange != "" {
		f["port_range"] = portRange
	}
	if s := p.q("multiplexing"); s != "" {
		f["multiplexing"] = s
	}
	if s := p.q("handshake-mode"); s != "" {
		f["handshake_mode"] = s
	}
	if s := p.q("traffic-pattern"); s != "" {
		f["traffic_pattern"] = s
	}
	if v := p.q("udp"); v != "" {
		b, ok := queryBool(v)
		if !ok {
			return nil, fmt.Errorf("invalid mieru udp")
		}
		f["udp"] = b
	}
	return newNode("mieru", p.fragment, p.host, port, f), nil
}
