# v0.1.522 容器内存显示修复与 DNS 名单加载保护 —— 静态预检表（462 / main / 526）

日期：2026-12-27
范围：`容器内存用量无法读取时显示修复；DNS 名单加载保护（522）`
结论：526 的容器内存与 DNS 名单保护都在后端；前端响应字段、错误展示沿用现有结构，三语无需新增键。main 补 `internal/sysctx`（cgroup v2/v1 限额与可用内存、设备内存预算、名单/估算上限与上游文案），接入 `sysres` 容器裁剪与 `dnsfilter` 保存/应用预检、远程名单拉取上限；未改前端、三语、端口、内核与 A~H。

## 1. 预检表

| 项目 | 462 行为（文件/函数） | main 现状（预检时） | 526 行为（二进制反汇编） | 需要测的格子 |
|---|---|---|---|---|
| 容器内存采样 | `ref-v0.1.462/panel` 无 `memory.max`/`memory.limit_in_bytes` 命中，仅有面板 Node 进程内存 | `internal/sysres/sysres.go:memory()` 只读 `/proc/meminfo`，无 cgroup 裁剪 | `collector.(*SystemResources).sampleOnce 0xddd060`：platform=`container` 时调 `sysctx.CgroupMemory 0xabf0a0`，`ok` 才 `Total=min(Total,limit)`、`Available=min(Available,avail)`、`Used=Total-Available` | 容器内 v2/v1 限额裁剪；非容器不变；已用重算 |
| 容器用量读不到时显示 | 无 | 无（且若照报错分支写成零值会把内存显示成 0） | `CgroupMemory` 读到限额但 usage 读不到时返回 `(limit,0,false)`；`sampleOnce` 只在 `ok` 时改写，保留 meminfo 读数 | 只有 limit 无 usage 时 `/system/resources` 保持 meminfo 的 total/available/used，不清零 |
| cgroup v2 细节 | 无 | 无 | `memory.max` 有效（>0 且 ≤2^50−1）→ `cgroupHeadroom`：`memory.current`、`memory.stat` 的 `inactive_file`；`available=limit−max(usage−inactive,0)` 夹非负 | 上限/current/inactive_file、clamp 0 |
| cgroup v1 细节 | 无 | 无 | `memory.max` 不适用时依次试 `/sys/fs/cgroup/memory`、`/sys/fs/cgroup` 的 `memory.limit_in_bytes`、`memory.usage_in_bytes`、`memory.stat` 的 `total_inactive_file`、`inactive_file` | v1 优先 `total_inactive_file`，根目录回退 |
| 设备内存预算 | 无 | 无 | `dnsdiag.dnsMemoryBudgetMB 0xb0d180`：容器读限额但读不到用量→`无法读取容器内存用量，暂缓加载名单，请稍后重试`；否则 `min(MemTotal(MB), cgroup available(MB))`；非容器用 meminfo；都读不到 `ok=false` | 固定错误文案；非容器预算；min；未知预算 |
| 单份名单/解压上限 | 无（main 固定 8MiB） | `rulelist.MaxBodyBytes=8MiB`，无设备内存感知 | `RuleListMaxBytesForSys 0xb0d320`：budget<36 → `超出设备内存限制：当前设备可用内存仅 %d MB，无法安全加载远程名单`；否则 `(budget−32)/4.5 MiB` 上限 512MiB；未知预算 256MiB。`RuleListDecompressedMaxForSys 0xb0d4e0`：错误 4MiB、未知/公式值、`max(2×单份, (budget−32)/2.5)` 上限 512MiB | 35/36MB 边界、公式、512MiB cap、默认 256MiB、错误 4MiB |
| 超限文案 | 无 | 固定 `规则集超过 8 MiB` | `formatMBOrKB 0xb0d5a0`（<1MiB 取整 KB 至少 1；<10MiB 一位小数；否则整数 MB）；`formatRuleListLimitError 0xb0d700`：`超出设备内存限制：名单过大（当前设备可用内存约 %d MB，单份名单最多安全读取约 %s%s），无法加载`（`%s` 可达量为 `，已达 %s`）或 `名单超过单文件读取上限（%s）` | 文本逐字、KB/MB 舍入、已达 |
| DNS 过滤保存预检 | 无 | `api/dnsfilter.put` 直接 `ParseSettings`→`Patch` | `needsDNSFilterMemoryPreflight 0xb6bbe0`：启用或名单变化才查；`preflightDNSFilterSave 0xb6bf00`：容器/预算错误、budget<48 → `超出设备内存限制：当前设备可用内存仅 %d MB（低于系统保留余量 %.0f MB），无法保存启用过滤配置`；再 `CheckDNSFilterMemory`（动作 `保存当前过滤配置`/`保存`）；失败 PUT 400 不保存 | PUT 400 不落档案；关闭不变不拦截；<48 文案；容器不可读文案 |
| DNS 过滤应用预检 | 无 | `dnsfilter.Service.apply` 直接下载/编译/部署 | `PrepareDNSFilter 0xb0f160` 调 `CheckDNSFilterMemory 0xb0dba0`（动作 `更新过滤名单`/`更新`），失败 apply 400；估算 `EstimateDNSFilterMemoryMB 0xb0d9a0` 按内核（mihomo 系数更高）、名单规模/规则数，最低含 48MB 系统保留；`applyDNSFilter`/`handleDNSFilterApply` 失败 400 | 预算错误/超限拒绝应用；mihomo/sing-box 系数；动作文案 |
| 拉取时保护 | 无 | main `fetchList` 直接 `rulelist.Fetch`；preview 4MiB | `FetchRuleListForSys 0xbd1320` 先算单份上限，超限 `formatRuleListLimitError`；正文/解压用解压上限 | 低预算不发起 HTTP；超限文案；小名单放行；容器不可读 |
| 前端 / 三语 | 无此保护/容器展示 | 概览/侧栏按 `memory.total/used/available/openbox*` 显示；`openbox.ts` 无新字段 | 526 dist 全量搜索 `容器内存`/`无法读取容器`/`超出设备内存限制`/`保存启用过滤`/`安全加载远程名单` 0 命中；`OverviewPage` 仍消费同一组 memory 字段，无新 i18n 键 | 三语键数 `{en:2793,zh:2793,zh-tw:2793}` 通过；响应形状不变 |
| 双内核 | 无 | `Core` 接线按当前内核返回 sing-box/mihomo | 526 `EstimateDNSFilterMemoryMB` 对 `mihomo` 使用更高系数 | `.5/.6` 切 mihomo 后 system/resources、dns-filter GET、PUT 同设置均 200；切回 sing-box |

## 2. 实现

- `backend/internal/sysctx/memory.go`：cgroup v2/v1 读取（`CgroupDir`/`ReadFile` 可注入）、`DNSMemoryBudgetMB`（含固定错误 `ErrContainerMemoryUnreadable`）、`RuleListMaxBytesForSys`、`RuleListDecompressedMaxForSys`、`FormatMBOrKB`、`FormatRuleListLimitError`、`EstimateDNSFilterMemoryMB`、`CheckDNSFilterMemory`、`CheckSaveBudget`。读取 cgroup 限额但用量缺失时返回 `(limit,0,false)`，与 526 一致。
- `backend/internal/sysres/sysres.go`：`Service` 增加可注入 `Container`/`CgroupDir`/`ReadFile`；`memory()` 在容器内且 cgroup `ok` 时裁剪 `Total`/`Available` 并重算 `Used`；`ok=false` 时保留 meminfo（显示修复，不清零）。
- `backend/internal/rulelist/rulelist.go` + `syslimit.go`：抽出 `fetchRead` 保持原 `Fetch` 8MiB 行为；新增 `FetchLimited`/`FetchForSys` 按设备预算限制单份远程名单，超限给出上游文案。
- `backend/cmd/openbox-backend/main.go`：`fetchList` 改用 `rulelist.FetchForSys(..., sysctx.Env{})`；给 `dnsfilter.Service` 接 `Core`；注册 `Preflight: filterSvc.PreflightSave`。
- `backend/internal/dnsfilter/{service.go,memory.go}`：`Service` 接 `Mem`/`Core`；`needsMemoryPreflight` 对齐“启用或名单变化才查”；`PreflightSave`（保存前预算/估算）、`apply` 下载前/解析后再查并按 `InputError` 回 400；预检动作串 `保存当前过滤配置`/`保存`、`更新过滤名单`/`更新`。
- `backend/internal/api/dnsfilter/dnsfilter.go`：`Deps.Preflight` 在 PUT `Patch` 前执行，失败 400 且不保存。

## 3. 本地测试与构建

- `go test ./internal/sysctx ./internal/sysres ./internal/dnsfilter ./internal/api/dnsfilter ./internal/rulelist -count=1`：全部通过；新增 `memory_test.go`（sysctx 9 例）、`sysres/memory_container_test.go`（v2 裁剪/缺用量回退/非容器）、`dnsfilter/memory_test.go`（预检条件/预算/容器错误/加载后估算）、`api/dnsfilter/memory_preflight_test.go`（400 且不 Patch）、`rulelist/syslimit_test.go`（低预算不发 HTTP/超限/小名单/容器不可读）。
- `go vet ./internal/sysctx ./internal/sysres ./internal/dnsfilter ./internal/api/dnsfilter ./internal/rulelist ./cmd/openbox-backend`：通过。
- `go test ./... -count=1`：132 个包 ok；仅本机既有 Windows `internal/mihomo`（路径/权限）与 `internal/nsprobe`（本机端口测试）失败，日志 `E:/tmp/gotest-522-guard.log`。
- `python panel/scripts/verify-i18n.py`：通过，键数 `{en:2793,zh:2793,zh-tw:2793}`。
- Linux 构建：amd64 sha256 `0e3875789b963fd9d068572eec9d8a94cf4709b9a1c3b5f1cafb3a5ec9ff022d`；arm64 `d05bdfea881c9dea287e60be8e12939c0bedcad9f2c9e3c31208af18ec518192`。
- `.6` Linux 真机跑交叉编译 `sysctx.test`：9 个用例全 PASS（真实 Linux 内核上验证 cgroup 数学/文案/上限）。

## 4. 真机对比与恢复（2026-12-27）

- 基线：`.5` `openbox-panel` `b570b1f4…c43aab`，`sing-box` running；`.6` `ee0d25ff…7913`，`sing-box` running；两机 `/system/resources` 200、`memory.total=2079494144`、`/dns-filter` 200 `enabled=false`。
- `.6` 临时部署 `0e387578…022d`，health 200；`.5` 保持原版。两机 `/system/resources` 均 200，顶层 keys 与各自基线一致；`.5` 内存 keys `total,used,available,openbox,openboxPanel,openboxKernel,openboxBridge`，`.6` 新构建同 7 keys（基线旧 `.6` 仅 `openbox`，523 分项为既有差异）；`total` 两机均 2079494144，used/available 为各自实时值。`/dns-filter` 顶层 keys `applied,busy,connected,lists,pending,queryLog,settings` 两机一致，`applied.enabled=false`、`key=9c84f4ffb8b87c31` 一致，settings 原样。
- PUT 往返（`.5` 与 `.6` 新构建逐项）：`same`（enabled=false 原设置）→ 两机 200 `settings.enabled=false`；`enable`（enabled=true）→ 两机 200 `settings.enabled=true`；随即恢复原设置 → 两机 200、`enabled=false`、`pending=false`、`applied.enabled=false`、设置与基线相同。容器/低内存拒绝分支在两台 2GB 非容器真机无法自然触发（未做破坏性 OOM/大文件注入），由上述单测与 `.6` 上的 Linux `sysctx.test` 覆盖；真机覆盖正常路径不回归。
- 双内核：`.5/.6` 均 `POST /api/openbox/kernel/switch {"kernel":"mihomo"}` 200、`core.kernel=mihomo,running=true`；两机 `/system/resources` 200（均 7 个 memory keys、total 2079494144）、`/dns-filter` 200、PUT 原设置 200；随后两机切回 sing-box 均 200/running=true。`/api/openbox/profile` 权重两机均 `{download:30,jitter:30,latency:40}`。
- 测后恢复：`.6` 从 `/tmp/openbox-panel-522-guard-baseline` 恢复 `ee0d25ff5c719bcb6fecc034ec40194053f3ac9c4e3c4db3d4e22ec7c1917913` 并重启；`.5` 保持 `b570b1f4…c43aab`。两机 health 200、`/api/openbox/api-keys` `list=[]`、`service/status core.kernel=sing-box,running=true`、`conflicts=[]`、`pendingRestart={pending:false,reasons:[]}`、`/dns-filter` `enabled=false` 原 settings（两机 settings 各 1 份 anti-ad）、`applied` 不变；`/tmp/openbox-panel-522-guard-*` 与 `/tmp/sysctx-522-guard.test` 已清理。
- 证据：`E:/Claude/ob522guard/ev/{base_5.json,base_6.json,post_5.json,post_6.json,put_roundtrip.json,pre_status.json,mihomo_compare.json,post_restore_5.json,post_restore_6.json}`；构建 `/e/Claude/ob522guard/{openbox-panel,openbox-panel-arm64}`。