# v0.1.526 随包内核升级（sing-box openbox-72 / mihomo openbox.33）预检表

日期：2026-12-28
范围：任务书「二、待做必做项 → 6. P2 随包内核、Geo 与打包资源」第 1、2 条：
- sing-box 升级到 526 基线版本（对齐 `.5` 的 `1.14.4-openbox-72`），包含异常 nftables userdata 边界崩溃修复（515、518）
- mihomo 升级到 526 基线版本（对齐 `.5` 的 `v1.19.34-openbox.33`），包含异常 nftables userdata 崩溃修复（515）

约束：除 A~H 外与上游 526 对齐；`C`（业务优选）与 `H`（多 WAN 出口管理）不得进入内核补丁；「官方内核源码 + Open-Box 魔改补丁」重新组合后必须与 main 兼容；保留 main 既有能力。

## 1. sing-box 预检表

| 项目 | 462 行为（文件/版本/函数） | main 现状（预检时） | 预测 526（`.5` / 源码） | 需要测的格子 |
|---|---|---|---|---|
| 版本与源码锁 | `/e/Projects/ref-v0.1.462/meta.json`：`singboxVersion=1.14.4-openbox-59`（旧基线，无 526 修复） | `scripts/kernels/sing-box/versions.sh`=`1.14.4-openbox-70`；`kernels.lock.json` source `sing-box-1.14.4-openbox-70-source.tar.gz`（`3301dac7…`）；`.6` 运行 `1.14.4-openbox-69` | `.5` 运行 `1.14.4-openbox-72`；上游 v0.1.526 release 资产 `sing-box-1.14.4-openbox-72-source.tar.gz`（SHA256 `d8fe510c…`，已与同名 `.sha256` 核对） | 更新锁/版本为 `openbox-72`；重放校验 `verify-replay.sh`；重打包整树源码并核对哈希；Linux amd64 与 arm64 静态构建；`.6` 部署后 `/opt/open-box/bin/sing-box version` 与 `.5` 对齐 |
| nftables userdata 边界崩溃修复（515、518） | 462 无此修复（旧 59 版） | `third_party/nftables-patched/userdata/userdata.go` 仍是旧实现；`scripts/kernels/sing-box` 无 `sagernet-nftables-userdata-bounds.patch`、无 `nftables_userdata_test.go` | 上游 526 源码树新增 `open-box-patch/sagernet-nftables-userdata-bounds.patch`、`nftables_userdata_test.go`；`third_party/nftables-patched/userdata/userdata.go` 对非 TLV/截断 `Rule.UserData` 做边界保护 | 合入上游 72 的同名补丁/测试；`go test github.com/sagernet/nftables/userdata -run '^TestOpenBoxUserData'` 通过；在 `.6` 用含异常 userdata 的配置/触发语料验证内核启动与规则读取不崩溃（对照 `.5`） |
| 非例外上游 526 补丁更新（515～526） | 462 旧基线无下列变更 | 当前补丁集停在 main 的 `openbox-70`；上游 72 中以下差异未合入：probe/urltest（probe-start-barrier、StartedAt/reusable、pacer 等）、DNS 缓存 TTL clamp、带宽目标校验放宽（518）、memory RSS（`RssAnon+RssShmem` 优先、回退 VmRSS）、rule_set source watch 等 | 上游 526 源码树（openbox-72）为最终基线，包含上述非 C/H 变更及对应测试 | 对照 `cur70` 与上游 `openbox-72` 源码逐文件核对；合入所有非 C/H 变更（含测试文件）；`prepare-source.sh` 的测试列表补上新测试；`go test` 相关包（至少 `./common/urltest ./dns ./experimental/clashapi ./route/rule ./protocol/group ./route` 及新增 nftables userdata）通过；`verify-replay.sh` 与上游 526 树差异仅剩 C/H 例外 |
| 例外 C/H 排除 | 无业务优选/多 WAN 实现 | main 已删除业务优选内核代码（批次 5），不实现多 WAN | 上游 526 源码含 `business_preference*` 与 `wan-exits*`、`openbox_wan_exits*`、`anytls-wan-exits.patch`、`wireguard-wan-exits.patch` 等 | 合入后 `git grep -n -E 'wan-exits|wanExits|wanExitsConfig|preferredWan|mwan3Detected|mwan3Valid|multiWan|multi-wan|business_preference|BusinessPreference'` 在 sing-box patch 集/重放树中只允许出现例外说明/测试忽略项，不能有可编译功能；A~H 不被复原 |

## 2. mihomo 预检表

| 项目 | 462 行为（文件/版本/函数） | main 现状（预检时） | 预测 526（`.5` / 源码） | 需要测的格子 |
|---|---|---|---|---|
| 版本与源码锁 | 462 包无 mihomo 独立版本元数据；`ref-v0.1.462/panel/server/resources` 仅许可证，旧版低于 526 基线 | `scripts/kernels/mihomo/README.md` 锁 `v1.19.34-openbox.32`；`.6` 运行 `v1.19.34-openbox.32` | `.5` 运行 `Mihomo Meta v1.19.34-openbox.33`；上游 v0.1.526 release 资产 `mihomo-v1.19.34-openbox.33-source.tar.gz`（SHA256 `52061262…`，已与同名 `.sha256` 核对） | 更新锁/版本为 `openbox.33`；`verify-replay.sh` 通过；重打包整树源码并核对哈希；Linux amd64/arm64 构建；`.6` 部署后 `mihomo -v` 与 `.5` 对齐 |
| nftables userdata 崩溃修复与 `deps/nftables` | 462 无 | 当前 mihomo `.32` 无本地 `deps/nftables` 分叉；`prepare-source.sh` 仅处理四个 deps | 上游 `.33` 新增 `replace github.com/metacubex/nftables => ./deps/nftables`、`deps/nftables/userdata/userdata.go` 与 `openbox_nftables_userdata_test.go`、`userdata_test.go` | 为 `deps/nftables` 建立基线（版本/sum）与 overlay/补丁；`go test ./userdata`（Linux 目标）通过；`.6` 用异常 userdata 配置对照 `.5` 不崩溃 |
| 非例外上游 526 补丁更新 | 462 旧基线无 | 当前主模块/四 deps 为 `.32`；上游 `.33` 主模块新增 `adapter/outbound` 的 masque `NodeResolver` 透传、`listener/sing_tun/server` pass mark/auto-redirect mark 修复、`hub/route/openbox_bandwidth` 518 放宽与结构化 409，`deps/sing-tun` 兼容 legacy iptables；另有属于 H 例外的 `ResetOpenBoxTransport`/`WanExitResolver`/dialer mark/`PaceStateless`/WireGuard rebind 等 WAN 出口管理改动 | 上游 526 源码树（openbox.33）为最终基线 | 与上游 `.33` 对比逐文件核对；合入所有非 C/H 变更（masque `NodeResolver`、sing-tun server 与 legacy iptables、bandwidth 518/409）；H 范围的 `ResetOpenBoxTransport`、dialer/WAN resolver、`PaceStateless`、WireGuard/AmneziaWG rebind 及 C 范围 business 文件全部排除；保留 main 既有 deps 补丁；`verify-replay.sh` 差异仅剩 C/H |
| 例外 C/H 排除 | 无 | main 已删除业务优选，不实现多 WAN | 上游 `.33` 含 `adapter/outboundgroup/openbox_business*`、`component/openbox/wan_exits*`、`hub/route/openbox_wan_exits*` 等 | 合入后全树 grep 无 C/H 活跃实现；不得引入多 WAN/业务优选字段、路由或面板配套 |

## 3. 真机与收口格子（两项共用）

1. 本地：`gofmt`、相关 `go test`、`go vet`、Linux amd64/arm64 编译、`verify-replay.sh`、构建脚本单元测试、锁/补丁哈希校验。
2. `.5`（526 原版）与 `.6`（临时部署新内核 + 当前 main 二进制/dist）：`sing-box`、`mihomo` 两个内核分别启动、版本号、`/api/health`、内核配置生成/校验、`service/status`、节点连通与 `pendingRestart`、`conflicts` 对照；nftables userdata 异常输入回归；测后恢复 `.6` 基线并核对两机哈希/health/API Key/pendingRestart。
3. 收口：更新 `backend/STATUS.md`、`backend/docs/UPSTREAM-DIFF.md`、`scripts/kernels/README.md`、`KERNEL-LOCK.md`，保存 patch 至 `E:/Projects`，提交推送并查 CI（Kernel replay/Backend）。

## 4. 实施与真机验证结果（2026-12-28）

### 4.1 实现结果
- sing-box：版本 `1.14.4-openbox-72`；补丁集 SHA `87a3bd073a6dcdc36d1e7423dd3a07629b44716a27fde24e63430ef70b3375d7`；整树 `sing-box-1.14.4-openbox-72-source.tar.gz` SHA256 `b1a1bb0e5234a91ec5a4d21346c0f6eeba44ce0d4a128f7b575db844464ed5e0`。新增 `upstream-526.patch`、`sagernet-nftables-userdata-bounds.patch`、`nftables_userdata_test.go`（补丁拷入 `nftables/userdata/`）、`sing_tun_openwrt_fw4_test.go` 及对应测试/overlay；`prepare-source.sh` 测试列表补 `DNSCapsExcessiveTTL`、`TestOpenBoxUserData`、`OpenWRTFW4`。C/H 未进入。
- mihomo：版本 `v1.19.34-openbox.33`；补丁集 SHA `f69a636f657eb16db8ddbe8bd939721758c2364f7c7fe1c7e367007642bd441c`；整树 `mihomo-v1.19.34-openbox.33-source.tar.gz` SHA256 `6a05fc93b0ff1953f927e5f4dee1135cb7a25f4b0a1a3a253de48178724d5483`。`deps/baselines.json` 新增 `nftables`，`deps/nftables` 新增 overlay/补丁/series；`go.mod` 增 `replace`，`prepare-source.sh` 改为五个 deps；主模块补丁 71 文件，合入 masque `NodeResolver`、listener/sing_tun server、legacy iptables、bandwidth 518/409；C/H 未进入。
- 重放校验：fresh replay 对目标树逐文件一致（sing-box 2384/2384、mihomo 1583/1583）；对照上游 `.5` 526 源码树仅剩 C/H 例外；`patchset-hash.py --check-lock` 两内核 ok。

### 4.2 本地构建与测试
- sing-box：`go test github.com/sagernet/nftables/userdata -run '^TestOpenBoxUserData'` 通过（8 个子用例）；Linux 目标 `go test -c` 编译 sing-tun/nftables/nftables-userdata/wireguard-go-conn/sing-bufio 通过；tagged 聚焦测试加 `-ldflags=-checklinkname=0` 通过（Windows 主机既有 Windows 限制：`tfo-go` linkname 与 `TestOpenBoxDirectAnswerState` 路径断言，已用聚焦命令绕过并记录）；Linux amd64 `a8ff5fd32206a044c77816a855ddc2e14dc9a0771dd0dbfbded50215bfc29833`、arm64 `95b80e5d8ac588de41049a7f39263de4e64f84a3a253cde8199954f9cb403f35` 静态构建通过。
- mihomo：`nftables_userdata.test`（`TestOpenBoxUserDataMalformedDoesNotPanic` 8 子用例）与 `singtun_openbox.test`（`TestOpenboxAutoRedirectLegacyIptablesSkipsPassMark`）在 `.6` Linux 实机通过；Linux amd64 `980d80cdd1c16d3820a89417ac1c64789c55aa25480c67b9fb3d101f64ae9a91`、arm64 `d508675f3fa9ffd88a714a0f8ffb325498921a880efde3d7aa68104840aecdf1` 构建通过（Go 1.26.11 + `with_gvisor`）。

### 4.3 `.5` vs `.6` 真机对照（测后已恢复基线）
- sing-box：`.5` 原版 72 与 `.6` 临时 72 均 `sing-box version 1.14.4-openbox-72`、`/api/health` 200、`service/status` sing-box running/`conflicts:[]`/`pendingRestart.pending:false`、API Key `[]`；`.6` 新二进制 `sing-box check` 通过。两机 `inet fw4 input` 注入原始 11 字节非 TLV `in_openwrt!` userdata 规则后重启 openbox，内核均保持运行且未删除非自己的规则，按 handle 删除测试规则后列表无残留（实际触发 auto-redirect fw4 扫描回归）。
- mihomo：两机 `POST /api/openbox/kernel/switch {"kernel":"mihomo"}` 成功，`mihomo -v` 均 `Mihomo Meta v1.19.34-openbox.33 linux amd64 with go1.26.11 unknown time`，`service/status` mihomo running、health 200、`conflicts:[]`、`pendingRestart:false`；`.6` preflight 8 项全 passed；两机 `/api/open/probe/url` 经 `Youtube` 真实探测 `http://www.gstatic.com/generate_204` 均 `ok:true`（mihomo 下 216/57ms；切回 sing-box 下 222/54ms）。
- 恢复：`.5` 哈希恢复为 sing-box `9abef276…61cbb` / mihomo `6d2a5b94…2f0f1` / panel `b570b1f4…c43aab` / config `4e460bd3…0571b`；`.6` 恢复为 sing-box `8d1b9ed1…402d9` / mihomo `bd58a49a…c2f13` / panel `6c8e6dc7…8b1e` / openbox-core `e0351338…d73b` / config `e7e3e717…4b81`；两机 init 脚本回到基线，health 200、API Key `[]`、`conflicts:[]`、`pendingRestart:false`、sing-box running，`/tmp` 临时文件与基准备份清理。证据：`E:/Claude/kernel526/deploy-baseline/`、`E:/Claude/kernel526/evidence/`、`E:/Claude/kernel526/`。
