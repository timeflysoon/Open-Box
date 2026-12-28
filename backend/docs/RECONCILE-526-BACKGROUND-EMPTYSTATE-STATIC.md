# v0.1.526 API Key 空态加号与面板背景默认开启预检表

日期：2026-12-28
范围：
- API Key 空态按钮的图标：526 为加号，main 为右箭头
- 「前端面板」的“面板背景”：526 开启并显示默认背景图，main 在旧数据/新水合下可能显示关闭、地址为空、背景不生效
- 约束：除 A~H 外与上游对齐；A~H 与例外 F 不改；本轮只改前端组件/设置水合与默认面板设置播种，不改后端 HTTP 路由和数据结构。

## 1. 静态预检（462 / main / 526）

| 项目 | 526 官方基线 | main 修复前 | 修复 |
|---|---|---|---|
| API Key 空态按钮图标 | `panel/dist/assets/EmptyState.vue_vue_type_script_setup_true_lang-BIUtu6KB.js` 引用 `vendor-ui` 导出的 `O`；反查 `O`→`Ca`，path 为 `M12 4.5v15m7.5-7.5h-15`（Heroicons PlusIcon） | `panel/src/components/common/EmptyState.vue` 的 `action` 按钮固定用 `ArrowRightIcon`（`M13.5 4.5 21 12m0 0-7.5 7.5M21 12H3`）；API Key 空态是唯一传 `action` 的页面 | `EmptyState.vue` 改用 `PlusIcon` 并移除 `ArrowRightIcon`；ProxiesPage 的插槽用法不受影响 |
| 面板背景默认开关 | `.5` 实机 `config/custom-background-enabled=true`、`custom-background-image=local-image-1788361724032`；526 页面上“面板背景”开关为开启（可切换，非禁用） | 前端 `store/settings.ts` 默认值是 `true`，但 `panelseed/defaults/storage-defaults.json` 只有上游 80 个 key，没有 `custom-background-enabled`，服务端快照不持久化该默认；旧安装的首次 Repair 也未补开关 | 种子快照新增 `config/custom-background-enabled: "true"`（共 81 条）；`RepairKey` 升到 `openbox/repair/panel-defaults-20261228`，对“无图+空地址”的旧安装一次性补图、默认地址、开关，并在仍为前端旧默认 90/10 时改 75/7；已有图/自定义地址不动，用户之后清空背景不再补回 |
| 默认背景图 | `panel/server/defaults/background-image.txt` 为 38,939 B data URL JPEG；解码 29,187 B，SHA256 `77479b6de9584e4a904de9e9215179dd2e9b3da4ebdd0e648c79d01207a066e8`；默认地址 `local-image-1788361724032` | `backend/internal/panelseed/defaults/background-image.txt` 与 526 **字节完全一致**（同 SHA256/同地址），但单测只查前缀与长度，未锁哈希 | 增加 526 图片解码 SHA256 断言；Seed 落库 `custom-background-enabled=true` 与默认地址/图，重装后仍从库读取 |
| 首次设置水合 | 526 页面加载后设置值直接生效（背景地址/图片/透明度渲染） | `panel/src/helper/persistentStorage.ts` 的 `initializePersistentStorage` 初次用 `replaceLocalSnapshotRaw(mergedSnapshot)` 把远端快照写入 localStorage，没有派发 StorageEvent；Vue 的 `useStorage` ref 仍停在旧默认/旧缓存（`customBackgroundURL=''`、`enabled=false`），所以即使服务端已有默认图，设置页输入框仍空、根节点无 `custom-background`、背景图不显示 | 初次水合改用 `replaceLocalSnapshot(mergedSnapshot, true)` 派发 StorageEvent，让设置 ref 和背景 watcher 同步刷新；后续 `persistManagedStorageSnapshot`/`hydrateDeferredStorage` 路径保持原语义 |

## 2. 本地验证

- `go test -count=1 ./internal/panelseed ./cmd/openbox-backend -run 'TestDefaultEntriesMatchUpstream509|TestDefaultBackgroundIsUpstreamJPEG|TestSeed|TestRepair|TestFreshInstallSeedsPanelDefaults' -v`：全部 PASS；`internal/panelseed` 与 `cmd/openbox-backend` 均通过。日志 `E:/tmp/bgfix-build/focused_tests.log`。
- `go vet ./internal/panelseed ./cmd/openbox-backend` 通过；全量 `go test ./...`（`E:/tmp/bgfix-build/go_test_all.log`）仅既有 Windows `internal/mihomo` 9 项、`internal/nsprobe TestRunFailures` 失败；另有一次 `internal/update TestCommitThenRollback` 因 Windows 临时目录 `journal.json` rename `Access is denied` 偶发失败，单独重跑及 `internal/update` 包均通过。
- 前端：`npm run type-check`、`npm run build`（635 `.gz`）通过；`git diff --check` 通过。构建后 `panel/dist/index.html` SHA256 `2c8e5191…a24dd`，临时 Linux amd64 二进制 `E:/tmp/bgfix-build/openbox-panel` SHA256 `96467b8d…5f88c`。
- 静态对照 JSON：`E:/tmp/bgfix-build/static_compare.json`，526 与 main 背景图字节/地址相等，main 默认设置 81 条且 `custom-background-enabled=true`。

## 3. `.6` 真机验证与恢复

- 预置：`.6` 恢复至 v1.1.557 基线，先备份 `/opt/open-box` 到 `/tmp/bgfix-baseline.tar`（本地 `E:/tmp/bgfix-build/baseline6.tar`），再临时部署新 `openbox-panel` + 新 `panel/dist`。
- 旧数据升级：启动日志出现 `已补上随包默认面板背景(此前没有播种逻辑的老安装)`；`/api/storage` 的 `custom-background-enabled=true`、`custom-background-image=local-image-1788361724032`、`dashboard-transparent=75`、`blur-intensity=7`，`/api/background-image` 返回 38,939 B JPEG（前缀 `data:image/jpeg;base64,/9j/4AAQS`）。
- 首次水合修复前实测：开关为开、URL 输入框却为空、根节点没有 `custom-background`（复现并确认是初次水合未派发事件）；修复并重建 dist 后重测：新浏览器配置打开 `.6` 设置页，`urlValue=local-image-1788361724032`，根节点 class 含 `custom-background-75 custom-background bg-cover bg-center blur-intensity-7`，计算背景为 `url("data:image/jpeg;base64,/9j/4AAQS…`。
- 全新安装（模拟删除旧版本数据重装）：停面板、把 `/opt/open-box/data` 移到临时备份、空 `data/` 重建启动，日志 `全新安装:已写入默认面板设置 rows=82`（81 条设置 + 默认背景图）；新端口默认 2026（旧数据中的自定义端口随数据清空），`/api/storage` 返回 `enabled=true`、`image=local-image-1788361724032`、`transparent=75`、`blur=7`，`/api/background-image` 38,939 B JPEG。全新 Edge 配置打开页面：截图 `E:/tmp/bgfix-build/settings_fresh6.png` 显示绿色开关开启、地址 `local-image-17…` 及默认背景可见；`api_fresh6.png` 为空态按钮 `＋ 创建 API Key`。
- API Key 空态：`api_repaired6b.png` / `api_fresh6.png` 按钮图标为 Heroicons PlusIcon，DOM SVG path `M12 4.5v15m7.5-7.5h-15`（与 526 dist 的 `vendor-ui` 导出 `O`/`Ca` 同 path）。
- 恢复：`.6` 停面板、删除临时 `/opt/open-box` 并由 `baseline.tar` 还原、清 `/tmp/bgfix-*`；验证 `openbox-panel v1.1.557`，`meta.json`/`bin/openbox-panel`/`panel/dist/index.html`/`update.sh`/`/lib/apk/db/installed`/`/etc/init.d/openbox-panel` 哈希均与基线一致（`E:/tmp/bgfix-build/restore_verify_6.txt`）；新二进制启动时自动装的 `/usr/libexec/package-manager-call` 包装已用 `.openbox-orig` 还原，原文件 SHA256 `3cb9f991…eb1f5`，无 `/usr/libexec/package-manager-call.openbox-orig`/`/opt/open-box/.openbox-orig`；`.5` 未改，仍 v0.1.526、health 200。
- 边界：`EmptyState` 的 PlusIcon 只影响传 `action` 的 API Key 空态；背景开关保留与 526 相同的可切换语义，默认/种子为开启；清空背景后不会被 Repair 重新塞回。前端无自动化单测框架，本项以真实浏览器 DOM/截图验收。
