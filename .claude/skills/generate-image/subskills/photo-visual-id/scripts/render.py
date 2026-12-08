# -*- coding: utf-8 -*-
"""render.py — 把 analysis.json 渲染成 16:9 视觉分析板。

用法:
    python render.py <analysis.json> [--out <输出.png>] [--width 3840] [--crop x,y,w,h]

analysis.json 的 "image" 指向 prep.py 生成的 source.png。产出:
    <原图同目录>/<原图名>_视觉分析板.png   成图（默认 3840 × 2160，可用 --out / --width 改）
    <工作目录>/preview.jpg                  1920 × 1080 预览，用来看整体版式
    <工作目录>/qc_hero.png                  原图标注区的 100% 裁切，用来核对锚点与卡片位置
    <工作目录>/zoom.png                     指定 --crop 时生成：预览图坐标系的局部放大

stdout 输出 QC 报告（JSON）：文字溢出、卡片重叠、实际采样到的色值等，据此修改后重跑。
"""
import argparse
import colorsys
import json
import sys
from datetime import date
from pathlib import Path

import numpy as np
from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import pv_draw as D  # noqa: E402
import pv_layout  # noqa: E402
import pv_modules as M  # noqa: E402
from pv_draw import QC  # noqa: E402

for _s in (sys.stdout, sys.stderr):
    try:
        _s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

GUIDE_TYPES = ("thirds", "golden", "diagonal", "line", "curve", "rect", "circle", "focus", "point", "axis")


class DataError(Exception):
    """analysis.json 内容有误。"""


def _num(v, where):
    try:
        return float(v)
    except (TypeError, ValueError):
        raise DataError("%s 应为数字，实际是 %r" % (where, v))


def _pt(v, where):
    if not (isinstance(v, (list, tuple)) and len(v) == 2):
        raise DataError("%s 应为 [x, y] 两个百分数，实际是 %r" % (where, v))
    return [_num(v[0], where + "[0]"), _num(v[1], where + "[1]")]


def _box(v, where):
    if not (isinstance(v, (list, tuple)) and len(v) == 4):
        raise DataError("%s 应为 [x0, y0, x1, y1] 四个百分数，实际是 %r" % (where, v))
    return [_num(x, where) for x in v]


def _text(v, where, required=True):
    if v is None:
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


def normalize(data):
    """补默认值并校验结构，返回渲染用的数据。"""
    if not isinstance(data, dict):
        raise DataError("analysis.json 顶层应为 JSON 对象")
    out = {"image": _text(data.get("image"), "image"), "title": _text(data.get("title"), "title"),
           "subtitle": _text(data.get("subtitle"), "subtitle", False),
           "meta": [t for t in (_text(t, "meta[]", False) for t in _items(data.get("meta"), "meta")) if t][:3],
           "show_crop_locators": data.get("show_crop_locators", True) is not False}
    if not out["image"]:
        raise DataError("缺少 image（prep.py 生成的 source.png 路径）")

    out["annotations"] = []
    for i, a in enumerate(_items(data.get("annotations"), "annotations")):
        w = "annotations[%d]" % i
        if not isinstance(a, dict):
            raise DataError("%s 应为对象" % w)
        out["annotations"].append({
            "title": _text(a.get("title"), w + ".title"), "text": _text(a.get("text"), w + ".text", False),
            "point": _pt(a.get("point"), w + ".point"), "label": _pt(a.get("label"), w + ".label"),
            "corner": a.get("corner", "tl"),
            "width": None if a.get("width") is None else _num(a["width"], w + ".width")})
        if out["annotations"][-1]["corner"] not in ("tl", "tr", "bl", "br"):
            raise DataError("%s.corner 只能是 tl / tr / bl / br，实际是 %r" % (w, a.get("corner")))

    out["keywords"] = [{"tag": _text(k.get("tag"), "keywords[%d].tag" % i),
                        "text": _text(k.get("text"), "keywords[%d].text" % i, False)}
                       for i, k in enumerate(_items(data.get("keywords"), "keywords"))]

    comp = data.get("composition") or {}
    out["composition"] = {
        "line_detail": comp.get("line_detail", "medium"),
        "guides": _items(comp.get("guides"), "composition.guides"),
        "notes_composition": _text(comp.get("notes_composition"), "composition.notes_composition", False),
        "notes_camera": _text(comp.get("notes_camera"), "composition.notes_camera", False)}
    if out["composition"]["line_detail"] not in ("low", "medium", "high"):
        raise DataError("composition.line_detail 只能是 low / medium / high")
    for i, g in enumerate(out["composition"]["guides"]):
        w = "composition.guides[%d]" % i
        if g.get("type") not in GUIDE_TYPES:
            raise DataError("%s.type 只能是 %s，实际是 %r" % (w, " / ".join(GUIDE_TYPES), g.get("type")))
        for key in ("from", "to", "at", "curve"):
            if key in g:
                _pt(g[key], "%s.%s" % (w, key))
        for key in ("box",):
            if key in g:
                _box(g[key], "%s.%s" % (w, key))
        if "points" in g:
            for j, p in enumerate(g["points"]):
                _pt(p, "%s.points[%d]" % (w, j))

    out["details"] = []
    for i, d in enumerate(_items(data.get("details"), "details")):
        w = "details[%d]" % i
        out["details"].append({"title": _text(d.get("title"), w + ".title"), "note": _text(d.get("note"), w + ".note", False),
                               "box": _box(d.get("box"), w + ".box")})

    light = data.get("light") or {}
    out["light"] = {"diagram": None, "items": [
        {"tag": _text(it.get("tag"), "light.items[%d].tag" % i), "text": _text(it.get("text"), "light.items[%d].text" % i, False)}
        for i, it in enumerate(_items(light.get("items"), "light.items"))]}
    diag = light.get("diagram")
    if isinstance(diag, dict) and diag.get("from") is not None and diag.get("to") is not None:
        out["light"]["diagram"] = {"from": _pt(diag["from"], "light.diagram.from"), "to": _pt(diag["to"], "light.diagram.to")}

    prompts = data.get("prompts") or {}
    out["prompts"] = {"zh": _text(prompts.get("zh"), "prompts.zh", False), "en": _text(prompts.get("en"), "prompts.en", False)}
    out["_palette"] = _items(data.get("palette"), "palette")
    return out


def sample_color(img, pt):
    """在原图上取一个小 patch 的平均色，保证色卡来自画面本身。"""
    w, h = img.size
    r = max(3, round(min(w, h) * 0.012))
    cx, cy = _num(pt[0], "sample[0]") / 100 * w, _num(pt[1], "sample[1]") / 100 * h
    patch = img.crop((max(0, round(cx - r)), max(0, round(cy - r)), min(w, round(cx + r) + 1), min(h, round(cy + r) + 1)))
    return tuple(int(round(v)) for v in np.asarray(patch, dtype=np.float32).reshape(-1, 3).mean(axis=0))


def hex_to_rgb(value):
    v = str(value).strip().lstrip("#")
    if len(v) != 6:
        raise DataError("色值 %r 应为 #RRGGBB 格式" % value)
    try:
        return tuple(int(v[i:i + 2], 16) for i in (0, 2, 4))
    except ValueError:
        raise DataError("色值 %r 不是合法的十六进制" % value)


def describe(rgb):
    """把采样色转成一句可核对的描述（如「红 · 高饱和 · 中等明度」）。
    颜色名是模型起的，色值是图上采的——两者对不上就说明采样点偏了。"""
    hue, sat, val = colorsys.rgb_to_hsv(*(c / 255 for c in rgb))
    degree = hue * 360
    if sat < 0.12:
        name = "中性灰"
    elif degree < 15 or degree >= 345:
        name = "红"
    elif degree < 40:
        name = "橙"
    elif degree < 65:
        name = "黄"
    elif degree < 160:
        name = "绿"
    elif degree < 200:
        name = "青"
    elif degree < 255:
        name = "蓝"
    else:
        name = "紫"
    sat_level = "低饱和" if sat < 0.3 else ("中饱和" if sat < 0.6 else "高饱和")
    light = "暗" if val < 0.35 else ("中等明度" if val < 0.7 else "亮")
    return "%s · %s · %s" % (name, sat_level, light)


def resolve_palette(raw, img, qc):
    swatches = []
    for i, s in enumerate(raw):
        w = "palette[%d]" % i
        if not isinstance(s, dict):
            raise DataError("%s 应为对象" % w)
        name = _text(s.get("name"), w + ".name")
        if s.get("sample") is not None:
            rgb, source = sample_color(img, _pt(s["sample"], w + ".sample")), "sample"
        elif s.get("hex"):
            rgb, source = hex_to_rgb(s["hex"]), "hex"
        else:
            raise DataError("%s 需要 sample: [x, y] 或 hex: \"#RRGGBB\" 二选一" % w)
        swatches.append({"name": name, "usage": _text(s.get("usage"), w + ".usage", False),
                         "rgb": rgb, "hex": "#%02X%02X%02X" % rgb, "source": source, "desc": describe(rgb)})
    return swatches


def _sanity_check(data, swatches, img, hero, qc):
    """条数与篇幅是否在版式吃得下的范围内。渲染器不会硬拦，只提示。"""
    for value, lo, hi, label in ((data["annotations"], 5, 8, "原图标注"), (data["keywords"], 7, 9, "核心关键词"),
                                 (data["details"], 4, 6, "关键细节"), (data["light"]["items"], 3, 6, "光影条目"),
                                 (swatches, 6, 6, "配色")):
        if not lo <= len(value) <= hi:
            qc.warn("%s建议 %d 条%s，当前 %d 条" % (label, lo, "" if lo == hi else "到 %d 条" % hi, len(value)))
    for text, label in ((data["prompts"]["zh"], "中文提示词"), (data["prompts"]["en"], "英文提示词"),
                        (data["composition"]["notes_composition"], "构图要点"),
                        (data["composition"]["notes_camera"], "机位与镜头")):
        if not text:
            qc.warn("缺少%s" % label)
    if not data["light"]["diagram"]:
        qc.warn("没有提供 light.diagram，光影模块不会显示光源方向示意图")
    if not data["composition"]["guides"]:
        qc.warn("没有提供 composition.guides，构图线稿上不会有任何辅助线")
    if img.width < hero.w:      # 原图比板上显示尺寸还小，属于放大显示
        qc.note("source_resolution_low", "%dx%d" % img.size)
        qc.warn("原图分辨率较低（%d × %d），放大到分析板上会偏软——这是素材限制，如实告知用户即可" % img.size)


def render(analysis_path, out_path=None, width=D.W, crop=None):
    analysis_path = Path(analysis_path).resolve()
    try:
        data = normalize(json.loads(analysis_path.read_text(encoding="utf-8-sig")))
    except json.JSONDecodeError as e:
        raise DataError("analysis.json 不是合法 JSON（第 %s 行第 %s 列：%s）" % (e.lineno, e.colno, e.msg))
    qc = QC()

    img_path = Path(data["image"])
    if not img_path.is_absolute():
        img_path = analysis_path.parent / img_path
    if not img_path.is_file() and img_path.name == "source.png":
        # 相对路径是按 analysis.json 所在目录解析的；配合 prep.py 的工作目录使用时，
        # 直接从同目录的 prep.json 里取真实路径，免去手改绝对路径
        alt = analysis_path.parent / "prep.json"
        if alt.is_file():
            try:
                cand = Path(json.loads(alt.read_text(encoding="utf-8"))["image"])
                if cand.is_file():
                    img_path = cand
            except Exception:
                pass
    if not img_path.is_file():
        raise DataError("找不到原图：%s（请填 prep.py 输出的 source.png 路径）" % img_path)
    try:
        img = Image.open(img_path).convert("RGB")
    except (OSError, ValueError) as e:
        raise DataError("无法读取原图 %s（%s），请重新运行 prep.py" % (img_path, type(e).__name__))
    work = img_path.parent
    prep_path, prep = work / "prep.json", {}
    if prep_path.is_file():
        prep = json.loads(prep_path.read_text(encoding="utf-8"))
    original = Path(prep.get("original") or img_path)

    swatches = resolve_palette(data["_palette"], img, qc)
    rects = pv_layout.compute(*img.size)
    _sanity_check(data, swatches, img, rects["hero"], qc)
    exif = prep.get("exif") or {}
    info = {"w": img.width, "h": img.height, "ratio": M.ratio_text(img.width, img.height),
            "format": Path(prep.get("original") or img_path).suffix.lstrip(".") or "image",
            "name": original.name, "date": date.today().isoformat(),
            "exif": exif.get("camera", "") + ((" · " + exif["aperture"]) if exif.get("aperture") else "")}

    b = D.Board(D.make_background())
    M.draw_header(b, data, info)
    boxes = M.detail_boxes(img, rects["details"], data["details"]) if data["show_crop_locators"] else []
    M.draw_hero(b, img, rects["hero"], data["annotations"], boxes, data["show_crop_locators"], qc)
    if data["keywords"]:
        M.draw_keywords(b, rects["keywords"], data["keywords"], qc)
    M.draw_composition(b, rects["composition"], img, data["composition"], qc)
    if data["details"]:
        M.draw_details(b, rects["details"], img, data["details"], qc)
    M.draw_light(b, rects["light"], img, data["light"], prep.get("light", {}).get("luma_3x3", [[128] * 3] * 3), qc)
    M.draw_palette(b, rects["palette"], swatches, qc)
    M.draw_prompts(b, rects["prompts"], data["prompts"], qc)
    M.draw_footer(b, info)

    hero = rects["hero"]
    board = b.compose()
    if width != D.W:
        board = board.resize((width, round(width * D.H / D.W)), Image.LANCZOS)

    out_path = Path(out_path) if out_path else original.with_name(original.stem + "_视觉分析板.png")
    out_path.parent.mkdir(parents=True, exist_ok=True)
    board.save(out_path, compress_level=5)
    scale = board.width / D.W
    board.resize((1920, 1080), Image.LANCZOS).save(work / "preview.jpg", quality=90)
    zoom_out = None
    if crop:
        x, y, w_, h_ = (int(round(float(v) * board.width / 1920)) for v in crop.split(","))
        zoom_out = work / "zoom.png"
        board.crop((x, y, x + w_, y + h_)).resize((w_ * 2, h_ * 2), Image.LANCZOS).save(zoom_out)
    qc_hero = work / "qc_hero.png"
    board.crop((int(hero.x * scale), int(hero.y * scale), int(hero.x1 * scale), int(hero.y1 * scale))).save(qc_hero)

    report = {"board": str(out_path), "size": list(board.size), "layout": rects["mode"],
              "preview": str(work / "preview.jpg"), "qc_hero": str(qc_hero), "zoom": str(zoom_out) if zoom_out else None,
              "palette": [{"name": s["name"], "hex": s["hex"], "source": s["source"], "desc": s["desc"]} for s in swatches],
              "notes": qc.notes, "warnings": qc.warnings}
    return report


def main():
    ap = argparse.ArgumentParser(description="把 analysis.json 渲染成 16:9 视觉分析板")
    ap.add_argument("analysis", help="analysis.json 路径")
    ap.add_argument("--out", help="成图保存路径（默认：原图同目录下的「<原图名>_视觉分析板.png」）")
    ap.add_argument("--width", type=int, default=D.W, help="成图宽度，默认 3840（高按 16:9 自动计算）")
    ap.add_argument("--crop", help="额外输出局部放大图，格式 x,y,w,h（1920×1080 预览图坐标系）")
    args = ap.parse_args()
    try:
        report = render(args.analysis, args.out, args.width, args.crop)
    except DataError as e:
        sys.exit("analysis.json 有误：%s" % e)
    print(json.dumps(report, ensure_ascii=False, indent=1))
    if report["warnings"]:
        sys.stderr.write("发现 %d 个需要修正的问题，见 warnings。\n" % len(report["warnings"]))


if __name__ == "__main__":
    main()
