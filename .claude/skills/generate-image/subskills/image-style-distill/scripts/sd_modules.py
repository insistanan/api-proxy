# -*- coding: utf-8 -*-
"""风格蒸馏板的页眉、页脚与各个模块。

提示词清单（主体，中文）：
    02 风格锚定段 · 03 负面约束 · 04 场景段配方 · 05 概念 → 场景段示例 · 06 使用规则
    （01 参考图是大图，与提示词并排在最上面）
依据带（来图识别 SOP 第 0–3 步的证据）：
    07 溯源识人 · 08 量化指纹与主色板 · 09 逐区域放大目检 · 10 骨架 vs 可变

坐标约定：distill.json 里的位置是占 fingerprint.py 输出的 source 图宽 / 高的百分比（0–100），
原点在左上角。板上的实测数字全部来自 fingerprint.json，不由模型手填。
"""
import math
import re

from PIL import Image

import sd_draw as D
from sd_draw import Rect, capsule, draw_lines, fit_paragraph, font, tracked, wrap

AMBER = (255, 205, 112)
AMBER_FILL = (255, 205, 112, 30)
AMBER_LINE = (255, 205, 112, 150)
INK = (18, 28, 24, 255)
KEY_CN = {"low": "低调", "mid": "中间调", "high": "高调"}
KEY_FULL = {"low": "低调主导", "mid": "中间调", "high": "高调主导"}
KEY_EN = {"low": "LOW-KEY", "mid": "MID-KEY", "high": "HIGH-KEY"}
KEY_COLOR = {"low": AMBER, "mid": D.SAGE_TEXT, "high": (237, 234, 227, 255)}
MANDATORY_TAGS = ("明度基调", "线条定量", "色块层数", "负向形态", "签名禁令")
CIRCLED = "①②③④⑤⑥⑦⑧⑨⑩"
IRON_NUMS = "①②③"
IRON_RULES = (
    "锚定段逐字复用，每次生成都带完整锚定段，不缩写、不凭记忆改写",
    "同一批图共用同一风格档案与画幅，场景段只换人物、动作、环境",
    "负面约束每次必带，签名、日期、时间戳、水印四条永远保留",
)
FOOTER_RULES = "三条铁律：锚定段逐字复用，不缩写不改写 · 同一批图共用同一档案与画幅 · 负面约束每次必带"


# ---------------------------------------------------------------- 通用

def panel(b, rect):
    b.pen.rect((rect.x, rect.y, rect.x1, rect.y1), radius=22, fill=D.PANEL_FILL, outline=D.PANEL_LINE, width=1)


def module_title(b, inner, num, title, suffix=""):
    """编号方块 + 标题 + 说明 + 延伸到右侧的细线。返回内容区起始 y。"""
    chip = 40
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


def _label(td, x, y, text, color=D.SAGE_TEXT, size=23):
    """小节标签：占一个 34px 高的行，字形垂直居中。"""
    td.text((x, y + 17 + 0.36 * size), text, font=font("sans", size, 600), fill=color, anchor="ls")


def _hairline(b, x0, x1, y):
    b.pen.line([(x0, y), (x1, y)], D.HAIRLINE, 1)


def _badge(b, cx, cy, num, r=18):
    """琥珀色圆形编号，压在图上用。"""
    b.over.pen.ellipse((cx - r - 2, cy - r - 2, cx + r + 2, cy + r + 2), fill=(12, 18, 16, 210))
    b.over.pen.ellipse((cx - r, cy - r, cx + r, cy + r), fill=AMBER)
    b.td.text((cx, cy + 0.36 * 19), str(num), font=font("mono", 19, 700), fill=INK, anchor="ms")


def _key(m):
    return "high" if m["bright"] >= 65 else ("low" if m["dark"] >= 45 else "mid")


def draw_header(b, data, info):
    x, y = D.M, D.M
    b.pen.rect((x, y + 10, x + 14, y + 24), radius=4, fill=D.SAGE_LINE)
    tw = tracked(b.td, x + 30, y, "IMAGE STYLE DISTILL BOARD", font("mono", 24, 500), D.SAGE_TEXT, tracking=2.6)
    b.td.text((x + 30 + tw + 16, y + 23), "图片风格蒸馏板 · 提示词清单",
              font=font("sans", 25, 500), fill=D.TEXT_3, anchor="ls")

    right = D.W - D.M
    cx = right
    for text in reversed(info["chips"]):       # 从右往左画，排在前面的标签落在最左
        cx -= font("sans", 24, 500).getlength(text) + 40
        capsule(b.pen, b.td, cx, y + 20, text, size=24, pad=20,
                fill=(255, 255, 255, 10), outline=(255, 255, 255, 48), color=D.TEXT_2)
        cx -= 12
    b.td.text((right, y + 82), "  ·  ".join(info["facts"]), font=font("sans", 23), fill=D.TEXT_3, anchor="rs")

    title = data["style"]["name_cn"]
    max_w = D.W - 2 * D.M - (right - cx) - 80
    size = 112
    face = font("serif", size, 900)
    while size > 56 and face.getlength(title) > max_w:
        size -= 6
        face = font("serif", size, 900)
    tb = y + 42 + size * 0.92
    b.td.text((x, tb), title, font=face, fill=D.TEXT, anchor="ls")
    if data["style"]["name_en"]:
        b.td.text((x, tb + 62), data["style"]["name_en"], font=font("latin", 46, 600), fill=D.SAGE_TEXT, anchor="ls")
    if data["provenance"]["lineage"]:
        lw = b.td.textlength("风格谱系    ", font=font("sans", 24, 500))
        b.td.text((x, tb + 108), "风格谱系", font=font("sans", 24, 500), fill=D.TEXT_3, anchor="ls")
        b.td.text((x + lw, tb + 108), data["provenance"]["lineage"], font=font("sans", 28), fill=D.TEXT_2, anchor="ls")


def draw_footer(b, info):
    y = D.H - 100
    b.pen.line([(D.M, y), (D.W - D.M, y)], D.PANEL_LINE, 1)
    by = y + 34
    b.td.text((D.M, by), info["left"], font=font("sans", 21), fill=D.TEXT_3, anchor="ls")
    b.td.text((D.W / 2, by), FOOTER_RULES, font=font("sans", 21), fill=D.TEXT_3, anchor="ms")
    b.td.text((D.W - D.M, by), "IMAGE STYLE DISTILL  " + info["date"], font=font("mono", 21), fill=D.TEXT_3, anchor="rs")


def draw_band_label(b, rect, text, right):
    """依据带的分隔标题：左边标题，中间细线，右边一句说明。"""
    cy = rect.y + rect.h / 2
    face = font("sans", 24, 600)
    b.td.text((rect.x, cy + 0.36 * 24), text, font=face, fill=D.SAGE_TEXT, anchor="ls")
    rface = font("sans", 21)
    b.td.text((rect.x1, cy + 0.36 * 21), right, font=rface, fill=D.TEXT_3, anchor="rs")
    x0, x1 = rect.x + face.getlength(text) + 28, rect.x1 - rface.getlength(right) - 28
    if x0 < x1:
        b.pen.line([(x0, cy), (x1, cy)], D.HAIRLINE, 1)


# ---------------------------------------------------------------- 02 锚定段

_RATIO = re.compile(r"(\{ratio\})")
TAG_W, TAG_GAP, SENT_GAP = 224, 22, 12
ANCHOR_HINT = ("中文出图工具用这一段，逐字复用，放在提示词最前面；{ratio} 换成画幅。"
               "需要英文版时在 distill.json 里补 anchor_en，会一并写进风格档案。")


def _draw_rich(td, lines, x, y, lh, face, hl):
    """逐行绘制，{ratio} 占位符用强调色。"""
    for i, line in enumerate(lines):
        by = y + i * lh + lh / 2 + 0.38 * face.size
        cx = x
        for seg in _RATIO.split(line):
            if not seg:
                continue
            td.text((cx, by), seg, font=face, fill=hl if seg == "{ratio}" else D.TEXT, anchor="ls")
            cx += face.getlength(seg)


def draw_anchor(b, rect, sentences, qc):
    """中文锚定段：按句排，左边是句子标签；五个必备句里签名禁令用琥珀色。"""
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "02", "风格锚定段 · 中文", "逐字复用 · 含 {ratio} 占位")
    area = Rect(inner.x, y, inner.w, inner.y1 - y - 62)
    text_w = area.w - TAG_W - TAG_GAP
    for size in range(50, 21, -1):
        face = font("sans", size)
        lh = round(size * 1.44)
        laid = [wrap(s["text"], face, text_w) for s in sentences]
        total = sum(len(l) * lh for l in laid) + SENT_GAP * (len(laid) - 1)
        if total <= area.h:
            break
    if total > area.h:
        qc.warn("02 锚定段放不下（超出约 %d px），请删减文字" % (total - area.h))
    yy = area.y
    for s, lines in zip(sentences, laid):
        if not lines:
            continue
        cy = yy + lh / 2
        cx = area.x
        chips = s["tags"]
        csize = 22
        while csize > 15 and sum(font("sans", csize, 600).getlength(t) + 24 for t in chips) + 6 * (len(chips) - 1) > TAG_W:
            csize -= 1
        for t in chips:
            if t == "签名禁令":
                fill, outline, color = AMBER_FILL, AMBER_LINE, AMBER
            elif t in MANDATORY_TAGS:
                fill, outline, color = D.SAGE_FILL, D.SAGE_LINE, D.SAGE_TEXT
            else:
                fill, outline, color = (255, 255, 255, 8), (255, 255, 255, 40), D.TEXT_3
            cx += capsule(b.pen, b.td, cx, cy, t, size=csize, weight=600, pad=12,
                          fill=fill, outline=outline, color=color) + 6
        _draw_rich(b.td, lines, area.x + TAG_W + TAG_GAP, yy, lh, face, AMBER)
        yy += len(lines) * lh + SENT_GAP
    # 底部用法提示
    hy = area.y1 + 10
    b.pen.line([(area.x, hy - 6), (area.x1, hy - 6)], D.PANEL_LINE, 1)
    w = capsule(b.pen, b.td, area.x, hy + 24, "用法", size=21, weight=600, pad=14,
                fill=D.SAGE_FILL, outline=D.SAGE_LINE, color=D.SAGE_TEXT)
    hface, hlines, hlh, _, _ = fit_paragraph(ANCHOR_HINT, area.w - w - 20, 56, (22, 21, 20), lh_ratio=1.3)
    draw_lines(b.td, hlines, area.x + w + 20, hy, hlh, hface, D.TEXT_3)


# ---------------------------------------------------------------- 03 负面约束

ETERNAL_CN_CHIPS = ("不要画师签名", "不要日期时间", "不要水印")


def draw_negative(b, rect, items, not_seen, qc):
    """中文负面清单 + 反推依据 + 永不移除的三条。"""
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "03", "负面约束 · 中文", "中文出图工具用 · 每次必带")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    lab_w, gap = 224, 24
    tx, cw = area.x + lab_w + gap, area.w - lab_w - gap
    yy = area.y
    face, lines, lh, _, over = fit_paragraph("、".join(items) + "。", cw, area.h - 170,
                                             (27, 26, 25, 24, 23, 22, 21, 20), lh_ratio=1.34)
    b.td.text((area.x, yy + 4 + 0.36 * 24), "中文负面清单", font=font("sans", 24, 600), fill=D.TEXT, anchor="ls")
    b.td.text((area.x, yy + 38 + 0.36 * 20), "每次必带", font=font("sans", 20), fill=D.TEXT_3, anchor="ls")
    draw_lines(b.td, lines, tx, yy, lh, face, D.TEXT_2)
    yy += max(len(lines) * lh, 60) + 16
    if over:
        qc.warn("03 中文负面清单放不下，已缩小字号")
    if not_seen:
        nface, nlines, nlh, _, _ = fit_paragraph("图里看不到：" + not_seen, cw, 64, (23, 22, 21, 20), lh_ratio=1.34)
        b.td.text((area.x, yy + 4 + 0.36 * 22), "反推依据", font=font("sans", 22, 600), fill=D.TEXT_3, anchor="ls")
        b.td.text((area.x, yy + 36 + 0.36 * 18), "图里看不到的形态", font=font("sans", 18), fill=D.TEXT_3, anchor="ls")
        draw_lines(b.td, nlines, tx, yy, nlh, nface, D.TEXT_3)
        yy += len(nlines) * nlh + 16
    b.td.text((area.x, yy + 4 + 0.36 * 24), "永不移除", font=font("sans", 24, 600), fill=AMBER, anchor="ls")
    cx = tx
    for it in ETERNAL_CN_CHIPS:
        cx += capsule(b.pen, b.td, cx, yy + 22, it, size=23, weight=500, pad=18,
                      fill=AMBER_FILL, outline=AMBER_LINE, color=AMBER) + 12
    if yy + 46 > area.y1:
        qc.warn("03 负面约束放不下（超出约 %d px），请删减条目" % (yy + 46 - area.y1))

# ---------------------------------------------------------------- 05 场景段配方

def draw_formula(b, rect, sf, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "04", "场景段配方", "接在锚定段后面 · 只写变量")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    over = False
    yy = area.y
    if sf["intro"]:
        face, lines, lh, _, _ = fit_paragraph(sf["intro"], area.w, 68, (23, 22, 21), lh_ratio=1.34)
        draw_lines(b.td, lines, area.x, yy, lh, face, D.TEXT_3)
        yy += len(lines) * lh + 12
    if sf["light_types"]:
        _label(b.td, area.x, yy, "光型选项 · 每个场景都写明光源与光型")
        yy += 34
        cx, row = area.x, 0
        for t in sf["light_types"]:
            w = font("sans", 23, 500).getlength(t) + 36
            if cx > area.x and cx + w > area.x1:
                cx, row = area.x, row + 1
            capsule(b.pen, b.td, cx, yy + row * 50 + 21, t, size=23, pad=18)
            cx += w + 12
        yy += (row + 1) * 50 + 10

    recipes = sf["recipes"]
    if recipes:
        pad, body_lh = 16, 30

        def layout(rc, width):
            inner_w = width - 2 * pad - 10
            laid = [wrap(t, font("sans", 23), inner_w) for t in rc["lines"]]
            return laid, 2 * pad + 34 + sum(len(l) for l in laid) * body_lh + (34 if rc["ratio"] else 0)

        def card(x, y0, w, h, rc, laid):
            b.pen.rect((x, y0, x + w, y0 + h), radius=16, fill=D.CARD_FILL, outline=D.CARD_LINE, width=1)
            b.pen.rect((x, y0 + 14, x + 6, y0 + h - 14), radius=3, fill=D.SAGE_LINE)
            tx = x + pad + 10
            b.td.text((tx, y0 + pad + 17), rc["name"], font=font("sans", 24, 600), fill=D.TEXT, anchor="ls")
            if rc["use"] and font("sans", 24, 600).getlength(rc["name"]) + 24 + font("sans", 20).getlength(rc["use"]) < w - 2 * pad:
                b.td.text((x + w - pad, y0 + pad + 18), rc["use"], font=font("sans", 20), fill=D.TEXT_3, anchor="rs")
            cy = y0 + pad + 34
            for lines in laid:
                draw_lines(b.td, lines, tx, cy, body_lh, font("sans", 23), D.TEXT_2)
                cy += len(lines) * body_lh
            if rc["ratio"]:
                b.td.text((tx, cy + 24), "画幅  " + rc["ratio"], font=font("sans", 20), fill=D.TEXT_3, anchor="ls")

        for group in ([recipes] if len(recipes) <= 2 else [[rc] for rc in recipes]):
            gap = 20
            card_w = (area.w - gap * (len(group) - 1)) / len(group)
            laid = [layout(rc, card_w) for rc in group]
            card_h = max(h for _, h in laid)
            if yy + card_h > area.y1:
                over = True
            for i, rc in enumerate(group):
                card(area.x + i * (card_w + gap), yy, card_w, card_h, rc, laid[i][0])
            yy += card_h + 12

    ex = sf["example"]
    if ex["text"]:
        _label(b.td, area.x, yy, "示例场景段" + (" · " + ex["title"] if ex["title"] else ""))
        yy += 32
        eface, elines, elh, _, eover = fit_paragraph(ex["text"], area.w, max(40, area.y1 - yy), (24, 23, 22, 21, 20), lh_ratio=1.34)
        over = over or eover
        draw_lines(b.td, elines, area.x, yy, elh, eface, D.TEXT)
    if over:
        qc.warn("05 场景段配方放不下，请压缩配方或示例")


# ---------------------------------------------------------------- 06 概念 → 场景段示例

def draw_translations(b, rect, rows, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "05", "概念 → 场景段示例", "抽象主题落成具体画面 · 可直接用")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    n = max(1, len(rows))
    topic_w = 190
    row_h = (area.h - 6) / n
    size = next((v for v in (24, 23, 22, 21, 20) if 2 * round(v * 1.34) <= row_h - 2), 20)
    lh = round(size * 1.34)
    max_lines = max(1, int((row_h - 2) // lh))
    face, tface = font("sans", size), font("sans", size, 600)
    for i, r in enumerate(rows):
        ry = area.y + i * row_h
        if i:
            _hairline(b, area.x, area.x1, ry)
        lines = wrap(r["scene"], face, area.w - topic_w - 20)
        if len(lines) > max_lines:
            qc.warn("06 第 %d 行「%s」的场景描述超出 %d 行，已截断" % (i + 1, r["topic"], max_lines))
        lines = lines[:max_lines]
        y0 = ry + (row_h - len(lines) * lh) / 2
        b.td.text((area.x, ry + row_h / 2 + 0.36 * size), r["topic"], font=tface, fill=D.SAGE_TEXT, anchor="ls")
        draw_lines(b.td, lines, area.x + topic_w, y0, lh, face, D.TEXT_2)


# ---------------------------------------------------------------- 07 使用规则

def draw_rules(b, rect, rules, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "06", "使用规则", "硬约束 · 写场景前逐条对照")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    lab_w = 190
    tw = area.w - lab_w - 20
    for size in (26, 25, 24, 23, 22, 21, 20):
        face = font("sans", size)
        lh = round(size * 1.36)
        laid = [wrap(r["text"], face, tw) for r in rules]
        total = sum(len(l) * lh for l in laid) + 16 * (len(laid) - 1)
        if total <= area.h:
            break
    if total > area.h:
        qc.warn("07 使用规则放不下（超出约 %d px），请压缩文字" % (total - area.h))
    yy = area.y
    for i, (r, lines) in enumerate(zip(rules, laid)):
        if i:
            _hairline(b, area.x, area.x1, yy - 8)
        b.td.text((area.x, yy + lh / 2 + 0.38 * 22), r["label"], font=font("sans", 22, 600), fill=D.SAGE_TEXT, anchor="ls")
        draw_lines(b.td, lines, area.x + lab_w, yy, lh, face, D.TEXT)
        yy += len(lines) * lh + 16
    # 底部还有位置就放三条铁律（百图斩的固定纪律，不随风格变）
    pad, ih = 20, 30
    card_h = 2 * pad + 32 + len(IRON_RULES) * ih
    top = area.y1 - card_h
    if yy + 10 <= top:
        b.pen.rect((area.x, top, area.x1, area.y1), radius=16, fill=AMBER_FILL, outline=AMBER_LINE, width=1)
        _label(b.td, area.x + pad, top + pad, "三条铁律", AMBER)
        for i, t in enumerate(IRON_RULES):
            cy = top + pad + 32 + i * ih + ih / 2
            b.td.text((area.x + pad, cy + 0.38 * 18), IRON_NUMS[i], font=font("sans", 20, 600), fill=AMBER, anchor="ls")
            b.td.text((area.x + pad + 38, cy + 0.38 * 22), t, font=font("sans", 22), fill=D.TEXT_2, anchor="ls")


# ---------------------------------------------------------------- 01 参考图

REF_GAP = 28            # 参考图之间、上一行的标签行与下一行之间的间距
REF_MIN_W = 320         # 每张图的最小显示宽度：再窄就放不下下方的「id · 尺寸 · 分格」标签


def _fit(r, max_w, max_h):
    """参考图等比缩到不超过 max_w × max_h，返回 (宽, 高)。"""
    k = min(max_w / r["width"], max_h / r["height"])
    return int(r["width"] * k), int(r["height"] * k)


def _row(refs, idx, x, y, w, h):
    """一行里等格并排铺 idx 这几张：格内缩到最大、水平居中、顶对齐。返回 [(序号, x, y, 宽, 高)…]。"""
    slot = (w - REF_GAP * (len(idx) - 1)) / len(idx)
    out = []
    for k, i in enumerate(idx):
        tw, th = _fit(refs[i], slot, h)
        out.append((i, round(x + k * (slot + REF_GAP) + (slot - tw) / 2), y, tw, th))
    return out


def _ref_boxes(refs, area, label_h):
    """参考图在模块里的摆法，返回每张图的 (序号, x, y, 宽, 高)。

    一到两张照旧横排。三张时在三种摆法里选显示总面积最大的：横排 / 上二下一 /
    第一张大图 + 另两张上下叠放——近方图和横图靠后两种才填得满模块，竖图仍横排。
    前提是没有哪张图比横排时小过一成半。摆不满时上下留白均分，不把空白全堆在底部。
    """
    box_h = area.h - label_h
    n = len(refs)
    row = _row(refs, range(n), area.x, area.y, area.w, box_h)
    if n == 3:
        base = {i: w for i, _, _, w, _ in row}
        sep = label_h + 12                      # 上一行的标签行 + 行距
        half = (box_h - sep) / 2
        top = _row(refs, [0, 1], area.x, area.y, area.w, half)
        bottom = _row(refs, [2], area.x, area.y + half + sep, area.w, half)
        big = (0, area.x, area.y) + _fit(refs[0], area.w - REF_GAP - REF_MIN_W, box_h)
        rx, rw = area.x + big[3] + REF_GAP, area.w - big[3] - REF_GAP
        right_top = _row(refs, [1], rx, area.y, rw, half)
        right_bottom = _row(refs, [2], rx, area.y + half + sep, rw, half)

        def ok(c):
            return all(w >= base[i] * 0.85 and w >= REF_MIN_W for i, _, _, w, _ in c)

        cands = [c for c in (row, top + bottom, [big] + right_top + right_bottom) if ok(c)]
        row = max(cands, key=lambda c: sum(w * h for _, _, _, w, h in c))
    used = max(y + h for _, _, y, _, h in row) + label_h - min(y for _, _, y, _, h in row)
    shift = max(0, box_h - used) / 2
    return [(i, x, y + shift, w, h) for i, x, y, w, h in row]


def draw_refs(b, rect, refs, zooms, qc):
    """参考图尽量大地展示：叠分格接缝与编号，框出下方要放大的区域。"""
    panel(b, rect)
    inner = rect.inset(D.PAD)
    n_panels = sum(len(r.get("panels", [])) for r in refs)
    samples = n_panels + sum(1 for r in refs if not r.get("panels"))     # 没分格的图各算一格
    suffix = "%d 张 · %s" % (len(refs), ("%d 格样本" % samples) if n_panels else "单幅")
    if zooms:
        suffix += " · 琥珀框 = 09 的放大区域"
    y = module_title(b, inner, "01", "参考图", suffix)
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    label_h = 44
    box_h = area.h - label_h
    boxes = _ref_boxes(refs, area, label_h)
    info = None
    if len(refs) == 1 and area.w - boxes[0][3] >= 460:
        i, _, _, tw, th = boxes[0]
        boxes = [(i, area.x, area.y, tw, th)]      # 单图靠左、顶对齐，右侧留给信息栏
        info = Rect(area.x + tw + 56, area.y, area.x1 - area.x - tw - 56, box_h)

    tface = font("sans", 20, 700)
    for i, sx, ty, tw, th in boxes:
        r = refs[i]
        img = Image.open(r["source"]).convert("RGB").resize((tw, th), Image.LANCZOS)
        b.paste(img, (sx, ty), radius=14)
        b.over.pen.rect((sx + 1, ty + 1, sx + tw - 1, ty + th - 1), radius=14,
                        outline=(255, 255, 255, 54), width=1)
        k = th / r["height"]
        panels = r.get("panels", [])
        for sy in r.get("seams_px", []):
            yy = ty + sy * k
            b.over.pen.line([(sx + 2, yy), (sx + tw - 2, yy)], AMBER + (200,), 3)
        for p in panels:
            py = ty + p["box_px"][1] * k
            w = tface.getlength(p["label"]) + 22
            b.over.pen.rect((sx + 12, py + 12, sx + 12 + w, py + 46), radius=8, fill=AMBER + (235,))
            b.td.text((sx + 23, py + 29 + 0.36 * 20), p["label"], font=tface, fill=INK, anchor="ls")
        placed = []
        labels = [(sx + 12, ty + p["box_px"][1] * k + 12, sx + 34 + tface.getlength(p["label"]),
                   ty + p["box_px"][1] * k + 46) for p in panels]
        for j, z in enumerate(zooms):
            if z["ref"] != r["id"]:
                continue
            x0, y0, x1, y1 = z["box"]
            bx0, by0 = sx + x0 / 100 * tw, ty + y0 / 100 * th
            bx1, by1 = sx + x1 / 100 * tw, ty + y1 / 100 * th
            b.over.pen.rect((bx0, by0, bx1, by1), outline=(12, 18, 16, 150), width=6)
            b.over.pen.brackets((bx0, by0, bx1, by1), AMBER + (245,), width=4, arm=min(30, (bx1 - bx0) / 3))
            # 编号依次试四个角：避开图片边缘、分格标签和已放的编号
            def free(c):
                cx_, cy_ = c
                if not (sx + 26 <= cx_ <= sx + tw - 26 and ty + 26 <= cy_ <= ty + th - 26):
                    return False
                if any(cx_ + 23 > l[0] and cx_ - 23 < l[2] and cy_ + 23 > l[1] and cy_ - 23 < l[3] for l in labels):
                    return False
                return all(math.hypot(cx_ - q[0], cy_ - q[1]) >= 52 for q in placed)
            bxc, byc = next((c for c in ((bx0, by0), (bx1, by0), (bx0, by1), (bx1, by1)) if free(c)), (bx0, by0))
            placed.append((bxc, byc))
            _badge(b, bxc, byc, j + 1, r=21)
        label = "%s  ·  %d × %d  ·  %s" % (r["id"], r["width"], r["height"],
                                          ("%d 格" % len(panels)) if panels else "单幅")
        b.td.text((sx, ty + th + 31), label, font=font("sans", 23, 500), fill=D.TEXT_2, anchor="ls")
    if info:
        _refs_info(b, info, refs[0], len(zooms))


def _refs_info(b, rect, ref, n_zooms):
    """只有一张参考图时，右侧留白处放来源信息与图例。"""
    seams = ref.get("seams_px", [])
    rows = [("来源文件", ref["original"].replace("\\", "/").rsplit("/", 1)[-1]),
            ("尺寸", "%d × %d px" % (ref["width"], ref["height"])),
            ("分格", ("%d 格 · 接缝 y = %s px" % (len(ref.get("panels", [])), " / ".join(str(s) for s in seams)))
             if seams else "未检测到分格（单幅）"),
            ("裁切", "x %g–%g · y %g–%g %%" % (ref["crop"][0], ref["crop"][2], ref["crop"][1], ref["crop"][3])
             if ref.get("crop") else "无")]
    yy = rect.y
    for k_, v in rows:
        lines = wrap(v, font("sans", 24), rect.w - 160)
        b.td.text((rect.x, yy + 19 + 0.36 * 24), k_, font=font("sans", 24), fill=D.TEXT_3, anchor="ls")
        draw_lines(b.td, lines, rect.x + 160, yy, 38, font("sans", 24, 500), D.TEXT_2)
        yy += len(lines) * 38 + 8
    yy += 18
    _hairline(b, rect.x, rect.x1, yy)
    yy += 24
    if n_zooms:
        b.pen.ellipse((rect.x, yy + 6, rect.x + 34, yy + 40), fill=AMBER)
        b.td.text((rect.x + 17, yy + 23 + 0.36 * 19), "1", font=font("mono", 19, 700), fill=INK, anchor="ms")
        lines = wrap("带编号的方框 = 09 模块的放大区域", font("sans", 24), rect.w - 54)
        draw_lines(b.td, lines, rect.x + 54, yy, 38, font("sans", 24), D.TEXT_3)
        yy += len(lines) * 38 + 10
    if seams:
        b.pen.line([(rect.x, yy + 17), (rect.x + 34, yy + 17)], AMBER + (200,), 5)
        lines = wrap("琥珀色横线 = 分格接缝（组图的格间线）", font("sans", 24), rect.w - 54)
        draw_lines(b.td, lines, rect.x + 54, yy, 38, font("sans", 24), D.TEXT_3)


# ---------------------------------------------------------------- 07 溯源识人

def draw_provenance(b, rect, prov, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "07", "溯源识人", "第 0 步 · 先认人再拆风格")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    lab_w = 100
    rows = [("作者", "%s（置信度：%s）" % (prov["author"], prov["confidence"])),
            ("依据", "".join(CIRCLED[i] + t for i, t in enumerate(prov["basis"][:6]))),
            ("谱系", prov["lineage"]), ("纪律", prov["name_rule"])]
    tw = area.w - lab_w
    widths = [tw - 320, tw, tw, tw]          # 作者行右侧要放置信度三档
    for size in (24, 23, 22, 21, 20, 19, 18):
        face = font("sans", size)
        lh = round(size * 1.36)
        laid = [wrap(t, face, w) for (_, t), w in zip(rows, widths)]
        total = sum(len(l) * lh for l in laid) + 8 * (len(laid) - 1)
        if total <= area.h:
            break
    if total > area.h:
        qc.warn("07 溯源信息放不下（超出约 %d px），请压缩 provenance" % (total - area.h))
    yy = area.y
    for i, ((lab, _), lines) in enumerate(zip(rows, laid)):
        b.td.text((area.x, yy + lh / 2 + 0.38 * size), lab, font=font("sans", size), fill=D.TEXT_3, anchor="ls")
        draw_lines(b.td, lines, area.x + lab_w, yy, lh, face, D.TEXT_2)
        if i == 0:
            cx = area.x1
            for name in reversed(("确认", "高置信", "未知")):
                cx -= font("sans", 19, 600).getlength(name) + 26
                active = name == prov["confidence"]
                capsule(b.pen, b.td, cx, yy + lh / 2, name, size=19, weight=600, pad=13,
                        fill=D.SAGE if active else (255, 255, 255, 8),
                        outline=D.SAGE if active else (255, 255, 255, 40), color=INK if active else D.TEXT_3)
                cx -= 8
        yy += len(lines) * lh + 8

# ---------------------------------------------------------------- 09 量化指纹与主色板

def draw_fingerprint(b, rect, fp, verdict, roles, qc):
    guessed = [h["hex"] for role in roles for h in role["hexes"] if not h["measured"]]
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "08", "量化指纹与主色板",
                     "脚本实测 · 可复核" + (" · 琥珀点 = 目测色" if guessed else ""))
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    pooled = fp["pooled"]
    key = verdict["key"]

    # 左：逐格实测表
    table_w = 1700
    rows = []
    for r in fp["refs"]:
        if r.get("panels"):
            rows.extend((p["label"], p) for p in r["panels"])
        else:
            rows.append((r["id"] + " 整图", r["image"]))
    head_h = 28
    row_h = (area.h - head_h) / (len(rows) + 1)
    fsize = 22 if row_h >= 36 else (21 if row_h >= 28 else 19)
    head = font("sans", 18, 500)
    cols = ["Y 中位", "S 中位", "S p90", "高饱 %", "暖光 %", "冷影 %", "暖Y / 冷Y"]
    lx, bw = area.x + 180, 270
    nx0 = lx + bw + 24
    ncw = (area.x + table_w - nx0) / 7
    b.td.text((area.x, area.y + 22), "格", font=head, fill=D.TEXT_3, anchor="ls")
    b.td.text((lx, area.y + 22), "明度三段 · 暗 / 中 / 亮", font=head, fill=D.TEXT_3, anchor="ls")
    for i, c in enumerate(cols):
        b.td.text((nx0 + ncw * (i + 1), area.y + 22), c, font=head, fill=D.TEXT_3, anchor="rs")
    b.pen.line([(area.x, area.y + head_h - 2), (area.x + table_w, area.y + head_h - 2)], D.PANEL_LINE, 1)
    vface, lface, kface = font("sans", fsize, 500), font("sans", fsize, 600), font("sans", 18, 600)
    bar_h = max(14, row_h - 20)
    for i, (name, m) in enumerate(rows + [("合并", pooled)]):
        last = i == len(rows)
        ry = area.y + head_h + i * row_h
        if i:
            b.pen.line([(area.x, ry), (area.x + table_w, ry)], D.HAIRLINE if last else D.PANEL_LINE, 1)
        cy = ry + row_h / 2
        by = cy + 0.36 * fsize
        k = _key(m)
        b.td.text((area.x, by), name, font=lface, fill=D.TEXT, anchor="ls")
        b.td.text((area.x + lface.getlength(name) + 12, cy + 0.36 * 18), KEY_CN[k],
                  font=kface, fill=KEY_COLOR[k], anchor="ls")
        y0, x = cy - bar_h / 2, lx
        for val, col, tcol in ((m["dark"], (28, 36, 40), (226, 233, 229)),
                               (m["mid"], D.SAGE, (18, 28, 24)),
                               (m["bright"], (237, 234, 227), (18, 28, 24))):
            w = bw * val / 100
            if w > 0:
                b.pen.rect((x, y0, x + w, y0 + bar_h), fill=col)
            if w >= 44:
                b.td.text((x + w / 2, cy + 0.36 * 16), "%.0f" % round(val), font=font("sans", 16, 600),
                          fill=tcol, anchor="ms")
            x += w
        b.pen.rect((lx, y0, lx + bw, y0 + bar_h), radius=3, outline=(255, 255, 255, 70), width=1)
        vals = [str(m["y_median"]), "%.3f" % m["s_median"], "%.3f" % m["s_p90"], "%.1f" % m["hsat"],
                "%.1f" % m["warm"], "%.1f" % m["cool"],
                "%s / %s" % ("–" if m["warm_y"] is None else m["warm_y"],
                             "–" if m["cool_y"] is None else m["cool_y"])]
        for j, v in enumerate(vals):
            b.td.text((nx0 + ncw * (j + 1), by), v, font=vface, fill=D.TEXT_2, anchor="rs")

    # 右：明度基调判定 + 结论（同一行），下面是按角色归并的主色板
    rx = area.x + table_w + 40
    rw = area.x1 - rx
    label = "%s  %s" % (KEY_FULL[key], KEY_EN[key])
    cw = capsule(b.pen, b.td, rx, area.y + 30, label, size=26, weight=700, pad=20, fill=D.SAGE, outline=D.SAGE, color=INK)
    pface, plines, plh, _, over = fit_paragraph("；".join(verdict["points"]) + "。", rw - cw - 28, 58, (22, 21, 20),
                                                weight=500, lh_ratio=1.26)
    if over:
        qc.warn("09 指纹结论放不下（最多两行），请压缩 verdict.points")
    draw_lines(b.td, plines, rx + cw + 28, area.y + 2, plh, pface, D.TEXT)
    ry = area.y + 64
    rh = min(42, (area.y1 - ry) / max(1, len(roles)))
    side = max(18, rh - 10)
    nface, hface = font("sans", 22, 600), font("mono", 16)
    sx0 = rx + 200
    for i, role in enumerate(roles[:7]):
        cy = ry + i * rh + rh / 2
        name = role["role"]
        while nface.getlength(name) > 180 and nface.size > 15:
            nface = font("sans", nface.size - 1, 600)
        b.td.text((rx, cy + 0.36 * nface.size), name, font=nface, fill=D.TEXT, anchor="ls")
        for j, h in enumerate(role["hexes"][:6]):
            sx = sx0 + j * 150
            b.pen.rect((sx, cy - side / 2, sx + side, cy + side / 2), radius=5, fill=tuple(h["rgb"]),
                       outline=(255, 255, 255, 70), width=1)
            if not h["measured"]:
                b.pen.ellipse((sx + side - 9, cy - side / 2 - 3, sx + side + 5, cy - side / 2 + 11), fill=AMBER)
            b.td.text((sx + side + 10, cy + 0.36 * 16), h["hex"], font=hface, fill=D.TEXT_2, anchor="ls")


# ---------------------------------------------------------------- 10 逐区域放大目检

def zoom_crop(img, box):
    """把百分比选区扩成尽量大的正方形并裁出，返回 (裁切图, 边长 px)。"""
    x0, y0, x1, y1 = (v / 100 for v in box)
    bx0, by0, bx1, by1 = x0 * img.width, y0 * img.height, x1 * img.width, y1 * img.height
    s = min(max(bx1 - bx0, by1 - by0, 8), img.width, img.height)
    cx, cy = (bx0 + bx1) / 2, (by0 + by1) / 2
    fx = min(max(cx - s / 2, 0), img.width - s)
    fy = min(max(cy - s / 2, 0), img.height - s)
    fx, fy, s = round(fx), round(fy), max(1, round(s))
    return img.crop((fx, fy, min(img.width, fx + s), min(img.height, fy + s))), s


def draw_zooms(b, rect, refs, zooms, qc):
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "09", "逐区域放大目检", "%d 处 · 原分辨率裁切 · 第 2 步证据" % len(zooms))
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    n = max(1, len(zooms))
    gap = 28
    slot_w = (area.w - gap * (n - 1)) / n
    side = area.h
    cap_gap = 24
    cap_w = slot_w - side - cap_gap
    srcs = {r["id"]: r for r in refs}
    for i, z in enumerate(zooms):
        r = srcs[z["ref"]]
        img = Image.open(r["source"]).convert("RGB")
        crop, s = zoom_crop(img, z["box"])
        panel_label = r["id"]
        for p in r.get("panels", []):
            if p["box_pct"][0] <= (z["box"][1] + z["box"][3]) / 2 <= p["box_pct"][1]:
                panel_label = p["label"]
        sx = round(area.x + i * (slot_w + gap))
        b.paste(crop.resize((side, side), Image.LANCZOS), (sx, area.y), radius=14)
        b.over.pen.rect((sx + 1, area.y + 1, sx + side - 1, area.y + side - 1), radius=14,
                        outline=(255, 255, 255, 54), width=1)
        _badge(b, sx + 24, area.y + 24, i + 1)
        tx = sx + side + cap_gap
        b.td.text((tx, area.y + 27), z["title"], font=font("sans", 25, 600), fill=D.TEXT, anchor="ls")
        x0, y0, x1, y1 = (round(v) for v in z["box"])
        meta = "%s  x %d–%d, y %d–%d  %.1f×" % (panel_label, x0, x1, y0, y1, side / s)
        mface = font("mono", 17)
        while mface.getlength(meta) > cap_w and mface.size > 13:
            mface = font("mono", mface.size - 1)
        b.td.text((tx, area.y + 55), meta, font=mface, fill=D.TEXT_3, anchor="ls")
        tface, lines, lh, _, over = fit_paragraph(z["note"], cap_w, area.h - 68, (22, 21, 20, 19), lh_ratio=1.34)
        if over:
            qc.warn("10 放大区域「%s」的说明放不下，请压缩文字" % z["title"])
        draw_lines(b.td, lines, tx, area.y + 68, lh, tface, D.TEXT_2)


# ---------------------------------------------------------------- 11 骨架 vs 可变

def draw_skeleton(b, rect, sk, var, content_traits, qc):
    """骨架特征、可变特征各一栏；有「禁入档案的内容特征」时在右边加第三栏。"""
    panel(b, rect)
    inner = rect.inset(D.PAD)
    y = module_title(b, inner, "10", "骨架 vs 可变", "第 3 步 · 跨图互证")
    area = Rect(inner.x, y, inner.w, inner.y1 - y)
    gap = 40
    usable = area.w - gap * (2 if content_traits else 1)
    widths = (usable * 0.46, usable * 0.26, usable * 0.28) if content_traits else (usable * 0.56, usable * 0.44)
    for ci, (title, color, items, solid) in enumerate((("骨架特征 → 进锚定段", D.SAGE_TEXT, sk, True),
                                                        ("可变特征 → 进场景段", AMBER, var, False))):
        x = area.x + ci * (widths[ci - 1] + gap) if ci else area.x
        _label(b.td, x, area.y, title, color)
        laid, lh, face, total = [], 0, None, 0
        for size in (23, 22, 21, 20):
            face = font("sans", size)
            lh = round(size * 1.3)
            laid = [wrap(t, face, widths[ci] - 32) for t in items]
            total = sum(len(l) * lh for l in laid)
            if total <= area.h - 38:
                break
        if total > area.h - 38:
            qc.warn("11「%s」条目放不下（超出约 %d px），请减少条目或缩短文字" % (title, total + 38 - area.h))
        yy = area.y + 38
        for lines in laid:
            if lines:
                cy = yy + lh / 2
                if solid:
                    b.pen.ellipse((x + 6, cy - 6, x + 18, cy + 6), fill=D.SAGE)
                else:
                    b.pen.ellipse((x + 6, cy - 6, x + 18, cy + 6), outline=AMBER, width=2)
                draw_lines(b.td, lines, x + 32, yy, lh, face, D.TEXT if solid else D.TEXT_2)
            yy += len(lines) * lh
    if content_traits:
        x, w = area.x + widths[0] + widths[1] + 2 * gap, widths[2]
        b.pen.rect((x, area.y, x + w, area.y1), radius=14, fill=AMBER_FILL, outline=AMBER_LINE, width=1)
        _label(b.td, x + 22, area.y + 14, "禁入档案的内容特征", AMBER, 21)
        b.td.text((x + 22, area.y + 52 + 0.36 * 18), "只对这组参考图成立，换题材时场景自由",
                  font=font("sans", 18), fill=D.TEXT_3, anchor="ls")
        tface, tlines, tlh, _, over = fit_paragraph(content_traits, w - 44, area.h - 92, (22, 21, 20, 19), lh_ratio=1.34)
        if over:
            qc.warn("11「禁入档案的内容特征」放不下，请压缩 provenance.content_traits")
        draw_lines(b.td, tlines, x + 22, area.y + 86, tlh, tface, D.TEXT_2)
