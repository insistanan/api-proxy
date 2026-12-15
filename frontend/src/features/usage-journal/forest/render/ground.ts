import { drawSprite, sprite, type Atlas } from '@/features/usage-journal/forest/render/atlas'
import type { Camera, ViewSize } from '@/features/usage-journal/forest/render/viewport'

const TILE_SIZE = 1024

// 草地沿世界坐标平铺，平移时纹理不漂移，也不再用圆形底色强调森林边界。
export class GroundCache {
  private canvas = document.createElement('canvas')
  private dark?: boolean
  private pattern?: ReturnType<CanvasRenderingContext2D['createPattern']>
  private context?: CanvasRenderingContext2D

  private prepare(atlas: Atlas, dark: boolean) {
    this.canvas.width = this.canvas.height = TILE_SIZE
    const ground = this.canvas.getContext('2d')
    if (!ground) throw new Error('无法绘制林地')
    ground.fillStyle = dark ? '#24352e' : '#dce2cc'
    ground.fillRect(0, 0, TILE_SIZE, TILE_SIZE)
    // 色块避开瓦片接缝；使用固定坐标保证缩放、刷新后的地面一致。
    for (let i = 0; i < 12; i++) {
      const x = 150 + ((i * 197) % 724),
        y = 150 + ((i * 283) % 724)
      const wash = ground.createRadialGradient(x, y, 0, x, y, 140)
      wash.addColorStop(0, i % 3 ? (dark ? '#3b4c3624' : '#a8ba7824') : dark ? '#66583b18' : '#ddd1a728')
      wash.addColorStop(1, 'transparent')
      ground.fillStyle = wash
      ground.fillRect(x - 140, y - 140, 280, 280)
    }
    const item = sprite(atlas, 'ground:texture'),
      texture = document.createElement('canvas')
    texture.width = item.rect[2]
    texture.height = item.rect[3]
    const textureContext = texture.getContext('2d')
    if (!textureContext) throw new Error('无法绘制林地纹理')
    textureContext.drawImage(atlas.pages[item.page][0], ...item.rect, 0, 0, texture.width, texture.height)
    const pattern = ground.createPattern(texture, 'repeat')
    if (!pattern) throw new Error('无法加载林地纹理')
    ground.globalAlpha = dark ? 0.1 : 0.2
    ground.fillStyle = pattern
    ground.fillRect(0, 0, TILE_SIZE, TILE_SIZE)
    ground.globalAlpha = dark ? 0.45 : 0.65
    for (let i = 0; i < 18; i++) {
      drawSprite(
        ground,
        atlas,
        sprite(atlas, i % 4 ? 'ground:shrub' : 'ground:flowers'),
        40 + ((i * 173) % 944),
        40 + ((i * 251) % 944),
        i % 4 ? 0.15 : 0.12,
        1
      )
    }
    this.dark = dark
    this.pattern = undefined
  }

  draw(ctx: CanvasRenderingContext2D, atlas: Atlas, camera: Camera, size: ViewSize, dark: boolean) {
    if (this.dark !== dark) this.prepare(atlas, dark)
    if (!this.pattern || this.context !== ctx) {
      this.pattern = ctx.createPattern(this.canvas, 'repeat') ?? undefined
      if (!this.pattern) throw new Error('无法平铺森林地面')
      this.context = ctx
    }
    ctx.save()
    ctx.translate(size.width / 2, size.height / 2)
    ctx.scale(camera.zoom, camera.zoom)
    ctx.translate(-camera.x, -camera.y)
    ctx.fillStyle = this.pattern
    ctx.fillRect(
      camera.x - size.width / camera.zoom / 2,
      camera.y - size.height / camera.zoom / 2,
      size.width / camera.zoom,
      size.height / camera.zoom
    )
    ctx.restore()
  }
}
