#!/bin/sh
# Replay scripts/kernels/mihomo (main module + deps/) against official mihomo
# v1.19.36 and compare the whole tree with the patched source bundle locked in the own fixed release.
#
# Inputs from scripts/kernels/kernels.lock.json:
#   - kernels.mihomo.upstream.url/sha256/top_dir : official source archive (own mirror)
#   - kernels.mihomo.url/sha256/top_dir          : locked patched source bundle (published replay)
# Baselines for the four deps forks are recorded in
# scripts/kernels/mihomo/deps/baselines.json (module/version/sums from the
# official go.mod); each dep has its own overlay/ and patches/series.
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$HERE/../../.." && pwd)
LOCK="$ROOT/scripts/kernels/kernels.lock.json"
COMPARE="$ROOT/scripts/kernels/lib/compare-trees.py"
RULES="$ROOT/scripts/kernels/lib/compare-rules.txt"
BASELINES="$HERE/deps/baselines.json"
PYTHON_BIN="${PYTHON:-python3}"
GO_BIN="${GO_BIN:-go}"

die() { echo "[mihomo-replay] 错误:$*" >&2; exit 1; }
info() { echo "[mihomo-replay] $*" >&2; }

command -v "$PYTHON_BIN" >/dev/null 2>&1 || die "需要 python3（可用 PYTHON 指定解释器）"
[ -f "$LOCK" ] || die "找不到锁文件 $LOCK"
[ -f "$COMPARE" ] || die "找不到比对脚本 $COMPARE"
[ -f "$RULES" ] || die "找不到排除规则 $RULES"
[ -f "$BASELINES" ] || die "找不到 deps 基线 $BASELINES"
[ -d "$HERE/overlay" ] || die "找不到 overlay 目录"
[ -f "$HERE/patches/series" ] || die "找不到 patches/series"
command -v tar >/dev/null 2>&1 || die "需要 tar"
command -v curl >/dev/null 2>&1 || die "需要 curl"
command -v git >/dev/null 2>&1 || die "需要 git apply"
command -v "$GO_BIN" >/dev/null 2>&1 || die "需要 Go（可用 GO_BIN 指定）"

_kv=$("$PYTHON_BIN" - "$LOCK" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
mh = (doc.get("kernels") or {}).get("mihomo") or {}
up = mh.get("upstream") or {}
fields = {
    "MH_UPSTREAM_URL": up.get("url", ""),
    "MH_UPSTREAM_UPSTREAM_URL": up.get("upstream_url", ""),
    "MH_UPSTREAM_ASSET": up.get("asset", ""),
    "MH_UPSTREAM_SHA256": up.get("sha256", ""),
    "MH_UPSTREAM_TOP": up.get("top_dir", ""),
    "MH_BASE_URL": mh.get("url", ""),
    "MH_BASE_ASSET": mh.get("asset", ""),
    "MH_BASE_SHA256": mh.get("sha256", ""),
    "MH_BASE_TOP": mh.get("top_dir", ""),
    "MH_BUILD_VERSION": mh.get("version", ""),
}
for key, value in fields.items():
    if not value:
        raise SystemExit("lock field missing: " + key)
    sys.stdout.buffer.write(("%s=%s\n" % (key, value)).encode("utf-8"))
PY
) || die "读取锁文件失败:$LOCK"
eval "$_kv"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/openbox-mihomo-replay.XXXXXX")
cleanup() { rm -rf "$WORK" 2>/dev/null || true; }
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

apply_series() { # apply_series <tree> <series-file> <patch-dir> <label>
  _tree=$1; _series=$2; _pdir=$3; _label=$4
  [ -f "$_series" ] || die "$_label 缺少 series: $_series"
  while IFS= read -r _name || [ -n "$_name" ]; do
    case "$_name" in
      ''|'#'*) continue ;;
    esac
    _patch="$_pdir/$_name"
    [ -f "$_patch" ] || die "$_label series 中的补丁不存在: $_name"
    info "检查并应用 $_label 补丁 $_name"
    git -C "$_tree" -c core.autocrlf=false apply --check "$_patch" \
      || die "$_label git apply --check 失败: $_name"
    git -C "$_tree" -c core.autocrlf=false apply "$_patch" \
      || die "$_label git apply 失败: $_name"
  done < "$_series"
}

# 1. official source archive (own fixed Release)
OFFICIAL="$WORK/official.tar.gz"
if [ -n "${OPENBOX_MIHOMO_SOURCE_ARCHIVE:-}" ]; then
  cp "$OPENBOX_MIHOMO_SOURCE_ARCHIVE" "$OFFICIAL"
else
  if ! curl -fsSL --retry 2 --connect-timeout 20 --max-time 300 -o "$OFFICIAL.part" "$MH_UPSTREAM_URL"; then
    rm -f "$OFFICIAL.part"
    [ -n "${MH_UPSTREAM_UPSTREAM_URL:-}" ] || die "下载失败:$MH_UPSTREAM_URL"
    info "固定 Release 暂无官方源码包，改从官方源下载"
    fetch "$MH_UPSTREAM_UPSTREAM_URL" "$OFFICIAL" 4 5
  else
    mv "$OFFICIAL.part" "$OFFICIAL"
  fi
fi
verify_sha "$OFFICIAL" "$MH_UPSTREAM_SHA256" "$MH_UPSTREAM_ASSET"

# 2. locked patched source bundle (published replay archive in fixed Release)
GOLDEN_TAR="$WORK/$MH_BASE_ASSET"
fetch "$MH_BASE_URL" "$GOLDEN_TAR" 30 10
verify_sha "$GOLDEN_TAR" "$MH_BASE_SHA256" "$MH_BASE_ASSET"

mkdir -p "$WORK/actual" "$WORK/gold"
tar -xzf "$OFFICIAL" -C "$WORK/actual" || die "解包官方源码失败"
[ -d "$WORK/actual/$MH_UPSTREAM_TOP" ] || die "官方源码缺少顶层目录 $MH_UPSTREAM_TOP"
tar -xzf "$GOLDEN_TAR" -C "$WORK/gold" || die "解包锁定重放整树失败"
[ -d "$WORK/gold/$MH_BASE_TOP" ] || die "锁定重放整树缺少顶层目录 $MH_BASE_TOP"
ACTUAL="$WORK/actual/$MH_UPSTREAM_TOP"
GOLDEN="$WORK/gold/$MH_BASE_TOP"

# 3. main module: overlay (new files) + patches/series (modified official files)
info "复制主模块 overlay 新文件"
cp -a "$HERE/overlay/." "$ACTUAL/"
apply_series "$ACTUAL" "$HERE/patches/series" "$HERE/patches" "主模块"

# 4. deps forks: verify official go.mod matches baselines, fetch module source,
#    apply each dep's overlay + series, and place it under actual/deps/<name>.
info "准备并重放 deps 五个分叉"
MODFETCH="$WORK/modfetch"
mkdir -p "$MODFETCH"
printf 'module fetch\n\ngo 1.25.0\n' > "$MODFETCH/go.mod"
DEPS_LIST="$WORK/deps.list"
"$PYTHON_BIN" - "$BASELINES" "$ACTUAL/go.mod" > "$DEPS_LIST" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
gomod = open(sys.argv[2], encoding="utf-8").read().splitlines()
required = {}
for line in gomod:
    parts = line.split()
    if len(parts) >= 2:
        required[parts[0]] = parts[1]
for name, dep in (doc.get("deps") or {}).items():
    module = dep.get("module", "")
    version = dep.get("version", "")
    if not module or not version:
        raise SystemExit("baseline missing module/version: " + name)
    if required.get(module) != version:
        raise SystemExit(
            "%s baseline %s != official go.mod %s (want %s)"
            % (name, version, required.get(module), version)
        )
    line = "%s %s %s %s %s\n" % (
        name,
        module,
        version,
        dep.get("module_sum", ""),
        dep.get("go_mod_sum", ""),
    )
    sys.stdout.buffer.write(line.encode("utf-8"))
PY
[ -s "$DEPS_LIST" ] || die "deps 列表为空"

while read -r _name _module _version _want_sum _want_modsum; do
  [ -n "$_name" ] || continue
  _want_sum=$(printf '%s' "$_want_sum" | tr -d '\r')
  _want_modsum=$(printf '%s' "$_want_modsum" | tr -d '\r')
  info "获取 deps/$_name ($_module $_version)"
  _json=$(cd "$MODFETCH" && "$GO_BIN" mod download -json "$_module@$_version") \
    || die "go mod download 失败: $_module@$_version"
  printf '%s\n' "$_json" > "$WORK/dl-$_name.json"
  _dir=$("$PYTHON_BIN" - "$WORK/dl-$_name.json" "$_want_sum" "$_want_modsum" <<'PY'
import json
import sys

d = json.load(open(sys.argv[1], encoding="utf-8"))
if d.get("Sum") != sys.argv[2]:
    raise SystemExit("module sum mismatch: got %r want %r" % (d.get("Sum"), sys.argv[2]))
if d.get("GoModSum") != sys.argv[3]:
    raise SystemExit("go.mod sum mismatch: got %r want %r" % (d.get("GoModSum"), sys.argv[3]))
location = d.get("Dir") or ""
if not location:
    raise SystemExit("module dir missing")
print(location)
PY
  ) || die "$_name 模块校验失败（版本或 go.sum 不符）"
  [ -d "$_dir" ] || die "$_name 模块目录不存在: $_dir"

  _dest="$ACTUAL/deps/$_name"
  mkdir -p "$_dest"
  cp -a "$_dir/." "$_dest/"
  chmod -R u+w "$_dest" 2>/dev/null || true
  [ -d "$HERE/deps/$_name/overlay" ] || die "缺少 deps/$_name/overlay"
  cp -a "$HERE/deps/$_name/overlay/." "$_dest/"
  apply_series "$_dest" "$HERE/deps/$_name/patches/series" "$HERE/deps/$_name/patches" "deps/$_name"
done < "$DEPS_LIST"

# 5. full tree comparison (only .orig and other shared rules excluded)
info "比对 mihomo 全树重放结果与锁定重放整树（排除 .orig 等统一规则）"
"$PYTHON_BIN" "$COMPARE" \
  --expected "$GOLDEN" \
  --actual "$ACTUAL" \
  --rules "$RULES"
info "mihomo 全树重放与锁定重放整树一致"
