# Shared by the kernel builder and Open-Box packaging. Keep inputs pinned.
SINGBOX_VERSION="1.14.11-openbox-78"
SINGBOX_UPSTREAM_VERSION="1.14.11"
SINGBOX_SOURCE_SHA256="908c737fe93e1c30c68ab3603cb0967db2b29f87027c072ca5fc26ca607336be"
SINGBOX_UPSTREAM_ASSET="sing-box-v${SINGBOX_UPSTREAM_VERSION}-upstream.tar.gz"
SINGBOX_UPSTREAM_SOURCE_URL="${OPENBOX_SINGBOX_SOURCE_URL:-https://github.com/timeflysoon/Open-Box/releases/download/mihomo_sing-box/${SINGBOX_UPSTREAM_ASSET}}"
# 编内核用的 Go(prepare-source.sh 用 GOTOOLCHAIN 钉死,对不上直接停)。上游 1.14.11 go.mod 要求 Go 1.26+,
# 与内置 mihomo v1.19.36 一致统一钉在 go1.26.11,路由器和客户端一致
SINGBOX_GO_VERSION="1.26.11"
# 只编 Open-Box 会生成的功能:tun(gvisor)、QUIC 系协议与 DoQ / H3、WireGuard 端点、uTLS、Clash API、DHCP DNS。
# 上游默认标签里的 acme / tailscale / ccm / ocm / cloudflared / naive / usbip / openvpn / openconnect 面板从不生成,
# 去掉后二进制 87.6 MB -> 43.3 MB,路由器上内核常驻内存实测少约 20 MB。没有 naive 就不需要 CGO 和 musl 工具链,
# 纯 Go 静态编译。要加回某个功能,在这里加标签并改版本号。
SINGBOX_BUILD_TAGS="with_gvisor,with_quic,with_dhcp,with_wireguard,with_utls,with_clash_api,badlinkname,tfogo_checklinkname0"
