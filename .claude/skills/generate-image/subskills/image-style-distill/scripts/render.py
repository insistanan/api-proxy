# -*- coding: utf-8 -*-
"""render.py — 把 distill.json + fingerprint.json 渲染成 3:2 风格蒸馏板，并导出百图斩格式的风格档案。

用法:
    python render.py <distill.json> [--out <输出.png>] [--width 4800] [--crop x,y,w,h] [--no-archive]

distill.json 的 "fingerprint" 指向 fingerprint.py 生成的 fingerprint.json（默认取同目录的）。产出:
    <参考图所在目录>/<slug>_风格蒸馏板.png   成图（默认 4800 × 3200，可用 --out / --width 改）
    <工作目录>/preview.jpg                   2400 × 1600 预览，用来看整体版式
    <工作目录>/zoom.png                      指定 --crop 时生成：预览图坐标系的局部放大
    <工作目录>/styles/<slug>.md              风格档案，含 anchor-en / anchor-cn / negative 三个代码块，
                                             可直接被百图斩的 build_prompt.py 解析

stdout 输出 QC 报告（JSON）：缺哪个必备句、字数是否达标、明度判定与实测是否矛盾、哪些色值是目测的…，
据此修改后重跑。
"""
import argparse
import json
import math
import re
import sys
from datetime import date
from pathlib import Path

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import sd_draw as D  # noqa: E402
import sd_layout  # noqa: E402
import sd_modules as M  # noqa: E402
from sd_draw import QC  # noqa: E402

for _s in (sys.stdout, sys.stderr):
    try:
        _s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

MANDATORY_TAGS = M.MANDATORY_TAGS
CIRCLED = M.CIRCLED
ETERNAL_ITEMS = ("no artist signature", "no readable signature", "no dates", "no timestamps", "no watermark")
ETERNAL_CN = (("签名", "不要画师签名"), ("日期", "不要日期时间"), ("水印", "不要水印"))
MEASURED_TOL = 48         # 与最近一个实测色的 RGB 欧氏距离不超过它，算「实测取色」
KEY_CN = {"low": "低调", "mid": "中间调", "high": "高调"}


class DataError(Exception):
    """distill.json 内容有误。"""


def _num(v, where):
    try:
        return float(v)
    except (TypeError, ValueError):
        raise DataError("%s 应为数字，实际是 %r" % (where, v))


def _box(v, where):
    if not (isinstance(v, (list, tuple)) and len(v) == 4):
        raise DataError("%s 应为 [x0, y0, x1, y1] 四个百分数，实际是 %r" % (where, v))
    return [_num(x, where) for x in v]


def _text(v, where, required=True):
    if v is None or (isinstance(v, str) and not v.strip()):
        if required:
            raise DataError("缺少 %s" % where)
        return ""
    if not isinstance(v, str):
        raise DataError("%s 应为字符串" % where)
    return v.strip()


def _items(v, where):
    if v is None:
        return []
    if not isinstance(v, list):
        raise DataError("%s 应为列表" % where)
    return v


def _str_list(v, where):
    return [t for t in (_text(t, "%s[%d]" % (where, i), False) for i, t in enumerate(_items(v, where))) if t]


def _tags(v, where):
    """句子标签：字符串（可用 / 、分隔）或列表。"""
    if v is None or v == "":
        return []
    if isinstance(v, str):
        v = [t.strip() for t in re.split(r"[/、，,]", v) if t.strip()]
    if not isinstance(v, list):
        raise DataError("%s 应为标签字符串或列表" % where)
    return [t for t in (_text(t, where, False) for t in v) if t]


def _anchor(v, where):
    """锚定段：句子列表 [{tag, text}]。直接给整段字符串时按句切分、不带标签。"""
    if isinstance(v, str):
        return [{"tags": [], "text": s.strip()} for s in re.split(r"(?<=[。！？.!?])\s*", v) if s.strip()]
    out = []
    for i, s in enumerate(_items(v, where)):
        w = "%s[%d]" % (where, i)
        if not isinstance(s, dict):
            raise DataError("%s 应为对象" % w)
        out.append({"tags": _tags(s.get("tag"), w + ".tag"), "text": _text(s.get("text"), w + ".text")})
    return out


def _object_list(v, where, fields):
    """[{字段…}] 列表的通用校验：fields 为 (键, 是否必填)；未列出的键原样保留（如 box、hexes）。"""
    out = []
    for i, item in enumerate(_items(v, where)):
        w = "%s[%d]" % (where, i)
        if not isinstance(item, dict):
            raise DataError("%s 应为对象" % w)
        out.append(dict(item, **{key: _text(item.get(key), "%s.%s" % (w, key), req) for key, req in fields}))
    return out


def normalize(data):
    """补默认值并校验结构，返回渲染用的数据。"""
    if not isinstance(data, dict):
        raise DataError("distill.json 顶层应为 JSON 对象")
    style = data.get("style") or {}
    prov = data.get("provenance") or {}
    verdict = data.get("verdict") or {}
    neg = data.get("negative") or {}
    sf = data.get("scene_formula") or {}
    for name, obj in (("style", style), ("provenance", prov), ("verdict", verdict),
                      ("negative", neg), ("scene_formula", sf)):
        if not isinstance(obj, dict):
            raise DataError("%s 应为对象" % name)
    out = {"fingerprint": _text(data.get("fingerprint"), "fingerprint", False) or "fingerprint.json"}

    out["style"] = {
        "name_cn": _text(style.get("name_cn"), "style.name_cn"),
        "name_en": _text(style.get("name_en"), "style.name_en", False),
        "slug": _text(style.get("slug"), "style.slug", False).lower(),
        "form": _text(style.get("form"), "style.form", False) or "场景型",
        "default_ratio": _text(style.get("default_ratio"), "style.default_ratio", False)}
    if not out["style"]["slug"]:
        raise DataError("缺少 style.slug（小写字母、数字与连字符，如 retro-british-watercolor）")
    if not re.fullmatch(r"[a-z0-9]+(-[a-z0-9]+)*", out["style"]["slug"]):
        raise DataError("style.slug 只能包含小写字母、数字和连字符，实际是 %r" % out["style"]["slug"])

    out["provenance"] = {
        "author": _text(prov.get("author"), "provenance.author"),
        "confidence": _text(prov.get("confidence"), "provenance.confidence", False) or "未知",
        "basis": _str_list(prov.get("basis"), "provenance.basis"),
        "lineage": _text(prov.get("lineage"), "provenance.lineage"),
        "lineage_traits": _str_list(prov.get("lineage_traits"), "provenance.lineage_traits"),
        "content_traits": _text(prov.get("content_traits"), "provenance.content_traits", False) or "无",
        "name_rule": _text(prov.get("name_rule"), "provenance.name_rule", False)
        or "锚定段与提示词中绝不出现任何画师姓名",
        "artist_names": _str_list(prov.get("artist_names"), "provenance.artist_names")}
    if out["provenance"]["confidence"] not in ("确认", "高置信", "未知"):
        raise DataError("provenance.confidence 只能是 确认 / 高置信 / 未知，实际是 %r" % prov.get("confidence"))

    out["verdict"] = {"key": _text(verdict.get("key"), "verdict.key"),
                      "points": _str_list(verdict.get("points"), "verdict.points")}
    if out["verdict"]["key"] not in KEY_CN:
        raise DataError("verdict.key 只能是 low / mid / high，实际是 %r" % verdict.get("key"))

    roles = []
    for r in _object_list(data.get("palette_roles"), "palette_roles", (("role", True), ("note", False))):
        hexes = [h.upper() for h in _str_list(r.get("hexes"), "palette_roles.hexes")]
        for h in hexes:
            hex_to_rgb(h)
        roles.append(dict(r, hexes=hexes))
    out["palette_roles"] = roles

    zooms = []
    for z in _object_list(data.get("zooms"), "zooms", (("ref", True), ("title", True), ("note", False))):
        zooms.append(dict(z, box=_box(z.get("box"), "zooms.box")))
    out["zooms"] = zooms
    out["table"] = _object_list(data.get("table"), "table", (("dim", True), ("trait", True), ("evidence", True)))

    out["not_seen"] = _text(data.get("not_seen"), "not_seen", False)
    out["skeleton"] = _str_list(data.get("skeleton"), "skeleton")
    out["variable"] = _str_list(data.get("variable"), "variable")
    out["anchor_en"] = _anchor(data.get("anchor_en"), "anchor_en")      # 英文版可选：写了就进档案，不上板
    out["anchor_cn"] = _anchor(data.get("anchor_cn"), "anchor_cn")
    if not out["anchor_cn"]:
        raise DataError("缺少 anchor_cn（中文锚定段，按句打标签）")

    generic = _str_list(neg.get("generic"), "negative.generic")
    inferred = _str_list(neg.get("inferred"), "negative.inferred")
    present = {g.lower() for g in generic}
    if generic or inferred:         # 写了英文版才补齐通用项；没写就留空，档案里不导出 negative 代码块
        generic = generic + [e for e in ETERNAL_ITEMS if e not in present]
    out["negative"] = {"generic": generic, "inferred": inferred}
    cn = _str_list(data.get("negative_cn"), "negative_cn")
    if not cn:
        raise DataError("缺少 negative_cn（中文负面清单）")
    for word, item in ETERNAL_CN:          # 签名 / 日期时间 / 水印 三条中文版永远保留
        if not any(word in c for c in cn):
            cn.append(item)
    out["negative_cn"] = cn

    out["scene_formula"] = {
        "intro": _text(sf.get("intro"), "scene_formula.intro"),
        "light_types": _str_list(sf.get("light_types"), "scene_formula.light_types"),
        "recipes": [], "example": {}}
    for i, rc in enumerate(_items(sf.get("recipes"), "scene_formula.recipes")):
        w = "scene_formula.recipes[%d]" % i
        if not isinstance(rc, dict):
            raise DataError("%s 应为对象" % w)
        out["scene_formula"]["recipes"].append({
            "name": _text(rc.get("name"), w + ".name"), "use": _text(rc.get("use"), w + ".use", False),
            "ratio": _text(rc.get("ratio"), w + ".ratio", False), "lines": _str_list(rc.get("lines"), w + ".lines")})
    ex = sf.get("example") if isinstance(sf.get("example"), dict) else {}
    out["scene_formula"]["example"] = {"title": _text(ex.get("title"), "scene_formula.example.title", False),
                                       "text": _text(ex.get("text"), "scene_formula.example.text", False)}
    out["translations"] = _object_list(data.get("translations"), "translations", (("topic", True), ("scene", True)))
    out["rules"] = _object_list(data.get("rules"), "rules", (("label", True), ("text", True)))
    captions = data.get("captions") if isinstance(data.get("captions"), dict) else {}
    out["captions"] = {str(k): _text(v, "captions", False) for k, v in captions.items()}
    return out


def hex_to_rgb(value):
    v = str(value).strip().lstrip("#")
    if not re.fullmatch(r"[0-9A-Fa-f]{6}", v):
        raise DataError("色值 %r 应为 #RRGGBB 格式" % value)
    return tuple(int(v[i:i + 2], 16) for i in (0, 2, 4))


def resolve_roles(roles, fp):
    """给每个角色色值标注「实测」还是「目测」：看它离最近的实测色板颜色有多远。"""
    measured = [c["rgb"] for c in fp["pooled"]["palette"]]
    for r in fp["refs"]:
        measured += [c["rgb"] for c in r["image"]["palette"]]
        for p in r.get("panels", []):
            measured += [c["rgb"] for c in p["palette"]]
    out = []
    for role in roles:
        hexes = []
        for h in role["hexes"]:
            rgb = hex_to_rgb(h)
            dist = min(math.dist(rgb, tuple(c)) for c in measured)
            hexes.append({"hex": h, "rgb": rgb, "measured": dist <= MEASURED_TOL, "distance": round(dist)})
        out.append(dict(role, hexes=hexes))
    return out


def anchor_text(sentences, lang):
    return (" " if lang == "en" else "").join(s["text"] for s in sentences if s["text"])


def word_count(text):
    return len(re.findall(r"[A-Za-z][A-Za-z'’\-]*", text))


def _sanity_check(d, fp, roles, qc):
    """条数、必备句、字数、名字纪律、明度判定——渲染器不硬拦，只提示。"""
    for value, lo, hi, label in ((d["zooms"], 3, 5, "放大区域"), (d["skeleton"], 5, 7, "骨架特征"),
                                 (d["variable"], 2, 4, "可变特征"), (d["translations"], 3, 7, "场景段示例"),
                                 (d["rules"], 4, 6, "使用规则"), (d["verdict"]["points"], 2, 3, "指纹结论"),
                                 (d["provenance"]["basis"], 2, 5, "判断依据"), (roles, 3, 6, "色板角色")):
        if not lo <= len(value) <= hi:
            qc.warn("%s建议 %d 到 %d 条，当前 %d 条" % (label, lo, hi, len(value)))
    for z in d["zooms"]:
        x0, y0, x1, y1 = z["box"]
        if not (0 <= x0 < x1 <= 100 and 0 <= y0 < y1 <= 100) or x1 - x0 < 3 or y1 - y0 < 3:
            qc.warn("放大区域「%s」的 box=%s 越界或过小（应是占 source 图的百分比，宽高至少 3）" % (z["title"], z["box"]))
    if not d["scene_formula"]["recipes"]:
        qc.warn("scene_formula.recipes 为空，05 场景段配方模块只有说明和光型选项")
    if len(d["negative_cn"]) < 15:
        qc.warn("中文负面清单只有 %d 条，偏少：通用清单之外，还要把「参考图里看不到的东西」逐条反推进去" % len(d["negative_cn"]))

    cn = anchor_text(d["anchor_cn"], "cn")
    if "{ratio}" not in cn:
        qc.warn("02 锚定段缺少 {ratio} 占位符")
    tags_cn = [t for s in d["anchor_cn"] for t in s["tags"]]
    for t in MANDATORY_TAGS:
        if t not in tags_cn:
            qc.warn("02 锚定段缺少「%s」句——五个必备句缺一句不合格" % t)

    hay = (cn + " " + " ".join(d["negative_cn"])).lower()
    if d["anchor_en"]:                       # 英文版只在写了的时候检查
        en = anchor_text(d["anchor_en"], "en")
        words = word_count(en)
        # 规范是 80–150 词；百图斩自带档案实测 117–198 词，所以只在明显偏离时才警告
        if words < 80:
            qc.warn("英文锚定段共 %d 词，低于规范下限 80 词" % words)
        elif words > 200:
            qc.warn("英文锚定段共 %d 词，超过 200 词，出图工具会稀释关键约束，请删减到 150 词左右" % words)
        if "{ratio}" not in en:
            qc.warn("英文锚定段缺少 {ratio} 占位符")
        tags_en = [t for s in d["anchor_en"] for t in s["tags"]]
        for t in MANDATORY_TAGS:
            if t not in tags_en:
                qc.warn("英文锚定段缺少「%s」句" % t)
        seq_en, seq_cn = [tuple(s["tags"]) for s in d["anchor_en"]], [tuple(s["tags"]) for s in d["anchor_cn"]]
        if seq_en != seq_cn:
            qc.warn("中英锚定段的句子数量或标签顺序不一致（EN %d 句 / CN %d 句），应逐句对应" % (len(seq_en), len(seq_cn)))
        if not d["negative"]["inferred"]:
            qc.warn("写了英文锚定段，但没有英文负面约束 negative——风格档案里的 negative 代码块会缺失")
        hay += " " + (en + " " + " ".join(d["negative"]["generic"] + d["negative"]["inferred"])).lower()
    else:
        qc.note("english_prompts_skipped", "未提供 anchor_en / negative：板上只有中文；风格档案也不含英文代码块，"
                                           "要用百图斩的 build_prompt.py 解析需补上英文版")
    for name in d["provenance"]["artist_names"]:
        if name.lower() in hay:
            qc.warn("锚定段或负面约束里出现了作者姓名「%s」，违反名字纪律" % name)

    pooled, key = fp["pooled"], d["verdict"]["key"]
    if pooled.get("auto_key") and pooled["auto_key"] != key:
        if key == "high" and pooled["bright"] < 45:
            qc.warn("verdict.key 判为高调，但实测亮部只占 %.1f%%（高调应 ≥ 65%%），请对照指纹表重判" % pooled["bright"])
        elif key == "low" and pooled["dark"] < 35:
            qc.warn("verdict.key 判为低调，但实测暗部只占 %.1f%%（低调应 ≥ 45%%），请对照指纹表重判" % pooled["dark"])
        elif key == "mid" and (pooled["bright"] >= 65 or pooled["dark"] >= 45):
            qc.warn("verdict.key 判为中间调，但实测亮部 %.1f%% / 暗部 %.1f%%，请对照指纹表重判"
                    % (pooled["bright"], pooled["dark"]))
        else:
            qc.note("key_differs_from_auto", "脚本按阈值判 %s，模型综合各格判 %s" % (pooled["auto_key"], key))
    guessed = [h["hex"] for r in roles for h in r["hexes"] if not h["measured"]]
    if guessed:
        qc.note("palette_guessed", "色板里 %d 个色值在实测色板中找不到近似色（%s），板上标为目测色：小面积点缀色可以目测，"
                                   "但大面积主色应从 fingerprint.json 的 palette 里取" % (len(guessed), " ".join(guessed)))


def _cell(text):
    return str(text).replace("|", "\\|").replace("\n", " ")


def _wrap_items(items, width=116):
    """把负面条目按逗号连成若干行，每行不超过 width 个字符。"""
    lines, cur = [], ""
    for it in items:
        cand = it if not cur else cur + ", " + it
        if cur and len(cand) > width:
            lines.append(cur + ",")
            cur = it
        else:
            cur = cand
    if cur:
        lines.append(cur)
    return lines


def export_archive(d, fp, roles, path):
    """按百图斩风格档案的结构写 Markdown：三个带语言标记的代码块是硬约定。"""
    p, style = d["provenance"], d["style"]
    L = []
    L.append("# 风格档案 · %s（%s）" % (style["name_cn"], style["name_en"] or style["slug"]))
    L.append("")
    L.append("参考图：" + "、".join(
        "`%s`（%d×%d%s%s）" % (
            r["original"].replace("\\", "/").rsplit("/", 1)[-1], r["width"], r["height"],
            "，crop %s" % r["crop"] if r.get("crop") else "",
            "，%d 格：接缝 y=%s" % (len(r["panels"]), " / ".join(str(s) for s in r["seams_px"])) if r.get("panels") else "")
        for r in fp["refs"]) + "。")
    L.append("")
    L.append("> 本档案由「图片风格蒸馏」skill 生成：〇 量化指纹为脚本实测（可复核），其余为对参考图的目检结论，以参考图为准。")
    L.append("")
    L.append("## 负一、溯源识人（第 0 步产物）")
    L.append("")
    L.append("| 项 | 结论 |")
    L.append("|----|------|")
    L.append("| 作者判断 | **%s**（置信度：%s） |" % (_cell(p["author"]), p["confidence"]))
    L.append("| 判断依据 | %s |" % _cell("".join(CIRCLED[i] + t for i, t in enumerate(p["basis"][:10]))))
    L.append("| 风格谱系 | **%s** |" % _cell(p["lineage"]))
    L.append("| 谱系通用特征 | %s |" % _cell("".join(CIRCLED[i] + t for i, t in enumerate(p["lineage_traits"][:10]))))
    L.append("| 内容特征（禁止进档案） | %s |" % _cell(p["content_traits"]))
    L.append("| 名字纪律 | %s |" % _cell(p["name_rule"]))
    L.append("")

    rows = []      # (格, 指标, 宽, 高)
    for r in fp["refs"]:
        if r.get("panels"):
            rows += [(x["label"], x, x["box_px"][2] - x["box_px"][0], x["box_px"][3] - x["box_px"][1])
                     for x in r["panels"]]
        else:
            rows.append((r["id"], r["image"], r["width"], r["height"]))
    L.append("## 〇、量化指纹（%s，可复核）" % ("脚本按格实测 %d 格" % len(rows)
                                           if any(r.get("panels") for r in fp["refs"]) else "脚本整图实测"))
    L.append("")
    seam = "；".join("%s 图 y=%s（峰值 %s，基线 %s）" % (
        r["id"], " / ".join(str(s) for s in r["seams_px"]),
        " / ".join("%.1f" % s for s in r["seam_scores"]["peaks"]), r["seam_scores"]["baseline"])
        for r in fp["refs"] if r.get("seams_px"))
    scope = ("按相邻行逐像素差异定位格间接缝（%s）后逐格计算" % seam) if seam else "按整图计算"
    L.append("统计口径：%s。明度阈值 暗部<80 / 中间 80–180 / 亮部≥180。暖光%% = 色相 10–50°、S≥0.45、V≥0.6 的像素占比；"
             "冷影%% = 色相 190–260°、S≥0.3、V<0.6 的占比。" % scope)
    L.append("")
    L.append("| 格 | 内容 | 宽x高 | 亮部% | 中间% | 暗部% | Y中位 | S中位 | S_p90 | 高饱和% | 暖光% | 冷影% | 暖Y / 冷Y |")
    L.append("|----|------|-------|------|------|------|------|------|------|--------|------|------|-----------|")

    def mrow(name, caption, size, m):
        return "| %s | %s | %s | %s | %s | **%s** | %d | %.3f | %.3f | %s | %s | %s | %s / %s |" % (
            name, _cell(caption), size, m["bright"], m["mid"], m["dark"], m["y_median"], m["s_median"], m["s_p90"],
            m["hsat"], m["warm"], m["cool"], "–" if m["warm_y"] is None else m["warm_y"],
            "–" if m["cool_y"] is None else m["cool_y"])

    for name, m, pw, ph in rows:
        L.append(mrow(name, d["captions"].get(name, ""), "%d×%d" % (pw, ph), m))
    L.append(mrow("合并", "全部样本", "—", fp["pooled"]))
    L.append("")
    L.append("**明度基调：%s**。结论：" % M.KEY_FULL[d["verdict"]["key"]])
    for pt in d["verdict"]["points"]:
        L.append("- " + pt)
    L.append("")
    L.append("**主色板（中位切分 8 色，按角色归并）**：合并 8 色 %s。" % " ".join(
        "`%s` %.1f%%" % (c["hex"].lower(), c["share"]) for c in fp["pooled"]["palette"]))
    L.append("")
    L.append("| 角色 | 色 | 说明 |")
    L.append("|------|-----|------|")
    for role in roles:
        L.append("| %s | %s | %s |" % (_cell(role["role"]), " ".join(
            "`%s`%s" % (h["hex"].lower(), "" if h["measured"] else "（目测）") for h in role["hexes"]), _cell(role["note"])))
    L.append("")

    L.append("## 一、风格要素拆解（逐区域放大目检，带证据）")
    L.append("")
    if d["table"]:
        L.append("| 维度 | 特征 | 证据（图中位置） |")
        L.append("|------|------|------------------|")
        for row in d["table"]:
            L.append("| %s | %s | %s |" % (_cell(row["dim"]), _cell(row["trait"]), _cell(row["evidence"])))
        L.append("")
    L.append("- **骨架特征（进锚定段）**：%s" % "；".join(d["skeleton"]))
    L.append("- **可变特征（进场景段）**：%s" % "；".join(d["variable"]))
    L.append("")
    if d["not_seen"]:
        L.append("**参考图里看不到的东西（负面约束反推依据）**：%s" % d["not_seen"])
        L.append("")
    if d["zooms"]:
        L.append("逐区域放大目检：")
        L.append("")
        for i, z in enumerate(d["zooms"]):
            x0, y0, x1, y1 = z["box"]
            L.append("%d. **%s**（%s，x %g–%g / y %g–%g）：%s" % (i + 1, z["title"], z["ref"], x0, x1, y0, y1, z["note"]))
        L.append("")

    L.append("## 二、风格锚定段")
    L.append("")
    en_anchor = anchor_text(d["anchor_en"], "en")
    en_neg = d["negative"]["generic"] + d["negative"]["inferred"]
    if not (en_anchor and en_neg):
        L.append("> 未提供英文锚定段或英文负面约束，这里只有中文代码块；要用百图斩的 `build_prompt.py` 解析，"
                 "请在 distill.json 里补 `anchor_en` 与 `negative` 后重新渲染。")
        L.append("")
    if en_anchor:
        L += ["```anchor-en", en_anchor, "```", ""]
    L += ["```anchor-cn", anchor_text(d["anchor_cn"], "cn"), "```", ""]
    if en_neg:
        items = d["negative"]["generic"] + [x for x in d["negative"]["inferred"]
                                             if x.lower() not in {g.lower() for g in d["negative"]["generic"]}]
        L += ["```negative"] + _wrap_items(items) + ["```", ""]
    L += ["```negative-cn", "、".join(d["negative_cn"]) + "。", "```", ""]

    sf = d["scene_formula"]
    L.append("## 三、场景描述写法与硬约束")
    L.append("")
    if sf["intro"]:
        L.append(sf["intro"])
        L.append("")
    if sf["light_types"]:
        L.append("- **光型**（每个场景写明光源与光型）：" + " / ".join(sf["light_types"]))
    for rc in sf["recipes"]:
        L.append("- **%s**%s：" % (rc["name"], "（%s）" % rc["use"] if rc["use"] else ""))
        L.append("")
        L.append("```")
        L += rc["lines"]
        L += ["```", ""]
        if rc["ratio"]:
            L.append("  画幅：%s" % rc["ratio"])
    if sf["example"]["text"]:
        L.append("")
        L.append("**示例场景段**%s：`%s`" % (" · " + sf["example"]["title"] if sf["example"]["title"] else "",
                                         sf["example"]["text"]))
    L.append("")
    for r in d["rules"]:
        L.append("- **%s**：%s" % (r["label"], r["text"]))
    L.append("")
    L.append("## 四、抽象概念 → 场景转译速查（本风格）")
    L.append("")
    L.append("| 文章主题 | 场景化写法示例 |")
    L.append("|----------|----------------|")
    for t in d["translations"]:
        L.append("| %s | %s |" % (_cell(t["topic"]), _cell(t["scene"])))
    L.append("")
    L.append("## 五、默认画幅")
    L.append("")
    L.append(style["default_ratio"] or "按用途决定，锚定段不约束。")
    L.append("")
    L.append("## 六、回修记录")
    L.append("")
    L.append("- （出样张后对照 style-audit-checklist 十项核验，回修记在这里）")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("\n".join(L) + "\n", encoding="utf-8")
    return path


def render(distill_path, out_path=None, width=D.W, crop=None, archive=True):
    distill_path = Path(distill_path).resolve()
    try:
        data = normalize(json.loads(distill_path.read_text(encoding="utf-8-sig")))
    except json.JSONDecodeError as e:
        raise DataError("distill.json 不是合法 JSON（第 %s 行第 %s 列：%s）" % (e.lineno, e.colno, e.msg))
    except OSError as e:
        raise DataError("读不到 distill.json：%s" % e)
    qc = QC()

    fp_path = Path(data["fingerprint"])
    if not fp_path.is_absolute():
        fp_path = distill_path.parent / fp_path
    if not fp_path.is_file():
        raise DataError("找不到 fingerprint.json：%s（请先运行 fingerprint.py）" % fp_path)
    fp = json.loads(fp_path.read_text(encoding="utf-8"))
    work = Path(fp["work_dir"])
    refs = fp["refs"]
    for z in data["zooms"]:
        if z["ref"] not in {r["id"] for r in refs}:
            raise DataError("zooms 里「%s」的 ref=%r 不存在，可用的 id：%s"
                            % (z["title"], z["ref"], " / ".join(r["id"] for r in refs)))

    roles = resolve_roles(data["palette_roles"], fp)
    _sanity_check(data, fp, roles, qc)
    rects = sd_layout.compute()
    style, prov = data["style"], data["provenance"]
    n_panels = sum(len(r.get("panels", [])) for r in refs)
    today = date.today().isoformat()
    chips = ["明度基调 %s" % M.KEY_FULL[data["verdict"]["key"]], "形态 %s" % style["form"], "溯源 %s" % prov["confidence"]]
    facts = ["%d 张参考图" % len(refs)]
    if n_panels:                    # 有分格的图按格计数，没分格的图各算一格
        facts.append("%d 格样本" % (n_panels + sum(1 for r in refs if not r.get("panels"))))
    facts.append(" / ".join("%d × %d" % (r["width"], r["height"]) for r in refs))
    if style["default_ratio"]:
        facts.append("默认画幅 " + style["default_ratio"][:36])
    facts.append("实测于 " + today)
    info = {"chips": chips, "facts": facts, "date": today,
            "left": "参考图  " + " · ".join(r["original"].replace("\\", "/").rsplit("/", 1)[-1] for r in refs)}

    en_text = anchor_text(data["anchor_en"], "en")
    b = D.Board(D.make_background())
    M.draw_header(b, data, info)
    M.draw_refs(b, rects["refs"], refs, data["zooms"], qc)
    M.draw_anchor(b, rects["anchor"], data["anchor_cn"], qc)
    M.draw_negative(b, rects["negative"], data["negative_cn"], data["not_seen"], qc)
    M.draw_formula(b, rects["formula"], data["scene_formula"], qc)
    M.draw_translations(b, rects["translations"], data["translations"], qc)
    M.draw_rules(b, rects["rules"], data["rules"], qc)
    M.draw_band_label(b, rects["band_label"], "依据 · 来图识别 SOP 第 0–3 步", "提示词由以下证据推出 · 实测数字来自 fingerprint.py")
    M.draw_provenance(b, rects["provenance"], prov, qc)
    M.draw_fingerprint(b, rects["fingerprint"], fp, data["verdict"], roles, qc)
    M.draw_zooms(b, rects["zooms"], refs, data["zooms"], qc)
    M.draw_skeleton(b, rects["skeleton"], data["skeleton"], data["variable"],
                    "" if prov["content_traits"] == "无" else prov["content_traits"], qc)
    M.draw_footer(b, info)

    board = b.compose()
    if width != D.W:
        board = board.resize((width, round(width * D.H / D.W)), Image.LANCZOS)
    out_path = Path(out_path) if out_path else work.parent / ("%s_风格蒸馏板.png" % style["slug"])
    out_path.parent.mkdir(parents=True, exist_ok=True)
    board.save(out_path, compress_level=5)
    board.resize((2400, 1600), Image.LANCZOS).save(work / "preview.jpg", quality=90)
    zoom_out = None
    if crop:
        x, y, w_, h_ = (int(round(float(v) * board.width / 2400)) for v in crop.split(","))
        zoom_out = work / "zoom.png"
        board.crop((x, y, x + w_, y + h_)).save(zoom_out)
    archive_path = None
    if archive:
        archive_path = export_archive(data, fp, roles, work / "styles" / ("%s.md" % style["slug"]))

    report = {"board": str(out_path), "size": list(board.size), "preview": str(work / "preview.jpg"),
              "zoom": str(zoom_out) if zoom_out else None, "archive": str(archive_path) if archive_path else None,
              "anchor_words": word_count(en_text) if en_text else None,
              "palette": [{"role": r["role"], "hexes": [{"hex": h["hex"], "source": "measured" if h["measured"] else "guessed",
                                                         "distance": h["distance"]} for h in r["hexes"]]} for r in roles],
              "notes": qc.notes, "warnings": qc.warnings}
    return report


def main():
    ap = argparse.ArgumentParser(description="把 distill.json 渲染成 3:2 风格蒸馏板，并导出风格档案")
    ap.add_argument("distill", help="distill.json 路径")
    ap.add_argument("--out", help="成图保存路径（默认：参考图所在目录下的「<slug>_风格蒸馏板.png」）")
    ap.add_argument("--width", type=int, default=D.W, help="成图宽度，默认 4800（高按 3:2 自动计算）")
    ap.add_argument("--crop", help="额外输出局部放大图，格式 x,y,w,h（2400×1600 预览图坐标系）")
    ap.add_argument("--no-archive", action="store_true", help="不导出 styles/<slug>.md")
    args = ap.parse_args()
    try:
        report = render(args.distill, args.out, args.width, args.crop, not args.no_archive)
    except DataError as e:
        sys.exit("distill.json 有误：%s" % e)
    print(json.dumps(report, ensure_ascii=False, indent=1))
    if report["warnings"]:
        sys.stderr.write("发现 %d 个需要修正的问题，见 warnings。\n" % len(report["warnings"]))


if __name__ == "__main__":
    main()
