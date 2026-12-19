# -*- coding: utf-8 -*-
"""蒸馏板的版式骨架：4800 × 3200（3:2）。

行 A   01 参考图（大图）            | 02 风格锚定段（中文）
                                    | 03 负面约束（中文）
行 C   04 场景段配方 | 05 概念 → 场景段示例 | 06 使用规则
依据带 07 溯源识人                    | 08 量化指纹与主色板
       09 逐区域放大目检              | 10 骨架 vs 可变

行高固定，行内宽度按内容需要分配；模块数量不随输入变化，变的是每个模块里的条目数。
"""
import sd_draw as D

TOP = 378          # 内容区顶（页眉在它上面）
BOTTOM = 3060      # 内容区底


def compute():
    content = D.Rect(D.M, TOP, D.W - 2 * D.M, BOTTOM - TOP)
    g = D.G
    r_a, r_c = content.rows([1250, 560], g)
    refs, right = r_a.cols([1860, r_a.w - 1860 - g], g)
    anchor, neg = right.rows([760, right.h - 760 - g], g)
    formula, trans, rules = r_c.cols([1800, 1448, r_c.w - 1800 - 1448 - 2 * g], g)

    band = D.Rect(content.x, r_c.y1 + g, content.w, BOTTOM - r_c.y1 - g)
    label = D.Rect(band.x, band.y, band.w, 34)
    r_d, r_e = D.Rect(band.x, band.y + 34, band.w, band.h - 34).rows([366, 364], g)
    prov, fp = r_d.cols([1500, r_d.w - 1500 - g], g)
    zooms, skel = r_e.cols([3064, r_e.w - 3064 - g], g)
    return {"refs": refs, "anchor": anchor, "negative": neg, "formula": formula, "translations": trans,
            "rules": rules, "band_label": label, "provenance": prov, "fingerprint": fp, "zooms": zooms,
            "skeleton": skel}
