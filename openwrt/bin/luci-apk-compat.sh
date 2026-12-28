#!/bin/sh
# Manage the Open-Box compatibility wrapper for stock OpenWrt 25.12 LuCI local
# .apk uploads.  OpenWrt's apk-tools requires a trusted signature for local
# files while opkg accepted them; luci-app-package-manager's
# package-manager-call does not pass --allow-untrusted.  The wrapper keeps the
# stock script as package-manager-call.openbox-orig and delegates everything
# except local-file installs to it.
#
# Sourced by install/update/init; also callable directly:
#   sh luci-apk-compat.sh install <install-root> [sysroot]
#   sh luci-apk-compat.sh restore <install-root> [sysroot]

openbox_luci_apk_compat_install() {
	_ob_lac_root="${1:-}"
	_ob_lac_sys="${2:-}"
	_ob_lac_dst="$_ob_lac_sys/usr/libexec/package-manager-call"
	_ob_lac_orig="$_ob_lac_sys/usr/libexec/package-manager-call.openbox-orig"
	_ob_lac_src="$_ob_lac_root/openwrt/bin/package-manager-call"
	OPENBOX_LUCI_APK_COMPAT_CHANGED=0

	# Only OpenWrt/ImmortalWrt 25+ with apk and the stock LuCI call script.
	[ -f "$_ob_lac_sys/usr/bin/apk" ] || return 0
	[ -f "$_ob_lac_dst" ] || return 0
	[ -f "$_ob_lac_src" ] || return 1

	if grep -q '^# open-box-luci-apk-compat' "$_ob_lac_dst" 2>/dev/null; then
		if ! cmp -s "$_ob_lac_src" "$_ob_lac_dst"; then
			_ob_lac_tmp="$_ob_lac_dst.openbox-tmp.$$"
			cp "$_ob_lac_src" "$_ob_lac_tmp" && chmod 0755 "$_ob_lac_tmp" && mv -f "$_ob_lac_tmp" "$_ob_lac_dst" || {
				rm -f "$_ob_lac_tmp"
				return 1
			}
			OPENBOX_LUCI_APK_COMPAT_CHANGED=1
		fi
		return 0
	fi

	# Keep a fresh copy of the stock script (also covers a later
	# luci-app-package-manager upgrade that replaced our wrapper).
	_ob_lac_tmp="$_ob_lac_orig.openbox-tmp.$$"
	cp "$_ob_lac_dst" "$_ob_lac_tmp" && chmod 0755 "$_ob_lac_tmp" && mv -f "$_ob_lac_tmp" "$_ob_lac_orig" || {
		rm -f "$_ob_lac_tmp"
		return 1
	}
	_ob_lac_tmp="$_ob_lac_dst.openbox-tmp.$$"
	cp "$_ob_lac_src" "$_ob_lac_tmp" && chmod 0755 "$_ob_lac_tmp" && mv -f "$_ob_lac_tmp" "$_ob_lac_dst" || {
		rm -f "$_ob_lac_tmp"
		return 1
	}
	OPENBOX_LUCI_APK_COMPAT_CHANGED=1
	return 0
}

openbox_luci_apk_compat_restore() {
	_ob_lac_sys="${2:-}"
	_ob_lac_dst="$_ob_lac_sys/usr/libexec/package-manager-call"
	_ob_lac_orig="$_ob_lac_sys/usr/libexec/package-manager-call.openbox-orig"
	OPENBOX_LUCI_APK_COMPAT_CHANGED=0

	if [ ! -f "$_ob_lac_dst" ]; then
		[ -f "$_ob_lac_orig" ] && rm -f "$_ob_lac_orig"
		return 0
	fi

	if grep -q '^# open-box-luci-apk-compat' "$_ob_lac_dst" 2>/dev/null; then
		if [ -f "$_ob_lac_orig" ]; then
			_ob_lac_tmp="$_ob_lac_dst.openbox-tmp.$$"
			cp "$_ob_lac_orig" "$_ob_lac_tmp" && chmod 0755 "$_ob_lac_tmp" && mv -f "$_ob_lac_tmp" "$_ob_lac_dst" || {
				rm -f "$_ob_lac_tmp"
				return 1
			}
			rm -f "$_ob_lac_orig" || return 1
			OPENBOX_LUCI_APK_COMPAT_CHANGED=1
		fi
	else
		# luci-app-package-manager was upgraded after us: leave its current
		# script alone and only drop the stale backup.
		rm -f "$_ob_lac_orig" || return 1
	fi
	return 0
}

case "${0##*/}" in
	luci-apk-compat.sh)
		_ob_lac_cmd="${1:-}"
		_ob_lac_root="${2:-}"
		_ob_lac_sys="${3:-}"
		case "$_ob_lac_cmd" in
			install) openbox_luci_apk_compat_install "$_ob_lac_root" "$_ob_lac_sys" ;;
			restore) openbox_luci_apk_compat_restore "$_ob_lac_root" "$_ob_lac_sys" ;;
			*)
				echo "用法: $0 install|restore <安装根> [系统根]" >&2
				exit 2
				;;
		esac
		exit $?
		;;
esac
