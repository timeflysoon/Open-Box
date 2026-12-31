package dns

import (
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/openbox"
	C "github.com/sagernet/sing-box/constant"

	mDNS "github.com/miekg/dns"
)

var openboxDirectAnswerWarnAt atomic.Int64

// A policy flip may change a watched rule-set without replacing the DNS
// rules object. Capture both generations before network I/O. The nft writer
// checks this same epoch under its lock before installing any lease.
type openboxAnswerGeneration struct {
	rules *openboxDNSRules
	epoch uint64
}

func openboxCaptureAnswerGeneration(rules *openboxDNSRules) openboxAnswerGeneration {
	return openboxAnswerGeneration{rules: rules, epoch: openbox.DirectAnswerEpoch()}
}

func (r *Router) openboxCurrentAnswerGeneration(g openboxAnswerGeneration) bool {
	r.rulesAccess.RLock()
	defer r.rulesAccess.RUnlock()
	return !r.closing && g.rules == r.openboxRules && g.epoch == openbox.DirectAnswerEpoch()
}

// Open-Box(tcp10):直连侧的应答回给客户端之前,把入口本来会送进内核的地址同步写进放行集合(见 common/openbox)。
// 挂在 recordReverseMapping 上:Exchange 和 ExchangeAsync 两个出口成功时都会调它,内核自用的 Lookup 不经过这里
func (r *Router) openboxRecordDirectAnswer(response *mDNS.Msg, transport adapter.DNSTransport, generation openboxAnswerGeneration) {
	if response == nil || transport == nil || len(response.Answer) == 0 || !openbox.DirectAnswersEnabled() {
		return
	}
	if transport.Type() == C.DNSTypeFakeIP || !openbox.IsDirectTransport(transport.Tag()) {
		return
	}
	if !r.openboxCurrentAnswerGeneration(generation) {
		return
	}
	answers := make([]openbox.DirectAnswer, 0, len(response.Answer))
	for _, answer := range response.Answer {
		switch record := answer.(type) {
		case *mDNS.A:
			if addr, ok := netip.AddrFromSlice(record.A); ok {
				answers = append(answers, openbox.DirectAnswer{Addr: addr.Unmap(), TTL: record.Hdr.Ttl})
			}
		case *mDNS.AAAA:
			if addr, ok := netip.AddrFromSlice(record.AAAA); ok {
				answers = append(answers, openbox.DirectAnswer{Addr: addr, TTL: record.Hdr.Ttl})
			}
		}
	}
	if len(answers) == 0 {
		return
	}
	written, err := openbox.RecordDirectAnswersAtEpoch(answers, generation.epoch)
	if err != nil {
		// 表 / 集合不在(内核刚起、服务脚本还没装)时每条应答都会失败:一分钟只记一次
		now := time.Now().Unix()
		if last := openboxDirectAnswerWarnAt.Load(); now-last >= 60 && openboxDirectAnswerWarnAt.CompareAndSwap(last, now) {
			r.logger.Warn("open-box: write direct answers to the entry pass set: ", err)
		}
		return
	}
	if written > 0 && len(response.Question) > 0 {
		r.logger.Debug("open-box: direct answer passed at entry: ", FqdnToDomain(response.Question[0].Name), " (", written, " address(es))")
	}
}
