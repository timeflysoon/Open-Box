#!/bin/sh
# Fake-proc behaviour test for Debian openbox-ctl forward/send_redirects helpers (v0.1.520).
# Run directly: sh backend/scripts/dns-verify/forward-redirect-test.sh
set -u
ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/../../.." && pwd)"
SRC="$ROOT/debian/bin/openbox-ctl"
T="/tmp/ob520-forward.$$"
trap 'rm -rf "$T"' EXIT INT TERM
mkdir -p "$T/bin" "$T/data"
cat > "$T/bin/sysctl" <<'STUB'
#!/bin/sh
printf '%s\n' "$*" >> "$SYSCALL_LOG"
exit 0
STUB
chmod +x "$T/bin/sysctl"
PATH="$T/bin:$PATH"
SYSCALL_LOG="$T/sysctl.log"
: > "$SYSCALL_LOG"
export PATH SYSCALL_LOG
awk '/^case "\$1" in/{exit} {print}' "$SRC" | sed 's|^\.[[:space:]]*"$OPENBOX_ROOT/openwrt/bin/openbox-kernel"$|:|' > "$T/lib.sh"
. "$T/lib.sh"

DATA="$T/data"
FORWARD_STATE="$DATA/ip-forward.prev"
CONF="$T/config.json"
OPENBOX_KERNEL=sing-box
P4="$T/p4"
P6="$T/p6"
PC="$T/pc"
OPENBOX_PROC_SYS_NET_IPV4="$P4"
OPENBOX_PROC_SYS_NET_IPV6="$P6"
OPENBOX_PROC_SYS_NET_IPV4_CONF="$PC"
export DATA FORWARD_STATE CONF OPENBOX_KERNEL OPENBOX_PROC_SYS_NET_IPV4 OPENBOX_PROC_SYS_NET_IPV6 OPENBOX_PROC_SYS_NET_IPV4_CONF

PASS=0
FAIL=0
ck() {
	_d="$1"; _w="$2"; _g="$3"
	if [ "$_w" = "$_g" ]; then
		PASS=$((PASS + 1))
	else
		FAIL=$((FAIL + 1))
		printf 'FAIL %s want=[%s] got=[%s]\n' "$_d" "$_w" "$_g"
	fi
}
put() {
	mkdir -p "$(dirname "$1")"
	printf '%s\n' "$2" > "$1"
}
reset() {
	rm -rf "$P4" "$P6" "$PC" "$DATA" "$T/config.json" "$T/outside-state"
	mkdir -p "$P4" "$P6/conf/all" "$PC" "$DATA"
	: > "$SYSCALL_LOG"
	printf '{}\n' > "$CONF"
	OPENBOX_KERNEL=sing-box
}

# A: ipv4 0->1, non-lo/non-tun send_redirects 1->0, skipped scopes, idempotence, restore.
reset
put "$P4/ip_forward" 0
put "$P6/conf/all/forwarding" 0
put "$PC/eth0/send_redirects" 1
put "$PC/br-lan/send_redirects" 1
put "$PC/docker0/send_redirects" 0
put "$PC/eth0.100/send_redirects" 1
put "$PC/lo/send_redirects" 1
put "$PC/openbox-tun/send_redirects" 1
put "$PC/abcdefghijklmnop/send_redirects" 1
put "$PC/bad name/send_redirects" 1
openbox_enable_forward
openbox_enable_forward
ck A-rc0 "0" "$?"
ck A-v4-on "1" "$(cat "$P4/ip_forward")"
ck A-v6-untouched "0" "$(cat "$P6/conf/all/forwarding")"
ck A-eth0 "0" "$(cat "$PC/eth0/send_redirects")"
ck A-brlan "0" "$(cat "$PC/br-lan/send_redirects")"
ck A-docker0 "0" "$(cat "$PC/docker0/send_redirects")"
ck A-dot "0" "$(cat "$PC/eth0.100/send_redirects")"
ck A-lo "1" "$(cat "$PC/lo/send_redirects")"
ck A-tun "1" "$(cat "$PC/openbox-tun/send_redirects")"
ck A-long "1" "$(cat "$PC/abcdefghijklmnop/send_redirects")"
ck A-bad "1" "$(cat "$PC/bad name/send_redirects")"
ck A-state "$(printf 'ipv4=0\nsend_redirects:br-lan=1\nsend_redirects:eth0.100=1\nsend_redirects:eth0=1\n' | sort)" "$(sort "$FORWARD_STATE")"
ck A-nosysctl "" "$(cat "$SYSCALL_LOG")"
openbox_restore_forward
ck A-rc1 "0" "$?"
ck A-v4-restored "0" "$(cat "$P4/ip_forward")"
ck A-v6-restored "0" "$(cat "$P6/conf/all/forwarding")"
ck A-eth0-restored "1" "$(cat "$PC/eth0/send_redirects")"
ck A-brlan-restored "1" "$(cat "$PC/br-lan/send_redirects")"
ck A-docker0-still0 "0" "$(cat "$PC/docker0/send_redirects")"
ck A-dot-restored "1" "$(cat "$PC/eth0.100/send_redirects")"
ck A-lo-still1 "1" "$(cat "$PC/lo/send_redirects")"
ck A-tun-still1 "1" "$(cat "$PC/openbox-tun/send_redirects")"
ck A-long-still1 "1" "$(cat "$PC/abcdefghijklmnop/send_redirects")"
ck A-bad-still1 "1" "$(cat "$PC/bad name/send_redirects")"
if [ -e "$FORWARD_STATE" ]; then _st=exists; else _st=gone; fi
ck A-state-removed "gone" "$_st"
ck A-nosysctl-restore "" "$(cat "$SYSCALL_LOG")"

# B: user already has forwarding=1 and send_redirects=0 -> no state file, no changes.
reset
put "$P4/ip_forward" 1
put "$PC/eth0/send_redirects" 0
openbox_enable_forward
if [ -e "$FORWARD_STATE" ]; then _st=exists; else _st=gone; fi
ck B-state "gone" "$_st"
ck B-v4 "1" "$(cat "$P4/ip_forward")"
ck B-sr "0" "$(cat "$PC/eth0/send_redirects")"

# C: IPv6 forwarding only with inet6_address, recorded and restored.
reset
put "$P4/ip_forward" 1
put "$P6/conf/all/forwarding" 0
printf '{"tun":{"inet6_address":"fdfe:dcba:9876::2"}}\n' > "$CONF"
openbox_enable_forward
ck C-v4 "1" "$(cat "$P4/ip_forward")"
ck C-v6-on "1" "$(cat "$P6/conf/all/forwarding")"
ck C-state "ipv6=0" "$(cat "$FORWARD_STATE")"
openbox_restore_forward
ck C-v4-after "1" "$(cat "$P4/ip_forward")"
ck C-v6-restored "0" "$(cat "$P6/conf/all/forwarding")"
if [ -e "$FORWARD_STATE" ]; then _st=exists; else _st=gone; fi
ck C-state-removed "gone" "$_st"

# D: mihomo ipv6 true triggers v6; false does not.
reset
put "$P4/ip_forward" 1
put "$P6/conf/all/forwarding" 0
OPENBOX_KERNEL=mihomo
printf '{"ipv6": true}\n' > "$CONF"
openbox_enable_forward
ck D-mihomo-v6-on "1" "$(cat "$P6/conf/all/forwarding")"
ck D-mihomo-state "ipv6=0" "$(cat "$FORWARD_STATE")"
openbox_restore_forward
ck D-mihomo-v6-restored "0" "$(cat "$P6/conf/all/forwarding")"
reset
put "$P4/ip_forward" 1
put "$P6/conf/all/forwarding" 0
OPENBOX_KERNEL=mihomo
printf '{"ipv6": false}\n' > "$CONF"
openbox_enable_forward
ck D-false-v6-stays0 "0" "$(cat "$P6/conf/all/forwarding")"
if [ -e "$FORWARD_STATE" ]; then _st=exists; else _st=gone; fi
ck D-false-state "gone" "$_st"

# E: restore ignores symlinked state file.
reset
put "$P4/ip_forward" 1
printf 'ipv4=0\n' > "$T/outside-state"
ln -s "$T/outside-state" "$FORWARD_STATE"
if [ -L "$FORWARD_STATE" ]; then
	openbox_restore_forward
	ck E-v4-untouched "1" "$(cat "$P4/ip_forward")"
	ck E-symlink-kept "symlink" "$(if [ -L "$FORWARD_STATE" ]; then echo symlink; else echo other; fi)"
else
	# Windows/Git-Bash may copy instead of creating a symlink; keep the check Linux-only.
	echo 'SKIP E-symlink (platform has no symlink)'
fi

# G: non-writable proc files fall back to sysctl (runs on non-root CI; root skips).
reset
put "$P4/ip_forward" 0
put "$PC/eth0/send_redirects" 1
put "$PC/eth0.100/send_redirects" 1
chmod 444 "$P4/ip_forward" "$PC/eth0/send_redirects" "$PC/eth0.100/send_redirects"
if [ -w "$P4/ip_forward" ] || [ -w "$PC/eth0/send_redirects" ]; then
	echo 'SKIP G-readonly (running as root)'
else
	openbox_enable_forward
	ck G-v4-unchanged "0" "$(cat "$P4/ip_forward")"
	ck G-eth0-unchanged "1" "$(cat "$PC/eth0/send_redirects")"
	ck G-dot-unchanged "1" "$(cat "$PC/eth0.100/send_redirects")"
	ck G-state "$(printf 'ipv4=0
send_redirects:eth0.100=1
send_redirects:eth0=1
' | sort)" "$(sort "$FORWARD_STATE")"
	openbox_restore_forward
	ck G-log "$(printf '%s
' '-q -w net.ipv4.ip_forward=1' '-q -w net/ipv4/conf/eth0.100/send_redirects=0' '-q -w net.ipv4.conf.eth0.send_redirects=0' '-q -w net.ipv4.ip_forward=0' '-q -w net/ipv4/conf/eth0.100/send_redirects=1' '-q -w net.ipv4.conf.eth0.send_redirects=1' | sort)" "$(sort "$SYSCALL_LOG")"
	if [ -e "$FORWARD_STATE" ]; then _st=exists; else _st=gone; fi
	ck G-state-removed "gone" "$_st"
fi

# F: Docker entrypoint static rule: masquerade excludes openbox-tun packet ingress.
if grep -Fq 'meta iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade' "$ROOT/docker/bin/entrypoint"; then
	PASS=$((PASS + 1))
else
	FAIL=$((FAIL + 1))
	echo 'FAIL F-docker-rule openbox-tun exclusion missing'
fi

printf 'RESULT pass=%d fail=%d\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
