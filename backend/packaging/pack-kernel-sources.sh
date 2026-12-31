#!/bin/sh
# Pack replayed whole-source archives (official source + patchset) for the fixed
# kernel-sources Release. Usage:
#   pack-kernel-sources.sh <outdir> [sing-box|mihomo|all]
# Outputs <outdir>/<build-version>-source.tar.gz and .sha256, deterministic via
# scripts/kernels/lib/pack-source.py.
set -eu

die() { echo "[pack-kernel-sources] 错误:$*" >&2; exit 1; }
info() { echo "[pack-kernel-sources] $*" >&2; }

[ "$#" -ge 1 ] || die "用法: $0 <outdir> [sing-box|mihomo|all]"
OUT_ARG=$1
WHICH=${2:-all}
case "$WHICH" in sing-box|mihomo|all) ;; *) die "只认 sing-box / mihomo / all,得到:$WHICH" ;; esac

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH= cd -- "$HERE/../.." && pwd)
LOCK="$REPO/scripts/kernels/kernels.lock.json"
PACK="$REPO/scripts/kernels/lib/pack-source.py"
PYTHON_BIN="${PYTHON:-python3}"
GO_BIN="${OPENBOX_GO_BINARY:-go}"

command -v "$PYTHON_BIN" >/dev/null 2>&1 || die "需要 python3（可用 PYTHON 指定）"
command -v "$GO_BIN" >/dev/null 2>&1 || die "需要 Go（可用 OPENBOX_GO_BINARY 指定）"
[ -f "$PACK" ] || die "找不到 $PACK"

# shellcheck source=/dev/null
. "$HERE/versions.env"
_kv=$(PYTHON="$PYTHON_BIN" sh "$HERE/resolve-kernel-release.sh") || die "解析内核锁失败"
eval "$_kv"

mkdir -p "$OUT_ARG"
OUT=$(CDPATH= cd -- "$OUT_ARG" && pwd)
TMPBASE="${TMPDIR:-/tmp}"
WORK=$(mktemp -d "$TMPBASE/openbox-source-pack.XXXXXX")
cleanup() { rm -rf "$WORK" 2>/dev/null || true; }
trap cleanup EXIT INT TERM

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}' | sed 's/^\\//'
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | awk '{print $1}' | sed 's/^\\//'
  else openssl dgst -sha256 "$1" | sed 's/.*= *//'; fi
}

fetch_verify() { # fetch_verify <url> <dest> <sha> <label> [fallback-url]
  _url=$1; _dest=$2; _want=$3; _label=$4; _fallback=${5:-}
  info "下载 $_label"
  if ! curl -fsSL --retry 3 --connect-timeout 20 --max-time 300 -o "$_dest.part" "$_url"; then
    [ -n "$_fallback" ] || die "下载失败:$_url"
    info "固定 Release 暂无 $_label，改从官方源下载"
    rm -f "$_dest.part"
    curl -fsSL --retry 3 --connect-timeout 20 --max-time 300 -o "$_dest.part" "$_fallback" || die "下载失败:$_url / $_fallback"
  fi
  mv "$_dest.part" "$_dest"
  _got=$(sha256_of "$_dest")
  [ "$_got" = "$_want" ] || die "$_label SHA256 不匹配: got $_got want $_want"
}

publish_official() { # publish_official <archive> <asset>
  # 固定 Release 首次发布新版本时，官方源码包也随本次构建补传，后续重放只认这份自有资产。
  cp "$1" "$OUT/$2"
  printf '%s  %s\n' "$3" "$2" > "$OUT/$2.sha256"
}

pack_one() { # pack_one <asset> <top_dir> <tree> <sha_out_dir>
  _asset=$1; _top=$2; _tree=$3
  info "打包 $_asset (top_dir=$_top)"
  _out="$OUT/$_asset"
  "$PYTHON_BIN" "$PACK" "$_tree" "$_top" "$_out" >/dev/null || die "打包 $_asset 失败"
  _sha=$(sha256_of "$_out")
  printf '%s  %s\n' "$_sha" "$_asset" > "$_out.sha256"
  info "$_asset sha256=$_sha"
}

# Resolve top dir names from lock (currently source-bundle / mihomo-v1.19.34-openbox.33)
LOCK_TOP=$("$PYTHON_BIN" - "$LOCK" "$WHICH" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
which = sys.argv[2]
pairs = [("sing-box", "SB_TOP"), ("mihomo", "MH_TOP")]
for name, var in pairs:
    if which in ("all", name):
        print("%s=%s" % (var, (doc["kernels"][name].get("top_dir") or "")))
PY
)
eval "$LOCK_TOP"

if [ "$WHICH" = sing-box ] || [ "$WHICH" = all ]; then
  _archive="$WORK/$SINGBOX_UPSTREAM_ASSET"
  fetch_verify "$SINGBOX_UPSTREAM_URL" "$_archive" "$SINGBOX_UPSTREAM_SHA256" "$SINGBOX_UPSTREAM_ASSET" "${SINGBOX_UPSTREAM_UPSTREAM_URL:-}"
  publish_official "$_archive" "$SINGBOX_UPSTREAM_ASSET" "$SINGBOX_UPSTREAM_SHA256"
  _marker="$WORK/singbox.path"; _wmarker="$WORK/singbox.work"
  (
    set -eu
    hotfix_dir="$REPO/scripts/kernels/sing-box"
    hotfix_go="$GO_BIN"
    OPENBOX_SINGBOX_SOURCE_ARCHIVE="$_archive"
    export OPENBOX_SINGBOX_SOURCE_ARCHIVE
    . "$hotfix_dir/versions.sh"
    [ "$SINGBOX_VERSION" = "$SINGBOX_BUILD_VERSION" ] || { echo "versions.sh 版本与锁不一致" >&2; exit 1; }
    [ "$SINGBOX_SOURCE_SHA256" = "$SINGBOX_UPSTREAM_SHA256" ] || { echo "versions.sh 官方源 SHA 与锁不一致" >&2; exit 1; }
    export SINGBOX_SOURCE_SHA256 SINGBOX_BUILD_TAGS
    . "$hotfix_dir/prepare-source.sh"
    printf '%s\n' "$hotfix_src" > "$_marker"
    printf '%s\n' "$hotfix_work" > "$_wmarker"
  ) >&2 || die "sing-box 补丁重放失败"
  _tree=$(sed -n '1p' "$_marker")
  [ -d "$_tree" ] || die "sing-box 重放未产出源码树"
  _asset="sing-box-$SINGBOX_BUILD_VERSION-source.tar.gz"
  [ -n "${SB_TOP:-}" ] || die "锁里 sing-box top_dir 为空"
  pack_one "$_asset" "$SB_TOP" "$_tree"
  _work=$(sed -n '1p' "$_wmarker" 2>/dev/null || true)
  if [ -n "$_work" ] && [ -d "$_work" ]; then rm -rf "$_work" 2>/dev/null || true; fi
fi

if [ "$WHICH" = mihomo ] || [ "$WHICH" = all ]; then
  _archive="$WORK/$MIHOMO_UPSTREAM_ASSET"
  fetch_verify "$MIHOMO_UPSTREAM_URL" "$_archive" "$MIHOMO_UPSTREAM_SHA256" "$MIHOMO_UPSTREAM_ASSET" "${MIHOMO_UPSTREAM_UPSTREAM_URL:-}"
  publish_official "$_archive" "$MIHOMO_UPSTREAM_ASSET" "$MIHOMO_UPSTREAM_SHA256"
  _tree="$WORK/mihomo-tree"
  PYTHON="$PYTHON_BIN" sh "$REPO/scripts/kernels/mihomo/prepare-source.sh" "$_archive" "$_tree" "$GO_BIN" >&2 \
    || die "mihomo 补丁重放失败"
  _asset="mihomo-$MIHOMO_BUILD_VERSION-source.tar.gz"
  [ -n "${MH_TOP:-}" ] || die "锁里 mihomo top_dir 为空"
  pack_one "$_asset" "$MH_TOP" "$_tree"
fi

info "完成: $OUT"
