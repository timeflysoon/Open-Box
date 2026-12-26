package clientapp

import (
	"math"
	"strconv"
	"strings"
)

// GlobalRadius 是下发给客户端的全局圆角(对齐上游 v0.1.523 panelGlobalRadius):
//
//   - 优先读 config/corner-radius;这条键不存在时才回退旧的 config/global-radius。
//   - 四舍五入后夹在 0..50;缺失、空串、非数字、NaN/Inf 都回落 16。
//   - 只有回退到旧键时,旧版的 15 / 16 才归一到 16(与面板前端迁移口径一致)。
//
// 这个值不进客户端 bundle 的 fingerprint;客户端配对时从 bundle 取一次,之后靠 regions 响应刷新。
func (s *Service) GlobalRadius() int {
	const (
		defaultRadius = 16
		maxRadius     = 50
	)
	if s == nil || s.Store == nil {
		return defaultRadius
	}
	raw, ok, err := s.Store.SettingRaw("config/corner-radius")
	legacy := false
	if err != nil || !ok {
		legacy = true
		raw, ok, err = s.Store.SettingRaw("config/global-radius")
		if err != nil || !ok {
			return defaultRadius
		}
	}
	v, perr := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if perr != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return defaultRadius
	}
	if legacy && (v == 15 || v == 16) {
		return defaultRadius
	}
	v = math.Round(v)
	if v < 0 {
		v = 0
	}
	if v > maxRadius {
		v = maxRadius
	}
	return int(v)
}
