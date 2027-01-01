# 对上游的真机比对结论(v0.1.462 / v0.1.509 / 自研)

本文件是从 `HANDOFF.md` 第八·五~八·十一节及其后两节**原样迁出**的内容:真机比对得到的上游行为、已修的偏差与取证依据。
写代码前先看相关一节,别再凭 462 的 Node 明文猜 509 的行为。

注意:
- **2026-12-14 校正**:静态键集/清单的非例外差集为 **0**；但真机行为复核发现部署路径仍有差异，不能据此写成“全面对齐”。订阅分享已对齐，部署盯防/熔断仍按本文件末尾「2026-12-14」节和 `STATUS.md` 为准。
- 迁出时**没有逐条核对是否已被后续提交处理**。其中「待决策 / 仍未对齐 / 留给维护者」一类表述,以 `git log` 与 `STATUS.md` 的待办为准,不代表现状。
- 规则与例外以 `ALIGNMENT.md` 为准,这里只放观察到的事实。
- 下一步是逐节瘦身:只留「结论 + 依据」,删掉过程叙述。

# 八·五、真机比对结论(2026-12-09:v0.1.462 / v0.1.509 / 自研)

方法:154 条路径 × GET/POST/PUT/DELETE/PATCH × 有无会话 = 924 格,三台机各打一遍,只比状态码;
已登录 GET 另比响应体。脚本与原始结果在 `E:/Projects/_probe3`(`probe_matrix.py` / `matrix.json`)。

**462 vs 509**:924 格里 34 格不同,**全部**落在「静态回落 / 守卫 / 路由存在性」上,业务路由零差异。
已登录 GET 的 154 条路径状态码与响应体**逐条相同**。

**自研 vs 509**:0 处真差异(唯一一格是 .5 被连续错密打成 `429 ACCESS_LOCKED`,自研同样有限流)。

以下是 509 的实际行为,写代码前先看这一段,别再凭 462 的 Node 明文猜:

- 路由层方法不匹配 = **404 纯文本** `404 page not found\n`(19 字节、无 `Allow`),不是 405。
- 守卫只拦 `/api/` 前缀:`/api` 本身全方法通(回落入口页)。豁免集合只有 health / status / setup。
- 静态回落是**无条件**的:缺失资源、非 GET 方法、`/sub/<token>` 非 GET 全回 200 + index.html(462 是 404)。
  例外是显式 `/index.html`:GET 与 PUT/DELETE/PATCH 都 **301 到 `/`**(查询串保留),只有 POST 回 200。
- `POST /api/auth/login` 空体 / 坏 JSON = 401 `ACCESS_PASSWORD_INVALID`(当空密码试一次、计入失败次数),不是 400。
- `POST /client/v1/{rid}/pair`(与 `share/{sid}/pair`)空体 = 404 `{"error":"unpaired"}`:先认路由器,再管请求体。
- 非 POST 的 `/api/auth/change-password` 落到路由层 = 404 纯文本(509 的 auth 组不在会话中间件下,改密由处理函数自查)。
- `client-config/file` 与 `client-app/egress-country` 是 **POST-only**,GET 回 404 是正常,不是路径不存在。
- `POST client-app/share-codes`:请求体任何问题(空体 / 坏 JSON / `links` 非对象 / **超 64 KiB**)一律
  400 `{"error":"links required"}`,不区分原因、不回 413;**没有条数上限**(65 条、1000 条都 200)。
  `rotate` 不存在的服务器 = 404 `{"error":"not found"}`。
- `/api/controller*` 代理失败 = 502 `{"message":"<底层错误原文>"}`(462 明文是 `t.status(502).json({message:l.message})`)。
  内核没起时前端会刷出一片 502,属正常。

**egress 自动探测**:509 面板 09:25 启动、`at` 是 09:26 → `isDue` 为真时启动后等 60s 补跑一次
(`NewTimer` 常量 `0xdf8475800` = 60s,已反汇编确认)。之后只读轮询 72 分钟 `at` 未动,后台 ticker 周期
(`+0x2a0` 字段)没取到常量 → **间隔未确认,不实现后台循环**,只保留 POST 触发即刷新(与 462 相同)。

**egress 周期:查清了,是「没有周期」(2026-12-09 收尾)**。给 `_dis509` 加了 `--callers=<地址>`(扫 .text 里
所有 CALL 到该地址的指令并标出所属函数)与 `--leas=<地址>`(扫 LEA 取方法值 / 函数指针的位置),扫出 509 里
**全部 14 处 `time.NewTicker`** 调用点:corewatch.Run、probe.waitListening、bandwidth.Loop、
subs.Scheduler.Run、singbox.FlipSyncer.Run、dnsqlog.flushLoop、latencyhistory.Collect、
nodequality.Run(×2)、routetest.confirmEstablished、sysres.Start.func1、traffic.Collector.Run、
update.Scheduler.Run、main.newApp.func159.2。**没有一处碰 clientapp / egress**;`DetectEgressCountry` 的直接
调用者是 0 个(只有 `api/clientapp.Register` 用 `-fm` 方法值挂成 HTTP 处理函数),`cachedEgress` 的唯一调用者
是 `(*Service).Info`。→ 509 的 `egressCountry.at` **只由 `GET/POST /api/openbox/client-app/egress-country`
按需推进**,没有后台循环;`+0x2a0` 那个「周期字段」在 509 里不存在赋值点。
**只读轮询 128 次 / 3 小时 0 分(`egress_at.log`,1796790528→1796801346)`at` 恒为 1796790508990 不变**,两路对上。
main 的形态(egress.go 只在 DetectEgressCountry 里写 At)与之一致,**不需要实现后台循环**。
仍缺的是 509 的「启动后 60s 补跑一次」:main 没有这个启动补跑(`60s` 的 NewTimer 在 main 里没有对应物)。
补跑时 `isDue` 的判定口径没取到(只有时间戳巧合 + 常量两条证据),**先不做,标疑问**。

**FakeIP(sing-box 侧全部实测,2026-12-09)**:
- 同一份档案(FakeIP 开、网段留空)`.5` 与 `.6` 产物一致:`dns.servers` 有
  `{"type":"fakeip","tag":"dns-fakeip","inet4_range":"198.19.0.0/16"}`,14 条带 `dns-fakeip` 的逻辑规则,
  `experimental.cache_file.path` 形如 `…/cache.db.fakeip-198_19_0_0_16_fc00___18` 且 `store_fakeip:true`。
- 网段跟着档案走:`/15` → `inet4_range` 与 cache 文件名一起变(`…_15_…`),`198.20.0.0/16` → `…/16` 且文件名换。
- 关 FakeIP:`cache.db`、`store_fakeip:false`、没有 fakeip server / 规则;路由规则条数不变(43)。
- 保存只存档案(200,24ms),产物不动,`pendingRestart.details=["dns_fakeip"]`;`POST /deploy`(200,10.8s)才生效。
- 非法网段(`/14`、`/25`、IPv6、`abc`、无掩码)一律 400 +
  `dns.fakeIpRange 只能是掩码 /15~/24 的 IPv4 网段(例如 198.20.0.0/16),留空用内核默认`;留空存 `''`。
  前端 `dnsFakeIpRangeInvalid` 三语与上游逐字相同(相关 17 键三语全一致)。
- **mihomo 侧修了一个 bug**:`fake-ip-range` 原来写死 `198.18.0.1/16`,档案 `dns.fakeIpRange` 在 mihomo 下等于无效
  (真机 `.6` 设 `198.20.0.0/16` 后产物仍是 `198.18.0.1/16`)。按上游反汇编
  `internal/kernel.MihomoFakeIPRangeOption`(`%s/%d` + 网络地址 +1,失败回落字面量)改成
  `mihomoFakeIPRange()`;测试 `TestMihomoFakeIPRangeFollowsProfile`(11 例)、
  `TestBuildDNSConfigUsesProfileFakeIPRange`。**mihomo 的 FakeIP 开/关与 DNS 联动仍只验了网段,没逐项比产物**。

**导入码**:代码与后端测试都是 `v=2&p=<nonce>`(`clientfile.go`),`.5` 弹窗读到
`v=2&r=…&n=…&lan=192.168.2.5&port=3036&p=2f0a85…`。`.6` 弹窗显示 `v=1&t=undefined&k=undefined` 是因为设备上跑的是
`built_at 2026-12-08T14:19:57Z` 的包,早于修复提交 `1bfe4e19`(2026-12-09 10:41)—— **属构建产物过期,代码已对**;
顺手删掉了 `clientfile.go` 里那段说「v=1 带 t/k」的自相矛盾注释。

**regions 逐键对照(`GET /client/v1/{rid}/regions`,测速设置没有面板卡片,只能用这个接口比)**:
`testSettings` **完全一致**;`testSites`、`nodes`、`groups` 结构一致。差异三处:
1. `server` 段形状不同 —— 509 是 `{name, region:"CN", regionAuto:true, icon:"", iconSvg:"", regionSvg:"<embedded 国旗 svg>"}`,
   main 是 `{serverInfo:{}, detectedRegion:"US"}`。**main 这边是照 client-app/info 的 serverInfo 猜的,口径不对**。
   要补 `regionSvg` 得从面板 dist 的 `assets/<cc>-<hash>.svg` 取(509 就是这么发的:59 个国旗文件,
   main 的 `panel/src/assets/flags` 只有 53 个),实现前先定「国旗 SVG 从哪来、缺的 6 面怎么补」。
2. `groups[].rules` 509 **多一条 LAN 网段直连** `{"type":"ipcidr","value":"192.168.2.0/24"}`(每个分组第 0 条)。
3. `version` 是 groups 的摘要,不同属正常;`background` 是状态(没设背景图就是 null)。

**共享码(在自研机 .6 上实测,项 4)**:档案加一台 `{"id":"s1","name":"测试共享","protocol":"mixed","port":7080}` →
`POST /api/openbox/client-app/share-codes` 200 `{"s1":{pairCode:"<4 位>", gen:"0000000000000001", sealed:"{kdf:{alg:pbkdf2-sha256,iterations:200000,salt:…},data:…}"}}`;
`GET regions` 的 `nodes` 变成 `[{"id":"s1","name":"测试共享","g":"0000000000000001"}]`;
`POST …/share-codes/s1/rotate` 200 `{pairCode:"<换了一个>", gen:"0000000000000002", server:{…}, applied:"saved"}`。
取回 `GET /client/v1/share?sid=s1&g=<代数>` 在设备上两代都 404 —— 仍是旧包(`state.Config` 与 `Shares` 的
写入口径在 `2026-12-08` 那版之后改过),仓库里的 `public_e2e_test.go` 覆盖了 200/404 两条路径。测完已恢复
`servers:[]` 并 `POST /deploy`(200 `{"ok":true,"stage":"running"}`,`pendingRestart` 回到 false)。
**三语显示**由键集核对覆盖:share* 相关键三语与上游零差异。

**三语键集重算(期望集 = 上游 − A/C/D/G + E)**:上游 2491 键 / main 2468 键 / 期望集 2414。
- 上游有 main 缺 **58**:`quality{Health,NodeDownload,Status,ColTime}`(4)、`nodeTip*`(9)、`nodeUnlock*`(16)、
  `icon{Igoutu,Iconify,Custom}*` 等图标库 26、`customDnsAdd`(G 类,多 DNS 列表整体不做)、`unitSecond`、`chainProxyEmptyHintSuffix`(B 类,有意不引用)。
- main 有上游无 **1**:`uptimeUnderMinute`(上游只有 `kernelUptimeLabel`,不足 1 分钟没有专门文案)—— 这是 main 自有键。
- 共有但值不同 **2**:`subscriptionEmptyHint`、`chainProxyEmptyHint`,**都是 B 类**(main 有意不显示「安格超市」链接)。
（2026-12-10 之后:`chainProxyEmptyHintSuffix` 按 B 类保留、只是不引用,不再算缺;`customDnsAdd` 归入 G(添加自定义 DNS / 备用 DNS 整体不做),按前缀从缺失中剔除。当前差集以 `verify-i18n.py` 的输出为准。）
除掉 B 类后**值差异为 0**。那 57 个缺失键对应**两整套上游功能**,不是接口小缺口:
节点评分/解锁检测(`node-quality/scores` 与概览节点卡片的评分/解锁/风险 tab)、图标库在线搜索
(`icons/custom` + igoutu/iconify)。**都不属 A/C/D/E,按口径该对齐;量级是两个子系统。此项已于后续处理:节点评分/解锁/图标库已补齐,当前非例外差集 0(见 `STATUS.md`)。**

**同期发现、已实测但没实施的 core 差异**(sing-box 产物 byte 级):509 的 `route.rules` 45 条、main 43 条,差的正是:
1. `{"action":"reject","ip_cidr":["198.18.0.0/16","2001:2:0:8000::/49"]}`,位置:tun 防回环 reject 之后、
   `ip_is_private` 之前;档案里搜不到这两个网段 → 上游写死。
2. `{"domain":["ghfast.top","gh-proxy.com","gh.llkk.cc"],"outbound":"直连"}`,位置:「订阅和节点站点直连」那条之后、
   站点集之前;DNS 侧对应 `{"domain":[…同上…],"server":"dns-direct"}`,位置:`obnode-direct` 那条之后。
**当时没实施的原因**:core 的 `testdata/route_golden.json`(1000 条)与 `dns_golden.json` 是 462 的 JS 生成的金标准,
插这两条规则会让 route 金标准**整批**不一致;按既有做法只能加「跳过判定」,那等于把 1000 条 route 回归全部跳过,
代价不可接受。要动就得先定「金标准要不要按 509 重建」——**已定并按 511 处理:reject 网段、ghfast 直连、domain_resolver 均已纳入,见 `STATUS.md` 待办 2。**
另外 `.5` 的 DNS 比 main 多一条 `dns-rewrite` 规则(googleapis.cn/google.cn),那是**档案状态**差异
(`.5` 的 `dns.rewrite = {initialized:1, rules:[2 条默认]}`、`.6` 是 `{enabled:false, initialized:0, rules:[]}`),
不是代码差异;上游首次运行会种两条默认重写规则,main 的默认档案没种 —— 这条单列。

**双内核真机**(自研机实切):`kernel/switch` 两向都成功,mihomo 产物过 `mihomo -t`。
E 类「不进 FakeIP 的域名」**只在 mihomo 生效**(出现在 `fake-ip-filter` 头部);sing-box 的 `config.json`
里一条都没有 —— `core/internal/routing/dns.go` 没有 fakeIpFilter 概念。**口径已定:sing-box 不渲染 fake-ip-filter,属例外 E,不是缺口。**
四条回归测试落点:节点端口 sing-box = `core/internal/config/nodeport_e2e_test.go` 的 `TestNodePortsEndToEnd`
(入站 + inbound 路由规则 + 排在 `action:sniff` 之后),mihomo = `backend/internal/mihomo/buildconfig_test.go` 的
`TestBuildConfigNodePortsEndToEnd`(listeners 段);fakeIpFilter sing-box = 新增
`core/internal/config/fakeipfilter_singbox_test.go` 两条(产物里一条都不出现 / 开关两份 config 逐字节相同),
mihomo = `fakeipfilter_test.go`(黑/白/规则三模式 + 顺序 + 去重)。前端置灰在
`panel/src/components/dns/DnsFakeIpFilterCard.vue` 的 `notMihomo`(内核是 sing-box 时整卡 inert)。



**发布流水线的 arm64 规则库编译**(Release (backend) #48,`c12ffce`):Package (amd64) 绿、Package (arm64) 红,
失败在 `Build package` 的最后一句「找不到可执行的 sing-box,也没有可用的内核源码」。链路是这样:
1. arm64 任务命中内核二进制缓存(`sing-box-<指纹>`,指纹含 arch,所以复用的是 arm64 ELF),`reuse_kernel`
   直接拷走、**不解源码**;
2. 规则库那一步要跑 `sing-box rule-set compile`,需要一个**本机能执行**的 sing-box。x86 runner 跑不了
   arm64 二进制,脚本按设计退回「用内核源码现编一个本机的」;
3. 可源码根本没解包 → 两个来源同时为空 → die。amd64 之所以绿,只是那份二进制在 runner 上直接能跑。

修两处:
- `backend/packaging/build-kernels.sh`:`reuse_kernel sing-box` 命中后试跑一次 `$OUT/sing-box version`
  (不是看权限位),跑不了就 `prepare_singbox_tree` —— **只解包不编译**,把「编本机版」留给规则库那步。
- `backend/packaging/build-geodata.sh`:把「找可执行 sing-box / 编本机版」整段从「取源码」之前挪到
  **geodata 缓存判断之后**。缓存命中时(`REF` 相同、`.srs` ≥1000 份)本来就不需要 sing-box,
  原来却先 die 在找内核上,多了一层没必要的失败面。

本地实测(Windows/amd64 上跑 arm64 目标,等价于 CI 的交叉场景):第一次 `build-kernels.sh arm64 … sing-box`
19s 命中复用并打出「复用的 sing-box(arm64)在这台机器上跑不了,解一份源码给规则库编译用」;
随后 `build-geodata.sh arm64 … geosite-cn` 50s 走「改用内核源码 source-bundle 编一个本机的」,
产出 `geosite-cn.srs`(434275 字节,`SRS` 头自检通过)。指纹与 CI 一致(arm64 `11737994019a9626`)。

## 八·六 mihomo 侧 FakeIP / 代理服务器解析对齐（v0.1.509 真机）

三台设备都切到 mihomo 后,取 `.5`(509)、`.7`(462)、`.6`(自研) 的 `/opt/open-box/etc/mihomo.yaml` 逐段比:

- **462 与 509 的 mihomo 产物只差 3 条**:`rules` 里 `DOMAIN,ghfast.top|gh-proxy.com|gh.llkk.cc,DIRECT`
  与 `fake-ip-filter` 里同样三条 `real-ip`;其余(dns 段、proxies、groups、fake-ip-range 198.18.0.1/16、
  nameserver-policy 90 vs 87 条中的共有键)完全一致 → 462 与 509 在 mihomo 侧口径一致,ghfast 是 509 新增。
- **自研三处偏离**(真机 `.6` 产物):`proxy-server-nameserver` 写成了代理 DNS(`tcp://1.1.1.1:53#RULES`),
  上游是直连 DNS 原样 `udp://223.5.5.5:53`;代理服务器域名一条都没进 `fake-ip-filter`(上游 11 个域名全在,
  按 proxies 顺序 `DOMAIN,<host>,real-ip`);ghfast 三条缺失。
  已修:`proxy-server-nameserver` 改用直连上游、`BuildDNSInput.ProxyHosts` 收集 proxies 的域名型 server
  去重后写进 real-ip 段、补 ghfast 三条;新增 `proxyhosts_test.go` 两条断言,`dnsconfig_test`/`fakeipfilter_test`
  的期望随之补上 ghfast。
- **真机复验**(`.6` 换新 panel → `POST /deploy` 200「已应用并正常运行」):`proxy-server-nameserver` 变成
  `["udp://223.5.5.5:53"]`;代理域名覆盖 0/11 → **11/11**;real-ip 18 条 vs 上游 22 条,差的 4 条是
  `.6` 档案 `dns.rewrite` 没种默认两条(状态差异,见八·五待决策 6)+ 上游自己的两个节点域名(订阅不同)。
- **当时仍未对齐(核心侧;后续已按 511 纳入,见 `STATUS.md` 待办 2)**:509 在 sing-box 写死的 `{"action":"reject","ip_cidr":
  ["198.18.0.0/16","2001:2:0:8000::/49"]}`(route 第 6 条)、ghfast 直连(route 第 9 条 + dns 第 4 条
  `→dns-direct`),以及每个出站挂 `domain_resolver: dns-sub-<hash16>`(509 有 53/71 个出站带,
  dns.servers 里多一台 `{"type":"udp","server":"223.5.5.5","tag":"dns-sub-…"}`)。
  这三处一改就会打翻 `route_golden.json`/dns 金标准/`TestMihomoRules*`(全是 462 口径),要动必须先重建基线。

## 八·七 策略 / 节点页签的组卡片标题：桌面端恒用大图标（v0.1.509 真机）

用户报「509 的策略、节点页签卡片是大图标,main 是小图标」。用 `.5`(509)、`.7`(462) 的 dist 逐块比,
再在 `.6` 上用 CDP 量 DOM,结论:

- **上游 462 与 509 一致**,两版都不需要再分。`ProxyGroup` 组件的 chunk 里**只有一套标题布局**
  ——`class:"relative flex items-center gap-[var(--app-card-space)]"` + 图标容器
  `class:"flex shrink-0 items-center justify-center overflow-visible"`,图标尺寸 `Math.max(iconSize,46)`,
  没有小图标分支。`use-large-proxy-group-icon` 这个设置在设置页照旧存在、默认 `false`、键名不变,
  但它**不决定组卡片的布局**。
- 真正用到「`!isMobile || 开关`」的只有**嵌套组** `ProxyEmbeddedGroup` 和故障转移页签标题
  `FailoverLaneDetail`(`runtime-streams` 里 `TR=computed(()=>!ve.value||d0.value)`,`ve` 是
  `matchMedia("(max-width: 768px)")`,与 main 的 `isMiddleScreen` 同口径),两版相同。
- **main 的偏离**:`ProxyGroup.vue` 自己保留了大图标 / 小图标两套布局,并且两套都由开关决定,
  开关默认 `false` 就落到小图标 → 桌面也画 24px 小图标。
- **改法**:`store/settings.ts` 新增 `largeProxyGroupIcon = computed(() => !isMiddleScreen.value ||
  useLargeProxyGroupIcon.value)`(留给嵌套组/故障转移页签);`ProxyGroup.vue` 默认恒大图标,
  加 `compactIcon` prop 给连接详情(`ConnectionDetails.vue`)、规则卡片(`RuleCard.vue`)两处调用,
  这两处行为与改前完全一致。范围只落在策略 / 节点两个页签,其他页签不动。

真机复验(`.6` 换新 dist,`panel/dist` 外置目录,`dist.bak-20261209` 留底),用 CDP 量同一台机器与 `.5`:

| 指标 | `.5`(509) | `.6`(改后) |
| --- | --- | --- |
| 组图标 `img` | 46×46 @ (288, 81) | 46×46 @ (288, 81) |
| 卡片周期(相邻图标 y 差) | 112px | 112px |
| 标题 / 类型 / 当前节点字号 | 16/24 · 12/16 · 14/20 | 16/24 · 12/16 · 14/20 |

三语文案(采用大图标 / 採用大圖示 / Use large proxy group icons 等三条)main 本来就与上游逐字相同,未改。

## 八·八 版本号来源：读安装根的 meta.json（v0.1.509 真机）

用户报「概览顶栏和后端设置标识行的版本号,刚装时正常,过一阵变成只显示 Open-Box / Open-Box dev」。

**上游的做法(462 与 509 一致,不需分版本)**:版本号与构建时间都在安装根 `/opt/open-box/meta.json`
(`version` / `builtAt`),跟此刻跑的二进制怎么编出来的无关。实测三台:

| | `meta.json` | `/api/openbox/update/status` | `activation.defaults.left` |
| --- | --- | --- | --- |
| `.7`(462) | `v0.1.462` / `2026-11-19T15:25:16Z` | 逐字相同 | `Open-Box v0.1.462` |
| `.5`(509) | `v0.1.509` / `2026-12-04T10:01:22Z` | 逐字相同 | `Open-Box v0.1.509` |
| `.6`(main,修前) | `v1.1.524` / `2026-12-09T08:26:38Z` | **`dev` / 空** | **`Open-Box`** |

两台上游的 `bin/` 里都没有后端二进制(462 是 Node、509 是 go-static 的 `openbox-panel`),
说明它不靠「二进制自带版本」。**main 的偏离**:`version` / `builtAt` 是编译期
`-ldflags "-X main.version=..."` 注入,`build-package.sh` 会注入、`backend.yml`(开发构建)注入的是
`dev-<sha7>`,而**本地 `go build`、手工替换二进制、或升级只换 bin 都会掉成 `dev`** ——
于是面板顶栏、后端设置标识行、组件更新页一起显示 dev,连「检查更新」也因为 `ParseVersion("dev")`
不成立而没法比版本。`.6` 上当时跑的就是 18:01 换上去的本地构建(vcs.revision=adc35e96,无 ldflags)。

**改法**:
- 新增 `internal/release/meta.go`:`release.MetaName` + `ReadMeta(installRoot)`,读不出一律 ok=false。
- `cmd/openbox-backend/main.go` 新增 `installedVersion(installRoot)`:meta 优先,没有才回落编译注入;
  `newApp` 里算出 `appVersion/appBuiltAt`,server / clientapp / diagnostics / update / activation 五处统一用它。
- 升级提交(`internal/update`):`replaceList` 只换目录,`meta.json` 一直没被换过 → 加 `replaceFiles`,
  `planCommit` 追加文件条目(两步 rename 对文件同样适用),否则升级完成后版本号会停在旧版;
  `extract.go` 的扁平包识别名单里补上 `meta.json`,免得它被当成外层目录。
- 测试:`meta_test.go`(正常/去空白/缺失/坏 JSON/空版本)、`commit_test.go` 加「换 meta.json + 能回滚」
  与「包内没 meta.json 时不凭空造条目」两条。

**真机复验**(`.6` 换成**故意不带 `-X main.version`** 的本地构建,证明不再依赖注入):
`update/status` → `"version":"v1.1.524","builtAt":"2026-12-09T08:26:38Z"`;
`activation.defaults.left` → `Open-Box v1.1.524`;两个页面截图均显示版本号
(概览 `Open-Box v1.1.524`,后端设置 `OPEN-BOX v1.1.524`)。旧二进制留底
`bin/openbox-panel.bak-before-meta`。

## 八·九 “检查更新”弹「启动更新失败/无响应」：20 秒看门狗误判（v0.1.509 真机）

用户报：LuCI 里点「检查更新」，弹窗说「更新未能启动,20 秒内没有任何响应」。
真机（`.6`）查下来是两层，得分开看。

**表层（环境，不是代码）**：`.6` 当时选中的节点 `🇺🇸美国01-拉斯维加斯`(anytls
16.106.37.201:4725) 已经连不通，整机出网全挂（`curl` 到 gstatic / api.github.com 全 000），
所以 `update.sh` 下不到 `SHA256SUMS`。脚本本身是对的：它 `die` 出
「下载校验文件失败(或其中没有 openbox-v1.1.525-linux-amd64.tar.gz)…现有安装未改动。」
同网段另一个节点 42.200.177.31:24484 TCP 44 ms 就通，`.5`(509) 也是同样出不去。

**深层（代码，真 bug）**：`update.sh` 在「取脚本 → 预检 → 取校验文件」这整段里阶段一直是
`starting`，而且取脚本结束后还写过一条**空 message** 的 `stage=starting`，之后 20 多秒一个字
都不刷新。LuCI 的 `STARTING_STUCK_TIMEOUT_MS = 20000` 只看 stage，于是第 20 秒判「没启动起来」，
`handleStartingStuck()` 把 `finished` 置真、换了弹窗，脚本随后真正报的错被吞掉 —— 用户看到
的永远是「无响应」，永远看不到「下载校验文件失败」。

真机复现（`.6`，断网时每个源 ~5s）：

```
t=1  starting 正在获取最新升级脚本(GitHub 直连)
t=11 starting 正在获取最新升级脚本(ghfast.top)      …每 5~6s 换一个源
t=19 starting 正在获取最新升级脚本(gh.llkk.cc)
t=24 starting （空 message，从这里开始 23 秒不动）
t=46 failed   下载校验文件失败(…)                     ← 真结论，但第 20 秒就被盖掉了
```

**462 与 509 在这件事上没有差别**：`isUpdateStartStuck()` 与 `update.sh` 的阶段写入序列逐字
相同（两版差异只在渠道：462 有下拉框，509 改成自动选源，main 已是 509 口径）。所以这是上游
共有的缺陷，main 修的是「误报」，不是把对齐口径改回去。

**改法**：
- `scripts/update.sh`：新增 `status_note()`（只改 message、不推进 stage）；把取脚本之后那条
  空 `starting` 改成「正在预检环境」；`ensure_dependencies()` 开头刷「正在检查系统依赖」；
  `fetch_to_file_trusted()` 的镜像循环里逐源刷「正在获取校验文件(<源>)」。
- `openwrt/luci/.../main.js`：新增纯函数 `advanceStartingWatchdog()`——阶段推进到 starting
  之外归零；阶段仍是 starting 但状态内容(stage/message/pid)变了也归零，只有内容一字不变地
  干等满 20 秒才算卡死。

**复验**：同一失败路径再跑，状态刷新最大间隔 10s（`t=1/11/16/19/24/34/39/41/46`），
不再有 20 秒真空；把两条纯函数抽出来喂真机时间线跑仿真：修复前第 20 秒误判、
修复后不误报、真卡死（内容不变干等）第 21 秒判定。`.6` 上换的是新 `update.sh`
（留底 `update.sh.bak-20261209`）与新 LuCI `main.js`（留底 `main.js.bak-20261209`）。

## 八·十 卸载“破坏底层网络”：开机自接管没留 dnsmasq 备份（v0.1.509 真机）

用户报：卸载 Open-Box 之后路由器的底层网络就坏了，得跑一遍自己的静态 IPv4 硬化脚本
（`/root/clashkit/sr_static_onlyIPv4.sh`，重设 dnsmasq 上游 + 重启 dnsmasq）才恢复；
`curl` 的第一句就是 `Could not resolve host: gh-proxy.org` —— 全 LAN 没有 DNS 的典型现场。

**先对齐上游**：`.5`(v0.1.509) 与 `.7`(v0.1.462) 的 `uninstall.sh` **逐字节相同**
（md5 `aaea7ecbb29c02c83d24dcf4b792285f`），`openbox_apply_takeover` / `openbox_cleanup`
两个函数也逐字相同 → 卸载口径按 509 即可，462 无更新。main 的 `uninstall.sh` 与它只差
「停面板后调一次 `openbox-panel cleanup`」（撤自研 netns+veth）+ 注释。

**根因（main 独有，不是上游）**：上游 `openbox_apply_takeover` 在改写 dnsmasq 的 uci 之前有一道
「第一次接管前先留底」：

```sh
# 备份文件是 stop 清理与面板还原的依据:第一次接管前先留底
if [ ! -f "$DNSMASQ_BACKUP" ]; then
	mkdir -p "$DATA"
	uci -q show dhcp.@dnsmasq[0] > "$DNSMASQ_BACKUP"
fi
```

main 这边**没有这五行** —— `f23fda96`（卸载还原回退成上游 509 原样）删自研 `openbox_snapshot_dnsmasq`
时把这五行的调用一起删了，却没有换回上游的 inline 版本。后果是：只要接管是 init 脚本发起的
（开机、`/etc/init.d/openbox start`、面板重启内核之后），uci 被改成 `server=127.0.0.1#7853`
+ `noresolv=1`，**而 `data/dnsmasq-backup.txt` 根本不存在** → 之后 stop / 卸载的
`openbox_cleanup` 走 `[ -f "$DNSMASQ_BACKUP" ]` 分支为假，什么都不做 → dnsmasq 一直指着一个
已经停掉的内核。这台机器的 dnsmasq 是 `noresolv=1` + `resolvfile=/dev/null` + 显式
`223.5.5.5 / 119.29.29.29`，上游列表被换成内核且没有备份可还原 = **路由器自己和全 LAN 都没有解析**，
看起来就是「底层网络被卸载搞坏了」。

真机复现（`.6`，缺失该块的 init 脚本）：

```
# 内核停着、uci 只剩内核条目、data/ 下没有 dnsmasq-backup.txt
/etc/init.d/openbox stop        → uci 仍是 server='127.0.0.1#7853' / noresolv='1'
nslookup www.baidu.com          → 只有 CNAME、没有 Address
curl http://www.baidu.com       → 失败（curl: (6) Could not resolve host）
```

**改法**：把上游那五行原样放回 `openwrt/initd/openbox` 的 `openbox_apply_takeover`
（排在 `uci -q delete dhcp.@dnsmasq[0].server` 之前）。改完与 509 的 init 脚本只差自研的
`openbox_clean_stale_iprules` 两处调用。

**复验（`.6` 换新 init 脚本）**：

- 先把 dnsmasq 基线恢复成 `server='223.5.5.5' '119.29.29.29'` + `noresolv='1'`、删掉残留备份，
  再 `/etc/init.d/openbox start`：uci → `127.0.0.1#7853`，`data/dnsmasq-backup.txt` 出现且
  **894 字节**（整份 `uci show`，含用户上游列表）。
- `/etc/init.d/openbox stop`：uci 回到 `'223.5.5.5' '119.29.29.29'` + `noresolv='1'`，
  备份被消费掉，`nslookup www.baidu.com` 出 Address，`curl http://www.baidu.com` 200。
- 卸载的其余两步（`nft delete table inet openbox`、删 `firewall.openbox_*` + `firewall reload`）
  单独跑过：`/etc/config/network` 的 md5 前后一字不差（`d6325bd5…`），DNS 与出网不受影响 →
  卸载不会碰 `network` / `dhcp` 的结构，能坏的只有「dnsmasq 上游指向」这一处。

**回归测试**：`backend/internal/system/initdtakeover_test.go` 直接从仓库里的 init 脚本截出
`openbox_apply_takeover`，钉住「备份块在，且排在改写 uci 之前」。

**已在坏状态里的机器怎么救**：把 dnsmasq 的上游改回自己的（或跑一遍自己的硬化脚本）再启动一次内核，
新 init 脚本会自己补上备份；只升级不修 dnsmasq 的话，下一次卸载仍然会把上游留在内核上。

## 八·十一 「前端面板」页签：默认外观与控件逐项对齐（v0.1.509 真机）

用户给的两张截图（图一说是 v0.1.509，图二 main）里三处箭头看着不一样：`全局圆角` 15 vs 16、
`面板背景` 有图 vs 空、`主题` 两边都是“跟随系统”。逐个查下来只有一处是 main 的锅。

**先比 462 与 509**（规则：一致才按 462，不一致必须按 509）：

| 项 | v0.1.462 | v0.1.509 | 依据 |
|---|---|---|---|
| `config/corner-radius` | `15` | `16` | 两版随包 `panel/server/defaults/storage-defaults.json` |
| `config/dashboard-transparent` | `75` | `75` | 同上 |
| `config/blur-intensity` | `7` | `7` | 同上 |
| `config/custom-background-image` | `local-image-1788361724032` | 同左 | 同上 |
| `config/theme-mode` | `system` | `system` | 同上 |
| `background-image.txt` | 38939 B | 38939 B（sha256 相同） | 两版随包文件 |
| `node-score-poor/fair-threshold` | 没有 | `30` / `70` | 509 新增“节点评分” |

→ 两版**不一致**，按 509。

**图一里那个 15 其实是 462 的默认值，不是 509 的**：

- `.7`(v0.1.462) 的库里 `config/corner-radius` = `15`（updated_at = 它今天的安装时间）；
  `.5`(v0.1.509) 的同一条 = `16`（安装时间 2026-12-09 01:26:32，74 条 `config/*` 与
  `__background_image__` 就是那次全新安装播种进去的）。
- 直接打开 `.5` 读 DOM：`input#global-corner-radius` 的 `value="16"`，`select`（主题）的
  `value="system"` —— 和 main 现在完全一样。所以「圆角」「主题」两处 main 本来就是对的，
  按用户定的规则（462 与 509 不一致 → 对齐 509）**不能**改成 15。

**真正对不上的只有“默认背景”这一条**，而且根因不在前端：上游在面板进程启动时把随包的
`storage-defaults.json`（74 条）+ `background-image.txt`（data URL JPEG）整份写进 `app_storage`
（`panel/server/system/seed-defaults.mjs` 的 `seedDefaultStorage`：**库里一条 `config/*` 都没有**时才播）。
main 以前只有“档案”会按默认值算，面板设置完全没播种 → 新装机器库里 0 条 `config/*`，前端于是把
自己代码里的出厂值回传上去（透明度 90 / 模糊 10 / 背景地址空），看起来就和上游不一样：
没有那张模糊背景、没有 `local-image-…` 标签、没有“清空 / 调参”两个按钮。

### 改法

1. **随包播种**（`backend/internal/panelseed`，新增）：内嵌 509 的
   `defaults/storage-defaults.json`（上游 80 个 key 另加 `config/custom-background-enabled=true`，共 81 条，含 `config/access-*` 过滤规则）与
   `defaults/background-image.txt`；`Seed(st)` 在「库里还没有任何 `config/*`」时写入 81 条设置
   + `__background_image__`（裸 data URL，与上游一致；main 读取时两种写法都认）。
2. **一次性补账**（同包 `Repair(st)`）：给“在这套逻辑之前装上的机器”补一次默认背景 ——
   仅当**既没有背景图、也没有背景地址**时写入随包图 + `local-image-…` + `custom-background-enabled=true`；透明度 / 模糊
   **只在还是前端出厂值 90 / 10 时**才改成 75 / 7（用户调过的值不动）。标记键
   `openbox/repair/panel-defaults-20261228`，只跑一次；用户之后清掉背景不会被塞回来。
3. **恢复出厂设置**：在清空数据之后补一步 `panelseed.Seed`，重置完还是上游那套默认外观
   （上游 `wipeAll` 之后也再播一次）。
4. 顺带修 `store.Clear`：官方库里有带子路径的 key（`openbox/repair/…`、`openbox/private/…`、
   `openbox/subscription-login/<uuid>`），去掉前缀不是合法文件名，以前会让「恢复出厂设置」
   整段失败；现在这类 key 按原样 key 删掉。

### 同一页签里的其它差异（逐项量过）

用无头 Edge + CDP 把 `.5` 与本机新装的 main 逐行量 DOM / 文本 / 几何：

- 三个卡片（`通用` / `检测阈值` / `测试站点`）的标题、行序、文案、控件类型、选项表、
  每一行的 `x/y/w/h` **完全一致**（卡片 317 / 327 / 142 px 也对得上）；420 px 手机视口下也一样。
- 差异只有三处样式细节，已按上游改：
  1. 阈值刻度上的单位：上游是 `500<span class="font-normal"> ms</span>`（数字半粗、单位常规），
     main 原来整串半粗 —— `ThresholdRangeBar.vue` 改成同样的 `span.font-normal`。
  2. 面板背景那行少 `min-w-0` / `shrink-0`（窄屏会被挤压）—— 补齐到与上游同一组类。
  3. 全局圆角外面多套了一层 `max-w-64` —— 去掉。
  4. `隐藏不可用节点` 的开关键补 `:aria-label`（上游有，main 漏了）。
- 三语文案：把 509 的 `en/zh/zh-tw` 语言包从 dist 里解出来、与 main 的 `i18n/*.ts` 逐键比，
  **这一页用到的键值全部一致**；有差异的 4 条都在别处（`chainProxyEmptyHint` = 例外 B，
  `subscriptionEmptyHint` 标点，两条 `routerKernel*` 是对象比较假阳性）。
- 图标选择器 6 个页签已补齐（见下一节）：`全部 / 地区 / 公司 / 其他 / igoutu / iconify`。
- 品牌表：已整表对齐 509 的 711 条 `brand:*`——顺序、`zh` / `en` / `keywords` 逐条照上游，
  缺的 281 条（各家 `-light` / `-tile` 变体居多）补齐；另有 133 条 main 原来用单色
  `path` + 品牌色，509 用的是彩色 `svg`，一并换成彩色；7 条关键词与上游有出入的也改齐。
  彩色标记统一内联在 `panel/src/constant/brands.ts`（`assets/openbox-logo*.svg` 随之删掉，
  内容已在表里）。

## 第三方图标库(igoutu / iconify)整块复刻 v0.1.509

旧结论说这块"依赖 igoutu.cn 的私有接口、没法复刻"是错的：igoutu = icons8 中文站，
搜索走 `https://search.icons8.com/api/iconsets/v5/search?term=&amount=&offset=&platform=ios7&language=zh`
（公开、无需 token），预览/下载走 `https://img.icons8.com/<platform>/96/<commonName>.png`；
iconify 走 `https://api.iconify.design/search?query=&limit=&start=` 与
`https://api.iconify.design/<prefix>/<name>.svg?height=96`。两条链都用真机 `.5` 对过字节。

- 后端新增 `internal/api/icons`（`store` 里一行 `icons`：`{"icons":[…]}`，图标存 dataUrl）：
  - `GET /api/openbox/icons/custom` → `{"icons":[…]}`（每条带 `inUse` / `refCount` / `refs`）
  - `GET /api/openbox/icons/custom/{id}` → 图片字节（mime 按记录的 `mime`；svg 带
    `Content-Security-Policy: default-src 'none'; sandbox`）
  - `DELETE /api/openbox/icons/custom/{id}` → `{"ok":true,"id","code","icons":[…]}`；被档案 / 节点组
    引用时 409 `{"error":"当前正在使用，无法删除","refs":["分组名"],"refCount":n}`
  - `GET .../igoutu/search`、`POST .../igoutu/download`、`GET .../igoutu/preview/{id}`
  - `GET .../iconify/search`、`POST .../iconify/download`、`GET .../iconify/preview/{prefix}/{name}`
  - 值前缀 `custom:<id>`：igoutu `igoutu-<小写 id>`、iconify `iconify-<prefix>--<name>`；
    关键词顺序与 509 逐字一致（igoutu：`igoutu,id,name,commonName,commonName 空格化,category,platform,query`）。
- 前端：`api/icons.ts`（请求封装）、`store/customIcons.ts`（本地图标表 + 首屏 / 打开面板时刷新）、
  `CountryFlag.vue` / `helper/iconUrl.ts` 支持 `custom:` 值（优先 dataUrl，未读到表时退回
  `/api/openbox/icons/custom/{id}`）、`CountrySelect.vue` 加两栏（在线网格 6 列、已下载列表带删除、
  下载/删除提示、来源链接）、`brands.ts` 补 `openbox-light`、三语新增 25 个键（与 509 文案逐字一致）。
- 复验：`go test ./internal/api/icons/`（搜索映射 / 下载落盘 / 图片输出 / 409 引用 / 空关键词不打上游）；
  本机起后端点真 icons8 与 iconify：搜索结果、`keywords`、PNG 字节数（2469）与真机 `.5` 完全一致。
  无头 Edge 打开真实面板：6 个页签、igoutu 搜索 30 个预览图 + 「共 75 个」、点选后下载并回填、
  「已下载」计数与删除、刷新后图标仍渲染、「公司」栏出现 `Open-Box(浅色)`。

### 复验

- `go test ./internal/panelseed/`：全新安装播 82 行（81 设置 + 背景图）、已有设置不覆盖、
  幂等、补账只做一次、用户调过的 60/20 不动、已有背景图不覆盖；默认图解码 SHA256 锁定为 526 值。
- `go test ./cmd/openbox-backend/`：`TestFreshInstallSeedsPanelDefaults` 走完整装配 →
  `GET /api/storage` 返回 81 条（`corner-radius=16`、`dashboard-transparent=75`、
  `blur-intensity=7`、`custom-background-enabled=true`、`custom-background-image=local-image-1788361724032`）、
  `GET /api/background-image` 返回 `data:image/jpeg;base64,…`。
- `.6`（v1.1.525 真机，换新后端 + 新 dist）启动日志
  `已补上随包默认面板背景(此前没有播种逻辑的老安装)`；`/api/storage` 变为 75 / 7 /
  `local-image-1788361724032` / 16 / system，`/api/background-image` 出 JPEG。
  面板截图与 `.5` 并排：背景、标签、两个按钮、刻度文字粗细全部一致，只剩侧边栏内核名与统计数字不同。
- 另起一个全新实例（`.6:3037`，空 `data/`）：首启日志 `全新安装:已写入默认面板设置 rows=81`，
  打开面板即上游默认外观（不需要任何手工操作）。

## 地区自动识别（出口 IP + 随包 geoip）对齐 v0.1.509

症状：自研面板「设置 · 客户端」→「路由器标识」的地区显示 `自动:美国`，上游 `.5` 同一台网络是 `自动:中国`。

根因不是文案也不是坐标，是**取出口 IP 的方式**：旧代码问 `api.ip.sb / ipwho.is / api.ipapi.is`
（`regiondetect.Detector`，注释里写着「自己的设计，没有参照上游」）。路由器开着 tun / auto_redirect 时，
**路由器自己发起的连接一样会被抓进内核按分流规则走**，这些「IP 检测」站正好落进代理规则，回的是节点的 IP：

```
.6 直连 curl https://api.ip.sb/geoip  → 209.141.37.44 / US / FranTech Solutions（节点出口）
.6 直连 curl https://ip.3322.net      → <WAN_IP>（真实 WAN，CN）
.6 直连 curl https://ddns.oray.com/checkip → Current IP Address: <WAN_IP>
.5 与 .7 的 egressCountry            → {"ip":"<WAN_IP>","country":"CN"}（462 与 509 一致）
```

对齐口径照上游 `system/router-region.mjs`（v0.1.462 明文，509 行为一致）：

- 出口 IP 只问两家国内 DDNS 回显（`ip.3322.net`、`ddns.oray.com/checkip`），且**经打上内核自身流量标记
  （mark `0x2024`，十进制 8228）的连接直连去取**——nftables 里 `meta mark 0x00002024 … return`，不走 tun。
  自研这边用临时 sing-box `tools fetch` 实现（Go 直接 `SO_MARK` 也能做，但临时实例不用自己解析域名，
  fake-ip 也不会掺进来）。`default_mark` 只在 Linux 写，其它平台写了就是配置不合法。
- 国家不看任何外部接口，按随包 `geoip-<cc>.srs` 查（和内核匹配同一份名单）：地区分流里出现的国家先查，
  再按上游 `COMMON_COUNTRIES` 的顺序，最后才遍历目录里的全部国家；命中就停。
- 「DNS 上游」卡片的地区判定（`/dns/region-detect`）与客户端页的 `egress-country` **共用同一个判定器**
  （上游两处本来就是一个 `fetchEgressIp`）。

改动：新增 `internal/egresscountry`（Fetcher + Countries + Detector），`cmd/openbox-backend/main.go`
把 `dns/region-detect` 与 `client-app/egress-country` 都接到它上面；`geodata` 库提前到 DNS 接口注册之前建好。

复验（真机 `.6`，换新 `openbox-panel`）：

```
POST /api/openbox/client-app/egress-country → {"ip":"<WAN_IP>","country":"CN","at":…}   0.76s
POST /api/openbox/dns/region-detect         → {"region":"cn","ip":"<WAN_IP>"}            0.56s
GET  /api/openbox/client-app/info           → egressCountry = 同上（此后一天内不再重判）
无头 Edge 打开 /#/settings?tab=apps          → 地区显示「自动:中国」（与 .5 逐字一致）
```

`go test ./internal/egresscountry/` 覆盖：两家回显竞速（快的那家先回就用）、私网 / CGNAT / fake-ip 回显按失败算、
临时配置内容（只有 direct 出站 + 一台直连 DNS + Linux 上 `default_mark=8228`）、国家顺序
（地区分流国家 → Common → 目录其余）、坏掉的 geoip 跳过、查不到时返回空串。

## 八·十二 「修改订阅」的节点表：倍率徽标与「名字 2」后缀（v0.1.462 / v0.1.511 真机）

症状：同一张「修改订阅 → 节点」表，上游 `.5`（v0.1.511）与 `.7`（v0.1.462）都是「原名称 + `1×` 徽标 / 新名称 = 原名」；
自研 `.6` 同一份订阅**没有徽标**，且新名称一栏整表都多一个后缀，变成「🇭🇰香港hkt2-原生 2」。

两个根因，彼此无关：

1. **倍率数据没进预览。** 倍率不是订阅内容里的东西，是登录站点的 `user/server/fetch`
   （462 `panel/server/index.mjs` 里那份 `rates` Map：`name → rate`，同一个 name 出现第二次就 `set(name, null)`）。
   预览的 `nodes[]` 每项带 `rate`，面板 `SubscriptionPreviewPanel.vue` 的 `rateMap` 按 `originalTag` 取值才画得出徽标——
   面板代码一直在，缺的是后端不给这个字段。上游把 `rate` 也落盘：`.5` / `.7` 的 `openbox/nodes` 里每项都有 `"rate":1`、`regionCode`。
2. **预览把库存节点名当占用了。** main 的 `Preview` 传的是 `takenTags(recs, nodes, "")`——库里所有节点名（含这份订阅自己的）
   都算被占，`unique()` 于是给每一行补「 2」。上游预览（462 `engine/rename.mjs` 的 `previewRename`）**压根不传 taken**，
   重名只在保存时才处理。所以这不是「上游也去重、只是序号不同」，是预览这一步根本不该去重。

改法：

- `internal/sub/node.go`：`Node.Rate *int64`（`json:"rate,omitempty"`，与上游落盘形态一致）。
- `internal/subs/login.go`：`accountInfo` 把 `user/server/fetch` 解成 `accountData.Rates`（`parseRates`：name 非字符串跳过，
  `rate` 走 `numOrNil`，同名第二次置空）；`loginResolved` 带上它；登录成功后的那次预览改走 `previewResolved`，
  用同一份已解析来源 + 同一份倍率表（不再重复打一次账号接口）。
- `internal/subs/subs.go`：`resolved.rates` + `attachRates`（按 `originalTag` 挂，没这张表就一个都不动）；
  `Preview` / `PreviewNodes` 改为 `apply(..., nil)`，不再比库存节点名（`apply` 内部的 `used` 仍保证同一份订阅内不撞名）；
  保存 / 重建路径的 `takenTags` **原样不动**。`NodeSummary` 补 `rate`、`regionCode`（上游 `nodes[]` 两个都有）。
- 面板只补类型（`OpenboxNodeSummary.regionCode`），渲染逻辑本来就在。

复验（三台机各 50 行，逐行文本比对，同时截图）：

```
.5  v0.1.511 : "🇭🇰香港hkt2-原生 1×  ==>  🇭🇰香港hkt2-原生" ...
.7  v0.1.462 : 同上，50 行与 .5 完全一致
.6  自研(新) : 同上，50 行与 .5 / .7 完全一致
.6  自研(旧) : 每行 "…  ==>  … 2"、无徽标（改前的状态）
```

`.6` 上的对照用的是隔离实例（`/tmp/obdata` 复制一份库、`:3037`、`-config-dir /tmp/obetc`），没动在跑的那份安装；
无头 Edge 走「设置 → 订阅管理 → 修改订阅 → 节点」原路点进去读表。

注意（别「修正」）：预览不比名字是上游口径，保存仍按 `taken` 去重——跨订阅重名时「预览看到的新名」与「存下来的 tag」
可能差一个序号，这是上游行为。`TestPreviewDoesNotSuffixNamesAlreadyInPool` 与 `TestPreviewCarriesNodeRate` 钉住这两点。

## 八·十三、规则路由 / 真实路由(2026-12-11:baidu / google,双内核)

三台机各打一遍 `POST /api/openbox/route-test` 与 `POST /api/openbox/terminal-test`(GET/HEAD/TCP/TLS ×
域名/IP × 内网 IP × 被拒 IP × 查不到的域名),逐字段比对 `exit` / `kernel`。`.6` 用隔离实例(`:3037`,
`-config-dir /tmp/ob7etc -data-dir /tmp/ob7data`,真实安装的 etc/data 复制一份),没动在跑的那份。

**462 vs 511 在这一页不一致**,按规则取 511(511 是闭合的 Go 二进制,下列口径都是从它的实际响应反推的):

- **端口默认值**:511 是 `TLS 一律 443;其余目标按 IP ? 80 : 443`。462 给 IP 目标的 TLS 也发 `:80`
  (`tls://1.1.1.1:80`,真机上必然失败),511 改掉了。
- **`exit.url` 的写法**:TCP / TLS 写 `tcp://host:端口` / `tls://host:端口`(462 就这样,511 未变);
  GET / HEAD 在 80 口写 `http://host/`。我们过去 TCP 只写 `host:端口`、TLS 写成 `https://host/`。
- **mihomo 的 `rule`**:内核只给类型名(`RuleSet` / `Domain` / `AND`),内容在 `rulePayload`。511 拼成
  `类型(内容)`(如 `RuleSet(geosite-cn)`、`Domain(speed.cloudflare.com)`、`IPCIDR(198.19.0.0/16)`,
  空内容只写类型如 `Match`),逻辑规则先把 `(NOT,(!(DomainRegex,^.+$)))` 这段「只管没有域名的连接」的前提
  去掉再把剩下的那条条件拼上。462 在 mihomo 下只会回 `RuleSet` 这种类型名。
- **mihomo 的 `exit.destinationIP`**:mihomo 走 fake-ip 时 `metadata.destinationIP` 是空的,真地址只在
  `metadata.remoteDestination`(v1.19.34-openbox.29 实测)。511 用它补,我们原来直接漏了这个字段。
- **mihomo 的线路名**:内核链路里的内置出站叫 `DIRECT` / `REJECT`,511 显示成配置里的名字(默认「直连」「拒绝」)。
  上游的链路里 `["DIRECT","国内"]` 反转后显示 `["国内","直连"]`。
- **sing-box 的 `exit.rule`**:511 把规则原文里两段实现细节摘掉再给界面看,与 462 的
  `engine/routing-model.mjs` / `engine/client-routes.mjs` 一致:
  ` && !(domain_regex=^[^:]*[a-z][^:]*$)`(摘掉后置 `noDomain:true`)与
  ` && !(inbound=share-…)`(直接丢)。我们过去是「按规则里有没有 IP 条件猜」,结果
  `ip_is_private=true => route(直连)` 这种**没有前提**的规则也被标成 `noDomain`(511 不标),
  而带前提的 `rule_set=[geoip-…] && !(domain_regex=…) => route(…)` 反倒没摘、没标。

改法:`routetest.Parse` 补默认端口;`ProbeURL(target,port,method)` 统一 URL 写法;
`Service.Builtin` + `ViewConfig`(内核上下文)让 `ViewOf` 做「mihomo 规则拼装 / 内置出站改名 /
`remoteDestination` 补位」;新增 `mihomo_rule.go`(`mihomoRuleText`)与
`stripRuleGuards`(替换原来的 `noDomainRule` 猜测);`kernelconns.go` 解析 `metadata.remoteDestination`;
terminal-test 与 nsprobe 的 URL 走同一个 `ProbeURL`,terminal-test 也接 `Deps.Builtin`。

**顺带修掉的配置错**(面板上看得到的根因):`kernelgen.scanDeployedProviders` 原来只按规则集名猜 provider 行为
(`geosite-*` → `domain`),而我们的 `.yaml` / `.txt` 载荷可能是 `classical`(规则集里含 `DOMAIN-REGEX` 时
`BuildProvider` 就写 classical)。真机上 `geosite-google` 于是被声明成 `domain`,内核拿域名匹配法去比
`DOMAIN-SUFFIX,google.com` 一条都对不上 —— `www.google.com` 掉进了 `geosite-gfw`,页面上的规则与线路
(`国外` vs `Google`)因此和上游不同。现在明文载荷按内容判行为(`providerBehaviorOfPayload`),`.mrs`
看不到内容才按名字判。**这项改动在下一次生成配置(切内核 / 部署)后生效。**
拿 `.6` 上已部署的 `data/mihomo/rules`(84 个文件)直接喂 `scanDeployedProviders` 核对:认出的 26 个 provider 里
`geosite-google` → `classical`、`geosite-cn` / `geosite-gfw` / `geosite-apple` → `domain`、`geoip-cn` → `ipcidr`,
其余 58 个是 `ob-dns-*` 的 DNS 规则文件(不是 provider,本来就跳过)。

复验(`.5` = v0.1.511,`.6` = 自研新构建;两台都在 sing-box 与 mihomo 下各跑一遍):

```
sing-box   GET/HEAD/TCP/TLS × (baidu, google, speed.cloudflare.com, 1.1.1.1, 192.168.2.1, 198.19.0.1,
           nonexistent-xyz123abc.com):rule / rulePayload / noDomain / destinationIP / chains / url / port
           逐字段一致(只剩节点名与延迟、解析出的答案 IP 这类状态差异)
mihomo     同上;rule 拼装、destinationIP、直连 / 拒绝的名字一致
terminal   tcp:// / tls:// / http:// / https:// 与端口一致;kernel 块里 rule、noDomain、chains、inbound 一致
```

仍不一致的一处(已确认不是显示层):mihomo 下探测「被拒绝的目标」与「解析不出来的域名」时,511 能给出
`chains:["拒绝"]` / `chains:["其他","直连"]` 与命中的规则,我们回 `notSeen`。实测两台机的 mihomo
`/connections` 在探测期间都查不到这类瞬时连接(高频轮询 400 帧全空),511 那份记录从哪来还没定位;
sing-box 下两边都是 `notSeen`,不受影响。

### 同页 DNS 段与「待重启」提示(同日上半场,462 = 511,按 462 对齐)

这几项 462 与 511 一致,口径照上游 `api/route-test.mjs` / `engine/dns.mjs` / `system/dns-trace.mjs` /
`api/penetration.mjs` 抄:

- **解析走不走代理**(`dns.viaProxy`):按**解析器 tag** 判(`engine/dns.mjs` 的 `isProxyResolverTag`,
  `/^dns-(proxy|policy-\d+|custom-\d+|client-\d+)(__alt\d+)?$/`),不按「detour 此刻落到节点还是直连」改。
  以前运行时叶子是直连就把 `viaProxy` 改写成 `false`,同一份配置在两台机上会显示成两种。
  运行时线路只用来填 `runtimeChain` / `runtimeLeaf`(界面那句「这条查询此刻经哪条线」)。
- **「命中内核缓存」**:上游条件就是 `dns.server.detour && ms < 20 && answers.length`(route-test 第 353 行),
  **不看**答案是不是占位地址,也**不看** `viaProxy`。我们过去是「走代理 + 真实地址 + ms ≤ 5」,
  于是内核自己的 FakeIP 答案(同样进缓存)在 `.6` 上显示成「1.1.1.1 应答」,上游显示「命中内核缓存」。
  阈值 5 → 20,判据换成 `Answers` 非空 + `Server.Detour` 非空。
- **`fakeIpFrom`**(答案是别处截下的占位地址):仍然要求「走代理」,这一点上游也一样
  (`route-test.mjs` 里 `fakeIp && !fakeIpLocal` 分支出节点名)——只有 `cached` 不看它。
- **DNS 查询过程的来源地址**:上游 `system/dns-trace.mjs` 的 `hostOf` 把日志里的 `127.0.0.1:33763`
  去掉端口再给界面(界面拿它和 DHCP 给终端的地址比,带端口永远比不上)。`kerneldns.hostOnly` 同此,
  并保住裸 IPv6(`::1` 尾巴上的 `:1` 不能被当端口切掉)。
- **dnsmasq 转发目标**:界面照抄接管文件里那一行(`server=/域名/127.0.0.1#7853`),上游 `to` 就是清单原文。
  `dnsforward.kernelAddrText` 把 `host:port` 写成 `host#port`。
- **热切换开关在规则判定里**:`obflip-<id>` / `obflip-fallback` 是「开 / 关」两种内容轮流落盘的规则集,
  判断「这条域名命中不命中」得先知道它此刻开还是关。上游 `engine/flip.mjs` 的 `flipFlagOfRule` 在
  `logical AND` 的子规则里找只写了 `rule_set: [obflip-*]` 的那条(入口旁路 `obflip-byp-*` 不算),
  再用 `readFlipState` 读**文件**定开 / 关。`routedecide.flattenFlipRule` + 可选能力
  `FlipFlags`(`*dnsdecide.Bound` 实现 `FlipFlagOn`:文件里只有 `network: [tcp, udp]` 是开、
  只有 `obflip-off.invalid` 是关,其余形状回 `ok=false` 不猜)。以前这两条规则集被当成普通规则集,
  开关关着也算命中。
- **「分流规则改过了,内核还在跑旧配置」**:上游只比**分流**指纹(`meta.routingHash` vs
  `routingFingerprint(profile.routing)`,`api/penetration.mjs` 第 673 行)。我们过去用通用的「待重启」
  (节点 / DNS / 分流任一项变了都为真),只改个节点也会弹这条。现在比 `system.ReadRoutingHash` 与现算指纹,
  老部署没这个键时不判。
- **`exit.connectTo`**:终端拿到什么地址就连什么地址,内核发的 FakeIP 占位地址也照连(route-test 第 388 行
  `connectTo = resolve.answers[0]`,不区分是不是占位)。以前的 `firstV4` 见占位地址就整组不用、退回按域名连,
  于是 `connectTo` 空着,与上游不同。
- 面板两处跟着改(纯显示条件):「真实路由」的规则详情在 `notSeen` 且非内核诊断模式下不展开、内核诊断那句
  「不能用右列补齐左列」也只在该模式出现(上游同此);出口 IP 那句在 `resolve.fakeIp` 为真时不说
  「节点拿到的是 IP」,改说 `routeTestExitByIp` / `routeTestExitByIpDirectDns`(既有键,三语齐)。

### 2026-12-11 下半场：mihomo 回归 + 节点直连内联 + firstLayer（对齐 511）

三台都在 mihomo（`.5` = v0.1.511、`.6` = 自研 main、`.7` = v0.1.462），用 `/e/tmp/sb.sh`（19 个规则路由目标 +
7 个真实路由目标）与 `extra.sh`（172.19.0.1 / 198.18.0.1 / 不存在域名）逐字段比对。

**1. 规则路由的数据来源与形状（`.5` 对 `.6`，mihomo）**

- `dns.server` 五键 `tag/type/server/port/detour` 恒有；`.6` 除 `www.google.cn`（`.5` 档案开了 DNS 重写、
  `.6` 档案 `rewrite.enabled=false`）外与 `.5` 完全一致。`www.google.cn` 那处 `.5` 多一个 `server_port:7854`
  （重写服务器显式端口），是环境差异；`fakeIpRule` 的下标差异也只是两份 `fake-ip-filter` 长度不同
  （逐条比对文本一致：`geosite-google` 81 vs 77、`geosite-youtube` 76 vs 72……）。
- 规则路由不再带 `runtimeChain` / `runtimeLeaf` / `stale`；`resolve` 不带 `cached` / `status`；
  真实路由仍按需带 `runtimeChain` / `runtimeLeaf`（mihomo 下 `detour` 恒空，所以样例里都不出现）。
- 真实路由的 `exit.debug`（v0.1.462 `api/route-test.mjs` 的 `{connections,sample}`）在 v0.1.511 的 mihomo 下
  **不再出现**：`.5` 对 198.19.0.1 / 不存在域名都是 `chains` 有值、没有 `debug`。main 已按 511 去掉。
- `IP-CIDR,198.19.0.0/16,REJECT,no-resolve` / `IP-CIDR6,2001:2::/49,REJECT,no-resolve` 两台都在。
- `/openbox/recent-routes`（mihomo 补丁接口）正常：被拒目标 `chains:["REJECT"]`、`dialState:"rejected"`；
  解析失败目标 `chains:["DIRECT","其他"]` + `dialError:"dns resolve failed: couldn't find ip"`。

**2. 节点直连地址内联（511 按当前设置重新生成规则表）**

`.5` 查节点服务器域名 `kttwo.client.nexkt.cloud`：`matched.rule` 是内联的 `{domain:[…], ip_cidr:[…]}`、
`owner` 是 `{kind:"builtin",name:"nodes"}`；main 原来引用规则集 `obnode-direct`，解析失败的域名还多一条
「缺目标 IP」前提。现在 main 的推算把规则集引用内联掉（`dnsdecide.InlineNodeDirect`），并且：

- mihomo 部署时按上游 `resolve-hosts.mjs` 的口径现查节点域名（直连上游 DNS 取 core 的
  `mihomoDnsUpstreams`），解析结果写进 `config.meta.json.nodeDirectResolution`，内联时优先用它；
  `.5` 的 `config.json` 里 `obnode-direct-ip` 还是切内核之前解析的旧地址，只看文件会漏掉新 IP。
- 规则里多个「目的」条件（domain 组 / `ip_cidr` / `ip_is_private` / `rule_set`）按**或**算，其余条件仍是**且**
  （上游 `api/penetration.mjs` 的 `destMatch`）。真机 `.5` 查 IP 目标 `42.200.177.31`——内联规则里只有
  `ip_cidr` 能对上——照样命中；main 原来按「且」算，查节点域名解析出的地址不在旧名单里就不命中。
  域名自己命中时不再带 `viaIp`（只有靠地址命中才带）。
- `entries` 按「域名 + 解析出的地址」两个目标列（节点域名同时列出 `domain` 与 `ip_cidr` 两条）；
  规则里有多份规则集时只列**命中的那一份**（上游 `onlyTags`；真机 `www.tiktok.com` 只列 `geosite-tiktok`）。
- mihomo 翻译里 `AND` 规则含两个以上目的条件时不再压平成一条普通规则（压平会把「且」变成「或」）。

**3. 第一层（firstLayer）：原样回传部署记录**

- v0.1.511 的响应 `firstLayer` 与 `config.meta.json.firstLayer` 逐字段相等（真机 `.5` 核过）。main 现在
  原样回传元数据里的这一份，不再自己按已部署配置 / 档案推算 9 个键；老部署缺键时原样返回、不报错。
- 部署侧（mihomo）补齐到与 511 相同的键集（`.5` 实测 16 键）：`dnsMode`、`dnsForward*`（7 个，DNS 接管后写）、
  `nativeBypass`、`entryMode`、`policyClasses`、`directIpBypassCount`、`sourceScopedFallback`、`fakeIp`、
  `ipv6`、`rejectQuic`、`dnsSourceRules`。`.6` 重新部署后键集与 `.5` **完全一致**，响应与 meta 逐字段相等。
- 取值差异只剩档案差异：`.5` 的兜底站点集「其他」是直连（`dnsForward:"domains"`、5683 个域名、
  `sourceScopedFallback:true`），`.6` 的「其他」走代理（`dnsForward:"all"`、`sourceScopedFallback:false`）。
- **sing-box 部署的 22 键（2026-12-11 晚补齐，`ff723387`）**：三台切到 sing-box 后按协议先比 462 与 511：
  两边 `config.meta.json.firstLayer` 都是 22 键、键集一致，取值逐键一致，**只有「直连 IP 计划为空」时
  `directIpPlanKey` 不同——462 给 `"[]"`、511 给 `"null"`**，按 511 写。其余差异只是规则库 / geo 数据版本
  （462 的 `dnsForwardExpanded` 计数、`nativeBypass.cidrs` 的 `geoip-private` 段数与 511 不同）。
  main 现在在 sing-box 生成阶段补算这 15 个键（DNS 转发那 7 个由接管流程写），部署时合并进
  `config.meta.json`；写盘时保留 DNS 转发键、其余整份替换，切内核后不会留下另一个内核的键。
  `.6` 重新部署后 22 键与 `.5` **键集一致**，除 `nativeBypass` 里 `geoip-private` 的段数
  （`.5` 200 段 / `.6` 175 段，随包 geo 数据版本不同）外逐键一致；响应与 meta 逐字段相等。
  页面实际只读 `directIpBypassCount` / `entryMode` / `nativeBypass`，其余是给「待重启 / 热切换」判断用的。
- 前端 `panel/src/api/openbox.ts` 的 `firstLayer` 类型已补全到 22 键（全部可选）。页面实际只读
  `directIpBypassCount`、`entryMode`、`nativeBypass`（`distscan` 扫 `.5` 的 1197 个 dist 文件确认）。

**4. baidu 的 DNS 步骤（7.4）与截图里其余三处（7.5）——都是数据 / 环境差异**

- baidu：`.5` / `.6` 的 `/etc/config/dhcp` 只有 dnsmasq 的 `list server` 不同（`.5` 是运营商上游
  `223.5.5.5` / `119.29.29.29`，`.6` 是内核 `127.0.0.1#7853`），`/tmp/dnsmasq.d` 两边都没有。baidu 的
  DNS 判定两台一致（`ruleKey:rule-set:geosite-cn`、`dns-direct` 223.5.5.5 udp、`viaProxy:false`），
  只有 `ruleIndex` 差（两份 `nameserver-policy` 长度不同）。文案不用改。
- 徽标「按前提推算 / 已推算」：前端与 511 dist 同一段代码（`assumed` 里有没有会改变出口的前提）；
  22 个目标的 `assumed` 现在两台都为空。
- 「目标端口为 时拒绝」：511 的模板与 main 相同（`[...rule.port, ...rule.port_range]`），端口在子规则里时
  读不到；这条前提来自逻辑子规则里 `network:udp` 的端口，已在上一轮按 511 修掉（现在不产生这条前提）。
- DNS 步骤标题「直连 DNS / 代理 DNS」：两边都按 `dns.viaProxy` 判，22 个目标里除 `www.google.cn`
  （档案重写差异）外 `viaProxy` 一致。
- FakeIP 地址上误报「节点拿到的是 IP…」：main 的 `exitNodeNote` 已带 `resolve.fakeIp` 这个闸
  （与 511 dist 的 `Mn` 同一条件），截图是修复前的。

**5. dnsmasq 转发清单：内核停着部署时不能退回空选择（2026-12-11 晚修，`13030517`）**

真机现象：`.6` 的 baidu「真实路由」右列显示「dnsmasq 把全部查询交给内核 DNS / 内核规则第 N 条命中」，
`.5`（511）/`.7`（462）都是「LAN DNS / 转发清单里没有它 / 查询没有进内核」。`.5`/`.7` 一致，按上游行为对齐。

- 真因不在「直连不进内核」：两台的入口取证都是 `kernelConn=false`、`route … dev br-lan`、
  命中 tun 的 `inet4_route_exclude_address_set`，`nativeBypass` 的 `enabled/sets/via` 逐字段相同——
  baidu 的 TCP 连接都没进内核。进内核的只是 DNS 查询。
- `.7` 的明文口径：`io(live, snapshot)`——实时选择非空就用实时，否则退回保存的选择快照；`Pr` 把
  `DIRECT/REJECT` 翻成配置里的内置组名。`system/dns-forward.mjs`：走代理的规则集里出现
  `domain_keyword` → 整个计划降 `all`，`dnsForwardReason` 写「站点集「X」的规则集「tag」含域名关键词（…）,dnsmasq 展不开」。
- main 的 `dnsSync` 转发计划在内核停着（部署一开始就停 / 刚升级）时传了**空选择**，于是按档案默认把
  Microsoft 算成走代理（`.6` 的档案该字段是 proxy，`.5`/`.7` 是 direct），它的 `geosite-microsoft`
  含 `1drv/onedrive/skydrive` → 整机转发降 `all`。
- 修复：`dnsSync.Plan` 与 sing-box 装配的 selections 都按 `io(live, snapshot)` 退回快照并翻译内置名。
  用 `.6` 同一份档案本地跑 core 验证：快照翻译后 expand 11 份（不含 geosite-microsoft）→ `domains`；
  旧逻辑空选择 expand 12 份 → 关键词 → `all`。修后在「停内核再部署」场景复验：
  `dnsForward=domains`、`dnsForwardDomains=5686`、`reason=""`，baidu 的模拟终端为
  `LAN DNS / answeredBy=192.168.2.6 / hijacked=false / forward=upstream / kernelConn=false`，与 `.5` 逐字段一致。
- 备注：`.6` 与 `.5` 的档案仍有一处不同（Microsoft 站点集默认出口 proxy vs direct），所以部署不能依赖
  「默认值一样」；按上游「实时选择优先、其次快照」取就与档案差异无关。

**6. 档案对齐后的部署产物差异（第 1 步，2026-12-11 夜取样，只记录不修）**

先按用户指令把 `.6` 档案对齐（`dns.rewrite.enabled=true`、Microsoft `default=direct`，备份
`/root/profile-before-align.json`），第 0 步复验只剩订阅名、main 独有字段、例外 C 的 511 独有字段，
以及已记录待查的 `default` 写法（`所有-手动` vs `proxy`）。同一档案下的产物差异：

| 项目 | 511（`.5`） | main（`.6`） | 归类 |
|---|---|---|---|
| `dns-rewrite` server 与 2 条默认规则 | 有 | 无（`dns.rules` 43 对 45） | 代码：core `normalizeRule` 用 `NormalizeDomain(domain,false)`，目标 `*.googleapis.com` / `*.google.com` 被判非法，整条丢 |
| ghfast 直连（route + dns 各 1 条） | 有 | 无（`route.rules` 44 对 45） | 代码：`ghfastDirectHosts` 只接了 mihomo，sing-box 路径没接（511 两条都有） |
| 节点 DNS 解析器 `dns-sub-<id>` + 50 个节点出站的 `domain_resolver` | 有 | 无（0 个） | 代码：main 把 `nodeDns` 直给 core，`udp://223.5.5.5` 不生成解析器（core 只认 https/tls），`nodedns.go` 知道但不补偿；462 也没有，属 511 新增 |
| `dns-proxy` 的 `detour` | `国外`（1.1.1.1 命中 `geoip-cloudflare` 规则） | `其他`（选择器的 `default` 是 `直连`） | 代码：上游部署后跑 `applyProxyUpstreamRoutes`（`predictRoute` 按 DNS 上游地址判出口），main 没有这步，留在 core 的兜底 |
| tun 入站 `auto_redirect_output_mark`（33554468）+ `ip rule fwmark 0x2000024 lookup main` | 有 | 无 | 代码：511 显式写，462 也没有，属 511 新增 |
| `dnsForwardDomains` 5686 对 5683；`dnsForwardExpanded` 的 `geosite-category-ai-!cn` 230 对 228 | 3 条：`buygpt.pro`、`qwen.ai`、`qwenlm.ai` | — | 规则库版本：`.5` = `da831ff5626d7659b9eed3b94226ced6b0eb1ee7`（2026-12-10）；`.6` = `c23902cd520da6af2ae0a4edb8e9ae19e1058a21`（2026-12-11）。`geosite-cn/google/netflix` 两边 md5 相同，只有 ai / gfw 两份不同 |
| `nativeBypass.cidrs` | `geoip-cn` 5572、`geoip-private` 200 | `geoip-cn` 5594、`geoip-private` 175 | 同上，规则库版本；`planKey` 两边都是 `null` |
| 入站其余 14 键、`firstLayer` 其余 21 键、dnsmasq 计划（都 `domains`）与 `/tmp/dnsmasq.cfg01411c.d/open-box.conf` 路径 | 一致 | 一致 | — |

**7. 462 与 511 对照（sing-box，2026-12-11 夜，只读 + 临时改 DNS 上游后恢复）**

`.7`（462）同一档案下的产物：`dns servers = [dns-direct 223.5.5.5/udp, dns-rewrite 127.0.0.1/udp,
dns-proxy 1.1.1.1/tcp detour=国外, dns-fakeip]`，`dns.rules=44`、`route.rules=43`、`domain_resolver` 0 个、
无 `auto_redirect_output_mark`。与 511 的差别只有三处：`dns-sub-*` + `domain_resolver`（462 无）、
ghfast 两条（462 无）、fake-ip 段 `reject 198.18.0.0/16 + 2001:2:0:8000::/49`（462 无）。`dns-rewrite`
和 `dns-proxy detour=国外` 462 都有，说明 main 缺这两项是对齐问题，不是「上游本来没有」。

detour 算法实测（改 `dns.proxy` → 部署 → 读 `config.json` → 恢复，两台都复原到 `1.1.1.1`/`国外`）：

| 上游 | 462 predictRoute | 462 detour | 511 predictRoute | 511 detour |
|---|---|---|---|---|
| 1.1.1.1 | 国外（`geoip-cloudflare`） | 国外 | 国外（`geoip-cloudflare`） | 国外 |
| 223.5.5.5 | 国内 → 直连 | 国内 | 国内 → 直连 | 国内 |
| 198.18.0.1 | 国内（`geoip-private`） | 国内 | **reject**（fake-ip 段规则） | **拒绝** |

结论：detour 口径两台上游一致（写命中规则的出口选择器，兜底直连不写、拒绝写内置拒绝），
`198.18.0.1` 的差异来自 511 新增的 fake-ip 段 reject 规则（main 已有这条规则）。所以 main 缺的只是
「部署后按上游地址跑一遍目标分流并写 detour」这一步，不是算法版本差异。

511 二进制字符串旁证（只作推断）：`ghfast` 3 处（`ghfast.top`、`gh.llkk.cc`、`https://ghfast.top`）、
`auto_redirect_output_mark` + `auto-redirect-output-mark` 各 1、`dns-sub-` 21、`dns-rewrite` 9
（含 `[dns-rewrite]` 日志）、`openbox-panel/server/internal/dnsdiag.NormalizeDomain` 1；
`routeProxyDnsUpstreams` / `predictRoute` 0（打包后符号被裁）。`.5` 的 `panel/server/` 只有 `defaults`、
`resources`，没有 `.mjs`、没有 `package.json`，前端只有 `dist/assets/*.js.gz`（压缩打包），无明文后后端。

三语对账（511 dist 语言包 2527 键 / main 2560 键，en、zh、zh-tw 三份键集一致）：缺 64 = 48 个
`business*`（C）+ `bandwidthHelpCurrentBusiness`（C）+ `customDnsAdd`（G）+ 14 个 `clientDownload*`（D），
全部属例外，不计待对齐；多 97 = 38 个 `nodePort*` + 59 个 `dnsFakeIpFilter*`（均 E）；值不同 2 处：
`chainProxyEmptyHint`（B）、`subscriptionEmptyHint`（上游「还没有订阅，去」vs main「还没有订阅。」，
不属已列 B，待定）。共有键顺序与上游不同（不参与对账）。

例外残留：`clientDownload*`、`customDnsAdd` 在 `panel/src`、`backend` 源码中已无引用（仅文档提及）；
`business*` 只剩 GeoIP 目录文案、`ipTypeBusiness`（C 明确保留）、`removedProfileKeys`/注释。
`uninstall.sh` 与上游（`origin/catch-up-upstream:scripts/uninstall.sh`）只差例外 F 那一段；
`.6` 的 `openbox-panel cleanup -h` 正常打印用法、退出码 0，`internal/cleanup` 在二进制里
（`internal/cleanup.(*Service).Run`）。

**8. 补证：整份 config 结构化 diff + nft/ip rule + 二进制归属（2026-12-11 深夜）**

- 整份 diff（扣订阅字段、去节点 `domain_resolver` 后）：outbounds 只剩 `所有-自动` 的
  `interrupt_exist_connections`（511 为 true，main 缺该键）与选择项差异（`所有-手动` 默认
  美国05/美国02、462 的 Github 默认 `所有-自动`）；`route.rules` 与 `dns.rules` 去掉 ghfast /
  rewrite 后**逐条同序一致**（LCS = 44/44 与 43/43）；`rule_set` 只有 path 前缀不同；
  `route.auto_detect_interface` 511=false、main/462=true（新差异，待查）；
  `dns.final/strategy/reverse_mapping` 一致。
- nft：`.5`/`.7` 的 `inet openbox` 都有 `entry_bypass_out`、`terminal_dns_forward`、
  `terminal_dns_egress`，`.6` 只有 `entry_bypass_in`。根因在
  `backend/internal/mihomo/entrynftprofile.go`：`BuildEntryNftFromProfile` 没传
  `DNSUpstreamIPs`（→ 路由器自身到直连 DNS 不记号）、`TunDNSAddresses` / `ProtectTunDNS`
  （→ 不拦终端直打 TUN DNS / fakeip 池）。512 的 `auto_redirect_output_mark` 在
  `inet sing-box` 里被 `prerouting_prematch`、`output_prematch`、`output` 等 9 条
  `meta mark 0x02000024 … return` 用到；`.6` 无这些规则。
- `ip rule`：`.5` 多 `8997 fwmark 0x2000024 lookup main`、`9000 … goto 9002`、
  `32768 not from all fwmark 0x2000024 lookup 2022`；`ip route show table all` 除表号与
  链路本地 IPv6 外一致。
- `inet4_route_address_set`：`.5` 1253 条枚举，`.6` 只有 `0.0.0.0/0`（exclude 1415 条）。
  语义差异待查，未验证。
- 二进制：`sing-box` `.5`/`.6` 同 sha `5e2944b9…`（1.14.4-openbox-68），`.7` 为
  `1.14.4-openbox-59`；`dns-sub-`(21)/`dns-rewrite`(9) 只在 511 的 `openbox-panel` 里，
  sing-box 二进制 0；`auto_redirect_output_mark` 在 sing-box 有、`openbox-core` 0 →
  修复 1/3/5 落在 core 的配置生成。`.6` 的 `sing-box check -c` 退出 0。
- dns-rewrite 已复现：`NormalizeDomain("*.googleapis.com",false)=""`、`(…,true)` 原样；
  `.5` 用 busybox nslookup：`www.googleapis.cn → canonical name = www.googleapis.com`
  （198.19.0.13）；`.6` 无 CNAME（198.19.0.20）。511 的 server 是
  `{"type":"udp","server":"127.0.0.1","server_port":7854}`，规则按 `source` 展开成
  `domain_suffix`，`domain` 是改写目标、`addresses=[]` 时答 CNAME。
- detour 补测（改上游后恢复）：`9.9.9.9`（无规则命中 → final 其他）detour=`其他`；
  `192.168.2.1`（`ip_is_private` → 直连）**不写 detour**；DoT `dns.google:853` →
  detour=`Google` + `domain_resolver: dns-proxy-bootstrap`（bootstrap = 223.5.5.5/udp）；
  DoH `https://1.1.1.1/dns-query` → detour=`国外` + `path`。`.7` 四项逐字相同。
  `tcp://`/`udp://` 的域名上游被档案校验拒绝（只接受 IP、DoT host、DoH URL、wan）。
- 节点 DNS（`.5`）：udp/tcp/tls/https 各生成 `dns-sub-<12hex>`，类型随协议；50/50 个节点
  出站带 `domain_resolver`（全部是域名型节点，IP 直写节点 0 个）；`nodeDns=null` 时不生成
  `dns-sub`，但 50 个节点仍带 `domain_resolver: {server: dns-direct, strategy: prefer_ipv4}`。
  12hex 随 nodeDns 变化，但与 id/url/name 的单串/组合 sha1/sha256/md5 前 12 位都不匹配，算法未定。
- 档案字段：`domainUpstreams`/`fakeIpRange`/`filter` 在 `.5`/`.7` 都不存在（main 自增，
  默认关闭/空，产物无差异）；`nodeDnsAuto` 只有 main 有；`updates` `.5` 无通道、`.7` 有
  channel+checkChannel、main 有 channel+days（面板侧，不影响内核产物）。`.6` 的
  `fakeIpRange=""` → fakeip 池仍 198.19.0.0/16，reject 198.18.0.0/16 是写死（511 无该字段）。
  `.7` 的订阅 `nodeDns=null`、`.5` 是 `udp://223.5.5.5`，是真实档案差异。
- `uninstall.sh` 与 `.5` 实际安装版逐行 diff 只多例外 F 那一段（438 行 vs 450 行）。
- B 概览顶栏：`OverviewCtrl.vue` 左=`activation.defaults.left`、右=`kernelVersionText()`
  （与 `KernelServiceCard.vue` 同一函数）；`.5` 左 `Open-Box v0.1.511`、`.6` 左
  `Open-Box v1.1.534`，两边右都是 `sing-box 1.14.4-openbox-68` → 一致。
- default 写法：sing-box 的 Clash API 对 selector `DELETE /proxies/<组>` 返回 405，
  设备级清空实验未执行（未改库）。代码级复现 `core/internal/routing/outbound.go`
  `effectiveOutbound`：`proxy` → `所有-自动`（第一个非内置成员），`所有-手动` → `所有-手动`，
  空 → `直连` ⇒ **选择缺失时语义不同**（组不同），不是单纯写法差异。

**9. `default` 写法：代码问题，高优先级（2026-12-11，设备级实验已复现）**

- 现象：`.5`/`.7` 的 9 个代理策略 `routing.policies[].default` 写具体组 `所有-手动`；main 的种子与老库写哨兵 `proxy`。
- 设备级实验（`.6`，备份 `/root/bak-1342/openbox-before-default2.sqlite`）：停内核后清掉
  `Google`/`国外` 的选择再部署 → 两个 selector 的 `default` 变成 `所有-自动`；恢复数据库后
  `config.json` sha256 回到 `a281958b…`，selections/profile/groups/subscriptions/nodes 逐键一致。
- 代码：`core/internal/routing/outbound.go` 的 `effectiveOutbound`——`proxy` = 第一个非内置成员
  （这里是 `所有-自动`），`所有-手动` = 该组，空 = `直连`。所以两种写法在“选择缺失”时**语义不同**：
  main 落到自动组，511 落到手动组。
- 判定：代码问题（高优先级），与 3/4/5/6 一起排计划，本轮不修。

**10. 第 0 步关闭（2026-12-11 深夜）**

- 三台重新导出后唯一真实选择差异：`.7` 的 Github 策略 default 与当前选中都是 `所有-自动`，
  `.5`/`.6` 是 `所有-手动`。用户确认登记为**已知档案差异**，不再修正，第 0 步按此关闭。
- `.7` 的订阅 `nodeDns=null`（`.5`/`.6` 为 `udp://223.5.5.5`）同样只登记。

**11. `8997` legacy `0x2024` 规则（main 兼容规则，511 无）**

- 511 的 ip rule 有两条 `8997`：`fwmark 0x2000024 lookup main`（tun 的 auto_redirect_output_mark）
  与 `fwmark 0x2024 lookup main`（旧版输出标记）。
- main 的 initd 原先只装 `0x2024`（pref 8999）。对齐后装 `0x02000024`（pref 8997），并**额外保留**
  一条 `fwmark 0x2024 lookup main`（pref 8997）——升级前部署的旧配置仍用 0x2024，保留这条让它们
  继续走 main 表；它不影响新配置（新配置带的是 0x2000024）。因此 `.6` 与 `.5` 的 ip rule 逐条一致，
  内部多出来的只是「旧 pref 8999 的清理逻辑」。

**12. 节点 DNS（dns-sub）已对齐（2026-12-11 深夜，`2c6383ca`）**

- 根因：core 的 `ValidateNodeDNS` 只认 https/tls，`udp://223.5.5.5` 被判非法 → 不生成解析器、
  节点也不带 `domain_resolver`。
- 修复：协议按 url scheme 推断（udp/tcp/tls/https），udp/tcp 只收 IP、不带路径/bootstrap；
  tag 改为 `dns-sub-<sha256(proto://host:port[/path]|bootstrap) 前 12 位>`（订阅 id 是随机 8 字节、
  恢复时还会重建，不能用作稳定键）；同 nodeDns 只生成一台（同 tag 去重）；订阅没配 nodeDns 时
  节点 resolver 指 `dns-direct`；resolver 写成 `{server, strategy: prefer_ipv4}`。
- `.6` 实测（49 个节点，全为域名型）：
  udp/tcp/tls/https 各生成对应 type 的 dns-sub，49 个出站带 resolver；`nodeDns=null` 时不生成
  dns-sub，49 个 resolver 指 dns-direct；tag 在多次部署间稳定。
- 与 `.5` 对照：`dns.servers` 现在逐项相同（`dns-sub` 的 tag 除外，类型/服务器一致），
  只差 `dns-proxy.detour`（`其他` 对 `国外`，属最后一项修复）。

**13. dns-proxy detour 已对齐（2026-12-12 凌晨，`ad7cfdd1`）**

- 部署装配后按目标分流给每个 `dns-proxy*` 上游判一次：内置直连删 detour、拒绝写内置拒绝、其余写
  命中出口；判不出来保留兜底并记 warning。**detour 指向选择器**，组内换节点不影响它；改规则需重新部署。
- 实现坑：`Built.JSON()` 在 `rawConfigBytes` 非空时直接返回 core 的原始字节，改 map 会被静默丢掉；
  加 `InvalidateRaw()` 并在钩子之后调用才写出新内容。
- 钩子放在规则集路径落盘之后（否则 FileSets 读不到路径，判定退化成兜底）。
- DoH 显式写 `path: /dns-query`（core `dnsServerEntry`），与 511 逐字一致。
- `.6` 实测六种上游与 `.5` 相同：1.1.1.1→国外、223.5.5.5→国内、198.18.0.1→拒绝、192.168.2.1 不写、
  DoT `dns.google`→Google + `dns-proxy-bootstrap`、DoH→国外 + path；内核停止后部署仍为国外。
- 至此 `.6` 的 dns 段与 `.5` 逐项一致（`dns-sub` 的 tag 除外），route 45/45。

**14. domains 模式补 noresolv=1（2026-12-12，与 462/511 一致）**

- 真机：`.5`(511)/`.7`(462) 的 `/etc/config/dhcp` 都有 `option noresolv '1'`，`dnsmasq-takeover.txt`
  也记 `noresolv=1`；`.6` 没有。462 与 511 一致 → main 必须补。
- 修复：domains 分支的 uci 目标里强制 `noresolv=1`（备份仍记用户原值，切回 none 时还原）。
- 实测：`.6` 的 `/etc/config/dhcp` 与 `.5` 逐行一致；内核停止后部署仍为 1，转发 5689 行、
  dnsForward=domains/5686。

**15. terminal-test 取证字段：旁路补 `via=forward`（2026-12-12）**

- `.5` 的旁路结果带 `entry.via="forward"`，main 只写 kind/device/masquerade；已补。
- 复测 `.6` `www.baidu.com`：`kind=bypass, via=forward, device=br-lan`，与 `.5` 一致。
- `kernel.seen=false`（github/youtube/netflix）：现场抓证——探测期间 Clash `/connections` 里抓到
  `sourceIP=192.168.2.160, sourcePort=45264`（与该次 `exit.localPort` 相同）且 host=github.com；
  conntrack 同为 `sport=45264` 的 TIME_WAIT、回包被改写（sport=36923）；`entry=redirect`、GET 200。
  说明连接确实进了内核，`seen=false` 是读取瞬间连接已从内核连接表消失的时序（读表窗口 1.5s×150ms
  与 462/511 的 0/150/250/350/450ms 同量级），不是分流差异，归「与 511 一致」。

**16. 入口 need 集合按 462/511 的 flip-files 生成（2026-12-12，`9dd02437`）**

- 462 明文 `system/flip-files.mjs`：whitelist 时 `need-all=["::/0"]`（blacklist 才 0/0+::/0）；
  `need-<geoip>` = 该集合此刻走代理/拒绝 ? full : placeholder；`need-fakeip` = 198.18.0.0/15 + 2001:2::/49。
- `.5` 反编译佐证：`need-all.srs` 只有 `::/0`，`need-fakeip` = 198.18.0.0/15 + 2001:2::/49，
  `need-cidr` = 74.125.250.0/24 + 142.251.215.0/24（与 geoip-google 重叠，占位不影响并集）。
- main 改为同一规则；用 `.5` 的 5 份 geoip 做同库对照：`.5=2024`、`.6=2024`，逐元素差异 0；
  各自规则库下 `.6=2069`，差异只来自 geoip-cloudflare/google/tor/cn/facebook 的版本（md5 不同）。
- `kttwo.client.nexkt.cloud`：`entry=bypass, via=forward`，与 `.5` 一致。
- 例外 E：`nodePorts` 仍在（档案与渲染未动），sing-box 配置里 fake-ip-filter 规则数 0（仅 mihomo）。

**17. 入口 nft 按 511 对齐（2026-12-12）**

- 462/511 逐项实测：`directBypass` 关、规则为空时，511 **不写** `entry_bypass_in`（推翻「无条件写」的推断），
  但仍写一条 dnsmasq 兜底 `terminal_dns`（`iifname br-lan` + 非私网目标 + `redirect to :53`）；切到 hijack 后这条消失。
  462 没有这条兜底。`entry_bypass_in` 的 fallback_keep4 在 511 下即使 clientRoutes 为空也生成
  （`firstLayer.sourceScopedFallback=true`，reason「Mihomo 使用入口 nft 排除集合按来源放行直连地址」）。
- 511 的 `terminal_dns_forward/egress` 顺序固定为 `172.19.0.2 → 198.18.0.0/15 → 198.18.0.2 → 2001:2::/48 → fdfe`，
  且 `direct_ip4/6`、`fallback_keep4` 的 elements 按字符串排序；`entry_bypass_out` 单条地址也带花括号
  `{ 223.5.5.5 }`。main 已按此改 `entrynft.go`，mihomo 入口 nft 与 `.5` **md5 相同**（29 行 86891 字节）。
- `DirectIPCidrs` 实测（在 `.5` 加一条终端分流触发 scoped）：direct_ip4/6 = 入口旁路集合 + 直连 IP 计划，
  扣 fakeip / benchmark 保留段后的 4311/1459 条；非 scoped 不写（provider 走 mihomo.yaml）。
  与 `.6` scoped 逐元素一致，来源是计划合并结果，不是读 `ob-entry-direct` provider。
- `ob-entry-direct` 第三处依据：`.5` 的 rule-provider 为 `format: "mrs"`、path `*.mrs`，
  `.5` 全部 22 个 provider 都是 mrs（4 个 text、0 个 yaml）；`.7`（462）与 `.6`（main）仍是 yaml。
  本轮只记录依据，未改导出格式。
- 双内核验收：切「后端设置 → 切换内核」后，
  mihomo 开/关 directBypass 两台 md5 分别 `43b0dc44…` / `612a9d42…`；
  sing-box 开/关两台 md5 均 `8c5c02f4…`（32 行 1941 字节）。
- 节点端口（例外 E）`.6` 两内核都监听 `127.0.0.1:8001`，经它访问 `ip.net.coffee` 出口
  `209.9.202.239` / `loc=HK`；fake-ip-filter 仍只在 mihomo 配置里（sing-box 0 条，预期）。
- 回归：baidu/google/kttwo 的规则路由 matched/owner/chain 两内核一致；kttwo 真实拨号在 mihomo 下两台都
  `connection refused`（目标侧），sing-box 下 `.5` 成功、`.6` `connection closed`，另见 `route.auto_detect_interface`
  的既有 true/false 差异（未在本轮改）。

# 2026-12-14 订阅分享与部署路径真机复核

## 订阅分享(已对齐 511)

依据：`.5`（511）实测、v0.1.462 源码 `panel/server/api/subscription-shares.mjs` / `engine/subscription-share-names.mjs`、`.6` 同源差分。

- UA：`/clash/i` 或 `/mihomo/i` 命中 → 最小 Clash `proxies`；`?format=clash|mihomo` 强制最小，`?format=singbox` 强制 JSON。
- 非 Clash 单源：有本地 `content` 按原文格式返回并重写引用；URL 订阅没有原文，用节点快照返回 sing-box JSON。
- 引用重写：Clash `proxies[].name` / `proxy-groups[].proxies` / `dialer-proxy` / `rules`（含 `no-resolve`）/ `sub-rules`；sing-box `outbounds`、`endpoints` 的 `tag`、`outbound`、`detour`、`default`、`route.rules[].outbound`；链接 vmess `ps`、其他 `#name`（URL 编码）。
- 多订阅：全 Clash 只合并 `proxies`；全 sing-box 合并 `outbounds`/`endpoints`；全链接按行拼接；混合重建 sing-box JSON。
- URL 全源失败：保存 0 节点 `degraded` 记录，`failedUrls`/`warning` 用 511 的 curl 原文；分享返回 502，连接拒绝 131B、超时 107B 与 511 逐字一致。
- 状态：禁用 404 27B `subscription share disabled`；无效 token 404 28B `subscription share not found`；HEAD 200 空 body；POST 前端 HTML。
- 差分：Clash 最小、Clash 原文、JSON 源、base64/链接源、混合多订阅、特殊字符/重名、sing-box detour/default、`format` 全部已测格子字节级一致。
- 提交：`4dbe86a0`、`b4588faf`；Backend CI success。

## 部署路径(非例外待对齐项，必须修)

- **mihomo**：511 启动 1/2/8/20/50 秒崩均不回收，且 0/2/8 秒 auto_redirect FATAL 不降级；main 仍有 1/2/8 秒校验/晚崩回滚和 auto_redirect 降级。mihomo 路径必须按 511 修，不属于例外 A~G。
- **sing-box**：511 启动 0/1/2 秒进 `verify` 回滚，8 秒在约 16 秒 `verify` 回滚并能在 auto_redirect 8 秒降级纯 tun；3/20/50 秒不回收。main 3 秒仍回滚，20/50 秒在固定面板下不回收；8 秒降级后最终 `run=false` 受假内核仍继续崩溃影响，未判定降级失败。
- **熔断**：511 mihomo 3 秒崩 5 分钟内约 180 秒熔断，`stage=verify`、停内核、恢复直连、`autostart=false`；main 同场景 5 分钟仍 `running`、`autostart=true`。sing-box 熔断也必须对齐，未测。
- **DNS**：mihomo 两机都是全局 `server=127.0.0.1#7853`；sing-box 两机都是 `plan=domains` 的 `server=/域名/127.0.0.1#7853`。这是内核形态差异，不是 main/511 差异；`.5`/`.6` 按内核一致。
- 未测：瞬时错误/tun 启动重试、单次崩溃 15 分钟恢复、10 分钟内两次/间隔超 10 分钟两次、sing-box 熔断、mihomo 20 秒 5 分钟。

# 2026-12-21 客户端页签对齐 511 真机复核

- 基准：`.5`(511 原面板) 与 `.6`(main)，干净 DB 状态；真机 API 实测 + 511 `panel/dist` / 闭源二进制反推。
- 地区分流 DNS：`shareRegions[].dns` 协议 UDP/TCP/DoT，`tls://host[:port]` 会规整为 `server+protocol:tls+port`（显式其它协议不转换）；`bootstrap` 对象、extras≤3、主/备用 `wan`、CN 组代理 raw `wan` 报错；187 条校验用例 .5/.6 逐项一致（错误文案、前缀、顺序均对齐）。
- 分享码 / 配对：`share-codes` 为每服务器生成 4 位 `pairCode` + 16 位 `gen`，`sealed` 用 PBKDF2-SHA256 200000 次 + AES-256-GCM 封链接；`GET /client/v1/:id/pair` 自动建/取 gen；`POST pair` 校验 `nonce==gen`（过期 410）与 `HMAC-SHA256(key,"openbox-pair-v1:<gen>")`（错误 403 + remaining）；成功回封的 `{gen,link}`；连接变化仅轮换 gen；`rotate` 随机换 pairCode+gen 并返回 `applied:"restarted"`；`BuildShareLink` 五协议格式与 511 一致。
- Bundle 外形：导出文件明文顶层及 map 键按字典序，`contentFilter.sets` 的 SetMeta 按字段声明顺序；`contentFilter.document` 是 JSON 字符串，`view.background` 在导出带 base64 `data`、token/公开无 data；`importCode` 旧版 v1；token 配置在开关打开时封 `{v,iv,data}`。`source.nodes` 补 `source`(clash/singbox/sharelink)，`source.profile` 补顶层 `custom/fallback*/policies`；fingerprint 不计 background.data。
- 档案与内容过滤：内容过滤默认 YouTube/今日头条/知乎，保存/预览要求规则与 MITM 域名同时存在，脚本抓取失败硬错误，arguments 仅保留声明项并带默认值，新建 id 16 hex；快照默认 sha256 `3efc2cd3…` / size 227615，合并文档按存储顺序、Go json 默认 HTML 转义；真机 .5/.6 响应一致。
- 已知保留差异（非本轮功能缺口）：例外 C `businessPreference`、例外 E `nodePorts` 及 main 既有扩展字段（`bandwidth.intervalUnit/startHour`、`dns.fakeIpRange`/`domainUpstreams`/`fakeIpFilter.entriesByMode` 等）；设备环境差异（背景 blur/transparent 设置、订阅节点快照与流量统计、设备各自编译的 .srs 版本、custom 端口规则、当前选择节点）；`upstreamRoutes.ruleIndex` 随 custom 规则存在与否差 1。

# 2026-12-21 档案可选默认字段对齐 511（追加）

- 511 全新档案（空库首次启动生成的 `openbox/profile`）实测：`bandwidth` 仅 `customUrl/endpoint/intervalHours/maxDownloadMB`（无 `intervalUnit/startHour`）；`dns` 无 `fakeIpRange/domainUpstreams/fakeIpFilter/filter`；`dns.rewrite={initialized:1,rules:[两条默认规则]}`；`updates.openbox={auto:false,hour:4}`（无 `days/channel`）；无顶层 `chainProxies`。
- 511 补丁语义实测：`intervalUnit`/`startHour` 只在补丁显式提供时落盘（显式写默认值也保留）；`fakeIpRange` 未设置不出现、显式 `""` 保留；`fakeIpFilter` 只保存补丁给的字段（不自动补 `entries/entriesByMode`）；`domainUpstreams`/重写规则按补丁保存。
- main 对齐：`DefaultDNS()` 去掉可选默认项并种入 rewrite 两条默认规则；`Default()` 去掉 `chainProxies`、`updates` 的 `days/channel`；`normalizeBandwidth()` 仅显式写入可选字段；新增一次性迁移清理旧 main 自动默认并保留非默认/用户显式值；`withLegacyTopLevel` 与 clientbuild 顶层 legacy 字段仅在缺失时由 routing 补，不覆盖官方老档案已有顶层值。
- 夹具真机复验：把同一份 511 状态（SQLite + geo-cache/规则集）应用到 .6 新后端，`config`/`flags`/`ruleFiles`/`ruleSets`/`contentFilter`/`view` 全部 diff=0；`source.profile` 只剩例外 C `businessPreference`（及 E `nodePorts` 顶层键）。
- 旧记录订正：本文件 2026-12-09 小节称 `.5`/`.7` 完全没有 `domainUpstreams`/`filter`，仅对“全新 511 档案”成立；设备现有老档案可能保留这两个字段（main 迁移保留旧值）。

# 2026-12-21 订阅记录 schema 对齐 511（追加）

- 511 真实接口实测（.5）：GET `/api/openbox/subscriptions` 记录字段含 `nodeDnsManual`（true=手填，自动/未设置省略该键）、`kernelStale`（始终输出含 0）；无 `nodeDnsAuto`。创建/更新输入仍是 `nodeDnsAuto`：`true` 转自动（记录不写 manual），`false`/不传且有 `nodeDns` 转为`nodeDnsManual:true`；PATCH `nodeDns:null` 不带 auto 保留原 manual，带 auto:true 清成自动；创建 `nodeDns:null` 不写 manual。旧记录原样有 `nodeDnsManual:true`。
- bundle 投影：511 导出 `source.subscriptions` 是存储记录原样（有 `nodeDnsManual`、无 `kernelStale`、`nodeDns:null` 时省略该键）；main 之前用 Record 结构体直出导致带 `kernelStale`/`nodeDnsAuto`、缺 `nodeDnsManual`。
- 修复：`subs.Record` 改 `NodeDNSManual bool json:"nodeDnsManual,omitempty"`、`NodeDNS map json:"nodeDns,omitempty"`、`KernelStale int json:"-"`；自定义 `UnmarshalJSON` 兼容旧 main 落盘 `nodeDnsAuto`（false+有 nodeDns → manual true，true → 自动 false）；列表 handler 响应现算并补回 `kernelStale`；客户端输入逻辑改 `nodeDNSManualAfterSet`；前端 `OpenboxSubscription` 响应类型与 `AddSubscriptionDialog` 自动填 DNS 判断改 `nodeDnsManual`（请求 payload 保持 `nodeDnsAuto`）。
- 夹具真机复验（.5 原 511 + .6 新后端加载同一份 511 SQLite/geo 数据）：`/api/openbox/subscriptions` 两边 JSON 完全相等；导出 bundle 的 `config/flags/ruleFiles/ruleSets/contentFilter/view` 全 diff=0，`source` 只剩例外 C `businessPreference`。
- 旧记录订正：本文件 2026-12-09 小节称 `nodeDnsAuto` 只有 main 有、属误读：511 是输入字段叫 `nodeDnsAuto`、存储与响应字段叫 `nodeDnsManual`；`kernelStale` 在 511 列表响应也存在，只是不落盘、不进 bundle。

## 2026-12-21 DNS 设置页对齐 v0.1.511(真机 .5 vs .6)

- 档案层真机对照(逐条 PUT 后 GET profile 的 dns 子树完全相同):`dns.mode/region/directProtocol/proxyProtocol` 的非字符串/null 枚举报错;`split` 任意值原样存;`tls://host[:port]` 在 direct/proxy/extras/domainUpstreams 的 host/protocol/port 规整;`https` URL 查询串被拒、端口只认 URL 内嵌、根/空路径生成 `/dns-query`;`domainUpstreams.rules.protocol` 缺省/空/null 按 `https://`/`tls://` 推断且非字符串报错,`https` URL 原样存储;`fakeIpFilter` 属例外 E 保持 main 严格校验。
- `/api/openbox/config/preview`(sing-box):基线、direct/proxy(含 DoT/DoH/端口/路径)、DNS 重写、FakeIP 网段、域名指定上游单/多/禁用/去重/合并/bootstrap/`split=false`/hijack/带终端自定义 DNS 等用例 DNS 子树逐字段 diff=0。域名上游 server tag `dns-domain-<N>` 从 0 起、精确规则在前后缀在后、相邻同 tag 合并、后缀按长度降序稳定排序、server 插入重写后 proxy/客户端 DNS 前、rules 位于 HTTPS 空应答与过滤之后(短路径位于终端本地规则/过滤之后)。
- 域名过滤:`data/dns-filter/` 同目录缓存+规则集、tag `dns-filter-<id>-block|important|allow|allow-important` 与 `dns-filter-user-allow`(分片 `-2…`)、`filterKey`=`SettingsKey511`(默认 `9c84f4ffb8b87c31`,与 .5 config.meta.json/applied.key 一致);`/dns-filter` 持久状态与列表统计结构相同;未应用/不匹配时 `/config/preview` 返回 500 `{"message":"域名过滤名单尚未准备好,请更新名单后应用 DNS 设置"}`;mihomo 侧写 `data/mihomo/filter-<key>.json` 并在 `dns.openbox-dns-policy.filter` 引用。**解析器/产物(2026-12-21 补齐)**:按 462 明文 `engine/dns-filter.mjs` 移植完整语法/分组/`chunkRules`(25000 条分片与大规则切段)/用户 `allowDomains` 单条合并 match 及 matcher 条件匹配(通配符、`/regex/`、`$important`、`$dnstype` 含 `~` 取反、`$denyallow`、`$dnsrewrite=0.0.0.0|::`、hosts 仅 `0.0.0.0/127.0.0.1/::`、行长 UTF-16 >4096 与识别数 >250000 限制);真机 `.5/.6` 默认 anti-ad 两边均 97477 有效/0 跳过,custom 预览字段/count/unsupported 相等,编译 `.srs`(anti-ad 5 份及 custom 全部)两边 sha256 一致,mihomo `filter-<key>.json` 两边字节级一致(sets 仅对 `domain`/`domain_suffix` 字段排序去重,`domain_regex`/`query_type` 保持解析顺序)。**查询记录分类与二进制名单(2026-12-21 追加)**:`dnsqlog` 分类器接收配对查询记录的 `QType`、`main.go` 接 `dnsfilter.ClassifyQuery`;真机配置 `$dnstype=A example.com` / `$dnstype=AAAA www.baidu.com` 实际查询,.5/.6 最新记录均 `A example.com→blocked/QtList`、`AAAA www.baidu.com→blocked/QtList`、`AAAA example.com→allowed`、`A www.baidu.com→allowed`。511 预览对二进制正文返回 200(宽松 UTF-8 解码:二进制样例 `unsupported:3, unsupportedExamples:["\ufffdPNG","\u001a","\u0000\u0000\u0000\rIHDRabc\u0000def"]`,空/注释 `unsupported:0`),应用 `update:true` 回 400 `<名单名>: 名单没有可用的 DNS 规则（不接受网页或空正文）`,失败状态 `{count:0,unsupported:0,updatedAt:0,error,failedAt,failedUrl}`;main 已移除 `ErrBinary/ErrNoRules` 并按相同宽松解码、失败文案与状态形状对齐真机 `.5/.6`。
- 查询记录 QType 与 `upstream-test` fetch 流程(2026-12-21 真机 `.5` vs `.6`):`upstream-test` 按 462 `api/dns-upstream-test.mjs` 写临时配置跑 `sing-box tools fetch -c`(15s 上限),按 462 `describeFetchFailure` 同口径出 511 文案;直连拒绝/DoT/DoH 拒绝约 90ms、静默超时约 10.09s,DoT 域名/bootstrap/tls://、DoH 正常与 `unexpected status: 404 Not Found` 字段/文案/耗时一致;代理侧按目标分流(带 udp/tcp 与端口)判线路,`1.1.1.1`/`223.5.5.5`/`127.0.0.1` 的直连 note 一致,`国外` 选到 `所有-手动` 时两边 `via/chain/policy` 一致(`所有-手动 → 🇯🇵...`);DNS 成功但取网页失败两边均 5.09s 且 `warning` 结构一致(末尾为各自主机网络错误 `i/o timeout` vs `EOF`,环境差异)。
- mihomo yaml:同一份档案部署后,direct_tls / proxy_https / rewrite / 终端自定义 DNS 的增量差异与 511 一致;`domainUpstreams` 的 `nameserver-policy`(单元素数组、bootstrap/`openbox-node-post` 参数、端口默认值)、`fake-ip-filter` 插入位置(重写→域名上游→本地主机名→ghfast→代理域名→用户→规则)、`openbox-domain-upstreams`、`openbox-upstream-dns`、`hijack` 下 `ob-local-dns` 位置均与 511 逐字段一致。mihomo 基线 `nameserver-policy` 里站点集键名(511 为 `rule-set:ob-dns-<hash>`,main 仍有部分 `rule-set:geosite-*`)属历史基线差异,未在本轮改动。
- `/api/openbox/dns/upstream-test`(2026-12-21 更新):协议必填且区分大小写、默认端口按协议、UDP/TCP 只收裸 IP、DoT 收域名/IP/`tls://`、DoH 只收完整 `https://` URL、bootstrap 解析器生效、`wan` 特例、NXDOMAIN/404/拒绝连接/超时文案与字段对齐;已按 462 明文改为 `tools fetch` 流程,直连失败返回真实 `ms` 且约 90ms 拒绝 / 10.09s 静默超时,成功解析但取测速地址失败带 `warning` 与完整耗时,与 511 一致(两机最后一条网络错误可能因环境为 `i/o timeout`/`EOF`)。`/dns/flush-cache` 字段与状态一致。

# 2026-12-22 「前端面板」页签对齐 v0.1.511（真机 .5 vs .6 追加）

- 基准与范围：`.5` 为 v0.1.511 原面板，`.6` 为 main（恢复快照后部署本轮 `panel/dist`）；核对「前端面板」一级页签下三张卡片（通用/布局、检测阈值、测试站点）及后面的编辑/重置/参数设置、设置页签菜单、存储/备份/播种与 App `regions` 链路；A~G 例外未动。
- 页签/卡片结构：511 `SETTINGS_MENU_KEY` 含 `testSites='testSitesSettings'`；`panelSections` = 按 `settingsMenuOrder` 取有序且在 map 中且 visible 的项，再追加 map 中未列入顺序且 visible 的剩余项；每个卡片统一 `key/id/data-key/class=card`，不再硬编码 `id="item-testSites"`。main 已同步，`.5/.6` 卡片 `item-generalSettings`、`item-proxySettings`、`item-testSitesSettings` 的规范化 `outerHTML`（去掉 `data-v` 哈希、资源哈希）逐字节相等。设置页其他子页签按 511 改为异步组件（loading spinner 组件 `loading loading-spinner mx-auto my-8 block`；`activeTab` 非法值回落 `panel`）。
- 测试站点（对齐 511 `TestSitesSettings` + `testSites-zrNcRNz2.js`）：持久化原始表 `config/test-sites` 只存用户改过的四站字段，`testSites` 为 computed 按默认四站顺序合并（icon/name/url 字符串缺失回退默认/空串），改动用 `updateTestSite(index, patch)` 整表写回、重置写回默认拷贝；每行无 `w-16` 外层包装，直接 `CountrySelect(icon-only, globes, brands, placeholder=groupIconNone)`、名称 `TextInput(w-28 shrink-0)`（占位符取 `siteIconLabel`，即只看图标品牌/域名、不看自定义 name，与 511 `S()` 一致）、URL `TextInput(min-w-0 flex-1, clearable)`，空或非法 URL 也判无效：根 `div` 加 `ring-error rounded-field ring-1` 且 `v-tip` 显示「网址无效」，没有单独错误 span；重置按钮弹 `DialogWrapper` 确认后恢复默认。main 已逐项落地；真机交互两机结果：改名后名称输入 value=改名测试/placeholder=百度、非法 URL 两机 `root.className=relative min-w-0 flex-1 ring-error rounded-field ring-1`、tippy 文本「网址无效」/160ms、合法后红框消失、确认重置后 `localStorage config/test-sites` 与 `/api/storage` 均为默认四站、结果 JSON 除 `data-v`/资源哈希外完全相等。
- 通用子项与全局公共件增量：`ThresholdRangeBar` 标签 `z-10` 归入动态 class 末尾；`HelpTrigger` 无 `label` prop / 无 `aria-haspopup` / 无 `aria-label`（7 文件 10 处调用去掉 `:label`）；`TextInput` 移除 `beforeClose` prop 与前置清除按钮（ConnectionCtrl/LogsCtrl 调用同步去掉传参），模板只保留 prefix/input/suffix/clear 四个分支（DOM 注释节点数与 511 一致）；`DialogWrapper` 用 `useId()` 作 `aria-labelledby`/标题 id，关闭过渡期间 `FrozenSlot` 冻结内容，`modal-box` class 顺序与 `max-md` 类对齐 511；`tooltip.ts` 默认 `offset:[0,6]`、`duration:[160,100]`、`appendTo` 回落 `document.body`；`SettingsMenu` 项按钮加 `aria-label`/`aria-pressed`、文字 span 加 `min-w-0`、激活项加 `max-md:max-w-28`（`.5/.6` tabs 与菜单 DOM 全等）。通用背景、主题、圆角（16）、语言、修改密码、布局、检测阈值控件/公式/默认值（500/1000/5000ms、5/20Mbps、50/90%、30/70 分）在 `.5/.6` 的规范化卡片 DOM 相等；阈值数值编辑 500→600→Enter 两机都写 `config/low-latency=600` 并 400ms 防抖 PUT 到 `/api/storage`，再改回 500 同步恢复。
- 产物与图标资源：511 `CountryFlag` 彩色品牌标识走 `/assets/<id>-<hash>.svg` 资源（`brands.ts` 只留元数据 + Vite `?url` 映射 `brandAssetUrl`），根元素用 `v-tip="title ?? code"`、不再输出原生 `title`，img 支持 `loading`，自定义图标中 `data:image/svg+xml;base64,` 且含 `currentColor` 的经解码 + DOMPurify（`USE_PROFILES:{svg,svgFilters}`）内联；`iconUrl.ts`/`iconSvg.ts` 同步改为资源 URL/懒取原文；`vite.config.ts` `assetsInlineLimit` 额外排除 `/assets/brands/`。main 已补齐 616 个品牌 SVG（`panel/src/assets/brands/*.svg`，与 511 对应资源内容忽略行尾全部相同）、511 新增的 6 个 misc SVG（`dragon`/`play` 及 `-tile`/`-soft`）、`misc-icons.ts` 411 条（9 条关键词补齐、顺序对齐）；构建后 `panel/dist/assets` 的 1087 个 SVG basename 与 511 一一对应、内容（忽略行尾）diff=0；两机面板页 `<img>` 资源路径结构一致（仅哈希因构建来源不同）。JS 懒加载结构对齐后 main 产出 89 个 JS chunk（511 91 个）；JS 内容/哈希与 vendor 手动分组名未逐字复刻（不影响功能）。
- 存储/备份/播种/App 链路（无后端代码改动，按既有 511 对齐实测）：`.5/.6` `/api/storage` GET 条目均可读；PATCH `config/test-sites` 为自定义（icon/name/url 改、空名称、非法 URL）后两边 `/client/v1/{routerId}/regions` 的 `testSites`（含按默认素材补的 `iconSvg`）与 `testSettings` JSON 完全相等，恢复后均回到原值；`/api/openbox/site-latency` POST `baidu` 两机均 200 并写 history；`/api/openbox/backup` 的 `panelSettings` 含 `config/test-sites` 且不含 password 键；`/api/openbox/site-latency/history` GET 200 同形。
- 已知剩余差异（如实记录）：① 两机设备快照本身的面板设置值不同（`.6` 为历史快照 90/10/空背景地址，`.5` 为 75/7/local-image-…；默认播种/修复逻辑由 `panelseed` 单测覆盖）；② 侧边栏折叠按钮、顶部内核待重启徽标等全局 chrome 的 class/aria/状态差异不在本轮「前端面板」内容范围内；③ JS chunk 哈希/分块（vendor 命名）差异属构建输出，不影响功能。


# 2026-12-22 「后端设置」页签对齐 v0.1.511（真机 .5 vs .6 追加）

- 基准：.5=v0.1.511(sing-box)，.6=main（mihomo→切 sing-box 复验→切回 mihomo）；对照 511 compiled KernelPage chunk、真机 DOM 与后端只读接口。A~G 例外未动。
- 页签结构与弹窗：页签主内容改为三张大卡（overflow-hidden）+ 子卡 embedded；container 条件隐藏 IPv6/时区/更新控件；恢复出厂按钮 Teleport 页签栏并改 10 秒倒计时 DialogWrapper；KernelService TUN、带宽说明、恢复出厂、时区下拉内容/class 与 511 规范化 DOM 相等（.6 与 .5）。
- 带宽/评分/时区：BandwidthSettingsCard 根结构、HelpTrigger aria、周期校验/startHour 规整/错误 key、无 saving 禁用态；HelpDialog 文字 class/示例数值/endpoint 自定义地址显示/打开聚焦；NodeScoreWeightSlider 百分号 font-normal；TimezoneSelect 使用 anchoredDropdown（minWidth 320、transform-origin + ob-pop-in 动画）；排除例外 C businessPreference。
- 内核参数与备份：DirectBypass/BlockQuic/BypassPorts/TlsSniff/Ipv6/Tun、TestUrl/TrafficRetention/Diagnostics/Backup embedded 与 class、Backup 导入 panelSettings 归一化与刷新订阅筛选（enabled/urlEntries）、OpenboxUpdate 控件不写 channel、RouterKernelSwitch 预检弹窗结构与错误 toast。
- 内核切换实测：CDP 设置页 Ui 选择目标 → 预检通过 → 点击切换并重启；.6 Mihomo→Sing-Box→Mihomo 成功，API kernel/version 最终回到 Mihomo，.5 保持 Sing-Box。
- 后端只读对照：.5/.6 /api/openbox/profile 的 backend settings 字段、bandwidth、system/timezone、kernel/version、service/status、update/status、diagnostics 键形与值一致（设备状态差异除外）；本轮未改 backend/core 代码，现有定向 go test 通过（internal/mihomo 的 Windows 路径/权限失败为已知环境限制）。
- 已知剩余：例外 A 教程按钮/main 不引用、例外 C 业务优选表单、隐藏的 main 额外 DialogWrapper 实例、SVG 属性顺序与设备动态值；时区 popover 实测 2px 底部几何差（组件/内容相同）。

# 2026-12-22 后端设置页全量矩阵验证与修复（真机 .5 vs .6 追加）

- 方法：对后端设置页所有参数逐字段同时写 `.5`(v0.1.511) / `.6`(main)，每次 `POST /api/openbox/deploy`，取 `etc/config.json`、`etc/mihomo.yaml`、`etc/entry-bypass.nft`、`etc/mihomo-entry-bypass.nft`。两个内核各跑 35 个用例（28 个会改配置的字段/值 + 7 个非法值 400），另加 `autoRedirect=true` + `directBypass` 组合、带宽 API hours/days/clear 三态。跨设备整文件受 pretty JSON vs 紧凑、mihomo 紧凑 JSON vs YAML、密钥/节点端口/选择快照/规则集哈希等既有基线影响；字段对照用规范化 JSON canonical hash + nft 原文逐字节。
- 修复后结果：sing-box 与 mihomo 各 21 个修复后复验用例（含直连/QUIC/端口黑名单与白名单/sniff 端口/IPv6 三模式/TUN stack+mtu+tcpMss/测速地址与状态码/权重/非法值）规范化 config hash 全部相等、`entry-bypass.nft` 与 `mihomo-entry-bypass.nft` 原文全部相等；`autoRedirect=true` 时两内核 nft 也相等（mihomo 1355 字节含 `terminal_dns`，纯 TUN 1345 字节不含；sing-box 1941 字节）。
- 本轮发现并修复的真实差异：
  - 带宽 API：`/api/openbox/bandwidth` 的 `settings` 在 `.5` 顺序为 `intervalHours, intervalUnit?, startHour?, maxDownloadMB, endpoint, customUrl?`，`startHour` 仅 `intervalUnit=days` 返回；main 之前顺序不同且总是返回 startHour。PUT profile 显式 `customUrl:""` 时 `.5` 清空旧地址，main 之前保留旧地址。已改 `bandwidth/settings.go` 与 `profile/service.go`。
  - IPv6 sing-box：`.5` 在 `ipv6=true`（node/ipv4/bypass 三模式）节点 `domain_resolver` 为字符串 tag，`ipv6=false` 为 `{server,strategy:"prefer_ipv4"}`；main 一律对象。已加 `WithNodeResolverFor`，按 `profile.ipv6` 选择并重生成 core golden（253 个用例）。
  - 入口 nft：`tcpMss=1360` 时 `.5` 是 `tcp_mss_out` 两条（`meta mark and 0x02000024 == 0x02000024`、`meta skgid 20260`，含 `ct mark` 与 `maxseg size 1361-65535`）+ `tcp_mss_in` 回程；main 仍是旧的单条 `meta mark 0x2024`。sing-box 纯 TUN `.5` 也带 `terminal_dns_forward/egress`（drop 172.19.0.2/198.18.0.0/15/198.18.0.2/fdfe…，IPv6 开时多 2001:2::/48），main 缺；`tun-in` 无 `dns_address` 时按固定 TUN DNS 地址回退。`bypassPortsMode=whitelist` 时 `.5` 的 `iifname` 仅 `br-lan`，main 误含 `openbox-tun`（`LANDevices` 未排除带 tun 的隧道口）。mihomo `.5` 只在 `autoRedirect=true && dns.mode=dnsmasq` 写 `terminal_dns` 链，main 纯 TUN 也写。均已修复，对应真机产物逐字节相等。
  - mihomo 组：`.5` 自动组 `openbox` 在带宽关闭时 `node_score_weights: null`，main 之前仍写 `{download,jitter,latency}`；core 改为仅开启带宽时写权重，后端 YAML 序列化保留显式 null（`sortedOrdered`），当前主组两边均为 `bandwidth:false,node_score_weights:null`（main 按例外 C 不写 `business_preference:null`）。
  - 非功能 DOM：`GithubIcon` 属性顺序对齐 511；`--ease-out` 补 511 的 `cubic-bezier(0.23,1,0.32,1)`；`ProxyGroupRulePenetrationDialog` 提升到 App 根，隐藏 DialogWrapper 数 511=11 / main=10（仅差例外 A 教程弹窗）；SVG 仅差例外 C 业务优选说明 info 图标。时区 popover 两内核实测均为 384×320、距触发器 4px、computed top/left/transform-origin/animation 一致；`.5` 1634.5 vs `.6` 1521.5 的 113px 纵向差来自例外 C 表单高度，不存在 2px 几何差（旧记录是动画采样时 transform 缩放未结束）。
- 非后端设置字段的既有基线差异（记录不计入本轮通过/未修）：`.5` mihomo `fake-ip-filter` 多 `DOMAIN,api6.nimenshishangdi.cc,real-ip` 及对应 `nameserver-policy`/inline provider（订阅 URL 主机既有基线）、hysteria2 节点 `openbox-chrome-parrot/openbox-hop-interval/udp:true` 与端口、`mihomo.yaml` 文件格式（.5 单行 JSON vs .6 YAML）、组 `business_preference:null`（例外 C）、随机 secret、rule-provider 路径哈希与动态直连 CIDR 顺序。规范化后基线 canonical config 相等（sing-box SHA `6d13b3d1…`，mihomo `e15400ba…`），nft 原文相等。
- 设备恢复：两台 profile 恢复原始快照（精确比对 true），`.6` 原始选择项恢复，内核恢复 `.5` sing-box / `.6` mihomo；`.5` 测试写入的 bandwidth 可选键已通过其 SQLite 备份副本清理并核对 profile 完全一致；`.6` 保留本轮新二进制与 `panel/dist`。

# 2026-12-22 剩余基线差异对齐 v0.1.511（追加）

- `.5` 订阅直连主机：`HostsOf`（节点服务器 + 订阅 URL/账号主机）按顺序追加到 mihomo `ProxyHosts`；真机 `.5/.6` `fake-ip-filter` 现均为 84 条且头部逐项相同（含 `DOMAIN,api6.nimenshishangdi.cc,real-ip`），`nameserver-policy` 与 inline provider `ob-dns-275ab1b7a159f431` 相同；`directForNodes=false` 时不追加（单测覆盖）。
- hysteria2（511 真机合成节点回放）：511 输出 `udp:true`、`openbox-chrome-parrot:true`（输入带 `disable_chrome_parrot/disableChromeParrot:true` 时省略）、在有效 `server_ports` 且带 `hop_interval` 时写 `openbox-hop-interval` 为 duration 字符串（`30s` / `1m`→`1m0s`），不写标准 `hop-interval`；单端口范围 `20000:20000` 视为无跳跃。main core 已对齐；真机三节点字段除 `port`（各自订阅快照数据）外一致。
- `mihomo.yaml` 序列化：511 为单行紧凑 JSON（递归键字典序、Go encoding/json 格式、无结尾换行）；main `MarshalYAML` 改为同形态，`.5/.6` 在档案/选择同步且扣除设备数据后只剩规则顺序差异，序列化格式一致。
- rule-provider 路径哈希：511 公式为 `sha256(behavior + "\x00" + items逐行+"\n")`（纯文本载荷，不是 yaml `payload:` 缩进形态，也不是 mrs 字节）；用 .5 的 `geosite-apple`/`geoip-private` 源验证公式匹配。main `ProviderFile` 改用文本载荷；`deployed.go` 同步；`kernelgen` 在 `.srs` 存在时按当前源重新转换（修掉旧 provider 按 tag 复用导致 geo 更新不刷新、旧哈希名残留），只在源缺失的官方接管场景复用。相同 `.srs` 的 `geoip-private`/`geosite-openspeedtest` 现在路径哈希与 .5 一致；.6 与 .5 geo-cache 版本/内容不同（3dac… vs da831…）导致对应 provider 路径/内容不同，属数据差异。
- 已对齐/剩余：`mihomo.inputs` 已按 511 `kernel.MihomoInputsFingerprint` 对齐为 64-hex 输入指纹（原 `.5` 值 `21e114…` = main 同输入复算；详见文末 2026-12-22 追加）。secret 两机均随机 32 位 hex 且重复部署稳定（不强行同值）。例外 C `business_preference` 仍不补。

# 2026-12-22 `mihomo.inputs` 对齐 v0.1.511（追加）

- 462 明文对照：`panel/server/index.mjs` 的 `xn(e,t,r,n)` 以 `[x,nodes,groups,hn([],n),so(n)]` 规范 JSON 做 SHA-256，写入 64 位 hex；但 462 的 `hn([],n)` 不含节点 server。511 闭源二进制为 Go，符号 `openbox/panelserver/internal/kernel.MihomoInputsFingerprint`（`mihomo_config.go:1372-1408`）及 `extraTLSSniffPorts` / `subscriptionNodeDNSOrderedEntries` / `CollectDirectHosts` / `CanonicalJSON`；实测 `.5` 原始 `mihomo.inputs` 为 `21e1140cac30b7318d572652319079601b666effa443be78490447babac17c24`（64 字节无换行），合成节点导入后变为 `3ce0453b9b0ab8c38ace8a8685c02c32cde7d4a2ff8c4248bda667fb2b7567ac`。
- 511 精确口径（反推自 Go 符号/汇编并验证）：x 固定 18 个档案键（`ipv6,ipv6Proxy,directBypass,directForNodes,bypassPorts,bypassPortsMode,bypassPortsWhitelist,tun,dns,routing,rejectQuic,clientRoutes,servers,testUrl,testExpectedStatus,chainProxies,nodeScoreWeights,businessPreference`，缺键赋 nil 序列化为 `null`）；`mihomoTlsSniffPorts` 按去 443、去重、数字升序/范围字典序升序（范围 `:`→`-`）后非空才追加；`directForNodes` 非显式 `false` 追加 `nodeDirectResolved:true`；`CollectDirectHosts(nodes, subs)` 同时收节点 server（跳过 `chain` 及 `directNodes=false` 订阅）与全部订阅 URL/官网主机（保序、不排序）；`subscriptionNodeDNSOrderedEntries` 按订阅顺序输出启用订阅的 `[id,{nameserver,可选bootstrap}]`；`CanonicalJSON` 为 Go `encoding/json`（键排序、HTML 转义）后 SHA-256 hex。
- main 改动：`backend/internal/mihomo/inputs.go` 按上述重写 `Fingerprint`（含缺键 null、nodeDirectResolved、`HostsOf(nodes,subs)` 保序、18 键）；`kernelgen.go` 传启用订阅节点 + 用户分组 + 全部订阅（含停用）并写入 `BuildResult.Fingerprint`；`deploy.go`/`deployer.go` 将 `mihomo.inputs` 改为指纹并在部署启动成功后写入（失败/回滚保留旧文件），`ArtifactMeta` 仅留 `DNSMasq`，装配警告并入部署响应 `warning`；`kernelswitch`/`hotapply` 写入/更新指纹；`config.meta.json` 仍写 `nodeDirectResolution` 等元数据。
- 验证：`.5` 原始 DB 的 profile/nodes/groups/subscriptions 原样复算 = `21e114…7c24`；新增 511 规范向量（期望 `b5cc07d7…9a02`）；真机 `.6` 部署后 `mihomo.inputs` = `5c9e1b40c24139e70b9f9864355bd8eaf8a3a1d45150e4aa4c67438882f4b2ad`（与 `.6` DB 独立复算相等）；热更新 `testExpectedStatus=200` → `def989c0…1b56`，恢复后回 `5c9e1b40…`，profile 与基线精确一致、`pendingRestart=false`、`.6` 仍 mihomo、`.5` 仍 sing-box 且旧值不变。
- 剩余：例外 C `businessPreference` 不补（main 丢弃该键 → 缺键 null；同输入算法由 `.5` fixture 证明）；`nodePorts` 按 511 键表不参与；secret/geo-cache 差异保留。


# 2026-12-22 概览页全量对齐 v0.1.511（追加）

- 基准与范围：`.5`(v0.1.511) / `.6`(main，本轮部署 `openbox-panel` sha256 `94b229c95f175198b286d82e26ecc3f798a9a5f91003ddb9f741886b4b05fc0a` 与重建的 `panel/dist` 627 个 gz)；概览页硬件负载、网络状态（站点延迟/六项汇总/四张实时图）、流量洞察（月视图/24 小时曲线/明细/下钻/重命名）、节点评分（评分柱/节点表/评分历史浮层）、DNS 过滤概览；A~G 例外未动。
- 接口对账：`/api/openbox/system/resources`、`/site-latency/history`、`/dns-filter/summary`、`/traffic/{usage,month,day,drill}`（含 `hour`、两种 `drill` 维度）、`/node-quality`（含 `scores`、`scores/history`、`search` 空结果）、`/profile`、`/bandwidth` 与 `POST /site-latency` 的响应键、嵌套形状、键顺序逐项对比均一致（数值差异为两台设备各自流量/检测状态）。
- 前端对齐（反推 511 dist 逐组件改写）：
  - `ValueUnit` 拆分数字/单位（概览 unit-class=text-xs）；`StatisticsStats`、`HardwareLoadCard`、`PanelOverviewCard`（@container、4 列断点、图表 series 名 `statConnections`、label 用 v-tip）与 511 class/结构一致。
  - `SiteLatencyTiles` 改为 511 固定槽柱：柱宽 6/间距 3/边 1/最少 8 槽/图标占位 56px，`data-chart-slot`、空槽灰底、延时 0 满格、最大值只取正数、DOM tooltip（节点 + MM-DD HH:mm:ss · ms/不通）、错误通知 key `site-latency`/`routeTestRequestFailed`。
  - `DnsFilterOverview`/`DnsSparkline`：511 卡片/断点/Top3/颜色/bg-warning、域名经 `domainRewrite`（原域名 → 目标链，最多 8 层，支持 `*.`/端口/scheme）；模板去掉 462 的 RouterLink/title，改 `@mouseenter=checkTruncation`；`setDnsRewriteRules` 由 `fetchProfile`/`saveProfileWithResult` 更新。
  - `DailyTrafficCard`：ValueUnit 多处（月合计/日均/柱顶/图例选中值/明细总/进/出）、`v-tip` 直连说明、错误走 `daily-traffic-error` 通知、小时缺明细 `traffic-hour-no-detail` 通知、月份切换预取+`setTabMotion`+高度/标签条动画（150/250ms）、`displayTotal`、visibilitychange + 30s 轮询、月 tab 按 `monthOffset`、搜索含 key/trafficKeyLabel/设备名（节点维度忽略搜索）、表格 wrapper class 顺序与 511 相同。
  - `TrafficDetailRow`/`TrafficDrillPanel`：去掉 `renamable`，仅 client 且 `ipaddr.isValid` 显示重命名；客户端备注用 `trafficClientNote`（设备别名 > self 标注 > getDeviceName）；行内 tabs/展开列/`bg-base-200/40 app-card-inset`；下钻表格 511 结构、加载/空状态条件、未记录行 HelpTrigger、请求错误通知 `traffic-drill-error`，节点维度同样 `mergeTrafficNodeRows`。
  - `HourlyTrafficChart`：双 probe（含 selected 色变量）、选中小时 markPoint+markLine、补充注册 `MarkPointComponent`、图例 min-h-4/圆点/aria-hidden/invisible、主题字体 watch flush post。
  - `NodeQualityCard`：按 511 重写为订阅摘要 + 评分历史柱 + 展开节点表（六列 grid、`data-quality-node-col`、`LatencyTag` 延迟|评分胶囊/带宽模式、评分提示 previous/provisional、带宽提示、状态徽标、帮助弹窗、搜索防抖 250ms、`allSubscriptions=true`/`details`/`allNodes` 请求、`applySubscriptionScores`+`loadNodeScores(true)`、60s 轮询、卸载清理、监听 `openbox:settings-saved` 重取下载权重）；移除旧节点详情/分页展开。
  - 评分柱状图（用户点名补齐）：`scoreHistory` 最多 60 点，条数 `min(60, floor((宽-1+3)/(6+3)))`（无宽度默认 10，宽 <7 为 0）；空槽 `bg-base-content/10` + `data-chart-slot=empty`，实槽 `detection-bar absolute inset-x-0 bottom-0`；高度失败/null/≤0 为 2px + `bg-high-latency`，否则 `max(3, 2 + min(100,分)/100*(34-2))` 两位小数 px；悬停 `MM-DD HH:mm:ss · N分/检测失败`。`.5/.6` 同宽实测均为 20 槽（容器宽 186/179px 均落入 20 条区间），颜色/高度/空槽/提示与 511 对图一致。
  - `LatencyTag`/`NodeLatencyTip`：LatencyTag 按 511 的 props/根元素/延迟|评分|带宽段、`data-node-test`、`bandwidthEstimate`/`scoreEstimate`/`knownNode`/`fallbackLatency`/`testLabel` 改写并兼容旧 `score/scoreStale`；`refreshNodeScore` 按 511 重测延迟→强刷节点分→静默排带宽并沿用 `node-score-refresh-<name>` 通知。NodeLatencyTip 对齐六页签、标题栏评分（共享 nodeScore）、showNodeName 带宽、`node-tip-tabs` 按钮与 scoped CSS、评分页签 10 条历史（`fetchNodeQualityScoreHistory`→`/node-quality/scores/history?tag=&limit=10`）、`data-node-tip-tab`/`data-node-detection-history`、testable 禁用刷新。
  - `OverviewPage` 进入时取档案（并发请求去重），`requestJson` 写操作成功后广播 `openbox:settings-saved`；`OverviewCtrl` 保留例外 B 的版本/内核文案。
- 后端修复（本轮发现的新差异）：
  - `internal/nodequality/query.go`：订阅与节点原按 `Availability` 降序，511 实测按 **score 降序**（无分最后、同分稳定）；改为 `scoreOrderKey` 并更新测试（`.5` 节点顺序 96/86/85/83/80/73/69/60/44/38/36/35 → 失败无分；`.6` 部署后同规则降序）。
  - `internal/traffic/store.go`：511 的流量视图不出现内核内置 `DIRECT` 与 `dnsmasq` 单独行；新增 `directDisplayName`/`canonicalNodeKey`/`nodeAliases`，读取节点维度表与交叉表时把 `DIRECT`/`REJECT` 及当前内核 direct 类型出站归并到主直连展示名，`Drill(kind=node)` 用别名集合匹配历史行；修复 `.6` 之前 mihomo/sing-box 切换留下的 `DIRECT`/`dnsmasq` 与 `直连` 重复行（`.6` 12-22 直连节点合并为一行，下钻 by host 可查到 7 行）；新增 `TestDirectAliasesNormalized`。
- 真机交互与视觉（CDP，`.5` 与 `.6` 各自新建 profile）：自动测速开关（`config/auto-connection-check` 切换/恢复）、图表暂停（暂停刷新↔继续刷新）、流量三页签/搜索过滤/行展开下钻（`/traffic/drill?...&by=host&limit=200`）/重命名弹窗/月份切换（`/traffic/month?month=2026-11` 后恢复）/统计直连（`?direct=0` 后恢复）、节点评分帮助弹窗/搜索「不存在」空态/展开 17 行、点击站点测速（POST 单站 `sites` 体）请求序列与状态一致；控制台 0 error/warning。节点评分卡折叠 HTML 归一化后结构一致（仅动态文本/ID/数值高度不同）；悬停浮层延时/评分历史截图与 511 一致；700px 窄屏两边都只渲染硬件负载+网络状态。三语概览引用键（374 个）在 zh/zh-tw/en 与 511 键值零差异。
- 双内核：`.6` 切到 mihomo 后概览页 4 张卡、评分柱 20 槽、各接口 200、0 控制台错误；测完切回 sing-box。设备恢复：`.5/.6` profile 与任务前逐字节相同，均 sing-box 运行中、`pendingRestart=false`；`.6` 保留本轮新二进制与 dist，`/tmp` 临时备份已清理。
- 备注：当前两机 profile 未启用 DNS 过滤（`dns-filter/summary` `enabled:false`），该卡按 511 dist 源码逐项改写并对齐接口响应结构，未为渲染而改 profile 开启过滤；流量卡片按 511 的 462 明文/511 行为对齐。


# 2026-12-22 代理页全量对齐 v0.1.511（追加）

- 基准与范围：.5(v0.1.511) / .6(main，本轮部署 `openbox-panel` sha256 `eb445008d128c21e24360b4b3c424310014ae3d9425160bd49082f4bf376b083` 与重建 `panel/dist` 628 gz)；代理页策略/节点/订阅三页签、工具栏与策略设置弹窗、折叠/穿透/故障转移/链式层、节点与组测速、订阅卡片、订阅管理添加/编辑弹窗；A~G 例外未动。
- 静态产物 diff：按 511 dist 组件重写后，`.5/.6` 策略/策略展开/节点/订阅/移动双列页面的归一化 DOM 与截图一致（仅动态延迟/可用数量、例外 E 节点端口按钮、例外 G 的「添加 DNS」按钮差异）；订阅添加/编辑弹窗（订阅/登录/节点来源、展开 DNS 与定期更新、规则/节点页签）归一化 DOM 一致（例外 G：511 的「添加 DNS」按钮未实现，保留单条、禁用删除占位与端口步进器）；策略设置弹窗一致（自定义策略「未生效」徽标差异为两机 profile 数据不同）。
- 交互/请求：CDP 实测策略组闪电（Speed 选择器→仅测当前路径 1 个 job）、节点页组测速（所有-自动 urltest→queue+POST /nodes/latency 17 jobs+expected=""+group delay force=false+proxies/latency-history）、节点单测、订阅卡片测速、订阅刷新、节点点击切换并恢复、折叠全部、搜索、策略穿透弹窗、移动卡片展开，两机请求序列与载荷一致、0 控制台错误。
- 前端关键修复：重写折叠/策略卡片/节点卡片/预览/图标/标题/组内成员/穿透/故障转移/移动卡片/列表/分类/工具栏/页面/滑动；默认 `proxy-preview-type=dots`、`group-proxies-by-provider=true`；订阅弹窗底栏进度、HelpTrigger aria、重命名规则 NumberStepper、CustomDnsFields 行结构与 511 对齐。
- 测速核心差异修复：`store/proxies.ts` 的 `proxyLatencyTest/proxyNodesLatencyTest/proxyGroupLatencyTest` 按 511 `nL/Be/Pl/aL/pz/rL/Al` 重写（队列探测/潜伏任务展开/组 testUrl+expectedStatus/40 批 NDJSON/IPv6 附加/force=false 组复测/故障转移页签摊平/策略组当前路径）；`fetchProxyGroupLatencyAPI` 支持 `force,priority`；`repairStaleUrlTestGroups` 后台测速带 `force=false&priority=background` 并用 `getLatencyByName` 判定；`api/openbox.ts` 新增 `fetchLatencyQueue`；调用点 `LatencyTag/ProxyNodeCard/NodeLatencyTip/FailoverLaneDetail/ProxyChainLayers/nodeScore` 对齐。
- 订阅弹窗参数修复：`AddSubscriptionDialog` 底栏与保存进度（role=status、progress 条）、HelpTrigger aria-haspopup/aria-label、编辑时来源页签 title 去掉、登录表单 grid `app-card-gap`；`RenameRulesEditor` 去除 token title、序号位数改 `NumberStepper`（useId/aria-description）、toggle class 顺序；`CustomDnsFields` 对齐 511 单行（data-custom-dns-server、min-w-32 host、端口 NumberStepper、bootstrap sm:w-40、禁用删除按钮）且按例外 G 不渲染「添加 DNS」。
- 后端修复：`nodegroups.Service.Get` 的 `availableGroups` 排除内置 `kind` 组（.5 仅返回用户组；.6 部署后与 .5 一致）；`groups_test.go` 断言更新。其余接口形状逐项比对（profile/groups/node-quality/scores/latency-history/bandwidth/subscriptions/updates/node-quality/controller proxies+providers/failover status）仅剩数据差异与例外 C（businessPreference 不实现）。
- 双内核：.5/.6 均切 mihomo 实测代理页静态/策略展开/节点页截图与 DOM 一致、组/单节点测速请求序列对齐、0 控制台错误；测完切回 sing-box，profile 与任务前基线逐字节一致、`pendingRestart=false`。
- 测试/部署：Go 定向测试与 vet/交叉构建通过；panel type-check/build 通过；.6 部署新二进制与 dist；storage 测试设置恢复；.6 /tmp 备份清理。

# 2026-12-22 连接工作区（路由 / 连接 / 日志）对齐 v0.1.511（真机 .5 vs .6 追加）

- 基准：.5=上游 v0.1.511（sing-box 1.14.4-openbox-68 / mihomo v1.19.34-openbox.29），.6=main（sing-box openbox-69 / mihomo openbox.32，锁基线差异既有）；.6 部署本轮新二进制与 panel/dist 627 gz。
- 静态 DOM（归一化，忽略动态时间/端口/流量/延迟数值/颜色/数据条数）：登录并生成真实代理连接与日志后，连接页（卡片不分组/搜索/按终端/按目标、表格布局、展开连接详情格式化与 JSON、重命名终端、改分流弹窗与 picker、表头/固定列/行 frame class）、日志页（有数据表格、搜索 google、按目标分组、展开组/子组 tabs、日志详情、改分流弹窗、日志设置弹窗、根级工具栏/滚动结构）、连接设置（卡片/表格自定义、源IP名称删除确认框）均与 .5 归一化一致；按目标分组展开子分组「按分流分组」两边均发 GET /api/openbox/profile/target-routing?target=<host>&first=1 并显示相同 Speed 子组结构（归一化 eq=true）。路由页按规则内容配对卡片（排除 .5 独有 custom port=8443）结构一致；.6 旧 bandwidth 实测 0Mbps 显示 0 为数据差异。
- 日志/连接真实流量：通过 SSH 在路由器本机走 127.0.0.1:7891 mixed 入站触发 DNS/HTTP 流量，.5/.6 均产生相同事件族（sing-box：入站连接来自/前往、出站连接前往、inbound/mixed、直连/代理链；mihomo：[TCP] ... 匹配规则 ... 使用 ...）；两机日志详情、出站链、目标分流按钮、搜索/分组交互正常，0 控制台异常。
- WebSocket：/api/controller-ws/connections 与 /logs?level=info 帧字段结构一致（connection chains/download/id/metadata(destinationIP,destinationPort,dnsMode,host,network,processPath,sourceIP,sourcePort,type)/rule/rulePayload/start/upload；log type/payload[/chains/sourceIP/probe]）。
- 穿透与目标分流：POST /api/openbox/penetration 对 domain/IP 目标补丁后 matched.rule 按 511 摊平 noDomain 守卫 logical（如 ip_cidr / rule_set 提到顶层，去掉 type/mode/rules/invert），IP 命中站点集规则 owner 返回 policy；GET target-routing 快路径只展开手写条目并把含 rulesets 的站点集记 incomplete，.6 由 ~3.5s 降到 ~28ms（.5 ~13ms），full/first 响应匹配一致。RouteComparison 两机请求序列（penetration → terminal-test/capability → terminal-test POST）一致；.6 因 profile 无 .5 的 custom port=8443，firstLayer/entryMode/nativeBypass/assumed 文案与 .5 不同（.5 nativeBypass.enabled=false/blacklist，.6 whitelist），且偶发 terminal-test 连接表采样早期 miss（重跑可见 kernel seen true，属时序/环境）；其余 UI 结构、阶段、详情折叠一致。
- 延迟历史：.5 节点样本带 url/expected、自动测速组带 node/url/expected、selector 组带 node 不带 url、仅当前名字暴露（旧名字在 archive）；main 对齐后 .6 latency-history 从 146 个历史 names 收敛到 28 个当前 names 与 .5 key 集合/字段形状一致，含 archive 保留消失名字、手动探针样本带 url/expected、内置直连/拒绝不入库；nodeTip 时间线按 511 It/qz/wx 优先级过滤。
- 双内核：.5/.6 切 mihomo 后实测日志页（搜索/分组/展开/详情/改分流，归一化 eq=true）与连接页卡片/搜索/设置/详情/重命名/改分流/picker 交互结果与结构一致（数据行数因残留连接不同）；测试后切回 sing-box，profile 与任务前逐字节一致、pendingRestart=false；.6 config.json 与 profile 同基线，config.meta.json 因切换记录有变化、.5 mihomo.yaml 因运行时选择状态变化属既有切换副作用。
- 已知差异：.6 保留例外 E 的 nodePorts/fakeIpFilter、例外 C/D/A 无业务优选/客户端下载/教程激活；.5/.6 内核补丁版本 .68/.69（mihomo .29/.32）既有基线差异；.5 custom port=8443、.6 历史 bandwidth 0Mbps 与旧延迟历史数值为状态数据差异；Go 全量测试中 internal/mihomo（Windows 路径/权限）与 internal/nsprobe（Windows connectex 文案）为既有环境失败，其余包通过。

# 2026-12-22 前端面板背景参数 / 全局圆角对齐 v0.1.511（真机 .5 vs .6 追加）

- 背景参数按钮/滑块：`.5`（511）与 `.6`（main）在 `config/custom-background-image` 非空时 `ZashboardSettings` 都显示右侧圆形参数按钮（`btn btn-circle join-item btn-sm shrink-0` + `AdjustmentsHorizontalIcon`），点击切换插入「透明度」「毛玻璃强度」两格（各占设置网格一列，位于背景行与全局圆角行之间）；无背景 URL 时按钮与两格都不渲染（截图 2 的 `.6` 背景输入为空故自然无按钮）。两机 DOM 原始结构（设置项 + 两滑块 `.setting-item` 父级，svg 归一化）eq=true；滑块 `type=range min=0 max=100/40 class="range max-w-64"`、默认 75/7（测试状态）和改为 30/20 后刷新重开保持值一致；清空背景后按钮/滑块/背景效果隐藏。三语文案键 `transparent` / `blurIntensity` 已对齐。
- 视觉效果：同背景图下 `.5/.6` 根节点 `custom-background-{transparency} custom-background bg-cover bg-center blur-intensity-{blur}`，根 `background-image` data URL、`.card`/`.settings-menu` 的 `backdrop-filter: blur(Npx)` 与半透明背景 `oklab(... / alpha)` 完全一致；透明度 75→30、毛玻璃 7→20 实时切换，刷新保持，无背景时无 `custom-background` 类和模糊效果。
- 发现并修复的既有差异：main `App.vue` 的根 CSS 变量公式原为 panel=R+2、bar=R*0.04，导致 `.card` 计算半径 18px、`.modal-box` 17px（511 均 19px）；已按 511 runtime `hR` 改为 field=R、card=R+1、panel=R+3、`--radius-box: var(--app-radius-panel)`、selector/field/nav 指向 field、bar=(R+3)*0.04、round=9999px。修复后两机根 style 变量逐项相同（16/17/19/0.8px/9999px），computed style 差异清零。
- 双内核/状态：`.6` 切 mihomo 后前端面板背景按钮/滑块/计算样式仍与 `.5` 一致（0 控制台错误）；测完切回 sing-box。两机 profile 原始响应与基线逐字节一致，storage 与 `background-image` 内容与测试前快照一致，`pendingRestart=false`；`.6` 保留最新 `panel/dist`，无本轮 /tmp 残留。仅 `panel/src/App.vue` 的根 CSS 变量块有代码变更，未改 backend。

## 2026-12-23 v0.1.526 「改分流」规则集匹配 / incomplete（追加）

- 差异：main v0.1.511 期间为了速度把 target-routing GET 改为仅手写条件快路径，凡是站点集带 rulesets/ruleUrls 就整体 `incomplete:true`、规则集不返回命中、first=1 返回 null；v0.1.526 修复了压缩规则库下漏显示已有分流及未核对完整误报兜底，且 462 明文已实现同样的规则集实际核对（`DF` 逻辑）。
- 对齐：`policyentries.Service.RuleSetEntries(ctx, tag, rawURL)` 从随包规则库 geodata 解码 geosite-/geoip- 或按 URL 拉取 list-* 条目；`targetrouting.FindWithOriginal` 逐规则集核对命中（source=ruleset、removable=false，type=geosite/geoip/ruleUrl/ruleset，value 原链接或 tag），顺序为 custom → override → 站点集（规则集先于手写字段 domain/domain_suffix/domain_keyword/ip_cidr）；可核对时 `incomplete:false`，仅缺失/非法 tag/解码失败/无法完整展开（Unverified 未命中）/超过 200 条时 true；`original` 参与匹配（与 462/526 的 Jf/Ad 一致，含方括号 IPv6 合法、IPv4 方括号与 `*.` 开头非法）；target-routing GET 响应新增 526 的 `probeTarget`（域名或单 IP，非 /32 /128 CIDR 无匹配 original 时为空串）；`first=1` 仍校验 type 且命中第一条即停止；`ip_cidr` 必须带 `/` 并按掩码网络地址核对。
- 真机：.5(v0.1.526 压缩规则库) 与 .6(新二进制，随包规则库) 53 个 GET 查询原始响应逐字节完全相等；含 google/baidu/cloudflare/example.org、IP 与 IPv4/IPv6、original 边界、first=1 错 type、非法输入。仅只读查询，两机 profile 未变。

## 2026-12-23 v0.1.526 目标连通性测试（追加）

- 后端：新增 `POST /api/open/probe/url`（526 新接口，462 无）。按 .5 实测对齐：错误 400 `{code:"INVALID_REQUEST",message}`；fast 用内核 Clash API delay（`direct` 别名映射内置直连标签）；full 用 `/proxies` now 链解析叶子（直连叶子统一显示 `直连`并标 `isDirect`，mihomo DIRECT/REJECT/REJECT-DROP 兼容，Reject/RejectDrop 记 blocked），直连本进程 HTTP/TLS 探测，代理叶子走临时 sing-box HTTP 代理；HEAD/GET 返回 status/delayMs 并按 expected（默认 200-399、`*`、区间、`/`或`,`）判 `HTTP n 不符合预期 x`；TLS 仅 full+单 https 出口，标 certificateError/nonTLSResponse；timeoutMs 默认 6000、钳制 500–10000；响应不做 HTML 转义。新增 `internal/urlprobe`、`internal/api/probeurl` 与单测。
- 前端：`ConnectionTargetRoutingDialog` 对齐 526（测试按钮、下拉 dialog 网格、一键全测/逐组测试、添加 pending 保留结果、incomplete toast、键盘导航、端口标签）；新增 `ConnectionRoutingTestButton`、`useTargetRoutingProbe`、API `probeTargetURL` 与查询 `probeTarget`；`LatencyPill` square；按钮/连接分组 targetPort/日志 routingPort/路由对比 port 贯通；三语 12 新键与英文 4 键更新。
- 真机：sing-box 下参数校验 39 项、行为 24 项对比一致；mihomo 下两机切换后别名/直连/代理/blocked/REJECT-DROP/fast/full 矩阵 0 差异，再切回 sing-box；UI .5/.6 文本与归一化 DOM 一致（动态 delayMs/时间戳/主机 URL/延迟着色除外），0 控制台错误，未写 profile（两机 profile 与基线逐字节相同、pendingRestart=false）。

## 2026-12-23 v0.1.526 直连不进内核入口旁路（追加）

- 差异：main 纯 TUN 构建只把 core `nativeBypassPlan` 交后端解析，却未把解析结论回传 core 重装配，导致 config 缺 `obflip-byp-*` rule_set / tun `route_exclude_address_set`、flip 文件不重写；`fakeIpPools` 在 IPv6 关闭时只有 v4 池，而 526 nativeBypass 始终扣固定 v6 池 `2001:2::/49`（v4 可用档案 `fakeIpRange` 覆盖，已在 .5 用 198.20.0.0/15 实测）；纯 TUN `entryMode` 仍算 whitelist（526 固定 blacklist + 专用 reason）；526 `firstLayer.nativeBypass` 生效时新增 `via: nft|route`（buildInputs 副本不带）；`flip.bypassContent` 裁剪集合 526 写 `sha1(join(cidrs,"\n"))` 前 16 位；原因文案 526 由「站点集」改为「目标分流」。
- 对齐：`core`/`entrybypass`/`mihomo.directIP` 文案改「目标分流」；`singbox.Generator.BuildWith` 新增 `System.ResolveBypass` 两阶段（`nativeBypass` 传回 core 重新 configDetailed，纯 TUN 才需要；`Built.Bypass/Profile` 保存解析与 patch 结果）；`Files.ResolveBypass` 与 mihomo `bypassPoolsForProfile` 补默认 v6 池并跟档案 fakeIpRange；`kernelgen` 纯 TUN entryMode 固定 blacklist + `mihomo.NoNftEntryReason`；`entryBypassMap` 生效时加 `via`，`buildBuildInputs` 去掉 buildInputs 副本的 `via`；`singboxmeta.trimmedCIDRHash` 输出 `sha:` 指纹。
- 真机：sing-box 下 .5/.6 同 cleared 档案 `firstLayer.nativeBypass` 全字段、`entryMode`、`flip` 整段、`buildInputs.nativeBypass`、tun 入站、42 条 `route.rule_set` 及旁路 `.srs` sha256 全部一致；mihomo 临时切换后纯 TUN `firstLayer` 一致；测试后切回 sing-box，.5 恢复基线 profile 原始响应逐字节一致（8794 字节）、config/entry nft 与基线一致、`pendingRestart=false`。

## 2026-12-23 v0.1.526 Mihomo 仅使用 IP 规则时可关闭 FakeIP（追加）

- 差异：main 在 FakeIP 关闭时 `RoutePlan` 直接跳过直连 IP 计划（`if fakeIP`），而 526 只要没有按域名走代理/拒绝的规则就仍计算直连 IP 段（有域名规则时才整份放弃）；526 还把策略手写 `ipCidr` 与私有段交集（排除本机 LAN 与 TUN 保护段）从 `GEOIP,lan` 规则中挖掉；`firstLayer` 在 autoRedirect 时补 `directIpBypassCount`，白名单入口补 `sourceScopedFallback`，entryMode/nativeBypass 的 directBypass/FakeIP 原因按 526 区分；directBypass 关闭时不解析节点直连 CIDR 且保留 `nodeDirectResolution.cidrs:null`；DNS split 关闭时不生成 `ob-dns-*` nameserver-policy/provider；前端提示增加 `split===false` 并更新三语文案。
- 对齐：`mihomo/routeplan.go` 始终调 `BuildDirectIPPlan` 并新增 `directIPDomainBlockReason`；`directip.go` 新增 `policyDirectPunchCIDRs`（私有段+保护段），`BuildInput/kernelgen.Deps` 增 `LocalSubnets`，`compile.go` 增 `PolicyDirectCIDRs`，core `mihomoTargetRules` 生成 `GEOIP,lan` 排除规则；`buildconfig.go` 调整元数据与节点直连解析；`dnsconfig.go` 在 `split` 内生成 `ob-dns-*`；前端 `DirectBypassCard.vue` + 三语更新。
- 真机：mihomo 六组变体 A~F 的 `firstLayer` 字段、`mihomo.yaml.rules`、`rule-providers` 与 .5 一致（仅既有 `mihomoDirect`/DNS 上游环境差异）；测试后两机回 sing-box 并逐字节恢复基线档案与 .6 selections，`pendingRestart=false`。

## 2026-12-23 v0.1.512～513 订阅/节点事务化保存与刷新并发保护（追加）

- 差异：main `persist`/`Delete` 分两次 `st.Save` 写 nodes 与 subscriptions，中途失败留半截状态且返回错误但已部分落库；`Refresh` 持全局锁包住网络拉取，没有 526 的订阅刷新代际/旧响应丢弃，也缺少 `subscriptionRefreshGuard` 对应的 409/400 语义。
- 对齐：`store.SaveMany` 单 SQLite 事务写多键+提交后通知；`subs.persist/Delete/Restore` 走事务并在成功后清理会话/失效在途刷新；`refreshguard.go` 按 id 维护刷新代际与非刷新修改序号，`Refresh`/需拉取的 `Update` 在锁外拉取、提交锁内丢弃旧请求或提示记录已改，慢 Update 合并并发元数据修改；`schedule.go` 跳过被更新刷新取代的定时刷新；API `errStatus` 映射 409/400。
- 真机：.5/.6 延迟订阅源三组并发/改名场景（并发刷新旧请求 409、刷新中改名 400、慢来源更新合并改名）状态码、错误文案与最终记录一致；测试后两机恢复 SQLite 备份，profile、订阅列表、config/meta/entry nft 与基线一致，`pendingRestart=false`。

## 2026-12-23 v0.1.514 备份恢复单事务与写库失败错误治理（追加）

- 差异：main 备份导入逐服务顺序写，`PartialError` 明确「已写不撤销」，中途失败留下档案/订阅/节点组/设置半截状态；多处落库错误被 `_ =` 静默丢弃（密码、配置、DNS 过滤、带宽历史、DNS 接管记账、订阅登录凭据、节点组默认组、旧档案修复标记等）。
- 对齐：新增 `store.Backend` + `store.Tx`（SQLite 单事务、`BEGIN IMMEDIATE`、提交后按 key 通知、读优先 `writeGate` 串行隔离），备份导入通过 `profiles.ReplaceTx / subs.RestoreTx+CatalogTx / groups.RestoreTx / shares.ReplaceTx / panel.ReplaceSettingsTx+SetBackgroundImageTx / contentFilter.RestoreBackupTx` 把档案、订阅节点、订阅分享、节点组、面板设置（含聚合行迁移与密码保留）、内容过滤、背景图放进同一事务，任一步失败整份回滚且不触发 `OnChange`；面板设置事务写入在真机 `.5/.6` 与 526 成功导入/非法 400/恢复导入行为一致。
- 错误治理：认证密码哈希与官方两行原子写（`加密保存登录密码失败`/`保存登录密码失败`）；`subs.Delete` 订阅与登录凭据同事务；DNS 过滤 `MarkApplied`/统计落盘、客户端配置轮换清除设备与同步时间、带宽历史、DNS 接管查询日志状态、流量直连出站名保存失败均显式返回/记录；`nodegroups` 默认组、profile 旧默认值修复标记失败记录日志；`panelseed.Repair` 读取失败返回错误。真机 `.5/.6` 导入对比并恢复两机 SQLite 基线与 `pendingRestart=false`。


## 2026-12-23 v0.1.517 API 密钥与权限组管理（追加）

- 差异:main 无 API 管理页/API Key 鉴权(只有 Cookie 会话);v0.1.462 `.7` 的 `/api/openbox/api-keys*` 等均为 404 且无 ApiKeysPage 资源;v0.1.526 `.5` 提供 `/api/openbox/api-key-groups*`、`/api/openbox/api-keys*`、`reveal/rotate/disable-all/audit`、Bearer `obk_` 密钥鉴权、16 模块权限矩阵、持久化审计(300条)与拒绝遥测、`.api-key-seal` 本机封存、CLI `api-key disable-all`、client-config API Key 脱敏及改密同时停用全部密钥。
- 对齐:按 `.5` 实测字段/状态码/错误码实现全部接口与中间件 scope 规则(共享 profile 的任选 scopes、管理/认证/凭据/分享码硬禁止、未知路由默认拒绝、越权 `SCOPE_DENIED`/`ROUTE_HARD_BLOCKED`、失效/停用/过期 401 码);审计事件与 CLI 输出契约一致;前端新增「设置 → API」页签与权限组/密钥/操作审计三块及 129 个上游 526 三语键,改密弹窗增加活跃密钥/停用选项。
- 真机:`.5/.6` 接口矩阵(建组/建密钥/列表/明文/编辑/启停/轮换/全停/删除/审计筛选/拒绝遥测/CLI/改密停用/健壮性错误码)逐项对照一致;Edge 无头浏览器实测 API 页签全部交互与响应式布局,无控制台错误;测后恢复两机 SQLite 基线,导出备份/profile/`pendingRestart=false` 与基线一致。

## 2026-12-23 v0.1.526 API 密钥缺口补齐（追加）

- 差异（补齐前）：封存密文未带 AAD 无法跨版本解密；缺 Key 限流/重型探测窗口/无效凭据 IP 锁定与查询参数传 Key 拒绝；scope 矩阵部分路由与硬禁止清单偏差；profile PUT 缺字段级权限（未知字段未拒绝）；API Key 管理变更与 server reveal 缺 CSRF；活跃流计数所有在途请求且撤销不发上游 401/403 文案；审计缺 api_denied 去重/多词搜索/非法 source 400/key_deleted 字段差异；缺 `/api/open/{whoami,manifest,logs/recent}`；共享服务器凭据未封存/脱敏、缺 reveal 端点与审计；客户端配置下载条件与 API Key 备份明文凭据限制不足；API 页 DOM 与上游 526 不一致。
- 对齐：`internal/secretseal` 统一 AES-GCM + AAD（API Key `openbox-api-key-v1:<id>`、服务器 `openbox-server:<id>:password|obfs`，独立 `.server-secret-seal`）；KeyRateLimiter/HeavyProbeGate/InvalidIPLimiter 与 429 响应头/体；query 参数禁止；完整 scope/硬禁止表与 `/api/open/whoami|manifest|logs/recent`；profile 字段级权限（未知/管理员字段同样 `deniedFields`，requiredScopes 非空才带）；同源 CSRF；StreamRegistry 只跟踪订阅更新长轮询（每 Key 4 条、撤销 401/403 文案、revokedStreams）；审计去重/AND 搜索/100 行/非法 source；全部边界校验文案；密码禁用态 ACCESS_PASSWORD_DISABLED 与 auth pending 状态；API Key 备份明文凭据 403；共享服务器封存/脱敏/reveal/占位保留/clear 标记与恢复；前端 API 页 DOM/aria/折叠/矩阵/弹窗/审计/帮助对齐，例外 H 文案差异仅 `apiKeysModules.subscriptions.desc`（已登记 VALUE_DIFF_OK）。
- 真机：`.5/.6` API 缺口 101 项（除实际耗时 retryAfter、随机 ID、设备 meta 版本外 0 差异）、服务器凭据 23 项、活跃流 17 项、密码禁用 15 项均一致；双向封存兼容与缺/错封存 409 文案一致；wrapper `disabled=1 signaled=1`；Edge DOM 对比结构一致（例外 H 文案除外）；测后恢复两机基线，profile 8794/8521、`pendingRestart=false`。

## 2026-12-23 v0.1.516～517 双内核热更新/切换选择一致性与原子回滚（追加）

- 差异（补齐前）：main 只有单键 `selections` 快照、无待生效选择区与事务提交；切 selector 走控制接口代理后不持久化，下一次热更新/部署可能用旧快照覆盖；组改名选择迁移与档案引用迁移分属两次非事务写；热更新写配置/提交失败不回滚已换的内核出站；mihomo 整份 reload 后写盘或提交失败不回滚内核；内核切换失败/取消回滚不重新对齐 DNS，且无并发切换互斥；热更新重建 selector 后不恢复仍有效的旧选择；三处选择读取源未合并待生效选择。
- 对齐：新增 `mihomo.SelectionsStore` 的 `GetPending/Effective/SetPending/SetPendingOverride/ClearPending/SetChoice/SnapshotForHotApply/CommitHotApply/RenameGroups`（`selections-pending`，`store.BeginTx` 原子事务、基线比对防覆盖、不复活并发改名键、消费清理与损坏 JSON 严格报错）；新增 `internal/selectors` 按新配置 selector 成员表恢复选择（mihomo 内置名换算 `DIRECT/REJECT`）并在迁移失败时回滚已切组；`profile.Service.PersistSelectionDefaults/RenameGroupReferences` 在存储锁内写回默认出口与归一改名引用；`hotapply` 双内核、`singbox/mihomo` 部署器、`kernelswitch` 接入快照/迁移/提交钩子，失败/取消不提交，热更新失败与提交/迁移失败回滚内核与配置并标记 `RollbackFailed`；`kernelswitch.Switch` 串行化并修复取消/失败时恢复 DNS 接管；`controllerproxy.OnSelectorSwitch` 在成功的 selector PUT 后立即写快照/同值待生效并写回默认出口、触发热更新，装配、DNS 计划、clientbuild 使用有效选择视图；待重启指纹改用 core `routingFingerprint`（v3，忽略默认出口/备注），默认出口写回不再误报待重启。
- 验证：新增上述单元测试；`go vet ./...`、受影响后端包测试与双架构交叉构建通过；全量测试仅既有 Windows 用例失败。真机 `.5/.6`：选择切换/并发/无效成员 14 项外部对照 0 差异；组改名迁移与回滚两机一致；`.6` mihomo 内核切换选择验证并切回；测后两机恢复基线（profile 原始响应逐字节一致、selections/pending/raw profile 一致、etc 8 个产物 sha256 一致、`pendingRestart=false`）。

## 2026-12-23 v0.1.516～517 故障转移逻辑目标、并发切换与内部出站保护（追加）

- 差异：main 旧实现 failover 直接使用 `lane.Ref` 且无空指针防护；mihomo 下计划 rejectTag「拒绝」与内核成员 `REJECT` 对不上导致 `kernel-mismatch` 不测不切；切换在锁外 Select/读回，旧轮次可跨 Refresh/Recheck/SetPlan 覆盖新计划；无 `openbox/failover-state` 重启恢复；controllerproxy 对 `__fo:`/`__uf:`/`__ob:` 内部出站 PUT 无拦截且主程序不通知 failover 取消/刷新；mihomo 切换不重排 `mihomo.yaml`/不合并快照/不清理失败连接；真机还发现 P0-1a `store.Update` 恒写原样 profile 触发热更新循环并重置 failover 选择，以及热更新无变化仍迁移选择把实时选择改回旧快照。
- 对齐：新增 failover 逻辑目标/拒绝别名解析、`switchMu` 串行化与组身份+seq 校验、`CancelForTags/RefreshForTags`、`openbox/failover-state` 持久化（脏比对、派生组清理、失败不阻断）；controllerproxy 403「不允许直接切换内部保留出站」+ 手动页签白名单 + before/after 回调；`PersistMihomo`（`mihomo.PersistFailoverSelection`+快照合并）与所有内核非内部目标的 `PersistSelection` 快照持久化；mihomo 失败连接清理 HTTP 重试；`ClashKernel.Control` 双内核控制解析与 `KernelSelectAt/KernelReselectAt`；`store.UpdateIfChanged` + profile 无变化不写库；hotapply 无变化无 pending 跳过选择迁移/提交、migrate 选择优先级改为快照 < applied(实时) < pending。
- 验证：新增 failover/controllerproxy/mihomo/store/hotapply/profile 单测；`go vet ./...`、交叉构建、受影响包测试通过，全量仅既有 Windows 用例失败。真机 `.5/.6` sing-box 对照（强制自动切单节点/多节点、状态落盘/恢复、页签重排/重启、手动页签/父组切换、内部 tag 403、快照持久化）11 组字段全部 SAME、DIFF_COUNT 0；`.6` mihomo 验证拒绝别名解析、`mihomo.yaml` 重排+快照、内核重启保持选择、内部子组切换不误写快照、无断连清理失败日志；测后两机恢复基线（二进制/SQLite/etc/profile/selections/failover-state 全量一致、`pendingRestart=false`）。

## v0.1.516 DNS 接管/入口规则/热切换取消原子回滚（P0-2，对齐 526）
- 新增：`system/dnstransition.go` 的 `DNSTransitionGuard`/`DNSTransitionRules`（`table inet openbox_dns_transition`、`nft -c -f` 校验、`detach` 取消后清理）；接入部署/内核切换/预检 `dnsGuard`。
- 新增：`system/entryapply.go` 在线替换入口 nft 表并保留 `dns_out`/`terminal_dns_*` 守卫链；`store/file_snapshot.go` 文件快照。
- 加固：`DNSTakeover.Snapshot/ApplyWith` 快照回滚；`ApplyFirewall` 失败 revert firewall + startup 恢复；`singbox` 配置/入口成对回滚、`RecordFirstLayer` 失败回滚；`mihomo.WriteArtifacts` 与 `restoreKernel` 全量产物恢复；`FlipSyncer`/`hotapply` 支持入口/DNS 在线更新及失败/取消回滚（flags/entry/DNS/meta/config）；`kernelswitch` 用 DNS 快照恢复切换前接管现场。
- 边界：不新增 526 的 `SwitchMihomoSelection`/`policy-selection` 端点；`RestoreDNSTakeover` 的 `cachesize/max_cache_ttl` 属 v0.1.521，未纳入本项。
- 验证：新增 `system`（dnstakeover_snapshot/dnstransition/entryapply/firewall_rollback）、`mihomo` deploy_rollback、`hotapply` entry_dns 测试；`go vet ./...`、amd64/arm64 构建、受影响包测试通过（mihomo 既有 Windows 用例除外）。真机对照待批准后补。

### 真机对照补充（2026-12-24）
- `initdstate.Prepare` 同步更新顶层/firstLayer/restartSnapshot 的 dnsMode，避免从 dnsmasq 切 hijack 时 init 脚本因残留旧 `dnsMode` 误接管；domains 模式保留用户 `noresolv`（对齐 462/526）；`Applied.RecordEntry` 仅清除入口在线应用覆盖的 `bypass_ports` 明细，热更新 applied.changed 计入入口变更。.5/.6 真机对照（正常部署、dnsmasq↔hijack 模式切换、dnsGuard 预检、bypassPorts 在线入口更新与 pending 清零）通过并恢复两机基线。

## v0.1.514～517 目标分流解锁可靠性与双内核派生组（对齐 526）

- 对齐：`unlockSchedule` 默认/校验/备份导入导出；`routing.policies[].unlockFilter/unlockFilterMode` 校验（13 能力项、大小写与空白规整、去重升序、最多 32 项、Netflix full/originals 互斥、未知能力项、custom/fallback 拒绝）与保存规整；profile 归一后 `unlockFilter` 排序、`and` 省略模式键。
- 账本：`openbox/unlock-schedule-state` 持久化节点/能力/平台状态/限流退避/关联 hold/NextRetryAt/BackoffPending/MissedPeriodic/HotApplyState/LastCompletedCycle/ScheduleKey 与运行元数据；启动恢复、hold 清扫、旧缓存键迁移、旧结论保留、指纹 token 继承。
- 调度：定时/增量复测（只探策略要求平台）、`RunNow`/强制复测、429 退避与唤醒、missed periodic、重启恢复、时钟回拨保护、并发去重/取消、热应用失败保留安全态并重试；`GET /unlock-schedule/status` 与 `POST /unlock-schedule/run` 响应字段/文案按 526 对齐（含 `hotApplyPending`/`hotApplyState`、策略级 `policyId/status/logicalTarget/effectiveOutbound/filter/filterMode/matchedCount/totalCount/untestedCount/matchedNodes/untestedNodes/excludedManualLanes/updatedAt`）。
- 双内核：按目标自动组过滤节点，生成 `__uf:<组id>:<hash8>` 类型/选项克隆组 + `__uf:p:<策略id>` 包装 selector；无匹配目标 `__uf:block` 严格拒绝；同指纹复用、派生组/规则/成员孤儿清理；策略规则/目标覆写/终端出口统一改指包装 selector；mihomo 与 sing-box 行为一致。
- 热应用/快照：sing-box 解锁规则结构变化返回 `ok:false, reason:"route", message:"目标分流解锁规则结构已变更，需要重启内核后生效"`（不误报 applied）；部署/切内核成功清错重试；`__uf:` 内部组不进入选择快照/迁移/默认出口回写；核心 routing 模型与指纹纳入 `unlockFilter`，`unlockSchedule` 忽略待重启指纹。
- 已知差异（非本项新增语义）：`pendingRestart.reasons` 保留本仓既有 `["route"]`（526 为 `["dns","route","routing"]`）；旧 `node_unlock_records` 表未直接读取（旧 main 无持久化解锁缓存，保留 `node-unlock-cache`/`node-info-cache` 迁移入口）。

## v0.1.514 升级事务持久化/中断恢复与策略排序串行化（对齐 526）

- `scripts/update.sh`：移植 526 的 `.update-tx` 事务状态持久化（`backing_up`/`swapping`/`verifying`）与 `recover_interrupted_upgrade`（state/孤儿 `.old`/Go `node.old` 特判/new_only/initd+meta+脚本备份恢复、面板停启、失败保留现场），以及 swap 前遗留 `.old` 处理、`rollback_components` 事务备份优先、`verifying` 标记、健康门 `meta.json`/SQLite 检查、提交点先删事务目录再删 `.old`。事务块与 526 逐字一致；仅未引入 526 回滚失败路径里的 `openbox_clear_wan_rules` 调用（多 WAN 属例外 H，当前 update.sh 既有路径未调用该清理）。
- 面板策略显示排序：按 526 `saveSiteSetDisplayOrder` 语义实现串行 Promise 链 + 序号冷合并最新状态、服务端返回顺序采纳、最新失败回滚到已确认顺序并抛错（过期失败静默），`PolicyDisplayOrder.vue` 失败时恢复拖拽行；无新增后端端点或字段。
- 验证：`sh -n`、6 项隔离 shell 事务恢复用例、15 项 store 行为模拟、`vue-tsc`/`vite build` 通过；未修改 `.5/.6` 基线。

## v0.1.515 订阅登录会话事务写库、节点重名顶替引用迁移与缓存隔离（对齐 526）

- 差异（补齐前）：`Login` 立即 `sealPassword`+`saveSession` 非事务写库，密码加密失败只记 WARN 继续，预览失败清理失败也只记日志；`Create/Update/Refresh` 的订阅+节点保存不含登录凭据；登录 meta 缓存只按 loginID 存 30 秒，不校验会话凭据/URL/UA 变化，重登后并发旧结果可回填；自动重登失败直接报错、无 526 降级文案；`Update` 不检查节点与非节点出站重名、无开启定期更新的已存密码校验；节点刷新/重命名后不迁移组、档案或选择快照里的旧节点名引用。
- 对齐：登录会话先存内存 pending（加密密码），`persistTx` 在单 SQLite 事务中原子提交订阅、节点、登录凭据（新会话/已有会话字段合并更新/重登变更）与节点改名引用迁移；`hasSavedLoginPasswordInTx` 在更新事务校验开启定期更新所需密码；`updateLoginSessionInTx` 语义由 `saveLoginSessionInTx` 合并更新承担；`accountInfo` 缓存按 `sessionSignature`+修订号隔离与并发去重，重登/保存/删除更新内存状态，失败回滚不改缓存；自动登录失败分别降级已有元数据/上次订阅链接并返回 526 文案与 `warning` 字段；`nameConflict` 对齐出站占用者标签与创建/更新两套原文；迁移覆盖 `selections`/`selections-pending`、组 `members` 与 `lanes[].members`、档案 chainProxies/policies/fallbackDefault/custom tabs/rules/clientRoutes/servers 的 outbound/upstream/default；节点顶替映射用稳定字段指纹一步同时替换，写入失败整体回滚。
- 验证：新增 `internal/subs/v515_test.go` 及更新 `login_test.go`/`nameguard_test.go`；受影响测试包、`go vet ./...`、Linux amd64/arm64 构建通过（`internal/mihomo` 仅既有 Windows 路径/权限失败）；未修改 `.5/.6`。
- 边界：未引入 526 的 `proxyOutbound`/登录 proxy 缓存字段、预览节点/快照缓存（属 512 条目，后已由后续 512 小节实现）与备份登录凭据导入导出（517）；未移植 516 的持久节点身份追踪/自动序号漂移保护。

## v0.1.516 自动重命名序号漂移节点身份追踪（对齐 526）

- 差异（补齐前）：`sub.Node` 无 `autoRenameBase`，`subs.rename.apply` 不产出/清理自动命名模式，后续无法区分自动序号节点与手工改名节点；`subs/nodemigrate.go` 只对单订阅 before/after 用整份 Fields 的原始指纹贪心配对，无 `originalTag`/模式/去重根分桶规则，重复同指纹节点或重排时可能错配，也不覆盖整份节点池。
- 对齐：新增 `internal/nodeidentity`：`Fingerprint` 规范化连接结构与协议字段并排除元数据/凭据；`StripOneDedupeSuffix` 仅剥 `-N`（N≥2 无前导零）、`DedupeTagRoot` 循环剥；`MatchesAutoRenameBase` 按 `{seq}` 切模式检查前后缀+纯数字并可逐层剥去重后缀；`Renames` 按 `(subscriptionId, fingerprint)` 分桶，桶内 priority `originalTag` 一致 > 自动模式一致 > 精确同名/去重根 > 同手动/同自动余项顺序兜底，自动/手工混合且原始名不同不兜底，返回一步 `oldTag→newTag`。`sub.Node` 加 `AutoRenameBase`，`apply` 按 526 模式生成并随备份/storage/client `source.nodes` 透传。`Update` 慢路径与 `Refresh` 用整份旧/新节点池 `computePoolRenames` 并复用 515 事务引用迁移。
- 验证：新增 identity 向量测试与 `subs/v516_test.go`、扩展 `rename_test.go`；受影响包测试、`go vet ./...`、Linux amd64/arm64 构建通过（mihomo 仅既有 Windows 失败）；未修改 `.5/.6`。
- 边界：未引入 `proxyOutbound` remap（512）；未新增 ClientCall/API；516 其它独立条目不在本项。

## 2026-12-24 v0.1.515 真机对照差异修正（追加，对齐 526）

- 差异（`.5` 526 / `.6` 旧构建）：`.5` Login/Preview `account` 无 `hasSavedPassword`；密码仅随 `autoUpdate.enabled=true` 的订阅保存事务加密写入密文，未开启时再 PATCH 开启返回 400 原文；旧 main 登录即封存且 `hasSavedPassword` 固定 true。`.5` Preview 缓存过期且旧凭据失效直接 400「站点登录已失效,请在登录页重新登录」，不自动重登不降级；旧 main 降级返回元数据。`.5` Refresh 有密文先自动重登，失败但现有会话可用时返回 `degraded:true` + `自动登录失败（…），已降级使用已有登录状态刷新`，再失败降级上次订阅链接；两边失败错误 `<主错误>；降级拉取上次订阅链接也失败:…` 不含中间 warning。`.5` Preview 含账号 `usage` 兜底、账号 `at`、默认 UA `clash.meta/1.19.20`；Refresh 更新订阅 URL 与账号/用量元数据；旧 main `usage:null`、旧 URL 未更新。
- 对齐：`loginSession.Password` 仅内存 pending 明文（`json:"-"`）；`Login` 不封存不建 `login-secret`；`saveLoginSessionInTx` 在事务内用 `loginKeyTx`/`sealPasswordWithKey` 按目标记录 `autoUpdate.enabled` 才封存，失败 `保存登录密码失败:%w` 并回滚整事务；未开启只清明文。`accountInfo` 不设 `hasSavedPassword`，`Account.At` 抓取毫秒；`List` 动态补 `account.hasSavedPassword`（存储 `accountMap` 清掉该键）。`Preview`/`PreviewNodes` 不再自动重登/degrade；`loginResolvedRefresh` 实现 Refresh 专属自动重登/现有会话降级/强拉元数据；`loginRefreshFailureKind` 仅自动重登失败才用 `自动登录失败`；`rebuild` 两边失败错误去掉中间降级段；`SaveResult.Degraded` 在有 warning 时置 true；`resolved.usage` 兜底进 Create/Update/Refresh，Refresh 提交写回 URL/URLs/URLEntries/Account/UserAgent/Usage；默认 UA 与候选更新；封存导致的会话签名变化保留账号缓存。
- 验证：更新 `login_test.go`/`v515_test.go`（未开定期更新不封存与 PATCH 400、封存失败事务回滚重试、Preview 不重登不降级、Refresh 自动重登 URL/用量/账号、已有会话降级 `degraded:true`、无密文失败分类、两边失败原文）；受影响 12 个后端包、`go vet ./...`、Linux amd64/arm64 构建通过。真机复验（`.5` 526 / `.6` 部署 `9d44ba18…`）：登录/列表 `hasSavedPassword`、无 `autoUpdate` 创建后 PATCH 400、登录/预览字段与 UA/`at`/`usage`、Preview 旧凭据 400、Refresh 自动重登 URL/用量/账号、已有会话降级 `degraded:true`、上次链接降级、两边失败错误原文全部一致；恢复两机基线（面板 hash 原值、API 备份逐项一致、`pendingRestart=false`、临时文件清理）。仅假站点内部 `user/server/fetch` 与失败 `/sub` 请求计数存在非响应层差异。

## 2026-12-24 OpenWrt 离线安装包与安装/升级收尾（v0.1.514、v0.1.515，追加，对齐 526）

- 差异：本地缺上游 Release 的 `.ipk/.apk` 产物及生命周期钩子；`install.sh` 缺 `--file` 离线安装与离线依赖跳过，下载中断只清 TMP_DL 不终止子进程/半成品；`update.sh` 缺下载子进程跟踪清理、probe `INT=130/TERM=143`、离线依赖跳过；`uninstall.sh` 缺 `.update-tx` 清理、`OPENBOX_FROM_OPKG` 包卸载分支及 opkg/apk 登记清理。
- 对齐：新增 `backend/packaging/openwrtpkg`（Go 打包器 + 嵌入 hook 模板），生成 `open-box-<ver>-openwrt-<x64|arm64>.{ipk,apk}` 与 `.sha256`：IPK 外层 gzip tar + `debian-binary`/`control.tar.gz`/`data.tar.gz`；APK 两段拼接 gzip（control 含 `.PKGINFO`/生命周期钩子，data 带 `APK-TOOLS.checksum.SHA1` pax，`datahash` 为 data gzip 流 SHA256）；载荷映射 `/opt/open-box`、init 脚本、`/usr/bin/open-box` 软链接、LuCI 视图/menu/ACL；钩子对齐 526 的架构/内存/存储校验、停内核等待退出、首次清理保留 `data/`+`etc/`、既有 `panel-port` 保留（旧 sqlite 2026/新装 3036）、面板自检、离线依赖提示、面板启动与内核 deploy、prerm 包卸载回调。`install.sh` 移植 `--file`、`OPENBOX_OFFLINE_DEPS`、`cleanup_install_dl`、`_DW_ACTIVE_PID` 与 `INT=130/TERM=143`；`update.sh` 移植 `_DWP_ACTIVE_PID`/cleanup kill、probe trap 拆分、离线依赖分支；`uninstall.sh` 移植 `.update-tx`、`OPENBOX_FROM_OPKG`、opkg/apk 登记清理。`build-package.sh`/`release-backend.yml` 接入产物与校验。
- 边界：不移植 `openbox_clear_wan_rules`（例外 H）；保留 `REPO=timeflysoon/Open-Box` 与例外 F 的 netns cleanup。
- 验证：`go test ./packaging/... ./internal/release ./internal/update`、`go vet ./...`、Linux amd64/arm64 构建、`sh -n` 全部脚本与渲染 hook、fixture `.ipk/.apk` 结构/权限/pax/`datahash`/侧车 `sha256sum -c` 通过。真机复验（2026-12-24，`.5` 526 / `.6` main，测后恢复基线）：两机 `apk add --allow-untrusted` 真实 `.apk`（v0.1.526 / v1.1.555）成功，保留预置 `panel-port=3037`、`data`/`etc` 并启动面板与内核；`apk del open-box` 触发 `OPENBOX_FROM_OPKG=1` 卸载并保留 `data`，清理 init/LuCI/rc.d/apk 登记；`.6` `install.sh --file` 错误架构/互斥参数拒绝、有效包安装保留 3037 与数据、独立 `uninstall.sh` 保留数据；fake curl 下载中断 TERM=143/Ctrl+C=130 杀子进程并清临时目录；解包中断测试修正 `INSTALL_PARTIAL=1` 置于解包前（上游 526 原在解包后，会残留半成品），复测 TERM=143/Ctrl+C=130 清理半成品并保留 `data`。真实 `.ipk` 结构/control/`.sha256` 本地校验通过；设备无 `opkg` 未执行 `.ipk` 安装。恢复后两机面板 hash 原值、API 备份仅 `exportedAt` 差异、`pendingRestart=false`、`apk info -e open-box` 未安装、临时残留清理。

## 2026-12-24 v0.1.512 Docker 首次安装失败清理残留容器（追加，对齐 526）

- 差异：`docker/install.sh` 的 `cleanup()` 只在 `complete=0 && old_name` 非空时恢复旧容器；首次安装失败不删除新建容器、不清理 `CONFIG.tmp`。上游 512 起（延续至 526）在 `complete=0` 时清理 `CONFIG.tmp`，删除带本安装目录标签的新容器，首次安装删除成功提示「新容器未完成启动，已清理失败容器；配置与数据卷保留。」；覆盖安装仍恢复旧容器。另含 `${command}`/`${NAME}` 花括号对齐。
- 对齐：`docker/install.sh` 逐字对齐上游 526；仅此文件变化，其余 `docker/` 文件与 526 相同；`scripts/build-docker.sh` 差异属 522 后续项。
- 验证：`sh -n`、与上游 526 `cmp` 一致；无 Docker 运行时，fake docker 沙箱 27 项断言 + SIGTERM 清理通过（首次失败清理/首次成功/覆盖失败恢复/覆盖成功删旧/中断清理）；真实 Docker 运行时未实测。

## 2026-12-24 v0.1.512 订阅代理出口、无出口胶囊与预览复用（追加，对齐 526）

- 差异：本仓无 `proxyOutbound` 字段、关闭直连必填与出口校验、面板后台经代理出口拉取 / 登录、双内核订阅域名代理路由、订阅卡片「无出口」胶囊、系统告警与预览面板直连/出口复用；弹窗仍保留节点直连开关和直连即时保存。
- 对齐：后端 `subs` / `api/subscriptions` / `login` 增加 `proxyOutbound` 解析（`proxyOutbound must be a string`、超 128 rune `proxyOutbound length exceeds limit`）、关闭直连且对应来源存在时必填（`关闭官网直连或订阅链接直连时必须选择代理出口`）与出口校验（`代理出口「%s」已不存在或已停用，请重新选择`）；直连开着时允许保存任意非空出口不校验存在性，粘贴来源忽略并清空 `proxyOutbound`、不要求出口，URL 来源 `directWebsite=false` 但无账号不要求出口；列表不再为新记录默认补 `directNodes:true`。新增 `internal/outboundproxy` 用运行中内核 Clash API 解析叶子并起临时 sing-box HTTP 代理，拉取 / 登录经 context 注入；回环主机跳过代理；实际经代理请求失败返回 `failed to fetch subscription: <Go error>`（直连仍 curl 格式）；登录会话与账号缓存绑定代理出口并随事务同步，节点/组改名迁移引用。双内核新增订阅代理出口路由（core `CollectProxyRoutes` / `BuildRoute`、mihomo `CollectSubscriptionProxyRoutes` / `mihomoTargetRules`），待重启指纹只在有来源且直连关闭时纳入相关字段。sing-box 规则热换代经 `GET /openbox/runtime` 探测与 `PUT /openbox/outbounds` `runtime.routeRules`/`runtime.dnsRules` 应用，写回 `config.json`，`applied.changed` 不计普通规则热换代（v0.1.525 第二条补齐 runtime.routeRules/runtime.dnsRules 成功热应用各计 +1）；热更新 `Build` 复用 `FixProxyDetour`；配置已一致但 `nodes` 待重启残留时由 `RecordNodes` 清掉。面板新增代理出口选择器（条件显示、缺失标签、必填/失效校验）、保存载荷与预览/测速/分享参数透传、`SubscriptionPreviewPanel` 复用直连/出口设置并校验、`SubscriptionCard`「无出口」胶囊、`systemAlerts` 订阅代理出口告警、`OutboundPicker` `missingLabel`、三语 512 文案；弹窗移除节点直连开关与直连即时保存，直连开关随表单保存。
- 边界：不引入多 WAN `wanExit` 页签/WAN 告警（例外 H）；`previewToken` / 一次性订阅缓存与 #1082 图标填名属同 512 后续条目（已由下节实现）；不含已完成的 512 事务化保存等其它条目。
- 验证：Go 受影响包与 core 全量测试、mihomo 目标用例、`go vet ./...`、Linux amd64/arm64 backend/core 构建、面板 type-check/build（630 gz）、`git diff --check` 通过。2026-12-24 真机对照 `.5` 526 vs `.6` 新构建：41 标签 28 SAME（全部 `proxyOutbound` 校验 / 文案 / 持久化 / 预览 / 登录 / URL 代理拉取与回环跳过 / 双内核路由 / `pendingRestart` / 内核配置与 `applied.changed:0`）；DIFF 仅 `previewToken`（独立项）、`rec_*` 既有记录形状差异（`content` 末尾换行、`format:unknown`、`fetchError`/`urlEntries`/`usage`/`enabled`、PATCH 更新 `updatedAt`，非本项引入）与 `status.uptimeSeconds`。测后两机基线已恢复并校验一致。

## 2026-12-24 v0.1.512 一次性订阅预览快照与图标填名按钮（#1082，追加，对齐 526）

- 差异：本仓预览 / 登录响应无 `previewToken`，预览与保存重复拉取订阅；`CountrySelect` 无 `fillName`「带入名称」按钮，各图标选择器未传名称。
- 对齐：后端 `subs` 新增进程内预览快照缓存（15 分钟、最多 16 条），指纹只覆盖来源（URL / URLs / 规范化 URL entries / trim 后 content / loginId / UA）与 `directSubscription` / `proxyOutbound`（登录来源另含 `directWebsite` 与会话站点/UA），改名规则与前缀名不参与（保存原始解析结果、复用时按当前规则重新改名），普通来源忽略 `directWebsite`；预览 / 登录无 warning 时返回 UUID v4 `previewToken`，预览 / 创建 / 更新接受可选字符串 `previewToken`（非字符串忽略），命中跳过拉取与临时代理，失效 / 过期 / 不匹配静默回退；创建 / 更新成功提交后消费，失败保留；预览复用签发新 token；登录快照保留 pending 会话以便保存事务封存密码；token 不落盘、列表不输出；`node-share` / `PreviewNodes` 不复用；`Update` 仅在来源 / UA / 改名规则确实变化或启用前缀时改名才重建，规则未变的 PATCH 不重复拉取。面板新增 token 流转（按来源 + 直连 + 代理出口记录，预览 / 登录 / 保存复用，粘贴来源未变时不带，保存后清理）；`CountrySelect` 新增 `fillName` 与「带入名称」按钮（空名称禁用，填入搜索框，联网页签立即搜索），接入路由器标识、站点集、测试站点、节点组与故障转移页签；三语 `iconFillName`（带入名称 / Use name / 帶入名稱）。
- 边界：不新增 HTTP 端点；不改 `node-share` / `PreviewNodes` 与其它 512 条目。
- 验证：新增后端缓存 / API 测试、受影响包测试、`go vet ./...`、Linux amd64/arm64 后端构建、面板 type-check/build（630 gz）与 `git diff --check` 通过。2026-12-24 真机对照 `.5` 526 vs `.6` 新构建（假一次性订阅/假登录站点经 SSH 反向隧道）：52 项 API 检查 + 6 项登录专项全部通过（`previewToken` UUID、带 token 预览/创建/更新不二次拉取、改名/前缀复用原始快照重新改名、无效/非字符串 token 回退、来源/UA/代理出口/登录 directWebsite 变化重新拉取、成功消费失败保留、规则未变 PATCH 不拉取、列表无 token）；两机面板分块 `fill-name` 计数一致（2/6/4/2）、三语 `iconFillName` 逐字一致、`.6` 资源哈希与本地 dist 一致；测后两机基线已恢复并校验一致（未做浏览器 DOM 交互对照）。

## 2026-12-24 v0.1.513 故障转移延迟缓存失效与备用页签 30 秒复测（追加，对齐 526）

- 差异：本仓故障转移决策后直接切换，未检查目标页签最近通过结果是否超过 30 秒；延迟探测调度器没有 `InvalidateTags`，自动/手动切换未失效共享延迟缓存；真机 526 还暴露例行探测优先级、refresh 间隔内行为、urltest 选中成员复测/未确认判定、状态字段与时间戳覆盖等差异。
- 对齐：`failover` 新增 30 秒新鲜度检查（`backupFreshness`）：目标页签（single / selector 选中 / urltest 选中成员）最近通过结果只看管理器 `NodeResult.At`，超过 30 秒或缺失时先 `force=true` + `critical` 强制现网复测，更新结果（旧时间戳不覆盖新结果）、回滚第一次决策副作用后再次决策，确认通过才切换；urltest 只 force 选中成员，强制通过不重复 reselect，强制失败允许 reselect；urltest 选中节点明确失败判 down；强制失败不切该备用，最多补测一次。`latencyprobe.Scheduler.InvalidateTags` 清共享 `latest` 并推进 `tagEpoch` 丢弃在途旧结果，不重置 `lastTested`/不强制提前探测（上游 526 实测）。另对齐：例行探测 priority background、复查轮 critical、手动 interactive；间隔内 `refresh` 只重排决策不探测；复查轮固定 10 秒；`status` 不输出 `recheckPending`，lane role 为 `backup-N`。`OnSwitched`/`ExpandTags` 接入自动切换与手动 selector 切换失效缓存。多 WAN 切网按例外 H 不做。
- 边界：无新增 HTTP 端点，不改面板与其它 513 条目。
- 验证：failover 新鲜度/回调/优先级/refresh/单调时间戳与 latencyprobe 缓存失效/在途丢弃测试通过；受影响包测试、`go vet ./...`、Linux amd64/arm64 后端构建、`git diff --check` 通过。2026-12-24 真机对照 `.5` 526 vs `.6` 最终构建（假 Clash API 经 SSH 反向隧道）：过期备用强制复测通过/失败、新鲜备用不强制、urltest 只复测选中成员/失败落拒绝、主节点恢复强制复测、切换后缓存失效不提前定时探测、间隔内 refresh 不探测全部一致；status 字段/role/priority 一致；测后两机基线恢复并校验一致。

## 2026-12-24 v0.1.514 连接页目标分流提示统一收口至右上角通知（追加，对齐 526，无代码差异）

- 上游变化：v0.1.514（同步提交 `2d630551` 的 `ConnectionWorkspacePage` 资产对比）删除目标分流弹窗命中列表内的 `<p v-if="lookup.incomplete">`，改为右上角 `showNotification({ content: 'connectionTargetRoutingIncomplete', key: 'target-routing-incomplete', type: 'alert-warning' })`；查询变化 / 清理时关闭该通知，卸载时同时关闭 incomplete/error 通知。错误（key `target-routing-error`）、保存结果（`connectionTargetRoutingSaved` / `connectionTargetRoutingDeferred`）、目标连通性测速错误（key `target-routing-test`）继续走右上角 toast；loading / noMatches / hint 等说明保留页内。
- 本地现状：`ConnectionTargetRoutingDialog.vue` 与 `useTargetRoutingProbe.ts` 已实现上述 toast 键、清理和错误/保存提示；三语 `connectionTargetRoutingIncomplete` 与上游 526 逐字一致；`panel/dist` 已含对应 toast 代码。行为由 `1c7d6236` 与 `9dce9527` 落地，本项无需改代码。
- 边界：无新增或变更 HTTP 接口；不改面板源码、不改设备；不误改上游保留的页内说明。
- 验证：只读比对上游 v0.1.514/526 面板资产、本地源码 / dist / 三语文案一致；本次仅补文档，`git diff --check` 通过。

## 2026-12-24 v0.1.516 节点池与通用连接采集边界修复（追加，对齐 526，多 WAN 除外）

- 差异（补齐前）：本地 `PoolNodes` / `Catalog` 只遍历启用订阅记录，丢弃 `subscriptionId` 非空但无订阅记录的孤立节点，空/缺失 `subscriptionId` 与停用订阅边界未统一；`RestoreAppend` 只按已有节点名去重，不避让 reserved 非节点出站名；`traffic.Collector.Tick` 把空 `chains` 连接归入「未知」节点统计，造成后台周期采集波动。
- 对齐：新增 `subs.activePoolNodes` 对齐上游 `kernel.ActiveNodes`（跳过空/缺失 `subscriptionId` 与停用订阅，保留非空孤立节点，按订阅顺序 + 孤立节点顺序）；`PoolNodes` / `Catalog` / `CatalogTx` 复用；`takenTags` 纳入孤立节点；`nameguard` 抽出可传入事务的 `outboundOwnersWith` / `reservedNonNodeNamesWith`；`RestoreAppend` 与 reserved 名冲突按 `%s-%d` 后缀改名；新增 `dedupeNodeTagsWithReserved`。`traffic.Collector.Tick` 跳过空 `chains` / 空首项连接（对齐上游 `TrafficCollector` 在 `resolveLeafByte` 前跳过），累计总量仍按内核计数器记录；空来源/域名仍归「未知」。
- 边界：多 WAN 出口摘要按例外 H 不做；无新增 HTTP 端点；不改面板与其它 516 条目（节点身份追踪已完成）。
- 验证：新增 subs 活跃节点池/孤立节点/空 subscriptionId/reserved 名用例与 traffic 空 chains/空首项/空来源域名用例，更新既有 `TestCollector`；受影响包测试、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过；未修改 `.5/.6`。

## 2026-12-24 v0.1.520 故障转移内置手动页签切换与已选节点保持（追加，对齐 526）

- 上游差异：v0.1.520 二进制对比 519 新增 `engine.IsFailoverLaneTag`、`proxy.(*ControllerProxy).isForbiddenInternalSwitch`、`server.(*App).isFailoverManualLane`，且 `applySelectionsToMihomoModel` 去掉 519 对 `__fo:` 的特殊跳过（只保留 `__uf:` 跳过），使手动页签的选中节点能写入/还原 mihomo 模型。本地 36ba008e 已实现主拦截放行与选择快照/恢复；本项补识别边界与测试。
- 对齐：新增 `failover.ManualLaneInPlan`（仅 `mode=selector` 且 `subTag` 匹配、跳过 `Derived`），`Manager.IsManualLane` 跳过派生组；主程序拦截回调在管理器计划未命中时回退解析 `config.meta.json` 的 `failover` 计划与节点组存储 `manual:true` 的 `__fo:<groupID>:<laneID>`；其余内部保留出站仍返回 403。`ApplySelections` / `ParseSingBox` / `ParseMihomo` / `SelectionsStore` / `withoutInternalSelections` 均保留 `__fo:` 手动页签选择、跳过 `__uf:`。
- 边界：不改面板、无新增 HTTP 端点；不改设备。
- 验证：新增 failover/主程序/selectors/mihomo 回归测试；受影响包测试、mihomo 目标用例、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过；`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败。

## 2026-12-24 v0.1.520 WireGuard 分享链接解析与 PSK/MTU 适配（追加，对齐 526）

- 上游差异：v0.1.520 二进制对比 519，`engine.parseShare`（31456→35648）新增 `wireguard://` / `wg://` 解析：私钥取最后一个 `@` 前并 unescape/TrimSpace；主机端口必填 1..65535；query key 小写化；公钥别名 `publickey/public_key/public-key/peer_public_key` 必填；地址别名 `address/ip/local_address/local-address/ipv6` 按逗号拆分、`netip` 校验去重；PSK 别名 `presharedkey/pre_shared_key/pre-shared-key/psk`；`mtu` 纯数字正整数；tag 回退 fragment/remarks/remark。`engine.parseSubscription`（12256→12288）把 `wg` 归一为 `wireguard`。520/526 的 `reserved` 只出现在 `canonicalFingerprintPeers`/`NodeFingerprint` 字段表，未在分享链接、Clash、sing-box endpoint、`engine.endpoint`、`mihomoProxy`、`NodeToShareLink` 中读取或输出。
- 本地差异（补齐前）：`startsWithShareLink` 不含 `wireguard`/`wg`；`parseLink` 无对应分支（按 unsupported-type 跳过）；Clash/sing-box endpoint 解析、链接编码、sing-box/Mihomo 发射与公开分享 endpoint 均缺 `mtu`；`diagnostics.shareLinkRe` 不含 `wg`。
- 对齐：新增 `backend/internal/sub/wireguard.go`；`parse.go`/`links.go` 接入两协议并归一跳过类型；`encode.go`、`clash.go`、`singbox.go`、`core/internal/emit/endpoint.go`、`core/internal/mihomo/proxies.go`、`backend/internal/subshare/public.go` 补 `mtu`；`diagnostics/redact.go` 补 `wg`。`Node.Fields` 任意 JSON map 原样持久化/备份/指纹，`reserved` 保持既有存储与指纹行为。
- 边界：按严格 526 范围不扩展 `reserved` 链接解析或内核透传；无新增/变更 HTTP 接口；不改面板与设备。
- 验证：新增/更新 sub、subshare、diagnostics、core emit、mihomo 测试；受影响包测试、`go vet ./...`、Linux amd64/arm64 backend/core 构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。

## v0.1.520 非本机私网 CIDR 分流不被私网直连抢占（追加，对齐 526）

- 上游差异：v0.1.520 二进制对比 519，新增 `engine.privatePolicyPunchCIDRs`（1568B）与 `engine.appendUniqueStrings`（800B）；修改 `engine.buildRoute`（32768→33056）、`engine.mihomoTargetRules`（11776→12512）、`engine.configDetailed`（69888→70400），`bypassPlan`/`entryPlan` 未变。punch 计算：候选按顺序取 `targetOverrides[].cidr`（仅启用策略的 IP 目标，上游归一化后带 `cidr`）与 `activePolicies[].ipCidr`；解析前缀（裸 IP 补 /32 或 /128、网段规整），仅保留与私网段 `10.0.0.0/8`、`100.64.0.0/10`、`172.16.0.0/12`、`192.168.0.0/16`、`fc00::/7` 重叠的完整候选；对候选减去受保护段 `localSubnets` + `172.19.0.0/30`、`fdfe:dcba:9876::/126`、`127.0.0.0/8`、`169.254.0.0/16`、`::1/128`、`fe80::/10`；结果按候选顺序拆分、`appendUniqueStrings` 去重保序。三处消费：`buildRoute` 把 `{"ip_is_private":true,"outbound":direct}` 换成 logical AND `[{ip_is_private:true},{ip_cidr:punch,invert:true}]`；`mihomoTargetRules` 把 `GEOIP,lan` 规则换成 `AND,((GEOIP,lan,no-resolve),(NOT,((IP-CIDR,c,no-resolve)))...),DIRECT`；`configDetailed` 把 punch 追加到 TUN `route_exclude_address` 的 holes 后重算排除表。
- 本地差异（补齐前）：`backend/internal/mihomo/directip.go` 的 `policyDirectPunchCIDRs` 只取 `ActivePolicies.IPCidr`，与私网段求交后按范围合并排序，缺 `TargetOverrides` 且与上游逐候选拆分顺序不一致；core `BuildRoute` 仅写纯 `ip_is_private`，`MihomoTargetRules` 依赖外部 `policyDirectCidrs`，`configDetailed` 未挖策略私网段。
- 对齐：新增 `core/internal/routing/private_punch.go`，实现上游同口径的 `privatePolicyPunchCIDRs`/`punchPrefix`（`TargetOverrides` 按启用策略过滤；受保护段按发布说明 #1116 额外显式保护组播 `224.0.0.0/4`、`ff00::/8`，普通私网候选与上游输出一致）。`RouteOptions.LocalSubnets` 注入 `BuildRoute`；`MihomoTargetRules` 内部由 `routing` + `localSubnets` 计算；`configDetailed` 通过导出的 `routing.PrivatePolicyPunchCIDRs` 追加 TUN holes；后端 `RulesInput` 改传 `LocalSubnets` 并纳入缓存键，删除旧 `policyDirectPunchCIDRs`/`intersectRanges`/`PolicyDirectCIDRs` 及 `buildconfig.go` 多余 `NormalizeRouting` 调用。
- 金标准与测试：独立 Node 前缀运算脚本按上述算法更新 `core/testdata/route_golden.json` 207 条 `buildRoute` 与 `core/testdata/config_golden.json` 99 条期望（仅改 `ip_is_private` 规则与 `route_exclude_address`），Go `TestRouteGoldenAgainstUpstream` 1400 条、`TestBuildDetailedGolden` 500 条全部通过；新增 core routing/config 私网 punch 测试与 backend `LocalSubnets` 传递/缓存键测试，并更新规则顺序、Mihomo layout、route build 既有测试。
- 边界：不改本地 `normalizeRouting` 输出形状/指纹（目标覆写仍按本地 `{target,policyId}` 推导并过滤非启用策略）；无新增 HTTP 端点；未修改 `.5/.6`，未做真机对照。
- 验证：`core` 全量测试、backend `internal/mihomo` 目标用例、两模块 `go vet ./...`、Linux amd64/arm64 交叉构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。

## v0.1.521 Clash 订阅导入 MASQUE 节点与 Mihomo 适配（追加，对齐 526）

- 上游差异：v0.1.520→526 新增 `engine.isValidStdBase64`、`validateMasqueIP`、`sanitizeMasqueIPStackValue`、`sanitizeMasqueIPStack`、`parseMasqueDNS`；`parseClashNode` 24352→32288，`mihomoProxy` 34080→37504，`ToClashProxy` 16320→20320，`isMihomoOnlyNode` 各后端副本均增加 masque 判定。`parseClashNode` 对 `type: masque` 解析：`port` 整数 1..65535；`private-key`/`public-key` 必填且标准 Base64（`len%4==0`、`^[A-Za-z0-9+/=]+$`、解码非空），存 trimmed 原文；`network` trim 后小写仅 `h3-l4proxy`（`h3`/`h3-l4-proxy` 等均 `invalid masque network`）；`ip` 仅 IPv4、`ipv6` 仅 IPv6（地址或 CIDR，保留 trimmed 原文）；非 `h3-l4proxy` 时必须至少有 `ip` 或 `ipv6`；可选 `uri`、`sni`（`SanitizeTLSServerName`）、`mtu`>0、`udp`、`handshake-timeout`/`handshake_timeout`>=0、`skip-cert-verify`/`skip_cert_verify`、`name-cert-verify`（string）、`congestion-controller`、`cwnd`>=0、`bbr-profile`、`ip-stack`（map/string 递归清洗，键小写且匹配 `^[a-zA-Z0-9_-]+$`，拒 `__proto__`/`constructor`/`prototype`，嵌套最多 4 层；2026-12-26 `.5` 实测补：非空 string 报 `'ip-stack' expected a map, got 'string'`，map.mode 仅 auto/gvisor/mips，密钥须过 `x509.ParseECPrivateKey`/`ParsePKIXPublicKey` 并断言 ECDSA，错误为 mihomo 日志形态 `time="…" level=error msg="proxy 0: …"`）、`remote-dns-resolve`、`dns`（string 或字符串列表，trim/去空，不校验地址）。错误详情为 `invalid masque port/network/ip/ipv6/mtu/udp/handshake-timeout/skip-cert-verify/cwnd/ip-stack/remote-dns-resolve/dns`、`masque requires valid base64 private-key/public-key`、`masque requires ip or ipv6`。
- 上游 Mihomo/Clash 消费：`mihomoProxy` 输出 `type: masque`，`private-key`/`public-key` 必填（缺失报 `节点「<tag>」的 MASQUE private-key/public-key 暂不支持 mihomo`），`network` 小写、`ip`/`ipv6`/`uri`/`sni`、`mtu>0`、`handshake-timeout>0`、`skip-cert-verify` 仅 true、`name-cert-verify`、`congestion-controller`、`cwnd>0`、`bbr-profile`、`ip-stack`、`remote-dns-resolve` 仅 true、`dns`（[]any 非空 clone）；默认 `udp: true`，显式 `udp` 覆盖，`h3-l4proxy` 删除 `udp`。`ToClashProxy` 输出连字符字段：`private/public-key` 非空即输出、`mtu>0`、`handshake-timeout>=0`、`skip-cert-verify`/`remote-dns-resolve` 仅 bool、`udp` 在 `h3-l4proxy` 省略、`dns` 转 []string；526 对 `name_cert_verify` 只识别 bool（解析端存 string，导出时省略，属上游现状）。`NodeToShareLink` 对 masque 返回 `MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出`。`engine.configDetailed` 的 `singBoxNodes` 与 `emitSingboxOutbound` 跳过 Mihomo-only 节点（masque/snell/mieru/vless encryption/anytls shadow-tls/restls/jls）。
- 本地对齐：新增 `backend/internal/sub/masque.go`、`sub/nodekind.go`；`sub/clash.go` 接入 masque 分支及专用 port 错误；`sub/encode.go` 增加 masque 拒绝文案。新增 `core/internal/mihomo/masque.go`、`core/internal/emit/mihomo_only.go`；`mihomo/proxies.go`/`compat.go` 接入 MASQUE 输出与上游错误文案；`config/build.go` 在 sing-box 装配前过滤 Mihomo-only 节点；`subshare/public.go` 的 `clashProxy` 补 MASQUE 导出、`buildSingBox` 跳过 Mihomo-only 节点；`backend/internal/singbox/gen.go` 在生成前过滤 Mihomo-only 节点。
- 边界：不解析/生成 `masque://` 链接；不改 `reserved`；无新增 HTTP 端点；未修改 `.5/.6`。
- 验证：新增/更新 sub、subshare、singbox、api/subscriptions、core mihomo/emit/config 测试；`core` 全量 `go test ./...`、backend 受影响包、两模块 `go vet ./...`、Linux amd64/arm64 交叉构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。

## v0.1.521 订阅 MAX= 元数据行与多 UA 空响应诊断排序（追加，对齐 526）

- 上游差异：`engine.isShadowrocketMetaLine` 526 正则扩为 `(?i)^(STATUS|REMARKS|MAX)=` 且要求不含 `://`；`engine.detectFormat`（首个有效行扫描）与 `engine.parseSubscription`（逐行解析）均跳过该元数据行，520 仅 `STATUS|REMARKS`。`engine.parseSubscription` 新增 `^[a-zA-Z][a-zA-Z0-9+.-]*$` scheme 校验，非法 scheme 归为 `reason:"invalid", type:""`。`configapi.SubscriptionUserAgentsFor` 8 个 UA 在 520/526 二进制一致：`clash.meta/1.19.20`、`clash-verge/v2.4.5`、`ClashMetaForAndroid/2.11.14`、`mihomo/1.19.20`、`clash-verge-rev/2.4.5`、`sing-box/1.14.4`、`Shadowrocket/2680`、`Open-Box/1.0`。`configapi.(*attemptState)` 字段 `statuses []int`、尝试日志 `[]string`、`bestEmpty *parsedPart`、`bodyEmpty bool`、`lastErr error`；`recordEmptyParsed` 按 `parsedDiagnosticRank` 选最佳空解析结果（识别格式+skipped 非空 3 > 识别格式 2 > 空/`unknown` 非空正文 1 > 空/`unknown` 空正文 0，同分保留先尝试），`finalError(lastCurl)` 顺序为 `urlPolicyError` → 最佳非空正文空结果 `DescribeEmptyResult` → `lastErr` → curl 未下载完整 → `DescribeRejection` → 最佳空正文结果。`DescribeRejection` 首次 429 限流文案，否则状态码去重剔除 429 升序，全部 401/403/404/410 机场拒绝、全部 5xx 服务器出错、其余通用拒绝，带 `triedCount`（按尝试日志去 `curl ` / `proxy ` / `curl-proxy ` 前缀去重 UA 数）；429 停止重试。`DescribeEmptyResult` 空/`unknown` 格式返回含「网页订阅认证/同一出口 IP」的 345 字节长文案。
- 本地对齐：`backend/internal/sub/parse.go` 新增 `isShadowrocketMetaLine`（`strings.EqualFold` 前缀匹配，含 `://` 返回 false）并在 `startsWithShareLink`/`parseLinks` 跳过；`backend/internal/sub/links.go` 新增 `validShareScheme`，非法 scheme 返回 `Skipped{Name:nameOf(line), Reason:"invalid"}`；`sub/node.go` 的 `ErrUnrecognized` 改为 526 长文案；`sub/fetch.go` 的 `SubscriptionUserAgents` 改为上游 8 个 UA，`FetchError` 增加 `StatusCode`（HTTP 非 2xx 填写，`Error()` 文案不变）；新增 `backend/internal/subs/fetch_diag.go`（`parsedDiagnosticRank`、`emptyDiagnostic.failure`、`fetchErrorStatus`、`describeRejection`）；`subs.fetchAndParse` 记录状态码/拒绝 UA/最佳空诊断，429 立即停止，最佳非空正文空结果先于结构性/传输错误、再先于状态聚合、最后回退最佳空正文结果；识别格式零节点诊断以 `*sub.FetchError` 返回（预览/刷新 400，不再 500）；`subs.describeEmpty` 对空/`unknown` 返回 `ErrUnrecognized` 长文案。
- 边界：本地无系统 curl 回退链路，纯 HTTP 失败时请求轮次少于上游（8 vs 上游 Go+curl 16；自定义 UA 1 vs 2），但最终 HTTP 状态码与错误文案一致；不新增/变更 HTTP 端点，不改面板与 `subscription-userinfo` 头解析；不扩大上游 `detectFormat` 的 32 行扫描/HTML 判断差异。
- 真机对照：2026-12-25 `.5` 526 vs `.6` 临时部署新构建，经反向隧道 `127.0.0.1:18090` 模拟订阅服务器，只调用 `POST /api/openbox/subscriptions/preview`；18 项（8 内容 + 10 URL/多 UA）状态与响应逐字一致；`.6` 已恢复基线二进制与 API 数据（`backup`/`subscriptions`/`profile` 归一化相同，`pendingRestart=false`，仅 `uptimeSeconds` 变化）。
- 验证：新增 `sub/meta_line_test.go`、`subs/fetch_diag_test.go`，更新 `subs/describe_empty_test.go`；受影响包测试、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过。

## v0.1.522 手动测速/解锁协调与直连应答表满修复（追加，对齐 526）

- 上游差异：对比 v0.1.521/522 二进制新增 `probe.EgressActivityTracker`/`EgressClaimHandle`/`egressResolver`，类型 `EgressResourceSet{NodeFingerprints []string, WANInterface string}`、`activeEgressClaim{id, kind, resources, cancelPreempt, interfered}`；资源规整 trim/去重指纹、WAN 空回落 `default-wan`，重叠 = WAN 相同或指纹交集。`bandwidth_manual`/`bandwidth_bg` 属带宽域，`unlock_manual`/`unlock_bg` 属解锁域；同域不冲突，跨域重叠时后台 TryAcquire 失败、前台抢占后台（置 `interfered` 并调用 `cancelPreempt`）、前台对前台冲突；`AcquireForeground` 等待释放通知/超时，超时哨兵 `manual probe already owns this egress`，ctx 取消返回 ctx 错误。`HandlePostUnlock` 解析节点出口后 `AcquireForeground(ctx,"unlock_manual",500ms,...)`：冲突哨兵 → HTTP 409（42 字节正文 `同一出口正在测速，请稍后重试`），其他取消错误 → HTTP 408（15 字节正文 `请求已取消`），成功 defer Release 后再进 TempKernelLease/探测。带宽 `runCycle` 手动项 TryAcquire 失败后 AcquireForeground(500ms)，后台项 `bandwidth_bg` 可被抢占；解锁批量 `shouldYieldBeforeNode`/`HasConflict`/`TryAcquire("unlock_bg")` 在手动前台/带宽待测/带宽占用时让路或跳过，被抢占/让路不写失败结果。sing-box 522（openbox-72）直连应答新增 `directAnswerLeaseWindow`、同批最大 TTL、惰性最小堆与 100000 紧缩、50000 容量同事务驱逐、旧状态 16 步兜底、`retryDirectAnswerDeletes`（仅 ENOENT 类、≤256 次删除、250ms 单 key `OpenBoxLookupSetElement` 查询、无额外 ACK）及 nftables writer 2s deadline；`openbox_direct_answer_lookup_linux.go` 新增单 key GET 方法，`prepare-source.sh` 拷贝新文件并运行 `DirectAnswerLookup` 测试。
- 本地差异（补齐前）：`nodeunlock.Service`/`Scheduler` 无出口协调，`Scheduler.Run` 查询失败直接记 failed；`api/nodeinfo` 无 409/408 映射；`bandwidth.RunOnce` 取队即消费并记失败，无待测手动队列唤醒/抢占恢复；内核补丁集与 521 相同，缺 522 的 lease/heap/evict/retry 与 lookup 文件。
- 对齐：新增 `backend/internal/egresscoord`（资源/域/前后台/抢占/等待/通知/冲突查询，nil Tracker 无协调）；`nodeunlock.Service.Query` 走 `unlock_manual` 前台（冲突/取消映射 `ErrEgressConflict`/`ErrEgressCanceled`），`QueryPlatforms` 走 `unlock_bg` 后台并可取消（冲突/抢占映射 `ErrEgressBusy`/`ErrEgressPreempted`）；`Scheduler` 增加 Tracker/ForegroundPending，节点前让路/被抢占不写账本、不推进计划，`backgroundYielded` 后由 tick 续跑；`UnlockBatchRunner` 同步接入并返回 `Yielded` 原因；`bandwidth.Service` 手动/后台获取 claim，冲突或被抢占保留原 pending、不记失败/暂缓，`HasPendingManual` 与 `Loop` 释放通知唤醒；`api/nodeinfo` 映射 409 `同一出口正在测速，请稍后重试` / 408 `请求已取消`；`main.go` 共享 Tracker。内核补丁集合入 522 直连应答文件与 nftables lookup 文件/测试，更新 `prepare-source.sh` 拷贝与 `DirectAnswerLookup` 过滤；sing-box 锁升 `1.14.4-openbox-70`（补丁集 `b369700a…`、确定性整树 `3301dac7…`、SHA256 `3301dac7239e38eac1ac6707f2cdd35b5d676dacf28fa76642a026fbd75d86f0`），`versions.sh`/`kernels.lock.json`/`upstream-state.json`/`versions.env` 同步；`publish-kernel-sources` 在推送后上传新整树资产，`verify-replay.sh` 按锁校验。
- 边界：不新增/变更 HTTP 端点，带宽队列接口字段与状态码不变；H 多 WAN 不做（默认 `default-wan`，保留最小 WAN/指纹资源模型）；408 依赖请求 ctx 取消，HTTP 客户端断开无法观察响应，由 handler 单测覆盖；不照搬上游内部结构；不修改面板；内核修复不刷写 `.5/.6` 内核（P2 统一升级 526 基线）；522 其余条目未纳入。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新构建 `bd55fb7d…`，测后恢复基线）：两机手动带宽运行中 `POST /api/openbox/node-info/{tag}/unlock`（`refresh:true`）均返回 409 `{"error":"同一出口正在测速，请稍后重试"}`（`.5` 505ms / `.6` 523ms），带宽任务继续并正常完成；两机手动解锁进行中 `POST /api/openbox/bandwidth/nodes/{tag}` 均 200 且 pending 保留，解锁 200 后带宽任务在解锁结束后执行并写入 requestedAt/completedAt（`.5` manualMbps 83.85；`.6` HTTP 403 失败与既有该节点结果一致），无队列丢失/提前失败。恢复后两机 `profile`/`status`/`subscriptions`/`bandwidth`/`backup`/`unlock-schedule/status`/`groups` 与测试前逐字节一致（`.5` profile 8794/.6 8522 字节），`.5` panel `b570b1f4…`、`.6` panel `ee0d25ff…`/core `b6168286…` 哈希恢复，`pendingRestart=false`，无残留临时文件；基线快照 `E:/tmp/unlock/522-baseline`。
- 验证：新增 `egresscoord/tracker_test.go`、`nodeunlock/egress_test.go`、`bandwidth/egress_test.go`、`api/nodeinfo/unlock_egress_test.go`；受影响 API/服务/主程序包测试、`go vet ./...`、`gofmt`、Linux amd64/arm64 构建、`git diff --check` 通过（本地 Windows 无 CGO 未跑 `-race`，由 Backend CI 执行）。内核重放树 522 新增 `common/openbox` 用例全部通过、`openbox`/`nftables` Linux 测试二进制交叉编译通过（既有 `TestOpenBoxDirectAnswerState` 在 Windows 因路径分隔符预期失败）；`patchset-hash --check-lock` 与确定性打包通过；未查询 Backend CI（环境无 `gh`）。

## v0.1.525 停用订阅在代理页隐藏与启用订阅统计（第一条，追加，对齐 526）

- 上游差异：对比 v0.1.525/526 `panel/dist` 与源码行为，`openboxSubscriptions` 导出 `openboxSubscriptions.filter(t => t.enabled !== false)`（缺省视为启用）；`refreshAllOpenboxSubscriptions` 无启用订阅直接返回，对启用订阅快照串行刷新，每条刷新前再次确认仍启用（期间被停用则跳过）；`ProxiesPage` 的订阅页签数量、列数、`maxTotal`、卡片列表与空状态都用启用订阅，原始列表只用于「有停用订阅但启用列表为空时」显示 `RouterLink` 到 `设置 → 订阅管理`（`subscriptionsManageTab`），原始列表也为空才显示空提示（上游还带 MarketLink 促销，本地无该组件，保持不加）；`ProxiesCtrl` 订阅页签计数用启用列表，「全部刷新」无启用订阅时禁用，「全部测速」在订阅页签且无启用订阅节点时禁用，点击时调用 `proxyNodesLatencyTest('all', 启用订阅节点名, {displayName: t('subscriptions')})`，其它页签仍调 `allProxiesLatencyTest()`；`getRenderGroups` 的 `PROVIDER` 分支与自动刷新调度候选节点用启用订阅名过滤 `availableNodes`（排除链式等 `subscription` 为空的节点）。设置 → 订阅管理仍显示全部订阅（含停用）并可重新启用。
- 本地差异（补齐前）：`openboxSubscriptions` 只有全量列表；批量刷新遍历全部订阅；代理页订阅页签数量/卡片/列数/`maxTotal`/自动刷新候选、`getRenderGroups` Provider 分支与订阅页签全部测速均基于全量订阅或旧 `nodeProviders`。
- 对齐：`panel/src/store/openboxSubscriptions.ts` 新增 `openboxSubscriptionsEnabled`，`refreshAllOpenboxSubscriptions` 仅刷新启用订阅、无启用早退、逐条前复查仍启用；`panel/src/composables/proxies.ts` 新增 `enabledSubscriptionNodeNames`（以启用订阅名过滤 `availableNodes[].subscription`）并将 `getRenderGroups` Provider 分支改为启用订阅；`panel/src/components/sidebar/ProxiesCtrl.tsx` 订阅页签计数、刷新/测速按钮禁用条件与订阅页签全部测速载荷改用启用订阅/节点；`panel/src/views/ProxiesPage.vue` 空状态管理链接、卡片列表、`maxTotal`、列数与自动刷新候选改用启用订阅。设置页 `SubscriptionsPage.vue`/`SubscriptionCard.vue` 既有 `toggleable`/停用徽标/`PATCH {enabled}` 已满足，不改。后端未改：`GET /api/openbox/subscriptions` 仍返回全部订阅，`GET /api/openbox/groups` 的 `availableNodes` 由活跃池生成，面板侧再按启用订阅名过滤。
- 边界：仅做 v0.1.525 第一条；不纳入 525 其余两条（Sing-Box 停用/删除订阅后闲置节点专用 DNS 导致重启提示/阻碍规则热加载；批量刷新按最后一次返回内核状态显示提示）；不改后端/HTTP/内核/订阅管理页；不添加上游 MarketLink 促销。
- 真机对照：2026-12-25 `.5` 526 vs `.6` 临时部署本地构建 `panel/dist`（dist 树哈希 `7ab3cbdd…`，二进制仍为基线 `ee0d25ff…`），模拟订阅服务器经 SSH 反向隧道挂在两机 `127.0.0.1:18080`，测后恢复基线。两机同一组 4 条订阅（基线「牛逼」停用、`MOCK-ON-A`/`MOCK-ON-B` 启用、`MOCK-OFF` 停用；节点 `MOCK-A1`/`MOCK-A2`/`MOCK-B1`/`MOCK-OFF1`/`MOCK-OFF2`）经 Edge 无头 CDP 实测结果逐项一致：初始 `订阅 (2)`、仅 `MOCK-ON-A`/`MOCK-ON-B` 卡片且无停用徽标；全部刷新 mock 仅收到 `/sub/on-a`、`/sub/on-b` 各 1 次，`/sub/off` 0 次；全部测速请求 jobs 仅 `MOCK-A1`/`MOCK-A2`/`MOCK-B1`（3 个）；全部停用后 `订阅 (0)`、无卡片、空状态 `订阅管理` 链接 `#/settings?tab=subscriptions`、刷新/测速按钮禁用且点击禁用刷新 0 请求；设置订阅管理显示全部 4 条（含停用徽标），UI 启用 `MOCK-ON-A` 后 API `enabled:true`、徽标消失，回代理页 `订阅 (1)` 仅 `MOCK-ON-A`、按钮恢复可用。恢复后两机 SQLite 与 `.6` dist 回到基线（dist 树哈希 `.5` `b6bd7053…`/`.6` `dcebf27f…`），二进制哈希不变（panel `b570b1f4…`/`ee0d25ff…`，`.6` core `b6168286…`），`profile`/`status`/`subscriptions`/`groups`/`bandwidth`/`backup`/`unlock-schedule/status` 与测试前逐字节一致，`pendingRestart=false`、内核运行中、无残留；基线快照 `E:/tmp/unlock/525-baseline`。
- 验证：`panel` `npm run type-check`、`npm run build`（630 个 `.gz`）通过；源码与构建产物静态断言 7 项通过；`git diff --check` 通过；无后端改动、未运行后端测试。

## v0.1.525 Sing-Box 停用/删除订阅后闲置节点专用 DNS 与规则热加载（第二条，追加，对齐 526）

- 上游差异：v0.1.525/526 `openbox-panel`（相对 524）新增 `withoutRetiredNodeDNS`、`sameHotInfrastructure`；`computeSingbox` 与 `applyHotOutboundsWithOptions` 调用 `nodeDNSServersChanged`/`missingDeployedDNSResolvers`。部署态 `dns.servers` 中已有、fresh 已不再需要的 `dns-sub-*`（含 `-bootstrap`、兼容 `__alt` 归一）视为已退役，不触发节点 DNS 变化/基础设施/规则热加载拦截；fresh 需要部署态没有的新/改解析器仍需重启，错误 `新增或变更的节点专用 DNS 需要重启内核后生效`。同进程在线换出站保留部署态 `dns.servers`，同一解析器重新启用可热应用；完整部署重启后保留集合重置。`RuntimeRuleUpdate`/`ConfigRestartKeys` 基于去退役副本比较。
- 本地差异（补齐前）：`pending.go` 把启用订阅 `nodeDns` 全部哈希进 `d:dns_node_resolver`，无方向判断；停用/删除订阅会命中 `InfraChange` 的 `dns-infrastructure` 并挡住热更新；`RecordNodes` 只清 `nodes_and_groups`/`chain_proxies`；`hotswap.RuntimeRuleUpdate` 直接比较 `dns` 非 rules 段，部署态遗留 `dns-sub-*` 使 `allowed=false`；`subs.Update` PATCH nodeDns 不置 `changed`；订阅 applied 无 `reason`/`pendingRestart.details`，原因/明细顺序非 526 实测。
- 对齐：`singbox/nodedns.go` 计算启用解析器规范身份（`subs.ValidateNodeDNS` + `coreNodeDNS` + sha256）与去重集合；`pending.go` 在 `Generator.Fingerprint` 写入 `meta:node_dns_resolvers`，`detailSchemeVersion` 3→4（启动重记基线）；`Applied.Pending` 在当前集合⊆保留集合时抑制 `dns_node_resolver`（Sing-Box 经 `main.go` 注入内核判断，Mihomo 不改），新/改解析器保留明细并同时报 `dns`/`nodes`（dns 在前），明细同时报 `dns_node_resolver`/`nodes_and_groups`；`RecordNodes` 当前需新解析器时不清节点待重启、允许时同步 `dns_node_resolver`，新增 `RecordRuntimeRules` 在 runtime.routeRules/dnsRules 生效后清 route/dns 对应待重启组与明细；`hotswap/nodedns.go` 新增 `WithoutRetiredNodeDNS`/`MissingDeployedDNSResolvers`/`NodeDNSServersChanged`，`hotswap/runtimecompare.go` 允许被移除 rule_set 定义与 nativeBypass 派生入站字段差异（新增/改写 rule_set 仍拦），接入 `RuntimeRuleUpdate`/`ConfigRestartKeys`；`hotapply.SingBoxSwap` 增加配置级 `NodeDNSServersChanged` guard、runtime 热换代 route/dns 各计 `changed` +1 并调用 `RuntimeRulesTracker`；`subs.Update` 启用订阅 nodeDns 变化计入 `changed`；`api/subscriptions` applied 增加 `reason` 与 pending 时 `pendingRestart.details`。
- 边界：仅 525 第二条；不纳入 525 第三条及其它条目；不改 core/sing-box 源码与补丁锁、不改面板、Mihomo 退役方向逻辑不启用；无新增/变更路由，仅补齐原订阅 applied 响应与 526 对齐的可选字段。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时构建 `d688af7a…`，测后恢复基线）：首轮发现 PATCH nodeDns `changed`、applied `reason`/`details`、原因/明细顺序、规则热加载派生字段与 `changed` 计数差异，已补齐并复验。最终逐项一致：PATCH `nodeDns=udp://119.29.29.29` 两机 200/`changed:true`/`applied.ok:false`/`reason:"dns-infrastructure"`/`pendingRestart:{pending:true,reasons:["dns","nodes"],details:["dns_node_resolver","nodes_and_groups"]}`/同一文案，改回值后 `changed:true`、`applied.ok:true changed0 pending false`；停用订阅两机 `{ok:true,changed:29,pending:false}`、节点出站与内核节点消失、配置保留退役解析器、`pending=false`；同进程重新启用同一解析器两机 `{ok:true,changed:29,pending:false}`、节点恢复、`pending=false`；再次停用后切换 `rejectQuic` true→false 两机 `{ok:true,changed:1,pending:false}`、route.rules 与 config 实际更新、pending=false；停用态 `POST /deploy` 两机成功、配置移除 `dns-sub-*`、`pending=false`；完整部署后重新启用原解析器两机均 `ok:false`/`dns-infrastructure`/相同 message/details/reasons、`pending=true`。两机各步骤 applied/顶层 changed/pendingRestart/节点与内核状态一致（基线 outbounds/route 条数差异属既有配置差异）。恢复：两机 SQLite/etc/rulesets/data 文件/网络配置与 `.6` 原二进制恢复，二进制/config/meta 哈希与 API 归一化回到基线，`pendingRestart=false`、内核运行中、无残留；基线 `E:/tmp/unlock/525dns-baseline`。
- 验证：受影响包测试（`hotswap`、`singbox`、`hotapply`、`subs`、`api/subscriptions`、`api/service`、`api/profile`、`api/groups`、`cmd/openbox-backend`）、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过。

## v0.1.525 批量刷新按最后内核状态提示（第三条，追加，对齐 526）

- 上游差异：`v0.1.524`→`v0.1.525` panel dist 唯一语义变更为 `openboxSubscriptions-*.js`（3138→3352 字节；runtime-streams 主体字节一致，仅导出别名重排）；`v0.1.526` 该 chunk 主体与 525 相同。525/526 批量刷新以最后一条带 `applied.pendingRestart` 的响应为准（含 `pending:false`）；提示前把 `applied.pendingRestart` 同步进共享 `serviceStatus`；`changed && pendingRestart.pending` 先显示共享标准待重启提示（`reasons/details` 文案、`key=restart-pending`、8000ms），共享提示显示成功则抑制订阅专用警告，无签名（如内核未运行）才回退订阅专用文案且同 key；成功提示 `key=subscription-saved`；签名变空清空已显示标记并关闭 `restart-pending`。
- 本地差异（补齐前）：`openboxSubscriptions.ts` 只记录 `pendingRestart.pending` 为真的 applied，会残留前一次待重启提示；提示前不同步共享状态、changed+待重启总弹订阅专用警告、通知无 key；`kernelService.ts` 无共享更新/提示 helper、无已显示签名去重、签名清空不关闭旧 toast；`api/openbox.ts` 订阅 applied 类型缺 `reason`/`pendingRestart.details`。
- 对齐：`kernelService.ts` 新增 `applyPendingRestartToServiceStatus`（写回 pending/reasons，details 仅数组时携带）与 `showRestartPendingToast`（按签名与明细展示 `restart-pending`，无签名清标记关闭并返回 false），`shownRestartPendingSignature` 防 watcher 重复，空签名时 watcher 清标记并 `dismissNotification('restart-pending')`；`openboxSubscriptions.ts` 批量改为 `res.applied?.pendingRestart` 时覆盖 `applied`，`notifySubscriptionSaved` 同步共享状态并按 526 处理共享提示/回退/成功 key，保留既有启用订阅过滤、失败/降级/跳过与重载逻辑；`api/openbox.ts` 补类型。
- 边界：仅 525 第三条；不改后端/内核/HTTP 路由/三语文案/前两条。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新 dist，测后 `.6` 原 dist 恢复）：Edge CDP 3 场景（批量 true→false 清旧提示与成功；批量 false→true 共享标准提示单条且无订阅警告；内核停用回退订阅文案）两机 before/early/settled 的 toast 文案/数量/类型、侧栏重启 ARIA/角标/禁用、刷新按钮状态、refresh 调用顺序全部一致；仅服务状态 GET 次数 `.5` 2 次、`.6` 1 次，属本地既有 `refreshServiceStatus` 实现差异。恢复后两机二进制/dist 哈希、API 归一化（仅 uptime/exportedAt 动态字段）、`pendingRestart=false`、内核运行、无临时 tar 均校验通过；基线 `E:/tmp/unlock/525c-baseline`。
- 验证：`panel` type-check、build（14.56s，630 个 .gz）、源码/产物静态断言 11 项、`git diff --check` 通过。

## v0.1.512 面板持久化存储与背景图可靠性（#1083 persistentStorage，追加，对齐 526）

- 上游差异：v0.1.526 panel `runtime-streams` 中 `persistentStorage` 以 `config/` 前缀 99 键白名单同步设置：启动 `GET /api/storage`（`no-store`）；远端非空合并过滤写回本地；远端空本地非空整份 `PUT` 过滤快照；空本地且远端不可达进入 `hydrationPending` 延迟水合（安装 `Storage.prototype` patch 收集写入，恢复后合并 dirty/removed 水合派发 StorageEvent 并 PUT）；非空本地不可达保留本地稍后同步。写回优先 `PATCH /api/storage` 仅变更键（404/405/501 回退 PUT），待同步队列存 `openbox-storage-pending-v2`（set/remove）跨刷新保留，`online`/退避 `[3000,10000,30000,60000]ms` 重试，400ms debounce 与 `beforeunload`/`pagehide`/`visibilitychange` 时 `keepalive` flush；认证状态未验证时不发请求不装 patch。入口静态导入 `runtime-streams`，settings/proxies/connections/logs/siteLatency/indexeddb 在持久化初始化前已写入默认值，`auto-import-settings`/`import-settings-url` 在 App 挂载时初始化。背景图服务端 `/api/background-image` 优先并回写 IndexedDB，服务端空值清缓存与显示；保存先上传、失败 toast `backgroundImageSaveFailed` 且不更新本地，请求 `no-store`/可 abort。
- 本地差异（补齐前）：仅整份 PUT，无白名单/PATCH/离线队列/延迟水合/退避/跨标签页；`main.ts` 在持久化后才导入 store 导致启动时序分叉；`auth.ts` 未区分未验证状态；`indexeddb.ts` 打开失败不重试、事务未等 `oncomplete`、背景本地优先且不清陈旧缓存、无 abort/no-store、上传失败被吞；`ZashboardSettings.vue` 保存失败仍更新本地地址且无提示。
- 对齐：重写 `persistentStorage.ts`（100 键白名单 = 上游 99 + 本地 `config/speedtest-expected-status`；`openbox-storage-pending-v2`；PATCH 增量 + 404/405/501 回退 PUT；延迟水合合并 set/remove 后替换本地并派发 StorageEvent；退避重试；Storage.prototype patch 带 suppression/auth/白名单判断；`beforeunload`/`pagehide`/`online`/`visibilitychange` 与 `keepalive`；导出快照/过滤/应用/持久化与 suppression helper）；`auth.ts` 新增 `serverAuthVerified` 与 `applyServerAuthStatus({verified})`；`main.ts` 最前 `loadSharedRuntimeModules()` 导入 6 个共享模块（不含 autoImportSettings），bootstrap 顺序 cleanup → auth → persistentStorage → suppression 内挂载；重写 `indexeddb.ts`（打开重试、事务完成/中止、服务端优先、错误 `{message}` 抛出、abort、空值清缓存、先传后写 IDB）；`ZashboardSettings.vue` 失败 toast；三语 `backgroundImageSaveFailed`。
- 边界：仅 #1083；后端与 HTTP 路由/字段未改；`config/proxy-sort-type-default-fixed` 为本地既有不同步键。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新 dist `2d5b1a67…`，测后恢复）：Edge CDP 7 场景（空本地水合远端过滤快照、reload 加载背景、服务端空清背景缓存、离线启动修改恢复 PATCH、离线 pending 跨 reload 恢复、背景保存失败 toast 与成功写入、auth 未验证跳过同步）两机请求序列/方法/头/体、localStorage 键值、pending JSON、toast、IDB 与背景样式归一化一致（仅时间戳与本地既有 2 键差异）。恢复后两机哈希/API 归一化/`pendingRestart=false`/内核运行/无临时文件校验通过；基线 `E:/tmp/unlock/525d-baseline`。
- 验证：`panel` type-check、build（19.56s，635 个 .gz）、静态断言 13 项、`git diff --check` 通过。

## v0.1.512 路由对比页请求错误统一右上角通知（追加，对齐 526）

- 上游差异：v0.1.526 panel `ConnectionWorkspacePage-DLKjGRU6.js` 的 `RouteComparison` 在两个失败 catch 里发右上角 `showNotification({ content, key, type:"alert-error", raw:true })`（key `route-comparison-rule-error` / `route-comparison-actual-error`，默认 3s），开始/成功/切测法/`[target,port]`/卸载时 `dismissNotification` 对应 key；实际测试空 message 兜底 `routeCmpPillFailed`；模板 ⑤ 出口站出错只显示「—」。
- 本地差异（补齐前）：仅内联 `ruleError`/`actualError` 原文，无 toast、无 key、成功与切换后不清理、无空消息兜底。
- 对齐：`panel/src/components/rules/RouteComparison.vue` 增加 `dismissNotification`/`showNotification` 与两枚 key，按 526 时机关闭/弹出 `raw:true` 的 `alert-error` 通知；错误分支内联改「—」；`actualError` 空消息落 `t('routeCmpPillFailed')`；三语与后端未改。
- 边界：仅面板此组件；不改 514 目标分流弹窗与路由推算/测试逻辑。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新 dist `6748e0ef…`，测后恢复）：CDP 拦截三个测试接口 500，sing-box 与 mihomo 下 8 场景（错误 toast 文案/类型/数量、同 key 不叠加、3s 自动关、改目标即关、成功即关、内核诊断错误、重测不叠加、卸载关闭）两机一致；差异仅既有 `.5`「按前提推算」/`.6`「已推算」与毫秒数。恢复后两机哈希/API 归一化/`pendingRestart=false`/内核 sing-box 运行/无临时文件校验通过（`bad 0`），基线 `E:/tmp/unlock/512rc-baseline`。
- 验证：`panel` type-check、build（28.66s，635 个 .gz）、静态断言 12 项、`git diff --check` 通过。

## v0.1.515 目标分流页首次进入列表空白与策略顺序保存队列（#1107/#1110，追加，对齐 526）

- 上游差异：514 的 `RoutingPoliciesCard` 把 `let se=!1,Y=null` 写在 immediate watch 之后，首次进入触发 TDZ 报错列表空白（#1107/#1110）；515 把 `let Y=[],ke=0,Z=[],j=false,G=null` 挪到 watch 之前，并补 `Vt`/`It` 比较、队列回显 splice、保存中外部修改代际递增、拖拽保存串行队列与失败回滚（`routingSaveFailed` key `routing-policy-order-save`）、toggle/save/delete `g||j` 守卫。
- 本地差异（补齐前）：仅 462/511 式 immediate watch 与直发 `persist(rows)`，无队列/回显/代际/回滚。
- 对齐：`panel/src/components/routing/RoutingPoliciesCard.vue` 按 526 增加 `confirmedPolicies`/`policySaveGeneration`/`policySaveQueue`/`policySaving`/`pendingPolicySave`（均声明在 watch 前）、`samePolicyMeta`/`samePolicyIds`、`onPolicyDragEnd`/`runPolicySaveQueue`，模板 `@end="onPolicyDragEnd"`，四处守卫加 `policySaving`；三语/后端未改。
- 边界：仅此组件；不改档案接口与其它条目。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新 dist `54546a53…`，测后恢复）：CDP 拦截 `PUT /api/openbox/profile`，首次进入/reload（12 条既有站点集全渲染、无 JS 异常）、慢保存连续两次拖拽（PUT 串行、最终=最后一次）、失败回滚 + toast、保存中 toggle 不重入、档案全程不变，两机逐项一致（`bad 0`）；基线 `E:/tmp/unlock/515rc-baseline`。
- 验证：`panel` type-check、build（24.25s，635 个 .gz）、静态断言 11 项、`git diff --check` 通过。

## v0.1.515 面板后台标签页测速、连接路由查询取消与热应用告警（追加，对齐 526）

- 上游差异：对比 514→515 `runtime-streams`（515→526 未再变）与三语：连接页按分流子组查询加 500 条 LRU/5min 缓存、15s 超时、15s 失败退避、每 host 取消、queued>hosts+64 清队；展开顺序稳定改为缺项 60s/上限 128 的通用 helper 且组与子组都用（组在连接详情弹窗打开时也冻结）；新增 chains→下载速度共享 computed 替掉 4 处 filter+reduce；sing-box 自动择优组 stale 补测改队列单跑 + `document.hidden` 暂停清队 + 代际/设置保存重置；解锁调度状态独立 store（引用计数、running 3s/idle 30s、最小 2s、single-flight+序号、可见性补拉）；22 个三语键（unlockHotApply* + systemAlertUnlock*）、hot-apply alert-warning toast（key `openbox-unlock-hot-apply-pending`，8s，按 state:lastError 去重）与系统提示 4 条 unlock 告警；解锁策略状态值 `blocked_no_match`。
- 本地差异（补齐前）：`connectionGroups.ts` 511 式单 AbortController+pLimit(2)+done 集（无缓存/超时/退避/单 host 取消）；stableGroups 只对组永不过期；4 处「/s」各自 filter+reduce；`proxies.ts` 同步 for 直接测（无 hidden/队列/代际）；无 unlock store（卡片 5s setInterval）、无 toast 与 unlock 告警、缺 22 键；`scheduler.go` 输出 `blocked`。
- 对齐：改 `panel/src/store/connectionGroups.ts`、`proxies.ts`、`connections.ts`、`composables/connections.ts`、`composables/systemAlerts.ts`、`components/kernel/UnlockScheduleCard.vue`、`KernelServiceCard.vue`、`components/proxies/{FailoverLaneDetail,ProxyChainLayers,ProxyEmbeddedGroup}.vue`、`api/openbox.ts`、`i18n/{zh,zh-tw,en}.ts`；新增 `panel/src/store/unlockSchedule.ts`；`backend/internal/nodeunlock/scheduler.go` + `unlock_reliability_test.go`。
- 边界：不改多 WAN（H）与其它条目；三语键按 526 原文。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新 dist `35359eaf…`，测后恢复）：CDP 拦截 `/api/openbox/unlock-schedule/status` 喂 4 组状态，两机一致：failed+boom → toast「解锁能力已更新，但热应用到内核失败（boom），将自动重试。」+ 铃铛 4 条（blocked_no_match/blocked_untested/correlated-hold/hot-apply）；metadata_unavailable 无 reason → toast 与 1 条 MetaDetail 告警；基线无解锁 toast/告警；running 时 7s 内 2 次请求、hidden 后 7s 0 次、可见 +1。无 JS 异常。
- 验证：`panel` type-check、build（36.12s，635 个 .gz）、静态断言 17 项、backend `go test ./internal/nodeunlock/ ./internal/api/unlockschedule/ ./internal/unlockfilter/`、`git diff --check` 通过。补充真机对照：按分流查询并发 2/缓存 0 请求/500 后 15s 退避/15s abort 后重试；伪造 connections WS 的展开冻结/60s 缺项原位/>60s 末尾；mock 失效 urltest 的 sync→delay(force=false,priority=background)→sync+refetch、节流、单跑、hidden 清队、node 变重测、settings-saved 重置、mihomo 不触发；伪造 chains 的嵌入组 6.5 kB/s 去重与 ProxyChainLayers 4.5/5 kB/s；两机逐项一致、`bad 0` 恢复。`FailoverLaneDetail` 因两机无故障转移组未触发（静态断言同一 helper）。


## v0.1.516 节点批量测速增量历史、严格单调版本、轮询竞态与 IPv6 检测残留（追加，对齐 526）

- 上游差异：526 `.5` 实测 `/api/openbox/nodes/latency`：`historyScope=batch` 只回本批变化名字的完整样本 + `historyScope/previousUpdatedAt/updatedAt`；`none` 不回 history 只回 scope + 两个版本；缺省、`full` 与未知值回整份 history + `updatedAt`；NDJSON `progress:true` 首行 `{"done":[]}`、末行同形按 scope。`samples`/`sync` 回包带 `updatedAt`，服务端 `updatedAt` 严格单调（同毫秒也 +1）。面板 `latencyHistory` 有 seq + 版本水位/按名字水位，批次响应按 `previousUpdatedAt===lastUpdatedAt` 才推进水位、回退重拉；批量测速请求带 `historyScope:"batch"`，单批合增量、多批/失败/none 收尾 force 拉整份；代理页/连接页 15s 轮询 await 后复查 disposed/pollSeq/可见性，autoRefresh 带代际；IPv6 结果按 extra 历史给 true/false、按当前节点剪枝、settings-saved 清空、批量回写要校验 IPv6 开关与配置代际。
- 本地差异（补齐前）：后端无 `historyScope`、无严格单调 `updatedAt`、无 `Changed/PreviousUpdatedAt`、samples/sync 无 updatedAt、NDJSON 无首行空 done；前端无 seq/水位（`applyServerHistory` 只整份覆盖）、无 batch 合并/补拉、轮询无卸载与可见性复查、autoRefresh 无代际、IPv6 只写 true 不剪枝不清空且批量回写无门控。
- 对齐：`backend/internal/latencyhistory/latencyhistory.go`（`mutateEx`、`Recorded`、`RecordWithInfo`）、`backend/internal/api/latency/latency.go`（`HistoryScope`、`recordOutcome`、`addRecorded`、stream 首行）、`backend/internal/api/latencyhistory/latencyhistory.go`（samples/sync updatedAt）；`panel/src/api/openbox.ts`、`store/latencyHistory.ts`、`store/proxies.ts`、`views/ProxiesPage.vue`、`views/ConnectionsPage.vue`。三语未新增。
- 边界：仅 516 本项；不改其它 516 条目与 A~H。既有非本项观察：`.5`/`.7` `/latency-history/samples` 对不在当前节点/组名单或未来时间的样本返回 200 但不写入（main 的 Add 仍接受）；`.5` 单标签样本保留 >10 条而 main 为 10，均未在本项改。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时新后端 `98bd410a…` + dist tar `4a5560f8…`，测后恢复基线 `bad 0`）：API 各 scope 响应键/值、NDJSON 3 行结构、真实节点 batch 只含变化标签、samples/sync updatedAt 及连续写入严格递增、batch previousUpdatedAt 对齐版本均一致；面板 CDP mock 8 组场景（IPv6 extra true/false/prune、settings-saved 清空、单批 batch 不重拉且水位推进、prev 不匹配下轮补拉、44 节点两批收尾 +1 整份、500 失败 +1 整份、ProxiesPage/ConnectionsPage 隐藏 0/可见 HomePage+未提前推进水位 poll 2 次/卸载 0、IPv6 挂起期间 settings-saved 后响应不回填）两机归一化 0 差异、无 JS 异常。
- 验证：backend `gofmt`/`go vet`/`go test ./internal/latencyhistory ./internal/api/latency ./internal/api/latencyhistory ./internal/latencyprobe -count=1` 通过（依赖 sing-box 的 `TestStoredJobsStream` 本机无内核跳过，首行已由真机流验证）；panel `npm run type-check`、`npm run build`（23.73s，635 个 .gz）、`check516a.mjs` 27 项、`git diff --check` 通过；恢复 `restore515rc.mjs` `bad 0`。

## 2026-12-25 v0.1.517 凭据查看/分享码/CPU 图表/路由器标识/运行时长/测速提示（对齐 526）
- 后端：`POST /api/openbox/client-app/share-codes` 517 起接受 `{serverIds}` 返回封存分享码；保留 `{links}` 兼容；坏类型 400 `{"error":"links required"}`。`profile.MaskedProfile` 掩码规则按 526 长度分档，.5 实测 `secret-517`→`se****17`。
- 前端：PasswordInput 眼睛/复制、ServerEditDialog 脱敏链接与按对话隔离异步校验、ShareCodeDialog app/link 码弹窗、ShareNetworkPage 按钮顺序（电源/扫码/复制/编辑/删除）、ShareNodeCodesCard serverIds 出码零加载 reveal、HardwareLoadCard compact 2/4/8 列、RouterIdentityCard 内核页、kernelService uptime 平滑/隐藏暂停/追平、proxies 测速轮次与配置代际隔离。
- 真机 `.5` 526 vs `.6` 临时构建逐项一致（见 STATUS.md 本轮）；`.6` 测后恢复基线。

## 2026-12-25 v0.1.518 策略穿透默认收起、逐层展开与节点页签独立（对齐 526）
- 518 相比 462/517 的增量：穿透外层打开时不再把所有 `penetration:${root}:level-N` 置 true，而是清理该 root 键，各层按 `default-expanded=false` 默认收起；点击某层只写该层键；展开状态下链变化只清变化层键（含子键），保留其它层用户状态。
- 键隔离：穿透内链式层用 `penetration:${root}:level-N:chain-upstream:...` / `:chain-target:...` / `:chain-lane:...`，普通节点页签仍用 `chain-upstream:...` / `chain-target:...`，两处折叠互不干扰；`FailoverLaneDetail` 穿透内键为 `penetration:${root}:level-N:lane:${group}:${laneId}` 默认 false，其它位置回退原键默认 true。
- 真机 `.5` 526 vs `.6` 临时 dist 逐项键一致（见 STATUS.md），测后恢复 `.6` 基线。

## 2026-12-25 v0.1.518 放宽内网/局域网地址限制（对齐 526）
- 517 的 `netguard`/`contentfilter.IsPrivateHost`/`probe.isPublicProbeBandwidthAddr`/`newGuardedDirectTransport` 在 518 已移除；526 保留内容过滤仅 https/格式校验，私网 https 返回 `source_fetch_failed` 而非 `source_url_private`。main 删除内容过滤私网拦截与映射；其余四项（订阅、URL 诊断、延迟探测只校验格式，带宽保存仍公开 https）已与 `.5` 526 实测一致，未改。


## v0.1.521 MASQUE 与 v0.1.515 登录/重名迁移差异收口（追加，对齐 526）

- 上游差异（2026-12-26 `.5` 526 实测）：MASQUE `network` 仅 `h3-l4proxy` 合法（trim+大小写不敏感），其余（含 `h3`、`h3-l4-proxy`）为 `invalid masque network`，且只有 `h3-l4proxy` 可不带 ip/ipv6；`ip-stack` 非空 string 在 mihomo 转换期报 mapstructure 日志 `'ip-stack' expected a map, got 'string'`，map.mode 仅 auto/gvisor/mips（非法值/数字显示为小写 `%q`，bool 报 unconvertible type），`{}`/null/空串通过；private/public key 用 `x509.ParseECPrivateKey` 与 `x509.ParsePKIXPublicKey` 解析并断言 ECDSA（不校验配对），错误为带时间戳的 mihomo 日志 `proxy 0: failed to parse private/public key: …` / `failed to assert public key as ECDSA`；错误顺序为 base64 格式 → 字段校验 → ip-stack 运行时 → 密钥解析。`h3-l4proxy` 在 Mihomo 与 Clash 导出中均省略 `udp`；`.5` 的 Mihomo 输出包含 true 的 `skip-cert-verify`/`remote-dns-resolve` 与 `dns`。v0.1.515：手工改名节点只有被同名新节点顶替（或同原始名）才迁移旧引用，旧名消失不按指纹兜底；登录链路并发请求 user/getSubscribe 与 user/server/fetch；订阅拉取对非 429 HTTP 错误同 UA 重试一次、429 立即停。
- 本地对齐：`backend/internal/sub/masque.go` 实现上述网络/ip-stack/密钥校验与日志错误；`core/internal/mihomo/masque.go`、`backend/internal/subshare/public.go` 改用 `h3-l4proxy`；`backend/internal/nodeidentity/identity.go` 兜底配对仅双自动节点；`backend/internal/subs/login.go` 并发拉倍率；`backend/internal/subs/subs.go` 非 429 重试一次。单测同步更新并新增 MASQUE 运行时错误、h3-l4proxy、手工不兜底、并发倍率与重试用例。
- 真机对照：`.5` 526 vs `.6` 临时 `openbox-panel 2bf35231…`/`openbox-core 3b9dc66e…`：MASQUE 预览 29 用例 + 5 额外密钥用例归一化时间戳 0 差异；sing-box 均过滤、Mihomo 完整输出与 h3-l4proxy 无 udp 逐字节一致；t6 重名顶替与 t4 自动重命名结果一致；cmp515 全流程状态/文案/mock 计数一致（仅动态 id/时间、`.6` 基线 pending 的 applied.changed 与各自备份内容差异）；测后恢复两机基线并核对 profile/subs/groups/backup 与基线二进制哈希。
- 验证：`gofmt`、`go vet`、后端五包 `go test -count=1`、core `go test ./internal/mihomo -count=1`、Linux amd64 双模块构建、`git diff --check` 通过。

## 2026-12-26 v0.1.519 定时自动重启（内核 + 面板，对齐 526）

- 上游反汇编（v0.1.526）：`collector.(*Scheduler).TickAt`（de51a0 起）读 `schedule-state.json`，按本地时区整点、`days` 日历日间隔、`LastTryAt` 10 分钟节流判断；支持 `skipped:update-started`、`busy:update-running`、`core stopped, skipped core deploy`、`core restarted`、`core restarted (warning: …)`、`error:core:<err>`、`error:panel:<err>`，日志分别为 `[schedule] auto-restart skipped: open-box update just started`、`[schedule] auto-restart deferred: open-box update is running`、`[schedule] auto-restart: <result>; restarting panel`、`[schedule] auto-restart plan changed mid-flight, skipping panel restart`、`[schedule] auto-restart core failed: %v`、`[schedule] auto-restart panel failed: %v`；`ResetAutoRestartSchedule` 在计划 PUT 变化时清空四个 `autoRestart*` 字段；`RestartPanelDetached` 使用 `sh -c <script> sh <svc>` 10 秒超时；`server.New` 注册 `RestartPanel=RestartPanelDetached`（闭包 `func70`）。
- 上游状态与校验：`schedule-state.json` 为 0600，`autoRestartLastAt/LastTryAt` 为 UTC RFC3339（`.5` 实测 `2026-12-25T18:00:55Z`）；`.5` 真机实测重写时只保留 `subscriptions` 与 `autoRestart*`，其它顶层字段（`openboxUpdate`/`openboxSchedule`/任意键）丢弃、空 subscriptions 省略、无 autoRestart 字段时 Reset 不改写文件；成功写 day/lastAt/result 清 lastTryAt，`busy:update-running` 只写 lastTryAt+result，`error:core:*`/`error:panel:*` 只写 day/result 并清 lastAt 与 lastTryAt（预置旧值实测被清除，结果保留 subscriptions）。`error:core` 缺少 sing-box 二进制的文案为 `fork/exec /opt/open-box/bin/sing-box: no such file or directory`，`error:panel` 服务脚本不可执行为 `error:panel:panel service not found: /etc/init.d/openbox-panel`。校验文案 `autoRestart must be an object`、`autoRestart.enabled must be a boolean`、`autoRestart.hour must be an integer 0-23`、`autoRestart.days must be an integer 1-30`，显式 null（整对象或子字段）也在 `.5` 实测 16 组用例中一律 400；包含 `autoRestart` 的 PUT 不返回 `applied`（profileKeyIgnored 语义）。
- 上游面板：`OpenboxAutoRestartControls` 在 `KernelServiceCard` 重启按钮行内（`| 自动重启 [toggle] 每 [1/3/7/14/30] 天 每天 [00:00..23:00]`，aria-label `自动重启`、`${obAutoRestart} ${geoUpdateEvery}`、`${obAutoRestart} ${obUpdateAutoAt}`；禁用条件 `!enabled || saving`，外层 opacity-50，失败回滚控件值；toast `obAutoRestartPlanSaved`/`routingSaveFailed`，key `ob-auto-restart-plan`），提示 `p.text-base-content/50.text-xs` 位于按钮行外并在 `platform==="container"` 用 `obAutoRestartHintContainer`；`OpenboxUpdateCard` 使用无 margin 的 `border-base-300/60 border-t` 与 `flex flex-wrap items-center gap-2` 按钮行；三语 `obAutoRestart*` 4 键与含「自动重启」的 `timezoneDescription` 取自 `.5` 526 原文。
- 本地对齐与真机：新增 `internal/autorestart`（调度/状态/脚本/脱离进程组）及单测，`profile` 默认/校验/显式 null、PUT 变化重置、`profileKeyIgnored`、`update.Scheduler` AfterTick/justStarted、`main.go` 接线（含 `traffic.Open` 分支导致自动更新不启动的既有缺陷修复）；`.5` vs `.6` 临时构建（最终 `a35bf5cd…`）的 DOM 结构/rect/aria/禁用（中英文）、`.5`/`.6` 开关与下拉保存、16 组校验、sing-box/mihomo/停内核调度、状态 UTC/0600/subscriptions 保留、PUT 清零与未知字段丢弃、核心错误（含状态清 lastAt/lastTry 与 fork/exec 文案）、面板错误、`busy:update-running`、mid-flight 计划变化跳过面板逐项一致，测后恢复两机基线。未真机触发：`skipped:update-started`、`core restarted (warning: …)`、systemd/container 脚本（仅单测/反汇编）。
- 验证：变更文件 `gofmt` 无输出；`go vet ./...` 通过；目标包 `go test -count=1`、`npm run type-check`、`npm run build` 通过；Windows 全量 `go test ./...` 的 mihomo 路径/权限与 nsprobe 平台差异为既有失败；Linux amd64 构建 sha256 `a35bf5cd…`；`git diff --check` 通过。


## v0.1.521 统一节点延迟检测同步与移动端订阅卡片名称宽度（追加，对齐 526）

- 上游 dist 对照：520→521 `runtime-streams` 延迟历史 store 增加版本计数器、sanitize（过滤 `__proto__/constructor/prototype`、`markRaw` 样本）、请求序号/水位/回退/批量合并；`LatencyTag`/`NodeLatencyTip` 从只读 props.history 改为按 `latencyHistoryVersion`/当前节点/故障转移 lastRoundAt watch 重建，重建函数 `replaceChildren(makeHistory())`，点击延迟段统一走有效测速地址 `sc`；`SubscriptionCard` 标题行增加隐藏 sizer `subscription-title-measure`、名称 `minWidth=min(natural,64)` + `title`、计数 `whitespace-nowrap tabular-nums`，并用 ResizeObserver 监听标题行及除名称外的子元素；三语 520→521 无键变化（均 2752）。
- main 对齐：`store/latencyHistory.ts`、`store/proxies.ts`、`helper/nodeTip.ts`、`components/proxies/{LatencyTag,NodeLatencyTip,ProxyNodeCard,FailoverLaneDetail}.vue`、`store/nodeScore.ts`、`components/subscription/SubscriptionCard.vue`；保留直连 `directTestUrl` 优先、托管组 testUrl、独立延迟测试/全局地址回退，历史过滤按 url+expected（含故障转移 lane 合并）；时间线 DOM 增加 `data-node-detection-history="latency"`/`data-detection-value-bar="latency"`/`data-detection-slot`；未引入多 WAN 布局/键（例外 H）。
- 真机与验证：见 `backend/STATUS.md` 2026-12-26 v0.1.521 段：sing-box/mihomo 两机（`.5` 526/`.6` 临时 dist）浮层实时重建、URL 过滤、直连 `DIRECT`/`直连` 有效地址请求、节点/策略/订阅页与 390/360 长名三语布局一致；`.5` 历史 >10 条与 `.6` 旧基线 collector 样本命名/重复为既有后端差异未改；本地 type-check、build、i18n、静态断言通过。

## v0.1.523 路由器与客户端统一圆角 / 概览 Open-Box 内存分项 / 带宽取消保留历史（追加，对齐 526）

- 上游 526 行为对照：`panelGlobalRadius` 在 bundle 顶层、`GET /client/v1/{routerId}/regions` 与共享配对明文（disasm `handlePublicSharePairPost`：`{gen,link,globalRadius}` 经 `sealWithKey`，外层仅 `sealed`）；`/api/openbox/system/resources` memory 拆 `openboxPanel/openboxKernel/openboxBridge`（反汇编 `ParseResidentMemory` 取 `RssAnon+RssShmem`，缺项回退 VmRSS；`readOpenboxMemoryFast/readNutBridgeMemoryFast`）；526 概览 `HardwareLoadCard` 以 `data-openbox-expand`/`data-openbox-memory-breakdown` 展开三张分项曲线，CPU 与内存展开共用容器，侧栏只显示总 Open-Box。
- main 对齐：`backend/internal/clientapp/globalradius.go`、`clientfile.go`、`app_public.go`、`sharepair.go` 下发 `globalRadius`；`backend/internal/sysres/sysres.go` 实现分项与 RssAnon+RssShmem（缺项 VmRSS）；`backend/internal/bandwidth/worker.go` 取消保护；`panel/src/components/overview/HardwareLoadCard.vue` + `api/openbox.ts` + 三语 3 键。共享配对未把 `globalRadius` 放外层响应（实测 `.5` 外层仅 `sealed`，初版误放外层已按真机纠正）。
- 非路由器端项目：523 的「内容过滤稳定性（iOS 重试/内存/同步旧规则）」与「客户端故障转移前复核手动选择和备用节点」属客户端仓库，本仓库无对应实现/字段；仅回归路由器端接口一致，真机客户端行为无法在本仓库覆盖（属证据缺口，不是 main 差异）。
- 真机与验证：见 `backend/STATUS.md` 2026-12-26 v0.1.523 段（`.5` 526 vs `.6` 临时后端+dist；13 组圆角值/指纹不变、共享配对明文、sing-box/mihomo 内存分项与 `/proc` RssAnon+RssShmem、三语 UI、侧栏合计；测后恢复 `.5/.6` 基线）。本地 `go test` 聚焦包与 `vue-tsc`/`npm run build`/i18n/静态断言通过；全量 `go test ./...` 仅既有 Windows 环境 `internal/mihomo`、`internal/nsprobe` 失败。


## v0.1.524 ChatGPT 解锁检测 / 部署快照 / 策略穿透（追加，对齐 526）

- 上游 526 行为对照：526 二进制反出 `checkChatGPT` 首页 capture 512KiB、`cf-mitigated`/挑战正文→failed/challenge、同地区近期通过保留（15 分钟 hold）与旧节点清理；同批核对 `checkGemini` ISO3→ISO2/239 地区/2 跳重定向+Cookie、`check4GTV` JSON `success`、`checkDisneyPlus` GraphQL `RefreshTokenInput`+`QueryEscape`+403；`cachedUnlockTokens`/`deployUnlockSnapshotMode` 部署期令牌快照；`__uf:p:<policyID>` 包装、派生组 `__uf:<groupID>:<hash8>`、`unlockDerived`/`policyUnlockBindings`/`unlockEffectiveHash` 与 `__uf:block` fail-closed；526 带宽接口新增 `maxDailyBytesWithRetries`/`todayDownloadedBytes`/`todayAttemptCount`，按天周期失败 30 分钟后自动补测最多 2 次（单节点单日最多 3 次）；前端 `UnlockPolicyPopover`/`ProxyEmbeddedGroup`/`ProxyPenetrationSection` 状态与节点卡 UDP 胶囊。
- main 对齐：`backend/internal/nodeunlock/{unlock.go,ledger.go,gemini_data.go,v524_test.go}`、`internal/unlockfilter/{meta.go,meta_test.go}`、`internal/penetration`、`internal/routetest/connview.go`、`internal/singbox/{unlock.go,gen.go}`、`internal/mihomo/{unlock.go,buildconfig.go}`、`cmd/openbox-backend/{main.go,unlock_wiring.go,unlock_wiring_test.go}`、`internal/system/initdstate.go`、`internal/bandwidth/{service.go,worker.go,persist.go,measure.go,daily_usage_test.go}`；前端 `UnlockPolicyPopover.vue`、`openboxPolicyState.ts`、`ProxyNodeCard.vue`、`ProxyGroup*`、`ProxyPenetrationSection.vue`、`ProxyEmbeddedGroup.vue`、`ProxiesPage.vue`、三语键与 `verify-i18n.py`。
- 真机与验证：见 `backend/STATUS.md` 2026-12-26 v0.1.524 段（`.5` 526 vs `.6` 临时后端 `e799d374…` + dist `335945ac…`：解锁检测 12 项一致、sing-box/mihomo active `ec7aa9f07d7c1a7e`/blocked `cc028ba8669e6828` 及穿透一致、带宽五字段同形、UI active/inactive/blocked_untested/三语/UDP 胶囊一致；测后恢复两机基线哈希）。
- 补测与差异（2026-12-26 真机）：30 分钟补测与单节点单日 3 次上限在 `.5`/`.6` 均成立（`.5` 11 个健康节点/33 次、`.6` 14 节点/42 次，相邻间隔 1801–1819s，末次后 31m+ 无第 4 次；今日用量计数重启后保留）；同时确认两处既有未对齐：526 上游带宽管理器先做节点健康检查，未通过不开始下载也不计 `todayAttemptCount`（`.5` 3 个 v6 入口节点 0 尝试，main 直接计入）；上游单次下载上限按十进制 1,000,000 字节（`.5` 实测），main `RunOnce` 仍用 `MaxDownloadMB*1024*1024`；`.6` 对 cloudflare/apple 直测返回 403/EOF 属既有探测栈差异，仅自定义 example.com 成功。详见 `backend/STATUS.md` 2026-12-26 v0.1.524 补测段。

## v0.1.520 Docker openbox-tun 排除与 Debian 旁路由 send_redirects（追加，对齐 526）

- 上游 526 新行为：`docker/bin/entrypoint` 的 `openbox_docker` `postrouting` `masquerade` 加 `iifname != "openbox-tun"`（保留 Full Cone/STUN/WebRTC 异源 UDP 回程）；`debian/bin/openbox-ctl` 启动时把非 `lo`/`openbox-tun` 合法接口的 IPv4 `send_redirects` 从 1 改 0 并记录、停止还原，支持 `OPENBOX_PROC_SYS_NET_IPV4`/`_IPV6`/`_IPV4_CONF` 覆盖及 sysctl 回退；462 均无此逻辑。
- main 对齐：`docker/bin/entrypoint` 与上游 526 文件逐字节一致（sha256 `80ee6f07…`，git blob `4e6d9be0…`）；`debian/bin/openbox-ctl` 仅移植这两个函数及注释，保留例外 H（不搬 `openbox-clear-wan-rules`），其余文件未改；无新接口/三语/前端。
- 单测与真机：新增 `backend/scripts/dns-verify/forward-redirect-test.sh`（CI 自动跑，本地 47 项通过）；`.5` 526 原版脚本与 `.6` main 新脚本在真实 busybox sh 下同一检查各 43 项通过，真实内核 `nft -c` 两机通过且未提交表，fake nft 捕获规则一致。边界：无 Docker/Debian systemd 真机，容器 Full Cone 与 systemd 启停未实测；详见 `backend/STATUS.md` 2026-12-26 v0.1.520 段。

## v0.1.521 DNS 刷新与缓存残留（追加，对齐 526）

- 上游行为：`POST /api/openbox/dns/flush-cache` 返回 `{kernel,rewrite,dnsmasq,resolved,nodeDirectUpdated}`（字典序；失败带 `error`），顺序为刷新节点直连 IP → 内核 DNS flush → 7854 rewrite `Invalidate` → dnsmasq/resolved；dnsmasq 接管支持 `cachesize/max_cache_ttl`（1..600 默认 600）及带字段头的备份升级/还原；core 去 `dnsmasq` 出站与 53 回送改 `hijack-dns`；纯 TUN 入口 bypass 加 root→WAN DNS:53；节点直连解析过滤 FakeIP 占位段。
- main 对齐：`backend/internal/dnscache/`、`internal/api/dns/`、`internal/dnsrewrite/`、`internal/system/`、`internal/mihomo/`、`internal/kernelgen/directhosts.go`、`cmd/openbox-backend/main.go`、`openwrt/initd/openbox`、`core/internal/{config,routing}` 与 golden/单测。新增 `usableDirectAddr`/`FilterProfileFakeDirectCIDRs`，跳过 198.18/15、2001:2::/48、fc00::/18 与自定义 `fakeIpRange`，修复 main 把 FakeIP 写入 `obnode-direct-ip.json` 的偏差。
- 真机/验证：`.5` 526 vs `.6` 临时后端 `04472b21…` 的 flush 键序/状态、dnsmasq max-cache-ttl/cachesize、sing-box DNS 规则与 53 hijack、纯 TUN entry bypass、mihomo direct-nameserver/fake-ip-filter 逐项对照；`.6` 篡改 `obnode-direct-ip.json` 后 `nodeDirectUpdated:true` 且重写为真实公网地址（无 198.18 占位），测后两机恢复基线 sha/profile/status。详见 `backend/STATUS.md` 2026-12-26 v0.1.521 DNS 段与 `backend/docs/RECONCILE-521-DNS-STATIC.md`。


## v0.1.521 延迟历史异步防抖合并落盘（追加，对齐 526）

- 上游 526 行为：`probe.NewLatencyHistory` 默认主历史尾部防抖 12s/最长等待 30s；`markDirtyAndScheduleLocked` 在内存立即更新并严格单调推进 `updatedAt`，`scheduleMainFlushLocked` 以 `min(12s,30s-(now-firstDirty))` 重排带 generation 的 timer；`doFlushUnderFlushMu` 锁内拷贝快照、锁外写 `openbox/latency-history`，写成功且期间无新变化清 dirty，写失败保留 dirty 重排；`Close` 停 timer 后补写；`Reset` 防旧缓存复活；站点历史独立 key。
- main 对齐：`backend/internal/latencyhistory/latencyhistory.go` 改为内存缓存+脏标记+异步合并写入，默认 12s/30s，`Close`/`Reset` 与各写路径按 526 语义；`backend/cmd/openbox-backend/main.go` 提升 `siteHistory`、恢复出厂清库后 `Reset` 两者、后台退出等待结束后 `Close` 两者；单测新增防抖/上限/Close/写失败重试/Reset/并发及双文件隔离断言；未改 HTTP/前端/三语/内核。
- 真机与验证：见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-521-PERF-STATIC.md`：`.5` 526 vs `.6` 临时 `openbox-panel 4db05e79…` 两机单条 POST 第6s DB 无/第14s 有，连续 2s 写第29s 无/第32s 有（30s 强制落盘），优雅 restart 后 <2.3s 样本保留且 API 读回，站点 key 不被节点写连带改写；`gofmt`/`go vet`/5 包 `go test -count=1`/amd64+arm64 构建/`verify-i18n.py` 通过；测后两机按基线 tar 恢复（`.6` `ee0d25ff…`、`.5` `b570b1f4…`，health 200、无测试样本）。


## v0.1.521 SQLite 页缓存、后台 WAL 截断/空洞回收与历史小时流量长尾折叠（追加，对齐 526）

- 上游 526 行为：`storage.dsnForPath` 默认 `busy_timeout(60000)` 与 `journal_mode(WAL)`、`synchronous(NORMAL)`、`wal_autocheckpoint(1000)`、`cache_size(-8000)`、`temp_store(MEMORY)`；`initSchemaAndPragmas` 全新库 `auto_vacuum=INCREMENTAL`，1~4 页小库 VACUUM 迁移失败回退 NONE，旧大库不在打开时强制重建；`runDBMaintenanceLoop` 启动 120s 做全量、之后 10min WAL 专用（30s 超时，WAL>4MiB 才 `wal_checkpoint(TRUNCATE)`）、24h 全量（180s 超时，INCREMENTAL 且 freelist≥8MiB 做 `incremental_vacuum(2000)`；NONE 且 freelist≥32MiB/占比≥0.3 时检查数据库分区和有效临时目录可用空间后 `temp_store=FILE→auto_vacuum=INCREMENTAL→VACUUM`，失败回退 NONE；日志原文对齐）；`flushLoop` 60s ticker，每轮 `Flush→pruneIfDue→collapseOne`，`pruneIfDue` 每日有界剪枝（3 天/首次 60 天）并入队，`findUncollapsedBuckets` 小时桶 `COUNT(*)>100`（7 天内且带 `@`）、整日桶 `>300`（>7 天且无 `@`）；`collapseOne` 最多 6 候选，小时桶（键含 `@`）成功继续下一候选、整日桶成功即结束本轮，失败 `attempts[day]++`（≤3 放回队尾、>3 丢弃并清计数）并打 `[traffic] 折叠历史域名桶失败(%s, attempt=%d):%v`；`CollapseDay` 小时保留 100、整日保留 300，其余合入 `~other`；`usage` 返回 `collapseAfterDays=7`。
- main 对齐：`backend/internal/store/sqlite.go` 补齐 `sqliteDSN`/`prepareAutoVacuum`/`sdb` 统一路径；新增 `maintenance.go`+`diskfree_unix.go`/`diskfree_windows.go` 实现 526 的 `Maintain`、WAL checkpoint、INCREMENTAL 回收、磁盘保护 VACUUM 迁移与 `RunMaintenanceLoop`；`main.go` 将维护循环接入 `background` 收尾链并等待退出。`backend/internal/traffic/store.go` 将 `CollapseAfterDays` 改 7、`OtherLabel` 改 `~other`（兼容迁移旧 `其他`）、新增 `UncollapsedBuckets/CollapseBucket/PruneBatch` 与小时门限 100；`collector.go` 增加独立 60s flush ticker 与 526 等价 `pruneIfDue/collapseOne` 队列节拍（原先按 30 天同步全量折叠的路径仅在显式 `Maintain`/单测保留）。
- 已知边界：自研后端没有 526 的 `diag.WaitInitialPhase` 子系统，60s ticker 在 `TrafficCollector.Run` 启动即创建（首轮比 526 早 0–7s）；24h 周期/30s/180s 超时触发与磁盘不足/VACUUM 失败分支以反汇编常量和单测覆盖，真机仅验证 120s 首轮、10min WAL 分支、INCREMENTAL 动作、存量 VACUUM 成功路径与流量折叠；前端/三语/`panel/dist` 无改动（既有 `~other` 映射已对齐）。
- 真机与验证：见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-521-SQLITE-STATIC.md`：`.6` 临时 `39caf4…`/最终 `ec975a37…` vs `.5` 526 `b570b1f4…`，WAL 6,703,272→0（+约10min）、空库 `auto_vacuum=2`、.6/.5 120s 存量回收日志一致、2 小时+2 整日桶按“小时继续/整日停止”节奏折叠（101/301，`~other`，sum 不变）、`usage` 字段两机一致；测后恢复基线 `.6 ee0d25ff…`/`.5 b570b1f4…`，health 200，临时文件清理。


## v0.1.521 `/connections` WebSocket 接入广播复用（追加，对齐 526）

- 上游 526 行为：`proxy.ServeWS` 在 Cookie 与 API Key 两分支对精确路径 `/connections`、`/memory`、`/traffic` 且握手合格（GET、Upgrade 含 websocket、Version 13、Key 非空、无子协议、Extensions 仅 permessage-deflate）的请求走共享广播；`normalizeSharedBroadcastWSURL` 仅接受三路径，丢弃认证 query（token/apikey/api_key/secret/targetbase 大小写不敏感）与其他 query；`/connections` 取首个 interval，白名单 500/1000/1500/2000/3000/5000/10000，非法/缺失则省略并入无参房间（真机确认非回退直连）；`/memory`、`/traffic` 忽略 query；房间按规范 URL 复用单条上游，广播 text/binary 帧，新订阅 2s 内补发最近帧，引用清零关上游并删房间；上游读关闭 close 1001 `upstream closed`，目标不可达新订阅 close 1011 `upstream unavailable`，日志 `[controller-ws] upstream dial failed/read closed (...token=[REDACTED]...)`。API Key scope 真机矩阵：connections→connections:read，memory/traffic→overview:read，logs→logs:read。`/logs` 与不合格握手保持原直连。
- main 对齐：新增 `backend/internal/controllerproxy/broadcast.go`，`controllerproxy.go` `Handler.WS()` 接入共享分流与房间 map；引入 `github.com/coder/websocket v1.8.14`；`backend/internal/apikeys/auth.go` 修正 controller-ws 四条路径 scope 并新增单测。测试：`broadcast_test.go` 覆盖握手资格、URL 规范化/白名单/重复 interval/认证 query 丢弃、共享上游广播、2s 最近帧补发与过期、引用清零/重连、路径/扩展回退矩阵、1001/1011 关闭与日志脱敏、`/logs` 回归；`go vet ./...`、`go test -count=1 ./internal/controllerproxy ./internal/apikeys` 通过；全量仅既有 Windows mihomo 路径/权限与 nsprobe 平台差异失败；Linux amd64/arm64 构建通过（最终 amd64 sha256 `4df7ff30…6231`）；`verify-i18n.py` 2793/2793/2793 通过；未改前端/三语/dist/内核/HTTP 路由/A~H。
- 真机与边界：见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-521-CONNECTIONS-STATIC.md`：`.5` 526 vs `.6` 临时 `4df7ff30…6231` 的 inode 新连接矩阵 18 项完全一致（含 interval 合法/非法/重复、认证 query、子协议/扩展回退、memory/traffic 共享、logs 不共享）；生命周期最近帧 20~32ms、断一个余下继续、全断归零、重连新建；停/启内核两机 1001/1011 与日志脱敏一致；API Key 五组 scope 矩阵一致；测后 `.6` 恢复基线 `ee0d25ff…7913`、`.5` 保持 `b570b1f4…c43aab`，两机 health 200。已知边界：`.5` 不拦异源 Origin 而 main 既有 `sameOrigin` 403 保留不改弱；526 `apiKeyWSRevocation` 撤销现存 API Key WS 属既有未实现项、不在本项广播复用范围；2s 过期边界仅单测。


## v0.1.521 DNS 过滤汇总内存基线与口径（追加，对齐 526）

- 上游差异：v0.1.521 性能项「DNS 过滤汇总取消每 3 秒读时强刷并改为内存基线叠加」。462 `dns-filter-observer.mjs:79-86` `summary()` 每次 `flush()` 轮询/写 SQLite 后查 `dns_filter_hours` 与 `dns_filter_domains`（`ORDER BY count DESC LIMIT 5`）；`finish` 只对 `result==='blocked'` 计域名，且 `elapsed/timed` 排除 blocked。526 `DNSFilterStore.Summary` 0xb1a680（`dns_filter_store.go:537-637`）只调用 `collectLocked`，不调用 `Flush`；内存缓存 `baselineValid/baselineSince/baselineVersion/baselineHours/baselineDomains`，未命中时在锁外 `querySummaryBaseline(since)`（`:480-521`，SQL 查 `dns_filter_hours WHERE hour >= ? ORDER BY hour` 与 `dns_filter_domains WHERE hour >= ? GROUP BY domain`）后 `loadSummaryBaselineLocked`（`:524-534`），最多重试 3 次；`Summary` 固定 24 桶，读基线 map + 叠加未落盘 `hours` map，域名用 `insertTop5Domain`（0xb19f20，上限 5、同 count 域名升序）合并未落盘与基线域名；`Flush`（0xb186a0，`:443-448`）提交后替换未落盘映射、`flushGeneration++` 并清基线有效位；`finishLocked`（0xb17860，`:232-261`）只在 blocked 分支增 blocked/域名、`elapsed/timed` 排除 blocked；`timed>0` 才给 `averageMs`。
- main 现状（对齐前）：`backend/internal/dnsqlog/log.go` `onQuery` 对所有查询域名计数、`TopN=10`、`onAnswer` 把 blocked 的应答也计入 `Timed/Elapsed`；`Summarize` 每次遍历 24 桶全部域名并重排；`summarize` 本身不落盘（与 462 不同但与 526 一致）。
- main 对齐：`backend/internal/dnsqlog/log.go` `TopN=5` + `addTopDomain`；`Domains` 只在 blocked 应答累计；`Elapsed/Timed` 排除 blocked（`Record.Elapsed` 保留）；新增 `summaryBaseline` 内存基线（关闭小时 hourly/totals/全域名计数/Top5）与 `buildSummaryBaselineLocked`/`noteMutationLocked`/`Summarize` 叠加（当前小时变更直接叠加，跨小时或过去小时迟到应答/Restore/Reset 失效重建，返回切片隔离，读取不置 dirty 不落盘；30 秒快照/JSON 结构不变）。测试：`log_test.go` 更新 `TestSummarize` 并新增 Top5 并列/blocked-only、基线外候选叠加、当前/过去小时失效与跨小时、Reset/Restore/不落盘用例；`bench_test.go` 大窗口基准；`api/dnsfilter/records_test.go` 更新 `TestSummaryEndpoint` 期望。前端/三语/dist/内核/HTTP 路由无改动（`verify-i18n.py` 2793/2793/2793）。
- 真机与验证：见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-521-DNSSUMMARY-STATIC.md`：`.5` 526 vs `.6` 同种子 24h×300 域名九项字段/24 桶/Top5 全等（`.6` 旧基线 TopN 10 可复现）；真实日志追加 allowed 20 组后旧 `.6` 把 allowed 排第 1、新 `.6` 保持 blocked-only Top5 不变；两机 100 次轮询字节稳定；`.6` 2000 次 `/summary` CPU 旧 32.34s→新 14.51s（`.5` 1.34s，残差为既有 Status 读 SQLite）；本机基准 `2.23–2.31ms/op / ~1.39MB`→`8.0–8.4µs/op / 1288B`。`go test -count=1 ./internal/dnsqlog ./internal/api/dnsfilter ./cmd/openbox-backend`、`go vet ./...`、全量（仅既有 Windows mihomo/nsprobe 差异）、gofmt、Linux amd64/arm64 构建通过。测后两机按基线 tar 恢复（`.5` `b570b1f4…`、`.6` `ee0d25ff…`，health 200，summary 空态 1782 字节恢复）。边界：不照搬 526 SQLite 专用表/Flush 批次（main 保留内存 48h 桶+JSON 快照，旧快照历史非 blocked 域名 24h 后滚出）；未改前端/三语/内核/A~H。

## v0.1.521 service/status 合并 /proc 扫描、O(1) 内核存活探测与独立代理冲突（追加，对齐 526）

- 上游 526 行为：`service/status` 由 `(*Manager).getServiceStatusJSON` 0xd3b9c0 做 5s 整体 JSON 缓存（`+0x498` 代数、`+0x4a0/+0x4a8` slot），`InvalidateServiceStatusCache` 0xd37140 代数+1 并清空；`sysctx.ReadProcSnapshotDir` 0xac8260 构造一次进程快照供插件冲突、独立代理和 `ProcessTracker` 共用；`IsCoreRunningForRoot` 0xacafe0 / `lookupCachedUptimeDir` 0xaca680 以 PID+startTicks 缓存，命中只读 `/proc/<pid>/stat` 校验；`DetectStandaloneProxyConflictsWithSnapshot` 0xc7ca40 跳过 `/opt/open-box/` 自有进程和六插件运行目录，mihomo/clash/clash-meta/clash.meta 过滤 `-v/--version/-t/-h/--help`，sing-box 只要求独立参数 `run`，`(?i)p-box` 首次命中改写为一条 `standalone-p-box`/`P-Box (<basename>, PID <pid>)`，插件冲突在前；stop 成功等待内核真正退出后 `disable` 自启、响应 `{ok,code,stderr}` 无 `durationMs`，停止态 `raw:"inactive\n"` 且 `core.uptimeSeconds:null`。
- main 现状（对齐前）：`api/service/service.go` 串行调用 `Services.Status`/`Conflicts.Find`/`Pending`，无整体响应缓存，冲突检测起 `sh -c cat /proc/[0-9]*/cmdline` 全扫且只认六插件；`Services` 仅 2s 服务缓存，每次运行态仍 `FindProcs` 全扫；stop 不等 procd 退出、返回 `durationMs`、未 disable 自启，停止态 `raw:"inactive"` 且 `uptimeSeconds` 可能缺键。
- main 对齐：新增 `backend/internal/system/procsnapshot.go`；`system/service.go` 增加 PID+startTicks 追踪缓存、`StatusWithSnapshot` O(1) 校验、`WaitStopped`、停止态形状修正；`conflicts.go` 的 `FindWithSnapshot` 复用快照并新增独立代理规则与 p-box 去重；`api/service/status_cache.go` 5s TTL + 代数，status 单次快照共享，store 写入/动作/部署/内核切换后失效；`store.AddOnChange` 多监听；`api/service` stop 等待 20s、成功 disable 自启、简单动作去 `durationMs`。前端/三语/dist/接口路径不改（label 直接来自后端，`verify-i18n.py` 2793/2793/2793）。测试：`procsnapshot_test.go`、`service_tracker_test.go`、`conflicts_test.go`、`status_cache_test.go`、`store/onchange_test.go`；`go vet ./...`、聚焦 Go 测试通过，全量仅既有 Windows `internal/mihomo`/`nsprobe` 失败；benchmark cached 77–90ns/op vs rescan 26–41ms/op；Linux amd64 最终构建 sha256 `2cea2249…900d`。
- 真机与边界：见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-521-SERVICESTATUS-STATIC.md`：`.5` 526 vs `.6` 临时构建 21 helper 下 10 条冲突归一化 PID 后完全相等（旧 `.6` 仅 2 插件）；warm 0.006–0.024s 对齐 `.5` 0.004–0.023s（旧 `.6` 0.088–0.149s），1s 内字节一致、7s 后刷新；stop 立即停态/无 `durationMs`/关自启与 `.5` 一致，init 停机 JSON 字节一致；mihomo 运行态两机 `kernel=mihomo`、`conflicts=[]`、3 轮 +7s、warm 0.006–0.020s vs `.5` 0.005–0.008s、stop 1.1–1.5s 无 `durationMs`；切回 sing-box 立即刷新。测后两机恢复基线（`.5` `b570b1f4…`/`9abef276…`，`.6` `ee0d25ff…`/`28a8d6a8…`，health 200、API Key 0、pending 状态回基线）。边界：20s 超时/disable 失败文案仅单测；`conflictAutoStopped` 仍恒 false 属既有范围边界；未改前端/三语/内核/A~H。

## v0.1.522 订阅评分曲线复用计算结果（追加，对齐 526）

- 上游 526 行为：`computeSubscriptionScoreHistory` 0xf4e4a0 组合订阅历史与曲线；曲线缓存 `lookupCurveCache` 0xf40980 / `putCurveCache` 0xf40dc0 / `clearCurveCache` 0xf408c0 / `markCurveEntryPersisted` 0xf41760 容量 64（`cmp qword ptr [rsi+0x28],0x40`）LRU；key 含订阅条件、`hashSubscriptionHistoryMembers` 0xf49f00 成员哈希、`curveProbeVersion` 0xf5a2c0 与逐节点 `curveBandwidthSource.version` 0xf5a500；`NewNodeQualityManager.func3` 0xf41a80 的 Store.OnChange 仅对 `nodes`/`subscriptions`/`profile` 清 state 与曲线缓存，`Stop`/`Reset` 也清；miss 经 singleflight `func2` 0xf4f820 `replaySubscriptionCurve` 0xf4c8e0 后 `putCurveCache`；`mergeSubscriptionScoreHistory` 0xf48340 按 at 合并、过滤无效点、最多 60 条；`.5` 真机 60 点曲线来自持久历史+5 分钟桶回放。
- main 现状（对齐前）：`nodequality.queryUncached` 每次查询对每订阅全量 `summarize`/`evaluate`/`aggregateNodes`/`pushScoreHistoryLocked`，只有 Query 级 15s TTL 缓存且任一探测/流量写入 `version++` 即失效；`Run` 只 10s `Tick` 采集流量并每分钟 `Flush`，没有后台评分快照；`main.go` 未监听 store 变更清曲线缓存。
- main 对齐：新增 `backend/internal/nodequality/curve_cache.go`（LRU 64、按订阅/条件/成员集合哈希/每节点 `probeRev`/带宽指纹/配置代际分键、小时探测 summary 缓存 20000、时间状态校验、`ClearCurveCache`）、`subscription_score.go`（`buildSubscriptionLocked` 命中复用节点/聚合/历史并刷新 `Up/Down/ActiveMs`，miss 原算法计算并维护持久历史）、`curve_replay.go`（5 分钟桶 `replaySubscriptionCurveLocked` 最多 60 点、`mergeScoreHistory` 合并截断）；`hours.go` 拆 `summarizeProbesBounds`/`trafficTotals`；`query.go` 加 `Snapshot(ctx)`；`Run` 每分钟 `Snapshot`+`Flush`；`main.go:1781` Store.OnChange 仅 `nodes`/`subscriptions`/`profile` 清缓存。前端/三语/dist/接口形状不改（`verify-i18n.py` 2793/2793/2793）。
- 单测与真机：`nodequality` 9 个新用例覆盖共享/失效/流量 Tick/LRU/时间状态/并发/snapshot/与现算逐字节一致/新条件回放，`go vet` 与聚焦 Go 测试通过（全量仅既有 Windows `internal/mihomo`/`nsprobe` 失败）；本机 benchmark hit 83.8–85.7µs/op vs miss 6.3–14.9ms/op；Linux amd64 构建 `545809f1…`。真机见 `STATUS.md` 2026-12-27 段与 `RECONCILE-522-SCORECURVE-STATIC.md`：两机字段形状与各自基线一致，60 点历史/5 分钟模式、`.6` 无 HTTP 期间后台快照落盘（sqlite mtime 位于查询前）、profile 权重临时切换与恢复、sing-box/mihomo 双内核切换均 200；测后两机恢复基线哈希/health/API Key 0/默认权重。边界：526 历史回放聚合口径与 main 既有权重口径不同，main 保留既有评分/聚合算法，历史逐点分数不保证与 526 相等，本项对齐缓存复用/回放结构与失效语义；真机未做流量压力/破坏性注入（单测覆盖）；未改前端/三语/内核/A~H。


- 容器内存 / DNS 名单保护（v0.1.522）：main 新增 `internal/sysctx` 对齐 526 `sysctx.CgroupMemory`/`cgroupHeadroom` 与 `dnsdiag.dnsMemoryBudgetMB`/`RuleListMaxBytesForSys`/`RuleListDecompressedMaxForSys`/`formatRuleListLimitError`/`CheckDNSFilterMemory`/`CheckSaveBudget`；`sysres.memory()` 在容器内按 cgroup ok 裁剪总量/可用并重算已用，ok=false 保留 meminfo（526 `sampleOnce` 的显示修复）；`rulelist.FetchForSys` 与 `dnsfilter.PreflightSave`/`apply` 预检、`api/dnsfilter` PUT 400 不保存。前端/三语不变（526 dist 无新增文案键，三语 2793 键通过）。真机见 `backend/STATUS.md` 2026-12-27 段与 `backend/docs/RECONCILE-522-CONTAINER-MEM-DNSLIST-STATIC.md`：`.5` vs `.6` 临时构建 system/resources、dns-filter、PUT 往返、sing-box/mihomo 双内核均一致且恢复基线；容器不可读/低预算拒绝分支由单测与 `.6` Linux `sysctx.test` 覆盖（非容器 2GB 真机未做破坏性注入）。估算公式按 526 反汇编译系数还原，真机仅验证正常小名单路径与预算门槛/文案单测。

## v0.1.523 内容过滤内存优化与客户端过滤内存曲线（核对，对齐 526）

- 上游 523 行为：内容过滤稳定性三项在客户端仓库源码包 `open-box-client-0.1.523-kernel-side-source.tar.gz`（sha256 `a18dc90e…f028d`）：`clients/app/ios/OpenBoxTunnel/ContentFilterRuntime.swift` `.ready` 设 `ObclientSetMemoryLimit(28)`/`SetGCPercent(20)`、`ObclientFreeOSMemory()`，`needed=3MiB+meta.size*3` 与 `min(os_proc_available_memory(),45MiB-footprint)` 不足时 `waitForMemory()` 置 `needsRetry`；编译内存错误 `openbox-filter: not enough memory to compile rules` 同样等待重试；验证/快照失败回滚 `previousMetadata`；`PacketTunnelProvider.swift:850-913` 有界退避并仅状态变化时重载内核。`clients/filter/mitm_budget.go` 进程级 12MiB 预算、单脚本 VM、正文/workspace 共享账本；`memory_ios.go`/`install.go` 45MiB 顶、headroom 检查与 `checkSnapshot` 只解码一次复用 doc。523 APK dex/arsc 搜「内存曲线/过滤内存」0 命中，客户端 5 秒内存日志仅本地诊断，不回传路由器。523 i18n 仅删除 `systemMemoryOpenboxTooltip`，无新增键。
- 526 路由器对照：522/523/526 的 `openbox/panelserver/internal/contentfilter.*` 80 函数大小相同；capstone 归一化反汇编 522↔523、523↔526 差异均为 0。`buildClientBundle` 522→523 仅新增 `globalRadius` 的 23 条指令，523↔526 完全一致；526 `/system/resources.memory` 只返回 `total,used,available,openbox,openboxPanel,openboxKernel,openboxBridge`，526 dist 无 `filterMemory/contentFilterMemory/memoryCurve/过滤内存`，只有既有概览 Open-Box 三分项曲线。
- main 对齐：无业务代码改动；523 概览三分项曲线/三语 3 键已由 6be48051c/a903ab503 实现；客户端三项属本仓库外证据缺口（`git ls-files | grep '^clients/'` 为空），520 已记录非路由器端项目口径。本轮补交 `backend/docs/RECONCILE-523-CONTENTFILTER-MEMORY-STATIC.md`。
- 验证：`go test ./internal/contentfilter ./internal/api/contentfilter ./internal/clientapp ./internal/sysres -count=1`、`go vet` 通过，全量仅既有 Windows `internal/mihomo`/`nsprobe` 失败；`verify-i18n.py` 2793/2793/2793、type-check/build（635 `.gz`）通过；Linux amd64 `f162fb15…ef01`、arm64 `26be2e6a…73f54`。真机见 `STATUS.md` 2026-12-27 段：`.5` 526 vs `.6` 临时构建 content-filter `sha256/size/sets/document` 与解密 bundle 逐项一致、memory 7 字段与 sum 成立（sing-box/mihomo 均测）、概览三语展开一致、测后 `.6` 恢复基线哈希并清理 `/tmp`。边界：客户端 iOS 内存优化/重试与旧规则修复无工程/设备未执行；526 无过滤内存曲线接口，不新增字段。

## v0.1.516 节点批量测速历史增量、严格单调版本、轮询竞态与 IPv6 残留（复核，对齐 526）

- 526 行为：`.5` 实测与 main 一致；`/api/openbox/nodes/latency` 按 `historyScope` 回 full/batch/none（batch 仅变化名字完整样本且 `previousUpdatedAt`/`updatedAt`；none 无 history；full/缺省/未知值整份），NDJSON 首行空 `done`、末行同形；`samples`/`sync` 带 `updatedAt`，服务端严格单调（同毫秒/回拨 +1）；前端 seq/水位/batch 合并/prev 不匹配不推进/回退强制重拉；代理页/连接页轮询 disposed/pollSeq/可见性复查与 autoRefresh 代际；IPv6 extra true/false 合并剪枝、settings-saved 清空、批量回写门控。
- main 复核（`304e4617`，不改业务代码）：516 语义仍完整（后端 `mutateEx`/`RecordWithInfo`/`addRecorded`/stream，前端 `latencyHistory.ts`/`proxies.ts`/`ProxiesPage.vue`/`ConnectionsPage.vue`；521 重构仅函数名/写法等价变化）。新增 `backend/docs/RECONCILE-516-BATCH-HISTORY-STATIC.md` 预检表与验证结果。
- 真机对照（2026-12-27，`.5` 526 `b570b1f4…` vs `.6` 临时 `389a0ccd…41ab7` + dist `335945ac…e7dc5`，测后恢复两机基线）：API 形状 0 差异（scope/stream/samples/sync/真实标签严格递增/GET-version-batch 对齐）；真实节点 batch/stream 结构一致；面板 CDP 的 IPv6/单批/C2/D/F/F2/G 断言一致（`.6` C/E 有轮询在途旧版触发的无害整份兜底）；sing-box/mihomo 版本与 scope 探测 `DIFF_COUNT 0`。`.5` 重启后 `updatedAt=0` 为上游不持久化的既有行为，历史数据与基线一致。
- 验证：backend focused `go test`/`go vet`/`gofmt`、`verify-i18n.py` 2793、type-check/build 635 `.gz`、静态断言与 `git diff --check` 通过；证据 `E:/Claude/ob516batch/ev/`。

## v0.1.526 随包内核升级（sing-box 1.14.4-openbox-72 / mihomo v1.19.34-openbox.33）

- 上游差异（对比 v0.1.526 `.5` 源码树与 main 旧补丁集）：sing-box 72 相对 70 新增 nftables `userdata.Get/GetUint32` 非 TLV/截断边界保护、probe 启动 barrier/StartedAt/reusable、urltest keepAlive 注销、DNS 响应 TTL clamp 到 600s、带宽目标放宽（518）与结构化 409、memory RSS `RssAnon+RssShmem` 优先/回退 VmRSS、rule_set 共享 fsnotify watcher、fw4 非 TLV 忽略等；mihomo .33 新增 `replace github.com/metacubex/nftables => ./deps/nftables` 与同款 userdata 边界修复、masque `NodeResolver` 透传、sing-tun legacy iptables pass mark 兼容、`listener/sing_tun/server.go` pass mark/auto-redirect mark 修复、`hub/route/openbox_bandwidth.go` 518 放宽与结构化 409；上游同时带入 C（`openbox_business*`/`business_preference`）与 H（`wan_exits*`/`ResolveWanExit`/`SetWanExitResolver`/`ResetOpenBoxTransport`/`PaceStateless`/相关 dialer mark 与 deps rebind）实现。
- 对齐：按 A~H 例外过滤后合入全部非 C/H 变更。sing-box 锁升 `1.14.4-openbox-72`，补丁集 `87a3bd07…75d7`，整树 `b1a1bb0e…4ed5e0`；mihomo 锁升 `v1.19.34-openbox.33`，补丁集 `f69a636f…441c`，整树 `6a05fc93…4d5483`；mihomo `deps/baselines.json` 增至五个分叉（新增 nftables 基线/overlay/补丁），主模块补丁 71 文件覆盖；`prepare-source.sh`/`versions.sh`/`versions.env`/`upstream-state.json`/锁与文档同步；`publish-kernel-sources` 在推送后上传新整树资产供 `verify-replay.sh` 按锁校验。C/H 未引入。
- 验证与真机：两内核 fresh replay 与目标树逐文件一致（2384/2384、1583/1583），对照上游 526 只剩 C/H 例外；sing-box userdata/fw4 回归、mihomo nftables userdata/sing-tun legacy iptables 测试在 `.6` Linux 实机通过；Linux amd64/arm64 静态构建通过；`.5` 原版与 `.6` 临时部署对照双内核版本、health、service/status、pendingRestart、conflicts、API Key、真实 `/api/open/probe/url` 探测与异常 userdata 注入回归后恢复基线。详见 `backend/STATUS.md` 2026-12-28 段与 `backend/docs/RECONCILE-526-KERNELS-STATIC.md`。

## v0.1.526 Docker x64/arm64 离线镜像包（追加，对齐 526）

- 上游 526：Release 发布 `open-box-v0.1.526-docker-linux-x64.tar.gz`（70,074,095 B）与 `-arm64.tar.gz`（66,027,436 B）及同名 `.sha256`；`docker/install.sh` 按 `open-box-$VERSION-docker-linux-$ARCH.tar.gz` 下载并要求同名 `.sha256`、`--offline --archive/--image`；`scripts/build-docker.sh` 校验 `meta.version` 为 `vX.Y.Z`、`meta.sourceCommit` 40 位 hex（`EXPECTED_COMMIT` 可强制）、tag 默认 `open-box:<版本去v>` 并拒绝不匹配；`docker/bin/panel-env` 526 档位为 <384MiB `48MiB/65`、<768MiB `72MiB/75`、<1152MiB `104MiB/75`、<1536MiB `176MiB/100`、其余 `224MiB/100`。
- main 对齐：`scripts/build-docker.sh` 与上游 526 同步；`backend/packaging/build-package.sh` 的 `meta.json` 增 `sourceCommit`（`GITHUB_SHA` 优先/本地 `git rev-parse HEAD`，40 位 hex 校验）；新增 `scripts/build-docker-archive.sh` 导出离线镜像 tar.gz+`.sha256` 并核对镜像架构；`.github/workflows/release-backend.yml` 新增 `docker-image` 双架构 job（amd64→x64、arm64→arm64，QEMU+Buildx，needs prepare/package）与 release 汇总/归档校验/notes，Release 自动带 Docker x64/arm64 资产；`docker/bin/panel-env` 同步 526，`docker/README.md` 更新自研版本/离线构建说明。`docker/install.sh`/`Dockerfile`/entrypoint/compose 除主仓库地址与 520 既有修正外保持 526。
- 验证与边界：见 `backend/STATUS.md` 2026-12-28 Docker 段与 `backend/docs/RECONCILE-526-DOCKER-STATIC.md`。WSL2 Docker 26 完成 x64 构建/加载/容器 health/`openbox_docker` 表（=1 有、=0 无）与 `open-box:0.1.526` 原镜像对照、arm64 QEMU 构建/加载/架构核对、`build-package` meta `sourceCommit` 两种来源实测、`panel-env` 8 点边界与拒绝路径；`install.sh --offline --archive` 因上游 526 install/compose 未设置 `eth0.send_redirects=0`（entrypoint 要求 all/default/eth0）在 WSL Docker 26 启动阶段失败，已如实记录且未改上游脚本；arm64 未做原生运行（仅 QEMU 构建/加载/哈希核对），实际 Release 资产与在线安装解析在下一项发版后复核。


## v0.1.526 Geo 快照与三语分类（追加，对齐 526）

- 上游 526 基线：`.5` meta/manifest 与上游 `v0.1.526` Release 的 `geodata-0683769f25b4b938e7242632837e846df546de38-sources.tar.xz`（sha256 `e32b0cf2…d3d1`）为 GeoSite 2041 + GeoIP 261，源码包 2041/261 个 JSON 与 526 dist `geo-catalog-BENzR0Zr.js` 名单一一对应；526 dist 导出 `GEO_CATALOG_VERSION="0683769f…de38"`（与 manifest/manifest geoVersion 同值），三语含 `telemetry` 属性拼词；462 旧基线为 `4629f768…`/2025+260。main 源码 `panel/src/constant/geo-catalog.ts` 只有 1899+260 且无版本导出；`gen-geo-catalog.mjs` 仍取 SagerNet；发布端追 MetaCubeX `sing` 头，v1.1.557 误用 `1cd84e0c…`（2052/261），与 `.5` 不一致。
- main 对齐：`panel/src/constant/geo-catalog.ts` 按 526 dist 转为 TS（`GEO_CATALOG_VERSION=068…`、2041/261、467 条 @ 变体、三语文本与 526 一致，移除 3 个已删 `@ads`）；`gen-geo-catalog.mjs` 改用 MetaCubeX `geo/` 快照（默认 068，支持 `GEO_SOURCE_DIR` 离线/API 在线）并输出版本；新增 `verify-geo-catalog.mjs`（`npm run check:geo`）；`versions.env` 更新 `GEODATA_PIN_REF/ASSET/SHA256` 为 526 值，`check-upstream.py`/`.sh` 支持 pinned 提交号，`release-backend.yml` 固定 `GEODATA_SOURCE=pinned` + `OPENBOX_GEODATA_BASE=…/v0.1.526`。`geo-catalog` 构建产物 SHA256 与 526 dist 解压值完全一致；A~H 未改。
- 验证与边界：见 `backend/STATUS.md` 2026-12-28 Geo 段与 `backend/docs/RECONCILE-526-GEO-STATIC.md`。本地离线/在线生成脚本幂等、目录门禁/type-check/build/三语 2793/Go 全量（仅 Windows 既有 mihomo/nsprobe 失败）通过；WSL pinned 编译的 2302 份 `.srs` 与 `.5` geodata 解包件逐文件 SHA256 全等；`.6` 临时部署后 `/api/openbox/update/status` geoVersion/counts 与 `.5` 一致、2302 文件与 manifest 全等、Edge 三语下拉 4 个查询与 `.5` 逐项一致；测后 `.6` 恢复 v1.1.557 基线。`geoDate` 的 YYYY-MM-DD 与 `.5` manifest 时间戳语义差异按 main 现有 `geodata.json` 契约保留。另记录 v1.1.557 Release 资产复核（Docker x64 加载/健康/规则、arm64 config、OpenWrt 包 meta），实际 `docker/install.sh --offline --archive` 因上游 526 未设 `eth0.send_redirects=0` 仍失败，按对齐约束未改上游脚本。

## v1.1.558 发布资产、Geo 校准加载与 LuCI 上传边界（追加，对齐 526）

- 发布结果：`release-backend.yml` run `52207366765`（`ba269f6f`）8 job 全 success，Release `v1.1.558` 非 draft，`target_commitish=ba269f6f…f4f6`；发布后工作流自动提交 `004c6c77` 把 `backend/packaging/upstream-state.json` 的 `geodata.ref/commit` 更新为 526 pin `0683769f…de38`（未手改上游状态文件）。
- Release 资产：下载 x64 `.apk/.ipk`、x64/arm64 Docker `.tar.gz` 与 `.sha256`，`sha256sum -c` 全 OK；各包内 `meta.json` 的 `version=v1.1.558`、双内核 `openbox-72`/`openbox.33`、`sourceCommit=ba269f6f…f4f6`、`geoVersion=0683769f…de38` 一致；`.apk` 内 `geo-catalog-BENzR0Zr.js` SHA256 `2084b2a3…4712` 与 `.5` 相同，`geodata.json` 2041+261。x64 Docker 归档 `docker load` 后 `open-box:1.1.558`（amd64/linux），容器内 `openbox-panel version=v1.1.558`、`geodata` 目录 2303 项，补 `--sysctl net.ipv4.conf.eth0.send_redirects=0` 后 `healthy` 且 `/api/health` 200；arm64 仅 config/meta 架构核对，未原生运行；测试后清理镜像，WSL 回基线。见 `backend/docs/RECONCILE-526-DOCKER-STATIC.md` 4.5。
- `.6` 真机安装与 LuCI 边界：ImmortalWrt 25.12.1（apk-tools 3.0.5）上真实 Edge headless 登录「系统→软件包→上传软件包…」上传 Release `.apk`，确认框显示大小 59.19 MiB、SHA256 与 Release 一致；点击安装时标准 LuCI `/usr/libexec/package-manager-call` 执行 `apk add /tmp/upload.apk`，因包未签名返回 `ERROR: /tmp/upload.apk: UNTRUSTED signature`（退出码 99）。README 离线安装段已注明该现象与 `apk add --allow-untrusted` SSH 兜底；按该口径真机安装 Release `.apk` 成功（v1.1.558-r0、health 200、`/api/openbox/update/status` 的 geoVersion `068…de38`/2041+261/双内核版本与 `.5` 一致，dist index 与 Release 包相同），随后精确恢复 `.6` 测前 v1.1.557 手工基线（含 apk DB 哈希 `5578d477…b27d`、apk 未登记、文件哈希、health/服务状态），`.5` 未改。本轮未改路由器系统脚本/未伪造签名；`.ipk` 无 OpenWrt 24/opkg 真机仅做结构与 meta 核对。证据见 `backend/STATUS.md` 2026-12-28 v1.1.558 段与 `backend/docs/RECONCILE-526-GEO-STATIC.md` 3.4/3.5。

## v1.1.559–v1.1.562 升级解包、LuCI 上传/页升级与 526 进度对齐（追加）

- 上游/主支差异：526 用 `scripts/update.sh` 的 `tar -xzf` 解包扁平 Release 且冒烟跑 `bin/openbox-panel version`；main 自研 Go 更新器曾把根级 `BUILD-INFO.json`/`uninstall.sh`/`update.sh` 判作第二顶层目录并仍冒烟旧名 `bin/openbox-backend`。526/自研发布包均不带签名，ImmortalWrt 25.12 的 `/usr/libexec/package-manager-call` 不传 `--allow-untrusted`，标准 LuCI 上传安装未签名 `.apk` 报 99。526 的升级进度/弹窗使用 `source/sourceLabel/item/attempts/speedBps` 与三行详情（源/进度+速度/切源记录），main 缺字段且面板重启后无 job 时 `Status()` 回落 `idle`。526 升级脚本回退完整包时不会保留可选 `components.json` 失败造成的直连禁用标志。
- main 对齐：`backend/internal/update` 根级普通文件按扁平包接收、冒烟改 `openbox-panel version`；`job.go` 补 526 进度字段与 0.5s 速率，`service.go` 从 `update/journal.json` 恢复 `committing/restarting_core/done/failed`（按当前版本过滤旧日志）；`panel/src/api/openbox.ts`、`composables/openboxUpdate.ts`、`OpenboxUpdateDialog.vue` 对齐 526 三行弹窗/格式化。`openwrt/bin/package-manager-call`+`luci-apk-compat.sh` 仅在 OpenWrt+apk+root 下包装 `install` 的本地 `.apk` 为 `apk add --allow-untrusted`，保留 `.openbox-orig`，面板启动/init 幂等安装、`cleanup` 还原，不改固件原脚本/签名/例外 F。`scripts/update.sh` 条件把根 `geodata/` 纳入 `COMPONENTS`，并在 `prepare_go_component_update` 的可选清单缺失/schema:1/plan 失败回退分支复位 `TRUSTED_DIRECT_BROKEN=0`，修复 LuCI 页升级报 `.sha256` 下载失败。未触碰 A~H，`uninstall.sh`/例外 F 语义未改。
- 验证与边界：`backend/STATUS.md` 2026-12-28 v1.1.559/560/561/562 段与 `backend/docs/RECONCILE-526-UPGRADELUCI-STATIC.md` 第 3 节；v1.1.559/560/561/562 Release run `52219653622`/`52221580212`/`52227693103`/`52230838249` 全 success。`.6` 实测 `update.sh` 与 LuCI 页升级跨版本成功、根 Geo 与 `.5` 一致、LuCI 上传未签名 `.apk` 走 `--allow-untrusted` 成功、面板升级弹窗字段/完成状态与重启后 `done` 保持；测后 `.6` 精确恢复 v1.1.557 基线，`.5` 未改。边界：浏览器脚本 `ui_update_result.json` 的 `ok:false` 为隐藏弹窗 DOM 计数导致，独立 `after_reload_verify.json` 已确认无可见弹窗/无 `idle`；重载前首采样短暂显示初始 `idle`，同期 API 已 `probing`。

## v1.1.526 API Key 空态加号、面板背景默认开启与首次水合（追加）

- 上游/主支差异：526 `EmptyState` 的 action 按钮用 Heroicons PlusIcon（dist path `M12 4.5v15m7.5-7.5h-15`），main 用 `ArrowRightIcon`；526 新装默认开启面板背景并显示 `local-image-1788361724032` + 随包 JPEG（解码 29,187 B，SHA256 `77479b6d…a066e8`），main 图片/地址相同但 `panelseed` 种子缺 `config/custom-background-enabled`，且首次 `/api/storage` 水合只写 localStorage 不派发 StorageEvent，Vue 设置 ref 不更新而显示空地址/无背景。
- main 对齐：`panel/src/components/common/EmptyState.vue` 改 `PlusIcon`；`panel/src/helper/persistentStorage.ts` 初次水合改 `replaceLocalSnapshot(mergedSnapshot, true)` 同步设置 ref 与背景 watcher。`backend/internal/panelseed/defaults/storage-defaults.json` 加 `custom-background-enabled=true`（共 81 条），`RepairKey` 升为 `openbox/repair/panel-defaults-20261228` 并为无图/空地址旧安装补默认图、地址与开关；默认图单测锁定 526 JPEG SHA256。
- 验证：见 `backend/STATUS.md` 2026-12-28 面板背景段与 `backend/docs/RECONCILE-526-BACKGROUND-EMPTYSTATE-STATIC.md`。`.6` 临时构建对旧数据与删除 data 后全新安装均显示开关开启/默认地址/背景图（新装日志 `rows=82`，`/api/background-image` 38,939 B），API Key 空态为加号；测后 `.6` 完整恢复 v1.1.557 基线并还原 `/usr/libexec/package-manager-call` 原文件，`.5` 保持 v0.1.526。边界：开关仍可切换（与 526 一致），默认开启；用户主动清空后 Repair 不回填。

## 内核版本探测失败缓存修复（追加）

- 问题：`cachedVersion`（`internal/singbox/version.go`）把失败（含 context 取消/升级瞬时无法执行导致的 `ok:false,raw:""`）按 binary size+mtime 永久缓存，面板不重启就一直显示“内核版本未知/不可用”，即使二进制已可执行。修复为只缓存成功（`v.OK`）结果，失败不落缓存，后续请求重试成功；成功仍按 size+mtime 命中避免重复起进程。新增取消 context 与瞬时失败重试 Linux 单测；`.6` 验证重启前接口 `ok:false`、重启后 `ok:true`，详见 `backend/STATUS.md` 2026-12-28 内核版本段与 `backend/docs/RECONCILE-526-KERNEL-VERSION-CACHE-STATIC.md`。

## 更新检查/升级网络链路（2026-12-28，追加）

- 上游 526 对照：`scripts/update.sh`（upstream/main 与 v0.1.526 应用包同 sha256 `584840b2…`）明文使用 `OPENBOX_FETCH_PROXY=127.0.0.1:7891` 与 `BUILTIN_MIRRORS`（ghfast/gh-proxy/gh.llkk），依次尝试直连/镜像；526 应用包内 LuCI `main.js` 与本仓库仅差 `REPO` 一处。
- 修复：backend `internal/update/{check,fetch,job}.go` 按 526 面板策略改为本机 7891 代理感知、内置镜像（gh-proxy 优先）、releases/latest 302 + 镜像 API + atom 兜底、下载来源回退与 32KB/s 低速换源、open 重试 3 次；`scripts/update.sh` 所有来源在有代理时先走 7891 重试 6 次（镜像顺序 gh-proxy 优先）、探测连接超时 3s、获取脚本阶段 status 用 `probing`；Go 单来源 6 秒上限；`openwrt/bin/open-box` 的 `fetch`/`_ob_head_tag` 同样代理重试；发布工作流新增 `release-notes.md` 资产供说明兜底。
- 验证与边界：见 `backend/docs/RECONCILE-526-UPDATE-NETWORK-STATIC.md`（本地单测、`.6` 检查/后端更新/LuCI 更新/LuCI CLI 检查、v1.1.563 基线恢复）；未改例外 F/H 与安装事务语义，未改 `.5`。

## 更新检查/升级网络链路追加（v1.1.565/v1.1.566/v1.1.567 预备）
- `openwrt/bin/open-box check`：有本机代理时按 gh-proxy → ghfast → gh.llkk → 直连顺序，优先用镜像 GitHub API 返回 `tag_name`，缺失时回退 `releases/latest` 302 与 `releases.atom`；拿到不小于当前版本的明确最新号立即返回，不再串行校验各源 `update.sh.sha256`。`fetch` 对 curl rc=22（HTTP 4xx，如缺 `components.json` 404）不再重试。
- `scripts/update.sh`：`fetch_to_file_probe` 遇 rc=22 立即返回（组件清单 404 不再按重试次数白探多轮）。
- 上述 CLI/脚本改动已在 main `fc76bd24`，本地单测与 `.6` 临时部署验证通过；v1.1.567 Release 待触发。

## update.sh 回归上游 526 明文（2026-12-28 修正）
- `scripts/update.sh` 改为 upstream/main v0.1.526 整份脚本；仅保留 `REPO`/安装 URL、根 `geodata/` 组件适配、`components.json` 缺失时的 `TRUSTED_DIRECT_BROKEN=0` 复位。本轮自行添加的 `OPENBOX_FETCH_TRIES` 重试、镜像顺序、超时、`probing` 改写均已删除。

## 订阅拉取自动回退与删除确认（2026-12-28，对齐 526）
- 526 `configapi.fetchOneURL` 在 Go HTTP 直连传输失败且地址非内网/本机时用本机面板代理 `http://127.0.0.1:7891` 重试，仍失败再用系统 curl 回退（`curlFetch`/`curlChildEnv`/`curlFetchText` 等）。main 原默认 Fetcher 只有一次 Go HTTP 直连。
- 对齐：`subs.New` 默认 Fetcher 增加 `localPanelProxyURL` 探测与 Go HTTP 经 7891 重试；仍失败用系统 curl（URL/UA 经 stdin `--config -`，避免进程参数泄露），返回与 Go 路径一致的 `FetchError`/用量；`sub.DescribeHTTPStatus` 导出共用。显式 `proxyOutbound` 的请求不改变出口。`SubscriptionsPage.vue` 删除确认弹窗按钮移入 `#footer` 与 526 一致（弹窗标题/文案原先已存在）。
- 验证：见 STATUS 2026-12-28 段；`.6` 真机预览/刷新在首个连接 RST 后回退成功，删除弹窗实测存在；测后恢复 v1.1.563 基线。

## 订阅删除耗时与添加订阅忙碌底栏（2026-12-28，对齐 526）
- 删除订阅：526 前端/后端均同步等待热更新（`handleSubscriptionDelete` → `runApplyNow`），但 `PrepareMihomoRuleProviders` 用源 `.srs` 内容 sha256 + `boundedLRU` 缓存已转换的 Mihomo provider；main 修复前每次热更新都对全部规则集重新 decompile + convert-ruleset（`.6` 实测 `Converter.Convert` 约 8.36s，整次删除约 9.8s）。main 在 `mihomo.Converter` 增加同口径源指纹缓存并校验目标文件存在，删除耗时降到约 1.4s（UI 端到端约 1.7s）。
- 添加订阅底栏：526 的进度 helper 仅在总条目数 > 1 时给确定百分比（`oeProbeForEagerK22 > 1`）；单条时 `percent=null`，只显示 `loading loading-spinner loading-xs text-primary shrink-0` +「正在热更新到内核…」。main `subscriptionProgressPercent` 修复前对单条也返回 88/92/96/98，导致多出绿色确定进度条；改为 `total <= 1` 返回 `null` 后与 526 截图一致（保存按钮 spinner 类名两边一致）。
- 验证与恢复：见 `backend/docs/RECONCILE-526-SUBSCRIPTION-DELETE-PROGRESS-STATIC.md` 与 STATUS 2026-12-28 段；未改例外 F。

## 订阅节点卡片悬停/选中底色（2026-12-29，对齐 526）
- 526/462：`:root --app-interactive-hover:#f1ead6`，暗色主题列表（含 forest、不含 emerald）才覆盖 `#264b3d`；订阅管理页节点卡片高亮为 `:hover` 使用该变量，实测 526 hover `rgb(241,234,214)`、深色文字。main 修复前把 emerald 也套成 `#264b3d`（`.6` 实测 hover `rgb(38,75,61)` 深底深字），且残留 337 时代的 `.proxy-node-card-active` 强制实心底色旧规则。
- 对齐：`panel/src/assets/main.css` 仅让 `[data-theme='forest']` 使用 `#264b3d`（emerald 保持 `#f1ead6`），并删除过时的 `.proxy-node-card-active` 强制底色规则；未改 `ProxyNodeCard.vue`。
- 验证与恢复：见 `backend/docs/RECONCILE-526-SUBSCRIPTION-CARD-HOVER-STATIC.md` 与 STATUS 2026-12-29 段；测后 `.6` 恢复测前 v1.1.570 dist，`.5` 未改；未改例外 F。


## 添加分组四项与故障转移动态页签（2026-12-29，对齐 526）
- 526 添加分组四项值为 `selector/urltest/failover/loadbalance`，故障转移弹窗页签栏/当前页签操作位于顶部工具栏，动态组/静态组切换在其下；故障转移 lane 支持 `mode:"dynamic"`、关键词/排除关键词/订阅范围与旧 `subscriptionId`，动态 lane 按当前节点现算（含链式代理，成环不收），单节点 single、多节点手选 selector/自动 urltest 子组 `__fo:<groupID>:<laneID>`，父 selector refs 去重+rejectTag/default；保存按非空页签校验；负载均衡默认间隔 300s、切类型保留；GET groups `types` 顺序按 526。
- 对齐：`core/internal/groups/{group,emit}.go` 增加动态 lane 规范化/生成与 300s 默认，`backend/internal/nodegroups/service.go` 排 `Types`，`panel/src/api/openbox.ts` 与 `NodeGroupsPanel.vue` 对齐工具栏/动态静态切换/关键词范围/命中预览/间隔保留与保存校验；新增 `dynamic_lanes_test.go` 与向量用例更新。
- 验证与恢复：本地 core/backend 单测、panel type-check/build 通过；`.6` 临时部署与 `.5` 逐项 UI/API/sing-box/mihomo 配置对照通过后，两机均从测前备份恢复基线（`.5` sing-box，`.6` v1.1.570 mihomo，pending=false）。既有 mihomo 基线差异 `timeout:5000`（以及例外 C 的 `business_preference:null`）非本轮引入，已在 RECONCILE 记录；未改例外 F。

- 发布与验证（v1.1.573，tag → `0aa73876…`）：Release 30 资产齐全，`.sha256`/`SHA256SUMS` 校验 OK，`update.sh`/`install.sh`/`uninstall.sh` 与 tag 树字节一致；`.6` 用 Release x64 apk 安装后 update check `current=latest=v1.1.573`，添加分组四项/顺序/默认 300 与 `.5` 526 逐项一致，动态 lane PUT→mihomo `__fo:tmp-rel573-dyn:l1`（18 代理 url-test 300s）+父 select+REJECT，还原后基线相等、`pending=false`；`.5` 未改；docs 提交 `8cba5777` 的 Backend CI run `52429882305` 全 success。

- 资源占用对齐 526（2026-12-29，`RECONCILE-526-RESOURCE-STATIC.md`）：`internal/core.WithMemo()` 纯方法结果缓存 + 同参单飞，`main` 共享一个带缓存的 core 客户端（合并启动/轮询里同参的 routingFingerprint、normalizeRouting、builtinTags、forwardPlan）；`cmd/openbox-backend/memlimit.go` 照 526 补 serve/deploy 入口自适应 GOMEMLIMIT/GOGC；`expandmemo.go` 复用未变的 DNS 转发展开；检查更新改回逐源顺序 HEAD `releases/latest`（+同源 releases.atom 兜底），去掉并发 race 与重试。

- 进程内 core + 更新检查过滤/镜像顺序（2026-12-29 续）：`core/engine` 提供 `Invoke`/`Serve`，backend 以 `replace ../core` 进程内调用（`internal/core.WithInProcess`，`main.go` 全进程一个客户端，`checkCore`/`CoreHello` 进程内 hello），一次启动 0 个 openbox-core 子进程；`internal/update` 加 526 的 `isRouterRelease`（`update.sh.sha256` 64 位 hex 校验）与「没有找到包含升级脚本的路由器正式版」，镜像顺序改为 ghfast → gh-proxy → gh.llkk；仓库仍为 timeflysoon/Open-Box。


## 2026-12-29 DNS 上游弹窗「DoH/DoT 解析 DNS」显示口径（追加，对齐 526）

- 差异：`panel/src/components/dns/DnsUpstreamCard.vue` 的本地 `needsBootstrap` 对 DoH 恒真（地址为空或 IP 也显示「DoH/DoT 解析 DNS」、校验要求并随保存带 `bootstrap`）；526 DnsPage 分块调用 `dohAddress` 的 `needsDnsBootstrap` 帮助函数，只在 DoH/DoT 的地址主机是域名（非空且非 IP）时为真。`.5` 实测：`https` 空/IP 隐藏、域名/完整 URL 显示；`tls` 空/IP 隐藏、域名/`tls://` 显示；`udp/tcp` 隐藏。
- 对齐：删除本地 `dotHostOf`/旧 `needsBootstrap`，直接复用同文件已引入的 `@/helper/dohAddress` 的 `needsDnsBootstrap(u.protocol, u.server, u.port, u.dohPath)`（与 `DnsDomainUpstreamCard` 同口径）；仅改前端该文件，后端/三语/端口链路不变。A~H 未动（指定域名 DNS 弹窗的 `customDnsAdd` 属例外 G 保持不做；例外 E 卡片保留）。
- 验证：`vue-tsc`/`vite build`（635 `.gz`）通过；新 dist 部署 `.6` 后 `.5`/`.6` 10 组协议+地址输入弹窗 DOM/输入框/select 全等，DNS 上游弹窗 4 协议 tour `diff=0`；DNS 页 6 板块逐项真机对照（sing-box/mihomo、三语）见 `backend/docs/RECONCILE-526-DNS-STATIC.md` 第 3 节；`.5` 临时状态已恢复基线，`.6` 保留新 dist。


## 2026-12-29 后端设置页签逐项对齐 526：带宽按天文案/解锁分段高亮/诊断包新增段

- 预检与逐项结果：`backend/docs/RECONCILE-526-KERNEL-STATIC.md`（18 行预检表 + 第 2 节真机对照与修复）。15 项里 #12 带宽测试、#14 解锁检测（周期分段高亮）、#18 导出诊断包 三处发现实际差异，其余（内核切换/启停/重启/自动重启/检查更新自动更新/路由器标识/直连不进内核/屏蔽 QUIC/放行端口黑名单白名单/IPv6/TUN 高级设置/评分权重/分析数据保留时长/时区/导出与导入）按 462 明文与 526 真机逐卡对齐；三语 `zh-CN/zh-TW/en-US`、sing-box/mihomo 两内核整页文本与控件一致（仅版本号、例外 A `使用教程`、例外 C `业务优选`、设备动态值与 .5 `updates.openbox.days=5` 不在下拉选项的既有档案态不同）。
- 带宽测试：526 `BandwidthSettingsCard` 在 `unit==='days'` 显示 `bandwidthDailyWithRetry({count,days,scheduledSize,retries:2,maxTimes:3,maxSize})`（`scheduledSize=nodes*maxMB/1e3`，`maxSize=nodes*maxMB*3/1e3`，`days=max(1,round(period||1))`），且 `todayDownloadedBytes>0` 句尾追加 `bandwidthTodayUsed({used})`（`pretty-bytes binary:false`）。main 原只显示 `bandwidthDaily`、无今日已测，`OpenboxBandwidthStatus` 类型也缺三字段。已改 `panel/src/components/kernel/BandwidthSettingsCard.vue`、`panel/src/api/openbox.ts`；后端三字段 524 已在。真机临时按天档案两侧文案逐字相同，注入 `todayDownloadedBytes=1536000` 两侧都追加「今日已测下载 1.54 MB。」；测后档案恢复原样。
- 解锁检测：#14 526 的检测周期 tablist 带 `v-segmented="{content:false}"`，main 缺该指令（文本只出现一遍、无滑动高亮复制层）；`UnlockScheduleCard.vue` 补上后三语抓取与 `.5` 一样三档出现两遍。
- 诊断包：#18 526 相对 main 旧 `CollectUpstream` 新增 `apiKeys`、`goRuntime`（7 个 runtime/metrics 指标 + gomaxprocs）、`taskMetrics`（9 个后台任务，例外 C 的 business_pref.poll 不补）、`logs.kernelCrash`、`measurements.bandwidth` 的 `degraded/maxDailyBytesWithRetries/todayDownloadedBytes/todayAttemptCount`、`measurements.unlock`、`settings.autoRestart/unlockSchedule`、`kernel.status` 去尾换行、`measurements.nodeQuality` 节点的 `freshMs/lastProbeOK/sampleAgeMs`；`wanExits` 属例外 H 不补。已加 `internal/taskmetrics` 并接入对应后台循环，新增 `diagnostics/runtime_metrics.go`、扩充 `diagnostics/upstream.go` 与 `main.go` 注入，`nodequality` 恢复三项字段；`.6` 新二进制对照 `.5`：上述结构与键一致（仅 H/C、main 档案未显式写入的可选默认子键、设备各自生成的内核配置内容不同）。
- 验证：见 STATUS 2026-12-29 后端设置段；本地 backend 相关包测试/vet/build、panel type-check/build、i18n 校验通过；`.6` 部署新 backend+dist，两机最终 sing-box 运行、`pendingRestart=false`，`.5` 临时修改已恢复。


## 526 「客户端」页签前端对齐（2026-12-29，追加）

- 前端按 526 补齐客户端页签结构/交互：地区/节点/本地/内容过滤卡片类名、标题行、按钮与无障碍标签；节点码图标与协议标签；本地分流直连 DNS 开关改可点整行文字（仍 PUT `clientSystemDns`）。
- 地区组编辑弹窗补 `mobile-fullscreen`、三页签按 526 懒挂载并保留已访问页草稿、规则行补 `data-rule-format` 格式化按钮与 ipaddr 校验、TagInput/GeoRuleValue/DNS 表单布局；内容过滤规则集行与按钮属性；确认弹窗默认 `max-w-lg` 与 `whitespace-pre-wrap`。
- 仅改前端 `panel/src/components/clientapp/*`、`components/common/ConfirmDialog.vue`、`components/routing/GeoRuleValue.vue`、`helper/shareLink.ts`；后端无差异未改。`.6` 真机对照 `.5`（三语、sing-box/mihomo、390px、规则格式化、DNS 开关、弹窗与接口）通过，详见 `backend/docs/RECONCILE-526-CLIENT-STATIC.md` 第 2 节。

## 2026-12-29 设置页五组弹窗对齐 526（追加）

- 预检与结果：`backend/docs/RECONCILE-526-DIALOGS5-STATIC.md`（10 行预检表 + 第 2 节真机记录）。5 组弹窗（添加/修改分组、添加目标分流、修改前置自定义分流、添加终端规则、添加链式代理、添加服务器）后端校验/接口无差异；修复前端 4 个文件：`NodeGroupsPanel.vue` 可接受状态码改 TagInput、故障转移节点评分开关按自动多节点页签置灰并清 `bandwidth:false`、补无障碍标签；`RoutingPoliciesCard.vue` 备注上限 40→60、TagInput label、格式化按钮常显置灰、自定义页签 aria-label、解锁模式 `v-segmented`；`ChainProxyManager.vue` 移除名称 `maxlength=64`；终端/链式代理展开的自定义 DNS 面板补标题（仍单条，不加「添加 DNS」，遵守例外 G）。
- 验证：`.6` 部署新 dist，与 `.5` 对照 zh-CN 24 步交互、三语快照、sing-box/mihomo 双内核一致（仅例外 C/G 与动态值）；`.6` 临时 `routing.custom`/groups 已还原；本地 type-check/build/verify-i18n 通过，Backend CI run `52533568844` 全 success。

## 2026-12-30 订阅管理与解锁小卡片对齐 526（追加）

- 预检与结果：新增 `backend/docs/RECONCILE-526-SUBSCRIPTIONS-STATIC.md`。订阅管理：添加/修改订阅弹窗节点 DNS 顺序、底栏保存/登录/预览进度与预览可保存对齐 526（例外 G 不补添加 DNS）；分享弹窗与刷新订阅提示无差异；预览测速补 `testUrl`（合法覆盖、非法回落）、`occurrences`（等长数组、正数 floor、其余按同名次序回退）、按 `originalTag` 映射、同名出站唯一内部 tag、`not-found`+`not found`，前端按原名+序号保存并带设置测速地址/超时。
- 解锁小卡片：`NodeUnlockPanel.vue` 按 526 改三列网格/地区列/状态列/分组/分隔/检测时间/untested/骨架/空态刷新/缓存与保留旧结论；后端 `nodeunlock` 无缓存非刷新立即回 12 项 `untested` 占位（0.0s，不探测不落库），手动刷新才探测，item 带 `at`、顶层显式 `cached`。
- 验证：`.6` 部署新 backend+dist，`.5`/`.6` API 与三语（zh-CN/zh-TW/en-US）双内核（sing-box/mihomo）DOM 快照一致；`.6` 基线恢复（profile/groups/panelSettings 逐字段相等），两机最终 sing-box running、pending=false。本地全量 backend 测试（除平台相关包）、vet、panel type-check/build、verify-i18n 通过；`4188d28d`（测试修正 `de39df15`）的 Backend CI run `52567331751` 全 success。

## 2026-12-30 连接 → 路由快捷站点与快速切换对齐 526（追加）

- 预检与结果：新增 `backend/docs/RECONCILE-526-ROUTE-SITES-STATIC.md`（9 行预检表 + 改动 + 真机证据）。前端 `RouteComparison.vue` watcher 取消防抖/旧响应并按 target/port/mode/method 快照校验，模式切换保留旧数据，三语 `aria-description`/`aria-label`/`v-tip` 对齐；`api/openbox.ts`、`penetration.go`、`dnsdiag.go` 补规则查询端口参数。后端终测 `connected` 事件并行取证、去掉响应体读取与固定等待、`lookupKernel` 提前命中/旁路早退、vterm 复用租约缓存、sing-box 配置摘要缓存；真机 `.5/.6` 快速轮点请求数与耗时、三语/双内核 DOM、内存占用均通过，详见文档。

## 2026-12-30 连接与日志页签控件对齐 526（追加）

- 预检与结果：新增 `backend/docs/RECONCILE-526-CONNECTIONS-LOGS-STATIC.md`（15 行预检表 + 改动 + 真机证据）。连接与日志清单其余项与 526 一致；修复 `store/logs.ts` 清空日志（取消耗时批次、清缓冲、序号归 1）、`initLogs` 取消旧节流/重置、Classical provider 提示过滤（不入库不占序号）；`LogsCtrl.tsx` 清空改用 `clearLogs`、卸载取消搜索防抖。
- 验证：`.5/.6` × sing-box/mihomo × 三语 12 组真机对照通过（排序/隐藏/暂停/删除、日志级别 8/5 项、设置/布局/接收等级、下载、暂停冻结/恢复、清空后序号 1）；本地 type-check/build/verify-i18n 通过；两机恢复 sing-box running、pending=false，`.6` dist 基线清理。

## 2026-12-30 代理页签（策略/节点/订阅）控件对齐 526（追加）

- 预检与结果：新增 `backend/docs/RECONCILE-526-PROXY-CONTROLS-STATIC.md`（13 行预检表 + 改动 + 真机证据）。节点端口（例外 E）、策略设置、展开/折叠、测速、订阅刷新逐项核对；修复订阅刷新 `force:true`、折叠按钮订阅空态 `disabled`、节点端口移到刷新图标前、`PolicyDisplayOrder` 通知 key。
- 验证：`.5/.6` × sing-box/mihomo × 三语 12 组 + 空态 4 组通过；本地 type-check/build/verify-i18n 通过；两机 sing-box running、pending=false，存储与基线一致。

## 2026-12-30 概览页五项对齐 526（追加）

- 预检与结果：新增 `backend/docs/RECONCILE-526-OVERVIEW-STATIC.md`。硬件负载与网络状态静态/真机（三语、双内核）一致；流量洞察对齐 526：三页签前 10 条＋其它折叠、行 key 前缀、月容器内容轻推、钻取按维度缓存/过期响应丢弃；节点评分共享强刷改为并发且只采纳最后响应（`loadNodeScores(true)`）。月视图后端对齐 526：整月每个自然日（无数据/未来补零），`avgDays` 截至今天当月天数（过去整月/未来 0），日均两位小数浮点。
- 验证：`.6` 部署新 dist+backend，`.5/.6` × sing-box/mihomo × 三语 12 组、真实/模拟流量明细、月视图边界、评分展开与强刷均通过；两机恢复 sing-box、zh-CN、存储基线。本地 type-check/build/verify-i18n、Go 定向测试/vet 通过。

## 2026-12-31～2027-01-01 v0.1.530 增量实测结论（追加）

- `/api/openbox/profile`：`routingRevision` 在 GET/PUT 响应**顶层**（不在 `profile` 内），是对 `routing` JSON 做完整 64 位 SHA-256 hex；`routing.expectedRevision` 过期回 409 `{"code":"ROUTING_CONFLICT","error":"分流规则已在其他窗口更改，请刷新后重试"}`，且 `expectedRevision` 不落盘。前端把顶层 `routingRevision` 抄进 `profile.routingRevision` 再回传。
- `profile.clientFakeIpRange`：`.6` 实测允许 `10.1.0.0/16`、`100.64.0.0/16`、`172.16.0.0/16`、`192.168.0.0/16`、`192.0.2.0/24`；仅 `0.0.0.0/8`、`127.0.0.0/8`、`169.254.0.0/16`、`198.19.0.0/16`、`224.0.0.0/4`、`240.0.0.0/4` 被报「保留或内部网段」，与路由器 FakeIP 网段重叠单独报冲突，掩码仅 `/15`～`/24`。保存时 trim 并归一化为网络地址，空白清空回退默认 `198.19.0.0/16`。
- `servers[].shareToClient`：只有明确 `false` 不出客户端码/配对；非布尔回 `servers[].shareToClient must be a boolean`（`.5`/`.6` 一致）。
- 已配对设备：`PATCH /api/openbox/client-config/devices/{id}` 与 `client-app/share-devices/{id}` 的 404 均为 `{"error":"device not found"}`；PATCH 成功回 `{"device":{...}}`；设备字段 `clientId/reportedName/deviceModel/platform/appVersion` 只在 App 上报/落库后出现（omitempty），老设备字段集与 `.6` 相同。


- **v0.1.530 新协议实测（2027-01-01）**：Clash 解析侧 naive/sudoku/mieru 字段与错误文案、VLESS xhttp 白名单/嵌套 download-settings/自动 skip-cert-verify、`headers.Host` 不参与缺省 SNI；分享侧 `naive+https`、`mierus` 与 `vless extra` camelCase 映射、Sudoku 拒绝文案；订阅分享 `format=clash` 对 mieru 仅 `port-range` 不输出 `port`、xhttp `network:xhttp` + `xhttp-opts`。本机探针与 `.6` 真机逐项对照，`.5` 更新后 preview/node-share 与 `.6`（除 previewToken）一致；详见 `backend/STATUS.md` 2027-01-01 条目与 `reports/newproto-530-device.json`。
