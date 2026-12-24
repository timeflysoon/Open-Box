# 进度

只记**现在的状态**:当前状态、待办、已知限制、CI 门禁。做过什么看 `git log -- backend`;
2026-12-10 整理前的完整旧版(M0~M6 勾选清单、逐批日志)在 tag `docs-before-cleanup-*` 里,要查某个日期的细节就在那份里搜日期。
规则与有意例外见 `docs/ALIGNMENT.md`,对上游真机比对的结论见 `docs/UPSTREAM-DIFF.md`。

## 全局记录

- 2026-12-12：对齐范围固定为 v0.1.511，不再追上游新版本。原因：上游自 v0.1.463 起为闭源二进制，逐项对账无终点。
- 511 静态基准：`refs/heads/v0.1.511` @ `737dbc4cee53c5cd1cf734a5bb8f3c539d7cf7ba`；`.upstream-synced` = `v0.1.511`。
- 脚本行尾：仓库无跟踪 CRLF，已补显式 LF 规则与打包/CI 门禁；路由器 `/root/install.sh` 的 `\r` 来源未确认。README 的 liandu raw/mirror 均 0 CR、与 HEAD 仅差仓库名 4 字节。
- 阶段二：`backend/docs/RECONCILE-511.md`；清单 `backend/docs/CHECKLIST-511.md`，读完并登记 3,564/3,564；已对账 8,832/8,832（511 静态 3,474/3,474，462 语义 5,358/5,358）；对账表差异/缺失 **0**，`[ ]` **0**；需真机验证项 **0**。只剩 Docker 运行时因环境没有 docker 无法验收，见「已知限制」。

### 2026-12-21 客户端页签对齐 v0.1.511

- 范围：客户端页签下「路由器标识、地区分流、节点分流、本地分流、内容过滤」的页面/接口/后端/clientbuild 产物与文档；A~G 例外未动。
- 路由器标识 / 地区分流：`client-app/info` 的 `serverInfo` 四键空值形状、公开 `/regions` version(默认三组 `f12b88e1598180c4`)、默认地区分流与三语文案；ShareRegion DNS 支持 UDP/TCP/DoT(`tls://` 规整)、`bootstrap` 对象、extras/主上游 `wan`、CN 代理 raw `wan` 报错与 DoT 主机名校验（72+56+59=187 条真机用例 .5/.6 响应逐项一致）。
- 节点分流（共享网络 / 分享码）：share-codes 每服务器 `pairCode+gen`、链接按 PBKDF2-SHA256 200k 封 `sealed`；`GET /pair` 自动建 gen，`POST /pair` 校验 nonce + HMAC proof 后返回封的 `{gen,link}`；连接变更仅轮换 gen；rotate 换码并应用为 `restarted`；`BuildShareLink` 覆盖 ss/vless/tuic/hysteria2/mixed；旧协议移除。
- 本地分流 / 导出：client bundle 明文按 511 编码（顶层与 map 键字典序，`contentFilter.sets` 的 SetMeta 保持字段顺序）；导出 bundle 含 `document` 字符串与背景 base64 `data`，token/公开 bundle 仅元数据/无 data；`LegacyImportCode` 为 `openbox://import?v=1...`；`source.nodes` 回填订阅来源；`source.profile` 补顶层 legacy 字段；fingerprint 忽略 background.data。
- 内容过滤：默认三份 YouTube / 今日头条 / 知乎（内嵌 `defaults.json`）；Save/Preview 双条件（规则 + MITM 域名）与全角逗号文案、脚本抓取硬错误、仅保留声明 arguments 且默认值填充、新建 set id 16 位小写 hex；快照 sha256/size 按合并 Document 正文，默认 `3efc2cd3…` / 227615；真机保存/预览/错误路径逐项一致。
- 架构对齐（`clientbuild`/`clientbuild.go`）：模板删 ghfast DNS/路由规则、`default_mark`、境外 FakeIP reject、仅路由器入站的规则、domain_resolver 取 server 字符串；`EngineVersionFor` 10/11/12/13；`source.upstreamRoutes` 与 dns-proxy detour；`source.engineVersion`；`Patch` 增 `disableBandwidth`；`source.nodes.source` fallback。
- 测试：`go test ./internal/clientapp/... ./internal/clientbuild/... ./internal/shareservers/... ./internal/contentfilter/... ./internal/api/clientapp/... ./internal/api/contentfilter/... ./internal/api/profile/... ./internal/profile/... ./internal/singbox/...` 通过；`vue-tsc --noEmit`、`vite build` 通过。

- 追加（2026-12-21）：档案可选字段对齐 511 全新档案实测——`bandwidth.intervalUnit/startHour` 仅显式写入才输出；`dns.fakeIpRange`/`domainUpstreams`/`fakeIpFilter`/`filter` 未设置不预置；`dns.rewrite` 新档案默认 `initialized:1` + 两条默认规则；`updates.openbox` 默认仅 `auto/hour`；旧 main 自动落盘的默认值通过 `openbox/repair/profile-defaults-511-20261221` 一次性清理并保留非默认/显式值。夹具级真机复验（同一份 511 SQLite + 规则集/geo 数据、同背景/规则配置）：`config`、`flags`、`ruleFiles`、`ruleSets`、`contentFilter`、`view` 逐项 diff=0；`source.profile.routing.policies` 顶层旧字段改为保留已有值不再覆盖。
- 追加（2026-12-21 订阅字段）：511 实测记录字段为 `nodeDnsManual`（手填 true、自动省略），输入 `nodeDnsAuto:true` 转自动、`false`/不传且有值转手填，`nodeDns:null` 不带 auto 时保留原 manual；`kernelStale` 仅列表响应现算（含 0），不落盘、不进 bundle。main 的 Record 改存 `nodeDnsManual,omitempty`、`nodeDns,omitempty`、`KernelStale json:"-"`，旧 main `nodeDnsAuto` 读入兼容转换；列表响应补 `kernelStale`；前端响应类型和订阅弹窗自动填 DNS 判断改为 `nodeDnsManual`（请求仍发 `nodeDnsAuto`）。夹具真机复验：`/api/openbox/subscriptions` 两边记录 JSON 相等，导出 bundle 仅 `source.profile.businessPreference`（例外 C）一处差异，其余 `config/flags/ruleFiles/ruleSets/contentFilter/view/source` 全部 diff=0。
- 真机对比（.5 511 vs .6 main，干净 DB 后）：`source.profile` 仅剩例外 C `businessPreference` 与例外 E `nodePorts`；其余 bundle 差异为设备状态/环境（背景 blur 设置、订阅节点内容与统计、设备级规则集 srs 版本、custom 端口规则、选择器当前节点）。

### 2026-12-21 DNS 设置页对齐 v0.1.511

- 范围：DNS 劫持（`dns.mode` / `listen53` / FakeIP 网段）、DNS 上游（直连/代理、DoT/DoH、extras、地区判定与 upstream-test）、指定域名 DNS（`domainUpstreams`）、DNS 重写、域名过滤（名单产物、预览、records/summary）、域名解析查询；A~G 例外未动。三语文案、`vue-tsc --noEmit`、`vite build` 通过。
- 档案校验/规整：`dns.mode/region/directProtocol/proxyProtocol` 非字符串/null 报 `must be one of …`；`split` 不做类型校验；`domainUpstreams.rules.protocol` 接受缺省/空/null 并按地址头推断（`https://`→https、`tls://`→tls），非字符串仍报错；DoH URL 拒绝查询串；`tls://host[:port]` 在 direct/proxy/extras/domainUpstreams 中换算 host+`protocol:tls`+端口（内嵌端口优先，否则补丁端口/默认 853），`https` 端口只认 URL 内嵌（无则 443，忽略 port 字段）、空/`/` 路径生成默认 `/dns-query`；`domainUpstreams` 域名格式/数量、bootstrap 文案、规则上限等 511 错误文案逐项对齐（真机 .5/.6 存库/状态用例全部一致）。例外 E 的 `fakeIpFilter` 保持 main 严格校验。
- sing-box core：`domainUpstreams` 产物改为 511：server tag `dns-domain-0..`（停用规则不占号，按协议/主机/端口/路径/生效 bootstrap 去重，显式默认 bootstrap 与省略等价，IP 上游忽略 bootstrap）；规则先精确 `domain` 后后缀 `domain_suffix`，各自按规则顺序且相邻同 tag 合并去重，后缀按域名长度降序稳定排序；`split=true` servers 排在重写后/代理前，rules 排在 HTTPS 空应答与域名过滤后；`split=false` servers 排在重写后/终端自定义 DNS 与 dns-local 前，补上终端本地规则位置；`/api/openbox/config/preview` 对 direct/proxy/domainUpstreams 多组用例 DNS 子树与 .5 逐字段 diff=0。
- 域名过滤：511 产物命名与路径（`data/dns-filter/dns-filter-<id>-block|important|allow|allow-important`、`dns-filter-user-allow`，分片 `-2/-3`，`data/dns-filter/<tag>.srs`），`filterKey` 用 511 的 `SettingsKey511`（默认 `9c84f4ffb8b87c31`，与 `.5` applied.key/config.meta 一致）；档案开启过滤但产物未匹配当前设置时 `/config/preview` 返回 500 `{"message":"域名过滤名单尚未准备好,请更新名单后应用 DNS 设置"}`，与 511 一致；同时写 mihomo 过滤产物 `data/mihomo/filter-<key>.json`（`{names,rules,sets}`）并在 mihomo.yaml `dns.openbox-dns-policy.filter` 指向它，真机 mihomo 产物键名/路径/结构对齐 511。
- mihomo DNS 段：`domainUpstreams` 输出对齐 511：`nameserver-policy` 值为单元素数组并插在重写后、本地主机名/站点集前（精确按输入顺序、后缀按长度降序稳定排序、同类型同域名先到先得），DoT/DoH 主机名带 `#openbox-bootstrap=<编码后的 bootstrap>`、DoH 带 `openbox-node-post=true`，端口用协议默认（853/443）且 `https` 忽略规则 port；`fake-ip-filter` 在重写后插入 `DOMAIN/DOMAIN-SUFFIX,<域名>,real-ip` 并把本地主机名（ob-local-dns）排到 ghfast/代理域名之前（与 511 真机 hijack 顺序一致）；新增 `openbox-domain-upstreams` 列表与有可用域名上游时的 `openbox-upstream-dns: true`；mihomo `nameserver-policy` 既有站点集键命名差异属历史基线，不在本轮改动范围。
- `/api/openbox/dns/upstream-test`：请求/校验/响应全量对齐 511 实测（协议必填区分大小写、按协议默认端口、UDP/TCP 只收裸 IP、DoT 收 IP/域名/`tls://`、DoH 只收完整 `https://` URL 且内嵌端口优先、bootstrap 校验与用法、`wan` 特例）；临时 sing-box 为域名 DoT/DoH 自动补 `domain_resolver`（显式 bootstrap 用指定解析器），成功路径（Ali DoT/DoH、IP/域名、404、NXDOMAIN、拒绝连接、模板/错误文案）真机 .5/.6 结果一致；超时/拒绝类直连测试在探针超时后补短探测还原 511 文案（延迟比 511 先验探测长，字段一致）。
- 前端：`DnsModeCard`（共享 serviceStatus、listen53/fakeip-range 通知 key 与回滚、输入框刷新/样式）、`DnsUpstreamCard`（弹窗宽度、NumberStepper、toast 错误、DoH 校验/通知 key、协议切换端口规则）、`DnsDomainUpstreamCard`（511 徽标优先级/文案/弹窗宽度/NumberStepper/edit & delete 禁用与 loading/patch-with-result 待重启通知）、`DnsFilterCard`（async 回滚）、`DnsFilterPreviewDialog`（511 DialogWrapper toolbar/布局/分页）、`DnsFilterRecords`（TextInput 搜索）与 `DnsPage`（patchProfileWithResult）对齐 511 源码。
- 追加（2026-12-21 域名过滤解析器补齐 511）：按 462 明文 `engine/dns-filter.mjs` 重写解析/分组/分块/用户放行与匹配：单行 UTF-16 >4096 或识别行数 >250000 才拒绝；`!`/`#`/`[` 整行跳过；hosts 仅 `0.0.0.0`/`127.0.0.1`/`::` 后接空白分隔的域名（每个字段逐个校验，任一无效整行不支持），按 `domain`；支持 `||`/`|`、尾部 `^`/`|`、通配符 `*`→`domain_regex`、`/regex/`、`$important`、`$dnstype=A|AAAA`（含 `~` 取反）、`$denyallow=...`、`$dnsrewrite=0.0.0.0|::`；分组按 kind+extra 保序去重、`and([match,...extra])`、Count/entries、`chunkRules` 25000 条与大规则切段、用户 allowDomains 编成单条合并 match；matcher 支持 dnstype/denyallow/查询类型条件、通配符与正则。真机 `.5`(511) vs `.6`(main)：默认 anti-ad 两边 97477/0（main 原 97414/63），custom 与 anti-ad 的预览字段/count/unsupported 完全相等；编译 `.srs`（anti-ad 5 份及 custom 全部）两边 sha256 相同；mihomo `filter-<key>.json`（anti-ad 与 custom）字节级相同（sets 仅 `domain`/`domain_suffix` 排序去重，`domain_regex`/`query_type` 保持解析顺序，按 511 产物实测修正）。
- 追加（2026-12-21 查询记录 QType + upstream-test tools fetch 对齐）：① 查询记录：`dnsqlog.Classifier` 改为 `(domain, qtype)`，`onAnswer` 用配对查询记录的 `QType` 分类，`main.go` 接 `dnsfilter.Service.ClassifyQuery`，`$dnstype`（含 `~` 取反）规则按实际查询类型参与 `blocked/list` 与统计；单测覆盖 A/AAAA、未知 QType 跳过与 `Service.ClassifyQuery`。② `upstream-test` 按 462 明文 `api/dns-upstream-test.mjs` 重写：临时配置跑 `sing-box tools fetch -c`（15s 上限），stderr 用 462 `describeFetchFailure` 同口径映射 511 文案；DNS 成功但取测速地址失败回 `ok:true` + `warning:"解析成功,但取测速地址失败:..."` 且 `ms` 为完整耗时，直连失败回真实 `ms`（不再先等 8 秒探针）；`directTestUrl` 无效/IP 退回默认、`ipv6`→`prefer_ipv4`/`ipv4_only`、Linux `route.default_mark=0x2024`、DoT/DoH/bootstrap 解析器；代理侧经 `penetration.Service.QueryWithOptions` + `routedecide.Target.Port/Network` 按目标分流（udp/tcp + 端口），直连/站点集选直连写 `按目标分流,<server> 走直连(「owner」)`，走节点经 `upstreamOutbounds`（`gen.Build` + 内核实时 `/proxies` 选择）取连线节点出站与节点 DNS 解析器。真机 `.5`(511) vs `.6`(main)：直连 udp/tcp/tls/https 拒绝（约 90ms）、udp/tcp 静默超时（约 10.09s）、DoT 域名/bootstrap/`tls://`、DoH 正常与 `unexpected status: 404 Not Found` 的字段/文案/耗时一致；proxy `1.1.1.1`/`223.5.5.5`/`127.0.0.1` 直连 note 完全一致；把 `国外` 选到 `所有-手动` 后两边均 `via:"所有-手动 → 🇯🇵日本01|流媒体解锁|AI-hy2"`、`chain:["所有-手动","🇯🇵..."]`、`policy:"国外"`；udp fast 两边都约 5.09s + warning，warning 末尾为当前主机实际网络错误（.5 `dial tcp 1.2.3.4:80: i/o timeout`、.6 `EOF`，属双机网络环境差异）。
- 追加（2026-12-21 真机补测 QType 与二进制正文）：① 查询记录：真机配置 `qt2.txt`（`||example.com^$dnstype=A`、`||www.baidu.com^$dnstype=AAAA`）并实际 `nslookup` 查询：`.5`(511)与`.6`(main) 最新记录均 `A example.com → blocked/QtList`、`AAAA www.baidu.com → blocked/QtList`、`AAAA example.com → allowed`、`A www.baidu.com → allowed`；main `/records` 按配对记录的 `QType` 分类（带 `via:dnsmasq`、`source:127.0.0.1`），修复前 AAAA 条件规则会漏标。② 二进制/空正文：511 预览二进制返回 200 `ruleCount:0, unsupported:3, unsupportedExamples:["\ufffdPNG","\u001a","\u0000\u0000\u0000\rIHDRabc\u0000def"]`、空/注释 `unsupported:0`（不整份拒绝），`update:true` 应用返回 400 `Binary: 名单没有可用的 DNS 规则（不接受网页或空正文）` / `Empty: ...`，失败状态为 `{count:0,unsupported:0,updatedAt:0,error,failedAt,failedUrl}`（无 `url/path/hash`）。main 已改为按 WHATWG/JS `Buffer.toString('utf8')` 宽松解码、移除 `ErrBinary/ErrNoRules`、失败状态持久化并同形；真机 `.5/.6` 预览与 apply/status 字段一致（仅 U+FFFD 在 JSON 中一边是 `\ufffd` 转义字面、一边是字面字符，语义一致）。
- 未对齐/已知限制（本轮如实记录）：① 两机网络环境差异会让 `tools fetch` 解析成功后取测速地址失败的最后一条网络错误不同（`i/o timeout` vs `EOF`，字段结构、状态与耗时一致）；② 两机设备环境差异（节点/订阅快照、规则集 hash、secret 脱敏、选择器当前项）仍会让整份 mihomo.yaml 非 DNS 段有基线差异。
- 测试：core `go test ./...` 全通过；backend `go vet` + `go test ./internal/profile ./internal/singbox ./internal/dnstest ./internal/probe ./internal/dnsfilter ./internal/api/dnsfilter ./internal/api/configpreview` 通过（`internal/mihomo` 除 Windows 本机权限/路径类既有环境失败外通过）；真机 `.5`(511) vs `.6`(本轮构建) DNS preview、档案校验/规整、上游测试、mihomo 产物增量与自定义域名上游对照均按上文记录。
- 追加测试（2026-12-21）：`go test ./internal/dnsqlog ./internal/dnsfilter ./internal/api/dnsfilter ./internal/routedecide ./internal/penetration ./internal/dnstest ./internal/api/dns ./cmd/openbox-backend` 通过；新增 QType 分类、端口/网络路由推算、`tools fetch` 文案映射、代理分流/节点出站与实时选择项覆盖单测；追加二进制宽松 UTF-8 解码、空/二进制预览 200、应用 0 规则 400 文案与失败状态结构单测。

### 2026-12-17 内核基线钉死 v0.1.511
- 按维护者取舍：main 发布/CI 默认内核以 `v0.1.511` 为基线源码；批次 5 删除业务优先后当前补丁版本为 sing-box `1.14.4-openbox-69`、mihomo `v1.19.34-openbox.30`，不再自动取备份仓最新 `v0.1.*`。
- 唯一锁清单：`scripts/kernels/kernels.lock.json`（版本/资产/来源 URL/SHA256/顶层目录 + 官方上游源码登记）；`resolve-kernel-release.sh` 默认离线读锁；`check-upstream` 仍报告上游最新但 `kernel_ref`/资产指向锁定基线。详见 `backend/docs/KERNEL-LOCK.md`。
- 批次 0（已完成，2026-12-17）：固定 Release `mihomo_sing-box`（pre-release）已建；新增 `.github/workflows/kernel-sources.yml`，从锁读取并镜像官方 `sing-box v1.14.4` / `mihomo v1.19.34` 源码包，同名资产不覆盖；`scripts/kernels/{sing-box,mihomo}` 目录与 `*.patch/*.diff/*.series` LF 规则已加。工作流 run #2 成功，两官方包已上传固定 Release，从自有 Release 下载复算 SHA256 与锁一致（`0958ccd2…` / `e3284a44…`），可进入批次 1。
- 批次 1（已完成，2026-12-17）：`scripts/kernels/sing-box/` 迁入 184 个补丁集文件；`versions.sh`/`prepare-source.sh` 改从自有固定 Release 读取官方源码并保留 Go 1.25.5/标签固定；新增共享 `scripts/kernels/lib/compare-trees.py`、`compare-rules.txt`、`scripts/kernels/sing-box/verify-replay.sh` 与路径触发的 `.github/workflows/kernels-replay.yml`。本地实际重放对 511 基线 2383/2383 文件一致（缺失 0、多出 0、变更 0）；GitHub Actions `Kernel replay` 与 `Backend` CI 均成功。
- 批次 2（已完成，2026-12-17）：`scripts/kernels/mihomo/overlay/` 迁入 48 个新增非 `.orig` 文件；`patches/series` + `0001-openbox-main.patch` 覆盖 70 个被修改官方文件（含 `go.mod`/`go.sum`）；丢弃 6 个 `.orig`；新增 `scripts/kernels/mihomo/verify-replay.sh` 并扩展 `.github/workflows/kernels-replay.yml` 的 mihomo job/路径。本地重放与 511 `openbox.29` 主模块 1098/1098 文件一致（排除 `deps/**`、`.orig`，缺失/多出/变更 0）；GitHub Actions `Kernel replay`（mihomo + sing-box）与 `Backend` CI 均成功。
- 批次 3（已完成，2026-12-17）：`scripts/kernels/mihomo/deps/baselines.json` 记录官方 `v1.19.34 go.mod` 四个依赖版本与 sum；四个 deps 各有 overlay（1 个新增测试）+ 独立补丁（修改 6/1/1/2 个文件）+ series；`verify-replay.sh` 扩展为校验模块版本/sum、重放完整树；本地全树 1482/1482 文件一致（排除 6 个 `.orig`，缺失/多出/变更 0）；`kernels-replay.yml` mihomo job 加 Go 1.26.11 与模块缓存；GitHub Actions `Kernel replay`（mihomo + sing-box）与 `Backend` CI 均成功。
- 批次 4（已完成，2026-12-17）：锁升 schema 3，新增 `upstream_ref`/`patchset_sha256`；新增 `scripts/kernels/lib/patchset-hash.py` 并接入 resolver 与 Kernel replay CI 校验；`build-kernels.sh` 切到官方固定 Release 源包 + sing-box `prepare-source.sh` / mihomo `prepare-source.sh` 重放，本地 amd64 实编两个内核成功；`kernel-fingerprint.sh` 与缓存键计入补丁集哈希；BUILD-INFO（单内核 + 包根）增加 `upstream_ref`/`patchset_sha256`/官方 `upstream_repo`；`check-upstream` 两边都盯（作者 v0.1.518 + 官方 sing-box v1.14.9 / mihomo v1.19.35 仅提示）。新增确定性整树打包与 `publish-kernel-sources` 工作流，成功上传 sing-box `0fd481d1…9d1b` / mihomo `bd30b944…a176` 到固定 Release，`kernels[].url`/SHA 已切换，重放脚本本地复验通过；`Kernel replay`/`Backend` CI 成功。
- 原 `v0.1.516` 内核（openbox-70/.31）与 `.5` 不同，已造成 mihomo SAFE_PATHS/热配置路径行为差异；基于 511 的结论必须在 511 内核上重新跑矩阵确认。
- 批次 6（拆分与本地重放完成，待 publish/CI）：mihomo 主补丁拆为 8 个主题补丁，重放树与批次 5 整树 1479/1479 一致；版本升 `v1.19.34-openbox.32`，整树源码 SHA256 `ba731b0b…093b`，Linux 交叉编译通过。
- 批次 5（2026-12-18，内核层与真机抽样回归完成）：删除内核业务优选（例外 C 内核层），sing-box 与 mihomo 补丁集/overlay 中业务优选代码与挂钩清零，`ipTypeBusiness` 保留；C 全范围扫描确认 panel/backend/core 无活跃功能，仅留旧库字段丢弃/忽略测试与例外清单配置；生成器实测输出无相关字段。版本升至 `1.14.4-openbox-69` / `v1.19.34-openbox.30`，确定性整树源码 `1635d5cc…fb74` / `741480c5…f52d` 已由 `publish-kernel-sources` 上传固定 Release；本地 sing-box 受影响包测试与 mihomo Linux 交叉编译通过，`verify-replay.sh` 对照锁定资产 2380/2380、1479/1479 一致。

### 2026-12-17 订阅管理专项补齐（0064–0069）

- **公开分享输出对齐 511**（`0064`/`0066`）：Clash/sing-box 输出补齐 TLS/SNI/insecure/uTLS/REALITY/transport/ss 插件/hysteria2 端口跳跃/wireguard endpoint；`format`/UA 规则、base64 语义、响应头与 `.5` 实测一致（无 ETag / 304 / Subscription-Userinfo）。
- **解析与内核 vetting**（`0065`）：分享链接 `format=sharelink`、socks4/4a、HTTP 行按 unsupported-type、跳过 `//` 注释、VMess/Clash/Hysteria2 归一；新增 core `emitOutbounds` 与 backend `singbox.KernelRejectedNodes`，preview/save/refresh 按 `sing-box check` 过滤坏节点并写 skipped（与 `.5` 的 `unknown method` / wireguard key detail 一致）。
- **拉取失败明细与链式入口（2026-12-17 追加）**：按 `.5` 实测对齐 `curl: (7)/(28)`、DNS resolver 原文、HTTP 400/401/403/404/429/500/503、200 空内容（未知格式文案）；订阅仍拒绝 HTTP(S) 行，链式代理走独立 `ParseChainNode` 支持 HTTP(S)/住宅代理纯文本。
- **错误路径对齐**（`0067`–`0069`）：preview 空内容/未知格式/全 skipped 文案、非字符串可选字段容忍、URL 校验与坏 JSON 原文、`PUT /order` 非数组与未知 id、PATCH/refresh 404 `subscription not found`、DELETE 幂等。补丁在 `E:/Projects/0064`–`0069`。
- **切内核后刷新订阅修复（`0072`）**：`sub.NewClient` 每次拉取用独立连接（`DisableKeepAlives` + 禁用 HTTP/2 连接池；`httptrace` 证实切到 mihomo 后 Go 复用 sing-box 阶段遗留的 `GotConn Reused` 连接直到 15s 超时，同时刻设备 curl 正常；511 每次拉取使用独立连接、不跨内核复用，实测刷新期间无 curl 子进程、由 openbox-panel 自己建立连接）。`dnssync.AfterKernelStart` 接入 `system.WaitLocalDNSReady`，切换返回前等 `127.0.0.1:53` 真正应答，修复切换返回后 0.02s 内刷新被 `[::1]:53 connection refused` 拒绝。未改 `kernelswitch` 流程。真机 `.6` 双方向各 3 轮：切完立即真实 refresh 6/6 成功、preview 12/12 成功；`.5` 同方法立即 refresh 9/9 成功。
- **刷新订阅触发在线热更新修复（`0074`）**：对齐 462 `applyIfChanged → applyNow` 并在 511 下增量：`hotapply.DoHTTP` 保留 `?force=true` query（此前 Path 编码 `%3F` 导致 mihomo 404）；mihomo hot 配置改放到工作目录 `data/mihomo/mihomo.hot.yaml`（mihomo 路径校验拒绝 `etc/`）；订阅动作返回前同步 `hotSvc.RunNow`，`applied` 带 `changed`/`message`/最终 `pendingRestart`；前端按 511 dist 仅以 `pendingRestart.pending` 决定重启提示。真机 `.6` mihomo 刷新 3 轮与 sing-box 刷新 3 轮均 `applied.ok=true`、`pendingRestart=false`、PID/uptime 连续不重启；`.6` 已还原为 mihomo、`.5` sing-box、`.7` mihomo。
- **前端全部刷新失败提示对齐 511（`0073`）**：511 dist 的 `openboxSubscriptions-NyFFTggt.js` `I` 对每条失败弹 `subscriptionRefreshFailed`（`alert-error`，`「订阅名」错误`）并计数；`changed || 失败数===0` 才走汇总，失败且节点无变化时不弹「节点没有变化」。main `panel/src/store/openboxSubscriptions.ts` 已按此移植；`vue-tsc`、`npm run build` 通过。
- **真机与恢复**：`.6` 部署最新 panel/core 后构造订阅 sing-box 与 Clash 14/14 节点结构 diff=0，真实 17 节点分享与 `.5` 对齐；`.5` sing-box、`.6` sing-box、`.7` mihomo 恢复基线内核，profile 值符合基线，`/tmp` 无本轮残留。0051 拉取失败状态码复验 400；代理线路吞吐/并发补测（`.5/.6/.7` 8/16/32/64 全部成功）见 `E:\Projects\perf-audit-phase2`。
- **独立复核**：隔离新会话按 `perf-audit-phase1/INDEPENDENT-REVIEW-REQUEST.md` 抽查 27/133，27 通过/0 失败；全表 133 行一致；`/api/openbox` 为前缀挂载点，无已证实漏项；局限（扫描上下文 160 字符、indices 0 基未标注）已记录。

### 2026-12-14 订阅分享与部署路径复核

- **订阅分享已对齐 511**：原文优先、UA/format 分流、Clash/sing-box/链接引用重写、多订阅合并、URL 0 节点保存与 502 文案均已实现；已测矩阵与 `.5` 字节级一致。
  - 提交：`4dbe86a0`（实现）、`b4588faf`（404/空内容保存 0 节点测试）；Backend CI success。
  - 关键差异：UA 为 `/clash/i` 或 `/mihomo/i`；`format` 优先；本地 content 走原文，URL 订阅走节点快照；混合多源重建 sing-box JSON。
  - 补丁快照：`E:\Projects\openbox-subshare-original-content.patch`（代码已在 origin/main）。
- **以下曾列为 A~G 之外待对齐项，但已在 2026-12-15 的 `2351ab19` / `879e7f6f` / `a30083f9` 完成并对齐 511（见 `docs/ALIGNMENT.md` 第 6 节）**：
  - mihomo：1/2/8 秒晚崩不回收、无 auto_redirect 降级，已按 511 对齐；
  - sing-box：3 秒不回滚、8 秒 6s/6s 晚崩与降级，已按 511 对齐；
  - 熔断：511 约 180 秒熔断（停内核、恢复直连、关自启），已由 `internal/kernelwatchdog` 对齐；
  - DNS：mihomo 全局 `127.0.0.1#7853`、sing-box `plan=domains`，两机按内核一致，不是差异。
- 旧记录中“待对齐”的结论已过期；当前代码没有这几项已知行为缺口，A~G 未被恢复。

### 2026-12-14 推送状态

- `origin/main` = `8a280f0e`；工作区干净，本地与远端一致。
- 订阅分享实现与测试已推送：`4dbe86a0`、`b4588faf`；对应 Backend CI success。
- 状态文档已推送：`31357c92`、`8a280f0e`。
- 上述部署路径/熔断已在 2026-12-15 对齐并验证；目前只剩未验证分支与发布后复测项：TIME_WAIT 待新版本发布后复测，熔断细分窗口、看门狗其余分支、瞬时错误/tun 重试、mihomo 启动期 TUN 失败真机触发点、版本 `<8`/仅 nodePorts 降级等，详见 `docs/ALIGNMENT.md` 第 6 节“已知未验证”。

### R-18 返回体补齐（2026-12-13）

按 462 的 97 条方法路由和 31 条带参数路由逐条核对，main 均已挂载/读取；`.5` 与 `.6` 同路径 55 条 GET 做了键结构比对，已补齐这些返回体：

- `traffic/usage`：`dayBytes`、`oldBytes`、`oldDays`、`hourBytes`、`hourDays`、`collapseKeepHosts`，长尾保留数改回 300（462/511）。
- `kernel/version`：`mihomoInstalled`；`terminal-test/capability.lan.up`；`service/status` 的 `conflictAutoStopped`、`osRelease`，`panel` 收回 511 的 `{running,raw}`。
- `update/status`：`mihomoVersion` 与空闲进度的 `pid/attempts/item/source/sourceLabel/speedBps`。
- `backup`：`subscriptionShares` 的导出/导入（导入仍按 462 过滤 id/token/name）。
- `dns-filter/summary`：`elapsed`、`timed`；`failover/status`：`lastError`、`probes.critical/running`；`groups`：`bandwidth`。
- `profile/defaults` 收紧为 462/511 的 `{fallbackDefault,dns.split,routing.fallbackDefault}`，并补回两条默认 DNS 重写；`defaults/routing` 改回随包种子整份。
- `rulesets/*`、`policies/entries` 的 400/404/503 错误体改为 `{"message":...}`（与 511 实测一致；`dns-filter/preview` 仍是 `{"error":...}`，未动）。

`/api/openbox/diagnostics` 已重写为 511 的 `versions/system/kernel/settings/subscriptions/measurements/lastDeploy/logs` 结构，settings/subscriptions/measurements/versions 由 main 注入；旧 `Collect` 保留给内部测试。2026-12-13 在 `.6` 用 `/tmp` 副本 + 3037 端口隔离起新后端实测通过（未替换 `/opt/open-box`）。

## 怎么用

1. 对账:`git fetch` 后 `git log --oneline origin/main -- backend`,和下面的「待办」对照;已做完的先改文档,不要重复实现。
2. 做「待办」里的第一项;完成 = 实现 + 测试通过 + 更新本文件 + 提交(`backend: <做了什么>`)+ 推送后 Backend 工作流全绿(见「CI 门禁」)。**文档更新与代码放同一个提交。**
3. 需真机的项:代码和单元测试做完后记入「需真机验证」,验完删掉。真机一律用**隔离安装根 + 独立端口 + 独立服务名**(`/tmp/<名字>/root`),不碰 `/opt/open-box`。
4. 接口分组名对应 `docs/ENDPOINTS.md` 里的二级标题。

## 当前状态(2026-12-10)

- 模块:M0 骨架、M1 配置流水线、M2 DNS 与过滤、M3 观测、M4 自动化、M5 系统运维、M6 打包与发布,代码与单元测试均已完成;
  双内核(sing-box / Mihomo)装配、预检、切换与回滚已完成;`update` 的下载 → 校验 → 解包 → 提交 → 重启已在隔离安装根上真跑通。
- 与上游:`catch-up-upstream` 当前是 v0.1.511,main 已按 511 对齐,**非例外差集为 0**(2026-12-11 复核):
  缺 64 键 = 例外 C 49 + D 14 + G 1;多 97 键全属例外 E;值差异 2 属例外 B 白名单;引用差 69 全在例外 A/B/C/D/G 内。
  三语各 2546 键,`verify-i18n.py --upstream` 退出码 0。口径见 `docs/ALIGNMENT.md` 第 2 节。
- 面板 / 后端接口:面板调用的接口后端全部有路由(102 条 `/api/openbox/...` 调用逐条核对,未注册 0),`docs/ENDPOINTS.md` 无「缺口」条目。
- 解锁判定:12 项里 10 项与 511 在 TW/JP/HK/KR/SG/MY 逐项一致(含 region);`gemini` 与 `max` 两项是 511 自身不稳
  (前者全域 failed、后者同地区换节点就翻转),main 按真实响应判定,不照抄其错误结果。详见下方待办 1 的解锁段。
- 工作流:`origin/main` 上 `backend.yml` 与 `release-backend.yml` 都在(同步脚本删过它们多次,开工先确认)。

### QUIC 对齐（2026-12-12，已关闭）

- **v0.1.462 证据**：`$OPENBOX_REF_462/engine/routing.mjs:195-223`（`QUIC_MATCH={udp,443}`、`canQuic` 跳过自带 port/port_range/network 的规则、`noDomain` 守卫、flip 开关、兜底 `:343`）；`$OPENBOX_REF_462/engine/config.mjs:180-181`（`rejectQuicFor = profile.rejectQuic === true ? isProxyOutbound : null`）；`$OPENBOX_REF_462/engine/dns.mjs:136-138`（IPv6 分层）。
- **v0.1.511 实测**：
  - 设备状态：mihomo/sing-box 规则比对时，`.5`(192.168.2.5) 与 `.6`(192.168.2.6) 都是 `ipv6=false`、`rejectQuic` 开/关各一次、自定义分流关闭；自定义端口/v6 对照时两台都是 `ipv6=true`、`ipv6Proxy=ipv4`。
  - mihomo `rejectQuic=true`：`.5`/`.6` 各 **81 条** QUIC 拒绝，逐条相同；`false`：各 **0 条**。
  - sing-box `rejectQuic=true`：`.5`/`.6` 各 **18 条** logical reject，逐条相同；`false`：各 **0 条**。
  - 853：两端开/关均 **0 条**；v0.1.462 也只处理 UDP/443 → **上游既有行为，不是未对齐**，列入最终差异清单。
  - 真实 QUIC（quic-go HTTP/3，虚拟终端）：`.5` mihomo 开=`timeout`、关=`200`；`.6` mihomo 开=`timeout`、关=`200`；`.6` sing-box 开=`timeout`、关=`204`。
- **DNS 泄露**：`.5`/`.6` 同查 `www.google.com TXT`，均为 `rule-set:geosite-google → tcp://1.1.1.1:53 → viaProxy:true → 国外/所有-手动/美国05`（NOERROR）。
  直连域名同查 `q9z2.baidu.com TXT`（内核 DNS `:7853`），`.5`/`.6` 均为 `rule-set:geosite-cn → udp://223.5.5.5:53`（NXDOMAIN）；trace 没有 `viaProxy` 字段（只有 true 才写），即不经代理，与 511 一致。
- **比对**：QUIC 规则、真实握手、DNS 泄露三项一致；v0.1.462 与 v0.1.511 在 QUIC 上无差异；853 为两者共同缺口。
- **CI**：`28109f6c` 的 Backend `Test`、`Build (amd64)`、`Build (arm64)` 均 **success**；`7b859238` 没有独立 run（同一次 push 只跑 head），它已包含在 `28109f6c` 里，由后者覆盖。
- **设备状态交接**：旁路由收尾还原为 `ipv6=false`；`.5` 现在 `ipv6=false`、mode `node`、`rejectQuic=true`、mihomo。临时 QUIC 客户端在 `/tmp/quicprobe`，netns `qtest` 已拆除。
- **2026-12-13 交接**：R-20 连续切内核/部署后，`.6` 整机 L2 掉线（`.5`/`.7` ping 100%，`.5` 邻居表 `192.168.2.6 FAILED`）；由用户处理路由器。
- **2026-12-13 01:06 恢复后状态**：`.6` SSH/3036 已恢复（200），`/opt/open-box` 存在，但 `/etc/router-kernel` 不存在、`sing-box` 在跑初始配置、API 返回 `PASSWORD_SETUP_REQUIRED`；旧 profile/DB 未恢复，属于**初始安装态**，不是做过 16 格验收的那份。未擅自写 `.6`。

### 恢复出厂目录（2026-12-12，已用 `.5` 实测对齐）

- v0.1.462 明文 `panel/server/api/reset.mjs:41-86` + `panel/server/index.mjs:371` 的 `wipeAll`：清整张 KV、按随包默认播种、停内核，**不删任何目录**。
- v0.1.511 在 `.5` 上的实测（先 `tar` 备份 `data`+`etc`，在各目录放 `__fr_probe__` 哨兵，再 `POST /api/openbox/factory-reset`，随后从 tar 原样还原）：
  ```
  {"kernelStopped":true,"ok":true,"profileSeeded":true,"seeded":81}
  rulesets files=3        sentinel-kept
  geo-cache files=27      sentinel-kept
  dns-filter files=0      sentinel-gone
  content-filter files=0  sentinel-gone
  RESTORE: http=200, router-kernel=mihomo, openbox-panel+mihomo 3 进程
  ```
- 结论：511 与 462 在 `rulesets`、`geo-cache` 上一致（都保留）；511 额外清空 `dns-filter`、`content-filter` 两个目录里的文件。main 已按 511 改为 `ClearDirs("过滤名单和内容过滤文本", data/dns-filter, data/content-filter)`，**不再清 `rulesets`，也不清 `geo-cache`**；`TestAppFactoryReset` 同步断言 `rulesets/geo-cache` 文件保留、`dns-filter/content-filter` 文件删除且目录本身保留。
- 依据：`.5` 实测输出（上框）+ `ref-v0.1.462/...` 行号；`.5` 已从 `/tmp/fr-bak.tar` 还原，`http://127.0.0.1:3036/` 200、内核 `mihomo`。

### 面板服务（2026-12-12）

- `.5`：`/etc/init.d/openbox-panel enabled` 退出码 0，进程 `openbox-panel serve` 在跑；`http://127.0.0.1:3036/` 返回 200，浏览器打开标题 `Open-Box`，跳转 `#/login` 显示“密码登录”。

### 节点级评分历史（2026-12-12，已对齐 511）

- v0.1.462 没有这个功能：全文件无 `scores/history` / `node_quality_score_history`，只有 `GET /api/openbox/node-quality`（`panel/server/index.mjs:270`，byte `795166`），节点图表是 `probeSeries` 的原始延迟，不是 10 条评分历史。
- v0.1.511 实测（`.5`）：
  - `GET /api/openbox/node-quality/scores/history?tag=…` 默认 10 条，`limit=100` 最多返回 **60** 条；`limit=0/-1/abc` 都回落 10；`condition` 参数不生效。
  - 未知 tag / 空 tag：**200**，`{"at":…,"history":[],"tag":"…"}`。
  - 单条字段 `at/score/failed/provisional`；失败点 `score:null, failed:true`；按 `at` 升序。
  - `openbox.sqlite` 的 `node_quality_score_history`：`node` 6217 行、`subscription` 120 行；每个 `(scope,id,condition)` 最多 **60** 行（node 每个 id 两个 condition，共 120），说明表保留 60 条/条件，接口只取最近 N 条。
- main 实现：`backend/internal/nodequality` 新增 `NodeHist`（按 tag+condition 保留 60 条）、失败点 `Score *int`；`GET /api/openbox/node-quality/scores/history` 默认 10、上限 60、未知 tag 200 空数组。`backend/internal/api/nodequality` 与 `scorehistory_test.go` 覆盖。
- `.6` 真机验收（新 panel/core）：`tag=__nope__` 返回 200 空数组；`tag=🇭🇰香港hkt2-原生` 返回 `history` 两条 `score:null, failed:true`，字段与 511 同形；`limit=100` 仍按 60 上限夹取。
- 依据：`.5` 的接口输出 + `openbox.sqlite` 行数/条件分布（见本轮记录）。

### dns-sub-* tag（2026-12-12，已对齐 511）

- `.5` 的 `config/preview` 黑盒对照（同一订阅，仅改 `nodeDns`）：

  | nodeDns | 511 tag |
  |---|---|
  | `udp://223.5.5.5` | `dns-sub-f7be06d94398` |
  | `udp://119.29.29.29` | `dns-sub-6779da8faf85` |
  | `udp://8.8.8.8` | `dns-sub-0d27ff5f35e9` |
  | `udp://1.1.1.1` | `dns-sub-31969c13df1f` |
  | `udp://223.5.5.5:53` | `dns-sub-f7be06d94398`（显式默认端口等同默认） |
  | `https://dns.alidns.com/dns-query` + bootstrap `223.5.5.5` | `dns-sub-3ea8128e390e` |

- 反推结果：`sha256("协议|主机|端口|路径|bootstrap")[:12]`；默认端口写 **0**（53/853/443 都归一为 0），DoH 默认路径 `/dns-query` 写空。与 462 的 `Cf/d0/Lf`（订阅 id 清洗）不是同一套；511 以 nodeDns 为准，两个订阅 DNS 相同会复用同一个 tag（`.5` 加第二个同 DNS 订阅实测仍是 `f7be06d94398`）。
- main 已改 `core/internal/config/nodedns.go` 的 `nodeDNSTag`；`core/testdata/config_golden.json`、`configparts_golden.json` 按新 tag 重生，新增 `TestNodeDNSTagMatches511` 锁住 5 个实测值。
- 注意：tag 变化会让已有配置的 `dns-sub-*` 文本变化，这是对齐 511 的预期结果。

## 待办(按顺序做)

1. **对齐 v0.1.511:已完成,差集只剩例外 A~G**(2026-12-10 比对结论:462 与 511 **不一致**,main 对齐 511;462 的 Node 明文只作理解参考。节点标签 25 键已于 2026-12-10 晚随代码补齐)。
   依据:462 2230 键、500 2420 键、511 2515 键;462 独有 `bandwidthManualTest` / `obUpdateChannel*`;`uptimeUnderMinute` 在 462 与 500 都有、511 删除;500→511 新增 96 键、改写 10 条长文案(评分公式、订阅登录提示等)。
   已对齐:6 条评分公式长文案(1.5×→2×、每周期补测 2 次、最新成功记录)、`unitMinute` / `unitSecond`、4 个 `quality*` 键(上游亦未引用)、删除 `uptimeUnderMinute`(511 已删)。
   已对齐(2026-12-10 晚):22 个 `subscriptionProgress*` + `subscriptionPreviewRetry`。后端在 `POST /subscriptions`、`/preview`、`/login`、`PATCH /{id}` 上按 `Accept: application/x-ndjson` 逐行回 `{progress}` / `{result}` / `{error}`,阶段 `login → fetching → parsing → vetting → saving → applying`;前端 `requestNdjson` 在 content-type 不是 ndjson 时回落 `json()`,老后端照样能用。
   **评分扣分阶梯已改代码**(2026-12-10 晚):`bwDrop` 由 6·(1.5ⁿ−1)(3 / 7.5 / 14.25 / 24.375 / 30)改为
   6·(2ⁿ−1)(6 / 18 / 30 封顶),与 511 文案「刚失败 1 次扣 6 分、等效 2 次扣 18 分」一致;底数走 `bwFailStep`、
   首项走 `bwDropUnit` 两个常量,`TestBwDropFormula` / `TestBwDropScalesWithWeight` 已同步。511 文案没再给封顶值,
   沿用原封顶 30(= 30% 权重下该维度能贡献的上限),所以第 3 次失败起就扣到顶。
   已对齐(2026-12-10 晚,节点标签 25 键 + 6 个 `nodeScoreRefresh*` 死键):
   - 浮层改成上游 v0.1.511 的六页签:延时 / 带宽 / 评分 / 解锁 / 节点 / 风险。**页签标签**用 `nodeTipTab*` 六个键,
     **标题栏**用 `nodeTipLatency` / `nodeTipBandwidth` / `nodeTipScore` / `nodeTipUnlock` / `nodeInfo` / `nodeRiskAssessment`(与上游同一分工)。
   - 评分页签:`LatencyTag` 的评分段改成按钮,点击走上游的六条 Toast(`nodeScoreRefreshStarted` → 重测延迟 →
     `nodeScoreRefreshUnavailable` / 排队带宽后 `nodeScoreRefreshQueued` / `nodeScoreRefreshDone`,出错 `nodeScoreRefreshFailed`),
     最后强刷一次评分表(`loadNodeScores(true)`)。浮层里的评分页签显示当前分 + `nodeTipScoreUnit`。
     **与上游的差别**:上游那一页是 10 条评分历史(`GET /node-quality/scores/history?tag=`),main 只保留订阅级评分历史,
     没有节点级评分历史,所以这一页只显示当前分;等节点级评分历史落库后再补。
   - 解锁页签:`NodeUnlockPanel.vue` 两张表(流媒体 tiktok / primevideo / disneyplus / netflix / max / 4gtv,AI chatgpt / claude /
     gemini / copilot / grok / dola),状态映射与上游逐条一致(`yes` + netflix 或 detail=full →「全部剧集」,`originals` /
     `restricted`(detail=rate_limit)/ `banned`(detail=vpn)/ `no` / `failed`(detail=timeout));全部失败时保留上一次结果并提示
     `nodeUnlockAllFailed`。
   - 后端新增 `backend/internal/nodeunlock`:`POST /api/openbox/node-info/{tag}/unlock`(body `{refresh}`,55 秒预算,
     30 分钟缓存、15 秒内重复刷新仍按缓存),经节点起临时 sing-box 一次并行探完,`probe.Result` 新增 `Status`/`Location` 字段供判定。
     **判定是自己写的**:上游后端闭源,`source` 写的 `MediaUnlockTest` 那个同名开源项目没有 LICENSE,不能 import 也不能拷逻辑。
     探测表与判定口径按 2026-12-10 真机对账(上游 511 @192.168.2.5 与 main @192.168.2.6,**同一节点、出口 IP 相同**)重写:
     探的不是各家首页,而是上游实际用的端点——`tiktok.com/explore`、`primevideo.com`、`disneyplus.com`、
     netflix 三个固定标题页(`81280792` / `70143836` / `80018499`)、`max.com`、4gtv 的 `api2.4gtv.tv//Vod/GetVodUrl3`(**只认 POST**)、
     `chatgpt|claude|grok` 的 `/cdn-cgi/trace`、`gemini.google.com/?hl=en`、`copilot.microsoft.com/c/api/user`、`dola.com/chat/`。
     判定要点:2xx → yes;301/302 到**同站带地区段**的路径(netflix 的 `/tw-en/title/…`)→ yes 且取地区;
     302 到 `google.com/sorry`(gemini 的异常流量验证页)→ failed;
     401/403 → banned;404/405 → no;429 → restricted;没响应 → failed。
     `region` 从服务自报的字段取:trace 的 `loc=`、copilot 的 `regionCode`、netflix 跳转里的 `/tw-en/`(上游同源);
     服务没报的,用同一次检测的出口地区补(上游 7 个地区都是这么显示的:有结论的项都带地区,唯独 4gtv 不带)。
     探测统一带浏览器 UA:primevideo / netflix 对非浏览器 UA 直接断连(实测 EOF,Go 默认 UA 与 curl 都试过)。
     **按上游逐家补齐(2026-12-11,三台真机 + 2.5 的 API 直接对账)**:原来那 5 项不一致的全部落地了,
     做法都是先摸清上游到底问哪个接口,再照那个接口自己实现(仍然没有拷 MediaUnlockTest 的代码):
     - `disneyplus`:首页在哪个地区都 200 且内容一致(TW 与 JP 的 HTML 只差一个脚本 hash 的 124 字节),
       分不出来。改成走迪士尼自己的授权接口三步串行:设备注册(`/devices`,201 + assertion)→ 换令牌
       (`/token`,token-exchange + `subject_token_type=urn:bamtech:params:oauth:token-type:device`)→
       `refreshToken` 查询(`graph/v1/device/graphql`)。令牌端点回 400 `forbidden-location` 就是**该地区不能用**;
       否则看 GraphQL 里的 `inSupportedLocation` / `countryCode`。客户端密钥用 disneyplus.com 页面里公开的
       `clientApiKey`。响应 5KB / 13KB,截断长度单独放到 16KB(refresh_token 与 countryCode 都在后半段)。
     - `max`:max.com 整站 301 到 hbomax.com(品牌合并),那条跳转把地区差异盖住了;改探 `hbomax.com` 本身:
       2xx → yes,401/403 → banned(实测 SG 是 banned),连不上 → failed。
     - `4gtv`:接口在哪个地区都回 `202 + {"Success":false,"ErrMessage":"失敗"}`(TW/KR/JP 响应逐字相同),
       状态码和正文都分不出地区。上游只有 TW 判 yes,所以按同一次检测的出口地区判:TW → yes,其余 → no;
       拿不到地区(所有 trace 都失败)时退回「接口可达即 yes」。
     - `primevideo` / `claude` / `gemini` 那几项经复测是上游自己抖动(同一节点连查三次,结论会变),
       不是判定口径不同,保持原样。
     **2026-12-11 第二轮对账(用上游 511 @2.5 与 main @2.6 逐节点比,只取上游能给出结论的节点)**:
     又发现三处「只看状态码就判 yes」的漏判,都已按上游口径补上:
     - `tiktok`:不提供的地区(HK)把 `/explore` **302 到 `/hk/about`**,原来按「3xx=通」判了 yes;
       现在跳到 `/about` 判 **no**(其余同站跳转仍算 yes)。
     - `claude`:HK 首页 302 到 `claude.com/app-unavailable-in-region`,但该出口的 trace 仍是 200/`loc=HK`,
       所以只看 trace 会误判 yes;现在按地区名单判 **no**(HK/MO/CN)。
     - `chatgpt`:同上,OpenAI 不向 HK 提供服务,按地区名单判 **banned**(HK/MO/CN)。
     - `grok`:TW/HK 之外,**SG 也判 banned**(这些地区首页回 403 + Cloudflare 挑战页);KR/JP/MY/US 判 yes。
     **这一轮之后的差异**只剩两项,且两项都是上游 511 自己不稳,不是口径不同:
     `gemini`(511 在 US/JP/HK/TW/KR/SG **全部** failed,MY 甚至报 `no/CN`,我们按实际页面判 yes);
     `max`(511 同一地区不同节点会翻转:SG01/SG02 banned、SG03 yes;TW 一会 yes 一会 failed)。
     其余 10 项在 HK/TW/JP/KR/SG/MY 上逐项一致(含 region),HK 已从 8/12 提到 11/12。
   没有待补键:`verify-i18n.py --upstream` 退出码 0,三语各 2546 键(2026-12-10 按 B 类把 `chainProxyEmptyHintSuffix` 保留回来,只删引用;2026-12-14 删除不再使用的 main 自有键 `dnsFakeIpFilterModeNeedConvert` / `dnsFakeIpFilterModeNeedBack`)。
   原剩的 **`customDnsAdd`(添加自定义 DNS / 备用 DNS)归入例外 G:整体不做**(2026-12-10 维护者定)。三语不补、
   面板不做「添加 DNS」按钮、不支持同一处再加备用 DNS(上游存为 `fallbacks`,上限 4 条)、DNS 后端保持单条;
   闸门按前缀表把它从「缺失」里剔除,`panel/scripts/i18n-pending.txt` 为空。上游以后新增同类的备用 DNS 键也不补。
   原因与「以后要做」的前置(两内核分别实测、sing-box 的 `domain_resolver` 只能挂一台)见 `docs/ALIGNMENT.md` 第 3 节 G。
   引用补齐(2026-12-10 晚,按 511 dist 的 `$t("键")` 字面量对账,非例外项清零):
   `subscriptionPreviewLoading`(预览区第一帧文案,有进度后换阶段文案)、`unitSecond`(`formatUptime` 改成上游的三档:
   按天 / 小时 / 分钟,不足一小时带秒,如 `3m20s`,不再是 `3m`)。
   **4 个旧写法键已按 511 对齐(2026-12-10 晚,查清上游 dist 后改代码;键仍保留在三语里,只删引用)**:
   原以为「上游用 `qualityExpand` / `qualityCollapse` 换名」,实际是上游把这些交互改了,不是换键。
   - `qualityShowAllNodes` / `qualityShowFirstNodes`:上游 511 的 `NodeQualityCard` 没有任何分页(`.slice` 只用于分数历史),
     展开一个订阅就把该组节点全画出来;main 原有的「默认只画前 10 个 + 显示全部」是 391~500 时代的写法,已删掉这段分页。
   - `qualityBandwidthUnmeasured`:上游只用 `qualityBandwidthUnmeasuredTip`(tip 里),行内短标签对「没测过带宽」也写
     `qualityProvisional`(暂估),与「暂估」同一档;main 已改成同一档,原键保留不引用。
   - `trafficHourSelected`:上游 511 选中某小时后**图例整行 `invisible`**(`hover ? true : selected>=0 ? false : total>0`),
     数值只跟「悬停 > 峰值」;main 原来写「已选」那行字并让数值跟选中,已按上游改。小时选中本身上游也有,不是 main 独有。
   复核:`cmp-upstream-refs.py` 的「main 引用、上游没引用」从 6 降到 2(`manageHiddenGroup` / `customIcon` 两个 `v-if` 动态键误报),
   这 4 个键落到「两侧都没引用」。
   **2026-12-10 晚复核更正**(维护者独立核对 511 dist 后指出,数字以此为准):键集差 **64** = C 49 + D 14 + G 1,
   A 类(activation / comingSoon / tutorial)的键 main 都保留着,**不算缺**;main 多出 **97** 全属 E(`dnsFakeIpFilter*` / `nodePort*`)。
   引用差 **69** = A 19 + B 3 + C 32 + D 14 + G 1,**非例外 0**;B 的 3 个是 `marketName`、`subscriptionEmptyHintSuffix`、
   `chainProxyEmptyHintSuffix`。值差异 **2**(`chainProxyEmptyHint`、`subscriptionEmptyHint`),不是「零差异」,
   其余共用键逐字一致。`cmp-upstream-refs.py` 已改成按 A~G 打标签并单独打印「非例外 N 个」:上一版把 D 标成 `[例外C]`、
   A 类完全不标,人工照抄标签才把 A 算进缺键、把 C 数成 46、漏掉 D。
   **订阅空状态留在例外 B**(2026-12-10 定,不改回上游):与链式代理、概览顶栏同属「不显示安格超市」一条政策;
   改回要恢复 `MarketLink.vue`、`constant/market.ts` 与两页引用,并把第三方商店链接塞回空状态、句子变长;
   留着只需文档一条 + 白名单一项,且随时可逆。

2. **已核对并处理的上游差异**(2026-12-13 复核):
   - 509 的 `reject 198.18.0.0/16 + 2001:2:0:8000::/49`、ghfast 三域名直连和 `domain_resolver: dns-sub-<hash>` 已按 511 纳入；R-20 离线 16 组与 `.5` 16 格一致。
   - `GET /client/v1/{rid}/regions` 已补 511 的 `server` 六字段、`background.transparent/blur` 和每组自动 LAN 网段规则。
   - 默认档案已种两条 `dns.rewrite`。
   - 面板启动 60 秒后补跑一次 egress 探测已接上。

## 需真机验证

无。原列表已在 2026-12-14 全部验完(见下)。

### 2026-12-14 真机核对

在 `.6` 上按面板接口核对,未改 nft / ip rule / dnsmasq / 网络 / SSH:

- **路由页两列根因:已验证。** sing-box `config.json` 有 `ip_is_private:true` 与 `AND,((NETWORK,udp),(DST-PORT,123))`;面板切到 mihomo 返回 `{ok:true,code:0}`,产物有 38 处 `no-resolve`、`GEOIP,lan,DIRECT,no-resolve`、`AND,((NETWORK,udp),(DST-PORT,123)),DIRECT`;再切回 sing-box 同样 `{ok:true,code:0}`。
- **全新安装默认档案:已验证。** `/api/openbox/defaults/routing` 返回 12 个站点集、兜底 `direct/其他`;`/api/openbox/groups` 为「所有-自动」「所有-手动」+ 内置直连/拒绝;当前档案 `dns.split=true`、`dns.fakeIpForProxy=true`。
- **kernelwatch 故障判定:已验证。** 在 `.6` 备份并临时替换 `/opt/open-box/bin/mihomo` 为「预检命令通过、真正启动必 FATAL」的脚本,触发面板切 mihomo:日志出现 `FATAL start service: ... auto-redirect: setup nftables: exit status 1`,接口返回 `{ok:false,code:1,stderr:"目标内核没有在运行: inactive"}`,sing-box 自动恢复运行(`service/status.core.running=true`)。随后恢复真二进制(sha256 `10e3187f...`)并切回 sing-box,`{ok:true,code:0}`。
- **出站撞名:已按 511 真机校准。** `.5` 新建站点集取节点名 → 200 落库；取节点组名「所有-自动」→ 400 `routing.policies[].name ... collides with a node group / built-in outbound name`；链式代理取节点名 → 400「已被节点、节点组或站点集占用」。main 现在按同一分类：站点集撞节点名放行，撞节点组/内置/兜底/链式拒绝；链式撞节点/组/站点集拒绝。
- **kernelwatch 晚崩:已注入但未通过。** `.6` 用「预检通过、启动 8 秒后 FATAL」的假 mihomo：切换接口先回 `ok:true`，之后连续 FATAL，最终 `core.running=false`，没有自动回滚；已恢复真二进制并切回 sing-box。
- **FlipSyncer 真机翻面:已验证。** 在 `.6` 把 AI 站点集从「所有-手动」改为「直连」,3 秒轮询后日志 `热切换开关已按内核当前的节点选择重写 files=1`;还原为「所有-手动」后再次写 1 个文件。
- **Docker 运行时:无法验收。** `.5` / `.6` / `.7` 与开发机均没有 `docker` 命令。

## 已知限制

- Windows 上有几个既有测试包不过(与改动无关,Linux / CI 不触发):`internal/store`(rename 覆盖被占用文件)、`internal/system`(脚本路径分隔符)、`internal/nsprobe`、`internal/clientapp`、`internal/mihomo` 的路径与权限位断言(2026-11-25 记录)。
- 本机 `bin/` 下的测试二进制在 Windows 上可能报 `Access is denied`(执行策略),CI 上正常。涉及 sing-box 的测试**不要只看 SKIP**,先用本机的 sing-box 实跑。
- mihomo 的日志不含单次 DNS 解析行,所以 `terminal-test` 的 `kernelDns` 在 mihomo 下取不到,是内核能力差异,与上游一致。
- 预检里 sing-box 一侧的 `firewall` 回 `notApplicable`(main 的 sing-box 配置不生成入口 nft)。
- 站点集翻面只覆盖 sing-box、`detectedNodeDns` 只读订阅原文的 `dns` 段:见 `backend/README.md`「已知限制」。
- 订阅分享：main 公开 `/sub/<token>` 的 format/UA 分流、Clash/sing-box/链接输出、节点改名与并排格式已按 511 对齐（含默认 TLS insecure/SNI、transport、wireguard endpoint、hysteria2 跳跃）；仍不重建原订阅的 proxy-groups/规则引用（与 511 分享输出同为节点快照口径）。
- kernelwatch：启动即 FATAL 与回滚已在 `.6` 真机注入；8 秒晚崩在切换路径注入时，切换先返回成功、随后 FATAL 连续重启并停在 inactive，未观察到自动回滚；6s / 45s 晚崩分支仍只有单测覆盖。
- Docker(`container`)的文件（`docker/*`、`docker/bin/*`）已与 511 逐字节对齐；本机与 `.5` / `.6` / `.7` 都没有 Docker，容器运行时无法验收。
- 设备上 `PUT /profile` 是**补丁合并**,只带要改的键;带整份档案会写出重复键导致后写覆盖前写。
- 路由器上没有 `nohup` / `pkill`,后台起进程用 `setsid`;交叉编译前先确认目标架构(amd64 / arm64)。
- 面板整页白屏的教训:上游 `panel/dist` 入口文件只有 `.gz` 预压缩版,后端 `serveFile` 必须保留 gzip 回退(`internal/server/static.go`,带 `Content-Encoding` 与 `Vary`)。

## CI 门禁(每次开工、续跑先读;优先级高于一切待办)

Backend 工作流(`.github/workflows/backend.yml`)是 main 上唯一的自动验收:在 `backend/` 或该文件有改动的推送上跑,任务是 `Test`(行尾门禁、gofmt、go vet、go test -race)和 `Build (amd64)` / `Build (arm64)`。`release-backend.yml` 只能手动触发。

1. **开工先确认两个工作流还在**:`git ls-tree origin/main .github/workflows/` 必须同时列出 `backend.yml` 和 `release-backend.yml`。不在 → 用 `git log --diff-filter=D --format=%h -- .github/workflows/backend.yml` 找到删除它的提交,从该提交的**父提交**原样取回(`git checkout <父提交> -- .github/workflows/`),单独一个提交(`ci: 恢复被同步删掉的工作流`)推送。
2. **改了 `backend/` 下的文件**,推送前在 `backend/` 下依次跑:`gofmt -l .`(必须没有任何输出)、`go vet ./...`、`go test ./...`;行尾一律 LF(CI 第一步 `scripts/check-eol.sh` 会拦 CRLF)。本地要有同版本 sing-box 才能跑依赖内核的包,`REQUIRE_SINGBOX=1` 时缺依赖直接红,`skip` 一律不当通过。
3. **推送后查云端结果**(公开仓库,不用登录):`git rev-parse HEAD` 取完整提交号,
   `curl -s https://api.github.com/repos/timeflysoon/Open-Box/commits/<完整提交号>/check-runs`,
   要看到 `Test`、`Build (amd64)`、`Build (arm64)` 每一项都是 `status: completed` 且 `conclusion: success`。还没出现或 `in_progress` 就等 30 秒再查,最多等 10 分钟。
4. **红了就停在这一批**:读失败任务的 `steps` 找 `conclusion: failure` 的那一步,先修,修复单独提交、单独推送,等修复提交全绿;红叉没清掉之前不许开始下一批。job 日志接口要 admin 权限,拿不到逐行输出时按 `steps` 判断。
5. **涉及 `backend/` 却没出现任何检查,当异常处理**,先按第 1 条确认工作流还在,再等。只改前端面板或文档(不碰 `backend/` 和 `backend.yml`)不会触发 Backend,没有检查是正常的。
6. **`cancelled` ≠ 失败**:先看同一分支上是否有更晚的提交把它顶掉;是 → 不回退、不修代码,如实记「该批 run 被取消,后续提交 <sha> 已通过」,以最新提交的检查为准。没有后续推送却 cancelled → 当异常,先重新观察一次。
7. **一次只推一批**:main 上的推送按队列依次运行、不会互相取消(`concurrency` 是维护者设的,**不要改**);涉及 `backend/` 的批次必须等 Backend 三项全绿才开始下一批。
8. 连续 3 批验证失败,或 main 上出现不是本任务产生的陌生提交(维护者的 `ci:` 提交、作者栏含 timeflysoon 的提交除外,先对账再继续),立即停止推送,把现状写进本文件。
9. **每次推送前都先 `git fetch` + rebase 到最新 `origin/main`**,不要假设远端没动。

## 核对工具

- 键集:`python3 panel/scripts/cmp-upstream-i18n.py`;引用:`python3 panel/scripts/cmp-upstream-refs.py`。口径、例外剔除与方法学陷阱见 `docs/ALIGNMENT.md` 第 2 节。
- 界面比对:`panel/docs/UI-ALIGN.md` 与 `panel/docs/ui-align/`。

### 2026-12-22 后端设置页全量真机矩阵与修复

- 范围与口径：`.5`=v0.1.511 上游、`.6`=main（本轮最终部署最新 `openbox-panel`/`openbox-core`/`panel/dist`）；逐字段同时 PUT 到两台并 `POST /api/openbox/deploy`，抓取 `/opt/open-box/etc/config.json`、`mihomo.yaml`、`entry-bypass.nft`、`mihomo-entry-bypass.nft`。跨设备整文件同时受 JSON 格式（.5 pretty）、mihomo 序列化（.5 紧凑 JSON/.6 YAML）、随机密钥/节点端口/选择快照/规则集路径哈希等设备基线影响，因此字段对照采用「规范化 canonical JSON 哈希 + nft 原文逐字节」；修复后全部用例规范化哈希相等、nft 逐字节相等。
- 全量矩阵：覆盖 `directBypass`、`rejectQuic`、`bypassPorts/bypassPortsWhitelist/bypassPortsMode`（黑/白名单）、`mihomoTlsSniffPorts`、`ipv6/ipv6Proxy`（node/ipv4/bypass）、`tun.stack/mtu/tcpMss`、`testUrl/directTestUrl/testExpectedStatus`、`bandwidth.*`、`nodeScoreWeights.*`、`traffic.keepMonths`、`updates.openbox.*` 及非法值 400；sing-box 与 mihomo 各 35 个用例首发（配置文件对照 28 个落盘用例，7 个非法值校验），修复后两内核各重跑 21 个配置/产物用例 + `autoRedirect=true`/`directBypass` 组合用例，全部通过。带宽 API 另行复验 hours/days/clear 三态：`settings` 字段顺序、`startHour` 仅 days 返回、显式 `customUrl:""` 清空旧地址均与 `.5` 原文一致。
- 本轮修复：① `bandwidth.Settings.MarshalJSON` 字段顺序与 `startHour` 条件、`normalizeBandwidth` 显式空 `customUrl` 落盘；② core `domain_resolver` 在 IPv6 开启时为字符串、关闭时为 `{server,strategy:"prefer_ipv4"}`（同步重建 core 与 golden）；③ mihomo 组 `openbox.node_score_weights` 未开带宽写 `null`，`yaml.sortedOrdered` 保留显式 null 键；④ 入口 nft `tcpMss` 改 511 的 `tcp_mss_out` 双规则 + `tcp_mss_in`，sing-box 纯 TUN 也写终端 DNS 防泄露链（无 `dns_address` 回退 `172.19.0.2/fdfe:dcba:9876::2`），`LANDevices` 排除 `openbox-tun`/`openbox-probe`，mihomo `terminal_dns` 仅在 `autoRedirect && dnsmasq` 时写；⑤ 前端 `GithubIcon` SVG 属性顺序、`--ease-out` 主题变量、`ProxyGroupRulePenetrationDialog` 移到 App 根。
- 真机非功能收口：sing-box/mihomo 两内核下 `.5`/`.6` SVG 属性顺序完全一致（仅缺例外 C 业务优选说明的 info 图标 1 个）；隐藏 DialogWrapper 11 vs 10（差 1 个例外 A 教程弹窗）；时区下拉两机同为 384×320、距触发器 4px、`transform-origin: 192px 320px`、`animation: 0.15s cubic-bezier(0.23,1,0.32,1) ob-pop-in` 一致；纵向 113px 差来自例外 C 表单高度，不存在此前记录的 2px 几何差（此前为动画结束前采样到缩放中 transform）。
- 测试与边界：backend 定向 `go test ./internal/bandwidth ./internal/profile ./internal/system` 与 `./internal/mihomo` 相关用例通过，core 全量 `go test ./...` 通过；backend 全量 `go test ./...` 仅剩 Windows 既有环境失败（`internal/mihomo` 路径/权限、`internal/nsprobe` Windows 连接错误文案）。已知基线差异不在后端设置字段内、未改：`.5` mihomo `fake-ip-filter`/`nameserver-policy` 多订阅 URL 主机 `api6.nimenshishangdi.cc`（subscription DNS 既有基线）、hysteria2 节点 `openbox-chrome-parrot/openbox-hop-interval/udp` 字段与端口、`mihomo.yaml` 序列化格式（.5 紧凑 JSON vs .6 YAML）、组 `business_preference:null`（例外 C）以及随机 secret/规则集路径哈希；设备最终恢复原始档案/选择项/内核（.5 sing-box、.6 mihomo）。

### 2026-12-22 「后端设置」页签对齐 v0.1.511

- 范围：设置页「后端设置」一级页签（顶部总卡与内核切换、恢复出厂、直连/QUIC/放行端口/Mihomo TLS 嗅探端口/IPv6/TUN、测速地址、带宽测试与帮助弹窗、评分权重、分析数据保留、时区、导出导入、诊断包及相关后端接口/文档）；A~G 例外未动（例外 A 教程按钮、例外 C 业务优选、例外 E 等未改）。
- 页面与弹窗：KernelPage 改为 511 的三张 `overflow-hidden` 卡 + 子卡片 `embedded`，container 下隐藏 IPv6/时区/更新控件；恢复出厂按钮直接 Teleport 到页签栏右侧，弹窗用 DialogWrapper title 结构、倒计时 10 秒；KernelServiceCard 去掉 `kernel-top`/固定恢复出厂组件与教程按钮（例外 A），更新控件折叠进操作行并只在非 container 渲染；新 OpenboxUpdateCard 按 511 fragment 结构（`|` + 检查更新/最新版 + 确认弹窗 + 分隔线 + 自动更新计划），保存 `updates.openbox` 不再携带 `channel`；RouterKernelSwitch 去掉弹窗内失败段（只弹 raw toast，key `kernel-switch-preflight`）并对齐列表/图标 class。
- 内核参数与下拉：DirectBypass/BlockQuic/BypassPorts/MihomoTlsSniffPorts/Ipv6/TunOptions 对齐 511 根 class 与文案；TunOptions 三个标签改回 511 的 `<span>`；TestUrlCard 支持 `embedded`、状态码拆分用 `splitTags(/[/\r\n]+/)`、状态码保存排队且外部更新仅在本地值仍等于旧服务端值时同步；TrafficRetention/Diagnostics/Backup 增加 `embedded` 根 class；Backup 导入面板设置经 `normalizeManagedStorageSnapshot` + `stabilizeManagedStorageSnapshot` 后应用，导入后刷新订阅筛选 `enabled !== false` 且有启用的 `urlEntries`/URL（对齐 511）。
- 带宽/权重/时区：BandwidthSettingsCard 根改为 511 `app-card-inset app-card-gap flex flex-col`，HelpTrigger 显式 `aria-haspopup="dialog"` / `aria-label="bandwidthSettingsHelpLabel"`，周期校验 `Number.isSafeInteger(hours*3600000)`、错误 key `bandwidth-settings`、startHour/endpoint 规整、移除 `saving` 禁用态（保留例外 C：不恢复 businessPreference 表单）；BandwidthSettingsHelpDialog 对齐 511 box/content class、`space-y-[var(--app-card-space)]`、示例数值（80/200ms、10/250Mbps、15/30ms、默认 84/92、调整后 92/89）、自定义 endpoint 展示 URL、打开时聚焦关闭按钮；NodeScoreWeightSlider 数值后 `%` 用 `font-normal` 包装。新增 `TimezoneSelect.vue`（anchoredDropdown、minWidth 320、搜索过滤 zone/name/offset/country、打开聚焦搜索并滚动当前项），TimezoneCard 按 511 静态/保存/加载/时区时间结构重写；anchoredDropdown 补 511 的宽度夹取、transform-origin、`ob-pop-in 150ms` 动画并在 main.css 补 keyframes；Notification 支持 `raw` 文本。
- 三语：本轮新增/复用的 backend settings 键（tun*/bandwidth*/timezone*/testUrl*/backup*/diagnostics*/routerKernel*/factoryReset*/kernel* 等）在简体/繁体/English 与 511 语言包一致；例外 A/C 键未新增引用。
- 真机验证（.5 511 / .6 main 最新 dist）：mihomo 态页面规范化 DOM 与 .5 仅剩例外 A 教程按钮、例外 C 业务优选表单、SVG 属性顺序与设备动态数据；切入 sing-box 态后页面规范化 DOM 与 .5（sing-box）除同样例外外一致；TUN 高级、带宽说明、恢复出厂（10→9 秒）、时区下拉（含搜索 New_York 结果数=1）弹窗规范化 DOM 相等（时区面板仅 2px 几何偏差）；通过设置页 UI 将 .6 从 Mihomo→Sing-Box→Mihomo 切换成功并恢复基线，.5 保持 Sing-Box。后端只读接口对比：profile 关键字段（directBypass/rejectQuic/bypassPorts*/mihomoTlsSniffPorts/ipv6/ipv6Proxy/tun/testUrl*/bandwidth/nodeScoreWeights/traffic/updates）、/api/openbox/bandwidth（settings/键集）、/api/openbox/system/timezone（419 zones/418 countries/同长度）、/api/openbox/kernel/version、/api/openbox/service/status、/api/openbox/update/status、/api/openbox/diagnostics 顶层/子键结构和值一致（用户态差异除外）。
- 测试：panel `npm run type-check`、`npm run build` 通过；backend `go test ./internal/profile ./internal/bandwidth ./internal/nodequality ./internal/timezone ./internal/diagnostics ./internal/factoryreset ./internal/backup ./internal/api/profile ./internal/api/bandwidth ./internal/api/timezone ./internal/api/diagnostics ./internal/api/factoryreset ./internal/api/backup ./internal/api/kernel ./internal/kernelgen` 全通过（`internal/mihomo` 仅 Windows 本机路径/权限既有失败，与本次改动无关；未改 backend 代码）。
- 产物/文档：`panel/dist` 已重建并部署 .6；文档同步更新本文件、`docs/UPSTREAM-DIFF.md`、`docs/DESIGN.md`、`docs/ENDPOINTS.md`。

### 2026-12-22 「前端面板」页签对齐 v0.1.511

- 范围：设置页「前端面板」一级页签（卡片结构、通用/布局/检测阈值/测试站点、编辑/重置/参数设置、设置同步/备份/播种，以及页面/接口/后端/client 链路与产物/文档）；A~G 例外未动（例外 E 的 `nodePorts`、`fakeIpFilter` 保持原样）。
- 页签与卡片：`SETTINGS_MENU_KEY.testSites='testSitesSettings'`；`SettingsPage` 的 `panelSections` 按 511 变为有序项 + 未列入 `settingsMenuOrder` 的剩余项（visible 过滤），统一 `:key`、`:id="item-<key>"`、`:data-key`、`class="card"`，去掉固定 `id="item-testSites"` 硬编码卡；`.5`/`.6` 渲染为 `item-generalSettings` / `item-proxySettings` / `item-testSitesSettings`，顺序、标题、行、控件、几何逐项一致。设置页各子页签改为 511 的异步懒加载（`LazyTabLoading` spinner、`activeTab` 非法值回落 `panel`），`cache/settings-active-tab` 逻辑保留；`SettingsMenu` 补 `aria-label` / `aria-pressed`、`min-w-0`、激活项 `max-md:max-w-28`。
- 测试站点：`SiteLatencySettings.vue` 按 511 改为 `CountrySelect(icon-only/globes/brands, placeholder=groupIconNone)` + 名称 `TextInput(w-28 shrink-0)` + URL `TextInput(min-w-0 flex-1, clearable)`；URL 非法/为空时根 `div` 加 `ring-error rounded-field ring-1` 并用 `v-tip` 显示「网址无效」，移除单独错误 `<span>`；名称占位符改用只看图标/域名的 `siteIconLabel`（改了自定义名称后仍显示品牌名），不再被 `siteLabel` 的自定义名称遮住。`siteLatency.ts` 改为原始持久化 `storedTestSites` + `computed testSites`（按默认四站顺序合并，缺字段回退默认/空名称）+ `updateTestSite(index, patch)` + `resetTestSites()` 写回原始表；`DEFAULT_SITES` 与 511 四站一致。
- 通用/阈值/交互：三张卡片规范化后与 `.5` DOM 完全相等（`data-v` 哈希除外）；`ThresholdRangeBar` 标签 `z-10` 归入动态 class 末尾对齐 511；`HelpTrigger` 移除 `label` prop 与 `aria-haspopup/aria-label`（7 个调用点移除 `:label`）；`TextInput` 移除 462 遗留 `beforeClose` prop/前置清除按钮（连接页/日志页调用点同步移除），DOM 注释节点与 511 一致；`DialogWrapper` 对齐 511：`useId()` 生成标题 id、关闭过渡期间 `FrozenSlot` 冻结插槽、`modal-box` class 顺序/`max-md` 类对齐；`helper/tooltip.ts` 默认 `offset:[0,6]`、`duration:[160,100]`、`appendTo` 回退 body；`CountryFlag` 对齐 511：彩色品牌标识改走 Vite 资源 `assets/brands/<id>.svg`（`CountryFlag`/`helper/iconUrl`/`helper/iconSvg` 同步改用 `brandAssetUrl`，单色仍走 `path+hex`），root 改用 `v-tip="title ?? code"` 不再输出原生 `title`，新增 `loading` prop 与自定义图标 `currentColor` 的 base64 SVG 解码 + DOMPurify 内联（同 511 `USE_PROFILES:{svg,svgFilters}`）；`brands.ts` 去掉内联 svg 字段保留 711 条元数据，`misc-icons.ts` 对齐 511 的 411 条（补 `dragon*`/`play*` 3+3 条并改齐 9 条关键词），`vite.config.ts` 的 `assetsInlineLimit` 把 `/assets/brands/` 也排除内联；补齐 616 个品牌 SVG 与 6 个新 misc SVG（LF 行尾），`panel/dist` 的 1087 个 SVG 资源与 511 按 basename 一一对应、内容（忽略行尾）全部相同。
- 三语：测试站点/图标占位/提示等键在 `zh.ts`、`zh-tw.ts`、`en.ts` 与 511 语言包逐字一致（`testSitesSettings/Tip/Reset/ResetConfirm`、`testSiteUrlPlaceholder/NamePlaceholder/UrlInvalid`、`groupIconNone`）。
- 后端链路：本轮无后端代码改动——已对齐的 `/api/storage`（GET/PUT/PATCH、`config/test-sites`、条目过滤/上限、`config/access-password-authenticated` 丢弃）、`/api/background-image`（GET/PUT/DELETE）、备份 `panelSettings`/`backgroundImage` 排除 password、`panelseed` 默认播种/修复、`/api/openbox/site-latency` GET/POST/history、`/client/v1/{rid}/regions` 的 `testSites`/`testSettings` 与 `iconSvg` 均实测可用。`.5`(511) vs `.6`(main)：`/api/openbox/client-app/info` 同形；`/regions` 默认与自定义 `config/test-sites`（改图标/空名称/非法 URL）的 `testSites`/`testSettings` JSON 相等；`site-latency` POST 用 `baidu` 均 200 并写 history；备份导出 `panelSettings` 含 `config/test-sites`。测试：`go test ./internal/api/storage ./internal/api/sitelatency ./internal/sitelatency ./internal/panelseed ./internal/clientapp ./internal/backup ./internal/api/backup` 全通过。
- 真机验证（`.5` 511 / `.6` main，无头 Edge + CDP；`.6` 部署本轮 `panel/dist`）：三卡与 `SettingsMenu`/tabs DOM 规范化 diff=0；测试站点改名（占位符仍「百度」）、非法 URL 红框 + tippy「网址无效」160ms、合法恢复、重置确认框确认、`localStorage config/test-sites` 与 `/api/storage` 恢复默认四站在两机一致；阈值 500→600→500 输入提交与本地面板存储/`/api/storage` 同步两机一致；10 个设置页签逐个点击均懒加载成功（0 异常；仅 1 次轮询 fetch 因切页 abort）。
- 产物增量：`panel/dist` 资源由 465+0 个 SVG 增至 1087 个（616 品牌 + 6 新 misc + 原有 465）；JS 由静态 tab 单大块改为按页签/路由拆分（89 个 chunk，与 511 的懒加载结构一致；JS 哈希与 511 必然不同；511 的 `vendor-*` 手动分组命名未复刻，仅构建分块差异，不影响页面/接口行为）。
- 测试命令：`panel` 下 `npm run type-check`、`npm run build` 通过；后端定向 `go test` 通过。

### 2026-12-22 后端设置页剩余基线差异对齐 v0.1.511（追加，覆盖上文“未改”记录）

- 范围：上一段标为“未改”的非后端设置基线差异：订阅直连主机进 mihomo DNS、hysteria2 proxy 字段、mihomo.yaml 序列化、rule-provider 路径哈希、secret 行为确认；另核查 provider 复用与 mihomo.inputs。
- 修复：① `backend/internal/mihomo/buildconfig.go` 把 `HostsOf` 的节点/订阅直连域名按顺序追加到 `ProxyHosts`，`fake-ip-filter` 的 `DOMAIN,api6.nimenshishangdi.cc,real-ip` 与 `nameserver-policy`/inline provider `ob-dns-275ab1b7a159f431` 与 .5 一致；② `core/internal/mihomo/proxies.go` hysteria2 输出 `udp:true`、`openbox-chrome-parrot:true`（`disable_chrome_parrot` 为真时省略）、`openbox-hop-interval`（Go duration 字符串，如 `30s` / `1m0s`，不再写标准 `hop-interval` 数字）；③ `backend/internal/mihomo/yaml.go` `MarshalYAML` 改为 511 的单行紧凑 JSON、递归键按字典序、无结尾换行（OrderedMap 转普通 map 交 encoding/json 排序）；④ `provider.go` 的 provider 文件名哈希改为 `sha256(behavior\0纯文本items逐行+换行)`（与 .5 文件名算法一致），`deployed.go` 同步校验；`kernelgen.go` 在 `.srs` 存在时重新转换（不沿用旧 deployed provider），并允许新 provider 写入；⑤ `deployed_test/deploy_test/redirect_test/buildconfig_test/proxies_test` 同步期望。
- 真机/合成验证：用 .5 上游备份导入 7 个合成 hysteria2 节点探测 511 输出，main core 修复后字段规则一致（含 `disable_chrome_parrot` 分支、`1m`→`1m0s`、单端口 `20000:20000` 丢弃、OBFS/无 hop 分支）；设备端口差异来自各自订阅快照的 `server_port` 数据；.5 与 .6 同步档案/选择后，mihomo 原始配置除 secret、节点 port、例外 C `business_preference`、不同 geo 数据的 provider 路径哈希与 DNS 返回顺序导致的直连 CIDR 行顺序外无差异，序列化格式一致（紧凑 JSON 排序无换行）；`geoip-private`、`geosite-openspeedtest` 在相同 `.srs` 内容下 provider 路径哈希与 .5 一致；.5/.6 `mihomo-entry-bypass.nft` 与 `entry-bypass.nft` 原文一致。secret 两机均为随机 32 位 hex、重复部署稳定（保持各自随机值）；.6 最终 profile/选择项已恢复原始快照并回到 mihomo，.5 保持 sing-box。
- 未改/剩余（`mihomo.inputs` 已于 11.3 对齐）：.6 与 .5 的 `geo-cache` 规则库版本/内容不同导致对应 provider 路径哈希不同（同源内容已对齐）；例外 C `business_preference` 仍不补。

### 2026-12-22 `mihomo.inputs` 对齐 v0.1.511（追加）

- 口径来源：462 明文 `panel/server/index.mjs` 的 `xn(e,t,r,n)` / `mihomoInputs` 写入与热更新逻辑；511 闭源二进制（Go，`openbox-panel` 22.5MB）符号 `openbox/panelserver/internal/kernel.MihomoInputsFingerprint`（`mihomo_config.go:1372-1408`）及 `extraTLSSniffPorts` / `subscriptionNodeDNSOrderedEntries` / `CollectDirectHosts` / `CanonicalJSON`；`mihomo.inputs` 是 64 位小写 hex 无换行，不是 JSON 快照。
- 算法：`Fingerprint(profile, activeNodes, groups, allSubscriptions)` 组装 `[x,nodes,groups,{domains,cidrs},pairs]` 后 Go `encoding/json` 规范序列化 + SHA-256。`x` 固定 18 个档案键（含 `businessPreference`，缺键写 `null`），嗅探端口按 `ParsePorts`/`SniffPorts` 规整为非空 `[端口数字…, "起-止"字符串…]`（去 443、数值/字典序排序、去重）才追加 `mihomoTlsSniffPorts`，`directForNodes` 非显式 `false` 时追加 `nodeDirectResolved:true`；直连主机同时收启用节点 server（跳过 `chain` 与 `directNodes=false` 订阅）和全部订阅 URL/官网主机（含停用订阅，按出现顺序、不排序）；节点 DNS 按启用订阅顺序输出 `[id,{nameserver,可选 bootstrap}]`（`enabled=false` 跳过、`url` 去空白、非 IP 主机 bootstrap 规整为 `udp://IP:53`）。
- 代码：`backend/internal/mihomo/inputs.go` 重写 `Fingerprint`（18 键无条件赋值缺键为 null、加入 `nodeDirectResolved`、`HostsOf(nodes, subs)`、不排序去重）；`buildconfig.go` 增 `BuildResult.Fingerprint`；`kernelgen.go` 按 511 入参（启用订阅节点 + 用户分组 + **全部订阅含停用**）填充；`deploy.go` `WriteArtifacts` 写指纹（`ArtifactMeta` 仅保留 `DNSMasq`），`deployer.go` 只在启动成功时写 `mihomo.inputs`，失败/取消/回滚保留旧文件，并把装配 warnings 合并进响应 `warning`；`kernelswitch/switch.go` 切换路径写指纹；`hotapply/mihomo.go` 在整份热加载成功或 `changed=0` 时回写当前指纹，主程序注入 `store.WriteFileAtomic(cfg.MihomoInputsFile(), ...)`；`config.meta.json` 继续持有 `nodeDirectResolution` 等部署元数据，不写 warning 到 `mihomo.inputs`；`testExpectedStatus` 等指纹字段的热更新会更新文件。
- 单测/校验：用 `.5` 原始 `openbox.sqlite` 的 `openbox/profile|nodes|groups|subscriptions` 原样喂 `Fingerprint` 得到 `21e1140cac30b7318d572652319079601b666effa443be78490447babac17c24`，与 `.5` `mihomo.inputs` 一致；新增 511 规范向量测试（缺 `businessPreference` 写 null、嗅探端口混合数字/范围、节点/订阅直连开关、停用订阅主机、bootstrap 规整、JSON 键排序）期望 `b5cc07d77315e568ce4d0ead93ba8ed90737a91c661d6680585e912605ec9a02`；`deploy_test`/`redirect_test`/`fakeipfilter_test`/`mihomo_test`/`kernelgen_test`/`hotapply_test` 覆盖指纹文件、成功/失败写入时机、警告响应与 `kernelgen` 全部订阅入参。
- 真机验证（2026-12-22）：`.5` 保持 sing-box，`mihomo.inputs` 仍为 `21e1140c…7c24`；`.6` 部署新 `openbox-panel`（sha256 `54400bdae4a4fd330ce04799f0a15ce01bbc769b3a295959bd8f7245608c98f3`）后 `POST /api/openbox/deploy` 成功，`mihomo.inputs` 变为 `5c9e1b40c24139e70b9f9864355bd8eaf8a3a1d45150e4aa4c67438882f4b2ad`（64 字节、0600），与按 `.6` 当前 DB 数据独立复算的 511 指纹一致；`config.meta.json` 仍含 `nodeDirectResolution`、无 `warning`。热更新实测：`PUT /api/openbox/profile {"testExpectedStatus":"200"}` 后 `mihomo.inputs` 变为 `def989c081a2e9cb27b0dfdeddef40bdfaf12da9474b0de9d37031b306dc1b56`（独立复算一致），`applied.changed=1, pendingRestart.pending=false`；改回空串后文件恢复 `5c9e1b40…`，profile 与基线逐字节一致，`pendingRestart=false`，内核仍为 mihomo 运行中；未改选择项。测试：`go test ./internal/hotapply ./internal/kernelgen ./internal/kernelswitch ./internal/deploystate ./internal/system ./cmd/openbox-backend` 全通过；`GOOS=linux go vet ./...` 通过；linux/amd64 与 arm64 交叉构建通过；`internal/mihomo` 定向指纹/产物/降级用例通过（Windows 本机其余路径/权限失败为既有环境限制）。
- 例外与剩余：例外 C `businessPreference` 仍不实现，main 档案服务会丢弃该键，故 `.6` 的 `x` 中为 `null` 而 `.5` 原档内有对象，同原始输入算法一致性由 `.5` fixture 验证；`nodePorts`（例外 E）按 511 指纹键表不参与；`.6`/`.5` geo-cache 数据版本差异、secret 随机值仍保留。


## 2026-12-22 概览页全量对齐 v0.1.511（追加）

- 范围：概览页顶栏（例外 B 保留 Open-Box 版本+内核版本）、硬件负载、网络状态（站点延迟/六项汇总/四图）、DNS 过滤概览、流量洞察（月/小时/明细/下钻/重命名）、节点评分与延迟标签浮层；A~G 例外未动。
- 前端：按 511 dist 重写 ValueUnit、HardwareLoadCard、SiteLatencyTiles、DnsFilterOverview/DnsSparkline、DailyTrafficCard、HourlyTrafficChart、TrafficDetailRow、TrafficDrillPanel、NodeQualityCard、LatencyTag、NodeLatencyTip、OverviewCtrl；补齐节点评分柱状图（`scoreHistory` 槽位 6px/3px、按容器宽 min(60,floor((w-1+3)/9))、空槽/失败 2px 红色/其他高度公式与提示）、域名重写显示、`openbox:settings-saved` 事件、`fetchProfile` 在途去重、`MarkPointComponent`、`v-tip` DOM 支持；三语概览引用键值 374 个与 511 零差异。
- 后端：① `internal/nodequality/query.go` 订阅/节点排序从可用率降序改为 score 降序（无分最后、稳定，测试更新）；② `internal/traffic/store.go` 节点维度归并 `DIRECT`/`REJECT` 与当前 direct 出站（如 `dnsmasq`）到主直连展示名，下钻按别名集合匹配历史行，新增 `TestDirectAliasesNormalized`。
- 验证：`.5/.6` 响应结构逐键一致（概览全部 GET + site-latency POST 形状）；CDP 交互矩阵（自动测速、图表暂停、流量页签/搜索/下钻/重命名/月切换/直连开关、节点帮助/搜索/展开、站点点击）两边结果与请求序列一致、0 控制台错误；节点评分 HTML 归一化结构一致、评分柱 20 槽、悬停浮层与 511 截图一致；700px 两边同藏每日流量/节点评分；`.6` mihomo 内核概览正常后已切回 sing-box。部署 `.6 openbox-panel` sha256 `94b229c9…fc0a` + 新 `panel/dist`；两机 profile 与基线逐字节一致、均 sing-box 运行、`pendingRestart=false`，`.6 /tmp` 备份已清理。
- 单测/构建：`go test ./internal/nodequality ./internal/api/nodequality ./internal/traffic ./internal/api/traffic` 通过；`go vet ./...` 通过；`go test ./...` 仅 Windows 环境既有失败（`internal/mihomo` 路径/权限断言、`internal/nsprobe` connectex 文案，未涉及本轮包）；`panel` `npm run type-check` 与 `npm run build`（627 gz）通过；`nodequality`/`traffic` 改动未触及其他内核产物；mihomo 内核概览链路已实测。


## 2026-12-22 代理页全量对齐 v0.1.511（追加）

- 范围：代理页「策略 / 节点 / 订阅」三页签、工具栏与「策略设置」弹窗、折叠/展开、搜索、排序/按订阅分组/最小卡片宽、策略穿透弹窗、节点选择与节点/组测速、订阅卡片展开/测速/刷新、订阅管理「添加订阅或节点」与「修改订阅」弹窗（含登录/订阅/节点来源、定期更新、订阅 DNS、带宽定期检查、重命名规则、节点预览）；A~G 例外未动（节点端口按钮、无「添加 DNS」、无业务优选/教程/客户端下载等）。
- 前端：按 511 dist 重写/新增 `CollapseCard`、`EmptyState`、`ProxyPreview`、`ProxyNodeCard`、`ProxyIcon`、`ProxyGroupTitle`、`ProxyGroupNow`、`ProxyName`、`RouteChainHops`、`ProxyChainLayers`、`ProxyGroupMembers`、`ProxyEmbeddedGroup`、`ProxyPenetrationSection`、`FailoverLaneDetail`、`ProxyGroup`、`ProxyGroupForMobile`、`ProxiesContent`、`ProxiesByProvider`、`ProxyCategorySection`、`ProxiesCtrl`、`ProxiesPage`、`renderProxies`、`swipe`、`ProxyGroupType`；补齐 511 的圆点预览、标题溢出测量（`.title-item-hidden`）、策略卡片/穿透层/故障转移/移动卡片布局、`--app-interactive-hover` 与折叠过渡 CSS，默认 `proxyPreviewType=dots`、`groupProxiesByProvider=true`。
- 测速链路（本轮发现的核心差异）：`store/proxies.ts` 按 511 `Be/Pl/aL/pz/rL/Al/nL` 重写 `proxyNodesLatencyTest`/`proxyGroupLatencyTest`/`proxyLatencyTest`——组/单节点测速统一走 `GET /nodes/latency/queue` + `POST /api/openbox/nodes/latency`（40 个/批、NDJSON 进度、任务解析`Ne/wz/tL`、按组 `testUrl/expectedStatus`、IPv6 附加测速、`latencyQueuedTip`/完成原因提示）；策略组只测当前选中路径（选中组递归），urltest/fallback 批量测完后发 `group/<name>/delay?force=false` 再刷新；故障转移按页签摊平成员测速并对 urltest 子组发 `force=false`；`proxyLatencyTest` 改走同一批量接口。`api/index.ts` 的 `fetchProxyGroupLatencyAPI` 增加 `{force,priority}` 可选参数，`repairStaleUrlTestGroups` 背景补测带 `force=false&priority=background`，`api/openbox.ts` 增加 `fetchLatencyQueue` 并使 NDJSON 请求体顺序对齐 `jobs,timeoutMs,progress`。`getTestUrl` 优先托管组 `testUrl`；新增 `getTestExpectedStatus`。`LatencyTag/ProxyNodeCard/NodeLatencyTip/FailoverLaneDetail/ProxyChainLayers/nodeScore.refreshNodeScore` 调用点按 511 传 `groupName`/options，`refreshNodeScore` 改为刷新评分后按 `getLatencyByName > 0` 判定。`isUrlTestGroupStale` 改用 `getLatencyByName` 与服务端历史口径一致。
- 订阅弹窗：`AddSubscriptionDialog` 底栏改为 511 的 `role=status/aria-live` 进度（阶段文案+确定进度条 `progress progress-primary H1 max-w-64`），`HelpTrigger` 调用加 `aria-haspopup=dialog`/`aria-label`（带宽定期检查帮助）；移除编辑模式来源页签的 `title`；登录来源网格用 `app-card-gap`；`RenameRulesEditor` 序号位数改用 `NumberStepper`（`useId`、`aria-description`）并去掉可拖拽徽章的 `title`；`CustomDnsFields` 对齐 511 单行结构（`data-custom-dns-server`、`min-w-32 flex-1` 主机输入、端口 `NumberStepper`、bootstrap `sm:w-40`、禁用删除按钮），按例外 G 保持单条且不渲染「添加 DNS」按钮/不引入 `customDnsAdd`。
- 后端：`internal/nodegroups/service.go` 的 `availableGroups` 过滤掉带 `kind` 的内置直连/拒绝组（511 实测只返回用户组），同步更新 `internal/api/groups/groups_test.go`。
- 验证：.5/.6 静态 DOM 归一化逐组件 diff（策略/策略展开/节点/订阅/移动双列/添加与编辑弹窗）除 511 的「添加 DNS」按钮（例外 G）、节点端口按钮（例外 E）及动态延迟/数据差异外一致；CDP 交互（策略设置弹窗、搜索、折叠全部、域名穿透、节点切换并恢复、节点/组/订阅测速、订阅刷新、移动卡片展开）0 控制台错误，两机请求序列/载荷一致（策略组单节点 job、urltest 17 节点+expected=、订阅测速 job、组测速 force=false 均对齐）；双内核（sing-box/mihomo）代理页截图、DOM 与测速请求序列一致，测试后两机切回 sing-box，profile 与任务前基线逐字节一致、`pendingRestart=false`、选择项恢复。
- 测试/部署：`go test ./internal/nodegroups ./internal/api/groups ./internal/api/subscriptions ./internal/api/latency ./internal/subs`、`GOOS=linux GOARCH=amd64 go vet ./...`、linux/amd64 与 arm64 交叉构建通过；`panel` `npm run type-check`、`npm run build`（628 gz）通过；.6 部署新 `openbox-panel`（sha256 `eb445008d128c21e24360b4b3c424310014ae3d9425160bd49082f4bf376b083`，19,812,512 字节）+ 最新 `panel/dist`；两机 storage 测试设置已恢复（dots/groupProxiesByProvider=true/latencyasc/手机列数 1/折叠表 {}）。

## 2026-12-22 连接工作区（路由 / 连接 / 日志）全量对齐 v0.1.511（追加）

- 范围：连接工作区三页签（路由 / 连接 / 日志）、连接工具栏与「连接设置」「日志设置」弹窗、卡片/表格两种连接视图、分组（不分组/按终端/按目标及其子分组）、连接详情（格式化/JSON）、重命名终端、改分流弹窗与 picker、日志分组/详情/搜索/级别、路由规则卡片展开与访问路径（规则路由 / 真实路由 / 穿透）、延迟历史与目标分流 / 穿透后端口径。A~G 例外（无「添加 DNS」、无业务优选/教程/客户端下载/激活弹窗、节点端口/fakeIpFilter 保留、空态文案例外 B）未动。
- 前端：`ConnectionsPage` 三页签 swiper/可见时 15s 延迟历史轮询/CSS 断点与 controls min-width（routing 30rem、connections 56rem、logs 0）；`ConnectionCtrl` 窄屏两行布局、排序 select vModelSelect、设置 tabs vSegmented、SourceIPLabels 切换按钮样式；`ConnectionCardSettings` 列按钮 aria-label 与全站 confirm（required=行是否有内容）；`TableSettings` class/按钮属性；`SourceIPLabels` 511 样式与 confirm（required=有内容）；`LogsCtrl` 420px 搜索占位/布局/type；日志与连接组件按 511 重写（ConnectionActions/ConnectionChain/ConnectionRoutingIcon、ConnectionCard/CardList/Table/Details、ConnectionTargetRoutingDialog + anchored dropdown picker、LogGroupHeading/LogsCard/LogTable/LogsContent/LogOutboundChain/LogDetailDialog、VirtualScroller preserveRowPosition）；`ConnectionTable` 关闭列始终 pin 左（移动端不 pin）、colgroup 样式、sectionKey 区分不分组；`LogTable`/`LogGroupHeading` class 对齐；`RuleCard` 延迟胶囊与展开分隔线、`RulesContent` padding；`ProxyName` bandwidthOnly 修正（showLatency 取反）、`store/proxies` 延迟历史按 url/expected 过滤并支持独立测速/托管组/failover 实时合并、`nodeTip` 时间线优先级、`cardScrollAnchor` preserveRowPosition、`api/index.ts` 404 ignoreNotFoundNotification。
- 后端：① `internal/latencyhistory` Sync 对齐 511 样本形状：节点/自动测速组带 url/expected（`NodeTest` 接档案 testUrl/testExpectedStatus，组用 `GroupTest`），普通 selector 不带；跳过内置直连/拒绝/全局；当前不存在的名字移入 Archive（不再从 API 返回，同名回来恢复），清理 node 为内置出站的旧组样本及选中内置出站的 selector 旧历史；`internal/api/latency` 手动测速样本带实际 url/expected；新增 511 字段/归档/清理测试。② `internal/targetrouting` + `policyentries.CustomEntries`：目标分流查询只展开手写条件（不再展开 geosite/规则集，带 rulesets/ruleUrls 直接 incomplete），.6 查询由 ~3.5s/3.5s 降到 ~30ms 与 .5 相当，匹配结果一致。③ `internal/routedecide.publicRule` 摊平 core 的 `logical AND` noDomain 守卫（domain_regex+invert）为 511 的 `matched.rule/assumption.rule` 普通规则形状；`internal/penetration.ownerOf` 对 selector/urltest/loadbalance 且带 ip_cidr 的命中也给 policy owner（修复 IP 目标 owner/链路首跳显示）；新增单测。④ 全量 `go test ./...` 除 Windows 既有环境失败（`internal/mihomo` 路径/权限断言、`internal/nsprobe` connectex 文案）外通过。
- 验证：.5/.6 静态 DOM 归一化 diff：连接卡片/搜索/分组/表格布局、日志有数据/搜索/按目标分组/展开/详情/改分流弹窗与 picker、子分组按分流展开（含 target-routing?first=1 请求）、连接设置/源IP 确认框、日志设置/详情弹窗结构一致（仅动态数值/时间/延迟颜色/数据差异）；路由页按规则内容配对卡片一致（.6 带宽实测值/延迟与 .5 的 profile custom port=8443 数据差异除外）；RouteComparison 穿透请求序列一致，owner/matched.rule 对齐后 UI 除 `.5` 独立 custom 规则导致的 firstLayer/assumed 数据差异与偶发 terminal kernel 采样时序外一致；WebSocket 连接/日志帧形状完全一致（connections/logs 代理路径与字段 keys 相同）。双内核：sing-box 与 mihomo 均跑通日志/连接 UI 流程并逐组件归一化 diff 一致（mihomo 两者内核补丁版本 .29/.32 为既有基线），测试后两机切回 sing-box、profile 与任务前逐字节一致、`pendingRestart=false`；`.6` 部署最新二进制与 `panel/dist`（627 gz），本轮临时包已清。`panel` type-check/build 通过，eslint 无遗留错误。
- 已知数据差异（非代码）：`.5` 有 custom port=8443 前置规则而 `.6` 没有，导致路由卡片/穿透 assumed/firstLayer 文案与 `.6` 最终入口模式不同；.6 仍有历史 bandwidth 0 Mbps 实测值/旧延迟样本来源，显示 0 与 `.5` ChartBar 占位不同；两机内核补丁版本 .68/.69、mihomo .29/.32 为锁基线差异；延迟历史 .5 样本值/节点集合与 .6 采样时刻不同。`target-routing` 等写操作本轮未改 profile，profile 保持基线。`panel/src/api/openbox.ts` 顺手清理一条既有 prefer-const lint。

## 2026-12-22 前端面板背景参数与全局圆角对齐 v0.1.511（追加）

- 现象复核：`.5`/`.6` 截图差异的直接原因是 `.6` 的 `config/custom-background-image` 为空（按钮 `v-if="customBackgroundURL"`，与 511 一致自然不显示）；设置背景后实测 `ZashboardSettings.vue` 已有与 462/511 相同的「面板背景」参数按钮、透明度/毛玻璃强度滑块（条件 `customBackgroundURL && displayBgProperty && 可见性`、默认 90/10、range 0–100 / 0–40、storage key `config/dashboard-transparent` / `config/blur-intensity`、`btn btn-circle join-item btn-sm shrink-0` / `AdjustmentsHorizontalIcon`、`setting-item` 结构、DOM 归一化逐项 eq=true；点击切换、刷新后保持/收起、清空背景隐藏、三语标签均一致）。
- 发现并修复：测试时 computed style 对比发现 main 的全局圆角变量与 511 不一致（card/modal 计算半径 18/17px vs 511 19/19px）；`panel/src/App.vue` 的 `appStyles` 改为 511 公式：field=R、card=R+1、panel=R+3、`--radius-box: var(--app-radius-panel)`、`--radius-selector/--radius-field/--app-radius-nav: var(--app-radius-field)`、`--app-radius-bar: (R+3)*0.04`、补 `--app-radius-round: 9999px`。修复后 `.5/.6` 根节点 CSS 变量集合与排序后完全相等，`.card`/`.modal-box` 计算半径均为 19px。
- 验证：背景图（同一服务器 data URL）下采集 `.5/.6` 初始/展开滑块/调为 30+20/刷新重开/清空六状态：设置项与两滑块父级 DOM 原始 HTML 完全相同，背景图片行内样式、根 class（`custom-background-75 custom-background bg-cover bg-center blur-intensity-7` → `custom-background-30 ... blur-intensity-20`）、`backdrop-filter`（blur(7px)/blur(20px)）、卡片与菜单半透明背景色（oklab alpha .75/.3）逐项一致；无背景时不产生背景 class 与模糊/透明效果；0 控制台错误。`.6` 切 mihomo 复测同样与 `.5` 一致后已切回 sing-box；两机 profile 与基线逐字节一致、storage/background-image 与测试前快照一致、`pendingRestart=false`，`.6` 保留新 `panel/dist`（627 gz）并清理临时包。前端改动未触及 backend，Backend CI 无需重触发。

## 2026-12-23 v0.1.526 「改分流」规则集/压缩规则库匹配与 incomplete 对齐（追加）

- 范围：只对齐 v0.1.526 第 1 项「改分流」后端查询语义（GET /api/openbox/profile/target-routing），未改前端/连通性测试 UI（下一项）。
- 后端：`internal/policyentries.Service.RuleSetEntries` 新增规则集核对入口（geosite-*/geoip-* 走 geodata 解码随包规则库，list-* 走规则集链接拉取服务，缺失/非法/解码失败返回错误；Truncated/Skipped 标 Unverified）；`internal/targetrouting` 重写 Find：按 462/526 顺序 custom（启用时）→ targetOverrides → 各启用站点集（先规则集按 rulesets 顺序实际核对，命中输出 source=ruleset/removable=false/type=geosite|geoip|ruleUrl|ruleset，再手写字段 domain→domain_suffix→domain_keyword→ip_cidr）；规则集可核对时 incomplete=false，仅缺失/非法 tag/解码失败/Unverified 未命中或超过 200 条时 incomplete=true；支持 original 参与命中（domain_suffix 原始域名、ip_cidr 段内 original 地址）、ip_cidr 必须带 `/`、IP 按掩码后网络地址核对、first=1 仍校验 type 并命中即停、响应新增 `probeTarget`；Match 字段按 526 键序排列。`api/targetrouting` GET 改调 FindWithOriginal。`policyentries.Routing.Custom` 补 Enabled 与 CustomRule.Outbound。
- 单测：targetrouting 测试重写/新增覆盖规则集命中（geosite/geoip/ruleset/ruleUrl、domain/ip 形状展开）、正则与后缀、custom 顺序与可删性、incomplete 缺失/非法/Unverified、first 提前停止与 type 校验、original/probeTarget、ip_cidr 网络地址；policyentries 既有测试更新 CustomRule 字段。`gofmt` / `go vet` / `go test ./internal/targetrouting ./internal/policyentries ./internal/api/targetrouting ./internal/geodata ./internal/rulelist` 全部通过。
- 真机验证：.6 部署新二进制（sha256 199156f4…，备份 /tmp/openbox-panel-tr526.prev），.5 为 v0.1.526，双机同 profile 基线；对 53 个 GET 查询（www.google.com、www.baidu.com、142.251.215.10、142.251.215.*/16 /25 /32、74.125.250.129、8.8.8.8、1.1.1.1、speed.cloudflare.com、example.org、youtube/tiktok/netflix/github/apple/microsoft/steam/chatgpt、IPv6、original 匹配/不匹配/方括号 IPv4/通配符、first=1 含错 type、非法目标/类型等）逐项对比 .5 与 .6 的 status、解析 JSON 与**原始响应文本**：53/53 完全一致（0 语义差异、0 字节差异）；.5 压缩规则库 geodata.tar.gz 与 .6 随包规则库输出相同，无命中目标 example.org 均 incomplete=false。未改两机 profile/下发配置，测试只读 GET。

## 2026-12-23 v0.1.526 「改分流」目标连通性测试（追加）

- 后端：新增 `internal/urlprobe` 与 `internal/api/probeurl`，挂载 `POST /api/open/probe/url`（登录保护内）。参数校验/默认值/错误形状对齐 .5 实测：错误 400 `{code:"INVALID_REQUEST",message}`；fast 走当前内核 Clash API delay（含 `direct` 别名、blocked、不存在、404 等）；full 经 `/proxies` now 链解析叶子（直连统一显示 `直连`，mihomo 下 DIRECT/REJECT/REJECT-DROP 兼容），直连本进程 HTTP/TLS 探测，代理叶子起仅含叶子的临时 sing-box HTTP 代理（`auth_user` 路由），支持 HEAD/GET/TLS、expected 表达式、超时钳制 500–10000ms（默认 6000）、证书/非 TLS/错误分类。新增单测覆盖 expected 解析、validate、resolve（含 mihomo 别名/REJECT-DROP）、fast fake Clash API、full direct、handler 形状与不转义。
- 前端：`ConnectionTargetRoutingDialog` 对齐 526 结构/交互：命中行新增测试按钮，下拉改为 `role="dialog"` 网格（顶部一键全测 + 每策略单测/添加/已添加），pending 项按规则插入且保留测试结果，添加后自动收起焦点回触发按钮，incomplete 改为 `target-routing-incomplete` toast，键盘方向/上下/左右/Tab 导航，端口标签 `TLS/HTTP · host:port`；新增 `useTargetRoutingProbe` 状态机（按出站缓存、串行队列、15s 超时 AbortSignal、block 失败、407/5xx unknown、通知），新增 `ConnectionRoutingTestButton`；`LatencyPill` 补 `square` 并去掉多余 role；`ConnectionTargetRoutingButton` 接 `port` 并向 `OPEN_TARGET_ROUTING` 传端口；ConnectionsContent/LogsContent/RouteComparison 保存并传 `port`；连接目标组聚合 `targetPort`、日志行/目标分组聚合 `routingPort` 并贯通卡片/表格/日志/分组按钮；三语补齐 12 个 526 键并对齐英文 4 个既有文案。
- 真机验证：sing-box 下 .5/.6 的 URL 探测参数/非法输入/边界/直连/代理/拒绝/别名/full/fast/TLS/证书/非TLS/超时等矩阵逐项对比一致（动态 delayMs/时间戳除外，其余字段与错误原文一致）；mihomo 下（两机临时切 mihomo 后）别名/直连/代理/拒绝/REJECT-DROP/快慢模式矩阵 0 差异，随后两机切回 sing-box。UI 在 .5/.6 同连接上对比（sing-box）：弹窗初始/单测/测试中/全测/下拉/添加 pending/结果保留/重开/关闭文本与归一化 DOM（仅动态延迟值与 ID/主机地址差异）一致，0 控制台错误；添加 pending 与全测序列未产生 `/api/openbox` 写请求、未保存 profile；两机 profile 与基线逐字节一致、`pendingRestart=false`。

## 2026-12-23 v0.1.526 直连不进内核入口旁路（追加）

- 范围：对齐 v0.1.526 第 3 项「直连不进内核按规则优先级排除直连网段 / 避免代理地址误放行」；只改入口旁路相关输出与构建链路，含 526 术语「目标分流」、纯 TUN 入口模式、nativeBypass `via`、flip 内容指纹。
- 后端/core：core `bypassPlan`、`entrybypass`、mihomo `directIP` 的原因文案「站点集」全部改为 526 的「目标分流」；`singbox.Generator.BuildWith` 接上 `System.ResolveBypass` 两阶段（先取 core 的 `nativeBypassPlan`，解码/扣减后把 `{enabled,sets,trimmed}` 作为 `nativeBypass` 传回 core 重新装配纯 TUN 配置，修复 tun `route_exclude_address_set` 与 `route.rule_set` 缺 `obflip-byp-*` 引用、flip 文件不重写的根因；`Built.Profile` / EntryNft 改用合并 patch 后的档案）。`Files.ResolveBypass` 与 mihomo `bypassPoolsForProfile` 按 526 补固定 v6 池 `2001:2::/49`（v4 保留档案 `fakeIpRange` 自定义），真机 custom 198.20.0.0/15 验证与 .5 一致。`kernelgen` 纯 TUN（`tun.autoRedirect=false` 或 `dns.mode=off`）`entryMode` 固定 `blacklist` +「没有 nft 重定向(纯 tun),入口名单不能在线换,只用黑名单」；`firstLayer.nativeBypass` 生效时带 `via: nft|route`，`buildInputs.nativeBypass` 按 526 不带 `via`；mihomo 同步 `via` 与池。`cmd/openbox-backend` `flip.bypassContent` 裁剪集合改为 `sha:<sha1(join(cidrs,"\n")) 前 16 位>`（`trimmedCIDRHash`），整份仍为 `full`、未放行 `placeholder`。
- 单测：更新 `entrybypass`/`mihomo` 直连旁路向量与 core `bypass_plan`/`plans_golden` 文案；新增 `EnsureDefaultFakeIPv6`、`BuildWith` 纯 TUN 两阶段重装配（校验 `obflip-byp-geoip-cn` 进入 tun exclude 与 route.rule_set）、`trimmedCIDRHash` 指纹用例。`gofmt`、`go vet`、`go test ./...`（core 全量；backend 改动包 + cmd + mihomo 定向）与 linux/amd64、linux/arm64 交叉构建通过。
- 真机验证：两机临时清掉 .5 前置 8443 端口规则得到共同档案后对比（sing-box）：`firstLayer.nativeBypass` 全字段（含 `checked/cidrs/trimmed/reason/sets/pending/via`）、`entryMode`、`flip` 整段、`buildInputs.nativeBypass` 逐项相等；`config.json` 的 tun 入站与 42 条 `route.rule_set` 完全一致；`obflip-byp-geoip-cn.srs`、`obflip-byp-geoip-private.srs` 等旁路动态集 sha256 与 .5 完全相同。mihomo 双机临时切换对比 `firstLayer.nativeBypass/entryMode` 等一致后切回 sing-box。`.6` 部署新 `openbox-panel`（sha256 `8ba1995f…`）+ `openbox-core`（buildID `d23c7b0f…`，sha256 `8feb0182…`）；最终 .5 恢复基线 profile（GET 原始响应 8794 字节与基线逐字节一致）、selection 存储与基线一致，重新部署后 config/entry nft 与基线逐字节一致、meta 仅 `localSubnets` 为环境差异；两机 profile 逐字节回到基线（.6 8521 字节）、sing-box 运行中、`pendingRestart=false`。

## 2026-12-23 v0.1.526 Mihomo 仅使用 IP 规则时可关闭 FakeIP（追加）

- 范围：对齐 v0.1.526「Mihomo 仅使用 IP 规则时可以关闭 FakeIP」及同段 526 入口/DNS 行为（前端提示同步）。
- 后端/core：`mihomo.RoutePlan` 不再在 `fakeIP=false` 时跳过直连 IP 计划，改传 `FakeIP: fakeIP`（挖洞仅 FakeIP 开）；FakeIP 关且存在按域名走代理/拒绝规则（含非 geoip 规则集、端口、自定义域名/规则集行、兜底走代理）时直连 IP 计划按 526 整份放弃。新增 `policyDirectPunchCIDRs`：取启用目标分流的手写 `ipCidr` 与私有段（10/8、100.64/10、172.16/12、192.168/16、fc00::/7）的交集，扣掉受保护的本机局域网网段（`BuildInput.LocalSubnets`，kernelgen 从 `system.LocalSubnets` 传入）及 OpenBox TUN 网段 172.19.0.0/30、fdfe:dcba:9876::/126，经 kernelgen 传入 core `mihomoTargetRules` 的 `policyDirectCidrs`，生成排除这些私有策略段的 `AND,(GEOIP,lan,no-resolve,(NOT,IP-CIDR...))` 内网规则。`firstLayer` 在 autoRedirect 时补 `directIpBypassCount`（直连 IP 计划条数），白名单入口补 `sourceScopedFallback: true`；`entryMode.reason` 区分 FakeIP 关闭/core 黑名单原因、directBypass 关闭完整原因、mihomo 白名单固定文案；directBypass 关闭时 `nativeBypass` 也使用完整原因且不解析节点域名直连 CIDR（保留 `nodeDirectResolution {key,cidrs:null}`）。DNS `split=false` 时不再追加 ghfast/代理域名的 `ob-dns-*` nameserver-policy 与 provider（与 .5 一致）。
- 前端：`DirectBypassCard.vue` 的提示条件增加 `dns.split === false`；三语 `directBypassDescription`、`directBypassNeedsFakeIp` 更新为 526 文案（逐字对齐 loc526_zh/en/tw）；`npm run type-check`、`npm run build`（627 个 .gz）通过。
- 单测：`mihomo` 新增 `TestPolicyDirectPunchCIDRs`（私有交集、LAN/TUN 保护、IPv6 ULA）、`TestCompilerRoutePlanFakeIPOffDomainGate`（域名代理/自定义域名规则关闭直连 IP 计划、FakeIP 开启恢复）、更新 `NotScoped`（FakeIP 关仍计算直连 IP 段）；core 新增 `TestMihomoRulesPolicyDirectCIDRs`（GEOIP,lan 排除规则）。core 全量、backend 改动包/kernelgen/cmd、Linux amd64/arm64 `go vet` 与交叉构建通过。
- 真机验证：`.5/.6` 切 mihomo 用共同派生档案跑 A~F 六组（A 仅 IP+FakeIP 关+autoRedirect、B 仅 IP+FakeIP 开、C 混域名+FakeIP 关、D 纯 TUN+FakeIP 关、E directBypass 关、F split 关）：原版 `.5` 与自研 `.6` 的 `firstLayer.directIpBypassCount/entryMode/nativeBypass/sourceScopedFallback`、`mihomo.yaml.rules`、`rule-providers` 全部一致（DNS 上游条目仅因两机 system DNS 223.5.5.5 vs 119.29.29.29 差异；provider 文件路径哈希一致；`mihomoDirect` 为既有未实现字段，不属本项）。测试后两机切回 sing-box、恢复基线档案：两机 profile GET 原始响应逐字节一致（.5 8794 字节/.6 8521 字节），`.6` config/meta/entry nft 与 item4-baseline 完全一致（meta 0 差异），`.5` config/nft 与基线一致、meta 仅 `directHostCidrs` 为运行期 DNS 解析差异；`.6` 部署最终 `openbox-panel`（sha256 `3d407cdf…`）、`openbox-core`（buildID `f4bd1d5d…`，sha256 `4b71f151…`）与最新 `panel/dist`，两机 sing-box 运行中、`pendingRestart=false`；`.6` selections 存储已恢复基线。

## 2026-12-23 v0.1.512～513 订阅/节点事务化保存与刷新并发保护（追加）

- 存储事务：`store.Store.SaveMany` 在同一个 SQLite 事务内写多个 key（先全部序列化、按排好序的 key 加锁、失败整体回滚，提交成功后才按 key 排序触发 `OnChange`）；新增 `store/sqlite_test.go` 触发器失败回滚用例。`subs.Service.persist` 与 `Delete` 改为一次写 `nodes` + `subscriptions`，事务失败不再留下半截订阅/节点并返回错误；`Restore` 走同一事务并在成功后使在途刷新失效；`Delete` 的登录会话清理移到事务成功之后。
- 刷新并发保护：新增 `internal/subs/refreshguard.go`（按订阅 id 的刷新代际 `refreshGen` 与非刷新修改序号 `modSeq`，`beginRefresh/refreshIsStale/bumpRefresh/bumpAllRefreshes/modSeqOf/bumpMod`）；`Refresh`/需重新拉取的 `Update` 在全局写锁外拉取，提交锁内先查代际再检查是否被非刷新修改：旧刷新返回 `ErrRefreshSuperseded`（HTTP 409 `subscription was refreshed by a newer request`），刷新期间被改名等修改返回 `ErrModifiedWhileRefreshing`（HTTP 400 `subscription was modified while refreshing; refresh it again`）；并发来源更新遇到纯元数据修改时把本次输入盖到最新记录并保留别人的改名/开关；`Update` 无重新拉取时保持单锁快路径；`nodeOrder` 并发加载加锁保护；调度器遇到过期刷新记录 `[schedule] subscription <id> superseded by a newer refresh` 并跳过重试；API `errStatus` 映射 409/400。
- 单测：新增 `TestSaveManyAtomicAndOnChange`（成功通知顺序 + 触发器失败两键回滚）、`TestRefreshStaleResponseDiscarded`、`TestRefreshModifiedWhileRefreshing`、`TestUpdateRebuildGuardAndMerge`（并发来源更新与改名、两条联网更新取代）、`TestSubsPersistTransactionalRollback`（Update/Delete 写 subscriptions 失败时回滚 nodes 与记录）、`TestErrStatusRefreshGuard`。`go test ./internal/subs ./internal/api/subscriptions ./internal/store ./internal/backup ./internal/hotapply`、`go vet`、linux/amd64 与 arm64 `go vet`/交叉构建通过。
- 真机验证：在两机临时起延迟订阅源（192.168.2.6:18080，测完已清进程与 /tmp 文件）对比 `.5` v0.1.526 与 `.6`：① 同时两条刷新（慢 A 1500ms / 快 B 100ms）均 A=409 `subscription was refreshed by a newer request`、B=200，服务端日志显示两次拉取并发；② 刷新进行中 PATCH 改名：刷新=400 `subscription was modified while refreshing; refresh it again`、改名=200，最终保留改名与旧节点；③ 慢的来源更新并发改名：两次 PATCH 均 200，最终保留各自改动（新名字、新来源、新节点）。两机 profile 原始响应逐字节回到基线（.5 8794/.6 8521 字节），订阅列表与测试前快照逐字节一致，config/entry nft 与基线一致，meta 忽略 generatedAt/restartSnapshot 与基线一致，sing-box 运行中、`pendingRestart=false`；`.6` 部署最终 `openbox-panel`（sha256 `1c2778e6…`）。

## 2026-12-23 v0.1.514 备份恢复单事务与写库失败错误治理（追加）

- 存储事务：`internal/store` 新增 `Backend` 接口与 `Tx`（`Store.BeginTx()` 单连接 `BEGIN IMMEDIATE`，事务内支持 `Load/Save/Update/SaveMany/Delete/Raw*/ReplaceRawPrefix/SettingRaw/PutSettingRaw/DeleteSettingRaw`，读得到本事务写入；`writeGate` 让事务独占普通读写、普通读写仍可并发，事务期间普通访问等待且不会用旧快照覆盖；`Commit` 成功后才按 key 排序触发 `OnChange`，失败/回滚不通知；新增 `store/tx_test.go` 覆盖提交通知、触发器失败全量回滚、并发写排队）。
- 备份导入单事务：`backup.Service.Store` 接入后 `Import` 所有写入共享一个 `store.Tx`：`profile.ReplaceTx`（保留名快照不在事务内回读）、`subs.RestoreTx`/`CatalogTx`/`RestoreCommitted`、`subshare.ReplaceTx`、`nodegroups.RestoreTx`（按事务内恢复后的档案与订阅节点重算节点清单/站点集名）、`storage.Panel.ReplaceSettingsTx`/`SetBackgroundImageTx`（`config/*` 行替换、旧 `web-settings` 聚合行迁移、密码键保留、背景图同一事务）、`contentfilter.RestoreBackupTx`；任一步失败整份回滚并返回带「已全部回滚」的 `PartialError`，提交后才恢复订阅长轮询唤醒；`import_tx_test.go` 用覆盖全部数据种类的真实服务 + SQLite 触发器让最后一步背景图失败，验证导出、原始设置行、内容过滤与 `OnChange` 均未变化，去掉触发器后导入成功并通知。
- 写库失败错误治理：移除所有静默 `_ =` 落库——`auth.persist`/`Reset` 改为事务写密码哈希与官方两行（失败回滚，错误文案对齐「加密保存登录密码失败」「保存登录密码失败」）；`subs.Delete` 把订阅/节点与登录凭据删除放进同一事务（凭据删除失败回滚订阅，`dropSession` 返回错误）；`dnsfilter.MarkApplied` 与 upstats 更新返回错误、`apply` 出错路径落盘失败也返回错误；`clientapp.RotateClientConfig` 换码与清除设备合并为一次 `Store.Update`、`ConfigByToken` 与 `Rotate` 写库失败返回错误；`bandwidth.saveHistoryLocked` 失败写入 `lastError`；`system.DNSTakeover.saveQueryLogRecord` 返回错误；`traffic.Store.Record` 保存直连出站名失败返回错误且不更新已保存内存值；`profile.repairLegacyDefaults`、`nodegroups` 默认组落地失败改为日志告警；`panelseed.Repair` 读取失败返回错误。补充 `dnsfilter`/`subs`/`bandwidth`/`clientapp` 写库失败单测。
- 验证：`go vet ./...` 通过；改动相关包全部测试通过（全量 `go test ./...` 仅 `internal/mihomo` 既有 Windows 路径/权限用例与 `internal/nsprobe` 既有 Windows 错误文案差异失败，与本次改动无关）；linux amd64/arm64 交叉构建通过（`.6` 部署 amd64 sha256 `6ff18d7e…`）。真机 `.5`（526）与 `.6` 对比：各自用本机导出备份后改 `testUrl`/`theme-mode`/新增 `config/tx514-test`/背景图/订阅名成功导入（响应结构计数一致、导出反映修改），非法文件 400 且数据不变，再导入原始备份恢复一致；测后两机停面板恢复测试前 SQLite 备份并重启，导出备份与基线逐字节一致、`profile` 长度 8794/8521、内核运行中、`pendingRestart=false`。


## 2026-12-23 v0.1.517 API 密钥与权限组管理页签（追加）

- 后端:新增 `internal/apikeys`(服务/存储/封存/中间件/HTTP 接口/测试),实现 `/api/openbox/api-key-groups` GET/POST/PATCH/DELETE、`/api/openbox/api-keys` GET/POST/PATCH/DELETE、`{id}/reveal`、`{id}/rotate`、`disable-all`、`audit` 全部 v0.1.526 契约;16 模块权限元数据与读写矩阵校验、32 组/32 密钥上限、`obk_` 密钥前缀与 `.api-key-seal` 本地 AES-GCM 封存、usage 计数、持久化 300 条审计与内存拒绝遥测、活跃流撤销。中间件按 Bearer 鉴权、scope 路由表校验与硬禁止路由;client-config 对 API Key 脱敏;diagnostics 增加 apiKeys 摘要;改密码支持 `disableAllApiKeys`/`disabledApiKeys`;主程序新增 `openbox-panel api-key disable-all`(运行中发 SIGUSR1 断开活跃流,输出 `disabled=N signaled=M`),open-box 脚本透传该子命令。
- 前端:设置页新增「API」页签(位于 DNS 与前端面板之间),新增 `ApiKeysPage.vue`、权限选择器、权限组/API Key 表单、明文结果弹窗、操作审计卡与 `api/apiKeys.ts`;三语补齐 apiKeys* 等 129 键(对齐上游 526 取值),改密码弹窗显示活跃 API Key 数量与「同时停用全部 API Key」复选框;i18n 类型支持两层嵌套对象。
- 验证:`go vet ./...`、相关后端包测试(apikeys/api/auth/clientapp/diagnostics/cmd)通过;前端 `npm run type-check`、`npm run build`(629 gz)通过;amd64/arm64 交叉构建通过。真机 `.5`(526) vs `.6`:接口字段/状态码/错误码/审计/拒绝遥测对比一致,API Key 请求 `/api/health` 200、`/api/openbox/profile` 按 scope 403/200、`/api/openbox/api-keys` 403 `ROUTE_HARD_BLOCKED`、client-config 脱敏、CLI `disabled=1 signaled=1`、改密同时停用返回 `disabledApiKeys=1`;Edge 无头浏览器实测 API 页签建组/建密钥/明文/隐藏/编辑/启停/轮换/删除/审计/拒绝遥测全链路 0 控制台错误。测后两机恢复 SQLite 基线,备份导出与基线一致、profile 长度 8794/8521、`pendingRestart=false`。

## 2026-12-23 v0.1.526 API 密钥缺口补齐（追加）

- 封存与凭据：新增通用 `internal/secretseal`；API Key 密文 AAD 对齐为 `openbox-api-key-v1:<keyID>`，区分 409 `SEAL_KEY_MISSING`/`SEAL_KEY_MISMATCH` 及上游文案；共享服务器密码/混淆口令改为 `.server-secret-seal` 本机 AES-GCM 封存（AAD `openbox-server:<id>:password|obfs`，存储字段 `passwordSealed`/`obfsSealed`），profile 读取尽力解封、reveal 严格解封，PUT 支持脱敏占位（hasPassword/passwordMask/hasObfs/obfsMask）保持旧密文与 clearPassword/clearObfs；profile GET/PUT 响应按 `****` 规则脱敏（长度>4 保留首尾字符），新增 `POST /api/openbox/servers/{id}/reveal`（Web 会话 + 同源 CSRF，API Key 硬禁止，记 `server_secret_revealed` 审计）。
- 限流与活跃流：实现每 Key 令牌桶（容量 30、2 token/s）、17 条重型路由每 Key 10s 滑动窗口 2 次（先于 scope 检查）、无效凭据按 IP 15 分钟 20 次锁定（429 `API_KEY_RATE_LIMITED` + `Retry-After`/`retryAfter`）；查询参数 `api_key`/`apikey` 任意值与 `token=obk_*` 一律 401 `API_KEY_QUERY_FORBIDDEN`；支持 `X-API-Key` 与 Bearer 优先级。活跃流只登记订阅更新长轮询，每 Key 上限 4 条（超限 429 `API Key 订阅更新长轮询连接数已达上限` retryAfter=5），停用/轮换/删除/到期变更以 401 `API_KEY_DISABLED`「API Key 已被停用或吊销」中断，权限/权限组变更以 403 `SCOPE_DENIED`「API Key 权限已变更，订阅更新连接已中断」中断。
- 鉴权/校验/审计：修正完整路由 scope 矩阵与硬禁止列表（client-config/file|rotate 允许 client_apps:write；dns-filter/preview、node-share、rulesets import/preview、kernel switch preflight、port-check、node-info 等按实测；rulesets/check|raw|refresh-status、reveal、share-codes 等硬禁）；新增 `/api/open/whoami`、`/api/open/manifest`、`/api/open/logs/recent`；profile PUT 字段级权限（未知/仅管理员字段也拒绝，403 带 `deniedFields` 与非空 `requiredScopes`，成功 `api_write.fields` 记录输入顶层字段）；API Key 管理变更与 server reveal 强制同源 CSRF（Sec-Fetch-Site/Origin/Referer，Cookie 鉴权先于 CSRF）；审计 `api_denied` 相同事件去重、`key_updated` detail 固定 `enabled=<bool> revokedStreams=N`、`key_deleted` 只带 groupId 不带 groupName，审计查询多词 AND（keyId/状态码/fields/detail 等）、pageSize 上限 100、非法 source 400；全部输入边界、重复名大小写不敏感、32 组/32 Key 上限、所选权限组不存在、错误文案对齐；密码保护关闭时管理写接口 403 `ACCESS_PASSWORD_DISABLED`、列表 `passwordAuthEnabled:false`，auth status/login/守卫按上游禁用保护行为（enabled:false, authenticated:true, passwordSet:true）。
- 备份/客户端配套：API Key 导出含共享服务器/订阅登录明文凭据的备份时 403 `SCOPE_DENIED`，提示传 `servers=0`/`subscriptions=0`；面板共享服务器编辑/复制链接/客户端分享码在密码脱敏后自动调用 reveal；`PasswordInput` 支持 masked+reveal，`DialogWrapper` 增加顶层 Esc 关闭与 Tab 焦点循环。
- 前端：API 页签按上游 526 DOM 重构——权限组使用 CollapseCard（标题计数/帮助/新建、单列行 Shield 图标/模式/绑定数/读写计数/描述/aria-label「名称: 编辑/删除」且绑定中删除禁用）；Key 卡样式/徽标/到期格式/35 点掩码显示/角色与 aria（启用开关、查看明文、复制、编辑、轮换、删除）；权限矩阵选择器（读/写分栏计数、全选/反选/不选、role=table/rowheader/aria-describedby、仅读/敏感/高危标记）；组/Key 弹窗（max-w-3xl、api-key-* id、预设下拉、有效期 v-segmented 单选组、底部提示/按钮）；密钥明文弹窗（默认明文、掩码切换、复制/关闭按钮）；操作审计卡（section.card、v-segmented 页签、筛选表单、app-plain-table、事件 badge 颜色映射、分页在 tabpanel 外）；帮助弹窗（DialogWrapper + 关闭按钮）。新增 `copy`、`serverShareLinkMasked`、`serverSecretSealUnavailable` 三语键，`apiKeysModules.subscriptions.desc` 去掉多 WAN 出口配置并同步 `verify-i18n.py` 例外 H（MISSING_PREFIXES/VALUE_DIFF_OK）。
- 测试/验证：`go vet ./...` 通过；受影响后端包全部测试通过，全量 `go test ./...` 仅既有的 Windows `internal/mihomo`/`internal/nsprobe` 路径/文案用例失败；前端 `npm run type-check`、`npm run build`（630 gz）通过。真机 `.5/.6`：API 缺口脚本 101 项仅剩 heavy retryAfter 实际耗时差、随机 ID 键名与设备 meta 版本（.6 为 v1.1.554、上游 .5 为 v0.1.526）三处预期差异；共享服务器脱敏/reveal/占位写回/清理/备份限制 23 项 0 差异；活跃流/撤销 17 项 0 差异；关闭密码保护 15 项 0 差异；双向封存兼容（.5 写的 API Key/共享服务器密文 .6 可解，.6 写的 .5 可解）、.6 缺/错封存 409 文案与 .5 一致；open-box wrapper `api-key disable-all` 实测 `disabled=1 signaled=1`；Edge 无头 DOM 对比权限组展开、帮助、组/Key 新建与编辑、明文弹窗与关键卡片/审计卡结构，除例外 H 文案外无结构差异；测后两机恢复 SQLite 基线，profile 8794/8521、`pendingRestart=false`。

## 2026-12-23 v0.1.516～517 双内核热更新/切换的选择一致性与原子回滚（追加）

- 范围：对齐 v0.1.516/517 中双内核热更新、切换、部署的选择迁移竞态、选择被并发写覆盖、异常回滚与 Fail-Open 防护；不含 1b 的单跳故障转移逻辑目标与多节点并发切换边界。
- 选择存储事务：新增 `SelectionsPendingKey`（`selections-pending`）；`mihomo.SelectionsStore` 增加 `GetPending/Effective/SetPending/SetPendingOverride/ClearPending/SetChoice/SnapshotForHotApply/CommitHotApply/RenameGroups`，基于 `store.BeginTx` 在同一 SQLite 事务内读写快照与待生效选择；提交只覆盖当前快照仍等于 `Base` 的键，不复活并发改名/删除的旧键，已消费项按最终快照清理，较新的待生效选择保留；`SetChoice` 在控制接口切换成功后原子写入快照与同值待生效项，立即持久化同时保护进行中的热更新不覆盖；损坏 JSON 时 `SnapshotForHotApply` 严格报错、`Get/GetPending` 仍容错为空。`RenameGroups` 同时迁移快照与待生效选择，沿用「新名已有值不覆盖、支持链式改名」。
- 选择迁移与默认写回：新增 `internal/selectors`（`ParseSingBox/ParseMihomo/ParseProxyNow/Migrate`），热更新/部署生效后按新配置的 selector 成员表核对并恢复仍有效的选择（`PUT /proxies/<组>`，mihomo 配置内置成员统一换算为 `DIRECT/REJECT`），失败时把已切换的组回滚回迁移前；`profile.Service` 新增 `PersistSelectionDefaults`（把选择写回 `routing.policies[].default`、`routing.fallbackDefault`，内置直连/拒绝折回 `direct/block`，一次存储锁内完成且无变化不落库）与 `RenameGroupReferences`（组改名时一次事务迁移 policies 默认出口、fallbackDefault、clientRoutes.outbound）；主程序组改名回调改为原子迁移选择与档案引用，不再先读后写 `Patch`。提交后写回默认出口使用事务提交后的最终有效选择（快照+待生效，不再使用可能被并发淘汰的旧 `applied`）。待重启指纹接入 core `routingFingerprint`（忽略 `default/fallbackDefault/notes/note`）并把明细口径版本升到 v3（旧记录由 `AdoptBaseline` 重记），只改默认出口不再误报 `route/routing_policies`，与 `.5` 一致。
- 热更新与部署原子提交：`hotapply.SingBoxSwap` / `MihomoSwap`、`singbox.Deployer`、`mihomo.Deployer`、`kernelswitch.SwitchDeps` 增加 `SnapshotSelections/CommitSelections`（后者可带 `MigrateSelections`）钩子：构建前取基线、成功后迁移并提交，失败/取消/回滚不提交；单测覆盖成功提交、无变化时提交待生效选择、提交/迁移失败回滚、快照损坏提前失败。热更新写配置失败、提交失败、迁移失败或写节点直连规则集失败时，sing-box 用反向出站计划回滚内核并恢复旧配置，mihomo 用旧配置重新 reload 并恢复盘上文件，回滚不成功标记 `RollbackFailed` 暴露 Fail-Open 风险；`SyncPlan` 只在成功且提交完成后执行。
- 切换与并发保护：`kernelswitch.Engine` 增加 `switchMu` 串行化切换；`Switch` 在开始、预检后、写文件后、停旧内核前后、写 kernel 文件后检查取消，失败/取消时使用 `context.WithoutCancel`+超时完成文件恢复、重启原内核并重新对齐 DNS 接管（修复原来回滚后 DNS 停在撤销状态的问题）；切换成功后即使请求取消也完成 DNS 对齐与选择提交。`controllerproxy.Handler` 新增 `OnSelectorSwitch` 钩子，仅在 `PUT /api/controller/proxies/<组>` 返回 2xx 且 body 含合法 `name` 时回调；主程序回调里 `SetChoice` 立即写快照并保留同值待生效保护、立即 `PersistSelectionDefaults` 写回默认出口并触发 `hotSvc.Request()`，下一轮热更新迁移并消费待生效项。`gen.WithSelections`、`kernelgen.LiveSelections/Selections`、DNS 转发计划与 clientbuild 快照均改为读取「快照 + 待生效选择」有效视图。
- 测试/验证：新增 `mihomo/selection_overrides_test.go`、`profile/selection_sync_test.go`、`selectors/selectors_test.go`、`hotapply/selection_commit_test.go`、`controllerproxy/selector_hook_test.go`、`singbox/selection_commit_test.go`、`singbox/pending_routing_fp_test.go`、`mihomo/selection_commit_deploy_test.go`、`kernelswitch/switch_cancel_test.go`；`go vet ./...`、受影响包测试、linux/amd64 + linux/arm64 交叉构建通过；全量 `go test ./...` 仅既有 Windows `internal/mihomo`/`internal/nsprobe` 用例失败。真机 `.5`（v0.1.526）/.6（新二进制 linux/amd64 sha256 `760c8a11…`）：控制接口选择切换矩阵 14 项（初始态、无效成员 400 同文案且不改状态、`所有-手动`→`拒绝`→`直连`、1.7s 热更新重叠并发切换、80ms 连切三次）外部字段（kernel now、档案默认出口 `所有-手动/block/direct`、`selections` 快照、`selections-pending` 清空、`pendingRestart=false`）0 差异；组改名 `所有-手动`→`所有-手动-p0a`→改名回滚在两机均验证 `renamed`、快照键迁移、档案 policies 默认出口迁移、内核新 selector 保留选择、编辑后恢复且无孤儿键/待生效残留；`.6` 切 mihomo 内核验证 `REJECT/DIRECT` 选择切换、默认出口映射、重叠并发不回到旧选择后切回 sing-box。测后两机恢复基线（旧二进制 `b570b1f4…`/`f4b0a13d…`、SQLite/配置 etc tar、缓存后状态）：两机 profile GET 与基线逐字节一致（.5 8794 字符/8990 字节、.6 8521 字符/8717 字节）、`selections`/`selections-pending`/raw profile 与基线一致、8 个 etc 产物 sha256 全部一致、sing-box 运行中、`pendingRestart=false`。

## 2026-12-23 v0.1.516～517 故障转移逻辑目标解析与多节点并发切换边界（追加）

- 范围：对齐 v0.1.516/517 中单跳故障转移逻辑目标解析、mihomo 切换持久化与失败连接清理、多节点页签/派生组一致性、运行状态落盘清理、手动切换与内部保留出站保护、并发切换与旧轮次原子性；A~H 有意例外未动。
- 逻辑目标与拒绝解析：`internal/failover/target.go` 统一 `laneTargetRef/laneNow/firstPassingNode/resolveRejectTag`，plan 校验父组/ref/subTag/rejectTag/proxy 缺失为 `parent-missing`/`kernel-mismatch`，消除缺 ref 的 nil 解引用；mihomo 内核下把计划里的内置拒绝名（如「拒绝」）解析为父 selector 实际成员 `REJECT`（sing-box 保持 `拒绝`/`__fo:reject`），全失败切换目标与恢复判断使用同一逻辑目标；空页签/派生组 `derived`/`uf:` 不落状态、不误切换。
- 并发与旧轮次边界：`Manager.switchMu` 串行化 `SetPlan/Refresh/Recheck/CancelForTags/RefreshForTags` 与 `Select + 读回`；旧轮次在决策后/切换前/收尾都必须通过组身份 + `seq` 校验，换计划或作废后不再 Select、不写新状态；切换读回不一致保留旧 currentLane/lastSwitch 并记错误；读回失败不持久化。`CancelForTags/RefreshForTags` 按组 tag/rejectTag/ref/subTag/valid/members 命中，取消原因「节点出口已切换」，后者立即排一轮 `manualRecheckAt=now` 强制复查。
- 内部保留出站与手动页签：`controllerproxy` 在转发前拦截 `__fo:`/`__uf:`/`__ob:` 的 PUT，403 `{"message":"不允许直接切换内部保留出站"}`（`Cache-Control: no-store`）且不转发、不触发任何回调；仅 `failover.Manager.IsManualLane`（计划中 `mode=selector` 且 `subTag` 匹配）放行。转发前 `OnSelectorSwitchBefore` 调 `CancelForTags`，2xx 后调 `OnSelectorSwitch`（现有 SetChoice/默认出口/热更新）并由主程序 `RefreshForTags`。
- 状态落盘与恢复：按 `openbox/failover-state` 落盘 `{groups:{id:{laneId,at,lastSwitch,laneOrder,reorder}}}`，`NewManager` 读盘、`SetPlan` 恢复 `currentLane/currentSince/lastSwitch/order-unknown/priority-changed` 并清理已移除组/派生组状态；写前做脏比对跳过同内容重复写，写失败只记 `[failover] 状态写不进去:` 不阻断调度；派生组（`derived`/`uf:`）不落盘。
- mihomo 持久化与断连清理：`switchTo` 读回成功后对非内部前缀目标持久化：mihomo 调 `mihomo.PersistFailoverSelection`（重排 `mihomo.yaml` 对应 select 组首位并汇总 selections 更新）与 `SelectionsStore.MergeSnapshot`；其它内核通过 `PersistSelection` 合并 selections 快照（内部 `__fo:`/`__uf:` 目标跳过）；持久化失败只记日志不回滚切换。mihomo 切换成功后异步 POST `/openbox/failover/connections`（3 次重试、间隔 1s、总超时 30s，参数 group/previous/selected/url/expected/maxAgeMS/reason，lane-failed 省略 reason），失败只记 `[failover] ... 断开故障连接重试耗尽:`。`ClashKernel.Control` 支持双内核动态控制接口解析，新增 `singbox.KernelSelectAt/KernelReselectAt`。
- 真机暴露并顺带修复：`profile.Service.PersistSelectionDefaults/RenameGroupReferences` 改用新增 `store.Store/Tx.UpdateIfChanged`，无变化不写库/不触发 `OnChange`（此前 `store.Update` 恒写原样 profile，导致热更新自激循环、持续磁盘写放大并重置故障转移选择）；热更新 sing-box/mihomo 配置无变化且无 `selections-pending` 时跳过选择迁移与提交（有待生效选择仍提交，旧调用方无快照信息保持提交），`migrateSelectionsFor` 改为旧快照 < 实时/本次 applied < 待生效 pend，避免部署/重启时旧快照把刚切的选择改回去。
- 测试/验证：新增 `failover/tags|state|connections|switch|target|concurrency|kernel_control_test.go`、`controllerproxy/selector_guard_test.go`、`mihomo/failover_persist_test.go`、`store/update_if_changed_test.go`，并补充 hotapply/profile 回归用例；`go vet ./...`、双架构交叉构建、受影响包测试通过，全量测试仅既有 Windows `internal/mihomo`/`internal/nsprobe` 失败。真机 `.5`（v0.1.526）/.6（最终 linux/amd64 sha256 `ad71b4ad…`）：临时加入单节点/自动 urltest/手动 selector 三个 failover 组（含 127.0.0.1 坏节点）后，强制自动切换（单节点→健康节点、urltest→子组）、`openbox/failover-state` 落盘与面板重启恢复、页签重排 `priority-changed` 落盘/重启、手动页签切换、recheck 进行中父组手动切换、内部 tag 403（`__fo:` 自动/拒绝、`__uf:`、`__ob:`）与 selections 快照持久化两机外部字段全部 SAME（DIFF_COUNT 0）；`.6` 切 mihomo 验证计划「拒绝」→`REJECT` 解析、mihomo.yaml 首位重排 + selections 合并（断连清理无重试耗尽日志）、mihomo 内核重启后选择保持、多节点内部子组切换不误写快照后切回 sing-box。测后两机完整恢复基线（旧二进制 `b570b1f4…`/`f4b0a13d…`、停止内核后还原 SQLite/etc tar、重启内核与面板）：profile GET 与基线逐字节一致（8794/8521 字符）、selections/pending/failover-state/profile DB 行与基线一致、.5 9 个 / .6 11 个 etc 产物 sha256 全部一致、failover 状态 groups 0、sing-box 运行中、`pendingRestart=false`。

## 2026-12-23 v0.1.516 DNS 接管/入口规则/热切换取消原子回滚（P0-2）

- DNS 接管：`system.DNSTakeover` 新增 `Snapshot`（UCI `server/noresolv` + `dnsmasq-backup.txt`/`dnsmasq-takeover.txt`/`dnsmasq-forward.conf`/`open-box.conf`/`dnsmasq-query-log.failed` 全文）；`ApplyWith` 任一步失败自动恢复整份快照并 `uci -q revert dhcp`，`dnssync.Coordinator.Snapshot` 透传给内核切换/热更新。
- 防火墙与部署：`system.Services.ApplyFirewall` 中途失败撤销暂存 uci、恢复旧 `firewall-startup.conf`（uci `set` 非 0 退出码按失败处理）；sing-box 配置与入口成对回滚，`RecordFirstLayer` 失败走直连回滚；mihomo `WriteArtifacts` 文件级全有或全无，启动失败恢复原配置/入口/router-kernel/dnsmasq 标记/伴随文件及 DNS 快照；热更新入口/DNS 失败同样回滚。
- 过渡防泄露：新增 `system.DNSTransitionGuard`（hijack 模式生成 `table inet openbox_dns_transition`，`nft -c -f` 预检后安装、脱离取消清理，放行 LAN 内网目的与 bypass 终端），接入部署、内核切换与 `dnsGuard` 预检。
- 入口在线应用：新增 `system.ApplyEntryBypassWithText`（一次 nft 事务替换 `inet openbox` 入口链并保留 `dns_out`/`terminal_dns_*` 守卫链，再原子写文件）；`FlipSyncer` 与 hotapply 支持入口、DNS 转发在线更新及 flags/入口/DNS/meta 快照回滚、失败后重试。
- 单测新增：DNS 接管提交/重启/写失败回滚与快照恢复、防火墙失败撤销/startup 恢复、DNS 过渡规则/检查/清理/取消防泄露、入口在线应用成功/失败/清空、mihomo `WriteArtifacts` 文件级回滚、hotapply sing-box/mihomo 入口+DNS 失败回滚。`go vet ./...`、linux amd64/arm64 交叉构建、受影响包测试通过（mihomo 全量仅既有 Windows 用例失败）。真机 `.5/.6` 对照尚未执行（需另行批准临时修改）。

### 真机对照与补充修复（2026-12-24）
- 真机 `.5(v0.1.526)/.6(main 新二进制)` 对照发现并修复 3 个问题：① `InitdDNSState.Prepare` 只改顶层 `dnsMode`，meta 里 `firstLayer.dnsMode/restartSnapshot.dnsMode` 仍为旧 `dnsmasq`，从 dnsmasq 切 hijack 重启内核时 init 脚本误判回 dnsmasq 并重新接管；现三处同步更新。② domains 模式保留用户基线 `noresolv`（不再强制写 1），与 462/526 一致。③ 热更新入口旁路后 `bypassPorts` 仍报待重启且 changed=0；新增 `Applied.RecordEntry` 仅清除被入口在线应用覆盖的明细，sing-box/mihomo hotapply 的 changed 计入入口变更。
- 真机对照结果：两机 baseline 正常部署（dnsmasq 模式）、切 hijack 后部署（DNS 接管撤销/备份状态清理/过渡守卫表 `openbox_dns_transition` 检查与清理，结束后无残留）、`/kernel/switch/preflight` 的 `dnsGuard` passed、`bypassPorts=18080` 热更新（内核 PID 不变、entry-bypass.nft 与 live `inet openbox` 立即出现/移除 8 条规则、pendingRestart=false、applied.changed=1）、切回 dnsmasq 部署均符合预期；.5/.6 唯一数据差异是 .6 基线自带 `noresolv=1`（按基线保留）。
- 测后两机已恢复基线：旧二进制 sha 一致（b570b1f4…/f4b0a13d…）、profile 逐字节一致（8794/8521）、etc tar 11/9 个文件 sha 全部一致、data 的 firewall-startup/dnsmasq 文件 sha 一致、service running + autostart true + pendingRestart=false + failover groups 0、无 NFD 残留表/临时 nft 文件；DB 除后台测速/延迟历史/client-app 3 个运行时键外 app_storage 全部一致（profile/selections/applied-config 等 SAME）。

## 2026-12-24 v0.1.514～517 目标分流解锁可靠性与双内核派生组（P0-3）

- 档案与校验：`unlockSchedule` 默认 `{"intervalDays":3,"startHour":4}`；Profile 校验补齐 `unlockSchedule must be an object` / `intervalDays must be 1, 3, or 7` / `startHour must be an integer between 0 and 23`，`routing.policies[].unlockFilter`（13 个能力项：11 平台 + `netflix:full` / `netflix:originals`；大小写/空白规整、去重升序、最多 32 项、未知能力项、Netflix 两项互斥）、`unlockFilterMode`（仅 and/or，缺省 and 保存时省略）、`routing.custom` 与 fallback 拒绝字段；备份整体替换同样校验/规整；API Key manifest 的 `unlockSchedule` 与 routing 字段映射沿用。Profile 保存/读取对 `unlockFilter` 排序、模式归一。
- 解锁账本（`openbox/unlock-schedule-state`）：持久化节点/能力 token、平台状态（最近结论/地区/限流时间/次数/退避/NextRetryAt/关联 hold/BackoffPending/MissedPeriodic/HotApplyState/LastCompletedCycle/ScheduleKey）、运行元数据与去重计数；启动恢复并清扫过期 hold；旧 `node-unlock-cache`/`node-info-cache` 可迁移；单平台失败保留旧结论、全 failed 保留旧结论；同一节点指纹 token 可跨改名继承（`EffectiveTokensForFingerprint`）；`netflix:full` 同时具备 `netflix:originals` 能力。
- 批量探测与调度器：`nodeunlock.QueryPlatforms` 只探子集并绕过缓存；`Service.Query` 并发刷新去重；`UnlockBatchRunner` 提供 `filterFor429`、平台 429 指数退避、关联 hold、`NextBackoffWakeup`、节点间隔、并发去重/取消、全 failed 保留旧结论；`UnlockScheduler` 支持定时/增量补测（只探当前策略要求平台，如 `netflix:full -> netflix`）、`RunNow`/强制复测、missed periodic 记账与补测、退避到期唤醒、重启恢复、时钟回拨重算 nextRunAt、同轮次串行去重、热应用失败保留安全态并 30 秒重试；`Status` 字段与 526 对齐（`progress` 保留、`dedupedNodes`/`dedupedChecks` 为计划节点/节点×平台检查数、`hotApplyPending`/`hotApplyState`、策略 `policyId/status/logicalTarget/effectiveOutbound/filter/filterMode/matchedCount/totalCount/untestedCount/matchedNodes/untestedNodes/excludedManualLanes/updatedAt`；`inactive_builtin`/`inactive_manual`/`blocked_untested`/`blocked`/`active`）。
- 派生组与双内核：`unlockfilter.Plan` 解析策略默认出口为目标组（内置/手动组不参与，自动组按解锁能力过滤），按上游同一算法生成指纹（and=能力项 JSON，or=`{"mode":"or","tokens":[...]}`）；生成 `__uf:<组id>:<hash8>` 过滤克隆组（保留原 urltest/loadbalance 类型与参数）、每条策略单成员包装 selector `__uf:p:<策略id>`、无匹配时目标直接 `__uf:block`（sing-box block 出站 / mihomo select→REJECT，严格拒绝不放行直连），清理孤儿派生组/规则/成员；sing-box 与 mihomo 两侧规则/终端/目标覆写统一改指包装 selector。
- 热应用/部署/切换/选择快照：sing-box 热应用检测解锁策略规则结构变化返回 `ok:false, reason:"route", message:"目标分流解锁规则结构已变更，需要重启内核后生效"`（保留当前配置，调度器记录 lastError 并重试），部署/内核切换成功确认后清错；`__uf:` 内部组从选择迁移、快照/待生效与默认出口回写中剔除，修复部署后策略默认出口被旧快照改回直连的问题；核心 `routing.Policy` 纳入 `unlockFilter`/`unlockFilterMode` 并由 routingFingerprint 计算，`unlockSchedule` 不参与待重启指纹。
- API 与面板：新增 `GET /api/openbox/unlock-schedule/status`、`POST /api/openbox/unlock-schedule/run`（响应 `{"ok":true,"reason":"queued","started":true,"status":{...}}`）；`POST /api/openbox/node-info/{tag}/unlock` 经 `Service.Ledger` 写入账本并触发调度器热应用；面板目标分流编辑弹窗增加解锁能力多选与 and/or 模式控件，内核页新增解锁定时复测卡（间隔/开始时间/状态/进度/匹配数/限流 hold/立即复测），三语键补齐。
- 测试：新增 `unlockfilter/unlockfilter_test.go`、`nodeunlock/unlock_reliability_test.go`、`api/unlockschedule/unlockschedule_test.go`、`singbox/unlock_test.go`、`mihomo/unlock_test.go`、`mihomo/unlock_selection_test.go`、`profile/unlock_validate_test.go` 与 selectors 内部组用例；受影响后端包测试、核心 `internal/routing|config|mihomo`、`go vet ./...`、linux amd64/arm64 交叉构建、面板 vue-tsc/vite build 通过。
- 真机对照（`.5` 526 / `.6` 临时部署最终二进制，测后已恢复基线）：
  - 基线 status JSON 与 `.5` 逐字节一致；17 项 unlock 校验（含 Netflix 互斥、大小写/空白、32 项上限）与 Profile 规整结果两边一致。
  - 临时加入 `解锁对比` 策略：`inactive_builtin`/`inactive_manual`/`active`/`blocked_untested` 字段、`effectiveOutbound`、`matchedCount/totalCount/untestedCount/matchedNodes` 与 `.5` 一致（`netflix:full` 命中 12/17，节点列表一致，标签 `__uf:all-auto:fa2e2e83`，`or`/多能力标签一致）；自动增量复测、手动 `/run` 响应、结构变更错误文案、部署后 `hotApplyState=applied` 清错均验证。
  - `.6` 部署后 `config.json` 与 `.5` 结构一致：`__uf:all-auto:fa2e2e83` urltest 过滤克隆（12 节点与选项保留）、`__uf:p:unlock-probe-cmp` 包装 selector、规则 `unlock-test.invalid -> __uf:p:unlock-probe-cmp`、策略 selector 默认与 profile 默认仍为「所有-自动」；`openbox/selections` 不再含 `__uf:`；切 mihomo 后 `mihomo.yaml` 生成对应 url-test 克隆、包装 select 与 `DOMAIN,unlock-test.invalid,__uf:p:unlock-probe-cmp`，随后切回 sing-box。
  - 最终二进制 sha256：panel amd64 `1fee0282…`、arm64 `f9a8a32b…`；core amd64 `8dd0ef83…`、arm64 `3b63d641…`。恢复后 `.5/.6` profile 与基线逐字节一致（8794/8522）、面板/core 二进制与 hash 恢复、`panel/dist` 与 `/opt/open-box/etc`、SQLite、data 文件、uci 基线恢复，内核运行中 `pendingRestart=false`；`.6` 解锁调度接口回到基线 404、`.5` 保持 526 基线 200。
  - 说明：`pendingRestart.reasons` 沿用本仓既有 `["route"]` 口径（上游 526 为 `["dns","route","routing"]`），不影响错误文案与安全态；环境无 `gh`，CI 三绿无法在本机查询。

## 2026-12-24 v0.1.514 升级事务持久化/中断恢复与策略排序串行化

- 升级事务（`scripts/update.sh`，按 526 同块移植）：新增 `$INSTALL_ROOT/.update-tx/` 事务目录，原子写入阶段 `state`（`backing_up` → `swapping` → `verifying`），持久化 `components`、`old_version`、`swapped`、`new_only` 与 `initd-backup/`（`meta.json`、`update.sh`、`uninstall.sh`、`openbox`、`openbox-panel` 备份）；新增 `recover_interrupted_upgrade` 在预检 `detect_platform` 后、`check_installed`/版本判断前执行：识别事务状态或孤儿 `.old`（含纯 Go 安装退役 `node.old` 只清理不回滚特判），停运行中面板后恢复旧组件、清理 `new_only` 新增组件、还原 initd/meta/脚本备份并重启面板，失败保留现场与 `.old` 并中止，成功删除事务目录后继续升级；`rollback_components` 优先使用事务备份并在成功回滚后清理事务目录；swap 前先恢复/清理遗留 `.old` 再建事务备份，写入 `backing_up`/`swapping` 阶段与 `swapped`/`new_only` 日志；init 脚本安装后写 `verifying`；健康门增加 `meta.json` 可读含版本、SQLite 非空检查，成功后先删 `.update-tx` 提交点再删除 `.old`。`detect_platform` 同步设置 `INITD_DIR`/`INITD_SUFFIX`。除按既有例外 H 不引入 `openbox_clear_wan_rules` 调用外，事务相关代码块与 526 `update.sh` 逐字一致。
- 策略显示排序（面板）：`panel/src/store/openboxSiteSets.ts` 记录服务端已确认顺序（加载档案时同步），`saveSiteSetDisplayOrder` 改为 Promise 链串行 + 序号合并：立即乐观更新 UI，只让最新排队状态落盘，旧响应/旧失败不覆盖新状态；成功采纳服务端返回规整后的 `routing.displayOrder`，最新失败回滚到已确认顺序并抛错。`panel/src/components/proxies/PolicyDisplayOrder.vue` 在拖动保存与「按命中顺序」重置失败时把本地行列表恢复到 `effectiveSiteSetOrder` 并提示 `policyDisplayOrderSaveFailed`。
- 验证：`sh -n scripts/update.sh` 通过；本地隔离 shell 测试 6 项通过（`swapping` 恢复组件/initd/meta/脚本并停启面板、`verifying + new_only` 清理、无 state 孤儿 `.old` 恢复、Go 安装 `node.old` 清理分支（Windows 无执行位以等价 `-f` 变换验证分支逻辑）、恢复失败保留 `.old`/事务目录并中止、状态原子写）；对提取的事务/回滚/swap 块与 526 做文本 diff 一致（健康门仅少 1 行 WAN 清理调用）；面板真实 store 逻辑 Node 模拟 15 项通过（并发合并、串行、旧响应不覆盖、失败回滚/过期失败静默、服务端规整顺序采纳、加载规整），`vue-tsc` 与 `vite build` 通过。本项未修改 `.5/.6` 设备，两机维持上一项恢复后的基线。

## 2026-12-24 v0.1.515 订阅登录会话事务写库/节点重名顶替引用迁移/缓存隔离与静默写入失败

- 登录会话事务：`Login` 成功只把会话留在内存 pending（含加密密码），不再单独写库；`Create`/`Update`/`Refresh` 通过 `subs.persistTx` 在同一个 SQLite 事务里写 `subscriptions`/`nodes`、登录凭据 `openbox/subscription-login/<uuid>` 与本次重登得到的新授权/凭据，任一步失败整体回滚，提交后才更新内存会话缓存。`Update` 登录来源从关闭切到开启定期更新时在写事务内校验已存密码密文，缺失返回 526 原文「登录模式启用定期更新需要先填写密码并重新登录，以便本地保存用于自动刷新订阅链接」。
- 缓存隔离与降级：账号/节点元数据缓存改为按会话内容签名（URL/APIURL/UA/用户名/Authorization/密码密文）+ 登录修订号绑定，保存/重登/删除推进修订号并清缓存，过期并发请求的结果不能覆盖新会话；同会话并发元数据拉取去重。保留最近成功元数据供预览自动登录失败时降级（`自动登录失败（%s），已降级使用已有登录状态刷新`），刷新失败退回记录里上次订阅链接并返回 `自动登录失败（%s），已降级使用上次订阅链接刷新节点` / `站点登录刷新失败（%s），已降级使用上次订阅链接刷新节点`，两边都失败带 `；降级拉取上次订阅链接也失败:`；`Preview`/`SaveResult` 增加可选 `warning`。
- 重名顶替引用迁移：`subs.computeDisplacedRenames` 用节点稳定指纹（type/server/port/fields，不看 tag/region/rate）配对更新前后同一订阅节点；顶替场景旧 tag 指向新 tag 时，`migrateNodeReferencesTx` 在同一事务迁移 `selections`/`selections-pending` 选中值、节点组 `members` 与故障转移 `lanes[].members`、`profile` 的 `chainProxies[].upstream`/`routing.policies[].default`/`routing.fallbackDefault`/`routing.custom.tabs|rules[].outbound`/`clientRoutes[].outbound`/`servers[].outbound`（保留原始 JSON 其它字段与共享服务器封存字段）。迁移写入失败事务整体回滚。
- 静默写入失败与冲突文案：登录密码加密失败直接返回 `保存登录密码失败:%w`，预览失败清理不再写库只清 pending 内存；删除凭据先删库成功再清缓存，失败不静默。`nameConflict` 对齐 526 出站占用者清单与文案：保存/创建 `%s的节点「%s」和%s同名,没有保存。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字`；更新/刷新 `更新后的节点「%s」和%s同名,这次更新没有保存(旧节点照用)。请在这条订阅的改名规则里改掉这个名字,或者给%s换个名字`，占用者标签含节点组/链式代理/目标分流/兜底目标分流/内置出口，`Update` 重拉后也执行冲突检查。
- 验证：新增 `internal/subs/v515_test.go` 覆盖登录密码封存失败、pending 会话随 Create 回滚/重试、开启定期更新密码校验、重登缓存失效与预览/刷新降级文案、订阅写入失败回滚重登会话、重名映射与跨选择/组/档案原子迁移及回滚、冲突原文；受影响包 `go test ./internal/subs ./internal/api/subscriptions ./internal/api/latency ./internal/api/groups ./internal/api/configpreview ./internal/backup ./internal/profile ./internal/nodegroups ./internal/singbox ./internal/kernelgen ./internal/hotapply ./internal/kernelswitch` 通过（`internal/mihomo` 仅既有 Windows 路径/权限用例失败）；`go vet ./...`、Linux amd64/arm64 构建通过；未修改 `.5/.6`。
- 边界：未纳入 516 跨刷新持久身份追踪/序号漂移与手工改名保护；未新增 proxyOutbound/直连代理双缓存、预览节点/快照缓存（512）、登录凭据备份导出导入（517）；多 WAN/业务优选等 A~H 例外未动。

## 2026-12-24 v0.1.516 自动重命名序号漂移身份追踪与引用稳定

- 节点身份字段：`sub.Node` 新增 `AutoRenameBase`（`json:"autoRenameBase,omitempty"`）；`subs/rename.go` 的 `apply` 在自动模板改名且未手工 override、模板含 `{seq}` 时写入保留 `{seq}` 的模式（已代入 region/feature、订阅名前缀；关闭自动改名/手工改名/无 `{seq}` 模板为空，并清理旧值）；去重后缀 `-2/-3` 只加在最终 tag，不写进模式。备份导出/导入、节点存储、客户端 `source.nodes` 随 `sub.Node` 原样透传。
- 共享身份模块 `internal/nodeidentity`（对齐 526 `engine.NodeFingerprint` / `stripOneDedupeSuffix` / `dedupeTagRoot` / `matchesAutoRenameBase` / `computeIdentityRenamesBuckets` 语义）：连接指纹规范化类型/主机/端口/协议字段并排除名字/地区/倍率/订阅 id 与密码、UUID 等客户端凭据；按 `(subscriptionId, 指纹)` 分桶，桶内按 `originalTag` 优先、`autoRenameBase+{seq}`（含去重后缀剥离）匹配、精确同名/去重根兜底；手工改名节点不参与自动模式匹配，避免被新自动编号节点抢走/误配；返回旧 tag→新 tag 一步快照映射。
- 事务集成：`subs.Update` 慢路径与 `Refresh` 在提交锁内用修改前后**整份节点池**调用 `computePoolRenames`（不再只比较单订阅 before/after 的简单指纹贪心匹配），复用 515 `persistTx` 在同一 SQLite 事务迁移 `selections`/`selections-pending`、组 `members`/`lanes[].members`、档案 chainProxies/routing policies/fallbackDefault/custom tabs/rules/clientRoutes/servers 引用；失败整体回滚。
- 验证：新增 `internal/nodeidentity/identity_test.go`（去重后缀/根、模式匹配、指纹归一化/凭据无关、增节点序号漂移、同指纹重排按 originalTag、手工 override 防误配、跨订阅隔离、去重后缀漂移）及 `internal/subs/v516_test.go`（Refresh 序号漂移全引用与待生效选择同事务迁移、手工 override 引用不被新自动节点抢占、慢 Update 序号漂移迁移、JSON 字段往返）；`subs/rename_test.go` 增 `AutoRenameBase` 生成/清空/去重/前缀用例。受影响包 `go test`（nodeidentity/sub/subs/api subscriptions/latency/groups/configpreview/backup/profile/nodegroups/clientbuild/singbox/kernelgen/hotapply/kernelswitch）通过（`internal/mihomo` 仅既有 Windows 路径/权限用例失败）；`go vet ./...`、Linux amd64/arm64 构建通过；未修改 `.5/.6`。
- 边界：main 无独立 JS 引擎副本，契约由 `autoRenameBase` 字段格式与同算法向量保证；未引入 526 `proxyOutbound` remap（512 独立项）；未新增 HTTP 端点；其余 516 条目另项处理。

## 2026-12-24 v0.1.515 真机对照差异修正（追加）

- 差异（`.5` 526 vs `.6` 旧构建真机对照发现，测后已恢复两机基线）：`.5` 登录/预览 `account` 不带 `hasSavedPassword`，密码只在保存订阅且 `autoUpdate.enabled=true` 时加密封存，未开定期更新保存后再切换开启会被 400 拦下；旧 `.6` 登录即封存密码、登录/预览返回 `hasSavedPassword:true`，未开定期更新创建后还能直接开启。`.5` Preview 账号缓存过期且旧凭据失效时直接 400「站点登录已失效,请在登录页重新登录」，不自动重登也不降级；旧 `.6` 返回 200 降级元数据并带 warning。`.5` Refresh 有已存密码时先尝试自动重登，失败但现有会话仍可用时返回 `degraded:true` + `自动登录失败（…），已降级使用已有登录状态刷新`，再失败退回上次订阅链接；两边都失败的错误为 `<主错误>；降级拉取上次订阅链接也失败:…`（不含中间降级段）。`.5` 登录来源 Preview 带账号 `usage`（响应头无用量时回落账号用量）、账号 `at`、默认 UA `clash.meta/1.19.20`；Refresh 会把站点新订阅地址、账号/用量元数据写回记录（旧 `.6` 的 `usage` 为 null、URL 未更新）。
- 对齐：`loginSession` 新增仅内存 pending 明文 `Password`（`json:"-"`）；`Login` 不再封存密码也不提前创建 `login-secret`，只把 pending 会话留内存；`persistTx` 按写入记录 `autoUpdate.enabled` 在事务内走 `loginKeyTx`/`sealPasswordWithKey` 封存（失败 `保存登录密码失败:%w` 整事务回滚），未开定期更新则清掉明文不写密文；`saveLoginSessionInTx` 继续合并旧字段保留已有密文。`accountInfo` 不写 `hasSavedPassword`，`Account` 增 `at`（抓取毫秒时间戳）；`List` 按当前会话是否真有密文动态补 `hasSavedPassword:true`（存储记录与 `accountMap` 不固化该字段）。`Preview`/`PreviewNodes` 普通路径不自动重登不降级；新增 `loginResolvedRefresh`：30 秒缓存未命中且已有密文时先自动重登并强制拉账号元数据，失败退回现有登录状态拉元数据（成功带 warning + `Degraded:true`），再失败交 `rebuild` 降级上次订阅链接（按是否自动登录失败分 `自动登录失败`/`站点登录刷新失败` 文案；两边失败错误不拼中间降级段）。`resolved` 携账号 `usage` 兜底并随 `Create/Update/Refresh` 保存；`Refresh` 提交写回新 URL/URLs/URLEntries/Account/UserAgent/Usage。默认登录 UA/候选更新为 526 实测值；`installSessionInMemory` 对仅密码封存的 pending→保存签名变化保留并迁移账号缓存。
- 验证：更新/新增 `login_test.go`、`v515_test.go` 覆盖登录不封存与 `hasSavedPassword` 列表现算/Preview 不带、封存失败事务回滚与 pending 重试、Preview 不自动重登不降级、Refresh 自动重登写回 URL/用量/账号、已有会话降级告警与 `degraded:true`、无密文站点刷新失败分类、两边失败错误原文；受影响 12 个后端包 `go test` 通过（`internal/subs`、`api/subscriptions`、`api/latency`、`api/groups`、`api/configpreview`、`backup`、`profile`、`nodegroups`、`singbox`、`kernelgen`、`hotapply`、`kernelswitch`）、`GOOS=linux GOARCH=amd64 go vet ./...` 通过、Linux amd64/arm64 构建通过。
- 真机复验（2026-12-24，`.5` 526 / `.6` 临时部署 `9d44ba18…`，测后已恢复基线）：无 `autoUpdate` 创建时两边登录/列表均无 `hasSavedPassword`、PATCH 开启均 400 原文；开 `autoUpdate` 创建后两机登录/预览 `account` 均无该字段，默认 UA/`at`/`usage` 一致，列表带 `hasSavedPassword:true` + `at`/`usage`；Preview 缓存过期旧凭据失效均直接 400「站点登录已失效,请在登录页重新登录」；Refresh 自动重登两机均写回 `token=new`/用量/账号；已有会话降级两机均 `degraded:true` + `已降级使用已有登录状态刷新`；上次链接降级两机 warning/`degraded:true`/节点数一致；两边失败错误原文一致（无中间降级段）；`-no-auto` 场景两机 PATCH 开启均 400 且不写 `autoUpdate`。恢复后 `.5/.6` 面板 hash 为 `b570b1f4…`/`ee0d25ff…`，面板与内核运行中，API 备份与基线一致、`pendingRestart=false`，临时文件清理。仅假站点内部请求计数在账号接口失败路径存在差异（`.6` 非并行请求 `user/server/fetch`、两边失败少一次 `/sub` 请求），不影响响应字段、状态码和落盘结果。

## 2026-12-24 OpenWrt 离线安装包与安装/升级收尾（v0.1.514、v0.1.515，对齐 526）

- 差距（补齐前）：本地只有通用 `.tar.gz`，Release 不产 OpenWrt `.ipk/.apk`；`install.sh` 无 `--file` 离线安装、无 `OPENBOX_OFFLINE_DEPS` 跳过在线补齐、中断只清临时目录不杀下载子进程/不清理半成品且不退出；`update.sh` 下载子进程未跟踪/中断不杀、probe 分支缺少 `exit 130/143`、缺离线依赖分支；`uninstall.sh` 缺 `.update-tx` 清理、`OPENBOX_FROM_OPKG` 包卸载分支和 opkg/apk 登记清理。
- 对齐：新增 `backend/packaging/openwrtpkg`（Go 打包器，嵌入 `hooks/{preinst,postinst,prerm,predeinstall}.sh.tmpl`）：按本仓暂存目录生成 `open-box-<ver>-openwrt-<x64|arm64>.{ipk,apk}` 与各自 `.sha256`；`.ipk` 为 gzip tar（`debian-binary`/`control.tar.gz`/`data.tar.gz`，control 含 control/preinst/postinst/prerm）；`.apk` 为 control+data 两段 gzip 流（`.PKGINFO`/`.pre-install`/`.pre-upgrade`/`.post-install`/`.post-upgrade`/`.pre-deinstall`，数据文件带 `APK-TOOLS.checksum.SHA1` pax 记录，`datahash` 为 data gzip 流 SHA256）；数据映射 `/opt/open-box/**`、`etc/init.d/{openbox,openbox-panel}`、`/usr/bin/open-box` 软链接、LuCI 视图/menu/ACL；钩子实现架构/内存/存储校验、停内核并等待 `sing-box/mihomo` 退出（≤15s）、停面板、首次安装清理旧脚本文件保留 `data/` 与 `etc/`、覆盖升级保留 `data/panel-port`（旧数据无文件默认 2026/新装 3036）、面板自检、LuCI/rpcd、离线依赖只提示、启动面板并按运行标记 deploy 内核、prerm 走 `OPENBOX_FROM_OPKG=1` 卸载。`install.sh` 对齐上游 `--file`（互斥参数、路径规范化、拒绝安装目录内包、可选 `.sha256`/gzip/`meta.json`/架构/完整包校验、跳过下载器、离线依赖提示、`PACKAGE_PATH` 铺装）与 `cleanup_install_dl`（`_DW_ACTIVE_PID`、半成品清理、`EXIT`+`INT=130`/`TERM=143`、下载进度）；`update.sh` 增加 `_DWP_ACTIVE_PID` 跟踪与清理、probe trap 拆分、离线依赖分支；`uninstall.sh` 增加 `.update-tx` 清理、`OPENBOX_FROM_OPKG` 跳过 detach/交互询问、opkg/apk 登记清理（保留例外 F 的 netns cleanup）。`build-package.sh` 追加生成离线包，`release-backend.yml` 校验/上传 `.ipk/.apk/.sha256` 并写入安装包清单；`backend.yml` shell 语法检查增加 install/update；README 补离线安装说明。
- 边界：不引入上游 `openbox_clear_wan_rules` 及多 WAN 清理（例外 H）；保留本仓 `REPO=timeflysoon/Open-Box` 与例外 F；不改 Docker 安装与后端业务接口。
- 验证：`go test ./packaging/... ./internal/release ./internal/update` 通过（含新增 `openwrtpkg` 用例：x64/arm64 `.ipk/.apk` 归档结构、控制字段、路径/权限/软链接、pax 校验、`datahash` 与 data gzip 流一致、hook 占位符渲染及 `sh -n` 语法）；`sh -n scripts/install.sh scripts/update.sh scripts/uninstall.sh backend/packaging/build-package.sh` 通过；fixture 生成包通过 `sha256sum -c`、外层/内层 tar 与多段 gzip 校验；`GOOS=linux GOARCH=amd64 go vet ./...`、Linux amd64/arm64 构建通过；`check-eol.sh` 仅报告仓库既有的 5 个无关文件 CRLF。
- 真机复验（2026-12-24，`.5` 526 / `.6` main，测后已恢复两机基线）：两机用真实构建的 `open-box-v0.1.526-openwrt-x64.apk` / `open-box-v1.1.555-openwrt-x64.apk` 执行 `apk add --allow-untrusted` 成功，预置 `data/panel-port=3037` 与既有 `data`/`etc` 保留，面板在新端口 200、内核按运行标记 deploy，`apk info -e open-box` 生效；`apk del open-box` 触发 `OPENBOX_FROM_OPKG=1` 卸载，保留 `/opt/open-box/data`（含 3037），清理 init/LuCI/rc.d/apk 登记脚本；两机安装后 API 备份与基线仅 `exportedAt` 不同。`.6` 上 `install.sh --file` 验证：错误架构包退出 1 且不写安装目录、`--file --direct` 互斥退出 1、有效 `.tar.gz`（带 `.sha256`）安装退出 0 并保留 3037/data/API 备份；独立 `uninstall.sh` 保留 data；在线下载路径用受控 fake curl 验证 TERM 退出 143、下载子进程被杀、临时目录清理，pty 下 Ctrl+C 退出 130；解包中断测试发现 `INSTALL_PARTIAL=1` 原在解包之后（上游 526 同样如此），解包被打断会残留半成品，已把置位移到解包前，复测 TERM=143 / Ctrl+C=130 均清理本次铺下的半成品、保留 `data`、无残留子进程/临时目录。`.ipk` 因两机 ImmortalWrt 25.12.1 仅有 `apk` 无 `opkg`，未在设备安装，已用真实构建包验证外层 tar 结构/control 字段及 `.sha256` 校验通过。恢复后两机面板 hash 为 `b570b1f4…`/`ee0d25ff…`，面板与内核运行中（端口 3036）、`apk info -e open-box` 未安装、API 备份与基线一致（仅 `exportedAt`）、`pendingRestart=false`，`/tmp` 与 `/opt` 测试残留已清理。

## 2026-12-24 v0.1.512 Docker 首次安装失败清理残留容器（对齐 526）

- 差距：本仓 `docker/install.sh` 的 `cleanup()` 只在 `complete=0 && old_name` 非空（覆盖安装）时恢复旧容器；首次安装 `docker run` 后健康检查失败（或启动期间被中断）不会删除新建的失败容器，也不清理 `CONFIG.tmp`，残留容器带 `com.openbox.install-dir` 标签并占用名称/静态 IP。
- 对齐：将 `docker/install.sh` 对齐上游 526（3 处差异）：`${command}`/`${NAME}` 花括号写法；`cleanup()` 在 `complete=0` 时总是删除 `CONFIG.tmp`，若 `new_created=1` 且容器安装目录标签等于 `$DIR` 则 `docker rm -f "$NAME"` 并记 `removed_new=1`；有旧容器仍按原逻辑重连网络/rename/恢复运行状态并提示恢复原容器，首次安装删除成功时提示「新容器未完成启动，已清理失败容器；配置与数据卷保留。」；保留 TEMP、`.install.lock` 清理与退出码。
- 范围：仅改 `docker/install.sh`；`docker/Dockerfile`、`compose.yaml`、`README.md`、`docker/bin/openbox-ctl` 等与 526 一致；`scripts/build-docker.sh` 的差异从 522 引入，属后续独立项未改；未修改设备。
- 验证：`sh -n docker/install.sh` 通过；与上游 526 文件 `cmp` 一致；本机及 `.5`/`.6` 均无 `docker`，用 fake `docker`/`ip`/`uname`/`sleep` 沙箱验证 27 项断言 + SIGTERM：首次安装健康检查失败退出 1、调用 `rm -f open-box`、容器删除、`CONFIG.tmp`/lock 清理、提示文案、data/etc 保留；首次安装成功写入配置且不误删；覆盖安装失败删除新容器并恢复旧容器（重连网络、rename、start、原配置保留）；覆盖安装成功保留新容器并删除旧容器；健康检查期间 SIGTERM 退出 1 并清理新容器。无真实 Docker 运行时环境，真实 Docker 健康检查失败场景未实测。

## 2026-12-24 v0.1.512 订阅代理出口、无出口胶囊与预览复用（对齐 526）

- 差距：本仓订阅记录 / 接口无 `proxyOutbound`，关闭官网直连或订阅链接直连时不要求代理出口、不校验出口是否可用；面板后台拉订阅 / 登录站点仍直连；双内核配置不把关闭直连的订阅域名路由到指定出口；面板弹窗仍保留「节点直连」开关与直连点选即存，无代理出口选择与失效校验，预览面板测速 / 分享未复用直连与代理出口设置，订阅卡片无「无出口」胶囊，系统提示无订阅代理出口告警。
- 对齐后端：`subs.Record` 增加 `proxyOutbound`（omitempty），`Input` / `Source` / `LoginInput` 支持解析与 trim，非字符串报 `proxyOutbound must be a string`、超长（>128 rune）报 `proxyOutbound length exceeds limit`；创建 / 更新 / PATCH / 预览 / 登录在关闭直连且对应来源存在时校验必填（`关闭官网直连或订阅链接直连时必须选择代理出口`）与出口须为启用用户节点组或节点（`代理出口「%s」已不存在或已停用，请重新选择`）；直连开着时允许保存任意非空 `proxyOutbound`（不校验存在性），粘贴来源（`content`，无 URL/账号）忽略并清空 `proxyOutbound`、不要求代理出口，URL 来源 `directWebsite=false` 但无账号时不要求出口；刷新 / 重建缺失或失效分别报 `已关闭官网直连，但未配置可用代理出口，请编辑订阅选择代理出口` / `已关闭订阅链接直连，但未配置可用代理出口，请编辑订阅选择代理出口` / `代理出口「%s」已不存在或已停用，请重新选择`；列表不再为新记录默认补 `directNodes:true`（仅旧记录已存 true 才输出，`directWebsite` / `directSubscription` 仍显式默认 true）。新增 `internal/outboundproxy` 按运行中内核 Clash API 解析出口当前叶子并用随包 sing-box 起临时 HTTP 代理（错误文案对齐 `内核没在运行(回环入站连不上)`、`代理出口「%s」存在循环依赖`、`链路层数超过限制`、`当前落点为直连，不需要经临时代理转发`、`当前没有可用节点（落点「%s」）`、`代理出口节点「%s」不支持作为临时代理`、`代理出口服务未就绪`、`临时代理端口 %d 未就绪`），`subs` 在拉取 / 登录 provider API 经 context 注入代理；回环主机（`localhost` / `127.0.0.0/8` / `::1`）跳过代理直接请求；实际经代理请求失败时订阅错误为 `failed to fetch subscription: <Go error>`（直连仍走 curl 错误格式）。登录会话保存 `proxyOutbound` 并随订阅写入事务同步（`persistTx` / `updateLoginSessionProxyInTx`），会话签名与账号缓存按代理出口隔离，节点 / 节点组改名迁移 `proxyOutbound` 引用（`RenameOutboundReferences`）。主程序装配 `SetProxySupport` 校验当前启用节点组 / 节点并复用 `singBoxConfigForProbe`。
- 对齐双内核：`core/internal/directhosts.CollectProxyRoutes` 与 `backend/internal/mihomo.CollectSubscriptionProxyRoutes` 收集关闭直连且配置 `proxyOutbound` 的订阅链接 / 官网域名与 IP；`core/internal/config` → `routing.BuildRoute` 在直连规则之后生成 `domain` / `ip_cidr` → `proxyOutbound` 规则（未知 / 内置出口跳过）；`mihomoTargetRules` 增加 `subscriptionProxyRoutes` 生成 `DOMAIN,...,出口` 与无域名 `IP-CIDR` 规则并纳入 `TargetRules` 缓存键。`singbox/pending` 订阅指纹只在有来源记录且直连关闭时纳入对应直连开关 / `ProxyOutbound`（粘贴 / 无来源记录不含这些字段），`mihomo.Fingerprint` 在有代理出口路由时纳入摘要（无 `proxyOutbound` 时保持 511 向量不变）。sing-box 规则热换代：`hotswap.RuntimeRuleUpdate` / `WithRuntimeRules` / `Plan.BodyWithRuntime` 比较 `route.rules` / `dns.rules` 与其余段落，`hotapply.SingBoxSwap` 探测 `GET /openbox/runtime` `rules>=1` 后经 `PUT /openbox/outbounds` 的 `runtime.routeRules` / `runtime.dnsRules` 在线更新并写回完整 `config.json`（失败 / 回滚同样恢复 runtime 规则），`applied.changed` 只统计出站 / 入口变化、不因规则热换代递增；主程序热更新 `Build` 复用正式部署的 `FixProxyDetour` 后处理；运行中配置已与当前输入一致但 `nodes` 待重启仍挂着时调用 `RecordNodes` 清掉（规则实际变化但未走成 runtime 时不清）。
- 对齐面板：`OpenboxSubscription` 与 create/update/preview/login/测速/分享载荷增加 `proxyOutbound`；`AddSubscriptionDialog` 移除「节点直连」开关与直连点选即存（直连开关随保存提交），按条件显示 `OutboundPicker` 代理出口选择器（启用用户组 + 可选节点、已删除出口 `missing-label`、必填 / 失效校验并切回来源页签提示），保存载荷在关闭直连时传 trim 后的出口、否则传空串清除；`SubscriptionPreviewPanel` 增加 `directSubscription` / `directWebsite` / `proxyOutbound` / `beforeSourceAction`，测速 / 分享复用弹窗设置并先校验；`SubscriptionCard` 增加 `badge-error badge-soft`「无出口」胶囊（`data-subscription-no-proxy-outbound`）；`OutboundPicker` 支持 `missingLabel` 与已删除值展示；`systemAlerts` 增加 `subscription-proxy-outbound` 警告（未配置 / 出口已删除停用）并由 `KernelServiceCard` 传入节点组 / 节点清单与加载状态；三语 i18n 补齐 512 精确文案并移除已废弃的直连即时保存 / 节点直连键，`subscriptionProgress` 移除 `direct` 阶段。
- 边界：不引入多 WAN `wanExit` 页签与 WAN 告警（例外 H）；`previewToken` / 一次性订阅预览缓存与 #1082 图标填名属同 512 后续条目（已由下节实现）；不重复处理 512 订阅/节点事务化保存、persistentStorage 等其它 512 条目。真机对照发现的订阅记录既有形状差异（`content` 末尾换行保留、`format` 用 `unknown`、带 `fetchError` / `urlEntries` / `usage` / `enabled`、PATCH 更新 `updatedAt`）非 `proxyOutbound` 引入，属既有 main vs 526 差异，未在本项顺手修改。
- 验证：`go test ./internal/sub ./internal/subs ./internal/api/subscriptions ./internal/outboundproxy ./internal/singbox ./internal/hotapply ./internal/hotswap` 通过；`go test ./internal/mihomo -run 'TestCollectSubscriptionProxyRoutes|TestMihomoFingerprintIncludesSubscriptionProxyRoutes|TestBuildConfigPassesSubscriptionProxyRoutes|TestFingerprint|TestHostsOf|TestDNSProxyHosts'` 通过（Windows 下全量 `internal/mihomo` 仍有既有路径分隔符用例失败，与本项无关）；`core` 全量 `go test ./...` 通过（含新增 directhosts/routing/config 代理路由用例）；`go vet ./...` 通过；Linux amd64/arm64 `openbox-backend` 与 `openbox-core` 构建通过；面板 `npm run type-check`、`npm run build`（630 个 .gz）通过；`git diff --check` 通过。2026-12-24 真机对照（`.5` 526 vs `.6` 新构建 + 本地面板 dist）：41 个 API 对照标签 28 项 SAME（类型 / 128 rune 上限 / 必填 / 未知出口文案 / 直连开着保存未知出口 / 粘贴来源忽略出口 / 创建 / PATCH / 预览 / 登录 / URL 代理拉取失败文案 / 回环跳过 / 占位与真实订阅路由 / `pendingRestart` / 内核配置与 `applied.changed:0`）；DIFF 仅 `preview_*` 的 `previewToken`（512 独立项）、`rec_*` 的上述既有记录字段差异与 `status.uptimeSeconds`。`.6` 面板首页实际服务的 `assets/index-9kzmkJtQ.js` 等哈希与本地构建一致（未做浏览器 DOM 交互对照）。测后两机已从基线归档恢复并校验：panel/core/sqlite 与归档一致、API 备份除 `exportedAt` 外与基线相同（sqlite 仅启动后台任务刷新了 `dns-filter`/`latency-history`/`runtime` 的 `updated_at`，值未变）、`pendingRestart=false`、`apk info -e open-box` 未安装、设备 `/tmp` 测试文件已清理。

## 2026-12-24 v0.1.512 一次性订阅预览快照与图标填名按钮（#1082，对齐 526）

- 差距：预览 / 登录响应没有 `previewToken`；预览、保存每次都重新拉取订阅，一次性订阅会被重复消耗；`CountrySelect` 没有「带入名称」按钮，名称与图标选择分离。
- 对齐后端：新增 `subs` 进程内预览快照缓存（`preview_cache.go`）：15 分钟 TTL、最多 16 条，按来源（URL / URLs / URL entries / content / loginId / UA）、`directSubscription` / `proxyOutbound`（登录来源另含 `directWebsite` 与会话站点/UA）计算指纹；改名规则与启用前缀时的名称不参与指纹，快照保存改名前的原始解析结果、复用时按当前规则重新改名；普通 URL/粘贴来源忽略 `directWebsite`。预览 / 登录成功且无 `warning` 时签发 UUID v4 `previewToken`；`preview` / 创建 / 更新接受可选字符串 `previewToken`（非字符串按未传忽略），命中且指纹一致时复用原始解析结果、登录元数据与用量，跳过网络拉取与临时代理；失效 / 过期 / 不匹配静默回退；创建 / 更新成功提交后消费 token，校验或保存失败保留；预览复用签发新 token；登录快照保留 pending 会话，保存仍走同一事务封存密码；`previewToken` 不落盘、订阅列表不输出；`node-share` / `PreviewNodes` 不复用（与 526 一致）。`Update` 仅在来源 / UA / 改名规则确实变化（或启用前缀时改名）才重建拉取，面板总是带相同 `renameOptions` 的保存不再重复拉订阅。无新增 HTTP 端点。
- 对齐面板：`OpenboxSubscriptionPreview` 增加 `previewToken` / `warning` / `degraded`，预览 / 创建 / 更新载荷增加 `previewToken`；`AddSubscriptionDialog` 按来源 + 直连 + 代理出口记录 token，同来源预览带 token、登录结果存 token、保存带 token（编辑粘贴来源且内容未变时不带），保存成功后清理，预览失败清理同 key token；`CountrySelect` 增加 `fillName` 属性，弹层搜索框变为输入组并显示「带入名称」按钮（空名称禁用），点击把名称填入搜索框，联网页签立即搜索；路由器标识、站点集兜底 / 自定义、测试站点、节点组内置 / 自定义、故障转移页签图标选择器接入 `fill-name`；三语新增 `iconFillName`（带入名称 / Use name / 帶入名稱）。
- 边界：不改 `node-share` / 测速的 `PreviewNodes`；不新增 HTTP 端点；不改其它 512 条目。
- 验证：`go test ./internal/subs ./internal/api/subscriptions ./internal/outboundproxy ./internal/hotapply ./internal/singbox ./internal/sub ./internal/kernelgen` 通过（新增 `preview_cache_test.go` 与 API `v512_preview_token_test.go`：UUID、15 分钟过期、16 条淘汰、warning 不签发、来源 / UA / 代理出口变化失效、改名与前缀复用原始快照重新改名、URL 来源 directWebsite 忽略、预览 / 创建 / 更新 / 登录复用不二次拉取、成功消费 token 失败保留、非字符串 / 无效 token 回退、规则未变 PATCH 不重建）；mihomo 目标用例、`go vet ./...`、Linux amd64/arm64 `openbox-backend` 构建、`git diff --check` 通过；面板 `npm run type-check`、`npm run build`（630 个 .gz）通过，构建产物含三语 `iconFillName`、`previewToken` 与全部页面 `fill-name` 接入。2026-12-24 真机对照（`.5` 526 vs `.6` 新构建 + 本地面板 dist；假一次性订阅/假登录站点经 SSH 反向隧道挂在两机回环）：52 项 API 检查全通过（预览 / 登录 `previewToken` UUID；带 token 预览 / 创建 / PATCH 不二次拉取；改名 / 前缀变化复用原始快照并重新改名；无效 / 非字符串 token 回退拉取；URL `directWebsite` 变化复用，来源 / UA / `directSubscription`+代理出口 / 登录 `directWebsite` 变化重新拉取；创建 / 更新成功消费 token、失败保留；已消费 token 且规则未变 PATCH 不拉取，规则变化才拉取；登录来源复用与保存不重复拉取；订阅列表无 `previewToken`）+ 6 项登录专项检查全通过；两机面板分块 `fill-name` 计数一致（Settings 2 / Subscriptions 6 / Routing 4 / Kernel·ClientApp 2），三语 `iconFillName` 与上游逐字一致，`.6` 实际服务资源哈希与本地 `panel/dist` 一致（未做浏览器 DOM 交互对照）。测后两机已从基线归档恢复并校验：panel/core 哈希一致、API 备份除 `exportedAt` 外与基线相同（sqlite 仅启动后台任务刷新了 `updated_at`，逻辑值一致）、订阅列表仅基线「牛逼」、`pendingRestart=false`、`apk info -e open-box` 未安装、设备 `/tmp` 已清理。

## 2026-12-24 v0.1.513 故障转移延迟缓存失效与备用页签 30 秒复测（对齐 526）

- 差距：故障转移 `runRound` 在 `decide` 选出切换目标后直接 `switchTo`，目标页签/节点可能只有旧缓存结果（`At` 超过 30 秒），没有切换前强制现网复测；`internal/latencyprobe.Scheduler` 没有 `InvalidateTags`，自动故障切换与手动 selector 切换也没有失效旧延迟缓存的钩子。
- 对齐故障转移：新增 `backupFreshness = 30s` 与 `freshness.go`：`decide` 选出切换目标页签后，按页签类型检查决定健康的节点（single 唯一节点、selector 内核当前选中节点、urltest 内核当前选中节点）最近一次通过时间（只看 `gr.nodes` 的 `NodeResult.At`，内核 `/proxies` 历史不能证明故障转移刚复测过）；超过 30 秒或缺失时，以 `Force:true` + `critical` 优先级强制复测目标节点（urltest 只 force 当前选中成员，不 force 全部成员），更新 `gr.nodes`（`recordNode` 时间戳单调：旧结果不覆盖新结果）、重读 proxies、重新 `assessLanes` 并用 `snapshotDecideState` / `restoreDecideState` 回滚第一次 `decide` 的计数/计时副作用后再次 `decide`，确认仍通过才 PUT；强制通过后目标为 urltest 不再多发一次 reselect，目标为 single/selector 时其它自动页签仍按上游重新评估/reselect；强制失败允许 reselect，urltest 内核选中节点明确失败时页签判 down（即使其它成员旧结果通过）；最多补测一次，复测失败不切该备用，按原规则落到下一候选或兜底拒绝。30 秒内新鲜结果不额外探测。
- 对齐时序与状态：例行检测探测优先级为 `background`（复查轮 critical、手动重测 interactive）；`POST /failover/refresh` 在整组盘点间隔未到时只重排决策、不发节点探测（手动 recheck/复查轮不受此限）；复查轮固定 10 秒后再跑；`failover/status` 不再输出 `recheckPending` 字段；页签 `role` 为 `primary` / `backup-1` / `backup-2`…。
- 对齐延迟缓存失效：`latencyprobe.Scheduler.InvalidateTags(tags)` 清除匹配节点（或命中组内成员）的共享 `latest` 结果缓存并推进 `tagEpoch`，切换前在途的旧探测结果因代数变化被丢弃；不重置调度器自己的 `lastTested`、不强制下一 Tick 提前探测（上游 526 实测切换后不会因此多发定时探测）。`failover.Options` 新增 `OnSwitched` 自动切换成功回调，传入 `ExpandTags` 展开后的组 tag、旧/新目标与页签有效节点 tag；主程序把自动切换回调与手动 selector 切换钩子接入 `latencyScheduler.InvalidateTags`。
- 边界：多 WAN 切网缓存清理属例外 H 整体不做；不新增 HTTP 端点；不改面板与其它 513 条目（订阅刷新串行化已完成，多 WAN 定时计划/手动测速排队另列）。
- 真机对照（2026-12-24，`.5` 526 vs `.6` 最终构建，假 Clash API 经 SSH 反向隧道挂到两机回环，测后两机已从基线归档恢复并校验 panel/core 哈希、API 备份除 `exportedAt` 相同、`pendingRestart=false`、订阅仅「牛逼」、`apk info -e open-box` 未安装）：① 备用结果超过 30 秒：两机先 background 全测、复查轮 critical 全测，再对 b `force=true critical` 复测通过后 PUT b；② 30 秒内新鲜备用：两机直接切 b、无 `force=true`，复查间隔 10 秒；③ 过期备用强制复测失败：两机 `force=true` 失败后 PUT reject；④ urltest 过期备用：两机 reselect 后只 force 内核选中的 c1/c2，成功后 PUT sub，强制失败 reselect 后 PUT reject；⑤ 主节点恢复：两机对 a `force=true critical` 后重新评估其它自动页签再 PUT a，强制结果时间戳不被后续旧时间结果覆盖；⑥ 切换后延迟缓存失效：上游 526 切换后下一 Tick 不提前重测定时成员，本机调整后行为一致（共享缓存清除+在途旧代数结果丢弃由单测覆盖）；⑦ 间隔内 `refresh` 两机均 0 次故障转移探测；两机 status 字段集合、lane role、priority 一致。
- 验证：`failover/freshness_test.go`（30 秒过期强制复测切备用、30 秒内不强制、强制失败落拒绝、urltest 只 force 选中成员并只 reselect 一次、`OnSwitched` 展开 tag）、`manager_test.go`（优先级 background、间隔内 refresh 不探测、时间戳单调、未确认选中失败判 down）、`latencyprobe/scheduler_test.go`（缓存清除、tagEpoch 丢弃在途旧结果、不强制提前探测）及受影响 API 测试通过；`go test ./internal/failover ./internal/latencyprobe ./internal/api/failover ./internal/api/latency ./internal/api/latencyhistory ./internal/api/nodequality ./internal/hotapply ./internal/sub ./internal/subs ./internal/api/subscriptions`、`go vet ./...`、Linux amd64/arm64 `openbox-backend` 构建、`git diff --check` 通过。

## 2026-12-24 v0.1.514 连接页目标分流提示统一收口至右上角通知（对齐 526）

- 上游变化：对比同步提交 `2d630551`（v0.1.514）的 `ConnectionWorkspacePage` 资产，连接页目标分流弹窗原来在命中列表内联显示的 `<p v-if="lookup.incomplete">` 被删除，改为右上角 `showNotification({ content: 'connectionTargetRoutingIncomplete', key: 'target-routing-incomplete', type: 'alert-warning' })`；查询变化 / 清理时关闭该通知，弹窗卸载时同时关闭 incomplete 与 error 通知。查询 / 保存 / 移除错误（key `target-routing-error`）、保存结果（`connectionTargetRoutingSaved` / `connectionTargetRoutingDeferred`）及目标连通性测速错误（key `target-routing-test`）均走右上角 toast；`connectionTargetRoutingLoading`、`connectionTargetRoutingNoMatches`、`connectionTargetRoutingHint` 等说明按上游 526 保留页内。
- 本地现状：`ConnectionTargetRoutingDialog.vue` 已有 `INCOMPLETE_KEY = 'target-routing-incomplete'`、incomplete warning toast 与 watch 清理，`notifyError` / 保存结果提示已统一到 `showNotification`；`useTargetRoutingProbe.ts` 卸载时关闭 incomplete/error，测速异常弹 `target-routing-test` toast；三语 `connectionTargetRoutingIncomplete` 与上游 526 逐字一致；`panel/dist/assets/ConnectionsPage-C_rAV-Hd.js` 已含对应 toast 代码。该行为已由早期 `1c7d6236`（错误提示改 toast）与 `9dce9527`（对齐 526 目标连通性探测时收口 incomplete）落地。
- 边界：无后端 / API 改动，不改面板源码，不改 `.5`/`.6` 设备；不误改上游保留的 loading / noMatches / hint 内联说明。
- 验证：只读预检比对上游 v0.1.514 与 526 面板资产、本地源码 / 构建产物及三语文案一致；本次仅补文档，`git diff --check` 通过。

## 2026-12-24 v0.1.516 节点池与通用连接采集边界修复（对齐 526，多 WAN 除外）

- 范围：按 `backend/docs/ALIGNMENT.md` 例外 H 只做 v0.1.516 通用部分，多 WAN 出口摘要不做；无新增 HTTP 端点，不改面板与设备。
- 节点池边界：新增 `subs.activePoolNodes`，对齐上游 526 `kernel.ActiveNodes`：跳过 `subscriptionId` 缺失/空串的节点（`loadNodesWith` 的 `""` 分组）与停用订阅的节点，保留 `subscriptionId` 非空但找不到订阅记录的孤立节点；顺序按订阅记录顺序，其后按 `nodeOrder` / 剩余 id 排序。`PoolNodes`、`Catalog`、`CatalogTx` 统一复用该结果；`takenTags` 纳入孤立节点；`nameguard` 抽出 `outboundOwnersWith` / `reservedNonNodeNamesWith` 以支持事务内读取（避免 `RestoreTx` 写事务期间读主库死锁）；`RestoreAppend` 导入节点与 reserved 非节点出站名（节点组、链式代理、目标分流/兜底、内置直连/拒绝）冲突时按上游 `%s-%d` 后缀改名并计入 `Renamed`；新增 `dedupeNodeTagsWithReserved`。
- 连接采集边界：`traffic.Collector.Tick` 跳过 `chains` 为空或首项为空的连接（对齐上游 `TrafficCollector` 在 `resolveLeafByte` 前跳过），不再写入节点/终端/目标统计，也不再把「未知」节点行计入连接数；内核累计总量增量仍照记；有效链但来源/域名为空仍归一为「未知」。`nodequality.Tick` 已有空 chains / 直连 / 不在目录节点的跳过逻辑。
- 验证：新增 `subs/v516_boundary_test.go`（活跃节点池含孤立节点、跳过停用/空与缺失 subscriptionId；reserved 名去重；RestoreAppend reserved 名后缀）与 `traffic` 空 chains/空首项跳过、缺来源/域名仍归未知用例；更新既有 `TestCollector` 期望。`go test ./internal/subs ./internal/traffic ./internal/backup ./internal/api/subscriptions ./internal/kernelgen ./internal/nodegroups ./internal/nodequality ./internal/singbox ./internal/hotapply ./internal/nameguard`、`go vet ./...`、Linux amd64/arm64 `openbox-backend` 构建、`git diff --check` 通过。

## 2026-12-24 v0.1.520 故障转移内置手动页签切换与已选节点保持（对齐 526）

- 上游差异：对比 v0.1.519→v0.1.520 二进制，520 新增 `engine.IsFailoverLaneTag`、`proxy.(*ControllerProxy).isForbiddenInternalSwitch`、`server.(*App).isFailoverManualLane`，并去掉 `applySelectionsToMihomoModel` 对 `__fo:` 的特殊跳过（仅保留 `__uf:` 跳过）；主修复已由 `36ba008e` 落地（手动页签 PUT 放行、内部 tag 403、选择快照/恢复），本项补齐识别边界与回归测试。
- 对齐：`failover` 新增 `ManualLaneInPlan(plan, tag)`（仅 `mode=selector` 且 `subTag` 精确匹配，跳过 `Derived` 派生组）；`Manager.IsManualLane` 跳过派生组；主程序 `OnForbiddenSelectorSwitch` 在管理器计划未命中时回退 `config.meta.json` 的 `failover` 计划（`manualLaneInConfigMeta`）与节点组存储中 `manual:true` 的 `__fo:<groupID>:<laneID>`（`manualLaneInGroups`），其余 `__fo:reject`、自动 urltest、`__uf:`、`__ob:` 仍 403。选择保持/恢复链路已有：`mihomo.ApplySelections` 不跳过 `__fo:`、`selectors.ParseSingBox/ParseMihomo` 仅跳过 `__uf:`、`SelectionsStore.SetChoice/Effective` 与 `withoutInternalSelections` 保留 `__fo:`。
- 边界：不改面板、不改 HTTP 接口形状、不改设备；多 WAN / 其它 520 条目另项处理。
- 验证：新增 `failover/tags_test.go` 派生组/计划手动页签用例、`cmd/openbox-backend/manual_lane_test.go`（config.meta 与 groups fallback、`withoutInternalSelections` 保留 `__fo:` 剔除 `__uf:`）、`selectors/selectors_test.go`（`__fo:` selector 解析与恢复）、`mihomo/compile_test.go`（`ApplySelections` 套用 `__fo:` 选择）、`mihomo/selection_overrides_test.go`（`SetChoice` 保留 `__fo:` 快照/待生效）；`go test ./internal/failover ./internal/controllerproxy ./internal/selectors ./cmd/openbox-backend` 与 mihomo 目标用例通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过。

## 2026-12-24 v0.1.520 WireGuard 分享链接解析与 PSK/MTU 适配（对齐 526）

- 上游差异：对比 519→520 二进制，`engine.parseShare`（31456→35648）新增 `wireguard://` / `wg://` 解析分支，`engine.parseSubscription`（12256→12288）把 `wg` 归一为 `wireguard`；`engine.endpoint`、`engine.mihomoProxy`、`engine.parseClashNode`、`configapi.NodeToShareLink`、`configapi.emitSingboxEndpoint` 尺寸未变（PSK/MTU 发射已有）。`reserved` 在 520/526 仅出现在 `engine.canonicalFingerprintPeers` / `engine.NodeFingerprint` 字段表，分享链接解析与双内核/分享回编码均未读取或输出。
- 对齐：新增 `backend/internal/sub/wireguard.go` 实现 `parseWireguard`：最后一个 `@` 前为私钥（PathUnescape + TrimSpace，必填），`@` 后到 `/` 前为主机端口（端口必填 1..65535）；query key TrimSpace+小写且保留多值；公钥别名 `publickey/public_key/public-key/peer_public_key` 取首个非空值并还原空格为 `+`（必填）；本地地址别名 `address/ip/local_address/local-address/ipv6` 按逗号拆分、`netip` 校验、去重保序；PSK 别名 `presharedkey/pre_shared_key/pre-shared-key/psk`；`mtu` 仅接受纯数字正整数，非法忽略；tag 依次 fragment、query `remarks`、`remark`，为空回退 `server:port`。`parse.go`/`links.go` 接入 `wireguard://` 与 `wg://`，跳过类型归 `wireguard`；`encode.go` 回编码补 `mtu`；`clash.go` 补 Clash `mtu`；`singbox.go` endpoint 解析补 `mtu`；`core/internal/emit/endpoint.go`、`core/internal/mihomo/proxies.go`、`backend/internal/subshare/public.go` 补 `mtu` 输出；`diagnostics/redact.go` 分享链接脱敏补 `wg`。`Node.Fields` 任意 map 原样存储/备份/指纹，已有 `reserved` 保持现有行为。
- 边界：按严格 526 范围不新增 `reserved` 解析/内核输出；不改面板与 HTTP 接口；不改 `.5/.6` 设备。
- 验证：新增 `backend/internal/sub/wireguard_test.go`、`core/internal/emit/endpoint_mtu_test.go`，更新 `sub_test.go`、`clash_test.go`、`singbox_endpoints_test.go`、`subshare/public_test.go`、`diagnostics/redact_test.go`、`core/internal/mihomo/proxies_test.go`；`go test ./internal/sub ./internal/subshare ./internal/diagnostics ./internal/subs ./internal/nodeidentity ./internal/api/subscriptions`、core `go test ./internal/emit ./internal/config` 与 mihomo 目标用例、`go vet ./...`（backend/core）、Linux amd64/arm64 构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。

## 2026-12-25 v0.1.520 非本机私网 CIDR 分流不被私网直连抢占（追加，对齐 526）

- 上游差异：v0.1.520 二进制对比 519 新增 `engine.privatePolicyPunchCIDRs`、`engine.appendUniqueStrings`，并在 `engine.buildRoute`、`engine.mihomoTargetRules`、`engine.configDetailed` 三处接入：候选依次取 `targetOverrides[].cidr`（仅启用策略的 IP 目标）与 `activePolicies[].ipCidr`，只保留与私网段（10/8、100.64/10、172.16/12、192.168/16、fc00::/7）重叠的候选，按完整候选段减去受保护段（本机 `localSubnets`、TUN `172.19.0.0/30` 与 `fdfe:dcba:9876::/126`、`127.0.0.0/8`、`169.254.0.0/16`、`::1/128`、`fe80::/10`），拆分结果按候选顺序去重保序。sing-box `ip_is_private` 直连改为 `AND(ip_is_private, NOT ip_cidr punch)`；Mihomo `GEOIP,lan` 改为 `AND((GEOIP,lan,no-resolve),(NOT IP-CIDR punch)...)`；TUN `route_exclude_address` 把 punch 作为 holes 再减。
- 本地差异（补齐前）：Mihomo 侧旧 `policyDirectPunchCIDRs` 只处理 `ActivePolicies.ipCidr`，先与私网求交再按范围合并排序，缺 `TargetOverrides`、缺回环/链路本地/组播保护且与上游输出顺序不同；core `BuildRoute` 仍写纯 `ip_is_private`，`MihomoTargetRules` 依赖后端传入 `policyDirectCidrs`，`configDetailed` 的 TUN 排除表未挖策略私网段；sing-box 生成路径完全未接入。
- 对齐：新增 `core/internal/routing/private_punch.go`（`privatePolicyPunchCIDRs`/`punchPrefix`，候选顺序 targetOverrides 先于 activePolicies、完整候选减受保护段、`appendUniqueStrings` 等价去重；受保护段按 #1116 口径额外纳入组播 `224.0.0.0/4`、`ff00::/8`）。`RouteOptions` 增 `LocalSubnets`，`BuildRoute` 按 punch 生成 logical AND；`MihomoTargetRules` 从 `routing` + `localSubnets` 内部计算 punch（不再读 `policyDirectCidrs`）；`configDetailed` 把 punch 追加进 TUN holes 并重算 `route_exclude_address`；导出 `routing.PrivatePolicyPunchCIDRs` 给 config 装配。后端 `RulesInput` 以 `LocalSubnets` 替换 `PolicyDirectCIDRs`，`buildconfig.go` 直接传 `BuildInput.LocalSubnets`，删除旧 `policyDirectPunchCIDRs`/`intersectRanges` 与多余 `NormalizeRouting` 调用；缓存键纳入 `LocalSubnets`。
- 测试与金标准：新增 `private_punch_test.go`（core routing/config：目标覆写、active policy 过滤、保护段、宽网段组播、BuildRoute/Mihomo/TUN holes）与 backend `TestBuildConfigPassesLocalSubnetsToTargetRules`、缓存键用例；`route_golden.json` 207 条 `buildRoute` 期望、`config_golden.json` 99 条期望按 520 行为更新（独立 Node 前缀运算脚本计算后由 Go 测试核对，1400 条 route 与 500 条 config 全过）。更新受影响的既有规则顺序/layout/route build 测试。
- 边界：不改本地 `normalizeRouting` 输出形状与路由指纹（目标覆写仍按本地原始 `{target,policyId}` 推导，仅纳入启用策略）；无新增/变更 HTTP 端点、面板与设备未改；组播保护为按 520 发布说明 #1116 的显式保护，普通私网候选输出与上游一致。
- 验证：`core` 全量 `go test ./...`、backend `internal/mihomo` 目标用例与 `TestCompilerTargetRulesCache`、两模块 `go vet ./...`、Linux amd64/arm64 交叉构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。未修改 `.5/.6`，未做真机对照。

## 2026-12-25 v0.1.521 Clash 订阅导入 MASQUE 节点与 Mihomo 适配（追加，对齐 526）

- 上游差异：v0.1.520→526 新增 `engine.isValidStdBase64`、`validateMasqueIP`、`sanitizeMasqueIPStackValue`、`sanitizeMasqueIPStack`、`parseMasqueDNS`；`parseClashNode`（24352→32288）新增 `type: masque` 解析，`mihomoProxy`（34080→37504）新增 MASQUE 输出，`configapi.ToClashProxy`（16320→20320）新增 MASQUE Clash 导出，`configapi.NodeToShareLink` 对 masque 返回「MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出」，`engine.isMihomoOnlyNode`/`singBoxNodes`/`configapi.emitSingboxOutbound` 把 masque 视为仅 Mihomo 节点并在 sing-box 路径跳过。
- 本地差异（补齐前）：`sub.clashNode` 无 `masque` 分支；core `mihomo.proxyOf` 无 MASQUE 映射；`sub.EncodeLink` 无拒绝文案；`subshare.clashProxy` 无 MASQUE 字段导出且 `buildSingBox` 会把 masque 当普通 outbound 写出；`configDetailed` 与 sing-box 生成器未过滤 Mihomo-only 节点，遇到 masque 会因 `no outbound emitter for type: masque` 失败。
- 对齐：新增 `backend/internal/sub/masque.go` 实现字段解析与校验（`private-key`/`public-key` 必填标准 Base64、`port` 1..65535、`network` 仅 `h3`/`h3-l4-proxy`、`ip`/`ipv6` 地址或 CIDR 且非 `h3-l4-proxy` 时二选一必填、`mtu`>0、`handshake-timeout`/`handshake_timeout`>=0、`skip-cert-verify`/`skip_cert_verify`、`name-cert-verify`、`congestion-controller`、`cwnd`>=0、`bbr-profile`、`ip-stack` 递归清洗与键校验、`remote-dns-resolve`、`dns` 字符串/列表）；新增 `sub/nodekind.go` 的 `IsMihomoOnlyNode`（snell/mieru/masque、vless encryption、anytls shadow-tls/restls/jls）。core 新增 `mihomo/masque.go` 与 `emit/mihomo_only.go`：`mihomoProxy` 输出 `type: masque` 及上游字段/默认 `udp: true`（`h3-l4-proxy` 删除 `udp`），缺失私钥/公钥报 `节点「<tag>」的 MASQUE private-key/public-key 暂不支持 mihomo`；`configDetailed` 用 `emit.SingBoxNodes` 过滤 Mihomo-only 节点；`subshare.clashProxy` 按 `ToClashProxy` 导出 MASQUE 字段（含 526 对 `name_cert_verify` 只识别 bool 的现状），`subshare.buildSingBox` 跳过 Mihomo-only 节点；backend sing-box `Generator` 在生成前过滤 Mihomo-only 节点。`sub.EncodeLink` 对 masque 返回 `MASQUE 协议暂无通用分享链接格式，请通过订阅分享以 Clash 配置导出`。
- 边界：不新增 `masque://` 分享链接解析；`reserved` 不涉及；不改面板、无新增/变更 HTTP 端点；`MAX=` 流量头与多 UA 空响应属同版本 521 的下一独立项，未纳入本项；未修改 `.5/.6`。
- 验证：新增 `sub/masque_test.go`（完整字段、别名/h3-l4-proxy、21 类非法字段文案、分享拒绝、Mihomo-only 判定）、`subshare/masque_test.go`（Clash 导出与 sing-box 跳过）、`singbox/filter_nodes_test.go`、`api/subscriptions/masque_share_test.go`、core `mihomo/masque_test.go`、`emit/mihomo_only_test.go`、`config/masque_filter_test.go`；`core` 全量 `go test ./...`、backend 受影响包 `sub/subshare/singbox/api/subscriptions`、两模块 `go vet ./...`、Linux amd64/arm64 交叉构建、`git diff --check` 通过（`internal/mihomo` 全量仅既有 Windows 路径/权限用例失败）。

## 2026-12-25 v0.1.521 订阅 MAX= 元数据行与多 UA 空响应诊断排序（追加，对齐 526）

- 上游差异：526 `engine.isShadowrocketMetaLine` 正则由 520 的 `(?i)^(STATUS|REMARKS)=` 扩为 `(?i)^(STATUS|REMARKS|MAX)=`，且要求行内不含 `://`；`engine.detectFormat` 与 `engine.parseSubscription` 都跳过这类正文元数据行（不是 HTTP `Subscription-Userinfo` 头）。`engine.parseSubscription` 同时校验分享链接 scheme 为 `^[a-zA-Z][a-zA-Z0-9+.-]*$`，非法 scheme 按 `reason:"invalid", type:""` 记 skipped。`configapi.SubscriptionUserAgentsFor` 使用 8 个 UA：`clash.meta/1.19.20`、`clash-verge/v2.4.5`、`ClashMetaForAndroid/2.11.14`、`mihomo/1.19.20`、`clash-verge-rev/2.4.5`、`sing-box/1.14.4`、`Shadowrocket/2680`、`Open-Box/1.0`（520/526 二进制一致，本地此前仍是旧的 6 个 UA）。
- 多 UA 诊断规则：526 新增 `(*attemptState).recordEmptyParsed`（含内联 `parsedDiagnosticRank`）与 `finalError`。空解析结果评分：识别成功格式（非空且非 `unknown`）+ skipped 非空 = 3；识别成功 + skipped 空 = 2；空/`unknown` 格式 + 正文 TrimSpace 后非空 = 1；空/`unknown` 格式 + 正文为空 = 0；高分替换，同分保留先尝试的 UA，并记录最佳结果正文是否为空。最终错误优先级：`urlPolicyError` → 最佳空结果且正文非空（`DescribeEmptyResult`）→ 传输/结构错误 → `CurlFetchResult` 未下载完整 → `DescribeRejection(statuses, triedCount)` → 最佳空结果（正文为空）。`DescribeRejection` 首次 429 返回限流文案，否则去重剔除 429 并升序，`HTTP 401 / 403 / 404 / 410` 全命中走机场拒绝文案、全 5xx 走服务器出错文案、其余通用拒绝文案，均用实际去重 UA 数（`triedCount` 去掉 `curl ` / `proxy ` / `curl-proxy ` 前缀）；429 停止继续尝试。`DescribeEmptyResult` 对空/`unknown` 格式返回 526 长文案（含网页订阅认证与同一出口 IP 提示）。
- 本地差异（补齐前）：`sub.Parse` 不跳过 `STATUS=` / `REMARKS=` / `MAX=`，首行元数据会让分享链接识别失败、正文中会被记成 skipped；`parseLink` 未校验非法 scheme；`SubscriptionUserAgents` 仍是旧 6 个；`subs.fetchAndParse` 只保留首次解析错误、429 仍继续换 UA、无状态码聚合、错误提示硬编码「8 种客户端标识」；`describeEmpty`/`ErrUnrecognized` 仍是旧短文案，且识别格式零节点错误被 API 映射为 500。
- 对齐：`sub/parse.go` 新增 `isShadowrocketMetaLine`（大小写不敏感、含 `://` 不跳过）并在 `startsWithShareLink`/`parseLinks` 跳过；`sub/links.go` 新增 `validShareScheme`，非法 scheme 记空 type + invalid；`sub/node.go` 更新 `ErrUnrecognized` 为 526 长文案；`sub/fetch.go` 更新 8 个 UA 顺序并给 `FetchError` 增加 `StatusCode`（HTTP 非 2xx 填写）；`subs/fetch_diag.go` 实现 `parsedDiagnosticRank`、`emptyDiagnostic`、`fetchErrorStatus`、`describeRejection`；`subs.fetchAndParse` 记录最佳空诊断、状态码与已拒绝 UA，429 立即停止，识别格式零节点诊断以 `*sub.FetchError` 返回使预览/刷新统一 400；`subs.describeEmpty` 空/`unknown` 格式走 526 长文案。
- 边界：本地无上游 Go HTTP 失败后的系统 curl 回退链路，因此纯 HTTP 失败场景实际请求次数少于上游（8 次 vs 上游 8+8 次，自定义 UA 1 次 vs 2 次），最终 HTTP 状态码与错误文案逐字一致；不改 HTTP 端点与面板；不改 `subscription-userinfo` 头解析；不扩大上游 `detectFormat` 的 32 行扫描/HTML 判断差异。
- 真机对照（2026-12-25，`.5` 526 vs `.6` 临时部署新构建 `97ca09e5…`，模拟订阅服务器经 SSH 反向隧道挂在两机 `127.0.0.1:18090`，仅调用 `POST /api/openbox/subscriptions/preview`，测后已恢复基线）：18 项检查全部一致（8 项内容 + 10 项 URL/多 UA）：`STATUS=/REMARKS=/MAX=` 大小写/首行/CRLF/base64 均解析出 1 节点；仅元数据行与 `hello world` 均 400 长文案；`link\nMAX=foo://bar` 的 skipped 均为 `{name:"MAX=foo://bar",reason:"invalid",type:""}`；Clash/sing-box 零节点错误逐字一致；多 UA 评分（有 skipped 的 clash 胜过 singbox 零节点、同分保留首个 sing-box、unknown 非空胜过空正文、空正文候选不压过 403/500/502 聚合、识别成功零节点压过 403、首次 429 两机均只发 1 次请求并返回限流文案、401/403/404/410 与 5xx 排序及「换了 8 种客户端标识」、自定义 UA 403「换了 1 种」）状态与文案全部一致。恢复校验：`.6` 基线二进制哈希恢复为 `ee0d25ff…`（core `b6168286…` 未动），两机 `backup`/`subscriptions`/`profile` 归一化后与测试前完全相同，`service/status` 仅 `uptimeSeconds` 增长，`pendingRestart=false`，无残留临时文件/进程；基线快照保存在 `E:/tmp/unlock/521max-baseline`。
- 验证：新增 `sub/meta_line_test.go`（元数据行大小写/首行/穿插/base64/含 `://` 不跳过/仅元数据行/非法 scheme skipped）、`subs/fetch_diag_test.go`（评分优先级、同分保留首个、空正文不压过传输/状态错误、状态聚合去重排序、429 首次与 403 后 429、全部 4xx/5xx、自定义 UA、旧 `HTTP 403` 文本兼容）；更新 `subs/describe_empty_test.go`（空/`unknown` 长文案）与既有 UA 断言；`go test ./internal/sub ./internal/subs ./internal/api/subscriptions ./internal/subshare ./internal/api/latency ./internal/diagnostics`、`go vet ./...`、Linux amd64/arm64 构建、`git diff --check` 通过。未查询 Backend CI（环境无 `gh`）。
