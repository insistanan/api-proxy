# -*- coding: utf-8 -*-
"""fingerprint.py — 风格蒸馏第 1 步：准备参考图，实测「量化指纹」。

口径与百图斩风格档案保持一致，数字可复核：
    明度 Y   = 0.299R + 0.587G + 0.114B（0–255）；暗部 < 80，中间 80–180，亮部 ≥ 180
    饱和度 S = HSV 饱和度（0–1）；高饱和像素 = S ≥ 0.6
    暖光像素 = 色相 10–50° 且 S ≥ 0.45 且 V ≥ 0.6
    冷影像素 = 色相 190–260° 且 S ≥ 0.3 且 V < 0.6
    主色板   = 中位切分 8 色（HEX + 占比）

用法:
    python fingerprint.py <图1> [<图2> [<图3>]] [--work <目录>]
    python fingerprint.py --config config.json [--work <目录>]
    python fingerprint.py --work <目录> --crop <id>:x0,y0,x1,y1 [--crop …]     # 放大查看某几块

config.json 用于精细控制（坐标都是占原图宽 / 高的百分比）：
    {"images": [{"id": "a", "path": "a.png", "crop": [0, 0, 100, 98.3], "panels": "auto"},
                {"id": "b", "path": "b.png", "panels": [[0, 33.1], [33.1, 67.1], [67.1, 100]]}]}
    id      简短别名，用于分格编号（a-1、a-2…）；不填则取文件名
    crop    裁掉截图界面、轮播圆点等非作品区域
    panels  "auto"（自动检测横向接缝，默认）/ "none" / 手动给出每一格的 [y0, y1]

--crop 是第 2 步「逐区域放大目检」用的：按百分比给出 source 图上的一块，扩成尽量大的正方形
放大输出到 zoom-<id>-<序号>.png（长边 900 px）。不许只看缩略图下结论。

产出（默认写入第一张图旁的「风格蒸馏-<文件名>/」）：
    source-<id>.png    统一后的参考图（已裁切、拍平透明通道），之后所有坐标以它为准
    grid-<id>.jpg      带 0–100 刻度的坐标网格图，叠加分格线与编号；选放大区域时对照它
    palette.png        各图与合并后的中位切分色板
    fingerprint.json   全部实测数据
"""
import argparse
import json
import sys
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageOps

sys.path.insert(0, str(Path(__file__).resolve().parent))
from pv_fonts import font  # noqa: E402

for _s in (sys.stdout, sys.stderr):
    try:
        _s.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

MAX_PIXELS = 3_000_000      # 超过就先降采样再统计：结果差异在 0.5% 以内，速度稳定
PALETTE_K = 8


def load_source(path, crop):
    """读入并统一为 RGB（应用 EXIF 方向、透明拍平到白底），再按百分比裁掉非作品区域。"""
    try:
        with Image.open(path) as opened:
            img = ImageOps.exif_transpose(opened)
            if img.mode in ("RGBA", "LA", "PA") or (img.mode == "P" and "transparency" in img.info):
                rgba = img.convert("RGBA")
                img = Image.alpha_composite(Image.new("RGBA", rgba.size, (255, 255, 255, 255)), rgba)
            img = img.convert("RGB")
    except (OSError, ValueError) as e:
        sys.exit("无法把文件识别为图片（%s）：%s" % (type(e).__name__, path))
    if crop:
        w, h = img.size
        box = (round(crop[0] / 100 * w), round(crop[1] / 100 * h), round(crop[2] / 100 * w), round(crop[3] / 100 * h))
        if box[2] - box[0] < 16 or box[3] - box[1] < 16:
            sys.exit("crop 区域过小：%r" % (crop,))
        img = img.crop(box)
    return img


def _shrink(img):
    if img.width * img.height <= MAX_PIXELS:
        return img
    k = (MAX_PIXELS / (img.width * img.height)) ** 0.5
    return img.resize((max(1, round(img.width * k)), max(1, round(img.height * k))), Image.LANCZOS)


def detect_seams(img):
    """按相邻行的逐像素差异找横向接缝（三格竖叠这类组图的格间线）。返回 ([y...], 基线, 峰值)。"""
    h = img.height
    small = np.asarray(img.resize((240, h), Image.BILINEAR)).astype(np.float32)
    diff = np.abs(np.diff(small, axis=0)).mean(axis=(1, 2))
    base = float(np.median(diff))
    thresh = max(base * 4.5, 9.0)
    peaks = [y + 1 for y in range(2, len(diff) - 2)
             if diff[y] >= thresh and diff[y] >= diff[y - 12:y + 13].max()]
    seams, scores = [], []
    for y in peaks:                       # 太近的峰只留最强的那个
        if seams and y - seams[-1] < h * 0.06:
            if diff[y - 1] > scores[-1]:
                seams[-1], scores[-1] = y, float(diff[y - 1])
            continue
        seams.append(y)
        scores.append(float(diff[y - 1]))
    return seams, base, scores


def _channels(img):
    arr = np.asarray(img)
    hsv = np.asarray(img.convert("HSV")).astype(np.float32)
    rgb = arr.astype(np.float32)
    y = 0.299 * rgb[..., 0] + 0.587 * rgb[..., 1] + 0.114 * rgb[..., 2]
    s, v = hsv[..., 1] / 255, hsv[..., 2] / 255
    return y, s, v, hsv[..., 0] * 360 / 255


def _pct(mask):
    return round(float(mask.mean() * 100), 1)


def metrics(img):
    """一张图（或一格）的量化指纹。"""
    y, s, v, hue = _channels(_shrink(img))
    warm = (hue >= 10) & (hue <= 50) & (s >= 0.45) & (v >= 0.6)
    cool = (hue >= 190) & (hue <= 260) & (s >= 0.3) & (v < 0.6)
    return {
        "bright": _pct(y >= 180), "mid": _pct((y >= 80) & (y < 180)), "dark": _pct(y < 80),
        "y_median": int(round(float(np.median(y)))),
        "s_median": round(float(np.median(s)), 3), "s_p90": round(float(np.percentile(s, 90)), 3),
        "hsat": _pct(s >= 0.6), "warm": _pct(warm), "cool": _pct(cool),
        "warm_y": int(round(float(y[warm].mean()))) if warm.any() else None,
        "cool_y": int(round(float(y[cool].mean()))) if cool.any() else None,
    }


def _hex(rgb):
    return "#%02x%02x%02x" % tuple(int(round(c)) for c in rgb)


def palette(img, k=PALETTE_K):
    """中位切分聚类，返回按占比降序的 [{hex, rgb, share}]。"""
    small = np.asarray(img.resize((220, max(1, round(220 * img.height / img.width))), Image.LANCZOS))
    method = getattr(getattr(Image, "Quantize", Image), "MEDIANCUT")
    q = Image.fromarray(small).quantize(colors=k, method=method)
    idx = np.asarray(q).reshape(-1)
    px = small.reshape(-1, 3).astype(np.float32)
    out = []
    total = len(idx)
    for count, i in sorted(q.getcolors(), key=lambda t: -t[0]):
        sel = idx == i
        mean = px[sel].mean(axis=0)
        rgb = [int(round(c)) for c in mean]
        out.append({"hex": _hex(rgb).upper(), "rgb": rgb, "share": round(count / total * 100, 1)})
    return out


def make_grid(img, out_path, seams, pid):
    """坐标网格图：每 10% 一条带标签的线，50% 用强调色；分格接缝用琥珀色线并标上 <id>-<序号>。"""
    w, h = img.size
    face = font("sans", max(18, round(min(w, h) * 0.024)), 500)
    band = max(44, round(face.getlength("100")) + 28)
    W, H = w + 2 * band, h + 2 * band
    canvas = Image.new("RGB", (W, H), (16, 20, 19))
    canvas.paste(img, (band, band))
    canvas = canvas.convert("RGBA")
    overlay = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    d = ImageDraw.Draw(overlay)
    lw = max(2, round(min(w, h) / 450))
    for p in range(10, 100, 10):
        x, y = band + round(w * p / 100), band + round(h * p / 100)
        col = (255, 206, 96, 240) if p == 50 else (255, 255, 255, 175)
        for a, b in (((x, band), (x, band + h)), ((band, y), (band + w, y))):
            d.line([a, b], fill=(0, 0, 0, 120), width=lw + 2)
            d.line([a, b], fill=col, width=lw)
    for p in range(5, 100, 5):
        if p % 10 == 0:
            continue
        x, y = band + round(w * p / 100), band + round(h * p / 100)
        t = max(12, band // 3)
        d.line([(x, band), (x, band + t)], fill=(255, 255, 255, 190), width=lw)
        d.line([(x, band + h - t), (x, band + h)], fill=(255, 255, 255, 190), width=lw)
        d.line([(band, y), (band + t, y)], fill=(255, 255, 255, 190), width=lw)
        d.line([(band + w - t, y), (band + w, y)], fill=(255, 255, 255, 190), width=lw)
    canvas = Image.alpha_composite(canvas, overlay)
    d = ImageDraw.Draw(canvas)
    for p in range(0, 101, 10):
        x, y = band + round(w * p / 100), band + round(h * p / 100)
        label = str(p)
        col = (255, 206, 96) if p == 50 else (255, 255, 255)
        d.text((x, band // 2), label, font=face, fill=col, anchor="mm")
        d.text((x, band + h + band // 2), label, font=face, fill=col, anchor="mm")
        d.text((band - 8, y), label, font=face, fill=col, anchor="rm")
        d.text((band + w + 8, y), label, font=face, fill=col, anchor="lm")
    if seams:
        tag_face = font("sans", max(20, round(min(w, h) * 0.03)), 600)
        edges = [0] + seams + [h]
        for n, y in enumerate(seams, 1):
            yy = band + y
            d.line([(band, yy), (band + w, yy)], fill=(255, 205, 112, 255), width=lw + 2)
        for n, (y0, y1) in enumerate(zip(edges, edges[1:]), 1):
            label = "%s-%d" % (pid, n)
            tw = tag_face.getlength(label)
            ty = band + (y0 + y1) // 2
            d.rounded_rectangle((band + 10, ty - 18, band + 22 + tw, ty + 18), radius=8, fill=(255, 205, 112))
            d.text((band + 16, ty), label, font=tag_face, fill=(20, 24, 22), anchor="lm")
    canvas.convert("RGB").save(out_path, quality=92)


def make_palette_strip(rows, out_path):
    """rows: [(标题, [颜色...])]，每个颜色画出色块、HEX 与占比。"""
    cw, pad = 210, 16
    n = max(len(p) for _, p in rows)
    W = pad + n * (cw + pad)
    H = pad + len(rows) * 214
    img = Image.new("RGB", (W, H), (18, 22, 21))
    d = ImageDraw.Draw(img)
    for r, (title, colors) in enumerate(rows):
        y0 = pad + r * 214
        d.text((pad, y0), title, font=font("sans", 24, 500), fill=(201, 214, 205))
        for i, c in enumerate(colors):
            x, y = pad + i * (cw + pad), y0 + 40
            d.rectangle([x, y, x + cw, y + 96], fill=tuple(c["rgb"]), outline=(255, 255, 255))
            d.text((x, y + 104), c["hex"], font=font("mono", 22), fill=(255, 255, 255))
            d.text((x, y + 136), "%.1f%%" % c["share"], font=font("sans", 21), fill=(160, 172, 166))
    img.save(out_path)


def pooled(refs):
    """把各图的像素合在一起再算一遍，并给出自动判定的明度基调。"""
    ys, ss, vs, hues, weights = [], [], [], [], []
    for ref in refs:
        y, s, v, hue = _channels(_shrink(Image.open(ref["source"]).convert("RGB")))
        ys.append(y.reshape(-1))
        ss.append(s.reshape(-1))
        vs.append(v.reshape(-1))
        hues.append(hue.reshape(-1))
        weights.append(y.size)
    y, s, v, hue = np.concatenate(ys), np.concatenate(ss), np.concatenate(vs), np.concatenate(hues)
    warm = (hue >= 10) & (hue <= 50) & (s >= 0.45) & (v >= 0.6)
    cool = (hue >= 190) & (hue <= 260) & (s >= 0.3) & (v < 0.6)
    out = {
        "bright": _pct(y >= 180), "mid": _pct((y >= 80) & (y < 180)), "dark": _pct(y < 80),
        "y_median": int(round(float(np.median(y)))),
        "s_median": round(float(np.median(s)), 3), "s_p90": round(float(np.percentile(s, 90)), 3),
        "hsat": _pct(s >= 0.6), "warm": _pct(warm), "cool": _pct(cool),
        "warm_y": int(round(float(y[warm].mean()))) if warm.any() else None,
        "cool_y": int(round(float(y[cool].mean()))) if cool.any() else None,
    }
    out["auto_key"] = "high" if out["bright"] >= 65 else ("low" if out["dark"] >= 45 else "mid")
    return out


def zoom_out(work, spec, n):
    """把 source 图上的一块（百分比）扩成尽量大的正方形，放大输出，供逐区域目检。"""
    try:
        rid, raw = spec.split(":", 1)
        box = [float(v) for v in raw.split(",")]
        assert len(box) == 4 and 0 <= box[0] < box[2] <= 100 and 0 <= box[1] < box[3] <= 100
    except (ValueError, AssertionError):
        sys.exit("--crop 格式应为 id:x0,y0,x1,y1（百分比），收到 %r" % spec)
    src = work / ("source-%s.png" % rid)
    if not src.is_file():
        sys.exit("工作目录里没有 %s（id 写错了？）" % src.name)
    with Image.open(src) as opened:
        img = opened.convert("RGB")
    x0, y0, x1, y1 = (v / 100 for v in box)
    s = min(max((x1 - x0) * img.width, (y1 - y0) * img.height, 8), img.width, img.height)
    cx, cy = (x0 + x1) / 2 * img.width, (y0 + y1) / 2 * img.height
    fx = int(min(max(cx - s / 2, 0), img.width - s))
    fy = int(min(max(cy - s / 2, 0), img.height - s))
    crop = img.crop((fx, fy, min(img.width, fx + round(s)), min(img.height, fy + round(s))))
    k = 900 / max(crop.size)
    out = work / ("zoom-%s-%d.png" % (rid, n))
    crop.resize((max(1, round(crop.width * k)), max(1, round(crop.height * k))), Image.LANCZOS).save(out)
    print(json.dumps({"zoom": str(out), "id": rid, "box": box, "source_px": round(s), "magnification": round(k, 2)},
                     ensure_ascii=False))


def main():
    ap = argparse.ArgumentParser(description="风格蒸馏第 1 步：准备参考图并实测量化指纹")
    ap.add_argument("images", nargs="*", help="1–3 张参考图")
    ap.add_argument("--config", help="精细配置 JSON（crop / panels）")
    ap.add_argument("--work", help="工作目录（默认：第一张图旁的「风格蒸馏-<文件名>/」）")
    ap.add_argument("--crop", action="append", default=[], metavar="ID:X0,Y0,X1,Y1",
                    help="放大查看某张 source 图的一块（百分比），可重复；配合 --work 使用")
    args = ap.parse_args()

    specs = []
    if args.config:
        cfg = Path(args.config).resolve()
        for it in json.loads(cfg.read_text(encoding="utf-8-sig")).get("images", []):
            rel = Path(it["path"])
            specs.append({"path": str(rel if rel.is_absolute() else cfg.parent / rel), "id": it.get("id"),
                          "crop": it.get("crop"), "panels": it.get("panels", "auto")})
    for p in args.images:
        specs.append({"path": p, "id": None, "crop": None, "panels": "auto"})
    if args.crop and not specs:
        if not args.work:
            sys.exit("--crop 需要配合 --work 指定工作目录")
        work = Path(args.work).resolve()
        for n, spec in enumerate(args.crop, 1):
            zoom_out(work, spec, n)
        return
    if not 1 <= len(specs) <= 3:
        sys.exit("需要 1–3 张参考图")
    base = Path(specs[0]["path"]).resolve()
    if not base.is_file():
        sys.exit("找不到图片：%s" % base)
    work = Path(args.work).resolve() if args.work else base.parent / ("风格蒸馏-" + base.stem)
    work.mkdir(parents=True, exist_ok=True)

    stems = [Path(s["path"]).stem for s in specs]
    refs = []
    for i, spec in enumerate(specs):
        src = Path(spec["path"]).resolve()
        if not src.is_file():
            sys.exit("找不到图片：%s" % src)
        rid = spec["id"] or (stems[i] if stems.count(stems[i]) == 1 else "ref%d" % (i + 1))
        if any(r["id"] == rid for r in refs):
            sys.exit("第 %d 张图的 id「%s」与前面的图重复" % (i + 1, rid))
        img = load_source(src, spec["crop"])
        source_path, grid_path = work / ("source-%s.png" % rid), work / ("grid-%s.jpg" % rid)
        img.save(source_path)
        ref = {"id": rid, "source": str(source_path), "grid": str(grid_path), "original": str(src),
               "width": img.width, "height": img.height, "crop": spec["crop"]}
        seams, base_score, scores = [], None, []
        if spec["panels"] == "auto":
            seams, base_score, scores = detect_seams(img)
        elif spec["panels"] == "none":
            pass
        else:
            seams = [round(float(p[0]) / 100 * img.height) for p in spec["panels"][1:]]
        ref["image"] = dict(metrics(img), palette=palette(img))
        ref["seams_px"] = seams
        ref["seam_scores"] = {"baseline": round(base_score, 2) if base_score is not None else None,
                              "peaks": [round(s, 1) for s in scores]}
        ref["panels"] = []
        if seams:
            edges = [0] + seams + [img.height]
            for n, (y0, y1) in enumerate(zip(edges, edges[1:]), 1):
                panel = img.crop((0, y0, img.width, y1))
                ref["panels"].append(dict(metrics(panel), palette=palette(panel), label="%s-%d" % (rid, n),
                                          box_px=[0, y0, img.width, y1],
                                          box_pct=[round(y0 / img.height * 100, 2), round(y1 / img.height * 100, 2)]))
        make_grid(img, grid_path, seams, rid)
        refs.append(ref)

    rows = [(r["id"], r["image"]["palette"]) for r in refs]
    result = {"work_dir": str(work), "refs": refs}
    if len(refs) > 1:
        result["pooled"] = pooled(refs)
        stack = Image.new("RGB", (220, sum(round(220 * r["height"] / r["width"]) for r in refs)))
        y = 0
        for r in refs:
            part = Image.open(r["source"]).convert("RGB").resize((220, round(220 * r["height"] / r["width"])), Image.LANCZOS)
            stack.paste(part, (0, y))
            y += part.height
        result["pooled"]["palette"] = palette(stack)
        rows.append(("合并 POOLED", result["pooled"]["palette"]))
    else:
        result["pooled"] = dict(refs[0]["image"], auto_key=None)
        result["pooled"]["auto_key"] = ("high" if result["pooled"]["bright"] >= 65
                                        else ("low" if result["pooled"]["dark"] >= 45 else "mid"))
    make_palette_strip(rows, work / "palette.png")
    (work / "fingerprint.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(result, ensure_ascii=False))


if __name__ == "__main__":
    main()
