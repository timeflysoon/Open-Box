# v0.1.521 SQLite 页缓存、后台 WAL 截断/空洞回收与流量长尾折叠：静态预检表

范围：`v0.1.521` 性能项中的 **SQLite 页缓存 8 MiB、后台 WAL 截断/磁盘空间保护型空洞回收、提前折叠历史小时流量长尾**。
证据口径：`462` 为旧行为基线；`main` 为本次修改前仓库（HEAD `2c680625`）；`526` 为 `.5` 当前运行态（binary sha256 `b570b1f4…c43aab`）与本地 v0.1.526 反汇编（函数地址见 `E:/Claude/dis526-*.txt`）。2026-12-27 真机只读核对：`.5` `/api/openbox/traffic/usage` 为 `collapseAfterDays=7`，`.6` 为 `30`；`.5` `openbox.sqlite` 5,591,040 字节、`-wal` 4,128,272 字节，`.6` 1,675,264 字节且无 `-wal/-shm`。

| 项目 | 462 行为（文件 / 函数） | main 现状 | 526 预期 | 需要测的格子 |
|---|---|---|---|---|
| SQLite 打开参数 | `panel/server/index.mjs:340`：`PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL; PRAGMA wal_autocheckpoint = 1000`；无 cache_size/temp_store | `backend/internal/store/sqlite.go:111-126` `openDB`：仅 DSN `journal_mode(WAL)`、`busy_timeout(5000)`；无 cache_size、synchronous、autocheckpoint、temp_store | `dsnForPath` 0xa4cf20 / `initSchemaAndPragmas` 0xa4fe00：`_pragma=busy_timeout(%d)`、`cache_size(-8000)`、`temp_store(MEMORY)`、`synchronous(NORMAL)`、`wal_autocheckpoint(1000)`、WAL；默认 timeout 60s。连接上 `PRAGMA cache_size=-8000`（8 MiB）、`temp_store=MEMORY`、`synchronous=NORMAL`、`wal_autocheckpoint=1000` | 新建库与旧库升级后查 `PRAGMA journal_mode/cache_size/temp_store/synchronous/wal_autocheckpoint/busy_timeout/auto_vacuum`；`.6` 与 `.5` 同口径对照 |
| 新库 auto_vacuum | 462 无 `auto_vacuum` 设置（默认 NONE） | main 无 `auto_vacuum` 设置 | `initSchemaAndPragmas` 在 `page_count==0 && auto_vacuum==0` 时先 `PRAGMA auto_vacuum = INCREMENTAL`；`1..4` 页时 `temp_store=FILE → auto_vacuum=INCREMENTAL → VACUUM → temp_store=MEMORY`（失败回滚 NONE） | 新建空库后 `PRAGMA auto_vacuum` = 2；重启保留；旧库不强行重建 |
| 后台 WAL 截断 | 462 无后台循环、无 checkpoint(TRUNCATE) | main 无 | `runDBMaintenanceLoop` 0x10d29a0：启动 120s（`0x1bf08eb000`）后先做一次全量维护；之后每 10 分钟（`0x8bb2c97000`）触发 WAL 专用分支，30s 超时（func2 `context.WithTimeout` `0x6fc23ac00`）调 `MaintainWithOptions(WALOnly=true)`；`-wal` 大小 **> 4 MiB**（`0x400000`）才执行 `PRAGMA wal_checkpoint(TRUNCATE);`；失败日志 `[storage] WAL checkpoint(TRUNCATE) 失败: %v`，未完全截断日志 `[storage] WAL checkpoint(TRUNCATE) 未完全截断 (busy=%d, log=%d, checkpointed=%d)`；循环错误日志 `[storage] SQLite WAL 后台截断告警: %v` | WAL 超阈值后文件截断、应用数据仍可读；10 分钟周期/120s 首次全量/超时边界；失败/忙时告警文案；低阈值单测 |
| 空洞回收（INCREMENTAL） | 462 无 | main 无 | `MaintainWithOptions` 0xa508e0 每 24 小时（`0x4e94914f0000`）全量维护一次，180s 超时（func1 `context.WithTimeout` `0x29e8d60800`）：读 `page_count/freelist_count/page_size/auto_vacuum`；当 `auto_vacuum==2` 且空闲页字节 **>= 8 MiB**（`0x800000`）执行 `PRAGMA incremental_vacuum(2000);`（`0x7d0`），随后 `wal_checkpoint(TRUNCATE)` | 删数据制造 >8 MiB freelist，等待维护后 `freelist_count` 下降、文件/WAL 缩小；24h 周期/180s 超时与日志 |
| 存量 NONE → INCREMENTAL（磁盘保护 VACUUM） | 462 无 | main 无 | 同函数：`auto_vacuum==0`、`page_count>0`、freelist 字节 **>=32 MiB**（`0x2000000`）且 `freelist_count/page_count>=0.3` 时才做一次性迁移：所需空间=`max(文件大小, page_count*page_size)*1.2 + 32 MiB`；分别检查数据库分区和有效临时目录（`SQLITE_TMPDIR`→`TMPDIR`→`/var/tmp`→`/usr/tmp`→`/tmp`，0xa503a0）可用字节；不足则跳过并打日志 `[storage] 跳过 SQLite VACUUM 空洞回收：数据库分区可用空间不足（需要 %d MB，当前可用 %d MB）` / `…临时目录 %s 可用空间不足…`；够则 `temp_store=FILE; auto_vacuum=INCREMENTAL; VACUUM;` 后恢复 `temp_store=MEMORY`（VACUUM 失败回退 `auto_vacuum=NONE`），成功日志 `[storage] 已完成存量 SQLite 空洞回收并切换为 INCREMENTAL 模式（回收前空闲 %d MB）` | 单测注入可用空间：两个不足分支日志、成功迁移、失败回滚；`.6` 真机用临时库/临时数据触发小阈值验证并恢复 |
| 后台维护循环错误 | 462 无 | main 无 | 10 分钟 WAL 分支失败 `[storage] SQLite WAL 后台截断告警: %v`；24 小时全量分支失败 `[storage] SQLite 后台维护告警: %v`；ctx 取消退出，不阻塞进程关闭 | 单测循环停止与错误日志；`.6` 启动日志无异常、重启干净 |
| 流量折叠阈值/键 | `panel/server/index.mjs:177`：`collapseAfterDays=30`、`collapseKeepHosts=300`、`Zu="~other"`；462 只做整日访问目标折叠 | `internal/traffic/store.go:16-25`：`CollapseAfterDays=30`、`OtherLabel="其他"`（前端 `panel/src/helper/trafficName.ts:23` 已固定识别 `~other`）；`Maintain` 同步一次折叠全部 30 天前整日桶，小时行 7 天后直接删 | 526 `usage` 返回 `collapseAfterDays=7`、`collapseKeepHosts=300`；`findUncollapsedBuckets` 0xdf85a0：小时桶 `day >= now-7d AND day < today AND instr(day,'@')>0 AND kind='host' AND key != '~other'` 按天 `COUNT(*)>100`（`.5` 真机 2026-12-25@09 折叠后为 101 行=100+`~other`）；整日桶 `day < now-7d AND instr(day,'@')=0 AND kind='host' AND key != '~other'` 按天 `COUNT(*)>300`；`CollapseDay` 0xdf5e40 小时桶保留前 100、整日桶保留前 300，其余合并进 `~other`（排序按流量降序） | `.6/.5` 写入 >100 小时 host 桶与 >300 整日 host 桶：7 天内小时桶、>7 天整日桶被折叠；`usage.collapseAfterDays=7`；折叠后访问目标键为 `~other`，小时保留 100+1、整日保留 300+1，合计流量不变；旧 main `其他` 迁移 |
| 流量折叠节奏与剪枝 | 462 每次维护同步全量处理，无小时折叠 | main `Collector.maintainOnce` 每天首次记数时同步 `Maintain`，一次性删/合并 | 526 `flushLoop` 0xdeda20：等待初始阶段后建 60s ticker（`0xdf8475800`），每次 tick 先 `Flush` 再 `pruneIfDue` 0xdf8e60（每天一次、保留 3 天/首次 60 天批量删除并填充队列）再 `collapseOne` 0xdf7a40：最多循环 6 个候选桶，每次取队首；键含 `@` 传 100、整日传 300；**小时桶成功后继续下一个候选，整日桶成功后结束本轮**；失败 `attempts[day]++` 并打 `[traffic] 折叠历史域名桶失败(%s, attempt=%d):%v`，attempt<=3 放回队尾重试，attempt>3 丢弃并清计数；整日桶失败即结束本轮，小时桶失败继续 | 单测队列节拍/失败重试/日志；`.5/.6` 真机准备多个超限桶（小时+整日），观察首轮消费“若干小时桶+至多一个整日桶”、整日桶每轮至多一个、最终全部折叠；重启不丢数据 |
| 前端 / 三语 / API 字段 | 462 `/traffic/usage` 已下发 `collapseAfterDays/hourKeepDays` | main `query.go:118-120` 已下发同样字段但值 30；前端已有 `~other` 映射；无新增文案 | 526 不改前端字段名、不新增三语键；仅数值/键与上游一致 | `verify-i18n.py` 键数不变；`panel/dist` 与 `src` 不加改；`.5/.6` `/traffic/usage`、`.6` 折叠后前端实际显示“其他（较早的数据已合并）” |

## 实现落点（预检阶段记录）

- `backend/internal/store/sqlite.go`：DSN 补齐 526 PRAGMA 组；`ensureSchema` 前按 526 初始化/小库迁移 `auto_vacuum`；新增 `MaintenanceOptions/MaintenanceResult`、`(*MaintenanceDB)` 或包级 `Maintain(ctx, dir, opts)`、`checkpointWALTruncate`、`defaultAvailableDiskBytes`、`effectiveSQLiteTempDir`、`RunMaintenanceLoop`。
- `backend/cmd/openbox-backend/main.go`：把维护循环挂到后台收尾链（ctx 取消即退出），WAL 周期、全量周期与起始延迟按 526 的 120s/10min/24h 对齐，不改前端与 HTTP 路由。
- `backend/internal/traffic/store.go` / `collector.go`：`OtherLabel` 改为 `~other` 并兼容旧 `其他`；`CollapseAfterDays=7`；新增 `UncollapsedBuckets`、`CollapseBucket`、增量 `PruneIfDue` 语义与 Collector 队列；Collector 使用独立 60s flush ticker，`collapseOne` 每轮最多 6 个候选、小时桶成功继续/整日桶成功停止、失败按 526 重排队与第 4 次丢弃；`Maintain` 保留同步全量语义供显式调用/测试。
- 不改内核、前端、三语、README；不触碰 A~H 例外。

## 验证计划（实现后逐格回填，未执行不写通过）

1. 本地：覆盖 PRAGMA 值/新库 auto_vacuum、WAL>阈值截断、incremental_vacuum、VACUUM 磁盘不足两分支/成功/失败回滚、循环日志与停止；traffic 7 天阈值、`~other` 兼容、队列逐桶与重试；`go test`、`go vet`、Linux amd64/arm64 构建、`verify-i18n.py`。
2. `.6` 临时部署：用临时数据/临时库触发 WAL 截断、freelist 回收/迁移与流量桶折叠，逐条记录命令和输出；对照 `.5`（保留原 binary 基线）的 `usage`、WAL、`~other`、折叠节奏；测后 .5/.6 均从备份恢复`/opt/open-box` 数据与 binary，校验 sha256/health。
3. 更新 `STATUS.md`、`UPSTREAM-DIFF.md`、保存 `E:/Projects/0311-align-521-sqlite-wal-vacuum-traffic-fold.patch`、提交推送并查 CI。


## 实现与验证结果（2026-12-27）

### 本地实现与验证

- 实现文件：`backend/internal/store/sqlite.go`（`sqliteDSN` 补齐 526 PRAGMA、`prepareAutoVacuum` 新库/1~4 页库初始化、`sdb` 复用 `openDB`）；新增 `backend/internal/store/maintenance.go`、`diskfree_unix.go`、`diskfree_windows.go`（`Maintain`、`maintainOnDB`、`checkpointWALTruncate`、`migrateToIncrementalWith`、`RunMaintenanceLoop`）；`backend/cmd/openbox-backend/main.go` 在 `background` 收尾链启动 `store.RunMaintenanceLoop(ctx, cfg.DataDir, log)`，先等原有后台任务再等维护循环退出。
- 流量实现：`backend/internal/traffic/store.go`（`CollapseAfterDays=7`、`HourlyCollapseKeepHosts=100`、`OtherLabel="~other"`、旧「其他」迁移、`UncollapsedBuckets`、`CollapseBucket`、`PruneBatch`）；`backend/internal/traffic/collector.go`（`Run` 用独立 60s `flushTick`，每次 `Flush → pruneIfDue → collapseOne`；`collapseOne` 按 526 最多 6 个候选，小时桶(`@`)成功/失败后继续、整日桶成功/失败后结束本轮；失败 `attempts[day]++`，`attempt<=3` 放回队尾，`attempt>3` 丢弃并清计数，`OnError` 输出 `[traffic] 折叠历史域名桶失败(%s, attempt=%d):%v`；`Run` 启动先 `pruneIfDue`）。
- 单测：新增 `backend/internal/store/maintenance_test.go`（PRAGMA/新库 auto_vacuum、WAL 截断与数据保留、INCREMENTAL 回收、VACUUM 磁盘不足两分支/成功/失败回滚、循环错误日志与 ctx 停止）、`backend/internal/traffic/fold_test.go`（7 天/100/300 边界、`~other` 旧键迁移、小时桶成功后续做整日桶、整日桶成功停止下一轮、失败重试到第 4 次丢弃、有界剪枝）；更新 `maintain_test.go`、`api/traffic/traffic_test.go` 的 7 天断言。
- 未改前端源码、`panel/dist`、三语文案、内核、HTTP 路由；未触碰 A~H 例外。临时真机工具源码放在 `E:/Claude/ob521sql-tools/{obtest-sqlite,obtest-maint}`，不在提交内。
- 本地验证：
  - `gofmt -l` 本次改动文件无输出；`git diff --check` 通过。
  - `go vet ./...` 通过。
  - `go test -count=1 ./internal/store ./internal/traffic ./internal/api/traffic` 通过（`store 21.187s`、`traffic 11.980s`、`api/traffic 0.822s`）。
  - 全量 `go test ./...` 其余全部 `ok`；仅既有 Windows 环境用例失败：`internal/mihomo` 10 个既有失败（`TestWriteProviderIdempotent` 等）与 `internal/nsprobe TestRunFailures/端口没人听:对方拒绝连接`（此前各任务已记录，与本次无关）。
  - 交叉构建：amd64 `sha256 ec975a37b7e28de87d7fff0219f0478ba255228ab617a78031e44b62ba22d520`；arm64 `sha256 6fabf5e010d77e4d30d5a96166e1ddb23d41712943491deb952d21704ba2012e`（`E:/Claude/ob521sql-build/`）。
  - `python panel/scripts/verify-i18n.py`：`en/zh-tw/zh` 均 2793 键，通过；前端无 diff。

### 真机逐项对照（.6 临时 vs .5 v0.1.526）

证据目录 `E:/Claude/ob521sql-results/`；基线 `baseline.txt`；运行中间构建：
- `39caf4e95f913c44bba0c846c574de632b7e69fa45d656896fd992404ac037dc`：用于 PRAGMA/新库/后台-10min-WAL/空洞回收/首次 120s 全量；60s 节拍改用最终构建 `ec975a37…`。
- `.5` 始终运行原版 `b570b1f4…c43aab`；`.6` 最终恢复原基线 `ee0d25ff…7913`。

| 预检格子 | .6 main 临时实测（命令摘要 / 输出） | .5 v0.1.526 实测 | 结论 |
|---|---|---|---|
| SQLite 打开参数 | 最终构建设备上 `connpragmas`（同一 `sqliteDSN` 字符串）：`{"auto_vacuum":0,"busy_timeout":60000,"cache_size":-8000,"journal_mode":"wal","synchronous":1,"temp_store":2,"wal_autocheckpoint":1000}`；旧基线库 `auto_vacuum=0` 保持不变。 | SQLite 连接级 PRAGMA 无法从外部读取，按 526 `dsnForPath` 反汇编对照（同一组 `_pragma`）；设备 `.5` 持久项实测 `journal_mode=wal,page_size=4096,auto_vacuum=0`。 | 通过（.6 真机连接级；.5 反汇编+持久项实测） |
| 新库 auto_vacuum | 用设备上最终二进制创建空数据目录两次：`openbox-panel api-key disable-all -data-dir /tmp/ob521fresh` → 两次 `pragmas` 都返回 `{"auto_vacuum":2,"freelist_count":0,"journal_mode":"wal","page_count":16,"page_size":4096}`。 | `.5` 旧库初始 `auto_vacuum=0`；写入 40MB blob 删除制造 freelist 后，后台维护日志 `已完成存量 SQLite 空洞回收并切换为 INCREMENTAL 模式（回收前空闲 34 MB）`，随后 `auto_vacuum=2`。 | 通过 |
| 后台 WAL 截断 | 最终构建 `39caf4…`（维护代码与最终一致）启动 11:48:04；11:50:52 以辅助连接写入 6MB 并保持 WAL=`6,357,192` 字节；11:57:00 WAL=`6,703,272`；**12:00:05（启动+约 10min）WAL=`0`**，期间辅助进程日志仍为 `holding`；`health=200`，`stats 2026-12-25/26` 数据可读不变。此前首轮完整维护日志在服务启动后 120.2s（.6 11:29:02→11:31:03；.5 11:23:45→11:25:45）出现。 | `.5` 同样 `11:23:45→11:25:45` 打印存量回收日志；对照 `.5` 基线与 .6 基线 WAL 不被本循环提前截断（`.5` WAL 保留约 4MB）。 | 通过 |
| 空洞回收（INCREMENTAL） | 设备上 `obtest-maint` 用生产 `store.Maintain` 跑临时库：删 12MB blob 后 `before={page_count:3095,freelist_count:3076,auto_vacuum:2}` → `after={page_count:1093,freelist_count:1076,auto_vacuum:2}`，`result={WALTruncated:true,IncrementalVacuumed:true,Vacuumed:false}`、`file_size=4,476,928`；WAL/文件缩小。 | `.5` 的 24h 分支常量由反汇编确认（`0x4e94914f0000`、180s 超时 `0x29e8d60800`）；`.5` 存量迁移日志同上。 | 通过（动作真机；24h 周期未真机等待，见下方注） |
| 存量 NONE → INCREMENTAL（磁盘保护 VACUUM） | `34MB+` 空闲页（`freelist_count=10254, page_size=4096, ratio>0.3`）时 120s 首次全量真实触发：日志 `[storage] 已完成存量 SQLite 空洞回收并切换为 INCREMENTAL 模式（回收前空闲 34 MB）`（run2 .6 11:31:03）；完成后 `auto_vacuum=2,freelist_count=0,page_count=1750`，文件 `7,168,000` 字节。 | `.5` 同样日志 `11:25:45`（启动后 120s），迁移后 `auto_vacuum=2,freelist_count=14,page_count=2431`；两机均 `health=200`。 | 通过（成功路径真机；磁盘不足两分支/回滚为单测注入，未在真机耗尽分区） |
| 后台维护循环错误 | 单测 `TestRunMaintenanceLoopLogsErrorsAndStops` 验证 10min/24h 分支错误日志（短周期注入）与 ctx 取消退出；最终构建启动/重启日志无 `[storage] SQLite ...告警` 或 `WAL checkpoint(TRUNCATE) 失败`；`/etc/init.d/openbox-panel stop/start` 均正常。 | `.5` 启动/停止无异常。 | 通过（错误分支单测；未做破坏性故障注入） |
| 流量折叠阈值/键 | `.5` 与 `.6` 写 `2026-12-25@09`（305 host）+ `2026-12-15`（322 host）：`.5` t+66s `2026-12-25@09:{hosts:101,other_up:21259,sum_up:46809}`、`2026-12-15:{hosts:301,other_up:253,sum_up:287569}`；`.6` 最终 12-24@07/12-11 折叠后 `hosts=101/301,other_up=21115/15,sum_up` 不变（46665/46665）。`usage` 真机返回 `.5/.6` 均 `collapseAfterDays:7,collapseKeepHosts:300,hourKeepDays:7`（`.6` 临时 build、`.5` 原版，见 11:31 真机记录）。旧 `其他`→`~other` 迁移与 7 天/100/300 边界由单测覆盖（真机库无旧键未触发）。 | 同左：`.5` 折叠后 101/301 行、合计流量不变，`~other` 写入。 | 通过 |
| 流量折叠节奏与剪枝 | 旧 `.6` 实现首轮只折小时桶（run2 t+66：`12-25@09=101`、`12-15=326` 未折）→ 据 526 `collapseOne` 反汇编修正：小时桶成功后继续、整日桶成功后停止。最终构建 run6（`12-24@07` + `12-11`，T0=12:02:55.95）：**t+55s 两桶均 305**；**t+72s 两桶已折叠（101 / 301，`other_up=21115/15`）**。多桶验证 run4（2 小时+2 整日，39caf 构建）：t+87s `12-24@08=101,12-23@07=101,12-12=301,12-13=308(未折)`；t+165s `12-13=301` 全部完成，符合“每轮至多消费到 1 个整日桶”。单测覆盖 6 候选/失败 attempts 1..4/队列清空/有界剪枝；真机未制造失败桶（日志格式单测验证）。 | `.5` run2 t+66（启动后约 71s）`12-25@09=101` 且 `12-15=301` 同一轮完成；前次 3 桶对照首轮小时+1 整日、次轮剩余整日。 | 通过 |
| 前端 / 三语 / API 字段 | `verify-i18n.py` 2793/2793/2793 通过；`git diff` 无 `panel/src`/`panel/dist`/三语；`.5` 与 `.6` 的 `panel/dist/assets/*.js` 均包含 `~other`→`trafficOtherMerged` 映射；`.5/.6` 真机 `usage` 均下发 `collapseAfterDays:7,hourKeepDays:7`（.6 临时 build 实测记录）。前端未重拍浏览器截图（本项无前端改动，仅复用既有映射）。 | `.5` dist 含 `trafficName-*.js` 的 `~other` 映射与 `较早的数据已合并` 文案；`usage` 字段同上。 | 通过（API/静态；浏览器截图未重复执行） |

**注 / 边界（不冒充真机）**：
- 24 小时全量维护周期与 180s 超时：真机只等到 120s 首次全量；24h tick 周期由 526 反汇编常量 + 短周期单测验证，**未在真机等待 24 小时**。
- 磁盘不足两分支（数据库分区/临时目录）及 VACUUM 失败回退：仅单测注入；真机只验证了成功迁移路径。
- 队列失败重试/丢弃日志、旧 `其他` 迁移：仅单测；真机未构造坏库/旧键。
- 本项无前端改动；`panel/dist` 与三语未改，浏览器实际渲染未重新截图，沿用 `.5/.6` dist 内既有 `~other` 映射的静态对照。
- 526 `flushLoop` 先 `diag.WaitInitialPhase(7s,60s)` 再建 ticker；自研后端没有 `diag.WaitInitialPhase` 子系统，`.6` 在 `Run` 启动后立即以 60s ticker 执行首轮（实测 t+55s 未折、t+72s 已折），首轮比 `.5` 约早 0–7s，节拍与每轮消费规则一致。
- `.6` 真机恢复：`baseline-521sql-6c.tar.gz` 还原后 `sha256 ee0d25ff…7913`、`/api/health 200`、`openbox.sqlite` 1,675,264 字节；`.5` `b570b1f4…c43aab`、`health 200`；两机 `/tmp` 测试辅助文件与备份 tar 已清除，未改主路由/未动 `.7`/未触碰 A~H。
