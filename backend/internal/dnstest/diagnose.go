package dnstest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 511 上游测试的常见失败文案(DescribeFetchFailure / probe 分类实测)。
const (
	errTextTimeout = "超时没有应答:该地址可能不支持此协议,或这条线路不通"
	errTextRefused = "连接被拒绝:该地址在此协议的端口上没有服务"
	errTextReset   = "连接被重置:该地址在此协议的端口上没有服务,或被拦"
)

func simpleDNSQuery(name string) []byte {
	b := make([]byte, 12, 18+len(name))
	binary.BigEndian.PutUint16(b[0:], 0x1234)
	binary.BigEndian.PutUint16(b[2:], 0x0100)
	binary.BigEndian.PutUint16(b[4:], 1)
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			continue
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0, 0, 1, 0, 1)
	return b
}

func classifyNetErr(err error) string {
	if err == nil {
		return ""
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "connection refused"):
		return errTextRefused
	case strings.Contains(low, "connection reset") || strings.Contains(low, "reset by peer") || strings.Contains(low, "broken pipe"):
		return errTextReset
	case strings.Contains(low, "timeout") || strings.Contains(low, "deadline") || strings.Contains(low, "i/o"):
		return errTextTimeout
	}
	return ""
}

func udpProbe(addr, name string, timeout time.Duration) string {
	conn, err := net.DialTimeout("udp", addr, timeout)
	if err != nil {
		return classifyNetErr(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(simpleDNSQuery(name)); err != nil {
		return classifyNetErr(err)
	}
	buf := make([]byte, 512)
	if _, err := conn.Read(buf); err != nil {
		return classifyNetErr(err)
	}
	return ""
}

func tcpProbe(addr string, timeout time.Duration) string {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return classifyNetErr(err)
	}
	_ = conn.Close()
	return ""
}

func tlsProbe(host, addr string, timeout time.Duration) string {
	d := &net.Dialer{Timeout: timeout}
	conn, err := tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: host})
	if err != nil {
		if msg := classifyNetErr(err); msg != "" {
			return msg
		}
		return ""
	}
	_ = conn.Close()
	return ""
}

// diagnoseDirectFailure 在临时内核只给出「超时」时,对直连侧做一次短超时的协议探测,
// 把 511 会立即报出的「连接被拒绝 / 404 Not Found」等失败原因补回来。
func diagnoseDirectFailure(ctx context.Context, proto, host string, port int, path, rawServer string, bootServer, bootProto string, bootPort int) string {
	const short = 600 * time.Millisecond
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	if proto == "tls" || proto == "https" {
		if bootServer != "" {
			bootAddr := net.JoinHostPort(bootServer, fmt.Sprintf("%d", bootPort))
			var msg string
			if bootProto == "tcp" {
				msg = tcpProbe(bootAddr, short)
			} else {
				msg = udpProbe(bootAddr, "www.gstatic.com", short)
			}
			if msg == errTextRefused || msg == errTextReset {
				return msg
			}
		}
	}
	switch proto {
	case "udp":
		return udpProbe(addr, "www.gstatic.com", short)
	case "tcp":
		return tcpProbe(addr, short)
	case "tls":
		return tlsProbe(host, addr, short)
	case "https":
		// 先看 TCP 是否拒绝/重置
		if msg := tcpProbe(addr, short); msg == errTextRefused || msg == errTextReset {
			return msg
		}
		u, err := url.Parse(rawServer)
		if err != nil || u.Host == "" {
			return ""
		}
		if u.Port() == "" && port != 443 {
			u.Host = net.JoinHostPort(u.Hostname(), fmt.Sprintf("%d", port))
		}
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u.String(), bytes.NewReader(simpleDNSQuery("www.gstatic.com")))
		if err != nil {
			return ""
		}
		req.Header.Set("Content-Type", "application/dns-message")
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			if msg := classifyNetErr(err); msg != "" {
				return msg
			}
			return ""
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode != http.StatusOK {
			return "unexpected status: " + resp.Status
		}
		return ""
	}
	return ""
}
