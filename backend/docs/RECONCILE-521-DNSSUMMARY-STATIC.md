# v0.1.521 DNS 过滤汇总「取消读时强刷 + 内存基线叠加」：静态预检表

范围：v0.1.521 发布项「修复路由器面板持续高 CPU 与高频磁盘写放大」中的 **DNS 过滤汇总取消每 3 秒读时强刷并改为内存基线叠加**，并把汇总响应语义对齐到 v0.1.526（被拦截域名排行、非拦截耗时统计、Top 5）。
不包含：故障转移状态脏比对（已做）、service/status `/proc` 合并与 O(1) 内核存活探测、SQLite 页缓存/WAL、/connections WebSocket 广播复用、多 WAN Netlink（例外 H）。

证据口径：
- `462`：`E:/Projects/ref-v0.1.462/panel/server/system/dns-filter-observer.mjs`（明文）与 `panel/server/api/dns-filter.mjs`；
- `main`：本次修改前 HEAD `8c3193e5`，`backend/internal/dnsqlog/`、`backend/internal/api/dnsfilter/dnsfilter.go`；
- `526`：本地 `E:/tmp/up526-panel-bin`（sha256 与 `.5` 运行二进制一致 `b570b1f4…c43aab`）反汇编（`E:/Claude/dis526.py`，函数表 `E:/tmp/unlock/v526-funcs.txt`，行号来自 `.gopclntab`）：`DNSFilterStore.Summary` 0xb1a680、`querySummaryBaseline` 0xb1a160、`loadSummaryBaselineLocked` 0xb1a5c0、`Flush` 0xb186a0、`insertTop5Domain` 0xb19f20；`.5` 运行态只读对照。

| 项目 | 462 行为（文件:行号 / 函数） | main 现状（修改前） | 526 行为 | 需要测的格子 |
|---|---|---|---|---|
| 汇总读取是否触发落盘 | `dns-filter-observer.mjs:79-86` `summary()` 第一行 `flush()`：每次读汇总都轮询 dnsmasq、把待处理小时/域名/记录写 SQLite（`flush` 在 `:42-74`），即前端轮询会驱动刷盘 | `dnsqlog` 全量在内存；`Log.Summarize`（`log.go:332`）只加锁计算，不写存储；`tail.go:75-90` 每 30 秒后台 `flushLoop` 有脏才 `Snapshot`→store | `Summary` 只调用 `collectLocked`（L539）同步 dnsmasq 待处理记录，不调用 `Flush`；`Flush` 独立执行（L443-448）才清空未落盘映射、`flushGeneration++` 并清基线有效位；读汇总无 DB 写 | 单测：`Summarize` 不改变 `dirty`/快照、不触发另外的持久化；真机：反复请求 `/summary` 时 SQLite 不被读请求驱动写入，响应稳定 |
| 汇总基线缓存与失效 | 无缓存：`summary()` 每次都 `SELECT * FROM dns_filter_hours WHERE hour >= ?` 再 `SELECT domain,SUM(count)…`，24h 窗口全查一遍 | 无缓存：`Log.Summarize` 每次遍历 24 个 `hours` 桶的 `Domains`（每小时上限 300）重新聚合 `map` 并排序截断 | `DNSFilterStore` 内存缓存 `baselineValid/baselineSince/baselineVersion/baselineHours/baselineDomains`；`Summary` L541 检查 `valid && since == 缓存since && field68(flush版本) == 缓存版本`；命中直接叠加，未命中 L542-558 在锁外 `querySummaryBaseline(since)` 查两段 SQL（L484 `dns_filter_hours`、L501 `dns_filter_domains`），最多重试 3 次（L543），锁内 `loadSummaryBaselineLocked` 装入快照并记版本；`Flush` 后 `flushGeneration++`+清有效位（L447-448）触发下次重建 | 单测：同一小时连续读不重建基线；当前小时新增查询/应答只叠加当前桶；跨小时窗口切换重建；迟到应答改到上一小时会失效重建；Restore/Reset 失效；缓存不被返回值修改污染；与逐次全量重算结果全等 |
| 24 小时桶叠加口径 | `:81-84` 生成 `since=当前小时-23h` 起固定 24 桶，缺失补零，累加各桶 `queries/blocked/elapsed/timed` | `log.go:332-350` 同样固定 24 桶、缺失补零、顺序旧→新；`Hour` JSON 字段不变 | `Summary` L573-594 循环 i=0..23，`row.Hour = since + i*H`；L581 从缓存 `baselineHours[hour]` 取基线值，L584 叠加未落盘 `hours[hour]`（queries/blocked/elapsed/timed），L590 写入返回数组并累加 totals | 单测：固定 24 项/小时起点正确/首尾与缺失桶为 0；真机：`.5`/`.6` 同种子数据 `hourly` 24 项逐字段一致 |
| 被拦截域名排行 | `finish`（`:29-40`）只有 `result==='blocked'` 时把域名计入 `domains`（上限 5000），`summary()` SQL `… GROUP BY domain ORDER BY count DESC LIMIT 5` | `onQuery`（`log.go:136-147`）对**所有**查询都 `b.Domains[domain]++`，`Summarize` 按全部查询域名聚合；`TopN=10`（`log.go:329`） | `finishLocked` L234 精确比较 `result=="blocked"`，L235-241 才增加 blocked 并把域名计数入未落盘 `domains`；`insertTop5Domain` 0xb19f20 固定容量 5（比较 `len==5`），计数相同按域名升序；`Summary` L604-628 把未落盘域名与基线域名都并入 Top5 | 单测：allowed/unknown 域名不进排行；仅 blocked 进排行；并列 count 按域名升序；最多 5 条；真机：两机同种子 blocked/allowed 数据 `topDomains` 逐项一致且 `.6` 旧版差异被修复 |
| 平均耗时与 timed 口径 | `finish`（`:37`）`Number.isFinite(elapsed) && result !== 'blocked'` 才累加 `elapsed/timed`；`averageMs = timed ? elapsed/timed : null` | `onAnswer`（`log.go:176-188`）只要 `KindReply` 就累计 `b.Elapsed/b.Timed`，**包含 blocked** 应答；`AverageMs` 分母含 blocked | `finishLocked` L247-249 仅在 `elapsed != nil`、有限且在范围内且（L251 `result != "blocked"` 分支）才累加 elapsed/timed；`Summary` L593/597 汇总，L597-598 `timed > 0` 才计算 `averageMs` 否则 nil | 单测：blocked 应答贡献 blocked/queries 但不进 timed/elapsed/averageMs；cached/local 不计耗时；全 blocked 时 averageMs=null；真机：`.5`/`.6` 同种子数据 `averageMs/elapsed/timed` 一致 |
| HTTP 响应与前端链路 | `api/dns-filter.mjs:60` `GET /summary` 返回 `{enabled, ...observer.status(), ...data.summary()}`；前端字段 `queries/blocked/averageMs/hourly/topDomains` | `backend/internal/api/dnsfilter/dnsfilter.go:283-308` 返回 `enabled/connected/queries/blocked/averageMs/elapsed/timed/hourly/topDomains`，顶层键字典序、hourly/topDomains 结构体顺序；`panel/src/components/overview/DnsFilterOverview.vue:116-132` 每 10s 轮询，只显示前 3 条排行 | 526 不改路由/响应字段；`handleDNSFilterSummary` 仍组装 `enabled/connected + Summary`；Summary 内部改为基线+叠加，`topDomains` 上限 5 | 静态：响应字段/类型与 `.5` `.6` 空态 1782 字节逐项一致（已只读实测 keys、24 桶、topDomains=[]）；三语无新增键（`verify-i18n.py` 2793/2793/2793）；前端无改动 |
| 与 main 架构的边界 | 462/526 用 SQLite `dns_filter_hours/dns_filter_domains/dns_filter_records` + 未落盘 map；DB 行上限 5 万域名 | main 用内存 48h `hours` 桶（每桶域名上限 300）+ `openbox/dns-query-log` JSON 快照每 30s 落盘；不照搬 SQLite 专用表 | 526 的基线缓存因写入是 DB 批量 Flush；main 等价实现为「关闭小时汇总基线缓存 + 当前小时实时叠加」，不新增表、不改持久化格式/30s 落盘节奏/配置 | 静态核对：`store` 已有同名 SQLite 表但本项不切换 qlog 持久结构；快照/恢复/重置仍可用；30s 落盘节奏不变；SQLite 行数与旧版一致（仅应用快照） |

## 526 反汇编依据（本地 `E:/tmp/up526-panel-bin`）

- `internal/dnsdiag.(*DNSFilterStore).Summary` 0xb1a680（源文件 `openbox/panelserver/internal/dnsdiag/dns_filter_store.go:537-637`）：L539 `collectLocked`；L541 校验 `baselineValid && baselineSince==since && flushGeneration==baselineVersion`；未命中 L542-558 解锁调用 `querySummaryBaseline`（3 次重试）再 `loadSummaryBaselineLocked`；L573-594 固定 24 桶，L581 读基线 map，L584 叠加未落盘 map；L604-628 域名合并与 `insertTop5Domain`；L597-598 `timed>0` 才给 `averageMs`。
- `querySummaryBaseline` 0xb1a160（`:480-521`）：SQL `SELECT hour, queries, blocked, elapsed, timed FROM dns_filter_hours WHERE hour >= ? ORDER BY hour` 与 `SELECT domain, SUM(count) AS count FROM dns_filter_domains WHERE hour >= ? GROUP BY domain`；结果装成 `map[int64]DNSFilterHour` 与 `map[string]int` 返回，错误原样上抛。
- `loadSummaryBaselineLocked` 0xb1a5c0（`:524-534`）：锁内写入缓存 maps、baselineSince、baselineVersion、有效位。
- `Flush` 0xb186a0（`:443-448`）：提交成功后清空/替换未落盘映射，`inc [store+0x68]` 递增 flush 版本并 `[store+0x70]=0` 清基线有效位。
- `finishLocked` 0xb17860（`:232-261`）：L234 `result=="blocked"` 分支才计 blocked 与域名（单批域名表上限 0x1388=5000）；L247-249/L251 判断 elapsed 有效且 result 非 blocked 才累加 elapsed/timed。
- `insertTop5Domain` 0xb19f20：长度上限 5；同 count 按域名 lexicographic 升序替换。

## 真机验证计划（部署 .6 临时构建 vs .5 原版）

1. 开工前两机备份 `/opt/open-box`（停面板后 tar），记录 panel/core 二进制 sha256、health、profile/status 基线；测后按备份恢复、删除临时 tar/二进制并复核哈希与 health。
2. 真机数据基线：两机当前 `/api/openbox/dns-filter/summary` 均空态 200（已记录 keys/24 桶/topDomains=0，字段与字节数一致）。
3. 种子数据对照（停面板后对 `.5` 的 `openbox.sqlite` `dns_filter_hours/dns_filter_domains` 与 `.6` 的 `app_storage` `openbox/dns-query-log` 快照写入同一组数据，重启面板）：含 3 个关闭小时 + 当前小时、blocked 多域名并列/超 5 个/非 blocked 域名、blocked 带 elapsed 与非 blocked elapsed；请求 `/api/openbox/dns-filter/summary`，逐字段核对 `queries/blocked/elapsed/timed/averageMs/hourly[24]/topDomains`，并核对 `.5` 与 `.6` 新构建一致、`.6` 旧基线可复现差异（topDomains 含 allowed / blocked 计入 timed）。
4. `.6` 真实日志跟读：创建 `/var/run/openbox-dnsmasq.log` 并追加真实 dnsmasq `query[A]/reply` 行，确认 `connected=true`、当前小时桶/总 queries/elapsed/timed 实时增加，`/summary` 读取不改变持久化文件；重复请求 200 次响应稳定；跨小时与迟到应答由单测覆盖（不在真机改系统时钟）。
5. 性能/CPU 对照：在 `.6` 种子大窗口数据（24h × 每桶 300 域名）上对比旧基线二进制与新构建 2000 次 `/summary` 的本机 curl 耗时与面板进程 utime+stime；单测加 `BenchmarkSummarizeLargeWindow` 记录 ns/op。
6. 恢复两机 `/opt/open-box` 备份、删除临时日志/文件、复核两机基线二进制 sha256、health 200、API Key 列表 0、summary 回到空态基线；文档记录实际命令/输出摘要与结论（通过/失败/未执行）。


## main 实现落点

- `backend/internal/dnsqlog/log.go`：
  - `TopN` 10→5；新增 `addTopDomain`，按 `count` 降序、同 count 域名升序维护 Top 5。
  - `hourAgg.Domains` 改为只在 `onAnswer` 判定 `ResultBlocked` 时累计（每桶仍保留 300 域名上限）；`onQuery` 不再把 allowed/unknown 域名写入排行。
  - `onAnswer` 仍为 blocked 应答保留 `Record.Elapsed`，但只有 `ResultBlocked` 之外的 `KindReply` 才累计 `hourAgg.Elapsed/Timed`，对齐 526 `finishLocked` 的 L251 判断。
  - `Log` 新增 `summaryReady/summaryBase`（`summaryBaseline` 保存当前小时之前 23 个关闭小时的 `hourly`、totals、全部被拦截域名的累计计数与 Top 5）；`buildSummaryBaselineLocked` 在跨小时或失效时一次构建；`Summarize` 复制 23 桶 + 现场叠加当前小时桶与当前小时域名（仅对当前小时域名查基线计数，再合并基线 Top5），不再每次遍历 24 桶并重排全部域名。
  - `noteMutationLocked`：任何写入置 `dirty`；若写到非当前基线小时（过去小时迟到应答）则清 `summaryReady`；当前小时变更不失效基线。`Reset`、`Restore` 清基线；`Summarize` 不改变 `dirty`、不落盘；`Snapshot` 结构/30 秒落盘节奏不变。
- `backend/internal/dnsqlog/log_test.go`：`TestSummarize` 更新为 blocked-only 排行与排除 blocked 的耗时口径；新增 `TestSummarizeTopFiveTieAndBlockedOnly`（并列排序/上限 5/排除 allowed）、`TestSummarizeTopFiveBaselineCandidateOverlay`（基线 Top 外域名被当前小时推入 Top5）、`TestSummarizeBaselineOverlayInvalidationAndCacheIsolation`（当前小时叠加、过去小时迟到应答失效、返回切片隔离、跨小时窗口）、`TestSummarizeReadDoesNotDirtyAndResetRestoreInvalidate`（读不落盘、Reset/Restore 失效）；新增 `bench_test.go` `BenchmarkSummarizeLargeWindow`（24 桶 × 300 域名）。
- `backend/internal/api/dnsfilter/records_test.go`：`TestSummaryEndpoint` 期望同步为 `.5` 真实口径（blocked 不计入 timed/elapsed，TopDomains 仅 blocked 1 条，averageMs=30）。
- 前端/三语/dist/内核/HTTP 路由未改：`verify-i18n.py` 输出 `en/zh/zh-tw` 均 2793 键通过；`git diff --stat -- panel/src panel/dist` 为空。
- 边界：main 仍为内存 48h 桶 + `openbox/dns-query-log` JSON 快照，未改成 526 的 SQLite 专用表/Flush 批次（不新增表、不迁移旧快照；旧快照里历史记下的非 blocked 域名无法追溯剔除，24h 后自然滚出）；`/api/openbox/dns-filter/summary` 的 `enabled` 仍经 `dnsfilter.Service.Status` 读 profile/state，本项只优化 `Summary` 计算基线，不改全局 profile 缓存；HTTP 字段/顶层顺序不变。


## 真机验证结果（2026-12-27，`.5` v0.1.526 原版 vs `.6` 旧基线/临时新构建）

- 构建：Linux `go build -trimpath -ldflags "-s -w -X main.version=dev-521sum"`；`.6` 临时 `openbox-panel` sha256 `ff9d63120ed5628d6f34cf5fd42fb097451cd5bfa42b87d9304384c5b117c4a1`（arm64 `eb8d6716…`）；`.5` 基线 `b570b1f40fc1ec38df8d11d42ad34b7394a0e09329ef07f266c4b14aefc43aab`，`.6` 基线 `ee0d25ff5c719bcb6fecc034ec40194053f3ac9c4e3c4db3d4e22ec7c1917913`。
- 基线备份：`.5` `/tmp/baseline-521sum-5.tar.gz` sha256 `c3bdca9f…19a4b`，`.6` `/tmp/baseline-521sum-6.tar.gz` sha256 `817478d5…42f226`（停 panel/core 后 `tar czf -C /opt open-box`）。
- 预检空态：`.5`/`.6` 的 `GET /api/openbox/dns-filter/summary` 均 200、1782 字节，顶层键 `averageMs/blocked/connected/elapsed/enabled/hourly/queries/timed/topDomains` 与 24 桶/空 topDomains 一致（`pre_baseline.json`）。

### 种子数据对照（两机停面板后用本地 SQLite 写入同一份数据再启动）

- 种子：`end` 为当前小时起点的 ms；23 个关闭小时 + 当前小时 + 1 个窗外小时（`end-24h`，应被排除）。小时统计：`h-23` q100/b10/e500.5/t40，`h-5` q200/b30/e1200.25/t90，`h-1` q150/b20/e800/t60，`h0` q50/b5/e250/t20；窗外小时 q999/b99 不出现。域名排行预置：`recent.example`15、`mid.example`12、`tie-a.example`10、`tie-b.example`10、`current.example`4、`old.example`4（同分 `current.example` 在前，第 6 名淘汰）、`sixth-drop.example`2；其余每小时填充计数 1 的 `bulk-*` 域名到 300（24h × 300 供性能对照）。期望合计 `queries=500 blocked=65 elapsed=2750.75 timed=210 averageMs=13.098809523809523`，Top5=`recent15, mid12, tie-a10, tie-b10, current4`。
- `.5`（526 DB `dns_filter_hours/dns_filter_domains`）：500/65/2750.75/210/13.098809523809523，24 桶逐字段等于期望，Top5 与期望完全一致。
- `.6` 旧基线 `ee0d25ff…`（`app_storage` `openbox/dns-query-log` 快照）：基础数值/24 桶与 `.5` 一致，但 `topDomains` 返回 **10** 条（`recent15, mid12, tie-a10, tie-b10, current4, old4, sixth-drop2, bulk-+00-0001, bulk-+00-0011, bulk-+00-0021`），与 `.5` 5 条不一致。
- `.6` 临时新构建 `ff9d6312…`：500/65/2750.75/210/13.098809523809523，24 桶逐字段一致，Top5 完全一致；`.5`/`.6` 的 `enabled/connected/queries/blocked/elapsed/timed/averageMs/hourly/topDomains` 九项全等（解析后序列化长度均 2298）。
- 结论：通过（种子基线 `seed_meta.json`、`seed_summary5_oldbase.json`、`seed_summary6_oldbase.json`、`seed_summary_new.json`）。

### 真实日志跟读与 blocked-only 排行（`/var/run/openbox-dnsmasq.log`）

- `.5` 未创建/写入日志文件，保持原基线；`.6` 停面板后把当前小时桶改为只保留 3 个命名域名（关闭小时仍 23×300），重启临时新构建并核对其 `/summary` 仍与 `.5`/期望逐项一致（`seed_small_meta.json`）。
- 旧基线 `ee0d25ff…` 对同一份小当前小时种子、向真实日志文件追加 20 组 `query[A] live-allowed.example` + `reply ... is 93.184.216.34`：
  - `connected:false→true`；`queries 500→520`，`timed 210→230`，`elapsed 2750.75→2750.796`；
  - `topDomains` 第一条变为 `{"domain":"live-allowed.example","count":20}` 且共 10 条（allowed 域名入排行，违反 462/526 blocked-only）。
- 换回临时新构建 `ff9d6312…` 重新播种同一小种子后重复同一 20 组日志行：
  - `connected:false→true`；`queries 500→520`，`timed 210→230`，`elapsed 2750.75→2750.785`；
  - `topDomains` 保持 `recent15, mid12, tie-a10, tie-b10, current4` 5 条，`live-allowed.example` 不在排行，`top same as seed=true`。
- 结论：通过（`live_old_small_6.json`、`live_new_small_6.json`、`live_old_6.json`、`live_new_6.json`）。说明：`.5` 日志采集只在其 DNS 接管/过滤启用时激活（当前基线 `connected:false`），故 live 行只追加到 `.6`，用两机同种子 `/summary` 对照与 462/526 反汇编验证 blocked-only/耗时口径。

### 重复轮询与 CPU 对照

- 稳定性：两机各连续 100 次 `GET /api/openbox/dns-filter/summary` 均 200 且每次响应字节与首包完全一致（`.5` 100 次 0.312s、`.6` 100 次 1.015s；`.6` 当时含 20 条 live 增量）；`Summarize` 不改 `dirty` 由单测覆盖，日志文件跟读正常。
- 本机基准 `go test -run '^$' -bench '^BenchmarkSummarizeLargeWindow$' -benchmem ./internal/dnsqlog`：改前 `2.23–2.31 ms/op、~1.39 MB/op、86 allocs/op`；改后 `8.0–8.4 µs/op（一次噪声 13.7 µs）、1288 B/op、4 allocs/op`。
- `.6` 本机 curl 2000 次 `/summary`（临时 cookie header 配置，面板 pid `/proc/<pid>/stat` utime+stime，测后删除配置）：
  - `.5` 526（同种子）：134 ticks / **1.34s CPU**，wall 2.03s，2000/2000 HTTP 200；
  - `.6` 旧基线（24h×300 种子）：3234 ticks / **32.34s CPU**，wall 29.59s，2000/2000 200；
  - `.6` 临时新构建（23h×300 + 当前 3 域名种子）：1451 ticks / **14.51s CPU**，wall 14.52s，2000/2000 200；
  - `.6` 新构建 500 次拆分：`/api/health` 0.09s CPU，`/api/openbox/dns-filter` 3.66s CPU，`/api/openbox/dns-filter/summary` 3.50s CPU——Summary 计算已降到与直接状态接口同量级（残差 ~7ms/请求来自 main `dnsfilter.Service.Status` 读 profile/state SQLite，非 Summary 聚合，属本项边界）。
- 结论：通过（`bench_5_seed.json`、`bench_6_old_seed.json`、`bench_6_new_seed.json`、`poll_stable.json`、`go-test-all.log`）。

### 恢复与复核

- 两机停 panel/core 后 `rm -rf /opt/open-box`、解 `/tmp/baseline-521sum-{5,6}.tar.gz -C /opt`、删除远端 tar 与 `.6` `/var/run/openbox-dnsmasq.log`，重启两个服务；复核：
  - `.5` `openbox-panel` `b570b1f4…c43aab`、`sing-box` `9abef276…1cbb`；`.6` `openbox-panel` `ee0d25ff…7913`、`sing-box` `28a8d6a8…f5ef`；
  - 两机 `health=200`、`core.running=true`；`/api/openbox/dns-filter/summary` 回到空态 1782 字节且与测试前 `pre_baseline.json` 文本一致；`/api/openbox/dns-filter` 文本与测试前一致；API Key 列表均 0；`.6` `pendingRestart` 保持测试前的基线状态（`pending:true,reasons:["system"]`）；`/tmp/baseline-521sum-*`、`/tmp/521sum-*`、`/var/run/openbox-dnsmasq.log` 均已清理；`.5` profile/二进制/基线数据已恢复，`.6` 完整 `/opt/open-box` 已恢复。
- 未改主路由 DHCP/网关，未动 `.7` 与 A~H，无手机实测；恢复证据 `post_restore_5.json`、`post_restore_6.json`。
