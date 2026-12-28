# v0.1.526 内核版本“未知/内核版本不可用”根因与修复

日期：2026-12-28
范围：后端 `/api/openbox/kernel/version` 与 `/api/openbox/update/status` 的 sing-box/mihomo 版本探测缓存。

## 1. 现象与定位

- `.6`（v1.1.563）实际二进制均在且可执行：
  - `/opt/open-box/bin/sing-box version` 输出 `sing-box version 1.14.4-openbox-72`
  - `/opt/open-box/bin/mihomo -v` 输出 `Mihomo Meta v1.19.34-openbox.33 ...`
  - `/opt/open-box/meta.json` 也是 `1.14.4-openbox-72` / `v1.19.34-openbox.33`。
- 但修复前接口：
  - `GET /api/openbox/kernel/version` → `{"kernel":"sing-box","mihomoAvailable":true,"mihomoInstalled":true,"ok":false,"raw":"","version":""}`
  - `GET /api/openbox/update/status` → `singboxVersion:""`、`mihomoVersion:""`
  - 页面因此显示“内核版本：未知”并弹出“内核版本不可用”。
- 重启面板后同一接口立刻返回 `ok:true`, raw 为 `sing-box version 1.14.4-openbox-72 ...`，`update/status` 两版本恢复，证实在进程内被失败结果缓存锁死，不是二进制缺失/权限/打包问题。

## 2. 根因与修复

`backend/internal/singbox/version.go` 的 `cachedVersion(kind, exe, run)` 以二进制 `size+mtime` 为缓存键。原实现把 `run()` 的返回值（包括 `OK=false`、`Raw=""`）一律写入缓存。一次请求被取消、升级替换瞬间 `fork/exec` 瞬时失败或内核暂不可执行时，失败结果会一直命中缓存，直到面板重启或二进制 size/mtime 变化；页面刷新也不会恢复。

修复：`cachedVersion` 仅在 `v.OK` 为真时写入缓存；所有失败（取消/超时/临时权限/输出异常）直接返回、不缓存，下一次请求重新探测。成功结果仍按 `size+mtime` 缓存，命中时不会重复起子进程。

## 3. 验证

- 新增 `TestVersionProbeCanceledFailureNotCached`（sing-box/mihomo 已取消 context 的首次探测返回失败，下一次正常 context 必须重新探测成功）与 `TestVersionProbeTransientFailureRetried`（同一路径且大小/mtime 不变，首次脚本临时退出 1、第二次必须重试成功）。
- Windows 本地 `go test -count=1 ./internal/singbox ./internal/api/service ./internal/update ./cmd/openbox-backend` 与 `go vet` 通过（shell 假内核测试在 Windows 跳过）。
- `.6` Linux 上运行交叉编译的 `singbox.test`：`TestVersionProbeCanceledFailureNotCached`、`TestVersionProbeTransientFailureRetried`、`TestVersionCacheInvalidatesOnBinaryChange`、`TestReadKernelVersion`、`TestReadMihomoVersion` 全部 PASS。
- `.6` 修复前接口 `ok:false`；重启面板（清空进程内缓存）后 `GET /api/openbox/kernel/version` `ok:true`/`version=sing-box version 1.14.4-openbox-72`，`update/status` 返回 `singboxVersion=1.14.4-openbox-72`、`mihomoVersion=v1.19.34-openbox.33`。新代码保证之后瞬时失败不会再把缓存锁死。
