import { setDnsRewriteRules } from '@/helper/domainRewrite'
// Thin fetch wrappers around the Open-Box backend (panel/server/api/{profile,subscriptions,deploy}.mjs).
// Every call goes through fetchServerApi so a 401/403 auth hiccup mid-request is handled the
// same way the rest of the app already handles it (redirect to login/setup).
import { fetchServerApi } from '@/store/auth'

export interface OpenboxProfileRoutingCategory {
  ruleset: string
  target: string
}

// 兜底站点集的默认选中项。'proxy' 是迁移留下的占位(表示"第一个节点组"),
// 其余就是一个出站名(direct / 某个节点组 / block)。
export type OpenboxRuleAction = 'direct' | 'proxy'

// 一个站点集 = 一组匹配规则 + 内核里一个同名 selector。它不记具体节点:
// selector 的成员由 outboundOptions 决定,用户在代理页点选。
export interface OpenboxRoutingPolicy {
  id: string
  name: string
  icon?: string
  // 图标缩放:整数像素偏移,0 = 不缩放(见 components/common/IconScaleInput.vue)
  iconScale?: number
  // selector 的默认选中项(direct / 某个节点组 / block)
  default?: string
  // 停用 = 留在列表里,不进内核配置
  enabled?: boolean
  rulesets?: string[]
  // 规则集链接:一个网址,里面是现成的域名 / IP 名单(Clash 的 .list 或一行一个),
  // 部署时下回来编成规则集(见 server/system/rule-lists.mjs)
  ruleUrls?: string[]
  domain?: string[]
  domainSuffix?: string[]
  domainKeyword?: string[]
  ipCidr?: string[]
  // 目标端口条件(对齐上游 v0.1.500):51820 或 1000-2000,多个用逗号隔开。
  // 与域名 / IP 是「或」的关系:端口命中就走这个站点集。
  ports?: string[]
  // 每条规则的备注:键是「类型:值」(geosite-cn 这类规则集记成 ruleset:geosite-cn),值是备注文字
  notes?: Record<string, string>
  // 目标分流解锁条件(对齐上游 v0.1.514):只有账本里解锁通过的平台匹配条件的节点才会进入派生组;
  // 无匹配节点时该分流严格拒绝(__uf:block),不会回落到直连。
  unlockFilter?: string[]
  unlockFilterMode?: 'and' | 'or'
}

// 前置自定义分流:固定置顶、删不掉的一条,排在所有站点集之前。
// 和站点集的区别是每一行各带一个出口:站点集整个集共用一条线路、还只能选到节点组,
// 这里一行一条规则、一行一个出口,而且能选到具体节点。
export interface OpenboxCustomRule {
  // port:目标端口(「51820」「1000-2000」,逗号分隔多个),只有前置自定义分流有这一档
  type: 'domainSuffix' | 'domain' | 'domainKeyword' | 'ipCidr' | 'geosite' | 'geoip' | 'ruleUrl' | 'ruleset' | 'port'
  value: string
  // 这一行自己的出口:出站 tag(节点名或节点组名),或 direct / block 占位
  outbound: string
  // 这一行的备注(可选)
  note?: string
  // 所属页签 id(同一页签的规则共用一个出口)
  tabId?: string
}

// 前置自定义分流的「出口页签」:页签顺序即匹配优先级,页签内按规则顺序匹配
export interface OpenboxCustomTab {
  id: string
  outbound: string
}

export interface OpenboxCustomPolicy {
  name?: string
  icon?: string
  iconScale?: number
  enabled?: boolean
  // 顺序即匹配顺序,先命中的先生效
  rules?: OpenboxCustomRule[]
  // 出口页签(从左到右匹配);老档案没有这个字段,打开编辑器时按相邻同出口的规则归并
  tabs?: OpenboxCustomTab[]
}

// 「出站」页签:每个站点集的 selector 里能选到哪几类东西
export interface OpenboxOutboundOptions {
  direct?: boolean
  reject?: boolean
  groups?: boolean
}

export interface OpenboxProfileRouting {
  proxyTag?: string
  fallbackDefault?: string
  // 兜底站点集的名字(默认「其他」,就是内核里的出站 tag)和图标
  fallbackName?: string
  fallbackIcon?: string
  fallbackIconScale?: number
  // 代理页「策略」页签的显示顺序(站点集名字),在「策略设置」里拖出来的;和命中顺序分开
  displayOrder?: string[]
  // 改版前的地区层;服务端读出来时会翻译成站点集,并把结果写回档案
  regions?: unknown[]
  regionId?: string
  regionMode?: string
  outboundOptions?: OpenboxOutboundOptions
  // 前置自定义分流(固定置顶那一条)
  custom?: OpenboxCustomPolicy
  policies?: OpenboxRoutingPolicy[]
  adBlock?: boolean
  adRuleset?: string
  // 改版前的老字段,界面不再写;服务端读出来时会翻译成上面的新模型
  categories?: OpenboxProfileRoutingCategory[]
  directRulesets?: string[]
  fallback?: string
}

// DNS 劫持方式:off 不碰 DNS / hijack 防火墙(nft)劫持 / dnsmasq 转发(默认)
export type OpenboxDnsMode = 'off' | 'hijack' | 'dnsmasq'
// DNS 重写的一条规则(server/engine/dns-rewrite.mjs):源域名(精确或 *.泛域名)→ 目标域名(动态解析)或固定地址
export interface OpenboxDnsRewriteRule {
  id: string
  enabled?: boolean
  source: string
  domain?: string
  addresses?: string[]
  note?: string
}
// tls = DoT:地址收 IP 或域名(默认端口 853),域名时和 DoH 一样需要 bootstrap
export type OpenboxDnsProtocol = 'udp' | 'tcp' | 'https' | 'tls'
export interface OpenboxDnsBootstrap { server: string; protocol: 'udp' | 'tcp'; port: number }
export interface OpenboxDnsExtra { server: string; protocol?: OpenboxDnsProtocol; port?: number; bootstrap?: OpenboxDnsBootstrap | null }
// 指定域名 DNS 的一条规则:matchType 为 domain(精确)/ domainSuffix(该域及其子域);同一台上游只写一次地址
export interface OpenboxDnsDomainUpstreamRule {
  id: string
  enabled?: boolean
  matchType: 'domain' | 'domainSuffix'
  // 最多 64 个(面板拦着,后端 / core 也按这个上限收)
  domains: string[]
  protocol?: OpenboxDnsProtocol
  server: string
  port?: number
  bootstrap?: OpenboxDnsBootstrap | null
  note?: string
}

export interface OpenboxProfileDns {
  filter?: DnsFilterSettings
  split?: boolean
  mode?: OpenboxDnsMode
  // DNS 上游:地址收 IP、记号 'wan'(路由器系统的上游 DNS)或 DoH 的 https 地址,协议是 udp / tcp / https(DoH),
  // 端口默认 53(DoH 取地址里的端口,缺省 443);DoH 另带 bootstrap:解析 DoH 主机名用的 DNS(server 为 'wan' 即用路由器的上游 DNS)。
  // extras 是备用上游(每侧最多 3 个,和主上游并发查询)。region:路由器在中国大陆(cn)还是之外(intl)
  region?: 'cn' | 'intl'
  directProtocol?: OpenboxDnsProtocol
  directPort?: number
  directBootstrap?: OpenboxDnsBootstrap | null
  directExtras?: OpenboxDnsExtra[]
  proxyProtocol?: OpenboxDnsProtocol
  proxyPort?: number
  proxyBootstrap?: OpenboxDnsBootstrap | null
  proxyExtras?: OpenboxDnsExtra[]
  direct?: string
  proxy?: string
  // 走代理的域名由内核发占位地址(FakeIP 原型):域名交给选中的节点解析,解析和连接落在同一个节点
  fakeIpForProxy?: boolean
  // FakeIP 的 v4 地址池(留空 = 内核默认:sing-box 198.19.0.0/16 / Mihomo 198.18.0.0/16)。
  // 与别的 TUN / 虚拟网卡网段冲突时改成 /15~/24 的 IPv4 CIDR,改完要重启内核
  fakeIpRange?: string
  // 监听 53 端口(仅 systemd 部署;上游 v0.1.485):在保留 7853 的同时额外监听 0.0.0.0:53,旁路由终端可直接把本机 IP 设为 DNS。
  // 容器部署一直监听、openwrt 的 53 归 dnsmasq,都不看这个字段;改完要重启内核
  listen53?: boolean
  // 指定域名 DNS(面板「域名分流上游」):为特定域名 / 通配子域指定直连上游,只决定用哪个上游解析,
  // 不改变是否进 FakeIP(要拿真实 IP 用下面的 fakeIpFilter)
  domainUpstreams?: { enabled?: boolean; rules: OpenboxDnsDomainUpstreamRule[] }
  // 不进 FakeIP 的域名(mihomo fake-ip-filter,rule 模式写法,一行一条原样写入;仅 Mihomo 内核生效)。
  // 名单是按行切开的数组,含注释(#)与空行
  // 三种模式各存各的名单(语法互不通用);entries 是旧档案字段,仅用于兼容老数据
  fakeIpFilter?: {
    enabled?: boolean
    mode?: 'blacklist' | 'whitelist' | 'rule'
    entriesByMode?: { blacklist?: string[]; whitelist?: string[]; rule?: string[] }
    entries?: string[]
  }
  // DNS 重写:initialized 记「默认规则补过了」,rules 是整份规则表(空数组 = 用户不要任何重写)
  rewrite?: { enabled?: boolean; initialized?: number; rules: OpenboxDnsRewriteRule[] }
}

export interface DnsFilterList { id: string; name: string; url: string; enabled: boolean }
export interface DnsFilterSettings {
  enabled: boolean
  lists: DnsFilterList[]
  allowDomains: string[]
  autoUpdate?: { enabled?: boolean; days?: number; hour?: number }
}
export interface DnsFilterStatus {
  settings: DnsFilterSettings
  lists: Record<string, { count: number; unsupported: number; unsupportedExamples?: string[]; updatedAt: number; error?: string }>
  pending: boolean
  applied: { enabled: boolean; key: string } | null
  busy: boolean
  connected: boolean
  queryLog?: DnsFilterQueryLog
}
// dnsmasq 查询日志的接入情况:reason 为 user 表示日志去向被用户另行设置,failed 表示加日志后 dnsmasq 起不来
export interface DnsFilterQueryLog { reason?: 'user' | 'failed' | string; syslog?: boolean }
export interface DnsFilterSummary {
  enabled: boolean; connected: boolean; queries: number; blocked: number; averageMs: number | null
  hourly: { hour: number; queries: number; blocked: number; elapsed: number; timed: number }[]
  topDomains: { domain: string; count: number }[]
}
export interface DnsFilterRecord { id: number; at: number; domain: string; qtype: string; source: string; result: string; list: string; elapsed: number | null; via?: string }
export interface DnsFilterPreviewEntry {
  type: string; value: string; rule: string; action: 'allow' | 'block'; important: boolean; conditional: boolean
}
export type DnsFilterPreviewAction = 'all' | DnsFilterPreviewEntry['action']
export interface DnsFilterPreview {
  rows: DnsFilterPreviewEntry[]; count: number; total: number; page: number; pageSize: number
  ruleCount: number; unsupported: number; unsupportedExamples: string[]
  source: 'downloaded' | 'url'; updatedAt: number | null
}
export const fetchDnsFilter = () => requestJson<DnsFilterStatus>('/api/openbox/dns-filter')
export const saveDnsFilter = (settings: DnsFilterSettings) => requestJson('/api/openbox/dns-filter', { method: 'PUT', body: JSON.stringify(settings) })
export const applyDnsFilter = (update = false, listId = '') => requestJson<DnsFilterStatus>('/api/openbox/dns-filter/apply', { method: 'POST', body: JSON.stringify({ update, ...(listId ? { listId } : {}) }) })
export const fetchDnsFilterSummary = () => requestJson<DnsFilterSummary>('/api/openbox/dns-filter/summary')
export const fetchDnsFilterRecords = (search: string, result: string, page: number, pageSize = 20) => requestJson<{ rows: DnsFilterRecord[]; total: number; page: number; pageSize: number }>(`/api/openbox/dns-filter/records?${new URLSearchParams({ search, result, page: String(page), pageSize: String(pageSize) })}`)
export const fetchDnsFilterPreview = (url: string, search: string, page: number, pageSize = 20, action: DnsFilterPreviewAction = 'all') => requestJson<DnsFilterPreview>(`/api/openbox/dns-filter/preview?${new URLSearchParams({ url, search, action, page: String(page), pageSize: String(pageSize) })}`)

// The backend deep-merges patches onto this shape (see server/store/openbox-store.mjs), so a
// profile is always fully populated — no field is ever missing on GET.
// 自动更新计划(面板进程内的定时器)
// channel 是自动更新走的通道
export interface OpenboxUpdatePlans {
  openbox?: { auto?: boolean; hour?: number; days?: number; channel?: 'auto' | 'direct' | 'mirror' }
}

// 定时自动重启计划（v0.1.519）
export interface OpenboxAutoRestartPlan {
  enabled: boolean
  hour: number
  days: number
}

// 「共享网络」里的一台服务器:本机开的一个入站(server/engine/servers.mjs)
// mixed:SOCKS5 + HTTP 共用一个端口,只给局域网用(server/engine/servers.mjs)
export type OpenboxServerProtocol = 'shadowsocks' | 'vless' | 'tuic' | 'hysteria2' | 'mixed'
export interface OpenboxServer {
  id: string
  enabled: boolean
  name: string
  protocol: OpenboxServerProtocol
  port: number
  // 客户端连接用的域名 / IP,只用来生成节点分享链接;默认取当前打开面板的主机名
  address?: string
  // 指定出口:从这个共享入口进来的连接都走它(节点 / 节点组 / 直连等);不填就按现有分流规则
  outbound?: string
  password?: string
  // 档案接口不再返回明文密码:hasPassword/passwordMask 表示已保存但脱敏;写回时带占位表示保持原值
  hasPassword?: boolean
  passwordMask?: string
  clearPassword?: boolean
  method?: string
  uuid?: string
  // 仅 VLESS:是否套自签 TLS
  tls?: boolean
  // 仅 Hysteria2:salamander 混淆密码
  obfs?: string
  hasObfs?: boolean
  obfsMask?: string
  clearObfs?: boolean
  // 仅 mixed:可选的认证用户名(和 password 成对)
  username?: string
  // 530:是否出现在「客户端 · 节点分流」的 App 码列表里;缺省(老档案)= 共享
  shareToClient?: boolean
}

// 「终端分流」里的一条规则:这些来源 IP / 网段的全部流量走 outbound(server/engine/client-routes.mjs)
export interface OpenboxClientRoute {
  id: string
  enabled: boolean
  name: string
  sources: string[]
  // 出站名:内置直连 / 拒绝、节点组、站点集;不进内核(bypass)时可以为空
  outbound: string
  // 不进内核:按 MAC 在入口就放行(sing-box 1.14 的 exclude_mac_address,需要 auto_redirect),像 OpenClash 的黑名单
  bypass?: boolean
  macs?: string[]
  // 按什么认终端:ip(sources)或 mac(macs);老档案没有这个字段
  match?: 'ip' | 'mac'
  // 只让这些终端进内核(白名单):不指定出口,只决定谁进内核
  admit?: boolean
  // 自定义 DNS:这些终端的 DNS 查询用这台服务器;没有就沿用默认(需开启 DNS 接管)
  dns?: { url: string; bootstrap?: string }
}

// 链式代理:一个节点不直接拨号,而是经另一个节点 / 节点组去连(内核里的 detour),见 server/engine/chain-proxy.mjs。
// 名字也是内核里的出站名,和节点、节点组、站点集同一个命名空间
export interface OpenboxChainProxy {
  id: string
  enabled: boolean
  name: string
  // 节点本体:一条分享链接,或一小段 Clash / sing-box 节点配置
  link: string
  // 上游:某个节点或节点组的名字
  upstream: string
  // 自定义 DNS:终端直选这个节点时,DNS 查询用这台服务器(终端 DNS 优先);没有就沿用默认
  dns?: { url: string; bootstrap?: string }
  // 保存时服务端按 link 解析出来的摘要,只读(界面列表显示用)
  node?: { type: string; server: string; port: number }
}

// 节点端口的一条:把某个节点单独暴露成一个本地端口,流量直连该节点、绕过所有分流。
// tag 是节点名(内核出站名,全局唯一);port 一旦分配就持久保存,不随列表顺序重算。
export interface OpenboxNodePortEntry {
  tag: string
  port: number
  enabled: boolean
}

// 节点端口(档案 nodePorts)。与「共享网络」不同:共享网络走完整分流策略,这里绑定具体节点。
export interface OpenboxNodePorts {
  enabled: boolean
  // 监听地址。127.0.0.1 只本机;0.0.0.0 局域网可访问,此时认证必填
  listen: string
  type: 'mixed' | 'socks' | 'http'
  udp: boolean
  // mihomo 的 listener 没有按来源 IP 限制的字段,开放到局域网必须靠认证
  users?: { username: string; password: string }[]
  entries: OpenboxNodePortEntry[]
}

export interface OpenboxProfile {
  updates?: OpenboxUpdatePlans
  autoRestart?: OpenboxAutoRestartPlan
  // 节点端口
  nodePorts?: OpenboxNodePorts
  servers?: OpenboxServer[]
  clientRoutes?: OpenboxClientRoute[]
  chainProxies?: OpenboxChainProxy[]
  // 订阅链接和节点服务器的地址一律直连(默认开)
  directForNodes?: boolean
  // 直连不进内核(默认开):入口旁路 / 默认放行 / 直连应答放行整套开关;关掉后所有流量进内核,连接页和统计才看得到直连流量
  directBypass?: boolean
  // 屏蔽 QUIC(默认开):走代理线路的 UDP 443 拒绝,浏览器退回 TCP;直连的站点不受影响
  rejectQuic?: boolean
  // 进内核前放行的端口,写法「21114-21119, 2233」,空 = 不放行。黑名单、白名单各存一份,只有 bypassPortsMode 选中的那份生效
  bypassPorts?: string
  bypassPortsWhitelist?: string
  bypassPortsMode?: 'blacklist' | 'whitelist'
  // Mihomo 额外嗅探 TLS 的端口,写法同 bypassPorts(「8443, 9443-9450」),默认只嗅探 TCP 443;只在内核是 Mihomo 时生效
  mihomoTlsSniffPorts?: string
  region: string
  ipv6: boolean
  // IPv6 开着时走代理的目标怎么处理:node 交给节点(默认)/ ipv4 降为 IPv4(走代理的域名不给 AAAA,裸 v6 明确拒绝)
  ipv6Proxy?: 'node' | 'ipv4' | 'bypass'
  // tun 参数(server/engine/tun-options.mjs):stack 默认 mixed;mtu / tcpMss 为 0 = 内核默认 / 不钳制
  tun?: { autoRedirect?: boolean; stack?: 'mixed' | 'gvisor' | 'system'; mtu?: number; tcpMss?: number }
  dns: OpenboxProfileDns
  routing: OpenboxProfileRouting
  // 测速地址:testUrl 给自动择优组和面板延迟测试用;directTestUrl 只给内置直连用
  testUrl?: string
  directTestUrl?: string
  // 全局的「可接受状态码」:测速回的状态码在这里面才算通,如 200-399 或 204(用 / 连接多段);空 / * = 不限
  testExpectedStatus?: string
  // 每日流量这些分析数据留多久(月,1~36)
  traffic?: { keepMonths?: number }
  // 带宽测试的统一参数:周期(小时,1~720)、周期的显示单位、单次下载流量上限(MB,1~1024)
  bandwidth?: OpenboxBandwidthSettings
  // 节点评分权重(百分点,三项合计 100,可以为 0);没设置时是 40 / 30 / 30
  nodeScoreWeights?: OpenboxNodeScoreWeights
  // 目标分流解锁定时复测(对齐上游 v0.1.514):intervalDays 1/3/7,startHour 0..23
  unlockSchedule?: { intervalDays: number; startHour: number }
  // 客户端直连 DNS 使用当前网络(默认开):关掉后导给 App 的分组 DNS 换成这里配置的直连上游
  clientSystemDns?: boolean
  // 530:导给 App 的客户端 FakeIP 网段;空 = 根据内核选 198.18.0.0/16 或 198.19.0.0/16
  clientFakeIpRange?: string
  // 仅 GET/保存响应带的 routing 并发版本(不落盘):保存 routing 时回传 expectedRevision
  routingRevision?: string
  rulesetDir?: string
}

export interface OpenboxProfileDefaults {
  region: string
  dns: OpenboxProfileDns
  routing: OpenboxProfileRouting
}

// Mirrors server/engine/rename.mjs / dictionaries.mjs — see
// src/components/subscription/rename-defaults.ts for why this shape has no persistence endpoint
// of its own and how the editor round-trips it.
export interface OpenboxRenameRegionEntry {
  code: string
  name: string
  keywords: string[]
}

export interface OpenboxRenameFeatureEntry {
  label: string
  keywords: string[]
}

export interface OpenboxRenameOptions {
  // 重命名总开关:关掉后节点保留机场原始名字(手工改名、订阅名前缀照常),地区仍识别用于国旗和节点组;默认开
  enabled?: boolean
  regionDict?: OpenboxRenameRegionEntry[]
  // 特征关键词扁平表:命中哪个词就把那个词本身(转大写)写进节点名。
  featureKeywords?: string[]
  // 过滤关键词:原始节点名命中任一词就整条不导入(机场的公告/广告条目)。
  excludeKeywords?: string[]
  // 逐条手工改名:原名 -> 用户指定的名字。改过名的节点不参与序号编号。
  overrides?: Record<string, string>
  // 逐条禁用:按原名记录,不导入也不占序号。与 excludeKeywords 分开——一个是规则,
  // 一个是手动例外。
  disabled?: string[]
  // 用订阅名做节点名前缀(「破晓 | 香港-01」)。存开关而不是前缀文本:存文本的话,
  // 改了订阅名前缀还留着旧名字。
  usePrefix?: boolean
  // 旧档案里的两层结构,只为兼容读取而保留(见 server/engine/rename.mjs 的 toFeatureKeywords)
  featureDict?: OpenboxRenameFeatureEntry[]
  template?: string
  unknownLabel?: string
  seqPad?: number
}

// 订阅的定期更新计划:每隔 days 天、hour 点重新拉一次(服务端定时任务来做)
export interface OpenboxSubscriptionAutoUpdate {
  enabled: boolean
  days: number
  hour: number
  // 'hours' = 每隔 N 小时更新一次(用 hours);没有这个字段 = 按天、按钟点更新(用 days / hour)
  mode?: string
  hours?: number
}

// url 是 https:// 的 DoH 地址;地址里是域名时 bootstrap 必填(用来解析这个域名的 DNS,IP)
export interface OpenboxSubscriptionNodeDns { url: string; bootstrap?: string }

// 机场在订阅响应头(subscription-userinfo)里给的流量用量 / 到期时间;字段都可能缺(null)
export interface OpenboxSubscriptionUsage {
  upload: number | null
  download: number | null
  total: number | null
  expire: number | null
}

// 「登录」来源:Xboard / V2Board 账号登录后服务端记下的账号信息(密码不回传)
export interface OpenboxSubscriptionAccount {
  id: string
  url: string
  userAgent?: string
  username: string
  planName?: string | null
  // 流量重置日期(秒级时间戳)/ 距下次重置的天数;都没有时看 resetKnown:true = 确定没有重置
  resetAt?: number | null
  resetDays?: number | null
  resetKnown?: boolean
  expiryKnown?: boolean
  // 登录密码已经在服务端加密存下来了(定期更新要用它自动登录),只有登录来源才可能为 true。
  hasSavedPassword?: boolean
  // 530:已保存密码真实位数(列表响应带),用来显示同长度的密文占位
  savedPasswordLength?: number
}

export interface OpenboxSubscriptionUrlEntry {
  url: string
  enabled: boolean
}

export interface OpenboxSubscription {
  id: string
  name: string
  url: string
  // 启用带宽定期检查:路由器按统一周期给本订阅的有效节点测下载带宽;没有这个字段 = 关
  bandwidthCheck?: boolean
  // 停用(false)的订阅节点不进内核,重启内核生效;没有这个字段 = 启用
  enabled?: boolean
  autoUpdate?: OpenboxSubscriptionAutoUpdate | null
  // 全部订阅地址(可以有多个,节点合在一起);url 是其中第一条,老记录只有 url。
  // 有 urlEntries 时 url / urls 只剩启用的那些
  urls?: string[]
  // 带「启用 / 停用」的链接列表;停用的链接留在列表里,但不拉取、也不进直连
  urlEntries?: OpenboxSubscriptionUrlEntry[]
  // 官网直连 / 订阅链接直连 / 节点直连:关了就不把这条订阅的官网地址 / 链接主机 / 节点服务器地址
  // 加进直连;没有这个字段 = 开。官网直连是上游 v0.1.509 的开关,只有登录来源才有官网地址。
  directWebsite?: boolean
  directSubscription?: boolean
  directNodes?: boolean
  // 关闭官网直连或订阅链接直连时必填的代理出口(节点 / 节点组名)
  proxyOutbound?: string
  // 「节点」模式(粘贴保存)的订阅没有 url,内容存在这里
  content?: string
  format: string
  nodeCount: number
  renameOptions?: OpenboxRenameOptions
  // 这份订阅的节点域名专用解析(DoH);没配就是没有这个字段
  nodeDns?: OpenboxSubscriptionNodeDns | null
  // nodeDns 是用户手填的(上游 511 响应字段 nodeDnsManual);true = 手填,false / 没有 = 预览时
  // 按订阅原文 dns 段自动填的,下次预览可被检测值覆盖
  nodeDnsManual?: boolean
  createdAt: number
  updatedAt: number
  usage?: OpenboxSubscriptionUsage | null
  // v0.1.499: 本订阅有多少节点还没进已部署的内核配置(“订阅节点尚未同步到内核”提示用);没有这个字段 = 0
  kernelStale?: number
  // 拉取订阅时用的 User-Agent;没配 = 默认
  userAgent?: string
  // 「登录」来源的订阅带账号信息
  account?: OpenboxSubscriptionAccount | null
}

export interface OpenboxSubscriptionShare {
  id: string
  name: string
  host: string
  protocol: 'http' | 'https' | ''
  enabled: boolean
  token: string
  subscriptionIds: string[]
  createdAt: number
  updatedAt: number
}

export interface OpenboxNodeSummary {
  tag: string
  originalTag: string
  type: string
  server: string
  // 节点的国家代码(ISO 3166-1 alpha-2),上游预览的 nodes[] 也带这一项
  regionCode?: string
  // 机场给的节点倍率(登录来源才有)
  rate?: number | null
}

export interface OpenboxRenamePreviewEntry {
  originalTag: string
  newTag: string
  // 命中的地区所绑定的国家代码(ISO 3166-1 alpha-2),没命中任何地区时为空。
  // 界面按它显示国旗——不从名字反推,名字可能被手工改过、也可能带订阅名前缀。
  regionCode?: string
}

export interface OpenboxNodeGroup {
  name: string
  type: string
  nodeTags: string[]
}

// 订阅里没能导入的条目:reason 说明为什么(类型不认识 / 插件内核没有 / 字段不合法),detail 是插件名或报错原文
export interface OpenboxSkippedNode {
  name: string
  type: string
  reason?: 'unsupported-type' | 'unsupported-plugin' | 'unsupported-transport' | 'invalid'
  detail?: string
}
export interface OpenboxSubscriptionPreview {
  format: string
  nodes: OpenboxNodeSummary[]
  skipped: OpenboxSkippedNode[]
  // 被过滤关键词剔除的条目
  excluded?: Array<{ name: string }>
  // 被逐条禁用的条目
  disabled?: Array<{ name: string }>
  preview: OpenboxRenamePreviewEntry[]
  groups: OpenboxNodeGroup[]
  // 登录来源的预览会带上账号信息和用量
  account?: OpenboxSubscriptionAccount
  usage?: OpenboxSubscriptionUsage | null
  // 订阅原文 dns 段里读到的、可用来解析节点域名的地址(上游 detectedNodeDns);
  // 面板据此预填「订阅 DNS 解析」。原文没有 dns 段(链接订阅)时没有这个字段
  detectedNodeDns?: OpenboxSubscriptionNodeDns | null
  // 512:预览快照凭证,保存 / 再次预览同来源同设置时带回,后端不再重复拉取一次性订阅
  previewToken?: string
  // 登录来源降级刷新等提示;有 warning/degraded 时预览 token 不参与复用
  warning?: string
  degraded?: boolean
}

// 登录成功的结果:除了预览本身,还有后续预览 / 保存用的 loginId
export interface OpenboxSubscriptionLoginResult extends OpenboxSubscriptionPreview {
  loginId: string
  account: OpenboxSubscriptionAccount
}

export interface OpenboxSubscriptionSaveResult {
  id: string
  name: string
  nodeCount: number
  skipped: OpenboxSkippedNode[]
  // 节点池变没变:变了面板提示"重启内核生效"(订阅的动作从不自动重启内核)
  changed?: boolean
  // 节点变了后的在线应用结果:ok 是这次在线更新是否成功,changed 是换掉的条目数;待重启看 pendingRestart.pending。
  // 节点没变时不带;skipped 是「连核心里都还没有这份配置」:not-running / not-deployed,这时只说「已保存」;
  // message 是热更新本身失败的原因(上游 v0.1.509 的 applied)。
  applied?: {
    ok?: boolean
    changed?: number
    skipped?: string
    reason?: string
    message?: string
    pendingRestart?: { pending: boolean; reasons?: string[]; details?: string[] }
  }
  // 降级说明:登录来源的定期更新先自动登录、登录失败时退回用原链接刷新,这时带着失败原因。
  // 有它就按「降级」提示(文案 subscriptionRefreshDegraded),不再说「刷新成功」
  warning?: string
}

export interface OpenboxDeployResult {
  ok: boolean
  stage: 'running' | 'conflict' | 'validate' | 'start' | 'verify' | 'error'
  message: string
  badTags: string[]
}

// GET /deploy/state persists across reloads (store/openbox-store.mjs's DEFAULT_DEPLOY_STATE),
// so 'idle' (never deployed) is a real value here even though a live deployNow() call itself
// never returns it.
export interface OpenboxDeployState {
  stage: OpenboxDeployResult['stage'] | 'idle'
  message: string
  at: number
  badTags: string[]
}

// Mirrors server/api/profile.mjs's RULESET_TAG_PATTERN — used client-side purely so the UI can
// reject obviously-bad input before it round-trips to the server; the server's own check is
// still the actual authority (see validateProfilePatch).
export const RULESET_TAG_PATTERN = /^[A-Za-z0-9._!@-]+$/

// config/preview is raw sing-box config JSON straight out of buildConfig — only the shape this
// UI actually reads (outbounds) is typed; everything else passes through untouched.
export interface OpenboxConfigOutbound {
  type: string
  tag: string
  outbounds?: string[]
}

export interface OpenboxConfigPreview {
  outbounds?: OpenboxConfigOutbound[]
  [key: string]: unknown
}


// Error bodies aren't consistent across these routes — profile.mjs/subscriptions.mjs answer
// with {error}, deploy.mjs/service.mjs/penetration.mjs answer with {message} — so both are
// checked here (error takes priority since it was the original convention) rather than picking
// one and silently losing the server's actual reason on routes that use the other key.
const extractErrorMessage = (data: unknown): string => {
  if (!data || typeof data !== 'object') return ''
  if ('error' in data && data.error) return String(data.error)
  if ('message' in data && data.message) return String(data.message)
  return ''
}

// Backend routes always answer with a JSON body (success or error) — this normalizes the
// "throw with the server's own message" path so callers can show something meaningful instead
// of a bare HTTP status.
const requestJson = async <T>(input: string, init?: RequestInit): Promise<T> => {
  const response = await fetchServerApi(input, {
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
      ...init?.headers,
    },
    ...init,
  })

  const data = await response.json().catch(() => null)

  if (!response.ok) {
    throw Object.assign(new Error(extractErrorMessage(data) || `request failed: ${response.status}`), {
      status: response.status,
      code: data && typeof data === 'object' && 'code' in data ? (data as { code?: string }).code : undefined,
    })
  }

  // 511:档案 / 分组 / 订阅 / DNS 过滤 / 备份 / 规则集写入成功后广播设置已保存事件(节点评分卡等监听刷新)
  if (
    init?.method &&
    init.method !== 'GET' &&
    typeof window !== 'undefined' &&
    /^\/api\/openbox\/(profile|groups|subscriptions|dns-filter|backup|rulesets)(\/|\?|$)/.test(input)
  ) {
    window.dispatchEvent(new Event('openbox:settings-saved'))
  }

  return data as T
}

// 订阅导入的进度(与后端 ndjson 的 progress 行同形)。stage 决定文案,completed/total 算百分比。
export interface SubscriptionProgress {
  stage: 'login' | 'bridge' | 'fetching' | 'parsing' | 'vetting' | 'saving' | 'applying' | (string & {})
  host?: string
  method?: string
  total?: number
  completed?: number
  failed?: number
  nodes?: number
}

export type OnSubscriptionProgress = (progress: SubscriptionProgress) => void

interface StreamOptions {
  signal?: AbortSignal
  onProgress?: OnSubscriptionProgress
}

// 订阅的预览 / 登录 / 保存 / 修改走这条:服务端会逐行推进度,最后一行是 result。
// 服务端没按流回(老后端、代理缓冲掉了 content-type)就退回普通 JSON,与上游的回落一致。
const requestNdjson = async <T>(input: string, init: RequestInit, opts?: StreamOptions): Promise<T> => {
  const response = await fetchServerApi(input, {
    ...init,
    signal: opts?.signal,
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/x-ndjson',
      ...init.headers,
    },
  })

  const isStream =
    (response.headers.get('content-type') ?? '').toLowerCase().includes('application/x-ndjson') &&
    response.body !== null

  if (!isStream) {
    const data = await response.json().catch(() => null)
    if (!response.ok) {
      throw Object.assign(new Error(extractErrorMessage(data) || `request failed: ${response.status}`), {
        status: response.status,
      })
    }
    return data as T
  }

  const reader = response.body!.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let result: T | undefined

  const handle = (line: string) => {
    const text = line.trim()
    if (!text) return
    const chunk = JSON.parse(text) as { progress?: SubscriptionProgress; result?: T; error?: string; status?: number }
    if (chunk.progress !== undefined) {
      opts?.onProgress?.(chunk.progress)
      return
    }
    if (typeof chunk.error === 'string' && chunk.error) {
      throw Object.assign(new Error(chunk.error), { status: typeof chunk.status === 'number' ? chunk.status : 400 })
    }
    if ('result' in chunk) result = chunk.result
  }

  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) {
        buffer += decoder.decode()
        break
      }
      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() ?? ''
      lines.forEach(handle)
    }
    handle(buffer)
  } finally {
    reader.releaseLock()
  }

  if (result === undefined) throw new Error('订阅流结束但没有结果')
  return result
}

// 同一时刻多个组件(概览 / 节点评分卡 / 代理元数据)都要档案时共用一次在途请求;
// 与 511 的档案缓存同效,请求结束后不保留缓存,后续保存或翻页仍取最新档案。
let profileInflight: Promise<OpenboxProfile> | null = null
export const fetchProfile = (): Promise<OpenboxProfile> => {
  if (profileInflight) return profileInflight
  const pending: Promise<OpenboxProfile> = requestJson<{ profile: OpenboxProfile; routingRevision?: string }>('/api/openbox/profile')
    .then((data) => {
      // 530:routingRevision 在响应顶层，前端复制进 profile 供保存时回传 expectedRevision。
      if (data.routingRevision) data.profile.routingRevision = data.routingRevision
      setDnsRewriteRules(data.profile.dns?.rewrite)
      return data.profile
    })
    .finally(() => {
      if (profileInflight === pending) profileInflight = null
    })
  profileInflight = pending
  return pending
}

// 「DNS 重写」的两条默认项(恢复默认用)
export const fetchDnsRewriteDefaults = async (): Promise<OpenboxDnsRewriteRule[]> => {
  const data = await requestJson<{ dnsRewriteDefaults?: OpenboxDnsRewriteRule[] }>('/api/openbox/profile/defaults?region=cn')
  return data.dnsRewriteDefaults ?? []
}

export const fetchProfileDefaults = async (region: string): Promise<OpenboxProfileDefaults> => {
  const data = await requestJson<{ defaults: OpenboxProfileDefaults }>(
    `/api/openbox/profile/defaults?region=${encodeURIComponent(region)}`,
  )
  return data.defaults
}

export interface OpenboxProfileApplied {
  ok?: boolean
  changed?: number
  skipped?: string
  message?: string
  reason?: string
  pendingRestart?: { pending: boolean; reasons?: string[]; details?: string[] }
}
export interface OpenboxProfileSaveResult {
  profile: OpenboxProfile
  routingRevision?: string
  applied?: OpenboxProfileApplied
}
// 保存档案并带回 applied(511 的指定域名 DNS 等卡片按 applied.pendingRestart 决定提示)
export const saveProfileWithResult = async (patch: Record<string, unknown>): Promise<OpenboxProfileSaveResult> => {
  const result = await requestJson<OpenboxProfileSaveResult>('/api/openbox/profile', {
    method: 'PUT',
    body: JSON.stringify(patch),
  })
  if (result.routingRevision) result.profile.routingRevision = result.routingRevision
  setDnsRewriteRules(result.profile?.dns?.rewrite)
  return result
}
export const saveProfile = async (patch: Record<string, unknown>): Promise<OpenboxProfile> => {
  return (await saveProfileWithResult(patch)).profile
}

export const fetchSubscriptions = async (): Promise<OpenboxSubscription[]> => {
  const data = await requestJson<{ subscriptions: OpenboxSubscription[] }>('/api/openbox/subscriptions')
  return data.subscriptions
}

// 订阅页的长轮询:带上上次拿到的 revision,服务端在订阅 / 节点变了(或挂满约 20 秒)时才返回。
// revision 随订阅列表任何变化而变;nodesRevision 只随节点变(变了才需要重拉节点和服务状态)。
export interface OpenboxSubscriptionUpdates {
  revision: string
  nodesRevision: string
}

export const fetchSubscriptionUpdates = (since: string, signal?: AbortSignal) =>
  requestJson<OpenboxSubscriptionUpdates>(`/api/openbox/subscriptions/updates?${new URLSearchParams({ since })}`, {
    signal,
  })

export const fetchSubscriptionShares = async (): Promise<OpenboxSubscriptionShare[]> => {
  const data = await requestJson<{ shares: OpenboxSubscriptionShare[] }>('/api/openbox/subscription-shares')
  return Array.isArray(data.shares) ? data.shares : []
}

export const createSubscriptionShare = async (payload: { name: string; host: string; protocol: 'http' | 'https'; subscriptionIds: string[]; token?: string }): Promise<OpenboxSubscriptionShare> => {
  const data = await requestJson<{ share: OpenboxSubscriptionShare }>('/api/openbox/subscription-shares', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
  return data.share
}

export const updateSubscriptionShare = async (id: string, payload: { name: string; host: string; protocol: 'http' | 'https'; subscriptionIds: string[]; enabled?: boolean; regenerate?: boolean }): Promise<OpenboxSubscriptionShare> => {
  const data = await requestJson<{ share: OpenboxSubscriptionShare }>(`/api/openbox/subscription-shares/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  })
  return data.share
}

export const regenerateSubscriptionShare = async (id: string): Promise<OpenboxSubscriptionShare> => {
  const data = await requestJson<{ share: OpenboxSubscriptionShare }>(`/api/openbox/subscription-shares/${encodeURIComponent(id)}/regenerate`, { method: 'POST' })
  return data.share
}

export const deleteSubscriptionShare = async (id: string): Promise<void> => {
  await requestJson(`/api/openbox/subscription-shares/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

// Preview never persists — safe to call on every debounced keystroke. Accepts either a `url`
// (server fetches it, SSRF-guarded) or raw pasted `content` (content wins if both are set, per
// server/api/subscriptions.mjs's resolveNodes).
export const previewSubscription = async (payload: {
  url?: string
  urls?: string[]
  urlEntries?: OpenboxSubscriptionUrlEntry[]
  directSubscription?: boolean
  directWebsite?: boolean
  proxyOutbound?: string
  content?: string
  userAgent?: string
  loginId?: string
  // 只在 renameOptions.usePrefix 打开时有意义:服务端拿它当节点名前缀。
  name?: string
  renameOptions?: OpenboxRenameOptions
  // 512:同来源同设置的预览快照凭证,带上可避免再次拉取订阅
  previewToken?: string
}, opts?: StreamOptions): Promise<OpenboxSubscriptionPreview> => {
  return requestNdjson<OpenboxSubscriptionPreview>(
    '/api/openbox/subscriptions/preview',
    { method: 'POST', body: JSON.stringify(payload) },
    opts,
  )
}

// url 与 content 二选一(见 server/api/subscriptions.mjs 的 normalizeSource):
// content 走的是「节点」模式——手上只有一堆分享链接、没有订阅地址时直接粘贴保存,
// 服务端会把内容一并存下来,以便日后改重命名规则时重新解析。
// 账号登录:成功后服务端存账号,回 loginId;之后预览 / 保存 / 测速只带 loginId。
export const loginSubscription = async (payload: {
  url: string
  userAgent?: string
  username: string
  password: string
  // 登录拿到的订阅链接主机要不要加进直连;服务端存账号时一并记住(上游 CS 的入参)
  directSubscription?: boolean
  // 官网直连(上游 v0.1.509 的登录入参);同样只是带给服务端,登录本身不受影响
  directWebsite?: boolean
  // 关闭官网直连或订阅链接直连时面板登录 / 拉订阅使用的代理出口
  proxyOutbound?: string
  name?: string
  renameOptions?: OpenboxRenameOptions
}, opts?: StreamOptions): Promise<OpenboxSubscriptionLoginResult> => {
  return requestNdjson<OpenboxSubscriptionLoginResult>(
    '/api/openbox/subscriptions/login',
    { method: 'POST', body: JSON.stringify(payload) },
    opts,
  )
}

// 530:查看订阅已保存登录密码。编辑弹窗带了 loginId 时用它对应的会话。
export const revealSubscriptionPassword = (id: string, loginId?: string) =>
  requestJson<{ password: string }>(`/api/openbox/subscriptions/${encodeURIComponent(id)}/reveal`, {
    method: 'POST',
    body: JSON.stringify(loginId ? { loginId } : {}),
  })

export const createSubscription = async (payload: {
  url?: string
  urls?: string[]
  urlEntries?: OpenboxSubscriptionUrlEntry[]
  directWebsite?: boolean
  directSubscription?: boolean
  directNodes?: boolean
  proxyOutbound?: string
  content?: string
  userAgent?: string
  loginId?: string
  name: string
  renameOptions?: OpenboxRenameOptions
  autoUpdate?: OpenboxSubscriptionAutoUpdate
  nodeDns?: OpenboxSubscriptionNodeDns | null
  // true = 这个 nodeDns 是预览时自动填的(上游 nodeDnsAuto);不传 = 用户手填
  nodeDnsAuto?: boolean
  // 512:预览快照凭证;后端命中时不再拉取订阅
  previewToken?: string
}, opts?: StreamOptions): Promise<OpenboxSubscriptionSaveResult> => {
  return requestNdjson<OpenboxSubscriptionSaveResult>(
    '/api/openbox/subscriptions',
    { method: 'POST', body: JSON.stringify(payload) },
    opts,
  )
}

// Edits an existing subscription. Only the fields you pass are changed; omitted fields keep
// their stored value. The server skips re-fetching when neither url nor renameOptions changed,
// so a plain rename works even while the provider is unreachable (see subscriptions.mjs PATCH).
export const updateSubscription = async (
  id: string,
  payload: { name?: string; url?: string; urls?: string[]; urlEntries?: OpenboxSubscriptionUrlEntry[]; directWebsite?: boolean; directSubscription?: boolean; directNodes?: boolean; proxyOutbound?: string; content?: string; userAgent?: string; loginId?: string; renameOptions?: OpenboxRenameOptions; autoUpdate?: OpenboxSubscriptionAutoUpdate; nodeDns?: OpenboxSubscriptionNodeDns | null; nodeDnsAuto?: boolean; enabled?: boolean; previewToken?: string },
  opts?: StreamOptions,
): Promise<OpenboxSubscriptionSaveResult> => {
  return requestNdjson(
    `/api/openbox/subscriptions/${encodeURIComponent(id)}`,
    { method: 'PATCH', body: JSON.stringify(payload) },
    opts,
  )
}

export interface OpenboxLatencyResult {
  ok: boolean
  ms?: number
  error?: string
  // 没测成时的原因,如 invalid(生成不出这个节点的出站)、not-found(是组,或已不在订阅里)、timeout、refused
  reason?: string
}

// 服务端用 `sing-box tools fetch` 按节点的完整配置真的拨一次号并发一次 HTTPS 请求,
// 测的是端到端可用性与延迟(密码错、协议不支持、服务器没监听都会如实失败)。
// 传 url/content 让服务端自己重新解析,而不是把含密码的节点配置送到浏览器再送回来。
export const testNodeLatency = async (payload: {
  url?: string
  urls?: string[]
  urlEntries?: OpenboxSubscriptionUrlEntry[]
  directSubscription?: boolean
  directWebsite?: boolean
  proxyOutbound?: string
  content?: string
  userAgent?: string
  loginId?: string
  name?: string
  renameOptions?: OpenboxRenameOptions
  nodeDns?: OpenboxSubscriptionNodeDns | null
  tags: string[]
  occurrences?: number[]
  testUrl?: string
  timeoutMs?: number
}): Promise<OpenboxLatencyResult[]> => {
  const data = await requestJson<{ results: OpenboxLatencyResult[] }>('/api/openbox/nodes/latency', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
  return data.results
}

export interface OpenboxNodeShare {
  // 分享链接里用的节点名(服务端按 newTag / 规则算出)
  name: string
  link: string
}

// 订阅预览里单个节点的分享链接。和测速一样把来源和原名交给服务端:含密码的节点配置不经浏览器往返。
// occurrence:订阅里有重名节点时,是同名里的第几个(从 0 数);newTag 是面板里正显示的名字,空 = 用规则算出来的。
export const shareSubscriptionNode = (payload: {
  url?: string
  urls?: string[]
  urlEntries?: OpenboxSubscriptionUrlEntry[]
  directSubscription?: boolean
  directWebsite?: boolean
  proxyOutbound?: string
  content?: string
  userAgent?: string
  loginId?: string
  name?: string
  renameOptions?: OpenboxRenameOptions
  nodeDns?: OpenboxSubscriptionNodeDns | null
  originalTag: string
  occurrence?: number
  newTag?: string
}) =>
  requestJson<OpenboxNodeShare>('/api/openbox/subscriptions/node-share', {
    method: 'POST',
    body: JSON.stringify(payload),
  })

// 用户自定义节点组(策略组)。内核只有 urltest / selector 两种——Clash 的 fallback 在 sing-box 里
// 不存在(实测 1.13.14 报 unknown outbound type)。failover(故障转移)是应用层类型:内核里落成
// 一个 selector(父组)+ 每个多节点页签一个私有 urltest 子组,主备切换由面板服务端后台做。
export type OpenboxGroupType = 'urltest' | 'selector' | 'failover' | 'loadbalance'

// 故障转移的主备页签:顺序即优先级(第一个主用,后面依次备用),id 稳定(拖拽、保存、运行状态都按它认),
// name 可选(不决定主备顺序),members 只放真实节点名
export interface OpenboxFailoverLane {
  id: string
  name: string
  // 页签图标(和分组图标同一套短码);空 = 继承分组的图标
  icon?: string
  // 手动选择:多节点页签不按测速自动择优,在代理页点选节点(不稳时不会来回跳);不写 = 自动优选
  manual?: boolean
  members: string[]
  // 动态页签(对齐上游 526):按关键词从当前节点里现挑;不写 mode = 静态
  mode?: OpenboxGroupMode
  keywords?: string[]
  keywordMode?: OpenboxKeywordMode
  excludeKeywords?: string[]
  excludeKeywordMode?: OpenboxKeywordMode
  subscriptionIds?: string[]
  subscriptionId?: string
}
export interface OpenboxFailoverSettings {
  // 单次节点端到端探测的等待上限
  timeoutMs: number
  // 当前页签连续几轮确认没有可用节点才转移
  failureThreshold: number
  // 主用恢复后切回
  restorePrimary: boolean
  // 主用持续通过检查多久才切回
  recoveryHoldMs: number
}

// 名字不用 OpenboxNodeGroup:那个已经被"按地区自动切分的组"占了(见上方,形状是
// { name, type, nodeTags }),两者是不同的东西,重名会让人以为可以互换。
// 成员怎么来:static 手工挑(members),dynamic 按关键词现算(keywords)。
// 动态组的意义是"以后加的订阅也自动进来"——成员在生成配置时按当前节点算。
export type OpenboxGroupMode = 'static' | 'dynamic'
// dynamic 用:多个关键词怎么组合。or = 命中任一个就进组(默认);and = 必须同时命中全部
export type OpenboxKeywordMode = 'or' | 'and'

export interface OpenboxUserGroup {
  id: string
  name: string
  type: OpenboxGroupType
  mode: OpenboxGroupMode
  // 内置出站:直连(direct)/拒绝(block)。和节点组同在「节点管理」列表里,可改名、换图标、
  // 排序、停用,但删不掉。只由固定 id 决定,服务端不信任传上去的值。
  kind?: 'direct' | 'block'
  // 停用 = 不写进配置、站点集里选不到。缺省视为启用。
  enabled?: boolean
  // 国家代码(ISO 3166-1 alpha-2),空 = 不显示图标。纯界面用,不进 sing-box 配置。
  icon?: string
  // 图标缩放:整数像素偏移,0 = 不缩放
  iconScale?: number
  // dynamic 用:按关键词命中的节点即成员(or 命中任一个,and 同时命中全部);为空 = 范围内的全部节点
  keywords?: string[]
  // dynamic 用:关键词组合方式,缺省 = or
  keywordMode?: OpenboxKeywordMode
  // dynamic 用:排除关键词(命中的节点移出组)及其组合方式(or 命中任一 / and 命中全部),缺省 = or;
  // 先按 keywords 选、再剔除;只在非空时随组保存(对齐上游 v0.1.472)
  excludeKeywords?: string[]
  excludeKeywordMode?: OpenboxKeywordMode
  // dynamic 用:只在这些订阅(订阅 id,可多选)的节点里按关键词匹配;空 = 全部订阅
  subscriptionIds?: string[]
  // 旧版单选字段,只读兼容:载入时折进 subscriptionIds,保存时不再写
  subscriptionId?: string
  // static 用:手工挑出来的节点名/组名
  members: string[]
  interval?: string
  tolerance?: number
  // urltest 用:多久没流量经过就停止健康检查(内核默认 30 分钟,见 engine/user-groups.mjs)
  idleTimeout?: string
  // urltest / failover 用:这个组自己的测速地址,空 = 用档案里的全局地址
  testUrl?: string
  // urltest / failover 用:这个组自己的可接受状态码(200-399 或 204,多段用 / 连接),空 = 用档案里的全局设置
  expectedStatus?: string
  // urltest / failover / loadbalance 用:启用带宽择优(自动选择时把实测带宽和延迟一起算);selector 没有这项
  bandwidth?: boolean
  // failover 用:主备页签(唯一的成员来源;members 对故障转移没有意义,服务端会清空)
  lanes?: OpenboxFailoverLane[]
  failover?: OpenboxFailoverSettings
}

// 故障转移组的运行状态(服务端 system/failover-manager.mjs 维护)
export type OpenboxFailoverLaneHealth = 'up' | 'down' | 'unknown'
export interface OpenboxFailoverLaneStatus {
  id: string
  name: string
  index: number
  role: string
  // 派生模式:single = 直接用那个节点;urltest = 内部自动择优子组;empty = 没有有效节点
  mode: 'single' | 'urltest' | 'selector' | 'empty'
  // 手动选择的页签(mode 为 selector):内部子组是 selector,由用户点选
  manual?: boolean
  ref: string | null
  subTag: string | null
  members: string[]
  valid: string[]
  health: OpenboxFailoverLaneHealth
  failStreak: number
  upSince: number | null
  // 多节点页签:内核子组此刻选中的节点,以及它是否被确认可用
  kernelNow: string | null
  confirmed: boolean | null
  // kind / error:失败的类别和原始错误(v0.1.305 起;旧服务端没有)。「状态码 404」就是 kind = 'status' + error = 'unexpected status 404'
  nodes: Record<string, { ok: boolean | null; delay: number | null; at: number; reason: string | null; kind?: string | null; error?: string | null } | null>
}
export interface OpenboxFailoverGroupStatus {
  id: string
  tag: string
  status: 'pending' | 'ok' | 'backup' | 'failing' | 'reject' | 'unknown'
  paused: string
  lastError: string
  rejectTag: string
  currentLaneId: string | null
  currentSince: number | null
  kernelNow: string | null
  lastSwitch: { at: number; from: { laneId: string | null; ref: string }; to: { laneId: string | null; ref: string }; reason: string } | null
  lastRoundAt: number | null
  nextRoundAt: number | null
  // 已应用的页签顺序(稳定 id);用户改了顺序后的「按新顺序重选」待办,办完为 null
  laneOrder?: string[]
  reorder?: { since: number; reason: 'priority-changed' | 'order-unknown'; evaluated: boolean } | null
  inFlight: boolean
  // 正在跑的这一轮:节点测了几个(界面显示「检测中 x / y」);manualRecheck:点了「重新检测」还没做完(v0.1.305 起)
  round?: { startedAt: number; done: number; total: number } | null
  manualRecheck?: boolean
  // 重新检测已受理、还没轮到测(服务端 v0.1.305 起有这个字段;没有就按 status === 'failing' 判断)
  recheckPending?: boolean
  settings: { interval?: string; intervalMs?: number; tolerance?: number; testUrl?: string } & Partial<OpenboxFailoverSettings>
  lanes: OpenboxFailoverLaneStatus[]
}
// 面板全局测速名额此刻的情况(v0.1.305 起):在测 / 排队的数量、上限、最近每秒测完几个、按各组间隔每秒要测几个
export interface OpenboxProbeStats {
  interactive: number
  background: number
  limit: number
  throughputPerSec: number | null
  demandPerSec: number | null
  // v0.1.500: 此刻探测排队积压(毫秒);没有积压或样本过期时后端省略
  backlogMs?: number | null
}
export interface OpenboxFailoverStatus {
  version: string | null
  paused: string
  lastError?: string
  running?: boolean
  probes?: OpenboxProbeStats | null
  groups: OpenboxFailoverGroupStatus[]
}
export const fetchFailoverStatus = async (signal?: AbortSignal): Promise<OpenboxFailoverStatus> =>
  requestJson<OpenboxFailoverStatus>('/api/openbox/failover/status', { signal })
export const refreshFailover = async (): Promise<void> => {
  await requestJson<{ ok: boolean }>('/api/openbox/failover/refresh', { method: 'POST' })
}
// 「重新检测」一个故障转移组:正在跑的那轮作废,马上把这个组的节点全部强制测一遍。组不存在回 404
export const recheckFailover = async (id: string, signal?: AbortSignal): Promise<void> => {
  await requestJson<{ ok: boolean }>('/api/openbox/failover/recheck', {
    method: 'POST',
    signal,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id }),
  })
}

// 带宽择优:所有启用的组共用一套测速参数,设置卡片改的就是档案里的 bandwidth
export interface OpenboxNodeScoreWeights {
  latency: number
  download: number
  jitter: number
}

export interface OpenboxBandwidthSettings {
  // 统一测速周期(小时,1~720);界面按「天」输入时也折成小时存
  intervalHours: number
  // 周期在界面上的显示单位,只影响怎么显示,不影响实际周期
  intervalUnit?: 'hours' | 'days'
  // 单次测试最多下载多少 MB(1~1024)
  maxDownloadMB: number
  // 按「天」测试时每天几点开始(本地时间 0~23,默认 4);按小时测试时不起作用
  startHour?: number
  // 上游 v0.1.493:测速站点预设(cloudflare / apple / cachefly / custom)。
  // 不同站点的带宽样本彼此隔离;custom 时用 customUrl。后端没给就按 cloudflare。
  endpoint?: OpenboxBandwidthEndpoint
  customUrl?: string
}

// 带宽测速站点预设,取值与上游一致
export type OpenboxBandwidthEndpoint = 'cloudflare' | 'apple' | 'cachefly' | 'custom'

// GET /api/openbox/bandwidth:后端测速调度的运行情况
export interface OpenboxBandwidthStatus {
  settings: OpenboxBandwidthSettings
  // 当前要测的有效节点数(已按「节点配置 + DNS + 网络」合并,同一条线路在多个组里只测一次)
  nodes: number
  // 按测速周期估算的每日下载量上限(字节)
  dailyBytes: number
  // v0.1.526:按「每日最坏情况」估算的每日下载量上限(按天周期单节点当日最多尝试 3 次)
  maxDailyBytesWithRetries: number
  // 今日(本地日历日)累计已下载字节 / 测速尝试次数
  todayDownloadedBytes: number
  todayAttemptCount: number
  running: boolean
  lastError: string
  updatedAt: number
  // 每个节点最近的带宽实测(键是节点名);只有所属订阅开了定期检查的节点才有 enabled
  measurements?: Record<string, OpenboxBandwidthMeasurement>
  // 订阅 id → 还有几个节点在排队检测(0 / 没有 = 空闲)
  pendingBySubscription?: Record<string, number>
  // v0.1.498: 测速目标限流时「自动测速暂缓到」的毫秒时间戳;0 / 没有 = 不暂缓
  cooldownUntil?: number
}

export interface OpenboxBandwidthSample {
  at: number
  mbps: number
  failed?: boolean
  // 下载被上限截断,真实带宽不低于这个值(显示成「≥ 数值」)
  lowerBound?: boolean
}

export interface OpenboxBandwidthMeasurement extends OpenboxBandwidthSample {
  enabled?: boolean
  pending?: boolean
  // 上游 v0.1.493:最近一次测速失败还在降权时,测出正数也要按「继续测速可恢复」的说法提示
  downloadFailed?: boolean
  // 手动重测:这次请求排队的时间、测完的时间(后者没有就是还没测完),用来认出「我点的这次」测完了没有
  requestedAt?: number
  completedAt?: number
  // 失败时的原始报错和归类原因(reason 同延时失败原因:timeout / dns / tls …)
  error?: string
  reason?: string
  // 最近的样本,旧的在前
  history?: OpenboxBandwidthSample[]
}

export interface OpenboxBandwidthQueueResult {
  queued: number
  joined?: number
  // 这次排队的时间戳,和测量里的 requestedAt 对上才算「这一次」测完
  requestedAt?: number
  pendingBySubscription: Record<string, number>
}

export const fetchBandwidthStatus = async (): Promise<OpenboxBandwidthStatus> =>
  requestJson<OpenboxBandwidthStatus>('/api/openbox/bandwidth')

// 手动重测整条订阅 / 单个节点的带宽:只是把节点排进队,结果靠轮询 fetchBandwidthStatus 取
export const queueSubscriptionBandwidth = async (id: string): Promise<OpenboxBandwidthQueueResult> =>
  requestJson<OpenboxBandwidthQueueResult>(`/api/openbox/bandwidth/subscriptions/${encodeURIComponent(id)}`, {
    method: 'POST',
  })

export const queueNodeBandwidth = async (name: string): Promise<OpenboxBandwidthQueueResult> =>
  requestJson<OpenboxBandwidthQueueResult>(`/api/openbox/bandwidth/nodes/${encodeURIComponent(name)}`, {
    method: 'POST',
  })

export interface OpenboxGroupsPayload {
  groups: OpenboxUserGroup[]
  // 档案里的统一测速参数,组编辑里的「启用带宽择优」旁边显示周期用
  bandwidth?: OpenboxBandwidthSettings
  types: OpenboxGroupType[]
  // 带订阅名,供成员选择器按订阅筛选;组没有订阅归属,不在这个列表里
  // upstream:链式代理节点的前置上游节点名(没挂前置的节点没有这个字段)
  // chain:链式代理节点;region:识别出的地区名,动态组关键词一并参与匹配
  availableNodes: Array<{
    name: string
    subscription: string
    // 所属订阅的 id(动态组按订阅范围匹配用)
    subscriptionId?: string
    chain?: boolean
    upstream?: string
    region?: string
  }>
  // 订阅列表(id + 名字),动态组的「订阅范围」下拉用
  subscriptions?: Array<{ id: string; name: string }>
  availableGroups: string[]
}

export const fetchNodeGroups = async (): Promise<OpenboxGroupsPayload> =>
  requestJson<OpenboxGroupsPayload>('/api/openbox/groups')

// 规则集「详情」:一个 geosite/geoip 分类里到底有哪些域名/IP。
// 服务端把 .srs 交给内核自己解码(sing-box rule-set decompile),所以看到的就是
// 内核会匹配的那份;本地没有的分类会现下一份。
export interface OpenboxRulesetEntries {
  // 按规则集名查的带 tag,按「规则集链接」预览的带 url
  tag?: string
  url?: string
  total: number
  matched: number
  offset: number
  limit: number
  entries: { type: string; value: string }[]
}

// 「规则集链接」的预览:网址还没保存、没部署时就把它拉回来解析给用户看(server/api/rulesets.mjs)
export const fetchRuleListPreview = async (
  url: string,
  { q = '', offset = 0, limit = 50 }: { q?: string; offset?: number; limit?: number } = {},
): Promise<OpenboxRulesetEntries> => {
  const params = new URLSearchParams({ url, offset: String(offset), limit: String(limit) })
  if (q) params.set('q', q)
  return requestJson<OpenboxRulesetEntries>(`/api/openbox/rulesets/preview?${params.toString()}`)
}

// 导入规则:预览时一次返回规则集解析后的全部域名 / IP,保存站点集后即不再依赖原 URL。
export const importRuleList = async (url: string): Promise<OpenboxRulesetEntries> => {
  const params = new URLSearchParams({ url })
  return requestJson<OpenboxRulesetEntries>(`/api/openbox/rulesets/import?${params.toString()}`)
}

// 规则集链接指向的名单原文(不解析)。「不进 FakeIP」转换弹窗用:原文里的 *.x / +.x /
// time.*.com 解析后会丢掉通配信息,必须拿原文走同一套转换。
export const fetchRuleListRaw = async (url: string): Promise<{ url: string; text: string }> => {
  const params = new URLSearchParams({ url })
  return requestJson<{ url: string; text: string }>(`/api/openbox/rulesets/raw?${params.toString()}`)
}

export const fetchRulesetEntries = async (
  tag: string,
  { q = '', offset = 0, limit = 50 }: { q?: string; offset?: number; limit?: number } = {},
): Promise<OpenboxRulesetEntries> => {
  const params = new URLSearchParams({ tag, offset: String(offset), limit: String(limit) })
  if (q) params.set('q', q)
  return requestJson<OpenboxRulesetEntries>(`/api/openbox/rulesets/entries?${params.toString()}`)
}

// 整份覆盖而不是逐条改:组之间可以互相引用,逐条改会让中间状态出现悬空引用或环。
export const saveNodeGroups = async (
  groups: OpenboxUserGroup[],
): Promise<{
  ok: boolean
  groups: OpenboxUserGroup[]
  dropped: Array<{ name: string; reason: string }>
  // 成员里既不是节点也不是组的名字(生成配置时会被忽略);改名时服务端已把引用迁移过
  dangling?: Array<{ name: string; members: string[] }>
  renamed?: Array<{ from: string; to: string }>
}> =>
  requestJson('/api/openbox/groups', { method: 'PUT', body: JSON.stringify({ groups }) })

// 拖拽排序:传全部订阅 id 的新顺序;服务端把节点池也按这个顺序重排(选择器、内核出站顺序都跟着)
export const reorderSubscriptions = async (ids: string[]): Promise<{ ok: boolean; subscriptions: OpenboxSubscription[]; changed?: boolean }> => {
  return requestJson('/api/openbox/subscriptions/order', { method: 'PUT', body: JSON.stringify({ ids }) })
}

export const deleteSubscription = async (id: string): Promise<{ ok: boolean; changed?: boolean }> => {
  return requestJson(`/api/openbox/subscriptions/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
}

// Re-fetches from the subscription's saved url and replaces only that subscription's nodes.
// Omitting renameOptions reuses whatever was saved at create time (server-side default).
export const refreshSubscription = async (
  id: string,
  renameOptions?: OpenboxRenameOptions,
): Promise<OpenboxSubscriptionSaveResult> => {
  return requestJson(`/api/openbox/subscriptions/${encodeURIComponent(id)}/refresh`, {
    method: 'POST',
    body: JSON.stringify(renameOptions ? { renameOptions } : {}),
  })
}

// deploy.mjs answers with a non-2xx status for every non-'running' stage — requestJson would
// throw and lose the structured {stage,message,badTags} payload callers need to explain *why*
// it failed (see RoutingDeployBanner.vue / KernelDeployStateCard.vue), so this parses the body
// directly instead of reusing requestJson.
export const deployNow = async (): Promise<OpenboxDeployResult> => {
  const response = await fetchServerApi('/api/openbox/deploy', {
    method: 'POST',
    headers: { Accept: 'application/json' },
  })

  const data = (await response.json().catch(() => null)) as Partial<OpenboxDeployResult> | null

  return {
    ok: Boolean(data?.ok),
    stage: data?.stage || 'error',
    message: data?.message || '',
    badTags: data?.badTags || [],
  }
}

export const fetchDeployState = async (): Promise<OpenboxDeployState> => {
  const data = await requestJson<{ state: OpenboxDeployState }>('/api/openbox/deploy/state')
  return data.state
}

// Never persists — assembled fresh from the current (already-saved) profile + nodes on every
// call, so it's safe to call as often as needed to keep the read-only policy-group list current.
export const fetchConfigPreview = async (): Promise<OpenboxConfigPreview> => {
  const data = await requestJson<{ config: OpenboxConfigPreview }>('/api/openbox/config/preview')
  return data.config
}


// --- Kernel/service management, emergency rollback & penetration query (P4b Task 7) ---

export interface OpenboxServiceInfo {
  running: boolean
  raw: string
  // 只有内核那份带:此刻选中的内核('sing-box' / 'mihomo';选择文件无效时没有这个字段)
  kernel?: string
  // 只有内核那份带:开机自启是否开着
  autostart?: boolean
  // 只有内核那份带:进程运行时长(秒),没在跑或拿不到就是 null
  uptimeSeconds?: number | null
}

// Only ever populated with services detectConflicts actually found running (see
// server/system/conflicts.mjs) — `running` is always true in practice, but kept in the type
// since it's what the server literally sends.
export interface OpenboxConflictService {
  id: string
  label: string
  running: boolean
}

export interface OpenboxServiceStatus {
  core: OpenboxServiceInfo
  panel: OpenboxServiceInfo
  conflicts: OpenboxConflictService[]
  // 以下几项新版服务端才带(server/api/service.mjs):跑在哪种系统上('openwrt' / 'systemd' / 'container')、
  // 发行版信息、CPU 架构、还没重启生效的改动。老服务端没有,界面按没有处理。
  platform?: string
  osRelease?: string | Record<string, unknown> | null
  arch?: string
  // details:具体改了什么的明细码(上游 v0.1.486 起;对应 kernelService.ts 的 RESTART_DETAIL_KEYS),
  // 老服务端或判断不出来时没有 / 为空,界面回退到按 reasons 显示。
  pendingRestart?: { pending: boolean; reasons: string[]; details?: string[] }
  // 内核因为和别的代理服务冲突被自动停掉了(界面提示「已自动停止」用)
  conflictAutoStopped?: boolean
  // Docker 容器里跑时('container')才有:容器的局域网 IP,以及容器自检结果(Docker 卡片用)
  container?: {
    lanIp?: string
    // 截流方式('tun' / 'stopped' 等)和转发 IP 伪装是否开着
    mode?: string
    masquerade?: boolean
    tun?: boolean
    netAdmin?: boolean
    forwarding?: boolean
    redirectsDisabled?: boolean
    nftables?: boolean
    // 策略路由顺序检查:conflicts 是提前查询主路由表的规则
    routing?: { checked: boolean; conflicts: { priority: number | string; table: number | string }[] } | null
  } | null
}

export type OpenboxServiceAction = 'start' | 'stop' | 'restart' | 'enable' | 'disable'

export interface OpenboxServiceActionResult {
  // 内核起来了但有降级(auto_redirect 起不来改成纯 tun)时的说明,见 server/system/deploy.mjs
  warning?: string
  ok: boolean
  code: number
  stderr: string
  // 启动 / 重启时整条部署流程的耗时(生成配置 → 校验 → 重启内核 → 确认在跑)
  durationMs?: number
}

export type OpenboxRouterKernel = 'sing-box' | 'mihomo'

export interface OpenboxKernelVersion {
  // 当前运行的内核;没报就是 sing-box
  kernel?: OpenboxRouterKernel
  version: string
  raw: string
  // false 表示没读到版本(sing-box 缺失或无法执行),此时 version 为空字符串。
  ok: boolean
  // 安装包里带不带 Mihomo 可执行文件;不带时内核切换框旁边提示「当前安装包未包含 Mihomo」
  mihomoAvailable?: boolean
}

export const fetchServiceStatus = async (): Promise<OpenboxServiceStatus> => {
  return requestJson<OpenboxServiceStatus>('/api/openbox/service/status')
}

// POST /service/core/:action always answers 200 with {ok,code,stderr} for the five valid
// actions (see server/api/service.mjs) — a false `ok` here means the underlying init.d command
// itself failed (e.g. this dev machine has no /etc/init.d), not a request-level error, so it's
// never thrown; callers read `.ok` to decide how to render the result.
export const runServiceAction = async (action: OpenboxServiceAction): Promise<OpenboxServiceActionResult> => {
  return requestJson<OpenboxServiceActionResult>(`/api/openbox/service/core/${action}`, { method: 'POST' })
}

export const fetchKernelVersion = async (): Promise<OpenboxKernelVersion> => {
  return requestJson<OpenboxKernelVersion>('/api/openbox/kernel/version')
}

// 内核切换预检:服务端按固定顺序逐项检查,每查完一项回一行 {check:{id,status,details?}},
// 最后一行 {done:true,kernel}(对齐上游 v0.1.477 的 /kernel/switch/preflight)
export const KERNEL_SWITCH_CHECK_IDS = [
  'target',
  'system',
  'conflicts',
  'compatibility',
  'rulesets',
  'config',
  'firewall',
  'dnsGuard',
] as const
export type OpenboxKernelSwitchCheckId = (typeof KERNEL_SWITCH_CHECK_IDS)[number]
export type OpenboxKernelSwitchCheckStatus = 'passed' | 'failed' | 'blocked' | 'notApplicable'
export interface OpenboxKernelSwitchCheck {
  id: OpenboxKernelSwitchCheckId
  status: OpenboxKernelSwitchCheckStatus
  details?: string[]
}

const KERNEL_SWITCH_CHECK_STATUSES: OpenboxKernelSwitchCheckStatus[] = ['passed', 'failed', 'blocked', 'notApplicable']
const KERNEL_SWITCH_PREFLIGHT_TIMEOUT_MS = 90_000

// 逐项把检查结果交给 onCheck;返回的响应不合规(顺序、状态、details 类型不对,或没收齐)一律当失败抛出
export const fetchKernelSwitchPreflight = async (
  kernel: OpenboxRouterKernel,
  signal: AbortSignal,
  onCheck: (check: OpenboxKernelSwitchCheck) => void | Promise<void>,
): Promise<void> => {
  const controller = new AbortController()
  const abort = () => controller.abort()
  if (signal.aborted) abort()
  else signal.addEventListener('abort', abort, { once: true })
  const timer = setTimeout(abort, KERNEL_SWITCH_PREFLIGHT_TIMEOUT_MS)
  const invalid = () => new Error('Invalid kernel switch preflight response')
  try {
    const response = await fetchServerApi(`/api/openbox/kernel/switch/preflight?kernel=${encodeURIComponent(kernel)}`, {
      headers: { Accept: 'application/x-ndjson' },
      signal: controller.signal,
    })
    if (!response.ok) throw new Error(`Kernel switch preflight returned ${response.status}`)

    let received = 0
    const accept = async (value: unknown) => {
      const check = value as OpenboxKernelSwitchCheck | null
      if (
        !check ||
        received >= KERNEL_SWITCH_CHECK_IDS.length ||
        check.id !== KERNEL_SWITCH_CHECK_IDS[received] ||
        !KERNEL_SWITCH_CHECK_STATUSES.includes(check.status) ||
        (check.status === 'notApplicable' &&
          check.id !== 'firewall' &&
          check.id !== 'dnsGuard' &&
          (check.id !== 'compatibility' || kernel !== 'sing-box')) ||
        (check.details !== undefined &&
          (!Array.isArray(check.details) || check.details.some((item) => typeof item !== 'string')))
      ) {
        throw invalid()
      }
      received++
      await onCheck(check)
    }

    // 老接口 / 代理把流缓冲成一整份 JSON 时也认
    if (!response.headers.get('content-type')?.includes('application/x-ndjson')) {
      const data = (await response.json()) as { kernel?: string; checks?: unknown[] } | null
      if (data?.kernel !== kernel || !Array.isArray(data.checks) || data.checks.length !== KERNEL_SWITCH_CHECK_IDS.length) {
        throw invalid()
      }
      for (const check of data.checks) await accept(check)
      return
    }

    if (!response.body) throw invalid()
    const reader = response.body.getReader()
    const decoder = new TextDecoder()
    let buffer = ''
    let done = false
    try {
      for (;;) {
        const { value, done: finished } = await reader.read()
        if (finished) {
          buffer += decoder.decode()
          break
        }
        buffer += decoder.decode(value, { stream: true })
        const lines = buffer.split('\n')
        buffer = lines.pop() ?? ''
        for (const line of lines) {
          if (done) throw invalid()
          const message = JSON.parse(line) as { done?: boolean; kernel?: string; check?: unknown } | null
          if (message?.done === true) {
            if (message.kernel !== kernel || received !== KERNEL_SWITCH_CHECK_IDS.length) throw invalid()
            done = true
          } else {
            await accept(message?.check)
          }
        }
      }
      if (!done || buffer) throw invalid()
    } finally {
      await reader.cancel().catch(() => undefined)
      reader.releaseLock()
    }
  } finally {
    clearTimeout(timer)
    signal.removeEventListener('abort', abort)
  }
}

// 切到另一个内核并重启(服务端:预检 → 生成目标内核配置 → 写 router-kernel → 重启 → 确认在跑,失败回滚)。
// 和 runServiceAction 一样,ok=false 不抛错,由调用方读 stderr
export const switchRouterKernel = async (kernel: OpenboxRouterKernel): Promise<OpenboxServiceActionResult> => {
  return requestJson<OpenboxServiceActionResult>('/api/openbox/kernel/switch', {
    method: 'POST',
    body: JSON.stringify({ kernel }),
  })
}

// Mirrors server/api/penetration.mjs's PENETRATION_TARGET_PATTERN — used client-side purely so
// the UI can reject an obviously flag-like target (e.g. "--help") before it round-trips to the
// server; the server's own check is still the actual authority.
export const PENETRATION_TARGET_PATTERN = /^[A-Za-z0-9._:-]+$/
export const isValidPenetrationTarget = (value: string): boolean => {
  return Boolean(value) && !value.startsWith('-') && PENETRATION_TARGET_PATTERN.test(value)
}

// The rule condition object is one entry of buildRoute()'s `route.rules` (server/engine/routing.mjs)
// — only the shape penetration.mjs ever echoes back (the private-IP check, or a rule-set match
// with its outbound/reject action) is typed; unconditional rules (sniff/dns hijack) never match
// so they never appear here.
export interface OpenboxPenetrationRuleCondition {
  ip_is_private?: boolean
  rule_set?: string
  outbound?: string
  action?: string
}

export interface OpenboxPenetrationMatched {
  index: number
  rule: OpenboxPenetrationRuleCondition
  // 这条规则是按目标 IP 命中的(域名解析出来的地址落进了规则集),viaIp 就是那个地址
  viaIp?: string
  outbound?: string
  action?: string
  // 具体命中的域名/IP 条目(规则集解码后逐条比出来的,或站点集里手写的 'custom');最多 20 条
  entries?: Array<{ type: string; value: string; source: string }>
  entriesTotal?: number
  // 命中的是哪一条分流条目。站点集的名字就是它的出站名,所以不带这个字段、界面直接用
  // outbound;前置自定义分流的出站是具体节点或直连,名字对不上,服务端单独给出来。
  ownerName?: string
}

// 推算时按"不满足它"处理的规则:needs 是它要看而这次没给的信息;outbound / action 是它命中时的去向
export interface OpenboxRuleAssumption {
  index: number
  rule: Record<string, unknown>
  needs: ('sourceIp' | 'sourceMac' | 'port' | 'destIp' | 'ipVersion')[]
  outbound?: string
  action?: string
  // 它命中时下钻到的叶子出站;sameOutcome:和这次推算的结果是同一个出站(那它对这次查询没有影响)
  leaf?: string
  sameOutcome?: boolean
}
// DNS 规则里按来源分的那几条,没给来源时同样记成前提
export interface OpenboxDnsAssumption {
  ruleIndex: number
  needs: string[]
  sourceIpCidr: string[]
  // 按终端 MAC 分流的 DNS 规则:没给终端来源时记成前提,macs 是规则里写的 MAC
  sourceMac?: string[]
  server?: string
  action?: string
  sameOutcome?: boolean
}
// 规则页:这个域名命中了哪条 DNS 重写(server/api/route-test.mjs 的 decideDnsServer)
export interface OpenboxDnsRewriteHit {
  source: string
  domain: string
  addresses: string[]
}

// 命中那条规则的「主人」:站点集(policy,name 是出站名)、前置自定义分流(custom,name 是它的名字)、
// 内置规则(builtin,name 对应一条文案:private / ntp / nodes / clients / kernel / other)
export interface OpenboxRuleOwner {
  kind: 'policy' | 'custom' | 'builtin'
  name: string
}

export interface OpenboxPenetrationResult {
  matched: OpenboxPenetrationMatched | null
  owner?: OpenboxRuleOwner | null
  // 要看终端来源 IP / 目标端口 / 地址族才能判、这次查询没给的规则:推算按"不满足它"的情况继续,这里把前提列出来
  assumed?: OpenboxRuleAssumption[]
  // 规则表里有预解析动作(按 IP 判的规则排在域名规则前面):以域名进内核的连接先解析成真实 IP 再判
  preResolve?: boolean
  // 按内核当前配置里的 DNS 规则推出来的解析方式(目标是 IP 时为 skipped)
  dns?:
    | { skipped: true }
    | { error: string }
    | { ruleIndex: number | null; rejected?: boolean; server?: { tag: string; type?: string; server?: string; detour?: string }; viaProxy?: boolean; assumed?: OpenboxDnsAssumption[]; rewrite?: OpenboxDnsRewriteHit }
  // Starts with the resolved policy target (outbound) and drills down through clash_api's `now`
  // field to the leaf node; empty when the match was an outright reject (nothing to route).
  chain: string[]
  finalOutbound: string | null
  // Present only when the chain couldn't be fully resolved (clash_api unreachable/non-2xx/bad
  // JSON) — `chain` still holds whatever was resolved before the failure (at least the starting
  // group name).
  chainError?: string
  // Present only when the server couldn't actually run `sing-box rule-set match` for some rule
  // along the way (missing binary, missing compiled .srs, or the process exiting abnormally with
  // no output — server/api/penetration.mjs's matchRuleSet). When this is set, `matched` is
  // deliberately left `null` and `finalOutbound` is `null` too — NOT a confident "nothing
  // matched, falls through to the default" answer, just "couldn't check". Render this distinctly
  // from a genuine no-match (P4b final review, Important 1).
  matchError?: string
  // 内核还在跑旧的分流配置(改了没重启)。为真时「规则路由」是按当前设置推算的,
  // 下面的「真实路由」才是内核此刻的实际行为,两者对不上是正常的。
  routingStale?: boolean
  // 入口预匹配:新连接的首包由内核按前置自定义分流规则预判。verdict:bypass = 入口放行(kind 区分
  // 节点服务器 / 直连终端),kernel = 进内核(reason 说明为什么),其它 = 没判出来(error 是原因)
  preMatch?: {
    verdict: 'bypass' | 'kernel' | 'unknown'
    kind?: 'nodes' | 'terminal'
    reason?: 'fakeip' | 'port' | 'ip' | 'set'
    port?: number
    cidr?: string
    tag?: string
    // 目标地址没解析出来,命中前置自定义分流的仍按进内核算
    ipUnknown?: boolean
    error?: string
  } | null
  // 推算时向内核 DNS 解析这个域名的结果:fakeIp = 内核返回的是占位地址(连接进内核后按域名找回目标);
  // addresses 是解析到的地址;解析不到时 error 是原因。有域名的访问不看 IP 条件,这个地址只拿去比
  // 内置的私网直连、节点站点直连和按 IP 判的规则
  resolved?: { fakeIp?: boolean; addresses: string[]; error?: string } | null
  // 部署时第一层的判定(config.meta.json 的 firstLayer,见 server/system/deploy.mjs)。
  // 后端把部署时写下的这一份原样回传(上游 v0.1.511 同一口径);老部署的元数据可能缺键,读取时都按可选。
  firstLayer?: {
    dnsMode?: string
    dnsForward?: 'none' | 'domains' | 'all'
    dnsForwardReason?: string
    dnsForwardPlanned?: 'none' | 'domains' | 'all'
    dnsForwardDomains?: number
    dnsForwardExpanded?: string[]
    dnsForwardSuperset?: string[]
    nativeBypass?: { enabled: boolean; sets: string[]; reason: string; via?: 'nft' | 'route' }
    // 入口旁路的计划(规则集还没展开)与它的指纹:入口旁路变了、而这台设备是纯 tun 时据此要求重新部署
    nativeBypassPlanned?: { sets: string[]; pending: string[] }
    nativeBypassPlanKey?: string
    dnsSourceRules?: boolean
    // 入口放行方式:whitelist = 默认放行,只有名单里的地址才进内核(needSets 是进内核的集合,
    // needCidrs 是手写网段的段数);其它 = 默认进内核、名单里的放行,reason 说明为什么没用默认放行
    entryMode?: { mode: string; needSets?: string[]; needCidrs?: number; reason?: string; directAnswer?: boolean }
    // 走直连出口、没有挂在原生旁路名单里的 IP 规则个数(旁路没开时,这些 IP 要先进内核才能放行)
    directIpBypassCount?: number
    // 直连 IP 段旁路:段数、指纹,以及计划阶段(还没扣重叠 / 保留段)的指纹与段数
    directIpBypassKey?: string
    directIpPlanKey?: string
    directIpPlanCount?: number
    directIpExtraCount?: number
    // 走代理的域名由内核发占位地址(FakeIP 原型)
    fakeIp?: boolean
    // IPv6 分层:off 老关闭语义 / node 代理 v6 交给节点 / ipv4 走代理的降为 IPv4
    ipv6?: 'off' | 'node' | 'ipv4'
    // 站点集(含兜底)此刻的出口类别 direct / block / proxy
    policyClasses?: Record<string, string>
    // 走代理的 QUIC(UDP 443)直接拒绝
    rejectQuic?: boolean
    // 全局兜底直连需要按来源收窄入口放行(入口 nft 按来源判)
    sourceScopedFallback?: boolean
    // 部署时的档案指纹(上游用它判断「档案改过、要重新生成配置」)
    inputs?: string
  }
}

export const queryPenetration = async (target: string, port?: number | null): Promise<OpenboxPenetrationResult> => {
  return requestJson<OpenboxPenetrationResult>('/api/openbox/penetration', {
    method: 'POST',
    body: JSON.stringify({ target, ...(port ? { port } : {}) }),
  })
}

// 「域名穿透」:一个站点集会命中哪些域名/IP(规则集展开 + 手写条件),分档/搜索/排序/分页
export type OpenboxPolicyEntryFamily = 'domain' | 'ip' | 'other'
export interface OpenboxPolicyEntry {
  type: string
  family: OpenboxPolicyEntryFamily
  content: string
  // 来源:规则集名,或 'custom'(站点集里手写的条件)
  source: string
}
export interface OpenboxPolicyEntries {
  name: string
  fallback: boolean
  counts: { all: number; domain: number; ip: number }
  total: number
  matched: number
  offset: number
  limit: number
  hasMore: boolean
  entries: OpenboxPolicyEntry[]
  missing: string[]
}
export const fetchPolicyEntries = async (params: {
  name: string
  tab?: 'all' | 'domain' | 'ip'
  q?: string
  sort?: 'type' | 'content' | 'source' | ''
  dir?: 'asc' | 'desc'
  offset?: number
  limit?: number
}): Promise<OpenboxPolicyEntries> => {
  const search = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '' && v !== null) search.set(k, String(v))
  }
  return requestJson<OpenboxPolicyEntries>(`/api/openbox/policies/entries?${search.toString()}`)
}

// ---- Open-Box 自身升级 / Geo 规则集刷新 ----
export interface OpenboxUpdateProgress {
  stage: string
  pid?: string
  bytes: number | null
  total: number | null
  message: string
  running: boolean
  // 上游 v0.1.526:当前下载源 / 下载进度 / 下载速率 / 切源记录。
  // 都是可选:后端没给就不显示那一行(旧版本后端也能正常跑)。
  source?: string
  sourceLabel?: string
  transfer?: string
  speedBps?: number | null
  attempts?: string
}
export interface OpenboxUpdateStatus {
  version: string
  singboxVersion: string
  builtAt: string
  // 随包 Geo 规则集的版本 / 日期 / 条目数(GET /update/status 返回,见 server/api/updates.mjs)
  geoVersion?: string
  geoDate?: string
  geoCounts?: { geosite: number; geoip: number }
  channel: { mode: 'direct' | 'mirror'; prefix: string }
  status: OpenboxUpdateProgress
  logTail: string
}
export const fetchUpdateStatus = () => requestJson<OpenboxUpdateStatus>('/api/openbox/update/status')
export const checkUpdate = () =>
  requestJson<{ current: string; latest: string; via: string; hasUpdate: boolean }>('/api/openbox/update/check')
export const runUpdate = (channel: 'auto' | 'direct' | 'mirror') =>
  requestJson<{ ok: boolean; output: string }>('/api/openbox/update/run', { method: 'POST', body: JSON.stringify({ channel }) })
export const cancelUpdate = () => requestJson<{ result: string }>('/api/openbox/update/cancel', { method: 'POST' })

export type OpenboxUpdateChannel = 'auto' | 'direct' | 'mirror'
// 「真实路由」:DNS 决策 + 内核解析 + 真实访问一次并从连接表里读实际链路
export interface OpenboxRouteTest {
  target: string
  dns:
    | { skipped: true }
    | { error: string }
    // runtimeChain:代理侧解析时查询实际经过的线路,detour 的站点集 → 节点组 → 节点(按内核此刻的选择);runtimeLeaf 是它的末尾
    // fakeIpRule:内核自己的 fakeip 规则(FakeIP 原型)先命中,A / AAAA 拿占位地址;server 是其它查询类型走的真解析器
    | { ruleIndex: number | null; rejected?: boolean; server?: { tag: string; type?: string; server?: string; detour?: string }; viaProxy?: boolean; stale?: 'direct' | 'proxy'; runtimeLeaf?: string; runtimeChain?: string[]; fakeIpRule?: number; assumed?: OpenboxDnsAssumption[]; rewrite?: OpenboxDnsRewriteHit }
  // fakeIp:答案落在 fake-ip 段(198.15.0.0/15),不是配置里那台 DNS 答的;fakeIpFrom 是代理侧解析时
  // 截下查询并应答的那个节点(detour 此刻落到的节点),直连解析回 fake-ip 时没有这个字段;
  // fakeIpLocal:占位地址是内核自己发的(FakeIP 原型),连接时按它找回域名交给选中的节点解析
  // ttl:答案的剩余 TTL(秒);cached:代理侧解析几毫秒就回来了,是内核缓存里的答案,这次没有经线路去问
  // answers 是 A 记录;档案开了 IPv6 时再查一次 AAAA 放 answers6(没开就没有这个字段)
  resolve?: { ok: boolean; status?: number; answers: string[]; answers6?: string[]; ok6?: boolean; status6?: number; error6?: string; ms: number; error?: string; fakeIp?: boolean; fakeIpFrom?: string; fakeIpLocal?: boolean; ttl?: number; cached?: boolean }
  // 有 AAAA 记录时按第一个 v6 地址再访问一次的结果(只有探测结果,没有连接表信息)
  exit6?: { connectTo: string; ok?: boolean; status?: number; ms?: number; error?: string }
  // 查询时指定了终端来源:上面的 DNS 判定是按该终端预测的;解析和访问仍是面板自己发起、没有该终端
  // 的来源,sourceVerified 恒为 false——终端的实际路径要在终端上观测
  context?: { sourceIp: string; predictedFor: 'terminal'; probeOrigin: 'panel'; sourceVerified: false }
  exit: {
    url: string
    ok?: boolean
    status?: number
    ms?: number
    error?: string
    chains?: string[]
    rule?: string
    rulePayload?: string
    destinationIP?: string
    // connectTo:探测像终端一样按解析出来的第一个 IP 去连,这是那个 IP;目标本身是 IP 时没有
    connectTo?: string
    // viaProxy:链路末尾是节点(不是内置的直连 / 拒绝)
    viaProxy?: boolean
    // 实际用的探测方式(GET / HEAD / TCP / TLS)
    method?: string
    // 站点被人机验证(Cloudflare)拦下:请求本身是通的,403 不是线路问题
    challenge?: string
    // 命中的是只管没有域名的连接的 IP 规则:有域名的访问只按域名判
    noDomain?: boolean
    notSeen?: boolean
    connectionsError?: string
    debug?: { connections: number; sample: string[] }
  }
}
// 服务端每次都会先清内核 DNS 缓存再探测,结果才是当前线路真的问出来的(见 api/route-test.mjs)
// method:探测方式,GET / HEAD(只看响应头)/ TCP(只测连通)/ TLS(连通加握手)
export type OpenboxProbeMethod = 'GET' | 'HEAD' | 'TCP' | 'TLS'
export const testRoute = (target: string, port?: number, method: OpenboxProbeMethod = 'GET') =>
  requestJson<OpenboxRouteTest>('/api/openbox/route-test', { method: 'POST', body: JSON.stringify({ target, port, method }) })

// ---- 模拟 LAN 终端的真实路由测试(server/api/terminal-test.mjs)
// 面板在路由器上建一个虚拟终端(独立网络命名空间 + veth 接到 LAN 网桥 + DHCP 取址),让它像一台普通 LAN 设备
// 一样问 LAN 的 DNS、从 LAN 入口进入路由器;入口旁路还是进内核由实际入口规则决定,判旁路要有系统转发证据。
export type OpenboxTerminalMissing = 'root' | 'netns' | 'veth' | 'bridge' | 'lan' | 'conntrack' | 'dhcp'
export interface OpenboxTerminalCapability {
  ok: boolean
  missing: OpenboxTerminalMissing[]
  lan?: { device: string; address: string; mask: number | null } | null
}
export interface OpenboxTerminalEntry {
  // bypass:入口旁路、系统直接转发;kernel:进了内核;unknown:证据不足,不判
  kind: 'bypass' | 'kernel' | 'unknown'
  // kernel 的依据:redirect(conntrack 回复方改写成路由器地址)/ tun(打了 tun 标记)/ connection-table(内核连接表里有)
  via?: 'redirect' | 'tun' | 'connection-table' | 'forward'
  // unknown 的原因:no-conntrack / dnat-elsewhere / no-route / route-tun / not-connected / no-connection / evidence-failed
  reason?: string
  redirectPort?: number
  rewrittenTo?: string
  device?: string
  gateway?: string
  masquerade?: boolean
  error?: string
  evidence: {
    conntrack?: string
    mark?: number | null
    route?: string
    kernelConn?: boolean
    set?: string | null
    setHit?: boolean
    conntrackError?: string
    kernelError?: string
    autoRedirect?: boolean
    tunDevice?: string
  }
}
export type OpenboxTerminalKernelDnsResult = 'exchanged' | 'cached' | 'optimistic' | 'failed' | 'rejected' | 'action' | 'pending'
export type OpenboxTerminalKernelDns =
  | { seen: false; reason: 'no-log' | 'not-seen'; error?: string }
  // v0.1.496: 内核是 mihomo 时日志里没有 DNS 追踪记录。configured 是按已部署 mihomo 配置推算的走向,
  // probeFakeIp 说明探测拿到的是 FakeIP 占位地址
  | {
    seen: false
    reason: 'unsupported-log'
    configured?: {
      server?: { tag?: string; type?: string; server?: string; port?: number | null; detour?: string } | null
      ruleKey?: string
      fakeIp?: boolean
    } | null
    probeFakeIp?: boolean
  }
  | {
    seen: true
    source: string
    ruleIndex: number | null
    ruleText: string
    action: string
    server: { tag: string; type: string; server: string; port: number | null; detour: string } | null
    viaProxy: boolean
    rewrite: boolean
    // 日志里实际拨号的出站(节点);chain 是 detour 此刻的选择链,叶子以日志为准
    outbound: string
    chain: string[]
    result: OpenboxTerminalKernelDnsResult
    rcode: string
    ttl: number | null
    answers: string[]
    ms: number | null
    error: string
    fakeIp: boolean
    // 占位地址是内核自己的 FakeIP 服务器发的(不是上游 / 对端回的)
    fakeIpLocal: boolean
    v6?: { result: OpenboxTerminalKernelDnsResult; rcode: string; answers: string[]; ms: number | null; error: string }
  }
export interface OpenboxTerminalTest {
  target: string
  mode: 'lan'
  capable: boolean
  missing?: OpenboxTerminalMissing[]
  // 具备条件但虚拟终端没建起来(建命名空间 / DHCP 失败),原因原文
  setupError?: string
  firstLayer?: { bypassEnabled: boolean; bypassSets: string[]; dnsMode: string; dnsForward: string }
  // override:旁路由场景,DHCP 给的网关不是本机,虚拟终端的网关和 DNS 已改指到本机(gateway 是改成的地址)
  source?: { kind: 'virtual'; name: string; ip: string; mac: string; via: 'dhcp'; dns: string[]; gateway: string; lanDevice: string; reused: boolean; dhcpMs?: number; override?: { gateway: string } }
  dns?: { skipped: true } | { server: string; ok: boolean; answers: string[]; answers6?: string[]; ms: number; error?: string; error6?: string }
  // dnsmasq 按转发清单把这个域名交给内核 DNS 还是直接问上游(配置推算)
  dnsForward?: { forward: 'kernel' | 'upstream' | 'unknown'; plan: string; suffix?: string; to?: string }
  // conntrack 里虚拟终端发往 DNS 服务器的查询:回复方是不是它本人(被内核劫持时回复方是 tun 对端)
  dnsEvidence?: { flows: number; hijacked: boolean; answeredBy: string; line: string }
  // 内核侧的解析过程(server/system/dns-trace.mjs 从内核日志流里截的,不是推算):命中哪条 DNS 规则、交给哪个
  // 解析器、经哪个节点发出、上游回了什么。seen=false 时 reason:no-log 连不上日志流 / not-seen 日志里没这条查询
  kernelDns?: OpenboxTerminalKernelDns
  entry?: OpenboxTerminalEntry
  kernel?: { seen: boolean; inbound?: string; rule?: string; rulePayload?: string; chains?: string[]; destinationIP?: string; host?: string; viaProxy?: boolean; noDomain?: boolean }
  exit?: {
    url: string
    port: number
    method?: string
    challenge?: string
    connectTo?: string
    localPort?: number
    connectMs?: number
    ok?: boolean
    status?: number
    ms?: number
    error?: string
    // 旁路时:系统从哪个设备转出去、经哪个网关、有没有 NAT 成该设备的地址
    forward?: { device: string; gateway: string; masquerade: boolean; address: string }
  }
  probeStderr?: string
  timing?: { totalMs: number }
}
export const fetchTerminalCapability = () => requestJson<OpenboxTerminalCapability>('/api/openbox/terminal-test/capability')
export const testTerminal = (target: string, port?: number, method: OpenboxProbeMethod = 'GET') =>
  requestJson<OpenboxTerminalTest>('/api/openbox/terminal-test', { method: 'POST', body: JSON.stringify({ target, port, method }) })

// ---- 延迟历史(server/api/latency-history.mjs):每个节点最近 10 次测速结果,服务端记、所有浏览器共享
// node:组的样本带当时选中的节点;节点自己的样本没有
export type OpenboxLatencySample = { time: string; delay: number; node?: string; reason?: string; url?: string; expected?: string; src?: string }
export type OpenboxLatencyHistory = Record<string, OpenboxLatencySample[]>
export const fetchLatencyHistory = () => requestJson<{ history: OpenboxLatencyHistory; updatedAt: number }>('/api/openbox/latency-history')
// 只回最近一次写入的时刻:代理页每 15 秒轮询它,变了才拉整份
export const fetchLatencyHistoryVersion = () => requestJson<{ updatedAt: number }>('/api/openbox/latency-history/version')
// 面板手动测出来的超时:内核那边只是删记录,得自己报上去
export const postLatencySamples = (samples: Array<{ name: string; time: string; delay: number; reason?: string; url?: string; expected?: string }>) =>
  requestJson<{ ok: boolean; history: OpenboxLatencyHistory; updatedAt?: number }>('/api/openbox/latency-history/samples', { method: 'POST', body: JSON.stringify({ samples }) })
// 让服务端立刻读一次内核把新结果记下来(手动测完后调,不用等它下一个 tick)
// 516:回包带记录后的 updatedAt(前端当版本水位用)
export const syncLatencyHistory = () => requestJson<{ history: OpenboxLatencyHistory; updatedAt?: number }>('/api/openbox/latency-history/sync', { method: 'POST', body: '{}' })

// ---- 每日流量(server/api/traffic.mjs)。up = 发往外网的字节(出口),down = 收到的(入口)
export interface OpenboxTrafficRow {
  key: string
  up: number
  down: number
  conns: number
  // 终端设备那份带:DHCP 租约里的主机名,没有就是空串
  name?: string
  // 这个地址是路由器自己的(WAN / LAN 接口地址),打环、路由器自身的直连会以它当"终端"出现
  self?: { iface: string; kind: 'lan' | 'wan' | 'other' }
}
export interface OpenboxTrafficDaySummary {
  day: string
  up: number
  down: number
  conns: number
}
export interface OpenboxTrafficMonth {
  month: string
  today: string
  days: OpenboxTrafficDaySummary[]
  total: { up: number; down: number; conns: number }
  avg: { up: number; down: number }
  avgDays: number
  // 「统计直连流量」关掉时 excluded 为真:走内置直连出站(tag)的流量已从数字里扣掉
  direct?: { excluded: boolean; tag: string }
}
export interface OpenboxTrafficDay {
  day: string
  today: string
  total: { up: number; down: number; conns: number }
  nodes: OpenboxTrafficRow[]
  hosts: OpenboxTrafficRow[]
  clients: OpenboxTrafficRow[]
  hostsCount: number
  clientsCount: number
  // 总量减去各节点之和:没采样到的短连接
  other: { up: number; down: number }
  // 24 小时曲线:每小时的进站 / 出站字节数(和总量同源)
  hours: OpenboxTrafficHour[]
  // 路由器此刻的本地小时(小时桶按它算),今天的曲线画到这里;老服务端没有这个字段
  nowHour?: number
  // 只看某个小时时是那个小时(0~23),整天是 null;小时明细只保留最近这么多天
  hour?: number | null
  hourDetailKeepDays?: number
  direct?: { excluded: boolean; tag: string }
}
export interface OpenboxTrafficHour {
  hour: number
  up: number
  down: number
  conns?: number
}
// 「分析数据保留时长」卡片:库里存了多少、大概占多大、每天涨多少
export interface OpenboxTrafficUsage {
  rows: number
  days: number
  bytes: number
  // 按天记录的日增量;小时明细(只留 hourKeepDays 天)另算 hourPerDay
  perDay: number
  hourPerDay?: number
  hourKeepDays?: number
  // 超过这么多天的日子只保留当天流量最大的那些访问目标,其余合并成「其他」;oldPerDay 是合并之后每天的增量(新服务端才有)
  collapseAfterDays?: number
  oldPerDay?: number
  oldestDay: string
  newestDay: string
}
export const fetchTrafficUsage = () =>
  requestJson<OpenboxTrafficUsage>('/api/openbox/traffic/usage')

// countDirect=false 时带 direct=0:服务端把走直连出站的流量从数字里扣掉(概览「统计直连流量」开关)
const directParam = (countDirect: boolean) => (countDirect ? '' : '&direct=0')
export const fetchTrafficMonth = (month?: string, countDirect = true) =>
  requestJson<OpenboxTrafficMonth>(`/api/openbox/traffic/month?${month ? `month=${encodeURIComponent(month)}` : ''}${directParam(countDirect)}`)
// hour 给了就只看那个小时的明细(0~23),不给是整天
export const fetchTrafficDay = (day: string, limit = 500, hour?: number | null, countDirect = true) =>
  requestJson<OpenboxTrafficDay>(
    `/api/openbox/traffic/day?day=${encodeURIComponent(day)}&limit=${limit}${hour === null || hour === undefined ? '' : `&hour=${hour}`}${directParam(countDirect)}`,
  )
// 一条记录的构成:kind/key 定位点开的那条(终端 IP / 节点名 / 域名),by 是拆成哪一维
export type OpenboxTrafficDim = 'client' | 'node' | 'host'
export interface OpenboxTrafficDrill {
  day: string
  hour?: number | null
  kind: OpenboxTrafficDim
  key: string
  by: OpenboxTrafficDim
  count: number
  // 全部构成的合计(不受 limit 影响);父行总量减它 = 没记到交叉表里的部分
  sum?: { up: number; down: number }
  rows: OpenboxTrafficRow[]
}
export const fetchTrafficDrill = (
  day: string,
  kind: OpenboxTrafficDim,
  key: string,
  by: OpenboxTrafficDim,
  limit = 200,
  hour?: number | null,
  countDirect = true,
) =>
  requestJson<OpenboxTrafficDrill>(
    `/api/openbox/traffic/drill?day=${encodeURIComponent(day)}&kind=${kind}&key=${encodeURIComponent(key)}&by=${by}&limit=${limit}${hour === null || hour === undefined ? '' : `&hour=${hour}`}${directParam(countDirect)}`,
  )

// 导出 / 导入(server/api/backup.mjs):档案 + 节点组,可选订阅和节点
export interface OpenboxBackup {
  format: string
  version: number
  exportedAt: string
  openboxVersion?: string
  // 导出时勾了哪些可选部分(老文件没有这个字段)
  includes?: { subscriptions: boolean; chainProxies?: boolean; clientRoutes: boolean; servers: boolean }
  profile: OpenboxProfile
  groups: unknown[]
  subscriptions?: unknown[]
  nodes?: unknown[]
  // 面板设置(config/* 的键值,不含密码)和背景图(data URL,空串是没有)
  panelSettings?: Record<string, string>
  backgroundImage?: string
}
export interface OpenboxBackupOptions {
  subscriptions: boolean
  // 链式代理(老调用方不传按带上算)
  chainProxies?: boolean
  clientRoutes: boolean
  servers: boolean
}
export type OpenboxBackupSubscriptionsMode = 'replace' | 'append'
export interface OpenboxBackupImportResult {
  ok: boolean
  imported: {
    profile: boolean
    groups: number
    subscriptions: number
    nodes: number
    subscriptionsMode: OpenboxBackupSubscriptionsMode | null
    panelSettings?: number
    backgroundImage?: boolean
  }
}
// 诊断包(server/api/diagnostics.mjs):版本、固件、内核状态、脱敏配置、最近日志,给 issue 用
export const fetchDiagnostics = () => requestJson<Record<string, unknown>>('/api/openbox/diagnostics')

export const fetchBackup = (opts: OpenboxBackupOptions) =>
  requestJson<OpenboxBackup>(
    `/api/openbox/backup?subscriptions=${opts.subscriptions ? 1 : 0}&chainProxies=${opts.chainProxies === false ? 0 : 1}&clientRoutes=${opts.clientRoutes ? 1 : 0}&servers=${opts.servers ? 1 : 0}`,
  )
export const importBackup = (data: OpenboxBackup, subscriptionsMode: OpenboxBackupSubscriptionsMode = 'replace') =>
  requestJson<OpenboxBackupImportResult>(`/api/openbox/backup/import?subscriptions=${subscriptionsMode}`, {
    method: 'POST',
    body: JSON.stringify(data),
  })

// ---- 系统类接口(对照 server/api/{dns-upstream-test,reset,deploy}.mjs 和 server/system/dns-cache.mjs)

// 「上游 DNS」:系统此刻的上游 DNS(接口上 DHCP 分配或手动指定的)
export const fetchWanDns = async (): Promise<string[]> => {
  const data = await requestJson<{ servers?: string[] }>('/api/openbox/dns/wan')
  return Array.isArray(data.servers) ? data.servers : []
}

// 启动时那次后台判地区还没做完时 pending 为真;region 是档案里此刻的地区
export interface OpenboxDnsRegionState {
  pending: boolean
  region: string
}
export const fetchDnsRegionState = () => requestJson<OpenboxDnsRegionState>('/api/openbox/dns/region-detect')

// 按路由器出口公网 IP 判一次它在哪;判不出来 region 是 null
export interface OpenboxDnsRegionDetect {
  region: 'cn' | 'intl' | null
  ip: string
  error?: string
}
export const detectDnsRegion = () => requestJson<OpenboxDnsRegionDetect>('/api/openbox/dns/region-detect', { method: 'POST' })

// DNS 上游测试:保存前真的用内核按选的协议向那台服务器查一次。
// server 可以填「上游 DNS」记号 wan(固定直连,协议和端口跟着上游走),回的 server 是实际测的那台地址。
// ok 为 false 看 error;ok 为 true 且带 warning,表示解析通了、取测速地址那步失败(DNS 本身没问题)
export interface OpenboxDnsUpstreamTestPayload {
  side: 'direct' | 'proxy'
  server: string
  protocol: string
  port?: number
  // protocol 为 https(DoH)时:解析 DoH 主机名用的 DNS
  bootstrap?: OpenboxDnsBootstrap
}
export interface OpenboxDnsUpstreamTestResult {
  ok: boolean
  ms: number
  server: string
  protocol: string
  port: number
  // 经哪个节点测的(空 = 从路由器直连测);chain 是逐跳线路,policy 是它属于哪个站点集
  via: string
  chain?: string[]
  policy?: string
  wan?: boolean
  note?: string
  warning?: string
  error?: string
}
export const testDnsUpstream = (payload: OpenboxDnsUpstreamTestPayload) =>
  requestJson<OpenboxDnsUpstreamTestResult>('/api/openbox/dns/upstream-test', { method: 'POST', body: JSON.stringify(payload) })

// 清空 DNS 缓存:内核的,加上 dnsmasq / systemd-resolved 各自那一层,有一层清掉就算成功;
// 全都清不掉时后端回 503,requestJson 会抛出它的 error 文字
export interface OpenboxDnsFlushResult {
  kernel: boolean
  dnsmasq: boolean
  resolved: boolean
}
export const flushDnsCache = () => requestJson<OpenboxDnsFlushResult>('/api/openbox/dns/flush-cache', { method: 'POST' })

// 恢复默认:拿到默认值之后走正常的 saveNodeGroups / saveProfile 写回(校验、落库不另开一条路)
export const fetchDefaultNodeGroups = async (): Promise<OpenboxUserGroup[]> => {
  const data = await requestJson<{ groups: OpenboxUserGroup[] }>('/api/openbox/defaults/groups')
  return data.groups
}
export const fetchDefaultRouting = async (): Promise<OpenboxProfileRouting> => {
  const data = await requestJson<{ routing: OpenboxProfileRouting }>('/api/openbox/defaults/routing')
  return data.routing
}

// 恢复出厂设置:整张表清空(订阅、节点、分流、面板设置、背景图、面板密码、登录会话)、统计数据清零,
// 按随包默认重新播种,内核停掉;做完面板会像第一次那样让人设密码。不可恢复,调用前必须让用户二次确认
export interface OpenboxFactoryResetResult {
  ok: boolean
  dataCleared: boolean
  kernelStopped: boolean
  autostartDisabled: boolean
}
export const factoryReset = () => requestJson<OpenboxFactoryResetResult>('/api/openbox/factory-reset', { method: 'POST' })

// ---- 系统类接口(续,对照 server/api/{updates,rulesets,timezone}.mjs 和 server/system/{updater,timezone}.mjs)

// 更新日志:/update/check 探到新版之后,取那一版 Release 的说明(弹窗用)。
// 这个接口永远回 200,取不到时 note 为 null、error 里是原因;url 是 Release 列表页(看其它版本)。
// latest 形如 v0.1.299(三段数字,别的写法后端会忽略、自己再探一次)
export interface OpenboxUpdateNote {
  version: string
  // GitHub 返回的发布时间(ISO 字符串);走镜像取说明文件时没有,是空串
  date: string
  // Markdown 原文,后端已截断
  body: string
}
export interface OpenboxUpdateNotes {
  url: string
  note: OpenboxUpdateNote | null
  // 说明从哪取到的:'api' = GitHub API,'direct' = 直连下载,其余是镜像前缀;取不到是空串
  via: string
  error?: string
}
export const fetchUpdateNotes = (latest = '') =>
  requestJson<OpenboxUpdateNotes>(`/api/openbox/update/notes${latest ? `?latest=${encodeURIComponent(latest)}` : ''}`)

// 路由器的系统时区(后端设置 · 时区)。定时任务按路由器本地时间的钟点跑,所以要让用户看得到、改得了。
// zones 是可选的时区名单,countries 是时区 → 国家 / 地区两字母代码(UTC 没有),下拉框按国家名搜索用;
// offset 形如 +08:00,local 形如 2026-10-08 10:03:52,时区名认不出来时这两项是空串
export interface OpenboxTimezoneState {
  zone: string
  offset: string
  local: string
  platform: string
  zones: string[]
  countries: Record<string, string>
}
export const fetchTimezone = () => requestJson<OpenboxTimezoneState>('/api/openbox/system/timezone')
// 改系统时区:后端先把别名换成名单里的名字,不认识的回 400;改完返回同样的形状
export const saveTimezone = (zone: string) =>
  requestJson<OpenboxTimezoneState>('/api/openbox/system/timezone', { method: 'PUT', body: JSON.stringify({ zone }) })

// 规则集链接「立即更新」:名单平时随部署 24 小时才重拉一次,自己维护名单的人改完点这个,立刻重拉重编。
// 只有名单的构成变了(多出 / 少了 IP 或域名那一份)才要重启内核:needsRestart 为真时提示用户。
// counts 的结构在 server/system/rule-lists.mjs 里,这里先不展开。
// 注意:同一前缀下的 /rulesets/check 和 /rulesets/refresh/status 后端回 410(Geo 已随 Open-Box 统一更新),不要封装
export interface OpenboxRulesetRefreshResult {
  url: string
  tag: string
  total: number
  counts: unknown
  needsRestart: boolean
}
export const refreshRuleList = (url: string) =>
  requestJson<OpenboxRulesetRefreshResult>('/api/openbox/rulesets/refresh', { method: 'POST', body: JSON.stringify({ url }) })

// 共享网络 · 保存前的端口检测(server/api/servers.mjs)
export interface OpenboxPortCheck {
  ok: boolean
  reason?: 'invalid' | 'reserved' | 'server' | 'listening'
  name?: string
}
export const checkServerPort = (port: number, id: string) =>
  requestJson<OpenboxPortCheck>(`/api/openbox/servers/port-check?port=${port}&id=${encodeURIComponent(id)}`)

// 共享网络 · 查看某台服务器的明文密码/混淆密码与分享链接(仅 Web 会话,同源 CSRF;API Key 禁止)
export interface OpenboxServerSecret {
  id: string
  obfs: string
  password: string
  shareLink: string
}
export const revealServer = (id: string) =>
  requestJson<OpenboxServerSecret>(`/api/openbox/servers/${encodeURIComponent(id)}/reveal`, { method: 'POST' })

// 终端分流选来源用:DHCP 租约里的设备 + 今天流量里出现过的来源 IP
export const fetchKnownClients = () => requestJson<{ clients: Array<{ ip: string; name: string; mac?: string }> }>('/api/openbox/clients')

// ---- 上游新增的延迟类接口(按 dist 反推,后端见 server/api/{site-latency,node-latency}.mjs)

// 概览「站点延迟」:先取历史把柱子画出来,再即时测一轮。
// 历史样本沿用上面的 OpenboxLatencySample:delay 为 0 = 没测通,node 是当时经过的线路(策略 → 组 → 节点,用 " → " 连起来)
export interface OpenboxSiteLatencyHistory {
  history: OpenboxLatencyHistory
  // 「不通」的柱子按这个时长算高度(记的是 0,实际等了这么久)
  timeoutMs: number
}
export const fetchSiteLatencyHistory = async (): Promise<OpenboxSiteLatencyHistory> => {
  const data = await requestJson<Partial<OpenboxSiteLatencyHistory>>('/api/openbox/site-latency/history')
  return { history: data.history ?? {}, timeoutMs: data.timeoutMs ?? 5000 }
}
// 站点表来自面板设置 → 测试站点:最多 8 个,id 只认小写字母数字和横线(与服务端 normalizeSites 一致)
export interface OpenboxSiteInput {
  id: string
  url: string
}
export interface OpenboxSiteLatencyResult {
  id: string
  url: string
  // 线路的第一跳(站点集)和完整线路;没认出来时是 null / 空数组
  via: string | null
  chain: string[]
  // 连接建好之后一次请求往返的毫秒数;openMs 是首次打开的总耗时(放悬停提示)
  ms: number | null
  openMs: number | null
  // 失败原因(中文),成功为 null
  error: string | null
}
export interface OpenboxSiteLatencyRun {
  sites: OpenboxSiteLatencyResult[]
  testedAt: number
  history: OpenboxLatencyHistory
  timeoutMs: number
}
export const testSiteLatency = (sites: OpenboxSiteInput[]) =>
  requestJson<OpenboxSiteLatencyRun>('/api/openbox/site-latency', {
    method: 'POST',
    body: JSON.stringify({ sites }),
    signal: AbortSignal.timeout(30000),
  })

// 链式代理编辑框的「测速 / IP 地区」:测框里填的这一份(没保存也能测)
export interface OpenboxChainLatencyPayload {
  link: string
  upstream: string
  testUrl?: string
  timeoutMs?: number
  // 面板设置里选的 IP 信息接口(排好序,后端只认白名单主机)
  ipUrls?: string[]
}
export interface OpenboxChainLatencyResult {
  // 上游此刻选中的节点
  via: string
  ok?: boolean
  ms?: number
  error?: string
  // 带了 ipUrls 才有:正文原样交回(最多 16KB),由前端按答话那一家的格式解析;全部失败时只有 error
  ip?: { ok: boolean; url?: string; body?: string; error?: string }
  // 测速实例回的其它字段(如 reason)后端没固定
  [key: string]: unknown
}
export const testChainLatency = (payload: OpenboxChainLatencyPayload) =>
  requestJson<OpenboxChainLatencyResult>('/api/openbox/chain-proxies/latency', { method: 'POST', body: JSON.stringify(payload) })

// 已保存节点的测速(代理页 / 订阅卡片):按节点名让服务端去测,优先交给内核,不用把含密码的节点配置送来送去。
// 和上面 testNodeLatency 是同一个接口,服务端按请求体里有没有 url / urls / content 区分:有 = 预览,没有 = 这里的 jobs
export interface OpenboxStoredLatencyJob {
  tag: string
  // 测速地址,不传用档案里的 testUrl
  url?: string
	// 是否记进延迟历史,默认记;传 false 只测不记
	record?: boolean
	// 可接受的 HTTP 状态码(对齐上游 v0.1.5xx):空 = 不校验,写法同组设置的 expectedStatus(200-399 / 204 / 200-204)
	expected?: string
}
export type OpenboxStoredLatencyResult = OpenboxLatencyResult
export interface OpenboxStoredLatencyResponse {
  // 顺序和请求里的 jobs 一一对应
  results: OpenboxStoredLatencyResult[]
  // 516:historyScope=batch 时只含本批变了的名字(完整样本列表);none 时没有 history
  history?: OpenboxLatencyHistory
  // 516:本次记录后的服务端历史版本 / 记录前的版本 / 本次回带的范围(batch|none;缺省为整份)
  updatedAt?: number
  previousUpdatedAt?: number
  historyScope?: 'batch' | 'none' | 'full' | string
}
// 516:节点批量测速的 historyScope(不传 = 整份;batch = 只回本批变化;none = 不回历史)
export type OpenboxLatencyHistoryScope = 'batch' | 'none' | 'full'
// 测速排队情况:手动测速开始前问一下内核前面有没有测速在排队(对齐 511 的 GET /nodes/latency/queue)
export interface OpenboxLatencyQueue {
  busy: boolean
  running?: number
  waiting?: number
}
export const fetchLatencyQueue = () => requestJson<OpenboxLatencyQueue>('/api/openbox/nodes/latency/queue')

export const testStoredLatency = (
  jobs: OpenboxStoredLatencyJob[],
  timeoutMs?: number,
  historyScope?: OpenboxLatencyHistoryScope,
) =>
  requestJson<OpenboxStoredLatencyResponse>('/api/openbox/nodes/latency', {
    method: 'POST',
    body: JSON.stringify({ jobs, ...(timeoutMs ? { timeoutMs } : {}), ...(historyScope ? { historyScope } : {}) }),
  })

// 带进度的版本:服务端回 NDJSON,每测完一批报一行 { done: [jobs 下标] },最后一行才是完整结果。
// onDone 拿到的下标是请求里 jobs 的下标,可以边测边把对应节点的延迟画出来
export const testStoredLatencyStream = async (
  jobs: OpenboxStoredLatencyJob[],
  onDone: (indices: number[]) => void,
  timeoutMs?: number,
  historyScope?: OpenboxLatencyHistoryScope,
): Promise<OpenboxStoredLatencyResponse> => {
  const response = await fetchServerApi('/api/openbox/nodes/latency', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/x-ndjson' },
    body: JSON.stringify({ jobs, ...(timeoutMs ? { timeoutMs } : {}), ...(historyScope ? { historyScope } : {}), progress: true }),
  })
  if (!response.ok || !response.body) {
    const data = await response.json().catch(() => null)
    throw new Error(extractErrorMessage(data) || `request failed: ${response.status}`)
  }
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  const state: { final: OpenboxStoredLatencyResponse | null } = { final: null }
  const handle = (text: string) => {
    if (!text.trim()) return
    const msg = JSON.parse(text) as { done?: number[]; error?: string; results?: unknown }
    if (Array.isArray(msg.done)) onDone(msg.done)
    else if (msg.error) throw new Error(msg.error)
    else if (Array.isArray(msg.results)) state.final = msg as unknown as OpenboxStoredLatencyResponse
  }
  for (;;) {
    const { value, done } = await reader.read()
    buffer += decoder.decode(value, { stream: !done })
    const parts = buffer.split('\n')
    buffer = parts.pop() ?? ''
    parts.forEach(handle)
    if (done) break
  }
  handle(buffer)
  if (!state.final) throw new Error('latency stream ended without results')
  return state.final
}

// 节点信息(服务端 panel/server/api/node-info.mjs):入口地址解析、出口 IP 归属和 Net.Coffee 风险评估。
export interface OpenboxNodeInfo {
  tag: string
  type: string
  protocol: string[]
  server: string
  port: number | null
  // 链式上游:这个节点经哪个节点去连
  detour?: string
  addresses: { v4: string[]; v6: string[] }
  // 入口 IP 的国家(服务端缓存里有才带;没有就再问 entry-country)
  entryCountry: string
  resolveError?: string
}

// 出口 IP 的风险评估(source 为 ip.net.coffee 时才有)
export interface OpenboxNodeRiskAssessment {
  // 滥用评分(0~1,越大越差);没有就看 abuseLevel
  abuseScore?: number | null
  abuseLevel?: string
  // HTTP 黑名单命中分(0~255)
  httpBlacklist?: number | null
  threats?: { label: string; severity: string }[] | null
  rpki?: string
  rpkiReported?: string
  vpn?: boolean | null
  proxy?: boolean | null
  tor?: boolean | null
  crawler?: boolean | null
}

export interface OpenboxNodeHumanTraffic {
  // 真人流量占比(0~100)
  human: number
  // asn-28d:按 ASN 近 28 天的统计;其它是按 IP 估算
  basis?: string
}

export interface OpenboxNodeExit {
  ok: boolean
  at: number
  ip: string
  ipv6: string
  location: string
  country: string
  asn?: string
  asnOwner?: string
  ipType: string
  proxyType: string
  // 信任分(0~100,越高越可信)
  trustScore: number | null
  registeredCountry: string
  native: boolean | null
  source?: string
  riskAssessment?: OpenboxNodeRiskAssessment
  humanTraffic?: OpenboxNodeHumanTraffic
  // 某一路没查到的来源,值是失败原因
  errors?: { netcoffee?: string }
  cached?: boolean
}

// refresh = true 跳过服务端缓存重新解析入口(?refresh=1)
export const fetchNodeInfo = (tag: string, refresh = false) =>
  requestJson<OpenboxNodeInfo>(`/api/openbox/node-info/${encodeURIComponent(tag)}${refresh ? '?refresh=1' : ''}`)
export const fetchNodeEntryCountry = (tag: string) => requestJson<{ ip: string; country: string }>(`/api/openbox/node-info/${encodeURIComponent(tag)}/entry-country`)
// Ping0.cc 对出口 IP 的共享人数区间、风控值和 IP 类型;error 为 'challenge' 表示 Ping0 要求人工验证
export interface OpenboxNodeSharing {
  range?: string
  risk?: { tier: 'neutral' | 'slight' | 'elevated' | 'extreme' | 'clean' | 'veryClean'; percent: number } | null
  ipTypes?: string[]
  error?: string
}
export const fetchNodeSharing = (ip: string, refresh = false, signal?: AbortSignal) =>
  requestJson<OpenboxNodeSharing>(`/api/openbox/node-info/sharing/${encodeURIComponent(ip)}${refresh ? '?refresh=1' : ''}`, { signal })
// refresh = true 跳过 6 小时缓存重新查(服务端 15 秒内的重复刷新仍按缓存答)
export const fetchNodeExit = (tag: string, refresh = false) =>
  requestJson<OpenboxNodeExit>(`/api/openbox/node-info/${encodeURIComponent(tag)}/exit`, {
    method: 'POST',
    body: JSON.stringify({ refresh }),
    signal: AbortSignal.timeout(60_000),
  })

// ===== 解锁检测(节点标签浮层的「解锁」页签,对齐上游 v0.1.511) =====
// 服务端经这个节点逐一探 12 个服务的首页,按 HTTP 状态判:yes / originals / restricted / banned / no / failed;
// detail 细分成 full / rate_limit / vpn / timeout。刷新跳过 30 分钟缓存(15 秒内的重复刷新仍按缓存答)。
export type OpenboxNodeUnlockStatus = 'yes' | 'originals' | 'restricted' | 'banned' | 'no' | 'failed' | 'untested'
export interface OpenboxNodeUnlockItem {
  id: string
  // 上游 v0.1.511 每条都带 name(固定英文品牌名)与 region(服务自己报的地区);
  // 526 起还带检测时间 at(未检测占位没有)
  name?: string
  status: OpenboxNodeUnlockStatus
  detail?: 'full' | 'rate_limit' | 'vpn' | 'timeout'
  region?: string
  at?: number
}
export interface OpenboxNodeUnlock {
  ok: boolean
  at: number
  cached?: boolean
  source: string
  streaming: OpenboxNodeUnlockItem[]
  ai: OpenboxNodeUnlockItem[]
}
export const fetchNodeUnlock = (tag: string, refresh = false, signal?: AbortSignal) =>
  requestJson<OpenboxNodeUnlock>(`/api/openbox/node-info/${encodeURIComponent(tag)}/unlock`, {
    method: 'POST',
    body: JSON.stringify({ refresh }),
    signal: signal ?? AbortSignal.timeout(55_000),
  })

// ===== 目标分流解锁调度(对齐上游 v0.1.514) =====
export interface OpenboxUnlockSchedulePolicyStatus {
  policyId?: string
  status?: 'active' | 'inactive_builtin' | 'inactive_manual' | 'blocked_no_match' | 'blocked_untested'
  logicalTarget?: string
  effectiveOutbound?: string
  filter?: string[]
  filterMode?: 'and' | 'or'
  matchedCount?: number
  totalCount?: number
  untestedCount?: number
  matchedNodes?: string[]
  untestedNodes?: string[]
  excludedManualLanes?: boolean
  updatedAt?: number
}
export interface OpenboxUnlockScheduleStatus {
  active: boolean
  running: boolean
  progress: { done: number; total: number }
  schedule: { intervalDays: number; startHour: number }
  lastRunAt: number
  nextRunAt: number
  dedupedNodes: number
  dedupedChecks: number
  correlatedHoldPlatforms: string[]
  lastError: string
  hotApplyPending?: boolean
  hotApplyState?: string
  policies: Record<string, OpenboxUnlockSchedulePolicyStatus>
}
export interface OpenboxUnlockScheduleRunResponse {
  ok: boolean
  reason?: string
  started?: boolean
  status: OpenboxUnlockScheduleStatus
}
export const fetchUnlockScheduleStatus = (signal?: AbortSignal) =>
  requestJson<OpenboxUnlockScheduleStatus>('/api/openbox/unlock-schedule/status', { signal })
export const runUnlockSchedule = (force = true, signal?: AbortSignal) =>
  requestJson<OpenboxUnlockScheduleRunResponse>('/api/openbox/unlock-schedule/run', {
    method: 'POST',
    body: JSON.stringify({ force }),
    signal,
  })

// ===== 节点质量(概览页「节点质量」卡,对齐上游 v0.1.391) =====
export type OpenboxQualityState = 'healthy' | 'down' | 'unknown' | 'stale'
export type OpenboxQualityGrade = 'pending' | 'attention' | 'fair' | 'good' | 'excellent'
export type OpenboxQualitySample = { at: number | string; value: number; failed?: boolean }
export type OpenboxQualityStats = {
  availability: number | null
  latency: number | null
  jitter: number | null
  download: number | null
  upload: number | null
  activeMs: number
  up: number
  down: number
  lastAt: number | string | null
  checks?: number
  // 上游 v0.1.490:最近一次带宽测速失败(与「从未测过」分开)。
  // 两者带宽项都按 0 分计入,但前者显示「带宽失败」、后者显示「未测带宽」。
  downloadFailed?: boolean
  // 511:评分带暂估标记(参与评分的指标缺测或样本不足 10 个)
  provisional?: boolean
}
export type OpenboxQualityNode = OpenboxQualityStats & {
  tag: string
  region: string
  protocol: string
  state: OpenboxQualityState
  score: number | null
  // 这次没测出新分数时沿用上一次的分,scoreAt 是那一次的时间
  scoreStale?: boolean
  scoreAt?: number | string | null
  downloadAt?: number | string | null
  inactive?: boolean
  charts?: { latency?: OpenboxQualitySample[]; bandwidth?: OpenboxQualitySample[] }
}
export type OpenboxQualitySubscription = OpenboxQualityStats & {
  id: string
  name: string
  mode: 'login' | 'subscription' | 'node'
  usable: number
  total: number
  failed: number
  unknown: number
  assessed: number
  coverage: number
  score: number | null
  // 覆盖率不足 80% 时沿用上一次的订阅整体评分,scoreAt 是那一次的时间
  scoreStale?: boolean
  scoreAt?: number | string | null
  grade: OpenboxQualityGrade
  provisional?: boolean
  // 最近 60 个订阅整体评分点(对齐上游 v0.1.510)
  scoreHistory?: { at: number; score: number; provisional?: boolean; failed?: boolean }[]
  bandwidthCount: number
  nodes?: OpenboxQualityNode[]
}
export type OpenboxNodeQuality = { subscriptions: OpenboxQualitySubscription[] }
export type OpenboxNodeQualityQuery = {
  allSubscriptions?: boolean
  search?: string
  details?: string
  nodePageSize?: number
  allNodes?: boolean
  node?: string
}
export const fetchNodeQuality = (query: OpenboxNodeQualityQuery, signal?: AbortSignal) =>
  requestJson<OpenboxNodeQuality>(
    `/api/openbox/node-quality?${new URLSearchParams(
      Object.entries(query)
        .filter(([, v]) => v !== undefined)
        .map(([k, v]) => [k, String(v)]),
    )}`,
    { signal },
  )

// 全部节点的分(对齐上游 v0.1.509 的 GET /node-quality/scores):一次给一张按节点名查的表,
// 不分页、不带图表。代理页 / 节点标签页只需要这几个字段,不用再按订阅逐条展开。
export interface OpenboxNodeScoreEntry {
  score: number | null
  scoreStale: boolean
  provisional: boolean
  downloadFailed: boolean
  state: OpenboxQualityState
}
export interface OpenboxNodeScores {
  at: number
  scores: Record<string, OpenboxNodeScoreEntry>
}
export const fetchNodeQualityScores = (signal?: AbortSignal) =>
  requestJson<OpenboxNodeScores>('/api/openbox/node-quality/scores', { signal })

// 511:单个节点的评分历史(节点标签浮层的「评分」页签,最多 10 条,新的在后)
export interface OpenboxNodeScorePoint {
  at: number
  score: number | null
  failed?: boolean
  provisional?: boolean
}
export interface OpenboxNodeScoreHistory {
  at: number
  history: OpenboxNodeScorePoint[]
  tag: string
}
export const fetchNodeQualityScoreHistory = (tag: string, limit = 10, signal?: AbortSignal) =>
  requestJson<OpenboxNodeScoreHistory>(
    `/api/openbox/node-quality/scores/history?${new URLSearchParams({ tag, limit: String(limit) })}`,
    { signal },
  )

// 概览页「硬件负载」和侧边栏用的系统资源快照:CPU(总 + 每核)、内存(总 / 可用 / 已用 / Open-Box 常驻)、活跃终端数
export interface SystemResources {
  // 采样时间(毫秒时间戳)。采集循环卡住超过 10 秒时上游给 null(连同 cpu 与 memory 一起清空)
  at?: number | null
  // usage 为 null = 刚启动、还没有可比的上一次采样(上游 v0.1.462 的第一次 tick 也是 null)
  cpu: { usage: number | null; cores: { id: string; usage: number | null }[] }
  memory?: {
    total: number
    available: number
    used: number
    openbox?: number
    openboxPanel?: number
    openboxKernel?: number
    openboxBridge?: number
  } | null
  // 拿不到终端来源时是 null(上游同样有这个键、值为 null)
  activeTerminals?: number | null
}
export const fetchSystemResources = (signal?: AbortSignal) =>
  requestJson<SystemResources>('/api/openbox/system/resources', { signal })

// ---- 连接页「改分流」:按目标(域名 / IP)查命中的目标分流,并在前置的目标分流里增删规则 ----
// 接口是 /api/openbox/profile/target-routing(上游 v0.1.423 起有):
// GET ?target=&type=&original= 查命中;GET ?target=&first=1 只取第一个命中;POST 加规则;DELETE 删一条命中的规则。
export type OpenboxTargetRoutingType = 'domain' | 'domain_suffix' | 'ip' | 'ip_cidr'

export interface OpenboxTargetRoutingPolicy {
  id: string
  name: string
  // 526:策略对应可探测出站(缺省用 name)
  probeOutbound?: string
}

export interface OpenboxTargetRoutingMatch {
  // policy = 目标分流自己写的条目(可删);ruleset = 来自规则集的条目(只读,请去规则集源头管理)
  source: 'policy' | 'ruleset' | string
  name: string
  policyId?: string
  type: string
  value: string
  outbound?: string
  removable?: boolean
}

export interface OpenboxTargetRoutingLookup {
  policies: OpenboxTargetRoutingPolicy[]
  matches: OpenboxTargetRoutingMatch[]
  // 按当前输入「添加」时会写进去的那一条(域名 / 后缀 / IP 段规整后的样子)
  addition?: { type: string; value: string }
  // 有规则集暂时核对不了,命中列表可能不全（511 固定字段）
  incomplete: boolean
  // 511 响应里的顶层 policyId 字段（当前为 null）
  policyId?: string | null
  // 526:连通性测试探测目标(域名或单个 IP;IP 段取不出单个地址时为空串)
  probeTarget?: string
}

// 增删之后的应用结果:没应用上(内核没跑 / 待重启)时界面提示「已保存,内核尚未应用」
export interface OpenboxTargetRoutingApplied {
  ok?: boolean
  skipped?: string
  pendingRestart?: { pending: boolean; reasons?: string[] }
}

const TARGET_ROUTING_URL = '/api/openbox/profile/target-routing'

export const fetchTargetRouting = (target: string, type: string, original: string, signal?: AbortSignal) =>
  requestJson<OpenboxTargetRoutingLookup>(`${TARGET_ROUTING_URL}?${new URLSearchParams({ target, type, original })}`, {
    signal,
  })

export const fetchTargetRoutingFirst = (target: string, signal?: AbortSignal) =>
  requestJson<{ name: string | null }>(`${TARGET_ROUTING_URL}?${new URLSearchParams({ target, first: '1' })}`, {
    signal,
  })

export const addTargetRouting = (target: string, type: string, policyIds: string[]) =>
  requestJson<{ applied?: OpenboxTargetRoutingApplied }>(TARGET_ROUTING_URL, {
    method: 'POST',
    body: JSON.stringify({ target, type, policyIds }),
  })

export const removeTargetRouting = (match: OpenboxTargetRoutingMatch) =>
  requestJson<{ applied?: OpenboxTargetRoutingApplied }>(TARGET_ROUTING_URL, {
    method: 'DELETE',
    body: JSON.stringify(match),
  })

// 526:目标连通性测试(POST /api/open/probe/url)。模式 full 才返回状态码/证书/非 TLS 等细节;
// 方法:https 用 TLS(只握手),http 用 HEAD;expected "*" 接受任意 HTTP 状态。
export interface OpenboxProbeURLItemResult {
  outbound: string
  resolvedLeaf?: string
  isDirect?: boolean
  ok?: boolean
  status?: number
  delayMs?: number
  error?: string
  blocked?: boolean
  certificateError?: boolean
  nonTLSResponse?: boolean
}

export interface OpenboxProbeURLResult {
  url: string
  mode: string
  results: OpenboxProbeURLItemResult[]
}

export const probeTargetURL = async (url: string, outbound: string, signal?: AbortSignal) => {
  const { results } = await requestJson<OpenboxProbeURLResult>('/api/open/probe/url', {
    method: 'POST',
    body: JSON.stringify({
      url,
      outbounds: [outbound],
      mode: 'full',
      requireLive: true,
      method: url.startsWith('https:') ? 'TLS' : 'HEAD',
      expected: '*',
      timeoutMs: 6000,
    }),
    signal,
  })
  return results.find((item) => item.outbound === outbound)
}
