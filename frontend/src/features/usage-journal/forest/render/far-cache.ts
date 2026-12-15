import type { Camera, ViewSize } from '@/features/usage-journal/forest/render/viewport'

const span = 1024
const resolution = 0.25
const capacity = 64 // 16 MiB; the cache is released on scene changes.

/** Rasterize independent world tiles, so camera movement only composites small images. */
export class FarCache {
  private tiles = new Map<string, HTMLCanvasElement>()
  clear() {
    this.tiles.clear()
  }
  draw(
    ctx: CanvasRenderingContext2D | null,
    camera: Camera,
    size: ViewSize,
    paint: (ctx: CanvasRenderingContext2D, x: number, y: number) => void
  ) {
    const left = Math.floor((camera.x - size.width / camera.zoom / 2) / span)
    const right = Math.floor((camera.x + size.width / camera.zoom / 2) / span)
    const top = Math.floor((camera.y - size.height / camera.zoom / 2) / span)
    const bottom = Math.floor((camera.y + size.height / camera.zoom / 2) / span)
    for (let y = top; y <= bottom; y++)
      for (let x = left; x <= right; x++) {
        const key = `${x}:${y}`
        let tile = this.tiles.get(key)
        if (!tile) {
          tile = document.createElement('canvas')
          tile.width = tile.height = span * resolution
          const context = tile.getContext('2d')
          if (!context) throw new Error('浏览器无法缓存森林远景')
          context.scale(resolution, resolution)
          context.translate(-x * span, -y * span)
          paint(context, x * span, y * span)
          this.tiles.set(key, tile)
          if (this.tiles.size > capacity) this.tiles.delete(this.tiles.keys().next().value!)
        } else {
          this.tiles.delete(key)
          this.tiles.set(key, tile)
        }
        ctx?.drawImage(tile, x * span, y * span, span, span)
      }
  }
}
