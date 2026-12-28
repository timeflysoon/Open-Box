# v0.1.526 面板内置升级与 LuCI 本地上传安装修复预检表

日期：2026-12-28
范围：
- 面板内置升级报 `压缩包里不止一个顶层目录("BUILD-INFO.json" 与 "uninstall.sh")`
- 面板内置升级冒烟检查仍调用已改名的 `bin/openbox-backend`
- OpenWrt 25.12 LuCI「系统 → 软件包 → 上传软件包」安装未签名 `.apk` 报 `UNTRUSTED signature`（退出码 99）

约束：除 A~H 外与上游对齐；A~H 与例外 F（`uninstall.sh` 的 `openbox-panel cleanup` 段）不得改动。本轮只修升级/安装链路，不改前端、三语、内核配置与数据格式。

## 1. 静态预检（462 / main / 526）

| 项目 | 462 行为 | main 修复前 | 526 最终基线 | 结论与动作 |
|---|---|---|---|---|
| 面板内置升级解包 | `panel/server/system/updater.mjs` 把升级交给 `scripts/update.sh --detach`；`update.sh` 用 `tar -xzf` 直接解包，不按顶层目录名白名单限制 | Go `internal/update/extract.go` 只把 `manifest.json/meta.json/bin/panel/openwrt/debian/geodata/node` 判为扁平包；Release 根目录新增的 `BUILD-INFO.json`、`uninstall.sh`、`update.sh`（及 `LICENSE`/`COPYRIGHT.md`）被误判为第二个顶层目录 | `scripts/update.sh:571` `extract_tgz` 同样是 `tar -xzf`；Release 为扁平布局（`panel`、`bin`、`openwrt`、`debian`、`meta.json`、`uninstall.sh`、`update.sh` 在根） | 对齐实际发布布局：根级普通文件视为扁平包的一部分；同时存在顶层目录与根文件时拒绝，多个顶层目录仍拒绝，路径穿越/链接检查保留 |
| 面板内置升级冒烟 | `update.sh` 的 `openbox_panel_smoke` 执行 `bin/openbox-panel version` 并要求输出以 `openbox-panel ` 开头 | `internal/update/smoke.go` 仍执行 `bin/openbox-backend -version` 并检查 `openbox-backend`，但自研包已改名为 `bin/openbox-panel`，真实 v1.1.558 包在 `.6` 冒烟阶段报 `fork/exec .../bin/openbox-backend: no such file or directory` | `scripts/update.sh:264-282` `openbox_panel_smoke` 同样执行 `bin/openbox-panel version` 并匹配 `openbox-panel ` 前缀 | Go 冒烟对齐脚本/526：改跑 `bin/openbox-panel version`，检查前缀与错误文案；补单测 |
| 真实发布包解包/回滚 | 462 由 `update.sh` 解包并 `openbox_panel_smoke` | `OPENBOX_REAL_PACKAGE` 真实包测试夹具仍用旧 `bin/openbox-backend` 文件名 | 526 扁平布局 | 夹具改现代二进制名并跑 `OPENBOX_REAL_PACKAGE=v1.1.558... go test ./internal/update -run TestRealPackageRoundTrip`，验证提取→校验→提交→回滚 |
| LuCI 上传 `.apk` 安装 | 462/526 发布 `.ipk/.apk` 不带签名（上游 `scripts/repack-openwrt-pkgs.py` 文档明确 `apk add --allow-untrusted`）；文档走 SSH/安装脚本 | main 同样不带签名；ImmortalWrt 25.12.1 的 `/usr/libexec/package-manager-call` 在 apk 分支直接执行 `apk add "$@"`，未传 `--allow-untrusted`，真实 Edge 上传 v1.1.558 `.apk` 点击安装返回 `ERROR: /tmp/upload.apk: UNTRUSTED signature`、退出码 99 | 526 资产同样未签名；标准 LuCI 页面受固件脚本限制 | 增加仅针对本地 `.apk` 文件的兼容包装：保留原 `/usr/libexec/package-manager-call` 为 `.openbox-orig`，包装脚本只接管 `install` 且参数全部为已知选项 + 已存在的本地 `.apk` 文件，调用 `apk add --allow-untrusted`；其他操作/仓库包名原样交回原脚本。由面板启动自动安装（幂等），卸载 `cleanup` 还原。不改固件源文件、不伪造签名 |
| 兼容包装覆盖范围 | 无 | 初次安装时固件还没有包装器，stock LuCI 上传必然先失败一次 | 同左 | 边界：先用安装脚本/SSH 安装一次（README 现有 `apk add --allow-untrusted` 路径）后，面板启动即安装包装器；此后标准 LuCI「上传软件包」可直接升级安装。OpenWrt 24/opkg 无 `/usr/bin/apk` 自动跳过；Debian 同 |
| 面板/LuCI 页升级 `update.sh` 的 Geo 替换 | 462 的 Geo 在 `panel/server/resources/geodata/`，随 `panel` 组件替换 | main 完整包把 Geo 放根 `geodata/`，`COMPONENTS` 只有 `node panel bin openwrt debian`；v1.1.559 真机 `update.sh` 升级后 `meta.json` 已是新版但根 `geodata/` 仍是旧版（`.6` 留 `1cd84e0c…`/2052，Release 应为 `0683769f…`/2041） | 526 包同样 Geo 在 `panel/server/resources/geodata/`，`COMPONENTS` 不变（兼容上游包） | 完整包带根 `geodata/` 时才把它条件加入 `COMPONENTS`，参与两阶段 swap、回退和崩溃恢复；不带根目录的上游包保持原组件清单。修复随 v1.1.560 发布，并真机复测 `update.sh` 升级后 Geo 对齐 `.5` |
| 例外 F / 卸载清理 | 无 cleanup 段 | `scripts/uninstall.sh:308-325` 有例外 F 段，`cleanup` 子命令、`internal/cleanup`、vterm 账本/Recover/Guard 均在 | 526 无此段 | 本轮不改 `uninstall.sh`；仅在 Go `runCleanup` 末尾追加幂等还原 LuCI 包装器（失败只记录，不影响 DNS/内核/虚拟终端清理与退出码） |

## 2. 实现与本地验证

- `backend/internal/update/extract.go`：根级普通文件在尚未发现顶层目录时按扁平包接收；若已见顶层目录又出现根文件，报“同时有顶层目录…和根目录文件…”。`upgrade_test.go` 新增扁平包带 `BUILD-INFO.json/meta.json/uninstall.sh/update.sh` 用例及混合目录/根文件拒绝用例；`real_package_test.go` 改用 `bin/openbox-panel`，真实 v1.1.558 包回环通过。
- `backend/internal/update/smoke.go`：改跑 `openbox-panel version`，检查 `openbox-panel ` 前缀；新增 `TestSmokeUsesCurrentPanelBinary`。
- `openwrt/bin/package-manager-call`（包装模板）与 `openwrt/bin/luci-apk-compat.sh`（安装/还原函数，支持 sysroot 测试）：仅在 `/usr/bin/apk` 与 stock `/usr/libexec/package-manager-call` 都存在时动作；保留 `.openbox-orig`；源脚本升级覆盖包装后再次安装会刷新备份；卸载时仅在当前文件仍是包装器时还原，避免覆盖固件新脚本。
- `backend/cmd/openbox-backend/main.go` / `luci_apk_compat.go`：面板启动异步调用兼容层（OpenWrt + root + 脚本存在才动作）；`runCleanup` 末尾调用还原。`openwrt/initd/openbox-panel` 启动前同步调用一次，缩短包安装完成到可上传之间的窗口。
- 单测/静态：`gofmt`、`go vet ./cmd/openbox-backend ./internal/update`、`go test ./cmd/openbox-backend ./internal/update -count=1`、`sh -n openwrt/bin/package-manager-call openwrt/bin/luci-apk-compat.sh openwrt/initd/openbox-panel`、`git diff --check` 通过（详见 STATUS 最终记录）。
- `.6` 真机预验证（临时二进制，测后恢复）：新 Go 二进制启动后 `/usr/libexec/package-manager-call` 变为包装器、`.openbox-orig` SHA256 等于测前 `3cb9f991…b1f5`；真实 Edge headless 登录 ImmortalWrt LuCI「系统→软件包→上传软件包」，选择 Release v1.1.558 `.apk`（59.19 MiB，SHA256 `d2b09a39…3b68`），点击安装，结果框实际显示 `apk add --allow-untrusted /tmp/upload.apk`、`(1/1) Installing open-box (1.1.558-r0)`、`OK: 372.0 MiB in 412 packages`，无 `UNTRUSTED signature`，`apk info -e open-box` 生效、面板 v1.1.558、health 200。证据：`E:/tmp/luci559/ev_pre558/luci_upload_result.json` 与 6 张截图。恢复后 `.6` 回到 v1.1.557 手工基线（`uninstall.sh` 未动，例外 F 保持）。

- 追加真机发现与修复：v1.1.559 的 `.6` Open-Box/LuCI 页 `update.sh` 实测升级成功后 `version=v1.1.559`，但 `update_geo` 仍为 `1cd84e0c…`（2052/261），而 Release 内 `geodata/geodata.json` 是 `0683769f…`（2041/261）；原因即 `scripts/update.sh` 的 `COMPONENTS` 未包含根 `geodata/`。已在 `scripts/update.sh` 条件追加并在 v1.1.560 真机复验，测后 `.6` 已恢复 v1.1.557 基线。
