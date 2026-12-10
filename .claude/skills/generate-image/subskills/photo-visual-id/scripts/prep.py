# -*- coding: utf-8 -*-
"""prep.py — 视觉分析前置准备。

用法:
    python prep.py <图片路径> [--work <工作目录>]

产出（写入工作目录，默认为图片同目录下的「视觉分析-<文件名>/」）:
    grid.jpg      带 0–100 百分比坐标网格的参考图。所有标注点、裁切框、采样点的坐标都对照它来定。
    palette.png   配色候选色带（主色聚类 + 高饱和强调色聚类），色块下标注 HEX 与占比。
    source.png    统一后的原图副本（已应用 EXIF 方向、拍平透明通道），渲染分析板时使用。
    prep.json     元信息、EXIF（如有）、配色候选、光影统计数据。

同时在 stdout 打印 prep.json 的内容。坐标约定：x、y 均为占原图宽 / 高的百分比（0–100，可带小数），
原点在左上角。
"""
import argparse
import json
import sys
from pathlib import Path

import numpy as np
from PIL import Image, ImageOps

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from board_previews import make_grid, make_palette_strip as draw_palette_strip  # noqa: E402

for _s in (sys.stdout, sys.stderr):
    try:
        _s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

try:
    import cv2
except Exception:  # OpenCV 缺失时退回 Pillow 量化
    cv2 = None

CELL_NAMES = [["左上", "中上", "右上"], ["左中", "中心", "右中"], ["左下", "中下", "右下"]]


def load_source(path):
    """读入原图并统一为 RGB：应用 EXIF 方向，透明通道拍平到白底。返回 (PIL 图, exif 字典或 None)。"""
    try:
        with Image.open(path) as opened:
            exif = opened.getexif()
            info = {}
            for tag, key in ((272, "camera"), (42036, "lens")):
                val = exif.get(tag)
                if val:
                    info[key] = str(val).strip()
            try:
                sub = exif.get_ifd(0x8769) or {}
                if sub.get(37386):
                    info["aperture"] = "f/%.1f" % float(sub[37386])
                if sub.get(33434):
                    info["shutter"] = str(sub[33434]).strip()
                if sub.get(37385):
                    info["iso"] = str(sub[37385]).strip()
            except Exception:
                pass
            img = ImageOps.exif_transpose(opened)
    except (OSError, ValueError) as e:
        sys.exit("无法把文件识别为图片（%s）：%s" % (type(e).__name__, path))
    if img.mode in ("RGBA", "LA", "PA") or (img.mode == "P" and "transparency" in img.info):
        rgba = img.convert("RGBA")
        img = Image.alpha_composite(Image.new("RGBA", rgba.size, (255, 255, 255, 255)), rgba)
    return img.convert("RGB"), (info or None)


def _hex(rgb):
    return "#%02X%02X%02X" % tuple(int(round(v)) for v in rgb)


def _clusters(small, k, mask=None):
    """k-means 聚类（Lab 空间），返回按占比降序的 [{hex, rgb, share}]。"""
    pixels = small.reshape(-1, 3).astype(np.float32)
    if cv2 is not None:
        # 只用 uint8 Lab：部分 OpenCV 5.x 构建的 float32 Lab 转换会输出常数
        feats = cv2.cvtColor(small, cv2.COLOR_RGB2LAB).reshape(-1, 3).astype(np.float32)
    else:
        feats = pixels
    if mask is not None:
        # 必须是布尔掩码：0/1 整数组会被当成行下标重复取样
        keep = np.asarray(mask, dtype=bool).reshape(-1)
        feats, pixels = feats[keep], pixels[keep]
    total = len(pixels)
    k = max(1, min(k, total // 25))
    if cv2 is not None:
        crit = (cv2.TERM_CRITERIA_EPS + cv2.TERM_CRITERIA_MAX_ITER, 40, 0.5)
        _, labels, _ = cv2.kmeans(feats, k, None, crit, 3, cv2.KMEANS_PP_CENTERS)
    else:
        q = Image.fromarray(small.astype(np.uint8)).quantize(colors=k, method=Image.MEDIANCUT)
        labels = np.asarray(q, dtype=np.int32).reshape(-1, 1)
    out = []
    for i in range(k):
        sel = labels.ravel() == i
        if not sel.any():
            continue
        mean = pixels[sel].mean(axis=0)
        out.append({"hex": _hex(mean), "rgb": [int(round(v)) for v in mean],
                    "share": round(len(pixels[sel]) / total * 100, 1)})
    out.sort(key=lambda c: -c["share"])
    return out


def palette_candidates(img, dominant_k=12, accent_k=8):
    small = np.asarray(img.resize((150, max(1, round(150 * img.height / img.width))), Image.LANCZOS))
    small = np.ascontiguousarray(small, dtype=np.uint8)
    dominant = _clusters(small, dominant_k)
    accents = []
    near_mono = False
    if cv2 is not None:
        lab = cv2.cvtColor(small, cv2.COLOR_RGB2LAB).astype(np.float32)
        # uint8 Lab 中 a/b 只是 +128 平移（不缩放），色度阈值沿用标准 Lab 量级
        chroma = np.sqrt((lab[..., 1] - 128) ** 2 + (lab[..., 2] - 128) ** 2)
        mask = (chroma > 24) & (lab[..., 0] > 20) & (lab[..., 0] < 247)
        near_mono = mask.mean() < 0.01
        if not near_mono:
            accents = _clusters(small, accent_k, mask)
    return {"dominant": dominant, "accents": accents, "near_monochrome": bool(near_mono)}


def light_stats(img):
    """3×3 分区亮度 / 暖冷分布与全局动态范围，为光影判断提供可核对的数字依据。"""
    w, h = img.size
    small = np.asarray(img.resize((270, max(1, round(270 * h / w))), Image.LANCZOS)).astype(np.float32)
    luma = small[..., 0] * 0.299 + small[..., 1] * 0.587 + small[..., 2] * 0.114
    warm = small[..., 0] - small[..., 2]
    luma_g, warm_g = _grid_mean(luma), _grid_mean(warm)
    sat = (small.max(axis=2) - small.min(axis=2)) / np.maximum(small.max(axis=2), 1) * 100
    p1, p50, p99 = np.percentile(luma, [1, 50, 99])
    return {
        "luma_3x3": luma_g, "warm_3x3": warm_g,
        "brightest_cell": _argmax(luma_g),
        "darkest_cell": _argmin(luma_g), "warmest_cell": _argmax(warm_g), "coolest_cell": _argmin(warm_g),
        "luma_p1": int(round(p1)), "luma_p50": int(round(p50)), "luma_p99": int(round(p99)),
        "contrast_std": round(float(luma.std()), 1), "saturation_mean": round(float(sat.mean()), 1),
    }


def _grid_mean(a):
    """把一张图切成 3×3，返回每格均值（整数）。"""
    H, W = a.shape
    return [[int(round(a[r * H // 3:(r + 1) * H // 3, c * W // 3:(c + 1) * W // 3].mean()))
             for c in range(3)] for r in range(3)]


def _argmax(g):
    r, c = max(((g[r][c], r, c) for r in range(3) for c in range(3)))[1:]
    return CELL_NAMES[r][c]


def _argmin(g):
    r, c = min(((g[r][c], r, c) for r in range(3) for c in range(3)))[1:]
    return CELL_NAMES[r][c]


def make_palette_strip(palette, out_path):
    groups = [("主色聚类（按占比）", palette["dominant"])]
    if palette["accents"]:
        groups.append(("高饱和强调色聚类", palette["accents"]))
    draw_palette_strip(groups, out_path, swatch=(190, 110), row_height=206,
                       hex_label=(10, 24), share_label=(44, 22))


def main():
    ap = argparse.ArgumentParser(description="视觉分析前置准备：坐标网格图 + 配色候选 + 光影统计")
    ap.add_argument("image", help="待分析的图片路径")
    ap.add_argument("--work", help="工作目录（默认：图片同目录下的「视觉分析-<文件名>/」）")
    args = ap.parse_args()

    src = Path(args.image).resolve()
    if not src.is_file():
        sys.exit("找不到图片：%s" % src)
    work = Path(args.work).resolve() if args.work else src.parent / ("视觉分析-" + src.stem)
    work.mkdir(parents=True, exist_ok=True)

    img, exif = load_source(src)
    w, h = img.size
    source_path = work / "source.png"
    img.save(source_path)
    make_grid(img, work / "grid.jpg")
    palette = palette_candidates(img)
    make_palette_strip(palette, work / "palette.png")
    info = {
        "image": str(source_path),
        "original": str(src),
        "width": w, "height": h,
        "aspect": round(w / h, 4),
        "layout": "P" if w / h < 1.0 else "L",
        "exif": exif,
        "palette": palette,
        "light": light_stats(img),
        "work_dir": str(work),
    }
    (work / "prep.json").write_text(json.dumps(info, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(info, ensure_ascii=False))


if __name__ == "__main__":
    main()
