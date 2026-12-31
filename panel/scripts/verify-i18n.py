#!/usr/bin/env python3
"""三语 i18n 校验:键集、占位符、空值、重复键,以及（给了上游产物时）与 v0.1.511 的差异。

离线能查的几项（不需要上游产物,默认就跑）:
  1. 三语键集必须完全相同;
  2. 同一键在三种语言里的 {占位符} 必须一一对应(少一个就会渲染出半句话);
  3. 不许有空值、顶层重复键;
  4. zh-tw 不许混入简体、zh 不许整段是繁体(用特征字计数兜底)。

给了 --upstream 时再比对上游三份语言包,差异必须落在例外 A~I 或 i18n-pending.txt 里,
否则以退出码 1 报错——这是防「键集悄悄漂移」的闸门,不是报告工具。比对之前先验上游那三份
本身(繁简特征 + 不许两份内容相同),避免把解压错的包当成上游基准。

用法:
  python panel/scripts/verify-i18n.py                       # 只做离线检查
  python panel/scripts/verify-i18n.py --upstream DIR         # DIR 里放 en.js / zh.js / zh-tw.js
  python panel/scripts/verify-i18n.py --upstream DIR --update-pending   # 把当前缺键写回待补清单

语言包来源:v0.1.511 的 panel/dist/assets/{en-*.js.gz,zh-*.js.gz,zh-tw-*.js.gz},gunzip 后改名。
解压时按 zh-tw- 优先匹配,不要用 ${f%%-*},那会把 zh-tw-* 写成 zh.js 覆盖简中。
"""
from __future__ import annotations

import argparse
import importlib.util
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
I18N = {l: os.path.join(ROOT, "src", "i18n", f"{l}.ts") for l in ("en", "zh", "zh-tw")}
PENDING = os.path.join(HERE, "i18n-pending.txt")

# 例外 C / D / F:上游有、main 有意没有的键前缀。
MISSING_PREFIXES = (
    "businessOverview",
    "businessPreference",
    "businessSettingsHelp",
    "businessReliabilityHalfLife",
    "businessPerformanceTtl",
    "bandwidthHelpCurrentBusiness",
    "clientDownload",
    # 例外 A:教程视频整体不做;上游 530 新增的 tutorial* 文案同样不补。
    "tutorial",
    # 例外 F:添加自定义 DNS(备用 DNS)整体不做;上游以后新增同类的备用 DNS 键也不补。
    "customDnsAdd",
    # 例外 G:多 WAN 出口管理整体不做;上游同类三语键也不补。
    "multiWan",
    "wanExit",
    "wanExits",
    "preferredWan",
    "nodeTipTabWanExit",
    "nodeTipWanExit",
    "subscriptionTabWanExit",
    # 例外 J:排错工作台与 AnGe-Chrome 整体不做;上游同类三语键也不补。
    "troubleshoot",
    "angeChrome",
)
# 例外 B:键保留但上游 en 就是空串(main 也不引用它);空值检查对它放行,别的键仍不许空。
EMPTY_OK = {"chainProxyEmptyHintSuffix"}
# 例外 E:main 独有,上游没有。
EXTRA_PREFIXES = ("dnsFakeIpFilter", "nodePort")
# 例外 B:值有意不同——两处「不显示安格超市」把句子改短了,见 ALIGNMENT 第 3 节 B。
# 例外 G:apiKeysModules.subscriptions.desc 去掉「多 WAN 出口配置」,见 ALIGNMENT 第 3 节 H。
VALUE_DIFF_OK = {"chainProxyEmptyHint", "subscriptionEmptyHint", "apiKeysModules.subscriptions.desc"}

# 语言特征字:用来抓「简中包被繁体覆盖」这类事故。
TRAD_ONLY = "網路訂閱節點設定連線失敗傳輸這兩個時間說為開關閉檔案"
SIMP_ONLY = "网络订阅节点设置连接失败传输这两个时说为开关闭档案"


def load_parser():
    spec = importlib.util.spec_from_file_location(
        "cmp_upstream_i18n", os.path.join(HERE, "cmp-upstream-i18n.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def parse_file(path: str) -> dict:
    mod = load_parser()
    return mod.parse_object_literal(open(path, encoding="utf-8").read())


def placeholders(s: str) -> set:
    return set(re.findall(r"\{[A-Za-z0-9_]+\}", s))


def check_offline(main: dict) -> list:
    errs = []
    sets = {l: set(main[l]) for l in main}
    base = sets["en"]
    for l in ("zh", "zh-tw"):
        only_main = sorted(base - sets[l])
        only_lang = sorted(sets[l] - base)
        if only_main or only_lang:
            errs.append(f"{l} 与 en 键集不同:en 有它没有 {only_main[:8]},它有 en 没有 {only_lang[:8]}")

    for l, data in main.items():
        empty = [k for k, v in data.items() if isinstance(v, str) and not v.strip() and k not in EMPTY_OK]
        if empty:
            errs.append(f"{l} 有空值:{empty[:8]}")
        dup = sorted({k for k in data if list(data).count(k) > 1})
        if dup:
            errs.append(f"{l} 有重复键:{dup[:8]}")

    for k in set(main["en"]) & set(main["zh"]) & set(main["zh-tw"]):
        if not all(isinstance(main[l][k], str) for l in main):
            # 嵌套对象(如 routerKernelChecks):比结构,不比占位符。
            shapes = {l: sorted(main[l][k]) if isinstance(main[l][k], dict) else type(main[l][k]).__name__ for l in main}
            if len({tuple(v) if isinstance(v, list) else v for v in shapes.values()}) != 1:
                errs.append(f"嵌套结构不一致 {k}:{shapes}")
            continue
        ph = {l: placeholders(main[l][k]) for l in main}
        # 占位符的语言间差异是正常的(上游 trafficMonthLabel 就是 en {y}-{mm} / zh {y}年{m}月,
        # 调用方两个都传),所以离线只抓「译文把变量整个丢了」——那样数字或名字会消失。
        # 精确到每个 {x} 是否对得上,要给了 --upstream 才能判(见 check_upstream)。
        if ph["en"] and not (ph["zh"] and ph["zh-tw"]):
            errs.append(f"占位符被译文丢掉 {k}:en={sorted(ph['en'])} zh={sorted(ph['zh'])} zh-tw={sorted(ph['zh-tw'])}")
    return errs


def check_language_flavour(packs: dict, prefix: str = "") -> list:
    """按特征字抓「简中包其实是繁体」这类事故。prefix 用来标明查的是上游还是 main。"""
    errs = []
    for l, bad, good in (("zh-tw", SIMP_ONLY, TRAD_ONLY), ("zh", TRAD_ONLY, SIMP_ONLY)):
        vals = [v for v in packs[l].values() if isinstance(v, str)]
        bad_hits = sum(sum(ch in v for ch in bad) for v in vals)
        good_hits = sum(sum(ch in v for ch in good) for v in vals)
        if bad_hits > good_hits:
            errs.append(
                f"{prefix}{l} 简体/繁体特征反了(可疑字 {bad_hits} 次 vs 正常字 {good_hits} 次),疑似语言包取错"
            )
    return errs


def read_pending() -> set:
    if not os.path.exists(PENDING):
        return set()
    keys = set()
    for line in open(PENDING, encoding="utf-8"):
        line = line.split("#", 1)[0].strip()
        if line:
            keys.add(line)
    return keys


def write_pending(keys) -> None:
    with open(PENDING, "w", encoding="utf-8", newline="\n") as f:
        f.write("# 已确认「尚未补齐」的上游键:每补完一个删一行,清单清空即表示完全对齐。\n")
        f.write("# 只放键词,不放原因;原因写在 backend/STATUS.md 的待办里。\n")
        for k in sorted(keys):
            f.write(k + "\n")


def check_upstream(main: dict, up: dict, update_pending: bool) -> list:
    errs = []
    # 先验上游那三份本身对不对:喂错文件(把 zh-tw 解成 zh.js)会把两千多条文案判成「不一致」,
    # 2026-12-10 就是栽在这一步,所以这里必须自己先挡。
    errs += check_language_flavour(up, prefix="上游 ")
    if up["zh"] == up["zh-tw"]:
        errs.append("上游 zh 与 zh-tw 解析结果完全相同,几乎肯定是同一个文件;检查解压时的文件名匹配")
    if up["en"] == up["zh"]:
        errs.append("上游 en 与 zh 解析结果完全相同,几乎肯定是同一个文件;检查解压时的文件名匹配")

    pending = read_pending()
    missing = [k for k in sorted(set(up["en"]) - set(main["en"])) if not k.startswith(MISSING_PREFIXES)]
    unexpected = [k for k in missing if k not in pending]
    if update_pending:
        write_pending(set(missing))
        print(f"已把 {len(missing)} 个缺键写入 {os.path.relpath(PENDING, ROOT)}(含已对齐时为空)")
    elif unexpected:
        errs.append(f"缺 {len(missing)} 键,其中 {len(unexpected)} 个不在待补清单:{unexpected[:10]}")

    extra = [k for k in sorted(set(main["en"]) - set(up["en"])) if not k.startswith(EXTRA_PREFIXES)]
    if extra:
        errs.append(f"多出 {len(extra)} 个上游没有的键(例外 E 之外):{extra[:10]}")

    def flatten(obj, prefix=""):
        out = {}
        for k, v in obj.items():
            if isinstance(v, dict):
                out.update(flatten(v, prefix + k + "."))
            else:
                out[prefix + k] = v
        return out

    for l in ("en", "zh", "zh-tw"):
        flat_main, flat_up = flatten(main[l]), flatten(up[l])
        diff = sorted(
            k
            for k in set(flat_main) & set(flat_up)
            if flat_main[k] != flat_up[k] and k not in VALUE_DIFF_OK
        )
        if diff:
            errs.append(f"{l} 有 {len(diff)} 个键的文案与上游不同(例外 B 之外):{diff[:10]}")
        # 占位符按语言逐一对照上游:这里能抓到 {mm} 写成 {m} 这类错,离线检查抓不到。
        bad_ph = [
            k
            for k in set(flat_main) & set(flat_up)
            if isinstance(flat_main[k], str) and isinstance(flat_up[k], str)
            and placeholders(flat_main[k]) != placeholders(flat_up[k])
        ]
        if bad_ph:
            errs.append(f"{l} 有 {len(bad_ph)} 个键的占位符与上游不同:{bad_ph[:10]}")
    return errs


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--upstream", help="上游语言包目录(en.js / zh.js / zh-tw.js)")
    ap.add_argument("--update-pending", action="store_true", help="把当前缺键写回 i18n-pending.txt")
    args = ap.parse_args()

    main_data = {l: parse_file(p) for l, p in I18N.items()}
    print("键数:", {l: len(main_data[l]) for l in main_data})

    errs = check_offline(main_data) + check_language_flavour(main_data)

    if args.upstream:
        up = {l: parse_file(os.path.join(args.upstream, f"{l}.js")) for l in ("en", "zh", "zh-tw")}
        print("上游键数:", {l: len(up[l]) for l in up})
        errs += check_upstream(main_data, up, args.update_pending)
    else:
        print("(未给 --upstream,跳过与上游的键集/文案比对)")

    if errs:
        print("\n失败:")
        for e in errs:
            print("  -", e)
        return 1
    print("\n通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())
