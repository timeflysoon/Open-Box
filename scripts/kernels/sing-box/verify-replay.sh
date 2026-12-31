#!/bin/sh
# Replay scripts/kernels/sing-box against official sing-box v1.14.11 and compare
# the result with the patched source bundle locked in the own fixed release.
#
# Inputs come from scripts/kernels/kernels.lock.json:
#   - kernels.sing-box.upstream.url/sha256  : official source archive (own mirror)
#   - kernels.sing-box.url/sha256/top_dir   : locked patched source bundle (published replay)
# The tree comparison ignores timestamps, permission bits, build artifacts,
# .orig files, go.sum/text line-ending differences and the packaging-only
# open-box-patch/ directory (rules in scripts/kernels/lib/compare-rules.txt).
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$HERE/../../.." && pwd)
LOCK="$ROOT/scripts/kernels/kernels.lock.json"
COMPARE="$ROOT/scripts/kernels/lib/compare-trees.py"
RULES="$ROOT/scripts/kernels/lib/compare-rules.txt"
PYTHON_BIN="${PYTHON:-python3}"

die() { echo "[singbox-replay] 错误:$*" >&2; exit 1; }
info() { echo "[singbox-replay] $*" >&2; }

command -v "$PYTHON_BIN" >/dev/null 2>&1 || die "需要 python3（可用 PYTHON 指定解释器）"
[ -f "$LOCK" ] || die "找不到锁文件 $LOCK"
[ -f "$COMPARE" ] || die "找不到比对脚本 $COMPARE"
[ -f "$RULES" ] || die "找不到排除规则 $RULES"
command -v tar >/dev/null 2>&1 || die "需要 tar"
command -v curl >/dev/null 2>&1 || die "需要 curl（或设置 OPENBOX_SINGBOX_SOURCE_ARCHIVE 时仍需 curl 下载锁定重放整树）"

_kv=$("$PYTHON_BIN" - "$LOCK" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
sb = (doc.get("kernels") or {}).get("sing-box") or {}
up = sb.get("upstream") or {}
fields = {
    "SB_UPSTREAM_URL": up.get("url", ""),
    "SB_UPSTREAM_UPSTREAM_URL": up.get("upstream_url", ""),
    "SB_UPSTREAM_ASSET": up.get("asset", ""),
    "SB_UPSTREAM_SHA256": up.get("sha256", ""),
    "SB_UPSTREAM_TOP": up.get("top_dir", ""),
    "SB_BASE_URL": sb.get("url", ""),
    "SB_BASE_ASSET": sb.get("asset", ""),
    "SB_BASE_SHA256": sb.get("sha256", ""),
    "SB_BASE_TOP": sb.get("top_dir", ""),
    "SB_BUILD_VERSION": sb.get("version", ""),
}
for key, value in fields.items():
    if not value:
        raise SystemExit("lock field missing: " + key)
    print("%s=%s" % (key, value))
PY
) || die "读取锁文件失败:$LOCK"
eval "$_kv"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/openbox-singbox-replay.XXXXXX")
cleanup() {
  rm -rf "$WORK" 2>/dev/null || true
  if [ -n "${hotfix_work:-}" ]; then rm -rf "$hotfix_work" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}' | sed 's/^\\//'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}' | sed 's/^\\//'
  else
    openssl dgst -sha256 "$1" | sed 's/.*= *//'
  fi
}

fetch() { # fetch <url> <dest> [attempts] [delay]
  _url=$1; _dest=$2; _max=${3:-4}; _delay=${4:-5}
  info "下载 $_url"
  _attempt=1
  while ! curl -fsSL --retry 2 --connect-timeout 20 --max-time 300 -o "$_dest.part" "$_url"; do
    if [ "$_attempt" -ge "$_max" ]; then
      die "下载失败:$_url"
    fi
    info "下载暂未就绪，${_delay} 秒后重试($_attempt/$_max):$_url"
    sleep "$_delay"
    _attempt=$((_attempt + 1))
  done
  mv "$_dest.part" "$_dest"
}

verify_sha() { # verify_sha <file> <expected> <label>
  _got=$(sha256_of "$1")
  [ "$_got" = "$2" ] || die "$3 SHA256 不匹配: got $_got, want $2"
  info "$3 SHA256 校验通过"
}

# 1. official source archive (from own fixed Release; or caller supplied)
OFFICIAL="$WORK/source.tar.gz"
if [ -n "${OPENBOX_SINGBOX_SOURCE_ARCHIVE:-}" ]; then
  cp "$OPENBOX_SINGBOX_SOURCE_ARCHIVE" "$OFFICIAL"
else
  if ! curl -fsSL --retry 2 --connect-timeout 20 --max-time 300 -o "$OFFICIAL.part" "$SB_UPSTREAM_URL"; then
    rm -f "$OFFICIAL.part"
    [ -n "${SB_UPSTREAM_UPSTREAM_URL:-}" ] || die "下载失败:$SB_UPSTREAM_URL"
    info "固定 Release 暂无官方源码包，改从官方源下载"
    fetch "$SB_UPSTREAM_UPSTREAM_URL" "$OFFICIAL" 4 5
  else
    mv "$OFFICIAL.part" "$OFFICIAL"
  fi
fi
verify_sha "$OFFICIAL" "$SB_UPSTREAM_SHA256" "$SB_UPSTREAM_ASSET"

# 2. locked patched source bundle (published replay archive)
GOLDEN="$WORK/$SB_BASE_ASSET"
fetch "$SB_BASE_URL" "$GOLDEN" 30 10
verify_sha "$GOLDEN" "$SB_BASE_SHA256" "$SB_BASE_ASSET"
mkdir -p "$WORK/golden"
tar -xzf "$GOLDEN" -C "$WORK/golden" || die "解包锁定重放整树失败"
[ -d "$WORK/golden/$SB_BASE_TOP" ] || die "锁定重放整树缺少顶层目录 $SB_BASE_TOP"

# 3. replay official v1.14.11 + scripts/kernels/sing-box
hotfix_dir="$HERE"
hotfix_go="${OPENBOX_GO_BINARY:-go}"
command -v "$hotfix_go" >/dev/null 2>&1 || die "找不到 Go: $hotfix_go"
OPENBOX_SINGBOX_SOURCE_URL="$SB_UPSTREAM_URL"
OPENBOX_SINGBOX_SOURCE_ARCHIVE="$OFFICIAL"
export OPENBOX_SINGBOX_SOURCE_URL OPENBOX_SINGBOX_SOURCE_ARCHIVE
. "$HERE/versions.sh"
[ "$SINGBOX_VERSION" = "$SB_BUILD_VERSION" ] || die "versions.sh 版本 $SINGBOX_VERSION 与锁 $SB_BUILD_VERSION 不一致"
[ "$SINGBOX_SOURCE_SHA256" = "$SB_UPSTREAM_SHA256" ] || die "versions.sh 官方源码 SHA 与锁不一致"
[ "$SINGBOX_UPSTREAM_ASSET" = "$SB_UPSTREAM_ASSET" ] || die "versions.sh 官方资产名与锁不一致"
export SINGBOX_SOURCE_SHA256 SINGBOX_BUILD_TAGS

. "$HERE/prepare-source.sh"

# 4. compare replay tree with the locked published source bundle
info "比对重放树与锁定重放整树($SB_BASE_TOP)"
"$PYTHON_BIN" "$COMPARE" \
  --expected "$WORK/golden/$SB_BASE_TOP" \
  --actual "$hotfix_src" \
  --rules "$RULES"
info "sing-box 重放与锁定重放整树一致"
