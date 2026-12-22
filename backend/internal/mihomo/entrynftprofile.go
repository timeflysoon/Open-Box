package mihomo

import (
	"errors"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
)

// BuildEntryNftFromProfile 按档案生成入口 nft，供 sing-box 部署使用。
//
// 为什么放在这个包：nft 正文只有一份实现（entrynft.go，逐字对上游 mu），两个内核共用。
// mihomo 包反过来依赖 singbox（Built / ListedBuilder），singbox 不能 import 这里，
// 所以由 main 把本函数注入 singbox.System.EntryNft。
//
// 输入与上游 system/deploy.mjs 的 writeEntry 一一对应：端口名单、终端分流、tcpMss、
// FakeIP 占位池、DNS 端口。上游把这一整组都交给 entryBypassNft；少一样就会错：
//   - 少了 FakeIP 池：端口放行连发往 198.19.0.0/16 的包也打放行位放走，占位地址只有内核
//     认得，放走之后从 WAN 发出去哪都到不了（上游 GitHub #572 / #517）；
//   - 少了终端名单：dnsmasq 转发的查询来源都是本机，内核按终端答解析的那部分失效；
//   - 少了 dnsPort：终端查询不会被改道进内核 DNS 入站。
//
// 直连段仍交给 sing-box 自己的 route_exclude_address_set，不在 nft 里重复。
func BuildEntryNftFromProfile(req singbox.EntryNftRequest) (string, error) {
	profile, config, lanIfaces := req.Profile, req.Config, req.LANIfaces
	ports := BypassPortsOf(profile)
	auto := tunAutoRedirect(config)

	// 白名单端口、或有「只决定谁进内核」的终端时，规则要带 iifname；
	// 缺接口名生成的是一份不生效的规则，宁可让部署失败。
	if ports.Mode == "whitelist" && NormalizePorts(ports.Ports) != "" && len(lanIfaces) == 0 {
		return "", errors.New("找不到可应用端口白名单的局域网接口")
	}
	if auto && len(AdmitLists(profile["clientRoutes"]).IPs) > 0 && len(lanIfaces) == 0 {
		return "", errors.New("找不到可应用终端白名单的局域网接口")
	}

	dnsMode := nestedString(profile, "dns", "mode")
	if dnsMode == "" {
		dnsMode = "hijack"
	}
	directTag, blockTag := entryBuiltinTags(config, req.Builtin)
	routes := NormalizeClientRoutes(profile["clientRoutes"], directTag)
	opts := RouteOpts{
		DNSMode: dnsMode, AutoRedirect: auto, PureTun: !auto,
		DirectBypass: boolPtr(profile["directBypass"]),
		SplitDNS:     isTrue(nestedValue(profile, "dns", "split")),
		DirectTag:    directTag, BlockTag: blockTag,
	}
	fakeV4, fakeV6 := splitFamily(dedupeStrings(req.FakeIPPools))
	// 「只让这些终端进内核」名单外终端的查询转给内核的直连 DNS 入站：配置里有这个入站才转
	// （core 的 engine/config.mjs 按档案决定，tag / 端口与 core/internal/config/consts.go 一致）。
	admitPort := 0
	if hasInboundTag(config, "dns-in-direct") {
		admitPort = mihomoAdmitDNSPort
	}

	tunV4, tunV6 := tunDNSAddresses(config)
	// sing-box 的 tun 入站没有 dns_address 字段:511 仍把固定 TUN DNS 地址写进入口 nft 的防泄露链。
	if tunV4 == "" && tunV6 == "" {
		if hasInboundTag(config, "tun-in") {
			tunV4, tunV6 = "172.19.0.2", "fdfe:dcba:9876::2"
		}
	}
	return BuildEntryNft(EntryNftInput{
		Ports:            ports.Ports,
		PortsMode:        ports.Mode,
		ClientRoutes:     profile["clientRoutes"],
		AutoRedirect:     auto,
		PureTun:          !auto,
		LANIfaces:        lanIfaces,
		DirectAnswered:   req.DirectAnswered,
		FallbackKeepIPv4: []string{},
		DirectIPCidrs:    nil,
		// tcpMss 两个内核都靠入口 nft 钳制:sing-box 的 tun 没有这个选项,
		// 由 core/config/tunoptions.go 的 TunTCPMss 负责取值,与 mihomo 的 TunOf 同源。
		TCPMss:          TunOf(profile).TCPMSS,
		TerminalDNS:     EntryLists(terminalCandidates(routes, profile, BuiltinNames{Direct: directTag, Block: blockTag}), opts),
		DNSPort:         DNSListenPort,
		DNSV6:           isTrue(profile["ipv6"]),
		FakeIPCidrs:     FakeIPCidrs{V4: fakeV4, V6: fakeV6},
		AdmitDNSPort:    admitPort,
		TunDNSAddresses: TunDNS{V4: tunV4, V6: tunV6},
		// 与 511 一致:有 TUN DNS 地址时另建两条 drop 链,拦终端绕过 dnsmasq
		// 直接打 TUN DNS / fake-ip 池(纯 TUN 也保留;不拦的话 dnsmasq 接管等于被绕开)。
		ProtectTunDNS:  tunV4 != "" || tunV6 != "",
		DNSUpstreamIPs: directDNSIPs(config),
	}), nil
}

// entryBuiltinTags 取内置直连 / 拒绝的 tag：优先用 core 随配置回传的名字，
// 缺了再从 outbounds 的 type 反推（block 唯一，direct 排除 dnsmasq 出站）。
func entryBuiltinTags(config map[string]any, b singbox.BuiltinTags) (direct, block string) {
	direct, block = b.Direct, b.Block
	if direct != "" && block != "" {
		return direct, block
	}
	outbounds, _ := config["outbounds"].([]any)
	for _, o := range outbounds {
		m, _ := o.(map[string]any)
		if m == nil {
			continue
		}
		tag, _ := m["tag"].(string)
		switch m["type"] {
		case "block":
			if block == "" {
				block = tag
			}
		case "direct":
			if direct == "" && tag != "dnsmasq" {
				direct = tag
			}
		}
	}
	if direct == "" {
		direct = "direct"
	}
	if block == "" {
		block = "block"
	}
	return direct, block
}

// hasInboundTag 报告配置里有没有这个 tag 的入站。
func hasInboundTag(cfg map[string]any, tag string) bool {
	inbounds, _ := cfg["inbounds"].([]any)
	for _, o := range inbounds {
		m, _ := o.(map[string]any)
		if m != nil && m["tag"] == tag {
			return true
		}
	}
	return false
}

// tunAutoRedirect 报告这份配置的 tun 入站是不是 auto_redirect。
// 找不到 tun 入站按「不是」处理：走纯 TUN，入口只保留端口与终端规则。
func tunAutoRedirect(cfg map[string]any) bool {
	inbounds, _ := cfg["inbounds"].([]any)
	for _, o := range inbounds {
		m, _ := o.(map[string]any)
		if m == nil || m["type"] != "tun" {
			continue
		}
		on, _ := m["auto_redirect"].(bool)
		return on
	}
	return false
}

// tunDNSAddresses 取 tun 入站的 dns_address(v4 / v6 各一个)。没有就返回空串。
func tunDNSAddresses(config map[string]any) (string, string) {
	list, _ := config["inbounds"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil || m["type"] != "tun" {
			continue
		}
		addrs, _ := m["dns_address"].([]any)
		var v4, v6 string
		for _, a := range addrs {
			s, _ := a.(string)
			switch ipFamily(s) {
			case 4:
				if v4 == "" {
					v4 = s
				}
			case 6:
				if v6 == "" {
					v6 = s
				}
			}
		}
		return v4, v6
	}
	return "", ""
}

// directDNSIPs 取这份配置里直连侧上游 DNS 的 IP:只收 IP;DoT/DoH 的 server 是域名时,
// 取它 domain_resolver 指向的 bootstrap 那台的 IP(取不到就不写,不猜)。
func directDNSIPs(config map[string]any) []string {
	dns, _ := config["dns"].(map[string]any)
	if dns == nil {
		return nil
	}
	servers, _ := dns["servers"].([]any)
	byTag := map[string]string{}
	for _, item := range servers {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		if tag, ok := m["tag"].(string); ok {
			if srv, ok := m["server"].(string); ok {
				byTag[tag] = srv
			}
		}
	}
	out := []string{}
	for _, item := range servers {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		tag, _ := m["tag"].(string)
		if tag != "dns-direct" && !strings.HasPrefix(tag, "dns-direct__") {
			continue
		}
		srv, _ := m["server"].(string)
		if isIPText(srv) {
			out = append(out, srv)
			continue
		}
		if boot, ok := m["domain_resolver"].(string); ok {
			if v := byTag[boot]; isIPText(v) {
				out = append(out, v)
			}
		}
	}
	return out
}
