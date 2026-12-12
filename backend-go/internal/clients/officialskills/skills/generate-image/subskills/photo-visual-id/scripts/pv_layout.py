# -*- coding: utf-8 -*-
"""版式：根据原图画幅比例计算各模块的位置与大小。

两种骨架：
  P（竖幅，宽高比 < 0.85）  原图占满整个内容高度，其余模块在右侧排成两行：
                            [关键词 | 构图线稿 | 光影] / [关键细节 | 配色 | 提示词]
  L（方形 / 横幅）          原图在左上，右侧同样三列 [关键词 | 构图线稿 | 光影] 占满高度，
                            底部一整条放 [关键细节 | 配色 | 提示词]。
"""
from pv_draw import W, M, G, Rect

TOP = 300      # 内容区顶部（页眉之下）
BOTTOM = 1992  # 内容区底部（页脚之上）
CW = W - 2 * M
CH = BOTTOM - TOP


def _three_cols(area, ratios=(0.29, 0.43), gap=G):
    usable = area.w - 2 * gap
    b, c = round(usable * ratios[0]), round(usable * ratios[1])
    return area.cols([b, c, usable - b - c], gap)


def _bottom(area, gap=G):
    """关键细节 | 配色 | 提示词。提示词是最可直接取用的产出，宽度尽量留给它。"""
    usable = area.w - 2 * gap
    if usable >= 3000:      # 横幅：底部一整条。细节模块要 ≥1340 才能单行放下 5 张缩略图
        widths = [1340, 760, usable - 2100]
    else:                   # 竖幅：右侧下半行，细节自动换成 3+2、配色换成 3×2
        details = max(800, min(1000, round(usable * 0.36)))
        widths = [details, 460, usable - details - 460]
    return area.cols(widths, gap)


def compute(img_w, img_h):
    aspect = img_w / img_h
    rects = {}
    if aspect < 0.85:
        rects["mode"] = "P"
        hero_w = round(CH * aspect)
        rects["hero"] = Rect(M, TOP, hero_w, CH)
        side = Rect(M + hero_w + G, TOP, W - M - (M + hero_w + G), CH)
        row1 = round(CH * 0.46)
        top = Rect(side.x, side.y, side.w, row1)
        bottom = Rect(side.x, side.y + row1 + G, side.w, CH - row1 - G)
        rects["keywords"], rects["composition"], rects["light"] = _three_cols(top)
        rects["details"], rects["palette"], rects["prompts"] = _bottom(bottom)
    else:
        rects["mode"] = "L"
        band_h = 620      # 16:9 原图在 1076 高的上半行仍然放得下，所以横条可以占到 620
        top_h = CH - band_h - G
        hero_w = min(1836, round(top_h * aspect))
        hero_h = round(hero_w / aspect)
        rects["hero"] = Rect(M, TOP + (top_h - hero_h) // 2, hero_w, hero_h)
        side = Rect(M + hero_w + G, TOP, W - M - (M + hero_w + G), top_h)
        # 横幅原图右侧更窄，光影一栏需要宽一些才放得下示意图
        rects["keywords"], rects["composition"], rects["light"] = _three_cols(side, (0.27, 0.42))
        rects["details"], rects["palette"], rects["prompts"] = _bottom(Rect(M, TOP + top_h + G, CW, band_h))
    return rects
