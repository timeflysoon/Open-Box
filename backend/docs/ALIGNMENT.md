# 与上游对齐:口径与有意例外(唯一正本)

其他文档(HANDOFF、STATUS、UI-ALIGN、core/HANDOFF、各 README)只链接这里,不再各抄一份。
历史记录见 `git log` 与 tag `docs-before-cleanup-*`。

放在 `backend/docs/` 是有意的:同步脚本每次会用上游覆盖根 `docs/`,只有 `core`、`backend`、`.github/workflows`、`scripts` 这几个 KEEP 目录和 `panel/` 不会被覆盖。

## 1. 基准与分支

- 仓库 timeflysoon/Open-Box,上游 liandu2024/Open-Box。`catch-up-upstream` 只拉取上游,自研只在 `main`。
- 上游只有编译后的 `panel/dist`,没有源码;键集和引用从 dist 提取。
- 上游自 v0.1.463 起后端是闭源 Go 二进制;v0.1.462 是最后一版 Node 明文后端,可作行为参考。
- 以上游最新 release 为准(编写时 `catch-up-upstream` 为 v0.1.511),其字段和函数可能比 main 已对齐的版本更新、更完整,可酌情参考。
- 旧文档里「v0.1.494 固定基准、只做增量」的口径已作废,不要再引用。

## 2. 对齐口径

- 除 A~E、G~J 外,其余部分均须与上游对齐;main 没有其他自有键,也没有其他有意缺失的键。
- 涉及前后端依赖的,前、后端分别对齐上游,确保依赖完整、兼容、协同运行正常。
- A~E、G~J 优先于对齐规则:同步上游时不改回、不补回;核对键集和引用时不当作缺失、多余或错误。
- 拿不准的地方不要停:按「对齐最新上游」定结论;反推不出就换方法继续反推(看 dist 的键与结构、跑上游基准面板观察实际行为、真机核对)。只有触碰红线才停。
- 对账方法:`panel/scripts/cmp-upstream-i18n.py`(键集)、`panel/scripts/cmp-upstream-refs.py`(引用)。注意「main 引用、上游未引用」这个方向**不可采信**:dist 压缩后键名走短名映射,字面量 grep 不到。

### 2.1 逐项对齐的三条规则（硬规则）

1. 除 A~E、G~J 外，所有项都先对齐 462 明文。
2. 462 与 511 不一致的，按 511 行为做增量调整，验收只认 511。
3. 462 没有、511 才有的功能，直接看 511 行为，做等效自构。

462 只用来预测 511、缩小测试范围，不能当结论；预测与 511 实测不一致的地方写进差异清单，按 511 调整。

### 2.2 每项开工前先交「预检表」，不允许先测

每一项开工前，先交出下面这张预检表（再动手/测）：

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 511 | 需要测的格子 |
|---|---|---|---|---|

交付要求：
- 462 行为要写到文件:行号或打包文件里的函数名（如 `panel/server/index.mjs:105 n_`）；462 没有的写「无」。
- 先写 462 → 对照 main → 预测 511 → 只测有疑问的格子和 462 没有的功能，最后按「项目 / 462（出处） / 511（实测） / main / 处理」并排交付。
- 真机测试每个场景都要附包装脚本的命中记录（调用次数和入参）；零命中的场景无效，需重做。
- 改动先出 `.patch` 放 `E:\Projects`，维护者验证后才推送；不自行 commit / push。

## 3. 有意例外 A~E、G~J

A~E、G~J 均为「与上游对齐」的例外,**优先于对齐规则**:同步上游时不要改回,也不要补回;核对键集时不得当作缺失、多余或错误。

### A. 键保留,main 有意不引用
- 激活码类、comingSoon 的键。
- 教程类键(tutorialButton / tutorialHint / tutorialChecking / tutorialCheckFailed):后端设置页顶部不放「使用教程」按钮(YouTube 图标),也不做教程视频列表相关的面板与后端。
- marketPromo、aiRelayLabel、aiRelaySubscription、aiRelayOnDemand(上游已不引用,main 也不引用)。

### B. 键保留,但 main 的显示或代码有意不同
- 链式代理空状态:不显示「安格超市」链接。上游的「没有住宅 IP？去 安格超市 买一个」在 main 是「还没有链式代理。」(键 `chainProxyEmptyHint`);`ChainProxyManager.vue` 若出现 `chainProxyEmptyHintSuffix` 或该链接,删掉这处引用,**键保留**。
  现状:`chainProxyEmptyHintSuffix` 三语都在、取值照上游(`en` 是空串、`zh` 买一个、`zh-tw` 買一個),但没有任何组件引用它。它的 `en` 就是空串,所以 `verify-i18n.py` 用 `EMPTY_OK` 只对它放行空值检查,别的键仍不许空。
- 订阅空状态:与上一条同源,也是「不显示安格超市」。订阅管理页与代理页「订阅」标签的空状态统一为「还没有订阅。」/「還沒有訂閱。」/「No subscriptions yet.」(键 `subscriptionEmptyHint`);`subscriptionEmptyHintSuffix` 保留但不再引用。`MarketLink.vue` 与 `constant/market.ts` 已删除,`marketName` 键保留但不引用;同步上游时这几个文件或引用若又回来,删掉。
  核对口径:上游引用而 main 不引用 `marketName` / `subscriptionEmptyHintSuffix` 属 B 类预期,`cmp-upstream-refs.py` 会打 `[例外B]`;`subscriptionEmptyHint` 的取值差异也已登记在 `verify-i18n.py` 的 `VALUE_DIFF_OK`。
- 概览页顶部文案:「机场、VPS 安格超市 | 原生住宅 IP TOPIP」不显示,改为「Open-Box <本机安装版本>」,与后端设置内核卡片标题的版本号一致(不查线上发布,不带 Latest 字样);「AI 中转站 · 订阅服务 SUPERDOOR | 按需付费 OPENDOOR」不显示,改为当前运行内核的版本号,与内核卡片完全一致(`sing-box-<版本>` / `mihomo-<版本>`,两处共用 `panel/src/helper/kernelVersionText.ts`),切换内核后跟着变。
  后端侧:`overview-links` 有意不做;`internal/api/activation` 的 `defaults.left` / `defaults.right` 给这两个值。

### C. 整体不做:键、面板、后端、core 全部没有
- 「业务优选」一切都不要:设置页「业务优选」卡、概览页「业务优选」统计卡、内核按连接证据选路,以及对应的接口、档案字段和三语键。
- 按前缀识别,上游以后新增同类的键也不补:businessOverview*、businessPreference*、businessSettingsHelp*、businessReliabilityHalfLife、businessPerformanceTtl、bandwidthHelpCurrentBusiness。
- `ipTypeBusiness`(商业宽带)与业务优选无关,照常按上游保留。
- 核对键集和引用时,把以上键从「缺失」中剔除。

### D. 整体移除「客户端下载卡」
- 范围:卡片本体、组件(`ClientDownloadsCard.vue` 一类)、接口、i18n 键(`clientDownload*` 全部,含 `clientDownloadFastWith`)、后端与 core 实现,不得有任何相关残留。
- 上游 dist 里仍有这块,同步时不要补回,也不要只删 DownMan 那一行而留下整张卡。
- 核对:`grep -rn "clientDownload\|DOWNMAN" panel/src backend core` 必须为空;这些键同样从「缺失」中剔除。

### E. main 独有的后增功能,完整保留
上游没有;同步上游时不要当成「多出来的偏差」删掉、覆盖或破坏。
- **「不进 FakeIP 的域名」(档案 `dns.fakeIpFilter`)**:DNS 页第 2 张卡,条目原样写进 mihomo 的 `fake-ip-filter`(rule 模式写法),不做自动转换。仅适用于 mihomo;切到 sing-box 时整卡置灰(`panel/src/components/dns/DnsFakeIpFilterCard.vue` 的 `notMihomo`)。**sing-box 配置里没有对应规则是预期设计,不是功能缺失,严禁补充。** 校验在 `backend/internal/fakeipfilter`,渲染在 `backend/internal/mihomo/dnsconfig.go`;引用未注册的规则集时渲染跳过并进 `Warnings`,不让内核起不来。
- **节点端口(档案 `nodePorts`)**:一个节点一个本地监听端口,流量直连该节点、绕过所有分流;与「共享网络」(`profile.servers`)不是一回事。**mihomo 与 sing-box 两种内核下均须正常工作**:mihomo 侧并入现有 `listeners`,sing-box 侧渲染成「入站 + inbound 路由规则」且必须排在全局 `action:sniff` 之后。校验在 `backend/internal/nodeport`;监听非本机时认证必填。
- 六条与上游不一致的语义(维护者已确认,不要「修正」):左右栏一一对应、左栏随订阅实时同步、右栏保存后固定不变、失效节点只是不通、端口持久不按序号重算、监听 0.0.0.0 必须设认证。
- 回归测试落点:节点端口 sing-box = `core/internal/config/nodeport_e2e_test.go`,mihomo = `backend/internal/mihomo/buildconfig_test.go`;fakeIpFilter = `core/internal/config/fakeipfilter_singbox_test.go`(sing-box 产物里一条都不出现)与 `fakeipfilter_test.go`(mihomo)。
- 三语里另有一批自研键(`dnsFakeIpFilter*`、节点端口相关等),上游没有,保留。

### G. 整体不做:添加自定义 DNS(备用 DNS)
- `customDnsAdd` 键及三语文案 main 不补;面板不做「添加 DNS」按钮,不支持给同一处再加备用 DNS(上游存为 `fallbacks`,上限 4 条),也不改 DNS 相关后端;节点自定义 DNS 维持现有单条行为。
- 核对键集和引用时,`customDnsAdd` 从「缺失」中剔除(`verify-i18n.py` 的 `MISSING_PREFIXES` 已含);上游以后新增同类的备用 DNS 键也不补,发现新的就加进那份前缀表。
- `dnsUpstreamAdd`(上游 DNS / 地区组那套「添加 DNS 上游」,见 `DnsUpstreamCard.vue`、`ShareRegionDnsList.vue`)是**另一个键**,与本节无关,照常按上游保留、引用。
- 原因:涉及 DNS 底层,mihomo 与 sing-box 都要实测;sing-box 的 `domain_resolver` 只能挂一台,**备用没有对应写法**;收益只是备用容灾,不值得。
- 若以后要做,单独立项:先查清两种内核对备用 DNS 的支持,再在 mihomo 与 sing-box 下分别实测。

### H. 整体不做:多 WAN 出口管理
- 范围:上游 v0.1.512 起新增的多 WAN 出口管理整体不做。后端不实现候选 WAN 探测、mwan3/ubus/uci 读取、策略路由表/nftables 标记/Netlink 监听、WAN 出口绑定与自动故障切换、WAN 出口状态/摘要/事件、内核出口映射、备份导入后下发 WAN 出口映射;不新增 `/api/openbox/wan-exits*` 等接口或响应字段。
- 前端与三语:不做多 WAN 管理页面、卡片、候选 WAN 选择、WAN 状态/摘要、WAN 专属提示与三语键 (`multiWan*` / `wanExit*` / `wanExits*` / `preferredWan*` 等);上游以后新增同类键也不补,按缺失项剔除(已加入 `panel/scripts/verify-i18n.py` 的 `MISSING_PREFIXES`)。API Key 权限模块说明 `apiKeysModules.subscriptions.desc` 去掉「多 WAN 出口配置」(三语同步,已列入 `VALUE_DIFF_OK` 例外 H)。
- 档案/备份兼容:上游 profile 或备份带 `wanExits`、`wanExitsConfig`、`preferredWan` 等多 WAN 字段时忽略并剥离,不校验报错、不落库、不导出;现有备份导入不因它们失败。
- 脚本里的无状态多 WAN 清理(`openbox_clear_wan_rules`):照抄上游 526。它只删 Open-Box 受管的策略路由、nft 表并还原 sysctl,没有多 WAN 时什么也不做,不算实现多 WAN 管理。`openwrt/initd/openbox`、`debian/bin/openbox-ctl`、`scripts/uninstall.sh`、`scripts/update.sh` 四处必须逐字一致,并保留等价的一致性校验(自研后端是 `backend/internal/system/scriptparity_test.go`)。H 的 grep 核对范围(`panel/src backend core`)不包含脚本,不受影响。
- 不算多 WAN、仍照做:v0.1.512 订阅代理出口与「无出口」提示胶囊;v0.1.513 通用并发手动测速排队与状态反馈(多 WAN 定时计划/切网除外);v0.1.516 通用连接采集边界修复(多 WAN 出口摘要除外);v0.1.521 其余性能项(多 WAN Netlink/Reconcile 除外);现有 i18n 里关于 mwan3 的兼容说明(bypass 端口/终端分流)保留,不代表实现多 WAN 管理。
- 核对:`grep -rn -E "wan-exits|wanExits|wanExitsConfig|preferredWan|mwan3Detected|mwan3Valid|multiWan|multi-wan" panel/src backend core` 应无多 WAN 管理实现;已有 `mwan3` 兼容帮助文案除外。
- 原因:没有多 WAN / mwan3 真机可验证;WAN 切换与策略路由由 OpenWrt mwan3 / 系统网络层负责,不属于代理面板核心能力。

### I. LICENSE、授权/激活码、签名与验签:一律不作为前置条件

> LICENSE 文件、授权/激活码校验、签名与验签,在 main 上一律不作为发布、安装、升级、启动或使用功能的前置条件。缺失或校验不通过时,不得报错退出、拒绝安装、禁用或降级功能。

- 适用环节:发布(CI/打包校验)、安装(install.sh)、升级(update.sh、面板更新)、启动(面板/内核)、使用功能(面板/后端/核心),全部适用。
- **发布**:只强制 `manifest.json`、`geodata.tar.gz`、`SOURCE.txt` 三个;`LICENSE` 有就带、没有不挡发布(`build-geodata.sh` 的 `ensure_license` 只是顺手取一份,取不到只提示)。不要求签名、验签、签名文件。
- **安装/升级**:`install.sh` / `update.sh`(526 原文,不改)不因缺 LICENSE、缺签名文件、验签失败而拒绝安装或升级;包里没有 LICENSE 不是错误。
- **授权/激活码**:main 不做授权/激活码校验(激活接口固定返回「无需激活」),以后也不加;上游若新增相关门禁不跟。
- **使用**:面板/后端/核心运行时不得因缺 LICENSE、未签名/验签失败、无授权码而限制功能、拒绝启动或降级。
- 例外:`geodata.Store` 按 manifest 逐成员核 sha256、发布资产 sha256 校验属数据完整性校验,不是签名/验签,保留。
- 以后同步上游时,上游新加的 LICENSE、授权/激活、签名、验签类门禁(任一环节)都不跟,发现就从校验里去掉。
- 同步上游时这几处不要改回:`.github/workflows/release-backend.yml` 的必备文件清单(不含 LICENSE)、`scripts/bundle-geodata.py` 的断言(不要求 LICENSE)、`backend/packaging/build-geodata.sh` 的 `ensure_license`(只提示不挡)、`backend/internal/api/activation`(无需激活)。

### J. 内核与 geodata 的实现差异

以下是 main 与上游 v0.1.526 的有意差异（优先于对齐规则，同步上游时不要改回）：
1. **mihomo 内核**：上游直接改源文件；main 拆成「官方源码 + 补丁集」（`scripts/kernels/mihomo/`：官方源码 + overlay + 8 个主题补丁 + deps 分叉补丁重放）。
2. **业务优选**：mihomo 和 sing-box 两个内核都已删除（对应例外 C，批次 5）。
3. **geodata**：main 从 MetaCubeX 源码自行编译，所以 version/date 与 526 不同属正常现象。

仍与上游对齐：
- sing-box 同为「官方源码 + 补丁集」，版本一致（现 `1.14.4-openbox-72`）。
- geodata 的发布、安装、缓存格式一致（geodata.tar.gz + manifest.json、data/geo-cache、geoDate RFC3339）。
- 其余功能和改动，除例外清单另有规定外，按对齐上游处理。
- 多 WAN 出口管理（例外 H）上游 v0.1.512 起才有，main 两个内核的补丁集里从来没有，无需删。

### 非例外但属 main 独有的项（汇总，免得以后搞错）

以下不属于例外字母，但确实是 main 与 526 不同的地方，统一记在这里，改代码/同步上游时对照：

1. **旧布局启动自愈（一次性迁移兼容）**：`backend/cmd/openbox-backend/georepair.go`、`geomigrate.go`，526 没有。只为 main 自己的历史（v1.1.501–581 根 `geodata/` 布局）在旧版面板自更新后把 Geo 迁到 `panel/server/resources/geodata`：只在新布局缺失且旧根存在时触发；暂存与旧根按 date 取新（相同取暂存）；逐成员核 sha256 后原子改名；校验通过且 journal healthy 才删旧根；两源皆无时照常启动并报错。等旧版本升级窗口过去后可删。
2. **尚未补齐的差距（不是例外，要补）**：
   - components.json 发布：526 有、main 还没发（发版冻结中）。方案 A（不改 update.sh）真机证明旧版静默回退整包并升级成功后解冻，在发布流水线补上 components.json 与组件资产。
   - status.stage：526 空闲是 `"idle"`，main 是 `""`；待预检后改齐。

## 4. 跟进上游的流程

1. 在 `catch-up-upstream` 拉取上游最新 release;从 `panel/dist` 提取键集与引用。
2. 与 main 对比,先按 A~E、G~J 剔除例外,再处理差异。
3. 前、后端分别对齐;改动以 patch 交付,基于最新 `origin/main`。
4. 合并后复核:A~E、G~J 没被改回(D 的 grep 为空;E 两项功能在,fake-ip-filter 在 sing-box 下仍置灰且没生成规则;G 的 `customDnsAdd` 三语里没有、`grep -rn "customDnsAdd" panel/src backend core` 为空,别拿 `customDns`(单条 DNS 的 helper,`helper/customDns.ts`)或 `fallbacks`(评分长文案里就有这个词)当关键字;H 的 `grep -rn -E "wan-exits|wanExits|wanExitsConfig|preferredWan|mwan3Detected|mwan3Valid|multiWan|multi-wan" panel/src backend core` 为空)。
5. **三语取值**:简体、繁中、English 都取同一最新版本 `panel/dist` 里的对应语言包,三者互不相同(v0.1.511:`zh` md5 `1253d4ea`(简体)、`zh-tw` `b0c4e520`(繁体)、`en` `ca559c6c`)。解压时按 `zh-tw-` 优先匹配;用 `${f%%-*}` 这类截断会把 `zh-tw-*.js` 写成 `zh.js` 并覆盖简中,曾因此误判「511 的简中被繁体覆盖」,不要再用那种写法。
6. **改完 i18n 必须跑闸门**:`python panel/scripts/verify-i18n.py --upstream <解压后的目录>`,退出码 0 才算对齐。它查三语键集一致、占位符逐语言对照上游、空值/重复键、繁简特征反串,并把「已知缺键」放在 `panel/scripts/i18n-pending.txt`——补完一个删一行,清空即完全对齐。
   比对上游之前它先验上游那三份本身:zh 若命中繁体特征字、或 zh 与 zh-tw 解析结果完全相同,直接报错——喂错包会把两千多条文案误判成「不一致」,先挡住比事后排查省事。

## 5. 红线

- 不用上游压缩后的 `index.mjs`、官方 `openbox-core` 二进制来对齐实现。
- 不碰授权绕过;不加激活机制。
- 不 force push;不删分支或 tag;不改动 `catch-up-upstream` 上的上游备份 release。
- 详见 `core/HANDOFF.md` 第五、六节。

## 6. main 当前状态（截至 2026-12-15）

### 已对齐并在真机验证（`.5` v0.1.511 与 `.6` 并排）

- 部署路径（`2351ab19`）：mihomo 部署为单次状态检查 + 等控制接口（答过即成功），失败恢复原内核设置，stage=start，无晚崩盯防；sing-box 部署 0/1/2 秒崩 → `verify` 回滚、3 秒 → 先 `running` 再 `verify`、8 秒 → `verify`、20/50 秒不回滚；`auto_redirect` 部署期降级（0/1/2 秒）与晚崩降级（3/8 秒）成功返回 `running` + `warning`。
- 内核看门狗熔断（`2351ab19`，新增 `internal/kernelwatchdog` / `internal/kernelrestart`）：`[watchdog]` 约 60 秒一拍、刚重启内核 60 秒宽限、首次异常自动拉起、10 分钟内再次异常熔断（停内核 + 恢复直连 + 关自启 + 状态 `verify`），文案逐字对齐 511；`corewatch` 已删除，status 不再返回 `coreWatch`。
- 响应字段：部署成功 `message` 为空串（`879e7f6f`）；mihomo 成功响应带 `"kernel":"mihomo"`、响应体无 `rolledBack`（`a30083f9`）；sing-box 降级 state message 记 warning 文案。
- mihomo `auto_redirect` 降级（`0043`）：入口 nft 预检失败（`openbox>=8`）/ 启动期 TUN 失败（`openbox>=14`，`/openbox/tun`）→ 共用门槛（`auto-redirect` 为真、无绕过端口 `bypassPorts`/`bypassPortsWhitelist`、无启用的终端分流；**不读 `nodePorts`**）→ 关 `tun.autoRedirect` 重建并复检，成功返回 `warning`、`message:""`、落盘 `auto-redirect:false`（`mihomo.inputs` 仅写 64 位输入指纹，warning 在部署响应里）；mihomo 降级 state message 为 `""`。预检 `no buffer space available` 不重试（按 511 实测）。
- sing-box 纯 tun 防回环（`0046` / `c77edf18`）：无 `auto_redirect`（纯 tun / 降级 / DNS「禁用」）时生成 `route.default_mark=33554468`（`0x02000024`），`auto_redirect` 开时维持 `tun.auto_redirect_output_mark=33554468`、route 不写 `default_mark`；`route.auto_detect_interface` 按 511 保持 `false`。已与 `.5` 并排验证纯 tun 无 DNS 回环（`.6`/`.5` 均 CPU 0%、`ip route get mark 0`→tun、`mark 0x2000024`→br-lan），`.6` 测试后已还原。
- 更早已对齐：出站撞名、订阅分享、日志 4 KiB 截断等（见 UPSTREAM-DIFF.md 与 git log）。

### 待跟进

- **TIME_WAIT 差异**：9095 短连接已由 `0048`（`9cd30e70`）对齐 511，待新版本发布后复测。
- **推送记录核实（2026-12-15）**：`origin/main` 上 `0043`→`e868b22c`、`0044`→`b37dd172`、`0045`→`71100102`、`0046`→`c77edf18`、`0048`→`9cd30e70`（Backend CI #653 绿）五个独立提交按序均在。

### 已知未验证（无 511 依据或未上真机）

- 熔断细分窗口（首次拉起、恢复失败、10 分钟边界）：仅 `.5` 早期零散实测 + 单测；`.6` 只测主路径。
- 看门狗其余分支（自启关闭 / 部署进行中不动作等）：未真机验证。
- 瞬时错误 / tun 重试（sing-box 2/5/10s、原样再起 1 次）：无 511 实测依据，462 有，main 保留未测；mihomo 瞬时重试同理。
- mihomo 启动期 TUN 失败（`/openbox/tun`）触发点：仅单测 mock，未上真机（不替换内核二进制伪造响应）。
- 版本 `<8` 不降级、只配 `nodePorts` 仍降级：单测覆盖；`.6` profile 未配置节点端口，未上真机。

## 7. 性能回归断言与并排模板（2026-12-16）

性能审计的长期机制落在 `tools/perf/`，不改业务对齐口径：

- `tools/perf/alignment-template.tsv`：逐项填写 `路径 / 462方法 / main方法 / 对账状态 / 成本 / .5并排值 / .6并排值 / 根因处理 / 证据路径 / 补丁编号`；没有数据写“未测”或“未调用/无数据”，不得留空。
- `tools/perf/release-side-by-side.md`：补丁交付前必须附 `.5`（511）与 `.6` 并排数据，写清中位数、样本数、状态码、失败样例、实测/推断/静态对账/未测分类。
- `tools/perf/window_guard.py`：采样窗口起止快照与比较；起止不一致整窗标“无效，需重测”。

### 7.1 第 6 条点名的三项断言

| 断言 | 落点 | 失败信息 | 建议级别 |
|---|---|---|---|
| 固定配置跑一次 penetration，decompile 子进程数≤1、耗时≤5s | `backend/internal/penetration/perf_assertions_test.go` `TestPerfPenetrationDecompileBudget` | 明确输出 decompile 次数、耗时、上限、计数文件 | 硬失败（Linux CI） |
| 空闲 60s，9095 新建连接接近 0（允许≤2） | `backend/internal/kernelhttp/kernelhttp_test.go` `TestPerfIdle60sNoNew9095Connections`；真机可选 `tools/perf/assert_perf.py` | 明确输出空闲秒数、before/after 端点计数、上限 | CI fixture 硬失败；真机 job 告警（环境噪声） |
| 纯 tun 配置含 `route.default_mark` | `core/internal/config/build_tun_vectors_test.go` `TestBuildTunOutputMark` | 明确输出 profile、route.default_mark、tun 标记 | 硬失败（纯逻辑断言） |

### 7.2 触发方式

- 普通 CI：`.github/workflows/perf-assertions.yml` 的 `kernel-fixtures` 与 `core-tun` job 在 push/PR 和手动 `workflow_dispatch` 时自动运行前两项与第三项；`assert` job 运行静态机制断言和 panel gzip 断言。
- 真机 9095 可选 job：Actions 手动触发 `workflow_dispatch`，勾选 `run_device_9095=true`；需要仓库 secrets `OPENBOX_PERF_DEVICE_HOST` 与 `OPENBOX_PERF_SSH_KEY`，只读访问 `/proc/net/tcp*`，默认 60 秒、允许新建端点≤2。
- 本地复现：
  - `go test ./internal/penetration -run '^TestPerfPenetrationDecompileBudget$' -count=1 -v`
  - `go test ./internal/kernelhttp -run '^TestPerfIdle60sNoNew9095Connections$' -count=1 -v`
  - `go test ./internal/config -run '^TestBuildTunOutputMark$' -count=1 -v`
  - `python tools/perf/assert_perf.py --host 192.168.2.6 --seconds 60 --max-new 2`

### 7.3 级别建议

- penetration decompile 固定 fixture：**硬失败**。固定输入、无网络/真机，超过 1 次或 5s 说明缓存或路径明显退化。
- 纯 tun `route.default_mark`：**硬失败**。纯配置生成断言，缺标记会直接导致回环风险。
- 9095 空闲 CI fixture：**硬失败**。进程内 httptest 固定服务，60s 内新增连接>2 代表连接池被破坏。
- 9095 真机手动 job：**告警优先/可选硬失败**。真机后台流量、SSH 和其他系统任务可能产生噪声；建议先告警并记录 before/after，连续两次超阈值再人工确认。
