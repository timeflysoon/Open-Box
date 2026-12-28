# 526 订阅节点卡片悬停/选中底色静态预检

日期：2026-12-29；验收基准：官方 v0.1.526（`.5` 真机 + 526 dist `index-DWevO_9P.css.gz` / `SubscriptionsPage-*.js.gz`）。462 仅作参考（`E:/tmp/up462dist` 的 `index-CUONdKrl.css.gz`）。

## 静态预检表

| 项目 | 462 | main 修复前 | 526（验收） | main 对齐结果 |
| --- | --- | --- | --- | --- |
| `--app-interactive-hover` 基础值 | `:root` `#f1ead6` | `:root` `#f1ead6` | `:root` `#f1ead6` | 一致，未改 |
| 亮色 emerald 的悬停底色 | 不在暗色列表，继承 `#f1ead6` | 被 `[data-theme='emerald'], [data-theme='forest']` 误设成 `#264b3d` | `#f1ead6`（暗色列表不含 emerald） | 拆开规则：仅 `[data-theme='forest']` 使用 `#264b3d`，emerald 保持 `#f1ead6` |
| 暗色 forest 的悬停底色 | 暗色主题列表 `#264b3d` | `#264b3d` | `#264b3d` | 保持 `#264b3d` |
| 订阅节点卡片悬停样式 | `sm:hover:bg-(--app-interactive-hover)!` | 同左（`ProxyNodeCard.vue`） | 同左 | 不改组件，随 token 对齐 |
| 选中（active）节点卡片底色 | v-segmented 滑动高亮 `.seg-highlight` 用 `--seg-bg`/`--color-primary`，无卡片自身强制底色 | `main.css` 残留 `#app-content .proxy-node-card-active { background-color: var(--color-primary) !important; }` | 无该强制规则；高亮为 emerald light green，悬停时 `--seg-bg: var(--app-interactive-hover)` | 删除 main 残留旧规则，回到 526 的滑动高亮规则 |
| 卡片文字/边框/圆角 | 文字 `text-base-content`，边框 `--app-card-border`，圆角 `--app-radius-card` | 同左 | 同左 | 未改，保持不变 |

## 关键文件与实测

- 526 CSS（`.5` `/opt/open-box/panel/dist/assets/index-DWevO_9P.css.gz`）：
  - `:root{...--app-interactive-hover:#f1ead6...}`；
  - `:is([data-theme=dark],...,[data-theme=forest],...){--app-interactive-hover:#264b3d}`，列表不含 `emerald`；
  - 无 `.proxy-node-card-active{background-color:var(--color-primary)!important}`；`seg-card:has(.proxy-node-card-active.seg-on:hover){--seg-bg:var(--app-interactive-hover)}`。
- 462 CSS（`index-CUONdKrl.css.gz`）：同上，`:root #f1ead6`，暗色列表（含 forest、不含 emerald）`#264b3d`，无强制 active 卡片底色规则。
- `.5`（526，sing-box）live 计算样式（headless Edge，订阅管理页展开订阅、鼠标移至节点卡片）：
  - 卡片普通态 `backgroundColor=oklch(0.93 0 0)`，文字 `oklch(0.35519 0.032 262.988)`；
  - 悬停态 `backgroundColor=rgb(241, 234, 214)`（即 `#f1ead6`），文字仍为 `oklch(0.35519 0.032 262.988)`，边框 `color(srgb 0.200037 0.235309 0.301836 / 0.14)`；
  - 代理页选中卡片 normal 高亮 `oklch(0.76662 0.135 153.45)`，悬停高亮 `rgb(241, 234, 214)`，卡片本身 `rgba(0,0,0,0)`（`.seg-clipped .seg-on` 透明，由高亮块绘制）。
- `.6`（进入本轮时已是 v1.1.570，mihomo；临时仅替换 `panel/dist`，二进制文件未动）：
  - 修复前 live：悬停 `backgroundColor=rgb(38, 75, 61)`（`#264b3d`），文字仍为深色 `oklch(0.35519 0.032 262.988)`，深底深字不可读；
  - 修复后 live：悬停 `backgroundColor=rgb(241, 234, 214)`，文字/边框/非悬停背景与 `.5` 一致；截图 `node_bg_6_hover_before.png` / `node_bg_6fix_hover.png` / `node_bg_5_hover.png` 目视确认一致。
- 本地构建后静态断言（`panel/dist/assets/index-OYgIO-Nl.css`）：`:root` 保留 `--app-interactive-hover:#f1ead6`；仅 `[data-theme=forest]` 覆盖 `#264b3d`；`proxy-node-card-active{background-color:var(--color-primary)` 旧规则计数 0。
- 测后恢复：`.6` 从测前备份 `panel-dist-before-hover-571.tar.gz` 恢复原 dist（`index-BgxJAZDW.css`、`SubscriptionsPage-Bx0YiTEx.js`），二进制 sha256 `69b3d96a…7b5e399e8`（v1.1.570），面板 ready，订阅 1 条启用 1 条、内核 mihomo 运行、`pending=false`；`.5` 未改，526/sing-box 运行、订阅 1 条、`pending=false`。

## 变更文件与验证

- `panel/src/assets/main.css`：拆分 `[data-theme='emerald'], [data-theme='forest']` 的 `--app-interactive-hover`，仅暗色 forest 使用 `#264b3d`；删除已过时的 `.proxy-node-card-active` 强制实心底色规则。
- 本地验证：`prettier --check src/assets/main.css`、`vue-tsc --noEmit`、`npm run build`（vite + precompress，635 个 `.gz`）通过；无 Go 代码改动。
- 真机：`.6` 临时新 dist 与 `.5`（526）逐项对照订阅卡片悬停/文字/边框/非悬停背景；测后 `.6` 已恢复测前 v1.1.570 基线，`.5` 未改；未触碰 `uninstall.sh` / A~H 例外。
