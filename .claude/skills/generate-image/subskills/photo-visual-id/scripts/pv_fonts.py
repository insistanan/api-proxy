# -*- coding: utf-8 -*-
"""字体解析与缓存。

角色:
    sans  — 正文 / 标签 / 模块标题（Noto Sans SC 可变字体 → 微软雅黑 → 苹方 → Noto CJK）
    serif — 分析板主标题（Noto Serif SC → 宋体类）
    mono  — 色值、编号、英文眉标（Cascadia Mono / Consolas → Menlo → DejaVu Sans Mono）
    latin — 纯拉丁小字（Segoe UI → Helvetica → DejaVu Sans）

字重用数值表示（300 / 400 / 500 / 600 / 700）。可变字体直接设 wght 轴；
静态字体取字重最接近的文件。字体对象按 (角色, 字重, 字号) 缓存。
"""
import os
import sys
from functools import lru_cache

from PIL import ImageFont


def _w(name):
    return os.path.join(os.environ.get("WINDIR", r"C:\Windows"), "Fonts", name)


def _m(name):
    return "/System/Library/Fonts/" + name


def _l(name):
    return [
        os.path.join(d, name)
        for d in ("/usr/share/fonts", "/usr/local/share/fonts", os.path.expanduser("~/.fonts"))
    ]


# (路径, 是否可变字体, ttc 索引, 静态字重)
_CANDIDATES = {
    "sans": [
        (_w("NotoSansSC-VF.ttf"), True, 0, None),
        (_w("msyhl.ttc"), False, 0, 300),
        (_w("msyh.ttc"), False, 0, 400),
        (_w("msyhbd.ttc"), False, 0, 700),
        (_m("PingFang.ttc"), False, 0, None),
        (_m("Hiragino Sans GB.ttc"), False, 0, None),
        *[(p, False, 2, w) for p in _l("opentype/noto/NotoSansCJK-Regular.ttc") for w in (300, 400, 500)],
        *[(p, False, 2, w) for p in _l("opentype/noto/NotoSansCJK-Bold.ttc") for w in (600, 700)],
        *[(p, False, 0, None) for p in _l("truetype/wqy/wqy-microhei.ttc")],
    ],
    "serif": [
        (_w("NotoSerifSC-VF.ttf"), True, 0, None),
        (_w("simsun.ttc"), False, 0, None),
        (_m("Songti.ttc"), False, 0, None),
        (_m("STSong.ttf"), False, 0, None),
        *[(p, False, 2, None) for p in _l("opentype/noto/NotoSerifCJK-Regular.ttc")],
    ],
    "mono": [
        (_w("CascadiaMono.ttf"), True, 0, None),
        (_w("consola.ttf"), False, 0, None),
        (_m("Menlo.ttc"), False, 0, None),
        *[(p, False, 0, None) for p in _l("truetype/dejavu/DejaVuSansMono.ttf")],
    ],
    "latin": [
        (_w("segoeui.ttf"), False, 0, 400),
        (_w("seguisb.ttf"), False, 0, 600),
        (_w("segoeuib.ttf"), False, 0, 700),
        (_m("Helvetica.ttc"), False, 0, None),
        *[(p, False, 0, None) for p in _l("truetype/dejavu/DejaVuSans.ttf")],
    ],
}


@lru_cache(maxsize=None)
def _resolve(role, weight):
    """返回 (路径, 是否可变, 索引)；找不到任何候选时返回 None。"""
    cands = _CANDIDATES.get(role) or _CANDIDATES["sans"]
    for path, is_vf, index, w in cands:
        if is_vf and os.path.isfile(path):
            return path, True, index
    static = [(abs((w or 400) - weight), path, index) for path, is_vf, index, w in cands
              if not is_vf and os.path.isfile(path)]
    if static:
        _, path, index = min(static)
        return path, False, index
    return None


@lru_cache(maxsize=None)
def font(role, size, weight=400):
    """取字体对象。size 为像素字号；weight 为数值字重。"""
    resolved = _resolve(role, weight)
    size = max(1, int(round(size)))
    if resolved is None:
        try:
            return ImageFont.load_default(size=size)
        except TypeError:  # Pillow < 10.1
            return ImageFont.load_default()
    path, is_vf, index = resolved
    face = ImageFont.truetype(path, size, index=index)
    if is_vf:
        try:
            face.set_variation_by_axes([weight])
        except Exception:
            pass
    return face


def text_width(text, face):
    """整串宽度；raqm 不可用时 getlength 对 CJK + 拉丁混排同样可靠。"""
    return face.getlength(text)


def has_cjk(text):
    return any("\u2e80" <= ch <= "\u9fff" or "\u3000" <= ch <= "\u303f" or "\uff00" <= ch <= "\uffef"
               for ch in text)
