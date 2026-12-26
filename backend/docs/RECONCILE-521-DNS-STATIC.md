# v0.1.521 DNS 刷新与缓存残留：静态预检表

范围：发布项「消除 dnsmasq 双层缓存与 53 端口自环，统一内核 → 7854 重写 → dnsmasq 全链路清缓存顺序，热应用无域名变动时同步刷新节点直连 IP，收敛上游异常长 TTL 并补齐直连 DNS 旁路与 FakeIP 过滤一致性」。不含同版本其它条目与多 WAN（例外 H）。

证据口径：`462` 为旧行为基线；`main` 为本次修改前仓库源码；`526` 为已部署 `.5`（v0.1.526）运行态/文件及上游 v0.1.521 二进制反汇编符号交叉核对。所有“需要修”均先在 `.5`/`.6` 真机及本地静态输入上确认，再进入实现。

| # | 项目 | 462 | main（改前） | 526 / 上游 521 | 结论 |
|---|---|---|---|---|---|
| 1 | `/api/openbox/dns/flush-cache` 响应字段 | kernel/dnsmasq/resolved 三层 | `dnscache.Result` 仅 `kernel,dnsmasq,resolved`；`.6` 实际返回这 3 键 | 521 handler 反汇编返回 `kernel,rewrite,dnsmasq,resolved,nodeDirectUpdated`（失败另带 `error`）；`.5` 实际返回 `{"dnsmasq":true,"kernel":true,"nodeDirectUpdated":false,"resolved":false,"rewrite":true}` | 需要修：补 `rewrite`、`nodeDirectUpdated`、失败同形字段与字典序 JSON |
| 2 | 清缓存顺序 | 内核 → dnsmasq → resolved | main 顺序同左，无 rewrite、无节点直连刷新 | `FlushFullDNSCache`：内核 `POST /cache/dns/flush` → `DNSRewriteServer.Invalidate()` → `FlushLocalDNSCaches(dnsmasq, resolved)`；handler 调用前先 `RefreshNodeDirectIPs` 并把结果写 `nodeDirectUpdated` | 需要修：按顺序接入，`rewrite` 不参与 200 判定（反汇编只判 kernel/dnsmasq/resolved） |
| 3 | 7854 DNS 重写缓存 | 无外部失效入口 | `dnsrewrite.Server` 规则缓存 `rulesTTL=3s`，无 `Invalidate()` | 新增 `(*DNSRewriteServer).Invalidate`；`.5` 实测 `rewrite:true` | 需要修：增加并发安全 `Invalidate()`，flush 时清规则缓存 |
| 4 | dnsmasq 双层缓存 / TTL 收敛 | 无 `max_cache_ttl` 处理 | `domain` 接管只校验 server/noresolv；TTL 原样；`all` 不关 dnsmasq 缓存 | `EffectiveDomainsMaxCacheTTL`：空/非法/不在 1~600 返回 `600`，1~600 保留；domains 默认写 `max_cache_ttl=600`；all 写 `cachesize=0`；备份/状态/还原支持 `cachesize`、`max_cache_ttl`；`.5` state 有 `cachesize=`、`max_cache_ttl=600`，UCI 有 `max_cache_ttl=600` | 需要修：dnsmasq 接管备份、状态、比较、写入、还原和 initd 全部补齐 |
| 5 | dnsmasq 旧备份升级与安全回填 | 无字段头 | 首次接管仅 `uci show` 原样；无升级 | 526 initd `openbox_ensure_dnsmasq_backup` 写 `# openbox-backup-fields=server,noresolv,cachesize,max_cache_ttl`，旧备份升级时排除接管态值；`.5` 备份文件实际带头 | 需要修：补备份字段头与 initd 升级函数（保留 main 其余逻辑，不引入 WAN 清理） |
| 6 | dnsmasq 还原缓存字段 | 只还原 server/noresolv | main `restoreLocked`/initd cleanup 不清 `cachesize/max_cache_ttl` | 526 initd cleanup 识别头、还原 `cachesize/max_cache_ttl`，旧格式保留兼容；Go `RestoreDNSTakeover` 同语义 | 需要修：还原时删除或写回两字段，避免残留接管值 |
| 7 | 53 端口自环 | `dnsmasq` 出站 + route 到 `127.0.0.1:53` | main core `build.go` 仍生成 `dnsmasq` 出站，`route.go` dnsmasq 分支生成 `action:route ... outbound:dnsmasq override_address:127.0.0.1`；`.6` 实际 config 也有该规则 | `.5` 526 实际 config 无 `dnsmasq` 出站；规则为 `protocol:dns hijack-dns`、`inbound:["dns-in"] hijack-dns`、`ip_cidr:[172.19.0.0/30],port:[53] hijack-dns` | 需要修：删除 dnsmasq 出站，改走 hijack-dns，补 core 测试/黄金统计 |
| 8 | 热应用节点直连 IP 刷新 | 无 | `hotapply.SingBoxSwap` 无独立刷新；`kernelgen` 只在 Build 时解析；DNS 清缓存不刷新节点 IP | 521 新符号 `kernel.(*Manager).RefreshNodeDirectIPs`（20s，RunExclusive，sing-box 写 `obnode-direct/ip`，mihomo 用 `refreshMihomoNodeDirectIPs` 等），flush 返回 `nodeDirectUpdated`；无变化返回 false | 需要修：在 flush 前接入节点直连 IP 刷新回调并反馈是否变化 |
| 9 | 直连 DNS 旁路（纯 TUN 入口） | 只在 auto_redirect 写 DNS upstream bypass | `mihomo/entrynft.go` `if auto { ...DNSUpstreamIPs... }`；`.6` entry 无 `meta skuid 0 ip daddr ... th dport 53` | 521 新符号 `EntryBypassHasExactDNSUpstreamIPs`、`DNSUpstreamBypassIPs`；`.5` sing-box `/etc/entry-bypass.nft` 与 `mihomo-entry-bypass.nft` 在纯 TUN 下均有 `meta skuid 0 ip daddr { 119.29.29.29, 223.5.5.5 } ... th dport 53 ...` | 需要修：DNS upstream bypass 不再依赖 autoRedirect，两个内核共用生成器 |
| 10 | FakeIP 过滤一致性（例外 E） | mihomo 有 fake-ip-filter；sing-box 无 | main 保留例外 E：mihomo `fakeIpFilter` 保留，sing-box 不生成 fake-ip-filter | `.5`/`.6` profile 中 `fakeIpFilter.enabled=false`；526 仍为 mihomo 专属 | 不需要补 sing-box；只验证不破坏例外 E，JSON 键集核对时豁免 |
| 11 | 前端按钮 / 文案 / 三语 | 清缓存按钮已有 | main 使用既有 `dns.*` flush 按钮与错误提示，无新增字段引用 | 521 release 无新前端交互；526 同按钮/同三语键集 | 无新增前端改动；去重不新增键、不改文案 |
| 12 | 回归与真机验收项 | — | 见下 | — | 待实现后逐项执行 |

## 需要测的格子

- 462/main/526 基线：`.5` 与 `.6` `POST /api/openbox/dns/flush-cache` 的字段集、HTTP 状态、JSON 键序；`.5` dnsmasq state/backup/UCI、`.6` 改前基线。
- 本地单测：`dnscache` 字段/Any/顺序；`dnsrewrite.Invalidate` 并发；`system` 接管 TTL/cachesize/旧备份/还原；`core` dnsmasq 路由改为 hijack-dns 且无 dnsmasq 出站；mihomo entry nft 纯 TUN DNS bypass；hotapply 刷新回调。
- 本地格式化/构建：`gofmt`、相关 `go test`、`go vet`、linux amd64/arm64 交叉构建；前端不需要构建（若仅后端/脚本变更则按现状核对无改动）。
- `.6` 临时部署后真机与 `.5` 逐项对比：sing-box 下 flush 响应/日志/规则，dnsmasq state/UCI/generated conf 的 `max-cache-ttl`/`cache-size`，入口 nft `entry_bypass_out`，53 端口无 dnsmasq 出站；再切 mihomo 做同样对比（若设备可用），记录并恢复两机基线 profile/dist/meta/hash。


## 实现与验证记录（2026-12-26）

### 已实现

- `dnscache.Result`：增加 `rewrite`、`nodeDirectUpdated`，JSON 字典序为 `dnsmasq,kernel,nodeDirectUpdated,resolved,rewrite`（失败时另带 `error`）；成功判定仍只看 `kernel/dnsmasq/resolved`，`rewrite` 不参与 200 判定。
- 清缓存顺序：`RefreshNodeDirectIPs`（sing-box 重写 `obnode-direct` / `obnode-direct-ip`；mihomo 不写文件）→ 内核 `/cache/dns/flush` → `dnsrewrite.Server.Invalidate()` → dnsmasq/resolved 刷新。
- `system/dnstakeover.go` 与 `openwrt/initd/openbox`：接管/状态/比较/还原支持 `cachesize`、`max_cache_ttl`；`EffectiveDomainsMaxCacheTTL` 合法范围 1..600、默认 600；domains 不固化默认 TTL；备份头 `# openbox-backup-fields=...` 与旧备份升级；不引入 WAN 多出口清理。
- core：移除 `dnsmasq` 出站与 53 回送，改为 `hijack-dns`；dnsmasq 模式给 `tun-in` 加 `dns-local` 规则；同步更新 golden/单测。
- mihomo：纯 TUN 入口也写 DNS 上游 bypass；`mihomoDNSUpstreamBypassIPs` 排序去重；`fake-ip-filter` 保留例外 E。
- **521 节点直连 FakeIP 过滤**：`kernelgen.lookupDirectHosts` 新增上游同口径 `isUsableNodeDirectAddr`（跳过非法/未指定/环回/组播/链路本地及 FakeIP 占位段）；`mihomo.FilterProfileFakeDirectCIDRs` 进一步扣除 198.18.0.0/15、2001:2::/48、fc00::/18 与档案 `dns.fakeIpRange` 自定义段。该项修正 `.6` 旧 main 把 `198.18.x` 占位地址写入 `obnode-direct-ip.json` 的问题，补 `directhosts_test.go` 与 `buildconfig_test.go` 回归用例。

### 本地测试/构建

- `backend`: `go test ./internal/dnscache ./internal/dnsrewrite ./internal/api/dns ./internal/system ./internal/kernelgen` 通过；`go test ./internal/mihomo -run 'TestFilterProfileFakeDirectCIDRs|TestBuildConfigResolveDirectHosts|TestEntryNft|TestDNSConfig|TestFakeIPFilter'` 通过；`go test ./cmd/openbox-backend` 通过。全量 `internal/mihomo` 仅既有 Windows 路径/权限相关用例失败（与本次改动无关）。
- `core`: `go test ./...` 通过；linux amd64 后端构建通过（sha256 `04472b21…` 用于 `.6` 临时部署）。
- 静态：`gofmt`、`git diff --check` 通过。

### `.5` / `.6` 真机对照（测后均已恢复基线）

- 两机 `POST /api/openbox/dns/flush-cache` 均回 200 且键集/键序一致：`{"dnsmasq":true,"kernel":true,"nodeDirectUpdated":false,"resolved":false,"rewrite":true}`。`.6` 临时新后端在临时篡改 `obnode-direct-ip.json` 后 flush 返回 `nodeDirectUpdated:true` 并重写回解析结果，随后再次 flush 返回 false；最终文件只保留真实公网 IPv4/IPv6 地址，不含任何 `198.18.x` 占位段。
- 语义说明：`.5` 当前 lab 环境直连上游 223.5.5.5 超时、系统解析落到内核 FakeIP，过滤后结果为 `[]`；`.6` 经 WAN 上游能解析到真实地址，过滤后保留真实地址。两侧均不再把 FakeIP 占位段写成节点直连 IP，与上游 521 的过滤口径一致；差异来自两台设备的 DNS 可达性，不是过滤语义差异。
- `.6` dnsmasq 接管：UCI/state/生成配置写入 `max_cache_ttl=600`，原有 `cachesize=8000` 在停/启 dnsmasq 后保留不丢；旧备份升级/还原语义由 `system` 单测与 initd 脚本覆盖，`.5` 基线 UCI/备份字段已核对并原样恢复。
- sing-box 配置：`.6` 与 `.5` DNS 规则条数一致（111），前段规则一致，无 `dnsmasq` 出站、53 端口改为 `hijack-dns`；`entry-bypass.nft` / `mihomo-entry-bypass.nft` 在纯 TUN 下均含 `meta skuid 0 ip daddr {119.29.29.29, 223.5.5.5} ... th dport 53` 上游 bypass。
- mihomo 配置：两机 `direct-nameserver` 一致、`fake-ip-filter` 条目数一致（81，保留例外 E）；mihomo 路径不写 sing-box source 文件，`nodeDirectUpdated` 保持 false 不伪报已更新。
- 恢复：两机从 `/tmp/ob521-baseline` 还原二进制/initd/etc/data/UCI，`.6` 移除新增 `max_cache_ttl` 并回写基线 `obnode-direct-ip.json`；最终 `sha256sum` 与基线 `sha.txt` 逐项一致（`.5` panel/initd/config/meta/entry/mihomo-entry，`.6` panel/core/initd/config/meta/entry），`GET /api/openbox/profile` 归一化与 `521v-profile-{5,6}.raw` 一致，两机 `service/status`：core running、kernel sing-box、pending=false。
