#!/usr/bin/env python3
"""上游比对(规范第二节第 2 条、第七节)。

现在只有两个上游,而且角色完全不同:

  kernel_source  作者的内核发布仓库(liandu2024/Open-Box)的最新 release 标签,
                 以及该 release 里那两个 *-source.tar.gz 的资产名。
                 源码包本身就是「打好补丁的整棵树」,所以它一变就得重编。
  kernel_backup  本仓库的备份 release(timeflysoon/Open-Box)。构建从备份下载,所以这里
                 只看一件事:备份里的 v0.1.* 跟到作者最新了没有。没跟上就是「先备份」,
                 不是构建错误。**不能用 /releases/latest** —— 那个被我们自己的
                 整包发布(v1.1.x)占着,tag 必须按 v0.1.* 前缀自己筛。
  meta-rules-dat sing 分支最新提交(geo/ 下的规则库源码);发布端可传 --geodata-pin
  固定到指定的 526 基线提交(此时不联网探测规则库分支头),自己编译。

不再比对 SagerNet/sing-box 和 MetaCubeX/mihomo 的 tag:我们不在它们的标签上打补丁,
盯它们只会每天报一次「上游又动了」却没有任何可执行的动作。

与 upstream-state.json 里上次**成功发布**记录的比对,把「哪几个变了」交给后面的任务。

网络:仓库标签用 git ls-remote(不要 token、无限额);只有最新那一个标签会调一次
GitHub API 查资产列表 —— 每天一次,离 60 次/小时的匿名限额很远。

子命令:
  resolve  --out <file> [--repo-* ...]
           取两个上游的最新号码,写成 JSON(测试可以传别的仓库地址,免得联网)
  compare  --state <file> --observed <file> [--force 0|1] [--stale-days N]
           比对并按 GitHub Actions 的 GITHUB_OUTPUT 格式打印(key=value),人读的信息走 stderr
"""

import argparse
import datetime
import json
import re
import subprocess
import sys
import urllib.request

RETRIES = 3

# 作者用 vX.Y.Z 这种三段式发布标签(v0.1.509)。预发布一律不认:源码包只随正式版发。
RELEASE_TAG = re.compile(r"^refs/tags/v(\d+)\.(\d+)\.(\d+)$")
# 备份仓里混着两套 tag:v0.1.*(从作者同步的内核备份)和 v1.1.*(我们自己的整包发布),
# 三段式正则会同时匹配上两种。「最大的」只在 v0.1.* 里取,否则会取到 v1.1.522。
BACKUP_TAG = re.compile(r"^refs/tags/v0\.1\.(\d+)$")


def ls_remote(url, *patterns, allow_pseudo=False):
    """git ls-remote → {refname: sha}。--refs 会连 HEAD 一起过滤掉,取分支头时不能带。"""
    cmd = ["git", "ls-remote"]
    if not allow_pseudo:
        cmd.append("--refs")
    cmd += [url, *patterns]
    last = ""
    for _ in range(RETRIES):
        res = subprocess.run(cmd, capture_output=True, text=True)
        if res.returncode == 0:
            rows = {}
            for line in res.stdout.splitlines():
                sha, _, name = line.partition("\t")
                if name:
                    rows[name] = sha
            return rows
        last = (res.stderr or res.stdout).strip()
    raise RuntimeError(f"git ls-remote {url} 失败:{last}")


def repo_slug(url):
    """https://github.com/owner/repo → owner/repo。GitHub API 的路径要的是 slug,不是 URL。"""
    u = url.strip().rstrip("/")
    if "://" in u:
        u = u.split("://", 1)[1]
    if "/" in u:
        u = u.split("/", 1)[1]
    return u


def fetch_release_assets(repo, tag):
    """该 release 的资产名列表。查不到返回 None —— 「查不到」不等于「没有」,
    调用方要按未知处理,不能因为我们这边网络抖一下就把发布卡死。"""
    url = f"https://api.github.com/repos/{repo_slug(repo)}/releases/tags/{tag}"
    req = urllib.request.Request(
        url,
        headers={"Accept": "application/vnd.github+json", "User-Agent": "open-box-packaging"},
    )
    last = ""
    for _ in range(RETRIES):
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                data = json.load(resp)
            return [a.get("name", "") for a in data.get("assets", [])]
        except Exception as exc:  # noqa: BLE001 —— 任何异常都按「查不到」处理
            last = str(exc)
    print(f"  [warn] 查 {repo} {tag} 的资产失败:{last}", file=sys.stderr)
    return None


def pick(assets, prefix, suffix="-source.tar.gz"):
    """从资产名里挑出 <prefix>*<suffix>。挑不到返回空串。"""
    if not assets:
        return ""
    for name in assets:
        if name.startswith(prefix) and name.endswith(suffix):
            return name
    return ""


def load_kernel_lock(path):
    """读取构建基线锁；不存在时返回 None（兼容旧行为：退回备份仓最大版本）。"""
    if not path:
        return None
    try:
        with open(path, encoding="utf-8") as fh:
            doc = json.load(fh)
    except Exception as exc:  # noqa: BLE001
        print(f"  [warn] 读内核基线锁 {path} 失败:{exc}", file=sys.stderr)
        return None
    base = doc.get("baseline") or ""
    kernels = doc.get("kernels") or {}
    sb = kernels.get("sing-box") or {}
    mh = kernels.get("mihomo") or {}
    if not base or not sb.get("asset") or not mh.get("asset"):
        print(f"  [warn] 内核基线锁 {path} 字段不完整，忽略", file=sys.stderr)
        return None
    return {
        "tag": base,
        "singbox_asset": sb["asset"],
        "mihomo_asset": mh["asset"],
        "singbox_upstream_ref": sb.get("upstream_ref") or (sb.get("upstream") or {}).get("version", ""),
        "mihomo_upstream_ref": mh.get("upstream_ref") or (mh.get("upstream") or {}).get("version", ""),
    }


def latest_official_tag(repo_url):
    """官方仓库最新稳定 vX.Y.Z tag（只看 refs/tags/v*，网络失败返回空串并由调用方告警）。"""
    tags = ls_remote(repo_url, "refs/tags/v*")
    parsed = []
    for name in tags:
        m = RELEASE_TAG.match(name)
        if m:
            parsed.append((tuple(int(x) for x in m.groups()), "v" + ".".join(m.groups())))
    if not parsed:
        return ""
    parsed.sort()
    return parsed[-1][1]


def resolve(args):
    tags = ls_remote(args.repo_kernel, "refs/tags/v*")
    parsed = []
    for name, sha in tags.items():
        m = RELEASE_TAG.match(name)
        if m:
            # ref 存 "v0.1.509" 这种人读的样子,不存 refs/tags/... —— 它要进 BUILD-INFO 和发布说明
            parsed.append((tuple(int(x) for x in m.groups()), "v" + ".".join(m.groups()), sha))
    if not parsed:
        raise RuntimeError(f"{args.repo_kernel} 里没有 vX.Y.Z 发布标签")
    parsed.sort()
    _, k_ref, k_sha = parsed[-1]

    assets = fetch_release_assets(args.repo_kernel, k_ref)
    sb_asset = pick(assets, "sing-box-")
    mh_asset = pick(assets, "mihomo-")
    # assets 为 None 表示「没查到」,与「查到了但真的没有源码包」要分开
    has_source = None if assets is None else bool(sb_asset and mh_asset)

    geo_pin = getattr(args, "geodata_pin", "") or ""
    if geo_pin:
        if not re.fullmatch(r"[0-9a-f]{40}", geo_pin):
            raise RuntimeError(f"geodata pin 必须是 40 位小写提交号:{geo_pin}")
        geo_sha = geo_pin
        geo_label = "pinned"
    else:
        geo = ls_remote(args.repo_geodata, f"refs/heads/{args.geodata_branch}")
        geo_sha = geo.get(f"refs/heads/{args.geodata_branch}")
        if not geo_sha:
            raise RuntimeError(f"{args.repo_geodata} 没有 {args.geodata_branch} 分支")
        geo_label = args.geodata_branch

    # 备份仓:取最大的 v0.1.*,就是「备份已经备到哪一版」。查不到(网络抖、仓库改名)
    # 只告警不失败 —— 它是「该备份了吗」的提醒,不是发布的前提。
    backup_ref = ""
    backup_sha = ""
    backup_skipped = []
    try:
        btags = ls_remote(args.repo_backup, "refs/tags/v0.1.*")
    except Exception as exc:
        print(f"  [warn] 查备份仓 {args.repo_backup} 失败:{exc}", file=sys.stderr)
        btags = {}
    bparsed = []
    for name, sha in btags.items():
        m = BACKUP_TAG.match(name)
        if m:
            bparsed.append((int(m.group(1)), m.group(0)[len("refs/tags/"):], sha))
    # 从大到小找第一个「资产齐」的,与 resolve-kernel-release.sh 的口径保持一致:
    # tag 推了但 release 还没传完,那种版本构建用不了,不能算「备份已经跟上」。
    # 通常第一个就命中,只多一次 API 调用。
    for _num, _tag, _sha in sorted(bparsed, reverse=True):
        assets = fetch_release_assets(args.repo_backup, _tag)
        if assets is None:
            # 查不到 ≠ 没有。网络抖一下不该把最新备份判成不可用。
            backup_ref, backup_sha = _tag, _sha
            break
        if pick(assets, "sing-box-") and pick(assets, "mihomo-"):
            backup_ref, backup_sha = _tag, _sha
            break
        backup_skipped.append(_tag)

    lock = load_kernel_lock(getattr(args, "lock", ""))
    baseline = None
    if lock:
        baseline = {
            "tag": lock["tag"],
            "tag_commit": btags.get(f"refs/tags/{lock['tag']}", ""),
            "singbox_asset": lock["singbox_asset"],
            "mihomo_asset": lock["mihomo_asset"],
            "singbox_upstream_ref": lock.get("singbox_upstream_ref", ""),
            "mihomo_upstream_ref": lock.get("mihomo_upstream_ref", ""),
        }

    # 官方上游只作提示，不改变锁定基线；网络失败单独告警，不阻断发布比对。
    official = {}
    for key, label, repo_url in (
        ("sing-box", "sing-box", getattr(args, "repo_upstream_singbox", "")),
        ("mihomo", "mihomo", getattr(args, "repo_upstream_mihomo", "")),
    ):
        latest = ""
        try:
            if repo_url:
                latest = latest_official_tag(repo_url)
        except Exception as exc:  # noqa: BLE001 —— 只提示，不影响构建基线
            print(f"  [warn] 查官方上游 {label} 失败:{exc}", file=sys.stderr)
        official[key] = {"repo": repo_slug(repo_url) if repo_url else "", "latest": latest}
    print(
        f"官方上游:sing-box {official['sing-box']['latest'] or '未知'} / "
        f"mihomo {official['mihomo']['latest'] or '未知'}",
        file=sys.stderr,
    )
    observed = {
        "official_upstream": official,
        "kernel_source": {
            "tag": k_ref,
            "tag_commit": k_sha,
            "singbox_asset": sb_asset,
            "mihomo_asset": mh_asset,
            "has_source": has_source,
        },
        "kernel_backup": {
            "repo": repo_slug(args.repo_backup),
            "tag": backup_ref,
            "tag_commit": backup_sha,
            # 备份里最大的 v0.1.* 是不是已经是作者最新那一版。false 就是「先备份再升级」,
            # 这时改 versions.env 会因为没有资产而下载失败。
            "ready": bool(backup_ref) and backup_ref == k_ref,
        },
        "geodata": {"ref": f"{geo_label}@{geo_sha[:12]}", "commit": geo_sha},
    }
    if baseline:
        observed["kernel_baseline"] = baseline
    with open(args.out, "w", encoding="utf-8") as fh:
        json.dump(observed, fh, ensure_ascii=False, indent=2)
        fh.write("\n")
    print(
        f"上游最新:内核 {k_ref}({k_sha[:12]}) "
        f"源码包 {sb_asset or '无'} / {mh_asset or '无'} / rules {geo_sha[:12]}",
        file=sys.stderr,
    )
    print(
        f"备份仓:{backup_ref or '无 v0.1.* tag'}"
        f"{'(已跟上)' if backup_ref and backup_ref == k_ref else '(落后,先备份)' if backup_ref else ''}",
        file=sys.stderr,
    )
    if backup_skipped:
        print(
            f"  [warn] 备份里这些 tag 的 release 资产不齐(缺 *-source.tar.gz),已跳过:"
            f"{', '.join(backup_skipped)}",
            file=sys.stderr,
        )


def _days_since(stamp):
    """ISO 时间到现在的天数。stamp 缺失或写坏返回 None(当作「不知道」,不告警)。"""
    if not stamp:
        return None
    try:
        seen = datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00"))
    except ValueError:
        return None
    now = datetime.datetime.now(datetime.timezone.utc)
    return (now - seen).days


def compare(args):
    with open(args.state, encoding="utf-8") as fh:
        state = json.load(fh)
    with open(args.observed, encoding="utf-8") as fh:
        observed = json.load(fh)

    force = args.force == "1"
    stale_days = int(args.stale_days)

    # ---- 内核层:比的是「实际会编的版本」,不是「作者最新」 ----
    # 构建时由 resolve-kernel-release.sh 取备份仓里最大的 v0.1.*。备份还没跟上作者最新时,
    # 构建会停在备份里那一版(能成功),而不是失败 —— 所以这里的基准必须取备份的 tag,
    # 否则会天天报「内核变了」而实际编的还是老版本。
    st = state.get("kernel_source") or {}
    obs = observed.get("kernel_source") or {}
    bk = observed.get("kernel_backup") or {}
    st_tag = st.get("tag") or ""
    obs_tag = obs.get("tag") or ""          # 作者最新
    bk_tag = bk.get("tag") or ""            # 备份最大
    base = observed.get("kernel_baseline") or {}
    base_tag = base.get("tag") or ""         # 基线锁 = 实际会编的
    build_tag = base_tag or bk_tag or obs_tag
    if base_tag:
        build_sb = base.get("singbox_asset") or ""
        build_mh = base.get("mihomo_asset") or ""
    else:
        build_sb = obs.get("singbox_asset") or "" if (not bk_tag or bk_tag == obs_tag) else ""
        build_mh = obs.get("mihomo_asset") or "" if (not bk_tag or bk_tag == obs_tag) else ""
    reasons = []
    if st_tag and build_tag and st_tag != build_tag:
        reasons.append(f"内核 {st_tag}→{build_tag}")
    for key, label, val in (("singbox_asset", "sing-box 源码包", build_sb), ("mihomo_asset", "mihomo 源码包", build_mh)):
        if st.get(key) and val and st[key] != val:
            reasons.append(f"{label} {st[key]}→{val}")
    # 没有历史记录(首次发布)时,不管上游变没变都当「变了」,先编一次把基准记下来
    if not st_tag and build_tag:
        reasons.append(f"内核首次记录 {build_tag}")
    kernel_changed = force or bool(reasons)

    # ---- 停更信号:这两个是「该自己拆魔改」的触发条件,不是普通变化 ----
    stale_reasons = []
    if obs.get("has_source") is False:
        stale_reasons.append(
            f"{obs_tag} 的 release 已不提供 *-source.tar.gz(只剩预编译内核),该准备自己拆魔改"
        )
    if st_tag and obs_tag and st_tag == obs_tag:
        idle = _days_since(st.get("first_seen_at"))
        if idle is not None and idle >= stale_days:
            stale_reasons.append(f"内核上游 {st_tag} 已有 {idle} 天没有新版本(阈值 {stale_days} 天)")
    kernel_stale = bool(stale_reasons)

    # ---- 规则库层 ----
    st_geo = (state.get("geodata") or {}).get("commit")
    obs_geo = (observed.get("geodata") or {}).get("commit") or ""
    rules_changed = force or st_geo != obs_geo

    # ---- 备份仓:跟没跟上作者。落后不是错误,构建会自动停在备份里那一版 ----
    backup_ref = bk_tag
    backup_ready = bool(bk.get("ready"))
    backup_line = ""
    if backup_ref and not backup_ready:
        backup_line = (f"备份落后:备份最大 {backup_ref},作者已到 {obs_tag}"
                       f"(构建会停在 {build_tag};要跟新版先按 SOP 备份)")
    elif not backup_ref:
        backup_line = "备份未知:备份仓里没有 v0.1.* tag(查不到或还没备份)"

    # ---- 官方上游提示:不自动改锁,也不参与 kernel_changed ----
    off = observed.get("official_upstream") or {}
    sb_latest = (off.get("sing-box") or {}).get("latest") or ""
    mh_latest = (off.get("mihomo") or {}).get("latest") or ""
    sb_locked = base.get("singbox_upstream_ref") or ""
    mh_locked = base.get("mihomo_upstream_ref") or ""
    sb_update = "" if not (sb_latest and sb_locked) else ("true" if sb_latest != sb_locked else "false")
    mh_update = "" if not (mh_latest and mh_locked) else ("true" if mh_latest != mh_locked else "false")
    official_parts = []
    for label, latest, locked in (
        ("sing-box", sb_latest, sb_locked),
        ("mihomo", mh_latest, mh_locked),
    ):
        if latest and locked:
            if latest != locked:
                official_parts.append(f"{label} {latest}(锁定 {locked},有更新，仅提示)")
            else:
                official_parts.append(f"{label} {latest}(锁定)")
        elif latest:
            official_parts.append(f"{label} {latest}(锁未记录)")
        elif locked:
            official_parts.append(f"{label} 未知(锁定 {locked})")
    official_line = "官方上游:" + (" / ".join(official_parts) if official_parts else "未知")

    if kernel_changed:
        kernel_line = "内核:" + ("重编(" + ",".join(reasons) + ")" if reasons else "强制重编")
    else:
        kernel_line = "内核:未变,复用"
    rules_line = "规则库:" + (f"更新到 {obs_geo[:12]}" if rules_changed else "未变,复用")

    print(f"  {kernel_line}", file=sys.stderr)
    for r in stale_reasons:
        print(f"  停更信号:{r}", file=sys.stderr)
    if backup_line:
        print(f"  {backup_line}", file=sys.stderr)
    print(f"  {rules_line}", file=sys.stderr)

    summary = [kernel_line]
    if base_tag and obs_tag and base_tag != obs_tag:
        summary.append(f"基线锁定:构建 {base_tag}(内核锁)，上游最新 {obs_tag}(不自动升级)")
    summary.append(official_line)
    if stale_reasons:
        summary.append("停更信号:" + " / ".join(stale_reasons))
    if backup_line:
        summary.append(backup_line)
    summary.append(rules_line)

    print(f"kernel_changed={'true' if kernel_changed else 'false'}")
    # kernel_ref 是「实际会编的版本」(备份里最大那个);kernel_upstream_ref 是作者最新。
    # 两者不同就说明备份落后,不是构建出错。
    print(f"kernel_ref={build_tag}")
    print(f"kernel_upstream_ref={obs_tag}")
    print(f"kernel_tag_commit={(base.get('tag_commit') if base_tag else obs.get('tag_commit', '')) or ''}")
    print(f"kernel_asset_singbox={build_sb or obs.get('singbox_asset', '')}")
    print(f"kernel_asset_mihomo={build_mh or obs.get('mihomo_asset', '')}")
    print(f"kernel_has_source={'' if obs.get('has_source') is None else ('true' if obs.get('has_source') else 'false')}")
    print(f"kernel_stale={'true' if kernel_stale else 'false'}")
    print(f"official_singbox_ref={sb_latest}")
    print(f"official_mihomo_ref={mh_latest}")
    print(f"lock_singbox_upstream_ref={sb_locked}")
    print(f"lock_mihomo_upstream_ref={mh_locked}")
    print(f"official_singbox_update={sb_update}")
    print(f"official_mihomo_update={mh_update}")
    print(f"backup_ref={backup_ref}")
    print(f"backup_ready={'true' if backup_ready else 'false'}")
    print(f"rules_changed={'true' if rules_changed else 'false'}")
    print(f"geodata_ref={obs_geo}")
    # 一行摘要进工作流摘要;GITHUB_OUTPUT 不接受换行
    print("summary=" + ";".join(summary))


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)

    r = sub.add_parser("resolve")
    r.add_argument("--out", required=True)
    r.add_argument("--repo-kernel", default="https://github.com/liandu2024/Open-Box")
    r.add_argument("--repo-backup", default="https://github.com/timeflysoon/Open-Box")
    r.add_argument("--repo-geodata", default="https://github.com/MetaCubeX/meta-rules-dat")
    r.add_argument("--geodata-branch", default="sing")
    r.add_argument("--geodata-pin", default="", help="固定规则库提交号；空则探测 sing 分支头")
    r.add_argument("--repo-upstream-singbox", default="https://github.com/SagerNet/sing-box")
    r.add_argument("--repo-upstream-mihomo", default="https://github.com/MetaCubeX/mihomo")
    r.add_argument("--lock", default="")

    c = sub.add_parser("compare")
    c.add_argument("--state", required=True)
    c.add_argument("--observed", required=True)
    c.add_argument("--force", default="0")
    c.add_argument("--stale-days", default="90")
    c.add_argument("--lock", default="")

    args = ap.parse_args()
    try:
        resolve(args) if args.cmd == "resolve" else compare(args)
    except Exception as exc:  # 网络/仓库改名/标签消失:如实报错,别让发布带着猜测往下走
        print(f"[check-upstream] 错误:{exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
