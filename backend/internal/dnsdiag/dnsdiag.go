// Package dnsdiag 定义 route-test / terminal-test 的请求体类型。
// 类型名与上游 511 一致(dnsdiag.RouteTestInput / dnsdiag.TerminalTestInput),
// 这样 json.Unmarshal 失败时的 Go 错误文案(含数组/标量顶层与字段类型错误)才能逐字对齐。
package dnsdiag

import "github.com/timeflysoon/Open-Box/backend/internal/routetest"

// TerminalTestInput 是 POST /api/openbox/terminal-test 的请求体。
type TerminalTestInput struct {
	Target   string `json:"target"`
	Port     any    `json:"port"`
	Method   string `json:"method"`
	SourceIP string `json:"sourceIp"`
}

// RouteTestInput 是 POST /api/openbox/route-test 的请求体。
type RouteTestInput struct {
	Target   string `json:"target"`
	Port     any    `json:"port"`
	Method   string `json:"method"`
	SourceIP string `json:"sourceIp"`
}

// PredictRouteInput 是 POST /api/openbox/penetration 的请求体。
type PredictRouteInput struct {
	Target string `json:"target"`
	Port   any    `json:"port,omitempty"`
}

// Input 按 routetest 的端口口径(数字或数字字符串,1–65535 的整数才算)转成内部输入。
func (t TerminalTestInput) Input() routetest.Input {
	return routetest.InputFromFields(t.Target, t.Port, t.Method, t.SourceIP)
}

// Input 按 routetest 的端口口径转成内部输入。
func (r RouteTestInput) Input() routetest.Input {
	return routetest.InputFromFields(r.Target, r.Port, r.Method, r.SourceIP)
}
