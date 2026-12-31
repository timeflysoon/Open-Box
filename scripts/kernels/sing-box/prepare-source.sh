# Shared source preparation for every Open-Box kernel build: the router (build.sh) and the clients (build-libbox.sh).
# Sourced, not executed: the caller keeps using the variables below and ends up inside the patched source tree.
# Every target builds from exactly this tree — that is what "the same kernel as the router" means
# (docs/superpowers/specs/2026-09-27-client-kernel-sync.md). Change the patch set only here.
#
# Needs: hotfix_dir (this directory), hotfix_go (go binary), versions.sh already sourced.
# Sets:  hotfix_work (fresh temp workspace), hotfix_src (patched source tree, the cwd afterwards),
#        hotfix_sing_dir (patched copy of the sing dependency, inside the tree); exports GOTOOLCHAIN.

# Require exact context and reject a reversed or previously applied patch.
apply_patch() {
  patch -p1 --fuzz=0 --forward --batch --no-backup-if-mismatch -d "${2:-.}" < "$1"
}

# Go 版本钉在 versions.sh 的 SINGBOX_GO_VERSION。以前没钉,实际由上游 go.mod 的 go 行自动选(1.14.1 → go1.25.5,
# tcp11 的 BUILD-INFO 为证);路由器和客户端必须用同一个,所以显式写死,对不上直接停
GOTOOLCHAIN="go$SINGBOX_GO_VERSION"
export GOTOOLCHAIN
hotfix_work=$(mktemp -d "${TMPDIR:-/tmp}/openbox-tcp-dns-build.XXXXXX")
printf 'Build workspace: %s\n' "$hotfix_work"
if [ -n "${OPENBOX_SINGBOX_SOURCE_ARCHIVE:-}" ]; then
  cp "$OPENBOX_SINGBOX_SOURCE_ARCHIVE" "$hotfix_work/source.tar.gz"
else
  curl -fSL --connect-timeout 10 --max-time 120 \
    "https://codeload.github.com/SagerNet/sing-box/tar.gz/refs/tags/v$SINGBOX_UPSTREAM_VERSION" \
    -o "$hotfix_work/source.tar.gz"
fi
if command -v sha256sum >/dev/null 2>&1; then
  hotfix_actual=$(sha256sum "$hotfix_work/source.tar.gz" | awk '{print $1}')
else
  hotfix_actual=$(shasum -a 256 "$hotfix_work/source.tar.gz" | awk '{print $1}')
fi
[ "$hotfix_actual" = "$SINGBOX_SOURCE_SHA256" ] || { echo 'Source archive checksum mismatch' >&2; exit 1; }
tar -xzf "$hotfix_work/source.tar.gz" -C "$hotfix_work"
hotfix_src="$hotfix_work/sing-box-$SINGBOX_UPSTREAM_VERSION"
cd "$hotfix_src"
hotfix_go_actual=$("$hotfix_go" env GOVERSION)
[ "$hotfix_go_actual" = "go$SINGBOX_GO_VERSION" ] || {
  echo "Go toolchain is $hotfix_go_actual, versions.sh pins go$SINGBOX_GO_VERSION" >&2
  exit 1
}
"$hotfix_go" version
apply_patch "$hotfix_dir/tcp-dns-short-connections.patch"
apply_patch "$hotfix_dir/http-latency.patch"
# udp-route-reject-leak.patch absorbed by upstream sing-box 1.14.11 (RoutePacketConnection -> RoutePacketConnectionEx); keep regression test udp_route_reject_test.go.
apply_patch "$hotfix_dir/tun-route-address-set-serialize.patch"
# tcp10:直连应答同步写进入口放行集合 + 连接跟踪清理。新包 common/openbox 的源码平铺在补丁目录里(manifest 只
# 记顶层文件的哈希,放子目录改了不会提示重建),这里按名字放回去;三个上游文件的挂钩在 .patch 里
apply_patch "$hotfix_dir/openbox-direct-answer-conntrack.patch"
mkdir -p common/openbox
cp "$hotfix_dir/openbox_pkg.go" common/openbox/openbox.go
cp "$hotfix_dir/openbox_pkg_directanswer_linux.go" common/openbox/directanswer_linux.go
cp "$hotfix_dir/openbox_pkg_directanswer_other.go" common/openbox/directanswer_other.go
cp "$hotfix_dir/openbox_pkg_conntrack_linux.go" common/openbox/conntrack_linux.go
cp "$hotfix_dir/openbox_pkg_conntrack_other.go" common/openbox/conntrack_other.go
cp "$hotfix_dir/openbox_direct_answer_hook.go" dns/openbox_direct_answer.go
cp "$hotfix_dir/openbox_conntrack_hook.go" experimental/clashapi/openbox_conntrack.go
# tcp13:运行中替换出站(订阅刷新 / 改节点组 / 改链式代理不重启内核)。Clash API 的 PUT /openbox/outbounds 在
# openbox_outbounds_hook.go;.patch 里是出站管理器替换 / 删除时的依赖记账、detour 按名字取当前出站、挂路由
apply_patch "$hotfix_dir/outbound-hot-replace.patch"
cp "$hotfix_dir/scope_hot_replace_test.go" adapter/openbox_scope_test.go
apply_patch "$hotfix_dir/endpoint-hot-replace.patch"
cp "$hotfix_dir/endpoint_hot_replace_test.go" adapter/endpoint/openbox_replace_test.go
cp "$hotfix_dir/openbox_outbounds_hook.go" experimental/clashapi/openbox_outbounds.go
# tcp14:自动优选 / 故障转移正在用的节点失败先不换,10 秒后复查一次,再失败才换(common/urltest/confirm.go);
# 所有测速共用一份内核额度(最多 4 个同时测、相邻两次开始至少隔 0.25 秒),分保流量 / 手动 / 后台三档(common/urltest/pacer.go);
# 单节点 / 组测速接口加 priority 参数,排队不占节点自己的超时;GET /openbox/probes 看排队(在 openbox_outbounds_hook.go)
apply_patch "$hotfix_dir/probe-confirm-pacing.patch"
# tcp18(GitHub #427 #416,上游 SagerNet/sing-box#4520 未修):REALITY 客户端不再删掉 X25519MLKEM768,认证密钥没有单独的
# X25519 时取混合密钥里 X25519 那一半——Xray 26.9.8 起的服务端要求 ClientHello 带 X25519MLKEM768,照 Xray 客户端改。
# tcp23(GitHub #527 #555):反过来 Xray 25.5.16 之前的老服务端碰上支持 X25519MLKEM768 的伪装站会校验失败;按出站记住哪种能用,
# 校验失败就换一种(带 / 不带 MLKEM),tls.Dialer 当场重新拨一次(common/tls/client.go 也在这份补丁里)
apply_patch "$hotfix_dir/reality-mlkem.patch"
# Whole DER certificate pins from Clash/Mihomo are not public-key pins.
apply_patch "$hotfix_dir/certificate-pinning.patch"
cp "$hotfix_dir/certificate_pinning.go" common/tls/openbox_certificate_pinning.go
cp "$hotfix_dir/certificate_pinning_test.go" common/tls/openbox_certificate_pinning_test.go
# tcp19(GitHub #395 #482):测速可以只认某些状态码(组选项 expected_status、Clash API 测速接口的 expected 参数,写法同 mihomo 的
# expected-status)。上游只要有应答就算通,站点回 403 / 404 的节点照样被当成好的,自动择优、故障转移不换;不写还是老样子
apply_patch "$hotfix_dir/expected-status.patch"
# HEAD 405/501 falls back once to GET with the same timeout and status policy.
apply_patch "$hotfix_dir/http-method-fallback.patch"
# tcp20(iOS 网络扩展只有 50 MB):组测速改成每组 10 个工作协程轮流取成员(上游每个成员先起一个协程排队,十几个组一轮几百个,
# 光栈就 5 MB;并发还是 10、瓶颈还是 tcp14 的全局 4 个额度,一轮耗时不变);带 with_low_memory 的构建(只有 iOS 的 libbox)
# 不监视编译好的 .srs 规则集(每个占一个 kevent 线程;iOS 隧道在下载的规则集变了时自己重启内核),.json 照旧监视
apply_patch "$hotfix_dir/low-memory.patch"
apply_patch "$hotfix_dir/anytls-low-memory.patch"
apply_patch "$hotfix_dir/source-watch-memory.patch"
cp "$hotfix_dir/rule_set_source_watch.go" route/rule/openbox_source_watch.go
apply_patch "$hotfix_dir/mapped-rule-sets.patch"
cp "$hotfix_dir/rule_set_mapped.go" route/rule/openbox_mapped.go
# tcp21:复查认的「比这次失败更新的结果」按整毫秒比较。面板 / App 故障转移复查带的 since 是毫秒(Clash API 回的时间只到毫秒),
# 失败本身的完成时间比它精细;tcp14~tcp20 按纳秒比,失败本身就算「更新」,复查直接拿回那次失败、不重测:没被 urltest 组用着的
# 节点根本没复测,恢复了也照样换页签、甚至切到拒绝兜底
apply_patch "$hotfix_dir/probe-since-millisecond.patch"
# Keep URLTest selection, ten-second confirmation and recovery history scoped to
# the existing (node, URL, expected-status) cache. No extra probe or persistent state.
apply_patch "$hotfix_dir/probe-result-isolation.patch"
apply_patch "$hotfix_dir/probe-cache-bound.patch"
cp "$hotfix_dir/probe_cache_test.go" common/urltest/openbox_probe_cache_test.go
cp "$hotfix_dir/urltest_scoped_history.go" common/urltest/openbox_scoped_history.go
apply_patch "$hotfix_dir/memory-rss.patch"
cp "$hotfix_dir/memory_rss.go" experimental/clashapi/openbox_memory_rss.go
cp "$hotfix_dir/memory_rss_test.go" experimental/clashapi/openbox_memory_rss_test.go

# 依赖库 github.com/sagernet/sing 也要打一个补丁(CachedPacketConn 的缓存包竞态,GitHub #203
# 用户一天崩 7 次)。上游 main 分支至今没修,所以把模块源码复制出来打上补丁,再用 replace 指过去。
# 模块缓存是只读的,复制完要加写权限。
# 放在源码树里、用相对路径 replace:构建信息里记的是固定的 ./third_party/sing-patched。以前放在每次不同的临时目录,
# 路径进了二进制的构建信息,同样的输入编两次结果也不一样;源码包也因此自带完整的依赖补丁
"$hotfix_go" mod download github.com/sagernet/sing
hotfix_sing_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/sagernet/sing)
hotfix_sing_dir="$hotfix_src/third_party/sing-patched"
rm -rf "$hotfix_sing_dir"
mkdir -p "$hotfix_src/third_party"
cp -R "$hotfix_sing_src" "$hotfix_sing_dir"
chmod -R u+w "$hotfix_sing_dir"
# sing-cached-packet-race.patch & sing-cached-stream-race.patch absorbed by upstream sing 0.9.7; keep regression tests cached_packet_race_test.go & cached_stream_race_test.go.
cp "$hotfix_dir/cached_stream_race_test.go" "$hotfix_sing_dir/common/bufio/openbox_cached_stream_test.go"
# tcp22(GitHub #532):SOCKS5 服务端回的 UDP 中继地址是 0.0.0.0、或公网服务器回了内网地址(云主机 1:1 NAT)时,改用服务器地址发 UDP;
# 本机地址不换(Xray 的 ip 填 127.0.0.1 时中继端口只开在本机地址上,换了也进不去)
apply_patch "$hotfix_dir/sing-socks-udp-relay.patch" "$hotfix_sing_dir"
apply_patch "$hotfix_dir/sing-domain-mapped.patch" "$hotfix_sing_dir"
apply_patch "$hotfix_dir/sing-udp-batch-memory.patch" "$hotfix_sing_dir"
# tcp28: keep unused TCP readv slots while the socket stays readable; release
# them before netpoll waits and on errors, without changing batching or GC.
apply_patch "$hotfix_dir/tcp-idle-memory.patch" "$hotfix_sing_dir"
cp "$hotfix_dir/tcp_idle_memory_test.go" "$hotfix_sing_dir/common/bufio/openbox_tcp_idle_memory_test.go"
cp "$hotfix_dir/domain_mapped.go" "$hotfix_sing_dir/common/domain/openbox_mapped.go"
cp "$hotfix_dir/domain_mapped_other.go" "$hotfix_sing_dir/common/domain/openbox_mapped_other.go"
cp "$hotfix_dir/domain_mapped_test.go" "$hotfix_sing_dir/common/domain/openbox_mapped_test.go"
cp "$hotfix_dir/socks_udp_relay_test.go" "$hotfix_sing_dir/protocol/socks/openbox_relay_test.go"
"$hotfix_go" mod edit -replace "github.com/sagernet/sing=./third_party/sing-patched"

# AnyTLS pools used to retain each closed client for a full cleanup interval.
# Keep the dependency's behavior and interval, but wake immediately on close.
"$hotfix_go" mod download github.com/anytls/sing-anytls
hotfix_anytls_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/anytls/sing-anytls)
hotfix_anytls_dir="$hotfix_src/third_party/anytls-patched"
cp -R "$hotfix_anytls_src" "$hotfix_anytls_dir"
chmod -R u+w "$hotfix_anytls_dir"
apply_patch "$hotfix_dir/anytls-close.patch" "$hotfix_anytls_dir"
apply_patch "$hotfix_dir/anytls-idle-memory.patch" "$hotfix_anytls_dir"
apply_patch "$hotfix_dir/anytls-skiplist-memory.patch" "$hotfix_anytls_dir"
apply_patch "$hotfix_dir/anytls-wan-exits.patch" "$hotfix_anytls_dir"
cp "$hotfix_dir/anytls_close_test.go" "$hotfix_anytls_dir/session/openbox_close_test.go"
cp "$hotfix_dir/anytls_skiplist_test.go" "$hotfix_anytls_dir/skiplist/openbox_memory_test.go"
cp "$hotfix_dir/anytls_lazy_test.go" "$hotfix_src/protocol/anytls/openbox_lazy_test.go"
"$hotfix_go" mod edit -replace "github.com/anytls/sing-anytls=./third_party/anytls-patched"

# tcp27: WireGuard keeps its network batch/GRO sizes, but waits for a readable
# socket before retaining batch buffers. TUN and single-packet egress readers
# use their own batch size instead of the network maximum.
"$hotfix_go" mod download github.com/sagernet/wireguard-go
hotfix_wireguard_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/sagernet/wireguard-go)
hotfix_wireguard_dir="$hotfix_src/third_party/wireguard-patched"
cp -R "$hotfix_wireguard_src" "$hotfix_wireguard_dir"
chmod -R u+w "$hotfix_wireguard_dir"
apply_patch "$hotfix_dir/wireguard-idle-memory.patch" "$hotfix_wireguard_dir"
apply_patch "$hotfix_dir/wireguard-wan-exits.patch" "$hotfix_wireguard_dir"
cp "$hotfix_dir/wireguard_idle_memory_test.go" "$hotfix_wireguard_dir/device/openbox_idle_memory_test.go"
cp "$hotfix_dir/wireguard_receive_wait_test.go" "$hotfix_wireguard_dir/conn/openbox_receive_wait_test.go"
"$hotfix_go" mod edit -replace "github.com/sagernet/wireguard-go=./third_party/wireguard-patched"

# tcp15:github.com/sagernet/sing-tun 同样复制出来打补丁(sing-tun-pass-mark.patch)。不进内核的流量以前在 nft 里被
# 整个标记换成 0x2024(包和连接都换),0x2024 又是路由标记(ip rule fwmark 0x2024 lookup main):这些流量被逼着走主路由表,
# mwan3 记在连接标记 0x3F00 里的线路也被冲掉。现在只按位或上一个放行位(OpenBoxPassMark),别的位原样留着,交给路由器
"$hotfix_go" mod download github.com/sagernet/sing-tun
hotfix_singtun_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/sagernet/sing-tun)
hotfix_singtun_dir="$hotfix_src/third_party/sing-tun-patched"
rm -rf "$hotfix_singtun_dir"
cp -R "$hotfix_singtun_src" "$hotfix_singtun_dir"
chmod -R u+w "$hotfix_singtun_dir"
apply_patch "$hotfix_dir/sing-tun-pass-mark.patch" "$hotfix_singtun_dir"
apply_patch "$hotfix_dir/sing-tun-batch-memory.patch" "$hotfix_singtun_dir"
# tcp16(GitHub #426):auto_redirect 不再整个 fw4 reload(放行 tun 的规则直接插进 fw4 的链,片段照写),tun 句柄加 O_CLOEXEC
apply_patch "$hotfix_dir/sing-tun-openwrt-fw4.patch" "$hotfix_singtun_dir"
cp "$hotfix_dir/sing_tun_openwrt_fw4_test.go" "$hotfix_singtun_dir/openbox_openwrt_fw4_test.go"
# tcp29:gVisor 栈关闭时把网卡也移除。Stack.Close 不 RemoveNIC,Darwin 网卡的 fifo 排队派发协程停不下来,同一进程里每重载一次内核
# 就留下整个旧协议栈(iPhone 切 Wi-Fi / 蜂窝三次漏 1、2、3 个,用户 2026-10-22 定随这次发版进所有平台);各平台链路端点的 Close 都是空的,
# 移除网卡不会关掉 tun 描述符
apply_patch "$hotfix_dir/sing-tun-gvisor-remove-nic.patch" "$hotfix_singtun_dir"
# #711: test nft's queue expression separately from the NFQUEUE listener.
apply_patch "$hotfix_dir/sing-tun-nft-queue-probe.patch" "$hotfix_singtun_dir"
cp "$hotfix_dir/sing_tun_nfqueue_probe_linux.go" "$hotfix_singtun_dir/openbox_nfqueue_probe_linux.go"
cp "$hotfix_dir/sing_tun_nfqueue_probe_test.go" "$hotfix_singtun_dir/openbox_nfqueue_probe_test.go"
# #549: preserve effective, scoped Windows NRPT DNS without disabling strict
# DNS protection. Permits share the TUN's dynamic WFP session and lifecycle.
apply_patch "$hotfix_dir/sing-tun-windows-nrpt.patch" "$hotfix_singtun_dir"
cp "$hotfix_dir/sing_tun_nrpt.go" "$hotfix_singtun_dir/openbox_nrpt.go"
cp "$hotfix_dir/sing_tun_nrpt_windows.go" "$hotfix_singtun_dir/openbox_nrpt_windows.go"
cp "$hotfix_dir/sing_tun_nrpt_test.go" "$hotfix_singtun_dir/openbox_nrpt_test.go"
cp "$hotfix_dir/sing_tun_nrpt_windows_test.go" "$hotfix_singtun_dir/openbox_nrpt_windows_test.go"
apply_patch "$hotfix_dir/sing-tun-monitor-recovery.patch" "$hotfix_singtun_dir"
cp "$hotfix_dir/sing_tun_docker_monitor_test.go" "$hotfix_singtun_dir/openbox_docker_monitor_test.go"
"$hotfix_go" mod edit -replace "github.com/sagernet/sing-tun=./third_party/sing-tun-patched"

# tcp17:github.com/sagernet/nftables 也复制出来打补丁(sagernet-nftables-reply-buffer.patch)。auto_redirect 把 nft 规则整批提交,
# 内核把每条的确认先塞进接收缓冲区,批大了塞不下就丢、读的时候 ENOBUFS(recvmsg: no buffer space available),内核起不来、
# 面板降级纯 tun(iStoreOS 用户 2026-10-05)。照 nft 命令行在发之前按条数放大接收缓冲区
"$hotfix_go" mod download github.com/sagernet/nftables
hotfix_nft_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/sagernet/nftables)
hotfix_nft_dir="$hotfix_src/third_party/nftables-patched"
rm -rf "$hotfix_nft_dir"
cp -R "$hotfix_nft_src" "$hotfix_nft_dir"
chmod -R u+w "$hotfix_nft_dir"
apply_patch "$hotfix_dir/sagernet-nftables-reply-buffer.patch" "$hotfix_nft_dir"
cp "$hotfix_dir/nftables_reply_buffer_test.go" "$hotfix_nft_dir/openbox_reply_buffer_test.go"
cp "$hotfix_dir/openbox_direct_answer_lookup_linux.go" "$hotfix_nft_dir/openbox_direct_answer_lookup_linux.go"
cp "$hotfix_dir/openbox_direct_answer_lookup_linux_test.go" "$hotfix_nft_dir/openbox_direct_answer_lookup_linux_test.go"
apply_patch "$hotfix_dir/nftables-monitor-recovery.patch" "$hotfix_nft_dir"
cp "$hotfix_dir/nftables_monitor_test.go" "$hotfix_nft_dir/openbox_monitor_test.go"
# openbox-70: guard nftables/userdata.Get and GetUint32 against non-TLV or truncated Rule.UserData
# so auto_redirect fw4 / Docker rule scans never panic with slice bounds out of range.
apply_patch "$hotfix_dir/sagernet-nftables-userdata-bounds.patch" "$hotfix_nft_dir"
cp "$hotfix_dir/nftables_userdata_test.go" "$hotfix_nft_dir/userdata/openbox_userdata_test.go"
"$hotfix_go" mod edit -replace "github.com/sagernet/nftables=./third_party/nftables-patched"
cp "$hotfix_dir/tcp_short_connection_test.go" dns/transport/openbox_tcp_test.go
cp "$hotfix_dir/http_latency_test.go" common/urltest/openbox_http_test.go
cp "$hotfix_dir/probe_coordinator_test.go" common/urltest/openbox_probe_test.go
cp "$hotfix_dir/udp_route_reject_test.go" openbox_udp_route_test.go
cp "$hotfix_dir/cached_packet_race_test.go" openbox_cached_packet_test.go
cp "$hotfix_dir/openbox_direct_answer_test.go" common/openbox/openbox_test.go
cp "$hotfix_dir/hot_outbound_test.go" openbox_hot_outbound_test.go
cp "$hotfix_dir/urltest_confirm_test.go" common/urltest/openbox_confirm_test.go
cp "$hotfix_dir/urltest_isolation_test.go" common/urltest/openbox_isolation_test.go
cp "$hotfix_dir/urltest_pacer_test.go" common/urltest/openbox_pacer_test.go
cp "$hotfix_dir/reality_mlkem_test.go" common/tls/openbox_reality_test.go
cp "$hotfix_dir/urltest_expected_test.go" common/urltest/openbox_expected_test.go
cp "$hotfix_dir/urltest_workers_test.go" protocol/group/openbox_workers_test.go
cp "$hotfix_dir/urltest_leaf_test.go" protocol/group/openbox_leaf_test.go
cp "$hotfix_dir/rule_set_watch_test.go" route/rule/openbox_watch_test.go

# 补丁回归测试:每个目标出产物前都先跑一遍(路由器、客户端同一组)
# openbox-33:规则在线换代；不触碰监听器、TUN、DNS transport 或现有连接。
apply_patch "$hotfix_dir/runtime-rules.patch"
cp "$hotfix_dir/openbox_route_rules.go" route/openbox_rules.go
cp "$hotfix_dir/openbox_dns_rules.go" dns/openbox_rules.go
cp "$hotfix_dir/openbox_runtime_hook.go" experimental/clashapi/openbox_runtime.go
cp "$hotfix_dir/hot_runtime_test.go" openbox_hot_runtime_test.go
cp "$hotfix_dir/hot_dns_rules_test.go" dns/openbox_runtime_test.go

# openbox-34: scoped probe snapshots and confirmations, fair queues, TCP dial fallback.
apply_patch "$hotfix_dir/probe-recovery-fallback.patch"
cp "$hotfix_dir/probe_snapshot.go" common/urltest/openbox_probe_snapshot.go
cp "$hotfix_dir/openbox_probe_hook.go" experimental/clashapi/openbox_probe_snapshot.go
cp "$hotfix_dir/urltest_dial_fallback.go" protocol/group/openbox_dial_fallback.go
cp "$hotfix_dir/route_dial_fallback.go" route/openbox_dial_fallback.go
cp "$hotfix_dir/route_dial_fallback_test.go" route/openbox_dial_fallback_test.go
cp "$hotfix_dir/probe_snapshot_test.go" common/urltest/openbox_probe_snapshot_test.go
cp "$hotfix_dir/urltest_recovery_test.go" protocol/group/openbox_recovery_test.go

# Remove invalidated native probes from the shared queue on hot replacement/close.
apply_patch "$hotfix_dir/probe-lifecycle.patch"
cp "$hotfix_dir/probe_lifecycle_test.go" common/urltest/openbox_probe_lifecycle_test.go
cp "$hotfix_dir/urltest_group_lifecycle_test.go" protocol/group/openbox_group_lifecycle_test.go

# Desktop helper: keep the active network's complete resolver snapshot instead
# of dropping its configured fallbacks or rereading the TUN's own DNS.
apply_patch "$hotfix_dir/local-dns-servers.patch"
cp "$hotfix_dir/local_dns_servers_test.go" dns/transport/local/openbox_servers_test.go

# Incomplete positive address replies must not replace a usable CNAME chain;
# a real zero TTL must also remain non-cacheable.
apply_patch "$hotfix_dir/dns-incomplete-cache.patch"
cp "$hotfix_dir/dns_incomplete_cache_test.go" dns/openbox_incomplete_cache_test.go

# Keep answered FakeIP allocations durable across crashes and preserve the
# unchanged address family when only the other pool is changed or disabled.
apply_patch "$hotfix_dir/fakeip-persistence.patch"
cp "$hotfix_dir/fakeip_persistence_test.go" experimental/cachefile/openbox_fakeip_persistence_test.go
cp "$hotfix_dir/fakeip_store_commit_test.go" dns/transport/fakeip/openbox_store_commit_test.go

# openbox-36: native per-connection least-active balancing, with rotating ties.
apply_patch "$hotfix_dir/load-balance.patch"
cp "$hotfix_dir/load_balance.go" protocol/group/openbox_load_balance.go
cp "$hotfix_dir/load_balance_options.go" option/openbox_load_balance.go
cp "$hotfix_dir/load_balance_test.go" protocol/group/openbox_load_balance_test.go
cp "$hotfix_dir/load_balance_target.go" protocol/group/openbox_load_balance_target.go
cp "$hotfix_dir/load_balance_target_test.go" protocol/group/openbox_load_balance_target_test.go
cp "$hotfix_dir/load_balance_copy_hook.go" route/openbox_load_balance_copy.go
cp "$hotfix_dir/load_balance_copy_hook_test.go" route/openbox_load_balance_copy_test.go
cp "$hotfix_dir/probe_transient.go" common/urltest/openbox_probe_transient.go
cp "$hotfix_dir/probe_transient_test.go" common/urltest/openbox_probe_transient_test.go
apply_patch "$hotfix_dir/load-balance-copy-hook.patch"

# openbox-40: share the five-second background probe deadline; keep manual
# overrides and business-connection dial budgets independent.
cp "$hotfix_dir/probe_defaults.go" common/urltest/openbox_probe_defaults.go
apply_patch "$hotfix_dir/urltest-background-timeout.patch"
cp "$hotfix_dir/urltest_timeout_test.go" protocol/group/openbox_timeout_test.go

# Router-only optional bandwidth selection. Clients strip the option at build and launch.
apply_patch "$hotfix_dir/bandwidth.patch"
apply_patch "$hotfix_dir/probe-quality.patch"
cp "$hotfix_dir/probe_quality.go" common/urltest/openbox_probe_quality.go
cp "$hotfix_dir/bandwidth_history.go" common/urltest/openbox_bandwidth.go
cp "$hotfix_dir/bandwidth_group.go" protocol/group/openbox_bandwidth.go
cp "$hotfix_dir/business_preference.go" protocol/group/openbox_business_preference.go
cp "$hotfix_dir/business_preference_status.go" protocol/group/openbox_business_preference_status.go
cp "$hotfix_dir/bandwidth_route.go" route/openbox_bandwidth.go
cp "$hotfix_dir/bandwidth_api.go" experimental/clashapi/openbox_bandwidth.go
cp "$hotfix_dir/bandwidth_history_test.go" common/urltest/openbox_bandwidth_test.go
cp "$hotfix_dir/bandwidth_group_test.go" protocol/group/openbox_bandwidth_test.go
cp "$hotfix_dir/bandwidth_api_test.go" experimental/clashapi/openbox_bandwidth_test.go

# Keep each routed log's actual outbound chain alongside its original message.
apply_patch "$hotfix_dir/log-route-chain.patch"
cp "$hotfix_dir/log_route_chain.go" log/openbox_route_chain.go
cp "$hotfix_dir/adapter_log_route_chain.go" adapter/openbox_log_route_chain.go
cp "$hotfix_dir/log_route_chain_test.go" openbox_log_route_chain_test.go

apply_patch "$hotfix_dir/connection-fakeip.patch"
apply_patch "$hotfix_dir/proxy-path.patch"
cp "$hotfix_dir/adapter_proxy_path.go" adapter/openbox_proxy_path.go
cp "$hotfix_dir/log_proxy_path.go" log/openbox_proxy_path.go
cp "$hotfix_dir/connection_fakeip_test.go" experimental/clashapi/openbox_connection_fakeip_test.go
# #904: classify HTTP/2 and QUIC NO_ERROR (error code 0) stream cancellations as normal close logs.
apply_patch "$hotfix_dir/quiet-normal-stream-close.patch"
cp "$hotfix_dir/quiet_normal_stream_close_test.go" route/openbox_normal_stream_close_test.go
# Harden confirmation cancellation handling and post-confirmation reselection fallback.
apply_patch "$hotfix_dir/urltest-selection-hardening.patch"
# Align proxy URLTest timing with Open-Box mihomo: exclude proxy dial and
# SOCKS/HTTP/detour chain handshake setup while keeping dial time for direct.
apply_patch "$hotfix_dir/urltest-proxy-dial-latency.patch"
cp "$hotfix_dir/urltest_proxy_dial_test.go" common/urltest/openbox_proxy_dial_test.go
# Auto-fallback from broken/blocked ECH to plain TLS without user intervention, and default unpinned SIP003 v2ray-plugin TLS to insecure.
apply_patch "$hotfix_dir/ech-fallback.patch"
cp "$hotfix_dir/ech_fallback_test.go" common/tls/openbox_ech_fallback_test.go
cp "$hotfix_dir/sip003_v2ray_tls_test.go" transport/sip003/openbox_v2ray_tls_test.go
# Align Clash API 60s probe timeout, start-anchored fixed-interval cadence, router keepAlive, business winner 10s confirmation, and per-leaf TCP interrupt isolation.
apply_patch "$hotfix_dir/probe-scoring-alignment.patch"
# Anti-starvation probe scheduling (execution-start reuse anchor, per-group fair queue with active urgency, and dynamic starvation-resistant freshWindow).
cp "$hotfix_dir/probe_schedule.go" common/urltest/openbox_probe_schedule.go
apply_patch "$hotfix_dir/probe-anti-starvation.patch"
# Carry actual execution start through shared probes and TCP recovery checks.
apply_patch "$hotfix_dir/probe-start-barrier.patch"
# openbox-69: router multi-WAN exit runtime primitives (common/openbox atomic exit map + Linux SO_MARK, Clash API /openbox/wan-exits & /openbox/wan-probe, stateless pacer hook, targeted transport/WireGuard eviction).
cp "$hotfix_dir/openbox_pkg_wan_exits.go" common/openbox/wan_exits.go
cp "$hotfix_dir/openbox_pkg_wan_exits_linux.go" common/openbox/wan_exits_linux.go
cp "$hotfix_dir/openbox_pkg_wan_exits_stub.go" common/openbox/wan_exits_stub.go
cp "$hotfix_dir/openbox_wan_exits_hook.go" experimental/clashapi/openbox_wan_exits.go
apply_patch "$hotfix_dir/wan-exits.patch"
# Apply these after the probe and WAN patches which also edit the upstream files.
apply_patch "$hotfix_dir/urltest-stability.patch"
apply_patch "$hotfix_dir/urltest-fault-isolation.patch"
apply_patch "$hotfix_dir/urltest-cadence.patch"
cp "$hotfix_dir/urltest_cadence_test.go" protocol/group/openbox_cadence_test.go
apply_patch "$hotfix_dir/route-connections-performance.patch"
apply_patch "$hotfix_dir/controller-stream.patch"
cp "$hotfix_dir/controller_stream.go" experimental/clashapi/openbox_controller_stream.go
cp "$hotfix_dir/controller_stream_test.go" experimental/clashapi/openbox_controller_stream_test.go
cp "$hotfix_dir/route_rules_snapshot_test.go" route/openbox_rules_snapshot_test.go
cp "$hotfix_dir/bandwidth_pick_test.go" protocol/group/openbox_bandwidth_pick_test.go

hotfix_run_patch_tests() {
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 45s ./protocol/group ./route -run '^TestOpenBoxLoadBalance' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s ./experimental/cachefile ./dns/transport/fakeip -run '^TestOpenBoxFakeIP' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s ./dns -run '^TestOpenBox(CNAME|OptimisticRefresh|DNSZeroTTL|DNSCapsExcessiveTTL|Issue1142|Malformed|ValidEDNS0)' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s ./dns/transport/local -run '^TestOpenBoxExplicitLocalDNS' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s ./adapter -run '^TestOpenBoxScope' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s ./adapter/endpoint -run '^TestOpenBoxEndpoint' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/sing/common/bufio -run '^TestOpenBoxCachedStream' -v
  CGO_ENABLED=0 GOMAXPROCS=2 "$hotfix_go" test -p 2 -count=1 -timeout 30s -ldflags='-checklinkname=0' -tags "$SINGBOX_BUILD_TAGS" \
    . ./dns ./dns/transport ./common/dialer ./common/urltest ./common/openbox ./common/tls ./transport/sip003 ./protocol/group ./route ./common/trafficcontrol ./route/rule ./experimental/clashapi \
    -run '^TestOpenBox(TCPDNS|HTTP|Probe|Bandwidth|BusinessPreference|UDPRoute|CachedPacket|DirectAnswer|RouteSet|HotOutbound|HotRuntime|Confirm|Reality|CertificatePin|ECHFallback|SIP003|Expected|Dial|URLTestCadence|URLTestWorkers|URLTestProbeTimeout|URLTestClosed|URLTestConfirmLeaf|URLTestProxyDial|RuleSetWatch|ResidentMemory|LogRouteChain|ControllerStream|ConnectionFakeIP|NormalStreamCloseLogClassification|WanExit|WanExits|WanProbe)' -v
  # tcp22:SOCKS5 UDP 中继地址(sing 依赖里的补丁,纯 Go,哪个系统都能跑)
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/sing/protocol/socks -run '^TestOpenBoxSocksRelay' -v
  # tcp28: real TCP ownership, idle release, close/EOF/read errors, and the
  # existing vectorised copy regression in both ordinary and low-memory builds.
  for hotfix_tcp_tags in "$SINGBOX_BUILD_TAGS" "$SINGBOX_BUILD_TAGS,with_low_memory"; do
    CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s -tags "$hotfix_tcp_tags" \
      github.com/sagernet/sing/common/bufio -run '^TestOpenBoxTCP|^TestCopyVectorisedWaitTCP$' -v
  done
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s -tags "$SINGBOX_BUILD_TAGS,with_low_memory" github.com/sagernet/sing/common/domain -run '^TestOpenBoxMapped' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/anytls/sing-anytls/session -run '^TestOpenBoxAnyTLS' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s -tags with_low_memory github.com/anytls/sing-anytls/session -run '^TestOpenBoxAnyTLS' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s -tags "$SINGBOX_BUILD_TAGS,with_low_memory" github.com/anytls/sing-anytls/skiplist -run '^TestOpenBoxAnyTLS' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s -tags "$SINGBOX_BUILD_TAGS" ./protocol/anytls -run '^TestOpenBoxAnyTLS' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 60s github.com/sagernet/wireguard-go/device github.com/sagernet/wireguard-go/conn -run '^TestOpenBoxWireGuard' -v
  # tcp20 的 .srs 不监视只在 with_low_memory 构建里生效:带上这个标签再跑一遍(路由器的标签里没有它)
  CGO_ENABLED=0 GOMAXPROCS=2 "$hotfix_go" test -p 2 -count=1 -timeout 30s -tags "$SINGBOX_BUILD_TAGS,with_low_memory" \
    ./route/rule ./protocol/anytls -run '^TestOpenBox(RuleSetWatch|AnyTLS)' -v
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/sing-tun -run '^TestOpenBoxNRPT' -v
  # Compile the Windows WFP path on every build host. Its elevated integration
  # test is opt-in and runs separately on the Windows test machine.
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/sing-tun
  CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/nftables/userdata -run '^TestOpenBoxUserData' -v
  # 放行位、接收缓冲区的测试只在 Linux 下编译(nft 表达式、netlink):构建机是 Linux 就直接跑,否则至少把 Linux 的测试程序编一遍
  if [ "$(uname -s)" = Linux ]; then
    CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/sing-tun -run '^TestOpenBox(Pass|NFTQueue|DockerMonitor|OpenWRTFW4)' -v
    CGO_ENABLED=0 "$hotfix_go" test -count=1 -timeout 30s github.com/sagernet/nftables -run '^TestOpenBox(ReplyBuffer|Monitor|DirectAnswerLookup)' -v
  else
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/sing-tun
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/nftables
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/nftables/userdata
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/wireguard-go/conn
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null github.com/sagernet/sing/common/bufio
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null -tags "$SINGBOX_BUILD_TAGS" ./common/openbox
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null -tags "$SINGBOX_BUILD_TAGS" ./common/dialer
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$hotfix_go" test -c -o /dev/null -tags "$SINGBOX_BUILD_TAGS" ./experimental/clashapi
  fi
}

# 所有目标共用的链接参数(和上游 build_shared.LinkerFlags 一致)
hotfix_ldflags="-X github.com/sagernet/sing-box/constant.Version=$SINGBOX_VERSION -X runtime.godebugDefault=multipathtcp=0,tlssha1=1 -checklinkname=0 -s -w -buildid="
