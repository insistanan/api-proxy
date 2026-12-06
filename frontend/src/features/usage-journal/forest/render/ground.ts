import { drawSprite, sprite, type Atlas } from '@/features/usage-journal/forest/render/atlas'
import type { Camera, ViewSize } from '@/features/usage-journal/forest/render/viewport'

// 地面按世界坐标离屏缓存一次，平移缩放直接从缓存采样，避免每帧重算渐变、纹理和灌木。
const MAX_CACHE_SIDE = 2048

export class GroundCache {
  private canvas = document.createElement('canvas')
  private cover = document.createElement('canvas')
  private key = ''
  private span = 0
  private texture?: HTMLCanvasElement

  draw(ctx: CanvasRenderingContext2D, atlas: Atlas, radius: number, camera: Camera, size: ViewSize, dark: boolean) {
    const pad = 120
    const worldSpan = (radius + pad) * 2
    const targetSide = Math.min(MAX_CACHE_SIDE, Math.max(512, Math.ceil(worldSpan)))
    const key = `${radius}:${dark}:${targetSide}`
    if (key !== this.key) {
      const canvas = this.canvas
      canvas.width = targetSide
      canvas.height = targetSide
      const ground = canvas.getContext('2d')
      if (!ground) throw new Error('无法绘制林地')
      const scale = targetSide / worldSpan
      const half = worldSpan / 2
      ground.fillStyle = dark ? '#1d2b2a' : '#e8e9de'
      ground.fillRect(0, 0, targetSide, targetSide)
      ground.translate(targetSide / 2, targetSide / 2)
      ground.scale(scale, scale)
      const gradient = ground.createRadialGradient(0, 0, radius * .25, 0, 0, radius + 100)
      gradient.addColorStop(0, dark ? '#39463b' : '#bdc8a3')
      gradient.addColorStop(.65, dark ? '#34443b' : '#bbc79e')
      gradient.addColorStop(1, dark ? '#1d2b2a' : '#e8e9de')
      ground.fillStyle = gradient
      ground.fillRect(-half, -half, worldSpan, worldSpan)
      if (!this.texture) {
        const item = sprite(atlas, 'ground:texture')
        const tile = document.createElement('canvas')
        tile.width = item.rect[2]
        tile.height = item.rect[3]
        const tileContext = tile.getContext('2d')
        if (!tileContext) throw new Error('无法绘制林地纹理')
        tileContext.drawImage(atlas.pages[item.page][0], ...item.rect, 0, 0, tile.width, tile.height)
        this.texture = tile
      }
      const pattern = ground.createPattern(this.texture, 'repeat')
      if (!pattern) throw new Error('无法加载林地纹理')
      const cover = this.cover
      cover.width = targetSide
      cover.height = targetSide
      const coating = cover.getContext('2d')
      if (!coating) throw new Error('无法绘制森林边缘过渡')
      coating.translate(targetSide / 2, targetSide / 2)
      coating.scale(scale, scale)
      coating.fillStyle = pattern
      coating.fillRect(-half, -half, worldSpan, worldSpan)
      coating.globalCompositeOperation = 'destination-in'
      const edge = coating.createRadialGradient(0, 0, radius * .8, 0, 0, radius + 80)
      edge.addColorStop(0, '#fff')
      edge.addColorStop(1, 'transparent')
      coating.fillStyle = edge
      coating.fillRect(-half, -half, worldSpan, worldSpan)
      ground.save()
      ground.setTransform(1, 0, 0, 1, 0, 0)
      ground.globalAlpha = dark ? .1 : .24
      ground.drawImage(cover, 0, 0)
      ground.restore()
      const clearing = ground.createRadialGradient(0, 0, 50, 0, 0, 135)
      clearing.addColorStop(0, dark ? '#585342' : '#dbd6b7')
      clearing.addColorStop(1, 'transparent')
      ground.fillStyle = clearing
      ground.fillRect(-135, -135, 270, 270)
      const count = Math.min(180, Math.ceil(radius / 8))
      for (let i = 0; i < count; i++) {
        const angle = i * 2.39996323
        const r = radius + Math.sin(i * 7) * 20
        const item = sprite(atlas, i % 3 ? 'ground:shrub' : 'ground:flowers')
        drawSprite(ground, atlas, item, Math.cos(angle) * r, Math.sin(angle) * r, i % 3 ? .26 : .18, 1)
      }
      this.key = key
      this.span = worldSpan
    }
    ctx.fillStyle = dark ? '#1d2b2a' : '#e8e9de'
    ctx.fillRect(0, 0, size.width, size.height)
    ctx.save()
    ctx.translate(size.width / 2, size.height / 2)
    ctx.scale(camera.zoom, camera.zoom)
    ctx.translate(-camera.x, -camera.y)
    ctx.drawImage(this.canvas, -this.span / 2, -this.span / 2, this.span, this.span)
    ctx.restore()
  }
}
