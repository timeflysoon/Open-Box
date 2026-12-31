# mihomo 补丁集

官方基线：`MetaCubeX/mihomo v1.19.36`；当前锁版本：`v1.19.36-openbox.37`（批次 5 删除业务优选后为 `.30`，批次 6 主题拆分后升 `.32`，批次 9 对齐上游 v0.1.530 的 `.37`，跳过与 516 冲突的 `.31`；基线来源 `v0.1.511`，保留 main 的 A~H 例外）。

## 当前内容（批次 2–3，主模块 + deps）

- `overlay/`：相对官方新增的非 `.orig` 文件（含 `component/openbox/`、`adapter/outboundgroup/openbox_group*.go`、`hub/route/openbox_*.go` 等）。业务优选文件 `openbox_business*.go` 已在批次 5 删除，相关字段/选路/测试同步清理；多 WAN 出口管理 `wan_exits*` 按例外 H 不实现。
- `patches/series` + 8 个主题补丁，覆盖 71 个被修改官方文件（含 `go.mod`、`go.sum`），不含新增文件、`deps/**` 或 `.orig`：
  - `01-core-adapter-runtime.patch`：适配器/基类/解析器/代理入口/日志；
  - `02-outbound-protocols.patch`：14 个出站协议适配（批次 8 补 `masque` 的 `NodeResolver` 透传）；
  - `03-tls-ech.patch`：CA、ECH、REALITY、uTLS；
  - `04-dns.patch`：DNS 子系统、resolver、DNS 拨号与 TUN DNS；
  - `05-transport-inbound.patch`：transport、入站与 sing-tun server（批次 8 自动识别 pass mark 并兼容 legacy iptables）；
  - `06-config-deps.patch`：配置、常量、`go.mod`/`go.sum`（批次 8 增 `replace github.com/metacubex/nftables => ./deps/nftables`）；
  - `07-control-api-tunnel.patch`：Clash API/executor/tunnel/tracker；
  - `08-provider-rules-misc.patch`：provider 健康检查、规则逻辑/解析。
- 511 包内 6 个 `.orig` 文件已丢弃，不在 overlay/补丁中出现。
- `deps/baselines.json`：从官方 `v1.19.36 go.mod` 读取的五个依赖基线、版本、module sum 与 go.mod sum。
- `deps/<name>/overlay/` + `deps/<name>/patches/series` + 补丁：
  - `sing-tun v0.4.29`：新增 `openbox_pure_entry_test.go`；修改 6 个文件（批次 8 兼容 legacy iptables auto-redirect 的 pass mark 清理与测试）；
  - `mipstack v0.0.0-20261019124225-9a80a07eaeb9`：新增 `openbox_mipstack_wait_test.go`；修改 `stack.go`；
  - `wireguard-go v0.0.0-20250820062549-a6cecdd7f57f`：新增 `device/openbox_wireguard_idle_test.go`；修改 `device/send.go`；
  - `amneziawg-go v0.0.0-20260908071407-0c1c6f40ecd7`：新增 `device/openbox_amneziawg_idle_test.go`；修改 `device/send.go`、`device_v1/send.go`；
  - `nftables v0.0.0-20260426003805-208c2c1ba2cb`（批次 8 新增）：新增 `userdata/openbox_nftables_userdata_test.go`；修改 `userdata/userdata.go`（非 TLV/截断 userdata 边界保护）。

## 重放校验与构建

```sh
PYTHON=python3 sh scripts/kernels/mihomo/verify-replay.sh
```

脚本从锁文件下载官方 `mihomo-v1.19.36-upstream.tar.gz` 与锁定的重放整树源码包（自有固定 Release），校验 SHA256，应用主模块 overlay/补丁；按 `deps/baselines.json` 校验官方 `go.mod` 版本并用 Go 模块缓存获取五个基线源码，核对 module/go.mod sum 后分别应用 overlay/补丁；最后用 `scripts/kernels/lib/compare-trees.py` 比对整树（统一排除 `.orig` 等规则）。

批次 5 与批次 6 本地均通过 mihomo 重放准备、`GOOS=linux go test -c`（`adapter/outboundgroup`、`component/openbox`）与整树比对（1479/1479 一致，拆分前后树完全相同）；批次 8 本地重放得到 1583/1583 与目标树一致，对照上游 `.33` 的差异只剩 C/H 例外；`deps/nftables/userdata` 与 `deps/sing-tun` 新增用例已交叉编译并在 `.6` 实机 Linux 上通过；新整树源码由 `publish-kernel-sources` 上传固定 Release 后供 `Kernel replay` 对照锁定资产验收。

## 构建入口

`backend/packaging/build-kernels.sh` 调用本目录的 `prepare-source.sh <官方源码包> <目标树目录> [go-bin]` 生成可编译的完整树（主模块 + deps 五个分叉）。构建脚本从固定 Release 下载官方 `mihomo-v1.19.36-upstream.tar.gz`、校验 SHA256 后调用本脚本，再以 Go `1.26.11`、`with_gvisor` 编译，并写含 `upstream_ref`/`patchset_sha256` 的 BUILD-INFO。
