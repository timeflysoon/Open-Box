# 526 订阅管理与解锁小卡片对齐：静态预检表与实测（462 / main / 526）

日期：2026-12-29 ~ 2026-12-30
范围：「订阅管理」页签的「添加订阅或节点」弹窗、「新增订阅分享」弹窗、「修改订阅」弹窗、刷新订阅、测试这条订阅的节点延迟；以及节点悬浮小卡片的「解锁检测」面板（用户 2026-12-29 截图点名）。
口径：462 为 `E:/Projects/ref-v0.1.462/panel/server/**` 明文与 462 dist；main 为当前 `panel/src/**` + `backend/**`（开工基线 `a3b4418f`）；526 为 `.5`（192.168.2.5，v0.1.526）运行态、526 dist 分块及 curl 实测。除 A~H 外验收只认 526；例外 G（无「添加 DNS」/`customDnsAdd`）与 H（不做多 WAN）原样保留。

## 1. 静态预检表

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状（开工前） | 预测 526 / 实测 526 | 需要测的格子 |
|---|---|---|---|---|
| 1 「添加订阅或节点」弹窗 | 462 dist 的订阅弹窗（仅编译产物 `panel/dist`）；来源/登录/节点三态、改名规则、节点 DNS、带宽、自动更新、底栏进度 | `AddSubscriptionDialog.vue`：节点 DNS 折叠区在带宽之后；底栏只有保存进度；`canSave` 在预览期间禁用保存 | 526：节点 DNS 在带宽之前；底栏进度优先级 保存 > 登录 > 预览（`footerProgress`，登录也有 `onProgress`）；预览期间保存可用；除 G 外字段/按钮一致 | initial、autoUpdateOn、nodeDnsOpen、proxyOutbound、login、loginFilled、paste、reopened 的文本/输入/按钮/标签/顺序（zh-CN/zh-TW/en-US，sing-box/mihomo） |
| 2 「新增订阅分享」弹窗 | 462 `api/subscriptions.mjs:178` 共用解析管道；无节点分享路由 | `SubscriptionPreviewPanel.vue` 调 `shareSubscriptionNode`（`backend/internal/api/subscriptions/nodeshare.go`），弹窗含链接/二维码 | 526：标题、文本、输入、按钮、标签、二维码除设备值外都与 main 一致；保持 | 打开分享、名称/链接/二维码、关闭（三语、双内核） |
| 3 「修改订阅」弹窗 | 同 1；462 `engine/rename.mjs:145-210` `enabled=false` 保留原名、手工改名/前缀照常；`api/subscriptions.mjs:325` `refreshSubscriptionById` | 同 1 的节点 DNS 顺序/底栏进度；「修改订阅」回填字段与「添加」共用表单；规则/节点页签已对齐 | 526：节点 DNS 位于带宽前；预览/登录底栏进度与保存按钮同 1；规则/节点页签、过滤/禁用/有效状态一致；唯一有意差异 G | 打开/回填、订阅/登录/节点来源、规则与节点页签、预览进度 500/1500/3000ms、保存可用态、关闭不保存（三语、双内核） |
| 4 刷新订阅 | 462 `api/subscriptions.mjs:325` `refreshSubscriptionById`、`:611 POST /:id/refresh`；返回 changed/skipped/applied（含降级 warning） | `store/openboxSubscriptions.ts`：`refreshAllOpenboxSubscriptions`、`notifySubscriptionSaved`；`SubscriptionsPage.vue` / `ProxiesPage.vue` 单条 `handleRefresh` 传 `res.warning`，失败 `subscriptionRefreshFailed`，降级 `subscriptionRefreshDegraded` | 526：单条刷新成功/无变化/需重启/降级/失败提示与 main 一致（前轮已对齐 525 的最后状态与降级 warning）；本轮 curl + DOM 未发现额外文案或调用链差异 | 成功、无变化、降级 warning、失败、批量刷新；三语 |
| 5 测试这条订阅的节点延迟（预览测速） | 462 `panel/server/api/node-latency.mjs:171-249` `previewLatency`：`validUrl(body.testUrl)` 否则全局；按 `originalTag` 找节点；`occurrences` 必须与 `tags` 等长，否则按请求内同名出现次序回退；命中不了 `not-found` + `error:"not found"` | `backend/internal/api/latency/latency.go` 预览：忽略 `testUrl`、`occurrences`；按 `Tag` 直接测，改名节点找不到；重名 outbound 进临时配置触发 core「出站名称重复」；未命中无 `error`。`SubscriptionPreviewPanel.vue` 只按原名存延迟、不带 occurrences/testUrl/timeout | 526：`testUrl` 合法则覆盖、非法/非字符串回落；`occurrences` 正数向下取整（1.9→1），非数字/负数/缺省/长度不匹配按同名出现次序回退；同名节点可分别测；越界/不存在 `not-found`+`not found`；前端按「原名+序号」存结果并带 `testUrl`/`timeoutMs` | API：occ0/occ1/both/noocc/oor/float/str1/neg/missing/testUrl 合法与非法；真实订阅改名后按原名测；UI 行内单测与一键测速；三语/双内核 |
| 6 节点悬浮小卡片「解锁检测」 | 462 `panel/server/api/node-info.mjs` 无 unlock 路由（526 起新增） | `NodeUnlockPanel.vue`：两张普通列表（服务名+状态徽章），没有地区列/检测时间；后端无缓存时同步探测（`.6` 实测 23.5s）、结果 item 无 `at`、顶层无 `cached:false`；`untested` 未定义 | 526：三列网格 `minmax(5.25rem,1fr) minmax(0,auto) minmax(5.25rem,1fr)`（平台/地区/状态），流媒体与 AI 分组、分隔线、检测时间 tooltip；`untested` 灰态；无缓存且 `refresh:false` 立即回 12 项 `untested` + `ok:true,at:0,cached:true`（不探测、不落缓存/账本），手动刷新才探测；缓存结果 item 带 `at`，刷新回包 `cached:false`；空态才显示刷新按钮，页头刷新按钮联动 loading；骨架与 526 同结构/动画 | `.5`/`.6` 的 API 行形状；DOM 文本/列几何/类名/标题/分隔线（zh-CN、zh-TW、en-US；sing-box、mihomo）；untested 占位；页头刷新 loading→结果→成功提示 |

## 2. 实现与改动

### 2.1 前端

- `panel/src/components/subscription/AddSubscriptionDialog.vue`
  - 「订阅 DNS 解析」折叠区移到「带宽定期检查」之前（与 526 一致）；保留例外 G：没有「添加 DNS」按钮、不引入 `customDnsAdd`。
  - 底栏进度推广为 `footerProgress`（保存 > 登录 > 预览）：新增 `loginProgress` 并在 `loginSubscription` 的 `onProgress` 写入；`resetForm`/关闭时清空 `loginProgress`/`previewProgress`/`saveProgress`。
  - `canSave = hasSource && !loggingIn && !saving`，预览期间不再禁用保存（526）。
- `panel/src/components/subscription/SubscriptionPreviewPanel.vue` 与 `panel/src/api/openbox.ts`
  - 预览测速请求新增 `occurrences`、`testUrl`、`timeoutMs`（取 `speedtestUrl || TEST_URL`、`speedtestTimeout`）。
  - 延迟结果按 `latencyKey(originalTag, occurrence)` 存（序号 0 用原名，其余 `原名\0序号`）；逐行与一键测速都按当前行的同名序号发送并回填；缺失返回按 `{ok:false,reason:'error'}` 兜底；单测失败提示名按 526 使用原名。
  - `OpenboxNodeUnlockStatus` 增加 `untested`，item 增加可选 `at`。
- `panel/src/components/proxies/NodeUnlockPanel.vue`
  - 按 526 `NodeUnlockPanel` 重写模板与逻辑：`data-node-unlock` 可滚动面板、三列 subgrid、流媒体/AI 分组与分隔线、平台/地区（国旗+地区名+代码）/状态列、`data-node-unlock-item/status/section/col`、检测时间 `title`、untested 配色、同结构骨架（`unlock-skeleton-bar` 动画与 reduced-motion）、空态刷新按钮（`noData` + `refresh`）。
  - 地区按 526 `Wa` 同规则（TOR/T1→Tor；两位代码→`CountryFlag` + 当前语言地区名 + `(CODE)`；国家表缺失时 `Intl.DisplayNames` 回退）。
  - 客户端 64 条 LRU 缓存、结果形状校验（12 项 id 顺序）、`decisive` 排除 failed/untested、`merge` 全失败/未检测时保留旧结论、按节点名与缓存重置、页头刷新调用 `refresh(true)`、卸载 abort、toast key 与 526 一致（成功刷新提示/全部失败警告/加载与刷新失败，成功或非刷新时 `dismissNotification`）。
  - 保留例外 H：没有多 WAN 页签/面板。

### 2.2 后端

- `backend/internal/api/latency/latency.go`
  - `nodesReq` 增加 `testUrl`/`occurrences`（用 `any` 接收，非字符串/非数组不 400）；新增 `previewTestURL`（只认合法 http(s)，否则回落档案测速地址）、`previewOccurrenceList`/`previewOccurrenceAt`（与 462/526 一致：只有等长数组生效，正数向下取整，其余回退同名出现次序）。
  - 预览按预览节点顺序建立 `originalTag -> []临时 tag` 索引；请求 tags 是原名，occurrences 选同名序号；未命中（含越界）结果回 `{ok:false,reason:"not-found",error:"not found"}`，不进探测。
- `backend/internal/singbox/gen.go`
  - 新增 `PreviewOverrideTagged`（`PreviewOverride` 包装保留）：预览节点同名时给配置内出站分配唯一临时 tag（`原名#preview-i`，避开冲突），返回与输入节点一一对应的实际 tag；测速 job 用临时 tag，结果按请求顺序原样返回。
- `backend/internal/nodeunlock/unlock.go`
  - `StatusUntested = "untested"`；`Item.At`（`omitempty`，仅实际检测项有）；`Result.Cached` 不再 omitempty（526 刷新回包显式 `cached:false`）；新增 `untestedResult()`（12 项固定顺序 `id/name/status=untested`，顶层 `ok:true,at:0,cached:true,source`）。
  - `Query(refresh:false)` 在读出口协调前走快速路径：有缓存给缓存，没有立即回 untested 占位；只有 `refresh:true` 才占出口/探测。`Query` 不缓存也不记账 `At==0` 的占位；真正探测的每项写入顶层同一 `At`。
  - `decisive` 排除空状态与 `untested`（`AllFailed` 同步与 526 前端判定一致）。
- 单测：`latency_test.go` 新增 `TestPreviewOccurrencesAndTestURL`（同名两个出站按 occurrences 分别命中、越界 `not found`、改名后按原名命中、请求 `testUrl` 覆盖档案）与 `TestPreviewOccurrenceParsing`（1.9→1、负数/字符串/null/对象回退、缺省/长度不匹配忽略、testUrl 非法回落）；`unlock_test.go` 按 526 新语义更新 `TestQueryCacheAndRefresh` 等（无缓存非刷新给 untested 且 calls=0；refresh 才探测并带 At；15 秒内刷新复用；另一节点占位→刷新才探）。

例外 A~H 未触碰；未新增三语键（`nodeUnlockUntested`、`nodeUnlockCheckedAt`、`nodeUnlockStreaming` 等均为已有 526 键）。

## 3. 真机对照证据

- 部署：`.6` 2026-12-29 更新 Linux amd64 backend `openbox-panel` md5 `38508e98dc5393c712f5d3f5f8628362`（`go build -trimpath ... v1.1.577`）与新 dist（最终重建 `SubscriptionsPage-Buyk-62J.js` 等）；`.5` 保持 v0.1.526 对照。
- 前轮订阅弹窗/分享快照（同开工基线，文件在 `E:/tmp`）：
  - `subsAddStates-{5,6}-zh-CN.json`：`initial`、`autoUpdateOn` 相等；`nodeDnsOpen`、`proxyOutbound`、`login`、`loginFilled`、`paste`、`reopened` 仅例外 G 的「添加 DNS」差异，其余字段/按钮/顺序一致。
  - `subsEditWait-{5,6}.json`：`.6` 500/1500ms 显示「正在检测订阅 · api6.nimenshishangdi.cc」底栏进度、保存可用；3000ms 后「取消 | 保存」（`.5` 设备较快已结束）。
  - `subsShare-{5,6}-*.json`、`subsEditNodes-{5,6}-zh-CN.json`、`subsEditTabs-*`：分享/改为五个弹窗对照一致（仅 G 与设备/使能值）。
- 本轮预览测速真机（curl `.5`/`.6`，同一请求体）：
  - 同名 `Dup` 节点：`occ0`→127.0.0.1:1、`occ1`→127.0.0.1:2、`both [1,0]`→先 :2 后 :1；`noocc`/`nonarr`/`str`/short/long/neg/null/obj/bool 均按出现次序回退为 :1、:2；`float [1.9,0.2]` 为 :2、:1；越界/不存在均 `{ok:false,reason:"not-found",error:"not found"}`。`.6` 部署本次后端后逐项复核，occurrences/testUrl/not-found 与 `.5` 一致。
  - 真实订阅按原名测速：`.6` 修复前 `tags:["🇺🇸亚特兰大01|流媒体解锁|AI|移动优化"]` 返回 not-found；修复后返回 `{"ok":true,"ms":1070}`；改名（无 renameOptions）预览下 `tags:["美国-01"]` 仍 not-found、原名命中，与 `.5` 一致。
  - 预览 UI（`subsPreviewLatency-6.json`）：打开「修改订阅」→「节点」页签→首行「测速」按钮：点击前无延迟文本，点击后该行显示 `🇭🇰香港HKT03 | 462ms`，加载态按钮转圈结束且无错误 toast；未保存直接取消。
- 本轮解锁检测真机（`E:/tmp/unlock_snapshot.mjs`，Edge headless + CDP，1500×1100）：
  - API（curl）：`.6` 无缓存 `refresh:false` 0.0s 回 `ok:true,at:0,cached:true,source:"MediaUnlockTest"` + 12 项 `untested`（region/detail 空、无 at）；`refresh:true` 8.0s 回 `cached:false`、每项带同一 `at`；再次 `refresh:false` 回 `cached:true`。与 `.5` 行形状一致。
  - 三语（sing-box，文件 `unlock-5-<lang>.json` / `unlock-6-<lang>.json`）：zh-CN、zh-TW、en-US 逐项相等（除检测时间值/实际耗时），列宽 `116.047px 67.9062px 116.047px`、gap-x 8px、gap-y 5px、分隔线 1px、每行高 16px、面板 320×264、`scrollbar-width:none` 均相同；文本例：zh-CN `TikTok | 美国 (US) | 可访问`，zh-TW `TikTok | 美國 (US) | 可訪問`，en-US `TikTok | United State (US) | Available`，tooltip `检测于/檢測於/Checked 12-29 23:44` 对应项相同，页头按钮 `data-node-tip-action="unlock"` enabled。
  - mihomo（两机切 mihomo，文件 `unlock-mi-5-<lang>.json` / `unlock-mi-6-<lang>.json`）：zh-CN、zh-TW、en-US 全部 12 行状态与 DOM 结构/列/文案相等；两机随后均切回 sing-box、running、pendingRestart=false。
  - untested（文件 `unlock-{5,6}-zh-CN-untested.json`）：12 行全 `untested`，地区列占位空、状态「未检测」灰态（`bg-base-content/20` + `text-base-content/45`），与 `.5` 相等。
  - 页头刷新（`unlock_refresh.mjs`，`.6` German 节点）：点击前 12 项 untested、按钮可用；点击中 `aria-busy=true`、按钮 disabled、保留网格不闪骨架；结束后 `failed,yes,failed,yes,yes,no,yes,yes,failed,yes,yes,yes`，按钮恢复，toast「解锁检测已刷新。」。
  - 截图 `unlock-{5,6}-zh-CN.png` 目视：布局/列/分隔线/文字一致，无裁切、重叠、空白或乱码；`.6` 页头额外「节点端口」按钮为 main 既有入口，不在解锁面板内。
- 恢复与基线：`.6` 重新导入 `/e/tmp/backup6-restore.json` 后 `/api/openbox/profile` 与 `/e/tmp/profile-6.json` 逐字段相等、`/api/openbox/groups` 与 `/e/tmp/groups6-before.json` 相等、`panelSettings` 与基线相等；两机最终内核 sing-box、running=true、pendingRestart=false。`.5` 本次手动刷新新增的 `node_unlock_records` 行（fingerprint `1ff43caa…`，updated_at 1798558418639）已从库中删除并重启面板，复查 US 节点 `refresh:false` 回到 `untested` 占位，与开工前一致。

## 4. 校验

- 后端：`gofmt`；`go test -count=1 -p 1`（除平台相关 `internal/mihomo`、`internal/nsprobe`）全部通过；`GOOS=linux go vet ./...` 通过；`go test ./internal/api/latency ./internal/nodeunlock ./internal/singbox ./internal/api/nodeinfo` 通过；本地用 sing-box v1.14.4（Windows amd64 临时测试）以 `REQUIRE_SINGBOX=1` 真跑 `TestPreviewOccurrencesAndTestURL`/`TestPreviewOccurrenceParsing` 与整个 latency 包通过。CI 的 `REQUIRE_SINGBOX=1` 真跑新增用例：`4188d28d` 首次运行发现测试断言把非数字 occurrence 回退后的越界结果误判为成功，修正断言后 `de39df15` 的 Backend CI run `52567331751`（Test / Build (amd64) / Build (arm64)）全 success。
- 前端：`npm run type-check` 通过；`npm run build` 通过（635 个 `.gz`）；无前端单测运行器，以类型检查/构建 + 真机 DOM 对照覆盖。
- 三语：`python panel/scripts/verify-i18n.py --upstream E:/tmp/up526-i18n` 通过（zh/zh-TW/en 各 2793 键，本轮未新增键）。
