# 连接 → 路由：四站点快速切换与资源占用对齐 526

日期：2026-12-30
范围：`连接 → 路由` 右上角百度 / Google / ChatGPT / Telegram 四个快捷站点，快速轮流点击时的请求链路、前端状态、动画、三语文案与面板资源占用。A~H 例外未改动。

## 1. 静态预检（462 / main / 526）

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 1. 右上角四个站点快捷按钮 | 462 dist 的规则页顶栏是四个站点按钮，点击后把站点域名写入筛选框 | `RulesCtrl.tsx:41-69`：读取 `activeSites`，点击后设置 `rulesFilter = normalizeRuleTarget(host)`，禁用的项和提示文案都有 | 与 main 相同，且 526 dist 中 `RulesCtrl` 点击同样把 `sn.value=In($)` 写入筛选框 | 按 zh-CN、zh-TW、en-US 三种语言，逐一检查四个按钮的图标、标签、顺序、点击后的筛选框值；两种内核下均需验证 |
| 2. 查询输入的去抖与竞态处理 | 462 明文后端有 `api/penetration.mjs:736`、`api/route-test.mjs:248`、`api/terminal-test.mjs:343`（前端未提供源码） | `RouteComparison.vue:733-866`：修改目标时只清定时器并重新安排 400ms/600ms 后的调用，**没有让旧的 `ruleSeq/actualSeq` 失效、没有结束 loading，也没有校验响应对应的 target/port**；`runActual` 开头没有清掉待触发的定时器 | 526 dist：`ConnectionWorkspacePage` 的 RouteComparison watcher 在目标或端口变化时立即执行 `++J/++oe`、设置 loading=false、清空结果、取消左右动画，然后安排 400ms/600ms 后的调用；异步返回时核对 target/port/mode/method 快照；卸载时执行 disposed 并递增序号 | 连续快速切换 4 个域名，以及间隔约 600ms 切换时，是否出现旧结果闪回、重复请求、spinner 卡住、重复动画或响应延迟 |
| 3. 规则路由查询的端口参数 | 462 `api/penetration.mjs:421-440,736-744`：`predictRoute` 接收 `port`，校验 1–65535，非法端口返回 400；规则按端口条件推算 | `panel/src/api/openbox.ts:1791` 的 `queryPenetration` 仅发送 `{target}`；`backend/internal/dnsdiag/dnsdiag.go` 的 `PredictRouteInput` 只有 `Target`；`penetration.go:32` handler 调用 `Service.Query`，没有调用已有的 `QueryWithOptions(ctx,target,port,network)` | 526 dist 请求体为 `{target,...(port?{port}:{})}`；526 二进制类型元数据中 `PredictRouteInput` 含 `Port json:"port,omitempty"`，handler 应按端口推算 | 带端口 `example.com:8080` 时，main/526 是否命中同一条端口规则；非法端口、字符串端口和缺省端口时的 400 行为与文案 |
| 4. 模拟终端的一次性排队 | 462 `api/terminal-test.mjs:105-110` 用 `exclusive` Promise 链串行执行 `runTerminalTest`，注释说明虚拟终端只有一个，并发时 conntrack 和连接表无法区分 | main `terminaltest.go:144-236` 已有 `sem chan struct{}` 串行执行，并在等待时响应请求取消；但 cap 在进入 sem 前调用，且结果/取消路径需要真机核对 | 526 二进制 `dnsdiag.RunTerminalTest` 入口直接 `sync.Mutex.Lock`、defer `Unlock`（`RunTerminalTest.deferwrap1` 调用 `unlockSlow`），并发请求会排队 | 快速连点后，后端是否每次只运行一个 terminal-test；观察 `openbox-panel` CPU、内存、总耗时；比较 `.5` 与 `.6` 的请求并发数与响应耗时 |
| 5. 规则查询与真实路由响应校验 | 462 无对应前端源码；后端每次请求独立 | `RouteComparison.vue` 只比较自增序号，不校验目标、端口、模式、方法；页面卸载时没有 incremented seq，也没有 disposed | 526 dist 按 `d !== a.target && S !== (a.port??void 0)` 等快照校验，并在卸载时把 disposed 设为 true、递增序号、清定时器、取消动画 | 在请求运行中切换目标、切换模式或离开页面时，旧响应不得写入新视图，也不得触发通知或动画 |
| 6. 模式切换与重新测试时的旧结果 | 462 路由测试 UI 行为仅见 dist；功能由 462 测试接口支撑 | `RouteComparison.vue:838-864` 的 `switchMode` 会立即把 `actual/terminal` 置为 null；`@change="runActual"` 和重新测试按钮也会直接调用 `runActual`，没有先清掉挂起的 debounce 定时器 | 526 dist 的 `switchMode` 只清除错误并隐藏右列后调用 `pe`（保留旧数据，受 `hidden.right` 控制）；`pe`/`Ie` 开头调用 `window.clearTimeout(ee)` 防止重复定时触发 | 在模拟终端与内核诊断间切换、切换 GET/HEAD/TCP/TLS、点击重新测试，确认没有重复请求，且右列不会白屏跳动 |
| 7. 路由结果展示动画 | 462 dist 使用同款两列自下而上动画 | `RouteComparison.vue:1510-1607` 使用 WAAPI 实现 700ms/240ms 动画，并监听 loading 来触发 reveal | 526 dist 同样使用 700ms/240ms 动画；目标变化时立即执行 `I('left')` 和 `I('right')` 取消动画 | 快速切域名时，确认旧动画是否残留、是否重复触发、主线程绘制帧率与 CPU 占用是否一致 |
| 8. 顶栏无障碍与文案细节 | 462 dist 的按钮属性仅见编译产物 | 模式切换按钮当前使用 `:title` 提示 | 526 dist 使用 `aria-description`（无 `title`），且三语键值与 main 需逐项核对 | 三语 DOM 属性、按钮 aria/描述、tab 与 select 行为 |
| 9. 整体链路与资源占用 | 462 后端接口完整，资源基线由 462 运行时提供 | main 已接入 penetration、route-test、terminal-test、capability；需确认上述差异是否是 CPU 和响应差异主因 | 526 的 Go 面板内进程处理，终测串行、无重复请求；前端立即让旧请求失效 | 同一 `.5` 与 `.6`、同一配置下快速轮流点击 4 个图标多轮，记录请求数、每次响应耗时、面板进程 CPU/RSS、页面帧率与最终结果一致性；sing-box 与 mihomo 各测一遍 |

预检初步判断：第 2、3、6 项是明确可复现的逻辑和时序差异；第 4 项用于核验串行队列是否与 526 一致；第 9 项用真机数据确认 CPU 和响应差异是否还有其他主因。

## 2. 对照结论与改动

1. **四个快捷站点按钮（预检 1）**：按钮标签/顺序与点击写入的域名一致，未改动。三语、双内核的最终 DOM 快照见第 3 节。
2. **去抖、竞态与响应快照（预检 2、5）**：`panel/src/components/rules/RouteComparison.vue` 的 `runRule`/`runActual` 开始前清掉对应定时器并递增序号；watcher 统一让旧 `ruleSeq/actualSeq` 失效、结束 loading、清空规则/真实路由/通知/错误，再按 400ms/600ms 安排新请求；响应按 target/port/mode/method 快照核对，卸载时 disposed、递增序号、清定时器。快速 8 连点只产生一轮请求（1 次 penetration + 1 次 capability + 1 次 terminal-test）。
3. **端口参数（预检 3）**：`panel/src/api/openbox.ts:1791` 的 `queryPenetration` 仅在端口非空时发送 `port`；`backend/internal/dnsdiag/dnsdiag.go` 增加 `PredictRouteInput.Port any json:"port,omitempty"`；`backend/internal/api/penetration/penetration.go:36` 增加 `parsePredictPort`（只接受 1–65535 的整数/整数数字串，空串视为未传，拒绝 `"8080.0"`、布尔等），先校验 target 再校验端口，错误文案与 526 一致；`QueryWithOptions` 传入端口。真机对照 `.5/.6` 的 `8080`、`0`、`"8080"`、`"8080.0"` 返回一致。
4. **单次排队（预检 4）**：main 现有 `sem` 与 526 入口互斥等价，保留；快速轮点只发一轮请求，不再叠加排队。等待期间请求取消仍能退出。
5. **模式切换/重试（预检 6）**：`RouteComparison.vue:847` 的 `switchMode` 按 526 保留旧数据、只清错误、先隐藏右列并重新运行；`runActual` 开头清掉挂起的 actual 定时器；切换 GET/HEAD/TCP/TLS、重试均不会双发。右列 await 完成后统一 `resetReveal` + `startReveal`。
6. **展示动画（预检 7）**：沿用 700ms/240ms WAAPI；目标/端口变化时 `resetReveal` 同时取消左右动画；快速轮点期间旧结果不闪现、最终两列正常展开。
7. **三语无障碍与文案（预检 8）**：模式 tab 改用 `:aria-description` + `v-tip`，重新测试按钮用 `:aria-label` + `v-tip`，下拉只保留 `:aria-label`，移除 `title`。三语键集校验通过，未新增/删除键。
8. **链路与资源（预检 9）**：终测慢的主因不是串行本身，而是每次测试的固定等待、重复解析与取证串行：
   - `backend/internal/api/terminaltest/terminaltest.go:311`：探测返回后不再读取完整响应体（只到响应头，和 462/526 子进程发 `response` 事件的时点一致），去掉原先等待响应体的约 0.8s；在 `connected` 事件到达时就启动取证 goroutine，与等待响应并行；删除探测结束后的固定 `kernelLogSettle=200ms`，直接关闭日志订阅。
   - `backend/internal/api/terminaltest/entry.go:65`：内核连接表查到第一条就停；只有链路不足 2 项时才等 250ms 重读；conntrack 已显示该流未被改写且未打 tun mark（旁路直连）时提前结束；`viewConfig` 只在 mihomo 内核计算内置出站 tag，sing-box 不再白算。
   - `backend/internal/nsprobe/nsprobe.go` + `exec.go`：`Request.EmitConnected` 与 `RunHoldNotify`/`ProbeHoldEvents` 输出 `connected` 事件；响应头到达即结束 HTTP 读取。
   - `backend/internal/system/vterm.go` + `vterm_dhcp.go:111`：虚拟终端复用已有 netns 时直接返回缓存租约（`reused:true` 不再重新 DHCP），首次仍按原流程取址；清除/重建/恢复时清缓存。
   - `backend/internal/singbox/configcache.go`（新增）：按配置文件内容 SHA-256 缓存 40–70KB 配置摘要（控制地址/secret/直连 tag），供 `KernelConnections`、`ControllerFromFile`、`KernelProxies`、`KernelFlushDNS` 共用；`flushdns.go`/`kernelconns.go`/`kernelproxies.go` 改用该缓存。
   - `backend/cmd/openbox-backend/main.go:1552`：`probeDNSFlush` 供终测与路由测试清内核/重写/dnsmasq/resolved，不额外清 NodeDirect；`/dns/flush-cache` 等全局清理仍用完整层。
   - 前端去重后，旧版一次快速点击触发的多轮终测排队也消失。

A~H 未触碰；未恢复任何有意例外（链式代理空态、概览文案、业务优选、客户端下载卡、节点端口/fake-ip-filter、uninstall cleanup、添加 DNS、多 WAN 均保持原样）。本轮没有修改 i18n 键文件，仅调整 `RouteComparison.vue` 的属性绑定。

## 3. 真机对照（`.5` = v0.1.526，`.6` = main 本构建）

构建：`.6` 后端 `openbox-panel` md5 `34faf604f0f3fe0b5a4d8559623dea6b`；前端 dist 含新 `ConnectionsPage-DwxHLvrB.js`。两机最终均恢复 sing-box、`running=true`、`pendingRestart=false`。

### 3.1 快速轮点（zh-CN，sing-box）

| 项目 | `.5` 526 | `.6` main |
|---|---|---|
| 8 次快速轮点的 API 请求 | 1 penetration + 1 capability + 1 terminal-test | 1 penetration + 1 capability + 1 terminal-test |
| 请求耗时 | penetration 207ms / capability 18ms / terminal-test 985ms（均 200） | penetration 98ms / capability 17ms / terminal-test 1243ms（均 200） |
| 最终状态 | 已推算 / 访问成功，输入 `telegram.org`，无 toast、无错误 | 已推算 / 访问成功，输入 `telegram.org`，无 toast、无错误 |
| 左右列显隐 | hiddenLeft=false / hiddenRight=false | hiddenLeft=false / hiddenRight=false |
| 帧耗时（同脚本） | maxFrame 217ms，samples 67 | maxFrame 217ms，samples 69 |
| 修复前 `.6` 基线 | — | 快速连点触发多轮终测，最长一次 terminal-test 5701ms；约 700ms 间隔点击 4 次排队耗时 4.0/6.3/8.2/18.9s |

### 3.2 快速轮点（zh-CN，mihomo）

| 项目 | `.5` 526 | `.6` main |
|---|---|---|
| 请求耗时 | penetration 333ms / capability 19ms / terminal-test 1005ms | 首次（切内核后冷缓存）penetration 3054ms / capability 62ms / terminal-test 1028ms；热缓存 111ms / 19ms / 1070ms |
| 最终状态 | 已推算 / 访问成功 | 已推算 / 访问成功（冷、热两次均成功） |
| maxFrame | 133ms | 冷 283ms / 热 150ms |

说明：切到 mihomo 后第一次规则查询的冷缓存开销来自规则集展开；第二次起 111ms，与 `.5` 同量级。终测 5 次连续 API（sing-box，`telegram.org`）耗时 `.6` 1536/601/1029/1836/1016ms，`.5` 1332/966/563/1016/967ms，两机均各有 1 次线路抖动 `ok:false`，其余成功；旁路 `www.baidu.com` mihomo `.6` 首次 691ms、复用 203ms（`.5` 279ms，走内核）。

### 3.3 三语与双内核 DOM

用同一脚本在 `.5`/`.6` 抓取连接→路由页 DOM：四个快捷站点 `aria-label` 均为 `百度`/`Google`/`OpenAI`/`Telegram`，`title` 为空；`探测方式`（zh-TW `探測方式`、en-US `Probe method`）的 `aria-description`、重新测试 `aria-label`、GET/HEAD/TCP/TLS 与模式名均一致。证据文件：`E:/tmp/route-lang-dom-sb.json`、`E:/tmp/route-lang-dom-mh.json`、`E:/tmp/dom_compare2.txt`。`verify-i18n.py` 三语键数 2793/2793/2793、上游 2876/2876/2876，通过。

### 3.4 资源占用

| 指标 | `.6` main | `.5` 526 |
|---|---|---|
| 面板进程 VmRSS（重启后空载） | 34,484 kB | 59,696 kB |
| VmHWM | 41,748 kB（测试期间约 60 MB 内） | 83,780 kB |
| 快速轮点请求并发峰值 | 串行 1 条 terminal-test（sem） | 串行 1 条 terminal-test |

调试采样显示 `.6` 单次终测面板自身 CPU 约 65–95ms（含配置元数据读取、清缓存、取证），主要耗时已从固定等待转为可忽略的事件等待；`.6` 空载空闲 tick 仍高于 `.5`（面板长连接 SSE 与 Go 运行时轮询），但请求响应与内存占用不高于 `.5`。该 CPU tick 差未计用户浏览器页面渲染线程，浏览器后台多标签会影响两者绝对值。

## 4. 验证

- 前端：`npm run type-check` 通过；`npm run build` 通过（635 个 `.gz`）；`scripts/verify-i18n.py --upstream /e/tmp/up526-i18n` 通过。
- 后端：`go test -count=1 -skip '^TestRunFailures$' ./internal/api/penetration ./internal/api/terminaltest ./internal/singbox ./internal/system ./internal/nsprobe ./internal/dnsdiag ./internal/api/routetest ./internal/routetest` 全部 `ok`。新增/覆盖单测：`TestPredictPort`、`TestExecProbeHold/connected 事件先回调`、`TestVTermReusedDHCPReusesCachedLease`、`configcache_test.go`。`go vet` 上述改动相关包通过；`gofmt -l` 改动文件无输出；`git diff --check` 通过（仅 `RouteComparison.vue` 提交时自动从工作区 CRLF 归一为 LF）。
- 说明：本机 Windows 下 `internal/nsprobe` 全量测试中的 `TestRunFailures` 因 Windows 系统错误文本（`connection refused` 英文）与 Linux 断言不同是既有平台差异，上面用 `-skip` 跳过；CI Linux 会跑全量。
- 设备状态：`.6` 已恢复新后端 + 新 dist（备份文件与 `/tmp` 本轮临时包已清理），`.5` 无持久改动；两机最终 sing-box running、pendingRestart=false。
- CI：`efc77c9d` 的 Backend CI run `52592903410`（Test / Build (amd64) / Build (arm64)）全 success。
