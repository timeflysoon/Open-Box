# 526 添加分组四项与故障转移页签静态预检/真机对照

日期：2026-12-29；验收基准：官方 v0.1.526（`.5` 真机 + 526 dist `SubscriptionsPage-*.js` 反编译）。462 仅作参考（`E:/tmp/up462dist`），本轮验收只认 526。

## 静态预检表

| 项目 | 462（参考） | main 修复前 | 526（验收） | main 对齐结果 |
| --- | --- | --- | --- | --- |
| 添加分组四项文案/顺序 | 含 loadbalance，旧版切走重置 `120s` | `selector/urltest/failover/loadbalance`，文案「手动选择/自动优选/故障转移/负载均衡」 | 同四项同顺序，值 `selector,urltest,failover,loadbalance` | 前端选项与后端 `nodegroups.Types` 顺序统一为 526 顺序 |
| 故障转移弹窗顶部工具栏 | 参考 | 页签栏/当前页签操作不在弹窗工具栏，动态/静态块位置靠右栏 | `blockedMembers` 通告在页签栏之上；页签栏与当前页签行（含自动优选/手动选择 select）在弹窗 `#toolbar`；下方才是目标动态组/静态组切换 | `NodeGroupsPanel.vue` 将通告、页签栏、当前页签操作移入 `#toolbar`，模式/关键词/排除/订阅范围绑定到当前编辑页签 |
| 故障转移动态页签 | 参考（本轮未逐项反编译） | lane 只有静态 `members`，无动态字段/动态命中 | lane 可存 `mode:"dynamic"`、`keywordMode`（仅 `"and"`）、`keywords`、`excludeKeywordMode`、`excludeKeywords`、`subscriptionIds`（非空数组）；旧 `subscriptionId` 在无数组时保留；`mode:"static"` 不输出 | `core/internal/groups` `Lane`/`normalizeLanes` 按 526 规范化，`EmitUserGroups` 按 526 规则现算动态成员（含链式代理、排除与范围、成环保护） |
| 保存校验 | 参考 | 静态成员计数 | 非空页签=动态 lane 或（编辑时有成员/新建时有效节点>0）；新建需≥2 | 前端 `saveDraft` 按 526 规则计算非空页签 |
| 动态 lane 配置生成 | 参考 | 无 | 单节点 single；多节点手选→selector 子组，否则 urltest 子组 `__fo:<groupID>:<laneID>`；selector 父组 outbounds 为去重 refs + rejectTag，default 首个 ref 或 reject；动态 `valid` 用现算结果 | core `emit.go` 动态 lane 生成与父 selector 对齐；静态 lane 只加真实节点并保留失效成员 |
| 负载均衡默认间隔/切类型保留 | 参考含重置旧值 | 默认 `120s`，切类型重置 | 默认 `300s`；从其他类型切走再切回应保留已设值 | 前端进入负载均衡默认 `300s`，切换类型保留 interval（切走时备份/恢复）；`DefaultLoadBalanceInterval = "300s"`，空值回落 300s |
| `GET /api/openbox/groups` `types` 顺序 | 参考 | 顺序不一致 | `["selector","urltest","failover","loadbalance"]` | `backend/internal/nodegroups/service.go` 对齐 526 顺序 |

## 关键实现

- `panel/src/api/openbox.ts`：`OpenboxFailoverLane` 增加动态页签字段（`mode/keywordMode/keywords/excludeKeywordMode/excludeKeywords/subscriptionIds/subscriptionId`）。
- `panel/src/components/subscription/NodeGroupsPanel.vue`：故障转移工具栏布局、动态/静态目标切换与关键词/排除/订阅范围编辑、动态命中预览与页签计数、类型切换备份恢复 interval、默认负载均衡间隔 300s、保存校验按 526 非空页签规则；保存时用 `cloneLane` 保留动态字段。
- `core/internal/groups/group.go`：`Lane` 增加动态字段；`normalizeLanes` 按 526 仅保留 `mode=="dynamic"`、keyword/excludeKeywordMode 仅 `"and"`、非空关键词/排除项、`subscriptionIds` 数组规则与旧 `subscriptionId` 兼容；`DefaultLoadBalanceInterval="300s"`。
- `core/internal/groups/emit.go`：抽出 `matchDynamic`；先算故障转移动态 lane 并追加边，再算普通动态组；`emitFailover` 动态 lane 用实算 `resolvedLanes` 作为 members/valid；父 selector refs 去重并追加 rejectTag、default 首个 ref 或 reject。
- `core/internal/groups/dynamic_lanes_test.go`：新增规范化、动态/静态混合生成、链式代理保留与成环排除、legacy scope/空值用例；更新既有 120s→300s 测试预期。
- `backend/internal/nodegroups/service.go`：`Types` 顺序改为 526。

## 本地验证

- `core`: `go test ./...` 全通过；`gofmt` 已格式化。
- `backend`: `go test ./internal/nodegroups ./internal/api/groups` 通过；`internal/mihomo` 在 Windows 的既有路径/权限失败保持原状（STATUS 已记录，与本次改动无关）。
- `panel`: `vue-tsc --build --force` 无错误；`npm run build` 成功（635 个 `.gz`）。

## 真机验证与恢复（证据在 `E:/tmp/groups-verify`、`E:/tmp/groups-put-result.json`）

- API 基线：两机 GET groups 均 1 订阅 18 节点 4 组；临时构建版本 `types` 顺序 `selector,urltest,failover,loadbalance`。
- UI 对照（`.5` 526 / `.6` 临时新 panel）：四项文案与值一致；`urltestInit=300`，设 `123` 后切 `failover` 再回 `urltest` 仍 `123`，切 `loadbalance` 默认 `300`。故障转移弹窗页签栏顶部、动态/静态切换在 y=335、名称输入框位置/尺寸一致（`ui-5.json`/`ui-6.json`）。主用切动态命中 18、页签「主用 · 18」；输入关键词「香港HKT03」→命中 1、标签 1 个；切备用1动态→「备用1 · 18」；保存临时组成功，两机保存的 lane 结构一致（含 `mode:"dynamic"`、`members:[]`、关键词）。两机截图 `failover-dynamic-5.png`/`failover-dynamic-6.png` 目视布局一致（`.5` 多「业务优选」为既有例外 C）。
- API PUT 对照（`verify_groups_put.mjs`/`groups-put-result.json`）：两机 GET→追加临时故障转移组 `tmp-dyn-groups-526`（l1 动态全节点、l2 动态关键词+订阅范围、l3 静态单节点）→PUT 200；规范化后的 lane 字段一致；PUT 恢复基线后 GET 与 org 相等、`pendingRestart.pending=false`。
- sing-box 配置对照（两机临时切 sing-box，`config-sing-box.json`）：两机落盘 `outbounds` 完全一致（`config equal? true`）：`__fo:tmp-dyn-groups-526:l1` 为 urltest 18 节点 `interval:"300s"` `tolerance:100`；父 selector `outbounds=["__fo:...:l1","🇭🇰香港HKT03","拒绝"]`、`default="__fo:...:l1"`；l2/l3 单节点为 single。
- mihomo 配置对照（两机临时切 mihomo，`config-mihomo.json`）：`__fo:tmp-dyn-groups-526:l1` url-test 18 代理与父 select `["__fo:...:l1","🇭🇰香港HKT03","REJECT"]` 一致。存在测前基线即有的既有差异（非本轮引入）：`.5` 子组含 `"timeout":5000`、`openbox.business_preference:null`，`.6` 基线 `所有-自动` 组同样没有这两字段（业务优选为既有例外 C；`timeout` 差异已记录待后续单独核对，不影响本轮动态 lane 成员/父组结构一致）。
- 测后基线恢复：`.5` 从测前备份恢复 `data/etc`，sing-box 运行、subs 1/nodes 18/groups 4、`pending=false`、config/mihomo md5 `98aaf618…`/`43020923…`，面板/核心二进制未变；`.6` 从测前整机备份恢复原 v1.1.570 `bin/openbox-panel`（sha256 `69b3d96a…`）、`bin/openbox-core`（`33534576…`）、`panel/dist`（index `2605bcfd…`）、`data`、`etc`、`meta.json`，mihomo 运行、subs 1/nodes 18/groups 4、`pending=false`、config/mihomo md5 `fd634582…`/`7b70f81e…`；两机 `/tmp/groups-*` 临时文件已清理，临时组已清除。

## 未改动/边界

- 未改 `uninstall.sh` 与例外 F，未触碰 A~H 例外；未恢复 mihomo 既有 `timeout` 差异（本轮只对齐添加分组四项/故障转移页签/负载均衡默认间隔）。未提交 `backend/internal/nodequality/tmp_verify5_test.go`。


## Release 验证（v1.1.573）

- 发布：tag `v1.1.573` → `0aa73876838232b7d034e21636d809871bc08fe5`；Release `v1.1.573`（2026-12-28T19:15:36Z，draft=false、prerelease=false，30 资产全部 uploaded，`release-notes.md` 与正文一致）。包内 `meta.json`：`version=v1.1.573`、`sourceCommit=0aa73876…`、`builtAt=2026-12-28T19:10:54Z`、`openbox-core=ecba53d8…`、sing-box `1.14.4-openbox-72`、Mihomo `v1.19.34-openbox.33`、规则库 `0683769f…de38`。
- 资产（`E:/tmp/release573/all`）：30/30 大小与 API 一致、下载 HTTP 200；13 个 `.sha256` 校验全 OK，`SHA256SUMS` 双架构两条 OK；`update.sh` `653c0b0b…`/`install.sh` `cd8e3f21…`/`uninstall.sh` `7323d86d…` 与 tag 树内一致；x64 apk `fa7d9c5e…`（`.6` 安装用 apk 同值）。
- `.6` 真机（Release x64 apk 安装，apk DB `open-box 1.1.573-r0 x86_64`）：`/api/openbox/update/check` → `current=v1.1.573, latest=v1.1.573, hasUpdate=false`；headless Edge「设置→分组→添加分组」四项 `option` 与 `.5`（526）逐项一致（`selector` 手动选择 / `urltest` 自动优选 / `failover` 故障转移 / `loadbalance` 负载均衡，默认 300/100；`E:/tmp/release573/ui-573.json`）；发布 dist `SubscriptionsPage-Dk7J4lEB.js`（sha256 `50f3cfb7…`）option 顺序 selector→urltest→failover→loadbalance，含 `excludeKeywordMode`。
- Release 行为（`E:/tmp/release573/verify.json`）：PUT 临时故障转移组 `tmp-rel573-dyn` 200，动态 lane 保存 `mode:"dynamic"`、`excludeKeywords:["__no_such_node_573__"]`、`subscriptionIds` 1 项；mihomo 落盘 `__fo:tmp-rel573-dyn:l1` 为 18 代理 url-test（interval 300、tolerance 100），父 select `["__fo:tmp-rel573-dyn:l1","🇭🇰香港HKT03","REJECT"]`；还原后 groups 与基线相等、`pending=false`、mihomo 运行、1 订阅 18 节点 4 组。`.5` 未改，`.6` 保持 v1.1.573 发布版基线。

- CI：docs 提交 `8cba5777` 的 Backend push run `52429882305` 三 job（Test / Build (amd64) / Build (arm64)）全 success（2026-12-29T02:02:20Z→02:15:44Z）。
