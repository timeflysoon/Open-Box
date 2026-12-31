#!/bin/sh
# Build a patched mihomo source tree from an official v1.19.36 source archive:
#   official tar -> main overlay + patches/series -> deps/<name> overlay + series
# Usage: prepare-source.sh <official.tar.gz> <dest-dir> [go-bin]
# Prints logs to stderr; exits non-zero on any verification/patch failure.
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$HERE/../../.." && pwd)
LOCK="$ROOT/scripts/kernels/kernels.lock.json"
BASELINES="$HERE/deps/baselines.json"
PYTHON_BIN="${PYTHON:-python3}"
GO_BIN="${3:-${GO_BIN:-go}}"
ARCHIVE=${1:?usage: prepare-source.sh <official.tar.gz> <dest-dir> [go-bin]}
DEST=${2:?usage: prepare-source.sh <official.tar.gz> <dest-dir> [go-bin]}

die() { echo "[mihomo-prepare] 错误:$*" >&2; exit 1; }
info() { echo "[mihomo-prepare] $*" >&2; }

[ -f "$ARCHIVE" ] || die "找不到官方源码包: $ARCHIVE"
[ -f "$LOCK" ] || die "找不到锁文件: $LOCK"
[ -f "$BASELINES" ] || die "找不到 deps 基线: $BASELINES"
[ -d "$HERE/overlay" ] || die "缺少主模块 overlay 目录"
[ -f "$HERE/patches/series" ] || die "缺少主模块 patches/series"
command -v tar >/dev/null 2>&1 || die "需要 tar"
command -v git >/dev/null 2>&1 || die "需要 git apply"
command -v "$PYTHON_BIN" >/dev/null 2>&1 || die "需要 python3"
command -v "$GO_BIN" >/dev/null 2>&1 || die "需要 Go: $GO_BIN"
[ ! -e "$DEST" ] || die "目标源码目录已存在: $DEST"

TOP=$("$PYTHON_BIN" - "$LOCK" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
print((((d.get("kernels") or {}).get("mihomo") or {}).get("upstream") or {}).get("top_dir", ""))
PY
)
[ -n "$TOP" ] || die "锁里 mihomo upstream.top_dir 为空"

mkdir -p "$(dirname -- "$DEST")"
WORK=$(mktemp -d "${DEST}.replay.XXXXXX")
cleanup() { rm -rf "$WORK" 2>/dev/null || true; }
trap cleanup EXIT INT TERM

info "解包官方源码 $TOP"
mkdir -p "$WORK/extract"
tar -xzf "$ARCHIVE" -C "$WORK/extract" || die "解包官方源码失败"
TREE="$WORK/extract/$TOP"
[ -d "$TREE" ] || die "官方源码缺少顶层目录 $TOP"

apply_series() { # apply_series <tree> <series> <patch-dir> <label>
  _tree=$1; _series=$2; _pdir=$3; _label=$4
  [ -f "$_series" ] || die "$_label 缺少 series: $_series"
  while IFS= read -r _name || [ -n "$_name" ]; do
    case "$_name" in
      ''|'#'*) continue ;;
    esac
    _patch="$_pdir/$_name"
    [ -f "$_patch" ] || die "$_label series 中的补丁不存在: $_name"
    info "应用 $_label 补丁 $_name"
    git -C "$_tree" -c core.autocrlf=false apply --check "$_patch" \
      || die "$_label git apply --check 失败: $_name"
    git -C "$_tree" -c core.autocrlf=false apply "$_patch" \
      || die "$_label git apply 失败: $_name"
  done < "$_series"
}

# 1) deps: verify official go.mod vs baselines, fetch modules, replay each fork
info "准备 deps 五个分叉"
MODFETCH="$WORK/modfetch"
mkdir -p "$MODFETCH"
printf 'module fetch\n\ngo 1.25.0\n' > "$MODFETCH/go.mod"
DEPS_LIST="$WORK/deps.list"
"$PYTHON_BIN" - "$BASELINES" "$TREE/go.mod" > "$DEPS_LIST" <<'PY'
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
            "%s baseline %s != official go.mod %s" % (name, version, required.get(module))
        )
    line = "%s %s %s %s %s\n" % (
        name, module, version,
        dep.get("module_sum", ""), dep.get("go_mod_sum", ""),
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
  _dest="$TREE/deps/$_name"
  mkdir -p "$_dest"
  cp -a "$_dir/." "$_dest/"
  chmod -R u+w "$_dest" 2>/dev/null || true
  [ -d "$HERE/deps/$_name/overlay" ] || die "缺少 deps/$_name/overlay"
  cp -a "$HERE/deps/$_name/overlay/." "$_dest/"
  apply_series "$_dest" "$HERE/deps/$_name/patches/series" "$HERE/deps/$_name/patches" "deps/$_name"
done < "$DEPS_LIST"

# 2) main module: overlay + series (includes go.mod local replaces)
info "应用主模块 overlay 与补丁"
cp -a "$HERE/overlay/." "$TREE/"
apply_series "$TREE" "$HERE/patches/series" "$HERE/patches" "主模块"

mv "$TREE" "$DEST" || die "移动重放源码树到 $DEST 失败"
info "准备完成: $DEST"
