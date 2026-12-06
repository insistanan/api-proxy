#!/usr/bin/env python3
"""Pack supplied PNGs. Run from any directory; no image service or secret is needed."""
import argparse
import json
import math
from pathlib import Path

try:
    from PIL import Image, features
except ImportError as exc:
    raise SystemExit('素材制作需要 Pillow；请在制作环境安装 Pillow 后重试。项目运行不需要它。') from exc
if not features.check('webp'):
    raise SystemExit('当前 Pillow 不支持 WebP，请使用带 WebP 支持的 Pillow。')

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / 'frontend/src/features/usage-journal/forest/assets'
PAGE = 2048
PAD = 3


def unmatte(image):
    """Remove magenta and unmix its fringe; preserve fine branches and transparent inputs."""
    image = image.convert('RGBA')
    pixels = []
    for r, g, b, alpha in image.getdata():
        spill = max(0, min(r, b) - g)
        # Pure magenta is the source matte. Muted pink flowers retain opacity.
        matte = min(1.0, max(0.0, (spill - 32) / 175))
        opacity = 1.0 - matte
        if opacity < 0.025 or alpha == 0:
            pixels.append((0, 0, 0, 0))
        elif matte:
            pixels.append((round(max(0, min(255, (r - 255 * matte) / opacity))),
                           round(max(0, min(255, g / opacity))),
                           round(max(0, min(255, (b - 255 * matte) / opacity))),
                           round(alpha * opacity)))
        else:
            pixels.append((r, g, b, alpha))
    image.putdata(pixels)
    return image


def sprite_size(key):
    if key.startswith('tree:'):
        return (240, 300)
    if key.startswith('landmark:'):
        return (220, 260)
    if key == 'ground:texture':
        return (256, 256)
    if key.startswith('accessory:'):
        return (160, 85)
    return (120, 105)


def anchors(key, image):
    w, h = image.size
    base = [round(w * .5, 2), h - 1]
    if key.startswith('tree:'):
        # Authored anatomical targets, snapped onto actual opaque wood. Bending
        # species need a different trunk target from their canopy center.
        target = (.55, .79) if key.startswith('tree:usage:5:') else (.5, .82)
        if key == 'tree:rest:1:0':
            target = (.52, .79)
        if key == 'tree:rest:3:0':
            target = (.45, .83)
        def attached(nx, ny):
            tx, ty = round(w * nx), round(h * ny)
            candidates = []
            for y in range(max(0, ty - round(h * .04)), min(h, ty + round(h * .04) + 1)):
                for x in range(max(0, tx - round(w * .25)), min(w, tx + round(w * .25) + 1)):
                    r, g, b, a = image.getpixel((x, y))
                    if a >= 220 and r >= g * .9 and b <= g * 1.2:
                        candidates.append(((x - tx) ** 2 + (y - ty) ** 2 * 4, x, y))
            if not candidates:
                raise ValueError(f'{key} 挂点附近没有可见枝干，请检查原图或修正解剖目标')
            _, x, y = min(candidates)
            return [x, y]
        root = attached(.5, .96)
        return {'base': [root[0], h - 1], 'crown': [w * .5, h * .32, w * .43],
                'fork': attached(.5, .6), 'trunk': [*attached(*target), max(5, w * .06)],
                'root': root}
    return {'base': base, 'crown': [w * .5, h * .4, w * .4],
            'fork': [w * .5, h * .5], 'trunk': [w * .5, h * .65, w * .2],
            'root': [w * .5, h * .95]}


def load_sprites(manifest, source):
    result = []
    for task in manifest['sources']:
        path = source / (task['id'] + '.png')
        if not path.is_file():
            raise ValueError(f'缺少原始素材 {path}；可用任意生图工具按 manifest 生产 PNG。')
        with Image.open(path) as original:
            original = original.convert('RGBA')
            for index, key in enumerate(task['sprites']):
                col, row = index % task['columns'], index // task['columns']
                cell = original.crop((round(col * original.width / task['columns']),
                                      round(row * original.height / task['rows']),
                                      round((col + 1) * original.width / task['columns']),
                                      round((row + 1) * original.height / task['rows'])))
                if key == 'ground:texture':
                    # Locate the actual tile first: generated sheets can leave unequal gutters.
                    cell = unmatte(cell)
                    box = cell.getchannel('A').point(lambda value: 255 if value >= 128 else 0).getbbox()
                    if not box:
                        raise ValueError('林地纹理抠图后为空')
                    cell = cell.crop(box)
                    dx, dy = round(cell.width * .08), round(cell.height * .08)
                    cell = cell.crop((dx, dy, cell.width - dx, cell.height - dy))
                    if cell.getchannel('A').getextrema()[0] < 250:
                        raise ValueError('林地纹理内部仍有底色或透明孔洞，请检查原图')
                    cell = cell.resize((256, 256), Image.Resampling.LANCZOS)
                    # Mirror quadrants so both tile boundaries match exactly.
                    tile = cell.resize((128, 128), Image.Resampling.LANCZOS)
                    cell = Image.new('RGBA', (256, 256))
                    cell.paste(tile, (0, 0))
                    cell.paste(tile.transpose(Image.Transpose.FLIP_LEFT_RIGHT), (128, 0))
                    cell.paste(tile.transpose(Image.Transpose.FLIP_TOP_BOTTOM), (0, 128))
                    cell.paste(tile.transpose(Image.Transpose.ROTATE_180), (128, 128))
                else:
                    cell = unmatte(cell)
                    box = cell.getchannel('A').point(lambda value: 255 if value >= 64 else 0).getbbox()
                    if not box:
                        raise ValueError(f'{key} 抠图后为空')
                    cell = cell.crop(box)
                    cell.thumbnail(sprite_size(key), Image.Resampling.LANCZOS)
                result.append((key, cell))
    return result


def pack(sprites, output):
    pages = [Image.new('RGBA', (PAGE, PAGE))]
    entries = {}
    x = y = PAD
    row_height = 0
    for key, image in sorted(sprites, key=lambda entry: -entry[1].height):
        if x + image.width + PAD > PAGE:
            x = PAD
            y += row_height + PAD * 2
            row_height = 0
        if y + image.height + PAD > PAGE:
            if len(pages) == 2:
                raise ValueError('图集超过两页；请先核对精灵大小，禁止静默超预算')
            pages.append(Image.new('RGBA', (PAGE, PAGE)))
            x = y = PAD
        pages[-1].paste(image, (x, y))
        layer = 'back' if key.endswith(':back') else 'front'
        entries[key] = {'page': len(pages) - 1, 'rect': [x, y, image.width, image.height],
                        'anchors': anchors(key, image), 'layer': layer,
                        'variant': int(key.rsplit(':', 1)[1]) if key.startswith(('tree:', 'stump:')) else 0}
        x += image.width + PAD * 2
        row_height = max(row_height, image.height)
    output.mkdir(parents=True, exist_ok=True)
    paths = []
    for i, page in enumerate(pages):
        path = output / f'forest-{i}.webp'
        page.save(path, 'WEBP', quality=86, method=6)
        paths.append(path)
    size = sum(path.stat().st_size for path in paths)
    memory = len(pages) * sum(math.ceil(PAGE / divisor) ** 2 * 4 for divisor in (1, 3, 6))
    if size > 2 * 1024 * 1024 or memory > 40 * 1024 * 1024:
        raise ValueError(f'素材超预算：{size} bytes，含 LOD 解码 {memory} bytes')
    atlas = {'version': 2, 'pages': [{'file': p.name, 'width': PAGE, 'height': PAGE} for p in paths],
             'sprites': entries, 'bytes': size, 'decodedBytesWithLOD': math.ceil(memory)}
    (output / 'atlas.json').write_text(json.dumps(atlas, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    # Contact sheet is a local review artifact, outside shipped assets.
    thumb = Image.new('RGB', (8 * 180, math.ceil(len(sprites) / 8) * 220), '#e5e7db')
    from PIL import ImageDraw
    draw = ImageDraw.Draw(thumb)
    for i, (key, image) in enumerate(sprites):
        item = image.copy()
        item.thumbnail((168, 188))
        tx, ty = (i % 8) * 180, (i // 8) * 220
        thumb.paste(item, (tx + (180 - item.width) // 2, ty + 190 - item.height), item)
        draw.text((tx + 5, ty + 195), key, fill='#253b2c')
    review = ROOT / 'forest-assets/source/contact-sheet.png'
    review.parent.mkdir(parents=True, exist_ok=True)
    thumb.save(review)
    print(json.dumps({'sprites': len(entries), 'pages': len(pages), 'bytes': size,
                      'decodedBytesWithLOD': math.ceil(memory), 'review': str(review)}, ensure_ascii=False))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, default=ROOT / 'forest-assets/source')
    parser.add_argument('--out', type=Path, default=OUT)
    args = parser.parse_args()
    data = json.loads((ROOT / 'forest-assets/manifest.json').read_text(encoding='utf-8'))
    pack(load_sprites(data, args.source), args.out)
