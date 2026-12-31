#!/usr/bin/env python3
"""发布前体积门禁(M6 第四节)。

按字节比较,不看 du 占盘:同一批文件在 ext4 / ubifs / squashfs 上占盘不同,CI 和本机会得出
不一样的数。口径说明见 size-baseline.json 的 _note。

绝对体积上限仍是硬失败;「相对上一版增长超过 5%」只输出 ::warning:: 告警,不拦发布
(2026-12-15:一次正常改动把 openbox-panel 涨了 7.3%,不该让整个发布挂掉)。
"""

import hashlib
import json
import os
import sys
import tarfile

MIB = 1048576


def mib(n):
    return f"{n / MIB:.2f} MiB"


def main():
    if len(sys.argv) != 4:
        print("用法: check-size.py <amd64|arm64> <包.tar.gz> <size-baseline.json>", file=sys.stderr)
        return 2
    arch, pkg, base_path = sys.argv[1:4]
    with open(base_path, encoding="utf-8") as fh:
        doc = json.load(fh)
    base = doc[arch]
    # 规则库的分类清单对比(第八节):少分类、总数明显减少都要拦下
    geo_rule = doc.get("geodata") or {}

    limit = base["limit"]
    current = base["current"]

    # 包内路径两种形态都认:有顶层目录(openbox-<版本>-linux-<架构>/bin/x)和没有(bin/x,
    # 上游 500 的包就是这样)。按 basename 认,同名取层级最浅的那个(openwrt/bin/ 下也有包装脚本)。
    wanted = {"sing-box", "mihomo", "openbox-panel", "openbox-core"}
    bins = {}  # name -> (size, 路径段数, 完整路径)
    info_files = {}
    geodata = 0
    geo_names = set()
    total = 0
    root_info = None  # (层级, TarInfo) 包根 BUILD-INFO.json
    with tarfile.open(pkg) as tar:
        for m in tar.getmembers():
            if not m.isfile():
                continue
            total += m.size
            parts = m.name.split("/")
            if len(parts) >= 2 and parts[-2] == "bin" and parts[-1] in wanted:
                prev = bins.get(parts[-1])
                if prev is None or len(parts) < prev[1]:
                    bins[parts[-1]] = (m.size, len(parts), m.name)
            if m.name.endswith(".srs"):
                geodata += m.size
                geo_names.add(os.path.basename(m.name)[: -len(".srs")])
            elif os.path.basename(m.name) == "geodata.tar.gz":
                # 526 布局:随包规则库打成 geodata.tar.gz,解压体积与分类要进里面数
                with tarfile.open(fileobj=tar.extractfile(m), mode="r:gz") as inner:
                    for im in inner:
                        if im.isfile() and im.name.endswith(".srs"):
                            geodata += im.size
                            geo_names.add(os.path.basename(im.name)[: -len(".srs")])
            if m.name.endswith(".BUILD-INFO.json"):
                info_files[os.path.basename(m.name)[: -len(".BUILD-INFO.json")]] = m
            if os.path.basename(m.name) == "BUILD-INFO.json":
                depth = len(parts) - 1
                if root_info is None or depth < root_info[0]:
                    root_info = (depth, m)

    fails = []
    warns = []
    notes = []
    actual_sha = {}  # 包内二进制的真实 sha256,根 BUILD-INFO 用它对账

    caps = {
        "sing-box": ("sing_box", "内核"),
        "mihomo": ("mihomo", "内核"),
        "openbox-panel": ("panel", "面板"),
    }
    for name, (key, _label) in caps.items():
        entry = bins.get(name)
        if entry is None:
            fails.append(f"包里没有 bin/{name}(打包漏了?)")
            continue
        size = entry[0]
        cap = limit[key]
        notes.append(f"  {name:<14}{size:>12}  {mib(size):>10}  上限 {mib(cap)}")
        if size > cap:
            fails.append(f"bin/{name} 是 {size} 字节({mib(size)}),超过上限 {cap} 字节({mib(cap)})")
        prev = current.get(key)
        if prev and size > prev * 1.05:
            warns.append(
                f"bin/{name} 比上一版({prev} 字节)增大 {(size / prev - 1) * 100:.1f}%,超过 5%,请在发布说明里写明原因"
            )

    # openbox-core 是自研,上游没有对应基准:只报数,不设上限(首次实编后另记基线)
    core = bins["openbox-core"][0] if "openbox-core" in bins else None
    if core is not None:
        notes.append(f"  {'openbox-core':<14}{core:>12}  {mib(core):>10}  自研,无上游基准")

    notes.append(f"  {'geodata(.srs)':<14}{geodata:>12}  {mib(geodata):>10}  上限 {mib(limit['geodata_content'])}")
    if geodata == 0:
        # 真机踩过:包能造出来但 geodata/ 是空的,装完国内直连等分流不生效
        fails.append("包里没有 .srs 规则库(INCLUDE_GEODATA=1 时必须随包)")
    elif geodata > limit["geodata_content"]:
        fails.append(
            f"规则库内容 {geodata} 字节({mib(geodata)})超过上限 {limit['geodata_content']} 字节"
        )
    prev_geo = current.get("geodata_content")
    if prev_geo and geodata > prev_geo * 1.05:
        warns.append("规则库内容比上一版增大超过 5%,请人工确认分类清单")

    # 分类清单对比(第八节):规则库每次取上游最新,上游删分类、改了目录结构,
    # 表现是「体积还正常,但某个分流引用的分类不存在了」——只看体积看不出来。
    required = geo_rule.get("required") or []
    missing = [r for r in required if r not in geo_names]
    if geo_names and missing:
        fails.append("规则库缺少默认分流要用的分类:" + "、".join(missing))
    expected = geo_rule.get("files")
    if expected and geo_names:
        ratio = float(geo_rule.get("min_ratio", 0.95))
        if len(geo_names) < expected * ratio:
            fails.append(
                f"规则库分类只有 {len(geo_names)} 份,比上一版 {expected} 份少 "
                f"{(1 - len(geo_names) / expected) * 100:.1f}%,超过阈值,须人工确认上游是不是删了分类"
            )
    notes.append(f"  {'分类数':<14}{len(geo_names):>12}  (上一版 {expected or '未记录'})")

    notes.append(f"  {'total':<14}{total:>12}  {mib(total):>10}  上限 {mib(limit['total_bytes'])}")
    if total > limit["total_bytes"]:
        fails.append(f"解压后总计 {total} 字节({mib(total)})超过上限 {mib(limit['total_bytes'])}")

    tarball = os.path.getsize(pkg)
    notes.append(f"  {'tarball':<14}{tarball:>12}  {mib(tarball):>10}  上限 {mib(limit['tarball'])}")
    if tarball > limit["tarball"]:
        fails.append(f"压缩包 {tarball} 字节({mib(tarball)})超过上限 {mib(limit['tarball'])}")

    # BUILD-INFO 自洽:打包流程不得再动二进制,否则里面的 binary_sha256 就是假凭证
    with tarfile.open(pkg) as tar:
        for name in ("sing-box", "mihomo"):
            m = info_files.get(name)
            if name not in bins:
                continue  # 上面已经报过「包里没有 bin/<名字>」
            if m is None:
                fails.append(f"包里没有 bin/{name}.BUILD-INFO.json(构建信息缺失)")
                continue
            with tar.extractfile(m) as fh:
                meta = json.load(fh)
            got = hashlib.sha256()
            with tar.extractfile(bins[name][2]) as fh:
                for chunk in iter(lambda: fh.read(1 << 20), b""):
                    got.update(chunk)
            if meta.get("binary_sha256") != got.hexdigest():
                fails.append(f"bin/{name} 的 sha256 与 BUILD-INFO.json 不一致:打包之后二进制被改过")
            # 上游的 BUILD-INFO 没有 binary_size 字段,没有就不比,别把「没写」当成「不一致」
            if meta.get("binary_size") is not None and meta["binary_size"] != bins[name][0]:
                fails.append(f"bin/{name} 的大小与 BUILD-INFO.json 不一致")
            actual_sha[name] = got.hexdigest()

        # 包根 BUILD-INFO.json:这个包由哪些层拼的(两个内核 + 规则库)。
        # 版本号不变、内容随上游变,出问题时只能靠它顺藤摸瓜,少一份就只能猜。
        if root_info is None:
            fails.append("包里没有根 BUILD-INFO.json(第七节第 2 条要求记两个内核与规则库的提交号)")
        else:
            with tar.extractfile(root_info[1]) as fh:
                root = json.load(fh)
            for name in ("sing-box", "mihomo"):
                entry = (root.get("kernels") or {}).get(name) or {}
                if not entry:
                    fails.append(f"根 BUILD-INFO.json 里没有 {name} 的记录")
                    continue
                if entry.get("binary_sha256") != actual_sha.get(name):
                    fails.append(f"根 BUILD-INFO.json 里 {name} 的 sha256 与包内二进制不一致")
            geo_meta = root.get("geodata") or {}
            if not geo_meta.get("ref"):
                fails.append("根 BUILD-INFO.json 没记规则库提交号(第八节要求每次都记)")

    print(f"[check-size] {arch} 体积(字节 / MiB):")
    print("\n".join(notes))
    # 相对上一版的增长只告警::warning:: 在 Actions 里显示为注解;不让这一步失败
    for w in warns:
        print(f"::warning::[check-size] {w}")
    if fails:
        for f in fails:
            print(f"[check-size] 失败: {f}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
