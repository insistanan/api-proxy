#!/usr/bin/env python3
"""Validate shipped artwork, without source PNGs, credentials, or network calls."""
import json
from pathlib import Path
from PIL import Image

ROOT = Path(__file__).resolve().parents[2]
ASSETS = ROOT / 'frontend/src/features/usage-journal/forest/assets'


def verify():
    manifest = json.loads((ROOT / 'forest-assets/manifest.json').read_text(encoding='utf-8'))
    atlas = json.loads((ASSETS / 'atlas.json').read_text(encoding='utf-8'))
    expected = [key for source in manifest['sources'] for key in source['sprites']]
    assert len(expected) == len(set(expected)) == 44, '素材任务缺失或重复'
    assert set(expected) == set(atlas['sprites']), '图集精灵与生产清单不一致'
    assert atlas['version'] == 2 and 1 <= len(atlas['pages']) <= 2
    images = []
    size = 0
    memory = 0
    for page in atlas['pages']:
        path = ASSETS / page['file']
        image = Image.open(path).convert('RGBA')
        assert image.size == (page['width'], page['height'])
        assert max(image.size) <= 2048
        images.append(image)
        size += path.stat().st_size
        memory += sum(((image.width + divisor - 1) // divisor) * ((image.height + divisor - 1) // divisor) * 4 for divisor in (1, 3, 6))
    assert size == atlas['bytes'] and size <= 2 * 1024 * 1024
    assert memory <= 40 * 1024 * 1024
    rects = {}
    for key, sprite in atlas['sprites'].items():
        page = sprite['page']
        x, y, width, height = sprite['rect']
        image = images[page]
        assert min(x, y) >= 3 and min(width, height) > 0 and x + width <= image.width - 3 and y + height <= image.height - 3, key
        for ox, oy, ow, oh in rects.setdefault(page, []):
            assert x >= ox + ow + 6 or ox >= x + width + 6 or y >= oy + oh + 6 or oy >= y + height + 6, f'精灵间距不足：{key}'
        rects[page].append((x, y, width, height))
        assert set(sprite['anchors']) == {'base', 'crown', 'fork', 'trunk', 'root'}, key
        for anchor in sprite['anchors'].values():
            assert 0 <= anchor[0] <= width and 0 <= anchor[1] <= height, key
        cell = image.crop((x, y, x + width, y + height))
        assert cell.getchannel('A').getextrema()[1] > 0, f'空精灵：{key}'
        if key.startswith('tree:'):
            for name in ('trunk', 'fork', 'root'):
                point = sprite['anchors'][name]
                assert cell.getpixel((round(point[0]), round(point[1])))[3] >= 220, f'{key} 的 {name} 挂点未接触枝干'
        if key == 'ground:texture':
            assert cell.getchannel('A').getextrema()[0] >= 250, '纹理含透明底色'
            # Lossy WebP may change matching edge pixels; a seam must be no sharper
            # than the texture's own adjacent rows/columns after decoding.
            for vertical in (True, False):
                def delta(a, b):
                    return max(abs(a[i] - b[i]) for i in range(3))
                edge = [delta(cell.getpixel((i, 0) if vertical else (0, i)), cell.getpixel((i, height - 1) if vertical else (width - 1, i))) for i in range(width if vertical else height)]
                inner = [delta(cell.getpixel((i, j)), cell.getpixel((i, j + 1) if vertical else (i + 1, j))) for i in range(width - 1) for j in range(height - 1)]
                assert max(edge) <= max(inner) and sum(edge) / len(edge) <= sum(inner) / len(inner), '纹理边界产生额外接缝'
        else:
            assert cell.getchannel('A').getextrema()[0] == 0, f'精灵底色未抠除：{key}'
        assert not any(a > 220 and min(r, b) - g > 130 for r, g, b, a in cell.getdata()), f'洋红底色残留：{key}'
    for kind, count, variants in [('usage', 6, 2), ('focus', 5, 1), ('rest', 5, 1)]:
        for style in range(count):
            for variant in range(variants):
                key = f'tree:{kind}:{style}:{variant}'
                assert atlas['sprites'][key]['variant'] == variant
    for accessory in ('ribbon', 'fireflies'):
        for layer in ('back', 'front'):
            assert atlas['sprites'][f'accessory:{accessory}:{layer}']['layer'] == layer
    print(json.dumps({'sprites': len(expected), 'pages': len(images), 'bytes': size, 'decodedBytesWithLOD': memory}, ensure_ascii=False))


if __name__ == '__main__':
    verify()
