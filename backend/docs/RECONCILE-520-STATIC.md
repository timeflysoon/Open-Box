# v0.1.520 静态预检表（462 / main / 526）

范围：v0.1.520 发布项「Docker 开启伪装时排除 openbox-tun 接口流量以保持 Full Cone UDP；Debian/Ubuntu 旁路由启动内核关闭 send_redirects、停止内核还原」（P1 DNS 接管、缓存残留与旁路由网络，按例外 H 不含多 WAN）。
结论：2 项均需对齐；462 为旧行为，526 为增量目标。Docker/Debian 运行时在 `.5`/`.6`（OpenWrt）不存在，按既有已确认的「Docker 运行时无法验收」执行脚本级、真实设备 shell/nft 语法与 fake root 行为验证，并在 STATUS 明示环境边界。

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| Docker 转发伪装排除 openbox-tun（Full Cone） | `docker/bin/entrypoint:17-25`：`table ip openbox_docker` 的 `postrouting` 仅 `meta iif != 0 oifname "eth0" masquerade`，未排除 `openbox-tun` | `docker/bin/entrypoint:17-25` 与 462 相同（无 `iifname` 排除） | `docker/bin/entrypoint:17-26`（v0.1.526）：注释说明排除 `openbox-tun` 防止局域网终端 Full Cone/STUN/WebRTC 异源新入向 UDP 源 IP 被改写；规则为 `meta iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade` | 源码与 526 逐字 diff（仅本项）；`sh -n`；在 `.6` 真实内核 `nft -c` 校验带/不带排除的规则语法；fake `nft` harness 确认 `OPENBOX_MASQUERADE=1` 时提交的规则含 `iifname != "openbox-tun"`、`=0` 时不提交 |
| Debian/Ubuntu 旁路由 send_redirects 开关与还原 | `debian/bin/openbox-ctl:214-242`（`openbox_enable_forward`/`openbox_restore_forward`）：仅读写 `/proc/sys/net/ipv4/ip_forward`、`/proc/sys/net/ipv6/conf/all/forwarding`，用 `sysctl -q -w`，不处理 send_redirects | `debian/bin/openbox-ctl:228-256`：与 462 相同，直接写死 `/proc` 路径、不处理 send_redirects、无 env 测试入口 | `debian/bin/openbox-ctl:369-468`（v0.1.526）：支持 `OPENBOX_PROC_SYS_NET_IPV4`/`OPENBOX_PROC_SYS_NET_IPV6`/`OPENBOX_PROC_SYS_NET_IPV4_CONF` 覆盖；可写文件直接写否则回退 sysctl；启动遍历 `conf/*/send_redirects`，跳过 `lo`、`openbox-tun`、非法名和 >15 字符名，仅原值 `1` 记 `send_redirects:<scope>=1` 并改 `0`；停止按记录还原 `1` 并删状态文件，支持已写过的 `ipv4=0`/`ipv6=0`/`send_redirects:*=1` 状态 | 源码与 526 目标函数逐字 diff（保留例外 H，不引入 WAN 清理）；`sh -n`；fake proc 树覆盖 v4/v6 开关与不改原值/追加状态/还原；send_redirects 的 `lo`/`openbox-tun`/非法名/超长名/已为 0/带点接口名/可写与只读回退；`.5` 526 原函数与 `.6` 新函数在真实设备 busybox sh 下同组用例逐项输出一致 |

## 真机待补（环境阻塞，未完成）

已完成：`.5` / `.6` 真实 busybox sh fake-proc 用例各 43/43、真实内核 `nft -c` 与 fake nft 捕获规则一致、仓库本地 shell 测试 47 项通过。以下两项因 `.5` / `.6`（OpenWrt）没有 Docker 引擎和 Debian systemd 而未执行，不宣称已通过：

| 待验项 | 需要的环境 | 验收标准 | 当前状态 |
|---|---|---|---|
| Docker 容器 Full Cone / STUN / WebRTC | 带 Docker 引擎的 Linux 主机，容器使用独立网卡与 `openbox-tun`，另一网段终端 | `OPENBOX_MASQUERADE=1` 时 `table ip openbox_docker` 生效且 `openbox-tun` 入向不伪装，LAN 终端异源 UDP 回程源 IP 不被改写；`=0` 时不生成该表；STUN/WebRTC 结果与 v0.1.526 一致 | 未执行：`.5`/`.6` 为 OpenWrt，无 `docker` |
| Debian/Ubuntu 旁路由 systemd 启停 | 带 systemd 的 Debian/Ubuntu 主机，至少一个非 `lo`/`openbox-tun` 合法接口原 `send_redirects=1` | `openbox-ctl start` 后各接口为 `0` 且状态文件记录 `send_redirects:<scope>=1`；`stop` 后还原 `1` 并删状态文件；只读文件走 `sysctl` 回退；重复启停幂等 | 未执行：`.5`/`.6` 无 systemd |
