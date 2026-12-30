#!/bin/sh
# 摆好一个架构的安装目录并打成发布包(M6 第三节 / 第六节 e)。
#
# 用法: sh backend/packaging/build-package.sh <amd64|arm64> <outdir> [选项]
#   --version <版本号>    发布版本号,默认 v1.1.0-local(正式发布由工作流显式给,形如 v1.1.501)
#   --panel-dist <目录>   面板构建产物,默认 <仓库>/panel/dist(要事先 pnpm build)
#   --geodata <目录>      随包规则库(里面是 <分类名>.srs);给了就用它,不再自己编
#   --geodata-build       自动下载规则库开源源码,把其中全部分类编译成 .srs 再随包(INCLUDE_GEODATA=1 时用这个)
#   --skip-kernels        不编内核(本地冒烟用:包里没有 bin/sing-box / bin/mihomo)
#   --keep-staging        保留暂存目录,便于检查摆得对不对
#
# 规则库:versions.env 的 INCLUDE_GEODATA=1 时,既没编也没传会直接失败——以前是静默跳过,
# 于是「开关打开了包还是不带规则库」(真机踩过:装完 geodata/ 空的,国内直连等分流不生效)。
#
# 产出:<outdir>/openbox-<版本>-linux-<架构>.tar.gz、SHA256SUMS,以及 OpenWrt 离线包
# open-box-<版本>-openwrt-<x64|arm64>.{ipk,apk} 与各自的 .sha256。
#
# 目录布局跟 /opt/open-box 走(见 scripts/install.sh)。包里的 openwrt/ 与 debian/
# 是同步来的上游脚本(内核服务、LuCI、安装辅助),install.sh 从包里取它们;我们自己的后端服务脚本
# 在 service/ 下,install.sh 按平台挑一个装。
set -eu

die() { echo "[build-package] 错误:$*" >&2; exit 1; }
info() { echo "[build-package] $*" >&2; }

[ "$#" -ge 2 ] || die "用法: $0 <amd64|arm64> <outdir> [--version vX] [--panel-dist DIR] [--geodata DIR] [--skip-kernels] [--keep-staging]"

case "$1" in
  amd64|x64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) die "不支持的架构:$1(只认 amd64 / arm64)" ;;
esac
OUT_ARG=$2
shift 2

VERSION=""
PANEL_DIST=""
GEODATA_DIR=""
GEODATA_BUILD=0
SKIP_KERNELS=0
KEEP_STAGING=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --version) [ "$#" -ge 2 ] || die "--version 后面要跟版本号"; VERSION=$2; shift 2 ;;
    --panel-dist) [ "$#" -ge 2 ] || die "--panel-dist 后面要跟目录"; PANEL_DIST=$2; shift 2 ;;
    --geodata) [ "$#" -ge 2 ] || die "--geodata 后面要跟目录"; GEODATA_DIR=$2; shift 2 ;;
    --geodata-build) GEODATA_BUILD=1; shift ;;
    --skip-kernels) SKIP_KERNELS=1; shift ;;
    --keep-staging) KEEP_STAGING=1; shift ;;
    *) die "不认识的参数:$1" ;;
  esac
done

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH= cd -- "$HERE/../.." && pwd)
# shellcheck source=/dev/null
. "$HERE/versions.env"

# 内核版本/资产名/哈希从 kernels.lock.json 基线锁离线读取(见 resolve-kernel-release.sh),
# versions.env 里不再钉。解析一次后 export 下去:build-kernels.sh 和 build-geodata.sh 直接复用,
# 不会各算一遍 —— 也就不会出现「两个子任务解析到不同版本」。
# shellcheck disable=SC2086
_kv=$(sh "$HERE/resolve-kernel-release.sh" ${KERNEL_SOURCE_TAG:+--tag "$KERNEL_SOURCE_TAG"}) \
  || die "解析内核版本失败(先按 SOP 把新版备份到 $KERNEL_BACKUP_REPO?)"
eval "$_kv"
KERNEL_RESOLVED=1
export KERNEL_RESOLVED OPENBOX_UPSTREAM KERNEL_SOURCE_TAG KERNEL_SOURCE_BASE KERNEL_MIRROR_TAG KERNEL_MIRROR_BASE \
  SINGBOX_VERSION SINGBOX_PATCH SINGBOX_BUILD_VERSION \
  SINGBOX_UPSTREAM_REF SINGBOX_UPSTREAM_ASSET SINGBOX_UPSTREAM_URL SINGBOX_UPSTREAM_TOP SINGBOX_UPSTREAM_SHA256 SINGBOX_PATCHSET_SHA256 \
  SINGBOX_SOURCE_ASSET SINGBOX_SOURCE_TOP SINGBOX_SOURCE_SHA256 \
  MIHOMO_VERSION MIHOMO_PATCH MIHOMO_BUILD_VERSION \
  MIHOMO_UPSTREAM_REF MIHOMO_UPSTREAM_ASSET MIHOMO_UPSTREAM_URL MIHOMO_UPSTREAM_TOP MIHOMO_UPSTREAM_SHA256 MIHOMO_PATCHSET_SHA256 \
  MIHOMO_SOURCE_ASSET MIHOMO_SOURCE_TOP MIHOMO_SOURCE_SHA256

VERSION="${VERSION:-v1.1.0-local}"
PANEL_DIST="${PANEL_DIST:-$REPO/panel/dist}"

command -v go >/dev/null 2>&1 || die "找不到 go"
[ -d "$PANEL_DIST" ] || die "找不到面板构建产物 $PANEL_DIST(先在 panel/ 里 pnpm build)"
[ -f "$PANEL_DIST/index.html" ] || die "$PANEL_DIST 里没有 index.html,不像是 panel/dist"

mkdir -p "$OUT_ARG"
OUT=$(CDPATH= cd -- "$OUT_ARG" && pwd)
TOP="openbox-$VERSION-linux-$ARCH"
STAGE="$OUT/.staging-$ARCH/$TOP"
# 上一次没清干净的暂存目录:直接删掉重建,免得把旧文件打进包
( cd "$OUT" && rm -rf ".staging-$ARCH" )
mkdir -p "$STAGE/bin"

BUILT_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
# Docker 离线镜像构建脚本（对齐上游 526）会校验包内 sourceCommit；CI 用 GITHUB_SHA，
# 本地构建回退到当前 Git HEAD。写入前统一校验 40 位十六进制，避免发出无法追踪来源的包。
SOURCE_COMMIT="${GITHUB_SHA:-}"
if [ -z "$SOURCE_COMMIT" ]; then
  SOURCE_COMMIT=$(git -C "$REPO" rev-parse --verify HEAD 2>/dev/null || true)
fi
case "$SOURCE_COMMIT" in
  *[!0-9a-f]*|'') die "无法确定源码提交号（需要 40 位十六进制 GITHUB_SHA 或当前 Git HEAD）" ;;
esac
[ "${#SOURCE_COMMIT}" -eq 40 ] || die "源码提交号长度不是 40：$SOURCE_COMMIT"

info "编后端($ARCH,$VERSION)"
( cd "$REPO/backend" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION -X main.builtAt=$BUILT_AT" \
      -o "$STAGE/bin/openbox-panel" ./cmd/openbox-backend ) || die "后端编译失败"

info "编 openbox-core"
sh "$HERE/build-core.sh" "$ARCH" "$STAGE/bin" >&2 || die "openbox-core 编译失败"

if [ "$SKIP_KERNELS" = 1 ]; then
  info "跳过内核(--skip-kernels)"
else
  info "编内核(sing-box + Mihomo)"
  sh "$HERE/build-kernels.sh" "$ARCH" "$STAGE/bin" all >&2 || die "内核编译失败"
fi

info "放面板"
mkdir -p "$STAGE/panel"
cp -R "$PANEL_DIST" "$STAGE/panel/dist" || die "复制面板失败"

info "放同步来的 openwrt / debian"
for d in openwrt debian; do
  [ -d "$REPO/$d" ] || die "仓库里没有 $d 目录"
  cp -R "$REPO/$d" "$STAGE/$d" || die "复制 $d 失败"
done

# 卸载与在线更新脚本:LuCI 兜底页的「卸载」按钮调 /opt/open-box/uninstall.sh,
# 更新走 /opt/open-box/update.sh —— 两个都得随包铺下去,否则装完这两个入口都是死的。
for f in uninstall.sh update.sh; do
  [ -f "$REPO/scripts/$f" ] || die "仓库里没有 scripts/$f"
  cp "$REPO/scripts/$f" "$STAGE/$f" || die "复制 $f 失败"
done

# meta.json 与包根 BUILD-INFO.json 放到规则库之后写(见下面「规则库用的提交号」一段):
# 里面要填这次**实际**用的规则库提交号,而它是 build-geodata.sh 现取/现编时才确定的。

# 面板的服务脚本不再单独放:直接用随包同步来的上游原件
# (openwrt/initd/openbox-panel、debian/systemd/openbox-panel.service、debian/bin/openbox-panel-run)。
# 前提是二进制叫 bin/openbox-panel(与上游同名),后端的 serve 子命令认上游那套环境变量。

# 规则库:INCLUDE_GEODATA=1 时必须真的带上,不能再「没给就静默跳过」。
# 这里以前是 if/else,不传 --geodata 就只打一行 info 继续打包——于是 INCLUDE_GEODATA
# 改成 1 也照样发出不含规则库的包,装机后 geodata/ 是空的(真机踩过)。
if [ "$GEODATA_BUILD" = 1 ] && [ -z "$GEODATA_DIR" ]; then
  [ "$SKIP_KERNELS" = 1 ] && die "--geodata-build 需要 sing-box 来编译规则集,不能与 --skip-kernels 同用"
  # 编到暂存目录外面:不参与 manifest 的文件清单,只作为 --geodata 的输入
  GEODATA_DIR="$OUT/.staging-$ARCH/geodata-srs"
  info "编随包规则库(源码包里的全部分类)"
  sh "$HERE/build-geodata.sh" "$ARCH" "$GEODATA_DIR" "$STAGE/bin" >&2 || die "编规则库失败"
fi

# 规则库清单里的 date(RFC3339,取构建当天 UTC 零点);manifest.json 与 release manifest 共用这一个值。
GEO_DATE="${GEODATA_DATE:-$(date -u +%Y-%m-%d)}"
if [ -n "$GEODATA_DIR" ]; then
  [ -d "$GEODATA_DIR" ] || die "找不到规则库目录 $GEODATA_DIR"
  info "放规则库(526 布局:geodata.tar.gz + manifest.json)"
  # 不再散着拷 .srs:geodatapack 现数 sha256、造 manifest.json、打 geodata.tar.gz 并带 SOURCE.txt / LICENSE。
  ( cd "$REPO/backend" && go run ./packaging/geodatapack -dir "$GEODATA_DIR"       -layout "$STAGE/panel/server/resources/geodata" -date "$GEO_DATE" ) || die "规则库打包失败"
elif [ "$INCLUDE_GEODATA" = 1 ]; then
  # 版本表说要带,构建又没给:这是配置错误,发出去就是「装完缺功能」,当场停下
  die "versions.env 里 INCLUDE_GEODATA=1,但这次打包没编也没传规则库。
     加 --geodata-build(推荐,自动下载并编译),或用 --geodata <目录> 指定已编好的 .srs 目录。"
else
  info "不随包规则库(INCLUDE_GEODATA=0)"
fi

# ---- 规则库用的提交号 ----
# build-geodata.sh 把这次**实际**用的提交号写在 <geodata>/REF 里(没钉住时它是运行时现取的
# 最新提交,不是 versions.env 里的空值)。manifest 的 geodata 版本、meta.json、BUILD-INFO
# 都读这个值 —— 三处各写各的,发布说明和实际内容就会对不上。
GEO_REF="${GEODATA_REF:-}"
if [ -n "$GEODATA_DIR" ] && [ -f "$GEODATA_DIR/REF" ]; then
  GEO_REF=$(tr -d '\r\n' < "$GEODATA_DIR/REF")
fi

# meta.json:LuCI 页面按它显示版本号,安装脚本也读它。官方的包里有这个文件,
# 字段照官方写(arch 用官方的 x64 / arm64 口径,不是 amd64)。
# 之前漏了这一步,包能造出来但 CI 的「包内必备文件」校验会拦下;真装上则是
# LuCI 显示「未安装」、卸载入口找不到脚本。
ARCH_META="$ARCH"
[ "$ARCH" = "amd64" ] && ARCH_META="x64"
cat > "$STAGE/meta.json" <<METAEOF
{
  "version": "$VERSION",
  "singboxVersion": "${SINGBOX_BUILD_VERSION:-}",
  "mihomoVersion": "${MIHOMO_BUILD_VERSION:-}",
  "panelRuntime": "go-static",
  "arch": "$ARCH_META",
  "builtAt": "$BUILT_AT",
  "sourceCommit": "$SOURCE_COMMIT",
  "geoVersion": "${GEO_REF}"
}
METAEOF

# 包根 BUILD-INFO.json:这个包由哪些层拼的(第三节、第七节第 2 条)。
# 每份内核旁边还有自己的 <名字>.BUILD-INFO.json,记「这个二进制怎么来的」(源码包/标签/
# 工具链/指纹);这份记整包:两个内核 + 规则库 + 面板,出问题时先看它,
# 再按指纹回退到上一个成功产物。
if [ -n "$GEODATA_DIR" ] && [ -f "$GEODATA_DIR/COUNTS" ]; then
  python3 "$HERE/write-build-info.py" \
    --stage "$STAGE" --version "$VERSION" --arch "$ARCH" --built-at "$BUILT_AT" \
    --upstream "$OPENBOX_UPSTREAM" --geodata-ref "$GEO_REF" \
    --kernel-repo "$KERNEL_BACKUP_REPO" --kernel-upstream-repo "SagerNet/sing-box / MetaCubeX/mihomo" \
    --kernel-release "v0.1.$OPENBOX_UPSTREAM" \
    --geodata-counts "$GEODATA_DIR/COUNTS" \
    || die "写 BUILD-INFO.json 失败"
else
  python3 "$HERE/write-build-info.py" \
    --stage "$STAGE" --version "$VERSION" --arch "$ARCH" --built-at "$BUILT_AT" \
    --upstream "$OPENBOX_UPSTREAM" --geodata-ref "$GEO_REF" \
    --kernel-repo "$KERNEL_BACKUP_REPO" --kernel-upstream-repo "SagerNet/sing-box / MetaCubeX/mihomo" \
    --kernel-release "v0.1.$OPENBOX_UPSTREAM" \
    || die "写 BUILD-INFO.json 失败"
fi

# 清掉 macOS 的垃圾文件:同步来的目录里偶尔带 .DS_Store,不能进包。
# 用相对路径(cd 到暂存目录里再删):本机沙箱的删除保护会拦带盘符的路径。
( cd "$STAGE" && find . -name '.DS_Store' -delete 2>/dev/null || true )

# 发布包行尾门禁:脚本 / openwrt / debian 里出现 CR 就直接失败。
# Windows 上编辑过的脚本在路由器上会报 "set: illegal option -",不能带进包。
info "检查暂存目录脚本行尾(LF)"
sh "$REPO/scripts/check-package-lf.sh" "$STAGE" || die "暂存目录行尾检查失败,拒绝打包"
# 权限表:openwrt/ debian/ 是同步来的,权限以 git 记的为准(100755 → 0755,其余 0644);
# 我们自己的文件按「该执行的 0755、其余 0644」。不读磁盘权限:Windows 上 chmod 是空操作。
MODES="$OUT/.staging-$ARCH/modes.txt"
{
  echo "# 由 build-package.sh 生成:git 里记的权限 + 我们自己的文件"
  ( cd "$REPO" && git ls-files -s openwrt debian ) | while read -r mode _ _ path; do
    case "$mode" in
      100755) echo "0755 $path" ;;
      *) echo "0644 $path" ;;
    esac
  done
  for f in $( cd "$STAGE" && find bin -type f ); do
    case "$f" in
      bin/core-build.json|bin/*.BUILD-INFO.json) echo "0644 $f" ;;
      *) echo "0755 $f" ;;
    esac
  done
} > "$MODES"

info "写清单并打包"
if [ -n "$GEODATA_DIR" ]; then
  ( cd "$REPO/backend" && go run ./packaging/pack \
      -root "$STAGE" -version "$VERSION" -arch "$ARCH" \
      -upstream "$OPENBOX_UPSTREAM" -out "$OUT" -built-at "$BUILT_AT" -modes "$MODES" \
      -singbox-version "$SINGBOX_BUILD_VERSION" \
      -geodata-version "$GEO_REF" -geodata-date "$GEO_DATE" ) || die "打包失败"
else
  ( cd "$REPO/backend" && go run ./packaging/pack \
      -root "$STAGE" -version "$VERSION" -arch "$ARCH" \
      -upstream "$OPENBOX_UPSTREAM" -out "$OUT" -built-at "$BUILT_AT" -modes "$MODES" \
      -singbox-version "$SINGBOX_BUILD_VERSION" ) || die "打包失败"
fi

info "生成 OpenWrt 离线安装包(.ipk / .apk)"
( cd "$REPO/backend" && go run ./packaging/openwrtpkg \
    -root "$STAGE" -version "$VERSION" -arch "$ARCH" -out "$OUT" \
    -built-at "$BUILT_AT" -modes "$MODES" ) || die "OpenWrt 离线包打包失败"

if [ "$KEEP_STAGING" = 1 ]; then
  info "暂存目录保留在 $STAGE"
else
  ( cd "$OUT" && rm -rf ".staging-$ARCH" )
fi

info "完成:$OUT/openbox-$VERSION-linux-$ARCH.tar.gz + OpenWrt .ipk/.apk"
ls -l "$OUT"/*.tar.gz "$OUT"/*.ipk "$OUT"/*.apk "$OUT"/*.sha256 "$OUT"/SHA256SUMS 2>/dev/null >&2 || true
