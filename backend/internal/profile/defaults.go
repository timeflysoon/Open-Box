// Package profile 管理「档案」(面板的全部设置):默认值、深度合并、校验、落盘。
//
// 档案在内存和磁盘上都是 map[string]any:前端会往里写一些类型声明里没有的键
// (例如 shareRegions、serverInfo),这些键必须原样保留,所以不用固定结构体。
package profile

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

// WAN 是「路由器系统的上游 DNS」的记号(前端 DnsUpstreamCard 的 WAN 常量)。
const WAN = "wan"

// 默认测速地址,与上游 engine/test-url.mjs 的 DEFAULT_TEST_URL / DEFAULT_DIRECT_TEST_URL 一字不差。
// 都是 HTTP:内核与 Clash API 侧原样保留用户给的协议与主机,不再强行升 https。
const (
	// DefaultTestURL 给自动择优组和面板的延迟测试用。
	DefaultTestURL = "http://www.gstatic.com/generate_204"
	// DefaultDirectTestURL 只给内置直连出站用:默认那个是 Google 的域名,
	// 从国内直连去测量出来的是「直连到 Google 有多远」,所以换华为的连接性检查地址。
	DefaultDirectTestURL = "http://connectivitycheck.platform.hicloud.com/generate_204"
)

// legacyTestURL / legacyDirectTestURLs 是以前随包发过的默认值(https 版)。
// 上游启动时会做一次 ensureTestUrlDefaults:只把**恰好等于旧默认值**的档案改回新的 HTTP 默认,
// 用户自己填的地址(哪怕只是改了个端口)一个字都不动。
const legacyTestURL = "https://www.gstatic.com/generate_204"

var legacyDirectTestURLs = []string{
	"https://connectivitycheck.platform.hicloud.com/generate_204",
	"http://www.msftconnecttest.com/connecttest.txt",
}

// 地区取值。
const (
	RegionCN   = "cn"
	RegionIntl = "intl"
)

// ValidRegion 报告 r 是不是支持的地区。
func ValidRegion(r string) bool { return r == RegionCN || r == RegionIntl }

// DefaultDNS 返回某个地区的默认 DNS 设置。
// 上游的默认值以前端 DnsUpstreamCard 的 regionDefaultsPatch 为准:
// 中国大陆——直连用系统上游 DNS,代理走 TCP 1.1.1.1;中国大陆之外——两侧都用系统上游 DNS。
func DefaultDNS(region string) map[string]any {
	proxy, proxyProto := "1.1.1.1", "tcp"
	if region == RegionIntl {
		proxy, proxyProto = WAN, "udp"
	}
	return map[string]any{
		"mode":           "dnsmasq",
		"split":          true,
		"region":         region,
		"direct":         WAN,
		"directProtocol": "udp",
		"directPort":     float64(53),
		"directExtras":   []any{},
		"proxy":          proxy,
		"proxyProtocol":  proxyProto,
		"proxyPort":      float64(53),
		"proxyExtras":    []any{},
		// 走代理的域名不在本地解析,内核回占位地址、连接时把域名交给节点。
		// 上游 2026-09-24 起默认开(OpenWrt / Debian 一样):这里以前写的是 false,
		// 全新安装拿到的就是「本地解析」,和上游默认行为相反。
		"fakeIpForProxy": true,
		// 511 新档案的 rewrite 默认已种入两条规则(initialized=1);可选字段
		// fakeIpRange / domainUpstreams / fakeIpFilter / filter 未设置时不预置,
		// 只有显式写入才出现。
		"rewrite": defaultDNSRewriteValue(),
	}
}

// profileDefaultsJSON 是随包的默认档案种子,逐字节取自上游 v0.1.509 的
// panel/server/defaults/profile-defaults.json(v0.1.462 与它 sha256 相同:
// 2d4b50ae9723c7e4988b9da944ff0bd08303bc65dc6cd3d3713875e3d4414a74)。
//
// 上游在「全新安装」时把这份 JSON 整份写进 openbox/profile(app_storage 里还没有
// 任何 config/* 且没有 openbox/profile 时),已经在用的安装一律不动
// (panel/server/system/seed-defaults.mjs 的 seedDefaultStorage)。它目前只带 routing:
// 一套现成的目标分流(Speed / AI / Youtube / TikTok / Netflix / Github / Google /
// Microsoft / Apple / Games / 国外 / 国内 + 兜底「其他」),取自正式路由器上长期在用的那份。
// Speed 排在最前:测速站点要先于别的站点集命中,不然 speedtest.net 这类会被「国外」先接走。
// 兜底走直连、「国外」带 gfw 被墙域名表:没被站点集挑走的默认不占节点流量。
// 各站点集的出口存的是占位符 'proxy'(= 成员表里的第一个节点组)或 'direct',
// 新装机器上还没有节点组也能用。
//
//go:embed defaults/profile-defaults.json
var profileDefaultsJSON []byte

// seedRouting 是解析后的种子 routing(与上游那份 JSON 里的 routing 一字不差,
// 含 regions / proxyTag / outboundOptions / adBlock 等改版前的老字段)。
var seedRouting = sync.OnceValues(func() (map[string]any, error) {
	var doc struct {
		Routing map[string]any `json:"routing"`
	}
	if err := json.Unmarshal(profileDefaultsJSON, &doc); err != nil {
		return nil, err
	}
	if doc.Routing == nil {
		return nil, errNoSeedRouting
	}
	return doc.Routing, nil
})

var errNoSeedRouting = &seedError{"随包默认档案 defaults/profile-defaults.json 里没有 routing"}

type seedError struct{ msg string }

func (e *seedError) Error() string { return e.msg }

// DefaultRouting 返回默认分流:随包种子里的那套站点集。
//
// 上游存的是「种子形状」(带 regions / proxyTag / outboundOptions / adBlock 等老字段),
// 读档案时由 migrateStoredRouting 翻译并删掉,最终落在 openbox/profile 里的只有
// fallbackName / fallbackIcon / fallbackDefault / policies 四项。这里直接返回那四项:
// 全新安装拿到的就与上游落库形态一致,也省掉一次「先带老字段、再迁移写回」的往返。
//
// policies 里每条的 default 保持种子原值(占位符 'proxy' / 'direct'):
// 'proxy' 由核心的 effectiveOutbound 解析成「成员表里第一个非直连非拒绝的出站」,
// 所以组改名 / 换组之后依然有效。前端不读这个字段(面板上看不到 'proxy' 这三个字母)。
func DefaultRouting() map[string]any {
	seed, err := seedRouting()
	if err != nil {
		// 内嵌文件是编译期常量:解不出来说明代码有问题,不该带着半份默认档案继续跑。
		panic("profile: 随包默认档案损坏: " + err.Error())
	}
	out := map[string]any{
		"policies":        []any{},
		"fallbackDefault": "proxy",
		"fallbackName":    "其他",
		"fallbackIcon":    "globe:generic",
	}
	for _, k := range []string{"policies", "fallbackDefault", "fallbackName", "fallbackIcon", "fallbackIconScale"} {
		if v, ok := seed[k]; ok {
			out[k] = Clone(v)
		}
	}
	return out
}

// SeedRouting 返回随包种子里的整份 routing(含 regions / proxyTag 等旧字段),
// 对应 462/511 的 GET /api/openbox/defaults/routing。它只用于「恢复默认分流」接口,
// 不参与档案迁移判断。
func SeedRouting() map[string]any {
	seed, err := seedRouting()
	if err != nil {
		return nil
	}
	out, _ := Clone(seed).(map[string]any)
	return out
}

// DefaultDNSRewrite 是「DNS 重写」的默认项:511 全新档案会种入这两条规则。
func DefaultDNSRewrite() []any {
	return []any{
		map[string]any{
			"id": "default-services-googleapis-cn", "enabled": true,
			"source": "*.googleapis.cn", "domain": "*.googleapis.com",
			"addresses": []any{}, "note": "",
		},
		map[string]any{
			"id": "default-developers-google-cn", "enabled": true,
			"source": "*.google.cn", "domain": "*.google.com",
			"addresses": []any{}, "note": "",
		},
	}
}

func defaultDNSRewriteValue() map[string]any {
	return map[string]any{"initialized": float64(1), "rules": DefaultDNSRewrite()}
}

// DefaultGroupsInput 是默认节点组的原始输入(交给 core 的 normalizeGroups 补全并带上内置直连 / 拒绝)。
//
// 与上游 defaultGroups()(engine/user-groups.mjs)逐字段一致:全新安装就带两个跨地区的组——
// 「所有-自动」(urltest,300 秒一测、容差 100ms)和「所有-手动」(selector),外加内置的直连 / 拒绝。
// 这两个组是跨地区的,配国旗都不对,默认给地球图标;不给的话新装出来是两个空图标,每个人都得自己挑一次。
// 代理页「节点」页签因此是 2 张卡、「出站节点」页签是 4 张(直连 + 自动 + 手动 + 拒绝)。
func DefaultGroupsInput() []any {
	return []any{
		map[string]any{
			"id": "all-auto", "name": "所有-自动", "type": "urltest",
			"icon": "globe:earth-asia", "mode": "dynamic",
			"keywords": []any{}, "members": []any{},
			"interval":    "300s",
			"tolerance":   100,
			"idleTimeout": "12h",
		},
		map[string]any{
			"id": "all-manual", "name": "所有-手动", "type": "selector",
			"icon": "globe:earth-meridians", "mode": "dynamic",
			"keywords": []any{}, "members": []any{},
		},
	}
}

// Default 返回一份完整的默认档案。
func Default() map[string]any {
	out := map[string]any{
		"ipv6":                 false,
		"ipv6Proxy":            "node",
		"directForNodes":       true,
		"directBypass":         true,
		"rejectQuic":           true,
		"bypassPorts":          "",
		"bypassPortsWhitelist": "",
		"bypassPortsMode":      "blacklist",
		"mihomoTlsSniffPorts":  "",
		"tun":                  map[string]any{"autoRedirect": true, "stack": "mixed", "mtu": float64(0), "tcpMss": float64(0)},
		// 462/511 默认档案包含 bandwidth 与 nodeScoreWeights（业务优选 businessPreference 属例外 C 不加）。
		"bandwidth":        map[string]any{"intervalHours": float64(12), "maxDownloadMB": float64(64), "endpoint": "cloudflare", "customUrl": ""},
		"nodeScoreWeights": map[string]any{"latency": float64(40), "download": float64(30), "jitter": float64(30)},
		// 514:目标分流解锁定时复测(intervalDays 1/3/7,startHour 0..23)。
		"unlockSchedule": map[string]any{"intervalDays": float64(3), "startHour": float64(4)},
		"dns":            DefaultDNS(RegionCN),
		"routing":        DefaultRouting(),
		// 测速地址与上游 engine/test-url.mjs 的两条常量一字不差:默认 HTTP(内核侧原样保留协议)。
		// 以前这里写的是 https 版本,和上游默认不一致,自动择优组与内置直连出站一开始就多一跳 TLS。
		"testUrl":            DefaultTestURL,
		"directTestUrl":      DefaultDirectTestURL,
		"testExpectedStatus": "",
		// 上游 DEFAULT_PROFILE.traffic.keepMonths 是 3 个月(正式路由器实测一天约 0.75MB,3 个月 ≈ 70MB)。
		"traffic":      map[string]any{"keepMonths": float64(3)},
		"updates":      map[string]any{"openbox": map[string]any{"auto": false, "hour": float64(4)}},
		"autoRestart":  map[string]any{"enabled": false, "hour": float64(4), "days": float64(1)},
		"servers":      []any{},
		"clientRoutes": []any{},
	}
	// 读档案时的 effective() 会把种子里的策略默认出口 proxy 规整成具体组「所有-手动」；
	// Default() 必须返回同一形态，否则全新档案 Get 与 Default 不一致。
	normalizePolicyDefaults(out)
	return out
}

// RegionDefaults 是 GET /api/openbox/profile/defaults?region=x 的 defaults 字段。
func RegionDefaults(region string) map[string]any {
	// 511 实测:cn / intl / 非法值回落 proxy;other / hkmo(忽略大小写)返回 direct。
	r := strings.ToLower(strings.TrimSpace(region))
	fallback := "proxy"
	if r == "other" || r == "hkmo" {
		fallback = "direct"
	}
	return map[string]any{
		"fallbackDefault": fallback,
		"dns":             map[string]any{"split": true},
		"routing":         map[string]any{"fallbackDefault": fallback},
	}
}

// Clone 深拷贝 JSON 形态的值(map[string]any / []any / 标量)。
func Clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = Clone(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = Clone(e)
		}
		return out
	default:
		return v
	}
}
