# -*- coding: utf-8 -*-
"""分析板的各个模块。

01 原图与视觉标注 · 02 核心关键词锚点 · 03 构图与机位分析 · 04 关键细节参考
05 光影与色彩特征 · 06 配色参考（近似） · 07 完整反推提示词

坐标约定：analysis.json 里的位置全部是占原图宽 / 高的百分比（0–100），原点在左上角。
"""
import math
from fractions import Fraction

from PIL import Image, ImageDraw

import pv_draw as D
import pv_lineart
from pv_draw import Rect, capsule, draw_lines, fit_paragraph, font, text_width, tracked, wrap

AMBER = (255, 205, 112)
INK_ON_SAGE = (18, 28, 24, 255)
RED_GUIDE = D.RED + (185,)
RED_SOFT = D.RED + (120,)
PAPER = (237, 234, 227)


# ---------------------------------------------------------------- 通用

def panel(b, rect):
    b.pen.rect((rect.x, rect.y, rect.x1, rect.y1), radius=22, fill=D.PANEL_FILL, outline=D.PANEL_LINE, width=1)


def module_title(b, inner, num, title, suffix=""):
    """编号方块 + 标题 + 延伸到右侧的细线。返回内容区起始 y。"""
    chip = 38
    b.pen.rect((inner.x, inner.y, inner.x + chip, inner.y + chip), radius=10,
               fill=D.SAGE_FILL, outline=D.SAGE_LINE, width=1)
    b.td.text((inner.x + chip / 2, inner.y + chip / 2 + 0.36 * 21), num,
              font=font("mono", 21, 600), fill=D.SAGE_TEXT, anchor="ms")
    tx = inner.x + chip + 16
    size = 38
    face = font("sans", size, 600)
    while size > 28 and face.getlength(title) > inner.w - chip - 40:
        size -= 2
        face = font("sans", size, 600)
    b.td.text((tx, inner.y + chip / 2 + 0.36 * size), title, font=face, fill=D.TEXT, anchor="ls")
    end = tx + face.getlength(title)
    if suffix:
        sface = font("sans", 23, 400)
        if end + 16 + sface.getlength(suffix) < inner.x1 - 80:
            b.td.text((end + 16, inner.y + chip / 2 + 0.36 * 23), suffix, font=sface, fill=D.TEXT_3, anchor="ls")
            end += 16 + sface.getlength(suffix)
    if end + 24 < inner.x1:
        b.pen.line([(end + 24, inner.y + chip / 2), (inner.x1, inner.y + chip / 2)], D.PANEL_LINE, 1)
    return inner.y + chip + 24


def _split_by_weight(rect, weights, gap):
    total = sum(weights) or 1
    usable = rect.h - gap * (len(weights) - 1)
    return rect.rows([usable * w / total for w in weights], gap)


def _clamp(v, lo, hi):
    return min(max(v, lo), hi)


def draw_header(b, data, info):
    x, y = D.M, D.M
    b.pen.rect((x, y + 9, x + 12, y + 21), radius=3, fill=D.SAGE_LINE)
    tracked(b.td, x + 26, y, "VISUAL GENE ANALYSIS BOARD  /  V2.0", font("mono", 23, 500), D.SAGE_TEXT, tracking=2.6)

    right = D.W - D.M
    cx = right
    for text in [c for c in data.get("meta", []) if c][:3]:
        cx -= font("sans", 23, 500).getlength(text) + 40
        capsule(b.pen, b.td, cx, y + 18, text, size=23, pad=20,
                fill=(255, 255, 255, 10), outline=(255, 255, 255, 48), color=D.TEXT_2)
        cx -= 12
    meta_w = right - cx
    facts = ["%d × %d" % (info["w"], info["h"]), info["ratio"], info["format"].upper()]
    if info.get("exif"):
        facts.append(info["exif"])
    b.td.text((right, y + 78), "  ·  ".join(facts), font=font("mono", 22), fill=D.TEXT_3, anchor="rs")

    title = data["title"]
    max_w = D.W - 2 * D.M - meta_w - 80
    for size in (86, 82, 78, 74, 70, 66, 62, 58, 54):
        face = font("serif", size, 900)      # 宋体横画细，深色底上用最重字重才立得住
        if face.getlength(title) <= max_w:
            break
    top = y + 36
    b.td.text((x, top + size * 0.92), title, font=face, fill=D.TEXT, anchor="ls")
    if data.get("subtitle"):
        b.td.text((x, top + size * 1.06 + 30), data["subtitle"], font=font("sans", 31, 400), fill=D.TEXT_2, anchor="ls")


def draw_footer(b, info):
    y = 2044
    b.pen.line([(D.M, y), (D.W - D.M, y)], D.PANEL_LINE, 1)
    by = y + 34
    b.td.text((D.M, by), "原图  " + info["name"], font=font("sans", 21), fill=D.TEXT_3, anchor="ls")
    b.td.text((D.W / 2, by), "色值为对原图的近似采样 · 机位与镜头为依据画面透视的推测，非实拍参数",
              font=font("sans", 21), fill=D.TEXT_3, anchor="ms")
    b.td.text((D.W - D.M, by), "VISUAL ANALYSIS  " + info["date"], font=font("mono", 21), fill=D.TEXT_3, anchor="rs")


# ---------------------------------------------------------------- 01 原图与视觉标注

def _overlap(a, b_):
    """两个 (x, y, w, h) 框的相交面积。"""
    w = min(a[0] + a[2], b_[0] + b_[2]) - max(a[0], b_[0])
    h = min(a[1] + a[3], b_[1] + b_[3]) - max(a[1], b_[1])
    return max(0, w) * max(0, h)


def draw_hero(b, img, rect, anns, crop_boxes, show_locators, qc):
    hero = img.resize((rect.w, rect.h), Image.LANCZOS)
    b.paste(hero, (rect.x, rect.y))
    b.over.pen.rect((rect.x + 1, rect.y + 1, rect.x1 - 1, rect.y1 - 1), radius=0, outline=(255, 255, 255, 50), width=1)
    px = lambda v: rect.x + v / 100 * rect.w
    py = lambda v: rect.y + v / 100 * rect.h

    # 先定每张说明卡片的位置，后面画角标时才知道哪里还空着。
    # 卡片字号随原图高度缩放：横幅原图在板上更矮，固定字号的卡片会显得过大
    k = _clamp(rect.h / 1692, 0.85, 1.0)
    padx, pady = round(18 * k), round(14 * k)
    radius = round(14 * k)
    t_size, d_size = round(27 * k), round(23 * k)
    t_face, d_face = font("sans", t_size, 600), font("sans", d_size, 400)
    t_lh, d_lh = round(t_size * 1.33), round(d_size * 1.43)
    cards = []
    for a in anns:
        for key in ("point", "label"):
            v = a.get(key)
            if v and not (-30 <= v[0] <= 130 and -30 <= v[1] <= 130):
                qc.warn("标注「%s」的 %s=%s 超出合理范围（0–100）" % (a.get("title"), key, v))
        # width（占原图宽度的百分比）可以让卡片变窄变高，塞进招牌、大衣这类狭长的安静区域
        max_w = min(480, max(200, rect.w * _clamp(float(a.get("width") or 36), 15, 40) / 100))
        lines = wrap(a.get("text", ""), d_face, max_w - 2 * padx)
        w = max([text_width(a.get("title", ""), t_face)] + [text_width(ln, d_face) for ln in lines]) + 2 * padx
        w = min(w, max_w)
        h = pady + t_lh + 4 + len(lines) * d_lh + pady
        lx, ly = px(_clamp(a["label"][0], 0, 100)), py(_clamp(a["label"][1], 0, 100))
        c = a.get("corner", "tl")
        x0 = lx if c in ("tl", "bl") else lx - w
        y0 = ly if c in ("tl", "tr") else ly - h
        x0 = _clamp(x0, rect.x + 8, rect.x1 - w - 8)
        y0 = _clamp(y0, rect.y + 8, rect.y1 - h - 8)
        att = (x0 if c in ("tl", "bl") else x0 + w, y0 if c in ("tl", "tr") else y0 + h)
        cards.append((x0, y0, w, h, att, a, lines))

    if show_locators:
        for i, box in enumerate(crop_boxes):
            x0, y0, x1, y1 = px(box[0]), py(box[1]), px(box[2]), py(box[3])
            b.over.pen.brackets((x0, y0, x1, y1), D.SAGE + (230,), width=2.5,
                                arm=min(20, (x1 - x0) * 0.3, (y1 - y0) * 0.3))
            tx = _clamp(x0, rect.x + 6, rect.x1 - 46)
            ty = y0 - 38 if y0 - 38 >= rect.y + 6 else y0 + 8
            b.over.pen.rect((tx, ty, tx + 40, ty + 30), radius=7, fill=D.SAGE + (238,))
            b.td.text((tx + 20, ty + 15 + 0.36 * 19), "%02d" % (i + 1), font=font("mono", 19, 600),
                      fill=INK_ON_SAGE, anchor="ms")

    for i, (x0, y0, w, h, att, a, lines) in enumerate(cards):
        for j, (u0, v0, uw, uh, _, other, _) in enumerate(cards[:i]):
            if _overlap((x0, y0, w, h), (u0, v0, uw, uh)):
                qc.warn("标注 %d「%s」与标注 %d「%s」的说明卡片重叠，请挪动 label 位置"
                        % (i + 1, a.get("title"), j + 1, other.get("title")))
        tx, ty = px(a["point"][0]), py(a["point"][1])
        if math.hypot(tx - att[0], ty - att[1]) > 30:
            b.over.pen.line([att, (tx, ty)], (0, 0, 0, 125), width=4.5)
            b.over.pen.line([att, (tx, ty)], (255, 255, 255, 230), width=2)
        b.over.pen.ellipse((tx - 15 * k, ty - 15 * k, tx + 15 * k, ty + 15 * k), fill=(0, 0, 0, 92))
        b.over.pen.ellipse((tx - 10 * k, ty - 10 * k, tx + 10 * k, ty + 10 * k), outline=(255, 255, 255, 242), width=2.5)
        b.over.pen.ellipse((tx - 3.5 * k, ty - 3.5 * k, tx + 3.5 * k, ty + 3.5 * k), fill=(255, 255, 255, 255))

    for i, (x0, y0, w, h, att, a, lines) in enumerate(cards):
        b.over.pen.shadow((x0, y0, x0 + w, y0 + h), radius=radius, blur=14, alpha=120, dy=8)
        b.over.pen.rect((x0, y0, x0 + w, y0 + h), radius=radius, fill=D.CARD_FILL, outline=D.CARD_LINE, width=1)
        draw_lines(b.td, [a.get("title", "")], x0 + padx, y0 + pady, t_lh, t_face, D.TEXT)
        draw_lines(b.td, lines, x0 + padx, y0 + pady + t_lh + 4, d_lh, d_face, D.TEXT_2)
        ax, ay = att
        b.over.pen.ellipse((ax - 20 * k, ay - 20 * k, ax + 20 * k, ay + 20 * k), fill=(14, 20, 18, 220))
        b.over.pen.ellipse((ax - 15 * k, ay - 15 * k, ax + 15 * k, ay + 15 * k), fill=(255, 255, 255, 246))
        b.td.text((ax, ay + 0.36 * 20), str(i + 1), font=font("mono", round(20 * k), 600), fill=INK_ON_SAGE, anchor="ms")

    # 模块角标：默认左上角，被说明卡片占到就换到重叠最少的角
    chip_h = 44
    label = "原图与视觉标注"
    num_face, c_face = font("mono", 22, 600), font("sans", 24, 600)
    cw = 22 + num_face.getlength("01") + 14 + c_face.getlength(label) + 22
    spots = [(rect.x + 18, rect.y + 18), (rect.x + 18, rect.y1 - 18 - chip_h),
             (rect.x1 - 18 - cw, rect.y1 - 18 - chip_h), (rect.x1 - 18 - cw, rect.y + 18)]
    card_boxes = [(x0 - 10, y0 - 10, w + 20, h + 20) for x0, y0, w, h, _, _, _ in cards]
    cx, cy = min(spots, key=lambda s: sum(_overlap((s[0], s[1], cw, chip_h), cb) for cb in card_boxes))
    b.over.pen.rect((cx, cy, cx + cw, cy + chip_h), radius=10, fill=D.CARD_FILL, outline=D.CARD_LINE, width=1)
    b.td.text((cx + 22, cy + chip_h / 2 + 0.36 * 22), "01", font=num_face, fill=D.SAGE_TEXT, anchor="ls")
    b.td.text((cx + 22 + num_face.getlength("01") + 14, cy + chip_h / 2 + 0.36 * 24), label,
              font=c_face, fill=D.TEXT, anchor="ls")

    if cards:
        cover = sum(w * h for _, _, w, h, _, _, _ in cards) / (rect.w * rect.h)
        qc.note("hero_card_coverage", round(cover, 3))
        if cover > 0.32:
            qc.warn("说明卡片合计覆盖原图 %.0f%%，遮挡偏多：请缩短标注文字或减少条数" % (cover * 100))


# ---------------------------------------------------------------- 标签列表（02 / 05 共用）

def draw_tag_list(b, area, items, qc, name, sizes=(25, 24, 23, 22, 21, 20), tag_size=24, tag_ratio=0.40, min_gap=14):
    """左列绿色胶囊标签、右列说明文字；放不下时逐级缩小字号，仍放不下则报告。"""
    n = len(items)
    tag_face = font("sans", tag_size, 500)
    tag_ws = [tag_face.getlength(it.get("tag", "")) + 32 for it in items]
    col_w = min(max(tag_ws), area.w * tag_ratio)
    tx = area.x + col_w + 22
    tw = area.x1 - tx
    if max(tag_ws) > col_w + 2:
        qc.warn("%s：标签「%s」过长，超出标签列宽，会压到说明文字：请压到 6 字以内" %
                (name, items[tag_ws.index(max(tag_ws))].get("tag")))
    picked = None
    for size in sizes:
        face = font("sans", size, 400)
        lh = round(size * 1.42)
        rows = [wrap(it.get("text", ""), face, tw) for it in items]
        need = sum(len(r) * lh for r in rows) + min_gap * (n - 1)
        picked = (face, lh, rows, need)
        if need <= area.h:
            break
    face, lh, rows, need = picked
    if need > area.h:
        qc.warn("%s：文字超出可用高度（需 %dpx，可用 %dpx）：请精简说明文字" % (name, need, area.h))
        gap = min_gap
        y = area.y
    else:
        gap = min(64, min_gap + (area.h - need) / max(n - 1, 1))
        block = need - min_gap * (n - 1) + gap * (n - 1)
        y = area.y + max(0, (area.h - block) / 2)
    for i, it in enumerate(items):
        capsule(b.pen, b.td, area.x, y + lh / 2, it.get("tag", ""), size=tag_size)
        draw_lines(b.td, rows[i], tx, y, lh, face, D.TEXT_2)
        y += len(rows[i]) * lh
        if i < n - 1:
            b.pen.line([(area.x, y + gap / 2), (area.x1, y + gap / 2)], (255, 255, 255, 18), 1)
            y += gap


def draw_keywords(b, rect, items, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "02", "核心关键词锚点")
    draw_tag_list(b, Rect(inner.x, y, inner.w, inner.y1 - y), items, qc, "核心关键词",
                  sizes=(26, 25, 24, 23, 22, 21), tag_size=25, tag_ratio=0.40, min_gap=16)


# ---------------------------------------------------------------- 03 构图与机位分析

def _guide_label(td, x, y, text, w, align="left"):
    """线稿上的红色小标签，带纸色描边保证压在线条上也清晰。y 为文字垂直中心。"""
    if not text:
        return
    face = font("sans", 21, 500)
    tw = face.getlength(text)
    if align == "right":           # 右对齐：x 是文字右端
        x -= tw
    elif align == "center":        # 居中：x 是文字中心
        x -= tw / 2
    x = _clamp(x, 6, w - tw - 6)
    td.text((x, y + 0.38 * 21), text, font=face, fill=D.RED + (255,), anchor="ls",
            stroke_width=3, stroke_fill=PAPER + (240,))


def _ring_label(td, g, cx, cy, r, w, right_x=None):
    """圆环类标记的标签位置。side 默认 "r"（右侧），可选 "l"（左侧）和 "b"（正下方）。"""
    side = g.get("side", "r")
    if side == "l":
        _guide_label(td, cx - r - 12, cy, g.get("label", ""), w, "right")
    elif side == "b":
        _guide_label(td, cx, cy + r + 16, g.get("label", ""), w, "center")
    else:
        _guide_label(td, max(cx + r + 12, right_x or 0), cy, g.get("label", ""), w)


def _guides(layer, w, h, guides, qc):
    pen, td = layer.pen, layer.td
    P = lambda p: (p[0] / 100 * w, p[1] / 100 * h)
    for g in guides:
        t = g.get("type")
        if t == "thirds":
            for f in (1 / 3, 2 / 3):
                pen.dashes([(f * w, 0), (f * w, h)], RED_SOFT, 1.5, (11, 8))
                pen.dashes([(0, f * h), (w, f * h)], RED_SOFT, 1.5, (11, 8))
            for fx in (1 / 3, 2 / 3):
                for fy in (1 / 3, 2 / 3):
                    x, y = fx * w, fy * h
                    pen.ellipse((x - 5, y - 5, x + 5, y + 5), outline=RED_GUIDE, width=1.5)
        elif t == "golden":
            for f in (0.382, 0.618):
                pen.dashes([(f * w, 0), (f * w, h)], RED_SOFT, 1.5, (3, 8))
                pen.dashes([(0, f * h), (w, f * h)], RED_SOFT, 1.5, (3, 8))
        elif t == "diagonal":
            ends = {"main": [(0, 0), (w, h)], "anti": [(w, 0), (0, h)]}
            for key in (["main", "anti"] if g.get("dir", "both") == "both" else [g["dir"]]):
                pen.line(ends[key], RED_GUIDE, 1.5)
        elif t == "line":
            p0, p1 = P(g["from"]), P(g["to"])
            if g.get("curve"):
                pen.bezier(p0, P(g["curve"]), p1, RED_GUIDE, 2.5)
            elif g.get("arrow", True):
                pen.arrow(p0, p1, RED_GUIDE, 2.5, head=16)
            else:
                pen.line([p0, p1], RED_GUIDE, 2.5)
            _guide_label(td, (p0[0] + p1[0]) / 2 + 10, (p0[1] + p1[1]) / 2 - 18, g.get("label", ""), w)
        elif t == "curve":
            pts = [P(p) for p in g["points"]]
            pen.spline(pts, RED_GUIDE, 2.5)
            if g.get("arrow", True) and len(pts) >= 2:
                pen.arrow(pts[-1], pts[-2], RED_GUIDE, 2.5, head=16)
            _guide_label(td, pts[len(pts) // 2][0] + 10, pts[len(pts) // 2][1] - 18, g.get("label", ""), w)
        elif t == "rect":
            x0, y0 = P(g["box"][:2])
            x1, y1 = P(g["box"][2:])
            box = (min(x0, x1), min(y0, y1), max(x0, x1), max(y0, y1))
            if g.get("dash"):
                pen.dashes([(box[0], box[1]), (box[2], box[1]), (box[2], box[3]), (box[0], box[3]), (box[0], box[1])],
                           RED_GUIDE, 2, (10, 7))
            else:
                pen.rect(box, radius=0, outline=RED_GUIDE, width=2)
            _guide_label(td, box[0] + 10, box[1] + 16, g.get("label", ""), w)
        elif t == "circle":
            cx, cy = P(g["at"])
            r = g.get("r", 6) / 100 * w
            pen.ellipse((cx - r, cy - r, cx + r, cy + r), outline=RED_GUIDE, width=2.5)
            _ring_label(td, g, cx, cy, r, w)
        elif t == "focus":
            cx, cy = P(g["at"])
            r = g.get("r", 7.5) / 100 * w
            pen.ellipse((cx - r, cy - r, cx + r, cy + r), fill=D.RED + (26,), outline=RED_GUIDE, width=3)
            pen.ellipse((cx - 4, cy - 4, cx + 4, cy + 4), fill=RED_GUIDE)
            bx, by = cx + r * 0.72, cy - r * 0.72
            pen.ellipse((bx - 16, by - 16, bx + 16, by + 16), fill=D.RED + (255,))
            td.text((bx, by + 0.38 * 20), str(g.get("rank", 1)), font=font("mono", 20, 700), fill=(255, 255, 255, 255), anchor="ms")
            _ring_label(td, g, cx, cy, r, w, right_x=bx + 26)      # 右侧标签要让开右上角的编号徽标
        elif t == "point":
            cx, cy = P(g["at"])
            for a, b_ in (((cx - 13, cy), (cx + 13, cy)), ((cx, cy - 13), (cx, cy + 13))):
                pen.line([a, b_], RED_GUIDE, 2)
            pen.ellipse((cx - 5, cy - 5, cx + 5, cy + 5), fill=RED_GUIDE)
            _ring_label(td, g, cx, cy, 13, w)
        elif t == "axis":
            if g.get("x") is not None:
                x = g["x"] / 100 * w
                pen.dashes([(x, 0), (x, h)], RED_GUIDE, 2, (18, 6, 3, 6))
                _guide_label(td, x + 10, 16, g.get("label", ""), w)
            if g.get("y") is not None:
                y = g["y"] / 100 * h
                pen.dashes([(0, y), (w, y)], RED_GUIDE, 2, (18, 6, 3, 6))
                _guide_label(td, 10, y - 16, g.get("label", ""), w)
        else:
            qc.warn("未知的辅助线类型：%r（可用：thirds / golden / diagonal / line / curve / rect / circle / focus / point / axis）" % t)


def _note_block(b, rect, label, text, qc, name):
    capsule(b.pen, b.td, rect.x, rect.y + 18, label, size=22, pad=14)
    y = rect.y + 48
    face, lines, lh, size, over = fit_paragraph(
        text, rect.w, max(20, rect.y1 - y), (25, 24, 23, 22, 21, 20, 19), weight=400, lh_ratio=1.5)
    draw_lines(b.td, lines, rect.x, y, lh, face, D.TEXT_2)
    if over:
        qc.warn("构图与机位分析「%s」放不下（%d 行，需 %dpx，可用 %dpx）：请精简" % (name, len(lines), len(lines) * lh, rect.y1 - y))


def draw_composition(b, rect, img, comp, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "03", "构图与机位分析")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    aspect = img.width / img.height
    art_w = area.h * aspect
    if area.w - art_w - 30 >= 300:
        art = Rect(area.x, area.y, art_w, area.h)                      # 线稿在左占满高度，两段文字在右侧上下排
        notes = Rect(art.x1 + 30, area.y, area.x1 - art.x1 - 30, area.h)
        blocks = _split_by_weight(notes, [len(comp.get("notes_composition", "")) or 1, len(comp.get("notes_camera", "")) or 1], 30)
    else:
        art_w = area.w
        art_h = art_w / aspect
        if art_h > area.h * 0.64:
            art_h = area.h * 0.64
            art_w = art_h * aspect
        art = Rect(area.x + (area.w - art_w) / 2, area.y, art_w, art_h)  # 线稿在上，文字在下
        notes = Rect(area.x, art.y1 + 26, area.w, area.y1 - art.y1 - 26)
        blocks = (notes.cols([(notes.w - 30) / 2] * 2, 30) if notes.w >= 660
                  else _split_by_weight(notes, [len(comp.get("notes_composition", "")) or 1, len(comp.get("notes_camera", "")) or 1], 24))

    art_img = pv_lineart.draw(img, (art.w, art.h), comp.get("line_detail", "medium"))
    layer = D.Layer(art.w, art.h)
    _guides(layer, art.w, art.h, comp.get("guides", []), qc)
    art_img = Image.alpha_composite(art_img.convert("RGBA"), layer.flatten()).convert("RGB")
    b.paste(art_img, (art.x, art.y), radius=6)
    b.over.pen.rect((art.x + 1, art.y + 1, art.x1 - 1, art.y1 - 1), radius=6, outline=(0, 0, 0, 70), width=1)
    b.td.text((art.x + 14, art.y1 - 12), "构图线稿 · 红色为分析辅助线", font=font("sans", 19), fill=(112, 110, 106), anchor="ls")

    _note_block(b, blocks[0], "构图要点", comp.get("notes_composition", ""), qc, "构图要点")
    _note_block(b, blocks[1], "机位与镜头", comp.get("notes_camera", ""), qc, "机位与镜头")


# ---------------------------------------------------------------- 04 关键细节参考

def crop_box(img, box, out_w, out_h, margin=1.06):
    """把百分比框调整成 out_w:out_h 的比例并夹在原图内。返回 (裁切图, 调整后的百分比框)。"""
    iw, ih = img.size
    cx, cy = (box[0] + box[2]) / 2 * iw / 100, (box[1] + box[3]) / 2 * ih / 100
    bw = max(1.0, abs(box[2] - box[0]) * iw / 100) * margin
    bh = max(1.0, abs(box[3] - box[1]) * ih / 100) * margin
    target = out_w / out_h
    if bw / bh > target:
        bh = bw / target
    else:
        bw = bh * target
    if bw > iw:
        bw, bh = float(iw), iw / target
    if bh > ih:
        bh, bw = float(ih), ih * target
    cx = _clamp(cx, bw / 2, iw - bw / 2)
    cy = _clamp(cy, bh / 2, ih - bh / 2)
    x0, y0, x1, y1 = cx - bw / 2, cy - bh / 2, cx + bw / 2, cy + bh / 2
    crop = img.crop((round(x0), round(y0), round(x1), round(y1))).resize((out_w, out_h), Image.LANCZOS)
    return crop, [x0 / iw * 100, y0 / ih * 100, x1 / iw * 100, y1 / ih * 100]


def detail_tiles(rect, n):
    """关键细节缩略图的排布：矮横条里只放得下一行；否则每张够宽才单行，不然换成 3 + 2 网格。
    返回 (内容区, 每行个数, 缩略图宽, 缩略图高, 行高, 间距)。"""
    inner = rect.inset(D.PAD)
    area = Rect(inner.x, inner.y + 62, inner.w, inner.h - 62)      # 62 = 标题区高度
    text_h = 12 + 36 + 6 + 2 * 30                                   # 缩略图下方的标题与两行说明
    per_row = n if (area.h < 500 or area.w / n >= 236) else min(3, n)
    rows = math.ceil(n / per_row)
    gap = 24
    tile_w = (area.w - gap * (per_row - 1)) / per_row
    row_h = (area.h - gap * (rows - 1)) / rows
    room = row_h - text_h                                           # 这一行留给图的高度
    aspect = _clamp(tile_w / room, 0.8, 1.45)                       # 缩略图宽高比限制在 4:5 到 3:2 之间
    return area, per_row, tile_w, min(room, tile_w / aspect), row_h, gap


def detail_boxes(img, rect, items):
    """每个细节缩略图实际裁切的区域（已按缩略图比例调整），用于在原图上画定位框。"""
    _, _, tile_w, img_h, _, _ = detail_tiles(rect, len(items))
    return [crop_box(img, it["box"], int(round(tile_w)), int(round(img_h)))[1] for it in items]


def draw_details(b, rect, img, items, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "04", "关键细节参考")
    area, per_row, tile_w, img_h, row_h, gap = detail_tiles(rect, len(items))
    tile_h = img_h + 12 + 36 + 6 + 2 * 30
    t_face = font("sans", 26, 600)
    for i, it in enumerate(items):
        r, c = divmod(i, per_row)
        n_in_row = min(per_row, len(items) - r * per_row)
        row_w = n_in_row * tile_w + (n_in_row - 1) * gap
        tw, ih = int(round(tile_w)), int(round(img_h))
        x = int(round(area.x + (area.w - row_w) / 2 + c * (tile_w + gap)))
        ty = int(round(area.y + r * (row_h + gap) + max(0, (row_h - tile_h) / 2)))
        crop, _ = crop_box(img, it["box"], tw, ih)
        b.paste(crop, (x, ty), radius=10)
        b.over.pen.rect((x + 1, ty + 1, x + tw - 1, ty + ih - 1), radius=10, outline=(255, 255, 255, 70), width=1)
        b.over.pen.rect((x + 10, ty + 10, x + 52, ty + 40), radius=7, fill=D.SAGE + (238,))
        b.td.text((x + 31, ty + 25 + 0.36 * 19), "%02d" % (i + 1), font=font("mono", 19, 600), fill=INK_ON_SAGE, anchor="ms")
        ty_text = ty + ih + 12
        draw_lines(b.td, [it.get("title", "")], x, ty_text, 36, t_face, D.TEXT)
        n_face, lines, n_lh, _, over = fit_paragraph(it.get("note", ""), tw, 2 * 30, (22, 21, 20), lh_ratio=1.36)
        draw_lines(b.td, lines[:2], x, ty_text + 36 + 6, n_lh, n_face, D.TEXT_3)
        if over:
            qc.warn("关键细节 %d「%s」的说明过长，只显示了两行：请压到 2 行以内（约 22 字）" % (i + 1, it.get("title")))


# ---------------------------------------------------------------- 05 光影与色彩特征

def _light_diagram(b, img, rect, diag, luma):
    """压暗的缩略图 + 3×3 明暗分区着色 + 光源方向箭头。"""
    wd, ht = rect.w, rect.h
    thumb = Image.blend(img.resize((wd, ht), Image.LANCZOS), Image.new("RGB", (wd, ht), (14, 22, 20)), 0.40)
    tint = Image.new("RGBA", (wd, ht), (0, 0, 0, 0))
    d = ImageDraw.Draw(tint)
    for r in range(3):
        for c in range(3):
            v = luma[r][c]
            box = [c * wd / 3, r * ht / 3, (c + 1) * wd / 3, (r + 1) * ht / 3]
            fill = ((255, 255, 255, int((v - 128) / 127 * 64)) if v >= 128
                    else (0, 0, 0, int((128 - v) / 128 * 125)))
            d.rectangle(box, fill=fill)
    for i in (1, 2):
        d.line([(i * wd / 3, 0), (i * wd / 3, ht)], fill=(255, 255, 255, 70), width=1)
        d.line([(0, i * ht / 3), (wd, i * ht / 3)], fill=(255, 255, 255, 70), width=1)
    b.paste(Image.alpha_composite(thumb.convert("RGBA"), tint).convert("RGB"), (rect.x, rect.y), radius=10)

    op = b.over.pen
    # 光源可能在画面之外：箭头两端都夹回缩略图内，标记不会飘到面板上
    sx = _clamp(rect.x + diag["from"][0] / 100 * wd, rect.x + 30, rect.x1 - 30)
    sy = _clamp(rect.y + diag["from"][1] / 100 * ht, rect.y + 30, rect.y1 - 30)
    ex = _clamp(rect.x + diag["to"][0] / 100 * wd, rect.x + 18, rect.x1 - 18)
    ey = _clamp(rect.y + diag["to"][1] / 100 * ht, rect.y + 18, rect.y1 - 18)
    op.rect((rect.x + 1, rect.y + 1, rect.x1 - 1, rect.y1 - 1), radius=10, outline=(255, 255, 255, 80), width=1)
    op.line([(sx, sy), (ex, ey)], (0, 0, 0, 120), width=9)
    op.arrow((sx, sy), (ex, ey), AMBER + (255,), width=5, head=22)
    op.ellipse((sx - 19, sy - 19, sx + 19, sy + 19), fill=(0, 0, 0, 120))
    op.ellipse((sx - 14, sy - 14, sx + 14, sy + 14), fill=AMBER + (255,))
    for k in range(8):
        a = k * math.pi / 4
        op.line([(sx + 20 * math.cos(a), sy + 20 * math.sin(a)), (sx + 27 * math.cos(a), sy + 27 * math.sin(a))],
                AMBER + (230,), 3)


def _light_legend(b, rect, compact=False):
    """光影图的图例。compact=True 时压成两短行，放在缩略图正下方。"""
    face, small = font("sans", 22, 400), font("sans", 19, 400)
    x, y = rect.x, rect.y
    if compact:
        b.td.text((x, y + 12 + 0.38 * 19), "箭头由光源指向主体 · 九宫格为分区明暗统计", font=small, fill=D.TEXT_3, anchor="ls")
        y += 46
    else:
        capsule(b.pen, b.td, x, y + 18, "光源方向", size=22, pad=14)
        b.td.text((x, y + 58 + 0.38 * 22), "箭头由光源指向主体", font=face, fill=D.TEXT_3, anchor="ls")
        y += 94
    for color, text in [((255, 255, 255, 150), "亮部"), ((0, 0, 0, 170), "暗部")]:
        b.pen.rect((x, y + 6, x + 22, y + 28), radius=5, fill=color, outline=(255, 255, 255, 90), width=1)
        b.td.text((x + 32, y + 17 + 0.38 * 22), text, font=face, fill=D.TEXT_3, anchor="ls")
        x += 32 + face.getlength(text) + 26
    if not compact:
        b.td.text((rect.x, y + 62), "九宫格为分区明暗统计", font=small, fill=D.TEXT_3, anchor="ls")


def draw_light(b, rect, img, light, luma, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "05", "光影与色彩特征")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    diag = light.get("diagram")
    list_rect = area
    if diag and "from" in diag and "to" in diag:
        aspect = img.width / img.height
        thumb_h = round(min(250, area.h * 0.33))
        if thumb_h >= 170 and thumb_h * aspect <= area.w - 210 and area.h - thumb_h >= 330:
            # 栏够宽：缩略图在左上，图例在它右侧，列表在下面
            thumb = Rect(area.x, area.y, thumb_h * aspect, thumb_h)
            _light_diagram(b, img, thumb, diag, luma)
            _light_legend(b, Rect(thumb.x1 + 26, area.y, area.x1 - thumb.x1 - 26, thumb_h))
            list_rect = Rect(area.x, thumb.y1 + 28, area.w, area.y1 - thumb.y1 - 28)
        elif area.h >= 620 and area.w / aspect >= 150:
            # 栏窄而高：缩略图尽量占满栏宽，紧凑图例在它正下方，列表再往下
            th = round(min(thumb_h, area.w / aspect))
            tw = round(th * aspect)
            thumb = Rect(area.x + (area.w - tw) / 2, area.y, tw, th)
            _light_diagram(b, img, thumb, diag, luma)
            _light_legend(b, Rect(area.x, thumb.y1 + 12, area.w, 84), compact=True)
            top = thumb.y1 + 12 + 84 + 14
            list_rect = Rect(area.x, top, area.w, area.y1 - top)
        elif area.w >= 600 and area.h >= 280:
            # 矮而宽：缩略图在左，列表在右
            thumb_w = round(min(area.h * aspect, area.w * 0.40))
            if thumb_w / aspect + 175 <= area.h:
                thumb = Rect(area.x, area.y, thumb_w, thumb_w / aspect)
                _light_diagram(b, img, thumb, diag, luma)
                _light_legend(b, Rect(area.x, thumb.y1 + 16, thumb.w, area.y1 - thumb.y1 - 16))
                list_rect = Rect(thumb.x1 + 28, area.y, area.x1 - thumb.x1 - 28, area.h)
    draw_tag_list(b, list_rect, light.get("items", []), qc, "光影与色彩特征",
                  sizes=(24, 23, 22, 21, 20), tag_size=23, tag_ratio=0.46, min_gap=12)


# ---------------------------------------------------------------- 06 配色参考

def draw_palette(b, rect, swatches, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "06", "配色参考", suffix="（近似）")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    n = len(swatches)
    gap = 14
    per_row = n if (area.w - gap * (n - 1)) / n >= 100 else min(3, n)
    rows = math.ceil(n / per_row)
    cell_w = (area.w - gap * (per_row - 1)) / per_row
    row_h = (area.h - gap * (rows - 1)) / rows
    use_lines = 3
    use_lh = 29
    block_h = row_h - 12 - 36 - 6 - use_lines * use_lh
    name_face = font("sans", 25, 500)
    hex_face = font("mono", 23 if cell_w >= 120 else 19, 600)      # 六张横排时色块很窄，色值字号跟着收
    for i, s in enumerate(swatches):
        r, c = divmod(i, per_row)
        count = min(per_row, n - r * per_row)
        row_w = count * cell_w + (count - 1) * gap
        x = area.x + (area.w - row_w) / 2 + c * (cell_w + gap)
        yy = area.y + r * (row_h + gap)
        bx0, by0, bx1, by1 = x, yy, x + cell_w, yy + block_h
        rgb = tuple(s["rgb"])
        b.pen.rect((bx0, by0, bx1, by1), radius=12, fill=rgb + (255,), outline=(255, 255, 255, 80), width=1)
        lum = 0.299 * rgb[0] + 0.587 * rgb[1] + 0.114 * rgb[2]
        b.td.text((bx0 + 16, by1 - 14), s["hex"].upper(), font=hex_face,
                  fill=(255, 255, 255, 240) if lum < 150 else (20, 24, 23, 240), anchor="ls")
        draw_lines(b.td, [s.get("name", "")], bx0 + 2, by1 + 12, 36, name_face, D.TEXT)
        u_face, lines, u_lh, _, over = fit_paragraph(s.get("usage", ""), cell_w - 4, use_lines * use_lh,
                                                     (21, 20, 19), lh_ratio=1.38)
        if over:
            qc.warn("配色 %d「%s」的用途说明过长，显示不全：请压到 %d 行以内" % (i + 1, s.get("name"), use_lines))
        draw_lines(b.td, lines[:use_lines], bx0 + 2, by1 + 12 + 36 + 6, u_lh, u_face, D.TEXT_3)


# ---------------------------------------------------------------- 07 完整反推提示词

def draw_prompts(b, rect, prompts, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "07", "完整反推提示词", suffix="可直接用于图像生成")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    cards = [("中文 PROMPT", prompts.get("zh", ""), (27, 26, 25, 24, 23, 22, 21), 400, 1.62),
             ("ENGLISH PROMPT", prompts.get("en", ""), (26, 25, 24, 23, 22, 21, 20, 19), 300, 1.5)]
    if area.w >= 1180:
        boxes = area.cols([(area.w - 20) / 2] * 2, 20)
    else:
        # 上下叠放：按各自在 22px 下实际需要的行数分配高度，长的那段拿到更多空间
        inner_w = area.w - 2 * 26
        needs = [max(1, len(wrap(text, font("sans", 22, weight), inner_w)) * round(22 * lhr))
                 for (_, text, _, weight, lhr) in cards]
        boxes = _split_by_weight(area, needs, 20)
    for (label, text, sizes, weight, lhr), box in zip(cards, boxes):
        pad = 26
        b.pen.rect((box.x, box.y, box.x1, box.y1), radius=18, fill=(255, 255, 255, 8), outline=D.PANEL_LINE, width=1)
        b.td.text((box.x + pad, box.y + pad + 20), label, font=font("sans", 22, 600), fill=D.SAGE_TEXT, anchor="ls")
        ty = box.y + pad + 42
        face, lines, lh, size, over = fit_paragraph(text, box.w - 2 * pad, box.y1 - pad - ty, sizes, weight=weight, lh_ratio=lhr)
        draw_lines(b.td, lines, box.x + pad, ty, lh, face, D.TEXT_2)
        if over:
            qc.warn("反推提示词「%s」放不下（%d 行，需 %dpx，可用 %dpx）：请精简到中文 220 字以内 / 英文 110 词以内"
                    % (label, len(lines), len(lines) * lh, box.y1 - pad - ty))


def ratio_text(w, h):
    frac = Fraction(w, h).limit_denominator(24)
    return "%d:%d" % (frac.numerator, frac.denominator)
