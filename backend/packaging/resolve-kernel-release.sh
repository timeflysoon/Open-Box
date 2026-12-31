#!/bin/sh
# 解析「当前该编哪个内核版本」。
#
# 默认(发布/CI/本地构建)只读 scripts/kernels/kernels.lock.json:
# 基线锁死在 v0.1.511(open-box 内核 68 / .29),不从备份仓自动取最新。
# 这样对齐验证不会被上游内核版本漂移悄悄打破。
#
# 用法:
#   sh backend/packaging/resolve-kernel-release.sh              # 读 scripts/kernels/kernels.lock.json(离线)
#   sh backend/packaging/resolve-kernel-release.sh --tag v0.1.509   # 显式临时覆盖(实验/回滚)
#   sh backend/packaging/resolve-kernel-release.sh --print        # 只在屏幕上给人看
#
# 输出:KEY=VALUE,可直接 `eval`。build-kernels.sh / build-package.sh 就是这么用的。
#
# --tag/KERNEL_SOURCE_TAG 是显式的实验/回滚覆盖,不是默认构建路径:它会按旧逻辑从
# 备份 release 探测该 tag 的 components.json 和 .sha256。改基线应当更新 kernels.lock.json
# 并按审计流程重跑差分/矩阵,而不是让构建自动跟最新。
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PYTHON_BIN="${PYTHON:-python3}"
# shellcheck source=/dev/null
. "$HERE/versions.env"

die() { echo "[resolve-kernel] 错误:$*" >&2; exit 1; }
info() { echo "[resolve-kernel] $*" >&2; }

REPO="${KERNEL_BACKUP_REPO:-timeflysoon/Open-Box}"
# 钉住版本有两个来源:环境变量(或 versions.env 里的 KERNEL_SOURCE_TAG)和 --tag 参数。
# 参数优先。留空才是「取最大」——不读这一手的话,想回滚到某一版会被静默忽略,
# 编出来还是最新版。
TAG="${KERNEL_SOURCE_TAG:-}"
PRINT=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --tag) TAG="${2:-}"; [ -n "$TAG" ] || die "--tag 后面要跟版本号"; shift 2 ;;
    --print) PRINT=1; shift ;;
    *) die "不认识的参数:$1" ;;
  esac
done

# ---- 候选标签:按版本号降序 ----
# 备份仓里有两套 tag:v0.1.*(内核备份)和 v1.1.*(我们自己的整包发布),必须按前缀筛掉;
# 「最大」也要按版本号排(sort -V),不能按字符串 —— 否则 v0.1.99 会排到 v0.1.100 后面。
#
# 为什么是从大到小逐个探测,而不是只取最大的那个:
#   tag 可以先推上去、release 资产后传,也可能传到一半断了。那种版本看着是「最新」,实际
#   编不了 —— 要么构建直接失败,要么悄悄退回旧版。所以按版本降序找第一个**资产齐**的版本,
#   也就是「版本号最大的有效版本」。正常情况第一个就命中(只多几个 KB 的请求);只有那版
#   真的缺资产时才往下退一版,并在日志里写明跳过了谁、为什么。
if [ -z "$TAG" ]; then
  CANDIDATES=$(git ls-remote --tags --refs "https://github.com/$REPO.git" 'refs/tags/v0.1.*' 2>/dev/null \
    | sed 's#.*refs/tags/##' | grep -E '^v0\.1\.[0-9]+$' | sort -Vr || true)
  [ -n "$CANDIDATES" ] || die "$REPO 里没有 v0.1.* 标签(仓库改名了?还是备份没建?)"
else
  case "$TAG" in
    v0.1.[0-9]*) ;;
    *) die "标签格式不对:$TAG(只认 v0.1.N)" ;;
  esac
  CANDIDATES=$TAG
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP" 2>/dev/null || true' EXIT

# ---- 默认:基线锁文件(离线,不访问 GitHub) ----
if [ -z "$TAG" ]; then
  LOCK="${KERNEL_LOCK_FILE:-$HERE/../../scripts/kernels/kernels.lock.json}"
  [ -f "$LOCK" ] || die "找不到基线锁文件 $LOCK(构建必须钉死内核基线)"
  if ! _lock_out=$("$PYTHON_BIN" - "$LOCK" <<'LOCKEOF'
import json, os, re, sys
p = sys.argv[1]
d = json.load(open(p, encoding="utf-8"))
def fail(msg):
    print("[resolve-kernel] 锁文件错误: " + msg, file=sys.stderr)
    sys.exit(1)
base = d.get("baseline") or ""
if not re.fullmatch(r"v0\.1\.\d+", base):
    fail("baseline 格式不对: %r" % (base,))
k = d.get("kernels") or {}
sb = k.get("sing-box") or {}
mh = k.get("mihomo") or {}
for name, x in (("sing-box", sb), ("mihomo", mh)):
    if not x.get("version") or "-" not in x["version"]:
        fail(name + " 缺少有效 version")
    if not x.get("asset") or not x.get("sha256") or not re.fullmatch(r"[0-9a-f]{64}", x["sha256"]):
        fail(name + " 缺少 asset 或有效 sha256")
    if not x.get("top_dir"):
        fail(name + " 缺少 top_dir")
    if not x.get("upstream_ref") or not re.fullmatch(r"v[0-9][A-Za-z0-9._-]*", x["upstream_ref"]):
        fail(name + " 缺少有效 upstream_ref")
    if not x.get("patchset_sha256") or not re.fullmatch(r"[0-9a-f]{64}", x["patchset_sha256"]):
        fail(name + " 缺少有效 patchset_sha256")
if d.get("schema") != 3:
    fail("schema 必须为 3")
base_url = d.get("source_base") or ""
repo = d.get("backup_repo") or ""
if not repo or repo != os.environ.get("KERNEL_BACKUP_REPO", repo):
    fail("backup_repo 与 KERNEL_BACKUP_REPO 不一致")
prefix_no_slash = "https://github.com/%s/releases/download/%s" % (repo, base)
prefix = prefix_no_slash + "/"
if base_url.rstrip("/") != prefix_no_slash:
    fail("source_base 必须指向自有备份 release: " + prefix_no_slash)
for name, x in (("sing-box", sb), ("mihomo", mh)):
    up = x.get("upstream") or {}
    for key in ("version", "asset", "url", "upstream_url", "sha256", "top_dir"):
        if not up.get(key):
            fail(name + " upstream 缺少 " + key)
    if not re.fullmatch(r"[0-9a-f]{64}", up["sha256"]):
        fail(name + " upstream.sha256 无效")
    if x.get("upstream_ref") != up.get("version"):
        fail(name + " upstream_ref 与 upstream.version 不一致")

mirror = d.get("mirror") or {}
if mirror:
    mtag = mirror.get("release_tag") or ""
    if not re.fullmatch(r"[A-Za-z0-9._-]+", mtag):
        fail("mirror.release_tag 格式不对: %r" % (mtag,))
    mbase = "https://github.com/%s/releases/download/%s" % (repo, mtag)
    if (mirror.get("source_base") or "").rstrip("/") != mbase:
        fail("mirror.source_base 必须指向自有固定 release: " + mbase)
    murl = mirror.get("release_url") or ""
    if murl.rstrip("/") != "https://github.com/%s/releases/tag/%s" % (repo, mtag):
        fail("mirror.release_url 必须指向自有固定 release")
else:
    mbase = ""

for name, x in (("sing-box", sb), ("mihomo", mh)):
    up = x.get("upstream") or {}
    if not (up["url"] or "").startswith(mbase + "/"):
        fail(name + " upstream.url 必须指向自有固定 release")
    if up["url"] != mbase + "/" + up["asset"]:
        fail(name + " upstream.url 必须精确指向自己的 asset")

# 构建基线包（golden/重放整树）允许放在基线备份 Release 或固定 Release；必须是自己的 asset。
allowed_prefixes = [prefix]
if mbase:
    allowed_prefixes.append(mbase + "/")
for name, x in (("sing-box", sb), ("mihomo", mh)):
    if not any(x["url"] == p + x["asset"] for p in allowed_prefixes):
        fail(name + " url 必须精确指向自有备份或固定 release 的 asset")
sb_ver, sb_patch = sb["version"].split("-", 1)
mh_ver, mh_patch = mh["version"].split("-", 1)
fields = {
    "OPENBOX_UPSTREAM": base[len("v0.1."):],
    "KERNEL_SOURCE_TAG": base,
    "KERNEL_SOURCE_BASE": base_url,
    "KERNEL_MIRROR_TAG": (d.get("mirror") or {}).get("release_tag", ""),
    "KERNEL_MIRROR_BASE": ((d.get("mirror") or {}).get("source_base") or "").rstrip("/"),
    "SINGBOX_VERSION": sb_ver,
    "SINGBOX_PATCH": sb_patch,
    "SINGBOX_BUILD_VERSION": sb["version"],
    "SINGBOX_UPSTREAM_REF": sb["upstream_ref"],
    "SINGBOX_UPSTREAM_ASSET": sb["upstream"]["asset"],
    "SINGBOX_UPSTREAM_URL": sb["upstream"]["url"],
    "SINGBOX_UPSTREAM_UPSTREAM_URL": sb["upstream"]["upstream_url"],
    "SINGBOX_UPSTREAM_TOP": sb["upstream"]["top_dir"],
    "SINGBOX_UPSTREAM_SHA256": sb["upstream"]["sha256"],
    "SINGBOX_PATCHSET_SHA256": sb["patchset_sha256"],
    "SINGBOX_SOURCE_ASSET": sb["upstream"]["asset"],
    "SINGBOX_SOURCE_TOP": sb["upstream"]["top_dir"],
    "SINGBOX_SOURCE_SHA256": sb["upstream"]["sha256"],
    "MIHOMO_VERSION": mh_ver,
    "MIHOMO_PATCH": mh_patch,
    "MIHOMO_BUILD_VERSION": mh["version"],
    "MIHOMO_UPSTREAM_REF": mh["upstream_ref"],
    "MIHOMO_UPSTREAM_ASSET": mh["upstream"]["asset"],
    "MIHOMO_UPSTREAM_URL": mh["upstream"]["url"],
    "MIHOMO_UPSTREAM_UPSTREAM_URL": mh["upstream"]["upstream_url"],
    "MIHOMO_UPSTREAM_TOP": mh["upstream"]["top_dir"],
    "MIHOMO_UPSTREAM_SHA256": mh["upstream"]["sha256"],
    "MIHOMO_PATCHSET_SHA256": mh["patchset_sha256"],
    "MIHOMO_SOURCE_ASSET": mh["upstream"]["asset"],
    "MIHOMO_SOURCE_TOP": mh["upstream"]["top_dir"],
    "MIHOMO_SOURCE_SHA256": mh["upstream"]["sha256"],
}
for k2, v in fields.items():
    print("%s=%s" % (k2, v))
LOCKEOF
  ); then
    die "解析基线锁失败:$LOCK"
  fi
  eval "$_lock_out"
  # 锁里的补丁集哈希必须与当前 scripts/kernels/ 实际内容一致（Linux/Windows 同算法）。
  if ! "$PYTHON_BIN" "$HERE/../../scripts/kernels/lib/patchset-hash.py" --check-lock "$LOCK" >/dev/null; then
    die "补丁集哈希与锁不一致，请更新 $LOCK 的 patchset_sha256"
  fi
  if [ "$PRINT" = 1 ]; then
    {
      echo "标签:     $KERNEL_SOURCE_TAG($REPO)"
      echo "sing-box: $SINGBOX_BUILD_VERSION   官方源 $SINGBOX_UPSTREAM_SHA256   补丁集 $SINGBOX_PATCHSET_SHA256"
      echo "mihomo:   $MIHOMO_BUILD_VERSION   官方源 $MIHOMO_UPSTREAM_SHA256   补丁集 $MIHOMO_PATCHSET_SHA256"
      echo "来源:     $KERNEL_SOURCE_BASE"
      echo "镜像:     $KERNEL_MIRROR_TAG ($KERNEL_MIRROR_BASE)"
    } >&2
    exit 0
  fi
  cat <<EOF
OPENBOX_UPSTREAM=$OPENBOX_UPSTREAM
KERNEL_SOURCE_TAG=$KERNEL_SOURCE_TAG
KERNEL_SOURCE_BASE=$KERNEL_SOURCE_BASE
KERNEL_MIRROR_TAG=$KERNEL_MIRROR_TAG
KERNEL_MIRROR_BASE=$KERNEL_MIRROR_BASE
SINGBOX_VERSION=$SINGBOX_VERSION
SINGBOX_PATCH=$SINGBOX_PATCH
SINGBOX_BUILD_VERSION=$SINGBOX_BUILD_VERSION
SINGBOX_UPSTREAM_REF=$SINGBOX_UPSTREAM_REF
SINGBOX_UPSTREAM_ASSET=$SINGBOX_UPSTREAM_ASSET
SINGBOX_UPSTREAM_URL=$SINGBOX_UPSTREAM_URL
SINGBOX_UPSTREAM_UPSTREAM_URL=$SINGBOX_UPSTREAM_UPSTREAM_URL
SINGBOX_UPSTREAM_TOP=$SINGBOX_UPSTREAM_TOP
SINGBOX_UPSTREAM_SHA256=$SINGBOX_UPSTREAM_SHA256
SINGBOX_PATCHSET_SHA256=$SINGBOX_PATCHSET_SHA256
SINGBOX_SOURCE_ASSET=$SINGBOX_SOURCE_ASSET
SINGBOX_SOURCE_TOP=$SINGBOX_SOURCE_TOP
SINGBOX_SOURCE_SHA256=$SINGBOX_SOURCE_SHA256
MIHOMO_VERSION=$MIHOMO_VERSION
MIHOMO_PATCH=$MIHOMO_PATCH
MIHOMO_BUILD_VERSION=$MIHOMO_BUILD_VERSION
MIHOMO_UPSTREAM_REF=$MIHOMO_UPSTREAM_REF
MIHOMO_UPSTREAM_ASSET=$MIHOMO_UPSTREAM_ASSET
MIHOMO_UPSTREAM_URL=$MIHOMO_UPSTREAM_URL
MIHOMO_UPSTREAM_UPSTREAM_URL=$MIHOMO_UPSTREAM_UPSTREAM_URL
MIHOMO_UPSTREAM_TOP=$MIHOMO_UPSTREAM_TOP
MIHOMO_UPSTREAM_SHA256=$MIHOMO_UPSTREAM_SHA256
MIHOMO_PATCHSET_SHA256=$MIHOMO_PATCHSET_SHA256
MIHOMO_SOURCE_ASSET=$MIHOMO_SOURCE_ASSET
MIHOMO_SOURCE_TOP=$MIHOMO_SOURCE_TOP
MIHOMO_SOURCE_SHA256=$MIHOMO_SOURCE_SHA256
EOF
  info "使用基线锁 $KERNEL_SOURCE_TAG:sing-box $SINGBOX_BUILD_VERSION / mihomo $MIHOMO_BUILD_VERSION"
  exit 0
fi

# 下面这组由 probe_tag 填写,成功一个就停
CHOSEN=""; BASE=""; UPSTREAM=""
sb_full=""; mh_full=""; sb_sha=""; mh_sha=""
sb_ver=""; sb_patch=""; mh_ver=""; mh_patch=""
sb_asset=""; mh_asset=""; sb_top=""; mh_top=""

# probe_tag <tag>:这一版是不是「有效」—— components.json + 两个 .sha256 三样都在、都能解析。
# 只拉这几个 KB 的小资产,不下源码包本身(几十 MB),所以探测一版只要三个请求。
probe_tag() {
  _tag=$1
  _base="https://github.com/$REPO/releases/download/$_tag"
  _comp="$TMP/comp-$_tag.json"

  # 1. components.json:两个内核各自的版本字符串
  if ! curl -fsSL --retry 2 --connect-timeout 15 -o "$_comp" \
       "$_base/open-box-$_tag-linux-x64-components.json" 2>/dev/null; then
    info "$_tag:取不到 components.json(资产还没传完?),跳过"
    return 1
  fi
  if ! _v=$("$PYTHON_BIN" - "$_comp" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
c = d.get("components") or {}
sb = (c.get("kernel") or {}).get("version") or ""
mh = (c.get("kernel-mihomo") or {}).get("version") or ""
if not sb or not mh:
    sys.exit(1)
print(sb)
print(mh)
PY
  ); then
    info "$_tag:components.json 里没有两个内核的版本,跳过"
    return 1
  fi
  _sb_full=$(printf '%s\n' "$_v" | sed -n '1p')
  _mh_full=$(printf '%s\n' "$_v" | sed -n '2p')

  # 1.14.4-openbox-67 → 1.14.4 / openbox-67;  v1.19.34-openbox.28 → v1.19.34 / openbox.28
  case "$_sb_full" in *-*) ;; *) info "$_tag:sing-box 版本字符串不对($_sb_full),跳过"; return 1 ;; esac
  case "$_mh_full" in *-*) ;; *) info "$_tag:mihomo 版本字符串不对($_mh_full),跳过"; return 1 ;; esac
  _sb_ver=${_sb_full%%-*}; _sb_patch=${_sb_full#*-}
  _mh_ver=${_mh_full%%-*}; _mh_patch=${_mh_full#*-}
  _sb_asset="sing-box-$_sb_ver-$_sb_patch-source.tar.gz"
  _mh_asset="mihomo-$_mh_ver-$_mh_patch-source.tar.gz"

  # 2. 两个源码包的 sha256:读 release 里的 .sha256 资产,不信任何本地记录
  _sb_sha=$(curl -fsSL --retry 2 --connect-timeout 15 "$_base/$_sb_asset.sha256" 2>/dev/null \
           | grep -oE '[0-9a-f]{64}' | head -n 1 || true)
  [ -n "$_sb_sha" ] || { info "$_tag:缺 $_sb_asset.sha256,跳过"; return 1; }
  _mh_sha=$(curl -fsSL --retry 2 --connect-timeout 15 "$_base/$_mh_asset.sha256" 2>/dev/null \
           | grep -oE '[0-9a-f]{64}' | head -n 1 || true)
  [ -n "$_mh_sha" ] || { info "$_tag:缺 $_mh_asset.sha256,跳过"; return 1; }

  # 3. 包内顶层目录:sing-box 固定 source-bundle;mihomo 就是去后缀的资产名
  CHOSEN=$_tag; BASE=$_base
  sb_full=$_sb_full; mh_full=$_mh_full
  sb_ver=$_sb_ver; sb_patch=$_sb_patch
  mh_ver=$_mh_ver; mh_patch=$_mh_patch
  sb_asset=$_sb_asset; mh_asset=$_mh_asset
  sb_sha=$_sb_sha; mh_sha=$_mh_sha
  sb_top="source-bundle"
  mh_top=${_mh_asset%-source.tar.gz}
  return 0
}

for cand in $CANDIDATES; do
  if probe_tag "$cand"; then
    UPSTREAM=${cand#v0.1.}
    info "选用 $cand"
    break
  fi
done

# 指定了版本却用不了:要明确报错,不能往下退到别的版本(那就不叫「钉住」了)
if [ -n "$TAG" ] && [ -z "$CHOSEN" ]; then
  die "指定的 $TAG 没有可用资产(components.json / 两个 .sha256 缺一不可)"
fi
[ -n "$CHOSEN" ] || die "备份仓里的 v0.1.* 全都没有可用资产 —— 先把 release 备份完整"
TAG=$CHOSEN

if [ "$PRINT" = 1 ]; then
  {
    echo "标签:     $TAG($REPO)"
    echo "sing-box: $sb_full   哈希 $sb_sha"
    echo "mihomo:   $mh_full   哈希 $mh_sha"
  } >&2
  exit 0
fi

# 值里没有空格和引号,可以直接不带引号 —— eval 之后是正常赋值
cat <<EOF
OPENBOX_UPSTREAM=$UPSTREAM
KERNEL_SOURCE_TAG=$TAG
KERNEL_SOURCE_BASE=$BASE
SINGBOX_VERSION=$sb_ver
SINGBOX_PATCH=$sb_patch
SINGBOX_BUILD_VERSION=$sb_full
SINGBOX_SOURCE_ASSET=$sb_asset
SINGBOX_SOURCE_TOP=$sb_top
SINGBOX_SOURCE_SHA256=$sb_sha
MIHOMO_VERSION=$mh_ver
MIHOMO_PATCH=$mh_patch
MIHOMO_BUILD_VERSION=$mh_full
MIHOMO_SOURCE_ASSET=$mh_asset
MIHOMO_SOURCE_TOP=$mh_top
MIHOMO_SOURCE_SHA256=$mh_sha
EOF
info "解析到 $TAG:sing-box $sb_full / mihomo $mh_full"
