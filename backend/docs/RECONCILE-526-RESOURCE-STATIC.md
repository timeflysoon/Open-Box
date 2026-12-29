# 526 启停内核 / 检查更新资源占用静态预检(openbox-core 调用合并、自适应 GC、更新检查串行化)

日期:2026-12-29
范围:main 分支(HEAD 8a4193e2)对上游 v0.1.526:启停 sing-box 内核时的 CPU/资源占用、检查更新时的资源占用。
证据来源:526 面板二进制(`E:/tmp/up526-panel-bin`)反汇编;462 明文 `E:/Projects/ref-v0.1.462`;main 源码静态清点;`.6`(v1.1.574)此前 inotify 实测一次启动 openbox-core 被拉起 17 次。
真机核验:按维护者要求(「核验我已经替你做 了,你就对齐代码就行了」)本轮不再自行跑真机,只做代码对齐 + 本地单测。

## 1. 预检表(462 / main / 526)

| 项 | 462(明文参考) | main(v1.1.574,改动前) | 526(反汇编确认) | 处理 |
|---|---|---|---|---|
| 配置核心进程模型 | 无 openbox-core(纯 Node 进程内) | 独立 Go 程序 `openbox-core`,无状态 stdin/stdout,每次调用起一个子进程;每个 `core.New` 各自一份并发名额(2) | 单二进制 `openbox-panel`,配置/指纹/计划全是进程内函数(包里没有 `openbox-core`) | 分进程架构本轮不动(进程内改造面太大);先合并重复调用 |
| 一次启动的 core 调用 | 0 个进程 | 实测 17 次 inotify(分组约 1.9s×5、3.3s×3、5.0s×3、8.6s×4、9.7s×2)。静态可数:`deploySvc.Deploy` 的 routingHashNow 与 `singbox.Deployer` 的 `d.snapshot` 各调一次 `routingFingerprint`(同参);`dnsSync` 在 BeforeRestart 与 AfterKernelStart 各算一次 `dnsSync.Plan`,每次 `normalizeRouting`+`builtinTags`+`forwardPlan` 3 次(同参);`Expand` 每次对每份规则集起 `sing-box rule-set decompile`;状态轮询(5s 缓存过期后)每次 `pendingRestart` 判断都调 `routingFingerprint` | 全部进程内函数调用,无进程开销;`regenerateIfPlanChanged` 只在计划变化时重算 | ① 全进程共享一个 `*core.Client`(并发名额全进程 2 个)并开 `core.WithMemo()`:纯方法(routingFingerprint / normalizeRouting / builtinTags / forwardPlan / classes)同参数命中缓存,同参数并发只起一个进程;② DNS 计划展开结果按「计划+规则集文件状态」记一份,BeforeRestart 与 AfterKernelStart 复用 |
| 自适应 GC / 内存上限 | 无(462 是 Node) | 没有任何 `SetMemoryLimit` / `SetGCPercent` 调用,但 `openwrt/initd/openbox-panel` 注释写着「启动时会自动按 /proc/meminfo 设定自适应 GOMEMLIMIT 与 GOGC」 | `main.applyAdaptiveMemoryLimit`(10ded20),由 `main.runServe`(10df223)与 `main.runDeploy`(10ddd2a)入口调用:先看 `GOMEMLIMIT` 环境变量,非空直接返回;否则 `readEffectiveMemTotalKB` 读 `/proc/meminfo` MemTotal,再依次与 `/sys/fs/cgroup/memory.max`、`/sys/fs/cgroup/memory/memory.limit_in_bytes`、`/sys/fs/cgroup/memory.limit_in_bytes` 取小(值为 `max` 或 ≥2^50 视为不限,字节 >>10 换 KiB);按表 `debug.SetMemoryLimit`(MiB<<20),`GOGC` 环境变量为空时 `debug.SetGCPercent` | 照搬同一张表、同一个读法、同一个环境变量豁免;serve 与 deploy 入口都调 |
| 内存→(GOMEMLIMIT, GOGC) 表 | — | — | `<384MiB:(48MiB,65)`、`<768MiB:(72MiB,75)`、`<1152MiB:(104MiB,75)`、`<1536MiB:(176MiB,100)`、`否则(224MiB,100)`;总量读不到(≤0)时什么都不设 | 同上;单测逐档卡边界 |
| 检查更新取版本号 | `server/system/updater.mjs fetchLatestTag`:`UPDATE_MIRRORS=['',ghfast.top,gh-proxy.com,gh.llkk.cc]`,**按顺序**对每个来源 `HEAD <源><github>/<repo>/releases/latest`(redirect manual、8s),从 `Location` 正则取 tag;全失败才报错;不并发、不重试 | `latestLive`:`auto` 时直连 `attempts=2`(每次 GET releases/latest,不成就再走 GitHub API、再 releases.atom),直连失败后 `raceLatest` **并发**向 3 个镜像同时发请求,每个镜像 `attempts=2` 且各自再带 API→atom 兜底 | `UpdatesAndMaintenance.fetchLatestTagFor` 里没有任何 `newproc`/goroutine:逐个来源先 `fetchLatestTagFromSource`(e0ab20,`HEAD <源>https://github.com/liandu2024/Open-Box/releases/latest`、User-Agent `Open-Box`、redirect manual,读 `Location`,失败报 `HTTP %d`),拿不到再 `fetchText(<源>/releases.atom, 512KiB)` 正则 + `sort.Slice` + `CompareVersions` 取最大;错误文案「所有来源均不可用」「没能取到路由器最新版本号:%s」 | `latestLive` 改为逐源顺序尝试;每源只 HEAD 一次、不重试;HEAD 有应答但无跳转才看同源 `releases.atom`(526 同款兜底),去掉并发与 API 兜底请求 |

## 2. 改动清单

- `backend/internal/core/client.go` + 新 `memo.go` / `memo_test.go`
  - 新 `WithMemo()`:`Call` 对纯方法表(`routingFingerprint`、`normalizeRouting`、`builtinTags`、`forwardPlan`、`classes`)且无 `CallOption` 的调用,按「完整请求 JSON 的 sha256」查结果缓存;失败不缓存;同参数并发调用单飞(只起一个进程);缓存有条数/总字节上限(32 条 / 8 MiB / 单条 1 MiB)。
  - 并发名额挪到 `serialized`,起进程部分仍是 `runRaw`;行为对未开 WithMemo 的调用方不变。
- `backend/cmd/openbox-backend/main.go`
  - 全进程只建一个 `core.New(cfg.Core, core.WithMemo())`:profile / nodegroups 适配器、singbox 生成器的 `genCore`、`mihomoCall`、policyentries 适配器、部署路由指纹、翻面闸 `routingHashNow` 全部共用(并发名额也随之为全进程 2 个)。
- `backend/cmd/openbox-backend/memlimit.go` / `memlimit_test.go`(新)
  - `applyAdaptiveMemoryLimit`:照搬 526 的 `applyAdaptiveMemoryLimit` + `readEffectiveMemTotalKB` + `readProcMemTotalKB`;`run()` 的 serve 入口与 `runDeploy` 入口调用。
- `backend/cmd/openbox-backend/expandmemo.go` / `expandmemo_test.go`(新)
  - `expandMemo`:包住 `dnsplan.Expander`,`Expand` 结果按「计划 JSON + 每份待展开规则集文件 size/mtime」缓存一份;降级成 all 的结果不缓存。`dnsSync.Plan` 闭包改用它。
- `backend/internal/update/check.go` + `live_test.go`
  - `liveSources` 去掉 `attempts`;`fetchLiveText` 不再对 5xx/429 重试;`latestFromSource` 改为 `HEAD releases/latest`(redirect manual,8s)读 `Location`,无跳转才取同源 `releases.atom`(512 KiB,排序取最大);删 `raceLatest`;`latestLive` 按来源顺序逐个尝试。删 `sync` 导入。

## 3. 本地验证

- `gofmt -l internal/core internal/update cmd/openbox-backend` 无输出;`go vet ./internal/core ./internal/update ./cmd/openbox-backend` 通过。
- 新增单测:`internal/core/memo_test.go`(同参只起一次、参数变重算、非纯方法不缓存、带 CallOption 不缓存不污染、失败不缓存、并发单飞、不同方法不共用、缓存原样返回 JSON);`cmd/openbox-backend/memlimit_test.go`(526 表逐档边界、GOMEMLIMIT 已设整套不动、只设 GOGC 时仍设上限、读不到内存不动、cgroup v1/v2 取小、max/大数忽略、1<<50 边界);`cmd/openbox-backend/expandmemo_test.go`(同计划复用不再 decompile、计划变重算、规则集文件变重算、降级不缓存);`internal/update/live_test.go`(HEAD 302、直连 502 后顺序换镜像、atom 排序兜底、本机代理、5xx 只问一次、来源逐个尝试且同一时刻最多一个请求在飞)。
- `go test ./internal/core ./internal/update ./cmd/openbox-backend` 通过(见提交前实测)。

## 4. 追加(2026-12-29):进程内 core 与检查更新过滤/镜像顺序

- 进程内 core(对齐 526 单进程):
  - `core/engine/engine.go`(新):进程内调用入口 `Invoke([]byte) []byte` / `Serve(in,out)` / `Methods()`,与 `cmd/openbox-core` 共用同一份注册表(二进制入口只调 `engine.Serve`);调用串行化(核心按一次一请求写,没有并发同步);`core/scripts/build.sh` 的 buildID 源码集加入 `engine/`;新 `core/engine/engine_test.go`。
  - `backend/go.mod`:require `github.com/timeflysoon/Open-Box/core v0.0.0` + `replace => ../core`(core 纯标准库、无第三方依赖;backend CI / release 都是整仓 checkout,`working-directory: backend` 下可解析)。
  - `backend/internal/core`:新增 `WithInProcess(in func([]byte) []byte)`(请求 JSON 直接交给进程内核心,不再 exec);`main.go` 的 core 客户端改为 `core.New(cfg.Core, core.WithMemo(), core.WithInProcess(coreengine.Invoke))`;`checkCore` 与升级恢复的 `CoreHello` 改成进程内 hello;启动不再依赖 bin/openbox-core 存在。新 `internal/core/inprocess_test.go`。
  - `cmd/openbox-backend/main_test.go`:TestAppWiring 里「没有 core → 备份导出 500 / 导入 503」改成进程内 core 下导出 200 + 原样导入 200。
  - 效果:一次启动/检查更新/状态轮询的 openbox-core 子进程数为 0(526 同款);`openbox-core` 二进制仍随包发布(升级自检 `internal/update/smoke.go` 用),打包脚本与产物清单未动。
- 检查更新对齐(能对齐的两点):
  - `internal/update/check.go`:加 `isRouterRelease`:取 `<repo>/releases/download/<tag>/update.sh.sha256`(上限 1 KiB),响应 2xx 且第一段是 64 位小写十六进制才算「包含升级脚本的路由器正式版」(526 的 `isRouterRelease` 反汇编 e0b120:同样取该资产、限制 0x400 字节、再套一条正则);HEAD 指到的 tag 不合格时回退同源 `releases.atom`,atom 候选按版本从高到低逐个校验;全不合格报「没有找到包含升级脚本的路由器正式版」(526 同文案),外层仍是「没能取到路由器最新版本号:%s」。
  - `builtinUpdateMirrors` 顺序改为 ghfast.top → gh-proxy.com → gh.llkk.cc(462 的 UPDATE_MIRRORS 与上游 526 scripts/update.sh 的 BUILTIN_MIRRORS 一致)。
  - 未改:`DefaultRepo` 仍是 timeflysoon/Open-Box(main 的发布渠道;sync-upstream 会把地址换回自己的仓库并禁止 liandu2024 残留)。
- 不适用:nut-bridge 的 `OPENBOX_NUT_BRIDGE_GOMEMLIMIT/GOGC`(main 没有 nut-bridge 组件)。
- 本地验证:`cd core && go vet ./... && go test ./...`(含 engine 新测)通过;`gofmt -l internal/core internal/update cmd/openbox-backend` 无输出,`go vet ./internal/core ./internal/update ./cmd/openbox-backend` 通过;`go test ./internal/core ./internal/update ./cmd/openbox-backend -count=1` 通过;`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/openbox-backend` 通过(replace 跨模块交叉编译 OK);`sh -n core/scripts/build.sh`。
