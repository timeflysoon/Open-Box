# v0.1.521 性能项静态预检表：延迟历史异步防抖合并落盘

范围：`v0.1.521` 发布项「修复路由器面板持续高 CPU 与高频磁盘写放大」中的 **延迟历史异步防抖合并落盘**。
不包含：故障转移状态脏比对（已做）、DNS 过滤汇总内存基线、service/status `/proc` 合并、SQLite 页缓存/WAL、connections 广播复用、多 WAN Netlink（例外 H）。

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 526 预期 | 需要测的格子 |
|---|---|---|---|---|
| 写入磁盘时机 | `panel/server/system/latency-history.mjs:67-71` `flush`：每次 `recordSamples` / `recordFromProxies` 有变化就同步 `store.setRaw(key, JSON.stringify(cache))` 并更新 `updatedAt`；调用点 `:94`、`:135` | `backend/internal/latencyhistory/latencyhistory.go:392` `mutateEx`：每次 `Add` / `Record` / `Sync` 有变化都 `Store.Update` 同步读改写 SQLite；写失败本次请求返回错误 | 内存立即更新并返回新 `updatedAt`；脏数据延迟落盘：尾部防抖 12 秒、自首次变脏最长 30 秒；期间多次变更合并成一次写；写失败保留脏标记并重试；优雅退出立即写盘 | 单条上报即时 API 可见、DB 暂不变化；约 12s 后落盘；连续 2s 上报在窗口/最长 30s 内合并落盘；写失败重试（单测）；未满防抖窗口时优雅退出仍保留样本 |
| API 版本号 | `updatedAt = now()` 在 `flush` 内更新；历史返回内存 `cache` | `updatedAt` 严格单调，但只有同步写盘成功后才推进；`Get` 直接读库 | `updatedAt` 在内存中立即严格单调推进；GET / version / POST samples / POST sync 立即看到；落盘失败不改变 API 可见状态 | 两机 POST 后 `updatedAt` 增长、GET 立即看到样本；落盘前后 API 值一致；不增加前端请求 |
| 关闭 / 重置 | 无显式关闭钩子（每次写即落盘） | 无关闭写盘；恢复出厂直接清库，读路径每次都读库 | `(*LatencyHistory).Close` 停定时器并 `doFlushUnderFlushMu` 补写脏数据；定时器回调带代际（`runTimerFlush` 校验 generation）；`Reset` 清缓存避免恢复出厂后旧缓存复活 | `.6` 临时构建 POST 后窗口内优雅重启，样本仍在；`.5` 同法对照；单测覆盖 `Close` / `Reset` |
| 独立站点历史 | 同文件 `key` 参数；站点用 `openbox/site-latency-history`（`:50`） | `Service{Store, File:"site-latency-history"}` 独立 `Store.Update` | 同一实现默认 12s/30s；节点与站点历史互不混写 | 单测两份文件；真机 `.6` 确认站点的 `site-latency-history` 不被节点历史写入连带改写 |
| 三语 / 前端 / 内核 | 无本项 UI；前端 `panel/dist` 轮询 `latency-history/version` | 前端无需改动；不改 `panel/src`、`panel/dist`、内核 | 526 该优化只有后端写盘策略；三语键集不新增 | 不改前端源码/构建产物；`verify-i18n.py` 无新增缺键；`.5/.6` 均用同一面板轮询路径 |

## 526 二进制对照依据

本地 `E:\tmp\up526-panel-bin`（sha256 `b570b1f4…c43aab`，与 `.5` `/opt/open-box/bin/openbox-panel` 一致）反汇编：

- `openbox/panelserver/internal/probe.NewLatencyHistory`（`ebada0-ebb080`）构造参数默认值：`0x2cb417800`=12s、`0x6fc23ac00`=30s、`0xa7a358200`=45s、`0x14f46b0400`=90s；写入结构偏移 `0xb8/0xc0`（主历史防抖/最长等待）与 `0xc8/0xd0`（指纹历史防抖/最长等待）。主历史对应 12s / 30s。
- `(*LatencyHistory).markDirtyAndScheduleLocked`（`ebe4a0-ebe6e0`）：置 dirty、计数递增、立即按 `max(now, prev+1)` 推进 `updatedAt`（字段 `0x108`），再设首次变脏时间并调度 `scheduleMainFlushLocked`；指纹历史用另一组定时器。
- `scheduleMainFlushLocked`（`ebdfa0-ebe1e0`）：`delay=min(12s, 30s-(now-firstDirty))`，停旧 timer、递增 generation、`time.AfterFunc(delay, ...)` 触发 `runTimerFlush`。
- `doFlushUnderFlushMu`（`ebe840-ebf5e0`）：锁内拷贝历史快照、计数，解锁后 `encoding/json.Marshal` + `storage.(*DB).Set` 写 `openbox/latency-history`；写成功且期间无新变化才清 dirty，否则重新调度；写失败不清 dirty 并重新调度。主历史与指纹历史分别写两个 key。
- `Close`（`ebf680-ebf8c0`）：置关闭、停 timer、执行 flush 后再返回；`runTimerFlush`（`ebe6e0-ebe7e0`）用 generation 丢弃过期回调。
- `RecordSamplesWithPrevUpdatedAt` 等记录函数只更新内存并 `markDirtyAndScheduleLocked`，不等待落盘；返回前后 `updatedAt` 来自内存快照。

## main 改造落点（预检阶段先记录，下面实现后补验证）

- `backend/internal/latencyhistory/latencyhistory.go`：Service 增加内存缓存、脏标记、防抖/最长等待定时器、串行 flush、`Close`、`Reset` 方法与可注入的短窗口测试参数；保持现有 JSON 文件形状（`history/archive/updatedAt`）不变。
- `backend/cmd/openbox-backend/main.go`：把站点历史 Service 提为局部变量；进程优雅退出时 `Close` 节点/站点历史；恢复出厂清库后 `Reset` 两者缓存，避免旧缓存复活。
- 不改前端、三语、内核、README；不触碰例外 A~H。


## 实现与验证结果（2026-12-27）

### 本地实现

- `backend/internal/latencyhistory/latencyhistory.go`：`Service` 改为**内存缓存 + 异步合并落盘**。`Add` / `Record` / `Sync` / `RecordWithInfo` 在 `s.mu` 内读改写内存，变化时立即严格单调推进 `updatedAt`（`max(now, prev+1)`）并 `markDirtyLocked`；默认窗口 `defaultFlushDelay=12s`、`defaultFlushMaxWait=30s`（测试可经 `FlushDelay` / `FlushMaxWait` 缩短）。`scheduleLocked` 按 `delay=min(12s, 30s-(now-firstDirty))` 重排 `time.AfterFunc`，用 `timerGen` 丢弃过期回调；`flushPending` 在 `flushMu` 内拷快照后锁外序列化写 SQLite，成功且期间无新变更才清 dirty，期间有新变更继续重排，写失败保留 dirty 并重新调度；`Close` 停 timer 并补写脏数据，`Reset` 清缓存/脏标记并停 timer；`Get` 返回缓存克隆，`ensureLoadedLocked` 只在首次读库。JSON 形状仍为 `history/archive/updatedAt`，未改 API/前端字段。
- `backend/cmd/openbox-backend/main.go`：`siteHistory` 提为与 `nodeHistory` 并列的变量并注入 `sitelatency.Service`；恢复出厂清库成功后调用 `nodeHistory.Reset()` / `siteHistory.Reset()`；最外层后台收尾包装在全部后台任务等待结束后调用 `nodeHistory.Close()` 与 `siteHistory.Close()`，失败仅 `log.Warn` 不阻断退出。
- `backend/internal/latencyhistory/latencyhistory_test.go`：原有同步写断言改为先 `flushNow` 再读库；新增 6 个异步用例：`TestDebouncedFlushCoalescesAndWaitsForQuietWindow`（窗口内合并、落盘后水位不回退）、`TestDebouncedFlushForcesWriteAtMaxWait`（连续变更下最长等待先落盘）、`TestCloseFlushesPendingAndRestartReadsIt`（Close 补写 + 新实例读回）、`TestFlushFailureKeepsDirtyAndRetries`（注入首写失败，保留内存并按重排定时器自动重试成功）、`TestResetDropsPendingAndCache`（Reset 后不把旧缓存写回）、`TestDebouncedFlushConcurrentRecords`（并发记录 + Close 最终全量落盘）；`TestRecordAndSeparateFile` 增加两份 SQLite key 的独立落盘/互不混写断言。
- 未改前端源码、`panel/dist`、三语文案、内核、HTTP 路由；不触碰 A~H 例外。

### 本地验证（2026-12-27）

- `gofmt -l cmd/openbox-backend/main.go internal/latencyhistory/latencyhistory.go internal/latencyhistory/latencyhistory_test.go`：无输出。
- `go test -count=1 ./internal/latencyhistory ./internal/api/latencyhistory ./internal/api/latency ./internal/sitelatency ./cmd/openbox-backend`：5 个包全部 `ok`（`internal/latencyhistory 2.727s`、`api/latencyhistory 1.062s`、`api/latency 5.837s`、`sitelatency 3.478s`、`cmd/openbox-backend 8.145s`）。
- `go vet ./...`：通过。
- Linux 构建：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o openbox-panel-amd64 ./cmd/openbox-backend` → 21,536,928 字节，sha256 `4db05e79bebb84973ae5a7e874c8374cb18fbd153224024cddb3f956d1c55e3f`；arm64 同参数 → 19,923,104 字节，sha256 `5e84dd5bd599af8df2e2187c51f2896499e35426262fcde2e81e0175115f3349`。
- `python panel/scripts/verify-i18n.py`：`en/zh/zh-tw` 均 2793 键，通过。
- 注：Windows 主机无 cgo 环境未跑 `-race`；首轮 CI 在 `TestFlushFailureKeepsDirtyAndRetries` 报测试闭包 `writes++` 与测试轮询读的 data race，改为 `atomic.Int32` 后，WSL Linux Go 1.27.4 执行 `go test -race -count=1 -timeout 120s ./internal/latencyhistory ./internal/api/latencyhistory ./internal/api/latency ./internal/sitelatency ./cmd/openbox-backend` 全通过（3.467s / 1.086s / 3.281s / 1.865s / 8.214s）。

### 真机逐项对照（.6 main 临时 vs .5 v0.1.526）

部署与身份：`.6` 临时替换 `/opt/open-box/bin/openbox-panel` 为上面的 amd64 构建 sha256 `4db05e79…` 并重启服务；`.5` 运行原版 v0.1.526 sha256 `b570b1f4…`（与本地 `E:/tmp/up526-panel-bin` 一致）。证据目录 `E:/Claude/ob521perf-results/`。

| 预检格子 | .6 main 临时（实测） | .5 v0.1.526（实测） | 结论 |
|---|---|---|---|
| 单条上报即时可见、尾部防抖约 12s | 向 `AI` POST 1 条（`delay=840`，`main-6-debounce.json`）：POST 200，`updatedAt=1798335842128`，GET 立即含该样本；**设备本地时间**第 6s 查 SQLite 文件不含该时间戳，第 14s 含；随后 `version` 仍为 `1798335842128` | 同一动作（`upstream-5-debounce.json`）：POST 200，`updatedAt=1798335902381`，GET 立即含；设备本地第 6s 不含、第 14s 含；`version` 仍 `1798335902381` | 一致（12s 尾部防抖） |
| 连续 2s 上报，最长等待 30s 强制落盘 | 15 次 POST（t=0..28s 每 2s 一条 `AI`，delay 700..714；`main-6-maxwait.json`）：15 次全 200，15 个 `updatedAt` 严格递增（`1798335497606`→`1798335525606`）；以首条 `updatedAt` 所在秒为基准，设备本地第 29s 查中后段样本 `i10` **不存在**，第 32s **存在** | 同一动作（`upstream-5-maxwait.json`）：15 次全 200，`updatedAt` 严格递增（`1798335574134`→`1798335602141`）；第 29s `i10` 不存在，第 32s 存在 | 一致（30s 上限，且期间未按 12s 尾部提前落盘） |
| 未满防抖窗口优雅退出仍保留样本 | `main-6-close.json`：POST `AI` 后 GET 立即含、DB 在 0.36s 时不含；执行 `/etc/init.d/openbox-panel restart`（rc=0，0.82s 恢复健康）；重启后 1.48s DB 已含、`updatedAt` 保持 `1798335681755`，重启后的 GET API 也含 | `upstream-5-close.json`：POST 后 GET 立即含、DB 在 1.01s 时不含；同样 restart（rc=0，0.87s 恢复）；重启后 2.30s DB 已含、重启后的 GET API 含 | 一致（均远小于 12s 防抖，Close 生效） |
| 节点历史写入不连带改写站点历史 | `main-6-site-isolation.json`：POST 前 `openbox/latency-history` updated_at `2026-12-27 01:41:40`，`openbox/site-latency-history` 为 `2026-12-25 12:14:28`（4320 字节）；POST 后 13.5s 节点行更新为 `01:42:49`，样本已在 DB，站点行仍 `2026-12-25 12:14:28`（4320） | `upstream-5-site-isolation.json`：站点行前后均 `2026-12-26 03:21:52`（16938 字节）；节点行 `after_late` 快照已更新到 `2026-12-27 01:45:14` 且样本已落盘（`.5` 当时有其他后台变更重置了尾部定时器，13.5s 快照尚未写，`after_late` 快照已写；更早一次快照在 `01:43:09` 已首次看到落盘） | 一致（独立 key，站点不被节点写连带改写） |
| 写失败重试 / Reset / 并发 / 代际 | 单测覆盖：`TestFlushFailureKeepsDirtyAndRetries`（首写失败后自动重试）、`TestResetDropsPendingAndCache`、`TestDebouncedFlushConcurrentRecords`、`TestDebouncedFlushCoalescesAndWaitsForQuietWindow`（跨代际重排定时器） | 同实现单测；`.5` 固件无法注入写失败，未做破坏性故障注入 | 单测通过；真机未做故障注入/恢复出厂（避免擦除两机配置，按预检表已有单测覆盖） |

真机补充说明：`.6` 与 `.5` 的 `POST /api/openbox/latency-history/samples` 均返回 200 并在 POST 后立即从 `GET /api/openbox/latency-history` 看到样本，`updatedAt` 落盘前后保持不变；`.5` 站点隔离快照在 13.5s 尚未落盘是后台另有变更重置定时器，稍后 `after_late` 已落盘，非算法差异（同文件干净 6s/14s 检查两机一致）。

### 真机基线恢复

- `.6`：停止 `openbox-panel` 后以备份 `/e/tmp/baseline-521perf-6.tar.gz`（sha256 `304e5ede…`）还原 `/opt/open-box` 并启动；恢复后 binary sha256 `ee0d25ff5c719bcb6fecc034ec40194053f3ac9c4e3c4db3d4e22ec7c1917913`，`/api/health` 200，带 cookie 的 `/api/openbox/latency-history` 200 且不含测试样本时间戳 `2026-12-27T01:44:01.501506Z`；`/tmp/baseline-521perf-6.tar.gz` 已删。
- `.5`：同法以 `/e/tmp/baseline-521perf-5.tar.gz`（sha256 `78c2dda3…`）还原并启动；恢复后 binary sha256 `b570b1f40fc1ec38df8d11d42ad34b7394a0e09329ef07f266c4b14aefc43aab`，`/api/health` 200，`/api/openbox/latency-history` 200 且不含 `2026-12-27T01:44:58.815118Z`；`/tmp/baseline-521perf-5.tar.gz` 已删。
- 未改主路由 DHCP/网关，未动 `.7` 与 A~H；两机测后均回到各自基线。
