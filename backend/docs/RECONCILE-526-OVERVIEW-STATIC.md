# 概览页五项对齐 526

日期：2026-12-30
范围：概览页 `硬件负载`、`网络状态`、`流量洞察`、流量明细里的 `终端设备 / 出站节点 / 访问目标` 计数与列表、`节点评分`。A~H 例外未触碰（顶部文案保持例外 B、无业务优选卡保持例外 C）。

## 1. 静态预检（462 / main / 526）

462 行号取自 dist 解压格式化副本：`OverviewPage-CyV6fo5h.js`、`DailyTrafficCard-C4-nfg5d.js`、`NodeQualityCard-CjTh-YnW.js`、`StatisticsStats…-SFcV0pmY.js`。

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 概览页顺序与窄屏 | `OverviewPage.setup`（L1900）硬件→网络→DNS→流量→节点质量→业务优选；后两张窄屏不渲染 | `panel/src/views/OverviewPage.vue:10-17` 顺序、窄屏一致；无业务优选（C）；顶部版本文案（B） | 与 main 相同 | 1440/420 宽度、顺序、窄屏隐藏、顶部例外 B |
| 1. 硬件负载 | `HardwareLoadCard.setup`（L1422）：CPU 总负载、剩余/已用/Open-Box 内存；多核展开、Open-Box 展开三项 | `HardwareLoadCard.vue:1-125,161-290` 结构、单位、阈值、展开条件一致 | 无差异 | 双内核×三语四卡；CPU/内存展开收起；窄屏 |
| 2. 网络状态 | `ChartsCard.setup`（L944）＋`SiteLatencyCards`＋`StatisticsStats`：自动测速、全测、站点卡、六统计、四实时图独立暂停 | `PanelOverviewCard.vue:1-76,101-177`、`SiteLatencyTiles.vue`、`StatisticsStats.vue` 同构 | 无差异 | 三语×双内核控件、站点测速、暂停/恢复、统计顺序 |
| 3a. 流量洞察：列表截断 | `DailyTrafficCard.setup`（L757）：三页签一律前 10 条＋“其它（N 条）”可展开 | `DailyTrafficCard.vue:724-753` 对节点特判，显示全部、不截断 | 526 三页签一律 `slice(0,10)`＋`slice(10)` | 节点 >10 时前 10 行＋其它折叠；展开/收起合计 |
| 3b. 流量洞察：行 key | 模板（L1644）`row:${row.key}`，其它行为 `rest` | `DailyTrafficCard.vue:295` 直接用 `row.key` | 526 同 462 | 节点名恰为 `rest` 时无重复 key、不错行 |
| 3c. 流量洞察：内容轻推绑定 | 模板（L1862）`v-tab-content` 绑月内容容器、值为月份 | `DailyTrafficCard.vue:85-88,182` 误绑当天明细容器、值为 `tab` | 526 同 462 绑月份 | 左右切月内容轻推；切内部页签不推月容器 |
| 3d. 流量洞察：钻取并发 | `TrafficDrillPanel`（旧结构无 `by`） | `TrafficDrillPanel.vue:248-273` 成功时按 `by` 丢弃旧维度响应，失败分支只判序号；切走再切回可能重复请求 | 526 发请求前快照 `day/kind/itemKey/hour/direct`，成功/失败统一 `stale()`；按维度缓存，不因当前 `by` 切走丢弃响应 | 延迟 host 钻取后切 node 再切回：只 2 次请求、host 响应已缓存、旧失败不弹错 |
| 4. 终端设备/出站节点/访问目标计数 | `DailyTrafficCard` 模板：`clientsCount`、`nodes.length`、`hostsCount` | `DailyTrafficCard.vue:235-258` 同款取字段；节点截断差异见 3a | 与 main 字段一致 | 注入 2/3/9 响应，三页签计数一致、搜索不改变计数 |
| 5. 节点评分 | `NodeQualityCard.setup`（L297）：评分柱、暂定/沿用、展开节点、搜索、60 秒刷新；强刷共享评分 | `NodeQualityCard.vue:1-387,425-628` 同构；`:570` 调 `loadNodeScores(true)`，`store/nodeScore.ts:99-116` 在 `nodesLoading` 时直接返回，不具并发强刷语义 | 526 `refreshNodeScores({force:true,skipSubscriptions:true})`：忽略 TTL/在途普通请求，重发并只采纳最后一次；不重复拉订阅汇总 | 挂起首个 `/scores` 后再次展开/收起，新请求仍发出且只采纳最后一次；评分柱/列/搜索/刷新真机回归 |

## 2. 改动

- 前端 `panel/src/components/overview/DailyTrafficCard.vue`
  - `v-tab-content="month"` 移到 `monthBodyRef` 容器；当天明细去掉 `v-tab-content="tab"`。
  - 表格行 key 改 `` `row:${e.row.key}` ``，与 `rest` 隔离。
  - `visibleRows` / `restRows` 去掉节点特判，三个页签统一前 10 条＋可展开的“其它（N 条）”。
- 前端 `panel/src/components/overview/TrafficDrillPanel.vue`
  - 请求前快照 `day/kind/itemKey/hour/direct`，新增统一 `stale()`；成功与失败都丢弃过期响应。
  - 去掉 `props.by !== dim` 丢弃条件，维度响应按各自缓存保留（对齐 526 的 `at()`）。
- 前端 `panel/src/store/nodeScore.ts`
  - `loadNodeScores(force)` 增加请求序号：`force=true` 时即使旧请求在途也重新发请求，只接受最后发起请求的响应；`finally` 仅最新请求清 loading，普通调用保持原防重/TTL 语义。
- 后端 `backend/internal/traffic/query.go`（真机对照时补发现的差异）
  - 526 月视图 `days` 固定列出该月每个自然日（含无数据/未来日期补零）；main 原先只返回有数据的天，`.6` 只画 3 根柱而 `.5` 画 31 根。
  - `avgDays` 改为截至今天的当月天数（当前月为今天几号、过去月为整月天数、未来月为 0），不再用有数据天数。
  - 月均 `avg.up/down` 改为浮点并四舍五入两位小数，对齐 526 `7887882.27` 这类响应。
- 测试：更新 `backend/internal/traffic/traffic_test.go`、`backend/internal/api/traffic/traffic_test.go`、`backend/cmd/openbox-backend/main_test.go`：整月 31/30/29 天、当前/过去/未来 `avgDays`、两位小数日均、无数据仍列整月零值、装配测试改为验证整月零值日与当天日均分母。
- 三语键未改；无新增依赖；A~H 保持。

## 3. 真机对照

- 环境：`.5` 上游 v0.1.526；`.6` 部署自构建 dist（`OverviewPage-kSzkWpd8.js`）与新后端二进制（md5 `4bdcdb554bed842985c6075d714e9918`，v1.1.579）。证据脚本 `E:/tmp/overview-qa`（从工作副本 `.overview-qa/` 拷出）与结果 `/e/tmp/overview-*.json`。
- 矩阵：`.5/.6` × `sing-box/mihomo` × `zh-CN/zh-TW/en-US` 共 12 组页面快照结构一致（忽略动态数值、订阅名/数据、`heading controls` 的 Vue useId 差异）。`.6` 无业务优选/顶部版本文案属例外 B/C。三语实测标签：
  - 硬件四卡：CPU 总负载/空余内存/已用内存/Open-Box；繁中 `硬體負載`；英 `Hardware load` 等。
  - 网络六统计顺序与四图标题一致；四图按钮 aria 均“暂停刷新/继续刷新”（繁/英本地化）并可切换恢复。
  - 流量：`流量洞察`/`Traffic insights`、三明细页签本地化；切上月再切回捕获 `card-body` 220ms `translateX(±12px)` 轻推，两侧 `.5/.6` 一致。
  - 节点评分六指标标签（综合质量/可用率/延时抖动/下载上传/评估覆盖/使用记录）及七列（node/score/availability/jitter/bandwidth/state/time）三语双内核一致。
- 交互（`.5/.6` 各在 sing-box 与 mihomo 下执行 zh-CN full）：
  - 硬件 CPU 与 Open-Box 展开按钮 false→true→false；子卡 CPU0/CPU1 与 面板/内核/桥接 一致。
  - 网络暂停键首图 暂停刷新→继续刷新→暂停刷新，其余三图不受影响。
  - 流量真实数据：当日访问目标 >10 时两机均 10 行＋“其它（N条） 展开”，展开新增 N 行、收起恢复；节点页签“未采样到的短连接”独立行一致；后端月视图均 31 根日柱。
  - 钻取缓存：模拟 host 请求延迟 900ms，展开（1 次）→切节点维度（第 2 次）→延迟完成→切回 host，两机均保持 2 次请求且显示 host 缓存行；旧响应失败分支共用同一 `stale()` 判定，不弹错（静态核对）。
  - 节点评分展开 18 行、收起；评分柱 20 根、七列一致。
- 模拟响应验证（两机同注入）：
  - 计数 2/3/9：三页签均显示 `终端设备 (2)` / `出站节点 (3)` / `访问目标 (9)`；切换页签实测计数不变，搜索只过滤行、计数仍取 `detail.*Count`（静态核对，繁/英格式由三语矩阵实测覆盖）。
  - 12 个节点（首节点 key 为 `rest`）：两机均显示前 10 条（含 `rest`，无重复 key）＋`其它（2条） 展开`，展开后 10+1+2+独立“未采样”行=14 行，收起恢复；证明 key 前缀与节点截断均与 526 一致。
  - `/traffic/month` 对照：当前月 2026-12 两机均 31 天、`avgDays=30`；2026-11 30 天 `avgDays=30`；2027-01 31 天 `avgDays=0`；2026-02 28 天 `avgDays=28`；2024-02 29 天 `avgDays=29`。`.6` December 三日有数据，日均按 30 天四舍五入两位输出。
  - 节点评分强刷：在 `/node-quality/scores` 首个请求挂起时再展开/收起订阅，两机均发起第二个 `/scores` 请求（2 个并发），随后按先新后旧回包；请求序号丢弃旧响应、只采纳最后一次（源码核对），完成后可正常再拉。
- 设备恢复：两机最终 sing-box running、pendingRestart=false，语言 zh-CN；`/api/storage` 条目与测试前基线 diff=0。`.6` 保留新 dist/backend，删除临时备份与上传包；测试 mock 只在临时浏览器会话生效。

## 4. 本地校验

- `npm run type-check`、`npm run build`（635 `.gz`）通过；`verify-i18n.py --upstream E:/tmp/up526-i18n`（2793/2793/2793）通过。
- `go test ./cmd/openbox-backend ./internal/traffic ./internal/api/traffic` 通过；`go vet ./...` 通过；`go test ./...` 其余包通过，仅既有 Windows 平台相关 `internal/mihomo`、`internal/nsprobe` 失败（与既有记录相同）。
- `git diff --check` 通过；改动文件均为 LF。
