# 前端调用的后端接口清单

由 `panel/src` 里的调用点自动提取(主要在 `api/openbox.ts`、`api/clientApp.ts`、`store/auth.ts`)。
这份清单是后端要实现的**接口契约**:路径、方法以这里为准;请求体 / 响应体的具体字段以对应的 TypeScript 类型(`api/openbox.ts` 里同名接口)为准。
函数引用只写文件名、不写行号(行号每次改前端都会漂,按函数名在 `panel/src` 里搜);提取是脚本做的,可能漏掉动态拼接的路径、把同一路径的多个方法合并,或把「URL 常量」误记成 GET(`/api/auth/*`、`/api/storage`、`/api/background-image` 已人工校正);发现遗漏时直接在这里补上,并在 `backend/STATUS.md` 对应位置记一笔。

初次提取时共 103 个(方法, 路径)组合、89 个不同路径;之后前端陆续增加(双内核、节点分享等),总数不再维护,以各节为准。

## 鉴权与错误码约定(以 `store/auth.ts` 为准,已实现)

- 状态:首次运行(没设过密码)为 `{ enabled:false, authenticated:true, passwordSet:false }`;设置后为 `{ enabled:true, authenticated:<会话是否有效>, passwordSet:true }`。
- 没设密码时,除 `/api/auth/*`、`/api/health` 外的 `/api/*` 一律 `403 { "error":"PASSWORD_SETUP_REQUIRED" }`;已设密码但没登录:`401 { "code":"ACCESS_PASSWORD_REQUIRED" }`。
- 登录 / 修改密码时密码错误:`401 { "code":"ACCESS_PASSWORD_INVALID" }`;失败次数过多:`429`(带 `Retry-After`,`code: ACCESS_PASSWORD_LOCKED`)。
- 设置 / 修改密码的失败码放在 `error` 字段:`PASSWORD_TOO_SHORT`(400)、`PASSWORD_TOO_LONG`(400)、`PASSWORD_ALREADY_SET`(409)。
- 以上响应都带 `message`(中文,给人看)。其它接口的错误仍是 `{ "error": "<中文>" }`。

## `/api/auth/change-password`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/auth/change-password` | `changePassword` (store/auth.ts) | `{ ok, enabled, authenticated, passwordSet }` | `{ currentPassword, newPassword }` |

## `/api/auth/login`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/auth/login` | `loginWithAccessPassword` (store/auth.ts) | `{ ok, enabled, authenticated, passwordSet }` | `{ password }` |

## `/api/auth/logout`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/auth/logout` | `logoutAccessPassword` (store/auth.ts) | `{ ok }` | — |

## `/api/auth/setup`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/auth/setup` | `setupPassword` (store/auth.ts) | `{ ok, enabled, authenticated, passwordSet }` | `{ password }` |

## `/api/auth/status`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/auth/status` | `fetchServerAuthStatus` (store/auth.ts) | `{ enabled, authenticated, passwordSet }` | — |

## `/api/background-image`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/background-image` | `getBase64FromServer` (helper/indexeddb.ts:123) | `{ image: string }`(没有时为空串) | — |
| PUT | `/api/background-image` | `saveBase64ToServer` (helper/indexeddb.ts:109) | `{ ok }` | `{ image }`,必须是 `data:image/` 开头,上限 12 MiB |
| DELETE | `/api/background-image` | `deleteBase64FromServer` (helper/indexeddb.ts:138) | `{ ok }` | — |

## `/api/controller-ws/{x}`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/controller-ws/{x}` | `createWebSocket` (api/index.ts) | — | t |

实现约定(M3):前端对内核控制接口的约定共两个前缀,**接口表只收字面路径,所以 REST 那一半没列在表里**:
- `/api/controller/<路径>`:axios 的 `baseURL`(api/index.ts),代理、规则、连接、配置、提供者、延迟测试、重启 / 升级等几十个调用都走这里,后端原样转给内核的 Clash API(`GET /proxies`、`PUT /proxies/{组}`、`GET /proxies/{x}/delay`、`GET /connections`、`DELETE /connections/{id}`、`PATCH /configs`……),方法、路径(含转义)、查询、请求体和响应都不改;
- `/api/controller-ws/<名字>`:`connections` / `logs` / `memory` / `traffic` 的 WebSocket,握手和帧原样转发,查询参数(如 `level`)保留。
两个前缀都在登录保护之内;内核的 secret 由后端从正式配置里读出来加在发给内核的请求上,浏览器的 Cookie / Authorization / 自带的 `token` 参数不转;WebSocket 只接受同源;内核连不上返回 502 加 `{ message }`。

## `/api/openbox/activation`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| DELETE | `/api/openbox/activation` | `deactivate` (api/clientApp.ts) | OpenboxActivation | () |
| GET | `/api/openbox/activation` | `fetchActivation` (api/clientApp.ts) | OpenboxActivation | () |
| POST | `/api/openbox/activation` | `activate` (api/clientApp.ts) | OpenboxActivation | (code: string, left: string, right: string) |
| PUT | `/api/openbox/activation` | `updateActivationText` (api/clientApp.ts) | OpenboxActivation | (left: string, right: string) |

实现约定(M5,DESIGN D9):四个方法都回同一份固定状态 `{ activated: true, left: "", right: "", defaults: { left: "Open-Box <本机安装版本>", right: "<当前内核> <版本>" } }`,不保存任何东西(POST 的激活码随便给、PUT 的文字不存),不会出现「激活码不对」。`defaults.left` 是 main 有意不同的文案(例外 B):概览顶栏不显示上游的市场推广,只显示本机安装版本(构建时注入的发布 tag,本地 `dev` 构建只显示 `Open-Box`),不查线上发布。`defaults.right` 跟着 `router-kernel` 里当前选中的内核走:`sing-box <版本>`(如 `sing-box 1.14.4-openbox-66`)或 `mihomo <版本>`(从 `mihomo -v` 第一行取,写法同设置页内核卡片,如 `mihomo 1.19.34-openbox-27`)。内核版本读不到时只显示内核名;内核选择文件无效时右边为空串。面板顶栏右侧实际按 `/api/openbox/kernel/version` 显示(写法同后端设置内核卡片,`helper/kernelVersionText`),只有该接口取不到时才用 `defaults.right`。
另有 `GET /api/openbox/tutorial-videos`(前端没有调用,DESIGN 第 8 节规定):固定回 `{ "videos": [], "updatedAt": 0, "staleAfterMs": 86400000 }`。

## `/api/openbox/backup`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/backup/import?subscriptions={x}` | `importBackup` (api/openbox.ts) | OpenboxBackupImportResult | (data: OpenboxBackup, subscriptionsMode: OpenboxBackupSubscriptionsMode = 'repla |

## `/api/openbox/backup?subscriptions={x}&chainProxies={x}&clientRoutes={x}&servers={x}`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/backup?subscriptions={x}&chainProxies={x}&clientRoutes={x}&servers={x}` | `fetchBackup` (api/openbox.ts) | OpenboxBackup | (opts: OpenboxBackupOptions) |

实现约定(M5,导出部分):文件格式 `{format:"open-box-backup", version:1, exportedAt, openboxVersion, includes, profile, groups, subscriptions?, nodes?, panelSettings, backgroundImage}`;没勾的可选部分整个键不在文件里(档案的 `chainProxies` / `clientRoutes` / `servers`,以及 `subscriptions` / `nodes`),「没有这个键」表示导入时保持现状;`nodes` 是各订阅的节点摊平成一个数组、每项带 `subscription`(订阅 id);面板设置只含 `config/` 开头且名字不带 password 的键。没传的参数:`chainProxies` 按 1,其它按 0。实现约定(M5,导入部分):`POST /backup/import?subscriptions=replace|append`(不传 = `replace`,别的值 400),请求体是备份文件原样(上限 32 MiB,超出 413)。**先把整份文件全部校验一遍,任何一项不过就一个字都不写**:格式必须是 `open-box-backup`、`version` 是 ≥1 且不超过后端能读的版本(更新的文件 400 并提示升级后端)、必须有 `profile` 和 `groups`、有 `subscriptions` 就必须有 `nodes`(没有节点写 `[]`)、有 `nodes` 就必须有 `subscriptions`;档案走和 `PUT /profile` 同一套规整与校验;订阅 id 只能是 1–64 位字母数字 `_` `-` 且不重复、名称 / 来源 / 自动更新 / 节点 DNS / 改名规则按订阅接口同样的规则、节点必须属于文件里的订阅且节点名不重复(端口 0–65535、类型非空);节点组按 `PUT /groups` 同样的规则(含不能与节点或启用的链式代理重名;这一步要 core,没有 core 回 503);面板设置只收 `config/` 开头、值是字符串、名字不带 password 的键(不合规的丢弃);背景图必须是 `data:image/` 开头且不超过 12 MiB。通过之后在**同一个 SQLite 事务**里按 档案 → 订阅和节点 → 订阅分享 → 节点组 → 面板设置 → 内容过滤 → 背景图 的顺序写(订阅和节点、面板配置行与旧聚合行、密码键保留都在事务内),任一步失败整份回滚、不留半截状态,回 500 并说明失败步骤且「已全部回滚,没有写入任何内容」;事务提交成功后才触发存储变更通知。同一时刻只做一次导入(第二个 409)。

文件里没有的部分保持现状:档案的 `chainProxies` / `clientRoutes` / `servers` 没有这个键 = 不动;没有 `subscriptions` / `nodes` = 不动现有订阅和节点(`imported.subscriptionsMode` 为 `null`);没有 `panelSettings` = 不动;`backgroundImage` 没有或是空串 = 不动(不会因为备份里没背景图就删掉现有的)。档案其余的键是**整体替换**:文件里没有的回到默认值,`null` 当作没有,`rulesetDir` 忽略,链式代理的只读摘要按链接沿用服务端自己的。面板设置是整体替换(文件里的 `panelSettings` 空对象 = 清空),但已保存的名字带 password 的键原样保留(备份里本来就没有它们)。订阅 `replace` = 清空现有订阅和节点后按文件里的 id 写入;`append` = 现有的不动,文件里的加在后面,id 冲突的换新 id、节点名与现有节点重名的在名字后面加序号(`originalTag` 不变)。订阅的节点数以文件里实际的节点为准;不联网、不重新解析、不套改名规则(文件里的节点就是导出前改完名的);账号登录来源的 `account` 不保存。导入只改存着的数据,**不部署、不重启内核**(节点和档案变了,服务状态的 `pendingRestart` 会提示)。

响应 `{ok:true, imported:{profile:true, groups:N, subscriptions:N, nodes:N, subscriptionsMode:"replace"|"append"|null, panelSettings?:N, backgroundImage?:true, renamedNodes?:N}, warnings?:[中文]}`:`groups` 是写入后的节点组数(含内置的直连 / 拒绝);`append` 时 `subscriptions` / `nodes` 只算新加的;`renamedNodes` 和 `warnings` 是前端不读的额外字段——`warnings` 列出导入成功但需要留意的地方(追加时有节点改了名、节点组里有成员现在找不到、有节点组会因成环被丢弃)。节点组整份写入,**不做**保存接口里的「按 id 对旧档改名迁移」(备份里的引用本来就是自洽的)。

## `/api/openbox/api-keys` / `/api/openbox/api-key-groups`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET/POST | `/api/openbox/api-key-groups` | `fetchApiKeyGroups` / `createApiKeyGroup` (api/apiKeys.ts) | `{list, maxGroups, modules, passwordAuthEnabled}` / `{item}` | POST `{name, description?, accessMode, modules}` |
| PATCH/DELETE | `/api/openbox/api-key-groups/{id}` | `updateApiKeyGroup` / `deleteApiKeyGroup` | `{item, revokedStreams}` / `{ok}` | 仍有密钥绑定时删除 409 `GROUP_IN_USE` |
| GET/POST | `/api/openbox/api-keys` | `fetchApiKeys` / `createApiKey` | `{list, maxKeys, passwordAuthEnabled}` / `{item, secret}` | POST `{name, groupId} | {name, accessMode, modules}, expiresInDays?` |
| PATCH/DELETE | `/api/openbox/api-keys/{id}` | `updateApiKey` / `deleteApiKey` | `{item, revokedStreams}` / `{ok, revokedStreams}` | 可改 name/enabled/groupId/accessMode/modules/expiresInDays(编辑时不传=保持) |
| POST | `/api/openbox/api-keys/{id}/reveal` | `revealApiKey` | `{id, secret}` | 无请求体字段;响应 `Cache-Control: no-store` |
| POST | `/api/openbox/api-keys/{id}/rotate` | `rotateApiKey` | `{item, revokedStreams, secret}` | 旧密钥立即失效 |
| POST | `/api/openbox/api-keys/disable-all` | `disableAllApiKeys` | `{disabledCount, ok, revokedStreams}` | CLI 同契约:`open-box api-key disable-all` → `openbox-panel api-key disable-all` |
| GET | `/api/openbox/api-keys/audit` | `fetchApiKeyAudit` | persistent:`{source,page,pageSize,total,items?}`;rejections:`{source,page,pageSize,total,rejections?}` | `source=persistent|rejections&keyId&groupId&event&q&page&pageSize` |

实现约定(v0.1.517/526 对齐):16 个权限模块固定顺序 overview/proxies/routes/connections/logs/subscriptions/groups/routing/clients/chain/share/client_apps/dns/panel/kernel/backup,模块元数据含 category/supportsWrite/sensitive/highRisk/defaultNonSensitiveRead;modules 值为 `["read"]` 或 `["read","write"]`,写权限隐含读权限,仅读组/密钥不允许含 write。最多 32 个密钥、32 个权限组;密钥明文格式 `obk_<base64url 32 字节随机>`,列表只回 `obk_XXXX••••••••XXXX` 前缀;密文用数据目录 `.api-key-seal`(32 字节、0600)的 AES-256-GCM 封存,DB key `openbox/api-keys`/`api-key-groups`/`api-keys-usage`/`api-keys-audit`;审计持久化最多 300 条且不含完整密钥,拒绝遥测按 /24 网段仅存内存。API Key 认证头 `Authorization: Bearer <obk_...>`(不退回 Cookie 会话);始终拒绝 API Key 访问 `/api/auth/*`、激活/概览推广、API Key 管理、`/api/openbox/client-app/share-codes*`、`/api/openbox/client-config/file|rotate`、`/api/private` 等;/api/health 放行;/api/openbox/profile 等共享档案接口按 upstream 的任选 scope 规则校验;越权返回 403 `{code:"SCOPE_DENIED",message,requiredScopes}`,禁止路由返回 403 `{code:"ROUTE_HARD_BLOCKED",message,hardBlocked:true}`,失效/停用/过期返回 401 `API_KEY_INVALID`/`API_KEY_DISABLED`/`API_KEY_EXPIRED`,均 no-store。API Key 访问 client-config 时响应省略 pairCode/nonce;敏感接口不返回给 API Key。修改密码请求可带 `disableAllApiKeys:true`,成功响应带 `disabledApiKeys` 并停用全部密钥、断开活跃流。`/api/openbox/diagnostics` 的 `apiKeys` 段回 `{activeStreams,enabledCount,groupCount,keyCount}`。

## `/api/openbox/chain-proxies`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/chain-proxies/latency` | `testChainLatency` (api/openbox.ts) | OpenboxChainLatencyResult | (payload: OpenboxChainLatencyPayload) |

> 实现约定(M1):`link` 解析不了、缺 `upstream`、上游不存在或成环返回 400。测速用 `internal/probe`(临时 sing-box + 本机 http 入站,后端自己计时);`testUrl` 不传用档案的 `testUrl`;`via` 是按配置静态推出的上游选中节点(selector 取 default,urltest 取第一个成员),内核接入后改读控制接口。找不到 sing-box 返回 503。`ipUrls`(可选,IP 地区):只认 https 的 `api.ip.sb`、`ipwho.is`、`api.ipapi.is` 三个主机(端口只能是 443、不能带账号),主机名转小写、去掉 `:443` 与片段后去重,最多 5 个;有不合规的地址返回 400,文案里带「ipUrls」(前端靠它丢掉 IP 信息后重测)。带了之后和测速同一次起内核、并行,按顺序请求到第一个答 2xx 的为止(3xx 不跟随、非 2xx、空正文都按失败),每次尝试各有一份超时(`timeoutMs`);响应多一个 `ip`:成功 `{ok:true,url,body}`(`url` 是答话的那一家,`body` 是正文原样、最多 16 KiB、已规整成合法 UTF-8),全部失败 `{ok:false,error}`(`error` 按「主机: 原因」逐家列出,用「;」隔开)。没带或带空数组则没有 `ip` 字段。线路不通时测速失败,`ip` 也如实失败,不会让整个请求报错。这一路和测速一样不校验对方证书(路由器上常常没有根证书包)。

## `/api/openbox/client-app`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/client-app/egress-country` | `detectEgressCountry` (api/clientApp.ts) | OpenboxEgressCountry | () |
| GET | `/api/openbox/client-app/info` | `fetchClientAppInfo` (api/clientApp.ts) | OpenboxClientAppInfo | () |
| POST | `/api/openbox/client-app/share-codes` | `fetchShareCodeSeals` (api/clientApp.ts) | Record<string, OpenboxShareCodeSeal> | (links: Record<string, string>) |
| POST | `/api/openbox/client-app/share-codes/{x}/rotate` | `rotateShareCode` (api/clientApp.ts) | OpenboxShareCodeRotated | (id: string) |

实现约定(M2,只列已做的 `info`):`GET /client-app/info` 返回 `OpenboxClientAppInfo` 全部字段。`routerId` 第一次读时生成(32 位小写十六进制)并保存,之后不变,不提供更换;`lanAddresses` / `lanSubnets` 只含私有地址(跳过回环 / 隧道 / 容器网桥),IPv4 在前、LAN 口在前,`lanSubnets` 只有 IPv4;OpenWrt 上先问 netifd(`ubus call network.interface dump`)接口属于哪个逻辑网络,`wan` / `wwan` 口整个不要、`lan` 口往前排,没有 ubus 时才只看地址;`panelPort` 是本后端监听的端口;`shareRegions` 没存或存了空数组 = 默认三组且 `shareRegionsCustomized` 为 false,`defaultShareRegions` 恒为默认三组;`serverInfo` 原样,`routerName` = `serverInfo.name`(去首尾空白)或「Open-Box」;`egressCountry` 是上一次 `POST egress-country` 判出的 `{ip, country, at}`,没判过或缓存不合格时为 `null`。`share-codes`(POST)已做,见下面;`share-codes/{x}/rotate`(换这台服务器的配对码和密码并部署)已做,见下面;封包格式和密钥派生见下面 `client-config` 的 `file` 一段。

`POST /client-app/egress-country`(M2):无请求体,返回 `{ip, country, at}`(`country` 两位大写国家代码,`at` 毫秒,是「最后确认的时刻」)。只在内核服务在运行时才判(复用 `dns/region-detect` 的三家 https IP 接口,顺序问、第一家给出合法 IP 和国家代码的为准,只查询不改设置);出口 IP 和上次相同就沿用上次的国家、只刷新 `at`(前端一天内不再重判,不刷新的话过一天每次打开页面都会重判),不同才换国家;结果存在 `client-app.json` 的 `egressCountry`。内核没在运行 / 没有 procd 或 systemd(面板不在路由器上)503,读不出服务状态 500,三家接口都问不到 502(带「主机: 原因」),请求被取消 / 超时 503。

`POST /client-app/share-codes`(M2,共享网络服务器的 App 码;依据 DESIGN 第 8 节、前端 `OpenboxShareCodeSeal` 的注释和 `helper/clientAppCode.ts` 对 share 码的说明,封包沿用 `client-config` 的封包,share 码本身的格式没有参照上游):请求体 `{links: {服务器 id: 节点分享链接}}`(上限 1 MiB,`links` 必须是对象、值必须是字符串,否则 400;一次最多 64 台,超了 400)。链接由前端按服务器档案拼好交来,后端不自己拼。返回 `{服务器 id: {pairCode, gen, sealed}}`:id 不合格(字母 / 数字 / `_` / `-`,1–64 个字符)、档案 `servers` 里没有的、链接为空或超过 4096 个字符(或不是合法文本)的,回包里没有、也不建状态;一台都没有时回 `{}`。**每台服务器有自己的配对码**(长度和字母表同 `client-config`),第一次为它出码时生成并存进 `client-app.json` 的 `shareCodes`,之后不变(直到换码);`gen` 是 16 位小写十六进制的代数,第一次是 `0000000000000001`,换码时加一(前端只认这个格式的 `gen` 才拼码);`sealed` 是封包 `{kdf:{alg,iterations,salt}, data}` 的 JSON 文本(前端当不透明字符串,v=3 的码里已不带它)。封包与 `client-config/file` 同一套(PBKDF2-SHA256 + AES-256-GCM,salt 每个封包随机,无 AAD),明文 `{"v":1,"kind":"share-link","generatedAt":毫秒,"routerId":…,"sid":…,"gen":…,"link":…}`:路由器 ID、服务器 id、代数写在明文里,解开后核对,对不上按解不开处理。状态里**不存明文链接**,只存封包和链接的 HMAC-SHA256(密钥由路由器 ID、服务器 id、代数和配对码派生):同一条链接再交一次(面板每次打开页面都会交)认得出来,配对码、代数、封包原样返回、不写盘;链接变了(服务器改了密码)配对码和代数不变、封包换新。所有写串行化,同一时刻只有一份 PBKDF2 在跑。每次出码顺带清掉档案里已经没有的服务器的状态。响应 no-store,配对码不写日志。`POST /client-app/share-codes/{id}/rotate`(M2,换这台服务器的配对码,密码一起换并立即应用;依据前端 `rotateShareCode` / `OpenboxShareCodeRotated` 的注释和 DESIGN 第 8 节,没有参照上游):无请求体,`{id}` 是服务器 id。一、**换密码**:在档案里原子地改这一台(读出、改、整份 `servers` 按保存校验写回都在档案的存储锁里,不会和面板别处的保存互相覆盖),哪个字段算「密码」按协议定(`internal/shareservers` 的 `Rekey`):shadowsocks 换 `password`(2022 系列按所需字节数生成 base64,普通 AEAD 生成 24 个字符的随机串)、vless 换 `uuid`(随机 v4)、tuic 和 hysteria2 换 `password`(tuic 的 `uuid` 只是用户标识、hysteria2 的 `obfs` 是另一个口令,都不动)、mixed(SOCKS5 / HTTP)用户名和密码都设了才换 `password`——没设认证的入站没有凭据可换,也不会凭空加上认证(会断掉现有使用者),只换配对码、不改配置、不部署。二、**换配对码**:生成新配对码,`gen` 加一(这台服务器从没出过码时按第一次的 `0000000000000001` 加一,即 `0000000000000002`),并**丢掉旧封包**:旧代数的 `GET /client/v1/share` 立刻 404,新代数在面板拿新密码拼出新链接、再调一次 `share-codes` 之前也是 404(没有封包),再交链接时沿用换好的配对码和代数、重新封包。三、**应用**(锁外):服务器停用(`enabled` 为 `false`)、没有可换的凭据、内核没在运行、没有服务管理器、没接部署 → `applied:"saved"`(新密码在下次启动时生效);内核在运行 → 走一次部署(与面板「部署」同一条路径、记进最近一次部署结果),成功 `"restarted"`,失败或已有部署在进行或读不出内核状态 → `"failed"` 且 `message` 写原因(**仍是 200**;密码和配对码已经换了,不回滚,前端据此提示;部署自己有「校验或启动失败自动换回旧配置」的保护)。返回 `{pairCode, gen, server, applied, message?}`,`server` 是换完的整条(前端用它替换列表里的那条),`message` 只在 `failed` 时出现。服务器不存在(含 id 不合格)404 `{error}`;档案里别的共享服务器有不合格的项、整份写回被校验拦下 400 带原因,什么都不改;没接档案修改能力 503。配对码和新密码是凭据:响应 no-store,不写日志。同一把锁串行化所有共享服务器 App 码的写(两次 rotate、rotate 与 `share-codes` 不会互相踩);部署在锁外,不挡 `share-codes`。**需真机**:换密码并重启内核后,旧码 / 旧链接连不上、新码能连上。

## `/api/openbox/client-config`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/client-config` | `fetchClientConfig` (api/clientApp.ts) | OpenboxClientConfigIssue | () |
| PUT | `/api/openbox/client-config/enabled` | `setClientConfigEnabled` (api/clientApp.ts) | { enabled: boolean } | (enabled: boolean) |
| POST | `/api/openbox/client-config/file` | `fetchClientConfigFile` (api/clientApp.ts) | OpenboxClientBundle | (lan: string, publicBase: string) |
| POST | `/api/openbox/client-config/rotate` | `rotateClientConfig` (api/clientApp.ts) | OpenboxClientConfigIssue | () |

实现约定(M2,前三条):状态存在 `client-app.json`(与路由器 ID 同一文件)。`GET` 第一次读时生成配对码(8 个字符,取自去掉 I / O / 0 / 1 的 32 字符表,大写)和 nonce(16 位小写十六进制)并保存,**同步开关默认关**;其余字段 `routerId` / `routerName` / `lanAddresses` / `panelPort` 与 `client-app/info` 同源。`PUT enabled` 请求体必须是 `{"enabled": true|false}`(其它一律 400,上限 1 KiB),返回 `{enabled}`,不动配对码。`POST rotate` 换配对码和 nonce、`lastSyncAt` 清零、开关保持,返回换完的整份。三条响应都带 `Cache-Control: no-store`,配对码不写日志、错误响应里不出现。`lastSyncAt` 由 App 按 token 取配置(`GET /client/v1/:routerId/config/:token`)时更新。

`POST /client-config/file`(M2):请求体 `{lan, publicBase}`,两项都可以不传或为空,前后空白去掉;`lan` 只收空、IP 或主机名(字母数字 . - _,最长 253),`publicBase` 只收空或 http(s) 地址(要有主机名、不带账号密码、最长 2048),不合格 400(中文原因)且什么都不写,请求体上限 8 KiB。返回导出文件(前端当 `Record<string, unknown>` 原样存成 .json):`{format:"open-box-client-sealed", version:1, router:{id,name}, kdf:{alg:"pbkdf2-sha256",iterations,salt}, data, exportedAt?}`。**对齐上游**:密钥 = PBKDF2-HMAC-SHA256(配对码, salt, iterations, 32 字节),`iterations` 默认 20 万次;`salt` 每个封包随机 16 字节(base64url);`data` = base64url(iv(12) || ciphertext || tag(16)),AES-256-GCM,无 AAD。明文含 `{v, kind:"client-config", generatedAt, router, shareRegions, contentFilter?, importCode?}` 等,见实现;`importCode` 是 `openbox://import?v=2&r=&n=&lan=&port=[&pub=]&p=nonce`,与前端 `buildClientImportCode` 一致。内容过滤快照口径与下列公开同步相同。导出不看同步开关。响应 no-store。**与上游 App 互通**。

## `/client/v1/share`(App 取回共享服务器节点配置的公开接口,不在 `/api/` 下)

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/client/v1/share?sid=<服务器 id>&g=<代数>` | App 扫了 share 码(`openbox://share?...&g=代数&sid=服务器ID`)后取回封包;不需要登录,凭 sid 和代数访问,封包要用这台服务器的配对码才解得开 |

前端没有这个接口的调用(它是给 App 的),口径沿用本地分流的同步开关(`client-config/enabled`)、按来源 IP 的限速、`Retry-After` 和「不信任 `X-Forwarded-For`」。判断顺序:一、同步开关关着 403 `{error:"disabled"}`,只读状态文件,不进密码运算、不记失败;二、来源 IP 被锁 429 加 `Retry-After`;三、`sid` 不合格 / 这台服务器还没出过码 / `g` 和当前代数(常数时间比较)对不上 / 这台服务器已不在档案里,一律 404 `{error:"not found"}` 并给这个 IP 记一次失败(同一个失败计数);四、通过后 200 `{format:"open-box-share", v:1, routerId, sid, gen, exportedAt, seal}`,`seal` 是最近一次 `share-codes` 封好的那份(`exportedAt` 是封的时刻),不重新封、不进密码运算,也不更新 `lastSyncAt`(那是本地分流的)。链接停留在最近一次面板交来的版本:服务器改了而面板没再打开过「共享网络」页时,这里还是旧的;换码(`rotate`)会立刻让旧 `gen` 失效。内部错误只回「取回失败」,不带细节。响应 no-store,日志只记方法、路径和状态,query 不进日志。

## `/api/openbox/clients`

实现约定(M2):只读。目前只有 DHCP 租约(dnsmasq 租约文件,只收 IPv4、不含已过期的)一路,按 IP 从小到大排;`name` 没有主机名时是空串,没有 MAC 时不带 `mac`;读不到租约回 `{ "clients": [] }`,不报错。前端说明里「今天流量里出现过的来源 IP」等 `traffic*` 做了再并进来。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/clients` | `fetchKnownClients` (api/openbox.ts) | { clients: Array<{ ip: string; name: string; mac?: string }> } | () |

## `/api/openbox/config`

实现约定(M1):每次现算,不落盘、不校验、不动系统;`config.experimental.clash_api.secret` 返回 `***`。核心报错(如「出站名称重复」)原文放在 `error` 里返回 400;核心不可用 503。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/config/preview` | `fetchConfigPreview` (api/openbox.ts) | { config: OpenboxConfigPreview } | () |

## `/api/openbox/content-filter`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/content-filter` | `fetchContentFilter` (api/clientApp.ts) | OpenboxContentFilterList | () |
| POST | `/api/openbox/content-filter` | `saveContentFilter` (api/clientApp.ts) | OpenboxContentFilterList | (input: OpenboxContentFilterInput) |
| POST | `/api/openbox/content-filter/preview` | `previewContentFilter` (api/clientApp.ts) | { text: string } | (input: { dialect: OpenboxContentFilterDialect sourceUrl: string arguments?: Rec |
| POST | `/api/openbox/content-filter/restore-defaults` | `restoreContentFilterDefaults` (api/clientApp.ts) | OpenboxContentFilterList | () |
| DELETE | `/api/openbox/content-filter/{x}` | `deleteContentFilter` (api/clientApp.ts) | OpenboxContentFilterList | (id: string) |
| PATCH | `/api/openbox/content-filter/{x}` | `setContentFilterEnabled` (api/clientApp.ts) | OpenboxContentFilterList | (id: string, enabled: boolean) |
| GET | `/api/openbox/content-filter/{x}/source` | `fetchContentFilterSource` (api/clientApp.ts) | { text: string } | (id: string) |

实现约定(M2,自己的设计,依据前端 `OpenboxContentFilter*` 类型和 `ContentFilterCard.vue`、Surge / Loon / Shadowrocket 的公开文档,没有参照上游;路由器只存快照,不执行规则):
- 存储:记录在 `content-filter.json`,每份规则文本单独存 `<数据目录>/content-filter/<id>.txt`(存盘前规整:去 BOM、换行统一 `\n`、行尾去空白、结尾只留一个换行)。列表接口不读全部文本;`GET /content-filter/{id}/source` 取单份。上限:50 份、单份文本 512 KiB(与前端上传一致)、必须是 UTF-8。恢复出厂会连文本目录一起清。
- 列表 `{sets, sha256, size}`:`sha256` / `size` 对「启用的集合按 id 排序后的规范化内容」算(每份依次是 id、格式、文本,带长度前缀),算一次缓存,新建 / 更新 / 启停 / 删除 / 恢复默认时失效;没有启用的集合时是空内容的摘要、`size` 为 0。`sets[]` 的 `updatedAt` 是 RFC3339(UTC);`skipped` 为 0 时不输出;`arguments` 只在有值时输出,形如 `{values:{名字:值}}`。
- `POST /content-filter`(新建 / 更新,回整份列表):`id` 空 = 新建(默认启用),有 id = 更新(不存在 404,启用状态不变);`name` 必填(最长 80 个字符),`dialect` 取 `surge` / `quantumultx` / `loon` / `shadowrocket` / `stash`。文本来源按顺序:`text` 非空白 → 直接用(不再代入参数);否则 `sourceUrl` 有值 → 后端抓取并代入参数;否则更新时沿用已存的文本(只改名 / 格式);都没有 400。`arguments` 没传 = 更新时沿用已存的值(前端「立即更新」不带参数),传了(含 `{}`)= 整个替换;值只能是字符串 / 数字 / 布尔,最多 50 个,名字不含花括号。至少要认出一条规则或脚本,否则 400「没有认得出的规则或脚本」。
- `POST /content-filter/preview`:抓取 `sourceUrl`(http(s),8 MiB 上限,超限报错不截断)、代入参数、规整、按格式校验,回 `{text}`,不保存。抓取失败 502,链接不合法 400。
- 参数代入:只做文本里的 `{{{名字}}}` → 值(名字两侧空白忽略);没给值的、值不是标量的保持原样,不做默认值、条件或别的语法。
- 计数(逐行、按段落,认不出的行不报错,注释 `#` `;` `//`、空行、元信息行和不关心的段 MITM / General 等不计):`ruleCount` = 规则段里认得出的行,`scriptCount` = 脚本条目或带脚本的重写,`skipped` = 这些段里认不出的行。Surge / Shadowrocket:`[Rule]`(规则类型名认得才算)、`[URL Rewrite]`(末词是 reject* / 302 / 307 / header)、`[Header Rewrite]` / `[Body Rewrite]`(`http-*` 开头)、`[Map Local]`(带 `data=` / `data-type=` / `data-path=`)算规则,`[Script]` 里带 `script-path=` 的算脚本;Loon:`[Rule]`、`[Rewrite]`(第二个词是 reject* / 302 / 307 / header* / mock-* / request-* / response-* 算规则,`script-*` 算脚本)、`[Script]`(带 `script-path=`)。第一个段头之前的行按规则行算(纯规则集文件没有段头)。
- Quantumult X:`[filter_local]`(`host` / `host-suffix` / `host-keyword` / `host-wildcard` / `ip-cidr` / `ip6-cidr` / `ip-asn` / `geoip` / `user-agent` / `url-regex` / `final`)算规则;`[rewrite_local]` 的行形如 `<正则> url <类型> [值]`,类型是 reject* / 302 / 307 / header / request-* / response-* / echo-* / jsonjq-* / mock-* 算规则,`script-*` 算脚本;`[task_local]` 里带 `.js` 的 cron 行(5 段时间 + 脚本路径)或 `event-*` 行算脚本。`[rewrite_remote]`(别的文件的链接)、`[mitm]`、`[general]` 整段忽略;没有段头的文件按 `[filter_local]` 的规则行算。
- Stash(YAML 覆写文件,不做完整 YAML 解析,只按缩进逐行认):顶层 `rules:` 的每个 `- 规则` 认得出的算规则;`http:` 下 `url-rewrite` / `header-rewrite` / `body-rewrite` 是字符串列表,口径同 Surge;`map-local` 每个条目算一条规则,`script` 每个条目算一个脚本(条目是多行映射,只数 `- key:` 开头的那一行,条目里嵌套的列表不数);`cron:` 下 `script` 的每个条目算一个脚本。`mitm`、`script-providers`、`name` / `desc` 等其它键整段忽略。
- 五种格式都已支持;格式字符串不是这五种之一回 400。
- 同步给 App:启用的集合连文本一起并进本地分流的同步明文(`client-config/file` 导出与 App 按 token 取配置共用,字段、上限与 409 见上面 `client-config` 一节);实现是 `contentfilter.Service.Snapshot`,持着服务的锁一次读出记录、文本和摘要,所以拿到的是同一时刻的内容。
- 恢复默认:随包默认放在内嵌的 `internal/contentfilter/defaults.json`(对齐上游 三份:综合省流 / Youtube-Surge / Youtube-补丁)。每份默认回到随包内容和启用状态、被删的补回、自己加的保留;若将来 defaults 为空则 = 列表清空(按钮不报错)。
- 错误:400 参数 / 内容不合法,404 没有这份规则集,502 抓取失败,500 其它;`{error}` 为中文信息。

## `/api/openbox/defaults`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/defaults/groups` | `fetchDefaultNodeGroups` (api/openbox.ts) | { groups: OpenboxUserGroup[] } | () |
| GET | `/api/openbox/defaults/routing` | `fetchDefaultRouting` (api/openbox.ts) | { routing: OpenboxProfileRouting } | () |

> 实现约定(M1):`defaults/groups` 由 openbox-core 的 `normalizeGroups` 补全,核心不可用时 `503`。默认值的取舍见 `docs/DESIGN.md` 第 8 节。

## `/api/openbox/deploy`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/deploy` | `deployNow` (api/openbox.ts) | — | () |
| GET | `/api/openbox/deploy/state` | `fetchDeployState` (api/openbox.ts) | { state: OpenboxDeployState } | () |

实现约定(M5):`POST /deploy` 做一次完整部署(生成配置 → 落盘本地规则集 → `sing-box check` → 备份并原子替换 → 重启 / 启动 → 健康检查 → 失败回滚,详见 `internal/singbox/deploy.go`),同一时刻只允许一次。响应体恒为 `{ok, stage, message, badTags}`(回滚过另带 `rolledBack: true`),`stage` 取 `running` / `conflict` / `validate` / `start` / `verify` / `error`;状态码:成功 200,`conflict`(内核没在运行、而别的代理服务正在运行,所以没启动)和「已有部署在进行」409,`validate` 422,`start` / `verify` 502,其它 500——前端 `deployNow` 不看状态码,只读响应体。`GET /deploy/state` 回 `{state: {stage, message, at, badTags}}`,是最近一次部署的结果(毫秒时间戳 `at`),存在数据目录的 `deploy-state.json`、重启后仍在,从没部署过是 `stage:"idle"`、`at:0`;「已有部署在进行」的拒绝不记。面板的「部署」和 DNS 过滤的应用都会记。**DNS 接管**(档案 `dns.mode = dnsmasq` 时 dnsmasq 把查询转给内核,见 `internal/system/dnstakeover.go`):校验通过后、替换配置并重启内核**之前**先撤销接管(内核重启的几秒里 dnsmasq 不能还指着它),撤销不成功就不动手(`stage:"error"`,配置和内核都没碰);内核健康之后(含回滚后旧配置又健康)按 `dns.mode` 对齐,等内核的 DNS 入站应答最多 20 秒。对齐的结果附在 `message` 后面(例如「dnsmasq 已改为把查询转发给内核」),对齐失败**不改变** `ok`——内核是好的,接管那边出错时已自动恢复原状,`message` 里说明「DNS 保持原样」。校验没过的部署不会碰接管。

> **2026-12-23 526 入口旁路对齐**：`POST /deploy` 生成的 sing-box `config.meta.json` 中，`firstLayer.nativeBypass` 生效时 526 带 `via: "nft"|"route"`（`buildInputs.nativeBypass` 不带 `via`）；纯 TUN（`tun.autoRedirect=false` 或 `dns.mode=off`）`firstLayer.entryMode` 固定 `{mode:"blacklist",reason:"没有 nft 重定向(纯 tun),入口名单不能在线换,只用黑名单",needSets:[],needCidrs:0}`；`flip.bypassContent` 对裁剪过的集合写 `sha:<sha1(join(cidrs,"\n")) 前 16 位>`（未裁剪 `full`、未放行 `placeholder`）。纯 TUN 配置经两阶段把解析后的 nativeBypass 传回 core，tun `route_exclude_address_set` 与 `route.rule_set` 含 `obflip-byp-*` 动态集；原因文案用「目标分流」。

> **2026-12-23 526 Mihomo FakeIP 关闭（仅 IP 规则）**：mihomo `config.meta.json` 在 `autoRedirect` 下始终带 `firstLayer.directIpBypassCount`（直连 IP 计划条数）；白名单入口另带 `sourceScopedFallback: true`。`entryMode.reason`/`nativeBypass.reason` 在 FakeIP 关闭、`directBypass=false`、白名单等情形分别使用 core 的 526 原文/固定说明；`directBypass=false` 时 `nodeDirectResolution` 保留 `{key,cidrs:null}` 且不解析节点直连 CIDR；DNS `split=false` 时 `mihomo.yaml` 不生成 `ob-dns-*` nameserver-policy/provider。

## `/api/openbox/diagnostics`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/diagnostics` | `fetchDiagnostics` (api/openbox.ts) | Record<string, unknown> | () |

实现约定(M5):响应是一份自由格式的 JSON(前端只是把它存成文件),顶层有 `generatedAt`、`redacted`、`note`、`backend`、`firmware`、`kernel`、`services`、`config`、`profile`、`logs`。只读;每块独立,读不到只在那一块写 `error`。`config` 是正在使用的内核配置(脱敏后的 `content`),不是合法 JSON 就不放内容;`profile` 是脱敏后的档案;`logs.core` / `logs.panel` 是两个服务最近 200 行日志(数组,或 `{error}`)。凭据、节点地址、订阅链接、SNI、传输路径都会被抹掉,脱敏规则见 `internal/diagnostics/redact.go`;日志里可能留有访问过的域名,所以包里提醒用户发出去之前自己再看一遍。

## `/api/openbox/dns`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/dns/flush-cache` | `flushDnsCache` (api/openbox.ts) | OpenboxDnsFlushResult | () |
| GET | `/api/openbox/dns/region-detect` | `fetchDnsRegionState` (api/openbox.ts) | OpenboxDnsRegionState | () |
| POST | `/api/openbox/dns/region-detect` | `detectDnsRegion` (api/openbox.ts) | OpenboxDnsRegionDetect | () |
| POST | `/api/openbox/dns/upstream-test` | `testDnsUpstream` (api/openbox.ts) | OpenboxDnsUpstreamTestResult | (payload: OpenboxDnsUpstreamTestPayload) |
| GET | `/api/openbox/dns/wan` | `fetchWanDns` (api/openbox.ts) | { servers?: string[] } | () |

> 实现约定(M2):`dns/wan` 只读,回 `{ "servers": string[] }`(读不到是空数组,不报错);服务器取自 netifd / systemd-resolved 记录的上游文件,不读指向本机的 `/etc/resolv.conf`(顺序见 `internal/system/wandns.go`)。

> 实现约定(M2):`dns/region-detect` 的 GET 回 `{ pending, region }`(`pending` 只在一次判断进行中为真,`region` 取档案 `dns.region`);POST 按出口公网 IP 判一次,回 `{ region: "cn" | "intl" | null, ip, error? }`,判不出来仍是 200、`region` 为 null;只查不写档案,不在启动时自动判。

> 实现约定(M2):`dns/flush-cache` 只接受 POST,回 `{ kernel, rewrite, dnsmasq, resolved, nodeDirectUpdated }`(每层是否清成功,各层独立;JSON 字典序);`kernel/dnsmasq/resolved` 至少一层成功是 200,全都没清掉是 503 加 `error`。v0.1.521 顺序:刷新节点直连 IP → 内核 `POST /cache/dns/flush` → `dnsrewrite.Server.Invalidate()` → dnsmasq SIGHUP / `resolvectl flush-caches`;`rewrite` 不参与 200 判定,`nodeDirectUpdated` 仅在 sing-box source 规则集内容实际变化时为 true;只让缓存失效,不改配置、不重启。

> 实现约定(511 对齐):`dns/upstream-test` 只接受 POST,请求 `{ side: "direct" | "proxy", server, protocol, port?, bootstrap? }`。`side` 只认 `direct` / `proxy`;`protocol` 必填且区分大小写,只认 `udp` / `tcp` / `tls` / `https`(不再按 side 缺省);`port` 缺省按协议 `udp/tcp=53`、`tls=853`、`https=443`,显式值必须 1~65535(`null` 当缺省)。`server=wan` 固定直连 UDP 53 并测系统上游 DNS 第一台(读不到按地区退回并在 `note` 说明)。其它地址按协议 511 校验:`udp/tcp` 只收裸 IP;`tls` 收 IP / 域名(含单标签)/ `tls://host[:port]`;`https` 只收完整 `https://` URL(不带查询串、用户信息、片段,端口以 URL 内嵌优先)。`bootstrap` 为 `{server(IP|wan), protocol(udp|tcp), port}` 时作为解析 DoT/DoH 主机名的解析器(未指定用本机解析),`null`/省略忽略。不合法回 400 加 `error`,没有 sing-box 或核心不可用回 503。做法按 462 `api/dns-upstream-test.mjs` 与 511 实测:写临时配置跑 `sing-box tools fetch -c <配置> <directTestUrl>`(15s 上限),`describeFetchFailure` 从 stderr 取 `lookup <host>:` 原因并映射 511 文案;DNS 成功但取测速地址失败回 `ok:true` + `warning:"解析成功,但取测速地址失败:<原因>"`,`ms` 是完整进程耗时;直连失败回 `ok:false` 和真实 `ms`(拒绝约 90ms、静默超时约 10s)。配置含候选上游(DoH URL 拆主机/端口/路径,主机名用 bootstrap 或本机解析器,`ipv6` 决定 strategy,Linux 带 `route.default_mark=0x2024`);代理侧按 `penetration.QueryWithOptions` 以 udp/tcp 与端口做目标分流:拒绝直接报错,命中直连/站点集选直连写 `按目标分流,<server> 走直连(「owner」)` 并从路由器直连测,走节点则取该线路节点出站与节点 DNS 解析器并把候选上游 detour 到节点,输出 `via`(逐跳 ` → `)/`chain`/`policy`。

## `/api/openbox/dns-filter`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/dns-filter` | `fetchDnsFilter` (api/openbox.ts) | DnsFilterStatus | () |
| PUT | `/api/openbox/dns-filter` | `saveDnsFilter` (api/openbox.ts) | — | (settings: DnsFilterSettings) |
| POST | `/api/openbox/dns-filter/apply` | `applyDnsFilter` (api/openbox.ts) | DnsFilterStatus | (update = false, listId = '') |
| GET | `/api/openbox/dns-filter/preview?{x})}` | `fetchDnsFilterPreview` (api/openbox.ts) | DnsFilterPreview | (url: string, search: string, page: number, pageSize = 20, action: DnsFilterPrev |
| GET | `/api/openbox/dns-filter/records?{x})}` | `fetchDnsFilterRecords` (api/openbox.ts) | { rows: DnsFilterRecord[]; total: number; page: number; pageSize: number } | (search: string, result: string, page: number, pageSize = 20) |
| GET | `/api/openbox/dns-filter/summary` | `fetchDnsFilterSummary` (api/openbox.ts) | DnsFilterSummary | () |

实现约定(M2):`apply` 请求体可空,`{ update?: bool, listId?: string }`:`update` 为真重新下载启用的名单(带 `listId` 只重下那一份),否则只下载没有缓存的;之后编成规则集并走一次完整部署,成功返回新的状态。关闭过滤时也走 `apply`(把规则撤下来),不下载名单。错误码:409 = 已有应用在进行,或内核没在运行(名单已更新保存但没应用,不会替用户启动内核);400 = 没有这份名单 / 一份能用的名单都没有;500 = 部署失败(`error` 里写着回滚情况);503 = 没接应用服务。GET 返回的 `lists[id].error` 是上次下载 / 解析失败的原因(失败时沿用上次的缓存),`pending` 表示设置与已应用的不一致。

实现约定(M2,`records` / `summary`):数据来自 dnsmasq 的查询日志文件(启动参数 `-dns-query-log` / 环境变量 `OPENBOX_DNS_QUERY_LOG`,默认空 = 不读;后端只读这个文件,不改 dnsmasq 配置)。没有日志来源时两个接口照常回 200:`records` 是空页,`summary` 的各项数字为 0、`averageMs` 为 `null`、`hourly` 仍是 24 项、`connected` 为假;`DnsFilterStatus.connected` 同样取自日志是否在读。`records`:新的在前,`result` 为空是全部、`dnsmasq` 是 dnsmasq 自己答的(`cached` + `local`)、其余按 `blocked` / `allowed` / `error` / `unknown` / `cached` / `local` 精确匹配,`search` 在域名、来源地址、名单名里找子串(不分大小写),每页最多 100 条(默认 20),页码超出时收回到最后一页;`via` 恒为 `dnsmasq`,`elapsed` 只有上游应答的才有(毫秒,按后端读到 query 行和 reply 行的时间差算,没有就是 `null`),`list` 只有 `blocked` 的有。`blocked` 的判断:dnsmasq 日志里被拦的域名和真不存在的域名一样是 NXDOMAIN,所以应答是 NXDOMAIN 时拿域名和配对查询记录的 `QType` 对一遍已应用的名单(规则与 core 的 `dnsFilter` 一致,含 `$dnstype`/`$denyallow` 条件),对上才标 `blocked`;过滤没启用、没应用过、读不到名单缓存时一律不标。`summary`:最近 24 个整点小时(含当前这一小时,旧的在前),`hourly[].hour` 是该小时开始的毫秒时间戳,`elapsed` 是耗时总和(毫秒)、`timed` 是有耗时的条数,`topDomains` 取前 10。记录在内存里最近 2000 条,统计保留 48 小时,每 30 秒有变化就落盘到数据目录的 `dns-query-log.json`。

> 511 对齐补充:过滤产物与名单缓存同在 `<DataDir>/dns-filter/`,规则集 tag 按 511 命名 `dns-filter-<名单id>-block|important|allow|allow-important`(分片追加 `-2`/`-3`…)、用户放行 `dns-filter-user-allow`(不再带内容哈希);`applied.key` / 部署元数据 `dnsFilter.key` / core 期望 key 统一用 511 `filterKey`(`SettingsKey511`,默认档案 `9c84f4ffb8b87c31`)。`apply` 同时写 mihomo 过滤产物 `<DataDir>/mihomo/filter-<key>.json`(`{names, rules, sets}`,成功部署后清理旧文件),mihomo 装配在有该文件且过滤开启时把路径写进 `dns.openbox-dns-policy.filter`。`/api/openbox/config/preview` 在档案开了过滤但对应产物未就绪时按 511 返回 500 `{"message":"域名过滤名单尚未准备好,请更新名单后应用 DNS 设置"}`(不再悄悄当作关闭)。解析器对齐 462/511 语法:支持 `||`/`|`、`^`、通配符 `*`→`domain_regex`、`/regex/`、`$important`、`$dnstype=A|AAAA`(含 `~` 取反)、`$denyallow=...`、`$dnsrewrite=0.0.0.0|::`、hosts 仅 `0.0.0.0`/`127.0.0.1`/`::`;分组保序去重、单行 UTF-16 >4096 或识别行数 >250000 拒绝、`chunkRules` 每份 25000 条且大规则切段保留附加条件;正文按 JS `Buffer.toString('utf8')` 宽松解码(二进制字节→U+FFFD/控制字符,不整份拒绝),预览对空/注释/二进制均返回 200 解析结果,0 条规则在 `apply` 点名更新/更新全部时返回 400 `<名单名>: 名单没有可用的 DNS 规则（不接受网页或空正文）` 并记失败状态 `{count:0,unsupported:0,updatedAt:0,error,failedAt,failedUrl}`;预览返回 511 `ruleCount`/`count`/`unsupported`/`unsupportedExamples`;用户 `allowDomains` 编成单条规则集(精确/泛域名,泛域名只匹配子域),mihomo sets 仅 `domain`/`domain_suffix` 排序去重。

## `/api/openbox/factory-reset`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/factory-reset` | `factoryReset` (api/openbox.ts) | OpenboxFactoryResetResult | () |

实现约定(M5,`internal/factoryreset`、`internal/api/factoryreset`):无请求体,需要登录。响应 `{ok, seeded, profileSeeded, kernelStopped}`:`seeded` 固定是 2(档案、节点组;它们没存过就按随包默认算,所以「重新播种」就是删掉存的文件,不写任何默认内容;前端不读这个字段),`profileSeeded` 恒为 true,`kernelStopped` 为真表示清完时内核服务确认不在运行(没有服务管理器、管不了内核时是 false)。
顺序:一、同一时刻只做一次,并且和部署互斥(另一次在进行 / 部署在进行 → 409,什么都没动);二、**先停内核**:先撤销 DNS 接管,再停服务,再确认真的停了,任何一步不成功就**一份数据都不删**,回 500「为安全起见没有清除任何数据:…」,数据和密码原样,可以排查后重试(读不到服务管理器 = 没有 procd / systemd 时跳过这一步);三、逐项清:DNS 查询记录、每日流量、故障转移(检测管理器的计划和 `failover.json`)、生成的内核配置(`config.json`、`config.prev.json`)、规则集目录和 DNS 过滤名单缓存(目录本身留着)、内核缓存 `cache.db`、状态目录里全部 `.json`(订阅、节点、节点组、档案、面板设置、背景图、共享网络、客户端 App、延迟历史、部署记录……;新增的状态文件自动包含)。一项失败不拦后面的;四、**访问密码和登录会话放最后**:前面只要有一项失败就不清密码,回 500 并写明已清和失败的项(面板不能在旧数据还留着时变成没有密码,再点一次即可重试)。
不删:`dns-takeover.json`(DNS 接管的撤销记录)、`certs/`(自签证书和密钥,是设备身份,不是用户设置)、内核服务的开机自启设置、后端自己的程序和随包规则库。重置完内核是停止状态,配置文件已删,要「部署」一次才会重新生成并启动。整个过程不随请求断开而中断(总时限 5 分钟)。

## `/api/openbox/bandwidth`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/bandwidth` | `fetchBandwidthStatus` (api/openbox.ts) | OpenboxBandwidthStatus | () |
| POST | `/api/openbox/bandwidth/subscriptions/{id}` | `queueSubscriptionBandwidth` (api/openbox.ts) | OpenboxBandwidthQueueResult | (id) |
| POST | `/api/openbox/bandwidth/nodes/{name}` | `queueNodeBandwidth` (api/openbox.ts) | OpenboxBandwidthQueueResult | (name) |

实现约定(`internal/bandwidth`、`internal/api/bandwidth`;2026-11-04 回退旧实现后按前端 `BandwidthSettingsCard`、`OpenboxBandwidth*` 类型和 sing-box 公开文档重写,STATUS 的 M4「带宽择优」条目记着前五刀)。三个接口都需要登录,响应都带 `no-store`。

- **`GET`**:返回 `{settings, nodes, dailyBytes, running, lastError, updatedAt, measurements, pendingBySubscription}`。`settings` 是档案 `bandwidth` 规整后的值(没设就用默认);`nodes` 是「所在订阅启用、且开了定期带宽检查」的节点数;`dailyBytes` 是估算的每日用量 = `24 / intervalHours × maxDownloadMB × nodes`(换成字节);`measurements` 以节点名为键,含最近一次样本(`at`、`mbps`、`failed`、`lowerBound`)、`enabled`(订阅开了定期检查)、`pending`、`requestedAt`、`completedAt`、`error`、`reason` 和 `history`;排队中的节点会合并进来并标 `pending`。读档案或节点列表出错回 500。
- **`POST /subscriptions/{id}`**:把这个订阅下的全部节点排进队(不看订阅有没有开定期检查,手动触发都算)。已经在队里的不重复排,计入 `joined`。响应 `{queued, joined, requestedAt, pendingBySubscription}`。**只认已启用订阅的节点**:订阅 id 不存在或订阅已停用时不报错,`queued` 都是 0。
- **`POST /nodes/{name}`**:把单个节点排进队,响应同上。**节点名在节点列表里找不到时也照样排队**(订阅 id 记为空串),为的是前端不空转;真正测的时候才会失败。
- 方法不对由 `httpx.Methods` 回 405;带宽服务没装配时三个接口回 503「带宽服务不可用」。

测速与调度:

- 排队只是记在内存里,真正测速由后台循环做:`Loop` 每 15 秒一轮,先按周期入队、再取队里一个节点测一次(同一时刻只测一个)。进程启动时先读回上次保存的测量。
- **按周期入队**(`EnqueueDue`):只排「订阅启用 + 订阅开了 `bandwidthCheck`」的节点,且已到下一次测速时刻(从没测过的直接排;已在队里的跳过):`intervalUnit` 是 `hours` 时是距上次完成满 `intervalHours`;是 `days` 时是上次完成那天(本地时区的日历日)往后数 `round(intervalHours / 24)` 天(至少 1 天)、当天 `startHour` 点整(`Settings.NextDue`,按日历日期推算,夏令时切换日也还是当地整点)。
- **怎么测**:临时起一个 sing-box 出站,经被测节点下载,读满 `maxDownloadMB` 就停;下载地址取档案 `testUrl`,没有就用默认的 Cloudflare 测速地址。超时按上限估算,最少 30 秒、最多 3 分钟。读满上限时 `lowerBound` 为 true,表示真实速度不低于 `mbps`。节点找不到、配置生成失败、探测失败都记成一次失败样本(`failed`,带 `error` 和 `reason`),并写进 `lastError`;下一次成功会清掉 `lastError`。没有装配测速器时一律记失败(`measurer not configured`),不会悄悄直连外网。
- **历史**:每个节点最多保留 48 条样本,落盘到状态目录的 `bandwidth-history.json`。保留时长跟随档案 `traffic.keepMonths`(按每月 30 天,取 1~24 个月,最少 24 小时),不写死 24 小时(对齐上游的口径)。

相关的校验和字段(不在这三个接口里,但配套):

- **档案 `bandwidth`**:`{intervalHours, intervalUnit, maxDownloadMB, startHour, endpoint, customUrl}`,`intervalHours` 是 1~720 的整数(最长 30 天;面板可按「天」输入,折成小时存)、`intervalUnit` 是 `hours` / `days`(只决定面板怎么显示,默认 `hours`)、`maxDownloadMB` 是 1~1024 的整数,`startHour`(对齐上游)是 0~23 的整数、按天测试时每天几点开始(本地时间,默认 4,按小时测试时不起作用);默认 12 小时、64 MB、4 点、endpoint cloudflare。511 实测规整口径:`intervalUnit`/`startHour` 只在补丁显式提供时落盘;`endpoint` 取 cloudflare/apple/cachefly/custom,`customUrl` 只收公开 https 且 endpoint=custom 时必填;补丁显式带 `customUrl:""` 时清空旧值(切回内置站点用),不带则保留旧值。`GET /api/openbox/bandwidth` 的 `settings` 键序为 `intervalHours, intervalUnit?, startHour?, maxDownloadMB, endpoint, customUrl?`:未显式设置的单位不输出,`startHour` 仅在单位为 `days` 时输出(单位 hours 时即使档案存了 startHour 也不回)。不是对象、单位不认得、`startHour` 不是 0~23 的整数或其它项超出范围回 400。这个键是测速参数,不进内核配置,已列入 `profileKeyIgnored`,改它不会让服务状态误报「需要重启」。
- **档案 `nodeScoreWeights`**:`{latency, download, jitter}`,节点评分三项权重(百分点)。三项必须齐全,每项 0~100 的数(可以是 0、可以有小数,按 10 位小数规整),合计 100(容许 1e-6 的浮点误差);没设就是 40 / 30 / 30;缺项、越界、合计不是 100 或不是对象回 400。`/api/openbox/node-quality` 的节点与订阅分数按它算:某项权重为 0 就不计入,测到的项权重全是 0 时按等权重算。同时它也写进内核配置:档案整份交给 core,core 把它写成开着带宽择优的 urltest / loadbalance(含故障转移多节点自动页签的内部 urltest)的 `node_score_weights`(补丁版 sing-box 的字段,`{latency, download, jitter}`);没开带宽、`disableBandwidth` 的客户端配置、权重不合法时不写,内核用固定的 40 / 30 / 30。所以改它会在 `pendingRestart` 里记「节点」(`bandwidth` 档案键仍不进配置、不提示重启)。
- **节点组 `bandwidth`**:必须是布尔(启用带宽择优),可以不带;其他类型回 400「节点组 … 的 bandwidth 必须是布尔」。组上为真时由 core 把 `bandwidth: true` 写进 urltest / loadbalance 出站(和故障转移多节点自动页签里的内部 urltest),内核自己择优,**后端不改组成员顺序**。客户端配置的 `disableBandwidth` 选项不写。
- **订阅 `bandwidthCheck`**:创建和修改订阅时落盘,只决定自动入队,不进 sing-box 配置。

没做、需真机:测速经临时 sing-box 出站走节点,沙箱里没法验真实速度;`lowerBound`、超时和失败样本的表现、`dailyBytes` 的估算是否合理,都要在路由器上挂一个开了带宽择优的组、再给订阅打开定期检查后观察。

## `/api/openbox/failover`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/failover/recheck` | `recheckFailover` (api/openbox.ts) | { ok: boolean } | (id: string, signal?: AbortSignal) |
| POST | `/api/openbox/failover/refresh` | `refreshFailover` (api/openbox.ts) | { ok: boolean } | () |
| GET | `/api/openbox/failover/status` | `fetchFailoverStatus` (api/openbox.ts) | OpenboxFailoverStatus | (signal?: AbortSignal) |

实现约定(M4):部署成功后后端把故障转移计划存成配置目录里的 `failover.json`(启动时也先载入它),并让检测管理器换上新计划(没变的组保留数据、变了的从头来,马上按新计划对齐内核当前的选择)。后台每秒让管理器看一遍各组,到时间的组开一轮检测(`internal/failover` 的 `Manager`,经内核控制接口测各页签、确认后才切换;内核没在运行就读不到、不测不切、稍后重试)。`GET /status` 用这份计划加这次读到的内核选择(`GET /proxies`)算出每个组的 `currentLaneId`、`kernelNow` 和各页签的 `kernelNow`(以这次读到的为准,读不到内核时退回管理器上一轮记的),再叠上管理器的运行数据:`status`(管理器的:`pending` 还没测过第一轮 / `ok` / `backup` / `failing` 当前页签在连续失败 / `reject` / `unknown`;管理器说 `unknown` 而这次读到了内核时用按内核选择算出的)、`lastError`、`currentSince`、`lastSwitch`、`lastRoundAt`、`nextRoundAt`、`inFlight`、`round`、`manualRecheck`,各页签的 `health` / `failStreak` / `upSince` / `confirmed`(以及 `role`: `primary` / `backup-1` / `backup-2`…),以及每个节点的检测结果(`ok` / `delay` / `at` / `reason` / `kind` / `error`;还没测过的有效节点是 `null`);顶层 `running` 是管理器有没有组在管,`probes` 是 `{interactive, background, limit, throughputPerSec, demandPerSec}`:`background` 是此刻在测的节点数、`limit` 是全局名额(4),`demandPerSec` 是按各组间隔每秒要测几个(上限),`interactive` 恒为 0、`throughputPerSec` 没统计为 `null`。`paused` 恒为空串、`version` 为 `null`、`reorder` 为 `null`(没有暂停和「按新顺序重选」这两个功能)。`POST /refresh`:所有组马上重排一轮(进行中的一轮作废),回 `{"ok":true}`;整组盘点间隔未到时只重排决策、不发节点探测(与上游 526 一致)。`POST /recheck`(`{"id":"组 id"}`):这个组的节点强制全测一遍,回 `{"ok":true}`,组不存在 404、请求体不对 400。

## `/api/openbox/groups`

实现约定(M1):组存 `groups.json`(经 core `normalizeGroups` 补全,含内置直连 / 拒绝),没存过时 GET 返回默认节点组(不落盘)。PUT 整份覆盖:名字留空由核心补「分组-N」;组与组重名、与节点(含启用的链式代理)重名返回 400;按 id 对比旧档,改名的组在 `renamed` 里返回,其它组(含故障转移页签)对它的引用自动迁移;`dangling` 是既不是节点也不是组的成员;`dropped` 是核心 `emitGroups` 判定要丢弃的组(成环,`reason: "cycle"`)。`availableNodes` = 已启用订阅的节点(带订阅名 / id、改名识别出的地区名)+ 启用的链式代理(`chain: true`、`upstream`);`subscriptions` 含停用的订阅;`availableGroups` = 已启用的**用户组**名;内置直连 / 拒绝(`kind=direct/block`)不计入(2026-12-22 对齐 511 实测 `.5` 仅返回 `所有-自动`/`所有-手动`)。核心不可用返回 503。 动态组可带 `subscriptionIds`(订阅范围,只对动态组保留):只在这些订阅的节点里按关键词挑,留空 = 所有非链式节点;范围里写 `chain-proxy` 时链式代理节点也是候选(`availableNodes` 里链式节点的 `subscriptionId` 就是 `chain-proxy`),链式节点的上游线路绕回这个组就不收;老记录的单个 `subscriptionId` 读入时折进数组。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/groups` | `fetchNodeGroups` (api/openbox.ts) | OpenboxGroupsPayload | () |
| PUT | `/api/openbox/groups` | `saveNodeGroups` (api/openbox.ts) | — | ( groups: OpenboxUserGroup[], ) |

## `/api/openbox/kernel`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/kernel/version` | `fetchKernelVersion` (api/openbox.ts) | OpenboxKernelVersion | () |
| GET | `/api/openbox/kernel/switch/preflight?kernel=sing-box\|mihomo` | `fetchKernelSwitchPreflight` (api/openbox.ts) | `{kernel, checks}` 或 NDJSON | (`Accept: application/x-ndjson` 时流式) |
| GET | `/api/openbox/kernel/mihomo/compatibility` | `fetchMihomoCompatibility` (api/openbox.ts) | `{blockers: string[], problems: string[]}` | () |
| POST | `/api/openbox/kernel/switch` | `switchRouterKernel` (api/openbox.ts) | `{ok, code, stderr, warning?}` | (`{kernel}`;预检不过 / 起不来都是 200 + `ok:false`,原因在 `stderr`) |

预检固定 8 项、固定顺序:`target`(目标内核可执行,且不是当前内核)→ `system`(TUN 设备与内核服务脚本)→ `conflicts`(其它代理工具在跑)→ `compatibility`(切到 Mihomo 时问 core;切到 sing-box 回 `notApplicable`)→ `rulesets`(配置引用的规则集就位)→ `config`(生成目标内核配置并跑内核自检)→ `firewall`(入口 nft;sing-box 一侧没有,回 `notApplicable`)→ `dnsGuard`(切换期间的 DNS 接管;`dns.mode` 不是 dnsmasq 时回 `notApplicable`)。状态只有 `passed` / `failed` / `blocked` / `notApplicable`,前面有一项 `failed` 时 `rulesets` / `config` / `firewall` / `dnsGuard` 回 `blocked`。NDJSON:每查完一项一行 `{"check":{"id","status","details"?}}`,最后一行 `{"done":true,"kernel":"…"}`;`kernel` 不合法回 400。

## `/api/openbox/latency-history`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/latency-history` | `fetchLatencyHistory` (api/openbox.ts) | { history: OpenboxLatencyHistory; updatedAt: number } | () |
| POST | `/api/openbox/latency-history/samples` | `postLatencySamples` (api/openbox.ts) | { ok: boolean; history: OpenboxLatencyHistory } | (samples: Array<{ name: string; time: string; delay: number }>) |
| POST | `/api/openbox/latency-history/sync` | `syncLatencyHistory` (api/openbox.ts) | { history: OpenboxLatencyHistory } | () |
| GET | `/api/openbox/latency-history/version` | `fetchLatencyHistoryVersion` (api/openbox.ts) | { updatedAt: number } | () |

实现约定(M3):样本 `{time, delay, node?}` 的 `time` 是 RFC3339、`delay` 是毫秒(0 = 不通),节点组的样本带 `node`(当时选中的节点),节点自己的没有;每个名字只留最新 10 条(旧 → 新),同一时刻只留一条,最多记 5000 个名字。`samples` 一次最多 500 条,名字不能为空或超过 200 个字符、时间要合法、延迟 0 – 600000,**任何一条不合法整批 400、什么都不记**;请求体上限 256 KiB(413)。`sync` 读一次内核的 Clash API `GET /proxies`,把各代理的测速记录合进来(`delay` 为 0 的不记);内核读不到不是错误,照样回现有的历史。`updatedAt`(毫秒)只在内容真有变化时才更新,没变化也不写盘。

实现约定(M4,定时采集):后端每 30 秒自己读一次内核,把自动择优组测出的新结果合进历史(与 `POST /sync` 是同一段逻辑),浏览器没开着也不丢样本;内核没起来时不记、不报错;没有新结果时不写盘、`updatedAt` 不变。

> **2026-12-22 511 对齐补充**:样本形状新增可选 `url` / `expected` / `src` / `reason` / `node`（节点与自动测速组样本带 url/expected；普通 selector 组样本带 node 不带 url/expected；手动测速样本 `src:"probe"` 且带实际 url/expected）。`sync` 只在读内核成功时同步维护当前名字集合：当前不存在的名字移入 `archive`（API 不返回，同名回来取回），跳过 GLOBAL/内置直连/拒绝/带内置 node 的组样本，回填旧样本字段；`samples` 仍接受 500 条/请求、非法整批 400。

## `/api/openbox/node-info`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/node-info/{x}` | `fetchNodeInfo` (api/openbox.ts) | OpenboxNodeInfo | (tag: string) |

实现约定(M3,仅 `GET node-info/{x}`):`x` 是节点的 tag(需 URL 编码);先在已启用订阅的节点里找,再找档案里启用的链式代理(名字就是 tag),都没有 404。`protocol` 是从外到内的协议层(类型、传输类型、`tls`、`reality`),`port` 为 0 时是 null,链式代理带 `detour`(= 它的 `upstream`)。入口地址:服务器是 IP 就直接用,是域名就用系统解析器解析(超时 5 秒),v4 / v6 分开并排序,sing-box 的 fake-ip 段(198.18.0.0/15)不算真实地址;解析不了是 200 加 `resolveError`、地址为空数组。`entryCountry` 只带缓存里已有的(查过 entry-country 之后才有),没有就是空串。

实现约定(M3,`GET node-info/{x}/entry-country`):取这个节点入口地址里第一个公网 IPv4(已排序,没有再取第一个公网 IPv6;内网、回环、链路本地、CGNAT、fake-ip 段都不查,也不会发给第三方),按顺序问 api.ip.sb、ipwho.is、api.ipapi.is 三家的「按 IP 查询」接口(只认答的是同一个 IP 的),回 `{ip, country}`,`country` 是两位大写国家代码。成功缓存一天,失败缓存一分钟(调用方取消不缓存),最多 512 个 IP。节点没有 404;没有可查的公网入口地址(解析不了、全是内网 / 假 IP)或三家都查不到是 502 加中文原因(前端遇到错误只是不显示国旗)。
| GET | `/api/openbox/node-info/{x}/entry-country` | `fetchNodeEntryCountry` (api/openbox.ts) | { ip: string; country: string } | (tag: string) |
| POST | `/api/openbox/node-info/{x}/exit` | `fetchNodeExit` (api/openbox.ts) | OpenboxNodeExit | (tag: string, refresh = false) |

实现约定(M3,`POST node-info/{x}/exit`,**2026-11-10 起对齐上游,来源全部改为 ip.net.coffee**,原 proxycheck.io / RDAP 已去掉):请求体可以没有,`{"refresh":true}` 跳过缓存重查,但 15 秒内刚查过的仍按缓存答;缓存 6 小时(按节点 tag,最多 256 个),响应带 `cached:true` 表示来自缓存。一、经这个节点(起临时 sing-box,和节点测速同一套)取 `https://ip.net.coffee/cdn-cgi/trace`(`key=value` 行,`h` 必须是 `ip.net.coffee`、`ip` 必须是公网地址,`loc` 是两位大写国家码),得到出口 IP 和国家;二、由本进程直接(不经节点)取 `ipv2/lookup/<ip>`(IP 必须对得上、不能有 `error` / `is_bogon`):`countryCode` → `country`,`country` / `region` / `city` 去重后用「 · 」连接 → `location`,`asn`(数字或 `AS…`)→ `asn`,`asOrganization` / `isp` / `company_name` → `asnOwner`,`is_mobile` / `isResidential` / `is_datacenter` / `company_type` / `asn_kind` → `ipType`(mobile / residential / hosting / business),`is_vpn` / `is_proxy` / `is_tor` → `proxyType`(「 · 」连接),`trust_score`(0 到 100)→ `trustScore`,`registered_country_code` → `registeredCountry`,`intelligence` 和顶层标志 → `riskAssessment`(`threats` 最多 20 条且每项要有 `label`、`abuseLevel`、`abuseScore`、`httpBlacklist`、`rpkiReported`、`vpn` / `proxy` / `tor` / `crawler`);三、再取 `ipv2/radar/<asn 数字>`,和 lookup 一起估出 `humanTraffic`(有近 28 天的 ASN 统计就用它,`basis` 为 `asn-28d`;否则按网络类型估,`basis` 为 `network-estimate`;Tor、VPN / 代理、爬虫、滥用者另有折扣,限制在 1 到 99,附带 `bot` 和 `stale`)。同一个出口 IP 的 lookup 和同一个 ASN 的 radar 各缓存 24 小时(各最多 512 个),`refresh` 跳过这层缓存;radar 失败按类型估,不算出错。`source` 固定 `ip.net.coffee`,`risk` / `devices` 固定 null(保留键),`native` = 登记国家和 `country` 一致,任何一边不知道是 null。lookup 没答时仍给出口 IP 和国家,`errors.netcoffee` 写原因,这样的结果不缓存;但这个节点已有缓存结果时改回 502「已保留上一次节点信息和风险评估」。`ipv6` 只在出口本身是 IPv6 时有值。节点在当前配置里没有可探测的出站(没启用、是节点组)404;openbox-core 或 sing-box 不可用 503;经节点连不上、trace 答的不是有效出口信息 502;其余 500。同时最多 2 个经节点的探测,同一个节点的并发请求合并成一次。**与上游的差别**:上游的 lookup / radar 按目标分流走(可能经节点),这里由路由器本机直连去取;答话字段按上游读取逻辑写,没有官方文档,真实答话要真机核对。

`GET /api/openbox/node-info/sharing/{ip}`(`?refresh=1` 跳过缓存重查;`fetchNodeSharing`,响应 `OpenboxNodeSharing`;面板在出口 IP 查到后才调,压缩版不调;已实现,对齐上游的明文实现与 面板的调用):查 Ping0.cc 对这个出口 IP 的共享人数区间、风控值和 IP 类型。路由器本机直接访问 `https://ping0.cc/ip/<ip>`(不经节点;6 秒、页面上限 512 KiB、不跟随重定向、必须是 `text/html`),从页面里取:`range`(共享人数,只会是 `1-10` / `10-100` / `100-1000` / `1000-10000` / `10000+`,认不出是 `null`)、`risk`(`{ tier, percent }`,百分比 ≤ 100 才算,`tier` 为 `veryClean` / `clean` / `neutral` / `slight` / `elevated` / `extreme`,档位认不出是 `null`)、`ipTypes`(标签文字数组,没有是 `[]`)。页面标题里的 IP 必须就是请求的 IP,否则按没查到。IP 写法不合法 `400 { error: "无效的 IP 地址" }`;其余一律 `200`:内网 / 回环等非公网地址不联网、ping0.cc 没答 / 不是 200 / 太大 / 页面不对,都回 `{ range: null, risk: null, ipTypes: [] }`;页面要求人工验证(Turnstile)回 `{ range: null, risk: null, ipTypes: [], error: "challenge" }`,前端据此显示验证链接。缓存:有数据的存 24 小时,什么都没查到(含 `challenge`)只存 5 分钟;`refresh=1` 跳过缓存,同一个 IP 同时来的请求合并成一次联网。路由上 `sharing/{ip}` 和节点的 `{tag}/exit`、`{tag}/entry-country` 共用 `/node-info/{a}/{b}` 一条,按名字分发(Go 的路由器不允许这两种写法并存);IP 不会叫 `exit` / `entry-country`,所以不会互相抢。

## `/api/openbox/node-quality`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/node-quality` | `fetchNodeQuality` (api/openbox.ts) | OpenboxNodeQuality | (query: { allSubscriptions?: boolean; search?: string; details?: string; nodePageSize?: number; allNodes?: boolean; node?: string };后端另认 page / pageSize / nodePage) |

实现约定(M3,概览页「节点质量」卡,**2026-11-10 起对齐上游**,原先依据 `zh.ts` 说明文字自己定的刻度和分档已换成上游的):
- **参数**:`page`(默认 1)、`pageSize`(默认 20,1 – 100)、`allSubscriptions`(一页给全部订阅)、`search`(不分大小写,**只按订阅名**,不看节点)、`details`(要展开节点的订阅 id,只有它带 `nodes` / `nodePage` / `nodePageSize`)、`nodePage`(默认 1)、`nodePageSize`(默认 20,1 – 100)、`allNodes`(一页给全部节点)、`node`(要带 `charts` 的节点 tag,要和 `details` 一起给、且在这一页里)。数字参数不认得当没传,越界夹取(页码夹到 1 – 总页数),不报 400;布尔只认 `true` / `1`。订阅和节点都按评分从高到低排(没有分排最后,同分保持原顺序;511 实测 `.5` 节点顺序为 96/86/85/… 后接无分失败节点,2026-12-22 起 main 已从可用率排序改为评分排序)。
- **响应**:`{at, windowHours:24, periodHours, total, page, pageSize, subscriptions}`(`periodHours` 是档案 `bandwidth.intervalHours`,取不到 12)。订阅含全部订阅(**停用的也在**,`enabled:false`,节点只有启用的订阅才有、停用的订阅 `total` 为 0):`id` / `name` / `mode` / `enabled` / `bandwidthCheck` / `total` / `usable` / `failed` / `unknown` / `assessed` / `coverage` / `score` / `grade` / `checks` / `provisional` / `availability` / `latency` / `jitter` / `download` / `upload` / `bandwidthCount` / `up` / `down` / `activeMs`,展开时再加 `nodes` / `nodePage` / `nodePageSize`;**订阅没有 `lastAt`**(和上游一致)。节点:`availability` / `latency` / `jitter` / `download` / `upload` / `state` / `score` / `provisional` / `checks` / `firstAt` / `lastAt`(没检测过是 0)/ `downloadAt` / `lowerBound` / `downloadStale` / `activeMs` / `up` / `down` / `tag` / `protocol` / `region` / `inactive`。可空的数值给 `null` 不省略键,数值不取整(上游同样)。`charts` = `{latency: [{at, value, failed?}], bandwidthEnabled, bandwidth?: [{at, value, failed?, lowerBound?}]}`:延时图是本地攒的最近 60 条探测并上延迟历史里同一节点自己的样本(同一时刻以本地攒的为准);订阅启用时才有数据,`bandwidthEnabled` = 订阅开了「定期带宽检查」或这个节点已有测速历史,为真时才带 `bandwidth`。
- **统计(24 小时,按整点存)**:每个整点记成功 / 失败次数、第一次和最近一次检测的时刻、最近一次是否成功、最多 60 条探测 `[时刻, 延时]`、上 / 下行字节、活跃槽位。探测只收「时刻在最近 24 小时内且不晚于现在 1 分钟、延时不为负、比这个整点里最近一次更晚」的,延时 0 记失败。可用率 = 成功 / 检测;延时 = 最近最多 10 次成功探测的**中位数**;抖动 = 最近最多 10 个「连续两次成功探测(相隔不到 10 分钟)的延时差」的平均;下载 = 最近最多 10 次成功测速(`mbps>0`)的**平均**,最近一次要晚于现在往前两个周期才算,超过一个周期标 `downloadStale`,`lowerBound` 是这 10 次里有任一次是下限;**上传没有测速来源,恒为 `null`**。
- **状态**:没检测过 `unknown`;最近一次比现在早超过 10 分钟(或在将来)`stale`;最近一次失败 `down`;其余 `healthy`。
- **分数**:只有 `healthy` 且有延时的节点才给分。三项各按分段线性表折成 0 – 100(延时 0 / 50 → 100、100 → 90、200 → 75、400 → 50、1000 → 0;抖动 0 / 5 → 100、10 → 90、20 → 75、40 → 50、150 → 0;下载 3 以下 → 0、10 → 30、30 → 55、50 → 70、100 → 85、300 → 100),权重延时 40、下载 30、抖动 30,没测到的项不计、其余项权重归一,四舍五入。可用率不进分数。`provisional` = 缺下载、缺抖动、或延时 / 抖动 / 下载的样本数任一不足 10 个。
- **订阅汇总**:已评估(`assessed`)= `down` 的 + 有分数的;`coverage` = 已评估 / 总数;`score` = 健康节点分数之和 / 已评估数(`down` 按 0 分计入);`grade`:覆盖率 < 0.8 `pending`,否则有 `down` 为 `attention`,否则 ≥ 85 `excellent`、≥ 75 `good`、≥ 60 `fair`、其余 `attention`;`unknown` = 既不是 `down` 又没分数的(含过期、没检测、健康但没分的);`availability` 是各节点可用率的平均;`latency` / `jitter` / `download` 是健康节点对应值的中位数。
- **使用时长与业务流量**:后端每 10 秒读一次内核连接(排除来源是回环地址的面板探测、直连出站、不在订阅节点里的出站),这一轮有字节增量的节点,把最近一段时间(最多 10 秒)按 2 秒一格记成活跃槽位;节点的使用时长 = 置位的槽数 × 2 秒,订阅的使用时长是名下各节点槽位的**并集**(并发使用只计一次),订阅流量是名下各节点之和。
- **与上游的差别**:上游按节点配置的「身份」记账(改名不丢历史、同一节点只计一次),这里按 tag 记;上游只收探测地址和档案测试地址一致的样本,延迟历史没记地址,这里全收;上游每个节点有自己的新鲜时限,这里统一 10 分钟(`Service.FreshFor`);上游停用订阅的节点也列出(`inactive`),这里订阅目录只给启用订阅的节点;上游的带宽测速在自己的库里长期存,这里读带宽服务的历史(最近 48 条)。**待真机**:抓一份上游同一台机器的响应对表。

## `/api/openbox/nodes`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/nodes/latency` | `testNodeLatency` (api/openbox.ts) | { results: OpenboxLatencyResult[] } | (payload: { url?: string urls?: string[] content?: string userAgent?: string log |
| POST | `/api/openbox/nodes/latency` | `testStoredLatency` (api/openbox.ts) | OpenboxStoredLatencyResponse | (jobs: OpenboxStoredLatencyJob[], timeoutMs?: number) |
| POST | `/api/openbox/nodes/latency` | `testStoredLatencyStream` (api/openbox.ts) | — | ( jobs: OpenboxStoredLatencyJob[], onDone: (indices: number[]) |

实现约定(M3,延迟历史):已保存节点的测速(请求体带 `jobs`,含 `progress` 的 NDJSON)测完后按每个 job 的 `record`(不传按默认记,`false` 只测不记)写进延迟历史,响应(NDJSON 是最后一行)带回**整份** `history`;全都不记时不带 `history`。通了记耗时(至少 1),超时 / 被拒 / 失败记 0,`invalid` / `not-found`(根本没测)不记;预览(带 `url` / `urls` / `content` / `loginId`)和链式代理测速不记。记历史失败不影响测速本身。节点组经临时实例测出的样本不带 `node`。


另有 `GET /api/openbox/nodes/latency/queue`(前端 `fetchLatencyQueue` 在每次手动测速/组测速开始前调用,按 `busy` 决定提示「已排队」`latencyQueuedTip` 还是普通进度;对齐 511 `eL()`):回 `{ busy, running, waiting }`。向内核控制接口的 `GET /openbox/probes`(3 秒时限,带 secret)取 `running` / `interactive` / `background` / `limit`,`waiting` = `interactive` + `background`,`busy` = `waiting > 0` 或(`limit > 0` 且 `running >= limit`)。内核没在跑 / 读不到控制接口 / 超时 / 非 2xx / 回的不是 JSON 对象(老内核没有这个接口)一律回 `{ busy:false, running:0, waiting:0 }`,状态码仍是 200;只有 GET(HEAD 兼容),其它方法 405。

> 实现约定(M1):请求体有 `url` / `urls` / `urlEntries` / `content` / `loginId` 之一 = 预览(拉取、解析、改名后按 `tags` 测,不落盘,测速地址取档案 `testUrl`),否则按 `jobs` 测已保存节点(`url` 缺省取档案 `testUrl`)。`loginId` 与订阅预览同一套登录来源:错误回 400(站点那头出错 / 凭据失效),不再回 501。`results` 与 `tags` / `jobs` 一一对应。`reason`:`not-found`(是组或已不在订阅里)、`invalid`(地址不合法或 sing-box 起不来,`error` 带原因)、`timeout`、`failed`。`timeoutMs` 默认 5000,上限 30000;一次最多 500 个,同时测 16 个。`progress:true`(仅 jobs)回 NDJSON:每测完一个 `{"done":[下标]}`,最后 `{"results":[...]}`,出错 `{"error":"..."}`。找不到 sing-box 返回 503。延迟历史已实现:`record` 默认记,响应带 `history`;另有 `/api/openbox/latency-history*` 四个接口。预览和链式代理测速不记。

## `/api/openbox/penetration`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/penetration` | `queryPenetration` (api/openbox.ts) | OpenboxPenetrationResult | (target: string) |

> 实现约定(M3,第一部分):请求 `{"target":"域名或 IP"}`,目标不合法 400,读不到已部署配置 500。按已部署 `config.json` 的 `route.rules` 推算(`internal/routedecide`)。已给:`matched`(`index` / `rule` / `outbound` / `action`)、`owner`(只认得出的)、`assumed`(`needs` / `leaf` / `sameOutcome`)、`preResolve`、`dns`、`chain`(永远是数组,reject 时为空)、`finalOutbound`(拿不到为 null)、`chainError`、`matchError`(规则集没能检查:`matched` 为 null、不给线路)、`routingStale`。`matched.entries`(最多 20 条,来源是规则集名或 `custom`)/ `entriesTotal` 已做。`resolved` 和 `matched.viaIp` 已做:域名目标先经内核的 DNS 入站解析(档案开了 IPv6 才再问 AAAA),响应里 `resolved` 是 `{fakeIp?, addresses, error?}`(`addresses` 永远是数组;解析失败不算接口错误,原因写在 `error`;IP 目标不解析、没有这个字段)。推算时把「第一个真实 IPv4(没有就第一个 IPv6)」当终端会连的目的 IP:终端自己解析后按真实地址连进内核、内核再嗅探出域名,连接同时带域名和目的 IP,所以 `ip_is_private`、`ip_cidr`、`ip_version` 和规则集里的 IP 条目按这个地址判;core 给「看 IP 的规则」带了「连接没有域名」的前提(`domain_regex` 取反),有域名的连接不会被它们命中,这一点推算里照样成立。靠地址命中的规则,`matched.viaIp` 是那个地址,`entries` 也把规则集里命中它的 IP 条目列出来。解析到的是占位地址(`fakeIp: true`,连接进内核后按域名找回目标)或解析失败时没有目的 IP,IP 条件仍记成 `assumed` 的前提(与原来一致)。前置自定义分流的归属已做:命中的规则落在自定义分流那一段(core 生成顺序固定:bypass → sniff → DNS 劫持 → tun 防回环 → 前置自定义分流 → `ip_is_private` 私网直连,开头那串基础规则之后、第一条私网直连之前就是它)时,`owner` 是 `{kind:"custom", name}`,`matched.ownerName` 同名;名字取档案路由经 core `normalizeRouting` 规范化后的 `custom.name`,只在命中这一段时才取;位置优先于形状(自定义分流的 IP 段拒绝版带 `ip_cidr`,不会被认成内核占位段 `kernel`);取不到名字(核心不可用 / 名字为空)就不给 `owner`,不猜。没有启用前置自定义分流时这一段是空的,其它规则的认法不变。**不做**:`preMatch`、`firstLayer`(DESIGN 第 8 节已定)。

> **2026-12-22 511 对齐补充**:`matched.rule` / `assumed[].rule` 会把 core 生成的 noDomain 守卫逻辑规则（`logical and` 的 domain_regex invert 守卫）摊平为 511 的普通规则形状；selector/urltest/loadbalance 出站且命中 `ip_cidr` 规则时 `owner` 也返回 `{kind:"policy",name}`。

## `/api/openbox/policies`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/policies/entries?{x}` | `fetchPolicyEntries` (api/openbox.ts) | OpenboxPolicyEntries | (params: { name: string tab?: 'all' \| 'domain' \| 'ip' q?: string sort?: 'type' |

> 实现约定(M1):`name` 是站点集名(必填,缺少 400,没有这个站点集 404)。取自档案的路由,先交给核心 `normalizeRouting` 规范化。`name` 等于兜底站点集名时返回 `fallback:true` 和空条目(兜底命中其余所有目标);等于前置自定义分流名时展开它的每一行(含端口规则,`family:"other"`);否则展开该站点集的手写条件(来源 `custom`)和规则集链接(来源是链接的「主机 + 路径」,不带账号、查询串和片段)。条目 `type` 为 `domain` / `domain_suffix` / `domain_keyword` / `domain_regex` / `ip_cidr`(和 `rulesets/preview` 一致)或 `port`;同类型、同内容、同来源去重,总量最多 30 万条。`tab` 取 `all` / `domain` / `ip`(其它 400);`counts` 是各档总条数(不受 `tab` 和 `q` 影响,`other` 族只算进 `all`),`total` 是当前档的条数,`matched` 是当前档里命中 `q` 的条数;`q` 不区分大小写,匹配内容和来源;`sort` 取 `type` / `content` / `source`(其它 400,缺省保持原顺序),`dir` 取 `asc` / `desc`;`limit` 默认 50、最大 500。规则库分类(`geosite-*` / `geoip-*`,含前置自定义分流里的 `geosite` / `geoip` / `ruleset` 行)按 `rulesets/entries` 同一套随包规则库展开,条目来源写分类名(例如 `geosite-cn`),搜索词也能匹配来源;`missing` 列出展开不了的来源:规则库里没有的分类(或名字不合法、没有 `sing-box`、解码失败)、拉取失败的规则集链接(只写「主机 + 路径」)、没有链接可展开的 `list-*`、被截断的分类(带「条目太多,只统计了前 30 万条」的提示);单个来源失败不会让整个请求失败。没有 openbox-core 时返回 503。

## `/api/openbox/profile`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/profile` | `fetchProfile` (api/openbox.ts) | { profile: OpenboxProfile } | () |
| PUT | `/api/openbox/profile` | `saveProfile` (api/openbox.ts) | { profile: OpenboxProfile } | (patch: Record<string, unknown>) |
| GET | `/api/openbox/profile/defaults?region=cn` | `fetchDnsRewriteDefaults` (api/openbox.ts) | { dnsRewriteDefaults?: OpenboxDnsRewriteRule[] } | () |
| GET | `/api/openbox/profile/defaults?region={x}` | `fetchProfileDefaults` (api/openbox.ts) | { defaults: OpenboxProfileDefaults } | (region: string) |
| GET | `/api/openbox/profile/target-routing?target={x}&type={x}&original={x}` | `fetchTargetRouting` (api/openbox.ts) | OpenboxTargetRoutingLookup | (target, type, original) |
| GET | `/api/openbox/profile/target-routing?target={x}&first=1` | `fetchTargetRoutingFirst` (api/openbox.ts) | OpenboxTargetRoutingLookup(多一个 `first`) | (target) |
| POST | `/api/openbox/profile/target-routing` | `addTargetRouting` (api/openbox.ts) | { applied } | (target, type, policyIds) |
| DELETE | `/api/openbox/profile/target-routing` | `removeTargetRouting` (api/openbox.ts) | { applied } | (match: OpenboxTargetRoutingMatch) |

> 实现约定(M1):GET 返回「默认值 + 已保存内容」的完整档案。PUT 的请求体是**补丁**,深度合并(对象递归合并,数组和标量整体替换,`null` 删除该键,下次读取由默认值补上),合并后整体校验,失败 `400 { error }` 且不落盘;`rulesetDir` 由服务端决定,客户端传的忽略;`chainProxies[].node` 只读(link 没变沿用旧摘要)。请求体上限 1 MiB。未知键原样保留。
>
> **`shareRegions` / `serverInfo` 是例外**(客户端 App 页的地区分流与路由器标识,规则见 `internal/clientapp/regions_check.go`):补丁里带了才校验,校验不过 `400 { error }`,**原因是英文**(前端 `saveShareRegions` 的注释写明原样显示,例如 `region CN is in both cn and x`),整个补丁作废、不落盘;档案里已存着的旧数据不会拦住不带这两个键的保存。`shareRegions` 是整份覆盖的数组:`[]` = 恢复默认三组(存成空数组),`null` = 删键;最多 12 组、每组最多 200 条规则;`id` 形如 `^[a-z0-9_-]{1,32}$` 且不重复;名称必填且 ≤ 30 字、说明 ≤ 120 字;地区是两位大写国家码(组内重复静默去重);`regionMatch` 取 `inside`(缺省)/ `outside`,`outside` 至少列一个地区;「在这些地区」的组之间地区不可重复(`outside` 组不参与);至多一个 `default` 组;`catchAll` 与每条规则的 `action` 取 `direct` / `proxy`;规则值按类型校验(`geosite` / `geoip` 为 `^[a-z0-9!@._-]{1,80}$`,`ipcidr` 为 IP 或 CIDR,`ruleUrl` 为 http(s) 且 ≤ 2048 字符,其余为 `^[A-Za-z0-9*_.-]{1,253}$`);DNS 上游只收 IP 或 `wan`、备用每侧 ≤ 3 条,协议只收 `udp` / `tcp`,端口 1–65535,`wan` 固定 UDP 53;没给的 DNS 字段按地区补默认值(含中国大陆:代理侧 TCP 1.1.1.1,其余系统 DNS)。校验通过后**保存规整后的值**(字符串去首尾空白、组里不认识的键丢掉、缺的 `dns` 补全),所以 PUT 返回和之后 GET 读到的是规整后的样子;默认三组原样存回不变。`serverInfo` 在这里是**整份替换**而不是深度合并(没给的字段就是没有,`{}` = 全用默认,`null` = 删键):`name` ≤ 40 字,`icon` ≤ 64 字符且无控制字符,`iconSvg` 以 `<svg` 开头且 ≤ 64 KB,`region` 为两位大写国家码;空串等同没给;不认识的键保留。`iconSvg` 的内容只校验开头和大小,不做净化。

> **`servers` 也是例外**(「共享网络」的服务器,规则见 `internal/shareservers`):补丁里带了才校验(没带不碰已存的旧数据),校验不过 `400 { error }`,**原因是中文**并指出第几台(例如 `第 2 台服务器「SS」: password 不能为空`),整个补丁作废、不落盘;`servers` 是整份数组,合并时整体替换(`[]` = 清空,`null` = 删键)。规则:最多 64 台;每台 `id` 为 1–64 位字母 / 数字 / `_` / `-` 且不重复,`name` 去空白后非空且 ≤ 80 字,`protocol` 取 `shadowsocks` / `vless` / `tuic` / `hysteria2` / `mixed`,`port` 是 1–65535 的整数且各台不重复(不论启用与否,与前端 `usedPorts` 一致),`enabled` 若给了必须是布尔;`address` 可选,只收单独的域名 / IP(IPv6 可带方括号,不带端口、路径、账号、空白),`outbound` 可选且 ≤ 128 字符,空串等同没给(去掉键);各协议:`shadowsocks` 的 `method` 取 `aes-128-gcm` / `aes-192-gcm` / `aes-256-gcm` / `chacha20-ietf-poly1305` / `xchacha20-ietf-poly1305` / `2022-blake3-aes-128-gcm` / `2022-blake3-aes-256-gcm` / `2022-blake3-chacha20-poly1305`、`password` 非空,2022 系列的密码必须是对应长度(16 / 32 字节)密钥的标准 base64;`vless` 与 `tuic` 的 `uuid` 必须是 8-4-4-4-12 或 32 位十六进制,`vless` 的 `tls` 若给了必须是布尔;`tuic` 与 `hysteria2` 的 `password` 非空,`hysteria2` 的 `obfs` 可选;`mixed` 的 `username` 与 `password` 要么都填要么都不填。字符串去首尾空白后保存,不认识的键原样保留;**不**检查 `outbound` 指的节点 / 组是否存在,也**不**检查端口是否被面板、内核或别的服务占用(那是 `servers/port-check` 的事,前端保存前会先调它)。
>
> 实现约定(M1):`region` 取 `cn` / `intl`(缺省 `cn`,其它 400)。响应同时带 `defaults` 和 `dnsRewriteDefaults`(两个前端函数共用同一路径)。

> **`profile/target-routing`(连接页「改分流」,`internal/targetrouting`)**:「目标分流」= 档案 `routing.policies` 的站点集。
> - `GET`:`type` 取 `domain` / `domain_suffix` / `ip` / `ip_cidr`(别的、目标不合法 `400`;`ip_cidr` 必须显式带 `/`);域名只收 ASCII(punycode),纯 IP 不算域名。回 `{policies, matches, addition, incomplete, policyId, probeTarget}`:`policies` 是启用的站点集 `{id,name}`(停用的不参与命中也不能选);命中顺序对齐 526:custom → targetOverrides → 各启用站点集(集内先规则集、再手写字段 domain → domain_suffix → domain_keyword → ip_cidr),最多 200 条;手写 `source:"policy"`、`removable:true`;规则集实际核对命中,`source:"ruleset"`、`removable:false`,`type` 为 `geosite` / `geoip` / `ruleUrl` / `ruleset`(ruleUrl 时 value 是原链接,其余是对应规则集名/tag);custom 命中 `source:"custom"` 带 `outbound`,`type` 保持规则原类型且规则集类不可删。域名按精确 / 后缀(整段,前导点只匹配子域)/ 关键字 / 正则匹配;IP 按单个目标地址核对(`ip_cidr` 取掩码后的网络地址,`original` 落在该段内时取 original 地址);`addition` 是按当前输入添加时写进去的那一条(域名小写去尾点、后缀去前导点和 `*.`、IP 写成 `/32` `/128`、IP 段取网络地址);`original` 与查询目标同类且被覆盖时(如 domain_suffix 查询 + 匹配该后缀的原始域名、ip_cidr + 段内 IP)参与命中核对;`probeTarget` 是 526 连通性测试目标(域名或单个 IP,非 /32 /128 的 CIDR 且无匹配 original 时为空串);规则集可全部核对时 `incomplete:false`,只有规则集缺失、解码/读取失败、非法 tag、存在无法展开核对的规则或命中超过 200 条时才 `incomplete:true`。`first=1`:校验 `type`(为空自动判断),只回第一个命中 `{name}`(没命中 `name:null`),不查后续规则集。
> - `POST {target,type,policyIds}`:把规整后的那条加进每个选中站点集(`domain` / `domainSuffix` / `ipCidr` 键);已有的跳过(IP 段按规整后比较)。站点集不存在、已停用、没选、超过 64 个都 `400` 且一份都不写。
> - `DELETE`(请求体是前端发来的整条 match,只认 `source` / `policyId` / `type` / `value`):`source` 必须是 `policy`;`type` 下划线和驼峰写法都认;条目已不在时不算错(幂等);删除时一并清掉档案 `notes` 里 `类型:值` 那条备注。
> - 响应 `{applied:{ok, skipped?, pendingRestart:{pending, reasons}}}`:只改档案,**不自动重启内核**(重启会断开连接),内核在跑且配置待重启时 `ok:false`、`pending:true`(面板提示「内核尚未应用」);档案没变 `skipped:"unchanged"`。**不用 404**:前端把 404 当成「后端不支持此操作」,所以站点集不存在等都回 `400`;核心不可用 `503`。

> **2026-12-22 511 对齐补充**:目标分流 GET 走 `policyentries.Service.CustomEntries` 快路径，只匹配站点集手写条件；站点集带 rulesets/ruleUrls 时不再展开 geosite/规则集，直接标 `incomplete:true`（响应时间与 .5 同量级，匹配项仅手写规则）。
> **2026-12-23 526 修正**:上面 511 的「规则集不核对、一律 incomplete」已按 526 对齐替换——`policyentries.Service.RuleSetEntries` 实际读随包规则库（geosite/geoip，含压缩规则库解码）或规则集链接（list-* 按 URL），`targetrouting` 逐规则集核对命中并返回 `source:"ruleset"` 条目；可核对时 `incomplete:false`（无命中也不再误报），仅缺失/解码失败/无法展开/超过 200 条时 `incomplete:true`；规则集顺序在手写字段之前（462/526 实际顺序），新增 custom 规则命中、`original` 参与命中、`ip_cidr` 按网络地址核对、`type=ip_cidr` 必须带 `/`、`probeTarget` 顶层字段；响应键序与 `.5` v0.1.526 逐字节一致。

> **POST `/api/open/probe/url`（526 目标连通性测试，`internal/urlprobe` + `internal/api/probeurl`）**：请求体 `{url, outbounds?, mode?, requireLive?, method?, expected?, timeoutMs?}`；成功 200 回 `{url, mode, results}`，results 每项 `{outbound, resolvedLeaf?, isDirect?, ok, status?, delayMs?, error?, blocked?, certificateError?, nonTLSResponse?}`。参数校验、默认值与失败文案对齐 526：`url` 空白 400 `url 不能为空`；URL 只收 http/https（无效/带 userinfo/非 http(s) 各有原文）；`outbounds` 去空白/去重后为空 400 `outbounds 不能为空`；`mode` 空默认 `fast`，只认 fast/full；`method` 空默认 `GET`，只认 HEAD/GET/TLS，TLS 仅允许 mode=full + 单个 https 出口（否则 400 `TLS 测试仅支持面板单个出口的完整探测`）；`expected` 空默认 `200-399`，支持 `*`、单码、`a-b`、`/`或`,` 分隔，非法 400 示例提示；`timeoutMs` 0/缺省 6000、下限 500、上限 10000。所有 400 形状为 `{code:"INVALID_REQUEST",message}`（响应不转义 `&` 等 HTML 字符）。`fast` 直接调用当前内核 Clash API `GET /proxies/<出站>/delay?expected=&force=true&interval=0&timeout=&url=`（`direct` 别名为直连内置标签），失败原文 `clash api GET <pathquery>: status <code>: <body>`；`full` 先经 `/proxies` 的 `now` 链解析叶子（代理出口不存在/循环/无当前选择都有原文；直连叶子 `resolvedLeaf` 统一显示 `直连`，`isDirect:true`；Reject/RejectDrop 记 `blocked`），直连走本进程 HTTP/TLS 探测，代理走临时 sing-box HTTP 代理（按 `auth_user` 路由到叶子，含依赖 outbound/endpoint/DNS）；HEAD/GET 返回状态码/延迟并按 expected 判 `HTTP n 不符合预期 x`，TLS 只做 TCP+TLS 握手并标 `certificateError`/`nonTLSResponse`；mihomo 下自动读取当前 mihomo Clash API 并在需要临时 sing-box 配置时按当前档案生成。

> **`profile.autoRestart`（v0.1.519，对齐 526）**：`GET /api/openbox/profile` 固定返回 `autoRestart{enabled,hour,days}`（默认 `false/4/1`）。`PUT` 接受对象补丁，校验失败 400：`autoRestart must be an object`、`autoRestart.enabled must be a boolean`、`autoRestart.hour must be an integer 0-23`、`autoRestart.days must be an integer 1-30`；整对象或子字段显式 `null` 也按类型错误拒绝（不会当作删键回默认）。计划（enabled/hour/days）实际变化后清空 `<data-dir>/schedule-state.json` 的 `autoRestartDay/LastAt/LastTryAt/Result` 并立即生效（重写时只保留 `subscriptions`，其它顶层字段丢弃、空 subscriptions 省略；无 autoRestart 字段时不改写）；值未变化不重置。状态字段语义对齐 526：成功写 day/lastAt/result（清 lastTryAt），`busy:update-running` 只写 lastTryAt+result，`error:core:*`/`error:panel:*` 只写 day/result 并清空 lastAt 与 lastTryAt。`autoRestart` 不参与内核配置（`profileKeyIgnored`），只改它不返回 `applied`、不触发热应用。调度器每分钟按路由器时区检查，整点到点且满足 days 间隔时完整部署重启运行中的内核（内核停止只跳过不拉起），再脱离进程组重启面板；同小时自动更新刚启动会写 day/lastAt/result（清 lastTryAt）的 `skipped:update-started`、更新运行中写 `busy:update-running` 并 10 分钟后重试。状态时间以 UTC RFC3339 落盘，文件权限 0600。

## `/api/openbox/rollback`

前端没有调用,对齐上游的路由(命令行 / 外部脚本用)。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/rollback` | —(前端不调用) | `{ ok, actions: string[], failures: { step, message }[] }` | — |

实现约定(M5):紧急回滚到直连。和部署互斥,部署在进行时回 `409 { ok:false, message }`(上游是排队等锁,这里不等)。顺序:`restore-dns`(撤销 DNS 接管;没有 DNS 接管的平台没有这一步)→ `stop-core` → `disable-autostart`(关内核开机自启)。`restore-dns` 失败就不停内核、也不关自启(沿用「撤销不成功就不动内核」,`dnsmasq` 不能指着停了的内核),`ok:false`。`stop-core` 失败仍会做 `disable-autostart`。命令本身失败(退出码非 0 / 服务操作出错)记进 `failures`,状态码仍是 200;`failures[].message` 取 stderr(空则 `code <退出码>`)。没有服务管理器回 `503 { ok:false, message }`。与上游的差别:没有 `remove-firewall` 步骤(后端不管理代理相关防火墙规则);撤销 DNS 在停内核之前(上游先停内核)。

## `/api/openbox/route-test`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/route-test` | `testRoute` (api/openbox.ts) | OpenboxRouteTest | (target: string, port?: number, method: OpenboxProbeMethod = 'GET', sourceIp?: string) |

实现约定(M3,`POST route-test` 的**真实访问部分**;`dns` 判定和还没做的字段见下面):请求体 `{target, port?, method?}`;`target` 只认字母 / 数字 / `. _ : -` 且不以 `-` 开头(与前端 `isValidPenetrationTarget` 一致,≤ 253 字符),`port` 缺省或 1–65535,`method` 缺省 `GET`,取 `GET` / `HEAD` / `TCP` / `TLS`(大小写不分);不合法回 400 + 中文原因。探测前先让内核丢掉 DNS 缓存(只是让缓存失效,清不掉也照常测),再经内核的面板入站(127.0.0.1:7891)向 `CONNECT` 建一条隧道,连接开着时读一次 `/connections`,按「来源 127.0.0.1 + 本地端口」认出自己那条。`exit.url`:没指定端口按 `https://<目标>/`,端口 80 用 `http`,其它端口一律 `https`(IPv6 字面量带方括号);`GET` / `HEAD` 不跟随跳转,拿到什么状态码报什么(`ok:true` + `status`;`cf-mitigated: challenge` 响应头标成 `challenge:"cloudflare"`,请求本身算通);`TLS` 是建隧道加握手(`ms` 含两者,没有 `status`;目标是 IP 时不校验证书,域名照常校验);失败时 `ok:false` + 中文 `error`(超时 / 证书校验失败 / 连接被中断 / 内核没在运行等,不带网址)。认出连接后给 `chains`(路由选中的站点集 / 组在前、实际出口在后,与 Clash API 的顺序相反)、`rule` / `rulePayload`(内核报的命中规则)、`destinationIP`、`viaProxy`(出口不是 direct 出站);连接表读不到只写 `connectionsError`、探测本身仍算成功,表里找不到自己那条写 `notSeen:true`。整次探测超时 8 秒。

**`dns` 判定**(`internal/dnsdecide`、`internal/routetest/dns.go`):IP 目标回 `{skipped:true}`;域名目标读**已部署的 `config.json`**,按它 `dns.rules` 的顺序预测这个域名的 A 查询命中哪条规则,没命中走 `dns.final`(没写 final 用第一台服务器)。能判断的条件:`domain` / `domain_suffix` / `domain_keyword` / `domain_regex`(同一条规则里这四个是同一组,任意一个命中即可;后缀 `example.com` 匹配它自己和子域,`.example.com` 只匹配子域)、`rule_set`(读 `route.rule_set` 登记的本地规则集文件:source 直接读、binary 靠 `sing-box rule-set decompile`,inline 直接用;remote 不联网取)、`query_type`、`ip_version`,以及 `logical`(and / or)和 `invert`;请求带了 `sourceIp` 时还有 `source_ip_cidr` / `source_ip_is_private` / `source_mac_address`;一条规则里不同条件是「且」,同一条件的多个值是「或」。响应:`ruleIndex`(没命中规则是 `null`,键一直有)、`rejected`(`reject` 动作,或 `predefined` 回非 NOERROR 且没给答案)、`server`(`tag` / `type` / `server` / `detour`)、`viaProxy`(服务器有 `detour` 且它不是 `direct` 出站)、`fakeIpRule`(命中了 fakeip 类型服务器的规则:A / AAAA 拿占位地址,`server` / `ruleIndex` 是继续往下找到的真解析器)、`runtimeChain` / `runtimeLeaf`(服务器走代理时,读内核 `/proxies` 沿「当前选中」从 `detour` 走到末尾,最多 8 层;末尾是直连出站时 `viaProxy` 改为 false;内核读不到就不带这两个字段)、`stale`(配置里的 DNS 规则已过时,见下面「终端来源」之后的说明)。**判断不了的不猜**:一条规则其余条件都满足、只差判断不了的条件时,记进 `assumed`(`needs` 写缺什么,如 `source_ip_cidr` / `clash_mode` / `rule_set:<tag>` / `action:<不认识的动作>`,按名字排序;`sourceIpCidr` / `sourceMac` 是规则里写的来源;`sameOutcome` 表示它的服务器 / 动作和最终预测相同、对这次查询没有影响),预测时按「没命中」往下走。规则集读不出来(文件没有、解码失败、没有 sing-box)、或含有只看域名判断不了的规则(带 IP / 端口等条件、逻辑规则、取反规则,例如 `geoip-*`)而又没有别的规则命中时,同样记成前提;已部署的配置读不到 / 不是 JSON / 没有 `dns` 段时回 `{error}`。

**终端来源(2026-11-25 起)**:请求体可带 `sourceIp`(合法 IP 才认,不是合法 IP 就当没给,不报 400;v4-mapped 归一成 v4)。带了且目标是域名时,DNS 判定按这台终端预测(同一条规则里 `source_ip_cidr` / `source_ip_is_private` / `source_mac_address` 由它判断,MAC 从邻居表查,查不到就仍然记成前提),响应带 `context: { sourceIp, predictedFor: "terminal", probeOrigin: "panel", sourceVerified: false }`——解析和访问仍是面板自己发起的,终端的实际路径要在终端上观测。**`dns.stale`(2026-11-25 起)**:命中的 DNS 规则把某个站点集指向代理侧,而该站点集此刻在内核里已经翻到直连(或反过来)时,说明「配置里的 DNS 规则是旧的,面板正在后台重新生成」,给 `stale: "direct" | "proxy"`(值是此刻应该在哪一侧)。判法:命中的规则脱掉动作后只看 `rule_set` / `domain_suffix`(逻辑规则看里面不带 `obflip-*` 开关的那一支),按它去档案启用中的站点集里找主人(来自 core `normalizeRouting` 的 `activePolicies`,规则集名单或域名后缀完全一致;找不到就是兜底站点);主人此刻的方向 = 从它出发沿内核「当前选中」走到末尾,末尾是 direct 出站即 direct;规则里那台 DNS 服务器在代理侧(`dns-proxy` / `dns-policy-N` / `dns-custom-N` / `dns-client-N`,含 `__altN`)即 proxy;两侧不一致才补。站点集不在内核代理列表里、core 不可用、末尾出站读不到类型时都不判断。**还没做、如实标出的**:`debug`(上游 route-test 也不认这个字段,前端只字未用)。`resolve` 已做,见 STATUS 的 route-test 的 resolve 条;`exit.noDomain` 已做,见 STATUS 的 route-test 的 noDomain 条。

**`method:"TCP"`**(`internal/routetest/tcp.go`)已做:不走上面的 HTTP CONNECT,改对同一个面板入站(`mixed` 类型,两种协议共用一个端口)做无认证的 SOCKS5 CONNECT(RFC 1928)。原因是 2026-10-30 在沙箱里用真实 sing-box 1.14.4 实测:HTTP CONNECT 对关着的端口也先回 200(内核之后才在日志里报 connection refused),确认不了「连上了」;SOCKS5 则是出站连完之后才应答——开着的端口回成功码 0x00,关着的端口回 0x05。目标是域名时用域名地址类型交给内核解析并路由,有 `connectTo` 时连那个 IP(IPv4 / IPv6 各用对应的地址类型);端口缺省 443;成功只表示内核按路由把一条 TCP 连接连到了目标,不发任何数据,不保证上面跑的是什么服务。`exit.url` 是 `主机:端口`(IPv6 带方括号),不是网址;`ms` 是「连到面板入口 + 内核连上目标」;没有 `status`;成功后同样按本地端口在连接表里认线路(`chains` / `rule` / `destinationIP`)。失败时 `ok:false` + 中文 `error`:内核回的应答码按 RFC 1928 转述(`内核报告目标拒绝了连接`、`内核报告网络不可达`、`内核报告目标主机不可达`、`内核连目标超时` 等,没有对应说明的码带十六进制代码),内核一直没应答按超时报,入口连不上 / 对方不是按 SOCKS5 应答如实说。**`exit.connectTo`**(`internal/routetest/exit6.go` 的 `firstV4`、`routetest.go` 的 `Run`)已做:目标是域名、`resolve` 成功、第一个 IPv4 答案不在内核 fake-ip 池(198.18.0.0/15 的占位段)时,主探测像终端一样按这个 IP 去连(隧道 CONNECT 的是 `IP:端口`;请求的 Host、TLS 的 SNI 和证书校验仍用域名),并把这个 IP 写进 `exit.connectTo`;连接表仍按本地端口认线路,所以 `chains` / `rule` / `destinationIP` 照常给。目标本身是 IP、没有 A 答案、查失败、第一个答案是占位地址时,仍让内核按域名去连,响应里没有 `connectTo` 字段。注意这会让命中的规则变成「按 IP 连」的结果:内核靠首包嗅探(核心配置里 `sniff` 排在路由规则前)还原域名,嗅探不到(例如非 TLS / HTTP 的端口)时只有 IP 规则能管它——这正是前端 `exit.noDomain` 要标的情形(已做,见上)。**`exit6`**(`internal/routetest/exit6.go`)已做:`resolve.answers6` 有答案时,按第一个 v6 地址再访问一次,响应多一个 `exit6: {connectTo, ok, status?, ms?, error?}`;隧道连的是这个 v6 地址,请求的 Host、TLS 的 SNI 和证书校验仍用域名(像终端拿到 AAAA 后直接连那个地址),方式与主探测一致(GET / HEAD / TLS / TCP),只有探测结果、不读连接表。不适用时整个字段不出现(不是 null):目标是 IP、没有 AAAA 答案(档案没开 IPv6、查不到、查失败)、第一个 AAAA 答案落在内核 fake-ip 池(占位地址不是真实服务器);主探测失败不影响 exit6(v4 不通时 v6 的结果恰恰是要看的),exit6 失败也不影响主探测;独立计时,各用一份超时。

## `/api/openbox/rulesets`

实现约定(M1):`preview` / `import` 已实现,只收文本名单(Clash 经典 `.list`、YAML `payload`、一行一条的域名 / IP);条目 `type` 为 `domain` / `domain_suffix` / `domain_keyword` / `domain_regex` / `ip_cidr`,去重保序。`preview` 的 `q` 按值做不区分大小写的子串过滤,`total` 是名单总条数、`matched` 是命中数,`limit` 默认 50、最大 500;同一链接 60 秒内走内存缓存(搜索框边打边搜)。`import` 一次返回全部,超过 5 万条返回 400。二进制名单(.mrs / .srs)返回 400 并说明不支持;拉取失败 502。`entries`(按随包规则库的分类名查)已实现:`tag` 必填(缺少 400;不是 `geosite-` / `geoip-` 开头加字母数字和 `. _ ! @ -` 的名字 400;规则库里没有这个分类 404),`q` / `offset` / `limit` 与 `preview` 一致(`limit` 默认 50、最大 500),返回 `tag`、`total`(分类总条数)、`matched`(命中 `q` 的条数)、`offset`、`limit`、`entries`(空分类是 `[]`);分类条目超过 30 万时只列前面的并多一个 `truncated:true`。后端不自己解析 .srs,而是对 `<规则库目录>/<tag>.srs` 运行 `sing-box rule-set decompile`,所以看到的就是内核会匹配的那份;规则库目录由 `-geo-dir`(环境变量 `OPENBOX_GEO_DIR`)指定,只读、不下载,本地没有的分类如实 404;目录不存在或没有 `sing-box` 返回 503,解码失败返回 500 并带 `sing-box` 的原因。同一分类的解码结果在内存里缓存(按文件大小和修改时间失效,最多 2 个分类),同一时刻只解一个。`refresh` 已实现:POST `{ url }`(只收 http / https),对这一个链接跳过缓存重新联网拉取,拆成域名 / IP 两份编成 `<规则集目录>/list-<hash>.srs` / `list-<hash>-ip.srs`,只改规则集文件,不重启、不部署、不清理别的文件。响应 `{ url, tag, total, counts, needsRestart, changed, dropped, referenced }`:`total` 与 `preview` 同口径;`counts` 是按条目类型的条数(`domain` / `domain_suffix` / `domain_keyword` / `domain_regex` / `ip_cidr`,只含有的类型);`needsRestart` 仅当档案里正在用这个链接、且「有域名份 / 有 IP 份」的组合变了才为 `true`;`changed` 是有文件被改写或删除;`dropped` 是被丢掉的非法正则条数;`referenced` 是链接当前是否被站点集 / 前置自定义分流引用。失败时旧文件不动:链接不合格 400、二进制或空名单 400、对端拉取失败 502、没有 `sing-box` 503、编译失败 500(带 `sing-box` 的原因)。`/rulesets/check` 与 `/rulesets/refresh/status` 前端不调用,不实现。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/rulesets/entries?{x}` | `fetchRulesetEntries` (api/openbox.ts) | OpenboxRulesetEntries | ( tag: string, { q = '', offset = 0, limit = 50 }: { q?: string; offset?: number |
| GET | `/api/openbox/rulesets/import?{x}` | `importRuleList` (api/openbox.ts) | OpenboxRulesetEntries | (url: string) |
| GET | `/api/openbox/rulesets/raw?{x}` | `fetchRuleListRaw` (api/openbox.ts) | { url, text } | (url: string) |
| GET | `/api/openbox/rulesets/preview?{x}` | `fetchRuleListPreview` (api/openbox.ts) | OpenboxRulesetEntries | ( url: string, { q = '', offset = 0, limit = 50 }: { q?: string; offset?: number |
| POST | `/api/openbox/rulesets/refresh` | `refreshRuleList` (api/openbox.ts) | OpenboxRulesetRefreshResult | (url: string) |

## `/api/openbox/servers`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/servers/port-check?port={x}&id={x}` | `checkServerPort` (api/openbox.ts) | OpenboxPortCheck | (port: number, id: string) |

实现约定(M2):`port-check` 回 `{ ok, reason?, name? }`;端口不是 1–65535 的整数不是 400,而是 `{ ok: false, reason: "invalid" }`。`reason` 依次判 `invalid` → `reserved`(面板监听端口、内核固定端口 7853 / 7855 / 7891 / 9095、已部署配置里的控制接口和非 `share-*` 入站)→ `server`(档案里另一台服务器占着,`name` 是它的名字;`id` 是正在编辑的那台,自己不算)→ `listening`(读 `/proc/net`;因为不知道协议,TCP / UDP 任一被占都算)。读不到端口占用情况回 500。服务器本身存在档案的 `servers` 里,走 `/api/openbox/profile` 读写。

## `/api/openbox/service`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/service/core/{x}` | `runServiceAction` (api/openbox.ts) | OpenboxServiceActionResult | (action: OpenboxServiceAction) |
| GET | `/api/openbox/service/status` | `fetchServiceStatus` (api/openbox.ts) | OpenboxServiceStatus | () |

实现约定(M1):`status` 的 `conflicts` 是正在运行的其它代理服务 `[{ id, label, running: true }]`,只读检测(OpenWrt 查 `/etc/init.d/<名> running`,systemd 用 `systemctl is-active`),名单见 `internal/system/conflicts.go` 的 `KnownConflicts`,自己的 sing-box 和后端服务名不算;检测失败当作没有,接口不报错。`pendingRestart` 是 `{pending, reasons}`:**内核在运行**、且生成配置用到的输入和**上次成功部署**时不一样才为真,`reasons` 取 `dns` / `nodes` / `route` / `inbounds` / `system`(按这个顺序,永远是数组)。做法见 `internal/singbox/pending.go`:每次部署成功(`POST /deploy`、DNS 过滤的应用)在生成配置之前取一份按原因分组的输入指纹存进数据目录的 `applied-config.json`,状态接口现算一份来比;只读已存的数据,不调 core、不联网。从没通过本后端部署成功过(没有记录)时不判断,恒为「没有」;内核没在运行、算不出指纹时也是「没有」,接口不报错。不进指纹的:订阅的用量 / 更新时间 / 节点数、档案里的 `updates` / `traffic` / `shareRegions` / `serverInfo`、`dns.filter` 里的名单名字和自动更新计划(过滤是否按当前设置应用过才算)、本机的 resolv.conf 和局域网网段、规则集链接的远端内容。清掉它要再**部署**一次;`POST /service/core/restart` 只是让内核重读磁盘上的旧配置,不会清。没有 `container` / `conflictAutoStopped`(后端不自动停别的服务)。 `POST /service/core/{x}` 与 DNS 接管的配合:`stop` / `restart` 之前先撤销接管,撤销不成功回 500 且不动内核;`start` / `restart` 命令成功后按 `dns.mode` 对齐(等内核的 DNS 入站应答最多 20 秒),响应在原有的 `{ok, code, stderr, durationMs}` 之外,有话要说时多一个 `dnsNote`(例如对齐失败、DNS 保持原样),前端不认识这个字段时忽略即可;命令本身失败时不去对齐。后端进程启动时会先清上次异常退出遗留的接管(内核正常就保留,内核不在了就撤销)。

## `/api/openbox/site-latency`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/site-latency` | `testSiteLatency` (api/openbox.ts) | OpenboxSiteLatencyRun | (sites: OpenboxSiteInput[]) |
| GET | `/api/openbox/site-latency/history` | `fetchSiteLatencyHistory` (api/openbox.ts) | Partial<OpenboxSiteLatencyHistory> | () |

实现约定(511 对齐):GET 不带参数按面板设置 `config/test-sites` 里的站点(缺项/整条缺失用默认四站)经当前分流真实测一轮,POST 用请求体 `{sites:[{id,url}]}`;站点 1–8 个、id 为小写字母数字横线、URL 必须是 http(s) 且主机非空,非法请求体统一 400 `站点表不合法(1–8 个,id 为小写字母数字横线)`(坏 JSON/数组/null/元素非对象同样处理);响应 `{sites, testedAt, history, timeoutMs}`,每个站点带 `id/name/url/icon`,结果含 `delay/node/ok`,history 按 id 保留最近记录。前端测试站点输入框红框与 `v-tip` 提示只按同一 URL 规则校验,空/非法地址不提交测速。`config/test-sites` 同时经 `/client/v1/:routerId/regions` 的 `testSites`(含 `iconSvg`)与 `testSettings`(speedtest-url/direct-test-url/timeout/low/medium 阈值)下发给 App。

## `/api/openbox/subscription-shares`

实现约定(M2,管理部分):记录存 `subscription-shares.json`;列表 `{ shares }`,新建 / 修改 / 换 token `{ share }`,删除 `{ ok: true }`。新建带的 `token` 合格(32–128 位字母数字 `-` `_`)且没被占用才用,否则换新;PATCH 只改传了的字段,`regenerate: true` 才换 token,不收客户端指定的 token;新选的订阅必须存在,这条分享里已有的订阅 id 照旧保留。对外的 `GET /sub/<token>` 已实现:按 User-Agent 或 `?format=` 选 base64/singbox/clash;token 存 SHA-256 查找;失败统一 404;IP 限速 429;ETag/304;`Subscription-Userinfo`;`Cache-Control: no-store`。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/subscription-shares` | `fetchSubscriptionShares` (api/openbox.ts) | { shares: OpenboxSubscriptionShare[] } | () |
| POST | `/api/openbox/subscription-shares` | `createSubscriptionShare` (api/openbox.ts) | { share: OpenboxSubscriptionShare } | (payload: { name: string; host: string; protocol: 'http' \| 'https'; subscriptio |
| DELETE | `/api/openbox/subscription-shares/{x}` | `deleteSubscriptionShare` (api/openbox.ts) | — | (id: string) |
| PATCH | `/api/openbox/subscription-shares/{x}` | `updateSubscriptionShare` (api/openbox.ts) | { share: OpenboxSubscriptionShare } | (id: string, payload: { name: string; host: string; protocol: 'http' \| 'https'; |
| POST | `/api/openbox/subscription-shares/{x}/regenerate` | `regenerateSubscriptionShare` (api/openbox.ts) | { share: OpenboxSubscriptionShare } | (id: string) |

## `/api/openbox/subscriptions`

实现约定(M1):错误码 400 = 输入有问题(含订阅内容里没有可用节点;以及登录来源那头出错——站点连不上 / 返回非 JSON / 找不到 API 地址 / 凭据失效 / `loginId` 不认),404 = 订阅不存在,502 = 订阅服务器那头出错(连不上 / 超时 / HTTP 非 2xx)。`url` 与 `urls` 同时给时 `url` 排第一;`content` 优先于地址。传 `urlEntries`(`[{url, enabled}]`)时以它为准,停用的链接保留在列表里但不拉取,至少要启用一条(400);记录里 `url` / `urls` 只含启用的,老记录按全部启用读。`directSubscription` / `directNodes`(布尔,没设置 = 开)控制这条订阅的链接主机 / 节点服务器地址是否进「订阅和节点站点直连」,只写出明确关掉的那个,改它们不重新拉取、`changed` 为真。时间戳 `createdAt` / `updatedAt` 是毫秒。`PATCH` 只改传了的字段,`autoUpdate` / `nodeDns` 传 `null` = 清除。`nodeDnsAuto` 只在和 `nodeDns` 一起传时有意义:`true` 表示这份地址是预览时按订阅原文 `dns` 段自动填的,`false` / 不传 = 手填(511 记录里存 `nodeDnsManual`:手填为 `true`,自动/未设置为省略;列表响应输出 `nodeDnsManual`,不输出输入字段 `nodeDnsAuto`;旧 main 落盘的 `nodeDnsAuto` 读入时等价转换)。`kernelStale` 只在列表响应现算并始终输出(含 0),不落盘、不进 client bundle。`POST /preview` 与 `POST /login` 的响应带 `detectedNodeDns`(`{url[, bootstrap]}`),就是从原文 `dns` 段读出来的可用解析器;链接类订阅没有这项,响应里不出现;来源字段(`url` / `urls` / `urlEntries` / `content` / `loginId` / `userAgent`)一个都不传就沿用记录里的,不重新拉取(上游 v0.1.500 的保存也是这么判的)。登录来源:只带 `loginId` 时订阅地址由站点的账号接口现取(`internal/subs/login.go`),预览 / 保存 / 测速 / 定期更新都走同一条路;密码只在 `POST /login` 那一次出现,加密存进本机会话,`account.hasSavedPassword` 表示它还在。

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/subscriptions` | `fetchSubscriptions` (api/openbox.ts) | { subscriptions: OpenboxSubscription[] } | () |
| POST | `/api/openbox/subscriptions` | `createSubscription` (api/openbox.ts) | — | (payload: { url?: string urls?: string[] content?: string userAgent?: string log |
| POST | `/api/openbox/subscriptions/login` | `loginSubscription` (api/openbox.ts) | OpenboxSubscriptionLoginResult | (payload: { url: string userAgent?: string username: string password: string nam |
| POST | `/api/openbox/subscriptions/node-share` | `shareSubscriptionNode` (api/openbox.ts) | { name: string; link: string } | (payload: 订阅预览同一套来源与改名规则 + { originalTag: string; occurrence?: number; newTag?: string }) |
| PUT | `/api/openbox/subscriptions/order` | `reorderSubscriptions` (api/openbox.ts) | — | (ids: string[]) |
| POST | `/api/openbox/subscriptions/preview` | `previewSubscription` (api/openbox.ts) | OpenboxSubscriptionPreview | (payload: { url?: string urls?: string[] content?: string userAgent?: string log |
| DELETE | `/api/openbox/subscriptions/{x}` | `deleteSubscription` (api/openbox.ts) | — | (id: string) |
| PATCH | `/api/openbox/subscriptions/{x}` | `updateSubscription` (api/openbox.ts) | — | ( id: string, payload: { name?: string; url?: string; urls?: string[]; content?: |
| POST | `/api/openbox/subscriptions/{x}/refresh` | `refreshSubscription` (api/openbox.ts) | — | ( id: string, renameOptions?: OpenboxRenameOptions, ) |
| GET | `/api/openbox/subscriptions/updates?since={x}` | `fetchSubscriptionUpdates` (api/openbox.ts) | OpenboxSubscriptionUpdates { revision, nodesRevision } | (since: string, signal?) |

> **2026-12-23 512～513 修正**：订阅与节点的写入（`POST /subscriptions`、`PATCH/DELETE /subscriptions/{id}`、`/order`、刷新、恢复）在同一 SQLite 事务里原子提交，写库失败整体回滚并返回错误。刷新与需要重新拉取的更新按订阅串行代际执行：旧请求被更新的请求抢先返回 `409 {"error":"subscription was refreshed by a newer request"}`；刷新期间记录被改名/开关等修改返回 `400 {"error":"subscription was modified while refreshing; refresh it again"}`，不覆盖新记录；慢更新遇到并发元数据修改会合并保留；定时刷新被取代时跳过并按 `[schedule] subscription <id> superseded by a newer refresh` 记录。

实现约定(M4,订阅定时更新):订阅的 `autoUpdate` 由后端调度器执行(没有对应的 HTTP 接口)。`mode` 为 `hours` 时是上次更新后每隔 `hours` 小时;否则是上次更新那天起每隔 `days` 天的 `hour` 点(进程本地时区)。只更新订阅里的节点,不自动部署、不重启内核;节点变了以后 `service/status` 的 `pendingRestart`(原因 `nodes`)会提示。停用的订阅、没开定时的订阅、只有粘贴内容没有地址的订阅不更新。失败后 10 分钟 / 30 分钟 / 1 小时退避重试。

应用约定(462 `applyIfChanged` + 511 增量):`POST /subscriptions`、`PATCH /subscriptions/{id}`、`POST /subscriptions/{id}/refresh` 改到节点池时,返回前同步跑一轮在线热更新(`hotapply.Service.RunNow`:mihomo 在 `data/mihomo/mihomo.hot.yaml` 生成热配置后 `PUT /configs?force=true`,sing-box `PUT /openbox/outbounds`),**不重启内核**;响应 `applied:{ok, changed, skipped?, message?, pendingRestart:{pending, reasons}}` 里 `ok` 是这次热更新是否成功、`changed` 是换掉的出站/endpoint 数,`message` 是失败原因;511 面板按最终 `pendingRestart.pending` 决定是否提示「重启内核后生效」,节点没变时仍不带 `applied`。内核没在跑 / 还没部署过配置时 `applied:{ok:false, changed:0, skipped:"not-running"|"not-deployed"}` 且不跑热更新。`pendingRestart` 仍按已部署输入指纹算,热更新只清 `nodes` 组,其它组该报照报。

> **`subscriptions/updates`(订阅页长轮询,`subs.WaitRevision`)**:`?since=` 是上次拿到的 `revision`(第一次传空)。版本和 `since` 不同(含空)就立刻返回 `{revision, nodesRevision}`;相同就挂住,等订阅 / 节点写盘(`persist` 和 `Delete` 之后唤醒)或挂满 20 秒(面板 25 秒没回就掐掉重来)再返回,没变时 `revision` 原样。两个版本都是内容摘要(不是计数器,后端重启后同样的数据版本不变):`revision` 随订阅列表任何变化(含刷新时的用量 / 更新时间)而变,`nodesRevision` 只随还有订阅引用的节点而变——面板据此决定只刷新订阅列表,还是连节点数据和服务状态(待重启提示)一起刷新。客户端断开不回响应;路由是字面路径,比 `{id}` 优先。面板侧:`useSubscriptionUpdates`(store/openboxSubscriptions.ts)在代理页和订阅页可见时挂着问;404 或响应里没有版本号(老后端)就不再轮询。

## `/api/openbox/system`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/system/timezone` | `fetchTimezone` (api/openbox.ts) | OpenboxTimezoneState | () |
| PUT | `/api/openbox/system/timezone` | `saveTimezone` (api/openbox.ts) | OpenboxTimezoneState | (zone: string) |
| GET | `/api/openbox/system/resources` | `fetchSystemResources` (api/openbox.ts) | SystemResources | (signal?: AbortSignal) |

`system/resources`(概览页「硬件负载」、侧边栏卡片、概览的「活跃终端」共用,前端每 2 秒取一次,取不到就当没有):响应 `{at, cpu:{usage, cores:[{id, usage}]}, memory?:{total, available, used, openbox?}, activeTerminals?}`,`at` 毫秒,CPU 单位 % 一位小数,内存单位字节。实现约定(`internal/sysres`,自己的设计,形状取自前端 `SystemResources` 和各组件的用法,没有参照上游):CPU 读 `/proc/stat`,用两次采样的差算(第一次调用隔 200ms 再采;距上一次采样不到 500ms 的调用直接用上一次的结果),`cores[].id` 形如 `cpu0`;内存读 `/proc/meminfo`,`used = total − available`(没有 `MemAvailable` 的老内核用 `MemFree + Buffers + Cached`),`openbox` = 后端自己 + comm 为 `sing-box` 的内核进程的 `VmRSS` 之和,读不到就不给;`activeTerminals` = 内核当前连接里出现的来源 IP 去掉本机地址 / 回环 / 未指定地址,已知 MAC 的(IPv4 读 `/proc/net/arp`,IPv6 读 `ip -6 neigh show`)合并成一个,没有邻居表项的各算一个;内核没在运行(读不到连接)就不给这个字段。读不到 `/proc/stat`(不是 Linux)回 503;内存 / 终端读不到只是少对应字段。**没做**:从终端里排除「真实路由测试」的虚拟终端地址(测试进行的几秒里它会多算一台)。需要在真机上核对:每核和总负载的读数、内存三项、`activeTerminals` 和路由器后台里的在线设备数是否合理。

实现约定(M5,仅时区):`zones` / `countries` 来自内置的 IANA 时区表(419 个时区,国家代码取自 `zone.tab`,UTC 没有);`zone` 读不到(没有服务管理器、命令失败)是空串,名单照给,不报错;`offset`(+08:00)和 `local`(路由器本地时间)问系统的 `date`,读不到也是空串;`platform` 是 `openwrt` / `systemd` / `none`。`PUT` 请求体 `{ zone }`:别名先换成名单里的名字(如 `Asia/Chongqing` → `Asia/Shanghai`,`Etc/UTC` / `GMT` → `UTC`),不认识 400;OpenWrt 上 system 配置里有别人暂存的修改时拒绝(500,说明原因),改失败会恢复原值;没有受支持的服务管理器 501;改完读回来与请求不一致 500。

## `/api/openbox/terminal-test`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/terminal-test` | `testTerminal` (api/openbox.ts) | OpenboxTerminalTest | (target: string, port?: number, method: OpenboxProbeMethod = 'GET') |
| GET | `/api/openbox/terminal-test/capability` | `fetchTerminalCapability` (api/openbox.ts) | OpenboxTerminalCapability | () |

实现约定(`internal/system/terminalcap.go`、`internal/system/vterm.go`、`internal/api/terminaltest`):`GET /capability` 只读,逐项检查建虚拟终端要的前提,缺的按 `root` / `netns` / `veth` / `lan` / `conntrack` / `dhcp` 的顺序列在 `missing`(永远是数组),`ok` = 一样不缺,`lan` 是要接的 LAN 口 `{ device, address, mask }`(没有是 `null`)。判据:`root` 是进程有效用户为 0;`netns` 是有 `ip`、`/proc/self/ns/net` 在、`ip netns list` 退出码为 0(OpenWrt 默认的 busybox ip 不带 netns,要装 ip-full);`veth` 是有 `ip` 且内核有 veth 驱动(已加载 / 编进内核 / 模块文件在 `/lib/modules/<版本>/` 下);`lan` 是有私有 IPv4 的 LAN 口(`br-lan` / `lan*` 优先,跳过隧道和容器网桥);`conntrack` 是 `/proc/net/nf_conntrack` 在或有 `conntrack` 命令;`dhcp` 是有 `udhcpc` / `dhclient` / `dhcpcd` 之一。判断不了的当缺,不猜。`POST` 请求体和校验与 `route-test` 一样:缺前提时 200 回 `{ target, mode: "lan", capable: false, missing }`。**前提都满足时(2026-11-04 起)**:用能力检测挑出的 LAN 口建虚拟终端(独立命名空间 + veth 接 LAN 网桥,`system.VTermNet.Ensure`)并 DHCP 取址(`AcquireDHCP`),200 回 `{ target, mode: "lan", capable: true, source: { kind: "virtual", name(命名空间名), ip, mac, via: "dhcp", dns(永远是数组), gateway(没给是 ""), lanDevice, reused, dhcpMs }, timing: { totalMs } }`;建不起来或取不到地址回 200 加 `setupError`(原因原文,没有 `source`)。**取址之后:** 有探测器时响应还带 `dns` / `exit` / `probeStderr`(见 `internal/nsprobe`);域名目标且终端问的 DNS 服务器正是本机 LAN 口地址、`dns.mode = dnsmasq` 且接管生效时,再带 `dnsForward: { forward: "kernel", plan: "all", to: <内核 DNS 入站地址> }`,其它情况不带(不猜)。**conntrack 取证(只读,`internal/conntrack`)的 DNS 部分:** 探测进程记下问 DNS 用的 UDP 源端口,后端据此在连接跟踪表(`/proc/net/nf_conntrack`,打不开退 `conntrack -L`)里认出这次的查询,给 `dnsEvidence: { flows, hijacked, answeredBy, line }`(回复方的地址或端口与被问的服务器不一致才算 `hijacked`;`flows` 为 0 = 读得到表但没有这次的记录);读不到表、没拿到源端口时不带该字段。**入口取证(`kernel` / `entry`):** 探测进程出结果后先留着连接,后端趁这时读内核连接表(按终端地址 + 源端口认出这一条)、conntrack(回复方有没有被改写、mark)和系统路由(`ip route get ... iif <LAN 设备>`),给 `kernel: {seen, inbound?, rule, rulePayload, chains, destinationIP?, host?, viaProxy, noDomain?}` 和 `entry: {kind, via?, reason?, redirectPort?, rewrittenTo?, device?, gateway?, masquerade?, error?, evidence}`(旁路时还有 `exit.forward`);判法见 `internal/api/terminaltest/entry.go` 的注释。证据不足一律 `kind: "unknown"` 并给原因,不猜;nft 旁路集合和入口模式拿不到,`evidence` 里不带 `set` / `autoRedirect`。探测器不能留连接、或没接内核连接表时这两个字段不出现。**旁路由:** DHCP 给的网关不是本机 LAN 口地址时,虚拟终端的网关和 DNS 改指到本机再测,`source.gateway` / `source.dns` 是改指之后的值并带 `source.override: { gateway }`;改指失败回 `setupError`。**`firstLayer`(2026-11-10):** 取址成功后、探测之前给 `firstLayer: { bypassEnabled, bypassSets, dnsMode, dnsForward? }`,取自已部署的 `config.json` 和档案:`bypassSets` 是 tun 入站 `route_exclude_address_set`(热切换裁剪名 `obflip-byp-<集合名>` 还原成 `<集合名>`),`dnsMode` 是档案的 `dns.mode`,`dnsForward` 在模式不是 dnsmasq 时为 `none`、dnsmasq 且接管生效时为 `all`、dnsmasq 但接管没生效时不带;读不到已部署配置或档案模式时整个字段不带。建终端失败(`setupError`)时也不带。**内核 DNS 实录(`kernelDns`):** 域名目标时,发探测之前先订阅内核日志流(Clash API 的 `/logs`,WebSocket,只在测试的这一两秒开着),从订阅期间的日志里截这次查询:`kernelDns: {seen, source, ruleIndex(没命中规则为 null), ruleText, action, server{tag,type,server,port,detour}, viaProxy, rewrite, outbound, chain, result, rcode, ttl, answers, ms, error, fakeIp, fakeIpLocal, v6?}`;订阅不上 `seen:false, reason:"no-log"` 带原因,日志里没有这个域名的查询 `reason:"not-seen"`;目标是 IP 或没接线时不带。依赖内核日志的写法(已用 sing-box 1.13.14 核对),认不出时不猜。**`kernelDns.chain`(2026-11-25 起):** 有内核代理列表时补全成「detour → 站点集 → 节点组 → 节点」——从 detour 出发沿内核此刻的「当前选中」走到末尾,最多 8 层(防环);内核里没有这个 detour(刚改过配置还没生效)就只给 detour,不猜。同一时刻只跑一次测试(后到的排队,等的时候取消就不跑);最后一次测试结束 5 分钟后自动拆掉虚拟终端(下次测试重建);进程启动清遗留、退出拆除见 `VTermNet.Guard`。没有接线(`Deps.Terminal` 为空)时回 501,不碰系统。

## `/api/openbox/traffic`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/openbox/traffic/month?${month ? ` | `fetchTrafficMonth` (api/openbox.ts) | OpenboxTrafficMonth | (month?: string, countDirect = true) |
| GET | `/api/openbox/traffic/day?day=&limit=&hour=&direct=` | `fetchTrafficDay` (api/openbox.ts) | OpenboxTrafficDay | (day: string, limit = 500, hour?: number \| null, countDirect = true) |
| GET | `/api/openbox/traffic/drill?day=&kind=&key=&by=&limit=&hour=&direct=` | `fetchTrafficDrill` (api/openbox.ts) | OpenboxTrafficDrill | (day, kind, key, by, limit = 200, hour?, countDirect = true) |
| GET | `/api/openbox/traffic/usage` | `fetchTrafficUsage` (api/openbox.ts) | OpenboxTrafficUsage | () |

> 实现约定(M3):四个接口都只接受 GET、响应 no-store。参数不合法回 400 加 `error`:`month` 要 `YYYY-MM`(缺省本月);`day` 必填 `YYYY-MM-DD`;`limit` 缺省 500(drill 前端传 200),范围 1 到 5000;`hour` 0 到 23(不给是整天);drill 的 `kind` / `by` 取 `client` / `node` / `host` 且不能相同,`key` 必填;`direct=0` 表示不统计直连,其余都统计。没有数据的日子 / 月份回空榜单和 0,不是 404。
> 数据来源:后台每 10 秒读一次内核的 `/connections`(sing-box 官方 Clash API),总量取累计总量的增量(含已关闭的短连接),终端 / 节点 / 访问目标来自各连接的增量,所以 `other` = 总量 − 各节点之和 = 没采样到的短连接;节点取出站链第一项(实际出口),访问目标取域名、没有则取目的 IP。启动后第一次、以及内核断开重连后的第一次只建基线,不记数。「走直连」指走 `direct` 类型出站的连接,`direct.tag` 是配置里第一个 direct 出站的名字(mihomo 的 `DIRECT` / `REJECT` 展示为本地化的「直连」/「拒绝」)。节点维度会把内置 `DIRECT`/`REJECT` 与当前内核所有 direct 类型出站(如 `dnsmasq`)归并到主直连展示名,下钻按归并后的 key 可查到历史别名行;`self`(路由器自己的地址)由接口层按地址补 `lan`/`wan`/`other`。终端的 `name` 取 DHCP 租约主机名,没有就不带。
> 存储:数据目录下 `traffic/`,每天一个 `YYYY-MM-DD.json`(24 小时合计加「终端 × 节点 × 访问目标」三维表)、最近 7 天另有 `YYYY-MM-DD.hours.json`(每小时各自的三维表,只看某个小时时用)、`index.json`(每天摘要与文件大小)。超过 30 天的日子只留访问量最大的 200 个访问目标,其余并入「其他」;超过档案 `traffic.keepMonths`(缺省 12,最多 36)个月的整天删除;只看某个小时、而那天的小时明细已过期时,榜单为空、小时合计仍在。`usage` 只读索引:`rows` 是三维表条数,`perDay` / `hourPerDay` / `oldPerDay` 取最近 14 天的平均文件大小。

## `/api/openbox/update`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| POST | `/api/openbox/update/cancel` | `cancelUpdate` (api/openbox.ts) | { result: string } | () |
| GET | `/api/openbox/update/check` | `checkUpdate` (api/openbox.ts) | { current: string; latest: string; via: string; hasUpdate: boolean } | () |
| GET | `/api/openbox/update/notes${latest ? ` | `fetchUpdateNotes` (api/openbox.ts) | OpenboxUpdateNotes | (latest = '') |
| POST | `/api/openbox/update/run` | `runUpdate` (api/openbox.ts) | { ok: boolean; output: string } | (channel: 'auto' \| 'direct' \| 'mirror') |
| GET | `/api/openbox/update/status` | `fetchUpdateStatus` (api/openbox.ts) | OpenboxUpdateStatus | () |

实现约定(M5 第一部分 + M6-5 的 `run` 前半):`status` 的 `version` 是本程序版本(编译时注入,开发构建是 `dev`),`builtAt` 是构建时间(没注入是空串),`singboxVersion` 读 sing-box 内核(读不到是空串),`channel` 是安装通道(`-update-mirror` / `OPENBOX_UPDATE_MIRROR` 配了前缀是 `{mode:"mirror",prefix}`,否则 `{mode:"direct",prefix:""}`),`status.stage` 没有在升级时是 `idle`;`geoVersion` / `geoDate` / `geoCounts` 读随包规则库的清单 `<geo-dir>/geodata.json`(没有清单时退回数目录里的 `*.srs`,按 `geosite-` / `geoip-` 前缀分类,此时不给版本与日期;一个 `.srs` 都没有就三个字段都不出现)。`check` 读仓库公开发布列表,**只认带本架构安装包(`openbox-<版本>-linux-<架构>.tar.gz`)的发布**,`latest` 是这些里面版本号能认出来的最大的一个,`via` 是 `api`(直连 GitHub API)或镜像前缀,读不到回 502 `{error}`;`hasUpdate` 在本程序版本认不出来(开发构建)时恒为 `false`。`notes` 永远回 200,取不到时 `note:null`、`error` 写原因,`url` 是发布列表页,说明超过 2 万字截断,`latest` 要是 `vX.Y.Z` 或 `vX.Y.Z-main.N`,别的写法后端忽略、自己再探一次最新版。`run`:`channel` 不是 `auto` / `direct` / `mirror` 回 400;`mirror` 但没配前缀回 400;已经有一次升级在跑回 409;其余立即回 200 `{ok:true}`,进度靠轮询 `status`。升级本身走四步——探测(按通道定版本与下载地址,已是最新直接 `done`)→ 下载(边下边算 sha256、边解压到 `<data-dir>/update/<版本>`;`manifest.json` 排在包的最前面,读到它就先核对版本 / 架构 / 剩余空间,不够当场失败)→ 校验(压缩包整体对 `SHA256SUMS`,再逐个对 `manifest.files` 并拒绝多余文件)→ 冒烟(用暂存目录里的新二进制跑 `openbox-backend -version`、`openbox-core` 的 hello、`sing-box version`,配置在的话再跑 `sing-box check`)。**这四步不碰系统**;提交(替换文件、重启、看门狗、回滚)是 M6-6,所以现在跑完会停在 `failed` 并说明「本次没有改动系统」。`cancel` 在提交之前有效,回 `{result:"cancelled"}` 或 `{result:"not-running"}`。

## `/api/storage`

| 方法 | 路径 | 前端函数(文件:行) | 响应类型 | 参数 |
|---|---|---|---|---|
| GET | `/api/storage` | `fetchRemoteSnapshot` (helper/persistentStorage.ts:85) | `{ entries: Record<string,string> }` | — |
| PUT | `/api/storage` | `saveRemoteSnapshot` (helper/persistentStorage.ts:108) | `{ ok, count }`(前端不读响应体) | `{ entries }`,整体替换;只保留 `config/` 开头的字符串条目 |
| PATCH | `/api/storage` | —(511 对齐,前端预留) | `{ ok, updated, removed }` | `{ entries?, removed? }`;合并 entries 并删除 removed,同样过滤非法条目 |

实现约定(511 对齐):设置按 `config/<键>` 一行一条存 `app_storage`(裸键,不存 `openbox/` 前缀);PUT/PATCH 只接受字符串值,`config/access-password-authenticated` 丢弃,单个请求最多 2000 条、键最长 256 字节、请求体上限 4 MiB;`entries`/`removed` 不是合法形状回 400 `entries must be an object with string values` / `entries must be an object with string values and removed must be an array of keys`。前端 `persistentStorage.ts` 启动时先 GET 全量快照到 `localStorage`(只读成功后才允许回传),之后 `config/` 下写入经 400ms 防抖 PUT 全量快照;`config/test-sites`(测试站点 JSON 数组,id 固定 `baidu/google/openai/telegram`,字段 icon/name/url)随该链路持久化。`/api/background-image` 为单独一行 `__background_image__`(PUT 必须是 `data:image/` 开头,上限 12 MiB;DELETE 清空后 GET 返回空串)。备份导出的 `panelSettings` 只含 `config/` 开头的非 password 键,导入时整体替换且保留本机已有的名字含 password 的键;全新安装/恢复出厂由 `internal/panelseed` 播种 526 随包默认（81 条：`corner-radius=16`、`dashboard-transparent=75`、`blur-intensity=7`、`custom-background-enabled=true`、`custom-background-image=local-image-1788361724032`）与默认背景图，老库无背景时按 `openbox/repair/panel-defaults-20261228` 补一次（含背景开关）且不动用户调过的值；初次远端快照水合会派发 StorageEvent 更新 Vue 设置 ref。

## 已知缺口(前端在调、后端还没有,2026-11-23 对账)

目前没有(2026-11-25 清零)。以后上游出新版重新对账时,新缺口先记在这里,做完一条就把它挪进对应分组的小节,并在 `STATUS.md`「前后端对账缺口」打勾。

不做:`/api/openbox/overview-links`(上游概览顶栏外链,例外 B)。

## 后端自带的接口(前端不调用)

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/health` | 健康检查,免登录,返回 `{ "ok": true, "version": "..." }`,给 procd / systemd / 监控用 |


### App 在线配对与按 token 拉配置(对齐上游)

- `GET /client/v1/:routerId/pair` → `{nonce}`;routerId 不对 `404 {"error":"unpaired"}`;同步关 `403 {"error":"disabled"}`。
- `POST /client/v1/:routerId/pair` body `{nonce,proof}` → `{sealed}`(base64url(iv||ct||tag),明文 `{token,key}`);proof 错 `403 {"error":"bad_code","remaining"}`;nonce 过期 `410 expired`;限速 `429 locked`。
- `GET /client/v1/:routerId/config/:token` → `{v:1,iv,data}`(标准 base64,设备 key AES-GCM)。设备校验(本节 `config/:token` 及下面的子资源共用):路由器 ID 不对、token 格式不对、库里没有这个 token,一律 `404 {"error":"unpaired"}`;认出设备之后同步开关关着才回 `403 {"error":"disabled"}`(只有拿着有效 token 的看得到这个状态)。响应都带 `Cache-Control: no-store`。
- `GET /client/v1/:routerId/config/:token/rule-set/:tag`(App 取规则集文件):`tag` 可带 `.srs` 后缀;只认随包规则库的 `geosite-*` / `geoip-*`(从规则库目录取)和用户规则集链接编出的 `list-<8 位十六进制>[-ip]`(从 `<数据目录>/rules` 取),别的名字(含路径穿越)和不存在的文件都是 `404 {"error":"not found"}`;成功回 `application/octet-stream`,支持 `Range`。
- `GET /client/v1/:routerId/config/:token/background`(App 取面板背景图,就是 `/api/background-image` 存的那一张):成功回原图字节,`Content-Type` 取自 data URL(`image/<子类型>`),响应头 `X-Openbox-Background-Version` 是内容的 16 位十六进制摘要;没设置背景图 `404 {"error":"not found"}`。上游背景图还可以是一个远程链接(回 302),自研只存上传的图片,没有这一支。
- 旧 `GET /client/v1/config?p=<nonce>` 已删除(对齐上游 v0.1.462:上游没有这个口,客户端配置只走 `config/:token` 和导出文件)。



### App token 内容过滤子资源(对齐上游)

- `GET /client/v1/:routerId/config/:token/content-filter` → `{v,iv,data}`(设备 key 封),明文 `{contentFilter: 元数据}`。
- `GET /client/v1/:routerId/config/:token/content-filter/:hash` → 同上封包,明文 `{document: 文档}`;hash 不等于当前 sha256 时 `404 {"error":"snapshot changed"}`。
- 设备不认得 `404 unpaired`;同步关 `403 disabled`。


### App 分享配对路径(对齐上游)

- `GET /client/v1/:routerId/share/:serverId/pair` → `{nonce}`(当前代数 gen)。
- `POST .../pair` body `{nonce,proof}` → `{sealed}`(base64url,明文 `{link,gen}`);proof 用 `openbox-share:routerId:serverId` 派生密钥。
- 与 `GET /client/v1/share?sid=&g=` 并存。router/服务器不存在 → `404 unpaired`。

### App 公开路由(对齐上游,已实现)

- `GET /client/v1/home/:routerId` → `{ok:true}`。
- `GET /client/v1/:routerId/regions` → `{groups, nodes, server, background, testSites, testSettings, version}`:其中 `testSites` 取面板设置 `config/test-sites`(缺省为随包四站 `baidu/google/openai/telegram`,每项补 `iconSvg`),`testSettings` 取 `config/speedtest-url` / `config/direct-test-url` / `config/speedtest-timeout` / `config/low-latency` / `config/medium-latency`(缺省 `http://www.gstatic.com/generate_204`、华为 connectivitycheck、5000/500/1000)。
- `GET /client/v1/:routerId/background`:面板背景图(与 `config/:token/background` 同一张),只校验 routerId。
- `GET /client/v1/:routerId/geodata/:tag`:规则库文件,只校验 routerId,不要求 token。

## 后端设置页字段与接口补充（v0.1.511 对齐）

- `GET/PUT /api/openbox/profile`：后端设置页使用/校验的字段包括 `directBypass`（默认 true）、`rejectQuic`、`bypassPorts` / `bypassPortsWhitelist` / `bypassPortsMode`、`mihomoTlsSniffPorts`、`ipv6` / `ipv6Proxy`（node/ipv4/bypass）、`tun.{stack,mtu,tcpMss}`、`testUrl` / `directTestUrl` / `testExpectedStatus`、`bandwidth.{intervalHours,intervalUnit,maxDownloadMB,startHour,endpoint,customUrl}`、`nodeScoreWeights.{latency,download,jitter}`（合计 100）、`traffic.keepMonths`、`updates.openbox.{auto,hour,days}`。`updates.openbox` 保存自动更新计划时不写 `channel`（下载通道固定 auto，由 `POST /api/openbox/update/run` 的 `channel` 参数表达）；`tun`、`bandwidth` 等对象的校验/规整规则见 `internal/profile`、`internal/bandwidth`。
- `GET /api/openbox/bandwidth`：响应 `{dailyBytes,lastError,measurements,nodes,pendingBySubscription,running,settings,updatedAt}`；`settings` 按 511 口径省略未显式设置的 `intervalUnit`，且 `startHour` 仅在 `intervalUnit=days` 时返回；字段顺序 `intervalHours、intervalUnit、startHour、maxDownloadMB、endpoint、customUrl`；自定义 URL 只收公开 https；PUT profile 显式 `customUrl:""` 会清空旧地址（保留 customUrl 字段为 `""`）。
- `GET/PUT /api/openbox/system/timezone`：返回/设置 `{zone,offset,zones,countries,local,platform}`；GET 的 `zones`/`countries` 与 511 列表一致（OpenWrt 调 `uci` + `/etc/init.d/system reload`，systemd 用 `timedatectl`）。
- `GET /api/openbox/diagnostics`：`format=open-box-diagnostics` 的脱敏诊断快照，顶层 `dnsPort53/format/generatedAt/kernel/lastDeploy/logs/measurements/settings/subscriptions/system/versions`，`kernel` 含 `config/configMeta/flip/nftTables/processes/status`。
- `GET /api/openbox/kernel/version` 返回 `{kernel,version,raw,ok,mihomoAvailable,mihomoInstalled}`；`GET /api/openbox/kernel/switch/preflight?kernel=` 返回 `{kernel,checks}` 或 `Accept: application/x-ndjson` 流式 8 项；`POST /api/openbox/kernel/switch` 始终 200 `{ok,code,stderr,warning?}`；`POST /api/openbox/factory-reset` 清空用户数据/密码后重新播种并停内核。
- 备份 `GET /api/openbox/backup` 的 `panelSettings` 导出 `config/` 开头且名字不含 password 的键（含 `config/test-sites` 等）；`POST /api/openbox/backup/import` 先全量校验，再在单个 SQLite 事务里整体写入（失败整份回滚），保留本机名字含 password 的设置；`panelSettings` 导入经前端 `normalizeManagedStorageSnapshot` + `stabilizeManagedStorageSnapshot` 后应用。

## 选择持久化与热更新协作（v0.1.516～517）

- `PUT /api/controller/proxies/{group}`（经 `/api/controller` 反向代理）返回 2xx 且请求体 `{"name":"..."}` 合法时，后端用 `SetChoice` 在同一事务写入 `selections` 快照并保留同值 `selections-pending` 保护、立即把选择写回档案 `routing.policies[].default` / `routing.fallbackDefault`，再排一次在线热更新；热更新/部署成功后会按当前配置 selector 成员表迁移并消费待生效项，默认出口变化不计入分流待重启指纹（忽略 `default/fallbackDefault/notes`）。
- 组改名会同一事务迁移 `selections` 与 `selections-pending` 的旧组名（新名已有值不覆盖，支持链式改名），并同一存储写事务更新档案 `routing.policies[].default`、`routing.fallbackDefault`、`clientRoutes[].outbound`。
- 热更新/部署/内核切换失败或取消不提交选择；热更新在写配置、迁移选择、写直连规则集或提交选择失败时会回滚已应用的内核出站与盘上配置（`RollbackFailed` 表示回滚本身失败）。

## 故障转移与内部保留出站（v0.1.516～517）

- `PUT /api/controller/proxies/{tag}`（经 `/api/controller` 反向代理）在解析 body 前检查内部保留出站：`__fo:` / `__uf:` / `__ob:` 前缀的 PUT 默认返回 403 `{"message":"不允许直接切换内部保留出站"}`（`Cache-Control: no-store`），不转发内核、不触发选择持久化/热更新/failover 回调；仅计划中 `mode=selector` 且 `subTag` 匹配的手动故障转移页签由 `failover.IsManualLane` 放行（`__fo:reject`、自动 urltest 子组、`__uf:`、`__ob:` 一律拒绝）。
- 合法 selector PUT 在转发前通知 failover `CancelForTags(group, choice)`（等待进行中的切换收尾后作废旧轮次），2xx 后执行选择快照/默认出口持久化并按同一 tags `RefreshForTags`（取消旧轮次、设 `manualRecheckAt=now`、`nextRoundAt=0` 立即强制复查）。
- 运行状态存于 app_storage 原样 key `openbox/failover-state`，JSON `{ "groups": { "<groupId>": { "laneId": string|null, "at": ms|null, "lastSwitch": Switch|null, "laneOrder": string[], "reorder": Reorder|null } } }`；派生组（`derived:true`/`id` 前缀 `uf:`）不落盘，移除的组/页签状态随下一次落盘清理，内容未变不重复写。
- 自动切换成功后：mihomo 内核且目标非 `__fo:`/`__uf:` 时重排 `mihomo.yaml` 对应 select 组 members（目标置首位）并合并 selections 快照，再异步 POST 控制接口 `/openbox/failover/connections`（body `{group,previous,selected,url,expected,maxAgeMS,reason?}`，`lane-failed`/空 reason 省略，3 次重试、间隔 1s、每次 10s/总 30s，失败只记日志）；其它内核非内部目标直接将 `[group]=target` 合并进 selections 快照。
- `GET /api/openbox/failover/status`：`paused` 可出现 `kernel-mismatch`/`parent-missing`（缺 ref/subTag/rejectTag/proxy 或内核成员与计划不符）；mihomo 下计划拒绝目标「拒绝」会解析到内核实际成员 `REJECT`。热更新/部署在配置无变化且无 `selections-pending` 时不迁移/写选择，有待生效选择仍提交消费；迁移选择优先级为快照 < 实时/本次 applied < pending。

## v0.1.516 内部原子回滚行为（无新增 HTTP 端点）
- 部署（`POST /api/openbox/deploy`、服务启动/重启、DNS 过滤应用）：hijack 模式在部署期间临时安装 `inet openbox_dns_transition`（LAN 53 端口防泄露，放行路由器内网目的与 bypass 终端），结束/取消后删除；失败按 `dnsSync` 快照/回滚到直连恢复。
- 内核切换（`POST /api/openbox/kernel/switch` 及 `/preflight`）：切换前对 DNS 接管做快照，切换失败/取消按快照恢复原接管现场；`dnsGuard` 预检对过渡规则做 `nft -c -f` 校验，切换期间安装/清理同一张表。
- 热切换/热更新（`FlipSyncer`、`hotapply`、`/api/openbox/profile|subscriptions|groups|nodes` 的 applied）：入口旁路与 dnsmasq 转发可在线更新；失败/取消时交换 flags、入口文件与 nft 表、DNS 接管文件/UCI、`config.meta.json` 与内核出站/配置全部回滚，下一轮自动重试。
- 入口文件：`entry-bypass.nft` / `mihomo-entry-bypass.nft` 写入失败时连同配置成对恢复；`WriteArtifacts` 任一伴生文件失败恢复已写文件；启动失败恢复 `mihomo` 原配置/入口/`router-kernel`/`mihomo-dnsmasq`/`config.meta.json`/`firewall-startup.conf` 与 DNS 快照。

## 解锁调度接口（v0.1.514～517）

- `GET /api/openbox/unlock-schedule/status` → 200：
  `{"active":bool,"running":bool,"progress":{"done":n,"total":n},"schedule":{"intervalDays":1|3|7,"startHour":0..23},"lastRunAt":ms,"nextRunAt":ms,"dedupedNodes":n,"dedupedChecks":n,"correlatedHoldPlatforms":[],"lastError":"","hotApplyPending"?:bool,"hotApplyState"?:"applied|pending|failed","policies":{策略名:{"policyId","status":"active|inactive_builtin|inactive_manual|blocked|blocked_untested","logicalTarget","effectiveOutbound","filter":[],"filterMode":"and|or","matchedCount","totalCount","untestedCount","matchedNodes"?[],"untestedNodes"?[],"excludedManualLanes":bool,"updatedAt":ms}}}`。基线无解锁策略时 `active=false`、`nextRunAt=0`、`policies={}`。
- `POST /api/openbox/unlock-schedule/run`（body 可空，可选 `{"force":bool}` 或 `?force=1`）→ 200：
  `{"ok":true,"reason":"queued|running","started":bool,"status":{同上 Status}}`；同轮已在执行时 `started=false, reason="running"`，不重复开轮次。
- `POST /api/openbox/node-info/{tag}/unlock`：原有手动解锁接口，结果写入解锁账本并触发调度器热应用（不新增响应字段）。
- 相关错误文案：Profile 校验（`unlockSchedule.*`、`routing.policies[].unlockFilter*`、`routing.custom does not support unlockFilter*`、`fallback target routing does not support unlockFilter*`、Netflix full/originals 互斥）；热应用结构变化返回 `applied:{"ok":false,"reason":"route","message":"目标分流解锁规则结构已变更，需要重启内核后生效"}`。

## 升级事务状态与策略显示排序（v0.1.514，无新增 HTTP 端点）

- 升级事务状态不在 HTTP 接口中暴露：由 `scripts/update.sh` 在 `$INSTALL_ROOT/.update-tx/` 持久化（`state` 阶段、`components`、`old_version`、`swapped`、`new_only`、`initd-backup/`），下次升级预检自动恢复；面板插件升级接口仍为既有 `/api/openbox/update/*`。
- `PUT /api/openbox/profile` 的 `routing.displayOrder`：面板保存改为串行合并并采用服务端返回顺序；失败回滚到上次已确认顺序并向调用方抛错，后端字段与校验不变。

## 订阅登录事务、缓存与重名引用迁移（v0.1.515，无新增 HTTP 端点）

- `POST /api/openbox/subscriptions/login`：登录成功后的会话先存内存 pending（仅内存保留明文密码，不落盘/不回传），响应 `loginId` 可立即用于预览；响应与预览的 `account` 带抓取时间 `at`（毫秒），默认 UA 为 `clash.meta/1.19.20`，不返回 `hasSavedPassword`。真正落盘发生在随后创建/更新订阅的同一 SQLite 事务内；只有目标记录 `autoUpdate.enabled=true` 时密码才在该事务内加密封存（失败返回 500 服务错误带 `保存登录密码失败: ...` 并整体回滚），未开启则只保存会话凭据不写密文；预览失败清理只清内存 pending。
- `GET /api/openbox/subscriptions`：登录来源订阅的 `account.hasSavedPassword` 按当前会话是否确有密码密文动态返回（true 才出现，存储记录不带该字段）。
- `PATCH /api/openbox/subscriptions/{id}`：登录来源从关闭切到开启 `autoUpdate.enabled=true` 且本地没有已保存密码时返回 400 原文「登录模式启用定期更新需要先填写密码并重新登录，以便本地保存用于自动刷新订阅链接」；重拉后节点名与链式代理/节点组/目标分流/兜底冲突返回 400 的 526 更新文案；任何写库/迁移失败整体回滚。
- `POST /api/openbox/subscriptions/preview`：普通预览不自动重登、不降级，旧凭据失效直接返回站点错误（如 400「站点登录已失效,请在登录页重新登录」）；登录来源账号用量在响应头无 `subscription-userinfo` 时回落账号接口用量并返回 `usage`。
- `/api/openbox/subscriptions/{id}/refresh` 与需要重拉的慢 `PATCH`：有已存密码密文且账号缓存过期时先尝试自动重登（失败后现有登录态仍可用则成功刷新并返回 `degraded:true` + `warning":"自动登录失败（…），已降级使用已有登录状态刷新"`），再失败退回记录上次订阅链接并返回 `degraded:true` + `自动登录失败（…）/站点登录刷新失败（…），已降级使用上次订阅链接刷新节点`；两边都失败错误为 `<主错误>；降级拉取上次订阅链接也失败:…`（无中间降级段）。刷新成功会把站点新订阅地址、账号 `at`、用量与 UA 写回记录。`SaveResult.degraded` 在降级告警时出现。
- 节点名冲突错误文案：创建/保存 `%s的节点「%s」和%s同名,没有保存。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字`；更新/刷新 `更新后的节点「%s」和%s同名,这次更新没有保存(旧节点照用)。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字`。节点顶替/自动改名的引用迁移由后端在订阅写入事务内完成，不新增参数或端点。

## 自动重命名节点身份字段（v0.1.516，无新增 HTTP 端点）

- 节点 JSON（`openbox/nodes`、备份 `nodes[]`、客户端配置 `source.nodes[]`）新增可选 `autoRenameBase`：自动模板命名节点为含 `{seq}` 的模式串（如 `香港-{seq}` 或带订阅名前缀 `机场 | 香港-{seq}`）；手工改名/关闭自动改名节点不输出该字段。订阅刷新/慢修改在事务内用同一身份规则迁移选择快照、待生效选择、节点组、链式代理上游、策略默认出口/兜底、自定义分流、终端分流与共享服务器引用；无新增/变更路由或响应字段。

## OpenWrt 离线安装包与安装脚本（v0.1.514、v0.1.515，无新增 HTTP 端点）

- 发布产物新增 `open-box-<版本>-openwrt-<x64|arm64>.ipk`（opkg）与 `.apk`（apk）及各自 `.sha256`；包内钩子安装/升级时停旧服务等待内核退出，覆盖升级保留 `/opt/open-box/data`、`etc` 与已有 `data/panel-port`（无文件时旧库 2026/新装 3036），首次安装清理旧脚本文件；卸载走 `uninstall.sh` 并同步清理 opkg/apk 登记。
- `sh install.sh --file <本地.tar.gz>`：跳过联网下载与在线依赖补齐，校验同目录 `.sha256`（若存在）、gzip/`meta.json`/架构/完整包内容，保留原安装包；`--file` 与 `--direct`/`--mirror` 互斥。下载或安装被 Ctrl+C/TERM 中断时终止下载子进程、清理半成品（含解包中断时已铺下的文件）/临时目录并以 130/143 退出。`update.sh` 下载取消同样终止子进程，离线依赖只提示不联网。

## Docker 首次安装失败清理（v0.1.512，无新增 HTTP 端点）

- `docker/install.sh` 在首次安装健康检查失败或安装未完成时删除本次创建且 `com.openbox.install-dir` 标签匹配当前 `$DIR` 的容器，清理 `$CONFIG.tmp` 与安装锁并保留配置/数据卷；覆盖安装失败仍恢复旧容器。无新增或变更 HTTP 接口。

## 订阅代理出口字段与校验（v0.1.512，无新增 HTTP 端点）

- `GET /api/openbox/subscriptions` 的订阅对象新增可选 `proxyOutbound`（非空才输出）；`POST /api/openbox/subscriptions`、`PATCH /api/openbox/subscriptions/{id}`、`POST /api/openbox/subscriptions/preview`、`POST /api/openbox/subscriptions/login`、`POST /api/openbox/subscriptions/node-share` 接受可选 `proxyOutbound`（字符串，trim 后最长 128 rune，空串清除），类型/长度错误分别返回 `proxyOutbound must be a string` / `proxyOutbound length exceeds limit`。列表不为新记录默认补 `directNodes:true`（旧记录已存 true 才输出；`directWebsite` / `directSubscription` 仍显式默认 true）。
- 关闭 `directWebsite`（登录来源）或 `directSubscription` 且对应来源存在时保存 / 预览 / 登录必须提供 `proxyOutbound`，否则 400 `关闭官网直连或订阅链接直连时必须选择代理出口`；出口不存在或停用返回 `代理出口「%s」已不存在或已停用，请重新选择`；直连开着时允许保存任意非空 `proxyOutbound`（不校验存在性），粘贴来源（`content`，无 URL/账号）忽略并清空 `proxyOutbound`、不要求出口，URL 来源 `directWebsite=false` 但无账号不要求出口；刷新 / 重建在出口缺失或失效时返回对应 512 文案。后台拉取与登录经所选出口临时本地代理，回环主机（`localhost` / `127.0.0.0/8` / `::1`）跳过代理直接请求，实际经代理请求失败返回 `failed to fetch subscription: <Go error>`（直连仍 curl 错误格式）；内核配置为关闭直连的订阅官网/订阅链接域名生成到 `proxyOutbound` 的路由规则，后端通过内核 `GET /openbox/runtime` 探测与 `PUT /openbox/outbounds` 的 `runtime.routeRules` / `runtime.dnsRules` 在线热换代（写回 `config.json`；v0.1.525 第二条起 runtime route/dns 成功热换代各计 `applied.changed` +1）；面板订阅卡片显示「无出口」胶囊并产生系统告警。

## 订阅预览快照 token（v0.1.512，无新增 HTTP 端点）

- `POST /api/openbox/subscriptions/preview` 与 `POST /api/openbox/subscriptions/login` 成功响应新增可选 `previewToken`（UUID v4；仅预览 / 登录无 `warning`、`degraded` 时签发）；`POST /api/openbox/subscriptions/preview`、`POST /api/openbox/subscriptions`、`PATCH /api/openbox/subscriptions/{id}` 接受可选字符串 `previewToken`（非字符串按未传忽略；无效 / 过期 / 指纹不匹配时静默回退正常拉取）。
- 快照为进程内缓存：15 分钟 TTL、最多 16 条，按来源（URL / URLs / 规范化 URL entries / trim 后 content / loginId / UA）与 `directSubscription` / `proxyOutbound`（登录来源另含 `directWebsite` 与会话站点 / UA；普通 URL/粘贴来源忽略 `directWebsite`）匹配；改名规则与启用前缀时的名称不参与匹配，命中时按当前名称 / 改名规则对原始解析结果重新改名。命中时预览 / 创建 / 更新跳过网络拉取与临时代理，创建 / 更新成功提交后消费 token（失败不消费），预览复用签发新 token；登录快照保留 pending 会话供保存事务封存密码。`PATCH` 仅在来源 / UA / 改名规则确实变化（或启用前缀时改名）才重建拉取，规则未变的保存不重复拉取。`previewToken` 不落盘、订阅列表与备份不输出；`node-share` 与测速的预览节点不复用快照。

## 故障转移延迟缓存失效与 30 秒复测（v0.1.513，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口；内部行为：`/api/openbox/failover/status` 对应的故障转移管理器在决策切换前，若目标页签最近通过结果超过 30 秒（或缺少时间戳），先强制现网复测目标节点（single 唯一节点 / selector 当前选中 / urltest 当前选中成员）并重新决策后再切换，最多补测一次；复测失败不切该备用，urltest 选中成员明确失败判 down。自动切换成功与手动 selector 切换后调用 `latencyprobe.Scheduler.InvalidateTags` 清除相关节点共享结果缓存并推进代数（在途旧结果丢弃），不重置调度器 `lastTested`、不强制提前定时探测（多 WAN 切网按例外 H 不做）。状态响应移除 `recheckPending`，lane `role` 为 `primary` / `backup-N`；例行探测 priority `background`，复查轮固定 10 秒后再跑；间隔内 `refresh` 只重排决策不探测。

## 连接页目标分流提示通知（v0.1.514，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口；连接页目标分流弹窗继续使用既有 `GET/POST/DELETE /api/openbox/profile/target-routing` 与目标连通性探测接口。前端把「部分规则集暂时无法核对」提示改为右上角 warning toast（key `target-routing-incomplete`），查询变化/卸载时关闭；错误、保存结果与测速错误继续使用 `target-routing-error` / `target-routing-test` 等右上角 toast，loading / 无命中 / 底部说明保留页内。

## 节点池与连接采集边界（v0.1.516，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。内部节点池 `PoolNodes` / `Catalog` / `CatalogTx` 的活跃节点集合按上游 526 边界包含非空 `subscriptionId` 的孤立节点、排除空/缺失 `subscriptionId` 与停用订阅节点；`RestoreAppend` 对与 reserved 非节点出站名冲突的导入节点自动追加 `-2/-3` 后缀并计入 `restore.renamed`。
- 流量采集接口（`/api/openbox/traffic/*` 与节点质量使用时长/流量）不再统计 `chains` 为空或首项为空的连接，避免「未知」节点行随采样波动；内核累计总量仍按连接快照总量增量记录，有效链但缺来源/域名的连接仍归「未知」。

## 故障转移手动页签切换与已选节点保持（v0.1.520，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。`PUT /api/controller/proxies/{tag}` 对故障转移内部手动选择页签（`__fo:<groupID>:<laneID>`，计划或节点组存储中 `mode=selector`/`manual:true`）放行并保持已选节点；`__fo:reject`、自动 urltest 子组、`__uf:`、`__ob:` 仍返回 403 `不允许直接切换内部保留出站`。手动页签选择继续写入 `selections` 快照/待生效区并在部署或热更新后由选择迁移恢复；`__fo:` 不再被内部选择过滤剔除。

## WireGuard 分享链接与 MTU（v0.1.520，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。订阅解析（含 base64 订阅、Clash、sing-box endpoints）新增 `wireguard://` / `wg://` 分享链接：节点字段为 `private_key`、`peer_public_key`、`local_address`、可选 `pre_shared_key`、可选 `mtu`；非法链接在预览/导入的 `skipped` 中类型为 `wireguard`、原因为 `invalid`。节点分享（`POST /api/openbox/subscriptions/node-share`）与公开 `/sub/<token>` 的链接输出在 WireGuard query 中增加 `mtu`；公开分享 sing-box 输出 endpoint 增加 `mtu`，Mihomo 代理输出增加 `mtu`；Clash 分享输出保持上游 520 的 private-key/public-key/ip 口径。
- 诊断脱敏（`GET /api/openbox/diagnostics` 的分享链接替换）补充 `wg://` 前缀；`reserved` 字段在 520/526 分享链接与内核输出中不解析、不输出，仅随既有 `Node.Fields` 存储与指纹保留。

## 私网策略 CIDR 分流与 TUN 排除（v0.1.520，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。`GET /api/openbox/config/preview` 与部署生成的 sing-box 配置中，启用目标分流的 `ipCidr` 及 IP 目标覆写若与私网段重叠，会从 `ip_is_private` 直连规则中挖掉（写为 logical AND 加 `ip_cidr` + `invert:true`），并把对应 punch CIDR 从 TUN `route_exclude_address` 排除表中挖出，使这些私网地址进入策略分流；本机 `localSubnets`、TUN 网段、回环、链路本地与组播保持受保护。Mihomo `mihomoTargetRules` 的 `GEOIP,lan` 直连规则同步改为 `AND((GEOIP,lan,no-resolve),(NOT,IP-CIDR punch)...)`，由 core 根据 `routing` 与 `localSubnets` 内部计算，不再接收旧 `policyDirectCidrs` 字段。

## Clash 订阅导入 MASQUE 与 Mihomo 适配（v0.1.521，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。Clash 订阅解析（`POST /api/openbox/subscriptions/preview`、创建/更新、`POST /api/openbox/subscriptions/node-share` 等共用 `sub.Parse`）新增 `type: masque` 节点，字段为 `private_key`、`public_key`、`network`、`ip`、`ipv6`、`uri`、`sni`、`mtu`、`udp`、`handshake_timeout`、`skip_cert_verify`、`name_cert_verify`、`congestion_controller`、`cwnd`、`bbr_profile`、`ip_stack`、`remote_dns_resolve`、`dns`；非法节点在 `skipped` 中 `reason:"invalid"` 并带上游同款 detail（2026-12-26 实测补：`network` 仅 `h3-l4proxy`，`ip-stack` 运行时非 map/mode 非法及 x509 密钥解析失败按 mihomo 日志形态返回）。`POST /api/openbox/subscriptions/node-share` 对 masque 节点返回 400 `MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出`。
- `GET /api/openbox/config/preview` 与 Mihomo 部署配置中，masque 节点输出为 `type: masque` 的 Mihomo proxy；sing-box 配置生成（`configDetailed`/后端 sing-box 生成器）跳过 masque 等仅 Mihomo 节点，避免 `no outbound emitter for type: masque`。公开 `/sub/<token>` 的 Clash 输出包含 masque 字段，sing-box/base64 输出跳过仅 Mihomo 节点。

## 订阅 MAX= 元数据行与多 UA 空响应诊断排序（v0.1.521，无新增 HTTP 端点）

- 无新增或变更 HTTP 接口。`POST /api/openbox/subscriptions/preview`、创建/更新/刷新及内容解析共用 `sub.Parse`：分享链接正文（含 base64 解码内容）忽略大小写不敏感的 `STATUS=` / `REMARKS=` / `MAX=` 元数据行（要求行内不含 `://`）；非法分享 scheme（不匹配 `^[a-zA-Z][a-zA-Z0-9+.-]*$`）在 `skipped` 中记录 `reason:"invalid"`、`type:""`。自动拉取按 526 的 8 个 UA 依次尝试，429 立即停止；全部失败时错误响应仍为 HTTP 400，正文为 `{"error":"…"}`：优先返回最佳空解析诊断（识别格式+skipped 线索 > 识别格式零节点 > 未知非空正文 > 未知空正文），否则传输/结构错误、HTTP 状态码聚合（去重升序、全部 401/403/404/410 机场拒绝、全部 5xx 服务器出错、其余通用拒绝，带实际去重 UA 数）或空正文诊断。未知格式与仅元数据内容返回 526 长文案（含网页订阅认证与同一出口 IP 提示）；识别格式零节点不再返回 500。`subscription-userinfo` 响应头解析不变。

## 手动测速与解锁出口协调（v0.1.522，手动解锁新增 409/408）

- `POST /api/openbox/node-info/{tag}/unlock` 新增出口协调错误响应：同一出口正有手动带宽测速（或其他前台占用）且 500ms 内未释放时返回 HTTP **409**，正文 `{"error":"同一出口正在测速，请稍后重试"}`；等待期间请求上下文取消返回 HTTP **408**，正文 `{"error":"请求已取消"}`。成功响应字段、缓存/刷新、账本与热应用行为不变；`GET /api/openbox/unlock-schedule/status`、`POST /api/openbox/unlock-schedule/run` 字段不变。
- `POST /api/openbox/bandwidth/nodes/{name}` 与 `POST /api/openbox/bandwidth/subscriptions/{id}` 的请求/响应字段与既有错误映射（404/409 停用订阅）不变；后台定时解锁（`unlock-schedule` 轮次）在手动带宽待测、前台占用或带宽活动时让路/被抢占，不写失败账本并在释放后自动续跑，不新增接口。手动带宽在手动解锁期间排队时保持 pending 并在解锁结束后执行，不返回协调错误。
- 出口协调按共享 Tracker 的域与资源重叠判断（带宽域 `bandwidth_manual`/`bandwidth_bg`，解锁域 `unlock_manual`/`unlock_bg`；默认 WAN `default-wan`，同域并行、跨域互斥/抢占）；HTTP 层仅手动解锁暴露上述 409/408，其它端点形状不变。

## 停用订阅在代理页隐藏与启用订阅统计（v0.1.525，无新增/变更 HTTP 端点）

- 无新增或变更 HTTP 接口。`GET /api/openbox/subscriptions` 仍返回全部订阅（含 `enabled:false`，缺省视为启用），`PATCH /api/openbox/subscriptions/{id}` 的 `enabled` 开关与 `POST /api/openbox/subscriptions/{id}/refresh` 契约不变；面板在代理页按 `enabled !== false` 过滤展示、批量刷新与测速，设置 → 订阅管理仍显示全部订阅并可通过既有 PATCH 重新启用。`GET /api/openbox/groups` 的 `availableNodes` 字段不变，面板以启用订阅名过滤出订阅节点名用于订阅页签全部测速与自动刷新候选。后端未改动。

## Sing-Box 停用/删除订阅后闲置节点专用 DNS 与规则热加载（v0.1.525 第二条，无新增 HTTP 路由，补齐订阅 applied 响应字段）

- 无新增或删除 HTTP 路由。`GET /api/openbox/subscriptions`、`PATCH /api/openbox/subscriptions/{id}`、`POST /api/openbox/subscriptions/{id}/refresh` 等既有契约保持不变；启用订阅的 `PATCH` 修改 `nodeDns` 现在计入 `changed=true` 并同步触发热应用，返回 `applied`。`applied` 补齐与 526 对齐的可选字段：失败原因码 `reason`（如 `dns-infrastructure`）与 `pendingRestart.details`（仅 pending 时输出明细数组）。
- `POST /api/openbox/subscriptions` / `PATCH` / `refresh` 新增/变更节点专用 DNS 解析器且未在部署态时：HTTP 200，`applied={ok:false,changed:0,reason:"dns-infrastructure",message:"新增或变更的节点专用 DNS 需要重启内核后生效",pendingRestart:{pending:true,reasons:["dns","nodes"],details:["dns_node_resolver","nodes_and_groups"]}}`；改回部署态已有解析器后 `applied={ok:true,changed:0,pendingRestart:{pending:false,reasons:[]}}`。仅停用/删除订阅（解析器退役）时热应用成功且 `pendingRestart.pending=false`；同一内核进程内重新启用相同解析器同样热应用成功，不要求重启。
- `pendingRestart.reasons` 输出顺序按 526 实测为 `dns`、`nodes`、`route`、`inbounds`、`system`（永远是数组）；`pendingRestart.details` 仅在 pending 时输出（固定明细顺序），`applied` 无失败原因时省略 `reason`。`GET /api/openbox/service/status` 的 `pendingRestart` 与上述 reasons/details 同口径（仅 Sing-Box 启用退役方向性逻辑，Mihomo 路径不变）。无其它请求字段或错误文案变化。

## 批量刷新重启提示按最后内核状态（v0.1.525 第三条，无新增/变更 HTTP 接口）

- 无新增、删除或变更 HTTP 路由与请求/响应字段。面板继续消费既有 `POST /api/openbox/subscriptions/{id}/refresh` 的 `changed` / `applied.pendingRestart` 与 `GET /api/openbox/service/status` 的 `pendingRestart`；后端返回结构不变。
- 面板行为：批量刷新以最后一条带 `applied.pendingRestart` 的响应为准（包括 `pending:false`），提示前把该状态同步进共享服务状态；`changed && pendingRestart.pending` 优先显示按 `pendingRestart.details`/`reasons` 翻译的标准待重启提示（通知 `key=restart-pending`），共享提示显示成功则不再叠加订阅专用「部分变更需重启内核后生效」；内核未运行时回退订阅专用文案（同 key）；正常成功提示 `key=subscription-saved`；待重启签名清空时关闭 `restart-pending` 提示。`OpenboxSubscriptionSaveResult.applied` 前端类型补齐可选 `reason`（如 `dns-infrastructure`）与 `pendingRestart.details`。
- 本地验证：真机 `.5` 526 与 `.6` 临时新面板 3 个 CDP 场景的 toast 文案/数量/类型、侧栏重启按钮状态与 refresh 调用顺序一致；`pendingRestart=false` 与 API 基线恢复校验通过。

## 面板持久化存储与背景图同步（v0.1.512 #1083，无新增/变更 HTTP 路由）

- 无新增、删除或变更后端 HTTP 路由与响应结构。面板继续使用既有 `GET/PUT/PATCH /api/storage` 与 `GET/PUT/DELETE /api/background-image`（后端已支持 PATCH 增量与背景图错误 `{message}`，本次后端未改动）。
- `GET /api/storage`：面板启动时带 `cache:'no-store'` 拉取远端快照，仅接受 `config/` 白名单键（100 键：上游 99 键 + 本地 `config/speedtest-expected-status`）；远端非空合并写回本地，远端空且本地非空时整份 `PUT` 过滤快照，远端不可达且本地为空时进入延迟水合并在恢复后补拉合并。
- 写回行为：本地变更 400ms debounce 后优先 `PATCH /api/storage` 仅提交变更键；收到 404/405/501 时回退整份 `PUT /api/storage` 过滤快照。离线/失败时待同步操作（set/remove）保存在本地 `openbox-storage-pending-v2` 并跨刷新保留，`online` 或退避重试（3/10/30/60s）恢复后提交；`beforeunload`/`pagehide`/`visibilitychange` 用 `keepalive` flush。认证状态未验证（`GET /api/auth/status` 失败）时不发 storage 请求、不安装存储 patch。
- 背景图：`GET /api/background-image` 服务端优先（`cache:'no-store'`，可 abort），成功值回写 IndexedDB；服务端返回空值时清空 IndexedDB 与显示但保留背景设置键。`PUT /api/background-image` 失败按响应 `{message}` 或 `HTTP <status>` 抛出，面板 toast「背景图保存失败：{message}」（`backgroundImageSaveFailed`），不更新本地背景地址/IDB/样式；成功后才写入本地 `local-image-<ts>` 与 IDB。`DELETE /api/background-image` 为 best-effort，失败不影响本地清理。
