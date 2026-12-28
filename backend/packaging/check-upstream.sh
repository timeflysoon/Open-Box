#!/bin/sh
# 取上游的最新号码,跟上次发布记录的比对(规范第七节第 3 条)。
#
# 上游只有两个:作者的内核发布仓库(liandu2024/Open-Box)和规则库(MetaCubeX/meta-rules-dat)。
# 不再盯 SagerNet/sing-box 和 MetaCubeX/mihomo —— 我们不在它们的标签上打补丁。
#
# 用法: sh backend/packaging/check-upstream.sh [0|1]
#   参数是 workflow_dispatch 的 force:1 = 哈希没变也当「变了」,强制重编内核与规则库。
#
# 输出(GITHUB_OUTPUT 格式,本地跑就直接打在屏幕上):
#   kernel_changed / kernel_ref / kernel_upstream_ref / kernel_asset_singbox /
#   kernel_asset_mihomo / kernel_has_source / kernel_stale / backup_ref / backup_ready /
#   rules_changed / geodata_ref / summary
#
# kernel_ref 是「实际会编的版本」(备份仓里最大的 v0.1.*),kernel_upstream_ref 是作者最新。
# 两者不同 = 备份落后,这时构建会停在备份那一版(能成功),不是失败;
# 要跟新版就按 SOP 把新版源码包备份进本仓库,下一次构建自己就跟上了,不用改任何文件。
# 备份仓的 tag 有两套(v0.1.* 和 v1.1.*),所以不能看 /releases/latest —— 它指向整包发布。
#
# kernel_stale=1 有两个含义,都指向同一件事「该自己拆魔改了」:
#   - 上游最新 release 不再提供 *-source.tar.gz(只剩预编译内核);
#   - 上游标签超过 STALE_DAYS 天没动。
#
# 只读 upstream-state.json,不写它:状态只在**手动发布成功后**由发布任务更新,
# 试编和失败的运行都不许改,否则「上次发布用的什么」就失真了。
set -eu

die() { echo "[check-upstream] 错误:$*" >&2; exit 1; }
info() { echo "[check-upstream] $*" >&2; }

FORCE=${1:-0}
case "$FORCE" in
  0|1) ;;
  *) die "force 只认 0 / 1,得到:$FORCE" ;;
esac

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
LOCK="${KERNEL_LOCK_FILE:-$HERE/../../scripts/kernels/kernels.lock.json}"
[ -f "$LOCK" ] || die "找不到基线锁文件 $LOCK"
# shellcheck source=/dev/null
. "$HERE/versions.env"

command -v "${PYTHON:-python3}" >/dev/null 2>&1 || die "需要 python3（可用 PYTHON 指定解释器）"
PYTHON_BIN="${PYTHON:-python3}"
command -v git >/dev/null 2>&1 || die "需要 git(用 ls-remote 取上游标签)"
[ -f "$HERE/upstream-state.json" ] || die "找不到 $HERE/upstream-state.json"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP" 2>/dev/null || true' EXIT INT TERM

info "取上游最新号码(探测 $KERNEL_SOURCE_REPO,备份 $KERNEL_BACKUP_REPO)"
GEO_PIN_ARGS=""
if [ "$GEODATA_SOURCE" = "pinned" ]; then
  GEO_PIN_ARGS="--geodata-pin $GEODATA_PIN_REF"
fi
"$PYTHON_BIN" "$HERE/check-upstream.py" resolve \
  --out "$TMP/observed.json" \
  --repo-kernel "https://github.com/$KERNEL_SOURCE_REPO" \
  --repo-backup "https://github.com/$KERNEL_BACKUP_REPO" \
  --repo-geodata "https://github.com/$GEODATA_UPSTREAM_REPO" \
  --geodata-branch "$GEODATA_UPSTREAM_BRANCH" \
  $GEO_PIN_ARGS \
  --repo-upstream-singbox "https://github.com/$OFFICIAL_SINGBOX_REPO" \
  --repo-upstream-mihomo "https://github.com/$OFFICIAL_MIHOMO_REPO" \
  --lock "$LOCK" || die "取上游号码失败"

info "与 upstream-state.json 比对(force=$FORCE,停更阈值 ${STALE_DAYS:-90} 天)"
OUT=$("$PYTHON_BIN" "$HERE/check-upstream.py" compare \
  --state "$HERE/upstream-state.json" \
  --observed "$TMP/observed.json" \
  --force "$FORCE" \
  --stale-days "${STALE_DAYS:-90}" \
  --lock "$LOCK") || die "比对失败"

printf '%s\n' "$OUT"
printf '%s\n' "$OUT" >> "${GITHUB_OUTPUT:-/dev/null}"

# 工作流首页的摘要:定时试编时不用点进日志就能看到「今天变没变」
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  _sum=$(printf '%s\n' "$OUT" | sed -n 's/^summary=//p')
  {
    echo "### 上游比对"
    echo ""
    echo "$_sum" | tr ';' '\n' | sed 's/^/- /'
    echo ""
    echo "- 内核:\`$(printf '%s\n' "$OUT" | sed -n 's/^kernel_ref=//p')\`"
    echo "- 备份:\`$(printf '%s\n' "$OUT" | sed -n 's/^backup_ref=//p')\`"
    echo "- sing-box 源码包:\`$(printf '%s\n' "$OUT" | sed -n 's/^kernel_asset_singbox=//p')\`"
    echo "- mihomo 源码包:\`$(printf '%s\n' "$OUT" | sed -n 's/^kernel_asset_mihomo=//p')\`"
    echo "- 规则库:\`$(printf '%s\n' "$OUT" | sed -n 's/^geodata_ref=//p')\`"
    echo "- 官方 sing-box 最新:\`$(printf '%s\n' "$OUT" | sed -n 's/^official_singbox_ref=//p')\`(锁定 \`$(printf '%s\n' "$OUT" | sed -n 's/^lock_singbox_upstream_ref=//p')\`,仅提示)"
    echo "- 官方 mihomo 最新:\`$(printf '%s\n' "$OUT" | sed -n 's/^official_mihomo_ref=//p')\`(锁定 \`$(printf '%s\n' "$OUT" | sed -n 's/^lock_mihomo_upstream_ref=//p')\`,仅提示)"
    if [ "$(printf '%s\n' "$OUT" | sed -n 's/^backup_ready=//p')" = "false" ]; then
      echo ""
      echo "> **备份落后**:作者已到 \`$(printf '%s\n' "$OUT" | sed -n 's/^kernel_upstream_ref=//p')\`,备份仓还停在 \`$(printf '%s\n' "$OUT" | sed -n 's/^backup_ref=//p')\`。当前构建默认仍读 kernels.lock.json 基线;升级基线需人工改锁并按审计流程验证,而非自动跟随。备份仓仍保留源码包用于下载: \`$KERNEL_BACKUP_REPO\`,下次构建自己跟上,不用改文件。"
    fi
    if [ "$(printf '%s\n' "$OUT" | sed -n 's/^kernel_stale=//p')" = "true" ]; then
      echo ""
      echo "> **停更信号**:上游可能不再维护内核源码包,已到「自己拆魔改」的时点。"
    fi
  } >> "$GITHUB_STEP_SUMMARY"
fi
