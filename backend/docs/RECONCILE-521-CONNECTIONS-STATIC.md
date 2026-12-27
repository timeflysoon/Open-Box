# v0.1.521 `/connections` WebSocket 接入广播复用：静态预检表

范围：v0.1.521 性能项「`/connections` WebSocket 接入广播复用」（附带上游同机制覆盖的 `/memory`、`/traffic`；`/logs` 不参与）。
证据口径：`462` 为 `E:/Projects/ref-v0.1.462/panel/server/index.mjs` 明文；`main` 为本次修改前 HEAD `fcd81287`；`526` 为本地 `E:/tmp/up526-panel-bin`（sha256 与 `.5` 运行二进制一致 `b570b1f4…c43aab`）反汇编 `E:/Claude/dis526-broadcast.txt` 与 `.5` 运行态。真机结果见文末。

| 项目 | 462 行为（文件 / 函数） | main 现状（修改前） | 526 行为 | 需要测的格子 & 真机结论 |
|---|---|---|---|---|
| 升级入口与路径 | `panel/server/index.mjs:375` upgrade 处理：`/api/controller-ws` 认证后，`/connections`、`/logs`（无 `targetBase`）走 `My`（`index.mjs:7`）逐连接 raw HTTP Upgrade 转发到内核；其余（`/memory`、`/traffic` 等）走 `ws` 库逐连接转发 | `backend/internal/controllerproxy/controllerproxy.go` `Handler.WS()` 每个请求 `httputil.ReverseProxy` 直连内核 `/connections`、`/memory`、`/traffic`、`/logs`；无复用/房间概念；`backend/internal/api/controller/controller.go` 挂 `/api/controller-ws/` | `proxy.ServeWS`：路径精确为 `/connections`/`/memory`/`/traffic` 且 `canUseSharedBroadcastWS` 通过时走 `normalizeSharedBroadcastWSURL`→`serveSharedBroadcastWS`；`/logs` 与不合格握手仍走原路径；Cookie 分支与 API Key 分支同样判断 | 通过：`.5` 与 `.6` 最终构建 2 客户端同时连 `/connections`、`/memory`、`/traffic` 均只新增 1 条内核连接，`/logs` 新增 2 条；3 客户端 `/connections` 仍 1 条 |
| 握手资格 `canUseSharedBroadcastWS` | `My` 要求 GET、Upgrade=websocket、Sec-WebSocket-Version=13、Key、无 `Sec-WebSocket-Protocol`；不检查 Extensions | 当前无此函数，所有合法 Upgrade 都直连 | `canUseSharedBroadcastWS` 0x10bb8e0：GET、`Upgrade` 含 `websocket` 不区分大小写、`Sec-WebSocket-Version=="13"`、`Sec-WebSocket-Key` 非空、无子协议、`Sec-WebSocket-Extensions` 每项去空白/参数后仅允许 `permessage-deflate`（其余扩展判 false） | 通过：`.5`/`.6` 子协议 2 条直连；子协议+permessage-deflate 2 条；permessage-deflate（含参数/多项）1 条共享；未知扩展或允许+未知混合 2 条直连；`/logs` 2 条 |
| 房间键与查询参数 | 462 每个请求 URL 原样转发（含 query），每客户端一条上游连接 | main 反向代理原样传 query（`token` 被外壳剥离后由后端补内核 secret） | `normalizeSharedBroadcastWSURL` 0x10bbc60：只接受上述三个路径；`sortedQueryKeys` 遍历 query，认证键（`isStrippedWSAuthQueryKey`：`token`/`apikey`/`api_key`/`secret`/`targetbase`，大小写不敏感）丢弃；仅 `/connections` 取首个 `interval`，经 `normalizeAllowedConnectionsInterval` 白名单 `500/1000/1500/2000/3000/5000/10000`，合法则保留 `interval`，非法则省略（并入无参房间）；重复键取首个；其他 query 丢弃；`/memory`、`/traffic` 忽略全部 query；规范 URL 作房间键/上游 URL | 通过：`.5`/`.6` 同结果——`interval=1000/1500/2000/3000/5000/10000` 共享且与 plain 分开（2 条）；`interval=999/10001` 与 plain 合并（1 条）；`interval=1000+plain` 2 条；重复 `interval=1000&interval=2000` 与 `interval=1000` 合并、与 plain 分开；`foo=bar`/`token=evil` 与 plain 合并；`memory`/`traffic` 忽略 `interval`/其他 query 与 plain 合并 |
| 房间生命周期与广播 | 无房间；每个客户端独占上游 WS | 无房间 | `ControllerProxy` 锁 + `map[string]*wsBroadcastRoom`；`subscribeBroadcastRoom` 同 key 复用、无则新建并 `go run`；`wsBroadcastRoom.run` 单条上游连接读帧→`broadcast`；`unsubscribeBroadcastRoom`/`closeRoom` 引用清零关闭上游并从 map 删除；新订阅者距最近帧 ≤2s（`0x77359400` ns）补发最近帧；帧保留 text/binary 类型；写帧有 5s watchdog | 通过：`.5`/`.6` 2 客户端共享一条上游；首帧/新加入者补发最近帧 20~32ms；断开一端后另一端继续收帧且上游仍 1 条；全部断开后内核连接回到基线；重连新建 1 条；`.5`/`.6` 帧类型/数量/内容一致 |
| 上游失败/关闭 | 每个客户端直连各自失败 | 每个客户端各自收到 502 或断开 | `wsBroadcastRoom.run` 上游 dial/read 失败日志 `[controller-ws] upstream dial failed (%s): %s`、`[controller-ws] upstream read closed (%s): %s`，URL 中 secret 以 `[REDACTED]` 脱敏；已有会话在上游读关闭时以 close 1001 `upstream closed` 结束；目标不可达时新握手先成功再以 close 1011 `upstream unavailable` 结束；房间清掉，恢复后重连新建 | 通过：`.5`/`.6` 停内核后两个已有客户端均收到最后文本帧 + close 1001 `upstream closed`；停内核期间新客户端 close 1011 `upstream unavailable`；`logread` 两类日志格式/脱敏一致；重启内核后新连接恢复收帧；health 200 |
| 认证与权限 | 462 全站会话；`/connections`、`/logs` 特殊 raw 转发 | `apikeys.Require`/`auth.Require` 在 WS 握手前校验 Cookie 或 Bearer API Key；控制前缀无自身登录；WS 只允许同源 Origin（`sameOrigin`） | 526 共享分支同时用于 Cookie 与 API Key；API Key scope 真机矩阵：`/connections`→`connections:read`，`/memory`、`/traffic`→`overview:read`，`/logs`→`logs:read`；未认证 401；scope 不足 403 | 通过：`.6` 已补齐 controller-ws scope 矩阵并与 `.5` 五组模块矩阵逐项一致；`X-API-Key` 与 `Authorization: Bearer` 均共享；未认证 401；临时 API Key 测后删除（两机列表 0）；仅连接 scope 访问 memory/logs 403、仅 overview 访问 traffic 101/connections 403 |
| 同源 Origin（差异说明） | 462 无同源检查（走会话） | main 既有安全加固：异源 Origin 在 `sameOrigin` 返回 403；`.6` 基线同样 403 | `.5` 526 实测异源 Origin 也返回 101 并加入共享房间（未拦截） | 保持 main 既有 403（不改弱既有安全线；属 526 未做而同源原本已登记的 main 加固，不在本项恢复范围） |
| 前端 / 三语 / 接口 | 前端 `createWebSocket` 无子协议/参数 | `panel/src/api/index.ts:267` `createWebSocket` 对 connections/memory/traffic 不传 query/子协议；`fetchLogsAPI` 才传参数；三语无新增 | 526 后端内部优化，不改 HTTP/WS 路由、不改前端构建产物、不新增三语键 | 通过：`verify-i18n.py` 输出三语各 2793 键；`git diff` 无 `panel/src`/`panel/dist`；`.5` dist `runtime-streams` 调用 `connections`/`memory`/`traffic` 无参数与 main 一致 |

## 526 反汇编依据（本地 `E:/tmp/up526-panel-bin`，`E:/Claude/dis526.py`）

- `proxy.canUseSharedBroadcastWS` 0x10bb8e0：请求方法/Upgrade/Version/Key/子协议/Extensions 资格判断。
- `proxy.normalizeAllowedConnectionsInterval` 0x10bbb80：字符串白名单 `500`、`1000`、`1500`、`2000`、`3000`、`5000`、`10000`。
- `proxy.normalizeSharedBroadcastWSURL` 0x10bbc60：只接受三路径；认证 query 键白名单来自 `isStrippedWSAuthQueryKey` 0x10ba020（`token`/`apikey`/`api_key`/`secret`/`targetbase`）；其他 query 丢弃。
- `proxy.(*ControllerProxy).subscribeBroadcastRoom` 0x10bc460、`unsubscribeBroadcastRoom` 0x10bca40、`(*wsBroadcastRoom).run/closeRoom/broadcast` 0x10bd0c0/0x10bcc00/0x10bce00、`serveSharedBroadcastWS` 0x10bd880；最近帧 2s 窗口 `0x77359400` ns；关闭状态 1001 `upstream closed` / 1011 `upstream unavailable`。
- `proxy.redactWSQuerySecrets` 0x10ba3e0 与日志格式串 `[controller-ws] upstream dial failed (%s): %s` / `[controller-ws] upstream read closed (%s): %s`。
- 526 二进制包含 `github.com/coder/websocket` v1.8.14；main 引入同版本。

## main 实现落点

- `backend/internal/controllerproxy/broadcast.go`：`canUseSharedBroadcastWS`、`normalizeSharedBroadcastWSURL`、房间 map/引用计数、单上游广播、2s 最近帧补发、关闭码 1001/1011、日志脱敏、5s 写超时、4MiB 读上限。
- `backend/internal/controllerproxy/controllerproxy.go`：`Handler` 增加 `broadcastMu/broadcastRooms`，`Handler.WS()` 在解析目标后对合格共享请求走 `serveSharedBroadcastWS`，其余原 `ReverseProxy`；不改变 REST/登录/路由。
- `backend/internal/apikeys/auth.go`：`/api/controller-ws/` scope 矩阵按 526 真机修正为 connections/memory/traffic/logs 四路径；新增 `controller_ws_scope_test.go`。
- `backend/go.mod`/`go.sum`：新增 `github.com/coder/websocket v1.8.14`（仅此依赖变更）。
- 前端源码/dist/三语/内核/HTTP 路由无改动；A~H 未触碰。
- 既有边界（未改）：526 的 `apiKeyWSRevocation` 会在 API Key 被撤销时主动关闭其现存 WS（反汇编 0x10bd5a0/0x10bd6a0），main 的 StreamRegistry 原本只跟踪订阅更新长轮询，控制器 WS 撤销属既有差异，不在本项广播复用范围；`.5` 异源 Origin 不拦截而 main 既有 403 安全加固保留。

## 真机验证结果（2026-12-27，`.5` v0.1.526 原版 vs `.6` 临时最终构建）

- 构建：Linux amd64/arm64 `go build -trimpath -ldflags "-s -w -X main.version=dev-521ws"`；`.6` 临时 `openbox-panel` sha256 `4df7ff30…6231`；`.5` 基线 `b570b1f4…c43aab`；`.6` 基线 `ee0d25ff…7913`。测后 `.6` 已恢复基线二进制（`ee0d25ff…`），`.5` 保持原二进制（`b570b1f4…`），两机 health 200、内核运行、API Key 列表 0；`.6` 备份 tar 与临时 binary 已删除。`.5` 未改档案/二进制，测试期间临时创建的两个 API Key 已删除。

### 内核连接集合差分（按 `/proc/net/tcp` 9095 监听端 ESTABLISHED socket inode 去重；两机各测 2 客户端并发）

| 场景 | `.5` 526 新增 | `.6` 临时构建新增 | 结论 |
|---|---:|---:|---|
| `/connections` x2 | 1 | 1 | 共享 |
| `/connections?interval=1000` x2 | 1 | 1 | 合法 interval 共享 |
| `/connections?interval=999` x2 / + plain | 1 / 1 | 1 / 1 | 非法 interval 并入无参房间 |
| `/connections?interval=1000` + plain | 2 | 2 | 合法 interval 独立房间 |
| `foo=bar` + plain / `token=evil` + plain | 1 / 1 | 1 / 1 | 其他/认证 query 丢弃 |
| 重复 `interval=1000&interval=2000` vs `interval=1000` / vs plain | 1 / 2 | 1 / 2 | 取首个 interval |
| 子协议 x2 / 子协议+permessage x2 | 2 / 2 | 2 / 2 | 不合格回退直连 |
| permessage-deflate（含参数）x2 | 1 | 1 | 合规扩展共享 |
| 自定义扩展 x2 / 允许+自定义 x2 | 2 / 2 | 2 / 2 | 未知扩展回退 |
| `/memory` x2 / `/traffic` x2 / `/logs` x2 | 1 / 1 / 2 | 1 / 1 / 2 | memory/traffic 共享，logs 不共享 |
| same-origin x2 | 1 | 1 | 共享 |
| 改前 `.6` 基线（`ee0d25ff…`）同场景 | — | 全部为 2（含 memory/traffic/connections） | 证实修复前逐客户端直连 |

- 补充 `interval=1500/2000/3000/5000/10000` 与非法 `10001`、`memory/traffic?interval=1000+plain` 在 `.5`/`.6` 均测得共享 1 条；`/Connections` 大小写路径 `.5` 101/1011 与 `.6` 404 差异为非前端使用路径。
- 生命周期（`.5` / `.6` 数据一致）：基线 5 → 2 客户端 `connections` 6（+1）；断开 1 个后仍 6 且剩余客户端持续收帧（帧间隔约 475ms）；新加入者 20~32ms 内收到最近帧；全部断开后回到 5；重连 6；末态 5。`.5` c2/c3 首帧 32/29ms，`.6` 20/29ms。>2s 不补发由单测（真实 sleep 2.12s）覆盖，真机上游帧间隔 <2s 无法自然老化。
- 上游失败（停/启 `/etc/init.d/openbox`，两机一致）：已有 2 客户端收到关闭内核前最后文本帧 + WS close 1001 `upstream closed`；停内核期间新客户端 close 1011 `upstream unavailable`；重启后新连接 26~33ms 收到帧；两机日志均出现 `[controller-ws] upstream read closed (ws://127.0.0.1:9095/connections?token=[REDACTED]): … EOF` 与 `[controller-ws] upstream dial failed (…token=[REDACTED]… connection refused)`，secret 未泄露。
- API Key（两机临时 key，测后删除）：仅 connections/overview 均可连并共享（1 条）；仅 connections 访问 connections 101、memory/traffic/logs 403；仅 overview 访问 memory/traffic 101、connections/logs 403；仅 logs 访问 logs 101、其余 403；`X-API-Key` 与 `Authorization: Bearer` 两种头一致；未认证 `/connections` 401。
- 证据文件：`E:/Claude/ob521ws/probe{5,6}_connset*.json`、`probe5_baseline.json`、`probe6_final_baseline.json`、`probe{5,6}_lifecycle.json`、`probe{5,6}_upstream.json`、`probe{5,6}_queries*.json`、`probe6_dup.json`、`probe{5,6}_apikey_ws.json`、`probe{5,6}_scope_matrix.json`、`go-test-all.log`；构建 `E:/Claude/ob521ws/build/openbox-panel-{amd64,arm64}`。

## 验证计划勾选

1. 本地：新增 `broadcast_test.go`、`controller_ws_scope_test.go`；`go vet ./...`、目标包 `go test`、全量 `go test ./...`（仅既有 Windows mihomo 路径/权限与 nsprobe 平台失败）、Linux amd64/arm64 构建、`verify-i18n.py` 通过。
2. 真机 `.5` 原版 vs `.6` 临时构建：上述连接集合/查询/握手/生命周期/失败/API Key/日志脱敏逐项完成；`.6` 已恢复基线，`.5` 未改。
3. 已更新 `STATUS.md`、`UPSTREAM-DIFF.md`，保存 `E:/Projects/0312-align-521-controller-ws-broadcast.patch`，提交推送并查 CI。
