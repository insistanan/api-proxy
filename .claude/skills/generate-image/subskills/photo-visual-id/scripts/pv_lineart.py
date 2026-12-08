# -*- coding: utf-8 -*-
"""构图线稿：从原图自动提取一张忠于原图的线稿，铺在浅色纸面上。

线稿由三层叠成：
  1. 调子层（wash）  —— 高度模糊并拉伸对比度的亮度，映射成很淡的灰调，交代大的明暗分布。
                        柔光、雾气、天空渐变这类「没有硬边」的照片靠这一层撑起结构。
  2. 色阶边界（tone） —— 调子层量化后相邻色阶的分界，用中灰细线勾出明暗色块的外轮廓。
  3. 墨线（ink）      —— 在 2 倍分辨率上做「中值 + 双边滤波」抹平细碎纹理，再用形态学梯度
                        响应明暗交界，阈值化、去斑点后降采样，得到抗锯齿的细墨线。

detail 取 "low"（只留主要轮廓）/ "medium"（默认）/ "high"（保留更多纹理细节）。
"""
import numpy as np
from PIL import Image, ImageFilter

try:
    import cv2
except Exception:  # 没有 OpenCV 时退回 Pillow 滤镜，线条略粗
    cv2 = None

PAPER = (237, 234, 227)
INK = (50, 54, 56)
TONE = (150, 150, 146)

PARAMS = {
    # thresh 是 1× 分辨率下的梯度阈值；上采样后边缘变缓，实际使用时会按 ss 缩小
    "low": dict(median=7, sigma_color=80, sigma_space=6, thresh=16, min_area=50),
    "medium": dict(median=5, sigma_color=48, sigma_space=4, thresh=12, min_area=24),
    "high": dict(median=3, sigma_color=30, sigma_space=3, thresh=9, min_area=10),
}


def _ink_cv(gray, detail, ss):
    p = PARAMS[detail]
    med = max(3, int(p["median"] * ss) | 1)
    sm = cv2.medianBlur(gray, med)
    sm = cv2.bilateralFilter(sm, 0, p["sigma_color"], p["sigma_space"] * ss)
    kernel = cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (3, 3))
    grad = cv2.morphologyEx(sm, cv2.MORPH_GRADIENT, kernel)
    ink = (grad >= p["thresh"] * 1.15 / ss).astype(np.uint8)
    n, labels, stats, _ = cv2.connectedComponentsWithStats(ink, connectivity=8)
    tiny = stats[:, cv2.CC_STAT_AREA] < p["min_area"] * ss * ss
    tiny[0] = False
    ink[tiny[labels]] = 0
    # 加粗一个像素：线稿面板通常只有五六百像素宽，太细的线在整板缩放浏览时会发虚
    ink = cv2.dilate(ink, cv2.getStructuringElement(cv2.MORPH_CROSS, (3, 3)))
    return ink.astype(np.float32)


def _ink_pil(gray, detail, ss):
    im = Image.fromarray(gray).filter(ImageFilter.MedianFilter(int(PARAMS[detail]["median"] * ss) | 1))
    im = im.filter(ImageFilter.SMOOTH).filter(ImageFilter.CONTOUR)
    return (np.abs(np.asarray(im).astype(np.int16) - 128) >= 10).astype(np.float32)


def _blur(arr, sigma):
    if cv2 is not None:
        return cv2.GaussianBlur(arr, (0, 0), sigma)
    return np.asarray(Image.fromarray(arr.astype(np.uint8)).filter(ImageFilter.GaussianBlur(sigma))).astype(np.float32)


def _resize(arr, size):
    if cv2 is not None:
        return cv2.resize(arr, size, interpolation=cv2.INTER_AREA)
    return np.asarray(Image.fromarray(arr.astype(np.uint8)).resize(size, Image.BOX)).astype(np.float32)


def draw(img, size, detail="medium", seed=7, ss=2):
    """返回 size 大小的 RGB 线稿图（纸面 + 调子 + 色阶边界 + 墨线）。img 为 PIL 图。"""
    w, h = (max(1, int(v)) for v in size)
    src = np.asarray(img.convert("RGB").resize((w * ss, h * ss), Image.LANCZOS))
    gray_u8 = np.clip(src[..., 0] * 0.299 + src[..., 1] * 0.587 + src[..., 2] * 0.114 + 0.5, 0, 255).astype(np.uint8)

    # 墨线：高分辨率提取，面积平均降采样，再做一次 gamma 让细线降采样后不至于发虚
    ink = _ink_cv(gray_u8, detail, ss) if cv2 is not None else _ink_pil(gray_u8, detail, ss)
    ink_a = np.clip(_resize(ink, (w, h)), 0, 1) ** 0.7

    # 调子层：大尺度模糊 + 按 1% / 99% 分位拉伸，避免整体偏暗或偏亮的照片糊成一片
    small = _resize(gray_u8, (w, h))
    blur = _blur(small, max(8.0, max(w, h) * 0.03))
    lo, hi = np.percentile(blur, [1, 99])
    v = np.clip((blur - lo) / max(hi - lo, 1.0), 0, 1)
    tone = 1 - 0.16 * (1 - v) ** 1.15

    # 色阶边界：相邻像素落在不同色阶即为界。墨线丰富的图只留很淡的一层，
    # 柔光 / 雾气 / 天空这类硬边稀少的图则加重，由它撑起大的明暗结构。
    levels = np.digitize(v, [0.30, 0.50, 0.70]).astype(np.int32)
    edge = np.zeros((h, w), np.float32)
    edge[:, 1:][levels[:, 1:] != levels[:, :-1]] = 1
    edge[1:, :][levels[1:, :] != levels[:-1, :]] = 1
    strength = 0.22 if ink_a.mean() > 0.04 else 0.60
    edge_a = np.clip(_blur(edge, 0.8) * strength, 0, 1)

    out = np.empty((h, w, 3), np.float32)
    out[:] = PAPER
    out *= tone[..., None]
    out = out * (1 - edge_a[..., None]) + np.array(TONE, np.float32) * edge_a[..., None]
    out = out * (1 - ink_a[..., None]) + np.array(INK, np.float32) * ink_a[..., None]
    out += np.random.default_rng(seed).normal(0, 2.0, (h, w, 1))  # 细颗粒纸面质感
    return Image.fromarray(np.clip(out + 0.5, 0, 255).astype(np.uint8))
