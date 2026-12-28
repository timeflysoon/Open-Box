#!/bin/sh
# 构建并导出 Docker 离线镜像包（x64 / arm64）:
#   sh scripts/build-docker-archive.sh <x64|arm64> <release-dir> <outdir>
#
# release-dir 放 build-docker.sh 约定的 open-box-linux-<arch>.tar.gz 与同名 .sha256
# （即发版工作流中的完整发布包）。产出:
#   <outdir>/open-box-<版本>-docker-linux-<arch>.tar.gz
#   <outdir>/open-box-<版本>-docker-linux-<arch>.tar.gz.sha256
# 镜像 tag 为 open-box:<版本去掉 v>。构建前校验包内 meta.json/ELF 架构，
# 构建后再核对本机 Docker 中加载出的镜像架构，避免把错误架构的产物发出去。
set -eu

die() { printf '[build-docker-archive] 错误:%s\n' "$*" >&2; exit 1; }
[ "$#" -eq 3 ] || die "用法: $0 <x64|arm64> <release-dir> <outdir>"
ARCH=$1
DIR=$(CDPATH= cd -- "${2:?Expected release directory}" && pwd)
OUT_ARG=$3
ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)

case "$ARCH" in
 x64) PLATFORM_ARCH=amd64 ;;
 arm64) PLATFORM_ARCH=arm64 ;;
 *) die "Expected x64 or arm64" ;;
esac
[ -f "$DIR/open-box-linux-$ARCH.tar.gz" ] || die "缺少 $DIR/open-box-linux-$ARCH.tar.gz"
[ -f "$DIR/open-box-linux-$ARCH.tar.gz.sha256" ] || die "缺少 $DIR/open-box-linux-$ARCH.tar.gz.sha256"

# 先从包内 meta.json 取版本，供 tag 与输出文件名使用；build-docker.sh 会再完整校验。
VERSION=$(python3 - "$DIR/open-box-linux-$ARCH.tar.gz" <<'PY'
import json
import re
import sys
import tarfile

with tarfile.open(sys.argv[1], "r:gz") as tf:
    members = [m for m in tf.getmembers() if m.isfile() and (m.name == "meta.json" or m.name.endswith("/meta.json"))]
    if len(members) != 1:
        raise SystemExit(f"expected exactly one meta.json in package, got {len(members)}")
    meta = json.load(tf.extractfile(members[0]))
version = meta.get("version", "")
if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", version):
    raise SystemExit(f"invalid Docker package release version: {version!r}")
print(version)
PY
) || die "读取发布包 meta.json 失败"
TAG="open-box:${VERSION#v}"

mkdir -p "$OUT_ARG"
OUT=$(CDPATH= cd -- "$OUT_ARG" && pwd)
ARCHIVE="open-box-${VERSION}-docker-linux-${ARCH}.tar.gz"
TMP="$OUT/.$ARCHIVE.tmp"
cleanup() { rm -f "$TMP" "$TMP.sha256"; }
trap cleanup EXIT HUP INT TERM

# 上一轮异常留下的半成品不能冒充本次产物。
rm -f "$TMP" "$TMP.sha256"

EXPECTED_COMMIT=${EXPECTED_COMMIT:-} sh "$ROOT/scripts/build-docker.sh" "$ARCH" "$DIR" "$TAG"

LOADED_ARCH=$(docker image inspect --format '{{.Architecture}}' "$TAG") || die "构建后未找到镜像 $TAG"
[ "$LOADED_ARCH" = "$PLATFORM_ARCH" ] || die "$TAG 的镜像架构为 $LOADED_ARCH，期望 $PLATFORM_ARCH"

docker save "$TAG" | gzip -n > "$TMP" || die "导出离线镜像失败"
gzip -t "$TMP" || die "离线镜像 gzip 校验失败"
mv "$TMP" "$OUT/$ARCHIVE"
if command -v sha256sum >/dev/null 2>&1; then
 (cd "$OUT" && sha256sum "$ARCHIVE" > "$ARCHIVE.sha256")
else
 (cd "$OUT" && shasum -a 256 "$ARCHIVE" > "$ARCHIVE.sha256")
fi
(cd "$OUT" && sha256sum -c "$ARCHIVE.sha256" >/dev/null 2>&1 || shasum -a 256 -c "$ARCHIVE.sha256" >/dev/null) \
 || die "离线镜像 sha256 校验失败"

ls -lh "$OUT/$ARCHIVE" "$OUT/$ARCHIVE.sha256"
printf '已导出 Docker 离线镜像包: %s\n' "$OUT/$ARCHIVE"
