# 526 更新检查/升级网络链路静态预检与真机记录

日期：2026-12-28
范围：LuCI「检查更新 / 立即更新」、面板「后端设置 → 检查更新 / 立即更新」、CLI `open-box check`
设备：`.6`（192.168.2.6，v1.1.563 + Mihomo，内核 mixed 入站 127.0.0.1:7891）；`.5` 保持 v0.1.526 未改。

## 1. 上游 526 对照

- `scripts/update.sh`：`E:/tmp/up526_update.sh`（从 v0.1.526 应用包取）sha256 `584840b2…f9083`，与 `git show upstream/main:scripts/update.sh` 一致。上游脚本明文定义 `BUILTIN_MIRRORS`（ghfast.top / gh-proxy.com / gh.llkk.cc）、`OPENBOX_FETCH_PROXY="http://127.0.0.1:7891"`、`OPENBOX_FETCH_NO_PROXY="localhost,127.0.0.1,::1"`；更新脚本/校验文件/安装包均按直连 + 内置镜像逐个来源取。
- 526 应用包内 `openwrt/luci/htdocs/luci-static/resources/view/openbox/main.js` 与本仓库当前文件仅差 1 处：`REPO` 为 `liandu2024/Open-Box`（本仓库 `timeflysoon/Open-Box`），其余逐字节一致（105230 -> 105231 B，sha256 `c3f61114…3bd3` vs `a77183ec…b2a`）。
- 526 面板二进制（`E:/tmp/up526-panel`，ELF stripped）此前反汇编确认：更新客户端优先走本机 `127.0.0.1:7891`、8 秒超时、内置三镜像、按 `releases/latest` 的 302 `Location` 或 `releases.atom` 取版本号。本仓库自研 Go 后端照此行为实现，而不是直连 `api.github.com` / 单次 `HEAD`。
- 本仓库 `scripts/update.sh` 与 526 的既有差异仅为有意例外 F/H、`REPO`、自研包根 `geodata/` 与组件清单缺失时直连复位；本次新增的网络重试与 `probing` 阶段不改变安装事务语义。

## 2. `.6` 现场根因（2026-12-28 实测）

- 系统直连 GitHub、内置镜像均超时或 TLS reset；走 Mihomo mixed 7891 时链路也会间歇性失败：GitHub `update.sh` URL 8 次中 3 次 TLS reset（rc=35，约 0.4–0.7s），5 次 200（0.69–1.20s）；ghfast.top 当前公共 DNS NXDOMAIN、gh.llkk.cc 实测无法建立连接，gh-proxy.com 可用但 `/releases/latest` 会返回 `Location: /#https://…`（不是 tag 地址），其 atom/API/附件可 200，偶发 TLS reset。
- 旧后端 `latestViaRedirect` 只单次 `HEAD https://github.com/.../releases/latest`，无内置镜像、无本机代理、无原子/API 兜底 -> 面板报「检查更新失败: 没能取到路由器最新版本号: Head … context deadline exceeded」；`Plan` 同一路线导致「失败：探测最新版失败：连不上发布服务器」。
- 旧 `update.sh` 虽然对直连 URL 走 7891，但只有单次尝试；镜像 URL 走裸连；`refresh_update_script` 在 `stage=starting` 中可能重试/超时 >20s，LuCI 的 20 秒 starting 看门狗据此误判「启动更新失败/无响应」。随后组件清单 404、`SHA256SUMS` / 安装包下载也同样因单次 TLS reset 失败。
- 旧 Go 更新流水线只认 `Plan` 选中的单一 `via`；即便探测走镜像成功，下载大文件仍会卡在慢镜像，没有换源与低速保护。

## 3. 改动清单

- `backend/internal/update/check.go`
  - 新 `liveSources`：`direct` 仅直连；`mirror` 仅镜像；`auto` 直连优先、再内置镜像（gh-proxy 排前，另含 `Checker.MirrorPrefix`）。检测到 7891 监听时所有来源走本机 mixed 入站。
  - 新 `latestFromSource`：GET `releases/latest`（不跟随跳转，取 302 Location 的 tag）→ 经镜像取 GitHub API `releases/latest`（兼容 gh-proxy 首页 302）→ `releases.atom` 排序取最大 tag；单来源 6s 上限；`latestLive` 直连失败后镜像并发抢答（避免串行多来源拖 60s，且不让旧缓存镜像抢在直连前返回旧版）。
  - `planLive`：真实环境按最新/指定 tag 生成 `openbox-<tag>-linux-<arch>.tar.gz` 与 `SHA256SUMS` 的固定地址，不再依赖限流的 `api.github.com`。
  - `Notes`：真实环境走同一直连/镜像/代理来源，API 被限流时从 `releases.atom` 的 `<content>` 转 Markdown，最后回退 `release-notes.md` 附件。
  - 测试接缝 `updateGitHubBase/updateAPIBase/localProxyProbe`，不影响生产默认值。
- `backend/internal/update/fetch.go`
  - `defaultDownloadClient` 尊重环境代理；`downloadClientForURL` 非本机地址且有 7891 时走本机 mixed 入站。
  - `open` 建连/TLS 失败原地重试 2 次（共 3 次），仍只对 200 响应进入解压。
  - `downloadVias` 给出直连优先、镜像依次回退的下载来源；`speedGuardReader` 在还有候选来源时，连续 10 秒低于 32KB/s 就放弃当前来源。
- `backend/internal/update/job.go`
  - 校验和清单、安装包都按 `downloadVias` 逐个来源尝试，校验失败/低速/来源错误都换下一个来源；成功后 `source/sourceLabel` 记录实际来源与 attempts。
  - `via=="direct"` 归一成直连显示。
- `scripts/update.sh`
  - `fetch_to_file` / `fetch_to_file_probe` / `fetch_to_stdout` / `download_with_progress` / `probe_content_length` / `resolve_latest_tag_from` / `router_release_text`：有 `OPENBOX_FETCH_PROXY` 时对任意来源（含镜像，镜像顺序改为 gh-proxy 优先）先走 7891 最多 6 次（间隔 1s，rc=60 立即失败），全失败再退回裸连一次；探测阶段连接超时从 5s 收紧到 3s，减少单次超时等待。
  - `refresh_update_script` 的获取脚本阶段写 `stage=probing`（选源探测），不写 `stage=starting`，避免 LuCI 20 秒看门狗把仍在重试的更新误判为「没启动」。
- `openwrt/bin/open-box`
  - 本机内核在监听时 `fetch` / `_ob_head_tag` 对所有 URL 走 7891 最多 2 次再裸连一次（镜像顺序 gh-proxy 优先）；探测连接超时 3s；与 `update.sh` 的 `OPENBOX_FETCH_PROXY` 逻辑一致，LuCI「检查更新」调用 `open-box check` 不再单次被 TLS reset 卡死。
- `.github/workflows/release-backend.yml`
  - Release 上传新增 `release-notes.md` 附件（上游同款，供 `Notes` 附件兜底）；不改构建产物与 SHA256SUMS 内容。

## 4. 本地验证

- `gofmt -l internal/update` 无输出；`go vet ./internal/update ./internal/api/update ./cmd/openbox-backend` 通过。
- 新增 `backend/internal/update/live_test.go`：直连 302 取 tag、直连 502 时镜像重试、atom 版本排序、7891 代理路由、planLive 资产地址、fetchLiveText 服务端错误重试、open 断连重试、Notes API/atom/附件兜底、downloadVias 顺序去重、speedGuardReader、直连下载 502 回退镜像（整条 pipeline 到提交前）。
- `go test -count=1 ./internal/update ./internal/api/update ./cmd/openbox-backend` 通过（13.6s / 2.0s / 7.9s）。全量 `go test ./...` 仅既有环境失败：`internal/mihomo TestShapeReaderErrors`（Windows 无规则集文件）与 `internal/nsprobe TestRunFailures/端口没人听`（Windows 连接拒绝文案），与本次改动无关。
- `sh -n scripts/update.sh`、`sh -n openwrt/bin/open-box`、`git diff --check` 通过；两脚本无 CRLF。

## 5. `.6` 真机验证（临时部署当前改动，测后恢复 v1.1.563 基线）

- 备份：`/tmp/openbox-upgradefix-backup.tar.gz`（60.2MB，含 `/opt/open-box`、`/etc/init.d/openbox*`、LuCI `/www` 与 rpcd/menu 文件），本地副本 `E:/tmp/baseline-563-6.tar.gz`，sha256 `5134eafd…0529`。
- 新面板二进制（临时 `v1.1.563` 构建 `ed656107…`）：登录后 `/api/openbox/update/check` 连续 6 次 200（0.25–0.54s），返回 `{"current":"v1.1.563","hasUpdate":true,"latest":"v1.1.564","via":"direct"}`；`/api/openbox/update/notes?latest=v1.1.564` 连续 3 次 200（0.24–0.56s）且 note 正文非空。
- 后端「立即更新」`POST /api/openbox/update/run {"channel":"auto"}`：0s probing → 1s 显示来源 `GitHub 直连` → 2s downloading → 10s verifying → 12s done，`/opt/open-box/meta.json` 变 `v1.1.564`（临时验证一次失败重启后再次验证通过；在直连超时场景，下载按 `downloadVias` 优先直连并可在慢镜像上启用低速换源）。
- LuCI 一键更新（直接执行 main.js 同款参数 `sh /opt/open-box/update.sh --detach --expect v1.1.564`）：
  - 正常刷新路径：t=0 starting，t=1 probing（正在获取最新升级脚本），t=2 probing（读取组件版本清单），t=21 downloading，t=47 extracting，t=50 committing，t=54 restarting_core，t=70 done，meta `v1.1.564`。
  - 跳过旧 v1.1.564 脚本自刷新（模拟新 release 自带新脚本）路径：t=1 probing，t=58 downloading，t=69 verifying，t=70 extracting，t=72 committing，t=76 restarting_core，t=93 done；日志出现 curl rc=35/56 但重试成功。两种路径均未超过 LuCI starting 20 秒看门狗（因为获取脚本阶段已是 `probing`）。
- 新 `open-box check`（临时部署）：连续 5 次 1–2s 返回 `latest=v1.1.564`。
- 测后两次从备份完整恢复 `/opt/open-box` 与外部 init/LuCI 文件，重启面板与内核；恢复后 sha256 `/opt/open-box/bin/openbox-panel=5f1dce01…`、`update.sh=af48656d…`，`meta.json version=v1.1.563`，面板 `stage=idle`、mihomo 运行、内核版本正常。`.5` 未改动。

## 6. 未覆盖 / 注意

- 旧 v1.1.563 自带的 `update.sh`/`open-box` 没有重试；发布 v1.1.565 后首次从旧版升级需要旧脚本先刷新到新版 `update.sh`（刷新是旧脚本的单次直连尝试，网络抖动时可能需重试；本机临时部署已验证新脚本本身可靠）。发布后需在 `.6` 再做一次真实 LuCI 升级确认，并观察 `release-notes.md` 附件进入 Release。
- 本轮未修改 `.5`；未改例外 A~H 语义与安装事务流程；未提交 `backend/internal/nodequality/tmp_verify5_test.go`。

## 2026-12-28 更新检查/升级发布 v1.1.565/v1.1.566 与 CLI 检查更新加速
- 已发布并校验 Release v1.1.565（bca896a4）与 v1.1.566（5f6ccb0a）：`update.sh`、`release-notes.md`、`SHA256SUMS`、双架构 tar 资产 HTTP 200，仓库 `update.sh` sha256 与 Release 一致（v1.1.566 `e4a7ad94…`）。
- `.6` 真机经正式 `update.sh --detach --expect v1.1.566 --mirror <本地临时镜像>` 从 v1.1.563 升级成功（t=1s probing → 6s downloading → 7s extracting → 10s committing → 14s restarting_core → 27s done），meta `v1.1.566`，面板 sha `fd793e2a…`，mihomo 运行；面板 `/api/openbox/update/check` 3/3 HTTP 200（via gh-proxy 或 direct，5.5–11.1s，`hasUpdate=false latest=v1.1.566`）。
- 实测 v1.1.566 自带 `open-box check` 坏网络窗口仍可能 84s 返回 `latest=`/`unknown`；已在 main `fc76bd24` 修复：有本机代理时 gh-proxy 镜像优先（`_ob_api_tag` 经镜像 GitHub API 取 `tag_name`，HEAD/atom 兜底）、拿到有效版本号立即返回、`fetch` 对 HTTP 404/403（curl rc=22）不再重试、`scripts/update.sh` 的 `fetch_to_file_probe` 对 rc=22 短路（缺 `components.json` 不再 7 次白探）。
- `.6` 临时部署新 CLI 实测 `check` 三次 rc=0：2s / 7s / 9s，均 `current=v1.1.566 latest=v1.1.566 status=latest`；本地 `go test ./internal/update ./internal/api/update ./cmd/openbox-backend` 通过，`sh -n` 通过。
- 说明：v1.1.567（包含 `fc76bd24`）尚未触发 Release 工作流发布；需在 GitHub Actions 页面 Run workflow（版本号留空自动 v1.1.567）后验证 Release 资产。

## 2026-12-28 update.sh 改为直接采用上游 526 明文脚本
- 按用户要求，`scripts/update.sh` 整体替换为 upstream/main（v0.1.526，sha256 `584840b2…`）版本，删除本轮在旧脚本上自行增加的代理重试次数、镜像顺序、探测超时、progress 阶段等改动，后续升级网络行为以上游 526 脚本为准。
- 仅保留自研仓库必需的 3 类适配：`REPO`/安装提示 URL 改为 `timeflysoon/Open-Box`；完整包带根 `geodata/` 时纳入替换组件；可选 `components.json` 缺失/schema:1/plan 失败时复位 `TRUSTED_DIRECT_BROKEN=0`。其余内容与上游 526 一致；未改 `uninstall.sh` 与例外 F。

## 2026-12-28 订阅预览/首次刷新网络回退与删除确认弹窗对齐 526
- 根因：main 的默认订阅 Fetcher 只有一次 Go HTTP 直连，缺 526 的「直连传输失败 → 本机 127.0.0.1:7891 面板代理重试 → 系统 curl 回退」链路；首次添加/修改订阅的自动预览、首次刷新订阅在 `.6` 上遇到连接重置即弹出 `没预览成功/没刷新成功:curl: (56) Recv failure: Connection reset by peer`。526 前端同样会对预览/刷新失败弹通知，但其后端会在直连传输失败后回退，因此成功不弹错。
- 修复：`backend/internal/subs/curlfallback.go` 新增本机 7891 探测（150ms TCP）与 526 风格回退；`subs.New` 默认 Fetcher 对非回环地址、未显式配置代理出口且 `FetchError.StatusCode==0` 的传输错误，自动经 `http://127.0.0.1:7891` 重试；仍失败再调用系统 `curl --config -`（URL/UA 只写 stdin，不出现在进程参数/日志）并解析 `Subscription-Userinfo`。`sub.DescribeHTTPStatus` 导出供回退共用状态码文案。新增 `curlfallback_test.go`（curl 取正文/用量/404、本机代理回退、传输错误判定）。
- 删除订阅确认：`SubscriptionsPage.vue` 保留/核对 526 同款确认弹窗（标题 `删除订阅`、`subscriptionDeleteConfirm` 文案、取消/确定按钮），并按 526 把按钮移入 `DialogWrapper` 的 `#footer` 插槽；`uninstall.sh` 与例外 F 未改。
- 真机验证（`.6` 临时新面板二进制 + 本地复位订阅服务器，测后恢复 v1.1.563 基线）：preview 请求首个直连 TCP 连接被 RST 后自动回退并发成功（HTTP 200，0.10s，返回 1 个节点与用量）；refresh 首次连接被 RST 后自动回退成功（HTTP 200，0.12s，`changed:false,nodeCount:1`）；headless Edge 打开 `.6` 订阅管理页点击删除，弹窗文本 `删除订阅 / 删除"ResetTest2"?它的节点也会一并移除,且无法撤销。 / 取消 / 确定`，订阅仍存在（点取消前未删除）。
- 本地验证：`go test ./internal/subs ./internal/sub ./internal/api/subscriptions` 通过；`go vet ./internal/subs ./internal/sub` 通过；panel `vue-tsc --noEmit` 与 `vite build`（含 precompress）通过。`.5` 未改动；`.6` 已恢复 v1.1.563 基线（面板 sha `5f1dce01…`、update.sh `af48656d…`、mihomo 运行、日状态 idle）。
