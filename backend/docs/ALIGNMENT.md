# 与上游对齐:口径与有意例外(唯一正本)

其他文档(HANDOFF、STATUS、UI-ALIGN、core/HANDOFF、各 README)只链接这里,不再各抄一份。
历史记录见 `git log` 与 tag `docs-before-cleanup-*`。

放在 `backend/docs/` 是有意的:同步脚本每次会用上游覆盖根 `docs/`,只有 `core`、`backend`、`.github/workflows`、`scripts` 这几个 KEEP 目录和 `panel/` 不会被覆盖。

## 1. 基准与分支

- 仓库 timeflysoon/Open-Box，上游 liandu2024/Open-Box。`catch-up-upstream` 只拉取上游，自研只在 `main`。
- 上游只有编译后的 `panel/dist`，没有源码；键集和引用从 dist 提取。
- 上游自 v0.1.463 起后端是闭源 Go 二进制；v0.1.462 是最后一版 Node 明文后端，仅作历史参考，不再作为对齐基准。
- main 已从上游 v0.1.526 起步完成本轮 v0.1.526 → v0.1.530 增量对齐；上游改动范围以 `catch-up-upstream` 的 `6a7183b8`（526）→ `066d70c7`（530）为准。
- 以上游 v0.1.530 行为为验收口径；上游以后新增的版本不在本轮范围。

## 2. 对齐口径

- 除 A~J 外，其余部分均须与上游 v0.1.530 对齐；main 没有其他自有键，也没有其他有意缺失的键。
- 涉及前后端依赖的，前、后端要分别对齐上游，确保依赖完整、兼容、协同运行正常。
- A~J 优先于对齐规则：同步上游时不改回、不补回；核对键集和引用时不当作缺失、多余或错误。
- 拿不准的地方不要停：按「对齐上游 v0.1.530」定结论；反推不出就换方法继续反推（看 dist 的键与结构、跑上游基准面板观察实际行为、真机核对）。只有触碰红线才停。
- 对账方法：`panel/scripts/cmp-upstream-i18n.py`（键集）、`panel/scripts/cmp-upstream-refs.py`（引用）。注意「main 引用、上游未引用」这个方向**不可采信**：dist 压缩后键名走短名映射，字面量 grep 不到。

### 2.1 逐项增量对齐规则

1. 以 main 现状为起点；上游改动范围看 `catch-up-upstream` 的 `6a7183b8`（526）→ `066d70c7`（530）。
2. 526 与 530 不一致的，按 530 行为做增量调整，验收只认 530。
3. 530 新增的功能，直接看 530 行为，做等效自构。
4. 更新日志没写、但 dist / 脚本里有的改动，同样要对齐。

### 2.2 每项开工前先交「预检表」，不允许先测

每一项开工前，先交出下面这张预检表（再动手/测）：

| 项目 | 526 行为（dist / 脚本出处或 .7 实测） | main 现状（文件:行号） | 预测 530 | 需要测的格子 |
|---|---|---|---|---|

交付要求：
- 526 行为写到 dist 文件/函数名、脚本出处或 `.7` 实测；main 现状写到 `文件:行号`。
- 先交预检表 → 再对照实现/测试 → 按「项目 / 526（出处） / 530（实测） / main / 处理」并排交付。
- 三语文案（简体中文、繁体中文、English）同样需与上游对齐；mihomo 与 sing-box 内核下也均需对齐上游。
- 改动以 `.patch` 形式保存至 `E:\Projects`，维护者自行验证通过后直接推送。
- 未实测的项不得写成「已通过」；交付时附预检表、差异清单、未验证项清单。

## 3. 有意例外 A~J

> 原例外 F（cleanup / vterm 记账）已取消：uninstall.sh 的 cleanup 块、cleanup 子命令、internal/cleanup 包、vterm 落盘记账（terminal-net）及其 Recover/Guard 不得补回；虚拟终端保持 main 现有实现，脚本对齐 530。原 G、H 已顺延改为 F、G。

**有意例外（A~J 均为「与上游对齐」的例外，优先于对齐规则；同步上游时不要改回，也不要补回；核对键集时不得当作缺失、多余或错误）**

### A. 键保留，main 有意不引用
- 激活码类、comingSoon 的键。
- 教程类的键（tutorialButton / tutorialHint / tutorialChecking / tutorialCheckFailed / tutorialCount / tutorialLatest / tutorialChannelLink / tutorialRefresh / tutorialEmpty）：后端设置页顶部不放「使用教程」按钮（YouTube 图标），也不做教程视频列表相关的面板与后端。
- marketPromo、aiRelayLabel、aiRelaySubscription、aiRelayOnDemand（上游已不引用，main 也不引用）。

### B. 键保留，但 main 的显示或代码有意不同
- 链式代理空状态：不显示「安格超市」链接。文案「没有住宅 IP？去 安格超市 买一个」改成「还没有链式代理。」；`ChainProxyManager.vue` 若出现 `chainProxyEmptyHintSuffix` 或该链接，删除这处引用，键保留。
- 概览页顶部文案：
  - 「机场、VPS 安格超市 | 原生住宅 IP TOPIP」改为「Open-Box <本机安装版本>」，与后端设置内核卡片标题的版本号一致。
  - 「AI 中转站 · 订阅服务 SUPERDOOR | 按需付费 OPENDOOR」改为当前运行内核的版本号，与后端设置内核卡片完全一致。
- 现状补充：订阅空状态同样不显示安格超市（`subscriptionEmptyHint`）；`subscriptionEmptyHintSuffix`、`marketName` 保留但不引用；`MarketLink.vue` 与 `constant/market.ts` 已删除。`verify-i18n.py` 的 `EMPTY_OK` 对 `chainProxyEmptyHintSuffix` 放行空值检查，`VALUE_DIFF_OK` 登记了 `subscriptionEmptyHint`。

### C. 整体不做：键、面板、后端、core 全部没有
- 「业务优选」一切都不要：设置页「业务优选」卡、概览页「业务优选」统计卡、内核按连接证据选路，以及对应的接口、档案字段和三语键。
- 按前缀识别，上游以后新增同类的键也不补：businessOverview*、businessPreference*、businessSettingsHelp*、businessReliabilityHalfLife、businessPerformanceTtl、bandwidthHelpCurrentBusiness。
- ipTypeBusiness（商业宽带）与业务优选无关，照常按上游保留。
- 核对键集和引用时，把以上键从「缺失」中剔除。

### D. 整体移除「客户端下载卡」
- 范围：组件、接口、i18n 键（含 clientDownloadFastWith）、后端实现，不得有任何相关残留。
- 核对键集和引用时，这些键同样从「缺失」中剔除。
- 「已配对客户端」「共享给客户端」不属于 D，照常做。

### E. main 独有的后增功能，完整保留
- 「节点端口」与「不进 FakeIP 的域名 fake-ip-filter」，功能、i18n 键及全部关联实现不得因对齐上游而被删除、覆盖或破坏。
- 「节点端口」同时适用于 mihomo 与 sing-box 内核，两种内核下均须正常工作。
- 「不进 FakeIP 的域名 fake-ip-filter」仅适用于 mihomo 内核，切到 sing-box 时卡片置灰。sing-box 配置中不存在对应规则属于预期设计，不是功能缺失，严禁补充。
- 六条与上游不一致的语义（维护者已确认，不要「修正」）：左右栏一一对应、左栏随订阅实时同步、右栏保存后固定不变、失效节点只是不通、端口持久不按序号重算、监听 0.0.0.0 必须设认证。

### F. 整体不做：「添加 DNS」按钮（customDnsAdd）
- 订阅、终端分流、链式代理三处自定义 DNS 保持单条，不加「添加 DNS」按钮、不支持备用 DNS。
- customDnsAdd 键在简体、繁体、English 三语里都不要。对账时它不算缺失，再出现就删。
- dnsUpstreamAdd（地区组、「DNS 设置」页）是另一个键，照常保留。

### G. 整体不做：多 WAN 出口管理
- 范围：上游 v0.1.512 起新增的多 WAN 出口管理整体不做。不实现候选 WAN/接口探测、mwan3/ubus/uci 读取、策略路由表/nftables 标记/Netlink 监听、WAN 出口绑定与自动切换、WAN 出口状态/摘要/事件、内核出口映射及备份导入后的 WAN 出口下发；不新增相关接口、面板、档案/备份字段和三语键。
- 兼容：上游 profile / 备份带 wanExits、wanExitsConfig、preferredWan 等多 WAN 字段时忽略并剥离，不校验报错、不落库、不导出；现有备份导入不因它们失败。
- 不属于 G、照常做：订阅代理出口与「无出口」提示胶囊；通用手动测速排队与状态反馈（多 WAN 定时计划/切网除外）；通用连接采集边界修复（多 WAN 出口摘要除外）；v0.1.521 其余性能项（多 WAN Netlink/Reconcile 除外）；现有 mwan3 兼容帮助文案保留，不代表实现多 WAN 管理。
- 脚本里的无状态多 WAN 清理（openbox_clear_wan_rules）：照抄上游 530。它只删 Open-Box 受管的策略路由、nft 表并还原 sysctl，没有多 WAN 时什么也不做，不算实现多 WAN 管理。openwrt/initd/openbox、debian/bin/openbox-ctl、scripts/uninstall.sh、scripts/update.sh 四处必须逐字一致，并保留等价的一致性校验。G 的 grep 核对范围（panel/src backend core）不包含脚本，不受影响。
- 核对：grep -rn -E "wan-exits|wanExits|wanExitsConfig|preferredWan|mwan3Detected|mwan3Valid|multiWan|multi-wan" panel/src backend core 应无多 WAN 管理实现；上游以后出现多 WAN 三语键时加入 verify-i18n.py 的 MISSING_PREFIXES，不补三语。
- 原因：没有多 WAN / mwan3 真机可验证，WAN 切换与策略路由由 OpenWrt mwan3 / 系统网络层负责，不属于代理面板核心能力。

### H. 不设 LICENSE / 签名类强制限制
- LICENSE 文件、授权/激活码校验、签名与验签，在 main 上一律不作为发布、安装、升级、启动或使用功能的前置条件。缺失或校验不通过时，不得报错退出、拒绝安装、禁用或降级功能。
- sha256 等完整性校验照常保留，不属于本条限制。
- 527 的 Ed25519 验签、528 的验签工具兼容修复整体不做：不安装、不依赖、不提示安装 openssl-util（OpenSSL 3），不移植验签器选择、签名清单校验和“缺验签工具拒绝回退”的分支。
- 组件按需升级、完整包升级、回退都不得以验签工具为前提，sha256 校验（含完整包的双镜像摘要确认）照常保留，报错文案里不提 openssl-util。
- 注意：上游 530 的 prepare_go_component_update 里 `[ -n "$RELEASE_VERIFIER" ] || return 1` 这一行不能照抄，否则 main 的组件按需升级会失效。
- 脚本里的其他改动照常对齐；随包 Node 用的 `OPENSSL_CONF=/dev/null` 与本条无关，保留。
- 同步上游时这几处不要改回：`.github/workflows/release-backend.yml` 的必备文件清单（不含 LICENSE）、`scripts/bundle-geodata.py` 的断言（不要求 LICENSE）、`backend/packaging/build-geodata.sh` 的 `ensure_license`（只提示不挡）、`backend/internal/api/activation`（无需激活）。

### I. 内核与 geodata 的实现差异
- mihomo：上游直接改源码；main 为「官方源码 + 补丁集」（`scripts/kernels/mihomo/`）。
- 业务优选：两个内核均已删除（例外 C）。
- geodata：main 自行从 MetaCubeX 源码编译，version/date 与上游不同。
- 其余（含版本、发布/安装/缓存格式）按对齐上游 v0.1.530 处理，另有例外的除外。

### J. 整体不做：排错工作台与 AnGe-Chrome
- 范围：「排错」入口与工作台、实测浏览器 (AnGe-Chrome) 及其设置项、四层关联域名检查器、临时换节点、排错代理入站。面板、接口、后端、core、档案/备份字段和三语键全部不做，也不需要部署 AnGe-Chrome 容器。
- 按前缀识别，上游以后新增同类的键也不补：troubleshoot*、angeChrome*。核对键集和引用时从「缺失」中剔除，并加入 verify-i18n.py 的 MISSING_PREFIXES。
- 接口：/api/openbox/ange-chrome/*、/api/openbox/troubleshoot/* 不实现。
- 兼容：上游 profile / 备份带排错或 AnGe-Chrome 字段时忽略并剥离，不报错、不落库、不导出。
- 527「清洗内部出站标签」：只为排错功能引入的标签不做；main 现有界面或日志也会出现的内部标签，照常对齐。
- 核对：grep -rn -E "ange-chrome|angeChrome|api/openbox/troubleshoot" panel/src backend core 应无实现。

除 A~J 外，main 没有其他自有键，也没有其他有意缺失的键；其余内容全部与上游对齐。

## 4. 跟进上游的流程

1. 在 `catch-up-upstream` 拉取上游最新 release;从 `panel/dist` 提取键集与引用。
2. 与 main 对比,先按 A~J 剔除例外,再处理差异。
3. 前、后端分别对齐;改动以 patch 交付,基于最新 `origin/main`。
4. 合并后复核:A~J 没被改回(D 的 grep 为空;E 两项功能在,fake-ip-filter 在 sing-box 下仍置灰且没生成规则;F 的 `customDnsAdd` 三语里没有、`grep -rn "customDnsAdd" panel/src backend core` 为空,别拿 `customDns`(单条 DNS 的 helper,`helper/customDns.ts`)或 `fallbacks`(评分长文案里就有这个词)当关键字;G 的 `grep -rn -E "wan-exits|wanExits|wanExitsConfig|preferredWan|mwan3Detected|mwan3Valid|multiWan|multi-wan" panel/src backend core` 为空)。
5. **三语取值**:简体、繁中、English 都取同一最新版本 `panel/dist` 里的对应语言包,三者互不相同(v0.1.530: 以当前 dist 三份语言包为准)。解压时按 `zh-tw-` 优先匹配;用 `${f%%-*}` 这类截断会把 `zh-tw-*.js` 写成 `zh.js` 并覆盖简中,曾因此误判「511 的简中被繁体覆盖」,不要再用那种写法。
6. **改完 i18n 必须跑闸门**:`python panel/scripts/verify-i18n.py --upstream <解压后的目录>`,退出码 0 才算对齐。它查三语键集一致、占位符逐语言对照上游、空值/重复键、繁简特征反串,并把「已知缺键」放在 `panel/scripts/i18n-pending.txt`——补完一个删一行,清空即完全对齐。
   比对上游之前它先验上游那三份本身:zh 若命中繁体特征字、或 zh 与 zh-tw 解析结果完全相同,直接报错——喂错包会把两千多条文案误判成「不一致」,先挡住比事后排查省事。

## 5. 红线

- 不用上游压缩后的 `index.mjs`、官方 `openbox-core` 二进制来对齐实现。
- 不碰授权绕过;不加激活机制。
- 不 force push;不删分支或 tag;不改动 `catch-up-upstream` 上的上游备份 release。
- 详见 `core/HANDOFF.md` 第五、六节。

## 6. main 当前状态（截至 2027-01-01）

- 基准：上游 v0.1.530；main 已完成 v0.1.526 → v0.1.530 增量对齐，验收只认 v0.1.530。
- 真机三台：`.5` main 自研（当前部署 v1.1.583 + 本轮 530 增量后端/面板，经现场 API 并排复核）、`.6` 上游 v0.1.530、`.7` 已从干净 v0.1.526 基线实测升级到本轮 v0.1.530 构建，面板端口均为 3036。
- 本轮口径修正（按 `.6` 实测）：`/api/openbox/profile` 的 `routingRevision` 在响应顶层且为完整 64 位 SHA-256；`clientFakeIpRange` 仅拒绝 `0/8`、`127/8`、`169.254/16`、`198.19/16`、`224/4`、`240/4` 及路由器 FakeIP 重叠段，合法 CIDR 保存为网络地址；具体证据见 `backend/STATUS.md` 与 `E:\Projects\openbox-530\reports\DELIVERY-530-FINAL.md`。
- 历史 511 对齐结论保留在 `git log`、`backend/STATUS.md` 与 `backend/docs/RECONCILE-*`；不再作为本轮验收依据。
- 本轮进度、差异清单、测试证据与未验证项按任务书交付，详见 `E:\Projects\openbox-530\reports\DELIVERY-530-FINAL.md`。

## 7. 性能回归断言与并排模板（2026-12-16）

性能审计的长期机制落在 `tools/perf/`，不改业务对齐口径：

- `tools/perf/alignment-template.tsv`：逐项填写 `路径 / 526方法 / main方法 / 对账状态 / 成本 / .5并排值 / .6并排值 / 根因处理 / 证据路径 / 补丁编号`；没有数据写“未测”或“未调用/无数据”，不得留空。
- `tools/perf/release-side-by-side.md`：补丁交付前必须附 `.5`（main）与 `.6`（上游 530）并排数据，写清中位数、样本数、状态码、失败样例、实测/推断/静态对账/未测分类。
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
