# Shared by the kernel builder and Open-Box packaging. Keep inputs pinned.
SINGBOX_VERSION="1.14.4-openbox-70"
SINGBOX_UPSTREAM_VERSION="1.14.4"
SINGBOX_SOURCE_SHA256="0958ccd23b1ea9a141d715d15478b1e040fd04bcca19d8ff5529636b1b753e18"
# 官方上游归档只从自有固定 Release 镜像读取，不直接访问 codeload/archive 临时地址。
SINGBOX_UPSTREAM_ASSET="sing-box-v${SINGBOX_UPSTREAM_VERSION}-upstream.tar.gz"
SINGBOX_UPSTREAM_SOURCE_URL="${OPENBOX_SINGBOX_SOURCE_URL:-https://github.com/timeflysoon/Open-Box/releases/download/mihomo_sing-box/${SINGBOX_UPSTREAM_ASSET}}"
# 编内核用的 Go(prepare-source.sh 用 GOTOOLCHAIN 钉死,对不上直接停)。以前这里写 1.26.8 却没有任何脚本用它,
# 实际一直是上游 go.mod 自动选的 go1.25.5(tcp11 的 BUILD-INFO 为证);现在改成真实值并强制,路由器和客户端一致
SINGBOX_GO_VERSION="1.25.5"
# 只编 Open-Box 会生成的功能:tun(gvisor)、QUIC 系协议与 DoQ / H3、WireGuard 端点、uTLS、Clash API、DHCP DNS。
# 上游默认标签里的 acme / tailscale / ccm / ocm / cloudflared / naive / usbip / openvpn / openconnect 面板从不生成,
# 去掉后二进制 87.6 MB -> 43.3 MB,路由器上内核常驻内存实测少约 20 MB。没有 naive 就不需要 CGO 和 musl 工具链,
# 纯 Go 静态编译。要加回某个功能,在这里加标签并改版本号。
SINGBOX_BUILD_TAGS="with_gvisor,with_quic,with_dhcp,with_wireguard,with_utls,with_clash_api,badlinkname,tfogo_checklinkname0"
