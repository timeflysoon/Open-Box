# sing-box 1.14.x Open-Box 兼容补丁

这是 Open-Box 的兼容补丁，不是 sing-box 官方版本；不更改 Open-Box 的 DNS 协议、规则顺序、解析器地址、策略出口、FakeIP 或旁路配置。自 `1.14.1-openbox-tcp6` 起只编 Open-Box 会生成的功能(标签见 `versions.sh` 的 `SINGBOX_BUILD_TAGS`)，纯 Go 静态链接；此前的版本保留上游全部默认功能（包括 Naive），采用 CGO 和静态 musl 链接。

## 当前内核命名与规则热加载

当前构建名称为 `sing-box-1.14.11-openbox-78`，内核上报版本 `1.14.11-openbox-78`。构建和清单统一使用 `sing-box-<上游版本>-openbox-<修订号>`。历史已发布包保持原名称。客户端库、平台后缀与对应源码包都从同一 `versions.sh` 取版本，旧名称仍可识别。

## 上游稳定版 1.14.11 与 Go 1.26.11（openbox-78）

`1.14.11-openbox-78` 将上游从 `v1.14.4` 升级至 `v1.14.11`，工具链从 Go `1.25.5` 升级至 Go `1.26.11`（源码归档 SHA-256 与构建标签均固定在 `versions.sh`）。路由器和客户端继续共用 `prepare-source.sh` 与纯 Go 静态编译：

- **上游吸收并退役 3 个补丁**（保留回归测试持续验证，不再维护重复补丁）：
  - `udp-route-reject-leak.patch`：上游已将旧 UDP 入口统一改走 `RoutePacketConnectionEx` + `N.CloseOnHandshakeFailure`，不再在路由失败时挂起协程；保留 `udp_route_reject_test.go`。
  - `sing-cached-packet-race.patch` 与 `sing-cached-stream-race.patch`：上游 `github.com/sagernet/sing@v0.9.7-0.20261215065025-7151e5119da6` 已在 `common/bufio/cache.go` 通过 `ReadCachedPacket()` CAS 与 `access sync.Mutex` 修复同类竞态；保留 `cached_packet_race_test.go` 与 `cached_stream_race_test.go`。
- **补丁适配上游 1.14.11 接口变更**：对齐 `URLTestGroup` 并发安全 `atomic.Bool` / `common.TypedValue[adapter.Outbound]`、`adapter.Referrer.References() ([]string, []string)`、`dialer.ParallelNetworkDialer` 精简签名、`common/tls` QUIC ECH `handshakeConfig`、本地规则集 `RuleSetUpdater` / `atomic.Pointer[ruleSetContent]`、FakeIP `addressPool` / `FakeIPReserve` 与 `sing-tun` 新 `setVerdict` / `MarkMask` / OpenWrt `fw4` 规则；同步适配 `integrate-content-filter.py` 及 iOS/Android `PlatformInterface.UnderAppStore()`。
- **Go 1.26 链接器兼容**：`service/oomkiller` 依赖 `//go:linkname` 访问 `encoding/json.encoderCache`，`prepare-source.sh` 的测试阶段补充 `-ldflags='-checklinkname=0'`。

## 目标复查与真实连接恢复（openbox-77）

负载均衡复查 443 目标时保留证书验证。无法验证证书时单独退避，不计作成功、远端故障或主动取消。首次等待恢复周期后，同一成员对同一目标至多每 30 秒试用一次真实 TCP 连接，退避更长时按退避时间执行。普通选路和带宽择优均在收到真实回复后解除该目标的隔离。客户端仍须自行验证 TLS。

## 定期检查与故障隔离（openbox-76）

- 自动优选按上次定期检查完成时间判断是否需要复测。上轮排队靠后的节点即使本轮提前，也不会因复用上轮结果漏掉整轮检查。保留至少半个周期的复用窗口，避免检查积压时连续重测。手动强制检测保持原行为。
- 住宅节点单次目标拨号失败只撤销对应绑定。多地址连接失败后尝试其他可用地址。本机文件描述符或缓冲区不足单独报告，避免误判节点不可用。
- FakeIP 在关闭时串行完成最后一次游标写入。Linux 按 256 条分批恢复直连租约，失败批次保留原到期时间。热加载时保留未变更的 DNS 规则及直连应答。
- 连接、流量、日志、内存推送设置单帧写入期限。服务取消时主动关闭升级后的 WebSocket 连接，释放阻塞写入和关联快照。

## 故障隔离与长连接（openbox-75）

- 负载均衡按目标、地址和协议隔离失败。同组一次拨号在多个 DNS 应答间共享 15 秒、12 次尝试的上限，每轮最多并行 4 次。调用方的更短期限仍生效。大组可能在遍历完之前用尽预算。
- 自动优选只复用故障之后启动的成功探测。显式 `tolerance: 0` 关闭延迟容差，省略时保留默认 50 ms。单纯排名变化时，健康的外部 TCP 连接可以继续传输。
- 直接成员全为带前置的 SOCKS 节点时，普通自动优选对同一来源、入站、用户、分流和目标的外部 TCP 连接优先复用近期成功出口。每组最多 256 项，有效期 5 分钟。此机制不覆盖带宽择优、业务偏好和故障转移组。节点失效、组撤销或成员更换后会重新选择。
- 备 WAN 测试为普通出站单独创建临时传输。WireGuard 只在面板确认原接口物理离线后尝试临时重绑，避免复制同一对端的会话。
- 规则更新时发布新快照，旧快照由最后一个读者释放。FakeIP 首次分配将双向映射和游标放在同一事务。连接列表按帧取样，并发推送复用同一次编码。
- Linux 按原方向五元组批量清理已选 TUN 流。直连应答每批最多清理 256 项，遇到不存在的元素时在 DNS 写锁外核对，保留未确认的记录。

## ECH DNS 阻塞 / 握手失败自动回退普通 TLS（openbox-61）

`ech-fallback.patch` 调整 `common/tls/ech.go` 与 `common/tls/client.go`：动态 ECH 查询 HTTPS 记录失败、超时或返回空记录时记录冷却期并在同一 TCP 连接上直接零重拨降级普通 TLS；静态或动态 ECH 握手被服务端/链路拒绝或失败时标记旁路并通过 `defaultDialer` 当场重拨普通 TLS（保留 `RetryConfigList` 重试逻辑）；后续若旁路普通 TLS 连接失败则自愈重置旁路以恢复尝试 ECH。回归测试见 `ech_fallback_test.go`。

## 代理与链式代理测速口径对齐 Mihomo（openbox-60）

`urltest-proxy-dial-latency.patch` 调整 `common/urltest/urltest.go`：除 `direct` 出站（及当前选到 `direct` 的出站组）仍保留完整拨号耗时外，其余代理出站（包含在 `DialContext` 阶段即完成多轮握手的 SOCKS4/5、HTTP 及经 `detour` 转发的链式代理）在 `DialContext` 返回后重置计时起点，与 Mihomo（`adapter/adapter.go`）统一只统计 HTTP 探测往返延时；`HEAD` 405/501 回退 `GET` 保持同样口径。回归测试见 `urltest_proxy_dial_test.go`。

## 带宽择优下的负载分配（openbox-44）

负载均衡不再沿用单节点择优的强延时权重。带宽与连接占用仍为分配依据，延时修正限制为 0.9–1.1，且 20 ms 内的测速差异不放大。健康、故障恢复、样本过期、别名共享预占及单选模式规则均保留。跨 OpenWrt / Ubuntu 的 10×50 Mbps 隔离对照、旧版退化与修正结果见 [验收记录](../../docs/diagnostics/load-balance-capacity-2026-11-04.md)。这不代表公网线路或单 TCP 连接可以无条件相加。

## 负载均衡目标隔离与低延时择优（openbox-39）

TCP 目标故障与节点整体健康分开记录。拨号失败暂时排除该节点到该目标的组合；转发异常、HTTP(S) 请求后没有首个响应或空响应只触发有界复查，复查失败才排除。普通关闭、调用方取消、客户端一侧的读写异常不直接判定节点故障。80/443 通过同一节点对目标执行无凭据的 HEAD / 检查（405/501 沿用既有 GET 后备，不读响应体、不跟随跳转）；已解析为 IP 的目标保留应用域名用于 HTTP Host/TLS SNI，并仍拨向发生问题的 IP。其他 TCP 服务只验证代理/传输握手，不猜测应用协议。

已排除组合经两次新的目标检查成功才重新使用，普通测速成功、过期结果和故障前开始的检查不能解除隔离。证书验证失败视为无法确认，不关闭验证，也不把 HTTP 403/429 等应用状态当成网络故障。每组最多保留 256 个目标故障/疑似组合；已确认故障不会因时间或容量淘汰而重新加入。两分钟未再使用的目标暂停检查，业务再次访问时唤醒；空闲未确认疑似项可在容量满时退休。检查复用全内核测速额度，与普通成员检查交替调度，不新增无限并发。

连接分配保持最少活动连接优先。连接数相同时，按成功测速的平滑延时（EWMA，单次样本权重 1/4）选择最低延时附近的节点；相差不超过 20 ms 或最低值 20% 的节点继续轮换。未测或过期延时不用于排除，低延时不能压过更轻的连接负载。既有拨号阶段的有界并发备用仍保留，不重放已发送的应用数据，不迁移已建立的 TCP/UDP 会话。

本轮先验收路由器内核；共用的客户端构建入口已包含补丁，但没有因此安装或发布客户端。UDP 会话仍保持原出口。相关测试为 `load_balance_target_test.go`、`load_balance_copy_hook_test.go` 和 `probe_transient_test.go`；真实内核与旧版的对照记录见 `docs/diagnostics/load-balance-target-health-2026-10-31.md`。这不保证单 TCP 连接带宽叠加，也不代表公网测速网站已经达到预期吞吐。

`GET /openbox/runtime` 的 `rules: 1` 表示支持规则换代。`PUT /openbox/outbounds` 可携带 `runtime: { routeRules, dnsRules }`，两份规则全部解析和启动成功后才修改运行实例。新出站先就绪，规则随后生效，旧出站最后删除。规则集定义、DNS transport、监听器与 TUN 的变化不走此接口。

路由匹配与规则检查在读锁下完成。DNS 按查询持有规则代际引用，异步查询和递归解析期间不持有网络读锁；旧查询完成后释放旧规则，不积累生命周期回调。新规则发布时清理旧直连应答旁路，迟到的旧代际应答不再写入；保留 FakeIP 和 IP 到域名映射，只清理 DNS 应答缓存，不重建网络设备或断开已建立的连接。

面板同时核对入口旁路、静态直连 IP 与 dnsmasq 转发计划。不能安全在线应用的基础设施变化继续保留待重启提示；内核未确认成功、配置校验失败或系统转发未完成时，不把新配置文件标成已运行。

## 测速队列换代（openbox-35，#715 的部分修复）

节点热替换／删除或内核关闭后，撤销尚未开始的原生测速，唤醒等待同一结果的调用，并拒绝旧实例迟到的结果。调度器跳过失效任务时不预留未来的启动时间，避免取消大批任务后仍留下排队空档。整组退休时也结束其批次生命周期，阻止尚未入队的旧工作继续提交或拿同名新节点做旧条件测速；尚未建立 ticker 的启动批次同样处理。已开始的测速仍受原单项超时约束；请求端离开不会取消其他调用仍共享的有效任务。并发额度、启动间隔及 10 秒失败确认规则不变。

`probe_lifecycle_test.go` 覆盖排队撤销、共享等待退出、迟到成功隔离、关闭和批量取消的节流空档；`urltest_group_lifecycle_test.go` 覆盖启动／空闲组的关闭；`panel/server/system/probe-lifecycle.integration.test.mjs` 用真实 HTTP 请求计数验证节点和整组在线替换。此项不代表超出固定额度的多 URL 负载已全部在 interval 内完成。

## Windows NRPT 私有域 DNS（openbox-35，#549）

Windows 严格 DNS 接管原先拦截 NRPT 指定的外部解析器，私有域查询因此失败，即使目标 IP 本身可访问。连接时只读查询系统当前有效的、明确指定域名范围的 NRPT 策略，允许其解析器 IP 的 TCP／UDP 53 端口；默认／全域策略不放行。例外与 TUN 的 WFP 动态会话一起销毁，不修改系统 NRPT、网卡 DNS 或注册表。IPv6 关闭和其他应用的防火墙限制仍有效；查询失败保留原 DNS 保护并记录告警。连接后外部修改 NRPT 策略需重新连接才能重新读取。

`sing_tun_nrpt_test.go` 校验范围、地址和异常输入；`sing_tun_nrpt_windows_test.go` 的管理员隔离回归在真实 WFP、TCP／UDP IPv4／IPv6、Windows 系统解析及 AAAA 查询上验证。它仅操作自有临时私有域和回环 DNS，比较前后策略与设置，不代表原懒猫微服业务已验收。

## 客户端临时测速 DNS（openbox-35，#513 排查中的具体缺口）

客户端临时测速实例也使用完整解析器列表，并在原总时限内尝试备用，不回读接管后的 TUN DNS；单 DNS 保持原查询预算，取消后停止后备尝试。

## 桌面系统 DNS 备用保留（openbox-35，#605 排查中的具体缺口）

桌面服务原先把当前网络的系统 DNS 改写为一个 UDP 地址，丢掉所有备用。网卡返回不可用的首选（原附件包含重复的回环地址）时，即使系统还配置了正常 DNS，隧道也无法使用。现在 Windows／macOS／Linux 保留去重后的完整地址列表与既有顺序；单地址沿用原 UDP 配置，多地址以 `local.servers` 显式快照传给同版内核，不回读已接管的 TUN DNS，不加入外部解析器。`servers` 未指定时上游 local 行为不变。

显式列表沿用本地解析器的顺序失败回退，单台等待一秒，为 Windows 两秒查询窗口留出备用答复时间；正常答案和 NXDOMAIN 不触发下一台，取消和关闭仍使用原生命周期。快照沿用原 UDP 的域名语义，不引入 hosts／mDNS 改写。桌面服务监控整份 DNS 列表，备用变化也更新；重载失败时不把新列表标成已应用。此项需配套更新服务和内核，未作为原 LTE 设备全场景已解决的证据。

`local_dns_servers_test.go` 覆盖真实 UDP 失败回退、首选答案／NXDOMAIN、私有域、取消及地址校验；Windows 另用实际完整内核验证无应答首选、DNS 入站与两秒内备用回答。原 LTE 网卡、运营商及本机运行配置仍须现场复核。

## Linux nftables 事件监听恢复（openbox-35，#337／#731／#366 的部分修复）

运行期监听连接独立使用 1 MiB 有界接收缓冲，和 Flush 的批量确认缓冲分别处理。发生 ENOBUFS 时丢弃不完整事务与失效积压，再发送明确的丢事件通知并恢复接收；消费者需读取当前状态重新核对，不能把丢失的增量当作完整记录。sing-tun 据此核对自身 Docker 兼容规则，保留其他规则并继续处理后续事件，不因此重建 TUN、清理 FakeIP 或全局重载防火墙。其他致命错误仍报告并结束监听。

监听连接统一只关闭一次，关闭可解除慢消费者造成的发送阻塞；对象过滤正确保留事务边界。`nftables_monitor_test.go` 覆盖溢出恢复、异常关闭、输出背压和过滤，并在独立 Linux 网络命名空间制造真实溢出后验证后续事务。`sing_tun_docker_monitor_test.go` 验证丢事件后兼容规则重建及用户规则保留。相关原帖还包含协议、业务超时与图片加载故障，不将本次监听修复等同整帖已解决。

## 不完整 CNAME 应答缓存（openbox-35，#359 的具体缺口）

A／AAAA 查询收到只有 CNAME、没有所请求地址且没有 SOA 负应答依据的成功报文时，按 TTL=0 原样返回，不写入或覆盖有效缓存；下一次查询可以重新取得完整链。原缓存中的同类内存／持久记录在读取时也不再复用，不清空整个数据库或 FakeIP。显式 CNAME 查询、SOA 支持的 NODATA 和 NXDOMAIN 继续按原语义缓存，没有新增跨域递归或自动换解析器。

完整应答的最短 TTL 包含真实的零值，不再将短地址记录的 TTL=0 抬到较长 CNAME 的 TTL。OPT 的标志字段仍不参与 TTL 计算。`dns_incomplete_cache_test.go` 覆盖 A／AAAA、异步刷新、有效负应答、旧缓存读取及零 TTL；原帖中补充者的固件自身故障仍与此项分开。

## FakeIP 持久记录与单地址族变更（openbox-35，#478／#366 的具体缺口）

原缓存读取分配位置时会删除这份位置记录，后续新分配仅延时保存；进程异常退出后再次启动，可能把已有地址映射全部当作无效重置。现在读取不消费持久位置，新地址映射与分配位置在同一个数据库事务中提交后才交回答案，不增加第二次写入事务。保存失败返回解析错误，不发出没有映射的占位地址；内存存储保持既有路径。旧版已经丢失的映射不能凭空恢复。

仅关闭或更换一个地址族的 FakeIP 池时，保留另一地址族未变的映射和分配位置，只移除变化的那一族；两族都变或没有可恢复元数据时仍沿用完整重置。数据库格式未变。`fakeip_persistence_test.go` 覆盖重复读、异常退出等效重开、分配位置与映射一致性、单地址族池变化；`fakeip_store_commit_test.go` 验证保存失败不交付无映射地址。相关反馈中的全部业务超时及 Facebook 图片故障仍须独立验证，不能等同已经解决。

## 失败确认、测速快照与建连备用（openbox-34，#759 / #715 / #761）

真实路由会先将节点组展开到叶子节点，因此 TCP 建连及经过 ConnectionManager 的 UDP 拨号 / 建立会话失败通知回到原 URLTest 组，而不是删除全部测速历史。当前选中叶子没有同条件成功记录时，也安排有界确认；已有成功记录仍保留约 10 秒复查规则。按实际失败叶子的身份确认，避免嵌套组选中项变化后测错节点。

`POST /openbox/probes/snapshot` 接收 `{ conditions: [{ tag, url, expected }] }`，在现有 Clash API 鉴权下只读返回完整条件的成功、失败或未知、原完成时间、HTTP 状态、配置失效代际与确认生命周期。最多 4096 条、正文 2 MiB。读取不创建测速、不延长有效期；在途刷新仍可读上次真实完成结果。替换节点会清除对应快照并提高 revision。确认诊断包含排队、开始、结束和重选前后，不另存无限增长的日志。

面板自动测速、故障转移及共享客户端故障转移在申请测速名额前批量读取同条件样本，只测缺失或过期项；强制复查仅复用比失败时间更新的结果。旧内核不支持接口时退回原流程。未知或接口超时不记作节点失败。旧实例 / 旧代际的迟到结果不能覆盖新配置。面板和内核在同优先级内按测速条件轮转，故障确认继续优先，并保证后台进展；全局上限仍为 4、相邻开始至少 250 ms。不同网址和状态码必须独立检测，公平调度不意味着超额负载能在固定间隔内测完。

TCP 在同一次建连返回前可尝试原 URLTest 组内的一个备用：首选加备用最多两次，嵌套组和地址候选共用计数与最长 15 秒总期限，调用方更短期限优先；存在合格备用时首选使用最多一半剩余预算。备用必须有同网址 / 状态码的新鲜成功记录、支持 TCP，且不能是直连或拒绝。额外备用拨号最多 4 个并发，满额直接返回首选错误。实际叶子身份和连接记录随备用更新；后台全局重选仍单独进行。成功连接不受已退休的拨号计时器取消。此机制不处理 DialContext 返回后的 TLS / 首包错误，不重放已建立连接或已发送的应用数据，也不跨组重试或自动直连。

路由器、Android、iOS、macOS、Windows、Linux 的后续内核构建共用同一补丁入口。源代码测试、隔离 HTTP 代理集成、多组固定时段重放与平台构建分别记录；发布前仍须完成三套安装 / 升级验收。

## 上游稳定版 1.14.4（历史 tcp33）

`1.14.4-openbox-tcp33` 将上游更新到官方稳定版 `v1.14.4`，源码归档摘要固定在 `versions.sh`。路由器和客户端继续共用 `prepare-source.sh`、功能标签与 Go 1.25.5，保留既有 Open-Box 补丁。

1.14.4 的组件生命周期改为 `adapter.Scope`。运行中新增、替换和删除节点 / WireGuard 端点使用同一套分阶段启动；启动失败只清理新组件，已运行的旧组件继续保留。成功替换时释放旧组件的 scope、清理回调和引用，关闭旧组件出错仍记录告警，不丢弃已经启动的新组件。依赖关系从当前节点定义计算，切片保持写时复制。`TestOpenBoxScopeRuntimeReplacementReleasesChildren` 覆盖连续替换后的引用释放，原有真实内核热更新测试继续覆盖实际流量与失败保留。

直连应答保存 / 清理与 AnyTLS 延迟初始化也由 scope 管理。测速与失败确认按上游新的 TCP / UDP 叶子节点接口解析出口，保留按检测地址隔离、超时、缓存及复查规则；上游新增的复用会话预热与域名列表去重逻辑保留。

对客户端的影响：本次重建的所有平台均使用 1.14.4 及同一套兼容补丁；iOS 继续使用低内存构建与 cgo 回调对齐。构建成功只确认源码和接口兼容，安装、启动与真实网络回归分别记录在发布验收中。

## iOS cgo 回调参数对齐（2026-10-25）

真机节点分流连续查询路由时，`PredictRouteLive` 的 gomobile 返回路径触发 `fatal error: bulkBarrierPreWrite: unaligned arguments`，整个 VPN 扩展退出；旧界面随后误报“连上 VPN 后才能推算规则路由”。这与网络不通或扩展内存不足不同。

固定的 Go 1.25.5 将回调参数生成为 packed C 结构，Apple clang 可能把它放到未按指针对齐的栈地址。`build-libbox.sh` 在构建私有目录创建 Go 命令代理，通过 `-toolexec` 调用 `cgo-align.py`，给 `_cgo_export.c` 的参数帧补上指针对齐。字段偏移和传入 Go 的帧长度保持原样；不修改系统 Go、模块缓存或运行时 GC。此做法与[上游 cgo 对回调帧显式对齐的处理](https://go.dev/src/cmd/cgo/out.go)一致。

对齐脚本摘要加入 cgo 工具缓存标识及客户端库构建清单，防止复用旧绑定产物。回归命令为 `OPENBOX_GO_BINARY=/path/to/go python3 scripts/singbox-tcp-dns-hotfix/test_cgo_align.py`：实际生成 cgo 回调并用 C 编译器验证修复前对齐断言失败、修复后通过。安装后的真机路由连续查询和访问结果需另外验收。

## 订阅证书指纹校验（tcp31）

Clash / Mihomo 的 `fingerprint` 是整张 DER 证书的 SHA-256，与 `client-fingerprint` 的 uTLS 伪装和 SPKI 公钥指纹不同。部分 TUIC / Hysteria2 服务使用自签证书，通过此指纹验证身份；丢掉指纹而保留 `skip-cert-verify: false` 会导致证书不受信任。

`certificate-pinning.patch` 回移 sing-box 1.15 的 `certificate_sha256` 字段和叶子证书校验语义，供当前固定的 1.14 内核使用。Go TLS、uTLS、Apple / Windows 系统 TLS 都检查指纹；指纹存在时，即便 `insecure: true` 也不能绕过指纹不匹配。默认无指纹的校验行为保持原样。共享源码准备流程应用补丁，后续各平台构建使用同一实现。

回归以本地自签 TLS 服务验证正确指纹、错误指纹、轮换指纹、无指纹、关闭 SNI 和显式 insecure，错误指纹必须拒绝。真实订阅的验证结果单独记录，不能以构建成功代替连通性验收。

## nft queue 能力检查（tcp30，#711）

NFQUEUE 监听能启动，并不代表内核编译了 `CONFIG_NFT_QUEUE`。以前后一项缺失时，首包预判的 queue 表达式导致整批 nft 规则提交失败，部署只能整体降级为纯 TUN。

`sing-tun-nft-queue-probe.patch` 在启用首包预判前单独检查 nft queue 表达式。检查在实际目标网络命名空间内执行：用随机命名的临时表和没有 hook 的普通链，在同一个原子批次中创建、添加 queue 规则、删除。不会捕获流量，成功或批次回滚都不留下临时表。不支持时只跳过首包预判；redirect、标记和其他 nft 转发规则仍正常建立。NFQUEUE 监听自身不可用时沿用原有降级逻辑，其他 nft 规则失败仍按真实错误处理。

共享 `prepare-source.sh` 应用补丁并复制能力检查与回归测试，路由器和后续构建的 Linux / Android 客户端使用相同源代码。Linux 测试覆盖成功、`ENOENT`、`EOPNOTSUPP`、`EPERM` 的 netlink 回复，以及探测批次的删除操作和无 hook 约束。隔离转发验收需另测正常环境与 queue 能力缺失，确认代理、直连及 UDP 回包；编译通过不能代替该验收。

## gVisor 网卡关闭时移除（tcp29，2026-10-22）

sing-tun 的 `GVisor.Close()` 只调 `stack.Close()`，从不 `RemoveNIC`。Darwin 的网卡带 fifo 排队（`tun_darwin_gvisor.go` 的 `fifo.New(ep, 1, 1000)`），它的派发协程只在 `nic.remove()` 里停：同一进程里每重载一次内核，就留下一个派发协程连同整个旧协议栈和缓冲。iPhone 实测切三次 Wi-Fi / 蜂窝留下 1、2、3 个，内核没在跑时堆在用 19 MB，内容过滤因内存不够跳过脚本、广告漏过；移除网卡后三次都是 0。

`sing-tun-gvisor-remove-nic.patch` 在 `third_party/sing-tun-patched/stack_gvisor.go` 的 `GVisor.Close` 里、`CleanupEndpoints` 之后加 `t.stack.RemoveNIC(DefaultNIC)`，由 `prepare-source.sh` 和其他 sing-tun 补丁一起打，所有平台都带上（以前只在 iOS 库的 `integrate-content-filter.py` 里改）。各平台链路端点（Linux / Android 的 fdbased、Windows 的 Wintun、Darwin 的 fdbased）的 `Close()` 都是空的，移除网卡不会关掉 tun 描述符；只有 Darwin 有 fifo 排队，macOS / iOS 客户端在同一进程里重载内核时受益，Linux / Windows / Android 行为不变。

## TCP 空闲批量缓冲释放（tcp28）

`tcp-idle-memory.patch` 修改 `third_party/sing-patched/common/bufio/copy_direct_posix.go`：普通 TCP 复制在累计流量达到原有阈值后，可能切换到 8 槽的 `readv` 批量读取。原版会在等待下一次数据时继续持有未使用的批量缓冲；每槽最多 64 KiB，长连接空闲后仍可能保留数百 KiB。

- socket 连续可读时复用未交付的缓冲；只有 `EAGAIN` / `EWOULDBLOCK` 即将进入 Go netpoll 等待时才归还，并同时清除缓冲槽和 `iovec` 引用。
- 已交给写入方的缓冲仍由原消费方释放。EOF、底层读取错误和关闭退出时清理本读取器剩余的缓冲；系统调用出错后立即返回，避免把错误返回值当作读取长度。
- 保留原有批量、扩容阈值、传输与 GC 设置；Windows 的独立读取实现不变。tcp27 的 WireGuard 修复继续保留。

归还 `sync.Pool` 后仍可能暂存到后续 GC，不能把可回收的缓冲字节数直接当作立即下降的 RSS。补丁不设置 `GOGC`、内存限额或周期性强制 GC；收益取决于实际进入批量读取后又空闲的连接数量。

共享 `prepare-source.sh` 应用补丁并安装 `tcp_idle_memory_test.go`。所有内核构建入口都会先运行普通和 `with_low_memory` 回归：连续可读槽复用、移交所有权、真正空闲后的引用清除与两次 GC 回收、关闭解除等待、EOF / RawConn / readv 错误，以及既有真实 TCP 批量复制测试。竞态检查可在准备好的源码目录执行：

```sh
go test -race -count=3 github.com/sagernet/sing/common/bufio -run '^TestOpenBoxTCP|^TestCopyVectorisedWaitTCP$'
go test -race -count=3 -tags with_low_memory github.com/sagernet/sing/common/bufio -run '^TestOpenBoxTCP|^TestCopyVectorisedWaitTCP$'
```

**对客户端的影响**：后续从共享源码重建的 Linux、macOS、Android、iOS 内核包含此修复；Windows 使用原有实现。本次是否更新各客户端以对应发布资产为准。隔离路由器 A/B 测试入口为 `scripts/release-verify/tcp-idle-memory.go`，分别记录自然空闲、第一次和第二次 GC 后的内存，通过真实代理传输、字节数与 SHA-256 校验后才比较结果。

## WireGuard 闲置节点内存（tcp27，2026-10-16）

`wireguard-idle-memory.patch` 修复用户态 WireGuard 节点在空闲时仍持有大批收包缓冲的问题。原版把网络的 128 包批量同时用于实际只读 1 包的 TUN 和 egress，IPv4 / IPv6 接收循环也会在等待首包之前各领取 128 × 64 KiB。双栈节点因此固定持有约 32 MiB；56 个未使用节点在开发路由器两次 GC 后仍有约 1.77 GiB 堆内存。RSS 还受页面是否实际触碰、THP 和 swap 影响，不能直接用堆大小推算 RSS。

- TUN 按其自身 `BatchSize()` 分配，egress 按实际的 1 包分配。
- Linux / Android UDP 接收先通过 Go netpoll 等待 socket 可读，再领取原有的完整批量缓冲。`MSG_PEEK` 不消费报文；原来的 `ReadBatch`、GSO / GRO 和 128 包批量保持不变。
- 连续有包可读时复用接收循环仍拥有的缓冲；只有真正即将进入空闲等待（`EAGAIN` / `EWOULDBLOCK`）或发生错误时归还并清除引用，避免每批反复领取 / 归还完整缓冲。已经移交解密或握手队列的缓冲由原消费方归还。关闭和重绑使用本次 `Open` 捕获的 socket，不会误等新 socket。
- 其他平台和没有提供 readiness 接口的 bind 保留原有接收等待方式；TUN / egress 的批量修正仍生效。没有改配置、节点数量、内存上限、GC 或系统 THP / swap 参数。

活动突发仍可能让 `sync.Pool` 暂存批量缓冲，直到后续 GC 回收；修复目标是消除空闲循环长期持有，而不是承诺任意时刻的 RSS 恒定。代价是每个活跃接收批次增加一次不消费数据的 peek；从空闲恢复时重新领取所需缓冲。

共享 `prepare-source.sh` 将固定版本 `github.com/sagernet/wireguard-go` 复制到 `third_party/wireguard-patched` 后打补丁，不修改 Go 模块缓存；路由器和后续重建的客户端沿用同一份源码。manifest 会核对可读取 Go 构建信息的产物确实链接该副本。新增单元测试覆盖空闲对象释放、错误与握手所有权、TUN 批量、零长度 / 大 UDP 数据报、关闭重开及真实 GRO；集成测试入口为 `scripts/release-verify/wireguard-memory.go`。

## Linux 常驻内存统计（tcp26，2026-10-16）

`memory-rss.patch` 为 Clash API `/memory` 的 HTTP / WebSocket 响应增加可选的 `rss` 字段（字节），优先读取当前进程 `/proc/self/status` 的 `RssAnon + RssShmem`（排除静态二进制只读代码文件页 `RssFile`，与系统 `MemTotal - MemAvailable` 口径对齐），缺失 `RssAnon` 的旧内核回退读取 `VmRSS`。面板优先显示该常驻内存值；原有 `inuse` 字段和 Go 内存管理保持不变。非 Linux 平台及不可读的 procfs 继续使用原有指标。该指标不包含已换出的页面，也不包含其他进程；它与 Go 的堆/栈保留量属于不同统计口径。

验证包括：固定样本与异常输入解析、Linux 真进程读取、真实 `/memory` 响应与 `/proc/<pid>/status` 对照、x64 / arm64 静态构建。此改动没有设置内存上限、强制 GC 或更改系统 THP / swap 参数。

## 已复现的问题

2026-09-10，在用户现有代理线路上，同一 TCP DNS 连接刚建立时正常，空闲 30 秒后再次查询不再收到应答，也没有及时收到 EOF。相同线路、解析器和查询，在独立进程对照中：

- 官方 1.13.14：空闲 32 秒后约 40 ms 返回。
- 官方 1.14.0：空闲 32 秒后连续两次超过 3 秒查询期限。
- 应用此补丁的 1.14.0：空闲后约 39、40 ms 返回。

1.13.14 的 TCP DNS 每次查询建立并关闭连接；1.14.0 增加了复用探测和共用连接。补丁只改变 `dns/transport/tcp.go` 的同步与异步 Exchange 入口，复用其原有 `exchangeSingle` 实现，恢复每次查询单独建立 TCP 连接的行为。查询仍经原策略的 `detour` 出口进行。TCP DNS 仍使用原服务器和端口，不改为 DoH、DoT 或 UDP。

这确认了本次空闲连接超时的触发机制，不表示所有节点和网络路径都会触发，也不表示所有网页的所有延迟均由此造成。首次创建连接也曾在一个隔离场景中超时一次，该结果保留在测试记录中。

## 构建与回归

Go 版本钉在 `versions.sh` 的 `SINGBOX_GO_VERSION`（现为 1.26.11，`prepare-source.sh` 用 `GOTOOLCHAIN` 强制；装的 go 比它旧也行，会自动拉这个版本的工具链）。源码固定为 `versions.sh` 里写的上游版本（现为 v1.14.11），并核对下载归档 SHA-256；依赖沿用其 go.mod / go.sum。构建标签也固定在 `versions.sh`(`SINGBOX_BUILD_TAGS`)，`CGO_ENABLED=0`，不需要 C 编译器和 sysroot。下载、核对、打补丁、放回新增文件和测试这些步骤在 `prepare-source.sh`,路由器(`build.sh`)和客户端(`build-libbox.sh`)共用;sing 依赖补丁放在源码树的 `./third_party/sing-patched`,同样的输入编两次逐字节相同:

```sh
OPENBOX_GO_BINARY=/path/to/go \
scripts/singbox-tcp-dns-hotfix/build.sh amd64 /path/to/output
```

arm64 把脚本首个参数改为 `arm64`。已有上游归档时可设置 `OPENBOX_SINGBOX_SOURCE_ARCHIVE`，仍然强制检查 SHA-256。

二进制归档中的 `BUILD-INFO.json` 记录源码、构建标签和哈希(`manifest.py verify` 会核对标签与 `versions.sh` 一致、确为纯 Go 静态构建)，发布附件另含修改后的 sing-box 源码、补丁、测试和构建脚本(`sing-box-<版本>-source.tar.gz`,由 `scripts/build-release.sh` 拷进产物目录、随 Release 上传;2026-09-27 以前的 Release 没带这个附件)。

TCP DNS 补丁最初版本为 `1.14.0-openbox-tcp1`。回归覆盖空闲连接无回应、同步/异步查询、A/AAAA/HTTPS 类型、查询 ID 和 NXDOMAIN 保留、查询取消后关闭连接。相同回归针对未修改源码运行时，在空闲后的第三次查询失败；补丁通过。

代价：缓存未命中的 TCP DNS 查询不再共享一条 TCP 连接，每次需要新建连接。正常 DNS 应答缓存保留，HTTP/QUIC 的业务连接复用不变。

## HTTP 测速（tcp2）

`1.14.0-openbox-tcp2` 保留 TCP DNS 补丁，并应用 `http-latency.patch`：

- Clash API 的 `/proxies/:name/delay` 和 `/group/:name/delay` 接受原样的 HTTP 地址，不再丢弃后回落到 gstatic HTTPS。
- 原生 URLTest 的空地址默认改为 HTTP。成功不足 1 ms 时返回 1 ms，避免客户端把成功的零延迟误判成不可用。
- 优先 HEAD，仅遇到 405 / 501 时在同一超时内用 GET 重试一次；GET 只读响应头并关闭正文，不跟随重定向、节点出站拨号、历史记录和 URLTest 重选逻辑。URLTest 组使用其配置中的地址；手动组和单节点使用 API 指定的地址。
- HTTP 是默认值，自定义 HTTPS 仍然受支持。

`build.sh` 同时运行 TCP DNS 和 HTTP/HTTPS 探测回归。面板的 `server/system/http-latency.integration.test.mjs` 启动真实内核、三个本地 HTTP CONNECT 节点和一个 204 服务，覆盖指定地址、直连、手动选择、批量检测、自动优选、定时调度、主备失败阈值、全部失败及恢复回切。测试不使用真实订阅或路由器配置。

本机可以设置 `OPENBOX_TEST_SINGBOX=/path/to/new/sing-box` 运行集成测试；发布 CI 使用本次从源码构建的完整内核。内核和面板必须一起更新，旧版内核仍会丢弃 HTTP 测速地址。

## 交付边界

`build.sh` 只生成静态内核，不会部署、替换正式路由器或发布 GitHub Release。构建后通过 `dt-needed.py --assert-static` 检查没有动态链接器和动态库依赖。

(tcp1 ~ tcp5 时期:最初用于定位故障的 CGO=0 精简二进制未包含 Naive，只用于开发验证；正式发布包使用完整构建。)部署先用新二进制 `check` 当前生成配置、验证隔离实例，再备份原内核并替换。保留原 config.json、config.meta.json、档案、用户选择及 DNS 上游设置；通过正常服务重启启用新内核。

上游源码：

- https://github.com/SagerNet/sing-box/blob/v1.13.14/dns/transport/tcp.go
- https://github.com/SagerNet/sing-box/blob/v1.14.0/dns/transport/tcp.go
- https://github.com/SagerNet/sing-box/blob/v1.14.0/dns/transport/multiplexer.go

`1.14.0-openbox-tcp4`:补丁内容不变,只改组批量测速里每个成员的探测上下文——成员各自有完整的 TCPTimeout(5 秒),不再从整次请求的 context 派生。Clash API 的 `timeout` 约束的是整个组请求,10 个成员一批,不通的成员多的组一定超过它;以前请求到期时所有还没测完的成员同一秒全按失败处理、丢掉历史,组里没有一个成员有结果,内核无从择优,只能停在原来的节点上(正式路由器实测)。现在失败的成员就是自己 5 秒内真没通。单节点探测(/proxies/<节点>/delay)不变:那个 timeout 就是节点自己的。配套面板把组测速的 `timeout` 改成整轮预算。

`1.14.0-openbox-tcp5`:在 tcp4 基础上,组测速接口 `/group/<组>/delay` 的 `timeout` 改为**每个成员自己的探测超时**(和 Clash API 的语义一致,面板传的是「面板设置 → 测速超时」),不再是内核写死的 15 秒;整次请求的期限由内核按成员数算(波数 × 成员超时 + 5 秒)。内核自己的后台检查(有流量时按 interval 跑的那一路)和单节点接口不变。

`1.14.1-openbox-tcp5`:补丁内容不变,上游从 v1.14.0 升到 v1.14.1(2026-09-15 发布)。两个补丁对 v1.14.1 直接应用、无冲突(上游只改了补丁涉及文件里的 `daemon/started_service.go`,不重叠),8 个回归用例全过。升的原因是上游这一版的几处改动正好打在路由器场景上:

- 规则匹配不再为每个规则集 / 逻辑规则复制一份连接上下文(`Reduce rule matching memory allocations`)。Open-Box 的配置规则集多,热切换又多了一批 AND 规则;同 Go 版本、同标签自编对比,2 万条短连接过 90 条规则集规则:每连接分配 141 KB → 18.5 KB,GC 次数 369 → 60,内核 CPU 6.3 秒 → 3.6 秒(1.13.14 是 177 KB / 476 次 / 6.7 秒)。省的主要是 CPU 和 GC,常驻内存只小降;
- auto_redirect 预匹配对转发流量的三处修复、netlink 收包溢出后网络监视器空转、selector 切换不打断已路由连接;sing-tun 0.9.1 → 0.9.3。

升级前的复验:隔离容器里 tun + auto_redirect + 热切换七组实验结果与 1.14.0 一致(旁路集合在线换 9000 条 135–227 毫秒、占位地址 v4 / v6、FakeIP 挂开关);开发路由器上 DNS 分支、三条出站、热切换来回翻、模拟 LAN 终端转发六个目标全过,内核日志零错误。

`1.14.1-openbox-tcp6`:补丁内容不变,**构建方式变了**——只编 Open-Box 会生成的功能:`with_gvisor`(tun)、`with_quic`(Hysteria2 / TUIC / DoQ / H3)、`with_dhcp`、`with_wireguard`、`with_utls`、`with_clash_api`(外加上游要求的 `badlinkname`、`tfogo_checklinkname0`)。上游默认标签里的 acme、tailscale、ccm、ocm、cloudflared、naive、usbip、openvpn、openconnect 面板从不生成,去掉。没有 Naive(Cronet)就不需要 CGO,改为纯 Go 静态编译,`toolchain.sh`(下载 Chromium Clang 和 OpenWrt sysroot)随之删除。

- 二进制 87.6 MB → 43.3 MB(amd64)/ 40.7 MB(arm64);开发路由器同一份配置启动 75 秒实测内核 RSS 110 MB → 90.5 MB(程序文件映射 55.4 → 38.3 MB,Go 堆基本不变)。
- 验证:8 个补丁回归用例两个架构全过;本机测试内核也换成同一组标签,面板全量测试与真内核核对全过(生成器一旦产出裁剪版不支持的东西,这里会当场失败);开发路由器真实配置 `check` 通过并已运行。
- 要加回某个功能:在 `versions.sh` 的 `SINGBOX_BUILD_TAGS` 里加标签并改版本号;加回 `with_naive_outbound` 还需要恢复 CGO + musl 工具链(见 git 历史里的 `toolchain.sh` 和 tcp5 的 `build.sh`)。

`1.14.1-openbox-tcp7`:在 tcp6 基础上加 `udp-route-reject-leak.patch`,修上游 1.14.1 的一个 UDP 会话泄漏。

- 现象:2026-09-19 在正式路由器上临时打开 `experimental.debug.listen` 取堆剖面和协程转储。内核跑了 98 分钟,1772 个协程里有 862 个停在 `route.(*Router).RoutePacketConnection`(route.go:194 的 `select`),全部来自「共享网络」的 shadowsocks 入站,其中一半以上已经挂了 30 分钟以上;Clash API 的连接表里没有它们。平均每分钟多约 9 个,每个带着约 16 KB 的栈和约 5 KB 的 NAT 会话对象,永不释放——按这个速度一天约多 270 MB,1 GB 没有交换分区的路由器迟早被 OOM。
- 根因:shadowsocks / socks / mixed / http 入站还走旧的(非 Ex)UDP 接口 `RoutePacketConnection`,它把关闭回调交给 `routePacketConnection` 后在 `select` 里等回调把 `done` 关掉。但路由阶段就失败的会话(规则动作是拒绝、出站不存在、出站不支持 UDP)直接返回错误、从不调用回调,于是这个协程和它持有的 NAT 会话一直挂到内核退出。正式路由器开着「屏蔽 QUIC」,共享网络客户端的每一次 QUIC 尝试都被拒绝,都漏一个。TCP 的旧接口 `RouteConnection` 出错时直接返回,没有这个问题;走新接口的 tun、DNS 入站也没有。
- 修法:出错时照旧关连接、记日志,然后直接返回,不再等(和 `RouteConnection` 一致)。`done` 只是个局部 channel,就算之后回调又被调用也只是关一个没人等的 channel。
- 回归:`udp_route_reject_test.go`(进程内起一个带「拒绝 UDP 443」规则的 shadowsocks 服务端和一个客户端,从 40 个源端口各发一个会被拒绝的会话,先确认服务端日志里 40 个会话都到了路由,再数卡在旧接口里的协程)。补丁前 40 个全部卡住、测试失败;补丁后 0.2 秒内全部退出。本机实验用真二进制复现:tcp6 发 200 个被拒会话后多出 200 个协程、客户端关掉后仍在;tcp7 一个不多。
- 测试改稳(2026-10-10,补丁和内核代码没动):按 tcp22 编 iOS 库时这个测试偶发失败过一次。本机不加负载 200 次挂 5 次,都是「server saw 39 of 40」,毛病在测试自己:40 个套接字发完就关,后开的可能拿回同一个端口(macOS 随机分配临时端口),客户端按源地址认 NAT 会话,两个包并成了一个。同类问题一并改掉:服务端入站默认还监听 TCP,端口却只探了 UDP,同号 TCP 被本机连接占着就起不来(满载约 1/400);探完到内核绑定之间端口可能被别人拿走;机器极忙时客户端 box 启动后那次异步的默认网卡检查晚于发包,做完时 `ResetNetwork` 清空 direct 入站的 UDP 会话,首包丢掉(满载 + 4 个测试并行约 1/400~1/800)。现在套接字留到测试结束才关、服务端只开 UDP、绑定报「地址已被占用」就换端口重试、服务端没凑齐 40 个就每秒补发一轮——补发只会多出会话,没打补丁时卡住的会话一直占着 NAT 表项、把补发的包收进去,照样数得到。验证:不加负载 1000 次、满载单进程 500 次、满载 4 进程各 400 次全过;去掉补丁 200 次全部失败;发完第一轮后强制重置客户端网络,有补丁靠补发全过、去掉补丁全失败。测试文件也算 `kernel_inputs`,已编好的同版本产物要重编一次才能过 `manifest.py verify` / `compare`(二进制不变)。

`1.14.1-openbox-tcp8`:在 tcp7 基础上加 `sing-cached-packet-race.patch`,修依赖库 `github.com/sagernet/sing v0.9.4` 的一处竞态。**这是第一个改依赖库而不是 sing-box 本体的补丁**:构建时把模块源码从 Go 模块缓存复制出来打补丁,再用 `go mod edit -replace` 指过去;打完补丁的那个文件也一并放进发布的源码包(`open-box-patch/sing-patched/`),方便复现。

- 现象:GitHub #203,用户一天崩 7 次,procd 报 `crash loop`。七次里六次是 `invalid memory address or nil pointer dereference`,一次是 `slice bounds out of range [:1232] with capacity 0`。栈固定是这条:

  ```
  sync/atomic.(*Int32).Add
  buf.(*Buffer).DecRef                      buffer.go:297
  bufio.(*CachedPacketConn).ReadPacket      cache.go:187
  bufio.(*CounterPacketConn).ReadPacket
  route.(*fakeIPNATPacketConn).ReadPacket   ← 开着 FakeIP 的 UDP 路径
  bufio.CopyPacket → route.(*ConnectionManager).packetConnectionCopy
  ```

- 根因:`CachedPacketConn` 的缓存包本该"只被取走一次",但两个取走点用了两套不同的同步——`ReadCachedPacket()` 用原子标志 `taken.CompareAndSwap`,`ReadPacket()` 用裸检查 `if c.buffer != nil`。并发时 `ReadPacket` 检查完、还没 `DecRef`,缓存就被另一边置 nil,于是 `refs.Add(-1)` 打在空指针上(`addr=0x30` 正是 `Buffer.refs` 的偏移);踩到已经 `Release` 回收的内存就是那次 slice 越界。反过来也有一份:`ReadPacket` 先取走时不置 `taken`,随后的 `ReadCachedPacket` 仍会赢下 CAS,把一个 `Buffer` 为 nil 的包交给调用方。
- 修法:让 `ReadPacket` 也走同一个 `taken` 原子标志,谁抢到谁处理。上游 main 分支至今仍是裸检查(2026-09-21 核对)。
- 验证:Go 竞态检测器在补丁前稳定报 `DATA RACE`(读 cache.go:182 / 写 cache.go:200),补丁后干净;`cached_packet_race_test.go` 三条用例进构建(取走一次后另一条路必须认账、反向同理、并发 2000 轮只许交付一次),拿未打补丁的库跑会失败并打印出那个 `Buffer:<nil>` 的包。

## 入口旁路集合在线换时的竞态（tcp9）

`1.14.1-openbox-tcp9` 保留此前全部补丁，并应用 `tun-route-address-set-serialize.patch`：

面板热切换（直连 / 代理翻面）会一次改写多份本地规则集文件（每个旁路集合一份）。sing-box 对每份文件各起一个重载回调，每个回调都把整个 nft 排除集合清空再分批重建（`protocol/tun/inbound.go` 的 `updateRouteAddressSet` → sing-tun `nftablesCreateIPSet`），几份文件同时变时重建互相交错：给区间集合重复添加元素报 `file exists`，最后集合残缺（开发路由器实测：翻面一次报 13 次 `update route address set … file exists`，集合从 6159 个元素剩 5204 个，旁路文件本身都是完整的）。补丁给 `updateRouteAddressSet` 加一把互斥锁把重建串起来；每次重建都按当时的规则集重算，最后一次的结果就是完整的。不改 sing-tun。


## 直连应答同步放行 + 连接跟踪清理（tcp10）

`1.14.1-openbox-tcp10` 保留此前全部补丁，并应用 `openbox-direct-answer-conntrack.patch`（三个上游文件各挂几行）和新包 `common/openbox`（源码平铺在本目录的 `openbox_pkg*.go`，`build.sh` 按名字放回——manifest 只记顶层文件的哈希，放子目录改了不会提示重建；DNS / Clash API 的挂钩在 `openbox_direct_answer_hook.go`、`openbox_conntrack_hook.go`）：

- **直连应答同步放行**：DNS 直连侧解析器（tag `dns-direct` / `dns-direct__altN`）的应答，在交回客户端之前（挂在 `recordReverseMapping`，`Exchange` / `ExchangeAsync` 两个出口成功时都经过它，内核自用的 `Lookup` 不经过），把其中「入口本来会送进内核」的地址——tun 的 `route_address_set` 里有、`route_exclude_address_set` 里没有——同步写进 `inet openbox` 表的 `direct_answered4 / 6`，超时按 TTL 夹在 15 分钟到 2 小时。其余地址入口本来就放行，不打标记（打了会让多 WAN 的 mwan3 选不了线）。开关是环境变量 `OPENBOX_DIRECT_ANSWER_FLAG` 指向的文件：面板在入口白名单模式时建、别的模式删；没有这个环境变量时功能不启用，行为和上游一样。以前是面板盯内核日志事后写，客户端拿到地址立刻就连，第一条连接总抢在写入之前被入口按 IP 名单（geoip-cloudflare 之类）拉进内核——正式路由器实测：翻译插件关连接后重连，DNS 查询和新连接在同一秒。
- **连接跟踪清理**：tun 在装 auto_redirect 规则之前，删掉连接跟踪表里带 tun 输入标记（0x2023）的记录；Clash API 关一条 tun 连接时先按原方向五元组（原始目标取 FakeIP 找回前的占位地址 / 路由改写前的地址）删它的记录再关，关全部连接时删掉所有带 tun 标记的记录。原因：一条连接第一个包进了 tun，连接跟踪就记下标记，之后每个包都按标记进 tun、不看当前名单；UDP 保活流量永远不过期，内核重启、名单换了、在面板里关掉也照样回来（正式路由器上两台设备发往 8053 的 UDP 挂了几天）。
- 验证：`common/openbox` 的纯逻辑单测（地址过滤、超时区间、名单判断）两个架构构建时都跑；Linux 那半（nftables / netlink）按目标平台 vet。开发路由器：模拟 LAN 终端的两条固定端口 UDP 保活在「默认进内核」下进了内核，切到白名单模式后仍带 0x2023 卡在内核里（还走切换前的代理节点）；Clash API 关掉其中一条后下一个包即改走入口放行，另一条在重启内核后同样放出。白名单模式下三个没解析过、托管在 Cloudflare / 谷歌云上的兜底直连域名，第一条连接就在入口放行，集合里的元素由内核在应答发出前写入。Ubuntu（systemd）：服务单元带上环境变量，名单为空时一个地址都不写；临时把「国外」切成拒绝后，解析兜底直连域名，两个地址在应答返回时已在集合里（剩余 14 分 59.996 秒）。

## 放行地址跨重启保留、按 DNS 缓存时间保留（tcp11）

`1.14.1-openbox-tcp11` 在 tcp10 上补两处，都在 `common/openbox` 和 tun 入站的挂钩里：

- **跨重启保留**：入口规则每次起内核都重建，放行集合是空的，终端手里的缓存地址却还能用很久——正式路由器升级重启后，`a.nel.cloudflare.com`（TTL 约 13 小时）的连接全被按 IP 名单拉进内核，直到终端重新解析。现在内核退出时（tun 入站 `Close`）把还没到期的元素写进开关文件同目录的 `direct-answer.state`，下次启动装好 auto_redirect、登记好入口名单后按剩余时间写回去，读完就删。存档带着写入时开关文件的内容（面板写的「钥匙」：分流设置指纹 + 最近一次清空的时间），钥匙对不上、存档时间比现在还晚（刚开机时钟没对上）、剩不到一分钟、此刻入口不会送进内核的地址都不恢复。被强杀 / OOM 时没有存档，照旧从空集合开始。
- **超时上限 2 小时 → 24 小时**：元素按应答 TTL 活，最多一天（Windows 默认最多缓存一天）。以前 2 小时封顶，缓存还在、元素先到期，连接又被拉进内核。为了不让旧的真实地址留得太久，面板在站点集从直连切到代理 / 拒绝、分流设置改过时清空集合、删存档并换钥匙；内核读到钥匙变了就把自己的记录作废、重新写。
- **反方向（代理 / 拒绝 → 直连）按地址删**：站点集切回直连时它的 geoip 离开了进内核名单，落在那里的放行地址入口本来就放行，留在集合里只会多打 0x2024，多 WAN 的 mwan3 选不了线（元素最长活一天）。tun 入站的 `updateRouteAddressSet` 登记完新名单后调 `PruneDirectAnswers`，删掉此刻不会进内核的元素。面板翻面时先写要进内核的、最后才把离开的换成占位，中途不会误删。面板那边清空集合之后还会让 dnsmasq 重读（`killall -HUP dnsmasq`）：不清的话终端的下一次查询由 dnsmasq 拿缓存答了，内核看不到、写不回去。
- 内核读开关文件改成比内容（以前比修改时间，一秒内连写两次分不出来）；先挑出入口会送进内核的地址，没有就不读开关文件。
- 验证：纯逻辑单测覆盖上限、存档编码与恢复过滤（钥匙、时钟、剩余时间、私网、超上限）、该删的地址；开发路由器 / Ubuntu 实测见 panel 的提交说明。

## 没设进内核名单时按「全部进内核」判（tcp12）

`1.14.1-openbox-tcp12` 在 tcp11 上改 `common/openbox` 一处，同时是第一个用 `prepare-source.sh` 新流程编的版本（BUILD-INFO 拆出 `kernel_inputs`，路由器会因此多下载一次内核组件）：

- tcp11 的 `WouldEnterKernel` 把空的进内核名单（tun 没设 `route_address_set`）当成「都不进」，和 sing-tun 的 nft 规则不一致（没设就是全部进内核、只看旁路名单）。现在改成一致；`SetRouteAddressSets` 两个名单都空也照样登记（以前当成没有 auto_redirect），tun 关闭改调新加的 `ClearRouteAddressSets`。
- 这是防御性的：面板生成的配置开 auto_redirect 时总带 `route_address_set`，入口黑名单模式里那份 `obflip-need-all` 是 0.0.0.0/0 + ::/0，tcp11 本来就按它判。GitHub #307（面板从这版起在黑名单入口也打开直连应答放行）不靠这个改动：2026-09-30 开发路由器上 tcp11 + 黑名单入口，Steam / TikTok / Fastly 的境外应答地址当场写进 `direct_answered4`，国内地址没写。
- 验证：`openbox_direct_answer_test.go` 加用例（没设进内核名单时 8.8.8.8、v6 地址进内核，旁路名单里的不进；两个名单都空全部进内核）。
- 对客户端的影响：没有。这几个函数只在 tun 的 auto_redirect 分支里调，客户端的 tun 不开 auto_redirect。

## 运行中替换出站(tcp13)

`1.14.1-openbox-tcp13` 在 tcp12 上加「运行中新增 / 替换 / 删除出站和 endpoint」,订阅刷新、改节点组 / 故障转移 / 链式代理都不用重启内核(用户 2026-09-30:「更新订阅节点,不应该重启内核」)。新增的是 `openbox_outbounds_hook.go`(放回 `experimental/clashapi/openbox_outbounds.go`)和 `outbound-hot-replace.patch`(三个上游文件):

- **接口**:Clash API 上的 `PUT /openbox/outbounds`,正文 `{"endpoints":[…],"outbounds":[…],"remove":["tag",…]}`。出站 / endpoint 是和配置文件里一样的完整定义,同名替换、没有的新增,按给的顺序建(被依赖的在前);`remove` 在建完之后按顺序删。面板(`panel/server/api/hot-apply.mjs`)按运行中的配置和此刻该有的配置算出差异再发过来。
- **组要一起重建**:selector / urltest 启动时按名字取到成员对象、之后一直拿着;成员换了或删了,组(以及拿着这个组的组)必须一起发来重建,否则整个请求 409、什么都不动。重建的 selector 从缓存文件恢复原来的选择;替换 / 删除的出站清掉延迟历史(旧定义测的不算),重建的 urltest 启动时按间隔缓存补测。动手之前先查完能查的(解析、名字、依赖在不在、删掉的还有没有人依赖),中途建失败才会留下前面已经换好的部分,错误里带着已经做了什么。
- **detour 按名字取当前出站**(`common/dialer/detour.go`):上游 DetourDialer 第一次拨号时取到出站就一直缓存,出站被替换后链式代理 / 带 detour 的 DNS 服务器还在用关掉的旧对象。现在每次拨号按名字取(一次读锁下的 map 查找)。
- **出站管理器的依赖记账**(`adapter/outbound/manager.go`):上游 `Create` 替换同名出站时不撤旧出站登记过的依赖,组换掉成员之后旧成员永远算「还有人依赖」、删不掉;`Remove` 先删后查依赖,报错时已经把出站从表里摘了一半。现在替换时撤掉旧依赖、删除前先查;出站表按写时复制换(`Outbounds()` 交出去的切片别人可能正在遍历);旧出站关不干净只记警告,不再让已经起来的新出站没登记。
- **回归**:`hot_outbound_test.go`(放回仓库根的 `openbox_hot_outbound_test.go`)起真内核:只发节点不带组 → 409 且不动;带上组 → 流量立刻走新定义、selector 从缓存恢复选择;只换 detour 目标不重发链式节点 → 链式节点按名字取到新的;删除时组还拿着 / detour 还指着 → 409;新增节点、解析失败 400、WireGuard endpoint 新增删除;一边 4 路不停拨号一边连续替换 30 次(`-race` 下只有上游启动时网卡监视器那一处老竞态)。撤掉 detour 补丁时「只换 detour 目标」那一步失败,撤掉管理器补丁时删除那一步报「is depended by sel, final, sel, final…」。
- **对客户端的影响**:没有行为变化。客户端不调这个接口;detour 和管理器的改动只在出站被替换时才有区别。

面板配套(同一版):订阅和节点站点直连的地址从路由 / DNS 规则里挪进两份 source 格式的本地规则集(`obnode-direct` / `obnode-direct-ip`),节点换了服务器地址只改写文件、内核自己重新加载;域名过滤的集合改成固定名字,名单更新只换文件。两者都不需要内核改动。

## 不通先复查、测速统一排队(tcp14)

`1.14.1-openbox-tcp14` 在 tcp13 上加 `probe-confirm-pacing.patch`(新文件 `common/urltest/confirm.go`、`common/urltest/pacer.go`,改 `probe.go`、`urltest.go`、组 `protocol/group/urltest.go`、Clash API 的单节点 / 组测速接口和 daemon 手动测速)。起因是 2026-09-30 正式路由器每小时一次「所有-自动」288 个节点的测速:10 个并发一口气测,把运营商大内网(wan0)的新建连接冲垮——那一分钟里路由器直连正常节点服务器的 TCP 从 0.13 秒变成 1–2 秒、还有超时,测速七成假超时,自动组 / 故障转移页签据此立刻换到坏节点,真实流量断了 5 分钟。

- **不通先复查**(用户 2026-09-30 定的规则:按指定间隔检测;不通 → 10 秒后再测一次;通就回到正常周期;还不通才换节点 / 换页签):上游测失败(或真实连接拨号失败)立刻删掉这个节点的延迟记录,所在的自动组马上换。现在**正在被某个 urltest 组用着的节点**失败,先保留记录(组不换),`ConfirmDelay`(10 秒)后复查:通过就记新结果,再失败才删、让所有 urltest 组重新择优。没被用着的节点照旧失败即删——不涉及切换,而且一批里上百个失败要是都复查,10 秒后又是一次冲击。urltest 组在 PostStart 时向历史存储登记(`SelectedTags` / `Reselect`),关闭(包括运行中被替换)时注销。
  - **复查就是「一个比这次失败更新的结果」**,和别的测速一样经 `Probe`:面板故障转移的复查也是在同一次失败 10 秒后到,谁先到谁真测,后到的直接拿那个结果(正在测就加入),同一个节点只多测一次(评审发现过两边各测一次;面板复查带 `since` = 它看到的那次失败的时刻)。比较按毫秒:面板回传的是 Clash API 给的毫秒时间,失败本身不能算「更新」。(**补丁里漏了这一处**:发出去的 tcp14~tcp20 实际按纳秒比,tcp21 才补上,见下面「复查按整毫秒认更新的结果(tcp21)」。)
- **测速统一排队**:所有经 `HistoryStorage.Probe` 的测速共用一份额度——最多 `ProbeConcurrency`(4)个同时测、相邻两次开始至少隔 `ProbeSpacing`(0.25 秒),不管是组批量、单节点、复查、内核自己的定时检测还是面板发起的;线路只看总量。三档优先级,空出来的名额按这个顺序给:
  - `critical`(保流量:上面的 10 秒复查、面板故障转移的页签复查)排最前,也占额度;
  - `interactive`(有人在等结果:手动测速;面板故障转移的例行检测也用这一档);
  - `background`(默认:定时测速、组自己的间隔检测、浏览器自动补测)最多只占 3 个名额,总留一个给前两档——后台大批测速时复查 / 手动不用干等。
  排队不算失败:节点自己的超时从拿到名额才开始算;组请求结束时还在排队的成员照样轮到、照常记结果(不重犯 tcp4 那个「请求一断全记超时」)。同一个节点正在排队(或正在测)时别的请求加入等同一个结果,不重复测;更高一档的请求加入一个还在低档队里的,把它挪到那一档(手动 / 复查碰到后台正要测的节点不用等整个后台队列)。
- **组正在测时不再回空**:上游组测速碰上这个组正在测(`checking`)直接回空结果,调用方分不出「都没通」,面板的定时测速会把到期成员全记成超时(评审发现)。现在等正在进行的那一轮测完、回它的结果;那一轮是被中途掐断的就自己再测一轮。
- **接口**:`GET /proxies/<节点>/delay` 和 `GET /group/<组>/delay` 加 `priority=critical|interactive|background`;单节点默认 interactive,组测速 `force=true`(手动)默认 interactive、`force=false`(面板定时)默认 background。单节点另加 `since`(毫秒):比它新的结果即使 force 也直接用、正在测的加入。单节点的 `timeout` 从拿到名额开始算;组测速不再按「10 个一波」算整次请求的期限(限速后排队时间算不准,期限一到还没测的成员会被当成失败),请求持续到成员测完、最长 15 分钟,由调用方决定等多久,调用方先放弃时还没开始的成员就是没测(不记失败);测完的回应带 `X-Openbox-Group-Check: complete`,正文里没有的成员就是这轮没测通。新增 `GET /openbox/probes` → `{"running","critical","interactive","background","limit"}`,面板用它提示手动测速在排队。单节点测速失败(503 / 504)的回应多带 `error`(原始报错),面板据此说清失败原因,不用再补拨一次。
- **回归**:`urltest_confirm_test.go`(正在用的节点失败保留记录、复查只一次、复查通过记新结果、两次失败才删并让组重选、没人用的失败即删不复查、更新的通过优先、关闭时取消、注销后不再保护、复查用活的上下文;面板复查在内核复查之前 / 之后 / 正在测时到,同一个节点都只多测一次)和 `urltest_pacer_test.go`(总量与间隔、后台最多占 3 个名额、critical → interactive → background 的顺序、critical 加入时提级、排队不占超时且请求取消后照样测完记结果、每个内核一份额度),放回 `common/urltest/openbox_confirm_test.go` / `openbox_pacer_test.go`。面板的真内核集成测试另外按真实时间核对「内核复查 + 故障转移复查」每个节点只多测一次、组正在测时加入拿完整名单、后台占着名额时 critical 复查提到最前。
- **对客户端的影响**:libbox 用同一份补丁,客户端界面的手动测速(daemon 那条路)失败也改成「正在用的先复查」,测速同样受 4 个并发 / 0.25 秒间隔约束。

## 不进内核的流量交给路由器(tcp15)

`1.14.1-openbox-tcp15` 在 tcp14 上给依赖 `github.com/sagernet/sing-tun` 打 `sing-tun-pass-mark.patch`(和 `sing` 一样复制到 `./third_party/sing-tun-patched` 再 replace;新文件 `openbox_pass_mark.go`、`openbox_pass_mark_linux.go` 和测试,改 `redirect_nftables.go`、`redirect_nftables_rules.go`、`nfqueue_linux.go`)。

- **起因**(2026-10-01 正式路由器,双线 + mwan3):sing-tun 的 auto_redirect 把「不进 tun」的流量——Open-Box 进内核前放行的终端 / 端口 / 直连应答、预判判成放行的连接、以及所有没送进 tun 的 UDP / ICMP——在包和连接上都**整个**换成输出标记 0x2024。0x2024 同时是路由标记(`ip rule fwmark 0x2024 lookup main`),这些流量被逼着走主路由表;mwan3 记在连接标记 0x3F00 里的线路也被冲掉:wan1 进来的 UDP(端口转发的 hy2 / tuic)回包从 wan0 出去,mwan3 的策略对 UDP 和「不进内核」的终端全部失效。用户定的原则:**Open-Box 只决定进不进内核,不进内核的交给路由器自己处理**。
- **放行位** `OpenBoxPassMark = 0x02000000`:只按位或上、按位与判断,包标记和连接标记的其余位原样保留(避开 mwan3 的 0x3F00、GL.iNet 的 0xF000、PBR / Tailscale 的 0xFF0000、ctinfo 惯用的 0xFC000000 + 0x01000000、sing-box 自己的 0x2023–0x2025)。每条链(排除规则开头)见到包或连接带这一位就 return;预判链和 UDP 链把它在包和连接之间互相带上,后续包不再进 nfqueue;预判的「放行」判决改成「包原来的标记 | 放行位」;没进 tun 的 UDP / ICMP 只或上这一位。sing-box 内部没有任何路由查找依赖它。
- **不变的**:内核自己发出的流量仍打 0x2024(s-ui 这类外部程序设 routing_mark 8228 主动避开内核的做法照旧有效),送进 tun 的仍是 0x2023,0x2025 仍是重置。
- **Open-Box 那边**(面板 + init 脚本):进内核前放行改打这一位(`meta mark set meta mark or …`,连接标记同);策略路由补两条——`pref 8998 fwmark 0x2000000/0x2000000 goto 9010`(纯 tun 兼容模式下跳过 tun 的规则;auto_redirect 模式下 9010 不存在,这条按内核的规矩视作未解析、不生效)和排在 `32767 lookup default` 之后的 `fwmark 0x2000000/0x2000000 unreachable`(主表查不到路由时到此为止,不掉进 auto_redirect 的兜底规则 `32768 not fwmark 0x2024 lookup <tun 表>`)。mwan3 的规则(1001–3002)排在这些之前,带它标记的包照 mwan3 走。
- **回归**:`openbox_pass_mark_linux_test.go`(放行位不和上面那些掩码重叠;用一个只认标记读写 / 按位 / 比较的小求值器跑生成的 nft 表达式:判断对各种标记都对、或上放行位不动其余位、预判链的「互相带上」两条规则对首包 / 后续包 / tun 连接 / 无关连接各自的结果)。这组测试只在 Linux 下编译:`hotfix_run_patch_tests` 在 Linux 构建机上直接跑,macOS 上只编一遍 Linux 测试程序。
- **对客户端的影响**:Android / macOS 的 libbox 不用 auto_redirect,行为不变;sing-tun 换成打过补丁的副本,客户端内核要跟着重编(同一版本串)。

## auto_redirect 不再 fw4 reload、tun 句柄不给子进程(tcp16)

`1.14.1-openbox-tcp16` 在 tcp15 上给 sing-tun 再打 `sing-tun-openwrt-fw4.patch`(改 `redirect_nftables_rules_openwrt.go`、`tun_linux.go`),排在 `sing-tun-pass-mark.patch` 之后。

- **起因**(GitHub #426,EzOpWrt,PassWall 同时在跑):上游 auto_redirect 起来和收尾时各执行一次完整的 `fw4 reload`,把别的插件挂在 fw4 上的脚本整个重跑一遍,装着它们的路由器上一次要几十秒。内核起得慢(`initialize auto-redirect take too much time`),这期间被停就 `did not close!`;`/dev/net/tun` 打开时没带 O_CLOEXEC,`fw4 reload` 和它拉起的脚本(连脚本里的 `sleep`)都继承了 tun 句柄,内核退了 tun 还被占着,下一个内核 `TUNSETIFF: device or resource busy`,收尾时又 reload 一遍、拖半分钟才 FATAL。procd 一直把它拉起来,状态总是「在跑」,节点 / 策略 / 日志全是空的。开发路由器加一个睡 25 秒的 fw4 脚本 include、连着重启两次,内核日志和用户的一模一样。
- **不再 reload**:`/etc/nftables.d/0-sing-box-auto-redirect.nft` 照写(以后谁重载 fw4,由它把规则带上),当下直接把同样四条规则(fw4 input / forward 链里 iifname / oifname 是 tun 的 accept,注释和片段相同)插到链的最前面;收尾时删片段、按注释删掉这几条。先按注释删掉已有的再插:上次没收尾干净的、别人重载 fw4 时从片段带上的都不会重复。插 / 删用单独的连接单独提交,和 auto_redirect 自己那张表的批量互不牵连;和别人的 fw4 reload 撞上(句柄失效、整批失败)时重新列一遍再来一次。规则沿用 Docker 兼容那段的写法(`nftablesDockerCompatibilityRule`)。
- **O_CLOEXEC**:`/dev/net/tun` 打开时带上,子进程不再继承 tun 句柄。
- **回归**:开发路由器(OpenWrt 25.12 x86)加一个睡 25 秒的 fw4 脚本 include。tcp15 连着重启两次:`did not close!`、`TUNSETIFF busy`,状态「在跑」而 tun 不在的时间超过半分钟;tcp16 同样两次重启都在 1 秒内返回,没有一条 WARN / FATAL,没有别的进程拿着 tun。fw4 链里放行 tun 的规则在别人 `fw4 reload` 之后、内核重启之后都正好各 2 条,停内核后规则和片段都删掉;经内核访问 Google / Cloudflare / 百度正常。Ubuntu(没有 fw4)起停正常。没加 Go 测试:这两处都要 root 和真的 netlink / tun 才测得到。
- **对客户端的影响**:Android / macOS 的 libbox 不用 auto_redirect,tun 句柄由系统给,行为不变;sing-tun 补丁变了,客户端内核要跟着重编(同一版本串)。

## auto_redirect 提交 nft 规则时接收缓冲区塞满(tcp17)

`1.14.1-openbox-tcp17` 在 tcp16 上给 `github.com/sagernet/nftables`(sing-tun 用的 nftables 库)打 `sagernet-nftables-reply-buffer.patch`(改 `conn.go`),同样复制到 `third_party/nftables-patched` 再 replace;回归测试 `nftables_reply_buffer_test.go`。

- **起因**(iStoreOS 旁路由用户 2026-10-05,升级到 0.1.286 后):内核重启时连着两次 `auto-redirect: setup nftables: flush nftables: netlink receive: recvmsg: no buffer space available`,面板降级成纯 tun;纯 tun 不接管终端 DNS,旁路由的手机直接问主路由、拿到被污染的地址,上不了外网,要手动再重启一次内核(272 起「重启 / 升级后要再重启内核」那组都是这样)。`Flush` 把整批消息一次发出去,内核处理这批的同时把每条的确认塞进 socket 接收缓冲区,全部处理完才开始读;批大了确认塞不下,内核直接丢、读的时候 ENOBUFS。库里只在「批太大发不出去」(EMSGSIZE)时放大缓冲区,而且用的 SO_RCVBUF 受 rmem_max 限制。sing-tun 写集合元素是每 1000 个一批单独提交,出事的是最后那批(链和规则),条数随这台机器的规则、地址浮动。
- **改法**:照 nft 命令行(`mnl_batch_talk` 按条数 × 1024 调接收缓冲区),`Flush` 发之前按消息条数放大接收缓冲区,先用不受 rmem_max 限制的 SO_RCVBUFFORCE(内核以 root 跑),不行退回 SO_RCVBUF;只放大不缩小。
- **回归**:把 `net.core.rmem_default` 临时调小模拟缓冲区不够。colima(Ubuntu arm64)独立网络命名空间里最小的 auto_redirect 配置:tcp16 在 16 KB 时报和用户一字不差的 FATAL,tcp17 缩到 4 KB 照常起来、80 条规则都在。开发路由器(OpenWrt x86,真实配置):tcp16 在 16 KB 时同样 FATAL;tcp17 在 16 KB、4 KB 都起来,恢复后正常重启,auto_redirect 的表在、fw4 放行 tun 的规则各 2 条、百度 / Google / Cloudflare 正常。ubuntu23 tcp17 在 4 KB 起来。单元测试在 Linux 下 root / 非 root 都过(非 root 时 SO_RCVBUFFORCE 设不进去,退回 SO_RCVBUF 到 rmem_max)。
- **面板兜底**:`deploy.mjs` 的 `TRANSIENT_REDIRECT_FATAL`(缓冲区塞满 / 分不到内存)原样隔 2 / 5 / 10 秒再起三次,都不行才降级纯 tun(以前原样只再起一次)。
- **对客户端的影响**:Android / macOS 的 libbox 不用 auto_redirect,行为不变;版本串变了,客户端内核下次发版跟着重编。

## REALITY 连不上新版 Xray 服务端(tcp18)

`1.14.1-openbox-tcp18` 在 tcp17 上给 sing-box 打 `reality-mlkem.patch`(改 `common/tls/reality_client.go`,排在 `probe-confirm-pacing.patch` 之后);回归测试 `reality_mlkem_test.go`。上游 SagerNet/sing-box#4520 至今没修(1.14.2、1.15 alpha 都没有)。

- **起因**(GitHub #427 #416,VLESS + REALITY + Vision,3x-ui 新版 / Xray 26.9.30,同一链接 PassWall(Xray 内核)能连):`reality verification failed`。新版 Xray 服务端有两道门,sing-box 客户端都过不去:
  1. **Xray 26.9.8 起**(REALITY 8cdf7bf9c7f0):ClientHello 必须带 X25519MLKEM768 的 key share,且排在普通 X25519 前面;上游客户端特意把 X25519MLKEM768 从曲线和 key share 里删掉。
  2. **Xray 26.3.27 ~ 26.9.7**:没写 `minClientVer` 时默认只认 26.3.27 以上的客户端(启动时警告 `The default minimal client version is Xray-core v26.3.27`),上游客户端在 session id 里写死报 1.8.1。
- **改法**(照 Xray 客户端):指纹给什么 key share 就发什么,不再删 X25519MLKEM768;认证密钥取 `KeyShareKeys.Ecdhe`,没有单独的 X25519 时取混合密钥里 X25519 那一半(`MlkemEcdhe`);session id 里报 26.9.30。
- **回归**:colima(Ubuntu arm64)里 Xray 26.9.30 / 26.7.28(各自默认配置和 `minClientVer: 1.8.0` 两种)、tcp18 自己当 REALITY 服务端,× tcp17 / tcp18 客户端 × chrome / firefox / safari / ios / edge,经节点访问百度。tcp18:26.9.30 上 chrome 通;26.7.28 默认配置五个指纹全通;放开版本的 26.7.28、sing-box 服务端全通。tcp17:只有放开版本的 26.7.28 和 sing-box 服务端通。两版用错的公钥都被拒。26.9.30 上 firefox / safari / ios / edge 不通是这几个指纹本身不带 X25519MLKEM768(uTLS 里是老版本浏览器),Xray 客户端用它们一样不通——新版服务端要用 chrome 指纹(链接默认就是)。单元测试:REALITY 客户端发出的 key share 分组和同一指纹的 uTLS 原样一致,chrome 带 X25519MLKEM768。
- **对客户端的影响**:Android / macOS 的 libbox 用同一份 REALITY 代码,App 里的 REALITY 节点同样受益,**要跟着重编、一起发版**。

## 测速可接受状态码(tcp19)

`1.14.1-openbox-tcp19` 在 tcp18 上加 `expected-status.patch`(新文件 `common/urltest/expected.go`,改 `common/urltest/urltest.go`、`option/group.go`、组 `protocol/group/urltest.go`、Clash API 的单节点 / 组测速接口、daemon 手动测速),排在 `reality-mlkem.patch` 之后;回归测试 `urltest_expected_test.go`。

- **起因**(GitHub #395 #419 #482):上游测速只发一次 HEAD,拿到任何应答就算通,不看状态码。节点被站点拦(谷歌系、GitHub 对脏 IP 回 403)、测速地址回 404 时照样记成好的,自动择优、故障转移都不会换走。
- **改法**(写法照 mihomo 的 expected-status):测速可以只认某些状态码——`ExpectedStatus`,空 / `*` = 什么应答都算通(上游行为,默认),否则状态码或范围用 `/` 或 `,` 隔开(`204`、`200/204`、`200-299/302`)。应答不在里面就算这次测速失败,原因 `unexpected status <码>`(面板据此归成「状态码不符」)。重定向照旧不跟。
  - urltest 组选项 `expected_status`(写错了内核起不来,`parse expected_status`);组的批量测速、正在用的节点失败后的复查都按它判。
  - Clash API 单节点测速 `GET /proxies/<名>/delay` 和 selector 组的 `GET /group/<名>/delay` 收 `expected` 参数(写错回 400);urltest 组照旧用自己的地址和 `expected_status`。不带参数和以前一样。
  - 测速缓存(tcp14 的 `Probe` / 复查)按「节点 + 地址 + 期望」记(`ProbeLink`):同一节点同一地址、期望不同的两次测速不共用结果;不带期望时键和以前一字不差。
- **面板**:节点组(自动择优 / 故障转移)和后端设置的测速地址旁边各加一栏「可接受状态码」(组的优先、没写用全局);都没写时生成的配置里没有 `expected_status`,和 tcp18 一样。故障转移管理器、手动测速用全局地址时把 `expected` 带上。
- **回归**:单元测试覆盖写法解析(合法 / 非法)、各种状态码通不通(403 / 404 / 503 在 `200-399` 下不通、302 通、不带期望时 403 也通)、缓存键分开。开发路由器(OpenWrt x86)上对同一个节点:不带参数 200;`expected=200`(测速地址回 204)503 `unexpected status 204`;`204`、`200-299` 200;`abc` 400。全局设成 204 后重新部署,14 个 urltest 组(含故障转移内部子组)都带上 `expected_status`,内核正常起来、组照常选节点;恢复后配置里不再有这个字段。ubuntu23 同版本起停正常。
- **对客户端的影响**:App 本地分流的配置由客户端引擎生成,组上写了可接受状态码时同样带 `expected_status`,libbox **要跟着重编到 tcp19**,不然这类配置在 App 里起不来。

## iOS 网络扩展省内存(tcp20)

`1.14.1-openbox-tcp20` 在 tcp19 上加 `low-memory.patch`(新文件 `protocol/group/openbox_workers.go`,改组 `protocol/group/urltest.go`、`route/rule/rule_set_local.go`),排在 `expected-status.patch` 之后;回归测试 `urltest_workers_test.go`、`rule_set_watch_test.go`(后者在路由器标签和加 `with_low_memory` 的标签下各跑一遍)。

- **起因**:iOS 的网络扩展按进程占用(phys_footprint)算内存,上限 50 MB,超了系统直接杀掉、VPN 断开。用正式路由器的本地分流配置(12 个自动选择组、几百个节点)在 iPhone 上实测稳定在 38 MB 左右:内核刚起来就有约 790 个协程、8 MB 栈,其中约 600 个是组测速给每个成员各起的协程在排队(sing 的 `batch.Go` 一上来就给每个任务起协程等名额,加上 tcp14 的全局排队,排到之前一直挂着),48 份本地规则集各有一个文件监视(各占一个阻塞在 kevent 的线程)。
- **改法**:
  - 组测速(`URLTestOutbounds`)不再每个成员一个协程:每组 10 个工作协程依次取下一个成员(`runBounded`)。同时在测的还是每组最多 10 个、全局瓶颈还是 tcp14 的 4 个额度和 0.25 秒间隔,一轮的耗时、复查、三档优先级、组正在测时外部请求跟着等这一轮,都和 tcp19 一样;每个成员的探测函数一字没改(各自的超时、`context.WithoutCancel`)。成员按顺序开始测。
  - 带 `with_low_memory` 标签的构建(只有 iOS 的 libbox,`build-libbox.sh ios` 加的;`versions.sh` 的 `SINGBOX_BUILD_TAGS` 里没有)不监视编译好的 `.srs` 本地规则集;`.json` 的(热切换开关、节点站点直连)照旧监视。iOS 隧道在用到的下载规则集文件变了时(连着时从路由器同步到同名规则集的新内容)自己重载内核。路由器、Android、macOS、Windows、Linux 都不受影响。
- **回归**:单元测试:300 个任务、10 个工作协程时同时最多 10 个、每个都跑一次、按顺序开始、等待中的成员不占协程;`.srs` 在普通标签下有监视、在 `with_low_memory` 下没有,`.json` 都有。tcp14 / tcp19 的补丁回归测试照过;面板 `http-latency.integration.test.mjs` 全过,`latency-dedup.integration.test.mjs` 除「真实时间:复查合成一次」一项外全过——那一项在 tcp19 上同样失败(实际 [1, 0]、期望 [1, 1],三次一样),不是这次带来的。路由器 amd64 / arm64 能编过。
- **iPhone 实测**(iPhone 18 Pro,正式路由器的本地分流配置,开视频和网页 5 分钟):内核刚起来 26.5 MB、372 个协程(tcp19:30.4 MB、792 个),之后协程 430~560 个(tcp19:480~860 个),协程栈 4~5.5 MB(tcp19:7.4~8.7 MB),文件监视 18 个(tcp19:48 个)。稳定后的占用两版都在 38 MB 左右——libbox 让 Go 用到 40 MB 才紧着回收;省下的约 3 MB 是实际在用的(堆 + 栈从约 28 MB 到约 25 MB),体现在流量高峰时离 50 MB 的余量上。`manifest.py compare`:linux-amd64 = ios-arm64(多 with_low_memory)= android-arm64。
- **对客户端的影响**:iOS 的 libbox 要编到 tcp20(本来就是一起发);Android / macOS / Windows / Linux 的内核行为只多了组测速的协程少开,要跟着重编、一起发版。

## 复查按整毫秒认「更新的结果」(tcp21)

`1.14.1-openbox-tcp21` 在 tcp20 上加 `probe-since-millisecond.patch`(只改 `common/urltest/probe.go`),排在 `low-memory.patch` 之后;回归测试加在 `urltest_confirm_test.go`(`TestOpenBoxConfirmRecheckSinceMillisecond*`)。

- **起因**:面板 `latency-dedup.integration.test.mjs`「真实时间:复查合成一次」在 tcp19 / tcp20 上大多失败(实际 [1, 0]、期望 [1, 1]):复查那一轮,没被组选中的 node-b 没再测。故障转移的复查(面板 failover-manager、App 的 `OkHttpFailoverKernel`)带 `since` = 它看到的那次失败的时刻,只有毫秒(Clash API 回的 `time` 到微秒 / 纳秒,解析后剩毫秒);`Probe` 拿缓存结果的完成时间和它按纳秒比,失败本身(`…39.010172`)晚于 `since`(`…39.010`),被当成「比这次失败更新的结果」——复查拿回的就是那次失败,一个请求也没发。
- **影响**(tcp14~tcp20,这几版的 `probe-confirm-pacing.patch` 一字不差;开发路由器、ubuntu23 上的 tcp19 / tcp20 实测同样):只有故障转移组受影响(自动择优组靠内核自己的复查,不经 `since`)。「不通 → 10 秒后再测一次 → 还不通才换」里的复查:内核只替「正在被某个 urltest 组用着」的节点复查,其余的只有面板复查这一次,而它拿回的是失败本身——单节点页签、手动选择页签的节点,多节点页签里子组没选中的成员(碰巧被别的自动组用着的除外)等于从来没复测,其中已经恢复的也照样算挂;面板复查比内核复查先到时,子组正在用的那个也一样。结果是节点已经恢复也照样换页签,当前页签和备用都挂时直接切到拒绝兜底。
- **为什么以前没发现**:tcp14 的提交说明和上面那节都写着「比较按毫秒」,本机测试内核 `panel/.tools/sing-box`(tcp14,09-30 20:21 编)也确实按毫秒比——它是按生成补丁之前的源码编的;随后生成进仓库、编进发布包的补丁(哈希 `57bcd03…`,tcp14~tcp20 都是它)里是 `Time.After(since)`,用发布版 tcp14 的源码包重编 darwin 版同样复现。集成测试偶尔能过,是两个组偶尔选了不同的节点:两个节点都「正在用」,内核自己把两个都复查了。
- **改法**:`Probe` 判断「比这次失败更新」改成按整毫秒比(`newerThan`):毫秒的 `since` 不再把失败本身算进去,10 秒后新测的结果照样算,面板复查和内核复查照样合成一次;内核自己的复查传的是精确的失败时刻,同一毫秒里稍后完成的结果不算,最多多测一次。接口、配置、面板、App 的代码都不用改。
- **回归**:Go 单元测试按面板真实带的毫秒 `since`:没被用着的节点,复查必须真测;正在用的节点,面板复查先到也必须真测,内核复查随后用这个结果(只多测一次、两次都失败才删记录);内核复查先到时,面板复查用它的结果。前两项在 tcp20 的源码上稳定失败,tcp21 通过。面板集成测试让 node-b 慢 300 毫秒(超过组的容差 50 毫秒,两个组都只选 node-a,测试先断言这一点):发布版 tcp14、tcp19、tcp20 每次都是 [1, 0](3 / 3 / 5 次),tcp21 连跑 10 次全过。tcp14~tcp20 的补丁回归测试(含 `with_low_memory` 那一轮)照过。开发路由器(OpenWrt x86)和 ubuntu23 上用临时实例(只有 direct 出站)对比:tcp19 / tcp20 对「`since` = 失败时刻的毫秒」复用了失败本身,tcp21 真测。
- **对客户端的影响**:App 的故障转移同样带 `since`,libbox 要编到 tcp21 才修好(iOS 还没接故障转移)。

## 客户端(2026-09-27 起)

Open-Box 的 Android、macOS 安装版、Windows 安装版(以后还有 iOS App Store 版)用和路由器**完全相同**的内核:同一上游、同一套补丁、同一组标签、同一个 Go、同一个版本串。Windows 直接用这里编出的命令行 `sing-box.exe`(`build-windows.sh`,待写),Android / macOS 用同一份源码编出的 libbox:

```sh
JAVA_HOME=/path/to/jdk17+ OPENBOX_GO_BINARY=/path/to/go scripts/singbox-tcp-dns-hotfix/build-libbox.sh android
python3 scripts/singbox-tcp-dns-hotfix/manifest.py compare <路由器内核目录> .build-cache/libbox/libbox-<版本>-android-arm64
```

`compare` 通过才算同一个内核。规范见 `docs/superpowers/specs/2026-09-27-client-kernel-sync.md`。

改这里的补丁、标签或版本时:客户端内核要一起重建、一起发;新补丁在上面的说明里写一句"对客户端的影响"。

## SOCKS5 的 UDP 中继地址到不了时改用服务器地址(tcp22)

`1.14.1-openbox-tcp22` 在 tcp21 上加 `sing-socks-udp-relay.patch`(打在依赖 `third_party/sing-patched` 上:改 `protocol/socks/client.go` 里 UDP ASSOCIATE 那一行,新文件 `protocol/socks/openbox_relay.go`),排在 `sing-cached-packet-race.patch` 之后;回归测试 `socks_udp_relay_test.go`(`TestOpenBoxSocksRelayAddress`,纯 Go,哪个系统都跑)。

- **起因**(GitHub #532):链式代理「VLESS 中转 → SOCKS5 落地」TCP 通、UDP 不通。上游的 SOCKS5 客户端照着 UDP ASSOCIATE 回的中继地址(`response.Bind`)原样发;回的是到不了的地址时 UDP 就断了。复现在 `.build-cache/obtest-lab/repro532/`(colima,lo 上临时加公网样子的地址模拟 VPS)。
- **改法**:中继地址是 `0.0.0.0` / `::` 一律换成服务器地址;内网地址(含 CGNAT、链路本地)在服务器是公网地址或域名时换(云主机 1:1 NAT:网卡上只有内网地址,Xray 的 socks 入站不填 ip 时回的就是 TCP 连接的本端地址,发到服务器公网地址由 NAT 转回去);端口照用。服务器本身就在内网时照用它回的地址,公网中继地址也照用。
- **本机地址(127.0.0.1)不换**:colima 实测 Xray 26.9.30 的 socks 入站 UDP 中继端口就开在 `ip` 填的地址上(填 127.0.0.1 就只有 127.0.0.1:端口),换成服务器地址照样进不去;而中转和 socks 在同一台机器、中转又不拦本机目标(老版 Xray、sing-box)时,原样发往 127.0.0.1 是通的,换了反而断。3x-ui 的 socks 入站默认 `ip: '127.0.0.1'`,这种只能在服务端把 IP 改成机器的地址(#532 的报告人就是这样)。新版 Xray 的 freedom 默认拦发往本机 / 内网的目标(日志 `blocked target`)。
- **对客户端的影响**:App(Android / iOS 的 libbox、三个电脑版 openbox-core)的链式代理用的是同一个 SOCKS5 客户端,要按 tcp22 重编、一起发版。

## REALITY 老服务端碰上支持 MLKEM 的伪装站:校验失败就换一种 key share 再拨一次(tcp23)

`1.14.1-openbox-tcp23` 在 tcp22 上扩充 `reality-mlkem.patch`(多改 `common/tls/client.go`);回归测试仍在 `reality_mlkem_test.go`(新增 `TestOpenBoxRealityMLKEMFallback`、`TestOpenBoxRealityDialerRetry`)。

- **起因**(GitHub #527 #555,v0.1.287 / tcp18 起):tcp18 为了连上 Xray 26.9.8 以上的新服务端,chrome 指纹的 ClientHello 一律带 X25519MLKEM768。Xray 25.5.16 之前的老服务端(xtls/reality v0.0.0-20240712 起那一批)要求伪装站选 X25519;伪装站本身支持 X25519MLKEM768(Fastly 上的 www.gov.uk、Google 等)时,伪装站选了 MLKEM,老服务端认不出,把连接原样转给伪装站,客户端拿到伪装站的真证书 → `reality verification failed`。mihomo 默认不带(节点写了 `support-x25519mlkem768: true` 才带),所以 OpenClash 能连。
- **改法**:每个出站记住上次能用的是「带 / 不带 MLKEM」(默认带,和 tcp18~22 一样)。校验失败、且这次的指纹确实带了 MLKEM(去掉后还有别的 key share)就换成另一种;`tls.Dialer`(VLESS / Trojan / VMess / AnyTLS / HTTP 和 ws、httpupgrade、http、grpclite 传输都经它)看到 `RealityVerificationError.Retry` 就当场重新拨一次;gRPC 传输自己握手,由下一条连接用上。不带也失败就换回去,所以新服务端偶尔失败一次也不会卡在不带的状态;公钥填错这类两种都失败的,每次拨号最多多试一次。几条连接同时失败只换一次(CompareAndSwap)。克隆出来的配置共用这份记忆。报错原文不变,面板照旧认成「TLS 握手失败」。
- **对客户端的影响**:App(Android / iOS 的 libbox、三个电脑版 openbox-core)用同一份 REALITY 代码,要按 tcp23 重编、一起发版。


## tcp24：按测试条件隔离选路和失败复查（2026-10-15）

- URLTest 选路与 10 秒失败复查使用同一节点、网址、预期状态码的记录；其他条件的成功不会掩盖失败。
- 原有通用测速历史保留用于展示；`GET /proxies/<tag>?url=...&expected=...` 只读返回对应条件的 `probe` 记录，供路由器和客户端确认恢复，不发起额外探测。
- 嵌套组按父组的条件检查实际节点；复查期间切换子组时固定原节点，热替换或删除节点时清理旧条件记录和待执行复查。
- 保留原有探测额度、10 秒复查和 iOS 低内存构建；路由器与所有客户端使用相同补丁重编。
- 回归覆盖不同网址/状态码、嵌套选择、真实 10 秒复查、热替换及 Go/JS 恢复判断一致性。


## tcp25: HTTP 方法兼容（#586）

部分站点拒绝 HEAD，但正常处理 GET。仅对 HEAD 的 405 / 501 回退一次 GET，仍按用户设置的可接受状态码判定；403、404、超时不会触发重试。两次请求共用原有超时，响应正文不读取、不缓存，始终走同一节点，不跟随重定向。返回 301 只代表满足设置的连通性条件，不能证明流媒体已解锁。路由器及各平台客户端共用此补丁。

## tcp26: 进程驻留内存显示

Clash API `/memory` 增加可选 `rss` 字段，返回当前进程驻留内存。保留原有 `inuse` 字段及其语义，旧客户端兼容；不支持读取 RSS 的平台继续使用原有值。面板优先显示 RSS，避免把 Go 分配器保留空间误当作实际驻留内存。本轮不修改内存限制或流量处理策略。

## 后台探测默认值（openbox-40）

URLTest 后台单节点探测与失败确认统一使用 5 秒超时，与负载均衡共享同一常量；排队时间不计入探测超时。显式传入的手动测速超时和普通业务连接的拨号预算保持原有逻辑，全局 TCP 超时不变。

负载均衡未指定检测间隔时默认 120 秒。分组编辑器、JavaScript / Go 配置编译器与原生内核保持一致；已保存的合法间隔（包括 30 秒）继续保留。故障及恢复检查仍沿用独立的快速节奏，真实连接失败反馈与回退不受正常检测间隔影响。

## ECH 自动降级与 SIP003 v2ray-plugin 证书兼容（openbox-61）

`ech-fallback.patch`（测试位于 `ech_fallback_test.go` 与 `sip003_v2ray_tls_test.go`）：

- 当 ECH 的 HTTPS DNS 查询失败、超时或返回空记录时，零重连降级为普通 TLS 握手并进入 60 秒冷却窗口；当服务端在握手阶段拒绝 ECH 且未给 `RetryConfigList` 时，标记绕过 ECH 并当场重拨普通 TLS，后续若普通 TLS 也失败则自动解除绕过自愈。
- Shadowsocks SIP003 `v2ray-plugin` 开启 `tls` 且未显式指定 `cert` / `certRaw` 自定义根证书时，默认启用 `Insecure = true` 免检服务端证书，兼容机场自签、过期及 Cloudflare 源站证书；指定了 `cert` / `certRaw` 时仍严格按自定义根证书校验。

## 负载均衡默认检测间隔对齐 300 秒（openbox-66）

`load_balance.go` 未显式指定 `interval` 时的默认检测间隔由 `120s` 调整为 `300s`（`5m`），与面板后端、Go/JS 配置引擎及 Mihomo 默认值保持一致；已保存的合法自定义间隔（如 `30s` / `120s` 等）及独立故障确认与恢复节奏不受影响。
