"""坐标网格与色卡预览的共用绘制。"""
from PIL import Image, ImageDraw

from board_fonts import font


def make_grid(img, out_path, seams=(), pid=""):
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
        edges = [0, *seams, h]
        for y in seams:
            yy = band + y
            d.line([(band, yy), (band + w, yy)], fill=(255, 205, 112, 255), width=lw + 2)
        for n, (y0, y1) in enumerate(zip(edges, edges[1:]), 1):
            label = "%s-%d" % (pid, n)
            tw = tag_face.getlength(label)
            ty = band + (y0 + y1) // 2
            d.rounded_rectangle((band + 10, ty - 18, band + 22 + tw, ty + 18), radius=8, fill=(255, 205, 112))
            d.text((band + 16, ty), label, font=tag_face, fill=(20, 24, 22), anchor="lm")
    canvas.convert("RGB").save(out_path, quality=92)


def make_palette_strip(rows, out_path, *, swatch=(210, 96), row_height=214,
                       hex_label=(8, 22), share_label=(40, 21)):
    """rows: [(标题, [颜色...])]，每个颜色画出色块、HEX 与占比。"""
    cw, ch = swatch
    pad = 16
    n = max(len(p) for _, p in rows)
    W = pad + n * (cw + pad)
    H = pad + len(rows) * row_height
    img = Image.new("RGB", (W, H), (18, 22, 21))
    d = ImageDraw.Draw(img)
    for r, (title, colors) in enumerate(rows):
        y0 = pad + r * row_height
        d.text((pad, y0), title, font=font("sans", 24, 500), fill=(201, 214, 205))
        for i, c in enumerate(colors):
            x, y = pad + i * (cw + pad), y0 + 40
            d.rectangle([x, y, x + cw, y + ch], fill=tuple(c["rgb"]), outline=(255, 255, 255))
            d.text((x, y + ch + hex_label[0]), c["hex"], font=font("mono", hex_label[1]), fill=(255, 255, 255))
            d.text((x, y + ch + share_label[0]), "%.1f%%" % c["share"], font=font("sans", share_label[1]), fill=(160, 172, 166))
    img.save(out_path)


def save_board(canvas, out_path, work, width, preview_size, crop, *, zoom=1):
    if width != canvas.width:
        canvas = canvas.resize((width, round(width * canvas.height / canvas.width)), Image.LANCZOS)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    canvas.save(out_path, compress_level=5)
    preview = work / "preview.jpg"
    canvas.resize(preview_size, Image.LANCZOS).save(preview, quality=90)
    zoom_out = None
    if crop:
        x, y, w, h = (int(round(float(v) * canvas.width / preview_size[0])) for v in crop.split(","))
        tile = canvas.crop((x, y, x + w, y + h))
        if zoom != 1:
            tile = tile.resize((w * zoom, h * zoom), Image.LANCZOS)
        zoom_out = work / "zoom.png"
        tile.save(zoom_out)
    return canvas, preview, zoom_out
