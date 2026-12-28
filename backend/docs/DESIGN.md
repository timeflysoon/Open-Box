# 后端设计

## 1. 目标与非目标
**目标**:实现 `docs/ENDPOINTS.md` 列出的全部接口,让 `panel/` 前端在真实路由器上完整可用;单个静态二进制,能在 OpenWrt(arm64/amd64)和 Debian 上运行,内存占用小。
**非目标**:激活码、会员、授权相关的一切;把上游闭源程序当运行时依赖。**对齐目标**:在无激活的前提下,接口行为、默认值、校验与封包外形尽量对齐上游同版本(参考方式见 HANDOFF 第五、六节);前端是规格,实现自写。

## 2. 已定的决定(接手者不用再问)
| # | 决定 | 理由 |
|---|---|---|
| D1 | 语言:**Go**,`backend/go.mod` 现为 `go 1.25.4`(`core/go.mod` 是 1.25.12;两处各自以自己 go.mod 为准,升级时同时改 go.mod 与 CI 里固定的版本),`CGO_ENABLED=0` 静态编译 | 与 `core/` 同语言;路由器上不需要 Node 运行时;单文件易部署 |
| D2 | 模块:`backend/` 自带 `go.mod`,模块名 `github.com/timeflysoon/Open-Box/backend` | 与 `core/` 分开发布 |
| D3 | 接口契约 = `docs/ENDPOINTS.md` + `panel/src/api/*.ts` 里的 TypeScript 类型;JSON,同源,不开 CORS | 前端就是规格 |
| D4 | 与 `openbox-core` 的集成:**第一阶段用子进程**,走 `core/README.md` 描述的 stdin/stdout JSON 协议(`protocol:1`,20 个方法 + `hello`,其中 4 个是 Mihomo 方法,见 `core/README.md`) | `core/` 的金标准测试保持有效、零改动;`core/internal` 不能被别的模块直接 import |
| D5 | 不校验 `hello` 返回的 `buildID`(那是为上游 Node 服务端写死的期望值);只要求 `implementation:"go-native"`、`protocol:1` | 自己的后端自己的核心 |
| D6 | 持久化:**JSON 文件 + 原子写**(写临时文件 → fsync → rename),进程内用互斥锁串行化同一文件的读改写。流量 / 延迟历史等时序数据到 M5 再决定是否引入嵌入式数据库(优先纯 Go、无 CGO) | 路由器上依赖越少越好;配置数据量小 |
| D7 | 认证:首次设置密码(`/api/auth/setup`)→ 登录得到会话 Cookie(`HttpOnly`、`SameSite=Strict`);密码存哈希;登录失败做限速。**实现(M0)**:哈希用标准库 `crypto/pbkdf2`(PBKDF2-HMAC-SHA256,60 万次,哈希串带算法名和迭代次数,可平滑升级),不用 scrypt / argon2id;会话是无状态签名 Cookie(30 天),改密换密钥使其它会话失效 | 面板在局域网,但仍要防暴力破解。沙盒拉不到 `golang.org/x/crypto`,无法验证带依赖的 `go.sum`;PBKDF2 零依赖,也比 scrypt / argon2id 省内存,适合路由器。以后要换算法,新增一种哈希前缀即可,不影响旧密码 |
| D8 | 前端静态文件由后端提供(`panel/dist`,目录可配置);`/api` 以外的路径回落到 `index.html` | 与前端开发代理一致 |
| D9 | 激活相关接口(`/api/openbox/activation*`)只返回固定的「无需激活」状态,不保存任何东西 | 后端没有授权概念;前端残留调用不能报错 |
| D10 | 只依赖标准库和少量成熟的第三方库(例如 `golang.org/x/crypto`);每引入一个依赖要在提交说明里写理由 | 体积和供应链风险 |

## 3. 运行环境与路径
- 目标系统:OpenWrt(procd)、Debian(systemd);仓库里的 `openwrt/`、`debian/`、`docker/` 是上游留下的安装与镜像脚本,**目前不是本后端的规格**;它们不在 `sync-main.sh` 的 KEEP 里,每次同步都被上游覆盖,自写的服务脚本、安装脚本不能放在那里(放法见 `docs/M6.md`)。双内核的服务脚本上游已经支持(见第 9.6 节),main 没有另做 overlay。
- 所有路径集中在 `internal/system/paths.go`(数据目录、配置目录、sing-box 可执行文件、`openbox-core`、前端 `dist`),全部可用命令行参数或环境变量覆盖;默认值先取通用位置,**M6 打包时**再与安装脚本对齐。
- 配置文件、数据文件的权限:仅 root 可读写(含密码哈希、订阅地址、订阅账号)。

## 4. 变更安全(最重要)
路由器是用户的网关,弄断了就要重新刷机或接线排查。因此:
1. **先校验再应用**:生成 sing-box 配置后先写到临时文件,执行 `sing-box check -c <file>`,通过才替换正式配置。
2. **可回滚的应用**:替换前保留上一份配置;重启 sing-box 后做健康检查(进程在、监听端口通、控制接口响应);失败自动回滚并重启旧配置,接口返回明确错误。
3. **DNS 接管 / 防火墙规则 / 路由**:每一项操作都要有对应的撤销函数;进程收到退出信号、或应用失败时执行撤销;启动时先检测并清理上次异常退出遗留的规则。
4. **不确定就不动**:无法确认当前系统状态(例如读不到防火墙规则)时,返回错误,不要「猜一个」去改。
5. 所有会改系统的代码放在 `internal/system/`,通过接口抽象,单元测试用假实现;**真机验证一律用隔离安装根 + 独立端口 + 独立服务名**(`/tmp/<名字>/root`),不碰 `/opt/open-box`;结果与备份位置记在 `STATUS.md`。

## 5. 分阶段计划
(已删除)M0~M6 全部完成;各阶段的范围与做法见 `git log -- backend`,当前状态与待办见 `STATUS.md`。

## 6. 工程约定
- 每个接口分组一个包:`internal/api/<分组>`,导出 `Register(mux, deps)`;处理函数只做参数解析、校验、调用服务层、写响应。业务逻辑放服务层,系统副作用放 `internal/system`。
- 响应格式、错误格式以前端 `requestJson` 的预期为准:成功返回 JSON;失败返回非 2xx,并带 `{ "error": "<给人看的中文信息>" }`(前端的 `extractErrorMessage` 会读)。写新接口前先读 `panel/src/api/openbox.ts` 对应函数。
  例外是 `/api/auth/*`:机器码放在 `code` 或 `error` 字段,详见 `docs/ENDPOINTS.md` 的「鉴权与错误码约定」。公共小工具在 `internal/httpx`(`Error` / `CodeError` / `ErrorCode` / `Methods` / `DecodeJSON`)。
- 测试:表驱动单元测试;处理函数用 `httptest`;需要 sing-box 的测试在没有可执行文件时 `t.Skip`,云端 Actions 里装好后跑。
- 日志:标准库 `log/slog`,默认 info;不要在日志里打印密码、订阅 URL 里的 token。
- 并发:对同一个数据文件的写入必须经过 `store` 的锁;长耗时操作(拉订阅、测速)用 `context` 带超时,可被取消。
- 内存:避免一次性把大文件读进内存(规则集、订阅内容);所有外部输入设上限。

## 7. 来源与合规
- 允许参考:`panel/src`、`core/`(含 `core/README.md` 描述的基线说明)、sing-box 官方文档、OpenWrt / Debian 文档、各协议规范。
- 禁止:把上游闭源源码或 native 二进制搬进 backend 当依赖;实现任何授权 / 激活 / 校验绕过。允许只读参考 catch-up-upstream 与随包默认以对齐行为(见 HANDOFF 第五、六节)。
- v0.1.318 快照(tag `engine-snapshot`)等历史材料:可作只读行为/格式参考;禁止整文件复制进 backend 当运行时组件。
- 前端里有几处是按上游新版的编译产物对齐出来的(订阅「登录」来源、教程视频等)。它们对应的接口 `subscriptions/login`、`tutorial-videos` 在后端按下面的默认处理,不要为它们去研究上游行为。

## 8. 已按默认处理的事项(原「待维护者确认」;接手者直接按默认做,不用停下来问)
| 事项 | 默认做法 |
|---|---|
| 订阅「登录」来源(`/api/openbox/subscriptions/login`) | 已实装(对齐上游 v0.1.462 的 Node 明文实现 + v0.1.500 前端契约):站点探测 → Xboard / V2Board 登录 → 账号接口取 `subscribe_url` → 返回预览 + `loginId` + 账号信息;密码 AES-256-GCM 加密存进本机会话,定期更新用它自动重登。细节见 `internal/subs/login.go` 文首 |
| 教程视频(`tutorial-videos`) | 返回 `{ "videos": [], "updatedAt": 0, "staleAfterMs": 86400000 }` |
| 激活接口 | 固定的「无需激活」状态(D9) |
| 默认监听地址与端口 | `0.0.0.0:3036`(与现有联调用的端口一致),可由参数覆盖 |
| v0.1.318 快照的许可 | 不可用,见第 7 节 |
| 版本号 | 过渡期 `v0.1.<上游号>-main.<n>` |
| 默认分流(`defaults/routing`) | 上游 `panel/server/defaults/profile-defaults.json` 原样(go:embed):12 个站点集(Speed / AI / Youtube / TikTok / Netflix / Github / Google / Microsoft / Apple / Games / 国外 / 国内)+ 前置自定义分流 + 兜底「其他」(icon `globe:generic`,默认直连)。策略里的 `default` 是种子原值占位符 `proxy` / `direct`,由 core 的 `effectiveOutbound` 解析,不存组名。规则集名在随包规则库里没有时会被 core 过滤 |
| 默认节点组(`defaults/groups`) | 内置直连 + `all-auto`「所有-自动」(urltest,300s,容差 100,idle 12h)+ `all-manual`「所有-手动」(selector)+ 内置拒绝,由 core `normalizeGroups` 补全字段;只在首次读取(存盘里还没有 `openbox/groups`)时落盘,老用户配置不动 |
| DNS 重写默认项(`dnsRewriteDefaults`) | 对齐上游 v0.1.511:全新档案 `dns.rewrite` 默认 `{initialized:1,rules:[两条]}`( `*.googleapis.cn → *.googleapis.com`、`*.google.cn → *.google.com`,id `default-services-googleapis-cn` / `default-developers-google-cn`);`GET /profile/defaults` 的 `dnsRewriteDefaults` 返回这两条;用户可显式改 `initialized`/`rules`/`enabled` 覆盖 |
| 客户端 App 的默认地区分流(`client-app/info` 的 `defaultShareRegions`,「恢复默认」= 存空数组) | 与上游 v0.1.511 `client-app/info` 一致(内嵌 `share-regions-default.json`,version 2):三组「中国大陆」(id `cn`,`CN`,默认组,catchAll `proxy`;geosite/geoip `cn`、domainSuffix `cn`/`hk` 直连,browserleaks/browserleaks.org/net、googleapis.cn、google.cn 回代理;DNS 直连 `wan` UDP 53、代理 TCP `1.1.1.1`)、「香港澳门」(id `hkmo`,`HK`/`MO`,catchAll `direct`;geosite `category-ai-!cn`/`bytedance-ai-!cn`、domainSuffix `muse.ai` 回代理;DNS 两侧 `wan`)、「其他地区」(id `other`,`CN`/`HK`/`MO` 且 `regionMatch: outside`,catchAll `direct`;geosite/geoip `cn` 回代理;DNS 两侧 `wan`)。「恢复默认」= 存空数组、响应仍回这三组;用户可随时改。DNS 校验对齐 511:UDP/TCP/DoT(`tls://` 规整为 host+`tls`+port)、`bootstrap` 对象、extras ≤ 3、主上游系统 DNS `wan`、CN 组代理侧 raw `wan` 报错 |
| 档案默认值 | `region` 默认 `cn`;DNS 上游按前端 `regionDefaultsPatch`;`testUrl` 用 HTTP 的 gstatic `generate_204`,`directTestUrl` 用 HTTP 的华为 connectivitycheck `generate_204`(与上游一致,协议就是 http,不要改成 https);流量保留 3 个月 |
| DNS 查询日志位置(`-dns-query-log`) | 默认 `/var/run/openbox-dnsmasq.log`(内存盘,不写闪存 / SD 卡),DNS 接管时让 dnsmasq 写到这里;`off` = 不开不读;用户自己设了日志去向就不覆盖 |
| 热切换开关状态(`flipFlags`) | core 在 `configDetailed` 的返回里多带 `flipFlags`(`{tag: bool}`),不新增方法;core 的金标准只手写期望值或用自己的测试向量,不用官方二进制 / 压缩 bundle 重新生成;后端不改 core,core 做完后在 `WriteLocalSets` 写 `obflip-*` 的初始状态,运行中热切换留到真机阶段 |
| core 现有金标准 | 保留只读,不再重新生成,逐步换成自己写的测试向量(core/HANDOFF 第四节 2) |
| 内容过滤的三份默认规则(`content-filter*`) | 对齐上游 v0.1.511 随包默认:内嵌 `defaults.json` 的三份 set「YouTube」(id `7f19db176d8f1d7b`, surge)、「今日头条」(id `45aa5bb3e0b99a27`, surge)、「知乎」(id `5b7bc32fef9c65ac`, surge),默认全部启用;以后只改数据;「恢复默认」= 三份回到随包内容与启用状态、补回被删的、保留用户自加;新建 set id 为 16 位小写 hex(8 字节随机,无 `cf` 前缀) |
| 内容过滤列表的 `sha256` / `size` | 对启用集合按库内存储顺序合并出的 `Document` JSON(`version,hostnames,rules,scripts`,Go `json.Marshal` 默认 HTML 转义/`\\u003c` 等)算 sha256 与字节数;默认三份为 `3efc2cd37efe29273bc80174e7b8d5abd00c46a17bd7329e945644e71caf172e` / 227615;不按 id 重排(重排会改 hostnames/rules 顺序与 sha),增删改时重建;每个集合的规则文本单独存文件 |
| 内容过滤五种格式的计数与 `arguments` | 按段落逐行计数:`ruleCount` 规则行、`scriptCount` 脚本或带脚本的重写、`skipped` 认不出的行(不报错);Save/Preview 要求至少一条规则且至少一个 MITM 域名,否则报 `没有可运行的规则或 MITM 域名，请检查格式与规则内容`;`arguments` 只保留 `#!arguments` 声明的参数,缺省用声明默认值填充、未声明参数丢弃;脚本抓取失败直接 400 `filter parse failed at line 0: <reason>`;先做 surge / loon / shadowrocket,再 quantumultx 和 stash;抓取复用 `rulelist.Fetch`(http(s),8 MiB) |
| 配对码封包(`client-config/file`、shared servers 与 token 同步) | 导出文件:`format=open-box-client-sealed` / `version=1` / `router{id,name}` / `kdf:{alg:pbkdf2-sha256,iterations:200000,salt}` / `data=base64url(iv\|\|ct\|\|tag)`,AES-256-GCM 无 AAD,导入码 `openbox://import?v=1&r=&n=&lan=&port=[&pub=]&t=&k=`(旧版,面板二维码仍用 v2);共享服务器每条 `pairCode` 4 位 `A-Z0-9` + `gen` 16 位小写 hex,PBKDF2 salt `openbox-share:<routerId>:<sid>` 封链接;`POST /client/v1/:id/pair` 校验 `nonce==gen` 与 `HMAC-SHA256(key,"openbox-pair-v1:<gen>")`,成功返回 AES 封的 `{gen,link}`;连接变更仅轮换 gen;token 配置明文在开关打开时由设备 key 用 AES-256-GCM 封 `{v,iv,data}`。同步开关关着回 403(disables pairing/unpaired),按 IP 限速;**与上游 App 互通** |
| 订阅分享的对外链接 `/sub/<token>` | 按 User-Agent 或 `?format=` 选格式,默认 base64 分享链接,先做 base64 + `singbox`、后做 `clash`;路由在 `/api/` 鉴权之外;存 token 的 SHA-256、先哈希再查表;失败一律同样的 404,按 IP 对失败限速、超限 429;内容按「分享 id + 节点池版本 + 订阅更新时间」缓存,`ETag` / 304,最多并发生成 2 份;`no-store`,带 `subscription-userinfo`,日志不打 token |
| 带宽择优(3414adff) | 整体回退(`git revert`,不改写历史),按前端 `BandwidthSettingsCard` 和 sing-box 公开文档重写;core 层 e5f8d5ab 保留。重写已完成,`GET /api/openbox/bandwidth` 已恢复 |
| `route-test` 的 `dns.stale` / `debug`、`penetration` 的 `firstLayer` / `preMatch` | 不做:前端没规定含义,或依据的是上游部署产物。`route-test` 的 `context` 留到 `terminal-test` 做探测时一起做 |
| Docker 平台 | 运行时代码 `docker/` 随上游 526 同步(保留 main 仓库地址与 520 entrypoint 口径);发版另由 `release-backend.yml` 的 `docker-image` job 构建并发布 x64/arm64 离线镜像包(见第 49 节) |
| M6 发布包 | 已完成:打包在 `backend/packaging/`,安装 / 卸载 / 升级脚本在仓库根 `scripts/`,发布走 `release-backend.yml`(手动触发、默认建草稿)。发布签名 v1 不做(只做 SHA256 加 HTTPS),需要签名时生成密钥并放进 Actions secrets |

## 9. 双内核(sing-box / Mihomo)与内核切换

上游 v0.1.477 起面板可以在两个内核之间切换(`panel/src/components/kernel/RouterKernelSwitch.vue`)。main 按「无脑对齐上游」的原则做完整套,已全部完成(进度与待办见 `STATUS.md`)。

### 9.1 路径与选择
- 选择文件 `<root>/etc/router-kernel`,内容 `sing-box` / `mihomo`,没有或认不出 = sing-box。
- Mihomo 的可执行文件在 `<root>/bin/mihomo`,配置在 `<root>/etc/mihomo.yaml`,`-d` 目录 `<root>/data/mihomo`;入口旁路规则 `<root>/etc/mihomo-entry-bypass.nft`(存在时服务脚本导出 `OPENBOX_MIHOMO_ENTRY_BYPASS=1`);dnsmasq 模式的判断看 `etc/mihomo-dnsmasq`;装配用的输入指纹(64 位小写 hex,算法同 511 `kernel.MihomoInputsFingerprint`)在 `etc/mihomo.inputs`。
- `GET /api/openbox/kernel/version` 回 `{kernel, version, raw, ok, mihomoAvailable}`:`mihomoAvailable` 只看 `bin/mihomo` 在不在,Mihomo 的版本取 `mihomo -v` 首行(`Mihomo Meta v1.x.y …`),`service/status` 的 `core.kernel` 同源。

### 9.2 生成分层:core 4 个方法 + 后端装配
闭源 core 只做四件事——`mihomoProxies`、`mihomoGroups`、`mihomoTargetRules`、`mihomoCompatibility`;整份 `mihomo.yaml`(mixed-port / tun / sniffer / dns 与 nameserver-policy / listeners / rule-providers / 入口 nft / `openbox-*` 补丁键)由后端装配(上游 v0.1.462 的 Node 服务端 `di` 也是这么分的)。代码在 `internal/mihomo`(装配 `buildconfig.go`、DNS 段 `dnsconfig.go`、入口旁路 `entrybypass.go` / `entrynft.go`、规则集转 provider、路由计划 `routeplan.go`),生成层的两内核共用部分在 `internal/kernelgen`。
**边界**:Mihomo 表达不了的配置整体报错,逐个列出翻不了的节点(`mihomoCompatibility`),不做「静默降级」;`openbox-*` 补丁键依赖随包的补丁版 Mihomo(`-openbox.N`),原版会忽略这些键。

### 9.3 预检(`GET /api/openbox/kernel/switch/preflight?kernel=`)
固定 8 项、固定顺序:`target` → `system` → `conflicts` → `compatibility` → `rulesets` → `config` → `firewall` → `dnsGuard`;每项四态 `passed` / `failed` / `blocked` / `notApplicable`。前面有 `failed` 时后面的项记 `blocked`(不再实际去查),`blocked` 的判定要求前置项真的过了。
带 `Accept: application/x-ndjson` 时每查完一项写一行 `{"check":{…}}`,最后 `{"done":true,"kernel"}`——`config` 项要生成一份配置,慢,逐行返回是为了面板能边查边显示。

### 9.4 切换(`POST /api/openbox/kernel/switch`)与回滚
顺序:预检全过 → 生成目标配置(失败则一个文件都没动)→ 把要改的文件读进内存做备份 → DNS 防泄露规则挂上(`dnsync.BeforeKernelStop`)→ 写目标配置 → 停旧内核 → 写 `router-kernel` → 起新内核 → 用 `service/status` 确认在跑 → DNS 对齐(`AfterKernelStart`)。
任一步失败:把备份写回磁盘、重启原来那个内核,响应 `{ok:false, code, stderr}`,一律 200(失败原因在 `ok` / `stderr` 里)。`warning` 只放「切换成功但收尾没做完」的情况,例如选中项快照没存上。
`service/core/start|restart` 由服务脚本按 `router-kernel` 自己选二进制与配置,后端不重复判断。

### 9.5 选中项与局域网口
- 选中项(哪个组此刻选哪个节点):装配时优先级是「正在运行的 Mihomo 的实时选择(`GET /proxies` 的 `now`)→ 上次切换成功后存的快照 `selections.json` → 配置默认的第一项」。切换成功后把这份选择存快照;存不上只进 `warning`。
- 入口 nft 的 `iifname`:OpenWrt 上问 netifd(`ubus call network.interface dump`)把网卡对到逻辑网络,名字以 lan 开头才算 LAN、wan / wwan 开头整个排除(`internal/system/ifacekind.go`);没有 ubus 时按私有地址判断。这一点对齐上游 `$t` / `AP`。

### 9.6 服务脚本与打包
`openwrt/bin/openbox-kernel`、`initd/openbox`、`debian/systemd/openbox.service`、`docker/bin/openbox-ctl` 都随上游同步,已经支持双内核,**main 没有另做 overlay**(如果以后要改,按 `docs/M6.md` 的放法另放。`openwrt/`、`debian/`、`docker/` 不在 `sync-main.sh` 的 KEEP 里,改了会被覆盖)。
发布包里带 `bin/mihomo`:`packaging/build-kernels.sh` 现编补丁版内核,`build-package.sh` 装进包,`release-backend.yml` 断言包里有它(没带时 `mihomoAvailable=false`,面板提示「当前安装包未包含 Mihomo」)。组件更新里的 Mihomo 版本检查是同步来的面板代码本来就有,行为与上游一致,没动。剩下的只是真机验证「装上后 `mihomoAvailable=true` 且能切过去」。

### 9.7 与上游的已知差异
选中项不 `PUT /proxies` 回内核;guest / iot 类接口仍按地址收。**双内核的预检、切换、回滚都需要真机验证**(两个方向、故意让某一步失败看回滚、NDJSON 逐项到达)。

### DNS 设置页(2026-12-21 511 对齐补充)
- 档案 `dns.domainUpstreams` 的规整/校验与配置产物:core sing-box 与 backend mihomo 都按 511 输出(`dns-domain-N` server、先精确后后缀且后缀按长度降序稳定、同 tag 相邻合并、DoT/DoH bootstrap、mihomo `openbox-domain-upstreams` / `fake-ip-filter` / `nameserver-policy` 单元素数组与 `openbox-upstream-dns`)。
- 域名过滤:过滤产物规则集与名单缓存同在 `<DataDir>/dns-filter/`,tag 用 511 的 `dns-filter-<id>-block|important|allow|allow-important` / `dns-filter-user-allow`(分片 `-2…`),设置指纹用 511 `filterKey`(`SettingsKey511`);`Apply` 另写 `<DataDir>/mihomo/filter-<key>.json`(`{names,rules,sets}`),mihomo 装配在 `dns.openbox-dns-policy.filter` 引用。过滤已开但名单产物未按当前设置应用时,配置生成(含 `/api/openbox/config/preview`)返回 511 的 500 文案。解析器按 462/511 `engine/dns-filter.mjs` 支持完整 adblock/hosts/regex 语法与 `$important`/`$dnstype`/`$denyallow`/`$dnsrewrite` 条件;分组保序去重后按 `chunkRules` 以 25000 条切分(大规则继续拆段并保留附加条件),用户 `allowDomains` 合并为单条规则集 match(泛域名 `*.x` 只匹配子域);mihomo 产物 sets 仅对 `domain`/`domain_suffix` 排序去重(与 511 一致),`domain_regex`/`query_type` 保序;matcher 按 `CheckQuery(domain,qtype)` 支持条件规则。正文按 JS `Buffer.toString('utf8')` 的 WHATWG 宽松解码(非法字节→U+FFFD)后逐行解析,不整份拒绝二进制;0 条可用规则在点名更新/更新全部时回 400 `<名单名>: 名单没有可用的 DNS 规则（不接受网页或空正文）`,并记录 `{count:0,unsupported:0,updatedAt:0,error,failedAt,failedUrl}` 状态。
- `/api/openbox/dns/upstream-test`:按 462 `api/dns-upstream-test.mjs` 写临时配置跑 `sing-box tools fetch -c`(15s 上限),`describeFetchFailure` 映射 511 文案;`directTestUrl`/IPv6 strategy/Linux `default_mark`/DoT/DoH/bootstrap 按 511 行为;代理侧经 `penetration.QueryWithOptions`(目标端口/网络)按目标分流,直连写 note、走节点用 `gen.Build`+内核实时选择取节点出站和节点 DNS 解析器。查询记录分类 `dnsqlog.Classifier(domain,qtype)` 接 `dnsfilter.ClassifyQuery`,带 `$dnstype` 条件规则参与 `blocked/list` 与统计。
- 与 511 仍存的已知限制:两机网络环境会让取测速地址失败的最后一条网络错误文本不同(`i/o timeout` vs `EOF`,字段/耗时一致);其余解析/产物见 `STATUS.md`「DNS 设置页对齐」。

## 10. 前端面板设置与测试站点链路（v0.1.511 对齐补充）
- 面板设置（`config/*`）经 `/api/storage` 存取：GET 返回 `{entries}`，PUT 整体替换、PATCH 合并 entries/删除 removed；后端只接受 `config/` 前缀字符串条目，丢弃 `config/access-password-authenticated` 与非法值，请求体上限 4 MiB/条目上限 2000/键长 256 字节。前端启动先读全量快照，之后 `localStorage` 写入 400ms 防抖回传全量快照（只改 `config/`）；`config/test-sites` 为固定四站（`baidu/google/openai/telegram`）的 `{id,icon,name,url}` JSON，面板测试站点卡片编辑/重置后随该链路落到后端，缺字段/缺项由前端 computed 与后端 `clientapp.TestSites` 回退默认四站。
- 背景图由 `/api/background-image` 单独存（`__background_image__`，必须是 `data:image/`、≤12 MiB）；备份导出 `panelSettings` 只带 `config/` 且名字不含 password 的键、导入整体替换并保留本机 password 键；新装/恢复出厂由 `internal/panelseed` 播种 526 随包默认（含 `custom-background-enabled=true`、默认地址与图片）并执行一次性 `Repair`（默认背景、仅在仍为前端 90/10 时改 75/7）；前端首次 `/api/storage` 水合经 `replaceLocalSnapshot(..., true)` 派发 StorageEvent，保证设置 ref/背景 watcher 与远端同步。
- 测试站点对外链路：`/api/openbox/site-latency` GET（按设置站点或默认四站实测）/POST（`{sites:[{id,url}]}` 校验 1–8 个、id 小写字母数字横线、URL http(s)）与 `/history`；`/client/v1/{routerId}/regions` 的 `testSites`（每项补 `iconSvg`）与 `testSettings`（speedtest/directTest URL、5000ms 超时、500/1000ms 阈值）取自同一批 `config/*` 设置。前端面板页「前端面板」三卡按 `settingsMenuOrder` + 剩余项渲染，`item-<key>` 供 `?scrollTo=` 定位；测试站点名称输入框占位符只取品牌图标名/域名（不看自定义 name），URL 空或非 http(s) 时红框并 `v-tip` 提示。

## 11. 后端设置页链路（v0.1.511 对齐补充）
- 前端「后端设置」页签由 KernelPage 组织：顶部 KernelServiceCard（内核版本/服务控制/更新计划/内核切换/RouterKernelSwitch 预检弹窗）+ 三组设置卡（DirectBypass、BlockQuic、BypassPorts、MihomoTlsSniffPorts、Ipv6、TunOptions；TestUrl、BandwidthSettings、TrafficRetention、Timezone；Backup、Diagnostics）。状态/档案通过 /api/openbox/profile GET/PUT 补丁读写；服务控制走 /api/openbox/service/*；内核切换走 /api/openbox/kernel/switch/preflight(可 NDJSON 流式) + /api/openbox/kernel/switch；恢复出厂走 /api/openbox/factory-reset。
- 档案字段：directBypass（默认 true）、rejectQuic、bypassPorts/bypassPortsWhitelist/bypassPortsMode、mihomoTlsSniffPorts、ipv6/ipv6Proxy、tun.{stack,mtu,tcpMss}、testUrl/directTestUrl/testExpectedStatus、bandwidth（intervalHours/intervalUnit/maxDownloadMB/startHour/endpoint/customUrl）、nodeScoreWeights（latency/download/jitter 合计 100）、traffic.keepMonths、updates.openbox（auto/hour/days，不再保存 channel）。后端校验/规整见 internal/profile 与 internal/bandwidth；sing-box 配置由 core/internal/config 生成，Mihomo 由 internal/mihomo 装配（包含入口 nft bypass ports/tcpMss、sniffer 端口等）。
- 辅助接口：GET /api/openbox/bandwidth 回 settings/节点统计等；GET/PUT /api/openbox/system/timezone 读改系统时区并返回 zones/countries；GET /api/openbox/diagnostics 回脱敏诊断快照；GET/POST /api/openbox/backup(/import) 导出/导入档案、订阅、节点、节点组、panelSettings（排除 password 键）与背景图，导入先全量校验后写入。测试站点/时区/带宽/诊断/备份相关数据与密钥不写入日志。

### 11.1 后端设置页全量矩阵验证与修复（2026-12-22）
- 带宽：`bandwidth.Settings.MarshalJSON` 按 511 的字段顺序输出（`intervalHours, intervalUnit?, startHour?, maxDownloadMB, endpoint, customUrl?`），`startHour` 只在 `intervalUnit=days` 时输出；`profile.normalizeBandwidth` 在补丁显式带 `customUrl`（含空串）时写回，支持从自定义站点切回内置时清空旧地址。
- sing-box 节点解析器：`core/internal/config.WithNodeResolverFor` 按 `profile.ipv6` 选择 `domain_resolver` 形态——关闭时 `{server, strategy:"prefer_ipv4"}`，开启时纯 tag 字符串（511 三种 ipv6Proxy 模式均如此）；`WithNodeResolver` 保持原对象形态供旧向量使用。
- 入口 nft（`internal/mihomo/entrynft.go` / `entrynftprofile.go`）：`tcpMss` 对齐 511 的双 `tcp_mss_out` 规则（`meta mark and 0x02000024 == 0x02000024` 与 `meta skgid 20260`，带 `ct mark` 与 `maxseg size 1361-65535`）+ `tcp_mss_in` 回程链；sing-box 入口 nft 在 tun 无 `dns_address` 时回退固定 TUN DNS（`172.19.0.2` / `fdfe:dcba:9876::2`），纯 TUN 也输出 `terminal_dns_forward/egress` 防泄露链；`LANDevices` 跳过 `openbox-tun`/`openbox-probe` 等带 tun 的隧道口；mihomo 的 dnsmasq `terminal_dns` 改道链仅在 `autoRedirect && dnsMode=="dnsmasq"` 时写。
- mihomo 组：`openbox.node_score_weights` 只在组开启带宽择优时写权重对象，否则为 `null`（511 行为）；`yaml.sortedOrdered` 保留来自 core/JSON 的显式 null 键，避免序列化时吞掉 `node_score_weights:null`。
- 前端非功能收口：`GithubIcon` 显式绑定 `:class="$attrs.class"` 得到 511 的 SVG 属性顺序；`main.css` `@theme` 定义 `--ease-out: cubic-bezier(0.23, 1, 0.32, 1)`；`ProxyGroupRulePenetrationDialog` 提升到 App 根（`appMounted` 后挂载）并从 ProxiesPage 移除，使后端设置页隐藏弹窗与 511 的差异只剩例外 A 的教程弹窗。时区弹出层实测与 511 同为 384×320、距触发器 4px、动画计算值一致（页面纵向 113px 偏移来自例外 C 业务优选表单）。

### 11.2 剩余基线差异对齐（2026-12-22 追加）
- `backend/internal/mihomo/buildconfig.go`：`dnsProxyHosts` = 代理服务器域名（proxies 顺序）+ `HostsOf` 的节点/订阅直连域名（`directForNodes=false` 不追加），供 `fake-ip-filter` real-ip 与 `nameserver-policy` inline provider 使用。
- `core/internal/mihomo/proxies.go`：hysteria2 对齐 511：`udp:true`、默认 `openbox-chrome-parrot:true`（disable_chrome_parrot 时省略）、`openbox-hop-interval` 用 Go duration 字符串、不再写标准 `hop-interval`。
- `backend/internal/mihomo/yaml.go`：`MarshalYAML` 输出 511 的单行紧凑 JSON（递归键字典序、无结尾换行），仍可被 `ParseYAML` 读回；`provider.go` 文件名哈希用纯文本 items 载荷；`kernelgen.go` 在 `.srs` 存在时重新转换 provider 并允许新增 tag。
- 已对齐：`mihomo.inputs` 按 511 `kernel.MihomoInputsFingerprint` 写 64 位小写 hex 输入指纹（x 18 键 + 规整嗅探端口 + `nodeDirectResolved`、节点+订阅直连主机保序、节点 DNS 有序条目、Go 规范 JSON 后 SHA-256；部署/切换/热更新成功时写，降级 warning 走部署响应、`nodeDirectResolution` 等元数据走 `config.meta.json`）。未改限制：例外 C `business_preference` 不补（main 档案服务会丢弃该键，指纹按 511 缺键写 null）；geo-cache 数据版本差异导致的 provider 路径不同属设备数据差异。


## 12. 概览页链路（v0.1.511 对齐补充，2026-12-22）

- 页面结构：`OverviewPage` 顺序为硬件负载 → 网络状态（站点延迟 + 六项汇总 + 四张实时图）→ DNS 过滤概览 → 流量洞察（`!isMiddleScreen`）→ 节点评分（`!isMiddleScreen`）；业务优选/激活弹窗按例外 A~C 不补，顶栏按例外 B 显示 `Open-Box <版本>` + 当前内核版本（`kernelVersionText`），不请求 `overview-links`。
- 参数与状态：站点自动测速开关写 `config/auto-connection-check`；流量「统计直连流量」写 `config/traffic-count-direct` 并触发当月/当天重拉；站点表写 `config/test-sites`（默认四项与 511 一致）；概览进入时并发请求的 `/api/openbox/profile` 共用一次在途请求并把 `dns.rewrite` 喂给 `helper/domainRewrite.ts`。
- 事件与刷新：`api/openbox.ts` 的 `requestJson` 对 `/profile|groups|subscriptions|dns-filter|backup|rulesets` 的非 GET 成功请求广播 `openbox:settings-saved`；节点评分卡监听该事件重取 `nodeScoreWeights.download`。节点评分轮询 60 秒（隐藏/加载中跳过），评分条宽度用 `ResizeObserver` 监听 `.quality-score-bars`。
- 节点评分柱状图：`NodeQualityCard` 对每个订阅渲染 `scoreHistory`（最多 60 点）的 `detection-bar` 槽位，条数 `min(60, floor((宽-1+3)/(6+3)))`（无宽度默认 10，宽 <7 为 0），空槽灰底；高度失败/空/≤0 为 2px 且红色，否则 `max(3, 2 + min(100,分)/100*(34-2))` 保留两位小数 px；悬停显示 `MM-DD HH:mm:ss · N分/检测失败`。节点表按 511 的六列 grid/CSS、`LatencyTag`（延迟|评分胶囊/带宽模式）与评分历史浮层对齐。
- 流量洞察：卡片按 511 的 ValueUnit 拆分数字/单位、通知替代内联错误、月份切换预取+高亮块/高度动画+标签页动画、小时选中即时汇总、明细表按 `ipaddr.isValid` 重命名并通过 `traffic-drill-error` 通知报错；`HourlyTrafficChart` 注册 `MarkPointComponent`，选中小时画圆点+虚线并用 selected probe 读主题色。
- 后端：`nodequality.Query` 的订阅/节点按评分降序（无分最后、稳定排序）；`traffic.Store` 读取节点维度时把 `DIRECT`/`REJECT` 与当前内核 direct 类型出站（如 `dnsmasq`）归并到主直连展示名，`Drill` 的节点 key 用别名集合匹配历史行。


## 13. 代理页链路（v0.1.511 对齐补充，2026-12-22）

- 页面与布局：`ProxiesPage` 保留 511 三页签（策略/节点/订阅）、`EmptyState` 空态（例外 B 无 MarketLink/后缀）、订阅更新长轮询、15 秒延迟历史版本轮询、滚动位置恢复、页面可见时的自动刷新计划、`useProxySwipe` 三页签滑动切换、订阅刷新失败通知；`ProxiesCtrl` 页签用 `vSegmented`，工具条保留例外 E 的节点端口按钮/抽屉，测速全部按钮同时显示 spinner 与闪电，完成后强刷 `loadNodeScores(true)`。
- 策略/节点/订阅卡片：`CollapseCard` 对齐 511 的 `lazy-content/fade-content/disable-collapse`、IntersectionObserver 懒挂载、320ms 延迟卸载、高度缓存占位、`anchorScroll`；`ProxyPreview` 圆点为静态 span（无交互）；`ProxyNodeCard` 默认 `autoScroll=false`、hover 用 `--app-interactive-hover`、测速沿 selector 追踪目标；`ProxyGroup`/`ProxyGroupForMobile`/`ProxyGroupTitle`/`ProxyName`/`RouteChainHops`/`ProxyChainLayers`/`ProxyGroupMembers`/`ProxyEmbeddedGroup`/`ProxyPenetrationSection`/`FailoverLaneDetail`/`ProxiesContent`/`ProxiesByProvider`/`ProxyCategorySection` 按 511 结构与 class 重写；`ProxyIcon` 支持 currentColor 自定义 SVG。
- 数据/渲染：`renderProxies` 对齐 511 隐藏不可用过滤、搜索匹配 raw+`outboundDisplayName`、smart 排序、评分/延迟排序与平局回退；`store/settings.ts` 默认 `proxyPreviewType=dots`、`groupProxiesByProvider=true`；`handlerProxySelect` 返回是否切换成功。
- 测速与内核链路：`proxyNodesLatencyTest` 对应 511 `Be/Rx`（队列探测、`Ne/wz/tL` 任务展开、组期望状态、40/批 NDJSON、IPv6 附加 job、历史应用、原因汇总）；`proxyGroupLatencyTest` 对应 511 `Pl`（故障转移 `rL`、策略组 `aL/pz` 当前路径、selector/loadbalance/smart 全成员、urltest/fallback 后置 `group/<name>/delay?force=false`）；`proxyLatencyTest` 对应 511 `nL`；`repairStaleUrlTestGroups` 使用 `getLatencyByName` 判定并在后台补测带 `force=false&priority=background`。
- 订阅弹窗：`AddSubscriptionDialog` 来源/内容页签、定期更新、订阅 DNS、带宽检查+帮助弹窗、重命名规则（拖拽模板/地区词典/特征词/排除词/序号步进器）、节点预览与保存进度底栏按 511；`CustomDnsFields` 保持单条（例外 G：无「添加 DNS」/无备用 DNS，`customDnsAdd` 三语不出现），行布局/步进器/删除占位与 511 单条样式一致。
- 后端：`nodegroups.Service.Get` 的 `availableGroups` 仅包含启用的用户组（过滤内置直连/拒绝的 `kind` 组），与 511 `/api/openbox/groups` 一致。

## 14. 连接工作区（路由 / 连接 / 日志）链路（v0.1.511 对齐补充，2026-12-22）

- 页面结构：ConnectionsPage 三页签 routing/connections/logs；切页隐藏 tooltip、非 routing 页切页/可见时 15s 轮询延迟历史版本后刷新 proxies + loadNodeScores（visibility 隐藏跳过）；支持 swipe 切换；controls min-width routing 30rem / connections 56rem / logs 0；CSS 768/420 断点与 connection-workspace-logs 类、lang 属性对齐 511。
- 连接数据：store/connections 保留 live activeConnections，暂停只冻结展示快照（displayConnections），ws 始终刷新 live 并过滤 metadata.origin；搜索字段包含域名重写后的原始 host、fakeIP、设备标签；排序 CHAINS/OUTBOUND 用 511 链排序值，连接时间 Date.parse；disconnectByIdAPI 404 静默（ignoreNotFoundNotification）；connectionGroups 不分组时 sectionKey=连接自身 key（展开组为组 id），routing 子分组名来自 layout 的 siteSetNames 链尾并以 target-routing?first=1 并发 pLimit=2 查询 host（settings-saved/切分组/筛选时重置中止），与 511 一致。
- 卡片/表格/详情：ConnectionCard/CardList/Table/Details 使用 511 helpers（host/sniff 域名重写、直连 remoteDestination、share- 前缀 network、proxyHops 插链、policy 仅链尾在 siteSetNames、Reverse 方向、叶子节点带宽/延迟/评分胶囊）；ConnectionTable 关闭列桌面恒 pin 左（移动端解除），列宽/表头/固定列 class、row frame 计算、preserveRowPosition 滚动锚点、右键复制设备标签、colgroup 宽度、行内/独立 subgroup tabs 对齐；ConnectionDetails 三列格式化行（LogLabel）、Location、Outbound ConnectionChain、JSON VueJsonPretty、hideTip；ConnectionTargetRoutingDialog 用 anchored dropdown 传送 #app-content 的 listbox popover（无已选项标记/键盘/焦点恢复/policy 去重/usedPolicyIds 禁用），支持 full lookup 与 changed 事件，错误 key target-routing-error。
- 日志：LogsCtrl 搜索占位符 420px 响应式、TextInput 历史菜单、level select 简单 select、action 按钮顺序设置/下载/暂停/清空；LogsContent/LogTable/VirtualScroller avoidDock=false 与 preserveRowPosition；groupRows 用 siteSetNames 策略判定并保留 outboundChain 完整链；LogGroupHeading LogLabel+ConnectionRoutingIcon+rename/target 按钮、count class；LogDetailDialog focus 原文/hideTip；LogSettingsDialog 对齐 511；表格 group frame/expanded class 与 511 一致。
- 路由页：RulesContent padding（普通 0/0、虚拟 -12/0）、RuleCard 展开 ProxyGroup（无 compact-icon）、路由链 ProxyName 不传 showLatency/bandwidth、fallback hide-bandwidth（latency !== NOT_CONNECTED）、追加独立 LatencyTag shadow pill bg-base-200/50；ProxyName 的 LatencyTag bandwidthOnly 按 !showLatency。
- 延迟历史后端：Sync 只在读到内核代理时对齐：排除 GLOBAL/内置 direct/reject 与内置出站组样本；当前不存在名字归档到 Archive（不 API 暴露，同名恢复）；节点/自动测速组补 url/expected（GroupTest 读内核 urltest 定义，NodeTest 读 profile testUrl/testExpectedStatus，普通 selector 不带）；旧样本缺字段回填；API 仍只回 History；手动测速 record 样本带实际 url/expected。
- 穿透/目标分流：policyentries.CustomEntries 只列手写字段；targetrouting.Source 可选快路径（*policyentries.Service 实现）避免展开 geosite/规则集，存在 rulesets/ruleUrls 标 incomplete；routedecide.publicRule 摊平 core noDomain 守卫 logical（positive 子规则键合并到顶层、去掉 guard/type/mode/rules/invert，不摊平普通 invert）；penetration.ownerOf 的 policy 分支接受 ip_cidr 命中，修复 IP 目标 owner/首跳剥离。

## 15. 前端面板背景参数与全局圆角（v0.1.511 对齐补充，2026-12-22）

- `ZashboardSettings.vue` 背景行：`customBackgroundURL` 非空才显示 `AdjustmentsHorizontalIcon` 按钮，点击切换 `displayBgProperty`；`customBackgroundURL && displayBgProperty && 可见性` 时在 `.settings-grid` 中插入「透明度」`input[type=range][min=0][max=100]` 与「毛玻璃强度」`[min=0][max=40]` 两个 `setting-item`（`range max-w-64`，touch 事件 stop）；`watch(customBackgroundURL)` 在 URL 变为非空时展开，刷新后默认收起并在点击按钮后恢复值；storage key 为 `config/dashboard-transparent`（默认 90）和 `config/blur-intensity`（默认 10）。无背景时按钮/滑块不渲染，测试时需先配置背景图。
- `App.vue` 根节点：背景图存在且 blur>0 且非缩放时挂 `blur-intensity-${blurIntensity}`，背景启用且存在时挂 `custom-background-${dashboardTransparent} custom-background bg-cover bg-center` 与 `background-image` 内联样式；根 CSS 变量严格按 511 `hR`：`--app-radius-field: Rpx`、`--app-radius-card: (R+1)px`、`--app-radius-panel: (R+3)px`、`--radius-box: var(--app-radius-panel)`、`--radius-selector/--radius-field: var(--app-radius-field)`、`--app-radius-nav: var(--app-radius-field)`、`--app-radius-bar: ((R+3)*0.04).toFixed(1)px`、`--app-radius-round: 9999px`。
- `assets/main.css` 的 `@for` 生成 `.custom-background-$(i)`（0–100）与 `.blur-intensity-$(i)`（0–40）覆盖卡片/侧栏/菜单/模态等半透明与 backdrop-filter；后端 `/api/background-image`（PUT/GET/DELETE data:image）与 storage 持久化保持与 511 一致。三语键 `transparent` / `blurIntensity` 保留。

- 2026-12-23 v0.1.526 targetrouting：`policyentries.Service.RuleSetEntries` 为改分流提供规则集条目（geodata 解码 geosite/geoip；list-* 用 rulelist.Service.Load，URL 由核心 normalizeRouting 追加进 Ruleset 的 list-<hash> 反查 RuleUrls/自定义 ruleUrl）；`targetrouting` 维护 per-request 缓存（规则集原始条目、list 形状展开、核对结果），按 462/526 顺序匹配 custom/override/策略规则集与手写字段，规则集可核对时不再误报 incomplete；IP 命中按掩码网络地址或匹配的 original 地址核对，domain_suffix 支持 original 覆盖；GET 顶层带 probeTarget 供 526 连通性测试使用。

- 2026-12-23 v0.1.526 URL 探测：`internal/urlprobe.Service` 以 `controllerproxy.KernelResolver` 读当前内核 Clash API（`/proxies` 解析 now 链、fast 调 `/proxies/<name>/delay`），full 模式从当前 sing-box 配置（mihomo 下用 `singbox.Generator.Build` 生成）取 `probe.Subset`，为代理叶子启动仅本地 HTTP 入站的临时 sing-box（`auth_user` 路由、`users` 认证），直连叶子在进程内完成 HEAD/GET 或 TCP+TLS 握手；`internal/api/probeurl` 只做解码与 400/500 形状。前端 `useTargetRoutingProbe` 缓存按出口结果、串行测试队列与 15s 超时信号，弹窗用 `ConnectionRoutingTestButton` + `LatencyPill`，端口由连接卡片/表格/日志目标分组/路由对比传入。

- 2026-12-23 v0.1.526 入口旁路：`singbox.Generator.BuildWith` 通过 `System.ResolveBypass`（main 注入 `Files.ResolveBypass`）先解码 core `nativeBypassPlan`，纯 TUN（无 auto_redirect）时把解析后的 `{enabled,sets,trimmed}` 作为 `nativeBypass` 传回 core `configDetailed` 重装配，使 tun `route_exclude_address_set`、`route.rule_set` 的 `obflip-byp-*` 引用与动态集内容一致；`Files.ResolveBypass` / mihomo `bypassPoolsForProfile` 扣除档案 `fakeIpRange`（缺省 198.19.0.0/16）与固定 v6 池 2001:2::/49。`kernelgen.fillSingboxFirstLayer` 对纯 TUN 固定 `entryMode=blacklist`（`mihomo.NoNftEntryReason`，needSets/needCidrs 空），生效 nativeBypass 在 firstLayer 带 `via: nft|route`，`buildBuildInputs` 副本不带 `via`；`singboxmeta.trimmedCIDRHash` 把裁剪集合写成 `sha:<sha1 前 16 位>`，整份保持 `full`。

- 2026-12-23 v0.1.526 Mihomo FakeIP 关闭：`mihomo.RoutePlan` 在 `fakeIP=false` 时仍计算 `BuildDirectIPPlan(FakeIP:false)`，仅在存在按域名走代理/拒绝规则时用 `directIPDomainBlockReason` 整份放弃（与 bypassPlan 同口径）；`policyDirectPunchCIDRs` 把启用目标的 `ipCidr` 与私有段交集扣除本机局域网网段（`BuildInput.LocalSubnets`）与 TUN 保护段后，经 `RulesInput.PolicyDirectCIDRs` 交给 core `mihomoTargetRules` 生成 `GEOIP,lan` 排除规则。`buildconfig.go` 的 `firstLayer` 在 autoRedirect 时输出 `directIpBypassCount`，白名单入口输出 `sourceScopedFallback`，并按 FakeIP/directBypass/core entryPlan 生成 entryMode 原因；directBypass 关闭时不解析节点直连 CIDR（保留 `nodeDirectResolution {key,cidrs:null}`）；`dnsconfig.go` 在 split 关闭时跳过 `ob-dns-*` provider/policy。前端 `DirectBypassCard.vue` 增加 `split===false` 提示条件并同步三语 526 文案。

- 2026-12-23 v0.1.512～513 订阅保存与刷新：`store.Store.SaveMany` 在同一 SQLite 事务里更新多 key（失败回滚，提交成功后按 key 通知），`subs.persist`/`Delete`/`Restore` 原子写 `nodes` 与 `subscriptions`；`subs.refreshguard.go` 为每个订阅维护刷新代际 `refreshGen` 与修改序号 `modSeq`，`Refresh` 与需重建的 `Update` 在全局锁外网络拉取，提交锁内检查代际（旧请求返回 `ErrRefreshSuperseded`→HTTP 409）与 `modSeq`（被改名等修改返回 `ErrModifiedWhileRefreshing`→HTTP 400），慢 `Update` 在提交时把输入盖到最新记录上保留并发改名；调度器跳过被更新刷新取代的任务；`api/subscriptions` 的 `errStatus` 同步映射 409/400。

- 2026-12-23 v0.1.514 备份导入与落库错误治理：`store.Backend` 抽象 `*store.Store` 与事务 `*store.Tx`；`Store.BeginTx()` 用单 SQLite 连接 `BEGIN IMMEDIATE` 开启跨服务事务，`Tx` 实现同一套读/写/原始行接口并可读本事务未提交写入；读优先 `writeGate` 让普通读写在事务期间排队但支持回调内再读不自锁，事务提交/回滚后才释放并通知 `OnChange`。`backup.Service.Import` 在 `Store != nil` 时走 `importTx`：整份校验后开事务，档案、订阅与节点、订阅分享、节点组、面板设置（config/* 行 + 旧 web-settings 聚合行迁移 + 密码键保留）、内容过滤、背景图全部写入同一事务，任一步失败回滚返回 `PartialError{RolledBack:true}`，提交后恢复订阅长轮询唤醒。写库错误治理：认证密码与官方两行同事务、`subs.Delete` 订阅与登录凭据同事务、DNS 过滤状态/统计、客户端配置轮换与同步时间、带宽历史、DNS 接管查询日志、流量直连出站名、旧档案/默认组/面板播种修复均显式返回或记录错误。

- 2026-12-23 v0.1.517 API 密钥与权限组管理:新增 `internal/apikeys`(16 模块权限矩阵、权限组/API Key CRUD、AES-256-GCM 本机封存 `.api-key-seal`、sha256 检索、调用计数、持久化审计 300 条、内存拒绝遥测、活跃长连接取消与 CLI `api-key disable-all`)。中间件 `apikeys.Require` 位于 Cookie 鉴权外层:带 `Authorization: Bearer obk_...` 的请求只按 API Key 鉴权/scope 路由表处理,不回退 Cookie;通过后在 context 标记 API Key 请求以跳过 Cookie 守卫,并对 `/api/openbox/client-config` 脱敏 pairCode/nonce;未知路由与管理/认证/凭据类路径硬拒绝。面板新增「设置 → API」页签(`ApiKeysPage.vue` + 权限选择器/组弹窗/密钥弹窗/明文弹窗/操作审计卡),`apiKeys*` 等 129 个三语键取自上游 526;改密码弹窗接入活跃密钥计数与 `disableAllApiKeys`;open-box 包装脚本新增 `api-key disable-all` 透传。


- 2026-12-23 v0.1.526 API 密钥缺口补齐：`internal/secretseal` 提供带 AAD 的 AES-256-GCM 文件封存（`.api-key-seal` AAD `openbox-api-key-v1:<keyID>`、`.server-secret-seal` AAD `openbox-server:<id>:password|obfs`；profile 服务读时尽力解封、reveal 严格解封、写回时封存并保留脱敏占位/clear 标记，API 响应经 `profile.MaskedProfile` 输出 hasPassword/passwordMask/hasObfs/obfsMask）；`apikeys.Require` 增加 X-API-Key 头与查询参数拒绝、每 Key 令牌桶（30/2s）、17 条重型路由 10s/2 次窗口、无效凭据 IP 15min/20 次锁定、完整 scope/硬禁止表、profile PUT 字段级权限与 `fields` 审计、审计 `api_denied` 去重与多词搜索、只对订阅更新长轮询登记的 StreamRegistry（每 Key 4 条上限，撤销分别以 401 API_KEY_DISABLED/403 SCOPE_DENIED 文案收尾）；新增 `/api/open/whoami|manifest|logs/recent` 与 `POST /api/openbox/servers/{id}/reveal`（同源 CSRF + `server_secret_revealed` 审计）；API Key 备份导出遇共享服务器/订阅登录明文凭据返回 403；密码保护关闭态管理写接口返回 ACCESS_PASSWORD_DISABLED，auth 状态/登录/守卫按上游禁用保护处理。前端 API 页签按上游 526 DOM 重构（CollapseCard 权限组、权限矩阵选择器、组/Key 表单、明文弹窗、操作审计卡、帮助弹窗），补充 DialogWrapper 顶层 Esc/Tab 焦点循环与服务器脱敏凭据 reveal 交互；三语新增 copy/serverShareLinkMasked/serverSecretSealUnavailable，例外 H 的订阅模块说明与 verify-i18n 前缀/值例外同步。

- 2026-12-23 v0.1.516～517 选择快照与待生效事务：`internal/mihomo/selection_overrides.go` 维护 `selections`（已提交快照）与 `selections-pending`（用户刚切、尚未被热更新/部署提交的选择）；`CommitHotApply` 在一个 `store.BeginTx` 事务里按 `Base` 基线合并 `Applied`（当前快照与基线不一致的键不覆盖），清理已被最终快照消费的待生效项，保留并发产生的新值；`RenameGroups` 在单事务同时迁移两个键。`internal/selectors` 提供双内核配置 selector 解析与 `Migrate`：只恢复仍在成员表里的期望值，失败自动逆序回滚已切组。`internal/profile/selection_sync.go` 的 `PersistSelectionDefaults`/`RenameGroupReferences` 在档案存储锁内完成「选择即默认」写回与组改名引用迁移。`hotapply`/`singbox`/`mihomo` 部署器与 `kernelswitch` 在构建前取快照、成功后迁移并提交，失败/取消不提交；热更新在写盘/节点直连/迁移/提交失败时回滚内核出站与配置文件，`Result.RolledBack/RollbackFailed` 标明回滚结果。`kernelswitch.Engine.switchMu` 串行化切换，取消/失败恢复路径用独立超时上下文重对齐 DNS 接管。`controllerproxy.Handler.OnSelectorSwitch` 挂在 `PUT /api/controller/proxies/<组>` 成功之后，由主程序 `SetChoice` 原子写快照与同值待生效项、立即写回档案默认出口并请求热更新；装配与 DNS 方向读取 `SelectionsStore.Effective()`。`singbox.System.RoutingFingerprint` 接入 core `routingFingerprint`（待重启指纹 v3）忽略 `default/fallbackDefault/notes`，所以选择写回默认出口不会误报 `route/routing_policies`。
- 2026-12-23 v0.1.516～517 故障转移目标/并发/持久化：`internal/failover/target.go` 统一 single/selector/urltest 逻辑目标、首通过节点与拒绝目标解析（mihomo 内置拒绝名映射 `REJECT`）；`Manager.switchMu` 串行化计划/刷新/按 tag 取消刷新与 Select+读回，`runRound` 用组身份+seq 校验旧轮次；`tags.go` 提取内部前缀/手动页签判断与 `CancelForTags/RefreshForTags`；`state.go` 以 `openbox/failover-state` 落盘关联/页签顺序/待办并做脏比对与派生组清理；`switch.go` 负责读回后持久化（mihomo 重排 yaml+合并快照，其它内核通过 PersistSelection 写快照）与异步失败连接清理。`mihomo.PersistFailoverSelection` 重排 select 组首位并返回各组第一选择更新；`singbox.KernelSelectAt/KernelReselectAt` 与 `failover.ClashKernel.Control` 支持双内核控制接口。controllerproxy 对内部保留出站 PUT 返回 403 并在切换前后调用 before/after 钩子。`store.UpdateIfChanged` 让档案默认出口/改名引用无变化时不写库不通知，热更新在配置无变化且无待生效选择时跳过选择迁移/提交，迁移优先级为旧快照 < 实时 applied < pending。

- v0.1.516 原子回滚：`DNSTakeover.Snapshot` 捕获接管 UCI 与受管文件并返回恢复闭包，`ApplyWith` 失败自动回滚；`Coordinator.Snapshot` 供内核切换/热更新/翻面复用。`DNSTransitionGuard` 在 hijack 模式部署/切换期间临时安装 `openbox_dns_transition` nft 表并以脱离取消的 context 清理。`ApplyFirewall` 写失败执行 `uci revert firewall` 并恢复旧 startup 文件。sing-box 配置/入口与降级重写成对快照回滚；mihomo `WriteArtifacts` 只恢复已写路径，启动失败恢复原配置/入口/内核标记/DNS 快照并重启原内核。`ApplyEntryBypassWithText` 以单次 nft 事务替换 `inet openbox` 入口链（保留 dns_out/terminal_dns_* 守卫）并落盘；`FlipSyncer` 与 hotapply 在入口/DNS 更新失败时恢复 flags/入口/DNS/meta 快照且不推进重试游标。

- 补充（真机）：`InitdDNSState.Prepare` 同时改写 `dnsMode`/`firstLayer.dnsMode`/`restartSnapshot.dnsMode`，避免服务脚本 grep 旧值误判；domains 接管保留用户基线 `noresolv`；hotapply 入口更新成功后由 `Applied.RecordEntry` 只清除 `bypass_ports` 系统明细，存在其它未应用系统改动时不误清。

## 16. 目标分流解锁账本、调度与派生组（v0.1.514～517）

- 数据流：`nodeunlock.Service.Query`（手动解锁）与 `UnlockScheduler`（增量/定时/退避补测）→ `nodeunlock.Ledger`（`openbox/unlock-schedule-state`，按节点 tag + 稳定指纹存平台原始结论与能力 token）→ `unlockfilter.Plan`（按 Profile 策略与节点组元数据解析逻辑出口、计算能力匹配与派生组规划）→ `singbox.ApplyUnlockRouting` / `mihomo.applyUnlockRoutingMihomo`（在核心配置生成后注入派生组与规则改写）。
- 能力模型：13 个能力项（11 平台 + `netflix:full`/`netflix:originals`）；`netflix:full` 同时满足 `netflix:originals`；探测平台映射 `netflix:* -> netflix`，其余同名。
- 账本语义：平台状态含最近结论/地区、429 指数退避（5m→1h）与关联 hold（24h 清理，`NextRetryAt`/`BackoffPending`/`MissedPeriodic`）；节点记录全 failed 或单平台 failed 保留旧有效结论；同指纹节点通过 `EffectiveTokensForFingerprint` 对账改名后的 token；调度器同轮串行并去重，`progress` 结束后保留，`dedupedNodes`=计划唯一节点数、`dedupedChecks`=节点×要求探测平台去重数。
- 策略状态与派生组：策略默认出口经组元数据解析为 `inactive_builtin`（内置）、`inactive_manual`（手动 selector）、`active`（自动组）；自动组按能力 `and/or` 过滤其成员，生成保留原组类型/参数的 `__uf:<组id>:<hash8>` 筛选克隆组与 `__uf:p:<策略id>` 单成员 selector；无匹配时策略规则直接指向 `__uf:block`（sing-box block / mihomo select→REJECT），严格 fail-closed。孤儿 `__uf:` 组/规则/成员在每次生成时清理，派生组按 tag 稳定排序。
- 哈希：`and` = sha256(紧凑 JSON 能力项排序数组) 前 8 位；`or` = sha256(`{"mode":"or","tokens":[...]}`) 前 8 位，与 526 二进制实测一致。
- 热应用与快照：sing-box 只换出站，规则结构（策略名↔派生/包装 selector/block 目标变化）通过 `UnlockStructureChanged` 判为需要重启；失败保留运行配置并由调度器记录 lastError、`hotApplyPending`/`hotApplyState=failed` 30 秒重试，部署或内核切换成功 `ConfirmAppliedUnlockSnapshot` 清态；`__uf:` 内部组在 selectors 解析、mihomo 选择存储/迁移与主程序选择提交中统一剔除，避免进入快照或回写策略默认出口。
- 面板：目标分流编辑弹窗能力多选 + 模式；内核页解锁调度卡片读写 `unlockSchedule`、轮询状态、展示匹配/未测/hold/错误并触发立即复测。

## 17. 升级事务持久化与策略显示排序（v0.1.514）

- 升级事务：`scripts/update.sh` 在 swap 前创建 `$INSTALL_ROOT/.update-tx/`，以临时文件+mv 原子维护 `state`，同时持久化组件清单/旧版本/已替换日志/纯新增组件日志与 initd、meta、update/uninstall 脚本备份。提交前若上次事务未收尾（重新运行 update.sh 时在预检最先执行 `recover_interrupted_upgrade`），停止仍运行的面板，按 `.old` 恢复旧组件（无 `.old` 且仅 `new_only` 的纯新增项删除），还原 initd/meta/脚本备份，再按原状态拉起面板并删除事务目录；恢复失败中止并保留 `.old` 与事务现场。替换完成并通过面板健康与 `meta.json`/SQLite 可读检查后，删除 `.update-tx` 作为提交点，再删除 `.old`，确保提交后断电不会被误回滚。
- 策略显示排序：`openboxSiteSets` 维护 `committedSiteSetDisplayOrder` 与串行保存链/序号；UI 先乐观显示新顺序，排队保存只落盘最新状态；请求串行避免乱序，成功用服务端返回顺序校准，最新失败回滚到已确认顺序并抛错、过期失败丢弃；组件层失败同时恢复本地拖拽列表。

## 18. 订阅登录事务、元数据缓存隔离与节点重名引用迁移（v0.1.515）

- 登录会话状态：`subs.Service` 的 `loginState` 维护会话条目（`pending` 标记、仅内存明文 `Password`）、按 loginID 的内容签名+修订号绑定的账号/节点元数据缓存、同签名并发拉取去重表。`Login` 只把新会话留在内存 pending 且不封存密码；`Create/Update/Refresh` 经 `persistTx` 把订阅/节点、`openbox/subscription-login/<uuid>` 与会话相关写入放同一 `store.Tx` 提交，`persistTx` 依次执行业务校验（如定期更新密码）、`SaveMany` 订阅节点、`saveLoginSessionInTx` 合并落盘凭据（目标记录 `autoUpdate.enabled=true` 时才在事务内封存密码）、`migrateNodeReferencesTx` 迁移引用，再提交并刷新内存会话；失败整体回滚且不改缓存。
- 登录凭据与降级：`saveLoginSessionInTx` 在事务内用 `loginKeyTx`/`sealPasswordWithKey` 封存密码，失败返回 `保存登录密码失败: %w`；未开启定期更新只保存授权信息不写密文。`accountInfo` 以会话签名+修订号校验缓存，`installSessionInMemory` 在凭据变化时推进修订号并清账号缓存（仅密码封存状态变化的 pending→保存转换保留并迁移缓存签名），`rememberAccount` 拒绝旧修订号回填。`Account` 带抓取时间毫秒 `at`；`hasSavedPassword` 只在 `List` 按当前会话密文现算。普通 `Preview` 不自动重登不降级，凭据失效直接返回站点错误；`loginResolvedRefresh` 专供刷新/慢更新：缓存过期且有密文时先自动重登并强拉账号元数据，失败退回现有会话成功时返回 `degraded:true` 与 `自动登录失败（%s），已降级使用已有登录状态刷新`，再失败由 `rebuild` 退回记录上次订阅链接并返回 `自动登录失败（%s）…` / `站点登录刷新失败（%s）…` + `已降级使用上次订阅链接刷新节点`，两边都失败错误带 `；降级拉取上次订阅链接也失败:` 但不含中间降级段。`resolved.usage` 用账号接口用量兜底，Refresh 写回新 URL、账号、用量与 UA。
- 节点重名顶替：`computeDisplacedRenames` 以 `type/server/port/fields` 指纹配对同一订阅更新前后节点；旧节点被同名新节点顶替后改名为新 tag 时产生一步 `old→new` 映射（先精确同名同指纹配对，其余唯一指纹配对）。`migrateNodeReferencesTx` 在同一事务直接改原始存储 JSON：选择快照与待生效选择的值、组 `members` 与 failover `lanes[].members`（改名后去重）、档案的 chainProxies upstream、policy default、fallbackDefault、custom tabs/rules outbound、clientRoutes/servers outbound；不触碰其它字段与封存密文。任一读/校验/写失败回滚整个订阅保存。
- 重名冲突：`nameConflict` 从档案链式代理（启用）、目标分流策略、兜底目标分流、节点组及内置直连/拒绝出站收集占用者标签，按创建/保存与更新/刷新返回 526 两套错误文案；`Update` 重拉提交前与 `Refresh` 使用同一检查。
- 真机对照修正补充（2026-12-24）：`List` 动态补 `account.hasSavedPassword` 且存储 `accountMap` 清除该键，登录/预览响应不带该字段；默认登录 UA 与候选对齐 526 实测 `clash.meta/1.19.20` 等；`SaveResult.Degraded` 在有降级 warning 时置 true。

## 19. 自动重命名节点身份追踪与整池引用迁移（v0.1.516）

- 节点模式字段：`sub.Node.AutoRenameBase` 保存自动命名模板渲染到 `{seq}` 前的模式串（region/feature 已替换、含订阅名前缀、保留 `{seq}`）；`subs.rename.apply` 在自动分支且模板含 `{seq}` 时写入，手工 override / 关闭自动改名 / 无 `{seq}` 模板清空。去重 `-N` 只作用于最终 tag，由 `nodeidentity.MatchesAutoRenameBase` 在匹配时剥离。字段随 `sub.Node` JSON 进入存储、备份导入导出、Catalog 和客户端 `source.nodes`。
- 身份模块：`internal/nodeidentity` 提供规范化连接指纹（类型/主机/端口/协议字段，排除名字/地区/倍率/订阅与密码/UUID 等凭据）、`StripOneDedupeSuffix`/`DedupeTagRoot`、`MatchesAutoRenameBase`、`Renames`。`Renames` 以 `(subscriptionId, fingerprint)` 分桶，桶内按原始名一致(100)、自动模式一致且两端 tag 匹配(80)、精确同名(60，要求原始名相同或双自动同模式)、去重根(20) 打分贪心配对；剩余仅双自动节点按顺序兜底（手工节点不再按指纹兜底，未被同名顶替的旧 tag 不迁移）；返回一步旧→新 tag 映射，手工节点不会被新自动编号节点误配。
- 事务引用：`subs.Update` 慢路径/`Refresh` 在提交锁内捕获修改前整池，写回本次节点后再取整池，`computePoolRenames` 生成映射并交 `persistTx` 与订阅/节点/凭据同事务执行 515 `migrateNodeReferencesTx`；失败回滚保持所有引用和节点原样。客户端 `source.nodes` 透出模式字段供外部 JS/App 引擎按同一契约识别；main 无独立 JS 引擎副本，不新增 `proxyOutbound` 重映射。

## 20. OpenWrt 离线安装包与安装/升级收尾（v0.1.514、v0.1.515）

- 离线包：`backend/packaging/openwrtpkg` 读取 `build-package.sh` 的暂存目录与权限表，生成 `open-box-<版本>-openwrt-<x64|arm64>.{ipk,apk}` 及 `.sha256`。IPK 外层 gzip tar 包含 `debian-binary`、`control.tar.gz`（control/preinst/postinst/prerm）和 `data.tar.gz`；APK 由 control gzip 与 data gzip 两段拼接，control 含 `.PKGINFO` 和 `.pre-install/.pre-upgrade/.post-install/.post-upgrade/.pre-deinstall`，data 普通文件与软链接带 `APK-TOOLS.checksum.SHA1` pax，`.PKGINFO datahash` 为 data gzip 流的 SHA256。载荷除完整 `/opt/open-box/**` 外映射 `/etc/init.d/{openbox,openbox-panel}`、`/usr/bin/open-box` 软链接、LuCI 视图与 menu/ACL。
- 生命周期钩子：安装/升级前校验真实架构、内存（≥210000KB）、存储（新装 256MB/已有 128MB），记录内核运行标记后停内核并等待 `sing-box/mihomo` 退出（≤15s），停面板；首次安装清理旧脚本安装的非 `data/`、`etc/` 文件，覆盖升级保留数据。安装/升级后修正权限、`openbox-panel version` 自检、缺失时写 `panel-port`（已有 `openbox.sqlite` 默认 2026，否则 3036）、刷新 LuCI/rpcd、离线只提示缺依赖、启用并启动面板、按运行标记 deploy 内核；卸载钩子带 `OPENBOX_FROM_OPKG=1` 调 `uninstall.sh`。
- 脚本收尾：`install.sh` 新增 `--file`（与 `--direct/--mirror` 互斥，路径规范化/禁止包在安装目录内，可选 `.sha256`、gzip/`meta.json`/架构/完整包校验，跳过下载器和在线依赖，使用 `PACKAGE_PATH` 铺装，保留原包）；`cleanup_install_dl` 在 EXIT/INT/TERM 先冻结信号、清理半成品、终止 `_DW_ACTIVE_PID` 下载子进程并清理临时目录，INT/TERM 分别退出 130/143；`INSTALL_PARTIAL=1` 在解包前置位，解包中断同样由 `cleanup_partial_install` 清理本次铺下的文件（保留 `data/`）。`update.sh` 同样跟踪 `_DWP_ACTIVE_PID` 并在 cleanup 终止、probe 分支拆分 EXIT/INT/TERM，增加离线依赖提示分支。`uninstall.sh` 清理 `.update-tx`，包管理器回调时禁用 detach/交互询问，普通卸载同步清理 opkg/apk 登记状态（保留例外 F 的 netns cleanup）。
- 发布：`build-package.sh` 在 `pack` 之后调用 `openwrtpkg`；`release-backend.yml` 校验并上传 `.ipk/.apk/.sha256`，合并到 release 资产并写入安装包清单；`backend.yml` 语法检查覆盖 install/update。

## 21. Docker 首次安装失败清理残留容器（v0.1.512）

- `docker/install.sh` 的 `cleanup()` 在安装未完成（`complete=0`）时统一清理 `$CONFIG.tmp`；若本次已执行 `docker run` 且同名容器带当前 `$DIR` 的 `com.openbox.install-dir` 标签，则 `docker rm -f` 删除失败的新容器；覆盖安装仍先删除新容器再恢复旧容器（重连原网络、rename、按原运行状态 start）并保留原配置与数据卷；首次安装删除成功输出「新容器未完成启动，已清理失败容器；配置与数据卷保留。」。`TEMP`、`.install.lock` 清理与退出码保持原行为。

## 22. 订阅代理出口、无出口提示与预览复用（v0.1.512）

- 数据与校验：订阅记录新增 `proxyOutbound`（关闭官网直连或订阅链接直连且对应来源存在时必填，否则空串清除）；后端对创建 / 更新 / PATCH / 预览 / 登录统一解析与校验（非字符串、超 128 rune、关闭直连未选、出口不存在/停用，统一文案 `代理出口「%s」已不存在或已停用，请重新选择`）；直连开着时允许保存任意非空出口不校验存在性，粘贴来源忽略并清空 `proxyOutbound`、不要求出口，URL 来源 `directWebsite=false` 但无账号不要求出口；列表不为新记录默认补 `directNodes:true`（`directWebsite`/`directSubscription` 仍显式默认 true）；刷新 / 重建在出口缺失或已删除时给出对应提示。
- 后台拉取：`subs` 通过 `ProxySupport`（主程序装配校验与 `outboundproxy` 临时代理）在需要时把代理地址放入 context；`outboundproxy` 从运行中内核 Clash API 解析 `proxyOutbound` 当前叶子，使用 `probe.Subset` 摘出叶子及依赖启动仅监听 127.0.0.1 的临时 sing-box HTTP 代理，请求结束关闭并删除临时配置；默认订阅客户端与登录 provider 客户端按 context 代理克隆 Transport；回环主机（`localhost` / `127.0.0.0/8` / `::1`）跳过代理直接请求；实际经代理请求失败时订阅错误为 `failed to fetch subscription: <Go error>`（直连仍走 curl 错误）。登录会话持久化 `proxyOutbound`，事务写入时与订阅记录同步（`persistTx` / `updateLoginSessionProxyInTx`），会话签名与账号缓存按出口隔离，节点/节点组改名迁移订阅引用。
- 双内核路由与热更新：`core/internal/directhosts.CollectProxyRoutes` 与 `mihomo.CollectSubscriptionProxyRoutes` 从关闭直连的订阅收集链接主机与官网 `account.url`/`apiOrigin`（含 IP）；`routing.BuildRoute` 在直连规则之后写入 `domain`/`ip_cidr` → `proxyOutbound` 规则，`mihomoTargetRules` 对应生成 `DOMAIN`/无域名 `IP-CIDR` 规则；未知/内置出口跳过。`singbox/pending` 订阅指纹只在有来源记录且直连关闭时纳入直连开关 / `ProxyOutbound`（粘贴 / 无来源记录不含这些字段），`mihomo.Fingerprint`（有出口路由时）纳入摘要，待重启判断与配置变化一致。`hotswap.RuntimeRuleUpdate` / `WithRuntimeRules` / `Plan.BodyWithRuntime` 支持 sing-box runtime 规则热换代：`hotapply.SingBoxSwap` 探测 `GET /openbox/runtime` `rules>=1` 后经 `PUT /openbox/outbounds` 的 `runtime.routeRules` / `runtime.dnsRules` 在线更新并写回完整 `config.json`（失败 / 回滚恢复 runtime 规则），`applied.changed` 计出站 / 入口变化，runtime.routeRules / runtime.dnsRules 成功热换代亦各计 1（525 第二条）；热更新 `Build` 复用正式部署的 `FixProxyDetour`；配置已与当前输入一致但 `nodes` 待重启残留时调用 `RecordNodes` 清掉（规则实际变化但未走成 runtime 时不清）。
- 面板：`AddSubscriptionDialog` 仅在 `sourceMode !== paste && ((login && !directWebsite) || !directSubscription)` 时显示代理出口选择器（启用用户组 + 可选节点，`missing-label` 标注已删除出口），预览 / 登录 / 保存 / 测速 / 分享前统一校验并切回来源页签提示；直连开关改为随表单保存、移除节点直连开关；保存时非粘贴来源传 `directSubscription`（登录另传 `directWebsite`）与 `proxyOutbound`（不需要时为空串）；`SubscriptionPreviewPanel` 合并直连与出口参数并受 `beforeSourceAction` 约束；`SubscriptionCard` 在关闭直连且无 `proxyOutbound` 时显示「无出口」胶囊；`systemAlerts` 汇总未配置 / 出口失效订阅告警；`OutboundPicker` 支持缺失标签；三语补齐 512 文案并移除旧直连即时保存键。

## 23. 一次性订阅预览快照与图标填名按钮（v0.1.512，#1082）

- 预览快照：`subs.previewSnapshotCache` 是进程内缓存（15 分钟 TTL、最多 16 条，超出淘汰最早插入），保存原始解析结果 `sub.Result`、来源 / 登录 `resolved`（含 pending 会话与账号、倍率、用量）和用量；指纹 `previewFingerprint` 只覆盖来源（URL / URLs / 规范化 URL entries / trim 后 content / loginId / UA；登录来源用 loginId + 会话站点 / UA 标记）与 `directSubscription` / `proxyOutbound`（登录来源另含 `directWebsite`，普通 URL/粘贴来源忽略 `directWebsite`）；改名规则与启用前缀时的名称不参与，快照存改名前的原始结果，复用时按当前规则重新改名。`PreviewWithToken` 命中时跳过 `openProxy` / `resolveSource` / `load` 重建预览并签发新 token；`Login` 成功预览后缓存并返回 token，缓存中的 pending 会话保证后续保存仍由 `persistTx` 同事务封存密码；`Create` / `Update` 在完成代理配置校验后查快照，命中时复用原始解析结果与登录元数据（`rebuild` 接受预加载结果跳过 `load`），成功提交后 `deletePreviewSnapshot` 消费 token，校验或保存失败不消费；`Update` 仅在来源 / UA / 改名规则确实变化（或启用前缀时改名）才重建，规则未变的 PATCH 不重复拉取。`Preview` / `PreviewNodes` / `node-share` 不接 token。
- API：`POST /api/openbox/subscriptions/preview`、`POST /api/openbox/subscriptions`、`PATCH /api/openbox/subscriptions/{id}` 读取可选字符串 `previewToken`（非字符串按未传忽略，不报 400）；预览与登录响应带 `previewToken`（omitempty，UUID v4）；token 不落库，订阅列表与备份不包含。
- 面板：`OpenboxSubscriptionPreview` 增加 `previewToken` / `warning` / `degraded`；`AddSubscriptionDialog` 用 `previewSourceKey`（模式 + 去名来源 + 直连 + 代理出口）记录 `previewToken`，同 key 预览请求带 token，登录结果写入 token，保存时同 key 带 token（编辑粘贴来源且 `sourceUnchanged` 时不带），保存成功后清 token 与预览上的 token，预览失败清除同 key token。
- 图标填名：`CountrySelect` 新增 `fillName?: string`，`fillName !== undefined` 时搜索框包在 `.join.w-full` 里并追加 `btn btn-sm join-item` 按钮 `iconFillName`（`fillName.trim()` 为空时 disabled）；点击把 trim 后的名称填入 `keyword`，联网页签立即搜索（跳过 350ms 防抖），同名再次点击在联网页签重搜；接入 `RouterIdentityCard`（路由器名）、`RoutingPoliciesCard`（兜底 / 自定义站点集名）、`SiteLatencySettings`（`siteIconLabel`）、`NodeGroupsPanel`（内置 / 自定义节点组名、故障转移页签名）。三语键 `iconFillName` 对齐上游：`带入名称` / `Use name` / `帶入名稱`。

## 24. 故障转移延迟缓存失效与备用页签 30 秒复测（v0.1.513）

- 30 秒新鲜度：`failover` 在 `runRound` 的 `decide` 选出目标页签后调用 `staleTargetProbes`，按 `single`（唯一节点）、`selector`（内核当前选中节点）、`urltest`（内核当前选中成员）检查 `gr.nodes` 的 `NodeResult.At`（只看管理器自己的检测时间；内核 `/proxies` 历史是别的测速留下的，不能证明刚复测过）；超过 `backupFreshness = 30s` 或缺失时，以 `Force:true`、`critical` 优先级强制复测该节点（urltest 只 force 选中成员，不 force 全部成员），更新节点结果（`recordNode` 时间戳单调，旧结果不覆盖新结果）、重新读取 proxies、重新 `assessLanes`，并用 `snapshotDecideState` / `restoreDecideState` 回滚第一次 `decide` 的 `failStreak` / `upSince` / `primaryUpSince` / `reorder` 副作用后再次 `decide`；最多补测一次，复测失败则不切到该目标。强制通过后目标为 urltest 不再 repeat reselect，目标为 single/selector 时其它自动页签仍按上游重新评估/reselect；强制失败允许 reselect。`assessLanes` 对 urltest 在内核选中节点本轮明确失败时判 down（即使其它成员旧结果通过）。
- 时序与状态：`plan` 在整组盘点间隔未到时（如间隔内 `POST /failover/refresh`）只产出决策轮不产出探测项；手动 recheck 与复查轮（`recheckPending`）照常探测，复查轮下一轮延迟固定 10 秒。例行探测 priority 为 `background`，强制/复查为 `critical`，手动重测 `interactive`。`/failover/status` 不序列化 `recheckPending`，lane `role` 为 `primary` / `backup-N`。
- 延迟缓存失效：`latencyprobe.Scheduler.InvalidateTags(tags)` 删掉 `latest` 中成员（或命中组内成员）的共享结果，并推进这些成员的 `tagEpoch`；`Tick` 在探测前记录成员的 epoch，探测返回时 epoch 已变则丢弃该结果（不写 `latest`/延迟历史/`lastTested`）。不重置调度器自己的 `lastTested`，因此切换后不会让定时探测提前一轮（上游 526 实测一致）。`failover.Manager.ExpandTags` 把组/页签引用展开为组 tag + 页签有效节点；自动切换成功后 `Options.OnSwitched` 回调这些 tag，主程序接到 `latencyScheduler.InvalidateTags`；手动 selector 切换钩子同样展开并失效。
- 边界：多 WAN 切网清理按例外 H 不做；无新增 HTTP 端点；不改面板。

## 25. 连接页目标分流提示统一到右上角通知（v0.1.514）

- 提示通道：`ConnectionTargetRoutingDialog` 的查询结果 `incomplete` 不再在命中列表内联渲染，改为 `showNotification({ content: 'connectionTargetRoutingIncomplete', key: 'target-routing-incomplete', type: 'alert-warning' })`；查询参数变化或 watch 清理时 `dismissNotification('target-routing-incomplete')`，弹窗卸载时同时关闭 `target-routing-incomplete` 与 `target-routing-error`。查询 / 保存 / 移除失败走 `notifyError`（`raw: true`、key `target-routing-error`、`alert-error`）；保存成功或需要待重启 / 未应用时按 `connectionTargetRoutingSaved` / `connectionTargetRoutingDeferred` 弹 success / warning toast；目标连通性测速异常由 `useTargetRoutingProbe` 弹 `target-routing-test` error toast。
- 保留页内：查询中的 `connectionTargetRoutingLoading`、无命中 `connectionTargetRoutingNoMatches`、命中顺序说明 `connectionTargetRoutingMatchOrder` 与底部 `connectionTargetRoutingHint` 与上游 526 一致，仍为页内说明，不纳入 toast 收口。
- 范围：纯前端通知行为，无后端 / API / 存储变化；不改面板源码（当前实现已与上游 526 一致）。

## 26. 节点池与连接采集边界修复（v0.1.516）

- 节点池活跃边界：`subs.activePoolNodes` 对齐上游 `kernel.ActiveNodes`。按订阅记录顺序输出启用订阅节点；停用订阅的 id 先占位跳过；`loadNodesWith` 归到 `""` 分组（缺失/空 `subscriptionId`）的节点不进入活跃池；`subscriptionId` 非空但没有订阅记录的孤立节点按 `nodeOrder` 原出现顺序（剩余按 id 排序）保留。`PoolNodes`、`Catalog`、`CatalogTx` 复用同一结果；`takenTags` 也纳入非记录分组的节点，避免改名撞上孤立节点。
- reserved 非节点出站名：`nameguard.outboundOwnersWith` 从给定 `store.Backend`（支持事务 tx）读取档案/节点组，收集链式代理（启用）、目标分流策略、兜底分流、节点组与内置「直连」「拒绝」；`reservedNonNodeNamesWith` 返回名字集合。`RestoreAppend` 将 reserved 名加入占位集合，导入节点 tag 与已有节点或 reserved 名冲突时用 `unique` 追加 `-2/-3` 并计入 `Renamed`；`dedupeNodeTagsWithReserved` 提供同口径的池去重辅助（用于冲突节点 tag 与 reserved/已用 tag 后缀化）。保存/更新/刷新仍保留既有 `nameConflict` 错误文案。
- 连接采集边界：`traffic.Collector.Tick` 在读取连接增量前跳过 `len(Chains)==0 || Chains[0]==""` 的连接，仅更新其已见字节基线而不计入节点/终端/目标项与连接数；内核累计总量（含短连接）仍按计数器增量记录。`Source`/`Host` 为空的有效链连接仍归一为「未知」。`nodequality.Tick` 已跳过空 chains / 直连 / 不在目录的节点。

## 27. 故障转移内置手动页签切换与已选节点保持（v0.1.520）

- 手动页签白名单：`failover.ManualLaneInPlan(plan, tag)` 只认非 `Derived` 组中 `mode=selector` 且 `subTag == tag` 的页签；`Manager.IsManualLane` 复用同一规则。`controllerproxy` 的 PUT `/proxies/<tag>` 拦截回调先用管理器当前计划判断，未命中时依次回退 `config.meta.json` 的 `failover` 计划（`manualLaneInConfigMeta`）与节点组存储里的 `manual:true` 页签（`manualLaneInGroups`，tag 形如 `__fo:<groupID>:<laneID>`）。`__fo:reject`、自动 urltest 页签、`__uf:`、`__ob:` 仍返回 403。
- 已选节点保持与还原：手动页签 PUT 成功后 `OnSelectorSwitch` 仍通过 `SelectionsStore.SetChoice` 写入快照与待生效保护、触发 `hotSvc.Request()` 热更新；`ApplySelections` 对 `__fo:` select 组正常把选中节点放到首位，`selectors.ParseSingBox/ParseMihomo` 只跳过 `__uf:`，部署/热更新后的 `Migrate` 可恢复手动页签选中节点；`withoutInternalSelections` 只剔除 `__uf:`，保留 `__fo:` 选择。

## 28. WireGuard 分享链接解析与 PSK/MTU 适配（v0.1.520）

- 解析入口：`sub.Parse` 的 `startsWithShareLink` 识别 `wireguard://` 与 `wg://`（base64 订阅解码后同样识别）；`parseLink` 两 scheme 共用 `parseWireguard`，失败时 skipped 的 `type` 归一为 `wireguard`。私钥取最后一个 `@` 前（允许原始 `/` 等字符，`url.PathUnescape` 后 TrimSpace，必填）；主机端口取 `@` 后到第一个 `/` 前，支持 `[IPv6]:port`，端口必填 1..65535。query key 先 TrimSpace 再小写，保留同名多值。
- 字段规则：公钥按 `publickey`/`public_key`/`public-key`/`peer_public_key` 顺序取首个 TrimSpace 非空值，query 解码后的空格还原为 `+`，必填，写入 `fields.peer_public_key`；本地地址按 `address`/`ip`/`local_address`/`local-address`/`ipv6` 顺序收集，每值按 `,` 拆分、TrimSpace、跳过空项，含 `/` 用 `netip.ParsePrefix`、否则 `netip.ParseAddr`，非法值使整条链接无效，按出现顺序去重后写入 `fields.local_address`；PSK 按 `presharedkey`/`pre_shared_key`/`pre-shared-key`/`psk` 取首个非空值并还原空格为 `+`，写入 `fields.pre_shared_key`；`mtu` 仅接受 TrimSpace 后的纯数字正整数（`>0`），非法/0 忽略，写入整数 `fields.mtu`。tag 依次取 fragment、query `remarks` 首值、`remark` 首值，均为空时 `newNode` 回退 `server:port`。
- 存储与发射：`Node.Fields` 为任意 JSON map，新增字段随节点/订阅/备份/恢复/分享原样存储；`nodeidentity` 已把 `private_key`/`pre_shared_key` 视为凭据剥离，`mtu`/`reserved` 作为普通字段参与指纹。`encodeWireguard` 回编码 `address`/`mtu`/`presharedkey`/`publickey`（query 按 key 排序，mtu 仅正整数）；Clash 解析读 `mtu`；sing-box endpoint 解析复制 `mtu`；`emit.EmitEndpoint` 在 `fields.mtu` truthy 且有限时按 JS Number 语义写入 endpoint `mtu`；Mihomo `wireguard()` 透传 `mtu`；公开分享 `buildWireguardEndpoint` 在 `mtu` 为正整数时写入 endpoint `mtu`（与上游 `emitSingboxEndpoint` 的 `asExactInt > 0` 口径一致）。上游 520/526 未在解析或内核输出中处理 `reserved`，本项保持严格对齐。

## 29. 非本机私网 CIDR 分流与 TUN 排除挖洞（v0.1.520）

- 统一计算：`core/internal/routing/private_punch.go` 的 `privatePolicyPunchCIDRs(routing, localSubnets)` 先按顺序收集启用策略的 `targetOverrides` IP 目标（本地 `{target,policyId}` 经 `IPAddr()` 推成 /32 或 /128，仅纳入 `ActivePolicies` 存在的 `policyId`）与 `activePolicies[].ipCidr`；候选解析为前缀（裸 IP 补全、网段规整），仅保留与私网段 `10.0.0.0/8`、`100.64.0.0/10`、`172.16.0.0/12`、`192.168.0.0/16`、`fc00::/7` 重叠的完整候选；用 `ipx.SubtractCidrs` 从每个候选中减去受保护段（`localSubnets`、`172.19.0.0/30`、`fdfe:dcba:9876::/126`、`127.0.0.0/8`、`169.254.0.0/16`、`::1/128`、`fe80::/10`，并按 #1116 额外保护组播 `224.0.0.0/4`、`ff00::/8`），按候选顺序深度优先拆分、去重保序。
- 三处消费：`BuildRoute` 在 punch 非空时把 `ip_is_private` 直连写为 logical AND `[{ip_is_private:true},{ip_cidr:punch,invert:true}]`；`MihomoTargetRules` 由 `routing` + `localSubnets` 计算同一 punch，把内网直连规则写为 `AND,((GEOIP,lan,no-resolve),(NOT,((IP-CIDR,c,no-resolve)))...),DIRECT`；`configDetailed` 把 punch 追加进 TUN `route_exclude_address` 的 holes，再与基础排除表相减（`PrivatePolicyPunchCIDRs` 导出给 config 装配）。本机 LAN/TUN/回环/链路本地/组播始终留在保护侧，不被策略私网段挖走。
- 后端装配：`mihomo.BuildInput.LocalSubnets`（kernelgen 从 `system.LocalSubnets` 注入）经 `RulesInput.LocalSubnets` 传给 core `mihomoTargetRules`，并纳入规则缓存键；删除旧 `policyDirectPunchCIDRs`/`intersectRanges`/`PolicyDirectCIDRs` 与 `buildconfig.go` 中仅为旧 punch 服务的 `NormalizeRouting` 调用。`normalizeRouting` 的输出形状与路由指纹不变。
- 金标准：`route_golden.json` 207 条 `buildRoute` 与 `config_golden.json` 99 条期望按 520 行为更新（只改 `ip_is_private` 规则与 `route_exclude_address`，由独立 Node 前缀运算脚本计算并核对）。

## 30. Clash 订阅导入 MASQUE 节点与 Mihomo 适配（v0.1.521）

- 解析与校验：`backend/internal/sub/masque.go` 的 `clashMasque` 按上游 `parseClashNode` 的 masque 分支处理字段：`private-key`/`public-key` 必填标准 Base64（trim 后保留原文）；`port` 整数 1..65535；`network` trim 后小写仅允许 `h3-l4proxy`（空=默认；`h3`/`h3-l4-proxy` 均报 `invalid masque network`）；`ip` 仅 IPv4 地址/CIDR、`ipv6` 仅 IPv6 地址/CIDR，非 `h3-l4proxy` 时二者至少一项；`uri`、`sni`（`SanitizeTLSServerName`）、`mtu>0`、`udp`、`handshake_timeout>=0`、`skip_cert_verify`、`name_cert_verify`（string）、`congestion_controller`、`cwnd>=0`、`bbr_profile`、`ip_stack`（map/string 递归清洗、键小写匹配 `^[a-zA-Z0-9_-]+$`、拒原型键、最多 4 层；运行时非空字符串报 `'ip-stack' expected a map, got 'string'`，map.mode 仅 auto/gvisor/mips 不区分大小写，错误为 mihomo 日志形态）、`remote_dns_resolve`、`dns`（string 或字符串列表，trim/去空）。校验顺序：base64 格式与字段校验 → ip-stack 运行时校验 → 私钥 `x509.ParseECPrivateKey`/公钥 `x509.ParsePKIXPublicKey` 并断言 `*ecdsa.PublicKey`（不校验配对；失败按 mihomo 日志形态 `time="…" level=error msg="proxy 0: …"`）。失败按 `ReasonInvalid` 记录上游同款 detail 文案。
- Mihomo 与 Clash 输出：`core/internal/mihomo/masque.go` 的 `masqueProxy` 输出 `type: masque`、必填 `private-key`/`public-key`（缺失返回上游原文 `节点「<tag>」的 MASQUE private-key/public-key 暂不支持 mihomo`）、可选 `network`/`ip`/`ipv6`/`uri`/`sni`/`mtu`/`handshake-timeout`/`skip-cert-verify`/`name-cert-verify`/`congestion-controller`/`cwnd`/`bbr-profile`/`ip-stack`/`remote-dns-resolve`/`dns` 与 `dialer-proxy`；默认 `udp: true`，`h3-l4proxy` 删除 `udp`。`subshare/public.go` 的 `clashProxy` 按上游 `ToClashProxy` 导出 MASQUE 连字符字段（含 526 对 `name_cert_verify` 只识别 bool 的现状）。
- 仅 Mihomo 节点与 sing-box：`core/internal/emit/mihomo_only.go` 提供 `IsMihomoOnlyNode`/`SingBoxNodes`（snell/mieru/masque、vless encryption、anytls shadow-tls/restls/jls）；`configDetailed` 过滤节点与链式节点后再生成 sing-box 出站/节点组/直连主机；backend sing-box `Generator` 与 `subshare.buildSingBox` 同样跳过这些节点；`sub/nodekind.go` 提供后端共用判定。`sub.EncodeLink` 对 masque 返回「MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出」。

## 31. 订阅 MAX= 元数据行与多 UA 空响应诊断排序（v0.1.521）

- 元数据行与 scheme：`sub/parse.go` 的 `isShadowrocketMetaLine` 判断 `(?i)^(STATUS|REMARKS|MAX)=` 且整行不含 `://`；`startsWithShareLink` 与 `parseLinks` 均跳过，使首行元数据不阻断分享链接识别、正文元数据不进入 skipped。`sub/links.go` 的 `validShareScheme` 按 `^[a-zA-Z][a-zA-Z0-9+.-]*$` 校验 `://` 前 scheme，非法时按 `ReasonInvalid` 且 `Type:""` 记录，不再按未知协议记 `unsupported-type`。
- UA 与拉取状态：`sub.SubscriptionUserAgents` 对齐上游 526 的 8 个 UA（`clash.meta/1.19.20`、`clash-verge/v2.4.5`、`ClashMetaForAndroid/2.11.14`、`mihomo/1.19.20`、`clash-verge-rev/2.4.5`、`sing-box/1.14.4`、`Shadowrocket/2680`、`Open-Box/1.0`）。`sub.FetchError` 新增 `StatusCode`，仅 HTTP 非 2xx 填写，保留原 `Msg`/`Error()` 文案；`fetchErrorStatus` 同时兼容测试/自定义 Fetcher 的 `HTTP 403` 文本。
- 空结果评分：`subs/fetch_diag.go` 的 `parsedDiagnosticRank(format, skipped, bodyEmpty)` 对齐上游 `parsedDiagnosticRank`：识别成功格式且 skipped>0 = 3，识别成功 = 2，空/`unknown` 且正文非空 = 1，空/`unknown` 且正文 TrimSpace 后为空 = 0；`fetchAndParse` 用 `emptyDiagnostic` 保存最高分结果（同分保留先尝试的 UA）及正文是否为空，`sub.ErrEmpty`/`sub.ErrUnrecognized` 映射为 `unknown` 诊断，识别格式零节点用 `describeEmpty` 生成文案并以 `*sub.FetchError` 返回（API 预览/刷新 400）。
- 最终错误与拒绝聚合：`fetchAndParse` 在全部失败后依次选择最佳非空正文空诊断 → 结构性解析错误 → 传输错误 → HTTP 状态聚合 → 最佳空正文空诊断；HTTP 非 2xx 记录状态码与 UA，429 立即停止，其余继续换 UA。`describeRejection` 对齐 526：首次 429 返回限流文案；否则状态码去重剔除 429、升序、`HTTP ` 前缀 + ` / ` 连接；全部 401/403/404/410 走机场拒绝文案，全部 >=500 走服务器出错文案，其余走通用拒绝文案，尝试次数用去重后的实际拒绝 UA 数。`describeEmpty`/`sub.ErrUnrecognized` 对空/`unknown` 格式返回 526 长文案（含网页订阅认证与同一出口 IP 提示）；已识别格式的「一个节点都没有 / 节点都用不了」文案保持原口径。
- 边界：本地没有上游 Go HTTP 失败后的系统 curl 回退链路，因此纯 HTTP 失败请求次数较少（最终状态码与错误文案一致）；不新增 HTTP 端点，不改面板；不改 `subscription-userinfo` 头解析；不扩大 `detectFormat` 的 32 行扫描/HTML 判断差异。

## 32. 手动测速与解锁出口协调 + 直连应答表满修复（v0.1.522）

- 出口协调：新增 `internal/egresscoord`。`ResourceSet` 规整去空白/空指纹/重复指纹，`WANInterface` 为空回落 `default-wan`；资源重叠按 WAN 相同或指纹交集判断。活动类型 `bandwidth_manual`/`bandwidth_bg` 属于带宽域，`unlock_manual`/`unlock_bg` 属于解锁域；同域可并行，跨域重叠时后台 `TryAcquire` 失败，前台可抢占后台（置 `interfered` 并在锁外调用其 `cancelPreempt`），前台对前台冲突。`AcquireForeground` 通过 `NotifyCh`/定时器等待释放，超时返回 `ErrManualConflict`（原文 `manual probe already owns this egress`），ctx 取消返回 ctx 错误；`Release` 幂等删除活动占用并关闭/替换通知 channel。nil Tracker 按无协调放行，兼容既有单测。
- 解锁接线：`nodeunlock.Service.Query` 在缓存/并发去重前以 `unlock_manual` 前台获取 claim（默认等待 500ms，`EgressWait` 可测试覆盖），defer Release；冲突返回 `ErrEgressConflict`，ctx 取消返回 `ErrEgressCanceled`。`QueryPlatforms` 以 `unlock_bg` 后台 TryAcquire 并传可取消 ctx，获取失败返回 `ErrEgressBusy`，被抢占返回 `ErrEgressPreempted`。`Scheduler` 在节点前检查 Tracker 前台占用与 `ForegroundPending`（手动带宽队列非空）并让路，被抢占/让路不写失败项/不推进运行 meta，置 `backgroundYielded` 后由 tick 在解除阻塞时自动续跑；`UnlockBatchRunner` 接入同一 Tracker/ForegroundPending 并在 `BatchItem.Yielded` 返回让路原因，不写账本。`api/nodeinfo.unlock` 将 `ErrEgressConflict` 映射为 HTTP 409 `同一出口正在测速，请稍后重试`，`ErrEgressCanceled` 映射为 HTTP 408 `请求已取消`，其余既有错误映射不变。
- 带宽接线：`bandwidth.Service` 注入 Tracker 与 Fingerprint。`RunOnce` 手动项先 `TryAcquire("bandwidth_manual")`，失败调用 `AcquireForeground` 等待 500ms；后台项 `TryAcquire("bandwidth_bg", cancel)` 并传取消 ctx；冲突/被抢占把原 `queueItem` 放回队列（不覆盖期间新请求）、不记录失败样本也不触发限流暂缓；`HasPendingManual` 供调度器让路判断，`Loop` 在待测手动项且仍有活动占用时等待 `NotifyCh` 提前重试。队列 API 无响应变化。
- 主程序：`main.go` 创建共享 `egresscoord.Tracker` 注入解锁 Service、Scheduler 与带宽 Service，并把 `bandwidthSvc.HasPendingManual` 作为 `SchedulerOptions.ForegroundPending`；`Fingerprint` 复用 `unlockW.fingerprintByTag`，单 WAN 下所有节点默认共享 `default-wan`。
- 内核直连应答：同步上游 sing-box 522 的 `openbox_pkg.go`、`openbox_pkg_directanswer_linux.go`、`openbox_direct_answer_test.go` 及新增 nftables `OpenBoxLookupSetElement`（单 key `NFT_MSG_GETSETELEM`、无额外 ACK、deadline）与测试。租约窗口按 TTL 计算 `writeTimeout`/`minRemaining`（长 TTL 加 1m–15m slack，封顶 24h；24h 时 minRemaining=max(base/2,rawTTL)），同批重复地址取最大 TTL；最小堆惰性过期、超过 100000 原地重建；容量 50000 满时在写锁内挑最早到期且不在本批的地址放入同一事务的 `evict` 删除，失败恢复堆，无槽返回 `no available direct answer slot`；Linux 写失败仅当错误全为缺失类且删除数 ≤256 时，用 250ms 总 deadline 逐 key 确认缺失，保留仍存在的删除/续期后重开集合同事务重试；nftables 连接使用 2s socket deadline，避免丢 ACK 永久锁死 DNS writer。
- 锁与发布：sing-box 补丁集修订号升 `1.14.4-openbox-70`，`kernels.lock.json` 更新补丁集 `b369700a…` 与确定性整树 `sing-box-1.14.4-openbox-70-source.tar.gz`（`3301dac7…`）；`prepare-source.sh` 将 lookup 源码/测试拷入 `third_party/nftables-patched` 并把 `DirectAnswerLookup` 纳入 Linux 测试过滤。推送后由 `publish-kernel-sources` 上传新资产，`verify-replay.sh` 按锁校验。mihomo 未改。

## 33. 停用订阅在代理页隐藏与启用订阅统计（v0.1.525）

- 启用列表：`panel/src/store/openboxSubscriptions.ts` 在完整 `openboxSubscriptions` 之外导出 `openboxSubscriptionsEnabled = computed(() => openboxSubscriptions.value.filter((sub) => sub.enabled !== false))`，缺省视为启用；设置 → 订阅管理继续使用完整列表显示停用项并提供既有启用开关。
- 批量刷新：`refreshAllOpenboxSubscriptions` 取启用订阅快照，无启用项直接返回；逐条串行刷新前再次检查该 id 仍在启用列表中，期间被停用的订阅跳过；本地既有逐条错误/汇总提示与刷新后重载逻辑不变。
- 代理页：`ProxiesPage.vue` 的订阅页签列数、`maxTotal`、卡片列表与空状态均改用启用订阅；空状态在存在原始订阅但启用为空时渲染跳转 `设置 → 订阅管理`（`SETTINGS_TAB.subscriptions`）的 `RouterLink`，原始订阅也为空时保留原空提示。`getRenderGroups` 的 `PROVIDER` 分支与自动刷新调度候选改用启用订阅名。
- 工具栏与测速：`ProxiesCtrl.tsx` 订阅页签计数用启用订阅数；「全部刷新」无启用订阅时禁用；「全部测速」在订阅页签且无启用订阅节点时禁用，订阅页签改调 `proxyNodesLatencyTest('all', enabledSubscriptionNodeNames, {displayName: t('subscriptions')})`，其它页签保持 `allProxiesLatencyTest()`。`composables/proxies.ts` 的 `enabledSubscriptionNodeNames` 以启用订阅名集合过滤 `availableNodes`，排除链式等无订阅节点，供订阅页签全部测速与自动刷新调度共用。
- 边界：仅 v0.1.525 第一条；后端、HTTP 端点、内核与订阅管理页未改；不纳入 525 其余两条与上游 MarketLink 促销。验证：`panel` type-check/build、源码/产物静态断言、`.5` 526 与 `.6` 临时新 dist 的真机 CDP 对照（隐藏/计数、批量刷新仅启用、测速仅启用节点、全停用管理入口与设置重新启用），测后两机基线已恢复校验。

## 34. Sing-Box 闲置节点专用 DNS 退役与规则热加载（v0.1.525 第二条）

- 退役方向判断：`singbox/nodedns.go` 以 `subs.ValidateNodeDNS` + `coreNodeDNS` 规范化每份启用订阅 nodeDns 后取 sha256 身份并去重；`Generator.Fingerprint` 在原因/明细指纹外写入 `meta:node_dns_resolvers` 当前集合。`Applied` 保存的该元数据代表部署态内核进程仍保留的解析器集合；`Pending` 只在当前集合⊆保留集合时抑制 `dns_node_resolver` 明细（Sing-Box 限定：`main.go` 注入 `kernelOf` 判断，Mihomo 路径不启用），新增/变更解析器仍报明细并同时追加 `dns` 原因（reasons 顺序 dns、nodes、route、inbounds、system）。`RecordNodes` 在新解析器未进内核前不把 nodes 记成已应用，允许时同步更新 `dns_node_resolver`；`detailSchemeVersion` 3→4，旧记录由启动 `AdoptBaseline` 重记基线。
- 配置级比较：新增 `hotswap/nodedns.go` 的 `WithoutRetiredNodeDNS`/`MissingDeployedDNSResolvers`/`NodeDNSServersChanged`：部署态存在、fresh 已无且不被 fresh 引用的 `dns-sub-*`（含 `-bootstrap`，归一 `__alt`）视为退役，仅用于比较和 gate；`ConfigRestartKeys`/`RuntimeRuleUpdate` 用清理后的部署态副本比较。`hotswap/runtimecompare.go` 进一步允许 runtime 规则热换代忽略被移除的 `route.rule_set` 定义（fresh 引用的每个定义仍须在部署态存在且一致，新增/改写定义仍拦）与 `inbounds` 的 nativeBypass 派生集合字段变化；写回仍以 deployed 为基底保留旧 `dns.servers`/rule_set/inbounds，供同进程重新启用相同解析器直接复用。
- 热应用接线：`hotapply.SingBoxSwap` 在生成 fresh 后执行配置级 `NodeDNSServersChanged` guard（命中返回 `dns-infrastructure` + 原节点 DNS 文案）；runtime.routeRules/dnsRules 成功后通过可选 `RuntimeRulesTracker` 调用 `Applied.RecordRuntimeRules` 清对应 route/dns 待重启组及明细；`Result.Changed` 计入 runtime route/dns 各 1（与 526 实测一致）。`subs.Update` 对启用订阅 nodeDns 变化返回 `changed=true` 以触发同步热应用；`api/subscriptions` 的 `applied` 输出可选 `reason` 与 pending 时的 `pendingRestart.details`，并由 main 注入 `pendingRestartDetails`。
- 边界与验证：仅 525 第二条；不纳入 525 第三条与其它条目；不改 core/sing-box/panel，无新增路由。本地单测覆盖退役/共享解析器/新解析器/完整部署重置/Mihomo 不启用/RecordNodes guard/RecordRuntimeRules、配置级比较与 hot apply guard、nodeDns PATCH changed 与 applied 字段；真机 `.5` 526 vs `.6` 临时构建对照 6 步（PATCH 新解析器、停用、同进程重启用、停用后规则切换、完整部署、部署后重启用）逐项一致，测后恢复两机基线并校验哈希/API/`pendingRestart=false`/内核运行。

## 35. 批量刷新按最后内核状态提示（v0.1.525 第三条）

- 数据流：批量刷新逐条串行调用 `refreshSubscription`，只记录最后一次带 `applied.pendingRestart` 的 `applied`（`pending:false` 也覆盖，避免先前 true 残留）。最终 `notifySubscriptionSaved` 先把 `applied.pendingRestart` 经 `kernelService.applyPendingRestartToServiceStatus` 直接写入共享 `serviceStatus`（归一 `pending`/`reasons`，`details` 仅在为数组时覆盖），因此侧栏重启按钮与待重启签名立即反映最终内核状态，不必等异步刷新。
- 提示规则：`changed && pendingRestart.pending` 先调用 `showRestartPendingToast(i18n.global.t)`：按 `restartPendingSignature` 与 `reasons/details` 文案显示 `key=restart-pending` 的标准待重启提示并记录 `shownRestartPendingSignature`；返回 true 时不再显示订阅专用警告，仅当无签名（例如内核未运行）时回退 `subscriptionRefreshedRestartRequired`/`subscriptionSavedRestartRequired`（同 key）。无待重启的成功提示用 `key=subscription-saved`；降级/未变化文案保持原样。共享 watcher 在签名为空时清空已显示标记并 `dismissNotification('restart-pending')`，相同签名或已直接显示的签名跳过，避免重复刷新与过期提示残留。
- 边界与验证：仅改 `panel/src/composables/kernelService.ts`、`panel/src/store/openboxSubscriptions.ts`、`panel/src/api/openbox.ts`；后端/内核/HTTP 路由/三语键未改。`npm run type-check`、`npm run build`（630 .gz）、源码/产物静态断言 11 项、`git diff --check` 通过；真机 `.5` 526 与 `.6` 临时新 dist 的 Edge CDP 3 场景（批量 true→false、false→true 带明细、内核停用回退）提示/侧栏/刷新调用一致，测后恢复 `.6` 原 dist 并校验两机哈希与 API 基线。

## 36. 面板持久化存储与背景图可靠性（v0.1.512 #1083）

- 启动时序：`main.ts` 的 `bootstrap()` 先 `loadSharedRuntimeModules()` 并行导入 `@/store/settings`、`@/store/proxies`、`@/store/connections`、`@/store/logs`、`@/composables/siteLatency`、`@/helper/indexeddb`，复现上游入口静态导入 `runtime-streams` 的求值时机（`useStorage` 默认值先于持久化初始化写入 localStorage）；`@/helper/autoImportSettings` 不提前导入，仍在 App 挂载（suppression 内）时初始化 `config/auto-import-settings`/`config/import-settings-url`。随后 `cleanupLegacyServiceWorkers` → `initializeServerAuthState`（`serverAuthVerified` 区分服务端已验证/未验证）→ `initializePersistentStorage` → `runWithPersistentStorageTrackingSuppressed` 内动态导入 dayjs/App/i18n/router 并挂载。
- 同步协议：白名单 `MANAGED_STORAGE_KEYS`（上游 99 键 + 本地 `config/speedtest-expected-status`）过滤本地与远端快照。启动 `GET /api/storage`（`cache:'no-store'`）：远端非空合并过滤后写回本地；远端空且本地非空整份 `PUT` 过滤快照；远端空且本地为空不写；远端失败且本地为空置 `hydrationPending=true`，安装 `Storage.prototype` patch 收集后续 set/remove 并在恢复后合并水合、`replaceLocalSnapshot(..., true)` 派发 StorageEvent、再 `PUT` 过滤快照；远端失败但本地非空保留本地稍后同步。认证未验证（`serverAuthVerified=false` 或遗留 auth 键）时不发请求、不装 patch、不写 pending。
- 增量写回与离线队列：本地写入 400ms debounce 后 `PATCH /api/storage` 仅提交变更键，404/405/501 回退整份 `PUT` 过滤快照；待同步队列持久化在 `openbox-storage-pending-v2`（记录 set/remove，兼容清理旧 `openbox-storage-pending`）跨刷新/重启保留；失败按 `[3000,10000,30000,60000]ms` 退避重试，`online`/`visibilitychange`/`pagehide`/`beforeunload` 立即 flush（`keepalive`）。`installStoragePatch` 包装 `Storage.prototype.setItem/removeItem/clear`，仅处理 `this===localStorage`、白名单键且非 suppression 的写入；pending 写入/清理由同一任务串行化。
- 背景图：`indexeddb.ts` 的 `useIndexedDB` 缓存打开 Promise 且失败重置可重试，事务在 `oncomplete` resolve、`onabort` reject。`saveBase64ToServer` 非 2xx 解析 `{message}` 或 `HTTP <status>` 抛错；`saveBase64ToIndexedDB` 先 `await saveBase64ToServer` 再写 IDB；`getBase64FromIndexedDB(signal)` 服务端优先（`cache:'no-store'` + `signal`），abort 返回空，远端有值回写 IDB，空值 `clear()` 并返回空，非 abort 异常回退 IDB；`deleteBase64FromIndexedDB` 先清 IDB 再 best-effort DELETE。背景 `watch` 仅 local 模式加载，`AbortController` + `onCleanup` 中止在途请求。`ZashboardSettings.vue` 上传失败 `showNotification`（`key:'panel-background-save'`、`type:'alert-error'`、`content:'backgroundImageSaveFailed'`，三语含 `{message}`）且不更新本地背景地址；成功才设置 `local-image-<ts>`。
- 边界与验证：仅 #1083；后端/内核/HTTP 路由未改；本地既有 `config/proxy-sort-type-default-fixed` 保持不同步。`npm run type-check`、`npm run build`（635 .gz）、静态断言 13 项、`git diff --check` 通过；真机 `.5` 526 vs `.6` 临时新 dist 的 Edge CDP 7 场景归一化一致，测后恢复 `.6` 原 dist 并校验两机哈希与 API 基线（`bad 0`）。

## 37. 路由对比页请求错误统一右上角通知（v0.1.512）

- 通知通道：`RouteComparison.vue` 的规则查询（`runRule`）与实际路由测试（`runActual`）失败时，除保留站点 pill「查询失败」外，调用 `showNotification({ content, key, type: 'alert-error', raw: true })`：`content` 已由 `t()` 翻译（规则查询为 `penetrationQueryFailed`，实际测试为后端 message，空 message 兜底 `routeCmpPillFailed`），`raw:true` 按纯文本渲染；两枚固定 key `route-comparison-rule-error` / `route-comparison-actual-error` 让重复失败只替换同一条（默认 3s 超时）。
- 清理时机：规则查询与实际测试开始时先 `dismissNotification`；成功响应后再次关闭；`switchMode`、`props.target` watcher（清 `ruleError`）、`[props.target, props.port]` watcher（清 `actualError`）与 `onBeforeUnmount` 同步关闭对应通知，避免输入/测法切换或离页后残留旧错误提示。
- 展示：⑤ 出口站错误分支不再内联 `text-error` 原文，只显示「—」（`placeholderText` 在实际测试出错时同为「—」）；徽章/ pill 仍显示「查询失败」。三语无需新增 key。
- 边界与验证：仅改 `panel/src/components/rules/RouteComparison.vue`；后端/内核/HTTP 路由/三语未改。`npm run type-check`、`npm run build`（635 .gz）、静态断言 12 项、`git diff --check` 通过；真机 `.5` 526 vs `.6` 临时新 dist 的 Edge CDP 8 场景在 sing-box 与 mihomo 下 toast 行为、内联「—」与徽章逐项一致，测后恢复 `.6` 基线 dist 并校验两机哈希/API 基线（`bad 0`）。

## 38. 目标分流页首次进入列表空白与策略顺序保存队列（v0.1.515 #1107/#1110）

- 首次进入不再空白：`RoutingPoliciesCard.vue` 的队列状态（`confirmedPolicies`/`policySaveGeneration`/`policySaveQueue`/`policySaving`/`pendingPolicySave`）全部声明在 `watch(policies, …, { immediate: true, deep: true })` 之前，避免 v0.1.514 的 TDZ 报错；immediate watch 只读已有 `profile.routing.policies`，不改写档案，既有配置原样渲染。
- 保存串行与回滚：`watch(policies)` 用 `samePolicyMeta`(id/name/enabled/default) 命中 `policySaveQueue` 视为自己的保存回显（`splice(0, hit+1)`，仅在队列空闲且无待保存时同步行）；保存中外部改档案则 `policySaveGeneration += 1` 并清空待保存与队列；否则无待保存时把行同步成档案值。拖拽结束 `onPolicyDragEnd`：`saving` 忙回确认顺序，`!policySaving && samePolicyIds` 视为没变化不发请求，否则 `pendingPolicySave = next` 并启动 `runPolicySaveQueue`。队列循环出队→入队列→`await persist(next)`→代际未变才更新 `confirmedPolicies`；失败且没有更新的待保存、代际未变时回滚 `rows` 并弹带 `key: 'routing-policy-order-save'` 的 `routingSaveFailed`；`finally` 结束若行与确认顺序不一致再回滚。
- 守卫：`toggleEnabled`/`saveDraft`/`askDelete`/`confirmDelete` 在 `saving || policySaving` 时直接返回，避免队列保存期间重入。
- 边界与验证：仅改 `panel/src/components/routing/RoutingPoliciesCard.vue`；三语/后端/HTTP 路由未改。`npm run type-check`、`npm run build`（635 .gz）、静态断言 11 项、`git diff --check` 通过；真机 `.5` 526 vs `.6` 临时新 dist 的 Edge CDP 场景（首次进入 12 条既有站点集、reload、慢保存连续拖拽 2 次串行、失败回滚 + toast、保存中 toggle 不重入、档案不变）逐项一致，测后恢复 `.6` 基线 dist 并校验两机哈希/API 基线（`bad 0`）。

## 39. 面板后台标签页测速、连接路由查询取消与热应用告警（v0.1.515）

- 连接页按分流查询（`panel/src/store/connectionGroups.ts`）：`ROUTING_LOOKUP_CACHE_MAX=500`、`ROUTING_LOOKUP_CACHE_TTL=5min`、`ROUTING_LOOKUP_RETRY_MS=15s`、`ROUTING_LOOKUP_TIMEOUT_MS=15s`、`ROUTING_LOOKUP_PENDING_SLACK=64`、并发 2；host→结果 LRU 缓存、host→失败时间（15s 内不重发）、`settled` 集合、`pending` 令牌、`inFlight` 每 host 独立 `AbortController`+定时器（超时 `abort(new DOMException(..., 'TimeoutError'))`）；watch 依赖 `[expandedRoutingKey, routingLookupTick, routingHostsKey, routingLookupRetryTick]`，重查 tick 清缓存与失败表，换 key 取消全部在途、`clearQueue` 并清空 `settled`/`pending`/结果，host 离开集合取消该 host 在途并删结果，`pendingCount > hosts.size + 64` 清队，失败按 15s 定时 tick 重试（有等待者才排定时器）。
- 展开顺序稳定：`createStableSeen(source, getKey, active)` 维护 `seen`（顺序）与 `missingAt`（60s TTL，上限 128，超过从最旧缺项删）；`watch([active, () => active() === null ? undefined : source()], …, { flush: 'sync', immediate: true })`，active 变即清两表，列表回来时仍按原位置；`stableGroupKey = (expandedGroup || connectionDetailModalShow) ? connectionGroupMode : null`，`stableSubgroups` 的 active 为 `expandedSubgroupId ? expandedId : null`；`connectionGroupItems` 遍历 `stableSubgroups`。
- 链速共享：`panel/src/store/connections.ts` 新增 `chainDownloadSpeed` computed（`connections` 里 `downloadSpeed` 非 0 的连接，按 `chains` 去重后累计）；`FailoverLaneDetail`、`ProxyChainLayers`（upstream/target）、`ProxyEmbeddedGroup` 改读 `chainDownloadSpeed.value.get(name) ?? 0`，不再各自 filter+reduce。
- sing-box 自动择优组 stale 修复（`panel/src/store/proxies.ts`）：`isUrlTestGroupStale` 顶部 `if (!isSingBox.value) return false`；`staleRepairQueue` / `staleRepairDone`（{at,node,configGen}）/ `staleRepairRunning` / `staleRepairCurrent` / `staleRepairConfigGen` / `staleRepairQueueGen`；`resetStaleRepair()` 由 `openbox:settings-saved` 与 `watch(isSingBox)`（false 时）触发；`staleRepairSnapshot` 需 isSingBox+代际一致+组在列表+stale 且取 `now`；`staleRepairFresh` 同 node/代际且未见超过组 interval；`runStaleRepairQueue` 单跑 while：每批首测前 syncLatencyHistory，循环中断点均校验代际/`document.hidden`（隐藏清队）；测速 `fetchProxyGroupLatencyAPI(name, getTestUrl(name), Math.max(1000, speedtestTimeout), { force:false, priority:'background' })`；每批有成功且代际未变才 syncLatencyHistory + fetchProxies；`repairStaleUrlTestGroups({enqueue?})` 先按代际/列表/stale 剪枝，`enqueue === false` 或隐藏时只剪枝不入队，入队去重（与 current 相同或 fresh 或已排队同 node 跳过）。
- 解锁调度状态 store（`panel/src/store/unlockSchedule.ts`）：`unlockScheduleStatus`/`unlockScheduleError`/`unlockScheduleErrorText`；`subscribers` 引用计数、`pollTimer`、`inflight`+`requestSeq`、`lastFetchedAt`、`hasFetchedOk`；`POLL_RUNNING_MS=3000`（running）/`POLL_IDLE_MS=30000`/`POLL_MIN_MS=2000`；`subscribeUnlockSchedule()` 首订阅挂 `visibilitychange` 且仅在可见时立即刷新（或按 age 排下一次），退订清零时清定时器/解绑/`notifyHotApply(null)`；`refreshUnlockScheduleStatus({force})` 非 force 复用 inflight、序号只让最新结果写状态；可见性变化时隐藏即暂停、可见按 age 立即刷新或排剩余时间；`openbox:settings-saved` 置 `lastFetchedAt=0` 并可见时 force 刷新。`notifyHotApply`：`subscribers>0 && active && hotApplyPending && state∈{metadata_unavailable,failed}` 时按 `state:lastError` 去重弹 `alert-warning`（key `openbox-unlock-hot-apply-pending`，timeout 8000，content 四选一：unlockHotApplyMetaUnavailable[WithReason]/unlockHotApplyFailed[WithReason]，params `{message}`），条件不满足即 dismiss 同 key；`runUnlockScheduleNow(force=true)` = runUnlockSchedule + force refresh。
- 接线：`UnlockScheduleCard.vue` 改用 store（`status` 别名、`loadError` computed、`subscribeUnlockSchedule` onMounted/退订 onBeforeUnmount、`runUnlockScheduleNow(true)`、保存后 force 刷新；模板 blocked 判定改 `blocked_no_match`）；`systemAlerts.ts` AlertInputs 加 `unlockScheduleStatus?` 并追加 4 条告警（unlock-blocked-no-match error / unlock-blocked-untested / unlock-correlated-hold / unlock-hot-apply-pending，含 detail 的 WithReason 与 suggestion 选择），`KernelServiceCard.vue` 的 `loadAlertSources` 增拉 `fetchUnlockScheduleStatus()` 传入；三语（zh/zh-tw/en）各补 22 键（526 原文）；`api/openbox.ts` 策略状态类型改 `blocked_no_match`。
- 后端：`backend/internal/nodeunlock/scheduler.go` `ComputePoliciesStatus` 无匹配且无未测时 `Status = "blocked_no_match"`（原 `blocked`）；`unlock_reliability_test.go` 新增 `TestComputePoliciesBlockedNoMatchStatus`。
- 边界与验证：不改多 WAN（H）与其它 514–526 条目；未增其它三语 key。`npm run type-check`、`npm run build`（36.12s，635 个 .gz）、`check515rt.mjs` 17 项、backend 三包 go test、`git diff --check` 通过；真机 `.5` 526 vs `.6` 临时新 dist 的 Edge CDP 场景（4 组状态下的 toast 文案/类型、铃铛 4 条告警/1 条 MetaDetail、基线无告警、running 轮询节奏、隐藏暂停 0 次、可见立即 +1）逐项一致，测后恢复 `.6` 基线 dist 并校验两机哈希与 API 基线（`bad 0`）。补充真机对照（同 `.6` 临时新 dist，测后 `bad 0` 恢复）：按分流查询挂起响应验证并发 2/放行后续发、每 host 一次、重展开缓存 0 请求、500 后 15s 退避（15065/15073ms）、15s abort（ERR_ABORTED）后再 ~15s 重试；伪造 connections WS 验证展开冻结（a,b,c 不随实时 b,a,c 变）、缺项 60s 内回原位、>60s 回末尾 a,c,b（两机 steps 相等）；mock 失效 urltest 组验证 sync→`/group/stale-1/delay?…force=false&priority=background`→sync+refetch、同节点节流、两组单跑、hidden 清队、可见+版本变化只补未测组、node 变重新补测、settings-saved 全部重置、mihomo 不触发；伪造 chains 验证嵌入组 6.5 kB/s（去重后 6500B）与 ProxyChainLayers 前置 4.5 kB/s / 目标 5 kB/s。`FailoverLaneDetail` 无故障转移组未能在真机触发（仅静态断言同一 helper）。


## 40. 节点批量测速增量历史、严格单调版本、延迟轮询竞态与 IPv6 检测状态残留（v0.1.516）

- 后端版本与增量：`internal/latencyhistory` 的写入统一走 `mutateEx`（`next = now().UnixMilli()`，`next <= f.UpdatedAt` 时 `next = f.UpdatedAt + 1`）保证 `updatedAt` 严格单调；新增 `RecordWithInfo(ctx, items)` 返回 `Recorded{History, Changed, PreviousUpdatedAt, UpdatedAt}`，`Changed` 只收本次 `merge` 真正改到的名字。`internal/api/latency` 的 `nodesReq` 增加 `historyScope`，`record()` 返回 `recordOutcome`；`addRecorded(out, rec, scope)`：`batch` 写 `history=Changed` + `historyScope` + `previousUpdatedAt` + `updatedAt`，`none` 不写 history 只写 scope/两个版本，缺省或其它值写整份 `History` + `updatedAt`。`streamStored` 先输出 `{"done":[]}` 再逐任务 done，末行同样经 `addRecorded`；`/api/openbox/latency-history/samples` 与 `/sync` 在成功读取后把 `updatedAt` 放进响应。
- 前端本地镜像（`panel/src/store/latencyHistory.ts`）：`loadSeq`/`appliedSeq`/`nextLatencyHistorySeq()` 给每次读写编号；`lastUpdatedAt`、`hasLoaded`、`maxUpdatedAt`、`nameUpdatedAt` 作为服务端版本水位与按名字水位；`loadLatencyHistory({force})` 非 force 单飞复用 `loadPromise`，force 绕过并靠 seq 丢弃迟到响应；`applySnapshot` 重置水位与名字表；`pollLatencyHistoryVersion` 单飞且只比较 `updatedAt !== lastUpdatedAt`（无完整快照时返回 true）不写水位；`syncLatencyHistory` 用响应 updatedAt 走 `applySnapshot`；`applyServerHistory(history, updatedAt?, seq?, scope='full', previousUpdatedAt?)`：`updatedAt < lastUpdatedAt` 强制整份重拉；`batch` 按 `nameUpdatedAt` 过滤旧样本只合入本批名字、仅在 `previousUpdatedAt === lastUpdatedAt && updatedAt >= lastUpdatedAt` 时推进 `lastUpdatedAt`；`full` 仅在版本前进（`> max(lastUpdatedAt,maxUpdatedAt)`）或可接受（seq 不旧且版本不落后）时整份覆盖。
- 测速与历史合入：`store/proxies.ts` 的 `proxyNodesLatencyTest` 拆出 `runBatch(batch,onProgress)`：请求带 `historyScope:'batch'` 与 `seq=nextLatencyHistorySeq()`；响应 `historyScope==='none'` 不合历史，否则以 batch/full 调 `applyServerHistory`；设计计数 `batches/started/batchedHistory/usedNoneHistory/failedBatch`，`finally` 中 `(batchedHistory && batches>1) || usedNoneHistory || (started && failedBatch)` 时 `loadLatencyHistory({force:true})` 补整份。`fetchProxies(options?:{force?})` 把 force 传给 `loadLatencyHistory`；`resetStaleRepair` 同时清空 `IPv6Map`。
- IPv6 状态：`fetchProxies` 遍历 `proxyMap` 时仅在 `IPv6test.value && proxy.extra?.[IPV6_TEST_URL]?.history?.length` 时把 `getIPv6FromExtra(proxy)`（最后一条 delay>0）记到局部 `ipv6FromExtra`；循环后以现有 `IPv6Map` 中仍存在于 `proxyMap` 的键为基础合并/覆盖（显式 false 也写），整体赋值才触发一次持久化。`runBatch` 在发请求前捕获 `ipv6On`/`configGen`，响应回来仅在 `ipv6On && IPv6test.value && configGen === staleRepairConfigGen` 时写回本批各节点的 IPv6 布尔结果。
- 轮询竞态：`views/ProxiesPage.vue` 与 `views/ConnectionsPage.vue` 的 15s 回调以 `disposed`、`pollSeq` 守卫，`await pollLatencyHistoryVersion()` 返回 true 后再次检查 `disposed || seq !== pollSeq || documentVisible.value !== 'visible'` 才 `fetchProxies({force:true})`；ProxiesPage 的 `scheduleAutoRefresh` 用 `autoRefreshSeq` 让旧定时器回调失效，`onUnmounted`/`onBeforeUnmount` 置 disposed、递增序号并清定时器。
- 验证：`internal/latencyhistory` 新增严格单调与 `RecordWithInfo` 用例；`internal/api/latency` 的 fake 支持 `RecordWithInfo`、新增 `TestAddRecordedScopes`、`TestStoredJobsRecordFalse` 改为断言仍带整份 history+updatedAt，`TestStoredJobsStream` 断言首行 `{"done":[]}` 与至少 5 行；`internal/api/latencyhistory` 断言 samples/sync 带 updatedAt。真机对照脚本与结果见 `E:/tmp/unlock/test516a_*.mjs` / `516a-*-results.json` 与 `backend/STATUS.md` 2026-12-25 v0.1.516 条目。

## 2026-12-25 v0.1.517 凭据与面板交互对齐
- `PasswordInput` 通过 `masked/onReveal` 按需向父组件取明文（父用 `dialogEpoch`/字段版本隔离异步回包，`internalWrite` 防回写触发），只在用户点击眼睛时 reveal；`ShareCodeDialog` 统一 link/app 二维码弹窗；`ShareNodeCodesCard` 按 `serverIds` 批量取封存码，不在页面加载时 reveal。后端 `share-codes` 兼容 `links` 与 `serverIds`，后者从已解封档案用 `BuildShareLink` 现拼，避免明文下发。
- `maskSecret` 按长度保留首尾 1 位（≤8）或 2 位（≥9）；`HardwareLoadCard` 每核图使用 `compact` 栅格（2/4/8 列）；`RouterIdentityCard` 归属内核页；`kernelService` 本地按 uptime 边界（1s/60s/1h）平滑并在隐藏时暂停、恢复追平；`proxies` 测速用轮次序号与配置代际丢弃过期提示及历史回写。

## 2026-12-25 v0.1.518 策略穿透折叠作用域
- 策略穿透打开时清理 `penetration:${root}:` 折叠键，默认所有嵌套层收起；每层按 `penetration:${root}:level-${N}` 独立保存，链路变化只清变化层的键，嵌套 lane/chain 子键同为该层前缀（`:lane:`、`:chain-upstream:`、`:chain-target:`、`:chain-lane:`）以与节点页签的 `chain-*` 键隔离；`ProxyChainLayers` 通过 `collapseKeyPrefix/defaultExpanded` 逐级传递前缀，`FailoverLaneDetail` 支持 `collapseKey/defaultExpanded`。

## 2026-12-25 v0.1.518 内网地址限制放宽
- 规则来源抓取不再以主机名/实际 IP 判私网（去掉 `privateHost/privateAddr/guardedTransport/source_url_private`），仍只收 https 且逐跳校验 https、限制重定向/大小/类型/超时；默认 Transport 不走环境代理。带宽自定义地址设置仍按 526 保留公开 https 校验；订阅、URL 诊断、延迟探测维持原本的协议/URL 格式校验。


## 41. v0.1.521 MASQUE 运行时校验与 v0.1.515 登录/重名迁移修正（对齐 526）

- MASQUE：`sub.clashMasque` 的 `network` 仅允许 trim 后小写 `h3-l4proxy`（空为默认；`h3`/`h3-l4-proxy` 报 `invalid masque network`），只有 `h3-l4proxy` 可省略 ip/ipv6；`ip-stack` 结构化清洗后在字段阶段末尾做运行时校验：非空 string 报 mihomo mapstructure 日志 `time="…" level=error msg="proxy 0: 'ip-stack' expected a map, got 'string'"`，map 的 `mode` 只接受空/auto/gvisor/mips（trim+小写），非法值（含数字）报 `invalid IP stack mode "<lower>"; expected auto, gvisor, or mips`，bool 报类型错误；随后用 `x509.ParseECPrivateKey` 解析 SEC1 私钥、`x509.ParsePKIXPublicKey` 解析公钥并断言 `*ecdsa.PublicKey`（不校验配对），错误统一包装为 `time="<RFC3339Nano>" level=error msg="proxy 0: …"`。`core/internal/mihomo/masque.go` 与 `subshare.clashProxy` 的 udp 省略条件改为 `h3-l4proxy`。
- 515 登录与迁移：`nodeidentity.matchBucket` 的顺序兜底只保留双自动命名节点（手工节点按 originalTag/同名去重根/被同名顶替配对，不再仅凭连接指纹把消失的旧 tag 迁到另一新 tag）；`subs.fetchAccount` 并发请求 `user/getSubscribe` 与 `user/server/fetch`（与上游 Promise.all 一致，账号接口失败仍发倍率接口）；`subs.fetchAndParse` 对同一 UA 的非 429 HTTP 失败重试一次、429 立即停止，tried 仍按 UA 去重。
- 验证：单测覆盖 MASQUE 29+ 矩阵（合法/非法 network、ip-stack string/mode/类型、P-256/P-384、坏 DER/PKCS8/RSA 文案）、`h3-l4proxy` Clash/Mihomo 导出、`nodeidentity` 手工不兜底、`fetchAccount` 并发与 `fetchAndParse` 重试/429；`go test` 五个后端包与 core `mihomo` 通过；`.5` vs `.6` 临时构建真机对照（29+5 预览用例、双内核输出、h3-l4proxy udp 省略、node-share、t6 重名迁移、t4 自动重命名、cmp515 全流程统计）归一化动态字段后一致，测后两机恢复基线。

## 42. v0.1.519 定时自动重启（内核 + 面板，对齐 526）

- 数据模型：`internal/autorestart.Plan{Enabled,Hour,Days}` 从 `profile.autoRestart` 取（默认 false/4/1）；`State` 读写 `<data-dir>/schedule-state.json`，只序列化 `autoRestartDay/LastAt/LastTryAt/Result` 与 `subscriptions`（526 实测：重写时其它顶层字段丢弃、空 subscriptions 省略；无 autoRestart 字段时 Reset 不改写文件）；写入用同目录临时文件 rename、0600，`LastAt/LastTryAt` 用 UTC RFC3339，`Day` 是本地 YYYY-MM-DD。
- 调度：`Scheduler.TickAt` 在本地时区 hour==plan.Hour 时检查；`localCalendarDaysSince` 按日期差（UTC 零点避免 DST）判断 `days`；`LastTryAt` 10 分钟内（含时钟回拨）跳过；`UpdateJustStarted`→写 `skipped:update-started`，`UpdateRunning`→只写 `lastTryAt`+`busy:update-running`；否则先落 `lastTryAt` 再跑 `RunAutoRestartCore`。内核停止返回 `core stopped, skipped core deploy`（ran=true 不拉起）；部署成功/警告/失败映射为 `core restarted`、`core restarted (warning: …)`、`error:core:<err>`（main 校验的「找不到 sing-box 可执行文件」在自动重启结果中映射为 526 的 `fork/exec <bin>: no such file or directory`）；成功结束写 day/lastAt/result 并清 lastTryAt，core/panel 错误只写 day/result 并清 lastAt 与 lastTryAt；面板重启前比对 plan 代际，变了写 `[schedule] auto-restart plan changed mid-flight, skipping panel restart` 并退出，否则调用 `RestartPanel` 失败写 `error:panel:<err>`。`Reset` 在 PUT 计划变化时 `gen++` 并只清四个字段；`updateState` 锁内读取-修改-原子写并校验代际，防止在跑的旧计划回写。
- 脱离进程组重启：`PanelRestartScript` 生成 526 同文的 systemd/container/openwrt 脚本（systemd `reset-failed` + `--no-block restart`，回退双 fork；container 双 fork `$svc restart`；openwrt 清 cgroup.procs、`setsid`/busybox setsid 分支与回退），`RestartPanelDetached` 以 `sh -c script sh svc`、`Setsid:true`、10s 超时执行，stderr 优先，否则 `exit code %d`，空 svc 报 `system context unavailable`。
- 接线：`profile` 默认与校验（`autoRestart must be an object`、`enabled must be a boolean`、`hour must be an integer 0-23`、`days must be an integer 1-30`；显式 null 在 `Service.Patch` 写回 nil 使校验报类型错误而非被 Merge 删除）；`profileKeyIgnored` 忽略 `autoRestart` 防止 PUT 返回 applied；`profileapi.OnAutoRestartPlanChanged` 仅旧新 `Plan.Changed` 后 `Reset`；`update.Scheduler.Tick` 改为 `justStarted=false → tickPrepare → AfterTick → wait`，使自动重启在升级真正开始前看到 `JustStarted`，主程序 `updateSched.AfterTick = autoRestartSched.Tick`；`main.go` 复用 `timezone.Service` 给调度器提供 Location，`RunAutoRestartCore` 先复查更新运行再查内核运行并调用 `deploySvc.Run`，`RestartPanel` 按 `InContainer`/systemd/其它选择 platform 与 `cfg.PanelService`（container 用 `<InstallRoot>/docker/bin/openbox-panel-ctl`）。
- 面板：`api/openbox.ts` 的 `OpenboxProfile.autoRestart` 类型；`OpenboxAutoRestartControls.vue` 在 `KernelServiceCard` 按钮行内呈现 toggle/间隔/整点下拉与保存提示；提示段落位于按钮行下（`obAutoRestartHint`/`obAutoRestartHintContainer`），更新卡片采用 526 的 `border-t` 分段；保存失败回滚并 toast `ob-auto-restart-plan`；三语键与 `timezoneDescription` 对齐 526。
- 验证与边界：单测覆盖 Plan/State 只保留 subscriptions 与 0600、DST 日历日、三种面板脚本、成功/停内核/内核错误（清 lastAt/lastTry）/更新刚启动/更新运行与节流/时钟回拨/空结果 busy/间隔/时区/面板失败（清 lastAt/lastTry）/规划代际变化/Reset 仅清四字段；真实设备 `.5` vs `.6` 覆盖 DOM（中文/英文）、`.5`/`.6` 开关与下拉保存、16 组校验、sing-box/mihomo/停内核调度、错误 core/panel、busy:update-running、mid-flight 计划变化、PUT 重置（丢弃未知顶层字段/保留 subscriptions）与状态保留，测后恢复两机基线；仅 `skipped:update-started`、warning 结果与 systemd/container 面板脚本分支未真机触发，由单测/反汇编覆盖。


## 43. v0.1.521 统一节点延迟检测同步与移动端订阅标题宽度（对齐 526）

- 延迟历史 store：以 `latencyHistoryVersion` 通知命令式浮层重建；请求序号与 `updatedAt` 水位保护并发快照/批量响应，`applySnapshot` 接受新快照、回退、低于水位保留批量合并名字、同水位旧 seq 丢弃，`sanitizeHistory` 过滤原型键并 `markRaw` 列表，`pollLatencyHistoryVersion` 仍只读比较。
- 有效地址与历史过滤：`getEffectiveTestUrl` 统一直连→`directTestUrl`、托管组→组 `testUrl`、其余→独立延迟测试/全局设置；`getHistoryByName` 按 block/直连/独立测试/托管组（含故障转移 lane）/普通节点服务端 url+expected 过滤，缺失退回内核 history；`getManagedHistoryByName` 对负载均衡标 node，组自身样本过滤后追加当前叶子较新样本并标 node；`filterLatencyHistory` 成功后保留 `>at` 样本并取末 10 条。`LatencyTag`/`ProxyNodeCard`/`FailoverLaneDetail`/`nodeScore` 点击测速统一走 `getEffectiveTestUrl`。
- 浮层重建：`NodeLatencyTip` 与 `helper/nodeTip.ts` 在 rich/非富浮层均监听 `latencyHistoryVersion`（rich 另监听 `getLatencyByName` 与故障转移组 `lastRoundAt`），`replaceChildren(makeHistory())` 重建时间线，非富浮层 `onDestroy` 释放 watch；时间线 DOM 带 `data-node-detection-history="latency"` 与每行 `data-detection-value-bar="latency"`/`data-detection-slot`。
- 移动端订阅卡片：`SubscriptionCard` 增加隐藏测量 sizer（`subscription-title-measure`，绝对定位/隐藏/nowrap）、名称 `minWidth=min(natural,64)` 与 `title` 全名、计数 `whitespace-nowrap tabular-nums`，ResizeObserver 监听标题行及除名称外子元素；仅做名称宽度保护，不引入多 WAN 胶囊（例外 H）。
- 验证：本地 type-check/build/i18n/静态断言通过；真机 `.5` vs `.6` sing-box/mihomo 浮层 live 更新、不可达 URL 过滤、有效地址请求、节点/策略/订阅页 DOM、390/360 三语长名布局逐项对照，测后恢复基线；既有 `.5` 历史 >10 与 `.6` 旧基线 collector 样本差异未在本项修改。

## 44. v0.1.523 统一圆角下发、概览 Open-Box 内存分项与带宽取消保留历史（对齐 526）

- 客户端圆角同步：`clientapp.Service.GlobalRadius()` 优先读 `config/corner-radius`，缺失才回退 `config/global-radius`，`math.Round` 后夹 0..50，非法回落 16，旧键 15/16 归一 16；`ClientBundle` 顶层加 `globalRadius`（`marshalClientBundle` 同步输出，`fingerprintOf` 保持不含），`RegionsPayload` 加 `globalRadius`，共享配对 `SharePairPost` 将 `globalRadius` 放进配对码封装的明文（与 `gen/link` 一起），HTTP 外层仍只回 `sealed`。客户侧离线和按路由器分别保存属于客户端行为，路由器按请求/同步时刻下发当前值。
- 系统资源内存分项：`sysres.Memory` 增加 `openboxPanel/openboxKernel/openboxBridge` 指针字段；`parseResidentMemory` 取 `/proc/<pid>/status` 的 `RssAnon+RssShmem`（任一缺失回退 `VmRSS`）；`readOpenboxBreakdown` 统计后端自己、当前内核（沿用 `runsOurConfig` 过滤一次性命令）与 `nut-bridge` 进程，5 秒缓存并在内核 comm 变化时立刻重算；`openbox` 恒为三项之和，无桥接进程时桥接字段为 0。
- 带宽取消：`RunOnce` 在首次测量后和限流降档重试循环结束后都检查 `measureCtx.Err()`，被取消（父 ctx 取消/服务停止，及既有的前台抢占）时 `requeue` 保留待测项并直接返回，不调用 `record`，因此不覆盖/追加取消样本，原有 `History` 原样保留；恢复后的成功结果才追加一条。
- 概览 UI：`HardwareLoadCard.vue` 数据改为 `{metric, detail}` 列表；CPU 卡（多核）与 Open-Box 卡（后端返回任一分项）按 `detail` 渲染可点击按钮，`data-cpu-expand`/`data-openbox-expand` 与 `aria-expanded/aria-controls` 对齐；展开区共用 `ExpandTransition`，`openRows` 固定先 CPU 后内存，CPU 行 `contents`、内存行 `app-card-gap col-span-full grid ... col-start-5 / col-start-6`，分别带 `data-cpu-cores`/`data-openbox-memory-breakdown`；三张内存分项曲线共用历史最大 `openbox` 作纵轴；侧栏未改，仍只显示 Open-Box 合计。三语补 `systemMemoryOpenboxPanel/Kernel/Bridge`。
- 验证与边界：见 `backend/STATUS.md` 2026-12-26 v0.1.523 段；纯客户端的内容过滤重试/降内存与故障转移复核不在本仓库，仅回归路由器接口；`.5` 与 `.6` 的 bundle/regions/共享配对明文、内存分项与三语 UI 逐项对照，测后恢复基线。

## 45. v0.1.524 ChatGPT 解锁检测、部署快照、策略穿透与带宽日测补测（对齐 526）

- 解锁探测（`internal/nodeunlock`）：ChatGPT 首页请求带 512 KiB capture，返回 `cf-mitigated: challenge` 或挑战正文记 `failed/challenge`（前端单独显示「需人机验证」），不再把正常页面误判为可用；同地区近期通过节点按地区保留资格并清理旧版已移除节点；同批复核 Gemini（ISO3→ISO2 地区映射 239 项、最多 2 跳重定向/Cookie）、4GTV（JSON `success` 判定）与 Disney+（GraphQL `RefreshTokenInput`、`QueryEscape`、403 处理）。`internal/unlockfilter` 新增 526 筛选元数据与 `meta_test.go`；账本/调度（`ledger.go`/`scheduler.go`）配合新判定更新。
- 升级/部署快照：`openbox-panel deploy` 进程置 `deployUnlockSnapshotMode`，`unlockWiring.tokens` 经 `cachedUnlockTokens` 包成只读一次快照（`sync.Once`），整次 `deployOnce` 生成配置都读同一份已保存有效解锁记录；重启内核时派生组不因账本/目录变化丢节点。`internal/nodeunlock` 另增 ChatGPT/Gemini/4GTV/Disney+ 单测（`v524_test.go`）。
- 策略穿透（`internal/penetration`、`routetest/connview.go`、sing-box/mihomo 生成）：`__uf:p:<policyID>` 包装 selector 承接规则、`__uf:<groupID>:<hash8>` 派生组按启用能力 AND/OR 匹配，`__uf:block` fail-closed；无匹配/待检测时保留前置组链路并给出 `reason`（`目标分流「AI」要求解锁 [...]，当前组内无匹配节点（已拒绝）`），穿透状态区分 active/inactive/blocked/untested/未启用不高亮。
- 带宽 526 字段：`Status` 增 `maxDailyBytesWithRetries`、`todayDownloadedBytes`、`todayAttemptCount`；`dailyBytes = ceil(24/intervalHours) × 节点 × maxDownloadMB × 1_000_000`，按天周期 `maxDailyBytesWithRetries = 3 × 节点 × maxDownloadMB × 1_000_000`（按小时等于 dailyBytes）；今日用量持久化 `openbox/bandwidth-daily-usage`（`day` 本地日 `2006-01-02`/`bytes`/`attempts`），`recordTodayUsage` 每次尝试累加；失败后 30 分钟自动补测、当日最多补测 2 次、单节点单日最多 3 次（`EnqueueDue` 按 `RetryAt` 重入队，`record` 维护 `Retries/Attempts`，手动失败不安排补测），跨日清零。
- 前端/三语：新增 `UnlockPolicyPopover.vue`、`openboxPolicyState.ts`，接入代理组标题/移动端、策略穿透与嵌入式组状态、UDP 胶囊（`data-node-udp-pill`/`data-node-udp-transport`）；`RoutingPoliciesCard.vue` 对齐 526 解锁筛选下拉/弹窗/状态与三语（活跃/未启用/检测中/已拒绝/需人机验证等）；`verify-i18n.py` 通过（2793 键）。
- 验证与边界：见 `backend/docs/RECONCILE-524-STATIC.md` 与 `backend/STATUS.md` 2026-12-26 v0.1.524 段；`.5` v0.1.526 原版 vs `.6` 临时构建 `e799d374…` + dist `335945ac…` 的节点解锁 12 项、sing-box/mihomo 解锁筛选 hash 与穿透链、active/inactive/blocked_untested UI、三语、UDP 胶囊、带宽字段逐项真机对照，测后两机恢复基线哈希；A~H 例外未触碰。

## 46. v0.1.520 Docker 转发伪装排除 openbox-tun 与 Debian 旁路由 send_redirects（对齐 526）

- Docker：`docker/bin/entrypoint` 的 `openbox_docker` `postrouting` 规则改为 `meta iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade`，排除内核 TUN 入向流量进入伪装，避免局域网终端 Full Cone/STUN/WebRTC 的异源新入向 UDP 源地址被改写成容器地址；`OPENBOX_MASQUERADE=0` 仍完全不安装该表。
- Debian/Ubuntu：`debian/bin/openbox-ctl` 的 `openbox_enable_forward`/`openbox_restore_forward` 支持 fake proc root 环境变量；启动时保留原有 ip_forward/ipv6 forwarding 开关记录（追加去重，不覆盖已记值），并遍历 `conf/*/send_redirects`，跳过 `lo`、`openbox-tun`、非法字符与超过 15 字符的接口名，只把原值 1 的改为 0 并记 `send_redirects:<scope>=1`；停止时从不含符号链接的状态文件恢复 1 并删除，可写 proc 文件直接写，否则回退 sysctl（带点接口名用 slash 形式）。不引入例外 H 的多 WAN 清理。
- 验证与边界：见 `backend/docs/RECONCILE-520-STATIC.md` 与 `backend/STATUS.md` 2026-12-26 v0.1.520 段；shell 单测进入 CI，真机用 `.5` 526 原版脚本 vs `.6` main 脚本执行同一 fake-proc 脚本（43/43）与真实内核 `nft -c`；`.5`/`.6` 无 Docker/Debian systemd，容器 Full Cone 与 systemd 启停未实测。

## 47. v0.1.521 DNS 刷新与缓存残留（对齐 526）

- DNS 刷新链路：`dnscache.Result` 增 `rewrite/nodeDirectUpdated`，成功判定仍只含内核/dnsmasq/resolved；清缓存前刷新节点直连 IP（sing-box 重写 source 规则集；mihomo 路径不伪报更新），随后内核 flush → `dnsrewrite.Server.Invalidate()` → dnsmasq/resolved。
- 缓存与 dnsmasq：`EffectiveDomainsMaxCacheTTL` 1..600 默认 600；`system/dnstakeover` 与 initd 支持 `cachesize/max_cache_ttl` 接管、状态、比较、备份头升级与还原，不固化 domains 默认 TTL；不带入 WAN 清理。
- 内核/入口：core 移除 dnsmasq 出站与 53 回送改 `hijack-dns`；mihomo 纯 TUN 写 DNS 上游 bypass；节点直连解析（`kernelgen.lookupDirectHosts` 与 `mihomo.FilterProfileFakeDirectCIDRs`）过滤 FakeIP 占位段（198.18/15、2001:2::/48、fc00::/18、自定义 `fakeIpRange`），避免 `.6` 旧 main 写出 `198.18.x` 直连 IP。
- 验证与边界：见 `backend/STATUS.md` 2026-12-26 v0.1.521 DNS 段与 `docs/RECONCILE-521-DNS-STATIC.md`；`.5` `.6` 真机逐项对照并恢复基线，mihomo 节点直连 IP 刷新仅保持不写文件/返回 false。

## 48. v0.1.526 随包内核升级（sing-box 1.14.4-openbox-72 / mihomo v1.19.34-openbox.33）

- 预检与边界：`backend/docs/RECONCILE-526-KERNELS-STATIC.md` 对 462/main/526 逐项列出；严格按 A~H 例外处理——C（业务优选）与 H（多 WAN 出口管理）内核文件/字段/路由/接口不进入 main，其余上游 526 非例外修复合入。sing-box 保留 main 既有补丁集并新增 `upstream-526.patch`、nftables userdata 边界补丁/测试、fw4 测试与相关 overlay；mihomo 主模块 71 文件补丁、五个 deps 分叉、新增 `deps/nftables` 基线/overlay/补丁。
- 源码与锁：`scripts/kernels/kernels.lock.json` 升 sing-box `1.14.4-openbox-72`（patchset `87a3bd07…75d7`，整树 `b1a1bb0e…4ed5e0`）与 mihomo `v1.19.34-openbox.33`（patchset `f69a636f…441c`，整树 `6a05fc93…4d5483`）；`versions.sh`、`prepare-source.sh`、`deps/baselines.json`、`versions.env`、`upstream-state.json` 同步；新整树由 `publish-kernel-sources` 推送后上传固定 Release，`verify-replay.sh` 按锁校验。
- 验证与真机：本地重放树与目标一致（2384/2384、1583/1583），对照上游 526 只剩 C/H 例外；nftables userdata 与 sing-tun legacy iptables 用例在 `.6` Linux 实机通过；两内核 amd64/arm64 静态构建通过；`.5` 原版 vs `.6` 临时部署对照 sing-box/mihomo 版本、health、service/status、pendingRestart、conflicts、API Key、真实目标探测与异常 userdata 注入回归，测后两机按基线恢复并校验哈希。边界：C/H 保持不实现；详细记录见 `backend/STATUS.md` 2026-12-28 段与 `RECONCILE-526-KERNELS-STATIC.md`。

## 49. v0.1.526 Docker x64/arm64 离线镜像包（对齐 526）

- 脚本与元数据：`scripts/build-docker.sh` 对齐上游 526（校验 `meta.json` 的 `vX.Y.Z` 版本、`sourceCommit` 40 位十六进制、`EXPECTED_COMMIT` 一致性，默认 tag 由版本推导并拒绝 tag/版本不匹配）；`backend/packaging/build-package.sh` 写入 `sourceCommit`（CI 取 `GITHUB_SHA`，本地回退 Git HEAD）；新增 `scripts/build-docker-archive.sh` 负责导出 `open-box-<版本>-docker-linux-<x64|arm64>.tar.gz` 与同名 `.sha256`（`docker save | gzip -n`，导出前后核对镜像架构，失败清理半成品）。
- 发版工作流：`.github/workflows/release-backend.yml` 增加 `docker-image` 矩阵 job（needs prepare/package；amd64/arm64，arm64 走 QEMU+Buildx），将包 artifact 适配为 `build-docker.sh` 的输入契约；`release` job 汇总并校验归档（gzip、sha256、manifest RepoTags=`open-box:${version#v}`、config architecture），与发布说明一同上传 Release。
- 运行时随上游 526：`docker/bin/panel-env` 对齐 526 内存档位；`docker/install.sh`/`Dockerfile`/entrypoint/compose 除主仓库地址与既有 520 修正外不改。离线镜像包已通过 WSL2 Docker 26 的 x64 构建/加载/health/nft/526 原版镜像对照与 arm64 QEMU 构建/加载/架构核对；上游 526 `install.sh` 未设置 `net.ipv4.conf.eth0.send_redirects=0` 导致其在 WSL Docker 26 下启动失败，已记录在 `RECONCILE-526-DOCKER-STATIC.md`，本项不扩改上游脚本。详见 `backend/STATUS.md` 2026-12-28 Docker 段。
