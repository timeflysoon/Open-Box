# 内核源码与补丁集

这里存放**官方上游内核源码 + Open-Box 补丁**，构建时从锁清单读取版本、从固定 Release 下载源码并重放。

## 目录

- `kernels.lock.json`：唯一基线锁。记录基线来源 v0.1.511、当前补丁版本（批次 8：`1.14.4-openbox-72` / `v1.19.34-openbox.33`，对齐上游 v0.1.526；保留 main 的 A~H 例外）、官方上游源码资产（`upstream`）及镜像位置（`mirror`）。
- `sing-box/`：sing-box 的 Open-Box 补丁集、`prepare-source.sh`、`versions.sh` 与 `verify-replay.sh`（批次 1 已迁入）。
- `mihomo/`：mihomo 的主模块 overlay/8 个主题补丁与 `deps/` 五个分叉补丁（批次 2–3 迁入，批次 6 按主题拆分，批次 8 新增 `deps/nftables`）。
- `lib/`：共享重放比对脚本 `compare-trees.py`、排除规则 `compare-rules.txt` 与补丁集哈希脚本 `patchset-hash.py`（sing-box/mihomo 复用）。

## 构建与补丁集哈希（批次 4）

- `backend/packaging/build-kernels.sh` 不再解压 511 已打补丁整包：先按 `kernels.lock.json` 从固定 Release 下载官方源（`upstream.url`/`sha256`），再重放 `scripts/kernels/<kernel>/`（sing-box 走 `prepare-source.sh`；mihomo 走 `mihomo/prepare-source.sh`，含 `deps/` 五个分叉）。
- `patchset-hash.py` 计算确定性 `patchset_sha256`：固定路径集合、路径排序、文本统一 LF、不计时间/权限；`kernels.lock.json` 记录 `upstream_ref` 与 `patchset_sha256`，resolver/CI 会校验锁值与实际文件一致。
- `kernel-fingerprint.sh` 的指纹包含修订号、官方 upstream ref、官方源 SHA256、补丁集 SHA256、tags、Go 版本、ISA、架构；官方源不变但补丁变会换指纹。缓存目录同样含官方源 SHA 与补丁集 SHA。
- 每内核 BUILD-INFO 记录 `source`（`official-source+patchset-replay`）、`upstream_repo`、`upstream_ref`、`patchset_sha256`；根 BUILD-INFO 的 `kernel_source` 汇总 `upstream_refs` 与 `patchset_sha256`。
- `check-upstream` 保留作者仓库（`liandu2024/Open-Box`）与备份仓监测，同时新增官方 `SagerNet/sing-box` / `MetaCubeX/mihomo` 最新稳定 tag 提示（`official_*_ref` / `lock_*_upstream_ref`），不自动改锁。

## 源码 Release

所有内核源码资产统一放在本仓库固定 Release tag **`mihomo_sing-box`**（pre-release，不占用 `releases/latest`）：

- 下载 URL 前缀：`https://github.com/timeflysoon/Open-Box/releases/download/mihomo_sing-box/<asset>`
- 锁文件里 SHA256 以**自有镜像件**为准；上游 `archive/refs/tags` 或 `codeload` 的自动生成包哈希不保证永久稳定，`upstream_url` 只作来源记录，构建不直接读上游。
- 资产名必须带版本/补丁号，同名文件不覆盖；
- `.github/workflows/kernel-sources.yml` 只按 `kernels.lock.json` 下载、校验 SHA256 并上传缺的资产（`--clobber=false`），同名已存在时校验后跳过。
- 重放后的整树源码：批次 4 的 `sing-box-1.14.4-openbox-68-source.tar.gz`（`0fd481d1…9d1b`）与 `mihomo-v1.19.34-openbox.29-source.tar.gz`（`bd30b944…a176`）已上传固定 Release；批次 5 锁定 `sing-box-1.14.4-openbox-69-source.tar.gz`（`1635d5cc…fb74`）与 `mihomo-v1.19.34-openbox.30-source.tar.gz`（`741480c5…f52d`）；批次 6 主题拆分后 mihomo 升为 `mihomo-v1.19.34-openbox.32-source.tar.gz`（SHA256 `ba731b0b…093b`，与批次 5 整树 1479/1479 完全一致）；批次 7 合入 v0.1.522 直连应答修复后 sing-box 升为 `sing-box-1.14.4-openbox-70-source.tar.gz`（SHA256 `3301dac7…75d86f0`）；批次 8 合入上游 v0.1.526 后 sing-box 升为 `sing-box-1.14.4-openbox-72-source.tar.gz`（SHA256 `b1a1bb0e5234a91ec5a4d21346c0f6eeba44ce0d4a128f7b575db844464ed5e0`）、mihomo 升为 `mihomo-v1.19.34-openbox.33-source.tar.gz`（SHA256 `6a05fc93b0ff1953f927e5f4dee1135cb7a25f4b0a1a3a253de48178724d5483`）；新整树由本次 `publish-kernel-sources` 上传固定 Release，`kernels[].url`/SHA 与重放校验按锁定资产验收。旧的 `v0.1.511` 备份包仍保留作历史对照。

## 重放校验

```sh
PYTHON=python3 sh scripts/kernels/sing-box/verify-replay.sh
```

脚本从锁文件读取官方 `sing-box-v1.14.4-upstream.tar.gz` 与锁定的重放整树源码包（`kernels.sing-box.url`，自有固定 Release），校验 SHA256，按 `prepare-source.sh` 重放，再用 `lib/compare-trees.py` 逐文件比对。排除规则统一放在 `lib/compare-rules.txt`（临时产物、`.orig`、权限位/时间戳、文本 CRLF 归一化；旧 511 包额外打包的 `open-box-patch/**` 仍在规则中）。CI 由 `.github/workflows/kernels-replay.yml` 只在 `scripts/kernels/**` 相关路径变化时触发并使用缓存。

## 作者发布新版时

独立维护后不逐版自动跟随作者，也不做自动重生成补丁脚本：需要参考时将作者新源码包与 511 基线做一次手动 diff，挑出需要的改动手工合入 `overlay/` 或 `patches/`，再跑重放校验与回归。

## 批次进度

- 批次 0（已完成，2026-12-17）：目录骨架、统一锁清单、官方上游源码登记、固定 Release 上传工作流已提交；`scripts/kernels/kernels.lock.json` 为唯一正本。`kernel-sources` run #2 成功，固定 Release 已上传两个官方源码包且从自有 Release 复算 SHA256 与锁一致（sing-box `0958ccd2…`、mihomo `e3284a44…`）。
- 批次 1（已完成，2026-12-17）：`sing-box/` 已迁入 184 个补丁集文件；`versions.sh`/`prepare-source.sh` 改从自有固定 Release 读取官方源码；`verify-replay.sh` 本地重放与 511 基线 2383/2383 文件一致（缺失 0、多出 0、变更 0）；GitHub Actions `Kernel replay` 成功，`Backend` CI 成功。
- 批次 2（已完成，2026-12-17）：`mihomo/overlay/` 迁入 48 个新增非 `.orig` 文件；`mihomo/patches/series` + `0001-openbox-main.patch` 包含 70 个被修改官方文件（含 `go.mod`/`go.sum`）；丢弃 6 个 `.orig`；`verify-replay.sh` 本地重放对 511 主模块 1098/1098 文件一致（排除 `deps/**`、`.orig`）；GitHub Actions `Kernel replay`（mihomo + sing-box）与 `Backend` CI 均成功。
- 批次 3（已完成，2026-12-17）：`mihomo/deps/baselines.json` 记录官方 `v1.19.34 go.mod` 的四个依赖版本与 sum；`deps/{sing-tun,mipstack,wireguard-go,amneziawg-go}` 各自 overlay（各 1 个新增测试）+ 独立补丁（分别修改 6/1/1/2 个文件）+ series；`verify-replay.sh` 扩展为下载模块、校验版本/sum、重放整树；本地全树 1482/1482 文件一致（排除 6 个 `.orig`），缺失/多出/变更 0；GitHub Actions `Kernel replay`（mihomo + sing-box）与 `Backend` CI 均成功。
- 批次 4（已完成，2026-12-17）：构建流水线切到官方源 + 补丁集重放（sing-box/mihomo 均本地实编成功）；锁增加 `upstream_ref`/`patchset_sha256` 并加 `patchset-hash.py`；指纹与缓存键计入补丁集哈希；BUILD-INFO 增加 `upstream_ref`/`patchset_sha256`/官方 `upstream_repo`；`check-upstream` 两边都盯；`publish-kernel-sources` 成功上传重放整树源码到固定 Release，`kernels[].url`/SHA 已切固定 `mihomo_sing-box`；`Kernel replay`/`Backend` CI 成功。
- 批次 5（2026-12-18，内核层、本地重放验证与 .5/.6 真机抽样回归完成）：删除内核业务优选（只按 C 具体文件/引用删除，保留 `ipTypeBusiness`）；C 全范围残留扫描见 `backend/docs/KERNEL-LOCK.md`；生成器代码无相关字段。sing-box 受影响包测试与 mihomo 交叉编译通过；版本升至 `1.14.4-openbox-69` / `v1.19.34-openbox.30`，补丁集哈希和锁定整树 SHA 已更新。
- 批次 6（已完成拆分并本地重放一致，随提交由 publish/CI 验收）：mihomo 主补丁拆为 8 个主题补丁；补丁集 SHA `2b3b3537…0060`、版本 `v1.19.34-openbox.32`；拆分后重放树与批次 5 树 `1479/1479` 完全一致，Linux 交叉编译通过。
- 批次 7（v0.1.522 直连应答修复，本地重放/测试/打包完成，随提交由 publish/CI 验收）：sing-box 合入 522 直连应答 lease/heap/evict/retry 修复与 nftables `OpenBoxLookupSetElement`，`prepare-source.sh` 拷贝新文件并运行 `DirectAnswerLookup` 测试；补丁集 SHA `b369700a…2867`、版本 `1.14.4-openbox-70`、整树 `sing-box-1.14.4-openbox-70-source.tar.gz`（SHA256 `3301dac7…75d86f0`）；522 新增 `common/openbox` 用例通过、Linux 测试二进制交叉编译通过。
- 批次 8（v0.1.526 随包内核升级，本地重放/构建/真机对比完成，随提交由 publish/CI 验收）：sing-box 升 `1.14.4-openbox-72`（补丁集 SHA `87a3bd07…75d7`、整树 `b1a1bb0e…ed5e0`，合入 nftables userdata 边界修复、probe/urltest start barrier、DNS TTL 上限、带宽 518 放宽、memory RSS、rule_set 共享 watcher 等非 C/H 变更）；mihomo 升 `v1.19.34-openbox.33`（补丁集 SHA `f69a636f…441c`、整树 `6a05fc93…5483`，新增 `deps/nftables` userdata 修复、masque NodeResolver、sing-tun legacy iptables/auto-redirect pass mark、bandwidth 518 放宽与结构化 409，保留 main 既有 deps 补丁）；重放与目标树逐文件一致、Linux amd64/arm64 构建通过；`.5` 原版与 `.6` 临时部署逐项对比后恢复两机基线。业务优选 C 与多 WAN H 未引入。详见 `backend/docs/RECONCILE-526-KERNELS-STATIC.md` 与 `backend/STATUS.md`。
