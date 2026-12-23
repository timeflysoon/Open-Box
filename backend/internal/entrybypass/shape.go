package entrybypass

import (
	"context"
	"fmt"
	"math/big"
	"strings"
)

// 入口旁路要知道一个 geoip / 用户规则集「是不是纯目标 IP 规则」、里面有哪些网段。
// 两个内核取形状的方式不同(mihomo 走 DeployedReader + `rule-set decompile`,sing-box 走随包规则库),
// 但判法一致:含 logical / invert / 嵌套 rules 的算「说不清范围」;含域名类字段或别的字段的,入口只按 IP 放行会放大范围。

// RuleShape 是一份规则集的形状。四个切片永远不是 nil(JSON 里是 [] 而不是 null)。
type RuleShape struct {
	CIDRs      []string `json:"cidrs"`
	Unbounded  bool     `json:"unbounded"`
	DomainKeys []string `json:"domainKeys"`
	OtherKeys  []string `json:"otherKeys"`
}

// Clone 返回深拷贝(缓存里取出来的形状不能给调用方改)。
func (s RuleShape) Clone() RuleShape {
	return RuleShape{
		CIDRs:      append([]string{}, s.CIDRs...),
		Unbounded:  s.Unbounded,
		DomainKeys: append([]string{}, s.DomainKeys...),
		OtherKeys:  append([]string{}, s.OtherKeys...),
	}
}

// ShapeFunc 取一个规则集的形状。错误文案直接拼进「说不清」的原因里。
type ShapeFunc func(ctx context.Context, tag string) (RuleShape, error)

// FS 是这里用到的最小文件系统接口(mihomo 的 FS 天然满足;sing-box 侧用不到)。
type FS interface {
	Exists(path string) bool
}

// 假 IP 池(上游 engine/dns.mjs 的 FAKEIP_V4 / FAKEIP_V6)。
//
// 上游把这两个值写死,因为它把 fake-ip 地址池也写死在这两段上;main 的 v4 池可以由档案
// dns.fakeIpRange 改,所以调用方用 Deps.FakeIPPools 传「此刻生效的那份」。没传时用这两个值,
// 与上游逐字一致。
const (
	DefaultFakeIPv4Pool = "198.19.0.0/16"
	DefaultFakeIPv6Pool = "2001:2::/49"
)

// DefaultFakeIPPools 是上游的固定池,给「没传池子」的调用方兜底。
var DefaultFakeIPPools = []string{DefaultFakeIPv4Pool, DefaultFakeIPv6Pool}

// EnsureDefaultFakeIPv6:526 的 nativeBypass 不论 IPv6 是否启用都扣默认 v6 占位池
// (2001:2::/49);core 的 fakeIpPools 只在 IPv6 走节点时代才带 v6,这里补齐。
func EnsureDefaultFakeIPv6(pools []string) []string {
	if len(pools) == 0 {
		return pools
	}
	for _, p := range pools {
		if p == DefaultFakeIPv6Pool {
			return pools
		}
	}
	out := append([]string{}, pools...)
	return append(out, DefaultFakeIPv6Pool)
}

func maxAddr(family int) *big.Int {
	m := new(big.Int).Lsh(big.NewInt(1), uint(FamilyBits(family)))
	return m.Sub(m, big.NewInt(1))
}

// lastAddrCIDR 对应上游 AM:返回列表里第一条「一直到地址空间末尾」的网段原文,没有就返回空串。
func lastAddrCIDR(cidrs []string) string {
	for _, s := range cidrs {
		if c, ok := ParseCIDR(s); ok {
			if r := c.Range(); r.End.Cmp(maxAddr(r.Family)) == 0 {
				return s
			}
		}
	}
	return ""
}

// describeRanges 对应上游 xM:前三段写成「起点…」用顿号连起来,多于三段再加「 等 N 段」。
func describeRanges(rs []Range) string {
	n := len(rs)
	if n > 3 {
		n = 3
	}
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = FormatIP(rs[i].Family, rs[i].Start) + "…"
	}
	out := strings.Join(parts, "、")
	if len(rs) > 3 {
		out += fmt.Sprintf(" 等 %d 段", len(rs))
	}
	return out
}
