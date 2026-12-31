//go:build linux

package openbox

import (
	"errors"

	"github.com/sagernet/netlink"
	"golang.org/x/sys/unix"
)

type markFilter struct {
	mark uint32
}

func (f markFilter) MatchConntrackFlow(flow *netlink.ConntrackFlow) bool {
	return flow.Mark == f.mark
}

var conntrackFamilies = []netlink.InetFamily{netlink.InetFamily(unix.AF_INET), netlink.InetFamily(unix.AF_INET6)}

// FlushTunFlows 删掉连接跟踪表里所有带 tun 标记的记录:它们之后的包会按此刻的入口规则重新判,不再沿用
// 当初「送进 tun」的决定。返回删掉的条数
func FlushTunFlows() (uint, error) {
	filter := markFilter{mark: TunInputMark()}
	var (
		total uint
		errs  error
	)
	for _, family := range conntrackFamilies {
		deleted, err := netlink.ConntrackDeleteFilter(netlink.ConntrackTable, family, filter)
		total += deleted
		errs = errors.Join(errs, err)
	}
	return total, errs
}

func (s tunFlowSet) MatchConntrackFlow(flow *netlink.ConntrackFlow) bool {
	if flow == nil {
		return false
	}
	tuple := &flow.Forward
	if tuple.Protocol != unix.IPPROTO_TCP && tuple.Protocol != unix.IPPROTO_UDP {
		return false
	}
	return s.matches(tuple.SrcIP, tuple.DstIP, tuple.SrcPort, tuple.DstPort, tuple.Protocol == unix.IPPROTO_UDP)
}

func (b *TunFlowBatch) Forget() (uint, error) {
	return b.forgetWith(func(ipv6 bool, filter tunFlowSet) (uint, error) {
		family := netlink.InetFamily(unix.AF_INET)
		if ipv6 {
			family = netlink.InetFamily(unix.AF_INET6)
		}
		return netlink.ConntrackDeleteFilter(netlink.ConntrackTable, family, filter)
	})
}
