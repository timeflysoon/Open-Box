# ipvlan L2 旁路由过路流量不可达（只分析，不改代码）

状态：新开问题，2026-12-27 完成复现、抓包与 README 支持声明核对；本次只记录分析，未修改代码，也未修改 README。测试虚拟机保留。

## 结论

在 VMware Workstation Pro 26.5.0（26H2）桥接 WLAN 的 Debian 12.15 虚拟机（内核 `6.1.0-50-amd64`、Docker 20.10.24）上，Docker 使用 **ipvlan L2**（父接口 `ens160`，子网 `192.168.2.0/24`，容器 `192.168.2.250`）。把第二台桥接 Debian 12 虚拟机的默认网关和 DNS 指向容器后：

- 访问容器自身（面板/测试页/DNS）正常，`ping 192.168.2.250` 正常；
- 经容器转发的公网过路流量（目的 IP 不是容器地址）不可达，`ping 104.20.23.154` 2 发 0 收；
- 抓包显示：客户端把外部目的 IP 的帧发给容器共享 MAC（`00:0c:29:b3:56:f1`）；帧到达 VM0 宿主机的 `ens160` 后**没有进入容器 `eth0`**，而是落到 VM0 宿主机 netns；VM0 的 `nft` `filter FORWARD`（`policy drop`）计数正好增加 2（两条外部 echo request）并丢弃；
- 容器 `eth0` 抓包只有目的为 `192.168.2.250` 的本机控制流量（echo request/reply），外部目的 IP 的帧为 0。

根因是 Linux ipvlan L2 的接收路径：非组播帧按目的 IP 查找 ipvlan 地址，查不到外部目的 IP 就交回父 netns。容器内的 `ip_forward=1` 与 `all/default/eth0 send_redirects=0` 均已设置，但过路帧根本到不了容器，因此这些 sysctl 无法解决。详见「根因」。

## 环境与现场

| 项目 | 值 |
|---|---|
| 宿主机 | Win11，未修改主机网络；VMware Workstation Pro 26.5.0（26H2），桥接 WLAN |
| VM0（跑 Docker） | `OpenBox-520-Debian12`，Debian 12.15，192.168.2.118，内核 `6.1.0-50-amd64`，Docker 20.10.24 |
| 容器 | `open-box:0.1.526`，health=healthy，`eth0` 192.168.2.250/24，MAC `00:0c:29:b3:56:f1` |
| Docker 网络 | `open-box-lan`：`driver=ipvlan`，`options={"parent":"ens160"}`，subnet `192.168.2.0/24`，gateway `192.168.2.1`（默认 L2，无 `ipvlan_mode=l3`） |
| VM0 `ens160` | 192.168.2.118/24，MAC `00:0c:29:b3:56:f1`（与容器 `eth0` 同 MAC） |
| 终端 VM | `OpenBox-520-Client`，Debian 12.15，192.168.2.207，不跑容器；`ens160` MAC `00:50:56:2a:52:01` |
| 终端配置（复现时） | `default via 192.168.2.250 dev ens160`；`/etc/resolv.conf` nameserver `192.168.2.250`；`ip neigh 192.168.2.250 lladdr 00:0c:29:b3:56:f1` |
| 转发相关 sysctl | VM0 `net.ipv4.ip_forward=1`；容器 `net.ipv4.ip_forward=1`、`conf/all/default/eth0.send_redirects=0` |
| 520 临时 veth 中继 | 复现前已删除；本次无 `ob-veth`、无策略路由、无 DOCKER-USER accept 规则 |

## 复现步骤

在 VM0 确认容器与网络：

```sh
docker inspect open-box --format '{{.Config.Image}} {{.State.Health.Status}}'
docker exec open-box ip -br a show eth0        # 192.168.2.250/24
docker network inspect open-box-lan --format 'driver={{.Driver}} options={{json .Options}} subnet={{json .IPAM.Config}}'
docker exec open-box sysctl net.ipv4.ip_forward net.ipv4.conf.all.send_redirects net.ipv4.conf.default.send_redirects net.ipv4.conf.eth0.send_redirects
nft list chain ip filter FORWARD | sed -n '1,15p'
```

在终端 VM 临时改网关/DNS（不改 VM0 和 Win11 主机）：

```sh
ip route replace default via 192.168.2.250 dev ens160
printf 'search lan\nnameserver 192.168.2.250\n' > /etc/resolv.conf
ip route | head -4
ip neigh show 192.168.2.250
```

同时在三处启动抓包，再做本机控制与外部过路测试：

```sh
# 终端
timeout 7 tcpdump -i ens160 -nn -e -s 0 -w /tmp/repro-client.pcap icmp
# VM0 宿主机
timeout 7 tcpdump -i ens160 -nn -e -s 0 -w /tmp/repro-vm0.pcap icmp
# 容器 netns
PID=$(docker inspect -f '{{.State.Pid}}' open-box)
timeout 7 nsenter -t "$PID" -n tcpdump -i eth0 -nn -e -s 0 -w /tmp/repro-container.pcap icmp

# 终端执行：本机控制（应通）与外部过路（应不通）
ping -c1 -W1 192.168.2.250
ping -c2 -W1 104.20.23.154

# 读回抓包与计数器
tcpdump -nn -e -r /tmp/repro-client.pcap
tcpdump -nn -e -r /tmp/repro-vm0.pcap
nsenter -t "$PID" -n tcpdump -nn -e -r /tmp/repro-container.pcap
nft list chain ip filter FORWARD | sed -n '1,8p'
```

## 抓包证据

同一时间窗内（抓包文件：`E:\Claude\ob520-results\issue-ipvlan-l2\`）：

| 抓包点 | 抓到的帧 | 说明 |
|---|---|---|
| 终端 `ens160` | 4 帧 `ICMP`：`192.168.2.207 > 192.168.2.250` echo request（id 883 seq 1）、`192.168.2.250 > 192.168.2.207` echo reply；`192.168.2.207 > 104.20.23.154` echo request（id 884 seq 1、seq 2），无回包 | 外部请求 dst MAC 为 `00:0c:29:b3:56:f1`，与网关 .250 的 ARP 相同 |
| VM0 `ens160` | 上述同 4 帧 | 外部 2 帧已到 VM0 宿主机链路层 |
| 容器 netns `eth0` | 仅 2 帧：`192.168.2.250` echo request/reply | 外部 `104.20.23.154` 的 2 帧完全未进入容器 eth0 |
| VM0 `nft` `ip filter FORWARD` | `jump DOCKER-USER` 计数 `3 → 5`（+2），`policy drop` | 外部 2 个 echo request 落入宿主机 FORWARD 后被 DROP；容器转发的 `ip_forward=1` 未参与 |

终端命令结果：`ping 192.168.2.250` 为 1 transmitted / 1 received；`ping 104.20.23.154` 为 2 transmitted / 0 received（100% loss）。

抓包原始文件与 SHA256：

- `repro-client.pcap` `e4b22cf7eb46676df2aa7c9b7d604a952e48c5afb3af2c4feb04fe410bb55b27`
- `repro-vm0.pcap` `607c89b7725f9a1ed7d941867a8c0c3dad98e24898b44a963b5c6c0a2a84c380`
- `repro-container.pcap` `f60ccb9e3590efb5cba79b84925c6a90623381bc8db6de4dbc4fa39c8fa2c148`
- 原始文本输出：`repro-capture.txt`（含完整 ping、tcpdump 解码和计数器前后）、`sysctl-and-network.txt`、`vm0-baseline.txt`
- 内核源码节选：`ipvlan_core-kernel-6.1-excerpt.txt`

## 根因（Linux ipvlan v6.1 源码）

在 Linux v6.1 `drivers/net/ipvlan/ipvlan_core.c`：

- `ipvlan_handle_mode_l2()`（文件 702–730 行）：只有组播帧走广播分发；非组播帧进入 `else`，明确注释 `Perform like l3 mode for non-multicast packet`，调用 `ipvlan_handle_mode_l3()`（726 行）。
- `ipvlan_handle_mode_l3()`（681–700 行）：用 `ipvlan_get_L3_hdr()` 取三层头后 `ipvlan_addr_lookup(port, lyr3h, addr_type, true)` 按**目的 IP** 查 ipvlan 地址；只有命中某个 ipvlan 子接口地址才 `ret = ipvlan_rcv_frame(addr, pskb, false)` 送给子接口；否则保持返回 `RX_HANDLER_PASS`（688 行）交回父接口所在 netns。

终端把 `.250` 作为网关时，外部 IP 报文的目的 IP 是公网目的地址（如 `104.20.23.154`），不是 `.250`；`ipvlan_addr_lookup` 不命中，帧被交给 VM0 宿主机 netns。VM0 的 Docker `filter FORWARD` 链为 `policy drop`（只放了 docker0 等规则，没有 ens160→ens160 的 accept），于是这 2 个 echo request 在 VM0 宿主机被丢弃，容器抓不到。容器内 `ip_forward=1` 和 `send_redirects=0` 无法影响父 netns 的这条接收路径。

补充边界：如果去掉 VM0 宿主机 FORWARD DROP，宿主机可能会直接把包转发出去（绕过容器），这同样不是“由容器执行分流”，而且本次按要求不改 Win11/测试环境网络策略来规避；本记录只陈述当前复现事实。

## README 支持声明核对（只核对，不改 README）

| 位置 | README 原文/声明 | 核对结果 |
|---|---|---|
| `docker/README.md:4` | “容器通过 macvlan 或 ipvlan L2 获得独立局域网 IP。终端的 IPv4 网关和 DNS 指向容器后，由容器执行分流。” | 对 ipvlan L2 不成立（本环境实测）：终端网关指向 `.250` 后外部过路帧被父 netns 接收并 DROP，未进入容器执行分流。macvlan 本次未复测；此声明至少需拆分 macvlan/ipvlan 的适用条件 |
| `docker/README.md:33-35`、`:83` | “虚拟机或交换机不允许额外 MAC 时添加 `--driver ipvlan`”；“需要 ipvlan L2 时将 `-d macvlan` 换成 `-d ipvlan`” | 只说明如何选驱动，没有说明 ipvlan L2 的网关过路限制；按当前口径会误导使用 ipvlan 作终端旁路由 |
| `docker/README.md:150-151` | “192.168.3.21 的虚拟机环境已发现 macvlan 无法接通 LAN，测试采用 ipvlan L2” | 该结论基于旧环境；本次发现在 Linux 6.1 + Docker ipvlan L2 下 ipvlan 自身也不支持外部目的 IP 的网关过路，README 缺少该限制 |
| `docker/README.md:154-155` | “Compose 开启 IPv4 转发，关闭 ICMP 重定向，避免同网卡进出的流量绕过旁路由” | 本复现中容器确实 `ip_forward=1`、all/default/eth0 `send_redirects=0`，但外部帧在 VM0 父 netns 就被 FORWARD DROP，根本未到容器；该条不能保证过路流量到达容器 |
| `docker/README.md:182`、`:184` | “实际网络驱动验证使用隔离的 ipvlan L2 网络”；“并已在局域网 ipvlan L2 环境验收” | “ipvlan L2 环境验收”不能覆盖“终端网关经 ipvlan 容器转发公网过路流量”这一场景；建议后续文档区分“容器自身可访问/面板可达”与“终端旁路由过路流量可达”两种验收口径 |

核对结论：README 当前把 macvlan 与 ipvlan L2 并列为终端旁路由支持方式，并宣称 ipvlan L2 已局域网验收；本复现证明 ipvlan L2 的过路流量网关路径在 Linux ipvlan 共享 MAC 的接收路径下不可达，**README 支持声明需要收窄或明确前置条件**（例如注明 ipvlan L2 仅能用于访问容器自身，或要求有额外主机路由/转发方案；macvlan 是否可用需另测）。本次只分析，未改 README，也未改任何代码。

## 证据与保留

- 复现证据目录：`E:\Claude\ob520-results\issue-ipvlan-l2\`（pcap、SHA256、抓包解码、sysctl 与网络信息、内核源码节选）。
- 两台测试 VM 保留在 `E:\Claude\ob520-stageb\OpenBox-520-Debian12.vmx` 与 `E:\Claude\ob520-client\OpenBox-520-Client.vmx`。
