package clashapi

import (
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/openbox"
	"github.com/sagernet/sing-box/common/trafficcontrol"
	C "github.com/sagernet/sing-box/constant"
	M "github.com/sagernet/sing/common/metadata"
)

// Open-Box(tcp10):关连接时把系统连接跟踪表里的那条记录一起删掉(见 common/openbox)。只管 tun 入站的连接:
// 经共享网络等代理入站进来的连接,连接跟踪里只有「客户端 → 路由器端口」,和目标无关
func openboxForgetTracker(tracker trafficcontrol.Tracker) {
	var batch openbox.TunFlowBatch
	openboxCollectTracker(&batch, tracker)
	_, _ = batch.Forget()
}

func openboxCloseTrackers(trackers []trafficcontrol.Tracker) {
	var batch openbox.TunFlowBatch
	for _, tracker := range trackers {
		openboxCollectTracker(&batch, tracker)
	}
	_, _ = batch.Forget()
	for _, tracker := range trackers {
		_ = tracker.Close()
	}
}

func openboxCollectTracker(batch *openbox.TunFlowBatch, tracker trafficcontrol.Tracker) {
	if tracker == nil {
		return
	}
	metadata := tracker.Metadata()
	if metadata == nil || metadata.Metadata.InboundType != C.TypeTun {
		return
	}
	destination := openboxOriginalDestination(&metadata.Metadata)
	if !metadata.Metadata.Source.IsIP() || !destination.IsIP() {
		return
	}
	batch.Add(metadata.Metadata.Network, metadata.Metadata.Source.AddrPort(), destination.AddrPort())
}

// 终端最初发往的地址:FakeIP 找回域名之前的占位地址、路由改写之前的地址、否则就是目标本身
func openboxOriginalDestination(metadata *adapter.InboundContext) M.Socksaddr {
	for _, candidate := range []M.Socksaddr{metadata.OriginDestination, metadata.RouteOriginalDestination, metadata.Destination} {
		if candidate.IsIP() {
			return candidate
		}
	}
	return M.Socksaddr{}
}

func openboxForgetAllTunFlows() {
	_, _ = openbox.FlushTunFlows()
}
