# v0.1.522 订阅评分曲线复用计算结果 —— 静态预检表（462 / main / 526）

日期：2026-12-27
范围：`订阅评分曲线复用计算结果，减少定期检测、流量统计、规则更新时的重复工作（522）`
结论：本项是性能/复用语义改动，响应形状与前端三语不变；按 526 二进制反汇编与 `.5` 只读实测结果，在 main 的 `internal/nodequality` 实现等价的订阅评分结果/曲线复用缓存（按成员集合、条件、探测修订、带宽修订分键；节点/订阅/档案变更清空；LRU 64；流量更新不使曲线缓存失效而是只刷新流量字段）。

## 1. 预检表

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 订阅评分历史/曲线 | 无 `scoreHistory`（`E:/Projects/ref-v0.1.462/panel/server/index.mjs` 全文 `scoreHistory` 0 次）；`ZT` 的 `describe` 每次遍历全部节点 `summarize`/`evaluate`/`Ph` 汇总，返回 `score/scoreAt/...`，没有历史数组 | 有 `scoreHistory`：`query.go:365 queryUncached` 每轮对每订阅 `pushScoreHistoryLocked`（`nodequality.go:231`），最多 60 点，`SubscriptionQuality.ScoreHistory` 直接读 `Hist`；节点级 `NodeHist` 60 点 | 526 有订阅级评分历史；`Describe` 调 `computeSubscriptionScoreHistory`（`0xf4e4a0`），合并持久历史与回放曲线后返回 `scoreHistory`；`mergeSubscriptionScoreHistory`（`0xf48340`）按 at 合并、过滤无效点、最多 60 条 | `.5`/`.6` 部署后接口 `subscriptions[].scoreHistory` 形状、点数、排序一致；历史短/满时一致（行为） |
| 曲线计算缓存（核心） | 无缓存；每次 `describe` 全量重算 | 无曲线缓存；只有整个 Query 的 15 秒 TTL 结果缓存（`query_cache.go:13 defaultQueryTTL`、`query.go:351 Query`），参数全等才命中；`version` 任一探测/流量写入都 +1（`nodequality.go:328 ObserveLatency`、`:378 Tick`），流量统计每 10 秒写一次会把 Query 缓存打掉 | 526 `NodeQualityManager` 有曲线缓存：`lookupCurveCache`（`0xf40980`）/`putCurveCache`（`0xf40dc0`）/`clearCurveCache`（`0xf408c0`）/`markCurveEntryPersisted`（`0xf41760`）；`computeSubscriptionScoreHistory` 命中时直接复用缓存 entry（结果字段 +0xe0/+0xe8/+0xf0/+0xf8），不调用 `replaySubscriptionCurve` | 单测：相同输入第二次复用、不再计算；不同查询参数（搜索/分页/展开）命中同一订阅曲线缓存；真机：重复请求 `scoreAt`/历史不重复写 |
| 缓存 key 组成 | — | 仅 Query 参数全等 + 数据 `version`，不区分哪些数据变化 | `computeSubscriptionScoreHistory` 组装 base key：订阅 id/条件、`hashSubscriptionHistoryMembers`（`0xf49f00`）成员集合哈希、`liveBandwidthVersions`（逐节点 `curveBandwidthSource.version`，`0xf5a500`）、`curveProbeVersion`（`0xf5a2c0`，遍历 store 修订取最大值）、权重/周期等条件；`formatCurveSFKey`（`0xf4b1c0`）生成 singleflight key | 单测：成员集合变化、权重/周期（condition）变化、节点探测更新、带宽样本更新分别 miss；仅流量更新命中 |
| 缓存容量与回收 | — | Query 缓存无上限（按 Query 参数组合增长），TTL 到期才删 | `putCurveCache` 容量 64（`cmp qword ptr [rsi+0x28], 0x40`），超出按 LRU 摘链；命中时把元素移到队首 | 单测：插入第 65 个触发最旧条目回收；命中刷新 LRU 次序 |
| 失效时机：配置/订阅/节点 | — | `main.go:1696` 构造 `nqSvc` 后只 `nodequalityapi.Register`（`:1777`），未注册 store 写入监听；`Store.AddOnChange` 已存在于 `internal/store/store.go:79`，`main.go:1037` 有 service/status 用例 | `NewNodeQualityManager.func3`（`0xf41a80`）作为 Store.OnChange 回调：key 为 `nodes`/`subscriptions`/`profile` 时递增内部状态版本、清空相关 state 缓存（profile 另置 `[+0x1a0]=0`），最后调用 `clearCurveCache`；其它 key 直接返回；`Stop`（`0xf5a1e3`）/`Reset`（`0xf5a285`）也清空曲线缓存 | 单测：`ClearCurveCache`/store 通知 `nodes`/`subscriptions`/`profile` 后 miss；其它 key 不清；真机：改档案权重/订阅后评分历史按新条件重算（对比 `.5`） |
| 失效时机：探测/带宽/时间 | — | `ObserveLatency` 有新样本 `version++`；`Tick` 有流量写入 `version++`；没有 per-node 修订，也没有时间状态校验 | 曲线 key 只随成员、条件、每节点探测修订、每节点带宽历史版本变化；节点/订阅/档案配置变化才显式清空；流量写入不属于曲线 key（不使曲线缓存失效） | 单测：`ObserveLatency` 仅目标节点失效/整订阅 miss；`Tick` 流量变化不触发曲线 miss 而响应 Up/Down/ActiveMs 仍刷新；真机：有连接流量时评分历史不涨点、使用量变化 |
| 并发去重 | — | Query 在 `s.mu` 串行，无 per-key singleflight | `computeSubscriptionScoreHistory` miss 时 `singleflightGroup.Do`（`0xf4f220`/`0xf4f...`，`func2 0xf4f820`）只重放一次，结果 `putCurveCache`；命中不重放 | 单测：并发同 key 只计算一次；并发不同 key 各自计算 |
| 结果持久化/写入节流 | — | 每次 Query 算分成功都 `rememberScoreLocked` + `pushScoreHistoryLocked`（内部按 at 去重） | 526 重放后仅在满足覆盖/新点条件时 `RememberScoreHistory` 并 `markCurveEntryPersisted`；已持久化 entry 命中不再写；合并历史仍返回 | 单测：重复查询不新增历史点；新探测产生的新 at 追加；60 点截断滚动 |
| 定期检测/流量统计/规则更新路径 | 462 无历史；`start()` 每 60 秒只 refresh context + flush（`index.mjs:270` 尾部 `setInterval`） | `Run`（`nodequality.go:479`）10 秒 `Tick` 采集流量并每分钟 `Flush`；没有流量/探测触发的评分曲线重算复用；查询到来时整段重算 | 526 上述三类事件发生导致修订变化才重算；无变化时复用缓存，流量/规则等不改评分的更新不重复重放（发布说明） | 真机：让流量持续写入、等待多轮 Tick，比较 `.5`/`.6` 的 Query 响应耗时/评分历史稳定性；改 profile 权重后两边都重算 |
| 前端 dist / 源码 / 三语 | 无 `scoreHistory` 读取 | 概览 `NodeQualityCard` 已消费 `subscriptions[].scoreHistory`；本次只改后端，不改 `panel/src`、`panel/dist` 与 i18n 文案 | 526 前端使用同一 `scoreHistory` 字段（订阅评分柱状图）；无新弹窗/按钮/下拉/路由/端口/三语键 | `git diff --stat -- panel/src panel/dist` 应为空；`verify-i18n` 2793/2793/2793；`.5`/`.6` 概览评分柱槽位/高度/提示行为一致 |

## 2. 526 反汇编核对记录

二进制：`E:/tmp/up526-panel-bin`（stripped Go ELF，函数表 `E:/tmp/unlock/v526-funcs.txt`）
- `0xf408c0 clearCurveCache`：加曲线缓存锁，清空 map/list，重置计数。
- `0xf40980 lookupCurveCache`：加锁遍历缓存条目，entry 的 `+0xd0/+0xd8` 两个标量必须满足调用方阈值/版本判断；不满足返回 miss；命中取 `+0xe0/+0xe8/+0xf0` 结果与 `+0xf8` persisted 标志。
- `0xf40dc0 putCurveCache`：构造 entry（`+0xd0`/`+0xd8` 写 key/version，`+0xe0..+0xf0` 写结果，`+0xf8` persisted），先按已存在 key 更新，再压入 LRU；容量常量 `0x40`（64），超出时摘最旧元素。
- `0xf41760 markCurveEntryPersisted`：置 entry `+0xf8=1`，避免重复持久化。
- `0xf4e4a0 computeSubscriptionScoreHistory`：默认 limit `0x3c`（60）；`ScoreHistory`（`0xf3a040`）取持久历史 → `hashSubscriptionHistoryMembers` → `liveBandwidthVersions` → `curveProbeVersion` → 组 key → `lookupCurveCache`；命中直接走返回路径；miss 用 `formatCurveSFKey` + `singleflightGroup.Do`（func2 `0xf4f820` 内再次 lookup→`replaySubscriptionCurve`→`putCurveCache`）→ 满足条件时 `RememberScoreHistory` + `markCurveEntryPersisted` → `mergeSubscriptionScoreHistory`。
- `0xf5a2c0 curveProbeVersion`：遍历 store 修订集合取最大值（`cmovb` 保留较大值）。
- `0xf5a500 curveBandwidthSource.version`：调 `BandwidthHistoryStore.resolveIdentitiesRLocked` 后按身份取带宽版本。
- `0xf41a80 NewNodeQualityManager.func3`：Store.OnChange 回调；仅 key 字符串 `nodes`/`subscriptions`/`profile` 进入失效路径（递增版本、清 state、profile 清 `+0x1a0`），并调 `clearCurveCache`；`Stop`/`Reset` 同样清空。
- `0xf48340 mergeSubscriptionScoreHistory`：合并持久历史与回放曲线两个切片，过滤 `At<=0` 及既无分又非 failed 的点，最多 60 条。

## 3. 真机只读预检（未改配置/数据）

时间：2026-12-27 17:32–17:42（设备本地时间），接口 `GET /api/openbox/node-quality?allSubscriptions=1&allNodes=1`，登录会话沿用 `E:/Claude/ob5.cookie`/`ob6.cookie`（不写入文档）。
- `.5`（v0.1.526）：HTTP 200，耗时首次 28.3ms、后续 11.3/18.7ms；1 个订阅「牛逼」，`score=51`（之后刷新）、`scoreAt=1798364405452`、`scoreHistory` 60 点，keys：`activeMs,assessed,availability,bandwidthCheck,bandwidthCount,checks,coverage,down,download,enabled,failed,grade,id,jitter,latency,mode,name,provisional,score,scoreAt,scoreHistory,scoreStale,total,unknown,up,upload,usable`。抽样历史点 at `1798347192192`→`1798363745447` 等，点键 `at,score,provisional`。
- `.6`（main 基线）：HTTP 200，耗时首次 59.8ms、后续 21.8/4.0ms；1 个订阅「牛逼」，`score=29`、`scoreAt=1798364317692`、60 点，订阅 keys 多 `nodes/nodePage/nodePageSize`（因请求 `allNodes=1`）；点键同样 `at,score,provisional`。
- 17:32 与 17:42 两次查询间隔期间未向两机发查询：`.5` 新增历史点 `1798364076630 (17:34:36)`、`1798364405452 (17:40:05)`，间隔约 330 秒（3 个节点探测批次）；`.6` 只记录到 `1798364317692 (17:38:37)` 一个点，说明 main 仅在查询时把最新 `scoreAt` 推入历史，缺中间批次。
- `.5` 只读拷贝 `openbox.sqlite`（`E:/Claude/ob522score/db5`）：`node_quality_score_history` 6662 行，其中当前订阅条件 60 行，API 返回与 DB 最近 60 行一致；`node_quality_hours` 364 行带每小时 probes；`node_quality_last_scores` 202 行（含旧条件）。`scoreHistory` 全量来自持久历史（满 60 点场景）。
- `.6` 现有 `query_cache.go` 15 秒缓存内重复查询响应 `at` 不变；超过 15 秒后因没有新数据 `at` 变但 `scoreAt`/`scoreHistory` 不变。

## 4. main 等价自构方案与验收

1. `backend/internal/nodequality` 新增 `curve_cache.go`：
   - `probeRev map[string]uint64`：`ObserveLatency` 成功记录探测时递增对应节点修订。
   - 带宽修订：对 `Bandwidth(tag)` 样本序列（At/Mbps/Failed/LowerBound）做稳定 FNV 指纹；无样本/无回调为 0。
   - 曲线 key：`subID + condition(权重/周期) + 成员集合哈希(排序唯一 tag + 协议/区域) + 每成员 probeRev + 每成员带宽指纹 + cfgGen`。
   - LRU 容量 64；`ClearCurveCache()` 清空并递增 `cfgGen`；`main.go` 给 `st.Core()` 加 `AddOnChange`：仅 `nodes`/`subscriptions`/`profile` 调 `ClearCurveCache`（复用 1037 行现有模式）。
   - 每条缓存存该订阅本轮已算好的节点评分结果、聚合结果、订阅条件与已持久化历史快照；命中直接复用节点评分/汇总（避免 `summarize` 全小时探针扫描、`evaluate`、`aggregateNodes`、重复写 `Last`/`NodeHist`/`Hist`），只重算响应需要的流量字段（Up/Down/ActiveMs，遍历槽位，不扫探针）与详情图表（仅 details 请求时取 `probeSeries`）。
   - 命中前校验时间状态（健康/过期、下载样本窗口/过期档位）与当前 `now` 一致；不一致按 miss 重算，保证不返回过期状态。
   - `s.mu` 已串行化同 key 计算；再在 `Service` 内做 key 级 singleflight 等价（持锁内 lookup→compute→put，不会并发重复计算）。
   - 保留 Query 级 15s 缓存；曲线缓存与其独立，流量 Tick 不改 `probeRev`/带宽指纹，不清曲线缓存。
2. 单测：相同输入复用计数；不同查询参数共享；探测/带宽/成员/权重周期/`ClearCurveCache` 分别失效；流量 Tick 命中且流量字段刷新；LRU 64 回收；时间状态变化 miss；并发同 key 只计算一次；不重复写 ScoreHistory、60 点滚动；`go vet`/聚焦测试/基准（有缓存 vs 禁用缓存）。
3. 前端/三语：核对 `panel/src`、`panel/dist` 无改动，`verify-i18n` 2793/2793/2793。
4. 真机：部署 `.6` 临时构建（备份两机基线）与 `.5` 逐项对比：字段形状、60 点历史、重复请求不重复写、新探测追加、流量 Tick 后使用量更新而历史不重复、profile 权重变化后按新 condition 重算；sing-box 与 mihomo 内核各测一遍；允许临时改 `.5` 档案验证后立即恢复；记录命令/输出并恢复基线校验。
5. 文档：`STATUS.md`、`UPSTREAM-DIFF.md`、本文件追加实现与真机结果；保存 patch 到 `E:/Projects/0315-align-522-score-curve-cache.patch`；提交推送并查 GitHub Actions CI。

## 5. 实现与本地验证（2026-12-27）

实现文件：
- 新增 `backend/internal/nodequality/curve_cache.go`：`curveCacheKey`（订阅/条件/成员集合哈希/每节点 `probeRev`/每节点带宽样本指纹/`cfgGen`）、LRU 64（`maxCurveCache`）、`getCurveLocked`/`putCurveLocked`/`prevCurveHistoryLocked`/`ClearCurveCache`/`CachedCurveCount`；`summaryForQueryLocked` 用 `maxSummaryCache=20000` 按探测修订+小时缓存探测汇总（`oldest` 滑出 24h 或 `next<=now` 时重算），再叠加 `trafficTotals`；`curveEntryValid` 校验成员、探测 summary、下载指针/值与当前时间状态，时间状态不一致按 miss 处理。
- 新增 `backend/internal/nodequality/subscription_score.go`：`buildSubscriptionLocked` 提取原 `queryUncached` 的订阅评分循环；命中缓存时复用 `nodes/ag/history` 并刷新 `Up/Down/ActiveMs`，未命中时计算节点分/聚合/订阅分并入 `Last`/`NodeHist`/`Hist`；历史按「首次回放 / 后续同成员增量追加 / 当前点合并」维护，`replaceScoreHistoryLocked` 相同不置 dirty。
- 新增 `backend/internal/nodequality/curve_replay.go`：`replaySubscriptionCurveLocked` 按 5 分钟桶取桶内最新探测时刻，`summarizeAt`+`downloadOf`+`evaluate`+`aggregateNodes` 回放最多 60 点（Coverage≥0.8 且 Score 非空才出点）；`mergeScoreHistory` 同 `at` 后写覆盖、过滤无效点、排序后保留最新 60 点。
- 修改 `backend/internal/nodequality/hours.go`：拆出 `summarizeProbesBounds`（返回 summary、窗口内最早探测、最早未来探测时刻）与 `trafficTotals`，原 `summarize` 复用两者；`score.go` 抽出 `stateFromSummary` 供缓存校验复用；`nodequality.go` 增加 `probeRev`（`ObserveLatency` 成功时递增）、汇总/曲线缓存字段，`Run` 的每分钟 flush 分支先 `Snapshot(ctx)` 再 `Flush`；`query.go` 新增 `Snapshot(ctx)` 并改用 `buildSubscriptionLocked`；`cmd/openbox-backend/main.go:1781` 注册 `Store.AddOnChange`，仅 `nodes`/`subscriptions`/`profile` 调 `nqSvc.ClearCurveCache()`。
- 前端/三语未改：`git diff --stat -- panel/src panel/dist` 为空；`python panel/scripts/verify-i18n.py` 输出 `zh/en/zh-tw` 各 2793 键并通过；`git diff --check` 无输出；`gofmt -l internal/nodequality cmd/openbox-backend` 无输出。

本地检查：
- `go vet ./internal/nodequality ./internal/api/nodequality ./cmd/openbox-backend` 通过。
- `go test ./internal/nodequality ./internal/api/nodequality ./cmd/openbox-backend -count=1` 通过；`internal/nodequality` 新增 9 个曲线缓存用例全部通过（共享缓存、输入失效、流量 Tick 命中并刷新流量、LRU 64、时间状态校验、并发单次计算、Snapshot 写历史、命中/清空后与现算 JSON 逐字节一致、新条件回放）。全量 `go test ./...` 除本机既有 Windows `internal/mihomo`/`internal/nsprobe` 失败外其余通过。
- 基准（本机 Windows i5-11320H，40 节点×96 条探测，1s 采样）：`BenchmarkCurveCacheHit-8` 83.8–85.7µs/op、约 45.9KB/op、195 allocs/op；`BenchmarkCurveCacheMiss-8` 6.3–14.9ms/op、约 5.10MB/op、29214 allocs/op（仅开发机相对参考，不当作设备耗时结论）。
- Linux amd64 最终构建：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o E:/Claude/ob522score/openbox-panel-522 ./cmd/openbox-backend`，sha256 `545809f181708490e466a4915854b416fc93af3f98eb4e699154d62a615764b0`。

## 6. .6 临时部署与 .5 真机对照（2026-12-27）

环境：`.5` 保持原版 v0.1.526 `openbox-panel` sha256 `b570b1f40fc1ec38df8d11d42ad34b7394a0e09329ef07f266c4b14aefc43aab`；`.6` 基线 `ee0d25ff…c1917913`，临时部署最终构建 `545809f1…615764b0`（备份 `/tmp/openbox-panel-522-baseline`，测后恢复）。接口均为 `GET /api/openbox/node-quality?allSubscriptions=1&allNodes=1`。

1. 响应形状：两机顶层 keys 相同（`at,page,pageSize,periodHours,subscriptions,total,windowHours`）；`.5` 订阅 27 keys 与 `pre_nq_5.json` 一致，`.6` 订阅 30 keys（多 `nodes,nodePage,nodePageSize`）与 `pre_nq_6.json` 一致；`scoreHistory` 点均为 `at,score,provisional`，未新增/缺失字段。
2. 重复查询与历史：部署后 `.6` 首次/后续 200，`score=30, scoreAt=1798366186646, scoreHistory=60`（span 6.00h），与 `.5` 同期 `score=32, scoreAt=1798366055714, scoreHistory=60`（span 5.04h）同样为 5 分钟级探测点；重复请求两机稳定，`.5` 11–30ms、`.6` 17–78ms（含首轮冷态，设备/数据量有差异）。
3. 后台定期快照：`.6` 在 18:10:52 记录 `bg_start_6` 最后点 `at=1798366248126`，期间不向 `.6` 发 HTTP，420.7 秒后（18:17:53）查询得最后点 `at=1798366579184`；远端 `openbox.sqlite` mtime=1798366596（18:16:36），位于起止时刻之间且在结束查询之前，说明后台每分钟 `Snapshot`/`Flush` 已在无面板请求时写入新历史点（不是查询时补写）。`.5` 同期新增 `1798366397143`、`1798366614814` 两点，模式一致。
4. profile 权重条件切换：两机 `PUT /api/openbox/profile {"nodeScoreWeights":{"latency":41,"jitter":29,"download":30}}` 均 200 并立即返回新曲线；`.5` 60 点/span 6.13h/score 32，`.6` 59 点/span 6.4h/score 30（`.6` 仅 14 节点，部分 5 分钟桶覆盖不足被跳过；`.5` 18 节点满 60 点）；随后两机恢复 `{40,30,30}` 均 200，profile 逐字段相等，`.5` 回 60 点/score 32，`.6` 回 59 点后随时间/后台快照回到 60 点；`.5` 仅临时修改档案并恢复，未改其二进制或部署。
5. sing-box / mihomo 双内核：`.6` 临时构建切 mihomo（`POST /api/openbox/kernel/switch {"kernel":"mihomo"}` 返回 `{ok:true,code:0}`，`service/status.core.kernel=mihomo,running:true`）后 node-quality 200、60 点/score 16/`at=1798366762069`；切回 sing-box 后 200、60 点/score 11/`at=1798366766818`。`.5` 同步切 mihomo 200、`core.kernel=mihomo`、node-quality 200、60 点/score 22/`at=1798366734679`；切回 sing-box 后 200、60 点/score 22 同点。两机在该链路均未出现错形/空历史。
6. 回放数值口径差异（如实记录）：用 main 当前 `summarizeAt+downloadOf+evaluate+aggregateNodes` 在本地对 `.5` 历史探测回放，个别历史点分数与 `.5` 不一致（例：12:09:42 目标 36、main 回放 30；默认条件最新点目标 33、main 回放 27）；`.5` 浏览器实时节点分（96/89/88/80/78/72/54/38 等）满足 main 当前 `evaluate` 算法，但 `.5` 526 的订阅历史回放在 `replaySubscriptionCurve`/`prepareSubscriptionHistoryNodes` 中使用独立的聚合口径（含 `computeAverageAndFailedFromTop10Value` 等），main 保留现有节点评分/聚合口径，因此本项对齐的是**缓存键、复用失效、回放/合并结构与 5 分钟桶行为**，不保证 526 的历史逐点分数数值相等；不为此改动既有评分算法。

## 7. 测后恢复与边界

- `.6` 已恢复基线：`/opt/open-box/bin/openbox-panel` sha256 `ee0d25ff5c719bcb6fecc034ec40194053f3ac9c4e3c4db3d4e22ec7c1917913`，`sing-box` `28a8d6a8…a1f5ef`，`mihomo` `bd58a49a…c7c2f13`；`/api/health` 200，API Key 列表 `[]`，`conflicts=[]`，`core.kernel=sing-box,running=true`，profile 权重 `{40,30,30}`；`/tmp/openbox-panel-522-baseline` 与 `.new` 已清理。`pendingRestart` 由测前 `{pending:true,reasons:["system"]}` 变为 `{pending:false,reasons:[]}`：验证中切核/重启已应用当前档案，属测后残留状态差异（不影响运行与基线文件哈希）。
- `.5` 已恢复/保持基线：`openbox-panel` `b570b1f4…c43aab`、`sing-box` `9abef276…61cbb`、`mihomo` `6d2a5b94…f0f1`；`/api/health` 200，API Key 列表 `[]`，`conflicts=[]`，`core.kernel=sing-box,running=true`，profile 权重 `{40,30,30}`，`pendingRestart.pending=false`；无 `/tmp/openbox-panel-522*` 残留。
- 边界：`Tick` 流量刷新且曲线命中、`nodes/subscriptions/profile` 通知清理、其它 key 不清、LRU/并发/时间失效均由单测覆盖；真机未做破坏性注入或长时间流量压测。`.6` 条件历史 59 点属节点数/覆盖不足导致的数据相关点差；回放逐点分数差异见第 6 节第 6 条。前端/三语/内核/端口/A~H 均未改。
- 证据：`E:/Claude/ob522score/run/{post_deploy_nq_6.json,cmp_nq_5.json,cmp_nq_6.json,bg_start_6.json,bg_end_6.json,bg_start_6.ts,weight41_5.json,weight41_6.json,mihomo_nq_5.json,mihomo_nq_6.json,singbox_nq_5.json,singbox_nq_6.json,post_restore.json}`；基线快照 `E:/Claude/ob522score/baseline/pre.json`。
