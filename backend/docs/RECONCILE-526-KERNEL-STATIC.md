# 526 「后端设置」页签对齐：静态预检表（462 / main / 526）

日期：2026-12-29
范围：设置页「后端设置」页签的 15 项：内核切换/启停/重启/自动重启/检查更新/自动更新、路由器标识、直连不进内核、屏蔽 QUIC、进内核前放行端口（黑/白名单）、IPv6、TUN 参数（高级设置）、测速地址、带宽测试、评分权重、解锁检测、分析数据保留时长、时区、导出与导入、导出诊断包。
口径：462 为 `E:/Projects/ref-v0.1.462/panel/server/**` 明文；main 为当前 `panel/src/**` + `backend/**`（132ae643）；526 为 `.5`（192.168.2.5，v0.1.526）运行态及 526 dist 分块（`KernelPage-DCP4DGiM.js`、`expectedStatus-DvUki1RA.js`、`SubscriptionsPage-CGPGiaLe.js`）。

三语静态预检：526 语言包 2876 键；526 `KernelPage-DCP4DGiM.js` 直接引用 174 个 `$t("…")` 键（另有 `i18n-t keypath` 与共享 `expectedStatus` chunk 的键），main 后端设置页相关组件引用 216 个。差集：
- 526 有、main 未引用：`bandwidthDailyWithRetry`、`bandwidthTodayUsed`（两键 main 语言包已有，但 `BandwidthSettingsCard.vue` 未用；后端的 `maxDailyBytesWithRetries/todayDownloadedBytes/todayAttemptCount` 已在 524 对齐），其余为 `business*`（例外 C）、`comingSoon/tutorial*`（例外 A）和别页共用的 `groupUnitSecond`。
- 526 `KernelPage` 的共享弹窗键（`bandwidthHelpTitle`/`bandwidthSettingsHelp*`/`nodeScoreWeightsHelp*` 等）在 `expectedStatus-DvUki1RA.js` / `SubscriptionsPage` 分块里，main 侧对应组件均已引用。
- 除上述两项带宽文案外，静态未见其它键级缺口；接下来按表在 `.5`/`.6` 逐格实测，重点确认带宽测试卡与其它交互/布局是否有非键级差异。

| # | 项目 | 462 行为（文件:行号 / 函数名） | main 现状（改前） | 预测 526 | 需要测的格子 |
|---|---|---|---|---|---|
| 1 | 1 内核切换 | 462 无 `/api/openbox/kernel/switch`（仅 sing-box；`api/service.mjs:117 GET /kernel/version`） | `RouterKernelSwitch.vue:145-221`（`current`/`items`/`runPreflight`/`onSelect`/`runSwitch`）；`KernelServiceCard.vue` 顶部 `#kernel-controls` 插槽；后端 `internal/api/kernel/kernel.go:33-39` 预检/切换 | 526 有 sing-box/Mihomo 下拉、切换预检清单、确认弹窗；两内核均可用 | 两机下拉选项/当前项/预检项/确认文案/切换响应/切换后版本；sing-box↔mihomo 往返 |
| 2 | 1 启动/停止/重启 | `api/service.mjs:15 stopKernel`、`:60 GET /service/status`、`:85 POST /service/core/:action` | `KernelServiceCard.vue:226-291` 三个操作按钮 + `KernelRestartButton.vue` + `useKernelActions`（`composables/kernelService.ts`）；`:302` 状态徽标与说明 | 526 同：启动/停止/重启互斥、内核/面板/自启状态、待重启提示 | 两机按钮禁用条件/操作状态/状态刷新/提示/侧栏联动/重启确认 |
| 3 | 1 自动重启 | 462 无 `autoRestart` | `OpenboxAutoRestartControls.vue:9-110`（toggle/天数/时刻/save）；`KernelServiceCard.vue` 内嵌；后端 519 已对齐 | 526 自动重启开关 + 天数/时刻下拉 + 说明（容器另有提示） | 两机卡片文案/开关/天数/时刻/保存与回显；关闭态；切值保存提示 |
| 4 | 1 检查更新/自动更新 | `api/updates.mjs:25 GET /update/status`、`:43 GET /update/check`、`:62 POST /update/run`；`api/profile.mjs:134-139 updates.openbox` | `OpenboxUpdateCard.vue:5-69,123-177`（检查更新/升级按钮/自动更新 checkbox+chrono 下拉）+ `OpenboxUpdateConfirmDialog.vue`；`internal/update` 已对齐过滤/镜像 | 526 同：检查更新/自动更新/通道/升级确认弹窗 | 两机更新卡文案/按钮/检查结果或错误/自动更新选项/确认弹窗（不实际升级） |
| 5 | 2 路由器标识 | `api/client-app.mjs:52-66 routerId/serverInfoFor`、`:136-147 info`；`api/profile.mjs:162-163 validateServerInfo` | `RouterIdentityCard.vue` 图标 `CountrySelect` + 名称 input + 地区 `CountrySelect`（自动检测、自动保存、无保存按钮） | 526 同：图标/名称/地区三项，占位与自动检测一致 | 两机初始值/占位/图标下拉/名称改值/地区自动检测/保存提示 |
| 6 | 3 直连不进内核 | `store/openbox-store.mjs:41-42` 默认 `directBypass:true`；`api/profile.mjs:68-69`；`engine/config.mjs:194-211` | `DirectBypassCard.vue:6-15,26-44` toggle（`!== false`）+ 未开 FakeIP 提示 | 526 同标题/说明/开关/提示 | 两机文案/开关回显/切换保存/无 FakeIP 时提示 |
| 7 | 4 屏蔽 QUIC | `store/openbox-store.mjs:36-38` 默认 `rejectQuic:true`；`api/profile.mjs:65-66`；`engine/routing.mjs:213` | `BlockQuicCard.vue:6-14,25-38` toggle | 526 同 | 两机文案/开关回显/切换保存 |
| 8 | 5 进内核前放行端口（黑/白名单） | `store/openbox-store.mjs:43-47`（`bypassPorts`/`bypassPortsWhitelist`/`bypassPortsMode` 默认 blacklist）；`api/profile.mjs:79-86`；`system/entry-bypass.mjs:33-36 activeBypassPorts` | `BypassPortsCard.vue:8-38,44-145`：黑/白分段 tab、TagInput、`savePorts`、`switchMode`、`PORT_SPEC` | 526 同：两段独立保存、占位/提示/非法校验 | 两机标题/分段/占位/提示/空值/合法端口/非法端口提示/白名单切换保存 |
| 9 | 6 IPv6（开关） | `store/openbox-store.mjs:26-32`（`ipv6:false`、`ipv6Proxy:'node'`）；`api/profile.mjs:59-63`；`engine/config.mjs:179,205,221-267` | `Ipv6Card.vue` 开关 + 开启后 `ipv6Proxy` 三选（node/ipv4/bypass）；容器隐藏 | 526 同；容器不显示；两内核生效路径 | 两机文案/开关/三选项/保存回显/容器/两内核 |
| 10 | 7 TUN 参数（高级设置） | `engine/tun-options.mjs:12-26`（STACKS mixed/gvisor/system，MTU 1280-65535，MSS 536-65495，0=默认）；`api/profile.mjs:71-77`；`engine/config.mjs:267` | `TunOptionsCard.vue` 高级设置按钮→弹窗（协议栈下拉/MTU/MSS，`:76-125`） | 526 同三项/弹窗宽度/0 占位 | 两机弹窗字段/下拉/默认值/范围/保存/回显/非法值 |
| 11 | 8 测速地址 | `api/profile.mjs:99-104`（testUrl/directTestUrl http(s)，testExpectedStatus 格式）；`engine/test-url.mjs`；`store/openbox-store.mjs:75-81` 默认值 | `TestUrlCard.vue`（`testUrl`/`directTestUrl` 输入 + 状态码 TagInput、`normalizeExpectedStatus`） | 526 同三项与默认/占位 | 两机字段/占位/提示/默认/改值保存/状态码合法与非法提示 |
| 12 | 9 带宽测试 | 462 无 `bandwidth` 设置卡/接口字段（`grep bandwidth` 仅 deploy/index/dns-filter-observer） | `BandwidthSettingsCard.vue`:周期/单位/起始时刻/下载上限/站点/自定义URL + HelpDialog；`:144-146` 只显示 `bandwidthDaily`；`api/openbox.ts:1213` 无重试/今日字段；后端 `internal/bandwidth/service.go:44-46` 已返回三字段 | 526 按小时/按天(同主卡) + 按天文案 `bandwidthDailyWithRetry({count,days,scheduledSize,retries:2,maxTimes:3,maxSize})` + 今日已测 `bandwidthTodayUsed({used})`；接口三字段 | 两机按小时/按天文案、今日已测是否显示、重试描述、保存/回显、`GET /api/openbox/bandwidth` 字段与数值 |
| 13 | 10 评分权重 | 462 无 `nodeScoreWeights` | `NodeScoreWeightSlider.vue:74-190` + `BandwidthSettingsCard.vue:148-173`（保存 `nodeScoreWeights.latency/download/jitter`，默认 40/30/30） | 526 同滑块/保存/帮助弹窗/换算说明 | 两机初始权重/滑块或键盘调整/保存/回显/帮助弹窗 |
| 14 | 11 解锁检测 | 462 无 `unlockSchedule` | `UnlockScheduleCard.vue:7-236`（`INTERVAL_DAYS=[1,3,7]`、开始时刻、立即运行、4 状态格、帮助弹窗；`profile.unlockSchedule` + `/unlock-schedule`） | 526 同卡（已按 515/517 对齐） | 两机标题/间隔选项/时刻/立即运行按钮/状态格/未启用态/帮助弹窗 |
| 15 | 12 分析数据保留时长 | `api/profile.mjs:122-123` 校验 `traffic.keepMonths` 1-36（462 登录页无独立 UI 源码可查） | `TrafficRetentionCard.vue:8-88` NumberStepper 1~36 月 + `/traffic/usage` 用量/预估文本 | 526 同卡 + 用量/预估文案 | 两机文案/范围/当前值/保存/回显/用量文本（设备状态可不同） |
| 16 | 13 时区 | `api/timezone.mjs:20-38` GET/PUT `/system/timezone`；`system/timezone.mjs` | `TimezoneCard.vue:4-90` + `TimezoneSelect.vue`；`timezoneNow` 本地时间每 30 秒刷新 | 526 同：搜索选择/保存提示/当前时间与偏移 | 两机时区值/下拉搜索/保存提示/当前时间格式 |
| 17 | 14 导出与导入 | `api/backup.mjs:13-14 BACKUP_FORMAT/VERSION`、`:27 buildBackup`、`:67 applyBackup`、`:196 GET /backup`、`:212 POST /backup/import` | `BackupCard.vue:31-154,186-407` 导出选项（subscriptions/chainProxies/clientRoutes/servers）、导入文件+确认弹窗（替换/追加）、H 字段剥离 | 526 同：导出按钮/选项/导入/确认/替换追加 | 两机按钮/复选框/导出响应键/导入确认弹窗/替换追加（可临时导出导入） |
| 18 | 15 导出诊断包 | `api/diagnostics.mjs:128 buildDiagnostics`、`:218-220 GET /diagnostics` | `DiagnosticsCard.vue:4-91` 导出按钮 + 说明链接；导出 `open-box-diagnostics-YYYYMMDD-HHMM.json` | 526 同：按钮/说明链接/文件名/JSON 结构（脱敏） | 两机按钮/说明文案/文件名/JSON 顶层键与脱敏结果 |

说明：上表「预测 526」来自 526 分块键集/字符串、可见字面量与 462 明文；逐格结果及修复记录在真机对照后回填到本文第 2 节。


## 2 真机对照结果与修复记录（2026-12-29）

口径：`.5`=上游 v0.1.526，`.6`=main 新构建；三语 `zh-CN`/`zh-TW`/`en-US` 整页卡片文本+控件抓取，sing-box / mihomo 两种内核各做一次；测前两机均为 sing-box、`dns.mode=dnsmasq`、`fakeIpForProxy=true`、`pendingRestart=false`。

### 2.1 一致项（无代码改动）

- 第 #1~#11、#13、#15~#17 项：三语整页卡片标题/说明/下拉选项/默认值/占位/状态徽标/按钮逐卡归一化后一致；两种内核下一致（mihomo 下两侧都有 TLS 嗅探端口卡）。差异仅来自预期：版本号（`v0.1.526` vs `v1.1.577`）、例外 A 的 `使用教程`、例外 C 的 `业务优选`、设备态 geoDate/CPU/内存/流量/uptime/路由标识、`.5` `updates.openbox.days=5` 不在下拉选项里所以显示空而 `.6` 无该字段显示默认 1。
- `GET /api/openbox/{service/status,kernel/version,update/status,bandwidth,unlock-schedule/status,traffic/usage,system/timezone,client-app/info,backup}` 键结构与 `.5` 对照：除例外 C/H、`.6` 解锁状态多给前端告警用的 `hotApplyState`、以及 main 档案未显式写入的可选默认子键外无差异；备份导出顶层/profile 键一致（`contentFilter` 两侧都在）。

### 2.2 修复 1（#12 带宽测试）：按天文案与「今日已测」

- 526 行为（`KernelPage-DCP4DGiM.js` BandwidthSettingsCard）：`unit==='days'` 时文案用 `bandwidthDailyWithRetry({count,days,scheduledSize,retries:2,maxTimes:3,maxSize})`，其中 `days=max(1,round(period||1))`、`scheduledSize=nodes*maxMB/1e3` 两位小数 GB、`maxSize=nodes*maxMB*3/1e3`；`bandwidthDaily`（按小时）保持原样；`todayDownloadedBytes>0` 时句尾追加空格 + `bandwidthTodayUsed({used})`，`used` 用 `pretty-bytes` 的 `binary:false`（十进制）格式。
- main 改前：`BandwidthSettingsCard.vue` 不管单位都只显示 `bandwidthDaily`，没有今日已测；`api/openbox.ts` 的 `OpenboxBandwidthStatus` 缺 526 已有的 `maxDailyBytesWithRetries/todayDownloadedBytes/todayAttemptCount` 三字段（后端已返回）。
- 改动：`panel/src/api/openbox.ts` 补三字段；`panel/src/components/kernel/BandwidthSettingsCard.vue` 增加 `maxMB/daysCount/scheduledSize/maxRetrySize/todayUsedText/dailySummary` 计算属性并改为渲染 `dailySummary`（`status` 改用 `OpenboxBandwidthStatus`，引入 `prettyBytesHelper`）；按小时/重试参数/单位切换保存逻辑不变，未动三语键（`bandwidthDailyWithRetry`、`bandwidthTodayUsed` 原本已在三语包里）。
- 真机：临时把两机档案 `bandwidth={intervalHours:24,intervalUnit:'days',startHour:4,maxDownloadMB:64,endpoint:'cloudflare'}`（允许临时改 `.5`），重载后两侧文案逐字相同：`去重后有 0 个符合条件的节点，常规每 1 天测试 1 次（约 0.00 GB/次）；遇测速失败当日最多自动补测 2 次（单节点当日最多 3 次，极端上限 0.00 GB/天）。`；再对 `/api/openbox/bandwidth` 响应注入 `todayDownloadedBytes=1536000` 后两侧都追加 ` 今日已测下载 1.54 MB。`（`zh-TW`/`en-US` 页面抓取同口径一致）。测后两机档案经 SQLite 恢复为测前 `bandwidth={customUrl:'',endpoint:'cloudflare',intervalHours:12,maxDownloadMB:64}`（无 `intervalUnit/startHour`），sing-box 运行中、`pendingRestart=false`。

### 2.3 修复 2（#14 解锁检测）：检测周期分段高亮

- 526 `UnlockScheduleCard` 的检测周期 `role=tablist` 容器带 `v-segmented="{content:false}"`（高亮层复制选中 tab 文本，因此整页文本里三档出现两遍）；main 容器没有指令，缺滑动高亮层与复制文本。
- 改动：`panel/src/components/kernel/UnlockScheduleCard.vue` 的 tablist 加 `v-segmented="{ content: false }"`，其余结构/禁用条件/保存逻辑未动。重载后 `.6` 三语抓取的解锁卡文本与 `.5` 一样三档出现两遍，`v-segmented` 全局指令本身不改。

### 2.4 修复 3（#18 导出诊断包）：526 新增的诊断段

- 526 `.5` `/api/openbox/diagnostics` 相对 main 旧 `CollectUpstream` 多：顶层 `apiKeys`/`goRuntime`/`taskMetrics`（`wanExits` 属例外 H，不补）；`logs.kernelCrash`；`measurements.bandwidth` 的 `degraded/maxDailyBytesWithRetries/todayDownloadedBytes/todayAttemptCount`；`measurements.unlock`；`settings.autoRestart/unlockSchedule`；`kernel.status` 去尾部换行；`measurements.nodeQuality` 节点上的 `freshMs/lastProbeOK/sampleAgeMs`。
- 改动：
  - 新增 `backend/internal/taskmetrics/taskmetrics.go`（固定 16 个最近样本的耗时登记，字段 `avgDurUs/errors/lastAt/lastDurUs/maxDurUs/recentUs/runs/totalDurUs`）；启动即登记 `bandwidth.cycle/latency.harvest/quality.tick/scheduler.tick/sqlite.write_tx/traffic.flush/traffic.poll/unlock.run/watchdog.check`（例外 C 的 `business_pref.poll` 不登记）。
  - 对应后台循环包接 `Observe`：`bandwidth.Loop`、`latencyhistory.Collect`、`latencyprobe.Scheduler.Run`、`nodequality.Run` tick、`traffic.Collector.Run` tick/flush、`nodeunlock.Scheduler.Run`（包一层 `run`）、`kernelwatchdog.Watchdog.Run`、`store.sqlSave/sqlSaveMany`。
  - 新增 `backend/internal/diagnostics/runtime_metrics.go`：按 526 二进制 7 个 `runtime/metrics` 指标名读 `gcCycles/gcCpuSeconds/liveHeapBytes/heapObjects/totalMemoryBytes/heapReleasedBytes/goroutines` + `runtime.GOMAXPROCS(0)`。
  - `diagnostics/upstream.go`：输出 `goRuntime`、`apiKeys`（`s.APIKeys`）、`taskMetrics`、`logs.kernelCrash`（照 526 `readKernelCrashLog` 的 logread+awk 脚本，空结果为空串）、`kernel.status` `TrimSpace`；`diagnostics.Service` 加 `TaskMetrics`。
  - `cmd/openbox-backend/main.go`：`TaskMetrics: taskmetrics.Snapshot`；`settings` 补 `autoRestart/unlockSchedule`；`measurements.bandwidth` 补四字段（`degraded` 按无节点即降级，`.5/.6` 都是 `nodes=0`→`true`）；`measurements.unlock` 取调度器 `Status` 的 526 公开字段（不带 `hotApply*`）。
  - `nodequality`：`Node` 恢复 526 诊断包里的 `freshMs/lastProbeOK/sampleAgeMs`（`fresh` 取 `FreshFor` 或默认 10 分钟；`sampleAgeMs=now-lastAt`），`query.go`/`subscription_score.go` 各一处；旧字段说明更新。
- 真机：`.6` 部署新二进制后与 `.5` 同路径对照：顶层只缺 `wanExits`（H）；`apiKeys` 4 键同；`goRuntime` 8 键同类型（`gcCpuSeconds` 浮点，其余计数）；`taskMetrics` 9 个任务键与字段集合同型（只少 C 的 `business_pref.poll`，零运行任务也显示 `runs=0`）；`logs` 多 `kernelCrash` 空串；`measurements.unlock` 键相同；`measurements.bandwidth` 键/类型相同（`degraded:true`）；`settings` 有 `autoRestart/unlockSchedule`；`kernel.status='running'`；`nodeQuality` 节点含三项新字段（`freshMs=600000`）。残余差异仅：H 的 `wanExits`、C 的 `businessPreference/business_pref.poll`、main 档案未显式设置时不落盘的 `settings.dns.{domainUpstreams,fakeIpFilter,filter}`/`settings.routing.custom`（全站档案形态，非诊断包结构缺字段）、设备各自生成的内核 `kernel.config` 内容。

### 2.5 本地检查与设备状态

- `go test ./internal/bandwidth ./internal/latencyhistory ./internal/latencyprobe ./internal/nodequality ./internal/traffic ./internal/nodeunlock ./internal/kernelwatchdog ./internal/store ./internal/diagnostics ./internal/taskmetrics ./internal/api/diagnostics ./internal/api/profile ./internal/backup` 全 ok；新增 `internal/taskmetrics` 单测、`diagnostics/runtime_metrics_test.go` 并补 `upstream_test.go`。`go build ./...`、`go vet ./...` 通过；`go test ./...` 仅既有 Windows `internal/mihomo`/`internal/nsprobe` 失败（与本次无关）。
- `panel`: `npm run type-check`、`npm run build`（635 `.gz`）、`verify-i18n.py --upstream E:/tmp/up526-i18n` 通过。
- `.6` 已部署新 backend 与 dist；两机最终均 sing-box 运行中、`pendingRestart=false`、profile `bandwidth` 恢复测前原样；`.5` 未留持久改动（临时档案已恢复）。
