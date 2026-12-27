#!/bin/sh
# 从 kernels.lock.json 钉住的「官方上游源码 + Open-Box 补丁集」现编两个内核(双内核第 7 步 / M6 第六节 c)。
#
# 用法: sh backend/packaging/build-kernels.sh <amd64|arm64> <outdir> [sing-box|mihomo|all]
# 产出: <outdir>/sing-box、<outdir>/mihomo,都是 linux 静态二进制(CGO_ENABLED=0)。
#
# 为什么自己编:官方上游源码本身没有 Open-Box 的补丁(如 sing-box 的 openbox-* 字段、
# mihomo 的 openbox-* 字段),必须按 scripts/kernels/<kernel>/ 的 overlay/patches/series 重放后再编。
# 官方源码包从自有固定 Release `mihomo_sing-box` 下载并校验 SHA256;补丁集由同一仓库存放,
# 两者都由 scripts/kernels/kernels.lock.json 固定。
#
# 缓存:官方源码包、重放后的源码树放 ${OPENBOX_KERNEL_CACHE:-$TMPDIR/openbox-kernels/<源sha+补丁集sha>},
# 同机重复构建不重下/不重放;校验和每次都核。缓存键包含官方源 SHA 与补丁集 SHA:
# 官方源不变但补丁改了一定换目录,不会复用旧源码树。
set -eu

die() { echo "[build-kernels] 错误:$*" >&2; exit 1; }
# 日志走 stderr:unpack 用 $(...) 取「解包后的路径」,日志混进 stdout 会让 SRC 变成两行
info() { echo "[build-kernels] $*" >&2; }

[ "$#" -ge 2 ] || die "用法: $0 <amd64|arm64> <outdir> [sing-box|mihomo|all]"

case "$1" in
  amd64|x64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) die "不支持的架构:$1(只认 amd64 / arm64)" ;;
esac
WHICH="${3:-all}"
case "$WHICH" in
  sing-box|mihomo|all) ;;
  *) die "第三个参数只认 sing-box / mihomo / all,得到:$WHICH" ;;
esac

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH= cd -- "$HERE/../.." && pwd)
# shellcheck source=/dev/null
. "$HERE/versions.env"

# 编哪个版本、源码包叫什么、哈希多少 —— 全部从备份 release 现算,不读钉死的值。
# build-package.sh 已经解析过就直接用(它 export 了 KERNEL_RESOLVED=1),一次构建只解析一遍。
if [ "${KERNEL_RESOLVED:-0}" != "1" ]; then
  # shellcheck disable=SC2086
  _kv=$(sh "$HERE/resolve-kernel-release.sh" ${KERNEL_SOURCE_TAG:+--tag "$KERNEL_SOURCE_TAG"}) \
    || die "解析内核版本失败(备份 release 里缺 components.json 或源码包?)"
  eval "$_kv"
  KERNEL_RESOLVED=1
  export KERNEL_RESOLVED
fi
# export 下去:kernel-fingerprint.sh 是子进程,它靠环境里的修订号和源码包哈希算指纹。
# 以前这些值是 versions.env 里的 shell 变量,子进程拿不到也无所谓(指纹脚本自己也 source),
# 现在值是现算的,不 export 就会算出一个「空来源」的指纹,缓存永远打不中。
export OPENBOX_UPSTREAM KERNEL_SOURCE_TAG KERNEL_SOURCE_BASE KERNEL_MIRROR_TAG KERNEL_MIRROR_BASE \
  SINGBOX_VERSION SINGBOX_PATCH SINGBOX_BUILD_VERSION \
  SINGBOX_UPSTREAM_REF SINGBOX_UPSTREAM_ASSET SINGBOX_UPSTREAM_URL SINGBOX_UPSTREAM_TOP SINGBOX_UPSTREAM_SHA256 SINGBOX_PATCHSET_SHA256 \
  SINGBOX_SOURCE_ASSET SINGBOX_SOURCE_TOP SINGBOX_SOURCE_SHA256 \
  MIHOMO_VERSION MIHOMO_PATCH MIHOMO_BUILD_VERSION \
  MIHOMO_UPSTREAM_REF MIHOMO_UPSTREAM_ASSET MIHOMO_UPSTREAM_URL MIHOMO_UPSTREAM_TOP MIHOMO_UPSTREAM_SHA256 MIHOMO_PATCHSET_SHA256 \
  MIHOMO_SOURCE_ASSET MIHOMO_SOURCE_TOP MIHOMO_SOURCE_SHA256

mkdir -p "$2"
OUT=$(CDPATH= cd -- "$2" && pwd)

TMPBASE="${TMPDIR:-/tmp}"
# 缓存键 = 官方源包 sha256 + 补丁集 sha256:官方源不变、补丁集变了也必须换目录。
_sb_key=$(printf '%s-%s' "${SINGBOX_UPSTREAM_SHA256:-$SINGBOX_BUILD_VERSION}" "${SINGBOX_PATCHSET_SHA256:-nopatch}" | cut -c1-24)
_mh_key=$(printf '%s-%s' "${MIHOMO_UPSTREAM_SHA256:-$MIHOMO_BUILD_VERSION}" "${MIHOMO_PATCHSET_SHA256:-nopatch}" | cut -c1-24)
CACHE="${OPENBOX_KERNEL_CACHE:-$TMPBASE/openbox-kernels/$_sb_key-$_mh_key}"
mkdir -p "$CACHE"
CACHE=$(CDPATH= cd -- "$CACHE" && pwd)

# 产物缓存(规范第六节第 7 步):标识是「源码包 sha256 + 标签 + 参数 + Go 版本 + 架构」的哈希,
# 算法在 kernel-fingerprint.sh 里,工作流用它当 actions/cache 的 key。
# **两个内核各算各的**:sing-box 升一个修订不该让 mihomo 跟着重编(第八节层间隔离)。
# 指纹一样就直接拷上次的二进制,不重编。
OUT_CACHE_ROOT="${OPENBOX_KERNEL_OUT_CACHE:-$CACHE/out}"
kernel_fp() {
  case "$1" in
    sing-box) printf '%s' "${FP_SB:-}" ;;
    mihomo)   printf '%s' "${FP_MH:-}" ;;
    *)        printf '' ;;
  esac
}
FP_SB=$(sh "$HERE/kernel-fingerprint.sh" "$ARCH" --kernel sing-box 2>/dev/null) || FP_SB=""
FP_MH=$(sh "$HERE/kernel-fingerprint.sh" "$ARCH" --kernel mihomo 2>/dev/null) || FP_MH=""
if [ -n "$FP_SB" ] && [ -n "$FP_MH" ]; then
  info "内核指纹 sing-box $FP_SB / mihomo $FP_MH($ARCH)"
else
  # 拿不到指纹不该静默跳过缓存(那样每次都重编还查不出原因),但也不该拦发布
  info "警告:算不出内核指纹,本次不使用产物缓存"
fi


# sha256_of <文件>:优先 sha256sum(linux / busybox),其次 shasum -a 256(macOS),再其次 openssl
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d' ' -f1
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | sed 's/.*= *//'
  else
    die "找不到 sha256sum / shasum / openssl,没法校验下载的文件"
  fi
}

# fetch <资产名> <sha256> <完整 URL>:下载到缓存并校验,已存在就只校验
fetch() {
  _asset=$1; _want=$2; _url=$3
  _file="$CACHE/$_asset"
  if [ ! -f "$_file" ]; then
    info "下载 $_asset"
    if command -v curl >/dev/null 2>&1; then
      curl -fsSL --retry 3 --connect-timeout 20 -o "$_file.part" "$_url" || die "下载失败:$_url"
    elif command -v wget >/dev/null 2>&1; then
      wget -q -O "$_file.part" "$_url" || die "下载失败:$_url"
    else
      die "找不到 curl / wget,没法下载 $_url"
    fi
    mv "$_file.part" "$_file"
  fi
  _got=$(sha256_of "$_file")
  [ "$_got" = "$_want" ] || {
    rm -f "$_file"
    die "$_asset 的 sha256 是 $_got,期望是 $_want(已删掉这个文件,请核对来源)"
  }
}

# unpack <资产名> <顶层目录名>:解到缓存里的 src/,已经解过就跳过
unpack() {
  _asset=$1; _top=$2
  _dir="$CACHE/src/$_top"
  if [ ! -d "$_dir" ]; then
    info "解包 $_asset"
    mkdir -p "$CACHE/src"
    rm -rf "$CACHE/src/.unpack"
    mkdir -p "$CACHE/src/.unpack"
    case "$_asset" in
      *.tar.gz|*.tgz) tar xzf "$CACHE/$_asset" -C "$CACHE/src/.unpack" || die "解包 $_asset 失败" ;;
      *.tar.xz)       tar xJf "$CACHE/$_asset" -C "$CACHE/src/.unpack" || die "解包 $_asset 失败" ;;
      *)              die "不认识的压缩格式:$_asset" ;;
    esac
    [ -d "$CACHE/src/.unpack/$_top" ] || die "$_asset 里没有顶层目录 $_top(源码包结构变了?)"
    mv "$CACHE/src/.unpack/$_top" "$_dir"
    rmdir "$CACHE/src/.unpack" 2>/dev/null || true
  fi
  printf '%s\n' "$_dir"
}

# prepare_singbox_tree:从自有固定 Release 下载官方源码 → 校验 → 用
# scripts/kernels/sing-box/prepare-source.sh 重放补丁集 → 放全局 SRC。
# 工作目录结构与原来一致:CACHE/src/<官方顶层目录>,build-geodata 的源码兜底仍能找到。
prepare_singbox_tree() {
  [ -n "${SINGBOX_UPSTREAM_URL:-}" ] || die "resolve 未给出 SINGBOX_UPSTREAM_URL"
  [ -n "${SINGBOX_UPSTREAM_ASSET:-}" ] || die "resolve 未给出 SINGBOX_UPSTREAM_ASSET"
  [ -n "${SINGBOX_UPSTREAM_TOP:-}" ] || die "resolve 未给出 SINGBOX_UPSTREAM_TOP"
  [ -n "${SINGBOX_UPSTREAM_SHA256:-}" ] || die "resolve 未给出 SINGBOX_UPSTREAM_SHA256"
  fetch "$SINGBOX_UPSTREAM_ASSET" "$SINGBOX_UPSTREAM_SHA256" "$SINGBOX_UPSTREAM_URL"
  _dir="$CACHE/src/$SINGBOX_UPSTREAM_TOP"
  if [ ! -d "$_dir" ]; then
    info "重放 sing-box 官方源码 + 补丁集"
    mkdir -p "$CACHE/src"
    _marker="$CACHE/.prepare-singbox.path"
    _work_marker="$CACHE/.prepare-singbox.work"
    rm -f "$_marker" "$_work_marker"
    (
      set -eu
      hotfix_dir="$REPO/scripts/kernels/sing-box"
      hotfix_go="${OPENBOX_GO_BINARY:-go}"
      OPENBOX_SINGBOX_SOURCE_ARCHIVE="$CACHE/$SINGBOX_UPSTREAM_ASSET"
      export OPENBOX_SINGBOX_SOURCE_ARCHIVE
      . "$hotfix_dir/versions.sh"
      [ "$SINGBOX_VERSION" = "$SINGBOX_BUILD_VERSION" ] || {
        echo "[build-kernels] versions.sh 版本 $SINGBOX_VERSION 与锁 $SINGBOX_BUILD_VERSION 不一致" >&2
        exit 1
      }
      [ "$SINGBOX_SOURCE_SHA256" = "$SINGBOX_UPSTREAM_SHA256" ] || {
        echo "[build-kernels] versions.sh 官方源 SHA 与锁不一致" >&2
        exit 1
      }
      export SINGBOX_SOURCE_SHA256 SINGBOX_BUILD_TAGS
      . "$hotfix_dir/prepare-source.sh"
      printf '%s\n' "$hotfix_src" > "$_marker"
      printf '%s\n' "$hotfix_work" > "$_work_marker"
    ) >&2 || die "sing-box 补丁集重放失败"
    _prepared=$(sed -n '1p' "$_marker")
    [ -d "$_prepared" ] || die "sing-box 重放未产出源码树"
    mv "$_prepared" "$_dir" || die "移动重放源码树失败: $_prepared"
    _work=$(sed -n '1p' "$_work_marker" 2>/dev/null || true)
    if [ -n "$_work" ] && [ -d "$_work" ]; then rm -rf "$_work" 2>/dev/null || true; fi
    rm -f "$_marker" "$_work_marker" 2>/dev/null || true
  fi
  SRC="$_dir"
  SB_UPSTREAM_SHA="$SINGBOX_UPSTREAM_SHA256"
  [ -f "$SRC/go.mod" ] || die "$SRC 里没有 go.mod(重放结果不对?)"
}

# reuse_kernel <名字>:缓存里有同一指纹的产物就直接用,返回 0 表示不用编了。
# 拷之前按它自己的 BUILD-INFO 校验 sha256:缓存可能被别的东西写过,
# 也可能在 CI 的 cache 里被截断,校验不过就当没命中。
reuse_kernel() {
  if [ "${OPENBOX_KERNEL_FORCE:-0}" = "1" ]; then return 1; fi
  _fp=$(kernel_fp "$1")
  if [ -z "$_fp" ]; then return 1; fi
  _dir="$OUT_CACHE_ROOT/$1-$_fp"
  [ -s "$_dir/$1" ] || return 1
  [ -f "$_dir/$1.BUILD-INFO.json" ] || return 1
  _want=$(sed -n 's/.*"binary_sha256": *"\([0-9a-f]*\)".*/\1/p' "$_dir/$1.BUILD-INFO.json")
  [ -n "$_want" ] || return 1
  [ "$(sha256_of "$_dir/$1")" = "$_want" ] || return 1
  cp "$_dir/$1" "$OUT/$1" || return 1
  cp "$_dir/$1.BUILD-INFO.json" "$OUT/" || return 1
  chmod 0755 "$OUT/$1"
  info "复用缓存里的 $1(指纹 $_fp),不重编"
  return 0
}

# save_kernel <名字>:把刚编好的产物存进缓存。存不进去只提示,不影响本次发布。
save_kernel() {
  _fp=$(kernel_fp "$1")
  [ -n "$_fp" ] || return 0
  _dir="$OUT_CACHE_ROOT/$1-$_fp"
  mkdir -p "$_dir" 2>/dev/null || return 0
  cp "$OUT/$1" "$_dir/$1" 2>/dev/null || return 0
  cp "$OUT/$1.BUILD-INFO.json" "$_dir/" 2>/dev/null || return 0
  return 0
}

# prepare_mihomo_tree:官方源码包 + scripts/kernels/mihomo/prepare-source.sh
# (主模块 overlay/patch + deps 五个分叉 overlay/patch),产出完整可编译树到 CACHE/src/<top>。
prepare_mihomo_tree() {
  [ -n "${MIHOMO_UPSTREAM_URL:-}" ] || die "resolve 未给出 MIHOMO_UPSTREAM_URL"
  [ -n "${MIHOMO_UPSTREAM_ASSET:-}" ] || die "resolve 未给出 MIHOMO_UPSTREAM_ASSET"
  [ -n "${MIHOMO_UPSTREAM_TOP:-}" ] || die "resolve 未给出 MIHOMO_UPSTREAM_TOP"
  [ -n "${MIHOMO_UPSTREAM_SHA256:-}" ] || die "resolve 未给出 MIHOMO_UPSTREAM_SHA256"
  fetch "$MIHOMO_UPSTREAM_ASSET" "$MIHOMO_UPSTREAM_SHA256" "$MIHOMO_UPSTREAM_URL"
  _dir="$CACHE/src/$MIHOMO_UPSTREAM_TOP"
  if [ ! -d "$_dir" ]; then
    info "重放 mihomo 官方源码 + 主模块/deps 补丁集"
    mkdir -p "$CACHE/src"
    PYTHON="${PYTHON:-python3}" sh "$REPO/scripts/kernels/mihomo/prepare-source.sh" \
      "$CACHE/$MIHOMO_UPSTREAM_ASSET" "$_dir" "${OPENBOX_GO_BINARY:-go}" >&2 \
      || die "mihomo 补丁集重放失败"
  fi
  SRC="$_dir"
  MH_UPSTREAM_SHA="$MIHOMO_UPSTREAM_SHA256"
  [ -f "$SRC/go.mod" ] || die "$SRC 里没有 go.mod(重放结果不对?)"
  [ -d "$SRC/deps" ] || die "$SRC 里没有 deps/(go.mod 的 replace 指向它,缺了编不过)"
}

# 上游的额外链接参数(release/LDFLAGS):内容是运行时默认值 multipathtcp=0,tlssha1=1 和
# -checklinkname=0(与 badlinkname 标签配套)。不读它,同一份源码编出来的运行时行为就不一样,
# 不只是体积差。
ldflags_extra() {
  [ -f "$1/release/LDFLAGS" ] || die "$1 里没有 release/LDFLAGS(上游用它带运行时默认值)"
  tr -d '\r\n' < "$1/release/LDFLAGS"
}

# 逗号分隔的标签 → JSON 数组字面量
tags_json() {
  _j=""
  for _t in $(printf '%s' "$1" | tr ',' ' '); do
    _j="$_j\"$_t\","
  done
  printf '[%s]' "${_j%,}"
}

# write_build_info <名字> <版本串> <官方资产名> <官方源sha256> <标签> <工具链> <额外ldflags> <源码目录> <upstream_ref> <patchset_sha256> <upstream_repo>
# 产物旁落一份 BUILD-INFO.json。没有它,以后只能靠体积反推「这个内核带哪些标签、是哪个源码编的」。
#
# 独立维护后源码由两层组成:官方上游源码包(自有固定 Release 镜像)+ Open-Box 补丁集;
# upstream_ref / patchset_sha256 与官方源 sha256 一起唯一确定这棵树,补丁集变化也会换指纹。
write_build_info() {
  _name=$1
  _ver=$2
  _asset=$3
  _asset_sha=$4
  _tags=$5
  _tc=$6
  _ldf=$7
  _src=$8
  _upref=${9:-}
  _patchset=${10:-}
  _uprepo=${11:-}
  _rel="${KERNEL_MIRROR_TAG:-${KERNEL_SOURCE_BASE##*/download/}}"
  _bin="$OUT/$_name"
  _sha=$(sha256_of "$_bin")
  _size=$(wc -c < "$_bin" | tr -d ' ')
  _gov=$( ( cd "$_src" && GOTOOLCHAIN="$_tc" go version ) 2>/dev/null || echo unknown )
  cat > "$OUT/$_name.BUILD-INFO.json" <<INFOEOF
{
  "name": "$_name",
  "version": "$_ver",
  "target": "linux-$ARCH",
  "arch": "$ARCH",
  "source": "official-source+patchset-replay",
  "source_repo": "${KERNEL_BACKUP_REPO:-}",
  "upstream_repo": "$_uprepo",
  "source_release": "$_rel",
  "source_asset": "$_asset",
  "source_sha256": "$_asset_sha",
  "upstream_ref": "$_upref",
  "patchset_sha256": "$_patchset",
  "fingerprint": "$(kernel_fp "$_name")",
  "build_tags": $(tags_json "$_tags"),
  "go_toolchain": "$_tc",
  "go_version": "$_gov",
  "cgo_enabled": false,
  "trimpath": true,
  "ldflags_extra": "$_ldf",
  "binary_sha256": "$_sha",
  "binary_size": $_size,
  "built_at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}
INFOEOF
  info "BUILD-INFO: $OUT/$_name.BUILD-INFO.json"
}

build_singbox() {
  if reuse_kernel sing-box; then
    # 复用的必然是**目标架构**的产物。而规则库那一步(build-geodata.sh)要拿一个
    # 「本机能跑」的 sing-box 去跑 `rule-set compile`:
    #   - amd64 任务:x86 runner 直接跑得动那份 amd64 二进制,不需要源码;
    #   - arm64 任务:那份 arm64 二进制在 x86 runner 上 exec format error,脚本会退到
    #     「用内核源码现编一个本机的」——可缓存命中时源码根本没解包,于是直接 die
    #     「找不到可执行的 sing-box,也没有可用的内核源码」。
    # 表现就是同一份代码 amd64 绿、arm64 红,唯一差异是「这份二进制能不能在这台机器上执行」。
    # 所以这里试跑一次(不是看权限位),跑不了就把源码解出来:只解包、不编译,
    # 把「编一个本机版」留给规则库那一步(它编一次就缓存到 geodata 缓存目录里复用)。
    if ! "$OUT/sing-box" version >/dev/null 2>&1; then
      info "复用的 sing-box($ARCH)在这台机器上跑不了,解一份源码给规则库编译用"
      prepare_singbox_tree
    fi
    return 0
  fi
  [ -n "${SINGBOX_BUILD_TAGS:-}" ] || die "versions.env 里没写 SINGBOX_BUILD_TAGS"
  prepare_singbox_tree
  [ -f "$SRC/go.mod" ] || die "$SRC 里没有 go.mod"
  # 标签不读源码包的 DEFAULT_BUILD_TAGS_OTHERS:那是 sing-box 全平台发布用的全量清单,
  # 会多编 acme / tailscale / openvpn 等八项,体积从 44.3 MiB 顶到 75 MiB 量级。
  _ldf=$(ldflags_extra "$SRC")
  info "编 sing-box $SINGBOX_BUILD_VERSION($ARCH,$SINGBOX_GO_TOOLCHAIN,官方源 $SINGBOX_UPSTREAM_ASSET)"
  (
    cd "$SRC" || exit 1
    export CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" GOTOOLCHAIN="$SINGBOX_GO_TOOLCHAIN"
    # 指令集按目标架构注入,两个都设会被 go 忽略一个,但别让 go version -m 的输出和断言对不上
    if [ "$ARCH" = amd64 ]; then export GOAMD64="${GOAMD64_LEVEL:-v1}"; else export GOARM64="${GOARM64_LEVEL:-v8.0}"; fi
    # -buildvcs=false 不是可选项:解压目录一旦落在 git 仓库里(本地构建常见),
    # Go 会把 vcs.revision / vcs.modified 嵌进二进制,同一份源码换个目录编出来就换了哈希。
    # 上游产物里没有这段,加上它才能和上游逐字节一致。
    go build -buildvcs=false -trimpath -tags "$SINGBOX_BUILD_TAGS" \
      -ldflags "-X 'github.com/sagernet/sing-box/constant.Version=$SINGBOX_BUILD_VERSION' $_ldf -s -w -buildid=" \
      -o "$OUT/sing-box" ./cmd/sing-box
  ) || die "sing-box 编译失败"
  [ -s "$OUT/sing-box" ] || die "没有产出 $OUT/sing-box"
  chmod 0755 "$OUT/sing-box"
  write_build_info sing-box "$SINGBOX_BUILD_VERSION" "$SINGBOX_UPSTREAM_ASSET" \
    "${SB_UPSTREAM_SHA:-}" "$SINGBOX_BUILD_TAGS" "$SINGBOX_GO_TOOLCHAIN" "$_ldf" "$SRC" \
    "$SINGBOX_UPSTREAM_REF" "$SINGBOX_PATCHSET_SHA256" "SagerNet/sing-box"
  save_kernel sing-box
}

build_mihomo() {
  if reuse_kernel mihomo; then return 0; fi
  [ -n "${MIHOMO_BUILD_TAGS:-}" ] || die "versions.env 里没写 MIHOMO_BUILD_TAGS"
  prepare_mihomo_tree
  [ -f "$SRC/go.mod" ] || die "$SRC 里没有 go.mod"
  info "编 Mihomo $MIHOMO_BUILD_VERSION($ARCH,$MIHOMO_GO_TOOLCHAIN,官方源 $MIHOMO_UPSTREAM_ASSET)"
  # 与 mihomo 自己的 Makefile 一致:-tags with_gvisor,版本走 constant 包的 -X。
  #
  # 不写 BuildTime:上游的 mihomo 里没有构建时间(只有 2006-01-02T15:04:05Z 这个
  # 格式模板),传了反而有两个坏处 —— 每次构建哈希都不同(规则库单独升级时没法靠 SHA256
  # 判断内核层有没有被触动),而且跟上游不再逐字节相同。实测:同源码 + 同标签 + 同工具链 +
  # -trimpath -buildid= -buildvcs=false + 不写 BuildTime,编出来的 linux/amd64 与上游 sha256 完全一致。
  (
    cd "$SRC" || exit 1
    export CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" GOTOOLCHAIN="$MIHOMO_GO_TOOLCHAIN"
    if [ "$ARCH" = amd64 ]; then export GOAMD64="${GOAMD64_LEVEL:-v1}"; else export GOARM64="${GOARM64_LEVEL:-v8.0}"; fi
    go build -buildvcs=false -tags "$MIHOMO_BUILD_TAGS" -trimpath \
      -ldflags "-X 'github.com/metacubex/mihomo/constant.Version=$MIHOMO_BUILD_VERSION' -w -s -buildid=" \
      -o "$OUT/mihomo" .
  ) || die "Mihomo 编译失败"
  [ -s "$OUT/mihomo" ] || die "没有产出 $OUT/mihomo"
  chmod 0755 "$OUT/mihomo"
  write_build_info mihomo "$MIHOMO_BUILD_VERSION" "$MIHOMO_UPSTREAM_ASSET" \
    "${MH_UPSTREAM_SHA:-}" "$MIHOMO_BUILD_TAGS" "$MIHOMO_GO_TOOLCHAIN" "" "$SRC" \
    "$MIHOMO_UPSTREAM_REF" "$MIHOMO_PATCHSET_SHA256" "MetaCubeX/mihomo"
  save_kernel mihomo
}

case "$WHICH" in
  sing-box) build_singbox ;;
  mihomo) build_mihomo ;;
  all) build_singbox; build_mihomo ;;
esac

info "完成:$OUT"
