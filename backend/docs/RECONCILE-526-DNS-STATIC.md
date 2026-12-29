# 526 DNS 页签对齐:静态预检表(462 / main / 526)

日期:2026-12-29
范围:「DNS」页签六块:DNS 劫持、DNS 上游、指定域名 DNS、DNS 重写、域名过滤、域名解析查询(含弹窗/按钮/下拉/状态/端口链路/三语)。
口径:462 明文 `E:/Projects/ref-v0.1.462/panel/server/**`;main 为 `panel/src/**` + `backend/**` 当前源码(12fe796c);526 为 `.5`(192.168.2.5,v0.1.526)运行态及 `panel/dist` 522–526 分块(`DnsPage-zV3IFWHW.js`)。
三语静态结果:526 语言包 2876 键;DnsPage 分块引用 i18n 键 229 个,main DNS 相关组件(views/DnsPage.vue、components/dns/*、kernel/DnsModeCard.vue、kernel/DnsRewriteCard.vue)引用 226 个,差的只有 `customDnsAdd`(例外 G)与 `label`/`table`(模板通用词);`cmp-upstream-i18n.py` 显示三语值差异只有已记录的例外 B/H 三条。526 的 520→521→523→524→526 五版 DnsPage 分块键与出现次数一致,ui512–526 未新增 DNS 页键。

| # | 项目 | 462 行为(文件:行号 / 函数) | main 现状(改前) | 预测 526 | 需要测的格子 |
|---|---|---|---|---|---|
| 1 | 1 DNS 劫持卡:标题与端口 | `engine/dns.mjs` DNS 入站 7853;`api/profile.mjs:181` 只收 off/hijack/dnsmasq | `DnsModeCard.vue:8` `dnsModeTitle` + `dnsModePort({port})`;端口取 `serviceStatus` 的监听端口 | 526 分块用 `dnsModeTitle`/`dnsModePort`,同卡同位置 | 两机标题文本/端口数字;sing-box 与 mihomo 下端口 |
| 2 | 1 DNS 劫持:模式下拉三项 | `api/profile.mjs:181` DNS_MODES=off,hijack,dnsmasq(默认 dnsmasq) | `DnsModeCard.vue:18-32` 下拉:`dnsmasq`(仅 dnsmasqAvailable 显示)、`hijack`、`off`;切换即 `patchProfile` 保存 | 分块有 `dnsModeDnsmasq`/`dnsModeHijack`/`dnsModeOff` 三键,同顺序 | 选项文案/顺序;dnsmasq 不可见条件(容器/非 OpenWrt);切换后保存与生效 |
| 3 | 1 DNS 劫持:模式说明与内核入站提示 | — | `DnsModeCard.vue:23,26` `NOTE_KEY[mode]` + `dnsModeUpstreamHint({addr})` | `dnsModeDnsmasqNote`/`dnsModeHijackNote`/`dnsModeOffNote`/`dnsModeUpstreamHint`/`dnsModeSaved` 均在分块 | 三种模式说明文案;`addr` 文本(mihomo/sing-box 各是什么) |
| 4 | 1 DNS 劫持:FakeIP 开关/网段 | 462 `engine/dns.mjs` fakeIpForProxy/fakeIpRange 校验(profile.mjs:184 等) | `DnsModeCard.vue:33-96`:开关 `dnsFakeIpTitle`/`dnsFakeIpNote`;`dnsFakeIpRangeLabel`/`Note`/`Save`/`Reset`/`Invalid`,默认网段按内核 198.19/198.18 | 分块同键 | 开关切换;空网段占位随内核变化;保存/重置/非法提示;输入框禁用条件 |
| 5 | 1 DNS 劫持:监听 53 | 462 `listen53` 只 systemd 可设 | `DnsModeCard.vue:99-114` `platform==='systemd'` 才显示 `dnsListen53Title`/`Note` | 分块同键 | 两机(OpenWrt)是否隐藏/显示正确 |
| 6 | 2 DNS 上游:列表结构 | `api/profile.mjs:188-211` direct/proxy + directExtras/proxyExtras + 端口/协议;`engine/dns.mjs` | `DnsUpstreamCard.vue`:直连/代理两侧,主+备,`wx` 上游 DNS 行,地区默认 `regionDnsDefaults` | 分块 i18n 键与 main 相同(`dnsUpstream*`) | 两侧行数/主备顺序/「上游 DNS」行文案/地区默认值(cn/intl) |
| 7 | 2 DNS 上游:添加弹窗 | 同上;`api/dns-upstream-test.mjs:112` upstream-test | `DnsUpstreamCard.vue`:添加弹窗(`dnsUpstreamAddTitle`),协议下拉、地址/端口、DoH/DoT 解析 DNS、校验、测试与保存按钮不置灰点击给提示 | 分块同键(`dnsUpstreamAddTitle`/`dnsUpstreamHttps`…/`dnsUpstreamInvalid*`/`dnsUpstreamTestOk/Failed`…) | 弹窗宽度/字段/默认端口/切换协议联动/错误提示/测试结果 |
| 8 | 2 DNS 上游:修改弹窗 | 同上 | `DnsUpstreamCard.vue`:修改(`dnsUpstreamEditTitle`),回填、同校验 | 分块 `dnsUpstreamEditTitle` | 回填值/改后保存/取消 |
| 9 | 2 DNS 上游:删除与恢复 | 同上 | `DnsUpstreamCard.vue:867+`:不能删光、cn 时代理至少留一、`dnsUpstreamDeleteConfirm`/`dnsUpstreamDeleteToWanConfirm`/`Removed`/`Restored` | 分块有同名确认键 | 确认框文案/按钮;删除后主备变化;恢复到上游 DNS |
| 10 | 2 DNS 上游:后端 4 个接口 | `api/dns-upstream-test.mjs:76-112` `/dns/wan`、GET/POST `/dns/region-detect`、POST `/dns/upstream-test` | `internal/api/dns/dns.go:43-52` 同四路由 | 526 二进制符号 `handleDNSWan/RegionDetect/UpstreamTest`(需核) | 四接口字段/状态码(cn/intl、非法协议、端口) |
| 11 | 3 指定域名 DNS:卡片 | 462 `engine/dns.mjs` domainUpstreams;`api/profile.mjs` 校验 | `DnsDomainUpstreamCard.vue`:总开关 `enabled===true`(缺省算关)、行、生效徽标(启用/无规则/待重启/已停)、空态 | 分块 `dnsDomainUpstream*`(Title/Description/Empty/Badge*) | 总开关、徽标四态、空态文案、行展示字段/操作 |
| 12 | 3 指定域名 DNS:添加/编辑弹窗 | 同上 | `DnsDomainUpstreamCard.vue:113+`:域名(逗号/顿号/空格/换行)、匹配类型下拉(w-32)、上游地址(默认端口按内核)、校验 `dnsDomainUpstreamBad*`、域名上限 | 分块 `dnsDomainUpstreamAddTitle/EditTitle/MatchType/DomainPlaceholder/SuffixPlaceholder/Server*/Bad*` | 弹窗字段/默认端口/校验提示/上限/保存 |
| 13 | 4 DNS 重写:卡片 | `engine/dns-rewrite.mjs:22-38`(端口 7854、上限 200、固定 TTL 60、两条默认规则) | `DnsRewriteCard.vue`:规则列表(源→目标域名/固定 IP、启用、备注、默认规则标识)、空态、应用后 `SavedLive`/`SavedRestart` | 分块 `dnsRewrite*` 同键 | 默认两条、列表字段/顺序、启用开关、保存后提示 |
| 14 | 4 DNS 重写:添加/修改弹窗 | `engine/dns-rewrite.mjs:83 validateDnsRewrite` | `DnsRewriteCard.vue`:弹窗 `dnsRewriteAddTitle`/`EditTitle`,源域名/目标域名/固定 IP(TagInput)、校验 `BadSource/BadDomain/BadAddress/Duplicate/AlreadyDefault` | 分块同键 | 弹窗宽度/字段/多地址输入/校验文案/默认冲突/修改回填 |
| 15 | 5 域名过滤:总卡与名单 | `engine/dns-filter.mjs:20-84`(filterSettings/validateDnsFilter)、`api/dns-filter.mjs:8` 路由 | `DnsFilterCard.vue` + `/api/openbox/dns-filter`(GET/PUT) + `/apply`:总开关、名单表(名称/URL/条数/更新时间/启用/编辑/删除/立即更新)、自动更新、保存与 `dfUpdating/dfApplied` | 分块 `df*` 键全在(`dfSaved`/`dfUpdateList`/`dfPreview`/…);main 同键 | 名单行、添加/编辑/删除、更新、保存/应用、busy/pending |
| 16 | 5 域名过滤:放行域名(0) | `engine/dns-filter.mjs:45 allowDomainCondition` | `DnsFilterCard.vue`:放行域名区,标题带计数 `dnsFilterAllowDomains({count})`,展开/收起、添加/删除、批量粘贴校验 | 分块 `dnsFilterAllowDomains`/`dfAllow*` | 计数显示(0)、展开区布局、添加/删除 |
| 17 | 5 域名过滤:名单预览 | `api/dns-filter.mjs:8` preview(`system/dns-filter-preview.mjs`) | `DnsFilterPreviewDialog.vue` + `GET /dns-filter/preview`:抓取列表、搜索、结果分页/筛选、错误提示 | 分块 `dfPreview*` 键 | 预览弹窗列/搜索/分页/错误提示 |
| 18 | 6 域名解析查询 | `api/dns-filter.mjs:8` records/summary;`system/dns-filter-observer.mjs`/`dnsmasq-query-log.mjs` | `DnsFilterRecords.vue`:查询记录表(时间/域名/类型/结果/来源)、搜索、结果筛选、分页、自动刷新;`connected/queryLog` 提示;后端 `/dns-filter/records` `/summary` | 分块 `dnsFilterRecords`/`dfQueryLog*`/`dfNoRecords`/`dfRouterSelf`/`dfRouterSource`/`dfLoading` 等在 | 表格列/搜索/筛选/分页/空态/未连接(无 dnsmasq 日志)提示/自动刷新;sing-box 与 mihomo |

说明:上表「预测 526」只来自静态(526 分块键集/字符串、`.5` profile 与 `/api/openbox/dns-filter` 只读 GET、526 符号表);逐格结果在真机对照(第 3 节)后回填。


## 3. 真机对照与修复记录（2026-12-29）

对照口径：`.5` = 上游 v0.1.526；`.6` = main（本轮新 dist 部署后，`/opt/open-box/panel/dist` 的 DnsPage chunk `DnsPage-tcCzzdPI.js`）；两台基线均为 `sing-box / dnsmasq / fakeIpForProxy=true / region=cn`。临时修改两机档案均即时还原并复核 `dns.mode=dnsmasq`、`fakeIpForProxy=true`、`sing-box running`、`pendingRestart=false`。

### 逐项结果（对应上表 #）

| # | 实测（.5 526 vs .6 main） |
|---|---|
| 1–3 | 标题 `DNS 劫持（DNS 端口:7853）` 两机一致；模式下拉三项 `DNSmasq 转发 / 防火墙劫持 / 禁用` 顺序一致；切 `off` 与切回 `dnsmasq` 后卡片说明、内核入站提示（`hostname:7853`，仅主机 IP 不同）、保存提示与「有改动要重启内核才生效(修改了 DNS 劫持方式)」标准提示一致；`off` 时隐藏 FakeIP 区一致。三语（zh-CN/en-US/zh-TW）页面卡片文本除下表状态差异外逐字一致。 |
| 4–5 | FakeIP 开关往返两机提示（`修改了 FakeIP 设置`）与控件禁用状态一致；网段默认占位 sing-box `198.19.0.0/16`、mihomo `198.18.0.0/16` 两机一致；非法网段 `PUT` 报错一致；OpenWrt 下「监听 53 端口」两机均不显示。 |
| 6–10 | DNS 上游卡片列表（直连/代理主备、上游 DNS 行、测试/修改分组/删除按钮）三语一致；添加/修改弹窗字段、协议联动、端口默认值、提示一致（本轮发现并修复 1 处 DoH 引导 DNS 显示差异，见下）；`GET /dns/wan`、`GET /dns/region-detect`、`GET /profile/defaults?region=cn|intl` 响应完全相同；`POST /dns/upstream-test` 9 组（缺 side、非法地址、非法协议、非法端口、UDP IP、TCP IP、wan、DoT 域名、DoH URL）状态码/响应字段/sing-box 与 mihomo 两内核下均一致（仅 ms 数值差）；16 组非法 profile `PUT`（mode/region/fakeIpForProxy/direct/directProtocol/directPort/directExtras/重复上游/fakeIpRange/domainUpstreams 空域名、wan、非法域名、rewrite 非法源与地址、filter 非法类型）两机返回 400 与文案逐字一致。 |
| 11–12 | 指定域名 DNS 卡片初始态、三语文本一致；添加/编辑弹窗字段、匹配类型/协议下拉、端口默认值、提示一致。526 弹窗里的 `添加 DNS` / 单条 `删除`（`customDnsAdd`，备用 DNS）按**例外 G** main 有意不做，不算缺失；另一端 `dnsDomainUpstreamAdd` 卡片按钮照常保留。526 的 `fallbacks` 校验属例外 G，main 不改该后端。 |
| 13–14 | DNS 重写卡片与两条默认规则一致；添加弹窗「另一个域名 / 固定 IP」切换后输入形态/提示一致；非法源域名保存时两机提示同为「查询域名不合法:写精确域名或 *.example.com。」；修改弹窗与卡片按钮三语一致。 |
| 15–17 | 域名过滤卡片三语、名单行、按钮、放行域名展开区（计数 0、提示、保存按钮）一致；添加/编辑/删除名单弹窗字段与确认文案一致；仅 `.5` 已缓存 anti-AD 名单显示 96,607 条/更新时间，`.6` 未下载显示 `—`/尚未下载，属设备状态差异。 |
| 18 | 域名解析查询卡片三语、筛选/分页下拉与按钮、空态一致；`GET /dns-filter`、`/summary`、`/records?search=&result=&page=1&pageSize=10` 两机响应相同（`.6` lists 为空是上述未下载状态）。 |

### 发现并修复：DNS 上游弹窗的「DoH/DoT 解析 DNS」显示口径

- 526 行为（`DohAddress` / `DnsUpstreamCard` 引用的 `dohAddress` 帮助函数 `needsDnsBootstrap`，DnsPage chunk 里调用点 `ot(protocol, server, port, dohPath)`）：只有 DoH / DoT 的地址主机是**域名**（非空且不是 IP）时才显示「DoH/DoT 解析 DNS」区、要求 bootstrap，并在保存/测试时带 `bootstrap`。`.5` 10 组输入实测：`https` 为空、`223.5.5.5` 不显示，`dns.alidns.com`、`https://dns.alidns.com/dns-query` 显示；`tls` 为空、`223.5.5.5` 不显示，`dns.alidns.com`、`tls://dns.alidns.com` 显示；`udp/tcp` 均不显示。
- main 修改前：`DnsUpstreamCard.vue` 本地 `needsBootstrap` 对 `protocol==='https'` 恒为 `true`，所以选择 DoH 时即使地址为空或填 IP 也显示引导 DNS 区、校验要求填它、保存时多带 `directBootstrap/proxyBootstrap`，与 526 不一致（同文件里已导入的 `@/helper/dohAddress` 的 `needsDnsBootstrap` 口径则与 526 一致，`DnsDomainUpstreamCard` 已在用）。
- 修复（仅前端）：`panel/src/components/dns/DnsUpstreamCard.vue` 删除本地 `dotHostOf`/旧 `needsBootstrap`，改为 `const needsBootstrap = (u: Upstream) => needsDnsBootstrap(u.protocol, u.server, u.port, u.dohPath)` 并从 `@/helper/dohAddress` 导入 `needsDnsBootstrap`。修改后重新 `npm run build` 部署 `.6`：上表 10 组输入在 `.5`/`.6` 的弹窗文本、输入框、select 完全相等；`dns-modal-tour` 的 DNS 上游弹窗 4 个协议步骤 `diff=0`。

### 例外与状态差异（非缺口）

- **例外 E**：`.6` 多出的「不进 FakeIP 的域名」卡（`fakeIpFilter`）是 main 有意保留；526 页面没有，sing-box 不下发 fake-ip-filter 属预期。
- **例外 G**：指定域名 DNS 弹窗 526 有 `添加 DNS`（`customDnsAdd`，aria-label 同键）与多上游行的 `删除`（`fallbacks`）；main 三语无此键、单条 DNS，**未补**，核对键集时已从缺失剔除。
- **设备状态**：`.5` 的 `GET /profile` dns 子树带旧档案遗留默认 `domainUpstreams`/`fakeIpFilter`/`filter`（`.6` 未设置前不出现）；`.5` 已下载 anti-AD 名单（`/dns-filter` 的 `lists.anti-ad.count=96607`），`.6` 的 `lists={}`；两机主机 IP `192.168.2.5`/`192.168.2.6` 在提示文案中的差异。均非代码差异。
- 临时状态核对中曾用 `PUT {dns:{domainUpstreams:{...}}}` 验证无 bootstrap 的 DoT 规则，两机均 200 且规整后规则一致；随后 `.5` 恢复 `{enabled:false,rules:[]}`、`.6` 删除该键，均回到基线。

### 本地与真机验证

- 三语：`verify-i18n.py --upstream E:/tmp/up526-i18n` 通过（main 2793 / 上游 2876 键，缺键全在例外 A~H 前缀）；`cmp-upstream-i18n.py` 仅既有例外值差；`DnsPage` 分块 520→526 非混淆字面量一致。
- 前端：`npm run type-check` 通过；`npm run build` 通过（635 个 `.gz`）；`git diff --check` 通过。
- 真机：`.5`/`.6` 两内核（sing-box、mihomo）下 DNS 页三语卡片对比、zh-CN 全部弹窗与交互对比（模式/FakeIP 往返、上游协议 tour、重写类型切换与非法保存、域名上游/过滤弹窗）除例外 E/G、列表下载状态、主机 IP 外无差异；测后两机内核均切回 `sing-box`、`dns.mode=dnsmasq`、`fakeIpForProxy=true`、`pendingRestart=false`。
