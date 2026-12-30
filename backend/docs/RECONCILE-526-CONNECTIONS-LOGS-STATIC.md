# 连接页签 / 日志页签对齐 526

日期：2026-12-30
范围：连接 → 路由（已完成，仅回归忽略）、连接页签（分组、排序、格式化查询、连接设置、隐藏连接、暂停、删除）、日志页签（分组、级别筛选、格式化查询、日志设置、下载、暂停、清空）。A~H 例外未改动。

## 1. 静态预检（462 / main / 526）

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 1. 路由页签（格式化查询、百度、Google、ChatGPT、Telegram） | 462 `panel/server/index.mjs:375` 的 controller-ws 提供 `/connections`、`/logs` 通道；前端为旧版四个快捷站点 | `RulesCtrl.tsx` 上轮已改为 `normalizeRuleTarget` + 四站点 `activeSites` 一键写入；`RouteComparison.vue` 已做去抖/竞态/端口对齐 | 与 main 上轮结果一致（526 `ConnectionWorkspacePage.pretty.js:902-980` 的 `RulesCtrl` 同款） | 上一轮已完成，本轮只作回归忽略 |
| 2. 连接页签分组切换（不分组 / 按目标 / 按终端） | 462 后端 `server/index.mjs:375` 提供 `/connections`；前端旧版分组页签 | `ConnectionTabs.vue` + `constant/index.ts:129` 枚举顺序 `DEVICE`、`TARGET`：不分组 / 按终端 / 按目标；`connectionGroups.ts` 分组/子组逻辑与上游同构 | 526 `pretty:294-375` 的 `LogTabs`/`ConnectionTabs` 同款枚举顺序；`connectionsByDevice`、`connectionsByTarget`，默认 `DEVICE`，页签不带数字 | 三语页签文案/顺序/默认态；切换后组数、组标题、展开收起；两内核 |
| 3. 连接页签排序（终端/出站节点/目标/连接时间/类型/进站速率/出站速率） | 462 `/connections` 通道；前端旧版排序 | `ConnectionCtrl.tsx:38-116` 用 `connectionSort`；`store/connections.ts:161-200` 的 `sortTypeOptions` 取当前视图可见列；默认卡片列给出 7 项：终端/出站节点/目标/连接时间/类型/进站速率/出站速率；升降序、存储键同 526 | 526 `pretty:480-545` 的 ConnectionCtrl、`runtime-streams` 的 `M3/Zn/Wn/Vi`：排序项取当前卡片/表格视图列，默认卡片 7 项，缺省 `downloadSpeed` 降序 | 三语 7 项名称/顺序；逐项切换排序；升降序图标与顺序；刷新记忆；两内核 |
| 4. 连接页签格式化查询 | 462 `/connections` 通道；旧版搜索框 | `ConnectionCtrl.tsx` Sparkles 按钮执行 `normalizeRuleTarget(value).replace(/:\d+$/,'')`，tooltip `ruleFormatQuery` | 526 `pretty:560-577` 同款按钮、同表达式、同 tooltip | URL + 端口输入点击后归一化；列表过滤结果；三语；两内核 |
| 5. 连接页签连接设置 | 462 后端连接流；旧版设置入口 | `ConnectionCtrl.tsx` 齿轮打开 `connectionSettings` 弹窗：PC/移动端样式、隐藏 DNS 劫持连接（`hideDnsConnections` + hint）、card/table 列自定义、`SourceIPLabels`；离开页面关闭 | 526 `pretty:4479-4650` 的 `ConnectionSettingsDialog` 同字段、同文案键、同布局与页签 | 三语弹窗标题/字段/hint/页签；PC/移动样式下拉；打开关闭；两内核 |
| 6. 连接页签隐藏连接 | 462 连接流；旧版控制栏 | `ConnectionCtrl.tsx:250-270` 切换 `quickFilterEnabled`，`quickFilterRegex` 默认 `direct\|dns-out`，`LinkIcon/LinkSlashIcon` + `updateTip(showConnection/hideConnection)` | 526 `pretty:579-610` 同款开关、默认正则、同图标/tooltip 切换 | 点击图标/tooltip 切换；过滤日志连接；再次点击恢复；两内核 |
| 7. 连接页签暂停图标 | 462 连接流持续推送 | `ConnectionCtrl.tsx:270-285` 切换 `isPaused`；暂停冻结 `displayConnections`，恢复同步最新 `activeConnections`；Pause/Play 图标切换 | 526 `runtime-streams` 的 `J1/$S` + `pretty:590-600` 同款冻结/恢复与图标 | 暂停期间列表冻结、恢复显示新连接；三语/两内核 |
| 8. 连接页签删除图标 | 462 `server/index.mjs:375` 连接关闭代理 | `ConnectionCtrl.tsx:36-48,280-292` 的 `handlerClickCloseAll`：全量视图 `disconnectAllAPI()`，筛选视图仅逐条关 `renderConnections`；`XMarkIcon` | 526 `pretty:468-476` 的 `hl` 同逻辑 | 无筛选删全部；有筛选只删可见；关闭后列表清空；两内核 |
| 9. 日志页签分组（不分组 / 按目标 / 按终端） | 462 `server/index.mjs:375` `/logs` 升级代理；旧版日志页 | `LogTabs.vue` + `store/logs.ts`：`logGroupMode` 默认 `none`，存 `logs/group-mode`；选项顺序不分组/按终端/按目标；`useLogGroups.ts` 支持子组 | 526 `pretty:294-330` 同款 keys、同枚举顺序、同持久化键，默认 `none` | 三语文案/顺序/默认态；不分组/分组切换与展开；两内核 |
| 10. 日志页签等级筛选（全部等级/跟踪/调试/信息/警告/错误/致命/严重异常） | 462 `/logs` 通道；旧版日志级别 | `LogsCtrl.tsx:33-85,166-180,215-231`：sing-box 7 级 + 全部；mihomo `debug/info/warning/error` + 全部；`silent` 不进筛选项；未知级别并入；`warn→warning` 归一 | 526 `pretty:728-760,838-875` 的 `Za/logLevels` 与 `Cl` 同款；`GM` 归一 `warn` | 三语逐项核对 8 项（sing-box）与 mihomo 实际项数；逐级筛选；未知级别追加；两内核 |
| 11. 日志页签格式化查询 | 462 `/logs` 通道；旧版搜索框 | `LogsCtrl.tsx:185-215` 同连接页表达式 + tooltip `ruleFormatQuery`；搜索历史最多 5 条、1.5 秒防抖写入 | 526 `pretty:882-900` 同按钮/表达式/tooltip | URL+端口归一化；过滤结果；历史记录；三语；两内核 |
| 12. 日志页签日志设置 | 462 `/logs` 通道；旧版设置入口 | `LogSettingsDialog.vue`：`logSettings` 弹窗，PC/移动布局、`logReceiveLevel` 下拉（变更重启日志 WS）、打开聚焦首项、离开日志页关闭 | 526 `pretty:7736-7760,8188-8268` 同字段/存储键/接收等级/聚焦/卸载关闭 | 三语字段；布局切换并持久化；接收等级重启流；两内核 |
| 13. 日志页签下载日志 / 暂停接收 | 462 `/logs` 通道；旧版控制按钮 | `LogsCtrl.tsx:88-140`：下载 `seq/time/type/rawPayload` Tab 拼接、文件名 `YYYY-MM-DD HH-mm-ss.log`；暂停 `isPaused` 丢帧并 `seq++`，恢复不补回 | 526 `pretty:7780-810` 的 `kl/$l` 与 `runtime-streams` 的 `$S` 同逻辑 | 下载内容列/序号；暂停冻结、恢复继续；三语 aria；两内核 |
| 14. 日志页签清空日志（发现并修复） | 462 `/logs` 通道；旧版清空按钮 | **修复前** `LogsCtrl.tsx` 直接 `logs.value=[]`，`logsTemp` 缓冲/500ms 节流未取消、`seq` 不归零；`initLogs` 重连未取消节流；搜索防抖未在卸载取消 | 526 `runtime-streams` 的 `$M`（导出 `bq`）：`mr.cancel(); As=[]; Mi.value=[]; Bi=1`；`ZM/initLogs` 取消节流并重置缓冲/序号；`pretty:804` 清空调用该函数；`pretty:822` 卸载取消防抖 | 日志产生后立刻清空：列表为空、500ms 旧缓冲不回闪、下一条 `seq=1`；切换接收等级/重进页面同样清理；三语/两内核 |
| 15. 日志接收过滤（发现并修复） | 462 `/logs` 通道 | **修复前** `store/logs.ts` 直接入库；没有过滤 sing-box `provider is Classical...` 提示 | 526 `runtime-streams` 的 `XS` 正则 `^.+ provider is Classical, only matching (?:domain rules in fake-ip-filter|it contain domain rule)$`；命中不入库、不占 `seq`；`pretty:793` 接收路径同款 | 静态比对正则与入库路径；构建产物包含该正则；两内核 |

## 2. 改动

- `panel/src/store/logs.ts`：
  - 新增模块级 `logSeq` 与 `clearLogs()`（取消 `sliceLogs` 节流、清空 `logsTemp`/`logs`、序号归 1），对齐 526 `$M`。
  - `initLogs()` 重新启动前调用 `sliceLogs.cancel()` 并重置 `logSeq`/缓冲，避免旧批次串入。
  - 新增 `isSuppressedLog` 正则过滤 sing-box Classical 提示（与 526 `XS` 同表达式），命中不入库、不占序号。
- `panel/src/components/sidebar/LogsCtrl.tsx`：
  - 清空按钮由 `logs.value=[]` 改为调用 `clearLogs`。
  - `onBeforeUnmount` 取消耗时搜索防抖，对齐 526 `Nn(() => s.cancel())`。
- 其余预检项与 526 一致，未改动；A~H 例外未触碰，三语 i18n 键文件未改。

## 3. 真机对照与验证

- 环境：`.5` 上游 v0.1.526；`.6` main 部署新 dist（`ConnectionsPage-ClkpU6zN.js`），面板二进制当时为 v1.1.579（md5 `e31277f8c986b1490ab915d55be2e9de`，源码即 `a1590bf3`）。脚本 `E:/tmp/connect_logs_probe.mjs`，输出 `E:/tmp/connect-logs-5-*.json` / `connect-logs-6-*.json`。
- 覆盖矩阵：zh-CN / zh-TW / en-US × sing-box / mihomo × `.5` / `.6`，共 12 组（每组独立浏览器配置 + 实际经内核的测试连接与日志流）。6 组单元格静态/动态对照结果除连接行/日志行数等动态值外一致：
  - 连接分组页签：不分组 / 按终端 / 按目标（英文 Ungrouped / By device / By target；繁体 不分組 / 按終端 / 按目標），默认按终端；不分组平铺、按终端显示 `127.0.0.1 | 1 条连接`、按目标显示 `www.telegram.org | 1 条连接`。
  - 排序 7 项顺序与值一致：`sourceIP, outbound, host, connectTime, type, downloadSpeed, uploadSpeed`；逐项切换成功，升降序按钮文案/图标一致。刷新后持久化排序已恢复 `downloadSpeed`。
  - 连接格式化查询：`https://Board.OK1248.cn:4433/a?b=1` → `board.ok1248.cn`（两机一致）。
  - 连接设置弹窗字段/下拉/页签/终端列项一致；隐藏连接/暂停图标点击均切换（`changed:true`）；删除测试在有 1 条连接时点击后 group→0、出现空态，两机一致（mihomo 下 `.6` 复测同样 1→0）。
  - 日志分组三页签文案/顺序一致；sing-box 级别 8 项（全部等级/跟踪/调试/信息/警告/错误/致命/严重异常），mihomo 5 项（全部等级/调试/信息/警告/错误），与 526 一致；三语标签一致。
  - 日志设置弹窗字段/下拉/焦点：PC/移动布局下拉、接收等级（sing-box 8 项含静默；mihomo 5 项含静默）；切 PC 布局 table↔card 后表格/卡片实例切换；关闭/重进正常。
  - 下载：标签列 `seq/time/type/rawPayload`，序号升序至最新；暂停后 `pausedBaseline.lines == during.lines`（两机、mihomo/sing-box 均冻结），恢复后继续增长（暂停期间 seq 递增跳过）；清空后 `during.lines=0`、600ms 后仍 0；随后新日志从 `seq=1` 开始（12 组均通过）。修复前 `.6` 的缓冲回闪/序号延续问题在本次对照中消失（`.5` 526 同口径）。
  - Classical 过滤：`panel/dist/assets/logs-pYDLBPRL.js` 与 `/e/tmp/up526full/runtime-streams-Cvm2HpkF.js` 均含同一正则；Node 对两条正例返回 MATCH、无前缀与普通日志返回 SKIP。
- 本地校验：`npm run type-check` 通过；`npm run build` 通过（635 `.gz`）；`python scripts/verify-i18n.py --upstream E:/tmp/up526-i18n` 通过（2793/2793/2793，上游 2876）；`git diff --check` 通过。
- 设备恢复：`.5`、`.6` 最终均切回 sing-box 运行、`pendingRestart=false`；`.6` 临时 dist 备份已删除；测试改动的持久化设置已恢复（`config/language=zh-CN`、`config/connection-sort-type=downloadSpeed`、`config/log-layout-pc=table`、`config/quick-filter-enabled=false`，删除测试写入的 `config/log-search-history`）。`.5` 除内核临时切换已还原外无持久改动。
- 既有差异说明：main 的通用 `DialogWrapper` 带焦点管理，连接设置弹窗打开后焦点落在首个下拉；526 连接设置保持在 body（526 日志设置与日志详情则显式聚焦首项）。属之前已有的通用弹窗可访问性实现，不是本轮清单控件差异，未改动。
- CI：`b2481626` 的 Backend CI run `52647458473`（Test / Build (amd64) / Build (arm64)）全 success。
