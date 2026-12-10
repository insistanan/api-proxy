"""分析板与蒸馏板共用的主题、文字排版和超采样图层。"""
import math
import re

import numpy as np
from PIL import Image, ImageDraw, ImageFilter

from board_fonts import font

try:
    import cv2
except Exception:
    cv2 = None

SS = 2           # 图形层超采样倍率
G = 36           # 模块间距
PAD = 32         # 模块内边距

BG_TOP = (13, 25, 21)
BG_BOTTOM = (19, 21, 22)
PANEL_FILL = (255, 255, 255, 7)
PANEL_LINE = (255, 255, 255, 26)
HAIRLINE = (255, 255, 255, 36)
TEXT = (243, 245, 243, 255)
TEXT_2 = (204, 211, 207, 255)
TEXT_3 = (146, 157, 151, 255)
SAGE = (157, 181, 164)
SAGE_TEXT = (199, 217, 204, 255)
SAGE_FILL = (157, 181, 164, 36)
SAGE_LINE = (157, 181, 164, 112)
RED = (203, 86, 64)
CARD_FILL = (10, 15, 13, 198)
CARD_LINE = (255, 255, 255, 46)


class Rect:
    __slots__ = ("x", "y", "w", "h")

    def __init__(self, x, y, w, h):
        self.x, self.y, self.w, self.h = (int(round(v)) for v in (x, y, w, h))

    @property
    def x1(self):
        return self.x + self.w

    @property
    def y1(self):
        return self.y + self.h

    @property
    def cx(self):
        return self.x + self.w / 2

    @property
    def cy(self):
        return self.y + self.h / 2

    def inset(self, dx, dy=None):
        dy = dx if dy is None else dy
        return Rect(self.x + dx, self.y + dy, self.w - 2 * dx, self.h - 2 * dy)

    def cols(self, widths, gap):
        """按给定宽度横向切分，返回各列 Rect。"""
        out, x = [], self.x
        for wd in widths:
            out.append(Rect(x, self.y, wd, self.h))
            x += wd + gap
        return out

    def rows(self, heights, gap):
        out, y = [], self.y
        for ht in heights:
            out.append(Rect(self.x, y, self.w, ht))
            y += ht + gap
        return out

    def __repr__(self):
        return "Rect(%d, %d, %d, %d)" % (self.x, self.y, self.w, self.h)


class QC:
    """渲染过程中收集的问题，最后打印给调用者据此修正 analysis.json。"""

    def __init__(self):
        self.warnings = []
        self.notes = {}

    def warn(self, msg):
        self.warnings.append(msg)

    def note(self, key, value):
        self.notes[key] = value


def _downsample(layer, ss):
    """预乘 alpha 后做盒式降采样，避免透明像素把浅色线条的边缘拖黑。"""
    if ss == 1:
        return layer
    w, h = (v // ss for v in layer.size)
    arr = np.asarray(layer)
    a = arr[..., 3:4].astype(np.uint16)
    pm = ((arr[..., :3].astype(np.uint16) * a) // 255).astype(np.uint8)
    size = (w, h)
    if cv2 is not None:
        pm_s = cv2.resize(pm, size, interpolation=cv2.INTER_AREA)
        a_s = cv2.resize(arr[..., 3], size, interpolation=cv2.INTER_AREA)
    else:
        pm_s = np.asarray(Image.fromarray(pm).resize(size, Image.BOX))
        a_s = np.asarray(Image.fromarray(arr[..., 3]).resize(size, Image.BOX))
    a16 = a_s.astype(np.uint16)[..., None]
    rgb = np.where(a16 > 0, (pm_s.astype(np.uint16) * 255 + a16 // 2) // np.maximum(a16, 1), 0)
    return Image.fromarray(np.dstack([rgb, a_s[..., None]]).astype(np.uint8), "RGBA")


class Pen:
    """画在超采样图层上的笔：坐标按 1× 传入，内部放大 ss 倍。image 为图层本体，供贴投影用。"""

    def __init__(self, draw, ss, image):
        self.d, self.ss, self.image = draw, ss, image

    def _b(self, box):
        s = self.ss
        return tuple(int(round(v * s)) for v in box)

    def line(self, pts, fill, width=1.0):
        s = self.ss
        self.d.line([(x * s, y * s) for x, y in pts], fill=fill,
                    width=max(1, int(round(width * s))), joint="curve")

    def rect(self, box, radius=0, fill=None, outline=None, width=1.0):
        x0, y0, x1, y1 = box
        radius = max(0, min(radius, (x1 - x0) / 2, (y1 - y0) / 2))
        self.d.rounded_rectangle(self._b(box), radius=round(radius * self.ss), fill=fill,
                                 outline=outline, width=max(1, int(round(width * self.ss))))

    def ellipse(self, box, fill=None, outline=None, width=1.0):
        self.d.ellipse(self._b(box), fill=fill, outline=outline, width=max(1, int(round(width * self.ss))))

    def polygon(self, pts, fill):
        s = self.ss
        self.d.polygon([(x * s, y * s) for x, y in pts], fill=fill)

    def dashes(self, pts, fill, width=1.0, pattern=(10, 8)):
        """按 pattern=(实, 虚, 实, 虚…) 沿折线画虚线；pattern=(18, 6, 3, 6) 即点划线。"""
        for (x0, y0), (x1, y1) in zip(pts, pts[1:]):
            length = math.hypot(x1 - x0, y1 - y0)
            if length == 0:
                continue
            ux, uy = (x1 - x0) / length, (y1 - y0) / length
            s, k = 0.0, 0
            while s < length:
                e = min(s + pattern[k % len(pattern)], length)
                if k % 2 == 0:
                    self.line([(x0 + ux * s, y0 + uy * s), (x0 + ux * e, y0 + uy * e)], fill, width)
                s = e
                k += 1

    def arrow(self, p0, p1, fill, width=2.0, head=16):
        self.line([p0, p1], fill, width)
        ang = math.atan2(p1[1] - p0[1], p1[0] - p0[0])
        a = (p1[0] - head * math.cos(ang - 0.42), p1[1] - head * math.sin(ang - 0.42))
        b = (p1[0] - head * math.cos(ang + 0.42), p1[1] - head * math.sin(ang + 0.42))
        self.polygon([p1, a, b], fill)

    def bezier(self, p0, ctrl, p1, fill, width=2.0, steps=28):
        pts = []
        for i in range(steps + 1):
            t = i / steps
            u = 1 - t
            pts.append((u * u * p0[0] + 2 * u * t * ctrl[0] + t * t * p1[0],
                        u * u * p0[1] + 2 * u * t * ctrl[1] + t * t * p1[1]))
        self.line(pts, fill, width)

    def spline(self, points, fill, width=2.0, steps=14):
        """Catmull-Rom 样条，平滑穿过所有点。"""
        if len(points) < 3:
            self.line(points, fill, width)
            return
        pts = [points[0]] + list(points) + [points[-1]]
        out = []
        for i in range(1, len(pts) - 2):
            p0, p1, p2, p3 = pts[i - 1], pts[i], pts[i + 1], pts[i + 2]
            for k in range(steps):
                t = k / steps
                t2, t3 = t * t, t * t * t
                out.append(tuple(0.5 * (2 * p1[j] + (-p0[j] + p2[j]) * t
                                        + (2 * p0[j] - 5 * p1[j] + 4 * p2[j] - p3[j]) * t2
                                        + (-p0[j] + 3 * p1[j] - 3 * p2[j] + p3[j]) * t3) for j in (0, 1)))
        out.append(points[-1])
        self.line(out, fill, width)

    def brackets(self, box, fill, width=2.0, arm=18):
        """四角括号框。"""
        x0, y0, x1, y1 = box
        for cx, cy, sx, sy in ((x0, y0, 1, 1), (x1, y0, -1, 1), (x0, y1, 1, -1), (x1, y1, -1, -1)):
            self.line([(cx, cy), (cx + sx * arm, cy)], fill, width)
            self.line([(cx, cy), (cx, cy + sy * arm)], fill, width)

    def shadow(self, box, radius, blur, alpha=110, dy=6):
        """在图层自身坐标体系里贴一块柔和投影。box / blur 使用 1× 坐标。"""
        s = self.ss
        pad = blur * 3
        x0, y0, x1, y1 = (v * s for v in box)
        wd, ht = int(x1 - x0), int(y1 - y0)
        local = Image.new("RGBA", (wd + 2 * pad * s, ht + 2 * pad * s), (0, 0, 0, 0))
        ImageDraw.Draw(local).rounded_rectangle(
            (pad * s, pad * s + dy * s, pad * s + wd, pad * s + ht + dy * s),
            radius=round(radius * s), fill=(0, 0, 0, alpha))
        local = local.filter(ImageFilter.GaussianBlur(blur * s * 0.6))
        self.image.alpha_composite(local, (int(x0 - pad * s), int(y0 - pad * s)))


def rounded_mask(size, radius, ss=4):
    """圆角矩形蒙版：先在 ss× 下画再缩小，边缘平滑。"""
    wd, ht = size
    mask = Image.new("L", (wd * ss, ht * ss), 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, wd * ss - 1, ht * ss - 1), radius=radius * ss, fill=255)
    return mask.resize((wd, ht), Image.LANCZOS)


class Layer:
    """一块局部区域：图形走 pen（超采样），文字走 td（1×）。flatten() 得到 RGBA 图。"""

    def __init__(self, w, h, ss=SS):
        self.w, self.h, self.ss = int(w), int(h), ss
        self._shapes = Image.new("RGBA", (self.w * ss, self.h * ss), (0, 0, 0, 0))
        self._text = Image.new("RGBA", (self.w, self.h), (0, 0, 0, 0))
        self.pen = Pen(ImageDraw.Draw(self._shapes), ss, self._shapes)
        self.td = ImageDraw.Draw(self._text)

    def flatten(self):
        return Image.alpha_composite(_downsample(self._shapes, self.ss), self._text)


class Board:
    """整块分析板。合成顺序：底色 → 底层图形 → 照片 → 覆盖图形 → 文字。"""

    def __init__(self, bg, width, height):
        self.under = Layer(width, height)
        self.over = Layer(width, height)
        self.text = Image.new("RGBA", (width, height), (0, 0, 0, 0))
        self.td = ImageDraw.Draw(self.text)
        self.photos = []
        self.bg = bg

    @property
    def pen(self):
        return self.under.pen

    def paste(self, img, xy, radius=0):
        self.photos.append((img, (int(round(xy[0])), int(round(xy[1]))), radius))

    def compose(self):
        out = self.bg.convert("RGBA")
        out = Image.alpha_composite(out, _downsample(self.under._shapes, SS))
        for img, xy, radius in self.photos:
            if radius:
                out.paste(img, xy, rounded_mask(img.size, radius))
            else:
                out.paste(img, xy)
        out = Image.alpha_composite(out, _downsample(self.over._shapes, SS))
        out = Image.alpha_composite(out, self.text)
        return out.convert("RGB")


# ---------------------------------------------------------------- 文字

_TOKEN = re.compile(r"[A-Za-z0-9][A-Za-z0-9'’\-–./:%+#]*|\s+|.", re.S)
NO_START = set("，。、；：！？）》」』】〕｝”’%‰℃…—·,.;:!?)")
NO_END = set("（《「『【〔｛“‘(")


def wrap(text, face, max_w):
    """中英混排换行：汉字逐字可断，拉丁词整体不断，并处理行首 / 行尾禁则标点。"""
    lines = []
    for para in str(text).split("\n"):
        cur = ""
        for tok in _TOKEN.findall(para):
            if tok.isspace():
                if cur and not cur.endswith(" "):
                    cur += " "
                continue
            cand = cur + tok
            if not cur.strip() or face.getlength(cand.rstrip()) <= max_w:
                cur = cand
            elif tok in NO_START:            # 行首禁则：标点挤在上一行末尾
                cur = cand
            elif cur[-1] in NO_END:          # 行尾禁则：开括号挪到下一行
                carry = cur[-1]
                lines.append(cur[:-1].rstrip())
                cur = carry + tok
            else:
                lines.append(cur.rstrip())
                cur = tok
        lines.append(cur.rstrip())
    return lines


def fit_paragraph(text, max_w, max_h, sizes, role="sans", weight=400, lh_ratio=1.5):
    """字号从大到小试排，取第一个放得下的。返回 (face, lines, lh, size, overflow)。"""
    picked = None
    for size in sizes:
        face = font(role, size, weight)
        lines = wrap(text, face, max_w)
        lh = max(size + 2, round(size * lh_ratio))
        picked = (face, lines, lh, size)
        if len(lines) * lh <= max_h:
            return picked + (False,)
    return picked + (True,)


def baseline(top, lh, face):
    """让汉字字形在行框内垂直居中时应有的基线位置。"""
    return top + lh / 2 + 0.38 * face.size


def draw_lines(td, lines, x, y, lh, face, fill, align="left", width=0):
    for i, line in enumerate(lines):
        if not line:
            continue
        by = baseline(y + i * lh, lh, face)
        if align == "center":
            td.text((x + width / 2, by), line, font=face, fill=fill, anchor="ms")
        elif align == "right":
            td.text((x + width, by), line, font=face, fill=fill, anchor="rs")
        else:
            td.text((x, by), line, font=face, fill=fill, anchor="ls")


def text_width(s, face):
    return face.getlength(s)


def tracked(td, x, y, s, face, fill, tracking=3.0, align="left"):
    """带字距的单行文字（用于英文眉标）。y 为行框顶。"""
    total = sum(face.getlength(ch) for ch in s) + tracking * max(0, len(s) - 1)
    if align == "right":
        x -= total
    elif align == "center":
        x -= total / 2
    by = baseline(y, face.size + 4, face)
    for ch in s:
        td.text((x, by), ch, font=face, fill=fill, anchor="ls")
        x += face.getlength(ch) + tracking
    return total


def capsule(pen, td, x, cy, label, size=24, weight=500, pad=16, fill=SAGE_FILL, outline=SAGE_LINE,
            color=SAGE_TEXT):
    """绿色胶囊标签，垂直中心在 cy。返回宽度。"""
    face = font("sans", size, weight)
    h = round(size * 1.66)
    w = face.getlength(label) + 2 * pad
    pen.rect((x, cy - h / 2, x + w, cy + h / 2), radius=h / 2, fill=fill, outline=outline, width=1)
    td.text((x + pad, cy + 0.36 * size), label, font=face, fill=color, anchor="ls")
    return w


def panel(b, rect):
    b.pen.rect((rect.x, rect.y, rect.x1, rect.y1), radius=22, fill=PANEL_FILL, outline=PANEL_LINE, width=1)


def module_title(b, inner, num, title, suffix="", *, chip=38):
    """编号方块 + 标题 + 说明 + 延伸到右侧的细线。返回内容区起始 y。"""
    b.pen.rect((inner.x, inner.y, inner.x + chip, inner.y + chip), radius=10,
               fill=SAGE_FILL, outline=SAGE_LINE, width=1)
    b.td.text((inner.x + chip / 2, inner.y + chip / 2 + 0.36 * 21), num,
              font=font("mono", 21, 600), fill=SAGE_TEXT, anchor="ms")
    tx = inner.x + chip + 16
    size = 38
    face = font("sans", size, 600)
    while size > 28 and face.getlength(title) > inner.w - chip - 40:
        size -= 2
        face = font("sans", size, 600)
    b.td.text((tx, inner.y + chip / 2 + 0.36 * size), title, font=face, fill=TEXT, anchor="ls")
    end = tx + face.getlength(title)
    if suffix:
        sface = font("sans", 23, 400)
        if end + 16 + sface.getlength(suffix) < inner.x1 - 80:
            b.td.text((end + 16, inner.y + chip / 2 + 0.36 * 23), suffix, font=sface, fill=TEXT_3, anchor="ls")
            end += 16 + sface.getlength(suffix)
    if end + 24 < inner.x1:
        b.pen.line([(end + 24, inner.y + chip / 2), (inner.x1, inner.y + chip / 2)], PANEL_LINE, 1)
    return inner.y + chip + 24


def draw_chips(b, right, cy, labels, size):
    left = right
    for label in labels:
        left -= font("sans", size, 500).getlength(label) + 40
        capsule(b.pen, b.td, left, cy, label, size=size, pad=20,
                fill=(255, 255, 255, 10), outline=(255, 255, 255, 48), color=TEXT_2)
        left -= 12
    return right - left


def board_footer(b, width, margin, y, left, center, right):
    b.pen.line([(margin, y), (width - margin, y)], PANEL_LINE, 1)
    baseline = y + 34
    for x, text, face, anchor in ((margin, left, "sans", "ls"), (width / 2, center, "sans", "ms"),
                                  (width - margin, right, "mono", "rs")):
        b.td.text((x, baseline), text, font=font(face, 21), fill=TEXT_3, anchor=anchor)


def make_background(width, height):
    """深墨绿 → 炭黑的斜向渐变，带一点左上柔光、四周暗角和细颗粒。"""
    sw, sh = 240, 135
    yn, xn = np.mgrid[0:sh, 0:sw]
    yn, xn = yn / (sh - 1), xn / (sw - 1)
    t = np.clip(0.68 * yn + 0.32 * xn, 0, 1)[..., None]
    img = np.array(BG_TOP, np.float32) * (1 - t) + np.array(BG_BOTTOM, np.float32) * t
    dist = np.sqrt(((xn - 0.16) * 1.75) ** 2 + (yn - 0.02) ** 2)
    img += (np.clip(1 - dist / 0.95, 0, 1) ** 2 * 13)[..., None] * np.array([0.5, 1.0, 0.8], np.float32)
    vx, vy = (xn - 0.5) * 2, (yn - 0.5) * 2
    img *= (1 - 0.20 * np.clip((vx ** 2 * 0.6 + vy ** 2) / 2, 0, 1))[..., None]
    up = Image.fromarray(np.clip(img + 0.5, 0, 255).astype(np.uint8), "RGB").resize((width, height), Image.BICUBIC)
    arr = np.asarray(up).astype(np.int16)
    noise = np.random.default_rng(3).normal(0, 1.6, (height, width, 1))
    return Image.fromarray(np.clip(arr + noise, 0, 255).astype(np.uint8), "RGB")
