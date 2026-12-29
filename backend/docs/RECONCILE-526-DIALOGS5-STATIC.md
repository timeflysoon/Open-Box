# 526 设置页五组弹窗对齐：静态预检表（462 / main / 526）

日期：2026-12-29
范围：设置页的 5 组弹窗：出站节点（添加/修改分组）、目标分流（添加目标分流/修改前置自定义分流）、终端分流（添加终端规则）、链式代理（添加链式代理）、共享网络（添加服务器）。
口径：462 为 `E:/Projects/ref-v0.1.462/panel/server/**` 明文；main 为当前 `panel/src/**` + `backend/**`（开工基线 `44ac50bd`）；526 为 `.5`（192.168.2.5，v0.1.526）运行态及 526 dist 分块。
三语静态预检：`python panel/scripts/verify-i18n.py --upstream E:/tmp/up526-i18n` 通过（zh/zh-TW/en 各 2793 键，上游各 2876 键；差集仅为既有例外键）。本轮未新增三语键，全部复用 526 已有键。

## 1. 静态预检表（开工前，未改代码/未测）

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| 1 出站节点·添加分组：基本信息/类型 | `api/groups.mjs:22` `validateFailoverGroup`、`:83` `registerGroupRoutes`、`:139` expectedStatus；`api/profile.mjs:52` `validateProfilePatch` | `NodeGroupsPanel.vue:175-447`：图标/图标比例/名称/类型（selector、urltest、failover、loadbalance）、自定义测速 URL、可接受状态码、带宽择优；故障转移参数收进子弹窗 | 526 `SubscriptionsPage` 中 `NodeGroupsPanel`：图标/比例/名称/四类型；`groupCustomTestUrl`/`groupTestUrl`/`groupExpectedStatus`；526 多 `businessPreference` 开关，属例外 C，main 不补 | 打开弹窗默认图标/比例/名称/类型与占位符；四类型下拉顺序与切换后显示项；图标选择/清空/国家与品牌搜索；自定义测速 URL 折叠、URL 与状态码输入；带宽择优切换及帮助入口（不重建业务优选） |
| 2 出站节点·添加/修改分组：故障转移/成员区 | `api/groups.mjs:22-75` `validateFailoverGroup`（主备页签、间隔、容差、超时、回切）；`engine/user-groups.mjs` `normalizeGroups`/`FAILOVER_*`；动态组按 `subscriptionIds`/关键词 | `NodeGroupsPanel.vue:350-825`：主备页签拖拽/新增（最多3）/删除，页签图标/名/自动手动模式；动态/静态切换、订阅范围、包含/排除关键词及 AND/OR、已选/可选穿梭框与过滤；`830-940` 故障转移参数弹窗（间隔/容差/超时/回切/恢复默认）；`960-1070` 切类型确认、删除确认；`1021-1140` 自动建组 | 526 `SubscriptionsPage` 同为关键词 OR/AND、订阅范围、穿梭框、页签模式/排序/删除、参数弹窗、恢复默认；容差受带宽择优禁用并显示提示 | 动态关键词 OR/AND、排除关键词弹窗、订阅范围含“链式代理”；静态穿梭框过滤/全选/左右移/计数；故障转移页签排序、最多 3 个、单页签自动/手动校验、无有效节点提示；间隔 5-86400 秒、容差/超时/回切数值与恢复默认；切换 failover 时的成员拦截/确认框 |
| 3 出站节点·修改分组：回填与保存 | 同 `api/groups.mjs:83`（全量 PUT，校验后落库并重算）；`engine/user-groups.mjs` 归一化；删除/改名引用迁移 | `NodeGroupsPanel.vue:114-173` 内置直连/拒绝仅改名/图标/比例；`175-825` 普通组回填全部字段；`1980-2070` 保存校验与 PUT；`987-1015` 删除确认；`2037` 恢复默认 `window.confirm` | 526 内置组弹窗 `20073` 起编辑标题复用普通弹窗，删除确认、恢复默认；保存后刷新列表与节点组接口 | 编辑回填名称/图标/比例/类型/模式/关键词/订阅范围/成员/故障转移页签与参数/测速 URL/状态码/带宽；内置组只读字段与禁删状态；类型切换确认；保存、取消、删除、恢复默认后列表/接口回读；重名/非法名称/非法参数提示 |
| 4 目标分流·添加目标分流 | `api/profile.mjs:52` `validateProfilePatch`、`:251` routing.policies 校验、`:378` `validatePolicies`、`:341` `validateCustomPolicy`；`engine/routing.mjs` 规则校验 | `RoutingPoliciesCard.vue:317-874`：图标/比例/名称；解锁条件（开关、or/and、平台多选、Netflix 子项、排程摘要）；规则行拖动/类型/GeoRuleValue/RuleUrlValue/TagInput/备注/删除/格式化；9 种类型见 `1191-1244`；`1976-2075` 保存校验 | 526 `RoutingPage` 的 `RoutingPoliciesCard`：图标/名称、`unlockMatchToggle`/模式/选择器/搜索/Netflix 子菜单、规则行类型与备注、保存校验；键集与 main 对齐 | 打开弹窗默认字段；解锁开关与 or/and、帮助弹窗、平台搜索/多选/Netflix 子项、禁用态；规则行类型下拉 9 项（含老 ruleset 兼容）、添加/删除/拖动/格式化/备注长度、geosite/geoip 详情、ruleUrl 抓取；只填名称/非法名称/重名/规则集非法字符/端口格式提示；保存后 profile 回读 |
| 5 目标分流·修改前置自定义分流 | `api/profile.mjs:341-376` `validateCustomPolicy`（自定义页签、出口必填、规则类型/端口/规则集名校验）；`:52` routing.custom | `RoutingPoliciesCard.vue:317-874` 同一弹窗 `editingCustom` 分支：无站点集解锁区；`657-712` 页签拖动/新增/删除；`830-850` 当前页签出口选择；规则行含备注；`1999-2045` 按页签组织保存、出口必填/规则集/端口校验 | 526 同类 `routingCustomEditTitle`/`routingCustomOutboundTabs`/`routingCustomExitLabel`/`routingCustomExitGroupHint`/`routingCustomRulesHint`/`routingCustomDeleteTab*`；页签与每行规则结构同 main | 编辑回填名称/图标/自定义页签顺序与出口/每页规则/备注；新增页签、切换出口、同出口合并、删除页签确认；无出口/空规则/非法端口/非法规则集名/规则集 URL 校验；保存与取消前后 profile/列表摘要；确认不出现站点集解锁区 |
| 6 终端分流·添加终端规则 | `api/profile.mjs:261-298` `validateClientRoutes`（名称、IP/CIDR、MAC、模式、出口、自定义 DNS）；`engine/client-routes.mjs` 归一化 | `ClientRouteEditDialog.vue:1-384`：名称；IP/MAC 分段页签与 TagInput；已知终端下拉；模式 route/bypass/admit + 说明；出口 OutboundPicker；自定义 DNS 折叠 `CustomDnsFields`；提交前 commit 未回车标签；`353-383` 校验 | 526 `ClientRouteEditDialog` 键集/选项/默认值与 main 完全一致（route/bypass/admit、ip/mac、已知终端、DNS 折叠、校验与 emit 形状） | 打开默认 ip/route/空列表；输入/粘贴 IP、CIDR、MAC、空值/非法值提示；已知终端搜索、加入去重、已选勾选；切 MAC 只显示有 MAC 项；三模式说明/隐藏出口与 DNS；出口必填、自定义 DNS 校验；取消/保存 payload 与 profile 回读 |
| 7 链式代理·添加链式代理 | `engine/chain-proxy.mjs:74` `validateChainProxies`、`:99` `normalizeChainProxies`；`api/profile.mjs:174`、`:469` `chainNameClash`；禁止自引用/环路/重名 | `ChainProxyManager.vue:144-346`：名称（maxlength 64）；链接/字段两模式；HTTP/HTTPS/SOCKS5 协议标签；链接文本域与字段 host/port/username/password；上游 OutboundPicker；自定义 DNS 折叠；延迟测试/出口 IP 详情；`587-670` 链接解析/拼接/校验/保存 | 526 `ChainProxyEditDialog` 同为 link/fields、http/https/socks5、host/port/user/pass、上游选择、DNS 折叠、测速/IP 详情；`chainProxyAddTitle` 同名 | 新建默认模式（字段）与协议；链接粘贴/简写解析与切换字段回填；非法链接/缺主机/端口/上游/自引用/重名提示；上游列表不含自己且含节点组/其他链；DNS 折叠校验（例外 G 单条）；测速成功/失败/出口 IP 链接；取消/保存与 profile 回读 |
| 8 共享网络·添加服务器 | `api/profile.mjs:300-340` `validateServers`；`api/servers.mjs:33` `checkServerPort` | `ServerEditDialog.vue:1-743`：名称；5 协议选择；地址/端口；SS 方法 4 项；VLESS/TUIC UUID 生成；SOCKS5/HTTP 可选用户名密码；密码/混淆显示与生成；VLESS TLS；协议提示；出口选择；分享链接与二维码；`649-741` 提交校验+端口检查 | 526 `ServerEditDialog`：5 协议、4 种 SS 方法、默认端口、字段显隐/生成/脱敏、出口选择、分享链接/二维码、端口检查与校验完全同构 | 打开默认值（协议/端口/地址/随机密码/UUID/TLS）；切换 5 协议后的字段显隐、默认端口与密码格式；SS 方法切换；VLESS/TUIC UUID 生成、VLESS TLS、mixed 用户密码成对、Hysteria2 混淆与清除；出口选择；分享链接脱敏/揭示/复制与二维码；端口 0/65536/已用/保留/监听提示；保存 payload/编辑回填与 profile 回读 |
| 9 以上弹窗的后端校验/持久化/接口 | `api/groups.mjs:83`、`api/profile.mjs:52/108/173/251/341/378/261/300`、`api/servers.mjs:33`、`api/chain-proxy.mjs`；`engine/user-groups.mjs`、`engine/chain-proxy.mjs`、`engine/routing.mjs` | `backend/internal/profile/{validate,chain_validate,clientroutes,serverservers,routing_validate}.go`、`internal/api/groups`、`internal/api/servers/servers.go:96`、`internal/api/failover`、`internal/nodegroups`；前端 API `panel/src/api/openbox.ts` | 526 后端为闭源 Go，按 `.5` 运行态核对：保存成功/失败状态码、错误 message、GET/PUT profile 与 groups/servers 端口检查响应；预期与 main 现有一致，若有差异按 `.5` 行为修 | 新建/修改/删除临时记录时两机响应键/类型/错误文案；非法名称/重名/非法端口/非法 IP/MAC/环路上游；分享链接/密码脱敏与 reveal；保存后 `.5/.6` 接口回读；测试后恢复设备档案 |
| 10 三语、双内核、响应式与例外 | 462 三语文案；内核无关弹窗；例外 A~H 口径 | main 三语 `zh/en/zh-tw` 键集已通过 `verify-i18n.py`；弹窗使用 shared DialogWrapper/OutboundPicker/TagInput | 526 三语同键同值；sing-box/mihomo 切换不影响这些弹窗的选项与校验；例外 C 业务优选、D 下载卡、B 链式空态、G 单 DNS 保持 main 约定 | 三语下 5 组弹窗标题/标签/占位/提示/按钮/错误逐项对照；sing-box 与 mihomo 下各弹窗打开/字段/选项/保存提示对照；确认 A~H 未回退 |

预检结论：这 5 组弹窗的后端校验/接口按 462/526 已对齐，本轮预计只需处理前端字段/交互的 526 增量；`businessPreference`（例外 C）不补，「添加 DNS」（例外 G）不加。

## 2. 真机对照结果与修复记录（2026-12-29）

### 2.1 发现并修复的差异（仅前端，4 个文件）

1. `panel/src/components/subscription/NodeGroupsPanel.vue`
   - 添加/修改分组「可接受状态码」由普通 `input` 改为 526 的 `TagInput`：分隔符 `EXPECTED_STATUS_SEPARATOR = /[/,，\r\n]+/`，回填时拆分、输入时即时拆 tags、更新时 `join('/')`、保存前 `commit()` 收尾未回车内容；并补 `:for` 标签关联。
   - 添加分组帮助按钮补 `aria-haspopup="dialog"` 与 `:aria-label="$t('bandwidthHelpTitle')"`（英文环境与 526 一致为 `Node scoring`）。
   - 故障转移下「节点评分」开关按 526 置灰规则实现：`bandwidthToggleDisabled = isFailover && !anyAutoLaneMulti`，禁用时显示为未选中、不可操作；保存故障转移组且没有「自动且多有效节点」页签时显式写 `bandwidth: false`。
   - 动态组/静态组页签补 `aria-selected`。
2. `panel/src/components/routing/RoutingPoliciesCard.vue`
   - `NOTE_MAX` 40 → 60（备注 `maxlength` 对齐 526）。
   - 规则行 `TagInput` 补 `:label="$t(placeholderKey(rule.type))"`，使输入框 `aria-label` 与 526 一致。
   - 「格式化」按钮不再按 `v-if` 隐藏，所有规则行都渲染，`canFormatRule(type)` 为假时置 `disabled`（对齐 526 端口等行显示灰色按钮）。
   - 前置自定义页签按钮补 `:aria-label`（出口名 / 未选择出口）；解锁能力 OR/AND tablist 补 `v-segmented`，与 526 分段高亮层一致。
3. `panel/src/components/subscription/ChainProxyManager.vue`
   - 移除名称输入框的 `maxlength="64"`（526 无该属性；main 后端仍保留 64 字符校验）。
   - 展开的自定义 DNS 面板补「自定义 DNS」标题（只加标题，不加「添加 DNS」按钮；符合例外 G）。
4. `panel/src/components/clients/ClientRouteEditDialog.vue`
   - 展开的自定义 DNS 面板补「自定义 DNS」标题（同上，不加「添加 DNS」按钮）。

后端无改动；未触碰例外 A~H。

### 2.2 真机对照证据

- 脚本：`E:/tmp/dialogs5_snapshot.mjs`（三语弹窗字段快照）、`E:/tmp/dialogs5_behavior.mjs`（24 步交互：类型切换/帮助/参数弹窗/解锁选择/添加规则/终端 DNS 与 MAC/链式链接/共享网络 5 协议）、`E:/tmp/dialogs5_deep.mjs`（状态码标签交互、故障转移参数弹窗、编辑回填）、`E:/tmp/custom_edit.mjs`（前置自定义弹窗：编辑/加规则/加页签）。
- zh-CN：修复后 `.6` 与 `.5` 的 24 步行为快照输入元数据/按钮/标签/弹窗文本全部一致；仅差异是动态节点列表截断片段，以及例外 C（业务优选）与 G（添加 DNS）。5 组弹窗 7 个 tab 快照 inputs/buttons 一致（仅例外 C/G）。
- 状态码交互：`.5`/`.6` 输入 `204/206, 300-399` 均即时生成 tags `204`、`206`，pending 为 ` 300-399`；回车后均生成 `300-399` tag。`.6` 在 pending 未回车时保存，接口回读 `expectedStatus: "204/300-399"`，与 526 拆分/合并规则一致；测试后 groups 已恢复原样（GET 对比相等）。
- 故障转移：`.5`/`.6` 选「故障转移」后节点评分开关均 `disabled=true` 且显示未选中；参数设定弹窗字段（检测间隔 300、容差 100 禁用、超时 5、恢复等待 60、主用恢复后切回 true、按钮取消/确定）完全一致；切回/测后恢复。
- 前置自定义：把 `.5` 的 `routing.custom`（自定义，端口 8443 → 所有-手动）临时注入 `.6` 后，编辑/添加规则/添加页签三个状态 `.6` 的文本、输入框（含 aria/label/maxlength）、按钮（含 disabled）、下拉、标签与 `.5` 完全一致（`.6` CSS class 仅顺序差异，计算样式相同）；测后 `.6` 的 profile JSON 与测试前逐字段相等（`routing.custom` 已恢复不存在），groups 与测试前相等。
- 三语：`.5`/`.6` zh-CN、zh-TW、en-US 的 5 组弹窗快照 field 元数据全部一致，文案差集仅例外 C/G 与动态节点/设备值。
- 双内核：两机切到 mihomo 后（`kernel=sing-box`→`mihomo`→切回），zh-CN 快照除自定义数据缺失外其余 6 个 tab 一致；`routing.custom` 临时注入后 custom 编辑/加规则/加页签三态与 `.5` 完全一致。两机均切回 sing-box，最终 `running=true`、`pendingRestart=false`。
- 本地校验：`vue-tsc --build --force` 通过；`vite build` 通过（635 个 `.gz`）；`verify-i18n.py --upstream E:/tmp/up526-i18n` 通过（2793 键）。本轮仅前端改动，未新增后端测试；无前端单测运行器，以真机 DOM/保存回读 + 类型检查/构建覆盖。
- 清理：`.6` 部署的是本轮最终 dist；`.5`/`.6` 临时 profile/groups 修改均已恢复；`.6` 测试前 profile 与 groups 逐字段对比相等；`.6` `routing.custom` 不存在；两机最终 sing-box running、`pending=false`。
