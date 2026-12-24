// Package sub 负责订阅的拉取与解析(M1)。
//
// 解析结果是 openbox-core 的 configDetailed 认识的节点形状:
//
//	{ "tag", "type", "server", "server_port", "fields": { ... } }
//
// fields 里的键沿用 sing-box 出站的写法(uuid / password / tls / transport ...),core 的 emit 包按这些键生成出站。
// 只依据公开的分享链接约定(SIP002、v2rayN vmess、v2rayN/Xray 的 VLESS 分享、hysteria2 / tuic / anytls 的 URI 规范)
// 和 sing-box 官方文档写成,没有参考上游的闭源实现。
package sub

import "errors"

// 订阅格式名,原样显示在前端预览里。
const (
	FormatLinks   = "sharelink" // 一行一个分享链接
	FormatBase64  = "sharelink" // 整份内容是 base64 编码的分享链接
	FormatSingBox = "singbox"   // sing-box 配置的 outbounds(511 输出值)
	FormatClash   = "clash"     // Clash / Mihomo 的 proxies
)

// 解析失败的原因,与前端 OpenboxSkippedNode.reason 一致。
const (
	ReasonUnsupportedType      = "unsupported-type"
	ReasonUnsupportedPlugin    = "unsupported-plugin"
	ReasonUnsupportedTransport = "unsupported-transport"
	ReasonInvalid              = "invalid"
)

var (
	// ErrEmpty 表示订阅内容是空的。
	ErrEmpty = errors.New("订阅内容为空")
	// ErrNoNodes 表示内容能读,但里面一个可用节点都没有。
	ErrNoNodes = errors.New("订阅里没有可用的节点")
	// ErrUnrecognized 表示内容既不是分享链接、base64、sing-box 配置,也不是 Clash 配置。
	ErrUnrecognized = errors.New("无法识别订阅内容的格式（既不是 Clash YAML、sing-box JSON,也不是分享链接）。请确认订阅地址填的是订阅链接本身,而不是机场网页或拦截/认证页；若机场开启了网页订阅认证（按 IP 放行）,请确认开启认证的浏览器与拉取订阅使用同一出口 IP,或关闭该认证开关。")
)

// Node 是一个解析好的节点。
type Node struct {
	Tag         string `json:"tag"`
	OriginalTag string `json:"originalTag,omitempty"`
	// AutoRenameBase 是自动重命名使用的模式串(保留 {seq} 占位,如「香港-{seq}」):
	// 序号漂移后靠它识别「还是同一个自动命名节点」;手工改名/关闭自动改名的节点为空。
	AutoRenameBase string `json:"autoRenameBase,omitempty"`
	// RegionCode 是改名时命中的地区所绑定的国家代码(ISO 3166-1 alpha-2),没命中为空;界面按它显示国旗。
	RegionCode string `json:"regionCode,omitempty"`
	// RegionName 是命中的地区条目的名字(如「香港」),节点组的动态关键词会同时匹配它;core 不读。
	RegionName string         `json:"regionName,omitempty"`
	Type       string         `json:"type"`
	Server     string         `json:"server"`
	ServerPort int            `json:"server_port"`
	Fields     map[string]any `json:"fields"`
	// Rate 是机场给的节点倍率(1 = 不计倍,2 = 双倍消耗)。只有登录来源拿得到
	// (user/server/fetch 里每个节点的 rate),链接订阅留空;面板在原名称后面显示「2×」。
	// 退出对齐时它不参与内核配置,只是随节点存下来。
	Rate *int64 `json:"rate,omitempty"`
	// SubscriptionID 是节点所属订阅的 id。官方 openbox/nodes 存的是扁平数组,
	// 每个节点自带 subscriptionId;main 早先按订阅分组存进 sub-nodes。
	// 现在两边同一份数据:读的时候按它分组,写的时候平铺回去。
	SubscriptionID string `json:"subscriptionId,omitempty"`
}

// Skipped 是没能导入的条目。
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty"`
	Type   string `json:"type"`
	Detail string `json:"detail,omitempty"`
}

// Result 是一份订阅解析后的结果。
type Result struct {
	Format  string    `json:"format"`
	Nodes   []Node    `json:"nodes"`
	Skipped []Skipped `json:"skipped"`
	// DNSHints 是原文 dns 段里自带的解析器地址(原样,未校验)。只在预览 / 登录响应里
	// 用来预填「订阅 DNS 解析」;链接订阅(v2ray / base64)没有 dns 段,这里是空的。
	DNSHints []string `json:"-"`
}
