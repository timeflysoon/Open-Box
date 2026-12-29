package terminaltest

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/conntrack"
	"github.com/timeflysoon/Open-Box/backend/internal/nsprobe"
	"github.com/timeflysoon/Open-Box/backend/internal/routeget"
	"github.com/timeflysoon/Open-Box/backend/internal/routetest"
	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/system"
)

// HoldProber 是能「出结果后先留着连接」的探测器(*nsprobe.Exec 实现)。有它、又接了 Deps.Kernel 时,
// 后端趁连接还开着去读内核连接表,才有 kernel 和 entry;否则这两个字段如实不出现。
type HoldProber interface {
	ProbeHold(ctx context.Context, ns string, req nsprobe.Request, during func(nsprobe.Result)) (nsprobe.Result, string, error)
}

// HoldEventProber 是能提前报 connected 事件的探测器(*nsprobe.Exec 实现):TCP 连上、响应还没回来时就能
// 开始查内核连接表,和上游 462/526 一样让证据收集与等待响应并行。
type HoldEventProber interface {
	ProbeHoldEvents(ctx context.Context, ns string, req nsprobe.Request, onConnected, during func(nsprobe.Result)) (nsprobe.Result, string, error)
}

// RouteGetter 问系统路由(*routeget.Getter 实现)。
type RouteGetter interface {
	Get(ctx context.Context, dst, src, iif string) (routeget.Info, error)
}

// 连接表采样的节奏:上游重试 5 次(0/150/250/350/450 毫秒),建链后再等 250 毫秒重读一次链路。
const (
	kernelLookWindow  = 1500 * time.Millisecond
	kernelLookEvery   = 150 * time.Millisecond
	kernelChainSettle = 250 * time.Millisecond
)

// kernelLook 是连接还开着时对内核连接表的一次查询。
type kernelLook struct {
	conn   *singbox.KernelConn
	direct []string
	err    error
}

// viewConfig 取整理内核连接要用的上下文(见 routetest.ViewConfig):mihomo 的规则写法与内置出站名不一样。
func (h *handlers) viewConfig(ctx context.Context) routetest.ViewConfig {
	cfg := routetest.ViewConfig{}
	if h.d.KernelKind != nil && h.d.KernelKind(ctx) == "mihomo" {
		cfg.Mihomo = true
		// 内置出站改名只有 mihomo 才用得上(sing-box 的 rule 自带可读文本);不按内核跳过的话,
		// 每次终端测试都会白白重算一遍 mihomo 组与内置 tag,白白吃 CPU。
		if h.d.Builtin != nil {
			cfg.Direct, cfg.Block = h.d.Builtin(ctx)
		}
	}
	return cfg
}

// lookupKernel 在连接还开着的时候查内核连接表。刚建立的连接不会立刻出现在表里,链路也往往只记到节点组
// (叶子节点还在拨号),所以这里按上游的节奏重试几次,并在一小会儿后重读一次拿更长的链路。
// 一次没查到就判「没进内核」会把正常走代理的连接说成「连接表里没找到」——那是错判,不是事实。
func (h *handlers) lookupKernel(ctx context.Context, srcIP string, tunMark uint32, r nsprobe.Result) *kernelLook {
	k := &kernelLook{}
	if r.LocalPort == 0 {
		return k
	}
	want := strconv.Itoa(r.LocalPort)
	src := net.ParseIP(srcIP)
	deadline := time.Now().Add(kernelLookWindow)
	var lastErr error
	for {
		snap, err := h.d.Kernel(ctx)
		if err != nil {
			lastErr = err
		} else {
			k.direct = snap.DirectTags
			var hit *singbox.KernelConn
			for i := range snap.Conns {
				c := &snap.Conns[i]
				if c.SourcePort != want || src == nil || !src.Equal(net.ParseIP(c.Source)) {
					continue
				}
				hit = c // 同一个来源地址 + 端口只会有一条;万一重复取最后一条
			}
			if hit != nil {
				// 与 462/526 一致:先认到这条连接就停，链路可能还只记到节点组，
				// 由下面等 250ms 后的重读补全；不要在这里反复等到 chains 非空。
				k.conn = hit
				break
			}
		}
		// 内核连接表里没有,但 conntrack 已经能看到这条流且没被改写成进内核、也没打 tun 标记(旁路直连):
		// 再等内核连接表也不会出现,直接结束,不要白等到 1.5 秒(旁路连接不必等)。
		if k.conn == nil && h.d.Conntrack != nil && r.LocalPort != 0 && r.ConnectTo != "" && r.Port != 0 {
			if entries, err := h.d.Conntrack.Find(ctx, conntrack.Query{Proto: "tcp", Src: srcIP, Sport: r.LocalPort, Dst: r.ConnectTo, Dport: r.Port}); err == nil && len(entries) > 0 {
				ct := entries[len(entries)-1]
				rewritten := !sameIP(ct.RSrc, ct.Dst) || ct.RSport != ct.Dport
				if !rewritten && ct.Mark != tunMark {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			k.err = ctx.Err()
			return k
		case <-time.After(kernelLookEvery):
		}
	}
	if k.err == nil && k.conn == nil && lastErr != nil {
		k.err = lastErr
	}
	// 链路刚建时可能只记到节点组:再等一会儿重读一次,更长就用后面这份
	// 首次命中通常已经带完整链路(叶子 + 组,至少两项);只有只记到节点组一项时才需要等 250ms 重读补全。
	if k.conn != nil && k.conn.ID != "" && len(k.conn.Chains) < 2 {
		select {
		case <-ctx.Done():
		case <-time.After(kernelChainSettle):
		}
		if snap, err := h.d.Kernel(ctx); err == nil {
			for i := range snap.Conns {
				c := &snap.Conns[i]
				if c.ID == k.conn.ID && len(c.Chains) > len(k.conn.Chains) {
					k.conn, k.direct = c, snap.DirectTags
					break
				}
			}
		}
	}
	return k
}

// fillKernelAndEntry 补 kernel 与 entry(以及旁路时的 exit.forward)。
//
// 判定与上游 system/lan-probe.mjs 的 classifyEntry 逐条对齐——只认系统给的证据:
//
//	conntrack 里没有这条流                      → unknown(no-conntrack)
//	回复方被改写成路由器自己的地址(auto_redirect 的 redirect)→ kernel via redirect
//	流被打了 tun 的输入标记                     → kernel via tun
//	内核连接表里有这条连接                      → kernel via connection-table
//	被改写到别处                                → unknown(dnat-elsewhere)
//	路由查不到                                  → unknown(no-route)
//	路由出在 tun 设备上                         → unknown(route-tun,证据矛盾)
//	其余(没被改写、没打标记、路由从非 tun 设备转出)→ bypass
//
// 顺序就是上游的顺序:redirect 先于 tun 标记,先于连接表,先于 dnat-elsewhere。
// 「内核连接表里没记录」本身不是旁路证据,所以它排在改写/路由之后,而不是拿来当旁路结论。
func (h *handlers) fillKernelAndEntry(ctx context.Context, out map[string]any, ex map[string]any, env probeEnv, in routetest.Input, res nsprobe.Result, k *kernelLook) {
	ev := map[string]any{}
	entry := map[string]any{"evidence": ev}
	out["entry"] = entry
	unknown := func(reason string) { entry["kind"], entry["reason"] = "unknown", reason }

	dst := res.ConnectTo
	if dst == "" {
		dst = in.Target
	}
	port := res.Port
	if port == 0 {
		port = in.Port
	}

	// ---- kernel:内核连接表里这条连接怎么记的(上游 out.kernel)
	kernelSeen := false
	kv := map[string]any{"seen": false}
	if k != nil {
		if k.err != nil {
			ev["kernelError"] = k.err.Error()
		}
		if v, ok := routetest.ViewOf(k.conn, k.direct, h.viewConfig(ctx)); ok {
			kernelSeen = true
			kv = map[string]any{
				"seen": true, "id": k.conn.ID, "inbound": k.conn.Inbound,
				"rule": v.Rule, "rulePayload": v.RulePayload, "chains": v.Chains,
				"destinationIP": v.DestinationIP, "host": v.Host, "viaProxy": v.ViaProxy,
			}
			if v.NoDomain {
				kv["noDomain"] = true
			}
			if v.Owner != nil {
				kv["owner"] = v.Owner
			}
		} else if k.conn != nil && k.conn.Inbound != "" {
			kv["inbound"] = k.conn.Inbound
		}
	}
	out["kernel"] = kv

	// ---- conntrack:这条连接在系统里怎么记的。没有 localPort(连接没建起来)也查:
	// SYN_SENT 那条照样能说明包被送去了哪(上游 findFlow 的 sport 是可选的)
	var ct *conntrack.Entry
	if h.d.Conntrack != nil && net.ParseIP(dst) != nil {
		entries, err := h.d.Conntrack.Find(ctx, conntrack.Query{Proto: "tcp", Src: env.srcIP, Sport: res.LocalPort, Dst: dst, Dport: port})
		switch {
		case err != nil:
			ev["conntrackError"] = "unreadable" // 上游读不到时记这个值,不当成「没有这条流」
		case len(entries) > 0:
			ct = &entries[len(entries)-1]
		}
	}
	// 这三个键上游一定给(没有就是空),前端按「有没有」说「conntrack 里没有这条连接」
	ev["conntrack"] = ""
	ev["mark"] = nil
	ev["kernelConn"] = kernelSeen
	if ct != nil {
		ev["conntrack"] = ct.Line
		ev["mark"] = ct.Mark
	}

	// ---- 路由:包会从哪转出
	var route *routeget.Info
	if h.d.Route != nil && net.ParseIP(dst) != nil && env.lanDevice != "" {
		if info, err := h.d.Route.Get(ctx, dst, env.srcIP, env.lanDevice); err == nil {
			route = &info
			ev["route"] = info.Line
		}
	}

	// ---- 入口形态与 nft 旁路集合:来自已部署配置和 nft,和上游一样写进证据
	autoRedirect, tunDevice, tunMark := false, defaultTunDevice, uint32(defaultTunInputMark)
	if env.firstLayer != nil {
		autoRedirect, tunDevice, tunMark = env.firstLayer.AutoRedirect, env.firstLayer.TunDevice, env.firstLayer.InputMark
	}
	ev["autoRedirect"] = autoRedirect
	ev["tunDevice"] = tunDevice
	if net.ParseIP(dst) != nil {
		set, hit := bypassSetHas(ctx, dst)
		ev["set"] = set
		ev["setHit"] = hit
	} else {
		ev["set"], ev["setHit"] = nil, false
	}

	// ---- 判定(顺序与上游 classifyEntry 完全一致)
	rewritten := false
	if ct != nil {
		rewritten = !sameIP(ct.RSrc, ct.Dst) || ct.RSport != ct.Dport
	}
	// 回复方被改写成「路由器自己的地址」才算 redirect:上游拿 `ip -o addr` 的全部地址比,
	// 这里用 system.IsSelfAddr 判本机地址,再并上这次测试用的 LAN 地址(终端问的那个地址)。
	redirected := rewritten && (sameIP(ct.RSrc, env.lanAddr) || system.IsSelfAddr(ct.RSrc))
	marked := ct != nil && ct.Mark == tunMark
	switch {
	case ct == nil:
		unknown("no-conntrack")
	case redirected:
		entry["kind"], entry["via"] = "kernel", "redirect"
		entry["redirectPort"] = ct.RSport
	case marked:
		entry["kind"], entry["via"] = "kernel", "tun"
	case kernelSeen:
		entry["kind"], entry["via"] = "kernel", "connection-table"
	case rewritten:
		unknown("dnat-elsewhere")
		entry["rewrittenTo"] = net.JoinHostPort(ct.RSrc, strconv.Itoa(ct.RSport))
	case route == nil:
		unknown("no-route")
	case route.Dev == tunDevice:
		unknown("route-tun")
	default:
		// masquerade:回包发往的正是这块设备上路由器自己的地址(上游 deviceAddresses.includes(reply.dst))
		addrs := h.deviceAddrs(route.Dev)
		masq := containsAddr(addrs, ct.RDst)
		entry["kind"], entry["device"], entry["masquerade"] = "bypass", route.Dev, masq
		entry["via"] = "forward" // 与上游 511 一致:旁路经转发
		if route.Via != "" {
			entry["gateway"] = route.Via
		}
		fwd := map[string]any{"device": route.Dev, "gateway": route.Via, "masquerade": masq, "address": ""}
		if len(addrs) > 0 {
			fwd["address"] = addrs[0]
		}
		ex["forward"] = fwd
	}
}

// gatherable 报告「入口取证该不该跑」:连上了就跑;没连上但失败在连接阶段也跑;
// DNS 阶段就失败时不跑(上游 terminal-test 在 stage==='dns' 时直接关掉连接,不留证据)。
func gatherable(res nsprobe.Result) bool {
	if res.LocalPort != 0 {
		return true
	}
	if res.DNS != nil && (!res.DNS.OK || res.ConnectTo == "") {
		return false
	}
	return res.Error != ""
}

// entryFallback 给出「没能取证」时的 entry:和上游 api/terminal-test.mjs 末尾那段一致——
// DNS 阶段就失败 = not-connected(地址都没拿到),其余 = no-connection(连接信息没拿到)。
func entryFallback(out map[string]any, res nsprobe.Result) {
	ev := map[string]any{}
	reason := "no-connection"
	if res.LocalPort == 0 && res.DNS != nil && (!res.DNS.OK || res.ConnectTo == "") {
		reason = "not-connected"
	}
	out["entry"] = map[string]any{"kind": "unknown", "reason": reason, "evidence": ev}
	// 上游 out.kernel 一定在(没查到就是 seen:false),前端按它说「内核连接表里没找到」
	if _, has := out["kernel"]; !has {
		out["kernel"] = map[string]any{"seen": false}
	}
}

// deviceAddrs 取一块网卡上的地址:Deps.DeviceAddrs 优先(测试用),没接就用系统网卡。
func (h *handlers) deviceAddrs(dev string) []string {
	if h.d.DeviceAddrs != nil {
		return h.d.DeviceAddrs(dev)
	}
	return deviceAddresses(dev)
}

func sameIP(a, b string) bool {
	x, y := net.ParseIP(a), net.ParseIP(b)
	return x != nil && y != nil && x.Equal(y)
}

func containsAddr(list []string, addr string) bool {
	for _, a := range list {
		if sameIP(a, addr) {
			return true
		}
	}
	return false
}
