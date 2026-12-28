# 526 订阅删除耗时与添加订阅忙碌底栏静态预检

日期：2026-12-28；验收基准：官方 v0.1.526（`.5` 真机 + `E:/tmp/up526-panel` / `E:/tmp/up526full`）。462 仅作语义参考。

## 静态预检表

| 项目 | 462 明文 | main 修复前 | 526（验收） | main 对齐结果 |
| --- | --- | --- | --- | --- |
| 删除订阅是否等待热更新 | `panel/server/api/subscriptions.mjs` DELETE：`applyIfChanged(changed)` → `await applyNow()`，响应带 `applied` | `backend/internal/api/subscriptions/subscriptions.go` DELETE：`h.appliedFor(changed)` → `hotSvc.RunNow(ctx)`，响应带 `applied` | `configapi.(*Service).handleSubscriptionDelete`：`notifySubscriptionsChanged` 后 `if changed && applyNow != nil { runApplyNow(...) }`，响应带 `applied` | 保持同步热更新与 `applied` 语义不变 |
| 删除热更新中 Mihomo 规则集 provider | 未作为验收依据 | 每次 `MihomoBuild` 都对所有带 `.srs` 源文件的 tag 调 `Converter.Convert`，逐个 `sing-box rule-set decompile` + `mihomo convert-ruleset`，无内存缓存；`.6` 实测 `Converter.Convert` 约 8.36s | `kernel.(*Manager).PrepareMihomoRuleProviders` 使用 `sourceFileCacheFingerprint`（源 `.srs` 内容 sha256）+ `boundedLRU`（Get/Put/Delete）缓存 provider；目标 provider 文件存在且源指纹未变时不再转换 | `mihomo.Converter` 增加同一口径的源指纹缓存：命中且目标文件存在直接复用；源变更或文件被清理则重新转换 |
| 删除确认按钮 spinner | — | `SubscriptionsPage.vue` `#footer` 确定按钮：`deleting` 时 `loading loading-spinner loading-xs` | `SubscriptionsPage` 的 `#footer` 确定按钮：`geQuotaForFrozenSpx`（deleting）时 `loading loading-spinner loading-xs`，结构与 main 相同 | 不新增/不减 spinner；耗时下降后转圈自然缩短 |
| 添加订阅底栏忙碌图标 | — | `AddSubscriptionDialog.vue` 底栏：`loading loading-spinner loading-xs text-primary shrink-0` + 阶段文案；`subscriptionProgressPercent` 对单条 URL 也返回 88/92/96/98，渲染绿色确定进度条 | 同样 `loading loading-spinner loading-xs text-primary shrink-0`；进度 helper 仅在总条目数 > 1 时计算百分比（`oeProbeForEagerK22 > 1`），单条/未知条数为 `null`，模板仅 `v-if="percent !== null"` 时画进度条 | `subscriptionProgressPercent` 增加 `total <= 1` 返回 `null`；单条保存时仅 spinner +「正在热更新到内核…」，无进度条 |
| 保存按钮 spinner | — | `loading loading-spinner loading-xs`，`saving` 时显示并禁用 | 同款 `loading loading-spinner loading-xs`，`saving` 时显示并禁用 | 保持一致 |

## 关键实测

- 静态反汇编：526 `handleSubscriptionDelete`（0x10856a0）在 `notifySubscriptionsChanged` 后调用 `runApplyNow`；`PrepareMihomoRuleProviders`（0xcdda80）调用 `sourceFileCacheFingerprint`（0xd1b3e0，sha256 文件内容）和 `boundedLRU.Get/Delete/Put`；`runApplyNow` 同步调用 `kernel.(*Manager).HotApplyNow` → `HotApplier.RunNow`。
- 526 前端 `SubscriptionsPage` 删除按钮 spinner 类名：`loading loading-spinner loading-xs`；`AddSubscriptionDialog` 底栏图标类名：`loading loading-spinner loading-xs text-primary shrink-0`，且进度百分比函数外层条件为 `pQuotaForRemoteW1g?.total > 1 || gNestedPoolCfg214th > 1`（即 `total > 1`）。
- 修复前 `.6`（v1.1.569 原二进制，内核 mihomo，临时订阅 API 实测）：添加 9852ms、删除 9816ms；重复添加/删除约 9.7s。临时插桩构建（`-overlay`，不改仓库）显示：`BuildConfig` 10.17s，其中 `Converter.Convert` 8.36s、`BuildEntryDirect` 缓存命中 0ms、`PUT /configs?force=true` 约 80–100ms、`dnsSync.Reflow` 约 0.78s。
- 修复前对照：`.5`（526，sing-box）同一临时订阅 API 删除 3303ms；临时切到 526 mihomo 后删除 4232ms（仅用于对照，测后恢复 sing-box）。526 自身也有删除等待，但 main 修复前因每次重转全部规则集额外多出约 5–6 秒。
- 修复后 `.6`（临时新二进制 + 新 dist）：同一临时订阅 API 添加 1500ms、删除 1388ms；第二轮添加 1414ms；headless Edge 真实 UI 删除端到端 1728ms（修复前约 9.8s 量级）。保存单链接时 `saveStates` 中阶段「正在热更新到内核…」的 `hasProgress=false`，`spinnerClass=loading loading-spinner loading-xs text-primary shrink-0`，保存按钮 `saveBtnSpinner=true`；截图见 `C:/Users/admin/RaccoonWork/busy_new_during_save.png`。
- 多链接回归：`subscriptionProgressPercent` 在 `total=2/4` 时仍返回 98/43 等确定百分比，单条 `total<=1` 返回 `null`。
- 测后恢复：`.6` 二进制 sha256 `6cec2eec…d36a1e`（v1.1.569 原包）、dist 恢复原备份（`SubscriptionsPage-CHO_xIL-.js`），订阅 1 条启用 1 条、内核 mihomo 运行、`pending=false`；`.5` 恢复原 `sing-box`、订阅 1 条启用 0 条、`pending=false`。`.6` 临时测试订阅均已删除。

## 变更文件与验证

- `backend/internal/mihomo/rulesets.go`：`Converter` 增加按 tag 的 provider 缓存，源 `.srs` 指纹 (`sha256:<hex>`) 未变且目标文件存在时复用；源变更、目标被清理或转换失败时不会命中旧缓存。
- `backend/internal/mihomo/rulesets_test.go`：新增 `TestConverterCachesBySourceFingerprint`（首次转换、源未变不转不写、单源变更只重转该源、目标文件删除后重转）；既有转换用例保持。
- `panel/src/helper/subscriptionProgress.ts`：仅 `total > 1` 计算确定百分比。
- 本地验证：Linux 测试二进制（WSL 执行，cwd 为包目录）`internal/mihomo` 全量 PASS、`internal/hotapply` PASS、`internal/kernelgen` PASS；`go vet ./internal/mihomo ./internal/kernelgen ./internal/hotapply ./cmd/openbox-backend` 通过；panel `vue-tsc --noEmit`、`vite build` + `precompress-dist.mjs` 通过；Prettier 检查通过。未改 `uninstall.sh`/例外 F，未提交 `backend/internal/nodequality/tmp_verify5_test.go`。
