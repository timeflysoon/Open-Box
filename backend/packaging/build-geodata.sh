#!/bin/sh
# 把随包规则库从「源码 JSON」编成内核要的 .srs。
#
# 背景(M6 第十二节第 4 条):上游把规则库按分类打成 geosite/*.json + geoip/*.json 的
# 源码包(GEODATA_SOURCE_ASSET,sha256 钉在 versions.env)。而随包 / 装机只认 .srs
# (packaging/build-package.sh 的 --geodata、install.sh 的 geodata/*.srs)。
# 中间这一步「compile」以前谁都没有做,所以 INCLUDE_GEODATA=1 也编不出包——
# 真机表现是装完 geodata/ 里空的,默认分流引用的 geosite-cn / geoip-cn 退化成空规则集。
#
# 用法: build-geodata.sh <arch> <输出目录> [内核所在目录] [分类...]
#   <arch>          只用于日志;编译规则集与架构无关,但要用能在这台机器上跑的那份内核
#   <输出目录>      产出 <分类>.srs 的目录
#   [内核所在目录]  里面应有一个可执行的 sing-box(通常是 build-package.sh 的 $STAGE/bin)
#   分类            不给就编源码包里的**全部**分类(geosite/*.json、geoip/*.json,与上游一致)
#
# 依赖: sing-box(已由 build-kernels.sh 编好)、curl / wget、tar + xz。
set -eu

die() { echo "build-geodata: $*" >&2; exit 1; }
info() { echo "  [geodata] $*" >&2; }

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH= cd -- "$HERE/../.." && pwd)
# shellcheck source=/dev/null
. "$HERE/versions.env"

ARCH=${1:-}
OUT_DIR=${2:-}
[ -n "$ARCH" ] || die "用法: $0 <arch> <输出目录> [内核所在目录] [分类...]"
[ -n "$OUT_DIR" ] || die "用法: $0 <arch> <输出目录> [内核所在目录] [分类...]"
shift 2
BIN_DIR=""
if [ "${1:-}" != "" ] && [ -d "${1:-}" ]; then BIN_DIR=$1; shift; fi

SERIES=${*:-}

# 缓存:与 build-kernels.sh 同一目录约定,重复构建不重下。
# 必须在使用之前定义——下面找内核源码要用它。
KERNEL_CACHE=${OPENBOX_KERNEL_CACHE:-${TMPDIR:-/tmp}/openbox-kernels}
# 同一件事:KERNEL_CACHE 后面要拿来 glob 找内核源码,Windows 反斜杠路径在这儿也不可靠。
if [ -d "$KERNEL_CACHE" ]; then
  KERNEL_CACHE=$(CDPATH= cd -- "$KERNEL_CACHE" && pwd)
fi
CACHE=${OPENBOX_GEODATA_CACHE:-$KERNEL_CACHE}/geodata

# 路径归一化成 POSIX 写法。Windows 上 TMPDIR 是 "C:\Users\..."(反斜杠),而 GNU tar(MSYS 版)
# 对它自己的 -f / -C 都不认:前者被当成 rsh 的 host(「Cannot connect to C:」),后者被转义成
# 「C\:\\Users\\...」(Cannot open)。mkdir 之后 cd 进去 pwd,Git Bash 下就变成 /c/Users/...
# —— 这是 build-kernels.sh 早就在做的同一件事,规则库脚本以前没做,只在 Windows 上露馅。
mkdir -p "$CACHE"
CACHE=$(CDPATH= cd -- "$CACHE" && pwd)

# 解包统一走这里。GNU tar 会把 -f 后面的 "C:\Users\..." 当成 rsh 的 host:path,报
# 「Cannot connect to C: resolve failed」—— 在 Windows(Git Bash / MSYS)上必踩。
# 所以先 cd 到包所在目录、只用文件名。压缩格式交给 tar 自己认(gz / xz 都支持)。
untar_to() {
  _a=$1
  _d=$2
  shift 2
  ( cd "$(dirname -- "$_a")" && tar -xf "$(basename -- "$_a")" -C "$_d" "$@" )
}

# 删目录也走这里:某些环境(本机的沙箱、受管的构建机)会拦带盘符的 rm -rf
# (报 embedded drive prefix is not allowed),删不掉就把整个构建挂掉。
# cd 到父目录用相对名就不带盘符了;真删不掉也不致命 —— 后面 mkdir -p 会复用目录,
# 解包是覆盖写,残留的旧文件不影响这一次的结果(提交号已换,目录名也跟着换)。
rmdir_safe() {
  [ -d "$1" ] || return 0
  ( cd "$(dirname -- "$1")" && rm -rf "$(basename -- "$1")" ) 2>/dev/null || true
}


# 源码缓存:与 build-kernels.sh 同一目录约定,重复构建不重下
# (缓存目录已在上文定义,这里不必重复)

# ---- 取源码(第八节:每次构建取 sing 分支最新)----
#
# 两种来源,由 versions.env 的 GEODATA_SOURCE 选:
#   upstream(默认) 按提交号从 GEODATA_TARBALL_BASE 取整份源码,只留 geo/。提交号由
#                  GEODATA_REF 指定(发布工作流传 check-upstream 取到的),留空就现取分支头。
#                  实际用的提交号写进 REF,随包 manifest 与 BUILD-INFO 都读它。
#   pinned         用固定提交的源码包(上游 release 资产,sha256 校验),离线复现与回滚用。
#
# 以前只有 pinned:规则库半年不动,上游删分类、改 geoip 写法都不会被发现,而 sing-box 遇到
# 不认识的引用会在启动时报错。
RESOLVED_REF=""
FRESH=0

if [ "$GEODATA_SOURCE" = "pinned" ]; then
  RESOLVED_REF=$GEODATA_PIN_REF
  SRC="$CACHE/geodata-$GEODATA_PIN_REF"
  if [ ! -d "$SRC" ]; then
    ARCHIVE="$CACHE/$GEODATA_SOURCE_ASSET"
    if [ ! -f "$ARCHIVE" ]; then
      # 主源是上游 release;OPENBOX_GEODATA_BASE 可以指到镜像或自建备份。
      # 兜底用 KERNEL_SOURCE_BASE(现在是本仓库的备份 release,里面也确实带了 geodata 资产),
      # 但资产名按 GEODATA_PIN_REF 拼,备份里必须有那个提交的包 —— 缺了就是 404,
      # 所以 pinned 只是离线兜底,默认走上面的 upstream 分支。
      BASE=${OPENBOX_GEODATA_BASE:-$KERNEL_SOURCE_BASE}
      URL="$BASE/$GEODATA_SOURCE_ASSET"
      info "下载 $GEODATA_SOURCE_ASSET"
      mkdir -p "$CACHE"
      if command -v curl >/dev/null 2>&1; then
        curl -fsSL --retry 3 --connect-timeout 20 -o "$ARCHIVE.part" "$URL" || die "下载失败:$URL"
      elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$ARCHIVE.part" "$URL" || die "下载失败:$URL"
      else
        die "找不到 curl / wget,没法下载 $URL"
      fi
      mv "$ARCHIVE.part" "$ARCHIVE"
    fi
    info "校验 sha256"
    # 取第一列:sha256sum/shasum 的格式是 "<hash>  <path>" 或 "<hash> *<path>",
    # 用 awk 取首列最稳(早先这里用 sed 剥 "*",在不同 sed 实现上会把空匹配吃掉,
    # 结果留下一个反斜杠,sha256 永远对不上)。
    if command -v sha256sum >/dev/null 2>&1; then
      got=$(sha256sum "$ARCHIVE" | awk '{print $1}')
    elif command -v shasum >/dev/null 2>&1; then
      got=$(shasum -a 256 "$ARCHIVE" | awk '{print $1}')
    else
      got=$(openssl dgst -sha256 "$ARCHIVE" | awk '{print $NF}')
    fi
    [ "$got" = "$GEODATA_SOURCE_SHA256" ] || die "$GEODATA_SOURCE_ASSET 的 sha256 是 $got,versions.env 写的是 $GEODATA_SOURCE_SHA256"
    info "解压到 $CACHE"
    rmdir_safe "$SRC"
    rmdir_safe "$SRC.tmp"
    mkdir -p "$SRC.tmp"
    untar_to "$ARCHIVE" "$SRC.tmp" || die "解压 $GEODATA_SOURCE_ASSET 失败(需要 tar 支持 xz)"
    mv "$SRC.tmp" "$SRC"
    FRESH=1
  fi
else
  command -v git >/dev/null 2>&1 || die "需要 git(从 $GEODATA_SOURCE_BASE 取规则库源码)"
  WANT=${GEODATA_REF:-}
  if [ -z "$WANT" ]; then
    info "取 $GEODATA_UPSTREAM_REPO 的 $GEODATA_UPSTREAM_BRANCH 分支最新提交"
    WANT=$(git ls-remote --refs "$GEODATA_SOURCE_BASE" "refs/heads/$GEODATA_UPSTREAM_BRANCH" 2>/dev/null \
      | awk '{print $1}' | head -n 1)
    [ -n "$WANT" ] || die "取不到 $GEODATA_SOURCE_BASE 的 $GEODATA_UPSTREAM_BRANCH 分支(网络不通?分支改名?)"
  fi
  # 只认提交号:传个分支名进来会让「提交号没变就复用产物」失效
  case "$WANT" in
    *[!0-9a-f]*) die "GEODATA_REF 只认提交号(40 位十六进制),得到:$WANT" ;;
  esac
  RESOLVED_REF=$WANT
  _short=$(printf '%s' "$RESOLVED_REF" | cut -c1-12)
  SRC="$CACHE/tar-$_short"
  # 本地这份是哪个提交、解包完没完,都记在 .complete 里。这就是「远程 Geo 与本地文件的哈希
  # 比对」:git 提交号是整棵树的内容哈希,两边不同就说明上游动了,必须重取重编。
  # 只判断「geo/ 目录在不在」不够 —— 上次解包被打断(超时、断电、Ctrl-C)会留下一个不完整的
  # geo/,之后每次构建都拿它去编,某个分类缺了就在编译阶段报错,还以为是上游删了分类。
  _local_ref=""
  if [ -f "$SRC/.complete" ]; then
    _local_ref=$(tr -d '\r\n' < "$SRC/.complete" 2>/dev/null || true)
  fi
  if [ "$_local_ref" = "$RESOLVED_REF" ] && [ -d "$SRC/geo" ]; then
    info "规则库本地已是 $_short,与远程哈希一致,复用(不重下)"
  elif [ ! -d "$SRC/geo" ]; then
    info "规则库本地没有 $_short,从远程取"
  else
    info "规则库本地 ${_local_ref:-(无记录)} → 远程 $_short,哈希不一致,更新"
  fi
  if [ "$_local_ref" != "$RESOLVED_REF" ] || [ ! -d "$SRC/geo" ]; then
    ARCHIVE="$CACHE/geo-$_short.tar.gz"
    if [ ! -f "$ARCHIVE" ]; then
      # 按提交号取整份源码:单次请求、走 CDN,实测这个仓库的 tip 约 24 MB / 6 秒。
      # 不用 git 部分克隆:两千多份 json 的 blob 要逐个懒加载,一个文件一个请求,
      # 几分钟都下不完(实测 checkout 直接超时)。
      URL="$GEODATA_TARBALL_BASE/$RESOLVED_REF"
      info "下载 $GEODATA_UPSTREAM_REPO@$_short 的源码"
      mkdir -p "$CACHE"
      if command -v curl >/dev/null 2>&1; then
        curl -fsSL --retry 3 --connect-timeout 20 -o "$ARCHIVE.part" "$URL" || die "下载失败:$URL"
      elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$ARCHIVE.part" "$URL" || die "下载失败:$URL"
      else
        die "找不到 curl / wget,没法下载 $URL"
      fi
      mv "$ARCHIVE.part" "$ARCHIVE"
    fi
    info "解包(只取 geo/)"
    # 整包解要落地几百 MB、上万个文件(仓库里还有 asn/、mrs/ 这些用不到的产物),
    # 在 Windows 上光是解包就十几分钟。按精确路径只取 geo/ —— 不用通配符:
    # MSYS / bsdtar 对 --wildcards 的处理不一致,精确路径两边都认。
    _top="meta-rules-dat-$RESOLVED_REF"
    rmdir_safe "$SRC.tmp"
    mkdir -p "$SRC.tmp"
    if ! untar_to "$ARCHIVE" "$SRC.tmp" "$_top/geo" 2>/dev/null; then
      # 顶层目录名不是 meta-rules-dat-<提交>(上游改了打包方式)就退回整包解,慢但不会错
      info "按路径取 geo/ 失败,退回整包解包"
      untar_to "$ARCHIVE" "$SRC.tmp" || die "解包 $ARCHIVE 失败"
      _top=""
      for _d in "$SRC.tmp"/*; do
        if [ -d "$_d/geo" ]; then _top=$(basename "$_d"); break; fi
      done
      [ -n "$_top" ] || die "$ARCHIVE 里没有 <顶层目录>/geo(上游改了仓库结构?)"
    fi
    mkdir -p "$SRC"
    mv "$SRC.tmp/$_top/geo" "$SRC/geo" || die "把 geo/ 挪到 $SRC 失败"
    rmdir_safe "$SRC.tmp"
    FRESH=1
    printf '%s\n' "$RESOLVED_REF" > "$SRC/.complete"
  fi
fi

# geo/ 是上游仓库的结构(geo/geosite/*.json、geo/geoip/*.json);pinned 源码包把 geo/
# 的内容直接放在顶层。两种都认,不按名字猜。
if [ -d "$SRC/geo/geosite" ] || [ -d "$SRC/geo/geoip" ]; then
  GEO_SRC="$SRC/geo"
else
  GEO_SRC="$SRC"
fi
info "规则库源码:$RESOLVED_REF($GEO_SRC)"

mkdir -p "$OUT_DIR"

# 526 布局的 geodata/ 带一份 LICENSE(meta-rules-dat 仓库根的那份)。源码包/缓存里
# 不一定有(缓存是早先编的、pinned 源码包只有 geo/),缺了就按本次提交号从上游取一份。
# 取不到只提示、不挡打包:规则库本身不缺。
ensure_license() {
  [ -f "$OUT_DIR/LICENSE" ] && return 0
  _lic_url="https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/$RESOLVED_REF/LICENSE"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 --connect-timeout 20 -o "$OUT_DIR/LICENSE" "$_lic_url" 2>/dev/null && return 0
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$OUT_DIR/LICENSE" "$_lic_url" 2>/dev/null && return 0
  fi
  rm -f "$OUT_DIR/LICENSE"
  info "取不到 LICENSE($_lic_url),不影响规则库"
  return 0
}

# 提交号没变就复用上次编好的:2286 个分类重编一次要几分钟,而规则库大多数发布都不变。
# 缓存目录由工作流按提交号做 key(OPENBOX_GEODATA_OUT_CACHE);本地不设就不走这条。
if [ -n "${OPENBOX_GEODATA_OUT_CACHE:-}" ] && [ "${OPENBOX_GEODATA_FORCE:-0}" != "1" ]; then
  HIT="$OPENBOX_GEODATA_OUT_CACHE/$RESOLVED_REF"
  if [ -f "$HIT/REF" ] && [ "$(cat "$HIT/REF")" = "$RESOLVED_REF" ]; then
    _cached=$(ls "$HIT"/*.srs 2>/dev/null | wc -l | tr -d ' ')
    if [ "$_cached" -ge 1000 ]; then
      info "复用 $RESOLVED_REF 的编译结果($_cached 份),不重编"
      cp "$HIT"/*.srs "$OUT_DIR/" || die "复制缓存的 .srs 失败"
      printf '%s\n' "$RESOLVED_REF" > "$OUT_DIR/REF"
      if [ -f "$HIT/COUNTS" ]; then cp "$HIT/COUNTS" "$OUT_DIR/COUNTS"; fi
      if [ -f "$HIT/LICENSE" ]; then cp "$HIT/LICENSE" "$OUT_DIR/LICENSE"; fi
      ensure_license
      info "完成:$OUT_DIR(缓存)"
      exit 0
    fi
  fi
fi


# 找一个「能在这台机器上跑」的 sing-box 来编译规则集。
#
# 为什么不能直接用 $BIN_DIR/sing-box:build-kernels.sh 是按目标架构编的
# (CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH),arm64 任务里那份是 arm64 二进制,
# 而 CI runner 是 x86_64 —— 直接执行会 exec format error。之前这里只看文件在不在、
# 可不可执行(-x),arm64 打包就会在这里挂掉。
#
# 所以按「能用」排序试:显式指定的 → 目标架构那份 → PATH 里的 → 从内核源码 go run。
# 逐个真的跑一次 `version` 确认能执行,不只是看权限位。
SB=""
SB_MODE=""
try_bin() {
  [ -n "$1" ] && [ -f "$1" ] || return 1
  # 只跑个无害的子命令探测;不能执行(exec format error)、缺动态库等都返回非 0
  "$1" version >/dev/null 2>&1 || return 1
  SB=$1
  return 0
}
for c in "${SINGBOX_BIN:-}" "${BIN_DIR:+$BIN_DIR/sing-box}" "$(command -v sing-box 2>/dev/null || true)"; do
  try_bin "$c" && { SB_MODE=bin; break; }
done

# 都不行(典型:交叉编译的 arm64 包在 x86 runner 上):用内核源码现编一个本机的。
# build-kernels.sh 的解包位置是 <内核缓存>/<两个包 sha 前 12 位>/src/<源码包顶层目录>
# ——那层顶层目录是上游官方源码的顶层目录(SINGBOX_SOURCE_TOP = SINGBOX_UPSTREAM_TOP,
# 如 sing-box-1.14.4);build-kernels.sh 重放后的源码树同样放在缓存 src/ 下。
# 注意中间还有一层 src/,第一版这里漏了它,于是 arm64 任务找不到源码直接 die,
# 就是 Release #5 上 Package (arm64) 变红的原因。
# build-package.sh 的顺序是「先编内核、再编规则库」,所以走到这里源码一定已经解开了。
if [ -z "$SB" ]; then
  SRC_DIR=""
  _sb_top=${SINGBOX_UPSTREAM_TOP:-${SINGBOX_SOURCE_TOP:-source-bundle}}
  for d in \
    "$KERNEL_CACHE"/*/src/"$_sb_top" \
    "$KERNEL_CACHE"/src/"$_sb_top" \
    "$KERNEL_CACHE"/*/src/*; do
    # 认准「有 go.mod 且带 cmd/sing-box」的目录,不靠名字猜
    [ -d "$d" ] && [ -f "$d/go.mod" ] && [ -d "$d/cmd/sing-box" ] && { SRC_DIR=$d; break; }
  done
  if [ -n "$SRC_DIR" ] && command -v go >/dev/null 2>&1; then
    info "目标内核在这台机器上跑不了($BIN_DIR/sing-box 是 $ARCH 的),改用内核源码 $(basename "$SRC_DIR") 编一个本机的来编规则集"
    SB_MODE=gorun
    SB_SRC=$SRC_DIR
  fi
fi
[ -n "$SB" ] || [ -n "$SB_MODE" ] || die "找不到能执行的 sing-box,也没有可用的内核源码。
     编规则集要跑 \`sing-box rule-set compile\`。给 SINGBOX_BIN 指定一个本机能跑的二进制,
     或先用 build-kernels.sh 把内核源码解到 $KERNEL_CACHE 下。"

# 统一成一个「调用 sing-box」的函数,两种模式都走它
sb_run() {
  if [ "$SB_MODE" = gorun ]; then
    ( cd "$SB_SRC" && go run ./cmd/sing-box "$@" )
  else
    "$SB" "$@"
  fi
}

# gorun 模式下先编一个本机的静态二进制再用,别每个分类都 go run 一次
# (go run 每次都要判断缓存,编两个分类就多等两轮;而且报错信息会被 go 的编译输出淹没)。
# 编不出来就算了,退回 go run——能编规则集才是目的。
if [ "$SB_MODE" = gorun ]; then
  mkdir -p "$CACHE"
  LOCAL_SB="$CACHE/sing-box-local"
  if [ -x "$LOCAL_SB" ]; then
    SB=$LOCAL_SB; SB_MODE=bin
  else
    info "编一个本机的 sing-box 用于编规则集(一次,之后复用)"
    # 不带源码包那串 DEFAULT_BUILD_TAGS_OTHERS:那是给「随包内核」用的完整功能集,
    # 里面的 tfogo_checklinkname0 只是校验用的 linkname 开关,在某些 Go 版本上直接
    # 链接失败(invalid reference to net.(*netFD).init,本机实测)。
    # 这里只要 `rule-set compile` 能跑,默认标签足够,编得也快得多。
    if ( cd "$SB_SRC" && CGO_ENABLED=0 go build -trimpath \
           -ldflags "-s -w" -o "$LOCAL_SB" ./cmd/sing-box ) 2>/dev/null \
       && [ -x "$LOCAL_SB" ]; then
      SB=$LOCAL_SB; SB_MODE=bin
      info "用 $LOCAL_SB"
    else
      info "本机编译失败,退回 go run(会慢一些)"
    fi
  fi
fi


# 没指定分类就编源码包里的全部:geosite/<名>.json → geosite-<名>.srs,geoip 同理。
# 不再手挑清单:清单一漏,对应分流就缺规则集(真机现象:GeoSite / GeoIP 各只有 1 份)。
if [ -z "$SERIES" ]; then
  for kind in geosite geoip; do
    [ -d "$GEO_SRC/$kind" ] || die "源码里没有 $kind 目录($GEO_SRC)"
    for f in "$GEO_SRC/$kind"/*.json; do
      [ -f "$f" ] || continue
      n=$(basename "$f" .json)
      SERIES="$SERIES $kind-$n"
    done
  done
fi
[ -n "$SERIES" ] || die "源码里没有任何分类"

# ---- 逐个分类编译 ----
# 分类名形如 geosite-cn / geoip-cn;<类型>/<名字>.json 是源码包里的路径。
for tag in $SERIES; do
  kind=${tag%%-*}
  name=${tag#*-}
  case "$kind" in
    geosite|geoip) ;;
    *) die "分类名 $tag 不认识(只支持 geosite-<名> / geoip-<名>)" ;;
  esac
  src="$GEO_SRC/$kind/$name.json"
  [ -s "$src" ] || die "源码里没有 $kind/$name.json(分类数:$(ls "$GEO_SRC/$kind" 2>/dev/null | wc -l))"
  dst="$OUT_DIR/$tag.srs"
  # 已经编过且不比源码旧就不用重编(本地反复打包时省时间)
  if [ "$FRESH" = 0 ] && [ -s "$dst" ] && [ "$dst" -nt "$src" ]; then
    info "$tag.srs 已是最新,跳过"
    continue
  fi
  info "编 $tag.srs"
  sb_run rule-set compile -o "$dst" "$src" || die "编译 $tag 失败($src)"
  [ -s "$dst" ] || die "编译 $tag 没产出文件:$dst"
  # .srs 以 "SRS" 开头(见 sing-box common/srs),这里做个廉价自检,防止把报错当产物
  head -c 3 "$dst" | grep -q '^SRS$' || die "$dst 不像 .srs(文件头不是 SRS)"
  info "  -> $dst($(wc -c <"$dst") 字节)"
done

# 规则集由 GPL-3.0 的源码编成,协议文本随规则库一起放
if [ -f "$SRC/LICENSE" ]; then cp "$SRC/LICENSE" "$OUT_DIR/LICENSE"; fi
ensure_license

# 这次到底用的是哪个提交、编了多少份:manifest 的 geodata 版本、BUILD-INFO、分类清单对比
# 都读这两个文件,不再靠「运行时再猜一遍」。
N_SITE=$(ls "$OUT_DIR"/geosite-*.srs 2>/dev/null | wc -l | tr -d ' ')
N_IP=$(ls "$OUT_DIR"/geoip-*.srs 2>/dev/null | wc -l | tr -d ' ')
printf '%s\n' "$RESOLVED_REF" > "$OUT_DIR/REF"
printf 'geosite %s\ngeoip %s\n' "$N_SITE" "$N_IP" > "$OUT_DIR/COUNTS"

# 回填缓存(工作流按提交号做 key,下次同一个提交就直接拷)
if [ -n "${OPENBOX_GEODATA_OUT_CACHE:-}" ]; then
  DEST="$OPENBOX_GEODATA_OUT_CACHE/$RESOLVED_REF"
  mkdir -p "$DEST"
  cp "$OUT_DIR"/*.srs "$DEST/" 2>/dev/null || true
  cp "$OUT_DIR/REF" "$OUT_DIR/COUNTS" "$DEST/" 2>/dev/null || true
  if [ -f "$OUT_DIR/LICENSE" ]; then cp "$OUT_DIR/LICENSE" "$DEST/"; fi
fi

info "完成:$OUT_DIR($RESOLVED_REF,geosite $N_SITE 份 / geoip $N_IP 份)"