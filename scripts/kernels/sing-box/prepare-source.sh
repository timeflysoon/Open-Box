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
cp "$hotfix_dir/anytls_close_test.go" "$hotfix_anytls_dir/session/openbox_close_test.go"
cp "$hotfix_dir/anytls_skiplist_test.go" "$hotfix_anytls_dir/skiplist/openbox_memory_test.go"

# tcp27: WireGuard keeps its network batch/GRO sizes, but waits for a readable
# socket before retaining batch buffers. TUN and single-packet egress readers
# use their own batch size instead of the network maximum.
"$hotfix_go" mod download github.com/sagernet/wireguard-go
hotfix_wireguard_src=$("$hotfix_go" list -m -f '{{.Dir}}' github.com/sagernet/wireguard-go)
hotfix_wireguard_dir="$hotfix_src/third_party/wireguard-patched"
cp -R "$hotfix_wireguard_src" "$hotfix_wireguard_dir"
chmod -R u+w "$hotfix_wireguard_dir"
apply_patch "$hotfix_dir/wireguard-idle-memory.patch" "$hotfix_wireguard_dir"
cp "$hotfix_dir/wireguard_idle_memory_test.go" "$hotfix_wireguard_dir/device/openbox_idle_memory_test.go"
cp "$hotfix_dir/wireguard_receive_wait_test.go" "$hotfix_wireguard_dir/conn/openbox_receive_wait_test.go"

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

# One merged Open-Box patch against the official release. It includes all main-tree
# changes and regression tests; dependency patches were applied above.
apply_patch "$hotfix_dir/openbox-main.patch"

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
    -run '^TestOpenBox(TCPDNS|HTTP|Probe|Bandwidth|UDPRoute|CachedPacket|DirectAnswer|RouteSet|HotOutbound|HotRuntime|Confirm|Reality|CertificatePin|ECHFallback|SIP003|Expected|Dial|URLTestCadence|URLTestWorkers|URLTestProbeTimeout|URLTestClosed|URLTestConfirmLeaf|URLTestProxyDial|RuleSetWatch|ResidentMemory|LogRouteChain|ControllerStream|ConnectionFakeIP|NormalStreamCloseLogClassification)' -v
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
