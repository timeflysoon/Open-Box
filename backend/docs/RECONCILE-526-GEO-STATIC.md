# v0.1.526 Geo 快照与三语分类对齐预检表

日期：2026-12-28
范围：任务书「二、待做必做项 → 6. P2 随包内核、Geo 与打包资源」第 3 条：
- Geo 快照与三语分类按 526 最终基线核对（当前 `.5/.6` geoVersion 已一致）

约束：除 A~H 外与上游 526 对齐；A~H 不得复原；保留 main 既有 Go 后端、打包器、仓库地址与 520 Docker 修正。

## 1. 静态预检（462 / main / 526）

| 项目 | 462 行为（`ref-v0.1.462` / dist） | main 现状（预检时；`.6` 为 v1.1.557） | 526 最终基线（`.5` / 上游 Release / `v0.1.526` dist） | 结论与动作 |
|---|---|---|---|---|
| 随包 Geo 快照版本 | `ref-v0.1.462/meta.json`：`geoVersion=4629f7680fca20b31396769bee282d7c1a9f3fb6` | `.6` `/opt/open-box/geodata/geodata.json`：`1cd84e0c725b0ec62338011d829b22566d9a8651`（`v1.1.557` 发布时 `check-upstream.sh` 取 MetaCubeX `sing` 分支头）；`.5` 为 `0683769f…de38`，两机不一致 | `.5` `meta.json` / `/opt/open-box/panel/server/resources/geodata/manifest.json`：`0683769f25b4b938e7242632837e846df546de38`（日期 `2026-12-22T03:27:09Z`）；上游 Release 附件 `geodata-0683769f…-sources.tar.xz`（SHA256 `e32b0cf2…d3d1`，已与 `.sha256` 核对） | 把随包 Geo 基线锁为 526 的 `0683769f…de38`：发布工作流、`check-upstream`、打包与缓存统一使用该提交，`meta.json`/`geodata.json`/`status.geoVersion` 一致 |
| Geo 分类数量 | 462 随包清单未随源码树保存；462 dist `GEO_CATALOG_VERSION=4629f768…`、GeoSite 2025 / GeoIP 260 | `.6` `geodata.json` counts：geosite 2052 / geoip 261（`1cd84e0c` 新库多出分类）；main 源码目录 1899 / 260 | `.5` manifest counts：geosite 2041 / geoip 261；526 Release 的源码包目录同样 2041 个 `geosite/*.json`、261 个 `geoip/*.json` | 采用 526 最终快照全部 2041/261 分类；不得用 462 或最新 `sing` 头 |
| 前端目录 `geo-catalog.ts` | 462 dist `geo-catalog-Dxuv9_Au.js(.gz)`：2025/260，导出 `GEO_CATALOG_VERSION=4629f768…`，三语字段齐全 | `panel/src/constant/geo-catalog.ts` 只有 1899/260，未导出 `GEO_CATALOG_VERSION`；与 526 相比缺 145 个 GeoSite（含 `@telemetry`、`category-telemetry` 等新分类）、缺 `geoip:cn-without-bgp`，多出 3 个 526 已删除的 `@ads` 分类；与现有 main 共有的分类说明文本一致 | 526 dist `geo-catalog-BENzR0Zr.js.gz`：`GEO_CATALOG_VERSION=0683769f…de38`，2041/261；1574 条有完整三语说明、467 条仅名称（`@` 变体运行时由基础名+属性文案补齐）；抽取后名称与源码包文件一一对应且排序一致 | `panel/src/constant/geo-catalog.ts` 由 526 dist 机械转换为 TS：保留全部三语描述、补 `GEO_CATALOG_VERSION` 导出、对齐 2041/261；不改 A~H 任何文案或键 |
| 三语属性说明 | 462 dist 已有 `geoCategoryAttrTelemetry` 等属性键 | main 三语已有 `geoCategoryAttrTelemetry` / `Ads` / `Cn` / `NotCn`，文本分别与 526 dist 相同；`helper/geoCatalog.ts` 已有 `telemetry` 映射（旧 `geoCatalog` 兼容） | 526 dist 同一组四属性键；`ruleFormat` 的 `ATTR_KEY` 含 `ads/cn/!cn/telemetry` | 保留这些键，不增删；仅把新分类的简体/繁体/English 描述补进目录，验证 `@telemetry` 等组合显示与搜索 |
| 生成脚本 `gen-geo-catalog.mjs` | 462 源码树未含此脚本 | 当前脚本从 `SagerNet/sing-geosite`/`sing-geoip` 的 `rule-set` 分支取 `.srs` 文件名，且输出不含 `GEO_CATALOG_VERSION`；与项目实际使用的 `MetaCubeX/meta-rules-dat` 快照不一致，无法复现 526 名单 | 526 最终目录来源为 `MetaCubeX/meta-rules-dat@0683769f…` 的 `geo/{geosite,geoip}/*.json`；目录导出版本号即该提交号 | 更新脚本：默认读取 `GEO_CATALOG_VERSION=0683769f…` 的 MetaCubeX `geo/` 树（或 `GEO_SOURCE_DIR` 本地源码目录），保留已有三语说明并输出 `GEO_CATALOG_VERSION`；运行后与 526 目录逐行一致、可重复 |
| 发布/打包链路 | 462 是上游旧发布链路 | `release-backend.yml` 的 `check-upstream.sh` 取 MetaCubeX `sing` 分支头，`build-geodata.sh` 以该提交号为 `GEODATA_REF`，缓存键、`meta.json`、`geodata.json`、`upstream-state.json` 全部随分支头漂移；v1.1.557 因此打入 `1cd84e0c` | 526 发布快照固定为 `0683769f…`，对应源码包 `geodata-0683769f…-sources.tar.xz`；源文件 `build-geodata.sh` 已有 `pinned` 分支与 `GEODATA_PIN_REF/ASSET/SHA256` | 把 `GEODATA_PIN_REF/ASSET/SHA256` 更新为 526 值；发布工作流使用 `GEODATA_SOURCE=pinned`，`check-upstream` 在 pinned 模式返回固定提交号，使缓存、状态记录、包内清单完全一致；`geodata.yml` 独立规则库发布仍可显式走 upstream |
| 真机状态接口 | 462 `/api/openbox/update/status` 暴露 `geoVersion`/`geoDate`/`geoCounts`（旧快照） | `.6` `/api/openbox/update/status`：`geoVersion=1cd84e0c…`、`geoCounts={geosite:2052,geoip:261}`；`.5` 为 `0683769f…de38`（2041/261） | 526 `.5` `/api/openbox/update/status` geoVersion=`0683769f…`，manifest counts 2041/261；上游 526 `meta.json` 记录同版本 | 部署临时构建后，两机 `/api/openbox/update/status` 与 `meta.json`/`geodata.json` 的 geoVersion/date/counts 逐项核对，规则库文件与 526 manifest 逐文件核对 |
| 测试/静态门禁 | 462 上游无 main 的 verify-i18n 断言 | main `scripts/verify-i18n.py` 三语 2793/2793/2793 通过；无目录版本断言 | 526 dist `GEO_CATALOG_VERSION=068`；目录名称与源码包清单一一对应 | 新增强断言：TS 导出的版本=068、GeoSite=2041、GeoIP=261、名单与 526 dist/geodata 源清单完全一致；`verify-i18n.py` 仍通过；`npm run type-check`/`build` 通过；Go 全量聚焦测试通过 |

## 2. 真机与收口格子

1. 本地：`node panel/scripts/gen-geo-catalog.mjs` 复跑与原文件 diff 为空；`npm run type-check`、`npm run build`；`python scripts/verify-i18n.py`；新增 Geo 目录一致性断言；`go test ./...`（Windows 既有 `internal/mihomo`/`internal/nsprobe` 例外）；workflow YAML/`sh -n`/`python -m py_compile`。
2. `.5`（526 原版）与 `.6`（临时部署构建 + 新 dist + 0683769f 规则库）：比较 `/api/openbox/status` 的 `geoVersion`/`geoDate`/`geoCounts`、`meta.json`、`geodata.json`、目录文件数与关键文件 sha256、三语下拉中 `cn-without-bgp`/`category-telemetry`/`@telemetry` 等新增项的显示与搜索、规则集/目标分流少量查询；测后恢复 `.6` 基线（v1.1.557 原 dist/geodata/meta/二进制）并核对两机哈希/health/API Key/pendingRestart。
3. 收口：更新 `backend/STATUS.md`、`backend/docs/UPSTREAM-DIFF.md`，保存 patch 至 `E:/Projects`，提交推送并查 CI；随后发布含 Geo 校准的新版本并真机核对发布资产。

## 3. 实施与真机验证结果（2026-12-28）

### 3.1 实现结果
- `panel/src/constant/geo-catalog.ts`：由 526 dist `geo-catalog-BENzR0Zr.js.gz` 机械转换为 TS，补 `GEO_CATALOG_VERSION='0683769f25b4b938e7242632837e846df546de38'`，`GEOSITE_CATEGORIES` 2041 条、`GEOIP_CATEGORIES` 261 条；467 条 @ 变体保留仅名称（运行时由基础名+属性文案组合，其中 `hypergryph@!cn` 为 526 自带独立三语说明），其余 1574 条 GeoSite + 261 条 GeoIP 保留完整三语说明；与 526 dist 相比名称/顺序/文本完全一致，移除 526 已删除的 `github@ads`/`github-copilot@ads`/`whatsapp@ads`。
- `panel/scripts/gen-geo-catalog.mjs`：名单来源改为 MetaCubeX/meta-rules-dat（默认 `GEO_CATALOG_VERSION=0683769f…`，GitHub `geo/` 子树；`GEO_SOURCE_DIR` 指向本地解包的 526 源码时离线读取 `geosite/*.json`、`geoip/*.json`）；保留已有三语说明，输出 `GEO_CATALOG_VERSION` 导出；新增 `panel/scripts/verify-geo-catalog.mjs`（`npm run check:geo`）静态门禁版本一致、数量 2041/261、排序/去重、三语列完整、526 新增/移除分类与 4 个属性键。
- `backend/packaging/versions.env`：`GEODATA_PIN_REF=0683769f…`、`GEODATA_SOURCE_ASSET=geodata-0683769f…-sources.tar.xz`、`GEODATA_SOURCE_SHA256=e32b0cf2…d3d1`（与上游 v0.1.526 Release 的 `.sha256` 一致）；`check-upstream.py` 新增 `--geodata-pin`，`check-upstream.sh` 在 `GEODATA_SOURCE=pinned` 时传入固定提交号；`.github/workflows/release-backend.yml` 顶层 env 固定 `GEODATA_SOURCE: pinned` + `OPENBOX_GEODATA_BASE=https://github.com/liandu2024/Open-Box/releases/download/v0.1.526`，使缓存键、`meta.json`/`geodata.json`、`upstream-state.json` 全部记录 0683769f（`geodata.yml` 独立发布工作流不改，仍可走 upstream）。
- 未改 A~H 文案/键，未改 Go 运行时逻辑；`docker/` 仍保持 526 对齐（前述 `install.sh --offline --archive` 的 eth0 sysctl 边界不在本项改动范围）。

### 3.2 本地验证
- 目录生成：`GEO_SOURCE_DIR=E:/tmp/geo526asset/src node panel/scripts/gen-geo-catalog.mjs` 输出 `0683769f25b4 geosite 2041(缺说明 467) geoip 261`，与转换前逐字节 `cmp` 一致；不设 `GEO_SOURCE_DIR` 走 GitHub API 路径再生成一次也逐字节一致（两次重复运行幂等）。
- `node panel/scripts/verify-geo-catalog.mjs` 通过：`0683769f…`、2041/261、bare 467；`npm run type-check` 通过；`npm run build` 通过（635 `.gz`），构建出的 `panel/dist/assets/geo-catalog-BENzR0Zr.js` 解压后 SHA256 `2084b2a30e303ad9f9dd5e07daeb4e39eba6c68864205fe6372fededc4bd4712`，与 `.5` 526 原版 dist 解压后的同文件 SHA256 完全相同（文件名/内容均与上游 526 相同）。
- `python panel/scripts/verify-i18n.py`：三语 2793/2793/2793 通过；`python -m py_compile backend/packaging/check-upstream.py`、`sh -n backend/packaging/check-upstream.sh`、`bash -n backend/packaging/build-geodata.sh`、`git diff --check` 通过；`python` 解析 `release-backend.yml` 得 env `GEODATA_SOURCE=pinned`、`OPENBOX_GEODATA_BASE=…v0.1.526`，6 jobs。
- 锁定构建：`PYTHON=python GEODATA_SOURCE=pinned sh backend/packaging/check-upstream.sh` 输出 `rules_changed=true`、`geodata_ref=0683769f25b4b938e7242632837e846df546de38`；WSL 以 526 源码包 + sing-box 1.14.4-openbox-72 运行 `build-geodata.sh`（pinned）成功：`REF=0683769f…`、`COUNTS geosite 2041 / geoip 261`，2302 份 `.srs` 与 `.5` 的 `geodata.tar.gz` 解包件逐文件 SHA256 全部相等（差异 0）。
- 打包冒烟：`build-package.sh amd64 … --version v1.1.558-test --geodata E:/tmp/geo526-build/srs --skip-kernels` 成功产出 tar.gz + `.ipk`/`.apk`；包内 `meta.json` `geoVersion=0683769f…`、`geodata/geodata.json` `version=068… counts={geosite:2041,geoip:261}`、`panel/dist/assets/geo-catalog-BENzR0Zr.js` SHA256 `2084b2a3…`（4185 文件）。
- Go：`go test ./...` 全量通过除 Windows 既有 `internal/mihomo`、`internal/nsprobe` 两个平台失败（无 Go 代码改动；其余包全部 ok）。

### 3.3 `.5` vs `.6` 真机对照（测后已恢复基线）
- 预置基线：`.6` v1.1.557 `geoVersion=1cd84e0c…8651`、`geoCounts={geosite:2052,geoip:261}`、`/opt/open-box/geodata` 2314 文件；`.5` v0.1.526 `geoVersion=0683769f…de38`、`geoCounts={geosite:2041,geoip:261}`、manifest 2302 `.srs`。
- 将本轮构建的 `panel/dist`、0683769f 的 2302 份 `.srs` + `LICENSE` + `geodata.json` 临时部署到 `.6`（只改 dist/geodata/meta，不涉及内核与数据），重启 `openbox-panel` 后：
  - `/api/health` 200；两机 `service/status` 均 `sing-box running`、`panel.running=true`、`conflicts=[]`、`pendingRestart.pending=false`。
  - `/api/openbox/update/status`：`.6` `geoVersion=0683769f25b4b938e7242632837e846df546de38`、`geoCounts.geosite=2041`、`geoCounts.geoip=261`，与 `.5` 三个字段完全一致；`geoDate` 为构建日期 `2026-12-28`（main 的 `geodata.json` 按 YYYY-MM-DD 设计），`.5` 为上游 manifest 时间戳 `2026-12-22T03:27:09Z`，属既有的打包日期语义差异，不影响快照版本/内容。
  - `.6` 远程 `/opt/open-box/geodata/*.srs` 2302 个文件 SHA256 与 `.5` `/opt/open-box/panel/server/resources/geodata/manifest.json` 的 `files` 2302 项逐项相等；`.6` 面板 `geo-catalog-BENzR0Zr.js(.gz)` 解压 SHA256 `2084b2a3…4712` 与 `.5` 同文件解压值相同。
  - 真机三语 UI 对照（Edge headless，1500×1000，`.5` 与 `.6` 各三种语言）：打开设置→目标分流→编辑 Google 规则的 GeoCategorySelect，搜索 `telemetry`（各 60 条首屏）、`category-telemetry`（5 条，含 `@cn/@!cn/@ads` 属性组合）、切 `geoip` 搜 `cn-without-bgp`（1 条）、`bitrix`（1 条）；各查询的条目名、三语说明、空态文本在 `.6` 与 `.5` 的 zh-CN/zh-TW/en-US 三组输出逐项完全相等（`ui_after['6'] == ui_after['5']`，0 差异；基线 `.6` 旧目录曾只有 2 条 `telemetry`、0 条 `category-telemetry`/`cn-without-bgp`/`bitrix`）。
- 恢复：`.6` 已还原备份的 v1.1.557 `panel/dist`、`geodata`、`meta.json` 并重启面板；`panel/dist/index.html` SHA256 回 `1cd3e3b67c186cb22e0624b39b411ca87772b3224705f69c8587e0e24ce4eb26`、`meta.json` 回 `bcd3a5a0f96d7160560430d2618df9478325d273736f3cd3299448ca9a0b6e83`、`geodata.json` 回 `1cd84e0c…`/2052/261、文件数 2314；`/tmp` 临时部署包清理，两机 `health 200`、`sing-box running`、`pendingRestart=false`、`conflicts=[]`。证据：`E:/Claude/geo526/ev/{status_after_deploy.json,ui_baseline.json,ui_after.json}`、`E:/Claude/geo526/baseline/backup6.txt`、`E:/tmp/geo526-build/build.log`、`E:/tmp/geo526-remote-srs.sha256`。
