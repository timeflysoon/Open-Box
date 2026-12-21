package hotapply

import (
	"context"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// PendingSource 是「待重启」的判断(*singbox.Applied 满足)。
type PendingSource interface {
	Pending(ctx context.Context) (singbox.PendingRestart, error)
}

// PendingWatch 在「在线更新排着 / 正在跑」时把 nodes 这条原因暂时按住。
//
// 上游 api/hot-apply.mjs 的 createRestartPending 就是这么用的:`outboundsDiffer && !hotApplier.busy()`
// 才把 nodes 加进原因 —— 刚保存完节点、在线更新还排着队的那一两秒里,右上角不该闪一下「要重启内核」。
// 别的几组(DNS / 分流 / 入站 / 系统)照原样报:那些本来就要重启,和在线更新无关。
//
// 只做过滤,不改判断本身:在线更新失败(老内核、内核核对不过)之后 busy 变回 false,下一次轮询
// 就会老老实实把 nodes 报出来。
type PendingWatch struct {
	Base PendingSource
	Busy func() bool
}

// nodesDetailCodes 是忙时(在线更新排着 / 正在跑)要按住的节点明细码。
// 只按 nodes_and_groups:511 实测(.5)在 dns.mode / tun 与链式代理一起改时,pendingRestart 的
// reasons 里没有 nodes,但 details 仍带 chain_proxies(如 ["dns_mode","chain_proxies"])。
var nodesDetailCodes = map[string]bool{
	singbox.DetailNodesAndGroups: true,
}

// Pending 转发 Base 的结果,忙的时候摘掉 nodes。
func (w PendingWatch) Pending(ctx context.Context) (singbox.PendingRestart, error) {
	if w.Base == nil {
		return singbox.PendingRestart{Reasons: []string{}, Details: []string{}}, nil
	}
	p, err := w.Base.Pending(ctx)
	if err != nil || !p.Pending || w.Busy == nil || !w.Busy() {
		return p, err
	}
	out := singbox.PendingRestart{Reasons: []string{}, Details: []string{}}
	for _, r := range p.Reasons {
		if r == singbox.ReasonNodes {
			continue
		}
		out.Reasons = append(out.Reasons, r)
	}
	for _, d := range p.Details {
		if nodesDetailCodes[d] {
			continue
		}
		out.Details = append(out.Details, d)
	}
	out.Pending = len(out.Reasons) > 0
	if !out.Pending {
		out.Details = []string{}
	}
	return out, nil
}
