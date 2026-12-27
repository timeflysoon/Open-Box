# v0.1.520 静态预检表（462 / main / 526）

范围：v0.1.520 发布项「Docker 开启伪装时排除 openbox-tun 接口流量以保持 Full Cone UDP；Debian/Ubuntu 旁路由启动内核关闭 send_redirects、停止内核还原」（P1 DNS 接管、缓存残留与旁路由网络，按例外 H 不含多 WAN）。
结论：2 项均需对齐；462 为旧行为，526 为增量目标。Docker/Debian 运行时在 `.5`/`.6`（OpenWrt）不存在，按既有已确认的「Docker 运行时无法验收」执行脚本级、真实设备 shell/nft 语法与 fake root 行为验证，并在 STATUS 明示环境边界。

| 项目 | 462 行为（文件:行号 / 函数名） | main 现状 | 预测 526 | 需要测的格子 |
|---|---|---|---|---|
| Docker 转发伪装排除 openbox-tun（Full Cone） | `docker/bin/entrypoint:17-25`：`table ip openbox_docker` 的 `postrouting` 仅 `meta iif != 0 oifname "eth0" masquerade`，未排除 `openbox-tun` | `docker/bin/entrypoint:17-25` 与 462 相同（无 `iifname` 排除） | `docker/bin/entrypoint:17-26`（v0.1.526）：注释说明排除 `openbox-tun` 防止局域网终端 Full Cone/STUN/WebRTC 异源新入向 UDP 源 IP 被改写；规则为 `meta iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade` | 源码与 526 逐字 diff（仅本项）；`sh -n`；在 `.6` 真实内核 `nft -c` 校验带/不带排除的规则语法；fake `nft` harness 确认 `OPENBOX_MASQUERADE=1` 时提交的规则含 `iifname != "openbox-tun"`、`=0` 时不提交 |
| Debian/Ubuntu 旁路由 send_redirects 开关与还原 | `debian/bin/openbox-ctl:214-242`（`openbox_enable_forward`/`openbox_restore_forward`）：仅读写 `/proc/sys/net/ipv4/ip_forward`、`/proc/sys/net/ipv6/conf/all/forwarding`，用 `sysctl -q -w`，不处理 send_redirects | `debian/bin/openbox-ctl:228-256`：与 462 相同，直接写死 `/proc` 路径、不处理 send_redirects、无 env 测试入口 | `debian/bin/openbox-ctl:369-468`（v0.1.526）：支持 `OPENBOX_PROC_SYS_NET_IPV4`/`OPENBOX_PROC_SYS_NET_IPV6`/`OPENBOX_PROC_SYS_NET_IPV4_CONF` 覆盖；可写文件直接写否则回退 sysctl；启动遍历 `conf/*/send_redirects`，跳过 `lo`、`openbox-tun`、非法名和 >15 字符名，仅原值 `1` 记 `send_redirects:<scope>=1` 并改 `0`；停止按记录还原 `1` 并删状态文件，支持已写过的 `ipv4=0`/`ipv6=0`/`send_redirects:*=1` 状态 | 源码与 526 目标函数逐字 diff（保留例外 H，不引入 WAN 清理）；`sh -n`；fake proc 树覆盖 v4/v6 开关与不改原值/追加状态/还原；send_redirects 的 `lo`/`openbox-tun`/非法名/超长名/已为 0/带点接口名/可写与只读回退；`.5` 526 原函数与 `.6` 新函数在真实设备 busybox sh 下同组用例逐项输出一致 |

## 真机验证结果（阶段 A WSL2 + 阶段 B VMware Debian 12；Docker 项部分通过）

已完成：`.5` / `.6` 真实 busybox sh fake-proc 用例各 43/43、真实内核 `nft -c` 与 fake nft 捕获规则一致、仓库本地 shell 测试 47 项通过；2026-12-27 阶段 A（WSL2 + Debian 13 + Docker/systemd）开关验证与 systemd 启停验证通过，阶段 B（VMware Workstation Pro 26H2、Debian 12 桥接、独立第二台 Debian 12 虚拟机终端）完成 Docker Full Cone / STUN / WebRTC 三组对照与异源 UDP 回程实测。**Docker 项结论：部分通过**——nft 规则和开关运行时通过；终端为虚拟机，转发经临时 veth 中继；纯 ipvlan 网关路径未通过验证；不做手机实测。详见下方「阶段 A 执行结果」「阶段 B 执行结果」。

| 待验项 | 需要的环境 | 验收标准 | 当前状态 |
|---|---|---|---|
| Docker 容器 Full Cone / STUN / WebRTC | 带 Docker 引擎的 Linux 主机，容器使用独立网卡与 `openbox-tun`，另一 LAN 终端 | `OPENBOX_MASQUERADE=1` 时 `table ip openbox_docker` 生效且 `openbox-tun` 入向不伪装，LAN 终端异源 UDP 回程源 IP 不被改写；`=0` 时不生成该表；STUN/WebRTC 结果与 v0.1.526 一致 | 部分通过：nft 规则和开关运行时通过（阶段 A WSL2 验证 `=1` 有表且含 `iifname != "openbox-tun"`、`=0` 无表；阶段 B 2026-12-27 独立第二台 Debian 12 虚拟机终端、无界面 Chromium 156 三组均 `RESULT: PASS`、`SRFLX_COUNT=1`，`CANDIDATES` 含 host + srflx；基线/main 异源新入向 UDP 回程源为 `<WAN_IP>`，对照改写为 `192.168.2.250`）；终端为虚拟机，转发经临时 veth 中继，纯 ipvlan 网关路径未通过验证；不做手机实测。详见「阶段 B 执行结果」 |
| Debian/Ubuntu 旁路由 systemd 启停 | 带 systemd 的 Debian/Ubuntu 主机，至少一个非 `lo`/`openbox-tun` 合法接口原 `send_redirects=1` | `openbox-ctl start` 后各接口为 `0` 且状态文件记录 `send_redirects:<scope>=1`；`stop` 后还原 `1` 并删状态文件；只读文件走 `sysctl` 回退；重复启停幂等 | 通过（WSL2 环境，2026-12-27）：Debian 13 systemd 两轮 start/stop，合法接口 send_redirects 1→0→1，`ip-forward.prev` 记录 `send_redirects:all/default/docker0/eth0=1` 后 stop 删除；只读 sysctl 回退仅引用 fake-proc 用例（非真机结果） |

## 自行搭建测试环境预检表（2026-12-26，阶段 A / WSL2）

开工前只读勘察（Win11 Pro 10.0.26300.9457，4 核 8 线程 i5-11320H，虚拟化固件 True/SLAT True；`HypervisorPresent=False`；`wsl.exe` 存在但 `wsl -l -v` 无发行版、WSL 未启用；`E:\Claude` 已存在，E: 可用 40.9 GB；当前进程未提升，当前用户 `admin` 属于本机 Administrators 组）。以下工项尚未执行，先交预检表；阶段 A 结果一律标注“WSL2 环境”，阶段 B 未获虚拟化软件/空闲 IP/局域网信息前保持“待补”。

| # | 工项 | 执行环境 / 入口 | 实际命令（计划） | 验收标准 | 当前状态 |
|---|---|---|---|---|---|
| 1 | 在 `E:\Claude` 下准备 WSL2 + Debian | 管理员 PowerShell；阶段 A | 先征得重启/中断确认：启用 WSL/虚拟机平台功能 → `wsl --install -d Debian`（或安装后 `wsl --export/--import` 落到 `E:\Claude\wsl-debian`）→ `/etc/wsl.conf [boot] systemd=true` → `wsl --shutdown` 后重进 | Debian 12 运行于 WSL2，`systemctl is-system-running` 正常，distro 数据位于 E:\Claude 下，Docker 使用 WSL 内 `docker.io` 而非 Docker Desktop | 通过（WSL2 环境，2026-12-27）：WSL 3.0.5 + Debian 13 trixie 已安装到 E:\Claude\Debian，systemd running；实际为 Debian 13 非参考 Debian 12 |
| 2 | WSL 基础依赖与代码 | Debian WSL2 | `apt update && apt install -y curl git nftables iproute2 docker.io ca-certificates`；`modprobe tun`；`git clone https://github.com/timeflysoon/Open-Box.git` | 命令成功；`docker info` 可用；`/dev/net/tun` 存在；仓库 HEAD 含 main 最新；测试前 `wsl --export` 备份 | 通过（WSL2 环境）：Docker 26.1.5、HEAD 1a6068a、clean tar sha256 81ebde07… |
| 3 | 测试 1 阶段 A：Docker 镜像加载与 main entrypoint 覆盖 | WSL2 Debian 内 Docker | 下载 Release `docker-linux-x64` 资产并校验/`docker load`；不运行 `docker/install.sh`；用 `docker build` 把 main `docker/bin/entrypoint` 覆盖进 `ob-test:1` | `docker images` 有基础镜像；`ob-test:1` 内 `/opt/open-box/docker/bin/entrypoint` sha256 与 main `docker/bin/entrypoint` 一致 | 通过（WSL2 环境）：open-box:0.1.526 已加载；ob-test:1 构建成功；entrypoint 两侧 sha256 `80ee6f07…` |
| 4 | 测试 1 阶段 A：`OPENBOX_MASQUERADE` 1/0 开关验证 | WSL2 Debian 容器 | 按任务命令 `docker run -d ... -e OPENBOX_MASQUERADE=1 ob-test:1` → `docker exec t nft list ruleset` → 删除；再 `=0` 重复 | `=1` 时存在 `table ip openbox_docker`，`postrouting` 规则含 `iifname != "openbox-tun"`；`=0` 时无该表；记录实际输出 | 通过（WSL2 环境）：=1 含 table/规则；=0 无该表；Docker 26 名称 t→t1/t0，另补 eth0 sysctl 差异 |
| 5 | 测试 2：Debian systemd 启停 `send_redirects` | 干净 WSL2 Debian（与测试 1 隔离，测试前已 `wsl --export`） | `sh scripts/install.sh`；覆盖 `debian/bin/openbox-ctl` 到 `/opt/open-box/debian/bin/`；`systemctl stop openbox` → 记录 `grep . /proc/sys/net/ipv4/conf/*/send_redirects` → `systemctl start openbox` → 检查合法接口为 0、`ip-forward.prev` 有 `send_redirects:<scope>=1` → `systemctl stop openbox` 还原 1 并删状态文件；重复两轮 | 至少一个非 `lo`/`openbox-tun` 合法接口原值为 1，start 后 0 并落状态，stop 后还原 1 且删状态；两轮启停幂等；只读 sysctl 回退仅引用已有 fake-proc 用例并注明非真机结果 | 通过（WSL2 环境）：docker0/eth0 原值 1→start 0（状态含 all/default/docker0/eth0=1）→stop 全部还原 1 且状态删除；两轮一致；fake-proc 43/43 |
| 6 | 阶段 B：Docker Full Cone / STUN / WebRTC 实网 | Hyper-V 或 VMware Workstation 虚拟机（Debian 12 桥接；Hyper-V 开 MAC 欺骗；macvlan 不通改 ipvlan）+ 另一台 LAN 测试终端 | 待用户提供虚拟化软件、空闲 IP、局域网网段/网关、测试终端后执行 `docker/install.sh --ip <空闲IP>`、重装 `ob-test:1`、另一终端经容器测 STUN/WebRTC/异源 UDP 回程，与 `.5` v0.1.526 对比 | 与文档「真机待补」表一致：`=1` 规则生效且 `openbox-tun` 入向不伪装，LAN 终端异源 UDP 回程源 IP 不被改写；`=0` 无表；STUN/WebRTC 与 v0.1.526 一致 | 未执行且保持待补：用户明确阶段 B 暂不做；不在 `.5/.6/.7` 或主路由 DHCP/网关上操作 |
| 7 | 交付收口 | 文档/状态 | 逐格记录实际命令、输出、结论（通过/失败/未执行+原因）；阶段 A 只标“WSL2 环境”，全部阶段 A 通过且阶段 B 完成后才更新 RECONCILE-520-STATIC.md 的状态列 | 失败/未执行不写通过；阶段 B 未做时状态保留待补；测试备份可恢复 | 已记录：阶段 A 结果写入本文件与 STATUS，阶段 B 未执行保持待补 |

## 阶段 A 执行结果（WSL2 环境，2026-12-27）

环境：Win11 Pro 10.0.26300.9457 / HypervisorPresent=True；WSL 3.0.5 + Debian GNU/Linux 13 (trixie) 安装于 `E:\Claude\Debian`（WSL2 内核 6.18.58.1）；`/etc/wsl.conf` 设 `[boot] systemd=true`、`[user] default=root`，`systemctl is-system-running` 输出 `running`；WSL 内 `docker.io` 26.1.5（overlay2）；`/dev/net/tun` 存在。测试 1 后从 `E:\Claude\wsl-debian-clean.tar` 重新导入干净快照，测试 2 与之隔离。所有结果仅代表 **WSL2 环境**，阶段 B 实网未做。

| 格子 | 实际命令（摘要） | 实际输出（摘要） | 结论 |
|---|---|---|---|
| 准备 WSL2 + Debian | 管理员 DISM 启用 `Microsoft-Windows-Subsystem-Linux`、`VirtualMachinePlatform`；用户自行重启后 `wsl --install -d Debian --no-launch --location E:\Claude\Debian`；写 `/etc/wsl.conf`；`wsl --shutdown` 后重进 | `HypervisorPresent=True`；`wsl -l -v` 显示 Debian 2；Debian 13 trixie；`systemctl is-system-running` = `running`；PID 1 = systemd；`E:\Claude\Debian\ext4.vhdx` 存在 | 通过（WSL2 环境；实际发行版为 Debian 13，非参考的 Debian 12） |
| 依赖与仓库 | `apt-get install -y curl git nftables iproute2 docker.io ca-certificates`；`modprobe tun`；`git clone https://github.com/timeflysoon/Open-Box.git`；`wsl --export Debian E:\Claude\wsl-debian-clean.tar` | apt 成功；`docker info` = `26.1.5+dfsg1-9+deb13u1+b1 overlay2`；`/dev/net/tun` = `crw-rw-rw- 10,200`；仓库 HEAD `1a6068a`；快照 1.4G sha256 `81ebde07…` | 通过（WSL2 环境） |
| 测试 1：镜像 + main entrypoint | 下载 `open-box-v0.1.526-docker-linux-x64.tar.gz` + `.sha256`；`sha256sum -c`；`docker load -i …`；按 `Dockerfile.obtest`（`FROM open-box:0.1.526` + `COPY docker/bin/entrypoint /opt/open-box/docker/bin/entrypoint`）`docker build -t ob-test:1 -f /root/ob520/Dockerfile.obtest /root/Open-Box` | `sha256sum -c` = `OK`；`docker images` 有 `open-box:0.1.526 95fbc5f627ab 170MB`、`ob-test:1 d544a7ef64a8 170MB`；宿主机与镜像内 entrypoint sha256 均为 `80ee6f0730b99946e0831a7d40b7b7828f861aa19f919b7685af96c33f9a2a7c` | 通过（WSL2 环境；未运行 `docker/install.sh`） |
| 测试 1：`OPENBOX_MASQUERADE=1` | `docker run -d --name t1 --cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.send_redirects=0 --sysctl net.ipv4.conf.default.send_redirects=0 --sysctl net.ipv4.conf.eth0.send_redirects=0 -e OPENBOX_MASQUERADE=1 ob-test:1`；`docker exec t1 nft list ruleset` | `t1 Up 3 seconds (health: starting)`；ruleset 含 `table ip openbox_docker { chain postrouting { type nat hook postrouting priority srcnat; policy accept; iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade } }` | 通过（WSL2 环境） |
| 测试 1：`OPENBOX_MASQUERADE=0` | 同上改 `--name t0 -e OPENBOX_MASQUERADE=0`；`docker exec t0 nft list ruleset`；`docker exec t0 nft list table ip openbox_docker` | `t0 Up (health: starting)`；ruleset 无 `table ip openbox_docker`；`nft list table` = `Error: No such file or directory` | 通过（WSL2 环境） |
| 测试 1 与参考命令差异 | 按参考命令执行 `--name t` 失败：`docker: Error response from daemon: Invalid container name (t), only [a-zA-Z0-9][a-zA-Z0-9_.-] are allowed.`；仅设 all/default 时启动退出：`Set send_redirects=0 (eth0) in Compose` | Docker 26 容器名至少 2 字符（改 `t1`/`t0`）；仓库 entrypoint 额外检查 `net.ipv4.conf.eth0.send_redirects=0`（补该 sysctl 后正常） | 差异已记录；不改变验收结论 |
| 测试 2：安装与覆盖 | 恢复干净快照后 `sh scripts/install.sh --port 3036`；`cp /root/Open-Box/debian/bin/openbox-ctl /opt/open-box/debian/bin/openbox-ctl`；`sh -n /opt/open-box/debian/bin/openbox-ctl`；`diff -u` 对照安装版 | 安装输出 `Open-Box 安装完成(v1.1.555)`；panel `active (running)`；覆盖后 sha256 `92ce8909…`，diff 仅 520 的 `send_redirects`/状态还原函数，`sh -n` 返回 0；systemd unit 兼容 | 通过（WSL2 环境） |
| 测试 2：内核启动条件 | 面板 API 建本地 socks 订阅 `socks5://127.0.0.1:1080#WSL-Local-Test`；因 Debian 无 dnsmasq 接管先 `PUT /api/openbox/profile {"dns":{"mode":"hijack"}}`；`POST /api/openbox/deploy` | `deploy 200 {"ok":true,"stage":"running","badTags":[]}`；`service/status` core running=true/kernel=sing-box；`ps` 见 `sing-box run -c /opt/open-box/etc/config.json`；`ip link` 见 `openbox-tun` | 通过（WSL2 环境） |
| 测试 2：启停前原值 | `systemctl stop openbox`；`grep . /proc/sys/net/ipv4/conf/*/send_redirects`；`ls /opt/open-box/data/ip-forward.prev` | 状态 `inactive`；`all=1 default=1 docker0=1 eth0=1 lo=1`；状态文件 `No such file or directory` | 已记录原值（WSL2 环境；`docker0`/`eth0` 为合法非 lo/openbox-tun 接口且原值 1） |
| 测试 2：第 1 轮 start | `systemctl start openbox`；`systemctl is-active openbox`；`grep . /proc/sys/net/ipv4/conf/*/send_redirects`；`cat /opt/open-box/data/ip-forward.prev` | `active`；`all/default/docker0/eth0=0`、`openbox-tun=0`、`lo=1`；状态文件 `send_redirects:all=1`、`send_redirects:default=1`、`send_redirects:docker0=1`、`send_redirects:eth0=1` | 通过（WSL2 环境） |
| 测试 2：第 1 轮 stop | `systemctl stop openbox`；`systemctl is-active openbox`；`grep . /proc/sys/net/ipv4/conf/*/send_redirects`；`test -e /opt/open-box/data/ip-forward.prev` | `inactive`；`all/default/docker0/eth0/lo=1`；状态文件 `ABSENT` | 通过（WSL2 环境） |
| 测试 2：第 2 轮 start/stop | 重复上述 start/stop 命令 | 与第 1 轮逐项相同：start 后合法接口 0 且状态文件 4 条 `send_redirects:*=1`，stop 后全部还原 1 且状态文件 `ABSENT` | 通过（WSL2 环境，两轮幂等） |
| 测试 2：只读回退 | `cd /root/Open-Box && sh backend/scripts/dns-verify/forward-redirect-test.sh` | `SKIP G-readonly (running as root)`；`RESULT pass=43 fail=0`；只读文件 sysctl 回退仅有 fake-proc 用例证据，**不是真机结果** | 引用 fake-proc 用例；不声称为真机结果 |
| 阶段 B：LAN STUN/WebRTC/异源 UDP 回程 | 未执行：阶段 A 时用户明确阶段 B 暂不做；未使用 `.5/.6/.7` 或主路由 DHCP/网关 | — | 阶段 A 时未执行；后续阶段 B 已完成，见下「阶段 B 执行结果」 |

阶段 A 日志位置：`E:\Claude\ob520-results\test1-toggle.txt`、`E:\Claude\ob520-results\test2-cycles.txt`、`E:\Claude\ob520-results\results\`、`E:\Claude\wsl-enable.log`、`E:\Claude\debian-install.log`；`wsl-debian-clean.tar` 为测试前干净快照。测试结束时 `openbox.service` 为 inactive，`ip-forward.prev` 已删除；阶段 A 结束时阶段 B 当时保持待补（后续已完成，见下）。

## 阶段 B 执行结果（部分通过：终端为虚拟机+临时 veth 中继，纯 ipvlan 网关路径未通过验证，未做手机实测，2026-12-27）

环境：Win11 主机不改网络；VMware Workstation Pro 26.5.0（26H2）创建第一台桥接 WLAN 的 Debian 12.15 虚拟机 `OpenBox-520-Debian12`（192.168.2.118，Docker 20.10.24，容器网络 `ipvlan` 父接口 `ens160`，子网 `192.168.2.0/24`，网关 `192.168.2.1`，容器静态 IP `192.168.2.250`），以及由同一洁净镜像复制的第二台桥接 Debian 12 虚拟机 `OpenBox-520-Client`（192.168.2.207，未运行 Docker 容器，作为 LAN 终端）。**终端为虚拟机，未做手机实测**；终端临时把默认网关和 DNS 设为 `192.168.2.250`，测试后已恢复 `192.168.2.1`。VM 目录合计约 6.9 GB（≤20 GB）。`.5/.6/.7` 与主路由 DHCP/网关均未触碰。

### 拓扑限制与处理

直接使用第二台 VM 以 `192.168.2.250` 为网关访问外部时，VM0 宿主机 `filter FORWARD` DROP 计数增加而容器 netns prerouting raw 计数为 0：Linux ipvlan L2 共享父接口 MAC，`ipvlan_handle_mode_l2()` 对非组播帧按目的 IP 查找 ipvlan 地址，目的为外部 IP 的过路帧交回父 netns，无法进入 ipvlan 子接口；另测 macvlan 在 VMware 桥接下容器连 `192.168.2.1` 不通，故未采用。为执行 520 规则真实运行时验证，仅在实验 VM0 上临时加入 veth 中继（不改 Win11 主机）：host `ob-veth 10.250.0.2/30` ↔ 容器 netns `ob-veth-c 10.250.0.1/30`，host 策略路由 `from 192.168.2.207 lookup 250` 与 `DOCKER-USER` accept 规则；终端网关/DNS 仍为 `.250`，面板、测试页、DNS 直连容器仍走 ipvlan；容器出站回程仍走真实 `openbox-tun`→`eth0`(ipvlan)→LAN 终端。该限制说明本阶段验证的是容器 TUN/nft 回程行为，纯 ipvlan L2 单接口网关路径未通过验证；测试结束已删除 veth、策略路由与 iptables 规则，恢复 `open-box:0.1.526` 容器（health=healthy）并关闭两台 VM。

### 三组对照

测试页 `http://192.168.2.250:8080/`（无界面 Chromium 156 自动点击参数 `?auto=1` 触发同一页面测试，故 `HREF` 含该参数）；终端为第二台 VM，未做手机实测。镜像与 entrypoint：

| 组 | 镜像（image id） | 容器内 entrypoint sha256 | `nft list table ip openbox_docker` 规则 |
|---|---|---|---|
| 基线 v0.1.526 | `open-box:0.1.526`（`95fbc5f627ab…`） | `80ee6f0730b99946e0831a7d40b7b7828f861aa19f919b7685af96c33f9a2a7c` | `iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade` |
| main | `ob-test-main:1`（`48c46708ba5a…`） | `80ee6f0730b99946e0831a7d40b7b7828f861aa19f919b7685af96c33f9a2a7c` | `iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade` |
| 对照（仅去掉 `iifname != "openbox-tun"`） | `ob-test-noexclude:1`（`2fb0a777ceb4…`） | `4bac2321bb992715cfbcf95f0562bf7d5d82ccbfe423e71ee33af74c2ba751df` | `iif != 0 oifname "eth0" masquerade` |

| 组 | 无界面 Chromium WebRTC 结果（`RESULT` / `SRFLX_COUNT`） | `CANDIDATES`（srflx 候选；完整 host/srflx 行见证据文件） | 原生 STUN（Google/Cloudflare） | 异源新入向 UDP 回程终端所见源 |
|---|---|---|---|---|
| 基线 v0.1.526 | `RESULT: PASS (complete)` / `SRFLX_COUNT=1` | `candidate:3832229947 1 udp 1677729535 <WAN_IP> 9592 typ srflx raddr 0.0.0.0 rport 0 generation 0 ufrag Nm3o network-cost 999` | 两服务器 unconnected 与 connected 均收到 `tid_match=true`，`reply_from` 为 `74.125.250.129:19302` / `162.159.207.0:3478`，`xor_mapped=<WAN_IP>:9588..9591` | `INBOUND from=<WAN_IP>:9487`（payload `ALT_FROM_WINDOWS`，外部源未被改写） |
| main | `RESULT: PASS (complete)` / `SRFLX_COUNT=1` | `candidate:525586810 1 udp 1677729535 <WAN_IP> 9711 typ srflx raddr 0.0.0.0 rport 0 generation 0 ufrag f4wo network-cost 999` | 两服务器 unconnected 与 connected 均收到 `tid_match=true`，`reply_from` 为上述外部地址，`xor_mapped=<WAN_IP>:9706..9709` | `INBOUND from=<WAN_IP>:9540`（外部源未被改写） |
| 对照 noexclude | `RESULT: PASS (complete)` / `SRFLX_COUNT=1` | `candidate:4168478369 1 udp 1677729535 <WAN_IP> 9606 typ srflx raddr 0.0.0.0 rport 0 generation 0 ufrag k9XQ network-cost 999` | 两服务器 unconnected 与 connected 均收到 `tid_match=true`，`reply_from` 为上述外部地址，`xor_mapped=<WAN_IP>:9597..9603` | `INBOUND from=192.168.2.250:9677`（被 `iif != 0 oifname "eth0" masquerade` 改写为容器/网关 IP） |

异源 UDP 回程方法：终端绑定本地 UDP `55001` 向 Google STUN 发 Binding 请求并取得 WAN 映射端口（`<WAN_IP>:9670/9484/9524`），由 Win11 主机另一源端口向该 WAN 端口发送 16 字节 `ALT_FROM_WINDOWS`（主路由 NAT 回环），终端记录 `INBOUND` 源地址与完整 payload。基线/main 保持外部源 `<WAN_IP>`，对照组被改写为 `192.168.2.250`，证明 520 的 `iifname != "openbox-tun"` 排除在真实运行时生效。STUN/WebRTC 三组均通过且一致（同源请求/应答属于既有 conntrack 流，未受对照规则改写，异源新入向 UDP 才体现差异）。

证据文件：`E:\Claude\ob520-results\stage-b\group1-base-*.txt`、`group2-main-*.txt`、`group3-noexclude-*.txt`（含 setup/node/terminal/webrtc-result/alt-udp）、`masquerade-toggle.txt`、`restore-vm0.txt`、`restore-client.txt`；测试页与脚本在 `E:\Claude\ob520-stageb\web\`、`stun_probe.py`、`udp_alt_inbound.py`。

开关与恢复：阶段 B 再次用 `ob-test-main:1` 运行 `OPENBOX_MASQUERADE=0` 临时容器 `ob520m0`，`nft list ruleset` 无 `openbox_docker`（计数 0），`nft list table ip openbox_docker` 为 `No such file or directory`；运行态阶段 B 的 `=1` 容器（基线/main）均有该表。测试后 VM0 容器恢复为 `open-box:0.1.526`、health=healthy；终端恢复默认网关/DNS `192.168.2.1`；VM0 临时 veth/策略路由/iptables 规则已删除；两台 VM 已正常关机，磁盘占用约 6.9 GB。
