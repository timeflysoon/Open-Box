# 代理页签（策略 / 节点 / 订阅）控件对齐 526

日期：2026-12-30
范围：代理页 `策略`、`节点`、`订阅` 三个页签的节点端口（例外 E，自研）、策略设置、展开--折叠（全部卡片）、测速，以及订阅页顶栏刷新图标顺序。A~H 例外未触碰。

## 1. 静态预检（462 / main / 526）

462 为旧版编译 dist，行号取自解压格式化副本 `/e/tmp/p462-ProxiesPage.pretty.js`；526 同 `/e/tmp/p526-ProxiesPage.pretty.js`、`p526-ProxyPreview.pretty.js`、`p526-SubscriptionCard.pretty.js`。上游 526 无自研「节点端口」，该按钮按例外 E 保留并以用户要求的位置为准。

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 1. 策略 · 节点端口（自研例外 E） | 无此功能（main 后增，例外 E） | `panel/src/components/sidebar/ProxiesCtrl.tsx:306-329` 三页签都渲染节点端口按钮和 `NodePortDrawer`，策略页顺序为节点端口 → 策略设置 → 折叠 → 测速 | 526 `ProxiesCtrl` 无节点端口（`p526-ProxiesPage:1450-1770`）；按 E 保留 | `.6` 三页签按钮存在、aria/title/抽屉正常；两内核入口不丢 |
| 2. 策略 · 策略设置 | 462 dist `ProxiesPage-1WShMEKq.js.gz` 的 `ProxiesCtrl`（`p462:1569-1680`）：排序、按提供方分组、最小宽度、智能排序、`PolicyDisplayOrder`；462 报错无显式 key（`p462:1106-1210`） | `ProxiesCtrl.tsx:331-396` 同字段同布局；`PolicyDisplayOrder.vue:174-186` 保存失败通知未传显式 key | `p526-ProxiesPage:1155,1648-1740` 同字段/布局；`PolicyDisplayOrder` 报错显式 `key="policy-display-order-save"`（`1155,1191,1204`） | 三语弹窗标题/字段/下拉选项；最小宽度重置；智能排序显隐；拖拽/重置禁用态；保存失败通知 key 静态核对 |
| 3. 策略 · 展开--折叠（所有卡片） | 462 `ProxiesCtrl`（`p462:1395-1461,1541-1555`）按当前页签组名翻转 `collapseGroupMap`，按钮无 `disabled` | `ProxiesCtrl.tsx:129-133,145-162,268-284` 目标为策略 `renderGroups`，翻转全部；**缺订阅空态 `disabled`** | `p526-ProxiesPage:1516-1530,1618-1633` 目标同 main；按钮带 `disabled: h && !se.length`（仅订阅空态生效） | 点全局按钮所有策略卡片同步 open/close、图标上/下切换；再点恢复；刷新保持 |
| 4. 策略 · 测速 | 462 `panel/server/index.mjs:197,199` `/nodes/latency`、`/nodes/latency/queue`；旧 `ProxiesCtrl` 测速按钮（`p462:1536-1540`）无禁用条件 | `ProxiesCtrl.tsx:108-124,257-266`：策略/节点走 `allProxiesLatencyTest()`，订阅走 `proxyNodesLatencyTest('all', enabledSubscriptionNodeNames, {displayName:'subscriptions'})`，完成后 `loadNodeScores(true)` | `p526-ProxiesPage:1460-1479,1601-1617` 同款：全部节点测速、完成后刷新评分；主按钮禁用规则相同 | 三页签点击出现 spinner、显示 loading、结束后恢复；请求 GET queue → POST `/api/openbox/nodes/latency`；与 `.5` jobs 数一致；两内核 |
| 5. 节点 · 节点端口（自研例外 E） | 无此功能（main 后增，例外 E） | `ProxiesCtrl.tsx:306-329` 节点页同样渲染按钮 + 抽屉，位置在策略设置前 | 526 无此按钮；按 E 保留 | `.6` 节点页按钮存在、title/aria/抽屉正常；两内核可用 |
| 6. 节点 · 策略设置 | 462 同第 2 行（同一 `ProxiesCtrl` 弹窗） | 同第 2 行，字段/布局与 526 对齐，仅报错 key 细节待补 | 526 同第 2 行（三页签共用） | 节点页打开弹窗字段/三语/拖拽/重置同策略页；两内核 |
| 7. 节点 · 展开--折叠（所有卡片） | 462 `ProxiesCtrl` 目标为 `nodeGroups`（`p462:1426-1432`）；按钮无 `disabled` | `ProxiesCtrl.tsx:129-133` 节点页目标为 `nodeGroups`；`ProxiesPage.vue:100-105` 渲染；按钮 `268-284` 缺 `disabled`（仅订阅空态影响） | `p526-ProxiesPage:1522-1530,1618-1633` 节点页目标同 main；按钮同款 | 节点页所有节点组卡片同步折叠/展开、图标同步；再点恢复 |
| 8. 节点 · 测速 | 462 同第 4 行 `/nodes/latency`；旧按钮（`p462:1536-1540`） | 同第 4 行：`ProxiesCtrl.tsx:108-124` 节点页走 `allProxiesLatencyTest()`；`257-266` 按钮 | `p526-ProxiesPage:1460-1479,1601-1617` 同款 | 节点页 spinner/防重复/请求范围/结束状态；两内核；与 `.5` 对照 |
| 9. 订阅 · 刷新图标 | 462 订阅刷新走 `panel/server/index.mjs:50`（`a.post("/:id/refresh")`）；旧按钮 `p462:1516-1520` 无禁用、处理函数 `G`（`p462:1401-1409`）无 `force` | `ProxiesCtrl.tsx:229-237` 按钮禁用 `!openboxSubscriptionsEnabled.length \|\| isUpgrading` + 旋转；`97-106` `refreshAllOpenboxSubscriptions()` 后 `fetchProxies()`，**缺 `force:true`** | `p526-ProxiesPage:1457-1470,1575-1585`：按钮同款禁用+旋转；处理函数 `await Ut(); await oe({force:true})`，刷新订阅后强制刷新代理/延迟历史 | 空启用订阅禁用；点击图标旋转、进行中禁用、完成恢复；POST refresh → GET subscriptions/latency-history；两内核 |
| 10. 订阅 · 节点端口（自研，移到刷新前） | 无此功能（main 后增，例外 E） | `ProxiesCtrl.tsx:306-329` 按钮存在；宽屏 `419-420`、窄屏 `407-408` 当前均为刷新 → 节点端口 | 526 无此按钮；按用户对 E 的调整：订阅页宽/窄屏均改为 **节点端口 → 刷新 → 策略设置 → 折叠 → 测速**；策略/节点页无刷新图标，保持节点端口 → 策略设置 | `.6` 宽/窄屏 actions 顺序节点端口在刷新前；aria/title/抽屉正常；策略/节点页不回退 |
| 11. 订阅 · 策略设置 | 462 同第 2 行（共用弹窗） | 同第 2 行：`ProxiesCtrl.tsx:331-396`，报错 key 待补 | 526 同第 2 行 | 订阅页打开弹窗字段/三语/拖拽/重置与策略页一致；两内核 |
| 12. 订阅 · 展开--折叠（所有卡片） | 462 `ProxiesCtrl` 订阅页目标为 provider/订阅卡片名；按钮无 `disabled` | `composables/proxies.ts:29-30` 返回启用订阅名；`ProxiesPage.vue:86-93` 渲染 `SubscriptionCard`；`SubscriptionCard.vue:5-6` 用 `subscription.name` 作 `CollapseCard.name`；`CollapseCard.vue:68-74` 用同一 map；按钮 `268-284` **缺空态 disabled** | `p526-ProxyPreview:80-89` 目标为启用订阅名；`p526-ProxiesPage:1625` 无启用订阅时按钮 disabled；`p526-SubscriptionCard:429` 以订阅名作折叠键 | 有订阅时全局按钮覆盖所有订阅卡片（open/close/图标）；无启用订阅时空态按钮 disabled；与 `.5` 对照 |
| 13. 订阅 · 测速 | 462 同第 4 行；旧按钮无订阅禁用条件 | `ProxiesCtrl.tsx:257-266` 订阅页无 `enabledSubscriptionNodeNames` 时禁用；`108-115` 用该名单调 `proxyNodesLatencyTest('all', ..., {displayName:'subscriptions'})`；`composables/proxies.ts:13-16` 名单来自启用订阅可用节点 | `p526-ProxiesPage:1457-1479,1601-1617`：`h && !Me.length` 禁用；测速用 `ma("all", Me.value, {displayName: t("subscriptions")})`；名单来源同 main | 无启用节点禁用；点击测试全部启用订阅节点、spinner/结束恢复；jobs 数与 `.5` 一致；两内核 |

## 2. 改动

- `panel/src/components/sidebar/ProxiesCtrl.tsx`
  - `handlerClickUpdateAllProviders`：刷新订阅后调用 `fetchProxies({ force: true })`，对齐 526 的 `oe({force:!0})`。
  - `toggleCollapseAll` 按钮新增 `disabled`：仅订阅页且 `openboxSubscriptionsEnabled` 为空时禁用，对齐 526 `disabled: h && !se.length`。
  - 订阅页顶栏顺序：窄屏第二行改为节点端口 → 刷新；宽屏改为节点端口 → 刷新；策略/节点页不变（无刷新图标，节点端口在策略设置前）。
- `panel/src/components/proxies/PolicyDisplayOrder.vue`
  - 保存失败 `showNotification` 补 `key: 'policy-display-order-save'`，对齐 526 `ia` 常量。
- 其余预检项静态与 526 一致，未改动；三语 i18n 键文件未改；例外 E 节点端口保留，未触碰 A~H。

## 3. 真机对照与验证

- 环境：`.5` 上游 v0.1.526；`.6` main 部署新 dist（`ProxiesPage-tZJObiCK.js`），面板二进制 v1.1.579（md5 `e31277f8c986b1490ab915d55be2e9de`，源码 `a1590bf3`）。脚本 `/e/tmp/proxy_probe.mjs`、`/e/tmp/proxy_nodeport_check.mjs`、`/e/tmp/proxy_latency_focus.mjs`；数据 `/e/tmp/proxy-{5,6}-{tag}.json` 与 `/e/tmp/proxy-compare-summary.json`。
- 覆盖矩阵：zh-CN / zh-TW / en-US × sing-box / mihomo × `.5` / `.6` 共 12 组（zh-CN 4 组为 full，含真实测速+刷新；另 8 组 light，覆盖 UI/设置/折叠与控件状态/顺序；空态另 4 组，两机 × 两内核注入 `/api/openbox/subscriptions` 返回空列表）。
- 顶栏顺序（宽屏 & 窄屏，12 组全部一致）：
  - `.5` 策略/节点：策略设置 → 折叠 → 测速；`.6`：节点端口 → 策略设置 → 折叠 → 测速（自研按钮在策略设置前）。
  - `.5` 订阅：刷新 → 策略设置 → 折叠 → 测速；`.6`：**节点端口 → 刷新 → 策略设置 → 折叠 → 测速**（宽屏与窄屏均通过）。
  - 三个页签文案随语言一致：zh-CN `策略 (13)` / `节点 (2)` / `订阅 (1)`；zh-TW `策略 (13)` / `節點 (2)` / `訂閱 (1)`；en-US `Policy group (13)` / `Node group (2)` / `Provider (1)`。节点端口自研三语标签：zh-CN 节点端口 / 节点端口（未启用）/ 节点端口未启用，点击设置；zh-TW 節點連接埠 / 節點連接埠（未啟用）/ …；en-US Node ports / Node ports (disabled) / Node ports are off; click to configure。
- 策略设置：标题、7 项排序选项及值、输入控件（按订阅分组 checkbox true、最小宽度 155）、按钮（关闭/重置/按命中顺序 disabled=true/固定位置 disabled=true）两机一致；`PolicyDisplayOrder` 固定标签/提示/两列结构一致。数据差异：`.5` 基线 profile 有 `routing.custom.name=自定义` 且 Speed 排第 1；`.6` 基线无 custom（弹窗显示默认「前置自定义分流 未生效」占位）且 Speed 排第 10；仅影响动态名单文本，不是 UI 代码差异。排序下拉当前值两机基线本来不同（`.5` nameasc、`.6` latencyasc），选项集合一致。
- 展开--折叠：策略 13 卡、节点 2 卡、订阅 1 卡；初始均 `collapse-close`（按钮 chevron-down），第一次点击全部变 `collapse-open`（按钮 chevron-up），第二次全部恢复 close/down；12 组两机、两内核、三语均通过；卡片标题/数量一致。空订阅态两机均 `订阅 (0)`、0 张卡；按钮 disabled 状态：刷新 true、策略设置 false、折叠 true、测速 true（`.5/.6` 一致）；`.6` 自研节点端口在空态仍可用且位于刷新前（`.5` 无此按钮）。
- 测速：三页签点击前 loading=false，点击后 220ms loading=true，完成后 loading=false；请求先 `GET /api/openbox/nodes/latency/queue` 再 `POST /api/openbox/nodes/latency`，status 200，timeoutMs=5000、historyScope=batch、progress=true；sing-box 策略/节点/订阅 jobs 均 18；mihomo 策略/节点 19、订阅 18（两机完全一致）。`.6` mihomo 策略/节点结束 toast 另用 focused 脚本复测可见（all 测试完成: …）；其余组合 toast 文案为测试完成成功/失败统计，因实时网络结果而不同属动态值。
- 刷新：两机两内核订阅页点击刷新图标后 `during.disabled=true`、结束后 `disabled=false`；发起 `POST /api/openbox/subscriptions/<id>/refresh`，随后 `GET /api/openbox/subscriptions`、`GET /api/openbox/latency-history` 等；结果状态/提示由订阅源网络可达性决定（测试期间 .5/.6 出现过成功与 curl 超时/TLS 失败，均仅 toast 动态文本差异）。main 的 `{force:true}` 已通过源码与构建产物 `force:!0` 检查。
- 自研节点端口：`.6` 策略页与订阅页点击均打开 `节点端口` 抽屉（「已开 0 / 500」、启用节点端口、监听地址、类型、起始端口、UDP、所有节点 (18) 等），关闭正常，未修改档案；两内核按钮均已验证存在/顺序。
- 空态与三语：空订阅态两内核两机均通过（见上）。
- 本地校验：`npm run type-check`、`npm run build`（635 `.gz`）、`verify-i18n.py --upstream E:/tmp/up526-i18n`（2793/2793/2793，上游 2876）、`git diff --check`、`scripts/check-eol.sh` 通过。
- 设备恢复：两机最终均 sing-box running、pending=false；`/api/storage` 的 `config/cache` 与测试前基线逐项 diff=0（含 `config/collapse-group-map`、`config/language=zh-CN`、排序基线值）；`.5` 无 dist 变更；`.6` 保留新 dist、删除 `dist.baseline-proxy` 与 `/tmp/dist-proxy.tar.gz`。订阅刷新带来的 `updatedAt` 与 `usage` 流量统计更新属正常刷新结果，节点列表仍 18 个未改。无凭据写入产物。
- CI：`df259304` 的 Backend CI run `52671890993`（Test / Build (amd64) / Build (arm64)）全 success。
